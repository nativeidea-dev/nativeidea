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

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestRound3ThemesAndEdgeCasesAuditMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}
	outDir := os.Getenv("NATIVEIDEA_ROUND3_AUDIT_DIR")
	if outDir == "" {
		t.Skip("set NATIVEIDEA_ROUND3_AUDIT_DIR to capture Round 3 audit screenshots")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}

	mainWinTitle := func(t *testing.T, substr string) string {
		t.Helper()
		ordered, _ := inspectAppKitWindows(t)
		if substr != "" {
			for i := len(ordered) - 1; i >= 0; i-- {
				win := ordered[i]
				if win.visible && win.parent == 0 && strings.Contains(win.title, substr) {
					return win.title
				}
			}
		}
		for i := len(ordered) - 1; i >= 0; i-- {
			win := ordered[i]
			if win.visible && win.parent == 0 && win.title != "" && win.title != "Settings" && win.title != "设置" {
				return win.title
			}
		}
		for i := len(ordered) - 1; i >= 0; i-- {
			win := ordered[i]
			if win.visible && win.parent == 0 {
				return win.title
			}
		}
		return ""
	}
	snap := func(t *testing.T, title, filename string) {
		t.Helper()
		time.Sleep(240 * time.Millisecond)
		captureWindowWithOverlaysPNG(t, title, filepath.Join(outDir, filename))
	}

	// =========================================================================
	// Part 1: High Contrast, Solarized Light, and Solarized Dark Themes (zh-Hans)
	// =========================================================================
	t.Run("built_in_themes", func(t *testing.T) {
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
`)
		initAuditGitRepo(t, p2)
		writeSearchFixture(t, p2, "notes.txt", "untracked draft note\n")

		writeSearchFixture(t, p3, "go.mod", "module example.com/order\n\ngo 1.24\n")
		writeSearchFixture(t, p3, "order.go", "package order\n\ntype Order struct {\n\tID string\n}\n")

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
				w.setAppearance(highContrast)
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
		win.Press("id:project-tabs >> role:tab nativeidea")
		win.WaitFor("id:folder-entries >> text:main.go", uiWait)
		win.DoublePress("id:folder-entries >> text:app.py")
		win.WaitFor("id:document-editor >> text:def greet", uiWait)
		win.Press("role:tab main.go")
		win.WaitFor("id:document-editor >> text:package main", uiWait)

		if win.Exists("id:notifications.dismiss") {
			win.Press("id:notifications.dismiss")
			win.WaitForGone("id:notifications.balloon", uiWait)
		}

		themes := []struct {
			setting appearanceSetting
			prefix  string
		}{
			{highContrast, "theme-high-contrast"},
			{solarizedLight, "theme-solarized-light"},
			{solarizedDark, "theme-solarized-dark"},
		}
		for _, tc := range themes {
			app.Post(func() { w.setAppearance(tc.setting) })
			win.WaitUntil(uiWait, func() bool { return w.currentAppearance() == tc.setting })
			// Switch editor tab back and forth to force a full macOS AppKit commit under the new palette.
			win.Press("role:tab app.py")
			win.WaitFor("id:document-editor >> text:def greet", uiWait)
			win.Press("role:tab main.go")
			win.WaitFor("id:document-editor >> text:package main", uiWait)
			snap(t, mainWinTitle(t, "nativeidea"), tc.prefix+"-main.png")

			// Project Structure dialog
			app.Post(func() { w.runAction(projectStructureActionID) })
			win.WaitFor("id:project-structure.dialog", uiWait)
			snap(t, mainWinTitle(t, "nativeidea"), tc.prefix+"-project-structure.png")
			win.Key("Escape")
			win.WaitForGone("id:project-structure.dialog", uiWait)

			// Settings: Appearance + Language Servers
			win.Key("mod+,")
			settings := app.Surface("id:settings.window")
			app.Post(func() { w.showSettingsPage(appearanceSettingsPage) })
			settings.WaitFor("id:settings.appearance", uiWait)
			snap(t, "设置", tc.prefix+"-settings-appearance.png")
			app.Post(func() { w.showSettingsPage(languageServersSettingsPage) })
			settings.WaitFor("id:settings.languageServers.addCustom", uiWait)
			snap(t, "设置", tc.prefix+"-settings-lsp.png")
			settings.Press("id:settings.cancel")
			waitSettingsWindowClosed(app)
		}
	})

	// =========================================================================
	// Part 2: 3-Way Merge, Git Blame, Local History, Worktrees, PRs, Clone & Settings
	// =========================================================================
	t.Run("merge_vcs_dialogs_settings", func(t *testing.T) {
		baseDir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		root := filepath.Join(baseDir, "merge-audit")
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		initGitFixture(t, root)
		writeSearchFixture(t, root, "go.mod", "module example.com/mergeaudit\n\ngo 1.24\n")
		writeSearchFixture(t, root, "main.go", `package main

import "fmt"

// Config holds server defaults.
type Config struct {
	Host string
	Port int
}

func main() {
	cfg := Config{Host: "127.0.0.1", Port: 8080}
	fmt.Println(cfg.Host, cfg.Port)
}
`)
		writeSearchFixture(t, root, "notes.txt", "head base\ncontext A\nvalue base\ncontext B\nfooter base\n")
		execGit(t, root, "add", ".")
		execGit(t, root, "commit", "-qm", "Baseline commit")
		execGit(t, root, "remote", "add", "origin", "https://github.com/acme/app.git")

		// Add second commit on main.go for Git Blame color variety
		writeSearchFixture(t, root, "main.go", `package main

import "fmt"

// Config holds server defaults.
type Config struct {
	Host string
	Port int
	TLS  bool
}

func main() {
	cfg := Config{Host: "0.0.0.0", Port: 8443, TLS: true}
	fmt.Printf("listening on %s:%d (tls=%v)\n", cfg.Host, cfg.Port, cfg.TLS)
}
`)
		execGit(t, root, "commit", "-qam", "Enable TLS config")

		// Create topic branch & conflict on notes.txt
		execGit(t, root, "switch", "-qc", "topic")
		writeSearchFixture(t, root, "notes.txt", "head base\ncontext A\nvalue topic\ncontext B\nfooter topic\n")
		execGit(t, root, "commit", "-qam", "Topic changes")
		execGit(t, root, "switch", "-q", "main")
		writeSearchFixture(t, root, "notes.txt", "head main\ncontext A\nvalue main\ncontext B\nfooter base\n")
		execGit(t, root, "commit", "-qam", "Main changes")

		// Create a secondary git worktree so Worktrees tab shows rich rows
		wtDir := filepath.Join(t.TempDir(), "wt-feature")
		execGit(t, root, "worktree", "add", "-q", "-b", "feature/audit", wtDir)

		// Trigger merge conflict
		execGitConflict(t, root, "merge", "--no-edit", "topic")

		// Mock GitHub PR server
		prSrv, _ := startMockGitHubPRServer(t, "audit-pr-tok", true)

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
				_ = w.githubPRAccount.Set(githubPRAccountPrefs{Host: "github.com", APIBaseURL: prSrv.URL, Login: "alice"})
				openTrustedFixture(t, w, root)
				return w.view()
			})
		}, nsgotest.Size(1280, 800), nsgotest.PendingAlerts())

		win := app.Surface("id:workbench")
		win.WaitFor("id:folder-entries >> text:main.go", uiWait)
		win.WaitFor("id:git.head", uiWait)

		if win.Exists("id:notifications.dismiss") {
			win.Press("id:notifications.dismiss")
			win.WaitForGone("id:notifications.balloon", uiWait)
		}

		// 1. 3-Way Merge Conflict Editor
		app.Post(func() { w.openGitMerge(w.project.Get(), "notes.txt") })
		win.WaitFor("id:git-merge.yours >> text:value main", uiWait)
		win.WaitFor("id:git-merge.result >> text:value base", uiWait)
		win.WaitFor("id:git-merge.theirs >> text:value topic", uiWait)
		snap(t, mainWinTitle(t, "merge-audit"), "three-way-merge.png")

		// Also check 3-Way Merge in Light Theme!
		app.Post(func() { w.setAppearance(islandsLight) })
		win.WaitUntil(uiWait, func() bool { return w.currentAppearance() == islandsLight })
		win.WaitFor("id:git-merge.yours", uiWait)
		snap(t, mainWinTitle(t, "merge-audit"), "three-way-merge-light.png")
		app.Post(func() { w.setAppearance(islandsDark) })
		win.WaitUntil(uiWait, func() bool { return w.currentAppearance() == islandsDark })

		// Close merge tab & abort merge cleanly so repo is clean for blame/worktrees
		app.Post(func() {
			if active := w.active.Get(); active != nil {
				w.runTabAction(closeTabID, active)
			}
		})
		win.WaitForGone("id:git-merge", uiWait)

		// 2. Git Blame / Annotate gutter
		win.DoublePress("id:folder-entries >> text:main.go")
		win.WaitFor("id:document-editor >> text:listening on", uiWait)
		app.Post(func() { w.runAction(gitAnnotateID) })
		win.WaitFor("id:editor-git-annotations", uiWait)
		time.Sleep(350 * time.Millisecond)
		snap(t, mainWinTitle(t, "merge-audit"), "git-blame-annotate.png")
		// Turn off annotate
		app.Post(func() { w.runAction(gitAnnotateID) })

		// 3. Local History window
		app.Post(func() {
			tree := w.project.Get()
			now := time.Now()
			limit := workspace.LocalHistoryLimit{Days: 5, Megabytes: 64}
			_ = tree.localHistory.Record("main.go", "package main\n\nfunc main() {\n\tprintln(\"v1\")\n}\n", now.Add(-15*time.Minute), limit)
			_ = tree.localHistory.Record("main.go", "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"v2\")\n}\n", now.Add(-5*time.Minute), limit)
			w.showLocalHistory(tree, "main.go")
		})
		time.Sleep(500 * time.Millisecond)
		lh := app.Surface("id:local-history.window")
		lh.WaitFor("id:local-history.revisions", uiWait)
		lh.WaitFor("id:local-history.diff", uiWait)
		time.Sleep(250 * time.Millisecond)
		ordered, _ := inspectAppKitWindows(t)
		for _, ow := range ordered {
			if ow.visible && strings.Contains(ow.title, "main.go") && ow.title != mainWinTitle(t, "merge-audit") {
				snap(t, ow.title, "local-history.png")
				break
			}
		}
		lh.Key("Escape")

		// 4. Git Worktrees tab
		app.Post(func() {
			w.showGitTab(w.project.Get(), gitTab{kind: gitWorktreesTab})
		})
		win.WaitFor("id:git-worktrees.tree >> text:wt-feature >> nth=0", uiWait)
		snap(t, mainWinTitle(t, "merge-audit"), "toolwindow-worktrees.png")

		// 5. GitHub Pull Requests tab
		app.Post(func() {
			tree := w.project.Get()
			if tree.git.pullRequests == nil {
				tree.git.pullRequests = newGitPRSession(w.cx)
			}
			tree.git.pullRequests.fallbackToken = "audit-pr-tok"
			w.showGitTab(tree, gitTab{kind: gitPullRequestsTab})
		})
		win.WaitFor("id:git-pr.list", uiWait)
		time.Sleep(400 * time.Millisecond)
		snap(t, mainWinTitle(t, "merge-audit"), "toolwindow-prs.png")

		// 6. Clone Repository dialog
		app.Post(func() { w.runAction(cloneProjectID) })
		win.WaitFor("id:clone-project.dialog", uiWait)
		snap(t, mainWinTitle(t, "merge-audit"), "dialog-clone.png")
		win.Key("Escape")
		win.WaitForGone("id:clone-project.dialog", uiWait)

		// 7. Settings pages: Remote Development, Sync, Keymap (+ record popup), Code Style, Live Templates, File Types, Inlay Hints, Schemas & DTDs
		win.Key("mod+,")
		settings := app.Surface("id:settings.window")
		app.Post(func() { w.showSettingsPage(appearanceSettingsPage) })
		settings.WaitFor("id:settings.appearance", uiWait)

		pages := []struct {
			page   string
			waitID string
			file   string
		}{
			{remoteDevelopmentSettingsPage, "id:settings.remoteDevelopment.hostKind", "dialog-remote.png"},
			{settingsSyncPage, "id:settings.sync.statusCard", "settings-sync.png"},
			{keymapSettingsPage, "id:settings.keymap", "settings-keymap.png"},
			{codeStyleSettingsPage, "id:settings.codeStyle", "settings-code-style.png"},
			{liveTemplatesSettingsPage, "id:settings.liveTemplates.split", "settings-live-templates.png"},
			{fileTypesSettingsPage, "id:settings.recognized", "settings-file-types.png"},
			{inlayHintsSettingsPage, "id:settings.inlayHints.enabled", "settings-inlay-hints.png"},
			{schemasAndDTDsSettingsPage, "id:settings.jsonSchemas.add", "settings-schemas-dtd.png"},
		}
		for _, pg := range pages {
			app.Post(func() { w.showSettingsPage(pg.page) })
			settings.WaitFor(pg.waitID, uiWait)
			snap(t, "设置", pg.file)
			if pg.page == keymapSettingsPage {
				settings.Press(`id:settings.keymap.actions >> role:treeitem "全部保存"`)
				time.Sleep(100 * time.Millisecond)
				settings.Press("id:settings.keymap.add")
				settings.WaitFor("id:settings.keymap.record", uiWait)
				snap(t, "设置", "settings-keymap-record.png")
				settings.Press("id:settings.keymap.recordCancel")
				settings.WaitForGone("id:settings.keymap.record", uiWait)
			}
		}
		settings.Press("id:settings.cancel")
		waitSettingsWindowClosed(app)
	})

	// =========================================================================
	// Part 3: Untrusted Project Banner & Trust Dialog
	// =========================================================================
	t.Run("untrusted_project", func(t *testing.T) {
		baseDir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		root := filepath.Join(baseDir, "untrusted-demo")
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		writeSearchFixture(t, root, "go.mod", "module example.com/untrusted\n\ngo 1.24\n")
		writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {\n\tprintln(\"hello untrusted\")\n}\n")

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
				// Mark project explicitly untrusted (restricted preview mode)
				trust := w.projectTrust.Get()
				if trust.Projects == nil {
					trust.Projects = map[string]bool{}
				}
				trust.Projects[root] = false
				trust.Initialized = true
				_ = w.projectTrust.Set(trust)
				w.openProject(root)
				return w.view()
			})
		}, nsgotest.Size(1280, 800), nsgotest.PendingAlerts())

		win := app.Surface("id:workbench")
		win.WaitFor("id:project-trust.banner", uiWait)
		win.WaitFor("id:folder-entries >> text:main.go", uiWait)
		win.DoublePress("id:folder-entries >> text:main.go")
		win.WaitFor("id:document-editor >> text:hello untrusted", uiWait)
		snap(t, mainWinTitle(t, "untrusted-demo"), "untrusted-project-banner.png")

		// Click Trust Project button on banner -> verify trust confirmation dialog
		win.Press("id:project.trust")
		win.WaitFor("id:project-trust.dialog", uiWait)
		snap(t, mainWinTitle(t, "untrusted-demo"), "untrusted-project-dialog.png")

		// Click Trust Project in dialog -> verify banner disappears!
		win.Press("id:project-trust.accept")
		win.WaitForGone("id:project-trust.dialog", uiWait)
		win.WaitForGone("id:project-trust.banner", uiWait)
	})

	// =========================================================================
	// Part 4: Subversion (SVN) Tool Window & Settings
	// =========================================================================
	t.Run("subversion", func(t *testing.T) {
		wcRoot, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		binDir := t.TempDir()
		if err := os.Mkdir(filepath.Join(wcRoot, ".svn"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeSearchFixture(t, wcRoot, "app.go", "package main\n\nfunc main() {}\n")
		fakeSVN := writeWorkbenchFakeSVN(t, binDir)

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
				openTrustedFixture(t, w, wcRoot)
				return w.view()
			})
		}, nsgotest.Size(1280, 800), nsgotest.PendingAlerts())

		win := app.Surface("id:workbench")
		win.WaitFor("id:folder-entries >> text:app.go", uiWait)

		win.Key("mod+,")
		settings := app.Surface("id:settings.window")
		app.Post(func() { w.showSettingsPage(svnSettingsPage) })
		settings.WaitFor("id:settings.svn.executable", uiWait)
		settings.Focus("id:settings.svn.executable")
		settings.Commit("id:settings.svn.executable", fakeSVN)
		settings.Press("id:settings.svn.test")
		settings.WaitFor("id:settings.svn >> text:svn 1.14.3", uiWait)
		snap(t, "设置", "settings-svn.png")
		settings.Press("id:settings.ok")
		waitSettingsWindowClosed(app)

		app.Post(func() { w.runAction(svnToolID) })
		win.WaitFor("id:svn-tool-window", uiWait)
		win.WaitFor("id:svn.changes-list >> text:app.go", uiWait)
		snap(t, mainWinTitle(t, ""), "toolwindow-svn.png")
	})

	// =========================================================================
	// Part 5: Narrow Viewport 960x640 Stress Test
	// =========================================================================
	t.Run("narrow_960x640", func(t *testing.T) {
		parent, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		p1 := filepath.Join(parent, "enterprise-distributed-entity-recognition-service")
		p2 := filepath.Join(parent, "nativeidea-cross-platform-workbench")
		p3 := filepath.Join(parent, "order-fulfillment-analytics-pipeline")

		writeSearchFixture(t, p1, "go.mod", "module example.com/p1\n\ngo 1.24\n")
		writeSearchFixture(t, p1, "very_long_service_handler_implementation.go", "package p1\n\nfunc Handle() {}\n")
		writeSearchFixture(t, p2, "go.mod", "module example.com/p2\n\ngo 1.24\n")
		writeSearchFixture(t, p2, "workbench_narrow_viewport_controller.go", "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"compact 960x640 layout check\")\n}\n")
		writeSearchFixture(t, p2, "configuration_schema_validator.go", "package main\n\nfunc Validate() bool { return true }\n")
		initAuditGitRepo(t, p2)
		writeSearchFixture(t, p3, "go.mod", "module example.com/p3\n\ngo 1.24\n")
		writeSearchFixture(t, p3, "pipeline.go", "package p3\n\nfunc Run() {}\n")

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
		}, nsgotest.Size(960, 640), nsgotest.PendingAlerts())

		win := app.Surface("id:workbench")
		win.WaitFor("id:folder-entries >> text:very_long_service_handler_implementation.go", uiWait)
		app.Post(func() { w.openProjectInTab(p2) })
		win.WaitFor("id:project-tabs", uiWait)
		win.WaitFor("id:folder-entries >> text:workbench_narrow_viewport_controller.go", uiWait)
		win.DoublePress("id:folder-entries >> text:workbench_narrow_viewport_controller.go")
		win.WaitFor("id:document-editor >> text:compact 960x640", uiWait)
		win.DoublePress("id:folder-entries >> text:configuration_schema_validator.go")
		win.WaitFor("id:document-editor >> text:Validate", uiWait)
		app.Post(func() { w.openProjectInTab(p3) })
		win.WaitFor("id:folder-entries >> text:pipeline.go", uiWait)
		win.Press("id:project-tabs >> role:tab nativeidea-cross-platform-workbench")
		win.WaitFor("id:folder-entries >> text:workbench_narrow_viewport_controller.go", uiWait)

		// Open Git tool window at the bottom too to stress vertical + horizontal space
		app.Post(func() { w.runAction(gitToolID) })
		win.WaitFor("id:git-log-commits", uiWait)

		if win.Exists("id:notifications.dismiss") {
			win.Press("id:notifications.dismiss")
			win.WaitForGone("id:notifications.balloon", uiWait)
		}
		snap(t, mainWinTitle(t, "nativeidea-cross-platform-workbench"), "narrow-960x640-main.png")
	})
}
