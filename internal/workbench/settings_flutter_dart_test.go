package workbench

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestFlutterDartSettingsDiscoveryValidationAndLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake POSIX shell script")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "pubspec.yaml", "name: demo_flutter\nenvironment:\n  sdk: '>=3.5.0 <4.0.0'\n  flutter: '>=3.24.0'\ndependencies:\n  flutter:\n    sdk: flutter\n")
	writeSearchFixture(t, root, ".fvmrc", `{"flutter":"3.24.3"}`)

	flutterSDK := filepath.Join(t.TempDir(), "flutter-sdk")
	writeToolchainScript(t, filepath.Join(flutterSDK, "bin", "flutter"), "#!/bin/sh\necho 'Flutter 3.24.3 • channel stable • https://example.invalid'\n")
	t.Setenv("FLUTTER_ROOT", flutterSDK)
	t.Setenv("DART_SDK", "")
	t.Setenv("FVM_CACHE_PATH", t.TempDir())
	t.Setenv("PATH", t.TempDir())

	app := startLocalProject(t, root)
	settings := openSettingsSearchResult(t, app, "Flutter", "Flutter")
	settings.WaitFor("id:settings.flutterDart.flutterSDK", uiWait)
	settings.WaitFor("id:settings.flutterDart.flutterSDK.browse", uiWait)

	// Reset restores draft changes.
	settings.Type("id:settings.flutterDart.flutterSDK", flutterSDK)
	settings.WaitFor("id:settings.reset", uiWait)
	settings.Press("id:settings.reset")
	if got := settings.Find("id:settings.flutterDart.flutterSDK").Text; got != "" {
		t.Fatalf("Reset did not restore flutterSDK, got %q", got)
	}

	// Cancel discards edits.
	settings.Type("id:settings.flutterDart.flutterSDK", flutterSDK)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "Flutter", "Flutter")
	settings.WaitFor("id:settings.flutterDart.flutterSDK", uiWait)
	if got := settings.Find("id:settings.flutterDart.flutterSDK").Text; got != "" {
		t.Fatalf("Cancel did not discard flutterSDK, got %q", got)
	}

	// Edit, Apply, OK, and verify persistence on reopen.
	settings.Type("id:settings.flutterDart.flutterSDK", flutterSDK)
	settings.Press("id:settings.apply")
	if !settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Apply left Flutter settings pending")
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "Flutter", "Flutter")
	settings.WaitFor("id:settings.flutterDart.flutterSDK", uiWait)
	if got := settings.Find("id:settings.flutterDart.flutterSDK").Text; got != flutterSDK {
		t.Fatalf("Flutter SDK after reopen = %q, want %q", got, flutterSDK)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestFlutterDartSettingsValidationRequiresTrust(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake POSIX shell script")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "pubspec.yaml", "name: untrusted_app\n")
	flutterSDK := filepath.Join(t.TempDir(), "flutter-sdk")
	sentinel := filepath.Join(t.TempDir(), "flutter_ran")
	writeToolchainScript(t, filepath.Join(flutterSDK, "bin", "flutter"), "#!/bin/sh\necho ran > "+sentinel+"\necho 'Flutter 3.24.3 • channel stable'\n")
	t.Setenv("FLUTTER_ROOT", flutterSDK)
	t.Setenv("DART_SDK", "")
	t.Setenv("PATH", t.TempDir())

	app := startRestrictedLocalProject(t, root)
	settings := openSettingsSearchResult(t, app, "Flutter", "Flutter")
	settings.WaitFor("id:settings.flutterDart.flutterSDK", uiWait)
	if _, err := os.Stat(sentinel); err == nil {
		t.Fatal("Flutter executable ran from Settings while project was in Restricted Mode")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
