package workbench

import (
	"testing"

	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestSettingsIssueNavigation(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "notes.txt", "Release notes\n")
	execGit(t, root, "add", "notes.txt")
	execGit(t, root, "commit", "-qm", "Fix #34", "-m", "Follow up on #35.")
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Show Git Log")
	const commit = "id:git-log-commits >> role:option Fix #34"
	const summaryLink = commit + " >> role:link #34"
	const detailLink = "id:git-log-message >> role:link #35"
	app.WaitFor(commit, uiWait)
	app.Press(commit)
	app.WaitFor("id:git-log-message", uiWait)

	const page = "Issue Navigation"
	const prefix = "id:settings.issueNavigation."
	const first = prefix + "row.0"
	settings := openSettingsPage(t, app, page)
	settings.Press(prefix + "github")
	settings.WaitFor(first, uiWait)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if app.Exists(summaryLink) {
		t.Fatal("cancelled issue navigation rules modified the Git log")
	}

	settings = openSettingsPage(t, app, page)
	settings.Press(prefix + "add")
	const pattern, link = first + ".pattern", first + ".link"
	settings.WaitFor(pattern, uiWait)
	settings.Type(pattern, "[")
	settings.WaitFor(prefix+"invalid", uiWait)
	settings.Key("Escape")
	settings.WaitForGone(first, uiWait)
	settings.Press(prefix + "github")
	settings.Press(first)
	settings.Press(prefix + "edit")
	settings.WaitFor(link, uiWait)
	settings.Clear(link)
	settings.Type(link, "https://tracker.example.invalid/issues/$1")
	settings.Submit(link)
	settings.WaitForGone(link, uiWait)
	settings.Press("id:settings.apply")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.WaitFor(summaryLink, uiWait)
	app.WaitFor(detailLink, uiWait)
	if nsgotest.Target() == "" {
		var destination string
		app.OpenURL = func(target string) bool { destination = target; return true }
		app.Press(detailLink)
		if destination != "https://tracker.example.invalid/issues/35" {
			t.Fatalf("clicked issue URL = %q", destination)
		}
	}

	settings = openSettingsPage(t, app, page)
	settings.WaitFor(first+" >> text:https://tracker.example.invalid/issues/$1", uiWait)
	settings.Press(prefix + "project")
	settings.Press(first)
	settings.Press(prefix + "remove")
	settings.WaitForGone(first, uiWait)
	settings.Press("id:settings.reset")
	settings.WaitFor(first, uiWait)
	settings.Press(first)
	settings.Press(prefix + "remove")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.WaitForGone(summaryLink, uiWait)
	app.WaitForGone(detailLink, uiWait)
	settings = openSettingsPage(t, app, page)
	settings.Find(first)
	settings.Press(prefix + "project")
	settings.WaitForGone(first, uiWait)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
