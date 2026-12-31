package workbench

import (
	"path/filepath"
	"slices"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const openEditorWindowID = "editor.openInNewWindow"

func (w *workbench) openEditorWindow(tab *buffer) {
	if tab == nil || tab.disk == nil || tab.saving.Get() || tab.composing.Get() ||
		w.closing.Get() || w.confirming || w.openDialog.Get() != "" || !slices.Contains(tab.group.tabs.Get(), tab) {
		return
	}
	title := filepath.Base(tab.path.Get())
	locale := w.cx.Env().Language()
	var child *workbench
	win := desktop.OpenWindow(w.windowOwner, desktop.WindowOptions{
		Title: title, Width: 1100, Height: 720, Constraints: core.WindowConstraints{MinWidth: 640, MinHeight: 360},
	}, func(cx *core.Scope) core.Node {
		cx.SetLocale(locale)
		child = newSecondaryWorkbench(cx)
		child.auxiliaryEditor = true
		child.joinWorkbenchWindows(w)
		g := child.group.Get()
		moved := child.copyTab(g, tab)
		moved.fontZoom = tab.fontZoom
		moved.caret.Set(tab.caret.Get())
		if view := cloneEditorViewState(tab, true); view != nil {
			moved.initialView = view
		}
		moved.fileType = tab.fileType
		g.tabs.Set([]*buffer{moved})
		child.lightEdit.Set(true)
		child.activateTab(moved, true)
		return child.view()
	})
	if win == nil || child == nil {
		w.showWorkbenchError("", locales.OpenEditorWindowFailed(w.cx, title))
		return
	}
	tab.document.sharedWindow = true
	w.removeTabs([]*buffer{tab})
	win.Focus()
}

func (w *workbench) editorWindowView(cx *core.Scope) core.Node {
	return core.View{TestID: "editor-window", Style: fill, StyleFunc: func() core.Style {
		p := cx.Palette()
		return core.Style{Background: p.Background, Color: p.Text}
	}, Children: []core.Node{
		w.titlebar(cx, core.Text{ContentFunc: func() string { return w.documentWindowTitle(cx) },
			MaxLines: 1, Style: core.Style{MinWidth: core.Pt(0), FlexShrink: core.Shrink(1)}}),
		core.View{Style: fill.Merge(core.Style{Overflow: core.Hidden, Margin: core.Edges{Left: 6, Right: 6}}),
			StyleFunc: func() core.Style {
				return core.Style{Background: cx.Palette().Surface, CornerRadius: w.metrics().radius}
			},
			Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
				return w.editorLayoutView(cx, w.editorLayout.Get())
			})}},
		w.statusBar(cx, nil),
		w.windowNotificationBalloons(cx),
	}}
}

func (w *workbench) documentTabs(doc *document) []*buffer {
	var tabs []*buffer
	for _, owner := range *w.workbenches {
		if owner != w && !doc.sharedWindow {
			continue
		}
		for _, tab := range owner.allWindowBuffers() {
			if tab.document == doc {
				tabs = append(tabs, tab)
			}
		}
	}
	return tabs
}

func (w *workbench) sharedEditorDocument(root, path string) *document {
	for _, owner := range *w.workbenches {
		if owner == w {
			continue
		}
		for _, tab := range owner.allWindowBuffers() {
			if tab.document.sharedWindow && tab.disk != nil && tab.path.Get() == path && tab.disk.Folder().Path == root {
				return tab.document
			}
		}
	}
	return nil
}

func (w *workbench) editorWindowMenuItem(cx *core.Scope, tab *buffer) desktop.MenuItem {
	item := terminalMenuItem(cx, locales.WelcomeOpenInNewWindow(cx), "", icons.ExternalLink, func() { w.openEditorWindow(tab) })
	item.Disabled = tab.saving.Get() || tab.composing.Get()
	return item
}
