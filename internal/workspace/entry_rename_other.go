//go:build !darwin && !linux

package workspace

import "os"

func renameEntry(root *os.Root, parent, from, to string) error {
	return renameEntryInRoot(root, parent, from, to)
}
