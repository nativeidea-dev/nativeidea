package workbench

import (
	"context"
	"errors"
	"strconv"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const gitDropDialogID = "git-drop-commits"

type gitDropDialog struct {
	tree           *projectTree
	invoker        *core.Ref
	title, message string
	review         workspace.GitDropReview
	commits        []workspace.GitCommit
}

func (w *workbench) dropGitLogCommits(tree *projectTree, commits []workspace.GitCommit) {
	if !w.canApplyGitLogCommits(tree, commits) || tree.git.head.Get().Branch == "" {
		return
	}
	ctx := tree.tools
	invoker := core.FocusedRef(w.cx)
	if ctx == nil {
		return
	}
	go func() {
		review, err := tree.root.GitReviewDropCommits(ctx, gitCommitHashes(commits))
		w.cx.Post(func() {
			if ctx.Err() != nil || !w.canApplyGitLogCommits(tree, commits) {
				return
			}
			tr := locales.For(w.cx)
			title, message := tr.GitDropCommits(), tr.GitDropCommitsPrompt(strconv.Itoa(len(commits)))
			if len(commits) == 1 {
				title, message = tr.GitDropCommit(), tr.GitDropCommitPrompt(commits[0].Short, commits[0].Subject)
			}
			if err != nil {
				w.notify(tree, icons.Warning, title, w.gitDropError(err))
				return
			}
			d := &gitDropDialog{tree: tree, invoker: invoker, title: title, message: message, review: review, commits: commits}
			if review.PublishedBranch() != "" || w.gitConfirmationFor(tree.root.Path).ConfirmDrop == confirmationOn {
				w.gitDropDialog = d
				w.openDialog.Set(gitDropDialogID)
				return
			}
			w.applyGitDrop(d)
		})
	}()
}

func (w *workbench) gitDropError(err error) string {
	tr := locales.For(w.cx)
	var protected *workspace.GitProtectedHistoryError
	switch {
	case errors.As(err, &protected):
		return tr.GitDropProtected(protected.Branch)
	case errors.Is(err, workspace.ErrGitDropNotOnBranch):
		return tr.GitDropNotOnBranch()
	case errors.Is(err, workspace.ErrGitDropLastCommit):
		return tr.GitDropLastCommit()
	case errors.Is(err, workspace.ErrGitDropDetached):
		return tr.GitDropDetached()
	default:
		return w.gitError(err)
	}
}

func (w *workbench) applyGitDrop(d *gitDropDialog) {
	tree := d.tree
	w.saveBeforeClose(w.allTabs(), func(clean bool) {
		if !clean || !w.canApplyGitLogCommits(tree, d.commits) {
			return
		}
		w.gitMutation(tree, func(ctx context.Context) error {
			return tree.root.GitDropCommits(ctx, d.review)
		}, func(err error) {
			w.syncProject(tree)
			tr := locales.For(w.cx)
			var stash *workspace.GitUpdateStashError
			var conflict *workspace.GitOperationConflictError
			switch {
			case err == nil:
				if len(d.commits) == 1 {
					w.notify(tree, icons.Info, tr.GitDroppedCommit(d.commits[0].Short), "")
				} else {
					w.notify(tree, icons.Info, tr.GitDroppedCommits(strconv.Itoa(len(d.commits))), "")
				}
			case errors.As(err, &stash):
				w.notify(tree, icons.Warning, tr.GitCheckoutStashSaved(stash.Stash), w.gitError(stash.Cause))
				if stash.Conflicts {
					stashName := stash.Stash
					if errors.As(stash.Cause, &conflict) {
						stashName = ""
					}
					w.showGitConflicts(tree, stashName)
				}
			case errors.As(err, &conflict):
				w.showGitConflicts(tree, "")
			default:
				w.notify(tree, icons.Warning, d.title, w.gitDropError(err))
			}
		})
	})
}

func (w *workbench) gitDropView(cx *core.Scope) core.Node {
	return core.Show{When: func() bool { return w.openDialog.Get() == gitDropDialogID }, Then: func(cx *core.Scope) core.Node {
		d, tr := w.gitDropDialog, locales.For(cx)
		valid := func() bool { return w.project.Get() == d.tree && d.tree.trusted.Get() && !w.closing.Get() }
		close := func() {
			w.gitDropDialog = nil
			w.openDialog.Set("")
			cx.Post(func() {
				if w.project.Get() == d.tree && w.openDialog.Get() == "" && d.invoker != nil {
					d.invoker.Focus()
				}
			})
		}
		cx.Effect(func() {
			if !valid() {
				close()
			}
		})
		remember := core.NewSignal(cx, false)
		accept := func() {
			if !valid() {
				return
			}
			close()
			if remember.Get() {
				w.rememberGitConfirmation(d.tree.root.Path,
					func(p gitConfirmationValues) bool { return p.ConfirmDrop != confirmationDefault },
					func(p *gitConfirmationValues) { p.ConfirmDrop = confirmationOff })
			}
			w.applyGitDrop(d)
		}
		title := func() string { return d.title }
		body := []core.Node{core.Text{Content: d.message}}
		if branch := d.review.PublishedBranch(); branch != "" {
			body = append(body, core.Text{Content: tr.GitDropPublished(branch)})
		}
		if w.gitConfirmationFor(d.tree.root.Path).ConfirmDrop == confirmationOn {
			body = append(body, welcomeCheckbox(cx, "git-drop.remember", tr.SettingsGitDontAsk, remember.Get, remember.Set))
		}
		body = append(body, gitDialogButtons(
			ui.Button{TestID: "git-drop.cancel", Text: tr.Cancel(), Variant: ui.ButtonOutline, OnPress: close},
			ui.Button{TestID: "git-drop.apply", Text: tr.GitDrop(), OnPress: accept},
		))
		dialog := centeredDialog(cx, 480)
		dialog.TestID, dialog.LabelFunc, dialog.DefaultOpen = gitDropDialogID, title, true
		dialog.NoCloseOnEscape, dialog.OnCancel = true, close
		dialog.Children = []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, func() { core.TriggerBack(cx) })
				return centeredDialogTitle(cx, title, close, nil)
			}),
			core.View{Style: core.Style{Gap: 12, Padding: core.Edges{Top: 6, Right: 14, Bottom: 12, Left: 14}}, Children: body},
		}
		return dialog
	}}
}
