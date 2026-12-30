package workbench

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-dap"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/godebug"
	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func hoverPointForRange(t *testing.T, app *nsgotest.App, w *workbench, rng editor.Range) (local core.Point, linePage core.Bounds) {
	t.Helper()
	type rangeBox struct {
		bounds core.Bounds
		ok     bool
	}
	app.WaitUntil(uiWait, func() bool {
		res := readOnUI(app, func() rangeBox {
			tab := w.active.Get()
			if tab == nil {
				return rangeBox{}
			}
			boxes := tab.ref.RangeBounds(rng)
			if len(boxes) == 0 || boxes[0].Page.Size.Width <= 0 || boxes[0].Page.Size.Height <= 0 {
				return rangeBox{}
			}
			return rangeBox{bounds: boxes[0].Page, ok: true}
		})
		if !res.ok {
			return false
		}
		edBounds := app.Find("id:editor-text").Bounds()
		linePage = res.bounds
		local = core.Point{
			X: res.bounds.Origin.X - edBounds.Origin.X + res.bounds.Size.Width/2,
			Y: res.bounds.Origin.Y - edBounds.Origin.Y + res.bounds.Size.Height/2,
		}
		return true
	})
	return local, linePage
}

func assertBoundsDoNotOverlapY(t *testing.T, popup, line core.Bounds, minGap core.Points, wantAbove bool) {
	t.Helper()
	popupTop := popup.Origin.Y
	popupBottom := popup.Origin.Y + popup.Size.Height
	lineTop := line.Origin.Y
	lineBottom := line.Origin.Y + line.Size.Height
	if wantAbove {
		if popupBottom > lineTop-minGap {
			t.Fatalf("expected hover popup strictly above hovered line with >=%.1fpt gap: popup=[%.1f..%.1f] line=[%.1f..%.1f]",
				float64(minGap), float64(popupTop), float64(popupBottom), float64(lineTop), float64(lineBottom))
		}
		if popupTop < 0 {
			t.Fatalf("hover popup clipped past top of viewport: popup=[%.1f..%.1f]", float64(popupTop), float64(popupBottom))
		}
		return
	}
	if popupTop < lineBottom+minGap {
		t.Fatalf("expected hover popup strictly below hovered line with >=%.1fpt gap: popup=[%.1f..%.1f] line=[%.1f..%.1f]",
			float64(minGap), float64(popupTop), float64(popupBottom), float64(lineTop), float64(lineBottom))
	}
}

func buildHoverRegressionFixture() string {
	var sb strings.Builder
	sb.WriteString("package com.example.orders;\n\n")
	sb.WriteString("import java.util.List;\n\n")
	sb.WriteString("public interface OrderRepository {\n")
	sb.WriteString("    List<String> findTopOrders(String accountId);\n")
	for i := 1; i <= 12; i++ {
		fmt.Fprintf(&sb, "    int countBatch%02d(String region);\n", i)
	}
	sb.WriteString("    List<String> findBottomOrders(String customerKey);\n")
	sb.WriteString("    void archiveCompletedOrders();\n")
	sb.WriteString("}\n")
	return sb.String()
}

func TestEditorHoverPopupBottomEdgeFlipsAboveWithoutOverlapAndNoOscillation(t *testing.T) {
	root := t.TempDir()
	const fileRel = "src/com/example/orders/OrderRepository.java"
	source := buildHoverRegressionFixture()
	writeSearchFixture(t, root, fileRel, source)

	lines := strings.Split(source, "\n")
	topLine := -1
	bottomLine := -1
	for i, l := range lines {
		if strings.Contains(l, "findTopOrders") {
			topLine = i
		}
		if strings.Contains(l, "findBottomOrders") {
			bottomLine = i
		}
	}
	if topLine < 0 || bottomLine < 0 {
		t.Fatalf("failed to locate fixture lines: top=%d bottom=%d", topLine, bottomLine)
	}
	topCol := strings.Index(lines[topLine], "findTopOrders")
	bottomCol := strings.Index(lines[bottomLine], "findBottomOrders")

	var docCalls atomic.Int32
	tallDoc := "com.example.orders.OrderRepository\n\n" +
		"```java\nList<String> findBottomOrders(String customerKey)\n```\n\n" +
		strings.Repeat("Returns active order identifiers matching the requested customer key with full audit metadata.\n\n", 14)

	var w *workbench
	// Use a compact 460pt-tall viewport and scroll the bottom method into view
	// right near the bottom edge of the editor viewport so a tall hover card
	// (MaxHeight 380pt) MUST shrink via HoldToRoom rather than clamping onto
	// the hovered line.
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		w.hoverDocProvider = func(path, lang string, pos editor.Position) (documentationEntry, bool) {
			docCalls.Add(1)
			if pos.Line == bottomLine || pos.Line == topLine {
				return documentationEntry{
					path:     path,
					language: "java",
					content:  tallDoc,
					source: workspace.SourceLocation{
						Path:  path,
						Start: workspace.Position{Line: pos.Line, Column: pos.Column},
						End:   workspace.Position{Line: pos.Line, Column: pos.Column + 8},
					},
				}, true
			}
			return documentationEntry{}, false
		}
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSWindows, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1100, 460))
	waitProjectOpen(t, app, w)

	app.Post(func() {
		tree := w.project.Get()
		w.openFile(tree.root, fileRel, false)
	})
	app.WaitFor(`role:tab "OrderRepository.java"`, uiWait)

	// Add a warning diagnostic on the bottom-edge method so both diagnostics
	// and tall documentation render together.
	app.Post(func() {
		tree := w.project.Get()
		raw := lsp.Diagnostic{
			Range: lsp.Range{
				Start: lsp.Position{Line: bottomLine, Character: bottomCol},
				End:   lsp.Position{Line: bottomLine, Character: bottomCol + len("findBottomOrders")},
			},
			Severity: 2,
			Source:   "Java",
			Code:     json.RawMessage(`"UnusedDeclaration"`),
			Message:  "Method 'findBottomOrders' is never used",
			ServerID: "jdtls",
		}
		edDiag := editor.Diagnostic{
			Range: editor.Range{
				Start: editor.Position{Line: bottomLine, Column: bottomCol},
				End:   editor.Position{Line: bottomLine, Column: bottomCol + len("findBottomOrders")},
			},
			Severity: editor.SeverityWarning,
			Source:   "Java",
			Code:     "UnusedDeclaration",
			Message:  "Method 'findBottomOrders' is never used",
		}
		tree.lsp.diagnostics.Set(map[string][]lspDiagnosticItem{
			fileRel: {{serverID: "jdtls", raw: raw, diag: edDiag}},
		})
	})
	app.Settle()

	bottomRange := editor.Range{
		Start: editor.Position{Line: bottomLine, Column: bottomCol},
		End:   editor.Position{Line: bottomLine, Column: bottomCol + len("findBottomOrders")},
	}
	// Scroll the bottom symbol into view near the bottom edge of the editor viewport.
	app.Post(func() {
		if tab := w.active.Get(); tab != nil {
			tab.ref.RevealPosition(bottomRange.Start, false)
		}
	})
	app.Settle()

	bottomHoverPt, bottomLineBox := hoverPointForRange(t, app, w, bottomRange)
	scrollBounds := app.Find("id:editor-scroll").Bounds()
	if bottomLineBox.Origin.Y < scrollBounds.Origin.Y ||
		bottomLineBox.Origin.Y+bottomLineBox.Size.Height > scrollBounds.Origin.Y+scrollBounds.Size.Height {
		t.Fatalf("bottom symbol box %v is outside editor-scroll %v", bottomLineBox, scrollBounds)
	}
	if distFromBottom := (scrollBounds.Origin.Y + scrollBounds.Size.Height) - (bottomLineBox.Origin.Y + bottomLineBox.Size.Height); distFromBottom > 60 {
		t.Fatalf("expected bottom symbol within 60pt of viewport bottom, got %.1fpt (line=%v scroll=%v)",
			float64(distFromBottom), bottomLineBox, scrollBounds)
	}

	// Hover the symbol near the bottom of the viewport.
	app.HoverAt("id:editor-text", bottomHoverPt)
	app.Advance(700 * time.Millisecond)

	const hoverOverlay = "id:editor.quickDocumentation"
	app.WaitFor(hoverOverlay, uiWait)
	app.WaitFor(hoverOverlay+" >> id:editor.hover.diagnostics", uiWait)
	app.WaitFor(hoverOverlay+" >> id:documentation.content", uiWait)

	popupBounds := app.Find(hoverOverlay).Bounds()
	assertBoundsDoNotOverlapY(t, popupBounds, bottomLineBox, 4, true)

	// Simulate repeated synthetic WM_MOUSEMOVE and micro-jitter on the same
	// symbol (each advancing past NSGo's 150ms editor hover timer).
	// Before the fix, every single re-hover called clear() and destroyed/reopened
	// the popup in an infinite flicker loop.
	jitterOffsets := []core.Point{
		{X: 0, Y: 0},
		{X: 2, Y: 0},
		{X: -2, Y: 1},
		{X: 1, Y: -1},
		{X: 0, Y: 0},
		{X: 3, Y: 0},
	}
	for i, d := range jitterOffsets {
		pt := core.Point{X: bottomHoverPt.X + d.X, Y: bottomHoverPt.Y + d.Y}
		app.HoverAt("id:editor-text", pt)
		app.Advance(200 * time.Millisecond)
		if !app.Exists(hoverOverlay) {
			t.Fatalf("step %d: hover popup flickered closed during same-symbol pointer move/jitter", i)
		}
		curBounds := app.Find(hoverOverlay).Bounds()
		assertBoundsDoNotOverlapY(t, curBounds, bottomLineBox, 4, true)
	}
	if got := docCalls.Load(); got != 1 {
		t.Fatalf("hoverDocProvider called %d times across same-symbol jitter, want 1", got)
	}

	// Scroll back to the top and verify hovering a symbol near the top edge
	// flips cleanly BELOW the line with zero overlap against the hovered line.
	topRange := editor.Range{
		Start: editor.Position{Line: topLine, Column: topCol},
		End:   editor.Position{Line: topLine, Column: topCol + len("findTopOrders")},
	}
	app.Post(func() {
		if tab := w.active.Get(); tab != nil {
			tab.ref.SetScrollOffset(core.Point{})
			tab.viewChanged.Update(func(n uint64) uint64 { return n + 1 })
		}
	})
	app.Settle()
	// Scrolling away must also cleanly dismiss the old bottom-edge hover popup.
	app.WaitForGone(hoverOverlay, uiWait)

	topHoverPt, topLineBox := hoverPointForRange(t, app, w, topRange)
	app.HoverAt("id:editor-text", topHoverPt)
	app.Advance(700 * time.Millisecond)
	app.WaitFor(hoverOverlay+" >> id:documentation.content", uiWait)

	topPopupBounds := app.Find(hoverOverlay).Bounds()
	assertBoundsDoNotOverlapY(t, topPopupBounds, topLineBox, 4, false)
	if got := docCalls.Load(); got != 2 {
		t.Fatalf("hoverDocProvider called %d times after switching to second symbol, want 2", got)
	}
}

func TestEditorHoverPopupPointerTransitionsAndGraceDismissal(t *testing.T) {
	root := t.TempDir()
	const fileRel = "src/com/example/orders/OrderRepository.java"
	source := buildHoverRegressionFixture()
	writeSearchFixture(t, root, fileRel, source)

	lines := strings.Split(source, "\n")
	targetLine := -1
	for i, l := range lines {
		if strings.Contains(l, "findBottomOrders") {
			targetLine = i
			break
		}
	}
	targetCol := strings.Index(lines[targetLine], "findBottomOrders")

	var docCalls atomic.Int32
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		w.hoverDocProvider = func(path, lang string, pos editor.Position) (documentationEntry, bool) {
			docCalls.Add(1)
			if pos.Line == targetLine {
				return documentationEntry{
					path:     path,
					language: "java",
					content:  "```java\nList<String> findBottomOrders(String customerKey)\n```\n\nFetches bottom-edge orders.",
				}, true
			}
			return documentationEntry{}, false
		}
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1100, 620))
	waitProjectOpen(t, app, w)

	app.Post(func() {
		tree := w.project.Get()
		w.openFile(tree.root, fileRel, false)
	})
	app.WaitFor(`role:tab "OrderRepository.java"`, uiWait)

	targetRange := editor.Range{
		Start: editor.Position{Line: targetLine, Column: targetCol},
		End:   editor.Position{Line: targetLine, Column: targetCol + len("findBottomOrders")},
	}
	hoverPt, _ := hoverPointForRange(t, app, w, targetRange)

	const hoverOverlay = "id:editor.quickDocumentation"
	app.HoverAt("id:editor-text", hoverPt)
	app.Advance(700 * time.Millisecond)
	app.WaitFor(hoverOverlay+" >> id:documentation.content", uiWait)
	if got := docCalls.Load(); got != 1 {
		t.Fatalf("initial hoverDocProvider calls = %d, want 1", got)
	}

	// Moving pointer into the hover card keeps it open indefinitely without flicker.
	app.Hover(hoverOverlay)
	app.Advance(400 * time.Millisecond)
	if !app.Exists(hoverOverlay) {
		t.Fatal("hover popup closed while pointer hovered inside the popup card")
	}

	// Moving pointer from the hover card back onto the hovered token keeps the
	// popup open with zero dismiss/reopen and zero duplicate provider calls.
	app.HoverAt("id:editor-text", hoverPt)
	app.Advance(250 * time.Millisecond)
	if !app.Exists(hoverOverlay) {
		t.Fatal("hover popup flickered closed when returning pointer from popup card to hovered token")
	}
	if got := docCalls.Load(); got != 1 {
		t.Fatalf("hoverDocProvider calls after popup->token roundtrip = %d, want 1", got)
	}

	// Moving pointer away from both editor and popup dismisses cleanly after grace period.
	app.HoverOut()
	app.Advance(220 * time.Millisecond)
	app.WaitForGone(hoverOverlay, uiWait)

	// Re-hovering after clean dismissal opens cleanly again.
	app.HoverAt("id:editor-text", hoverPt)
	app.Advance(700 * time.Millisecond)
	app.WaitFor(hoverOverlay+" >> id:documentation.content", uiWait)
	if got := docCalls.Load(); got != 2 {
		t.Fatalf("hoverDocProvider calls after re-hover = %d, want 2", got)
	}

	// Non-scroll viewChanged (e.g. inlay hints arriving) must NOT dismiss the hover popup.
	app.Post(func() {
		if tab := w.active.Get(); tab != nil {
			tab.viewChanged.Update(func(n uint64) uint64 { return n + 1 })
		}
	})
	app.Settle()
	if !app.Exists(hoverOverlay) {
		t.Fatal("non-scroll viewChanged unexpectedly dismissed open hover popup")
	}

	// Pressing inside editor text cleanly dismisses the open hover popup.
	app.PressAt("id:editor-text", hoverPt)
	app.WaitForGone(hoverOverlay, uiWait)
}

func TestEditorHoverJitterWhilePendingAndConcurrentDiagnosticUpdates(t *testing.T) {
	root := t.TempDir()
	const fileRel = "src/com/example/orders/OrderRepository.java"
	source := buildHoverRegressionFixture()
	writeSearchFixture(t, root, fileRel, source)

	lines := strings.Split(source, "\n")
	targetLine := -1
	for i, l := range lines {
		if strings.Contains(l, "findBottomOrders") {
			targetLine = i
			break
		}
	}
	targetCol := strings.Index(lines[targetLine], "findBottomOrders")
	diagRange := editor.Range{
		Start: editor.Position{Line: targetLine, Column: targetCol},
		End:   editor.Position{Line: targetLine, Column: targetCol + len("findBottomOrders")},
	}

	var docCalls atomic.Int32
	var fixCalls atomic.Int32
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		w.hoverDocProvider = func(path, lang string, pos editor.Position) (documentationEntry, bool) {
			docCalls.Add(1)
			if pos.Line == targetLine {
				return documentationEntry{
					path:     path,
					language: "java",
					content:  "```java\nList<String> findBottomOrders(String customerKey)\n```\n\nCombined doc + diagnostic hover.",
				}, true
			}
			return documentationEntry{}, false
		}
		w.hoverQuickFixProvider = func(path, lang string, d editor.Diagnostic) (*hoverQuickFix, bool) {
			fixCalls.Add(1)
			if strings.Contains(d.Message, "Updated") {
				return &hoverQuickFix{title: "Fix type mismatch", apply: func() {}}, true
			}
			return &hoverQuickFix{title: "Suppress unused warning", apply: func() {}}, true
		}
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1100, 620))
	waitProjectOpen(t, app, w)

	// Configure a 900ms hover delay (750ms after base/editor's 150ms timer) so we
	// can deterministically exercise diagnostic updates while pendingHover is active.
	app.Post(func() {
		p := w.codeEditingPreferences.Get()
		p.HoverDelay = 900
		_ = w.codeEditingPreferences.Set(p)
	})
	app.Settle()

	app.Post(func() {
		tree := w.project.Get()
		w.openFile(tree.root, fileRel, false)
	})
	app.WaitFor(`role:tab "OrderRepository.java"`, uiWait)

	setDiag := func(sev int, edSev editor.Severity, code, msg string) {
		app.Post(func() {
			tree := w.project.Get()
			raw := lsp.Diagnostic{
				Range: lsp.Range{
					Start: lsp.Position{Line: targetLine, Character: targetCol},
					End:   lsp.Position{Line: targetLine, Character: targetCol + len("findBottomOrders")},
				},
				Severity: sev,
				Source:   "Java",
				Code:     json.RawMessage(`"` + code + `"`),
				Message:  msg,
				ServerID: "jdtls",
			}
			edDiag := editor.Diagnostic{
				Range:    diagRange,
				Severity: edSev,
				Source:   "Java",
				Code:     code,
				Message:  msg,
			}
			tree.lsp.diagnostics.Set(map[string][]lspDiagnosticItem{
				fileRel: {{serverID: "jdtls", raw: raw, diag: edDiag}},
			})
		})
		app.Settle()
	}

	// Publish initial diagnostic on target symbol.
	setDiag(2, editor.SeverityWarning, "UnusedDeclaration", "Initial diagnostic warning")

	hoverPt, lineBox := hoverPointForRange(t, app, w, diagRange)

	const hoverOverlay = "id:editor.quickDocumentation"

	// Hover, let base/editor's 150ms timer fire so editorInsight enters its
	// 750ms pending delay, then mutate diagnostics AND jitter inside the same
	// token while pendingHover is still waiting.
	app.HoverAt("id:editor-text", hoverPt)
	app.Advance(200 * time.Millisecond)

	// Diagnostic updates while pendingHover is waiting: must NOT open early
	// before the hover delay finishes (nor mount at 0,0)!
	setDiag(2, editor.SeverityWarning, "UnusedDeclaration", "Pending updated warning")
	app.HoverAt("id:editor-text", core.Point{X: hoverPt.X + 4, Y: hoverPt.Y})
	app.Advance(200 * time.Millisecond)
	if app.Exists(hoverOverlay) {
		t.Fatal("hover popup opened prematurely during pendingHover diagnostic update")
	}

	// Additional jitter while still pending, then let the original delay finish.
	app.HoverAt("id:editor-text", core.Point{X: hoverPt.X - 3, Y: hoverPt.Y})
	app.Advance(700 * time.Millisecond)

	app.WaitFor(hoverOverlay+" >> id:editor.hover.diagnostics", uiWait)
	app.WaitFor(hoverOverlay+" >> text:Pending updated warning", uiWait)
	app.WaitFor(hoverOverlay+" >> id:editor.hover.diagnostic.quickfix", uiWait)
	app.WaitFor(hoverOverlay+" >> text:Suppress unused warning", uiWait)
	app.WaitFor(hoverOverlay+" >> id:documentation.content", uiWait)

	if got := docCalls.Load(); got != 1 {
		t.Fatalf("hoverDocProvider calls during pending jitter = %d, want 1", got)
	}
	if got := fixCalls.Load(); got != 1 {
		t.Fatalf("hoverQuickFixProvider calls during pending jitter = %d, want 1", got)
	}
	assertBoundsDoNotOverlapY(t, app.Find(hoverOverlay).Bounds(), lineBox, 4, true)

	// Concurrent diagnostic update on the same hovered symbol updates diagnostics
	// in place, re-queries quickFix so Quick Fix link stays available, and does
	// NOT clear documentation or re-query hover docs.
	setDiag(1, editor.SeverityError, "TypeMismatch", "Updated diagnostic error")

	// Next same-symbol hover move refreshes the diagnostic in place without
	// closing the overlay or re-invoking hoverDocProvider.
	app.HoverAt("id:editor-text", core.Point{X: hoverPt.X + 1, Y: hoverPt.Y})
	app.Advance(200 * time.Millisecond)
	app.WaitFor(hoverOverlay+" >> text:Updated diagnostic error", uiWait)
	app.WaitFor(hoverOverlay+" >> text:Fix type mismatch", uiWait)
	app.WaitFor(hoverOverlay+" >> id:documentation.content", uiWait)
	if got := docCalls.Load(); got != 1 {
		t.Fatalf("hoverDocProvider re-invoked on in-place diagnostic update: got %d, want 1", got)
	}
	assertBoundsDoNotOverlapY(t, app.Find(hoverOverlay).Bounds(), lineBox, 4, true)
}

func TestEditorHoverSameSymbolMultiTokenPluginRange(t *testing.T) {
	multiToken := editor.Range{
		Start: editor.Position{Line: 5, Column: 4},
		End:   editor.Position{Line: 5, Column: 30},
	}
	tokA := editorHoverTarget{
		valid:       true,
		version:     1,
		rng:         editor.Range{Start: editor.Position{Line: 5, Column: 4}, End: editor.Position{Line: 5, Column: 12}},
		pluginRange: &multiToken,
		position:    editor.Position{Line: 5, Column: 6},
		wantDoc:     true,
	}
	tokB := editorHoverTarget{
		valid:    true,
		version:  1,
		rng:      editor.Range{Start: editor.Position{Line: 5, Column: 15}, End: editor.Position{Line: 5, Column: 25}},
		position: editor.Position{Line: 5, Column: 18},
		wantDoc:  true,
	}
	if tokA.sameSymbol(tokB, tokB.position) {
		t.Fatal("sameSymbol returned true across two distinct non-empty token ranges inside a multi-token pluginRange")
	}
	nonWordInsidePlugin := editorHoverTarget{
		valid:    true,
		version:  1,
		rng:      editor.Range{Start: editor.Position{Line: 5, Column: 13}, End: editor.Position{Line: 5, Column: 13}},
		position: editor.Position{Line: 5, Column: 13},
		wantDoc:  true,
	}
	if !tokA.sameSymbol(nonWordInsidePlugin, nonWordInsidePlugin.position) {
		t.Fatal("sameSymbol returned false for non-word position inside pluginRange")
	}
}

func TestEditorHoverDismissesOnLifecycleInactiveOutsidePressAndRightClick(t *testing.T) {
	root := t.TempDir()
	const fileRel = "src/com/example/orders/OrderRepository.java"
	source := buildHoverRegressionFixture()
	writeSearchFixture(t, root, fileRel, source)

	lines := strings.Split(source, "\n")
	targetLine := -1
	for i, l := range lines {
		if strings.Contains(l, "findBottomOrders") {
			targetLine = i
			break
		}
	}
	targetCol := strings.Index(lines[targetLine], "findBottomOrders")

	baseEnv := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en", Lifecycle: core.LifecycleActive}
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		w.hoverDocProvider = func(path, lang string, pos editor.Position) (documentationEntry, bool) {
			if pos.Line == targetLine {
				return documentationEntry{
					path:     path,
					language: "java",
					content:  "```java\nList<String> findBottomOrders(String customerKey)\n```",
				}, true
			}
			return documentationEntry{}, false
		}
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(baseEnv), nsgotest.Size(1100, 620))
	waitProjectOpen(t, app, w)

	app.Post(func() {
		tree := w.project.Get()
		w.openFile(tree.root, fileRel, false)
	})
	app.WaitFor(`role:tab "OrderRepository.java"`, uiWait)

	targetRange := editor.Range{
		Start: editor.Position{Line: targetLine, Column: targetCol},
		End:   editor.Position{Line: targetLine, Column: targetCol + len("findBottomOrders")},
	}
	hoverPt, _ := hoverPointForRange(t, app, w, targetRange)
	const hoverOverlay = "id:editor.quickDocumentation"

	openHover := func() {
		t.Helper()
		app.HoverOut()
		app.Advance(220 * time.Millisecond)
		app.HoverAt("id:editor-text", hoverPt)
		app.Advance(700 * time.Millisecond)
		app.WaitFor(hoverOverlay+" >> id:documentation.content", uiWait)
	}

	// 1. Window becoming LifecycleInactive dismisses the hover popup cleanly.
	openHover()
	inactiveEnv := baseEnv
	inactiveEnv.Lifecycle = core.LifecycleInactive
	app.SetEnvironment(inactiveEnv)
	app.WaitForGone(hoverOverlay, uiWait)
	app.SetEnvironment(baseEnv)

	// 2. Right-clicking inside editor text dismisses the hover popup cleanly.
	openHover()
	app.MouseDownAt("id:editor-text", hoverPt, core.MouseButtonRight)
	app.WaitForGone(hoverOverlay, uiWait)
	app.MouseUpAt("id:editor-text", hoverPt, core.MouseButtonRight)

	// 3. Pressing outside the hover popup dismisses it via OnPressOutside.
	openHover()
	app.Press("id:goto-line.status")
	app.WaitForGone(hoverOverlay, uiWait)
}

func TestDebugValueTooltipJitterGracePopupHoveredAndLifecycleInactive(t *testing.T) {
	root := t.TempDir()
	const fileRel = "main.go"
	const source = "package main\n\nfunc main() {\n\talpha := 10\n\tbeta := 20\n\ttotal := alpha + beta\n\tprintln(total)\n}\n"
	writeSearchFixture(t, root, fileRel, source)

	var evalCalls atomic.Int32
	baseEnv := core.Environment{OS: core.OSWindows, Idiom: core.IdiomDesktop, Locale: "en", Lifecycle: core.LifecycleActive}
	var w *workbench
	var session *goDebugSession
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(baseEnv), nsgotest.Size(1100, 620))
	waitProjectOpen(t, app, w)

	app.Post(func() {
		tree := w.project.Get()
		w.openFile(tree.root, fileRel, false)
		session = &goDebugSession{
			config:           goRunConfig{ID: "debug:hover", Name: "Debug main", WorkingDirectory: root},
			ctx:              tree.ctx,
			executionConsole: newExecutionConsole(w.cx),
			status:           core.NewSignal(w.cx, "Paused"),
			client:           core.NewSignal[*godebug.Client](w.cx, nil),
			evaluateOverride: func(expression, mode string) (dap.Variable, error) {
				evalCalls.Add(1)
				return dap.Variable{Name: expression, Value: "30", Type: "int"}, nil
			},
			verification: core.NewSignalFunc(w.cx, godebug.BreakpointVerification{}, nil),
			stopped: core.NewSignal[*goDebugStop](w.cx, &goDebugStop{
				thread: 1,
				frames: []dap.StackFrame{{Id: 1, Name: "main.main", Line: 7}},
			}),
			lastStop:   core.NewSignal[*goDebugStop](w.cx, nil),
			vars:       core.NewSignalFunc(w.cx, []dap.Variable(nil), nil),
			frame:      core.NewSignal(w.cx, 1),
			active:     core.NewSignal(w.cx, true),
			stopping:   core.NewSignal(w.cx, false),
			consoleTab: core.NewSignal(w.cx, true),
			pinned:     core.NewSignal(w.cx, false),
			done:       make(chan struct{}),
		}
		tree.debug.tabs.Set([]*goDebugSession{session})
		tree.debug.session.Set(session)
		dv := cloneDebuggerDataViewSettings(w.debuggerDataViews.Get())
		dv.Global.ValueTooltip = true
		dv.Global.ValueTooltipDelay = 150
		_ = w.debuggerDataViews.Set(dv)
		ce := w.codeEditingPreferences.Get()
		ce.HideCodeVision = true
		_ = w.codeEditingPreferences.Set(ce)
		ih := w.inlayHintPreferences.Get()
		ih.Enabled = false
		_ = w.inlayHintPreferences.Set(ih)
	})
	app.WaitFor(`role:tab "main.go"`, uiWait)

	lines := strings.Split(source, "\n")
	totalLine := 6
	totalCol := strings.Index(lines[totalLine], "total")
	totalRange := editor.Range{
		Start: editor.Position{Line: totalLine, Column: totalCol},
		End:   editor.Position{Line: totalLine, Column: totalCol + len("total")},
	}
	hoverPt, lineBox := hoverPointForRange(t, app, w, totalRange)

	const debugPopup = "id:debug.value.popup"
	app.HoverAt("id:editor-text", hoverPt)
	app.Advance(250 * time.Millisecond)
	app.WaitFor(debugPopup+" >> id:debug.value.summary", uiWait)
	if got := evalCalls.Load(); got != 1 {
		t.Fatalf("initial debug value evalCalls = %d, want 1", got)
	}
	assertBoundsDoNotOverlapY(t, app.Find(debugPopup).Bounds(), lineBox, 2, true)

	// Repeated jitter / synthetic moves inside the same variable must keep the
	// debug tooltip open without flicker or duplicate DAP evaluations.
	for i, dx := range []core.Points{0, 2, -2, 1, 0} {
		app.HoverAt("id:editor-text", core.Point{X: hoverPt.X + dx, Y: hoverPt.Y})
		app.Advance(200 * time.Millisecond)
		if !app.Exists(debugPopup) {
			t.Fatalf("step %d: debug.value.popup flickered closed during same-expression jitter", i)
		}
	}
	if got := evalCalls.Load(); got != 1 {
		t.Fatalf("evalCalls after same-expression jitter = %d, want 1", got)
	}

	// Moving pointer into debug.value.popup keeps it open (popupHovered = true).
	app.Hover(debugPopup)
	app.Advance(300 * time.Millisecond)
	if !app.Exists(debugPopup) {
		t.Fatal("debug.value.popup dismissed while pointer hovered inside popup")
	}

	// Returning pointer from debug.value.popup to the hovered expression within
	// the leave grace window keeps it open with zero flicker and zero re-eval.
	app.HoverAt("id:editor-text", hoverPt)
	app.Advance(250 * time.Millisecond)
	if !app.Exists(debugPopup) {
		t.Fatal("debug.value.popup flickered closed when returning pointer from popup to expression")
	}
	if got := evalCalls.Load(); got != 1 {
		t.Fatalf("evalCalls after popup->expression roundtrip = %d, want 1", got)
	}

	// Moving away from both expression and popup dismisses after grace period.
	app.HoverOut()
	app.Advance(220 * time.Millisecond)
	app.WaitForGone(debugPopup, uiWait)

	// Re-open tooltip, then mark window LifecycleInactive: must dismiss cleanly.
	app.HoverAt("id:editor-text", hoverPt)
	app.Advance(250 * time.Millisecond)
	app.WaitFor(debugPopup, uiWait)
	inactiveEnv := baseEnv
	inactiveEnv.Lifecycle = core.LifecycleInactive
	app.SetEnvironment(inactiveEnv)
	app.WaitForGone(debugPopup, uiWait)
	app.SetEnvironment(baseEnv)
}
