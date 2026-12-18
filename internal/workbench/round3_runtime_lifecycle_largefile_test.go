package workbench

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestRound3CompletionQueryStartCJKEmojiUTF16(t *testing.T) {
	// Line: "var 中文😀变量 = 1"
	// Bytes: "var " (4), "中文" (6), "😀" (4), "变量" (6) -> total 20 bytes
	// UTF-16: "var " (4), "中文" (2), "😀" (2), "变量" (2) -> total 10 code units
	text := "var 中文😀变量 = 1"
	queryStart := strings.Index(text, "变量") // byte 14 (UTF-16 col 8)
	offset := queryStart + len("变量")       // byte 20 (UTF-16 col 10)
	req := editor.CompletionRequest{
		Position:   editor.Position{Line: 0, Column: 10},
		Offset:     offset,
		QueryStart: queryStart,
		Query:      "变量",
	}
	got := completionQueryStartPosition(text, req)
	want := editor.Position{Line: 0, Column: 8}
	if got != want {
		t.Fatalf("completionQueryStartPosition = %+v, want %+v (UTF-16 col, not UTF-8 byte delta)", got, want)
	}

	// Verify lspFullDocumentRange uses UTF-16 length on CJK+emoji last line.
	full := lspFullDocumentRange("first\n// 中文😀end")
	// Last line: "// " (3) + "中文" (2) + "😀" (2) + "end" (3) = 10 UTF-16 units (16 UTF-8 bytes)
	if full.End != (lsp.Position{Line: 1, Character: 10}) {
		t.Fatalf("lspFullDocumentRange end = %+v, want {Line:1 Character:10}", full.End)
	}
}

func TestRound3MultiProjectTabIsolationAndDelayedDiagnostics(t *testing.T) {
	rootA := t.TempDir()
	rootB := t.TempDir()
	writeSearchFixture(t, rootA, "app.py", "# 项目A😀\nx = 1\n")
	writeSearchFixture(t, rootB, "app.py", "# 项目B🚀\ny = 2\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, rootA)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1200, 760), nsgotest.PendingAlerts())

	app.WaitFor("id:folder-entries >> text:app.py", uiWait)
	app.DoublePress("id:folder-entries >> text:app.py")
	app.WaitFor("id:document-editor", uiWait)

	var treeA *projectTree
	app.Post(func() { treeA = w.project.Get() })
	app.Settle()

	// Trust Project B and open it in a second project tab, then open its app.py.
	app.Post(func() {
		trust := w.projectTrust.Get()
		if canonical, err := filepath.EvalSymlinks(rootB); err == nil {
			if trust.Projects == nil {
				trust.Projects = map[string]bool{}
			}
			trust.Projects[canonical] = true
			trust.Initialized = true
			_ = w.projectTrust.Set(trust)
		}
		w.openProjectInTab(rootB)
	})
	app.WaitUntil(uiWait, func() bool {
		return len(w.projectTabs.Get()) == 2 && w.project.Get() != nil && w.project.Get() != treeA
	})
	app.WaitFor("id:folder-entries >> text:app.py", uiWait)
	app.DoublePress("id:folder-entries >> text:app.py")
	app.WaitUntil(uiWait, func() bool {
		b := w.active.Get()
		return b != nil && strings.Contains(b.text, "项目B")
	})

	var treeB *projectTree
	app.Post(func() { treeB = w.project.Get() })
	app.Settle()

	// Verify lspSnapshotsForLanguage isolates Project A vs Project B buffers cleanly!
	app.Post(func() {
		snapsA := w.lspSnapshotsForLanguage(treeA, "python")
		snapsB := w.lspSnapshotsForLanguage(treeB, "python")
		if len(snapsA) != 1 || !strings.Contains(snapsA[0].text, "项目A") {
			t.Errorf("Project A snapshots leaked or missing: %+v", snapsA)
		}
		if len(snapsB) != 1 || !strings.Contains(snapsB[0].text, "项目B") {
			t.Errorf("Project B snapshots leaked or missing: %+v", snapsB)
		}
	})
	app.Settle()

	// Close Project A tab, then deliver delayed diagnostics + post-close enqueue on Project A!
	var postCloseRan atomic.Bool
	app.Post(func() {
		var tabA *projectTab
		for _, pt := range w.projectTabs.Get() {
			if pt.tree == treeA {
				tabA = pt
				break
			}
		}
		if tabA == nil {
			t.Fatal("Project A tab not found")
		}
		w.closeProjectTab(tabA)
	})
	app.WaitUntil(uiWait, func() bool {
		return len(w.projectTabs.Get()) == 1 && treeA.ctx.Err() != nil
	})

	// Simulate delayed diagnostics from closed Project A and post-close LSP enqueue.
	uriA := w.lspDocumentURI(treeA, "app.py")
	w.handleLSPMergedDiagnostics(treeA, uriA, []lsp.Diagnostic{{
		ServerID: "basedpyright",
		Severity: 1,
		Message:  "stale error from closed Project A",
		Range:    lsp.Range{Start: lsp.Position{Line: 1, Character: 0}, End: lsp.Position{Line: 1, Character: 1}},
	}})
	treeA.lsp.enqueue(func(context.Context) {
		postCloseRan.Store(true)
	})
	time.Sleep(50 * time.Millisecond)
	app.Settle()

	app.Post(func() {
		if postCloseRan.Load() {
			t.Errorf("projectLSP.enqueue executed a callback after project close!")
		}
		// Project B must have ZERO diagnostics from Project A!
		if diagsB := w.lspEditorProblems(treeB, w.active.Get()); len(diagsB) != 0 {
			t.Errorf("Project A diagnostics bled into Project B editor: %+v", diagsB)
		}
		if allB := w.collectFileProblems(); len(allB) != 0 {
			t.Errorf("Project A diagnostics bled into Project B Problems panel: %+v", allB)
		}
	})
}

func TestRound3LifecycleGoroutineLeakStress(t *testing.T) {
	root1 := t.TempDir()
	root2 := t.TempDir()
	writeSearchFixture(t, root1, "go.mod", "module example.com/stress1\n\ngo 1.24\n")
	writeSearchFixture(t, root1, "a.go", "package main\nfunc a() {}\n")
	writeSearchFixture(t, root1, "b.py", "def b():\n    return 1\n")
	writeSearchFixture(t, root1, "c.md", "# Title\n\nParagraph.\n")
	writeSearchFixture(t, root2, "d.go", "package main\nfunc d() {}\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root1)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1200, 760), nsgotest.PendingAlerts())

	app.WaitFor("id:folder-entries >> text:a.go", uiWait)
	app.Settle()

	// Warm up one cycle so one-time lazy singletons (dictionaries, pools) are initialized before measuring baseline.
	app.DoublePress("id:folder-entries >> text:a.go")
	app.WaitFor("id:document-editor", uiWait)
	app.Key("meta+w")
	app.WaitFor("id:empty-editor", uiWait)
	runtime.GC()
	time.Sleep(150 * time.Millisecond)
	baseline := runtime.NumGoroutine()

	// Run 3 full stress cycles: open/close Go+Python+Markdown tabs, open/close Project2 tab,
	// open/close Project Structure & Run Configurations dialogs.
	for cycle := 0; cycle < 3; cycle++ {
		for _, name := range []string{"a.go", "b.py", "c.md"} {
			fileName := name
			app.Post(func() { w.openEditor(w.project.Get().root, fileName, editorOpening{}) })
			app.WaitUntil(uiWait, func() bool {
				b := w.active.Get()
				return b != nil && b.path.Get() == fileName
			})
		}
		// Close all 3 editor tabs
		app.Post(func() { w.runAction(closeAllTabsID) })
		app.WaitFor("id:empty-editor", uiWait)

		// Open & close Project Structure dialog
		app.Key("meta+;")
		app.WaitFor("id:project-structure.dialog", uiWait)
		app.Key("Escape")
		app.WaitForGone("id:project-structure.dialog", uiWait)

		// Open & close Run Configurations dialog
		app.Post(func() { w.runAction(goConfigureID) })
		app.WaitFor("id:run-config-dialog", uiWait)
		app.Key("Escape")
		app.WaitForGone("id:run-config-dialog", uiWait)

		// Open & close second project tab
		app.Post(func() {
			trust := w.projectTrust.Get()
			if canonical, err := filepath.EvalSymlinks(root2); err == nil {
				if trust.Projects == nil {
					trust.Projects = map[string]bool{}
				}
				trust.Projects[canonical] = true
				trust.Initialized = true
				_ = w.projectTrust.Set(trust)
			}
			w.openProjectInTab(root2)
		})
		app.WaitUntil(uiWait, func() bool { return len(w.projectTabs.Get()) == 2 })
		app.Post(func() {
			tabs := w.projectTabs.Get()
			w.closeProjectTab(tabs[1])
		})
		app.WaitUntil(uiWait, func() bool { return len(w.projectTabs.Get()) == 1 })
	}

	// Start & stop a real terminal session if zsh is available.
	if (runtime.GOOS == "darwin" || runtime.GOOS == "linux") {
		if shell, err := exec.LookPath("zsh"); err == nil {
			app.Post(func() {
				w.terminalPreferences.Update(func(p terminalPreferences) terminalPreferences {
					p.ShellPath = shell
					p.DisableIntegration = true
					return p
				})
				w.openTerminal(w.project.Get())
			})
			app.WaitUntil(uiWait, func() bool {
				tab := w.project.Get().terminals.active.Get()
				return tab != nil && tab.terminal.Get() != nil
			})
			app.Post(func() {
				tree := w.project.Get()
				tab := tree.terminals.active.Get()
				w.closeTerminal(tree, tab)
			})
			app.WaitUntil(uiWait, func() bool {
				return len(w.project.Get().terminals.tabs.Get()) == 0
			})
		}
	}

	// Wait for background goroutines to settle.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		runtime.GC()
		if runtime.NumGoroutine() <= baseline+8 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	after := runtime.NumGoroutine()
	t.Logf("goroutines: baseline=%d after=%d (delta=%+d)", baseline, after, after-baseline)
	if after > baseline+12 {
		t.Fatalf("potential goroutine leak across lifecycle stress cycles: baseline=%d after=%d", baseline, after)
	}
}

func TestRound3LargeFile20KLinesAnd50MiBPerformance(t *testing.T) {
	// 1. 20,000-line Go file (~1.1 MiB) — open, edit, literal search latency.
	root := t.TempDir()
	var sb strings.Builder
	sb.Grow(1200 * 1024)
	sb.WriteString("package bigpkg\n\n")
	for i := 0; i < 20000; i++ {
		if i == 15000 {
			sb.WriteString("func targetNeedle中文😀() int { return 42 }\n")
		} else {
			fmt.Fprintf(&sb, "func generatedFunc_%05d(v int) int { return v + %d }\n", i, i)
		}
	}
	bigSource := sb.String()
	writeSearchFixture(t, root, "big.go", bigSource)

	folder, err := workspace.OpenFolder(root)
	if err != nil {
		t.Fatalf("OpenFolder: %v", err)
	}

	openStart := time.Now()
	doc, err := folder.OpenEditorDocument("big.go", false)
	openDur := time.Since(openStart)
	if err != nil || doc.Kind != workspace.TextFile || doc.ReadOnly {
		t.Fatalf("OpenEditorDocument(20k lines): kind=%v ro=%t err=%v", doc.Kind, doc.ReadOnly, err)
	}
	if openDur > 2*time.Second {
		t.Fatalf("20,000-line open too slow: %v", openDur)
	}

	// Literal search on 20,000-line file (case-insensitive & case-sensitive) must be fast!
	searchStart := time.Now()
	matcher, err := workspace.CompileTextQuery(workspace.TextQuery{Text: "targetneedle中文😀", Case: false})
	if err != nil {
		t.Fatalf("CompileTextQuery: %v", err)
	}
	matches, err := matcher.Find(context.Background(), doc.Text, nil, 0)
	searchDur := time.Since(searchStart)
	if err != nil || len(matches) != 1 {
		t.Fatalf("20k-line search matches=%d err=%v", len(matches), err)
	}
	if searchDur > 500*time.Millisecond {
		t.Fatalf("20,000-line search too slow: %v", searchDur)
	}

	// Open in real workbench and verify edit + Find bar responsiveness!
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1200, 760), nsgotest.PendingAlerts())

	app.WaitFor("id:folder-entries >> text:big.go", uiWait)
	uiOpenStart := time.Now()
	app.DoublePress("id:folder-entries >> text:big.go")
	app.WaitFor("id:document-editor", uiWait)
	uiOpenDur := time.Since(uiOpenStart)

	editStart := time.Now()
	app.Post(func() {
		b := w.active.Get()
		w.editorChanged(b, "// edited\n"+b.text)
	})
	app.Settle()
	editDur := time.Since(editStart)
	t.Logf("20k-line Go file: diskOpen=%v uiOpen=%v edit=%v search=%v", openDur, uiOpenDur, editDur, searchDur)

	// 2. >50 MiB file: must open fast as HexFile by default (no 50 MiB memory load),
	// and when opened asText -> ReadOnly + LargeText() == true, literal search fast without OOM/hang!
	hugePath := filepath.Join(root, "huge.log")
	f, err := os.Create(hugePath)
	if err != nil {
		t.Fatal(err)
	}
	chunk := strings.Repeat("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcde\n", 1024) // 64 KiB
	written := 0
	for written <= workspace.LargeFileThreshold {
		if written == 32*1024*1024 {
			n, _ := f.WriteString("HUGE_NEEDLE_MARKER_50MB\n")
			written += n
		}
		n, wErr := f.WriteString(chunk)
		if wErr != nil {
			_ = f.Close()
			t.Fatal(wErr)
		}
		written += n
	}
	_ = f.Close()

	hugeHexStart := time.Now()
	hexDoc, err := folder.OpenEditorDocument("huge.log", false)
	hugeHexDur := time.Since(hugeHexStart)
	if err != nil || hexDoc.Kind != workspace.HexFile || !hexDoc.ReadOnly || !hexDoc.LargeText() {
		t.Fatalf(">50MiB default open: kind=%v ro=%t large=%t err=%v", hexDoc.Kind, hexDoc.ReadOnly, hexDoc.LargeText(), err)
	}
	if hugeHexDur > 500*time.Millisecond {
		t.Fatalf(">50MiB hex open too slow: %v", hugeHexDur)
	}

	hugeTextStart := time.Now()
	textDoc, err := folder.OpenEditorDocument("huge.log", true)
	hugeTextDur := time.Since(hugeTextStart)
	if err != nil || textDoc.Kind != workspace.TextFile || !textDoc.ReadOnly || !textDoc.LargeText() {
		t.Fatalf(">50MiB asText open: kind=%v ro=%t large=%t err=%v", textDoc.Kind, textDoc.ReadOnly, textDoc.LargeText(), err)
	}

	// Fast literal search across >50 MiB text must NOT allocate 200 MiB []rune or hang!
	hugeSearchStart := time.Now()
	m50, err := workspace.CompileTextQuery(workspace.TextQuery{Text: "huge_needle_marker_50mb", Case: false})
	if err != nil {
		t.Fatal(err)
	}
	hits50, err := m50.Find(context.Background(), textDoc.Text, nil, 0)
	hugeSearchDur := time.Since(hugeSearchStart)
	if err != nil || len(hits50) != 1 {
		t.Fatalf(">50MiB literal search hits=%d err=%v", len(hits50), err)
	}
	if hugeSearchDur > 2*time.Second {
		t.Fatalf(">50MiB literal search too slow: %v", hugeSearchDur)
	}
	t.Logf(">50MiB file (%d bytes): hexOpen=%v asTextOpen=%v literalSearch=%v", written, hugeHexDur, hugeTextDur, hugeSearchDur)
}
