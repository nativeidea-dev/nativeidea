package workbench

import (
	"context"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type gitIntegrationDialog struct {
	id      string
	tree    *projectTree
	invoker *core.Ref
}

type gitIntegrationStatus struct {
	repo      *workspace.Folder
	relative  string
	conflicts workspace.GitConflicts
	refs      []workspace.GitRef
}

func (w *workbench) openGitIntegration(id string) {
	if w.openDialog.Get() == "" && !w.closing.Get() {
		w.integrationDialog = &gitIntegrationDialog{id: id, tree: w.project.Get(), invoker: core.FocusedRef(w.cx)}
		w.openDialog.Set(id)
	}
}

func (w *workbench) gitIntegrationView(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		id := w.openDialog.Get()
		d := w.integrationDialog
		if d == nil || d.id != id {
			return nil
		}
		if id == gitMergeID {
			return w.gitMergeForm(cx, d)
		}
		return w.gitRebaseForm(cx, d)
	})
}

func (w *workbench) currentGitIntegration(d *gitIntegrationDialog) bool {
	return w.integrationDialog == d && w.openDialog.Get() == d.id && w.project.Get() == d.tree && !w.closing.Get()
}

func (w *workbench) closeGitIntegration(d *gitIntegrationDialog) {
	if w.currentGitIntegration(d) {
		w.integrationDialog = nil
		w.openDialog.Set("")
		w.cx.Post(func() {
			if d.invoker != nil && w.openDialog.Get() == "" && w.project.Get() == d.tree {
				d.invoker.Focus()
			}
		})
	}
}

func (w *workbench) watchGitIntegration(cx *core.Scope, d *gitIntegrationDialog, rootRel *core.Signal[string], refresh *core.Signal[uint64], message *core.Signal[string]) *core.Signal[*gitIntegrationStatus] {
	info := core.NewSignal(cx, (*gitIntegrationStatus)(nil))
	cx.Effect(func() {
		rel := rootRel.Get()
		refresh.Get()
		info.Set(nil)
		message.Set("")
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			repo, err := d.tree.root.GitRootFolder(rel)
			var state workspace.GitConflicts
			var refs []workspace.GitRef
			if err == nil {
				state, err = repo.GitConflicts(ctx)
			}
			if err == nil {
				refs, err = repo.GitRefs(ctx)
			}
			cx.Post(func() {
				if ctx.Err() != nil || !w.currentGitIntegration(d) || rootRel.Get() != rel {
					return
				}
				if err != nil {
					message.Set(w.gitError(err))
					return
				}
				if state.InProgress() || len(state.Files) > 0 {
					message.Set(locales.GitOperationInProgress(cx))
				}
				info.Set(&gitIntegrationStatus{repo: repo, relative: rel, conflicts: state, refs: refs})
			})
		}()
	})
	return info
}

func (w *workbench) gitIntegrationOptions(cx *core.Scope, id string, busy func() bool, items func() []desktop.MenuItem) core.Node {
	label := locales.GitModifyOptions(cx)
	return popupButton(base.Button{TestID: id, Label: label, Disabled: busy,
		Style:     row.Merge(core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), Gap: 5, CornerRadius: 4}),
		StyleFunc: func() core.Style { return hoverStyle(cx).Merge(core.Style{Color: cx.Palette().Text}) },
		Children:  []core.Node{core.Text{Content: label}, icons.View(icons.ChevronDown, 12, ui.Inherited)},
	}, items)
}
