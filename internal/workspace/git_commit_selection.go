package workspace

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

var ErrGitCommitIndexUpdate = errors.New("the commit was created but the original index could not be updated")

type GitCommitFile struct {
	Change      GitChange
	WorkingTree bool
}

// GitCommitSelection commits the chosen versions of the files. Its result reports
// whether Git created the commit, even if updating the original index failed.
func (f *Folder) GitCommitSelection(ctx context.Context, reviewed GitStatus, files []GitCommitFile, message string) (bool, error) {
	return f.gitCommitSelection(ctx, reviewed, files, message, gitCommitWriteOptions{}, nil, nil)
}

func (f *Folder) gitCommitSelection(ctx context.Context, reviewed GitStatus, files []GitCommitFile, message string, opts gitCommitWriteOptions, check gitCommitGate, committed func(context.Context)) (bool, error) {
	if strings.TrimSpace(message) == "" || (len(files) == 0 && !opts.amend) {
		return false, fs.ErrInvalid
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.RequireTrust(); err != nil {
		return false, err
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return false, err
	}
	index, err := f.git(ctx, "", "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return false, err
	}
	index = strings.TrimRight(index, "\r\n")
	lockPath := index + ".lock"
	lock, err := os.OpenFile(lockPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0666)
	if err != nil {
		return false, err
	}
	defer os.Remove(lockPath)
	if err := lock.Close(); err != nil {
		return false, err
	}
	current, err := f.GitStatus(ctx)
	if err != nil {
		return false, err
	}
	if current.Branch != reviewed.Branch || current.Index != reviewed.Index {
		return false, ErrGitIndexChanged
	}
	if slices.ContainsFunc(current.Changes, GitChange.Conflicted) {
		return false, ErrGitOperationInProgress
	}
	operation, err := f.readGitConflictContext(ctx)
	if err != nil {
		return false, err
	}
	if operation.InProgress() {
		return false, ErrGitOperationInProgress
	}
	stage, exclude, err := gitCommitPaths(current.Changes, files)
	if err != nil {
		return false, err
	}
	dir, err := os.MkdirTemp(filepath.Dir(index), "nativeidea-commit-")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(dir)
	original, err := os.ReadFile(index)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	var modified time.Time
	if original != nil {
		info, err := os.Stat(index)
		if err != nil {
			return false, err
		}
		modified = info.ModTime()
	}
	selected := filepath.Join(dir, "selected")
	if err := copyGitCommitIndex(selected, original, modified); err != nil {
		return false, err
	}
	next := filepath.Join(dir, "next")
	if len(stage) > 0 {
		if err := copyGitCommitIndex(next, original, modified); err != nil {
			return false, err
		}
	}
	environment := []string{"GIT_INDEX_FILE=" + selected}
	if len(exclude) > 0 {
		base := operation.head
		if base == "" {
			base, err = f.git(ctx, "", "hash-object", "-t", "tree", "-w", "--stdin")
			if err != nil {
				return false, err
			}
			base = strings.TrimSpace(base)
		}
		if err := f.gitCommitIndexPaths(ctx, environment, exclude, "reset", "-q", base); err != nil {
			return false, err
		}
	}
	if len(stage) > 0 {
		if err := f.gitCommitIndexPaths(ctx, environment, stage, "add", "-A"); err != nil {
			return false, err
		}
	}
	if check != nil {
		if proceed, err := check(ctx, environment, operation); err != nil || !proceed {
			return false, err
		}
	}
	if latest, err := f.readGitConflictContext(ctx); err != nil || latest != operation {
		return false, errors.Join(ErrGitRefChanged, err)
	}
	if err := f.writeGitCommit(ctx, message, environment, opts); err != nil {
		return false, err
	}
	if committed != nil {
		committed(ctx)
	}
	if len(stage) == 0 {
		return true, nil
	}
	// Finish publishing the index even if the workbench closes after Git
	// commits. The real index lock excludes concurrent staging operations.
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	head, err := f.gitCommitID(finish, "HEAD")
	if err == nil {
		err = f.gitCommitIndexPaths(finish, []string{"GIT_INDEX_FILE=" + next}, stage, "reset", "-q", head)
	}
	if err == nil {
		err = os.Rename(next, index)
	}
	if err != nil {
		return true, errors.Join(ErrGitCommitIndexUpdate, err)
	}
	return true, nil
}

func copyGitCommitIndex(path string, index []byte, modified time.Time) error {
	if index == nil {
		return nil // Git creates the index for an unborn branch on its first write.
	}
	if err := os.WriteFile(path, index, 0666); err != nil {
		return err
	}
	// Git checks the content of same-timestamp entries against the index mtime.
	// Preserve it so copying the index cannot make a racy entry look clean.
	return os.Chtimes(path, modified, modified)
}

func gitCommitPaths(changes []GitChange, files []GitCommitFile) (stage, exclude []string, err error) {
	chosen := make(map[string]GitCommitFile, len(files))
	for _, file := range files {
		chosen[file.Change.Path] = file
	}
	if len(chosen) != len(files) {
		return nil, nil, fs.ErrInvalid
	}
	for _, change := range changes {
		file, included := chosen[change.Path]
		if included {
			delete(chosen, change.Path)
			if file.Change != change || !validConflictPath(change.Path) || (!file.WorkingTree && !change.Staged()) {
				return nil, nil, ErrGitDiffChanged
			}
			if file.WorkingTree && (!change.Staged() || change.Modified()) {
				stage = append(stage, change.Path)
				if change.Worktree == 'R' && validConflictPath(change.Original) {
					stage = append(stage, change.Original)
				}
			}
		} else if change.Staged() {
			exclude = append(exclude, change.Path)
			if change.Index == 'R' && validConflictPath(change.Original) {
				exclude = append(exclude, change.Original)
			}
		}
	}
	if len(chosen) > 0 {
		return nil, nil, ErrGitDiffChanged
	}
	return stage, exclude, nil
}

func (f *Folder) gitCommitIndexPaths(ctx context.Context, environment, paths []string, args ...string) error {
	_, err := f.gitWithEnvironment(ctx, strings.Join(paths, "\x00")+"\x00", environment,
		append(args, "--pathspec-from-file=-", "--pathspec-file-nul")...)
	return err
}
