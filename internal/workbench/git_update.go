package workbench

import (
	"context"
	"errors"
	"maps"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) showGitUpdate() {
	tree := w.project.Get()
	rebase := w.gitProjectSettings(tree.root.Path).rebaseOnUpdate()
	if w.gitConfirmationFor(tree.root.Path).UpdateOptions == confirmationOn {
		w.showGitRemoteDialog(gitUpdateID)
		return
	}
	ctx := tree.tools
	initialRoot := w.initialGitRoot(tree, gitEffectiveRoots(tree))
	go func() {
		repo, err := tree.root.GitRootFolder(initialRoot)
		var state workspace.GitRemoteState
		if err == nil {
			state, err = repo.GitRemoteState(ctx)
		}
		w.cx.Post(func() {
			if ctx.Err() != nil || tree != w.project.Get() || w.openDialog.Get() != "" || w.closing.Get() {
				return
			}
			tr := locales.For(w.cx)
			switch {
			case err != nil:
				w.notify(tree, icons.Warning, tr.GitUpdateProjectTitle(), w.gitError(err))
			case state.Upstream.Name == "":
				w.notify(tree, icons.Warning, tr.GitUpdateProjectTitle(), tr.GitUpdateNoUpstream())
			default:
				w.updateGitProject(tree, repo, nil, state, rebase, false)
			}
		})
	}()
}

func (w *workbench) gitUpdateForm(cx *core.Scope, d *gitRemoteDialog, close func()) core.Node {
	tr := locales.For(cx)
	rebase := core.NewSignal(cx, w.gitProjectSettings(d.tree.root.Path).rebaseOnUpdate())
	hide := core.NewSignal(cx, false)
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
	option := func(value bool, id, label, command string) core.Node {
		return core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
			ui.Radio{TestID: id, Text: label, Checked: func() bool { return rebase.Get() == value },
				Disabled: d.disabled, OnChange: func(bool) { rebase.Set(value) }},
			core.Text{Content: command, Style: core.Style{Padding: core.Edges{Left: 24}, FontFamily: codeFont, FontSize: labelSize},
				StyleFunc: ui.Colored(role(cx, "textMuted"))},
		}}
	}
	return core.View{Style: core.Style{Gap: 12}, Children: []core.Node{
		core.Text{ContentFunc: func() string {
			state := d.state.Get()
			if state == nil {
				return tr.Loading()
			}
			if state.Upstream.Name == "" {
				return tr.GitUpdateNoUpstream()
			}
			return tr.GitUpdateFrom(state.Head.Branch, state.Upstream.Name+"/"+state.Branch)
		}},
		ui.RadioGroup{Label: tr.GitUpdateType(), Children: []core.Node{
			option(false, "git-update.merge", tr.GitUpdateMerge(), "git pull --no-rebase --ff"),
			option(true, "git-update.rebase", tr.GitUpdateRebase(), "git pull --rebase"),
		}},
		core.Text{Content: tr.GitUpdateStash(), StyleFunc: ui.Colored(role(cx, "textMuted"))},
		core.View{Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}), Children: []core.Node{
			ui.Button{TestID: "git-update.reset", Text: tr.GitResetUpstream(), Variant: ui.ButtonOutline, Disabled: disabled, OnPress: reset},
			ui.Checkbox{TestID: "git-update.hide", Text: tr.GitUpdateDontShow(), Checked: hide.Get, OnChange: hide.Set, Disabled: d.disabled},
			core.View{Style: fill},
			ui.Button{TestID: "git-update.run", Text: tr.Ok(), Variant: ui.ButtonPrimary, Disabled: disabled, OnPress: run},
			ui.Button{Text: tr.Cancel(), Variant: ui.ButtonOutline, OnPress: close, Disabled: d.tree.git.busy.Get},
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
