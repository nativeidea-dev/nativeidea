package workbench

import (
	"os"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/resources"
)

func TestGitToolWindowVisualReview(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native test window")
	}
	root := os.Getenv("NATIVEIDEA_GIT_PANEL_FIXTURE")
	if root == "" {
		root = t.TempDir()
		initGitFixture(t, root)
		writeSearchFixture(t, root, "README.md", "# Qt fixture\nBaseline content\n")
		execGit(t, root, "add", ".")
		execGit(t, root, "commit", "-qm", "Initial commit")
		writeSearchFixture(t, root, "README.md", "# Qt fixture\nUpdated content\n")
		writeSearchFixture(t, root, "internal/workspace/nested-directory/settings.go", "package workspace\n")
		writeSearchFixture(t, root, "draft.txt", "unversioned text\n")
	}
	for _, name := range []string{"Inter.ttf", "JetBrainsMono.ttf", "NativeIDEAMono.ttf"} {
		data, err := resources.Fonts.ReadFile("fonts/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if err := nsgotest.RegisterFont(data); err != nil {
			t.Fatal(err)
		}
	}
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Size(1200, 760))
	capture := func(name string) {
		t.Helper()
		if captureIsBlack(app.Capture()) {
			window := orderWelcomeCaptureWindow(t, 0, "")
			defer orderWelcomeCaptureWindow(t, window, "")
		}
		app.Screenshot(name)
	}
	app.WaitFor("id:git.head", uiWait)
	app.Press("id:git.toggle")
	app.WaitFor("id:git-log-commits >> text:Initial commit", uiWait)
	app.WaitFor("id:git-log.branches >> text:main", uiWait)
	capture("git-panel-log")
	app.Press("id:git.window-options")
	app.WaitFor("id:"+popupMenuID+" >> label:View Mode", uiWait)
	capture("git-panel-options")
	app.Key("Escape")
	app.WaitForGone("id:"+popupMenuID, uiWait)
	app.Press("id:git-tool-window >> role:tab Console")
	app.WaitFor("id:git-console.output", uiWait)
	capture("git-panel-console")
	app.Press("id:git.hide")
	app.WaitForGone("id:git-tool-window", uiWait)
	openGitLocalChangesForTest(t, app)
	app.WaitFor("id:git-changes >> text:README.md", uiWait)
	capture("git-panel-local-changes")
	app.Press("id:git-changes >> text:README.md")
	app.WaitFor("id:git-diff >> text:Updated content", uiWait)
	capture("git-panel-diff")
	app.Press("id:git-local.expand")
	app.WaitFor("id:git-changes >> text:settings.go", uiWait)
	capture("git-panel-unversioned")
	app.Post(func() { w.cx.SetLocale("zh-Hans") })
	app.WaitFor("id:git-tool-window >> role:tab 本地更改", uiWait)
	capture("git-panel-local-changes-zh")
}
