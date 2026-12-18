package workbench

import (
	"testing"

	"github.com/nsgo-dev/nsgo/base/editor"

	"github.com/nativeidea-dev/nativeidea/internal/vim"
)

func TestVimMappingsExecuteByModeAndRecursion(t *testing.T) {
	app, w, input := vimRegisterEditorFixture(t, "abcd")
	app.Post(func() {
		w.vimRC.Set(vim.RCStatus{Loaded: true, Mappings: []vim.Mapping{
			{Mode: vim.MappingNormal, LHS: "g t", RHS: []string{"l"}, Recursive: false},
			{Mode: vim.MappingNormal, LHS: "h", RHS: []string{"l"}, Recursive: true},
			{Mode: vim.MappingNormal, LHS: "x", RHS: []string{"h"}, Recursive: false},
			{Mode: vim.MappingNormal, LHS: "z", RHS: []string{"h"}, Recursive: true},
			{Mode: vim.MappingVisual, LHS: "v", RHS: []string{"l"}, Recursive: false},
			{Mode: vim.MappingInsert, LHS: "ctrl+j", RHS: []string{"X"}, Recursive: false},
			{Mode: vim.MappingNormal, LHS: "ctrl+a", RHS: []string{"l"}, Recursive: false},
		}})
		position := editor.Position{Line: 0, Column: 1}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
		if got := len(w.vimMappingBindings("normal")); got != 3 {
			t.Errorf("installed normal mappings = %d, want 3", got)
		}
		mapping, found := w.vimMappingFor("normal", "z")
		if !found || mapping.LHS != "z" {
			t.Errorf("recursive mapping lookup = %#v, found=%v", mapping, found)
		}
	})
	app.Settle()
	app.Focus(input)
	app.Key("x")
	app.Post(func() {
		if got := w.active.Get().ref.Selections()[0].Head.Column; got != 0 || w.active.Get().text != "abcd" {
			t.Errorf("nonrecursive mapping result: caret column = %d, text=%q, want column 0 and unchanged text", got, w.active.Get().text)
		}
		position := editor.Position{Line: 0, Column: 1}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Key("g")
	app.Key("t")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().ref.Selections()[0].Head.Column == 2 })
	app.Post(func() {
		position := editor.Position{Line: 0, Column: 1}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Key("g")
	app.Key("escape")
	app.Key("x")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().ref.Selections()[0].Head.Column == 0 })
	app.Post(func() {
		position := editor.Position{Line: 0, Column: 1}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Key("z")
	app.Post(func() {
		if got := w.active.Get().ref.Selections()[0].Head.Column; got != 2 || w.active.Get().text != "abcd" {
			t.Errorf("recursive mapping result: caret column = %d, text=%q, want column 2 and unchanged text", got, w.active.Get().text)
		}
		position := editor.Position{Line: 0, Column: 0}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Key("ctrl+a")
	app.Post(func() {
		if got := w.active.Get().ref.Selections()[0].Head.Column; got != 1 || w.active.Get().text != "abcd" {
			t.Errorf("Vim/IDE conflict mapping result: caret column = %d, text=%q, want column 1 and unchanged text", got, w.active.Get().text)
		}
	})
	app.Settle()
	app.Key("v")
	app.Key("v")
	app.Post(func() {
		if w.active.Get().vimMode.Get() != "visual" || w.active.Get().ref.Selections()[0].Head.Column != 2 || w.active.Get().text != "abcd" {
			t.Errorf("visual mapping did not replace the Vim key: mode=%q selection=%+v", w.active.Get().vimMode.Get(), w.active.Get().ref.Selections())
		}
	})
	app.Settle()
	app.Key("escape")
	app.Key("i")
	app.Key("ctrl+j")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "abXcd" })
}

func TestVimClipboardUnnamedOption(t *testing.T) {
	app, w, input := vimRegisterEditorFixture(t, "alpha\nbeta")
	preserveTestClipboard(t, app, w.cx)
	app.Post(func() {
		w.vimRC.Set(vim.RCStatus{Loaded: true, Clipboard: vim.ClipboardOptions{Unnamed: true}})
		w.cx.SetClipboard("external")
	})
	app.Settle()
	app.Focus(input)
	app.Key("p")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "aexternallpha\nbeta" })
	app.Post(func() {
		if got := w.vimRegisters.Get("\""); got.Text != "external" {
			t.Errorf("unnamed clipboard read = %#v", got)
		}
		if got := w.vimRegisters.Get("*"); got.Text != "external" {
			t.Errorf("unnamed clipboard did not mirror the * register: %#v", got)
		}
		position := editor.Position{}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Key("y")
	app.Key("y")
	app.WaitUntil(uiWait, func() bool { return app.Clipboard == "aexternallpha\n" })
	app.Post(func() {
		if got := w.vimRegisters.Get("*"); got.Text != "aexternallpha\n" {
			t.Errorf("unnamed clipboard write did not mirror the * register: %#v", got)
		}
	})
	app.Settle()
	app.Post(func() {
		w.vimRC.Set(vim.RCStatus{Loaded: true, Clipboard: vim.ClipboardOptions{UnnamedPlus: true}})
		w.cx.SetClipboard("plus-external")
		position := editor.Position{}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Key("p")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "aplus-externalexternallpha\nbeta" })
	app.Post(func() {
		if got := w.vimRegisters.Get("+"); got.Text != "plus-external" {
			t.Errorf("unnamedplus clipboard read = %#v", got)
		}
		position := editor.Position{}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Key("y")
	app.Key("y")
	app.WaitUntil(uiWait, func() bool { return app.Clipboard == "aplus-externalexternallpha\n" })
	app.Post(func() {
		if got := w.vimRegisters.Get("+"); got.Text != "aplus-externalexternallpha\n" {
			t.Errorf("unnamedplus clipboard write = %#v", got)
		}
	})
	app.Settle()
}
