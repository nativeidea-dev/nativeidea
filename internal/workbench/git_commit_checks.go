package workbench

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/gols"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	gitRunCommitChecksID    = "vcs.runCommitChecks"
	gitCommitIdentityDlgID  = "git-identity-dialog"
)

type gitCommitIdentityDialog struct {
	tree      *projectTree
	initial   workspace.GitUserIdentity
	amend     bool
	prevDlg   string
	invoker   *core.Ref
	onConfirm func()
}

type gitCommitOperation uint8

const (
	gitCommitLocal gitCommitOperation = iota
	gitCommitAndPush
	gitCommitChecksOnly
)

type gitCommitAttempt struct {
	status                  *workspace.GitStatus
	files                   []workspace.GitCommitFile
	conflicts               bool
	listID, message, filter string
	indexOnly, check, after bool
	analyze                 bool
	clearMessage            bool
	amend                   bool
	runHooks                bool
	author                  string
	authorDate              string
	signOff                 bool
	signCommit              bool
	warnings                workspace.GitCommitWarningOptions
	todo                    workspace.TODOSettings
}

type gitCommitFeedback struct {
	attempt gitCommitAttempt
	review  *workspace.GitCommitReview
	after   bool
}

func (w *workbench) nonModalCommit(tree *projectTree) bool {
	return w.commitPreferences.Get().enabled(tree.root.Path, commitNonModal)
}

func (w *workbench) commitAttempt(tree *projectTree) gitCommitAttempt {
	g := tree.git
	prefs := w.commitPreferences.Get()
	attempt := gitCommitAttempt{
		status: g.status.Get(), listID: w.gitCommitMessageList(g), indexOnly: w.commitUsesIndex(g),
		check: prefs.enabled(tree.root.Path, commitCheckTODO), after: w.nonModalCommit(tree) && prefs.enabled(tree.root.Path, commitPostponeChecks),
		analyze:      prefs.enabled(tree.root.Path, commitAnalyzeCode),
		clearMessage: prefs.enabled(tree.root.Path, commitClearMessage),
		amend:        g.commitAmend.Get(),
		runHooks:     g.commitRunHooks.Get(),
		author:       strings.TrimSpace(g.commitAuthor.Get()),
		authorDate:   strings.TrimSpace(g.commitAuthorDate.Get()),
		signOff:      w.gitCommitSignOff(tree),
		signCommit:   w.gitCommitSign(tree),
		warnings:     w.gitProjectSettings(tree.root.Path).commitWarnings(),
	}
	attempt.message = w.gitCommitMessage(g, attempt.listID)
	if attempt.check {
		attempt.todo, attempt.filter = w.todoSettings.Get(), g.commitFilter.Get()
	}
	if attempt.status != nil {
		for _, change := range attempt.status.Changes {
			if change.Conflicted() {
				attempt.conflicts = true
				break
			}
			if attempt.indexOnly {
				if change.Staged() {
					attempt.files = append(attempt.files, workspace.GitCommitFile{Change: change})
				}
			} else if !gitCanceledAddition(change) {
				if inclusion := g.commitInclusion(change); inclusion != gitCommitExcluded {
					attempt.files = append(attempt.files, workspace.GitCommitFile{Change: change, WorkingTree: inclusion == gitCommitWorkingTree})
				}
			}
		}
	}
	return attempt
}

func (a gitCommitAttempt) matches(b gitCommitAttempt) bool {
	return a.status == b.status && a.conflicts == b.conflicts && a.listID == b.listID &&
		a.message == b.message && a.filter == b.filter && a.indexOnly == b.indexOnly &&
		a.check == b.check && a.analyze == b.analyze && a.after == b.after && a.clearMessage == b.clearMessage &&
		a.amend == b.amend && a.runHooks == b.runHooks && a.author == b.author && a.authorDate == b.authorDate &&
		a.signOff == b.signOff && a.signCommit == b.signCommit && a.warnings == b.warnings &&
		slices.Equal(a.files, b.files) && reflect.DeepEqual(a.todo, b.todo)
}

func (w *workbench) currentCommitFeedback(tree *projectTree) *gitCommitFeedback {
	feedback := tree.git.commitFeedback.Get()
	if feedback != nil && feedback.attempt.matches(w.commitAttempt(tree)) {
		return feedback
	}
	return nil
}

func (w *workbench) gitCommit(tree *projectTree, operation gitCommitOperation) {
	g, tr := tree.git, locales.For(w.cx)
	if g.savingCommit || g.busy.Get() || w.project.Get() != tree {
		return
	}
	if reason := w.gitWriteReason(tr); reason != "" {
		g.errorMessage.Set(reason)
		return
	}
	attempt := w.commitAttempt(tree)
	switch {
	case strings.TrimSpace(attempt.message) == "":
		g.errorMessage.Set(tr.EnterCommitMessage())
		if w.openDialog.Get() == gitCommitDialogID {
			g.dialogMessageRef.Focus()
		} else {
			g.messageRef.Focus()
		}
		return
	case attempt.conflicts:
		g.errorMessage.Set(tr.GitResolveBeforeContinuing())
		return
	case len(attempt.files) == 0 && !attempt.amend:
		if attempt.indexOnly {
			g.errorMessage.Set(tr.StageBeforeCommit())
		} else {
			g.errorMessage.Set(tr.SelectFilesToCommit())
		}
		return
	}
	previous := w.currentCommitFeedback(tree)
	dialog := w.openDialog.Get()
	if dialog != "" && dialog != gitCommitDialogID {
		return
	}
	g.savingCommit = true
	w.saveBeforeClose(w.allTabs(), func(clean bool) {
		g.savingCommit = false
		if !clean || w.project.Get() != tree || w.closing.Get() || w.confirming || w.openDialog.Get() != dialog || w.gitWriteReason(tr) != "" {
			return
		}
		if !attempt.matches(w.commitAttempt(tree)) {
			g.errorMessage.Set(tr.GitDiffChanged())
			return
		}
		if operation == gitCommitChecksOnly || attempt.author != "" || tree.tools == nil {
			w.executeGitCommit(tree, attempt, previous, operation)
			return
		}
		g.commitFeedback.Set(nil)
		ctx := tree.tools
		go func() {
			identity, err := tree.root.GitUserIdentity(ctx)
			w.cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != tree || w.closing.Get() || w.openDialog.Get() != dialog || g.busy.Get() {
					return
				}
				if err == nil && (identity.Name == "" || identity.Email == "") {
					w.commitIdentityDialog = &gitCommitIdentityDialog{
						tree:    tree,
						initial: identity,
						amend:   attempt.amend,
						prevDlg: dialog,
						invoker: core.FocusedRef(w.cx),
						onConfirm: func() {
							if w.project.Get() == tree && !g.busy.Get() {
								w.executeGitCommit(tree, attempt, previous, operation)
							}
						},
					}
					w.openDialog.Set(gitCommitIdentityDlgID)
					return
				}
				w.executeGitCommit(tree, attempt, previous, operation)
			})
		}()
	})
}

func (w *workbench) gitCommitIdentityDialogView(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	return core.Show{When: func() bool { return w.openDialog.Get() == gitCommitIdentityDlgID && w.commitIdentityDialog != nil }, Then: func(cx *core.Scope) core.Node {
		d := w.commitIdentityDialog
		tree, g := d.tree, d.tree.git
		name := core.NewSignal(cx, d.initial.Name)
		email := core.NewSignal(cx, d.initial.Email)
		global := core.NewSignal(cx, true)
		submitted := core.NewSignal(cx, false)
		errText := core.NewSignal(cx, "")
		saving := core.NewSignal(cx, false)
		close := func() {
			if saving.Get() {
				return
			}
			w.openDialog.Set(d.prevDlg)
			if w.commitIdentityDialog == d {
				w.commitIdentityDialog = nil
			}
			cx.Post(func() {
				if d.invoker != nil && w.project.Get() == tree && w.openDialog.Get() == d.prevDlg {
					d.invoker.Focus()
				}
			})
		}
		validation := func() string {
			n, e := strings.TrimSpace(name.Get()), strings.TrimSpace(email.Get())
			if n == "" || e == "" {
				return tr.GitCommitIdentityMissing()
			}
			if !strings.Contains(e, "@") {
				return tr.GitCommitIdentityInvalidEmail()
			}
			return ""
		}
		apply := func() {
			submitted.Set(true)
			if msg := validation(); msg != "" {
				errText.Set(msg)
				return
			}
			if saving.Get() || tree.tools == nil {
				return
			}
			saving.Set(true)
			errText.Set("")
			n, e, glob := strings.TrimSpace(name.Get()), strings.TrimSpace(email.Get()), global.Get()
			ctx := tree.tools
			go func() {
				err := tree.root.SetGitUserIdentity(ctx, n, e, glob)
				w.cx.Post(func() {
					if ctx.Err() != nil || w.project.Get() != tree {
						return
					}
					saving.Set(false)
					if err != nil {
						errText.Set(w.gitError(err))
						return
					}
					onConfirm := d.onConfirm
					w.openDialog.Set(d.prevDlg)
					if w.commitIdentityDialog == d {
						w.commitIdentityDialog = nil
					}
					if onConfirm != nil {
						onConfirm()
					}
				})
			}()
		}
		dialog := centeredDialog(cx, 440)
		dialog.TestID, dialog.LabelFunc = gitCommitIdentityDlgID, tr.GitCommitIdentityTitle
		dialog.DefaultOpen = true
		dialog.NoCloseOnEscape = true
		dialog.OnCancel = close
		applyLabel := tr.GitCommitIdentitySetAndCommit
		if d.amend {
			applyLabel = tr.GitCommitIdentitySetAndAmend
		}
		dialog.Children = []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, func() { core.TriggerBack(cx) })
				return centeredDialogTitle(cx, tr.GitCommitIdentityTitle, close, func() bool { return saving.Get() || g.busy.Get() })
			}),
			core.View{Style: core.Style{Gap: 10, Padding: core.Edges{Left: 16, Right: 16, Bottom: 14}}, Children: []core.Node{
				core.View{Style: row.Merge(core.Style{Gap: 10}), Children: []core.Node{
					core.Text{ContentFunc: tr.GitCommitIdentityName, Style: core.Style{Width: core.Pt(64), FlexShrink: core.NoShrink}},
					ui.Input{TestID: "git-identity.name", LabelFunc: tr.GitCommitIdentityName, AutoFocus: true, NoAutoCorrect: true,
						Value: name.Get, Disabled: saving.Get, Style: fill, OnChange: func(v string) { name.Set(v); if submitted.Get() { errText.Set(validation()) } }},
				}},
				core.View{Style: row.Merge(core.Style{Gap: 10}), Children: []core.Node{
					core.Text{ContentFunc: tr.GitCommitIdentityEmail, Style: core.Style{Width: core.Pt(64), FlexShrink: core.NoShrink}},
					ui.Input{TestID: "git-identity.email", LabelFunc: tr.GitCommitIdentityEmail, NoAutoCorrect: true,
						Value: email.Get, Disabled: saving.Get, Style: fill,
						OnChange: func(v string) { email.Set(v); if submitted.Get() { errText.Set(validation()) } },
						OnSubmit: func(string) { apply() }},
				}},
				core.Show{When: func() bool { return errText.Get() != "" }, Then: func(cx *core.Scope) core.Node {
					return core.Text{TestID: "git-identity.error", Role: core.RoleAlert, ContentFunc: errText.Get, StyleFunc: ui.Colored(role(cx, "danger"))}
				}},
				ui.Checkbox{TestID: "git-identity.global", TextFunc: tr.GitCommitIdentityGlobal, Checked: global.Get, Disabled: saving.Get, OnChange: global.Set},
				gitDialogButtons(
					ui.Button{TestID: "git-identity.cancel", TextFunc: tr.Cancel, Variant: ui.ButtonOutline, Disabled: saving.Get, OnPress: close},
					ui.Button{TestID: "git-identity.apply", TextFunc: applyLabel, Variant: ui.ButtonPrimary, Disabled: saving.Get, OnPress: apply},
				),
			}},
		}
		return dialog
	}}
}

func (w *workbench) executeGitCommit(tree *projectTree, attempt gitCommitAttempt, previous *gitCommitFeedback, operation gitCommitOperation) {
	g := tree.git
	onlyChecks := operation == gitCommitChecksOnly
	var options workspace.GitCommitChecksOptions
	options.CheckOnly = onlyChecks
	options.Amend = attempt.amend
	options.NoVerify = !attempt.runHooks
	options.Author = attempt.author
	options.AuthorDate = attempt.authorDate
	options.SignOff = attempt.signOff
	signCommitVal := attempt.signCommit
	options.SignCommit = &signCommitVal
	options.Warnings = attempt.warnings
	options.RecordRevision = operation == gitCommitAndPush
	if attempt.check {
		settings := workspace.NormalizeTODOSettings(attempt.todo)
		options.GitCommitTODORules = workspace.GitCommitTODORules{Scanner: workspace.NewTODOScanner(settings), Keywords: todoFilterKeywords(settings, attempt.filter)}
	}
	if attempt.analyze {
		options.AnalyzeCode = func(ctx context.Context, files map[string]string) ([]workspace.GitCommitCodeIssue, error) {
			return analyzeCommitGo(ctx, tree, files)
		}
	}
	options.AfterCommit = operation == gitCommitLocal && attempt.after && (previous == nil || previous.after)
	if !onlyChecks && previous != nil && previous.after == options.AfterCommit && previous.review.HasProblems() {
		options.Accepted = previous.review
	}
	g.commitFeedback.Set(nil)
	g.commitChecking.Set(onlyChecks || (attempt.check || attempt.analyze) && !options.AfterCommit)
	var result workspace.GitCommitOutcome
	w.gitMutation(tree, func(ctx context.Context) error {
		var err error
		var status workspace.GitStatus
		if attempt.status != nil {
			status = *attempt.status
		}
		result, err = tree.root.GitCommitWithChecks(ctx, status, attempt.files, attempt.message, attempt.indexOnly, options)
		return err
	}, func(err error) {
		g.commitChecking.Set(false)
		if result.Committed {
			w.finishGitCommit(tree, attempt)
			if w.openDialog.Get() == gitCommitDialogID {
				w.openDialog.Set("")
			}
			if result.Revision != "" && options.AfterCommit {
				w.checkCommittedChanges(tree, result.Revision, options)
			}
			if err == nil && operation == gitCommitAndPush {
				w.pushAfterCommit(tree, result.Revision)
			}
		} else if err == nil && (onlyChecks || result.Review.HasProblems()) && attempt.matches(w.commitAttempt(tree)) {
			g.commitFeedback.Set(&gitCommitFeedback{attempt: attempt, review: result.Review, after: options.AfterCommit})
		} else if err != nil {
			if options.Accepted != nil && attempt.matches(w.commitAttempt(tree)) {
				g.commitFeedback.Set(previous)
			}
			w.notify(tree, icons.Error, locales.For(w.cx).GitCommitFailedTitle(), w.gitError(err))
		}
	})
}

func (w *workbench) finishGitCommit(tree *projectTree, attempt gitCommitAttempt) {
	g, tr := tree.git, locales.For(w.cx)
	w.recordCommitMessageHistory(g, attempt.message)
	if w.gitCommitMessage(g, attempt.listID) == attempt.message {
		message := strings.TrimSpace(attempt.message)
		if attempt.clearMessage {
			message = ""
		}
		w.setGitCommitMessage(g, attempt.listID, message)
	}
	g.preparedMessage.Set("")
	g.commitAmend.Set(false)
	g.commitAmendBefore = ""
	g.commitAmendMessage = ""
	g.commitAuthor.Set("")
	g.commitAuthorDate.Set("")
	g.commitRunHooks.Set(true)
	g.commitSignOff.Set(gitPreference[bool]{})
	g.commitSignCommit.Set(gitPreference[bool]{})
	next := maps.Clone(g.commitIncludes.Get())
	for _, file := range attempt.files {
		delete(next, file.Change.Path)
	}
	g.commitIncludes.Set(next)
	var title string
	if attempt.amend {
		switch len(attempt.files) {
		case 0:
			title = tr.GitCommitAmendedNotification()
		case 1:
			title = tr.GitCommitOneFileAmended()
		default:
			title = tr.GitCommitFilesAmended(strconv.Itoa(len(attempt.files)))
		}
	} else {
		title = tr.FilesCommitted(strconv.Itoa(len(attempt.files)))
		if len(attempt.files) == 1 {
			title = tr.OneFileCommitted()
		}
	}
	subject := strings.TrimSpace(attempt.message)
	if first, _, ok := strings.Cut(subject, "\n"); ok {
		subject = strings.TrimSpace(first)
	}
	w.notify(tree, icons.Info, tr.CommitNotification(title, subject), "")
}

func (w *workbench) checkCommittedChanges(tree *projectTree, revision string, options workspace.GitCommitChecksOptions) {
	ctx := tree.tools
	if ctx == nil {
		return
	}
	go func() {
		review, err := tree.root.GitReviewCommittedChanges(ctx, revision, options)
		w.cx.Post(func() {
			if ctx.Err() != nil || tree != w.project.Get() {
				return
			}
			tr := locales.For(w.cx)
			if err != nil {
				w.notify(tree, icons.Warning, tr.GitCommitChecksFailed(), w.gitError(err))
				return
			}
			if review.HasTODOs() {
				w.notify(tree, icons.Warning, commitTODOMessage(tr, review), "", notificationAction{
					label: tr.GitCommitReviewTodos(), run: func() { w.showCommitTODOReview(tree, review, revision[:8]) },
				})
			}
			if review != nil && len(review.Code) > 0 {
				w.notify(tree, icons.Warning, commitCodeMessage(tr, review.Code), "", notificationAction{
					label: tr.GitReviewCommitCode(), run: func() { w.openCommitCodeReview(tree, review) },
				})
			}
			if review != nil && review.CodeError != nil {
				w.notify(tree, icons.Warning, tr.GitCommitCodeFailed(), w.reason(review.CodeError))
			}
		})
	}()
}

func commitTODOMessage(tr locales.Messages, review *workspace.GitCommitReview) string {
	var messages []string
	if count := review.TODOCount(); count > 0 {
		switch {
		case review.Revision != "" && count == 1:
			messages = append(messages, tr.GitCommitCommittedOneTodo())
		case review.Revision != "":
			messages = append(messages, tr.GitCommitCommittedTodos(strconv.Itoa(count)))
		case count == 1:
			messages = append(messages, tr.GitCommitPendingOneTodo())
		default:
			messages = append(messages, tr.GitCommitPendingTodos(strconv.Itoa(count)))
		}
	}
	if count := len(review.Skipped); count == 1 {
		messages = append(messages, tr.GitCommitTodoSkippedOne())
	} else if count > 0 {
		messages = append(messages, tr.GitCommitTodoSkipped(strconv.Itoa(count)))
	}
	return strings.Join(messages, ". ")
}

func analyzeCommitGo(owner context.Context, tree *projectTree, files map[string]string) ([]workspace.GitCommitCodeIssue, error) {
	ctx, cancel := context.WithTimeout(owner, 12*time.Second)
	defer cancel()
	client, err := gols.Start(ctx, tree.root.Path, tree.goCache, tree.root.GoSettings(), nil)
	if errors.Is(err, gols.ErrUnavailable) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := client.Synchronize(ctx, 1, files); err != nil {
		return nil, err
	}
	var problems []workspace.GitCommitCodeIssue
	for _, path := range slices.Sorted(maps.Keys(files)) {
		reports, err := client.SnapshotDiagnostics(ctx, path)
		if err != nil {
			return problems, err
		}
		for _, item := range reports {
			if item.Severity > 2 {
				continue
			}
			problems = append(problems, workspace.GitCommitCodeIssue{
				SourceLocation: workspace.SourceLocation{Path: path,
					Start: gols.WorkbenchPosition(item.Range.Start), End: gols.WorkbenchPosition(item.Range.End)},
				Message: item.Message, Warning: item.Severity == 2,
			})
		}
	}
	return problems, nil
}
