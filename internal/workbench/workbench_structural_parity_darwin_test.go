//go:build darwin

package workbench

import (
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestWorkbenchStructuralParityScreenshotsMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}
	shotDir := os.Getenv("NATIVEIDEA_PARITY_SCREENSHOT_DIR")
	if shotDir == "" {
		t.Skip("set NATIVEIDEA_PARITY_SCREENSHOT_DIR to capture parity screenshots")
	}
	if err := os.MkdirAll(shotDir, 0o755); err != nil {
		t.Fatal(err)
	}

	saveShot := func(app *nsgotest.App, filename string) {
		t.Helper()
		shot := app.Capture()
		if captureIsBlack(shot) {
			window := orderWelcomeCaptureWindow(t, 0, "")
			defer orderWelcomeCaptureWindow(t, window, "")
			shot = app.Capture()
		}
		if captureIsBlack(shot) {
			t.Fatalf("%s returned a black capture", filename)
		}
		f, err := os.Create(filepath.Join(shotDir, filename))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, shot); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Empty Welcome screen (zh-Hans, Islands Dark, 1120x760).
	var w *workbench
	app := startWelcomeFixture(t, func(wb *workbench) {
		w = wb
		wb.cx.SetLocale("zh-Hans")
		wb.appVersion = "0.1.58"
		wb.setAppearance(islandsDark)
		_ = wb.recent.Set(nil)
	})
	app.WaitFor("id:welcome-actions", uiWait)
	if app.Exists("id:welcome.devContainer") {
		t.Fatal("standalone welcome.devContainer button must not exist on empty Welcome")
	}
	expectedLanding := []string{
		"id:" + lightNewFileID,
		"id:" + newProjectID,
		"id:project.openFolder",
		"id:" + lightOpenFileID,
		"id:" + cloneProjectID,
		"id:welcome.remote",
	}
	rowY := app.Find(expectedLanding[0]).Bounds().Origin.Y
	for _, sel := range expectedLanding[1:] {
		if y := app.Find(sel).Bounds().Origin.Y; math.Abs(float64(y-rowY)) > 1.0 {
			t.Fatalf("button %s wrapped to Y=%.1f (expected Y=%.1f)", sel, y, rowY)
		}
	}
	saveShot(app, "welcome-empty.png")

	// 2. Recent Projects Welcome screen (zh-Hans, Islands Dark) — zero Docker whale button!
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p1 := filepath.Join(parent, "nativeidea-demo")
	p2 := filepath.Join(parent, "api-gateway")
	writeSearchFixture(t, p1, "go.mod", "module example.com/demo\n\ngo 1.24\n")
	writeSearchFixture(t, p1, "main.go", "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"Hello NativeIDEA\")\n}\n")
	initAuditGitRepo(t, p1)
	writeSearchFixture(t, p2, "go.mod", "module example.com/gateway\n\ngo 1.24\n")
	writeSearchFixture(t, p2, "server.go", "package main\n\nfunc serve() {}\n")

	app.Post(func() {
		_ = w.recent.Set([]string{p1, p2})
	})
	app.WaitFor("id:recent.search", uiWait)
	app.WaitFor("id:recent.list >> text:main", uiWait)
	if app.Exists("id:welcome.devContainer") {
		t.Fatal("standalone welcome.devContainer button must not exist on recent Welcome")
	}
	saveShot(app, "welcome-recent.png")

	// 3. Main Window Chrome (zh-Hans, Islands Dark) — aligned top toolbar, tool window stripes, status bar!
	app.Post(func() {
		openTrustedFixture(t, w, p1)
	})
	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:document-editor >> text:Hello NativeIDEA", uiWait)
	app.WaitFor("id:git.branch >> text:main", uiWait)

	// Verify stripe & status bar ordering before capture.
	termY := app.Find("id:project-stripe >> id:terminal.toggle").Bounds().Origin.Y
	probY := app.Find("id:project-stripe >> id:problems.toggle").Bounds().Origin.Y
	gitY := app.Find("id:project-stripe >> id:git.toggle").Bounds().Origin.Y
	if !(termY < probY && probY < gitY) {
		t.Fatalf("bottom stripe order Y = terminal %.1f, problems %.1f, git %.1f (want terminal < problems < git)", termY, probY, gitY)
	}
	posX := app.Find("id:goto-line.status").Bounds().Origin.X
	lfX := app.Find("id:line-ending.status").Bounds().Origin.X
	encX := app.Find("id:editor-encoding.status").Bounds().Origin.X
	indX := app.Find("id:editor-indentation.status").Bounds().Origin.X
	roX := app.Find("id:editor-file-access").Bounds().Origin.X
	if !(posX < lfX && lfX < encX && encX < indX && indX < roX) {
		t.Fatalf("status bar order X = pos %.1f, lf %.1f, enc %.1f, ind %.1f, ro %.1f", posX, lfX, encX, indX, roX)
	}
	if app.Exists("id:vim.status") {
		t.Fatal("static built-in vim.status widget should not appear in status bar")
	}

	saveShot(app, "main-chrome-parity.png")
}
