package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestFlutterDartVersionParsing(t *testing.T) {
	fVer, fChan, fDart := ParseFlutterVersionOutput("Flutter 3.24.3 • channel stable • https://github.com/flutter/flutter.git\nTools • Dart 3.5.3 • DevTools 2.37.3")
	if fVer != "3.24.3" || fChan != "stable" || fDart != "3.5.3" {
		t.Fatalf("ParseFlutterVersionOutput = (%q, %q, %q)", fVer, fChan, fDart)
	}
	if got := ParseDartVersionOutput("Dart SDK version: 3.5.3 (stable) (Wed Sep 11 16:22:47 2024 +0000) on \"macos_arm64\""); got != "3.5.3" {
		t.Fatalf("ParseDartVersionOutput = %q, want 3.5.3", got)
	}
}

func TestFlutterDartDiscoveryHintsProbeAndTrust(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake POSIX shell script")
	}
	root := t.TempDir()
	pubspec := "name: sample_app\nenvironment:\n  sdk: '>=3.5.0 <4.0.0'\n  flutter: '>=3.24.0'\ndependencies:\n  flutter:\n    sdk: flutter\n"
	if err := os.WriteFile(filepath.Join(root, "pubspec.yaml"), []byte(pubspec), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".fvmrc"), []byte(`{"flutter":"3.24.3"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	flutterSDK := filepath.Join(t.TempDir(), "flutter-sdk")
	embeddedDartSDK := filepath.Join(flutterSDK, "bin", "cache", "dart-sdk")
	standaloneDartSDK := filepath.Join(t.TempDir(), "dart-sdk")
	fvmCache := t.TempDir()
	fvmSDK := filepath.Join(fvmCache, "3.24.3")
	sentinel := filepath.Join(t.TempDir(), "flutter_ran")

	writeFakeExecutable(t, filepath.Join(flutterSDK, "bin", "flutter"), "#!/bin/sh\necho ran > "+sentinel+"\necho 'Flutter 3.24.3 • channel stable • https://example.invalid'\necho 'Tools • Dart 3.5.3 • DevTools 2.37.3'\n")
	writeFakeExecutable(t, filepath.Join(embeddedDartSDK, "bin", "dart"), "#!/bin/sh\necho ran > "+sentinel+"\necho 'Dart SDK version: 3.5.3 (stable) on \"macos_arm64\"'\n")
	writeFakeExecutable(t, filepath.Join(standaloneDartSDK, "bin", "dart"), "#!/bin/sh\necho 'Dart SDK version: 3.6.0 (stable)'\n")
	writeFakeExecutable(t, filepath.Join(fvmSDK, "bin", "flutter"), "#!/bin/sh\necho 'Flutter 3.24.3 • channel stable'\n")

	t.Setenv("FLUTTER_ROOT", flutterSDK)
	t.Setenv("DART_SDK", standaloneDartSDK)
	t.Setenv("FVM_CACHE_PATH", fvmCache)
	t.Setenv("PATH", "")

	flutters := DiscoverFlutterSDKs(root, "")
	if len(flutters) < 2 {
		t.Fatalf("DiscoverFlutterSDKs expected env + fvm SDKs, got %+v", flutters)
	}
	if flutters[0].Path != flutterSDK || flutters[0].DartSDKPath != embeddedDartSDK {
		t.Fatalf("unexpected primary Flutter SDK candidate: %+v", flutters[0])
	}

	darts := DiscoverDartSDKs(root, flutterSDK, "")
	hasEmbedded, hasEnv := false, false
	for _, d := range darts {
		if d.Path == embeddedDartSDK && d.Source == "flutter" {
			hasEmbedded = true
		}
		if d.Path == standaloneDartSDK && d.Source == "env" {
			hasEnv = true
		}
	}
	if !hasEmbedded || !hasEnv {
		t.Fatalf("DiscoverDartSDKs missing embedded or env Dart SDK: %+v", darts)
	}

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}

	// Restricted Mode
	folder.SetRestricted(true)
	hints := folder.ReadFlutterDartProjectHints()
	if !hints.HasPubspec || hints.PackageName != "sample_app" || hints.SDKConstraint != ">=3.5.0 <4.0.0" || !hints.UsesFlutter || hints.FVMVersion != "3.24.3" {
		t.Fatalf("ReadFlutterDartProjectHints() = %+v", hints)
	}
	if _, err := folder.ProbeFlutterDartSDK(context.Background(), DefaultFlutterDartSettings()); !errors.Is(err, ErrRestricted) {
		t.Fatalf("ProbeFlutterDartSDK in Restricted Mode = %v, want ErrRestricted", err)
	}
	if _, err := os.Stat(sentinel); err == nil {
		t.Fatal("Flutter/Dart executable ran while project was in Restricted Mode")
	}

	// Trusted Mode
	folder.SetRestricted(false)
	info, err := folder.ProbeFlutterDartSDK(context.Background(), DefaultFlutterDartSettings())
	if err != nil {
		t.Fatalf("ProbeFlutterDartSDK failed: %v", err)
	}
	if info.FlutterVersion != "3.24.3" || info.FlutterChannel != "stable" || info.DartVersion != "3.5.3" || info.DartSDKPath != embeddedDartSDK {
		t.Fatalf("unexpected FlutterDartSDKInfo: %+v", info)
	}
}
