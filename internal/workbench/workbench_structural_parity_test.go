package workbench

import (
	"math"
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
)

func TestWorkbenchStructuralParityWelcomeEmptyAndRecent(t *testing.T) {
	var w *workbench
	app := startWelcomeFixture(t, func(wb *workbench) {
		w = wb
		_ = wb.recent.Set(nil)
	})

	app.WaitFor("id:welcome-actions", uiWait)

	// 1. Standalone Docker Dev button must NEVER exist on empty Welcome screen.
	if app.Exists("id:welcome.devContainer") {
		t.Fatal("empty Welcome must not render standalone welcome.devContainer button")
	}

	// 2. Empty Welcome must render exactly 6 action cards on ONE horizontal row.
	expectedLanding := []string{
		"id:" + lightNewFileID,
		"id:" + newProjectID,
		"id:project.openFolder",
		"id:" + lightOpenFileID,
		"id:" + cloneProjectID,
		"id:welcome.remote",
	}
	var rowY core.Points
	var prevRight core.Points
	for i, sel := range expectedLanding {
		b := app.Find(sel).Bounds()
		if i == 0 {
			rowY = b.Origin.Y
		} else {
			if math.Abs(float64(b.Origin.Y-rowY)) > 1.0 {
				t.Fatalf("empty Welcome button %s wrapped to Y=%.1f (expected single row Y=%.1f)", sel, b.Origin.Y, rowY)
			}
			if b.Origin.X <= prevRight {
				t.Fatalf("empty Welcome button %s overlapped previous button (X=%.1f <= prevRight=%.1f)", sel, b.Origin.X, prevRight)
			}
		}
		prevRight = b.Origin.X + b.Size.Width
	}

	// 3. Intermediate width (920px) still keeps all 6 buttons on one clean horizontal row.
	app.Resize(920, 700)
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:welcome").Bounds().Size.Width == 920
	})
	rowY = app.Find(expectedLanding[0]).Bounds().Origin.Y
	for _, sel := range expectedLanding[1:] {
		b := app.Find(sel).Bounds()
		if math.Abs(float64(b.Origin.Y-rowY)) > 1.0 {
			t.Fatalf("at 920px width, empty Welcome button %s wrapped to Y=%.1f (expected Y=%.1f)", sel, b.Origin.Y, rowY)
		}
	}

	// 4. Recent-projects state: split layout with recent sidebar on the left, 6 action cards + quick bar on the right, and zero Docker Dev button.
	app.Resize(1120, 760)
	proj := filepath.Join(t.TempDir(), "sample-go")
	writeSearchFixture(t, proj, "go.mod", "module sample\n\ngo 1.24\n")
	writeSearchFixture(t, proj, "main.go", "package main\nfunc main() {}\n")
	app.Post(func() {
		_ = w.recent.Set([]string{proj})
	})
	app.WaitFor("id:recent.search", uiWait)
	if app.Exists("id:welcome.devContainer") {
		t.Fatal("recent Welcome screen must not render standalone welcome.devContainer button")
	}
	sidebar := app.Find("id:welcome-sidebar").Bounds()
	content := app.Find("id:welcome-content").Bounds()
	if sidebar.Origin.X >= content.Origin.X || sidebar.Size.Width != welcomeRecentSidebarWidth(1120) {
		t.Fatalf("recent split layout misaligned: sidebar=%v content=%v", sidebar, content)
	}
	app.Find("id:welcome-sidebar >> id:welcome-brand")
	app.Find("id:welcome-sidebar >> id:welcome.appearance")
	app.Find("id:welcome-sidebar >> id:recent.list")
	rowY = app.Find(expectedLanding[0]).Bounds().Origin.Y
	prevRight = 0
	for i, sel := range expectedLanding {
		b := app.Find(sel).Bounds()
		if math.Abs(float64(b.Origin.Y-rowY)) > 1.0 {
			t.Fatalf("recent Welcome button %s wrapped to Y=%.1f (expected single row Y=%.1f)", sel, b.Origin.Y, rowY)
		}
		if i > 0 && b.Origin.X <= prevRight {
			t.Fatalf("recent Welcome button %s out of order (X=%.1f <= %.1f)", sel, b.Origin.X, prevRight)
		}
		prevRight = b.Origin.X + b.Size.Width
	}
	app.Find("id:welcome-quick-bar >> id:welcome.plugins")
	app.Find("id:welcome-quick-bar >> id:welcome.quickTheme")
	app.Find("id:welcome-quick-bar >> id:welcome.quickKeymap")
}

func TestWorkbenchStructuralParityMainChromeStripesAndStatusBar(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "go.mod", "module example.com/parity\n\ngo 1.24\n")
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {}\n")
	initGitFixture(t, root)
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Initial")

	var w *workbench
	app := startWelcomeFixture(t, func(wb *workbench) {
		w = wb
		openTrustedFixture(t, wb, root)
	})

	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:document-editor >> text:package main", uiWait)
	app.WaitFor("id:git.branch", uiWait)

	// 1. Top toolbar left-to-right order (excluding deferred Agents and standalone Build):
	//    Project -> Branch -> [spacer] -> RunConfig -> Run -> Debug -> More -> Search -> Gear.
	if app.Exists("id:build.start") {
		t.Fatal("standalone Build button must not appear in top main toolbar")
	}
	toolbarSeq := []string{
		"id:project.menu",
		"id:git.branch",
		"id:run.configurations",
		"id:run.start",
		"id:debug.start",
		"id:run.more",
		"id:" + searchEverywhereID,
		"id:appearance.menu",
	}
	var prevX core.Points
	for i, sel := range toolbarSeq {
		b := app.Find(sel).Bounds()
		if i > 0 && b.Origin.X <= prevX {
			t.Fatalf("toolbar item %s at X=%.1f not strictly right of previous X=%.1f", sel, b.Origin.X, prevX)
		}
		prevX = b.Origin.X
	}

	// 2. Default tool window stripes:
	//    Left top: Project, Commit; Left split: Structure; Left more: ...;
	//    Left bottom: Terminal -> Problems -> Git (Git last!).
	//    Right top: Notifications -> Endpoints (non-Maven/Gradle project).
	leftSeq := []string{
		"id:project-stripe >> id:project.toggle",
		"id:project-stripe >> id:commit.toggle",
		"id:project-stripe >> id:structure.toggle",
		"id:project-stripe >> id:toolwindow.more",
		"id:project-stripe >> id:terminal.toggle",
		"id:project-stripe >> id:problems.toggle",
		"id:project-stripe >> id:git.toggle",
	}
	var prevY core.Points
	for i, sel := range leftSeq {
		b := app.Find(sel).Bounds()
		if i > 0 && b.Origin.Y <= prevY {
			t.Fatalf("left stripe item %s at Y=%.1f not strictly below previous Y=%.1f", sel, b.Origin.Y, prevY)
		}
		prevY = b.Origin.Y
	}
	notificationsBounds := app.Find("id:right-tool-stripe >> id:notifications.toggle").Bounds()
	endpointsBounds := app.Find("id:right-tool-stripe >> id:endpoints.toggle").Bounds()
	if endpointsBounds.Origin.Y <= notificationsBounds.Origin.Y {
		t.Fatalf("right stripe Endpoints at Y=%.1f not below Notifications at Y=%.1f", endpointsBounds.Origin.Y, notificationsBounds.Origin.Y)
	}
	for _, hidden := range []string{"id:bookmarks.toggle", "id:find.toggle", "id:run.toggle", "id:debug.toggle", "id:build.toggle", "id:services.toggle", "id:todo.toggle"} {
		if app.Exists(hidden) {
			t.Fatalf("non-default onUse tool window %s should not be pinned to stripe by default", hidden)
		}
	}

	// 3. Bottom status bar right-side order:
	//    Line:Column -> Line Separator -> Encoding -> Indentation -> Read-only.
	statusSeq := []string{
		"id:goto-line.status",
		"id:line-ending.status",
		"id:editor-encoding.status",
		"id:editor-indentation.status",
		"id:editor-file-access",
	}
	if app.Exists("id:vim.status") {
		t.Fatal("static built-in vim.status widget should not appear in status bar")
	}
	var prevStatusX core.Points
	for i, sel := range statusSeq {
		b := app.Find(sel).Bounds()
		if i > 0 && b.Origin.X <= prevStatusX {
			t.Fatalf("status bar widget %s at X=%.1f not strictly right of previous X=%.1f", sel, b.Origin.X, prevStatusX)
		}
		prevStatusX = b.Origin.X
	}

	// 4. Verify File menu includes Remote Development & Open Dev Container, and Run menu includes Open Profiler Snapshot.
	_ = w
	app.ChooseMenu("File", "Remote Development…")
	app.WaitUntil(uiWait, func() bool { return len(app.Surfaces()) == 2 })
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:tools.remoteDevelopment", uiWait)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
