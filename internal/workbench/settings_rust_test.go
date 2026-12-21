package workbench

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/nsgotest"
)

func writeFakeToolScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell stub scripts require a Unix-like host")
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func waitTextContains(t *testing.T, s *nsgotest.Surface, selector, substr string) string {
	t.Helper()
	var got string
	s.WaitUntil(uiWait, func() bool {
		if !s.Exists(selector) {
			return false
		}
		got = s.Find(selector).Text
		return strings.Contains(got, substr)
	})
	return got
}

func TestRustToolchainSettingsDetectionAndLifecycle(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "Cargo.toml", "[package]\nname = \"demo\"\nversion = \"0.1.0\"\nedition = \"2021\"\n")
	writeSearchFixture(t, root, "rust-toolchain.toml", "[toolchain]\nchannel = \"1.85.0\"\n")

	sysroot := t.TempDir()
	stdlib := filepath.Join(sysroot, "lib", "rustlib", "src", "rust", "library")
	if err := os.MkdirAll(stdlib, 0o755); err != nil {
		t.Fatal(err)
	}
	binDir := t.TempDir()
	writeFakeToolScript(t, binDir, "rustc", `if [ "$1" = "--version" ]; then echo "rustc 1.85.0 (stub)"; elif [ "$1" = "--print" ] && [ "$2" = "sysroot" ]; then echo "`+sysroot+`"; fi`)
	writeFakeToolScript(t, binDir, "cargo", `echo "cargo 1.85.0 (stub)"`)

	app := startLocalProject(t, root)
	settings := openSettingsSearchResult(t, app, "rust-analyzer", "Rust")
	settings.WaitFor("id:languages.rust", uiWait)
	waitTextContains(t, settings, "id:settings.rust.hint", "1.85.0")

	// Reset discards uncommitted draft changes.
	settings.Type("id:settings.rust.toolchainLocation", binDir)
	settings.Press("id:settings.rust.checkOnSave")
	settings.WaitFor("id:settings.reset", uiWait)
	settings.Press("id:settings.reset")
	if got := settings.Find("id:settings.rust.toolchainLocation").Text; got != "" {
		t.Fatalf("Reset did not restore toolchainLocation, got %q", got)
	}
	if !settings.Find("id:settings.rust.checkOnSave").Props.Checked {
		t.Fatal("Reset did not restore checkOnSave")
	}

	// Cancel discards uncommitted edits.
	settings.Type("id:settings.rust.toolchainLocation", binDir)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "rust-analyzer", "Rust")
	settings.WaitFor("id:languages.rust", uiWait)
	if got := settings.Find("id:settings.rust.toolchainLocation").Text; got != "" {
		t.Fatalf("Cancel persisted toolchainLocation = %q", got)
	}

	// Apply, OK, and Reopen persist Toolchain, External Linters, and Rustfmt options.
	settings.Type("id:settings.rust.toolchainLocation", binDir)
	settings.Type("id:settings.rust.stdlib", stdlib)
	settings.Press("id:settings.rust.checkCommand")
	settings.Press(`role:option "clippy (cargo clippy)"`)
	settings.Press("id:settings.rust.checkOnSave")
	settings.Type("id:settings.rust.rustfmtArgs", "--edition 2024")
	settings.Press("id:settings.apply")
	if !settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Apply left Rust settings pending")
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "rust-analyzer", "Rust")
	settings.WaitFor("id:languages.rust", uiWait)
	if got := settings.Find("id:settings.rust.toolchainLocation").Text; got != binDir {
		t.Fatalf("reopened toolchainLocation = %q, want %q", got, binDir)
	}
	if got := settings.Find("id:settings.rust.stdlib").Text; got != stdlib {
		t.Fatalf("reopened stdlib = %q, want %q", got, stdlib)
	}
	if settings.Find("id:settings.rust.checkOnSave").Props.Checked {
		t.Fatal("reopened checkOnSave=false did not persist")
	}
	if got := settings.Find("id:settings.rust.rustfmtArgs").Text; got != "--edition 2024" {
		t.Fatalf("reopened rustfmtArgs = %q, want --edition 2024", got)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestRustToolchainSettingsUntrustedBlocksDetection(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "Cargo.toml", "[package]\nname = \"restricted\"\nversion = \"0.1.0\"\n")
	writeSearchFixture(t, root, "rust-toolchain.toml", "[toolchain]\nchannel = \"nightly\"\n")
	binDir := t.TempDir()
	marker := filepath.Join(t.TempDir(), "rustc-ran")
	writeFakeToolScript(t, binDir, "rustc", `touch "`+marker+`"; echo "rustc 1.85.0"`)

	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) { w = value; w.openProject(root) })
	app.WaitFor("id:project-trust.dialog", uiWait)
	app.Press("id:project-trust.preview")
	app.WaitFor("id:project-trust.banner", uiWait)

	settings := openSettingsSearchResult(t, app, "rust-analyzer", "Rust")
	settings.WaitFor("id:languages.rust", uiWait)
	// Reading rust-toolchain.toml is pure Go via os.Root, so hint works even in Restricted Mode.
	waitTextContains(t, settings, "id:settings.rust.hint", "nightly")
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("rustc stub was invoked while project was in Restricted Mode")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
