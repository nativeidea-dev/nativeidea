//go:build darwin

package workbench

import (
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func initAuditGitRepo(t *testing.T, dir string) {
	t.Helper()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Audit",
			"GIT_AUTHOR_EMAIL=audit@example.com",
			"GIT_COMMITTER_NAME=Audit",
			"GIT_COMMITTER_EMAIL=audit@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-b", "main")
	run("add", ".")
	run("commit", "-m", "Initial commit")
	run("branch", "audit-branch")
	run("branch", "feature/chrome-audit")
}

func assertProjectTabBarGeometry(t *testing.T, win *nsgotest.Surface, expectedNames []string, activeIdx int) {
	t.Helper()
	bar := win.Find("id:project-tabs")
	barBounds := bar.Bounds()
	if barBounds.Size.Height < 32 || barBounds.Size.Height > 38 {
		t.Fatalf("project-tabs bar height = %.1fpt, want 32..38pt", barBounds.Size.Height)
	}
	var widths []core.Points
	for i, name := range expectedNames {
		tab := win.Find("id:project-tabs >> role:tab " + name)
		tb := tab.Bounds()
		if tb.Size.Height < 26 || tb.Size.Height > 32 {
			t.Fatalf("project tab %q height = %.1fpt, want 26..32pt", name, tb.Size.Height)
		}
		wantSelected := i == activeIdx
		if tab.Props.Selected != wantSelected {
			t.Fatalf("project tab %q selected = %v, want %v", name, tab.Props.Selected, wantSelected)
		}
		widths = append(widths, tb.Size.Width)

		// Verify label is centered inside its own tab bounds.
		label := win.Find("id:project-tabs >> role:tab " + name + " >> id:project-tab.label")
		lb := label.Bounds()
		tabCenterX := tb.Origin.X + tb.Size.Width/2
		labelCenterX := lb.Origin.X + lb.Size.Width/2
		if math.Abs(float64(tabCenterX-labelCenterX)) > 2.0 {
			t.Fatalf("tab %q label center X = %.1f, tab center X = %.1f (diff %.1f > 2.0)",
				name, labelCenterX, tabCenterX, math.Abs(float64(tabCenterX-labelCenterX)))
		}
		tabCenterY := tb.Origin.Y + tb.Size.Height/2
		labelCenterY := lb.Origin.Y + lb.Size.Height/2
		if math.Abs(float64(tabCenterY-labelCenterY)) > 2.0 {
			t.Fatalf("tab %q label center Y = %.1f, tab center Y = %.1f (diff %.1f > 2.0)",
				name, labelCenterY, tabCenterY, math.Abs(float64(tabCenterY-labelCenterY)))
		}
	}
	for i := 1; i < len(widths); i++ {
		if math.Abs(float64(widths[i]-widths[0])) > 2.0 {
			t.Fatalf("project tab widths not equal for %d tabs: %v", len(widths), widths)
		}
	}
}

func TestMainChromeAuditMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p1 := filepath.Join(parent, "dj-entity-recognition")
	p2 := filepath.Join(parent, "nativeidea")
	p3 := filepath.Join(parent, "djeasyorder")
	p4 := filepath.Join(parent, "alpha-service")

	writeSearchFixture(t, p1, "go.mod", "module example.com/entity\n\ngo 1.24\n")
	writeSearchFixture(t, p1, "recognizer.go", "package entity\n\ntype Entity struct {\n\tLabel string\n\tScore float64\n}\n\nfunc Recognize(text string) []Entity {\n\treturn nil\n}\n")
	writeSearchFixture(t, p2, "go.mod", "module example.com/nativeidea\n\ngo 1.24\n")
	writeSearchFixture(t, p2, "pyproject.toml", "[project]\nname = 'nativeidea'\n")
	writeSearchFixture(t, p2, "main.go", "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"NativeIDEA\")\n}\n")
	writeSearchFixture(t, p2, "app.py", "def greet(name: str) -> str:\n    message = f\"Hello, {name}!\"\n    return message\n\n\nif __name__ == \"__main__\":\n    print(greet(\"NativeIDEA\"))\n")
	initAuditGitRepo(t, p2)

	writeSearchFixture(t, p3, "go.mod", "module example.com/order\n\ngo 1.24\n")
	writeSearchFixture(t, p3, "order.go", "package order\n\ntype Order struct {\n\tID     string\n\tAmount int\n}\n")
	writeSearchFixture(t, p4, "service.go", "package service\n\nfunc Start() {}\n")

	binDir := t.TempDir()
	pathTools := map[string]string{
		"ruff": makeFakeExecutable(t, binDir, "ruff"),
	}
	mgr, _ := newTestToolchainFixture(t, pathTools)

	shotDir := os.Getenv("NATIVEIDEA_AUDIT_SCREENSHOT_DIR")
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
	snap := func(filename string) {
		if shotDir == "" {
			return
		}
		time.Sleep(250 * time.Millisecond)
		captureWindowWithOverlaysPNG(t, mainWinTitle(), filepath.Join(shotDir, filename))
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
			trust := w.projectTrust.Get()
			if trust.Projects == nil {
				trust.Projects = map[string]bool{}
			}
			for _, dir := range []string{p1, p2, p3, p4} {
				if canonical, err := filepath.EvalSymlinks(dir); err == nil {
					trust.Projects[canonical] = true
				}
			}
			trust.Initialized = true
			_ = w.projectTrust.Set(trust)
			w.openProject(p1)
			return w.view()
		})
	}, nsgotest.Size(1280, 800), nsgotest.PendingAlerts())

	win := app.Surface("id:workbench")
	win.WaitFor("id:folder-entries >> text:recognizer.go", uiWait)
	win.DoublePress("id:folder-entries >> text:recognizer.go")
	win.WaitFor("id:document-editor >> text:package entity", uiWait)

	// === 1. Multi-project 2 tabs (dj-entity-recognition + nativeidea, active = nativeidea) ===
	app.Post(func() { w.openProjectInTab(p2) })
	win.WaitFor("id:project-tabs", uiWait)
	win.WaitFor("id:folder-entries >> text:main.go", uiWait)
	win.WaitFor("id:git.branch >> text:main", uiWait)
	win.DoublePress("id:folder-entries >> text:main.go")
	win.WaitFor("id:document-editor >> text:package main", uiWait)

	assertProjectTabBarGeometry(t, win, []string{"dj-entity-recognition", "nativeidea"}, 1)
	snap("multi-project-2tabs.png")

	// Switch active to index 0 and verify geometry + top-left project badge + tree + editor update.
	win.Press("id:project-tabs >> role:tab dj-entity-recognition")
	win.WaitFor("id:project.menu >> text:dj-entity-recognition", uiWait)
	win.WaitFor("id:folder-entries >> text:recognizer.go", uiWait)
	win.WaitFor("id:document-editor >> text:package entity", uiWait)
	assertProjectTabBarGeometry(t, win, []string{"dj-entity-recognition", "nativeidea"}, 0)

	// Switch back to nativeidea.
	win.Press("id:project-tabs >> role:tab nativeidea")
	win.WaitFor("id:project.menu >> text:nativeidea", uiWait)
	win.WaitFor("id:folder-entries >> text:main.go", uiWait)

	// === 2. Multi-project 3 tabs (dj-entity-recognition, nativeidea, djeasyorder) ===
	app.Post(func() { w.openProjectInTab(p3) })
	win.WaitFor("id:folder-entries >> text:order.go", uiWait)
	win.DoublePress("id:folder-entries >> text:order.go")
	win.WaitFor("id:document-editor >> text:package order", uiWait)

	assertProjectTabBarGeometry(t, win, []string{"dj-entity-recognition", "nativeidea", "djeasyorder"}, 2)
	snap("multi-project-3tabs.png")

	// Also test middle active tab in 3-tab mode.
	win.Press("id:project-tabs >> role:tab nativeidea")
	win.WaitFor("id:folder-entries >> text:main.go", uiWait)
	assertProjectTabBarGeometry(t, win, []string{"dj-entity-recognition", "nativeidea", "djeasyorder"}, 1)

	// === 3. Multi-project 4 tabs (verify index 0, middle, and last active) ===
	app.Post(func() { w.openProjectInTab(p4) })
	win.WaitFor("id:folder-entries >> text:service.go", uiWait)
	assertProjectTabBarGeometry(t, win, []string{"dj-entity-recognition", "nativeidea", "djeasyorder", "alpha-service"}, 3)
	win.Press("id:project-tabs >> role:tab nativeidea")
	win.WaitFor("id:folder-entries >> text:main.go", uiWait)
	assertProjectTabBarGeometry(t, win, []string{"dj-entity-recognition", "nativeidea", "djeasyorder", "alpha-service"}, 1)

	// Close alpha-service & djeasyorder so nativeidea + dj-entity-recognition remain for clean chrome checks.
	app.Post(func() {
		tabs := w.projectTabs.Get()
		for _, tab := range tabs {
			base := filepath.Base(tab.tree.root.Path)
			if base == "alpha-service" || base == "djeasyorder" {
				w.closeProjectTab(tab)
			}
		}
	})
	win.WaitForGone("id:project-tabs >> role:tab alpha-service", uiWait)
	win.WaitForGone("id:project-tabs >> role:tab djeasyorder", uiWait)

	// Open app.py in nativeidea so Python LSP status chip & status bar widgets are all active.
	win.DoublePress("id:folder-entries >> text:app.py")
	win.WaitFor("id:document-editor >> text:def greet", uiWait)
	win.WaitFor("id:editor-lsp.status", uiWait)

	// === 4. Gear menu + open Submenu (主题 >) ===
	win.Press("id:appearance.menu")
	win.WaitFor("id:toolbar.theme", uiWait)
	win.Press("id:toolbar.theme")
	win.WaitFor("id:toolbar.appearance.dark", uiWait)
	// Verify submenu stays inside the window bounds (does not clip off right edge).
	subItem := win.Find("id:toolbar.appearance.dark")
	sb := subItem.Bounds()
	if sb.Origin.X < 0 || sb.Origin.X+sb.Size.Width > 1280 || sb.Origin.Y < 0 || sb.Origin.Y+sb.Size.Height > 800 {
		t.Fatalf("gear submenu item out of window bounds: %+v", sb)
	}
	snap("gear-submenu.png")
	// Verify clicking a submenu item works and dismisses the whole menu cleanly.
	win.Press("id:toolbar.appearance.dark")
	win.WaitForGone("id:toolbar.theme", uiWait)

	// Verify Presentation Mode hides project-tabs as well.
	app.Post(func() { w.runAction(presentationModeActionID) })
	win.WaitForGone("id:project-tabs", uiWait)
	app.Post(func() { w.runAction(presentationModeActionID) })
	win.WaitFor("id:project-tabs", uiWait)

	// === 5. Project Switcher dropdown ===
	win.Press("id:project.menu")
	win.WaitFor("id:project-picker", uiWait)
	ppBounds := win.Find("id:project-picker").Bounds()
	t.Logf("project-picker bounds: %+v", ppBounds)
	if ppBounds.Size.Width < 200 || ppBounds.Size.Height < 100 {
		t.Errorf("project-picker collapsed/too small: %+v", ppBounds)
	}
	snap("project-picker.png")
	win.Key("Escape")
	win.WaitForGone("id:project-picker", uiWait)

	// === 6. VCS Branch dropdown ===
	win.Press("id:git.branch")
	win.WaitFor("id:git-branches", uiWait)
	win.WaitFor("id:git-branches >> text:audit-branch", uiWait)
	snap("branch-popup.png")
	win.Key("Escape")
	win.WaitForGone("id:git-branches", uiWait)

	// === 7. Search Everywhere ===
	win.Press("id:navigate.searchEverywhere")
	win.WaitFor("id:find-action.query", uiWait)
	win.Commit("id:find-action.query", "main")
	win.WaitFor("id:find-action >> text:main.go", uiWait)
	snap("search-everywhere.png")
	win.Key("Escape")
	win.WaitForGone("id:find-action.query", uiWait)

	// === 8. Status Bar LSP Popup ===
	win.Press("id:editor-lsp.status")
	win.WaitFor("id:editor-lsp.popup", uiWait)
	lspBounds := win.Find("id:editor-lsp.popup").Bounds()
	if lspBounds.Origin.X < 0 || lspBounds.Origin.X+lspBounds.Size.Width > 1280 || lspBounds.Origin.Y < 0 || lspBounds.Origin.Y+lspBounds.Size.Height > 800 {
		t.Fatalf("LSP status popup out of bounds: %+v", lspBounds)
	}
	// Verify zh-Hans localized 2-section LSP popup.
	win.WaitFor("id:editor-lsp.popup >> text:在当前文件中运行", uiWait)
	win.WaitFor("id:editor-lsp.popup >> text:未安装", uiWait)
	win.WaitFor("id:editor-lsp.popup >> text:在其他文件中运行", uiWait)
	win.WaitFor("id:editor-lsp.popup >> text:没有语言服务器", uiWait)
	snap("lsp-status-popup.png")
	win.Key("Escape")
	win.WaitForGone("id:editor-lsp.popup", uiWait)

	// === 8b. Run More (⋮) toolbar menu ===
	win.Press("id:run.more")
	win.WaitFor("id:toolbar.run.reload", uiWait)
	snap("run-more-menu.png")
	win.Press("id:run.more")
	win.WaitForGone("id:toolbar.run.reload", uiWait)

	// === 8c. Editor Context Menu ===
	win.RightClick("id:editor-text")
	win.WaitFor("id:workbench-menu", uiWait)
	snap("editor-context-menu.png")
	win.Key("Escape")
	win.WaitForGone("id:workbench-menu", uiWait)

	// === 9. Main Window + Tool Windows (Problems + Structure + Git + Services + Endpoints + Terminal in zh-Hans) ===
	win.Press("id:problems.toggle")
	win.WaitFor("id:problems-tool-window", uiWait)
	win.Press("id:structure.toggle")
	win.WaitFor("id:structure-tool-window", uiWait)
	snap("main-window-toolwindows.png")

	// Also verify Git, Services, Endpoints, Terminal tool windows open cleanly.
	win.Press("id:git.toggle")
	win.WaitFor("id:git-tool-window", uiWait)
	snap("git-toolwindow.png")

	app.Post(func() { w.runAction(servicesToolID) })
	win.WaitFor("id:services-tool-window", uiWait)
	snap("services-toolwindow.png")

	app.Post(func() { w.runAction(endpointsToolID) })
	win.WaitFor("id:endpoints-tool-window", uiWait)
	snap("endpoints-toolwindow.png")

	win.Press("id:terminal.toggle")
	win.WaitFor("id:terminal-tool-window", uiWait)
	snap("terminal-toolwindow.png")
}
