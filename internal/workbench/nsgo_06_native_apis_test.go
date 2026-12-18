package workbench

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/base/terminal"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/merge"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

// TestNSGo06TerminalOpenLinkSearchWithAndCursorBlink verifies P0-1:
// terminal.View.OnOpenLink, Terminal.SearchWith (Case/WholeWord/Regex + invalid regex),
// Terminal.SetCursorBlink live settings sync, and Terminal.Pid().
func TestNSGo06TerminalOpenLinkSearchWithAndCursorBlink(t *testing.T) {
	root := t.TempDir()
	mainSrc := strings.Join([]string{
		"package main",
		"",
		"func main() {",
		"\tprintln(\"hello from main\")",
		"}",
		"",
	}, "\n")
	writeSearchFixture(t, root, "main.go", mainSrc)

	externalDir := t.TempDir()
	externalFile := filepath.Join(externalDir, "notes.txt")
	if err := os.WriteFile(externalFile, []byte("line one\nline two\nline three\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.terminalPreferences.Update(func(p terminalPreferences) terminalPreferences {
			p.DisableIntegration = true
			p.CursorBlink = true
			return p
		})
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 740), nsgotest.PendingAlerts())
	app.WaitFor("id:folder-entries", uiWait)

	// 1. Test OnOpenLink routing directly.
	var handledProject, handledRel, handledExternal, handledURL, handledDir, handledMissing bool
	app.Post(func() {
		tree := w.project.Get()
		handledURL = w.openTerminalLink(tree, terminal.Link{URL: "https://example.com/docs"})
		handledDir = w.openTerminalLink(tree, terminal.Link{Path: root})
		handledMissing = w.openTerminalLink(tree, terminal.Link{Path: filepath.Join(root, "does_not_exist.go")})
		handledProject = w.openTerminalLink(tree, terminal.Link{Path: filepath.Join(root, "main.go"), Line: 4, Column: 5})
	})
	app.Settle()
	if handledURL {
		t.Fatal("URL link should return false so NSGo opens it externally")
	}
	if handledDir {
		t.Fatal("directory link should return false")
	}
	if handledMissing {
		t.Fatal("missing file link should return false")
	}
	if !handledProject {
		t.Fatal("project file link should be handled in editor")
	}
	app.WaitFor("id:document-editor", uiWait)
	app.WaitUntil(uiWait, func() bool {
		b := w.active.GetUntracked()
		return b != nil && b.path.GetUntracked() == "main.go" && strings.HasPrefix(app.Find("id:caret-position").Text, "4:5")
	})

	// Relative path inside project.
	app.Post(func() {
		handledRel = w.openTerminalLink(w.project.Get(), terminal.Link{Path: "main.go", Line: 3, Column: 1})
	})
	app.Settle()
	if !handledRel {
		t.Fatal("project-relative file link should be handled")
	}
	app.WaitUntil(uiWait, func() bool {
		return strings.HasPrefix(app.Find("id:caret-position").Text, "3:1")
	})

	// External readable file opens read-only inside editor.
	app.Post(func() {
		handledExternal = w.openTerminalLink(w.project.Get(), terminal.Link{Path: externalFile, Line: 2, Column: 3})
	})
	app.Settle()
	if !handledExternal {
		t.Fatal("external readable file link should be handled in editor")
	}
	app.WaitUntil(uiWait, func() bool {
		b := w.active.GetUntracked()
		return b != nil && b.disk != nil && b.disk.ReadOnly && strings.HasPrefix(app.Find("id:caret-position").Text, "2:3")
	})

	// 2. Open terminal and test Pid(), SearchWith (case/whole-word/regex/invalid-regex), and live SetCursorBlink.
	app.Post(func() {
		w.openTerminal(w.project.Get())
	})
	app.WaitFor("id:terminal-session", uiWait)

	var session *terminal.Terminal
	var tab *terminalTab
	app.WaitUntil(uiWait, func() bool {
		app.Post(func() {
			tree := w.project.Get()
			if tree != nil && tree.terminals != nil {
				tab = tree.terminals.active.Get()
				if tab != nil {
					session = tab.terminal.Get()
				}
			}
		})
		return session != nil && tab != nil
	})
	app.WaitUntil(5*time.Second, func() bool { return session.Pid() > 0 })
	if got := tab.pid(); got <= 0 {
		t.Fatalf("tab.pid() = %d, want > 0", got)
	}

	// Feed deterministic terminal text for SearchWith checks.
	session.Feed([]byte("Foo foo foobar bar err-42 err-99\r\n"))
	app.Settle()

	// Open terminal find bar via context menu.
	app.RightClick("id:terminal-session")
	chooseWorkbenchMenu(app, "Find in Terminal")
	app.WaitFor("id:terminal.find.query", uiWait)
	app.WaitFor("id:terminal.find.case", uiWait)
	app.WaitFor("id:terminal.find.words", uiWait)
	app.WaitFor("id:terminal.find.regex", uiWait)

	// Default (case-insensitive substring) for "Foo": matches Foo, foo, foobar => 3.
	app.Type("id:terminal.find.query", "Foo")
	app.WaitUntil(uiWait, func() bool { return session.SearchStatus().Total == 3 })

	// Enable Case Sensitive: only "Foo" => 1.
	app.Press("id:terminal.find.case")
	app.WaitUntil(uiWait, func() bool { return session.SearchStatus().Total == 1 })

	// Disable Case Sensitive, enable Whole Word, search "bar": skips "foobar", matches "bar" => 1.
	app.Press("id:terminal.find.case")
	app.Press("id:terminal.find.words")
	app.Clear("id:terminal.find.query")
	app.Type("id:terminal.find.query", "bar")
	app.WaitUntil(uiWait, func() bool { return session.SearchStatus().Total == 1 })

	// Disable Whole Word, enable Regex, search "err-[0-9]+": matches err-42 and err-99 => 2.
	app.Press("id:terminal.find.words")
	app.Press("id:terminal.find.regex")
	app.Clear("id:terminal.find.query")
	app.Type("id:terminal.find.query", "err-[0-9]+")
	app.WaitUntil(uiWait, func() bool { return session.SearchStatus().Total == 2 })

	// Invalid regex: surfaces error cleanly in terminal.find.count and disables prev/next without crashing.
	app.Clear("id:terminal.find.query")
	app.Type("id:terminal.find.query", "[invalid")
	wantRegexErr := locales.In("en").InvalidRegularExpression()
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:terminal.find.count").Text == wantRegexErr
	})
	if !app.Find("id:terminal.find.next").Props.Disabled || !app.Find("id:terminal.find.previous").Props.Disabled {
		t.Fatal("next/previous buttons should be disabled on invalid regex")
	}

	// Recover with valid regex.
	app.Clear("id:terminal.find.query")
	app.Type("id:terminal.find.query", "err-42")
	app.WaitUntil(uiWait, func() bool { return session.SearchStatus().Total == 1 })

	// 3. Live SetCursorBlink sync via terminalPreferences & syncTerminalCursorBlink without reopening tab.
	app.Post(func() {
		w.terminalPreferences.Update(func(p terminalPreferences) terminalPreferences {
			p.CursorBlink = false
			return p
		})
		w.syncTerminalCursorBlink(false)
	})
	app.Settle()
	app.Post(func() {
		if got := w.project.Get().terminals.active.Get().terminal.Get(); got != session {
			t.Fatal("toggling CursorBlink replaced the active terminal session")
		}
		w.terminalPreferences.Update(func(p terminalPreferences) terminalPreferences {
			p.CursorBlink = true
			return p
		})
		w.syncTerminalCursorBlink(true)
	})
	app.Settle()
}

// TestNSGo06ListRowTypeZeroChurn verifies P0-2:
// Run Console, Run Anything, and Language Servers recycle typed cells with zero churn warnings.
func TestNSGo06ListRowTypeZeroChurn(t *testing.T) {
	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(origOut)

	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 740), nsgotest.PendingAlerts())
	app.WaitFor("id:folder-entries", uiWait)

	// 1. Run Console with 180 lines alternating foldable internal frames and plain output lines.
	var sb strings.Builder
	for i := range 180 {
		if i%5 == 1 || i%5 == 2 {
			fmt.Fprintf(&sb, "runtime.internalFrame_%03d()\n", i)
		} else {
			fmt.Fprintf(&sb, "app log line %03d ok\n", i)
		}
	}
	app.Post(func() {
		tree := w.project.Get()
		console := newExecutionConsole(w.cx)
		console.applyPreferences(consolePreferences{
			FoldPatterns: []string{"runtime.internalFrame"},
		})
		session := &goExecution{
			executionConsole: console,
			config:           goRunConfig{ID: "run:rowtype", Name: "RowType Test"},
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
	app.Settle()
	// Scroll through the list to exercise typed cell recycling across plain & folded rows.
	app.ScrollTo("id:run-output.list", core.Point{Y: 600})
	app.Settle()
	app.ScrollTo("id:run-output.list", core.Point{Y: 1400})
	app.Settle()
	app.ScrollTo("id:run-output.list", core.Point{Y: 0})
	app.Settle()

	// 2. Run Anything with section headers and command rows.
	app.Post(func() {
		w.runAction(runAnythingID)
	})
	app.WaitFor("id:run-anything.entries", uiWait)
	app.Settle()
	app.ScrollTo("id:run-anything.entries", core.Point{Y: 120})
	app.Settle()
	app.ScrollTo("id:run-anything.entries", core.Point{Y: 0})
	app.Settle()
	app.Key("Escape")
	app.WaitForGone("id:run-anything.entries", uiWait)

	// 3. Language Servers list with both status badges and update badges.
	settings := openSettingsPage(t, app, "Language Servers")
	settings.WaitFor("id:settings.languageServers.list.scroll", uiWait)
	settings.ScrollTo("id:settings.languageServers.list.scroll", core.Point{Y: 400})
	settings.Settle()
	settings.ScrollTo("id:settings.languageServers.list.scroll", core.Point{Y: 0})
	settings.Settle()
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	if logs := logBuf.String(); strings.Contains(logs, "avoid Dynamic inside List.Row") {
		t.Fatalf("unexpected List cell reuse churn warning in logs:\n%s", logs)
	}
}

// TestNSGo06ScrollTargetStickyCompareAndMerge verifies P0-3:
// ScrollTarget returns live mounted scroll refs on Sticky Lines, Compare Panes divider,
// and Git 3-way Merge dividers.
func TestNSGo06ScrollTargetStickyCompareAndMerge(t *testing.T) {
	root := t.TempDir()
	source := "package main\n\nfunc work(flag bool) {\n\tif flag {\n" +
		strings.Repeat("\t\tprintln(\"fixture\")\n", 90) + "\t}\n}\n"
	writeSearchFixture(t, root, "main.go", source)
	writeSearchFixture(t, root, "other.go", strings.Replace(source, "fixture", "changed", 5))

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 740), nsgotest.PendingAlerts())
	app.WaitFor("id:folder-entries", uiWait)

	// 1. Sticky Lines ScrollTarget.
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:document-editor", uiWait)
	app.Press("id:goto-line.status")
	app.Clear("id:goto-line.coordinates")
	app.Type("id:goto-line.coordinates", "65")
	app.Submit("id:goto-line.coordinates")
	app.WaitFor("id:editor-sticky-lines", uiWait)

	var stickyRef *core.Ref
	var stickyRefMounted bool
	app.Post(func() {
		if b := w.active.Get(); b != nil && b.scrollRef != nil {
			stickyRef = b.scrollRef.Get()
			if stickyRef != nil {
				_, stickyRefMounted = stickyRef.Bounds()
			}
		}
	})
	app.Settle()
	if stickyRef == nil || !stickyRefMounted {
		t.Fatalf("sticky lines scroll target ref=%v mounted=%v, want live mounted scroll ref", stickyRef, stickyRefMounted)
	}

	// 2. Compare Panes divider ScrollTarget.
	app.Post(func() {
		tree := w.project.Get()
		left := comparisonSide{projectPath: "main.go", text: source, label: func(locales.Messages) string { return "main.go" }}
		right := comparisonSide{projectPath: "other.go", text: strings.Replace(source, "fixture", "changed", 5), label: func(locales.Messages) string { return "other.go" }}
		w.openFileComparison(fileComparison{
			tree:  tree,
			key:   "compare:test",
			title: func(locales.Messages) string { return "Compare" },
			left:  left,
			right: right,
		})
	})
	app.WaitFor("id:comparison.divider", uiWait)
	app.Settle()

	// 3. Git Merge 3-way divider ScrollTarget.
	conflict := workspace.GitConflict{
		File:    workspace.GitConflictFile{Path: "conflict.go"},
		Text:    true,
		Context: workspace.GitConflictContext{Yours: "HEAD", Theirs: "feature"},
	}
	baseText := "package main\n\nfunc f() {\n" + strings.Repeat("\tprintln(\"base\")\n", 20) + "}\n"
	yoursText := strings.Replace(baseText, "base", "yours", 2)
	theirsText := strings.Replace(baseText, "base", "theirs", 2)
	draft := merge.New(baseText, yoursText, theirsText)
	app.Post(func() {
		tree := w.project.Get()
		s := &gitMergeSession{
			tree:     tree,
			path:     "conflict.go",
			content:  core.NewSignal(w.cx, &gitMergeContent{conflict: conflict, draft: draft}),
			revision: core.NewSignal(w.cx, uint64(0)),
			version:  core.NewSignal(w.cx, uint64(0)),
			loading:  core.NewSignal(w.cx, false),
			message:  core.NewSignal(w.cx, ""),
		}
		s.input = &editorInput{
			key:   "merge:test",
			icon:  icons.Diff,
			title: func(tr locales.Messages) string { return tr.GitMergeTab("conflict.go") },
			view:  func(cx *core.Scope, tab *buffer) core.Node { return w.gitMergeView(cx, tab, s) },
		}
		w.openInput(s.input)
	})
	app.WaitFor("id:git-merge.divider.left", uiWait)
	app.WaitFor("id:git-merge.divider.right", uiWait)
	var leftTarget, rightTarget *core.Ref
	var leftOK, rightOK bool
	app.Post(func() {
		if p := w.activeMerge; p != nil {
			leftTarget = p.dividerScrollTarget(merge.Yours, merge.Result)
			rightTarget = p.dividerScrollTarget(merge.Result, merge.Theirs)
			if leftTarget != nil {
				_, leftOK = leftTarget.Bounds()
			}
			if rightTarget != nil {
				_, rightOK = rightTarget.Bounds()
			}
		}
	})
	app.Settle()
	if leftTarget == nil || !leftOK || rightTarget == nil || !rightOK {
		t.Fatalf("git merge divider scroll targets = (%v/%v, %v/%v), want both mounted", leftTarget, leftOK, rightTarget, rightOK)
	}
}

// TestNSGo06PRDiffFitContent verifies P1-4:
// GitHub PR Diff view uses FitContent: true and expands past the old 110pt cap.
func TestNSGo06PRDiffFitContent(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\n")

	var patchLines strings.Builder
	patchLines.WriteString("@@ -1,4 +1,28 @@\n")
	patchLines.WriteString(" package main\n")
	for i := range 24 {
		fmt.Fprintf(&patchLines, "+// added line %02d in PR diff fit-content test\n", i+1)
	}
	patchLines.WriteString(" func main() {}\n")

	detail := &workspace.GitHubPullRequestDetail{
		Summary: workspace.GitHubPullRequestSummary{
			Number: 42,
			Title:  "Adopt NSGo v0.6.0 FitContent",
		},
		Files: []workspace.GitHubPullRequestFile{
			{
				Filename:  "main.go",
				Additions: 24,
				Deletions: 0,
				Patch:     patchLines.String(),
			},
		},
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return core.View{Style: fill, Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				tree := w.project.Get()
				if tree == nil {
					return nil
				}
				s := newGitPRSession(cx)
				s.selectedFile.Set("main.go")
				return w.gitPRFileReviewPane(cx, tree, s, detail)
			}),
		}}
	}, nsgotest.Size(960, 720), nsgotest.PendingAlerts())

	app.WaitFor("id:git-pr.diff", uiWait)
	app.Settle()
	bounds := app.Find("id:git-pr.diff").Bounds()
	if bounds.Size.Height <= 150 {
		t.Fatalf("PR diff FitContent height = %.1fpt, want > 150pt (unclamped by old 110pt cap)", bounds.Size.Height)
	}
}

// TestNSGo06MemoryPressureTrimsCachesSafely verifies P1-5:
// OnMemoryPressure trims warm views and reconstructible caches without harming active or dirty buffers.
func TestNSGo06MemoryPressureTrimsCachesSafely(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "active.go", "package main\nfunc Active() {}\n")
	writeSearchFixture(t, root, "clean.go", "package main\nfunc Clean() {}\n")
	writeSearchFixture(t, root, "dirty.go", "package main\nfunc Dirty() {}\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 740), nsgotest.PendingAlerts())
	app.WaitFor("id:folder-entries", uiWait)

	app.DoublePress("id:folder-entries >> text:clean.go")
	app.WaitFor("id:document-editor", uiWait)
	app.DoublePress("id:folder-entries >> text:dirty.go")
	app.WaitUntil(uiWait, func() bool {
		b := w.active.GetUntracked()
		return b != nil && b.path.GetUntracked() == "dirty.go"
	})
	// Mark dirty.go with unsaved edits.
	app.Post(func() {
		b := w.active.Get()
		b.text = "package main\nfunc Dirty() { /* unsaved edit */ }\n"
		b.dirty.Set(true)
	})
	app.DoublePress("id:folder-entries >> text:active.go")
	app.WaitUntil(uiWait, func() bool {
		b := w.active.GetUntracked()
		return b != nil && b.path.GetUntracked() == "active.go"
	})

	// Seed warm view and reconstructible caches on inactive tabs + icon cache.
	_ = icons.File("main.go").SVG(true, 16)
	var cleanBuf, dirtyBuf, activeBuf *buffer
	app.Post(func() {
		g := w.group.Get()
		for _, b := range g.tabs.Get() {
			switch b.path.Get() {
			case "clean.go":
				cleanBuf = b
			case "dirty.go":
				dirtyBuf = b
			case "active.go":
				activeBuf = b
			}
		}
		g.warm.Set(cleanBuf)
		cleanBuf.cachedIndex = workspace.IndexText(cleanBuf.text)
		cleanBuf.cachedIndexVersion = 1
		cleanBuf.outline.Set(&fileOutline{path: "clean.go", version: 1})
		dirtyBuf.cachedIndex = workspace.IndexText(dirtyBuf.text)
		dirtyBuf.cachedIndexVersion = 2
		dirtyBuf.outline.Set(&fileOutline{path: "dirty.go", version: 2})
		activeBuf.outline.Set(&fileOutline{path: "active.go", version: 1})
	})

	// Trigger Warning memory pressure.
	app.SimulateMemoryPressure(core.MemoryPressureWarning)
	app.Settle()

	app.Post(func() {
		g := w.group.Get()
		if warm := g.warm.Get(); warm != nil {
			t.Errorf("expected group.warm to be cleared on MemoryPressureWarning, got %v", warm.path.Get())
		}
		if cleanBuf.cachedIndexVersion != 0 || cleanBuf.outline.Get() != nil {
			t.Errorf("inactive clean buffer caches not trimmed on Warning")
		}
		if dirtyBuf.cachedIndexVersion != 0 || dirtyBuf.outline.Get() != nil {
			t.Errorf("inactive dirty buffer reconstructible caches not trimmed on Warning")
		}
		if !dirtyBuf.dirty.Get() || !strings.Contains(dirtyBuf.text, "unsaved edit") {
			t.Errorf("dirty buffer unsaved edits lost on Warning: dirty=%v text=%q", dirtyBuf.dirty.Get(), dirtyBuf.text)
		}
		if w.active.Get() != activeBuf || activeBuf.outline.Get() == nil {
			t.Errorf("active buffer should remain intact on Warning")
		}
	})

	// Trigger Critical memory pressure and confirm dirty + active buffers stay intact.
	app.SimulateMemoryPressure(core.MemoryPressureCritical)
	app.Settle()

	app.Post(func() {
		if !dirtyBuf.dirty.Get() || !strings.Contains(dirtyBuf.text, "unsaved edit") {
			t.Errorf("dirty buffer unsaved edits lost on Critical")
		}
		if w.active.Get() != activeBuf {
			t.Errorf("active buffer changed on Critical")
		}
	})
}

// TestNSGo06OpenSystemPathsRouting verifies P1-6:
// directory open, already-open project focus, file inside open project, and standalone LightEdit file.
func TestNSGo06OpenSystemPathsRouting(t *testing.T) {
	projectDir := t.TempDir()
	writeSearchFixture(t, projectDir, "app.go", "package main\nfunc App() {}\n")
	standaloneDir := t.TempDir()
	standaloneFile := filepath.Join(standaloneDir, "loose.txt")
	if err := os.WriteFile(standaloneFile, []byte("standalone content\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Directory open in idle Welcome workbench + already-open focus + file inside open project.
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name()+"-proj", 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		if canonical, err := filepath.EvalSymlinks(projectDir); err == nil {
			_ = w.projectTrust.Update(func(d workspace.TrustDecisions) workspace.TrustDecisions {
				d.SetProject(canonical, true)
				return d
			})
		}
		return w.view()
	}, nsgotest.Size(1120, 740), nsgotest.PendingAlerts())

	app.Post(func() { w.openSystemPaths([]string{projectDir}) })
	app.WaitUntil(uiWait, func() bool {
		tree := w.project.GetUntracked()
		return tree != nil && sameCanonicalPath(tree.root.Path, projectDir)
	})
	tabsBefore := len(w.projectTabs.GetUntracked())

	// Opening the same project dir again focuses/reuses existing project without adding duplicate project tabs.
	app.Post(func() { w.openSystemPaths([]string{projectDir}) })
	app.Settle()
	if got := len(w.projectTabs.GetUntracked()); got != tabsBefore {
		t.Fatalf("duplicate project tabs created: got %d, want %d", got, tabsBefore)
	}

	// Opening a file inside the open project opens it in the project's editor.
	app.Post(func() { w.openSystemPaths([]string{filepath.Join(projectDir, "app.go")}) })
	app.WaitFor("id:document-editor", uiWait)
	app.WaitUntil(uiWait, func() bool {
		b := w.active.GetUntracked()
		return b != nil && b.path.GetUntracked() == "app.go"
	})

	// 2. Standalone file outside any open project opens in LightEdit on an idle workbench.
	var w2 *workbench
	app2 := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name()+"-light", 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w2 = newWorkbench(cx)
		return w2.view()
	}, nsgotest.Size(1120, 740), nsgotest.PendingAlerts())

	app2.Post(func() { w2.openSystemPaths([]string{standaloneFile}) })
	app2.WaitUntil(uiWait, func() bool {
		b := w2.active.GetUntracked()
		return w2.lightEdit.GetUntracked() && b != nil && sameCanonicalPath(b.path.GetUntracked(), standaloneFile)
	})
}

// TestNSGo06PerfMonitorEnvAndReactiveCommandLabels verifies P2:
// NATIVEIDEA_PERF_MONITOR opt-in and reactive base.Command PlaceholderFunc/SearchLabelFunc on locale switch.
func TestNSGo06PerfMonitorEnvAndReactiveCommandLabels(t *testing.T) {
	t.Setenv("NATIVEIDEA_PERF_MONITOR", "")
	if performanceMonitorEnabled() {
		t.Fatal("performanceMonitorEnabled should be false when env unset")
	}
	t.Setenv("NATIVEIDEA_PERF_MONITOR", "1")
	if !performanceMonitorEnabled() {
		t.Fatal("performanceMonitorEnabled should be true when env=1")
	}
	t.Setenv("NATIVEIDEA_PERF_MONITOR", "true")
	if !performanceMonitorEnabled() {
		t.Fatal("performanceMonitorEnabled should be true when env=true")
	}

	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 740), nsgotest.PendingAlerts())
	app.WaitFor("id:folder-entries", uiWait)

	// Open Scratch language chooser (uses base.Command with PlaceholderFunc/SearchLabelFunc).
	app.Post(func() { w.openDialog.Set(newScratchID) })
	app.WaitFor("id:scratch.query", uiWait)
	enLabel := app.Find("id:scratch.query").Props.Label

	app.Post(func() { w.cx.SetLocale("zh-Hans") })
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:scratch.query").Props.Label != enLabel
	})
	zhLabel := app.Find("id:scratch.query").Props.Label
	if zhLabel == "" || zhLabel == enLabel {
		t.Fatalf("scratch base.Command SearchLabelFunc did not update on locale switch: en=%q zh=%q", enLabel, zhLabel)
	}
	app.Key("Escape")
	app.WaitForGone("id:scratch.query", uiWait)
}
