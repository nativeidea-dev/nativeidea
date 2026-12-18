package workbench

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/nsgotest"
)

func checkoutFixture(t *testing.T) (*nsgotest.App, string, string, string) {
	t.Helper()
	root := t.TempDir()
	initGitFixture(t, root)
	middle := strings.Repeat("Shared context\n", 12)
	original := "main header\n" + middle + "main footer\n"
	target := "topic header\n" + middle + "main footer\n"
	draft := "main header\n" + middle + "local footer\n"
	writeSearchFixture(t, root, "branch.txt", original)
	writeSearchFixture(t, root, "index.txt", "baseline\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Baseline")
	execGit(t, root, "switch", "-qc", "topic")
	writeSearchFixture(t, root, "branch.txt", target)
	execGit(t, root, "commit", "-qam", "Topic")
	execGit(t, root, "switch", "-q", "main")
	writeSearchFixture(t, root, "branch.txt", draft)
	writeSearchFixture(t, root, "index.txt", "staged draft\n")
	execGit(t, root, "add", "index.txt")
	writeSearchFixture(t, root, "untracked.txt", "keep\n")

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.Press("id:git.branch")
	app.WaitFor("id:git-branches.search", uiWait)
	app.Type("id:git-branches.search", "topic")
	app.WaitFor("id:git-branches.tree >> role:treeitem topic", uiWait)
	app.Submit("id:git-branches.search")
	app.Press("id:git-branches.actions >> role:menuitem Checkout")
	app.WaitFor("id:git-checkout-review", uiWait)
	app.WaitFor("id:git-checkout.files >> role:treeitem branch.txt", uiWait)
	app.WaitFor("id:git-checkout.patch >> text:local footer", uiWait)
	return app, root, target, draft
}

func TestGitSmartCheckoutKeepsWorktreeAndIndex(t *testing.T) {
	app, root, target, _ := checkoutFixture(t)
	app.Press("id:git-checkout.smart")
	app.WaitForGone("id:git-checkout-review", uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find("id:git.head").Text == "topic" })
	diskEquals(t, filepath.Join(root, "branch.txt"), strings.Replace(target, "main footer", "local footer", 1))
	diskEquals(t, filepath.Join(root, "untracked.txt"), "keep\n")
	if got := execGit(t, root, "show", ":index.txt"); got != "staged draft\n" {
		t.Fatalf("Git index = %q", got)
	}
	if got := execGit(t, root, "stash", "list"); got != "" {
		t.Fatalf("the temporary stash remained after a clean restore: %q", got)
	}
}

func TestGitForceCheckoutRefreshesStaleReview(t *testing.T) {
	app, root, target, draft := checkoutFixture(t)
	const force = "id:git-checkout.force"
	changed := strings.Replace(draft, "local footer", "newer disk edit", 1)
	writeSearchFixture(t, root, "branch.txt", changed)
	app.Press(force)
	app.WaitFor("id:git-checkout.updated", uiWait)
	app.WaitFor("id:git-checkout.patch >> text:newer disk edit", uiWait)
	diskEquals(t, filepath.Join(root, "branch.txt"), changed)
	if got := execGit(t, root, "branch", "--show-current"); got != "main\n" {
		t.Fatalf("checkout with a stale review changed the branch to %q", got)
	}
	app.Press(force)
	app.WaitForGone("id:git-checkout-review", uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find("id:git.head").Text == "topic" })
	diskEquals(t, filepath.Join(root, "branch.txt"), target)
	diskEquals(t, filepath.Join(root, "index.txt"), "baseline\n")
	diskEquals(t, filepath.Join(root, "untracked.txt"), "keep\n")
}
