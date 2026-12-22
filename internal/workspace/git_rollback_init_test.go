package workspace

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func runGitFixtureCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"--literal-pathspecs"}, args...)...)
	cmd.Dir, cmd.Env = dir, gitEnvironment()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func initGitTestRepo(t *testing.T, dir string) {
	t.Helper()
	runGitFixtureCmd(t, dir, "init", "-q", "-b", "main")
	runGitFixtureCmd(t, dir, "config", "user.name", "Fixture")
	runGitFixtureCmd(t, dir, "config", "user.email", "fixture@example.test")
	runGitFixtureCmd(t, dir, "config", "commit.gpgsign", "false")
}

func writeGitFixtureFile(t *testing.T, root, rel, content string) string {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return full
}

func TestGitRollbackChangesSymlinkEscapeRejected(t *testing.T) {
	outside := t.TempDir()
	outsideSecret := writeGitFixtureFile(t, outside, "secret.txt", "do not delete\n")
	outsideDirect := writeGitFixtureFile(t, outside, "direct.txt", "keep direct\n")

	repo := t.TempDir()
	initGitTestRepo(t, repo)
	writeGitFixtureFile(t, repo, "tracked.txt", "v1\n")
	runGitFixtureCmd(t, repo, "add", "tracked.txt")
	runGitFixtureCmd(t, repo, "commit", "-qm", "Initial")

	if err := os.Symlink(outside, filepath.Join(repo, "escape_dir")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := os.Symlink(outsideDirect, filepath.Join(repo, "link.txt")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}

	folder, err := OpenFolder(repo)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()

	// Attempting to delete a path traversing a symlinked ancestor MUST fail and leave external file intact.
	err = folder.GitRollbackChanges(ctx, []GitChange{{Path: "escape_dir/secret.txt", Index: '?', Worktree: '?'}}, true)
	if !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("GitRollbackChanges through symlinked directory err = %v, want fs.ErrPermission", err)
	}
	gotSecret, err := os.ReadFile(outsideSecret)
	if err != nil || string(gotSecret) != "do not delete\n" {
		t.Fatalf("external file modified or deleted: content=%q err=%v", string(gotSecret), err)
	}

	// Unlinking a symlink target itself removes only the symlink, leaving the external target untouched.
	if err := folder.GitRollbackChanges(ctx, []GitChange{{Path: "link.txt", Index: '?', Worktree: '?'}}, true); err != nil {
		t.Fatalf("GitRollbackChanges on direct symlink: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(repo, "link.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected symlink link.txt to be unlinked, lstat err=%v", err)
	}
	gotDirect, err := os.ReadFile(outsideDirect)
	if err != nil || string(gotDirect) != "keep direct\n" {
		t.Fatalf("external target of unlinked symlink modified: content=%q err=%v", string(gotDirect), err)
	}
}

func TestGitRollbackChangesRenameAndCopySafety(t *testing.T) {
	t.Run("Copy_respects_deleteAdded_flag", func(t *testing.T) {
		repo := t.TempDir()
		initGitTestRepo(t, repo)
		writeGitFixtureFile(t, repo, "src.txt", "shared body line 1\nshared body line 2\n")
		runGitFixtureCmd(t, repo, "add", "src.txt")
		runGitFixtureCmd(t, repo, "commit", "-qm", "Initial")

		writeGitFixtureFile(t, repo, "copy.txt", "shared body line 1\nshared body line 2\n")
		runGitFixtureCmd(t, repo, "add", "copy.txt")

		folder, err := OpenFolder(repo)
		if err != nil {
			t.Fatal(err)
		}
		ctx := t.Context()

		copyChange := GitChange{Path: "copy.txt", Original: "src.txt", Index: 'C', Worktree: ' '}
		// deleteAdded=false: unstages copy.txt but keeps local copy on disk.
		if err := folder.GitRollbackChanges(ctx, []GitChange{copyChange}, false); err != nil {
			t.Fatalf("GitRollbackChanges(C, deleteAdded=false): %v", err)
		}
		if _, err := os.Stat(filepath.Join(repo, "copy.txt")); err != nil {
			t.Fatalf("expected copy.txt to remain when deleteAdded=false, err=%v", err)
		}
		if out := strings.TrimSpace(runGitFixtureCmd(t, repo, "status", "--porcelain", "--", "copy.txt")); out != "?? copy.txt" {
			t.Fatalf("expected copy.txt to be unstaged (??), got %q", out)
		}

		// Re-stage copy.txt and roll back with deleteAdded=true: deletes copy.txt, keeps src.txt.
		runGitFixtureCmd(t, repo, "add", "copy.txt")
		if err := folder.GitRollbackChanges(ctx, []GitChange{copyChange}, true); err != nil {
			t.Fatalf("GitRollbackChanges(C, deleteAdded=true): %v", err)
		}
		if _, err := os.Stat(filepath.Join(repo, "copy.txt")); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("expected copy.txt deleted when deleteAdded=true, err=%v", err)
		}
		gotSrc, err := os.ReadFile(filepath.Join(repo, "src.txt"))
		if err != nil || string(gotSrc) != "shared body line 1\nshared body line 2\n" {
			t.Fatalf("src.txt corrupted: %q (err=%v)", string(gotSrc), err)
		}
	})

	t.Run("Rename_overwriting_existing_HEAD_file_restores_both", func(t *testing.T) {
		repo := t.TempDir()
		initGitTestRepo(t, repo)
		writeGitFixtureFile(t, repo, "a.txt", "original A\n")
		writeGitFixtureFile(t, repo, "b.txt", "original B\n")
		runGitFixtureCmd(t, repo, "add", ".")
		runGitFixtureCmd(t, repo, "commit", "-qm", "Initial")

		runGitFixtureCmd(t, repo, "mv", "-f", "a.txt", "b.txt")

		folder, err := OpenFolder(repo)
		if err != nil {
			t.Fatal(err)
		}
		ctx := t.Context()

		renameChange := GitChange{Path: "b.txt", Original: "a.txt", Index: 'R', Worktree: ' '}
		if err := folder.GitRollbackChanges(ctx, []GitChange{renameChange}, true); err != nil {
			t.Fatalf("GitRollbackChanges(R onto HEAD file): %v", err)
		}
		gotA, err := os.ReadFile(filepath.Join(repo, "a.txt"))
		if err != nil || string(gotA) != "original A\n" {
			t.Fatalf("a.txt = %q (err=%v), want original A", string(gotA), err)
		}
		gotB, err := os.ReadFile(filepath.Join(repo, "b.txt"))
		if err != nil || string(gotB) != "original B\n" {
			t.Fatalf("b.txt = %q (err=%v), want original B", string(gotB), err)
		}
		if out := strings.TrimSpace(runGitFixtureCmd(t, repo, "status", "--porcelain")); out != "" {
			t.Fatalf("expected clean working tree, got %q", out)
		}
	})

	t.Run("Case_only_rename_preserves_file_on_case_insensitive_fs", func(t *testing.T) {
		repo := t.TempDir()
		initGitTestRepo(t, repo)
		writeGitFixtureFile(t, repo, "foo.txt", "important content\n")
		runGitFixtureCmd(t, repo, "add", "foo.txt")
		runGitFixtureCmd(t, repo, "commit", "-qm", "Initial")

		runGitFixtureCmd(t, repo, "mv", "foo.txt", "Foo.txt")

		folder, err := OpenFolder(repo)
		if err != nil {
			t.Fatal(err)
		}
		ctx := t.Context()

		status, err := folder.GitStatus(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var renameChange GitChange
		for _, ch := range status.Changes {
			if ch.Index == 'R' || ch.Path == "Foo.txt" {
				renameChange = ch
				break
			}
		}
		if renameChange.Path == "" {
			renameChange = GitChange{Path: "Foo.txt", Original: "foo.txt", Index: 'R', Worktree: ' '}
		}

		if err := folder.GitRollbackChanges(ctx, []GitChange{renameChange}, true); err != nil {
			t.Fatalf("GitRollbackChanges(case-only rename): %v", err)
		}
		got, err := os.ReadFile(filepath.Join(repo, "foo.txt"))
		if err != nil || string(got) != "important content\n" {
			t.Fatalf("foo.txt lost or corrupted after case-only rename rollback: %q (err=%v)", string(got), err)
		}
		if out := strings.TrimSpace(runGitFixtureCmd(t, repo, "status", "--porcelain")); out != "" {
			t.Fatalf("expected clean working tree after case-only rename rollback, got %q", out)
		}
	})
}

func TestGitAddToIgnoreConfinementAndSymlinkProtection(t *testing.T) {
	outside := t.TempDir()
	outsideIgnore := writeGitFixtureFile(t, outside, "ext-ignore", "untouched\n")
	outsideExclude := writeGitFixtureFile(t, outside, "ext-exclude", "untouched\n")

	repo := t.TempDir()
	initGitTestRepo(t, repo)
	writeGitFixtureFile(t, repo, "main.go", "package main\n")
	writeGitFixtureFile(t, repo, "build/out.bin", "bin\n")
	runGitFixtureCmd(t, repo, "add", "main.go")
	runGitFixtureCmd(t, repo, "commit", "-qm", "Initial")

	folder, err := OpenFolder(repo)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()

	// 1. Symlinked .gitignore must be rejected without modifying target.
	gitignorePath := filepath.Join(repo, ".gitignore")
	if err := os.Symlink(outsideIgnore, gitignorePath); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := folder.GitAddToIgnore(ctx, []string{"build"}, false); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("GitAddToIgnore(.gitignore symlink) err = %v, want fs.ErrPermission", err)
	}
	if got, _ := os.ReadFile(outsideIgnore); string(got) != "untouched\n" {
		t.Fatalf("external .gitignore target was overwritten: %q", string(got))
	}
	if err := os.Remove(gitignorePath); err != nil {
		t.Fatal(err)
	}

	// 2. Symlinked .git/info/exclude must be rejected without modifying target.
	excludePath := filepath.Join(repo, ".git", "info", "exclude")
	_ = os.Remove(excludePath)
	if err := os.Symlink(outsideExclude, excludePath); err != nil {
		t.Fatal(err)
	}
	if err := folder.GitAddToIgnore(ctx, []string{"build"}, true); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("GitAddToIgnore(.git/info/exclude symlink) err = %v, want fs.ErrPermission", err)
	}
	if got, _ := os.ReadFile(outsideExclude); string(got) != "untouched\n" {
		t.Fatalf("external exclude target was overwritten: %q", string(got))
	}
	if err := os.Remove(excludePath); err != nil {
		t.Fatal(err)
	}

	// 3. Symlinked .git/info directory must be rejected.
	infoDir := filepath.Join(repo, ".git", "info")
	if err := os.RemoveAll(infoDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, infoDir); err != nil {
		t.Fatal(err)
	}
	if err := folder.GitAddToIgnore(ctx, []string{"build"}, true); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("GitAddToIgnore(.git/info symlink) err = %v, want fs.ErrPermission", err)
	}
	if err := os.Remove(infoDir); err != nil {
		t.Fatal(err)
	}

	// 4. Regular writes append deduplicated entries with directory trailing slash.
	if err := folder.GitAddToIgnore(ctx, []string{"build", "scratch.tmp", "build"}, false); err != nil {
		t.Fatalf("GitAddToIgnore(.gitignore): %v", err)
	}
	if err := folder.GitAddToIgnore(ctx, []string{"build"}, false); err != nil {
		t.Fatalf("GitAddToIgnore(.gitignore repeat): %v", err)
	}
	gotGitignore, err := os.ReadFile(gitignorePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotGitignore) != "build/\nscratch.tmp\n" {
		t.Fatalf(".gitignore = %q, want %q", string(gotGitignore), "build/\nscratch.tmp\n")
	}

	if err := folder.GitAddToIgnore(ctx, []string{"build"}, true); err != nil {
		t.Fatalf("GitAddToIgnore(local exclude): %v", err)
	}
	gotExclude, err := os.ReadFile(excludePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(gotExclude), "build/\n") {
		t.Fatalf(".git/info/exclude = %q, want build/", string(gotExclude))
	}
}

func TestGitInitRefusesExistingGitAndInitializesFreshDir(t *testing.T) {
	dir := t.TempDir()
	folder, err := OpenFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()

	if err := folder.GitInit(ctx); err != nil {
		t.Fatalf("first GitInit: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		t.Fatalf("expected .git directory after GitInit: %v", err)
	}
	if err := folder.GitInit(ctx); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("second GitInit err = %v, want fs.ErrExist", err)
	}

	// Also refuse when .git is a regular file (e.g. linked worktree / submodule pointer).
	wtDir := t.TempDir()
	writeGitFixtureFile(t, wtDir, ".git", "gitdir: /nonexistent\n")
	wtFolder, err := OpenFolder(wtDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := wtFolder.GitInit(ctx); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("GitInit with .git file err = %v, want fs.ErrExist", err)
	}
}

func TestGitLineRangeLogValidationUnbornGrepAndRefs(t *testing.T) {
	repo := t.TempDir()
	initGitTestRepo(t, repo)
	folder, err := OpenFolder(repo)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()

	// Invalid paths and line ranges fail fast.
	for _, bad := range []string{"", "../outside.go", ".git/config", "/abs/file.go"} {
		if _, err := folder.GitLineRangeLog(ctx, bad, "", 1, 1, 10); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("GitLineRangeLog(%q) err = %v, want fs.ErrInvalid", bad, err)
		}
	}
	if _, err := folder.GitLineRangeLog(ctx, "main.go", "", 5, 2, 10); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("GitLineRangeLog(inverted range) err = %v, want fs.ErrInvalid", err)
	}

	// Unborn HEAD returns empty slice without error.
	writeGitFixtureFile(t, repo, "main.go", "package main\nfunc main() {}\n")
	unborn, err := folder.GitLineRangeLog(ctx, "main.go", "", 1, 2, 10)
	if err != nil || len(unborn) != 0 {
		t.Fatalf("GitLineRangeLog on unborn HEAD = (%v, %v), want (nil, nil)", unborn, err)
	}

	// Add two commits touching line 2 and a tag on HEAD.
	runGitFixtureCmd(t, repo, "add", "main.go")
	runGitFixtureCmd(t, repo, "commit", "-qm", "First alpha commit")
	writeGitFixtureFile(t, repo, "main.go", "package main\nfunc main() { println(2) }\n")
	runGitFixtureCmd(t, repo, "commit", "-qam", "Second beta update")
	runGitFixtureCmd(t, repo, "tag", "v1.0.0")

	all, err := folder.GitLineRangeLog(ctx, "main.go", "", 2, 2, 10)
	if err != nil {
		t.Fatalf("GitLineRangeLog: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("GitLineRangeLog returned %d commits, want 2", len(all))
	}
	if !slices.ContainsFunc(all[0].Refs, func(r GitRef) bool { return r.Name == "v1.0.0" }) {
		t.Fatalf("expected HEAD commit refs to include tag v1.0.0, got %+v", all[0].Refs)
	}

	filtered, err := folder.GitLineRangeLog(ctx, "main.go", "alpha", 2, 2, 10)
	if err != nil {
		t.Fatalf("GitLineRangeLog(grep): %v", err)
	}
	if len(filtered) != 1 || filtered[0].Subject != "First alpha commit" {
		t.Fatalf("GitLineRangeLog(grep=alpha) = %+v, want [First alpha commit]", filtered)
	}
}
