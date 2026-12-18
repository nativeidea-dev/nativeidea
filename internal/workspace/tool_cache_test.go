package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrepareToolCacheMovesOwnedCache(t *testing.T) {
	base := t.TempDir()
	old, next := filepath.Join(base, "old"), filepath.Join(base, "next")
	from, err := PrepareToolCache(old, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(from, "known"), []byte("cache fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "outside"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	destination, err := PrepareToolCache(next, old, true)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(destination, "known")); err != nil || string(data) != "cache fixture" {
		t.Fatalf("moved cache = %q, %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(old, "outside")); err != nil || string(data) != "keep" {
		t.Fatalf("file beside cache = %q, %v", data, err)
	}
	if _, err := PrepareToolCache("relative/path", "", false); err == nil {
		t.Fatal("relative cache location was accepted")
	}
}
