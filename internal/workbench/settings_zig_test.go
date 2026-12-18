package workbench

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestZigToolchainSettingsDetectionAndLifecycle(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "build.zig", "const std = @import(\"std\");\npub fn build(b: *std.Build) void { _ = b; }\n")

	libDir := filepath.Join(t.TempDir(), "lib")
	stdDir := filepath.Join(libDir, "std")
	if err := os.MkdirAll(stdDir, 0o755); err != nil {
		t.Fatal(err)
	}
	binDir := t.TempDir()
	zigPath := writeFakeToolScript(t, binDir, "zig", `if [ "$1" = "version" ]; then echo "0.14.0"; elif [ "$1" = "env" ]; then printf '{"zig_exe":"%s","lib_dir":"%s","std_dir":"%s","version":"0.14.0"}\n' "`+filepath.Join(binDir, "zig")+`" "`+libDir+`" "`+stdDir+`"; fi`)
	zlsPath := writeFakeToolScript(t, binDir, "zls", `echo "0.14.0"`)

	app := startLocalProject(t, root)
	settings := openSettingsSearchResult(t, app, "zls", "Zig")
	settings.WaitFor("id:languages.zig", uiWait)

	// Detect valid stubbed zig & zls.
	settings.Type("id:settings.zig.executable", zigPath)
	settings.Press("id:settings.zig.detect")
	gotStatus := waitTextContains(t, settings, "id:settings.zig.status", "zig 0.14.0")
	if !strings.Contains(gotStatus, stdDir) || !strings.Contains(gotStatus, "zls 0.14.0") {
		t.Fatalf("unexpected Zig detection summary: %q", gotStatus)
	}

	// Reset discards uncommitted draft edits.
	settings.Press("id:settings.zig.buildOnSave")
	settings.WaitFor("id:settings.reset", uiWait)
	settings.Press("id:settings.reset")
	if got := settings.Find("id:settings.zig.executable").Text; got != "" {
		t.Fatalf("Reset did not restore zig executable, got %q", got)
	}
	if !settings.Find("id:settings.zig.buildOnSave").Props.Checked {
		t.Fatal("Reset did not restore buildOnSave")
	}

	// Cancel discards changes.
	settings.Type("id:settings.zig.executable", zigPath)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "zls", "Zig")
	settings.WaitFor("id:languages.zig", uiWait)
	if got := settings.Find("id:settings.zig.executable").Text; got != "" {
		t.Fatalf("Cancel persisted zig executable = %q", got)
	}

	// Apply, OK, Reopen persist Zig + ZLS preferences.
	settings.Type("id:settings.zig.executable", zigPath)
	settings.Type("id:settings.zig.zlsPath", zlsPath)
	settings.Type("id:settings.zig.stdlibPath", stdDir)
	settings.Press("id:settings.zig.buildOnSave")
	settings.Press("id:settings.zig.semanticTokens")
	settings.Press(`role:option "Partial"`)
	settings.Press("id:settings.zig.inlayHints")
	settings.Press("id:settings.apply")
	if !settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Apply left Zig settings pending")
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "zls", "Zig")
	settings.WaitFor("id:languages.zig", uiWait)
	if got := settings.Find("id:settings.zig.executable").Text; got != zigPath {
		t.Fatalf("reopened zig executable = %q, want %q", got, zigPath)
	}
	if got := settings.Find("id:settings.zig.zlsPath").Text; got != zlsPath {
		t.Fatalf("reopened zlsPath = %q, want %q", got, zlsPath)
	}
	if got := settings.Find("id:settings.zig.stdlibPath").Text; got != stdDir {
		t.Fatalf("reopened stdlibPath = %q, want %q", got, stdDir)
	}
	if settings.Find("id:settings.zig.buildOnSave").Props.Checked || settings.Find("id:settings.zig.inlayHints").Props.Checked {
		t.Fatal("reopened ZLS flags did not persist")
	}

	// Validation feedback for missing zls executable.
	settings.Clear("id:settings.zig.zlsPath")
	settings.Type("id:settings.zig.zlsPath", filepath.Join(root, "missing-zls"))
	settings.Press("id:settings.zig.detect")
	waitTextContains(t, settings, "id:settings.zig.status", "not found")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestZigToolchainSettingsUntrustedBlocksDetection(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "build.zig", "pub fn build() void {}\n")
	binDir := t.TempDir()
	marker := filepath.Join(t.TempDir(), "zig-ran")
	zigPath := writeFakeToolScript(t, binDir, "zig", `touch "`+marker+`"; echo "0.14.0"`)

	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) { w = value; w.openProject(root) })
	app.WaitFor("id:project-trust.dialog", uiWait)
	app.Press("id:project-trust.preview")
	app.WaitFor("id:project-trust.banner", uiWait)

	settings := openSettingsSearchResult(t, app, "zls", "Zig")
	settings.WaitFor("id:languages.zig", uiWait)
	settings.Type("id:settings.zig.executable", zigPath)
	settings.Press("id:settings.zig.detect")
	waitTextContains(t, settings, "id:settings.zig.status", "Restricted Mode")
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("zig stub was invoked while project was in Restricted Mode")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
