package workbench

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestMavenSettingsApplyCancelResetAndRunConfiguration(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "pom.xml", "<project/>\n")
	mavenHome := filepath.Join(t.TempDir(), "maven")
	daemonHome := filepath.Join(t.TempDir(), "mvnd")
	log := filepath.Join(t.TempDir(), "maven.log")
	writeMavenWorkbenchExecutable(t, filepath.Join(mavenHome, "bin", "mvn"), mavenWorkbenchScript("maven"))
	writeMavenWorkbenchExecutable(t, filepath.Join(daemonHome, "bin", "mvnd"), mavenWorkbenchScript("daemon"))
	settingsFile := filepath.Join(t.TempDir(), "settings.xml")
	toolchainsFile := filepath.Join(t.TempDir(), "toolchains.xml")
	repository := filepath.Join(t.TempDir(), "repository")
	jdk := filepath.Join(t.TempDir(), "jdk")
	t.Setenv("MAVEN_SETTINGS_TEST_LOG", log)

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
		settings := openSettingsSearchResult(t, app, "Maven home path", "Maven")
		settings.WaitFor("id:settings.maven.home", uiWait)
		return settings
	}
	settings := open()
	for _, id := range []string{"settings.maven.updateSnapshots", "settings.maven.threads", "settings.maven.home",
		"settings.maven.userSettings", "settings.maven.localRepository", "settings.maven.toolchains",
		"settings.maven.runnerJre", "settings.maven.activeProfiles", "settings.maven.daemon"} {
		if !settings.Exists("id:" + id) {
			t.Fatalf("Maven settings page is missing %s", id)
		}
	}
	if !settings.Exists("id:settings.maven.threads.hint") || !settings.Exists("id:settings.maven.home.hint") {
		t.Fatal("Maven settings page is missing explanatory hints")
	}
	if nsgotest.Target() == "macos" {
		if captureIsBlack(settings.Capture()) {
			window := orderWelcomeCaptureWindow(t, 0, "Settings")
			defer orderWelcomeCaptureWindow(t, window, "")
		}
		settings.Screenshot("settings-maven-default")
	}
	settings.Type("id:settings.maven.threads", "2.5C")
	settings.Type("id:settings.maven.home", mavenHome)
	settings.Type("id:settings.maven.userSettings", settingsFile)
	settings.Type("id:settings.maven.localRepository", repository)
	settings.Type("id:settings.maven.toolchains", toolchainsFile)
	settings.Type("id:settings.maven.runnerJre", jdk)
	settings.Type("id:settings.maven.activeProfiles", "dev,integration")
	settings.Press("id:settings.maven.updateSnapshots")
	settings.Press("id:settings.maven.daemon")
	settings.WaitFor("id:settings.maven.daemonHome", uiWait)
	settings.Type("id:settings.maven.daemonHome", daemonHome)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if got := w.effectiveMavenPreferences(root); got != (mavenPreferences{}) {
		t.Fatalf("Cancel persisted Maven settings: %#v", got)
	}

	settings = open()
	settings.Type("id:settings.maven.threads", "2.5C")
	settings.Type("id:settings.maven.home", mavenHome)
	settings.Type("id:settings.maven.userSettings", settingsFile)
	settings.Type("id:settings.maven.localRepository", repository)
	settings.Type("id:settings.maven.toolchains", toolchainsFile)
	settings.Type("id:settings.maven.runnerJre", jdk)
	settings.Type("id:settings.maven.activeProfiles", "dev,integration")
	settings.Press("id:settings.maven.updateSnapshots")
	settings.Press("id:settings.maven.daemon")
	settings.Type("id:settings.maven.daemonHome", daemonHome)
	settings.Press("id:settings.apply")
	want := mavenPreferences{Home: mavenHome, UserSettings: settingsFile, LocalRepository: repository, Toolchains: toolchainsFile,
		RunnerJRE: jdk, ActiveProfiles: "dev,integration", Threads: "2.5C", DaemonHome: daemonHome, UpdateSnapshots: true, Daemon: true}
	if got := w.effectiveMavenPreferences(root); got != want {
		t.Fatalf("Apply persisted Maven settings = %#v, want %#v", got, want)
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = open()
	if settings.Find("id:settings.maven.threads").Text != "2.5C" ||
		settings.Find("id:settings.maven.home").Text != mavenHome ||
		settings.Find("id:settings.maven.activeProfiles").Text != "dev,integration" ||
		!settings.Find("id:settings.maven.daemon").Props.Checked {
		t.Fatal("reopening Maven settings did not restore the applied project preferences")
	}
	settings.Type("id:settings.maven.threads", "1C")
	settings.Press("id:settings.reset")
	if settings.Find("id:settings.maven.threads").Text != "2.5C" ||
		settings.Find("id:settings.maven.home").Text != mavenHome || !settings.Find("id:settings.maven.daemon").Props.Checked {
		t.Fatal("Reset did not restore the applied Maven preferences")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if got := w.effectiveMavenPreferences(root); got != want {
		t.Fatalf("Cancel after Reset changed applied Maven settings: %#v", got)
	}

	app.Post(func() {
		tree := w.project.Get()
		w.startExecution(tree, goRunConfig{ID: "maven-fixture", Name: "Maven fixture", TypeID: "maven",
			Executable: "mvn", ArgumentsText: "clean -Pcustom package", WorkingDirectory: "."})
	})
	app.WaitFor("id:run-output >> text:maven output", executionWait)
	contents, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"daemon\n", "JAVA_HOME=" + jdk, "<-U>", "<-T>", "<2.5C>",
		"<-s>", "<" + settingsFile + ">", "<-t>", "<" + toolchainsFile + ">",
		"<-Dmaven.repo.local=" + repository + ">", "<-Pcustom>", "<clean>", "<package>"} {
		if !strings.Contains(string(contents), expected) {
			t.Errorf("Maven run configuration did not consume %q:\n%s", expected, contents)
		}
	}
	if strings.Contains(string(contents), "<dev,integration>") {
		t.Fatalf("the active profile setting replaced the run configuration's -P option:\n%s", contents)
	}
}

func mavenWorkbenchScript(kind string) string {
	return "#!/bin/sh\nprintf '" + kind + "\\n' >> \"$MAVEN_SETTINGS_TEST_LOG\"\nprintf 'JAVA_HOME=%s\\n' \"$JAVA_HOME\" >> \"$MAVEN_SETTINGS_TEST_LOG\"\nprintf '<%s>\\n' \"$@\" >> \"$MAVEN_SETTINGS_TEST_LOG\"\nprintf 'maven output\\n'\n"
}

func writeMavenWorkbenchExecutable(t *testing.T, path, script string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
}

func TestMavenSettingsAutoDetectionDirectBinaryAndLocalizedNotFound(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX launcher fixture")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "pom.xml", "<project/>\n")

	// Simulate stripped macOS GUI launch environment while providing a login-shell Maven install.
	// Use an empty temp dir for PATH so Ubuntu runners' pre-installed /usr/bin/mvn does not intercept auto-detection.
	t.Setenv("PATH", t.TempDir())
	t.Setenv("MAVEN_HOME", "")
	t.Setenv("M2_HOME", "")
	t.Setenv("JAVA_HOME", "")

	loginMavenHome := filepath.Join(t.TempDir(), "apache-maven-3.9.16")
	loginMavenBin := filepath.Join(loginMavenHome, "bin", "mvn")
	writeMavenWorkbenchExecutable(t, loginMavenBin, mavenWorkbenchScript("login-mvn"))
	if err := os.MkdirAll(filepath.Join(loginMavenHome, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(loginMavenHome, "lib", "maven-core-3.9.16.jar"), []byte("jar"), 0o644); err != nil {
		t.Fatal(err)
	}
	restoreLogin := workspace.SetLoginShellEnvForTest(map[string]string{
		"PATH": filepath.Join(loginMavenHome, "bin") + ":/usr/bin:/bin",
	})
	defer restoreLogin()

	customDirectBin := filepath.Join(t.TempDir(), "custom-bin", "mvn")
	logPath := filepath.Join(t.TempDir(), "custom-maven.log")
	writeMavenWorkbenchExecutable(t, customDirectBin, mavenWorkbenchScript("custom-direct"))
	t.Setenv("MAVEN_SETTINGS_TEST_LOG", logPath)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

	settings := openSettingsSearchResult(t, app, "Maven home path", "Maven")
	settings.WaitFor("id:settings.maven.detected", uiWait)
	settings.WaitFor("text:Apache Maven 3.9.16", uiWait)
	detected := settings.Find("id:settings.maven.detected").Text
	if !strings.Contains(detected, loginMavenBin) {
		t.Fatalf("settings.maven.detected = %q, want detected executable %q", detected, loginMavenBin)
	}

	// Configure a direct Maven executable path (not just a home directory) and verify it runs.
	settings.Type("id:settings.maven.home", customDirectBin)
	settings.WaitFor("text:(Settings)", uiWait)
	if got := settings.Find("id:settings.maven.detected").Text; !strings.Contains(got, customDirectBin) {
		t.Fatalf("settings.maven.detected after direct bin = %q, want %q", got, customDirectBin)
	}
	settings.Press("id:settings.apply")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	app.Post(func() {
		tree := w.project.Get()
		w.startExecution(tree, goRunConfig{
			ID:               "maven-direct-bin",
			Name:             "Maven direct bin",
			TypeID:           "maven",
			Executable:       "mvn",
			ArgumentsText:    "validate",
			WorkingDirectory: ".",
		})
	})
	app.WaitFor("id:run-output >> text:maven output", executionWait)
	logged, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(logged), "custom-direct\n") || !strings.Contains(string(logged), "<validate>") {
		t.Fatalf("custom direct Maven binary was not invoked:\n%s", logged)
	}

	// Verify localized actionable MavenNotFoundError messages in English and Simplified Chinese.
	notFoundErr := &workspace.MavenNotFoundError{Executable: "mvn", Checked: []string{"mvnw", "PATH"}}
	var enMsg, zhMsg string
	app.Post(func() {
		w.cx.SetLocale("en")
		enMsg = w.reason(notFoundErr)
		w.cx.SetLocale("zh-Hans")
		zhMsg = w.reason(notFoundErr)
		w.cx.SetLocale("en")
	})
	app.Settle()
	if !strings.Contains(enMsg, "Settings > Build, Execution, Deployment > Build Tools > Maven") || !strings.Contains(enMsg, "PATH") {
		t.Fatalf("English MavenNotFoundError message = %q", enMsg)
	}
	if !strings.Contains(zhMsg, "构建工具 > Maven") || !strings.Contains(zhMsg, "PATH") {
		t.Fatalf("Chinese MavenNotFoundError message = %q", zhMsg)
	}
}
