package workbench

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestGitRebaseDialogOntoPreservesLocalChanges(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "local.txt", "initial\n")
	execGit(t, root, "add", "local.txt")
	execGit(t, root, "commit", "-qm", "Initial")
	execGit(t, root, "tag", "old-base")
	execGit(t, root, "switch", "-qc", "feature")
	writeSearchFixture(t, root, "feature.txt", "feature\n")
	execGit(t, root, "add", "feature.txt")
	execGit(t, root, "commit", "-qm", "Feature work")
	execGit(t, root, "switch", "-qc", "integration", "main")
	writeSearchFixture(t, root, "integration.txt", "integration\n")
	execGit(t, root, "add", "integration.txt")
	execGit(t, root, "commit", "-qm", "Integration work")
	base := execGit(t, root, "rev-parse", "HEAD")
	execGit(t, root, "switch", "-q", "feature")
	writeSearchFixture(t, root, "local.txt", "staged text\n")
	execGit(t, root, "add", "local.txt")
	writeSearchFixture(t, root, "local.txt", "working text\n")
	writeSearchFixture(t, root, "untracked.txt", "untracked\n")

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Rebase…")
	const dialog = "id:git-rebase-dialog"
	const command = dialog + " >> text:git rebase"
	const upstream = "id:git-rebase.upstream"
	const oldBase = "id:git-rebase.old-base"
	const newBase = "id:git-rebase.onto"
	const options = "id:git-rebase.options"
	const apply = "id:git-rebase.apply"
	app.WaitFor(dialog+" >> text:Rebase feature", uiWait)
	verb, upstreamField := app.Find(command).Bounds(), app.Find(upstream).Bounds()
	if verb.Origin.X+verb.Size.Width >= upstreamField.Origin.X || !app.Find(apply).Props.Disabled {
		t.Fatal("wide command row overlaps or its incomplete form is enabled")
	}
	app.Type(upstream, "missing-revision")
	app.WaitFor(dialog+" >> text:Commit ‘missing-revision’ was not found.", uiWait)
	if !app.Find(apply).Props.Disabled {
		t.Fatal("Rebase is enabled with an unknown revision")
	}
	app.Press(upstream + ".choose")
	chooseWorkbenchMenu(app, "integration")
	app.WaitUntil(uiWait, func() bool { return !app.Find(apply).Props.Disabled })
	flag := func(label string) {
		t.Helper()
		app.Press(options)
		chooseWorkbenchMenu(app, label)
	}
	flag("--onto")
	app.WaitFor(oldBase, uiWait)
	if app.Find(newBase).Text != "integration" || !app.Find(apply).Props.Disabled {
		t.Fatal("--onto did not move Upstream into New base and require Old base")
	}
	app.Press(oldBase + ".choose")
	chooseWorkbenchMenu(app, "old-base")
	flag("--rebase-merges")
	flag("--keep-empty")
	app.WaitFor(dialog+" >> role:group Rebase options >> text:--keep-empty", uiWait)
	app.Resize(410, 620)
	app.WaitUntil(uiWait, func() bool {
		verb, old, new := app.Find(command).Bounds(), app.Find(oldBase).Bounds(), app.Find(newBase).Bounds()
		return verb.Origin.X+verb.Size.Width < new.Origin.X && new.Origin.X+new.Size.Width <= 410 && old.Origin.Y >= new.Origin.Y+new.Size.Height
	})
	app.WaitUntil(uiWait, func() bool { return !app.Find(apply).Props.Disabled })
	app.Press(apply)
	app.WaitForGone(dialog, uiWait)
	if got := execGit(t, root, "show", "-s", "--format=%P%n%s", "HEAD"); got != base+"Feature work\n" {
		t.Fatalf("rebased commit = %q, expected integration parent %q", got, strings.TrimSpace(base))
	}
	if got := execGit(t, root, "show", ":local.txt"); got != "staged text\n" {
		t.Fatalf("restored index = %q", got)
	}
	diskEquals(t, filepath.Join(root, "local.txt"), "working text\n")
	diskEquals(t, filepath.Join(root, "untracked.txt"), "untracked\n")
	if got := execGit(t, root, "stash", "list"); got != "" {
		t.Fatalf("the temporary stash remained after successful restore: %q", got)
	}
}

func TestGitRebaseDialogRestoresChangesAfterReopenAndContinue(t *testing.T) {
	root := gitConflictFixture(t)
	execGit(t, root, "switch", "-q", "topic")
	writeSearchFixture(t, root, "outside-conflict.txt", "base\n")
	execGit(t, root, "add", "outside-conflict.txt")
	execGit(t, root, "commit", "-qm", "Add another file")
	writeSearchFixture(t, root, "outside-conflict.txt", "staged\n")
	execGit(t, root, "add", "outside-conflict.txt")
	writeSearchFixture(t, root, "outside-conflict.txt", "working\n")
	writeSearchFixture(t, root, "kept.txt", "untracked\n")

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Rebase…")
	app.WaitFor("id:git-rebase-dialog >> text:Rebase topic", uiWait)
	app.Press("id:git-rebase.upstream.choose")
	chooseWorkbenchMenu(app, "main")
	app.WaitUntil(uiWait, func() bool { return !app.Find("id:git-rebase.apply").Props.Disabled })
	app.Press("id:git-rebase.apply")
	app.WaitFor("id:git-conflicts.files >> text:notes.txt", uiWait)
	if got := execGit(t, root, "stash", "list"); !strings.Contains(got, "NativeIDEA Rebase") {
		t.Fatalf("local changes were not saved during the conflict: %q", got)
	}
	app.Press("id:git-conflicts.close")
	app.WaitForGone("id:git-conflicts", uiWait)
	app.ChooseMenu("File", "Close Project")
	app.WaitFor("id:recent.search", uiWait)
	app.Press("label:" + strconv.Quote(root))
	app.WaitFor("id:git.operation.conflicts", uiWait)
	app.Press("id:git.operation.conflicts")
	app.WaitFor("id:git-conflicts.files >> text:notes.txt", uiWait)
	app.Press("id:git-conflicts.yours")
	app.WaitFor("text:All conflicts resolved", uiWait)
	app.Press("id:git-conflicts.continue")
	app.WaitFor("text:Git operation completed", uiWait)
	if got := execGit(t, root, "show", ":outside-conflict.txt"); got != "staged\n" {
		t.Fatalf("restored index = %q", got)
	}
	diskEquals(t, filepath.Join(root, "outside-conflict.txt"), "working\n")
	diskEquals(t, filepath.Join(root, "kept.txt"), "untracked\n")
	if got := execGit(t, root, "stash", "list"); got != "" {
		t.Fatalf("restoring local changes left the stash %q", got)
	}
}
