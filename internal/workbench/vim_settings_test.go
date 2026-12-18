package workbench

import (
	"testing"

	"github.com/nsgo-dev/nsgo/base/editor"

	"github.com/nativeidea-dev/nativeidea/internal/vim"
)

func TestVimSettingsApplyCancelAndEditorModes(t *testing.T) {
	app, w, input := liveTemplateEditorFixture(t, "abc\ndef")
	settings := openSettingsPage(t, app, "Vim")
	const (
		enabled = "id:settings.vim.enabled"
		ctrlA   = "id:settings.vim.handler.ctrl.a"
	)
	settings.WaitFor("id:settings.vim.configuration", uiWait)
	settings.WaitFor("id:settings.vim.configuration.support", uiWait)
	settings.WaitFor("id:settings.vim.configuration.clipboard", uiWait)
	settings.WaitFor("id:settings.vim.conflicts", uiWait)
	settings.WaitFor("id:settings.vim.conflicts.behavior", uiWait)
	if settings.Exists("id:settings.vim.handler.ctrl.x") || settings.Exists("id:settings.vim.handler.ctrl.y") {
		t.Fatal("Ctrl+X and Ctrl+Y are not shown in the reference shortcut-conflict table")
	}
	if settings.Find(enabled).Props.Checked {
		t.Fatal("Vim emulation was enabled by default")
	}

	settings.Press(enabled)
	settings.Press(ctrlA)
	settings.WaitFor(ctrlA+`.options >> role:option "IDE"`, uiWait)
	settings.Press(ctrlA + `.options >> role:option "IDE"`)
	settings.Press("id:settings.apply")
	app.Post(func() {
		if !w.vimSettings.Get().Enabled || vim.HandlerFor(w.vimSettings.Get(), "Ctrl+A") != vim.HandlerIDE {
			t.Errorf("applied Vim settings = %#v", w.vimSettings.Get())
		}
	})
	app.Settle()

	settings.Press(enabled)
	settings.Press("id:settings.vim.reset")
	if got := settings.Find(ctrlA).Props.Value.Text; got != "Vim" {
		t.Fatalf("Reset restored Ctrl+A handler to %q, want Vim", got)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	settings = openSettingsPage(t, app, "Vim")
	settings.WaitFor(enabled, uiWait)
	if !settings.Find(enabled).Props.Checked {
		t.Fatal("Cancel discarded the applied Vim emulation setting")
	}
	if got := settings.Find(ctrlA).Props.Value.Text; got != "IDE" {
		t.Fatalf("applied Ctrl+A handler = %q, want IDE", got)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.WaitFor("id:vim.status >> text:NORMAL", uiWait)
	app.Press("id:vim.status")
	const vimMenu = "id:" + popupMenuID
	app.WaitFor(vimMenu+` >> role:menuitem "Reload"`, uiWait)
	app.Press(vimMenu + ` >> role:menuitem "Reload"`)
	app.WaitForGone(vimMenu, uiWait)

	app.Post(func() {
		position := editor.Position{Line: 0, Column: 0}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Focus(input)
	app.Key("h")
	app.Post(func() {
		selection := w.active.Get().ref.Selections()
		if len(selection) != 1 || selection[0].Head != (editor.Position{Line: 0, Column: 0}) {
			t.Errorf("h moved before the start of the line: %+v", selection)
		}
	})
	app.Settle()
	app.Key("l")
	app.Key("x")
	app.Key("v")
	app.Key("l")
	app.Key("d")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "a\ndef" })

	app.Post(func() {
		position := editor.Position{Line: 0, Column: 0}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Key("A")
	app.Commit(input, "z")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "az\ndef" })
	app.Post(func() {
		if mode := w.active.Get().vimMode.Get(); mode != "insert" {
			t.Errorf("Vim mode after A and text input = %q, want insert", mode)
		}
	})
	app.Settle()
	app.Key("h")
	app.Key("j")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "azhj\ndef" })
	app.Key("escape")
	app.Post(func() {
		if mode := w.active.Get().vimMode.Get(); mode != "normal" {
			t.Errorf("Vim mode after Escape = %q, want normal", mode)
		}
	})
	app.Settle()
	app.Post(func() {
		position := editor.Position{Line: 1, Column: 0}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Key("shift+v")
	app.Key("y")
	app.Post(func() {
		if value := w.vimRegisters.Get(""); value.Text != "def\n" || !value.Linewise {
			t.Errorf("linewise yank = %+v", value)
		}
	})
	app.Settle()
	app.Key("p")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text != "azhj\ndef" })
	var pasted string
	var caret editor.Position
	app.Post(func() {
		pasted = w.active.Get().text
		selection := w.active.Get().ref.Selections()
		if len(selection) > 0 {
			caret = selection[len(selection)-1].Head
		}
		if value := w.vimRegisters.Get(""); value.Text != "def\n" {
			t.Errorf("linewise paste changed the yank register to %+v", value)
		}
	})
	app.Settle()
	if pasted != "azhj\ndef\ndef\n" {
		t.Fatalf("linewise paste = %q, want %q", pasted, "azhj\ndef\ndef\n")
	}
	if caret != (editor.Position{Line: 2, Column: 2}) {
		t.Fatalf("linewise paste caret = %+v, want line 3 column 3", caret)
	}
	app.Key("shift+p")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "azhj\ndef\ndef\ndef\n" })
	app.Post(func() {
		if selection := w.active.Get().ref.Selections(); len(selection) != 1 || selection[0].Head != (editor.Position{Line: 2, Column: 2}) {
			t.Errorf("linewise paste above caret = %+v, want line 3 column 3", selection)
		}
	})
	app.Settle()
}

func TestVimVisualBlockYankPasteAndDelete(t *testing.T) {
	app, w, input := liveTemplateEditorFixture(t, "abcd\nefgh\nijkl")
	app.Post(func() {
		settings := vim.DefaultSettings()
		settings.Enabled = true
		if err := w.vimSettings.Set(settings); err != nil {
			t.Error(err)
		}
		position := editor.Position{Line: 0, Column: 1}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Focus(input)
	app.Key("ctrl+v")
	app.Key("j")
	app.Key("l")
	app.Post(func() {
		selections := w.active.Get().ref.Selections()
		if len(selections) != 2 {
			b := w.active.Get()
			t.Errorf("block selections = %+v, mode %q, anchor %+v, head %+v, text %q", selections, b.vimMode.Get(), b.vimVisualAnchor, b.vimVisualHead, b.text)
			return
		}
		if selections[0] != (editor.Selection{
			Anchor: editor.Position{Line: 0, Column: 1}, Head: editor.Position{Line: 0, Column: 3},
		}) || selections[1] != (editor.Selection{
			Anchor: editor.Position{Line: 1, Column: 1}, Head: editor.Position{Line: 1, Column: 3},
		}) {
			t.Errorf("block selections = %+v, want columns 2 through 3 on lines 1 and 2", selections)
		}
	})
	app.Settle()
	app.Key("h")
	app.Key("h")
	app.Post(func() {
		selections := w.active.Get().ref.Selections()
		if len(selections) != 2 || selections[0] != (editor.Selection{
			Anchor: editor.Position{Line: 0, Column: 2}, Head: editor.Position{Line: 0, Column: 0},
		}) || selections[1] != (editor.Selection{
			Anchor: editor.Position{Line: 1, Column: 2}, Head: editor.Position{Line: 1, Column: 0},
		}) {
			t.Errorf("reversed block selections = %+v, want columns 1 through 2 on lines 1 and 2", selections)
		}
	})
	app.Settle()
	app.Key("l")
	app.Key("l")
	app.Key("y")
	app.Post(func() {
		b := w.active.Get()
		if value := w.vimRegisters.Get(""); value.Text != "bc\nfg" || !value.Blockwise || value.Linewise {
			t.Errorf("block yank = %+v", value)
		}
		if b.vimMode.Get() != "normal" || b.text != "abcd\nefgh\nijkl" {
			t.Errorf("state after block yank = mode %q, text %q", b.vimMode.Get(), b.text)
		}
	})
	app.Settle()
	app.Key("p")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "abcd\nefgbch\nijkfgl" })
	app.Post(func() {
		position := editor.Position{Line: 0, Column: 1}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Key("ctrl+v")
	app.Key("j")
	app.Key("l")
	app.Key("x")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "ad\nebch\nijkfgl" })
}

func TestVimVisualBlockPasteExtendsTrailingEmptyLine(t *testing.T) {
	app, w, input := liveTemplateEditorFixture(t, "abcd\nefgh\n")
	app.Post(func() {
		settings := vim.DefaultSettings()
		settings.Enabled = true
		if err := w.vimSettings.Set(settings); err != nil {
			t.Error(err)
		}
		b := w.active.Get()
		w.vimRegisters.Push("", vim.Yank, vim.Register{Text: "x\ny\nz", Blockwise: true})
		position := editor.Position{Line: 1, Column: 0}
		b.ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Focus(input)
	app.Key("p")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "abcd\nexfgh\ny\nz" })
}

func TestVimConflictDispatchUsesSavedIDEKeymap(t *testing.T) {
	app, w, input := liveTemplateEditorFixture(t, "one\ntwo")
	app.Post(func() {
		settings := vim.DefaultSettings()
		settings.Enabled = true
		settings.Handlers["Ctrl+A"] = vim.HandlerIDE
		if err := w.vimSettings.Set(settings); err != nil {
			t.Error(err)
		}
		keymap := w.keymap.Get()
		keymap[vimToggleID] = "ctrl+a"
		if err := w.keymap.Set(keymap); err != nil {
			t.Error(err)
		}
	})
	app.Settle()
	app.Focus(input)
	app.Key("ctrl+a")
	app.Post(func() {
		if w.vimSettings.Get().Enabled {
			t.Error("Ctrl+A did not invoke the IDE action bound to the conflicting stroke")
		}
	})
	app.Settle()
}
