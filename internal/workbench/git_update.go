package workbench

import (
	"context"
	"errors"
	"maps"
	"path/filepath"
	"strconv"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) showGitUpdate() {
	tree := w.project.Get()
	if tree == nil || tree.tools == nil || !tree.trusted.Get() || tree.git.busy.Get() {
		return
	}
	rebase := w.gitProjectSettings(tree.root.Path).rebaseOnUpdate()
	if w.gitConfirmationFor(tree.root.Path).UpdateOptions == confirmationOn {
		w.showGitRemoteDialog(gitUpdateID)
		return
	}
	ctx := tree.tools
	roots := gitEffectiveRoots(tree)
	if len(roots) == 0 {
		roots = []workspace.GitRoot{{Relative: w.initialGitRoot(tree, nil)}}
	}
	type rootTarget struct {
		relative string
		repo     *workspace.Folder
		state    workspace.GitRemoteState
	}
	go func() {
		var targets []rootTarget
		var firstErr error
		for _, root := range roots {
			if ctx.Err() != nil {
				return
			}
			repo, err := tree.root.GitRootFolder(root.Relative)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			state, err := repo.GitRemoteState(ctx)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			if state.Upstream.Name != "" {
				targets = append(targets, rootTarget{relative: root.Relative, repo: repo, state: state})
			}
		}
		w.cx.Post(func() {
			if ctx.Err() != nil || tree != w.project.Get() || w.openDialog.Get() != "" || w.closing.Get() {
				return
			}
			tr := locales.For(w.cx)
			switch {
			case len(targets) == 0 && firstErr != nil:
				w.notify(tree, icons.Warning, tr.GitUpdateProjectTitle(), w.gitError(firstErr))
			case len(targets) == 0:
				w.notify(tree, icons.Warning, tr.GitUpdateProjectTitle(), tr.GitUpdateNoUpstream())
			case len(targets) == 1:
				w.updateGitProject(tree, targets[0].repo, nil, targets[0].state, rebase, false)
			default:
				pairs := make([]gitUpdateTarget, len(targets))
				for i, item := range targets {
					pairs[i] = gitUpdateTarget{relative: item.relative, repo: item.repo, state: item.state}
				}
				w.updateGitProjectRoots(tree, pairs, rebase)
			}
		})
	}()
}

type gitUpdateTarget struct {
	relative string
	repo     *workspace.Folder
	state    workspace.GitRemoteState
}

func (w *workbench) updateGitProjectRoots(tree *projectTree, targets []gitUpdateTarget, rebase bool) {
	if len(targets) == 0 {
		return
	}
	w.saveBeforeClose(w.allTabs(), func(clean bool) {
		if !clean || w.project.Get() != tree || tree.git.busy.Get() || w.closing.Get() || !tree.trusted.Get() {
			return
		}
		tr := locales.For(w.cx)
		var failedRepo *workspace.Folder
		var failedLabel string
		total := len(targets)
		updated := 0
		w.gitCancellableMutation(tree, tr.GitUpdateRunning(), func(ctx context.Context) error {
			for _, target := range targets {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if err := target.repo.GitUpdate(ctx, target.state, rebase); err != nil {
					failedRepo = target.repo
					failedLabel = target.relative
					if failedLabel == "" || failedLabel == "." {
						failedLabel = filepath.Base(tree.root.Path)
					}
					return err
				}
				updated++
			}
			return nil
		}, func(err error) {
			var conflict *workspace.GitOperationConflictError
			var saved *workspace.GitUpdateStashError
			w.syncProject(tree)
			partialTitle := func(fallback string) string {
				if updated > 0 && failedLabel != "" {
					return tr.GitUpdatedRepositoriesPartial(strconv.Itoa(updated), strconv.Itoa(total), failedLabel)
				}
				return fallback
			}
			switch {
			case err == nil:
				w.notify(tree, icons.Info, tr.GitUpdatedRepositories(strconv.Itoa(updated)), "")
			case errors.Is(err, context.Canceled):
				tree.git.errorMessage.Set("")
				w.notify(tree, icons.Info, tr.GitSyncCancelled(tr.GitUpdateProjectTitle()), "")
			case errors.As(err, &saved):
				w.notify(tree, icons.Warning, partialTitle(tr.GitCheckoutStashSaved(saved.Stash)), w.gitError(saved.Cause))
				if saved.Conflicts {
					tree.git.errorMessage.Set("")
					stash := saved.Stash
					if errors.As(saved.Cause, &conflict) {
						stash = ""
					}
					w.showGitConflictsFor(tree, failedRepo, stash)
				}
			case errors.As(err, &conflict):
				tree.git.errorMessage.Set("")
				if updated > 0 && failedLabel != "" {
					w.notify(tree, icons.Warning, partialTitle(tr.GitUpdateProjectTitle()), w.gitError(err))
				}
				w.showGitConflictsFor(tree, failedRepo, "")
			default:
				w.notify(tree, icons.Warning, partialTitle(tr.GitUpdateProjectTitle()), w.gitError(err))
			}
		})
	})
}

func (w *workbench) gitUpdateForm(cx *core.Scope, d *gitRemoteDialog, close func()) core.Node {
	tr := locales.For(cx)
	rebase := core.NewSignal(cx, w.gitProjectSettings(d.tree.root.Path).rebaseOnUpdate())
	hide := core.NewSignal(cx, false)
	var radioGroupRef, hideRef core.Ref
	disabled := func() bool {
		info := d.state.Get()
		return d.disabled() || info == nil || info.Upstream.Name == ""
	}
	run := func() {
		if disabled() || d.isSaving {
			return
		}
		w.storeSetting(w.gitPreferences.Update(func(current gitPreferences) gitPreferences {
			root := d.tree.root.Path
			project := current.Projects[root]
			if project.Rebase.Set {
				project.Rebase = gitPreference[bool]{Value: rebase.Get(), Set: true}
				current.Projects = maps.Clone(current.Projects)
				current.Projects[root] = project
			} else {
				current.Global.Rebase = gitPreference[bool]{Value: rebase.Get(), Set: true}
			}
			return current
		}))
		if hide.Get() {
			w.rememberGitConfirmation(d.tree.root.Path,
				func(p gitConfirmationValues) bool { return p.UpdateOptions != confirmationDefault },
				func(p *gitConfirmationValues) { p.UpdateOptions = confirmationOff })
		}
		w.updateGitProject(d.tree, d.currentRepo(), d, *d.state.Get(), rebase.Get(), false)
	}
	reset := func() {
		if disabled() || d.isSaving {
			return
		}
		state := *d.state.Get()
		repo := d.currentRepo()
		w.confirmGitMerge(tr.GitResetUpstream(), tr.GitResetUpstreamPrompt(state.Head.Branch, state.Upstream.Name+"/"+state.Branch),
			tr.GitResetUpstream(), true, func() { w.updateGitProject(d.tree, repo, d, state, false, true) })
	}
	// KeyAuto lets focused buttons (Cancel, Reset to the Remote Branch, OK) and
	// selects handle Enter natively, while FocusWithin bindings let Enter confirm
	// Update Project directly when a radio option or the Don't show again
	// checkbox holds focus.
	cx.OnKeyWith("enter", core.KeyOptions{When: core.KeyAuto}, run)
	cx.OnKeyWith("enter", core.KeyOptions{When: core.KeyNotEditing, FocusWithin: &radioGroupRef}, run)
	cx.OnKeyWith("enter", core.KeyOptions{When: core.KeyNotEditing, FocusWithin: &hideRef}, run)
	option := func(value bool, id, label string) core.Node {
		return ui.Radio{
			TestID:   id,
			Label:    label,
			Text:     label,
			Checked:  func() bool { return rebase.Get() == value },
			Disabled: d.disabled,
			OnChange: func(bool) { rebase.Set(value) },
			Style:    core.Style{AlignItems: core.AlignCenter, Padding: core.Symmetric(1, 0)},
		}
	}
	return core.View{Style: core.Style{Gap: 14}, Children: []core.Node{
		core.View{Ref: &radioGroupRef, Children: []core.Node{
			ui.RadioGroup{TestID: "git-update.type", Label: tr.GitUpdateType(), Style: core.Style{Gap: 10}, Children: []core.Node{
				option(false, "git-update.merge", tr.GitUpdateMerge()),
				option(true, "git-update.rebase", tr.GitUpdateRebase()),
			}},
		}},
		core.Show{
			When: func() bool {
				state := d.state.Get()
				return state != nil && state.Upstream.Name == ""
			},
			Then: func(cx *core.Scope) core.Node {
				return core.Text{
					TestID:  "git-update.no-upstream",
					Content: tr.GitUpdateNoUpstream(),
					Style:   core.Style{FontSize: labelSize, Color: core.ColorTextMuted},
				}
			},
		},
		core.View{TestID: "git-update.footer", Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap, AlignItems: core.AlignCenter, Padding: core.Edges{Top: 4}}), Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Gap: 10, Wrap: core.Wrap, AlignItems: core.AlignCenter, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}), Children: []core.Node{
				ui.Checkbox{Ref: &hideRef, TestID: "git-update.hide", Text: tr.GitUpdateDontShow(), Checked: hide.Get, OnChange: hide.Set, Disabled: d.disabled},
				ui.Button{TestID: "git-update.reset", Text: tr.GitResetUpstream(), Variant: ui.ButtonOutline, Style: core.Style{CornerRadius: 4}, Disabled: disabled, OnPress: reset},
			}},
			core.View{Style: fill},
			core.View{Style: row.Merge(core.Style{Gap: 8, FlexShrink: core.NoShrink}), Children: []core.Node{
				ui.Button{TestID: "git-update.cancel", Text: tr.Cancel(), Variant: ui.ButtonOutline, Style: core.Style{MinWidth: core.Pt(68), CornerRadius: 4}, OnPress: close, Disabled: d.tree.git.busy.Get},
				ui.Button{TestID: "git-update.run", Text: tr.Ok(), Variant: ui.ButtonPrimary, Style: core.Style{MinWidth: core.Pt(68), CornerRadius: 4}, Disabled: disabled, OnPress: run},
			}},
		}},
	}}
}

func (w *workbench) updateGitProject(tree *projectTree, repo *workspace.Folder, d *gitRemoteDialog, state workspace.GitRemoteState, rebase, reset bool) {
	if repo == nil {
		repo = tree.root
	}
	if d != nil {
		d.isSaving = true
	}
	w.saveBeforeClose(w.allTabs(), func(clean bool) {
		if d != nil {
			d.isSaving = false
		}
		if !clean || w.project.Get() != tree || tree.git.busy.Get() || w.closing.Get() || !tree.trusted.Get() ||
			d != nil && (w.remoteDialog != d || w.openDialog.Get() != gitRemoteDialogID) {
			return
		}
		tr := locales.For(w.cx)
		if d != nil {
			d.rejection.Set(nil)
			d.savedStash.Set(nil)
		}
		w.gitCancellableMutation(tree, tr.GitUpdateRunning(), func(ctx context.Context) error {
			if reset {
				return repo.GitResetUpstream(ctx, state)
			}
			return repo.GitUpdate(ctx, state, rebase)
		}, func(err error) {
			var conflict *workspace.GitOperationConflictError
			var saved *workspace.GitUpdateStashError
			w.syncProject(tree)
			close := func() {
				if d != nil && w.remoteDialog == d {
					w.openDialog.Set("")
				}
			}
			switch {
			case err == nil:
				close()
				label := tr.GitUpdated()
				if reset {
					label = tr.GitResetUpstreamDone(state.Upstream.Name + "/" + state.Branch)
				}
				w.notify(tree, icons.Info, label, "")
			case errors.Is(err, context.Canceled):
				tree.git.errorMessage.Set("")
				w.notify(tree, icons.Info, tr.GitSyncCancelled(tr.GitUpdateProjectTitle()), "")
			case errors.As(err, &saved):
				w.notify(tree, icons.Warning, tr.GitCheckoutStashSaved(saved.Stash), w.gitError(saved.Cause))
				if saved.Conflicts {
					close()
					tree.git.errorMessage.Set("")
					stash := saved.Stash
					if errors.As(saved.Cause, &conflict) {
						stash = ""
					}
					w.showGitConflictsFor(tree, repo, stash)
				} else if d != nil {
					d.savedStash.Set(saved)
				}
			case errors.As(err, &conflict):
				close()
				tree.git.errorMessage.Set("")
				w.showGitConflictsFor(tree, repo, "")
			default:
				if d == nil {
					w.notify(tree, icons.Warning, tr.GitUpdateProjectTitle(), w.gitError(err))
				}
			}
		})
	})
}
