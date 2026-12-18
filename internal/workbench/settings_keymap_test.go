package workbench

import (
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestSettingsKeymapSearchAndFilter(t *testing.T) {
	app := startWelcomeFixture(t, nil)
	settings := openSettingsSearchResult(t, app, "Find in Files", "Keymap")
	const (
		search = "id:settings.keymap.search"
		scope  = "id:settings.keymap.actions"
		found  = scope + ` >> role:treeitem "Find in Files…"`
		zoom   = scope + ` >> role:treeitem "Zoom IDE In"`
	)
	settings.WaitFor(found, uiWait)
	if settings.Exists(zoom) {
		t.Fatal("Settings search did not filter the Keymap action tree")
	}

	settings.Press("id:settings.keymap.clearFiltering")
	settings.Press("id:settings.keymap.collapseAll")
	settings.WaitForGone(found, uiWait)
	settings.WaitFor(scope+` >> role:treeitem "Main Menu"`, uiWait)
	settings.Type(search, "command shift f")
	settings.WaitFor(found, uiWait)
	settings.Clear(search)
	settings.Type(search, "wrong-action-name")
	settings.WaitFor("id:settings.keymap.empty", uiWait)
	settings.Press("id:settings.keymap.clearFiltering")
	settings.Press("id:settings.keymap.byShortcut")
	settings.WaitUntil(uiWait, func() bool { return settings.Find("id:settings.keymap.filterStroke").Focused })
	settings.Key("ctrl+alt+=")
	settings.WaitFor(zoom, uiWait)
	if settings.Exists(found) {
		t.Fatal("recorded filter displayed an action with a different shortcut")
	}
	settings.Press("id:settings.keymap.clearShortcut")
	settings.WaitForGone(zoom, uiWait)
	settings.Press("id:settings.keymap.expandAll")
	settings.Press("id:settings.keymap.byShortcut")
	settings.Type(search, "ZII")
	settings.WaitFor(zoom, uiWait)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestActionKeymapExecutesTwoStrokeBinding(t *testing.T) {
	var w *workbench
	app := startWelcomeFixture(t, func(wb *workbench) {
		w = wb
		wb.storeSetting(wb.keymap.Set(map[string]string{
			"view.zoomIn": "ctrl+shift+alt+k ctrl+shift+alt+c",
		}))
	})
	const workbenchView = "id:workbench"

	app.Key("ctrl+shift+alt+c")
	app.Settle()
	if got := w.uiZoom.Get(); got != 100 {
		t.Fatalf("the second stroke alone changed the zoom to %d%%", got)
	}
	app.Key("ctrl+shift+alt+k")
	app.Settle()
	if got := w.uiZoom.Get(); got != 100 {
		t.Fatalf("the first stroke alone changed the zoom to %d%%", got)
	}
	app.Key("ctrl+shift+alt+c")
	app.WaitUntil(uiWait, func() bool { return w.uiZoom.Get() == 110 })

	app.Key("ctrl+alt+0")
	app.WaitUntil(uiWait, func() bool { return w.uiZoom.Get() == 100 })
	app.Key("ctrl+shift+alt+k")
	app.Key("escape")
	app.Key("ctrl+shift+alt+c")
	app.Settle()
	if got := w.uiZoom.Get(); got != 100 {
		t.Fatalf("an incomplete two-stroke binding changed the zoom to %d%%", got)
	}
	if !app.Exists(workbenchView) {
		t.Fatal("the workbench disappeared while cancelling a pending key sequence")
	}
}

func TestSettingsKeymapMouseBindings(t *testing.T) {
	app, _, _ := editorFixture(t)
	const (
		content = "id:editor-text >> text:原文😀"
		editor  = "id:editor-text"
		action  = `id:settings.keymap.actions >> role:treeitem "Zoom IDE In"`
		pad     = "id:settings.keymap.mousePad"
		assign  = "id:settings.keymap.assign"
		value   = "id:settings.keymap.strokeValue"
	)
	settings := openSettingsPage(t, app, "General")
	settings.Press("id:settings.editorGeneral.wheelZoom")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = openSettingsPage(t, app, "Keymap")
	settings.Type("id:settings.keymap.search", "Zoom IDE In")
	record := func() {
		t.Helper()
		settings.WaitFor(action, uiWait)
		settings.Press(action)
		settings.Key("enter")
		settings.Press(`role:menuitem "Add Mouse Shortcut"`)
		settings.WaitFor(pad, uiWait)
	}
	record()
	settings.MouseDownWith(pad, core.MouseButtonLeft, core.Modifiers{Shift: true})
	settings.MouseUpWith(pad, core.MouseButtonLeft, core.Modifiers{Shift: true})
	settings.RightClick(pad)
	if !settings.Find(assign).Props.Disabled {
		t.Fatal("a plain selection or context click was captured")
	}
	settings.MouseDown(pad, core.MouseButtonMiddle)
	settings.MouseUp(pad, core.MouseButtonMiddle)
	settings.WaitUntil(uiWait, func() bool { return settings.Find(value).Text == "Middle Click" })
	settings.Press(assign)
	settings.Press("id:settings.keymap.conflictRemove")
	settings.WaitForGone(pad, uiWait)

	record()
	settings.MouseDown(pad, core.MouseButtonMiddle)
	settings.MouseUp(pad, core.MouseButtonMiddle)
	settings.WaitUntil(uiWait, func() bool {
		return settings.Find("id:settings.keymap.status").Text == "The action already has this shortcut"
	})
	zoomModifier := core.Modifiers{Platform: true}
	if nsgotest.Target() == "" {
		settings.Wheel(pad, core.Point{Y: 40}, zoomModifier)
		settings.WaitUntil(uiWait, func() bool { return settings.Find(value).Text == "⌘ Wheel Up" })
		settings.WaitFor("id:settings.keymap.zoomConflict", uiWait)
		settings.Press(assign)
	} else {
		settings.Press("id:settings.keymap.recordCancel")
	}
	settings.WaitForGone(pad, uiWait)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	const workbench = "id:workbench"
	before := app.Find(content).Bounds().Size.Height
	initial := app.Find(workbench).Frame.Size
	app.MouseDown(editor, core.MouseButtonMiddle)
	app.MouseUp(editor, core.MouseButtonMiddle)
	app.WaitUntil(uiWait, func() bool { return app.Find(workbench).Style.Transform.ScaleX == 1.1 })
	app.Key("ctrl+alt+0")
	app.WaitUntil(uiWait, func() bool { return app.Find(workbench).Frame.Size == initial })

	if nsgotest.Target() == "" {
		app.Wheel(editor, core.Point{Y: 40}, zoomModifier)
		app.WaitUntil(uiWait, func() bool { return app.Find(workbench).Style.Transform.ScaleX == 1.1 })
		app.Key("ctrl+alt+0")
		if after := app.Find(content).Bounds().Size.Height; before != after {
			t.Fatalf("wheel shortcut also changed the editor font height from %v to %v", before, after)
		}
	}
}

func settingsKeymapShortcuts(settings *nsgotest.Surface) string {
	var labels []string
	for _, view := range settings.Query("id:settings.keymap.shortcut") {
		labels = append(labels, view.Text)
	}
	return strings.Join(labels, ", ")
}

func TestSettingsKeymapAlternativeBindings(t *testing.T) {
	for _, mode := range []struct {
		name   string
		inline bool
		custom bool
	}{
		{name: "built-in window"},
		{name: "custom inline", inline: true, custom: true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			app := startWelcomeFixture(t, func(w *workbench) {
				w.storeSetting(w.settingsInSeparateWindow.Set(!mode.inline))
				if mode.custom {
					settings, _ := duplicateKeymapProfile(nil, true, "Work")
					w.storeSetting(w.keymap.Set(settings))
				}
			})
			const (
				action = `id:settings.keymap.actions >> role:treeitem "Zoom IDE In"`
				search = "id:settings.keymap.search"
				first  = "ctrl+shift+alt+q"
				second = "ctrl+shift+alt+w"
				view   = "id:workbench"
			)
			open := func() *nsgotest.Surface {
				t.Helper()
				app.Press("id:welcome.customize")
				app.Press("id:welcome.configureKeymap")
				selector := "id:settings.window"
				if mode.inline {
					selector = "index:0"
				}
				settings := app.Surface(selector)
				settings.Type(search, "Zoom IDE In")
				settings.Press(action)
				return settings
			}
			close := func(settings *nsgotest.Surface) {
				t.Helper()
				settings.Press("id:settings.cancel")
				if mode.inline {
					app.WaitForGone("id:settings.dialog", uiWait)
				} else {
					waitSettingsWindowClosed(app)
				}
			}
			add := func(settings *nsgotest.Surface, key string) {
				t.Helper()
				settings.Press("id:settings.keymap.add")
				settings.Focus("id:settings.keymap.stroke")
				settings.Key(key)
				settings.Press("id:settings.keymap.assign")
				settings.WaitForGone("id:settings.keymap.record", uiWait)
			}
			assertKeys := func(settings *nsgotest.Surface, want string) {
				t.Helper()
				settings.WaitUntil(uiWait, func() bool { return settingsKeymapShortcuts(settings) == want })
			}
			const defaultLabel = "⌃ ⌥ ="
			const firstLabel = "⌃ ⌥ ⇧ Q"
			const secondLabel = "⌃ ⌥ ⇧ W"
			settings := open()
			settings.Key("enter")
			settings.WaitFor("id:"+popupMenuID, uiWait)
			if !settings.Find(`role:menuitem "Reset Shortcuts"`).Props.Disabled {
				t.Fatal("Reset Shortcuts is enabled for an unchanged action")
			}
			settings.Press(`role:menuitem "Add Keyboard Shortcut"`)
			settings.Focus("id:settings.keymap.stroke")
			settings.Key(first)
			settings.Press("id:settings.keymap.assign")
			assertKeys(settings, defaultLabel+", "+firstLabel)
			add(settings, second)
			close(settings)

			settings = open()
			assertKeys(settings, defaultLabel)
			add(settings, first)
			add(settings, second)
			assertKeys(settings, defaultLabel+", "+firstLabel+", "+secondLabel)
			settings.Press("id:settings.keymap.add")
			settings.Focus("id:settings.keymap.stroke")
			settings.Key(first)
			settings.WaitUntil(uiWait, func() bool {
				return settings.Find("id:settings.keymap.status").Text == "The action already has this shortcut"
			})
			if !settings.Find("id:settings.keymap.assign").Props.Disabled {
				t.Fatal("a duplicate binding can be added")
			}
			for _, stroke := range []struct{ key, label string }{{"tab", "⇥"}, {"escape", "⎋"}, {"enter", "↵"}} {
				settings.Key(stroke.key)
				settings.WaitUntil(uiWait, func() bool {
					return settings.Find("id:settings.keymap.strokeValue").Text == stroke.label
				})
			}
			settings.Press("id:settings.keymap.recordCancel")
			settings.Press("id:settings.apply")
			close(settings)
			initial := app.Find(view).Frame.Size
			for _, key := range []string{first, second, "ctrl+alt+="} {
				app.Key(key)
				app.WaitUntil(uiWait, func() bool { return app.Find(view).Style.Transform.ScaleX == 1.1 })
				app.Key("ctrl+alt+0")
				app.WaitUntil(uiWait, func() bool { return app.Find(view).Frame.Size == initial })
			}

			settings = open()
			assertKeys(settings, defaultLabel+", "+firstLabel+", "+secondLabel)
			settings.RightClick("id:settings.keymap.shortcut >> nth=1")
			settings.Press("id:" + popupMenuID + " >> role:menuitem >> nth=3")
			assertKeys(settings, defaultLabel+", "+secondLabel)
			settings.Press("id:settings.apply")
			close(settings)
			app.Key(first)
			if got := app.Find(view).Frame.Size; got != initial {
				t.Fatal("the removed alternative binding remains active")
			}
			app.Key(second)
			app.WaitUntil(uiWait, func() bool { return app.Find(view).Style.Transform.ScaleX == 1.1 })
			app.Key("ctrl+alt+0")

			settings = open()
			assertKeys(settings, defaultLabel+", "+secondLabel)
			settings.DoublePress(action)
			settings.Press(`role:menuitem "Reset Shortcuts"`)
			assertKeys(settings, defaultLabel)
			settings.Press("id:settings.apply")
			close(settings)
			app.Key(second)
			if got := app.Find(view).Frame.Size; got != initial {
				t.Fatal("Reset Shortcuts left an alternative binding active")
			}

			settings = open()
			settings.DoublePress(action)
			settings.Press("id:" + popupMenuID + " >> role:menuitem >> nth=2")
			assertKeys(settings, "")
			settings.DoublePress(action)
			if !settings.Find(`role:menuitem "Remove"`).Props.Disabled {
				t.Fatal("Remove is enabled for an unbound action")
			}
			settings.Press(`role:menuitem "Reset Shortcuts"`)
			assertKeys(settings, defaultLabel)
			close(settings)
		})
	}
}

func TestSettingsKeymapConflictChoices(t *testing.T) {
	app := startWelcomeFixture(t, nil)
	app.Press("id:welcome.customize")
	app.Press("id:welcome.configureKeymap")
	settings := app.Surface("id:settings.window")
	const action = `id:settings.keymap.actions >> role:treeitem "Zoom IDE In"`
	settings.Type("id:settings.keymap.search", "Zoom IDE In")
	settings.Press(action)
	settings.Press("id:settings.keymap.add")
	settings.Focus("id:settings.keymap.stroke")
	settings.Key("ctrl+alt+0")
	settings.WaitFor("id:settings.keymap.conflict >> text:Reset IDE Zoom", uiWait)
	settings.Press("id:settings.keymap.assign")
	settings.WaitFor("id:settings.keymap.conflictDialog", uiWait)
	settings.Press("id:settings.keymap.conflictCancel")
	settings.WaitForGone("id:settings.keymap.conflictDialog", uiWait)
	settings.WaitUntil(uiWait, func() bool { return settings.Find("id:settings.keymap.stroke").Focused })
	if !settings.Exists("id:settings.keymap.record") {
		t.Fatal("canceling conflict confirmation dismissed the recorder")
	}
	settings.Press("id:settings.keymap.assign")
	settings.Press("id:settings.keymap.conflictLeave")
	settings.WaitForGone("id:settings.keymap.record", uiWait)
	if got := settingsKeymapShortcuts(settings); !strings.Contains(got, "⌃ ⌥ 0") {
		t.Fatalf("Leave did not add the conflicting binding: %q", got)
	}
	settings.Clear("id:settings.keymap.search")
	settings.Type("id:settings.keymap.search", "Reset IDE Zoom")
	if got := settingsKeymapShortcuts(settings); got != "⌃ ⌥ 0" {
		t.Fatalf("Leave changed the other action's binding: %q", got)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsPage(t, app, "Keymap")
	settings.Type("id:settings.keymap.search", "Reset IDE Zoom")
	settings.Press(`id:settings.keymap.actions >> role:treeitem "Reset IDE Zoom"`)
	settings.Press("id:settings.keymap.add")
	settings.Focus("id:settings.keymap.stroke")
	settings.Key("ctrl+shift+alt+q")
	settings.Press("id:settings.keymap.assign")
	settings.WaitForGone("id:settings.keymap.record", uiWait)
	settings.Clear("id:settings.keymap.search")
	settings.Type("id:settings.keymap.search", "Zoom IDE In")
	settings.Press(action)
	settings.Press("id:settings.keymap.add")
	settings.Focus("id:settings.keymap.stroke")
	settings.Key("ctrl+alt+0")
	settings.Press("id:settings.keymap.assign")
	settings.Press("id:settings.keymap.conflictRemove")
	settings.WaitForGone("id:settings.keymap.record", uiWait)
	settings.Clear("id:settings.keymap.search")
	settings.Type("id:settings.keymap.search", "Reset IDE Zoom")
	if got := settingsKeymapShortcuts(settings); got != "⌃ ⌥ ⇧ Q" {
		t.Fatalf("conflict transfer removed an unrelated alternative binding: %q", got)
	}
	settings.Press("id:settings.apply")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	initial := app.Find("id:workbench").Frame.Size
	app.Key("ctrl+alt+0")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:workbench").Style.Transform.ScaleX == 1.1 })
	app.Key("ctrl+shift+alt+q")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:workbench").Frame.Size == initial })
}
