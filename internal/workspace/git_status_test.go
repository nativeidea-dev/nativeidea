package workspace

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

func TestGitStatusIncludesIgnoredFilesAndDirectories(t *testing.T) {
	root := t.TempDir()
	ctx := t.Context()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", append([]string{"--literal-pathspecs"}, args...)...)
		cmd.Dir, cmd.Env = root, gitEnvironment()
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(rel, content string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	git("init", "-q", "-b", "main")
	git("config", "user.name", "Fixture")
	git("config", "user.email", "fixture@example.test")
	git("config", "commit.gpgsign", "false")

	write(".gitignore", "dist/\nbuild/\n*.log\n")
	write("main.go", "package main\n")
	write("pkg/api/handler.go", "package api\n")
	write("pkg/clean/util.go", "package clean\n")
	git("add", ".")
	git("commit", "-qm", "Initial commit")

	// Modified tracked file, staged added file, untracked file, ignored dir, ignored files.
	write("pkg/api/handler.go", "package api\n// modified\n")
	write("pkg/added/service.go", "package added\n")
	git("add", "pkg/added/service.go")
	write("scratch/notes.txt", "untracked\n")
	write("dist/bundle.js", "console.log('ignored')\n")
	write("dist/assets/logo.svg", "<svg/>\n")
	write("debug.log", "ignored log\n")
	write("pkg/clean/trace.log", "ignored nested log\n")

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}

	check := func(mode string) {
		t.Helper()
		status, err := folder.GitStatus(ctx)
		if err != nil {
			t.Fatalf("%s: GitStatus: %v", mode, err)
		}
		var changePaths []string
		for _, c := range status.Changes {
			changePaths = append(changePaths, c.Path)
			if c.Index == '!' || c.Worktree == '!' {
				t.Fatalf("%s: ignored entry leaked into Changes: %+v", mode, c)
			}
		}
		for _, want := range []string{"pkg/api/handler.go", "pkg/added/service.go", "scratch/notes.txt"} {
			if !slices.Contains(changePaths, want) {
				t.Fatalf("%s: Changes %v missing %q", mode, changePaths, want)
			}
		}
		for _, wantIgnored := range []string{"dist/", "debug.log", "pkg/clean/trace.log"} {
			if !slices.Contains(status.Ignored, wantIgnored) {
				t.Fatalf("%s: Ignored %v missing %q", mode, status.Ignored, wantIgnored)
			}
		}
	}

	check("trusted")
	folder.SetRestricted(true)
	check("restricted")
}
