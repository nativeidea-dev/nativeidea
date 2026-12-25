package workspace

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

type GitRollbackReview struct {
	project           *project
	change            GitChange
	head, index, work string
}

func (f *Folder) gitPathExistsInRef(ctx context.Context, ref, rel string) (bool, error) {
	if ref == "" || rel == "" {
		return false, nil
	}
	out, err := f.git(ctx, "", "ls-tree", "--name-only", ref, "--", rel)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) != "", nil
}

// removePathWithinRoot safely deletes rel inside an os.Root after verifying no
// parent path component is a symlink. A symlink at rel itself is unlinked
// without following it.
func removePathWithinRoot(root *os.Root, rel string) error {
	clean := path.Clean(filepath.ToSlash(strings.TrimSpace(rel)))
	if clean == "" || clean == "." || strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "../") || clean == ".." {
		return fs.ErrInvalid
	}
	parts := strings.Split(clean, "/")
	for i := 1; i < len(parts); i++ {
		ancestor := strings.Join(parts[:i], "/")
		info, err := root.Lstat(ancestor)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return fs.ErrPermission
		}
	}
	info, err := root.Lstat(clean)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
		return root.Remove(clean)
	}
	return root.RemoveAll(clean)
}

func rootSamePhysicalFile(root *os.Root, a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	fa, errA := root.Lstat(a)
	if errA != nil {
		return false
	}
	fb, errB := root.Lstat(b)
	if errB != nil {
		return false
	}
	return os.SameFile(fa, fb)
}

// GitRollbackChanges rolls back multiple selected changes (modified, deleted,
// renamed, copied, newly staged added, and untracked files). When deleteAdded
// is true, local copies of newly added, copied, and untracked files are also
// removed safely within the project's os.Root.
func (f *Folder) GitRollbackChanges(ctx context.Context, changes []GitChange, deleteAdded bool) error {
	if len(changes) == 0 {
		return fs.ErrInvalid
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.RequireTrust(); err != nil {
		return err
	}
	ctx = f.GitOperationContext(ctx)
	if err := f.checkGitRoot(ctx); err != nil {
		return err
	}
	root, err := f.project.open()
	if err != nil {
		return err
	}
	defer root.Close()

	head, headErr := f.gitCommitID(ctx, "HEAD")

	var (
		restorePaths      []string
		unstagePaths      []string
		deleteBeforePaths []string
		deleteAddedPaths  []string
	)
	addUnique := func(dst *[]string, p string) {
		if p != "" && !slices.Contains(*dst, p) {
			*dst = append(*dst, p)
		}
	}

	for _, change := range changes {
		if change.Conflicted() || !validConflictPath(change.Path) || (change.Original != "" && !validConflictPath(change.Original)) {
			return fs.ErrInvalid
		}
		switch {
		case change.Untracked():
			if deleteAdded {
				addUnique(&deleteAddedPaths, change.Path)
			}
		case change.Index == 'A' || change.Index == 'C':
			addUnique(&unstagePaths, change.Path)
			if headErr == nil {
				existsInHead, err := f.gitPathExistsInRef(ctx, head, change.Path)
				if err != nil {
					return err
				}
				if existsInHead {
					addUnique(&restorePaths, change.Path)
					continue
				}
			}
			if deleteAdded {
				addUnique(&deleteAddedPaths, change.Path)
			}
		case change.Index == 'R' || change.Original != "":
			if headErr != nil {
				addUnique(&unstagePaths, change.Path)
				if deleteAdded {
					addUnique(&deleteAddedPaths, change.Path)
				}
				continue
			}
			addUnique(&unstagePaths, change.Path)
			if change.Original != "" {
				addUnique(&unstagePaths, change.Original)
				addUnique(&restorePaths, change.Original)
			}
			if change.Path != change.Original {
				existsInHead, err := f.gitPathExistsInRef(ctx, head, change.Path)
				if err != nil {
					return err
				}
				if existsInHead {
					addUnique(&restorePaths, change.Path)
				} else if !rootSamePhysicalFile(root, change.Path, change.Original) {
					addUnique(&deleteBeforePaths, change.Path)
				}
			}
		default:
			if headErr != nil {
				addUnique(&unstagePaths, change.Path)
			} else {
				addUnique(&restorePaths, change.Path)
			}
		}
	}

	if len(unstagePaths) > 0 {
		args := append([]string{"rm", "--cached", "--force", "--quiet", "--"}, unstagePaths...)
		if headErr == nil {
			args = append([]string{"restore", "--staged", "--"}, unstagePaths...)
		}
		if _, err := f.git(ctx, "", args...); err != nil {
			return err
		}
	}

	// Delete non-HEAD rename destinations before restoring originals so
	// case-preserving/case-insensitive filesystems never lose restored files.
	for _, rel := range deleteBeforePaths {
		if slices.Contains(restorePaths, rel) {
			continue
		}
		if err := removePathWithinRoot(root, rel); err != nil {
			return err
		}
	}

	if len(restorePaths) > 0 && headErr == nil {
		args := append([]string{"restore", "--source=" + head, "--staged", "--worktree", "--"}, restorePaths...)
		if _, err := f.git(ctx, "", args...); err != nil {
			return err
		}
	}

	for _, rel := range deleteAddedPaths {
		if slices.Contains(restorePaths, rel) {
			continue
		}
		if err := removePathWithinRoot(root, rel); err != nil {
			return err
		}
	}
	return nil
}
