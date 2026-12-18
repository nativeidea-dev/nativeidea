package workbench

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestDeploymentSyncPreviewsTextBinaryAndLargeFiles(t *testing.T) {
	project := t.TempDir()
	remote := filepath.Join(t.TempDir(), "deployed")
	if err := os.Mkdir(remote, 0700); err != nil {
		t.Fatal(err)
	}
	for name, contents := range map[string][]byte{
		"01.txt": {'l', 'o', 'c', 'a', 'l', '\n'},
		"02.bin": {0, 0xff, 0x01},
	} {
		if err := os.WriteFile(filepath.Join(project, name), contents, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(remote, name), []byte("remote\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	large, err := os.OpenFile(filepath.Join(remote, "03-large.txt"), os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err := large.Truncate(workspace.DeploymentTextPreviewLimit + 1); err != nil {
		large.Close()
		t.Fatal(err)
	}
	if err := large.Close(); err != nil {
		t.Fatal(err)
	}

	settings := workspace.DeploymentSettings{Servers: []workspace.DeploymentServer{{
		ID: "local", Name: "Local deployment", Kind: workspace.DeploymentLocal, RootPath: remote,
		Mappings: []workspace.DeploymentMapping{{Local: ".", Deployment: "."}},
	}}}
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, project)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 760), nsgotest.PendingAlerts())
	app.WaitFor("id:folder-entries", uiWait)
	app.Post(func() {
		w.startDeploymentSync(w.project.Get(), settings, "local", []string{"."})
	})

	app.WaitFor("id:deployment-sync.row.01.txt", uiWait)
	app.WaitFor("id:comparison.caption.left >> text:Local: 01.txt", uiWait)
	app.WaitFor("id:comparison.caption.right >> text:Local deployment:", uiWait)
	app.WaitFor("id:comparison.editor.left >> text:local", uiWait)
	app.WaitFor("id:comparison.editor.right >> text:remote", uiWait)
	app.Post(func() {
		w.deploymentSyncDialog.preview.Set(&deploymentSyncPreview{message: "Temporary preview failure", alert: true})
	})
	app.WaitFor("id:deployment-sync.preview.retry", uiWait)
	app.Press("id:deployment-sync.preview.retry")
	app.WaitFor("id:comparison.editor.right >> text:remote", uiWait)

	const previewMessage = "id:deployment-sync.preview.message"
	waitPreviewMessage := func(message string) {
		t.Helper()
		app.WaitUntil(uiWait, func() bool {
			return app.Exists(previewMessage) && app.Find(previewMessage).Text == message
		})
	}
	app.Press("id:deployment-sync.row.02.bin")
	waitPreviewMessage("Binary files cannot be shown as text.")
	app.Press("id:deployment-sync.row.03-large.txt")
	waitPreviewMessage("This file is too large for the text preview.")
}

func TestDeploymentSyncCombinesMultipleTargets(t *testing.T) {
	project := t.TempDir()
	remote := filepath.Join(t.TempDir(), "deployed")
	if err := os.Mkdir(remote, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"first.txt", "second.txt", "unselected.txt"} {
		if err := os.WriteFile(filepath.Join(project, name), []byte("local\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(remote, name), []byte("remote\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	settings := workspace.DeploymentSettings{Servers: []workspace.DeploymentServer{{
		ID: "local", Name: "Local deployment", Kind: workspace.DeploymentLocal, RootPath: remote,
		Mappings: []workspace.DeploymentMapping{{Local: ".", Deployment: "."}},
	}}}
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, project)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 760), nsgotest.PendingAlerts())
	app.WaitFor("id:folder-entries", uiWait)
	app.Post(func() {
		w.startDeploymentSync(w.project.Get(), settings, "local", []string{"first.txt", "second.txt"})
	})
	app.WaitFor("id:deployment-sync.row.first.txt", uiWait)
	app.WaitFor("id:deployment-sync.row.second.txt", uiWait)
	app.WaitFor("id:comparison.editor.right >> text:remote", uiWait)
	if app.Exists("id:deployment-sync.row.unselected.txt") {
		t.Fatal("sync preview included an unselected path")
	}
	app.Press("text:Close")
	app.WaitForGone("id:deployment-sync", uiWait)
}

func TestProjectTreeMultiSelectionProvidesDeploymentTargets(t *testing.T) {
	project := t.TempDir()
	for _, name := range []string{"first.txt", "second.txt"} {
		if err := os.WriteFile(filepath.Join(project, name), []byte("text\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, project)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 760), nsgotest.PendingAlerts())
	app.WaitFor("id:folder-entries >> text:first.txt", uiWait)
	app.WaitFor("id:folder-entries >> text:second.txt", uiWait)
	main := app.Surface("index:0")
	main.Press("id:folder-entries >> text:first.txt")
	main.PressWith("id:folder-entries >> text:second.txt", core.Modifiers{Platform: true})
	var multiTargets []string
	var emptyTargets []string
	var singleTarget []string
	var oneRemaining []string
	app.Post(func() {
		tree := w.project.Get()
		multiTargets = w.deploymentTargetPaths(tree)
	})
	app.Settle()
	want := []string{filepath.Join(project, "first.txt"), filepath.Join(project, "second.txt")}
	if !slices.Equal(multiTargets, want) {
		t.Fatalf("deployment targets = %v, want %v", multiTargets, want)
	}

	main.PressWith("id:folder-entries >> text:first.txt", core.Modifiers{Control: true})
	app.Post(func() { oneRemaining = w.deploymentTargetPaths(w.project.Get()) })
	app.Settle()
	if !slices.Equal(oneRemaining, []string{filepath.Join(project, "second.txt")}) {
		t.Fatalf("targets after deselecting first = %v", oneRemaining)
	}
	main.PressWith("id:folder-entries >> text:second.txt", core.Modifiers{Platform: true})
	app.Post(func() { emptyTargets = w.deploymentTargetPaths(w.project.Get()) })
	app.Settle()
	if len(emptyTargets) != 0 {
		t.Fatalf("explicitly empty selection fell back to %v", emptyTargets)
	}
	app.Post(func() {
		w.pane.Set(projectPaneID)
		tree := w.project.Get()
		tree.deploymentTargets.Set(nil)
		tree.selected.Set("first.txt")
		singleTarget = w.deploymentTargetPaths(tree)
	})
	app.Settle()
	if !slices.Equal(singleTarget, []string{filepath.Join(project, "first.txt")}) {
		t.Fatalf("single project tree selection = %v", singleTarget)
	}
}
