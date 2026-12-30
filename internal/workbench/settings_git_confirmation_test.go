package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestSettingsGitPatchSaved(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses the headless save panel and file manager")
	}
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "notes.txt", "before\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Initial")
	writeSearchFixture(t, root, "notes.txt", "after\n")
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	destination := t.TempDir()
	createPatch := func(name string) string {
		t.Helper()
		path := filepath.Join(destination, name)
		app.SaveFile = func(nsgotest.FileSave) string { return path }
		app.ChooseMenu("Git", "Patch", "Create Patch…")
		app.WaitFor("id:git-patch.export-files >> role:checkbox Include notes.txt", uiWait)
		app.Press("id:git-patch.create")
		app.WaitFor("id:notifications.balloon >> text:Patch saved to "+name, uiWait)
		return path
	}
	const prompt = "id:git-patch.saved"
	createPatch("ask.patch")
	app.WaitFor(prompt, uiWait)
	app.Press(prompt + " >> id:git-patch.saved.remember")
	app.Press(prompt + " >> id:git-patch.saved.cancel")
	app.WaitForGone(prompt, uiWait)
	createPatch("skip.patch")
	if app.Exists(prompt) || len(app.RevealedFiles) != 0 {
		t.Fatal("the remembered Cancel still prompted or revealed a file")
	}

	settings := openSettingsSearchResult(t, app, "When patch is created", "Confirmation")
	const mode = "id:settings.gitConfirmation.patchSaved"
	settings.Find(mode + ` >> text:"No"`)
	settings.Press("id:settings.gitConfirmation.project")
	settings.Press(mode)
	settings.Press(`role:option "Show in Finder"`)
	settings.Press("id:settings.apply")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	want := createPatch("show.patch")
	if !slices.Equal(app.RevealedFiles, []string{want}) || app.Exists(prompt) {
		t.Fatalf("the applied project setting revealed %v, want %q without a prompt", app.RevealedFiles, want)
	}
}

func TestSettingsGitFileHistoryLimit(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	const path = "notes.txt"
	writeSearchFixture(t, root, path, "initial\n")
	execGit(t, root, "add", path)
	execGit(t, root, "commit", "-qm", "Initial note")
	for n := 1; n <= 10; n++ {
		writeSearchFixture(t, root, path, fmt.Sprintf("revision %d\n", n))
		execGit(t, root, "commit", "-qam", fmt.Sprintf("Revision %02d", n))
	}
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.RightClick("id:folder-entries >> text:notes.txt")
	chooseWorkbenchMenu(app, "Git", "Show History for File")
	const initial = "id:git-log-commits >> role:option Initial note"
	app.WaitFor(initial, uiWait)
	settings := openSettingsSearchResult(t, app, "Limit history to", "Confirmation")
	settings.Press("id:settings.gitConfirmation.project")
	replaceNumberSetting(settings, "id:settings.gitConfirmation.historyRows", 10)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.WaitForGone(initial, uiWait)
	app.WaitFor("id:git-log-commits >> role:option Revision 01", uiWait)
	if app.Exists("id:git-log.load-more") {
		t.Fatal("file history can load past the configured limit")
	}
	app.Press("id:git-log.tab")
	app.WaitFor(initial, uiWait)
	app.Press(`role:tab "History: notes.txt"`)
	app.WaitForGone(initial, uiWait)
	settings = openSettingsSearchResult(t, app, "Limit history to", "Confirmation")
	settings.Press("id:settings.gitConfirmation.project")
	settings.Press("id:settings.gitConfirmation.limitHistory")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.WaitFor(initial, uiWait)
}

func TestSettingsGitFileConfirmation(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "tracked/one.txt", "first\n")
	writeSearchFixture(t, root, "tracked/two.txt", "second\n")
	writeSearchFixture(t, root, "keep.txt", "unchanged\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Baseline")
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	const prompt = "id:git-entry-confirmation"
	const first = "first.txt"
	create := func(name string) {
		t.Helper()
		app.Press("id:folder-entries >> role:treeitem " + filepath.Base(root))
		app.Key("mod+n")
		const input = "id:project-entry.name"
		app.WaitFor(input, uiWait)
		app.Type(input, name)
		app.Key("Enter")
		app.WaitFor(`role:tab "`+name+`"`, uiWait)
	}
	create(first)
	app.WaitFor(prompt+" >> text:"+first, uiWait)
	app.Press("id:git-entry.remember")
	app.Press("id:git-entry.stage")
	app.WaitForGone(prompt, uiWait)
	app.WaitUntil(uiWait, func() bool { return execGit(t, root, "diff", "--cached", "--name-only") == "first.txt\n" })
	create("second.txt")
	app.WaitUntil(uiWait, func() bool { return execGit(t, root, "diff", "--cached", "--name-only") == "first.txt\nsecond.txt\n" })
	if app.Exists(prompt) {
		t.Fatal("Add silently prompted for the second file")
	}
	settings := openSettingsSearchResult(t, app, "When files are created", "Confirmation")
	const add = "id:settings.gitConfirmation.created"
	settings.Find(add + ` >> text:"Add silently"`)
	settings.Press("id:settings.gitConfirmation.project")
	settings.Press(add)
	settings.Press(`role:option "Do not add"`)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	create("untracked.txt")
	if got := execGit(t, root, "status", "--porcelain", "--", "untracked.txt"); got != "?? untracked.txt\n" {
		t.Fatalf("Do not add left status %q for the new file", got)
	}
	if nsgotest.Target() != "" {
		return
	}
	trash := filepath.Join(t.TempDir(), "tracked")
	app.TrashFile = func(path string) (string, error) { return trash, os.Rename(path, trash) }
	const directory = `id:folder-entries >> text:"tracked"`
	if !app.Exists(directory) {
		app.Press("id:folder-entries >> role:treeitem " + filepath.Base(root) + " >> role:button")
	}
	app.WaitFor(directory, uiWait)
	app.RightClick(directory)
	chooseWorkbenchMenu(app, "Move to Trash")
	waitAlert(t, app, "Move to Trash")
	app.WaitFor(prompt+" >> text:Do you want to remove the following 2 files from Git?", uiWait)
	app.Press("id:git-entry.stage")
	app.WaitUntil(uiWait, func() bool {
		return execGit(t, root, "diff", "--cached", "--diff-filter=D", "--name-only") == "tracked/one.txt\ntracked/two.txt\n"
	})
	diskEquals(t, filepath.Join(trash, "one.txt"), "first\n")
}

func TestSettingsGitDropConfirmation(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	commit := func(file, subject string) {
		t.Helper()
		writeSearchFixture(t, root, file, subject+"\n")
		execGit(t, root, "add", file)
		execGit(t, root, "commit", "-qm", subject)
	}
	commit("base.txt", "Baseline")
	commit("first.txt", "Drop first")
	commit("keep.txt", "Keep middle")
	commit("second.txt", "Drop second")
	head := execGit(t, root, "rev-parse", "HEAD")
	writeSearchFixture(t, root, "base.txt", "local edit\n")
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Show Git Log")
	const first = `id:git-log-commits >> text:"Drop first"`
	const second = `id:git-log-commits >> text:"Drop second"`
	const dialog = "id:git-drop-commits"
	app.WaitFor(second, uiWait)
	app.RightClick(second)
	chooseWorkbenchMenu(app, "Drop Commit")
	app.WaitFor(dialog, uiWait)
	app.Press("id:git-drop.remember")
	app.Key("Escape")
	app.WaitForGone(dialog, uiWait)
	if got := execGit(t, root, "rev-parse", "HEAD"); got != head {
		t.Fatalf("Cancel moved HEAD from %q to %q", head, got)
	}
	settings := openSettingsSearchResult(t, app, "Ask for confirmation to drop commits", "Confirmation")
	const confirm = "id:settings.gitConfirmation.dropCommits"
	settings.Press("id:settings.gitConfirmation.project")
	if !settings.Find(confirm).Props.Checked {
		t.Fatal("canceling the drop saved the reminder setting")
	}
	settings.Press(confirm)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Press(second)
	app.PressWith(first, core.Modifiers{Platform: true})
	app.RightClick(first)
	chooseWorkbenchMenu(app, "Drop Commits")
	app.WaitFor("id:notifications.balloon >> text:Dropped 2 commits", uiWait)
	app.WaitForGone(first, uiWait)
	if app.Exists(dialog) {
		t.Fatal("dropping unpublished commits still asked for confirmation")
	}
	if got := execGit(t, root, "log", "--format=%s"); got != "Keep middle\nBaseline\n" {
		t.Fatalf("rewritten history = %q", got)
	}
	for _, file := range []string{"first.txt", "second.txt"} {
		if _, err := os.Stat(filepath.Join(root, file)); !os.IsNotExist(err) {
			t.Fatalf("dropped file %s: %v", file, err)
		}
	}
	diskEquals(t, filepath.Join(root, "base.txt"), "local edit\n")
	execGit(t, root, "update-ref", "refs/remotes/origin/main", "HEAD")
	const kept = `id:git-log-commits >> role:option "Keep middle" >> role:image`
	app.WaitFor(kept, uiWait)
	app.RightClick(kept)
	chooseWorkbenchMenu(app, "Drop Commit")
	app.WaitFor("id:notifications.balloon >> text:The commit has already been pushed to protected branch origin/main.", uiWait)
	if got := execGit(t, root, "log", "-1", "--format=%s"); got != "Keep middle\n" {
		t.Fatalf("protected branch history changed: %q", got)
	}
	execGit(t, root, "update-ref", "refs/remotes/origin/release/v1", "HEAD")
	settings = openSettingsSearchResult(t, app, "Protected branches", "Git")
	settings.Press("id:settings.git.project")
	settings.Clear("id:settings.git.protectedBranches")
	settings.Type("id:settings.git.protectedBranches", "release/*")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.RightClick(kept)
	chooseWorkbenchMenu(app, "Drop Commit")
	app.WaitFor("id:notifications.balloon >> text:The commit has already been pushed to protected branch origin/release/v1.", uiWait)
	if got := execGit(t, root, "log", "-1", "--format=%s"); got != "Keep middle\n" {
		t.Fatalf("project protected branch history changed: %q", got)
	}
}

func TestSettingsGitDiffPresentationAndDirtyDirectory(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "pkg/notes.txt", "original\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Original")
	writeSearchFixture(t, root, "pkg/notes.txt", "revision\n")
	app := startLocalProject(t, root, func(cx *core.Scope) { cx.SetAppearance(core.AppearanceLight) })
	app.WaitFor("id:git.head", uiWait)
	const folder = `id:folder-entries >> text:"pkg"`
	const file = `id:commit-changes >> role:treeitem "pkg/notes.txt"`
	const diff = "id:git-file-diff.patch"
	var initial core.Color
	if nsgotest.Target() == "" {
		initial = app.SpanStyle(folder).Color
	}
	app.Key("mod+k")
	app.WaitFor(file, uiWait)
	app.Press(file)
	app.Key("mod+d")
	app.WaitFor(`role:tab "Diff: notes.txt"`, uiWait)
	app.WaitFor(diff+" >> text:revision", uiWait)
	settings := openSettingsSearchResult(t, app, "Open diff as editor tab", "Confirmation")
	settings.Press("id:settings.gitConfirmation.project")
	settings.Press("id:settings.gitConfirmation.diffAsTab")
	settings.Press("id:settings.gitConfirmation.dirtyDirs")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	if nsgotest.Target() == "" {
		app.Press("id:project.toggle")
		app.WaitFor(folder, uiWait)
		app.WaitUntil(uiWait, func() bool { return app.SpanStyle(folder).Color != initial })
		app.Press("id:commit.toggle")
	}
	app.WaitFor(file, uiWait)
	app.WaitFor(`id:commit-changes >> text:"notes.txt"`, uiWait)
	app.WaitFor(`id:commit-changes >> text:"pkg"`, uiWait)
	app.RightClick(`id:commit-changes >> text:"notes.txt"`)
	chooseWorkbenchMenu(app, "Show Diff")
	window := app.Surface("index:1")
	window.WaitFor(diff+" >> text:revision", uiWait)
	window.Key("Escape")
	waitSettingsWindowClosed(app)
	app.ChooseMenu("Git", "Show Git Log")
	app.WaitFor(`id:git-log-files >> text:"notes.txt"`, uiWait)
	app.RightClick(`id:git-log-files >> text:"notes.txt"`)
	chooseWorkbenchMenu(app, "Show Diff")
	app.Surface("index:1").WaitFor(diff+" >> text:original", uiWait)
}
