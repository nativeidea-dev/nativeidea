package workbench

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	gitContinueRebaseID = "vcs.rebase.continue"
	gitAbortRebaseID    = "vcs.rebase.abort"
	gitSkipRebaseID     = "vcs.rebase.skip"
	gitAbortMergeID     = "vcs.merge.abort"
)

type gitOperationState struct {
	repo                 *workspace.Folder
	context              workspace.GitConflictContext
	unresolved, resolved int
}

func (s gitOperationState) folder(tree *projectTree) *workspace.Folder {
	if s.repo != nil {
		return s.repo
	}
	if tree != nil {
		return tree.root
	}
	return nil
}

type gitOperationAction struct {
	operation, id string
	control       workspace.GitOperationControl
	label         func(locales.Messages) string
}

var gitControls = []gitOperationAction{
	{"merge", gitAbortMergeID, workspace.GitAbortOperation, locales.Messages.GitAbortMerge},
	{"rebase", gitContinueRebaseID, workspace.GitContinueOperation, locales.Messages.GitContinueRebase},
	{"rebase", gitAbortRebaseID, workspace.GitAbortOperation, locales.Messages.GitAbortRebase},
	{"rebase", gitSkipRebaseID, workspace.GitSkipOperation, locales.Messages.GitSkipRebase},
	{"cherry-pick", "vcs.cherryPick.continue", workspace.GitContinueOperation, locales.Messages.GitContinueCherryPick},
	{"cherry-pick", "vcs.cherryPick.abort", workspace.GitAbortOperation, locales.Messages.GitAbortCherryPick},
	{"revert", "vcs.revert.continue", workspace.GitContinueOperation, locales.Messages.GitContinueRevert},
	{"revert", "vcs.revert.abort", workspace.GitAbortOperation, locales.Messages.GitAbortRevert},
	{"am", "vcs.am.continue", workspace.GitContinueOperation, locales.Messages.GitContinueAm},
	{"am", "vcs.am.abort", workspace.GitAbortOperation, locales.Messages.GitAbortAm},
}

func (w *workbench) gitOperationActions() actionCatalog {
	var entries actionCatalog
	for _, control := range gitControls {
		entries = append(entries, workbenchAction{id: control.id, label: control.label, menu: locales.Messages.Git,
			reason: func(tr locales.Messages) string {
				if why := w.trustedProjectReason(tr); why != "" {
					return why
				}
				g := w.project.Get().git
				state := g.conflicts.Get()
				switch {
				case g.busy.Get():
					return tr.GitOperationInProgress()
				case state.context.Operation != control.operation:
					return tr.GitNoOperation()
				case control.control == workspace.GitContinueOperation && state.unresolved != 0:
					return tr.GitResolveBeforeContinuing()
				}
				return ""
			}, run: func() {
				tree := w.project.Get()
				state := tree.git.conflicts.Get()
				w.controlGitOperationFor(tree, state.folder(tree), state.context, control.control, control.label(locales.For(w.cx)))
			}})
	}
	return entries
}

func (w *workbench) gitOperationWidget(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	state := tree.git.conflicts
	active := tree.git.activeOp
	return core.Dynamic(func(cx *core.Scope) core.Node {
		status := state.Get()
		op := active.Get()
		var buttons []core.Node
		if op != nil {
			text := op.label
			if op.cancelling {
				text = tr.GitSyncCancelling()
			} else if op.stage != "" {
				text = op.label + " " + op.stage
			}
			cancelBtn := mergeButton(cx, "git.operation.cancel", tr.GitSyncCancel(), icons.Close,
				func() { w.cancelGitActiveOperation(tree) }, func() bool { return op.cancelling })
			buttons = append(buttons, core.View{
				TestID: "git.operation.progress",
				Role:   core.RoleStatus,
				Style:  row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(0, 6), AlignItems: core.AlignCenter}),
				Children: []core.Node{
					ui.Spinner{Size: 12, Label: op.label},
					core.Text{
						TestID:    "git.operation.progress-text",
						Content:   text,
						MaxLines:  1,
						Style:     core.Style{MaxWidth: core.Pt(240), FontSize: labelSize},
						StyleFunc: ui.Colored(role(cx, "textMuted")),
					},
					cancelBtn,
				},
			})
		}
		if status.unresolved != 0 || status.resolved != 0 {
			label, icon := tr.GitResolveConflicts(), icons.GitResolve
			if status.unresolved == 0 {
				label, icon = tr.GitReviewResolved(), icons.Check
			}
			buttons = append(buttons, mergeButton(cx, "git.operation.conflicts", label, icon,
				func() { w.runAction(gitResolveConflictsID) }, tree.git.busy.Get))
		}
		for _, entry := range gitControls {
			if entry.operation != status.context.Operation || entry.control == workspace.GitSkipOperation ||
				entry.control == workspace.GitContinueOperation && status.unresolved != 0 {
				continue
			}
			icon := icons.GitResolve
			if entry.control == workspace.GitAbortOperation {
				icon = icons.GitAbort
			}
			buttons = append(buttons, mergeButton(cx, entry.id, entry.label(tr), icon,
				func() { w.runAction(entry.id) }, func() bool { return tree.git.busy.Get() || !tree.trusted.Get() }))
		}
		if len(buttons) == 0 {
			return nil
		}
		return core.View{Style: row.Merge(core.Style{Gap: 2}), Children: buttons}
	})
}

func (w *workbench) integrateGitBranch(d *gitBranchDialog, head workspace.GitHead, target workspace.GitRef, rebase bool) {
	tree := d.tree
	current := func() bool {
		return w.project.Get() == tree && w.branchDialog == d && w.openDialog.Get() == gitBranchesID &&
			tree.trusted.Get() && !tree.git.busy.Get() && !w.closing.Get()
	}
	if !current() || d.saving {
		return
	}
	d.saving = true
	w.saveBeforeClose(w.allTabs(), func(clean bool) {
		d.saving = false
		if !clean || !current() {
			return
		}
		w.gitMutation(tree, func(ctx context.Context) error {
			return tree.root.GitIntegrateBranch(ctx, head, target, rebase)
		}, func(err error) {
			tr := locales.For(w.cx)
			w.syncProject(tree)
			var conflict *workspace.GitOperationConflictError
			switch {
			case err == nil:
				w.openDialog.Set("")
				title := tr.GitMergedBranch(target.Name, head.Branch)
				if rebase {
					title = tr.GitRebasedBranch(head.Branch, target.Name)
				}
				w.notify(tree, icons.Info, title, "")
			case errors.As(err, &conflict):
				tree.git.errorMessage.Set("")
				w.openDialog.Set("")
				w.showGitConflicts(tree, "")
			}
		})
	})
}

func (w *workbench) controlGitOperation(tree *projectTree, reviewed workspace.GitConflictContext,
	control workspace.GitOperationControl, label string) {
	w.controlGitOperationFor(tree, tree.root, reviewed, control, label)
}

func (w *workbench) controlGitOperationFor(tree *projectTree, repo *workspace.Folder, reviewed workspace.GitConflictContext,
	control workspace.GitOperationControl, label string) {
	if repo == nil {
		repo = tree.root
	}
	tr := locales.For(w.cx)
	run := func() {
		if tree != w.project.Get() || tree.git.busy.Get() || w.closing.Get() || !tree.trusted.Get() {
			return
		}
		w.saveBeforeClose(w.allTabs(), func(clean bool) {
			if !clean || tree != w.project.Get() || tree.git.busy.Get() || w.closing.Get() || !tree.trusted.Get() {
				return
			}
			w.gitMutation(tree, func(ctx context.Context) error {
				return repo.GitControlOperation(ctx, reviewed, control)
			}, func(err error) {
				w.syncProject(tree)
				var conflict *workspace.GitOperationConflictError
				var saved *workspace.GitUpdateStashError
				switch {
				case err == nil:
					if reviewed.Operation == "merge" && repo == tree.root {
						tree.git.preparedMessage.Set("")
					}
					if w.openDialog.Get() == gitResolveConflictsID {
						w.openDialog.Set("")
					}
					title := tr.GitOperationCompleted()
					if control == workspace.GitAbortOperation {
						title = tr.GitOperationAborted()
					}
					w.notify(tree, icons.Info, title, "")
				case errors.As(err, &saved):
					if w.openDialog.Get() == gitResolveConflictsID {
						w.openDialog.Set("")
					}
					w.notify(tree, icons.Warning, tr.GitCheckoutStashSaved(saved.Stash), w.gitError(saved.Cause))
					if saved.Conflicts {
						w.showGitConflictsFor(tree, repo, saved.Stash)
					}
				case errors.As(err, &conflict):
					tree.git.errorMessage.Set("")
					w.showGitConflictsFor(tree, repo, "")
				default:
					if w.openDialog.Get() != gitResolveConflictsID {
						w.notify(tree, icons.Warning, label, w.gitError(err))
					}
				}
			})
		})
	}
	switch control {
	case workspace.GitAbortOperation:
		w.confirmGitMerge(label, tr.GitAbortOperationPrompt(filepath.Base(repo.Path)), label, true, run)
	case workspace.GitSkipOperation:
		w.confirmGitMerge(label, tr.GitSkipCommitPrompt(), label, true, run)
	default:
		run()
	}
}
