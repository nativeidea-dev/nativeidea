package workspace

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func textFixture(t *testing.T, raw string) (*Folder, *Document) {
	t.Helper()
	path := t.TempDir()
	if err := os.Mkdir(filepath.Join(path, "pkg"), 0700); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join("pkg", "main.go")
	if err := os.WriteFile(filepath.Join(path, name), []byte(raw), 0750); err != nil {
		t.Fatal(err)
	}
	f, err := OpenFolder(path)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := f.OpenDocument(name)
	if err != nil {
		t.Fatal(err)
	}
	return f, doc
}

func TestDocumentRoundTrip(t *testing.T) {
	for _, tc := range []struct{ name, raw, edit, want string }{
		{"empty", "", "一😀", "一😀"},
		{"LF", "a\n", "A", "A"},
		{"BOM CRLF", bom + "a\r\nb", "a\n新😀\nb\n", bom + "a\r\n新😀\r\nb\r\n"},
		{"CR", "one\rtwo\r", "ONE\ntwo\n", "ONE\rtwo\r"},
		{"mixed", "one\r\ntwo\nthree\rfour\r\n", "ONE\ntwo\n三\nfour\nfive\n", "ONE\r\ntwo\n三\rfour\r\nfive\r\n"},
		{"adjacent mixed endings", "a\rb\nc\n", "a\n\nc\n", "a\r\r\nc\n"},
		{"leading U+FEFF in text", "abc", bom + "abc", bom + bom + "abc"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, doc := textFixture(t, tc.raw)
			next, err := doc.Save(tc.edit)
			if err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(f.Path, doc.Path))
			if err != nil || string(data) != tc.want {
				t.Fatalf("disk bytes = %q, %v; want %q", data, err, tc.want)
			}
			reopened, err := f.OpenDocument(doc.Path)
			if err != nil || reopened.Text != tc.edit || next.Text != tc.edit {
				t.Fatalf("reopen = %+v, %v", reopened, err)
			}
			if reopened.info.Mode().Perm() != 0750 {
				t.Fatalf("mode = %o", reopened.info.Mode().Perm())
			}
			if _, err := next.Save("again"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestConflictingSaves(t *testing.T) {
	f, doc := textFixture(t, "first")
	path := filepath.Join(f.Path, doc.Path)
	// A same-size change with the original timestamp must still be detected.
	if err := os.WriteFile(path, []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, doc.info.ModTime(), doc.info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if _, err := doc.Save("mine"); !errors.Is(err, ErrChanged) {
		t.Fatalf("save after external edit = %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "other" {
		t.Fatalf("external contents = %q, %v", data, err)
	}
	doc, err = f.OpenDocument(doc.Path)
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for _, text := range []string{"first save", "second save"} {
		go func() { _, err := doc.Save(text); results <- err }()
	}
	first, second := <-results, <-results
	if !((first == nil && errors.Is(second, ErrChanged)) || (second == nil && errors.Is(first, ErrChanged))) {
		t.Fatalf("two saves from one baseline = %v, %v", first, second)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := doc.Save("draft"); !errors.Is(err, ErrChanged) {
		t.Fatalf("saving deleted file = %v", err)
	}
	for _, want := range []string{"main.go.copy", "main.go.copy-2"} {
		copyDoc, err := doc.SaveCopy("draft")
		if err != nil || filepath.Base(copyDoc.Path) != want {
			t.Fatalf("recovery copy = %+v, %v", copyDoc, err)
		}
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("deleted file was recreated: %v", err)
	}
}

func TestUnsupportedDocuments(t *testing.T) {
	f, doc := textFixture(t, "safe")
	path := filepath.Join(f.Path, doc.Path)
	if err := os.Chmod(path, 0444); err != nil {
		t.Fatal(err)
	}
	if _, err := doc.Save("new"); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("save read-only file = %v", err)
	}
	for name, data := range map[string]string{"binary": "\x00ok", "invalid": "\xff"} {
		if err := os.WriteFile(filepath.Join(f.Path, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := f.OpenDocument(name)
		if !errors.Is(err, ErrText) {
			t.Errorf("open %s = %v", name, err)
		}
	}
	outside := filepath.Join(t.TempDir(), "external")
	if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, path); err != nil {
		t.Fatal(err)
	}
	if _, err := doc.Save("unsafe"); !errors.Is(err, ErrChanged) {
		t.Fatalf("save through substituted symlink = %v", err)
	}
	for _, name := range []string{doc.Path, outside, "../external", "pkg"} {
		if _, err := f.OpenDocument(name); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	data, err := os.ReadFile(outside)
	if err != nil || string(data) != "outside" {
		t.Fatalf("external target = %q, %v", data, err)
	}
}
