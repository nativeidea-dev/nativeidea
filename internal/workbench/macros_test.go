package workbench

import (
	"testing"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/macros"
)

func openMacroManagement(t *testing.T, app *nsgotest.App) *nsgotest.Surface {
	t.Helper()
	app.ChooseMenu("Edit", "Macros", "Edit Macros…")
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.macros.name", uiWait)
	return settings
}

func TestMacroRecordingPlaybackAndSettings(t *testing.T) {
	app, w, input := liveTemplateEditorFixture(t, "a")
	app.Post(func() {
		b := w.active.Get()
		position := editor.Position{Line: 0, Column: 1}
		b.ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()

	app.ChooseMenu("Edit", "Macros", "Start Macro Recording")
	app.Key("Home")
	app.Commit(input, "b")
	app.WaitFor("id:document-editor >> text:ba", uiWait)
	app.ChooseMenu("Edit", "Macros", "Stop Macro Recording")
	var recorded macros.Macro
	app.Post(func() {
		settings := w.macroSettings.Get()
		if len(settings.Items) != 1 {
			t.Errorf("recorded %d macros, want one", len(settings.Items))
			return
		}
		recorded, _ = macros.ByID(settings, settings.LastID)
		if recorded.Name != "Macro 1" || len(recorded.Steps) != 2 || !recorded.Steps[0].SelectionSet || recorded.Steps[1].Text != "b" {
			t.Errorf("recorded macro = %#v", recorded)
		}
	})
	app.Settle()

	settings := openMacroManagement(t, app)
	details := settings.Find("id:settings.macros.details").Bounds()
	list := settings.Find("id:settings.macros.list.scroll").Bounds()
	if details.Size.Width < 200 || details.Origin.X < list.Origin.X+list.Size.Width {
		t.Fatalf("macro details bounds = %+v beside list %+v", details, list)
	}
	settings.Clear("id:settings.macros.name")
	settings.Type("id:settings.macros.name", "Append b")
	settings.Press("id:settings.apply")
	app.Post(func() {
		item, exists := macros.ByID(w.macroSettings.Get(), recorded.ID)
		if !exists || item.Name != "Append b" || len(item.Steps) != 2 || item.Steps[1].Text != "b" {
			t.Errorf("applied macro settings = %#v, exists = %v", item, exists)
		}
	})
	app.Settle()

	settings.Clear("id:settings.macros.name")
	settings.Type("id:settings.macros.name", "Discarded")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	settings = openMacroManagement(t, app)
	if got := settings.Find("id:settings.macros.name").Text; got != "Append b" {
		t.Fatalf("cancel changed the saved macro name to %q", got)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	app.Post(func() {
		b := w.active.Get()
		b.ref.Edit([]editor.Edit{editorReplacement(b.text, "a")})
		position := editor.Position{Line: 0, Column: 1}
		b.ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.ChooseMenu("Edit", "Macros", "Play Back Last Macro")
	app.WaitFor("id:document-editor >> text:ba", uiWait)
	app.Post(func() {
		b := w.active.Get()
		if b.text != "ba" {
			t.Errorf("macro playback text = %q, want ba", b.text)
		}
		if selections := b.ref.Selections(); len(selections) != 1 || selections[0].Head != (editor.Position{Line: 0, Column: 1}) {
			t.Errorf("macro playback caret = %+v, want 1:2", selections)
		}
	})
	app.Settle()

	settings = openMacroManagement(t, app)
	app.Post(func() {
		b := w.active.Get()
		b.ref.Edit([]editor.Edit{editorReplacement(b.text, "a")})
		position := editor.Position{Line: 0, Column: 1}
		b.ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	settings.Press("id:settings.macros.play")
	app.WaitFor("id:document-editor >> text:ba", uiWait)
	settings.Press("id:settings.macros.remove")
	settings.WaitFor("id:settings.macros.empty", uiWait)
	settings.Press("id:settings.apply")
	app.Post(func() {
		if len(w.macroSettings.Get().Items) != 0 || w.macroSettings.Get().LastID != "" {
			t.Errorf("removed macro remains saved: %#v", w.macroSettings.Get())
		}
	})
	app.Settle()
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
