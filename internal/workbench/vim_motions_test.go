package workbench

import (
	"testing"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestVimWordEndMotion(t *testing.T) {
	app, w, _ := vimRegisterEditorFixture(t, "café, x! \n  last")
	for _, expected := range []editor.Position{
		{Line: 0, Column: 3},
		{Line: 0, Column: 4},
		{Line: 0, Column: 6},
		{Line: 0, Column: 7},
		{Line: 1, Column: 5},
		{Line: 1, Column: 5},
	} {
		app.Key("e")
		assertVimCaret(t, app, w, expected)
	}
}

func TestVimLastLineMotionInNormalAndVisualModes(t *testing.T) {
	app, w, _ := vimRegisterEditorFixture(t, "first\n  last")

	app.Key("shift+g")
	assertVimCaret(t, app, w, editor.Position{Line: 1, Column: 2})
	assertVimMode(t, app, w, "normal")

	app.Post(func() {
		position := editor.Position{}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Key("v")
	app.Key("shift+g")
	app.Post(func() {
		b := w.active.Get()
		selections := b.ref.Selections()
		if b.vimMode.Get() != "visual" || len(selections) != 1 ||
			selections[0].Anchor != (editor.Position{}) || selections[0].Head != (editor.Position{Line: 1, Column: 2}) {
			t.Errorf("G in Visual mode produced mode %q and selections %+v", b.vimMode.Get(), selections)
		}
	})
	app.Settle()
	app.Key("g")
	app.Key("g")
	app.Post(func() {
		b := w.active.Get()
		selections := b.ref.Selections()
		if b.vimMode.Get() != "visual" || len(selections) != 1 ||
			selections[0].Anchor != (editor.Position{}) || selections[0].Head != (editor.Position{Line: 0, Column: 0}) {
			t.Errorf("gg in Visual mode produced mode %q and selections %+v", b.vimMode.Get(), selections)
		}
	})
	app.Settle()

	app.Post(func() {
		position := editor.Position{Line: 0, Column: 1}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
		w.active.Get().vimMode.Set("normal")
	})
	app.Settle()
	app.Key("ctrl+v")
	app.Key("shift+g")
	app.Post(func() {
		b := w.active.Get()
		if b.vimMode.Get() != "visual-block" || b.vimVisualAnchor != (editor.Position{Line: 0, Column: 1}) ||
			b.vimVisualHead != (editor.Position{Line: 1, Column: 2}) {
			t.Errorf("G in Visual Block mode produced mode %q, anchor %+v and head %+v", b.vimMode.Get(), b.vimVisualAnchor, b.vimVisualHead)
		}
	})
	app.Settle()
}

func TestVimExtendedWordAndFileMotions(t *testing.T) {
	app, w, _ := vimRegisterEditorFixture(t, "  one-two three\n  last line")
	app.Post(func() {
		position := editor.Position{Line: 0, Column: 2}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Key("e")
	assertVimCaret(t, app, w, editor.Position{Line: 0, Column: 4})
	app.Key("shift+e")
	assertVimCaret(t, app, w, editor.Position{Line: 0, Column: 8})

	app.Post(func() {
		position := editor.Position{Line: 1, Column: 6}
		w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()

	app.Key("g")
	app.Key("e")
	assertVimCaret(t, app, w, editor.Position{Line: 1, Column: 5})

	app.Key("g")
	app.Key("shift+e")
	assertVimCaret(t, app, w, editor.Position{Line: 0, Column: 14})

	app.Key("shift+e")
	assertVimCaret(t, app, w, editor.Position{Line: 1, Column: 5})

	app.Key("shift+e")
	assertVimCaret(t, app, w, editor.Position{Line: 1, Column: 10})

	app.Key("g")
	app.Key("g")
	assertVimCaret(t, app, w, editor.Position{Line: 0, Column: 2})
}

func assertVimCaret(t *testing.T, app *nsgotest.App, w *workbench, expected editor.Position) {
	t.Helper()
	app.Post(func() {
		selections := w.active.Get().ref.Selections()
		if len(selections) != 1 || selections[0].Head != expected {
			t.Errorf("Vim caret = %+v, want %+v", selections, expected)
		}
	})
	app.Settle()
}

func assertVimMode(t *testing.T, app *nsgotest.App, w *workbench, expected string) {
	t.Helper()
	app.Post(func() {
		if mode := w.active.Get().vimMode.Get(); mode != expected {
			t.Errorf("Vim mode = %q, want %q", mode, expected)
		}
	})
	app.Settle()
}
