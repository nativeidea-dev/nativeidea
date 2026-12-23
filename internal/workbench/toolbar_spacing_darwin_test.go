//go:build darwin

package workbench

import (
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/resources"
)

func scaleImageNearest(src image.Image, factor int) *image.RGBA {
	sb := src.Bounds()
	w, h := sb.Dx(), sb.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, w*factor, h*factor))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := src.At(sb.Min.X+x, sb.Min.Y+y)
			for dy := 0; dy < factor; dy++ {
				for dx := 0; dx < factor; dx++ {
					dst.Set(x*factor+dx, y*factor+dy, c)
				}
			}
		}
	}
	return dst
}

func cropSubImage(src image.Image, r image.Rectangle) *image.RGBA {
	r = r.Intersect(src.Bounds())
	dst := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(dst, dst.Bounds(), src, r.Min, draw.Src)
	return dst
}

func TestToolbarSpacingCleanupNativeMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires the native macOS window host")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	projectRoot := filepath.Join(root, "djeasyorder")
	createSpringBootIconsFixture(t, projectRoot, false)

	for _, name := range []string{"Inter.ttf", "JetBrainsMono.ttf", "JetBrainsMono-Italic.ttf", "NativeIDEAMono.ttf"} {
		font, readErr := resources.Fonts.ReadFile("fonts/" + name)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if regErr := nsgotest.RegisterFont(font); regErr != nil {
			t.Fatal(regErr)
		}
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("zh-Hans")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		w.setProjectCompactFolders(true)
		w.setProjectTrust(projectRoot, true, false)
		p := normalizeInlayHintPreferences(w.inlayHintPreferences.Get())
		p.CodeVisionAuthor = false
		_ = w.inlayHintPreferences.Set(p)
		return w.view()
	}, nsgotest.Size(1340, 820))

	app.Post(func() {
		w.openProject(projectRoot)
	})
	app.WaitFor("id:folder-entries >> text:pom.xml", uiWait)
	app.WaitFor("id:run.configurations >> text:DjeasyorderApplication", uiWait)
	app.WaitFor("id:appearance.menu", uiWait)

	if captureIsBlack(app.Capture()) {
		window := orderWelcomeCaptureWindow(t, 0, "")
		defer orderWelcomeCaptureWindow(t, window, "")
	}

	app.Post(func() {
		w.openFile(w.project.Get().root, "src/main/java/com/example/DjeasyorderApplication.java", false)
	})
	app.WaitFor(`role:tab "DjeasyorderApplication.java"`, uiWait)

	for app.Exists("id:notifications.dismiss >> nth=0") {
		app.Press("id:notifications.dismiss >> nth=0")
		app.Settle()
	}
	app.Settle()

	assertRightToolbarGeometry(t, app, toolbarButtonSize, toolbarIconSize, toolbarConfigGap, toolbarItemGap, "macos-dark")

	capture := func(label string) image.Image {
		img := app.Capture()
		if captureIsBlack(img) {
			t.Fatalf("captured black bitmap for %s", label)
		}
		return img
	}

	darkImg := capture("dark")

	app.Post(func() {
		w.setAppearance(islandsLight)
	})
	app.Settle()
	assertRightToolbarGeometry(t, app, toolbarButtonSize, toolbarIconSize, toolbarConfigGap, toolbarItemGap, "macos-light")
	lightImg := capture("light")

	shotDir := os.Getenv("NATIVEIDEA_TOOLBAR_SHOT_DIR")
	if shotDir == "" {
		return
	}
	if err := os.MkdirAll(shotDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writePNG := func(name string, img image.Image) {
		f, err := os.Create(filepath.Join(shotDir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
	}

	writePNG("01-toolbar-dark-full.png", darkImg)
	writePNG("02-toolbar-light-full.png", lightImg)

	// Build a crisp 3x zoomed comparison crop of the top-right toolbar + Notifications button below in Dark & Light.
	scaleX := float64(darkImg.Bounds().Dx()) / 1340.0
	scaleY := float64(darkImg.Bounds().Dy()) / 820.0
	selectB := app.Find("id:run.configurations").Bounds()
	cropLeft := max(0, int((float64(selectB.Origin.X)-36)*scaleX))
	cropRight := darkImg.Bounds().Dx()
	cropHeight := min(darkImg.Bounds().Dy(), int(86*scaleY))
	cropRect := image.Rect(cropLeft, 0, cropRight, cropHeight)

	darkCrop := scaleImageNearest(cropSubImage(darkImg, cropRect), 3)
	lightCrop := scaleImageNearest(cropSubImage(lightImg, cropRect), 3)

	gapPx := 16
	compW := max(darkCrop.Bounds().Dx(), lightCrop.Bounds().Dx())
	compH := darkCrop.Bounds().Dy() + gapPx + lightCrop.Bounds().Dy()
	comp := image.NewRGBA(image.Rect(0, 0, compW, compH))
	draw.Draw(comp, comp.Bounds(), &image.Uniform{C: color.RGBA{R: 128, G: 128, B: 128, A: 255}}, image.Point{}, draw.Src)
	draw.Draw(comp, darkCrop.Bounds(), darkCrop, image.Point{}, draw.Src)
	draw.Draw(comp, lightCrop.Bounds().Add(image.Pt(0, darkCrop.Bounds().Dy()+gapPx)), lightCrop, image.Point{}, draw.Src)
	writePNG("03-toolbar-closeup-comparison.png", comp)
}
