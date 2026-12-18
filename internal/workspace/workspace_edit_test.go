package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

func TestChangeDocumentsRollsBackEarlierWrite(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("old\r\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(dir, "b.txt"), 0400); err != nil {
		t.Fatal(err)
	}
	root, err := OpenFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	a, err := root.OpenDocument("a.txt")
	if err != nil {
		t.Fatal(err)
	}
	b, err := root.OpenDocument("b.txt")
	if err != nil {
		t.Fatal(err)
	}
	changed := "new\n"
	if _, err = root.ChangeDocuments(t.Context(), []DocumentChange{{Before: a, Text: &changed}, {Before: b, Text: &changed}}); err == nil {
		t.Fatal("the read-only second file should reject the write")
	}
	for _, name := range []string{"a.txt", "b.txt"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(data) != "old\r\n" {
			t.Fatalf("%s = %q, %v", name, data, err)
		}
	}
}
