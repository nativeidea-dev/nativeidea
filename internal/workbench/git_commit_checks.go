package workbench

import (
	"context"
	"errors"
	"maps"
	"path"
	"path/filepath"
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

var errCommitNoChangesAfterModify = errors.New("no changes remain after before-commit modifications")

const (
	gitRunCommitChecksID   = "vcs.runCommitChecks"
	gitCommitIdentityDlgID = "git-identity-dialog"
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
	reformat                bool
	optimizeImports         bool
	cleanup                 bool
	fixRuff                 bool
	commitAllIfUnstaged     bool
	runTests                bool
	testConfigID            string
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
		status:              g.status.Get(),
		listID:              w.gitCommitMessageList(g),
		indexOnly:           w.commitUsesIndex(g),
		check:               prefs.enabled(tree.root.Path, commitCheckTODO),
		after:               w.nonModalCommit(tree) && prefs.enabled(tree.root.Path, commitPostponeChecks),
		analyze:             prefs.enabled(tree.root.Path, commitAnalyzeCode),
		reformat:            prefs.enabled(tree.root.Path, commitReformat),
		optimizeImports:     prefs.enabled(tree.root.Path, commitOptimizeImport),
		cleanup:             prefs.enabled(tree.root.Path, commitCleanup),
		fixRuff:             prefs.enabled(tree.root.Path, commitFixRuff),
		commitAllIfUnstaged: prefs.enabled(tree.root.Path, commitAllWhenNothingStaged),
		runTests:            w.nonModalCommit(tree) && prefs.enabled(tree.root.Path, commitRunTests),
		testConfigID:        g.commitTestConfig.Get(),
		clearMessage:        prefs.enabled(tree.root.Path, commitClearMessage),
		amend:               g.commitAmend.Get(),
		runHooks:            g.commitRunHooks.Get(),
		author:              strings.TrimSpace(g.commitAuthor.Get()),
		authorDate:          strings.TrimSpace(g.commitAuthorDate.Get()),
		signOff:             w.gitCommitSignOff(tree),
		signCommit:          w.gitCommitSign(tree),
		warnings:            w.gitProjectSettings(tree.root.Path).commitWarnings(),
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
		if !attempt.conflicts && !g.conflicts.Get().context.InProgress() && attempt.indexOnly && len(attempt.files) == 0 && g.useStagingArea() && attempt.commitAllIfUnstaged {
			for _, change := range attempt.status.Changes {
				if !change.Untracked() && !gitCanceledAddition(change) {
					attempt.files = append(attempt.files, workspace.GitCommitFile{Change: change, WorkingTree: true})
				}
			}
			if len(attempt.files) > 0 {
				attempt.indexOnly = false
			}
		}
	}
	return attempt
}

func (a gitCommitAttempt) matches(b gitCommitAttempt) bool {
	return a.status == b.status && a.conflicts == b.conflicts && a.listID == b.listID &&
		a.message == b.message && a.filter == b.filter && a.indexOnly == b.indexOnly &&
		a.check == b.check && a.analyze == b.analyze && a.after == b.after &&
		a.reformat == b.reformat && a.optimizeImports == b.optimizeImports &&
		a.cleanup == b.cleanup && a.fixRuff == b.fixRuff &&
		a.commitAllIfUnstaged == b.commitAllIfUnstaged &&
		a.runTests == b.runTests && a.testConfigID == b.testConfigID &&
		a.clearMessage == b.clearMessage &&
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
	if !workspace.ValidateGitAuthor(attempt.author) {
		g.errorMessage.Set(tr.GitCommitAuthorInvalid())
		return
	}
	if _, ok := workspace.NormalizeGitAuthorDate(attempt.authorDate, time.Local); !ok {
		g.errorMessage.Set(tr.GitCommitAuthorDateInvalid())
		return
	}
	if attempt.runTests {
		if _, ok := w.resolveCommitTestConfig(tree, attempt.testConfigID); !ok {
			if strings.TrimSpace(attempt.testConfigID) == "" {
				g.errorMessage.Set(tr.GitCommitTestsSelectConfig())
			} else {
				g.errorMessage.Set(tr.GitCommitTestsMissingConfig())
			}
			return
		}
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
		if operation == gitCommitChecksOnly || tree.tools == nil {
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
						Value: name.Get, Disabled: saving.Get, Style: fill, OnChange: func(v string) {
							name.Set(v)
							if submitted.Get() {
								errText.Set(validation())
							}
						}},
				}},
				core.View{Style: row.Merge(core.Style{Gap: 10}), Children: []core.Node{
					core.Text{ContentFunc: tr.GitCommitIdentityEmail, Style: core.Style{Width: core.Pt(64), FlexShrink: core.NoShrink}},
					ui.Input{TestID: "git-identity.email", LabelFunc: tr.GitCommitIdentityEmail, NoAutoCorrect: true,
						Value: email.Get, Disabled: saving.Get, Style: fill,
						OnChange: func(v string) {
							email.Set(v)
							if submitted.Get() {
								errText.Set(validation())
							}
						},
						OnSubmit: func(string) { apply() }},
				}},
				core.Show{When: func() bool { return errText.Get() != "" }, Then: func(cx *core.Scope) core.Node {
					return core.Text{TestID: "git-identity.error", Role: core.RoleAlert, ContentFunc: errText.Get, Style: core.Style{Color: core.ColorDanger}}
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

type commitFileModPlan struct {
	relPath       string
	rootRel       string
	repoRelPath   string
	language      string
	isGo          bool
	isPython      bool
	stagedOnly    bool
	change        workspace.GitChange
	opts          workspace.FormatOptions
	fctx          formatExecutionContext
	uri           string
	snaps         []lspDocSnapshot
	organizePlan  workspace.FormatPlan
	cleanupPlan   workspace.FormatPlan
	reformatPlan  workspace.FormatPlan
	ruffCLI       string
	allowReformat bool
}

func resolveCommitModRoot(roots []workspace.GitRoot, relPath string) (rootRel, repoRelPath string) {
	slashPath := path.Clean(filepath.ToSlash(relPath))
	best := ""
	for _, r := range roots {
		rel := path.Clean(filepath.ToSlash(strings.TrimSpace(r.Relative)))
		if rel == "" || rel == "." {
			continue
		}
		if strings.HasPrefix(slashPath, rel+"/") && len(rel) > len(best) {
			best = rel
		}
	}
	if best == "" {
		return "", relPath
	}
	return best, strings.TrimPrefix(slashPath, best+"/")
}

func (w *workbench) snapshotCommitModificationPlans(tree *projectTree, attempt gitCommitAttempt) []commitFileModPlan {
	if !attempt.reformat && !attempt.optimizeImports && !attempt.cleanup && !attempt.fixRuff {
		return nil
	}
	if tree == nil || tree.root == nil || !tree.trusted.Get() || len(attempt.files) == 0 {
		return nil
	}
	root := tree.root.Path
	codeStyle := cloneCodeStyle(w.codeStylePreferences.Get())
	ruffPrefs := w.effectivePythonRuffPreferences(root)
	blackPrefs := w.effectivePythonBlackPreferences(root)
	fileRules := w.fileTypes.Get()[root]
	fctx := w.snapshotFormatExecutionContext(root, false)
	ruffCLI := w.resolvePythonToolExecutable(root, "ruff", ruffPrefs.Source, ruffPrefs.ExecutablePath)
	roots := tree.git.roots.Get()

	plans := make([]commitFileModPlan, 0, len(attempt.files))
	for _, file := range attempt.files {
		relPath := file.Change.Path
		if relPath == "" || !filepath.IsLocal(relPath) {
			continue
		}
		if file.Change.Worktree == 'D' || (file.Change.Index == 'D' && !file.WorkingTree) {
			continue
		}
		// Never run working-tree in-place edits on partially staged (MM) files:
		// modifying or re-staging them would corrupt or silently include unstaged hunks.
		if attempt.indexOnly {
			if !file.Change.Staged() || file.Change.Modified() {
				continue
			}
		} else if !file.WorkingTree && file.Change.Modified() {
			continue
		}
		rootRel, repoRelPath := resolveCommitModRoot(roots, relPath)
		fileType := fileRules.Detect(relPath, "")
		language := editorLanguage(fileType)
		isGo := goFile(relPath) || language == "go"
		isPython := pythonFile(relPath) || language == "python"
		if isGo {
			language = "go"
		} else if isPython {
			language = "python"
		}
		opts := w.buildFormatOptions(tree, relPath, language, codeStyle, ruffPrefs, blackPrefs)
		p := commitFileModPlan{
			relPath:       relPath,
			rootRel:       rootRel,
			repoRelPath:   repoRelPath,
			language:      language,
			isGo:          isGo,
			isPython:      isPython,
			stagedOnly:    attempt.indexOnly && file.Change.Staged() && !file.Change.Modified(),
			change:        file.Change,
			opts:          opts,
			fctx:          fctx,
			uri:           w.lspDocumentURI(tree, relPath),
			snaps:         w.lspSnapshotsForLanguage(tree, fileType),
			ruffCLI:       ruffCLI,
			allowReformat: codeStylePathAllowed(relPath, codeStyle.Formatter),
		}
		if attempt.optimizeImports && !isGo {
			p.organizePlan = w.formatPlanForLanguage(tree, language, relPath, workspace.FormatActionOrganizeImports, false)
		}
		if attempt.cleanup && !isGo {
			p.cleanupPlan = w.formatPlanForLanguage(tree, language, relPath, workspace.FormatActionCleanup, false)
		}
		if attempt.reformat && !isGo && p.allowReformat {
			p.reformatPlan = w.formatPlanForLanguage(tree, language, relPath, workspace.FormatActionReformat, false)
		}
		plans = append(plans, p)
	}
	return plans
}

func (w *workbench) runCommitModifications(ctx context.Context, tree *projectTree, plans []commitFileModPlan, attempt gitCommitAttempt, goplsExecutable string) ([]string, error) {
	if len(plans) == 0 || tree == nil || tree.root == nil {
		return nil, nil
	}
	const maxCommitModifyBytes = 2 << 20
	var modified []string

	// Keep the gopls session context alive for the entire modification batch
	// so Start's child process stays running across Synchronize and SourceActionEdits.
	goCtx, stopGo := context.WithCancel(ctx)
	defer stopGo()
	var goClient *gols.Client
	var goClientTried bool
	getGoClient := func(files map[string]string) *gols.Client {
		if !goClientTried {
			goClientTried = true
			if c, err := gols.StartWithExecutable(goCtx, tree.root.Path, tree.goCache, goplsExecutable, tree.root.GoSettings(), nil); err == nil {
				goClient = c
			}
		}
		if goClient != nil && len(files) > 0 {
			syncCtx, cancel := context.WithTimeout(goCtx, 8*time.Second)
			defer cancel()
			if err := goClient.Synchronize(syncCtx, 1, files); err != nil {
				return nil
			}
		}
		return goClient
	}

	rootFolders := make(map[string]*workspace.Folder)
	resolveFolder := func(rootRel string) (*workspace.Folder, error) {
		if rootRel == "" || rootRel == "." {
			return tree.root, nil
		}
		if f, ok := rootFolders[rootRel]; ok {
			return f, nil
		}
		sub, err := tree.root.GitRootFolder(rootRel)
		if err != nil {
			return nil, err
		}
		rootFolders[rootRel] = sub
		return sub, nil
	}

	for _, p := range plans {
		if ctx.Err() != nil {
			return modified, ctx.Err()
		}
		repoFolder, err := resolveFolder(p.rootRel)
		if err != nil {
			continue
		}
		// OpenDocument enforces os.Root confinement, Lstat regular-file checks
		// (skipping symlinks, FIFOs, and directories), and UTF-8 text validation.
		doc, err := repoFolder.OpenDocument(p.repoRelPath)
		if err != nil || doc.Kind != workspace.TextFile || doc.ReadOnly || len(doc.Text) > maxCommitModifyBytes {
			continue
		}
		orig := doc.Text
		cur := orig

		runPlan := func(action workspace.FormatActionKind, plan workspace.FormatPlan) {
			if len(plan.Steps()) == 0 || ctx.Err() != nil {
				return
			}
			stepCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			req := workspace.FormatRequest{
				LanguageID:  p.language,
				ProjectRoot: repoFolder.Path,
				FilePath:    p.repoRelPath,
				Text:        cur,
				Action:      action,
				Trusted:     true,
				Options:     p.opts,
			}
			if res, err := w.executeFormatPlan(stepCtx, tree, plan, req, p.fctx, p.uri, 1, slices.Clone(p.snaps)); err == nil && res.Changed {
				cur = res.Text
			}
		}

		if attempt.optimizeImports {
			if p.isGo {
				applied := false
				if client := getGoClient(map[string]string{p.relPath: cur}); client != nil {
					actCtx, cancel := context.WithTimeout(goCtx, 8*time.Second)
					edits := client.SourceActionEdits(actCtx, p.relPath, cur, "source.organizeImports")
					cancel()
					if len(edits) > 0 {
						if next, ok := applyWorkspaceTextEdits(cur, edits); ok {
							cur = next
							applied = true
						}
					}
				}
				if !applied {
					if next, err := workspace.OptimizeGoImports(cur); err == nil && next != "" {
						cur = next
					}
				}
			} else {
				runPlan(workspace.FormatActionOrganizeImports, p.organizePlan)
			}
		}

		if attempt.cleanup {
			if p.isGo {
				if client := getGoClient(map[string]string{p.relPath: cur}); client != nil {
					actCtx, cancel := context.WithTimeout(goCtx, 8*time.Second)
					edits := client.SourceActionEdits(actCtx, p.relPath, cur, "source.fixAll")
					cancel()
					if len(edits) > 0 {
						if next, ok := applyWorkspaceTextEdits(cur, edits); ok {
							cur = next
						}
					}
				}
			} else {
				runPlan(workspace.FormatActionCleanup, p.cleanupPlan)
			}
		}

		if attempt.fixRuff && p.isPython && p.ruffCLI != "" && ctx.Err() == nil {
			stepCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			req := workspace.FormatRequest{
				LanguageID:  "python",
				ProjectRoot: repoFolder.Path,
				FilePath:    p.repoRelPath,
				Text:        cur,
				Action:      workspace.FormatActionCleanup,
				Trusted:     true,
				Options:     p.opts,
			}
			res, err := workspace.RunRuffFixOnlyCLI(stepCtx, p.ruffCLI, req)
			cancel()
			if err == nil && res.Changed {
				cur = res.Text
			}
		}

		if attempt.reformat && p.allowReformat && ctx.Err() == nil {
			if p.isGo {
				if formatted, err := workspace.FormatGoSource(cur, p.fctx.GoStrict); err == nil && formatted != "" {
					cur = formatted
				}
			} else {
				runPlan(workspace.FormatActionReformat, p.reformatPlan)
			}
		}

		if cur == orig {
			continue
		}
		// doc.Save atomically replaces the file under os.Root while verifying
		// inode identity, write permission (rejecting read-only files), and line endings.
		if _, err := doc.Save(cur); err != nil {
			continue
		}
		modified = append(modified, p.relPath)
		if attempt.indexOnly && p.stagedOnly {
			stageChange := p.change
			stageChange.Path = p.repoRelPath
			if err := repoFolder.GitStage(ctx, stageChange, false); err != nil {
				return modified, err
			}
		}
	}
	return modified, nil
}

func applyWorkspaceTextEdits(text string, edits []workspace.TextEdit) (string, bool) {
	if len(edits) == 0 {
		return text, false
	}
	index := workspace.IndexText(text)
	type byteEdit struct {
		start, end int
		newText    string
	}
	converted := make([]byteEdit, 0, len(edits))
	for _, e := range edits {
		s := index.Offset(e.Start)
		end := index.Offset(e.End)
		if s < 0 || end < s || end > len(text) {
			return text, false
		}
		converted = append(converted, byteEdit{start: s, end: end, newText: e.Text})
	}
	slices.SortFunc(converted, func(a, b byteEdit) int {
		if a.start != b.start {
			return b.start - a.start
		}
		return b.end - a.end
	})
	out := text
	for _, e := range converted {
		out = out[:e.start] + e.newText + out[e.end:]
	}
	return out, out != text
}

func (w *workbench) reloadCleanTabsFromDisk(tree *projectTree, relPaths []string) {
	if len(relPaths) == 0 || tree == nil || w.project.Get() != tree {
		return
	}
	wanted := make(map[string]bool, len(relPaths))
	for _, p := range relPaths {
		wanted[filepath.ToSlash(p)] = true
	}
	for _, tab := range w.allTabs() {
		if tab == nil || tab.disk == nil || tab.dirty.Get() || tab.saving.Get() {
			continue
		}
		if !wanted[filepath.ToSlash(tab.path.Get())] {
			continue
		}
		b, baseline, prevText := tab, tab.disk, tab.text
		go func() {
			next, err := baseline.ReadEditorCurrent()
			if err != nil {
				return
			}
			w.cx.Post(func() {
				open := w.allTabs()
				if w.project.Get() != tree || !slices.ContainsFunc(open, func(t *buffer) bool { return t.document == b.document }) ||
					b.saving.Get() || b.dirty.Get() || b.disk != baseline || b.text != prevText || w.closing.Get() {
					return
				}
				w.useDiskVersion(b.document, open, next, false)
			})
		}()
	}
}

type commitTestResult uint8

const (
	commitTestSucceeded commitTestResult = iota
	commitTestFailed
	commitTestStopped
	commitTestStartFailed
)

func (w *workbench) runCommitTestsBlocking(ctx context.Context, tree *projectTree, cfg goRunConfig) (commitTestResult, error) {
	if cfg.TypeID == "compound" || cfg.TypeID == "unity-editor" || isBuildOnlyRunConfig(cfg) {
		return commitTestStartFailed, nil
	}
	if option, ok := runConfigTypeOption(cfg.TypeID); ok && option.debugOnly {
		return commitTestStartFailed, nil
	}
	sessionCh := make(chan *goExecution, 1)
	w.cx.Post(func() {
		if ctx.Err() != nil || w.project.Get() != tree || tree.tools == nil {
			sessionCh <- nil
			return
		}
		var launched *goExecution
		runCfg := cloneRunConfig(cfg)
		runCfg.HideToolWindow = true
		runCfg.skipRerunConfirm = true
		runCfg.onLaunch = func(s *goExecution) {
			launched = s
		}
		w.startExecution(tree, runCfg)
		sessionCh <- launched
	})
	var session *goExecution
	select {
	case session = <-sessionCh:
	case <-ctx.Done():
		return commitTestStopped, nil
	}
	if session == nil {
		if ctx.Err() != nil {
			return commitTestStopped, nil
		}
		return commitTestStartFailed, nil
	}
	select {
	case <-session.done:
	case <-ctx.Done():
		session.cancel()
		return commitTestStopped, nil
	}
	switch executionOutcome(session.outcome.Load()) {
	case executionOutcomeSucceeded:
		return commitTestSucceeded, nil
	case executionOutcomeStopped:
		return commitTestStopped, nil
	default:
		return commitTestFailed, nil
	}
}

func (w *workbench) executeGitCommit(tree *projectTree, attempt gitCommitAttempt, previous *gitCommitFeedback, operation gitCommitOperation) {
	g := tree.git
	onlyChecks := operation == gitCommitChecksOnly
	var options workspace.GitCommitChecksOptions
	options.CheckOnly = onlyChecks
	options.Amend = attempt.amend
	options.NoVerify = !attempt.runHooks
	options.Author = attempt.author
	if normalized, ok := workspace.NormalizeGitAuthorDate(attempt.authorDate, time.Local); ok {
		options.AuthorDate = normalized
	}
	options.SignOff = attempt.signOff
	signCommitVal := attempt.signCommit
	options.SignCommit = &signCommitVal
	options.Warnings = attempt.warnings
	options.RecordRevision = operation == gitCommitAndPush
	if attempt.check {
		settings := workspace.NormalizeTODOSettings(attempt.todo)
		options.GitCommitTODORules = workspace.GitCommitTODORules{Scanner: workspace.NewTODOScanner(settings), Keywords: todoFilterKeywords(settings, attempt.filter)}
	}
	goplsExecutable := w.resolveGoplsExecutable(tree)
	if attempt.analyze {
		options.AnalyzeCode = func(ctx context.Context, files map[string]string) ([]workspace.GitCommitCodeIssue, error) {
			return analyzeCommitGo(ctx, tree, goplsExecutable, files)
		}
	}
	options.AfterCommit = operation == gitCommitLocal && attempt.after && (previous == nil || previous.after)
	if !onlyChecks && previous != nil && previous.after == options.AfterCommit && previous.review.HasProblems() {
		options.Accepted = previous.review
	}
	var modPlans []commitFileModPlan
	if !onlyChecks {
		modPlans = w.snapshotCommitModificationPlans(tree, attempt)
	}
	var testCfg goRunConfig
	var hasTestCfg bool
	if attempt.runTests {
		testCfg, hasTestCfg = w.resolveCommitTestConfig(tree, attempt.testConfigID)
	}
	runTestsBefore := hasTestCfg && !options.AfterCommit &&
		(onlyChecks || previous == nil || previous.review == nil || previous.review.TestFailure == "")

	g.commitFeedback.Set(nil)
	g.commitChecking.Set(onlyChecks || (attempt.check || attempt.analyze || runTestsBefore) && !options.AfterCommit)
	var result workspace.GitCommitOutcome
	var modifiedPaths []string
	var refreshedStatus *workspace.GitStatus
	var postCommitStatus *workspace.GitStatus
	w.gitMutation(tree, func(ctx context.Context) error {
		var err error
		var status workspace.GitStatus
		if attempt.status != nil {
			status = *attempt.status
		}
		commitFiles := slices.Clone(attempt.files)
		if len(modPlans) > 0 {
			var modErr error
			modifiedPaths, modErr = w.runCommitModifications(ctx, tree, modPlans, attempt, goplsExecutable)
			if modErr != nil {
				return modErr
			}
			if len(modifiedPaths) > 0 {
				fresh, statusErr := tree.root.GitStatus(ctx)
				if statusErr != nil {
					return statusErr
				}
				modSet := make(map[string]bool, len(modifiedPaths))
				for _, p := range modifiedPaths {
					modSet[p] = true
				}
				// Verify that no staged entry outside modifiedPaths changed externally.
				if fresh.Branch != status.Branch || !workspace.GitIndexSnapshotMatchesExcept(status.Index, fresh.Index, modSet) {
					return workspace.ErrGitIndexChanged
				}
				status = fresh
				copyFresh := fresh
				refreshedStatus = &copyFresh
				byPath := make(map[string]workspace.GitChange, len(fresh.Changes))
				for _, ch := range fresh.Changes {
					byPath[ch.Path] = ch
				}
				rebuilt := make([]workspace.GitCommitFile, 0, len(commitFiles))
				for _, f := range commitFiles {
					ch, ok := byPath[f.Change.Path]
					if !ok {
						continue
					}
					if attempt.indexOnly {
						if ch.Staged() {
							rebuilt = append(rebuilt, workspace.GitCommitFile{Change: ch})
						}
					} else {
						rebuilt = append(rebuilt, workspace.GitCommitFile{
							Change:      ch,
							WorkingTree: f.WorkingTree,
						})
					}
				}
				commitFiles = rebuilt
				if len(commitFiles) == 0 && !attempt.amend {
					return errCommitNoChangesAfterModify
				}
			}
		}
		if runTestsBefore {
			testOutcome, testErr := w.runCommitTestsBlocking(ctx, tree, testCfg)
			if testErr != nil {
				return testErr
			}
			if testOutcome != commitTestSucceeded {
				checkOpts := options
				checkOpts.CheckOnly = true
				checkResult, checkErr := tree.root.GitCommitWithChecks(ctx, status, commitFiles, attempt.message, attempt.indexOnly, checkOpts)
				if checkErr != nil {
					return checkErr
				}
				if checkResult.Review == nil {
					checkResult.Review = &workspace.GitCommitReview{}
				}
				checkResult.Review.TestFailure = testCfg.Name
				checkResult.Review.TestStopped = testOutcome == commitTestStopped
				result = checkResult
				return nil
			}
		}
		result, err = tree.root.GitCommitWithChecks(ctx, status, commitFiles, attempt.message, attempt.indexOnly, options)
		if result.Committed {
			if post, statusErr := tree.root.GitStatus(ctx); statusErr == nil {
				postCommitStatus = &post
			}
		}
		return err
	}, func(err error) {
		g.commitChecking.Set(false)
		if len(modifiedPaths) > 0 {
			w.reloadCleanTabsFromDisk(tree, modifiedPaths)
		}
		if result.Committed {
			if postCommitStatus != nil {
				w.updateGitChanges(g, *postCommitStatus, g.useStagingArea(), g.conflicts.Get().context, false, workspace.GitPendingChangelist{})
			}
			w.finishGitCommit(tree, attempt)
			if w.openDialog.Get() == gitCommitDialogID {
				w.openDialog.Set("")
			}
			if result.Revision != "" && options.AfterCommit {
				w.checkCommittedChanges(tree, result.Revision, options)
			}
			if hasTestCfg && options.AfterCommit {
				runCfg := cloneRunConfig(testCfg)
				runCfg.skipRerunConfirm = true
				w.startExecution(tree, runCfg)
			}
			if err == nil && operation == gitCommitAndPush {
				w.pushAfterCommit(tree, result.Revision)
			}
		} else if err == nil && (onlyChecks || result.Review.HasProblems()) && (len(modifiedPaths) > 0 || attempt.matches(w.commitAttempt(tree))) {
			if refreshedStatus != nil {
				g.status.Set(refreshedStatus)
			}
			g.commitFeedback.Set(&gitCommitFeedback{attempt: w.commitAttempt(tree), review: result.Review, after: options.AfterCommit})
		} else if err != nil {
			if options.Accepted != nil && attempt.matches(w.commitAttempt(tree)) {
				g.commitFeedback.Set(previous)
			}
			msg := w.gitError(err)
			if errors.Is(err, errCommitNoChangesAfterModify) {
				msg = locales.For(w.cx).GitCommitNoChangesAfterModify()
				g.errorMessage.Set(msg)
			}
			w.notify(tree, icons.Error, locales.For(w.cx).GitCommitFailedTitle(), msg)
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
	g.commitAmendBeforeAuthor = ""
	g.commitAmendBeforeAuthorDate = ""
	g.commitAmendAuthor = ""
	if attempt.amend {
		g.commitAuthor.Set("")
		g.commitAuthorDate.Set("")
	}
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

func analyzeCommitGo(owner context.Context, tree *projectTree, goplsExecutable string, files map[string]string) ([]workspace.GitCommitCodeIssue, error) {
	ctx, cancel := context.WithTimeout(owner, 12*time.Second)
	defer cancel()
	client, err := gols.StartWithExecutable(ctx, tree.root.Path, tree.goCache, goplsExecutable, tree.root.GoSettings(), nil)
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
