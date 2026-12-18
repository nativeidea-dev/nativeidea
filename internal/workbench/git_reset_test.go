package workbench

import (
	"path/filepath"
	"testing"
)

func TestGitResetModesAndExternalHeadChange(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "notes.txt", "before\n")
	writeSearchFixture(t, root, "local.txt", "initial local\n")
	execGit(t, root, "add", "notes.txt", "local.txt")
	execGit(t, root, "commit", "-qm", "Initial notes")
	initial := execGit(t, root, "rev-parse", "HEAD")
	writeSearchFixture(t, root, "notes.txt", "after\n")
	execGit(t, root, "commit", "-qam", "Updated notes")
	updated := execGit(t, root, "rev-parse", "HEAD")
	execGit(t, root, "tag", "updated")

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	const dialog = "id:git-reset-dialog"
	const target = "id:git-reset.target"
	const mode = "id:git-reset.mode"
	const apply = "id:git-reset.apply"
	open := func(revision string) {
		t.Helper()
		app.ChooseMenu("Git", "Reset HEAD…")
		app.WaitFor(target, uiWait)
		app.WaitUntil(uiWait, func() bool { return app.Find(target).Focused })
		app.Clear(target)
		app.Type(target, revision)
		app.WaitUntil(uiWait, func() bool { return !app.Find(apply).Props.Disabled })
	}
	choose := func(name string) {
		t.Helper()
		app.Press(mode)
		app.Press("role:option " + name)
	}
	reset := func() {
		t.Helper()
		app.Press(apply)
		app.WaitForGone(dialog, uiWait)
	}

	open("HEAD~1")
	label := app.Find(dialog + " >> text:To commit:").Bounds()
	field := app.Find(target).Bounds()
	if field.Origin.X <= label.Origin.X+label.Size.Width || app.Find(mode).Bounds().Origin.X != field.Origin.X {
		t.Fatal("the reset type and target fields are not aligned")
	}
	choose("Soft")
	reset()
	if got := execGit(t, root, "rev-parse", "HEAD"); got != initial {
		t.Fatalf("soft reset HEAD = %q, want %q", got, initial)
	}
	if got := execGit(t, root, "show", ":notes.txt"); got != "after\n" {
		t.Fatalf("soft reset changed the staged notes to %q", got)
	}
	diskEquals(t, filepath.Join(root, "notes.txt"), "after\n")

	app.Resize(400, 590)
	open("HEAD")
	app.WaitUntil(uiWait, func() bool {
		label, field := app.Find(dialog+" >> text:To commit:").Bounds(), app.Find(target).Bounds()
		return field.Origin.Y >= label.Origin.Y+label.Size.Height && field.Origin.X == label.Origin.X
	})
	reset()
	if got := execGit(t, root, "show", ":notes.txt"); got != "before\n" {
		t.Fatalf("mixed reset left %q in the index", got)
	}
	diskEquals(t, filepath.Join(root, "notes.txt"), "after\n")

	open("updated")
	choose("Hard")
	app.WaitFor(dialog+" >> text:Local changes will be lost", uiWait)
	execGit(t, root, "commit", "--allow-empty", "-qm", "External HEAD move")
	external := execGit(t, root, "rev-parse", "HEAD")
	app.Press(apply)
	app.WaitFor("id:git-reset.error", uiWait)
	if got := execGit(t, root, "rev-parse", "HEAD"); got != external {
		t.Fatalf("reset overwrote an external HEAD change: %q", got)
	}
	app.WaitUntil(uiWait, func() bool { return !app.Find(apply).Props.Disabled })
	reset()
	if got := execGit(t, root, "rev-parse", "HEAD"); got != updated {
		t.Fatalf("reviewed hard reset HEAD = %q", got)
	}
	diskEquals(t, filepath.Join(root, "notes.txt"), "after\n")

	writeSearchFixture(t, root, "local.txt", "keep this local edit\n")
	app.Resize(960, 640)
	app.ChooseMenu("Git", "Show Git Log")
	const older = "id:git-log-commits >> text:Initial notes"
	app.WaitFor(older, uiWait)
	app.RightClick(older)
	chooseWorkbenchMenu(app, "Reset Current Branch to Here…")
	app.WaitFor(dialog+" >> text:Initial notes", uiWait)
	if app.Exists(target) {
		t.Fatal("resetting to a selected commit showed an editable target")
	}
	app.Press("id:git-reset.mode.keep")
	app.WaitUntil(uiWait, func() bool { return !app.Find(apply).Props.Disabled })
	reset()
	if got := execGit(t, root, "rev-parse", "HEAD"); got != initial {
		t.Fatalf("keep reset HEAD = %q, want %q", got, initial)
	}
	diskEquals(t, filepath.Join(root, "notes.txt"), "before\n")
	diskEquals(t, filepath.Join(root, "local.txt"), "keep this local edit\n")
}
