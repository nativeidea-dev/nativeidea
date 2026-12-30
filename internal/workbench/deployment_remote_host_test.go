package workbench

import (
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestDeploymentRemoteHostFileDropTargetsFoldersFilesAndRoot(t *testing.T) {
	project := t.TempDir()
	remote := filepath.Join(t.TempDir(), "remote")
	if err := os.Mkdir(remote, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(remote, "target"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(remote, "existing.txt"), []byte("existing\n"), 0600); err != nil {
		t.Fatal(err)
	}
	settings := workspace.DeploymentSettings{Servers: []workspace.DeploymentServer{{
		ID: "local", Name: "Local deployment", Kind: workspace.DeploymentLocal, RootPath: remote,
		Mappings: []workspace.DeploymentMapping{{Local: ".", Deployment: "."}},
	}}}
	settingsState := workspace.DefaultDeploymentSettingsState()
	settingsState.Global = settings
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		if err := w.deployment.Set(settingsState); err != nil {
			t.Fatal(err)
		}
		openTrustedFixture(t, w, project)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 760), nsgotest.PendingAlerts())
	app.WaitFor("id:folder-entries", uiWait)
	app.Post(func() { w.runDeploymentBrowseRemote() })
	app.WaitFor("id:remote-host.root", uiWait)
	app.WaitFor("id:remote-host.tree >> text:target", uiWait)

	remoteHostRequest := func() uint64 {
		return readOnUI(app, func() uint64 { return w.project.Get().remoteHost.request })
	}
	waitRemoteHostRefreshed := func(before uint64) {
		app.WaitUntil(uiWait, func() bool {
			return readOnUI(app, func() bool {
				host := w.project.Get().remoteHost
				return host.request > before && !host.loading.Get()
			})
		})
	}

	file := filepath.Join(t.TempDir(), "file.txt")
	if err := os.WriteFile(file, []byte("folder row\n"), 0600); err != nil {
		t.Fatal(err)
	}
	before := remoteHostRequest()
	app.DropFiles("id:remote-host.tree >> text:target", testFileURL(file))
	waitForRemoteFile(t, app, filepath.Join(remote, "target", "file.txt"), "folder row\n")
	waitRemoteHostRefreshed(before)

	folder := filepath.Join(t.TempDir(), "upload-folder")
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "inside.txt"), []byte("folder drop\n"), 0600); err != nil {
		t.Fatal(err)
	}
	before = remoteHostRequest()
	app.DropFiles("id:remote-host.tree >> text:target", testFileURL(folder))
	waitForRemoteFile(t, app, filepath.Join(remote, "target", "upload-folder", "inside.txt"), "folder drop\n")
	waitRemoteHostRefreshed(before)

	parentDrop := filepath.Join(t.TempDir(), "parent.txt")
	if err := os.WriteFile(parentDrop, []byte("file row\n"), 0600); err != nil {
		t.Fatal(err)
	}
	before = remoteHostRequest()
	app.DropFiles("id:remote-host.tree >> text:existing.txt", testFileURL(parentDrop))
	waitForRemoteFile(t, app, filepath.Join(remote, "parent.txt"), "file row\n")
	waitRemoteHostRefreshed(before)

	rootDrop := filepath.Join(t.TempDir(), "root.txt")
	if err := os.WriteFile(rootDrop, []byte("empty tree\n"), 0600); err != nil {
		t.Fatal(err)
	}
	before = remoteHostRequest()
	app.DropFiles("id:remote-host.drop-zone", testFileURL(rootDrop))
	waitForRemoteFile(t, app, filepath.Join(remote, "root.txt"), "empty tree\n")
	waitRemoteHostRefreshed(before)
	app.WaitFor("id:remote-host.tree >> text:root.txt", uiWait)
}

func TestDeploymentRemoteDropPathsDeduplicateFileAndFolderURLs(t *testing.T) {
	file := filepath.Join(t.TempDir(), "upload.txt")
	if err := os.WriteFile(file, []byte("upload\n"), 0600); err != nil {
		t.Fatal(err)
	}
	folder := t.TempDir()
	paths, err := deploymentRemoteDropPaths([]string{testFileURL(file), testFileURL(file), testFileURL(folder)})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{file, folder}
	if len(paths) != len(want) {
		t.Fatalf("drop paths = %v, want %v", paths, want)
	}
	for index := range want {
		if paths[index] != want[index] {
			t.Fatalf("drop paths = %v, want %v", paths, want)
		}
	}
}

func testFileURL(path string) string {
	return (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String()
}

func waitForRemoteFile(t *testing.T, app *nsgotest.App, file, want string) {
	t.Helper()
	app.WaitUntil(uiWait, func() bool {
		contents, err := os.ReadFile(file)
		return err == nil && string(contents) == want
	})
}
