package workbench

import (
	"path/filepath"
	"testing"
)

func TestGitBranchComparison(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	const file = "branch.txt"
	writeSearchFixture(t, root, file, "common\n")
	execGit(t, root, "add", file)
	execGit(t, root, "commit", "-qm", "Shared ancestor")
	execGit(t, root, "switch", "-qc", "topic")
	writeSearchFixture(t, root, file, "topic side\n")
	execGit(t, root, "commit", "-qam", "Only on topic")
	execGit(t, root, "switch", "-q", "main")
	writeSearchFixture(t, root, file, "main side\n")
	execGit(t, root, "commit", "-qam", "Only on main")

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.Press("id:git.branch")
	app.WaitFor("id:git-branches.search", uiWait)
	app.Type("id:git-branches.search", "topic")
	app.WaitFor("id:git-branches.tree >> role:treeitem topic", uiWait)
	app.Submit("id:git-branches.search")
	app.Press("id:git-branches.actions >> role:menuitem Compare with ‘main’")
	app.WaitFor("role:tab Compare main with topic", uiWait)
	app.WaitFor("id:git-compare.incoming >> id:git-log-commits >> text:Only on topic", uiWait)
	app.WaitFor("id:git-compare.outgoing >> id:git-log-commits >> text:Only on main", uiWait)
	app.WaitForGone("id:git-branch-comparison >> text:Shared ancestor", uiWait)
	app.Press("id:git-compare.diff")
	app.WaitUntil(uiWait, func() bool { return len(app.Surfaces()) == 2 })
	diff := app.Surface("index:1")
	diff.WaitFor("id:git-comparison.files >> role:treeitem branch.txt", uiWait)
	diff.WaitFor("id:git-comparison.patch >> text:topic side", uiWait)
	diff.WaitFor("id:git-comparison.patch >> text:main side", uiWait)
	diskEquals(t, filepath.Join(root, file), "main side\n")
	if got := execGit(t, root, "branch", "--show-current"); got != "main\n" {
		t.Fatalf("branch comparison checked out %q", got)
	}
	app.ChooseMenu("File", "Close Project")
	app.WaitFor("id:welcome", uiWait)
	app.WaitUntil(uiWait, func() bool { return len(app.Surfaces()) == 1 })
}

func TestGitWorkingTreeComparison(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	const file = "branch.txt"
	writeSearchFixture(t, root, file, "committed version\n")
	execGit(t, root, "add", file)
	execGit(t, root, "commit", "-qm", "Baseline")
	execGit(t, root, "branch", "topic")
	writeSearchFixture(t, root, file, "working version\n")
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.Press("id:git.branch")
	app.WaitFor("id:git-branches.search", uiWait)
	app.Type("id:git-branches.search", "topic")
	app.WaitFor("id:git-branches.tree >> role:treeitem topic", uiWait)
	app.Submit("id:git-branches.search")
	app.Press("id:git-branches.actions >> role:menuitem Show Diff with Working Tree")
	const pane = "id:worktree-comparison-window"
	app.WaitFor(pane, uiWait)
	app.WaitFor("id:project-stripe >> id:compare.toggle", uiWait)
	app.WaitFor("id:worktree-comparison.files >> role:treeitem branch.txt", uiWait)
	app.Press("id:worktree-comparison.swap")
	app.WaitFor(pane+" >> text:Changes between Working Tree and topic", uiWait)
	app.Press("id:worktree-comparison.diff")
	app.WaitFor("role:tab Diff: branch.txt", uiWait)
	app.WaitFor("id:worktree-comparison.patch >> text:committed version", uiWait)
	app.WaitFor("id:worktree-comparison.patch >> text:working version", uiWait)
	app.Press("id:worktree-comparison.source")
	app.WaitFor("id:document-editor >> text:working version", uiWait)
	app.Press("id:worktree-comparison.close")
	app.WaitForGone(pane, uiWait)
	app.WaitForGone("id:compare.toggle", uiWait)
	diskEquals(t, filepath.Join(root, file), "working version\n")
}
