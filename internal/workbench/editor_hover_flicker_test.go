package workbench

import (
	"encoding/json"
	"fmt"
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

func hoverPointForRange(t *testing.T, app *nsgotest.App, w *workbench, rng editor.Range) (local core.Point, linePage core.Bounds) {
	t.Helper()
	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() bool {
			tab := w.active.Get()
			if tab == nil {
				return false
			}
			boxes := tab.ref.RangeBounds(rng)
			if len(boxes) == 0 || boxes[0].Page.Size.Width <= 0 || boxes[0].Page.Size.Height <= 0 {
				return false
			}
			edBounds := app.Find("id:editor-text").Bounds()
			b := boxes[0].Page
			linePage = b
			local = core.Point{
				X: b.Origin.X - edBounds.Origin.X + b.Size.Width/2,
				Y: b.Origin.Y - edBounds.Origin.Y + b.Size.Height/2,
			}
			return true
		})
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
			return &hoverQuickFix{title: "Suppress unused warning", apply: func() {}}, true
		}
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1100, 620))

	app.Post(func() {
		tree := w.project.Get()
		w.openFile(tree.root, fileRel, false)
	})
	app.WaitFor(`role:tab "OrderRepository.java"`, uiWait)

	// Publish initial diagnostic on target symbol.
	app.Post(func() {
		tree := w.project.Get()
		raw := lsp.Diagnostic{
			Range: lsp.Range{
				Start: lsp.Position{Line: targetLine, Character: targetCol},
				End:   lsp.Position{Line: targetLine, Character: targetCol + len("findBottomOrders")},
			},
			Severity: 2,
			Source:   "Java",
			Code:     json.RawMessage(`"UnusedDeclaration"`),
			Message:  "Initial diagnostic warning",
			ServerID: "jdtls",
		}
		edDiag := editor.Diagnostic{
			Range:    diagRange,
			Severity: editor.SeverityWarning,
			Source:   "Java",
			Code:     "UnusedDeclaration",
			Message:  "Initial diagnostic warning",
		}
		tree.lsp.diagnostics.Set(map[string][]lspDiagnosticItem{
			fileRel: {{serverID: "jdtls", raw: raw, diag: edDiag}},
		})
	})
	app.Settle()

	hoverPt, lineBox := hoverPointForRange(t, app, w, diagRange)

	// Hover, let base/editor's 150ms timer fire so editorInsight enters its
	// 350ms pending delay, then jitter inside the same token before delay completes.
	app.HoverAt("id:editor-text", hoverPt)
	app.Advance(200 * time.Millisecond)
	app.HoverAt("id:editor-text", core.Point{X: hoverPt.X + 4, Y: hoverPt.Y})
	app.Advance(200 * time.Millisecond)
	app.HoverAt("id:editor-text", core.Point{X: hoverPt.X - 3, Y: hoverPt.Y})
	app.Advance(300 * time.Millisecond)

	const hoverOverlay = "id:editor.quickDocumentation"
	app.WaitFor(hoverOverlay+" >> id:editor.hover.diagnostics", uiWait)
	app.WaitFor(hoverOverlay+" >> text:Initial diagnostic warning", uiWait)
	app.WaitFor(hoverOverlay+" >> id:editor.hover.diagnostic.quickfix", uiWait)
	app.WaitFor(hoverOverlay+" >> id:documentation.content", uiWait)

	if got := docCalls.Load(); got != 1 {
		t.Fatalf("hoverDocProvider calls during pending jitter = %d, want 1", got)
	}
	if got := fixCalls.Load(); got != 1 {
		t.Fatalf("hoverQuickFixProvider calls during pending jitter = %d, want 1", got)
	}
	assertBoundsDoNotOverlapY(t, app.Find(hoverOverlay).Bounds(), lineBox, 4, true)

	// Concurrent diagnostic update on the same hovered symbol updates diagnostics
	// in place without clearing documentation or re-querying hover docs.
	app.Post(func() {
		tree := w.project.Get()
		raw := lsp.Diagnostic{
			Range: lsp.Range{
				Start: lsp.Position{Line: targetLine, Character: targetCol},
				End:   lsp.Position{Line: targetLine, Character: targetCol + len("findBottomOrders")},
			},
			Severity: 1,
			Source:   "Java",
			Code:     json.RawMessage(`"TypeMismatch"`),
			Message:  "Updated diagnostic error",
			ServerID: "jdtls",
		}
		edDiag := editor.Diagnostic{
			Range:    diagRange,
			Severity: editor.SeverityError,
			Source:   "Java",
			Code:     "TypeMismatch",
			Message:  "Updated diagnostic error",
		}
		tree.lsp.diagnostics.Set(map[string][]lspDiagnosticItem{
			fileRel: {{serverID: "jdtls", raw: raw, diag: edDiag}},
		})
	})
	app.Settle()

	// Next same-symbol hover move refreshes the diagnostic in place without
	// closing the overlay or re-invoking hoverDocProvider.
	app.HoverAt("id:editor-text", core.Point{X: hoverPt.X + 1, Y: hoverPt.Y})
	app.Advance(200 * time.Millisecond)
	app.WaitFor(hoverOverlay+" >> text:Updated diagnostic error", uiWait)
	app.WaitFor(hoverOverlay+" >> id:documentation.content", uiWait)
	if got := docCalls.Load(); got != 1 {
		t.Fatalf("hoverDocProvider re-invoked on in-place diagnostic update: got %d, want 1", got)
	}
	assertBoundsDoNotOverlapY(t, app.Find(hoverOverlay).Bounds(), lineBox, 4, true)
}
