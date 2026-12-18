package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestParseZigEnvFormats(t *testing.T) {
	t.Run("json", func(t *testing.T) {
		raw := `{
 "zig_exe": "/opt/zig/zig",
 "lib_dir": "/opt/zig/lib",
 "std_dir": "/opt/zig/lib/std",
 "global_cache_dir": "/tmp/zig-cache",
 "version": "0.13.0",
 "target": "aarch64-macos.15.0-none"
}`
		env, err := ParseZigEnv(raw)
		if err != nil {
			t.Fatalf("ParseZigEnv JSON failed: %v", err)
		}
		if env.LibDir != "/opt/zig/lib" || env.StdDir != "/opt/zig/lib/std" || env.Version != "0.13.0" {
			t.Fatalf("unexpected parsed JSON env: %+v", env)
		}
	})

	t.Run("zon", func(t *testing.T) {
		raw := `.{
 .zig_exe = "/opt/zig/zig",
 .lib_dir = "/opt/zig/lib",
 .std_dir = "/opt/zig/lib/std",
 .global_cache_dir = "/tmp/zig-cache",
 .version = "0.14.0",
 .target = "aarch64-macos-none",
}`
		env, err := ParseZigEnv(raw)
		if err != nil {
			t.Fatalf("ParseZigEnv ZON failed: %v", err)
		}
		if env.LibDir != "/opt/zig/lib" || env.StdDir != "/opt/zig/lib/std" || env.Version != "0.14.0" {
			t.Fatalf("unexpected parsed ZON env: %+v", env)
		}
	})
}

func TestDetectZigToolchainRequiresTrust(t *testing.T) {
	root := t.TempDir()
	binDir := t.TempDir()
	marker := filepath.Join(t.TempDir(), "invoked")
	zigPath := writeFakeToolchainExecutable(t, binDir, "zig", `touch "`+marker+`"; echo "0.14.0"`)
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	folder.SetRestricted(true)
	_, err = folder.DetectZigToolchain(context.Background(), ZigSettings{ExecutablePath: zigPath})
	if !errors.Is(err, ErrRestricted) {
		t.Fatalf("expected ErrRestricted, got %v", err)
	}
	if _, statErr := os.Stat(marker); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("external zig stub was executed while project was restricted")
	}
}

func TestDetectZigToolchainAndZLS(t *testing.T) {
	root := t.TempDir()
	binDir := t.TempDir()
	libDir := filepath.Join(t.TempDir(), "lib")
	stdDir := filepath.Join(libDir, "std")
	if err := os.MkdirAll(stdDir, 0o755); err != nil {
		t.Fatal(err)
	}
	zigPath := writeFakeToolchainExecutable(t, binDir, "zig", `if [ "$1" = "version" ]; then echo "0.14.0"; elif [ "$1" = "env" ]; then printf '.{\n .zig_exe = "%s",\n .lib_dir = "%s",\n .std_dir = "%s",\n .version = "0.14.0",\n}\n' "`+filepath.Join(binDir, "zig")+`" "`+libDir+`" "`+stdDir+`"; fi`)
	zlsPath := writeFakeToolchainExecutable(t, binDir, "zls", `echo "0.14.0"`)

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	settings := DefaultZigSettings()
	settings.ExecutablePath = zigPath
	info, err := folder.DetectZigToolchain(context.Background(), settings)
	if err != nil {
		t.Fatalf("DetectZigToolchain failed: %v", err)
	}
	if info.ZigPath != zigPath || info.ZigVersion != "0.14.0" {
		t.Fatalf("unexpected zig info: %+v", info)
	}
	if info.Env.LibDir != libDir || info.Env.StdDir != stdDir || info.StdlibPath != stdDir {
		t.Fatalf("unexpected env/stdlib: %+v", info)
	}
	if info.ZLSPath != zlsPath || info.ZLSVersion != "0.14.0" {
		t.Fatalf("unexpected zls info: %+v", info)
	}

	// Custom invalid stdlib path fails validation.
	badStdlib := settings
	badStdlib.ZLS.ZigLibPath = filepath.Join(root, "missing-std")
	if _, err := folder.DetectZigToolchain(context.Background(), badStdlib); err == nil {
		t.Fatal("expected validation error for missing zig stdlib override")
	}

	// Custom invalid zls path fails validation.
	badZLS := settings
	badZLS.ZLS.ExecutablePath = filepath.Join(root, "missing-zls")
	if _, err := folder.DetectZigToolchain(context.Background(), badZLS); err == nil {
		t.Fatal("expected validation error for missing zls executable")
	}
}
