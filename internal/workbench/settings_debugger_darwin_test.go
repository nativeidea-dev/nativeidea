//go:build darwin

package workbench

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestSettingsLanguagesFrameworksAndDebuggerMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}
	outDir := os.Getenv("NATIVEIDEA_SETTINGS_LF_DEBUGGER_OUT")
	if outDir == "" {
		t.Skip("set NATIVEIDEA_SETTINGS_LF_DEBUGGER_OUT to capture Languages & Frameworks and Debugger screenshots")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}

	root := filepath.Join(t.TempDir(), "lf-debugger-proj")
	writeSearchFixture(t, root, "go.mod", "module verify\n\ngo 1.24\n")
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {}\n")
	writeSearchFixture(t, root, "app.py", "def greet() -> str:\n    return 'hi'\n")

	runCapture := func(theme appearanceSetting, capture func(w *workbench, mainWin, settings *nsgotest.Surface)) {
		var w *workbench
		app := nsgotest.StartApp(t, func(scope *core.Scope) {
			nsgo.SetMainView(scope, func(cx *core.Scope) core.Node {
				cx.SetLocale("zh-Hans")
				cx.ProvideStorage(t.Name()+"-"+string(theme), 0)
				cx.Storage().Clear()
				registerWorkbenchFonts(cx)
				w = newWorkbench(cx)
				w.windowOwner = scope
				w.appVersion = "0.1.58"
				w.setAppearance(theme)
				openTrustedFixture(t, w, root)
				return w.view()
			})
		}, nsgotest.Size(1180, 760), nsgotest.PendingAlerts())

		mainWin := app.Surface("id:workbench")
		mainWin.WaitFor("id:folder-entries", uiWait)

		mainWin.Post(func() { w.showSettingsPage(zigSettingsPage) })
		settings := app.Surface("id:settings.window")
		settings.WaitFor("id:languages.zig", uiWait)

		capture(w, mainWin, settings)

		settings.Press("id:settings.cancel")
		waitSettingsWindowClosed(app)
	}

	// 1 & 2: Islands Dark — expanded Languages & Frameworks tree + Debugger installation UI.
	runCapture(islandsDark, func(w *workbench, mainWin, settings *nsgotest.Surface) {
		// Reveal Zig first so the entire Languages & Frameworks subtree is scrolled into view,
		// then select Language Servers (first item under 语言和框架).
		time.Sleep(150 * time.Millisecond)
		mainWin.Post(func() { w.showSettingsPage(languageServersSettingsPage) })
		settings.WaitFor("id:settings.languageServers.intro", uiWait)
		time.Sleep(250 * time.Millisecond)
		captureWindowWithOverlaysPNG(t, "设置", filepath.Join(outDir, "settings-lf-tree-dark.png"))

		mainWin.Post(func() { w.showSettingsPage(debuggerSettingsPage) })
		settings.WaitFor("id:build.debugger", uiWait)
		settings.WaitFor("id:settings.debugger.showOnBreakpoint", uiWait)
		time.Sleep(250 * time.Millisecond)
		captureWindowWithOverlaysPNG(t, "设置", filepath.Join(outDir, "settings-debugger-install-dark.png"))
	})

	// 3: Islands Light — Debugger settings UI.
	runCapture(islandsLight, func(w *workbench, mainWin, settings *nsgotest.Surface) {
		mainWin.Post(func() { w.showSettingsPage(debuggerSettingsPage) })
		settings.WaitFor("id:build.debugger", uiWait)
		settings.WaitFor("id:settings.debugger.showOnBreakpoint", uiWait)
		time.Sleep(250 * time.Millisecond)
		captureWindowWithOverlaysPNG(t, "设置", filepath.Join(outDir, "settings-debugger-install-light.png"))
	})
}

func TestSettingsDebuggerParityScreenshotsMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}
	outDir := os.Getenv("NATIVEIDEA_DEBUGGER_PARITY_OUT")
	if outDir == "" {
		t.Skip("set NATIVEIDEA_DEBUGGER_PARITY_OUT to capture Debugger settings parity screenshots")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}

	root := filepath.Join(t.TempDir(), "debugger-parity-proj")
	writeSearchFixture(t, root, "go.mod", "module verify\n\ngo 1.24\n")
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {}\n")
	writeSearchFixture(t, root, "app.py", "def greet() -> str:\n    return 'hi'\n")

	runCapture := func(theme appearanceSetting, capture func(w *workbench, mainWin, settings *nsgotest.Surface)) {
		var w *workbench
		app := nsgotest.StartApp(t, func(scope *core.Scope) {
			nsgo.SetMainView(scope, func(cx *core.Scope) core.Node {
				cx.SetLocale("zh-Hans")
				cx.ProvideStorage(t.Name()+"-"+string(theme), 0)
				cx.Storage().Clear()
				registerWorkbenchFonts(cx)
				w = newWorkbench(cx)
				w.windowOwner = scope
				w.appVersion = "0.1.58"
				w.setAppearance(theme)
				openTrustedFixture(t, w, root)
				return w.view()
			})
		}, nsgotest.Size(1180, 780), nsgotest.PendingAlerts())

		mainWin := app.Surface("id:workbench")
		mainWin.WaitFor("id:folder-entries", uiWait)

		mainWin.Post(func() { w.showSettingsPage(debuggerSettingsPage) })
		settings := app.Surface("id:settings.window")
		settings.WaitFor("id:build.debugger", uiWait)
		settings.WaitFor("id:settings.debugger.showOnBreakpoint", uiWait)

		capture(w, mainWin, settings)

		settings.Press("id:settings.cancel")
		waitSettingsWindowClosed(app)
	}

	// Dark theme: Debugger main (top + scrolled), Data Views, Stepping, Python Debugger.
	runCapture(islandsDark, func(w *workbench, mainWin, settings *nsgotest.Surface) {
		time.Sleep(250 * time.Millisecond)
		captureWindowWithOverlaysPNG(t, "设置", filepath.Join(outDir, "debugger-main-dark.png"))

		settings.ScrollIntoView("id:settings.debugger.lldbDapExecutable")
		time.Sleep(250 * time.Millisecond)
		captureWindowWithOverlaysPNG(t, "设置", filepath.Join(outDir, "debugger-main-cpp-dark.png"))

		mainWin.Post(func() { w.showSettingsPage(languageServersSettingsPage) })
		settings.WaitFor("id:settings.languageServers.tab.debuggers", uiWait)
		settings.Press("id:settings.languageServers.tab.debuggers")
		settings.WaitFor("id:settings.languageServers.row.dlv", uiWait)
		time.Sleep(250 * time.Millisecond)
		captureWindowWithOverlaysPNG(t, "设置", filepath.Join(outDir, "debugger-main-scrolled-dark.png"))

		mainWin.Post(func() { w.showSettingsPage(debuggerDataViewsSettingsPage) })
		settings.WaitFor("id:build.debugger.dataViews", uiWait)
		time.Sleep(250 * time.Millisecond)
		captureWindowWithOverlaysPNG(t, "设置", filepath.Join(outDir, "debugger-data-views-dark.png"))

		mainWin.Post(func() { w.showSettingsPage(debuggerSteppingSettingsPage) })
		settings.WaitFor("id:build.debugger.stepping", uiWait)
		time.Sleep(250 * time.Millisecond)
		captureWindowWithOverlaysPNG(t, "设置", filepath.Join(outDir, "debugger-stepping-dark.png"))

		mainWin.Post(func() { w.showSettingsPage(pythonDebuggerSettingsPage) })
		settings.WaitFor("id:build.pythonDebugger", uiWait)
		time.Sleep(250 * time.Millisecond)
		captureWindowWithOverlaysPNG(t, "设置", filepath.Join(outDir, "debugger-python-dark.png"))
	})

	// Light theme: Debugger main.
	runCapture(islandsLight, func(w *workbench, mainWin, settings *nsgotest.Surface) {
		time.Sleep(250 * time.Millisecond)
		captureWindowWithOverlaysPNG(t, "设置", filepath.Join(outDir, "debugger-main-light.png"))
	})
}

func TestSettingsDebuggerAndLanguageServersScreenshotsMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}
	outDir := os.Getenv("NATIVEIDEA_LSP_DEBUGGER_VERIFY_OUT")
	if outDir == "" {
		t.Skip("set NATIVEIDEA_LSP_DEBUGGER_VERIFY_OUT to capture Debugger and Language Servers screenshots")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}

	root := filepath.Join(t.TempDir(), "nativeidea-verify-proj")
	writeSearchFixture(t, root, "go.mod", "module verify\n\ngo 1.24\n")
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {}\n")
	writeSearchFixture(t, root, "app.py", "def greet() -> str:\n    return 'hi'\n")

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

	// 1. Capture Build, Execution, Deployment › Debugger.
	mainWin.Post(func() { w.showSettingsPage(debuggerSettingsPage) })
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:build.debugger", uiWait)
	settings.WaitFor("id:settings.debugger.showOnBreakpoint", uiWait)
	time.Sleep(250 * time.Millisecond)
	captureWindowWithOverlaysPNG(t, "设置", filepath.Join(outDir, "settings-debugger.png"))

	// 2. Capture Languages & Frameworks › Language Servers › Debuggers tab.
	mainWin.Post(func() { w.showSettingsPage(languageServersSettingsPage + "#dlv") })
	settings.WaitFor("id:settings.languageServers", uiWait)
	settings.WaitFor("id:settings.languageServers.tab.debuggers", uiWait)
	settings.WaitFor("id:settings.languageServers.row.dlv", uiWait)
	settings.WaitUntil(uiWait, func() bool {
		return w.lsToolsCache != nil && w.lsToolsCache.get().ready
	})
	time.Sleep(250 * time.Millisecond)
	captureWindowWithOverlaysPNG(t, "设置", filepath.Join(outDir, "settings-language-servers-with-tools.png"))

	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// 3. Trigger missing-LSP notification balloon for Marksman (Markdown) and capture zh-Hans screenshot.
	mainWin.Post(func() {
		tree := w.project.Get()
		for _, spec := range w.lspCatalog(nil) {
			if spec.ID == "marksman" {
				w.notifyMissingLSP(tree, spec, "markdown")
				break
			}
		}
	})
	mainWin.WaitFor("id:lsp.missing.install", uiWait)
	mainWin.WaitFor("id:lsp.missing.settings", uiWait)
	mainWin.WaitFor("id:lsp.missing.dontShowAgain", uiWait)
	if mainWin.Exists("id:lsp.missing.selectPath") {
		t.Fatal("missing-LSP balloon still shows deprecated Select Path button")
	}
	time.Sleep(250 * time.Millisecond)
	captureWindowWithOverlaysPNG(t, "nativeidea-verify-proj", filepath.Join(outDir, "missing-lsp-balloon.png"))
}
