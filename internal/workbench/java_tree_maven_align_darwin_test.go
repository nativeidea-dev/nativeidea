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

	"github.com/nativeidea-dev/nativeidea/resources"
)

func TestJavaTreeAndMavenToolWindowNativeMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires the native macOS window host")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Name the project folder "acmeorg" so the root tree node matches the real multi-module layout.
	projectRoot := filepath.Join(root, "acmeorg")
	createAcmeSpringMavenFixture(t, projectRoot)

	for _, name := range []string{"Inter.ttf", "JetBrainsMono.ttf", "JetBrainsMono-Italic.ttf", "NativeIDEAMono.ttf"} {
		font, readErr := resources.Fonts.ReadFile("fonts/" + name)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if regErr := nsgotest.RegisterFont(font); regErr != nil {
			t.Fatal(regErr)
		}
	}

	shotDir := os.Getenv("NATIVEIDEA_JAVA_TREE_MAVEN_SHOT_DIR")
	saveShot := func(app *nsgotest.App, filename string) {
		if shotDir == "" {
			return
		}
		if err := os.MkdirAll(shotDir, 0o755); err != nil {
			t.Fatal(err)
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
		f, err := os.Create(filepath.Join(shotDir, filename))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
		app.Screenshot(strings.TrimSuffix(filename, ".png"))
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
		return w.view()
	}, nsgotest.Size(1320, 820))

	app.Post(func() {
		w.openProject(projectRoot)
	})
	app.WaitFor("id:folder-entries >> text:acmeorg-bussiness", uiWait)

	if captureIsBlack(app.Capture()) {
		window := orderWelcomeCaptureWindow(t, 0, "")
		defer orderWelcomeCaptureWindow(t, window, "")
	}

	// Open Application.java in editor and expand the full Java/Maven project tree!
	app.Post(func() {
		tree := w.project.Get()
		w.openFile(tree.root, "acmeorg-bussiness/src/main/java/com/acme/baseper/task/Application.java", false)
		dirs := []string{
			"acmeorg-bussiness",
			"acmeorg-bussiness/src",
			"acmeorg-bussiness/src/main",
			"acmeorg-bussiness/src/main/java",
			"acmeorg-bussiness/src/main/java/com",
			"acmeorg-bussiness/src/main/java/com/alibaba",
			"acmeorg-bussiness/src/main/java/com/alibaba/excel",
			"acmeorg-bussiness/src/main/java/com/alibaba/excel/metadata",
			"acmeorg-bussiness/src/main/java/com/acme",
			"acmeorg-bussiness/src/main/java/com/acme/baseper",
			"acmeorg-bussiness/src/main/java/com/acme/baseper/task",
			"acmeorg-bussiness/src/main/resources",
			"acmeorg-bussiness/src/test",
			"acmeorg-bussiness/src/test/java",
			"acmeorg-bussiness/src/test/java/com",
			"acmeorg-bussiness/src/test/java/com/acme",
			"acmeorg-bussiness/src/test/java/com/acme/baseper",
			"acmeorg-bussiness/src/test/java/com/acme/baseper/task",
			"acmeorg-api",
		}
		expanded := []string{"."}
		for _, d := range dirs {
			tree.read(filepath.FromSlash(d))
			expanded = append(expanded, filepath.FromSlash(d)+string(filepath.Separator))
		}
		tree.expanded.Set(expanded)
	})
	app.WaitFor(`id:folder-entries >> role:treeitem "RefreshAuthorityTask"`, uiWait)
	app.WaitFor(`id:folder-entries >> role:treeitem "Application"`, uiWait)
	app.WaitFor(`id:folder-entries >> role:treeitem "acme.baseper.task"`, uiWait)
	app.WaitFor(`id:folder-entries >> role:treeitem "resources" >> nth=0`, uiWait)
	if app.Exists("id:notifications.dismiss") {
		app.Press("id:notifications.dismiss")
	}
	app.Settle()
	app.Advance(200 * time.Millisecond)

	// 1. Expanded Project Tree (Dark)
	saveShot(app, "01-project-tree-dark.png")

	// 2. Expanded Maven Tool Window + Right Stripe Icon (Dark)
	app.WaitFor("id:right-tool-stripe >> id:maven.toggle", uiWait)
	app.Press("id:maven.toggle")
	app.WaitFor("id:maven-tool-window", uiWait)
	app.WaitFor(`id:maven.tree >> role:treeitem "配置文件"`, uiWait)
	app.WaitFor(`id:maven.tree >> role:treeitem "acmeorg"`, uiWait)
	app.WaitFor(`id:maven.tree >> role:treeitem "生命周期" >> nth=0`, uiWait)
	app.WaitFor(`id:maven.tree >> role:treeitem "acmeorg-bussiness"`, uiWait)
	app.Post(func() {
		tree := w.project.Get()
		tree.maven.expanded.Set([]string{
			"mvn:profiles",
			"mvn:project:0",
			"mvn:project:0:lifecycle",
			"mvn:project:0:mod:acmeorg-bussiness",
		})
	})
	app.WaitFor(`id:maven.tree >> role:treeitem "clean" >> nth=0`, uiWait)
	app.WaitFor(`id:maven.tree >> role:treeitem "deploy" >> nth=0`, uiWait)
	app.WaitFor("id:maven.tree >> id:maven.profile.dev", uiWait)
	app.Settle()
	app.Advance(200 * time.Millisecond)
	saveShot(app, "03-maven-tool-window-dark.png")

	// 3. Switch to Light theme and capture BOTH Maven Tool Window + Project Tree!
	app.Post(func() {
		w.setAppearance(islandsLight)
	})
	app.Settle()
	app.Advance(200 * time.Millisecond)
	saveShot(app, "04-maven-tool-window-light.png")

	// Hide Maven pane so Project Tree + right stripe monochrome Maven icon are crystal clear in Light theme too!
	app.Press("id:maven.toggle")
	app.Settle()
	app.Advance(200 * time.Millisecond)
	saveShot(app, "02-project-tree-light.png")
}

func TestJavaProjectRootIconNativeMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires the native macOS window host")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	projectRoot := filepath.Join(root, "acmeorg")
	createAcmeSpringMavenFixture(t, projectRoot)

	for _, name := range []string{"Inter.ttf", "JetBrainsMono.ttf", "JetBrainsMono-Italic.ttf", "NativeIDEAMono.ttf"} {
		font, readErr := resources.Fonts.ReadFile("fonts/" + name)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if regErr := nsgotest.RegisterFont(font); regErr != nil {
			t.Fatal(regErr)
		}
	}

	shotDir := os.Getenv("NATIVEIDEA_JAVA_ROOT_ICON_SHOT_DIR")
	saveShot := func(app *nsgotest.App, filename string) {
		if shotDir == "" {
			return
		}
		if err := os.MkdirAll(shotDir, 0o755); err != nil {
			t.Fatal(err)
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
		f, err := os.Create(filepath.Join(shotDir, filename))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
		app.Screenshot(strings.TrimSuffix(filename, ".png"))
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
		return w.view()
	}, nsgotest.Size(1320, 820))

	app.Post(func() {
		w.openProject(projectRoot)
	})
	app.WaitFor("id:folder-entries >> text:acmeorg-bussiness", uiWait)

	if captureIsBlack(app.Capture()) {
		window := orderWelcomeCaptureWindow(t, 0, "")
		defer orderWelcomeCaptureWindow(t, window, "")
	}

	app.Post(func() {
		tree := w.project.Get()
		w.openFile(tree.root, "acmeorg-bussiness/src/main/java/com/acme/baseper/task/Application.java", false)
		dirs := []string{
			"acmeorg-api",
			"acmeorg-bussiness",
			"acmeorg-bussiness/src",
			"acmeorg-bussiness/src/main",
			"acmeorg-bussiness/src/main/java",
			"acmeorg-bussiness/src/main/java/com",
			"acmeorg-bussiness/src/main/java/com/acme",
			"acmeorg-bussiness/src/main/java/com/acme/baseper",
			"acmeorg-bussiness/src/main/java/com/acme/baseper/task",
			"acmeorg-bussiness/src/main/resources",
			"acmeorg-bussiness/src/test",
			"acmeorg-bussiness/src/test/java",
		}
		expanded := []string{"."}
		for _, d := range dirs {
			tree.read(filepath.FromSlash(d))
			expanded = append(expanded, filepath.FromSlash(d)+string(filepath.Separator))
		}
		tree.expanded.Set(expanded)
	})
	app.WaitFor(`id:folder-entries >> role:treeitem "Application"`, uiWait)
	app.WaitFor(`id:folder-entries >> role:treeitem "acme.baseper.task"`, uiWait)
	app.WaitFor("id:project-breadcrumb-root-icon", uiWait)
	app.WaitFor("id:project-breadcrumb-file-icon", uiWait)
	if app.Exists("id:notifications.dismiss") {
		app.Press("id:notifications.dismiss")
	}
	app.Settle()
	app.Advance(200 * time.Millisecond)

	saveShot(app, "01-java-root-icon-dark.png")

	app.Post(func() {
		w.setAppearance(islandsLight)
	})
	app.Settle()
	app.Advance(200 * time.Millisecond)

	saveShot(app, "02-java-root-icon-light.png")
}
