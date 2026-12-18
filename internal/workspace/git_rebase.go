package workspace

import (
	"context"
	"errors"
	"io/fs"
	"strings"
)

type GitRevision struct {
	Name, Commit string
}

func (f *Folder) GitResolveRevision(ctx context.Context, name string) (GitRevision, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return GitRevision{}, fs.ErrInvalid
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return GitRevision{}, err
	}
	commit, err := f.gitCommitID(ctx, name)
	if err != nil {
		return GitRevision{}, err
	}
	return GitRevision{Name: name, Commit: commit}, nil
}

type GitRebaseFlags uint8

const (
	GitRebaseMerges GitRebaseFlags = 1 << iota
	GitRebaseKeepEmpty
	GitRebaseUpdateRefs
	GitRebaseAutosquash
	GitRebaseNoAutosquash
)

func (flags GitRebaseFlags) Valid() bool {
	const autosquash = GitRebaseAutosquash | GitRebaseNoAutosquash
	return flags&^(GitRebaseMerges|GitRebaseKeepEmpty|GitRebaseUpdateRefs|autosquash) == 0 && flags&autosquash != autosquash
}

type GitRebaseOptions struct {
	Upstream, Onto GitRevision
	Branch         GitRef
	Root           bool
	Flags          GitRebaseFlags
}

func (f *Folder) GitRebase(ctx context.Context, review GitConflictContext, options GitRebaseOptions) error {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if !options.Flags.Valid() || options.Root == (options.Upstream.Name != "") {
		return fs.ErrInvalid
	}
	if err := f.checkGitIntegration(ctx, review); err != nil {
		return err
	}
	for _, rev := range []GitRevision{options.Upstream, options.Onto} {
		if rev.Name != "" {
			commit, err := f.gitCommitID(ctx, rev.Name)
			if err != nil || commit != rev.Commit {
				return ErrGitRefChanged
			}
		}
	}
	branch := options.Branch
	if branch.Name != "" {
		if branch.Kind != GitLocalBranch || !ValidGitBranchName(branch.Name) || branch.FullName != "refs/heads/"+branch.Name {
			return fs.ErrInvalid
		}
		if err := f.checkGitRef(ctx, branch); err != nil {
			return err
		}
	}
	args := []string{"rebase", "--no-autostash"}
	for _, flag := range []struct {
		value GitRebaseFlags
		name  string
	}{{GitRebaseMerges, "--rebase-merges"}, {GitRebaseKeepEmpty, "--keep-empty"}, {GitRebaseUpdateRefs, "--update-refs"},
		{GitRebaseAutosquash, "--autosquash"}, {GitRebaseNoAutosquash, "--no-autosquash"}} {
		if options.Flags&flag.value != 0 {
			args = append(args, flag.name)
		}
	}
	if options.Onto.Name != "" {
		args = append(args, "--onto", options.Onto.Commit)
	}
	if options.Root {
		args = append(args, "--root")
	} else {
		args = append(args, options.Upstream.Commit)
	}
	if branch.Name != "" {
		args = append(args, branch.Name)
	}
	return f.runGitRebase(ctx, args, []string{"GIT_EDITOR=true", "GIT_SEQUENCE_EDITOR=true"})
}

func (f *Folder) runGitRebase(ctx context.Context, args, env []string) error {
	err := f.withGitUpdateStash(ctx, "Rebase", func() error {
		_, err := f.gitWithEnvironment(ctx, "", env, args...)
		return f.gitRebaseOutcome(ctx, err)
	})
	var saved *GitUpdateStashError
	var conflict *GitOperationConflictError
	if errors.As(err, &saved) && errors.As(saved.Cause, &conflict) {
		if recordErr := f.recordRebaseStash(ctx, saved.Stash); recordErr != nil {
			return errors.Join(err, recordErr)
		}
	}
	f.cleanupGitInteractiveRebaseMessages(ctx)
	return err
}

func (f *Folder) gitRebaseOutcome(ctx context.Context, cause error) error {
	outcome := f.gitConflictOutcome(ctx, cause)
	if state, err := f.readGitConflictContext(ctx); err == nil && state.Operation == "rebase" {
		var conflict *GitOperationConflictError
		if !errors.As(outcome, &conflict) {
			if outcome == nil {
				outcome = ErrGitInteractiveRebaseStopped
			}
			outcome = &GitOperationConflictError{Cause: outcome}
		}
	}
	return outcome
}
