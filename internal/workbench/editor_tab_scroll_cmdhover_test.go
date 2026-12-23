package workbench

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"slices"
	"strings"
	"testing"
	"time"

	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func repoRootForBench(t *testing.T) string {
	t.Helper()
	if _, file, _, ok := runtime.Caller(0); ok {
		root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
		if _, err := os.Stat(filepath.Join(root, "locales", "catalog_gen.go")); err == nil {
			return root
		}
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Clean(filepath.Join(wd, "..", ".."))
	if _, err := os.Stat(filepath.Join(root, "locales", "catalog_gen.go")); err != nil {
		t.Skipf("locales/catalog_gen.go not available at %s: %v", root, err)
	}
	return root
}

func setupCatalogGenFixture(t *testing.T) (string, []string) {
	t.Helper()
	repo := repoRootForBench(t)
	root := t.TempDir()
	files := []struct {
		src, dst string
	}{
		{"go.mod", "go.mod"},
		{"locales/catalog_gen.go", "locales/catalog_gen.go"},
		{"internal/workbench/editor_pane.go", "editor_pane.go"},
		{"internal/workbench/workbench.go", "workbench.go"},
		{"DESIGN.md", "DESIGN.md"},
	}
	var openPaths []string
	for _, f := range files {
		data, err := os.ReadFile(filepath.Join(repo, f.src))
		if err != nil {
			t.Fatalf("read %s: %v", f.src, err)
		}
		dst := filepath.Join(root, f.dst)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if f.dst != "go.mod" {
			openPaths = append(openPaths, f.dst)
		}
	}
	return root, openPaths
}

func summarizeDurations(vals []time.Duration) (avg, p50, p95, maxD time.Duration) {
	if len(vals) == 0 {
		return 0, 0, 0, 0
	}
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

// TestSingleClickTabSwitchFromFocusedEditor verifies that clicking anywhere on
// an inactive tab (full height and padding) switches tabs immediately on the
// first click even when the editor currently has keyboard focus.
func TestSingleClickTabSwitchFromFocusedEditor(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.com/tabs\n\ngo 1.24\n")
	writeSearchFixture(t, root, "alpha.go", "package main\n\nfunc Alpha() int { return 1 }\n")
	writeSearchFixture(t, root, "beta.go", "package main\n\nfunc Beta() int { return 2 }\n")
	writeSearchFixture(t, root, "gamma.go", "package main\n\nfunc Gamma() int { return 3 }\n")

	var wb *workbench
	app := startLocalProjectWithWorkbench(t, root, func(w *workbench) { wb = w }, nsgotest.Size(1200, 760))
	app.WaitFor("id:folder-entries >> text:alpha.go", uiWait)

	for _, name := range []string{"alpha.go", "beta.go", "gamma.go"} {
		app.DoublePress("id:folder-entries >> text:" + name)
		app.WaitFor("role:tab "+name, uiWait)
	}

	// Verify document-tab fills the full height of document-tab-slot (zero top/bottom dead zone).
	slot := app.Find("id:document-tab-slot >> nth=0")
	tabBtn := app.Find("role:tab alpha.go")
	if slot.Bounds().Size.Height <= 0 || tabBtn.Bounds().Size.Height < slot.Bounds().Size.Height-2 {
		t.Fatalf("document-tab height %.1f does not fill document-tab-slot height %.1f",
			tabBtn.Bounds().Size.Height, slot.Bounds().Size.Height)
	}

	// Focus the active editor (gamma.go), then verify single PressDown switches immediately!
	app.Post(func() { wb.active.Get().ref.Focus() })
	app.Settle()
	if !wb.active.Get().editorFocus.Get() {
		t.Fatal("expected gamma.go editor to be focused before clicking tab")
	}

	if nsgotest.Target() == "" {
		// Single PressDown on alpha.go activates immediately without waiting for mouse-up.
		app.PressDown("role:tab alpha.go")
		if got := wb.active.Get().path.Get(); got != "alpha.go" {
			t.Fatalf("after single PressDown on alpha.go: active=%q, want alpha.go", got)
		}
	}

	// Rapid single-click cycling across all 3 tabs while editor is focused.
	for _, target := range []string{"beta.go", "gamma.go", "alpha.go", "gamma.go", "beta.go"} {
		app.Post(func() { wb.active.Get().ref.Focus() })
		app.Settle()
		app.Press("role:tab " + target)
		if got := wb.active.Get().path.Get(); got != target {
			t.Fatalf("after single click on %s: active=%q", target, got)
		}
	}
}

// TestRealCatalogGenScrollAndTabBench measures latency on the real 67k-line
// locales/catalog_gen.go for tab switching, rapid downward scrolling, and
// continuous scrollbar-thumb drag jumps.
func TestRealCatalogGenScrollAndTabBench(t *testing.T) {
	root, files := setupCatalogGenFixture(t)
	var wb *workbench
	app := startLocalProjectWithWorkbench(t, root, func(w *workbench) { wb = w }, nsgotest.Size(1280, 820))
	app.WaitFor("id:folder-entries >> text:DESIGN.md", 10*time.Second)

	for _, rel := range files {
		path := rel
		app.Post(func() {
			wb.openFile(wb.project.Get().root, path, false)
		})
		app.WaitUntil(15*time.Second, func() bool {
			b := wb.active.Get()
			return b != nil && filepath.ToSlash(b.path.Get()) == path
		})
		app.Settle()
	}
	time.Sleep(400 * time.Millisecond)

	var tabs []*buffer
	app.Post(func() { tabs = slices.Clone(wb.allTabs()) })
	app.Settle()
	if len(tabs) != len(files) {
		t.Fatalf("opened %d tabs, want %d", len(tabs), len(files))
	}

	// Warm up each tab once.
	for _, tab := range tabs {
		target := tab
		app.Post(func() { wb.activateTab(target, true) })
		app.Settle()
	}

	var tabSwitchSamples []time.Duration
	var tabSettleSamples []time.Duration
	tabPerFile := make(map[string][]time.Duration)
	for range 3 {
		for _, tab := range tabs {
			target := tab
			name := filepath.Base(target.path.Get())
			var uiDur time.Duration
			wallStart := time.Now()
			app.Post(func() {
				s := time.Now()
				wb.activateTab(target, true)
				uiDur = time.Since(s)
			})
			app.Settle()
			wallDur := time.Since(wallStart)
			tabSwitchSamples = append(tabSwitchSamples, uiDur)
			tabSettleSamples = append(tabSettleSamples, wallDur)
			tabPerFile[name] = append(tabPerFile[name], wallDur)
		}
	}
	tsAvg, tsP50, tsP95, tsMax := summarizeDurations(tabSwitchSamples)
	tpAvg, tpP50, tpP95, tpMax := summarizeDurations(tabSettleSamples)
	t.Logf("TAB_SWITCH_REAL_FILES files=%d ui(avg=%v p50=%v p95=%v max=%v) settle(avg=%v p50=%v p95=%v max=%v)",
		len(tabs), tsAvg, tsP50, tsP95, tsMax, tpAvg, tpP50, tpP95, tpMax)
	for _, rel := range files {
		name := filepath.Base(rel)
		a, _, p95, mx := summarizeDurations(tabPerFile[name])
		t.Logf("  tab %-20s settle avg=%v p95=%v max=%v", name, a, p95, mx)
	}

	var catTab *buffer
	for _, tab := range tabs {
		if filepath.Base(tab.path.Get()) == "catalog_gen.go" {
			catTab = tab
			break
		}
	}
	if catTab == nil {
		t.Fatal("catalog_gen.go tab not found")
	}
	app.Post(func() { wb.activateTab(catTab, true) })
	app.Settle()
	totalLines := strings.Count(catTab.text, "\n") + 1
	_, lineHeight := editorFontLayout(wb.currentEditorFont.Get(), catTab.fontZoom)
	scrollBounds := app.Find("id:editor-scroll").Bounds()
	textBounds := app.Find("id:editor-text").Bounds()
	// Subtract viewport height (plus any scroll-beyond-last-line padding) so step 40 lands on the last full screen of lines.
	contentH := min(textBounds.Size.Height, core.Points(totalLines)*lineHeight)
	maxScrollY := max(core.Points(0), contentH-scrollBounds.Size.Height*2)
	t.Logf("CATALOG_GEN lines=%d bytes=%d textH=%.0f viewportH=%.0f maxScrollY=%.0f", totalLines, len(catTab.text), textBounds.Size.Height, scrollBounds.Size.Height, maxScrollY)

	var profFile *os.File
	if profPath := os.Getenv("CATALOG_SCROLL_CPUPROFILE"); profPath != "" {
		f, err := os.Create(profPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := pprof.StartCPUProfile(f); err != nil {
			f.Close()
			t.Fatal(err)
		}
		profFile = f
	}

	// 2A. Rapid downward scroll sweeps (0 -> bottom in 40 fast bursts).
	const fastSteps = 40
	fastStepY := maxScrollY / core.Points(fastSteps)
	var fastSamples []time.Duration
	blankCount := 0
	for i := 1; i <= fastSteps; i++ {
		y := core.Points(i) * fastStepY
		start := time.Now()
		app.ScrollTo("id:editor-scroll", core.Point{Y: y})
		elapsed := time.Since(start)
		fastSamples = append(fastSamples, elapsed)
		vis := catTab.ref.VisibleRange()
		if vis.End.Line <= vis.Start.Line {
			t.Logf("  emptyVis at step %d/%d y=%.0f offset=%+v vis=%+v", i, fastSteps, y, catTab.ref.ScrollOffset(), vis)
			blankCount++
		}
	}
	fAvg, fP50, fP95, fMax := summarizeDurations(fastSamples)
	t.Logf("CATALOG_FAST_SCROLL steps=%d avg=%v p50=%v p95=%v max=%v emptyVis=%d",
		len(fastSamples), fAvg, fP50, fP95, fMax, blankCount)
	if blankCount != 0 {
		t.Fatalf("CATALOG_FAST_SCROLL observed %d empty/blank visible ranges", blankCount)
	}

	// 2B. Continuous scrollbar-thumb drag jumps across the entire file.
	targets := []float64{0.0, 0.05, 0.10, 0.15, 0.20, 0.25, 0.30, 0.35, 0.40, 0.45,
		0.50, 0.55, 0.60, 0.65, 0.70, 0.75, 0.80, 0.85, 0.90, 0.95, 1.0,
		0.90, 0.80, 0.70, 0.60, 0.50, 0.40, 0.30, 0.20, 0.10}
	var dragSamples []time.Duration
	for _, frac := range targets {
		y := core.Points(float64(maxScrollY) * frac)
		start := time.Now()
		app.ScrollTo("id:editor-scroll", core.Point{Y: y})
		elapsed := time.Since(start)
		dragSamples = append(dragSamples, elapsed)
	}
	if profFile != nil {
		pprof.StopCPUProfile()
		_ = profFile.Close()
	}
	dAvg, dP50, dP95, dMax := summarizeDurations(dragSamples)
	t.Logf("CATALOG_THUMB_DRAG ticks=%d avg=%v p50=%v p95=%v max=%v",
		len(dragSamples), dAvg, dP50, dP95, dMax)

	// Verify mid-file and near-bottom render real syntax-colored text with zero blank regions.
	lines := strings.Split(catTab.text, "\n")
	plainColor := core.RGB(schemeColors["editorText"][0])
	for _, tc := range []struct {
		label string
		frac  float64
	}{
		{"mid-file", 0.50},
		{"near-bottom", 0.96},
	} {
		app.ScrollTo("id:editor-scroll", core.Point{Y: core.Points(float64(maxScrollY) * tc.frac)})
		time.Sleep(120 * time.Millisecond)
		app.Settle()
		vis := catTab.ref.VisibleRange()
		if vis.End.Line <= vis.Start.Line+5 {
			t.Fatalf("%s visible range too narrow: %+v", tc.label, vis)
		}
		foundKeyword := false
		for l := vis.Start.Line; l <= vis.End.Line && l < len(lines) && !foundKeyword; l++ {
			trimmed := strings.TrimSpace(lines[l])
			for _, kw := range []string{"func", "if", "return"} {
				if !strings.HasPrefix(trimmed, kw+" ") {
					continue
				}
				sel := "id:editor-text >> text:" + kw + " >> nth=0"
				if app.Exists(sel) {
					foundKeyword = true
					app.WaitUntil(5*time.Second, func() bool {
						c := app.SpanStyle(sel).Color
						return c != 0 && c != plainColor
					})
					break
				}
			}
		}
		if !foundKeyword {
			t.Errorf("%s expected rendered Go code in lines %d..%d", tc.label, vis.Start.Line, vis.End.Line)
		}
	}
}

func TestIsNavigableHoverToken(t *testing.T) {
	src := strings.Join([]string{
		"package demo",
		"",
		"// Compute comment line",
		`var msg = "Compute string literal"`,
		"func Run() int {",
		"\treturn Compute(42)",
		"}",
	}, "\n")

	rng := func(line int, substr string) baseeditor.Range {
		l := strings.Split(src, "\n")[line]
		col := strings.Index(l, substr)
		if col < 0 {
			t.Fatalf("%q not found on line %d", substr, line)
		}
		return baseeditor.Range{
			Start: baseeditor.Position{Line: line, Column: col},
			End:   baseeditor.Position{Line: line, Column: col + len(substr)},
		}
	}

	if isNavigableHoverToken("go", src, rng(0, "package")) {
		t.Error("Go keyword 'package' should not be navigable")
	}
	if isNavigableHoverToken("go", src, rng(2, "Compute")) {
		t.Error("identifier inside // comment should not be navigable")
	}
	if isNavigableHoverToken("go", src, rng(3, "Compute")) {
		t.Error("identifier inside string literal should not be navigable")
	}
	if isNavigableHoverToken("go", src, rng(4, "func")) {
		t.Error("Go keyword 'func' should not be navigable")
	}
	if isNavigableHoverToken("go", src, rng(5, "return")) {
		t.Error("Go keyword 'return' should not be navigable")
	}
	if isNavigableHoverToken("go", src, rng(5, "42")) {
		t.Error("numeric literal should not be navigable")
	}
	if !isNavigableHoverToken("go", src, rng(5, "Compute")) {
		t.Error("method call 'Compute' should be navigable")
	}
}

// TestCmdHoverHandCursorAndDefinitionLink exercises all Cmd+Hover / Ctrl+Hover
// state transitions: normal hover, Cmd+hover over jumpable method -> CursorPointer
// + underline, move to whitespace/keyword/comment -> CursorText, press/release
// Cmd while hovering without moving mouse, and Cmd+Click jump to definition.
func TestCmdHoverHandCursorAndDefinitionLink(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.com/hoverdemo\n\ngo 1.24\n")
	writeSearchFixture(t, root, "helper.go", "package main\n\n// ComputeValue doubles its input.\nfunc ComputeValue(v int) int {\n\treturn v * 2\n}\n")
	writeSearchFixture(t, root, "main.go", strings.Join([]string{
		"package main",
		"",
		"// ComputeValue comment reference",
		"func RunDemo() int {",
		"\tmsg := \"ComputeValue literal\"",
		"\t_ = msg",
		"\treturn ComputeValue(21)",
		"}",
		"",
	}, "\n"))

	var wb *workbench
	app := startLocalProjectWithWorkbench(t, root, func(w *workbench) { wb = w }, nsgotest.Size(1200, 760))
	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:document-editor >> text:ComputeValue(21)", uiWait)

	var mainTab *buffer
	app.WaitUntil(uiWait, func() bool {
		mainTab = wb.active.Get()
		return mainTab != nil && mainTab.path.Get() == "main.go"
	})

	// Blur the hidden text input so headless KeyDown("meta") populates held modifier keys cleanly
	// (on real macOS, mouseMoved always carries NSEvent.modifierFlags even while editing).
	app.Post(func() { mainTab.ref.Blur() })
	app.Settle()

	callPt := editorPointForSubstring(t, app, wb, "ComputeValue(21)")
	// Aim directly at "ComputeValue" (left half of "ComputeValue(21)").
	callPt.X -= 16
	keywordPt := editorPointForSubstring(t, app, wb, "return ComputeValue")
	keywordPt.X -= 48
	commentPt := editorPointForSubstring(t, app, wb, "comment reference")
	wsPt := core.Point{X: callPt.X + 220, Y: callPt.Y}

	// 1. Hover over ComputeValue WITHOUT Cmd -> normal I-beam CursorText, no link.
	app.HoverAt("id:editor-text", callPt)
	if got := app.ActiveCursor().Cursor; got != core.CursorText {
		t.Fatalf("hover without Cmd: cursor = %v, want CursorText", got)
	}
	if link := mainTab.definitionLink.Get(); link.Start != link.End {
		t.Fatalf("hover without Cmd: unexpected active definitionLink %+v", link)
	}

	// 2. Press Cmd (KeyDown) while ALREADY hovering over ComputeValue (no mouse move!) -> CursorPointer + active definitionLink!
	app.KeyDown("meta")
	app.WaitUntil(uiWait, func() bool {
		return mainTab.definitionLink.Get().Start != mainTab.definitionLink.Get().End &&
			app.ActiveCursor().Cursor == core.CursorPointer
	})
	if got := app.ActiveCursor().Cursor; got != core.CursorPointer {
		t.Fatalf("KeyDown(meta) while hovering ComputeValue: cursor = %v, want CursorPointer", got)
	}

	// 3. Move onto whitespace while STILL holding Cmd -> immediately restores CursorText & clears link.
	app.HoverAt("id:editor-text", wsPt)
	if got := app.ActiveCursor().Cursor; got != core.CursorText {
		t.Fatalf("Cmd+hover on whitespace: cursor = %v, want CursorText", got)
	}
	if link := mainTab.definitionLink.Get(); link.Start != link.End {
		t.Fatalf("Cmd+hover on whitespace: definitionLink not cleared: %+v", link)
	}

	// 4. Move onto keyword ("return") and comment with Cmd held -> stays CursorText.
	app.HoverAt("id:editor-text", keywordPt)
	time.Sleep(60 * time.Millisecond)
	app.Settle()
	if got := app.ActiveCursor().Cursor; got != core.CursorText {
		t.Fatalf("Cmd+hover on keyword: cursor = %v, want CursorText", got)
	}
	app.HoverAt("id:editor-text", commentPt)
	time.Sleep(60 * time.Millisecond)
	app.Settle()
	if got := app.ActiveCursor().Cursor; got != core.CursorText {
		t.Fatalf("Cmd+hover on comment: cursor = %v, want CursorText", got)
	}

	// 5. Move back onto ComputeValue with Cmd still held -> cached instant CursorPointer!
	app.HoverAt("id:editor-text", callPt)
	app.WaitUntil(uiWait, func() bool {
		return app.ActiveCursor().Cursor == core.CursorPointer &&
			mainTab.definitionLink.Get().Start != mainTab.definitionLink.Get().End
	})

	// 6. Release Cmd (KeyUp) without moving mouse -> immediately restores CursorText & clears link!
	app.KeyUp("meta")
	app.WaitUntil(uiWait, func() bool {
		return app.ActiveCursor().Cursor == core.CursorText &&
			mainTab.definitionLink.Get().Start == mainTab.definitionLink.Get().End
	})

	// 7. Cmd+Click on ComputeValue jumps to helper.go definition and restores CursorText!
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("gopls is required for Go Cmd+Click navigation")
	}
	app.KeyDown("meta")
	app.HoverAt("id:editor-text", callPt)
	app.WaitUntil(uiWait, func() bool {
		return app.ActiveCursor().Cursor == core.CursorPointer
	})
	app.PressAtWith("id:editor-text", callPt, primaryJumpModifier())
	app.KeyUp("meta")
	app.WaitUntil(uiWait, func() bool {
		b := wb.active.Get()
		return b != nil && b.path.Get() == "helper.go"
	})
	if link := mainTab.definitionLink.Get(); link.Start != link.End {
		t.Fatalf("after Cmd+Click: definitionLink still active on mainTab: %+v", link)
	}
}
