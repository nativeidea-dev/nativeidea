package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestExportIdeaEditorScheme(t *testing.T) {
	scheme := importedEditorScheme{
		Name: "Exported Dark",
		Base: islandsDark,
		Colors: map[string]core.Color{
			"caret":         core.RGB(0xffcc00),
			"editorSurface": core.RGB(0x282a36),
		},
		Attributes: map[string]editorSchemeAttribute{
			"DEFAULT_KEYWORD": {
				Name: "DEFAULT_KEYWORD", Foreground: core.RGB(0xff79c6), HasForeground: true,
				FontType: 0, HasFontType: true, EffectType: 2, HasEffectType: true,
			},
		},
	}
	data, err := exportIdeaEditorScheme(scheme)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.Contains(text, `<?xml version="1.0" encoding="UTF-8"?>`) || !strings.Contains(text, `version="142"`) ||
		!strings.Contains(text, `name="CARET_COLOR" value="ffcc00"`) || !strings.Contains(text, `name="FONT_TYPE" value="0"`) {
		t.Fatalf("exported scheme XML is missing expected values:\n%s", text)
	}
	if !strings.Contains(text, `<value>`) || !strings.Contains(text, `name="DEFAULT_KEYWORD"`) {
		t.Fatalf("exported scheme XML has no nested attribute values:\n%s", text)
	}
	_, parsed, applied, err := parseIdeaEditorScheme(data, "fallback")
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Name != scheme.Name || parsed.Base != islandsDark || applied != 5 {
		t.Fatalf("round-trip scheme = (%q, %v, %d), want (%q, %v, 5)", parsed.Name, parsed.Base, applied, scheme.Name, islandsDark)
	}
	if !parsed.Attributes["DEFAULT_KEYWORD"].HasFontType || parsed.Attributes["DEFAULT_KEYWORD"].FontType != 0 {
		t.Fatalf("round-trip FONT_TYPE=0 was lost: %+v", parsed.Attributes["DEFAULT_KEYWORD"])
	}
}

func TestSettingsEditorSchemeExportDeleteAndImportConflict(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses selected files and a save destination from the headless host")
	}
	app := startWelcomeFixture(t, nil)
	input := filepath.Join(t.TempDir(), "Forest.icls")
	const source = `<scheme name="Forest" parent_scheme="Default"><colors><option name="CARET_COLOR" value="ffcc00" /></colors><attributes><option name="DEFAULT_KEY"><value><option name="FOREGROUND" value="203040" /></value></option></attributes></scheme>`
	if err := os.WriteFile(input, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{{Path: input}} }
	open := func() *nsgotest.Surface {
		return openSettingsSearchResult(t, app, "color scheme", "Color Scheme")
	}
	settings := open()
	settings.Press("id:settings.editorColorScheme.import")
	settings.WaitFor(`id:settings.editorColorScheme.scheme >> text:Forest`, uiWait)
	settings.Press("id:settings.apply")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = open()
	output := filepath.Join(t.TempDir(), "forest-export.icls")
	app.SaveFile = func(nsgotest.FileSave) string { return output }
	settings.Press("id:settings.editorColorScheme.export")
	settings.WaitFor("id:settings.error", uiWait)
	data, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `name="Forest"`) {
		t.Fatalf("exported color scheme does not contain its name:\n%s", data)
	}

	settings.Press("id:settings.editorColorScheme.import")
	settings.WaitFor("id:settings.editorColorScheme.importConflict", uiWait)
	settings.Press("id:settings.editorColorScheme.importConflictCancel")
	if got := settings.Find("id:settings.editorColorScheme.scheme").Props.Value.Text; got != "Forest" {
		t.Fatalf("cancelled conflict changed selected scheme to %q", got)
	}
	settings.Press("id:settings.editorColorScheme.import")
	settings.WaitFor("id:settings.editorColorScheme.importConflict", uiWait)
	settings.Press("id:settings.editorColorScheme.importConflictKeepBoth")
	settings.WaitFor(`id:settings.editorColorScheme.scheme >> text:"Forest (2)"`, uiWait)

	settings.Press("id:settings.editorColorScheme.delete")
	settings.WaitFor("id:settings.editorColorScheme.deleteDialog", uiWait)
	settings.Press("id:settings.editorColorScheme.deleteCancel")
	if got := settings.Find("id:settings.editorColorScheme.scheme").Props.Value.Text; got != "Forest (2)" {
		t.Fatalf("cancelled deletion changed selected scheme to %q", got)
	}
	settings.Press("id:settings.editorColorScheme.delete")
	settings.WaitFor("id:settings.editorColorScheme.deleteDialog", uiWait)
	settings.Press("id:settings.editorColorScheme.deleteConfirm")
	settings.WaitFor(`id:settings.editorColorScheme.scheme >> text:"Theme default"`, uiWait)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestParseIdeaEditorScheme(t *testing.T) {
	const source = `<?xml version="1.0" encoding="UTF-8"?>
<scheme name="Fixture Dark" parent_scheme="Darcula">
  <colors>
    <option name="CARET_COLOR" value="#ffcc00" />
    <option name="SELECTION_BACKGROUND" value="0x334455" />
    <option name="UNKNOWN_COLOR" value="00ff00" />
  </colors>
  <attributes>
    <option name="DEFAULT_KEY"><value>
      <option name="FOREGROUND" value="E0E0E0" />
      <option name="BACKGROUND" value="282A36" />
    </value></option>
    <option name="KEYWORD"><value><option name="FOREGROUND" value="ff79c6" /></value></option>
    <option name="STRING"><value><option name="FOREGROUND" value="invalid" /></value></option>
  </attributes>
</scheme>`
	id, scheme, applied, err := parseIdeaEditorScheme([]byte(source), "fallback")
	if err != nil {
		t.Fatal(err)
	}
	if id == "" || scheme.Name != "Fixture Dark" || scheme.Base != islandsDark {
		t.Fatalf("parsed scheme identity = (%q, %q, %v), want a dark Fixture Dark scheme", id, scheme.Name, scheme.Base)
	}
	if got := scheme.Colors["caret"]; got != core.RGB(0xffcc00) {
		t.Fatalf("caret color = %#x, want #ffcc00", got)
	}
	if got := scheme.Colors["editorSurface"]; got != core.RGB(0x282a36) {
		t.Fatalf("editor surface = %#x, want #282a36", got)
	}
	if got := scheme.Colors["syntaxKeyword"]; got != core.RGB(0xff79c6) {
		t.Fatalf("keyword color = %#x, want #ff79c6", got)
	}
	if applied != 5 {
		t.Fatalf("applied color count = %d, want 5", applied)
	}
	if _, ok := scheme.Colors["syntaxString"]; ok {
		t.Fatal("invalid string color was imported")
	}

	theme, look, enabled := editorSchemeTheme(id, map[string]importedEditorScheme{id: scheme}, followSystem, defaultAccent, false)
	if !enabled || look != core.AppearanceDark {
		t.Fatalf("imported theme enabled = %t, appearance = %v, want enabled dark scheme", enabled, look)
	}
	for _, palette := range []*core.Palette{&theme.Light, &theme.Dark} {
		if got := palette.Colors["syntaxKeyword"]; got != core.RGB(0xff79c6) {
			t.Fatalf("applied keyword color = %#x, want #ff79c6", got)
		}
	}
}

func TestParseIdeaEditorSchemeStylesAndLanguageScopes(t *testing.T) {
	const source = `<scheme name="Styled" parent_scheme="Darcula">
  <attributes>
    <option name="DEFAULT_KEYWORD"><value>
      <option name="FOREGROUND" value="ff79c6"/>
      <option name="FONT_TYPE" value="3"/>
      <option name="EFFECT_TYPE" value="2"/>
      <option name="EFFECT_COLOR" value="00ff00"/>
      <option name="ERROR_STRIPE_COLOR" value="ff0000"/>
    </value></option>
    <option name="GO_KEYWORD"><value>
      <option name="FOREGROUND" value="00ffff"/>
      <option name="FONT_TYPE" value="0"/>
    </value></option>
  </attributes>
</scheme>`
	id, scheme, applied, err := parseIdeaEditorScheme([]byte(source), "fallback")
	if err != nil {
		t.Fatal(err)
	}
	if id == "" || applied != 7 {
		t.Fatalf("parsed scheme = (%q, %d), want an id and seven supported values", id, applied)
	}
	general, ok := scheme.Attributes["DEFAULT_KEYWORD"]
	if !ok || general.Role != "syntaxKeyword" || general.Language != "" || !general.HasFontType || general.FontType != 3 || !general.HasEffectType || general.EffectType != 2 {
		t.Fatalf("general keyword attribute = %+v", general)
	}
	if !general.HasEffectColor || general.EffectColor != core.RGB(0x00ff00) || !general.HasErrorStripe || general.ErrorStripeColor != core.RGB(0xff0000) {
		t.Fatalf("general keyword effects = %+v", general)
	}
	goKeyword, ok := scheme.Attributes["GO_KEYWORD"]
	if !ok || goKeyword.Role != "syntaxKeyword" || goKeyword.Language != "Go" || goKeyword.FontType != 0 || !goKeyword.HasFontType {
		t.Fatalf("Go keyword attribute = %+v", goKeyword)
	}
	if got, ok := editorSchemeAttributeFor(scheme, "syntaxKeyword", "go"); !ok || got.Name != "GO_KEYWORD" {
		t.Fatalf("Go keyword lookup = (%+v, %t), want language-scoped attribute", got, ok)
	}
	style := general.style()
	if style.FontWeight != core.FontWeightBold || style.FontStyle != core.FontStyleItalic || style.TextDecoration != core.TextDecorationUnderline || style.TextDecorationColor != core.RGB(0x00ff00) {
		t.Fatalf("general keyword style = %+v", style)
	}
}

func TestSettingsImportIdeaEditorScheme(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses a selected file from the headless host")
	}
	app, _ := viewerFixture(t, map[string][]byte{"main.go": []byte("package main\n\nfunc main() {}\n")})
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:document-editor", uiWait)
	const (
		picker = "id:settings.editorColorScheme.scheme"
		button = "id:settings.editorColorScheme.import"
	)
	initialBackground := app.Find("id:document-editor").Style.Background
	input := filepath.Join(t.TempDir(), "Fixture Dark.icls")
	const source = `<scheme name="Fixture Dark" parent_scheme="Darcula"><colors><option name="CARET_COLOR" value="ffcc00" /></colors><attributes><option name="DEFAULT_KEY"><value><option name="FOREGROUND" value="e0e0e0" /><option name="BACKGROUND" value="282a36" /><option name="FONT_TYPE" value="3" /><option name="EFFECT_TYPE" value="2" /><option name="EFFECT_COLOR" value="ffcc00" /></value></option><option name="GO_KEYWORD"><value><option name="FOREGROUND" value="ff79c6" /><option name="FONT_TYPE" value="0" /></value></option></attributes></scheme>`
	if err := os.WriteFile(input, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{{Path: input}} }
	open := func() *nsgotest.Surface {
		app.Key("mod+,")
		settings := app.Surface("id:settings.window")
		settings.Type("id:settings.search", "color scheme")
		settings.WaitFor(`id:settings.sections >> role:treeitem "Color Scheme"`, uiWait)
		settings.Press(`id:settings.sections >> role:treeitem "Color Scheme"`)
		settings.WaitFor(picker, uiWait)
		return settings
	}

	settings := open()
	settings.Press(button)
	settings.WaitUntil(uiWait, func() bool { return settings.Find(picker).Props.Value.Text == "Fixture Dark" })
	settings.WaitFor("id:settings.editorColorScheme.attributes", uiWait)
	settings.WaitFor("id:settings.editorColorScheme.scope", uiWait)
	settings.WaitFor("id:settings.editorColorScheme.attribute", uiWait)
	settings.WaitFor("id:settings.editorColorScheme.bold", uiWait)
	settings.WaitFor("id:settings.editorColorScheme.underline", uiWait)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if got := app.Find("id:document-editor").Style.Background; got != initialBackground {
		t.Fatalf("Cancel changed editor background to %#x, want %#x", got, initialBackground)
	}

	settings = open()
	settings.Press(picker)
	if settings.Exists(picker + ".options >> role:option Fixture Dark") {
		t.Fatal("Cancel saved the imported editor scheme")
	}
	settings.Key("escape")
	settings.Press(button)
	settings.WaitUntil(uiWait, func() bool { return settings.Find(picker).Props.Value.Text == "Fixture Dark" })
	settings.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:document-editor").Style.Background == core.RGB(0x282a36) })
	if got := app.Find("id:document-editor").Style.Background; got != core.RGB(0x282a36) {
		t.Fatalf("applied editor background = %#x, want #282a36", got)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = open()
	if got := settings.Find(picker).Props.Value.Text; got != "Fixture Dark" {
		t.Fatalf("reopened editor scheme = %q, want Fixture Dark", got)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestSettingsEditorSchemePagesAndPreview(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses a selected file from the headless host")
	}
	app, _ := viewerFixture(t, map[string][]byte{"main.go": []byte("package main\n\nfunc main() {}\n")})
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:document-editor", uiWait)

	input := filepath.Join(t.TempDir(), "Scoped Scheme.icls")
	const source = `<scheme name="Scoped Scheme" parent_scheme="Darcula"><attributes>` +
		`<option name="DEFAULT_KEY"><value><option name="FOREGROUND" value="e0e0e0"/><option name="BACKGROUND" value="282a36"/></value></option>` +
		`<option name="DEFAULT_KEYWORD"><value><option name="FOREGROUND" value="ff79c6"/></value></option>` +
		`<option name="GO_KEYWORD"><value><option name="FOREGROUND" value="00ffff"/></value></option>` +
		`</attributes></scheme>`
	if err := os.WriteFile(input, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{{Path: input}} }

	settings := openSettingsSearchResult(t, app, "color scheme", "Color Scheme")
	settings.WaitFor("id:settings.editorColorScheme.scheme", uiWait)
	settings.Press("id:settings.editorColorScheme.import")
	settings.WaitUntil(uiWait, func() bool {
		return settings.Find("id:settings.editorColorScheme.scheme").Props.Value.Text == "Scoped Scheme"
	})
	settings.Press("id:settings.apply")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "color scheme", "Color Scheme")
	settings.WaitFor("id:settings.editorColorScheme.page.editor.color-scheme.general", uiWait)
	settings.WaitFor("id:settings.editorColorScheme.page.editor.color-scheme.language-defaults", uiWait)
	settings.WaitFor("id:settings.editorColorScheme.page.editor.color-scheme.language.go", uiWait)
	settings.Press("id:settings.editorColorScheme.page.editor.color-scheme.language-defaults")
	settings.WaitFor("id:settings.editorColorScheme.preview", uiWait)
	settings.WaitFor("id:settings.editorColorScheme.preview.line.0", uiWait)
	settings.WaitFor("id:settings.editorColorScheme.scope >> text:Language Defaults", uiWait)
	if settings.Find("id:settings.editorColorScheme.bold").Props.Checked {
		t.Fatal("language-defaults keyword unexpectedly starts bold")
	}
	settings.Press("id:settings.editorColorScheme.bold")
	if settings.Find("id:settings.apply").Props.Disabled || settings.Find("id:settings.editorColorScheme.reset").Props.Disabled {
		t.Fatal("editing a scoped attribute did not create a resettable draft")
	}
	settings.Press("id:settings.editorColorScheme.reset")
	if settings.Find("id:settings.editorColorScheme.bold").Props.Checked || !settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("restoring scheme defaults did not clear the scoped draft")
	}

	settings.Press(`id:settings.sections >> role:treeitem "Go"`)
	settings.WaitFor("id:settings.editorColorScheme.scope >> text:Go", uiWait)
	settings.WaitFor("id:settings.editorColorScheme.preview", uiWait)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
