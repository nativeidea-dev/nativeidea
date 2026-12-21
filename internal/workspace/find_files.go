package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/bmatcuk/doublestar/v4"
)

const (
	// DefaultWorkspaceReadMaxBytes is the default 4 MiB read cap for plugin workspace.readFile.
	DefaultWorkspaceReadMaxBytes = 4 << 20
	// MaxWorkspaceReadMaxBytes is the hard upper bound (16 MiB) for plugin workspace.readFile.
	MaxWorkspaceReadMaxBytes = 16 << 20
	// DefaultWorkspaceFindFilesMaxResults is the default result cap for plugin workspace.findFiles.
	DefaultWorkspaceFindFilesMaxResults = 5000
	// MaxWorkspaceFindFilesResults is the hard upper bound for plugin workspace.findFiles.
	MaxWorkspaceFindFilesResults = 50000
)

// ErrFileTooLarge is returned when a workspace file exceeds the configured byte limit.
var ErrFileTooLarge = errors.New("file exceeds max_bytes limit")

var errFindFilesLimit = errors.New("find files limit reached")

// FindFiles discovers project-relative regular files matching optional include
// and exclude globs while respecting project ignore rules (.git, .gitignore,
// .ignore, and configured ignored/excluded file patterns). Paths are returned
// slash-normalized and sorted.
func (f *Folder) FindFiles(ctx context.Context, includeGlobs, excludeGlobs []string, maxResults int) ([]string, bool, error) {
	if f == nil || f.project == nil {
		return nil, false, fs.ErrInvalid
	}
	includes, err := normalizeGlobs(includeGlobs)
	if err != nil {
		return nil, false, fmt.Errorf("invalid include glob: %w", err)
	}
	excludes, err := normalizeGlobs(excludeGlobs)
	if err != nil {
		return nil, false, fmt.Errorf("invalid exclude glob: %w", err)
	}
	if maxResults <= 0 {
		maxResults = DefaultWorkspaceFindFilesMaxResults
	}
	if maxResults > MaxWorkspaceFindFilesResults {
		maxResults = MaxWorkspaceFindFilesResults
	}

	root, err := f.project.open()
	if err != nil {
		return nil, false, err
	}
	defer root.Close()

	files := f.project.fileRules()
	var results []string
	truncated := false
	err = walkSearchFiles(ctx, root, ".", files, true, func(name string) error {
		rel := filepath.ToSlash(filepath.Clean(name))
		if rel == "." || rel == "" {
			return nil
		}
		if len(includes) > 0 && !matchesAnyGlob(includes, rel) {
			return nil
		}
		if len(excludes) > 0 && matchesAnyGlob(excludes, rel) {
			return nil
		}
		if len(results) >= maxResults {
			truncated = true
			return errFindFilesLimit
		}
		results = append(results, rel)
		return nil
	})
	if errors.Is(err, errFindFilesLimit) {
		err = nil
	}
	if err != nil {
		return nil, false, err
	}
	slices.Sort(results)
	return results, truncated, nil
}

// ReadProjectFile reads a regular UTF-8 text file inside the project root via
// os.OpenRoot and openRegular (blocking path traversal, symlink escape, and
// FIFOs). If maxBytes is negative or exceeds MaxWorkspaceReadMaxBytes (16 MiB),
// it returns fs.ErrInvalid. If the file exceeds maxBytes (defaulting to 4 MiB
// when == 0), it returns ErrFileTooLarge instead of silently truncating.
func (f *Folder) ReadProjectFile(relPath string, maxBytes int) (text string, readOnly bool, err error) {
	if f == nil || f.project == nil {
		return "", false, fs.ErrInvalid
	}
	if maxBytes < 0 || maxBytes > MaxWorkspaceReadMaxBytes {
		return "", false, fmt.Errorf("max_bytes %d exceeds allowed limit %d: %w", maxBytes, MaxWorkspaceReadMaxBytes, fs.ErrInvalid)
	}
	if maxBytes == 0 {
		maxBytes = DefaultWorkspaceReadMaxBytes
	}
	normalized := strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/")
	cleanSlash := filepath.ToSlash(filepath.Clean(filepath.FromSlash(normalized)))
	cleanLocal := filepath.FromSlash(cleanSlash)
	if cleanSlash == "" || cleanSlash == "." || !filepath.IsLocal(cleanLocal) || !fs.ValidPath(cleanSlash) {
		return "", false, &fs.PathError{Op: "read", Path: relPath, Err: fs.ErrInvalid}
	}

	root, err := f.project.open()
	if err != nil {
		return "", false, err
	}
	defer root.Close()

	file, info, err := openRegular(root, cleanLocal, os.O_RDONLY)
	if err != nil {
		return "", false, err
	}
	defer file.Close()

	if info.Size() > int64(maxBytes) {
		return "", false, fmt.Errorf("%w: %s (%d > %d)", ErrFileTooLarge, cleanSlash, info.Size(), maxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(maxBytes)+1))
	if err != nil {
		return "", false, err
	}
	if len(data) > maxBytes {
		return "", false, fmt.Errorf("%w: %s (> %d)", ErrFileTooLarge, cleanSlash, maxBytes)
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return "", false, ErrText
	}
	return editorText(string(data)), info.Size() > LargeFileThreshold, nil
}

// CreateWorkspaceFile creates a new UTF-8 text file under the project root
// using os.OpenRoot (blocking path traversal, .git writes, symlinked parent
// directories, and non-regular targets). When overwriteIfEmpty is true and an
// existing regular file has zero bytes, it is populated in place and created
// is returned as false.
func (f *Folder) CreateWorkspaceFile(relPath, text string, overwriteIfEmpty bool) (created bool, err error) {
	if f == nil || f.project == nil {
		return false, fs.ErrInvalid
	}
	cleanSlash := filepath.ToSlash(filepath.Clean(filepath.FromSlash(strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/"))))
	if !projectEntry(cleanSlash) {
		return false, &fs.PathError{Op: "create", Path: relPath, Err: fs.ErrInvalid}
	}
	parts := strings.Split(cleanSlash, "/")
	for _, part := range parts {
		if !projectChildName(part) {
			return false, &fs.PathError{Op: "create", Path: relPath, Err: fs.ErrInvalid}
		}
	}
	if !utf8.ValidString(text) || strings.ContainsRune(text, '\x00') {
		return false, ErrText
	}

	f.project.saves.Lock()
	defer f.project.saves.Unlock()

	root, err := f.project.open()
	if err != nil {
		return false, err
	}
	defer root.Close()

	for i := 1; i < len(parts); i++ {
		dir := filepath.FromSlash(strings.Join(parts[:i], "/"))
		if err := root.Mkdir(dir, 0755); err != nil && !errors.Is(err, fs.ErrExist) {
			return false, err
		}
		info, err := root.Lstat(dir)
		if err != nil {
			return false, err
		}
		if !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
			return false, &fs.PathError{Op: "mkdir", Path: dir, Err: fs.ErrInvalid}
		}
	}

	target := filepath.FromSlash(cleanSlash)
	if entry, statErr := root.Lstat(target); statErr == nil {
		if !overwriteIfEmpty {
			return false, &fs.PathError{Op: "create", Path: cleanSlash, Err: fs.ErrExist}
		}
		if !entry.Mode().IsRegular() {
			return false, ErrRegular
		}
		// Open without O_TRUNC and inspect the opened file descriptor's size so a
		// concurrent external write cannot be silently truncated (TOCTOU safe).
		file, info, err := openRegular(root, target, os.O_WRONLY)
		if err != nil {
			return false, err
		}
		if info.Size() != 0 {
			_ = file.Close()
			return false, fmt.Errorf("%s is not empty: %w", cleanSlash, fs.ErrExist)
		}
		_, writeErr := io.WriteString(file, text)
		closeErr := file.Close()
		if writeErr != nil || closeErr != nil {
			return false, errors.Join(writeErr, closeErr)
		}
		return false, nil
	} else if !errors.Is(statErr, fs.ErrNotExist) {
		return false, statErr
	}

	file, err := root.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return false, err
	}
	if _, err = io.WriteString(file, text); err != nil {
		_ = file.Close()
		_ = root.Remove(target)
		return false, err
	}
	if err = file.Close(); err != nil {
		_ = root.Remove(target)
		return false, err
	}
	return true, nil
}

// RemoveWorkspaceFile removes a regular project-relative file under os.OpenRoot.
// Used for atomic rollback when a multi-file workspace edit fails partway.
func (f *Folder) RemoveWorkspaceFile(relPath string) error {
	if f == nil || f.project == nil {
		return fs.ErrInvalid
	}
	cleanSlash := filepath.ToSlash(filepath.Clean(filepath.FromSlash(strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/"))))
	if !projectEntry(cleanSlash) {
		return fs.ErrInvalid
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	root, err := f.project.open()
	if err != nil {
		return err
	}
	defer root.Close()
	target := filepath.FromSlash(cleanSlash)
	info, err := root.Lstat(target)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return ErrRegular
	}
	return root.Remove(target)
}

// TruncateWorkspaceFileToEmpty restores a regular project-relative file back to
// zero bytes under os.OpenRoot during rollback of an OverwriteIfEmpty operation.
func (f *Folder) TruncateWorkspaceFileToEmpty(relPath string) error {
	if f == nil || f.project == nil {
		return fs.ErrInvalid
	}
	cleanSlash := filepath.ToSlash(filepath.Clean(filepath.FromSlash(strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/"))))
	if !projectEntry(cleanSlash) {
		return fs.ErrInvalid
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	root, err := f.project.open()
	if err != nil {
		return err
	}
	defer root.Close()
	target := filepath.FromSlash(cleanSlash)
	file, _, err := openRegular(root, target, os.O_WRONLY)
	if err != nil {
		return err
	}
	truncErr := file.Truncate(0)
	closeErr := file.Close()
	return errors.Join(truncErr, closeErr)
}

func normalizeGlobs(patterns []string) ([]string, error) {
	if len(patterns) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(patterns))
	for _, raw := range patterns {
		slashed := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
		p := strings.TrimLeft(strings.TrimPrefix(slashed, "./"), "/")
		if p == "" {
			continue
		}
		if !doublestar.ValidatePattern(p) {
			return nil, fmt.Errorf("invalid glob %q", raw)
		}
		out = append(out, p)
	}
	return out, nil
}

func matchesAnyGlob(patterns []string, relSlash string) bool {
	for _, pattern := range patterns {
		target := relSlash
		if !strings.ContainsRune(pattern, '/') {
			target = path.Base(relSlash)
		}
		p, t := pattern, target
		if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
			p, t = strings.ToLower(p), strings.ToLower(t)
		}
		if doublestar.MatchUnvalidated(p, t) {
			return true
		}
	}
	return false
}
