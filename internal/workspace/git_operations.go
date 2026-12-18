package workspace

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
)

var ErrGitOperationInProgress = errors.New("a Git operation is already in progress")
var ErrGitMergeMainline = errors.New("merge commits require a mainline parent")
var ErrGitHeadChanged = errors.New("the current Git revision changed")

type GitOperationConflictError struct{ Cause error }

func (e *GitOperationConflictError) Error() string { return e.Cause.Error() }
func (e *GitOperationConflictError) Unwrap() error { return e.Cause }

type GitCommitOperation uint8

const (
	GitCherryPick GitCommitOperation = iota
	GitRevertCommit
)

type GitResetMode string

const (
	GitResetSoft  GitResetMode = "soft"
	GitResetMixed GitResetMode = "mixed"
	GitResetHard  GitResetMode = "hard"
	GitResetKeep  GitResetMode = "keep"
)

func (f *Folder) GitReset(ctx context.Context, reviewed GitConflictContext, revision string, mode GitResetMode) error {
	switch mode {
	case GitResetSoft, GitResetMixed, GitResetHard, GitResetKeep:
	default:
		return fs.ErrInvalid
	}
	if revision = strings.TrimSpace(revision); revision == "" {
		return fs.ErrInvalid
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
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
	if current.head != reviewed.head || current.Yours != reviewed.Yours {
		return ErrGitHeadChanged
	}
	unmerged, err := f.gitConflictFiles(ctx, "--unmerged")
	if err != nil {
		return err
	}
	if current.InProgress() || len(unmerged) != 0 {
		return ErrGitOperationInProgress
	}
	target, err := f.gitCommitID(ctx, revision)
	if err != nil {
		return err
	}
	if !fullGitHash(target) {
		return fs.ErrInvalid
	}
	_, err = f.git(ctx, "", "reset", "--"+string(mode), "--no-recurse-submodules", target, "--")
	return err
}

func (f *Folder) GitApplyCommits(ctx context.Context, from GitHead, commits []string, operation GitCommitOperation) (int, error) {
	if len(commits) == 0 || slices.ContainsFunc(commits, func(commit string) bool { return !fullGitHash(commit) }) {
		return 0, fs.ErrInvalid
	}
	var command string
	switch operation {
	case GitCherryPick:
		command = "cherry-pick"
	case GitRevertCommit:
		command = "revert"
	default:
		return 0, fs.ErrInvalid
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	ctx = f.GitOperationContext(ctx)
	if err := f.RequireTrust(); err != nil {
		return 0, err
	}
	head, err := f.GitHead(ctx)
	if err != nil {
		return 0, err
	}
	if head != from {
		return 0, ErrGitRefChanged
	}
	state, err := f.readGitConflictContext(ctx)
	if err != nil {
		return 0, err
	}
	unmerged, err := f.gitConflictFiles(ctx, "--unmerged")
	if err != nil {
		return 0, err
	}
	if state.InProgress() || len(unmerged) != 0 {
		return 0, ErrGitOperationInProgress
	}
	parents, err := f.git(ctx, "", append([]string{"rev-list", "--no-walk=unsorted", "--parents", "--end-of-options"}, commits...)...)
	if err != nil {
		return 0, err
	}
	for line := range strings.SplitSeq(parents, "\n") {
		if len(strings.Fields(line)) > 2 {
			return 0, ErrGitMergeMainline
		}
	}
	args := append([]string{command, "--no-edit", "--"}, commits...)
	if operation == GitCherryPick {
		count, err := f.gitCherryPick(ctx, args)
		return count, f.gitConflictOutcome(ctx, err)
	}
	_, err = f.gitWithEnvironment(ctx, "", []string{"GIT_EDITOR=true"}, args...)
	return 0, f.gitConflictOutcome(ctx, err)
}

func (f *Folder) GitIntegrateBranch(ctx context.Context, from GitHead, target GitRef, rebase bool) error {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.RequireTrust(); err != nil {
		return err
	}
	head, err := f.GitHead(ctx)
	if err != nil {
		return err
	}
	if head != from {
		return ErrGitRefChanged
	}
	if err := f.checkGitRef(ctx, target); err != nil {
		return err
	}
	args := []string{"merge", "--no-edit", "--no-overwrite-ignore", "--no-autostash"}
	if rebase {
		args = []string{"rebase", "--no-autostash"}
	}
	_, err = f.gitWithEnvironment(ctx, "", []string{"GIT_EDITOR=true"}, append(args, "--", target.FullName)...)
	return f.gitConflictOutcome(ctx, err)
}

type GitOperationControl uint8

const (
	GitContinueOperation GitOperationControl = iota
	GitAbortOperation
	GitSkipOperation
)

func (f *Folder) GitControlOperation(ctx context.Context, reviewed GitConflictContext, control GitOperationControl) error {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	ctx = f.GitOperationContext(ctx)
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
	if current != reviewed || !current.InProgress() {
		return ErrGitConflictChanged
	}
	var flag string
	switch control {
	case GitContinueOperation:
		flag = "--continue"
	case GitAbortOperation:
		flag = "--abort"
	case GitSkipOperation:
		if current.Operation == "merge" {
			return fs.ErrInvalid
		}
		flag = "--skip"
	default:
		return fs.ErrInvalid
	}
	var saved GitStash
	if current.Operation == "rebase" {
		saved = f.rebaseStash(ctx)
	}
	if current.Operation == "cherry-pick" && control != GitAbortOperation {
		_, err = f.gitCherryPick(ctx, []string{current.Operation, flag})
		return f.gitConflictOutcome(ctx, err)
	}
	environment := []string{"GIT_EDITOR=true"}
	if current.Operation == "rebase" && control == GitContinueOperation {
		gitDirectory, dirErr := f.git(ctx, "", "rev-parse", "--absolute-git-dir")
		if dirErr != nil {
			return dirErr
		}
		gitDirectory = strings.TrimSpace(gitDirectory)
		environment = []string{
			"NATIVEIDEA_GIT_DIR=" + filepath.ToSlash(gitDirectory),
			"NATIVEIDEA_REBASE_MESSAGES=" + filepath.ToSlash(filepath.Join(gitDirectory, gitInteractiveRebaseMessageDirectory)),
			"GIT_EDITOR=" + gitInteractiveRebaseEditor,
		}
	}
	_, err = f.gitWithEnvironment(ctx, "", environment, current.Operation, flag)
	if current.Operation == "rebase" && control == GitContinueOperation {
		err = f.gitRebaseOutcome(ctx, err)
	}
	if current.Operation == "rebase" {
		f.cleanupGitInteractiveRebaseMessages(ctx)
	}
	if err == nil && saved.Hash != "" {
		return f.restoreAfterRebase(ctx, saved)
	}
	if control == GitAbortOperation {
		return err
	}
	return f.gitConflictOutcome(ctx, err)
}

func (f *Folder) gitConflictOutcome(ctx context.Context, cause error) error {
	if cause == nil {
		return nil
	}
	files, err := f.gitConflictFiles(ctx, "--unmerged")
	if err == nil && len(files) > 0 {
		return &GitOperationConflictError{Cause: cause}
	}
	return cause
}
