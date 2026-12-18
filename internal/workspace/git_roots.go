package workspace

import (
	"cmp"
	"context"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// GitRoot describes a Git repository root discovered within a project folder.
type GitRoot struct {
	Relative string // Project-relative slash path, "." for the project root.
	Path     string // Absolute filesystem path of the repository root.
}

const (
	gitRootsMaxDepth = 8
	gitRootsMaxDirs  = 4096
)

// GitRoots discovers Git repository roots at or beneath the project root.
// Results are ordered deterministically with "." first when present, followed
// by nested roots sorted by their project-relative slash path.
func (f *Folder) GitRoots(ctx context.Context) ([]GitRoot, error) {
	root, err := f.project.open()
	if err != nil {
		return nil, err
	}
	defer root.Close()

	var candidates []string
	visited := 0
	var walk func(dir string, depth int) error
	walk = func(dir string, depth int) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if visited >= gitRootsMaxDirs {
			return nil
		}
		visited++
		entries, err := fs.ReadDir(root.FS(), dir)
		if err != nil {
			if dir == "." {
				return err
			}
			return nil
		}
		hasGit := false
		for _, entry := range entries {
			if entry.Name() == ".git" {
				mode := entry.Type()
				if mode&fs.ModeSymlink == 0 && (entry.IsDir() || mode.IsRegular()) {
					hasGit = true
				}
				break
			}
		}
		if hasGit {
			candidates = append(candidates, dir)
		}
		if depth >= gitRootsMaxDepth {
			return nil
		}
		for _, entry := range entries {
			name := entry.Name()
			if name == ".git" || !entry.IsDir() || entry.Type()&fs.ModeSymlink != 0 {
				continue
			}
			child := name
			if dir != "." {
				child = dir + "/" + name
			}
			if f.HiddenPath(child) {
				continue
			}
			if err := walk(child, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(".", 0); err != nil {
		return nil, err
	}

	var roots []GitRoot
	for _, rel := range candidates {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		sub, err := f.GitRootFolder(rel)
		if err != nil {
			continue
		}
		if err := sub.checkGitRoot(ctx); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue
		}
		roots = append(roots, GitRoot{Relative: rel, Path: sub.Path})
	}
	slices.SortFunc(roots, func(a, b GitRoot) int {
		if a.Relative == "." && b.Relative != "." {
			return -1
		}
		if b.Relative == "." && a.Relative != "." {
			return 1
		}
		return cmp.Compare(a.Relative, b.Relative)
	})
	return roots, nil
}

// GitRootFolder returns a Folder rooted at a project-relative Git repository
// directory, inheriting the parent project's trust, settings, and file rules
// while confining file and Git operations to that repository root.
func (f *Folder) GitRootFolder(relative string) (*Folder, error) {
	clean := path.Clean(filepath.ToSlash(strings.TrimSpace(relative)))
	if clean == "" || clean == "." {
		return f, nil
	}
	osRel := filepath.FromSlash(clean)
	if !filepath.IsLocal(osRel) || osRel == "." {
		return nil, fs.ErrInvalid
	}
	realDir, err := f.taskDirectory(osRel)
	if err != nil {
		return nil, err
	}
	realInfo, err := os.Stat(realDir)
	if err != nil {
		return nil, err
	}
	absSub := filepath.Join(f.Path, osRel)
	subRoot, err := os.OpenRoot(absSub)
	if err != nil {
		return nil, err
	}
	info, err := subRoot.Stat(".")
	subRoot.Close()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info, realInfo) {
		return nil, ErrChanged
	}
	owner := f.project.rootOwner()
	owner.subrootsMu.Lock()
	defer owner.subrootsMu.Unlock()
	if cached := owner.subroots[clean]; cached != nil && os.SameFile(cached.project.info, info) && cached.Path == absSub {
		return cached, nil
	}
	if owner.subroots == nil {
		owner.subroots = make(map[string]*Folder)
	}
	sub := &Folder{
		Path: absSub,
		Dir:  ".",
		project: &project{
			path:  absSub,
			info:  info,
			owner: owner,
		},
	}
	owner.subroots[clean] = sub
	return sub, nil
}

// GitRootRelativePath returns the project-relative slash path of repo when it
// belongs to f's project, or "." when repo is f itself.
func (f *Folder) GitRootRelativePath(repo *Folder) (string, bool) {
	if repo == nil || repo == f || repo.SameProject(f) {
		return ".", true
	}
	if repo.project.rootOwner() != f.project.rootOwner() {
		return "", false
	}
	rel, err := filepath.Rel(f.Path, repo.Path)
	if err != nil || !filepath.IsLocal(rel) {
		return "", false
	}
	clean := path.Clean(filepath.ToSlash(rel))
	if clean == "" {
		clean = "."
	}
	return clean, true
}

// ContainingGitRoot returns the deepest discovered GitRoot containing the given
// project-relative path, or the first root when no specific root matches.
func ContainingGitRoot(roots []GitRoot, projectPath string) string {
	if len(roots) == 0 {
		return ""
	}
	clean := path.Clean(filepath.ToSlash(strings.TrimSpace(projectPath)))
	best := ""
	bestLen := -1
	if clean != "" && clean != "." {
		for _, root := range roots {
			if root.Relative == "." {
				if bestLen < 0 {
					best, bestLen = ".", 0
				}
				continue
			}
			if clean == root.Relative || strings.HasPrefix(clean, root.Relative+"/") {
				if len(root.Relative) > bestLen {
					best, bestLen = root.Relative, len(root.Relative)
				}
			}
		}
	}
	if best != "" {
		return best
	}
	return roots[0].Relative
}
