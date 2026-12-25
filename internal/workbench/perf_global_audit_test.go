package workbench

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func countMountedNodes(dumper interface{ Dump() string }) int {
	dump := dumper.Dump()
	if dump == "" {
		return 0
	}
	return strings.Count(dump, "\n") + 1
}

func TestPerfAuditToolWindowMounts(t *testing.T) {
	root, _ := setupPerfGitProject(t)
	var wb *workbench
	app := startLocalProjectWithWorkbench(t, root, func(w *workbench) { wb = w }, nsgotest.Size(1280, 800))
	app.WaitFor("id:folder-entries >> text:server.go", 10*time.Second)
	app.Settle()

	var builtInitial int
	app.Post(func() {
		if tree := wb.project.Get(); tree != nil {
			builtInitial = len(tree.docks.builtViews)
		}
	})
	app.Settle()
	initialMounts := countMountedNodes(app)
	t.Logf("PERF_TOOLWINDOWS initial_mounts=%d built_tool_windows=%d/%d", initialMounts, builtInitial, len(toolWindows))
	if builtInitial > 2 {
		t.Fatalf("expected lazy tool-window mounting (<=2 built at startup), got %d/%d", builtInitial, len(toolWindows))
	}

	panes := []string{
		gitPaneID,
		problemsPaneID,
		structurePaneID,
		commitPaneID,
		bookmarksPaneID,
		findPaneID,
		runPaneID,
		buildPaneID,
		notificationsPane,
		projectPaneID,
	}
	var samples []time.Duration
	maxMounts := initialMounts
	for _, pane := range panes {
		p := pane
		start := time.Now()
		app.Post(func() {
			tree := wb.project.Get()
			if tree != nil {
				tree.docks.show(p)
			}
		})
		app.Settle()
		d := time.Since(start)
		samples = append(samples, d)
		m := countMountedNodes(app)
		if m > maxMounts {
			maxMounts = m
		}
		t.Logf("PERF_TOOLWINDOWS show=%-14s elapsed=%v mounts=%d", p, d, m)
	}
	slices.Sort(samples)
	var sum time.Duration
	for _, d := range samples {
		sum += d
	}
	avg := sum / time.Duration(len(samples))
	p95 := percentileDuration(samples, 0.95)
	t.Logf("PERF_TOOLWINDOWS summary initial=%d after=%d max=%d avg_switch=%v p95_switch=%v",
		initialMounts, countMountedNodes(app), maxMounts, avg, p95)
	if maxMounts > 450 {
		t.Fatalf("tool window switching exceeded mount budget: max=%d > 450", maxMounts)
	}
}

func TestPerfAuditEditorTypingAndDiffScroll(t *testing.T) {
	root, _ := setupPerfGitProject(t)
	var wb *workbench
	app := startLocalProjectWithWorkbench(t, root, func(w *workbench) { wb = w }, nsgotest.Size(1280, 800))
	app.WaitFor("id:folder-entries >> text:large.go", 10*time.Second)
	app.Post(func() { wb.appearance.Set(islandsDark) })
	app.DoublePress("id:folder-entries >> text:large.go")
	app.WaitFor("id:document-editor >> text:package main", 10*time.Second)

	plainTextColor := core.RGB(schemeColors["editorText"][1])
	app.WaitUntil(10*time.Second, func() bool {
		c := app.SpanStyle("id:document-editor >> text:package").Color
		return c != 0 && c != plainTextColor
	})

	var tab *buffer
	app.WaitUntil(5*time.Second, func() bool {
		tab = wb.active.Get()
		return tab != nil && tab.path.Get() == "large.go"
	})
	app.Post(func() {
		tab.ref.Focus()
		tab.ref.SetSelections([]baseeditor.Selection{{
			Anchor: baseeditor.Position{Line: 10, Column: 0},
			Head:   baseeditor.Position{Line: 10, Column: 0},
		}})
	})
	app.Settle()
	time.Sleep(150 * time.Millisecond)

	// Measure direct UI-thread typing latency (tab.ref.Edit) on ~2,800-line Go file.
	const chars = 25
	handlerSamples := make([]time.Duration, 0, chars)
	stepSamples := make([]time.Duration, 0, chars)
	for i := range chars {
		ch := string(rune('a' + (i % 26)))
		pos := baseeditor.Position{Line: 10, Column: i}
		var hDur time.Duration
		sStart := time.Now()
		app.Post(func() {
			t0 := time.Now()
			tab.ref.Edit([]baseeditor.Edit{{
				Range: baseeditor.Range{Start: pos, End: pos},
				Text:  ch,
			}})
			hDur = time.Since(t0)
		})
		app.Settle()
		stepSamples = append(stepSamples, time.Since(sStart))
		handlerSamples = append(handlerSamples, hDur)
	}
	summarize := func(vals []time.Duration) (avg, p50, p95, mx time.Duration) {
		sorted := slices.Clone(vals)
		slices.Sort(sorted)
		var total time.Duration
		for _, d := range sorted {
			total += d
		}
		return total / time.Duration(len(sorted)),
			percentileDuration(sorted, 0.50),
			percentileDuration(sorted, 0.95),
			sorted[len(sorted)-1]
	}
	hAvg, hP50, hP95, hMax := summarize(handlerSamples)
	sAvg, sP50, sP95, sMax := summarize(stepSamples)
	t.Logf("PERF_TYPING_UI lines=~2800 chars=%d handler(avg=%v p50=%v p95=%v max=%v) step(avg=%v p50=%v p95=%v max=%v)",
		chars, hAvg, hP50, hP95, hMax, sAvg, sP50, sP95, sMax)
	if !raceDetectorEnabled && hP95 > 25*time.Millisecond {
		t.Fatalf("UI-thread typing handler p95 = %v, want <= 25ms", hP95)
	}

	// Verify syntax highlighting stays colored after editing on line 0 and scrolled line ~400.
	app.WaitUntil(5*time.Second, func() bool {
		c := app.SpanStyle("id:document-editor >> text:package").Color
		return c != 0 && c != plainTextColor
	})

	// Measure Diff hunk positioning: old O(N) vs new O(log N) TextIndex lookup.
	leftText := buildPerfGoFile("main", 160, false)
	rightText := buildPerfGoFile("main", 160, true)
	model := compareText(comparisonText{value: [2]string{leftText, rightText}, highlight: compareHighlightWords})
	const scrollTicks = 60
	oldStart := time.Now()
	for range scrollTicks {
		for _, ch := range model.changes {
			_ = comparisonInsertion(model.input.value[0], ch.spans[0].Start)
			_ = comparisonInsertion(model.input.value[1], ch.spans[1].Start)
		}
	}
	oldDur := time.Since(oldStart)

	newStart := time.Now()
	for range scrollTicks {
		for _, ch := range model.changes {
			_ = comparisonInsertionAt(model.indexes[0], ch.spans[0].Start)
			_ = comparisonInsertionAt(model.indexes[1], ch.spans[1].Start)
		}
	}
	newDur := time.Since(newStart)
	t.Logf("PERF_DIFF_HUNK_POS changes=%d ticks=%d old=%v new=%v speedup=%.1fx",
		len(model.changes), scrollTicks, oldDur, newDur, float64(oldDur)/max(1, float64(newDur)))

	// Verify real Diff editor scroll down to line ~400 has colored syntax (zero uncolored white code).
	app.Post(func() {
		tree := wb.project.Get()
		if tree != nil {
			wb.openFileComparison(fileComparison{
				tree:  tree,
				key:   "perf:diff",
				title: func(locales.Messages) string { return "Perf Diff" },
				left:  comparisonSide{label: func(locales.Messages) string { return "Left" }, language: "large.go", text: leftText},
				right: comparisonSide{label: func(locales.Messages) string { return "Right" }, language: "large.go", text: rightText},
			})
		}
	})
	app.WaitFor("id:comparison.editor.right", 5*time.Second)
	app.Scroll("id:comparison.editor.right", core.Points(400*codeLine))
	app.Settle()
	app.WaitUntil(5*time.Second, func() bool {
		c := app.SpanStyle("id:comparison.editor.right >> text:return >> nth=0").Color
		return c != 0 && c != plainTextColor
	})
	t.Logf("PERF_DIFF_SCROLL_SYNTAX verified colored syntax at scrolled line ~400")
}

func TestPerfAuditSettingsSwitchAndPython(t *testing.T) {
	root, _ := setupPerfGitProject(t)
	toolsRoot := t.TempDir()
	var lookPathCalls atomic.Int64
	var wb *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		wb = newWorkbench(cx)
		wb.toolchain = toolchain.NewManager(toolsRoot, toolchain.WithLookPath(func(bin string) (string, error) {
			lookPathCalls.Add(1)
			return exec.LookPath(bin)
		}))
		openTrustedFixture(t, wb, root)
		return wb.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1280, 800))

	app.WaitFor("id:folder-entries >> text:server.go", 10*time.Second)
	app.Key("mod+,")
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.appearance.mainToolbar", uiWait)

	pages := []string{
		appearanceSettingsPage,
		keymapSettingsPage,
		fileTypesSettingsPage,
		inspectionsSettingsPage,
		editorColorSchemeSettingsPage,
		fileIconThemesPage,
		pythonSettingsPage,
		javaSettingsPage,
		goSettingsPage,
		cppSettingsPage,
		dotnetSettingsPage,
		rustSettingsPage,
		flutterDartSettingsPage,
		languageServersSettingsPage,
	}
	for _, page := range pages {
		p := page
		lookPathCalls.Store(0)
		start := time.Now()
		app.Post(func() { wb.showSettingsPage(p) })
		settings.Settle()
		d := time.Since(start)
		t.Logf("PERF_SETTINGS page=%-24s elapsed=%v lookPath=%d mounts=%d",
			p, d, lookPathCalls.Load(), countMountedNodes(settings))
	}

	// Verify warm repeat switch to Language Servers has 0 LookPath calls.
	settings.WaitUntil(uiWait, func() bool {
		return wb.lsToolsCache != nil && wb.lsToolsCache.get().ready
	})
	app.Post(func() { wb.showSettingsPage(appearanceSettingsPage) })
	settings.Settle()
	lookPathCalls.Store(0)
	app.Post(func() { wb.showSettingsPage(languageServersSettingsPage) })
	settings.Settle()
	if calls := lookPathCalls.Load(); calls != 0 {
		t.Fatalf("warm Language Servers switch triggered %d LookPath calls, want 0", calls)
	}

	// Verify Python packages list with 200 synthetic packages in .venv is async + virtualized.
	fakeVenv := filepath.Join(root, ".venv")
	fakeBin := filepath.Join(fakeVenv, "bin")
	fakeSite := filepath.Join(fakeVenv, "lib", "python3.12", "site-packages")
	if err := os.MkdirAll(fakeBin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(fakeSite, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fakeVenv, "pyvenv.cfg"), []byte("version = 3.12.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fakeBin, "python3"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range 200 {
		dist := filepath.Join(fakeSite, fmt.Sprintf("pkg_%03d-1.0.%d.dist-info", i, i))
		if err := os.MkdirAll(dist, 0o755); err != nil {
			t.Fatal(err)
		}
		meta := fmt.Sprintf("Metadata-Version: 2.1\nName: pkg-%03d\nVersion: 1.0.%d\nSummary: Sample package %d\n", i, i, i)
		if err := os.WriteFile(filepath.Join(dist, "METADATA"), []byte(meta), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	app.Post(func() { wb.showSettingsPage(appearanceSettingsPage) })
	settings.Settle()
	t0 := time.Now()
	app.Post(func() { wb.showSettingsPage(pythonDependenciesSettingsPage) })
	settings.Settle()
	pySwitch := time.Since(t0)
	settings.WaitFor("id:settings.python.packages.row.pkg-000", 5*time.Second)
	settings.Settle()
	pyMounts := countMountedNodes(settings)
	t.Logf("PERF_PYTHON_200PKGS switch=%v mounts_after_load=%d", pySwitch, pyMounts)
	if pyMounts > 650 {
		t.Fatalf("Python 200-packages table not virtualized: mounts=%d (want <= 650)", pyMounts)
	}
}

func TestPerfAuditLargeListsAndProjectTree(t *testing.T) {
	// Build a 2,500-file project (50 folders × 50 files).
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/big\n\ngo 1.27\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for d := range 50 {
		dir := filepath.Join(root, fmt.Sprintf("pkg_%02d", d))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for f := range 50 {
			p := filepath.Join(dir, fmt.Sprintf("file_%02d.go", f))
			if err := os.WriteFile(p, []byte("package pkg\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}

	var wb *workbench
	app := startLocalProjectWithWorkbench(t, root, func(w *workbench) { wb = w }, nsgotest.Size(1280, 800))
	app.WaitFor("id:folder-entries >> text:pkg_00", 10*time.Second)

	// Expand 20 folders (1,050+ visible tree nodes) and measure select latency + mount count.
	expandStart := time.Now()
	app.Post(func() {
		tree := wb.project.Get()
		expanded := []string{"."}
		for d := range 20 {
			name := fmt.Sprintf("pkg_%02d", d)
			tree.read(name)
			expanded = append(expanded, name)
		}
		tree.expanded.Set(expanded)
	})
	app.WaitFor("id:folder-entries >> text:file_00.go >> nth=0", 10*time.Second)
	app.Settle()
	expandDur := time.Since(expandStart)
	treeMounts := countMountedNodes(app)

	selStart := time.Now()
	for i := range 20 {
		idx := i
		app.Post(func() {
			tree := wb.project.Get()
			tree.selected.Set(filepath.Join("pkg_00", fmt.Sprintf("file_%02d.go", idx)))
		})
		app.Settle()
	}
	selAvg := time.Since(selStart) / 20
	t.Logf("PERF_PROJECT_TREE nodes=~1050 expand=%v mounts=%d select_avg=%v", expandDur, treeMounts, selAvg)
	if treeMounts > 800 {
		t.Fatalf("Project Tree exceeded virtualized mount budget: %d > 800", treeMounts)
	}

	// Verify virtualized Editor Completion Popup with 500 items.
	app.DoublePress("id:folder-entries >> text:file_00.go >> nth=0")
	app.WaitFor("id:document-editor >> text:package pkg", 10*time.Second)
	var tab *buffer
	app.WaitUntil(5*time.Second, func() bool {
		tab = wb.active.Get()
		return tab != nil
	})
	compItems := make([]baseeditor.CompletionItem, 500)
	for i := range compItems {
		compItems[i] = baseeditor.CompletionItem{
			Label:  fmt.Sprintf("CompletionSymbol_%03d", i),
			Detail: fmt.Sprintf("func(x int) error // #%d", i),
			Kind:   "function",
		}
	}
	beforeCompMounts := countMountedNodes(app)
	cStart := time.Now()
	app.Post(func() {
		tab.completion.Set(&editorCompletion{
			position: tab.caret.GetUntracked(),
			start:    tab.caret.GetUntracked(),
			version:  tab.version.GetUntracked(),
			items:    compItems,
		})
	})
	app.WaitFor("id:editor.completion", 5*time.Second)
	app.Settle()
	cOpenDur := time.Since(cStart)
	compMounts := countMountedNodes(app) - beforeCompMounts
	t.Logf("PERF_COMPLETION items=500 open=%v added_mounts=%d", cOpenDur, compMounts)
	if compMounts > 300 {
		t.Fatalf("500-item completion popup not virtualized: added_mounts=%d (want <= 300)", compMounts)
	}

	// Verify virtualized Build Console with 2,000 lines of output.
	app.Post(func() { tab.completion.Set(nil) })
	app.Settle()
	var bigOut strings.Builder
	for i := range 2000 {
		fmt.Fprintf(&bigOut, "pkg_%02d/file_%02d.go:%d:1: compiler output line %d\n", i%50, i%50, i+1, i)
	}
	bStart := time.Now()
	app.Post(func() {
		tree := wb.project.Get()
		session := &goExecution{
			executionConsole: newExecutionConsole(wb.cx),
			config:           goRunConfig{ID: "build:perf", Name: "go build ./..."},
			active:           core.NewSignal(wb.cx, true),
			build:            core.NewSignal(wb.cx, (*goBuildResult)(nil)),
		}
		tree.executions.build.Set(session)
		tree.docks.show(buildPaneID)
		session.appendOutput([]runOutput{{stream: workspace.GoStdout, text: bigOut.String()}})
	})
	app.WaitFor("id:build-output", 5*time.Second)
	app.Settle()
	bDur := time.Since(bStart)
	bMounts := countMountedNodes(app)
	t.Logf("PERF_BUILD_CONSOLE lines=2000 render=%v mounts=%d", bDur, bMounts)
	if bMounts > 800 {
		t.Fatalf("2,000-line build console exceeded mount budget: %d > 800", bMounts)
	}
}

func TestPerfAuditConsoleBurstCoalescing(t *testing.T) {
	const total = 2000
	var postCount atomic.Int64
	var mu sync.Mutex
	var delivered []int
	allDelivered := make(chan struct{})
	var allDeliveredOnce sync.Once

	var postMu sync.Mutex
	postClosed := false
	postCh := make(chan func(), 64)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for fn := range postCh {
			fn()
		}
	}()
	post := func(fn func()) {
		postMu.Lock()
		defer postMu.Unlock()
		if postClosed {
			return
		}
		postCount.Add(1)
		postCh <- fn
	}
	batcher := newConsoleBatcher(post, func(items []int) {
		mu.Lock()
		delivered = append(delivered, items...)
		complete := len(delivered) >= total
		mu.Unlock()
		if complete {
			allDeliveredOnce.Do(func() { close(allDelivered) })
		}
	})
	for i := range total {
		batcher.Add(i)
	}
	select {
	case <-allDelivered:
	case <-time.After(2 * time.Second):
	}
	stopped := make(chan struct{})
	postMu.Lock()
	postCh <- func() {
		batcher.Flush()
		batcher.Stop()
		close(stopped)
	}
	postMu.Unlock()
	<-stopped
	postMu.Lock()
	postClosed = true
	close(postCh)
	postMu.Unlock()
	<-done

	posts := postCount.Load()
	mu.Lock()
	got := len(delivered)
	ordered := true
	for i, v := range delivered {
		if v != i {
			ordered = false
			break
		}
	}
	mu.Unlock()
	t.Logf("PERF_CONSOLE_BURST chunks=%d ui_posts=%d reduction=%.2f%% ordered=%v",
		total, posts, (1-float64(posts)/float64(total))*100, ordered)
	if got != total || !ordered {
		t.Fatalf("delivered %d/%d items (ordered=%v), want all %d in order", got, total, ordered, total)
	}
	if posts > 10 {
		t.Fatalf("console burst coalescing sent %d UI posts for %d chunks, want <= 10", posts, total)
	}
}
