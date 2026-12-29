package workbench

import (
	"path/filepath"
	"testing"
)

func TestSettingsAutomaticChangelists(t *testing.T) {
	root := gitConflictFixture(t)
	execGit(t, root, "switch", "-q", "topic")
	writeSearchFixture(t, root, "feature.txt", "picked with the conflict\n")
	execGit(t, root, "add", "feature.txt")
	execGit(t, root, "commit", "--amend", "-qm", "Topic", "-m", "Details from the original commit.")
	execGit(t, root, "switch", "-q", "main")
	writeSearchFixture(t, root, "index.txt", "unrelated local edit\n")
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	const auto = "id:settings.changelists.auto"
	settings := openSettingsSearchResult(t, app, "conflicted cherry-picks", "Changelists")
	settings.WaitFor(auto, uiWait)
	if settings.Find(auto).Props.Checked {
		t.Fatal("automatic changelists were enabled by default")
	}
	settings.Press(auto)
	settings.Press("id:settings.reset")
	if settings.Find(auto).Props.Checked {
		t.Fatal("Reset kept the draft value")
	}
	settings.Press(auto)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	app.ChooseMenu("Git", "Show Git Log")
	const topic = "id:git-log-commits >> text:Topic"
	app.WaitFor(topic, uiWait)
	app.RightClick(topic)
	chooseWorkbenchMenu(app, "Cherry-Pick")
	app.WaitFor("id:git-conflicts.files >> text:notes.txt", uiWait)
	app.Press("id:git-conflicts.close")
	app.WaitForGone("id:git-conflicts", uiWait)
	app.Key("mod+k")
	const list = "id:commit-changes >> role:treeitem Topic"
	const feature = "id:commit-changes >> role:treeitem feature.txt"
	const unrelated = "id:commit-changes >> role:treeitem index.txt"
	app.WaitFor(feature, uiWait)
	if app.Exists(list) {
		t.Fatal("the canceled preference created a changelist")
	}

	settings = openSettingsPage(t, app, "Changelists")
	settings.Press(auto)
	settings.Press("id:settings.apply")
	settings.WaitForGone("id:settings.reset", uiWait)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.WaitFor(list, uiWait)
	app.WaitFor(unrelated, uiWait)
	if app.Find(unrelated).Bounds().Origin.Y >= app.Find(list).Bounds().Origin.Y ||
		app.Find(feature).Bounds().Origin.Y <= app.Find(list).Bounds().Origin.Y {
		t.Fatal("the generated list did not separate the picked change from the local edit")
	}
	app.RightClick("id:commit-changes >> text:Topic")
	chooseWorkbenchMenu(app, "Edit Changelist…")
	app.WaitFor("id:git-changelist-dialog", uiWait)
	if got := app.Find("id:git-changelist.comment").Text; got != "Topic\n\nDetails from the original commit." {
		t.Fatalf("prepared message = %q", got)
	}
	app.Press("id:git-changelist-dialog >> role:button Cancel")
	app.WaitForGone("id:git-changelist-dialog", uiWait)
	settings = openSettingsPage(t, app, "Changelists")
	if !settings.Find(auto).Props.Checked {
		t.Fatal("the applied preference was lost when Settings reopened")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	openConflictDialog(t, app)
	app.Press("id:git-conflicts.merge")
	app.WaitFor("id:git-merge.theirs >> text:value topic", uiWait)
	app.Press("id:git-merge.accept-theirs")
	app.WaitForGone("id:git-merge", uiWait)
	app.WaitFor("id:vcs.cherryPick.continue", uiWait)
	app.Press("id:vcs.cherryPick.continue")
	app.WaitForGone(list, uiWait)
	if got := execGit(t, root, "show", "HEAD:feature.txt"); got != "picked with the conflict\n" {
		t.Fatalf("picked file = %q", got)
	}
	diskEquals(t, filepath.Join(root, "index.txt"), "unrelated local edit\n")
}

func TestSettingsAutomaticChangelistsForRevert(t *testing.T) {
	root := gitConflictFixture(t)
	execGit(t, root, "switch", "-q", "topic")
	writeSearchFixture(t, root, "feature.txt", "feature to revert\n")
	execGit(t, root, "add", "feature.txt")
	execGit(t, root, "commit", "--amend", "--no-edit", "-q")
	writeSearchFixture(t, root, "notes.txt", "notes changed after Topic\n")
	execGit(t, root, "commit", "-qam", "Edit notes")
	execGitConflict(t, root, "revert", "--no-edit", "HEAD^")

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	const auto = "id:settings.changelists.auto"
	const staging = "id:settings.git.staging-area"
	changeSetting := func(page, control string) {
		t.Helper()
		settings := openSettingsPage(t, app, page)
		settings.WaitFor(control, uiWait)
		settings.Press(control)
		settings.Press("id:settings.ok")
		waitSettingsWindowClosed(app)
	}
	changeSetting("Git", staging)
	changeSetting("Changelists", auto)
	app.Key("mod+k")
	app.WaitFor("id:commit-changes >> role:treeitem Staged Changes", uiWait)
	app.WaitFor("id:commit-changes >> role:treeitem feature.txt", uiWait)
	changeSetting("Changelists", auto)
	changeSetting("Git", staging)
	const list = `id:commit-changes >> text:Revert "Topic"`
	app.WaitFor("id:commit-changes >> role:treeitem Changes", uiWait)
	if app.Exists(list) {
		t.Fatal("an automatic list was recorded while the staging area was enabled")
	}
	changeSetting("Changelists", auto)
	app.WaitFor(list, uiWait)
	execGit(t, root, "revert", "--abort")
	app.Press("id:commit.refresh")
	app.WaitForGone(list, uiWait)
	diskEquals(t, filepath.Join(root, "feature.txt"), "feature to revert\n")
}
