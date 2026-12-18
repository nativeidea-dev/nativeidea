package workbench

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitStashKeepsIndexAndRestoresChanges(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "index.txt", "base\n")
	writeSearchFixture(t, root, "work.txt", "base\n")
	execGit(t, root, "add", "index.txt", "work.txt")
	execGit(t, root, "commit", "-qm", "Initial")
	writeSearchFixture(t, root, "index.txt", "staged edit\n")
	execGit(t, root, "add", "index.txt")
	writeSearchFixture(t, root, "work.txt", "working edit\n")
	writeSearchFixture(t, root, "new.txt", "untracked edit\n")

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Uncommitted Changes", "Stash Changes…")
	const message = "id:git-stash.message"
	app.WaitFor(message, uiWait)
	app.Type(message, "Pause review")
	app.Key("Enter")
	app.Type(message, "Resume after release")
	if got := app.Find(message).Text; got != "Pause review\nResume after release" {
		t.Fatalf("stash message = %q", got)
	}
	app.Press("id:git-stash.keep-index")
	app.Press("id:git-stash.include-untracked")
	app.Focus(message)
	app.Key("ctrl+enter")
	app.WaitForGone("id:git-stash", uiWait)
	if got := execGit(t, root, "diff", "--cached", "--name-only"); got != "index.txt\n" {
		t.Fatalf("keep index left %q staged", got)
	}
	diskEquals(t, filepath.Join(root, "work.txt"), "base\n")
	if _, err := os.Stat(filepath.Join(root, "new.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("untracked file was still present: %v", err)
	}
	if got := execGit(t, root, "stash", "list"); !strings.Contains(got, "Pause review") {
		t.Fatalf("stash list = %q", got)
	}
	execGit(t, root, "restore", "--staged", "--worktree", "--", "index.txt")

	app.ChooseMenu("Git", "Uncommitted Changes", "Unstash Changes…")
	app.WaitFor("id:git-unstash.list >> role:treeitem Pause review", uiWait)
	app.Press("id:git-unstash.preview")
	app.WaitFor("id:git-unstash.diff >> text:staged edit", uiWait)
	app.Press("id:git-unstash.pop")
	app.Press("id:git-unstash.index")
	app.Press("id:git-unstash.apply")
	app.WaitForGone("id:git-stash", uiWait)
	if got := execGit(t, root, "stash", "list"); got != "" {
		t.Fatalf("pop left a stash behind: %q", got)
	}
	if got := execGit(t, root, "show", ":index.txt"); got != "staged edit\n" {
		t.Fatalf("restored index = %q", got)
	}
	diskEquals(t, filepath.Join(root, "work.txt"), "working edit\n")
	diskEquals(t, filepath.Join(root, "new.txt"), "untracked edit\n")
}

func TestGitStashDropUsesNSGoDialog(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "note.txt", "base\n")
	execGit(t, root, "add", "note.txt")
	execGit(t, root, "commit", "-qm", "Initial")
	writeSearchFixture(t, root, "note.txt", "stashed draft\n")
	execGit(t, root, "stash", "push", "-m", "Draft stash to drop")

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Uncommitted Changes", "Unstash Changes…")
	app.WaitFor("id:git-unstash.list >> role:treeitem Draft stash to drop", uiWait)

	// Click Drop Stash: opens NSGo ui.Dialog (NOT OS system NSAlert).
	app.Press("id:git-unstash.drop")
	app.WaitFor("id:"+workbenchAlertDialogID, uiWait)
	if alerts := app.Alerts(); len(alerts) != 0 {
		t.Fatalf("dropping stash opened OS alert %+v instead of NSGo ui.Dialog", alerts)
	}
	if got := app.Find("id:" + workbenchAlertTitleID).Text; got != "Drop Stash" {
		t.Fatalf("drop stash dialog title = %q, want Drop Stash", got)
	}
	if got := app.Find("id:" + workbenchAlertMessageID).Text; !strings.Contains(got, "Draft stash to drop") {
		t.Fatalf("drop stash dialog message = %q, want stash description", got)
	}

	// Escape closes ONLY the confirmation dialog and preserves the stash and Unstash dialog.
	app.Key("Escape")
	app.WaitForGone("id:"+workbenchAlertDialogID, uiWait)
	app.WaitFor("id:git-stash", uiWait)
	if got := execGit(t, root, "stash", "list"); !strings.Contains(got, "Draft stash to drop") {
		t.Fatalf("escape dropped stash unexpectedly: %q", got)
	}

	// Click Drop Stash again, then Cancel: keeps the stash.
	app.Press("id:git-unstash.drop")
	app.WaitFor("id:"+workbenchAlertDialogID, uiWait)
	app.Press("id:workbench.alert.action.0")
	app.WaitForGone("id:"+workbenchAlertDialogID, uiWait)
	if got := execGit(t, root, "stash", "list"); !strings.Contains(got, "Draft stash to drop") {
		t.Fatalf("cancel dropped stash unexpectedly: %q", got)
	}

	// Click Drop Stash again, then confirm Drop Stash: drops the stash.
	app.Press("id:git-unstash.drop")
	app.WaitFor("id:"+workbenchAlertDialogID, uiWait)
	app.Press("id:workbench.alert.action.1")
	app.WaitForGone("id:"+workbenchAlertDialogID, uiWait)
	app.WaitUntil(uiWait, func() bool {
		return execGit(t, root, "stash", "list") == ""
	})
}
