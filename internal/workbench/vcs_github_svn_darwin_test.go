//go:build darwin

package workbench

import (
	"image/color"
	"os"
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestGitHubIssuesActionsNativeWindow(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}
	srv, st := startMockGitHubIssuesActionsServer(t, "native-tok")
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Init")
	execGit(t, root, "remote", "add", "origin", "https://github.com/acme/app.git")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		_ = w.githubPRAccount.Set(githubPRAccountPrefs{Host: "github.com", APIBaseURL: srv.URL, Login: "alice"})
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Size(1240, 780))

	app.WaitFor("id:git.head", uiWait)
	app.Post(func() {
		tree := w.project.Get()
		if tree.git.pullRequests == nil {
			tree.git.pullRequests = newGitPRSession(w.cx)
		}
		tree.git.pullRequests.fallbackToken = "native-tok"
		w.showGitTab(tree, gitTab{kind: gitIssuesTab})
	})
	app.WaitFor("id:git-issues.detail >> text:Support Actions logs", uiWait)
	app.Press("id:git-actions.tab")
	app.WaitFor("id:git-actions.logs-scroll >> text:Running go test", uiWait)
	app.Press("id:git-actions.rerun")
	app.WaitUntil(uiWait, func() bool {
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.rerunCount == 1
	})
}

func TestGitImageDiffAndSettingsNativeWindow(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}
	root := t.TempDir()
	initGitFixture(t, root)
	img1 := makePNGBytes(t, 4, 4, color.NRGBA{R: 20, G: 40, B: 60, A: 255}, color.NRGBA{R: 20, G: 40, B: 60, A: 255})
	img2 := makePNGBytes(t, 4, 4, color.NRGBA{R: 20, G: 40, B: 60, A: 255}, color.NRGBA{R: 255, G: 0, B: 0, A: 255})
	if err := os.WriteFile(filepath.Join(root, "icon.png"), img1, 0o644); err != nil {
		t.Fatal(err)
	}
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Add icon")
	if err := os.WriteFile(filepath.Join(root, "icon.png"), img2, 0o644); err != nil {
		t.Fatal(err)
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Size(1200, 760))

	app.WaitFor("id:git.head", uiWait)
	openGitLocalChangesForTest(t, app)
	app.WaitFor("id:git-changes >> text:icon.png", uiWait)
	app.Press("id:git-changes >> text:icon.png")
	app.WaitFor("id:git-image-diff >> text:1 / 16 pixels changed", uiWait)

	settings := openSettingsPage(t, app, "Git")
	settings.Press("id:settings.git.signCommits")
	settings.Press("id:settings.git.enableIntegration")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	if w.gitIntegrationEnabled() {
		t.Fatal("Enable Git integration toggle did not disable Git integration in native window")
	}
}

func TestSubversionToolWindowAndSettingsNativeWindow(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}
	wcRoot := t.TempDir()
	binDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(wcRoot, ".svn"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, wcRoot, "app.go", "package main\n")
	fakeSVN := writeWorkbenchFakeSVN(t, binDir)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, wcRoot)
		return w.view()
	}, nsgotest.Size(1200, 760))

	settings := openSettingsPage(t, app, "Subversion")
	settings.Focus("id:settings.svn.executable")
	settings.Commit("id:settings.svn.executable", fakeSVN)
	settings.Press("id:settings.svn.test")
	settings.WaitFor("id:settings.svn >> text:svn 1.14.3", uiWait)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	app.Post(func() { w.runAction(svnToolID) })
	app.WaitFor("id:svn-tool-window >> text:Rev 12", uiWait)
	app.WaitFor("id:svn.changes-list >> text:app.go", uiWait)
	app.Press("id:svn.tab.log")
	app.WaitFor("id:svn.log-list >> text:SVN initial", uiWait)
}
