package workbench

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const gitEntryConfirmationID = "git-entry-confirmation"

type gitEntryConfirmation struct {
	tree    *projectTree
	invoker *core.Ref
	path    string
	created bool
	changes []workspace.GitChange
}

func gitEntryPreference(p *gitConfirmationValues, created bool) *gitFileConfirmationMode {
	if created {
		return &p.Created
	}
	return &p.Deleted
}

func (w *workbench) confirmGitEntryChange(tree *projectTree, path string, created bool) {
	ctx := tree.tools
	if ctx == nil || filepath.IsAbs(path) {
		return
	}
	prefs := w.gitConfirmationFor(tree.root.Path)
	mode := *gitEntryPreference(&prefs, created)
	if mode == gitFileConfirmationNever {
		return
	}
	go func() {
		changes, err := tree.root.GitEntryChanges(ctx, path, created)
		if err != nil || len(changes) == 0 {
			return
		}
		w.cx.Post(func() {
			if ctx.Err() != nil || w.project.Get() != tree || w.closing.Get() {
				return
			}
			d := &gitEntryConfirmation{tree: tree, path: path, created: created, changes: changes}
			if mode == gitFileConfirmationSilently {
				w.stageGitEntryChange(d)
			} else if w.openDialog.Get() == "" {
				d.invoker = core.FocusedRef(w.cx)
				w.gitEntryConfirmation = d
				w.openDialog.Set(gitEntryConfirmationID)
			}
		})
	}()
}

func (w *workbench) stageGitEntryChange(d *gitEntryConfirmation) {
	ctx := d.tree.tools
	if ctx == nil {
		return
	}
	go func() {
		err := d.tree.root.GitStageEntryChanges(ctx, d.path, d.created, d.changes)
		w.cx.Post(func() {
			if ctx.Err() != nil || w.project.Get() != d.tree {
				return
			}
			w.refreshGit(d.tree)
			if err != nil {
				title := locales.GitConfirmRemoveTitle(w.cx)
				if d.created {
					title = locales.GitConfirmAddTitle(w.cx)
				}
				w.notify(d.tree, icons.Warning, title, w.gitError(err))
			}
		})
	}()
}

func (w *workbench) gitEntryConfirmationView(cx *core.Scope) core.Node {
	return core.Show{When: func() bool { return w.openDialog.Get() == gitEntryConfirmationID }, Then: func(cx *core.Scope) core.Node {
		d := w.gitEntryConfirmation
		tr := locales.For(cx)
		remember := core.NewSignal(cx, false)
		close := func() {
			w.gitEntryConfirmation = nil
			w.openDialog.Set("")
			cx.Post(func() {
				if w.project.Get() == d.tree && w.openDialog.Get() == "" && d.invoker != nil {
					d.invoker.Focus()
				}
			})
		}
		valid := func() bool { return w.project.Get() == d.tree && d.tree.trusted.Get() && !w.closing.Get() }
		cx.Effect(func() {
			if !valid() {
				close()
			}
		})
		choose := func(stage bool) {
			close()
			if !valid() {
				return
			}
			if remember.Get() {
				mode := gitFileConfirmationNever
				if stage {
					mode = gitFileConfirmationSilently
				}
				w.rememberGitConfirmation(d.tree.root.Path,
					func(p gitConfirmationValues) bool {
						return *gitEntryPreference(&p, d.created) != gitFileConfirmationDefault
					},
					func(p *gitConfirmationValues) { *gitEntryPreference(p, d.created) = mode })
			}
			if stage {
				w.stageGitEntryChange(d)
			}
		}
		title, action, question, plural := tr.GitConfirmRemoveTitle, tr.GitConfirmRemove, tr.GitConfirmRemoveOne, tr.GitConfirmRemoveMany
		if d.created {
			title, action, question, plural = tr.GitConfirmAddTitle, tr.GitConfirmAdd, tr.GitConfirmAddOne, tr.GitConfirmAddMany
		}
		count := len(d.changes)
		message := question()
		if count != 1 {
			message = plural(strconv.Itoa(count))
		}
		paths := make([]string, 0, min(count, 10)+1)
		for _, change := range d.changes[:min(count, 10)] {
			paths = append(paths, change.Path)
		}
		if count > 10 {
			paths = append(paths, "…")
		}
		cancel := func() { choose(false) }
		dialog := centeredDialog(cx, 480)
		dialog.TestID, dialog.LabelFunc, dialog.DefaultOpen = gitEntryConfirmationID, title, true
		dialog.NoCloseOnEscape, dialog.OnCancel = true, cancel
		dialog.Children = []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, func() { core.TriggerBack(cx) })
				return centeredDialogTitle(cx, title, cancel, nil)
			}),
			core.View{Style: core.Style{Gap: 10, Padding: core.Edges{Top: 6, Right: 14, Bottom: 12, Left: 14}}, Children: []core.Node{
				core.Text{Content: message},
				core.Text{Content: strings.Join(paths, "\n")},
				welcomeCheckbox(cx, "git-entry.remember", tr.SettingsGitDontAsk, remember.Get, remember.Set),
				gitDialogButtons(
					ui.Button{TestID: "git-entry.cancel", Text: tr.Cancel(), Variant: ui.ButtonOutline, OnPress: cancel},
					ui.Button{TestID: "git-entry.stage", TextFunc: action, OnPress: func() { choose(true) }},
				),
			}},
		}
		return dialog
	}}
}
