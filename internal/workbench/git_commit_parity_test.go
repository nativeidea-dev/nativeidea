package workbench

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
)

func TestCommitStripeBadgeHeaderToolbarAndFileRowsParity(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "conf/config.exp.yml", "env: dev\n")
	writeSearchFixture(t, root, "root.txt", "before\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Initial")

	writeSearchFixture(t, root, "conf/config.exp.yml", "env: prod\n")
	writeSearchFixture(t, root, "root.txt", "after\n")
	writeSearchFixture(t, root, "extra.txt", "untracked\n")

	app := startLocalProject(t, root)
	app.Resize(1100, 700)
	app.Settle()

	// 1. Left stripe Commit icon shows the exact uncommitted file count badge (3).
	app.WaitFor("id:project-stripe >> id:commit.stripe-count", uiWait)
	if got := app.Find("id:project-stripe >> id:commit.stripe-count").Text; got != "3" {
		t.Fatalf("commit stripe badge = %q, want 3", got)
	}

	// 2. Open Commit tool window and verify minimal header (only tabs + vertical options + hide).
	app.Press("id:commit.toggle")
	app.WaitFor("id:commit-tool-window", uiWait)
	app.WaitFor("id:commit-header", uiWait)
	app.WaitFor("id:commit.window-options", uiWait)
	app.WaitFor("id:commit.hide", uiWait)
	if app.Exists("id:commit-header >> id:commit.new-changelist") ||
		app.Exists("id:commit-header >> id:commit.stash") ||
		app.Exists("id:commit-header >> id:commit.refresh") {
		t.Fatal("commit header still contains extra quick-action buttons")
	}

	// 3. Verify dedicated second-row action toolbar below header with all real controls.
	headerBox := app.Find("id:commit-header").Bounds()
	toolbarBox := app.Find("id:commit.toolbar").Bounds()
	assertVerticalOrder(t, []string{"commit-header", "commit.toolbar"}, []core.Bounds{headerBox, toolbarBox})
	toolbarIDs := []string{
		"commit.refresh",
		"commit.rollback",
		"commit.shelve",
		"commit.diff",
		"commit.view-options",
		"commit.preview-diff",
		"commit.locate",
		"commit.expand",
		"commit.collapse",
	}
	toolBoxes := make([]core.Bounds, 0, len(toolbarIDs))
	for _, id := range toolbarIDs {
		app.WaitFor("id:commit.toolbar >> id:"+id, uiWait)
		toolBoxes = append(toolBoxes, app.Find("id:"+id).Bounds())
	}
	assertHorizontalOrder(t, toolbarIDs, toolBoxes)

	// 4. Changed file rows show filename in status color + muted relative parent directory.
	app.WaitFor(`id:commit-changes >> text:"config.exp.yml"`, uiWait)
	app.WaitFor(`id:commit-changes >> text:"conf"`, uiWait)
	if app.Exists(`id:commit-changes >> text:"conf/config.exp.yml"`) {
		t.Fatal("non-directory-grouped row concatenated directory into filename")
	}

	// Directory grouping toggles cleanly via View Options (eye icon).
	app.Press("id:commit.view-options")
	chooseWorkbenchMenu(app, "Directory")
	app.Press("id:commit.expand")
	app.WaitFor(`id:commit-changes >> role:treeitem "conf" >> nth=0`, uiWait)
	app.WaitFor(`id:commit-changes >> text:"config.exp.yml"`, uiWait)
	app.Press("id:commit.view-options")
	chooseWorkbenchMenu(app, "Directory")
	app.WaitFor(`id:commit-changes >> text:"conf"`, uiWait)

	// Collapse All / Expand All work on commit-changes.
	app.Press("id:commit.collapse")
	app.WaitForGone(`id:commit-changes >> text:"config.exp.yml"`, uiWait)
	app.Press("id:commit.expand")
	app.WaitFor(`id:commit-changes >> text:"config.exp.yml"`, uiWait)

	// Preview Diff toggles live diff preview pane for the selected file.
	app.Press(`id:commit-changes >> text:"config.exp.yml"`)
	app.Press("id:commit.preview-diff")
	app.WaitFor("id:commit.preview-diff-pane", uiWait)
	app.WaitFor("id:commit.dialog.diff-view >> text:env: prod", uiWait)
	app.Press("id:commit.preview-diff")
	app.WaitForGone("id:commit.preview-diff-pane", uiWait)

	// Select Opened File reveals the active editor file in commit-changes.
	app.Press("id:project.toggle")
	app.WaitFor(`id:folder-entries >> text:"root.txt"`, uiWait)
	app.Press(`id:folder-entries >> text:"root.txt"`)
	app.Key("Enter")
	app.WaitFor("id:editor-text >> text:after", uiWait)
	app.Press("id:commit.toggle")
	app.WaitFor("id:commit-changes", uiWait)
	app.Press("id:commit.locate")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists(`id:commit-changes >> role:treeitem root.txt`) &&
			app.Find(`id:commit-changes >> role:treeitem root.txt`).Props.Selected
	})

	// Commit all 3 changes -> stripe badge disappears when 0 uncommitted changes remain.
	app.Press(`id:commit-changes >> role:checkbox "Include extra.txt in commit"`)
	app.Type("id:commit.message", "Commit all three changes")
	app.Press("id:commit.apply")
	app.WaitFor("id:notifications.balloon >> text:3 files committed: Commit all three changes", uiWait)
	app.WaitForGone("id:project-stripe >> id:commit.stripe-count", uiWait)
}

func TestCommitAmendHistoryFramelessAndFooterAlignment(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "main.txt", "v1\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Initial baseline")
	writeSearchFixture(t, root, "main.txt", "v2\n")

	app := startLocalProject(t, root)
	app.Resize(1100, 700)
	app.Key("mod+k")
	app.WaitFor("id:commit-tool-window", uiWait)
	app.WaitFor("id:commit-changes >> text:main.txt", uiWait)

	// Verify commit message header bar order and absence of any Agent/AI button.
	barBox := app.Find("id:commit.message.bar").Bounds()
	frameBox := app.Find("id:commit.message.frame").Bounds()
	actionsBox := app.Find("id:commit.actions").Bounds()
	assertVerticalOrder(t, []string{"commit.message.bar", "commit.message.frame", "commit.actions"}, []core.Bounds{barBox, frameBox, actionsBox})
	assertHorizontalOrder(t, []string{"commit.amend", "commit.amend-options", "commit.message.history"}, []core.Bounds{
		app.Find("id:commit.amend").Bounds(),
		app.Find("id:commit.amend-options").Bounds(),
		app.Find("id:commit.message.history").Bounds(),
	})

	// Verify footer alignment: Commit and Commit and Push… on left, Settings gear pinned to far right edge.
	applyBox := app.Find("id:commit.apply").Bounds()
	pushBox := app.Find("id:commit.push").Bounds()
	gearBox := app.Find("id:commit.options").Bounds()
	assertHorizontalOrder(t, []string{"commit.apply", "commit.push", "commit.options"}, []core.Bounds{applyBox, pushBox, gearBox})
	rightMargin := (actionsBox.Origin.X + actionsBox.Size.Width) - (gearBox.Origin.X + gearBox.Size.Width)
	if rightMargin < 0 || rightMargin > 12 {
		t.Fatalf("commit gear icon is not right-aligned: actions=%v gear=%v rightMargin=%v", actionsBox, gearBox, rightMargin)
	}

	// Commit a change and verify it is saved to Commit Message History.
	app.Type("id:commit.message", "First feature commit")
	app.Press("id:commit.apply")
	app.WaitFor("id:notifications.balloon >> text:1 file committed: First feature commit", uiWait)
	app.WaitForGone("id:commit-changes >> text:main.txt", uiWait)

	// Open Commit Message History popover and refill from history.
	writeSearchFixture(t, root, "main.txt", "v3\n")
	app.Press("id:commit.refresh")
	app.WaitFor("id:commit-changes >> text:main.txt", uiWait)
	app.Clear("id:commit.message")
	app.Press("id:commit.message.history")
	app.WaitFor("id:commit.message.history.item.0", uiWait)
	app.Press("id:commit.message.history.item.0")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:commit.message").Text == "First feature commit" })

	// Toggle Amend ON -> loads HEAD message, updates button labels; toggle OFF -> restores previous draft.
	app.Clear("id:commit.message")
	app.Type("id:commit.message", "Temporary draft")
	app.Press("id:commit.amend")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:commit.message").Text == "First feature commit" })
	app.WaitFor("id:commit.apply >> text:Amend Commit", uiWait)
	app.WaitFor("id:commit.push >> text:Amend and Push…", uiWait)
	app.Press("id:commit.amend")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:commit.message").Text == "Temporary draft" })
	app.WaitFor("id:commit.apply >> text:Commit", uiWait)

	// Test Amend via the adjacent dropdown (⌄) and rewording with 0 files checked.
	app.Press(`id:commit-changes >> role:checkbox "Include main.txt in commit"`)
	app.Press("id:commit.amend-options")
	chooseWorkbenchMenu(app, "Amend Last Commit — First feature commit")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:commit.amend").Props.Checked })
	app.Clear("id:commit.message")
	app.Type("id:commit.message", "Amended feature commit")
	app.Press("id:commit.apply")
	app.WaitFor("id:notifications.balloon >> text:Commit amended: Amended feature commit", uiWait)
	if got := strings.TrimSpace(execGit(t, root, "log", "-1", "--format=%s")); got != "Amended feature commit" {
		t.Fatalf("HEAD subject after amend = %q, want Amended feature commit", got)
	}
	if got := execGit(t, root, "show", "HEAD:main.txt"); got != "v2\n" {
		t.Fatalf("HEAD:main.txt = %q, want v2 (excluded change should not be amended in)", got)
	}
}

func TestCommitOptionsHooksFailureAndIdentityDialog(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell hook fixture uses POSIX sh")
	}
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "notes.txt", "base\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Baseline")
	writeSearchFixture(t, root, "notes.txt", "hook check\n")

	// Install a failing pre-commit hook in the isolated fixture-hooks directory.
	hooksDir := filepath.Join(root, ".git", "fixture-hooks")
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	hookPath := filepath.Join(hooksDir, "pre-commit")
	if err := os.WriteFile(hookPath, []byte("#!/bin/sh\necho 'hook rejected commit' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	app := startLocalProject(t, root)
	app.Resize(1100, 700)
	app.Key("mod+k")
	app.WaitFor("id:commit-changes >> text:notes.txt", uiWait)
	app.Type("id:commit.message", "Test pre-commit hook")
	app.Press("id:commit.apply")

	// Hook failure surfaces in both inline error and Commit failed notification balloon.
	app.WaitFor("id:commit-error", uiWait)
	app.WaitFor("id:notifications.balloon >> text:Commit failed", uiWait)
	if got := strings.TrimSpace(execGit(t, root, "log", "-1", "--format=%s")); got != "Baseline" {
		t.Fatalf("HEAD changed despite failing hook: %q", got)
	}

	// Open Commit Options popover: verify all 3 sections and bypass hooks via Run Git hooks checkbox.
	app.Press("id:commit.options")
	for _, id := range []string{
		"commit.options.author",
		"commit.options.authorDate",
		"commit.options.signOff",
		"commit.options.signCommit",
		"commit.options.reformat",
		"commit.options.optimizeImports",
		"commit.options.cleanup",
		"commit.options.runHooks",
		"commit.options.postponeSlowChecks",
		"commit.options.analyzeCode",
		"commit.options.checkTodo",
		"commit.options.runChecks",
	} {
		app.WaitFor("id:"+id, uiWait)
	}
	app.Press("id:commit.options.runHooks")
	app.Press("id:commit.options")
	app.WaitForGone("id:commit.options.runHooks", uiWait)
	app.Press("id:commit.apply")
	app.WaitFor("id:notifications.balloon >> text:1 file committed: Test pre-commit hook", uiWait)
	if got := strings.TrimSpace(execGit(t, root, "log", "-1", "--format=%s")); got != "Test pre-commit hook" {
		t.Fatalf("HEAD after bypassing hook = %q", got)
	}

	// Clear local user.name and user.email (override global with empty strings) -> Commit opens native Git Identity dialog.
	if err := os.Remove(hookPath); err != nil {
		t.Fatal(err)
	}
	execGit(t, root, "config", "--local", "user.name", "")
	execGit(t, root, "config", "--local", "user.email", "")
	writeSearchFixture(t, root, "notes.txt", "identity check\n")
	app.Press("id:commit.refresh")
	app.WaitFor("id:commit-changes >> text:notes.txt", uiWait)
	app.Clear("id:commit.message")
	app.Type("id:commit.message", "Commit after setting identity")
	app.Press("id:commit.apply")

	app.WaitFor("id:git-identity-dialog", uiWait)
	app.Type("id:git-identity.name", "Local Tester")
	app.Type("id:git-identity.email", "tester@example.invalid")
	// Uncheck global so the test writes only to the temporary repo's local git config.
	if app.Find("id:git-identity.global").Props.Checked {
		app.Press("id:git-identity.global")
	}
	app.Press("id:git-identity.apply")
	app.WaitForGone("id:git-identity-dialog", uiWait)
	app.WaitFor("id:notifications.balloon >> text:1 file committed: Commit after setting identity", uiWait)
	if got := strings.TrimSpace(execGit(t, root, "log", "-1", "--format=%an <%ae>")); got != "Local Tester <tester@example.invalid>" {
		t.Fatalf("commit author after identity dialog = %q", got)
	}
}

func TestCommitAndPushDialogTwoPaneParity(t *testing.T) {
	root, _, bare := remoteGitFixture(t)
	writeSearchFixture(t, root, "pkg/service.txt", "service change\n")
	writeSearchFixture(t, root, "shared.txt", "updated shared\n")

	app := startLocalProject(t, root)
	app.Resize(1100, 720)
	app.WaitFor("id:git.head", uiWait)
	app.Key("mod+k")
	app.WaitFor(`id:commit-changes >> text:"shared.txt"`, uiWait)
	app.Press(`id:commit-changes >> role:checkbox "Include pkg/service.txt in commit"`)
	app.Type("id:commit.message", "Ship feature commit")
	app.Press("id:commit.push")

	// Commit succeeds and opens Push Commits dialog with dynamic title and two-pane layout.
	app.WaitFor("id:git-remote-dialog", uiWait)
	app.WaitFor("id:git-remote-dialog >> text:Push Commits to origin/main", uiWait)
	app.WaitFor("id:git-push.commits >> text:Ship feature commit", uiWait)
	app.WaitFor("id:git-push.files-pane", uiWait)
	app.WaitFor(`id:git-push.files >> text:"service.txt"`, uiWait)
	app.WaitFor(`id:git-push.files >> text:"pkg"`, uiWait)
	app.WaitFor(`id:git-push.files >> text:"shared.txt"`, uiWait)

	// Left commits pane and right files pane are laid out side by side.
	commitsBox := app.Find("id:git-push.commits").Bounds()
	filesBox := app.Find("id:git-push.files-pane").Bounds()
	assertHorizontalOrder(t, []string{"git-push.commits", "git-push.files-pane"}, []core.Bounds{commitsBox, filesBox})

	// Selecting the commit displays Commit Details; clicking a file opens inline diff preview.
	app.Press("id:git-push.commits >> text:Ship feature commit")
	app.WaitFor("id:git-push.commit-details >> text:Ship feature commit", uiWait)
	app.Press(`id:git-push.files >> text:"shared.txt"`)
	app.WaitFor("id:git-push.diff-preview", uiWait)
	app.WaitFor("id:git-push.diff-view >> text:updated shared", uiWait)
	app.Press("id:git-push.diff-close")
	app.WaitForGone("id:git-push.diff-preview", uiWait)

	// Group by Directory toggles directory tree in right pane.
	app.Press("id:git-push.group-dir")
	app.WaitFor(`id:git-push.files >> text:"pkg"`, uiWait)
	app.Press("id:git-push.group-dir")

	// Footer options: Force (with lease) disabled on protected main, tags mode dropdown enabled when Push tags checked.
	if !app.Find("id:git-push.force").Props.Disabled {
		t.Fatal("Force (with lease) should be disabled on protected main branch")
	}
	if !app.Find("id:git-push.tags-mode").Props.Disabled {
		t.Fatal("Push tags mode selector should be disabled before Push tags is checked")
	}
	app.Press("id:git-push.tags")
	app.WaitUntil(uiWait, func() bool { return !app.Find("id:git-push.tags-mode").Props.Disabled })
	app.Press("id:git-push.tags")

	// Push completes and updates bare remote with notification balloon.
	app.Press("id:git-push.run")
	app.WaitForGone("id:git-remote-dialog", uiWait)
	app.WaitFor("id:notifications.balloon >> text:Pushed to origin/main", uiWait)
	if got, want := strings.TrimSpace(execGit(t, bare, "rev-parse", "refs/heads/main")), strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD")); got != want {
		t.Fatalf("remote main = %q, want %q", got, want)
	}
}
