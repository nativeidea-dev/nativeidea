package workbench

import (
	"path/filepath"
	"testing"
)

func TestGitBranchesCreateAndCheckout(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	const file = "branch.txt"
	writeSearchFixture(t, root, file, "main version\n")
	execGit(t, root, "add", file)
	execGit(t, root, "commit", "-qm", "Initial")
	execGit(t, root, "tag", "v1")
	execGit(t, root, "switch", "-qc", "feature/base")
	writeSearchFixture(t, root, file, "topic version\n")
	execGit(t, root, "commit", "-qam", "Topic")
	execGit(t, root, "remote", "add", "origin", t.TempDir())
	execGit(t, root, "update-ref", "refs/remotes/origin/review", "HEAD")
	execGit(t, root, "switch", "-q", "main")

	app := startLocalProject(t, root)
	const chip, head = "id:git.branch", "id:git.head"
	const dialog, search, tree = "id:git-branches", "id:git-branches.search", "id:git-branches.tree"
	const name, create = "id:git-branch.name", "id:git-branch.apply"
	current := func(want string) {
		t.Helper()
		app.WaitUntil(uiWait, func() bool { return app.Exists(head) && app.Find(head).Text == want })
		if got := execGit(t, root, "branch", "--show-current"); got != want+"\n" {
			t.Fatalf("Git branch = %q, want %q", got, want)
		}
	}
	current("main")
	app.Press(chip)
	app.WaitFor(tree+" >> role:treeitem feature", uiWait)
	app.Press(tree + " >> role:treeitem feature")
	app.WaitFor(tree+" >> role:treeitem base", uiWait)
	app.Press(tree + " >> role:treeitem Remote")
	app.Press(tree + " >> role:treeitem origin")
	app.WaitFor(tree+" >> role:treeitem review", uiWait)
	app.Press("id:git-branches.options")
	app.WaitFor("id:git-branches.show-tags", uiWait)
	app.Key("Escape")
	app.WaitForGone("id:git-branches.show-tags", uiWait)
	app.Find(search)
	app.Key("Escape")
	app.WaitForGone(dialog, uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find(chip).Focused })
	app.Press(chip)
	app.WaitFor(search, uiWait)
	app.Press(chip)
	app.WaitForGone(dialog, uiWait)
	app.Press(chip)
	app.WaitFor(search, uiWait)
	app.Press("id:folder-entries >> text:branch.txt")
	app.WaitForGone(dialog, uiWait)
	app.ChooseMenu("Git", "Branches…")
	app.WaitFor(tree+" >> role:treeitem review", uiWait)
	app.Key("Escape")
	app.WaitForGone(dialog, uiWait)

	app.Press(chip)
	app.Press("id:git-branches.new")
	app.WaitFor(name, uiWait)
	app.Key("Escape")
	app.WaitForGone(dialog, uiWait)
	app.ChooseMenu("Git", "New Branch…")
	app.WaitFor(name, uiWait)
	app.WaitFor(dialog+" >> text:Branch ‘main’ already exists", uiWait)
	if !app.Find(create).Props.Disabled {
		t.Fatal("the current branch name was accepted as a new branch")
	}
	app.Clear(name)
	app.Type(name, "fix login  redirect")
	app.Press("id:git-branch.checkout")
	app.Press(create)
	app.WaitForGone(dialog, uiWait)
	current("main")
	execGit(t, root, "show-ref", "--verify", "refs/heads/fix-login-redirect")
	app.DoublePress("id:folder-entries >> text:branch.txt")
	app.WaitFor("id:editor-text >> text:main version", uiWait)

	choose := func(query, action string) {
		t.Helper()
		app.Press(chip)
		app.WaitFor(search, uiWait)
		app.Type(search, query)
		app.WaitFor(tree+" >> role:treeitem "+query, uiWait)
		app.Submit(search)
		app.Press("id:git-branches.actions >> role:menuitem " + action)
	}
	writeSearchFixture(t, root, file, "uncommitted edit\n")
	choose("feature/base", "Checkout")
	app.WaitFor("id:git-checkout-review", uiWait)
	app.WaitFor("id:git-checkout.files >> role:treeitem branch.txt", uiWait)
	current("main")
	diskEquals(t, filepath.Join(root, file), "uncommitted edit\n")
	app.Key("Escape")
	app.WaitForGone(dialog, uiWait)
	writeSearchFixture(t, root, file, "main version\n")
	choose("feature/base", "Checkout")
	app.WaitForGone(dialog, uiWait)
	current("feature/base")
	app.WaitFor("id:editor-text >> text:topic version", uiWait)
	diskEquals(t, filepath.Join(root, file), "topic version\n")
	choose("origin/review", "Checkout")
	app.WaitForGone(dialog, uiWait)
	current("review")
	if got := execGit(t, root, "rev-parse", "--abbrev-ref", "review@{upstream}"); got != "origin/review\n" {
		t.Fatalf("tracking branch = %q", got)
	}
	choose("v1", "Checkout as Detached HEAD")
	app.WaitForGone(dialog, uiWait)
	commit := execGit(t, root, "rev-parse", "--short", "v1")
	app.WaitUntil(uiWait, func() bool { return app.Find(head).Text+"\n" == commit })
	app.WaitFor("id:editor-text >> text:main version", uiWait)
}

func TestGitBranchPopupUnbornAndLayout(t *testing.T) {
	// 1. Unborn repository (no commits yet): actions shown, no trailing separator or "No matching branches".
	unborn := t.TempDir()
	initGitFixture(t, unborn)
	writeSearchFixture(t, unborn, "readme.md", "# Unborn\n")

	app := startLocalProject(t, unborn)
	const chip, dialog, search, tree = "id:git.branch", "id:git-branches", "id:git-branches.search", "id:git-branches.tree"
	app.WaitFor(chip, uiWait)
	app.Press(chip)
	app.WaitFor(search, uiWait)
	app.WaitFor("id:git-branches.vcs.push", uiWait)
	app.WaitFor("id:git-branches.incoming-outgoing", uiWait)

	if app.Exists(tree) {
		t.Fatal("unborn repository should not render an empty branch tree")
	}
	if app.Exists("id:git-branches.empty") {
		t.Fatalf("unborn repository should not show empty-branches text: %q", app.Find("id:git-branches.empty").Text)
	}
	// Incoming and Outgoing Commits must not use the hardcoded blue badge arrow (#548AF7).
	if viewDrawsIconColor(app.Find("id:git-branches.incoming-outgoing"), 0x548af7) {
		t.Fatal("Incoming and Outgoing Commits icon still uses hardcoded blue arrow instead of monochrome history icon")
	}
	// Action shortcut labels must use the system UI font at small size.
	pushShortcut := app.Find("id:git-branches.vcs.push >> text:⇧⌘K")
	if pushShortcut.TextStyle.Font.Family != "system-ui" || pushShortcut.TextStyle.Font.Size != labelSize {
		t.Fatalf("push shortcut font = %+v, want Family=system-ui Size=%v", pushShortcut.TextStyle.Font, labelSize)
	}
	// Searching for a query that matches neither actions nor branches shows the empty state.
	app.Type(search, "zzzz-no-such-branch")
	app.WaitFor("id:git-branches.empty", uiWait)
	if got := app.Find("id:git-branches.empty").Text; got != "No matching branches" {
		t.Fatalf("empty search message = %q, want %q", got, "No matching branches")
	}
	app.Clear(search)
	app.WaitFor("id:git-branches.vcs.push", uiWait)
	if app.Exists("id:git-branches.empty") {
		t.Fatalf("clearing search restored empty-branches text: %q", app.Find("id:git-branches.empty").Text)
	}

	// Gear options menu must include both Group by Prefix and Show Recent Branches.
	app.Press("id:git-branches.options")
	app.WaitFor("id:git-branches.group-prefix", uiWait)
	app.WaitFor("id:git-branches.show-recent", uiWait)
	if !app.Find("id:git-branches.group-prefix").Props.Checked {
		t.Fatal("Group by Prefix should default to checked")
	}
	if !app.Find("id:git-branches.show-recent").Props.Checked {
		t.Fatal("Show Recent Branches should default to checked")
	}
	app.Key("Escape")
	app.WaitForGone("id:git-branches.show-recent", uiWait)
	app.Key("Escape")
	app.WaitForGone(dialog, uiWait)

	// 2. Repository with commits: checking out a branch populates the Recent group and respects Show Recent Branches.
	repo := t.TempDir()
	initGitFixture(t, repo)
	writeSearchFixture(t, repo, "a.txt", "one\n")
	execGit(t, repo, "add", "a.txt")
	execGit(t, repo, "commit", "-qm", "Initial")
	execGit(t, repo, "branch", "topic")

	app2 := startLocalProject(t, repo)
	app2.WaitFor(chip, uiWait)
	app2.Press(chip)
	app2.WaitFor(search, uiWait)
	app2.Type(search, "topic")
	app2.WaitFor(tree+" >> role:treeitem topic", uiWait)
	app2.Submit(search)
	app2.Press("id:git-branches.actions >> role:menuitem Checkout")
	app2.WaitForGone(dialog, uiWait)
	app2.WaitUntil(uiWait, func() bool { return app2.Exists("id:git.head") && app2.Find("id:git.head").Text == "topic" })

	app2.Press(chip)
	app2.WaitFor(tree+" >> role:treeitem Recent", uiWait)
	app2.WaitFor(tree+" >> role:treeitem main", uiWait)

	// Turning off Show Recent Branches hides the Recent group.
	app2.Press("id:git-branches.options")
	app2.WaitFor("id:git-branches.show-recent", uiWait)
	app2.Press("id:git-branches.show-recent")
	app2.WaitForGone(tree+" >> role:treeitem Recent", uiWait)
	app2.WaitFor(tree+" >> role:treeitem Local", uiWait)
}
