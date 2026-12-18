package workbench

import (
	"strings"
	"testing"
)

func TestSettingsGoStickyLines(t *testing.T) {
	root := t.TempDir()
	source := "package main\n\nfunc work(flag bool) {\n\tif flag {\n" +
		strings.Repeat("\t\tprintln(\"fixture\")\n", 90) + "\t}\n}\n"
	writeSearchFixture(t, root, "main.go", source)
	app := startLocalProject(t, root)
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:document-editor", uiWait)
	app.Press("id:goto-line.status")
	const target = "id:goto-line.coordinates"
	app.Clear(target)
	app.Type(target, "65")
	app.Submit(target)
	const lines = "id:editor-sticky-lines"
	const line = "id:editor-sticky-line"
	app.WaitFor(lines, uiWait)
	app.Find(line + " >> text:func work")
	app.Find(line + " >> text:if flag")
	settings := openSettingsPage(t, app, "Sticky Lines")
	const goLanguage = "id:settings.sticky.go"
	settings.Press(goLanguage)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.Find(line + " >> text:if flag")
	settings = openSettingsPage(t, app, "Sticky Lines")
	replaceNumberSetting(settings, "id:settings.sticky.limit >> role:spinbutton", 1)
	settings.Press("id:settings.apply")
	app.WaitForGone(line+" >> text:func work", uiWait)
	app.Find(line + " >> text:if flag")
	settings.Press(goLanguage)
	settings.Press("id:settings.apply")
	app.WaitForGone(lines, uiWait)
	if !settings.Find("id:settings.sticky.markdown").Props.Checked {
		t.Fatal("the Go checkbox changed the Markdown preference")
	}
	settings.Press(goLanguage)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Press(line + " >> text:if flag")
	app.WaitUntil(uiWait, func() bool { return strings.HasPrefix(app.Find("id:caret-position").Text, "4:") })
}

func TestSettingsPythonStickyLines(t *testing.T) {
	root := t.TempDir()
	source := "def outer():\n    if ready:\n" + strings.Repeat("        work()\n", 80)
	writeSearchFixture(t, root, "fixture.py", source)
	app := startLocalProject(t, root)
	app.DoublePress("id:folder-entries >> text:fixture.py")
	app.WaitFor("id:document-editor", uiWait)
	app.Press("id:goto-line.status")
	app.Clear("id:goto-line.coordinates")
	app.Type("id:goto-line.coordinates", "65")
	app.Submit("id:goto-line.coordinates")
	const sticky = "id:editor-sticky-line >> text:def outer"
	app.WaitFor(sticky, uiWait)
	settings := openSettingsPage(t, app, "Sticky Lines")
	settings.Press("id:settings.sticky.python")
	settings.Press("id:settings.apply")
	app.WaitForGone(sticky, uiWait)
	if !settings.Find("id:settings.sticky.go").Props.Checked {
		t.Fatal("changing Python also changed Go's preference")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	settings = openSettingsPage(t, app, "Sticky Lines")
	if settings.Find("id:settings.sticky.python").Props.Checked {
		t.Fatal("the Python checkbox was selected on reopen")
	}
}
