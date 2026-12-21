package workbench

import (
	"math"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/docking"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type stripeNames int8

const (
	stripeFollowAppearance stripeNames = iota
	stripeShowNames
	stripeHideNames
	stripeMinWidth = 44
	stripeMaxWidth = 96
)

type stripePreference struct {
	Width core.Points
	Names stripeNames
}

type stripeSize struct {
	width core.Points
	names bool
}

func (w *workbench) stripeSize(side docking.Side) stripeSize {
	pref := w.stripeSizes.Get()[side]
	if pref.Names == stripeShowNames || pref.Names == stripeFollowAppearance && w.toolNames.Get() {
		width := pref.Width
		if width == 0 {
			width = namedStripeWidth
		}
		return stripeSize{width: min(stripeMaxWidth, max(stripeMinWidth, width)), names: true}
	}
	return stripeSize{width: w.metrics().stripe}
}

func (w *workbench) stripeResizeHandle(cx *core.Scope, side docking.Side, live *core.Signal[stripeSize]) core.Node {
	tr := locales.For(cx)
	label, id, sign := tr.ResizeToolWindowBar(), "stripe.resize.left", core.Points(1)
	if side == docking.Right {
		label, id, sign = tr.ResizeRightToolWindowBar(), "stripe.resize.right", -1
	}
	commit := func(size stripeSize) {
		prefs := w.stripeSizes.Get()
		pref := &prefs[side]
		if size.names {
			pref.Names, pref.Width = stripeShowNames, size.width
		} else {
			pref.Names = stripeHideNames
		}
		cx.Batch(func() {
			live.Set(stripeSize{})
			w.storeSetting(w.stripeSizes.Set(prefs))
		})
	}
	resize := func(delta core.Points) stripeSize {
		icons := w.metrics().stripe
		width := min(stripeMaxWidth, max(icons, core.Points(math.Round(float64(w.stripeSize(side).width+sign*delta)))))
		return stripeSize{width: width, names: width >= stripeMinWidth}
	}
	step := func(delta core.Points) {
		now := w.stripeSize(side)
		if !now.names {
			if delta > 0 {
				commit(stripeSize{width: stripeMinWidth, names: true})
			}
		} else {
			commit(resize(sign * delta))
		}
	}
	ref := new(core.Ref)
	return core.View{Ref: ref, TestID: id, Role: core.RoleAdjustable, Label: label,
		Focusable: func() bool { return true }, Style: core.Style{Position: core.Absolute, Top: core.Pt(0), Bottom: core.Pt(0), Cursor: core.CursorColResize},
		OnPress: func(core.PressEvent) { ref.Focus() },
		StyleFunc: func() core.Style {
			style := core.Style{Width: core.Pt(w.metrics().gap), FocusVisible: &core.Style{Background: cx.Palette().Selection}}
			if side == docking.Left {
				style.Right = core.Pt(0)
			} else {
				style.Left = core.Pt(0)
			}
			return style
		},
		AccessibilityValue: func() core.AccessibilityValue {
			return core.AccessibilityValue{Min: float32(w.metrics().stripe), Max: stripeMaxWidth, Now: float32(w.stripeSize(side).width)}
		},
		AccessibilityActions: []core.AccessibilityAction{{Name: core.ActionIncrement}, {Name: core.ActionDecrement}},
		OnAccessibilityAction: func(action string) {
			switch action {
			case core.ActionIncrement:
				step(8)
			case core.ActionDecrement:
				step(-8)
			}
		},
		OnKeyDown: func(e core.KeyEvent) bool {
			switch e.Key {
			case "left":
				step(-8 * sign)
			case "right":
				step(8 * sign)
			default:
				return false
			}
			return true
		},
		PanActivation: core.PanActivation{ActiveOffsetX: 2},
		OnPan: func(e core.PanEvent) {
			switch e.Phase {
			case core.GestureBegan, core.GestureChanged:
				live.Set(resize(e.Translation.X))
			case core.GestureEnded:
				commit(resize(e.Translation.X))
			case core.GestureCancelled:
				live.Set(stripeSize{})
			}
		},
	}
}

func (w *workbench) toolStripe(cx *core.Scope, tree *projectTree, right bool) core.Node {
	tr := locales.For(cx)
	side := docking.Left
	id, label := "project-stripe", tr.ToolWindows()
	if right {
		side = docking.Right
		id, label = "right-tool-stripe", tr.RightToolWindows()
	}
	primary, lower := stripeSlots(side)
	d := tree.docks
	refs := &d.stripes[side]
	refs.buttons = make(map[string]*core.Ref)
	live := core.NewSignal(cx, stripeSize{})
	sizing := func() stripeSize {
		if preview := live.Get(); preview.width != 0 {
			return preview
		}
		return w.stripeSize(side)
	}
	focused := core.NewSignal(cx, false)
	cx.Effect(func() {
		if focused.Get() {
			for _, key := range []string{"down", "up", "home", "end"} {
				cx.OnKeyWith(key, core.KeyOptions{When: core.KeyAlways}, func() { d.moveStripeFocus(side, key) })
			}
		}
	})
	return core.View{Ref: &refs.bar, TestID: id, Role: core.RoleToolbar, Label: label,
		OnFocusIn: func() { focused.Set(true) }, OnFocusOut: func() { focused.Set(false) },
		StyleFunc: func() core.Style {
			if !w.chromePreferences.Get().ToolWindowBars || w.focusedViewMode() {
				return core.Style{Display: core.DisplayNone}
			}
			m := w.metrics()
			gap := m.header - m.stripe
			top := gap / 2
			if sizing().names {
				top, gap = 0, 4
			}
			if d.stripeDrag.Get().id == "" && w.moreToolsRight.Get() != right {
				layout := d.layout.Get()
				visibleIn := func(slot docking.Slot) int {
					count := 0
					for _, window := range d.windowsInSlot(layout, slot, true) {
						if tree.toolWindowAvailable(window.id) && (window.id != commitPaneID || w.nonModalCommit(tree)) && (window.id != frameworksPaneID || tree.dockHasContent(frameworksPaneID)) {
							count++
						}
					}
					return count
				}
				if visibleIn(primary)+visibleIn(primary+1)+visibleIn(lower) == 0 {
					return core.Style{Width: core.Pt(m.gap)}
				}
			}
			padding := core.Edges{Top: top, Left: 4, Right: m.gap, Bottom: 6}
			if right {
				padding.Left, padding.Right = m.gap, 4
			}
			return core.Style{Width: core.Pt(sizing().width + m.gap + 4), Padding: padding, Gap: gap}
		}, OnContextMenu: func(e core.ContextMenuEvent) {
			showPopupMenu(cx, []desktop.MenuItem{w.menuAction(locales.For(cx), "appearance.toolNames")}, e.PagePosition, nil)
		}, Children: []core.Node{
			w.stripeGroup(tree, refs, primary, sizing),
			core.Show{When: func() bool { return d.stripeDrag.Get().id != "" }, Then: func(cx *core.Scope) core.Node {
				return core.View{Ref: &refs.separator, Style: core.Style{Height: core.Pt(1), Width: core.Pt(16), AlignSelf: core.AlignCenter},
					StyleFunc: func() core.Style { return core.Style{Background: cx.Palette().Border} }}
			}},
			w.stripeGroup(tree, refs, primary+1, sizing),
			core.Show{When: func() bool { return w.moreToolsRight.Get() == right }, Then: func(cx *core.Scope) core.Node {
				return w.moreToolWindows(cx, right, &refs.more, sizing)
			}},
			core.View{Ref: &refs.spacer, Style: fill},
			w.stripeGroup(tree, refs, lower, sizing),
			w.stripeResizeHandle(cx, side, live),
			core.View{Style: core.Style{Position: core.Absolute, Height: core.Pt(2), ZIndex: 5, PointerEvents: core.PointerEventsNone},
				StyleFunc: func() core.Style {
					target := d.stripeDrag.Get()
					if target.id == "" || target.slot != primary && target.slot != primary+1 && target.slot != lower {
						return core.Style{Display: core.DisplayNone}
					}
					left := core.Points(4)
					if right {
						left = w.metrics().gap
					}
					return core.Style{Left: core.Pt(left), Top: core.Pt(target.marker), Width: core.Pt(sizing().width), Background: cx.Palette().Accent}
				}},
		}}
}

func (w *workbench) stripeGroup(tree *projectTree, refs *stripeRefs, slot docking.Slot, sizing func() stripeSize) core.Node {
	return core.Each(func() []toolWindow {
		windows := tree.docks.windowsInSlot(tree.docks.layout.Get(), slot, true)
		return slices.DeleteFunc(windows, func(window toolWindow) bool {
			if !tree.toolWindowAvailable(window.id) {
				return true
			}
			if window.id == commitPaneID && !w.nonModalCommit(tree) {
				return true
			}
			if window.id == frameworksPaneID && !tree.dockHasContent(frameworksPaneID) {
				return true
			}
			return false
		})
	}, func(window toolWindow) string { return window.id }, func(cx *core.Scope, window func() toolWindow, _ func() int) core.Node {
		ref := new(core.Ref)
		refs.buttons[window().id] = ref
		return w.dockStripeButton(cx, tree, window(), ref, sizing)
	})
}

func (w *workbench) moreToolWindows(cx *core.Scope, right bool, ref *core.Ref, sizing func() stripeSize) core.Node {
	tr := locales.For(cx)
	menu := newPopupMenu(cx)
	placement := core.PlaceRight
	if right {
		placement = core.PlaceLeft
	}
	button := iconButton(cx, "toolwindow.more", tr.MoreToolWindows, icons.More, 30, nil)
	button.Ref = ref
	button.Children = []core.Node{w.chromeIcon(icons.More)}
	button.StyleFunc = func() core.Style {
		m := w.metrics()
		return w.stripeButtonStyle(cx).Merge(core.Style{Width: core.Pt(sizing().width), Height: core.Pt(m.stripe),
			Expanded: &core.Style{Background: cx.Palette().SurfaceHover, Color: role(cx, "secondary")()}})
	}
	return core.View{OnContextMenu: func(e core.ContextMenuEvent) {
		menu.close(false)
		move := w.menuAction(tr, moveMoreID)
		move.Label = tr.MoveToRight()
		if right {
			move.Label = tr.MoveToLeft()
		}
		showPopupMenu(cx, []desktop.MenuItem{move}, e.PagePosition, ref.Focus)
	}, Children: []core.Node{menu.anchorButton(cx, button, func() []contextMenuItem {
		return popupMenuItems(w.toolWindowMenu(tr, true))
	}, core.Overlay{Placement: placement, Align: core.AlignStart, Offset: 4, LabelFunc: tr.ToolWindows})}}
}

func (w *workbench) dockStripeButton(cx *core.Scope, tree *projectTree, window toolWindow, ref *core.Ref, sizing func() stripeSize) core.Node {
	d, id := tree.docks, window.id
	label := func() string { return w.actions.byID(window.action).label(locales.For(cx)) }
	button := iconButton(cx, id+".toggle", label, window.icon, 30, func() {
		if d.visible(id) {
			w.hideDock(tree, id)
		} else {
			w.runAction(window.action)
		}
	})
	button.Ref = ref
	button.Selected = func() bool { return d.visible(id) }
	button.StyleFunc = func() core.Style {
		p, m := cx.Palette(), w.metrics()
		s := w.stripeButtonStyle(cx)
		size := sizing()
		s.Width, s.Height = core.Pt(size.width), core.Pt(m.stripe)
		if size.names {
			s.Height, s.Gap = core.Pt(m.namedStripeHeight), 3
		}
		if d.visible(id) {
			s.Background = p.SurfacePressed
			s.Color = p.Colors["strong"]
			s.Hover = &core.Style{Background: s.Background, Color: s.Color}
		}
		return s
	}
	button.Children = []core.Node{w.chromeIcon(window.icon),
		core.Show{When: func() bool { return sizing().names }, Then: func(*core.Scope) core.Node {
			return core.Text{TestID: id + ".stripeName", ContentFunc: label, MaxLines: 1,
				Style: core.Style{FontSize: tinySize, MaxWidth: core.Pct(100), TextAlign: core.TextAlignCenter},
				StyleFunc: func() core.Style {
					if d.visible(id) {
						return core.Style{}
					}
					return core.Style{Color: cx.Palette().Colors["secondary"]}
				}}
		}}}
	var count func() int
	switch id {
	case commitPaneID:
		count = func() int {
			status := tree.git.status.Get()
			if status == nil {
				return 0
			}
			total := 0
			for _, change := range status.Changes {
				if change.Untracked() && tree.root.IgnoredName(filepath.Base(change.Path)) {
					continue
				}
				if gitCanceledAddition(change) {
					continue
				}
				total++
			}
			return total
		}
	case problemsPaneID:
		count = w.problemErrorCount.Get
	case buildPaneID:
		count = func() int {
			if session := tree.executions.build.Get(); session != nil {
				if result := session.build.Get(); result != nil {
					return len(result.messages)
				}
			}
			return 0
		}
	case runPaneID:
		count = func() int {
			total := 0
			for _, tab := range tree.executions.tabs.Get() {
				if tab.active.Get() {
					total++
				}
			}
			return total
		}
	case debugPaneID:
		count = func() int {
			total := 0
			for _, tab := range tree.debug.tabs.Get() {
				if tab.active.Get() {
					total++
				}
			}
			return total
		}
	}
	if count != nil {
		button.Children[0] = w.toolStripeCountIcon(button.Children[0], id, count)
	}
	var node core.Node = button
	if id == notificationsPane {
		node = w.notificationBadge(cx, tree, button)
	}
	return core.View{PanActivation: core.PanActivation{ActiveOffsetX: 5, ActiveOffsetY: 5},
		OnPan: func(event core.PanEvent) { w.dragToolWindow(tree, window, event) },
		StyleFunc: func() core.Style {
			if d.stripeDrag.Get().id == id {
				return core.Style{Opacity: core.Alpha(0.6)}
			}
			return core.Style{}
		},
		OnContextMenu: func(e core.ContextMenuEvent) {
			showPopupMenu(cx, w.stripeButtonMenu(tree, window, locales.For(cx)), e.PagePosition, nil)
		}, Children: []core.Node{node}}
}

func (w *workbench) stripeButtonStyle(cx *core.Scope) core.Style {
	style := hoverStyle(cx)
	if w.compact.Get() {
		style.CornerRadius = 4
	}
	return style
}

func (w *workbench) stripeButtonMenu(tree *projectTree, window toolWindow, tr locales.Messages) []desktop.MenuItem {
	return []desktop.MenuItem{
		{Label: tr.HideToolWindowButton(), OnSelect: func() { w.removeDockButton(tree, window.id) }},
		{Separator: true}, w.moveDockMenu(tree, window, tr), {Separator: true}, w.menuAction(tr, "appearance.toolNames"),
	}
}

func (w *workbench) moveDockMenu(tree *projectTree, window toolWindow, tr locales.Messages) desktop.MenuItem {
	d, id := tree.docks, window.id
	layout := d.layout.Get()
	current := layout.Slot(id, window.slot)
	targets := []struct {
		slot  docking.Slot
		label string
	}{
		{docking.LeftTop, tr.LeftTop()}, {docking.LeftBottom, tr.LeftBottom()},
		{docking.BottomLeft, tr.BottomLeft()}, {docking.BottomRight, tr.BottomRight()},
		{docking.RightBottom, tr.RightBottom()}, {docking.RightTop, tr.RightTop()},
	}
	move := desktop.MenuItem{Label: tr.MoveTo()}
	for _, target := range targets {
		move.Items = append(move.Items, desktop.MenuItem{Label: target.label, Checkable: target.slot == current,
			Checked: target.slot == current, Disabled: target.slot == current,
			OnSelect: func() { w.moveDock(tree, window, target.slot, "") }})
	}
	move.Items = append(move.Items, desktop.MenuItem{Separator: true}, desktop.MenuItem{
		Label: tr.RestoreDefaultToolLayout(), OnSelect: func() {
			layout := d.layout.Get()
			layout.Placements, layout.Orders, layout.Buttons, layout.ViewModes, layout.Maximized = nil, nil, nil, nil, ""
			tree.applyDockLayout(layout)
			w.focusActiveEditor()
		}})
	return move
}

func (w *workbench) toolStripeCountIcon(icon core.Node, id string, count func() int) core.Node {
	return core.View{Children: []core.Node{icon, core.Show{
		When: func() bool { return !w.chromePreferences.Get().HideToolWindowBadges && count() > 0 },
		Then: func(cx *core.Scope) core.Node {
			return core.Text{TestID: id + ".stripe-count", ContentFunc: func() string {
				n := count()
				if n > 99 {
					return "99+"
				}
				return strconv.Itoa(n)
			}, Style: core.Style{Position: core.Absolute, Top: core.Pt(-5), Left: core.Pt(10), MinWidth: core.Pt(13),
				Height: core.Pt(13), Padding: core.Symmetric(0, 3), CornerRadius: 7, LineHeight: 13, FontWeight: ui.Semibold,
				TextAlign: core.TextAlignCenter, PointerEvents: core.PointerEventsNone},
				StyleFunc: func() core.Style {
					return w.interfaceStyle(9).Merge(core.Style{Background: role(cx, "border")(), Color: role(cx, "strong")()})
				}}
		},
	}}}
}
