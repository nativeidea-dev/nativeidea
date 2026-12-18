package workspace

import (
	"context"
	"io/fs"
	"slices"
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
