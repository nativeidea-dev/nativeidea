package workbench

import (
	"testing"

	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestCommitSettingsVisualReview(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native test window")
	}
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "notes.txt", "Project notes\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Baseline")
	writeSearchFixture(t, root, "notes.txt", "# TODO write more notes\n")
	app, _ := startWelcomeSnapshotFixture(t, func(w *workbench) {
		w.setAppearance(islandsLight)
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:git.head", uiWait)
	settings := openSettingsSearchResult(t, app, "non-modal commit", "Commit")
	settings.Press("id:settings.search.clear")
	settings.WaitFor("id:settings.sections >> role:treeitem Commit", uiWait)
	if captureIsBlack(settings.Capture()) {
		window := orderWelcomeCaptureWindow(t, 0, "Settings")
		settings.Screenshot("settings-commit")
		orderWelcomeCaptureWindow(t, window, "")
	} else {
		settings.Screenshot("settings-commit")
	}
	settings.Press("id:settings.commit.project")
	settings.Press("id:settings.commit.nonModal")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Key("mod+k")
	app.WaitFor("id:git-commit-dialog", uiWait)
	if captureIsBlack(app.Capture()) {
		window := orderWelcomeCaptureWindow(t, 0, "")
		app.Screenshot("commit-dialog")
		orderWelcomeCaptureWindow(t, window, "")
	} else {
		app.Screenshot("commit-dialog")
	}
}
