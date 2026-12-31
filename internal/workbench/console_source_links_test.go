package workbench

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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
	// 1. Archive with ONLY unsafe zip entries (.. / . / !/) must be rejected completely.
	unsafeZipPath := filepath.Join(t.TempDir(), "unsafe.zip")
	uf, err := os.Create(unsafeZipPath)
	if err != nil {
		t.Fatal(err)
	}
	uzw := zip.NewWriter(uf)
	for _, badEntry := range []string{
		"../java/lang/NullPointerException.java",
		"./java/lang/NullPointerException.java",
		"mod!/java/lang/NullPointerException.java",
	} {
		ew, cErr := uzw.Create(badEntry)
		if cErr != nil {
			t.Fatal(cErr)
		}
		_, _ = ew.Write([]byte("public class NullPointerException {}\n"))
	}
	if err := uzw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := uf.Close(); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := resolveExternalJavaClassSource(context.Background(), "", []string{"", "   ", unsafeZipPath}, "java.lang.NullPointerException", "", "", true); got != "" {
		t.Fatalf("unsafe archive entries must be rejected, got %q", got)
	}

	// 2. JDK src.zip containing unsafe entries alongside a valid module entry skips unsafe ones and resolves the valid entry.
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
	badW, err := zw.Create("../java/lang/NullPointerException.java")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = badW.Write([]byte("public class Bad {}\n"))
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

	// needLine=true reads directly from the matched zip entry to find the class declaration line (0-based line 2).
	target, extReadOnly, line := resolveExternalJavaClassSource(
		context.Background(), jdkDir, []string{"", "  "}, "java.lang.NullPointerException", "", "", true,
	)
	want := srcZipPath + "!/java.base/java/lang/NullPointerException.java"
	if target != want || extReadOnly || line != 2 {
		t.Fatalf("resolveExternalJavaClassSource(needLine=true) = (%q, %v, %d), want (%q, false, 2)", target, extReadOnly, line, want)
	}

	// needLine=false (when link.Line > 0) skips reading the entry body and returns line 0.
	targetNoLine, extReadOnlyNoLine, lineNoLine := resolveExternalJavaClassSource(
		context.Background(), jdkDir, nil, "java.lang.NullPointerException", "", "", false,
	)
	if targetNoLine != want || extReadOnlyNoLine || lineNoLine != 0 {
		t.Fatalf("resolveExternalJavaClassSource(needLine=false) = (%q, %v, %d), want (%q, false, 0)", targetNoLine, extReadOnlyNoLine, lineNoLine, want)
	}

	// Non-existent class fails cleanly with empty result and no panic.
	if miss, _, _ := resolveExternalJavaClassSource(context.Background(), jdkDir, nil, "com.missing.GhostException", "", "", true); miss != "" {
		t.Fatalf("missing external class returned %q, want empty", miss)
	}

	// 3. Leading-slash / Windows-drive entries must NEVER match or shadow valid relative entries,
	//    and >4 MiB zip entries must be rejected cleanly.
	strictZipPath := filepath.Join(t.TempDir(), "strict.zip")
	sf, err := os.Create(strictZipPath)
	if err != nil {
		t.Fatal(err)
	}
	szw := zip.NewWriter(sf)
	for _, entry := range []struct {
		name string
		body []byte
	}{
		{"/p/OnlyBad.java", []byte("public class OnlyBad {}\n")},
		{"/java.base/p/OnlyBadMod.java", []byte("public class OnlyBadMod {}\n")},
		{"C:/p/OnlyDrive.java", []byte("public class OnlyDrive {}\n")},
		{"/p/Outer.java", []byte("public class Outer {}\n")},
		{"p/Outer.java", []byte("package p;\n\n\npublic class Outer {}\n")},
		{"/java.base/p/ModOuter.java", []byte("public class ModOuter {}\n")},
		{"java.base/p/ModOuter.java", []byte("package p;\n\npublic class ModOuter {}\n")},
		{"p/TooLarge.java", bytes.Repeat([]byte(" "), workspace.MaxJarEntryReadBytes+1)},
	} {
		ew, cErr := szw.Create(entry.name)
		if cErr != nil {
			t.Fatal(cErr)
		}
		if _, wErr := ew.Write(entry.body); wErr != nil {
			t.Fatal(wErr)
		}
	}
	if err := szw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := sf.Close(); err != nil {
		t.Fatal(err)
	}

	for _, fqcn := range []string{"p.OnlyBad", "p.OnlyBadMod", "p.OnlyDrive"} {
		if got, _, _ := resolveExternalJavaClassSource(context.Background(), "", []string{strictZipPath}, fqcn, "", "", true); got != "" {
			t.Fatalf("unsafe archive entry for %s must be rejected, got %q", fqcn, got)
		}
	}
	if got, _, ln := resolveExternalJavaClassSource(context.Background(), "", []string{strictZipPath}, "p.Outer", "", "", true); got != strictZipPath+"!/p/Outer.java" || ln != 3 {
		t.Fatalf("p.Outer = (%q, %d), want (%q, 3) (must not be shadowed by /p/Outer.java)", got, ln, strictZipPath+"!/p/Outer.java")
	}
	if got, _, ln := resolveExternalJavaClassSource(context.Background(), "", []string{strictZipPath}, "p.ModOuter", "", "", true); got != strictZipPath+"!/java.base/p/ModOuter.java" || ln != 2 {
		t.Fatalf("p.ModOuter = (%q, %d), want (%q, 2) (must not be shadowed by /java.base/p/ModOuter.java)", got, ln, strictZipPath+"!/java.base/p/ModOuter.java")
	}
	if got, _, _ := resolveExternalJavaClassSource(context.Background(), "", []string{strictZipPath}, "p.TooLarge", "", "", false); got != "" {
		t.Fatalf(">4 MiB archive entry (needLine=false) must be rejected, got %q", got)
	}
	if got, _, _ := resolveExternalJavaClassSource(context.Background(), "", []string{strictZipPath}, "p.TooLarge", "", "", true); got != "" {
		t.Fatalf(">4 MiB archive entry (needLine=true) must be rejected, got %q", got)
	}
}

func TestResolvePythonProjectFileSymlinkEscape(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated privileges on Windows")
	}
	root := t.TempDir()
	outside := t.TempDir()
	writeSearchFixture(t, root, "app.py", "print('ok')\n")
	writeSearchFixture(t, outside, "secret.py", "SECRET = 1\n")

	if err := os.Symlink(filepath.Join(outside, "secret.py"), filepath.Join(root, "escape.py")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "extdir")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "app.py"), filepath.Join(root, "local_link.py")); err != nil {
		t.Fatal(err)
	}

	if rel, ok := resolvePythonProjectFile(root, "", "escape.py"); ok || rel != "" {
		t.Fatalf("escaping file symlink must be rejected, got (%q, %v)", rel, ok)
	}
	if rel, ok := resolvePythonProjectFile(root, "", "extdir/secret.py"); ok || rel != "" {
		t.Fatalf("escaping directory symlink must be rejected, got (%q, %v)", rel, ok)
	}
	if rel, ok := resolvePythonProjectFile(root, "", "app.py"); !ok || rel != "app.py" {
		t.Fatalf("valid local file = (%q, %v), want (app.py, true)", rel, ok)
	}
	if rel, ok := resolvePythonProjectFile(root, "", "local_link.py"); !ok || rel != "app.py" {
		t.Fatalf("internal symlink = (%q, %v), want (app.py, true)", rel, ok)
	}
}

func TestResolveInnerClassAndInnerExceptionLineTargeting(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "src/main/java/com/example/Outer.java", strings.Join([]string{
		"package com.example;",
		"",
		"public class Outer {",
		"    public void run() {}",
		"",
		"    public static class Inner {",
		"        public void run() {}",
		"    }",
		"",
		"    public static class InnerException extends RuntimeException {",
		"    }",
		"}",
		"",
	}, "\n"))

	// Inner exception header (no line, no method) lands on InnerException declaration (0-based line 9).
	rel, line := resolveJavaClassSourceFileWithHint(context.Background(), root, "", "com.example.Outer$InnerException", "", "")
	if rel != "src/main/java/com/example/Outer.java" || line != 9 {
		t.Fatalf("Outer$InnerException = (%q, %d), want (src/main/java/com/example/Outer.java, 9)", rel, line)
	}

	// Inner class method (Unknown Source, no line) prefers Inner.run() (line 6) over Outer.run() (line 3).
	rel, line = resolveJavaClassSourceFileWithHint(context.Background(), root, "", "com.example.Outer$Inner", "run", "")
	if rel != "src/main/java/com/example/Outer.java" || line != 6 {
		t.Fatalf("Outer$Inner.run = (%q, %d), want (src/main/java/com/example/Outer.java, 6)", rel, line)
	}

	// Missing inner class name falls back to Outer declaration (0-based line 2).
	rel, line = resolveJavaClassSourceFileWithHint(context.Background(), root, "", "com.example.Outer$Missing", "", "")
	if rel != "src/main/java/com/example/Outer.java" || line != 2 {
		t.Fatalf("Outer$Missing = (%q, %d), want (src/main/java/com/example/Outer.java, 2)", rel, line)
	}

	// Synthetic Lambda proxy class falls back cleanly to Outer.java (Outer declaration line 2).
	rel, line = resolveJavaClassSourceFileWithHint(context.Background(), root, "", "com.example.Outer$$Lambda$14", "", "")
	if rel != "src/main/java/com/example/Outer.java" || line != 2 {
		t.Fatalf("Outer$$Lambda$14 = (%q, %d), want (src/main/java/com/example/Outer.java, 2)", rel, line)
	}

	// needLine=false skips scanning the source file and returns line 0.
	rel, line = resolveJavaClassSourceFileWithOptions(context.Background(), root, "", "com.example.Outer$Inner", "run", "Outer.java", false)
	if rel != "src/main/java/com/example/Outer.java" || line != 0 {
		t.Fatalf("needLine=false = (%q, %d), want (src/main/java/com/example/Outer.java, 0)", rel, line)
	}
}

func TestConsoleSourceLinkScopedNestedClassChainCommentsAndMethodCalls(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "src/main/java/com/example/NestedOuter.java", strings.Join([]string{
		"package com.example;",                 // 0
		"",                                     // 1
		"public class NestedOuter {",           // 2
		"    // class Inner {",                 // 3
		"    /* public static class Inner { }", // 4
		"       public void target() {} */",    // 5
		"    private final String s = \"class Inner {}\";", // 6
		"    private final int init = target();",           // 7
		"",                                                 // 8
		"    public void caller() {",                       // 9
		"        // target();",                             // 10
		"        target();",                                // 11
		"        this.target();",                           // 12
		"    }",                                            // 13
		"",                                                 // 14
		"    public static class A {",                      // 15
		"        public static class OopsException extends RuntimeException {", // 16
		"            public void boom() {}",                                    // 17
		"        }",                                                            // 18
		"    }",                                                                // 19
		"",                                                                     // 20
		"    public static class B {",                                          // 21
		"        public static class OopsException extends RuntimeException {", // 22
		"            public void boom() {}",                                    // 23
		"        }",                                                            // 24
		"    }",                                                                // 25
		"",                                                                     // 26
		"    public static class Inner {",                                      // 27
		"        public void helper() { work(); }", // 28
		"        public void work() {}",            // 29
		"    }",                                    // 30
		"",                                         // 31
		"    public @interface Tag {",              // 32
		"        String value() default \"\";",     // 33
		"    }",                                    // 34
		"",                                         // 35
		"    public record Point(int x, int y) {",    // 36
		"        public int sum() { return x + y; }", // 37
		"    }",                     // 38
		"",                          // 39
		"    public int target() {", // 40
		"        return 1;",         // 41
		"    }",                     // 42
		"}",                         // 43
		"",
	}, "\n"))

	cases := []struct {
		name     string
		fqcn     string
		method   string
		wantLine int
	}{
		{name: "Outer$A$OopsException declaration", fqcn: "com.example.NestedOuter$A$OopsException", wantLine: 16},
		{name: "Outer$A$OopsException method", fqcn: "com.example.NestedOuter$A$OopsException", method: "boom", wantLine: 17},
		{name: "Outer$B$OopsException declaration", fqcn: "com.example.NestedOuter$B$OopsException", wantLine: 22},
		{name: "Outer$B$OopsException method", fqcn: "com.example.NestedOuter$B$OopsException", method: "boom", wantLine: 23},
		{name: "comment and string class Inner skipped", fqcn: "com.example.NestedOuter$Inner", wantLine: 27},
		{name: "method call before declaration in Inner", fqcn: "com.example.NestedOuter$Inner", method: "work", wantLine: 29},
		{name: "method call and field init before declaration in Outer", fqcn: "com.example.NestedOuter", method: "target", wantLine: 40},
		{name: "missing method in Inner stays at Inner decl (no sibling/outer leak)", fqcn: "com.example.NestedOuter$Inner", method: "target", wantLine: 27},
		{name: "nested @interface declaration", fqcn: "com.example.NestedOuter$Tag", wantLine: 32},
		{name: "nested @interface default method", fqcn: "com.example.NestedOuter$Tag", method: "value", wantLine: 33},
		{name: "nested record declaration", fqcn: "com.example.NestedOuter$Point", wantLine: 36},
		{name: "nested record method", fqcn: "com.example.NestedOuter$Point", method: "sum", wantLine: 37},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rel, line := resolveJavaClassSourceFile(context.Background(), root, "", tc.fqcn, tc.method)
			if rel != "src/main/java/com/example/NestedOuter.java" || line != tc.wantLine {
				t.Fatalf("resolveJavaClassSourceFile(%q, %q) = (%q, %d), want (src/main/java/com/example/NestedOuter.java, %d)",
					tc.fqcn, tc.method, rel, line, tc.wantLine)
			}
		})
	}
}

func TestConsoleSourceLinkPrefersModuleDirOverWorkingDir(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "module-a/src/main/java/com/example/SharedApp.java", "package com.example;\npublic class SharedApp {\n    void run() {}\n}\n")
	writeSearchFixture(t, root, "module-b/src/main/java/com/example/SharedApp.java", "package com.example;\npublic class SharedApp {\n    void run() {}\n}\n")

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	var runSession *goExecution
	app.Post(func() {
		tree := w.project.Get()
		runSession = &goExecution{
			config: goRunConfig{
				ID:               "java:module-b",
				Name:             "SharedApp (module-b)",
				TypeID:           "java-application",
				ModuleDir:        "module-b",
				WorkingDirectory: ".",
			},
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
	app.WaitUntil(uiWait, func() bool {
		var wired bool
		app.Post(func() { wired = runSession != nil && runSession.onSourceLink != nil })
		app.Settle()
		return wired
	})
	app.Post(func() {
		link, ok := workspace.ParseConsoleSourceLink("\tat com.example.SharedApp.run(SharedApp.java:3)")
		if !ok {
			t.Errorf("failed to parse SharedApp frame")
			return
		}
		runSession.onSourceLink(link)
	})
	waitActiveEditorAt(t, app, w, "module-b/src/main/java/com/example/SharedApp.java", 2)
}

func TestConsoleLinkExplicitRootModuleAndTomcatModuleDir(t *testing.T) {
	if got := consoleLinkModuleDir(goRunConfig{ModuleDir: ".", WorkingDirectory: "module-b"}); got != "." {
		t.Fatalf("consoleLinkModuleDir(ModuleDir='.', WorkingDirectory='module-b') = %q, want '.'", got)
	}
	if got := consoleLinkModuleDir(goRunConfig{ModuleDir: "  ", WorkingDirectory: "module-b"}); got != "module-b" {
		t.Fatalf("consoleLinkModuleDir(ModuleDir='', WorkingDirectory='module-b') = %q, want 'module-b'", got)
	}

	root := t.TempDir()
	writeSearchFixture(t, root, "src/main/java/com/example/SharedApp.java", "package com.example;\npublic class SharedApp {\n    void run() {}\n}\n")
	writeSearchFixture(t, root, "module-b/src/main/java/com/example/SharedApp.java", "package com.example;\npublic class SharedApp {\n    void run() {}\n}\n")

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	// 1. Explicit root module "." with WorkingDirectory="module-b" must resolve root src/main/java.
	var runSession *goExecution
	app.Post(func() {
		tree := w.project.Get()
		runSession = &goExecution{
			config: goRunConfig{
				ID:               "java:root-mod",
				Name:             "SharedApp (root)",
				TypeID:           "java-application",
				ModuleDir:        ".",
				WorkingDirectory: "module-b",
			},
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
	app.WaitUntil(uiWait, func() bool {
		var wired bool
		app.Post(func() { wired = runSession != nil && runSession.onSourceLink != nil })
		app.Settle()
		return wired
	})
	app.Post(func() {
		link, _ := workspace.ParseConsoleSourceLink("\tat com.example.SharedApp.run(SharedApp.java:3)")
		runSession.onSourceLink(link)
	})
	waitActiveEditorAt(t, app, w, "src/main/java/com/example/SharedApp.java", 2)

	// 2. Tomcat server logs console resolves persisted run config's ModuleDir="module-b".
	var tomcatRT *tomcatRuntimeState
	app.Post(func() {
		tree := w.project.Get()
		w.runAction(servicesToolID)
		w.addTomcatConfigAndSelect(tree)
		tomcatID := tree.services.tomcatSelected.Get()
		if rc, ok := w.findRunConfigByID(tree, tomcatID); ok {
			rc.ModuleDir = "module-b"
			w.upsertProjectRunConfig(tree, rc)
		}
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
			text:   "\tat com.example.SharedApp.run(SharedApp.java:3)\n",
		}})
	})
	app.WaitFor("id:services.tomcat.logs", uiWait)
	app.WaitUntil(uiWait, func() bool {
		var wired bool
		app.Post(func() { wired = tomcatRT != nil && tomcatRT.console.onSourceLink != nil })
		app.Settle()
		return wired
	})
	app.Post(func() {
		link, _ := workspace.ParseConsoleSourceLink("\tat com.example.SharedApp.run(SharedApp.java:3)")
		tomcatRT.console.onSourceLink(link)
	})
	waitActiveEditorAt(t, app, w, "module-b/src/main/java/com/example/SharedApp.java", 2)
}

func TestConsoleSourceLinkCancellationSupersedeAndDisposed(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "src/main/java/com/example/Slow.java", "package com.example;\npublic class Slow {\n    void run() {}\n}\n")
	writeSearchFixture(t, root, "src/main/java/com/example/Fast.java", "package com.example;\npublic class Fast {\n    void run() {}\n}\n")

	// Cancelled context immediately aborts both walkers.
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if rel, _ := resolveJavaClassSourceFileWithHint(cancelledCtx, root, "", "com.example.Slow", "", ""); rel != "" {
		t.Fatalf("cancelled resolveJavaClassSourceFileWithHint = %q, want empty", rel)
	}
	if rel, ok := resolveProjectFileByBasename(cancelledCtx, root, "", "Slow.java"); ok || rel != "" {
		t.Fatalf("cancelled resolveProjectFileByBasename = (%q, %v), want empty", rel, ok)
	}

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	// 1. Slow console-link lookup superseded by a newer console-link click:
	//    previous lookupCtx is cancelled immediately and late completion cannot overwrite Fast.java.
	slowStarted := make(chan struct{})
	slowRelease := make(chan struct{})
	var firstCtxCancelled atomic.Bool
	var hookCalls atomic.Int32
	app.Post(func() {
		w.consoleLinkBeforeResolve = func(ctx context.Context) {
			if hookCalls.Add(1) == 1 {
				close(slowStarted)
				<-slowRelease
				if ctx.Err() != nil {
					firstCtxCancelled.Store(true)
				}
			}
		}
		tree := w.project.Get()
		w.openConsoleSourceLink(tree, "", workspace.ConsoleSourceLink{
			ClassName: "com.example.Slow", Path: "Slow.java", Line: 3,
		})
	})
	app.Settle()
	select {
	case <-slowStarted:
	case <-time.After(uiWait):
		t.Fatal("timed out waiting for slow console-link lookup to start")
	}

	// Second click supersedes the first lookup.
	app.Post(func() {
		tree := w.project.Get()
		w.openConsoleSourceLink(tree, "", workspace.ConsoleSourceLink{
			ClassName: "com.example.Fast", Path: "Fast.java", Line: 3,
		})
	})
	waitActiveEditorAt(t, app, w, "src/main/java/com/example/Fast.java", 2)

	// Release first (now-cancelled) lookup and verify it saw cancellation and never overwrote Fast.java.
	close(slowRelease)
	app.WaitUntil(uiWait, func() bool { return firstCtxCancelled.Load() })
	app.Settle()
	waitActiveEditorAt(t, app, w, "src/main/java/com/example/Fast.java", 2)

	// 2. Slow lookup superseded by a direct w.openEditor call (request generation mismatch) cannot overwrite.
	slow2Started := make(chan context.Context, 1)
	slow2Release := make(chan struct{})
	app.Post(func() {
		w.consoleLinkBeforeResolve = func(ctx context.Context) {
			slow2Started <- ctx
			<-slow2Release
		}
		tree := w.project.Get()
		w.openConsoleSourceLink(tree, "", workspace.ConsoleSourceLink{
			ClassName: "com.example.Slow", Path: "Slow.java", Line: 2,
		})
	})
	app.Settle()
	var slow2Ctx context.Context
	select {
	case slow2Ctx = <-slow2Started:
	case <-time.After(uiWait):
		t.Fatal("timed out waiting for second slow lookup to start")
	}
	app.Post(func() {
		w.consoleLinkBeforeResolve = nil
		tree := w.project.Get()
		w.openEditor(tree.root, "src/main/java/com/example/Fast.java", editorOpening{})
	})
	close(slow2Release)
	app.WaitUntil(uiWait, func() bool { return slow2Ctx.Err() != nil })
	app.Settle()
	var activePath string
	app.Post(func() {
		if b := w.active.Get(); b != nil {
			activePath = b.path.Get()
		}
	})
	app.Settle()
	if activePath != "src/main/java/com/example/Fast.java" {
		t.Fatalf("stale console-link lookup overwrote editor: got %q, want Fast.java", activePath)
	}

	// 3. Disposed workbench ignores both new and late-completing console-link lookups safely.
	slow3Started := make(chan context.Context, 1)
	slow3Release := make(chan struct{})
	app.Post(func() {
		w.consoleLinkBeforeResolve = func(ctx context.Context) {
			slow3Started <- ctx
			<-slow3Release
		}
		tree := w.project.Get()
		w.openConsoleSourceLink(tree, "", workspace.ConsoleSourceLink{
			ClassName: "com.example.Slow", Path: "Slow.java", Line: 2,
		})
	})
	app.Settle()
	var slow3Ctx context.Context
	select {
	case slow3Ctx = <-slow3Started:
	case <-time.After(uiWait):
		t.Fatal("timed out waiting for third slow lookup to start")
	}
	app.Post(func() {
		w.disposed = true
		w.consoleLinkBeforeResolve = nil
	})
	close(slow3Release)
	app.WaitUntil(uiWait, func() bool { return slow3Ctx.Err() != nil })
	app.Settle()
	// Restore disposed flag so test teardown completes normally, and verify Slow.java was NOT opened.
	app.Post(func() {
		w.disposed = false
		if b := w.active.Get(); b != nil {
			activePath = b.path.Get()
		}
	})
	app.Settle()
	if activePath != "src/main/java/com/example/Fast.java" {
		t.Fatalf("disposed workbench opened %q instead of keeping Fast.java", activePath)
	}

	// 4. Actuator slow -> Console fast -> Actuator late completion ignored.
	actSlowStarted := make(chan context.Context, 1)
	actSlowRelease := make(chan struct{})
	var actHookCalls atomic.Int32
	app.Post(func() {
		w.consoleLinkBeforeResolve = func(ctx context.Context) {
			if actHookCalls.Add(1) == 1 {
				actSlowStarted <- ctx
				<-actSlowRelease
			}
		}
		tree := w.project.Get()
		w.navigateToJavaClassOrMethod(tree, "", "com.example.Slow", "run")
	})
	app.Settle()
	var actSlowCtx context.Context
	select {
	case actSlowCtx = <-actSlowStarted:
	case <-time.After(uiWait):
		t.Fatal("timed out waiting for slow actuator lookup to start")
	}
	app.Post(func() {
		tree := w.project.Get()
		w.openConsoleSourceLink(tree, "", workspace.ConsoleSourceLink{
			ClassName: "com.example.Fast", Path: "Fast.java", Line: 2,
		})
	})
	waitActiveEditorAt(t, app, w, "src/main/java/com/example/Fast.java", 1)
	if actSlowCtx.Err() == nil {
		t.Fatal("expected slow actuator lookup context to be cancelled by newer console link")
	}
	close(actSlowRelease)
	app.Settle()
	waitActiveEditorAt(t, app, w, "src/main/java/com/example/Fast.java", 1)

	// 5. Console slow -> Actuator fast -> Console late completion ignored.
	conSlowStarted := make(chan context.Context, 1)
	conSlowRelease := make(chan struct{})
	var conHookCalls atomic.Int32
	app.Post(func() {
		w.consoleLinkBeforeResolve = func(ctx context.Context) {
			if conHookCalls.Add(1) == 1 {
				conSlowStarted <- ctx
				<-conSlowRelease
			}
		}
		tree := w.project.Get()
		w.openConsoleSourceLink(tree, "", workspace.ConsoleSourceLink{
			ClassName: "com.example.Slow", Path: "Slow.java", Line: 3,
		})
	})
	app.Settle()
	var conSlowCtx context.Context
	select {
	case conSlowCtx = <-conSlowStarted:
	case <-time.After(uiWait):
		t.Fatal("timed out waiting for slow console lookup to start")
	}
	app.Post(func() {
		tree := w.project.Get()
		w.navigateToJavaClassOrMethod(tree, "", "com.example.Fast", "run")
	})
	waitActiveEditorAt(t, app, w, "src/main/java/com/example/Fast.java", 2)
	if conSlowCtx.Err() == nil {
		t.Fatal("expected slow console lookup context to be cancelled by newer actuator navigation")
	}
	close(conSlowRelease)
	app.Settle()
	waitActiveEditorAt(t, app, w, "src/main/java/com/example/Fast.java", 2)

	// 6. activateTab cancels an in-flight lookup immediately and keeps the activated tab.
	tabCancelStarted := make(chan context.Context, 1)
	tabCancelRelease := make(chan struct{})
	app.Post(func() {
		w.consoleLinkBeforeResolve = func(ctx context.Context) {
			tabCancelStarted <- ctx
			<-tabCancelRelease
		}
		tree := w.project.Get()
		w.navigateToJavaClassOrMethod(tree, "", "com.example.Slow", "run")
	})
	app.Settle()
	var tabCancelCtx context.Context
	select {
	case tabCancelCtx = <-tabCancelStarted:
	case <-time.After(uiWait):
		t.Fatal("timed out waiting for lookup before activateTab")
	}
	app.Post(func() {
		w.consoleLinkBeforeResolve = nil
		if b := w.active.Get(); b != nil {
			w.activateTab(b, true)
		}
	})
	app.Settle()
	if tabCancelCtx.Err() == nil {
		t.Fatal("expected activateTab to immediately cancel in-flight source lookup")
	}
	close(tabCancelRelease)
	app.Settle()
	waitActiveEditorAt(t, app, w, "src/main/java/com/example/Fast.java", 2)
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
