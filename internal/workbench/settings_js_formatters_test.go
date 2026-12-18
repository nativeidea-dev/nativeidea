package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestJSFormattersSettingsSearch(t *testing.T) {
	cases := []struct {
		query string
		page  string
	}{
		{"prettier", prettierSettingsPage},
		{"prettierrc", prettierSettingsPage},
		{"oxfmt", oxfmtSettingsPage},
		{"biome", biomeSettingsPage},
		{"organize imports", biomeSettingsPage},
	}
	for _, tc := range cases {
		items := settingsSections(locales.In("en"), tc.query, true, fileIconThemeSettings{}, actionCatalog{})
		if !settingsContainsPage(items, tc.page) {
			t.Errorf("search %q did not return %s", tc.query, tc.page)
		}
	}
}

func TestJSFormattersSettingsApplyCancelResetAndValidation(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{
		".prettierrc.json": `{"singleQuote":true}`,
		".oxfmtrc.json":    `{}`,
		"biome.json":       `{"formatter":{"enabled":true}}`,
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		openTrustedFixture(t, w, root)
		w.settingsPage = prettierSettingsPage
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1020, 720))
	app.WaitFor("id:folder-entries", uiWait)

	openPage := func(page string, waitID string) *nsgotest.Surface {
		app.Post(func() { w.settingsPage = page })
		app.Settle()
		app.Key("mod+,")
		s := app.Surface("id:settings.window")
		s.WaitFor(waitID, uiWait)
		return s
	}

	// 1. Prettier: config detection, manual validation, Apply, Reset, Cancel, Reopen.
	s := openPage(prettierSettingsPage, "id:settings.prettier.mode")
	if text := s.Find("id:settings.prettier.configDetected").Text; !strings.Contains(text, ".prettierrc.json") {
		t.Fatalf("Prettier detected config = %q, want .prettierrc.json", text)
	}
	s.Press("id:settings.prettier.mode")
	s.Press(`role:menuitemradio "Manual"`)
	s.WaitFor("id:settings.prettier.validation", uiWait)
	if !s.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Apply remained enabled for Prettier Manual mode without executable path")
	}
	s.Type("id:settings.prettier.path", "node_modules/.bin/prettier")
	s.WaitForGone("id:settings.prettier.validation", uiWait)
	s.Press("id:settings.prettier.runOnSave")
	s.Press("id:settings.apply")
	if got := w.effectiveJSFormattersPreferences(root).Prettier; got.Mode != workspace.JSFormatterManual ||
		got.PackagePath != "node_modules/.bin/prettier" || !got.RunOnSave {
		t.Fatalf("Prettier settings after Apply = %+v", got)
	}
	if other := w.effectiveJSFormattersPreferences("other").Prettier; other.Mode != workspace.JSFormatterDisabled {
		t.Fatalf("Prettier project override leaked to global: %+v", other)
	}
	s.Press("id:settings.prettier.runOnSave")
	s.Press("id:settings.reset")
	if !s.Find("id:settings.prettier.runOnSave").Props.Checked || !s.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Prettier Reset did not restore saved draft")
	}
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// 2. oxfmt: config detection, Automatic mode, Cancel vs Apply.
	s = openPage(oxfmtSettingsPage, "id:settings.oxfmt.mode")
	if text := s.Find("id:settings.oxfmt.configDetected").Text; !strings.Contains(text, ".oxfmtrc.json") {
		t.Fatalf("oxfmt detected config = %q, want .oxfmtrc.json", text)
	}
	s.Press("id:settings.oxfmt.mode")
	s.Press(`role:menuitemradio "Automatic"`)
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if got := w.effectiveJSFormattersPreferences(root).Oxfmt; got.Mode != workspace.JSFormatterDisabled {
		t.Fatalf("Cancel persisted oxfmt settings: %+v", got)
	}
	s = openPage(oxfmtSettingsPage, "id:settings.oxfmt.mode")
	s.Press("id:settings.oxfmt.mode")
	s.Press(`role:menuitemradio "Automatic"`)
	s.Press("id:settings.oxfmt.runOnSave")
	s.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	if got := w.effectiveJSFormattersPreferences(root).Oxfmt; got.Mode != workspace.JSFormatterAutomatic || !got.RunOnSave {
		t.Fatalf("oxfmt settings after OK = %+v", got)
	}

	// 3. Biome: config detection, glob validation, organize imports, Apply & Reopen.
	s = openPage(biomeSettingsPage, "id:settings.biome.mode")
	if text := s.Find("id:settings.biome.configDetected").Text; !strings.Contains(text, "biome.json") {
		t.Fatalf("Biome detected config = %q, want biome.json", text)
	}
	s.Press("id:settings.biome.mode")
	s.Press(`role:menuitemradio "Automatic"`)
	s.Press("id:settings.biome.organizeImports")
	s.Clear("id:settings.biome.glob")
	s.Type("id:settings.biome.glob", "{unclosed")
	s.WaitFor("id:settings.biome.validation", uiWait)
	if !s.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Apply remained enabled for invalid Biome glob")
	}
	s.Clear("id:settings.biome.glob")
	s.Type("id:settings.biome.glob", "src/**/*.{ts,tsx}")
	s.WaitForGone("id:settings.biome.validation", uiWait)
	s.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	got := w.effectiveJSFormattersPreferences(root)
	if got.Biome.Mode != workspace.JSFormatterAutomatic || !got.Biome.OrganizeImports || got.Biome.FileGlob != "src/**/*.{ts,tsx}" {
		t.Fatalf("Biome settings after OK = %+v", got.Biome)
	}
	if got.Prettier.Mode != workspace.JSFormatterManual || got.Oxfmt.Mode != workspace.JSFormatterAutomatic {
		t.Fatalf("updating Biome disturbed Prettier/oxfmt settings: %+v", got)
	}
}
