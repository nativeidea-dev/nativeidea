package workspace

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func worktreeRepoFixture(t *testing.T) (*Folder, string, func(string, ...string) string) {
	t.Helper()
	ctx := t.Context()
	gitAt := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", append([]string{"--literal-pathspecs"}, args...)...)
		cmd.Dir, cmd.Env = dir, gitEnvironment()
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
		}
		return string(out)
	}
	root := t.TempDir()
	gitAt(root, "init", "-q", "-b", "main")
	gitAt(root, "config", "user.name", "Worktree Fixture")
	gitAt(root, "config", "user.email", "worktree@example.test")
	gitAt(root, "config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("worktree base\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitAt(root, "add", ".")
	gitAt(root, "commit", "-qm", "Initial")
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	return folder, root, gitAt
}

func TestGitWorktreeSetupScriptTrustedExecution(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture requires unix")
	}
	ctx := t.Context()
	folder, _, _ := worktreeRepoFixture(t)

	scriptDir := t.TempDir()
	scriptPath := filepath.Join(scriptDir, "setup-worktree.sh")
	scriptBody := "#!/bin/sh\n" +
		"set -eu\n" +
		"pwd > setup-cwd.txt\n" +
		": > setup-args.txt\n" +
		"for arg in \"$@\"; do\n" +
		"  printf '%s\\n' \"$arg\" >> setup-args.txt\n" +
		"done\n" +
		"echo \"setup ok\"\n"
	if err := os.WriteFile(scriptPath, []byte(scriptBody), 0700); err != nil {
		t.Fatal(err)
	}

	parent := t.TempDir()
	explicitArgs := []string{
		"--flag=two words",
		"semi;touch pwned.txt",
		"$HOME",
		"single 'quoted' value",
	}
	result, err := folder.GitAddWorktreeWithSetup(ctx, parent, "wt-trusted", GitRef{}, "wt/trusted", false, &GitWorktreeSetupScript{
		Executable: scriptPath,
		Arguments:  explicitArgs,
	})
	if err != nil {
		t.Fatalf("GitAddWorktreeWithSetup failed: %v", err)
	}
	if !result.Ran || result.ExitCode != 0 {
		t.Fatalf("result = %+v, want Ran=true ExitCode=0", result)
	}
	if !strings.Contains(result.Output, "setup ok") {
		t.Fatalf("result.Output = %q, want 'setup ok'", result.Output)
	}

	wantCwd, err := filepath.EvalSymlinks(result.WorktreePath)
	if err != nil {
		t.Fatal(err)
	}
	cwdBytes, err := os.ReadFile(filepath.Join(result.WorktreePath, "setup-cwd.txt"))
	if err != nil {
		t.Fatalf("missing setup-cwd.txt in new worktree: %v", err)
	}
	gotCwd, err := filepath.EvalSymlinks(strings.TrimSpace(string(cwdBytes)))
	if err != nil {
		t.Fatal(err)
	}
	if gotCwd != wantCwd {
		t.Fatalf("setup cwd = %q, want %q", gotCwd, wantCwd)
	}

	argsBytes, err := os.ReadFile(filepath.Join(result.WorktreePath, "setup-args.txt"))
	if err != nil {
		t.Fatalf("missing setup-args.txt in new worktree: %v", err)
	}
	gotArgs := strings.Split(strings.TrimSuffix(string(argsBytes), "\n"), "\n")
	if !slices.Equal(gotArgs, explicitArgs) {
		t.Fatalf("received args = %#v, want %#v", gotArgs, explicitArgs)
	}
	if _, err := os.Stat(filepath.Join(result.WorktreePath, "pwned.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("metacharacter argument was shell-evaluated: %v", err)
	}
}

func TestGitWorktreeSetupScriptUntrustedBlocked(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture requires unix")
	}
	ctx := t.Context()
	folder, _, _ := worktreeRepoFixture(t)

	markerDir := t.TempDir()
	markerFile := filepath.Join(markerDir, "ran.txt")
	scriptPath := filepath.Join(markerDir, "should-not-run.sh")
	if err := os.WriteFile(scriptPath, []byte("#!/bin/sh\necho ran > "+shellSingleQuote(markerFile)+"\n"), 0700); err != nil {
		t.Fatal(err)
	}

	// Create a valid worktree first while trusted, then switch to restricted mode to test both entry points.
	parent := t.TempDir()
	existingPath, err := folder.GitAddWorktree(ctx, parent, "wt-existing", GitRef{}, "wt/existing", false)
	if err != nil {
		t.Fatal(err)
	}

	folder.SetRestricted(true)

	// 1. GitAddWorktreeWithSetup must be strictly blocked in untrusted projects.
	if _, err := folder.GitAddWorktreeWithSetup(ctx, parent, "wt-blocked", GitRef{}, "wt/blocked", false, &GitWorktreeSetupScript{
		Executable: scriptPath,
		Arguments:  []string{"--init"},
	}); !errors.Is(err, ErrRestricted) {
		t.Fatalf("GitAddWorktreeWithSetup in restricted project = %v, want ErrRestricted", err)
	}
	if _, err := os.Stat(filepath.Join(parent, "wt-blocked")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("restricted worktree directory should not have been created: %v", err)
	}

	// 2. GitRunWorktreeSetup must also be strictly blocked in untrusted projects.
	if _, err := folder.GitRunWorktreeSetup(ctx, existingPath, GitWorktreeSetupScript{
		Executable: scriptPath,
		Arguments:  []string{"--init"},
	}); !errors.Is(err, ErrRestricted) {
		t.Fatalf("GitRunWorktreeSetup in restricted project = %v, want ErrRestricted", err)
	}

	if _, err := os.Stat(markerFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("setup script executed in untrusted project: %v", err)
	}
}

func TestGitWorktreeSetupScriptFailureAndCancel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture requires unix")
	}
	ctx := t.Context()
	folder, _, _ := worktreeRepoFixture(t)

	scriptDir := t.TempDir()
	failScript := filepath.Join(scriptDir, "fail.sh")
	if err := os.WriteFile(failScript, []byte("#!/bin/sh\necho 'missing tool' >&2\nexit 7\n"), 0700); err != nil {
		t.Fatal(err)
	}

	parent := t.TempDir()
	res, err := folder.GitAddWorktreeWithSetup(ctx, parent, "wt-fail", GitRef{}, "wt/fail", false, &GitWorktreeSetupScript{
		Executable: failScript,
		Arguments:  []string{"--check"},
	})
	var setupErr *GitWorktreeSetupError
	if !errors.As(err, &setupErr) {
		t.Fatalf("failing setup error = %v, want *GitWorktreeSetupError", err)
	}
	if setupErr.Result.ExitCode != 7 || !strings.Contains(setupErr.Result.Output, "missing tool") {
		t.Fatalf("setupErr.Result = %+v", setupErr.Result)
	}
	// The worktree itself must still exist and be registered cleanly.
	if _, statErr := os.Stat(filepath.Join(res.WorktreePath, "README.md")); statErr != nil {
		t.Fatalf("created worktree missing README.md after setup failure: %v", statErr)
	}
	list, err := folder.GitWorktrees(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, entry := range list {
		if entry.Branch == "wt/fail" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("worktree wt/fail not registered in GitWorktrees: %+v", list)
	}

	// Cancellation kills the setup process cleanly and keeps the worktree intact.
	started := filepath.Join(scriptDir, "slow-started")
	slowScript := filepath.Join(scriptDir, "slow.sh")
	if err := os.WriteFile(slowScript, []byte("#!/bin/sh\nprintf ok > "+shellSingleQuote(started)+"\nsleep 30\n"), 0700); err != nil {
		t.Fatal(err)
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := folder.GitRunWorktreeSetup(cancelCtx, res.WorktreePath, GitWorktreeSetupScript{Executable: slowScript})
		done <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for slow setup script to start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	select {
	case cancelErr := <-done:
		if !errors.Is(cancelErr, context.Canceled) {
			t.Fatalf("cancelled setup err = %v, want context.Canceled", cancelErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled worktree setup script did not exit promptly")
	}
}
