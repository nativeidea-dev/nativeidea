package workbench

import (
	"fmt"
	"strconv"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestPopupMenuPrimaryActionAndSubmenu(t *testing.T) {
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) { w = value })
	primary, child := 0, 0
	open := func(hasPrimary bool) {
		app.Post(func() {
			item := desktop.MenuItem{Label: "Parent", Items: []desktop.MenuItem{{Label: "Child", OnSelect: func() { child++ }}}}
			if hasPrimary {
				item.OnSelect = func() { primary++ }
			}
			w.cx.Run(func() { showPopupMenu(w.cx, []desktop.MenuItem{item}, core.Point{X: 400, Y: 200}, nil) })
		})
		app.WaitFor("id:workbench-menu >> role:menuitem Parent", uiWait)
	}
	open(true)
	app.Press("id:workbench-menu >> role:menuitem Parent")
	app.WaitForGone("id:workbench-menu", uiWait)
	app.Post(func() {
		if primary != 1 || child != 0 {
			t.Error("primary click did not run the parent's action")
		}
	})
	open(true)
	app.Key("Right")
	app.WaitFor("id:workbench-menu.submenu >> role:menuitem Child", uiWait)
	app.Key("Enter")
	app.WaitForGone("id:workbench-menu", uiWait)
	app.Post(func() {
		if primary != 1 || child != 1 {
			t.Error("Right/Enter did not choose the child action")
		}
	})
	open(false)
	app.Key("Enter")
	app.WaitFor("id:workbench-menu.submenu >> role:menuitem Child", uiWait)
	app.Key("Escape")
	app.WaitForGone("id:workbench-menu.submenu", uiWait)
	app.WaitFor("id:workbench-menu", uiWait)
	app.Key("Escape")
	app.WaitForGone("id:workbench-menu", uiWait)
}

func TestContextMenuSubmenuDismissesOnScroll(t *testing.T) {
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) { w = value })
	items := make([]desktop.MenuItem, 0, 32)
	for i := 1; i <= 32; i++ {
		label := fmt.Sprintf("Entry %02d", i)
		item := desktop.MenuItem{Label: label}
		if i == 2 || i == 28 {
			item.Items = []desktop.MenuItem{{Label: fmt.Sprintf("Sub %02d", i)}}
		}
		items = append(items, item)
	}
	app.Post(func() {
		w.cx.Run(func() { showPopupMenu(w.cx, items, core.Point{X: 120, Y: 40}, nil) })
	})
	const (
		scroll  = "id:workbench-menu.items"
		submenu = "id:workbench-menu.submenu"
	)
	app.WaitFor("id:workbench-menu >> role:menuitem \"Entry 02\"", uiWait)
	app.Hover("id:workbench-menu >> role:menuitem \"Entry 02\"")
	app.WaitFor(submenu+" >> role:menuitem \"Sub 02\"", uiWait)

	// Scrolling the menu list must immediately dismiss the open nested submenu.
	app.Scroll(scroll, 260)
	app.WaitForGone(submenu, uiWait)

	// Scrolling to a lower parent item and hovering opens its submenu cleanly beside the visible row.
	bottomItem := "id:workbench-menu >> role:menuitem \"Entry 28\""
	app.ScrollIntoView(bottomItem)
	app.Hover(bottomItem)
	subBounds := app.WaitFor(submenu+" >> role:menuitem \"Sub 28\"", uiWait).Bounds()
	scrollBounds := app.Find(scroll).Bounds()
	if subBounds.Origin.Y > scrollBounds.Origin.Y+scrollBounds.Size.Height {
		t.Fatalf("nested submenu detached below menu viewport: sub=%+v scroll=%+v", subBounds, scrollBounds)
	}

	// Scrolling back to top dismisses the bottom item's submenu immediately.
	app.ScrollTo(scroll, core.Point{Y: 0})
	app.WaitForGone(submenu, uiWait)
	app.Key("Escape")
	app.WaitForGone("id:workbench-menu", uiWait)
}

func TestContextMenuAnchorHiddenDismissesSilentlyWithoutReveal(t *testing.T) {
	// 1. Direct contextMenuPopup with prevOnPosition + back(): when NSGo reports
	// AnchorHidden: true because the anchor scrolled out of view, prevOnPosition handles
	// silent dismissal without calling back() or yanking the scroll view back.
	var backCalls, onPositionHiddenCalls int
	var scrollRef *core.Ref
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		open := core.NewSignal(cx, false)
		anchorRef := new(core.Ref)
		scrollRef = new(core.Ref)
		rows := make([]core.Node, 0, 30)
		for i := range 30 {
			var r *core.Ref
			id := fmt.Sprintf("anchor-row-%02d", i)
			if i == 0 {
				r = anchorRef
			}
			rows = append(rows, core.View{
				Ref: r, TestID: id, Role: core.RoleButton, Label: id,
				Style: core.Style{Height: core.Pt(30)},
				OnPress: func(core.PressEvent) {
					if i == 0 {
						open.Set(true)
					}
				},
			})
		}
		return core.View{Style: fill, Children: []core.Node{
			core.Scroll{
				Ref: scrollRef, TestID: "host-scroll",
				Style:    core.Style{Height: core.Pt(180)},
				Children: rows,
			},
			core.Dynamic(func(cx *core.Scope) core.Node {
				if !open.Get() {
					return nil
				}
				dismiss := func(run func()) {
					open.Set(false)
					if run != nil {
						run()
					}
				}
				back := func() {
					backCalls++
					open.Set(false)
					anchorRef.Reveal(core.RevealOptions{Vertical: core.ScrollAlignNearest})
				}
				return contextMenuPopup(cx, core.Overlay{
					TestID: "anchor-submenu", Label: "Submenu",
					Anchor: anchorRef, Placement: core.PlaceRight, Align: core.AlignStart, Offset: 4,
					OnCancel: back,
					OnPosition: func(pos core.OverlayPosition) {
						if pos.AnchorHidden {
							onPositionHiddenCalls++
							open.Set(false)
						}
					},
				}, []contextMenuItem{{label: "Action"}}, dismiss, back)
			}),
		}}
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(640, 480))
	_ = scrollRef

	app.Press("id:anchor-row-00")
	app.WaitFor("id:anchor-submenu >> role:menuitem Action", uiWait)

	// Scroll anchor-row-00 completely out of host-scroll so NSGo reports AnchorHidden: true.
	app.ScrollTo("id:host-scroll", core.Point{Y: 300})
	app.WaitForGone("id:anchor-submenu", uiWait)
	if onPositionHiddenCalls == 0 {
		t.Fatal("expected OnPosition(AnchorHidden: true) to fire when anchor scrolled out of view")
	}
	if backCalls != 0 {
		t.Fatalf("AnchorHidden called back() %d times, want 0 (silent dismissal must not call back/Reveal)", backCalls)
	}
	if got := app.Find("id:host-scroll").Offset.Y; got < 250 {
		t.Fatalf("host-scroll was yanked back to Y=%v after AnchorHidden dismissal, want >= 250", got)
	}

	// 2. Real nested workbench-menu submenu: scrolling parent menu dismisses submenu silently
	// without yanking parent scroll offset back to the off-screen parent item.
	var w *workbench
	app2 := startWelcomeFixture(t, func(value *workbench) { w = value })
	items := make([]desktop.MenuItem, 0, 32)
	for i := 1; i <= 32; i++ {
		item := desktop.MenuItem{Label: fmt.Sprintf("Entry %02d", i)}
		if i == 2 {
			item.Items = []desktop.MenuItem{{Label: "Nested Action"}}
		}
		items = append(items, item)
	}
	app2.Post(func() {
		w.cx.Run(func() { showPopupMenu(w.cx, items, core.Point{X: 120, Y: 40}, nil) })
	})
	app2.WaitFor("id:workbench-menu >> role:menuitem \"Entry 02\"", uiWait)
	app2.Hover("id:workbench-menu >> role:menuitem \"Entry 02\"")
	app2.WaitFor("id:workbench-menu.submenu >> role:menuitem \"Nested Action\"", uiWait)

	app2.ScrollTo("id:workbench-menu.items", core.Point{Y: 280})
	app2.WaitForGone("id:workbench-menu.submenu", uiWait)
	if got := app2.Find("id:workbench-menu.items").Offset.Y; got < 250 {
		t.Fatalf("parent menu scroll was yanked back to Y=%v after silent submenu dismissal, want >= 250", got)
	}
	app2.Key("Escape")
	app2.WaitForGone("id:workbench-menu", uiWait)
}

func chooseWorkbenchMenu(app *nsgotest.App, path ...string) {
	menu := "id:" + popupMenuID
	for _, label := range path {
		item := menu + " >> label:\"" + label + "\""
		bounds := app.WaitFor(item, uiWait).Bounds()
		scroll := menu + ".items"
		viewport := app.Find(scroll).Bounds()
		top, bottom := viewport.Origin.Y, viewport.Origin.Y+viewport.Size.Height
		if bounds.Origin.Y < top {
			app.Scroll(scroll, bounds.Origin.Y-top)
		} else if end := bounds.Origin.Y + bounds.Size.Height; end > bottom {
			app.Scroll(scroll, end-bottom)
		}
		app.Press(item)
		menu += ".submenu"
	}
}

func chooseRunConfigType(app *nsgotest.App, label string) {
	selector := "id:run-config.add.types >> role:option " + strconv.Quote(label)
	if !app.Exists(selector) {
		search := "id:run-config.add.types >> role:textbox"
		app.Clear(search)
		app.Type(search, label)
		app.WaitFor(selector, uiWait)
	}
	app.Press(selector)
}
