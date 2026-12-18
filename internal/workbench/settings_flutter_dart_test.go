package workbench

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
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
	embeddedDartSDK := filepath.Join(flutterSDK, "bin", "cache", "dart-sdk")
	writeToolchainScript(t, filepath.Join(flutterSDK, "bin", "flutter"), "#!/bin/sh\necho 'Flutter 3.24.3 • channel stable • https://example.invalid'\necho 'Tools • Dart 3.5.3 • DevTools 2.37.3'\n")
	writeToolchainScript(t, filepath.Join(embeddedDartSDK, "bin", "dart"), "#!/bin/sh\necho 'Dart SDK version: 3.5.3 (stable)'\n")
	t.Setenv("FLUTTER_ROOT", flutterSDK)
	t.Setenv("DART_SDK", "")
	t.Setenv("FVM_CACHE_PATH", t.TempDir())
	t.Setenv("PATH", t.TempDir())

	app := startLocalProject(t, root)
	settings := openSettingsSearchResult(t, app, "Dart & Flutter", "Flutter")
	settings.WaitFor("id:settings.flutterDart.enableDart", uiWait)
	settings.WaitFor("id:settings.flutterDart.projectHint", uiWait)
	if hint := settings.Find("id:settings.flutterDart.projectHint").Text; !strings.Contains(hint, "demo_flutter") || !strings.Contains(hint, "3.24.3") {
		t.Fatalf("unexpected Flutter/Dart project hint: %q", hint)
	}

	settings.Press("id:settings.flutterDart.validate")
	settings.WaitFor("id:settings.flutterDart.status", uiWait)
	if got := settings.Find("id:settings.flutterDart.status").Text; !strings.Contains(got, "3.24.3") || !strings.Contains(got, "3.5.3") {
		t.Fatalf("unexpected Flutter/Dart validation status: %q", got)
	}

	// Verify shared Dart closing-labels preference toggles and resets cleanly.
	settings.ScrollIntoView("id:settings.flutterDart.closingLabels")
	if !settings.Find("id:settings.flutterDart.closingLabels").Props.Checked {
		t.Fatal("closing labels should be enabled by default")
	}
	settings.Press("id:settings.flutterDart.closingLabels")
	settings.WaitFor("id:settings.reset", uiWait)
	settings.Press("id:settings.reset")
	if !settings.Find("id:settings.flutterDart.closingLabels").Props.Checked {
		t.Fatal("Reset did not restore shared closing labels setting")
	}

	// Cancel discards edits.
	settings.ScrollIntoView("id:settings.flutterDart.pubOffline")
	settings.Press("id:settings.flutterDart.pubOffline")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "Dart & Flutter", "Flutter")
	settings.WaitFor("id:settings.flutterDart.flutterSDK", uiWait)
	settings.ScrollIntoView("id:settings.flutterDart.pubOffline")
	if settings.Find("id:settings.flutterDart.pubOffline").Props.Checked {
		t.Fatal("Cancel did not discard pubOffline change")
	}

	// Edit, Apply, OK, and verify persistence (including shared closing labels in Inlay Hints).
	settings.ScrollIntoView("id:settings.flutterDart.flutterSDK")
	settings.Type("id:settings.flutterDart.flutterSDK", flutterSDK)
	settings.Type("id:settings.flutterDart.dartSDK", embeddedDartSDK)
	settings.ScrollIntoView("id:settings.flutterDart.analysisArgs")
	settings.Type("id:settings.flutterDart.analysisArgs", "--client-id=nativeidea")
	settings.Press("id:settings.flutterDart.closingLabels")
	settings.ScrollIntoView("id:settings.flutterDart.pubGetOnChange")
	settings.Press("id:settings.flutterDart.pubGetOnChange")
	settings.Press("id:settings.flutterDart.pubOffline")

	settings.Press("id:settings.apply")
	if !settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Apply left Flutter/Dart settings pending")
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "Dart & Flutter", "Flutter")
	settings.WaitFor("id:settings.flutterDart.flutterSDK", uiWait)
	if got := settings.Find("id:settings.flutterDart.flutterSDK").Text; got != flutterSDK {
		t.Fatalf("Flutter SDK after reopen = %q, want %q", got, flutterSDK)
	}
	if got := settings.Find("id:settings.flutterDart.dartSDK").Text; got != embeddedDartSDK {
		t.Fatalf("Dart SDK after reopen = %q, want %q", got, embeddedDartSDK)
	}
	settings.ScrollIntoView("id:settings.flutterDart.closingLabels")
	if settings.Find("id:settings.flutterDart.closingLabels").Props.Checked {
		t.Fatal("closingLabels=false did not persist")
	}
	if got := settings.Find("id:settings.flutterDart.analysisArgs").Text; got != "--client-id=nativeidea" {
		t.Fatalf("analysisArgs after reopen = %q", got)
	}
	settings.ScrollIntoView("id:settings.flutterDart.pubOffline")
	if !settings.Find("id:settings.flutterDart.pubGetOnChange").Props.Checked || !settings.Find("id:settings.flutterDart.pubOffline").Props.Checked {
		t.Fatal("Pub options did not persist")
	}

	// Confirm the shared closing-labels preference is reflected in Editor > Inlay Hints too.
	settings.Clear("id:settings.search")
	settings.Type("id:settings.search", "Inlay Hints")
	settings.Press("id:settings.sections >> role:treeitem \"Inlay Hints\"")
	settings.WaitFor("id:settings.inlayHints.category.closingLabels", uiWait)
	settings.Press("id:settings.inlayHints.category.closingLabels")
	settings.WaitFor("id:settings.inlayHints.closingLabels", uiWait)
	if settings.Find("id:settings.inlayHints.closingLabels").Props.Checked {
		t.Fatal("shared closingLabels change from Dart & Flutter did not sync to Inlay Hints")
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
	settings := openSettingsSearchResult(t, app, "Dart & Flutter", "Flutter")
	settings.WaitFor("id:settings.flutterDart.validate", uiWait)
	settings.Press("id:settings.flutterDart.validate")
	settings.WaitFor("id:settings.flutterDart.status", uiWait)
	if _, err := os.Stat(sentinel); err == nil {
		t.Fatal("Flutter executable ran from Settings while project was in Restricted Mode")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
