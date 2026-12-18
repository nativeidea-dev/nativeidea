package workspace

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func OpenScratches(dir string, create bool) (*Folder, error) {
	if !filepath.IsAbs(dir) {
		return nil, fs.ErrInvalid
	}
	if create {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, ErrRegular
	}
	return OpenFolder(dir)
}

func (f *Folder) CreateScratch(ctx context.Context, prefix, extension, text string) (string, error) {
	dir, err := f.List(".")
	if err != nil {
		return "", err
	}
	taken := make(map[string]bool)
	for _, entry := range dir.Entries {
		taken[strings.ToLower(entry.Name())] = true
	}
	for i := 0; ; i++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		name := prefix
		if i > 0 {
			name += "_" + strconv.Itoa(i)
		}
		if extension != "" {
			name += "." + extension
		}
		if taken[strings.ToLower(name)] {
			continue
		}
		path, err := f.CreateTextFile(".", name, text, 0600)
		if !errors.Is(err, fs.ErrExist) {
			return path, err
		}
	}
}
