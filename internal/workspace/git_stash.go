package workspace

import (
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"strconv"
	"strings"
	"time"
)

var ErrGitStashChanged = errors.New("the selected stash changed")

type GitStash struct {
	Name, Hash, Message string
	Branch, Summary     string
	Date                time.Time
}

func parseGitStashMessage(message string) (branch, summary string) {
	raw := strings.TrimSpace(message)
	for _, prefix := range []string{"WIP on ", "On "} {
		if rest, ok := strings.CutPrefix(raw, prefix); ok {
			if b, s, found := strings.Cut(rest, ":"); found {
				return strings.TrimSpace(b), strings.TrimSpace(s)
			}
		}
	}
	return "", raw
}

type GitUnstashConflictError struct {
	Stash GitStash
	Cause error
}

func (e *GitUnstashConflictError) Error() string { return e.Cause.Error() }
func (e *GitUnstashConflictError) Unwrap() error { return e.Cause }

func (f *Folder) gitSaveChanges(ctx context.Context, operation string) (GitStash, error) {
	label := "NativeIDEA " + operation + " " + rand.Text()
	if _, err := f.git(ctx, "", "stash", "push", "--include-untracked", "--message", label); err != nil {
		return GitStash{}, err
	}
	stashes, err := f.GitStashes(ctx)
	for _, stash := range stashes {
		if strings.HasSuffix(stash.Message, ": "+label) {
			return stash, nil
		}
	}
	return GitStash{}, err
}

func (f *Folder) gitRestoreChanges(ctx context.Context, stash GitStash) error {
	if _, err := f.git(ctx, "", "stash", "apply", "--index", stash.Hash); err != nil {
		return err
	}
	stashes, err := f.GitStashes(ctx)
	if err != nil {
		return err
	}
	for _, entry := range stashes {
		if entry.Hash == stash.Hash && entry.Message == stash.Message {
			_, err := f.git(ctx, "", "stash", "drop", entry.Name)
			return err
		}
	}
	return nil
}

type GitStashAction int

const (
	GitStashApply GitStashAction = iota
	GitStashPop
	GitStashDrop
	GitStashBranch
)

func (f *Folder) GitStashes(ctx context.Context) ([]GitStash, error) {
	if err := f.checkGitRoot(ctx); err != nil {
		return nil, err
	}
	data, err := f.git(ctx, "", "stash", "list", "-z", "--format=%H%x00%at%x00%gs")
	if err != nil {
		return nil, err
	}
	fields := strings.Split(data, "\x00")
	var stashes []GitStash
	for i := 0; i+3 < len(fields); i += 3 {
		unix, _ := strconv.ParseInt(fields[i+1], 10, 64)
		var date time.Time
		if unix > 0 {
			date = time.Unix(unix, 0).UTC()
		}
		branch, summary := parseGitStashMessage(fields[i+2])
		stashes = append(stashes, GitStash{
			Name:    "stash@{" + strconv.Itoa(len(stashes)) + "}",
			Hash:    fields[i],
			Message: fields[i+2],
			Branch:  branch,
			Summary: summary,
			Date:    date,
		})
	}
	return stashes, nil
}

func (f *Folder) GitStashFiles(ctx context.Context, stash GitStash) ([]GitChange, error) {
	if !fullGitHash(stash.Hash) {
		return nil, fs.ErrInvalid
	}
	ctx = f.GitOperationContext(ctx)
	if err := f.checkGitRoot(ctx); err != nil {
		return nil, err
	}
	parentsRaw, err := f.git(ctx, "", "show", "--no-patch", "--format=%P", stash.Hash, "--")
	if err != nil {
		return nil, err
	}
	parents := strings.Fields(parentsRaw)
	if len(parents) < 2 || !fullGitHash(parents[0]) {
		return nil, ErrGitStashChanged
	}
	trackedRaw, err := f.git(ctx, "", "diff-tree", "-r", "--name-status", "-z", "--find-renames", parents[0], stash.Hash, "--")
	if err != nil {
		return nil, err
	}
	changes := parseGitNameStatus(trackedRaw)
	if len(parents) >= 3 && fullGitHash(parents[2]) {
		untrackedRaw, err := f.git(ctx, "", "ls-tree", "-r", "--name-only", "-z", parents[2])
		if err != nil {
			return nil, err
		}
		for p := range strings.SplitSeq(untrackedRaw, "\x00") {
			if p != "" {
				changes = append(changes, GitChange{Path: p, Index: '?', Worktree: '?'})
			}
		}
	}
	return changes, nil
}

func (f *Folder) GitClearStashes(ctx context.Context) error {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.RequireTrust(); err != nil {
		return err
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return err
	}
	_, err := f.git(ctx, "", "stash", "clear")
	return err
}

func (f *Folder) GitStashDiff(ctx context.Context, stash GitStash) (string, error) {
	if !fullGitHash(stash.Hash) {
		return "", fs.ErrInvalid
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return "", err
	}
	return f.git(ctx, "", "stash", "show", "--patch", "--include-untracked", "--no-ext-diff", "--no-textconv", stash.Hash)
}

func (f *Folder) GitPushStash(ctx context.Context, message string, keepIndex, includeUntracked bool) error {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.RequireTrust(); err != nil {
		return err
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return err
	}
	args := []string{"stash", "push"}
	if message != "" {
		args = append(args, "--message", message)
	}
	if keepIndex {
		args = append(args, "--keep-index")
	}
	if includeUntracked {
		args = append(args, "--include-untracked")
	}
	_, err := f.git(ctx, "", args...)
	return err
}

func (f *Folder) GitUseStash(ctx context.Context, selected GitStash, action GitStashAction, restoreIndex bool, branch string) error {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.RequireTrust(); err != nil {
		return err
	}
	stashes, err := f.GitStashes(ctx)
	if err != nil {
		return err
	}
	var current GitStash
	for _, entry := range stashes {
		if entry.Name == selected.Name && entry.Hash == selected.Hash {
			current = entry
			break
		}
	}
	if current.Hash == "" {
		return ErrGitStashChanged
	}
	var args []string
	fresh := false
	switch action {
	case GitStashApply, GitStashPop:
		unmerged, err := f.gitConflictFiles(ctx, "--unmerged")
		if err != nil {
			return err
		}
		fresh = len(unmerged) == 0
		if fresh {
			f.project.manualStash = nil
		}
		verb, target := "apply", current.Hash
		if action == GitStashPop {
			verb, target = "pop", current.Name
		}
		args = []string{"stash", verb}
		if restoreIndex {
			args = append(args, "--index")
		}
		args = append(args, target)
	case GitStashDrop:
		args = []string{"stash", "drop", current.Name}
	case GitStashBranch:
		if !ValidGitBranchName(branch) {
			return fs.ErrInvalid
		}
		args = []string{"stash", "branch", branch, current.Name}
	default:
		return fs.ErrInvalid
	}
	_, err = f.git(ctx, "", args...)
	if err != nil && fresh {
		files, listErr := f.gitConflictFiles(ctx, "--unmerged")
		if listErr == nil && len(files) > 0 {
			head, headErr := f.gitCommitID(ctx, "HEAD")
			if headErr == nil {
				f.project.manualStash = &gitManualStash{head: head, files: files}
			}
			return &GitUnstashConflictError{Stash: current, Cause: err}
		}
	}
	return err
}
