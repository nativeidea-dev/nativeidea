package workbench

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/google/go-dap"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/godebug"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func collectScrollViews(root *nsgotest.View) (horizontal, vertical []*nsgotest.View) {
	if root == nil {
		return nil, nil
	}
	var walk func(v *nsgotest.View)
	walk = func(v *nsgotest.View) {
		if v == nil {
			return
		}
		if v.Kind == nsgotest.KindScroll {
			if v.Scroll.Horizontal {
				horizontal = append(horizontal, v)
			} else {
				vertical = append(vertical, v)
			}
		}
		for _, child := range v.Children {
			walk(child)
		}
	}
	walk(root)
	return horizontal, vertical
}

func assertSingleUnifiedHorizontalScroll(t *testing.T, root *nsgotest.View, wantHorizontalID, wantVerticalID string) {
	t.Helper()
	horizontal, vertical := collectScrollViews(root)
	if len(horizontal) != 1 {
		ids := make([]string, len(horizontal))
		for i, v := range horizontal {
			ids[i] = v.Props.TestID
		}
		t.Fatalf("horizontal scroll count inside %q = %d (%v), want exactly 1 (%q)", root.Props.TestID, len(horizontal), ids, wantHorizontalID)
	}
	if horizontal[0].Props.TestID != wantHorizontalID {
		t.Fatalf("horizontal scroll TestID = %q, want %q", horizontal[0].Props.TestID, wantHorizontalID)
	}
	if len(vertical) != 1 {
		ids := make([]string, len(vertical))
		for i, v := range vertical {
			ids[i] = v.Props.TestID
		}
		t.Fatalf("vertical scroll count inside %q = %d (%v), want exactly 1 (%q)", root.Props.TestID, len(vertical), ids, wantVerticalID)
	}
	if vertical[0].Props.TestID != wantVerticalID {
		t.Fatalf("vertical scroll TestID = %q, want %q", vertical[0].Props.TestID, wantVerticalID)
	}
}

func assertAlignedShift(t *testing.T, before, after []core.Points, wantDelta core.Points) {
	t.Helper()
	if len(before) < 2 || len(before) != len(after) {
		t.Fatalf("invalid origin slices: before=%v after=%v", before, after)
	}
	for i := 1; i < len(before); i++ {
		if math.Abs(float64(before[i]-before[0])) > 0.5 {
			t.Fatalf("lines were not left-aligned before horizontal scroll: line 0 at %v, line %d at %v", before[0], i, before[i])
		}
	}
	for i := range before {
		gotDelta := before[i] - after[i]
		if math.Abs(float64(gotDelta-wantDelta)) > 1.5 {
			t.Fatalf("line %d horizontal shift = %v (before=%v after=%v), want %v", i, gotDelta, before[i], after[i], wantDelta)
		}
		if i > 0 && math.Abs(float64(after[i]-after[0])) > 0.5 {
			t.Fatalf("lines drifted out of alignment after horizontal scroll: line 0 at %v, line %d at %v", after[0], i, after[i])
		}
	}
}

func TestRunConsoleUnifiedHorizontalScroll(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.org/consolescroll\n\ngo 1.22\n")
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {\n\tprintln(\"ok\")\n}\n")

	var w *workbench
	var session *goExecution
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Size(960, 640))
	app.WaitFor("id:folder-entries", uiWait)

	longLine0 := "LINE0-PREFIX " + strings.Repeat("alpha-beta-gamma-0123456789 ", 12) + "TAIL_ZERO"
	longLine1 := "LINE1-PREFIX " + strings.Repeat("delta-epsilon-zeta-987654321 ", 14) + "FAR_RIGHT_MATCH"
	longLine2 := "LINE2-PREFIX " + strings.Repeat("theta-iota-kappa-abcdefghij ", 10) + "main.go:3:1"
	shortLine3 := "LINE3-SHORT"

	app.Post(func() {
		tree := w.project.Get()
		console := newExecutionConsole(w.cx)
		session = &goExecution{
			executionConsole: console,
			config:           goRunConfig{ID: "run:hscroll", Name: "Horizontal Scroll Test", WorkingDirectory: root},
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
		session.appendOutput([]runOutput{
			{stream: workspace.GoStdout, text: longLine0 + "\n"},
			{stream: workspace.GoStderr, text: longLine1 + "\n"},
			{stream: workspace.GoStdout, text: longLine2 + "\n"},
			{stream: workspace.GoStdout, text: shortLine3 + "\n"},
		})
	})
	app.WaitFor("id:run-output.hscroll", uiWait)
	app.WaitFor("id:run-output.text.3", uiWait)
	app.Settle()

	// 1. Verify single unified horizontal scroll view with zero per-row scroll views.
	assertSingleUnifiedHorizontalScroll(t, app.Find("id:run-output"), "run-output.hscroll", "run-output.list")

	hscroll := app.Find("id:run-output.hscroll")
	if hscroll.Content.Width <= hscroll.Frame.Size.Width+100 {
		t.Fatalf("expected horizontal overflow when soft wrap is off: content=%v frame=%v", hscroll.Content.Width, hscroll.Frame.Size.Width)
	}

	// Verify selectable text is preserved.
	if got := app.Find("id:run-output.text").Props.Selectable; got != core.SelectableOn {
		t.Fatalf("console line Selectable = %v, want SelectableOn", got)
	}

	// 2. Verify scrolling horizontally shifts ALL visible rows synchronously and preserves alignment.
	selectors := []string{"id:run-output.text", "id:run-output.text.1", "id:run-output.text.2", "id:run-output.text.3"}
	before := make([]core.Points, len(selectors))
	for i, sel := range selectors {
		before[i] = app.Find(sel).Bounds().Origin.X
	}
	vbarBefore := app.Find("id:run-output.vbar").Bounds().Origin.X

	const shift core.Points = 240
	app.ScrollTo("id:run-output.hscroll", core.Point{X: shift})
	app.Settle()

	if got := app.Find("id:run-output.hscroll").Offset.X; math.Abs(float64(got-shift)) > 1.5 {
		t.Fatalf("hscroll Offset.X = %v, want %v", got, shift)
	}
	after := make([]core.Points, len(selectors))
	for i, sel := range selectors {
		after[i] = app.Find(sel).Bounds().Origin.X
	}
	assertAlignedShift(t, before, after, shift)

	// Pinned vertical scrollbar must stay at the viewport's right edge while scrolled horizontally.
	vbarAfter := app.Find("id:run-output.vbar").Bounds().Origin.X
	if math.Abs(float64(vbarAfter-vbarBefore)) > 0.5 {
		t.Fatalf("vertical scrollbar moved horizontally during hscroll: before=%v after=%v", vbarBefore, vbarAfter)
	}

	// 3. Verify toggling Soft Wrap ON resets horizontal scroll, eliminates horizontal overflow, and wraps lines.
	unwrappedHeight := app.Find("id:run-output.text.1").Bounds().Size.Height
	app.Press("id:run.wrap")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:run-output.text.1").Bounds().Size.Height > unwrappedHeight
	})
	app.Settle()
	wrappedHScroll := app.Find("id:run-output.hscroll")
	if wrappedHScroll.Offset.X > 1 {
		t.Fatalf("hscroll Offset.X did not reset when soft wrap enabled: %v", wrappedHScroll.Offset.X)
	}
	if wrappedHScroll.Content.Width > wrappedHScroll.Frame.Size.Width+1 {
		t.Fatalf("horizontal overflow persisted with soft wrap enabled: content=%v frame=%v", wrappedHScroll.Content.Width, wrappedHScroll.Frame.Size.Width)
	}

	// 4. Verify toggling Soft Wrap back OFF restores unwrapped single-line height and unified horizontal scroll.
	app.Press("id:run.wrap")
	app.WaitUntil(uiWait, func() bool {
		return math.Abs(float64(app.Find("id:run-output.text.1").Bounds().Size.Height-unwrappedHeight)) <= 1
	})
	app.Settle()
	app.ScrollTo("id:run-output.hscroll", core.Point{X: 160})
	app.Settle()
	if got := app.Find("id:run-output.hscroll").Offset.X; math.Abs(float64(got-160)) > 1.5 {
		t.Fatalf("hscroll after disabling soft wrap = %v, want 160", got)
	}

	// 5. Verify Find in Console matches and reveals a far-right token horizontally.
	app.ScrollTo("id:run-output.hscroll", core.Point{X: 0})
	app.Settle()
	app.Press("id:run.find")
	app.WaitFor("id:run.find.query", uiWait)
	app.Type("id:run.find.query", "FAR_RIGHT_MATCH")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:run.find.count").Text == "1/1" })
	app.WaitUntil(uiWait, func() bool { return app.Find("id:run-output.hscroll").Offset.X > 100 })
	app.Key("Escape")
	app.WaitForGone("id:run.find.query", uiWait)

	// 6. Verify source-link span is marked clickable and clicking it AFTER scrolling horizontally opens main.go:3:1.
	line2View := app.Find("id:run-output.text.2")
	hasSourceLink := false
	for _, span := range line2View.Spans {
		if span.Link && span.End <= len(line2View.Text) && strings.Contains(line2View.Text[span.Start:span.End], "main.go:3:1") {
			hasSourceLink = true
			break
		}
	}
	if !hasSourceLink {
		t.Fatalf("expected source link span for main.go:3:1 in line 2, got spans=%v", line2View.Spans)
	}
	// Scroll horizontally toward the right end of line 2 where main.go:3:1 lives, then press the link span directly.
	hsBeforeLink := app.Find("id:run-output.hscroll")
	linkScrollX := max(core.Points(0), hsBeforeLink.Content.Width-hsBeforeLink.Frame.Size.Width)
	app.ScrollTo("id:run-output.hscroll", core.Point{X: linkScrollX})
	app.Settle()
	if got := app.Find("id:run-output.hscroll").Offset.X; got <= 100 {
		t.Fatalf("expected horizontal scroll before clicking link, got Offset.X=%v", got)
	}
	app.Press("id:run-output >> text:main.go:3:1")
	app.WaitFor("id:editor-text >> text:package main", uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find("id:caret-position").Text == "3:1" })

	// 7. Verify auto-scroll to bottom (follow) still works when appending many lines.
	var tail strings.Builder
	for i := 4; i < 80; i++ {
		fmt.Fprintf(&tail, "FOLLOW-LINE-%03d %s\n", i, strings.Repeat("x", 160))
	}
	app.Post(func() {
		session.appendOutput([]runOutput{{stream: workspace.GoStdout, text: tail.String()}})
	})
	app.WaitFor("id:run-output >> text:FOLLOW-LINE-079", uiWait)
	app.Settle()
	runList := app.Find("id:run-output.list")
	if runList.Offset.Y <= 0 {
		t.Fatal("expected auto-scroll to advance vertical list offset when appending lines")
	}
	// Verify bottom padding keeps the last line clear of the horizontal scrollbar at bottom.
	lastLine := app.Find("id:run-output.row.79").Bounds()
	listBounds := runList.Bounds()
	if gap := (listBounds.Origin.Y + listBounds.Size.Height) - (lastLine.Origin.Y + lastLine.Size.Height); gap < consoleHorizontalScrollbarHeight-2 {
		t.Fatalf("last run console line lacks horizontal scrollbar bottom clearance: gap=%v want>=%v", gap, consoleHorizontalScrollbarHeight-2)
	}
}

func TestDebugConsoleUnifiedHorizontalScroll(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.org/debugscroll\n\ngo 1.22\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Size(960, 640))
	app.WaitFor("id:folder-entries", uiWait)

	line0 := "DEBUG-0 " + strings.Repeat("payload-segment-0123456789 ", 14) + "END0"
	line1 := "DEBUG-1 " + strings.Repeat("another-segment-abcdefghij ", 14) + "END1"
	line2 := "DEBUG-2 short"

	app.Post(func() {
		tree := w.project.Get()
		ctx, cancel := context.WithCancel(tree.tools)
		debugSession := &goDebugSession{
			config:           goRunConfig{ID: "debug:hscroll", Name: "Debug HScroll", WorkingDirectory: root},
			ctx:              ctx,
			executionConsole: newExecutionConsole(w.cx),
			status:           core.NewSignal(w.cx, "Running"),
			active:           core.NewSignal(w.cx, true),
			client:           core.NewSignal(w.cx, (*godebug.Client)(nil)),
			stopped:          core.NewSignal(w.cx, (*goDebugStop)(nil)),
			verification:     core.NewSignalFunc(w.cx, godebug.BreakpointVerification{}, nil),
			lastStop:         core.NewSignal(w.cx, (*goDebugStop)(nil)),
			vars:             core.NewSignalFunc(w.cx, []dap.Variable(nil), nil),
			frame:            core.NewSignal(w.cx, 0),
			consoleTab:       core.NewSignal(w.cx, true),
			pinned:           core.NewSignal(w.cx, false),
			cancel:           cancel,
			done:             make(chan struct{}),
		}
		tree.debug.tabs.Set([]*goDebugSession{debugSession})
		tree.debug.session.Set(debugSession)
		tree.docks.show(debugPaneID)
		debugSession.appendOutput([]runOutput{
			{stream: workspace.GoStdout, text: line0 + "\n" + line1 + "\n" + line2 + "\n"},
		})
	})
	app.WaitFor("id:debug-console.hscroll", uiWait)
	app.WaitFor("id:debug-console.text.2", uiWait)
	app.Settle()

	assertSingleUnifiedHorizontalScroll(t, app.Find("id:debug-console"), "debug-console.hscroll", "debug-console.list")

	selectors := []string{"id:debug-console.text", "id:debug-console.text.1", "id:debug-console.text.2"}
	before := make([]core.Points, len(selectors))
	for i, sel := range selectors {
		before[i] = app.Find(sel).Bounds().Origin.X
	}

	const shift core.Points = 200
	app.ScrollTo("id:debug-console.hscroll", core.Point{X: shift})
	app.Settle()

	after := make([]core.Points, len(selectors))
	for i, sel := range selectors {
		after[i] = app.Find(sel).Bounds().Origin.X
	}
	assertAlignedShift(t, before, after, shift)

	unwrappedHeight := app.Find("id:debug-console.text").Bounds().Size.Height
	app.Press("id:debug.wrap")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:debug-console.text").Bounds().Size.Height > unwrappedHeight
	})
}

func TestBuildConsoleUnifiedHorizontalScroll(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.org/buildscroll\n\ngo 1.22\n")

	var w *workbench
	var buildSession *goExecution
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Size(960, 640))
	app.WaitFor("id:folder-entries", uiWait)

	line0 := "go build -v " + strings.Repeat("example.org/pkg/subpackage/component ", 10)
	line1 := "compile: " + strings.Repeat("-I /opt/sdk/include/module/path ", 12) + "main.go"
	line2 := "build ok"

	app.Post(func() {
		tree := w.project.Get()
		buildSession = &goExecution{
			executionConsole: newExecutionConsole(w.cx),
			config:           goRunConfig{ID: "build:hscroll", Name: "go build ./..."},
			active:           core.NewSignal(w.cx, false),
			build:            core.NewSignal(w.cx, (*goBuildResult)(nil)),
		}
		tree.executions.build.Set(buildSession)
		tree.docks.show(buildPaneID)
		buildSession.appendOutput([]runOutput{
			{stream: workspace.GoSystem, text: line0 + "\n"},
			{stream: workspace.GoStdout, text: line1 + "\n"},
			{stream: workspace.GoStdout, text: line2 + "\n"},
		})
	})
	app.WaitFor("id:build-output.hscroll", uiWait)
	app.WaitFor("id:build-output.text.2", uiWait)
	app.Settle()

	assertSingleUnifiedHorizontalScroll(t, app.Find("id:build-output"), "build-output.hscroll", "build-output.list")

	hscroll := app.Find("id:build-output.hscroll")
	if hscroll.Content.Width <= hscroll.Frame.Size.Width+80 {
		t.Fatalf("expected build console horizontal overflow: content=%v frame=%v", hscroll.Content.Width, hscroll.Frame.Size.Width)
	}

	selectors := []string{"id:build-output.text", "id:build-output.text.1", "id:build-output.text.2"}
	before := make([]core.Points, len(selectors))
	for i, sel := range selectors {
		before[i] = app.Find(sel).Bounds().Origin.X
	}

	const shift core.Points = 180
	app.ScrollTo("id:build-output.hscroll", core.Point{X: shift})
	app.Settle()

	after := make([]core.Points, len(selectors))
	for i, sel := range selectors {
		after[i] = app.Find(sel).Bounds().Origin.X
	}
	assertAlignedShift(t, before, after, shift)

	// Soft wrap setting on build console disables horizontal overflow, clears bottom padding, and wraps lines.
	unwrappedHeight := app.Find("id:build-output.text.1").Bounds().Size.Height
	app.Post(func() { buildSession.softWrap.Set(true) })
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:build-output.text.1").Bounds().Size.Height > unwrappedHeight
	})
	if hs := app.Find("id:build-output.hscroll"); hs.Content.Width > hs.Frame.Size.Width+1 {
		t.Fatalf("build console kept horizontal overflow under soft wrap: content=%v frame=%v", hs.Content.Width, hs.Frame.Size.Width)
	}

	// Build console reserves bottom clearance for the horizontal scrollbar and pauses auto-scroll when dragged away from bottom.
	app.Post(func() {
		buildSession.softWrap.Set(false)
		var many strings.Builder
		for i := range 120 {
			fmt.Fprintf(&many, "BUILD-STREAM-%03d %s\n", i, strings.Repeat("arg ", 40))
		}
		buildSession.appendOutput([]runOutput{{stream: workspace.GoStdout, text: many.String()}})
	})
	app.WaitFor("id:build-output >> text:BUILD-STREAM-119", uiWait)
	app.Settle()
	buildList := app.Find("id:build-output.list")
	lastBuildLine := app.Find("id:build-output >> text:BUILD-STREAM-119").Bounds()
	buildListBounds := buildList.Bounds()
	if gap := (buildListBounds.Origin.Y + buildListBounds.Size.Height) - (lastBuildLine.Origin.Y + lastBuildLine.Size.Height); gap < consoleHorizontalScrollbarHeight-2 {
		t.Fatalf("last build console line lacks horizontal scrollbar bottom clearance: gap=%v want>=%v", gap, consoleHorizontalScrollbarHeight-2)
	}
	vbar := app.Find("id:build-output.vbar")
	vbarH := vbar.Bounds().Size.Height
	f := app.Touch("id:build-output.vbar", core.Point{X: vbar.Bounds().Size.Width / 2, Y: max(core.Points(4), vbarH-8)})
	f.Move(core.Point{X: vbar.Bounds().Size.Width / 2, Y: 8})
	f.Lift()
	app.Settle()

	var followingAfterDragUp bool
	app.Post(func() { followingAfterDragUp = buildSession.follow.Get() })
	app.Settle()
	if followingAfterDragUp {
		t.Fatal("expected build console follow to pause after dragging vbar away from bottom")
	}
	offsetAway := app.Find("id:build-output.list").Offset.Y
	app.Post(func() {
		buildSession.appendOutput([]runOutput{{stream: workspace.GoStdout, text: "BUILD-STREAM-120 tail\nBUILD-STREAM-121 tail\n"}})
	})
	app.Settle()
	if got := app.Find("id:build-output.list").Offset.Y; math.Abs(float64(got-offsetAway)) > 2 {
		t.Fatalf("streaming build output yanked scroll offset while follow paused: before=%v after=%v", offsetAway, got)
	}

	// Dragging vbar back to the bottom resumes follow.
	f2 := app.Touch("id:build-output.vbar", core.Point{X: vbar.Bounds().Size.Width / 2, Y: 8})
	f2.Move(core.Point{X: vbar.Bounds().Size.Width / 2, Y: max(core.Points(12), vbarH-4)})
	f2.Lift()
	app.Settle()
	app.WaitUntil(uiWait, func() bool {
		var f bool
		app.Post(func() { f = buildSession.follow.Get() })
		app.Settle()
		return f
	})
}

func TestRunConsoleScrollbarDragPausesAndResumesFollow(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.org/dragfollow\n\ngo 1.22\n")

	var w *workbench
	var session *goExecution
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Size(960, 640))
	app.WaitFor("id:folder-entries", uiWait)

	var initial strings.Builder
	for i := range 120 {
		fmt.Fprintf(&initial, "STREAM-%03d %s\n", i, strings.Repeat("token-", 24))
	}
	app.Post(func() {
		tree := w.project.Get()
		session = &goExecution{
			executionConsole: newExecutionConsole(w.cx),
			config:           goRunConfig{ID: "run:dragfollow", Name: "Drag Follow Test", WorkingDirectory: root},
			active:           core.NewSignal(w.cx, true),
			failed:           core.NewSignal(w.cx, false),
			pinned:           core.NewSignal(w.cx, false),
			status:           core.NewSignal(w.cx, "Running"),
			change:           core.NewSignal(w.cx, uint64(0)),
			selectedTest:     core.NewSignal(w.cx, ""),
			tests:            make(map[string]*goTestResult),
			build:            core.NewSignal(w.cx, (*goBuildResult)(nil)),
		}
		tree.executions.tabs.Set([]*goExecution{session})
		tree.executions.run.Set(session)
		tree.docks.show(runPaneID)
		session.appendOutput([]runOutput{{stream: workspace.GoStdout, text: initial.String()}})
	})
	app.WaitFor("id:run-output >> text:STREAM-119", uiWait)
	app.Settle()

	vbar := app.Find("id:run-output.vbar")
	vbarW := vbar.Bounds().Size.Width
	vbarH := vbar.Bounds().Size.Height

	// Begin dragging vbar upward; streaming output arriving mid-drag must not yank back to bottom.
	finger := app.Touch("id:run-output.vbar", core.Point{X: vbarW / 2, Y: max(core.Points(4), vbarH-8)})
	finger.Move(core.Point{X: vbarW / 2, Y: 10})
	app.Post(func() {
		session.appendOutput([]runOutput{{stream: workspace.GoStdout, text: "STREAM-120 mid-drag\nSTREAM-121 mid-drag\n"}})
	})
	app.Settle()
	finger.Lift()
	app.Settle()

	var followPaused bool
	app.Post(func() { followPaused = !session.follow.Get() })
	app.Settle()
	if !followPaused {
		t.Fatal("expected run console follow to be paused after dragging vbar away from bottom")
	}
	pausedY := app.Find("id:run-output.list").Offset.Y
	if pausedY > 300 {
		t.Fatalf("expected vbar drag to scroll near top, got Offset.Y=%v", pausedY)
	}
	app.Post(func() {
		session.appendOutput([]runOutput{{stream: workspace.GoStdout, text: "STREAM-122 after-drag\nSTREAM-123 after-drag\n"}})
	})
	app.Settle()
	if got := app.Find("id:run-output.list").Offset.Y; math.Abs(float64(got-pausedY)) > 2 {
		t.Fatalf("appended output yanked viewport while follow paused: before=%v after=%v", pausedY, got)
	}

	// Drag vbar back to the bottom and verify follow resumes for subsequent streaming lines.
	finger2 := app.Touch("id:run-output.vbar", core.Point{X: vbarW / 2, Y: 10})
	finger2.Move(core.Point{X: vbarW / 2, Y: max(core.Points(12), vbarH-4)})
	finger2.Lift()
	app.Settle()
	app.WaitUntil(uiWait, func() bool {
		var resumed bool
		app.Post(func() { resumed = session.follow.Get() })
		app.Settle()
		return resumed
	})
	app.Post(func() {
		session.appendOutput([]runOutput{{stream: workspace.GoStdout, text: "STREAM-124 resumed-tail\n"}})
	})
	app.WaitFor("id:run-output >> text:STREAM-124 resumed-tail", uiWait)
}

func TestRunConsoleTestOutputFilterAndClearResetsHorizontalScroll(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.org/testfilterscroll\n\ngo 1.22\n")

	var w *workbench
	var session *goExecution
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Size(960, 640))
	app.WaitFor("id:folder-entries", uiWait)

	wideA := "TEST-A-LINE " + strings.Repeat("alpha-wide-output-0123456789 ", 14) + "END-A\n"
	wideB := "TEST-B-LINE " + strings.Repeat("beta-wide-output-9876543210 ", 12) + "END-B\n"
	allOut := "ALL-HEADER\nINTERNAL " + strings.Repeat("very-wide-folded-frame-1234567890 ", 16) + "END-FOLD\n"

	app.Post(func() {
		tree := w.project.Get()
		console := newExecutionConsole(w.cx)
		console.applyPreferences(consolePreferences{FoldPatterns: []string{"INTERNAL"}})
		session = &goExecution{
			executionConsole: console,
			config: goRunConfig{
				ID:               "test:filter-hscroll",
				Name:             "Go Test Filter HScroll",
				WorkingDirectory: root,
				Task:             workspace.GoTask{Kind: workspace.GoTest},
			},
			active:       core.NewSignal(w.cx, false),
			failed:       core.NewSignal(w.cx, false),
			pinned:       core.NewSignal(w.cx, false),
			status:       core.NewSignal(w.cx, "Finished"),
			change:       core.NewSignal(w.cx, uint64(1)),
			selectedTest: core.NewSignal(w.cx, "pkg::TestAlpha"),
			tests: map[string]*goTestResult{
				"pkg::TestAlpha": {
					pkg:    "pkg",
					name:   "TestAlpha",
					action: "pass",
					output: []runOutput{{stream: workspace.GoStdout, text: wideA}},
				},
				"pkg::TestBeta": {
					pkg:    "pkg",
					name:   "TestBeta",
					action: "pass",
					output: []runOutput{{stream: workspace.GoStdout, text: wideB}},
				},
			},
			order: []string{"pkg::TestAlpha", "pkg::TestBeta"},
			build: core.NewSignal(w.cx, (*goBuildResult)(nil)),
		}
		tree.executions.tabs.Set([]*goExecution{session})
		tree.executions.run.Set(session)
		tree.docks.show(runPaneID)
		session.appendOutput([]runOutput{{stream: workspace.GoStdout, text: allOut}})
	})
	app.WaitFor("id:run-output >> text:TEST-A-LINE", uiWait)
	app.Settle()

	// Scroll TestAlpha horizontally to X = 240.
	app.ScrollTo("id:run-output.hscroll", core.Point{X: 240})
	app.Settle()
	if got := app.Find("id:run-output.hscroll").Offset.X; math.Abs(float64(got-240)) > 1.5 {
		t.Fatalf("TestAlpha hscroll Offset.X = %v, want 240", got)
	}

	// Switch outputFilter to non-empty wide TestBeta: horizontal offset MUST reset to 0.
	app.Post(func() { session.selectedTest.Set("pkg::TestBeta") })
	app.WaitFor("id:run-output >> text:TEST-B-LINE", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:run-output.hscroll").Offset.X <= 1
	})

	// Scroll TestBeta right, then switch to all output ("") -> horizontal offset resets to 0.
	app.ScrollTo("id:run-output.hscroll", core.Point{X: 180})
	app.Settle()
	if got := app.Find("id:run-output.hscroll").Offset.X; math.Abs(float64(got-180)) > 1.5 {
		t.Fatalf("TestBeta hscroll Offset.X = %v, want 180", got)
	}
	app.Post(func() { session.selectedTest.Set("") })
	app.WaitFor("id:run-output >> text:ALL-HEADER", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:run-output.hscroll").Offset.X <= 1
	})

	// Expand the wide folded line, scroll far right, then collapse it: narrowing output resets hscroll to 0.
	app.Press("id:run-output >> text:<1 internal line>")
	app.WaitFor("id:run-output >> text:END-FOLD", uiWait)
	app.Settle()
	app.ScrollTo("id:run-output.hscroll", core.Point{X: 220})
	app.Settle()
	if got := app.Find("id:run-output.hscroll").Offset.X; math.Abs(float64(got-220)) > 1.5 {
		t.Fatalf("expanded fold hscroll Offset.X = %v, want 220", got)
	}
	app.Press("id:run-output >> label:Collapse folded lines")
	app.WaitFor("id:run-output >> text:<1 internal line>", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:run-output.hscroll").Offset.X <= 1
	})

	// Expand again, scroll right, then Clear All -> horizontal offset resets to 0.
	app.Press("id:run-output >> text:<1 internal line>")
	app.WaitFor("id:run-output >> text:END-FOLD", uiWait)
	app.ScrollTo("id:run-output.hscroll", core.Point{X: 180})
	app.Settle()
	app.Press("id:run.clear")
	app.WaitForGone("id:run-output >> text:ALL-HEADER", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:run-output.hscroll").Offset.X <= 1
	})
}

func TestConsoleLargeLogVirtualizationAndUnifiedHorizontalScroll(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.org/largelog\n\ngo 1.22\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Size(960, 640))
	app.WaitFor("id:folder-entries", uiWait)

	const totalLines = 20_000
	widePayload := strings.Repeat("0123456789abcdef", 20)
	var sb strings.Builder
	sb.Grow(totalLines * 48)
	for i := range totalLines {
		if i == 0 || i == 1 || i == totalLines-2 || i == totalLines-1 {
			fmt.Fprintf(&sb, "WIDE-%05d %s END\n", i, widePayload)
		} else {
			fmt.Fprintf(&sb, "LOG-%05d normal event payload\n", i)
		}
	}

	start := time.Now()
	app.Post(func() {
		tree := w.project.Get()
		session := &goExecution{
			executionConsole: newExecutionConsole(w.cx),
			config:           goRunConfig{ID: "run:large", Name: "Large Log Test"},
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
	app.WaitFor("id:run-output.hscroll", 5*time.Second)
	app.WaitFor("id:run-output >> text:WIDE-19999", 5*time.Second)
	app.Settle()

	elapsed := time.Since(start)
	mounted := countMountedNodes(app)
	t.Logf("large console (%d lines): elapsed=%v mounted=%d", totalLines, elapsed, mounted)
	if mounted > 800 {
		t.Fatalf("20,000-line console broke vertical virtualization: mounted=%d > 800", mounted)
	}
	assertSingleUnifiedHorizontalScroll(t, app.Find("id:run-output"), "run-output.hscroll", "run-output.list")

	// Scroll horizontally at the bottom of the 20,000-line log and verify visible tail lines move together.
	selectors := []string{
		fmt.Sprintf("id:run-output.text.%d", totalLines-2),
		fmt.Sprintf("id:run-output.text.%d", totalLines-1),
	}
	before := make([]core.Points, len(selectors))
	for i, sel := range selectors {
		before[i] = app.Find(sel).Bounds().Origin.X
	}
	const shift core.Points = 260
	app.ScrollTo("id:run-output.hscroll", core.Point{X: shift})
	app.Settle()
	after := make([]core.Points, len(selectors))
	for i, sel := range selectors {
		after[i] = app.Find(sel).Bounds().Origin.X
	}
	assertAlignedShift(t, before, after, shift)

	// Vertical scrolling to top still works while preserving unified horizontal alignment.
	app.ScrollTo("id:run-output.list", core.Point{Y: 0})
	app.WaitFor("id:run-output.text", uiWait)
	app.WaitFor("id:run-output.text.1", uiWait)
	top0 := app.Find("id:run-output.text").Bounds().Origin.X
	top1 := app.Find("id:run-output.text.1").Bounds().Origin.X
	if math.Abs(float64(top0-top1)) > 0.5 || math.Abs(float64(top0-after[0])) > 1.5 {
		t.Fatalf("top lines misaligned with horizontal scroll offset: top0=%v top1=%v tail=%v", top0, top1, after[0])
	}
}

func TestConsoleMaxContentWidthUnit(t *testing.T) {
	if got := consoleEstimatedVisualCols("abc"); got != 3 {
		t.Fatalf("ASCII cols = %d, want 3", got)
	}
	if got := consoleEstimatedVisualCols("\ta"); got != 9 {
		t.Fatalf("leading tab cols = %d, want 9", got)
	}
	if got := consoleEstimatedVisualCols("a\tb"); got != 9 {
		t.Fatalf("aligned tab cols = %d, want 9", got)
	}
	if got := consoleEstimatedVisualCols("12345678\ta"); got != 17 {
		t.Fatalf("tab at boundary cols = %d, want 17", got)
	}
	if got := consoleEstimatedVisualCols("──══"); got != 4 {
		t.Fatalf("box-drawing cols = %d, want 4", got)
	}
	if got := consoleEstimatedVisualCols("e\u0301\u200d\ufe0f"); got != 1 {
		t.Fatalf("combining/ZWJ/VS cols = %d, want 1", got)
	}
	if got := consoleEstimatedVisualCols("中文🚀a"); got != 7 {
		t.Fatalf("CJK+Emoji+ASCII cols = %d, want 7", got)
	}

	var emptyWidth, shortWidth, longWidth, foldedWidth, expandedWidth core.Points
	var boxPlusASCIIWidth, pureASCII140Width core.Points
	var cjkPlusASCIIWidth, pureASCII180Width core.Points
	var largeFontWidth core.Points
	defaultFont := resolveConsoleFont(defaultTerminalPreferences, defaultEditorFontPreferences)
	largeFont := resolveConsoleFont(terminalPreferences{UseEditorFont: false, FontFamily: codeFont, FontSize: 24}, defaultEditorFontPreferences)
	nsgotest.Start(t, func(cx *core.Scope) core.Node {
		tr := locales.In("en")
		emptyWidth = consoleMaxContentWidth(cx, nil, nil, tr, defaultFont)

		shortLines := consoleOutputLines([]runOutput{{text: "short line\n"}})
		shortRows := consoleDisplayRows(shortLines, nil, nil)
		shortWidth = consoleMaxContentWidth(cx, shortLines, shortRows, tr, defaultFont)

		longLines := consoleOutputLines([]runOutput{{
			text: "short\n" + strings.Repeat("long-entry-", 40) + "\n",
		}})
		longRows := consoleDisplayRows(longLines, nil, nil)
		longWidth = consoleMaxContentWidth(cx, longLines, longRows, tr, defaultFont)
		largeFontWidth = consoleMaxContentWidth(cx, longLines, longRows, tr, largeFont)

		foldLines := consoleOutputLines([]runOutput{{
			text: "header\nINTERNAL " + strings.Repeat("hidden-wide-frame-", 30) + "\n",
		}})
		collapsedRows := consoleDisplayRows(foldLines, []string{"INTERNAL"}, nil)
		expandedRows := consoleDisplayRows(foldLines, []string{"INTERNAL"}, map[int]bool{1: true})
		foldedWidth = consoleMaxContentWidth(cx, foldLines, collapsedRows, tr, defaultFont)
		expandedWidth = consoleMaxContentWidth(cx, foldLines, expandedRows, tr, defaultFont)

		// 4 repeated 80-char box-drawing separator lines + 140-char ASCII line must never truncate the 140-char line.
		sep1 := strings.Repeat("─", 80)
		sep2 := strings.Repeat("═", 80)
		ascii140 := strings.Repeat("A", 140)
		boxLines := consoleOutputLines([]runOutput{{
			text: sep1 + "\n" + sep1 + "\n" + sep2 + "\n" + sep2 + "\n" + ascii140 + "\n",
		}})
		boxPlusASCIIWidth = consoleMaxContentWidth(cx, boxLines, consoleDisplayRows(boxLines, nil, nil), tr, defaultFont)
		ascii140Lines := consoleOutputLines([]runOutput{{text: ascii140 + "\n"}})
		pureASCII140Width = consoleMaxContentWidth(cx, ascii140Lines, consoleDisplayRows(ascii140Lines, nil, nil), tr, defaultFont)

		// 4 distinct wide CJK/Emoji lines + 180-char ASCII line: fallback candidate guarantees the 180-char line is measured.
		ascii180 := strings.Repeat("W", 180)
		mixedLines := consoleOutputLines([]runOutput{{
			text: strings.Repeat("中", 92) + "1\n" +
				strings.Repeat("文", 92) + "2\n" +
				strings.Repeat("测", 92) + "3\n" +
				strings.Repeat("🚀", 92) + "4\n" +
				ascii180 + "\n",
		}})
		cjkPlusASCIIWidth = consoleMaxContentWidth(cx, mixedLines, consoleDisplayRows(mixedLines, nil, nil), tr, defaultFont)
		ascii180Lines := consoleOutputLines([]runOutput{{text: ascii180 + "\n"}})
		pureASCII180Width = consoleMaxContentWidth(cx, ascii180Lines, consoleDisplayRows(ascii180Lines, nil, nil), tr, defaultFont)

		// Verify consoleListLayoutStyle reserves bottom padding only when horizontal overflow is active.
		vw := core.NewSignal(cx, core.Points(400))
		cw := core.NewMemo(cx, func() core.Points { return 900 })
		overflowStyle := consoleListLayoutStyle(vw, cw, func() bool { return false })
		if overflowStyle.Padding.Bottom != consoleHorizontalScrollbarHeight {
			t.Errorf("overflow list style Padding.Bottom = %v, want %v", overflowStyle.Padding.Bottom, consoleHorizontalScrollbarHeight)
		}
		wrappedStyle := consoleListLayoutStyle(vw, cw, func() bool { return true })
		if wrappedStyle.Padding.Bottom != 0 {
			t.Errorf("soft-wrapped list style Padding.Bottom = %v, want 0", wrappedStyle.Padding.Bottom)
		}
		narrowCW := core.NewMemo(cx, func() core.Points { return 250 })
		narrowStyle := consoleListLayoutStyle(vw, narrowCW, func() bool { return false })
		if narrowStyle.Padding.Bottom != 0 {
			t.Errorf("non-overflow list style Padding.Bottom = %v, want 0", narrowStyle.Padding.Bottom)
		}
		return core.View{}
	}, nsgotest.Size(400, 200))

	if emptyWidth != 0 {
		t.Fatalf("empty console width = %v, want 0", emptyWidth)
	}
	if shortWidth <= 0 || longWidth <= shortWidth {
		t.Fatalf("expected longWidth (%v) > shortWidth (%v) > 0", longWidth, shortWidth)
	}
	if largeFontWidth <= longWidth {
		t.Fatalf("expected largeFontWidth (%v) > longWidth (%v)", largeFontWidth, longWidth)
	}
	if expandedWidth <= foldedWidth {
		t.Fatalf("expected expanding a wide folded line to increase content width: folded=%v expanded=%v", foldedWidth, expandedWidth)
	}
	if boxPlusASCIIWidth < pureASCII140Width {
		t.Fatalf("box-drawing separators truncated 140-char ASCII line: got=%v want>=%v", boxPlusASCIIWidth, pureASCII140Width)
	}
	if cjkPlusASCIIWidth < pureASCII180Width {
		t.Fatalf("CJK/Emoji lines crowded out 180-char ASCII fallback candidate: got=%v want>=%v", cjkPlusASCIIWidth, pureASCII180Width)
	}
}
