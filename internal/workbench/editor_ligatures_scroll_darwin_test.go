//go:build darwin

package workbench

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime/pprof"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func saveTestPNG(t *testing.T, path string, img image.Image) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func countDifferingPixels(a, b image.Image, rect image.Rectangle) int {
	ab, bb := a.Bounds(), b.Bounds()
	r := rect.Intersect(ab).Intersect(bb)
	diff := 0
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			r1, g1, b1, _ := a.At(x, y).RGBA()
			r2, g2, b2, _ := b.At(x, y).RGBA()
			dr := int(r1>>8) - int(r2>>8)
			dg := int(g1>>8) - int(g2>>8)
			db := int(b1>>8) - int(b2>>8)
			if dr < 0 {
				dr = -dr
			}
			if dg < 0 {
				dg = -dg
			}
			if db < 0 {
				db = -db
			}
			if dr+dg+db >= 24 {
				diff++
			}
		}
	}
	return diff
}

func TestEditorLigaturesMacOSRendering(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}
	outDir := os.Getenv("NATIVEIDEA_LIGATURES_VERIFY_DIR")
	if outDir == "" {
		outDir = t.TempDir()
	}

	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.com/ligatures\n\ngo 1.24\n")
	src := strings.Join([]string{
		"package main",
		"",
		"type Tab struct { PinnedTabName *string }",
		"",
		"func check(t *Tab, a, b int) bool {",
		"\tif t.PinnedTabName != nil {",
		"\t\treturn a <= b && a >= 0 && a != b && a == b",
		"\t}",
		"\t// Ligature check: != == === <= >= -> => := !== <!--",
		"\treturn false",
		"}",
	}, "\n") + "\n"
	writeSearchFixture(t, root, "ligatures.go", src)

	var wb *workbench
	winSize := core.Size{Width: 1120, Height: 640}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		registerWorkbenchFonts(cx)
		w := newWorkbench(cx)
		wb = w
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Size(winSize.Width, winSize.Height), nsgotest.PendingAlerts())
	app.WaitFor("id:folder-entries >> text:ligatures.go", uiWait)
	app.Post(func() { wb.appearance.Set(islandsDark) })
	app.Settle()

	app.DoublePress("id:folder-entries >> text:ligatures.go")
	app.WaitFor("id:editor-text >> text:PinnedTabName >> nth=0", uiWait)
	app.Settle()

	firstShot := app.Capture()
	if captureIsBlack(firstShot) {
		win := orderWelcomeCaptureWindow(t, 0, "")
		defer orderWelcomeCaptureWindow(t, win, "")
		app.Settle()
		time.Sleep(150 * time.Millisecond)
	}

	// Verify both bundled JetBrains Mono and (when installed) Fira Code toggle
	// rendered glyph pixels between Ligatures=false (!=) and Ligatures=true (≠).
	families := []string{"JetBrains Mono"}
	home, _ := os.UserHomeDir()
	if _, err := os.Stat(filepath.Join(home, "Library", "Fonts", "FiraCode-Regular.ttf")); err == nil {
		families = append(families, "Fira Code")
	}

	scrollBounds := app.Find("id:editor-scroll").Bounds()
	for _, fam := range families {
		tag := strings.ToLower(strings.ReplaceAll(fam, " ", "_"))

		app.Post(func() {
			_ = wb.editorFonts.Update(func(s editorFontSettings) editorFontSettings {
				s.Global.Family = fam
				s.Global.Size = 18
				s.Global.LineHeight = 28
				s.Global.Ligatures = false
				return s
			})
			wb.refreshEditorTabs(func(b *buffer) bool { return b.input == nil && b.image == nil && b.hex == nil })
		})
		app.Settle()
		time.Sleep(80 * time.Millisecond)
		offImg := app.Capture()
		if captureIsBlack(offImg) {
			t.Fatalf("%s ligatures=false captured black image", fam)
		}
		saveTestPNG(t, filepath.Join(outDir, fmt.Sprintf("ligatures_%s_off.png", tag)), offImg)

		// Toggle Ligatures ON live (no tab refresh) to prove reactive FontFeatures update.
		app.Post(func() {
			_ = wb.editorFonts.Update(func(s editorFontSettings) editorFontSettings {
				s.Global.Ligatures = true
				return s
			})
		})
		app.Settle()
		time.Sleep(80 * time.Millisecond)
		onImg := app.Capture()
		if captureIsBlack(onImg) {
			t.Fatalf("%s ligatures=true captured black image", fam)
		}
		saveTestPNG(t, filepath.Join(outDir, fmt.Sprintf("ligatures_%s_on.png", tag)), onImg)

		// Compare editor region pixels: enabling ligatures must visibly change != -> ≠.
		b := offImg.Bounds()
		scaleX := float64(b.Dx()) / float64(winSize.Width)
		scaleY := float64(b.Dy()) / float64(winSize.Height)
		editorRect := image.Rect(
			b.Min.X+int(float64(scrollBounds.Origin.X+60)*scaleX),
			b.Min.Y+int(float64(scrollBounds.Origin.Y)*scaleY),
			b.Min.X+int(float64(scrollBounds.Origin.X+scrollBounds.Size.Width-20)*scaleX),
			b.Min.Y+int(float64(scrollBounds.Origin.Y+scrollBounds.Size.Height)*scaleY),
		)
		changed := countDifferingPixels(offImg, onImg, editorRect)
		t.Logf("MACOS_LIGATURES family=%q changedPixels(off_vs_on)=%d", fam, changed)
		if changed < 40 {
			t.Errorf("family=%q: toggling Ligatures false->true changed only %d pixels in editor area (want >= 40)", fam, changed)
		}

		// Toggle back OFF live and verify pixels match the original OFF rendering.
		app.Post(func() {
			_ = wb.editorFonts.Update(func(s editorFontSettings) editorFontSettings {
				s.Global.Ligatures = false
				return s
			})
		})
		app.Settle()
		time.Sleep(80 * time.Millisecond)
		offAgain := app.Capture()
		diffOff := countDifferingPixels(offImg, offAgain, editorRect)
		t.Logf("MACOS_LIGATURES family=%q diffPixels(off_vs_offAgain)=%d", fam, diffOff)
		if diffOff > changed/2 {
			t.Errorf("family=%q: toggling Ligatures back OFF left %d differing pixels vs original OFF", fam, diffOff)
		}
	}
}

func TestCatalogGenMacOSRoundTripTiming(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}
	root, files := setupCatalogGenFixture(t)
	var wb *workbench
	winSize := core.Size{Width: 1280, Height: 820}
	app := startLocalProjectWithWorkbench(t, root, func(w *workbench) { wb = w }, nsgotest.Size(winSize.Width, winSize.Height), nsgotest.Measure())
	app.WaitFor("id:folder-entries >> text:DESIGN.md", uiWait)
	app.Post(func() { wb.appearance.Set(islandsDark) })
	app.Settle()

	var catTab *buffer
	for _, rel := range files {
		if filepath.Base(rel) != "catalog_gen.go" {
			continue
		}
		path := rel
		app.Post(func() { wb.openFile(wb.project.Get().root, path, false) })
		app.WaitUntil(15*time.Second, func() bool {
			var matched bool
			readOnEngine(app, func() {
				b := wb.active.Get()
				if b != nil && filepath.ToSlash(b.path.Get()) == path {
					catTab = b
					matched = true
				}
			})
			return matched
		})
		app.Settle()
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

	// Record real macOS CPU profile (Go engine + AppKit/CoreText main thread)
	// during continuous scrollbar thumb drag + rapid scroll jumps when requested.
	var profFile *os.File
	if profPath := os.Getenv("MACOS_THUMB_CPUPROFILE"); profPath != "" {
		f, err := os.Create(profPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := pprof.StartCPUProfile(f); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		profFile = f
	}

	// Real macOS continuous scrollbar thumb drag across 10 segments (down and up).
	app.Scroll("id:editor-scroll", 40)
	app.HoverAt("id:editor-scroll", core.Point{X: scrollBounds.Size.Width - 6, Y: 16})
	time.Sleep(40 * time.Millisecond)
	trackH := scrollBounds.Size.Height - 24
	curY := core.Points(14)
	var dragDurs []time.Duration
	for _, pct := range []float64{0.10, 0.22, 0.36, 0.50, 0.66, 0.80, 0.94, 0.72, 0.45, 0.18} {
		targetY := trackH * core.Points(pct)
		app.HoverAt("id:editor-scroll", core.Point{X: scrollBounds.Size.Width - 6, Y: curY})
		start := time.Now()
		app.DragAt("id:editor-scroll", core.Point{X: scrollBounds.Size.Width - 6, Y: curY}, core.Point{X: 0, Y: targetY - curY})
		dragDurs = append(dragDurs, time.Since(start))
		curY = targetY
	}
	dAvg, dP50, dP95, dMax := summarizeDurations(dragDurs)
	t.Logf("MACOS_MEASURE_THUMB_DRAG segments=%d avg=%v p50=%v p95=%v max=%v", len(dragDurs), dAvg, dP50, dP95, dMax)

	// Measure rapid SetScrollOffset sweeps under Measure() (no checkCommit).
	fracs := []float64{0.05, 0.12, 0.20, 0.30, 0.42, 0.55, 0.68, 0.80, 0.90, 0.96, 0.70, 0.40, 0.15}
	var jumpDurs []time.Duration
	for _, frac := range fracs {
		y := core.Points(float64(maxScrollY) * frac)
		start := time.Now()
		app.Post(func() { catTab.ref.SetScrollOffset(core.Point{Y: y}) })
		app.WaitUntil(5*time.Second, func() bool {
			got := catTab.ref.ScrollOffset().Y
			diff := got - y
			if diff < 0 {
				diff = -diff
			}
			return diff < 60
		})
		jumpDurs = append(jumpDurs, time.Since(start))
	}
	if profFile != nil {
		pprof.StopCPUProfile()
		_ = profFile.Close()
	}
	jAvg, jP50, jP95, jMax := summarizeDurations(jumpDurs)
	t.Logf("MACOS_MEASURE_JUMPS steps=%d avg=%v p50=%v p95=%v max=%v", len(jumpDurs), jAvg, jP50, jP95, jMax)
}

func TestFiraCodeSyntheticObliqueItalicMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}
	home, _ := os.UserHomeDir()
	if _, err := os.Stat(filepath.Join(home, "Library", "Fonts", "FiraCode-Regular.ttf")); err != nil {
		t.Skip("Fira Code font not installed in ~/Library/Fonts")
	}
	outDir := os.Getenv("NATIVEIDEA_FIRA_ITALIC_VERIFY_DIR")
	if outDir == "" {
		outDir = t.TempDir()
	}

	root, files := setupCatalogGenFixture(t)
	var wb *workbench
	winSize := core.Size{Width: 1200, Height: 760}
	app := startLocalProjectWithWorkbench(t, root, func(w *workbench) { wb = w }, nsgotest.Size(winSize.Width, winSize.Height))
	app.WaitFor("id:folder-entries >> text:DESIGN.md", uiWait)
	app.Post(func() { wb.appearance.Set(islandsDark) })
	app.Settle()

	for _, rel := range files {
		if filepath.Base(rel) != "catalog_gen.go" {
			continue
		}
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

	firstShot := app.Capture()
	if captureIsBlack(firstShot) {
		win := orderWelcomeCaptureWindow(t, 0, "")
		defer orderWelcomeCaptureWindow(t, win, "")
		app.Settle()
		time.Sleep(150 * time.Millisecond)
	}

	// Render locales/catalog_gen.go lines 1-25 with Fira Code (Ligatures=false).
	app.Post(func() {
		_ = wb.editorFonts.Update(func(s editorFontSettings) editorFontSettings {
			s.Global.Family = "Fira Code"
			s.Global.Size = 16
			s.Global.LineHeight = 26
			s.Global.Ligatures = false
			return s
		})
	})
	app.Settle()
	time.Sleep(100 * time.Millisecond)

	// Confirm GoLand syntax assigns Font.Italic to `const Source = "en"` and doc comments.
	if st := app.SpanStyle("id:editor-text >> text:Source >> nth=1"); !st.Font.Italic {
		t.Fatalf("const Source SpanStyle.Font.Italic = false, want true")
	}
	if st := app.SpanStyle("id:editor-text >> text:Source is the language >> nth=0"); !st.Font.Italic {
		t.Fatalf("doc comment SpanStyle.Font.Italic = false, want true")
	}

	noLigImg := app.Capture()
	if captureIsBlack(noLigImg) {
		t.Fatal("Fira Code ligatures=false captured black image")
	}
	saveTestPNG(t, filepath.Join(outDir, "02-fira-code-italic-noligatures.png"), noLigImg)

	// Toggle Ligatures=true live and capture 03-fira-code-italic-ligatures.png.
	app.Post(func() {
		_ = wb.editorFonts.Update(func(s editorFontSettings) editorFontSettings {
			s.Global.Ligatures = true
			return s
		})
	})
	app.Settle()
	time.Sleep(100 * time.Millisecond)

	ligImg := app.Capture()
	if captureIsBlack(ligImg) {
		t.Fatal("Fira Code ligatures=true captured black image")
	}
	saveTestPNG(t, filepath.Join(outDir, "03-fira-code-italic-ligatures.png"), ligImg)

	// Prove synthetic oblique (#4104) actually slants Fira Code glyphs vs upright:
	// compare a single-line Fira Code FontStyleNormal vs FontStyleItalic window on macOS.
	probeSize := core.Size{Width: 420, Height: 120}
	var setItalic func(bool)
	probeApp := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		italic := core.NewSignal(cx, false)
		setItalic = italic.Set
		return core.View{
			Style: core.Style{Width: core.Pt(probeSize.Width), Height: core.Pt(probeSize.Height), Background: core.RGB(0x191a1c), Padding: core.All(16)},
			Children: []core.Node{
				core.Text{
					Content: "const Source = \"en\" // oblique check",
					StyleFunc: func() core.Style {
						fs := core.FontStyleNormal
						if italic.Get() {
							fs = core.FontStyleItalic
						}
						return core.Style{
							FontFamily: "Fira Code",
							FontSize:   20,
							LineHeight: 28,
							FontStyle:  fs,
							Color:      core.RGB(0xc77dbb),
						}
					},
				},
			},
		}
	}, nsgotest.Size(probeSize.Width, probeSize.Height))
	probeApp.Settle()
	uprightShot := probeApp.Capture()
	if captureIsBlack(uprightShot) {
		win := orderWelcomeCaptureWindow(t, 0, "")
		defer orderWelcomeCaptureWindow(t, win, "")
		probeApp.Settle()
		time.Sleep(100 * time.Millisecond)
		uprightShot = probeApp.Capture()
	}
	probeApp.Post(func() { setItalic(true) })
	probeApp.Settle()
	time.Sleep(60 * time.Millisecond)
	italicShot := probeApp.Capture()

	diff := countDifferingPixels(uprightShot, italicShot, uprightShot.Bounds())
	t.Logf("MACOS_FIRA_CODE_SYNTHETIC_OBLIQUE diffPixels(normal_vs_italic)=%d", diff)
	if diff < 500 {
		t.Errorf("Fira Code FontStyleNormal vs FontStyleItalic differed by only %d pixels (want >= 500 for real synthetic oblique slant)", diff)
	}
}
