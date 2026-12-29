package workbench

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func gitFixture(t *testing.T) (*nsgotest.App, string) {
	t.Helper()
	app, path, _ := editorFixture(t)
	root := filepath.Dir(filepath.Dir(path))
	initGitFixture(t, root)
	writeSearchFixture(t, root, "a.txt", "A before\n")
	writeSearchFixture(t, root, "b.txt", "B before\n")
	execGit(t, root, "add", "a.txt", "b.txt")
	execGit(t, root, "commit", "-qm", "Initial")
	writeSearchFixture(t, root, "a.txt", "A after\n")
	writeSearchFixture(t, root, "b.txt", "B after\n")
	return app, root
}

func initGitFixture(t *testing.T, root string) {
	t.Helper()
	execGit(t, root, "init", "-q", "-b", "main")
	execGit(t, root, "config", "user.name", "NativeIDEA Fixture")
	execGit(t, root, "config", "user.email", "fixture@example.invalid")
	execGit(t, root, "config", "commit.gpgsign", "false")
	execGit(t, root, "config", "core.hooksPath", filepath.Join(root, ".git", "fixture-hooks"))
}

func startLocalProject(t *testing.T, root string, captureScope ...func(*core.Scope)) *nsgotest.App {
	t.Helper()
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		for _, capture := range captureScope {
			capture(cx)
		}
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(960, 640), nsgotest.PendingAlerts())
	app.WaitFor("id:folder-entries", uiWait)
	return app
}

func execGit(t *testing.T, root string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	bytes, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in fixture: %v\n%s", args, err, bytes)
	}
	return string(bytes)
}

func TestGitStagesAndCommitsReviewedFile(t *testing.T) {
	app, root := gitFixture(t)
	settings := openSettingsPage(t, app, "Git")
	settings.Press("id:settings.git.staging-area")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Key("mod+k")
	const change = "id:commit-changes >> role:treeitem a.txt"
	app.WaitFor(change, uiWait)
	app.Press(change)
	chooseActionByID(t, app, gitStageID)
	app.WaitFor("id:commit-changes >> role:treeitem Staged Changes", uiWait)
	if got := execGit(t, root, "diff", "--cached", "--name-only"); got != "a.txt\n" {
		t.Fatalf("staged files = %q", got)
	}
	app.Press(change)
	chooseActionByID(t, app, gitUnstageID)
	app.WaitForGone("id:commit-changes >> role:treeitem Staged Changes", uiWait)
	app.Press(change)
	chooseActionByID(t, app, gitStageID)
	app.WaitFor("id:commit-changes >> role:treeitem Staged Changes", uiWait)
	app.Key("mod+k")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:commit.message").Focused })
	app.Press("id:commit.apply")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:commit-error") && app.Find("id:commit-error").Text == "Specify commit message"
	})
	app.Type("id:commit.message", "Review A")
	app.Press("id:commit.apply")
	app.WaitForGone("id:commit-changes >> role:treeitem a.txt", uiWait)
	app.WaitFor("id:notifications.balloon >> text:1 file committed: Review A", uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find("id:notifications.stripe-count").Text == "1" })
	app.Press("id:notifications.balloon >> id:notifications.dismiss")
	app.WaitForGone("id:notifications.balloon", uiWait)
	app.Press("id:notifications.toggle")
	app.WaitFor("id:notifications-tool-window >> text:1 file committed: Review A", uiWait)
	app.WaitForGone("id:notifications.stripe-count", uiWait)
	app.Press("id:notifications.clear")
	app.WaitFor("id:notifications-tool-window >> text:No notifications", uiWait)
	app.Press("id:notifications.hide")
	app.WaitForGone("id:notifications-tool-window", uiWait)
	if got := execGit(t, root, "log", "-1", "--format=%s"); got != "Review A\n" {
		t.Fatalf("commit message = %q", got)
	}
	if a, b := execGit(t, root, "show", "HEAD:a.txt"), execGit(t, root, "show", "HEAD:b.txt"); a != "A after\n" || b != "B before\n" {
		t.Fatalf("committed a.txt = %q, b.txt = %q", a, b)
	}
	diskEquals(t, filepath.Join(root, "b.txt"), "B after\n")
	diskEquals(t, filepath.Join(root, "a.txt"), "A after\n")
}

func TestGitStagesAndUnstagesOneHunk(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	const file = "review changes.txt"
	contextLines := strings.Repeat("unchanged\n", 12)
	before := "first-old\n" + contextLines + "last-old\n"
	after := "first-new\n" + contextLines + "last-new\n"
	writeSearchFixture(t, root, file, before)
	execGit(t, root, "add", file)
	execGit(t, root, "commit", "-qm", "Initial")
	writeSearchFixture(t, root, file, after)

	app := startLocalProject(t, root)
	openGitLocalChangesForTest(t, app)
	app.Press("id:git-local.view-options")
	chooseWorkbenchMenu(app, "Staging State")
	const row = "id:git-changes >> role:treeitem review changes.txt"
	const hunk = "id:git.hunk.0"
	app.WaitFor(row, uiWait)
	app.Press(row)
	app.WaitFor(hunk, uiWait)
	stale := strings.Replace(after, "first-new", "more recent", 1)
	writeSearchFixture(t, root, file, stale)
	app.Press(hunk)
	app.WaitFor("id:git-error", uiWait)
	app.WaitFor("id:git-diff >> text:more recent", uiWait)
	if got := execGit(t, root, "show", ":"+file); got != before {
		t.Fatalf("applying a stale hunk changed the index: %q", got)
	}
	writeSearchFixture(t, root, file, after)
	app.Press("id:git.refresh")
	app.WaitFor("id:git-diff >> text:first-new", uiWait)
	app.Press(hunk)
	app.WaitFor("id:git-changes >> role:treeitem Staged Changes", uiWait)
	if got := execGit(t, root, "show", ":"+file); got != "first-new\n"+contextLines+"last-old\n" {
		t.Fatalf("index contains more than the first hunk: %q", got)
	}
	diskEquals(t, filepath.Join(root, file), after)

	app.Focus("id:git-changes")
	app.Key("Home")
	app.Key("Down")
	chooseActionByID(t, app, gitUnstageID)
	app.WaitForGone("id:git-changes >> role:treeitem Staged Changes", uiWait)
	if got := execGit(t, root, "show", ":"+file); got != before {
		t.Fatalf("unstaging did not restore the original index: %q", got)
	}
	diskEquals(t, filepath.Join(root, file), after)
}

func openGitLocalChangesForTest(t *testing.T, app *nsgotest.App) {
	t.Helper()
	settings := openSettingsPage(t, app, "Commit")
	toggle := "id:settings.commit.nonModal"
	if settings.Find(toggle).Props.Checked {
		settings.Press(toggle)
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Key("mod+9")
	app.WaitFor("id:git-tool-window >> role:tab Local Changes", uiWait)
	app.Press("id:git-tool-window >> role:tab Local Changes")
	app.WaitFor("id:git-changes", uiWait)
}
