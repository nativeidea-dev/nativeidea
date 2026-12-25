package workbench

import "testing"

func TestGitToolWindowOptionsMenu(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.Press("id:git.toggle")
	const trigger = "id:git.window-options"
	const menu = "id:" + popupMenuID
	const submenu = menu + ".submenu"
	app.Focus(trigger)
	app.Key("Enter")
	bounds := app.WaitFor(menu, uiWait).Bounds()
	button := app.Find(trigger).Bounds()
	if bounds.Origin.X+bounds.Size.Width != button.Origin.X+button.Size.Width ||
		bounds.Origin.Y < button.Origin.Y+button.Size.Height {
		t.Fatalf("Git options menu is not anchored below the right edge of its button, menu %v, button %v", bounds, button)
	}
	if len(app.PopupMenu) != 0 {
		t.Fatal("Git options also opened a platform popup")
	}
	app.Key("Right")
	if !app.WaitFor(submenu+" >> label:Dock Pinned", uiWait).Props.Checked {
		t.Fatal("Dock Pinned is not checked")
	}
	app.Key("Left")
	app.WaitForGone(submenu, uiWait)
	app.Hover(menu + " >> label:Move To")
	current := app.WaitFor(submenu+" >> label:Bottom Left", uiWait)
	if !current.Props.Checked || !current.Props.Disabled {
		t.Fatal("the current dock position is not checked and disabled")
	}
	app.Key("Escape")
	app.WaitForGone(submenu, uiWait)
	app.Find(menu)
	app.Key("Escape")
	app.WaitForGone(menu, uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find(trigger).Focused })

	app.Press(trigger)
	app.WaitFor(menu, uiWait)
	app.Press(trigger)
	app.WaitForGone(menu, uiWait)
	app.Press(trigger)
	app.WaitFor(menu, uiWait)
	app.Press("id:git-log.tab")
	app.WaitForGone(menu, uiWait)
	app.Press(trigger)
	chooseWorkbenchMenu(app, "Hide")
	app.WaitForGone("id:git-tool-window", uiWait)
}

func TestGitToolWindowLayoutAndPreview(t *testing.T) {
	root, _, _ := remoteGitFixture(t)
	writeSearchFixture(t, root, "shared.txt", "local revision\n")
	writeSearchFixture(t, root, "long/directory/path/untracked.txt", "new file\n")
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.Press("id:git.toggle")
	app.WaitFor("id:git-log.branches >> role:treeitem \"origin\"", uiWait)
	app.WaitFor("id:git-log.branches >> role:treeitem \"main\" >> nth=0", uiWait)
	app.WaitFor("id:git-log.details-column >> text:Select a commit to view changes", uiWait)
	if app.Exists("id:git-tool-window >> role:tab Local Changes") {
		t.Fatal("the Git tool window shows Local Changes with non-modal commits")
	}
	chooseActionByID(t, app, gitShowConsoleID)
	app.WaitFor("id:git-console >> text:Git commands run by the IDE appear here.", uiWait)
	app.ChooseMenu("Git", "Fetch")
	app.WaitFor("id:git-console >> text:git fetch", uiWait)
	app.Press("id:git-console.clear")
	app.WaitFor("id:git-console >> text:Git commands run by the IDE appear here.", uiWait)
	app.Press("id:git.hide")
	app.WaitForGone("id:git-tool-window", uiWait)

	openGitLocalChangesForTest(t, app)
	app.WaitFor("id:git-local-preview >> text:Select a file to preview its changes", uiWait)
	files := app.Find("id:git-local-files").Bounds()
	preview := app.Find("id:git-local-preview").Bounds()
	if delta := files.Size.Width - preview.Size.Width; delta < -8 || delta > 8 {
		t.Fatalf("the divider does not start in the middle, files %v, preview %v", files, preview)
	}
	const untracked = "id:git-changes >> text:untracked.txt"
	if app.Exists(untracked) {
		t.Fatal("Unversioned Files opened expanded")
	}
	app.Press("id:git-local.expand")
	app.WaitFor(untracked, uiWait)
	app.WaitFor("id:git-changes >> text:long/directory/path", uiWait)
	app.Press(untracked)
	app.WaitFor("id:git-diff >> text:new file", uiWait)
	if got := app.Find("id:git-diff.before").Text; got != "(does not exist)  untracked.txt" {
		t.Fatalf("untracked comparison label = %q", got)
	}
	app.Press("id:git-local.view-options")
	chooseWorkbenchMenu(app, "Directory")
	app.Press("id:git-local.expand")
	app.WaitFor("id:git-changes >> role:treeitem path", uiWait)
	app.WaitFor(untracked, uiWait)
	app.Press("id:git-changes >> role:treeitem shared.txt")
	app.WaitFor("id:git-diff >> text:local revision", uiWait)
	if got := app.Find("id:git-diff.before").Text; got != "HEAD  shared.txt" {
		t.Fatalf("left comparison label = %q", got)
	}
	app.Press("id:git-diff.unified")
	if !app.Find("id:git-diff.unified").Props.Selected {
		t.Fatal("the diff toolbar did not switch to the unified viewer")
	}
	app.Press("id:git-diff.split")
	app.WaitFor("id:git-diff >> text:local revision", uiWait)
	app.Press("id:git-local.view-options")
	chooseWorkbenchMenu(app, "Show Diff Preview")
	app.WaitForGone("id:git-local-preview", uiWait)
	if width := app.Find("id:git-local-files").Bounds().Size.Width; width <= files.Size.Width {
		t.Fatalf("the changes tree stayed at its split width %v", width)
	}
	app.Press("id:git-local.view-options")
	chooseWorkbenchMenu(app, "Show Diff Preview")
	app.WaitFor("id:git-diff >> text:local revision", uiWait)
	app.Press("id:git-local.rollback")
	app.WaitFor("id:git-rollback-dialog", uiWait)
	app.Press("id:git-rollback.apply")
	app.WaitForGone("id:git-rollback-dialog", uiWait)
	app.WaitForGone("id:git-changes >> role:treeitem shared.txt", uiWait)
	diskEquals(t, root+"/shared.txt", "before\n")
	writeSearchFixture(t, root, "shared.txt", "shelve this revision\n")
	app.Press("id:git.refresh")
	app.WaitFor("id:git-changes >> role:treeitem shared.txt", uiWait)
	app.Press("id:git-local.shelve")
	app.WaitFor("id:notifications.balloon >> text:Shelved Uncommitted changes", uiWait)
	diskEquals(t, root+"/shared.txt", "before\n")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:git-tab.badge.shelf") && app.Find("id:git-tab.badge.shelf").Text == "1"
	})
	app.Press("id:git-tool-window >> role:tab Shelf")
	app.WaitFor("id:git-shelf.preview >> text:shelve this revision", uiWait)
}

func TestGitToolWindowBeforeFirstCommit(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "internal/notes.txt", "draft\n")
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.Press("id:git.toggle")
	app.WaitFor("id:git-log-commits >> text:No matching commits", uiWait)
	if app.Exists("id:git-log-error") {
		t.Fatal("the log reported an error for an unborn branch")
	}
	app.Press("id:git.hide")
	app.WaitForGone("id:git-tool-window", uiWait)
	openGitLocalChangesForTest(t, app)
	app.Press("id:git-local.expand")
	app.Press("id:git-changes >> text:notes.txt")
	const newFile = "id:git-diff >> text:draft"
	app.WaitFor(newFile, uiWait)
	app.RightClick("id:git.toggle")
	chooseWorkbenchMenu(app, "Move To", "Right Top")
	app.WaitUntil(uiWait, func() bool {
		files := app.Find("id:git-local-files").Bounds()
		preview := app.Find("id:git-local-preview").Bounds()
		return preview.Origin.Y > files.Origin.Y
	})
	app.WaitFor(newFile, uiWait)
}
