package workbench

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/remoteserver"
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
		{name: "manual java application default BuildBeforeRun", config: goRunConfig{TypeID: "application", Name: "Demo", ArgumentsText: "com.example.Main"}, want: true},
		{name: "manual spring-boot default BuildBeforeRun", config: goRunConfig{TypeID: "spring-boot", Name: "DemoBoot", ArgumentsText: "com.example.DemoApp"}, want: true},
		{name: "java application with BuildPolicy noBuild", config: goRunConfig{TypeID: "application", BuildTool: "maven-java", BuildPolicy: "noBuild", ArgumentsText: "com.example.Main"}, want: false},
		{name: "manual java application with BuildPolicy noBuild", config: goRunConfig{TypeID: "application", BuildPolicy: "noBuild", ArgumentsText: "com.example.Main"}, want: false},
		{name: "spring-boot with BuildPolicy noBuild", config: goRunConfig{TypeID: "spring-boot", BuildTool: "maven-java", BuildPolicy: "noBuild"}, want: false},
		{name: "java single file JEP 330", config: goRunConfig{TypeID: "application", BuildTool: "java-single-file", ArgumentsText: "Scratch.java"}, want: false},
		{name: "maven-java build tool", config: goRunConfig{BuildTool: "maven-java"}, want: true},
		{name: "gradle-java build tool", config: goRunConfig{BuildTool: "gradle-java"}, want: true},
		{name: "java-app build tool", config: goRunConfig{BuildTool: "java-app"}, want: true},
		{name: "java-test build tool", config: goRunConfig{BuildTool: "java-test"}, want: true},
		{name: "maven compile", config: goRunConfig{TypeID: "maven", Executable: "mvn", ArgumentsText: "-pl service-app compile"}, want: true},
		{name: "maven default goal", config: goRunConfig{TypeID: "maven"}, want: true},
		{name: "maven version ignored", config: goRunConfig{TypeID: "maven", Executable: "mvn", ArgumentsText: "--version"}, want: false},
		{name: "gradle build", config: goRunConfig{TypeID: "gradle", Executable: "gradle", ArgumentsText: "build"}, want: true},
		{name: "gradle version ignored", config: goRunConfig{TypeID: "gradle", Executable: "gradle", ArgumentsText: "--version"}, want: false},
		{name: "junit type", config: goRunConfig{TypeID: "junit"}, want: true},
		{name: "junit noBuild ignored", config: goRunConfig{TypeID: "junit", BuildPolicy: "noBuild"}, want: false},
		{name: "npm:build script via args", config: goRunConfig{ID: "npm:build", TypeID: "npm", Executable: "npm", ArgumentsText: "run build"}, want: true},
		{name: "npm:build script via params", config: goRunConfig{TypeID: "npm", Params: map[string]string{"packageManager": "npm", "command": "run", "script": "build"}}, want: true},
		{name: "npm:dev script ignored", config: goRunConfig{ID: "npm:dev", TypeID: "npm", Executable: "npm", ArgumentsText: "run dev"}, want: false},
		{name: "npm:start ignored", config: goRunConfig{ID: "npm:start", TypeID: "npm", Executable: "npm", ArgumentsText: "start"}, want: false},
		{name: "generic go build ./...", config: goRunConfig{TypeID: "generic", Executable: "go", ArgumentsText: "build ./..."}, want: true},
		{name: "shell go build ./...", config: goRunConfig{TypeID: "shell", Params: map[string]string{"mode": "command", "command": "go", "args": "build ./..."}}, want: true},
		{name: "generic go version ignored", config: goRunConfig{TypeID: "generic", Executable: "go", ArgumentsText: "version"}, want: false},
		{name: "cargo-run default args", config: goRunConfig{TypeID: "cargo-run"}, want: true},
		{name: "cargo-test default args", config: goRunConfig{TypeID: "cargo-test"}, want: true},
		{name: "cargo --version on cargo-run ignored", config: goRunConfig{TypeID: "cargo-run", Executable: "cargo", ArgumentsText: "--version"}, want: false},
		{name: "cargo --version generic ignored", config: goRunConfig{TypeID: "generic", Executable: "cargo", ArgumentsText: "--version"}, want: false},
		{name: "cargo.exe build", config: goRunConfig{Executable: "cargo.exe", ArgumentsText: "build"}, want: true},
		{name: "zig-run default args", config: goRunConfig{TypeID: "zig-run"}, want: true},
		{name: "zig-test default args", config: goRunConfig{TypeID: "zig-test"}, want: true},
		{name: "zig version ignored", config: goRunConfig{Executable: "zig", ArgumentsText: "version"}, want: false},
		{name: "zig.exe build", config: goRunConfig{Executable: "zig.exe", ArgumentsText: "build"}, want: true},
		{name: "dotnet-project type", config: goRunConfig{TypeID: "dotnet-project"}, want: true},
		{name: "dotnet-test type", config: goRunConfig{TypeID: "dotnet-test"}, want: true},
		{name: "dotnet-test --no-build ignored", config: goRunConfig{TypeID: "dotnet-test", ArgumentsText: "--no-build"}, want: false},
		{name: "dotnet-publish type", config: goRunConfig{TypeID: "dotnet-publish"}, want: true},
		{name: "dotnet --info generic ignored", config: goRunConfig{TypeID: "generic", Executable: "dotnet", ArgumentsText: "--info"}, want: false},
		{name: "dotnet.exe build", config: goRunConfig{Executable: "dotnet.exe", ArgumentsText: "build"}, want: true},
		{name: "swift-run default args", config: goRunConfig{TypeID: "swift-run"}, want: true},
		{name: "swift-test default args", config: goRunConfig{TypeID: "swift-test"}, want: true},
		{name: "swift --version ignored", config: goRunConfig{Executable: "swift", ArgumentsText: "--version"}, want: false},
		{name: "xcode-build type", config: goRunConfig{TypeID: "xcode-build"}, want: true},
		{name: "unreal-build type", config: goRunConfig{TypeID: "unreal-build"}, want: true},
		{name: "mvn executable compile", config: goRunConfig{Executable: "/usr/local/bin/mvn", ArgumentsText: "compile"}, want: true},
		{name: "mvnw.cmd executable package", config: goRunConfig{Executable: "mvnw.cmd", ArgumentsText: "package"}, want: true},
		{name: "gradlew.bat executable assemble", config: goRunConfig{Executable: "gradlew.bat", ArgumentsText: "assemble"}, want: true},
		{name: "before launch build on node", config: goRunConfig{TypeID: "node", Executable: "node", BeforeLaunch: []runBeforeLaunchTask{{Kind: "build"}}}, want: true},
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

func startInProcessRemoteServer(t *testing.T, remoteRoot string) *workspace.RemoteGoServer {
	t.Helper()
	clientToServerR, clientToServerW := io.Pipe()
	serverToClientR, serverToClientW := io.Pipe()
	serveDone := make(chan error, 1)
	go func() {
		defer serverToClientW.Close()
		serveDone <- remoteserver.Serve(clientToServerR, serverToClientW)
	}()
	sessionCtx, sessionCancel := context.WithCancel(context.Background())
	server, err := workspace.ConnectRemoteGoServerStream(sessionCtx, clientToServerW, serverToClientR)
	if err != nil {
		sessionCancel()
		t.Fatalf("connect in-process remote RPC server: %v", err)
	}
	openCtx, openCancel := context.WithTimeout(sessionCtx, 10*time.Second)
	_, err = server.OpenProject(openCtx, remoteRoot)
	openCancel()
	if err != nil {
		_ = server.Close()
		sessionCancel()
		t.Fatalf("open in-process remote project: %v", err)
	}
	t.Cleanup(func() {
		_ = server.Close()
		sessionCancel()
		_ = clientToServerR.Close()
		_ = serverToClientR.Close()
		<-serveDone
	})
	return server
}

// P1-1(a): pause old read on target/classes -> collapse -> delete target & reload
// -> recreate target -> release old batch (confirm zero backfill & zero extra revision bump).
func TestReloadAllFromDiskPrunedSubtreeBlocksStaleDescendantBackfill(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "target/classes/Old.class", "old")

	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:folder-entries >> text:target", uiWait)

	classesRel := filepath.Join("target", "classes")
	app.Post(func() {
		tree := w.project.Get()
		tree.expanded.Set([]string{".", "target" + string(filepath.Separator), classesRel + string(filepath.Separator)})
		tree.readDirsBatch([]string{"target", classesRel})
	})
	app.WaitUntil(uiWait, func() bool {
		var ready bool
		readOnUI(app, func() bool {
			tree := w.project.Get()
			ready = tree.dirs["target"] != nil && tree.dirs[classesRel] != nil
			return true
		})
		return ready
	})

	// Capture an in-flight read of target/classes started BEFORE collapse and deletion.
	var staleSeq uint64
	var staleClassesDir *workspace.Folder
	readOnUI(app, func() bool {
		tree := w.project.Get()
		staleSeq = tree.nextDirReadSeq(classesRel)
		var err error
		staleClassesDir, err = tree.root.List(classesRel)
		if err != nil {
			t.Fatalf("list target/classes before delete: %v", err)
		}
		// Collapse target/classes so reload of target does not re-read target/classes directly.
		tree.expanded.Set([]string{".", "target" + string(filepath.Separator)})
		return true
	})

	// Delete target/ on disk and reload.
	if err := os.RemoveAll(filepath.Join(root, "target")); err != nil {
		t.Fatal(err)
	}
	app.Post(func() {
		w.project.Get().readDirsBatch([]string{".", "target"})
	})
	app.WaitUntil(uiWait, func() bool {
		var pruned bool
		readOnUI(app, func() bool {
			tree := w.project.Get()
			pruned = tree.dirs["target"] == nil && tree.dirs[classesRel] == nil
			return true
		})
		return pruned
	})

	// Recreate target/classes with new content and reload target only (target/classes stays collapsed).
	writeSearchFixture(t, root, "target/classes/New.class", "new")
	app.Post(func() {
		w.project.Get().readDirsBatch([]string{".", "target"})
	})
	app.WaitUntil(uiWait, func() bool {
		var loaded bool
		readOnUI(app, func() bool {
			tree := w.project.Get()
			loaded = tree.dirs["target"] != nil
			return true
		})
		return loaded
	})
	app.Settle()

	// Release the paused old read of target/classes: must be strictly rejected
	// with zero backfill into tree.dirs[classesRel] and zero extra revision bump.
	var revBefore, revAfter int
	var backfilled bool
	readOnUI(app, func() bool {
		tree := w.project.Get()
		revBefore = tree.revision.Get()
		tree.applyDirBatchResults([]dirBatchResult{{path: classesRel, id: staleSeq, dir: staleClassesDir}})
		revAfter = tree.revision.Get()
		backfilled = tree.dirs[classesRel] != nil
		return true
	})
	if backfilled {
		t.Fatalf("stale pre-prune read backfilled tree.dirs[%q]", classesRel)
	}
	if revAfter != revBefore {
		t.Fatalf("stale pre-prune read bumped tree.revision from %d to %d, want 0 delta", revBefore, revAfter)
	}

	// A fresh read started AFTER the prune must still succeed and load New.class.
	app.Post(func() {
		w.project.Get().read(classesRel)
	})
	app.WaitUntil(uiWait, func() bool {
		var ok bool
		readOnUI(app, func() bool {
			dir := w.project.Get().dirs[classesRel]
			ok = dir != nil && len(dir.Entries) == 1 && dir.Entries[0].Name() == "New.class"
			return true
		})
		return ok
	})
}

// P1-1(b): real in-process RPC reading deleted target triggers 0 Error notifications
// and clears dirs["target"] / dirs["target/classes"].
func TestRemoteRPCReloadQuietlyPrunesDeletedTargetDir(t *testing.T) {
	remoteRoot := t.TempDir()
	writeSearchFixture(t, remoteRoot, "pom.xml", "<project/>\n")
	writeSearchFixture(t, remoteRoot, "target/classes/App.class", "compiled")

	server := startInProcessRemoteServer(t, remoteRoot)
	cacheRoot := t.TempDir()
	session := &remoteProjectSession{
		server:     server,
		cacheRoot:  cacheRoot,
		remotePath: remoteRoot,
		baselines:  make(map[string]string),
		watches:    make(map[string]context.CancelFunc),
		protected:  make(map[string]bool),
		ports:      make(map[int]remotePortHandle),
		trusted:    true,
		trustKnown: true,
	}
	if err := session.materialize(context.Background(), nil); err != nil {
		t.Fatalf("materialize remote cache: %v", err)
	}

	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, cacheRoot)
	})
	app.WaitFor("id:folder-entries >> text:target", uiWait)
	t.Cleanup(func() { app.Post(func() { session.close() }) })

	classesRel := filepath.Join("target", "classes")
	app.Post(func() {
		tree := w.project.Get()
		session.attach(tree)
		tree.expanded.Set([]string{".", "target" + string(filepath.Separator), classesRel + string(filepath.Separator)})
		tree.readDirsBatch([]string{"target", classesRel})
	})
	app.WaitUntil(uiWait, func() bool {
		var loaded bool
		readOnUI(app, func() bool {
			tree := w.project.Get()
			loaded = tree.dirs["target"] != nil && tree.dirs[classesRel] != nil
			return true
		})
		return loaded
	})
	app.Settle()

	// Delete target/ on the remote host and reload over real JSON-RPC.
	if err := os.RemoveAll(filepath.Join(remoteRoot, "target")); err != nil {
		t.Fatal(err)
	}
	app.Post(func() {
		w.project.Get().readDirsBatch([]string{".", "target", classesRel})
	})
	app.WaitUntil(uiWait, func() bool {
		var cleared bool
		readOnUI(app, func() bool {
			tree := w.project.Get()
			cleared = tree.dirs["target"] == nil && tree.dirs[classesRel] == nil
			return true
		})
		return cleared
	})
	app.Settle()

	readOnUI(app, func() bool {
		tree := w.project.Get()
		if got := len(tree.notifications.items.Get()); got != 0 {
			t.Fatalf("remote RPC reload of deleted target/ emitted %d notification(s): %+v", got, tree.notifications.items.Get())
		}
		if errText := w.folderError.Get(); errText != "" {
			t.Fatalf("remote RPC reload of deleted target/ set folderError = %q", errText)
		}
		if tree.dirs["target"] != nil || tree.dirs[classesRel] != nil {
			t.Fatalf("expected target and target/classes to be cleared from tree.dirs")
		}
		return true
	})
}

// P1-2(a): 4 expanded empty modules generating dist/out compact chains must apply
// in a single batched revision bump (no per-directory prefetchCompactChild fan-out).
func TestBuildCompletionRefreshesCompactMiddleDirsBatchedSingleRevision(t *testing.T) {
	root := t.TempDir()
	expanded := []string{"."}
	mods := []string{"mod1", "mod2", "mod3", "mod4"}
	for _, mod := range mods {
		if err := os.MkdirAll(filepath.Join(root, mod), 0o755); err != nil {
			t.Fatal(err)
		}
		expanded = append(expanded, mod+string(filepath.Separator))
	}

	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:folder-entries >> text:mod1", uiWait)
	app.Post(func() {
		w.projectCompactFolders.Set(true)
		tree := w.project.Get()
		tree.expanded.Set(expanded)
		tree.readDirsBatch(mods)
	})
	app.WaitUntil(uiWait, func() bool {
		var loaded bool
		readOnUI(app, func() bool {
			tree := w.project.Get()
			for _, mod := range mods {
				if tree.dirs[mod] == nil {
					return false
				}
			}
			loaded = true
			return true
		})
		return loaded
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
			Name:             "multi-mod [compile]",
			TypeID:           "maven",
			Executable:       "mvn",
			ArgumentsText:    "compile",
			WorkingDirectory: ".",
		}
		w.startExecutionTask(tree, cfg, func(_ context.Context, _ func(workspace.GoEvent)) (func(), error) {
			for _, mod := range mods {
				outFile := filepath.Join(root, mod, "dist", "out", "bundle.js")
				if err := os.MkdirAll(filepath.Dir(outFile), 0o755); err != nil {
					return nil, err
				}
				if err := os.WriteFile(outFile, []byte("ok\n"), 0o600); err != nil {
					return nil, err
				}
			}
			return nil, nil
		})
	})
	app.WaitUntil(uiWait, func() bool {
		var allPrefetched bool
		readOnUI(app, func() bool {
			tree := w.project.Get()
			for _, mod := range mods {
				if tree.dirs[filepath.Join(mod, "dist")] == nil || tree.dirs[filepath.Join(mod, "dist", "out")] == nil {
					return false
				}
			}
			allPrefetched = true
			return true
		})
		return allPrefetched
	})
	app.Settle()

	var revAfter int
	readOnUI(app, func() bool {
		revAfter = w.project.Get().revision.Get()
		return true
	})
	if delta := revAfter - revBefore; delta != 1 {
		t.Fatalf("compact-child post-build refresh across 4 modules bumped tree.revision by %d (%d -> %d), want exactly 1", delta, revBefore, revAfter)
	}

	// An unchanged re-read must produce 0 revision bumps.
	app.Post(func() {
		w.project.Get().readDirsBatch(append([]string{"."}, mods...))
	})
	app.Settle()
	var revUnchanged int
	readOnUI(app, func() bool {
		revUnchanged = w.project.Get().revision.Get()
		return true
	})
	if revUnchanged != revAfter {
		t.Fatalf("unchanged readDirsBatch bumped tree.revision from %d to %d, want 0 delta", revAfter, revUnchanged)
	}
}

type gatedRemoteServiceFixture struct {
	*remoteProjectServiceFixture
	onList func(ctx context.Context, directory string) ([]remoteserver.DirectoryEntry, error)
}

func (g *gatedRemoteServiceFixture) ListDirectory(ctx context.Context, directory string) ([]remoteserver.DirectoryEntry, error) {
	if g.onList != nil {
		return g.onList(ctx, directory)
	}
	return g.remoteProjectServiceFixture.ListDirectory(ctx, directory)
}

// P1-2(b): a paused stale remote batch must never delete newly synced target/ from local mirror cache.
func TestRemoteStaleBatchCannotClobberNewTargetInLocalCache(t *testing.T) {
	cacheRoot := t.TempDir()
	base := &remoteProjectServiceFixture{
		entries: map[string][]remoteserver.DirectoryEntry{
			".": {{Name: "pom.xml", Path: "pom.xml"}},
		},
		files: map[string][]byte{
			"pom.xml": []byte("<project/>\n"),
		},
	}
	staleEntered := make(chan struct{})
	releaseStale := make(chan struct{})
	var listCallsMu sync.Mutex
	listCalls := 0
	service := &gatedRemoteServiceFixture{
		remoteProjectServiceFixture: base,
		onList: func(ctx context.Context, directory string) ([]remoteserver.DirectoryEntry, error) {
			if directory == "." {
				listCallsMu.Lock()
				listCalls++
				call := listCalls
				listCallsMu.Unlock()
				if call == 2 {
					// First readDirsBatch call after materialize: capture stale entries and pause.
					staleEntries := []remoteserver.DirectoryEntry{{Name: "pom.xml", Path: "pom.xml"}}
					close(staleEntered)
					<-releaseStale
					return staleEntries, nil
				}
			}
			base.mu.Lock()
			entries, ok := base.entries[directory]
			cloned := slices.Clone(entries)
			base.mu.Unlock()
			if !ok {
				return nil, fs.ErrNotExist
			}
			return cloned, nil
		},
	}
	session := &remoteProjectSession{
		server:     service,
		cacheRoot:  cacheRoot,
		remotePath: "/srv/remote/app",
		baselines:  make(map[string]string),
		watches:    make(map[string]context.CancelFunc),
		protected:  make(map[string]bool),
		ports:      make(map[int]remotePortHandle),
		trusted:    true,
		trustKnown: true,
	}
	if err := session.materialize(context.Background(), nil); err != nil {
		t.Fatalf("materialize remote cache: %v", err)
	}

	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, cacheRoot)
	})
	app.WaitFor("id:folder-entries >> text:pom.xml", uiWait)
	t.Cleanup(func() { app.Post(func() { session.close() }) })

	app.Post(func() {
		tree := w.project.Get()
		session.attach(tree)
		// Batch 1 (stale): enters ListDirectory(".") and pauses with [pom.xml].
		tree.readDirsBatch([]string{"."})
	})
	app.WaitUntil(uiWait, func() bool {
		select {
		case <-staleEntered:
			return true
		default:
			return false
		}
	})

	// Remote host now has target/, and Batch 2 refreshes "." and syncs target/ into cacheRoot.
	base.mu.Lock()
	base.entries["."] = []remoteserver.DirectoryEntry{
		{Name: "pom.xml", Path: "pom.xml"},
		{Name: "target", Path: "target", IsDir: true},
	}
	base.entries["target"] = []remoteserver.DirectoryEntry{
		{Name: "out.txt", Path: "target/out.txt"},
	}
	base.files["target/out.txt"] = []byte("built\n")
	base.mu.Unlock()

	app.Post(func() {
		w.project.Get().readDirsBatch([]string{".", "target"})
	})
	app.WaitFor("id:folder-entries >> text:target", uiWait)
	if _, err := os.Stat(filepath.Join(cacheRoot, "target", "out.txt")); err != nil {
		t.Fatalf("Batch 2 did not sync target/out.txt to local cache: %v", err)
	}

	// Release paused Batch 1: it must NOT delete target/ from the local mirror cache.
	close(releaseStale)
	app.Settle()
	// Give the released goroutine a brief moment to complete any post-return check.
	app.WaitUntil(uiWait, func() bool {
		_, err := os.Stat(filepath.Join(cacheRoot, "target", "out.txt"))
		return err == nil
	})
	time.Sleep(50 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(cacheRoot, "target", "out.txt")); err != nil {
		t.Fatalf("paused stale remote batch clobbered newly synced target/ in local cache: %v", err)
	}
	readOnUI(app, func() bool {
		rootDir := w.project.Get().dirs["."]
		if rootDir == nil || !slices.ContainsFunc(rootDir.Entries, func(e fs.DirEntry) bool { return e.Name() == "target" }) {
			t.Fatal("stale batch removed target from tree.dirs[\".\"]")
		}
		return true
	})
}

// P1-2(c): first startWatch on a newly loaded remote module must not echo into a
// spurious full syncProject (0 Git refresh / forced-sync bumps), while a real
// subsequent remote change is still observed.
func TestRemoteFirstWatchEchoDoesNotTriggerSpuriousSyncProject(t *testing.T) {
	remoteRoot := t.TempDir()
	writeSearchFixture(t, remoteRoot, "main.go", "package main\n")
	writeSearchFixture(t, remoteRoot, "mod-a/a.go", "package moda\n")

	server := startInProcessRemoteServer(t, remoteRoot)
	cacheRoot := t.TempDir()
	session := &remoteProjectSession{
		server:     server,
		cacheRoot:  cacheRoot,
		remotePath: remoteRoot,
		baselines:  make(map[string]string),
		watches:    make(map[string]context.CancelFunc),
		protected:  make(map[string]bool),
		ports:      make(map[int]remotePortHandle),
		trusted:    true,
		trustKnown: true,
	}
	if err := session.materialize(context.Background(), nil); err != nil {
		t.Fatalf("materialize remote cache: %v", err)
	}

	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, cacheRoot)
	})
	app.WaitFor("id:folder-entries >> text:mod-a", uiWait)
	t.Cleanup(func() { app.Post(func() { session.close() }) })

	app.Post(func() {
		session.attach(w.project.Get())
	})
	app.Settle()

	var gitRefreshBefore uint64
	var revBefore int
	readOnUI(app, func() bool {
		tree := w.project.Get()
		gitRefreshBefore = tree.git.refresh.Get()
		revBefore = tree.revision.Get()
		return true
	})

	// Load previously unwatched module mod-a: starts WatchDirectory("mod-a") whose
	// initial snapshot matches the batch snapshot and must NOT trigger syncProject.
	app.Post(func() {
		tree := w.project.Get()
		tree.expanded.Set([]string{".", "mod-a" + string(filepath.Separator)})
		tree.readDirsBatch([]string{"mod-a"})
	})
	app.WaitUntil(uiWait, func() bool {
		var ready bool
		readOnUI(app, func() bool {
			tree := w.project.Get()
			if tree.dirs["mod-a"] == nil {
				return false
			}
			session.mu.Lock()
			_, watching := session.watches["mod-a"]
			session.mu.Unlock()
			ready = watching
			return true
		})
		return ready
	})
	// Allow time for WatchDirectory's initial ListDirectory echo to complete.
	time.Sleep(150 * time.Millisecond)
	app.Settle()

	var gitRefreshAfter uint64
	var revAfter int
	readOnUI(app, func() bool {
		tree := w.project.Get()
		gitRefreshAfter = tree.git.refresh.Get()
		revAfter = tree.revision.Get()
		return true
	})
	if gitRefreshAfter != gitRefreshBefore {
		t.Fatalf("first startWatch on mod-a triggered spurious syncProject (git.refresh %d -> %d)", gitRefreshBefore, gitRefreshAfter)
	}
	if delta := revAfter - revBefore; delta != 1 {
		t.Fatalf("loading new remote module mod-a bumped tree.revision by %d (%d -> %d), want 1", delta, revBefore, revAfter)
	}

	// A genuine subsequent remote change in mod-a must still be picked up by the watch.
	writeSearchFixture(t, remoteRoot, "mod-a/b.go", "package moda\n")
	app.WaitUntil(5*time.Second, func() bool {
		var found bool
		readOnUI(app, func() bool {
			dir := w.project.Get().dirs["mod-a"]
			found = dir != nil && slices.ContainsFunc(dir.Entries, func(e fs.DirEntry) bool { return e.Name() == "b.go" })
			return true
		})
		return found
	})
}

// P2-2: an excluded subdirectory nested inside a JVM source root
// (e.g. src/main/java/target/Hidden.java) must never be classified even when
// rendered by projectTreeJavaDisplayName / projectTreeJVMIcon, while
// target/generated-sources remains eligible.
func TestTargetDirVisibleExcludedSubdirInsideJVMSourceRootNotClassified(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "pom.xml", `<project>
  <groupId>com.example</groupId>
  <artifactId>excluded-in-src</artifactId>
  <version>1.0.0</version>
</project>
`)
	writeSearchFixture(t, root, "src/main/java/com/example/Visible.java", "package com.example;\npublic class Visible {}\n")
	writeSearchFixture(t, root, "src/main/java/target/Hidden.java", "package target;\npublic class Hidden {}\n")
	writeSearchFixture(t, root, "target/generated-sources/annotations/Gen.java", "public class Gen {}\n")

	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:folder-entries >> text:pom.xml", uiWait)

	// Wait for JVM layout to detect src/main/java as a source root.
	app.WaitUntil(uiWait, func() bool {
		var ready bool
		readOnUI(app, func() bool {
			layout := w.project.Get().jvmLayout.Get()
			_, inSrc := layout.IsInJVMSourceOrTestRoot("src/main/java/target/Hidden.java")
			ready = inSrc
			return true
		})
		return ready
	})

	hiddenFile := "src/main/java/target/Hidden.java"
	visibleFile := "src/main/java/com/example/Visible.java"
	genFile := "target/generated-sources/annotations/Gen.java"

	// Exercise row rendering helpers (display name, JVM icon) and direct enqueueJavaClassification.
	var displayLabel string
	var jvmIcon icons.Name
	var genExcluded bool
	readOnUI(app, func() bool {
		tree := w.project.Get()
		layout := tree.jvmLayout.Get()
		displayLabel = tree.projectTreeJavaDisplayName(hiddenFile, "Hidden.java", layout)
		jvmIcon, _ = tree.projectTreeJVMIcon(hiddenFile, false, layout)
		tree.enqueueJavaClassification([]string{hiddenFile, visibleFile})
		genExcluded = tree.isExcludedFolderOrInside(genFile, layout)
		return true
	})

	// Wait for Visible.java classification batch to finish so we know the worker ran.
	app.WaitUntil(uiWait, func() bool {
		var loaded bool
		readOnUI(app, func() bool {
			loaded = w.project.Get().jvmFiles[visibleFile].loaded
			return true
		})
		return loaded
	})
	app.Settle()

	readOnUI(app, func() bool {
		tree := w.project.Get()
		if tree.jvmFiles[hiddenFile].loaded {
			t.Fatalf("excluded file inside source root %q was classified (loaded == true)", hiddenFile)
		}
		if tree.jvmPending[hiddenFile] {
			t.Fatalf("excluded file inside source root %q remained pending classification", hiddenFile)
		}
		return true
	})
	if displayLabel != "Hidden.java" {
		t.Fatalf("projectTreeJavaDisplayName(%q) = %q, want Hidden.java", hiddenFile, displayLabel)
	}
	if jvmIcon != "" {
		t.Fatalf("projectTreeJVMIcon(%q) = %q, want empty", hiddenFile, jvmIcon)
	}
	if genExcluded {
		t.Fatalf("isExcludedFolderOrInside(%q) = true, want false (generatedSource exception)", genFile)
	}
}

func TestTargetDirVisibleMavenBuildOverrideRespectsCustomOutputDirExclusion(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "pom.xml", `<project>
  <groupId>com.example</groupId>
  <artifactId>custom-build-dir</artifactId>
  <version>1.0.0</version>
  <build>
    <directory>dist-out</directory>
  </build>
</project>
`)
	writeSearchFixture(t, root, "src/main/java/com/example/Visible.java", "package com.example;\npublic class Visible {}\n")
	writeSearchFixture(t, root, "src/main/java/target/Hidden.java", "package target;\npublic class Hidden {}\n")
	writeSearchFixture(t, root, "target/Legacy.java", "public class Legacy {}\n")
	writeSearchFixture(t, root, "dist-out/classes/Built.java", "public class Built {}\n")

	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:folder-entries >> text:pom.xml", uiWait)

	app.WaitUntil(uiWait, func() bool {
		var ready bool
		readOnUI(app, func() bool {
			layout := w.project.Get().jvmLayout.Get()
			ready = layout.MavenOutputDirs[""] == "dist-out"
			return true
		})
		return ready
	})

	readOnUI(app, func() bool {
		tree := w.project.Get()
		layout := tree.jvmLayout.Get()
		if icon, _ := tree.projectTreeJVMIcon("target/", true, layout); icon != "" {
			t.Fatalf("with custom <build><directory>dist-out, target/ icon = %q, want plain folder (\"\")", icon)
		}
		if tree.isExcludedFolderOrInside("target/", layout) {
			t.Fatal("with custom <build><directory>dist-out, target/ should not be excluded")
		}
		if icon, dimmed := tree.projectTreeJVMIcon("dist-out/", true, layout); icon != icons.ExcludeRoot || !dimmed {
			t.Fatalf("dist-out/ icon = (%q, dimmed=%v), want (%q, true)", icon, dimmed, icons.ExcludeRoot)
		}
		if !tree.isExcludedFolderOrInside("dist-out/classes/Built.java", layout) {
			t.Fatal("dist-out/classes/Built.java should be treated as excluded")
		}
		if !tree.isExcludedFolderOrInside("src/main/java/target/Hidden.java", layout) {
			t.Fatal("nested excluded folder src/main/java/target/Hidden.java should remain excluded")
		}
		tree.enqueueJavaClassification([]string{
			"dist-out/classes/Built.java",
			"src/main/java/target/Hidden.java",
			"src/main/java/com/example/Visible.java",
		})
		return true
	})

	app.WaitUntil(uiWait, func() bool {
		var loaded bool
		readOnUI(app, func() bool {
			loaded = w.project.Get().jvmFiles["src/main/java/com/example/Visible.java"].loaded
			return true
		})
		return loaded
	})
	app.Settle()

	readOnUI(app, func() bool {
		tree := w.project.Get()
		if tree.jvmFiles["dist-out/classes/Built.java"].loaded {
			t.Fatal("dist-out/classes/Built.java was unexpectedly classified")
		}
		if tree.jvmFiles["src/main/java/target/Hidden.java"].loaded {
			t.Fatal("src/main/java/target/Hidden.java was unexpectedly classified")
		}
		return true
	})
}
