package workspace

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// GitSubmodule represents one submodule entry declared in .gitmodules and its
// observed repository status.
type GitSubmodule struct {
	Name        string
	Path        string
	URL         string
	Branch      string
	Commit      string
	Status      string // "", "-", "+", "U"
	Initialized bool
	Dirty       bool
	OutOfSync   bool
}

// ParseGitmodules parses standard INI-style .gitmodules sections.
func ParseGitmodules(content string) []GitSubmodule {
	var out []GitSubmodule
	var cur *GitSubmodule
	flush := func() {
		if cur != nil && cur.Path != "" {
			out = append(out, *cur)
		}
		cur = nil
	}
	for line := range strings.SplitSeq(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") {
			continue
		}
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			flush()
			header := strings.TrimSpace(trimmed[1 : len(trimmed)-1])
			lower := strings.ToLower(header)
			if strings.HasPrefix(lower, "submodule ") {
				name := strings.TrimSpace(header[len("submodule "):])
				name = strings.Trim(name, "\"")
				cur = &GitSubmodule{Name: name}
			}
			continue
		}
		if cur == nil {
			continue
		}
		key, value, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		switch key {
		case "path":
			cur.Path = filepath.ToSlash(strings.Trim(value, "\""))
		case "url":
			cur.URL = strings.Trim(value, "\"")
		case "branch":
			cur.Branch = strings.Trim(value, "\"")
		}
	}
	flush()
	return out
}

// ParseGitSubmoduleStatus parses `git submodule status` lines into a map keyed
// by slash-normalized submodule path.
func ParseGitSubmoduleStatus(output string) map[string]GitSubmodule {
	result := make(map[string]GitSubmodule)
	for line := range strings.SplitSeq(strings.ReplaceAll(output, "\r\n", "\n"), "\n") {
		if len(line) < 2 {
			continue
		}
		prefix := line[0]
		rest := strings.TrimSpace(line[1:])
		if rest == "" {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) < 2 {
			continue
		}
		commit := fields[0]
		path := filepath.ToSlash(fields[1])
		var status string
		initialized := true
		outOfSync := false
		switch prefix {
		case '-':
			status = "-"
			initialized = false
		case '+':
			status = "+"
			outOfSync = true
		case 'U':
			status = "U"
			outOfSync = true
		case ' ':
			status = ""
		default:
			// Unprefixed line fallback
			all := strings.Fields(line)
			if len(all) >= 2 {
				commit = all[0]
				path = filepath.ToSlash(all[1])
			}
		}
		result[path] = GitSubmodule{
			Path:        path,
			Commit:      commit,
			Status:      status,
			Initialized: initialized,
			OutOfSync:   outOfSync,
		}
	}
	return result
}

// HasGitmodules reports whether the repository root contains a .gitmodules file.
func (f *Folder) HasGitmodules() bool {
	if f == nil || f.project == nil {
		return false
	}
	info, err := os.Stat(filepath.Join(f.Path, ".gitmodules"))
	return err == nil && !info.IsDir()
}

// GitSubmodules detects .gitmodules entries and enriches them with commit/init
// status. In Restricted Mode, it reads .gitmodules and git ls-files safely
// without invoking submodule helper scripts.
func (f *Folder) GitSubmodules(ctx context.Context) ([]GitSubmodule, error) {
	if err := f.checkGitRoot(ctx); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Join(f.Path, ".gitmodules"))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	subs := ParseGitmodules(string(raw))
	if len(subs) == 0 {
		return nil, nil
	}
	if f.RequireTrust() == nil {
		if statusOut, sErr := f.git(ctx, "", "submodule", "status"); sErr == nil {
			byPath := ParseGitSubmoduleStatus(statusOut)
			for i := range subs {
				if st, ok := byPath[subs[i].Path]; ok {
					subs[i].Commit = st.Commit
					subs[i].Status = st.Status
					subs[i].Initialized = st.Initialized
					subs[i].OutOfSync = st.OutOfSync
				}
			}
			return subs, nil
		}
	}
	// Read-only fallback (including Restricted Mode): inspect gitlink entries via ls-files --stage.
	if stageOut, sErr := f.git(ctx, "", "ls-files", "--stage"); sErr == nil {
		commits := make(map[string]string)
		for line := range strings.SplitSeq(stageOut, "\n") {
			meta, path, ok := strings.Cut(line, "\t")
			if !ok {
				continue
			}
			fields := strings.Fields(meta)
			if len(fields) >= 2 && fields[0] == "160000" {
				commits[filepath.ToSlash(strings.TrimSpace(path))] = fields[1]
			}
		}
		for i := range subs {
			if hash, ok := commits[subs[i].Path]; ok {
				subs[i].Commit = hash
			}
			subGit := filepath.Join(f.Path, filepath.FromSlash(subs[i].Path), ".git")
			if _, statErr := os.Stat(subGit); statErr == nil {
				subs[i].Initialized = true
			} else {
				subs[i].Status = "-"
				subs[i].Initialized = false
			}
		}
	}
	return subs, nil
}

// GitSubmoduleUpdateInit runs `git submodule update --init --recursive`
// optionally scoped to one submodule path. Requires Project Trust.
func (f *Folder) GitSubmoduleUpdateInit(ctx context.Context, path string) error {
	if err := f.RequireTrust(); err != nil {
		return err
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.checkGitRoot(ctx); err != nil {
		return err
	}
	args := []string{"submodule", "update", "--init", "--recursive"}
	if p := strings.TrimSpace(path); p != "" {
		if !validSubmodulePath(p) {
			return fs.ErrInvalid
		}
		args = append(args, "--", filepath.ToSlash(p))
	}
	_, err := f.git(ctx, "", args...)
	return err
}

// GitSubmoduleSync runs `git submodule sync --recursive` optionally scoped to
// one submodule path. Requires Project Trust.
func (f *Folder) GitSubmoduleSync(ctx context.Context, path string) error {
	if err := f.RequireTrust(); err != nil {
		return err
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.checkGitRoot(ctx); err != nil {
		return err
	}
	args := []string{"submodule", "sync", "--recursive"}
	if p := strings.TrimSpace(path); p != "" {
		if !validSubmodulePath(p) {
			return fs.ErrInvalid
		}
		args = append(args, "--", filepath.ToSlash(p))
	}
	_, err := f.git(ctx, "", args...)
	return err
}

func validSubmodulePath(path string) bool {
	if path == "" || strings.HasPrefix(path, "-") || strings.ContainsAny(path, "\x00\r\n") {
		return false
	}
	clean := filepath.Clean(path)
	return filepath.IsLocal(clean)
}
