package workspace

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func remoteSyncFixture(t *testing.T) (folder *Folder, local, peer, bare string, gitAt func(string, ...string) string) {
	t.Helper()
	ctx := t.Context()
	gitAt = func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", append([]string{"--literal-pathspecs"}, args...)...)
		cmd.Dir, cmd.Env = dir, gitEnvironment()
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
		}
		return string(out)
	}
	write := func(dir, name, content string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}

	base := t.TempDir()
	bare = filepath.Join(base, "origin.git")
	peer = filepath.Join(base, "peer")
	local = t.TempDir()

	gitAt(base, "init", "-q", "--bare", "-b", "main", bare)
	gitAt(local, "init", "-q", "-b", "main")
	gitAt(local, "config", "user.name", "Local User")
	gitAt(local, "config", "user.email", "local@example.test")
	gitAt(local, "config", "commit.gpgsign", "false")
	gitAt(local, "config", "core.hooksPath", filepath.Join(local, ".git", "fixture-hooks"))
	write(local, "shared.txt", "base\n")
	write(local, "staged.txt", "staged base\n")
	write(local, "draft.txt", "draft base\n")
	gitAt(local, "add", ".")
	gitAt(local, "commit", "-qm", "Baseline")
	gitAt(local, "remote", "add", "origin", bare)
	gitAt(local, "push", "-qu", "origin", "main")

	gitAt(base, "clone", "-q", "--", bare, peer)
	gitAt(peer, "config", "user.name", "Peer User")
	gitAt(peer, "config", "user.email", "peer@example.test")
	gitAt(peer, "config", "commit.gpgsign", "false")
	gitAt(peer, "config", "core.hooksPath", filepath.Join(peer, ".git", "fixture-hooks"))

	var err error
	folder, err = OpenFolder(local)
	if err != nil {
		t.Fatal(err)
	}
	return folder, local, peer, bare, gitAt
}

func TestGitRemoteSyncUpstreamPushAndPull(t *testing.T) {
	ctx := t.Context()
	folder, local, peer, bare, gitAt := remoteSyncFixture(t)

	// Create a new local branch without an upstream.
	gitAt(local, "switch", "-qc", "feature/sync")
	if err := os.WriteFile(filepath.Join(local, "feature.txt"), []byte("new feature\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitAt(local, "add", "feature.txt")
	gitAt(local, "commit", "-qm", "Add feature")

	state, err := folder.GitRemoteState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if state.Upstream.Name != "" {
		t.Fatalf("new branch unexpectedly had upstream %+v", state.Upstream)
	}
	var src GitRef
	for _, ref := range state.References {
		if ref.Kind == GitLocalBranch && ref.Name == "feature/sync" {
			src = ref
			break
		}
	}
	review, err := folder.GitReviewPush(ctx, state.Remotes[0], src, "feature/sync")
	if err != nil {
		t.Fatal(err)
	}
	if review.UpstreamRemote != "" || review.UpstreamBranch != "" {
		t.Fatalf("review upstream = %q/%q, want empty", review.UpstreamRemote, review.UpstreamBranch)
	}

	var mu sync.Mutex
	var events []GitProgress
	progressCtx := WithGitProgress(ctx, func(p GitProgress) {
		mu.Lock()
		events = append(events, p)
		mu.Unlock()
	})
	if err := folder.GitPush(progressCtx, review, GitPushOptions{SetUpstream: true}); err != nil {
		t.Fatalf("GitPush with SetUpstream failed: %v", err)
	}
	mu.Lock()
	gotEvents := len(events)
	mu.Unlock()
	if gotEvents == 0 {
		t.Fatal("expected progress events during GitPush")
	}

	afterPush, err := folder.GitRemoteState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if afterPush.Upstream.Name != "origin" || afterPush.Branch != "feature/sync" {
		t.Fatalf("upstream after push = %q/%q, want origin/feature/sync", afterPush.Upstream.Name, afterPush.Branch)
	}
	if got, want := strings.TrimSpace(gitAt(bare, "rev-parse", "refs/heads/feature/sync")), strings.TrimSpace(gitAt(local, "rev-parse", "HEAD")); got != want {
		t.Fatalf("remote tip = %q, want %q", got, want)
	}

	// Publish another remote branch from peer, then pull into a local branch with SetUpstream.
	gitAt(peer, "switch", "-qc", "release/v2")
	if err := os.WriteFile(filepath.Join(peer, "release.txt"), []byte("v2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitAt(peer, "add", "release.txt")
	gitAt(peer, "commit", "-qm", "Release v2")
	gitAt(peer, "push", "-q", "origin", "release/v2")

	gitAt(local, "switch", "-qc", "local-release", "main")
	if err := folder.GitFetch(ctx, nil); err != nil {
		t.Fatal(err)
	}
	pullState, err := folder.GitRemoteState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := folder.GitPullWithOptions(ctx, pullState, pullState.Remotes[0], "release/v2", GitPullOptions{SetUpstream: true}); err != nil {
		t.Fatalf("GitPullWithOptions(SetUpstream) failed: %v", err)
	}
	afterPull, err := folder.GitRemoteState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if afterPull.Upstream.Name != "origin" || afterPull.Branch != "release/v2" {
		t.Fatalf("upstream after pull = %q/%q, want origin/release/v2", afterPull.Upstream.Name, afterPull.Branch)
	}
	data, err := os.ReadFile(filepath.Join(local, "release.txt"))
	if err != nil || string(data) != "v2\n" {
		t.Fatalf("release.txt = %q, err = %v", string(data), err)
	}
}

func TestGitRemoteSyncRejections(t *testing.T) {
	ctx := t.Context()
	folder, local, peer, _, gitAt := remoteSyncFixture(t)

	// Peer advances main, local diverges.
	if err := os.WriteFile(filepath.Join(peer, "peer.txt"), []byte("peer commit\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitAt(peer, "add", "peer.txt")
	gitAt(peer, "commit", "-qm", "Peer advance")
	gitAt(peer, "push", "-q", "origin", "main")

	if err := os.WriteFile(filepath.Join(local, "local.txt"), []byte("local commit\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitAt(local, "add", "local.txt")
	gitAt(local, "commit", "-qm", "Local diverge")

	state, err := folder.GitRemoteState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var mainRef GitRef
	for _, ref := range state.References {
		if ref.Kind == GitLocalBranch && ref.Name == "main" {
			mainRef = ref
			break
		}
	}
	review, err := folder.GitReviewPush(ctx, state.Upstream, mainRef, "main")
	if err != nil {
		t.Fatal(err)
	}
	pushErr := folder.GitPush(ctx, review, GitPushOptions{})
	var rej *GitRemoteRejectionError
	if !errors.As(pushErr, &rej) || rej.Kind != GitRejectNonFastForward {
		t.Fatalf("non-ff push error = %v, want GitRejectNonFastForward", pushErr)
	}

	// Pull with --ff-only on diverged branch -> GitRejectDiverged.
	pullErr := folder.GitPull(ctx, state, state.Upstream, "main", GitPullFFOnly)
	rej = nil
	if !errors.As(pullErr, &rej) || rej.Kind != GitRejectDiverged {
		t.Fatalf("ff-only diverged pull error = %v, want GitRejectDiverged", pullErr)
	}

	// Pull of missing remote branch -> GitRejectMissingRef.
	missingErr := folder.GitPull(ctx, state, state.Upstream, "does-not-exist", 0)
	rej = nil
	if !errors.As(missingErr, &rej) || rej.Kind != GitRejectMissingRef {
		t.Fatalf("missing ref pull error = %v, want GitRejectMissingRef", missingErr)
	}

	// Stale force-with-lease on non-protected branch -> GitRejectStaleLease.
	gitAt(peer, "push", "-q", "origin", "main:refs/heads/topic")
	if err := folder.GitFetch(ctx, nil); err != nil {
		t.Fatal(err)
	}
	topicReview, err := folder.GitReviewPush(ctx, state.Upstream, mainRef, "topic")
	if err != nil {
		t.Fatal(err)
	}
	if !topicReview.ForceAllowed {
		t.Fatal("expected ForceAllowed on non-protected topic branch")
	}
	if err := os.WriteFile(filepath.Join(peer, "peer2.txt"), []byte("peer move\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitAt(peer, "add", "peer2.txt")
	gitAt(peer, "commit", "-qm", "Peer move topic")
	gitAt(peer, "push", "-q", "origin", "main:refs/heads/topic")

	staleErr := folder.GitPush(ctx, topicReview, GitPushOptions{ForceWithLease: true})
	rej = nil
	if !errors.As(staleErr, &rej) || rej.Kind != GitRejectStaleLease {
		t.Fatalf("stale force push error = %v, want GitRejectStaleLease", staleErr)
	}
}

func TestGitPullLocalChangesRecovery(t *testing.T) {
	ctx := t.Context()
	folder, local, peer, _, gitAt := remoteSyncFixture(t)

	// Peer updates shared.txt.
	if err := os.WriteFile(filepath.Join(peer, "shared.txt"), []byte("remote update\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitAt(peer, "commit", "-qam", "Remote shared update")
	gitAt(peer, "push", "-q", "origin", "main")

	// Local has staged, unstaged, and untracked changes.
	if err := os.WriteFile(filepath.Join(local, "staged.txt"), []byte("local staged\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitAt(local, "add", "staged.txt")
	if err := os.WriteFile(filepath.Join(local, "draft.txt"), []byte("local draft\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(local, "untracked.txt"), []byte("local untracked\n"), 0600); err != nil {
		t.Fatal(err)
	}

	// Clean pull preserves and automatically restores all uncommitted changes.
	state, err := folder.GitRemoteState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := folder.GitPull(ctx, state, state.Upstream, "main", 0); err != nil {
		t.Fatalf("GitPull with dirty tree failed: %v", err)
	}
	checkFile := func(name, want string) {
		t.Helper()
		got, err := os.ReadFile(filepath.Join(local, name))
		if err != nil || string(got) != want {
			t.Fatalf("%s = %q (err=%v), want %q", name, string(got), err, want)
		}
	}
	checkFile("shared.txt", "remote update\n")
	checkFile("draft.txt", "local draft\n")
	checkFile("untracked.txt", "local untracked\n")
	if got := gitAt(local, "show", ":staged.txt"); got != "local staged\n" {
		t.Fatalf("staged.txt index = %q, want %q", got, "local staged\n")
	}
	if stashes := strings.TrimSpace(gitAt(local, "stash", "list")); stashes != "" {
		t.Fatalf("unexpected remaining stashes: %q", stashes)
	}

	// Rejected pull (--ff-only on diverged branch) also restores local changes cleanly.
	if err := os.WriteFile(filepath.Join(peer, "peer-only.txt"), []byte("peer diverge\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitAt(peer, "add", "peer-only.txt")
	gitAt(peer, "commit", "-qm", "Peer diverge")
	gitAt(peer, "push", "-q", "origin", "main")

	if err := os.WriteFile(filepath.Join(local, "local-commit.txt"), []byte("local commit\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitAt(local, "add", "local-commit.txt")
	gitAt(local, "commit", "-qm", "Local commit", "--", "local-commit.txt")

	state, err = folder.GitRemoteState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	err = folder.GitPull(ctx, state, state.Upstream, "main", GitPullFFOnly)
	var rej *GitRemoteRejectionError
	if !errors.As(err, &rej) || rej.Kind != GitRejectDiverged {
		t.Fatalf("diverged --ff-only pull err = %v, want GitRejectDiverged", err)
	}
	checkFile("draft.txt", "local draft\n")
	checkFile("untracked.txt", "local untracked\n")
	if got := gitAt(local, "show", ":staged.txt"); got != "local staged\n" {
		t.Fatalf("staged.txt after rejected pull = %q", got)
	}
	if stashes := strings.TrimSpace(gitAt(local, "stash", "list")); stashes != "" {
		t.Fatalf("stash leaked after rejected pull: %q", stashes)
	}

	// Conflicting pull preserves local changes safely in a stash and returns GitUpdateStashError.
	if err := os.WriteFile(filepath.Join(peer, "shared.txt"), []byte("peer conflict side\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitAt(peer, "commit", "-qam", "Peer conflict edit")
	gitAt(peer, "push", "-q", "origin", "main")

	if err := os.WriteFile(filepath.Join(local, "shared.txt"), []byte("local conflict side\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitAt(local, "add", "shared.txt")
	gitAt(local, "commit", "-qm", "Local conflict edit", "--", "shared.txt")

	state, err = folder.GitRemoteState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	err = folder.GitPull(ctx, state, state.Upstream, "main", 0)
	var saved *GitUpdateStashError
	if !errors.As(err, &saved) || !saved.Conflicts || saved.Stash == "" {
		t.Fatalf("conflicting dirty pull err = %v, want GitUpdateStashError with conflicts and stash", err)
	}
	if stashes := gitAt(local, "stash", "list"); !strings.Contains(stashes, "NativeIDEA Pull") {
		t.Fatalf("expected preserved NativeIDEA Pull stash, got %q", stashes)
	}
}

func TestGitRemoteSyncProgressAndCancellation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell wrapper fixture requires unix")
	}
	folder, local, _, _, gitAt := remoteSyncFixture(t)
	realGit, err := DetectGitExecutable()
	if err != nil {
		t.Fatal(err)
	}
	wrapDir := t.TempDir()
	startedFile := filepath.Join(wrapDir, "started")
	wrapper := filepath.Join(wrapDir, "slow-git")
	script := "#!/bin/sh\n" +
		"for arg in \"$@\"; do\n" +
		"  if [ \"$arg\" = \"pull\" ] || [ \"$arg\" = \"fetch\" ]; then\n" +
		"    printf 'Counting objects: 50%% (1/2)\\r' >&2\n" +
		"    printf 'started' > " + shellSingleQuote(startedFile) + "\n" +
		"    sleep 30\n" +
		"    exit 0\n" +
		"  fi\n" +
		"done\n" +
		"exec " + shellSingleQuote(realGit) + " \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}

	// Dirty local changes to verify cancellation restores them cleanly.
	if err := os.WriteFile(filepath.Join(local, "staged.txt"), []byte("keep staged on cancel\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitAt(local, "add", "staged.txt")
	if err := os.WriteFile(filepath.Join(local, "draft.txt"), []byte("keep draft on cancel\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(local, "untracked.txt"), []byte("keep untracked on cancel\n"), 0600); err != nil {
		t.Fatal(err)
	}

	state, err := folder.GitRemoteState(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	folder.SetGitSettings(GitSettings{Executable: wrapper})

	cancelCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var mu sync.Mutex
	sawPercent := false
	progressCtx := WithGitProgress(cancelCtx, func(p GitProgress) {
		mu.Lock()
		if p.Percent == 50 && strings.Contains(p.Stage, "Counting objects") {
			sawPercent = true
		}
		mu.Unlock()
	})

	done := make(chan error, 1)
	go func() {
		done <- folder.GitPull(progressCtx, state, state.Upstream, "main", 0)
	}()

	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(startedFile); err == nil {
			mu.Lock()
			ready := sawPercent
			mu.Unlock()
			if ready {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for slow git pull progress")
		}
		time.Sleep(20 * time.Millisecond)
	}

	cancel()
	select {
	case pullErr := <-done:
		if !errors.Is(pullErr, context.Canceled) {
			t.Fatalf("cancelled pull err = %v, want context.Canceled", pullErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled pull did not exit promptly")
	}

	// Verify all dirty uncommitted changes were cleanly restored after cancellation.
	folder.SetGitSettings(GitSettings{})
	if got, err := os.ReadFile(filepath.Join(local, "draft.txt")); err != nil || string(got) != "keep draft on cancel\n" {
		t.Fatalf("draft.txt after cancel = %q (err=%v)", string(got), err)
	}
	if got, err := os.ReadFile(filepath.Join(local, "untracked.txt")); err != nil || string(got) != "keep untracked on cancel\n" {
		t.Fatalf("untracked.txt after cancel = %q (err=%v)", string(got), err)
	}
	if got := gitAt(local, "show", ":staged.txt"); got != "keep staged on cancel\n" {
		t.Fatalf("staged.txt index after cancel = %q", got)
	}
	if stashes := strings.TrimSpace(gitAt(local, "stash", "list")); stashes != "" {
		t.Fatalf("stash remained after cancelled pull: %q", stashes)
	}
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func TestGitPushReviewMergeCommitDiffSemantics(t *testing.T) {
	ctx := t.Context()
	folder, local, peer, _, gitAt := remoteSyncFixture(t)

	writeFile := func(dir, rel, content string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}

	// Peer advances origin/main with 3 separate commits touching 3 remote-only files.
	writeFile(peer, "remote1.txt", "remote one\n")
	gitAt(peer, "add", "remote1.txt")
	gitAt(peer, "commit", "-qm", "Remote commit 1")
	writeFile(peer, "remote2.txt", "remote two\n")
	gitAt(peer, "add", "remote2.txt")
	gitAt(peer, "commit", "-qm", "Remote commit 2")
	writeFile(peer, "nested/remote3.txt", "remote three\n")
	gitAt(peer, "add", "nested/remote3.txt")
	gitAt(peer, "commit", "-qm", "Remote commit 3")
	gitAt(peer, "push", "-q", "origin", "main")

	// Local makes 1 commit touching 1 local file, then merges origin/main (clean 2-parent merge commit).
	writeFile(local, "src/app/local.go", "package app\n\nfunc Local() {}\n")
	gitAt(local, "add", "src/app/local.go")
	gitAt(local, "commit", "-qm", "Local feature commit")
	localCommitHash := strings.TrimSpace(gitAt(local, "rev-parse", "HEAD"))

	gitAt(local, "fetch", "-q", "origin")
	gitAt(local, "merge", "--no-edit", "origin/main")
	cleanMergeHash := strings.TrimSpace(gitAt(local, "rev-parse", "HEAD"))

	state, err := folder.GitRemoteState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var mainRef GitRef
	for _, ref := range state.References {
		if ref.Kind == GitLocalBranch && ref.Name == "main" {
			mainRef = ref
			break
		}
	}
	review, err := folder.GitReviewPush(ctx, state.Upstream, mainRef, "main")
	if err != nil {
		t.Fatal(err)
	}
	if len(review.Commits) != 2 {
		t.Fatalf("outgoing commits = %d, want 2 (%+v)", len(review.Commits), review.Commits)
	}

	// 1. Net outgoing push files (origin/main..HEAD) MUST contain ONLY the 1 local file, never the 3 remote files.
	changes, err := folder.GitPushReviewChanges(ctx, review)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 || changes[0].Path != "src/app/local.go" {
		t.Fatalf("GitPushReviewChanges = %+v, want only [src/app/local.go]", changes)
	}
	patch, err := folder.GitPushReviewPatch(ctx, review, changes[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(patch, "func Local()") {
		t.Fatalf("GitPushReviewPatch missing local file diff:\n%s", patch)
	}

	// 2. Selecting the regular 1-parent commit shows its 1 changed file.
	localDetails, err := folder.GitPushCommitDetails(ctx, localCommitHash)
	if err != nil {
		t.Fatal(err)
	}
	if len(localDetails.Changes) != 1 || localDetails.Changes[0].Path != "src/app/local.go" {
		t.Fatalf("regular commit changes = %+v, want only [src/app/local.go]", localDetails.Changes)
	}

	// 3. Selecting the clean 2-parent merge commit returns 0 files (combined diff --cc).
	cleanMergeDetails, err := folder.GitPushCommitDetails(ctx, cleanMergeHash)
	if err != nil {
		t.Fatal(err)
	}
	if len(cleanMergeDetails.Changes) != 0 {
		t.Fatalf("clean merge commit changes = %+v, want 0 files", cleanMergeDetails.Changes)
	}

	// 4. Conflict-resolution merge commit returns ONLY the conflict-resolved file (never sibling remote files).
	writeFile(peer, "shared.txt", "peer conflict edit\n")
	writeFile(peer, "remote4.txt", "remote four\n")
	gitAt(peer, "add", "shared.txt", "remote4.txt")
	gitAt(peer, "commit", "-qm", "Peer conflict and remote4")
	gitAt(peer, "push", "-q", "origin", "main")

	writeFile(local, "shared.txt", "local conflict edit\n")
	gitAt(local, "add", "shared.txt")
	gitAt(local, "commit", "-qm", "Local conflict edit")
	gitAt(local, "fetch", "-q", "origin")

	mergeCmd := exec.CommandContext(ctx, "git", "merge", "--no-edit", "origin/main")
	mergeCmd.Dir, mergeCmd.Env = local, gitEnvironment()
	if err := mergeCmd.Run(); err == nil {
		t.Fatal("expected merge conflict on shared.txt")
	}
	writeFile(local, "shared.txt", "resolved conflict content\n")
	gitAt(local, "add", "shared.txt")
	gitAt(local, "commit", "-qm", "Merge origin/main with conflict resolution")
	conflictMergeHash := strings.TrimSpace(gitAt(local, "rev-parse", "HEAD"))

	conflictDetails, err := folder.GitPushCommitDetails(ctx, conflictMergeHash)
	if err != nil {
		t.Fatal(err)
	}
	if len(conflictDetails.Changes) != 1 || conflictDetails.Changes[0].Path != "shared.txt" {
		t.Fatalf("conflict merge changes = %+v, want only [shared.txt]", conflictDetails.Changes)
	}
	conflictPatch, err := folder.GitPushCommitPatch(ctx, conflictMergeHash, conflictDetails.Changes[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(conflictPatch, "resolved conflict content") {
		t.Fatalf("conflict merge patch missing resolution:\n%s", conflictPatch)
	}

	// Net push diff now includes src/app/local.go and shared.txt, and STILL excludes all 4 remote-only files.
	state2, err := folder.GitRemoteState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range state2.References {
		if ref.Kind == GitLocalBranch && ref.Name == "main" {
			mainRef = ref
			break
		}
	}
	review2, err := folder.GitReviewPush(ctx, state2.Upstream, mainRef, "main")
	if err != nil {
		t.Fatal(err)
	}
	changes2, err := folder.GitPushReviewChanges(ctx, review2)
	if err != nil {
		t.Fatal(err)
	}
	var paths2 []string
	for _, ch := range changes2 {
		paths2 = append(paths2, ch.Path)
	}
	if len(paths2) != 2 || paths2[0] != "shared.txt" || paths2[1] != "src/app/local.go" {
		t.Fatalf("net push changes after conflict merge = %v, want [shared.txt src/app/local.go]", paths2)
	}

	// 5. Brand-new branch with no remote target ref yet diffs cleanly against merge-base with origin/main.
	gitAt(local, "switch", "-qc", "feature/new-branch", "origin/main")
	writeFile(local, "feat/new.go", "package feat\n")
	gitAt(local, "add", "feat/new.go")
	gitAt(local, "commit", "-qm", "Add new feature branch file")
	state3, err := folder.GitRemoteState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var featRef GitRef
	for _, ref := range state3.References {
		if ref.Kind == GitLocalBranch && ref.Name == "feature/new-branch" {
			featRef = ref
			break
		}
	}
	featReview, err := folder.GitReviewPush(ctx, state3.Remotes[0], featRef, "feature/new-branch")
	if err != nil {
		t.Fatal(err)
	}
	if featReview.RemoteTip != "" {
		t.Fatalf("brand-new branch RemoteTip = %q, want empty", featReview.RemoteTip)
	}
	featChanges, err := folder.GitPushReviewChanges(ctx, featReview)
	if err != nil {
		t.Fatal(err)
	}
	if len(featChanges) != 1 || featChanges[0].Path != "feat/new.go" {
		t.Fatalf("brand-new branch changes = %+v, want only [feat/new.go]", featChanges)
	}
}
