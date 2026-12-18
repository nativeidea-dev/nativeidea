package workspace

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestEditorDocumentKinds(t *testing.T) {
	root := t.TempDir()
	for path, content := range map[string][]byte{
		"text.md":         []byte("A UTF-8 document 😀\n"),
		"data.bin":        {0, 'x', 0xff},
		"ambiguous.bin":   {0, 'A', 'B', 0xff, 0x20},
		"short-pairs.bin": {0, 1, 2, 3},
		"logo.SVG":        []byte("<svg/>"),
		"late.bin":        append(bytes.Repeat([]byte{' '}, 9000), 0),
	} {
		if err := os.WriteFile(filepath.Join(root, path), content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path   string
		kind   FileKind
		binary bool
	}{
		{"text.md", TextFile, false}, {"data.bin", HexFile, true},
		{"ambiguous.bin", HexFile, true}, {"short-pairs.bin", HexFile, true},
		{"logo.SVG", ImageFile, false}, {"late.bin", HexFile, true},
	} {
		doc, err := folder.OpenEditorDocument(tc.path, false)
		if err != nil {
			t.Fatal(err)
		}
		if doc.Kind != tc.kind || doc.Binary != tc.binary || doc.ReadOnly != (tc.kind != TextFile) {
			t.Fatalf("%s: kind %d binary %v read-only %v", tc.path, doc.Kind, doc.Binary, doc.ReadOnly)
		}
		if tc.kind != TextFile {
			if doc.Text != "" {
				t.Fatalf("%s loaded binary contents as text", tc.path)
			}
			if _, err := doc.Save("replaced"); !errors.Is(err, ErrReadOnly) {
				t.Fatalf("save %s: %v", tc.path, err)
			}
		}
	}
	svg, err := folder.OpenEditorDocument("logo.SVG", true)
	if err != nil || svg.Kind != TextFile || svg.ReadOnly || svg.Text != "<svg/>" {
		t.Fatalf("SVG source: %v, %v", svg, err)
	}
	next, err := svg.Save("<svg width=\"20\"/>")
	if err != nil {
		t.Fatal(err)
	}
	current, err := next.ReadEditorCurrent()
	if err != nil || current.Kind != TextFile || !current.AsText {
		t.Fatalf("SVG source reload: %v, %v", current, err)
	}
	binary, err := folder.OpenEditorDocument("data.bin", false)
	if err != nil {
		t.Fatal(err)
	}
	data, err := binary.ReadRange(1, HexPageSize)
	if err != nil || !bytes.Equal(data, []byte{'x', 0xff}) {
		t.Fatalf("partial range: %v, %v", data, err)
	}
	if _, err := binary.ReadRange(0, HexPageSize+1); err == nil {
		t.Fatal("accepted an oversized range")
	}
	if err := os.WriteFile(filepath.Join(root, binary.Path), []byte("new data"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := binary.ReadRange(0, 3); !errors.Is(err, ErrChanged) {
		t.Fatalf("stale range: %v", err)
	}
	if err := os.Symlink("text.md", filepath.Join(root, "link.png")); err == nil {
		if _, err := folder.OpenEditorDocument("link.png", false); !errors.Is(err, ErrRegular) {
			t.Fatalf("viewer followed a symbolic-link entry: %v", err)
		}
	}
}

func TestLargeTextViewer(t *testing.T) {
	root := t.TempDir()
	file, err := os.Create(filepath.Join(root, "large.txt"))
	if err != nil {
		t.Fatal(err)
	}
	chunk := bytes.Repeat([]byte("abcdefg\n"), 8192)
	for written := 0; written <= LargeFileThreshold; written += len(chunk) {
		if _, err := file.Write(chunk); err != nil {
			file.Close()
			t.Fatal(err)
		}
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	hex, err := folder.OpenEditorDocument("large.txt", false)
	if err != nil || hex.Kind != HexFile || hex.Binary || hex.Text != "" || hex.Size() <= LargeFileThreshold {
		t.Fatalf("large text probe: %v, %v", hex, err)
	}
	text, err := folder.OpenEditorDocument("large.txt", true)
	if err != nil {
		t.Fatal(err)
	}
	if text.Kind != TextFile || !text.ReadOnly || int64(len(text.Text)) != hex.Size() {
		t.Fatal("Open as Text did not retain the complete read-only text")
	}
	if _, err := text.Save(""); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("large file save: %v", err)
	}
}
