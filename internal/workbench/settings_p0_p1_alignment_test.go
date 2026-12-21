package workbench

import (
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestSettingsP0TerminalAlignment(t *testing.T) {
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
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1180, 780))
	app.WaitFor("id:folder-entries", uiWait)

	app.Post(func() { w.showSettingsPage(terminalSettingsPage) })
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.terminal", uiWait)

	const prefix = "id:settings.terminal."

	// 1. Removed sections/cards are absent.
	for _, removed := range []string{prefix + "columns", prefix + "rows", prefix + "fontPreview"} {
		if settings.Exists(removed) {
			t.Fatalf("removed terminal control %s should not render", removed)
		}
	}

	// 2. Scope toggle in header displays .nativeidea/settings.toml note and does not mark Apply dirty.
	settings.Press(prefix + "project")
	settings.WaitFor(prefix+"scopeNote >> text:.nativeidea/settings.toml", uiWait)
	if !settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("toggling terminal scope alone should not enable Apply")
	}
	settings.Press(prefix + "global")
	settings.WaitForGone(prefix+"scopeNote", uiWait)

	// 3. Environment variables 2-column table: empty -> add -> edit -> add -> remove -> empty.
	settings.WaitFor(prefix+"environment.empty", uiWait)
	settings.Press(prefix + "environment.add")
	settings.WaitFor(prefix+"environment.row.0.name", uiWait)
	settings.Type(prefix+"environment.row.0.name", "FOO")
	settings.Type(prefix+"environment.row.0.value", "bar")
	settings.Press(prefix + "environment.add")
	settings.WaitFor(prefix+"environment.row.1.name", uiWait)
	settings.Type(prefix+"environment.row.1.name", "BAZ")
	settings.Type(prefix+"environment.row.1.value", "qux")
	settings.Press(prefix + "environment.remove")
	settings.WaitForGone(prefix+"environment.row.1.name", uiWait)

	// 4. Font section: Use editor font mirrors editor font/size; link navigates to Editor > Font.
	if !settings.Find(prefix + "editorFont").Props.Checked {
		t.Fatal("Use editor font should default to checked")
	}
	if got := settings.Find(prefix + "fontSize >> role:spinbutton").Text; got != "13" {
		t.Fatalf("mirrored editor font size = %q, want 13", got)
	}
	settings.Press(prefix + "editorFontLink")
	settings.WaitFor("id:settings.editorFont.global", uiWait)
	app.Post(func() { w.showSettingsPage(terminalSettingsPage) })
	settings.WaitFor("id:settings.terminal", uiWait)

	// 5. Application Settings: Shell path controls, OSC 52 default ON, macOS Option-as-Meta, FPS options, keybindings link.
	settings.WaitFor(prefix+"shell", uiWait)
	settings.WaitFor(prefix+"shell.menu", uiWait)
	settings.WaitFor(prefix+"shell.browse", uiWait)
	if !settings.Find(prefix + "osc52Clipboard").Props.Checked {
		t.Fatal("OSC 52 clipboard should default to checked")
	}
	if !settings.Exists(prefix + "optionAsMeta") {
		t.Fatal("Use Option as Meta key should render on macOS")
	}
	settings.Press(prefix + "maxFps")
	for _, opt := range []string{"Unlimited", "60 FPS", "30 FPS", "15 FPS", "10 FPS", "5 FPS"} {
		settings.WaitFor(prefix+`maxFps.options >> role:option "`+opt+`"`, uiWait)
	}
	settings.Press(prefix + `maxFps.options >> role:option "15 FPS"`)
	settings.Press("id:settings.apply")
	if got := w.terminalPreferences.Get().MaxFPS; got != 15 {
		t.Fatalf("applied MaxFPS = %d, want 15", got)
	}

	// Configure terminal keybindings jumps to Keymap with "Terminal" filter.
	settings.Press(prefix + "keybindingsLink")
	settings.WaitFor("id:settings.keymap", uiWait)
	if got := settings.Find("id:settings.search").Text; got != "Terminal" {
		t.Fatalf("Keymap search filter after Configure terminal keybindings = %q, want Terminal", got)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// 6. On non-macOS (Linux), Use Option as Meta key must be hidden.
	var lw *workbench
	linuxApp := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name()+".linux", 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		lw = newWorkbench(cx)
		openTrustedFixture(t, lw, root)
		return lw.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))
	linuxApp.WaitFor("id:folder-entries", uiWait)
	linuxApp.Post(func() { lw.showSettingsPage(terminalSettingsPage) })
	linuxApp.WaitFor("id:settings.terminal", uiWait)
	if linuxApp.Exists(prefix + "optionAsMeta") {
		t.Fatal("Use Option as Meta key should be hidden on Linux")
	}
	linuxApp.Press("id:settings.cancel")
	linuxApp.WaitForGone("id:settings.dialog", uiWait)
}

func TestSettingsP1TreeGroupOverviewAndBreadcrumbs(t *testing.T) {
	en := locales.In("en")
	zh := locales.In("zh-Hans")

	// 1. Editor > File Types stays visible when hasProject == false.
	noProjSections := settingsSections(en, "", false, fileIconThemeSettings{}, actionCatalog{})
	if findSettingsTreeItem(noProjSections, fileTypesSettingsPage) == nil {
		t.Fatal("Editor > File Types must remain visible when no project is open")
	}

	// 2. Version Control > Log is positioned after Issue Navigation and before Shelf.
	enSections := settingsSections(en, "", true, fileIconThemeSettings{}, actionCatalog{})
	vcs := findSettingsTreeItem(enSections, "version-control")
	if vcs == nil {
		t.Fatal("Version Control section missing")
	}
	vcsIDs := make([]string, len(vcs.Children))
	for i, c := range vcs.Children {
		vcsIDs[i] = c.ID
	}
	issueIdx := slices.Index(vcsIDs, issueNavigationPage)
	logIdx := slices.Index(vcsIDs, vcsLogSettingsPage)
	shelfIdx := slices.Index(vcsIDs, shelfSettingsPage)
	if issueIdx < 0 || logIdx < 0 || shelfIdx < 0 || !(issueIdx < logIdx && logIdx < shelfIdx) {
		t.Fatalf("Version Control children order = %v; want Issue Navigation < Log < Shelf", vcsIDs)
	}

	// 3. Editor > Code Style has no General / Formatter child tree nodes.
	codeStyleNode := findSettingsTreeItem(enSections, codeStyleSettingsPage)
	if codeStyleNode == nil {
		t.Fatal("Editor > Code Style missing")
	}
	if findSettingsTreeItem(codeStyleNode.Children, codeStyleGeneralPage) != nil ||
		findSettingsTreeItem(codeStyleNode.Children, codeStyleFormatterPage) != nil {
		t.Fatalf("Code Style should not expose General/Formatter child tree nodes: %#v", codeStyleNode.Children)
	}

	// 4. zh-Hans tree labels: 粘滞行, 格式化工具, 搁置.
	zhSections := settingsSections(zh, "", true, fileIconThemeSettings{}, actionCatalog{})
	for id, want := range map[string]string{
		stickySettingsPage: "粘滞行",
		shelfSettingsPage:  "搁置",
	} {
		item := findSettingsTreeItem(zhSections, id)
		if item == nil || item.Label != want {
			t.Fatalf("zh-Hans label for %s = %#v, want %q", id, item, want)
		}
	}
	if got := zh.SettingsCodeStyleFormatter(); got != "格式化工具" {
		t.Fatalf("zh-Hans Formatter label = %q, want 格式化工具", got)
	}

	// 5. Group overview page & clickable parent breadcrumbs in UI.
	root := t.TempDir()
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 760))
	app.WaitFor("id:folder-entries", uiWait)

	app.Post(func() { w.showSettingsPage("tools") })
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.group.tools", uiWait)
	settings.Press("id:settings.group.link." + terminalSettingsPage)
	settings.WaitFor("id:settings.terminal", uiWait)

	// Clicking parent breadcrumb "Tools" navigates back to the Tools group overview.
	settings.Press("id:settings.breadcrumb.parent.tools")
	settings.WaitFor("id:settings.group.tools", uiWait)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestSettingsP1RemoteDevelopmentAlignment(t *testing.T) {
	root := t.TempDir()
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1020, 720))
	app.WaitFor("id:folder-entries", uiWait)

	// Attach a non-nil remote handle to simulate a remote project window.
	app.Post(func() {
		if tree := w.project.Get(); tree != nil {
			tree.remote = &remoteProjectSession{}
		}
		w.showSettingsPage(remoteDevelopmentSettingsPage)
	})
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:tools.remoteDevelopment", uiWait)
	if settings.Find("id:settings.remoteDevelopment.idleTimeout").Props.Disabled {
		t.Fatal("idle timeout should be enabled in a remote project window")
	}
	settings.Press("id:settings.remoteDevelopment.idleTimeout")
	settings.Press("id:settings.remoteDevelopment.idleTimeout.options >> role:option Never")
	settings.Press("id:settings.apply")
	if got := w.remoteDevelopment.Get().IdleTimeoutMinutes; got != 0 {
		t.Fatalf("applied remote idle timeout = %d, want 0 (Never)", got)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.Post(func() {
		if tree := w.project.Get(); tree != nil {
			tree.remote = nil
		}
	})
	app.Settle()
}

func TestSettingsP1ColorSchemeAlignment(t *testing.T) {
	enSections := settingsSections(locales.In("en"), "", true, fileIconThemeSettings{}, actionCatalog{})
	cs := findSettingsTreeItem(enSections, editorColorSchemeSettingsPage)
	if cs == nil {
		t.Fatal("Editor > Color Scheme missing")
	}
	for _, id := range []string{
		editorColorSchemeDebuggerPage,
		editorColorSchemeConsoleColorsPage,
		editorColorSchemeGitPage,
		editorColorSchemeDiffMergePage,
	} {
		if findSettingsTreeItem(cs.Children, id) == nil {
			t.Fatalf("Color Scheme subpage %s missing from tree", id)
		}
	}

	root := t.TempDir()
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1180, 780))
	app.WaitFor("id:folder-entries", uiWait)

	// 1. Subpage breadcrumb displays subpage name.
	app.Post(func() { w.showSettingsPage(editorColorSchemeDebuggerPage) })
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.editorColorScheme", uiWait)
	settings.WaitFor("id:settings.editorColorScheme >> text:Debugger >> nth=0", uiWait)

	// 2. Language Defaults 4 highlight toggles + dependent Rainbow angle brackets + Apply persistence.
	app.Post(func() { w.showSettingsPage(editorColorSchemeLanguageDefaultsPage) })
	settings.WaitFor("id:settings.editorColorScheme.languageDefaultsOptions", uiWait)
	if !settings.Find("id:settings.editorColorScheme.dimInactiveCode").Props.Checked {
		t.Fatal("Dim inactive preprocessor code should default to checked")
	}
	if !settings.Find("id:settings.editorColorScheme.rainbowAngleBrackets").Props.Disabled {
		t.Fatal("Angle brackets and tags should be disabled while Rainbow brackets is unchecked")
	}
	settings.Press("id:settings.editorColorScheme.semanticHighlighting")
	settings.Press("id:settings.editorColorScheme.rainbowBrackets")
	settings.WaitUntil(uiWait, func() bool {
		return !settings.Find("id:settings.editorColorScheme.rainbowAngleBrackets").Props.Disabled
	})
	settings.Press("id:settings.editorColorScheme.rainbowAngleBrackets")
	settings.Press("id:settings.apply")
	gotHL := w.editorHighlightPreferences.Get()
	if !gotHL.SemanticHighlighting || !gotHL.RainbowBrackets || !gotHL.RainbowAngleBrackets {
		t.Fatalf("highlight preferences did not persist: %+v", gotHL)
	}

	// 3. Built-in scheme supports attribute browsing and overriding, while Delete remains disabled.
	settings.WaitFor("id:settings.editorColorScheme.attributes", uiWait)
	if !settings.Find("id:settings.editorColorScheme.delete").Props.Disabled {
		t.Fatal("Delete button should stay disabled for built-in color schemes")
	}
	settings.Press("id:settings.editorColorScheme.bold")
	if settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("editing a built-in color scheme attribute should enable Apply")
	}
	settings.Press("id:settings.apply")
	if len(w.customEditorColorSchemes.Get()) == 0 {
		t.Fatal("built-in color scheme override was not persisted")
	}
	settings.Press("id:settings.editorColorScheme.reset")
	settings.Press("id:settings.apply")
	if len(w.customEditorColorSchemes.Get()) != 0 {
		t.Fatalf("Restore Defaults did not clear built-in color scheme override: %+v", w.customEditorColorSchemes.Get())
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestSettingsP1CodeStyleAlignment(t *testing.T) {
	// Verify UseRegexp checkbox semantics in formatterMarkersDisable.
	prefs := defaultCodeStylePreferences().Formatter
	prefs.OffTag = `format:(off|stop)`
	prefs.OnTag = `format:(on|start)`
	prefs.TagsRegexp = ""
	prefs.UseRegexp = false
	if formatterMarkersDisable("// format:off\nfunc f() {}\n", prefs) {
		t.Fatal("literal marker mode should not treat OffTag as a regular expression")
	}
	prefs.UseRegexp = true
	if !formatterMarkersDisable("// format:off\nfunc f() {}\n", prefs) {
		t.Fatal("regexp marker mode should match OffTag regular expression")
	}
	if formatterMarkersDisable("// format:off\nfunc f() {}\n// format:start\n", prefs) {
		t.Fatal("regexp marker mode should re-enable formatting on OnTag match")
	}

	root := t.TempDir()
	writeSearchFixture(t, root, "app.ts", "export const x = 1;\n")
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1180, 780))
	app.WaitFor("id:folder-entries", uiWait)

	// 1. Code Style root page: Scheme, Copy to Project, General/Formatter tabs, GlobListEditor, UseRegexp, Plugin Formatters.
	app.Post(func() { w.showSettingsPage(codeStyleSettingsPage) })
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.codeStyle.scheme", uiWait)
	settings.WaitFor("id:settings.codeStyle.copyScheme", uiWait)
	settings.WaitFor("id:settings.codeStyle.general", uiWait)

	settings.Press("id:settings.codeStyle.tab.formatter")
	settings.WaitFor("id:settings.codeStyle.formatter", uiWait)
	settings.WaitFor("id:settings.codeStyle.formatter.pluginFormatters", uiWait)
	settings.Type("id:settings.codeStyle.formatter.doNotFormat.input", "**/generated/**")
	settings.Press("id:settings.codeStyle.formatter.doNotFormat.add")
	settings.WaitFor("id:settings.codeStyle.formatter.doNotFormat.item.0", uiWait)
	settings.Press("id:settings.codeStyle.formatter.useRegexp")
	settings.Press("id:settings.apply")
	saved := w.codeStylePreferences.Get()
	if saved.Formatter.DoNotFormat != "**/generated/**" || !saved.Formatter.UseRegexp {
		t.Fatalf("Formatter tab preferences did not persist: %+v", saved.Formatter)
	}

	// 2. TypeScript Code Style Imports section.
	app.Post(func() { w.showSettingsPage(codeStyleLanguagePage("typescript")) })
	settings.WaitFor("id:settings.codeStyle.typescript.importPaths", uiWait)
	settings.Press("id:settings.codeStyle.typescript.importPaths")
	settings.Press(`id:settings.codeStyle.typescript.importPaths.options >> role:option "Relative"`)
	settings.Press("id:settings.codeStyle.typescript.importPathEnding")
	settings.Press(`id:settings.codeStyle.typescript.importPathEnding.options >> role:option ".js"`)
	settings.Type("id:settings.codeStyle.typescript.doNotAutoImport.input", "**/internal/**")
	settings.Press("id:settings.codeStyle.typescript.doNotAutoImport.add")
	settings.WaitFor("id:settings.codeStyle.typescript.doNotAutoImport.item.0", uiWait)
	settings.Press("id:settings.apply")
	tsSaved := w.codeStylePreferences.Get().TypeScriptStyle
	if tsSaved.ImportModuleSpecifier != "relative" || tsSaved.ImportModuleSpecifierEnding != "js" || tsSaved.AutoImportFileExclude != "**/internal/**" {
		t.Fatalf("TypeScript Imports preferences did not persist: %+v", tsSaved)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestSettingsP1SyncAndUpdatesAlignment(t *testing.T) {
	root := t.TempDir()
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 760))
	app.WaitFor("id:folder-entries", uiWait)

	// 1. Settings Sync: removed controls absent, single auto checkbox, Sync Now hints & apply guard.
	app.Post(func() { w.showSettingsPage(settingsSyncPage) })
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.sync", uiWait)
	for _, removed := range []string{
		"id:settings.sync.enabled",
		"id:settings.sync.branch",
		"id:settings.sync.push",
		"id:settings.sync.pull",
		"id:settings.sync.statusCard",
	} {
		if settings.Exists(removed) {
			t.Fatalf("removed Settings Sync control %s should not render", removed)
		}
	}
	if !settings.Find("id:settings.sync.syncNow").Props.Disabled {
		t.Fatal("Sync Now should be disabled when repository URL is empty")
	}
	if got := settings.Find("id:settings.sync.syncHint").Text; !strings.Contains(got, "repository URL") {
		t.Fatalf("empty-URL Sync Now hint = %q, want repository URL hint", got)
	}
	settings.Type("id:settings.sync.repoUrl", "https://example.com/settings.git")
	settings.WaitUntil(uiWait, func() bool {
		return strings.Contains(settings.Find("id:settings.sync.syncHint").Text, "Apply")
	})
	if !settings.Find("id:settings.sync.syncNow").Props.Disabled {
		t.Fatal("Sync Now should remain disabled before Apply")
	}
	settings.Press("id:settings.sync.auto")
	settings.Press("id:settings.apply")
	settings.WaitUntil(uiWait, func() bool {
		return !settings.Find("id:settings.sync.syncNow").Props.Disabled
	})
	cfg := w.settingsSyncConfig.Get()
	if !cfg.AutoSyncStart || !cfg.AutoSyncChange {
		t.Fatalf("single Sync automatically toggle did not enable both flags: %+v", cfg)
	}

	// 2. Updates: Update channel appears above Update source, Beta option absent.
	app.Post(func() { w.showSettingsPage(updatesSettingsPage) })
	settings.WaitFor("id:settings.updates.channel", uiWait)
	channelY := settings.Find("id:settings.updates.channel").Bounds().Origin.Y
	sourceY := settings.Find("id:settings.updates.source").Bounds().Origin.Y
	if channelY >= sourceY {
		t.Fatalf("Update channel (Y=%.1f) should appear above Update source (Y=%.1f)", channelY, sourceY)
	}
	settings.Press("id:settings.updates.channel")
	settings.WaitFor("id:settings.updates.channel.options >> role:option Stable", uiWait)
	settings.WaitFor("id:settings.updates.channel.options >> role:option Nightly", uiWait)
	if settings.Exists("id:settings.updates.channel.options >> role:option Beta") {
		t.Fatal("Beta channel option should not appear in Updates channel picker")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
