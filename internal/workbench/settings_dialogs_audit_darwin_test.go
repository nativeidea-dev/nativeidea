//go:build darwin

package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func windowTitleContaining(t *testing.T, substr string) string {
	t.Helper()
	ordered, _ := inspectAppKitWindows(t)
	for _, w := range ordered {
		if !w.visible || w.title == "" {
			continue
		}
		if substr == "" || strings.Contains(w.title, substr) {
			return w.title
		}
	}
	return ""
}

func TestAuditSettingsDialogsAndWelcomeMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}
	outDir := os.Getenv("NATIVEIDEA_AUDIT_OUT_DIR")
	if outDir == "" {
		t.Skip("set NATIVEIDEA_AUDIT_OUT_DIR to capture audit screenshots")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}

	snap := func(t *testing.T, winTitle, file string) {
		t.Helper()
		time.Sleep(180 * time.Millisecond)
		captureWindowWithOverlaysPNG(t, winTitle, filepath.Join(outDir, file))
	}

	// 1. Welcome Screen (landing, recent projects, customize, New Project dialog)
	t.Run("welcome", func(t *testing.T) {
		fixture := t.TempDir()
		writeSearchFixture(t, fixture, "alpha-service/main.go", "package main\n")
		writeSearchFixture(t, fixture, "beta-web/package.json", "{}\n")

		var w *workbench
		app := nsgotest.StartApp(t, func(scope *core.Scope) {
			nsgo.SetMainView(scope, func(cx *core.Scope) core.Node {
				cx.SetLocale("zh-Hans")
				cx.ProvideStorage(t.Name(), 0)
				cx.Storage().Clear()
				registerWorkbenchFonts(cx)
				w = newWorkbench(cx)
				w.windowOwner = scope
				w.appVersion = "0.1.58"
				w.setAppearance(islandsDark)
				return w.view()
			})
		}, nsgotest.Size(960, 660), nsgotest.PendingAlerts())

		win := app.Surface("id:workbench")
		win.WaitFor("id:welcome-title", uiWait)
		title := windowTitleContaining(t, "NativeIDEA")
		snap(t, title, "welcome-screen.png")

		// Customize tab
		win.Press("id:welcome.customize")
		win.WaitFor("id:welcome-customize-page", uiWait)
		snap(t, title, "welcome-customize.png")

		// Recent projects view
		win.Post(func() {
			w.storeSetting(w.recent.Set([]string{
				filepath.Join(fixture, "alpha-service"),
				filepath.Join(fixture, "beta-web"),
			}))
		})
		win.Press("id:welcome.projects")
		win.WaitFor("id:recent.search", uiWait)
		snap(t, title, "welcome-recent.png")

		// New Project dialog from Welcome
		win.Press("id:file.newProject")
		win.WaitFor("id:new-project.generators", uiWait)
		snap(t, title, "new-project-dialog.png")
		win.Key("escape")
	})

	// 2. Workbench + Settings pages + Run Configurations + Go to Line
	t.Run("settings_and_dialogs", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "audit-proj")
		writeSearchFixture(t, root, "go.mod", "module audit\n\ngo 1.24\n")
		writeSearchFixture(t, root, "main.go", "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"hello\")\n}\n")
		writeSearchFixture(t, root, "app.py", "print('hello')\n")

		var w *workbench
		app := nsgotest.StartApp(t, func(scope *core.Scope) {
			nsgo.SetMainView(scope, func(cx *core.Scope) core.Node {
				cx.SetLocale("zh-Hans")
				cx.ProvideStorage(t.Name(), 0)
				cx.Storage().Clear()
				registerWorkbenchFonts(cx)
				w = newWorkbench(cx)
				w.windowOwner = scope
				w.appVersion = "0.1.58"
				w.setAppearance(islandsDark)
				openTrustedFixture(t, w, root)
				return w.view()
			})
		}, nsgotest.Size(1180, 760), nsgotest.PendingAlerts())

		mainWin := app.Surface("id:workbench")
		mainWin.WaitFor("id:folder-entries", uiWait)

		// Open Run/Debug Configurations dialog
		mainWin.Press("id:run.configurations")
		mainWin.WaitFor("id:run-chooser", uiWait)
		mainWin.Press("id:run-chooser.edit")
		mainWin.WaitFor("id:run-config-dialog", uiWait)
		snap(t, windowTitleContaining(t, "audit-proj"), "run-configurations-dialog.png")

		// Open + Add popup inside Run Configurations
		mainWin.Press("id:run-config.add")
		mainWin.WaitFor("id:run-config.add.popup", uiWait)
		snap(t, windowTitleContaining(t, "audit-proj"), "run-configurations-add-popup.png")
		mainWin.Key("escape")
		mainWin.WaitForGone("id:run-config.add.popup", uiWait)
		mainWin.Press("id:run-config.cancel")
		mainWin.WaitForGone("id:run-config-dialog", uiWait)

		// Open main.go and open Go to Line:Column dialog
		mainWin.Post(func() { w.openFile(w.project.Get().root, "main.go", true) })
		mainWin.WaitFor("id:goto-line.status", uiWait)
		mainWin.Post(func() { w.showGoToLine() })
		mainWin.WaitFor("id:goto-line", uiWait)
		snap(t, windowTitleContaining(t, "audit-proj"), "goto-line-dialog.png")
		mainWin.Key("escape")
		mainWin.WaitForGone("id:goto-line", uiWait)

		// Open Settings window on Appearance
		mainWin.Key("mod+,")
		settings := app.Surface("id:settings.window")
		settings.WaitFor("id:settings.appearance", uiWait)
		snap(t, "设置", "settings-appearance-header.png")

		pages := []struct {
			pageID string
			waitID string
			file   string
		}{
			{editorGeneralSettingsPage, "id:settings.editorGeneral.global", "settings-editor-general.png"},
			{editorFontPage, "id:settings.editorFont.global", "settings-editor-font.png"},
			{editorColorSchemeSettingsPage, "id:settings.editorColorScheme.import", "settings-editor-color-scheme.png"},
			{fileIconThemesPage, "id:settings.plugins.tab.installed", "settings-plugins.png"},
			{inspectionsSettingsPage, "id:settings.inspections.tree", "settings-inspections.png"},
			{projectTrustPage, "id:project-trust.add-location", "settings-security.png"},
			{gitSettingsPage, "id:settings.git.executable", "settings-git.png"},
			{githubSettingsPage, "id:settings.github.autoMarkViewed", "settings-github.png"},
			{mavenSettingsPage, "id:settings.maven.global", "settings-build-maven.png"},
			{languageServersSettingsPage, "id:settings.languageServers.addCustom", "settings-language-servers.png"},
			{goSettingsPage, "id:settings.go.global", "settings-go.png"},
			{pythonDependenciesSettingsPage, "id:settings.python.manageInterpreters", "settings-python.png"},
			{rustSettingsPage, "id:settings.rust.global", "settings-rust.png"},
			{terminalSettingsPage, "id:settings.terminal.environment", "settings-terminal.png"},
			{updatesSettingsPage, "id:settings.updates.checkNow", "settings-updates.png"},
			{keymapSettingsPage, "id:settings.keymap.search", "settings-keymap.png"},
		}
		for _, p := range pages {
			mainWin.Post(func() { w.showSettingsPage(p.pageID) })
			settings.WaitFor(p.waitID, uiWait)
			snap(t, "设置", p.file)
		}

		settings.Press("id:settings.cancel")
		waitSettingsWindowClosed(app)
	})
}

func TestLanguageServersCleanInstallMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}
	outPath := os.Getenv("NATIVEIDEA_LS_SCREENSHOT_OUT")
	if outPath == "" {
		t.Skip("set NATIVEIDEA_LS_SCREENSHOT_OUT to capture Language Servers screenshot")
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		t.Fatal(err)
	}

	root := filepath.Join(t.TempDir(), "ls-verify-proj")
	writeSearchFixture(t, root, "go.mod", "module verify\n\ngo 1.24\n")
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {}\n")
	writeSearchFixture(t, root, "app.py", "def greet() -> str:\n    return 'hi'\n")
	writeSearchFixture(t, root, "index.ts", "export const ok = true;\n")

	var w *workbench
	app := nsgotest.StartApp(t, func(scope *core.Scope) {
		nsgo.SetMainView(scope, func(cx *core.Scope) core.Node {
			cx.SetLocale("zh-Hans")
			cx.ProvideStorage(t.Name(), 0)
			cx.Storage().Clear()
			registerWorkbenchFonts(cx)
			w = newWorkbench(cx)
			w.windowOwner = scope
			w.appVersion = "0.1.58"
			w.setAppearance(islandsDark)
			openTrustedFixture(t, w, root)
			return w.view()
		})
	}, nsgotest.Size(1180, 760), nsgotest.PendingAlerts())

	mainWin := app.Surface("id:workbench")
	mainWin.WaitFor("id:folder-entries", uiWait)

	mainWin.Post(func() { w.showSettingsPage(languageServersSettingsPage) })
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.languageServers.intro", uiWait)
	settings.Press("id:settings.languageServers.row.basedpyright")
	settings.WaitFor("id:settings.languageServers.enable.basedpyright", uiWait)

	time.Sleep(200 * time.Millisecond)
	captureWindowWithOverlaysPNG(t, "设置", outPath)

	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
