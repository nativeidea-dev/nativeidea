package workspace

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDocumentReadEditorCurrentIfChanged(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(path, []byte("hello world\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Backdate mtime past diskStatRacyWindow so the stat-only fast path activates.
	oldTime := time.Now().Add(-10 * time.Second)
	if err := os.Chtimes(path, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	folder, err := OpenFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := folder.OpenEditorDocument("sample.txt", false)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Unchanged file outside racy window returns the baseline pointer without re-reading.
	next, changed, err := doc.ReadEditorCurrentIfChanged()
	if err != nil {
		t.Fatalf("ReadEditorCurrentIfChanged unchanged err = %v", err)
	}
	if changed {
		t.Fatalf("expected changed=false for unchanged file outside racy window")
	}
	if next != doc {
		t.Fatalf("expected stat-only fast path to reuse baseline *Document pointer")
	}

	// 2. External content change is detected and returns updated text.
	if err := os.WriteFile(path, []byte("updated outside\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	next, changed, err = doc.ReadEditorCurrentIfChanged()
	if err != nil {
		t.Fatalf("ReadEditorCurrentIfChanged modified err = %v", err)
	}
	if !changed || next == nil || next.Text != "updated outside\n" {
		t.Fatalf("expected changed=true with updated text, got changed=%v next=%v", changed, next)
	}

	// 3. Inside the racy-clean window (freshly written file overwritten with same length and same mtime),
	// ReadEditorCurrentIfChanged still reads and detects the edit.
	freshPath := filepath.Join(dir, "racy.txt")
	if err := os.WriteFile(freshPath, []byte("aaaa"), 0o600); err != nil {
		t.Fatal(err)
	}
	racyDoc, err := folder.OpenEditorDocument("racy.txt", false)
	if err != nil {
		t.Fatal(err)
	}
	racyMtime := racyDoc.info.ModTime()
	if err := os.WriteFile(freshPath, []byte("bbbb"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(freshPath, racyMtime, racyMtime); err != nil {
		t.Fatal(err)
	}
	nextRacy, changed, err := racyDoc.ReadEditorCurrentIfChanged()
	if err != nil {
		t.Fatalf("ReadEditorCurrentIfChanged racy err = %v", err)
	}
	if !changed || nextRacy == nil || nextRacy.Text != "bbbb" {
		t.Fatalf("expected racy-window edit to be detected, got changed=%v text=%q", changed, nextRacy.Text)
	}

	// 4. Deleted file reports changed=true and fs.ErrNotExist.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	_, changed, err = next.ReadEditorCurrentIfChanged()
	if !changed || !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected changed=true and fs.ErrNotExist after delete, got changed=%v err=%v", changed, err)
	}
}
