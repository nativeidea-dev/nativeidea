package workspace

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestComputeGitGutterHunksAddedModifiedDeletedAndStaged(t *testing.T) {
	// Untracked file produces no gutter hunks.
	if hunks := ComputeGitGutterHunks(GitGutterBase{}, "hello\n"); len(hunks) != 0 {
		t.Fatalf("untracked file hunks = %+v, want empty", hunks)
	}

	// Unstaged add, modify, and delete in one file.
	head := "line1\nline2\nline3\nline4\nline5\nline6\n"
	buf := "line1\nline2-mod\nline3\nline5\nline6\nline7-added\n"
	base := GitGutterBase{HasHead: true, Head: head, HasIndex: true, Index: head}
	hunks := ComputeGitGutterHunks(base, buf)
	if len(hunks) != 3 {
		t.Fatalf("got %d hunks, want 3: %+v", len(hunks), hunks)
	}
	// Hunk 0: Modified line 1 ("line2\n" -> "line2-mod\n").
	if hunks[0].Kind != GitGutterModified || hunks[0].Stage != GitGutterUnstaged ||
		hunks[0].StartLine != 1 || hunks[0].EndLine != 2 ||
		hunks[0].OldText != "line2\n" || hunks[0].NewText != "line2-mod\n" {
		t.Fatalf("hunk[0] = %+v", hunks[0])
	}
	if buf[hunks[0].ByteStart:hunks[0].ByteEnd] != hunks[0].NewText {
		t.Fatalf("hunk[0] byte span mismatch: %q vs %q", buf[hunks[0].ByteStart:hunks[0].ByteEnd], hunks[0].NewText)
	}
	// Hunk 1: Deleted line 3 ("line4\n") before line 3 ("line5\n").
	if hunks[1].Kind != GitGutterDeleted || hunks[1].Stage != GitGutterUnstaged ||
		hunks[1].StartLine != 3 || hunks[1].EndLine != 3 ||
		hunks[1].OldText != "line4\n" || hunks[1].NewText != "" {
		t.Fatalf("hunk[1] = %+v", hunks[1])
	}
	// Hunk 2: Added line 5 ("line7-added\n").
	if hunks[2].Kind != GitGutterAdded || hunks[2].Stage != GitGutterUnstaged ||
		hunks[2].StartLine != 5 || hunks[2].EndLine != 6 ||
		hunks[2].OldText != "" || hunks[2].NewText != "line7-added\n" {
		t.Fatalf("hunk[2] = %+v", hunks[2])
	}

	// Staged vs Unstaged vs PartiallyStaged classification.
	stagedHead := "a\nb\nc\nd\ne\nf\ng\n"
	stagedIndex := "a-staged\nb\nc\nd-staged\ne\nf\ng\n"
	stagedBuf := "a-staged\nb\nc\nd-further\ne\nf\ng-unstaged\n"
	stagedBase := GitGutterBase{HasHead: true, Head: stagedHead, HasIndex: true, Index: stagedIndex}
	sh := ComputeGitGutterHunks(stagedBase, stagedBuf)
	if len(sh) != 3 {
		t.Fatalf("staged/unstaged hunks = %d, want 3: %+v", len(sh), sh)
	}
	if sh[0].Stage != GitGutterStaged {
		t.Fatalf("hunk 0 stage = %v, want Staged", sh[0].Stage)
	}
	if sh[1].Stage != GitGutterPartiallyStaged {
		t.Fatalf("hunk 1 stage = %v, want PartiallyStaged", sh[1].Stage)
	}
	if sh[2].Stage != GitGutterUnstaged {
		t.Fatalf("hunk 2 stage = %v, want Unstaged", sh[2].Stage)
	}
}

func TestStageAndUnstageGitGutterHunkSelective(t *testing.T) {
	head := "one\ntwo\nthree\nfour\nfive\n"
	buf := "ONE\ntwo\nthree\nfour\nFIVE\n"
	base := GitGutterBase{HasHead: true, Head: head, HasIndex: true, Index: head}
	hunks := ComputeGitGutterHunks(base, buf)
	if len(hunks) != 2 {
		t.Fatalf("hunks = %d, want 2", len(hunks))
	}

	// Stage only the second hunk.
	nextIdx, changed := StageGitGutterHunk(base, buf, hunks[1])
	if !changed {
		t.Fatal("expected StageGitGutterHunk to report changed")
	}
	wantIdx := "one\ntwo\nthree\nfour\nFIVE\n"
	if nextIdx != wantIdx {
		t.Fatalf("staged index = %q, want %q", nextIdx, wantIdx)
	}

	// Now unstage that staged hunk back to HEAD.
	stagedBase := GitGutterBase{HasHead: true, Head: head, HasIndex: true, Index: nextIdx}
	hunksAfterStage := ComputeGitGutterHunks(stagedBase, buf)
	if len(hunksAfterStage) != 2 || hunksAfterStage[1].Stage != GitGutterStaged {
		t.Fatalf("after stage hunks = %+v", hunksAfterStage)
	}
	unstagedIdx, remove, changed := UnstageGitGutterHunk(stagedBase, hunksAfterStage[1])
	if !changed || remove || unstagedIdx != head {
		t.Fatalf("unstage = (%q, remove=%v, changed=%v), want (%q, false, true)", unstagedIdx, remove, changed, head)
	}

	// Newly added file in index: unstaging entire content requests removal from index.
	newFileBase := GitGutterBase{HasHead: false, HasIndex: true, Index: "brand new\n"}
	newHunks := ComputeGitGutterHunks(newFileBase, "brand new\n")
	if len(newHunks) != 1 || newHunks[0].Kind != GitGutterAdded || newHunks[0].Stage != GitGutterStaged {
		t.Fatalf("new file hunks = %+v", newHunks)
	}
	_, remove, changed = UnstageGitGutterHunk(newFileBase, newHunks[0])
	if !changed || !remove {
		t.Fatalf("unstage newly added file: remove=%v changed=%v, want true/true", remove, changed)
	}
}

func TestGitGutterBaseStageUnstageAndSymlinkRejection(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	initGitTestRepo(t, repo)
	writeGitFixtureFile(t, repo, "notes.txt", "alpha\nbeta\ngamma\ndelta\n")
	runGitFixtureCmd(t, repo, "add", "notes.txt")
	runGitFixtureCmd(t, repo, "commit", "-qm", "initial")

	folder, err := OpenFolder(repo)
	if err != nil {
		t.Fatalf("OpenFolder: %v", err)
	}

	// Buffer modifies alpha and delta without writing to disk yet.
	buf := "ALPHA\nbeta\ngamma\nDELTA\n"
	base, err := folder.GitGutterBase(ctx, "notes.txt", "")
	if err != nil {
		t.Fatalf("GitGutterBase: %v", err)
	}
	if !base.HasHead || !base.HasIndex {
		t.Fatalf("expected HasHead & HasIndex, got %+v", base)
	}
	hunks := ComputeGitGutterHunks(base, buf)
	if len(hunks) != 2 {
		t.Fatalf("hunks = %d, want 2", len(hunks))
	}

	// Stage only hunk 0 (ALPHA).
	if err := folder.GitStageGutterHunk(ctx, base, buf, hunks[0], false); err != nil {
		t.Fatalf("GitStageGutterHunk(stage): %v", err)
	}
	if got := runGitFixtureCmd(t, repo, "show", ":notes.txt"); got != "ALPHA\nbeta\ngamma\ndelta\n" {
		t.Fatalf("index after staging hunk 0 = %q", got)
	}

	// Reload base and verify hunk 0 is Staged while hunk 1 is Unstaged.
	base2, err := folder.GitGutterBase(ctx, "notes.txt", "")
	if err != nil {
		t.Fatalf("GitGutterBase reload: %v", err)
	}
	hunks2 := ComputeGitGutterHunks(base2, buf)
	if len(hunks2) != 2 || hunks2[0].Stage != GitGutterStaged || hunks2[1].Stage != GitGutterUnstaged {
		t.Fatalf("reloaded hunks = %+v", hunks2)
	}

	// Unstage hunk 0 back to HEAD.
	if err := folder.GitStageGutterHunk(ctx, base2, buf, hunks2[0], true); err != nil {
		t.Fatalf("GitStageGutterHunk(unstage): %v", err)
	}
	if got := runGitFixtureCmd(t, repo, "show", ":notes.txt"); got != "alpha\nbeta\ngamma\ndelta\n" {
		t.Fatalf("index after unstaging hunk 0 = %q", got)
	}

	// Symlink escape rejection via os.Root/Lstat.
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(repo, "escape.txt")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if _, err := folder.GitGutterBase(ctx, "escape.txt", ""); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("symlink GitGutterBase err = %v, want fs.ErrPermission", err)
	}
	if _, err := folder.GitGutterBase(ctx, "../escape.txt", ""); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("traversal GitGutterBase err = %v, want fs.ErrInvalid", err)
	}
}

func TestGitGutterCRLFAndBOMPreservedOnStageUnstage(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	initGitTestRepo(t, repo)
	runGitFixtureCmd(t, repo, "config", "core.autocrlf", "false")
	rawHead := "\uFEFFline1\r\nline2\r\nline3\r\nline4\r\n"
	writeGitFixtureFile(t, repo, "bom_crlf.txt", rawHead)
	runGitFixtureCmd(t, repo, "add", "bom_crlf.txt")
	runGitFixtureCmd(t, repo, "commit", "-qm", "BOM+CRLF baseline")
	if got := runGitFixtureCmd(t, repo, "cat-file", "-p", "HEAD:bom_crlf.txt"); got != rawHead {
		t.Fatalf("HEAD baseline lost CRLF/BOM: %q", got)
	}

	folder, err := OpenFolder(repo)
	if err != nil {
		t.Fatalf("OpenFolder: %v", err)
	}
	base, err := folder.GitGutterBase(ctx, "bom_crlf.txt", "")
	if err != nil {
		t.Fatalf("GitGutterBase: %v", err)
	}
	buf := "LINE1\nline2\nline3\nLINE4\n"
	hunks := ComputeGitGutterHunks(base, buf)
	if len(hunks) != 2 {
		t.Fatalf("hunks = %d, want 2", len(hunks))
	}

	// Stage only hunk 0 and verify exact UTF-8 BOM + CRLF bytes in git index.
	if err := folder.GitStageGutterHunk(ctx, base, buf, hunks[0], false); err != nil {
		t.Fatalf("GitStageGutterHunk(stage): %v", err)
	}
	wantStaged := "\uFEFFLINE1\r\nline2\r\nline3\r\nline4\r\n"
	if got := runGitFixtureCmd(t, repo, "cat-file", "-p", ":bom_crlf.txt"); got != wantStaged {
		t.Fatalf("staged index bytes = %q, want %q", got, wantStaged)
	}

	// Unstage hunk 0 and verify exact original BOM + CRLF bytes restored.
	base2, err := folder.GitGutterBase(ctx, "bom_crlf.txt", "")
	if err != nil {
		t.Fatalf("GitGutterBase reload: %v", err)
	}
	hunks2 := ComputeGitGutterHunks(base2, buf)
	if len(hunks2) != 2 || hunks2[0].Stage != GitGutterStaged {
		t.Fatalf("reloaded hunks = %+v", hunks2)
	}
	if err := folder.GitStageGutterHunk(ctx, base2, buf, hunks2[0], true); err != nil {
		t.Fatalf("GitStageGutterHunk(unstage): %v", err)
	}
	if got := runGitFixtureCmd(t, repo, "cat-file", "-p", ":bom_crlf.txt"); got != rawHead {
		t.Fatalf("unstaged index bytes = %q, want %q", got, rawHead)
	}
}

func TestGitGutterRemovedFromIndexAndLimits(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	initGitTestRepo(t, repo)
	writeGitFixtureFile(t, repo, "cached_rm.txt", "one\ntwo\n")
	runGitFixtureCmd(t, repo, "add", "cached_rm.txt")
	runGitFixtureCmd(t, repo, "commit", "-qm", "initial")
	runGitFixtureCmd(t, repo, "rm", "--cached", "-q", "cached_rm.txt")

	folder, err := OpenFolder(repo)
	if err != nil {
		t.Fatalf("OpenFolder: %v", err)
	}
	base, err := folder.GitGutterBase(ctx, "cached_rm.txt", "")
	if err != nil {
		t.Fatalf("GitGutterBase: %v", err)
	}
	if !base.HasHead || base.HasIndex {
		t.Fatalf("expected HasHead=true HasIndex=false after git rm --cached, got %+v", base)
	}
	hunks := ComputeGitGutterHunks(base, "ONE\ntwo\n")
	if len(hunks) != 1 || hunks[0].Stage != GitGutterPartiallyStaged {
		t.Fatalf("git rm --cached hunks = %+v, want 1 PartiallyStaged hunk", hunks)
	}
	if err := folder.GitStageGutterHunk(ctx, base, "ONE\ntwo\n", hunks[0], false); !errors.Is(err, ErrGitIndexChanged) {
		t.Fatalf("GitStageGutterHunk on HasIndex=false err = %v, want ErrGitIndexChanged", err)
	}

	// Oversized buffer or too many lines returns nil without computing diff.
	bigLines := make([]byte, 0, GitGutterMaxLines*2)
	for range GitGutterMaxLines + 10 {
		bigLines = append(bigLines, 'x', '\n')
	}
	if got := ComputeGitGutterHunks(GitGutterBase{HasHead: true, Head: "a\n", HasIndex: true, Index: "a\n"}, string(bigLines)); len(got) != 0 {
		t.Fatalf("oversized line count returned %d hunks, want 0", len(got))
	}
}

func TestGitResolveCommitRevision(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	initGitTestRepo(t, repo)
	writeGitFixtureFile(t, repo, "a.txt", "v1\n")
	runGitFixtureCmd(t, repo, "add", "a.txt")
	runGitFixtureCmd(t, repo, "commit", "-qm", "c1")
	c1 := runGitFixtureCmd(t, repo, "rev-parse", "HEAD")
	c1 = c1[:len(c1)-1]
	runGitFixtureCmd(t, repo, "tag", "v1.0")

	writeGitFixtureFile(t, repo, "a.txt", "v2\n")
	runGitFixtureCmd(t, repo, "add", "a.txt")
	runGitFixtureCmd(t, repo, "commit", "-qm", "c2")

	folder, err := OpenFolder(repo)
	if err != nil {
		t.Fatalf("OpenFolder: %v", err)
	}
	for _, ref := range []string{"HEAD~1", c1[:8], "v1.0"} {
		got, err := folder.GitResolveCommitRevision(ctx, ref)
		if err != nil || got != c1 {
			t.Fatalf("GitResolveCommitRevision(%q) = (%q, %v), want (%q, nil)", ref, got, err, c1)
		}
	}
	for _, bad := range []string{"", "-bad", "--all", "HEAD~1 extra", "HEAD\n", "no-such-ref-xyz"} {
		if got, err := folder.GitResolveCommitRevision(ctx, bad); err == nil {
			t.Fatalf("GitResolveCommitRevision(%q) unexpectedly succeeded with %q", bad, got)
		}
	}
}
