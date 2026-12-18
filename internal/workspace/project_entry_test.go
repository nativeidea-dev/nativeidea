package workspace

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestCreatePathFileBytes(t *testing.T) {
	root := t.TempDir()
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	path, err := folder.CreatePathFileBytes("src/internal/generated.go", []byte("package generated\n"), 0644)
	if err != nil {
		t.Fatal(err)
	}
	if path != "src/internal/generated.go" {
		t.Fatalf("created path = %q", path)
	}
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path)))
	if err != nil || string(data) != "package generated\n" {
		t.Fatalf("created file = %q, %v", data, err)
	}
	if _, err := folder.CreatePathFileBytes("src/internal/generated.go", nil, 0644); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("creating the existing file returned %v, want fs.ErrExist", err)
	}
	for _, name := range []string{"../outside.go", ".git/config", "src/../outside.go", "src/.git/config"} {
		if _, err := folder.CreatePathFileBytes(name, nil, 0644); !errors.Is(err, fs.ErrInvalid) {
			t.Errorf("CreatePathFileBytes(%q) returned %v, want fs.ErrInvalid", name, err)
		}
	}
}
