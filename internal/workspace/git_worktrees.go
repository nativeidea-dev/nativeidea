package workspace

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

var ErrGitWorktreeChanged = errors.New("the selected worktree is no longer available for this operation")

type GitWorktree struct {
	Path, Branch, Commit string
	Main, Current        bool
	Locked, Prunable     bool
}

// GitWorktreeSetupScript defines an optional executable and explicit argument vector
// to run in a newly created Git worktree directory.
type GitWorktreeSetupScript struct {
	Executable string
	Arguments  []string
}

func (s GitWorktreeSetupScript) Empty() bool {
	return strings.TrimSpace(s.Executable) == ""
}

func (s GitWorktreeSetupScript) Valid() bool {
	execPath := strings.TrimSpace(s.Executable)
	if execPath == "" || strings.ContainsAny(execPath, "\x00\r\n") {
		return false
	}
	for _, arg := range s.Arguments {
		if strings.ContainsRune(arg, 0) {
			return false
		}
	}
	return true
}

// GitWorktreeSetupResult captures the outcome of creating a worktree and optionally
// running a worktree setup script inside it.
type GitWorktreeSetupResult struct {
	WorktreePath string
	Ran          bool
	ExitCode     int
	Output       string
}

// GitWorktreeSetupError reports a setup script failure after worktree creation succeeded.
type GitWorktreeSetupError struct {
	Result GitWorktreeSetupResult
	Cause  error
}

func (e *GitWorktreeSetupError) Error() string {
	if e.Cause != nil {
		return e.Cause.Error()
	}
	return fmt.Sprintf("worktree setup script exited with code %d", e.Result.ExitCode)
}

func (e *GitWorktreeSetupError) Unwrap() error { return e.Cause }

func (f *Folder) GitWorktrees(ctx context.Context) ([]GitWorktree, error) {
	if err := f.checkGitRoot(ctx); err != nil {
		return nil, err
	}
	out, err := f.git(ctx, "", "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	var records []GitWorktree
	var entry GitWorktree
	for field := range strings.SplitSeq(out, "\x00") {
		key, value, _ := strings.Cut(field, " ")
		switch key {
		case "worktree":
			entry.Path = filepath.FromSlash(value)
		case "HEAD":
			entry.Commit = value
		case "branch":
			entry.Branch = strings.TrimPrefix(value, "refs/heads/")
		case "locked":
			entry.Locked = true
		case "prunable":
			entry.Prunable = true
		case "":
			if entry.Path != "" {
				entry.Main = len(records) == 0
				info, err := os.Stat(entry.Path)
				entry.Current = err == nil && os.SameFile(f.project.info, info)
				records = append(records, entry)
				entry = GitWorktree{}
			}
		}
	}
	return records, nil
}

func (f *Folder) GitAddWorktree(ctx context.Context, parent, name string, ref GitRef, branch string, detached bool) (string, error) {
	if err := f.RequireTrust(); err != nil {
		return "", err
	}
	if branch != "" && !ValidGitBranchName(branch) || detached && branch != "" ||
		branch == "" && !detached && (ref.Kind != GitLocalBranch || ref.FullName == "") {
		return "", fs.ErrInvalid
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.RequireTrust(); err != nil {
		return "", err
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return "", err
	}
	revision := "HEAD"
	if ref.FullName != "" {
		if err := f.checkGitRef(ctx, ref); err != nil {
			return "", err
		}
		revision = ref.Tip
	}
	args := []string{"worktree", "add"}
	switch {
	case detached:
		args = append(args, "--detach")
	case branch != "":
		args = append(args, "--no-track", "-b", branch)
	default:
		revision = ref.Name
	}
	return populateNewDirectory(ctx, parent, name, func(dir string) error {
		_, err := f.git(ctx, "", append(args, "--", dir, revision)...)
		return err
	})
}

// GitAddWorktreeWithSetup creates a new Git worktree and, when script is non-empty,
// executes it in the newly created worktree directory with explicit arguments after
// verifying project trust.
func (f *Folder) GitAddWorktreeWithSetup(ctx context.Context, parent, name string, ref GitRef, branch string, detached bool,
	script *GitWorktreeSetupScript) (GitWorktreeSetupResult, error) {
	if err := f.RequireTrust(); err != nil {
		return GitWorktreeSetupResult{}, err
	}
	if script != nil && !script.Empty() && !script.Valid() {
		return GitWorktreeSetupResult{}, fs.ErrInvalid
	}
	dir, err := f.GitAddWorktree(ctx, parent, name, ref, branch, detached)
	if err != nil {
		return GitWorktreeSetupResult{}, err
	}
	if script == nil || script.Empty() {
		return GitWorktreeSetupResult{WorktreePath: dir}, nil
	}
	return f.runWorktreeSetupScript(ctx, dir, *script)
}

// GitRunWorktreeSetup runs a setup script in an existing worktree directory belonging
// to this repository after verifying project trust.
func (f *Folder) GitRunWorktreeSetup(ctx context.Context, worktreePath string, script GitWorktreeSetupScript) (GitWorktreeSetupResult, error) {
	if err := f.RequireTrust(); err != nil {
		return GitWorktreeSetupResult{WorktreePath: worktreePath}, err
	}
	if !script.Valid() || strings.TrimSpace(worktreePath) == "" {
		return GitWorktreeSetupResult{WorktreePath: worktreePath}, fs.ErrInvalid
	}
	targetInfo, err := os.Stat(worktreePath)
	if err != nil || !targetInfo.IsDir() {
		return GitWorktreeSetupResult{WorktreePath: worktreePath}, ErrGitWorktreeChanged
	}
	entries, err := f.GitWorktrees(ctx)
	if err != nil {
		return GitWorktreeSetupResult{WorktreePath: worktreePath}, err
	}
	for _, entry := range entries {
		if entry.Prunable {
			continue
		}
		if info, err := os.Stat(entry.Path); err == nil && os.SameFile(info, targetInfo) {
			return f.runWorktreeSetupScript(ctx, entry.Path, script)
		}
	}
	return GitWorktreeSetupResult{WorktreePath: worktreePath}, ErrGitWorktreeChanged
}

const maxWorktreeSetupOutput = 64 * 1024

func resolveWorktreeSetupExecutable(executable, worktreeDir string) (string, error) {
	executable = strings.TrimSpace(executable)
	if executable == "" || strings.ContainsAny(executable, "\x00\r\n") {
		return "", fs.ErrInvalid
	}
	if filepath.IsAbs(executable) || filepath.Base(executable) == executable {
		return exec.LookPath(executable)
	}
	return exec.LookPath(filepath.Join(worktreeDir, executable))
}

func (f *Folder) runWorktreeSetupScript(ctx context.Context, worktreeDir string, script GitWorktreeSetupScript) (GitWorktreeSetupResult, error) {
	result := GitWorktreeSetupResult{WorktreePath: worktreeDir}
	if err := f.RequireTrust(); err != nil {
		return result, err
	}
	if !script.Valid() {
		return result, fs.ErrInvalid
	}
	resolved, err := resolveWorktreeSetupExecutable(script.Executable, worktreeDir)
	if err != nil {
		return result, &GitWorktreeSetupError{Result: result, Cause: err}
	}
	cmd := procutil.CommandContext(ctx, resolved, script.Arguments...)
	cmd.Dir = worktreeDir
	cmd.Env = gitEnvironment()
	cmd.WaitDelay = time.Second
	useProcessGroup(cmd)

	pipeReader, pipeWriter := io.Pipe()
	cmd.Stdout = pipeWriter
	cmd.Stderr = pipeWriter

	emitGitProgress(ctx, GitProgress{Operation: "worktree-setup", Stage: filepath.Base(resolved), Percent: -1})
	if err := cmd.Start(); err != nil {
		_ = pipeWriter.Close()
		_ = pipeReader.Close()
		return result, &GitWorktreeSetupError{Result: result, Cause: err}
	}
	result.Ran = true

	var output bytes.Buffer
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		scanner := bufio.NewScanner(pipeReader)
		scanner.Buffer(make([]byte, 4096), 64*1024)
		scanner.Split(scanProgressLines)
		for scanner.Scan() {
			line := strings.ToValidUTF8(scanner.Text(), "")
			if output.Len() < maxWorktreeSetupOutput {
				if output.Len() > 0 {
					output.WriteByte('\n')
				}
				remain := maxWorktreeSetupOutput - output.Len()
				if len(line) > remain {
					output.WriteString(line[:remain])
				} else {
					output.WriteString(line)
				}
			}
			if trimmed := strings.TrimSpace(line); trimmed != "" {
				emitGitProgress(ctx, GitProgress{Operation: "worktree-setup", Stage: trimmed, Percent: -1})
			}
		}
		_, _ = io.Copy(io.Discard, pipeReader)
	}()

	waitErr := cmd.Wait()
	_ = pipeWriter.Close()
	<-readDone
	_ = pipeReader.Close()

	result.Output = strings.TrimSpace(output.String())
	if waitErr != nil {
		if ctx.Err() != nil {
			result.ExitCode = -1
			logWorktreeSetupCommand(ctx, resolved, script.Arguments, result.Output, ctx.Err())
			return result, &GitWorktreeSetupError{Result: result, Cause: ctx.Err()}
		}
		var exit *exec.ExitError
		if errors.As(waitErr, &exit) {
			result.ExitCode = exit.ExitCode()
		} else {
			result.ExitCode = -1
		}
		logWorktreeSetupCommand(ctx, resolved, script.Arguments, result.Output, waitErr)
		return result, &GitWorktreeSetupError{Result: result, Cause: waitErr}
	}
	logWorktreeSetupCommand(ctx, resolved, script.Arguments, result.Output, nil)
	return result, nil
}

func logWorktreeSetupCommand(ctx context.Context, executable string, args []string, output string, err error) {
	log, active := ctx.Value(gitCommandLogKey{}).(func(GitCommandResult))
	if !active || log == nil {
		return
	}
	cmdText := renderTaskCommand(append([]string{executable}, args...))
	text := output
	if err != nil {
		if text != "" {
			text += "\n"
		}
		text += err.Error()
	}
	log(GitCommandResult{
		Time:    time.Now(),
		Command: cmdText,
		Output:  strings.TrimSpace(strings.ToValidUTF8(text[:min(len(text), 4096)], "")),
	})
}

func (f *Folder) GitLockWorktree(ctx context.Context, selected GitWorktree) error {
	command := "lock"
	if selected.Locked {
		command = "unlock"
	}
	return f.gitWorktreeAction(ctx, selected, command)
}

func (f *Folder) GitRemoveWorktree(ctx context.Context, selected GitWorktree) error {
	return f.gitWorktreeAction(ctx, selected, "remove")
}

func (f *Folder) gitWorktreeAction(ctx context.Context, selected GitWorktree, command string) error {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	entries, err := f.GitWorktrees(ctx)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Path != selected.Path {
			continue
		}
		if entry != selected || entry.Main || entry.Current || entry.Prunable || (command == "remove" && entry.Locked) {
			break
		}
		_, err := f.git(ctx, "", "worktree", command, "--", entry.Path)
		return err
	}
	return ErrGitWorktreeChanged
}
