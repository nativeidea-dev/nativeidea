package workspace

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestGitCommitSelectionPreservesStagedVersions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the failing hook fixture uses a POSIX shell")
	}
	root := t.TempDir()
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", append([]string{"--literal-pathspecs"}, args...)...)
		cmd.Dir, cmd.Env = root, gitEnvironment()
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	write := func(path, value string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, path), []byte(value), mode); err != nil {
			t.Fatal(err)
		}
	}
	status := func() GitStatus {
		t.Helper()
		result, err := folder.GitStatus(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	file := func(status GitStatus, path string, workingTree bool) GitCommitFile {
		t.Helper()
		i := slices.IndexFunc(status.Changes, func(change GitChange) bool { return change.Path == path })
		if i < 0 {
			t.Fatalf("%q missing from Git status", path)
		}
		return GitCommitFile{Change: status.Changes[i], WorkingTree: workingTree}
	}
	git("init", "-q", "-b", "main")
	git("config", "user.name", "Fixture")
	git("config", "user.email", "fixture@example.test")
	git("config", "commit.gpgsign", "false")
	git("config", "core.hooksPath", ".git/hooks")
	git("config", "core.splitIndex", "true")
	write("a.txt", "A initial\n", 0600)
	write("b.txt", "B staged before the first commit\n", 0600)
	git("add", "--", "b.txt")
	first := status()
	if created, err := folder.GitCommitSelection(ctx, first, []GitCommitFile{file(first, "a.txt", true)}, "First commit"); !created || err != nil {
		t.Fatalf("selected first commit: %t, %v", created, err)
	}
	if got := git("ls-tree", "--name-only", "HEAD"); got != "a.txt\n" {
		t.Fatalf("first commit paths = %q", got)
	}
	if got := git("show", ":b.txt"); got != "B staged before the first commit\n" {
		t.Fatalf("excluded addition = %q", got)
	}

	const fresh = ":new file\n.txt"
	write("a.txt", "A staged\n", 0600)
	git("add", "--", "a.txt")
	write("a.txt", "A working tree\n", 0600)
	write(fresh, "literal path\n", 0600)
	const hook = ".git/hooks/pre-commit"
	write(hook, "#!/bin/sh\nexit 17\n", 0700)
	review := status()
	files := []GitCommitFile{file(review, "a.txt", false), file(review, fresh, true)}
	index := func() []byte {
		t.Helper()
		contents, err := os.ReadFile(filepath.Join(root, ".git", "index"))
		if err != nil {
			t.Fatal(err)
		}
		return contents
	}
	before, head := index(), git("rev-parse", "HEAD")
	if created, err := folder.GitCommitSelection(ctx, review, files, "Selected changes"); created || err == nil {
		t.Fatalf("commit with a failing hook: %t, %v", created, err)
	}
	if !bytes.Equal(before, index()) || git("rev-parse", "HEAD") != head {
		t.Fatal("a failed commit changed the real index or HEAD")
	}
	if err := os.Remove(filepath.Join(root, hook)); err != nil {
		t.Fatal(err)
	}
	if created, err := folder.GitCommitSelection(ctx, review, files, "Selected changes"); !created || err != nil {
		t.Fatalf("retrying the selected commit: %t, %v", created, err)
	}
	if a, b, c := git("show", "HEAD:a.txt"), git("show", ":b.txt"), git("show", "HEAD:"+fresh); a != "A staged\n" || b != "B staged before the first commit\n" || c != "literal path\n" {
		t.Fatalf("selected and excluded contents = %q, %q, %q", a, b, c)
	}
	if got := git("status", "--short"); got != " M a.txt\nA  b.txt\n" {
		t.Fatalf("status after selected commit = %q", got)
	}
}
