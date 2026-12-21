package workbench

import (
	"os"
	"path/filepath"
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

	// 1. Prettier: path, provider, run on save, enabled languages, Apply, Reset, Cancel, Reopen.
	s := openPage(prettierSettingsPage, "id:settings.prettier.provider")
	s.Type("id:settings.prettier.path", "node_modules/.bin/prettier")
	s.Press("id:settings.prettier.provider")
	s.Press(`role:option "Prettier"`)
	s.Press("id:settings.prettier.runOnSave")
	s.WaitFor("id:settings.prettier.lang.typescript", uiWait)
	s.Press("id:settings.prettier.lang.markdown")
	s.Press("id:settings.apply")
	if got := w.effectiveJSFormattersPreferences(root).Prettier; got.Mode != workspace.JSFormatterManual ||
		got.PackagePath != "node_modules/.bin/prettier" || !got.RunOnSave || !got.Prefer {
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

	// 2. oxfmt: provider, run on save, enabled languages, Cancel vs OK.
	s = openPage(oxfmtSettingsPage, "id:settings.oxfmt.provider")
	s.Press("id:settings.oxfmt.provider")
	s.Press(`role:option "oxfmt"`)
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if got := w.effectiveJSFormattersPreferences(root).Oxfmt; got.Mode != workspace.JSFormatterDisabled {
		t.Fatalf("Cancel persisted oxfmt settings: %+v", got)
	}
	s = openPage(oxfmtSettingsPage, "id:settings.oxfmt.provider")
	s.Press("id:settings.oxfmt.provider")
	s.Press(`role:option "oxfmt"`)
	s.Press("id:settings.oxfmt.runOnSave")
	s.WaitFor("id:settings.oxfmt.lang.javascript", uiWait)
	s.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	if got := w.effectiveJSFormattersPreferences(root).Oxfmt; got.Mode != workspace.JSFormatterAutomatic || !got.RunOnSave || !got.Prefer {
		t.Fatalf("oxfmt settings after OK = %+v", got)
	}

	// 3. Biome: provider, run on save, enabled languages, Apply & Reopen.
	s = openPage(biomeSettingsPage, "id:settings.biome.provider")
	s.Press("id:settings.biome.provider")
	s.Press(`role:option "Biome"`)
	s.Press("id:settings.biome.runOnSave")
	s.WaitFor("id:settings.biome.lang.json", uiWait)
	s.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	got := w.effectiveJSFormattersPreferences(root)
	if got.Biome.Mode != workspace.JSFormatterAutomatic || !got.Biome.RunOnSave || !got.Biome.Prefer {
		t.Fatalf("Biome settings after OK = %+v", got.Biome)
	}
	if got.Prettier.Mode != workspace.JSFormatterManual || got.Oxfmt.Mode != workspace.JSFormatterAutomatic {
		t.Fatalf("updating Biome disturbed Prettier/oxfmt settings: %+v", got)
	}
}
