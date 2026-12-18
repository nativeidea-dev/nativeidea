package workbench

import "testing"

func TestSettingsBreadcrumbs(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc Greeting() string {\n\treturn \"hello\"\n}\n")
	writeSearchFixture(t, root, "notes.md", "# Overview\n\n## Details\n\nText\n")
	app := startLocalProject(t, root)
	const editor = "id:document-editor"
	const crumbs = "id:editor-breadcrumbs"
	const position = "id:caret-position"
	const goSymbol = crumbs + " >> role:button Greeting"
	const page = "id:settings.breadcrumbs"
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor(editor, uiWait)
	app.Press(editor + ` >> text:"return"`)
	app.WaitFor(goSymbol, uiWait)
	app.Press(goSymbol)
	app.WaitUntil(uiWait, func() bool { return app.Find(position).Text == "3:6" })
	assertPlacement := func(top bool) {
		t.Helper()
		bar, text := app.Find(crumbs).Bounds(), app.Find(editor).Bounds()
		if (bar.Origin.Y < text.Origin.Y) != top {
			t.Fatalf("top=%v: breadcrumb frame %v, editor frame %v", top, bar, text)
		}
	}
	assertPlacement(false)
	settings := openSettingsPage(t, app, "Breadcrumbs")
	settings.Press(page + ".top")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	assertPlacement(false)
	settings = openSettingsPage(t, app, "Breadcrumbs")
	if !settings.Find(page + ".bottom").Props.Checked {
		t.Fatal("cancelling Settings changed the breadcrumb position")
	}
	settings.Press(page + ".top")
	settings.Press("id:settings.apply")
	assertPlacement(true)
	settings.Press(page + ".show")
	for _, id := range []string{".top", ".bottom", ".language.go", ".language.markdown"} {
		if !settings.Find(page + id).Props.Disabled {
			t.Fatalf("%s stayed enabled while breadcrumbs were off", id)
		}
	}
	settings.Press("id:settings.apply")
	app.WaitForGone(crumbs, uiWait)
	app.Find("id:breadcrumbs")
	settings.Press(page + ".show")
	settings.Press(page + ".language.go")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.WaitForGone(crumbs, uiWait)

	app.DoublePress("id:folder-entries >> text:notes.md")
	app.WaitFor(editor+" >> text:## Details", uiWait)
	app.Press(editor + " >> text:## Details")
	app.WaitFor(crumbs+" >> role:button Details", uiWait)
	app.Find(crumbs + " >> role:button Overview")
	assertPlacement(true)
	settings = openSettingsPage(t, app, "Breadcrumbs")
	if settings.Find(page+".language.go").Props.Checked || !settings.Find(page+".language.markdown").Props.Checked ||
		!settings.Find(page+".top").Props.Checked {
		t.Fatal("reopening Settings lost the language or position preferences")
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Press(crumbs + " >> role:button Overview")
	app.WaitUntil(uiWait, func() bool { return app.Find(position).Text == "1:3" })
	app.Press("id:" + markdownPreviewID)
	app.WaitForGone(crumbs, uiWait)
}
