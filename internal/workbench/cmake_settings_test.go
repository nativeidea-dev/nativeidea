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

func TestCMakeSettingsApplyCancelProfilesAndEnvironment(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "CMakeLists.txt", "project(settingsFixture)\n")
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(960, 640))
	open := func() *nsgotest.Surface {
		settings := openSettingsSearchResult(t, app, "CMake profiles", "CMake")
		settings.WaitFor("id:settings.cmake.profile.0", uiWait)
		return settings
	}
	settings := open()
	if got := settings.Find("id:settings.cmake.buildType").Text; got != "Debug" {
		t.Fatalf("default CMake build type = %q, want Debug, effective profile is %#v", got, w.effectiveCMakeProfile(root, 0))
	}
	settings.Press("id:settings.cmake.project")
	settings.Clear("id:settings.cmake.name")
	settings.Type("id:settings.cmake.name", "Project Debug")
	settings.Press("id:settings.cmake.env.add")
	settings.WaitFor("id:settings.cmake.env.0.name", uiWait)
	settings.Clear("id:settings.cmake.env.0.name")
	settings.Type("id:settings.cmake.env.0.name", "FIXTURE_MODE")
	settings.Key("Enter")
	settings.Type("id:settings.cmake.env.0.value", "project")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if got := w.effectiveCMakeProfile(root, 0); got.Name != "Debug" || got.Env["FIXTURE_MODE"] != "" {
		t.Fatalf("Cancel persisted CMake profile changes: %#v", got)
	}

	settings = open()
	settings.Press("id:settings.cmake.project")
	settings.Clear("id:settings.cmake.name")
	settings.Type("id:settings.cmake.name", "Project Debug")
	settings.Clear("id:settings.cmake.generator")
	settings.Type("id:settings.cmake.generator", "Ninja Multi-Config")
	settings.Press("id:settings.cmake.env.add")
	settings.WaitFor("id:settings.cmake.env.0.name", uiWait)
	settings.Clear("id:settings.cmake.env.0.name")
	settings.Type("id:settings.cmake.env.0.name", "FIXTURE_MODE")
	settings.Key("Enter")
	settings.Type("id:settings.cmake.env.0.value", "project")
	settings.Press("id:settings.cmake.add")
	settings.WaitFor("id:settings.cmake.profile.1", uiWait)
	settings.Clear("id:settings.cmake.name")
	settings.Type("id:settings.cmake.name", "Release")
	settings.Press("id:settings.cmake.profile.0")
	settings.Press("id:settings.apply")
	got := w.effectiveCMakeProfile(root, 0)
	if got.Name != "Project Debug" || got.Generator != "Ninja Multi-Config" || got.Env["FIXTURE_MODE"] != "project" {
		t.Fatalf("Apply persisted project CMake profile = %#v", got)
	}
	if release := w.effectiveCMakeProfile(root, 1); release.Name != "Release" {
		t.Fatalf("Apply persisted second CMake profile = %#v", release)
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = open()
	if got := settings.Find("id:settings.cmake.name").Text; got != "Project Debug" {
		t.Fatalf("reopened CMake profile = %q, want Project Debug", got)
	}
	settings.Press("id:settings.cmake.global")
	if got := settings.Find("id:settings.cmake.name").Text; got != "Debug" {
		t.Fatalf("global CMake profile = %q, want Debug", got)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestCMakeBuildUsesProfileAndNavigatesDiagnostics(t *testing.T) {
	if os.PathSeparator == '\\' {
		t.Skip("the fixture uses a POSIX cmake shim")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "CMakeLists.txt", "project(buildFixture C)\n")
	const source = "int main(void) { return missingSymbol; }\n"
	writeSearchFixture(t, root, "main.c", source)
	toolDirectory := t.TempDir()
	cmakePath := filepath.Join(toolDirectory, "cmake")
	logPath := filepath.Join(t.TempDir(), "cmake-arguments.txt")
	if err := os.WriteFile(cmakePath, []byte("#!/bin/sh\nprintf '<%s>\\n' \"$@\" >> \"$CMAKE_TEST_LOG\"\nprintf 'mode=%s\\n' \"$FIXTURE_MODE\" >> \"$CMAKE_TEST_LOG\"\nif [ \"$1\" = \"--build\" ]; then\n  printf 'main.c:1:25: error: use of undeclared identifier missingSymbol\\n'\n  exit 1\nfi\nprintf 'configured\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", toolDirectory+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CMAKE_TEST_LOG", logPath)
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(960, 640), nsgotest.PendingAlerts())
	app.WaitFor("id:folder-entries", uiWait)
	profile := workspace.CMakeProfile{Name: "Build fixture", BuildType: "Release", Generator: "Ninja",
		CMakeArgs: []string{"-DFIXTURE_OPTION=two words"}, BuildArgs: []string{"--verbose"},
		BuildDir: "cmake-build-ci", Env: map[string]string{"FIXTURE_MODE": "profile"}}
	app.Post(func() {
		settings := defaultCMakeSettings()
		settings.Projects[root] = []workspace.CMakeProfile{profile}
		if err := w.cmakePreferences.Set(settings); err != nil {
			t.Errorf("set CMake profile: %v", err)
		}
	})
	app.Settle()
	if app.Exists("id:build.start") {
		t.Fatal("standalone Build button must not appear in top main toolbar")
	}
	app.ChooseMenu("Build", "CMake", "Build CMake project")
	app.WaitFor("id:build-tree >> role:treeitem main.c", executionWait)
	app.WaitFor("id:build.detail >> text:use of undeclared identifier missingSymbol", uiWait)
	app.WaitFor("role:tab main.c", uiWait)
	app.Press("id:build.source")
	if got := app.Find("id:caret-position").Text; got != "1:25" {
		t.Fatalf("CMake diagnostic navigated to %q, want 1:25", got)
	}
	arguments, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"<-S>", "<.>", "<-B>", "<cmake-build-ci>", "<-G>", "<Ninja>",
		"<-DCMAKE_BUILD_TYPE=Release>", "<-DFIXTURE_OPTION=two words>", "<--build>", "<--verbose>", "mode=profile"} {
		if !strings.Contains(string(arguments), expected) {
			t.Errorf("CMake invocation did not contain %q:\n%s", expected, arguments)
		}
	}
	var session *goExecution
	var visible bool
	app.Post(func() {
		tree := w.project.Get()
		session = tree.executions.build.Get()
		visible = tree.docks.visible(buildPaneID)
	})
	app.Settle()
	if session == nil {
		t.Fatal("CMake execution did not create a Build session")
	}
	if session.config.BuildTool != "cmake" || session.config.BuildToolProfile != 0 || !session.config.BuildToolBuild {
		t.Fatalf("Build session has the wrong CMake configuration: %#v", session.config)
	}
	if result := session.build.Get(); result == nil || len(result.messages) != 1 || result.messages[0].Path != "main.c" {
		t.Fatalf("Build session contains unexpected CMake diagnostics: %#v", result)
	}
	if !visible {
		t.Fatal("CMake build did not show the Build tool window")
	}
}
