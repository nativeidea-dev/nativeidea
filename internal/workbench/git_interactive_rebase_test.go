package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestGitInteractiveRebaseReordersRewordsAndSquashes(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "base.txt", "base\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Baseline")
	base := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD"))
	writeSearchFixture(t, root, "first.txt", "first\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Add first")
	first := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD"))
	writeSearchFixture(t, root, "second.txt", "second\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Add second")
	second := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD"))
	writeSearchFixture(t, root, "third.txt", "third\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Add third")
	third := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD"))

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Show Git Log")
	openInteractiveRebase(t, app, "Add first")
	const dialog = "id:git-interactive-rebase"
	firstRow := dialog + " >> id:git-rebase-plan-row." + first
	secondRow := dialog + " >> id:git-rebase-plan-row." + second
	thirdRow := dialog + " >> id:git-rebase-plan-row." + third
	app.WaitFor(firstRow, uiWait)
	app.WaitFor(secondRow, uiWait)
	app.WaitFor(thirdRow, uiWait)
	app.Press("id:git-rebase-plan.move-up." + third)
	app.WaitUntil(uiWait, func() bool {
		return app.Find(thirdRow).Bounds().Origin.Y < app.Find(secondRow).Bounds().Origin.Y
	})
	app.Press("id:git-rebase-plan.action." + third)
	app.WaitFor("role:option Squash", uiWait)
	app.Press("role:option Squash")
	app.Press("id:git-rebase-plan.action." + second)
	app.WaitFor("role:option Reword", uiWait)
	app.Press("role:option Reword")
	message := "id:git-rebase-plan.message." + second
	app.Focus(message)
	for range len("Add second") {
		app.Key("Backspace")
	}
	if got := app.Find(message).Text; got != "" {
		t.Fatalf("clearing the existing commit message left %q", got)
	}
	app.Type(message, "Edited second\n\nReviewed body.")
	app.Press("id:git-rebase-plan.start")
	app.WaitFor("id:notifications.balloon >> text:Interactive rebase completed", uiWait)
	messages := strings.TrimSpace(execGit(t, root, "log", "--reverse", "--format=%s", base+"..HEAD"))
	if messages != "Add first\nEdited second" {
		t.Fatalf("rebased messages = %q", messages)
	}
	if body := execGit(t, root, "show", "-s", "--format=%B", "HEAD"); !strings.Contains(body, "Reviewed body.") {
		t.Fatalf("rewritten commit message = %q", body)
	}
	if got := execGit(t, root, "show", "HEAD:third.txt"); got != "third\n" {
		t.Fatalf("squashed commit content = %q", got)
	}
	if got := execGit(t, root, "rev-parse", "HEAD~1^"); strings.TrimSpace(got) != base {
		t.Fatalf("rewritten first commit parent = %q, want %q", got, base)
	}
}

func TestGitInteractiveRebaseEditCanContinueOrAbort(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "base.txt", "base\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Baseline")
	writeSearchFixture(t, root, "first.txt", "first\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Add first")
	first := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD"))
	writeSearchFixture(t, root, "second.txt", "second\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Add second")
	originalHead := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD"))

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Show Git Log")
	startEdit := func() {
		t.Helper()
		openInteractiveRebase(t, app, "Add first")
		app.Press("id:git-rebase-plan.action." + first)
		app.WaitFor("role:option Stop to Edit", uiWait)
		app.Press("role:option Stop to Edit")
		app.Press("id:git-rebase-plan.start")
		app.WaitFor("id:git-conflicts.continue", uiWait)
		app.WaitUntil(uiWait, func() bool {
			return strings.Contains(app.Find("id:git-conflicts.count").Text, "Rebase paused at "+first[:8]) &&
				app.Exists("id:git-conflicts.abort") && !app.Find("id:git-conflicts.abort").Props.Disabled
		})
	}
	startEdit()
	app.Press("id:git-conflicts.abort")
	waitAlert(t, app, "Abort Rebase")
	app.WaitForGone("id:git-conflicts", uiWait)
	if got := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD")); got != originalHead {
		t.Fatalf("abort changed HEAD to %s, want %s", got, originalHead)
	}
	if _, err := os.Stat(filepath.Join(root, ".git", "rebase-merge")); !os.IsNotExist(err) {
		t.Fatalf("abort left the rebase state directory: %v", err)
	}

	startEdit()
	app.Press("id:git-conflicts.continue")
	app.WaitFor("text:Git operation completed", uiWait)
	if got := strings.TrimSpace(execGit(t, root, "log", "-1", "--format=%s")); got != "Add second" {
		t.Fatalf("continued rebase ended at %q", got)
	}
}

func openInteractiveRebase(t *testing.T, app *nsgotest.App, subject string) {
	t.Helper()
	app.WaitFor("id:git.head", uiWait)
	row := "id:git-log-commits >> text:" + subject
	app.WaitFor(row, uiWait)
	app.RightClick(row)
	app.WaitUntil(uiWait, func() bool {
		sel := `id:workbench-menu >> label:"Interactively Rebase from Here…"`
		return app.Exists(sel) && !app.Find(sel).Props.Disabled
	})
	chooseWorkbenchMenu(app, "Interactively Rebase from Here…")
	app.WaitFor("id:git-interactive-rebase", uiWait)
}
