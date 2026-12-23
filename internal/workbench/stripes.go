package workbench

import (
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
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

func (w *workbench) stripeHorizontalPadding() core.Points {
	if w.compact.Get() {
		return 4
	}
	return 5
}

func (w *workbench) stripeWindowVisible(tree *projectTree, window toolWindow) bool {
	if !tree.toolWindowAvailable(window.id) {
		return false
	}
	if window.id == commitPaneID && !w.nonModalCommit(tree) {
		return false
	}
	if window.id == frameworksPaneID && !tree.dockHasContent(frameworksPaneID) {
		return false
	}
	return true
}

func (w *workbench) stripeTooltip(cx *core.Scope, side docking.Side, testID string, label, shortcut func() string) base.Tooltip {
	placement := core.PlaceRight
	if side == docking.Right {
		placement = core.PlaceLeft
	}
	return base.Tooltip{
		Placement: placement,
		Align:     core.AlignCenter,
		Offset:    6,
		PopupStyle: core.Style{
			Direction:    core.Row,
			AlignItems:   core.AlignCenter,
			Gap:          8,
			Padding:      core.Symmetric(6, 10),
			CornerRadius: 4,
			BorderWidth:  1,
		},
		PopupStyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{
				Background:  p.Colors["popup"],
				BorderColor: p.Colors["popupBorder"],
				Color:       p.Colors["strong"],
				Shadows:     balloonShadows(p),
			}
		},
		Children: []core.Node{
			core.View{
				TestID: testID,
				Style:  row.Merge(core.Style{Gap: 8}),
				Children: []core.Node{
					core.Text{
						ContentFunc: label,
						MaxLines:    1,
						StyleFunc: func() core.Style {
							return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "strong")()})
						},
					},
					core.Show{
						When: func() bool { return shortcut != nil && shortcut() != "" },
						Then: func(cx *core.Scope) core.Node {
							return core.Text{
								TestID:      testID + ".shortcut",
								ContentFunc: shortcut,
								MaxLines:    1,
								StyleFunc: func() core.Style {
									return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "strong")().Faded(0.8)})
								},
							}
						},
					},
				},
			},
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
	barHeight := core.NewSignal(cx, core.Points(0))
	sizing := func() stripeSize {
		if preview := live.Get(); preview.width != 0 {
			return preview
		}
		return w.stripeSize(side)
	}
	collapsed := func() bool {
		if !w.chromePreferences.Get().ToolWindowBars || w.focusedViewMode() {
			return true
		}
		if d.stripeDrag.Get().id != "" || w.moreToolsRight.Get() == right {
			return false
		}
		layout := d.layout.Get()
		for _, slot := range []docking.Slot{primary, primary + 1, lower} {
			for _, window := range d.windowsInSlot(layout, slot, true) {
				if w.stripeWindowVisible(tree, window) {
					return false
				}
			}
		}
		return true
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
		Style:     core.Style{Overflow: core.Hidden},
		OnLayout:  func(b core.Bounds) { barHeight.Set(b.Size.Height) },
		OnFocusIn: func() { focused.Set(true) }, OnFocusOut: func() { focused.Set(false) },
		StyleFunc: func() core.Style {
			if !w.chromePreferences.Get().ToolWindowBars || w.focusedViewMode() {
				return core.Style{Display: core.DisplayNone}
			}
			m := w.metrics()
			if collapsed() {
				return core.Style{Width: core.Pt(m.gap)}
			}
			hPad := w.stripeHorizontalPadding()
			return core.Style{Width: core.Pt(sizing().width + 2*hPad)}
		}, OnContextMenu: func(e core.ContextMenuEvent) {
			showPopupMenu(cx, []desktop.MenuItem{w.menuAction(locales.For(cx), "appearance.toolNames")}, e.PagePosition, nil)
		}, Children: []core.Node{
			core.Scroll{
				TestID:        id + ".scroll",
				HideIndicator: true,
				Style:         fill,
				StyleFunc: func() core.Style {
					if collapsed() {
						return core.Style{Display: core.DisplayNone}
					}
					return core.Style{}
				},
				Children: []core.Node{
					core.View{
						StyleFunc: func() core.Style {
							m := w.metrics()
							gap := m.header - m.stripe
							top, bottom := core.Points(6), core.Points(5)
							if w.compact.Get() {
								top, bottom = 4, 4
							}
							if sizing().names {
								top, gap = 0, 4
							}
							hPad := w.stripeHorizontalPadding()
							s := core.Style{
								Padding: core.Edges{Top: top, Left: hPad, Right: hPad, Bottom: bottom},
								Gap:     gap,
							}
							if h := barHeight.Get(); h > 0 {
								s.MinHeight = core.Pt(h)
							}
							return s
						},
						Children: []core.Node{
							w.stripeGroup(tree, side, refs, primary, sizing),
							core.Show{When: func() bool { return d.stripeDrag.Get().id != "" }, Then: func(cx *core.Scope) core.Node {
								return core.View{Ref: &refs.separator, Style: core.Style{Height: core.Pt(1), Width: core.Pt(16), AlignSelf: core.AlignCenter, Margin: core.Symmetric(2, 0)},
									StyleFunc: func() core.Style { return core.Style{Background: cx.Palette().Border} }}
							}},
							w.stripeGroup(tree, side, refs, primary+1, sizing),
							core.Show{When: func() bool { return w.moreToolsRight.Get() == right }, Then: func(cx *core.Scope) core.Node {
								return w.moreToolWindows(cx, right, &refs.more, sizing)
							}},
							core.View{Ref: &refs.spacer, Style: fill},
							w.stripeGroup(tree, side, refs, lower, sizing),
						},
					},
				},
			},
			core.Show{When: func() bool { return !collapsed() }, Then: func(cx *core.Scope) core.Node {
				return w.stripeResizeHandle(cx, side, live)
			}},
			core.View{TestID: id + ".drop-indicator", Style: core.Style{Position: core.Absolute, Left: core.Pt(6), Right: core.Pt(6), Height: core.Pt(2), CornerRadius: 1, ZIndex: 5, PointerEvents: core.PointerEventsNone},
				StyleFunc: func() core.Style {
					target := d.stripeDrag.Get()
					if target.id == "" || target.slot != primary && target.slot != primary+1 && target.slot != lower {
						return core.Style{Display: core.DisplayNone}
					}
					return core.Style{Top: core.Pt(target.marker), Background: cx.Palette().Accent}
				}},
		}}
}

func (w *workbench) stripeGroup(tree *projectTree, side docking.Side, refs *stripeRefs, slot docking.Slot, sizing func() stripeSize) core.Node {
	return core.Each(func() []toolWindow {
		windows := tree.docks.windowsInSlot(tree.docks.layout.Get(), slot, true)
		return slices.DeleteFunc(windows, func(window toolWindow) bool {
			return !w.stripeWindowVisible(tree, window)
		})
	}, func(window toolWindow) string { return window.id }, func(cx *core.Scope, window func() toolWindow, _ func() int) core.Node {
		win := window()
		ref := new(core.Ref)
		refs.buttons[win.id] = ref
		cx.Cleanup(func() {
			if refs.buttons[win.id] == ref {
				delete(refs.buttons, win.id)
			}
			if tree.docks.stripeDrag.GetUntracked().id == win.id {
				tree.docks.stripeDrag.Set(stripeDrag{})
			}
		})
		return w.dockStripeButton(cx, tree, side, win, ref, sizing)
	})
}

func (w *workbench) moreToolWindows(cx *core.Scope, right bool, ref *core.Ref, sizing func() stripeSize) core.Node {
	tr := locales.For(cx)
	menu := newPopupMenu(cx)
	side := docking.Left
	placement := core.PlaceRight
	if right {
		side = docking.Right
		placement = core.PlaceLeft
	}
	button := iconButton(cx, "toolwindow.more", tr.MoreToolWindows, icons.More, 30, nil)
	button.Ref = ref
	button.Tooltip = w.stripeTooltip(cx, side, "toolwindow.more.tooltip", tr.MoreToolWindows, nil)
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

func (w *workbench) dockStripeButton(cx *core.Scope, tree *projectTree, side docking.Side, window toolWindow, ref *core.Ref, sizing func() stripeSize) core.Node {
	d, id := tree.docks, window.id
	label := func() string { return w.actions.byID(window.action).label(locales.For(cx)) }
	shortcut := func() string {
		if key := w.primaryShortcut(w.actions.byID(window.action)); key != "" {
			return cx.KeyLabel(key)
		}
		return ""
	}
	dropOver := core.NewSignal(cx, false)
	button := iconButton(cx, id+".toggle", label, window.icon, 30, func() {
		if d.visible(id) {
			w.hideDock(tree, id)
		} else {
			w.runAction(window.action)
		}
	})
	button.Ref = ref
	button.Style = center.Merge(core.Style{CornerRadius: 6})
	button.Selected = func() bool { return d.visible(id) }
	button.Tooltip = w.stripeTooltip(cx, side, id+".tooltip", label, shortcut)
	button.StyleFunc = func() core.Style {
		p, m := cx.Palette(), w.metrics()
		s := w.stripeButtonStyle(cx)
		size := sizing()
		s.Width = core.Pt(size.width)
		if size.names {
			s.MinHeight = core.Pt(m.namedStripeHeight)
			s.Padding = core.Symmetric(2, 2)
			s.Gap = 3
		} else {
			s.Height = core.Pt(m.stripe)
		}
		visible := d.visible(id)
		focused := visible && w.pane.Get() == id
		switch {
		case dropOver.Get():
			s.Background = p.Selection
			s.Color = p.Colors["strong"]
			s.OutlineWidth = 2
			s.OutlineOffset = -2
			s.OutlineColor = p.Accent
		case focused:
			s.Background = p.Colors["toolbarSelected"]
			s.Color = p.Colors["strong"]
			s.Hover = &core.Style{Background: p.Colors["toolbarSelectedHover"], Color: p.Colors["strong"]}
		case visible:
			s.Background = p.SurfacePressed
			s.Color = p.Text
			s.Hover = &core.Style{Background: p.SurfacePressed, Color: p.Colors["strong"]}
		}
		return s
	}
	button.Children = []core.Node{w.dockStripeIcon(cx, window),
		core.Show{When: func() bool { return sizing().names }, Then: func(cx *core.Scope) core.Node {
			twoLines := core.NewMemo(cx, func() bool {
				return sizing().width > 62 && len(strings.Fields(label())) > 1
			})
			return core.Dynamic(func(cx *core.Scope) core.Node {
				maxLines := 1
				if twoLines.Get() {
					maxLines = 2
				}
				return core.Text{
					TestID:      id + ".stripeName",
					ContentFunc: label,
					MaxLines:    maxLines,
					Style: core.Style{
						MaxWidth:     core.Pct(100),
						TextAlign:    core.TextAlignCenter,
						TextOverflow: core.EllipsizeTail,
					},
					StyleFunc: func() core.Style {
						s := w.interfaceStyle(tinySize)
						if !d.visible(id) {
							s.Color = cx.Palette().Colors["secondary"]
						}
						return s
					},
				}
			})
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
			session := tree.executions.build.Get()
			if session == nil {
				return 0
			}
			failed := session.failed != nil && session.failed.Get()
			result := session.build.Get()
			if result == nil || result.cancelled || (!failed && !result.failed) {
				return 0
			}
			return buildMessageErrorCount(result.messages)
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
	case notificationsPane:
		count = func() int {
			unread := 0
			for _, item := range tree.notifications.items.Get() {
				if item.unread && item.log {
					unread++
				}
			}
			return unread
		}
	case servicesPaneID:
		count = func() int { return w.runningServicesCount(tree) }
	case todoPaneID:
		count = func() int { return w.projectTODOCount(tree) }
	case comparePaneID:
		count = func() int {
			total := 0
			for _, tab := range w.allTabs() {
				if tab.input != nil && tab.input.icon == icons.Diff {
					total++
				}
			}
			return total
		}
	}
	if count != nil {
		button.Children[0] = w.toolStripeCountIcon(cx, button.Children[0], id, count)
	}
	var altDown bool
	wrapper := core.View{
		PanActivation: core.PanActivation{ActiveOffsetX: 5, ActiveOffsetY: 5},
		OnMouseDown:   func(e core.MouseButtonEvent) { altDown = e.Modifiers.Alt },
		OnMouseUp:     func(core.MouseButtonEvent) { altDown = false },
		OnPan: func(event core.PanEvent) {
			w.dragToolWindow(tree, window, event, altDown)
			if event.Phase == core.GestureEnded || event.Phase == core.GestureCancelled {
				altDown = false
			}
		},
		StyleFunc: func() core.Style {
			if d.stripeDrag.Get().id == id {
				return core.Style{Opacity: core.Alpha(0.4)}
			}
			return core.Style{}
		},
		OnContextMenu: func(e core.ContextMenuEvent) {
			showPopupMenu(cx, w.stripeButtonMenu(tree, window, locales.For(cx)), e.PagePosition, nil)
		},
		Children: []core.Node{button},
	}
	if id == terminalPaneID {
		acceptsTerminalDrop := func(e core.ValueDropEvent) *terminalTab {
			payload := w.editorTabDropPayload(e)
			if payload == nil || payload.source != w || payload.tab == nil || payload.tab.input == nil {
				return nil
			}
			return payload.tab.input.terminal
		}
		wrapper.Desktop = core.DesktopViewProps{
			DropValueTypes:   []string{editorTabDragType},
			DropValueActions: desktop.DragActionMove,
			OnValueDragEnter: func(e core.ValueDropEvent) {
				dropOver.Set(acceptsTerminalDrop(e) != nil)
			},
			OnValueDragMove: func(e core.ValueDropEvent) {
				dropOver.Set(acceptsTerminalDrop(e) != nil)
			},
			OnValueDragLeave: func(core.ValueDropEvent) {
				dropOver.Set(false)
			},
			OnValueDrop: func(e core.ValueDropEvent) {
				dropOver.Set(false)
				if tab := acceptsTerminalDrop(e); tab != nil {
					w.moveTerminalToWindow(tree, tab)
				}
			},
		}
	}
	return wrapper
}

func (w *workbench) stripeButtonStyle(cx *core.Scope) core.Style {
	style := hoverStyle(cx)
	style.Color = cx.Palette().Colors["textMuted"]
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
			layout.Placements, layout.Orders, layout.Buttons, layout.ViewModes, layout.Maximized, layout.MaximizedWindows = nil, nil, nil, nil, "", nil
			tree.applyDockLayout(layout)
			w.focusActiveEditor()
		}})
	return move
}

func (w *workbench) toolStripeCountIcon(cx *core.Scope, icon core.Node, id string, count func() int) core.Node {
	value := core.NewMemo(cx, count)
	return core.View{Children: []core.Node{icon, core.Show{
		When: func() bool { return !w.chromePreferences.Get().HideToolWindowBadges && value.Get() > 0 },
		Then: func(cx *core.Scope) core.Node {
			return core.Text{TestID: id + ".stripe-count", ContentFunc: func() string {
				n := value.Get()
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
