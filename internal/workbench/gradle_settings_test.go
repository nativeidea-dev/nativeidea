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

func TestGradleSettingsApplyCancelAndRunConfiguration(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "build.gradle", "plugins { id 'java' }\n")
	gradleHome := t.TempDir()
	jdkHome := t.TempDir()
	log := filepath.Join(t.TempDir(), "gradle.log")
	gradle := filepath.Join(gradleHome, "bin", "gradle")
	if err := os.MkdirAll(filepath.Dir(gradle), 0700); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nprintf 'JAVA_HOME=%s\\n' \"$JAVA_HOME\" >> \"$GRADLE_SETTINGS_TEST_LOG\"\nprintf 'GRADLE_USER_HOME=%s\\n' \"$GRADLE_USER_HOME\" >> \"$GRADLE_SETTINGS_TEST_LOG\"\nprintf '<%s>\\n' \"$@\" >> \"$GRADLE_SETTINGS_TEST_LOG\"\nprintf 'gradle settings run finished\\n'\n"
	if err := os.WriteFile(gradle, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GRADLE_SETTINGS_TEST_LOG", log)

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
		settings := openSettingsSearchResult(t, app, "Gradle JVM", "Gradle")
		settings.WaitFor("id:settings.gradle.runUsing", uiWait)
		return settings
	}
	settings := open()
	if !settings.Exists("id:settings.gradle.userHome.hint") || !settings.Exists("id:settings.gradle.distribution.hint") || !settings.Exists("id:settings.gradle.jvm.hint") {
		t.Fatal("Gradle settings are missing the Gradle user home or distribution hint")
	}
	userHomeBounds := settings.Find("id:settings.gradle.userHome").Bounds()
	runUsingBounds := settings.Find("id:settings.gradle.runUsing").Bounds()
	distributionBounds := settings.Find("id:settings.gradle.distribution").Bounds()
	jvmBounds := settings.Find("id:settings.gradle.jvm").Bounds()
	if userHomeBounds.Origin.X != runUsingBounds.Origin.X || runUsingBounds.Origin.X != distributionBounds.Origin.X ||
		distributionBounds.Origin.X != jvmBounds.Origin.X || userHomeBounds.Origin.Y >= runUsingBounds.Origin.Y ||
		runUsingBounds.Origin.Y >= distributionBounds.Origin.Y || distributionBounds.Origin.Y >= jvmBounds.Origin.Y {
		t.Fatalf("Gradle settings controls are misaligned: userHome=%v runUsing=%v distribution=%v jvm=%v",
			userHomeBounds, runUsingBounds, distributionBounds, jvmBounds)
	}
	if nsgotest.Target() == "macos" {
		if captureIsBlack(settings.Capture()) {
			window := orderWelcomeCaptureWindow(t, 0, "Settings")
			defer orderWelcomeCaptureWindow(t, window, "")
		}
		settings.Screenshot("settings-gradle-default")
	}
	settings.Press("id:settings.gradle.distribution")
	if !settings.Find(`role:menuitemradio "Gradle wrapper"`).Props.Checked {
		t.Fatal("default Gradle distribution is not Gradle wrapper")
	}
	settings.Press(`role:menuitemradio "Local installation"`)
	settings.Type("id:settings.gradle.home", gradleHome)
	settings.Type("id:settings.gradle.jvm", jdkHome)
	settings.Type("id:settings.gradle.userHome", "gradle-user-home")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if got := w.effectiveGradlePreferences(root); got.Distribution != "wrapper" || got.Home != "" || got.JVM != "" || got.UserHome != "" {
		t.Fatalf("Cancel persisted Gradle settings: %#v", got)
	}

	settings = open()
	settings.Press("id:settings.gradle.distribution")
	settings.Press(`role:menuitemradio "Local installation"`)
	settings.WaitFor("id:settings.gradle.distribution >> text:Local installation", uiWait)
	for _, width := range []core.Points{1120, 580, 520} {
		settings.Resize(width, 760)
		distributionBounds = settings.Find("id:settings.gradle.distribution").Bounds()
		localHomeBounds := settings.Find("id:settings.gradle.home").Bounds()
		if nsgotest.Target() == "macos" && width == 1120 {
			settings.Screenshot("settings-gradle-local")
		}
		if localHomeBounds.Size.Width < 120 {
			t.Fatalf("Gradle home path is too narrow at %v: distribution=%v home=%v", width, distributionBounds, localHomeBounds)
		}
		if width == 1120 {
			if localHomeBounds.Origin.X <= distributionBounds.Origin.X+distributionBounds.Size.Width ||
				localHomeBounds.Origin.Y != distributionBounds.Origin.Y {
				t.Fatalf("Gradle home should share the Distribution row at %v: distribution=%v home=%v", width, distributionBounds, localHomeBounds)
			}
		} else if localHomeBounds.Origin.X != distributionBounds.Origin.X ||
			localHomeBounds.Origin.Y <= distributionBounds.Origin.Y+distributionBounds.Size.Height {
			t.Fatalf("Gradle home should wrap below Distribution at %v: distribution=%v home=%v", width, distributionBounds, localHomeBounds)
		}
		if nsgotest.Target() == "macos" && width == 520 {
			settings.Screenshot("settings-gradle-local-narrow")
		}
	}
	settings.Resize(1120, 760)
	settings.Type("id:settings.gradle.home", gradleHome)
	settings.Type("id:settings.gradle.jvm", jdkHome)
	settings.Type("id:settings.gradle.userHome", "gradle-user-home")
	settings.Press("id:settings.gradle.runUsing")
	settings.Press(`role:menuitemradio NativeIDEA`)
	settings.Press("id:settings.apply")
	if got := w.effectiveGradlePreferences(root); got.Distribution != "local" || got.Home != gradleHome ||
		got.JVM != jdkHome || got.UserHome != "gradle-user-home" || got.RunUsing != "ide" {
		t.Fatalf("Apply persisted Gradle preferences = %#v", got)
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = open()
	settings.Press("id:settings.gradle.distribution")
	if !settings.Find(`role:menuitemradio "Local installation"`).Props.Checked {
		t.Fatal("reopening Gradle settings did not restore the local distribution")
	}
	settings.Press(`role:menuitemradio "Local installation"`)
	if settings.Find("id:settings.gradle.home").Text != gradleHome ||
		settings.Find("id:settings.gradle.jvm").Text != jdkHome ||
		settings.Find("id:settings.gradle.userHome").Text != "gradle-user-home" {
		t.Fatal("reopening Gradle settings did not restore applied project preferences")
	}
	settings.Press("id:settings.gradle.runUsing")
	settings.Press(`role:menuitemradio Gradle`)
	settings.Press("id:settings.reset")
	settings.Press("id:settings.gradle.distribution")
	if !settings.Find(`role:menuitemradio "Local installation"`).Props.Checked || !settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Reset did not restore the applied Gradle settings")
	}
	settings.Press(`role:menuitemradio "Local installation"`)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	app.Post(func() {
		tree := w.project.Get()
		w.startExecution(tree, goRunConfig{ID: "gradle-fixture", Name: "Gradle fixture", TypeID: "gradle",
			Executable: "gradle", ArgumentsText: "tasks", WorkingDirectory: ".",
			Task: workspace.GoTask{Kind: workspace.GoRun, Directory: "."}})
	})
	app.WaitFor("id:run-output >> text:gradle settings run finished", executionWait)
	contents, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"JAVA_HOME=" + jdkHome, "GRADLE_USER_HOME=" + filepath.Join(root, "gradle-user-home"), "<tasks>"} {
		if !strings.Contains(string(contents), expected) {
			t.Errorf("Gradle run did not consume the applied setting %q:\n%s", expected, contents)
		}
	}
}
