package workbench

import (
	"cmp"
	"slices"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/docking"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type stripeRefs struct {
	bar, separator, spacer, more core.Ref
	buttons                      map[string]*core.Ref
}

type stripeDrag struct {
	id, before string
	slot       docking.Slot
	marker     core.Points
	point      core.Point
	icon       icons.Name
	label      string
}

func (d *projectDocks) windowsInSlot(layout docking.Layout, slot docking.Slot, stripeOnly bool) []toolWindow {
	var windows []toolWindow
	for _, window := range d.allWindows() {
		if slot == layout.Slot(window.id, window.slot) &&
			(!stripeOnly || layout.HasButton(window.id, window.onUse) || layout.Visible[slot] == window.id) {
			windows = append(windows, window)
		}
	}
	slices.SortStableFunc(windows, func(a, b toolWindow) int {
		return cmp.Compare(layout.Orders[a.id], layout.Orders[b.id])
	})
	return windows
}

func (w *workbench) moveDock(tree *projectTree, window toolWindow, to docking.Slot, before string) {
	d, id := tree.docks, window.id
	layout := d.layout.Get()
	from := layout.Slot(id, window.slot)
	if from == to && before == id {
		return
	}
	windows := d.windowsInSlot(layout, to, false)
	ids := make([]string, 0, len(windows)+1)
	for _, other := range windows {
		if other.id != id {
			ids = append(ids, other.id)
		}
	}
	if i := slices.Index(ids, before); i >= 0 {
		ids = slices.Insert(ids, i, id)
	} else {
		ids = append(ids, id)
	}
	layout.Move(id, from, to)
	layout.SetOrder(ids)
	d.layout.Set(layout)
	if w.pane.Get() == id {
		w.focusDock(tree, id, d.contentRefs[id].Focus)
	}
}

func stripeSlots(side docking.Side) (docking.Slot, docking.Slot) {
	if side == docking.Right {
		return docking.RightTop, docking.BottomRight
	}
	return docking.LeftTop, docking.BottomLeft
}

func (d *projectDocks) stripeDrop(id string, point core.Point) stripeDrag {
	for side := range d.stripes {
		refs := &d.stripes[side]
		bar, ok := refs.bar.Bounds()
		if !ok || point.X < bar.Origin.X || point.X >= bar.Origin.X+bar.Size.Width ||
			point.Y < bar.Origin.Y || point.Y >= bar.Origin.Y+bar.Size.Height {
			continue
		}
		primary, lower := stripeSlots(docking.Side(side))
		slot := primary
		if spacer, ok := refs.spacer.Bounds(); ok && point.Y > spacer.Origin.Y+spacer.Size.Height/2 {
			slot = lower
		} else if sep, ok := refs.separator.Bounds(); ok && point.Y > sep.Origin.Y+sep.Size.Height/2 {
			slot = primary + 1
		}
		marker := point.Y
		if slot != primary && slot != lower {
			if separator, ok := refs.separator.Bounds(); ok {
				marker = separator.Origin.Y + separator.Size.Height
			}
		}
		clampMarker := func(y core.Points) core.Points {
			return min(max(0, bar.Size.Height-2), max(0, y))
		}
		for _, window := range d.windowsInSlot(d.layout.Get(), slot, true) {
			ref := refs.buttons[window.id]
			if ref == nil {
				continue
			}
			if bounds, ok := ref.Bounds(); ok {
				if point.Y < bounds.Origin.Y+bounds.Size.Height/2 {
					return stripeDrag{id: id, slot: slot, before: window.id, marker: clampMarker(bounds.Origin.Y - bar.Origin.Y - 2)}
				}
				marker = bounds.Origin.Y + bounds.Size.Height + 1
			}
		}
		return stripeDrag{id: id, slot: slot, marker: clampMarker(marker - bar.Origin.Y)}
	}
	return stripeDrag{id: id, slot: docking.SlotCount}
}

func (w *workbench) dragToolWindow(tree *projectTree, window toolWindow, event core.PanEvent, altDown bool) {
	d := tree.docks
	switch event.Phase {
	case core.GestureBegan:
		if w.chromePreferences.Get().DndWithAltOnly && !altDown && !core.Untracked(w.cx, func() bool { return core.KeyHeld(w.cx, "alt") }) {
			d.stripeDrag.Set(stripeDrag{})
			return
		}
		drag := d.stripeDrop(window.id, event.PagePosition)
		drag.point = event.PagePosition
		drag.icon = window.icon
		drag.label = w.actions.byID(window.action).label(locales.For(w.cx))
		d.stripeDrag.Set(drag)
	case core.GestureChanged:
		current := d.stripeDrag.GetUntracked()
		if current.id != window.id {
			return
		}
		drag := d.stripeDrop(window.id, event.PagePosition)
		drag.point = event.PagePosition
		drag.icon = current.icon
		drag.label = current.label
		d.stripeDrag.Set(drag)
	case core.GestureEnded:
		current := d.stripeDrag.GetUntracked()
		if current.id != window.id {
			return
		}
		target := d.stripeDrop(window.id, event.PagePosition)
		d.stripeDrag.Set(stripeDrag{})
		if target.slot < docking.SlotCount {
			w.moveDock(tree, window, target.slot, target.before)
		}
	case core.GestureCancelled:
		d.stripeDrag.Set(stripeDrag{})
	}
}

func (d *projectDocks) moveStripeFocus(side docking.Side, key string) {
	refs := &d.stripes[side]
	primary, lower := stripeSlots(side)
	layout := d.layout.Get()
	var buttons []*core.Ref
	for _, slot := range []docking.Slot{primary, primary + 1, lower} {
		if slot == lower {
			if _, shown := refs.more.Bounds(); shown {
				buttons = append(buttons, &refs.more)
			}
		}
		for _, window := range d.windowsInSlot(layout, slot, true) {
			if ref := refs.buttons[window.id]; ref != nil {
				if _, shown := ref.Bounds(); shown {
					buttons = append(buttons, ref)
				}
			}
		}
	}
	if len(buttons) == 0 {
		return
	}
	target := slices.IndexFunc(buttons, func(ref *core.Ref) bool { return ref.HoldsFocus() })
	switch key {
	case "home":
		target = 0
	case "end":
		target = len(buttons) - 1
	case "up":
		target--
	case "down":
		target++
	}
	buttons[min(len(buttons)-1, max(0, target))].Focus()
}
