package workbench

import (
	"testing"

	"github.com/nativeidea-dev/nativeidea/internal/filetypes"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestSettingsBreadcrumbsFullLanguageGridAndLocalization(t *testing.T) {
	catalog := settingsLanguageCatalog()
	if len(catalog) < 90 {
		t.Fatalf("settingsLanguageCatalog() has %d languages, expected >= 90", len(catalog))
	}
	wantIDs := []string{
		"dotenv", "arduino", "asciidoc", "astro", "axaml", "bat", "blade",
		"c", "csharp", "cpp", "clojure", "cmake", "css", "d", "dart",
		"django-html", "dockerfile", "elixir", "erb", "erlang", "fsharp", "fsharp.signature",
		"freemarker", "gdscript", "gherkin", "gitattributes", "go", "go.mod", "gotmpl", "go.work",
		"godot-resource", "gdshader", "python", "rust", "typescript", "zig",
	}
	have := make(map[string]bool, len(catalog))
	for _, lang := range catalog {
		have[lang.ID] = true
		if lang.ID == "plaintext" || lang.ID == "log" || lang.ID == "diff" {
			t.Fatalf("unexpected excluded language %q in settingsLanguageCatalog()", lang.ID)
		}
	}
	for _, id := range wantIDs {
		if !have[id] {
			t.Fatalf("missing expected language %q in settingsLanguageCatalog()", id)
		}
	}
	zh := locales.In("zh-Hans")
	if got := settingsLanguageLabel(zh, catalogLanguageByID(catalog, "go.mod")); got != "Go 模块" {
		t.Fatalf("zh-Hans go.mod label = %q, want Go 模块", got)
	}
	if got := settingsLanguageLabel(zh, catalogLanguageByID(catalog, "gotmpl")); got != "Go 模板" {
		t.Fatalf("zh-Hans gotmpl label = %q, want Go 模板", got)
	}

	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {}\n")
	app := startLocalProject(t, root)
	settings := openSettingsPage(t, app, "Breadcrumbs")
	const page = "id:settings.breadcrumbs"
	for _, id := range []string{"dotenv", "arduino", "fsharp.signature", "go", "go.mod", "gotmpl", "python", "rust", "zig"} {
		cb := settings.Find(page + ".language." + id)
		if !cb.Props.Checked {
			t.Fatalf("language %q should be checked by default", id)
		}
	}
	// Toggle a non-Go/non-Markdown language and verify Cancel discards it.
	settings.Press(page + ".language.python")
	if settings.Find(page + ".language.python").Props.Checked {
		t.Fatal("python should be unchecked after toggle")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsPage(t, app, "Breadcrumbs")
	if !settings.Find(page + ".language.python").Props.Checked {
		t.Fatal("Cancel did not discard python breadcrumb toggle")
	}
	// Toggle python and rust, Apply, reopen, verify persisted.
	settings.Press(page + ".language.python")
	settings.Press(page + ".language.rust")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = openSettingsPage(t, app, "Breadcrumbs")
	if settings.Find(page + ".language.python").Props.Checked {
		t.Fatal("python breadcrumb toggle did not persist")
	}
	if settings.Find(page + ".language.rust").Props.Checked {
		t.Fatal("rust breadcrumb toggle did not persist")
	}
	if !settings.Find(page + ".language.go").Props.Checked {
		t.Fatal("go breadcrumb toggle should remain checked")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	var prefs breadcrumbPreferences
	if !prefs.shows("python") || !prefs.shows("go") || !prefs.shows("markdown") || prefs.shows("plaintext") {
		t.Fatalf("unexpected default breadcrumbPreferences.shows behavior")
	}
	prefs.setLanguageEnabled("python", false)
	if prefs.shows("python") {
		t.Fatal("python should not show breadcrumbs after disabling")
	}
}

func catalogLanguageByID(list []filetypes.Language, id string) filetypes.Language {
	for _, l := range list {
		if l.ID == id {
			return l
		}
	}
	return filetypes.Language{}
}

func TestSettingsControlsParityAcrossPages(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {}\n")
	app := startLocalProject(t, root)

	// 1. Editor > General > Inline Completion
	settings := openSettingsPage(t, app, "Inline Completion")
	if !settings.Find("id:settings.inlineCompletion.enabled").Props.Checked {
		t.Fatal("inline completion should be enabled by default")
	}
	settings.Press("id:settings.inlineCompletion.onlyOnPause")
	settings.Press("id:settings.inlineCompletion.language.python")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	settings = openSettingsPage(t, app, "Inline Completion")
	if !settings.Find("id:settings.inlineCompletion.onlyOnPause").Props.Checked {
		t.Fatal("inline completion onlyOnPause did not persist")
	}
	if settings.Find("id:settings.inlineCompletion.language.python").Props.Checked {
		t.Fatal("inline completion per-language toggle did not persist")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// 2. Editor > General new controls
	settings = openSettingsSearchResult(t, app, "Soft-wrap files", "General")
	if !settings.Find("id:settings.editorGeneral.softWrapIndent").Props.Checked {
		t.Fatal("softWrapIndent should be checked by default")
	}
	if !settings.Find("id:settings.editorGeneral.highlightModifiedLines").Props.Checked {
		t.Fatal("highlightModifiedLines should be checked by default")
	}
	if !settings.Find("id:settings.editorGeneral.highlightModifiedLinesInScrollbar").Props.Checked {
		t.Fatal("highlightModifiedLinesInScrollbar should be checked by default")
	}
	settings.Find("id:settings.editorGeneral.maxCodeInsightFileSizeMb")
	settings.Press("id:settings.editorGeneral.softWrapIndent")
	settings.Press("id:settings.editorGeneral.highlightModifiedLines")
	if !settings.Find("id:settings.editorGeneral.highlightModifiedLinesInScrollbar").Props.Disabled {
		t.Fatal("highlightModifiedLinesInScrollbar should disable when highlightModifiedLines is off")
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	settings = openSettingsSearchResult(t, app, "Soft-wrap files", "General")
	if settings.Find("id:settings.editorGeneral.softWrapIndent").Props.Checked {
		t.Fatal("softWrapIndent change did not persist")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// 3. Editor > General > Appearance (Rainbow indent guides -> Fill indent levels)
	settings = openSettingsSearchResult(t, app, "Show indent guides", "Appearance")
	if !settings.Find("id:settings.editorAppearance.rainbowGuidesFill").Props.Disabled {
		t.Fatal("rainbowGuidesFill should be disabled while rainbowGuides is off")
	}
	settings.Press("id:settings.editorAppearance.rainbowGuides")
	if settings.Find("id:settings.editorAppearance.rainbowGuidesFill").Props.Disabled {
		t.Fatal("rainbowGuidesFill should enable when rainbowGuides is on")
	}
	settings.Press("id:settings.editorAppearance.rainbowGuidesFill")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	settings = openSettingsSearchResult(t, app, "Show indent guides", "Appearance")
	if !settings.Find("id:settings.editorAppearance.rainbowGuidesFill").Props.Checked {
		t.Fatal("rainbowGuidesFill did not persist")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// 4. Editor > General > Smart Keys (Line Copy and Paste + Cycle Identifier Case)
	settings = openSettingsPage(t, app, "Smart Keys")
	settings.Find("id:settings.smartKeys.linePasteMode")
	settings.Press("id:settings.smartKeys.noCopyLine")
	if !settings.Find("id:settings.smartKeys.noSelectCopiedLine").Props.Disabled {
		t.Fatal("noSelectCopiedLine should disable when noCopyLine is checked")
	}
	settings.Press("id:settings.smartKeys.cycleKebab")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	settings = openSettingsPage(t, app, "Smart Keys")
	if !settings.Find("id:settings.smartKeys.noCopyLine").Props.Checked || settings.Find("id:settings.smartKeys.cycleKebab").Props.Checked {
		t.Fatal("Smart Keys new controls did not persist")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// 5. Editor > Code Editing (Show diagnostic source and code on hover)
	settings = openSettingsPage(t, app, "Code Editing")
	if !settings.Find("id:settings.code-editing.diagnosticSource").Props.Checked {
		t.Fatal("diagnosticSource should be checked by default")
	}
	settings.Press("id:settings.code-editing.diagnosticSource")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	settings = openSettingsPage(t, app, "Code Editing")
	if settings.Find("id:settings.code-editing.diagnosticSource").Props.Checked {
		t.Fatal("diagnosticSource did not persist")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// 6. Appearance & Behavior > Appearance & Settings Sync
	settings = openSettingsSearchResult(t, app, "Theme", "Appearance")
	settings.Find("id:settings.appearance.editorScheme")
	settings.Find("id:settings.appearance.projectColorStrength")
	settings.Find("id:settings.appearance.ideAntialiasing")
	settings.Find("id:settings.appearance.editorAntialiasing")
	settings.Press("id:settings.appearance.dndWithAltOnly")
	settings.Press("id:settings.appearance.toggleToolWindowsOnShortcut")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = openSettingsPage(t, app, "Settings Sync")
	for _, id := range []string{"appearance", "editor", "keymaps", "templates", "macros", "ui", "plugins", "other"} {
		if !settings.Find("id:settings.sync." + id).Props.Checked {
			t.Fatalf("settings.sync.%s should be checked by default", id)
		}
	}
	settings.Press("id:settings.sync.macros")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	settings = openSettingsPage(t, app, "Settings Sync")
	if settings.Find("id:settings.sync.macros").Props.Checked {
		t.Fatal("settings.sync.macros did not persist")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// 7. Version Control: Log, Directory Mappings, Commit, Git, Subversion
	settings = openSettingsSearchResult(t, app, "Show tag names", "Log")
	settings.Press("id:settings.vcsLog.compactRefs")
	settings.Press("id:settings.vcsLog.showHash")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	settings = openSettingsSearchResult(t, app, "Show tag names", "Log")
	if !settings.Find("id:settings.vcsLog.compactRefs").Props.Checked || settings.Find("id:settings.vcsLog.showHash").Props.Checked {
		t.Fatal("VCS Log settings did not persist")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsPage(t, app, "Directory Mappings")
	settings.Find("id:settings.vcsMappings.add")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsPage(t, app, "Commit")
	for _, id := range []string{"cleanup", "fixOnCommit", "reformat", "optimizeImports"} {
		settings.Find("id:settings.commit." + id)
	}
	settings.Press("id:settings.commit.reformat")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "Path to Git executable", "Git")
	for _, id := range []string{"inlineBlame", "inlineBlameClickable", "syncBranchOps", "cliStatus", "addCherryPickOrigin", "autoUpdatePushReject", "incomingCheck", "incomingCheckInterval"} {
		settings.Find("id:settings.git." + id)
	}
	settings.Press("id:settings.git.inlineBlame")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = openSettingsPage(t, app, "Subversion")
	settings.Press("id:settings.svn.useCustomConfigDir")
	settings.Find("id:settings.svn.configDir")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	// 8. Build, Execution, Deployment: Compiler, Toolchains, CMake, Maven
	settings = openSettingsPage(t, app, "Compiler")
	settings.Press("id:settings.compiler.xcodeIndexBuild")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = openSettingsPage(t, app, "Toolchains")
	settings.Press("id:settings.toolchains.add")
	settings.Find("id:settings.toolchains.cCompiler")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = openSettingsPage(t, app, "CMake")
	settings.Find("id:settings.cmake.enabled")
	settings.Find("id:settings.cmake.toolchain")
	settings.Find("id:settings.cmake.usePresets")
	settings.Press("id:settings.cmake.usePresets")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = openSettingsPage(t, app, "Maven")
	settings.Find("id:settings.maven.downloadSources")
	settings.Find("id:settings.maven.delegateBuild")
	settings.Find("id:settings.maven.runTestsUsing")
	settings.Press("id:settings.maven.downloadSources")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	// 9. Languages & Frameworks: Markdown, Java, Python Testing/Profiler, PHP, Rust
	settings = openSettingsPage(t, app, "Markdown")
	settings.Find("id:settings.markdown.softLineBreaks")
	settings.Find("id:settings.markdown.mdxExecution")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "Language level", "Java")
	settings.Find("id:settings.java.languageLevel")
	settings.Find("id:settings.java.shareJdtls")
	settings.Find("id:settings.java.lspJdk")
	settings.Find("id:settings.java.jvmOptions")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "Default test runner", "Testing")
	settings.Find("id:settings.python.testRunner")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "cProfile", "Profiler")
	settings.Find("id:settings.python.profiler")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "PHP language level", "PHP")
	settings.Find("id:settings.php.includePaths")
	settings.Find("id:settings.php.additionalStubs")
	settings.Find("id:settings.php.phpstanConfig")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "rustfmt", "Rust")
	settings.Find("id:settings.rust.rustfmtArgs")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// 10. Tools: Terminal, Download Mirrors, Remote Development
	settings = openSettingsSearchResult(t, app, "Shell path", "Terminal")
	for _, id := range []string{"lineHeight", "columnWidth", "appTitleAsTabName", "osc52Clipboard", "rightClickPaste", "runCommandsUsingIde", "maxFps", "keybindingsLink"} {
		settings.Find("id:settings.terminal." + id)
	}
	settings.Press("id:settings.terminal.osc52Clipboard")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = openSettingsPage(t, app, "Download Mirrors")
	settings.Press("id:settings.downloadMirrors.configuredRegistriesOnly")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = openSettingsPage(t, app, "Remote Development")
	settings.Find("id:settings.remoteDevelopment.closeWindowAction")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
