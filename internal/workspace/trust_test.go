package workspace

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRestrictedGitReadsWorkingTreeWithoutCleanFilters(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses the POSIX tr command")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip(err)
	}
	root := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = root
		cmd.Env = gitEnvironment()
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	git("config", "user.name", "Fixture")
	git("config", "user.email", "fixture@example.test")
	git("config", "filter.case.clean", "tr '[:lower:]' '[:upper:]'")
	write(".gitattributes", "note.txt filter=case\n")
	write("note.txt", "original\n")
	git("add", ".")
	git("commit", "-q", "-m", "Fixture")
	write("note.txt", "revised note\n")

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	change := GitChange{Path: "note.txt", Worktree: 'M', Index: ' '}
	patch, err := folder.GitDiff(t.Context(), change, false)
	if err != nil || !strings.Contains(patch, "+REVISED NOTE") {
		t.Fatalf("trusted Git diff = %q, %v", patch, err)
	}

	folder.SetRestricted(true)
	status, err := folder.GitStatus(t.Context())
	if err != nil || len(status.Changes) != 1 || status.Changes[0].Path != change.Path {
		t.Fatalf("restricted Git status = %+v, %v", status, err)
	}
	patch, err = folder.GitDiff(t.Context(), change, false)
	if err != nil || !strings.Contains(patch, "+revised note") {
		t.Fatalf("restricted Git diff = %q, %v", patch, err)
	}
	if err := folder.GitStage(t.Context(), change, false); !errors.Is(err, ErrRestricted) {
		t.Fatalf("staging inside a restricted project returned %v", err)
	}
	if err := folder.RunGo(t.Context(), GoTask{Kind: GoTest, Directory: "."}, nil); !errors.Is(err, ErrRestricted) {
		t.Fatalf("starting Go inside a restricted project returned %v", err)
	}
}
