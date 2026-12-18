package workspace

import (
	"errors"
	"io/fs"
	"os"
	"runtime"

	"github.com/ebitengine/purego"
)

var fcopyfile func(src, dst int32, state uintptr, flags uint32) int32

func init() {
	purego.RegisterLibFunc(&fcopyfile, purego.RTLD_DEFAULT, "fcopyfile")
}

// Copy ACLs, stat metadata and extended attributes, including Finder tags,
// from the open source to the staged file. fcopyfile is part of libSystem.
func copyMetadata(src, dst *os.File, _ fs.FileInfo) error {
	const copyfileMetadata = 1 | 2 | 4 // COPYFILE_ACL | COPYFILE_STAT | COPYFILE_XATTR
	result := fcopyfile(int32(src.Fd()), int32(dst.Fd()), 0, copyfileMetadata)
	runtime.KeepAlive(src)
	runtime.KeepAlive(dst)
	if result != 0 {
		return errors.New("could not copy file metadata")
	}
	return nil
}
