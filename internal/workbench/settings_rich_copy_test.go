package workbench

import (
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestSettingsRichTextCopy(t *testing.T) {
	const source = "package main\n\nconst sample = \"<tag>😀\"\n"
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", source)
	var scope *core.Scope
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		scope = cx
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}))
	readClipboard := preserveTestClipboard(t, app, scope)
	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:document-editor >> text:package main", uiWait)
	app.Focus("label:Code editor")
	app.Key("mod+a")
	assertCopy := func(rich bool, copySelection func()) {
		t.Helper()
		app.Post(func() { scope.SetClipboard("NativeIDEA copy fixture") })
		app.Settle()
		copySelection()
		app.WaitUntil(uiWait, func() bool {
			var plain, formatted string
			for _, item := range readClipboard() {
				for _, representation := range item.Representations {
					switch representation.Type {
					case "public.utf8-plain-text":
						plain = string(representation.Data)
					case "public.html":
						formatted = string(representation.Data)
					}
				}
			}
			if rich {
				return strings.TrimSuffix(plain, "\n") == strings.TrimSuffix(source, "\n") &&
					strings.Contains(formatted, "&lt;tag&gt;😀") && strings.Contains(formatted, "<span style=") &&
					strings.Contains(formatted, codeFont)
			}
			return strings.TrimSuffix(plain, "\n") == strings.TrimSuffix(source, "\n") && formatted == ""
		})
	}
	key := func() { app.Key("mod+c") }
	assertCopy(true, key)
	assertCopy(true, func() { app.ChooseMenu("Edit", "Copy") })
	assertCopy(false, func() { chooseActionByID(t, app, editorCopyPlainID) })

	const check = "id:settings.richCopy.default"
	settings := openSettingsPage(t, app, "Rich-Text Copy")
	settings.Press(check)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.Focus("label:Code editor")
	assertCopy(true, key)
	settings = openSettingsPage(t, app, "Rich-Text Copy")
	if !settings.Find(check).Props.Checked {
		t.Fatal("Cancel changed the copy preference")
	}
	settings.Press(check)
	settings.Press("id:settings.apply")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Focus("label:Code editor")
	assertCopy(false, key)
	assertCopy(true, func() { chooseActionByID(t, app, editorCopyRichID) })
	settings = openSettingsPage(t, app, "Rich-Text Copy")
	if settings.Find(check).Props.Checked {
		t.Fatal("reopening Settings lost the copy preference")
	}
}

func preserveTestClipboard(t *testing.T, app *nsgotest.App, scope *core.Scope) func() []core.ClipboardItem {
	t.Helper()
	type clipboardState struct {
		items []core.ClipboardItem
		err   error
	}
	read := func() []core.ClipboardItem {
		t.Helper()
		result := make(chan clipboardState, 1)
		app.Post(func() {
			scope.ReadClipboardItems(func(items []core.ClipboardItem, err error) { result <- clipboardState{items, err} })
		})
		app.WaitUntil(uiWait, func() bool { return len(result) > 0 })
		state := <-result
		if state.err != nil {
			t.Fatal(state.err)
		}
		return state.items
	}
	saved := read()
	t.Cleanup(func() {
		restored := make(chan error, 1)
		app.Post(func() { scope.WriteClipboardItems(saved, func(err error) { restored <- err }) })
		app.WaitUntil(uiWait, func() bool { return len(restored) != 0 })
		if err := <-restored; err != nil {
			t.Error(err)
		}
	})
	return read
}

func writeTestClipboard(t *testing.T, app *nsgotest.App, scope *core.Scope, kind string, data []byte) {
	t.Helper()
	result := make(chan error, 1)
	app.Post(func() {
		scope.WriteClipboardItems([]core.ClipboardItem{{Representations: []core.ClipboardRepresentation{{Type: kind, Data: data}}}},
			func(err error) { result <- err })
	})
	app.WaitUntil(uiWait, func() bool { return len(result) > 0 })
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}
