package workbench

import (
	"slices"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nativeidea-dev/nativeidea/internal/docking"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	maximizeDockID = "toolwindow.maximize"
	hideDockSideID = "toolwindow.hideSide"
	focusEditorID  = "toolwindow.focusEditor"
)

var resizeDocks = [...]struct {
	id, key string
	label   func(locales.Messages) string
	side    docking.Side
	step    float32
}{
	{"toolwindow.resizeLeft", "left", locales.Messages.StretchToolLeft, docking.Right, 24},
	{"toolwindow.resizeRight", "right", locales.Messages.StretchToolRight, docking.Left, 24},
	{"toolwindow.resizeUp", "up", locales.Messages.StretchToolTop, docking.Bottom, 24},
	{"toolwindow.resizeDown", "down", locales.Messages.StretchToolBottom, docking.Bottom, -24},
}

func (w *workbench) focusDockContent(tree *projectTree, id string) {
	d := tree.docks
	w.pane.Set(id)
	if pending := d.pendingFocus; pending != "" {
		if pending != id && d.visible(pending) {
			return
		}
		d.pendingFocus = ""
	}
	if _, tool := d.windowByID(id); tool {
		d.lastUsed, d.lastActive = id, id
	}
	if w.openDialog.Get() != "" {
		return
	}
	layout := d.layout.Get()
	for _, visible := range layout.Visible {
		if visible != "" && visible != id && layout.ViewModes[visible] != docking.DockPinned {
			w.hideDock(tree, visible)
		}
	}
}

func (w *workbench) activeDock(tree *projectTree) string {
	if id := w.pane.Get(); tree.docks.visible(id) {
		return id
	}
	if tree.docks.visible(tree.docks.lastActive) {
		return tree.docks.lastActive
	}
	return ""
}

func (w *workbench) toggleDockMaximize(tree *projectTree, id string) {
	d := tree.docks
	layout := d.layout.Get()
	if slot := slices.Index(layout.Visible[:], id); slot >= 0 {
		side := docking.Slot(slot).Side()
		if layout.Maximized != "" && sideShown(layout, side) {
			prev := layout.Maximized
			layout.SetMaximized(prev, false)
			layout.SetMaximized(id, false)
		} else {
			layout.SetMaximized(id, true)
		}
		d.layout.Set(layout)
		w.focusDock(tree, id, func() { d.contentRefs[id].Focus() })
	}
}

func (w *workbench) dockModeActions() actionCatalog {
	menu := locales.Messages.WindowMenu
	activeRequired := func(tr locales.Messages) string {
		tree := w.project.Get()
		if tree == nil {
			return tr.RequiresProject()
		}
		if w.activeDock(tree) == "" {
			return tr.NoActiveToolWindow()
		}
		return ""
	}
	actions := actionCatalog{
		{id: maximizeDockID, label: func(tr locales.Messages) string {
			if tree := w.project.Get(); tree != nil && tree.docks.layout.Get().Maximized != "" {
				return tr.RestoreToolWindowSize()
			}
			return tr.MaximizeToolWindow()
		}, menu: menu, shortcut: "mod+shift+'", keyWhen: core.KeyAlways, reason: activeRequired,
			run: func() {
				tree := w.project.Get()
				w.toggleDockMaximize(tree, w.activeDock(tree))
			}},
		{id: hideDockSideID, label: locales.Messages.HideSideToolWindows, menu: menu, reason: activeRequired, run: func() {
			tree := w.project.Get()
			layout := tree.docks.layout.Get()
			slot := slices.Index(layout.Visible[:], w.activeDock(tree))
			if slot >= 0 {
				w.cx.Batch(func() {
					w.hideDock(tree, layout.Visible[slot])
					w.hideDock(tree, layout.Visible[slot^1])
				})
			}
		}},
		{id: focusEditorID, label: locales.Messages.FocusEditor, menu: menu, reason: activeRequired, run: w.focusActiveEditor},
	}
	prefix := "ctrl+alt+shift+"
	if w.cx.Env().OS() == core.OSMacOS {
		prefix = "ctrl+alt+"
	}
	for _, action := range resizeDocks {
		actions = append(actions, workbenchAction{id: action.id, label: action.label, menu: menu, shortcut: prefix + action.key,
			keyWhen: core.KeyAlways, reason: activeRequired, run: func() {
				tree := w.project.Get()
				layout := tree.docks.layout.Get()
				slot := slices.Index(layout.Visible[:], w.activeDock(tree))
				if slot < 0 || layout.Maximized != "" {
					return
				}
				side, step := docking.Slot(slot).Side(), action.step
				switch {
				case side == action.side:
				case side != docking.Bottom && (action.key == "left" || action.key == "right"):
					step = -step
				default:
					return
				}
				window := w.cx.Env().Window()
				limit := window.Width - 160
				if side == docking.Bottom {
					limit = window.Height - 160
				}
				tree.docks.resizeSide(side, min(float32(max(80, limit)), max(80, layout.Sizes[side]+step)))
			}})
	}
	return actions
}

func (w *workbench) dockControls(cx *core.Scope, tree *projectTree, pane, hideID string, label func() string) core.Node {
	return core.View{Style: row.Merge(core.Style{Gap: 2, FlexShrink: core.NoShrink}), Children: []core.Node{
		w.dockOptionsButton(cx, tree, pane, 24, nil),
		w.dockHideButton(cx, tree, pane, hideID, label),
	}}
}

func (w *workbench) dockOptionsButton(cx *core.Scope, tree *projectTree, pane string, size core.Points, onOpenChange func(bool)) core.Node {
	tr := locales.For(cx)
	more := icons.More
	if pane == gitPaneID || pane == runPaneID || pane == commitPaneID || pane == servicesPaneID {
		more = icons.MoreVertical
	}
	options := iconButton(cx, pane+".window-options", tr.ToolWindowOptions, more, size, nil)
	return menuButton(options, func() []desktop.MenuItem { return w.dockWindowMenuItems(tree, pane, tr) }, core.AlignEnd, onOpenChange)
}

func (w *workbench) dockHideButton(cx *core.Scope, tree *projectTree, pane, hideID string, label func() string) base.Button {
	return iconButton(cx, hideID, label, icons.Hide, 24, func() {
		focused := w.pane.Get() == pane
		w.hideDock(tree, pane)
		if !focused {
			w.focusActiveEditor()
		}
	})
}

func (w *workbench) dockWindowMenuItems(tree *projectTree, pane string, tr locales.Messages) []desktop.MenuItem {
	window, _ := tree.docks.windowByID(pane)
	layout := tree.docks.layout.Get()
	modes := []desktop.MenuItem{}
	for mode, name := range []string{tr.DockPinned(), tr.DockUnpinned(), tr.Undock()} {
		mode := docking.ViewMode(mode)
		modes = append(modes, desktop.MenuItem{Label: name, Checkable: true, Checked: layout.ViewModes[pane] == mode,
			OnSelect: func() {
				next := tree.docks.layout.Get()
				next.SetViewMode(pane, mode)
				tree.docks.layout.Set(next)
				w.focusDock(tree, pane, func() { tree.docks.contentRefs[pane].Focus() })
			}})
	}
	maximize, sizeIcon := tr.Maximize(), icons.FitImage
	if layout.Maximized != "" && sideShown(layout, layout.Slot(pane, window.slot).Side()) {
		maximize, sizeIcon = tr.RestoreSize(), icons.OpenInToolWindow
	}
	return []desktop.MenuItem{
		{Label: tr.ToolWindowViewMode(), Items: modes}, w.moveDockMenu(tree, window, tr),
		{Label: maximize, Icon: desktop.MenuIcon{SVG: sizeIcon.SVG(w.cx.Dark(), 14)}, OnSelect: func() { w.toggleDockMaximize(tree, pane) }},
		{Separator: true}, {Label: tr.HideToolWindowButton(), Icon: desktop.MenuIcon{SVG: icons.Hide.SVG(w.cx.Dark(), 14)},
			Shortcut: w.primaryShortcut(w.actions.byID(hideDockID)), OnSelect: func() { w.hideDock(tree, pane) }},
	}
}
