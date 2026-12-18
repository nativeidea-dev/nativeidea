package workbench

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestGitMergeDialogOptionsAndManualCommit(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "local.txt", "initial\n")
	execGit(t, root, "add", "local.txt")
	execGit(t, root, "commit", "-qm", "Initial")
	initial := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD"))
	execGit(t, root, "branch", "already-merged")
	execGit(t, root, "switch", "-qc", "feature/service")
	writeSearchFixture(t, root, "service.txt", "one\n")
	execGit(t, root, "add", "service.txt")
	execGit(t, root, "commit", "-qm", "Service change")
	feature := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD"))
	execGit(t, root, "switch", "-qc", "feature/update")
	writeSearchFixture(t, root, "service.txt", "two\n")
	execGit(t, root, "commit", "-qam", "Service update")
	update := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD"))
	execGit(t, root, "switch", "-q", "main")

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	const dialog = "id:git-merge-dialog"
	const branch = "id:git-merge.branch"
	const options = "id:git-merge.options"
	const apply = "id:git-merge.apply"
	chooseBranch := func(name string) {
		t.Helper()
		app.WaitUntil(uiWait, func() bool { return app.Exists(branch) && !app.Find(branch).Props.Disabled })
		app.Press(branch)
		app.Press("role:option " + name)
		app.WaitUntil(uiWait, func() bool { return !app.Find(apply).Props.Disabled })
	}
	flag := func(name string) {
		t.Helper()
		app.Press(options)
		chooseWorkbenchMenu(app, name)
	}
	app.ChooseMenu("Git", "Merge…")
	app.WaitFor(dialog+" >> text:Merge into main", uiWait)
	app.WaitFor(dialog+" >> text:Branch ‘already-merged’ is already merged.", uiWait)
	if !app.Find(apply).Props.Disabled {
		t.Fatal("Merge is enabled for an ancestor branch")
	}
	chooseBranch("feature/service")
	command := dialog + " >> text:git merge"
	verb, target := app.Find(command).Bounds(), app.Find(branch).Bounds()
	if verb.Origin.X+verb.Size.Width >= target.Origin.X {
		t.Fatalf("merge command field order %v, %v", verb, target)
	}
	flag("--no-ff")
	app.Press(options)
	if !app.Find("id:" + popupMenuID + " >> label:--ff-only").Props.Disabled {
		t.Fatal("fast-forward only is enabled with --no-ff")
	}
	chooseWorkbenchMenu(app, "-m (commit message)")
	app.WaitFor(dialog+" >> role:group Merge options >> text:-m", uiWait)
	app.Resize(410, 620)
	app.WaitUntil(uiWait, func() bool {
		verb, target := app.Find(command).Bounds(), app.Find(branch).Bounds()
		return verb.Origin.X+verb.Size.Width < target.Origin.X && target.Origin.X+target.Size.Width <= 410
	})
	app.Type("id:git-merge.message", "Merge service changes\n\nReviewed service update.")
	app.Press(apply)
	app.WaitForGone(dialog, uiWait)
	if got := execGit(t, root, "show", "-s", "--format=%P%n%B", "HEAD"); got != initial+" "+feature+"\nMerge service changes\n\nReviewed service update.\n\n" {
		t.Fatalf("merge commit = %q", got)
	}
	merged := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD"))

	app.Resize(960, 640)
	app.ChooseMenu("Git", "Merge…")
	app.WaitFor("id:git-merge.message", uiWait)
	chooseBranch("feature/update")
	flag("-m (commit message)")
	flag("--no-commit")
	app.Press(apply)
	app.WaitFor("id:notifications.balloon >> text:Merge is ready to commit", uiWait)
	if got := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD")); got != merged {
		t.Fatalf("--no-commit advanced HEAD to %q", got)
	}
	app.Key("mod+k")
	app.WaitFor("id:commit-changes >> role:treeitem Staged Changes", uiWait)
	app.Clear("id:commit.message")
	app.Type("id:commit.message", "Finish service merge")
	app.Press("id:commit.apply")
	app.WaitFor("id:notifications.balloon >> text:1 file committed: Finish service merge", uiWait)
	if got := execGit(t, root, "show", "-s", "--format=%P%n%s", "HEAD"); got != merged+" "+update+"\nFinish service merge\n" {
		t.Fatalf("manual merge commit = %q", got)
	}
}

func TestGitMergeDialogReviewsOverwrittenChanges(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	const file = "service configuration.txt"
	writeSearchFixture(t, root, file, "base value\n")
	execGit(t, root, "add", file)
	execGit(t, root, "commit", "-qm", "Initial")
	execGit(t, root, "switch", "-qc", "topic")
	writeSearchFixture(t, root, file, "incoming value\n")
	execGit(t, root, "commit", "-qam", "Update shared configuration")
	execGit(t, root, "switch", "-q", "main")
	writeSearchFixture(t, root, file, "saved local value\n")
	execGit(t, root, "add", file)
	writeSearchFixture(t, root, file, "local working value\n")
	initial := execGit(t, root, "rev-parse", "HEAD")

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Merge…")
	app.WaitUntil(uiWait, func() bool { return app.Exists("id:git-merge.apply") && !app.Find("id:git-merge.apply").Props.Disabled })
	app.Press("id:git-merge.apply")
	const view = "id:notifications.balloon >> role:button View Files…"
	app.WaitFor(view, uiWait)
	app.Press(view)
	app.WaitFor("id:git-merge-blockers.files >> role:treeitem "+file, uiWait)
	app.WaitFor("id:git-merge-blockers.patch >> text:local working value", uiWait)
	app.Press("id:git-merge-blockers.close")
	app.WaitForGone("id:git-merge-blockers", uiWait)
	if got := execGit(t, root, "rev-parse", "HEAD"); got != initial {
		t.Fatalf("blocked merge moved HEAD to %q", got)
	}
	if got := execGit(t, root, "show", ":"+file); got != "saved local value\n" {
		t.Fatalf("blocked merge staged %q", got)
	}
	diskEquals(t, filepath.Join(root, file), "local working value\n")
}
