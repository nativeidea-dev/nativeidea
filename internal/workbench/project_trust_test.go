package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestProjectTrustRestrictedAndReopen(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	parent := t.TempDir()
	first, second := filepath.Join(parent, "first"), filepath.Join(parent, "second")
	for _, root := range []string{first, second} {
		if err := os.Mkdir(root, 0700); err != nil {
			t.Fatal(err)
		}
		writeSearchFixture(t, root, "note.txt", "inspect me\n")
	}
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(960, 640))

	const banner = "id:project-trust.banner"
	const prompt = "id:project-trust.dialog"
	const terminal = "id:terminal-session-screen"
	open := func(path string) { app.Post(func() { w.openProject(path) }) }
	open(first)
	app.WaitFor(prompt, uiWait)
	app.Press("id:project-trust.cancel")
	app.WaitForGone(prompt, uiWait)
	app.Find("id:welcome")
	app.WaitForGone("id:project-pane", uiWait)
	open(first)
	app.WaitFor(prompt, uiWait)
	app.Press("id:project-trust.preview")
	app.WaitFor(banner, uiWait)
	app.DoublePress("id:folder-entries >> text:note.txt")
	app.WaitFor("id:document-editor >> text:inspect me", uiWait)
	app.Commit("id:document-editor", "manual ")
	app.WaitFor("id:document-editor >> text:manual inspect me", uiWait)
	app.Key("mod+s")
	app.WaitForGone("id:document-dirty", uiWait)
	diskEquals(t, filepath.Join(first, "note.txt"), "manual inspect me\n")
	app.Key("alt+f12")
	app.WaitForGone(terminal, uiWait)
	app.Key("mod+shift+a")
	app.WaitFor(actionQuery, uiWait)
	if !app.Find("id:find-action.includeDisabled").Props.Checked {
		app.Press("id:find-action.includeDisabled")
	}
	app.Type(actionQuery, "toolwindow.terminal")
	option := "role:option Terminal"
	app.WaitFor(option+" >> text:Restricted Mode", uiWait)
	if !app.Find(option).Props.Disabled {
		t.Fatal("Terminal action was available in Restricted Mode")
	}
	app.Key("Escape")
	app.ChooseMenu("File", "Close Project")
	app.WaitFor("id:recent.search", uiWait)
	app.Submit("id:recent.search")
	app.WaitFor(banner, uiWait)
	app.WaitForGone(prompt, uiWait)

	app.Press("id:project.trust")
	app.WaitFor(prompt, uiWait)
	app.Press("id:project-trust.location")
	app.Find("role:button Trust Folder")
	app.Press("id:project-trust.accept")
	app.WaitForGone(banner, uiWait)
	app.Key("alt+f12")
	app.WaitFor(terminal, uiWait)
	app.Key("mod+shift+a")
	app.WaitFor(actionQuery, uiWait)
	app.Type(actionQuery, "project.revokeTrust")
	app.Key("Enter")
	app.WaitFor(banner, uiWait)
	app.WaitForGone(terminal, uiWait)

	open(second)
	app.WaitFor("id:project.open.current", uiWait)
	app.Press("id:project.open.current")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:project-name").Text == "second" })
	app.WaitForGone(banner, uiWait)
	app.WaitForGone(prompt, uiWait)
	open(first)
	app.WaitFor("id:project.open.current", uiWait)
	app.Press("id:project.open.current")
	app.WaitFor(banner, uiWait)
	app.WaitForGone(prompt, uiWait)
}
