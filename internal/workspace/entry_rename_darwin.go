package workspace

import (
	"os"

	"golang.org/x/sys/unix"
)

func renameEntry(root *os.Root, parent, from, to string) error {
	dir, err := root.Open(parent)
	if err != nil {
		return err
	}
	defer dir.Close()
	return unix.RenameatxNp(int(dir.Fd()), from, int(dir.Fd()), to, unix.RENAME_EXCL)
}
