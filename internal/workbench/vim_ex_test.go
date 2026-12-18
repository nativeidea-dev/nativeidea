package workbench

import (
	"testing"

	"github.com/nsgo-dev/nsgo/base/editor"

	"github.com/nativeidea-dev/nativeidea/internal/vim"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestVimExCommandSaveRegisterAndReplay(t *testing.T) {
	app, w, _ := vimRegisterEditorFixture(t, "alpha")
	app.Key("i")
	app.Key("!")
	app.Key("escape")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "!alpha" })
	app.Key(":")
	app.WaitFor("id:vim.ex.input", uiWait)
	app.Type("id:vim.ex.input", "w")
	app.Key("enter")
	app.WaitUntil(uiWait, func() bool {
		b := w.active.Get()
		return !b.dirty.Get() || b.message.Get() != ""
	})
	app.Post(func() {
		b := w.active.Get()
		if b.dirty.Get() || b.saving.Get() || b.disk.Text != b.text {
			t.Errorf("Ex :w state: text=%q disk=%q dirty=%t saving=%t message=%q", b.text, b.disk.Text, b.dirty.Get(), b.saving.Get(), b.message.Get())
		}
		if got := w.vimRegisters.Get(":"); got != (vim.Register{Text: "w"}) {
			t.Errorf("last Ex command register = %+v", got)
		}
		position := editor.Position(workspace.IndexText(b.text).Position(len(b.text)))
		b.ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Key("i")
	app.Key("ctrl+r")
	app.Key("shift+;")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "!alpha\nw" })
	app.Key("escape")
	app.Key("@")
	app.Key(":")
	app.WaitUntil(uiWait, func() bool {
		b := w.active.Get()
		return !b.dirty.Get() && !b.saving.Get() && b.disk.Text == b.text
	})
	app.Post(func() {
		b := w.active.Get()
		position := editor.Position(workspace.IndexText(b.text).Position(len(b.text)))
		b.ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Key("i")
	app.Key("x")
	app.Key("escape")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "!alpha\nw\nx" })
	app.Key("@")
	app.Key("@")
	app.WaitUntil(uiWait, func() bool {
		b := w.active.Get()
		return !b.dirty.Get() && !b.saving.Get() && b.disk.Text == b.text
	})
}

func TestVimExCommandWriteAndQuit(t *testing.T) {
	app, w, _ := vimRegisterEditorFixture(t, "alpha")
	app.Key("i")
	app.Key("!")
	app.Key("escape")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "!alpha" })
	app.Key(":")
	app.WaitFor("id:vim.ex.input", uiWait)
	app.Type("id:vim.ex.input", "wq")
	app.Key("enter")
	app.WaitForGone("role:tab registers.txt", uiWait)
	app.Post(func() {
		if len(w.tabs.Get()) != 0 {
			t.Errorf(":wq left %d editor tabs open", len(w.tabs.Get()))
		}
	})
	app.Settle()
}

func TestVimExCommandUnknownAndCancel(t *testing.T) {
	app, w, _ := vimRegisterEditorFixture(t, "alpha")
	app.Key(":")
	app.WaitFor("id:vim.ex.input", uiWait)
	app.Type("id:vim.ex.input", "nonsense")
	app.Key("enter")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:vim.ex.error").Text != "" })
	app.Post(func() {
		if got := w.vimRegisters.Get(":"); got.Text != "nonsense" {
			t.Errorf("unknown command was not kept in the Ex register: %+v", got)
		}
		if !w.active.Get().vimExActive.Get() {
			t.Error("unknown Ex command closed the command prompt")
		}
	})
	app.Settle()
	app.Key("escape")
	app.WaitForGone("id:vim.ex", uiWait)
	app.Post(func() {
		if w.active.Get().vimExActive.Get() {
			t.Error("Escape did not cancel the Ex prompt")
		}
	})
	app.Settle()
}

func TestVimExActionMappingAndQuitGuard(t *testing.T) {
	app, w, input := vimRegisterEditorFixture(t, "alpha")
	app.Key(":")
	app.WaitFor("id:vim.ex.input", uiWait)
	app.Type("id:vim.ex.input", "action GotoLine")
	app.Key("enter")
	app.WaitFor("id:goto-line.coordinates", uiWait)
	app.Post(func() {
		if got := w.vimRegisters.Get(":"); got.Text != "action GotoLine" {
			t.Errorf("IDE action Ex command register = %+v", got)
		}
	})
	app.Settle()
	app.Key("escape")
	app.WaitForGone("id:goto-line.coordinates", uiWait)
	app.Focus(input)
	app.Key("i")
	app.Key("!")
	app.Key("escape")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().dirty.Get() })
	app.Key(":")
	app.WaitFor("id:vim.ex.input", uiWait)
	app.Type("id:vim.ex.input", "q")
	app.Key("enter")
	waitAlert(t, app, "Keep Editing")
	app.Find("role:tab registers.txt")
	app.Post(func() {
		if !w.active.Get().dirty.Get() {
			t.Error(":q discarded the unsaved editor text")
		}
	})
	app.Settle()
}

func TestVimExQuitAll(t *testing.T) {
	app, w, _ := vimRegisterEditorFixture(t, "alpha")
	app.Key(":")
	app.WaitFor("id:vim.ex.input", uiWait)
	app.Type("id:vim.ex.input", "qa")
	app.Key("enter")
	app.WaitUntil(uiWait, func() bool { return len(w.tabs.Get()) == 0 })
	app.Find("id:empty-editor")
}
