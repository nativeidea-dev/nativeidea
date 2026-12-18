package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestGitMultiRootMergeRebaseAndConflictRouting(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "root.txt", "root base\n")
	execGit(t, root, "add", "root.txt")
	execGit(t, root, "commit", "-qm", "Root initial")
	execGit(t, root, "switch", "-qc", "root-feature")
	writeSearchFixture(t, root, "root-feature.txt", "root feature\n")
	execGit(t, root, "add", "root-feature.txt")
	execGit(t, root, "commit", "-qm", "Root feature")
	execGit(t, root, "switch", "-q", "main")
	rootInitialHead := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD"))

	sub := filepath.Join(root, "subrepo")
	if err := os.MkdirAll(sub, 0700); err != nil {
		t.Fatal(err)
	}
	initGitFixture(t, sub)
	writeSearchFixture(t, sub, "service.txt", "base\n")
	execGit(t, sub, "add", "service.txt")
	execGit(t, sub, "commit", "-qm", "Sub initial")
	execGit(t, sub, "branch", "sub-already-merged")
	execGit(t, sub, "switch", "-qc", "sub-merge")
	writeSearchFixture(t, sub, "merged.txt", "from sub-merge\n")
	execGit(t, sub, "add", "merged.txt")
	execGit(t, sub, "commit", "-qm", "Sub merge change")
	subMergeHead := strings.TrimSpace(execGit(t, sub, "rev-parse", "HEAD"))
	execGit(t, sub, "switch", "-q", "main")
	writeSearchFixture(t, sub, "main-only.txt", "main work\n")
	execGit(t, sub, "add", "main-only.txt")
	execGit(t, sub, "commit", "-qm", "Sub main work")
	execGit(t, sub, "switch", "-qc", "sub-base")
	writeSearchFixture(t, sub, "shared.txt", "base line\n")
	execGit(t, sub, "add", "shared.txt")
	execGit(t, sub, "commit", "-qm", "Sub base")
	subBaseHead := strings.TrimSpace(execGit(t, sub, "rev-parse", "HEAD"))
	execGit(t, sub, "switch", "-qc", "sub-topic", "main")
	writeSearchFixture(t, sub, "topic.txt", "topic change\n")
	execGit(t, sub, "add", "topic.txt")
	execGit(t, sub, "commit", "-qm", "Sub topic")
	// Add a conflicting branch on subrepo to verify conflict + abort/continue routing on non-default root.
	execGit(t, sub, "switch", "-qc", "sub-conflict-base", "sub-base")
	writeSearchFixture(t, sub, "shared.txt", "base version\n")
	execGit(t, sub, "commit", "-qam", "Sub conflict base")
	execGit(t, sub, "switch", "-qc", "sub-conflict-topic", "sub-base")
	writeSearchFixture(t, sub, "shared.txt", "topic version\n")
	execGit(t, sub, "commit", "-qam", "Sub conflict topic")
	execGit(t, sub, "switch", "-q", "main")

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)

	// 1. Multi-root Merge dialog: root defaults to ".", switching to "subrepo" updates status, branches, already-merged check, and writes to subrepo only.
	const mergeDialog = "id:git-merge-dialog"
	const mergeRepo = "id:git-merge.repository"
	const mergeBranch = "id:git-merge.branch"
	const mergeApply = "id:git-merge.apply"
	app.ChooseMenu("Git", "Merge…")
	app.WaitFor(mergeRepo, uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Exists(mergeBranch) && !app.Find(mergeBranch).Props.Disabled })
	// Default root (".") offers root-feature and not sub-merge.
	app.Press(mergeBranch)
	app.WaitFor("role:option root-feature", uiWait)
	if app.Exists("role:option sub-merge") {
		t.Fatal("root repository branch picker leaked subrepo branch")
	}
	app.Key("Escape")

	// Switch to subrepo.
	app.Press(mergeRepo)
	app.Press("role:option subrepo")
	app.WaitFor(mergeDialog+" >> text:Branch ‘sub-already-merged’ is already merged.", uiWait)
	if !app.Find(mergeApply).Props.Disabled {
		t.Fatal("Merge is enabled for an already-merged branch on selected subrepo")
	}
	app.Press(mergeBranch)
	app.WaitFor("role:option sub-merge", uiWait)
	if app.Exists("role:option root-feature") {
		t.Fatal("subrepo branch picker still shows root branch")
	}
	app.Press("role:option sub-merge")
	app.WaitUntil(uiWait, func() bool { return !app.Find(mergeApply).Props.Disabled })
	app.Press(mergeApply)
	app.WaitForGone(mergeDialog, uiWait)

	// Verify merge committed in subrepo and root stayed untouched.
	if got := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD")); got != rootInitialHead {
		t.Fatalf("root HEAD changed after subrepo merge: got %s, want %s", got, rootInitialHead)
	}
	if _, err := os.Stat(filepath.Join(root, "merged.txt")); err == nil {
		t.Fatal("subrepo merge wrote merged.txt into root repository")
	}
	diskEquals(t, filepath.Join(sub, "merged.txt"), "from sub-merge\n")
	if parents := strings.Fields(execGit(t, sub, "show", "-s", "--format=%P", "HEAD")); len(parents) != 2 || parents[1] != subMergeHead {
		t.Fatalf("subrepo merge parents = %v, want second parent %s", parents, subMergeHead)
	}

	// 2. Multi-root Rebase dialog: switch to subrepo, validate revision preview against subrepo (not root), and rebase sub-topic onto sub-base.
	const rebaseDialog = "id:git-rebase-dialog"
	const rebaseRepo = "id:git-rebase.repository"
	const rebaseUpstream = "id:git-rebase.upstream"
	const rebaseOptions = "id:git-rebase.options"
	const rebaseBranch = "id:git-rebase.branch"
	const rebaseApply = "id:git-rebase.apply"
	app.ChooseMenu("Git", "Rebase…")
	app.WaitFor(rebaseRepo, uiWait)
	app.Press(rebaseRepo)
	app.Press("role:option subrepo")
	app.WaitFor(rebaseDialog+" >> text:Rebase main", uiWait)
	// root-feature does not exist in subrepo -> preview must reject it.
	app.Type(rebaseUpstream, "root-feature")
	app.WaitFor(rebaseDialog+" >> text:Commit ‘root-feature’ was not found.", uiWait)
	if !app.Find(rebaseApply).Props.Disabled {
		t.Fatal("Rebase enabled for a revision that only exists in the root repository")
	}
	app.Clear(rebaseUpstream)
	app.Press(rebaseUpstream + ".choose")
	chooseWorkbenchMenu(app, "sub-base")
	// Switch branch to sub-topic via --switch-branch.
	app.Press(rebaseOptions)
	chooseWorkbenchMenu(app, "Switch to branch")
	app.WaitFor(rebaseBranch, uiWait)
	app.Press(rebaseBranch)
	app.Press("role:option sub-topic")
	app.WaitUntil(uiWait, func() bool { return !app.Find(rebaseApply).Props.Disabled })
	app.Press(rebaseApply)
	app.WaitForGone(rebaseDialog, uiWait)

	if got := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD")); got != rootInitialHead {
		t.Fatalf("root HEAD changed after subrepo rebase: got %s, want %s", got, rootInitialHead)
	}
	if got := strings.TrimSpace(execGit(t, sub, "branch", "--show-current")); got != "sub-topic" {
		t.Fatalf("subrepo branch = %q, want sub-topic", got)
	}
	if got := strings.TrimSpace(execGit(t, sub, "show", "-s", "--format=%P", "HEAD")); got != subBaseHead {
		t.Fatalf("subrepo rebased parent = %q, want %q", got, subBaseHead)
	}

	// 3. Multi-root Rebase conflict + resolve + continue on subrepo, verifying root stays untouched.
	execGit(t, sub, "switch", "-q", "sub-conflict-topic")
	app.ChooseMenu("Git", "Rebase…")
	app.WaitFor(rebaseRepo, uiWait)
	app.Press(rebaseRepo)
	app.Press("role:option subrepo")
	app.WaitFor(rebaseDialog+" >> text:Rebase sub-conflict-topic", uiWait)
	app.Clear(rebaseUpstream)
	app.Press(rebaseUpstream + ".choose")
	chooseWorkbenchMenu(app, "sub-conflict-base")
	app.WaitUntil(uiWait, func() bool { return !app.Find(rebaseApply).Props.Disabled })
	app.Press(rebaseApply)
	app.WaitFor("id:git-conflicts.files >> text:shared.txt", uiWait)
	app.Press("id:git-conflicts.yours")
	app.WaitFor("text:All conflicts resolved", uiWait)
	app.Press("id:git-conflicts.continue")
	app.WaitFor("text:Git operation completed", uiWait)
	diskEquals(t, filepath.Join(sub, "shared.txt"), "topic version\n")
	if got := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD")); got != rootInitialHead {
		t.Fatalf("root HEAD changed after subrepo conflict continue: got %s, want %s", got, rootInitialHead)
	}
}

func TestGitMultiRootApplyPatchRouting(t *testing.T) {
	// Sibling-only multi-root workspace (no .git at project root).
	root := t.TempDir()
	repoA := filepath.Join(root, "repo-a")
	repoB := filepath.Join(root, "repo-b")
	if err := os.MkdirAll(repoA, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(repoB, 0700); err != nil {
		t.Fatal(err)
	}
	initGitFixture(t, repoA)
	writeSearchFixture(t, repoA, "alpha.txt", "alpha initial\n")
	execGit(t, repoA, "add", "alpha.txt")
	execGit(t, repoA, "commit", "-qm", "Repo A initial")

	initGitFixture(t, repoB)
	writeSearchFixture(t, repoB, "target.txt", "before in repo-b\n")
	execGit(t, repoB, "add", "target.txt")
	execGit(t, repoB, "commit", "-qm", "Repo B initial")
	writeSearchFixture(t, repoB, "target.txt", "after in repo-b\n")
	writeSearchFixture(t, repoB, "added.txt", "new in repo-b\n")
	execGit(t, repoB, "add", "target.txt", "added.txt")
	patch := execGit(t, repoB, "diff", "--cached", "--full-index")
	execGit(t, repoB, "restore", "--source=HEAD", "--staged", "--worktree", "--", "target.txt", "added.txt")

	var scope *core.Scope
	var rootsCount atomic.Int32
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		scope = cx
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		openTrustedFixture(t, w, root)
		cx.Effect(func() {
			if p := w.project.Get(); p != nil {
				rootsCount.Store(int32(len(p.git.roots.Get())))
			}
		})
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(960, 640))
	app.WaitFor("id:project-name", uiWait)
	app.WaitUntil(uiWait, func() bool { return rootsCount.Load() == 2 })
	if nsgotest.Target() != "" {
		type clipboard struct {
			items []core.ClipboardItem
			err   error
		}
		read := make(chan clipboard, 1)
		app.Post(func() {
			scope.ReadClipboardItems(func(items []core.ClipboardItem, err error) { read <- clipboard{items, err} })
		})
		app.WaitUntil(uiWait, func() bool { return len(read) != 0 })
		saved := <-read
		if saved.err != nil {
			t.Fatal(saved.err)
		}
		t.Cleanup(func() {
			written := make(chan error, 1)
			app.Post(func() { scope.WriteClipboardItems(saved.items, func(err error) { written <- err }) })
			app.WaitUntil(uiWait, func() bool { return len(written) != 0 })
			if err := <-written; err != nil {
				t.Error(err)
			}
		})
	}
	app.Post(func() { scope.SetClipboard(patch) })
	app.Settle()

	// Apply Patch from Clipboard is enabled for sibling-only multi-root workspaces even without a root .git directory.
	const dialog = "id:git-patch-dialog"
	const repoSelect = "id:git-patch.repository"
	const files = "id:git-patch.apply-files"
	const apply = "id:git-patch.apply"
	app.ChooseMenu("Git", "Patch", "Apply Patch from Clipboard…")
	app.WaitFor(dialog, uiWait)
	app.WaitFor(repoSelect, uiWait)
	app.WaitFor(files+" >> role:treeitem added.txt", uiWait)
	// On repo-a, target.txt does not exist so only 1 of 2 files is selected/eligible.
	app.WaitUntil(uiWait, func() bool { return app.Find("id:git-patch.count").Text == "1 of 2 selected" })

	// Switch repository selector to repo-b -> both files become eligible and preview reads from repo-b.
	app.Press(repoSelect)
	app.Press("role:option repo-b")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:git-patch.count").Text == "2 files" && !app.Find(apply).Props.Disabled })

	// Open diff preview for target.txt and confirm it previews against repo-b.
	app.Press(files + " >> role:treeitem target.txt")
	app.Press("id:git-patch.show-diff")
	app.WaitUntil(uiWait, func() bool { return len(app.Surfaces()) == 2 })
	preview := app.Surface("index:1")
	preview.WaitFor("id:git-patch.preview", uiWait)
	preview.Press("id:git-patch-diff.close")
	app.WaitUntil(uiWait, func() bool { return len(app.Surfaces()) == 1 })

	// Apply patch and confirm repo-b received both changes while repo-a remained untouched.
	app.Press(apply)
	app.WaitForGone(dialog, uiWait)
	diskEquals(t, filepath.Join(repoB, "target.txt"), "after in repo-b\n")
	diskEquals(t, filepath.Join(repoB, "added.txt"), "new in repo-b\n")
	if got := execGit(t, repoA, "status", "--short"); got != "" {
		t.Fatalf("repo-a was modified by repo-b patch: %q", got)
	}
	if _, err := os.Stat(filepath.Join(repoA, "added.txt")); err == nil {
		t.Fatal("repo-a unexpectedly received added.txt")
	}
}
