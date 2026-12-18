//go:build !darwin

package workspace

import (
	"io/fs"
	"os"
)

func copyMetadata(_, dst *os.File, info fs.FileInfo) error {
	return dst.Chmod(info.Mode().Perm())
}
