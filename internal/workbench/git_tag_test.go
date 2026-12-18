package workbench

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestGitTagCreatesAnnotatedAndReviewsForce(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	for _, version := range []string{"initial", "middle", "current"} {
		writeSearchFixture(t, root, "notes.txt", version+"\n")
		execGit(t, root, "add", "notes.txt")
		execGit(t, root, "commit", "-qm", version)
	}
	initial := execGit(t, root, "rev-parse", "HEAD~2")
	middle := execGit(t, root, "rev-parse", "HEAD~1")
	head := execGit(t, root, "rev-parse", "HEAD")

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	const dialog = "id:git-tag-dialog"
	const name = "id:git-tag.name"
	const create = "id:git-tag.create"
	const tag = "release/v1"
	const ref = "refs/tags/" + tag
	openTag := func() {
		t.Helper()
		app.ChooseMenu("Git", "New Tag…")
		app.WaitFor(name, uiWait)
		app.WaitUntil(uiWait, func() bool { return app.Find(name).Focused })
	}
	openTag()
	label, field := app.Find(dialog+" >> text:Tag name:").Bounds(), app.Find(name).Bounds()
	if label.Origin.X+label.Size.Width >= field.Origin.X ||
		app.Find("id:git-tag.commit").Bounds().Origin.X != field.Origin.X ||
		app.Find("id:git-tag.force").Bounds().Origin.X != field.Origin.X {
		t.Fatalf("tag fields do not align with the name input")
	}
	app.Type(name, "bad tag")
	app.WaitFor("id:git-tag.validation", uiWait)
	if !app.Find(create).Props.Disabled {
		t.Fatal("invalid tag name enabled Create Tag")
	}
	app.Resize(400, 620)
	app.WaitUntil(uiWait, func() bool {
		label, field := app.Find(dialog+" >> text:Tag name:").Bounds(), app.Find(name).Bounds()
		return field.Origin.Y >= label.Origin.Y+label.Size.Height && field.Origin.X == label.Origin.X
	})
	app.Clear(name)
	app.Type(name, tag)
	app.Clear("id:git-tag.commit")
	app.Type("id:git-tag.commit", "HEAD~2")
	const message = "Release candidate\nReviewed changes."
	app.Type("id:git-tag.message", message)
	app.WaitUntil(uiWait, func() bool { return !app.Find(create).Props.Disabled })
	app.Press(create)
	app.WaitForGone(dialog, uiWait)
	if got := execGit(t, root, "cat-file", "-t", ref); got != "tag\n" {
		t.Fatalf("created tag object type %q", got)
	}
	if got := execGit(t, root, "rev-parse", ref+"^{commit}"); got != initial {
		t.Fatalf("annotated tag commit = %q, want %q", got, initial)
	}
	if got := execGit(t, root, "for-each-ref", "--format=%(contents)", ref); got != message+"\n\n" {
		t.Fatalf("annotated tag message = %q", got)
	}

	openTag()
	app.Type(name, tag)
	app.WaitFor(dialog+" >> text:Tag ‘"+tag+"’ already exists", uiWait)
	if !app.Find(create).Props.Disabled {
		t.Fatal("existing tag enabled Create Tag without Force")
	}
	app.Press("id:git-tag.force")
	execGit(t, root, "tag", "-f", tag, "HEAD~1")
	app.Press(create)
	app.WaitFor("id:git-tag.error", uiWait)
	if got := execGit(t, root, "rev-parse", ref); got != middle {
		t.Fatalf("stale tag operation overwrote %q with %q", middle, got)
	}
	app.WaitFor(dialog+" >> text:Tag ‘"+tag+"’ already exists", uiWait)
	app.Press("id:git-tag.force")
	app.WaitUntil(uiWait, func() bool { return !app.Find(create).Props.Disabled })
	app.Press(create)
	app.WaitForGone(dialog, uiWait)
	if got := execGit(t, root, "rev-parse", ref); got != head {
		t.Fatalf("forced tag = %q, want %q", got, head)
	}
	diskEquals(t, filepath.Join(root, "notes.txt"), "current\n")

	app.Resize(960, 640)
	app.ChooseMenu("Git", "Show Git Log")
	const row = "id:git-log-commits >> text:middle"
	app.WaitFor(row, uiWait)
	app.RightClick(row)
	chooseWorkbenchMenu(app, "New Tag…")
	app.WaitFor(name, uiWait)
	app.Type(name, "from-log")
	app.WaitUntil(uiWait, func() bool { return !app.Find(create).Props.Disabled })
	app.Press(create)
	app.WaitForGone(dialog, uiWait)
	if got := execGit(t, root, "rev-parse", "refs/tags/from-log"); got != middle {
		t.Fatalf("log tag = %q, want the right-clicked revision %q", got, middle)
	}
	if got := execGit(t, root, "cat-file", "-t", "refs/tags/from-log"); got != "commit\n" {
		t.Fatalf("log tag object type = %q", got)
	}
}

func TestGitTagPushDeleteAndRestore(t *testing.T) {
	root, bare := t.TempDir(), t.TempDir()
	initGitFixture(t, root)
	execGit(t, bare, "init", "--bare", "-q")
	execGit(t, root, "remote", "add", "origin", bare)
	writeSearchFixture(t, root, "notes.txt", "initial\n")
	execGit(t, root, "add", "notes.txt")
	execGit(t, root, "commit", "-qm", "Initial")
	execGit(t, root, "commit", "--allow-empty", "-qm", "Release")
	const tag, ref = "release/v2", "refs/tags/release/v2"
	execGit(t, root, "tag", "--no-sign", "-am", "Release message", tag)
	original := strings.TrimSpace(execGit(t, root, "rev-parse", ref))
	ancestor := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD~1"))

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	choose := func(action string) {
		t.Helper()
		app.Press("id:git.branch")
		app.WaitFor("id:git-branches.search", uiWait)
		app.Type("id:git-branches.search", tag)
		app.WaitFor("id:git-branches.tree >> role:treeitem "+tag, uiWait)
		app.Submit("id:git-branches.search")
		app.Press("id:git-branches.actions >> role:menuitem " + action)
		app.WaitForGone("id:git-branches", uiWait)
	}
	choose("Push to origin")
	app.WaitFor("text:Pushed tag "+tag+" to origin", uiWait)
	if remote := strings.TrimSpace(execGit(t, bare, "rev-parse", ref)); remote != original {
		t.Fatalf("push sent tag object %q, want %q", remote, original)
	}
	choose("Delete")
	const restore = "id:notifications.balloon >> role:button Restore"
	app.WaitFor(restore, uiWait)
	if got := execGit(t, root, "tag", "--list", tag); got != "" {
		t.Fatalf("local tag was not deleted: %q", got)
	}
	app.Press(restore)
	app.WaitFor("text:Restored tag "+tag, uiWait)
	if got := strings.TrimSpace(execGit(t, root, "rev-parse", ref)); got != original {
		t.Fatalf("restored tag object %q, want %q", got, original)
	}

	choose("Delete")
	app.Press("id:notifications.toggle")
	const deleteRemote = "id:notifications-tool-window >> role:button Delete on Remote"
	app.WaitFor(deleteRemote, uiWait)
	execGit(t, bare, "update-ref", ref, ancestor)
	app.Press(deleteRemote)
	app.WaitFor("id:notifications-tool-window >> text:stale info", uiWait)
	if remote := strings.TrimSpace(execGit(t, bare, "rev-parse", ref)); remote != ancestor {
		t.Fatalf("remote deletion overwrote external ref %q with %q", ancestor, remote)
	}
	execGit(t, bare, "update-ref", ref, original)
	app.WaitUntil(uiWait, func() bool { return !app.Find(deleteRemote).Props.Disabled })
	app.Press(deleteRemote)
	app.WaitFor("id:notifications-tool-window >> text:Deleted tag "+tag+" on its remotes", uiWait)
	if got := execGit(t, bare, "tag", "--list", tag); got != "" {
		t.Fatalf("remote retained the deleted tag: %q", got)
	}
}
