//go:build darwin

package workbench

import (
	"context"
	"image/color"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/google/go-dap"
	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/godebug"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestRound2LightThemeAndToolWindowsAuditMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}
	outDir := os.Getenv("NATIVEIDEA_ROUND2_AUDIT_DIR")
	if outDir == "" {
		t.Skip("set NATIVEIDEA_ROUND2_AUDIT_DIR to capture Round 2 audit screenshots")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}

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
	snap := func(title, filename string) {
		time.Sleep(240 * time.Millisecond)
		captureWindowWithOverlaysPNG(t, title, filepath.Join(outDir, filename))
	}

	// =========================================================================
	// Part 1: Islands Light Theme (zh-Hans) — Main Multi-Tab, Settings, Project Structure
	// =========================================================================
	t.Run("light_theme", func(t *testing.T) {
		parent, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		p1 := filepath.Join(parent, "dj-entity-recognition")
		p2 := filepath.Join(parent, "nativeidea")
		p3 := filepath.Join(parent, "djeasyorder")

		writeSearchFixture(t, p1, "go.mod", "module example.com/entity\n\ngo 1.24\n")
		writeSearchFixture(t, p1, "recognizer.go", "package entity\n\ntype Entity struct {\n\tLabel string\n\tScore float64\n}\n")
		writeSearchFixture(t, p2, "go.mod", "module example.com/nativeidea\n\ngo 1.24\n")
		writeSearchFixture(t, p2, "pyproject.toml", "[project]\nname = 'nativeidea'\n")
		writeSearchFixture(t, p2, "main.go", `package main

import (
	"fmt"
	"time"
)

// ServerConfig holds runtime defaults.
type ServerConfig struct {
	Host    string
	Port    int
	Timeout time.Duration
}

// TODO: add graceful shutdown hook
func main() {
	cfg := ServerConfig{Host: "127.0.0.1", Port: 8080, Timeout: 5 * time.Second}
	fmt.Printf("Starting on %s:%d\n", cfg.Host, cfg.Port)
}
`)
		writeSearchFixture(t, p2, "app.py", `from dataclasses import dataclass

@dataclass
class User:
    name: str
    score: float = 99.5

def greet(user: User) -> str:
    """Return a formatted greeting string."""
    # FIXME: localize greeting template
    return f"Hello, {user.name}! Score={user.score:.1f}"

if __name__ == "__main__":
    print(greet(User("NativeIDEA")))
`)
		initAuditGitRepo(t, p2)
		// Modify main.go and add unversioned file for VCS color checks in Light Theme
		writeSearchFixture(t, p2, "notes.txt", "untracked draft note\n")

		writeSearchFixture(t, p3, "go.mod", "module example.com/order\n\ngo 1.24\n")
		writeSearchFixture(t, p3, "order.go", "package order\n\ntype Order struct {\n\tID string\n}\n")

		binDir := t.TempDir()
		pathTools := map[string]string{
			"ruff": makeFakeExecutable(t, binDir, "ruff"),
		}
		mgr, _ := newTestToolchainFixture(t, pathTools)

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
				w.toolchain = mgr
				w.setAppearance(islandsLight)
				trust := w.projectTrust.Get()
				if trust.Projects == nil {
					trust.Projects = map[string]bool{}
				}
				for _, dir := range []string{p1, p2, p3} {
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

		app.Post(func() { w.openProjectInTab(p2) })
		win.WaitFor("id:project-tabs", uiWait)
		win.WaitFor("id:folder-entries >> text:main.go", uiWait)
		win.DoublePress("id:folder-entries >> text:main.go")
		win.WaitFor("id:document-editor >> text:package main", uiWait)

		app.Post(func() { w.openProjectInTab(p3) })
		win.WaitFor("id:folder-entries >> text:order.go", uiWait)
		// Switch back to middle tab nativeidea so we see 3 tabs with active middle pill + hairlines
		win.Press("id:project-tabs >> role:tab nativeidea")
		win.WaitFor("id:folder-entries >> text:main.go", uiWait)
		win.WaitFor("id:git.branch >> text:main", uiWait)

		// Open app.py alongside main.go so we see multiple editor tabs + Go syntax highlighting
		win.DoublePress("id:folder-entries >> text:app.py")
		win.WaitFor("id:document-editor >> text:def greet", uiWait)
		win.WaitFor("id:editor-lsp.status", uiWait)

		// Dismiss missing-LSP balloon before clean captures so it doesn't sit behind dialogs
		if win.Exists("id:notifications.dismiss") {
			win.Press("id:notifications.dismiss")
			win.WaitForGone("id:notifications.balloon", uiWait)
		}

		// Capture Python in Light Theme + LSP status popup
		snap(mainWinTitle(), "light-theme-python-editor.png")
		win.Press("id:editor-lsp.status")
		win.WaitFor("id:editor-lsp.popup", uiWait)
		snap(mainWinTitle(), "light-theme-lsp-popup.png")
		win.Press("id:editor-lsp.status")
		win.WaitForGone("id:editor-lsp.popup", uiWait)

		// Switch to main.go for Go syntax highlighting + 3 project tabs
		win.Press("role:tab main.go")
		win.WaitFor("id:document-editor >> text:package main", uiWait)
		assertProjectTabBarGeometry(t, win, []string{"dj-entity-recognition", "nativeidea", "djeasyorder"}, 1)
		snap(mainWinTitle(), "light-theme-main-multitab.png")

		// Also verify tab 0 active shows hairline divider between tabs 1 & 2 in Light Theme
		win.Press("id:project-tabs >> role:tab dj-entity-recognition")
		win.WaitFor("id:folder-entries >> text:recognizer.go", uiWait)
		assertProjectTabBarGeometry(t, win, []string{"dj-entity-recognition", "nativeidea", "djeasyorder"}, 0)
		snap(mainWinTitle(), "light-theme-main-tab0-divider.png")
		win.Press("id:project-tabs >> role:tab nativeidea")
		win.WaitFor("id:folder-entries >> text:main.go", uiWait)

		// Switch to tab 0 first or stay on nativeidea; let's check both active pill + hairline dividers!
		// Capture Gear menu + Theme submenu in Light Theme
		win.Press("id:appearance.menu")
		win.WaitFor("id:toolbar.theme", uiWait)
		win.Press("id:toolbar.theme")
		win.WaitFor("id:toolbar.appearance.light", uiWait)
		snap(mainWinTitle(), "light-theme-gear-submenu.png")
		win.Press("id:toolbar.appearance.light")
		win.WaitForGone("id:toolbar.theme", uiWait)

		// Capture Project Structure dialog in Light Theme
		app.Post(func() { w.runAction(projectStructureActionID) })
		win.WaitFor("id:project-structure.dialog", uiWait)
		snap(mainWinTitle(), "light-theme-project-structure.png")
		win.Key("Escape")
		win.WaitForGone("id:project-structure.dialog", uiWait)

		// Capture Settings window in Light Theme: Appearance, Language Servers, Tools > Terminal
		win.Key("mod+,")
		settings := app.Surface("id:settings.window")
		settings.WaitFor("id:settings.appearance", uiWait)
		snap("设置", "light-theme-settings-appearance.png")

		app.Post(func() { w.showSettingsPage(languageServersSettingsPage) })
		settings.WaitFor("id:settings.languageServers.addCustom", uiWait)
		snap("设置", "light-theme-settings.png")

		app.Post(func() { w.showSettingsPage(terminalSettingsPage) })
		settings.WaitFor("id:settings.terminal.environment", uiWait)
		snap("设置", "light-theme-settings-terminal.png")

		settings.Press("id:settings.cancel")
		waitSettingsWindowClosed(app)
	})

	// =========================================================================
	// Part 2: Remaining Tool Windows & Context Menus (zh-Hans, Dark & Light)
	// =========================================================================
	t.Run("tool_windows_and_menus", func(t *testing.T) {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		writeSearchFixture(t, root, "go.mod", "module example.com/audit\n\ngo 1.24\n")
		writeSearchFixture(t, root, "main.go", `package main

import "fmt"

// TODO: refactor startup sequence
// FIXME: handle timeout cleanly
func main() {
	fmt.Println("NativeIDEA v0.1.58")
}
`)
		writeSearchFixture(t, root, "src/main/java/PingController.java", `import org.springframework.web.bind.annotation.*;
@RestController
@RequestMapping("/api/v1")
public class PingController {
    @GetMapping("/health")
    public String health() { return "ok"; }
    @PostMapping("/orders")
    public String createOrder() { return "created"; }
}
`)
		writeSearchFixture(t, root, "src/main/resources/application.properties", "server.port=8088\n")
		writeSearchFixture(t, root, "app.js", "function start() {\n  return compute();\n}\nfunction compute() { return 42; }\n")
		srcPath := filepath.ToSlash(filepath.Join(root, "app.js"))
		writeSearchFixture(t, root, "snap.cpuprofile", `{
			"nodes": [
				{"id": 1, "callFrame": {"functionName": "(root)", "url": "", "lineNumber": -1, "columnNumber": -1}, "children": [2]},
				{"id": 2, "callFrame": {"functionName": "start", "url": "file://`+srcPath+`", "lineNumber": 0, "columnNumber": 0}, "children": [3]},
				{"id": 3, "callFrame": {"functionName": "compute", "url": "file://`+srcPath+`", "lineNumber": 3, "columnNumber": 0}, "children": []}
			],
			"samples": [2, 3, 3, 3],
			"timeDeltas": [1500, 3000, 2500, 4000]
		}`)

		initGitFixture(t, root)
		execGit(t, root, "add", ".")
		execGit(t, root, "commit", "-qm", "Initial commit")
		execGit(t, root, "remote", "add", "origin", "https://github.com/acme/app.git")

		// Local modifications + unversioned file for Commit tool window
		writeSearchFixture(t, root, "main.go", `package main

import "fmt"

// TODO: refactor startup sequence
// FIXME: handle timeout cleanly
func main() {
	fmt.Println("NativeIDEA v0.1.58 — updated")
}
`)
		writeSearchFixture(t, root, "scratch_note.txt", "untracked file for commit audit\n")

		// Mock GitHub server for PRs / Issues / Actions
		ghSrv, _ := startMockGitHubIssuesActionsServer(t, "audit-tok")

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
				_ = w.githubPRAccount.Set(githubPRAccountPrefs{Host: "github.com", APIBaseURL: ghSrv.URL, Login: "alice"})
				openTrustedFixture(t, w, root)
				return w.view()
			})
		}, nsgotest.Size(1280, 800), nsgotest.PendingAlerts())

		win := app.Surface("id:workbench")
		win.WaitFor("id:folder-entries >> text:main.go", uiWait)
		win.WaitFor("id:git.head", uiWait)

		// Open main.go and app.js so we have 2 editor tabs
		win.DoublePress("id:folder-entries >> text:main.go")
		win.WaitFor("id:document-editor >> text:package main", uiWait)
		win.DoublePress("id:folder-entries >> text:app.js")
		win.WaitFor("id:document-editor >> text:function compute", uiWait)

		// Dismiss missing-LSP balloon so tool window captures are clean
		if win.Exists("id:notifications.dismiss") {
			win.Press("id:notifications.dismiss")
			win.WaitForGone("id:notifications.balloon", uiWait)
		}

		// 1. Context Menus: Project Tree & Editor Tab (Dark + Light)
		win.RightClick("id:folder-entries >> text:main.go")
		win.WaitFor("id:"+popupMenuID, uiWait)
		win.WaitFor("id:"+popupMenuID+" >> text:新建", uiWait)
		win.WaitFor("id:"+popupMenuID+" >> text:部署", uiWait)
		if b := win.Find("id:" + popupMenuID).Bounds(); b.Origin.Y+b.Size.Height > 800 {
			t.Fatalf("project tree context menu overflows window bottom: %+v", b)
		}
		snap(mainWinTitle(), "context-menu-project-tree.png")
		win.Key("Escape")
		win.WaitForGone("id:"+popupMenuID, uiWait)

		win.RightClick("role:tab main.go")
		win.WaitFor("id:"+popupMenuID, uiWait)
		win.WaitFor("id:"+popupMenuID+" >> text:部署", uiWait)
		if b := win.Find("id:" + popupMenuID).Bounds(); b.Origin.Y+b.Size.Height > 800 {
			t.Fatalf("editor tab context menu overflows window bottom: %+v", b)
		}
		snap(mainWinTitle(), "context-menu-editor-tab.png")
		win.Key("Escape")
		win.WaitForGone("id:"+popupMenuID, uiWait)

		// 2. Commit tool window (Dark & Light)
		app.Post(func() { w.runAction(commitToolID) })
		win.WaitFor("id:commit-changes >> text:main.go", uiWait)
		win.Press("id:commit-changes >> text:main.go")
		// Verify Commit + Commit and Push + Options gear stay on one row
		applyY := win.Find("id:commit.apply").Bounds().Origin.Y
		pushY := win.Find("id:commit.push").Bounds().Origin.Y
		optsY := win.Find("id:commit.options").Bounds().Origin.Y
		if abs := applyY - pushY; abs < -4 || abs > 4 {
			t.Fatalf("commit buttons wrapped onto multiple lines: applyY=%.1f pushY=%.1f", applyY, pushY)
		}
		if abs := applyY - optsY; abs < -6 || abs > 6 {
			t.Fatalf("commit options gear wrapped onto second line: applyY=%.1f optsY=%.1f", applyY, optsY)
		}
		snap(mainWinTitle(), "toolwindow-commit.png")

		app.Post(func() { w.setAppearance(islandsLight) })
		win.WaitUntil(uiWait, func() bool { return win.Find("id:workbench").Style.Background == core.RGB(0xe9eaee) })
		snap(mainWinTitle(), "toolwindow-commit-light.png")
		app.Post(func() { w.setAppearance(islandsDark) })
		win.WaitUntil(uiWait, func() bool { return win.Find("id:workbench").Style.Background == core.RGB(0x26282c) })

		// Hide Commit
		app.Post(func() {
			if tree := w.project.Get(); tree != nil {
				w.hideDock(tree, commitPaneID)
			}
		})

		// 3. GitHub Issues / Actions tabs
		app.Post(func() {
			tree := w.project.Get()
			if tree.git.pullRequests == nil {
				tree.git.pullRequests = newGitPRSession(w.cx)
			}
			tree.git.pullRequests.fallbackToken = "audit-tok"
			w.showGitTab(tree, gitTab{kind: gitIssuesTab})
		})
		win.WaitFor("id:git-issues.detail >> text:Support Actions logs", uiWait)
		snap(mainWinTitle(), "toolwindow-github-issues.png")
		win.Press("id:git-actions.tab")
		win.WaitFor("id:git-actions.logs-scroll >> text:Running go test", uiWait)
		snap(mainWinTitle(), "toolwindow-github-actions.png")
		app.Post(func() {
			if tree := w.project.Get(); tree != nil {
				w.hideDock(tree, gitPaneID)
			}
		})

		// 4. Debug tool window with realistic paused session (Frames, Variables, Watches, Memory, Disassembly)
		app.Post(func() {
			tree := w.project.Get()
			ctx, cancel := context.WithCancel(tree.tools)
			session := &goDebugSession{
				config:           goRunConfig{ID: "go:audit-debug", Name: "go build main.go", TypeID: "cmake-app"},
				adapterID:        "cpp-codelldb",
				ctx:              ctx,
				executionConsole: newExecutionConsole(w.cx),
				status:           core.NewSignal(w.cx, "Paused at main.go:8"),
				active:           core.NewSignal(w.cx, true),
				client:           core.NewSignal(w.cx, (*godebug.Client)(nil)),
				stopped: core.NewSignal(w.cx, &goDebugStop{
					thread:        1,
					stoppedThread: 1,
					reason:        "breakpoint",
					threads: []dap.Thread{
						{Id: 1, Name: "main goroutine"},
						{Id: 2, Name: "worker-pool"},
					},
					frames: []dap.StackFrame{
						{Id: 100, Name: "main.main", Line: 8, Column: 2, Source: &dap.Source{Name: "main.go", Path: filepath.Join(root, "main.go")}},
						{Id: 101, Name: "runtime.main", Line: 272, Column: 1, Source: &dap.Source{Name: "proc.go", Path: "/usr/local/go/src/runtime/proc.go"}},
					},
				}),
				verification: core.NewSignalFunc(w.cx, godebug.BreakpointVerification{}, nil),
				lastStop:     core.NewSignal(w.cx, (*goDebugStop)(nil)),
				vars: core.NewSignalFunc(w.cx, []dap.Variable{
					{Name: "cfg", Type: "main.ServerConfig", Value: `{Host: "127.0.0.1", Port: 8080}`, VariablesReference: 1},
					{Name: "count", Type: "int", Value: "42"},
					{Name: "active", Type: "bool", Value: "true"},
				}, nil),
				frame:      core.NewSignal(w.cx, 0),
				consoleTab: core.NewSignal(w.cx, false),
				pinned:     core.NewSignal(w.cx, false),
				cancel:     cancel,
				done:       make(chan struct{}),
			}
			session.executionConsole.appendOutput([]runOutput{{text: "Starting debugger...\nBreakpoint hit at main.go:8\n"}})
			tree.debug.tabs.Set(append(slices.Clone(tree.debug.tabs.Get()), session))
			tree.debug.session.Set(session)
			tree.docks.show(debugPaneID)
		})
		win.WaitFor("id:debug-tool-window", uiWait)
		snap(mainWinTitle(), "toolwindow-debug.png")

		// Light Theme check on Debug tool window too
		app.Post(func() { w.setAppearance(islandsLight) })
		win.WaitUntil(uiWait, func() bool { return win.Find("id:workbench").Style.Background == core.RGB(0xe9eaee) })
		snap(mainWinTitle(), "toolwindow-debug-light.png")
		app.Post(func() {
			w.setAppearance(islandsDark)
			if tree := w.project.Get(); tree != nil {
				w.hideDock(tree, debugPaneID)
			}
		})
		win.WaitUntil(uiWait, func() bool { return win.Find("id:workbench").Style.Background == core.RGB(0x26282c) })

		// 5. Run & Coverage tool windows
		app.Post(func() {
			tree := w.project.Get()
			tree.docks.show(runPaneID)
		})
		win.WaitFor("id:run-tool-window", uiWait)
		snap(mainWinTitle(), "toolwindow-run.png")
		app.Post(func() {
			tree := w.project.Get()
			w.hideDock(tree, runPaneID)
			tree.docks.show(coveragePaneID)
		})
		win.WaitFor("id:coverage-tool-window", uiWait)
		snap(mainWinTitle(), "toolwindow-coverage.png")
		app.Post(func() {
			if tree := w.project.Get(); tree != nil {
				w.hideDock(tree, coveragePaneID)
			}
		})

		// 6. Services + Endpoints tool windows
		app.Post(func() {
			tree := w.project.Get()
			tree.services.showGroup(servicesGroupSpring)
			w.runAction(servicesToolID)
		})
		win.WaitFor("id:services-tool-window", uiWait)
		win.WaitFor("id:services.tree", uiWait)
		win.Press("id:services.tree.row.group:spring-boot")
		win.WaitFor("id:services.spring.panel", uiWait)
		snap(mainWinTitle(), "toolwindow-services.png")

		app.Post(func() { w.runAction(endpointsToolID) })
		win.WaitFor("id:endpoints-tool-window", uiWait)
		win.WaitFor(`id:endpoints.list >> text:"/api/v1/health"`, uiWait)
		snap(mainWinTitle(), "toolwindow-services-endpoints.png")
		app.Post(func() {
			if tree := w.project.Get(); tree != nil {
				w.hideDock(tree, servicesPaneID)
				w.hideDock(tree, endpointsPaneID)
			}
		})

		// 7. Profiler + Plots + Jupyter Variables tool windows
		app.Post(func() {
			tree := w.project.Get()
			w.openProfileSnapshot(tree, "snap.cpuprofile")
			pngBytes := makePNGBytes(t, 120, 80, color.NRGBA{R: 56, G: 113, B: 225, A: 255}, color.NRGBA{R: 110, G: 190, B: 130, A: 255})
			w.addCapturedPlot(tree, workspace.PlotFigure{
				Title:  "loss_curve.png",
				Format: "png",
				Data:   pngBytes,
				Source: "train.py",
			})
			tree.jupyter.used.Set(true)
			tree.jupyter.connected.Set(true)
			tree.jupyter.variables.Set([]workspace.JupyterVariable{
				{Name: "df", Type: "DataFrame", Shape: "(1280, 14)", Value: "id, price, score..."},
				{Name: "lr", Type: "float", Value: "0.0003"},
			})
		})
		win.WaitFor("id:profiler-tool-window", uiWait)
		win.WaitFor("id:plots-tool-window", uiWait)
		win.WaitUntil(uiWait, func() bool { return win.Find("id:plots.zoomLabel").Text == "适应" })
		snap(mainWinTitle(), "toolwindow-profiler-plots.png")

		app.Post(func() {
			tree := w.project.Get()
			w.hideDock(tree, profilerPaneID)
			w.hideDock(tree, plotsPaneID)
			w.runAction(jupyterVarsToolID)
		})
		win.WaitFor("id:jupyter-variables-tool-window", uiWait)
		win.WaitFor("id:jupyterVars.row.df >> text:id, price, score...", uiWait)
		snap(mainWinTitle(), "toolwindow-jupyter-vars.png")
		app.Post(func() {
			if tree := w.project.Get(); tree != nil {
				w.hideDock(tree, jupyterVarsPaneID)
			}
		})

		// 8. Terminal, Bookmarks, TODO, Notifications tool windows
		app.Post(func() {
			tree := w.project.Get()
			w.updateBookmarks(tree, []sourceBookmark{
				{Path: "main.go", Line: 7, Mnemonic: "1"},
				{Path: "app.js", Line: 2},
			})
			w.notify(tree, icons.Info, "构建已完成", "所有目标编译成功（耗时 1.2s）。")
			w.notify(tree, icons.Warning, "检测到未跟踪文件", "scratch_note.txt 尚未添加到 Git。")
		})
		win.Press("id:terminal.toggle")
		win.WaitFor("id:terminal-tool-window", uiWait)
		snap(mainWinTitle(), "toolwindow-terminal.png")

		app.Post(func() {
			tree := w.project.Get()
			w.hideDock(tree, terminalPaneID)
			w.runAction(bookmarksToolID)
			w.runAction(todoToolID)
			w.toggleNotifications()
		})
		win.WaitFor("id:todo-tool-window >> text:refactor", uiWait)
		win.Press("id:todo.items >> text:refactor")
		win.WaitFor("id:todo.preview >> text:refactor", uiWait)
		snap(mainWinTitle(), "toolwindow-bookmarks-todo-notif.png")
	})
}
