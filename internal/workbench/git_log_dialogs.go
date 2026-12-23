package workbench

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const gitLogPromptDialogID = "git-log-prompt-dialog"

type gitLogPromptKind uint8

const (
	gitLogPromptGoToRef gitLogPromptKind = iota
	gitLogPromptEditMessage
	gitLogPromptSquash
	gitLogPromptFilterUser
	gitLogPromptFilterDate
	gitLogPromptFilterPaths
	gitLogPromptStashBranch
)

type gitLogPromptState struct {
	tree     *projectTree
	rootRel  string
	kind     gitLogPromptKind
	invoker  *core.Ref
	initial  string
	initial2 string
	commit   workspace.GitCommit
	commits  []workspace.GitCommit
	stash    workspace.GitStash
	onText   func(string)
	onDate   func(after, before string)
}

func (w *workbench) openGitLogPrompt(state *gitLogPromptState) {
	if state == nil || state.tree == nil || w.project.Get() != state.tree || w.openDialog.Get() != "" || w.closing.Get() {
		return
	}
	state.invoker = core.FocusedRef(w.cx)
	w.gitLogPrompt = state
	w.openDialog.Set(gitLogPromptDialogID)
}

func (w *workbench) gitLogPromptView(cx *core.Scope) core.Node {
	return core.Show{When: func() bool {
		return w.openDialog.Get() == gitLogPromptDialogID && w.gitLogPrompt != nil
	}, Then: func(cx *core.Scope) core.Node {
		d, tr := w.gitLogPrompt, locales.For(cx)
		if d == nil {
			return nil
		}
		composing := core.NewSignal(cx, false)
		busy := core.NewSignal(cx, false)
		errText := core.NewSignal(cx, "")
		isBusy := func() bool { return busy.Get() || d.tree.git.busy.Get() }
		dismiss := func() {
			w.gitLogPrompt = nil
			w.openDialog.Set("")
			w.cx.Post(func() {
				if w.project.Get() == d.tree && w.openDialog.Get() == "" && d.invoker != nil {
					d.invoker.Focus()
				}
			})
		}
		close := func() {
			if isBusy() || composing.Get() {
				return
			}
			dismiss()
		}
		cx.Effect(func() {
			if w.project.Get() != d.tree || w.closing.Get() {
				w.gitLogPrompt = nil
				w.openDialog.Set("")
			}
		})
		title := func() string {
			switch d.kind {
			case gitLogPromptGoToRef:
				return tr.GitLogGoToRef()
			case gitLogPromptEditMessage:
				return tr.GitLogEditCommitMessageTitle()
			case gitLogPromptSquash:
				return tr.GitLogSquashCommitsTitle()
			case gitLogPromptFilterUser:
				return tr.GitLogFilterUser()
			case gitLogPromptFilterDate:
				return tr.GitLogFilterDate()
			case gitLogPromptFilterPaths:
				return tr.GitLogFilterPaths()
			case gitLogPromptStashBranch:
				return tr.GitStashCreateBranchTitle()
			default:
				return tr.GitLog()
			}
		}
		val1 := core.NewSignal(cx, d.initial)
		val2 := core.NewSignal(cx, d.initial2)
		multiline := d.kind == gitLogPromptEditMessage || d.kind == gitLogPromptSquash || d.kind == gitLogPromptFilterPaths
		placeholder := func() string {
			switch d.kind {
			case gitLogPromptGoToRef:
				return tr.GitLogGoToRefPlaceholder()
			case gitLogPromptEditMessage, gitLogPromptSquash:
				return tr.CommitMessage()
			case gitLogPromptFilterUser:
				return tr.GitLogFilterUserPrompt()
			case gitLogPromptFilterPaths:
				return tr.GitLogFilterPathsPrompt()
			case gitLogPromptStashBranch:
				return tr.NewGitBranchName()
			default:
				return ""
			}
		}
		validationProblem := func() string {
			if d.kind == gitLogPromptStashBranch {
				v := strings.TrimSpace(val1.Get())
				if v != "" && !workspace.ValidGitBranchName(v) {
					return tr.InvalidGitBranchName()
				}
			}
			return ""
		}
		canSubmit := func() bool {
			if isBusy() || composing.Get() || validationProblem() != "" {
				return false
			}
			switch d.kind {
			case gitLogPromptFilterUser, gitLogPromptFilterPaths, gitLogPromptFilterDate:
				return true
			default:
				return strings.TrimSpace(val1.Get()) != ""
			}
		}
		handleRebaseResult := func(err error, successTitle string) {
			w.syncProject(d.tree)
			var stash *workspace.GitUpdateStashError
			var conflict *workspace.GitOperationConflictError
			switch {
			case err == nil:
				dismiss()
				w.notify(d.tree, icons.Info, successTitle, "")
			case errors.As(err, &stash):
				dismiss()
				w.notify(d.tree, icons.Warning, tr.GitRebase(), w.gitError(stash.Cause))
				if stash.Conflicts || errors.As(stash.Cause, &conflict) {
					d.tree.git.errorMessage.Set("")
					w.showGitConflicts(d.tree, "")
				}
			case errors.As(err, &conflict):
				dismiss()
				d.tree.git.errorMessage.Set("")
				w.showGitConflicts(d.tree, "")
			default:
				errText.Set(w.gitError(err))
			}
		}
		submit := func() {
			if !canSubmit() || w.gitLogPrompt != d {
				return
			}
			errText.Set("")
			v1, v2 := strings.TrimSpace(val1.Get()), strings.TrimSpace(val2.Get())
			switch d.kind {
			case gitLogPromptFilterUser, gitLogPromptFilterPaths:
				cb := d.onText
				close()
				if cb != nil {
					cb(v1)
				}
			case gitLogPromptFilterDate:
				cb := d.onDate
				close()
				if cb != nil {
					cb(v1, v2)
				}
			case gitLogPromptGoToRef:
				busy.Set(true)
				ctx := d.tree.ctx
				rootRel := d.rootRel
				go func() {
					repo := d.tree.root
					var err error
					if rootRel != "" && rootRel != "." {
						repo, err = d.tree.root.GitRootFolder(rootRel)
					}
					var hash string
					if err == nil {
						hash, err = repo.GitResolveRef(ctx, v1)
					}
					cx.Post(func() {
						if w.gitLogPrompt != d || w.project.Get() != d.tree {
							return
						}
						busy.Set(false)
						if err != nil {
							errText.Set(tr.GitLogGoToRefNotFound(v1))
							return
						}
						cb := d.onText
						close()
						if cb != nil {
							cb(hash)
						}
					})
				}()
			case gitLogPromptEditMessage:
				msg := strings.TrimSpace(val1.Get())
				commit := d.commit
				w.saveBeforeClose(w.allTabs(), func(clean bool) {
					if !clean || w.gitLogPrompt != d || w.project.Get() != d.tree {
						return
					}
					w.gitMutation(d.tree, func(ctx context.Context) error {
						return d.tree.root.GitEditCommitMessage(ctx, commit.Hash, msg)
					}, func(err error) {
						handleRebaseResult(err, tr.GitLogEditedCommitMessage())
					})
				})
			case gitLogPromptSquash:
				msg := strings.TrimSpace(val1.Get())
				hashes := gitCommitHashes(d.commits)
				w.saveBeforeClose(w.allTabs(), func(clean bool) {
					if !clean || w.gitLogPrompt != d || w.project.Get() != d.tree {
						return
					}
					w.gitMutation(d.tree, func(ctx context.Context) error {
						return d.tree.root.GitSquashCommits(ctx, hashes, false, msg)
					}, func(err error) {
						handleRebaseResult(err, tr.GitLogSquashedCommits())
					})
				})
			case gitLogPromptStashBranch:
				stash := d.stash
				branchName := v1
				w.saveBeforeClose(w.allTabs(), func(clean bool) {
					if !clean || w.gitLogPrompt != d || w.project.Get() != d.tree {
						return
					}
					w.gitMutation(d.tree, func(ctx context.Context) error {
						return d.tree.root.GitUseStash(ctx, stash, workspace.GitStashBranch, false, branchName)
					}, func(err error) {
						if err != nil {
							errText.Set(w.gitError(err))
							return
						}
						w.syncProject(d.tree)
						dismiss()
						w.notify(d.tree, icons.Info, tr.GitCheckedOut(branchName), "")
					})
				})
			}
		}
		submitLabel := func() string {
			switch d.kind {
			case gitLogPromptStashBranch:
				return tr.GitUnstashCreateBranch()
			case gitLogPromptSquash:
				return tr.GitLogSquashCommitsTitle()
			default:
				return tr.Ok()
			}
		}
		var fields []core.Node
		if d.kind == gitLogPromptFilterDate {
			fields = append(fields,
				core.Text{ContentFunc: tr.GitLogDateAfter, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				ui.Input{TestID: "git-log-prompt.after", LabelFunc: tr.GitLogDateAfter, PlaceholderFunc: tr.GitLogDateAfter,
					AutoFocus: true, NoAutoCorrect: true, Value: val1.Get, OnChange: val1.Set, Disabled: isBusy,
					OnCompositionChange: func(e core.Composition) { composing.Set(e.Composing) },
					OnSubmit:            func(string) { submit() }},
				core.Text{ContentFunc: tr.GitLogDateBefore, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				ui.Input{TestID: "git-log-prompt.before", LabelFunc: tr.GitLogDateBefore, PlaceholderFunc: tr.GitLogDateBefore,
					NoAutoCorrect: true, Value: val2.Get, OnChange: val2.Set, Disabled: isBusy,
					OnCompositionChange: func(e core.Composition) { composing.Set(e.Composing) },
					OnSubmit:            func(string) { submit() }},
			)
		} else {
			input := ui.Input{
				TestID: "git-log-prompt.input", LabelFunc: title, PlaceholderFunc: placeholder,
				AutoFocus: true, NoAutoCorrect: true, Multiline: multiline,
				Value: val1.Get, OnChange: val1.Set, Disabled: isBusy,
				OnCompositionChange: func(e core.Composition) { composing.Set(e.Composing) },
			}
			if multiline {
				input.Style = core.Style{Height: core.Pt(110)}
			} else {
				input.SubmitBehavior = core.SubmitBehaviorSubmit
				input.OnSubmit = func(string) { submit() }
			}
			fields = append(fields, input)
		}
		fields = append(fields,
			core.Show{When: func() bool { return validationProblem() != "" }, Then: func(cx *core.Scope) core.Node {
				return core.Text{ContentFunc: validationProblem, StyleFunc: ui.Colored(role(cx, "danger"))}
			}},
			notice(cx, "git-log-prompt.error", errText),
			gitDialogButtons(
				ui.Button{TestID: "git-log-prompt.cancel", TextFunc: tr.Cancel, Variant: ui.ButtonOutline, Disabled: isBusy, OnPress: close},
				ui.Button{TestID: "git-log-prompt.apply", TextFunc: submitLabel, Variant: ui.ButtonPrimary,
					Disabled: func() bool { return !canSubmit() }, OnPress: submit},
			),
		)
		dialog := centeredDialog(cx, 480)
		dialog.TestID, dialog.LabelFunc, dialog.DefaultOpen = gitLogPromptDialogID, title, true
		dialog.NoCloseOnEscape, dialog.OnCancel = true, close
		dialog.Children = []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				if !isBusy() && !composing.Get() && w.alertDialog.Get() == nil {
					cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, close)
					if multiline {
						cx.OnKeyWith("ctrl+enter", core.KeyOptions{When: core.KeyAlways}, submit)
						cx.OnKeyWith("mod+enter", core.KeyOptions{When: core.KeyAlways}, submit)
					}
				}
				return centeredDialogTitle(cx, title, close, isBusy)
			}),
			core.View{Style: core.Style{Gap: 8, Padding: core.Edges{Top: 8, Right: 14, Bottom: 12, Left: 14}}, Children: fields},
		}
		return dialog
	}}
}

func (w *workbench) openGitEditCommitMessage(tree *projectTree, commit workspace.GitCommit) {
	if tree == nil || commit.Hash == "" || w.gitWriteReason(locales.For(w.cx)) != "" {
		return
	}
	if head := tree.git.head.Get(); head == nil || head.Branch == "" {
		return
	}
	ctx := tree.ctx
	go func() {
		details, err := tree.root.GitCommitDetails(ctx, commit.Hash)
		w.cx.Post(func() {
			if ctx.Err() != nil || w.project.Get() != tree {
				return
			}
			msg := commit.Subject
			if err == nil && details.Message != "" {
				msg = details.Message
			}
			w.openGitLogPrompt(&gitLogPromptState{
				tree:    tree,
				kind:    gitLogPromptEditMessage,
				commit:  commit,
				initial: msg,
			})
		})
	}()
}

func (w *workbench) openGitSquashCommits(tree *projectTree, commits []workspace.GitCommit) {
	if tree == nil || len(commits) == 0 || !w.canApplyGitLogCommits(tree, commits) || tree.git.head.Get().Branch == "" {
		return
	}
	// Build default combined message ordered oldest-first.
	ordered := slices.Clone(commits)
	slices.Reverse(ordered)
	var parts []string
	for _, c := range ordered {
		if s := strings.TrimSpace(c.Subject); s != "" {
			parts = append(parts, s)
		}
	}
	w.openGitLogPrompt(&gitLogPromptState{
		tree:    tree,
		kind:    gitLogPromptSquash,
		commits: commits,
		initial: strings.Join(parts, "\n\n"),
	})
}

func (w *workbench) fixupGitCommits(tree *projectTree, commits []workspace.GitCommit) {
	if tree == nil || len(commits) == 0 || !w.canApplyGitLogCommits(tree, commits) || tree.git.head.Get().Branch == "" {
		return
	}
	hashes := gitCommitHashes(commits)
	tr := locales.For(w.cx)
	w.saveBeforeClose(w.allTabs(), func(clean bool) {
		if !clean || !w.canApplyGitLogCommits(tree, commits) {
			return
		}
		w.gitMutation(tree, func(ctx context.Context) error {
			return tree.root.GitSquashCommits(ctx, hashes, true, "")
		}, func(err error) {
			w.syncProject(tree)
			var stash *workspace.GitUpdateStashError
			var conflict *workspace.GitOperationConflictError
			switch {
			case err == nil:
				w.notify(tree, icons.Info, tr.GitLogSquashedCommits(), "")
			case errors.As(err, &stash):
				w.notify(tree, icons.Warning, tr.GitLogFixupCommit(), w.gitError(stash.Cause))
				if stash.Conflicts || errors.As(stash.Cause, &conflict) {
					tree.git.errorMessage.Set("")
					w.showGitConflicts(tree, "")
				}
			case errors.As(err, &conflict):
				tree.git.errorMessage.Set("")
				w.showGitConflicts(tree, "")
			default:
				w.notify(tree, icons.Warning, tr.GitLogFixupCommit(), w.gitDropError(err))
			}
		})
	})
}

func (w *workbench) undoGitCommit(tree *projectTree, commit workspace.GitCommit) {
	if tree == nil || commit.Hash == "" || len(commit.Parents) != 1 || w.gitWriteReason(locales.For(w.cx)) != "" {
		return
	}
	tr := locales.For(w.cx)
	w.openConfirmDialog(tr.GitLogUndoCommit(), tr.GitLogUndoCommitPrompt(commit.Short, commit.Subject), tr.Ok(), false, func() {
		w.saveBeforeClose(w.allTabs(), func(clean bool) {
			if !clean || w.project.Get() != tree || w.gitWriteReason(tr) != "" {
				return
			}
			w.gitMutation(tree, func(ctx context.Context) error {
				return tree.root.GitUndoCommit(ctx, commit.Hash)
			}, func(err error) {
				w.syncProject(tree)
				if err == nil {
					w.notify(tree, icons.Info, tr.GitLogUndidCommit(commit.Short), "")
				} else {
					w.notify(tree, icons.Warning, tr.GitLogUndoCommit(), w.gitDropError(err))
				}
			})
		})
	})
}

func (w *workbench) checkoutGitCommitDirect(tree *projectTree, commit workspace.GitCommit) {
	if tree == nil || commit.Hash == "" || w.gitWriteReason(locales.For(w.cx)) != "" {
		return
	}
	tr := locales.For(w.cx)
	w.saveBeforeClose(w.allTabs(), func(clean bool) {
		if !clean || w.project.Get() != tree || w.gitWriteReason(tr) != "" {
			return
		}
		w.gitMutation(tree, func(ctx context.Context) error {
			return tree.root.GitCheckoutRevision(ctx, commit.Hash, workspace.GitCheckoutNormal, nil)
		}, func(err error) {
			w.syncProject(tree)
			if err == nil {
				w.notify(tree, icons.Info, tr.GitCheckedOut(commit.Short), "")
			}
		})
	})
}

func (w *workbench) openGitNewBranchFromCommit(tree *projectTree, commit workspace.GitCommit) {
	if tree == nil || commit.Hash == "" || w.gitWriteReason(locales.For(w.cx)) != "" {
		return
	}
	w.showGitBranches(&gitBranchForm{
		source: workspace.GitRef{
			Name:     commit.Short,
			FullName: commit.Hash,
			Tip:      commit.Hash,
		},
		emptyInitial: true,
	})
}

func (w *workbench) openGitPushUpToCommit(tree *projectTree, commit workspace.GitCommit) {
	if tree == nil || commit.Hash == "" || w.gitMultiRootWriteReason(locales.For(w.cx)) != "" {
		return
	}
	w.showGitRemoteDialog(gitPushID)
	if w.remoteDialog != nil {
		w.remoteDialog.sourceCommit = commit.Hash
	}
}

func (w *workbench) openGitCompareCommitWithLocal(tree *projectTree, commit workspace.GitCommit, path string) {
	w.openGitCompareCommitWithLocalInRoot(tree, "", commit, path, path)
}

func (w *workbench) openGitCompareCommitWithLocalInRoot(tree *projectTree, rootRel string, commit workspace.GitCommit, repoPath, projectPath string) {
	if tree == nil || commit.Hash == "" {
		return
	}
	display := projectPath
	if display == "" {
		display = repoPath
	}
	if display == "" {
		display = commit.Short
	}
	loadInRepo := func(ctx context.Context, opts workspace.GitDiffOptions) (string, error) {
		repo := tree.root
		if rootRel != "" && rootRel != "." {
			sub, err := tree.root.GitRootFolder(rootRel)
			if err != nil {
				return "", err
			}
			repo = sub
		}
		return repo.GitCompareCommitWithLocal(ctx, commit.Hash, repoPath, opts)
	}
	w.openGitFileDiff(&gitFileDiff{
		tree:        tree,
		key:         "commit-local\x00" + rootRel + "\x00" + commit.Hash + "\x00" + repoPath,
		path:        display,
		localPath:   projectPath,
		id:          "git-file-diff.patch",
		beforeLabel: commit.Short,
		afterLabel:  locales.For(w.cx).GitLocalVersion(),
		load: func(ctx context.Context) (string, error) {
			return loadInRepo(ctx, workspace.GitDiffOptions{})
		},
		loadWithOptions: loadInRepo,
	})
}
