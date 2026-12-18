//go:build darwin

package workbench

import (
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/vim"
)

func TestRound3NativeMacOSFocusAndShortcuts(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("run with go tool nsgo test -target macos")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.com/nativefocus\n\ngo 1.24\n")
	writeSearchFixture(t, root, "main.go", "package main\n\n// 中文😀\nfunc main() {}\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Size(1160, 740), nsgotest.PendingAlerts())

	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:document-editor", uiWait)

	focusEditor := func() {
		app.Post(func() { w.focusActiveEditor() })
		app.WaitUntil(uiWait, func() bool {
			b := w.active.Get()
			return b != nil && b.editorFocus.Get()
		})
	}
	assertEditorFocused := func(name string) {
		t.Helper()
		app.WaitUntil(uiWait, func() bool {
			b := w.active.Get()
			return b != nil && b.editorFocus.Get() && w.openDialog.Get() == ""
		})
	}

	// ⌘F -> Esc -> editor focus restored
	focusEditor()
	app.Key("meta+f")
	app.WaitFor("id:editor-find.find", uiWait)
	app.Key("Escape")
	app.WaitForGone("id:editor-find.find", uiWait)
	assertEditorFocused("Find bar")

	// ⌘; -> Esc -> editor focus restored
	focusEditor()
	app.Key("meta+;")
	app.WaitFor("id:project-structure.dialog", uiWait)
	app.Key("Escape")
	app.WaitForGone("id:project-structure.dialog", uiWait)
	assertEditorFocused("Project Structure")

	// ⇧⌘F -> Esc -> editor focus restored
	focusEditor()
	app.Key("meta+shift+f")
	app.WaitFor("id:project-find", uiWait)
	app.Key("Escape")
	app.WaitForGone("id:project-find", uiWait)
	assertEditorFocused("Find in Files")

	// ⌘E -> Esc -> editor focus restored
	focusEditor()
	app.Key("meta+e")
	app.WaitFor("id:find-action", uiWait)
	app.Key("Escape")
	app.WaitForGone("id:find-action", uiWait)
	assertEditorFocused("Recent Files")

	// Gear menu -> Esc -> editor focus restored
	focusEditor()
	app.Press("id:appearance.menu")
	app.WaitFor("role:menu", uiWait)
	app.Key("Escape")
	app.WaitForGone("role:menu", uiWait)
	assertEditorFocused("Gear menu")

	// Vim insert mode typing "egg get" works cleanly in native macOS window!
	app.Post(func() {
		s := vim.DefaultSettings()
		s.Enabled = true
		_ = w.vimSettings.Set(s)
		b := w.active.Get()
		b.ref.SetSelections([]editor.Selection{{Anchor: editor.Position{}, Head: editor.Position{}}})
		b.ref.Focus()
	})
	app.WaitUntil(uiWait, func() bool {
		b := w.active.Get()
		return b != nil && b.editorFocus.Get() && b.vimMode.Get() == "normal"
	})
	app.Key("i")
	for _, k := range []string{"e", "g", "g", "space", "g", "e", "t", "space"} {
		app.Key(k)
	}
	app.Key("Escape")
	app.WaitUntil(uiWait, func() bool {
		return strings.HasPrefix(w.active.Get().text, "egg get package main")
	})
}
