package workspace

import (
	"context"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
)

// GitEntryChanges returns the unstaged additions or deletions caused by a workbench file operation.
func (f *Folder) GitEntryChanges(ctx context.Context, entry string, created bool) ([]GitChange, error) {
	entry = filepath.ToSlash(entry)
	if !validConflictPath(entry) {
		return nil, fs.ErrInvalid
	}
	status, err := f.GitStatus(ctx)
	if err != nil {
		return nil, err
	}
	var changes []GitChange
	for _, change := range status.Changes {
		if !validConflictPath(change.Path) {
			continue
		}
		if created && change.Path == entry && change.Untracked() ||
			!created && !change.Staged() && change.Worktree == 'D' &&
				(change.Path == entry || strings.HasPrefix(change.Path, entry+"/")) {
			changes = append(changes, change)
		}
	}
	return changes, nil
}

func (f *Folder) GitStageEntryChanges(ctx context.Context, entry string, created bool, reviewed []GitChange) error {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.RequireTrust(); err != nil {
		return err
	}
	current, err := f.GitEntryChanges(ctx, entry, created)
	if err != nil {
		return err
	}
	if len(current) == 0 || !slices.Equal(current, reviewed) {
		return ErrGitDiffChanged
	}
	paths := make([]string, 0, len(current))
	for _, change := range current {
		paths = append(paths, change.Path)
	}
	return f.gitCommitIndexPaths(ctx, nil, paths, "add", "-A")
}
