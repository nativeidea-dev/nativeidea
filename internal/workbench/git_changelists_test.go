package workbench

import (
	"path/filepath"
	"strconv"
	"testing"
)

func TestGitChangelistFormsAndSelectedCommit(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "a.txt", "A before\n")
	writeSearchFixture(t, root, "b.txt", "B before\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Initial")
	writeSearchFixture(t, root, "a.txt", "A after\n")
	writeSearchFixture(t, root, "b.txt", "B staged\n")
	execGit(t, root, "add", "b.txt")
	writeSearchFixture(t, root, "b.txt", "B working tree\n")
	writeSearchFixture(t, root, "new.txt", "New file\n")

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.Key("mod+k")
	const tree = "id:commit-changes"
	const a = tree + " >> role:treeitem a.txt"
	const b = tree + " >> role:checkbox Include b.txt in commit"
	const fresh = tree + " >> role:checkbox Include new.txt in commit"
	const form = "id:git-changelist-dialog"
	const name = "id:git-changelist.name"
	const comment = "id:git-changelist.comment"
	const active = "id:git-changelist.active"
	const ok = "id:git-changelist.apply"
	app.WaitFor(a, uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find(b).Props.Indeterminate && !app.Find(fresh).Props.Checked })
	app.Press("id:commit.view-options")
	chooseWorkbenchMenu(app, "New Changelist…")
	app.WaitFor(name, uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find(name).Focused && app.Find(ok).Props.Disabled })
	label := app.Find(form + " >> text:Name:").Bounds()
	field := app.Find(name).Bounds()
	if field.Origin.X <= label.Origin.X || app.Find(comment).Bounds().Origin.X != field.Origin.X {
		t.Fatal("the name and comment fields are not aligned")
	}
	app.Type(name, "changes")
	app.WaitFor(form+" >> text:A changelist named ‘Changes’ already exists", uiWait)
	if !app.Find(ok).Props.Disabled {
		t.Fatal("a duplicate name can be saved")
	}
	app.Clear(name)
	app.Type(name, "Review")
	app.Type(comment, "First line\nSecond line")
	app.Press(active)
	app.Press(ok)
	app.WaitForGone(form, uiWait)
	app.WaitUntil(uiWait, func() bool { return !app.Find(b).Props.Checked && !app.Find(b).Props.Indeterminate })

	app.RightClick(tree + " >> text:Review")
	chooseWorkbenchMenu(app, "Edit Changelist…")
	app.WaitFor(comment, uiWait)
	if got := app.Find(comment).Text; got != "First line\nSecond line" || !app.Find(active).Props.Disabled {
		t.Fatalf("active list edit opened with comment %q or an editable active checkbox", got)
	}
	app.Clear(name)
	app.Type(name, "Release review")
	app.Press(ok)
	app.WaitForGone(form, uiWait)

	app.RightClick(tree + " >> text:a.txt")
	chooseWorkbenchMenu(app, "Move to Another Changelist…")
	app.WaitFor(name, uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find(name).Focused })
	if got := app.Find(name).Text; got != "Release review" || !app.Find(active).Props.Disabled {
		t.Fatalf("move form target = %q or an editable active checkbox", got)
	}
	app.Key("Down")
	const options = "id:git-changelist.name.options"
	app.WaitFor(options+" >> role:option Release review (active)", uiWait)
	if app.Exists(options + " >> role:option Changes") {
		t.Fatal("the move picker offers the source list")
	}
	app.Key("Escape")
	app.WaitForGone(options, uiWait)
	app.Resize(400, 565)
	app.WaitUntil(uiWait, func() bool {
		label, field := app.Find(form+" >> text:Name:").Bounds(), app.Find(name).Bounds()
		return field.Origin.Y >= label.Origin.Y+label.Size.Height && field.Origin.X == label.Origin.X
	})
	app.Press(ok)
	app.WaitForGone(form, uiWait)
	app.Resize(960, 640)

	app.ChooseMenu("File", "Close Project")
	app.WaitFor("id:recent.search", uiWait)
	app.Press("label:" + strconv.Quote(root))
	app.WaitFor("id:git.head", uiWait)
	app.Key("mod+k")
	const group = tree + " >> role:checkbox Include Release review in commit"
	app.WaitFor(group, uiWait)
	if got := app.Find("id:commit.message").Text; got != "First line\nSecond line" {
		t.Fatalf("initial commit message = %q", got)
	}
	app.WaitUntil(uiWait, func() bool { return app.Find(group).Props.Checked })
	app.Press(group)
	app.WaitUntil(uiWait, func() bool { return !app.Find(group).Props.Checked })
	app.Press(group)
	app.Press(fresh)
	app.Clear("id:commit.message")
	app.Type("id:commit.message", "Commit reviewed files")
	app.Press("id:commit.apply")
	app.WaitFor("id:notifications.balloon >> text:2 files committed: Commit reviewed files", uiWait)
	if got := execGit(t, root, "diff-tree", "--no-commit-id", "--name-only", "-r", "HEAD"); got != "a.txt\nnew.txt\n" {
		t.Fatalf("committed paths = %q", got)
	}
	if got := execGit(t, root, "show", ":b.txt"); got != "B staged\n" {
		t.Fatalf("excluded index entry = %q", got)
	}
	diskEquals(t, filepath.Join(root, "b.txt"), "B working tree\n")
	app.WaitForGone(a, uiWait)
	app.WaitForGone(fresh, uiWait)
	app.WaitUntil(uiWait, func() bool { return !app.Find(b).Props.Checked && !app.Find(b).Props.Indeterminate })
	app.RightClick(tree + " >> text:Changes")
	chooseWorkbenchMenu(app, "Delete Changelist")
	waitAlert(t, app, "Cancel")
	app.WaitFor(tree+" >> text:Changes", uiWait)
	app.RightClick(tree + " >> text:Changes")
	chooseWorkbenchMenu(app, "Delete Changelist")
	waitAlert(t, app, "Delete")
	app.WaitForGone(tree+" >> text:Changes", uiWait)
	app.WaitFor(b, uiWait)
}

func TestGitPatchCreatesChangelistAfterApply(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "edited.txt", "before\n")
	execGit(t, root, "add", "edited.txt")
	execGit(t, root, "commit", "-qm", "Initial")
	writeSearchFixture(t, root, "edited.txt", "after\n")
	writeSearchFixture(t, root, "added.txt", "added by patch\n")
	execGit(t, root, "add", ".")
	patch := execGit(t, root, "diff", "--cached", "--full-index")
	execGit(t, root, "restore", "--source=HEAD", "--staged", "--worktree", "--", "edited.txt", "added.txt")

	app, scope := startPatchProject(t, root)
	app.Post(func() { scope.SetClipboard(patch) })
	app.Settle()
	const dialog = "id:git-patch-dialog"
	const target = "id:git-patch.changelist"
	app.ChooseMenu("Git", "Patch", "Apply Patch from Clipboard…")
	app.WaitFor("id:git-patch.apply-files >> role:treeitem added.txt", uiWait)
	if app.Find(target).Text != "Changes" {
		t.Fatal("the active changelist is not the initial patch target")
	}
	app.Clear(target)
	app.Type(target, "From patch")
	writeSearchFixture(t, root, "edited.txt", "external edit\n")
	app.Press("id:git-patch.apply")
	app.WaitFor("id:git-patch.error", uiWait)
	app.Press(target + ".choose")
	options := target + ".options"
	app.WaitFor(options, uiWait)
	if app.Exists(options + " >> role:option From patch") {
		t.Fatal("a failed apply created a changelist")
	}
	app.Press(options + " >> role:option Changes (active)")
	app.Clear(target)
	app.Type(target, "From patch")
	writeSearchFixture(t, root, "edited.txt", "before\n")
	app.Press("id:git-patch.reload")
	app.WaitUntil(uiWait, func() bool { return !app.Find("id:git-patch.apply").Props.Disabled })
	app.Press("id:git-patch.apply")
	app.WaitForGone(dialog, uiWait)
	diskEquals(t, filepath.Join(root, "edited.txt"), "after\n")
	diskEquals(t, filepath.Join(root, "added.txt"), "added by patch\n")
	if got := execGit(t, root, "status", "--short"); got != " A added.txt\n M edited.txt\n" {
		t.Fatalf("patch status = %q", got)
	}

	app.Key("mod+k")
	const tree = "id:commit-changes"
	const added = tree + " >> role:treeitem added.txt"
	const group = tree + " >> role:treeitem From patch"
	app.WaitFor(added, uiWait)
	if app.Find(added).Bounds().Origin.Y <= app.Find(group).Bounds().Origin.Y || app.Exists(tree+" >> role:treeitem Unversioned Files") {
		t.Fatal("the applied addition did not join the target changelist")
	}
	app.RightClick(tree + " >> text:From patch")
	chooseWorkbenchMenu(app, "Commit…")
	app.WaitUntil(uiWait, func() bool { return app.Find(tree + " >> role:checkbox Include From patch in commit").Props.Checked })

	settings := openSettingsPage(t, app, "Git")
	settings.Press("id:settings.git.staging-area")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.ChooseMenu("Git", "Patch", "Apply Patch from Clipboard…")
	app.WaitFor("id:git-patch.repository", uiWait)
	if app.Exists(target) {
		t.Fatal("the target changelist is visible in staging mode")
	}
	app.Key("Escape")
	app.WaitForGone(dialog, uiWait)
}
