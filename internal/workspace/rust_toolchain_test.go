package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"testing"
)

func writeFakeToolchainExecutable(t *testing.T, dir, name, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell stub scripts require a Unix-like host")
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReadRustToolchainHint(t *testing.T) {
	t.Run("toml", func(t *testing.T) {
		root := t.TempDir()
		content := "# comment\n[toolchain]\nchannel = \"1.84.1\" # pinned\ncomponents = [\"rustfmt\"]\n"
		if err := os.WriteFile(filepath.Join(root, "rust-toolchain.toml"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		folder, err := OpenFolder(root)
		if err != nil {
			t.Fatal(err)
		}
		folder.SetRestricted(true)
		hint, err := folder.ReadRustToolchainHint()
		if err != nil {
			t.Fatalf("ReadRustToolchainHint in Restricted Mode failed: %v", err)
		}
		if hint.Channel != "1.84.1" || hint.Source != "rust-toolchain.toml" {
			t.Fatalf("got hint %+v, want channel=1.84.1 source=rust-toolchain.toml", hint)
		}
	})

	t.Run("legacy", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "rust-toolchain"), []byte("# default\nnightly-2026-06-01\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		folder, err := OpenFolder(root)
		if err != nil {
			t.Fatal(err)
		}
		hint, err := folder.ReadRustToolchainHint()
		if err != nil {
			t.Fatal(err)
		}
		if hint.Channel != "nightly-2026-06-01" || hint.Source != "rust-toolchain" {
			t.Fatalf("got hint %+v, want nightly-2026-06-01 from rust-toolchain", hint)
		}
	})
}

func TestDetectRustToolchainRequiresTrust(t *testing.T) {
	root := t.TempDir()
	binDir := t.TempDir()
	marker := filepath.Join(t.TempDir(), "invoked")
	writeFakeToolchainExecutable(t, binDir, "rustc", `touch "`+marker+`"; echo "rustc 1.85.0"`)
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	folder.SetRestricted(true)
	_, err = folder.DetectRustToolchain(context.Background(), RustSettings{ToolchainLocation: binDir})
	if !errors.Is(err, ErrRestricted) {
		t.Fatalf("expected ErrRestricted, got %v", err)
	}
	if _, statErr := os.Stat(marker); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("external rustc stub was executed while project was restricted")
	}
}

func TestDetectRustToolchainAndAnalyzer(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "rust-toolchain.toml"), []byte("[toolchain]\nchannel = \"1.85.0\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sysroot := t.TempDir()
	stdlib := filepath.Join(sysroot, "lib", "rustlib", "src", "rust", "library")
	if err := os.MkdirAll(stdlib, 0o755); err != nil {
		t.Fatal(err)
	}
	binDir := t.TempDir()
	writeFakeToolchainExecutable(t, binDir, "rustc", `if [ "$1" = "--version" ]; then echo "rustc 1.85.0 (abc123 2026-02-20)"; elif [ "$1" = "--print" ] && [ "$2" = "sysroot" ]; then echo "`+sysroot+`"; fi`)
	writeFakeToolchainExecutable(t, binDir, "cargo", `echo "cargo 1.85.0 (def456 2026-02-20)"`)
	writeFakeToolchainExecutable(t, binDir, "rustup", `if [ "$1" = "toolchain" ] && [ "$2" = "list" ]; then printf "stable-aarch64-apple-darwin (default)\n1.85.0-aarch64-apple-darwin (override)\nnightly-aarch64-apple-darwin\n"; fi`)
	analyzerPath := writeFakeToolchainExecutable(t, binDir, "rust-analyzer", `echo "rust-analyzer 0.3.2345"`)

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	settings := DefaultRustSettings()
	settings.ToolchainLocation = binDir
	info, err := folder.DetectRustToolchain(context.Background(), settings)
	if err != nil {
		t.Fatalf("DetectRustToolchain failed: %v", err)
	}
	if info.RustcVersion != "rustc 1.85.0 (abc123 2026-02-20)" {
		t.Fatalf("RustcVersion = %q", info.RustcVersion)
	}
	if info.CargoVersion != "cargo 1.85.0 (def456 2026-02-20)" {
		t.Fatalf("CargoVersion = %q", info.CargoVersion)
	}
	if info.Sysroot != sysroot || info.StdlibPath != stdlib {
		t.Fatalf("sysroot=%q stdlib=%q, want %q / %q", info.Sysroot, info.StdlibPath, sysroot, stdlib)
	}
	if info.ChannelHint.Channel != "1.85.0" {
		t.Fatalf("ChannelHint = %+v", info.ChannelHint)
	}
	if info.ActiveToolchain != "stable-aarch64-apple-darwin" && info.ActiveToolchain != "1.85.0-aarch64-apple-darwin" {
		t.Fatalf("ActiveToolchain = %q", info.ActiveToolchain)
	}
	if !slices.Contains(info.Toolchains, "1.85.0-aarch64-apple-darwin") || len(info.Toolchains) != 3 {
		t.Fatalf("Toolchains = %v", info.Toolchains)
	}
	if info.AnalyzerPath != analyzerPath || info.AnalyzerVersion != "rust-analyzer 0.3.2345" {
		t.Fatalf("Analyzer = %q (%q)", info.AnalyzerPath, info.AnalyzerVersion)
	}

	// Custom invalid standard library fails validation.
	bad := settings
	bad.StandardLibrary = filepath.Join(root, "missing-stdlib")
	if _, err := folder.DetectRustToolchain(context.Background(), bad); err == nil {
		t.Fatal("expected error for missing standard library path")
	}

	// Custom invalid analyzer executable fails validation.
	badAnalyzer := settings
	badAnalyzer.Analyzer.ExecutablePath = filepath.Join(root, "missing-rust-analyzer")
	if _, err := folder.DetectRustToolchain(context.Background(), badAnalyzer); err == nil {
		t.Fatal("expected error for missing rust-analyzer executable")
	}
}

func TestRustAnalyzerInitializationOptions(t *testing.T) {
	settings := DefaultRustSettings()
	settings.Analyzer.CheckCommand = RustCheckCommandClippy
	settings.Analyzer.CheckAllTargets = false
	settings.Analyzer.AllFeatures = false
	settings.Analyzer.Features = "serde, async , serde"
	settings.Analyzer.ProcMacroEnable = false
	settings.Analyzer.InlayHintsEnable = false
	settings.Analyzer.MacroExpansionEnable = false
	settings.StandardLibrary = "/custom/stdlib"

	opts := RustAnalyzerInitializationOptions(settings)
	check := opts["check"].(map[string]any)
	if check["command"] != "clippy" || check["allTargets"] != false {
		t.Fatalf("unexpected check options: %#v", check)
	}
	cargo := opts["cargo"].(map[string]any)
	if cargo["allFeatures"] != false || cargo["sysrootSrc"] != "/custom/stdlib" {
		t.Fatalf("unexpected cargo options: %#v", cargo)
	}
	if !reflect.DeepEqual(cargo["features"], []string{"serde", "async"}) {
		t.Fatalf("features = %#v, want [serde async]", cargo["features"])
	}
}
