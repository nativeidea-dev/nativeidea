package workspace

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const toolCacheFolder = "nativeidea-go-cache"

func ToolCachePath(root string) string {
	if strings.TrimSpace(root) == "" {
		return ""
	}
	return filepath.Join(root, toolCacheFolder)
}

// PrepareToolCache creates the app's cache directory, optionally moving a
// previous custom cache. The destination may already contain its own cache.
// In that case it stays intact and the old cache stays available at its path.
func PrepareToolCache(root, previous string, move bool) (string, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return "", nil
	}
	if !filepath.IsAbs(root) || strings.ContainsRune(root, 0) {
		return "", fs.ErrInvalid
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	current := ToolCachePath(canonical)
	if info, err := os.Lstat(current); err == nil {
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return "", fs.ErrInvalid
		}
		return current, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if move && filepath.IsAbs(previous) {
		source := ToolCachePath(previous)
		if info, err := os.Lstat(source); err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
			if relative, err := filepath.Rel(source, current); err != nil || filepath.IsLocal(relative) {
				return "", fs.ErrInvalid
			}
			if err := os.Rename(source, current); err == nil {
				return current, nil
			}
			temporary, err := os.MkdirTemp(filepath.Dir(current), ".nativeidea-cache-")
			if err != nil {
				return "", err
			}
			defer os.RemoveAll(temporary)
			// CopyFS declines links and other special files. Publishing the
			// directory after copying keeps a failed transfer retryable.
			if err := os.CopyFS(temporary, os.DirFS(source)); err != nil {
				return "", err
			}
			if err := os.Rename(temporary, current); err != nil {
				return "", err
			}
			return current, nil
		}
	}
	return current, os.Mkdir(current, 0700)
}
