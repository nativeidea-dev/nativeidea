package dartls

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFindExecutableIgnoresThirdPartyIDEDirectories(t *testing.T) {
	baseRoot := t.TempDir()
	siblingDartDir := filepath.Join(baseRoot, "Library", "Application Support", "com.example.siblingide", "tools", "dart", "bin")
	siblingDart := filepath.Join(siblingDartDir, dartExecutableName())
	if err := os.MkdirAll(siblingDartDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(siblingDart, []byte("#!/bin/sh\necho sibling\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("DART_SDK", filepath.Dir(siblingDartDir))
	t.Setenv("FLUTTER_ROOT", "")
	t.Setenv("PATH", siblingDartDir)

	if got, err := findExecutable(); err == nil || got != "" {
		t.Fatalf("findExecutable leaked sibling IDE dart binary: (%q, %v)", got, err)
	}

	// Legitimate PATH dart after sibling IDE dir must be discovered cleanly.
	legitDir := filepath.Join(baseRoot, "sdk", "bin")
	legitDart := filepath.Join(legitDir, dartExecutableName())
	if err := os.MkdirAll(legitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legitDart, []byte("#!/bin/sh\necho legit\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", siblingDartDir+string(os.PathListSeparator)+legitDir)

	got, err := findExecutable()
	if err != nil || got != legitDart {
		t.Fatalf("findExecutable = (%q, %v), want %q", got, err, legitDart)
	}
}
