package workbench

import (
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
