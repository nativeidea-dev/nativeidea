package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestGitShelfAppliesSelectedFilesAndRetainsRest(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "first.txt", "first baseline\n")
	writeSearchFixture(t, root, "second.txt", "second baseline\n")
	writeSearchFixture(t, root, "nested/third.txt", "third baseline\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Baseline")
	writeSearchFixture(t, root, "first.txt", "first shelved\n")
	writeSearchFixture(t, root, "second.txt", "second shelved\n")
	writeSearchFixture(t, root, "nested/third.txt", "leave working\n")
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Uncommitted Changes", "Shelve Changes…")
	const nestedFile = "role:checkbox Include nested/third.txt"
	const nestedDisclosure = "id:git-shelf.files >> role:treeitem nested >> id:git-shelf.disclosure"
	app.WaitFor(nestedFile, uiWait)
	app.Press(nestedDisclosure)
	app.WaitForGone(nestedFile, uiWait)
	app.Press(nestedDisclosure)
	app.WaitFor(nestedFile, uiWait)
	app.Press(`id:git-shelf.files >> role:checkbox "Include nested"`)
	app.Clear("id:git-shelf.name")
	app.Type("id:git-shelf.name", "Work for later")
	app.Press("id:git-shelf.apply")
	app.WaitFor("id:git-shelf.entries >> role:treeitem Work for later", uiWait)
	app.WaitFor("id:git-shelf.preview >> text:first shelved", uiWait)
	diskEquals(t, filepath.Join(root, "first.txt"), "first baseline\n")
	diskEquals(t, filepath.Join(root, "second.txt"), "second baseline\n")
	diskEquals(t, filepath.Join(root, "nested", "third.txt"), "leave working\n")
	app.Press("id:git-shelf.rename")
	app.Clear("id:git-shelf.name")
	app.Type("id:git-shelf.name", "Reviewed shelf")
	app.Press("id:git-shelf.apply")
	app.WaitFor("id:git-shelf.entries >> role:treeitem Reviewed shelf", uiWait)
	const defaultRemove = "id:git-shelf.remove-applied"
	const preference = "id:settings.shelf.removeApplied"
	settings := openSettingsPage(t, app, "Shelf")
	if settings.Find(preference).Props.Checked {
		t.Fatal("the initial Shelf setting should keep applied files")
	}
	settings.Press(preference)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.Press("id:git-shelf.unshelve")
	app.WaitFor(defaultRemove, uiWait)
	if nsgotest.Target() == "macos" {
		app.Screenshot("git-shelf-unshelve")
	}
	if app.Find(defaultRemove).Props.Checked {
		t.Fatal("cancelling Settings changed the unshelve default")
	}
	app.WaitFor("id:git-shelf.changelist >> text:Changes (active)", uiWait)
	app.Key("escape")
	app.WaitForGone("id:git-shelf-dialog", uiWait)

	settings = openSettingsPage(t, app, "Shelf")
	settings.Press("id:settings.shelf.project")
	settings.Press(preference)
	settings.Press("id:settings.reset")
	if settings.Find(preference).Props.Checked {
		t.Fatal("Reset did not restore the inherited Shelf setting")
	}
	settings.Press(preference)
	settings.Press("id:settings.apply")
	settings.Press("id:settings.shelf.global")
	if settings.Find(preference).Props.Checked {
		t.Fatal("the project override changed the global Shelf setting")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.Press("id:git-shelf.unshelve")
	app.WaitFor("role:checkbox Include second.txt", uiWait)
	if !app.Find(defaultRemove).Props.Checked {
		t.Fatal("the unshelve dialog did not use the saved project setting")
	}
	app.Press("role:checkbox Include second.txt")
	app.Press("id:git-shelf.apply")
	app.WaitForGone("id:git-shelf-dialog", uiWait)
	app.WaitFor("id:git-shelf.preview >> text:second shelved", uiWait)
	app.WaitForGone("id:git-shelf.preview >> text:first shelved", uiWait)
	if nsgotest.Target() == "" {
		app.RightClick("id:git-shelf.entries >> text:Reviewed shelf")
		chooseWorkbenchMenu(app, "Copy as Patch to Clipboard")
		app.WaitUntil(uiWait, func() bool { return strings.Contains(app.Clipboard, "+second shelved") })
		if strings.Contains(app.Clipboard, "first.txt") {
			t.Fatalf("copied patch includes an already unshelved file: %q", app.Clipboard)
		}
	}
	diskEquals(t, filepath.Join(root, "first.txt"), "first shelved\n")
	diskEquals(t, filepath.Join(root, "second.txt"), "second baseline\n")

	writeSearchFixture(t, root, "second.txt", "external change\n")
	app.Press("id:git-shelf.unshelve")
	app.WaitFor("role:checkbox Include second.txt", uiWait)
	app.Press("id:git-shelf.apply")
	app.WaitFor("id:git-shelf.error", uiWait)
	diskEquals(t, filepath.Join(root, "second.txt"), "external change\n")
	app.Key("escape")
	app.WaitFor("id:git-shelf.entries >> role:treeitem Reviewed shelf", uiWait)
	app.Press("id:git-shelf.delete")
	waitAlert(t, app, "Delete Shelved Changes")
	app.WaitFor("text:No shelved changes", uiWait)
}

func TestGitUnshelveSilentlyUsesShelfSettingsAndChangelist(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "a.txt", "A before\n")
	writeSearchFixture(t, root, "b.txt", "B before\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Baseline")
	writeSearchFixture(t, root, "a.txt", "A shelved\n")
	writeSearchFixture(t, root, "b.txt", "B shelved\n")

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.Key("mod+k")
	app.Press("id:commit.view-options")
	chooseWorkbenchMenu(app, "New Changelist…")
	app.Type("id:git-changelist.name", "Review")
	app.Press("id:git-changelist.apply")
	app.WaitForGone("id:git-changelist-dialog", uiWait)
	app.ChooseMenu("Git", "Uncommitted Changes", "Shelve Changes…")
	app.WaitFor("role:checkbox Include b.txt", uiWait)
	app.Clear("id:git-shelf.name")
	app.Type("id:git-shelf.name", "Review")
	app.Press("id:git-shelf.apply")
	const shelf = "id:git-shelf.entries >> role:treeitem "
	app.WaitFor(shelf+"Review", uiWait)
	app.Press(shelf + "Review")
	app.Key("Right")
	app.WaitFor(shelf+"a.txt", uiWait)
	app.Press(shelf + "a.txt")
	app.Key("mod+alt+u")
	app.WaitUntil(uiWait, func() bool {
		data, _ := os.ReadFile(filepath.Join(root, "a.txt"))
		return string(data) == "A shelved\n"
	})
	if app.Exists("id:git-shelf-dialog") || !app.Exists(shelf+"a.txt") {
		t.Fatal("silent unshelve opened a dialog or removed a file with the default preference")
	}
	diskEquals(t, filepath.Join(root, "b.txt"), "B before\n")

	settings := openSettingsPage(t, app, "Shelf")
	settings.Press("id:settings.shelf.project")
	settings.Press("id:settings.shelf.removeApplied")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Press(shelf + "b.txt")
	app.Key("mod+alt+u")
	app.WaitForGone(shelf+"b.txt", uiWait)
	diskEquals(t, filepath.Join(root, "b.txt"), "B shelved\n")
	app.WaitFor(shelf+"a.txt", uiWait)

	const commit = "id:commit-changes >> role:treeitem "
	app.Key("mod+k")
	app.WaitFor(commit+"b.txt", uiWait)
	app.Press(commit + "Review")
	app.Key("Left")
	app.WaitForGone(commit+"a.txt", uiWait)
	app.WaitForGone(commit+"b.txt", uiWait)
	app.WaitFor(commit+"Changes", uiWait)
}
