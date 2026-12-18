package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestTypeScriptDiscoveryHintsProbeAndTrust(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake POSIX shell script")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "tsconfig.json"), []byte(`{"compilerOptions":{"strict":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"devDependencies":{"typescript":"^5.6.3"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	tsPkg := filepath.Join(root, "node_modules", "typescript")
	if err := os.MkdirAll(filepath.Join(tsPkg, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tsPkg, "package.json"), []byte(`{"name":"typescript","version":"5.6.3"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tsPkg, "lib", "tsserver.js"), []byte("// stub"), 0o600); err != nil {
		t.Fatal(err)
	}

	sentinel := filepath.Join(t.TempDir(), "ts_ran")
	localLS := filepath.Join(root, "node_modules", ".bin", "typescript-language-server")
	writeFakeExecutable(t, localLS, "#!/bin/sh\necho ran > "+sentinel+"\necho '4.3.3'\n")
	localTSC := filepath.Join(root, "node_modules", ".bin", "tsc")
	writeFakeExecutable(t, localTSC, "#!/bin/sh\necho 'Version 5.6.3'\n")

	globalBin := t.TempDir()
	writeFakeExecutable(t, filepath.Join(globalBin, "tsc"), "#!/bin/sh\necho 'Version 5.5.4'\n")
	t.Setenv("PATH", globalBin)

	candidates := DiscoverTypeScriptInstallations(root, "", "")
	hasPkg, hasLocalLS, hasGlobalTSC := false, false, false
	for _, c := range candidates {
		if c.Kind == "package" && c.Source == "project" {
			hasPkg = true
		}
		if c.Kind == "language-server" && c.Source == "project" {
			hasLocalLS = true
		}
		if c.Kind == "tsc" && c.Source == "global" {
			hasGlobalTSC = true
		}
	}
	if !hasPkg || !hasLocalLS || !hasGlobalTSC {
		t.Fatalf("DiscoverTypeScriptInstallations incomplete: %+v", candidates)
	}

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}

	// Restricted Mode
	folder.SetRestricted(true)
	hints := folder.ReadTypeScriptProjectHints()
	if !hints.HasTSConfig || !slices.Contains(hints.TSConfigPaths, "tsconfig.json") || hints.PackageJSONVersion != "^5.6.3" {
		t.Fatalf("ReadTypeScriptProjectHints() = %+v", hints)
	}
	if _, err := folder.ProbeTypeScriptService(context.Background(), DefaultTypeScriptSettings()); !errors.Is(err, ErrRestricted) {
		t.Fatalf("ProbeTypeScriptService in Restricted Mode = %v, want ErrRestricted", err)
	}
	if _, err := os.Stat(sentinel); err == nil {
		t.Fatal("TypeScript server ran while project was in Restricted Mode")
	}

	// Trusted Mode
	folder.SetRestricted(false)
	info, err := folder.ProbeTypeScriptService(context.Background(), DefaultTypeScriptSettings())
	if err != nil {
		t.Fatalf("ProbeTypeScriptService failed: %v", err)
	}
	if info.PackagePath != tsPkg || info.ServerPath != localLS || info.ServerKind != "language-server" || info.Version != "4.3.3" {
		t.Fatalf("unexpected TypeScriptServerInfo: %+v", info)
	}
}
