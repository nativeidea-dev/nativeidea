package workbench

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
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
		"commit.update",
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
	// Ensure the last three tree icons stay grouped on the left rather than being pushed to the far right edge.
	groupGap := toolBoxes[6].Origin.X - (toolBoxes[5].Origin.X + toolBoxes[5].Size.Width)
	if groupGap < 0 || groupGap > 16 {
		t.Fatalf("commit toolbar split last 3 buttons across far right: gap=%v preview=%v locate=%v", groupGap, toolBoxes[5], toolBoxes[6])
	}
	if toolbarView := app.Find("id:commit.toolbar"); toolbarView.Style.Borders.Bottom != 0 {
		t.Fatalf("commit toolbar should not draw a bottom divider border, got %+v", toolbarView.Style.Borders)
	}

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

	// Commit all 3 changes -> stripe badge disappears and empty state is centered inside commit-changes.
	app.Press(`id:commit-changes >> role:checkbox "Include extra.txt in commit"`)
	app.Type("id:commit.message", "Commit all three changes")
	app.Press("id:commit.apply")
	app.WaitFor("id:notifications.balloon >> text:3 files committed: Commit all three changes", uiWait)
	app.WaitForGone("id:project-stripe >> id:commit.stripe-count", uiWait)
	app.WaitFor(`id:commit-changes >> text:"No local changes"`, uiWait)
	treeBox := app.Find("id:commit-changes").Bounds()
	emptyBox := app.Find(`id:commit-changes >> text:"No local changes"`).Bounds()
	treeCenterY := treeBox.Origin.Y + treeBox.Size.Height/2
	emptyCenterY := emptyBox.Origin.Y + emptyBox.Size.Height/2
	if diff := treeCenterY - emptyCenterY; diff < -30 || diff > 30 {
		t.Fatalf("No local changes empty state is not vertically centered: tree=%v empty=%v", treeBox, emptyBox)
	}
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

	// Verify frameless commit message frame has only a subtle top border (no bottom border and no blue focus line)
	// and uses a non-opaque selection color so dark-mode text selection keeps full contrast.
	app.Focus("id:commit.message")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:commit.message").Focused })
	frameView := app.Find("id:commit.message.frame")
	if frameView.Style.Borders.Top != 1 || frameView.Style.Borders.Bottom != 0 || frameView.Style.Borders.Left != 0 || frameView.Style.Borders.Right != 0 {
		t.Fatalf("focused frameless commit.message.frame borders = %+v, want only Top:1", frameView.Style.Borders)
	}
	msgInput := app.Find("id:commit.message")
	selColor := msgInput.Input.SelectionColor
	if selColor == 0 || selColor&0xff == 0xff {
		t.Fatalf("commit.message SelectionColor = %#08x, want non-zero translucent highlight color", uint32(selColor))
	}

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
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:commit.amend").Props.Checked &&
			app.Find("id:commit.message").Text == "First feature commit"
	})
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

	// Open Commit Options popover: verify all 3 sections, absence of Sign commit,
	// presence of Fix Ruff / Run Tests, and bypass hooks via Run Git hooks checkbox.
	app.Press("id:commit.options")
	for _, id := range []string{
		"commit.options.author",
		"commit.options.authorDate",
		"commit.options.signOff",
		"commit.options.reformat",
		"commit.options.optimizeImports",
		"commit.options.cleanup",
		"commit.options.fixOnCommit",
		"commit.options.runHooks",
		"commit.options.postponeSlowChecks",
		"commit.options.analyzeCode",
		"commit.options.checkTodo",
		"commit.options.runTests",
		"commit.options.testConfig",
		"commit.options.runChecks",
	} {
		app.WaitFor("id:"+id, uiWait)
	}
	if app.Exists("id:commit.options.signCommit") {
		t.Fatal("commit options popover should not render extra Sign commit checkbox")
	}
	app.Press("id:commit.options.runHooks")
	app.Press("id:commit.options")
	app.WaitForGone("id:commit.options.runHooks", uiWait)
	app.Press("id:commit.apply")
	app.WaitFor("id:notifications.balloon >> text:1 file committed: Test pre-commit hook", uiWait)
	if got := strings.TrimSpace(execGit(t, root, "log", "-1", "--format=%s")); got != "Test pre-commit hook" {
		t.Fatalf("HEAD after bypassing hook = %q", got)
	}
	// Run Git hooks state is preserved after commit instead of forcibly reset.
	app.Press("id:commit.options")
	app.WaitFor("id:commit.options.runHooks", uiWait)
	if app.Find("id:commit.options.runHooks").Props.Checked {
		t.Fatal("commit.options.runHooks was reset to true after commit")
	}
	app.Press("id:commit.options")
	app.WaitForGone("id:commit.options.runHooks", uiWait)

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
	app.WaitFor("id:git-push.target-bar", uiWait)
	app.WaitFor("id:git-push.target-bar >> text:main →", uiWait)
	if app.Exists("id:git-push.fetch") {
		t.Fatal("Push Commits target bar should not render an extraneous fetch button")
	}
	if app.Exists("id:git-push.upstream-status") {
		t.Fatal("Push Commits should not render a separate Tracks upstream row when tracking is already configured")
	}
	app.WaitFor("id:git-push.commits >> text:Ship feature commit", uiWait)
	app.WaitFor("id:git-push.files-pane", uiWait)
	app.WaitFor(`id:git-push.files >> text:"service.txt"`, uiWait)
	app.WaitFor(`id:git-push.files >> text:"pkg"`, uiWait)
	app.WaitFor(`id:git-push.files >> text:"shared.txt"`, uiWait)

	// Left commits pane and right files pane are laid out side by side.
	commitsBox := app.Find("id:git-push.commits").Bounds()
	filesBox := app.Find("id:git-push.files-pane").Bounds()
	assertHorizontalOrder(t, []string{"git-push.commits", "git-push.files-pane"}, []core.Bounds{commitsBox, filesBox})

	// Selecting the commit displays Commit Details with subject above metadata; clicking a file opens inline diff preview.
	app.Press("id:git-push.commits >> text:Ship feature commit")
	app.WaitFor("id:git-push.commit-details >> text:Ship feature commit", uiWait)
	app.WaitFor("id:git-push.commit-details-subject", uiWait)
	app.WaitFor("id:git-push.commit-details-meta", uiWait)
	assertVerticalOrder(t, []string{"commit-details-subject", "commit-details-meta"}, []core.Bounds{
		app.Find("id:git-push.commit-details-subject").Bounds(),
		app.Find("id:git-push.commit-details-meta").Bounds(),
	})
	app.WaitFor(`id:git-push.files >> text:"shared.txt"`, uiWait)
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

func TestCommitMessageSelectionHighlightAndFocusBorders(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "sample.txt", "v1\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Initial")
	writeSearchFixture(t, root, "sample.txt", "v2\n")

	var wb *workbench
	app := startLocalProjectWithWorkbench(t, root, func(w *workbench) {
		wb = w
		w.setAppearance(islandsDark)
	})
	app.Resize(1100, 700)
	app.Key("mod+k")
	app.WaitFor("id:commit-tool-window", uiWait)
	app.WaitFor("id:commit.message", uiWait)
	app.WaitFor("id:commit-changes >> text:sample.txt", uiWait)

	// Unfocused frameless commit message frame shows only Top:1 separator, no bottom border.
	app.Focus("id:commit.refresh")
	app.WaitUntil(uiWait, func() bool { return !app.Find("id:commit.message").Focused })
	unfocusedFrame := app.Find("id:commit.message.frame")
	if unfocusedFrame.Style.Borders.Top != 1 || unfocusedFrame.Style.Borders.Bottom != 0 {
		t.Fatalf("unfocused commit.message.frame borders = %+v, want Top:1 Bottom:0", unfocusedFrame.Style.Borders)
	}

	// Focused frameless commit message frame keeps Top:1 only (no stray bottom or blue focus line).
	app.Focus("id:commit.message")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:commit.message").Focused })
	focusedFrame := app.Find("id:commit.message.frame")
	if focusedFrame.Style.Borders.Top != 1 || focusedFrame.Style.Borders.Bottom != 0 || focusedFrame.Style.Borders.Left != 0 || focusedFrame.Style.Borders.Right != 0 {
		t.Fatalf("focused commit.message.frame borders = %+v, want Top:1 only", focusedFrame.Style.Borders)
	}
	if focusedFrame.Style.BorderColor != unfocusedFrame.Style.BorderColor {
		t.Fatalf("focused commit.message.frame border color changed from %#08x to %#08x (stray focus border)", uint32(unfocusedFrame.Style.BorderColor), uint32(focusedFrame.Style.BorderColor))
	}

	// Dark-theme SelectionColor must be translucent (alpha != 0xff) and well above 0x80 alpha
	// so NSGo's InputConfig.Highlight preserves crisp contrast instead of fading it to 30%.
	selColor := app.Find("id:commit.message").Input.SelectionColor
	alpha := uint8(selColor & 0xff)
	if alpha == 0xff || alpha < 0xc0 {
		t.Fatalf("dark commit.message SelectionColor = %#08x (alpha=%#02x), want translucent high-contrast highlight", uint32(selColor), alpha)
	}

	// Typing, selecting a range, and replacing the selected text in commit.message work cleanly.
	app.Type("id:commit.message", "hello world")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:commit.message").Text == "hello world" })
	app.Select("id:commit.message", 0, 5)
	if got := app.Find("id:commit.message").Selection; got != (core.TextRange{Start: 0, End: 5}) {
		t.Fatalf("commit.message partial selection = %+v, want {0 5}", got)
	}
	app.Select("id:commit.message", 0, len("hello world"))
	if got := app.Find("id:commit.message").Selection; got != (core.TextRange{Start: 0, End: 11}) {
		t.Fatalf("commit.message full selection = %+v, want {0 11}", got)
	}
	app.Key("backspace")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:commit.message").Text == "" })
	app.Type("id:commit.message", "replaced message")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:commit.message").Text == "replaced message" })

	// Empty-message validation switches frame to full danger border, and typing clears it.
	app.Clear("id:commit.message")
	app.Press("id:commit.apply")
	app.WaitFor("id:commit-error", uiWait)
	if got := app.Find("id:commit-error").Text; got != "Specify commit message" {
		t.Fatalf("commit-error text = %q, want %q", got, "Specify commit message")
	}
	errFrame := app.Find("id:commit.message.frame")
	if errFrame.Style.BorderWidth != 1 {
		t.Fatalf("error commit.message.frame BorderWidth = %v (Borders=%+v), want 1", errFrame.Style.BorderWidth, errFrame.Style.Borders)
	}
	app.Type("id:commit.message", "valid commit message")
	app.WaitForGone("id:commit-error", uiWait)
	clearedFrame := app.Find("id:commit.message.frame")
	if clearedFrame.Style.BorderWidth != 0 || clearedFrame.Style.Borders.Top != 1 || clearedFrame.Style.Borders.Bottom != 0 {
		t.Fatalf("cleared commit.message.frame BorderWidth = %v (Borders=%+v), want 0 with Top:1", clearedFrame.Style.BorderWidth, clearedFrame.Style.Borders)
	}
	_ = wb
}

func TestCommitOptionsVisualLayoutFieldsAndLocalization(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "sample.txt", "v1\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Initial")
	writeSearchFixture(t, root, "sample.txt", "v2\n")

	var wb *workbench
	app := startLocalProjectWithWorkbench(t, root, func(w *workbench) {
		wb = w
		w.setAppearance(islandsDark)
	})
	app.Resize(1100, 720)
	app.Key("mod+k")
	app.WaitFor("id:commit-tool-window", uiWait)
	app.WaitFor("id:commit.options", uiWait)

	// Gear trigger: 20x20pt, CornerRadius 4.
	gear := app.Find("id:commit.options")
	gearBounds := gear.Bounds()
	if gearBounds.Size.Width != 20 || gearBounds.Size.Height != 20 {
		t.Fatalf("gear size = %vx%v, want 20x20", gearBounds.Size.Width, gearBounds.Size.Height)
	}
	if gear.Style.CornerRadius != 4 {
		t.Fatalf("gear CornerRadius = %v, want 4", gear.Style.CornerRadius)
	}

	// Open popover via gear button -> AlignStart (opens rightwards, left edge aligned with gear)
	// and suppresses auto-focus on Author input.
	app.Press("id:commit.options")
	app.WaitFor("id:commit.options.body", uiWait)
	body := app.Find("id:commit.options.body")
	bodyBounds := body.Bounds()
	// Body is inside 384pt popup with 16pt left/right padding -> body left should be near gear left + 16.
	if diff := (bodyBounds.Origin.X - 16) - gearBounds.Origin.X; diff < -8 || diff > 8 {
		t.Fatalf("popover did not align top-start with gear: gearX=%v popupLeft=%v (body=%v)", gearBounds.Origin.X, bodyBounds.Origin.X-16, bodyBounds)
	}
	if bodyBounds.Size.Width < 340 || bodyBounds.Size.Width > 360 {
		t.Fatalf("popover content width = %v, want ~352 inside 384pt popup", bodyBounds.Size.Width)
	}
	if app.Find("id:commit.options.author").Focused {
		t.Fatal("opening Commit Options from gear button unexpectedly focused Author input")
	}

	// Section titles use Regular 400 (not Semibold); bodies have Left:16 padding and Gap:6.
	for _, sec := range []string{"commit.options.section.git", "commit.options.section.checks", "commit.options.section.advanced"} {
		title := app.Find("id:" + sec + ".title")
		if title.TextStyle.Font.Weight != ui.Regular {
			t.Fatalf("%s title Font.Weight = %v, want ui.Regular (%v)", sec, title.TextStyle.Font.Weight, ui.Regular)
		}
		secBody := app.Find("id:" + sec + ".body")
		if len(secBody.Children) == 0 {
			t.Fatalf("%s body has no children", sec)
		}
		indent := secBody.Children[0].Bounds().Origin.X - secBody.Bounds().Origin.X
		if indent < 15 || indent > 17 {
			t.Fatalf("%s body left indent = %v, want 16", sec, indent)
		}
	}
	reformatBox := app.Find("id:commit.options.reformat").Bounds()
	optimizeBox := app.Find("id:commit.options.optimizeImports").Bounds()
	if gap := optimizeBox.Origin.Y - (reformatBox.Origin.Y + reformatBox.Size.Height); gap < 5 || gap > 7 {
		t.Fatalf("section item gap = %v, want 6", gap)
	}

	// Inline rows use Gap 10; Fix Ruff sits between Cleanup and Run Git hooks; Sign commit is absent.
	todoBox := app.Find("id:commit.options.checkTodo").Bounds()
	filterBox := app.Find("id:commit.todo.filter").Bounds()
	if gap := filterBox.Origin.X - (todoBox.Origin.X + todoBox.Size.Width); gap < 9 || gap > 11 {
		t.Fatalf("Check TODO + Configure gap = %v, want 10", gap)
	}
	runTestsBox := app.Find("id:commit.options.runTests").Bounds()
	testCfgBox := app.Find("id:commit.options.testConfig").Bounds()
	if gap := testCfgBox.Origin.X - (runTestsBox.Origin.X + runTestsBox.Size.Width); gap < 9 || gap > 11 {
		t.Fatalf("Run Tests + Select gap = %v, want 10", gap)
	}
	if app.Exists("id:commit.options.signCommit") {
		t.Fatal("extra Sign commit checkbox must not be rendered in Commit Options popover")
	}
	assertVerticalOrder(t, []string{"cleanup", "fixOnCommit", "runHooks"}, []core.Bounds{
		app.Find("id:commit.options.cleanup").Bounds(),
		app.Find("id:commit.options.fixOnCommit").Bounds(),
		app.Find("id:commit.options.runHooks").Bounds(),
	})

	// Checkbox indicator corner radius is 3pt.
	reformatView := app.Find("id:commit.options.reformat")
	if len(reformatView.Children) == 0 || reformatView.Children[0].Style.CornerRadius != 3 {
		t.Fatalf("checkbox indicator CornerRadius = %v, want 3", reformatView.Children[0].Style.CornerRadius)
	}

	// Action links use theme link/linkHover colors + underline hover.
	for _, linkID := range []string{"commit.todo.filter", "commit.options.runChecks"} {
		link := app.Find("id:" + linkID)
		if len(link.Children) == 0 {
			t.Fatalf("%s has no text child", linkID)
		}
		if got := link.Children[0].TextStyle.Color; got != core.RGB(0x71a1fe) {
			t.Fatalf("%s text Color = %#08x, want dark link %#08x", linkID, uint32(got), uint32(core.RGB(0x71a1fe)))
		}
		app.Hover("id:" + linkID)
		app.Settle()
		hovered := app.Find("id:" + linkID)
		if got := hovered.Children[0].TextStyle.Color; got != core.RGB(0x92b7ff) {
			t.Fatalf("%s hovered Color = %#08x, want dark linkHover %#08x", linkID, uint32(got), uint32(core.RGB(0x92b7ff)))
		}
		if got := hovered.Children[0].TextStyle.Decoration; got != core.TextDecorationUnderline {
			t.Fatalf("%s hovered Decoration = %v, want TextDecorationUnderline", linkID, got)
		}
	}

	// Author input has no placeholder, height 28pt in regular density, 24pt in compact density.
	authorInput := app.Find("id:commit.options.author")
	if authorInput.Input.Placeholder != "" {
		t.Fatalf("Author input Placeholder = %q, want empty", authorInput.Input.Placeholder)
	}
	if authorInput.Bounds().Size.Height != 28 {
		t.Fatalf("Author input regular height = %v, want 28", authorInput.Bounds().Size.Height)
	}
	app.Post(func() { wb.compact.Set(true) })
	app.Settle()
	if !app.Exists("id:commit.options.author") {
		app.Press("id:commit.options")
		app.WaitFor("id:commit.options.author", uiWait)
	}
	if h := app.Find("id:commit.options.author").Bounds().Size.Height; h != 24 {
		t.Fatalf("Author input compact height = %v, want 24", h)
	}
	app.Post(func() { wb.compact.Set(false) })
	app.Settle()
	if !app.Exists("id:commit.options.authorDate") {
		app.Press("id:commit.options")
		app.WaitFor("id:commit.options.authorDate", uiWait)
	}

	// Invalid author date marks input invalid and blocks commit with validation message.
	app.Type("id:commit.options.authorDate", "not-a-date")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:commit.options.authorDate").Props.Invalid })
	app.Press("id:commit.options")
	app.WaitForGone("id:commit.options.body", uiWait)
	app.Type("id:commit.message", "Check date validation")
	app.Press("id:commit.apply")
	app.WaitFor("id:commit-error", uiWait)
	app.Press("id:commit.options")
	app.WaitFor("id:commit.options.authorDate.clear", uiWait)
	app.Press("id:commit.options.authorDate.clear")
	app.WaitUntil(uiWait, func() bool { return !app.Find("id:commit.options.authorDate").Props.Invalid })

	// Verify zh-Hans localization parity (including Staging Area option).
	app.Post(func() {
		wb.language.Set("zh-Hans")
		wb.gitPreferences.Update(func(p gitPreferences) gitPreferences {
			if p.Projects == nil {
				p.Projects = make(map[string]gitSettingsValues)
			}
			vals := p.Projects[wb.project.Get().root.Path]
			vals.StagingArea = gitPreference[bool]{Value: true, Set: true}
			p.Projects[wb.project.Get().root.Path] = vals
			return p
		})
	})
	app.Settle()
	if !app.Exists("id:commit.options.body") {
		app.Press("id:commit.options")
	}
	app.WaitFor("id:commit.options.commitAllWhenNothingStaged", uiWait)
	if got := app.Find("id:commit.options.cleanup").Props.Label; got != "清理" {
		t.Fatalf("zh-Hans Cleanup label = %q, want %q", got, "清理")
	}
	if got := app.Find("id:commit.options.fixOnCommit").Props.Label; got != "修复 Ruff 安全的 lint 问题" {
		t.Fatalf("zh-Hans Fix Ruff label = %q, want %q", got, "修复 Ruff 安全的 lint 问题")
	}
	if got := app.Find("id:commit.options.commitAllWhenNothingStaged").Props.Label; got != "未暂存任何文件时提交全部" {
		t.Fatalf("zh-Hans Commit All label = %q, want %q", got, "未暂存任何文件时提交全部")
	}
	if got := app.Find("id:commit.options.runTests").Props.Label; got != "运行测试" {
		t.Fatalf("zh-Hans Run Tests label = %q, want %q", got, "运行测试")
	}
	if got := app.Find("id:commit.options.testConfig >> text:选择配置").Text; got != "选择配置" {
		t.Fatalf("zh-Hans test config placeholder = %q, want %q", got, "选择配置")
	}
	app.Press("id:commit.todo.filter")
	chooseWorkbenchMenu(app, "全部显示")
	app.Press("id:commit.options")
	app.WaitForGone("id:commit.options.body", uiWait)

	// Switch to modal Commit dialog -> verify right options pane padding (left 16pt) and nonModal-only controls hidden.
	app.Post(func() {
		wb.language.Set("en")
		wb.setProjectCommitSetting(wb.project.Get().root.Path, commitNonModal, false)
	})
	app.Settle()
	app.Key("mod+k")
	app.WaitFor("id:git-commit-dialog", uiWait)
	app.WaitFor("id:commit.dialog.options-scroll", uiWait)
	scrollBox := app.Find("id:commit.dialog.options-scroll").Bounds()
	modalBodyBox := app.Find("id:commit.options.body").Bounds()
	if padLeft := modalBodyBox.Origin.X - scrollBox.Origin.X; padLeft < 15 || padLeft > 17 {
		t.Fatalf("modal dialog options left padding = %v, want 16", padLeft)
	}
	if app.Exists("id:commit.options.runTests") {
		t.Fatal("Run Tests should only appear in non-modal Commit Options")
	}
}

func TestCommitBeforeCommitModificationsAndRuffFixOnly(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "go.mod", "module example.com/commitmod\n\ngo 1.24\n")
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {}\n")
	writeSearchFixture(t, root, "script.py", "x = 1\n")
	writeSearchFixture(t, root, "notes.txt", "plain text\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Initial")

	// Write unformatted Go with an unused import and unsorted imports, plus Python and plain text.
	writeSearchFixture(t, root, "main.go", "package main\n\nimport (\n\"strings\"\n\"fmt\"\n\"os\"\n)\n\nfunc main() {\nfmt.Println(strings.ToUpper(\"ok\"))\n}\n")
	writeSearchFixture(t, root, "script.py", "import os\n\nx = 1\n")
	writeSearchFixture(t, root, "notes.txt", "updated text\n")

	var fakeRuff string
	if runtime.GOOS != "windows" {
		fakeDir := t.TempDir()
		fakeRuff = filepath.Join(fakeDir, "ruff")
		script := "#!/bin/sh\n" +
			"found_fix_only=0\n" +
			"for arg in \"$@\"; do\n" +
			"  if [ \"$arg\" = \"--fix-only\" ]; then found_fix_only=1; fi\n" +
			"done\n" +
			"if [ \"$found_fix_only\" = \"1\" ]; then\n" +
			"  printf 'x = 1\\n'\n" +
			"  exit 0\n" +
			"fi\n" +
			"cat\n"
		if err := os.WriteFile(fakeRuff, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	var wb *workbench
	app := startLocalProjectWithWorkbench(t, root, func(w *workbench) {
		wb = w
	})
	app.Resize(1100, 700)
	if fakeRuff != "" {
		app.Post(func() {
			p := wb.pythonRuff.Get()
			p.Global.Enabled = true
			p.Global.Source = pythonToolSourceCustom
			p.Global.ExecutablePath = fakeRuff
			wb.pythonRuff.Set(p)
		})
	}
	app.Key("mod+k")
	app.WaitFor("id:commit-changes >> text:main.go", uiWait)

	// Enable Reformat code, Optimize imports, Cleanup, and Fix Ruff safe lint issues.
	app.Press("id:commit.options")
	app.WaitFor("id:commit.options.reformat", uiWait)
	app.Press("id:commit.options.reformat")
	app.Press("id:commit.options.optimizeImports")
	app.Press("id:commit.options.cleanup")
	app.Press("id:commit.options.fixOnCommit")
	app.Press("id:commit.options")
	app.WaitForGone("id:commit.options.reformat", uiWait)

	app.Type("id:commit.message", "Apply before-commit modifications")
	app.Press("id:commit.apply")
	app.WaitFor("id:notifications.balloon >> text:3 files committed: Apply before-commit modifications", uiWait)

	gotGo := execGit(t, root, "show", "HEAD:main.go")
	if strings.Contains(gotGo, `"os"`) {
		t.Fatalf("HEAD:main.go still contains unused import os:\n%s", gotGo)
	}
	if !strings.Contains(gotGo, "\t\"fmt\"\n\t\"strings\"\n") || !strings.Contains(gotGo, "\tfmt.Println(") {
		t.Fatalf("HEAD:main.go was not formatted and sorted:\n%s", gotGo)
	}
	if fakeRuff != "" {
		if gotPy := execGit(t, root, "show", "HEAD:script.py"); gotPy != "x = 1\n" {
			t.Fatalf("HEAD:script.py = %q, want ruff --fix-only output %q", gotPy, "x = 1\n")
		}
	}

	// Missing ruff executable + non-Python file must gracefully skip without error.
	app.Post(func() {
		p := wb.pythonRuff.Get()
		p.Global.Source = pythonToolSourceCustom
		p.Global.ExecutablePath = filepath.Join(root, "does-not-exist-ruff")
		wb.pythonRuff.Set(p)
	})
	writeSearchFixture(t, root, "notes.txt", "second edit\n")
	app.Press("id:commit.refresh")
	app.WaitFor("id:commit-changes >> text:notes.txt", uiWait)
	app.Clear("id:commit.message")
	app.Type("id:commit.message", "Commit non-python with missing ruff")
	app.Press("id:commit.apply")
	app.WaitFor("id:notifications.balloon >> text:1 file committed: Commit non-python with missing ruff", uiWait)
}

func TestCommitStagingAreaCommitAllWhenNothingStaged(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "tracked.txt", "v1\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Initial")

	var wb *workbench
	app := startLocalProjectWithWorkbench(t, root, func(w *workbench) { wb = w })
	app.Resize(1100, 700)
	app.Post(func() {
		wb.gitPreferences.Update(func(p gitPreferences) gitPreferences {
			if p.Projects == nil {
				p.Projects = make(map[string]gitSettingsValues)
			}
			vals := p.Projects[wb.project.Get().root.Path]
			vals.StagingArea = gitPreference[bool]{Value: true, Set: true}
			p.Projects[wb.project.Get().root.Path] = vals
			return p
		})
	})
	app.Settle()

	// Modify tracked file without staging -> default Commit All when Nothing Is Staged commits it.
	writeSearchFixture(t, root, "tracked.txt", "v2\n")
	app.Key("mod+k")
	app.WaitFor("id:commit-changes >> text:tracked.txt", uiWait)
	app.Press("id:commit.options")
	app.WaitFor("id:commit.options.commitAllWhenNothingStaged", uiWait)
	if !app.Find("id:commit.options.commitAllWhenNothingStaged").Props.Checked {
		t.Fatal("commitAllWhenNothingStaged should be enabled by default")
	}
	app.Press("id:commit.options")
	app.WaitForGone("id:commit.options.commitAllWhenNothingStaged", uiWait)

	app.Type("id:commit.message", "Commit unstaged tracked file")
	app.Press("id:commit.apply")
	app.WaitFor("id:notifications.balloon >> text:1 file committed: Commit unstaged tracked file", uiWait)
	if got := execGit(t, root, "show", "HEAD:tracked.txt"); got != "v2\n" {
		t.Fatalf("HEAD:tracked.txt = %q, want v2", got)
	}

	// Uncheck Commit All when Nothing Is Staged -> unstaged commit is rejected.
	writeSearchFixture(t, root, "tracked.txt", "v3\n")
	app.Press("id:commit.refresh")
	app.WaitFor("id:commit-changes >> text:tracked.txt", uiWait)
	app.Press("id:commit.options")
	app.WaitFor("id:commit.options.commitAllWhenNothingStaged", uiWait)
	app.Press("id:commit.options.commitAllWhenNothingStaged")
	app.Press("id:commit.options")
	app.WaitForGone("id:commit.options.commitAllWhenNothingStaged", uiWait)
	app.Clear("id:commit.message")
	app.Type("id:commit.message", "Should require staging")
	app.Press("id:commit.apply")
	app.WaitFor("id:commit-error", uiWait)
	if got := execGit(t, root, "show", "HEAD:tracked.txt"); got != "v2\n" {
		t.Fatalf("HEAD:tracked.txt changed despite commitAllWhenNothingStaged disabled: %q", got)
	}
}

func TestCommitAmendAuthorLinkageSummaryAndPreservation(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "file.txt", "v1\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Authored by Alice", "--author=Alice Example <alice@example.invalid>")
	writeSearchFixture(t, root, "file.txt", "v2\n")

	app := startLocalProject(t, root)
	app.Resize(1100, 700)
	app.Key("mod+k")
	app.WaitFor("id:commit-changes >> text:file.txt", uiWait)

	// Set non-amend custom author and date -> summary row renders in Commit panel.
	app.Press("id:commit.options")
	app.WaitFor("id:commit.options.author", uiWait)
	app.Type("id:commit.options.author", "Bob Draft <bob@example.invalid>")
	app.Type("id:commit.options.authorDate", "2026-04-05 12:00:00")
	app.Press("id:commit.options")
	app.WaitForGone("id:commit.options.author", uiWait)

	app.WaitFor("id:commit.author-summary", uiWait)
	app.WaitFor("id:commit.author-summary.edit >> text:Bob Draft <bob@example.invalid>", uiWait)
	app.WaitFor("id:commit.author-summary.date", uiWait)
	if got := app.Find("id:commit.author-summary.date").Text; got != "2026-04-05 12:00:00" {
		t.Fatalf("author summary date = %q, want %q", got, "2026-04-05 12:00:00")
	}

	// Clicking author summary opens Commit Options and focuses Author input.
	app.Press("id:commit.author-summary.edit")
	app.WaitFor("id:commit.options.author", uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find("id:commit.options.author").Focused })
	app.Press("id:commit.options")
	app.WaitForGone("id:commit.options.author", uiWait)

	// Toggle Amend ON -> stashes Bob/date, clears date, prefills Alice (differs from fixture user).
	app.Press("id:commit.amend")
	app.WaitFor("id:commit.author-summary.edit >> text:Alice Example <alice@example.invalid>", uiWait)
	if app.Exists("id:commit.author-summary.date") {
		t.Fatal("author date should be cleared when toggling Amend on")
	}

	// Toggle Amend OFF -> restores stashed Bob and author date.
	app.Press("id:commit.amend")
	app.WaitFor("id:commit.author-summary.edit >> text:Bob Draft <bob@example.invalid>", uiWait)
	app.WaitFor("id:commit.author-summary.date", uiWait)
	if got := app.Find("id:commit.author-summary.date").Text; got != "2026-04-05 12:00:00" {
		t.Fatalf("restored author summary date = %q, want %q", got, "2026-04-05 12:00:00")
	}

	// Toggle Amend ON again, toggle Sign-off ON and Run Git hooks OFF, then amend ->
	// Amend clears author and resets Amend, while keeping signOff=true and runHooks=false.
	app.Press("id:commit.amend")
	app.WaitFor("id:commit.author-summary.edit >> text:Alice Example <alice@example.invalid>", uiWait)
	app.Press("id:commit.options")
	app.WaitFor("id:commit.options.signOff", uiWait)
	app.Press("id:commit.options.signOff")
	app.Press("id:commit.options.runHooks")
	app.Press("id:commit.options")
	app.WaitForGone("id:commit.options.signOff", uiWait)

	app.Press("id:commit.apply")
	app.WaitFor("id:notifications.balloon >> text:1 file amended: Authored by Alice", uiWait)
	app.WaitForGone("id:commit.author-summary", uiWait)
	if app.Find("id:commit.amend").Props.Checked {
		t.Fatal("commit.amend was not reset after amend commit")
	}
	app.Press("id:commit.options")
	app.WaitFor("id:commit.options.signOff", uiWait)
	if !app.Find("id:commit.options.signOff").Props.Checked {
		t.Fatal("commit.options.signOff was not preserved after commit")
	}
	if app.Find("id:commit.options.runHooks").Props.Checked {
		t.Fatal("commit.options.runHooks was not preserved after commit")
	}
}

func TestCommitRunTestsBeforeAndAfterCommit(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "go.mod", "module example.com/committest\n\ngo 1.24\n")
	writeSearchFixture(t, root, "calc.go", "package committest\n\nfunc Add(a, b int) int { return a + b }\n")
	writeSearchFixture(t, root, "calc_test.go", "package committest\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(1, 2) != 3 { t.Fatal(\"bad\") }\n}\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Initial")

	// Break Add so test fails before commit.
	writeSearchFixture(t, root, "calc.go", "package committest\n\nfunc Add(a, b int) int { return a - b }\n")

	var wb *workbench
	app := startLocalProjectWithWorkbench(t, root, func(w *workbench) { wb = w })
	app.Resize(1100, 700)
	app.Key("mod+k")
	app.WaitFor("id:commit-changes >> text:calc.go", uiWait)

	// Disable postponeSlowChecks, enable Run Tests, and choose go:test configuration.
	app.Press("id:commit.options")
	app.WaitFor("id:commit.options.runTests", uiWait)
	app.Press("id:commit.options.postponeSlowChecks")
	app.Press("id:commit.options.runTests")
	app.Post(func() {
		wb.project.Get().git.commitTestConfig.Set("go:test")
	})
	app.Settle()
	app.Press("id:commit.options")
	app.WaitForGone("id:commit.options.runTests", uiWait)

	headBefore := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD"))
	app.Type("id:commit.message", "Commit with failing test")
	app.Press("id:commit.apply")
	app.WaitFor("text:Tests failed (go test ./...)", uiWait)
	app.WaitFor("id:commit.apply >> text:Commit Anyway", uiWait)
	if got := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD")); got != headBefore {
		t.Fatal("commit proceeded despite failing before-commit tests")
	}

	// Fix Add so before-commit test passes -> commit succeeds.
	writeSearchFixture(t, root, "calc.go", "package committest\n\nfunc Add(a, b int) int { return a + b }\n")
	writeSearchFixture(t, root, "calc.go", "package committest\n\n// Add sums two ints.\nfunc Add(a, b int) int { return a + b }\n")
	app.Press("id:commit.refresh")
	app.Clear("id:commit.message")
	app.Type("id:commit.message", "Commit with passing test")
	app.Press("id:commit.apply")
	app.WaitFor("id:notifications.balloon >> text:1 file committed: Commit with passing test", uiWait)

	// Re-enable postponeSlowChecks -> commit succeeds immediately and launches tests after commit.
	writeSearchFixture(t, root, "calc.go", "package committest\n\n// Add sums a and b.\nfunc Add(a, b int) int { return a + b }\n")
	app.Press("id:commit.refresh")
	app.WaitFor("id:commit-changes >> text:calc.go", uiWait)
	app.Press("id:commit.options")
	app.WaitFor("id:commit.options.postponeSlowChecks", uiWait)
	app.Press("id:commit.options.postponeSlowChecks")
	app.Press("id:commit.options")
	app.WaitForGone("id:commit.options.postponeSlowChecks", uiWait)
	app.Clear("id:commit.message")
	app.Type("id:commit.message", "Commit with postponed test")
	app.Press("id:commit.apply")
	app.WaitFor("id:notifications.balloon >> text:1 file committed: Commit with postponed test", uiWait)
	var launched bool
	for i := 0; i < 40 && !launched; i++ {
		app.Settle()
		app.Post(func() {
			if run := wb.project.Get().executions.run.Get(); run != nil && run.config.ID == "go:test" {
				launched = true
			}
		})
	}
	if !launched {
		t.Fatal("postponed Run Tests configuration was not launched after commit")
	}
}

func TestCommitBeforeCommitSafetySymlinkPartialStagingAndNoChanges(t *testing.T) {
	root := t.TempDir()
	outsideDir := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "go.mod", "module example.com/commitsafe\n\ngo 1.24\n")
	writeSearchFixture(t, root, "partial.go", "package main\n\nfunc main() {}\n")
	writeSearchFixture(t, root, "onlyws.go", "package main\n\nfunc helper() {}\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Initial")

	// 1. Symlink pointing outside the repository must NEVER be overwritten by before-commit formatter.
	outsideFile := filepath.Join(outsideDir, "outside.go")
	outsideContent := "package main\nfunc   outside(){}\n"
	if err := os.WriteFile(outsideFile, []byte(outsideContent), 0o644); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(outsideFile, filepath.Join(root, "escape.go")); err != nil {
			t.Fatal(err)
		}
		execGit(t, root, "add", "escape.go")
	}

	// 2. Partially staged (MM) file in Staging Area mode: staged content differs from working tree.
	stagedGo := "package main\n\nfunc main() {\n\tprintln(\"staged\")\n}\n"
	unstagedGo := "package main\n\nfunc main() {\nprintln(\"unstaged\")\n}\n"
	writeSearchFixture(t, root, "partial.go", stagedGo)
	execGit(t, root, "add", "partial.go")
	writeSearchFixture(t, root, "partial.go", unstagedGo)

	var wb *workbench
	app := startLocalProjectWithWorkbench(t, root, func(w *workbench) { wb = w })
	app.Resize(1100, 700)
	app.Post(func() {
		wb.gitPreferences.Update(func(p gitPreferences) gitPreferences {
			if p.Projects == nil {
				p.Projects = make(map[string]gitSettingsValues)
			}
			vals := p.Projects[wb.project.Get().root.Path]
			vals.StagingArea = gitPreference[bool]{Value: true, Set: true}
			p.Projects[wb.project.Get().root.Path] = vals
			return p
		})
	})
	app.Settle()
	app.Key("mod+k")
	app.WaitFor("id:commit-changes >> text:partial.go >> nth=0", uiWait)

	// Enable Reformat code and commit in Staging Area mode.
	app.Press("id:commit.options")
	app.WaitFor("id:commit.options.reformat", uiWait)
	app.Press("id:commit.options.reformat")
	app.Press("id:commit.options")
	app.WaitForGone("id:commit.options.reformat", uiWait)

	app.Type("id:commit.message", "Safe staged commit")
	app.Press("id:commit.apply")
	app.WaitFor("id:notifications.balloon >> text:Safe staged commit", uiWait)

	// Symlink target outside repo must remain byte-for-byte unchanged.
	gotOutside, err := os.ReadFile(outsideFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotOutside) != outsideContent {
		t.Fatalf("symlink target outside repo was modified:\n%s", string(gotOutside))
	}
	// Partially staged file committed ONLY the staged hunk and preserved the unstaged working-tree edit.
	if gotHead := execGit(t, root, "show", "HEAD:partial.go"); gotHead != stagedGo {
		t.Fatalf("HEAD:partial.go = %q, want staged version %q", gotHead, stagedGo)
	}
	gotDisk, err := os.ReadFile(filepath.Join(root, "partial.go"))
	if err != nil {
		t.Fatal(err)
	}
	if string(gotDisk) != unstagedGo {
		t.Fatalf("working tree partial.go was unexpectedly overwritten: %q", string(gotDisk))
	}

	// 3. Whitespace-only unformatted change that becomes identical to HEAD after gofmt -> readable message.
	execGit(t, root, "checkout", "--", "partial.go")
	writeSearchFixture(t, root, "onlyws.go", "package main\n\nfunc   helper()   {}\n")
	execGit(t, root, "add", "onlyws.go")
	app.Press("id:commit.refresh")
	app.WaitFor("id:commit-changes >> text:onlyws.go", uiWait)
	app.Clear("id:commit.message")
	app.Type("id:commit.message", "Formatting cancels diff")
	app.Press("id:commit.apply")
	app.WaitFor("id:commit-error", uiWait)
	if got := app.Find("id:commit-error").Text; got != "No changes remain to commit after before-commit checks." {
		t.Fatalf("commit-error = %q, want readable no-changes message", got)
	}
}

func TestCommitRunTestsCancellationMissingConfigAndFilter(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "go.mod", "module example.com/testcancel\n\ngo 1.24\n")
	writeSearchFixture(t, root, "slow_test.go", "package testcancel\n\nimport (\n\t\"testing\"\n\t\"time\"\n)\n\nfunc TestSlow(t *testing.T) { time.Sleep(5 * time.Second) }\n")
	writeSearchFixture(t, root, "notes.txt", "base\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Initial")
	writeSearchFixture(t, root, "notes.txt", "change\n")

	var wb *workbench
	app := startLocalProjectWithWorkbench(t, root, func(w *workbench) { wb = w })
	app.Resize(1100, 700)
	app.Key("mod+k")
	app.WaitFor("id:commit-changes >> text:notes.txt", uiWait)

	// 1. Run Tests checked with no configuration selected -> clear error instead of silent pass.
	app.Press("id:commit.options")
	app.WaitFor("id:commit.options.runTests", uiWait)
	app.Press("id:commit.options.runTests")
	app.Press("id:commit.options")
	app.WaitForGone("id:commit.options.runTests", uiWait)
	app.Type("id:commit.message", "Missing test config")
	app.Press("id:commit.apply")
	app.WaitFor("id:commit-error", uiWait)
	if got := app.Find("id:commit-error").Text; got != "Choose a test run configuration or uncheck Run Tests." {
		t.Fatalf("commit-error = %q", got)
	}

	// 2. Deleted/nonexistent configuration -> clear error.
	app.Post(func() { wb.project.Get().git.commitTestConfig.Set("deleted-config-id") })
	app.Settle()
	app.Press("id:commit.apply")
	app.WaitFor("id:commit-error", uiWait)
	if got := app.Find("id:commit-error").Text; !strings.Contains(got, "no longer exists") {
		t.Fatalf("commit-error for deleted config = %q", got)
	}

	// 3. Compound and build-only configs are excluded from commitTestRunConfigs and rejected by runCommitTestsBlocking.
	var tree *projectTree
	app.Post(func() { tree = wb.project.Get() })
	if got, err := wb.runCommitTestsBlocking(context.Background(), tree, goRunConfig{ID: "cmp", Name: "All", TypeID: "compound"}); err != nil || got != commitTestStartFailed {
		t.Fatalf("compound config result = (%v, %v), want (commitTestStartFailed, nil)", got, err)
	}
	if got, err := wb.runCommitTestsBlocking(context.Background(), tree, goRunConfig{ID: "bld", Name: "Build", Task: workspace.GoTask{Kind: workspace.GoBuild}}); err != nil || got != commitTestStartFailed {
		t.Fatalf("build-only config result = (%v, %v), want (commitTestStartFailed, nil)", got, err)
	}

	// 4. Cancelling a running test config must return commitTestStopped, NEVER commitTestSucceeded.
	cancelCtx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	testCfg := goRunConfig{ID: "go:test", Name: "go test ./...", Task: workspace.GoTask{Kind: workspace.GoTest, Directory: ".", Package: "./..."}}
	if got, err := wb.runCommitTestsBlocking(cancelCtx, tree, testCfg); err != nil || got != commitTestStopped {
		t.Fatalf("cancelled test result = (%v, %v), want (commitTestStopped, nil)", got, err)
	}
}

func TestCommitAuthorValidationAndAmendCommitterIdentity(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "file.txt", "v1\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Initial by Alice", "--author=Alice Example <alice@example.invalid>")
	writeSearchFixture(t, root, "file.txt", "v2\n")

	var wb *workbench
	app := startLocalProjectWithWorkbench(t, root, func(w *workbench) { wb = w })
	app.Resize(1100, 700)
	app.Key("mod+k")
	app.WaitFor("id:commit-changes >> text:file.txt", uiWait)

	// 1. Author containing newline is rejected before invoking git.
	app.Post(func() { wb.project.Get().git.commitAuthor.Set("Alice\nInjected <a@example.invalid>") })
	app.Settle()
	app.Type("id:commit.message", "Bad author check")
	app.Press("id:commit.apply")
	app.WaitFor("id:commit-error", uiWait)
	if got := app.Find("id:commit-error").Text; got != "Author must not contain line breaks or control characters." {
		t.Fatalf("commit-error = %q", got)
	}
	app.Post(func() { wb.project.Get().git.commitAuthor.Set("") })
	app.Settle()

	// 2. Even when Amend prefills Alice as Author, missing local committer identity still opens Git Identity dialog.
	execGit(t, root, "config", "--local", "user.name", "")
	execGit(t, root, "config", "--local", "user.email", "")
	app.Press("id:commit.amend")
	app.WaitFor("id:commit.author-summary.edit >> text:Alice Example <alice@example.invalid>", uiWait)
	app.Press("id:commit.apply")
	app.WaitFor("id:git-identity-dialog", uiWait)
	app.Press("id:git-identity.cancel")
	app.WaitForGone("id:git-identity-dialog", uiWait)
}
