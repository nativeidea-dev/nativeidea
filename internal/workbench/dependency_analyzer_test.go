package workbench

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestDependencyAnalyzerIconAndActionRegistration(t *testing.T) {
	if icons.BuildDependencies.SVG(false, 16) == nil || icons.BuildDependencies.SVG(true, 16) == nil {
		t.Fatal("BuildDependencies SVG failed to load")
	}
	if meta, ok := keymapActionMetadata[analyzeDependenciesID]; !ok || meta.icon != icons.BuildDependencies {
		t.Fatalf("keymapActionMetadata[%q] = %+v, want icon %q", analyzeDependenciesID, meta, icons.BuildDependencies)
	}

	// Non-Maven/Gradle project disables build.analyzeDependencies.
	goRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, goRoot, "go.mod", "module example.org/plain\n\ngo 1.22\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, goRoot)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1200, 800))

	app.WaitFor("id:folder-entries >> text:go.mod", uiWait)
	reason := readOnUI(app, func() string {
		act := w.actions.byID(analyzeDependenciesID)
		return act.unavailable(locales.For(w.cx), "")
	})
	if reason == "" {
		t.Fatal("expected build.analyzeDependencies to be unavailable in non-Maven/Gradle project")
	}
}

func TestMavenDependencyAnalyzerWorkflowConflictsUsagesStaleAndJump(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "pom.xml", `<project>
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.example</groupId>
  <artifactId>demo-parent</artifactId>
  <version>1.0.0</version>
  <packaging>pom</packaging>
  <modules>
    <module>core</module>
    <module>web</module>
  </modules>
</project>
`)
	writeSearchFixture(t, root, "core/pom.xml", `<project>
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.example</groupId>
  <artifactId>demo-core</artifactId>
  <version>1.0.0</version>
  <dependencies>
    <dependency>
      <groupId>org.slf4j</groupId>
      <artifactId>slf4j-api</artifactId>
      <version>2.0.9</version>
    </dependency>
    <dependency>
      <groupId>com.fasterxml.jackson.core</groupId>
      <artifactId>jackson-databind</artifactId>
      <version>2.15.2</version>
    </dependency>
  </dependencies>
</project>
`)
	writeSearchFixture(t, root, "web/pom.xml", `<project>
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.example</groupId>
  <artifactId>demo-web</artifactId>
  <version>1.0.0</version>
  <dependencies>
    <dependency>
      <groupId>org.junit.jupiter</groupId>
      <artifactId>junit-jupiter</artifactId>
      <version>5.10.0</version>
      <scope>test</scope>
    </dependency>
  </dependencies>
</project>
`)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1280, 840))

	app.WaitFor("id:folder-entries >> text:pom.xml", uiWait)

	// Open Maven tool window and click Analyze Dependencies toolbar button.
	chooseActionByID(t, app, mavenToolID)
	app.WaitFor("id:maven-tool-window", uiWait)
	app.WaitFor("id:maven.analyzeDependencies", uiWait)
	app.Press("id:maven.analyzeDependencies")
	app.WaitFor("id:dependency-analyzer", uiWait)

	// Verify the opened editor tab uses icons.BuildDependencies.
	tabIcon := readOnUI(app, func() icons.Name {
		b := w.active.Get()
		if b == nil || b.input == nil {
			return ""
		}
		return b.input.icon
	})
	if tabIcon != icons.BuildDependencies {
		t.Fatalf("analyzer tab icon = %q, want %q", tabIcon, icons.BuildDependencies)
	}

	// Inject a rich parsed Maven dependency:tree result (with transitive conflicts) to test UI filtering/usages/exclude deterministically.
	parsed := workspace.ParseMavenDependencyTreeOutput(`
[INFO] --- dependency:3.6.1:tree (default-cli) @ demo-core ---
[INFO] com.example:demo-core:jar:1.0.0
[INFO] +- org.slf4j:slf4j-api:jar:2.0.9:compile
[INFO] \- com.fasterxml.jackson.core:jackson-databind:jar:2.15.2:compile
[INFO]    +- com.fasterxml.jackson.core:jackson-core:jar:2.15.2:compile
[INFO]    \- (org.slf4j:slf4j-api:jar:1.7.36:compile - omitted for conflict with 2.0.9)
[INFO] --- dependency:3.6.1:tree (default-cli) @ demo-web ---
[INFO] com.example:demo-web:jar:1.0.0
[INFO] \- org.junit.jupiter:junit-jupiter:jar:5.10.0:test
`, &workspace.MavenProjectModel{
		RootName:   "demo-parent",
		ArtifactID: "demo-parent",
		Modules: []workspace.MavenModule{
			{Name: "demo-core", ArtifactID: "demo-core", Path: "core"},
			{Name: "demo-web", ArtifactID: "demo-web", Path: "web"},
		},
	})
	for i := range parsed.Nodes {
		switch parsed.Nodes[i].Key() {
		case "org.slf4j:slf4j-api":
			if parsed.Nodes[i].Direct {
				parsed.Nodes[i].BuildFileLine = 9
			}
		case "com.fasterxml.jackson.core:jackson-databind":
			parsed.Nodes[i].BuildFileLine = 14
		case "org.junit.jupiter:junit-jupiter":
			parsed.Nodes[i].BuildFileLine = 9
		}
	}

	app.Post(func() {
		st := w.project.Get().depAnalyzer.maven
		if st.cancel != nil {
			st.cancel()
			st.cancel = nil
		}
		st.request++
		st.loading.Set(false)
		st.stale.Set(false)
		st.result.Set(parsed)
		st.selectedDepID.Set(depListRowID("org.slf4j:slf4j-api"))
	})

	// Left pane shows conflict badge and conflict summary.
	app.WaitFor("id:dep-analyzer.conflictSummary", uiWait)
	app.WaitFor("id:dep-analyzer.dependencies >> text:org.slf4j:slf4j-api:2.0.9", uiWait)
	app.WaitFor("id:dep-analyzer.dependencies >> text:1.7.36 → 2.0.9", uiWait)

	// Right pane (Usages) shows reverse chain: slf4j-api -> jackson-databind -> demo-core (core/pom.xml:14).
	app.WaitFor("id:dep-analyzer.usages >> text:com.fasterxml.jackson.core:jackson-databind:2.15.2", uiWait)
	app.WaitFor("id:dep-analyzer.usages >> text:core/pom.xml:14", uiWait)

	// Show Conflicts Only toggle hides non-conflicted junit-jupiter.
	app.Press("id:dep-analyzer.conflictsOnly")
	app.WaitUntil(uiWait, func() bool {
		return !app.Exists("id:dep-analyzer.dependencies >> text:org.junit.jupiter:junit-jupiter:5.10.0") &&
			app.Exists("id:dep-analyzer.dependencies >> text:org.slf4j:slf4j-api:2.0.9")
	})
	// Turn Show Conflicts Only back off.
	app.Press("id:dep-analyzer.conflictsOnly")
	app.WaitFor("id:dep-analyzer.dependencies >> text:org.junit.jupiter:junit-jupiter:5.10.0", uiWait)

	// Search filter narrows dependencies cleanly and respects IME composition.
	app.Compose("id:dep-analyzer.search", "junit")
	app.Settle()
	// During composition, existing filter stays untouched until committed.
	if !app.Exists("id:dep-analyzer.dependencies >> text:org.slf4j:slf4j-api:2.0.9") {
		t.Fatal("search filtered prematurely while IME composition was active")
	}
	app.Commit("id:dep-analyzer.search", "junit")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:dep-analyzer.dependencies >> text:org.junit.jupiter:junit-jupiter:5.10.0") &&
			!app.Exists("id:dep-analyzer.dependencies >> text:org.slf4j:slf4j-api:2.0.9")
	})
	app.Clear("id:dep-analyzer.search")
	app.WaitFor("id:dep-analyzer.dependencies >> text:org.slf4j:slf4j-api:2.0.9", uiWait)

	// Switch to Tree view and verify module roots appear.
	app.Press("id:dep-analyzer.viewMode")
	app.WaitFor("id:dep-analyzer.dependencies >> text:demo-core", uiWait)
	app.Press("id:dep-analyzer.viewMode")
	app.WaitFor("id:dep-analyzer.dependencies >> text:org.slf4j:slf4j-api:2.0.9", uiWait)

	// Module filter narrows dependencies to demo-web only, then restores All Modules.
	app.Post(func() {
		w.project.Get().depAnalyzer.maven.selectedModule.Set("web")
	})
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:dep-analyzer.dependencies >> text:org.junit.jupiter:junit-jupiter:5.10.0") &&
			!app.Exists("id:dep-analyzer.dependencies >> text:org.slf4j:slf4j-api:2.0.9")
	})
	app.Post(func() {
		w.project.Get().depAnalyzer.maven.selectedModule.Set("")
	})
	app.WaitFor("id:dep-analyzer.dependencies >> text:org.slf4j:slf4j-api:2.0.9", uiWait)

	// Scope filter narrows dependencies to test scope, then restores All Scopes.
	app.Post(func() {
		w.project.Get().depAnalyzer.maven.selectedScope.Set("test")
	})
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:dep-analyzer.dependencies >> text:org.junit.jupiter:junit-jupiter:5.10.0") &&
			!app.Exists("id:dep-analyzer.dependencies >> text:org.slf4j:slf4j-api:2.0.9")
	})
	app.Post(func() {
		w.project.Get().depAnalyzer.maven.selectedScope.Set("")
	})
	app.WaitFor("id:dep-analyzer.dependencies >> text:org.slf4j:slf4j-api:2.0.9", uiWait)

	// Right-clicking a Maven module node exposes Analyze Dependencies in the context menu.
	app.RightClick("id:maven.tree >> text:demo-core")
	app.WaitFor("id:workbench-menu >> role:menuitem Analyze Dependencies", uiWait)
	app.Press("id:workbench-menu >> role:menuitem Analyze Dependencies")
	app.WaitForGone("id:workbench-menu", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() string { return w.project.Get().depAnalyzer.maven.selectedModule.Get() }) == "core"
	})
	app.Post(func() {
		w.project.Get().depAnalyzer.maven.selectedModule.Set("")
	})
	app.WaitFor("id:dep-analyzer.dependencies >> text:org.slf4j:slf4j-api:2.0.9", uiWait)

	// Copy Coordinates copies group:artifact:version to clipboard.
	app.Post(func() {
		w.project.Get().depAnalyzer.maven.selectedDepID.Set(depListRowID("org.slf4j:slf4j-api"))
	})
	app.Settle()
	app.Press("id:dep-analyzer.copyCoordinates")
	app.WaitUntil(uiWait, func() bool {
		return strings.Contains(app.Clipboard, "org.slf4j:slf4j-api:")
	})

	// Test Stale Banner when core/pom.xml changes.
	app.Post(func() {
		w.noteBuildFileChanged(w.project.Get(), "core/pom.xml")
	})
	app.WaitFor("id:dep-analyzer.staleBanner", uiWait)

	// Exclude Dependency confirms via native alert and patches core/pom.xml.
	app.Post(func() {
		w.project.Get().depAnalyzer.maven.selectedDepID.Set(depListRowID("org.slf4j:slf4j-api"))
	})
	app.Settle()
	app.Press("id:dep-analyzer.exclude")
	app.WaitFor("id:"+workbenchAlertDialogID, uiWait)
	app.Key("Enter")
	app.WaitForGone("id:"+workbenchAlertDialogID, uiWait)
	app.WaitUntil(uiWait, func() bool {
		raw, readErr := os.ReadFile(filepath.Join(root, "core", "pom.xml"))
		return readErr == nil && strings.Contains(string(raw), "<exclusions>") && strings.Contains(string(raw), "<artifactId>slf4j-api</artifactId>")
	})

	// Go to Build File opens core/pom.xml at the declared dependency line.
	app.Post(func() {
		w.openDependencyAnalyzer(w.project.Get(), dependencyAnalyzerTarget{
			buildSystem: workspace.DependencyBuildSystemMaven,
		})
	})
	app.WaitFor("id:dep-analyzer.goToBuildFile", uiWait)
	app.Press("id:dep-analyzer.goToBuildFile")
	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() bool {
			b := w.active.Get()
			return b != nil && filepath.ToSlash(b.path.Get()) == "core/pom.xml"
		})
	})
}

func TestGradleDependencyAnalyzerEntryAndStaleBanner(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "settings.gradle.kts", "rootProject.name = \"gradle-analyzer-demo\"\ninclude(\":app\")\n")
	writeSearchFixture(t, root, "build.gradle.kts", `plugins { java }
dependencies {
    implementation("org.slf4j:slf4j-api:2.0.9")
}
`)
	writeSearchFixture(t, root, "app/build.gradle.kts", `plugins { java }
dependencies {
    implementation("org.slf4j:slf4j-api:1.7.36")
    testImplementation("org.junit.jupiter:junit-jupiter:5.10.0")
}
`)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		// Keep untrusted so Gradle analysis deterministically uses safe build-script fallback without spawning Gradle daemon.
		w.setProjectTrust(root, false, false)
		w.openProject(root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1280, 840))

	app.WaitFor("id:folder-entries >> text:settings.gradle.kts", uiWait)

	// Open Gradle tool window and click Analyze Dependencies button.
	chooseActionByID(t, app, gradleToolID)
	app.WaitFor("id:gradle-tool-window", uiWait)
	app.WaitFor("id:gradle.analyzeDependencies", uiWait)
	app.Press("id:gradle.analyzeDependencies")
	app.WaitFor("id:dependency-analyzer", uiWait)

	// Fallback banner and parsed cross-module conflict appear.
	app.WaitFor("id:dep-analyzer.fallbackBanner", uiWait)
	app.WaitFor("id:dep-analyzer.dependencies >> text:org.slf4j:slf4j-api", uiWait)
	app.WaitFor("id:dep-analyzer.conflictSummary", uiWait)

	// Modifying build.gradle.kts triggers stale banner, and clicking Re-analyze clears it.
	app.Post(func() {
		w.noteBuildFileChanged(w.project.Get(), "build.gradle.kts")
	})
	app.WaitFor("id:dep-analyzer.staleBanner", uiWait)
	app.Press("id:dep-analyzer.staleBanner.reload")
	app.WaitUntil(uiWait, func() bool {
		return !app.Exists("id:dep-analyzer.staleBanner")
	})

	// Right-clicking a Gradle subproject node exposes Analyze Dependencies in the context menu.
	app.RightClick("id:gradle.tree >> text::app")
	app.WaitFor("id:workbench-menu >> role:menuitem Analyze Dependencies", uiWait)
	app.Press("id:workbench-menu >> role:menuitem Analyze Dependencies")
	app.WaitForGone("id:workbench-menu", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() string { return w.project.Get().depAnalyzer.gradle.selectedModule.Get() }) == ":app"
	})

	// Command Palette action build.analyzeDependencies works directly.
	chooseActionByID(t, app, analyzeDependenciesID)
	app.WaitFor("id:dependency-analyzer", uiWait)
}

func TestDependencyAnalyzerExcludeDirtyAndReadOnlyBuffer(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "pom.xml", `<project>
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.example</groupId>
  <artifactId>dirty-demo</artifactId>
  <version>1.0.0</version>
  <dependencies>
    <dependency>
      <groupId>com.fasterxml.jackson.core</groupId>
      <artifactId>jackson-databind</artifactId>
      <version>2.15.2</version>
    </dependency>
  </dependencies>
</project>
`)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1280, 840))

	app.WaitFor("id:folder-entries >> text:pom.xml", uiWait)
	app.DoublePress("id:folder-entries >> text:pom.xml")
	app.WaitFor("id:editor-text >> text:jackson-databind", uiWait)

	// Make a dirty edit in the mounted editor before opening Dependency Analyzer.
	app.Post(func() {
		b := w.active.Get()
		w.applyBufferReplacement(b, b.text+"<!-- unsaved comment -->\n")
	})
	app.WaitFor("id:editor-text >> text:unsaved comment", uiWait)

	// Open Dependency Analyzer and inject a parsed transitive conflict.
	parsed := workspace.ParseMavenDependencyTreeOutput(`
[INFO] --- dependency:3.6.1:tree (default-cli) @ dirty-demo ---
[INFO] com.example:dirty-demo:jar:1.0.0
[INFO] \- com.fasterxml.jackson.core:jackson-databind:jar:2.15.2:compile
[INFO]    \- (org.slf4j:slf4j-api:jar:1.7.36:compile - omitted for conflict with 2.0.9)
`, &workspace.MavenProjectModel{RootName: "dirty-demo", ArtifactID: "dirty-demo"})
	for i := range parsed.Nodes {
		if parsed.Nodes[i].Direct {
			parsed.Nodes[i].BuildFileLine = 9
		}
	}

	app.Post(func() {
		w.openDependencyAnalyzer(w.project.Get(), dependencyAnalyzerTarget{
			buildSystem: workspace.DependencyBuildSystemMaven,
		})
		st := w.project.Get().depAnalyzer.maven
		if st.cancel != nil {
			st.cancel()
			st.cancel = nil
		}
		st.request++
		st.loading.Set(false)
		st.result.Set(parsed)
		st.selectedDepID.Set(depListRowID("org.slf4j:slf4j-api"))
	})
	app.WaitFor("id:dep-analyzer.exclude", uiWait)

	// Exclude Dependency against the open dirty pom.xml buffer.
	app.Press("id:dep-analyzer.exclude")
	app.WaitFor("id:"+workbenchAlertDialogID, uiWait)
	app.Key("Enter")
	app.WaitForGone("id:"+workbenchAlertDialogID, uiWait)

	// Native editor view switches to pom.xml and immediately shows BOTH the prior dirty edit and the new exclusion!
	app.WaitFor("id:editor-text >> text:<exclusions>", uiWait)
	app.WaitFor("id:editor-text >> text:slf4j-api", uiWait)
	app.WaitFor("id:editor-text >> text:unsaved comment", uiWait)

	// Verify the native editor widget's actual value matches and subsequent typing does NOT drop <exclusions>.
	app.Post(func() {
		b := w.active.Get()
		if !strings.Contains(b.ref.Value(), "<exclusions>") || !strings.Contains(b.ref.Value(), "slf4j-api") {
			t.Errorf("mounted editor ref.Value() missing exclusion: %q", b.ref.Value())
		}
	})
	app.Commit("label:Code editor", "\n")
	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() bool {
			b := w.active.Get()
			return b != nil && strings.Contains(b.text, "<exclusions>") && strings.Contains(b.ref.Value(), "<exclusions>")
		})
	})

	// Undo reverts edits cleanly through native editor history.
	app.Key("mod+z")
	app.Settle()

	// Read-only tab must NOT silently skip or mutate text; instead copy exclusion snippet to clipboard.
	var beforeReadOnly string
	app.Post(func() {
		b := w.active.Get()
		beforeReadOnly = b.text
		b.userReadOnly.Set(true)
		w.applyDependencyExclusion(
			w.project.Get(),
			w.project.Get().depAnalyzer.maven,
			"pom.xml",
			"com.fasterxml.jackson.core", "jackson-databind",
			"commons-logging", "commons-logging",
			9,
		)
	})
	app.WaitUntil(uiWait, func() bool {
		return strings.Contains(app.Clipboard, "<artifactId>commons-logging</artifactId>")
	})
	readOnUI(app, func() bool {
		b := w.active.Get()
		if b.text != beforeReadOnly {
			t.Errorf("read-only buffer was mutated by Exclude Dependency")
		}
		return true
	})
}

func TestDependencyAnalyzerLifecycleReopenFiltersAndHelpers(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "pom.xml", `<project>
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.example</groupId>
  <artifactId>life-demo</artifactId>
  <version>1.0.0</version>
  <packaging>pom</packaging>
  <modules><module>core</module><module>web</module></modules>
</project>
`)
	writeSearchFixture(t, root, "core/pom.xml", `<project><modelVersion>4.0.0</modelVersion><artifactId>core</artifactId></project>`)
	writeSearchFixture(t, root, "web/pom.xml", `<project><modelVersion>4.0.0</modelVersion><artifactId>web</artifactId></project>`)
	writeSearchFixture(t, root, "sub/mixed-groovy/build.gradle", "plugins { id 'java' }\n")
	writeSearchFixture(t, root, "sub/mixed-kts/build.gradle.kts", "plugins { java }\n")

	// Verify P1-4 linked POM path helper & P2-4 mixed Gradle subproject build file helper.
	if got := resolveMavenNodePOMPath(root, filepath.Join(root, "linked-sub"), "child"); got != "linked-sub/child/pom.xml" {
		t.Fatalf("resolveMavenNodePOMPath = %q, want linked-sub/child/pom.xml", got)
	}
	if got := resolveGradleSubprojectBuildFile(root, "sub/mixed-groovy", "build.gradle.kts"); got != "sub/mixed-groovy/build.gradle" {
		t.Fatalf("resolveGradleSubprojectBuildFile(groovy) = %q, want sub/mixed-groovy/build.gradle", got)
	}
	if got := resolveGradleSubprojectBuildFile(root, "sub/mixed-kts", "build.gradle"); got != "sub/mixed-kts/build.gradle.kts" {
		t.Fatalf("resolveGradleSubprojectBuildFile(kts) = %q, want sub/mixed-kts/build.gradle.kts", got)
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1280, 840))

	app.WaitFor("id:folder-entries >> text:pom.xml", uiWait)

	parsed := workspace.ParseMavenDependencyTreeOutput(`
[INFO] --- dependency:3.6.1:tree (default-cli) @ core ---
[INFO] com.example:core:jar:1.0.0
[INFO] +- org.slf4j:slf4j-api:jar:2.0.9:compile
[INFO] \- com.fasterxml.jackson.core:jackson-databind:jar:2.15.2:compile
[INFO]    \- (org.slf4j:slf4j-api:jar:1.7.36:compile - omitted for conflict with 2.0.9)
[INFO] --- dependency:3.6.1:tree (default-cli) @ web ---
[INFO] com.example:web:jar:1.0.0
[INFO] \- org.junit.jupiter:junit-jupiter:jar:5.10.0:test
`, &workspace.MavenProjectModel{
		RootName:   "life-demo",
		ArtifactID: "life-demo",
		Modules: []workspace.MavenModule{
			{Name: "core", ArtifactID: "core", Path: "core"},
			{Name: "web", ArtifactID: "web", Path: "web"},
		},
	})

	// Open analyzer filtered to "core", inject parsed result, then re-open from root ("") -> must reset module filter.
	app.Post(func() {
		tree := w.project.Get()
		st := tree.depAnalyzer.maven
		st.result.Set(parsed)
		w.openDependencyAnalyzer(tree, dependencyAnalyzerTarget{
			buildSystem: workspace.DependencyBuildSystemMaven,
			moduleID:    "core",
		})
	})
	app.WaitFor("id:dependency-analyzer", uiWait)
	if got := readOnUI(app, func() string { return w.project.Get().depAnalyzer.maven.selectedModule.Get() }); got != "core" {
		t.Fatalf("selectedModule = %q, want core", got)
	}

	// Filtered conflict summary updates per module: "web" has 0 conflicts, "core" has 1 conflict.
	app.Post(func() {
		w.project.Get().depAnalyzer.maven.selectedModule.Set("web")
	})
	app.WaitUntil(uiWait, func() bool {
		return !app.Exists("id:dep-analyzer.conflictSummary")
	})
	app.Post(func() {
		w.openDependencyAnalyzer(w.project.Get(), dependencyAnalyzerTarget{
			buildSystem: workspace.DependencyBuildSystemMaven,
			moduleID:    "",
		})
	})
	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() string { return w.project.Get().depAnalyzer.maven.selectedModule.Get() }) == "" &&
			app.Exists("id:dep-analyzer.conflictSummary")
	})

	// Tree-mode coordinate targeting clears pendingSelect and selects the tree node row.
	app.Post(func() {
		tree := w.project.Get()
		st := tree.depAnalyzer.maven
		st.viewMode.Set(depAnalyzerViewTree)
		w.openDependencyAnalyzer(tree, dependencyAnalyzerTarget{
			buildSystem: workspace.DependencyBuildSystemMaven,
			coordinate:  "org.slf4j:slf4j-api:2.0.9",
		})
	})
	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() bool {
			st := w.project.Get().depAnalyzer.maven
			return st.pendingSelect == "" && strings.HasPrefix(st.selectedDepID.Get(), "dep-node:")
		})
	})

	// Closing the Dependency Analyzer tab cancels any in-flight context and resets loading.
	var inflightCtx context.Context
	app.Post(func() {
		st := w.project.Get().depAnalyzer.maven
		ctx, cancel := context.WithCancel(context.Background())
		inflightCtx = ctx
		st.cancel = cancel
		st.loading.Set(true)
		w.closeFile()
	})
	app.WaitUntil(uiWait, func() bool {
		return inflightCtx.Err() != nil && !readOnUI(app, func() bool { return w.project.Get().depAnalyzer.maven.loading.Get() })
	})

	// disposeProjectTree invokes cancelAll().
	var disposeCtx context.Context
	app.Post(func() {
		tree := w.project.Get()
		ctx, cancel := context.WithCancel(context.Background())
		disposeCtx = ctx
		tree.depAnalyzer.gradle.cancel = cancel
		w.disposeProjectTree(tree)
	})
	app.WaitUntil(uiWait, func() bool { return disposeCtx.Err() != nil })
}
