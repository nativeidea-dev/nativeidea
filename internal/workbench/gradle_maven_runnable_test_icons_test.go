package workbench

import (
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestGradleToolWindowAndStripeIcons(t *testing.T) {
	if got := gradleNodeIcon("gradle:root"); got != icons.GradleProject {
		t.Fatalf("gradleNodeIcon(gradle:root) = %q, want %q", got, icons.GradleProject)
	}
	if got := gradleNodeIcon("gradle:sub::app"); got != icons.GradleModule {
		t.Fatalf("gradleNodeIcon(gradle:sub::app) = %q, want %q", got, icons.GradleModule)
	}
	if got := gradleNodeIcon("gradle:task:build"); got != icons.Run {
		t.Fatalf("gradleNodeIcon(gradle:task:build) = %q, want %q", got, icons.Run)
	}
	if got := gradleNodeIcon("gradle:dep:implementation:org.example:lib:1.0"); got != icons.Library {
		t.Fatalf("gradleNodeIcon(gradle:dep:...) = %q, want %q", got, icons.Library)
	}
	if got := gradleNodeIcon("gradle:tasks"); got != icons.Folder {
		t.Fatalf("gradleNodeIcon(gradle:tasks) = %q, want %q", got, icons.Folder)
	}
	if got := psModuleIcon("gradle"); got != icons.GradleProject {
		t.Fatalf("psModuleIcon(gradle) = %q, want %q", got, icons.GradleProject)
	}
	spec, ok := toolWindowByID(gradlePaneID)
	if !ok {
		t.Fatalf("toolWindowByID(%q) not found", gradlePaneID)
	}
	if spec.icon != icons.GradleProject {
		t.Fatalf("Gradle right stripe icon = %q, want %q", spec.icon, icons.GradleProject)
	}
	if icons.GradleProject.SVG(false, 20) == nil || icons.GradleProject.SVG(true, 20) == nil {
		t.Fatal("GradleProject 20x20 SVG failed to load")
	}
	if icons.GradleModule.SVG(false, 14) == nil || icons.GradleModule.SVG(true, 14) == nil {
		t.Fatal("GradleModule SVG failed to load")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "settings.gradle.kts", "rootProject.name = \"demo-gradle\"\ninclude(\":app\")\n")
	writeSearchFixture(t, root, "build.gradle.kts", "plugins { java }\n")
	writeSearchFixture(t, root, "app/build.gradle.kts", "plugins { java }\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

	app.WaitFor("id:folder-entries >> text:settings.gradle.kts", uiWait)
	chooseActionByID(t, app, gradleToolID)
	app.WaitFor("id:gradle-tool-window", uiWait)
	app.WaitFor("id:gradle.tree >> text:demo-gradle", uiWait)
	app.WaitFor("id:gradle.tree >> text::app", uiWait)
}

func TestMavenLoadChangesBarAndToolWindowStaleBanner(t *testing.T) {
	if got := buildReloadGlyph("maven"); got != icons.MavenLoadChanges {
		t.Fatalf("buildReloadGlyph(maven) = %q, want %q", got, icons.MavenLoadChanges)
	}
	if got := buildReloadGlyph("gradle"); got != icons.GradleProject {
		t.Fatalf("buildReloadGlyph(gradle) = %q, want %q", got, icons.GradleProject)
	}
	if icons.MavenLoadChanges.SVG(false, 16) == nil || icons.MavenLoadChanges.SVG(true, 16) == nil {
		t.Fatal("MavenLoadChanges SVG failed to load")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "pom.xml", `<project>
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.example</groupId>
  <artifactId>demo-maven-banner</artifactId>
  <version>1.0.0</version>
</project>
`)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setProjectTrust(root, false, false)
		w.openProject(root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

	app.WaitFor("id:folder-entries >> text:pom.xml", uiWait)
	chooseActionByID(t, app, mavenToolID)
	app.WaitFor("id:maven-tool-window", uiWait)
	app.WaitFor("id:maven.tree >> text:demo-maven-banner", uiWait)
	if app.Exists("id:maven.staleBanner") {
		t.Fatal("maven.staleBanner should not appear before pom.xml changes")
	}

	app.DoublePress("id:folder-entries >> text:pom.xml")
	app.WaitFor("id:editor-text >> text:demo-maven-banner", uiWait)
	app.Post(func() {
		b := w.active.Get()
		w.editorChanged(b, b.text+"<!-- stale change -->\n")
	})

	app.WaitFor("id:editor-build-reload-button >> text:Load Maven Changes", uiWait)
	app.WaitFor("id:maven.staleBanner", uiWait)
	app.WaitFor("id:maven.staleBanner >> text:Build files changed since the last reload", uiWait)

	// Untrusted click on the Maven tool window stale banner must remain gated.
	app.Press("id:maven.staleBanner.reload")
	app.Settle()
	if !readOnUI(app, func() bool { return w.project.Get().maven.reloadPending.Get() }) {
		t.Fatal("untrusted click on maven.staleBanner.reload cleared reloadPending")
	}

	// Verify reload button disables while a Maven reload is already in flight.
	app.Post(func() {
		w.project.Get().maven.loading.Set(true)
	})
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:maven.staleBanner.reload").Props.Disabled
	})
	app.Post(func() {
		w.project.Get().maven.loading.Set(false)
	})
	app.WaitUntil(uiWait, func() bool {
		return !app.Find("id:maven.staleBanner.reload").Props.Disabled
	})

	// Grant trust and click Reload in the Maven stale banner.
	app.Post(func() {
		w.setProjectTrust(root, true, false)
	})
	app.Settle()
	app.Press("id:maven.staleBanner.reload")
	app.WaitUntil(uiWait, func() bool {
		return !readOnUI(app, func() bool { return w.project.Get().maven.reloadPending.Get() }) &&
			!app.Exists("id:maven.staleBanner") &&
			!app.Exists("id:editor-build-reload-button")
	})
}

func TestProjectTreeRunnableMarkOverlay(t *testing.T) {
	if icons.RunnableMark.SVG(false, 16) == nil || icons.RunnableMark.SVG(true, 16) == nil {
		t.Fatal("RunnableMark SVG failed to load")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "pom.xml", `<project>
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.example</groupId>
  <artifactId>runnable-demo</artifactId>
  <version>1.0.0</version>
</project>
`)
	writeSearchFixture(t, root, "src/main/java/com/example/MainApp.java", `package com.example;

public class MainApp {
    public static void main(String[] args) {
        System.out.println("hello");
    }
}
`)
	writeSearchFixture(t, root, "src/main/java/com/example/HelperService.java", `package com.example;

public class HelperService {
    public String value() { return "ok"; }
}
`)
	writeSearchFixture(t, root, "src/main/java/com/example/DemoBootApplication.java", `package com.example;

import org.springframework.boot.SpringApplication;
import org.springframework.boot.autoconfigure.SpringBootApplication;

@SpringBootApplication
public class DemoBootApplication {
    public static void main(String[] args) {
        SpringApplication.run(DemoBootApplication.class, args);
    }
}
`)
	writeSearchFixture(t, root, "src/test/java/com/example/SampleUnitTest.java", `package com.example;

public class SampleUnitTest {
    public static void main(String[] args) {}
}
`)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

	app.WaitFor("id:folder-entries >> text:pom.xml", uiWait)
	app.Post(func() {
		tree := w.project.Get()
		tree.revealDirectory("src/main/java/com/example")
		tree.revealDirectory("src/test/java/com/example")
	})

	app.WaitFor("id:folder-entries >> role:treeitem MainApp", uiWait)
	app.WaitFor("id:folder-entries >> role:treeitem HelperService", uiWait)
	app.WaitFor("id:folder-entries >> role:treeitem DemoBootApplication", uiWait)
	app.WaitFor("id:folder-entries >> role:treeitem SampleUnitTest", uiWait)

	// Wait for background Java file classification and verify the RunnableMark overlay renders ONLY on MainApp.
	app.WaitFor("id:folder-entries >> role:treeitem MainApp >> id:project-entry-runnable-mark", uiWait)

	if app.Exists("id:folder-entries >> role:treeitem HelperService >> id:project-entry-runnable-mark") {
		t.Error("HelperService should not render RunnableMark overlay")
	}
	if app.Exists("id:folder-entries >> role:treeitem DemoBootApplication >> id:project-entry-runnable-mark") {
		t.Error("DemoBootApplication already uses SpringBootApplication icon and should not render RunnableMark overlay")
	}
	if app.Exists("id:folder-entries >> role:treeitem SampleUnitTest >> id:project-entry-runnable-mark") {
		t.Error("SampleUnitTest uses JVMTest icon and should not render RunnableMark overlay")
	}

	readOnUI(app, func() bool {
		tree := w.project.Get()
		layout := tree.jvmLayout.Get()
		if !tree.isJavaFileRunnable("src/main/java/com/example/MainApp.java", layout) {
			t.Error("expected MainApp.java to be runnable")
		}
		if tree.isJavaFileRunnable("src/main/java/com/example/HelperService.java", layout) {
			t.Error("expected HelperService.java not to be runnable")
		}
		if tree.isJavaFileRunnable("src/main/java/com/example/DemoBootApplication.java", layout) {
			t.Error("expected DemoBootApplication.java to be excluded from RunnableMark")
		}
		if tree.isJavaFileRunnable("src/test/java/com/example/SampleUnitTest.java", layout) {
			t.Error("expected SampleUnitTest.java to be excluded from RunnableMark")
		}
		return true
	})
}

func TestRunnerDedicatedStatusIconsAndPendingState(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.org/statusdemo\n\ngo 1.22\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

	app.WaitFor("id:folder-entries >> text:go.mod", uiWait)

	readOnUI(app, func() bool {
		tr := locales.For(w.cx)
		p := core.Palette{}
		cases := []struct {
			action string
			icon   icons.Name
			label  string
		}{
			{action: "pass", icon: icons.TestPassed, label: "Passed"},
			{action: "fail", icon: icons.TestFailed, label: "Failed"},
			{action: "skip", icon: icons.TestIgnored, label: "Skipped"},
			{action: "ignored", icon: icons.TestIgnored, label: "Skipped"},
			{action: "pending", icon: icons.TestPending, label: "Pending"},
			{action: "", icon: icons.TestPending, label: "Pending"},
			{action: "run", icon: icons.Run, label: "Running…"},
			{action: "error", icon: icons.Error, label: "Error"},
		}
		for _, tc := range cases {
			gotIcon, _, gotLabel := goTestStatusPresentation(tc.action, tr, p)
			if gotIcon != tc.icon {
				t.Errorf("goTestStatusPresentation(%q) icon = %q, want %q", tc.action, gotIcon, tc.icon)
			}
			if gotLabel != tc.label {
				t.Errorf("goTestStatusPresentation(%q) label = %q, want %q", tc.action, gotLabel, tc.label)
			}
			if gotIcon.SVG(false, 14) == nil || gotIcon.SVG(true, 14) == nil {
				t.Errorf("icon %q failed to load SVG", gotIcon)
			}
		}
		return true
	})

	var session *goExecution
	app.Post(func() {
		tree := w.project.Get()
		cfg := goRunConfig{
			ID:               "test:status-demo",
			Name:             "Status Demo",
			TypeID:           "go-test",
			WorkingDirectory: root,
			Task:             workspace.GoTask{Kind: workspace.GoTest, Directory: root, Package: "./..."},
		}
		session = &goExecution{
			executionConsole: newExecutionConsole(w.cx),
			config:           cfg,
			active:           core.NewSignal(w.cx, true),
			failed:           core.NewSignal(w.cx, false),
			pinned:           core.NewSignal(w.cx, false),
			status:           core.NewSignal(w.cx, "Running"),
			change:           core.NewSignal(w.cx, uint64(0)),
			selectedTest:     core.NewSignal(w.cx, ""),
			tests:            make(map[string]*goTestResult),
			build:            core.NewSignal(w.cx, (*goBuildResult)(nil)),
		}
		tree.executions.tabs.Set([]*goExecution{session})
		tree.executions.run.Set(session)
		tree.docks.show(runPaneID)
		session.update([]workspace.GoEvent{
			{Package: "example.org/statusdemo", Test: "TestPendingCase", Action: "pending"},
			{Package: "example.org/statusdemo", Test: "TestRunningCase", Action: "run"},
			{Package: "example.org/statusdemo", Test: "TestPassedCase", Action: "pass", Elapsed: 0.02},
			{Package: "example.org/statusdemo", Test: "TestFailedCase", Action: "fail", Elapsed: 0.05},
			{Package: "example.org/statusdemo", Test: "TestSkippedCase", Action: "skip", Elapsed: 0.01},
			{Package: "example.org/statusdemo", Test: "TestIgnoredCase", Action: "ignored", Elapsed: 0.01},
		})
	})

	expectStatus := func(testName, wantLabel string) {
		t.Helper()
		sel := "id:go-test-tree >> role:treeitem " + testName + " >> id:go-test-status"
		app.WaitUntil(uiWait, func() bool {
			return app.Exists(sel) && app.Find(sel).Props.Label == wantLabel
		})
	}
	expectStatus("TestPendingCase", "Pending")
	expectStatus("TestRunningCase", "Running…")
	expectStatus("TestPassedCase", "Passed")
	expectStatus("TestFailedCase", "Failed")
	expectStatus("TestSkippedCase", "Skipped")
	expectStatus("TestIgnoredCase", "Skipped")

	// Transition TestPendingCase -> run -> pass, and ensure late "pending" never overwrites running or terminal states.
	app.Post(func() {
		session.update([]workspace.GoEvent{
			{Package: "example.org/statusdemo", Test: "TestPendingCase", Action: "run"},
			{Package: "example.org/statusdemo", Test: "TestPendingCase", Action: "pending"},
		})
	})
	expectStatus("TestPendingCase", "Running…")

	app.Post(func() {
		session.update([]workspace.GoEvent{
			{Package: "example.org/statusdemo", Test: "TestPendingCase", Action: "pass", Elapsed: 0.03},
			{Package: "example.org/statusdemo", Test: "TestPendingCase", Action: "pending"},
		})
	})
	expectStatus("TestPendingCase", "Passed")
}
