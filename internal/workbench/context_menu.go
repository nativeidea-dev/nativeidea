package workbench

import (
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
)

type contextMenuItem struct {
	label            string
	icon             glyph
	svg              *core.SVG
	shortcut         string
	mnemonic         string
	header           bool
	checkable        bool
	checked, radio   bool
	disabled, danger bool
	run              func()
	children         []contextMenuItem
}

func refVisibleInScroll(anchor, scroll *core.Ref) bool {
	if anchor == nil || scroll == nil {
		return false
	}
	ab, okA := anchor.Bounds()
	sb, okS := scroll.Bounds()
	if !okA || !okS || ab.Size.Width <= 0 || ab.Size.Height <= 0 || sb.Size.Width <= 0 || sb.Size.Height <= 0 {
		return false
	}
	return ab.Origin.X < sb.Origin.X+sb.Size.Width &&
		ab.Origin.X+ab.Size.Width > sb.Origin.X &&
		ab.Origin.Y < sb.Origin.Y+sb.Size.Height &&
		ab.Origin.Y+ab.Size.Height > sb.Origin.Y
}

func refRelativeOrigin(target, container *core.Ref) (core.Point, bool) {
	if target == nil || container == nil {
		return core.Point{}, false
	}
	tb, okT := target.Bounds()
	cb, okC := container.Bounds()
	if !okT || !okC {
		return core.Point{}, false
	}
	return core.Point{X: tb.Origin.X - cb.Origin.X, Y: tb.Origin.Y - cb.Origin.Y}, true
}

func pointMoved(a, b core.Point) bool {
	const eps = 0.25
	return math.Abs(float64(a.X-b.X)) > eps || math.Abs(float64(a.Y-b.Y)) > eps
}

func shouldDismissOnScroll(
	e core.ScrollEvent,
	lastOffset *core.Point,
	menuOpen bool,
	target, scroll *core.Ref,
	openedPos core.Point,
	hasOpenedPos bool,
) bool {
	if e.Stale {
		return false
	}
	changed := pointMoved(e.Offset, *lastOffset)
	*lastOffset = e.Offset
	if !menuOpen {
		return false
	}
	if hasOpenedPos && target != nil {
		if curPos, ok := refRelativeOrigin(target, scroll); ok && !pointMoved(curPos, openedPos) {
			return false
		}
		return true
	}
	return changed
}

func contextMenuPopup(cx *core.Scope, menu core.Overlay, items []contextMenuItem, dismiss func(func()), back func()) core.Node {
	var enabled []int
	var hasIcons, hasSubmenus bool
	for index, item := range items {
		if item.label != "" && !item.header && !item.disabled {
			enabled = append(enabled, index)
		}
		hasIcons = hasIcons || item.icon != "" || item.svg != nil || item.checkable
		hasSubmenus = hasSubmenus || len(item.children) > 0
	}
	if len(items) == 0 {
		return nil
	}
	refs := make([]core.Ref, len(items))
	panelRef := new(core.Ref)
	scrollRef := new(core.Ref)
	var lastScrollOffset core.Point
	var openedSubmenuAnchor *core.Ref
	var openedSubmenuPos core.Point
	var hasOpenedSubmenuPos bool
	active := core.NewSignal(cx, -1)
	submenu := core.NewSignal(cx, -1)
	openSubmenu := func(index int) {
		if index >= 0 && index < len(refs) && refVisibleInScroll(&refs[index], scrollRef) {
			openedSubmenuAnchor = &refs[index]
			openedSubmenuPos, hasOpenedSubmenuPos = refRelativeOrigin(openedSubmenuAnchor, scrollRef)
			submenu.Set(index)
		}
	}
	dismissSubmenu := func() {
		openedSubmenuAnchor = nil
		hasOpenedSubmenuPos = false
		if submenu.GetUntracked() != -1 {
			submenu.Set(-1)
		}
	}
	focus := func(index int) {
		active.Set(index)
		refs[index].Focus()
		refs[index].Reveal(core.RevealOptions{Vertical: core.ScrollAlignNearest})
	}
	activate := func(index int) {
		item := items[index]
		if len(item.children) != 0 && item.run == nil {
			openSubmenu(index)
		} else {
			dismiss(item.run)
		}
	}
	onKey := func(e core.KeyEvent) bool {
		if e.Modifiers.Control || e.Modifiers.Alt || e.Modifiers.Platform {
			return false
		}
		index := active.Get()
		if index == -1 {
			return false
		}
		switch e.Key {
		case "escape":
			menu.OnCancel()
		case "down", "up", "home", "end":
			next := slices.Index(enabled, index)
			switch e.Key {
			case "down":
				next = (next + 1) % len(enabled)
			case "up":
				next = (next + len(enabled) - 1) % len(enabled)
			case "home":
				next = 0
			case "end":
				next = len(enabled) - 1
			}
			submenu.Set(-1)
			focus(enabled[next])
		case "right":
			if len(items[index].children) != 0 {
				openSubmenu(index)
			}
		case "left":
			if back != nil {
				back()
			}
		case "enter", "space":
			activate(index)
		case "tab":
			dismiss(nil)
		default:
			if utf8.RuneCountInString(e.Key) != 1 {
				return false
			}
			key := strings.ToLower(e.Key)
			for _, candidate := range enabled {
				if strings.EqualFold(items[candidate].mnemonic, key) {
					activate(candidate)
					return true
				}
			}
			current := slices.Index(enabled, index)
			for offset := 1; offset <= len(enabled); offset++ {
				next := enabled[(current+offset)%len(enabled)]
				if strings.HasPrefix(strings.ToLower(items[next].label), key) {
					submenu.Set(-1)
					focus(next)
					return true
				}
			}
			return false
		}
		return true
	}

	nodes := make([]core.Node, 0, len(items))
	for index, item := range items {
		if item.label == "" {
			nodes = append(nodes, welcomeMenuSeparator(cx))
			continue
		}
		if item.header {
			nodes = append(nodes, core.Text{Content: item.label,
				Style:     core.Style{Padding: core.Symmetric(3, 8), FontSize: labelSize},
				StyleFunc: ui.Colored(role(cx, "textMuted"))})
			continue
		}
		hasChildren := len(item.children) != 0
		textTint, iconTint := "strong", "icon"
		if item.danger {
			textTint, iconTint = "danger", "danger"
		}
		if item.disabled {
			textTint, iconTint = "faint", "faint"
		}
		tint := role(cx, iconTint)
		icon := item.icon
		if item.checked {
			icon = icons.Check
		}
		children := welcomeMenuContent(cx, func() string { return item.label }, icon, role(cx, textTint), tint, item.shortcut)
		if item.shortcut != "" {
			idx := index
			shortcutNode := children[len(children)-1].(core.Text)
			shortcutNode.StyleFunc = func() core.Style {
				if active.Get() == idx && !item.disabled {
					return core.Style{Color: role(cx, "text")()}
				}
				return core.Style{Color: role(cx, "textMuted")()}
			}
			children[len(children)-1] = shortcutNode
		}
		if item.svg != nil && !item.checked {
			children[0] = core.View{Style: center.Merge(core.Style{Width: core.Pt(16), FlexShrink: core.NoShrink}), Children: []core.Node{
				core.Icon{SVG: item.svg, Style: core.Style{Width: core.Pt(14), Height: core.Pt(14)}, StyleFunc: ui.Colored(tint)},
			}}
		}
		if !hasIcons {
			children = children[1:]
		}
		if hasSubmenus {
			arrow := core.View{Style: core.Style{Width: core.Pt(14), FlexShrink: core.NoShrink, Margin: core.Edges{Left: 4}}}
			if hasChildren {
				arrowTint := "textMuted"
				if item.danger || item.disabled {
					arrowTint = iconTint
				}
				arrow.Children = []core.Node{icons.View(icons.ChevronRight, 14, role(cx, arrowTint))}
				arrow.OnPress = func(core.PressEvent) { openSubmenu(index) }
			}
			children = append(children, arrow)
		}
		itemRole := core.RoleMenuItem
		var checked func() bool
		if item.checkable {
			checked = func() bool { return item.checked }
			itemRole = core.RoleMenuItemCheckbox
			if item.radio {
				itemRole = core.RoleMenuItemRadio
			}
		}
		nodes = append(nodes, core.View{
			Ref: &refs[index], Label: item.label, Role: itemRole, Checked: checked, Style: welcomeMenuRow,
			Disabled: func() bool { return item.disabled }, ShowsExpanded: hasChildren,
			Expanded: func() bool { return submenu.Get() == index },
			StyleFunc: func() core.Style {
				if active.Get() == index {
					return core.Style{Background: cx.Palette().Selection}
				}
				return core.Style{}
			},
			OnKeyDown: onKey,
			OnPress:   func(core.PressEvent) { activate(index) },
			OnFocus:   func() { active.Set(index) },
			OnMouseEnter: func(core.MouseEvent) {
				if item.disabled {
					return
				}
				active.Set(index)
				if hasChildren {
					openSubmenu(index)
				} else if submenu.Get() != -1 {
					submenu.Set(-1)
					focus(index)
				}
			},
			Children: children,
		})
	}

	placed := false
	anchorWasShown := false
	menu.Role = core.RoleMenu
	menu.HoldToRoom = true
	menu.Margin = 6
	prevOnPosition := menu.OnPosition
	menu.OnPosition = func(pos core.OverlayPosition) {
		if prevOnPosition != nil {
			prevOnPosition(pos)
			if pos.AnchorHidden {
				return
			}
		} else if pos.AnchorHidden {
			if anchorWasShown {
				if menu.OnCancel != nil {
					menu.OnCancel()
				} else {
					dismiss(nil)
				}
				return
			}
		} else {
			anchorWasShown = true
		}
		if !placed {
			placed = true
			cx.Post(func() {
				if len(enabled) > 0 {
					if active.Get() == -1 {
						focus(enabled[0])
					}
				} else {
					panelRef.Focus()
				}
			})
		}
	}
	menu.StyleFunc = func() core.Style {
		style := welcomeMenuSurface(cx)
		win := cx.Env().Window()
		width := max(0, win.Width-12)
		style.MinWidth = core.Pt(min(180, width))
		style.MaxWidth = core.Pt(min(420, width))
		maxH := win.Height - 16
		if menu.AnchorBounds != nil && menu.Placement == core.PlaceBottom {
			anchor := menu.AnchorBounds()
			if roomBelow := win.Height - (anchor.Origin.Y + anchor.Size.Height + menu.Offset) - 10; roomBelow > 0 && roomBelow < maxH {
				// Keep the menu strictly inside the window viewport when anchored near the top/middle.
				if roomBelow >= 240 {
					maxH = roomBelow
				}
			}
		}
		if maxH > 0 {
			style.MaxHeight = core.Pt(maxH)
		}
		return style
	}
	menu.Children = []core.Node{
		core.Scroll{
			Ref: scrollRef, TestID: menu.TestID + ".items",
			Style:             core.Style{FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)},
			OnScrollDragStart: func(core.ScrollEvent) { dismissSubmenu() },
			OnMomentumStart:   func(core.ScrollEvent) { dismissSubmenu() },
			OnScroll: func(e core.ScrollEvent) {
				if shouldDismissOnScroll(e, &lastScrollOffset, submenu.GetUntracked() != -1, openedSubmenuAnchor, scrollRef, openedSubmenuPos, hasOpenedSubmenuPos) {
					dismissSubmenu()
				}
			},
			Children: []core.Node{
				core.View{
					Ref:       panelRef,
					Focusable: func() bool { return len(enabled) == 0 },
					OnKeyDown: func(e core.KeyEvent) bool {
						if e.Key == "escape" {
							menu.OnCancel()
							return true
						}
						return false
					},
					Style:    core.Style{Padding: core.Symmetric(6, 0)},
					Children: nodes,
				},
			},
		},
		core.Dynamic(func(cx *core.Scope) core.Node {
			index := submenu.Get()
			if index < 0 {
				return nil
			}
			if index >= len(refs) || !refVisibleInScroll(&refs[index], scrollRef) {
				cx.Post(dismissSubmenu)
				return nil
			}
			closeSubmenu := func() {
				dismissSubmenu()
				focus(index)
			}
			return contextMenuPopup(cx, core.Overlay{TestID: menu.TestID + ".submenu", Label: items[index].label,
				Anchor: &refs[index], Placement: core.PlaceRight, Align: core.AlignStart, Offset: 4, OnCancel: closeSubmenu,
				OnPosition: func(pos core.OverlayPosition) {
					if pos.AnchorHidden || !refVisibleInScroll(&refs[index], scrollRef) {
						dismissSubmenu()
					}
				},
			}, items[index].children, dismiss, closeSubmenu)
		}),
	}
	return menu
}
