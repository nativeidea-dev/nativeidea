//go:build darwin

package workbench

import (
	"image"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/resources"
)

func TestSpringBootIdeaIconsNativeMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires the native macOS window host")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	projectRoot := filepath.Join(root, "djeasyorder")
	createSpringBootIconsFixture(t, projectRoot, true)

	for _, name := range []string{"Inter.ttf", "JetBrainsMono.ttf", "JetBrainsMono-Italic.ttf", "NativeIDEAMono.ttf"} {
		font, readErr := resources.Fonts.ReadFile("fonts/" + name)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if regErr := nsgotest.RegisterFont(font); regErr != nil {
			t.Fatal(regErr)
		}
	}

	shotDir := os.Getenv("NATIVEIDEA_SPRING_ICONS_SHOT_DIR")
	saveShot := func(app *nsgotest.App, filename string, withOverlays bool) image.Image {
		if withOverlays {
			if shotDir == "" {
				app.Screenshot(strings.TrimSuffix(filename, ".png"))
				return nil
			}
			if err := os.MkdirAll(shotDir, 0o755); err != nil {
				t.Fatal(err)
			}
			title := windowTitleContaining(t, "djeasyorder")
			if title == "" {
				title = windowTitleContaining(t, "")
			}
			outPath := filepath.Join(shotDir, filename)
			captureWindowWithOverlaysPNG(t, title, outPath)
			app.Screenshot(strings.TrimSuffix(filename, ".png"))
			f, err := os.Open(outPath)
			if err != nil {
				return nil
			}
			defer f.Close()
			img, _ := png.Decode(f)
			return img
		}
		img := app.Capture()
		if captureIsBlack(img) {
			window := orderWelcomeCaptureWindow(t, 0, "")
			defer orderWelcomeCaptureWindow(t, window, "")
			img = app.Capture()
		}
		if captureIsBlack(img) {
			t.Fatalf("captured black bitmap for %s", filename)
		}
		if shotDir != "" {
			if err := os.MkdirAll(shotDir, 0o755); err != nil {
				t.Fatal(err)
			}
			f, err := os.Create(filepath.Join(shotDir, filename))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, img); err != nil {
				t.Fatal(err)
			}
		}
		app.Screenshot(strings.TrimSuffix(filename, ".png"))
		return img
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

	if captureIsBlack(app.Capture()) {
		window := orderWelcomeCaptureWindow(t, 0, "")
		defer orderWelcomeCaptureWindow(t, window, "")
	}

	// Expand Project Tree to show DjeasyorderApplication, OrderService, application.properties, application.yml, application-dev.yml, bootstrap.yml.
	app.Post(func() {
		tree := w.project.Get()
		dirs := []string{
			"src",
			"src/main",
			"src/main/java",
			"src/main/java/com",
			"src/main/java/com/example",
			"src/main/resources",
			"src/main/resources/aliyun",
		}
		expanded := []string{"."}
		for _, d := range dirs {
			tree.read(filepath.FromSlash(d))
			expanded = append(expanded, filepath.FromSlash(d)+string(filepath.Separator))
		}
		tree.expanded.Set(expanded)
	})
	app.WaitFor(`id:folder-entries >> role:treeitem "DjeasyorderApplication"`, uiWait)
	app.WaitFor(`id:folder-entries >> role:treeitem "application.yml"`, uiWait)

	// Open representative files in Editor Tabs.
	tabFiles := []string{
		"src/main/resources/aliyun/application.properties",
		"src/main/resources/application.yml",
		"src/main/java/com/example/OrderService.java",
		"src/main/java/com/example/DjeasyorderApplication.java",
	}
	for _, p := range tabFiles {
		path := p
		app.Post(func() {
			w.openFile(w.project.Get().root, path, false)
		})
		app.WaitFor(`role:tab "`+filepath.Base(path)+`"`, uiWait)
	}

	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() bool {
			return w.semanticFileIcon("src/main/java/com/example/DjeasyorderApplication.java") == icons.SpringBootApplication &&
				w.semanticFileIcon("src/main/resources/aliyun/application.properties") == icons.SpringBoot &&
				w.semanticFileIcon("src/main/resources/application.yml") == icons.SpringBoot &&
				w.semanticFileIcon("src/main/java/com/example/OrderService.java") == icons.Class
		})
	})

	for app.Exists("id:notifications.dismiss >> nth=0") {
		app.Press("id:notifications.dismiss >> nth=0")
		app.Settle()
	}
	app.Settle()

	// Open top-right Run Configuration dropdown to show Spring Boot icon in toolbar pill + dropdown simultaneously.
	app.Press("id:run.configurations")
	app.WaitFor("id:run-chooser", uiWait)
	app.WaitFor(`id:run-chooser >> role:option "DjeasyorderApplication"`, uiWait)
	app.Settle()

	// Shot 1: Islands Dark (Project Tree + Editor Tabs + Breadcrumbs + Run Config toolbar & dropdown).
	saveShot(app, "01-spring-boot-icons-dark.png", true)

	// Close dropdown cleanly BEFORE switching theme.
	app.Press("id:run.configurations")
	app.WaitForGone("id:run-chooser", uiWait)
	app.Settle()

	// Switch to Islands Light, then re-open dropdown for Shot 2.
	app.Post(func() {
		w.setAppearance(islandsLight)
	})
	app.Settle()
	app.Press("id:run.configurations")
	app.WaitFor("id:run-chooser", uiWait)
	app.WaitFor(`id:run-chooser >> role:option "DjeasyorderApplication"`, uiWait)
	app.Settle()

	// Shot 2: Islands Light (Project Tree + Editor Tabs + Breadcrumbs + Run Config toolbar & dropdown).
	saveShot(app, "02-spring-boot-icons-light.png", true)

	// Close dropdown cleanly BEFORE switching back to Dark and opening Commit panel.
	app.Press("id:run.configurations")
	app.WaitForGone("id:run-chooser", uiWait)
	app.Settle()

	app.Post(func() {
		w.setAppearance(islandsDark)
	})
	app.Settle()

	app.Press("id:commit.toggle")
	app.WaitFor("id:commit-changes >> text:application.properties", uiWait)
	app.WaitFor("id:commit-changes >> text:DjeasyorderApplication.java", uiWait)
	app.Settle()
	commitImg := saveShot(app, "03-spring-boot-commit-dark.png", false)

	// Render a dedicated zoomed 4x/8x SVG closeup panel in Dark & Light and stitch with Commit panel into 03-spring-boot-commit-and-closeup.png.
	if shotDir != "" && commitImg != nil {
		previewApp := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			tile := func(bg core.Color, fg core.Color, dark bool, title string) core.Node {
				rowOf := func(name icons.Name, label string) core.Node {
					return core.View{
						Style: row.Merge(core.Style{Gap: 16}),
						Children: []core.Node{
							core.Text{Content: label, Style: core.Style{Width: core.Pt(190), Color: fg, FontSize: 13}},
							core.Icon{SVG: name.SVG(dark, 16), Style: core.Style{Width: core.Pt(16), Height: core.Pt(16)}},
							core.Icon{SVG: name.SVG(dark, 16), Style: core.Style{Width: core.Pt(32), Height: core.Pt(32)}},
							core.Icon{SVG: name.SVG(dark, 16), Style: core.Style{Width: core.Pt(64), Height: core.Pt(64)}},
							core.Icon{SVG: name.SVG(dark, 16), Style: core.Style{Width: core.Pt(96), Height: core.Pt(96)}},
						},
					}
				}
				return core.View{
					Style: core.Style{Background: bg, Padding: core.All(14), Gap: 10, CornerRadius: 10, FlexGrow: 1},
					Children: []core.Node{
						core.Text{Content: title, Style: core.Style{Color: fg, FontSize: 13}},
						rowOf(icons.SpringBoot, "SpringBoot (16 / 32 / 64 / 96)"),
						rowOf(icons.SpringBootApplication, "SpringBootApp (16 / 32 / 64 / 96)"),
					},
				}
			}
			return core.View{
				Style: core.Style{Gap: 10, Padding: core.All(12), Background: core.RGB(0x1E1F22)},
				Children: []core.Node{
					tile(core.RGB(0x2B2D30), core.RGB(0xDFE1E5), true, "Islands Dark (Surface #2B2D30)"),
					tile(core.RGB(0x2E436E), core.RGB(0xFFFFFF), true, "Islands Dark Selection (#2E436E)"),
					tile(core.RGB(0xF7F8FA), core.RGB(0x1E1F22), false, "Islands Light (Surface #F7F8FA)"),
				},
			}
		}, nsgotest.Size(640, 820))
		previewApp.Settle()
		closeupImg := previewApp.Capture()
		if !captureIsBlack(closeupImg) {
			cb := commitImg.Bounds()
			zb := closeupImg.Bounds()
			h := max(cb.Dy(), zb.Dy())
			stitched := image.NewRGBA(image.Rect(0, 0, cb.Dx()+zb.Dx(), h))
			draw.Draw(stitched, image.Rect(0, 0, cb.Dx(), cb.Dy()), commitImg, cb.Min, draw.Src)
			draw.Draw(stitched, image.Rect(cb.Dx(), 0, cb.Dx()+zb.Dx(), zb.Dy()), closeupImg, zb.Min, draw.Src)
			f, err := os.Create(filepath.Join(shotDir, "03-spring-boot-commit-and-closeup.png"))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(f, stitched); err != nil {
				f.Close()
				t.Fatal(err)
			}
			f.Close()
			_ = os.Remove(filepath.Join(shotDir, "03-spring-boot-commit-dark.png"))
		}
	}
}
