package workspace

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type GitRollbackReview struct {
	project           *project
	change            GitChange
	head, index, work string
}

func (f *Folder) GitReviewRollback(ctx context.Context, change GitChange) (GitRollbackReview, error) {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	return f.gitReviewRollback(f.GitOperationContext(ctx), change)
}

func (f *Folder) gitReviewRollback(ctx context.Context, change GitChange) (GitRollbackReview, error) {
	if err := f.RequireTrust(); err != nil {
		return GitRollbackReview{}, err
	}
	if change.Untracked() || change.Conflicted() || !validConflictPath(change.Path) ||
		change.Original != "" && !validConflictPath(change.Original) {
		return GitRollbackReview{}, fs.ErrInvalid
	}
	status, err := f.GitStatus(ctx)
	if err != nil {
		return GitRollbackReview{}, err
	}
	if !slices.Contains(status.Changes, change) {
		return GitRollbackReview{}, ErrGitDiffChanged
	}
	head, err := f.gitCommitID(ctx, "HEAD")
	if err != nil {
		return GitRollbackReview{}, err
	}
	work, err := f.GitDiff(ctx, change, false)
	if err != nil {
		return GitRollbackReview{}, err
	}
	return GitRollbackReview{project: f.project, change: change, head: head, index: status.Index, work: work}, nil
}

func (f *Folder) GitRollback(ctx context.Context, review GitRollbackReview) error {
	if review.project != f.project {
		return fs.ErrInvalid
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	ctx = f.GitOperationContext(ctx)
	current, err := f.gitReviewRollback(ctx, review.change)
	if err != nil {
		return err
	}
	if current != review {
		return ErrGitDiffChanged
	}
	args := []string{"restore", "--source=" + current.head, "--staged", "--worktree"}
	_, err = f.git(ctx, "", append(args, gitPaths(current.change)...)...)
	return err
}

// GitRollbackChanges rolls back multiple selected changes (modified, deleted,
// renamed, newly staged added, and untracked files). When deleteAdded is true,
// local copies of newly added and untracked files are also removed from disk.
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
	head, headErr := f.gitCommitID(ctx, "HEAD")

	var (
		restorePaths []string
		unstagePaths []string
		deletePaths  []string
	)
	addUnique := func(dst *[]string, path string) {
		if path != "" && !slices.Contains(*dst, path) {
			*dst = append(*dst, path)
		}
	}

	for _, change := range changes {
		if change.Conflicted() || !validConflictPath(change.Path) || (change.Original != "" && !validConflictPath(change.Original)) {
			return fs.ErrInvalid
		}
		switch {
		case change.Untracked():
			if deleteAdded {
				addUnique(&deletePaths, change.Path)
			}
		case change.Index == 'A':
			addUnique(&unstagePaths, change.Path)
			if deleteAdded {
				addUnique(&deletePaths, change.Path)
			}
		case change.Index == 'R' || change.Original != "":
			if headErr != nil {
				addUnique(&unstagePaths, change.Path)
				if deleteAdded {
					addUnique(&deletePaths, change.Path)
				}
			} else {
				addUnique(&unstagePaths, change.Path)
				addUnique(&restorePaths, change.Original)
				if change.Path != change.Original {
					addUnique(&deletePaths, change.Path)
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
	if len(restorePaths) > 0 && headErr == nil {
		args := append([]string{"restore", "--source=" + head, "--staged", "--worktree", "--"}, restorePaths...)
		if _, err := f.git(ctx, "", args...); err != nil {
			return err
		}
	}
	rootClean := filepath.Clean(f.Path)
	for _, rel := range deletePaths {
		abs := filepath.Clean(filepath.Join(rootClean, filepath.FromSlash(rel)))
		if !strings.HasPrefix(abs, rootClean+string(filepath.Separator)) {
			return fs.ErrInvalid
		}
		if err := os.RemoveAll(abs); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
