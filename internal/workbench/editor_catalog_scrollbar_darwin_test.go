//go:build darwin

package workbench

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// analyzeEditorViewportImage inspects the editor text region of a captured PNG
// and counts:
//   - total pixels in the code area (excluding gutter, sticky lines & scrollbars)
//   - non-background pixels (any pixel significantly different from editor background)
//   - syntax-colored pixels (pixels with chroma/saturation indicating GoLand colors:
//     orange keywords, blue functions, green strings, teal types, purple fields/constants)
//   - plain/gray/white text pixels (non-background low-saturation pixels)
func analyzeEditorViewportImage(img image.Image, scrollBounds core.Bounds, winSize core.Size) (total, nonBG, colored, plain int, bgRGB [3]uint8) {
	b := img.Bounds()
	scaleX := float64(b.Dx()) / float64(winSize.Width)
	scaleY := float64(b.Dy()) / float64(winSize.Height)
	if scaleX <= 0 {
		scaleX = 1
	}
	if scaleY <= 0 {
		scaleY = 1
	}
	// Sample inside the code area: skip left ~110pt (gutter + padding), right ~30pt (scrollbar),
	// top ~52pt (sticky lines), bottom ~20pt (horizontal scrollbar).
	x0 := b.Min.X + int(float64(scrollBounds.Origin.X+110)*scaleX)
	x1 := b.Min.X + int(float64(scrollBounds.Origin.X+scrollBounds.Size.Width-30)*scaleX)
	y0 := b.Min.Y + int(float64(scrollBounds.Origin.Y+52)*scaleY)
	y1 := b.Min.Y + int(float64(scrollBounds.Origin.Y+scrollBounds.Size.Height-20)*scaleY)
	x0 = max(b.Min.X, min(x0, b.Max.X-1))
	x1 = max(x0+1, min(x1, b.Max.X))
	y0 = max(b.Min.Y, min(y0, b.Max.Y-1))
	y1 = max(y0+1, min(y1, b.Max.Y))

	// Estimate editor background from the upper-right empty space of the sampled area.
	sampleX := max(x0, x1-12)
	sampleY := min(y1-1, y0+12)
	r0, g0, b0, _ := img.At(sampleX, sampleY).RGBA()
	bgRGB = [3]uint8{uint8(r0 >> 8), uint8(g0 >> 8), uint8(b0 >> 8)}

	absDiff := func(a, b uint8) int {
		if a > b {
			return int(a - b)
		}
		return int(b - a)
	}

	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			total++
			r16, g16, b16, _ := img.At(x, y).RGBA()
			r, g, bl := uint8(r16>>8), uint8(g16>>8), uint8(b16>>8)
			diff := absDiff(r, bgRGB[0]) + absDiff(g, bgRGB[1]) + absDiff(bl, bgRGB[2])
			if diff < 45 {
				continue
			}
			nonBG++
			maxC := max(r, max(g, bl))
			minC := min(r, min(g, bl))
			chroma := int(maxC) - int(minC)
			if chroma >= 28 {
				colored++
			} else {
				plain++
			}
		}
	}
	return total, nonBG, colored, plain, bgRGB
}

// readOnEngine runs fn on the NSGo engine goroutine and waits for it to settle,
// keeping reactive signal reads compliant with NSGo's graph ownership check.
func readOnEngine(app *nsgotest.App, fn func()) {
	app.Post(fn)
	app.Settle()
}

func TestCatalogGenScrollbarThumbDragMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}

	outDir := os.Getenv("NATIVEIDEA_SCROLLBAR_VERIFY_DIR")
	if outDir == "" {
		outDir = t.TempDir()
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}

	root, files := setupCatalogGenFixture(t)
	initGitFixture(t, root)
	execGit(t, root, "add", ".")
	execGit(t, root, "-c", "user.name=Test Author", "commit", "-qm", "Initial")

	var wb *workbench
	winSize := core.Size{Width: 1280, Height: 820}
	app := startLocalProjectWithWorkbench(t, root, func(w *workbench) { wb = w }, nsgotest.Size(winSize.Width, winSize.Height))
	app.WaitFor("id:folder-entries >> text:DESIGN.md", uiWait)

	app.Post(func() { wb.appearance.Set(islandsDark) })
	app.Settle()

	for _, rel := range files {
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

	// Switch to catalog_gen.go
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
	app.Settle()

	// Ensure window is capturable (on-screen).
	firstShot := app.Capture()
	if captureIsBlack(firstShot) {
		win := orderWelcomeCaptureWindow(t, 0, "")
		defer orderWelcomeCaptureWindow(t, win, "")
		app.Settle()
		time.Sleep(150 * time.Millisecond)
	}

	scrollBounds := app.Find("id:editor-scroll").Bounds()
	textBounds := app.Find("id:editor-text").Bounds()
	totalLines := strings.Count(catTab.text, "\n") + 1
	var lineHeight core.Points
	readOnEngine(app, func() {
		_, lineHeight = editorFontLayout(wb.currentEditorFont.Get(), catTab.fontZoom)
	})
	contentH := min(textBounds.Size.Height, core.Points(totalLines)*lineHeight)
	maxScrollY := max(core.Points(0), contentH-scrollBounds.Size.Height*2)

	t.Logf("CATALOG_MACOS lines=%d scrollBounds=%+v textH=%.0f maxScrollY=%.0f",
		totalLines, scrollBounds, textBounds.Size.Height, maxScrollY)

	saveAndVerify := func(name string, minColorRatio float64) {
		t.Helper()
		shot := app.Capture()
		if captureIsBlack(shot) {
			t.Fatalf("captured black bitmap for %s", name)
		}
		total, nb, col, pl, bg := analyzeEditorViewportImage(shot, scrollBounds, winSize)
		fullPath := filepath.Join(outDir, name)
		f, err := os.Create(fullPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, shot); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		var vis editor.Range
		var offY core.Points
		readOnEngine(app, func() {
			vis = catTab.ref.VisibleRange()
			offY = catTab.ref.ScrollOffset().Y
		})
		nonBGPct := 100 * float64(nb) / float64(max(1, total))
		colorRatio := 100 * float64(col) / float64(max(1, nb))
		t.Logf("SHOT %-30s vis=%d..%d offY=%.0f bg=#%02x%02x%02x nonBG=%d (%.2f%%) colored=%d plain=%d colorRatio=%.1f%%",
			name, vis.Start.Line, vis.End.Line, offY,
			bg[0], bg[1], bg[2], nb, nonBGPct, col, pl, colorRatio)
		if vis.End.Line <= vis.Start.Line+5 {
			t.Errorf("%s: empty/narrow visible range %+v", name, vis)
		}
		if nonBGPct < 2.0 {
			t.Errorf("%s: blank/sparse editor viewport: nonBG=%.2f%% (want >= 2.0%%)", name, nonBGPct)
		}
		if colorRatio < minColorRatio {
			t.Errorf("%s: missing syntax colors: colorRatio=%.1f%% (want >= %.1f%%)", name, colorRatio, minColorRatio)
		}
	}

	// 1. Baseline top of file.
	saveAndVerify("00_top.png", 25.0)

	// 2. REAL macOS scrollbar thumb drag!
	app.Scroll("id:editor-scroll", 40)
	app.HoverAt("id:editor-scroll", core.Point{X: scrollBounds.Size.Width - 6, Y: 16})
	time.Sleep(40 * time.Millisecond)

	trackH := scrollBounds.Size.Height - 24
	dragTargets := []struct {
		name string
		dy   core.Points
	}{
		{"01_thumb_drag_20pct.png", trackH * 0.20},
		{"02_thumb_drag_50pct.png", trackH * 0.50},
		{"03_thumb_drag_85pct.png", trackH * 0.85},
		{"04_thumb_drag_98pct.png", trackH * 0.98},
	}

	curThumbY := core.Points(14)
	for _, dt := range dragTargets {
		app.HoverAt("id:editor-scroll", core.Point{X: scrollBounds.Size.Width - 6, Y: curThumbY})
		deltaY := dt.dy - curThumbY
		app.DragAt("id:editor-scroll", core.Point{X: scrollBounds.Size.Width - 6, Y: curThumbY}, core.Point{X: 0, Y: deltaY})
		// Capture IMMEDIATELY right after DragAt returns (NO sleep, NO WaitUntil!)
		saveAndVerify(dt.name, 20.0)
		curThumbY = dt.dy
	}

	// 3. Rapid continuous jumps simulating fast thumb drag (16ms steps), capturing IMMEDIATELY!
	app.Post(func() { catTab.ref.SetScrollOffset(core.Point{Y: 0}) })
	app.Settle()

	jumpFracs := []float64{0.05, 0.10, 0.15, 0.20, 0.30, 0.40, 0.50, 0.65, 0.80, 0.85, 0.96, 0.50}
	var jumpSamples []time.Duration
	for idx, frac := range jumpFracs {
		y := core.Points(float64(maxScrollY) * frac)
		start := time.Now()
		app.Post(func() { catTab.ref.SetScrollOffset(core.Point{Y: y}) })
		time.Sleep(16 * time.Millisecond)
		jumpSamples = append(jumpSamples, time.Since(start))
		switch idx {
		case 3:
			saveAndVerify(fmt.Sprintf("05_rapid_jump_20pct.png"), 20.0)
		case 6:
			saveAndVerify(fmt.Sprintf("06_rapid_jump_50pct.png"), 20.0)
		case 9:
			saveAndVerify(fmt.Sprintf("07_rapid_jump_85pct.png"), 20.0)
		case 10:
			saveAndVerify(fmt.Sprintf("08_rapid_jump_96pct.png"), 20.0)
		case 11:
			saveAndVerify(fmt.Sprintf("09_rapid_jump_back_50pct.png"), 20.0)
		}
	}
	avg, p50, p95, mx := summarizeDurations(jumpSamples)
	t.Logf("MACOS_RAPID_JUMPS steps=%d avg=%v p50=%v p95=%v max=%v", len(jumpSamples), avg, p50, p95, mx)
}
