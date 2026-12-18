package workspace

import (
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestSavePreservesMacAttribute(t *testing.T) {
	folder, doc := textFixture(t, "before")
	path := filepath.Join(folder.Path, doc.Path)
	const attribute = "local.nativeidea.test"
	if err := unix.Setxattr(path, attribute, []byte("tag"), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := doc.Save("after"); err != nil {
		t.Fatal(err)
	}
	var value [64]byte
	n, err := unix.Getxattr(path, attribute, value[:])
	if err != nil || string(value[:max(n, 0)]) != "tag" {
		t.Fatalf("saved attribute = %q, %v", value, err)
	}
}
