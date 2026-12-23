package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/pprof"
	"slices"
	"strings"
	"testing"
	"time"

	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestEditorCursorSwitchAndScrollPerf(t *testing.T) {
	root, _ := setupPerfGitProject(t)
	var wb *workbench
	app := startLocalProjectWithWorkbench(t, root, func(w *workbench) { wb = w }, nsgotest.Size(1280, 800))

	app.WaitFor("id:folder-entries >> text:large.go", 10*time.Second)
	app.Post(func() {
		wb.appearance.Set(islandsDark)
	})
	app.DoublePress("id:folder-entries >> text:large.go")
	app.WaitFor("id:document-editor >> text:package main", 10*time.Second)

	// Wait for initial syntax colors on line 0 ("package").
	plainTextColor := core.RGB(schemeColors["editorText"][1])
	app.WaitUntil(10*time.Second, func() bool {
		c := app.SpanStyle("id:document-editor >> text:package").Color
		return c != 0 && c != plainTextColor
	})

	var activeTab *buffer
	app.WaitUntil(5*time.Second, func() bool {
		activeTab = wb.active.Get()
		return activeTab != nil && activeTab.path.Get() == "large.go"
	})
	// Focus editor and wait for outline / initial async tasks to settle.
	app.Post(func() {
		activeTab.ref.Focus()
		activeTab.ref.SetSelections([]baseeditor.Selection{{Anchor: baseeditor.Position{Line: 8, Column: 0}, Head: baseeditor.Position{Line: 8, Column: 0}}})
	})
	app.Settle()
	time.Sleep(150 * time.Millisecond)

	// Profile 30 cursor line switches (20 Down, 10 Up).
	var profFile *os.File
	if profPath := os.Getenv("NATIVEIDEA_CURSOR_PROFILE"); profPath != "" {
		f, err := os.Create(profPath)
		if err != nil {
			t.Fatal(err)
		}
		profFile = f
		if err := pprof.StartCPUProfile(f); err != nil {
			t.Fatal(err)
		}
	}

	steps := 30
	downSteps := 20
	if raceDetectorEnabled {
		steps = 6
		downSteps = 4
	}
	handlerSamples := make([]time.Duration, 0, steps)
	settleSamples := make([]time.Duration, 0, steps)
	for stepIdx := range steps {
		cmd := baseeditor.MoveDown
		if stepIdx >= downSteps {
			cmd = baseeditor.MoveUp
		}
		var hDur time.Duration
		sStart := time.Now()
		app.Post(func() {
			hStart := time.Now()
			activeTab.ref.Run(cmd)
			hDur = time.Since(hStart)
		})
		app.Settle()
		settleSamples = append(settleSamples, time.Since(sStart))
		handlerSamples = append(handlerSamples, hDur)
	}

	if profFile != nil {
		pprof.StopCPUProfile()
		_ = profFile.Close()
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
	cAvg, cP50, cP95, cMax := summarize(settleSamples)
	cursorLine := fmt.Sprintf("CURSOR_PERF target=%s lines=~2800 steps=%d handler(avg=%v p50=%v p95=%v max=%v) step(avg=%v p50=%v p95=%v max=%v)",
		nsgotest.Target(), steps, hAvg, hP50, hP95, hMax, cAvg, cP50, cP95, cMax)
	t.Log(cursorLine)

	// Now test scrolling down to line ~400 and check syntax highlighting!
	targetLine := 400
	marker := "Handle19("
	srcLines := strings.Split(activeTab.text, "\n")
	for l := 395; l < min(430, len(srcLines)); l++ {
		if idx := strings.Index(srcLines[l], ") Handle"); idx >= 0 {
			start := idx + 2
			end := start
			for end < len(srcLines[l]) && srcLines[l][end] != '(' && srcLines[l][end] != ' ' {
				end++
			}
			targetLine = l
			marker = srcLines[l][start:end] + "("
			break
		}
	}

	scrollLine := ""
	if nsgotest.Target() == "" {
		scrollStart := time.Now()
		app.ScrollTo("id:editor-scroll", core.Point{Y: core.Points((targetLine - 5) * codeLine)})
		scrollElapsed := time.Since(scrollStart)

		app.WaitFor("id:editor-text >> text:"+marker, 5*time.Second)
		immediateColor := app.SpanStyle("id:editor-text >> text:" + marker).Color
		visRange := activeTab.ref.VisibleRange()
		scrollLine = fmt.Sprintf("SCROLL_PERF target=%s scrollTo=%v targetLine=%d marker=%s visRange=%d..%d immediateColor=%#08x plain=%#08x",
			nsgotest.Target(), scrollElapsed, targetLine, marker, visRange.Start.Line, visRange.End.Line, uint32(immediateColor), uint32(plainTextColor))
		t.Log(scrollLine)
	}

	// Also test programmatic SetScrollOffset (which scrolls via NSGo ScrollTo + scrollY.Set).
	progTargetLine := 400
	progMarker := marker
	progStart := time.Now()
	app.Post(func() {
		activeTab.ref.SetScrollOffset(core.Point{Y: core.Points((progTargetLine - 5) * codeLine)})
	})
	app.Settle()
	progElapsed := time.Since(progStart)
	app.WaitFor("id:editor-text >> text:"+progMarker, 5*time.Second)
	progColor := app.SpanStyle("id:editor-text >> text:" + progMarker).Color
	progVis := activeTab.ref.VisibleRange()
	progLine := fmt.Sprintf("PROG_SCROLL_PERF target=%s setScrollOffset=%v targetLine=%d marker=%s vis=%d..%d color=%#08x plain=%#08x colored=%v",
		nsgotest.Target(), progElapsed, progTargetLine, progMarker, progVis.Start.Line, progVis.End.Line, uint32(progColor), uint32(plainTextColor), progColor != 0 && progColor != plainTextColor)
	t.Log(progLine)

	// Also test wheel scroll (app.Scroll). Use a shorter distance under -race
	// because nsgotest steps wheel drags by small per-frame increments.
	wheelLines := 200
	if raceDetectorEnabled {
		wheelLines = 5
	}
	wheelStart := time.Now()
	app.Scroll("id:editor-scroll", core.Points(wheelLines*codeLine))
	wheelElapsed := time.Since(wheelStart)
	wheelVis := activeTab.ref.VisibleRange()
	wheelMarker := ""
	for l := wheelVis.Start.Line + 2; l < min(wheelVis.End.Line-1, len(srcLines)); l++ {
		if idx := strings.Index(srcLines[l], ") Handle"); idx >= 0 {
			start := idx + 2
			end := start
			for end < len(srcLines[l]) && srcLines[l][end] != '(' && srcLines[l][end] != ' ' {
				end++
			}
			wheelMarker = srcLines[l][start:end] + "("
			break
		}
	}
	var wheelColor core.Color
	if wheelMarker != "" {
		app.WaitFor("id:editor-text >> text:"+wheelMarker, 5*time.Second)
		wheelColor = app.SpanStyle("id:editor-text >> text:" + wheelMarker).Color
	}
	wheelLine := fmt.Sprintf("WHEEL_SCROLL_PERF target=%s wheelScroll=%v newVis=%d..%d marker=%s color=%#08x plain=%#08x colored=%v",
		nsgotest.Target(), wheelElapsed, wheelVis.Start.Line, wheelVis.End.Line, wheelMarker, uint32(wheelColor), uint32(plainTextColor), wheelColor != 0 && wheelColor != plainTextColor)
	t.Log(wheelLine)

	if logPath := os.Getenv("NATIVEIDEA_PERF_LOG"); logPath != "" {
		_ = os.WriteFile(logPath, []byte(strings.Join([]string{cursorLine, scrollLine, progLine, wheelLine}, "\n")+"\n"), 0o644)
	}
	if _, err := os.Stat(filepath.Join(root, "large.go")); err != nil {
		t.Fatal(err)
	}
}
