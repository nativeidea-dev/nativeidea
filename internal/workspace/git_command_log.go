package workspace

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"time"
)

type GitCommandResult struct {
	Time            time.Time
	Command, Output string
}

type gitCommandLogKey struct{}

func WithGitCommandLog(ctx context.Context, log func(GitCommandResult)) context.Context {
	return context.WithValue(ctx, gitCommandLogKey{}, log)
}

func logGitCommand(ctx context.Context, command, stdout string, err error) {
	log, active := ctx.Value(gitCommandLogKey{}).(func(GitCommandResult))
	if !active {
		return
	}
	switch command {
	case "add", "apply", "branch", "checkout", "cherry-pick", "commit", "fetch", "merge", "pull", "push", "rebase", "reset", "restore",
		"revert", "rm", "stash", "switch", "tag", "update-ref", "worktree":
	default:
		return
	}
	record := GitCommandResult{Time: time.Now(), Command: "git " + command}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			stdout += "\n" + string(exit.Stderr)
		} else {
			stdout += "\n" + err.Error()
		}
	}
	record.Output = strings.TrimSpace(strings.ToValidUTF8(stdout[:min(len(stdout), 4096)], "�"))
	log(record)
}
