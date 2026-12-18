package workspace

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"
)

type GitMergeOptions struct {
	Flags                   GitPullFlags
	AllowUnrelatedHistories bool
	Message                 string
}

func (o GitMergeOptions) Valid() bool {
	return o.Flags.Valid() && o.Flags&GitPullRebase == 0 &&
		(strings.TrimSpace(o.Message) == "" || o.Flags&(GitPullFFOnly|GitPullSquash|GitPullNoCommit) == 0)
}

type GitMergeResult uint8

const (
	GitMergeCompleted GitMergeResult = iota
	GitMergeReadyToCommit
	GitMergeSquashed
)

func (f *Folder) GitBranchAlreadyMerged(ctx context.Context, review GitConflictContext, target GitRef) (bool, error) {
	if !fullGitHash(target.Tip) {
		return false, fs.ErrInvalid
	}
	if review.head == "" {
		return false, nil
	}
	base, err := f.git(ctx, "", "merge-base", review.head, target.Tip)
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	// An unrelated branch has no merge base.
	return err == nil && strings.TrimSpace(base) == target.Tip, nil
}

func (f *Folder) GitMerge(ctx context.Context, review GitConflictContext, target GitRef, options GitMergeOptions) (GitMergeResult, error) {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if !options.Valid() || target.Current || (target.Kind != GitLocalBranch && target.Kind != GitRemoteBranch) {
		return GitMergeCompleted, fs.ErrInvalid
	}
	if err := f.checkGitIntegration(ctx, review); err != nil {
		return GitMergeCompleted, err
	}
	if err := f.checkGitRef(ctx, target); err != nil {
		return GitMergeCompleted, err
	}
	args := appendGitMergeFlags([]string{"merge", "--no-edit", "--no-overwrite-ignore", "--no-autostash"}, options.Flags)
	if options.AllowUnrelatedHistories {
		args = append(args, "--allow-unrelated-histories")
	}
	if message := strings.TrimSpace(options.Message); message != "" {
		args = append(args, "-m", message)
	}
	if _, err := f.gitWithEnvironment(ctx, "", []string{"GIT_EDITOR=true", "LC_ALL=C"}, append(args, "--", target.FullName)...); err != nil {
		return GitMergeCompleted, f.gitMergeFailure(ctx, err)
	}
	if options.Flags&GitPullSquash != 0 {
		return GitMergeSquashed, nil
	}
	if options.Flags&GitPullNoCommit != 0 {
		state, err := f.readGitConflictContext(ctx)
		if err != nil {
			return GitMergeCompleted, err
		}
		if state.Operation == "merge" {
			return GitMergeReadyToCommit, nil
		}
	}
	return GitMergeCompleted, nil
}

func (f *Folder) gitMergeFailure(ctx context.Context, cause error) error {
	files := gitOverwrittenFiles(cause, "merge")
	// Some strategies print staged names on a single space-separated line.
	if _, listed, found := strings.Cut(cause.Error(), "local changes to the following files would be overwritten by merge:\n"); found && strings.HasPrefix(listed, "  ") {
		staged, err := f.git(ctx, "", "diff", "--cached", "--name-only", "--no-renames", "-z", "--")
		if err != nil {
			return errors.Join(cause, err)
		}
		files = append(files, strings.FieldsFunc(staged, func(r rune) bool { return r == 0 })...)
		slices.Sort(files)
		files = slices.Compact(files)
	}
	if len(files) != 0 {
		problem, err := f.reviewGitLocalChanges(ctx, files, cause)
		if err != nil {
			return errors.Join(cause, err)
		}
		return problem
	}
	return f.gitConflictOutcome(ctx, cause)
}

func (f *Folder) checkGitIntegration(ctx context.Context, review GitConflictContext) error {
	if err := f.RequireTrust(); err != nil {
		return err
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return err
	}
	current, err := f.readGitConflictContext(ctx)
	if err != nil {
		return err
	}
	if current.InProgress() {
		return ErrGitOperationInProgress
	}
	if current != review {
		return ErrGitRefChanged
	}
	files, err := f.gitConflictFiles(ctx, "--unmerged")
	if err == nil && len(files) != 0 {
		return ErrGitOperationInProgress
	}
	return err
}

func appendGitMergeFlags(args []string, flags GitPullFlags) []string {
	for _, flag := range []struct {
		value GitPullFlags
		name  string
	}{{GitPullNoFF, "--no-ff"}, {GitPullFFOnly, "--ff-only"}, {GitPullSquash, "--squash"},
		{GitPullNoCommit, "--no-commit"}, {GitPullNoVerify, "--no-verify"}} {
		if flags&flag.value != 0 {
			args = append(args, flag.name)
		}
	}
	return args
}
