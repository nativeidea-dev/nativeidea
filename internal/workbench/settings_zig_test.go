package workbench

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestZigToolchainSettingsDetectionAndLifecycle(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "build.zig", "const std = @import(\"std\");\npub fn build(b: *std.Build) void { _ = b; }\n")

	binDir := t.TempDir()
	zigPath := writeFakeToolScript(t, binDir, "zig", `if [ "$1" = "version" ]; then echo "0.14.0"; fi`)

	app := startLocalProject(t, root)
	settings := openSettingsSearchResult(t, app, "Zig", "Zig")
	settings.WaitFor("id:languages.zig", uiWait)
	settings.WaitFor("id:settings.zig.executable", uiWait)
	settings.WaitFor("id:settings.zig.executable.browse", uiWait)

	// Reset discards uncommitted draft edits.
	settings.Type("id:settings.zig.executable", zigPath)
	settings.WaitFor("id:settings.reset", uiWait)
	settings.Press("id:settings.reset")
	if got := settings.Find("id:settings.zig.executable").Text; got != "" {
		t.Fatalf("Reset did not restore zig executable, got %q", got)
	}

	// Cancel discards changes.
	settings.Type("id:settings.zig.executable", zigPath)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "Zig", "Zig")
	settings.WaitFor("id:languages.zig", uiWait)
	if got := settings.Find("id:settings.zig.executable").Text; got != "" {
		t.Fatalf("Cancel persisted zig executable = %q", got)
	}

	// Apply, OK, Reopen persist Zig toolchain path.
	settings.Type("id:settings.zig.executable", zigPath)
	settings.Press("id:settings.apply")
	if !settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Apply left Zig settings pending")
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "Zig", "Zig")
	settings.WaitFor("id:languages.zig", uiWait)
	if got := settings.Find("id:settings.zig.executable").Text; got != zigPath {
		t.Fatalf("reopened zig executable = %q, want %q", got, zigPath)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestZigToolchainSettingsUntrustedBlocksDetection(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "build.zig", "pub fn build() void {}\n")
	binDir := t.TempDir()
	marker := filepath.Join(t.TempDir(), "zig-ran")
	writeFakeToolScript(t, binDir, "zig", `touch "`+marker+`"; echo "0.14.0"`)

	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) { w = value; w.openProject(root) })
	app.WaitFor("id:project-trust.dialog", uiWait)
	app.Press("id:project-trust.preview")
	app.WaitFor("id:project-trust.banner", uiWait)

	settings := openSettingsSearchResult(t, app, "Zig", "Zig")
	settings.WaitFor("id:languages.zig", uiWait)
	settings.WaitFor("id:settings.zig.executable", uiWait)
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("zig stub was invoked while project was in Restricted Mode")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
