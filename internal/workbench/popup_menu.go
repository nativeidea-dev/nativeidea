package workbench

import (
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
)

const popupMenuID = "workbench-menu"

type popupMenuRequest struct {
	items   []contextMenuItem
	overlay core.Overlay
	restore func()
}

type popupMenu struct {
	request    *core.Signal[*popupMenuRequest]
	openChange func(bool)
	generation uint64
}

func newPopupMenu(cx *core.Scope) *popupMenu {
	return &popupMenu{request: core.NewSignal[*popupMenuRequest](cx, nil)}
}

var popupMenuKey = core.NewKey[*popupMenu]("workbench popup menu", nil)

// Mount a dialog's context menu inside its modal layer.
func withPopupMenu(content func(*core.Scope) core.Node) core.Node {
	return core.Func(func(cx *core.Scope) core.Node {
		menu := newPopupMenu(cx)
		popupMenuKey.Provide(cx, menu)
		return core.Group{content(cx), menu.view()}
	})
}

func showPopupMenu(cx *core.Scope, items []desktop.MenuItem, at core.Point, restore func()) {
	if restore == nil {
		restore = restoreMenuFocus(cx)
	}
	popupMenuKey.Use(cx).open(popupMenuItems(items), core.Overlay{
		Placement: core.PlaceBottom, Align: core.AlignStart, Offset: 2,
		AnchorBounds: func() core.Bounds { return core.Bounds{Origin: at} },
	}, restore)
}

func restoreMenuFocus(cx *core.Scope) func() {
	if invoker := core.FocusedRef(cx); invoker != nil {
		return invoker.Focus
	}
	return nil
}

func popupMenuItems(items []desktop.MenuItem) []contextMenuItem {
	nodes := make([]contextMenuItem, 0, len(items))
	for _, item := range items {
		if item.Separator {
			nodes = append(nodes, contextMenuItem{})
			continue
		}
		nodes = append(nodes, contextMenuItem{
			label: item.Label, svg: item.Icon.SVG, shortcut: item.Shortcut,
			disabled: item.Disabled, checkable: item.Checkable || item.Radio || item.Checked,
			checked: item.Checked, radio: item.Radio,
			run: item.OnSelect, children: popupMenuItems(item.Items),
		})
	}
	return nodes
}

func (m *popupMenu) open(items []contextMenuItem, overlay core.Overlay, restore func()) {
	if len(items) == 0 {
		return
	}
	overlay.TestID = popupMenuID
	m.generation++
	m.request.Set(&popupMenuRequest{items: items, overlay: overlay, restore: restore})
	if m.openChange != nil {
		m.openChange(true)
	}
}

func (m *popupMenu) close(restore bool) {
	request := m.request.GetUntracked()
	if request == nil {
		return
	}
	m.generation++
	m.request.Set(nil)
	if restore && request.restore != nil {
		request.restore()
	}
	if m.openChange != nil {
		m.openChange(false)
	}
}

func (m *popupMenu) view() core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		request := m.request.Get()
		if request == nil {
			return nil
		}
		dismiss := func(run func()) {
			m.close(true)
			if run != nil {
				run()
			}
		}
		overlay := request.overlay
		overlay.OnCancel = func() { dismiss(nil) }
		overlay.OnPressOutside = func(core.Point) { m.close(false) }
		return contextMenuPopup(cx, overlay, request.items, dismiss, nil)
	})
}

func popupButton(button base.Button, items func() []desktop.MenuItem) core.Node {
	return menuButton(button, items, core.AlignStart, nil)
}

func menuButton(button base.Button, items func() []desktop.MenuItem, align core.Align, onOpenChange func(bool)) core.Node {
	return contextMenuButton(button, func() []contextMenuItem { return popupMenuItems(items()) }, align, onOpenChange)
}

func contextMenuButton(button base.Button, items func() []contextMenuItem, align core.Align, onOpenChange func(bool)) core.Node {
	return core.Func(func(cx *core.Scope) core.Node {
		menu := newPopupMenu(cx)
		menu.openChange = onOpenChange
		return menu.anchorButton(cx, button, items, core.Overlay{Placement: core.PlaceBottom, Align: align, Offset: 4})
	})
}

func (m *popupMenu) anchorButton(cx *core.Scope, button base.Button, items func() []contextMenuItem, overlay core.Overlay) core.Node {
	host := popupMenuKey.Use(cx)
	if button.Ref == nil {
		button.Ref = new(core.Ref)
	}
	overlay.Anchor = button.Ref
	if overlay.Label == "" && overlay.LabelFunc == nil {
		overlay.Label, overlay.LabelFunc = button.Label, button.LabelFunc
	}
	button.Expanded = func() bool { return m.request.Get() != nil }
	button.OnPress = func(e core.PressEvent) {
		if m.request.GetUntracked() != nil {
			m.close(true)
			return
		}
		restore := restoreMenuFocus(cx)
		if e.Keyboard {
			restore = button.Ref.Focus
		}
		if host != nil {
			host.close(false)
		}
		m.open(items(), overlay, restore)
	}
	return core.Group{button, m.view()}
}
