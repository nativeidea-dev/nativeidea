package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
)

const gitRebaseStashFile = "nativeidea-stash.json"

// Git keeps this directory through each stop of the same rebase and removes
// it on completion or abort. A reopened project can finish restoring its stash.
func (f *Folder) gitRebaseStateDirectory(ctx context.Context) (*os.Root, error) {
	dir, err := f.git(ctx, "", "rev-parse", "--absolute-git-dir")
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(strings.TrimRight(dir, "\r\n"))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	state, err := root.OpenRoot("rebase-merge")
	if errors.Is(err, fs.ErrNotExist) {
		return root.OpenRoot("rebase-apply")
	}
	return state, err
}

func (f *Folder) recordRebaseStash(ctx context.Context, hash string) error {
	stashes, err := f.GitStashes(ctx)
	if err != nil {
		return err
	}
	for _, stash := range stashes {
		if stash.Hash != hash {
			continue
		}
		state, err := f.gitRebaseStateDirectory(ctx)
		if err != nil {
			return err
		}
		defer state.Close()
		file, err := state.OpenFile(gitRebaseStashFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		return errors.Join(json.NewEncoder(file).Encode(stash), file.Close())
	}
	return ErrGitStashChanged
}

func (f *Folder) rebaseStash(ctx context.Context) GitStash {
	state, err := f.gitRebaseStateDirectory(ctx)
	if err != nil {
		return GitStash{}
	}
	defer state.Close()
	file, _, err := openRegular(state, gitRebaseStashFile, os.O_RDONLY)
	if err != nil {
		return GitStash{}
	}
	defer file.Close()
	var record GitStash
	if json.NewDecoder(io.LimitReader(file, 4096)).Decode(&record) != nil || !fullGitHash(record.Hash) ||
		(!strings.Contains(record.Message, ": NativeIDEA Rebase ") &&
			!strings.Contains(record.Message, ": NativeIDEA Pull ") &&
			!strings.Contains(record.Message, ": NativeIDEA Update Project ")) {
		return GitStash{}
	}
	stashes, err := f.GitStashes(ctx)
	if err == nil {
		for _, stash := range stashes {
			if stash.Hash == record.Hash && stash.Message == record.Message {
				return stash
			}
		}
	}
	return GitStash{}
}

func (f *Folder) restoreAfterRebase(ctx context.Context, stash GitStash) error {
	current, err := f.readGitConflictContext(ctx)
	if err == nil && current.Operation == "rebase" {
		return nil
	}
	if err == nil {
		f.project.manualStash = nil
		err = f.gitRestoreChanges(ctx, stash)
	}
	if err != nil {
		files, _ := f.gitConflictFiles(ctx, "--unmerged")
		return &GitUpdateStashError{Stash: stash.Hash, Conflicts: len(files) > 0, Cause: err}
	}
	return nil
}
