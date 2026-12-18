//go:build darwin

package workbench

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestGitStashDropDialogMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("macOS native window verification test")
	}

	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {}\n")
	execGit(t, root, "add", "main.go")
	execGit(t, root, "commit", "-qm", "Initial commit")
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() { println(\"wip\") }\n")
	execGit(t, root, "stash", "push", "-m", "WIP: refactor project tree git colors")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("zh-Hans")
		w = newWorkbench(cx)
		w.storeSetting(w.appearance.Set(islandsDark))
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Size(1120, 740), nsgotest.PendingAlerts())

	app.WaitFor("id:git.head", uiWait)
	app.Post(func() { w.showGitStash(true) })
	app.WaitFor("id:git-unstash.list >> role:treeitem WIP: refactor project tree git colors", uiWait)
	app.Press("id:git-unstash.drop")
	app.WaitFor("id:"+workbenchAlertDialogID, uiWait)
	if alerts := app.Alerts(); len(alerts) != 0 {
		t.Fatalf("unexpected OS alert %+v while dropping stash", alerts)
	}
	app.Settle()

	shot := app.Capture()
	if captureIsBlack(shot) {
		window := orderWelcomeCaptureWindow(t, 0, "")
		defer orderWelcomeCaptureWindow(t, window, "")
		app.Settle()
		shot = app.Capture()
	}
	if captureIsBlack(shot) {
		t.Fatalf("captured black bitmap for stash drop dialog")
	}
	app.Screenshot("git-stash-drop-dialog")

	if shotDir := os.Getenv("NATIVEIDEA_PROJECT_TREE_GIT_SHOT_DIR"); shotDir != "" {
		if err := os.MkdirAll(shotDir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", shotDir, err)
		}
		dest := filepath.Join(shotDir, "git-stash-drop-dialog-dark.png")
		f, err := os.Create(dest)
		if err != nil {
			t.Fatalf("create %s: %v", dest, err)
		}
		if err := png.Encode(f, shot); err != nil {
			f.Close()
			t.Fatalf("encode %s: %v", dest, err)
		}
		if err := f.Close(); err != nil {
			t.Fatalf("close %s: %v", dest, err)
		}
	}

	// Verify Cancel dismisses dialog and keeps stash.
	app.Press("id:workbench.alert.action.0")
	app.WaitForGone("id:"+workbenchAlertDialogID, uiWait)
	if got := execGit(t, root, "stash", "list"); got == "" {
		t.Fatal("cancel dropped stash unexpectedly")
	}
}
