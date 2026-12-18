package workbench

import (
	"os/exec"
	"testing"
	"time"
)

func TestSettingsGutterIcons(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module gutterfixture\n\ngo 1.27\n")
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {}\n")
	writeSearchFixture(t, root, "theme.css", ".title {\n  color: #158abc;\n}\n")
	app := startLocalProject(t, root)
	const run = "role:button \"Run main\""
	const bookmark = "role:button Bookmarks"
	const swatch = "role:button \"Color preview #158abc\""
	const prefix = "id:settings.gutterIcons."
	options := []string{"run", "bookmarks", "inheritors", "supers", "colors"}
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:editor-text >> text:func main", uiWait)
	app.Advance(300 * time.Millisecond)
	app.WaitFor(run, uiWait)
	app.Key("mod+shift+a")
	app.WaitFor(actionQuery, uiWait)
	app.Type(actionQuery, "Toggle Bookmark")
	app.Press("role:option \"Toggle Bookmark\"")
	app.WaitFor(bookmark, uiWait)

	chooseActionByID(t, app, "appearance.dark")
	settings := openSettingsPage(t, app, "Gutter Icons")
	settings.Screenshot("settings-gutter-icons")
	checkMaster := func(on bool) {
		t.Helper()
		if settings.Find(prefix+"show").Props.Checked != on {
			t.Fatalf("master checkbox checked, want %v", on)
		}
		for _, id := range options {
			if settings.Find(prefix+id).Props.Disabled == on {
				t.Fatalf("%s enabled, want %v", id, on)
			}
		}
	}
	checkMaster(true)
	for _, id := range options {
		if !settings.Find(prefix + id).Props.Checked {
			t.Fatalf("%s is off by default", id)
		}
	}
	settings.Press(prefix + "run")
	settings.Press(prefix + "show")
	checkMaster(false)
	if settings.Find(prefix+"run").Props.Checked || !settings.Find(prefix+"bookmarks").Props.Checked {
		t.Fatal("the master switch changed the selected groups")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.WaitFor(run, uiWait)
	app.WaitFor(bookmark, uiWait)

	settings = openSettingsPage(t, app, "Gutter Icons")
	if !settings.Find(prefix + "run").Props.Checked {
		t.Fatal("Cancel saved the run icon preference")
	}
	settings.Press(prefix + "show")
	settings.Press("id:settings.reset")
	checkMaster(true)
	settings.Press(prefix + "bookmarks")
	settings.Press("id:settings.apply")
	settings.WaitUntil(uiWait, func() bool { return settings.Find("id:settings.apply").Props.Disabled })
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.WaitForGone(bookmark, uiWait)
	app.Advance(300 * time.Millisecond)
	app.WaitFor(run, uiWait)

	app.DoublePress("id:folder-entries >> text:theme.css")
	app.WaitFor("id:editor-text >> text:#158abc", uiWait)
	app.Advance(300 * time.Millisecond)
	app.WaitFor(swatch, uiWait)
	settings = openSettingsPage(t, app, "Gutter Icons")
	checkMaster(true)
	if settings.Find(prefix + "bookmarks").Props.Checked {
		t.Fatal("the bookmark setting was lost on reopening")
	}
	settings.Press(prefix + "colors")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.WaitForGone(swatch, uiWait)

	settings = openSettingsPage(t, app, "Gutter Icons")
	settings.Press(prefix + "show")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Press("role:tab main.go")
	app.WaitFor("id:editor-text >> text:func main", uiWait)
	app.WaitForGone(run, uiWait)
}

func TestSettingsGutterIconsGoImplementations(t *testing.T) {
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("gopls is required")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module gutterfixture\n\ngo 1.27\n")
	writeSearchFixture(t, root, "service.go", "package service\n\ntype Service interface {\n\tProcess()\n}\n\ntype worker struct{}\n\nfunc (worker) Process() {}\n")
	app := startLocalProject(t, root)
	app.DoublePress("id:folder-entries >> text:service.go")
	app.WaitFor("id:editor-text >> text:package service", uiWait)
	app.Advance(300 * time.Millisecond)
	const down = "role:button \"Implemented and overridden declarations\""
	const up = "role:button \"Implementing and overriding methods\""
	app.WaitFor(down+" >> nth=0", 20*time.Second)
	app.WaitFor(up, 20*time.Second)
	settings := openSettingsPage(t, app, "Gutter Icons")
	settings.Press("id:settings.gutterIcons.inheritors")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.WaitForGone(down, uiWait)
	app.Advance(300 * time.Millisecond)
	app.WaitFor(up, 20*time.Second)
	settings = openSettingsPage(t, app, "Gutter Icons")
	settings.Press("id:settings.gutterIcons.supers")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.WaitForGone(up, uiWait)
}
