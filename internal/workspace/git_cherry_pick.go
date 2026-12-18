package workspace

import (
	"context"
	"errors"
	"io/fs"
	"strings"
)

func (f *Folder) gitCherryPick(ctx context.Context, args []string) (int, error) {
	env := []string{"GIT_EDITOR=true", "LC_ALL=C"}
	out, err := f.gitWithEnvironment(ctx, "", env, args...)
	empty := 0
	for err != nil && ctx.Err() == nil && strings.Contains(err.Error()+"\n"+out, "previous cherry-pick is now empty") {
		state, readErr := f.readGitConflictContext(ctx)
		if readErr != nil || state.Operation != "cherry-pick" || !fullGitHash(state.Commit) {
			return empty, errors.Join(err, readErr)
		}
		index, readErr := f.gitIndexSnapshot(ctx)
		if readErr != nil || index != "" {
			return empty, errors.Join(err, readErr)
		}
		if !f.gitSettings(ctx).CreateEmptyCherryPick {
			empty++
			out, err = f.gitWithEnvironment(ctx, "", env, "cherry-pick", "--skip")
			continue
		}
		_, err = f.gitWithEnvironment(ctx, "", env, "commit", "--allow-empty", "--no-edit")
		if err != nil {
			return empty, err
		}
		empty++
		dir, err := f.openGitDirectory(ctx)
		if err != nil {
			return empty, err
		}
		todo, err := dir.Lstat("sequencer/todo")
		dir.Close()
		if errors.Is(err, fs.ErrNotExist) {
			return empty, nil
		}
		if err != nil {
			return empty, err
		}
		if !todo.Mode().IsRegular() {
			return empty, fs.ErrInvalid
		}
		out, err = f.gitWithEnvironment(ctx, "", env, "cherry-pick", "--continue")
	}
	return empty, err
}
