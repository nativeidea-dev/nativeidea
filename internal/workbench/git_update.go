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
		return ui.Radio{
			TestID:   id,
			Label:    label,
			Checked:  func() bool { return rebase.Get() == value },
			Disabled: d.disabled,
			OnChange: func(bool) { rebase.Set(value) },
			Style:    core.Style{AlignItems: core.AlignStart, Padding: core.Symmetric(2, 0)},
			Children: []core.Node{
				core.View{
					Style: core.Style{Gap: 2, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
					Children: []core.Node{
						core.Text{
							Content:   label,
							Style:     core.Style{FontSize: bodySize},
							StyleFunc: ui.Colored(role(cx, "text")),
						},
						core.Text{
							Content:   command,
							Style:     core.Style{FontFamily: codeFont, FontSize: labelSize},
							StyleFunc: ui.Colored(role(cx, "textMuted")),
						},
					},
				},
			},
		}
	}
	return core.View{Style: core.Style{Gap: 12}, Children: []core.Node{
		core.Text{
			TestID: "git-update.summary",
			ContentFunc: func() string {
				state := d.state.Get()
				if state == nil {
					return tr.Loading()
				}
				if state.Upstream.Name == "" {
					return tr.GitUpdateNoUpstream()
				}
				branch := state.Head.Branch
				if branch == "" {
					branch = "HEAD"
				}
				upstream := state.Upstream.Name + "/" + state.Branch
				if behind := gitUpdateIncomingCount(state, d.tree.git.status.Get(), d.selectedRoot.Get()); behind > 0 {
					return tr.GitUpdateFromIncoming(branch, upstream, strconv.Itoa(behind))
				}
				return tr.GitUpdateFrom(branch, upstream)
			},
			Style:     core.Style{FontFamily: codeFont, FontSize: labelSize, LineHeightEm: 1.5},
			StyleFunc: ui.Colored(role(cx, "textMuted")),
		},
		core.View{Style: core.Style{Gap: 8}, Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
				core.Text{
					TestID:    "git-update.type-label",
					Content:   tr.GitUpdateTypeLabel(),
					Style:     core.Style{FontSize: bodySize, FontWeight: ui.Semibold, FlexShrink: core.NoShrink},
					StyleFunc: ui.Colored(role(cx, "strong")),
				},
				core.View{
					Style:     core.Style{FlexGrow: 1, Height: core.Pt(1)},
					StyleFunc: ui.Filled(role(cx, "popupBorder")),
				},
			}},
			ui.RadioGroup{TestID: "git-update.type", Label: tr.GitUpdateType(), Style: core.Style{Gap: 8}, Children: []core.Node{
				option(false, "git-update.merge", tr.GitUpdateMerge(), "git pull --no-rebase --ff"),
				option(true, "git-update.rebase", tr.GitUpdateRebase(), "git pull --rebase"),
			}},
		}},
		core.Text{
			TestID:    "git-update.hint",
			Content:   tr.GitUpdateStash(),
			Style:     core.Style{FontSize: labelSize, LineHeightEm: 1.5},
			StyleFunc: ui.Colored(role(cx, "textMuted")),
		},
		core.View{TestID: "git-update.footer", Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap, Padding: core.Edges{Top: 4}}), Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Gap: 10, Wrap: core.Wrap, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}), Children: []core.Node{
				ui.Button{TestID: "git-update.reset", Text: tr.GitResetUpstream(), Variant: ui.ButtonOutline, Style: core.Style{CornerRadius: 4}, Disabled: disabled, OnPress: reset},
				ui.Checkbox{TestID: "git-update.hide", Text: tr.GitUpdateDontShow(), Checked: hide.Get, OnChange: hide.Set, Disabled: d.disabled},
			}},
			core.View{Style: fill},
			core.View{Style: row.Merge(core.Style{Gap: 8, FlexShrink: core.NoShrink}), Children: []core.Node{
				ui.Button{TestID: "git-update.cancel", Text: tr.Cancel(), Variant: ui.ButtonOutline, Style: core.Style{MinWidth: core.Pt(68), CornerRadius: 4}, OnPress: close, Disabled: d.tree.git.busy.Get},
				ui.Button{TestID: "git-update.run", Text: tr.Ok(), Variant: ui.ButtonPrimary, Style: core.Style{MinWidth: core.Pt(68), CornerRadius: 4}, Disabled: disabled, OnPress: run},
			}},
		}},
	}}
}

func gitUpdateIncomingCount(state *workspace.GitRemoteState, status *workspace.GitStatus, selectedRoot string) int {
	if state == nil || state.Upstream.Name == "" {
		return 0
	}
	for _, ref := range state.References {
		if ref.Kind == workspace.GitLocalBranch && (ref.Current || (state.Head.Branch != "" && ref.Name == state.Head.Branch)) {
			if ref.Behind > 0 {
				return ref.Behind
			}
			break
		}
	}
	if (selectedRoot == "" || selectedRoot == ".") && status != nil && status.Behind > 0 &&
		(status.Branch == "" || state.Head.Branch == "" || status.Branch == state.Head.Branch) {
		return status.Behind
	}
	return 0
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
