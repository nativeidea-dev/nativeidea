package workspace

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

func TestGitSubmodulesParseAndRepoStatus(t *testing.T) {
	parsed := ParseGitmodules(`
[submodule "libs/core"]
	path = libs/core
	url = https://github.com/acme/core.git
	branch = main
[submodule "tools/cli"]
	path = tools/cli
	url = git@github.com:acme/cli.git
`)
	if len(parsed) != 2 || parsed[0].Path != "libs/core" || parsed[0].Branch != "main" || parsed[1].Path != "tools/cli" {
		t.Fatalf("ParseGitmodules = %+v", parsed)
	}
	st := ParseGitSubmoduleStatus("-abcdef1234567890 libs/core\n+1234567890abcdef tools/cli (v1.0)\n")
	if st["libs/core"].Initialized || st["libs/core"].Status != "-" {
		t.Fatalf("uninitialized submodule status = %+v", st["libs/core"])
	}
	if !st["tools/cli"].OutOfSync || st["tools/cli"].Status != "+" {
		t.Fatalf("out-of-sync submodule status = %+v", st["tools/cli"])
	}

	// Real disposable git repo with .gitmodules
	repoDir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=t@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	if err := os.WriteFile(filepath.Join(repoDir, ".gitmodules"), []byte("[submodule \"sub\"]\n\tpath = sub\n\turl = https://example.com/sub.git\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".gitmodules")
	run("commit", "-qm", "Add gitmodules")

	folder, err := OpenFolder(repoDir)
	if err != nil {
		t.Fatal(err)
	}
	if !folder.HasGitmodules() {
		t.Fatal("HasGitmodules() = false, want true")
	}
	// Restricted mode still safely reads submodules without running write/init commands.
	folder.SetRestricted(true)
	subs, err := folder.GitSubmodules(context.Background())
	if err != nil || len(subs) != 1 || subs[0].Path != "sub" {
		t.Fatalf("restricted GitSubmodules = (%+v, %v)", subs, err)
	}
	if err := folder.GitSubmoduleUpdateInit(context.Background(), "sub"); !errors.Is(err, ErrRestricted) {
		t.Fatalf("restricted GitSubmoduleUpdateInit = %v, want ErrRestricted", err)
	}
	if err := folder.GitSubmoduleSync(context.Background(), "sub"); !errors.Is(err, ErrRestricted) {
		t.Fatalf("restricted GitSubmoduleSync = %v, want ErrRestricted", err)
	}
}

func TestGitLFSPointerAndLocksParsing(t *testing.T) {
	pointer := "version https://git-lfs.github.com/spec/v1\noid sha256:4d7a214614ab2935c943f9e0ff69d22eadbb8f32b1258daaa5e2ca24d17e2393\nsize 1234567\n"
	ptr, ok := ParseGitLFSPointer(pointer)
	if !ok {
		t.Fatal("ParseGitLFSPointer returned false")
	}
	if ptr.Algorithm != "sha256" || ptr.ShortOID() != "4d7a214614ab" || ptr.Size != 1234567 || ptr.HumanSize() != "1.18 MiB" {
		t.Fatalf("parsed LFS pointer = %+v (human=%q)", ptr, ptr.HumanSize())
	}
	if _, ok := ParseGitLFSPointer("package main\nfunc main() {}\n"); ok {
		t.Fatal("normal Go source matched as LFS pointer")
	}

	diffPatch := `diff --git a/assets/hero.psd b/assets/hero.psd
new file mode 100644
--- /dev/null
+++ b/assets/hero.psd
@@ -0,0 +1,3 @@
+version https://git-lfs.github.com/spec/v1
+oid sha256:4d7a214614ab2935c943f9e0ff69d22eadbb8f32b1258daaa5e2ca24d17e2393
+size 2048
`
	dPtr, ok := ParseGitLFSPointerFromDiff(diffPatch)
	if !ok || dPtr.Size != 2048 || dPtr.HumanSize() != "2.0 KiB" {
		t.Fatalf("ParseGitLFSPointerFromDiff = (%+v, %v)", dPtr, ok)
	}

	locks, err := ParseGitLFSLocksJSON(`[{"id":"42","path":"assets/hero.psd","owner":{"name":"alice"},"locked_at":"2026-12-09T00:00:00Z"}]`)
	if err != nil || len(locks) != 1 || locks[0].Owner != "alice" || locks[0].Path != "assets/hero.psd" {
		t.Fatalf("ParseGitLFSLocksJSON = (%+v, %v)", locks, err)
	}

	dir := t.TempDir()
	folder, err := OpenFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	folder.SetRestricted(true)
	if err := folder.GitLFSPull(context.Background(), "assets/hero.psd"); !errors.Is(err, ErrRestricted) {
		t.Fatalf("restricted GitLFSPull = %v, want ErrRestricted", err)
	}
}

func TestGitSSHCommitSigningArgsAndShowBlob(t *testing.T) {
	cfg, flags := GitCommitSigningArgs(GitSettings{
		SignCommits:   true,
		SigningFormat: "ssh",
		SigningKey:    "/Users/dev/.ssh/id_ed25519.pub",
	}, nil)
	wantCfg := []string{"gpg.format=ssh", "user.signingkey=/Users/dev/.ssh/id_ed25519.pub"}
	wantFlags := []string{"-S"}
	if !slices.Equal(cfg, wantCfg) || !slices.Equal(flags, wantFlags) {
		t.Fatalf("SSH signing args = (%v, %v), want (%v, %v)", cfg, flags, wantCfg, wantFlags)
	}

	off := false
	cfgOff, flagsOff := GitCommitSigningArgs(GitSettings{SignCommits: true, SigningFormat: "ssh"}, &off)
	if len(cfgOff) != 0 || !slices.Equal(flagsOff, []string{"--no-gpg-sign"}) {
		t.Fatalf("override off signing args = (%v, %v)", cfgOff, flagsOff)
	}

	// Verify GitShowBlob reads HEAD vs WORKTREE binary payloads cleanly.
	repoDir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=t@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	v1 := []byte{0x89, 0x50, 0x4e, 0x47, 0x01, 0x02}
	v2 := []byte{0x89, 0x50, 0x4e, 0x47, 0x09, 0x0a}
	if err := os.WriteFile(filepath.Join(repoDir, "logo.png"), v1, 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "logo.png")
	run("commit", "-qm", "Add logo")
	if err := os.WriteFile(filepath.Join(repoDir, "logo.png"), v2, 0o644); err != nil {
		t.Fatal(err)
	}
	folder, err := OpenFolder(repoDir)
	if err != nil {
		t.Fatal(err)
	}
	headData, err := folder.GitShowBlob(context.Background(), "HEAD", "logo.png")
	if err != nil || !bytes.Equal(headData, v1) {
		t.Fatalf("GitShowBlob(HEAD) = (%x, %v), want %x", headData, err, v1)
	}
	wtData, err := folder.GitShowBlob(context.Background(), "WORKTREE", "logo.png")
	if err != nil || !bytes.Equal(wtData, v2) {
		t.Fatalf("GitShowBlob(WORKTREE) = (%x, %v), want %x", wtData, err, v2)
	}
}
