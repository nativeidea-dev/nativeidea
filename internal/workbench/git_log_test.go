package workbench

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestGitLogHistoryAndDiff(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	const oldPath, path = "old note.txt", "notes.txt"
	writeSearchFixture(t, root, oldPath, "original\n")
	execGit(t, root, "add", oldPath)
	execGit(t, root, "commit", "-qm", "Add note")
	execGit(t, root, "tag", "v1")
	execGit(t, root, "switch", "-qc", "release")
	writeSearchFixture(t, root, "release.txt", "release\n")
	execGit(t, root, "add", "release.txt")
	execGit(t, root, "commit", "-qm", "Release notes")
	execGit(t, root, "switch", "-q", "main")
	execGit(t, root, "mv", oldPath, path)
	execGit(t, root, "commit", "-qm", "Rename note")
	writeSearchFixture(t, root, path, "revised\n")
	execGit(t, root, "commit", "-qam", "Revise note", "-m", "Document the reconciliation.")
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)

	const commits = "id:git-log-commits"
	const query = "id:git-log.search"
	const files = "id:git-log-files"
	app.ChooseMenu("Git", "Show Git Log")
	app.WaitFor(commits+" >> role:option Revise note", uiWait)
	app.WaitFor(commits+" >> role:option Release notes", uiWait)
	app.Press(commits + " >> role:option Revise note")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:git-log-message") && strings.Contains(app.Find("id:git-log-message").Text, "Document the reconciliation.")
	})
	app.Press(files + " >> role:treeitem notes.txt")
	if !app.Exists("id:git-log-diff") {
		app.Press("id:git-log-files.toggle-preview")
	}
	app.WaitFor("id:git-log-diff >> text:revised", uiWait)
	app.Type(query, "reconciliation")
	app.WaitForGone(commits+" >> role:option Release notes", uiWait)
	app.WaitFor(commits+" >> role:option Revise note", uiWait)

	app.RightClick("id:folder-entries >> text:notes.txt")
	chooseWorkbenchMenu(app, "Git", "Show History for File")
	app.WaitFor("role:tab History: notes.txt", uiWait)
	app.WaitFor(commits+" >> role:option Add note", uiWait)
	app.WaitFor(commits+" >> role:option Rename note", uiWait)
	if app.Exists(commits + " >> role:option Release notes") {
		t.Fatal("file history included an unrelated commit")
	}
	app.Press(commits + " >> role:option Rename note")
	app.WaitFor(files+" >> role:treeitem notes.txt", uiWait)

	app.Press("id:git.branch")
	const branchSearch = "id:git-branches.search"
	app.WaitFor(branchSearch, uiWait)
	app.Type(branchSearch, "release")
	app.WaitFor("id:git-branches.tree >> role:treeitem release", uiWait)
	app.Submit(branchSearch)
	app.Press("id:git-branches.actions >> role:menuitem Show History")
	app.WaitFor("role:tab Log: release", uiWait)
	app.WaitFor(commits+" >> role:option Release notes", uiWait)
	if app.Exists(commits + " >> role:option Revise note") {
		t.Fatal("branch history included a commit outside the branch")
	}
	app.Press("id:git-log.tab")
	app.WaitForGone(commits+" >> role:option Release notes", uiWait)
	app.WaitFor(commits+" >> role:option Revise note", uiWait)
	diskEquals(t, filepath.Join(root, path), "revised\n")
}
