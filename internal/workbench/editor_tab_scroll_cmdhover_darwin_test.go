//go:build darwin

package workbench

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestEditorTabScrollAndCmdHoverMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}

	outDir := os.Getenv("NATIVEIDEA_EDITOR_VERIFY_DIR")
	if outDir == "" {
		outDir = t.TempDir()
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}

	root, files := setupCatalogGenFixture(t)
	writeSearchFixture(t, root, "demo/helper_demo.go", "package demo\n\n// ComputeTotal computes the doubled total.\nfunc ComputeTotal(v int) int {\n\treturn v * 2\n}\n")
	writeSearchFixture(t, root, "demo/caller_demo.go", strings.Join([]string{
		"package demo",
		"",
		"// CallDemo invokes ComputeTotal to test Cmd+Hover link and pointer cursor.",
		"func CallDemo(n int) int {",
		"\treturn ComputeTotal(n)",
		"}",
		"",
	}, "\n"))

	var wb *workbench
	app := startLocalProjectWithWorkbench(t, root, func(w *workbench) { wb = w }, nsgotest.Size(1280, 820))
	app.WaitFor("id:folder-entries >> text:DESIGN.md", uiWait)

	capturePNG := func(filename string) {
		t.Helper()
		app.Settle()
		time.Sleep(200 * time.Millisecond)
		shot := app.Capture()
		if captureIsBlack(shot) {
			window := orderWelcomeCaptureWindow(t, 0, "")
			defer orderWelcomeCaptureWindow(t, window, "")
			app.Settle()
			time.Sleep(180 * time.Millisecond)
			shot = app.Capture()
		}
		if captureIsBlack(shot) {
			t.Fatalf("captured black bitmap for %s", filename)
		}
		fullPath := filepath.Join(outDir, filename)
		f, err := os.Create(fullPath)
		if err != nil {
			t.Fatalf("create %s: %v", fullPath, err)
		}
		if err := png.Encode(f, shot); err != nil {
			_ = f.Close()
			t.Fatalf("encode %s: %v", fullPath, err)
		}
		if err := f.Close(); err != nil {
			t.Fatalf("close %s: %v", fullPath, err)
		}
	}

	app.Post(func() { wb.appearance.Set(islandsDark) })
	app.Settle()

	// Open real repo files including 67k-line locales/catalog_gen.go plus demo files.
	for _, rel := range append(files, "demo/helper_demo.go", "demo/caller_demo.go") {
		path := rel
		app.Post(func() { wb.openFile(wb.project.Get().root, path, false) })
		app.WaitUntil(15*time.Second, func() bool {
			var matched bool
			readOnEngine(app, func() {
				b := wb.active.Get()
				matched = b != nil && filepath.ToSlash(b.path.Get()) == path
			})
			return matched
		})
		app.Settle()
	}

	// 1. Verify single-click tab switch from focused editor to catalog_gen.go.
	app.Post(func() { wb.active.Get().ref.Focus() })
	app.Settle()
	app.Press("role:tab catalog_gen.go")
	var catTab *buffer
	app.WaitUntil(uiWait, func() bool {
		var matched bool
		readOnEngine(app, func() {
			b := wb.active.Get()
			if b != nil && filepath.Base(b.path.Get()) == "catalog_gen.go" {
				catTab = b
				matched = true
			}
		})
		return matched
	})

	// 2. Fast scroll sweep & thumb drag jumps on real 67k-line catalog_gen.go!
	totalLines := strings.Count(catTab.text, "\n") + 1
	var lineHeight core.Points
	readOnEngine(app, func() {
		_, lineHeight = editorFontLayout(wb.currentEditorFont.Get(), catTab.fontZoom)
	})
	scrollBounds := app.Find("id:editor-scroll").Bounds()
	textBounds := app.Find("id:editor-text").Bounds()
	contentH := min(textBounds.Size.Height, core.Points(totalLines)*lineHeight)
	maxScrollY := max(core.Points(0), contentH-scrollBounds.Size.Height*2)

	var scrollSamples []time.Duration
	for i := 1; i <= 25; i++ {
		y := core.Points(i) * (maxScrollY / 25)
		start := time.Now()
		app.Post(func() { catTab.ref.SetScrollOffset(core.Point{Y: y}) })
		app.Settle()
		scrollSamples = append(scrollSamples, time.Since(start))
		vis := catTab.ref.VisibleRange()
		if vis.End.Line <= vis.Start.Line {
			t.Fatalf("macOS fast scroll step %d produced empty visible range: %+v", i, vis)
		}
	}
	sAvg, sP50, sP95, sMax := summarizeDurations(scrollSamples)
	t.Logf("MACOS_CATALOG_FAST_SCROLL steps=%d avg=%v p50=%v p95=%v max=%v",
		len(scrollSamples), sAvg, sP50, sP95, sMax)

	// Capture mid-file (~50%) screenshot of locales/catalog_gen.go.
	plainDark := core.RGB(schemeColors["editorText"][1])
	app.Post(func() { catTab.ref.SetScrollOffset(core.Point{Y: maxScrollY / 2}) })
	app.Settle()
	app.WaitUntil(5*time.Second, func() bool {
		if !app.Exists("id:editor-text >> text:func >> nth=0") {
			return false
		}
		c := app.SpanStyle("id:editor-text >> text:func >> nth=0").Color
		return c != 0 && c != plainDark
	})
	capturePNG("01_catalog_gen_mid_file.png")

	// Capture near-bottom (~95%) screenshot of locales/catalog_gen.go.
	app.Post(func() { catTab.ref.SetScrollOffset(core.Point{Y: core.Points(float64(maxScrollY) * 0.95)}) })
	app.Settle()
	app.WaitUntil(5*time.Second, func() bool {
		if !app.Exists("id:editor-text >> text:func >> nth=0") {
			return false
		}
		c := app.SpanStyle("id:editor-text >> text:func >> nth=0").Color
		return c != 0 && c != plainDark
	})
	capturePNG("02_catalog_gen_near_bottom.png")

	// 3. Single-click switch to caller_demo.go and verify Cmd+Hover hand cursor + blue link underline!
	switchStart := time.Now()
	app.Press("role:tab caller_demo.go")
	switchDur := time.Since(switchStart)
	var callerTab *buffer
	app.WaitUntil(uiWait, func() bool {
		var matched bool
		readOnEngine(app, func() {
			b := wb.active.Get()
			if b != nil && filepath.Base(b.path.Get()) == "caller_demo.go" {
				callerTab = b
				matched = true
			}
		})
		return matched
	})
	t.Logf("MACOS_SINGLE_CLICK_TAB_SWITCH catalog_gen.go -> caller_demo.go took %v", switchDur)
	capturePNG("04_single_click_tab_switch.png")

	// Trigger Cmd+Hover over ComputeTotal and verify CursorPointer + active definitionLink + screenshot!
	app.Post(func() { callerTab.ref.Blur() })
	app.Settle()
	callPt := editorPointForSubstring(t, app, wb, "ComputeTotal(n)")
	callPt.X -= 12
	app.KeyDown("meta")
	app.HoverAt("id:editor-text", callPt)
	app.WaitUntil(uiWait, func() bool {
		return callerTab.definitionLink.Get().Start != callerTab.definitionLink.Get().End &&
			app.CursorAt("id:editor-text").Cursor == core.CursorPointer
	})
	t.Logf("MACOS_CMD_HOVER link=%+v cursor=%v", callerTab.definitionLink.Get(), app.CursorAt("id:editor-text").Cursor)
	capturePNG("03_cmd_hover_hand_cursor.png")
	app.KeyUp("meta")
	app.WaitUntil(uiWait, func() bool {
		return callerTab.definitionLink.Get().Start == callerTab.definitionLink.Get().End &&
			app.CursorAt("id:editor-text").Cursor == core.CursorText
	})
}
