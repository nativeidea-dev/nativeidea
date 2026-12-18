package workbench

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"testing"

	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/merge"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

type parsedMergeConnector struct {
	change     int
	divider    string
	lt, lb     core.Points
	rt, rb     core.Points
	lz, rz     bool
	active     bool
	resolved   bool
}

func parseMergeConnectorLabel(t *testing.T, label string) parsedMergeConnector {
	t.Helper()
	var c parsedMergeConnector
	for field := range strings.FieldsSeq(label) {
		k, v, ok := strings.Cut(field, "=")
		if !ok {
			continue
		}
		switch k {
		case "change":
			c.change, _ = strconv.Atoi(v)
		case "divider":
			c.divider = v
		case "lt":
			f, _ := strconv.ParseFloat(v, 32)
			c.lt = core.Points(f)
		case "lb":
			f, _ := strconv.ParseFloat(v, 32)
			c.lb = core.Points(f)
		case "rt":
			f, _ := strconv.ParseFloat(v, 32)
			c.rt = core.Points(f)
		case "rb":
			f, _ := strconv.ParseFloat(v, 32)
			c.rb = core.Points(f)
		case "lz":
			c.lz = v == "true"
		case "rz":
			c.rz = v == "true"
		case "active":
			c.active = v == "true"
		case "resolved":
			c.resolved = v == "true"
		}
	}
	return c
}

func gitMergeConnectorFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	initGitFixture(t, root)

	makeLines := func(prefix string, start, count int) string {
		var b strings.Builder
		for i := range count {
			fmt.Fprintf(&b, "%s line %02d\n", prefix, start+i)
		}
		return b.String()
	}

	// Build a 65+ line file with:
	// - change 0: pure insertion on Yours near top (zero-line marker on Result)
	// - change 1: multi-line conflict (3 lines Yours, 2 Base, 4 Theirs)
	// - change 2: pure deletion on Theirs in middle (zero-line marker on Theirs)
	// - change 3: second multi-line conflict below initial fold (line ~55)
	base := makeLines("ctxA", 1, 2) +
		makeLines("ctxB", 3, 8) +
		"conflict1 base a\nconflict1 base b\n" +
		makeLines("ctxC", 13, 14) +
		"delete target a\ndelete target b\n" +
		makeLines("ctxD", 29, 24) +
		"conflict2 base\n" +
		makeLines("ctxE", 54, 14)

	yours := makeLines("ctxA", 1, 2) +
		"yours inserted 1\nyours inserted 2\n" +
		makeLines("ctxB", 3, 8) +
		"conflict1 yours a\nconflict1 yours b\nconflict1 yours c\n" +
		makeLines("ctxC", 13, 14) +
		"delete target a\ndelete target b\n" +
		makeLines("ctxD", 29, 24) +
		"conflict2 yours 1\nconflict2 yours 2\n" +
		makeLines("ctxE", 54, 14)

	theirs := makeLines("ctxA", 1, 2) +
		makeLines("ctxB", 3, 8) +
		"conflict1 theirs a\nconflict1 theirs b\nconflict1 theirs c\nconflict1 theirs d\n" +
		makeLines("ctxC", 13, 14) +
		makeLines("ctxD", 29, 24) +
		"conflict2 theirs 1\nconflict2 theirs 2\nconflict2 theirs 3\n" +
		makeLines("ctxE", 54, 14)

	writeSearchFixture(t, root, "merge_long.txt", base)
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Base")
	execGit(t, root, "switch", "-qc", "topic")
	writeSearchFixture(t, root, "merge_long.txt", theirs)
	execGit(t, root, "commit", "-qam", "Theirs")
	execGit(t, root, "switch", "-q", "main")
	writeSearchFixture(t, root, "merge_long.txt", yours)
	execGit(t, root, "commit", "-qam", "Yours")
	execGitConflict(t, root, "merge", "--no-edit", "topic")
	return root
}

func TestGitMergeConnectorGeometrySelectionScrollAndResize(t *testing.T) {
	root := gitMergeConnectorFixture(t)
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Locale: "en", Idiom: core.IdiomDesktop}), nsgotest.Size(1200, 760))

	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Resolve Conflicts…")
	app.WaitFor("id:git-conflicts.files >> text:merge_long.txt", uiWait)
	app.Press("id:git-conflicts.merge")
	app.WaitFor("id:git-merge.yours >> text:conflict1 yours a", uiWait)
	app.WaitFor("id:git-merge.result >> text:conflict1 base a", uiWait)
	app.WaitFor("id:git-merge.theirs >> text:conflict1 theirs a", uiWait)
	app.WaitFor("id:git-merge.connector.left.0", uiWait)
	app.WaitFor("id:git-merge.connector.left.1", uiWait)
	app.WaitFor("id:git-merge.connector.right.1", uiWait)

	// Helper verifying horizontal divider layout and exact vertical alignment of every visible connector
	// against the live editor line positions in the Yours, Result, and Theirs panes.
	verifyGeometry := func(stage string) {
		t.Helper()
		app.Settle()

		yoursPane := app.Find("id:git-merge.yours.pane").Bounds()
		leftDiv := app.Find("id:git-merge.divider.left").Bounds()
		resultPane := app.Find("id:git-merge.result.pane").Bounds()
		rightDiv := app.Find("id:git-merge.divider.right").Bounds()
		theirsPane := app.Find("id:git-merge.theirs.pane").Bounds()

		if math.Abs(float64(leftDiv.Size.Width-mergeDividerWidth)) > 1 || math.Abs(float64(rightDiv.Size.Width-mergeDividerWidth)) > 1 {
			t.Fatalf("%s: divider widths = (%.1f, %.1f), want %.1f", stage, leftDiv.Size.Width, rightDiv.Size.Width, mergeDividerWidth)
		}
		if math.Abs(float64((yoursPane.Origin.X+yoursPane.Size.Width)-leftDiv.Origin.X)) > 1.5 {
			t.Fatalf("%s: gap/overlap between yours (%v) and left divider (%v)", stage, yoursPane, leftDiv)
		}
		if math.Abs(float64((leftDiv.Origin.X+leftDiv.Size.Width)-resultPane.Origin.X)) > 1.5 {
			t.Fatalf("%s: gap/overlap between left divider (%v) and result (%v)", stage, leftDiv, resultPane)
		}
		if math.Abs(float64((resultPane.Origin.X+resultPane.Size.Width)-rightDiv.Origin.X)) > 1.5 {
			t.Fatalf("%s: gap/overlap between result (%v) and right divider (%v)", stage, resultPane, rightDiv)
		}
		if math.Abs(float64((rightDiv.Origin.X+rightDiv.Size.Width)-theirsPane.Origin.X)) > 1.5 {
			t.Fatalf("%s: gap/overlap between right divider (%v) and theirs (%v)", stage, rightDiv, theirsPane)
		}

		// Verify editor and connector canvas tops align identically.
		yoursEd := app.Find("id:git-merge.yours").Bounds()
		leftCanvas := app.Find("id:git-merge.connectors.left").Bounds()
		resultEd := app.Find("id:git-merge.result").Bounds()
		rightCanvas := app.Find("id:git-merge.connectors.right").Bounds()
		theirsEd := app.Find("id:git-merge.theirs").Bounds()
		for name, b := range map[string]core.Bounds{
			"leftCanvas": leftCanvas, "resultEd": resultEd, "rightCanvas": rightCanvas, "theirsEd": theirsEd,
		} {
			if math.Abs(float64(b.Origin.Y-yoursEd.Origin.Y)) > 1.5 {
				t.Fatalf("%s: %s top Y=%.2f drifted from yoursEd top Y=%.2f", stage, name, b.Origin.Y, yoursEd.Origin.Y)
			}
			if math.Abs(float64(b.Size.Height-yoursEd.Size.Height)) > 1.5 {
				t.Fatalf("%s: %s height=%.2f drifted from yoursEd height=%.2f", stage, name, b.Size.Height, yoursEd.Size.Height)
			}
		}

		// Also verify exact sub-pixel agreement against live RangeBounds from all 3 editors!
		var rangeCheckErr string
		app.Post(func() {
			p := w.activeMerge
			if p == nil {
				rangeCheckErr = "activeMerge panes not mounted"
				return
			}
			for divIdx, pair := range [2][2]merge.Version{{merge.Yours, merge.Result}, {merge.Result, merge.Theirs}} {
				divFrame, okDiv := p.dividerRefs[divIdx].Bounds()
				if !okDiv {
					rangeCheckErr = fmt.Sprintf("divider %d not attached", divIdx)
					return
				}
				for _, g := range p.connectors[divIdx] {
					change := p.draft.Changes[g.change]
					for sideIdx, side := range pair {
						edFrame, okEd := p.editorRefs[side].Bounds()
						if !okEd {
							rangeCheckErr = fmt.Sprintf("editor %d not attached", side)
							return
						}
						offsetY := edFrame.Origin.Y - divFrame.Origin.Y
						span := change.Ranges[side]
						text := p.indexes[side]()
						var wantTop, wantBot core.Points
						if span.Start == span.End {
							pos := text.Position(span.Start)
							boxes := p.refs[side].RangeBounds(baseeditor.Range{
								Start: baseeditor.Position{Line: pos.Line},
								End:   baseeditor.Position{Line: pos.Line + 1},
							})
							if len(boxes) > 0 {
								if pos.Column > 0 && span.Start == len(text.Text) {
									wantTop = boxes[len(boxes)-1].Frame.Origin.Y + boxes[len(boxes)-1].Frame.Size.Height + offsetY
								} else {
									wantTop = boxes[0].Frame.Origin.Y + offsetY
								}
								wantBot = wantTop
							}
						} else {
							lines := mergeLines(text, span)
							first := int(lines[0])
							last := max(first, int(lines[1])-1)
							bFirst := p.refs[side].RangeBounds(baseeditor.Range{Start: baseeditor.Position{Line: first}, End: baseeditor.Position{Line: first + 1}})
							bLast := p.refs[side].RangeBounds(baseeditor.Range{Start: baseeditor.Position{Line: last}, End: baseeditor.Position{Line: last + 1}})
							if len(bFirst) > 0 && len(bLast) > 0 {
								wantTop = bFirst[0].Frame.Origin.Y + offsetY
								wantBot = bLast[len(bLast)-1].Frame.Origin.Y + bLast[len(bLast)-1].Frame.Size.Height + offsetY
							}
						}
						gotTop, gotBot := g.leftTop, g.leftBottom
						if sideIdx == 1 {
							gotTop, gotBot = g.rightTop, g.rightBottom
						}
						if math.Abs(float64(gotTop-wantTop)) > 0.5 || math.Abs(float64(gotBot-wantBot)) > 0.5 {
							rangeCheckErr = fmt.Sprintf("div=%d change=%d side=%d got=[%.2f..%.2f] want=[%.2f..%.2f]",
								divIdx, g.change, side, gotTop, gotBot, wantTop, wantBot)
							return
						}
					}
				}
			}
		})
		app.Settle()
		if rangeCheckErr != "" {
			t.Fatalf("%s: connector/editor RangeBounds drift: %s", stage, rangeCheckErr)
		}

		// Check all rendered connector CanvasNodes for geometric consistency AND exact line alignment.
		leftNodes := app.Query("id:git-merge.connectors.left >> role:button")
		rightNodes := app.Query("id:git-merge.connectors.right >> role:button")
		if len(leftNodes) == 0 && len(rightNodes) == 0 {
			t.Fatalf("%s: no connector nodes rendered", stage)
		}
		yoursScrollY := app.Find("id:git-merge.yours >> id:editor-scroll").Offset.Y
		resultScrollY := app.Find("id:git-merge.result >> id:editor-scroll").Offset.Y
		theirsScrollY := app.Find("id:git-merge.theirs >> id:editor-scroll").Offset.Y
		_ = yoursScrollY
		_ = resultScrollY
		_ = theirsScrollY
		for _, node := range append(leftNodes, rightNodes...) {
			c := parseMergeConnectorLabel(t, node.Props.Label)
			if !c.lz && c.lb <= c.lt {
				t.Fatalf("%s: non-zero left band inverted: %+v", stage, c)
			}
			if !c.rz && c.rb <= c.rt {
				t.Fatalf("%s: non-zero right band inverted: %+v", stage, c)
			}
			if c.lz && math.Abs(float64(c.lb-c.lt)) > 0.01 {
				t.Fatalf("%s: zero-line left band not collapsed: %+v", stage, c)
			}
			if c.rz && math.Abs(float64(c.rb-c.rt)) > 0.01 {
				t.Fatalf("%s: zero-line right band not collapsed: %+v", stage, c)
			}
			// Verify CanvasNode bounding box encloses [min(lt,rt), max(lb,rb)] in canvas coordinates.
			expectedTop := min(c.lt, c.rt)
			expectedBot := max(c.lb, c.rb)
			canvasOriginY := leftCanvas.Origin.Y
			if c.divider == "right" {
				canvasOriginY = rightCanvas.Origin.Y
			}
			nodeBounds := node.Bounds()
			gotLocalTop := nodeBounds.Origin.Y - canvasOriginY
			if math.Abs(float64(gotLocalTop-expectedTop)) > 1.0 {
				t.Fatalf("%s: connector %s.%d local top=%.2f, want %.2f", stage, c.divider, c.change, gotLocalTop, expectedTop)
			}
			expectedH := max(core.Points(2), expectedBot-expectedTop)
			if math.Abs(float64(nodeBounds.Size.Height-expectedH)) > 1.0 {
				t.Fatalf("%s: connector %s.%d height=%.2f, want %.2f", stage, c.divider, c.change, nodeBounds.Size.Height, expectedH)
			}
		}
	}

	verifyGeometry("initial-open")

	// Check exact anchor geometry for change 0 (Yours 2-line insertion, Result 0-line marker)
	// and change 1 (3-line Yours, 2-line Result, 4-line Theirs conflict).
	c0Left := parseMergeConnectorLabel(t, app.Find("id:git-merge.connector.left.0").Props.Label)
	if c0Left.lz || !c0Left.rz {
		t.Fatalf("change 0 left connector should be multi-line->zero-line: %+v", c0Left)
	}
	if math.Abs(float64((c0Left.lb-c0Left.lt)-2*codeLine)) > 1.0 {
		t.Fatalf("change 0 left height = %.2f, want 2*codeLine (%.2f)", c0Left.lb-c0Left.lt, float64(2*codeLine))
	}
	if math.Abs(float64(c0Left.lt-2*codeLine)) > 1.0 || math.Abs(float64(c0Left.rt-2*codeLine)) > 1.0 {
		t.Fatalf("change 0 top anchors = (%.2f, %.2f), want 2*codeLine (%.2f)", c0Left.lt, c0Left.rt, float64(2*codeLine))
	}

	c1Left := parseMergeConnectorLabel(t, app.Find("id:git-merge.connector.left.1").Props.Label)
	c1Right := parseMergeConnectorLabel(t, app.Find("id:git-merge.connector.right.1").Props.Label)
	if math.Abs(float64((c1Left.lb-c1Left.lt)-3*codeLine)) > 1.0 {
		t.Fatalf("change 1 yours height = %.2f, want 3*codeLine (%.2f)", c1Left.lb-c1Left.lt, float64(3*codeLine))
	}
	if math.Abs(float64((c1Left.rb-c1Left.rt)-2*codeLine)) > 1.0 {
		t.Fatalf("change 1 result height (left divider) = %.2f, want 2*codeLine (%.2f)", c1Left.rb-c1Left.rt, float64(2*codeLine))
	}
	if math.Abs(float64((c1Right.lb-c1Right.lt)-2*codeLine)) > 1.0 {
		t.Fatalf("change 1 result height (right divider) = %.2f, want 2*codeLine (%.2f)", c1Right.lb-c1Right.lt, float64(2*codeLine))
	}
	if math.Abs(float64((c1Right.rb-c1Right.rt)-4*codeLine)) > 1.0 {
		t.Fatalf("change 1 theirs height = %.2f, want 4*codeLine (%.2f)", c1Right.rb-c1Right.rt, float64(4*codeLine))
	}
	// The Result-side anchors on the left and right dividers MUST match identically!
	if math.Abs(float64(c1Left.rt-c1Right.lt)) > 0.5 || math.Abs(float64(c1Left.rb-c1Right.lb)) > 0.5 {
		t.Fatalf("change 1 result anchor mismatch across dividers: left.R=(%.2f..%.2f) right.L=(%.2f..%.2f)",
			c1Left.rt, c1Left.rb, c1Right.lt, c1Right.lb)
	}

	// 2. Select conflicts with Next / Previous and verify active state + scrolled reveal alignment.
	app.Press("id:git-merge.next") // change 0
	app.WaitUntil(uiWait, func() bool {
		return parseMergeConnectorLabel(t, app.Find("id:git-merge.connector.left.0").Props.Label).active
	})
	verifyGeometry("after-select-change-0")

	app.Press("id:git-merge.next") // change 1
	app.WaitUntil(uiWait, func() bool {
		return parseMergeConnectorLabel(t, app.Find("id:git-merge.connector.left.1").Props.Label).active
	})
	verifyGeometry("after-select-change-1")

	app.Press("id:git-merge.next") // change 2 (Theirs-only deletion)
	app.WaitUntil(uiWait, func() bool {
		if !app.Exists("id:git-merge.connector.right.2") {
			return false
		}
		c2 := parseMergeConnectorLabel(t, app.Find("id:git-merge.connector.right.2").Props.Label)
		return c2.active && !c2.lz && c2.rz
	})
	verifyGeometry("after-select-change-2")

	app.Press("id:git-merge.next") // change 3 (near bottom, triggers scroll in all 3 panes!)
	app.WaitFor("id:git-merge.connector.left.3", uiWait)
	app.WaitFor("id:git-merge.connector.right.3", uiWait)
	app.WaitUntil(uiWait, func() bool {
		c3L := parseMergeConnectorLabel(t, app.Find("id:git-merge.connector.left.3").Props.Label)
		c3R := parseMergeConnectorLabel(t, app.Find("id:git-merge.connector.right.3").Props.Label)
		return c3L.active && c3R.active && math.Abs(float64(c3L.rt-c3R.lt)) <= 0.5
	})
	verifyGeometry("after-scroll-to-change-3")

	// Step back with Previous conflict.
	app.Press("id:git-merge.previous") // back to change 2
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:git-merge.connector.right.2") &&
			parseMergeConnectorLabel(t, app.Find("id:git-merge.connector.right.2").Props.Label).active
	})
	verifyGeometry("after-previous-to-change-2")

	// 3. Scroll the Result pane directly and verify connectors follow smoothly without drift.
	scrollResultTo := func(target core.Points) {
		t.Helper()
		const sel = "id:git-merge.result >> id:editor-scroll"
		for range 8 {
			cur := app.Find(sel).Offset.Y
			delta := target - cur
			if math.Abs(float64(delta)) < 2 {
				return
			}
			app.Scroll(sel, delta)
		}
	}
	resultScrollBefore := app.Find("id:git-merge.result >> id:editor-scroll").Offset.Y
	scrollResultTo(220)
	app.WaitUntil(uiWait, func() bool {
		return math.Abs(float64(app.Find("id:git-merge.result >> id:editor-scroll").Offset.Y-resultScrollBefore)) > 20
	})
	verifyGeometry("after-direct-scroll")

	// Scroll back to top and verify change 1 connectors match exact zero-scroll coordinates.
	scrollResultTo(0)
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:git-merge.result >> id:editor-scroll").Offset.Y <= 1
	})
	app.WaitFor("id:git-merge.connector.left.1", uiWait)
	c1AfterScroll := parseMergeConnectorLabel(t, app.Find("id:git-merge.connector.left.1").Props.Label)
	c1AfterScrollR := parseMergeConnectorLabel(t, app.Find("id:git-merge.connector.right.1").Props.Label)
	if math.Abs(float64(c1AfterScroll.rt-c1AfterScrollR.lt)) > 0.5 {
		t.Fatalf("after scroll back to top, result anchors drifted: left.rt=%.2f right.lt=%.2f", c1AfterScroll.rt, c1AfterScrollR.lt)
	}
	verifyGeometry("after-scroll-top")

	// 4. Resize split panes via drag handles and verify divider widths & connector anchors stay stable.
	yoursBefore := app.Find("id:git-merge.yours.pane").Bounds().Size.Width
	app.Drag("id:git-merge.panes-handle-0", core.Point{X: 70, Y: 0})
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:git-merge.yours.pane").Bounds().Size.Width > yoursBefore+30
	})
	verifyGeometry("after-pane-resize-0")

	theirsBefore := app.Find("id:git-merge.theirs.pane").Bounds().Size.Width
	app.Drag("id:git-merge.panes-handle-1", core.Point{X: -60, Y: 0})
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:git-merge.theirs.pane").Bounds().Size.Width > theirsBefore+25
	})
	verifyGeometry("after-pane-resize-1")

	// 5. Resize window smaller and larger and verify stable connector geometry.
	app.Resize(920, 540)
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:git-merge.panes").Bounds().Size.Width < 700
	})
	verifyGeometry("after-window-resize-small")

	app.Resize(1320, 820)
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:git-merge.panes").Bounds().Size.Width > 950
	})
	verifyGeometry("after-window-resize-large")

	// Direct click on a connector selects its conflict without shifting geometry.
	app.Press("id:git-merge.connector.left.1")
	app.WaitUntil(uiWait, func() bool {
		return parseMergeConnectorLabel(t, app.Find("id:git-merge.connector.left.1").Props.Label).active
	})
	verifyGeometry("after-direct-click-connector")

	// 6. Resolve change 1 (Accept Yours + Ignore Theirs) and verify connector updates to resolved + 3-line Result height.
	app.Press("id:git-merge.apply-all") // resolves non-conflicting changes 0 and 2
	scrollResultTo(0)
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:git-merge.connector.left.0") &&
			parseMergeConnectorLabel(t, app.Find("id:git-merge.connector.left.0").Props.Label).resolved
	})
	app.Press("id:git-merge.yours.choose >> nth=0") // accept Yours on change 1 (3 lines into Result)
	app.Press("id:git-merge.theirs.ignore >> nth=0")
	app.WaitUntil(uiWait, func() bool {
		if !app.Exists("id:git-merge.connector.left.1") || !app.Exists("id:git-merge.connector.right.1") {
			return false
		}
		l := parseMergeConnectorLabel(t, app.Find("id:git-merge.connector.left.1").Props.Label)
		r := parseMergeConnectorLabel(t, app.Find("id:git-merge.connector.right.1").Props.Label)
		return l.resolved && r.resolved && math.Abs(float64((l.rb-l.rt)-3*codeLine)) <= 1.0 && math.Abs(float64(l.rt-r.lt)) <= 0.5
	})
	verifyGeometry("after-resolve-change-1")

	// Direct-click undo in Result editor restores change 1 back to unresolved 2-line base.
	app.Focus("id:git-merge.result")
	app.Key("mod+z") // undo ignore theirs
	app.Key("mod+z") // undo accept yours
	app.WaitUntil(uiWait, func() bool {
		if !app.Exists("id:git-merge.connector.left.1") {
			return false
		}
		l := parseMergeConnectorLabel(t, app.Find("id:git-merge.connector.left.1").Props.Label)
		return !l.resolved && math.Abs(float64((l.rb-l.rt)-2*codeLine)) <= 1.0
	})
	verifyGeometry("after-undo-change-1")
}

// Keep unused import check clean when helper types are exercised in unit tests.
var _ = baseeditor.Position{}
var _ = workspace.TextIndex{}
