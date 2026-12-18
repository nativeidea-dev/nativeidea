package workbench

import (
	"testing"

	"github.com/nsgo-dev/nsgo/core"
)

func TestSettingsEditorTabs(t *testing.T) {
	app, _, input := editorFixture(t)
	const page = "id:settings.editorTabs"
	const placement = page + ".placement"
	const closePosition = page + ".closePosition"
	const editor = "id:document-editor"
	const tabBar = "id:tab-bar"
	const tab = "role:tab note.txt"
	app.RightClick(tab)
	chooseWorkbenchMenu(app, "Configure Editor Tabs…")
	settings := app.Surface("id:settings.window")
	settings.WaitFor(page, uiWait)
	settings.Find("id:settings.sections >> role:treeitem Editor Tabs")
	settings.Find(placement + " >> text:Top")
	settings.Find(closePosition + " >> text:Right")
	if settings.Find(page+".limit >> role:spinbutton").Text != "30" || settings.Find(page+".modified").Props.Checked {
		t.Fatal("default tab limit or modified marker differs from the release")
	}
	if first, second := settings.Find(placement).Bounds(), settings.Find(closePosition).Bounds(); first.Origin.X != second.Origin.X || first.Size.Width != second.Size.Width {
		t.Fatalf("appearance pickers are not aligned: %v and %v", first, second)
	}
	openOption := func(id, label string) {
		t.Helper()
		settings.Press(id)
		settings.Press("role:option " + label)
	}
	stage := func() {
		t.Helper()
		openOption(placement, "Left")
		for _, radio := range []string{"oneRow", "multipleRows", "scrollTabs", "squeeze"} {
			if !settings.Find(page + "." + radio).Props.Disabled {
				t.Fatalf("%s was enabled for vertical tabs", radio)
			}
		}
		openOption(closePosition, "Left")
		settings.Press(page + ".extension")
		settings.Press(page + ".modified")
		settings.Press(page + ".preview")
	}
	stage()
	app.Find(tab)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.Find(tab)
	app.Key("mod+,")
	settings = app.Surface("id:settings.window")
	settings.Find(placement + " >> text:Top")
	stage()
	settings.Press("id:settings.apply")
	app.WaitFor("role:tab note", uiWait)
	if bar, content := app.Find(tabBar).Bounds(), app.Find(editor).Bounds(); bar.Origin.X+bar.Size.Width > content.Origin.X {
		t.Fatalf("left tab placement yielded bar %v and editor %v", bar, content)
	}
	if close, title := app.Find("id:document.close").Bounds(), app.Find("role:tab note >> id:document-name").Bounds(); close.Origin.X >= title.Origin.X {
		t.Fatalf("close button is not to the left of the document name: %v and %v", close, title)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.Press("role:tab note")
	app.Commit(input, "draft ")
	app.WaitFor("role:tab note >> text:*note", uiWait)
	app.Press("id:folder-entries >> text:other.go")
	if app.Exists("role:tab other") {
		t.Fatal("a single click opened an editor with preview tabs disabled")
	}
	app.DoublePress("id:folder-entries >> text:other.go")
	app.WaitFor("role:tab other", uiWait)
	app.Key("mod+,")
	settings = app.Surface("id:settings.window")
	settings.Find(placement + " >> text:Left")
	openOption(placement, "None")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.WaitForGone(tabBar, uiWait)
	app.Find(editor + " >> text:package other")
	app.Press("id:editor-text")
	app.Key("mod+w")
	app.WaitFor(editor+" >> text:draft 原文😀", uiWait)
}

func TestSettingsEditorTabRows(t *testing.T) {
	root := t.TempDir()
	names := []string{"400-outgoing-service-definitions.txt", "300-incoming-service-configurations.txt",
		"200-application-preferences-example.txt", "100-project-launch-configuration.txt"}
	for _, name := range names {
		writeSearchFixture(t, root, name, name+" contents\n")
	}
	app := startLocalProject(t, root)
	for _, name := range names {
		app.DoublePress("id:folder-entries >> text:" + name)
		app.WaitFor("role:tab "+name, uiWait)
	}
	const page = "id:settings.editorTabs"
	settings := openSettingsPage(t, app, "Editor Tabs")
	if !settings.Find(page+".oneRow").Props.Checked || !settings.Find(page+".scrollTabs").Props.Checked {
		t.Fatal("fresh settings did not select one scrolling row")
	}
	settings.Focus(page + ".scrollTabs")
	settings.Key("down")
	if !settings.Find(page+".squeeze").Props.Checked || !settings.Find(page+".oneRow").Props.Checked {
		t.Fatal("the overflow radio group changed the outer radio group")
	}
	settings.Focus(page + ".oneRow")
	settings.Key("down")
	if !settings.Find(page+".multipleRows").Props.Checked || !settings.Find(page+".squeeze").Props.Disabled {
		t.Fatal("selecting multiple rows did not disable single-row overflow")
	}
	settings.Press(page + ".sort")
	settings.Press("id:settings.apply")
	first, last := "role:tab "+names[len(names)-1], "role:tab "+names[0]
	firstRow, lastRow := app.Find(first).Bounds().Origin.Y, app.Find(last).Bounds().Origin.Y
	if firstRow >= lastRow {
		t.Fatalf("sorted tabs did not wrap: first row %v, last row %v", firstRow, lastRow)
	}
	settings.Focus(page + ".multipleRows")
	settings.Key("up")
	if s := settings.Find(page + ".squeeze"); !s.Props.Checked || s.Props.Disabled {
		t.Fatal("returning to one row did not restore the selected overflow")
	}
	settings.Press(page + ".pinnedRow")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	if y, otherY := app.Find(first).Bounds().Origin.Y, app.Find(last).Bounds().Origin.Y; y != otherY {
		t.Fatalf("squeezed tabs are on different rows: %v and %v", y, otherY)
	}
	app.RightClick(first)
	chooseWorkbenchMenu(app, "Pin Tab")
	pinned := `id:tabs.pinned >> role:tab "` + names[len(names)-1] + ` Pinned"`
	app.WaitFor(pinned, uiWait)
	if top, bottom := app.Find(pinned).Bounds().Origin.Y, app.Find("id:tabs.unpinned >> "+last).Bounds().Origin.Y; top >= bottom {
		t.Fatalf("pinned row is not above the unpinned row: %v and %v", top, bottom)
	}
	app.Key("mod+,")
	settings = app.Surface("id:settings.window")
	if !settings.Find(page+".squeeze").Props.Checked || !settings.Find(page+".pinnedRow").Props.Checked {
		t.Fatal("reopening Settings did not restore the applied tab options")
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.PressWith(last, core.Modifiers{Shift: true})
	app.WaitForGone(last, uiWait)
}
