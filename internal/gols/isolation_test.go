package gols

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestFindExecutableIgnoresThirdPartyIDEDirectories(t *testing.T) {
	baseRoot := t.TempDir()
	binName := "gopls"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}

	siblingDir := filepath.Join(baseRoot, "Library", "Application Support", "com.example.siblingide", "tools", "gopls")
	if err := os.MkdirAll(siblingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(siblingDir, binName), []byte("#!/bin/sh\necho sibling\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", t.TempDir())
	t.Setenv("GOBIN", siblingDir)
	t.Setenv("PATH", siblingDir)

	if got, err := findExecutable(); err == nil || got != "" {
		t.Fatalf("findExecutable leaked sibling IDE gopls: (%q, %v)", got, err)
	}

	legitDir := filepath.Join(baseRoot, "usr-local-bin")
	legitBin := filepath.Join(legitDir, binName)
	if err := os.MkdirAll(legitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legitBin, []byte("#!/bin/sh\necho legit\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", siblingDir+string(os.PathListSeparator)+legitDir)

	got, err := findExecutable()
	if err != nil || got != legitBin {
		t.Fatalf("findExecutable = (%q, %v), want %q", got, err, legitBin)
	}
}
