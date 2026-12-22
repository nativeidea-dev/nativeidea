package workspace

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// GitInit initializes a new Git repository at the folder root.
func (f *Folder) GitInit(ctx context.Context) error {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.RequireTrust(); err != nil {
		return err
	}
	ctx = f.GitOperationContext(ctx)
	_, err := f.git(ctx, "", "init")
	return err
}

// GitAddPaths stages the given project-relative files or directories.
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
		p := filepath.ToSlash(filepath.Clean(strings.TrimSpace(raw)))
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

// GitAddToIgnore appends deduplicated patterns for the given project-relative paths
// to .gitignore (local=false) or .git/info/exclude (local=true).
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
	patterns := make([]string, 0, len(paths))
	for _, raw := range paths {
		p := filepath.ToSlash(filepath.Clean(strings.TrimSpace(raw)))
		if p == "" || p == "." || !validConflictPath(p) {
			return fs.ErrInvalid
		}
		abs := filepath.Join(f.Path, filepath.FromSlash(p))
		if info, err := os.Stat(abs); err == nil && info.IsDir() {
			p += "/"
		}
		if !slices.Contains(patterns, p) {
			patterns = append(patterns, p)
		}
	}
	if len(patterns) == 0 {
		return fs.ErrInvalid
	}

	target := filepath.Join(f.Path, ".gitignore")
	if local {
		rel, err := f.git(ctx, "", "rev-parse", "--git-path", "info/exclude")
		if err != nil {
			return err
		}
		excludePath := strings.TrimSpace(rel)
		if !filepath.IsAbs(excludePath) {
			excludePath = filepath.Join(f.Path, filepath.FromSlash(excludePath))
		}
		target = excludePath
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
	}

	var existing string
	if raw, err := os.ReadFile(target); err == nil {
		existing = string(raw)
	} else if !errorsIsNotExist(err) {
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
	return os.WriteFile(target, []byte(b.String()), 0o644)
}

func errorsIsNotExist(err error) bool {
	return os.IsNotExist(err)
}

// GitLineRangeLog returns commits touching lines [startLine, endLine] (1-based inclusive) of path.
func (f *Folder) GitLineRangeLog(ctx context.Context, path string, startLine, endLine, limit int) ([]GitCommit, error) {
	if limit < 1 || startLine < 1 || endLine < startLine || !filepath.IsLocal(path) {
		return nil, fs.ErrInvalid
	}
	ctx = f.GitOperationContext(ctx)
	if err := f.checkGitRoot(ctx); err != nil {
		return nil, err
	}
	spec := strconv.Itoa(startLine) + "," + strconv.Itoa(endLine) + ":" + filepath.ToSlash(path)
	args := []string{
		"log", "--no-patch", "--encoding=UTF-8", "-z",
		"--format=%H%x00%h%x00%P%x00%an%x00%at%x00%s%x00%D",
		"--max-count=" + strconv.Itoa(limit),
		"-L", spec,
	}
	output, err := f.gitWithEnvironment(ctx, "", []string{"LC_ALL=C"}, args...)
	if err != nil {
		return nil, err
	}
	fields := strings.Split(output, "\x00")
	commits := make([]GitCommit, 0, len(fields)/7)
	for i := 0; i+7 < len(fields); i += 7 {
		unix, _ := strconv.ParseInt(fields[i+4], 10, 64)
		commit := GitCommit{
			Hash: fields[i], Short: fields[i+1], Parents: strings.Fields(fields[i+2]),
			Author: fields[i+3], Date: time.Unix(unix, 0), Subject: fields[i+5],
		}
		commits = append(commits, commit)
	}
	return commits, nil
}
