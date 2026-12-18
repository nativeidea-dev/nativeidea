package workbench

import (
	"os/exec"
	"testing"
	"time"
)

func TestSettingsCodeCompletion(t *testing.T) {
	app, _, input := goWorkbenchFixture(t)
	settings := openSettingsPage(t, app, "Code Completion")
	settings.Press("id:settings.completion.automatic")
	settings.Press("id:settings.completion.single")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Focus(input)
	app.Key("mod+f")
	const find = "id:editor-find.find"
	app.WaitFor(find, uiWait)
	app.Type(find, "Old")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:editor-find.count").Text == "1/1" })
	app.Key("Escape")
	app.WaitForGone(find, uiWait)
	app.Commit(input, "Ne")
	app.WaitFor("id:editor-text >> text:lib.Ne()", uiWait)
	if app.Exists("id:editor.completion") {
		t.Fatal("the typing popup stayed enabled")
	}
	app.Key("ctrl+space")
	app.WaitFor("id:editor.completion >> role:menuitem >> text:New", goLanguageWait)
	app.Key("Enter")
	app.WaitFor("id:editor-text >> text:lib.New()", uiWait)
	if app.Exists("id:editor.completion") {
		t.Fatal("the popup stayed open after accepting the suggestion")
	}
	settings = openSettingsPage(t, app, "Code Completion")
	if settings.Find("id:settings.completion.automatic").Props.Checked || settings.Find("id:settings.completion.single").Props.Checked {
		t.Fatal("the completion options did not survive reopening")
	}
}

func TestSettingsGoParameterInfo(t *testing.T) {
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("parameter info needs gopls")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.com/signature\n\ngo 1.27\n")
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc withArgs(value int, name string) {}\n\nfunc main() { withArgs(42, \"label\") }\n")
	app := startLocalProject(t, root)
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:document-editor", uiWait)
	settings := openSettingsPage(t, app, "Code Completion")
	replaceNumberSetting(settings, "id:settings.completion.parameters.delay >> role:spinbutton", 0)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Press("id:goto-line.status")
	app.Clear("id:goto-line.coordinates")
	app.Type("id:goto-line.coordinates", "5:26")
	app.Submit("id:goto-line.coordinates")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:caret-position").Text == "5:26" })
	app.Advance(time.Second)
	const popup = "id:editor.parameterInfo"
	app.WaitFor(popup, goLanguageWait)
	app.Find(popup + " >> text:withArgs")
	settings = openSettingsPage(t, app, "Code Completion")
	settings.Press("id:settings.completion.parameters")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Key("Right")
	app.Key("Left")
	app.WaitForGone(popup, uiWait)
}
