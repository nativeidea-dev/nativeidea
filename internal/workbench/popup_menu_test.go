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
