package workbench

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestTargetDirVisibleInProjectTreeWithExcludedStyleAndSearchIsolated(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "pom.xml", `<project>
  <groupId>com.example</groupId>
  <artifactId>demo-parent</artifactId>
  <version>1.0.0</version>
  <packaging>pom</packaging>
  <modules>
    <module>service-app</module>
  </modules>
</project>
`)
	writeSearchFixture(t, root, "service-app/pom.xml", `<project>
  <parent>
    <groupId>com.example</groupId>
    <artifactId>demo-parent</artifactId>
    <version>1.0.0</version>
  </parent>
  <artifactId>service-app</artifactId>
</project>
`)
	javaBody := "package com.example;\npublic class Demo {\n    public int issue159Needle(int x) {\n        int y = x * 3 + 7;\n        if (y > 10) { return y - 10; }\n        return y + 5;\n    }\n}\n"
	writeSearchFixture(t, root, "service-app/src/main/java/com/example/Demo.java", javaBody)
	writeSearchFixture(t, root, "service-app/target/classes/com/example/Demo.java", javaBody)
	writeSearchFixture(t, root, "target/root-build.txt", "issue159Needle\n")
	writeSearchFixture(t, root, "node_modules/pkg/index.js", "const issue159Needle = 1;\n")
	writeSearchFixture(t, root, ".git/config", "[core]\n\trepositoryformatversion = 0\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1240, 780))

	// Both root target/ and node_modules/ render in the Project Tree while .git stays hidden.
	app.WaitFor("id:folder-entries >> text:target", uiWait)
	app.WaitFor("id:folder-entries >> text:node_modules", uiWait)
	app.WaitFor("id:folder-entries >> text:service-app", uiWait)
	if app.Exists("id:folder-entries >> text:.git") {
		t.Fatal(".git should remain hidden in the Project Tree")
	}

	// Expand service-app and assert service-app/target actually renders in id:folder-entries
	// with excluded styling (ExcludeRoot dimmed + muted text).
	app.Post(func() {
		tree := w.project.Get()
		tree.read("service-app")
		tree.expanded.Set([]string{".", "service-app" + string(filepath.Separator)})
	})
	app.WaitUntil(uiWait, func() bool {
		var ok bool
		readOnUI(app, func() bool {
			tree := w.project.Get()
			dir := tree.dirs["service-app"]
			if dir == nil {
				return false
			}
			for _, item := range tree.children("service-app", map[string]bool{".": true, "service-app": true}, locales.For(w.cx)) {
				if item.Label == "target" {
					layout := tree.jvmLayout.Get()
					icon, dimmed := tree.projectTreeJVMIcon(item.ID, true, layout)
					ok = icon == icons.ExcludeRoot && dimmed && tree.isExcludedFolderOrInside(item.ID, layout)
					return true
				}
			}
			return false
		})
		return ok
	})

	// Non-JVM exclude patterns (e.g. node_modules) also get excluded styling.
	var nodeModulesExcluded bool
	readOnUI(app, func() bool {
		tree := w.project.Get()
		nodeModulesExcluded = tree.isExcludedFolderOrInside("node_modules/", tree.jvmLayout.Get())
		return true
	})
	if !nodeModulesExcluded {
		t.Fatal("node_modules should be styled as excluded in Project Tree")
	}

	// Expanding an excluded directory containing .java files must not enqueue Java classification.
	excludedJavaDir := filepath.Join("service-app", "target", "classes", "com", "example")
	app.Post(func() {
		tree := w.project.Get()
		tree.read(excludedJavaDir)
	})
	app.WaitUntil(uiWait, func() bool {
		var loaded bool
		readOnUI(app, func() bool {
			loaded = w.project.Get().dirs[excludedJavaDir] != nil
			return true
		})
		return loaded
	})
	readOnUI(app, func() bool {
		tree := w.project.Get()
		excludedJavaFile := filepath.ToSlash(filepath.Join(excludedJavaDir, "Demo.java"))
		if _, cached := tree.jvmFiles[excludedJavaFile]; cached {
			t.Fatalf("excluded Java file %q was unexpectedly classified", excludedJavaFile)
		}
		if tree.jvmPending[excludedJavaFile] {
			t.Fatalf("excluded Java file %q was unexpectedly enqueued for classification", excludedJavaFile)
		}
		return true
	})

	// Find in Files must still exclude target/ and node_modules/ contents.
	app.Key("mod+shift+f")
	app.WaitFor(projectFindQuery, uiWait)
	app.Type(projectFindQuery, "issue159Needle")
	waitSearchCount(app, "1 results in 1 files")
	app.WaitFor("id:find-matches >> text:Demo.java", uiWait)

	// Duplicates must still exclude target/ copies (scope to *.java so pom.xml parent coords are ignored).
	var report workspace.DuplicateReport
	var dupErr error
	readOnUI(app, func() bool {
		report, dupErr = w.project.Get().root.LocateDuplicates(context.Background(), workspace.ProjectTextQuery{Mask: "*.java"}, nil, workspace.DuplicateOptions{MinTokens: 8})
		return true
	})
	if dupErr != nil {
		t.Fatal(dupErr)
	}
	if len(report.Groups) != 0 {
		t.Fatalf("LocateDuplicates found %d groups with target/ copies, want 0: %+v", len(report.Groups), report.Groups)
	}
}

func TestBuildCompletionRefreshesProjectTreeWithoutFocusSwitch(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "pom.xml", `<project>
  <groupId>com.example</groupId>
  <artifactId>build-refresh-demo</artifactId>
  <version>1.0.0</version>
  <packaging>pom</packaging>
  <modules>
    <module>service-app</module>
  </modules>
</project>
`)
	writeSearchFixture(t, root, "service-app/pom.xml", `<project>
  <parent>
    <groupId>com.example</groupId>
    <artifactId>build-refresh-demo</artifactId>
    <version>1.0.0</version>
  </parent>
  <artifactId>service-app</artifactId>
</project>
`)
	writeSearchFixture(t, root, "service-app/src/main/java/App.java", "public class App {}\n")

	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:folder-entries >> text:service-app", uiWait)
	app.Post(func() {
		tree := w.project.Get()
		tree.read("service-app")
		tree.expanded.Set([]string{".", "service-app" + string(filepath.Separator)})
	})
	app.WaitFor("id:folder-entries >> text:src", uiWait)
	if app.Exists("id:folder-entries >> text:target") {
		t.Fatal("target should not exist before build runs")
	}

	// Simulate `startMavenGoalForModule` (TypeID: "maven", empty BuildTool) creating
	// service-app/target/classes without any OS window focus transition.
	app.Post(func() {
		tree := w.project.Get()
		cfg := goRunConfig{
			ID:               "maven-tool:service-app:compile",
			Name:             "service-app [compile]",
			TypeID:           "maven",
			ModuleDir:        "service-app",
			Executable:       "mvn",
			ArgumentsText:    "-pl service-app compile",
			WorkingDirectory: ".",
		}
		w.startExecutionTask(tree, cfg, func(_ context.Context, _ func(workspace.GoEvent)) (func(), error) {
			outFile := filepath.Join(root, "service-app", "target", "classes", "App.class")
			if err := os.MkdirAll(filepath.Dir(outFile), 0o755); err != nil {
				return nil, err
			}
			return nil, os.WriteFile(outFile, []byte("compiled"), 0o600)
		})
	})

	// Newly generated target/ appears in id:folder-entries automatically without focus switch.
	app.WaitFor("id:folder-entries >> text:target", uiWait)

	// Expand service-app/target and its child classes dir, then run a simulated `mvn clean`
	// removing service-app/target: the tree must drop target and descendant caches cleanly
	// without emitting any notification error.
	targetRel := filepath.Join("service-app", "target")
	classesRel := filepath.Join(targetRel, "classes")
	app.Post(func() {
		tree := w.project.Get()
		tree.read(targetRel)
		tree.read(classesRel)
		tree.expanded.Set([]string{
			".",
			"service-app" + string(filepath.Separator),
			targetRel + string(filepath.Separator),
			classesRel + string(filepath.Separator),
		})
	})
	app.WaitFor("id:folder-entries >> text:classes", uiWait)
	app.WaitUntil(uiWait, func() bool {
		var cached bool
		readOnUI(app, func() bool {
			tree := w.project.Get()
			cached = tree.dirs[targetRel] != nil && tree.dirs[classesRel] != nil
			return true
		})
		return cached
	})

	app.Post(func() {
		tree := w.project.Get()
		cfg := goRunConfig{
			ID:               "maven-tool:service-app:clean",
			Name:             "service-app [clean]",
			TypeID:           "maven",
			ModuleDir:        "service-app",
			Executable:       "mvn",
			ArgumentsText:    "-pl service-app clean",
			WorkingDirectory: ".",
		}
		w.startExecutionTask(tree, cfg, func(_ context.Context, _ func(workspace.GoEvent)) (func(), error) {
			return nil, os.RemoveAll(filepath.Join(root, "service-app", "target"))
		})
	})
	app.WaitForGone("id:folder-entries >> text:target", uiWait)
	readOnUI(app, func() bool {
		tree := w.project.Get()
		if got := len(tree.notifications.items.Get()); got != 0 {
			t.Fatalf("removing an expanded target directory during clean emitted %d notification(s): %+v", got, tree.notifications.items.Get())
		}
		for key := range tree.dirs {
			if pathEqualsOrDescendant(key, targetRel) {
				t.Fatalf("stale cached directory %q remained in tree.dirs after clean", key)
			}
		}
		for _, id := range tree.expanded.Get() {
			if pathEqualsOrDescendant(id, targetRel) {
				t.Fatalf("stale expanded entry %q remained in tree.expanded after clean", id)
			}
		}
		return true
	})
}

func TestReloadAllFromDiskQuietlyPrunesDeletedExpandedDirAndDescendants(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "service-app/target/classes/App.class", "compiled")

	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:folder-entries >> text:service-app", uiWait)

	targetRel := filepath.Join("service-app", "target")
	classesRel := filepath.Join(targetRel, "classes")
	app.Post(func() {
		tree := w.project.Get()
		tree.read("service-app")
		tree.read(targetRel)
		tree.read(classesRel)
		tree.expanded.Set([]string{
			".",
			"service-app" + string(filepath.Separator),
			targetRel + string(filepath.Separator),
			classesRel + string(filepath.Separator),
		})
	})
	app.WaitFor("id:folder-entries >> text:App.class", uiWait)
	app.WaitUntil(uiWait, func() bool {
		var cached bool
		readOnUI(app, func() bool {
			tree := w.project.Get()
			cached = tree.dirs[targetRel] != nil && tree.dirs[classesRel] != nil
			return true
		})
		return cached
	})

	// Externally delete the expanded target directory and trigger Reload from Disk (w.syncProject).
	if err := os.RemoveAll(filepath.Join(root, "service-app", "target")); err != nil {
		t.Fatal(err)
	}
	app.Post(func() {
		w.syncProject(w.project.Get())
	})
	app.WaitForGone("id:folder-entries >> text:target", uiWait)
	app.WaitUntil(uiWait, func() bool {
		var done bool
		readOnUI(app, func() bool {
			done = !w.project.Get().syncing
			return true
		})
		return done
	})

	readOnUI(app, func() bool {
		tree := w.project.Get()
		if got := len(tree.notifications.items.Get()); got != 0 {
			t.Fatalf("Reload from Disk on externally deleted target/ emitted %d notification(s): %+v", got, tree.notifications.items.Get())
		}
		for key := range tree.dirs {
			if pathEqualsOrDescendant(key, targetRel) {
				t.Fatalf("stale cached directory %q remained in tree.dirs after Reload from Disk", key)
			}
		}
		for _, id := range tree.expanded.Get() {
			if pathEqualsOrDescendant(id, targetRel) {
				t.Fatalf("stale expanded entry %q remained in tree.expanded after Reload from Disk", id)
			}
		}
		return true
	})
}

func TestBuildCompletionRefreshesBatchesMultipleExpandedDirsSingleRevisionBump(t *testing.T) {
	root := t.TempDir()
	expanded := []string{"."}
	dirNames := make([]string, 0, 9)
	for i := 1; i <= 9; i++ {
		name := fmt.Sprintf("dir%02d", i)
		dirNames = append(dirNames, name)
		writeSearchFixture(t, root, name+"/file.txt", "ok\n")
		expanded = append(expanded, name+string(filepath.Separator))
	}

	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:folder-entries >> text:dir01", uiWait)
	app.Post(func() {
		tree := w.project.Get()
		tree.expanded.Set(expanded)
		tree.readDirsBatch(dirNames)
	})
	app.WaitUntil(uiWait, func() bool {
		var allLoaded bool
		readOnUI(app, func() bool {
			tree := w.project.Get()
			for _, name := range dirNames {
				if tree.dirs[name] == nil {
					return false
				}
			}
			allLoaded = true
			return true
		})
		return allLoaded
	})
	app.Settle()

	var revBefore int
	readOnUI(app, func() bool {
		revBefore = w.project.Get().revision.Get()
		return true
	})

	app.Post(func() {
		tree := w.project.Get()
		cfg := goRunConfig{
			ID:               "maven-tool::compile",
			Name:             "demo [compile]",
			TypeID:           "maven",
			Executable:       "mvn",
			ArgumentsText:    "compile",
			WorkingDirectory: ".",
		}
		w.startExecutionTask(tree, cfg, func(_ context.Context, _ func(workspace.GoEvent)) (func(), error) {
			outFile := filepath.Join(root, "target", "out.txt")
			if err := os.MkdirAll(filepath.Dir(outFile), 0o755); err != nil {
				return nil, err
			}
			return nil, os.WriteFile(outFile, []byte("built"), 0o600)
		})
	})
	app.WaitFor("id:folder-entries >> text:target", uiWait)
	app.Settle()

	var revAfter int
	readOnUI(app, func() bool {
		revAfter = w.project.Get().revision.Get()
		return true
	})
	if delta := revAfter - revBefore; delta < 1 || delta > 1 {
		t.Fatalf("post-build refresh across 9 expanded directories bumped tree.revision by %d (from %d to %d), want exactly 1", delta, revBefore, revAfter)
	}
}

func TestBuildCompletionRefreshesTriggerMatrix(t *testing.T) {
	tests := []struct {
		name   string
		build  bool
		config goRunConfig
		want   bool
	}{
		{name: "explicit build flag", build: true, want: true},
		{name: "maven-java build tool", config: goRunConfig{BuildTool: "maven-java"}, want: true},
		{name: "gradle-java build tool", config: goRunConfig{BuildTool: "gradle-java"}, want: true},
		{name: "java-app build tool", config: goRunConfig{BuildTool: "java-app"}, want: true},
		{name: "java-test build tool", config: goRunConfig{BuildTool: "java-test"}, want: true},
		{name: "maven type", config: goRunConfig{TypeID: "maven"}, want: true},
		{name: "gradle type", config: goRunConfig{TypeID: "gradle"}, want: true},
		{name: "junit type", config: goRunConfig{TypeID: "junit"}, want: true},
		{name: "cargo-run type", config: goRunConfig{TypeID: "cargo-run"}, want: true},
		{name: "cargo-test type", config: goRunConfig{TypeID: "cargo-test"}, want: true},
		{name: "zig-run type", config: goRunConfig{TypeID: "zig-run"}, want: true},
		{name: "zig-test type", config: goRunConfig{TypeID: "zig-test"}, want: true},
		{name: "dotnet-project type", config: goRunConfig{TypeID: "dotnet-project"}, want: true},
		{name: "dotnet-test type", config: goRunConfig{TypeID: "dotnet-test"}, want: true},
		{name: "dotnet-publish type", config: goRunConfig{TypeID: "dotnet-publish"}, want: true},
		{name: "swift-run type", config: goRunConfig{TypeID: "swift-run"}, want: true},
		{name: "swift-test type", config: goRunConfig{TypeID: "swift-test"}, want: true},
		{name: "xcode-build type", config: goRunConfig{TypeID: "xcode-build"}, want: true},
		{name: "unreal-build type", config: goRunConfig{TypeID: "unreal-build"}, want: true},
		{name: "mvn executable", config: goRunConfig{Executable: "/usr/local/bin/mvn"}, want: true},
		{name: "mvnw.cmd executable", config: goRunConfig{Executable: "mvnw.cmd"}, want: true},
		{name: "gradlew.bat executable", config: goRunConfig{Executable: "gradlew.bat"}, want: true},
		{name: "cargo.exe executable", config: goRunConfig{Executable: "cargo.exe"}, want: true},
		{name: "zig executable", config: goRunConfig{Executable: "zig"}, want: true},
		{name: "zig.exe executable", config: goRunConfig{Executable: "zig.exe"}, want: true},
		{name: "dotnet executable", config: goRunConfig{Executable: "dotnet"}, want: true},
		{name: "dotnet.exe executable", config: goRunConfig{Executable: "dotnet.exe"}, want: true},
		{name: "python run ignored", config: goRunConfig{TypeID: "python", Executable: "python3"}, want: false},
		{name: "node run ignored", config: goRunConfig{TypeID: "node", Executable: "node"}, want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldRefreshProjectTreeAfterExecution(tc.build, tc.config); got != tc.want {
				t.Errorf("shouldRefreshProjectTreeAfterExecution(%v, %+v) = %v, want %v", tc.build, tc.config, got, tc.want)
			}
		})
	}
}

func TestProjectEntryContextMenuReloadFromDiskAndKeymapShortcut(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "sub/existing.txt", "hello\n")

	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:folder-entries >> text:sub", uiWait)
	app.Post(func() {
		tree := w.project.Get()
		tree.read("sub")
		tree.expanded.Set([]string{".", "sub" + string(filepath.Separator)})
	})
	app.WaitFor("id:folder-entries >> text:existing.txt", uiWait)

	// 1. Right-click a directory node -> Reload from Disk picks up a new nested directory.
	if err := os.MkdirAll(filepath.Join(root, "sub", "nested-dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	app.RightClick("id:folder-entries >> text:sub")
	chooseWorkbenchMenu(app, "Reload from Disk")
	app.WaitFor("id:folder-entries >> text:nested-dir", uiWait)

	// 2. Right-click the project root node -> Reload from Disk picks up a new root target/ dir.
	if err := os.MkdirAll(filepath.Join(root, "target"), 0o755); err != nil {
		t.Fatal(err)
	}
	app.RightClick("id:folder-entries >> text:" + filepath.Base(root))
	chooseWorkbenchMenu(app, "Reload from Disk")
	app.WaitFor("id:folder-entries >> text:target", uiWait)

	// 3. Pressing the default IntelliJ macOS shortcut (meta+alt+y) triggers project.refresh.
	if err := os.MkdirAll(filepath.Join(root, "from-shortcut"), 0o755); err != nil {
		t.Fatal(err)
	}
	app.Key("meta+alt+y")
	app.WaitFor("id:folder-entries >> text:from-shortcut", uiWait)
}

func TestKeymapPresetsBindProjectRefreshWithoutDeadReloadIDs(t *testing.T) {
	for profile, bindings := range keymapPresetBindings {
		if _, dead := bindings["project.reloadFromDisk"]; dead {
			t.Errorf("preset %q still contains dead action ID project.reloadFromDisk", profile)
		}
		if _, dead := bindings["file.reloadFromDisk"]; dead {
			t.Errorf("preset %q still contains dead action ID file.reloadFromDisk", profile)
		}
	}
	for _, tc := range []struct {
		profile string
		want    []string
	}{
		{keymapIntelliJMacOS, []string{"meta+alt+y"}},
		{keymapIntelliJWindows, []string{"ctrl+alt+y"}},
		{keymapVSCodeMacOS, []string{}},
		{keymapVSCodeWindows, []string{}},
		{keymapEclipseMacOS, []string{}},
		{keymapEclipseWindows, []string{}},
	} {
		got, ok := keymapProfileShortcuts(tc.profile, refreshProjectID)
		if !ok || !slices.Equal(got, tc.want) {
			t.Errorf("keymapProfileShortcuts(%q, %q) = (%v, %v), want (%v, true)", tc.profile, refreshProjectID, got, ok, tc.want)
		}
	}
	if got := ideaKeymapActions["Synchronize"]; got != refreshProjectID {
		t.Errorf("ideaKeymapActions[Synchronize] = %q, want %q", got, refreshProjectID)
	}
}
