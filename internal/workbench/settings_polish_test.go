package workbench

import (
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestGearMenuIconsUseUniformPrimaryIconRole(t *testing.T) {
	for _, tc := range []struct {
		name   string
		scheme appearanceSetting
		want   uint32
	}{
		{name: "dark", scheme: islandsDark, want: 0xced0d6},
		{name: "light", scheme: islandsLight, want: 0x6c707e},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")
			var w *workbench
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				cx.ProvideStorage(t.Name(), 0)
				cx.Storage().Clear()
				cx.SetLocale("zh-Hans")
				w = newWorkbench(cx)
				w.setAppearance(tc.scheme)
				openTrustedFixture(t, w, root)
				return w.view()
			}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1180, 760))

			app.WaitFor("id:appearance.menu", uiWait)
			app.Press("id:appearance.menu")
			runAnything := app.WaitFor("id:toolbar.runAnything.show", uiWait)
			projectStructure := app.WaitFor("id:toolbar.file.projectStructure", uiWait)
			settingsItem := app.WaitFor("id:toolbar.file.settings", uiWait)
			pluginsItem := app.WaitFor("id:toolbar.settings.plugins", uiWait)

			var drawsColor func(*nsgotest.View, core.Color) bool
			drawsColor = func(v *nsgotest.View, want core.Color) bool {
				for _, op := range v.Ops {
					if (op.Kind == core.DrawFillColor || op.Kind == core.DrawStrokeColor) && op.Color == want {
						return true
					}
				}
				for _, child := range v.Children {
					if drawsColor(child, want) {
						return true
					}
				}
				return false
			}

			wantColor := core.RGB(tc.want)
			for _, row := range []struct {
				name string
				view *nsgotest.View
			}{
				{"runAnything", runAnything},
				{"projectStructure", projectStructure},
				{"settings", settingsItem},
				{"plugins", pluginsItem},
			} {
				if !drawsColor(row.view, wantColor) {
					t.Fatalf("%s (%s): icon did not draw with uniform primary icon color %#x", tc.name, row.name, wantColor)
				}
				if tc.scheme == islandsDark && drawsColor(row.view, core.RGB(0x8c8f95)) {
					t.Fatalf("%s (%s): icon still drew with dim textMuted color 0x8c8f95", tc.name, row.name)
				}
			}
			app.Key("Escape")
		})
	}
}

func TestLanguagesAndFrameworksNoDuplicatePlaceholderAndHint(t *testing.T) {
	// 1. Check both en and zh-Hans locale catalogs directly for every fixed placeholder/hint pair.
	for _, lang := range []string{"en", "zh-Hans"} {
		tr := locales.In(lang)
		pairs := []struct {
			name, placeholder, hint string
		}{
			{"java.librarySources", tr.SettingsJavaLibrarySourcesPlaceholder(), tr.SettingsJavaLibrarySourcesHint()},
			{"dotnet.cliPath", tr.SettingsDotnetCLIPathPlaceholder(), tr.SettingsDotnetCLIPathHint()},
			{"js.packageManagerPath", tr.SettingsJSPackageManagerPathPlaceholder(), tr.SettingsJSPackageManagerPathHint()},
			{"rust.toolchainLocation", tr.SettingsRustToolchainLocationPlaceholder(), tr.SettingsRustToolchainLocationHint()},
			{"rust.stdlib", tr.SettingsRustStandardLibraryPlaceholder(), tr.SettingsRustStandardLibraryHint()},
			{"rust.analyzerPath", tr.SettingsRustAnalyzerPathPlaceholder(), tr.SettingsRustAnalyzerPathHint()},
			{"rust.features", tr.SettingsRustFeaturesPlaceholder(), tr.SettingsRustFeaturesHint()},
			{"zig.executable", tr.SettingsZigExecutablePlaceholder(), tr.SettingsZigExecutableHint()},
			{"zig.zlsPath", tr.SettingsZigZLSExecutablePlaceholder(), tr.SettingsZigZLSExecutableHint()},
			{"zig.stdlibPath", tr.SettingsZigStdlibPathPlaceholder(), tr.SettingsZigStdlibPathHint()},
			{"python.packages.installSpec", tr.SettingsPythonPackagesInstallPlaceholder(), tr.SettingsPythonPackagesInstallHint()},
		}
		for _, pair := range pairs {
			if strings.TrimSpace(pair.placeholder) == "" {
				t.Errorf("%s %s placeholder is empty", lang, pair.name)
			}
			if strings.TrimSpace(pair.hint) == "" {
				t.Errorf("%s %s hint is empty", lang, pair.name)
			}
			if strings.EqualFold(strings.TrimSpace(pair.placeholder), strings.TrimSpace(pair.hint)) {
				t.Errorf("%s %s placeholder duplicates hint: %q", lang, pair.name, pair.placeholder)
			}
		}
	}

	// 2. Mount the actual Languages & Frameworks Settings pages in zh-Hans and assert rendered placeholder != hint.
	root := t.TempDir()
	writeSearchFixture(t, root, "Main.java", "class Main {}\n")
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("zh-Hans")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1180, 760))
	app.WaitFor("id:folder-entries", uiWait)

	app.Post(func() { w.showSettingsPage(javaSettingsPage) })
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.java.librarySources", uiWait)

	checkInputVsHint := func(page, inputID, hintID string) {
		t.Helper()
		app.Post(func() { w.showSettingsPage(page) })
		input := settings.WaitFor("id:"+inputID, uiWait)
		hint := settings.WaitFor("id:"+hintID, uiWait)
		ph := strings.TrimSpace(input.Input.Placeholder)
		ht := strings.TrimSpace(hint.Text)
		if ph == "" || ht == "" {
			t.Fatalf("%s (%s/%s): expected non-empty placeholder %q and hint %q", page, inputID, hintID, ph, ht)
		}
		if ph == ht {
			t.Fatalf("%s (%s/%s): placeholder duplicates caption: %q", page, inputID, hintID, ph)
		}
	}

	checkInputVsHint(javaSettingsPage, "settings.java.librarySources", "settings.java.librarySources.hint")
	checkInputVsHint(dotnetSettingsPage, "settings.dotnet.cliPath", "settings.dotnet.cliPath.hint")
	checkInputVsHint(jsRuntimeSettingsPage, "settings.js.packageManagerPath", "settings.js.packageManagerPath.hint")
	checkInputVsHint(rustSettingsPage, "settings.rust.toolchainLocation", "settings.rust.toolchainLocation.hint")
	checkInputVsHint(rustSettingsPage, "settings.rust.stdlib", "settings.rust.stdlib.hint")
	checkInputVsHint(rustSettingsPage, "settings.rust.analyzerPath", "settings.rust.analyzerPath.hint")
	checkInputVsHint(rustSettingsPage, "settings.rust.features", "settings.rust.features.hint")
	checkInputVsHint(zigSettingsPage, "settings.zig.executable", "settings.zig.executable.hint")
	checkInputVsHint(zigSettingsPage, "settings.zig.zlsPath", "settings.zig.zlsPath.hint")
	checkInputVsHint(zigSettingsPage, "settings.zig.stdlibPath", "settings.zig.stdlibPath.hint")

	// Verify Agents / 智能体 does not appear in the sidebar or search results.
	if settings.Exists("role:treeitem 智能体") || settings.Exists("role:treeitem Agents") {
		t.Fatal("Agents / 智能体 should not appear in Settings sidebar")
	}
	settings.Type("id:settings.search", "智能体")
	if settings.Exists("role:treeitem 智能体") || settings.Exists("role:treeitem Agents") || settings.Exists("role:treeitem IDE MCP") {
		t.Fatal("searching 智能体 unexpectedly matched an Agents/MCP Settings page")
	}
	settings.Clear("id:settings.search")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// Opening stale mcpServerSettingsPage falls back cleanly to Appearance.
	app.Post(func() { w.showSettingsPage(mcpServerSettingsPage) })
	settings = app.Surface("id:settings.window")
	settings.WaitFor("id:settings.appearance", uiWait)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestTerminalFontSettingsUnifiedPicker(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1180, 760))
	app.WaitFor("id:folder-entries", uiWait)

	app.Post(func() { w.showSettingsPage(terminalSettingsPage) })
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.terminal", uiWait)

	const (
		useEditor = "id:settings.terminal.editorFont"
		fontInput = "id:settings.terminal.font"
		fontTog   = "id:settings.terminal.font.toggle"
		fontOpts  = "id:settings.terminal.font.options"
		monoCheck = "id:settings.terminal.mono"
		fbInput   = "id:settings.terminal.fallback"
		fbTog     = "id:settings.terminal.fallback.toggle"
		fbOpts    = "id:settings.terminal.fallback.options"
		sizeSpin  = "id:settings.terminal.fontSize >> role:spinbutton"
		preview   = "id:settings.terminal.fontPreview"
	)

	// By default Use editor font is checked, so Terminal font picker and mono toggle are disabled.
	if !settings.Find(useEditor).Props.Checked {
		t.Fatal("Use editor font should be checked by default")
	}
	if !settings.Find(fontInput).Props.Disabled {
		t.Fatal("Terminal font picker should be disabled while Use editor font is checked")
	}
	if settings.Exists(preview) {
		t.Fatal("Terminal font preview card should be removed")
	}

	// Uncheck Use editor font -> unified font picker becomes enabled and dropdown opens bounded.
	settings.Press(useEditor)
	settings.WaitUntil(uiWait, func() bool { return !settings.Find(fontInput).Props.Disabled })
	if !settings.Find(monoCheck).Props.Checked {
		t.Fatal("Show only monospaced fonts should be checked by default")
	}

	settings.Press(fontTog)
	optsNode := settings.WaitFor(fontOpts, uiWait)
	if h := optsNode.Bounds().Size.Height; h <= 0 || h > 250 {
		t.Fatalf("terminal font dropdown height = %.1f, want bounded in (0, 250]", h)
	}
	settings.Press(fontOpts + ` >> role:option "JetBrains Mono"`)
	settings.WaitForGone(fontOpts, uiWait)

	// Select a fallback font via the unified fallback picker as well.
	settings.Press(fbTog)
	fbNode := settings.WaitFor(fbOpts, uiWait)
	if h := fbNode.Bounds().Size.Height; h <= 0 || h > 250 {
		t.Fatalf("terminal fallback font dropdown height = %.1f, want bounded in (0, 250]", h)
	}
	settings.Press(fbOpts + ` >> role:option "JetBrains Mono"`)
	settings.WaitForGone(fbOpts, uiWait)

	// Change font size and uncheck mono filter, then Apply & OK.
	settings.Press(monoCheck)
	settings.Clear(sizeSpin)
	settings.Type(sizeSpin, "15")
	settings.Key("Enter")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	saved := w.terminalPreferences.Get()
	if saved.UseEditorFont || saved.FontFamily == "" || saved.FontFallback == "" || saved.FontSize != 15 || !saved.FontProportional {
		t.Fatalf("terminal font preferences did not persist: %+v", saved)
	}

	// Reopen and verify values restored cleanly.
	app.Post(func() { w.showSettingsPage(terminalSettingsPage) })
	settings = app.Surface("id:settings.window")
	settings.WaitFor(fontInput, uiWait)
	if settings.Find(useEditor).Props.Checked || settings.Find(fontInput).Text != saved.FontFamily || settings.Find(fbInput).Text != saved.FontFallback || settings.Find(monoCheck).Props.Checked {
		t.Fatalf("reopened terminal font settings did not match persisted values: %+v", saved)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
