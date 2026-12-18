package workspace

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"strings"
)

type GitCheckoutMode uint8

const (
	GitCheckoutNormal GitCheckoutMode = iota
	GitCheckoutSmart
	GitCheckoutForce
)

type GitLocalChangesProblem struct {
	Files       []string
	Changes     []GitChange
	Head        string
	fingerprint [32]byte
	cause       error
}

func (p *GitLocalChangesProblem) Error() string { return p.cause.Error() }
func (p *GitLocalChangesProblem) Unwrap() error { return p.cause }

type GitCheckoutRestoreError struct {
	Stash     string
	Switched  bool
	Conflicts bool
	Cause     error
}

func (e *GitCheckoutRestoreError) Error() string {
	return fmt.Sprintf("restore stash %s: %v", e.Stash, e.Cause)
}

func (e *GitCheckoutRestoreError) Unwrap() error { return e.Cause }

func (f *Folder) GitCheckoutReviewed(ctx context.Context, ref GitRef, mode GitCheckoutMode, review *GitLocalChangesProblem) error {
	if review == nil || (mode != GitCheckoutSmart && mode != GitCheckoutForce) {
		return fs.ErrInvalid
	}
	return f.checkoutGitRef(ctx, ref, mode, review)
}

func gitOverwrittenFiles(err error, operation string) []string {
	if err == nil {
		return nil
	}
	message := err.Error()
	if strings.Contains(message, "untracked working tree files would be overwritten") ||
		strings.Contains(message, "untracked working tree files would be removed") {
		return nil
	}
	_, report, ok := strings.Cut(message, "local changes to the following files would be overwritten by "+operation+":")
	if !ok {
		return nil
	}
	var files []string
	for _, line := range strings.Split(strings.TrimPrefix(report, "\n"), "\n") {
		path, listed := strings.CutPrefix(line, "\t")
		if !listed {
			break
		}
		if decoded, err := strconv.Unquote(path); err == nil {
			path = decoded
		}
		files = append(files, path)
	}
	slices.Sort(files)
	return slices.Compact(files)
}

func (f *Folder) reviewGitLocalChanges(ctx context.Context, files []string, cause error) (*GitLocalChangesProblem, error) {
	head, err := f.gitCommitID(ctx, "HEAD")
	if err != nil {
		return nil, err
	}
	status, err := f.GitStatus(ctx)
	if err != nil {
		return nil, err
	}
	changes := slices.DeleteFunc(status.Changes, GitChange.Untracked)
	sum := sha256.New()
	for _, rev := range [][]string{{head}, {"--cached", head}} {
		args := append([]string{"diff", "--binary", "--no-ext-diff", "--no-textconv"}, rev...)
		patch, err := f.git(ctx, "", append(args, "--")...)
		if err != nil {
			return nil, err
		}
		sum.Write([]byte(patch))
		sum.Write([]byte{0})
	}
	return &GitLocalChangesProblem{Head: head, Files: files, Changes: changes, cause: cause, fingerprint: [32]byte(sum.Sum(nil))}, nil
}

func (f *Folder) switchWithReview(ctx context.Context, args []string, mode GitCheckoutMode, reviewed *GitLocalChangesProblem) error {
	_, err := f.git(ctx, "", args...)
	files := gitOverwrittenFiles(err, "checkout")
	if len(files) == 0 {
		return err
	}
	problem, snapshotError := f.reviewGitLocalChanges(ctx, files, err)
	if snapshotError != nil {
		return errors.Join(err, snapshotError)
	}
	if reviewed == nil || problem.Head != reviewed.Head || problem.fingerprint != reviewed.fingerprint || !slices.Equal(problem.Files, reviewed.Files) {
		return problem
	}
	if mode == GitCheckoutForce {
		_, err = f.git(ctx, "", slices.Insert(slices.Clone(args), 1, "--discard-changes")...)
		return err
	}
	return f.smartCheckout(ctx, args)
}

func (f *Folder) smartCheckout(ctx context.Context, args []string) error {
	f.project.manualStash = nil
	saved, err := f.gitSaveChanges(ctx, "Smart Checkout")
	if err != nil {
		return err
	}
	if saved.Hash == "" {
		return ErrGitStashChanged
	}
	_, switchError := f.git(ctx, "", args...)
	if err := f.gitRestoreChanges(ctx, saved); err != nil {
		files, _ := f.gitConflictFiles(ctx, "--unmerged")
		return &GitCheckoutRestoreError{Stash: saved.Hash, Switched: switchError == nil, Conflicts: len(files) != 0,
			Cause: errors.Join(switchError, err)}
	}
	return switchError
}
