package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
)

func TestGitLogRevertsAndCherryPicksCommits(t *testing.T) {
	root := gitConflictFixture(t)
	execGit(t, root, "switch", "-q", "topic")
	writeSearchFixture(t, root, "feature.txt", "portable feature\n")
	execGit(t, root, "add", "feature.txt")
	execGit(t, root, "commit", "-qm", "Portable feature")
	execGit(t, root, "switch", "-q", "main")
	writeSearchFixture(t, root, "temporary.txt", "temporary file\n")
	execGit(t, root, "add", "temporary.txt")
	execGit(t, root, "commit", "-qm", "Add temporary file")
	temporary := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD"))

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Show Git Log")
	choose := func(subject, action string) {
		t.Helper()
		row := "id:git-log-commits >> text:" + subject
		app.WaitFor(row, uiWait)
		app.RightClick(row)
		chooseWorkbenchMenu(app, action)
	}
	choose("Add temporary file", "Revert Commit")
	app.WaitFor("id:git-log-commits >> text:Revert \"Add temporary file\"", uiWait)
	if _, err := os.Stat(filepath.Join(root, "temporary.txt")); !os.IsNotExist(err) {
		t.Fatalf("reverted file still exists: %v", err)
	}
	if body := execGit(t, root, "log", "-1", "--format=%b"); !strings.Contains(body, "This reverts commit "+temporary) {
		t.Fatalf("revert message = %q", body)
	}

	choose("Portable feature", "Cherry-Pick")
	app.WaitFor("id:notifications.balloon >> text:Cherry-picked", uiWait)
	diskEquals(t, filepath.Join(root, "feature.txt"), "portable feature\n")
	parent := execGit(t, root, "rev-parse", "HEAD")
	if got := execGit(t, root, "log", "-1", "--format=%s"); got != "Portable feature\n" {
		t.Fatalf("cherry-pick subject = %q", got)
	}

	app.Type("id:git-log.search", "Topic")
	app.WaitForGone("id:git-log-commits >> text:Portable feature", uiWait)
	choose("Topic", "Cherry-Pick")
	app.WaitFor("id:git-conflicts.files >> text:notes.txt", uiWait)
	app.Press("id:git-conflicts.merge")
	app.WaitFor("id:git-merge.yours >> text:value main", uiWait)
	app.WaitFor("id:git-merge.theirs >> text:value topic", uiWait)
	app.Press("id:git-merge.accept-theirs")
	app.WaitForGone("id:git-merge", uiWait)
	app.WaitFor("id:vcs.cherryPick.continue", uiWait)
	app.Press("id:vcs.cherryPick.continue")
	app.WaitFor("id:notifications.balloon >> text:Git operation completed", uiWait)
	if got := execGit(t, root, "rev-parse", "HEAD^"); got != parent {
		t.Fatalf("resolved cherry-pick parent = %q, want %q", got, parent)
	}
	if notes := execGit(t, root, "show", "HEAD:notes.txt"); !strings.Contains(notes, "value topic") {
		t.Fatalf("resolved cherry-pick notes = %q", notes)
	}
	if branch := execGit(t, root, "branch", "--show-current"); branch != "main\n" {
		t.Fatalf("log operation switched branches to %q", branch)
	}
}

func TestGitLogAppliesSelectedCommitsInOrder(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "notes.txt", "initial\n")
	execGit(t, root, "add", "notes.txt")
	execGit(t, root, "commit", "-qm", "Initial")
	execGit(t, root, "switch", "-qc", "topic")
	writeSearchFixture(t, root, "notes.txt", "intermediate\n")
	execGit(t, root, "commit", "-qam", "Prepare notes")
	writeSearchFixture(t, root, "notes.txt", "final\n")
	execGit(t, root, "commit", "-qam", "Complete notes")
	execGit(t, root, "switch", "-q", "main")
	writeSearchFixture(t, root, "local.txt", "local draft\n")

	app, _ := startPatchProject(t, root)
	app.ChooseMenu("Git", "Show Git Log")
	const first = "id:git-log-commits >> text:Prepare notes"
	const second = "id:git-log-commits >> text:Complete notes"
	app.WaitFor(first, uiWait)
	selectBoth := func() {
		app.Press(second)
		app.PressWith(first, core.Modifiers{Platform: true})
	}
	selectBoth()
	app.RightClick(second)
	chooseWorkbenchMenu(app, "Create Patch…")
	app.WaitFor("id:git-patch-dialog >> text:2 commits", uiWait)
	app.Press("id:git-patch.destination-clipboard")
	app.Press("id:git-patch.create")
	app.WaitFor("id:notifications.balloon >> text:Patch copied to the clipboard", uiWait)
	app.ChooseMenu("Git", "Patch", "Apply Patch from Clipboard…")
	app.WaitFor("id:git-patch.apply-files >> role:treeitem notes.txt", uiWait)
	app.Press("id:git-patch.apply")
	app.WaitForGone("id:git-patch-dialog", uiWait)
	diskEquals(t, filepath.Join(root, "notes.txt"), "final\n")
	execGit(t, root, "restore", "--", "notes.txt")

	selectBoth()
	app.RightClick(first)
	chooseWorkbenchMenu(app, "Cherry-Pick")
	app.WaitFor("id:notifications.balloon >> text:Cherry-picked 2 commits", uiWait)
	if got := execGit(t, root, "log", "-2", "--format=%s"); got != "Complete notes\nPrepare notes\n" {
		t.Fatalf("cherry-pick order = %q", got)
	}
	diskEquals(t, filepath.Join(root, "notes.txt"), "final\n")
	diskEquals(t, filepath.Join(root, "local.txt"), "local draft\n")
}
