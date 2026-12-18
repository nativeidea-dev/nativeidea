package workbench

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func openEditorAppearanceSettings(t *testing.T, app *nsgotest.App) *nsgotest.Surface {
	t.Helper()
	app.Key("mod+,")
	settings := app.Surface("id:settings.window")
	settings.Type("id:settings.search", "caret blinking")
	settings.Press("id:settings.sections >> role:treeitem Appearance")
	settings.WaitFor("id:settings.editorAppearance", uiWait)
	return settings
}

func TestSettingsEditorAppearance(t *testing.T) {
	app, _, input := editorFixtureContents(t, core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"},
		"begin\n\tone 😀 two   \nend")
	const field = "id:settings.editorAppearance."
	settings := openEditorAppearanceSettings(t, app)
	if !settings.Find(field+"blink").Props.Checked || !settings.Find(field+"lineNumbers").Props.Checked ||
		!settings.Find(field+"indentGuides").Props.Checked || !settings.Find(field+"rulers").Props.Checked ||
		!settings.Find(field+"leading").Props.Disabled {
		t.Fatal("editor appearance defaults differ from the reference")
	}
	settings.Press(field + "lineNumbers")
	if !settings.Find(field + "numberMode").Props.Disabled {
		t.Fatal("line number mode is available with line numbers hidden")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.WaitUntil(uiWait, func() bool { return app.Find(input).Focused })

	settings = openEditorAppearanceSettings(t, app)
	settings.Press(field + "numberMode")
	picker := settings.Find(field + "numberMode")
	list := settings.Find(field + "numberMode.options")
	trigger, menu := picker.Bounds(), list.Bounds()
	if menu.Origin.Y < trigger.Origin.Y+trigger.Size.Height-1 || menu.Origin.X < trigger.Origin.X-2 || menu.Origin.X > trigger.Origin.X+2 {
		t.Fatalf("line number menu is unanchored: trigger %v, menu %v", trigger, menu)
	}
	settings.Press("role:option Relative")
	if !settings.Find(field + "numberMode").Focused {
		t.Fatal("line number picker lost focus on close")
	}
	settings.Press(field + "whitespaces")
	settings.Press(field + "leading")
	settings.Press(field + "inner")
	settings.Press(field + "rainbowGuides")
	settings.Press(field + "blockCaret")
	settings.Press(field + "blink")
	if !settings.Find(field+"blinkPeriod").Props.Disabled || !settings.Find(field+"smoothBlink").Props.Disabled {
		t.Fatal("disabled blinking left the duration or smoothing active")
	}
	settings.Press("id:settings.apply")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.WaitUntil(uiWait, func() bool {
		numbers := app.Query("id:editor-relative-number")
		return len(numbers) == 3 && numbers[0].Text == "0"
	})
	app.WaitUntil(uiWait, func() bool { return len(app.Query("id:editor-appearance-mark >> text:·")) == 3 })
	if app.Exists("id:editor-appearance-mark >> text:→") {
		t.Fatal("the leading whitespace filter still shows the tab")
	}
	app.Key("Down")
	app.WaitUntil(uiWait, func() bool {
		numbers := app.Query("id:editor-relative-number")
		return len(numbers) == 3 && numbers[1].Text == "0"
	})
	settings = openEditorAppearanceSettings(t, app)
	settings.Find(field + "numberMode >> text:Relative")
	if !settings.Find(field+"blockCaret").Props.Checked || settings.Find(field+"leading").Props.Checked {
		t.Fatal("applied preferences were lost on reopening Settings")
	}
	settings.Press(field + "blockCaret")
	settings.Press("id:settings.reset")
	if !settings.Find(field+"blockCaret").Props.Checked || !settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Reset did not restore the applied page values")
	}
}

func TestSettingsEditorDocComments(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\n\n/**\n * A **useful** description.\n */\nfunc main() {}\n")
	app := startLocalProject(t, root)
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:document-editor", uiWait)
	if app.Exists("id:editor-rendered-doc") {
		t.Fatal("documentation comments are rendered by default")
	}
	settings := openEditorAppearanceSettings(t, app)
	settings.Press("id:settings.editorAppearance.renderDocs")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Advance(250 * time.Millisecond)
	app.WaitFor("id:editor-rendered-doc >> text:A useful description.", uiWait)
	app.Press("id:editor-doc-source")
	app.WaitUntil(uiWait, func() bool { return !app.Exists("id:editor-rendered-doc") })
	app.Find("id:editor-text >> text:A **useful** description.")
}

func TestSettingsEditorDistractionWidth(t *testing.T) {
	app, _, input := editorFixture(t)
	const editor = "id:document-editor"
	settings := openEditorAppearanceSettings(t, app)
	replaceNumberSetting(settings, "id:settings.editorAppearance.distractionWidth", 40)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	before := app.Find(editor).Bounds().Size.Width
	app.ChooseMenu("View", "Appearance", "Enter Distraction Free Mode")
	app.WaitUntil(uiWait, func() bool { return app.Find(editor).Bounds().Size.Width < before && app.Find(input).Focused })
	if app.Exists("id:project-stripe") || app.Exists("id:status-bar") {
		t.Fatal("distraction free mode still exposes workbench chrome")
	}
	narrow := app.Find(editor).Bounds().Size.Width
	settings = openEditorAppearanceSettings(t, app)
	replaceNumberSetting(settings, "id:settings.editorAppearance.distractionWidth", 60)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.WaitUntil(uiWait, func() bool { return app.Find(editor).Bounds().Size.Width > narrow })
	app.ChooseMenu("View", "Appearance", "Exit Distraction Free Mode")
	app.WaitUntil(uiWait, func() bool { return app.Find(editor).Bounds().Size.Width == before && app.Find(input).Focused })
}
