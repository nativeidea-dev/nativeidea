package workbench

import (
	"testing"

	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/resources"
)

func TestSettingsEditorFont(t *testing.T) {
	for _, name := range []string{"JetBrainsMono.ttf", "NativeIDEAMono.ttf"} {
		font, err := resources.Fonts.ReadFile("fonts/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if err := nsgotest.RegisterFont(font); err != nil {
			t.Fatal(err)
		}
	}
	app, _, input := editorFixture(t)
	const prefix = "id:settings.editorFont."
	selector := "id:editor-text >> text:原文😀"
	before := app.Find(selector).Bounds().Size.Height
	settings := openSettingsPage(t, app, "Font")
	settings.WaitFor("id:settings.editorFont", uiWait)
	if !settings.Find(prefix+"mono").Props.Checked || settings.Find(prefix+"ligatures").Props.Checked {
		t.Fatal("font page defaults differ from the reference")
	}
	settings.Focus(prefix + "family")
	settings.WaitFor(prefix+"family.options", uiWait)
	button, list := settings.Find(prefix+"family").Bounds(), settings.Find(prefix+"family.options").Bounds()
	if list.Origin.Y < button.Origin.Y+button.Size.Height-1 {
		t.Fatalf("font list is not anchored below its field: %v, %v", button, list)
	}
	settings.Press("role:option JetBrains Mono")
	if !settings.Find(prefix + "family").Focused {
		t.Fatal("the field lost focus after selecting a font")
	}
	settings.Press(prefix + "project")
	if !settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("changing font settings scope edited the draft")
	}
	replaceNumberSetting(settings, prefix+"size", 17)
	replaceNumberSetting(settings, prefix+"lineHeight", 29)
	settings.Press(prefix + "ligatures")
	settings.Press(prefix + "mainWeight")
	settings.Press("role:option Medium")
	settings.Press("id:settings.apply")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.WaitUntil(uiWait, func() bool { return app.Find(selector).Bounds().Size.Height > before && app.Find(input).Focused })
	font := app.SpanStyle(selector).Font
	if font.Size != 17 || font.Weight != 500 {
		t.Fatalf("the editor resolved font %v after Apply", font)
	}
	settings = openSettingsPage(t, app, "Font")
	if settings.Find(prefix + "ligatures").Props.Checked {
		t.Fatal("project font options changed the global settings")
	}
	settings.Press(prefix + "project")
	if !settings.Find(prefix + "ligatures").Props.Checked {
		t.Fatal("project font settings did not survive reopening")
	}
	settings.Press(prefix + "ligatures")
	settings.Press("id:settings.reset")
	if !settings.Find(prefix+"ligatures").Props.Checked || !settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Reset did not restore the project font settings")
	}
}
