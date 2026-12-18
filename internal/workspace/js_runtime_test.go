package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeFakeExecutable(t *testing.T, path, script string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll(%s): %v", path, err)
	}
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("WriteFile(%s): %v", path, err)
	}
}

func TestParseJSRuntimeVersion(t *testing.T) {
	cases := []struct {
		kind, out, want string
	}{
		{JSRuntimeNode, "v22.11.0\n", "22.11.0"},
		{JSRuntimeDeno, "deno 2.1.4 (stable, release, aarch64-apple-darwin)\nv8 13.0.245.12\n", "2.1.4"},
		{JSRuntimeBun, "1.1.38\n", "1.1.38"},
		{JSRuntimeNode, "v20.18.1-nightly.1\n", "20.18.1-nightly.1"},
		{JSRuntimeNode, "", ""},
	}
	for _, tc := range cases {
		if got := ParseJSRuntimeVersion(tc.kind, tc.out); got != tc.want {
			t.Errorf("ParseJSRuntimeVersion(%q, %q) = %q, want %q", tc.kind, tc.out, got, tc.want)
		}
	}
}

func TestDiscoverJSRuntimesFromManagersAndPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell stub scripts")
	}
	home := t.TempDir()
	pathDir := filepath.Join(home, "bin")

	writeFakeExecutable(t, filepath.Join(pathDir, "node"), "#!/bin/sh\necho v22.11.0\n")
	writeFakeExecutable(t, filepath.Join(home, ".nvm", "versions", "node", "v20.17.0", "bin", "node"), "#!/bin/sh\necho v20.17.0\n")
	writeFakeExecutable(t, filepath.Join(home, ".local", "share", "fnm", "node-versions", "v18.20.4", "installation", "bin", "node"), "#!/bin/sh\necho v18.20.4\n")
	writeFakeExecutable(t, filepath.Join(home, ".volta", "tools", "image", "node", "21.7.3", "bin", "node"), "#!/bin/sh\necho v21.7.3\n")
	writeFakeExecutable(t, filepath.Join(home, ".local", "share", "mise", "installs", "deno", "2.1.4", "bin", "deno"), "#!/bin/sh\necho 'deno 2.1.4 (stable)'\n")
	writeFakeExecutable(t, filepath.Join(home, ".asdf", "installs", "bun", "1.1.38", "bin", "bun"), "#!/bin/sh\necho 1.1.38\n")

	found := DiscoverJSRuntimes(context.Background(), JSDiscoveryOptions{
		HomeDir:      home,
		PATH:         pathDir,
		Env:          []string{"HOME=" + home, "PATH=" + pathDir},
		ProbeVersion: true,
	})
	if len(found) != 6 {
		t.Fatalf("DiscoverJSRuntimes found %d entries (%+v), want 6", len(found), found)
	}
	bySource := map[string]JSDetectedRuntime{}
	for _, rt := range found {
		bySource[rt.Source] = rt
	}
	if bySource["PATH"].Kind != JSRuntimeNode || bySource["PATH"].Version != "22.11.0" {
		t.Errorf("PATH node = %+v", bySource["PATH"])
	}
	if bySource["nvm"].Version != "20.17.0" {
		t.Errorf("nvm node = %+v", bySource["nvm"])
	}
	if bySource["fnm"].Version != "18.20.4" {
		t.Errorf("fnm node = %+v", bySource["fnm"])
	}
	if bySource["volta"].Version != "21.7.3" {
		t.Errorf("volta node = %+v", bySource["volta"])
	}
	if bySource["mise"].Kind != JSRuntimeDeno || bySource["mise"].Version != "2.1.4" {
		t.Errorf("mise deno = %+v", bySource["mise"])
	}
	if bySource["asdf"].Kind != JSRuntimeBun || bySource["asdf"].Version != "1.1.38" {
		t.Errorf("asdf bun = %+v", bySource["asdf"])
	}
}

func TestDetectJSPackageManagerPrecedence(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell stub scripts")
	}
	binDir := t.TempDir()
	for _, tool := range []string{"npm", "pnpm", "yarn", "bun"} {
		writeFakeExecutable(t, filepath.Join(binDir, tool), "#!/bin/sh\necho 1.0.0\n")
	}
	opts := JSDiscoveryOptions{PATH: binDir, Env: []string{"PATH=" + binDir}}

	// 1. package.json packageManager takes precedence over lockfiles.
	dir1 := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir1, "package.json"), []byte(`{"packageManager":"pnpm@9.12.0+sha512.abc"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir1, "yarn.lock"), []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	got := DetectJSPackageManager(dir1, DefaultJSRuntimeSettings(), opts)
	if got.Name != JSPackageManagerPNPM || got.Version != "9.12.0" || got.Source != "package.json" {
		t.Fatalf("package.json packageManager = %+v, want pnpm@9.12.0", got)
	}

	// 2. Lockfile auto-detection.
	for _, tc := range []struct {
		file, want string
	}{
		{"pnpm-lock.yaml", JSPackageManagerPNPM},
		{"yarn.lock", JSPackageManagerYarn},
		{"bun.lock", JSPackageManagerBun},
		{"bun.lockb", JSPackageManagerBun},
		{"package-lock.json", JSPackageManagerNPM},
	} {
		d := t.TempDir()
		if err := os.WriteFile(filepath.Join(d, tc.file), []byte("lock"), 0o644); err != nil {
			t.Fatal(err)
		}
		pm := DetectJSPackageManager(d, DefaultJSRuntimeSettings(), opts)
		if pm.Name != tc.want || pm.Source != tc.file {
			t.Errorf("lockfile %s -> %+v, want %s", tc.file, pm, tc.want)
		}
	}

	// 3. Explicit setting overrides lockfile.
	explicit := DetectJSPackageManager(dir1, JSRuntimeSettings{PackageManager: JSPackageManagerYarn}, opts)
	if explicit.Name != JSPackageManagerYarn || explicit.Source != "configured" {
		t.Fatalf("explicit package manager = %+v", explicit)
	}

	// 4. Custom executable path.
	custom := DetectJSPackageManager(dir1, JSRuntimeSettings{
		PackageManager:     JSPackageManagerCustom,
		PackageManagerPath: "tools/my-pm",
	}, opts)
	if custom.Name != JSPackageManagerCustom || !strings.HasSuffix(custom.Path, filepath.Join("tools", "my-pm")) {
		t.Fatalf("custom package manager = %+v", custom)
	}
}

func TestResolveJSRuntimeRequiresTrust(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell stub scripts")
	}
	dir := t.TempDir()
	nodePath := filepath.Join(dir, "fake-node")
	writeFakeExecutable(t, nodePath, "#!/bin/sh\necho v22.5.0\n")

	folder, err := OpenFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	folder.SetRestricted(true)
	if _, err := folder.ResolveJSRuntime(context.Background(), JSRuntimeSettings{RuntimePath: nodePath}, JSDiscoveryOptions{}); !errors.Is(err, ErrRestricted) {
		t.Fatalf("ResolveJSRuntime in restricted mode = %v, want ErrRestricted", err)
	}
	if _, err := folder.ProbeJSRuntime(context.Background(), nodePath); !errors.Is(err, ErrRestricted) {
		t.Fatalf("ProbeJSRuntime in restricted mode = %v, want ErrRestricted", err)
	}

	folder.SetRestricted(false)
	rt, err := folder.ResolveJSRuntime(context.Background(), JSRuntimeSettings{RuntimePath: nodePath}, JSDiscoveryOptions{})
	if err != nil {
		t.Fatalf("ResolveJSRuntime trusted: %v", err)
	}
	if rt.Kind != JSRuntimeNode || rt.Version != "22.5.0" {
		t.Fatalf("ResolveJSRuntime = %+v, want node 22.5.0", rt)
	}
}
