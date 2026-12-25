package workbench

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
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
	// Remote and its origin folder are expanded by default.
	app.WaitFor(tree+" >> role:treeitem Remote", uiWait)
	app.WaitFor(tree+" >> role:treeitem origin", uiWait)
	app.WaitFor(tree+" >> role:treeitem review", uiWait)
	// Collapsing and re-expanding persists expansion state.
	app.Press(tree + " >> role:treeitem Remote")
	app.WaitForGone(tree+" >> role:treeitem review", uiWait)
	app.Press(tree + " >> role:treeitem Remote")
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
	// Searching for a query that matches neither actions nor branches shows the empty state once refs finish loading.
	app.Type(search, "zzzz-no-such-branch")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:git-branches.empty") && app.Find("id:git-branches.empty").Text == "No matching branches"
	})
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
	app2.WaitFor("id:git-branches.row.recent:refs/heads/main", uiWait)
	app2.WaitFor("id:git-branches.row.refs/heads/main", uiWait)

	// Turning off Show Recent Branches hides the Recent group.
	app2.Press("id:git-branches.options")
	app2.WaitFor("id:git-branches.show-recent", uiWait)
	app2.Press("id:git-branches.show-recent")
	app2.WaitForGone(tree+" >> role:treeitem Recent", uiWait)
	app2.WaitForGone("id:git-branches.row.recent:refs/heads/main", uiWait)
	app2.WaitFor(tree+" >> role:treeitem Local", uiWait)
}

func setupGitSyncFixture(t *testing.T) (repo, initialHash, secondHash string) {
	t.Helper()
	remote := t.TempDir()
	repo = t.TempDir()
	execGit(t, remote, "init", "--bare", "-q", "-b", "main")
	initGitFixture(t, repo)
	execGit(t, repo, "remote", "add", "origin", remote)

	writeSearchFixture(t, repo, "app.txt", "v1\n")
	execGit(t, repo, "add", "app.txt")
	execGit(t, repo, "commit", "-qm", "Initial commit")
	initialHash = strings.TrimSpace(execGit(t, repo, "rev-parse", "HEAD"))
	execGit(t, repo, "tag", "v1.0")
	execGit(t, repo, "tag", "v1.2")
	execGit(t, repo, "tag", "v1.10")
	execGit(t, repo, "push", "-qu", "origin", "main")

	writeSearchFixture(t, repo, "app.txt", "v2\n")
	execGit(t, repo, "commit", "-qam", "Remote incoming one")
	secondHash = strings.TrimSpace(execGit(t, repo, "rev-parse", "HEAD"))
	writeSearchFixture(t, repo, "app.txt", "v3\n")
	execGit(t, repo, "commit", "-qam", "Remote incoming two")
	execGit(t, repo, "push", "-q", "origin", "main")

	// Diverged branch tracking origin/main: 1 outgoing, 2 incoming.
	execGit(t, repo, "switch", "-qc", "feature/work", initialHash)
	execGit(t, repo, "branch", "--set-upstream-to=origin/main", "feature/work")
	writeSearchFixture(t, repo, "local.txt", "local change\n")
	execGit(t, repo, "add", "local.txt")
	execGit(t, repo, "commit", "-qm", "Local outgoing commit")

	// Reset main to initialHash so main is 2 commits behind origin/main.
	execGit(t, repo, "switch", "-q", "main")
	execGit(t, repo, "reset", "--hard", "-q", initialHash)

	// Local branch with no upstream.
	execGit(t, repo, "branch", "scratch")
	return repo, initialHash, secondHash
}

func TestGitBranchToolbarMetadataAndNavigation(t *testing.T) {
	repo, _, _ := setupGitSyncFixture(t)
	app := startLocalProject(t, repo)

	// Toolbar branch button displays incoming arrow when main is behind origin/main.
	app.WaitFor("id:git.branch >> text:main", uiWait)
	app.WaitFor("id:git.branch.incoming", uiWait)
	if app.Exists("id:git.branch.outgoing") {
		t.Fatal("main has no outgoing commits, should not show outgoing arrow")
	}

	// Open branches popup: first action is highlighted by default.
	app.Press("id:git.branch")
	app.WaitFor("id:git-branches.vcs.update", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:git-branches.vcs.update").Props.Selected
	})

	// Keyboard navigation moves highlight cleanly down and back up.
	app.Key("Down")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:git-branches.vcs.commit").Props.Selected
	})
	app.Key("Up")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:git-branches.vcs.update").Props.Selected
	})

	// Main row shows current badge, incoming count 2, and right-aligned upstream origin/main.
	app.WaitFor("id:git-branches.row.refs/heads/main >> text:current", uiWait)
	app.WaitFor("id:git-branches.incoming.refs/heads/main >> text:2", uiWait)
	app.WaitFor("id:git-branches.upstream.refs/heads/main >> text:origin/main", uiWait)

	// Expand feature prefix folder to verify both incoming & outgoing counts and upstream.
	app.Press("id:git-branches.row.local/feature")
	app.WaitFor("id:git-branches.incoming.refs/heads/feature/work >> text:2", uiWait)
	app.WaitFor("id:git-branches.outgoing.refs/heads/feature/work >> text:1", uiWait)
	app.WaitFor("id:git-branches.upstream.refs/heads/feature/work >> text:origin/main", uiWait)

	// Remote group and origin folder are expanded by default.
	app.WaitFor("id:git-branches.row.remote", uiWait)
	app.WaitFor("id:git-branches.row.remote/origin", uiWait)
	app.WaitFor("id:git-branches.row.refs/remotes/origin/main", uiWait)

	// Tags group is collapsed by default and expands to show tags in natural descending order.
	app.WaitFor("id:git-branches.row.tags", uiWait)
	if app.Exists("id:git-branches.row.refs/tags/v1.10") {
		t.Fatal("Tags group should start collapsed by default")
	}
	app.Press("id:git-branches.row.tags")
	app.WaitFor("id:git-branches.row.refs/tags/v1.10", uiWait)
	app.WaitFor("id:git-branches.row.refs/tags/v1.2", uiWait)
	if app.Find("id:git-branches.row.refs/tags/v1.10").Bounds().Origin.Y >= app.Find("id:git-branches.row.refs/tags/v1.2").Bounds().Origin.Y {
		t.Fatal("v1.10 tag should appear above v1.2 tag in descending natural order")
	}

	// Filtering updates highlighted item to matching action or branch.
	app.Type("id:git-branches.search", "push")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:git-branches.vcs.push") && app.Find("id:git-branches.vcs.push").Props.Selected
	})
	app.Clear("id:git-branches.search")
	app.Type("id:git-branches.search", "scratch")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:git-branches.row.refs/heads/scratch") && app.Find("id:git-branches.row.refs/heads/scratch").Props.Selected
	})
	app.Key("Escape")
	app.WaitForGone("id:git-branches", uiWait)

	// Switch to diverged branch and verify toolbar shows BOTH incoming and outgoing arrows.
	app.Press("id:git.branch")
	app.WaitFor("id:git-branches.search", uiWait)
	app.Type("id:git-branches.search", "feature/work")
	app.WaitFor("id:git-branches.row.refs/heads/feature/work", uiWait)
	app.Submit("id:git-branches.search")
	app.Press("id:git-branches.actions >> role:menuitem Checkout")
	app.WaitForGone("id:git-branches", uiWait)
	app.WaitFor("id:git.branch >> text:feature/work", uiWait)
	app.WaitFor("id:git.branch.incoming", uiWait)
	app.WaitFor("id:git.branch.outgoing", uiWait)
}

func TestGitBranchFavoritesAndRecentPersistence(t *testing.T) {
	repo, _, _ := setupGitSyncFixture(t)
	var firstWB *workbench
	app := startLocalProjectWithWorkbench(t, repo, func(w *workbench) {
		firstWB = w
	})

	app.WaitFor("id:git.branch >> text:main", uiWait)
	app.Press("id:git.branch")
	app.WaitFor("id:git-branches.star.refs/remotes/origin/main", uiWait)

	// Default favorites: origin/main is starred; scratch is not.
	if got := app.Find("id:git-branches.star.refs/remotes/origin/main").Props.Label; got != "Remove from Favorites" {
		t.Fatalf("origin/main star label = %q, want Remove from Favorites", got)
	}
	if got := app.Find("id:git-branches.star.refs/heads/scratch").Props.Label; got != "Add to Favorites" {
		t.Fatalf("scratch star label = %q, want Add to Favorites", got)
	}

	// Clicking inline star toggles favorite without opening branch submenu.
	app.Press("id:git-branches.star.refs/heads/scratch")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:git-branches.star.refs/heads/scratch").Props.Label == "Remove from Favorites"
	})
	if app.Exists("id:git-branches.actions") {
		t.Fatal("clicking star button should not open branch submenu")
	}

	// Close and reopen popup: favorite state persists.
	app.Key("Escape")
	app.WaitForGone("id:git-branches", uiWait)
	app.Press("id:git.branch")
	app.WaitFor("id:git-branches.star.refs/heads/scratch", uiWait)
	if got := app.Find("id:git-branches.star.refs/heads/scratch").Props.Label; got != "Remove from Favorites" {
		t.Fatalf("persisted scratch star label = %q, want Remove from Favorites", got)
	}

	// Unfavorite via branch submenu.
	app.Press("id:git-branches.row.refs/heads/scratch")
	app.WaitFor("id:git-branches.actions >> role:menuitem Remove from Favorites", uiWait)
	app.Press("id:git-branches.actions >> role:menuitem Remove from Favorites")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:git-branches.star.refs/heads/scratch").Props.Label == "Add to Favorites"
	})

	// Checkout scratch so main moves into Recent with favorite star, incoming count, and upstream.
	app.Press("id:git-branches.row.refs/heads/scratch")
	app.Press("id:git-branches.actions >> role:menuitem Checkout")
	app.WaitForGone("id:git-branches", uiWait)
	app.WaitFor("id:git.branch >> text:scratch", uiWait)

	app.Press("id:git.branch")
	app.WaitFor("id:git-branches.row.recent", uiWait)
	app.WaitFor("id:git-branches.row.recent:refs/heads/main", uiWait)
	app.WaitFor("id:git-branches.incoming.recent:refs/heads/main >> text:2", uiWait)
	app.WaitFor("id:git-branches.upstream.recent:refs/heads/main >> text:origin/main", uiWait)
	if got := app.Find("id:git-branches.star.recent:refs/heads/main").Props.Label; got != "Remove from Favorites" {
		t.Fatalf("recent main star label = %q, want Remove from Favorites", got)
	}
	if app.Find("id:git-branches.row.recent").Bounds().Origin.Y >= app.Find("id:git-branches.row.local").Bounds().Origin.Y {
		t.Fatal("Recent group must appear above Local group")
	}

	// Checkout prefixed branch feature/work, then switch back to scratch:
	// Recent must render feature/work flat in MRU order above main even with Group by Prefix on.
	app.Key("Escape")
	app.WaitForGone("id:git-branches", uiWait)
	app.Press("id:git.branch")
	app.WaitFor("id:git-branches.search", uiWait)
	app.Type("id:git-branches.search", "feature/work")
	app.WaitFor("id:git-branches.row.refs/heads/feature/work", uiWait)
	app.Submit("id:git-branches.search")
	app.Press("id:git-branches.actions >> role:menuitem Checkout")
	app.WaitForGone("id:git-branches", uiWait)
	app.WaitFor("id:git.branch >> text:feature/work", uiWait)

	app.Press("id:git.branch")
	app.WaitFor("id:git-branches.search", uiWait)
	app.Type("id:git-branches.search", "scratch")
	app.WaitFor("id:git-branches.row.refs/heads/scratch", uiWait)
	app.Submit("id:git-branches.search")
	app.Press("id:git-branches.actions >> role:menuitem Checkout")
	app.WaitForGone("id:git-branches", uiWait)
	app.WaitFor("id:git.branch >> text:scratch", uiWait)

	app.Press("id:git.branch")
	app.WaitFor("id:git-branches.row.recent:refs/heads/feature/work", uiWait)
	app.WaitFor("id:git-branches.row.recent:refs/heads/main", uiWait)
	if app.Exists("id:git-branches.row.recent/feature") {
		t.Fatal("Recent group must render prefixed branches flat in MRU order, not nested in a prefix folder")
	}
	if app.Find("id:git-branches.row.recent:refs/heads/feature/work").Bounds().Origin.Y >= app.Find("id:git-branches.row.recent:refs/heads/main").Bounds().Origin.Y {
		t.Fatal("Recent group must place more recently used branch feature/work above main")
	}

	// Explicitly unfavoriting all default favorites (main and origin/main) must persist an empty list
	// and must not fall back to default favorites after closing and reopening a fresh workbench.
	app.Press("id:git-branches.star.refs/heads/main")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:git-branches.star.refs/heads/main").Props.Label == "Add to Favorites"
	})
	app.Press("id:git-branches.star.refs/remotes/origin/main")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:git-branches.star.refs/remotes/origin/main").Props.Label == "Add to Favorites"
	})
	app.Key("Escape")
	app.WaitForGone("id:git-branches", uiWait)

	// Capture the persisted JSON payload from storage on the UI goroutine and reload a fresh workbench with it.
	rawCh := make(chan string, 1)
	firstWB.cx.Post(func() {
		raw, _ := firstWB.cx.Storage().GetItem("gitFavoriteBranches")
		rawCh <- raw
	})
	var rawFavs string
	app.WaitUntil(uiWait, func() bool {
		select {
		case rawFavs = <-rawCh:
			return true
		default:
			return false
		}
	})
	if !strings.Contains(rawFavs, "[]") {
		t.Fatalf("persisted gitFavoriteBranches = %q, want JSON containing empty slice []", rawFavs)
	}
	reloaded := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name()+"-reloaded", 0)
		cx.Storage().Clear()
		if err := cx.Storage().SetItem("gitFavoriteBranches", rawFavs); err != nil {
			t.Fatalf("seed gitFavoriteBranches: %v", err)
		}
		cx.SetLocale("en")
		w := newWorkbench(cx)
		openTrustedFixture(t, w, repo)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(960, 640), nsgotest.PendingAlerts())
	reloaded.WaitFor("id:git.branch >> text:scratch", uiWait)
	reloaded.Press("id:git.branch")
	reloaded.WaitFor("id:git-branches.star.refs/heads/main", uiWait)
	reloaded.WaitFor("id:git-branches.star.refs/remotes/origin/main", uiWait)
	if got := reloaded.Find("id:git-branches.star.refs/heads/main").Props.Label; got != "Add to Favorites" {
		t.Fatalf("after reload, main star label = %q, want Add to Favorites (empty favorites must not revert to defaults)", got)
	}
	if got := reloaded.Find("id:git-branches.star.refs/remotes/origin/main").Props.Label; got != "Add to Favorites" {
		t.Fatalf("after reload, origin/main star label = %q, want Add to Favorites (empty favorites must not revert to defaults)", got)
	}
}

func TestGitBranchIncomingOutgoingAndCheckoutRevision(t *testing.T) {
	repo, _, secondHash := setupGitSyncFixture(t)
	app := startLocalProject(t, repo)

	app.WaitFor("id:git.branch >> text:main", uiWait)
	app.Press("id:git.branch")
	app.WaitFor("id:git-branches.incoming-outgoing", uiWait)
	if app.Find("id:git-branches.incoming-outgoing").Props.Disabled {
		t.Fatal("Incoming and Outgoing Commits action must be enabled in a Git repository")
	}
	if app.Find("id:git-branches.checkout-revision").Props.Disabled {
		t.Fatal("Checkout Tag or Revision action must be enabled in a trusted Git repository")
	}

	// Open Incoming and Outgoing Commits popup and verify incoming commits are shown.
	app.Press("id:git-branches.incoming-outgoing")
	app.WaitFor("id:git-sync-commits", uiWait)
	app.WaitFor("id:git-sync-commits.section.incoming", uiWait)
	app.WaitFor("id:git-sync-commits >> text:Remote incoming two", uiWait)
	app.Press("id:git-sync-commits.open-log")
	app.WaitForGone("id:git-sync-commits", uiWait)
	app.WaitFor("id:git-log-commits", uiWait)

	// Checkout Tag or Revision with invalid rev shows error, then valid rev checks out detached HEAD.
	app.Press("id:git.branch")
	app.WaitFor("id:git-branches.checkout-revision", uiWait)
	app.Press("id:git-branches.checkout-revision")
	app.WaitFor("id:git-checkout-revision.input", uiWait)
	app.Type("id:git-checkout-revision.input", "no-such-revision-999")
	app.Press("id:git-checkout-revision.apply")
	app.WaitFor("id:git-branch-error", uiWait)
	if got := app.Find("id:git-branch-error").Text; got != "Revision was not found" {
		t.Fatalf("invalid revision error = %q, want %q", got, "Revision was not found")
	}

	app.Clear("id:git-checkout-revision.input")
	app.Type("id:git-checkout-revision.input", secondHash[:7])
	app.Press("id:git-checkout-revision.apply")
	app.WaitForGone("id:git-branches", uiWait)
	shortSecond := strings.TrimSpace(execGit(t, repo, "rev-parse", "--short", secondHash))
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:git.head") && app.Find("id:git.head").Text == shortSecond
	})

	// Switch to scratch (no upstream) and verify Incoming and Outgoing Commits shows no-upstream notice cleanly.
	app.Press("id:git.branch")
	app.WaitFor("id:git-branches.search", uiWait)
	app.Type("id:git-branches.search", "scratch")
	app.WaitFor("id:git-branches.row.refs/heads/scratch", uiWait)
	app.Submit("id:git-branches.search")
	app.Press("id:git-branches.actions >> role:menuitem Checkout")
	app.WaitForGone("id:git-branches", uiWait)
	app.WaitFor("id:git.branch >> text:scratch", uiWait)

	app.Press("id:git.branch")
	app.WaitFor("id:git-branches.incoming-outgoing", uiWait)
	app.Press("id:git-branches.incoming-outgoing")
	app.WaitFor("id:git-sync-commits.no-upstream", uiWait)
	app.Key("Escape")
	app.WaitForGone("id:git-sync-commits", uiWait)
}

func TestGitBranchPopupChineseLocale(t *testing.T) {
	repo, _, _ := setupGitSyncFixture(t)
	app := startLocalProjectWithWorkbench(t, repo, func(w *workbench) {
		w.cx.SetLocale("zh-Hans")
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-Hans"}))

	app.WaitFor("id:git.branch >> text:main", uiWait)
	app.Press("id:git.branch")
	app.WaitFor("id:git-branches.vcs.update >> text:更新项目…", uiWait)
	app.WaitFor("id:git-branches.vcs.commit >> text:提交…", uiWait)
	app.WaitFor("id:git-branches.vcs.push >> text:推送…", uiWait)
	app.WaitFor("id:git-branches.incoming-outgoing >> text:传入和传出的提交…", uiWait)
	app.WaitFor("id:git-branches.new >> text:新建分支…", uiWait)
	app.WaitFor("id:git-branches.checkout-revision >> text:签出标签或修订…", uiWait)
	app.WaitFor("id:git-branches.row.local >> text:本地", uiWait)
	app.WaitFor("id:git-branches.row.remote >> text:远程", uiWait)
	app.WaitFor("id:git-branches.row.tags >> text:标签", uiWait)
	app.WaitFor("id:git-branches.row.refs/heads/main >> text:当前", uiWait)
	if got := app.Find("id:git-branches.star.refs/remotes/origin/main").Props.Label; got != "从收藏夹中移除" {
		t.Fatalf("zh-Hans favorite label = %q, want 从收藏夹中移除", got)
	}
	if got := app.Find("id:git-branches.star.refs/heads/scratch").Props.Label; got != "添加到收藏夹" {
		t.Fatalf("zh-Hans non-favorite label = %q, want 添加到收藏夹", got)
	}
}

func TestGitBranchSubmenuDismissesOnScrollAndGuardsOffViewportAnchor(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "main.go", "package main\n")
	execGit(t, root, "add", "main.go")
	execGit(t, root, "commit", "-qm", "Initial")
	execGit(t, root, "remote", "add", "origin", t.TempDir())
	for i := 1; i <= 18; i++ {
		execGit(t, root, "branch", fmt.Sprintf("local-%02d", i))
	}
	for i := 1; i <= 18; i++ {
		execGit(t, root, "update-ref", fmt.Sprintf("refs/remotes/origin/remote-%02d", i), "HEAD")
	}

	app := startLocalProject(t, root)
	const (
		chip    = "id:git.branch"
		popup   = "id:git-branches"
		search  = "id:git-branches.search"
		scroll  = "id:git-branches.scroll"
		actions = "id:git-branches.actions"
	)

	assertSubmenuBesideRow := func(rowSel string) {
		t.Helper()
		menuBounds := app.WaitFor(actions, uiWait).Bounds()
		rowBounds := app.Find(rowSel).Bounds()
		scrollBounds := app.Find(scroll).Bounds()
		popupBounds := app.Find(popup).Bounds()
		if rowBounds.Origin.Y+rowBounds.Size.Height <= scrollBounds.Origin.Y || rowBounds.Origin.Y >= scrollBounds.Origin.Y+scrollBounds.Size.Height {
			t.Fatalf("anchor row %s is outside scroll viewport: row=%+v scroll=%+v", rowSel, rowBounds, scrollBounds)
		}
		if menuBounds.Origin.X < popupBounds.Origin.X+popupBounds.Size.Width-24 && menuBounds.Origin.X+menuBounds.Size.Width > popupBounds.Origin.X+24 {
			t.Fatalf("submenu horizontally overlaps popup unexpectedly: menu=%+v popup=%+v", menuBounds, popupBounds)
		}
		// Submenu top must stay aligned near the visible anchor row (clamped within window), never floating detached far below the popup.
		if menuBounds.Origin.Y > scrollBounds.Origin.Y+scrollBounds.Size.Height {
			t.Fatalf("submenu detached below branches scroll viewport: menu=%+v scroll=%+v row=%+v", menuBounds, scrollBounds, rowBounds)
		}
		if math.Abs(float64(menuBounds.Origin.Y-rowBounds.Origin.Y)) > float64(menuBounds.Size.Height+40) {
			t.Fatalf("submenu vertically detached from anchor row: menu=%+v row=%+v", menuBounds, rowBounds)
		}
	}

	app.WaitFor(chip, uiWait)
	app.Press(chip)
	app.WaitFor("id:git-branches.row.refs/heads/local-01", uiWait)
	app.WaitFor("id:git-branches.row.refs/remotes/origin/remote-15", uiWait)

	// Verify the remote branch starts below the visible scroll viewport.
	scrollBounds := app.Find(scroll).Bounds()
	remoteRow := "id:git-branches.row.refs/remotes/origin/remote-15"
	if rb := app.Find(remoteRow).Bounds(); rb.Origin.Y < scrollBounds.Origin.Y+scrollBounds.Size.Height {
		t.Fatalf("expected remote branch row to start below viewport, row=%+v scroll=%+v", rb, scrollBounds)
	}

	// 1. Open submenu on a visible local branch, then scroll down -> submenu must dismiss immediately.
	localRow := "id:git-branches.row.refs/heads/local-01"
	app.ScrollIntoView(localRow)
	app.Press(localRow)
	assertSubmenuBesideRow(localRow)

	app.Scroll(scroll, 240)
	app.WaitForGone(actions, uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find(search).Focused })

	// 2. Reproduce Issue #115: scroll down to a remote branch, open its submenu, then scroll back to the top.
	// The remote branch submenu must dismiss immediately instead of floating detached near the bottom of the window.
	app.ScrollIntoView(remoteRow)
	app.Press(remoteRow)
	assertSubmenuBesideRow(remoteRow)

	app.ScrollTo(scroll, core.Point{Y: 0})
	app.WaitForGone(actions, uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find(search).Focused })

	// 3. After scrolling back to the top, activeID still points to the off-viewport remote branch.
	// Pressing Right or Enter must NOT open a detached submenu anchored to an off-viewport row.
	app.Key("Right")
	app.Key("Enter")
	if app.Exists(actions) {
		t.Fatalf("submenu opened for off-viewport remote branch row: %+v", app.Find(actions).Bounds())
	}

	// 4. Open submenu on a visible local branch, then trigger a wheel event -> submenu must dismiss immediately.
	app.ScrollIntoView(localRow)
	app.Press(localRow)
	assertSubmenuBesideRow(localRow)
	app.Wheel(scroll, core.Point{Y: -120}, core.Modifiers{})
	app.WaitForGone(actions, uiWait)

	// 5. Hovering a visible row after scrolling does not pop up a stale submenu or hijack scroll,
	// and clicking a visible row re-opens the submenu cleanly anchored beside that row.
	midRow := "id:git-branches.row.refs/heads/local-10"
	app.ScrollIntoView(midRow)
	beforeHoverOffset := app.Find(scroll).Offset
	app.Hover(midRow)
	if app.Exists(actions) {
		t.Fatal("hovering a branch row after scroll must not auto-open a submenu")
	}
	if afterHoverOffset := app.Find(scroll).Offset; afterHoverOffset != beforeHoverOffset {
		t.Fatalf("hovering a branch row shifted scroll offset from %+v to %+v", beforeHoverOffset, afterHoverOffset)
	}
	app.Press(midRow)
	assertSubmenuBesideRow(midRow)

	// 6. Changing the filter query immediately dismisses an open submenu.
	app.Type(search, "local-10")
	app.WaitForGone(actions, uiWait)

	// 7. Re-open on filtered visible row, then close popup cleanly.
	app.Press(midRow)
	assertSubmenuBesideRow(midRow)
	app.Key("Escape")
	app.WaitForGone(actions, uiWait)
	app.Key("Escape")
	app.WaitForGone(popup, uiWait)
}

func TestGitBranchSubmenuKeyboardRevealEchoAndSubmenuWheel(t *testing.T) {
	// Stale scroll events must never dismiss a freshly opened submenu or overwrite lastOffset.
	last := core.Point{Y: 20}
	if shouldDismissOnScroll(core.ScrollEvent{Offset: core.Point{Y: 180}, Stale: true}, &last, true, nil, nil, core.Point{}, false) {
		t.Fatal("stale ScrollEvent must be skipped without dismissing")
	}
	if last != (core.Point{Y: 20}) {
		t.Fatalf("stale ScrollEvent mutated lastOffset to %+v, want {0 20}", last)
	}

	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "main.go", "package main\n")
	execGit(t, root, "add", "main.go")
	execGit(t, root, "commit", "-qm", "Initial")
	execGit(t, root, "remote", "add", "origin", t.TempDir())
	for i := 1; i <= 18; i++ {
		execGit(t, root, "branch", fmt.Sprintf("local-%02d", i))
	}
	for i := 1; i <= 18; i++ {
		execGit(t, root, "update-ref", fmt.Sprintf("refs/remotes/origin/remote-%02d", i), "HEAD")
	}

	app := startLocalProject(t, root)
	const (
		chip    = "id:git.branch"
		popup   = "id:git-branches"
		scroll  = "id:git-branches.scroll"
		actions = "id:git-branches.actions"
		items   = "id:git-branches.actions.items"
	)

	app.WaitFor(chip, uiWait)
	app.Press(chip)
	lastRow := "id:git-branches.row.refs/remotes/origin/remote-18"
	app.WaitFor(lastRow, uiWait)

	// Verify the last remote branch starts off-screen below the scroll viewport.
	scrollBounds := app.Find(scroll).Bounds()
	if rb := app.Find(lastRow).Bounds(); rb.Origin.Y < scrollBounds.Origin.Y+scrollBounds.Size.Height {
		t.Fatalf("expected last row below viewport initially, row=%+v scroll=%+v", rb, scrollBounds)
	}

	// 1. Keyboard End reveals the off-screen row and immediately opening with Right survives
	// a matching ItemScrollTo EventScroll echo and out-of-order scroll reports.
	app.Key("End")
	app.WaitUntil(uiWait, func() bool {
		rb := app.Find(lastRow).Bounds()
		sb := app.Find(scroll).Bounds()
		return app.Find(lastRow).Props.Selected && rb.Origin.Y >= sb.Origin.Y && rb.Origin.Y+rb.Size.Height <= sb.Origin.Y+sb.Size.Height
	})
	app.Key("Right")
	app.WaitFor(actions, uiWait)

	sv := app.Find(scroll)
	if sv.Offset.Y <= 0 {
		t.Fatalf("expected End reveal to scroll viewport, offset=%+v", sv.Offset)
	}
	app.Report(nsgotest.Event{Kind: nsgotest.EventScroll, ID: sv.ID, Point: sv.Offset, Count: sv.Applied})
	if !app.Exists(actions) {
		t.Fatal("matching ItemScrollTo EventScroll echo dismissed freshly opened submenu")
	}
	if sv.Applied > 0 {
		app.Report(nsgotest.Event{Kind: nsgotest.EventScroll, ID: sv.ID, Point: core.Point{Y: 0}, Count: sv.Applied - 1})
		if !app.Exists(actions) {
			t.Fatal("stale/out-of-order EventScroll dismissed freshly opened submenu")
		}
	}

	// 2. Wheel scrolling inside the submenu itself must NOT dismiss the submenu.
	app.Wheel(actions, core.Point{Y: -120}, core.Modifiers{})
	app.Wheel(items, core.Point{Y: -120}, core.Modifiers{})
	if !app.Exists(actions) {
		t.Fatal("wheel event inside submenu unexpectedly dismissed the submenu")
	}

	// 3. A real scroll of the branch list away from the opened baseline dismisses immediately.
	app.ScrollTo(scroll, core.Point{Y: 0})
	app.WaitForGone(actions, uiWait)

	// 4. Keyboard Down from the top also reveals and opens cleanly via Enter, surviving its echo.
	app.Key("Home")
	for range 20 {
		app.Key("Down")
	}
	app.WaitUntil(uiWait, func() bool {
		return app.Find(scroll).Offset.Y > 0
	})
	app.Key("Enter")
	app.WaitFor(actions, uiWait)
	sv = app.Find(scroll)
	app.Report(nsgotest.Event{Kind: nsgotest.EventScroll, ID: sv.ID, Point: sv.Offset, Count: sv.Applied})
	if !app.Exists(actions) {
		t.Fatal("matching EventScroll echo dismissed submenu opened via Down + Enter")
	}

	app.Key("Escape")
	app.WaitForGone(actions, uiWait)
	app.Key("Escape")
	app.WaitForGone(popup, uiWait)
}
