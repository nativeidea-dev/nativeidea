package workbench

import (
	"testing"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/vim"
)

func vimRegisterEditorFixture(t *testing.T, source string) (*nsgotest.App, *workbench, string) {
	t.Helper()
	app, w, input := liveTemplateFileEditorFixture(t, "registers.txt", source)
	app.Post(func() {
		settings := vim.DefaultSettings()
		settings.Enabled = true
		if err := w.vimSettings.Set(settings); err != nil {
			t.Error(err)
		}
		position := editor.Position{}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Focus(input)
	return app, w, input
}

func TestVimNamedRegistersAndInsert(t *testing.T) {
	app, w, _ := vimRegisterEditorFixture(t, "abc😀z\nsecond")
	app.Key("\"")
	app.Key("a")
	app.Key("x")
	app.Key("shift+'")
	app.Key("shift+a")
	app.Key("x")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "c😀z\nsecond" })
	app.Post(func() {
		if got := w.vimRegisters.Get("a"); got.Text != "ab" || got.Linewise || got.Blockwise {
			t.Errorf("named register after append = %+v", got)
		}
	})
	app.Settle()
	app.Key("\"")
	app.Key("a")
	app.Key("shift+p")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "abc😀z\nsecond" })
	app.Key("0")
	app.Key("i")
	app.Key("ctrl+r")
	app.Key("a")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "ababc😀z\nsecond" })
	app.Post(func() {
		if mode := w.active.Get().vimMode.Get(); mode != "insert" {
			t.Errorf("Ctrl+R changed Insert mode to %q", mode)
		}
	})
	app.Settle()
	app.Key("ctrl+r")
	app.Key("escape")
	app.Key("\"")
	app.Key("escape")
	app.Key("0")
	app.Key("x")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "babc😀z\nsecond" })
	app.Post(func() {
		b := w.active.Get()
		if b.vimRegisterInput.Get() || b.vimRegister != "" || b.vimMode.Get() != "normal" {
			t.Errorf("Escape left register input pending")
		}
		if got := w.vimRegisters.Get("a"); got.Text != "ab" {
			t.Errorf("cancelled register selection overwrote named register: %+v", got)
		}
		if got := w.vimRegisters.Get("-"); got.Text != "a" {
			t.Errorf("delete after cancellation = %+v", got)
		}
	})
	app.Settle()
	app.Key("\"")
	app.Key("a")
	app.Key("h")
	app.Key("x")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "abc😀z\nsecond" })
	app.Post(func() {
		if w.vimRegisters.Get("a").Text != "ab" || w.vimRegisters.Get("-").Text != "b" {
			t.Error("register prefix survived a completed motion")
		}
	})
	app.Settle()
}

func TestVimAutomaticRegistersAndBlackHole(t *testing.T) {
	app, w, _ := vimRegisterEditorFixture(t, "alpha\nbeta\ngamma")
	app.Key("y")
	app.Key("y")
	app.Key("d")
	app.Key("d")
	app.Key("d")
	app.Key("d")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "gamma" })
	app.Key("x")
	app.Key("\"")
	app.Key("shift+-")
	app.Key("d")
	app.Key("d")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "" })
	app.Post(func() {
		for name, want := range map[string]vim.Register{
			"0": {Text: "alpha\n", Linewise: true},
			"1": {Text: "beta\n", Linewise: true},
			"2": {Text: "alpha\n", Linewise: true},
			"-": {Text: "g"},
			"":  {Text: "g"},
		} {
			if got := w.vimRegisters.Get(name); got != want {
				t.Errorf("register %q after black-hole delete = %+v, want %+v", name, got, want)
			}
		}
	})
	app.Settle()
	app.Key("\"")
	app.Key("2")
	app.Key("shift+p")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "alpha\n" })
	app.Key("c")
	app.Key("c")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "\n" })
	app.Post(func() {
		if got := w.vimRegisters.Get("1"); got != (vim.Register{Text: "alpha\n", Linewise: true}) {
			t.Errorf("line change register = %+v", got)
		}
		if w.active.Get().vimMode.Get() != "insert" {
			t.Error("line change did not enter Insert mode")
		}
	})
	app.Settle()
}

func TestVimNamedBlockRegisterShapes(t *testing.T) {
	app, w, _ := vimRegisterEditorFixture(t, "ab\ncd")
	app.Key("ctrl+v")
	app.Key("j")
	app.Key("\"")
	app.Key("b")
	app.Key("y")
	app.Post(func() {
		if got := w.vimRegisters.Get("b"); got != (vim.Register{Text: "a\nc", Blockwise: true}) {
			t.Errorf("named block register = %+v", got)
		}
		if got := w.vimRegisters.Get(""); got != (vim.Register{Text: "a\nc"}) {
			t.Errorf("unnamed copy of explicit block register = %+v", got)
		}
		position := editor.Position{}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Key("\"")
	app.Key("b")
	app.Key("shift+p")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "aab\nccd" })
}

func TestVimClipboardRegisters(t *testing.T) {
	app, w, _ := vimRegisterEditorFixture(t, "alpha\nbeta")
	preserveTestClipboard(t, app, w.cx)
	clipboard := func() string {
		t.Helper()
		result := make(chan string, 1)
		app.Post(func() { w.cx.ReadClipboard(func(text string) { result <- text }) })
		app.WaitUntil(uiWait, func() bool { return len(result) > 0 })
		return <-result
	}
	app.Post(func() { w.cx.SetClipboard("SENTINEL") })
	app.Settle()
	app.Key("y")
	app.Key("y")
	app.Key("shift+v")
	app.Key("y")
	app.Key("k")
	app.Key("0")
	app.Key("d")
	app.Key("d")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "beta" })
	if got := clipboard(); got != "SENTINEL" {
		t.Fatalf("ordinary yank/delete changed system clipboard to %q", got)
	}
	app.Key("\"")
	app.Key("shift+=")
	app.Key("y")
	app.Key("y")
	if got := clipboard(); got != "beta\n" {
		t.Fatalf("explicit clipboard yank = %q", got)
	}
	app.Post(func() { w.cx.SetClipboard("外😀\r\nnext\r") })
	app.Settle()
	app.Key("\"")
	app.Key("shift+=")
	app.Key("p")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "beta\n外😀\nnext\n" })
	app.Post(func() {
		if got := w.vimRegisters.Get("+"); got != (vim.Register{Text: "外😀\nnext\n", Linewise: true}) {
			t.Errorf("normalized clipboard register = %+v", got)
		}
		position := editor.Position{}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
		w.cx.SetClipboard("😀\r\nZ")
	})
	app.Settle()
	app.Key("i")
	app.Key("ctrl+r")
	app.Key("shift+=")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "😀\nZbeta\n外😀\nnext\n" })
	app.Post(func() {
		if w.active.Get().vimMode.Get() != "insert" {
			t.Error("clipboard register insertion left Insert mode")
		}
	})
	app.Settle()
	app.Key("escape")
	app.Post(func() {
		position := editor.Position{}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Key("v")
	app.Key("l")
	app.Key("ctrl+c")
	if got := clipboard(); got != "😀" {
		t.Fatalf("Visual Ctrl+C copied %q, want emoji", got)
	}
	app.Post(func() {
		if w.active.Get().vimMode.Get() != "normal" {
			t.Error("Visual Ctrl+C did not return to Normal mode")
		}
	})
	app.Settle()
}

func TestVimRegistersSharedAcrossTabs(t *testing.T) {
	app, w, input := vimRegisterEditorFixture(t, "😀z")
	app.Key("\"")
	app.Key("a")
	app.Key("x")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "z" })
	app.Key("mod+shift+n")
	app.WaitFor("id:scratch.query", uiWait)
	app.Type("id:scratch.query", "Plain Text")
	app.Key("enter")
	app.WaitFor("id:breadcrumbs >> text:scratch.txt", uiWait)
	app.Focus(input)
	app.Key("\"")
	app.Key("a")
	app.Key("shift+p")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "😀" })
	app.Post(func() {
		if got := w.active.Get().ref.Selections(); len(got) != 1 || got[0].Head != (editor.Position{}) {
			t.Errorf("Unicode paste caret = %+v", got)
		}
	})
	app.Settle()
	app.Key("u")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "" })
}

func TestVimLastInsertRegister(t *testing.T) {
	app, w, _ := vimRegisterEditorFixture(t, "xyz")
	app.Post(func() { w.vimRegisters.Set("a", vim.Register{Text: "hé😀"}) })
	app.Settle()
	app.Key("i")
	app.Key("ctrl+r")
	app.Key("a")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "hé😀xyz" })
	app.Key("backspace")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "héxyz" })
	app.Key("escape")
	app.Post(func() {
		if got := w.vimRegisters.Get("."); got != (vim.Register{Text: "hé"}) {
			t.Errorf("last insert after Unicode register insertion and backspace = %+v", got)
		}
	})
	app.Settle()
	app.Post(func() {
		position := editor.Position{}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Post(func() {
		position := editor.Position{}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Key("i")
	app.Key("ctrl+r")
	app.Key(".")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "héhéxyz" })
	app.Key("escape")
	app.Post(func() {
		if got := w.vimRegisters.Get("."); got != (vim.Register{Text: "hé"}) {
			t.Errorf("Ctrl+R . changed the last insert register = %+v", got)
		}
	})
	app.Settle()
	app.Key("shift+a")
	app.Key("n")
	app.Key("e")
	app.Key("w")
	app.Key("escape")
	app.Post(func() {
		if got := w.vimRegisters.Get("."); got != (vim.Register{Text: "new"}) {
			t.Errorf("new insertion did not replace the last insert register = %+v", got)
		}
	})
	app.Settle()
}

func TestVimLastInsertRegisterTracksBackspaceDeleteAndEmptyValue(t *testing.T) {
	app, w, _ := vimRegisterEditorFixture(t, "abcdef")
	app.Post(func() {
		position := editor.Position{Line: 0, Column: 3}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Key("i")
	app.Key("a")
	app.Key("b")
	app.Key("c")
	app.Key("backspace")
	app.Key("escape")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "abcabdef" })
	app.Post(func() {
		if got := w.vimRegisters.Get("."); got != (vim.Register{Text: "ab"}) {
			t.Errorf("last insert after trailing Backspace = %+v", got)
		}
		position := editor.Position{Line: 0, Column: 8}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Key("i")
	app.Key("ctrl+r")
	app.Key(".")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "abcabdefab" })
	app.Key("escape")
	app.Post(func() {
		position := editor.Position{Line: 0, Column: 10}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Key("i")
	app.Key("x")
	app.Key("y")
	app.Key("z")
	app.Key("left")
	app.Key("left")
	app.Key("delete")
	app.Key("escape")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "abcabdefabxz" })
	app.Post(func() {
		if got := w.vimRegisters.Get("."); got.Text != "" {
			t.Errorf("Delete after a cursor move left stale text in the last-insert register = %+v", got)
		}
		position := editor.Position{Line: 0, Column: 12}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Key("i")
	app.Key("x")
	app.Key("backspace")
	app.Key("escape")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "abcabdefabxz" })
	app.Post(func() {
		if got := w.vimRegisters.Get("."); got.Text != "" {
			t.Errorf("empty completed insertion left stale text in the dot register = %+v", got)
		}
	})
	app.Settle()
}

func TestVimLastInsertRegisterTracksCommittedComposition(t *testing.T) {
	app, w, input := vimRegisterEditorFixture(t, "word")
	app.Key("i")
	app.Compose(input, "wen")
	app.Commit(input, "文")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "文word" })
	app.Focus(input)
	app.Key("ctrl+[")
	app.Post(func() {
		if got := w.vimRegisters.Get("."); got != (vim.Register{Text: "文"}) {
			b := w.active.Get()
			t.Errorf("last insert after a committed IME composition = %+v, mode=%q recording=%t", got, b.vimMode.Get(), b.vimInsertRecording)
		}
	})
	app.Settle()
}

func TestVimLastInsertRegisterAfterSelectionReplacement(t *testing.T) {
	app, w, _ := vimRegisterEditorFixture(t, "abcde")
	app.Post(func() {
		position := editor.Position{Line: 0, Column: 1}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Key("i")
	app.Key("x")
	app.Key("y")
	app.Key("shift+left")
	app.Key("shift+z")
	app.Key("escape")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "axZbcde" })
	app.Post(func() {
		if got := w.vimRegisters.Get("."); got != (vim.Register{Text: "Z"}) {
			t.Errorf("last insert after a cursor-moved replacement = %+v", got)
		}
	})
	app.Settle()
	app.Key("i")
	app.Key("left")
	app.Key("escape")
	app.Post(func() {
		if got := w.vimRegisters.Get("."); got != (vim.Register{Text: "Z"}) {
			t.Errorf("caret movement without another edit changed the last insert = %+v", got)
		}
		position := editor.Position{Line: 0, Column: 3}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Key("@")
	app.Key(".")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "axZZcde" })
}

func TestVimLastInsertRegisterReplaysEditsAndMovements(t *testing.T) {
	app, w, _ := vimRegisterEditorFixture(t, "abcdef")
	app.Post(func() {
		position := editor.Position{Line: 0, Column: 3}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Key("i")
	app.Key("x")
	app.Key("y")
	app.Key("left")
	app.Key("shift+z")
	app.Key("escape")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "abcxZydef" })
	app.Post(func() {
		if len(w.vimInsertSteps) != 1 || w.vimInsertSteps[0].Text != "Z" {
			t.Errorf("last insert steps = %+v, want the final insertion run after the caret move", w.vimInsertSteps)
		}
		if got := w.vimRegisters.Get("."); got != (vim.Register{Text: "Z"}) {
			t.Errorf("last-insert text after moving the caret = %+v", got)
		}
		position := editor.Position{Line: 0, Column: 9}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Key("@")
	app.Key(".")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "abcxZydefZ" })
	app.Post(func() {
		selection := w.active.Get().ref.Selections()
		if len(selection) != 1 || selection[0].Head.Column != 9 {
			t.Errorf("last insert replay caret = %+v, want the inserted Z", selection)
		}
		position := editor.Position{Line: 0, Column: 10}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Key("@")
	app.Key("@")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "abcxZydefZZ" })
	app.Key("@")
	app.Key("escape")
	app.Post(func() {
		b := w.active.Get()
		if b.vimRegisterInput.Get() || b.vimMacroPending || b.vimMode.Get() != "normal" {
			t.Error("Escape left a last-insert replay prefix pending")
		}
	})
	app.Settle()
}

func TestVimSearchRegisterAndRepeat(t *testing.T) {
	app, w, _ := vimRegisterEditorFixture(t, "😀alpha beta alpha beta")
	app.Key("/")
	app.WaitFor("id:vim.search.input", uiWait)
	app.Type("id:vim.search.input", "alp.a")
	app.Key("enter")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().ref.Selections()[0].Head.Column == 2 })
	app.Post(func() {
		if got := w.vimRegisters.Get("/"); got != (vim.Register{Text: "alp.a"}) {
			t.Errorf("last forward search register = %+v", got)
		}
		decorations := w.vimSearchDecorations(w.cx, w.active.Get())
		if len(decorations) != 2 || decorations[0].Range.Start.Column != 2 || decorations[1].Range.Start.Column != 13 {
			t.Errorf("regex search decorations = %+v", decorations)
		}
		if w.active.Get().vimSearchActive.Get() {
			t.Error("submitting search left its prompt open")
		}
	})
	app.Settle()
	app.Key("n")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().ref.Selections()[0].Head.Column == 13 })
	app.Key("shift+n")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().ref.Selections()[0].Head.Column == 2 })
	app.Key("shift+/")
	app.WaitFor("id:vim.search.input", uiWait)
	app.Clear("id:vim.search.input")
	app.Type("id:vim.search.input", "beta")
	app.Key("enter")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().ref.Selections()[0].Head.Column == 19 })
	app.Post(func() {
		if got := w.vimRegisters.Get("/"); got != (vim.Register{Text: "beta"}) {
			t.Errorf("last backward search register = %+v", got)
		}
	})
	app.Settle()
	app.Key("/")
	app.WaitFor("id:vim.search.input", uiWait)
	app.Clear("id:vim.search.input")
	app.Type("id:vim.search.input", "[")
	app.Key("enter")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:vim.search.error").Text != "" })
	app.Post(func() {
		if got := w.vimRegisters.Get("/"); got.Text != "beta" {
			t.Errorf("invalid regex replaced last search register with %+v", got)
		}
	})
	app.Settle()
	app.Key("escape")
	app.WaitForGone("id:vim.search", uiWait)
	app.WaitUntil(uiWait, func() bool { return w.active.Get().vimMode.Get() == "normal" })
	app.Post(func() {
		if got := w.active.Get().ref.Selections(); len(got) != 1 || got[0].Head.Column != 19 {
			t.Errorf("cancelled invalid search moved caret: %+v", got)
		}
		if w.vimRegisters.Get("/").Text != "beta" {
			t.Error("cancelled invalid search changed the last search")
		}
	})
	app.Settle()
}

func TestVimClipboardRegisterDiscardsStaleRead(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("requires an interrupted clipboard request in the headless host")
	}
	for _, test := range []struct {
		name       string
		invalidate func(*workbench, *buffer)
	}{
		{"command", func(_ *workbench, b *buffer) { b.vimKeySequence++ }},
		{"document", func(_ *workbench, b *buffer) { b.version.Update(func(n uint64) uint64 { return n + 1 }) }},
		{"caret", func(_ *workbench, b *buffer) {
			position := editor.Position{Column: 1}
			b.ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
		}},
		{"mode", func(_ *workbench, b *buffer) { b.vimMode.Set("insert") }},
		{"focus", func(_ *workbench, b *buffer) { b.editorFocus.Set(false) }},
		{"composition", func(_ *workbench, b *buffer) { b.composing.Set(true) }},
		{"read-only", func(_ *workbench, b *buffer) { b.disk.ReadOnly = true }},
	} {
		t.Run(test.name, func(t *testing.T) {
			app, w, _ := vimRegisterEditorFixture(t, "original")
			app.Post(func() { w.cx.SetClipboard("external") })
			app.Settle()
			done := make(chan struct{}, 1)
			applied := false
			app.Post(func() {
				b := w.active.Get()
				w.vimRegisters.Set("+", vim.Register{Text: "cached"})
				w.vimReadRegister(w.cx, b, "+", func(value vim.Register) {
					applied = true
					b.ref.Insert(value.Text)
				})
				test.invalidate(w, b)
				w.cx.ReadClipboard(func(string) { done <- struct{}{} })
			})
			app.WaitUntil(uiWait, func() bool { return len(done) > 0 })
			app.Post(func() {
				if applied || w.active.Get().text != "original" || w.vimRegisters.Get("+").Text != "cached" {
					t.Error("stale clipboard result changed the document or register")
				}
			})
			app.Settle()
		})
	}
}
