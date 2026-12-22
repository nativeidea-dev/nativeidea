package workspace

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// GitInit initializes a new Git repository at the folder root, refusing to
// re-initialize when a .git entry already exists.
func (f *Folder) GitInit(ctx context.Context) error {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.RequireTrust(); err != nil {
		return err
	}
	root, err := f.project.open()
	if err != nil {
		return err
	}
	defer root.Close()
	if _, err := root.Lstat(".git"); err == nil {
		return fs.ErrExist
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	ctx = f.GitOperationContext(ctx)
	_, err = f.git(ctx, "", "init")
	return err
}

// GitAddPaths stages the given repository-relative files or directories.
func (f *Folder) GitAddPaths(ctx context.Context, paths []string) error {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.RequireTrust(); err != nil {
		return err
	}
	ctx = f.GitOperationContext(ctx)
	if err := f.checkGitRoot(ctx); err != nil {
		return err
	}
	clean := make([]string, 0, len(paths))
	for _, raw := range paths {
		p := path.Clean(filepath.ToSlash(strings.TrimSpace(raw)))
		if p == "" {
			continue
		}
		if p != "." && !validConflictPath(p) {
			return fs.ErrInvalid
		}
		if !slices.Contains(clean, p) {
			clean = append(clean, p)
		}
	}
	if len(clean) == 0 {
		return fs.ErrInvalid
	}
	args := append([]string{"add", "-A", "--"}, clean...)
	_, err := f.git(ctx, "", args...)
	return err
}

func appendIgnorePatternsInRoot(root *os.Root, target string, patterns []string) error {
	if info, err := root.Lstat(target); err == nil {
		if !info.Mode().IsRegular() {
			return fs.ErrPermission
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	var existing string
	if file, err := root.Open(target); err == nil {
		raw, readErr := io.ReadAll(file)
		closeErr := file.Close()
		if readErr != nil {
			return readErr
		}
		if closeErr != nil {
			return closeErr
		}
		existing = string(raw)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	present := make(map[string]bool)
	for line := range strings.SplitSeq(strings.ReplaceAll(existing, "\r\n", "\n"), "\n") {
		present[strings.TrimSpace(line)] = true
	}

	var additions []string
	for _, pat := range patterns {
		if !present[pat] && !present["/"+pat] {
			additions = append(additions, pat)
			present[pat] = true
		}
	}
	if len(additions) == 0 {
		return nil
	}

	var b strings.Builder
	b.WriteString(existing)
	if len(existing) > 0 && !strings.HasSuffix(existing, "\n") {
		b.WriteByte('\n')
	}
	for _, pat := range additions {
		b.WriteString(pat)
		b.WriteByte('\n')
	}

	// Re-verify target is not a symlink right before writing inside the os.Root.
	if info, err := root.Lstat(target); err == nil && !info.Mode().IsRegular() {
		return fs.ErrPermission
	}
	out, err := root.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, writeErr := io.WriteString(out, b.String())
	closeErr := out.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

// GitAddToIgnore appends deduplicated patterns for the given repository-relative
// paths to .gitignore (local=false) or .git/info/exclude (local=true), confined
// strictly within the repository's os.Root / .git os.Root without following symlinks.
func (f *Folder) GitAddToIgnore(ctx context.Context, paths []string, local bool) error {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.RequireTrust(); err != nil {
		return err
	}
	ctx = f.GitOperationContext(ctx)
	if err := f.checkGitRoot(ctx); err != nil {
		return err
	}
	projectRoot, err := f.project.open()
	if err != nil {
		return err
	}
	defer projectRoot.Close()

	patterns := make([]string, 0, len(paths))
	for _, raw := range paths {
		p := path.Clean(filepath.ToSlash(strings.TrimSpace(raw)))
		if p == "" || p == "." || !validConflictPath(p) {
			return fs.ErrInvalid
		}
		if info, statErr := projectRoot.Lstat(p); statErr == nil && info.IsDir() {
			p += "/"
		}
		if !slices.Contains(patterns, p) {
			patterns = append(patterns, p)
		}
	}
	if len(patterns) == 0 {
		return fs.ErrInvalid
	}

	if !local {
		return appendIgnorePatternsInRoot(projectRoot, ".gitignore", patterns)
	}

	gitRoot, err := f.openGitDirectory(ctx)
	if err != nil {
		return err
	}
	defer gitRoot.Close()

	if info, err := gitRoot.Lstat("info"); err == nil {
		if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
			return fs.ErrPermission
		}
	} else if errors.Is(err, fs.ErrNotExist) {
		if err := gitRoot.Mkdir("info", 0o755); err != nil {
			return err
		}
	} else {
		return err
	}
	return appendIgnorePatternsInRoot(gitRoot, "info/exclude", patterns)
}

// GitLineRangeLog returns commits touching lines [startLine, endLine] (1-based inclusive) of path.
func (f *Folder) GitLineRangeLog(ctx context.Context, targetPath, message string, startLine, endLine, limit int) ([]GitCommit, error) {
	clean := path.Clean(filepath.ToSlash(strings.TrimSpace(targetPath)))
	if limit < 1 || startLine < 1 || endLine < startLine || !validConflictPath(clean) {
		return nil, fs.ErrInvalid
	}
	ctx = f.GitOperationContext(ctx)
	if err := f.checkGitRoot(ctx); err != nil {
		return nil, err
	}
	spec := strconv.Itoa(startLine) + "," + strconv.Itoa(endLine) + ":" + clean
	args := []string{
		"log", "--no-patch", "--decorate=full", "--encoding=UTF-8", "-z",
		"--format=%H%x00%h%x00%P%x00%an%x00%at%x00%s%x00%D",
		"--max-count=" + strconv.Itoa(limit),
	}
	if message != "" {
		args = append(args, "--fixed-strings", "--regexp-ignore-case", "--grep="+message)
	}
	args = append(args, "-L", spec)
	output, err := f.gitWithEnvironment(ctx, "", []string{"LC_ALL=C"}, args...)
	if err != nil {
		if strings.Contains(err.Error(), "does not have any commits yet") || strings.Contains(err.Error(), "bad revision 'HEAD'") {
			if branch, branchErr := f.GitHead(ctx); branchErr == nil && branch.Branch != "" {
				return nil, nil
			}
		}
		return nil, err
	}
	return parseGitLogOutput(output), nil
}
