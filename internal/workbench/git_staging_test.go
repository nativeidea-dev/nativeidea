package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/nsgotest"
)

func stagingGitFixture(t *testing.T) (*nsgotest.App, string, string, string, string) {
	t.Helper()
	root := t.TempDir()
	initGitFixture(t, root)
	middle := strings.Repeat("context line\n", 6)
	head := "one committed\n" + middle + "last committed\n"
	staged := "one staged\n" + middle + "last committed\n"
	local := "one staged\n" + middle + "last local\n"
	writeSearchFixture(t, root, "notes.txt", head)
	execGit(t, root, "add", "notes.txt")
	execGit(t, root, "commit", "-qm", "Baseline")
	writeSearchFixture(t, root, "notes.txt", staged)
	execGit(t, root, "add", "notes.txt")
	writeSearchFixture(t, root, "notes.txt", local)
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	openGitLocalChangesForTest(t, app)
	app.WaitFor("id:git-changes >> role:treeitem notes.txt >> nth=0", uiWait)
	app.Press("id:git-changes >> role:treeitem notes.txt >> nth=0")
	chooseActionByID(t, app, gitThreeSideDiffID)
	app.WaitFor("id:git-staging.head >> text:one committed", uiWait)
	app.WaitFor("id:git-staging.index >> text:one staged", uiWait)
	app.WaitFor("id:git-staging.local >> text:last local", uiWait)
	return app, root, head, staged, local
}

func waitStagingEnabled(app *nsgotest.App, selector string) {
	app.WaitFor(selector, uiWait)
	app.WaitUntil(uiWait, func() bool { return !app.Find(selector).Props.Disabled })
}

func TestGitThreeSideStagingTransfersChanges(t *testing.T) {
	app, root, head, _, local := stagingGitFixture(t)
	waitStagingEnabled(app, "id:git-staging.next")
	app.Press("id:git-staging.next")
	app.Press("id:git-staging.unstage")
	app.WaitFor("id:git-staging.index >> text:one committed", uiWait)
	if got := execGit(t, root, "show", ":notes.txt"); got != head {
		t.Fatalf("unstaged content = %q", got)
	}
	// Navigate to the second of the two local changes and stage just that hunk.
	waitStagingEnabled(app, "id:git-staging.next")
	app.Press("id:git-staging.next")
	app.Press("id:git-staging.next")
	app.Press("id:git-staging.stage")
	app.WaitFor("id:git-staging.index >> text:last local", uiWait)
	if got := execGit(t, root, "show", ":notes.txt"); got != strings.Replace(head, "last committed", "last local", 1) {
		t.Fatalf("staged content = %q", got)
	}
	diskEquals(t, filepath.Join(root, "notes.txt"), local)
}

func TestGitThreeSideStagingRejectsStaleIndex(t *testing.T) {
	app, root, _, staged, local := stagingGitFixture(t)
	const index = "id:git-staging.index"
	app.WaitFor(index, uiWait)
	app.Focus(index)
	app.Key("mod+down")
	app.Type(index, "index draft")
	app.WaitFor(index+" >> text:index draft >> nth=0", uiWait)
	execGit(t, root, "add", "notes.txt")
	app.Press("id:git-staging.save-index")
	app.WaitFor("id:git-staging.error", uiWait)
	app.WaitFor(index+" >> text:index draft >> nth=0", uiWait)
	if got := execGit(t, root, "show", ":notes.txt"); got != local {
		t.Fatalf("saving a stale review replaced external stages = %q; prior index = %q", got, staged)
	}
	diskEquals(t, filepath.Join(root, "notes.txt"), local)
}

func TestGitThreeSideStagingSavesVersionsSeparately(t *testing.T) {
	app, root, _, staged, local := stagingGitFixture(t)
	const index = "id:git-staging.index"
	app.Focus(index)
	app.Key("mod+down")
	app.Type(index, "only in index")
	app.Press("id:git-staging.save-index")
	wantIndex := staged + "only in index"
	app.WaitUntil(uiWait, func() bool { return execGit(t, root, "show", ":notes.txt") == wantIndex })
	app.WaitUntil(uiWait, func() bool { return !app.Find("id:git-staging.reload").Props.Disabled })
	diskEquals(t, filepath.Join(root, "notes.txt"), local)
	const right = "id:git-staging.local"
	app.Focus(right)
	app.Key("mod+down")
	app.Type(right, "only on disk")
	app.Press("id:git-staging.save-local")
	app.WaitUntil(uiWait, func() bool {
		text, err := os.ReadFile(filepath.Join(root, "notes.txt"))
		return err == nil && string(text) == local+"only on disk"
	})
	if got := execGit(t, root, "show", ":notes.txt"); got != wantIndex {
		t.Fatalf("saving Local Version staged content %q", got)
	}
	diskEquals(t, filepath.Join(root, "notes.txt"), local+"only on disk")
}
