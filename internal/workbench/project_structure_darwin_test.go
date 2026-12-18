//go:build darwin

package workbench

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestProjectStructureVisualParityMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}
	baseDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(baseDir, "demo-app")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "go.mod", "module github.com/nativeidea-dev/demo-app\n\ngo 1.24.2\n\nrequire (\n\tgithub.com/gin-gonic/gin v1.10.0\n\tgithub.com/stretchr/testify v1.10.0\n\tgolang.org/x/sync v0.10.0 // indirect\n\tgolang.org/x/sys v0.29.0 // indirect\n)\n")
	writeSearchFixture(t, root, "cmd/server/main.go", "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"Hello NativeIDEA\")\n}\n")
	writeSearchFixture(t, root, "internal/api/handler.go", "package api\n")
	writeSearchFixture(t, root, "tests/integration_test.go", "package tests\n")
	writeSearchFixture(t, root, "resources/config.yaml", "port: 8080\n")
	writeSearchFixture(t, root, "dist/output.txt", "build output\n")
	writeSearchFixture(t, root, "web/package.json", `{"name":"demo-web","dependencies":{"react":"^19.0.0","vite":"^6.0.0"},"devDependencies":{"typescript":"^5.7.0","vitest":"^3.0.0"}}`)
	writeSearchFixture(t, root, "pyproject.toml", "[project]\nname = \"demo-scripts\"\nrequires-python = \">=3.12\"\ndependencies = [\n  \"fastapi>=0.115.0\",\n  \"pydantic>=2.10.0\",\n]\n")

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
			w.setAppearance(islandsDark)
			openTrustedFixture(t, w, root)
			return w.view()
		})
	}, nsgotest.Size(1180, 760), nsgotest.PendingAlerts())

	mainWin := app.Surface("id:workbench")
	mainWin.WaitFor("id:folder-entries >> text:go.mod", uiWait)

	// Open Project Structure via macOS Cmd+;.
	mainWin.Key("mod+;")
	mainWin.WaitFor("id:project-structure.dialog", uiWait)
	mainWin.WaitFor("id:project-structure.sidebar", uiWait)
	mainWin.WaitFor("id:project-structure.content", uiWait)
	mainWin.WaitFor("id:project-structure.project.name", uiWait)

	// Assert full-height top-aligned layout in real macOS window.
	headerB := mainWin.Find("id:project-structure.header").Bounds()
	sidebarB := mainWin.Find("id:project-structure.sidebar").Bounds()
	contentB := mainWin.Find("id:project-structure.content").Bounds()
	footerB := mainWin.Find("id:project-structure.footer").Bounds()
	middleTop := headerB.Origin.Y + headerB.Size.Height
	middleHeight := footerB.Origin.Y - middleTop
	if math.Abs(float64(sidebarB.Origin.Y-middleTop)) > 4 {
		t.Fatalf("macOS sidebar not top-aligned: sidebar.Y=%v, middleTop=%v", sidebarB.Origin.Y, middleTop)
	}
	if math.Abs(float64(sidebarB.Size.Height-middleHeight)) > 6 {
		t.Fatalf("macOS sidebar not full height: sidebar.H=%v, middleH=%v", sidebarB.Size.Height, middleHeight)
	}
	if math.Abs(float64(contentB.Origin.Y-middleTop)) > 4 {
		t.Fatalf("macOS content pane not top-aligned: content.Y=%v, middleTop=%v", contentB.Origin.Y, middleTop)
	}

	// Wait briefly for background SDK scan so Project SDK dropdown is populated.
	time.Sleep(600 * time.Millisecond)

	// 1. Screenshot: Project tab (zh-Hans).
	if screenshotDir != "" {
		captureWindowWithOverlaysPNG(t, mainWinTitle(), filepath.Join(screenshotDir, "project-structure-project.png"))
	}

	// 2. Screenshot: Modules tab (zh-Hans).
	mainWin.Press("id:project-structure.nav.modules")
	mainWin.WaitFor("id:project-structure.section.modules", uiWait)
	mainWin.WaitFor("id:project-structure.folder.cmd", uiWait)
	time.Sleep(250 * time.Millisecond)
	if screenshotDir != "" {
		captureWindowWithOverlaysPNG(t, mainWinTitle(), filepath.Join(screenshotDir, "project-structure-modules.png"))
	}

	// 3. Screenshot: SDKs tab (zh-Hans).
	mainWin.Press("id:project-structure.nav.sdks")
	mainWin.WaitFor("id:project-structure.section.sdks", uiWait)
	mainWin.WaitFor("id:project-structure.sdks.item.0", uiWait)
	mainWin.WaitFor("id:project-structure.sdks.detail", uiWait)
	time.Sleep(250 * time.Millisecond)
	if screenshotDir != "" {
		captureWindowWithOverlaysPNG(t, mainWinTitle(), filepath.Join(screenshotDir, "project-structure-sdks.png"))
	}

	// 4. Screenshot: Libraries tab (zh-Hans).
	mainWin.Press("id:project-structure.nav.libraries")
	mainWin.WaitFor("id:project-structure.section.libraries", uiWait)
	mainWin.WaitFor("id:project-structure.libraries.resolved >> text:github.com/gin-gonic/gin >> nth=0", uiWait)
	time.Sleep(250 * time.Millisecond)
	if screenshotDir != "" {
		captureWindowWithOverlaysPNG(t, mainWinTitle(), filepath.Join(screenshotDir, "project-structure-libraries.png"))
	}

	// Verify Cancel closes cleanly.
	mainWin.Press("id:project-structure.cancel")
	mainWin.WaitForGone("id:project-structure.dialog", uiWait)
}
