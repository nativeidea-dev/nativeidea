package workbench

import (
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestGitUntrackedFileColorInProjectTreeAndTab(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "tracked.go", "package fixture\n")
	initGitFixture(t, root)
	execGit(t, root, "add", "tracked.go")
	execGit(t, root, "commit", "-qm", "Initial")
	writeSearchFixture(t, root, "pkg/untracked.go", "package fixture\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}),
		nsgotest.Size(960, 640), nsgotest.PendingAlerts())

	const folderName = "id:folder-entries >> text:pkg"
	app.WaitFor(folderName, uiWait)
	want := core.RGB(schemeColors["vcsUntracked"][0])
	app.DoublePress(folderName)
	const treeName = "id:folder-entries >> text:untracked.go"
	app.WaitFor(treeName, uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find(treeName).TextStyle.Color == want })

	app.DoublePress(treeName)
	app.WaitFor("id:document-editor", uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find("id:document-name").TextStyle.Color == want })

	status := &workspace.GitStatus{Changes: []workspace.GitChange{
		{Path: "pkg/untracked.go", Index: '?', Worktree: '?'},
	}}
	if got := gitStatusFileColor(status, root, "pkg/untracked.go"); got != "vcsUntracked" {
		t.Fatalf("untracked file status color = %q, want vcsUntracked", got)
	}
	if nsgotest.Target() == "macos" {
		app.Screenshot("git-untracked-file-colors")
	}
}
