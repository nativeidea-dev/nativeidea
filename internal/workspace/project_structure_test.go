package workspace

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestProjectStructureScanAndFolderMarking(t *testing.T) {
	root := t.TempDir()
	mustWrite := func(rel, content string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite("go.mod", "module example.com/app\n\ngo 1.24.2\n\nrequire (\n\tgithub.com/gin-gonic/gin v1.10.0\n\tgolang.org/x/sync v0.10.0 // indirect\n)\n")
	mustWrite("cmd/server/main.go", "package main\n")
	mustWrite("internal/core/core.go", "package core\n")
	mustWrite("tests/e2e_test.go", "package tests\n")
	mustWrite("resources/config.yaml", "a: 1\n")
	mustWrite("dist/bundle.js", "// out\n")
	mustWrite("web/package.json", `{"name":"web-ui","dependencies":{"react":"^19.0.0"},"devDependencies":{"vitest":"^3.0.0"}}`)

	snap := ScanProjectStructure(context.Background(), root, nil)
	if len(snap.Modules) < 2 {
		t.Fatalf("expected >= 2 modules (go + web), got %d: %+v", len(snap.Modules), snap.Modules)
	}
	if snap.DetectedLangVer != "Go 1.24.2" {
		t.Fatalf("DetectedLangVer = %q, want Go 1.24.2", snap.DetectedLangVer)
	}
	if len(snap.Libraries) < 4 {
		t.Fatalf("expected >= 4 resolved libraries, got %d: %+v", len(snap.Libraries), snap.Libraries)
	}
	if !slices.ContainsFunc(snap.DetectedFacets, func(f DetectedFacet) bool { return f.Kind == "Web" }) {
		t.Fatalf("expected Web facet detected, got %+v", snap.DetectedFacets)
	}

	// Default folder roles.
	cfg := ProjectStructureConfig{}
	if got := EffectiveFolderRole(cfg, snap.DetectedRoles, "cmd"); got != FolderRoleSource {
		t.Fatalf("cmd role = %q, want source", got)
	}
	if got := EffectiveFolderRole(cfg, snap.DetectedRoles, "tests"); got != FolderRoleTest {
		t.Fatalf("tests role = %q, want test", got)
	}
	if got := EffectiveFolderRole(cfg, snap.DetectedRoles, "dist"); got != FolderRoleExcluded {
		t.Fatalf("dist role = %q, want excluded", got)
	}

	// Mark a folder and unmark a detected folder.
	cfg = MarkProjectFolder(cfg, snap.DetectedRoles, "web", FolderRoleSource)
	if got := EffectiveFolderRole(cfg, snap.DetectedRoles, "web"); got != FolderRoleSource {
		t.Fatalf("web role after mark = %q, want source", got)
	}
	cfg = MarkProjectFolder(cfg, snap.DetectedRoles, "cmd", FolderRoleNone)
	if got := EffectiveFolderRole(cfg, snap.DetectedRoles, "cmd"); got != FolderRoleNone {
		t.Fatalf("cmd role after unmark = %q, want none", got)
	}

	// Restore detected defaults.
	cfg = RestoreDetectedProjectFolders(cfg)
	if got := EffectiveFolderRole(cfg, snap.DetectedRoles, "cmd"); got != FolderRoleSource {
		t.Fatalf("cmd role after restore = %q, want source", got)
	}
}

func TestValidateCustomSDK(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell script stub")
	}
	sdkDir := t.TempDir()
	binDir := filepath.Join(sdkDir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(sdkDir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	goStub := filepath.Join(binDir, "go")
	if err := os.WriteFile(goStub, []byte("#!/bin/sh\necho 'go version go1.25.1 darwin/arm64'\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	got, err := ValidateCustomSDK(context.Background(), "go", sdkDir)
	if err != nil {
		t.Fatalf("ValidateCustomSDK(go) failed: %v", err)
	}
	if got.Version != "1.25.1" {
		t.Fatalf("Version = %q, want 1.25.1", got.Version)
	}
	if len(got.Classpaths) == 0 {
		t.Fatalf("expected stdlib classpath detected under %s", sdkDir)
	}

	if _, err := ValidateCustomSDK(context.Background(), "go", t.TempDir()); err == nil {
		t.Fatal("expected error for empty directory")
	}
}
