//go:build darwin

package workbench

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/base/terminal"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

type captureTarget interface {
	Settle()
	Capture() image.Image
}

func saveMacOSShot(t *testing.T, target captureTarget, dir, filename string) {
	t.Helper()
	target.Settle()
	shot := target.Capture()
	if captureIsBlack(shot) {
		window := orderWelcomeCaptureWindow(t, 0, "")
		defer orderWelcomeCaptureWindow(t, window, "")
		target.Settle()
		shot = target.Capture()
	}
	if captureIsBlack(shot) {
		t.Fatalf("captured black bitmap for %s", filename)
	}
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	dest := filepath.Join(dir, filename)
	f, err := os.Create(dest)
	if err != nil {
		t.Fatalf("create %s: %v", dest, err)
	}
	if err := png.Encode(f, shot); err != nil {
		f.Close()
		t.Fatalf("encode %s: %v", dest, err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close %s: %v", dest, err)
	}
	t.Logf("saved macOS verification screenshot: %s (%dx%d)", dest, shot.Bounds().Dx(), shot.Bounds().Dy())
}

// TestNSGo06NativeAPIsVisualMacOS runs real macOS native windows verifying and
// capturing screenshots of the NSGo v0.6.0 native capabilities.
func TestNSGo06NativeAPIsVisualMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("macOS native window verification test")
	}
	shotDir := os.Getenv("NATIVEIDEA_NSGO_06_SHOT_DIR")

	t.Run("terminal-search-with", func(t *testing.T) {
		root := t.TempDir()
		writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {\n\tprintln(\"hello\")\n}\n")

		var w *workbench
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			cx.ProvideStorage(t.Name(), 0)
			cx.Storage().Clear()
			cx.SetLocale("en")
			w = newWorkbench(cx)
			w.storeSetting(w.appearance.Set(islandsDark))
			w.terminalPreferences.Update(func(p terminalPreferences) terminalPreferences {
				p.DisableIntegration = true
				return p
			})
			openTrustedFixture(t, w, root)
			return w.view()
		}, nsgotest.Size(1120, 740), nsgotest.PendingAlerts())

		app.DoublePress("id:folder-entries >> text:main.go")
		app.WaitFor("id:document-editor", uiWait)

		app.Post(func() { w.openTerminal(w.project.Get()) })
		app.WaitFor("id:terminal-session", uiWait)

		var session *terminal.Terminal
		app.WaitUntil(uiWait, func() bool {
			app.Post(func() {
				if tree := w.project.Get(); tree != nil && tree.terminals != nil {
					if tab := tree.terminals.active.Get(); tab != nil {
						session = tab.terminal.Get()
					}
				}
			})
			return session != nil
		})
		app.WaitUntil(5*time.Second, func() bool { return session.Pid() > 0 })
		session.Feed([]byte("\r\n$ go test ./...\r\nmain.go:4:2: err-101 sample warning\r\nmain.go:4:2: err-204 sample error\r\nPASS ok nativeidea 0.14s\r\n"))
		app.Settle()

		app.RightClick("id:terminal-session")
		chooseWorkbenchMenu(app, "Find in Terminal")
		app.WaitFor("id:terminal.find.query", uiWait)
		app.Press("id:terminal.find.regex")
		app.Type("id:terminal.find.query", "err-[0-9]+")
		app.WaitUntil(uiWait, func() bool { return session.SearchStatus().Total == 2 })

		saveMacOSShot(t, app, shotDir, "terminal-search-with.png")
	})

	t.Run("run-console-and-lsp-rowtype", func(t *testing.T) {
		root := t.TempDir()
		writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {\n\tprintln(\"ok\")\n}\n")

		var w *workbench
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			cx.ProvideStorage(t.Name(), 0)
			cx.Storage().Clear()
			cx.SetLocale("en")
			w = newWorkbench(cx)
			w.storeSetting(w.appearance.Set(islandsDark))
			openTrustedFixture(t, w, root)
			return w.view()
		}, nsgotest.Size(1120, 740), nsgotest.PendingAlerts())
		waitProjectOpen(t, app, w)

		var sb strings.Builder
		for i := range 60 {
			if i%6 == 1 || i%6 == 2 {
				fmt.Fprintf(&sb, "runtime.internalStackFrame_%02d()\n", i)
			} else {
				fmt.Fprintf(&sb, "[INFO] step %02d completed cleanly\n", i)
			}
		}
		app.Post(func() {
			tree := w.project.Get()
			console := newExecutionConsole(w.cx)
			console.applyPreferences(consolePreferences{
				FoldPatterns: []string{"runtime.internalStackFrame"},
			})
			session := &goExecution{
				executionConsole: console,
				config:           goRunConfig{ID: "run:visual", Name: "go test ./..."},
				active:           core.NewSignal(w.cx, false),
				failed:           core.NewSignal(w.cx, false),
				pinned:           core.NewSignal(w.cx, false),
				status:           core.NewSignal(w.cx, ""),
				change:           core.NewSignal(w.cx, uint64(0)),
				selectedTest:     core.NewSignal(w.cx, ""),
				tests:            make(map[string]*goTestResult),
				build:            core.NewSignal(w.cx, (*goBuildResult)(nil)),
			}
			tree.executions.tabs.Set([]*goExecution{session})
			tree.executions.run.Set(session)
			tree.docks.show(runPaneID)
			session.appendOutput([]runOutput{{stream: workspace.GoStdout, text: sb.String()}})
		})
		app.WaitFor("id:run-output.list", uiWait)
		saveMacOSShot(t, app, shotDir, "run-console-rowtype.png")

		settings := openSettingsPage(t, app, "Language Servers")
		settings.WaitFor("id:settings.languageServers.list.scroll", uiWait)
		saveMacOSShot(t, settings, shotDir, "language-servers-rowtype.png")
		settings.Press("id:settings.cancel")
		waitSettingsWindowClosed(app)
	})

	t.Run("sticky-lines-and-pr-diff", func(t *testing.T) {
		root := t.TempDir()
		source := "package main\n\nfunc processOrder(valid bool) {\n\tif valid {\n" +
			strings.Repeat("\t\tprintln(\"processing step\")\n", 90) + "\t}\n}\n"
		writeSearchFixture(t, root, "order.go", source)

		var w *workbench
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			cx.ProvideStorage(t.Name(), 0)
			cx.Storage().Clear()
			cx.SetLocale("en")
			w = newWorkbench(cx)
			w.storeSetting(w.appearance.Set(islandsDark))
			openTrustedFixture(t, w, root)
			return w.view()
		}, nsgotest.Size(1120, 740), nsgotest.PendingAlerts())

		app.DoublePress("id:folder-entries >> text:order.go")
		app.WaitFor("id:document-editor", uiWait)
		app.Press("id:goto-line.status")
		app.Clear("id:goto-line.coordinates")
		app.Type("id:goto-line.coordinates", "65")
		app.Submit("id:goto-line.coordinates")
		app.WaitFor("id:editor-sticky-lines", uiWait)
		saveMacOSShot(t, app, shotDir, "sticky-lines-scrolltarget.png")

		// PR Diff FitContent verification shot.
		var patchLines strings.Builder
		patchLines.WriteString("@@ -1,4 +1,22 @@\n")
		patchLines.WriteString(" package main\n")
		for i := range 18 {
			fmt.Fprintf(&patchLines, "+// added line %02d verified with FitContent\n", i+1)
		}
		patchLines.WriteString(" func processOrder(valid bool) {}\n")
		detail := &workspace.GitHubPullRequestDetail{
			Summary: workspace.GitHubPullRequestSummary{
				Number: 108,
				Title:  "NSGo v0.6.0 FitContent PR Diff",
			},
			Files: []workspace.GitHubPullRequestFile{
				{Filename: "order.go", Additions: 18, Deletions: 0, Patch: patchLines.String()},
			},
		}
		var w2 *workbench
		app2 := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			cx.ProvideStorage(t.Name()+"-pr", 0)
			cx.Storage().Clear()
			cx.SetLocale("en")
			w2 = newWorkbench(cx)
			w2.storeSetting(w2.appearance.Set(islandsDark))
			openTrustedFixture(t, w2, root)
			return core.View{Style: fill, StyleFunc: func() core.Style {
				return core.Style{Background: cx.Palette().Surface, Color: cx.Palette().Text}
			}, Children: []core.Node{
				core.Dynamic(func(cx *core.Scope) core.Node {
					tree := w2.project.Get()
					if tree == nil {
						return nil
					}
					s := newGitPRSession(cx)
					s.selectedFile.Set("order.go")
					return w2.gitPRFileReviewPane(cx, tree, s, detail)
				}),
			}}
		}, nsgotest.Size(960, 720), nsgotest.PendingAlerts())

		app2.WaitFor("id:git-pr.diff", uiWait)
		if h := app2.Find("id:git-pr.diff").Bounds().Size.Height; h <= 150 {
			t.Fatalf("PR diff FitContent height = %.1fpt, want > 150pt", h)
		}
		saveMacOSShot(t, app2, shotDir, "pr-diff-fitcontent.png")
	})
}
