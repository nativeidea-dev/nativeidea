//go:build darwin

package workbench

import (
	"context"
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

func TestJavaRunConfigsAndChineseConsoleNativeMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires the native macOS window host")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	createWorkbenchSampleFixture(t, root)
	writeSearchFixture(t, root, "sample-common/src/main/java/org/springframework/boot/autoconfigure/SpringBootApplication.java",
		"package org.springframework.boot.autoconfigure;\nimport java.lang.annotation.*;\n@Retention(RetentionPolicy.RUNTIME)\npublic @interface SpringBootApplication {}\n")
	writeSearchFixture(t, root, "sample-common/src/main/java/org/springframework/boot/SpringApplication.java",
		"package org.springframework.boot;\npublic class SpringApplication {\n  public static void run(Class<?> cls, String[] args) {\n    System.out.println(\"Spring Boot 应用启动成功: \" + cls.getName());\n  }\n}\n")

	for _, name := range []string{"Inter.ttf", "JetBrainsMono.ttf", "JetBrainsMono-Italic.ttf", "NativeIDEAMono.ttf"} {
		font, readErr := resources.Fonts.ReadFile("fonts/" + name)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if regErr := nsgotest.RegisterFont(font); regErr != nil {
			t.Fatal(regErr)
		}
	}

	shotDir := os.Getenv("NATIVEIDEA_JAVA_RUN_SHOT_DIR")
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
		w.setProjectTrust(root, true, false)
		return w.view()
	}, nsgotest.Size(1240, 780))

	app.Post(func() {
		w.openProject(root)
	})
	app.WaitFor("id:folder-entries >> text:pom.xml", uiWait)
	app.WaitFor("id:run.configurations >> text:SampleApplication", uiWait)

	// Bring window forward once so captures render overlays cleanly without focus churn.
	if captureIsBlack(app.Capture()) {
		window := orderWelcomeCaptureWindow(t, 0, "")
		defer orderWelcomeCaptureWindow(t, window, "")
	}

	// Open SampleApplication.java in editor so the workspace mirrors the user's real session.
	app.Post(func() {
		w.openFile(w.project.Get().root, "sample-starter/src/main/java/com/example/sample/starter/SampleApplication.java", false)
	})
	app.WaitFor("id:editor-text >> text:public class SampleApplication", uiWait)
	app.Advance(250 * time.Millisecond)

	// 1. Open top Run Configuration dropdown and verify Spring Boot + Maven with ZERO Go Build.
	app.Press("id:run.configurations")
	app.WaitFor("id:run-chooser", uiWait)
	app.WaitFor("id:run-chooser >> text:Spring Boot", uiWait)
	app.WaitFor(`id:run-chooser >> role:option "SampleApplication"`, uiWait)
	if app.Exists("id:run-chooser >> text:Go 构建") || app.Exists(`id:run-chooser >> role:option "go run ."`) {
		t.Fatal("macOS dropdown unexpectedly displayed Go 构建 / go run .")
	}
	app.Settle()
	app.Advance(100 * time.Millisecond)
	saveShot(app, "01-java-toolbar-dropdown.png")

	// 1b. Open Edit Configurations dialog to verify Spring Boot & Maven groups visually too.
	app.Press("id:run-chooser.edit")
	app.WaitFor("id:run-config-dialog", uiWait)
	app.WaitFor(`id:run-config.tree >> role:treeitem "Spring Boot"`, uiWait)
	app.Settle()
	app.Advance(100 * time.Millisecond)
	saveShot(app, "03-edit-configurations-dialog.png")
	app.Press("id:run-config.cancel")
	app.WaitForGone("id:run-config-dialog", uiWait)

	// 2. Run a simulated Windows GBK-decoded Chinese error + multi-module Maven run log in the Run console
	//    and verify crisp Chinese rendering with zero U+FFFD mojibake!
	const chineseDiag = "D:\\git\\sample\\sample-starter\\src\\main\\java\\com\\sample\\starter\\SampleApplication.java:3: 错误: 程序包com.example.sample.common.kafka不存在\r\n"
	gbkRaw, encErr := workspace.DecodeConsoleOutput([]byte{}, "UTF-8")
	_ = gbkRaw
	_ = encErr
	app.Post(func() {
		tree := w.project.Get()
		cfg := w.selectedRunConfig(tree)
		w.startExecutionTask(tree, cfg, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			emit(workspace.GoEvent{
				Action: "command",
				Stream: workspace.GoSystem,
				Output: "mvn -pl sample-starter -am compile dependency:build-classpath -Dmdep.outputFile=target/nativeidea-runtime-cp.txt -DincludeScope=runtime\n",
			})
			// Decode simulated Windows CP936 GBK bytes through ConsoleStreamDecoderWithFallback!
			var decoded strings.Builder
			dec := workspace.NewConsoleStreamDecoderWithFallback("UTF-8", "GB18030", func(s string) {
				decoded.WriteString(s)
				emit(workspace.GoEvent{Action: "output", Stream: workspace.GoStderr, Output: s})
			})
			// Raw GBK bytes for: "错误: 程序包com.example.sample.common.kafka不存在\r\n"
			gbkErrorLine := []byte{
				'D', ':', '\\', 'g', 'i', 't', '\\', 's', 'a', 'm', 'p', 'l', 'e', '\\',
				'S', 'a', 'm', 'p', 'l', 'e', 'A', 'p', 'p', 'l', 'i', 'c', 'a', 't', 'i', 'o', 'n', '.', 'j', 'a', 'v', 'a', ':', '3', ':', ' ',
				0xb4, 0xed, 0xce, 0xf3, ':', ' ', // 错误:
				0xb3, 0xcc, 0xd0, 0xf2, 0xb0, 0xfc, // 程序包
				'c', 'o', 'm', '.', 'e', 'x', 'a', 'm', 'p', 'l', 'e', '.', 's', 'a', 'm', 'p', 'l', 'e', '.', 'c', 'o', 'm', 'm', 'o', 'n', '.', 'k', 'a', 'f', 'k', 'a',
				0xb2, 0xbb, 0xb4, 0xe6, 0xd4, 0xda, '\r', '\n', // 不存在
			}
			for i := 0; i < len(gbkErrorLine); i += 7 {
				end := min(i+7, len(gbkErrorLine))
				_, _ = dec.Write(gbkErrorLine[i:end])
			}
			dec.Flush()
			if strings.ContainsRune(decoded.String(), '\uFFFD') {
				t.Errorf("GBK stream produced U+FFFD: %q", decoded.String())
			}
			emit(workspace.GoEvent{
				Action: "output",
				Stream: workspace.GoStdout,
				Output: "java -Dfile.encoding=UTF-8 -Dsun.stdout.encoding=UTF-8 -Dsun.stderr.encoding=UTF-8 @nativeidea-cp.argfile com.example.sample.starter.SampleApplication\n来自 sample-common 的问候\nSpring Boot 应用启动成功: com.example.sample.starter.SampleApplication\n",
			})
			_ = chineseDiag
			return nil, nil
		})
	})

	app.WaitFor("id:run-output >> text:错误: 程序包com.example.sample.common.kafka不存在", uiWait)
	app.WaitFor("id:run-output >> text:Spring Boot 应用启动成功", uiWait)
	app.WaitFor("id:run-output >> text:来自 sample-common 的问候", uiWait)
	saveShot(app, "02-run-console-chinese-encoding.png")
}
