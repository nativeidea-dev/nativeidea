package workbench

import (
	"path/filepath"
	"slices"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/diff"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const localHistoryActionID = "localHistory.show"

func (w *workbench) pruneLocalHistory(tree *projectTree, limit workspace.LocalHistoryLimit) {
	history := tree.localHistory
	go func() {
		if err := history.Prune(limit); err != nil {
			w.cx.Post(func() {
				if w.project.Get() == tree {
					w.showWorkbenchError("", locales.LocalHistoryUnavailable(w.cx, w.reason(err)))
				}
			})
		}
	}()
}

func (w *workbench) localHistoryAction() workbenchAction {
	return workbenchAction{id: localHistoryActionID, label: locales.Messages.ShowLocalHistory, menu: locales.Messages.FileMenu,
		reason: func(tr locales.Messages) string {
			b, tree := w.active.Get(), w.project.Get()
			if tree == nil || !tree.localHistory.Enabled() || b == nil || b.disk == nil || b.disk.Kind != workspace.TextFile ||
				!filepath.IsLocal(b.path.Get()) {
				return tr.RequiresTextEditor()
			}
			return ""
		},
		run: func() {
			w.showLocalHistory(w.project.Get(), w.active.Get().path.Get())
		}}
}

func (w *workbench) localHistoryMenu(tr locales.Messages, tree *projectTree, path string) desktop.MenuItem {
	return desktop.MenuItem{Label: tr.SettingsLocalHistory(), Items: []desktop.MenuItem{
		{Label: tr.ShowGitBranchHistory(), OnSelect: func() { w.showLocalHistory(tree, path) }},
	}}
}

func (w *workbench) showLocalHistory(tree *projectTree, path string) {
	if w.project.Get() != tree || !tree.localHistory.Enabled() || !filepath.IsLocal(path) || path == "." {
		return
	}
	var current *buffer
	for _, b := range w.allTabs() {
		if b.path.Get() == path && b.disk != nil {
			current = b
			break
		}
	}
	tr := locales.For(w.cx)
	parent := w.cx.CurrentWindow()
	desktop.OpenWindow(w.cx, desktop.WindowOptions{
		Title: tr.LocalHistoryTitle(filepath.Base(path)), Parent: parent, Width: 960, Height: 620,
		Key: "local-history:" + tree.canonical + ":" + path,
	}, func(cx *core.Scope) core.Node {
		win := cx.CurrentWindow()
		w.applyAppearance(cx)
		cx.Effect(func() { w.applyAppearance(cx) })
		cx.OnBackPress(func() bool { win.Close(); return true })
		cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, win.Close)
		return w.localHistoryView(cx, tree, path, current, win)
	})
}

func (w *workbench) localHistoryView(cx *core.Scope, tree *projectTree, path string, current *buffer, win *core.Window) core.Node {
	tr := locales.For(cx)
	revisions := core.NewSignalFunc(cx, []workspace.LocalRevision(nil), slices.Equal)
	selected := core.NewSignal(cx, "")
	var baseline string
	previous := core.NewSignal(cx, "")
	ready := core.NewSignal(cx, false)
	message := core.NewSignal(cx, tr.Loading())
	ctx := cx.Context()
	go func() {
		list, err := tree.localHistory.Revisions(path)
		var disk *workspace.Document
		if err == nil {
			disk, err = tree.root.OpenDocument(path)
		}
		cx.Post(func() {
			if ctx.Err() != nil || tree.ctx.Err() != nil {
				return
			}
			if err != nil {
				message.Set(tr.LocalHistoryUnavailable(w.reason(err)))
				return
			}
			baseline = disk.Text
			revisions.Set(list)
			if len(list) == 0 {
				message.Set(tr.LocalHistoryNoRevisions())
			} else {
				selected.Set(list[0].ID)
			}
		})
	}()
	cx.Effect(func() {
		id := selected.Get()
		ready.Set(false)
		if id == "" {
			return
		}
		go func() {
			text, err := tree.localHistory.Read(path, id)
			cx.Post(func() {
				if ctx.Err() != nil || tree.ctx.Err() != nil || selected.Get() != id {
					return
				}
				if err != nil {
					message.Set(tr.LocalHistoryUnavailable(w.reason(err)))
					return
				}
				message.Set("")
				previous.Set(text)
				ready.Set(true)
			})
		}()
	})
	restore := func() {
		if !ready.Get() || tree != w.project.Get() || w.confirming || w.closing.Get() {
			return
		}
		text := previous.Get()
		win.Close()
		w.openEditor(tree.root, path, editorOpening{inEditor: true, onReady: func(b *buffer) {
			if b.disk == nil || b.disk.ReadOnly || b.disk.Kind != workspace.TextFile || b.saving.Get() {
				return
			}
			apply := func() {
				owner := w.activeUndoOwner(b)
				if owner == nil {
					owner = b
				}
				_ = w.applyBufferEdits(owner, []editor.Edit{editorReplacement(b.text, text)})
			}
			if !b.dirty.Get() {
				apply()
				return
			}
			w.openConfirmDialog(tr.LocalHistoryReplaceDraft(), "", tr.LocalHistoryRestore(), false, func() {
				if w.project.Get() == tree && !b.saving.Get() && slices.Contains(w.allTabs(), b) {
					apply()
				}
			})
		}})
	}
	active := func() *string { id := selected.Get(); return &id }
	newText := func() string {
		if current != nil && slices.Contains(w.allTabs(), current) {
			current.version.Get()
			return current.text
		}
		return baseline
	}
	return core.View{TestID: "local-history.window", Style: fill.Merge(core.Style{FontFamily: uiFont, FontSize: bodySize}),
		StyleFunc: func() core.Style { return core.Style{Background: role(cx, "surface")(), Color: role(cx, "text")()} },
		Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Padding: core.Symmetric(8, 12), Borders: core.Edges{Bottom: 1}}),
				StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
				Children: []core.Node{
					core.Text{Content: path, Style: fill.Merge(core.Style{FontWeight: ui.Semibold})},
					ui.Button{TestID: "local-history.restore", Text: tr.LocalHistoryRestore(), OnPress: restore, Disabled: func() bool { return !ready.Get() }},
				}},
			notice(cx, "local-history.message", message),
			base.ResizablePanelGroup{Axis: base.Horizontal, Style: fill, HandleLabel: tr.ResizeGitDiff(), HandleStyleOf: splitHandleStyle, Panels: []base.ResizablePanel{
				{Size: func() core.Points { return 200 }, Children: []core.Node{
					base.Tree{TestID: "local-history.revisions", Label: tr.SettingsLocalHistory(), Style: fill, Items: func() []base.TreeItem {
						list := revisions.Get()
						items := make([]base.TreeItem, 0, len(list))
						for _, r := range list {
							items = append(items, base.TreeItem{ID: r.ID, Label: w.datePreferences.Get().format(cx, r.Time, cx.WallTime().Local())})
						}
						return items
					}, EstimatedSize: 24, Selected: active, OnSelectedChange: selected.Set,
						ItemStyle:     core.Style{Height: core.Pt(24), Padding: core.Symmetric(0, 12)},
						ItemStyleFunc: func() core.Style { return core.Style{AriaSelected: &core.Style{Background: cx.Palette().Selection}} }},
				}},
				{Children: []core.Node{core.Show{When: ready.Get, Then: func(cx *core.Scope) core.Node {
					return diff.View{TestID: "local-history.diff", StylesFunc: w.gitDiffStyles(cx), OldValue: previous.Get, NewValue: newText, Language: filepath.Base(path),
						FontFamily: codeFont, FontSize: bodySize, SoftWrap: true, Selectable: true, Style: fill}
				}}}},
			}},
		}}
}
