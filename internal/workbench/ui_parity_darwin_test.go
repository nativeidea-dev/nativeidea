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

func TestUIParityAndVisualVerificationMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "go.mod", "module example.com/demo\n\ngo 1.24\n")
	writeSearchFixture(t, root, "pyproject.toml", "[project]\nname = 'demo'\n")
	writeSearchFixture(t, root, "app.py", "def greet(name: str) -> str:\n    message = f\"Hello, {name}!\"\n    return message\n\n\nif __name__ == \"__main__\":\n    print(greet(\"NativeIDEA\"))\n")

	binDir := t.TempDir()
	pathTools := map[string]string{
		"ruff": makeFakeExecutable(t, binDir, "ruff"),
	}
	mgr, _ := newTestToolchainFixture(t, pathTools)

	screenshotDir := os.Getenv("NATIVEIDEA_VERIFY_SCREENSHOT_DIR")
	mainWinTitle := func() string {
		ordered, _ := inspectAppKitWindows(t)
		for _, win := range ordered {
			if win.visible && win.parent == 0 && win.title != "" && win.title != "Settings" && win.title != "设置" {
				return win.title
			}
		}
		for _, win := range ordered {
			if win.visible && win.parent == 0 {
				return win.title
			}
		}
		return ""
	}

	var w *workbench
	app := nsgotest.StartApp(t, func(scope *core.Scope) {
		nsgo.SetMainView(scope, func(cx *core.Scope) core.Node {
			cx.SetLocale("zh-Hans")
			cx.ProvideStorage(t.Name(), 0)
			cx.Storage().Clear()
			registerWorkbenchFonts(cx)
			w = newWorkbench(cx)
			w.windowOwner = scope
			w.toolchain = mgr
			w.setAppearance(islandsDark)
			openTrustedFixture(t, w, root)
			return w.view()
		})
	}, nsgotest.Size(1180, 760), nsgotest.PendingAlerts())

	mainWin := app.Surface("id:workbench")
	mainWin.WaitFor("id:folder-entries >> text:app.py", uiWait)
	mainWin.DoublePress("id:folder-entries >> text:app.py")
	mainWin.WaitFor("id:document-editor >> text:def greet", uiWait)
	mainWin.WaitFor("id:line-ending.status", uiWait)
	mainWin.WaitFor("id:editor-indentation.status", uiWait)
	mainWin.WaitFor("id:editor-file-access", uiWait)

	// 1. Real click on Status Bar indentation popup + screenshot.
	mainWin.Press("id:editor-indentation.status")
	mainWin.WaitFor("id:workbench-menu", uiWait)
	time.Sleep(200 * time.Millisecond)
	if screenshotDir != "" {
		captureWindowWithOverlaysPNG(t, mainWinTitle(), filepath.Join(screenshotDir, "statusbar-popup.png"))
	}
	mainWin.Key("Escape")
	mainWin.WaitForGone("id:workbench-menu", uiWait)

	// Also verify Line Separator switch LF -> CRLF and Read-Only lock toggle on real macOS.
	mainWin.Press("id:line-ending.status")
	mainWin.WaitFor("id:workbench-menu", uiWait)
	mainWin.Press(`id:workbench-menu >> role:menuitemradio "CRLF - Windows (\r\n)"`)
	mainWin.WaitFor("id:line-ending.status >> text:CRLF", uiWait)

	mainWin.Press("id:editor-file-access")
	mainWin.WaitUntil(uiWait, func() bool { return w.active.Get().isReadOnly() })
	mainWin.Press("id:editor-file-access")
	mainWin.WaitUntil(uiWait, func() bool { return !w.active.Get().isReadOnly() })

	// 2. Real click on top-right Gear menu (⚙) + verify items + screenshot.
	mainWin.Press("id:appearance.menu")
	mainWin.WaitFor("id:toolbar.runAnything.show", uiWait)
	mainWin.WaitFor("id:toolbar.file.projectStructure", uiWait)
	mainWin.WaitFor("id:toolbar.file.settings", uiWait)
	mainWin.WaitFor("id:toolbar.settings.plugins", uiWait)
	mainWin.WaitFor("id:toolbar.theme", uiWait)
	mainWin.WaitFor("id:toolbar.keymap", uiWait)
	mainWin.WaitFor("id:toolbar.view-mode", uiWait)
	mainWin.WaitFor("id:toolbar.customize", uiWait)
	mainWin.WaitFor("id:toolbar.app.checkForUpdates", uiWait)
	time.Sleep(200 * time.Millisecond)
	if screenshotDir != "" {
		captureWindowWithOverlaysPNG(t, mainWinTitle(), filepath.Join(screenshotDir, "gear-menu.png"))
	}

	// Verify Project Structure opens cleanly directly from the open Gear menu.
	mainWin.Press("id:toolbar.file.projectStructure")
	mainWin.WaitFor("id:project-structure.dialog", uiWait)
	mainWin.Press("id:project-structure.ok")
	mainWin.WaitForGone("id:project-structure.dialog", uiWait)

	// 3. Open Settings › Language Servers + verify badges/filters + screenshot.
	app.Post(func() { w.showSettingsPage(languageServersSettingsPage) })
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.languageServers", uiWait)
	settings.WaitFor("id:settings.languageServers.badge.ruff", uiWait)
	settings.Press("id:settings.languageServers.row.ruff")
	settings.WaitFor("id:settings.languageServers.enable.ruff", uiWait)
	time.Sleep(250 * time.Millisecond)
	if screenshotDir != "" {
		captureWindowWithOverlaysPNG(t, "设置", filepath.Join(screenshotDir, "language-servers-settings.png"))
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
