package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// ErrGitLFSNotInstalled is returned when git-lfs is not available on PATH.
var ErrGitLFSNotInstalled = errors.New("git-lfs is not installed")

// GitLFSPointer describes a parsed Git LFS v1 pointer file.
type GitLFSPointer struct {
	Version   string
	Algorithm string
	OID       string
	Size      int64
}

// ShortOID returns the first 12 characters of the object ID for display.
func (p GitLFSPointer) ShortOID() string {
	if len(p.OID) > 12 {
		return p.OID[:12]
	}
	return p.OID
}

// HumanSize formats Size as a compact human-readable byte string.
func (p GitLFSPointer) HumanSize() string {
	size := p.Size
	switch {
	case size >= 1<<30:
		return fmt.Sprintf("%.2f GiB", float64(size)/float64(1<<30))
	case size >= 1<<20:
		return fmt.Sprintf("%.2f MiB", float64(size)/float64(1<<20))
	case size >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(size)/float64(1<<10))
	default:
		return fmt.Sprintf("%d B", size)
	}
}

// ParseGitLFSPointer parses a Git LFS v1 pointer file body. Pointer files are
// small UTF-8 text files (< 1 KiB) starting with `version https://git-lfs.github.com/spec/v1`.
func ParseGitLFSPointer(content string) (GitLFSPointer, bool) {
	if len(content) == 0 || len(content) > 4096 {
		return GitLFSPointer{}, false
	}
	var ptr GitLFSPointer
	hasSize := false
	for line := range strings.SplitSeq(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		key, val, ok := strings.Cut(trimmed, " ")
		if !ok {
			return GitLFSPointer{}, false
		}
		val = strings.TrimSpace(val)
		switch key {
		case "version":
			if val != "https://git-lfs.github.com/spec/v1" {
				return GitLFSPointer{}, false
			}
			ptr.Version = val
		case "oid":
			alg, digest, hasColon := strings.Cut(val, ":")
			if !hasColon || alg == "" || len(digest) < 16 || !isHexString(digest) {
				return GitLFSPointer{}, false
			}
			ptr.Algorithm = alg
			ptr.OID = digest
		case "size":
			n, err := strconv.ParseInt(val, 10, 64)
			if err != nil || n < 0 {
				return GitLFSPointer{}, false
			}
			ptr.Size = n
			hasSize = true
		default:
			// Spec allows extension keys (`ext-0-...`), reject arbitrary prose.
			if !strings.HasPrefix(key, "ext-") {
				return GitLFSPointer{}, false
			}
		}
	}
	if ptr.Version == "" || ptr.OID == "" || !hasSize {
		return GitLFSPointer{}, false
	}
	return ptr, true
}

// ParseGitLFSPointerFromDiff inspects a unified diff patch and extracts an LFS
// pointer if the added or context lines represent a Git LFS pointer file.
func ParseGitLFSPointerFromDiff(patch string) (GitLFSPointer, bool) {
	if !strings.Contains(patch, "https://git-lfs.github.com/spec/v1") {
		return GitLFSPointer{}, false
	}
	var afterLines, beforeLines strings.Builder
	for line := range strings.SplitSeq(strings.ReplaceAll(patch, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---") ||
			strings.HasPrefix(line, "diff ") || strings.HasPrefix(line, "@@ ") ||
			strings.HasPrefix(line, "index ") || strings.HasPrefix(line, "new file") ||
			strings.HasPrefix(line, "deleted file") {
			continue
		}
		switch {
		case strings.HasPrefix(line, "+"):
			afterLines.WriteString(line[1:])
			afterLines.WriteByte('\n')
		case strings.HasPrefix(line, "-"):
			beforeLines.WriteString(line[1:])
			beforeLines.WriteByte('\n')
		case strings.HasPrefix(line, " "):
			afterLines.WriteString(line[1:])
			afterLines.WriteByte('\n')
			beforeLines.WriteString(line[1:])
			beforeLines.WriteByte('\n')
		}
	}
	if ptr, ok := ParseGitLFSPointer(afterLines.String()); ok {
		return ptr, true
	}
	return ParseGitLFSPointer(beforeLines.String())
}

func isHexString(s string) bool {
	for i := range len(s) {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return len(s) > 0
}

// DetectGitLFSExecutable returns the path to `git-lfs` if installed.
func DetectGitLFSExecutable() (string, error) {
	path, err := exec.LookPath("git-lfs")
	if err != nil {
		return "", ErrGitLFSNotInstalled
	}
	return path, nil
}

// GitLFSLockInfo represents a Git LFS file lock entry.
type GitLFSLockInfo struct {
	ID       string
	Path     string
	Owner    string
	LockedAt string
}

// ParseGitLFSLocksJSON parses the JSON output of `git lfs locks --json`.
func ParseGitLFSLocksJSON(data string) ([]GitLFSLockInfo, error) {
	trimmed := strings.TrimSpace(data)
	if trimmed == "" {
		return nil, nil
	}
	var raw []struct {
		ID    string `json:"id"`
		Path  string `json:"path"`
		Owner struct {
			Name string `json:"name"`
		} `json:"owner"`
		LockedAt string `json:"locked_at"`
	}
	if err := json.Unmarshal([]byte(trimmed), &raw); err != nil {
		return nil, err
	}
	out := make([]GitLFSLockInfo, 0, len(raw))
	for _, r := range raw {
		out = append(out, GitLFSLockInfo{
			ID:       r.ID,
			Path:     filepath.ToSlash(r.Path),
			Owner:    strings.TrimSpace(r.Owner.Name),
			LockedAt: r.LockedAt,
		})
	}
	return out, nil
}

// GitLFSPull fetches the actual LFS object for path using `git lfs pull`.
// Requires Project Trust and `git-lfs` on PATH.
func (f *Folder) GitLFSPull(ctx context.Context, path string) error {
	if err := f.RequireTrust(); err != nil {
		return err
	}
	if _, err := DetectGitLFSExecutable(); err != nil {
		return err
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.checkGitRoot(ctx); err != nil {
		return err
	}
	args := []string{"lfs", "pull"}
	if p := strings.TrimSpace(path); p != "" {
		if !validSubmodulePath(p) {
			return fs.ErrInvalid
		}
		args = append(args, "--include="+filepath.ToSlash(p))
	}
	_, err := f.git(ctx, "", args...)
	return err
}

// GitLFSLocks lists current Git LFS locks. Requires Project Trust and `git-lfs`.
func (f *Folder) GitLFSLocks(ctx context.Context) ([]GitLFSLockInfo, error) {
	if err := f.RequireTrust(); err != nil {
		return nil, err
	}
	if _, err := DetectGitLFSExecutable(); err != nil {
		return nil, err
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return nil, err
	}
	out, err := f.git(ctx, "", "lfs", "locks", "--json")
	if err != nil {
		return nil, err
	}
	return ParseGitLFSLocksJSON(out)
}

// GitLFSLock locks or unlocks a path via `git lfs lock` / `git lfs unlock`.
func (f *Folder) GitLFSSetLock(ctx context.Context, path string, lock bool) error {
	if err := f.RequireTrust(); err != nil {
		return err
	}
	if _, err := DetectGitLFSExecutable(); err != nil {
		return err
	}
	if !validSubmodulePath(strings.TrimSpace(path)) {
		return fs.ErrInvalid
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return err
	}
	verb := "unlock"
	if lock {
		verb = "lock"
	}
	_, err := f.git(ctx, "", "lfs", verb, "--", filepath.ToSlash(strings.TrimSpace(path)))
	return err
}
