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

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestEditorGutterBackgroundParityMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}
	outDir := os.Getenv("NATIVEIDEA_GUTTER_AUDIT_DIR")
	saveScreenshots := outDir != ""
	if outDir != "" {
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	makeJava := func(className string, methods int) string {
		var b strings.Builder
		fmt.Fprintf(&b, "package com.example.demo;\n\nimport java.util.List;\n\npublic class %s {\n", className)
		for i := range methods {
			fmt.Fprintf(&b, "    public String handle%d(List<String> items) {\n", i)
			fmt.Fprintf(&b, "        StringBuilder sb = new StringBuilder();\n")
			fmt.Fprintf(&b, "        for (String item : items) {\n")
			fmt.Fprintf(&b, "            sb.append(item).append(%d);\n", i)
			fmt.Fprintf(&b, "        }\n")
			fmt.Fprintf(&b, "        return sb.toString();\n")
			fmt.Fprintf(&b, "    }\n\n")
		}
		b.WriteString("}\n")
		return b.String()
	}

	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.com/gutteraudit\n\ngo 1.24\n")
	writeSearchFixture(t, root, "Short.java", makeJava("Short", 2))
	writeSearchFixture(t, root, "Long400.java", makeJava("Long400", 50))
	writeSearchFixture(t, root, "Long800.java", makeJava("Long800", 100))

	var wb *workbench
	app := startLocalProjectWithWorkbench(t, root, func(w *workbench) { wb = w }, nsgotest.Size(1280, 820))
	app.WaitFor("id:folder-entries >> text:Short.java", uiWait)

	capture := func(name string) image.Image {
		t.Helper()
		app.Settle()
		time.Sleep(220 * time.Millisecond)
		shot := app.Capture()
		if captureIsBlack(shot) {
			win := orderWelcomeCaptureWindow(t, 0, "")
			defer orderWelcomeCaptureWindow(t, win, "")
			app.Settle()
			time.Sleep(150 * time.Millisecond)
			shot = app.Capture()
		}
		if captureIsBlack(shot) {
			t.Fatalf("captured black bitmap for %s", name)
		}
		if saveScreenshots {
			full := filepath.Join(outDir, name+".png")
			f, err := os.Create(full)
			if err != nil {
				t.Fatalf("create %s: %v", full, err)
			}
			if err := png.Encode(f, shot); err != nil {
				_ = f.Close()
				t.Fatalf("encode %s: %v", full, err)
			}
			if err := f.Close(); err != nil {
				t.Fatalf("close %s: %v", full, err)
			}
		}
		return shot
	}

	rgbAt := func(img image.Image, x, y int) [3]uint8 {
		r, g, b, _ := img.At(x, y).RGBA()
		return [3]uint8{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8)}
	}
	hexRGB := func(c [3]uint8) string {
		return fmt.Sprintf("#%02x%02x%02x", c[0], c[1], c[2])
	}
	absDiff := func(a, b uint8) int {
		if a > b {
			return int(a - b)
		}
		return int(b - a)
	}
	assertSameColor := func(label string, got, want [3]uint8) {
		t.Helper()
		if absDiff(got[0], want[0]) > 1 || absDiff(got[1], want[1]) > 1 || absDiff(got[2], want[2]) > 1 {
			t.Fatalf("%s: pixel mismatch got=%s want=%s", label, hexRGB(got), hexRGB(want))
		}
	}

	assertGutterMatchesCanvas := func(label string, gutterSel, textSel string, shot image.Image) {
		t.Helper()
		gb := app.Find(gutterSel).Bounds()
		tb := app.Find(textSel).Bounds()
		imgB := shot.Bounds()
		scaleX := float64(imgB.Dx()) / 1280.0
		scaleY := float64(imgB.Dy()) / 820.0
		// Sample multiple clean non-active vertical bands across the visible viewport.
		canvasX := int((float64(tb.Origin.X) + float64(tb.Size.Width)*0.65) * scaleX)
		gutterLeftX := int((float64(gb.Origin.X) + 6.0) * scaleX)
		gutterRightX := int((float64(gb.Origin.X) + float64(gb.Size.Width) - 8.0) * scaleX)
		edgeX := int((float64(gb.Origin.X) + float64(gb.Size.Width) - 0.5) * scaleX)
		for _, dy := range []float64{180, 320, 480} {
			sampleY := int((float64(gb.Origin.Y) + dy) * scaleY)
			if sampleY >= imgB.Max.Y-20 {
				continue
			}
			gL := rgbAt(shot, gutterLeftX, sampleY)
			gR := rgbAt(shot, gutterRightX, sampleY)
			edge := rgbAt(shot, edgeX, sampleY)
			canvas := rgbAt(shot, canvasX, sampleY)
			t.Logf("[%s] y=%d gutterH=%.1f: gL=%s gR=%s edge=%s canvas=%s",
				label, sampleY, gb.Size.Height, hexRGB(gL), hexRGB(gR), hexRGB(edge), hexRGB(canvas))
			assertSameColor(fmt.Sprintf("%s left gutter vs canvas (y=%d)", label, sampleY), gL, canvas)
			assertSameColor(fmt.Sprintf("%s right gutter vs canvas (y=%d)", label, sampleY), gR, canvas)
		}
	}

	for _, tc := range []struct {
		name string
		look appearanceSetting
	}{
		{"dark", islandsDark},
		{"light", islandsLight},
	} {
		app.Post(func() { wb.setAppearance(tc.look) })
		app.Settle()
		for _, file := range []string{"Short.java", "Long400.java", "Long800.java"} {
			app.DoublePress("id:folder-entries >> text:" + file)
			app.WaitFor("id:editor-text >> text:package com.example.demo", uiWait)
			assertGutterMatchesCanvas(tc.name+" "+file, "id:editor-gutter", "id:editor-text", capture("after-"+tc.name+"-"+file))
		}
	}

	// Verify split editors in Dark and Light both keep gutter == canvas on Long400.java.
	app.DoublePress("id:folder-entries >> text:Long400.java")
	app.WaitFor("id:editor-text >> text:package com.example.demo", uiWait)
	app.Post(func() { wb.splitTab(wb.active.Get(), base.Horizontal, false) })
	app.WaitFor("id:editor-gutter >> nth=1", uiWait)
	for _, tc := range []struct {
		name string
		look appearanceSetting
	}{
		{"split-dark", islandsDark},
		{"split-light", islandsLight},
	} {
		app.Post(func() { wb.setAppearance(tc.look) })
		app.Settle()
		shot := capture("after-" + tc.name)
		assertGutterMatchesCanvas(tc.name+" left", "id:editor-gutter >> nth=0", "id:editor-text >> nth=0", shot)
		assertGutterMatchesCanvas(tc.name+" right", "id:editor-gutter >> nth=1", "id:editor-text >> nth=1", shot)
	}
}
