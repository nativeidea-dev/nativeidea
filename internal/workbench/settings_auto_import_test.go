package workbench

import (
	"os/exec"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestSettingsGoImportsOnPaste(t *testing.T) {
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("the paste workflow needs gopls")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.com/imports\n\ngo 1.27\n")
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {\n\t\n}\n")
	var scope *core.Scope
	app := startLocalProject(t, root, func(cx *core.Scope) { scope = cx })
	var readClipboard func() []core.ClipboardItem
	if nsgotest.Target() == "macos" {
		readClipboard = preserveTestClipboard(t, app, scope)
	}
	app.DoublePress("id:folder-entries >> text:main.go")
	const input = "label:Code editor"
	app.WaitFor(input, uiWait)
	goToPaste := func() {
		app.Press("id:goto-line.status")
		app.Clear("id:goto-line.coordinates")
		app.Type("id:goto-line.coordinates", "4:2")
		app.Submit("id:goto-line.coordinates")
		app.WaitUntil(uiWait, func() bool { return app.Find(input).Focused })
	}
	const view = "id:editor.pasteImports"
	const imported = "id:editor-text >> text:import"
	paste := func() {
		goToPaste()
		const code = "fmt.Println(42)"
		if nsgotest.Target() == "macos" {
			writeTestClipboard(t, app, scope, "public.utf8-plain-text", []byte(code))
			app.WaitUntil(uiWait, func() bool {
				for _, item := range readClipboard() {
					for _, representation := range item.Representations {
						if representation.Type == "public.utf8-plain-text" && string(representation.Data) == code {
							return true
						}
					}
				}
				return false
			})
			app.Key("mod+v")
		} else {
			app.Paste(input, core.PasteEvent{Text: code})
		}
		app.WaitFor("id:editor-text >> text:fmt.Println", uiWait)
	}
	paste()
	app.WaitUntil(30*time.Second, func() bool { app.Advance(1500 * time.Millisecond); return app.Exists(view) })
	app.Find("id:editor.pasteImports.item")
	app.Press("id:editor.pasteImports.cancel")
	app.WaitForGone(view, uiWait)
	if app.Exists(imported) {
		t.Fatal("cancelling the import dialog changed the file")
	}
	app.Key("mod+z")
	app.WaitForGone("id:editor-text >> text:fmt.Println", uiWait)
	settings := openSettingsPage(t, app, "Auto Import")
	settings.Press("id:settings.autoImport.paste")
	settings.Press("role:option Always")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	paste()
	app.WaitUntil(30*time.Second, func() bool { app.Advance(1500 * time.Millisecond); return app.Exists(imported) })
	if app.Exists(view) {
		t.Fatal("Always presented the import confirmation")
	}
}

func TestSettingsGoImportsWhileEditing(t *testing.T) {
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("automatic import fixes need gopls")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.com/editingimports\n\ngo 1.27\n")
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {\n\tfmt.Println(42)\n}\n")
	app := startLocalProject(t, root)
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:editor-text >> text:fmt.Println", uiWait)
	settings := openSettingsPage(t, app, "Auto Import")
	settings.Press("id:settings.autoImport.unambiguous")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Press("id:goto-line.status")
	app.Clear("id:goto-line.coordinates")
	app.Type("id:goto-line.coordinates", "5:1")
	app.Submit("id:goto-line.coordinates")
	app.WaitUntil(goLanguageWait, func() bool {
		app.Advance(1500 * time.Millisecond)
		return app.Exists("id:editor-text >> text:import")
	})
}
