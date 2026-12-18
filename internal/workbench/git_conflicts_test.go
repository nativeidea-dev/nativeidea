package workbench

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func gitConflictFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "notes.txt", "head base\ncontext A\nvalue base\ncontext B\nfooter base\n")
	writeSearchFixture(t, root, "index.txt", "index before\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Baseline")
	execGit(t, root, "switch", "-qc", "topic")
	writeSearchFixture(t, root, "notes.txt", "head base\ncontext A\nvalue topic\ncontext B\nfooter topic\n")
	execGit(t, root, "commit", "-qam", "Topic")
	execGit(t, root, "switch", "-q", "main")
	writeSearchFixture(t, root, "notes.txt", "head main\ncontext A\nvalue main\ncontext B\nfooter base\n")
	execGit(t, root, "commit", "-qam", "Main")
	return root
}

func execGitConflict(t *testing.T, root string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "CONFLICT") {
		t.Fatalf("git %v did not stop with a conflict: %v\n%s", args, err, out)
	}
}

func openConflictDialog(t *testing.T, app *nsgotest.App) {
	t.Helper()
	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Resolve Conflicts…")
	app.WaitFor("id:git-conflicts.files >> text:notes.txt", uiWait)
}

func TestGitResolveConflictsFromMenu(t *testing.T) {
	root := gitConflictFixture(t)
	execGitConflict(t, root, "merge", "--no-edit", "topic")
	writeSearchFixture(t, root, "index.txt", "keep staged\n")
	execGit(t, root, "add", "index.txt")
	app := startLocalProject(t, root)
	openConflictDialog(t, app)
	app.WaitFor("text:1 file with conflicts", uiWait)
	app.Press("id:git-conflicts.merge")
	app.WaitFor("id:git-merge.yours >> text:value main", uiWait)
	app.WaitFor("id:git-merge.result >> text:value base", uiWait)
	app.WaitFor("id:git-merge.theirs >> text:value topic", uiWait)
	app.WaitFor("text:3 changes left, 1 conflict", uiWait)
	app.Press("id:git-merge.apply-all")
	app.WaitFor("id:git-merge.result >> text:head main", uiWait)
	app.WaitFor("id:git-merge.result >> text:footer topic", uiWait)
	app.WaitFor("text:1 change left, 1 conflict", uiWait)
	app.Press("id:git-merge.theirs.choose")
	app.WaitFor("id:git-merge.result >> text:value topic", uiWait)
	app.Press("id:git-merge.yours.ignore")
	app.WaitFor("text:All changes processed", uiWait)
	const result = "id:git-merge.result"
	app.Focus(result)
	app.Key("mod+z")
	app.WaitFor("text:1 change left, 1 conflict", uiWait)
	app.Key("mod+shift+z")
	app.WaitFor("text:All changes processed", uiWait)
	app.Key("mod+down")
	app.Type(result, "reviewed merge")
	app.DoublePress("id:folder-entries >> text:index.txt")
	app.WaitFor("id:document-editor >> text:keep staged", uiWait)
	app.Press("role:tab Merge: notes.txt")
	app.WaitFor(result+" >> text:reviewed merge >> nth=0", uiWait)
	app.Press("id:git-merge.cancel")
	waitAlert(t, app, "Cancel")
	app.WaitFor(result+" >> text:reviewed merge >> nth=0", uiWait)
	app.Press("id:git-merge.apply")
	app.WaitForGone("id:git-merge", uiWait)
	if staged := execGit(t, root, "show", ":notes.txt"); !strings.Contains(staged, "reviewed merge") || !strings.Contains(staged, "value topic") {
		t.Fatalf("staged result = %q", staged)
	} else {
		diskEquals(t, filepath.Join(root, "notes.txt"), staged)
	}
	if staged := execGit(t, root, "show", ":index.txt"); staged != "keep staged\n" {
		t.Fatalf("unrelated index entry = %q", staged)
	}
	openConflictDialog(t, app)
	app.WaitFor("text:All conflicts resolved", uiWait)
	app.WaitFor("id:git-conflicts.files >> text:Resolved", uiWait)
	app.Press("id:git-conflicts.revert")
	waitAlert(t, app, "Revert")
	app.WaitFor("text:1 file with conflicts", uiWait)
	if unmerged := execGit(t, root, "ls-files", "-u", "--", "notes.txt"); strings.Count(unmerged, "\n") != 3 {
		t.Fatalf("reopened index stages = %q", unmerged)
	}
}

func TestGitMergeRejectsStaleDiskAndKeepsDraft(t *testing.T) {
	root := gitConflictFixture(t)
	execGitConflict(t, root, "merge", "--no-edit", "topic")
	app := startLocalProject(t, root)
	openConflictDialog(t, app)
	app.Press("id:git-conflicts.merge")
	app.WaitFor("id:git-merge.result >> text:value base", uiWait)
	app.Press("id:git-merge.apply-all")
	app.Press("id:git-merge.yours.choose")
	app.Press("id:git-merge.theirs.ignore")
	app.WaitFor("id:git-merge.result >> text:value main", uiWait)
	writeSearchFixture(t, root, "notes.txt", "external edit\n")
	app.Press("id:git-merge.apply")
	if found := app.WaitFor("id:git-merge.error", uiWait); !strings.HasPrefix(found.Text, "The conflict changed") {
		t.Fatalf("stale review showed %q", found.Text)
	}
	app.WaitFor("id:git-merge.result >> text:value main", uiWait)
	diskEquals(t, filepath.Join(root, "notes.txt"), "external edit\n")
	if unmerged := execGit(t, root, "ls-files", "-u", "--", "notes.txt"); unmerged == "" {
		t.Fatal("stale merge staged the file")
	}
	app.Press("id:git-merge.reload")
	waitAlert(t, app, "Discard Changes")
	app.WaitFor("id:git-merge.result >> text:value base", uiWait)
	app.Press("id:git-merge.apply")
	waitAlert(t, app, "Mark Resolved")
	app.WaitForGone("id:git-merge", uiWait)
	if staged := execGit(t, root, "show", ":notes.txt"); !strings.Contains(staged, "value base") {
		t.Fatalf("unprocessed changes should keep the base: %q", staged)
	}
}

func TestGitSmartCheckoutResolvesStashConflict(t *testing.T) {
	root := gitConflictFixture(t)
	writeSearchFixture(t, root, "notes.txt", "head main\ncontext A\nvalue uncommitted\ncontext B\nfooter base\n")
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.Press("id:git.branch")
	app.WaitFor("id:git-branches.search", uiWait)
	app.Type("id:git-branches.search", "topic")
	app.WaitFor("id:git-branches.tree >> role:treeitem topic", uiWait)
	app.Submit("id:git-branches.search")
	app.Press("id:git-branches.actions >> role:menuitem Checkout")
	app.WaitFor("id:git-checkout-review", uiWait)
	app.Press("id:git-checkout.smart")
	app.WaitFor("id:git-conflicts.files >> text:notes.txt", uiWait)
	if branch := execGit(t, root, "branch", "--show-current"); branch != "topic\n" {
		t.Fatalf("checkout branch = %q", branch)
	}
	stash := execGit(t, root, "stash", "list", "--format=%H")
	if len(strings.TrimSpace(stash)) < 40 {
		t.Fatalf("missing retained stash: %q", stash)
	}
	app.Press("id:git-conflicts.merge")
	app.WaitFor("id:git-merge.yours >> text:value uncommitted", uiWait)
	app.WaitFor("id:git-merge.theirs >> text:value topic", uiWait)
	app.Press("id:git-merge.accept-yours")
	app.WaitForGone("id:git-merge", uiWait)
	if staged := execGit(t, root, "show", ":notes.txt"); !strings.Contains(staged, "value uncommitted") {
		t.Fatalf("Accept Yours staged %q", staged)
	}
	if list := execGit(t, root, "stash", "list", "--format=%H"); list != stash {
		t.Fatalf("resolution removed the retained stash: %q", list)
	}
}

func TestGitRebaseConflictKeepsUserCommit(t *testing.T) {
	root := gitConflictFixture(t)
	execGit(t, root, "switch", "-q", "topic")
	app := startLocalProject(t, root)
	chooseBranchIntegration(app, "main", "Rebase 'topic' onto 'main'")
	app.WaitFor("id:git-conflicts.files >> text:notes.txt", uiWait)
	app.Press("id:git-conflicts.merge")
	app.WaitFor("id:git-merge.yours >> text:value topic", uiWait)
	app.WaitFor("id:git-merge.theirs >> text:value main", uiWait)
	app.Press("id:git-merge.accept-yours")
	app.WaitForGone("id:git-merge", uiWait)
	if staged := execGit(t, root, "show", ":notes.txt"); !strings.Contains(staged, "value topic") {
		t.Fatalf("rebase Accept Yours staged %q", staged)
	}
	if _, err := os.Stat(filepath.Join(root, ".git", "REBASE_HEAD")); err != nil {
		t.Fatalf("file resolution should leave rebase in progress: %v", err)
	}
	app.WaitFor("id:vcs.rebase.continue", uiWait)
	app.Press("id:vcs.rebase.continue")
	app.WaitFor("text:Git operation completed", uiWait)
	if branch := execGit(t, root, "branch", "--show-current"); branch != "topic\n" {
		t.Fatalf("rebase did not return to topic: %q", branch)
	}
	if got, want := execGit(t, root, "rev-parse", "HEAD^"), execGit(t, root, "rev-parse", "main"); got != want {
		t.Fatalf("rebased parent = %q, main = %q", got, want)
	}
}

func chooseBranchIntegration(app *nsgotest.App, target, action string) {
	app.WaitFor("id:git.head", uiWait)
	app.Press("id:git.branch")
	app.WaitFor("id:git-branches.search", uiWait)
	app.Type("id:git-branches.search", target)
	app.WaitFor("id:git-branches.tree >> role:treeitem "+target, uiWait)
	app.Submit("id:git-branches.search")
	app.Press("id:git-branches.actions >> role:menuitem " + action)
}

func TestGitMergeFinishFromConflictDialog(t *testing.T) {
	root := gitConflictFixture(t)
	app := startLocalProject(t, root)
	chooseBranchIntegration(app, "topic", "Merge 'topic' into 'main'")
	app.WaitFor("id:git-conflicts.files >> text:notes.txt", uiWait)
	app.Press("id:git-conflicts.theirs")
	app.WaitFor("text:All conflicts resolved", uiWait)
	app.Press("id:git-conflicts.continue")
	app.WaitForGone("id:git-conflicts", uiWait)
	if got, want := execGit(t, root, "rev-parse", "HEAD^2"), execGit(t, root, "rev-parse", "topic"); got != want {
		t.Fatalf("merge second parent = %q, topic = %q", got, want)
	}
	diskEquals(t, filepath.Join(root, "notes.txt"), "head base\ncontext A\nvalue topic\ncontext B\nfooter topic\n")
}

func TestGitAbortMergeFromTitlebar(t *testing.T) {
	root := gitConflictFixture(t)
	execGitConflict(t, root, "merge", "--no-edit", "topic")
	app := startLocalProject(t, root)
	app.WaitFor("id:git.operation.conflicts", uiWait)
	app.WaitFor("id:vcs.merge.abort", uiWait)
	app.Press("id:vcs.merge.abort")
	waitAlert(t, app, "Abort Merge")
	app.WaitForGone("id:vcs.merge.abort", uiWait)
	if got := execGit(t, root, "ls-files", "-u"); got != "" {
		t.Fatalf("Git retained unmerged entries after abort: %q", got)
	}
	diskEquals(t, filepath.Join(root, "notes.txt"), "head main\ncontext A\nvalue main\ncontext B\nfooter base\n")
}

func TestGitConflictMarkersAndEditorBanner(t *testing.T) {
	root := gitConflictFixture(t)
	execGitConflict(t, root, "-c", "merge.conflictStyle=diff3", "merge", "--no-edit", "topic")
	app := startLocalProject(t, root)
	app.DoublePress("id:folder-entries >> text:notes.txt")
	app.WaitFor("id:git-conflict-banner", uiWait)
	app.WaitFor("id:document-editor >> text:<<<<<<<", uiWait)
	app.ChooseMenu("Help", "Find Action…")
	app.WaitFor(actionQuery, uiWait)
	app.Type(actionQuery, "Next Conflict Marker")
	app.Submit(actionQuery)
	app.ChooseMenu("Help", "Find Action…")
	app.WaitFor(actionQuery, uiWait)
	app.Type(actionQuery, "Accept Both (Conflict at Caret)")
	app.Submit(actionQuery)
	app.WaitFor("id:document-editor >> text:value topic", uiWait)
	app.WaitForGone("id:document-editor >> text:<<<<<<<", uiWait)
	if !strings.Contains(execGit(t, root, "ls-files", "-u", "--", "notes.txt"), "\t") {
		t.Fatal("editing markers should leave conflict stages available")
	}
	app.Key("mod+z")
	app.WaitFor("id:document-editor >> text:<<<<<<<", uiWait)
	app.Press("id:git-conflict-banner.resolve")
	app.WaitFor("id:git-merge.result >> text:value base", uiWait)
}

func TestGitConflictDialogResizes(t *testing.T) {
	root := gitConflictFixture(t)
	execGitConflict(t, root, "merge", "--no-edit", "topic")
	app := startLocalProject(t, root)
	openConflictDialog(t, app)
	const list, first = "id:git-conflicts.files", "id:git-conflicts.yours"
	bounds := app.Find(list).Bounds()
	if button := app.Find(first).Bounds(); button.Origin.X <= bounds.Origin.X+bounds.Size.Width {
		t.Fatalf("wide dialog list %v overlaps actions %v", bounds, button)
	}
	app.Drag("id:git-conflicts.resize", core.Point{X: 40, Y: 72})
	app.WaitUntil(uiWait, func() bool { return app.Find(list).Bounds().Size.Height > bounds.Size.Height+30 })
	app.Resize(430, 530)
	app.WaitUntil(uiWait, func() bool {
		files, actions := app.Find(list).Bounds(), app.Find(first).Bounds()
		return actions.Origin.Y >= files.Origin.Y+files.Size.Height
	})
	app.Press("id:git-conflicts.close")
	app.WaitForGone("id:git-conflicts", uiWait)
}
