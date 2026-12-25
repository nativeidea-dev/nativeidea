package workspace

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

// GitProgress reports incremental stage and percentage progress from a Git operation.
type GitProgress struct {
	Operation string
	Stage     string
	Percent   int // -1 when indeterminate, 0..100 when reported by Git.
}

type gitProgressKey struct{}

// WithGitProgress attaches a progress callback to ctx for streaming Git operations.
func WithGitProgress(ctx context.Context, report func(GitProgress)) context.Context {
	if report == nil {
		return ctx
	}
	return context.WithValue(ctx, gitProgressKey{}, report)
}

func emitGitProgress(ctx context.Context, progress GitProgress) {
	if report, ok := ctx.Value(gitProgressKey{}).(func(GitProgress)); ok && report != nil {
		report(progress)
	}
}

// GitRemoteRejectionKind classifies structured remote synchronization rejections.
type GitRemoteRejectionKind uint8

const (
	GitRejectUnknown GitRemoteRejectionKind = iota
	GitRejectNonFastForward
	GitRejectStaleLease
	GitRejectRemoteHook
	GitRejectMissingRef
	GitRejectRemoteUnreachable
	GitRejectDiverged
	GitRejectLocalChanges
)

// GitRemoteRejectionError describes a classified remote synchronization rejection.
type GitRemoteRejectionError struct {
	Operation string
	Kind      GitRemoteRejectionKind
	Remote    string
	Branch    string
	Detail    string
	Cause     error
}

func (e *GitRemoteRejectionError) Error() string {
	if e.Cause != nil {
		return e.Cause.Error()
	}
	return e.Detail
}

func (e *GitRemoteRejectionError) Unwrap() error { return e.Cause }

func classifyGitRemoteError(operation, remote, branch string, err error) error {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, ErrRestricted) || errors.Is(err, ErrGitRemoteChanged) ||
		errors.Is(err, ErrGitRefChanged) || errors.Is(err, ErrGitConflictChanged) {
		return err
	}
	var conflict *GitOperationConflictError
	var saved *GitUpdateStashError
	var existing *GitRemoteRejectionError
	if errors.As(err, &conflict) || errors.As(err, &saved) || errors.As(err, &existing) {
		return err
	}
	detail := strings.TrimSpace(err.Error())
	lower := strings.ToLower(detail)
	kind := GitRejectUnknown
	switch operation {
	case "push":
		switch {
		case strings.Contains(lower, "(stale info)") || strings.Contains(lower, "stale info"):
			kind = GitRejectStaleLease
		case strings.Contains(lower, "[remote rejected]") || strings.Contains(lower, "pre-receive hook declined") ||
			strings.Contains(lower, "update hook declined") || strings.Contains(lower, "protected branch"):
			kind = GitRejectRemoteHook
		case strings.Contains(lower, "(non-fast-forward)") || strings.Contains(lower, "(fetch first)") ||
			strings.Contains(lower, "non-fast-forward") || strings.Contains(lower, "fetch first") ||
			strings.Contains(lower, "tip of your current branch is behind") ||
			strings.Contains(lower, "remote contains work that you do"):
			kind = GitRejectNonFastForward
		case strings.Contains(lower, "does not appear to be a git repository") ||
			strings.Contains(lower, "could not read from remote repository") ||
			strings.Contains(lower, "repository not found") || strings.Contains(lower, "unable to access"):
			kind = GitRejectRemoteUnreachable
		}
	case "pull", "update", "fetch":
		switch {
		case strings.Contains(lower, "couldn't find remote ref") || strings.Contains(lower, "no such ref was fetched") ||
			strings.Contains(lower, "invalid refspec"):
			kind = GitRejectMissingRef
		case strings.Contains(lower, "not possible to fast-forward") ||
			strings.Contains(lower, "diverging branches can't be fast-forwarded") ||
			strings.Contains(lower, "need to specify how to reconcile divergent branches") ||
			strings.Contains(lower, "fatal: diverging branches"):
			kind = GitRejectDiverged
		case strings.Contains(lower, "would be overwritten by merge") ||
			strings.Contains(lower, "would be overwritten by checkout") ||
			strings.Contains(lower, "cannot pull with rebase: you have unstaged changes") ||
			strings.Contains(lower, "cannot pull with rebase: your index contains uncommitted changes") ||
			strings.Contains(lower, "local changes to the following files would be overwritten"):
			kind = GitRejectLocalChanges
		case strings.Contains(lower, "does not appear to be a git repository") ||
			strings.Contains(lower, "could not read from remote repository") ||
			strings.Contains(lower, "repository not found") || strings.Contains(lower, "unable to access"):
			kind = GitRejectRemoteUnreachable
		}
	}
	if kind == GitRejectUnknown {
		return err
	}
	return &GitRemoteRejectionError{
		Operation: operation,
		Kind:      kind,
		Remote:    remote,
		Branch:    branch,
		Detail:    detail,
		Cause:     err,
	}
}

func parseGitProgressLine(operation, line string) (GitProgress, bool) {
	line = strings.TrimSpace(strings.TrimPrefix(line, "remote:"))
	if line == "" {
		return GitProgress{}, false
	}
	percent := -1
	if idx := strings.IndexByte(line, '%'); idx > 0 {
		start := idx
		for start > 0 && line[start-1] >= '0' && line[start-1] <= '9' {
			start--
		}
		if start < idx {
			if value, err := strconv.Atoi(line[start:idx]); err == nil && value >= 0 && value <= 100 {
				percent = value
			}
		}
	}
	return GitProgress{Operation: operation, Stage: line, Percent: percent}, true
}

func scanProgressLines(data []byte, atEOF bool) (advance int, token []byte, err error) {
	if atEOF && len(data) == 0 {
		return 0, nil, nil
	}
	if i := bytes.IndexAny(data, "\r\n"); i >= 0 {
		return i + 1, data[:i], nil
	}
	if atEOF {
		return len(data), data, nil
	}
	return 0, nil, nil
}

const maxGitStreamBuffer = 256 * 1024

func (f *Folder) gitStreamProgress(ctx context.Context, operation string, environment, config []string, args ...string) (string, error) {
	command := args[0]
	dir, err := f.taskDirectory(".")
	if err != nil {
		return "", err
	}
	flags := []string{"--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "color.ui=false"}
	if command != "stash" {
		flags = append(flags, "--literal-pathspecs")
	}
	restricted := f.RequireTrust() != nil
	path := ""
	if !restricted {
		path = f.gitSettings(ctx).Executable
	}
	executable, err := gitExecutable(path, dir)
	if err != nil {
		return "", err
	}
	if restricted {
		args, err = restrictedGitArgs(ctx, executable, dir, args)
		if err != nil {
			return "", err
		}
	}
	for _, setting := range config {
		flags = append(flags, "-c", setting)
	}
	env := append([]string{"LC_ALL=C", "GIT_TERMINAL_PROMPT=0"}, environment...)
	if restricted {
		env = append(env, "GIT_NO_LAZY_FETCH=1")
	}
	cmd := procutil.CommandContext(ctx, executable, append(flags, args...)...)
	cmd.Env = gitEnvironmentWithOverrides(env)
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	useProcessGroup(cmd)

	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return "", err
	}
	emitGitProgress(ctx, GitProgress{Operation: operation, Percent: -1})
	if err := cmd.Start(); err != nil {
		return "", err
	}

	var stderr bytes.Buffer
	done := make(chan struct{})
	go func() {
		defer close(done)
		scanner := bufio.NewScanner(stderrPipe)
		scanner.Buffer(make([]byte, 4096), 64*1024)
		scanner.Split(scanProgressLines)
		for scanner.Scan() {
			text := strings.ToValidUTF8(scanner.Text(), "")
			if stderr.Len() < maxGitStreamBuffer {
				if stderr.Len() > 0 {
					stderr.WriteByte('\n')
				}
				remain := maxGitStreamBuffer - stderr.Len()
				if len(text) > remain {
					stderr.WriteString(text[:remain])
				} else {
					stderr.WriteString(text)
				}
			}
			if progress, ok := parseGitProgressLine(operation, text); ok {
				emitGitProgress(ctx, progress)
			}
		}
		_, _ = io.Copy(io.Discard, stderrPipe)
	}()

	<-done
	waitErr := cmd.Wait()
	out := stdout.String()
	detail := strings.TrimSpace(stderr.String())
	if waitErr != nil && ctx.Err() != nil {
		logGitCommand(ctx, command, out, ctx.Err())
		return out, ctx.Err()
	}
	var resultErr error
	if waitErr != nil {
		var exit *exec.ExitError
		if errors.As(waitErr, &exit) {
			if detail == "" {
				detail = strings.TrimSpace(out)
			}
			resultErr = fmt.Errorf("git %s: %s", command, detail)
		} else {
			resultErr = waitErr
		}
	}
	logGitCommand(ctx, command, out+"\n"+detail, resultErr)
	return out, resultErr
}
