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

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/resources"
)

func TestRunDebugConfigsParityVisualMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires the native macOS window host")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	createWorkbenchSampleFixture(t, root)
	writeSearchFixture(t, root, "sample-starter/src/main/java/com/example/sample/starter/CliTool.java", `package com.example.sample.starter;

public class CliTool {
    public static void main(String[] args) {
        System.out.println("CLI");
    }
}
`)
	writeSearchFixture(t, root, "scripts/hello.py", "print('hello')\n")

	for _, name := range []string{"Inter.ttf", "JetBrainsMono.ttf", "JetBrainsMono-Italic.ttf", "NativeIDEAMono.ttf"} {
		font, readErr := resources.Fonts.ReadFile("fonts/" + name)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if regErr := nsgotest.RegisterFont(font); regErr != nil {
			t.Fatal(regErr)
		}
	}

	shotDir := os.Getenv("NATIVEIDEA_RUN_CONFIG_PARITY_SHOT_DIR")
	saveShot := func(app *nsgotest.App, filename string) {
		if shotDir == "" {
			return
		}
		if err := os.MkdirAll(shotDir, 0o755); err != nil {
			t.Fatal(err)
		}
		app.Settle()
		app.Advance(120 * time.Millisecond)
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
		w.setProjectTrust(root, true, false)
		return w.view()
	}, nsgotest.Size(1240, 780))

	app.Post(func() {
		w.openProject(root)
	})
	app.WaitFor("id:folder-entries >> text:pom.xml", uiWait)
	app.WaitFor("id:run.configurations >> text:SampleApplication", uiWait)

	// Seed a Go Build and Python config alongside the discovered Spring Boot, Java Application, and Maven configs
	// so we can capture all 7 zh-Hans views cleanly in one real macOS window session.
	app.Post(func() {
		tree := w.project.Get()
		cfgs := w.runConfigs(tree)
		cfgs.Items = append(cfgs.Items,
			goRunConfig{
				ID:     "go:demo",
				Name:   "go run .",
				Custom: true,
				Task:   workspace.GoTask{Kind: workspace.GoRun, Directory: ".", Package: ".", Scope: "package"},
			},
			goRunConfig{
				ID:               "generic:python:demo",
				Name:             "hello.py",
				TypeID:           "python",
				PythonTargetMode: workspace.PythonTargetScript,
				PythonTarget:     "scripts/hello.py",
				WorkingDirectory: ".",
				Custom:           true,
			},
		)
		w.storeRunConfigs(tree, cfgs)
	})
	app.Settle()

	if captureIsBlack(app.Capture()) {
		window := orderWelcomeCaptureWindow(t, 0, "")
		defer orderWelcomeCaptureWindow(t, window, "")
	}

	// Open Run/Debug Configurations dialog -> 01 Spring Boot
	app.Press("id:run.configurations")
	app.Press("id:run-chooser.edit")
	app.WaitFor("id:run-config-dialog", uiWait)
	app.WaitFor("id:run-config.jvm.mainClass", uiWait)
	app.Type("id:run-config.jvm.vmOptions", "-Xmx512m")
	app.Type("id:run-config.jvm.activeProfiles", "dev")
	saveShot(app, "01-spring-boot-zh.png")

	// 02 Java Application
	app.Press(`id:run-config.tree >> role:treeitem "CliTool"`)
	app.WaitFor("id:run-config.jvm.mainClass", uiWait)
	saveShot(app, "02-java-application-zh.png")

	// 03 Maven
	app.Press(`id:run-config.tree >> role:treeitem "Maven test"`)
	app.WaitFor("id:run-config.maven.tasks", uiWait)
	saveShot(app, "03-maven-zh.png")

	// 04 Go Build
	app.Press(`id:run-config.tree >> role:treeitem "go run ."`)
	app.WaitFor("id:run-config.package", uiWait)
	saveShot(app, "04-go-build-zh.png")

	// 05 Python
	app.Press(`id:run-config.tree >> role:treeitem "hello.py"`)
	app.WaitFor("id:run-config.python.target", uiWait)
	saveShot(app, "05-python-zh.png")

	// 06 Add (+) menu open showing configuration types
	app.Press("id:run-config.add")
	app.WaitFor("id:run-config.add.popup", uiWait)
	saveShot(app, "06-add-menu-zh.png")
	app.Key("Escape")
	app.WaitForGone("id:run-config.add.popup", uiWait)

	// 07 Templates (编辑配置模板…)
	app.Press("id:run-config.templates")
	app.WaitFor("id:run-config.templates.list", uiWait)
	app.Press("id:run-config.template.spring-boot")
	app.WaitFor("id:run-config.jvm.activeProfiles", uiWait)
	saveShot(app, "07-templates-zh.png")

	app.Press("id:run-config.cancel")
	app.WaitForGone("id:run-config-dialog", uiWait)
}
