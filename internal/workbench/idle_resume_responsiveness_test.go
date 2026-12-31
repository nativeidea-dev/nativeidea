package workbench

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func focusRegainMaxPostLatency() time.Duration {
	if raceDetectorEnabled {
		return 1 * time.Second
	}
	return 250 * time.Millisecond
}

func postSyncTest(app *nsgotest.App, fn func()) {
	app.Post(fn)
	app.Settle()
}

func TestFocusRegainNoOpDoesNotTriggerRefreshStormOrStallUI(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless host controls lifecycle transitions directly")
	}

	dir := t.TempDir()
	// Create a mock .git metadata dir so git watch/focus metadata paths exercise.
	gitDir := filepath.Join(dir, ".git")
	if err := os.MkdirAll(gitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "index"), []byte("idx-v1"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Create 24 subdirectories and multiple openable files, backdated past the 2s racy window.
	oldTime := time.Now().Add(-15 * time.Second)
	var expanded []string
	expanded = append(expanded, ".")
	for i := range 24 {
		sub := fmt.Sprintf("pkg%02d", i)
		subAbs := filepath.Join(dir, sub)
		if err := os.MkdirAll(subAbs, 0o700); err != nil {
			t.Fatal(err)
		}
		fileAbs := filepath.Join(subAbs, "file.txt")
		if err := os.WriteFile(fileAbs, []byte(fmt.Sprintf("package %s content\n", sub)), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(fileAbs, oldTime, oldTime)
		expanded = append(expanded, sub)
	}

	activeEnv := core.Environment{
		OS:        core.OSWindows,
		Idiom:     core.IdiomDesktop,
		Locale:    "en",
		Lifecycle: core.LifecycleActive,
	}
	inactiveEnv := activeEnv
	inactiveEnv.Lifecycle = core.LifecycleInactive

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		w = newWorkbench(cx)
		openTrustedFixture(t, w, dir)
		return w.view()
	}, nsgotest.Size(1120, 760), nsgotest.Environment(activeEnv))

	app.WaitFor("id:folder-entries >> text:pkg00", uiWait)

	// Open 6 tabs sequentially (openEditor cancels superseded in-flight opens)
	// and expand all 24 subdirectories so any unbatched focus-regain storm would
	// fan out 24+ tree.read goroutines and 24+ tree.revision bumps.
	for i := range 6 {
		rel := filepath.Join(fmt.Sprintf("pkg%02d", i), "file.txt")
		postSyncTest(app, func() {
			w.openEditor(w.project.Get().root, rel, editorOpening{inEditor: true})
		})
		want := i + 1
		app.WaitUntil(uiWait, func() bool {
			n := 0
			postSyncTest(app, func() { n = len(w.allTabs()) })
			return n >= want
		})
	}
	postSyncTest(app, func() {
		tree := w.project.Get()
		tree.expanded.Set(expanded)
		for _, sub := range expanded[1:] {
			tree.read(sub)
		}
	})
	app.WaitUntil(uiWait, func() bool {
		ready := false
		postSyncTest(app, func() {
			tree := w.project.Get()
			if tree == nil || len(w.allTabs()) < 6 {
				return
			}
			for _, sub := range expanded {
				if tree.dirs[sub] == nil {
					return
				}
			}
			ready = tree.focusGitMeta.isReady()
		})
		return ready
	})
	app.Settle()

	var (
		revBefore      int
		gitBefore      uint64
		scopeBefore    uint64
		todoBefore     uint64
		jvmReqBefore   uint64
		syncingAtStart bool
	)
	postSyncTest(app, func() {
		tree := w.project.Get()
		revBefore = tree.revision.GetUntracked()
		gitBefore = tree.git.refresh.GetUntracked()
		scopeBefore = tree.scopeRequest
		todoBefore = tree.todo.refresh.GetUntracked()
		jvmReqBefore = tree.jvmLayoutRequest
		syncingAtStart = tree.syncing
	})
	if syncingAtStart {
		t.Fatalf("expected project sync to be idle before test")
	}

	// Simulate returning to NativeIDEA after long idle 3 consecutive times with no disk changes.
	var maxPostLatency time.Duration
	for range 3 {
		app.SetEnvironment(inactiveEnv)
		app.Settle()

		app.SetEnvironment(activeEnv)
		pingStart := time.Now()
		postSyncTest(app, func() {})
		if d := time.Since(pingStart); d > maxPostLatency {
			maxPostLatency = d
		}
		app.Advance(250 * time.Millisecond)
		ping2 := time.Now()
		postSyncTest(app, func() {})
		if d := time.Since(ping2); d > maxPostLatency {
			maxPostLatency = d
		}
		// Wait for the background activation check to finish cleanly.
		app.WaitUntil(uiWait, func() bool {
			done := false
			postSyncTest(app, func() {
				if tree := w.project.Get(); tree != nil {
					done = !tree.syncing
				}
			})
			return done
		})
	}

	var (
		revAfter    int
		gitAfter    uint64
		scopeAfter  uint64
		todoAfter   uint64
		jvmReqAfter uint64
	)
	postSyncTest(app, func() {
		tree := w.project.Get()
		revAfter = tree.revision.GetUntracked()
		gitAfter = tree.git.refresh.GetUntracked()
		scopeAfter = tree.scopeRequest
		todoAfter = tree.todo.refresh.GetUntracked()
		jvmReqAfter = tree.jvmLayoutRequest
	})

	if revAfter != revBefore {
		t.Fatalf("no-op focus regain bumped tree.revision (%d -> %d)", revBefore, revAfter)
	}
	if gitAfter != gitBefore {
		t.Fatalf("no-op focus regain bumped git.refresh (%d -> %d)", gitBefore, gitAfter)
	}
	if scopeAfter != scopeBefore {
		t.Fatalf("no-op focus regain triggered ScopeContext walk (%d -> %d)", scopeBefore, scopeAfter)
	}
	if todoAfter != todoBefore {
		t.Fatalf("no-op focus regain invalidated TODO scan (%d -> %d)", todoBefore, todoAfter)
	}
	if jvmReqAfter != jvmReqBefore {
		t.Fatalf("no-op focus regain re-parsed JVM layout (%d -> %d)", jvmReqBefore, jvmReqAfter)
	}
	if maxAllowed := focusRegainMaxPostLatency(); maxPostLatency > maxAllowed {
		t.Fatalf("UI engine post latency during focus regain too high: %v (max %v)", maxPostLatency, maxAllowed)
	}
}

func TestFocusRegainDetectsRealExternalChangesAndBatchesDirUpdates(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless host controls lifecycle transitions directly")
	}

	dir := t.TempDir()
	gitDir := filepath.Join(dir, ".git")
	if err := os.MkdirAll(gitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "index"), []byte("idx-v1"), 0o600); err != nil {
		t.Fatal(err)
	}

	oldTime := time.Now().Add(-15 * time.Second)
	expanded := []string{"."}
	for i := range 10 {
		sub := fmt.Sprintf("dir%02d", i)
		subAbs := filepath.Join(dir, sub)
		if err := os.MkdirAll(subAbs, 0o700); err != nil {
			t.Fatal(err)
		}
		fileAbs := filepath.Join(subAbs, "doc.txt")
		if err := os.WriteFile(fileAbs, []byte("initial-"+sub+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(fileAbs, oldTime, oldTime)
		expanded = append(expanded, sub)
	}

	activeEnv := core.Environment{
		OS:        core.OSWindows,
		Idiom:     core.IdiomDesktop,
		Locale:    "en",
		Lifecycle: core.LifecycleActive,
	}
	inactiveEnv := activeEnv
	inactiveEnv.Lifecycle = core.LifecycleInactive

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		w = newWorkbench(cx)
		openTrustedFixture(t, w, dir)
		return w.view()
	}, nsgotest.Size(1120, 760), nsgotest.Environment(activeEnv))

	app.WaitFor("id:folder-entries >> text:dir00", uiWait)

	postSyncTest(app, func() {
		tree := w.project.Get()
		w.openEditor(tree.root, filepath.Join("dir00", "doc.txt"), editorOpening{inEditor: true})
		tree.expanded.Set(expanded)
		for _, sub := range expanded[1:] {
			tree.read(sub)
		}
	})
	app.WaitUntil(uiWait, func() bool {
		ready := false
		postSyncTest(app, func() {
			tree := w.project.Get()
			if tree == nil || w.active.Get() == nil {
				return
			}
			for _, sub := range expanded {
				if tree.dirs[sub] == nil {
					return
				}
			}
			ready = tree.focusGitMeta.isReady()
		})
		return ready
	})
	app.Settle()

	triggerActivation := func() {
		app.SetEnvironment(inactiveEnv)
		app.SetEnvironment(activeEnv)
		app.Advance(250 * time.Millisecond)
		app.WaitUntil(uiWait, func() bool {
			done := false
			postSyncTest(app, func() {
				if tree := w.project.Get(); tree != nil {
					done = !tree.syncing
				}
			})
			return done
		})
	}

	// 1. Add new files across 8 expanded directories while idle. All 8 should be picked up
	// in a SINGLE batched tree.revision increment (not 8 separate revisions).
	var revBefore int
	var gitBefore uint64
	postSyncTest(app, func() {
		tree := w.project.Get()
		revBefore = tree.revision.GetUntracked()
		gitBefore = tree.git.refresh.GetUntracked()
	})
	for i := range 8 {
		sub := fmt.Sprintf("dir%02d", i)
		if err := os.WriteFile(filepath.Join(dir, sub, "added.txt"), []byte("new\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	triggerActivation()

	var revAfter int
	var gitAfter uint64
	var foundAdded int
	postSyncTest(app, func() {
		tree := w.project.Get()
		revAfter = tree.revision.GetUntracked()
		gitAfter = tree.git.refresh.GetUntracked()
		for i := range 8 {
			sub := fmt.Sprintf("dir%02d", i)
			if folder := tree.dirs[sub]; folder != nil {
				for _, e := range folder.Entries {
					if e.Name() == "added.txt" {
						foundAdded++
					}
				}
			}
		}
	})
	if foundAdded != 8 {
		t.Fatalf("expected all 8 added files to be discovered on activation, got %d", foundAdded)
	}
	if revDelta := revAfter - revBefore; revDelta != 1 {
		t.Fatalf("expected 8 changed directories to batch into 1 tree.revision bump, got %d (%d -> %d)", revDelta, revBefore, revAfter)
	}
	if gitAfter <= gitBefore {
		t.Fatalf("expected git.refresh to increment when directories changed (%d -> %d)", gitBefore, gitAfter)
	}

	// 2. External edit to the open tab (backdated before, now modified) is picked up on focus regain.
	if err := os.WriteFile(filepath.Join(dir, "dir00", "doc.txt"), []byte("externally edited after idle\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	triggerActivation()
	app.WaitFor("id:document-editor >> text:externally edited after idle", uiWait)

	// 3. External Git metadata change (.git/HEAD) with no tab or dir changes still triggers git.refresh and ScopeContext refresh.
	var scopeBefore uint64
	postSyncTest(app, func() {
		gitBefore = w.project.Get().git.refresh.GetUntracked()
		scopeBefore = w.project.Get().scopeRequest
	})
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/feature-idle\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	triggerActivation()
	var scopeAfter uint64
	postSyncTest(app, func() {
		gitAfter = w.project.Get().git.refresh.GetUntracked()
		scopeAfter = w.project.Get().scopeRequest
	})
	if gitAfter <= gitBefore {
		t.Fatalf("expected git.refresh to increment when .git/HEAD changed externally (%d -> %d)", gitBefore, gitAfter)
	}
	if scopeAfter <= scopeBefore {
		t.Fatalf("expected ScopeContext to refresh when .git/HEAD changed externally (%d -> %d)", scopeBefore, scopeAfter)
	}

	// 4. Rapid burst of inactive->active toggles coalesces cleanly without extra refresh storms.
	postSyncTest(app, func() {
		revBefore = w.project.Get().revision.GetUntracked()
		gitBefore = w.project.Get().git.refresh.GetUntracked()
	})
	for range 5 {
		app.SetEnvironment(inactiveEnv)
		app.SetEnvironment(activeEnv)
	}
	app.Advance(250 * time.Millisecond)
	app.WaitUntil(uiWait, func() bool {
		done := false
		postSyncTest(app, func() {
			if tree := w.project.Get(); tree != nil {
				done = !tree.syncing
			}
		})
		return done
	})
	postSyncTest(app, func() {
		revAfter = w.project.Get().revision.GetUntracked()
		gitAfter = w.project.Get().git.refresh.GetUntracked()
	})
	if revAfter != revBefore || gitAfter != gitBefore {
		t.Fatalf("rapid no-op focus burst triggered spurious refreshes: rev %d->%d, git %d->%d", revBefore, revAfter, gitBefore, gitAfter)
	}
}

func runGitCmdForTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test User",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test User",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestComputeGitMetadataFingerprintCoverage(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	repo := t.TempDir()
	runGitCmdForTest(t, repo, "init", "-b", "main")
	runGitCmdForTest(t, repo, "config", "user.name", "Test User")
	runGitCmdForTest(t, repo, "config", "user.email", "test@example.com")

	f1 := filepath.Join(repo, "a.txt")
	if err := os.WriteFile(f1, []byte("v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitCmdForTest(t, repo, "add", "a.txt")
	runGitCmdForTest(t, repo, "commit", "-m", "c1")

	if err := os.WriteFile(f1, []byte("v2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitCmdForTest(t, repo, "add", "a.txt")
	runGitCmdForTest(t, repo, "commit", "-m", "c2")

	// 1. git reset --soft HEAD~1 updates refs/heads/main without touching HEAD or index.
	fpBeforeSoftReset := computeGitMetadataFingerprint([]string{repo})
	runGitCmdForTest(t, repo, "reset", "--soft", "HEAD~1")
	fpAfterSoftReset := computeGitMetadataFingerprint([]string{repo})
	if fpAfterSoftReset == fpBeforeSoftReset {
		t.Fatalf("computeGitMetadataFingerprint did not change after git reset --soft HEAD~1")
	}

	// Re-commit so working tree is clean for stash tests.
	runGitCmdForTest(t, repo, "commit", "-m", "c2-again")

	// 2. git stash push + git stash drop must each change the fingerprint.
	if err := os.WriteFile(f1, []byte("v3-dirty\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fpBeforeStash := computeGitMetadataFingerprint([]string{repo})
	runGitCmdForTest(t, repo, "stash", "push", "-m", "wip")
	fpAfterStashPush := computeGitMetadataFingerprint([]string{repo})
	if fpAfterStashPush == fpBeforeStash {
		t.Fatalf("computeGitMetadataFingerprint did not change after git stash push")
	}
	runGitCmdForTest(t, repo, "stash", "drop")
	fpAfterStashDrop := computeGitMetadataFingerprint([]string{repo})
	if fpAfterStashDrop == fpAfterStashPush {
		t.Fatalf("computeGitMetadataFingerprint did not change after git stash drop")
	}

	// 3. Linked worktree: resolveGitCommonDir resolves commondir and detects git pack-refs --all.
	wtParent := t.TempDir()
	wtDir := filepath.Join(wtParent, "linked-wt")
	runGitCmdForTest(t, repo, "worktree", "add", "-b", "wt-branch", wtDir)
	t.Cleanup(func() {
		_ = exec.Command("git", "-C", repo, "worktree", "remove", "--force", wtDir).Run()
	})

	wtGitDir := resolveGitMetadataDir(wtDir)
	wtCommonDir := resolveGitCommonDir(wtGitDir)
	mainGitDir, err := filepath.EvalSymlinks(filepath.Join(repo, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	gotCommonDir, err := filepath.EvalSymlinks(wtCommonDir)
	if err != nil {
		t.Fatal(err)
	}
	if gotCommonDir != mainGitDir {
		t.Fatalf("resolveGitCommonDir(%q) = %q, want %q", wtGitDir, gotCommonDir, mainGitDir)
	}

	// Create a fresh loose branch ref so git pack-refs --all rewrites <commonDir>/packed-refs.
	runGitCmdForTest(t, wtDir, "branch", "pack-me")
	fpBeforePack := computeGitMetadataFingerprint([]string{wtDir})
	runGitCmdForTest(t, wtDir, "pack-refs", "--all")
	fpAfterPack := computeGitMetadataFingerprint([]string{wtDir})
	if fpAfterPack == fpBeforePack {
		t.Fatalf("computeGitMetadataFingerprint did not change on linked worktree after git pack-refs --all")
	}
}

func TestFocusRegainDetectsUnexpandedSubdirExternalEditAndNoOpStaysZeroWrites(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless host controls lifecycle transitions directly")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runGitCmdForTest(t, repo, "init", "-b", "main")
	runGitCmdForTest(t, repo, "config", "user.name", "Test User")
	runGitCmdForTest(t, repo, "config", "user.email", "test@example.com")

	nestedDir := filepath.Join(repo, "sub", "nested")
	if err := os.MkdirAll(nestedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	nestedFile := filepath.Join(nestedDir, "code.go")
	if err := os.WriteFile(nestedFile, []byte("package nested\n\nfunc Value() int { return 1 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("# demo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitCmdForTest(t, repo, "add", ".")
	runGitCmdForTest(t, repo, "commit", "-m", "initial")

	activeEnv := core.Environment{
		OS:        core.OSWindows,
		Idiom:     core.IdiomDesktop,
		Locale:    "en",
		Lifecycle: core.LifecycleActive,
	}
	inactiveEnv := activeEnv
	inactiveEnv.Lifecycle = core.LifecycleInactive

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		w = newWorkbench(cx)
		openTrustedFixture(t, w, repo)
		return w.view()
	}, nsgotest.Size(1120, 760), nsgotest.Environment(activeEnv))

	app.WaitFor("id:folder-entries >> text:README.md", uiWait)

	// Wait for initial Git status and focusGitMeta baseline to settle; keep sub/nested UNEXPANDED.
	app.WaitUntil(uiWait, func() bool {
		ready := false
		postSyncTest(app, func() {
			tree := w.project.Get()
			if tree == nil {
				return
			}
			ready = tree.git.status.GetUntracked() != nil && tree.focusGitMeta.isReady()
		})
		return ready
	})
	postSyncTest(app, func() {
		tree := w.project.Get()
		tree.deferredSyncDelay = 120 * time.Millisecond
		// Confirm sub and sub/nested are NOT expanded.
		tree.expanded.Set([]string{"."})
	})
	app.Settle()

	// 1. True no-op focus regain on a real Git repo triggers ZERO UI signal writes even after deferred check runs.
	var (
		revBefore   int
		gitBefore   uint64
		scopeBefore uint64
		todoBefore  uint64
	)
	postSyncTest(app, func() {
		tree := w.project.Get()
		revBefore = tree.revision.GetUntracked()
		gitBefore = tree.git.refresh.GetUntracked()
		scopeBefore = tree.scopeRequest
		todoBefore = tree.todo.refresh.GetUntracked()
	})
	app.SetEnvironment(inactiveEnv)
	app.Settle()
	app.SetEnvironment(activeEnv)
	app.Advance(250 * time.Millisecond)
	app.WaitUntil(uiWait, func() bool {
		done := false
		postSyncTest(app, func() { done = !w.project.Get().syncing })
		return done
	})
	// Allow deferred unexpanded check (120ms + git status) to finish off-engine.
	time.Sleep(350 * time.Millisecond)
	app.Settle()

	var (
		revAfter   int
		gitAfter   uint64
		scopeAfter uint64
		todoAfter  uint64
	)
	postSyncTest(app, func() {
		tree := w.project.Get()
		revAfter = tree.revision.GetUntracked()
		gitAfter = tree.git.refresh.GetUntracked()
		scopeAfter = tree.scopeRequest
		todoAfter = tree.todo.refresh.GetUntracked()
	})
	if revAfter != revBefore || gitAfter != gitBefore || scopeAfter != scopeBefore || todoAfter != todoBefore {
		t.Fatalf("no-op focus regain with deferred check triggered UI writes: rev %d->%d git %d->%d scope %d->%d todo %d->%d",
			revBefore, revAfter, gitBefore, gitAfter, scopeBefore, scopeAfter, todoBefore, todoAfter)
	}

	// 2. External edit inside unexpanded sub/nested/code.go is detected asynchronously after focus regain.
	if err := os.WriteFile(nestedFile, []byte("package nested\n\nfunc Value() int { return 42 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.SetEnvironment(inactiveEnv)
	app.Settle()
	app.SetEnvironment(activeEnv)
	pingStart := time.Now()
	postSyncTest(app, func() {})
	if d, maxAllowed := time.Since(pingStart), focusRegainMaxPostLatency(); d > maxAllowed {
		t.Fatalf("initial focus regain stalled UI thread: %v (max %v)", d, maxAllowed)
	}
	app.Advance(250 * time.Millisecond)

	hasChange := func(target string) bool {
		found := false
		postSyncTest(app, func() {
			st := w.project.Get().git.status.GetUntracked()
			if st == nil {
				return
			}
			found = slices.ContainsFunc(st.Changes, func(ch workspace.GitChange) bool {
				return filepath.ToSlash(ch.Path) == target
			})
		})
		return found
	}
	app.WaitUntil(uiWait, func() bool { return hasChange("sub/nested/code.go") })

	postSyncTest(app, func() {
		scopeAfter = w.project.Get().scopeRequest
	})
	if scopeAfter <= scopeBefore {
		t.Fatalf("expected ScopeContext to refresh after deferred unexpanded edit (%d -> %d)", scopeBefore, scopeAfter)
	}

	// 3. New untracked file inside unexpanded sub/nested/untracked.go is also detected asynchronously.
	if err := os.WriteFile(filepath.Join(nestedDir, "untracked.go"), []byte("package nested\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.SetEnvironment(inactiveEnv)
	app.Settle()
	app.SetEnvironment(activeEnv)
	app.Advance(250 * time.Millisecond)
	app.WaitUntil(uiWait, func() bool { return hasChange("sub/nested/untracked.go") })

	// 4. Losing focus before the calm settle delay expires cancels the deferred check cleanly.
	postSyncTest(app, func() {
		tree := w.project.Get()
		tree.deferredSyncDelay = 500 * time.Millisecond
		gitBefore = tree.git.refresh.GetUntracked()
	})
	if err := os.WriteFile(filepath.Join(nestedDir, "canceled.go"), []byte("package nested\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.SetEnvironment(inactiveEnv)
	app.Settle()
	app.SetEnvironment(activeEnv)
	app.Advance(250 * time.Millisecond)
	app.WaitUntil(uiWait, func() bool {
		done := false
		postSyncTest(app, func() { done = !w.project.Get().syncing })
		return done
	})
	// Immediately lose focus well before the 500ms deferred delay elapses.
	app.SetEnvironment(inactiveEnv)
	app.Settle()
	time.Sleep(650 * time.Millisecond)
	app.Settle()
	postSyncTest(app, func() {
		gitAfter = w.project.Get().git.refresh.GetUntracked()
	})
	if gitAfter != gitBefore {
		t.Fatalf("expected focus loss to cancel deferred unexpanded check, but git.refresh changed %d -> %d", gitBefore, gitAfter)
	}
}

func TestComputeGitMetadataFingerprintRefValidationAndCommonDir(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside.txt")
	if err := os.WriteFile(outside, []byte("secret-v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(base, "a", "b", "repo")
	gitDir := filepath.Join(repo, ".git")
	if err := os.MkdirAll(gitDir, 0o700); err != nil {
		t.Fatal(err)
	}

	unsafeRefs := []string{
		"ref: ../../../outside.txt\n",
		"ref: refs/../../../../outside.txt\n",
		"ref: refs\\heads\\main\n",
		"ref: /etc/passwd\n",
		"ref: HEAD\n",
	}
	for _, headVal := range unsafeRefs {
		if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte(headVal), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(outside, []byte("secret-v1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		fp1 := computeGitMetadataFingerprint([]string{repo})
		if err := os.WriteFile(outside, []byte("secret-v2-changed-size\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		fp2 := computeGitMetadataFingerprint([]string{repo})
		if fp1 != fp2 {
			t.Fatalf("unsafe HEAD %q caused outside file to affect fingerprint", strings.TrimSpace(headVal))
		}
	}

	// resolveGitCommonDir rejects NUL bytes and non-directory targets, falling back to gitDir.
	for _, badCommon := range []string{
		"../nonexistent-dir\n",
		"../../../outside.txt\n",
		"../dir\x00evil\n",
		"\nsecond-line\n",
	} {
		if err := os.WriteFile(filepath.Join(gitDir, "commondir"), []byte(badCommon), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := resolveGitCommonDir(gitDir); got != gitDir {
			t.Fatalf("resolveGitCommonDir(%q) = %q, want fallback %q", badCommon, got, gitDir)
		}
	}

	// First-line valid directory in commondir resolves cleanly even with trailing lines.
	commonTarget := filepath.Join(base, "shared-git")
	if err := os.MkdirAll(commonTarget, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "commondir"), []byte(commonTarget+"\nignored-second-line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := resolveGitCommonDir(gitDir); got != commonTarget {
		t.Fatalf("resolveGitCommonDir(valid multi-line) = %q, want %q", got, commonTarget)
	}
}

func TestFocusRegainBackgroundProjectTabDetectsExternalGitChanges(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless host controls project tabs and lifecycle directly")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	makeRepo := func(name string) string {
		r, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		runGitCmdForTest(t, r, "init", "-b", "main")
		runGitCmdForTest(t, r, "config", "user.name", "Test User")
		runGitCmdForTest(t, r, "config", "user.email", "test@example.com")
		if err := os.WriteFile(filepath.Join(r, name+".txt"), []byte("hello "+name+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runGitCmdForTest(t, r, "add", ".")
		runGitCmdForTest(t, r, "commit", "-m", "init "+name)
		return r
	}
	repoA := makeRepo("alpha")
	repoB := makeRepo("beta")

	activeEnv := core.Environment{
		OS:        core.OSWindows,
		Idiom:     core.IdiomDesktop,
		Locale:    "en",
		Lifecycle: core.LifecycleActive,
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		w = newWorkbench(cx)
		w.gitStatusWatchIntervalForTest = 40 * time.Millisecond
		w.setProjectTrust(repoA, true, false)
		w.setProjectTrust(repoB, true, false)
		w.openProject(repoA)
		return w.view()
	}, nsgotest.Size(1120, 760), nsgotest.Environment(activeEnv))

	app.WaitFor("id:folder-entries >> text:alpha.txt", uiWait)
	app.WaitFor("id:git.branch >> text:main", uiWait)

	var tabA *projectTab
	postSyncTest(app, func() {
		tabs := w.projectTabs.Get()
		if len(tabs) > 0 {
			tabA = tabs[0]
		}
	})
	if tabA == nil {
		t.Fatal("expected initial project tab for repoA")
	}

	// Verify switchProjectTab cancels any in-flight deferred unexpanded check on the leaving tab.
	postSyncTest(app, func() {
		tabA.tree.deferredSyncDelay = 5 * time.Second
		w.scheduleDeferredUnexpandedCheck(tabA.tree)
		if tabA.tree.deferredSyncCancel == nil {
			t.Fatal("expected deferredSyncCancel to be armed before tab switch")
		}
	})

	// Open repoB in a second project tab so repoA becomes a background project tab.
	postSyncTest(app, func() { w.openProjectInTab(repoB) })
	app.WaitFor("id:folder-entries >> text:beta.txt", uiWait)

	// Switch to tabA and back to tabB to exercise switchProjectTab cancellation of deferredSyncCancel.
	var tabB *projectTab
	postSyncTest(app, func() {
		tabs := w.projectTabs.Get()
		if len(tabs) >= 2 {
			tabB = tabs[1]
		}
	})
	if tabB == nil {
		t.Fatal("expected second project tab for repoB")
	}
	postSyncTest(app, func() {
		w.switchProjectTab(tabA)
		tabA.tree.deferredSyncDelay = 5 * time.Second
		w.scheduleDeferredUnexpandedCheck(tabA.tree)
		w.switchProjectTab(tabB)
		if tabA.tree.deferredSyncCancel != nil {
			t.Fatal("expected switchProjectTab to cancel leaving tab deferredSyncCancel")
		}
	})

	// Perform an external Git branch switch in background repoA while repoB stays active.
	runGitCmdForTest(t, repoA, "checkout", "-b", "bg-feature")

	// Background project tab's watchProjectGitFiles must still bump g.refresh (not swallow the change).
	app.WaitUntil(uiWait, func() bool {
		got := ""
		postSyncTest(app, func() {
			if h := tabA.tree.git.head.GetUntracked(); h != nil {
				got = h.Branch
			}
		})
		return got == "bg-feature"
	})

	// Switch back to tabA and verify the UI immediately displays bg-feature.
	postSyncTest(app, func() { w.switchProjectTab(tabA) })
	app.WaitFor("id:git.branch >> text:bg-feature", uiWait)
}

func TestWatchPythonSettingsUpdatesSDKWithoutBumpingTreeRevision(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless host controls lifecycle and tree state directly")
	}

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.py"), []byte("print('hello')\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	extStdlib := filepath.Join(t.TempDir(), "py-stdlib")
	if err := os.MkdirAll(extStdlib, 0o700); err != nil {
		t.Fatal(err)
	}

	activeEnv := core.Environment{
		OS:        core.OSWindows,
		Idiom:     core.IdiomDesktop,
		Locale:    "en",
		Lifecycle: core.LifecycleActive,
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		w = newWorkbench(cx)
		openTrustedFixture(t, w, dir)
		return w.view()
	}, nsgotest.Size(1120, 760), nsgotest.Environment(activeEnv))

	app.WaitFor("id:folder-entries >> text:main.py", uiWait)

	// If a live python3 interpreter is available on this host, wait for
	// watchPythonSettings's async static resolve + live probe to finish and
	// confirm neither bumps tree.revision.
	if pyPath, err := exec.LookPath("python3"); err == nil {
		if probed, pErr := workspace.ProbePythonInterpreter(t.Context(), pyPath, true); pErr == nil && probed.StdlibPath != "" {
			app.WaitUntil(uiWait, func() bool {
				ready := false
				postSyncTest(app, func() {
					if tree := w.project.Get(); tree != nil {
						sdk := tree.pythonSDK.GetUntracked()
						ready = sdk.Valid && sdk.StdlibPath != ""
					}
				})
				return ready
			})
		}
	}

	var revBefore int
	postSyncTest(app, func() {
		tree := w.project.Get()
		revBefore = tree.revision.GetUntracked()
		if revBefore != 0 {
			t.Errorf("watchPythonSettings bumped tree.revision on project open: got %d, want 0", revBefore)
		}
		// Updating tree.pythonSDK reactively refreshes External Libraries without bumping tree.revision.
		tree.pythonSDKRequest++
		tree.pythonSDK.Set(workspace.PythonInterpreter{
			Path:       "/fake/bin/python3",
			Version:    "3.12.9",
			Valid:      true,
			StdlibPath: extStdlib,
		})
		tree.expanded.Set([]string{".", externalLibrariesRootID, externalPythonSDKID})
	})

	app.WaitFor("id:folder-entries >> text:Python 3.12.9", uiWait)

	var revAfter int
	postSyncTest(app, func() {
		revAfter = w.project.Get().revision.GetUntracked()
	})
	if revAfter != revBefore {
		t.Fatalf("updating tree.pythonSDK bumped tree.revision (%d -> %d)", revBefore, revAfter)
	}
}
