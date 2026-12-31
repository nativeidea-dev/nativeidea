package workbench

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func waitActiveEditorAt(t *testing.T, app *nsgotest.App, w *workbench, wantPath string, wantLine int) {
	t.Helper()
	app.WaitUntil(uiWait, func() bool {
		var matched bool
		app.Post(func() {
			b := w.active.Get()
			matched = b != nil && b.path.Get() == wantPath && b.caret.Get().Line == wantLine
		})
		app.Settle()
		return matched
	})
}

func TestConsoleStackTraceClassAndFileLinksNavigation(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "src/main/java/com/example/Foo.java", strings.Join([]string{
		"package com.example;",
		"public class Foo {",
		"    public void bar() {",
		"        int x = 1;",
		"    }",
		"    public static class Bar {",
		"        public void baz() {",
		"            Runnable r = new Runnable() {",
		"                public void run() {}",
		"            };",
		"        }",
		"    }",
		"}",
		"",
	}, "\n"))
	writeSearchFixture(t, root, "src/test/java/com/example/FooTest.java", strings.Join([]string{
		"package com.example;",
		"public class FooTest {",
		"    public void testBar() {",
		"        new Foo().bar();",
		"    }",
		"}",
		"",
	}, "\n"))
	writeSearchFixture(t, root, "modules/orders/src/main/java/com/example/OrderService.java", strings.Join([]string{
		"package com.example;",
		"public class OrderService {",
		"    public void create() {",
		"        throw new RuntimeException();",
		"    }",
		"}",
		"",
	}, "\n"))
	writeSearchFixture(t, root, "src/main/kotlin/com/example/Main.kt", strings.Join([]string{
		"package com.example",
		"fun main() {",
		"    val x = 1",
		"    println(x)",
		"}",
		"",
	}, "\n"))
	writeSearchFixture(t, root, "src/main/java/com/example/MyCustomException.java", strings.Join([]string{
		"package com.example;",
		"",
		"public class MyCustomException extends RuntimeException {",
		"    public MyCustomException(String msg) { super(msg); }",
		"}",
		"",
	}, "\n"))
	// Same simple name as java.lang.Error in a different package: must NEVER be falsely opened for java.lang.Error.
	writeSearchFixture(t, root, "src/main/java/com/example/Error.java", "package com.example;\npublic class Error {}\n")

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	// Create a Run session with realistic JVM stack traces and verify Run console spans and navigation.
	var runSession *goExecution
	app.Post(func() {
		tree := w.project.Get()
		runSession = &goExecution{
			config:           goRunConfig{ID: "java:app", Name: "App", TypeID: "java-application"},
			executionConsole: newExecutionConsole(w.cx),
			active:           core.NewSignal(w.cx, false),
			failed:           core.NewSignal(w.cx, true),
			pinned:           core.NewSignal(w.cx, false),
			status:           core.NewSignal(w.cx, ""),
			change:           core.NewSignal(w.cx, uint64(0)),
			selectedTest:     core.NewSignal(w.cx, ""),
			tests:            make(map[string]*goTestResult),
			build:            core.NewSignal(w.cx, (*goBuildResult)(nil)),
		}
		tree.executions.tabs.Set([]*goExecution{runSession})
		tree.executions.run.Set(runSession)
		tree.docks.show(runPaneID)
	})
	app.WaitFor("id:run-output", uiWait)

	// Wait until Run view mounts and wires runSession.onSourceLink.
	app.WaitUntil(uiWait, func() bool {
		var wired bool
		app.Post(func() {
			wired = runSession != nil && runSession.onSourceLink != nil
		})
		app.Settle()
		return wired
	})

	clickSpanAndVerify := func(name, lineText, targetSpanText, wantPath string, wantLine int) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			var triggered bool
			app.Post(func() {
				outLine := consoleOutputLine{
					text:  lineText,
					parts: []runOutput{{stream: workspace.GoStderr, text: lineText}},
				}
				spans := w.consoleLineSpans(w.cx, outLine, nil, -1, consoleLogColors{}, runSession.onSourceLink)
				for _, sp := range spans {
					if sp.Content == targetSpanText && sp.OnPress != nil {
						triggered = true
						sp.OnPress(core.PressEvent{})
						break
					}
				}
			})
			app.Settle()
			if !triggered {
				t.Fatalf("expected clickable span %q in line %q", targetSpanText, lineText)
			}
			waitActiveEditorAt(t, app, w, wantPath, wantLine)
		})
	}

	// 1. Standard Java frame: both class name and short file:line open src/main/java/com/example/Foo.java at line 4 (0-based 3).
	clickSpanAndVerify("class name link in main root",
		"\tat com.example.Foo.bar(Foo.java:4)",
		"com.example.Foo", "src/main/java/com/example/Foo.java", 3)
	clickSpanAndVerify("short file:line link in main root",
		"\tat com.example.Foo.bar(Foo.java:3)",
		"Foo.java:3", "src/main/java/com/example/Foo.java", 2)

	// 2. Test source root (src/test/java).
	clickSpanAndVerify("class name link in test root",
		"\tat com.example.FooTest.testBar(FooTest.java:4)",
		"com.example.FooTest", "src/test/java/com/example/FooTest.java", 3)

	// 3. Multi-module source root (modules/orders/src/main/java).
	clickSpanAndVerify("multi-module class name link",
		"\tat app//com.example.OrderService.create(OrderService.java:4)",
		"com.example.OrderService", "modules/orders/src/main/java/com/example/OrderService.java", 3)

	// 4. Inner class ($Bar) and anonymous class ($1).
	clickSpanAndVerify("inner class link",
		"\tat com.example.Foo$Bar.baz(Foo.java:7)",
		"com.example.Foo$Bar", "src/main/java/com/example/Foo.java", 6)
	clickSpanAndVerify("anonymous class link",
		"\tat com.example.Foo$1.run(Foo.java:9)",
		"com.example.Foo$1", "src/main/java/com/example/Foo.java", 8)

	// 5. Kotlin file facade class (MainKt -> Main.kt).
	clickSpanAndVerify("Kotlin MainKt class link",
		"\tat com.example.MainKt.main(Main.kt:4)",
		"com.example.MainKt", "src/main/kotlin/com/example/Main.kt", 3)
	clickSpanAndVerify("Kotlin Main.kt:3 file link",
		"\tat com.example.MainKt.main(Main.kt:3)",
		"Main.kt:3", "src/main/kotlin/com/example/Main.kt", 2)

	// 6. Unknown Source frame resolves method line in Foo.java.
	clickSpanAndVerify("Unknown Source frame jumps to method",
		"\tat com.example.Foo.bar(Unknown Source)",
		"com.example.Foo", "src/main/java/com/example/Foo.java", 2)

	// 7. Exception header (Caused by) opens custom project exception class at its class declaration (line 3 -> 0-based 2).
	clickSpanAndVerify("Caused by exception header",
		"Caused by: com.example.MyCustomException: boom",
		"com.example.MyCustomException", "src/main/java/com/example/MyCustomException.java", 2)

	// 8. Package mismatch safety: clicking java.lang.Error must NOT falsely open com/example/Error.java.
	rel, _ := resolveJavaClassSourceFileWithHint(context.Background(), root, "", "java.lang.Error", "", "")
	if rel != "" {
		t.Fatalf("resolveJavaClassSourceFileWithHint(java.lang.Error) = %q, want empty (must not match com.example.Error)", rel)
	}
}

func TestConsoleExternalJDKSrcZipFallback(t *testing.T) {
	jdkDir := t.TempDir()
	libDir := filepath.Join(jdkDir, "lib")
	if err := os.MkdirAll(libDir, 0o755); err != nil {
		t.Fatal(err)
	}
	srcZipPath := filepath.Join(libDir, "src.zip")
	f, err := os.Create(srcZipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, err := zw.Create("java.base/java/lang/NullPointerException.java")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("package java.lang;\n\npublic class NullPointerException extends RuntimeException {\n}\n"))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	target, extReadOnly, line := resolveExternalJavaClassSource(
		context.Background(), jdkDir, nil, "java.lang.NullPointerException", "", "",
	)
	want := srcZipPath + "!/java.base/java/lang/NullPointerException.java"
	if target != want || extReadOnly || line != 2 {
		t.Fatalf("resolveExternalJavaClassSource = (%q, %v, %d), want (%q, false, 2)", target, extReadOnly, line, want)
	}

	// Non-existent class fails cleanly with empty result and no panic.
	if miss, _, _ := resolveExternalJavaClassSource(context.Background(), jdkDir, nil, "com.missing.GhostException", "", ""); miss != "" {
		t.Fatalf("missing external class returned %q, want empty", miss)
	}
}

func TestBuildTomcatAndDockerConsolesWireSourceLinks(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "src/main/java/com/example/App.java", strings.Join([]string{
		"package com.example;",
		"public class App {",
		"    public static void main(String[] args) {",
		"        System.out.println(\"hi\");",
		"    }",
		"}",
		"",
	}, "\n"))

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	// 1. Build console wires onSourceLink and navigates on JVM stack frame click.
	var buildSession *goExecution
	app.Post(func() {
		tree := w.project.Get()
		buildSession = &goExecution{
			config:           goRunConfig{ID: "build:java", Name: "Build", TypeID: "java-build"},
			executionConsole: newExecutionConsole(w.cx),
			active:           core.NewSignal(w.cx, false),
			failed:           core.NewSignal(w.cx, true),
			pinned:           core.NewSignal(w.cx, false),
			status:           core.NewSignal(w.cx, ""),
			change:           core.NewSignal(w.cx, uint64(0)),
			selectedTest:     core.NewSignal(w.cx, ""),
			tests:            make(map[string]*goTestResult),
			build:            core.NewSignal(w.cx, (*goBuildResult)(nil)),
		}
		buildSession.output.Set([]runOutput{{
			stream: workspace.GoStderr,
			text:   "\tat com.example.App.main(App.java:4)\n",
		}})
		tree.executions.build.Set(buildSession)
		tree.docks.show(buildPaneID)
	})
	app.WaitFor("id:build-output", uiWait)
	app.WaitUntil(uiWait, func() bool {
		var wired bool
		app.Post(func() {
			wired = buildSession != nil && buildSession.onSourceLink != nil
		})
		app.Settle()
		return wired
	})
	app.Post(func() {
		link, ok := workspace.ParseConsoleSourceLink("\tat com.example.App.main(App.java:4)")
		if !ok {
			t.Errorf("failed to parse JVM stack frame")
			return
		}
		buildSession.onSourceLink(link)
	})
	waitActiveEditorAt(t, app, w, "src/main/java/com/example/App.java", 3)

	// 2. Tomcat Server logs console wires onSourceLink.
	var tomcatRT *tomcatRuntimeState
	app.Post(func() {
		tree := w.project.Get()
		w.runAction(servicesToolID)
		w.addTomcatConfigAndSelect(tree)
	})
	app.WaitFor("id:services-tool-window", uiWait)
	app.WaitFor("id:services.tomcat.panel", uiWait)
	app.Post(func() {
		tree := w.project.Get()
		tomcatID := tree.services.tomcatSelected.Get()
		tomcatRT = tree.services.tomcatRuntime(w.cx, tomcatID)
		tomcatRT.activeTab.Set(tomcatDetailTabServer)
		tomcatRT.console.output.Set([]runOutput{{
			stream: workspace.GoStderr,
			text:   "\tat com.example.App.main(App.java:3)\n",
		}})
	})
	app.WaitFor("id:services.tomcat.logs", uiWait)
	app.WaitUntil(uiWait, func() bool {
		var wired bool
		app.Post(func() {
			wired = tomcatRT != nil && tomcatRT.console.onSourceLink != nil
		})
		app.Settle()
		return wired
	})
	app.Post(func() {
		link, _ := workspace.ParseConsoleSourceLink("\tat com.example.App.main(App.java:3)")
		tomcatRT.console.onSourceLink(link)
	})
	waitActiveEditorAt(t, app, w, "src/main/java/com/example/App.java", 2)

	// 3. Docker group logs console AND Docker container Log tab both wire onSourceLink.
	app.Post(func() {
		tree := w.project.Get()
		tree.services.showGroup(servicesGroupDocker)
		tree.services.dockerUnavailable.Set(false)
		tree.services.dockerContainers.Set([]workspace.DockerContainer{{
			ID:     "ctr-1",
			Name:   "api",
			Image:  "openjdk:21",
			State:  "running",
			Status: "Up 1m",
		}})
		tree.services.dockerSelected.Set("ctr-1")
		tree.services.selectNode(servicesGroupDocker)
	})
	app.WaitFor("id:services.docker.panel", uiWait)
	app.WaitUntil(uiWait, func() bool {
		var wired bool
		app.Post(func() {
			wired = w.project.Get().services.dockerLogConsole.onSourceLink != nil
		})
		app.Settle()
		return wired
	})
	app.Post(func() {
		link, _ := workspace.ParseConsoleSourceLink("api-1 | \tat com.example.App.main(App.java:4)")
		w.project.Get().services.dockerLogConsole.onSourceLink(link)
	})
	waitActiveEditorAt(t, app, w, "src/main/java/com/example/App.java", 3)

	// Switch to individual Docker container panel (Log tab).
	var containerState *dockerContainerState
	app.Post(func() {
		tree := w.project.Get()
		containerState = tree.services.dockerContainerState(w.cx, "ctr-1")
		containerState.activeTab.Set(dockerDetailTabLog)
		tree.services.selectNode(servicesDockerPref + "ctr-1")
	})
	app.WaitFor("id:services.docker.container.panel", uiWait)
	app.WaitUntil(uiWait, func() bool {
		var wired bool
		app.Post(func() {
			wired = containerState != nil && containerState.console.onSourceLink != nil
		})
		app.Settle()
		return wired
	})
	app.Post(func() {
		link, _ := workspace.ParseConsoleSourceLink("\tat com.example.App.main(App.java:3)")
		containerState.console.onSourceLink(link)
	})
	waitActiveEditorAt(t, app, w, "src/main/java/com/example/App.java", 2)
}
