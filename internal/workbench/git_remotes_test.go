package workbench

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func remoteGitFixture(t *testing.T) (worktree, peer, remote string) {
	t.Helper()
	base := t.TempDir()
	remote, peer = filepath.Join(base, "remote repository.git"), filepath.Join(base, "peer")
	worktree = t.TempDir()
	initGitFixture(t, worktree)
	execGit(t, base, "init", "-q", "--bare", "-b", "main", remote)
	writeSearchFixture(t, worktree, "shared.txt", "before\n")
	writeSearchFixture(t, worktree, "index.txt", "index before\n")
	writeSearchFixture(t, worktree, "draft.txt", "draft before\n")
	execGit(t, worktree, "add", ".")
	execGit(t, worktree, "commit", "-qm", "Baseline")
	execGit(t, worktree, "remote", "add", "origin", remote)
	execGit(t, worktree, "push", "-qu", "origin", "main")
	execGit(t, base, "clone", "-q", "--", remote, peer)
	execGit(t, peer, "config", "user.name", "NativeIDEA Peer Fixture")
	execGit(t, peer, "config", "user.email", "peer@example.invalid")
	execGit(t, peer, "config", "commit.gpgsign", "false")
	execGit(t, peer, "config", "core.hooksPath", filepath.Join(peer, ".git", "fixture-hooks"))
	return worktree, peer, remote
}

func TestGitManageRemotes(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	// Work with an unborn repository and a remote path containing a space.
	parent := t.TempDir()
	remote := filepath.Join(parent, "first remote.git")
	execGit(t, parent, "init", "-q", "--bare", "-b", "main", remote)
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Manage Remotes…")
	app.WaitFor("text:No remotes", uiWait)
	app.Press("id:git-remotes.add")
	app.WaitFor("text:Define Remote", uiWait)
	app.Type("id:git-remotes.url", remote)
	app.Press("id:git-remotes.save")
	app.WaitFor("id:git-remotes.list >> role:treeitem origin", uiWait)
	if got := execGit(t, root, "remote", "get-url", "origin"); got != remote+"\n" {
		t.Fatalf("added URL = %q", got)
	}
	app.Press("id:git-remotes.edit")
	app.WaitFor("text:Edit Remote", uiWait)
	app.Clear("id:git-remotes.name")
	app.Type("id:git-remotes.name", "upstream")
	app.Press("id:git-remotes.save")
	app.WaitFor("id:git-remotes.list >> role:treeitem upstream", uiWait)
	app.Press("id:git-remotes.remove")
	waitAlert(t, app, "Remove Remote")
	app.WaitFor("text:No remotes", uiWait)
	if got := execGit(t, root, "remote"); got != "" {
		t.Fatalf("removed remote remains in config: %q", got)
	}
}

func TestGitFetchAndPull(t *testing.T) {
	root, peer, _ := remoteGitFixture(t)
	execGit(t, peer, "switch", "-qc", "topic")
	writeSearchFixture(t, peer, "shared.txt", "from topic\n")
	execGit(t, peer, "commit", "-qam", "Publish topic change")
	execGit(t, peer, "push", "-q", "origin", "topic")
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Fetch")
	app.WaitFor("text:Fetch completed", uiWait)
	if got, want := execGit(t, root, "rev-parse", "origin/topic"), execGit(t, peer, "rev-parse", "HEAD"); got != want {
		t.Fatalf("Fetch updated remote tracking ref to %q, want %q", got, want)
	}
	diskEquals(t, filepath.Join(root, "shared.txt"), "before\n")
	app.ChooseMenu("Git", "Pull…")
	app.WaitFor("text:Pull to main", uiWait)
	app.Press("id:git-pull.branch")
	app.WaitFor("role:option topic", uiWait)
	app.Press("role:option topic")
	app.Press("id:git-pull.options")
	chooseWorkbenchMenu(app, "--ff-only")
	app.Press("id:git-pull.run")
	app.WaitForGone("id:git-remote-dialog", uiWait)
	diskEquals(t, filepath.Join(root, "shared.txt"), "from topic\n")
	if branch := execGit(t, root, "branch", "--show-current"); branch != "main\n" {
		t.Fatalf("Pull switched the current branch to %q", branch)
	}
}

func TestGitUpdateProjectKeepsLocalState(t *testing.T) {
	root, peer, _ := remoteGitFixture(t)
	writeSearchFixture(t, peer, "shared.txt", "remote edit\n")
	execGit(t, peer, "commit", "-qam", "Remote change")
	execGit(t, peer, "push", "-q", "origin", "main")
	writeSearchFixture(t, root, "local.txt", "local commit\n")
	execGit(t, root, "add", "local.txt")
	execGit(t, root, "commit", "-qm", "Local commit")
	writeSearchFixture(t, root, "index.txt", "keep staged\n")
	execGit(t, root, "add", "index.txt")
	writeSearchFixture(t, root, "draft.txt", "keep draft\n")
	writeSearchFixture(t, root, "untracked.txt", "keep untracked\n")
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Update Project…")
	app.WaitFor("text:Update main from origin/main", uiWait)
	app.Press("id:git-update.rebase")
	app.Press("id:git-update.run")
	app.WaitFor("text:Project updated", uiWait)
	diskEquals(t, filepath.Join(root, "shared.txt"), "remote edit\n")
	diskEquals(t, filepath.Join(root, "local.txt"), "local commit\n")
	diskEquals(t, filepath.Join(root, "draft.txt"), "keep draft\n")
	diskEquals(t, filepath.Join(root, "untracked.txt"), "keep untracked\n")
	if got := execGit(t, root, "show", ":index.txt"); got != "keep staged\n" {
		t.Fatalf("index after update = %q", got)
	}
	if got, want := execGit(t, root, "rev-parse", "HEAD^"), execGit(t, peer, "rev-parse", "HEAD"); got != want {
		t.Fatalf("Update placed local commit on %q, want %q", got, want)
	}
	if got := execGit(t, root, "stash", "list"); got != "" {
		t.Fatalf("temporary stash after clean update = %q", got)
	}
	settings := openSettingsSearchResult(t, app, "Show options before Update", "Confirmation")
	settings.Press("id:settings.gitConfirmation.project")
	settings.Press("id:settings.gitConfirmation.showUpdate")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Press("id:notifications.balloon >> id:notifications.dismiss")
	app.WaitForGone("id:notifications.balloon", uiWait)
	writeSearchFixture(t, peer, "shared.txt", "next remote edit\n")
	execGit(t, peer, "commit", "-qam", "Next remote change")
	execGit(t, peer, "push", "-q", "origin", "main")
	app.ChooseMenu("Git", "Update Project…")
	app.WaitFor("id:notifications.balloon >> text:Project updated", uiWait)
	diskEquals(t, filepath.Join(root, "shared.txt"), "next remote edit\n")
	if app.Exists("id:git-remote-dialog") {
		t.Fatal("the project preference still opens Update options")
	}
}

func TestGitResetToRemoteKeepsUncommittedChanges(t *testing.T) {
	root, peer, _ := remoteGitFixture(t)
	writeSearchFixture(t, peer, "shared.txt", "latest remote\n")
	execGit(t, peer, "commit", "-qam", "Advance remote")
	execGit(t, peer, "push", "-q", "origin", "main")
	writeSearchFixture(t, root, "local.txt", "discarded commit\n")
	execGit(t, root, "add", "local.txt")
	execGit(t, root, "commit", "-qm", "Local only")
	writeSearchFixture(t, root, "draft.txt", "keep local draft\n")
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Update Project…")
	app.WaitFor("text:Update main from origin/main", uiWait)
	app.Press("id:git-update.reset")
	waitAlert(t, app, "Reset to the Remote Branch")
	app.WaitFor("text:Reset to origin/main", uiWait)
	if got, want := execGit(t, root, "rev-parse", "HEAD"), execGit(t, peer, "rev-parse", "HEAD"); got != want {
		t.Fatalf("reset head = %q, upstream = %q", got, want)
	}
	diskEquals(t, filepath.Join(root, "shared.txt"), "latest remote\n")
	diskEquals(t, filepath.Join(root, "draft.txt"), "keep local draft\n")
}

func TestGitPushReviewedTarget(t *testing.T) {
	root, peer, bare := remoteGitFixture(t)
	execGit(t, peer, "push", "-q", "origin", "main:refs/heads/release/candidate")
	execGit(t, root, "fetch", "-q", "origin")
	writeSearchFixture(t, root, "shared.txt", "approved push\n")
	execGit(t, root, "commit", "-qam", "Review before push")
	head := execGit(t, root, "rev-parse", "HEAD")
	original := execGit(t, bare, "rev-parse", "refs/heads/main")
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Push…")
	app.WaitFor("id:git-push.commits >> text:Review before push", uiWait)
	app.Clear("id:git-push.target")
	app.Type("id:git-push.target", "candidate")
	app.WaitFor("id:git-push.targets >> text:release/candidate", uiWait)
	app.Press("id:git-push.targets >> text:release/candidate")
	app.WaitFor("text:Push Commits to origin/release/candidate", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:git-push.run") && !app.Find("id:git-push.run").Props.Disabled
	})
	app.Press("id:git-push.run")
	app.WaitFor("text:Pushed to origin/release/candidate", uiWait)
	if got := execGit(t, bare, "rev-parse", "refs/heads/release/candidate"); got != head {
		t.Fatalf("target tip = %q, want %q", got, head)
	}
	if got := execGit(t, bare, "rev-parse", "refs/heads/main"); got != original {
		t.Fatalf("push changed main to %q", got)
	}
}

func TestGitForcePushRejectsMovedRemote(t *testing.T) {
	root, peer, bare := remoteGitFixture(t)
	execGit(t, peer, "push", "-q", "origin", "main:refs/heads/release")
	execGit(t, root, "fetch", "-q", "origin")
	writeSearchFixture(t, root, "shared.txt", "local history\n")
	execGit(t, root, "commit", "-qam", "Local rewrite")
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Push…")
	app.WaitFor("id:git-push.commits >> text:Local rewrite", uiWait)
	if !app.Find("id:git-push.force").Props.Disabled {
		t.Fatal("Force Push was enabled for the protected main branch")
	}
	app.Clear("id:git-push.target")
	app.Type("id:git-push.target", "release")
	app.Press("id:git-push.targets >> text:release")
	app.WaitFor("text:Push Commits to origin/release", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:git-push.force") && !app.Find("id:git-push.force").Props.Disabled
	})
	app.Press("id:git-push.force")
	writeSearchFixture(t, peer, "shared.txt", "new remote history\n")
	execGit(t, peer, "commit", "-qam", "Peer advance")
	execGit(t, peer, "push", "-q", "origin", "main:refs/heads/release")
	app.Press("id:git-push.run")
	waitAlert(t, app, "Force Push")
	app.WaitFor("id:git-remotes.error", uiWait)
	if got, want := execGit(t, bare, "rev-parse", "refs/heads/release"), execGit(t, peer, "rev-parse", "HEAD"); got != want {
		t.Fatalf("force with stale lease moved remote to %q, want %q", got, want)
	}
}

func TestGitRemoteSyncUpstreamAndRejectedPushRecovery(t *testing.T) {
	root, peer, bare := remoteGitFixture(t)

	// 1. New local branch without upstream: Push dialog defaults Set upstream on and configures tracking.
	execGit(t, root, "switch", "-qc", "feature/sync")
	writeSearchFixture(t, root, "feature.txt", "first feature commit\n")
	execGit(t, root, "add", "feature.txt")
	execGit(t, root, "commit", "-qm", "Feature initial")
	firstHead := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD"))

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Push…")
	app.WaitFor("id:git-push.commits >> text:Feature initial", uiWait)
	app.WaitFor("id:git-push.target-bar >> text:feature/sync has no upstream: it will be pushed as a new branch and tracked:", uiWait)
	if !app.Find("id:git-push.upstream").Props.Checked {
		t.Fatal("Set upstream should default to checked when branch has no upstream")
	}
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:git-push.run") && !app.Find("id:git-push.run").Props.Disabled
	})
	app.Press("id:git-push.run")
	app.WaitForGone("id:git-remote-dialog", uiWait)
	app.WaitFor("id:notifications.balloon >> text:Pushed to origin/feature/sync", uiWait)
	if got := strings.TrimSpace(execGit(t, bare, "rev-parse", "refs/heads/feature/sync")); got != firstHead {
		t.Fatalf("remote feature/sync = %q, want %q", got, firstHead)
	}
	if got := strings.TrimSpace(execGit(t, root, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}")); got != "origin/feature/sync" {
		t.Fatalf("configured upstream = %q, want origin/feature/sync", got)
	}

	// 2. Peer advances feature/sync while local commits a sibling file -> Push is rejected (non-fast-forward),
	//    then user recovers via Pull (Rebase) right inside the Push dialog and pushes cleanly.
	execGit(t, peer, "fetch", "-q", "origin")
	execGit(t, peer, "switch", "-qc", "feature/sync", "--track", "origin/feature/sync")
	writeSearchFixture(t, peer, "peer-note.txt", "peer commit\n")
	execGit(t, peer, "add", "peer-note.txt")
	execGit(t, peer, "commit", "-qm", "Peer advance on feature")
	execGit(t, peer, "push", "-q", "origin", "feature/sync")
	peerHead := strings.TrimSpace(execGit(t, peer, "rev-parse", "HEAD"))

	writeSearchFixture(t, root, "local-note.txt", "local commit\n")
	execGit(t, root, "add", "local-note.txt")
	execGit(t, root, "commit", "-qm", "Local advance on feature")

	if app.Exists("id:notifications.balloon >> id:notifications.dismiss") {
		app.Press("id:notifications.balloon >> id:notifications.dismiss")
		app.WaitForGone("id:notifications.balloon", uiWait)
	}
	app.ChooseMenu("Git", "Push…")
	app.WaitFor("id:git-push.commits >> text:Local advance on feature", uiWait)
	app.WaitFor("id:git-remote-dialog >> text:Push Commits to origin/feature/sync", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:git-push.run") && !app.Find("id:git-push.run").Props.Disabled
	})
	app.Press("id:git-push.run")
	app.WaitFor("id:git-remote-dialog >> text:was rejected because the remote contains newer commits", uiWait)
	app.WaitFor("id:git-push.rejection", uiWait)
	app.Press("id:git-push.recover-rebase")
	app.WaitFor("id:notifications.balloon >> text:Pulled origin/feature/sync into feature/sync", uiWait)
	app.WaitFor("id:git-push.commits >> text:Local advance on feature", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:git-push.run") && !app.Find("id:git-push.run").Props.Disabled
	})
	app.Press("id:git-push.run")
	app.WaitForGone("id:git-remote-dialog", uiWait)
	app.WaitFor("id:notifications.balloon >> text:Pushed to origin/feature/sync", uiWait)

	rebasedParent := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD^"))
	if rebasedParent != peerHead {
		t.Fatalf("rebased parent = %q, want peer head %q", rebasedParent, peerHead)
	}
	if got, want := strings.TrimSpace(execGit(t, bare, "rev-parse", "refs/heads/feature/sync")), strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD")); got != want {
		t.Fatalf("remote tip after recovery push = %q, want %q", got, want)
	}
}

func TestGitRemoteSyncProgressAndCancellation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell wrapper fixture requires unix")
	}
	root, _, _ := remoteGitFixture(t)
	realGit, err := workspace.DetectGitExecutable()
	if err != nil {
		t.Fatal(err)
	}
	wrapDir := t.TempDir()
	gateFile := filepath.Join(wrapDir, "slow.enabled")
	if err := os.WriteFile(gateFile, []byte("1"), 0600); err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(wrapDir, "slow-git-sync")
	t.Setenv("NATIVEIDEA_SYNC_REAL_GIT", realGit)
	t.Setenv("NATIVEIDEA_SYNC_GATE", gateFile)
	script := "#!/bin/sh\n" +
		"if [ -f \"$NATIVEIDEA_SYNC_GATE\" ]; then\n" +
		"  for arg in \"$@\"; do\n" +
		"    if [ \"$arg\" = \"fetch\" ] || [ \"$arg\" = \"pull\" ]; then\n" +
		"      printf 'Receiving objects: 42%% (2/5)\\r' >&2\n" +
		"      sleep 30\n" +
		"      exit 0\n" +
		"    fi\n" +
		"  done\n" +
		"fi\n" +
		"exec \"$NATIVEIDEA_SYNC_REAL_GIT\" \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)

	// Configure project Git executable to the slow wrapper so we can observe progress and cancel cleanly.
	settings := openSettingsPage(t, app, "Git")
	settings.Press("id:settings.git.project")
	settings.Type("id:settings.git.executable", wrapper)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	// 1. Cancel background Fetch from the titlebar progress widget.
	app.ChooseMenu("Git", "Fetch")
	app.WaitFor("id:git.operation.progress", uiWait)
	app.WaitFor("id:git.operation.progress >> text:Receiving objects: 42%", uiWait)
	app.Press("id:git.operation.cancel")
	app.WaitForGone("id:git.operation.progress", uiWait)
	app.WaitFor("id:notifications.balloon >> text:Fetch cancelled", uiWait)

	// 2. Dirty working tree + cancel in-flight Pull from inside the remote dialog -> local changes restored!
	writeSearchFixture(t, root, "index.txt", "staged before cancel\n")
	execGit(t, root, "add", "index.txt")
	writeSearchFixture(t, root, "draft.txt", "draft before cancel\n")
	writeSearchFixture(t, root, "untracked.txt", "untracked before cancel\n")

	if app.Exists("id:notifications.balloon >> id:notifications.dismiss") {
		app.Press("id:notifications.balloon >> id:notifications.dismiss")
		app.WaitForGone("id:notifications.balloon", uiWait)
	}
	app.ChooseMenu("Git", "Pull…")
	app.WaitFor("text:Pull to main", uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Exists("id:git-pull.run") && !app.Find("id:git-pull.run").Props.Disabled })
	app.Press("id:git-pull.run")
	app.WaitFor("id:git-remote.progress", uiWait)
	app.WaitFor("id:git-remote.progress >> text:Receiving objects: 42%", uiWait)
	app.Press("id:git-remote.cancel-op")
	app.WaitForGone("id:git-remote.progress", uiWait)
	app.WaitFor("id:notifications.balloon >> text:Pull cancelled", uiWait)
	// Dialog must be cleanly unlocked after cancellation.
	app.WaitUntil(uiWait, func() bool { return app.Exists("id:git-pull.run") && !app.Find("id:git-pull.run").Props.Disabled })
	app.Press("id:git-remote-dialog >> role:button Cancel")
	app.WaitForGone("id:git-remote-dialog", uiWait)

	// Verify all dirty uncommitted changes were restored cleanly and no temp stash leaked.
	diskEquals(t, filepath.Join(root, "draft.txt"), "draft before cancel\n")
	diskEquals(t, filepath.Join(root, "untracked.txt"), "untracked before cancel\n")
	if got := execGit(t, root, "show", ":index.txt"); got != "staged before cancel\n" {
		t.Fatalf("index.txt after cancelled pull = %q", got)
	}
	if stashes := strings.TrimSpace(execGit(t, root, "stash", "list")); stashes != "" {
		t.Fatalf("temp stash remained after cancelled pull: %q", stashes)
	}

	// Disable slow gate and confirm normal Fetch succeeds cleanly afterwards (no stale busy state).
	if err := os.Remove(gateFile); err != nil {
		t.Fatal(err)
	}
	if app.Exists("id:notifications.balloon >> id:notifications.dismiss") {
		app.Press("id:notifications.balloon >> id:notifications.dismiss")
		app.WaitForGone("id:notifications.balloon", uiWait)
	}
	app.ChooseMenu("Git", "Fetch")
	app.WaitFor("id:notifications.balloon >> text:Fetch completed", uiWait)
}

func TestGitPullLocalChangesPreservationAndMultiRoot(t *testing.T) {
	root, _, _ := remoteGitFixture(t)

	// Add a nested Git root with its own bare remote and peer.
	subBase := t.TempDir()
	subBare := filepath.Join(subBase, "sub-origin.git")
	subPeer := filepath.Join(subBase, "sub-peer")
	sub := filepath.Join(root, "subrepo")
	if err := os.MkdirAll(sub, 0700); err != nil {
		t.Fatal(err)
	}
	initGitFixture(t, sub)
	execGit(t, subBase, "init", "-q", "--bare", "-b", "main", subBare)
	writeSearchFixture(t, sub, "sub-shared.txt", "sub base\n")
	writeSearchFixture(t, sub, "sub-staged.txt", "sub staged base\n")
	writeSearchFixture(t, sub, "sub-draft.txt", "sub draft base\n")
	execGit(t, sub, "add", ".")
	execGit(t, sub, "commit", "-qm", "Sub baseline")
	execGit(t, sub, "remote", "add", "origin", subBare)
	execGit(t, sub, "push", "-qu", "origin", "main")

	execGit(t, subBase, "clone", "-q", "--", subBare, subPeer)
	execGit(t, subPeer, "config", "user.name", "Sub Peer")
	execGit(t, subPeer, "config", "user.email", "sub-peer@example.invalid")
	execGit(t, subPeer, "config", "commit.gpgsign", "false")
	writeSearchFixture(t, subPeer, "sub-shared.txt", "sub remote update\n")
	execGit(t, subPeer, "commit", "-qam", "Sub remote advance")
	execGit(t, subPeer, "push", "-q", "origin", "main")

	// Diverge subrepo locally AND leave staged, unstaged, and untracked changes.
	writeSearchFixture(t, sub, "sub-local-commit.txt", "sub local commit\n")
	execGit(t, sub, "add", "sub-local-commit.txt")
	execGit(t, sub, "commit", "-qm", "Sub local diverge")

	writeSearchFixture(t, sub, "sub-staged.txt", "keep sub staged\n")
	execGit(t, sub, "add", "sub-staged.txt")
	writeSearchFixture(t, sub, "sub-draft.txt", "keep sub draft\n")
	writeSearchFixture(t, sub, "sub-untracked.txt", "keep sub untracked\n")

	rootHeadBefore := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD"))

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)

	// Multi-root Pull dialog: switch to subrepo, hit --ff-only divergence rejection, then recover with Pull (Merge).
	app.ChooseMenu("Git", "Pull…")
	app.WaitFor("id:git-remote.repository", uiWait)
	app.Press("id:git-remote.repository")
	app.WaitFor("role:option subrepo", uiWait)
	app.Press("role:option subrepo")
	app.WaitUntil(uiWait, func() bool { return app.Exists("id:git-pull.run") && !app.Find("id:git-pull.run").Props.Disabled })

	app.Press("id:git-pull.options")
	chooseWorkbenchMenu(app, "--ff-only")
	app.Press("id:git-pull.run")
	app.WaitFor("id:git-remote-dialog >> text:Cannot fast-forward origin/main", uiWait)
	app.WaitFor("id:git-pull.rejection", uiWait)
	// Local uncommitted changes must have been preserved after the rejected --ff-only pull.
	diskEquals(t, filepath.Join(sub, "sub-draft.txt"), "keep sub draft\n")
	diskEquals(t, filepath.Join(sub, "sub-untracked.txt"), "keep sub untracked\n")
	if got := execGit(t, sub, "show", ":sub-staged.txt"); got != "keep sub staged\n" {
		t.Fatalf("sub-staged.txt after rejected pull = %q", got)
	}

	// Recover via Pull (Merge) -> merges subrepo cleanly AND restores all local uncommitted changes.
	app.Press("id:git-pull.recover-merge")
	app.WaitForGone("id:git-remote-dialog", uiWait)
	app.WaitFor("id:notifications.balloon >> text:Pulled origin/main into main", uiWait)
	diskEquals(t, filepath.Join(sub, "sub-shared.txt"), "sub remote update\n")
	diskEquals(t, filepath.Join(sub, "sub-draft.txt"), "keep sub draft\n")
	diskEquals(t, filepath.Join(sub, "sub-untracked.txt"), "keep sub untracked\n")
	if got := execGit(t, sub, "show", ":sub-staged.txt"); got != "keep sub staged\n" {
		t.Fatalf("sub-staged.txt after merge pull = %q", got)
	}
	if stashes := strings.TrimSpace(execGit(t, sub, "stash", "list")); stashes != "" {
		t.Fatalf("stash remained in subrepo after clean pull: %q", stashes)
	}
	if got := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD")); got != rootHeadBefore {
		t.Fatalf("root repository HEAD changed from %q to %q", rootHeadBefore, got)
	}
}

func TestGitUpdateProjectDialogParityAndLocalization(t *testing.T) {
	t.Run("english incoming count layout and button order", func(t *testing.T) {
		root, peer, _ := remoteGitFixture(t)
		writeSearchFixture(t, peer, "shared.txt", "remote commit 1\n")
		execGit(t, peer, "commit", "-qam", "Remote commit 1")
		writeSearchFixture(t, peer, "shared.txt", "remote commit 2\n")
		execGit(t, peer, "commit", "-qam", "Remote commit 2")
		execGit(t, peer, "push", "-q", "origin", "main")
		execGit(t, root, "fetch", "-q", "origin")
		headBefore := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD"))

		app := startLocalProject(t, root)
		app.Resize(1200, 760)
		app.Settle()
		app.WaitFor("id:git.head", uiWait)

		app.ChooseMenu("Git", "Update Project…")
		const dlg = "id:git-remote-dialog"
		app.WaitFor(dlg+" >> text:Update main from origin/main (2 incoming)", uiWait)
		app.WaitFor(dlg+" >> text:Update type:", uiWait)
		app.WaitFor("id:git-update.merge >> text:Merge incoming changes into the current branch", uiWait)
		app.WaitFor("id:git-update.merge >> text:git pull --no-rebase --ff", uiWait)
		app.WaitFor("id:git-update.rebase >> text:Rebase the current branch on top of incoming changes", uiWait)
		app.WaitFor("id:git-update.rebase >> text:git pull --rebase", uiWait)
		app.WaitFor(dlg+" >> text:Uncommitted changes are stashed before the update and restored afterwards.", uiWait)
		app.WaitFor("id:git-update.reset >> text:Reset to the Remote Branch", uiWait)
		app.WaitFor("id:git-update.hide >> text:Don't show again", uiWait)
		app.WaitFor("id:git-update.cancel >> text:Cancel", uiWait)
		app.WaitFor("id:git-update.run >> text:OK", uiWait)

		summaryView := app.Find("id:git-update.summary")
		if summaryView.Text != "Update main from origin/main (2 incoming)" {
			t.Fatalf("summary text = %q, want %q", summaryView.Text, "Update main from origin/main (2 incoming)")
		}
		if summaryView.TextStyle.Font.Family != codeFont {
			t.Fatalf("summary Font.Family = %q, want %q", summaryView.TextStyle.Font.Family, codeFont)
		}
		if got := app.Find("id:git-update.type-label").Text; got != "Update type:" {
			t.Fatalf("type-label text = %q, want %q", got, "Update type:")
		}
		if got := app.Find("id:git-update.hint").Text; got != "Uncommitted changes are stashed before the update and restored afterwards." {
			t.Fatalf("hint text = %q", got)
		}

		dlgBox := app.Find(dlg).Bounds()
		assertWithinBounds(t, "update dialog", dlgBox, core.Bounds{Size: core.Size{Width: 1200, Height: 760}})
		sections := []string{"summary", "type-label", "merge", "rebase", "hint", "footer"}
		boxes := []core.Bounds{
			summaryView.Bounds(),
			app.Find("id:git-update.type-label").Bounds(),
			app.Find("id:git-update.merge").Bounds(),
			app.Find("id:git-update.rebase").Bounds(),
			app.Find("id:git-update.hint").Bounds(),
			app.Find("id:git-update.footer").Bounds(),
		}
		for i, box := range boxes {
			assertWithinBounds(t, "git-update."+sections[i], box, dlgBox)
		}
		assertVerticalOrder(t, sections, boxes)

		cancelRect := app.Find("id:git-update.cancel").Bounds()
		okRect := app.Find("id:git-update.run").Bounds()
		if !(cancelRect.Origin.X < okRect.Origin.X) {
			t.Fatalf("expected Cancel (%v) to be to the left of OK (%v)", cancelRect, okRect)
		}
		assertHorizontalOrder(t, []string{"cancel", "ok"}, []core.Bounds{cancelRect, okRect})
		if diff := cancelRect.Origin.Y - okRect.Origin.Y; diff < -2 || diff > 2 {
			t.Fatalf("expected Cancel (%v) and OK (%v) to share the same row", cancelRect, okRect)
		}

		app.Press("id:git-update.cancel")
		app.WaitForGone(dlg, uiWait)
		if got := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD")); got != headBefore {
			t.Fatalf("Cancel mutated HEAD from %q to %q", headBefore, got)
		}
	})

	t.Run("english hides incoming count when up to date", func(t *testing.T) {
		root, _, _ := remoteGitFixture(t)
		app := startLocalProject(t, root)
		app.WaitFor("id:git.head", uiWait)

		app.ChooseMenu("Git", "Update Project…")
		app.WaitFor("id:git-remote-dialog >> text:Update main from origin/main", uiWait)
		if got := app.Find("id:git-update.summary").Text; got != "Update main from origin/main" {
			t.Fatalf("up-to-date summary = %q, want %q", got, "Update main from origin/main")
		}
		app.Press("id:git-update.cancel")
		app.WaitForGone("id:git-remote-dialog", uiWait)
	})

	t.Run("zh-Hans copy incoming count and footer button order", func(t *testing.T) {
		root, peer, _ := remoteGitFixture(t)
		writeSearchFixture(t, peer, "shared.txt", "zh remote commit 1\n")
		execGit(t, peer, "commit", "-qam", "Remote commit 1")
		writeSearchFixture(t, peer, "shared.txt", "zh remote commit 2\n")
		execGit(t, peer, "commit", "-qam", "Remote commit 2")
		execGit(t, peer, "push", "-q", "origin", "main")
		execGit(t, root, "fetch", "-q", "origin")

		app := startLocalProjectWithWorkbench(t, root, func(w *workbench) {
			w.cx.SetLocale("zh-Hans")
		}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-Hans"}))
		app.Resize(1200, 760)
		app.Settle()
		app.WaitFor("id:git.head", uiWait)

		app.ChooseMenu("Git", "更新项目…")
		const dlg = "id:git-remote-dialog"
		app.WaitFor(dlg+" >> text:更新项目", uiWait)
		app.WaitFor(dlg+" >> text:从 origin/main 更新 main（2 个传入提交）", uiWait)
		app.WaitFor(dlg+" >> text:更新类型：", uiWait)
		app.WaitFor("id:git-update.merge >> text:将传入的更改合并到当前分支", uiWait)
		app.WaitFor("id:git-update.rebase >> text:将当前分支变基到传入的更改之上", uiWait)
		app.WaitFor(dlg+" >> text:更新前会搁置未提交的更改，并在之后恢复。", uiWait)
		app.WaitFor("id:git-update.reset >> text:重置为远程分支", uiWait)
		app.WaitFor("id:git-update.hide >> text:不再显示", uiWait)
		app.WaitFor("id:git-update.cancel >> text:取消", uiWait)
		app.WaitFor("id:git-update.run >> text:确定", uiWait)

		if got := app.Find("id:git-update.summary").Text; got != "从 origin/main 更新 main（2 个传入提交）" {
			t.Fatalf("zh-Hans summary = %q", got)
		}
		if got := app.Find("id:git-update.type-label").Text; got != "更新类型：" {
			t.Fatalf("zh-Hans type-label = %q", got)
		}
		if got := app.Find("id:git-update.hint").Text; got != "更新前会搁置未提交的更改，并在之后恢复。" {
			t.Fatalf("zh-Hans hint = %q", got)
		}

		resetRect := app.Find("id:git-update.reset").Bounds()
		hideRect := app.Find("id:git-update.hide").Bounds()
		cancelRect := app.Find("id:git-update.cancel").Bounds()
		okRect := app.Find("id:git-update.run").Bounds()
		if !(cancelRect.Origin.X < okRect.Origin.X) {
			t.Fatalf("zh-Hans: expected 取消 (%v) to be to the left of 确定 (%v)", cancelRect, okRect)
		}
		assertHorizontalOrder(t, []string{"reset", "hide", "cancel", "ok"}, []core.Bounds{resetRect, hideRect, cancelRect, okRect})

		app.Press("id:git-update.cancel")
		app.WaitForGone(dlg, uiWait)
	})
}

func TestGitPushDialogMergeDiffTreeAndLayoutParity(t *testing.T) {
	setupPullMergeRepo := func(t *testing.T) string {
		t.Helper()
		root, peer, _ := remoteGitFixture(t)
		// Advance remote with 3 remote-only files.
		writeSearchFixture(t, peer, "remote1.txt", "remote 1\n")
		execGit(t, peer, "add", "remote1.txt")
		execGit(t, peer, "commit", "-qm", "Remote commit 1")
		writeSearchFixture(t, peer, "remote2.txt", "remote 2\n")
		execGit(t, peer, "add", "remote2.txt")
		execGit(t, peer, "commit", "-qm", "Remote commit 2")
		writeSearchFixture(t, peer, "remote-dir/remote3.txt", "remote 3\n")
		execGit(t, peer, "add", "remote-dir/remote3.txt")
		execGit(t, peer, "commit", "-qm", "Remote commit 3")
		execGit(t, peer, "push", "-q", "origin", "main")

		// Local makes 1 commit touching 1 nested file, then pulls/merges origin/main (creating a 2-parent merge commit).
		writeSearchFixture(t, root, "src/main/java/LocalOnly.java", "class LocalOnly {}\n")
		execGit(t, root, "add", "src/main/java/LocalOnly.java")
		execGit(t, root, "commit", "-qm", "Add LocalOnly class")
		execGit(t, root, "fetch", "-q", "origin")
		execGit(t, root, "merge", "--no-edit", "origin/main")
		return root
	}

	t.Run("english pull merge shows only local file in compact directory tree and aligns footer", func(t *testing.T) {
		root := setupPullMergeRepo(t)
		app := startLocalProject(t, root)
		app.Resize(1200, 760)
		app.Settle()
		app.WaitFor("id:git.head", uiWait)

		app.ChooseMenu("Git", "Push…")
		const dlg = "id:git-remote-dialog"
		app.WaitFor(dlg, uiWait)
		app.WaitFor("id:git-push.commits >> text:Add LocalOnly class", uiWait)
		app.WaitFor("id:git-push.files >> text:LocalOnly.java", uiWait)

		// (a) Default directory-grouped tree mode is active with compact folder collapsing and file count badge,
		//     and displays ONLY the 1 local file (never the 3 remote-only files).
		if !app.Find("id:git-push.group-dir").Props.Selected {
			t.Fatal("expected Group by Directory toggle to be active by default")
		}
		app.WaitFor(`id:git-push.files >> text:"src/main/java"`, uiWait)
		app.WaitFor(`id:git-push.files >> text:"1 file"`, uiWait)
		for _, remoteFile := range []string{"remote1.txt", "remote2.txt", "remote3.txt"} {
			if app.Exists(`id:git-push.files >> text:"` + remoteFile + `"`) {
				t.Fatalf("remote-only file %q leaked into Push dialog file tree", remoteFile)
			}
		}

		// (b) Header shows 1 file and 2 commits, and default All Outgoing Commits mode hides commit details clutter.
		app.WaitFor(`id:git-push.files-header >> text:"1 file (2 commits)"`, uiWait)
		if got := app.Find("id:git-push.files-count").Text; got != "1 file (2 commits)" {
			t.Fatalf("files header count = %q, want %q", got, "1 file (2 commits)")
		}
		if app.Exists("id:git-push.commit-details") {
			t.Fatal("commit details card should not be shown in default All Outgoing Commits mode")
		}

		// Target branch input must NOT grab unsolicited initial focus on dialog open.
		if app.Find("id:git-push.target").Focused {
			t.Fatal("git-push.target should not be focused immediately on dialog open")
		}

		// Clicking the local file opens the net diff against origin/main.
		app.Press(`id:git-push.files >> text:"LocalOnly.java"`)
		app.WaitFor("id:git-push.diff-preview", uiWait)
		app.WaitFor("id:git-push.diff-view >> text:class LocalOnly", uiWait)
		app.Press("id:git-push.diff-close")
		app.WaitForGone("id:git-push.diff-preview", uiWait)

		// Selecting the clean merge commit shows 0 files (combined diff --cc) and commit details, never remote files.
		app.Press("id:git-push.commits >> text:Merge remote-tracking branch")
		app.WaitFor("id:git-push.commit-details", uiWait)
		app.WaitFor(`id:git-push.files-header >> text:"0 files"`, uiWait)
		for _, remoteFile := range []string{"remote1.txt", "remote2.txt", "remote3.txt"} {
			if app.Exists(`id:git-push.files >> text:"` + remoteFile + `"`) {
				t.Fatalf("remote-only file %q leaked when selecting clean merge commit", remoteFile)
			}
		}

		// Clicking the selected merge commit again toggles back to All Outgoing Commits mode cleanly.
		app.Press("id:git-push.commits >> text:Merge remote-tracking branch")
		app.WaitForGone("id:git-push.commit-details", uiWait)
		app.WaitFor(`id:git-push.files-header >> text:"1 file (2 commits)"`, uiWait)
		app.WaitFor(`id:git-push.files >> text:"LocalOnly.java"`, uiWait)

		// (c) Footer button order: Cancel strictly to the left of primary Push button on the same row.
		app.WaitUntil(uiWait, func() bool {
			return app.Exists("id:git-push.run") && !app.Find("id:git-push.run").Props.Disabled
		})
		cancelRect := app.Find("id:git-push.cancel").Bounds()
		pushRect := app.Find("id:git-push.run").Bounds()
		if !(cancelRect.Origin.X < pushRect.Origin.X) {
			t.Fatalf("expected Cancel (%v) to be strictly to the left of Push (%v)", cancelRect, pushRect)
		}
		assertHorizontalOrder(t, []string{"cancel", "push"}, []core.Bounds{cancelRect, pushRect})
		if diff := cancelRect.Origin.Y - pushRect.Origin.Y; diff < -2 || diff > 2 {
			t.Fatalf("expected Cancel (%v) and Push (%v) to share the same row", cancelRect, pushRect)
		}
		dlgBox := app.Find(dlg).Bounds()
		assertWithinBounds(t, "push dialog", dlgBox, core.Bounds{Size: core.Size{Width: 1200, Height: 760}})
		assertWithinBounds(t, "push footer", app.Find("id:git-push.footer").Bounds(), dlgBox)

		app.Press("id:git-push.cancel")
		app.WaitForGone(dlg, uiWait)
	})

	t.Run("zh-Hans copy header count and footer button order", func(t *testing.T) {
		root := setupPullMergeRepo(t)
		// Publish an unprotected tracking branch at origin/main so feature/push-parity has the same
		// 2 outgoing commits (1 local + 1 pull-merge) and Force (with lease) is enabled.
		execGit(t, root, "push", "-q", "origin", "origin/main:refs/heads/feature/push-parity")
		execGit(t, root, "fetch", "-q", "origin")
		execGit(t, root, "switch", "-qc", "feature/push-parity", "main")
		execGit(t, root, "branch", "--set-upstream-to=origin/feature/push-parity", "feature/push-parity")

		app := startLocalProjectWithWorkbench(t, root, func(w *workbench) {
			w.cx.SetLocale("zh-Hans")
		}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-Hans"}))
		app.Resize(1200, 760)
		app.Settle()
		app.WaitFor("id:git.head", uiWait)

		app.ChooseMenu("Git", "推送…")
		const dlg = "id:git-remote-dialog"
		app.WaitFor(dlg, uiWait)
		app.WaitFor(`id:git-push.files >> text:"LocalOnly.java"`, uiWait)
		app.WaitFor(`id:git-push.files >> text:"src/main/java"`, uiWait)
		app.WaitFor(`id:git-push.files >> text:"1 个文件"`, uiWait)
		app.WaitFor(`id:git-push.files-header >> text:"1 个文件 (共 2 个提交)"`, uiWait)
		if got := app.Find("id:git-push.files-count").Text; got != "1 个文件 (共 2 个提交)" {
			t.Fatalf("zh-Hans files header count = %q, want %q", got, "1 个文件 (共 2 个提交)")
		}
		for _, remoteFile := range []string{"remote1.txt", "remote2.txt", "remote3.txt"} {
			if app.Exists(`id:git-push.files >> text:"` + remoteFile + `"`) {
				t.Fatalf("zh-Hans: remote-only file %q leaked into Push dialog file tree", remoteFile)
			}
		}
		app.WaitFor("id:git-push.cancel >> text:取消", uiWait)
		app.WaitFor("id:git-push.run >> text:推送", uiWait)
		app.WaitUntil(uiWait, func() bool {
			return app.Exists("id:git-push.run") && !app.Find("id:git-push.run").Props.Disabled
		})

		if app.Find("id:git-push.force").Props.Disabled {
			t.Fatal("Force (with lease) should be enabled on non-protected remote branch")
		}
		cancelRect := app.Find("id:git-push.cancel").Bounds()
		pushRect := app.Find("id:git-push.run").Bounds()
		if !(cancelRect.Origin.X < pushRect.Origin.X) {
			t.Fatalf("zh-Hans: expected 取消 (%v) to be strictly to the left of 推送 (%v)", cancelRect, pushRect)
		}
		assertHorizontalOrder(t, []string{"cancel", "push"}, []core.Bounds{cancelRect, pushRect})

		app.Press("id:git-push.cancel")
		app.WaitForGone(dlg, uiWait)
	})
}

func TestGitPushSingleCommitMatchesReview(t *testing.T) {
	const (
		remoteTip = "1111111111111111111111111111111111111111"
		otherTip  = "2222222222222222222222222222222222222222"
		commitTip = "3333333333333333333333333333333333333333"
	)
	baseReview := workspace.GitPushReview{
		Source:    workspace.GitRef{Tip: commitTip},
		RemoteTip: remoteTip,
		Commits: []workspace.GitCommit{
			{Hash: commitTip, Parents: []string{remoteTip}},
		},
	}

	if !gitPushSingleCommitMatchesReview(&baseReview, commitTip) {
		t.Fatal("expected single non-merge commit with parent == RemoteTip to match net review diff")
	}

	mergeReview := baseReview
	mergeReview.Commits = []workspace.GitCommit{
		{Hash: commitTip, Parents: []string{remoteTip, otherTip}},
	}
	if gitPushSingleCommitMatchesReview(&mergeReview, commitTip) {
		t.Fatal("merge commit must not reuse net review diff instead of --cc combined diff")
	}

	multiReview := baseReview
	multiReview.Commits = []workspace.GitCommit{
		{Hash: commitTip, Parents: []string{otherTip}},
		{Hash: otherTip, Parents: []string{remoteTip}},
	}
	if gitPushSingleCommitMatchesReview(&multiReview, commitTip) {
		t.Fatal("multi-commit review must not reuse net review diff for a single selected commit")
	}

	divergedReview := baseReview
	divergedReview.Commits = []workspace.GitCommit{
		{Hash: commitTip, Parents: []string{otherTip}},
	}
	if gitPushSingleCommitMatchesReview(&divergedReview, commitTip) {
		t.Fatal("diverged commit whose parent differs from RemoteTip must not reuse net review diff")
	}

	newBranchReview := baseReview
	newBranchReview.RemoteTip = ""
	if gitPushSingleCommitMatchesReview(&newBranchReview, commitTip) {
		t.Fatal("brand-new remote branch without RemoteTip must not assume single commit matches net review diff")
	}

	if gitPushSingleCommitMatchesReview(&baseReview, "") {
		t.Fatal("empty selected commit hash must not match")
	}
	if gitPushSingleCommitMatchesReview(nil, commitTip) {
		t.Fatal("nil review must not match")
	}
}
