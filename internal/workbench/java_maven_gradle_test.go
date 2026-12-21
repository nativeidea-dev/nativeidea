package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func readOnUI[T any](app *nsgotest.App, fn func() T) T {
	var out T
	app.Post(func() { out = fn() })
	app.Settle()
	return out
}

func createWorkbenchFakeJDK(t *testing.T, root, version, vendor, javaScript, javacScript string) string {
	t.Helper()
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0700); err != nil {
		t.Fatal(err)
	}
	if javaScript == "" {
		javaScript = "#!/bin/sh\nprintf 'java ok\\n'\n"
	}
	if javacScript == "" {
		javacScript = "#!/bin/sh\nexit 0\n"
	}
	if err := os.WriteFile(filepath.Join(binDir, "java"), []byte(javaScript), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "javac"), []byte(javacScript), 0700); err != nil {
		t.Fatal(err)
	}
	release := "JAVA_VERSION=\"" + version + "\"\nIMPLEMENTOR=\"" + vendor + "\"\n"
	if err := os.WriteFile(filepath.Join(root, "release"), []byte(release), 0600); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestJavaSDKSettingsDiscoverySelectionAndValidation(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "pom.xml", "<project><artifactId>sdk-demo</artifactId></project>\n")
	jdk21 := createWorkbenchFakeJDK(t, filepath.Join(t.TempDir(), "jdk21"), "21.0.5", "Eclipse Adoptium", "", "")
	jdk17 := createWorkbenchFakeJDK(t, filepath.Join(t.TempDir(), "jdk17"), "17.0.12", "Amazon Corretto", "", "")
	invalidJRE := filepath.Join(t.TempDir(), "broken-jre")
	if err := os.MkdirAll(filepath.Join(invalidJRE, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(invalidJRE, "bin", "java"), []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.discoverJavaSDKs = func(opts workspace.JavaSDKDiscoveryOptions) []workspace.JavaSDK {
			opts.UseExplicitOnly = true
			opts.ExtraHomes = append([]string{jdk21, jdk17}, opts.ExtraHomes...)
			return workspace.DiscoverJavaSDKs(opts)
		}
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

	open := func() *nsgotest.Surface {
		settings := openSettingsSearchResult(t, app, "Project JDK", "Java")
		settings.WaitFor("id:settings.java.sdk", uiWait)
		return settings
	}

	settings := open()
	settings.WaitUntil(uiWait, func() bool {
		return strings.Contains(settings.Find("id:settings.java.status").Text, "21.0.5")
	})

	// Invalid JDK selected via Browse reports validation error; Cancel discards changes.
	app.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory {
		return []core.Directory{{Path: invalidJRE}}
	}
	settings.Press("id:settings.java.home.browse")
	settings.WaitUntil(uiWait, func() bool {
		return strings.Contains(settings.Find("id:settings.java.status").Text, "Invalid JDK")
	})
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if gotHome := readOnUI(app, func() string { return w.effectiveJavaHome(root) }); gotHome != "" {
		t.Fatalf("Cancel persisted JDK home: %q", gotHome)
	}

	// Valid JDK selected from SDK picker applies and persists across reopen.
	settings = open()
	settings.Press("id:settings.java.sdk")
	settings.Press(`role:menuitemradio /17\.0\.12/`)
	settings.WaitUntil(uiWait, func() bool {
		return strings.Contains(settings.Find("id:settings.java.status").Text, "17.0.12")
	})
	settings.Press("id:settings.apply")
	if gotHome := readOnUI(app, func() string { return w.effectiveJavaHome(root) }); gotHome != jdk17 {
		t.Fatalf("Apply persisted JDK home = %q, want %q", gotHome, jdk17)
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = open()
	settings.WaitUntil(uiWait, func() bool {
		return strings.Contains(settings.Find("id:settings.java.status").Text, "17.0.12")
	})
	settings.Press("id:settings.java.sdk")
	settings.Press(`role:menuitemradio /21\.0\.5/`)
	settings.Press("id:settings.reset")
	settings.WaitUntil(uiWait, func() bool {
		return strings.Contains(settings.Find("id:settings.java.status").Text, "17.0.12")
	})
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestJavaFormatterSettingsPreviewApplyCancelAndReopen(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "src/Main.java", "public class Main { public static void main(String[] args) {} }\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

	open := func() *nsgotest.Surface {
		settings := openSettingsSearchResult(t, app, "Code Style", "Java")
		settings.WaitFor("id:settings.codeStyle.java.preview", uiWait)
		return settings
	}

	settings := open()
	defaultPreview := settings.Find("id:settings.codeStyle.java.preview").Text
	if !strings.Contains(defaultPreview, "public class Greeter {\n") || !strings.Contains(defaultPreview, "import java.util.List;\n") {
		t.Fatalf("unexpected default Java formatter preview:\n%s", defaultPreview)
	}

	// Edit brace style and star-import threshold, check live preview, then Cancel.
	settings.Press("id:settings.codeStyle.java.braceStyle")
	settings.WaitFor(`role:option "Next line"`, uiWait)
	settings.Press(`role:option "Next line"`)
	replaceNumberSetting(settings, "id:settings.codeStyle.java.classStarThreshold", 3)
	settings.WaitUntil(uiWait, func() bool {
		text := settings.Find("id:settings.codeStyle.java.preview").Text
		return strings.Contains(text, "public class Greeter\n{\n") && strings.Contains(text, "import java.util.*;\n")
	})

	// Switch to google-java-format engine and check 2-space preview.
	settings.Press("id:settings.codeStyle.java.formatterMode")
	settings.WaitFor(`role:option "google-java-format"`, uiWait)
	settings.Press(`role:option "google-java-format"`)
	settings.WaitFor("id:settings.codeStyle.java.externalPath", uiWait)
	settings.WaitUntil(uiWait, func() bool {
		return strings.Contains(settings.Find("id:settings.codeStyle.java.preview").Text, "  private final String prefix;")
	})

	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if got := readOnUI(app, func() workspace.JavaFormatOptions { return w.effectiveJavaFormatOptions(root) }); got.BraceStyle != "end_of_line" || got.FormatterMode != "builtin" {
		t.Fatalf("Cancel persisted Java formatter settings: %#v", got)
	}

	// Reopen, apply custom built-in settings, close, and reopen to verify persistence.
	settings = open()
	settings.Press("id:settings.codeStyle.java.braceStyle")
	settings.WaitFor(`role:option "Next line"`, uiWait)
	settings.Press(`role:option "Next line"`)
	replaceNumberSetting(settings, "id:settings.codeStyle.java.classStarThreshold", 3)
	replaceNumberSetting(settings, "id:settings.codeStyle.java.indentSize", 2)
	settings.Press("id:settings.apply")
	if !settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Apply left Java formatter changes pending")
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	if got := readOnUI(app, func() workspace.JavaFormatOptions { return w.effectiveJavaFormatOptions(root) }); got.BraceStyle != "next_line" || got.ClassCountToUseImportOnDemand != 3 || got.IndentSize != 2 {
		t.Fatalf("Applied Java formatter options = %#v", got)
	}

	settings = open()
	reopenedPreview := settings.Find("id:settings.codeStyle.java.preview").Text
	if !strings.Contains(reopenedPreview, "public class Greeter\n{\n") ||
		!strings.Contains(reopenedPreview, "import java.util.*;\n") ||
		!strings.Contains(reopenedPreview, "  private final String prefix;") {
		t.Fatalf("Reopened Java formatter preview did not reflect persisted settings:\n%s", reopenedPreview)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestGradleBuildAndRunUsingSwitchDelegatedVsIDE(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "settings.gradle", "rootProject.name = 'switch-demo'\n")
	writeSearchFixture(t, root, "build.gradle", "plugins { id 'application' }\napplication {\n  mainClass = 'com.example.App'\n}\n")
	writeSearchFixture(t, root, "src/main/java/com/example/App.java", "package com.example;\npublic class App { public static void main(String[] args) {} }\n")
	writeSearchFixture(t, root, "src/test/java/com/example/AppTest.java", "package com.example;\npublic class AppTest { @Test void testAdd() {} }\n")

	gradleLog := filepath.Join(t.TempDir(), "gradle.log")
	javacLog := filepath.Join(t.TempDir(), "javac.log")
	javaLog := filepath.Join(t.TempDir(), "java.log")
	t.Setenv("SWITCH_GRADLE_LOG", gradleLog)
	t.Setenv("SWITCH_JAVAC_LOG", javacLog)
	t.Setenv("SWITCH_JAVA_LOG", javaLog)

	gradleHome := t.TempDir()
	gradleBin := filepath.Join(gradleHome, "bin", "gradle")
	if err := os.MkdirAll(filepath.Dir(gradleBin), 0700); err != nil {
		t.Fatal(err)
	}
	gradleScript := "#!/bin/sh\nprintf 'GRADLE:%s\\n' \"$*\" >> \"$SWITCH_GRADLE_LOG\"\nprintf 'delegated gradle output: %s\\n' \"$*\"\n"
	if err := os.WriteFile(gradleBin, []byte(gradleScript), 0700); err != nil {
		t.Fatal(err)
	}

	jdkHome := createWorkbenchFakeJDK(t, filepath.Join(t.TempDir(), "jdk21"), "21.0.5", "Eclipse Adoptium",
		"#!/bin/sh\nprintf 'JAVA:%s\\n' \"$*\" >> \"$SWITCH_JAVA_LOG\"\nfor arg in \"$@\"; do\n  if [ \"$arg\" = \"org.junit.platform.console.ConsoleLauncher\" ]; then\n    printf 'PASS com.example.AppTest#testAdd (0.01s)\\n'\n    printf 'FAIL com.example.AppTest#testBroken (0.02s)\\n'\n    exit 0\n  fi\ndone\nprintf 'ide java app output\\n'\n",
		"#!/bin/sh\nprintf 'JAVAC:%s\\n' \"$*\" >> \"$SWITCH_JAVAC_LOG\"\nexit 0\n",
	)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

	// Configure Gradle local installation + JDK (default RunUsing=gradle, TestUsing=gradle).
	settings := openSettingsSearchResult(t, app, "Gradle JVM", "Gradle")
	settings.WaitFor("id:settings.gradle.runUsing", uiWait)
	settings.WaitFor("id:settings.gradle.testUsing", uiWait)
	settings.Press("id:settings.gradle.distribution")
	settings.Press(`role:menuitemradio "Local installation"`)
	settings.Type("id:settings.gradle.home", gradleHome)
	settings.Type("id:settings.gradle.jvm", jdkHome)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	// 1. Delegated Gradle mode: Java Application runs via `gradle run`.
	app.Post(func() {
		w.startExecution(w.project.Get(), goRunConfig{
			ID: "app-delegated", Name: "App Delegated", TypeID: "application",
			Executable: "java", ArgumentsText: "com.example.App --hi", WorkingDirectory: ".",
		})
	})
	app.WaitFor("id:run-output >> text:delegated gradle output: run", executionWait)
	if data, err := os.ReadFile(gradleLog); err != nil || !strings.Contains(string(data), "GRADLE:run --args=--hi") {
		t.Fatalf("delegated Gradle app run log = %q, err = %v", string(data), err)
	}

	// 2. Switch Build & run using AND Run tests using to NativeIDEA (IDE mode) via Settings.
	settings = openSettingsSearchResult(t, app, "Run tests using", "Gradle")
	settings.WaitFor("id:settings.gradle.testUsing", uiWait)
	settings.Press("id:settings.gradle.runUsing")
	settings.Press(`role:menuitemradio NativeIDEA`)
	settings.Press("id:settings.gradle.testUsing")
	settings.Press(`role:menuitemradio NativeIDEA`)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	if gotGradle := readOnUI(app, func() gradlePreferences { return w.effectiveGradlePreferences(root) }); gotGradle.RunUsing != "ide" || gotGradle.TestUsing != "ide" {
		t.Fatalf("effective Gradle preferences after IDE switch = %#v", gotGradle)
	}

	// 3. IDE mode: Java Application compiles with javac and runs via `java -cp ...`.
	app.Post(func() {
		w.startExecution(w.project.Get(), goRunConfig{
			ID: "app-ide", Name: "App IDE", TypeID: "application",
			Executable: "java", ArgumentsText: "com.example.App --ide", WorkingDirectory: ".",
		})
	})
	app.WaitFor("id:run-output >> text:ide java app output", executionWait)
	if data, err := os.ReadFile(javacLog); err != nil || !strings.Contains(string(data), "JAVAC:-d") {
		t.Fatalf("IDE app run did not invoke javac: %q, err=%v", string(data), err)
	}
	if data, err := os.ReadFile(javaLog); err != nil || !strings.Contains(string(data), "-cp") || !strings.Contains(string(data), "com.example.App --ide") {
		t.Fatalf("IDE app run did not invoke java -cp: %q, err=%v", string(data), err)
	}

	// 4. IDE mode: JUnit compiles tests and populates structured test tree in Run tool window.
	app.Post(func() {
		w.startExecution(w.project.Get(), goRunConfig{
			ID: "junit-ide", Name: "JUnit IDE", TypeID: "junit",
			Executable: "java", WorkingDirectory: ".",
		})
	})
	app.WaitFor("id:go-test-tree >> text:testAdd", executionWait)
	app.WaitFor("id:go-test-tree >> text:testBroken", executionWait)
}

func TestMavenAndGradleToolWindowsVisibilityAndActions(t *testing.T) {
	t.Run("HiddenOnNonJavaProject", func(t *testing.T) {
		root := t.TempDir()
		writeSearchFixture(t, root, "go.mod", "module example.com/plain\n\ngo 1.27\n")
		writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")
		app := startLocalProject(t, root)
		app.WaitFor("id:project-pane", uiWait)
		if app.Exists("id:maven.toggle") {
			t.Fatal("Maven tool-window button appeared on a Go project")
		}
		if app.Exists("id:gradle.toggle") {
			t.Fatal("Gradle tool-window button appeared on a Go project")
		}
	})

	t.Run("MavenToolWindow", func(t *testing.T) {
		root := t.TempDir()
		pom := `<project>
  <groupId>com.example</groupId>
  <artifactId>maven-demo</artifactId>
  <version>1.0.0</version>
  <modules><module>api</module></modules>
  <dependencies>
    <dependency>
      <groupId>org.junit.jupiter</groupId>
      <artifactId>junit-jupiter</artifactId>
      <version>5.10.2</version>
      <scope>test</scope>
    </dependency>
  </dependencies>
</project>`
		writeSearchFixture(t, root, "pom.xml", pom)
		writeSearchFixture(t, root, "api/pom.xml", "<project><artifactId>api-mod</artifactId></project>\n")
		mvnLog := filepath.Join(t.TempDir(), "mvn-tool.log")
		t.Setenv("MAVEN_TOOL_TEST_LOG", mvnLog)
		mvnwPath := filepath.Join(root, "mvnw")
		if err := os.WriteFile(mvnwPath, []byte("#!/bin/sh\nprintf 'MVN:%s\\n' \"$*\" >> \"$MAVEN_TOOL_TEST_LOG\"\nprintf 'maven tool ok: %s\\n' \"$*\"\n"), 0700); err != nil {
			t.Fatal(err)
		}

		var w *workbench
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			cx.ProvideStorage(t.Name(), 0)
			cx.Storage().Clear()
			cx.SetLocale("en")
			w = newWorkbench(cx)
			openTrustedFixture(t, w, root)
			return w.view()
		}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

		app.WaitFor("id:right-tool-stripe >> id:maven.toggle", uiWait)
		if app.Exists("id:gradle.toggle") {
			t.Fatal("Gradle button appeared on a Maven-only project")
		}
		app.Press("id:maven.toggle")
		app.WaitFor("id:maven-tool-window", uiWait)
		app.WaitFor(`id:maven.tree >> role:treeitem "maven-demo"`, uiWait)
		app.WaitFor(`id:maven.tree >> role:treeitem "api-mod"`, uiWait)
		app.WaitFor(`id:maven.tree >> role:treeitem "Lifecycle"`, uiWait)
		app.WaitFor(`id:maven.tree >> role:treeitem "Plugins"`, uiWait)
		app.WaitFor(`id:maven.tree >> role:treeitem "Dependencies"`, uiWait)
		app.Post(func() {
			tree := w.project.Get()
			tree.maven.expanded.Set([]string{"mvn:project:0", "mvn:project:0:lifecycle", "mvn:project:0:dependencies"})
		})
		app.WaitFor(`id:maven.tree >> role:treeitem "compile"`, uiWait)
		app.WaitFor(`id:maven.tree >> role:treeitem "validate"`, uiWait)
		app.WaitFor(`id:maven.tree >> role:treeitem "deploy"`, uiWait)
		app.WaitFor(`id:maven.tree >> role:treeitem "org.junit.jupiter:junit-jupiter:5.10.2"`, uiWait)

		app.Press("id:maven.downloadSources")
		app.WaitFor("id:run-output >> text:maven tool ok: dependency:sources", executionWait)

		app.Press(`id:maven.tree >> role:treeitem "package"`)
		app.Press("id:maven.runGoal")
		app.WaitFor("id:run-output >> text:maven tool ok: package", executionWait)

		logged, err := os.ReadFile(mvnLog)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(logged), "MVN:dependency:sources") || !strings.Contains(string(logged), "MVN:package") {
			t.Fatalf("Maven tool actions log = %q", string(logged))
		}
	})

	t.Run("GradleToolWindow", func(t *testing.T) {
		root := t.TempDir()
		writeSearchFixture(t, root, "settings.gradle", "rootProject.name = 'gradle-demo'\ninclude(':app')\n")
		writeSearchFixture(t, root, "build.gradle", "plugins { id 'java' }\ndependencies {\n  implementation 'org.slf4j:slf4j-api:2.0.12'\n}\n")
		writeSearchFixture(t, root, "src/main/java/Main.java", "public class Main { public static void main(String[] args) {} }\n")
		gradleLog := filepath.Join(t.TempDir(), "gradle-tool.log")
		t.Setenv("GRADLE_TOOL_TEST_LOG", gradleLog)
		gradlewPath := filepath.Join(root, "gradlew")
		if err := os.WriteFile(gradlewPath, []byte("#!/bin/sh\nprintf 'GRADLE:%s\\n' \"$*\" >> \"$GRADLE_TOOL_TEST_LOG\"\nprintf 'gradle tool ok: %s\\n' \"$*\"\n"), 0700); err != nil {
			t.Fatal(err)
		}
		writeSearchFixture(t, root, "gradle/wrapper/gradle-wrapper.jar", "PK")

		var w *workbench
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			cx.ProvideStorage(t.Name(), 0)
			cx.Storage().Clear()
			cx.SetLocale("en")
			w = newWorkbench(cx)
			openTrustedFixture(t, w, root)
			return w.view()
		}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

		app.WaitFor("id:right-tool-stripe >> id:gradle.toggle", uiWait)
		if app.Exists("id:maven.toggle") {
			t.Fatal("Maven button appeared on a Gradle-only project")
		}
		app.Press("id:gradle.toggle")
		app.WaitFor("id:gradle-tool-window", uiWait)
		app.WaitFor("id:gradle.tree >> text:gradle-demo", uiWait)
		app.WaitFor("id:gradle.tree >> text::app", uiWait)
		app.WaitFor("id:gradle.tree >> text:assemble", uiWait)
		app.WaitFor("id:gradle.tree >> text:implementation: org.slf4j:slf4j-api:2.0.12", uiWait)

		app.WaitFor("id:gradle.modeToggle >> text:Build & Run: Gradle", uiWait)
		app.Press("id:gradle.tree >> text:clean")
		app.Press("id:gradle.runTask")
		app.WaitFor("id:run-output >> text:gradle tool ok: clean", executionWait)

		app.Press("id:gradle.modeToggle")
		app.WaitFor("id:gradle.modeToggle >> text:Build & Run: IDE", uiWait)
		if runUsing := readOnUI(app, func() string { return w.effectiveGradlePreferences(root).RunUsing }); runUsing != "ide" {
			t.Fatalf("Gradle mode toggle RunUsing = %q, want ide", runUsing)
		}
	})
}
