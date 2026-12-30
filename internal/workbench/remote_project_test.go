package workbench

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sourcegraph/jsonrpc2"

	"github.com/nativeidea-dev/nativeidea/internal/remoteserver"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestRemoteProjectMaterializeAndDirectorySync(t *testing.T) {
	service := &remoteProjectServiceFixture{
		entries: map[string][]remoteserver.DirectoryEntry{
			".": {
				{Name: "main.go", Path: "main.go"},
				{Name: "src", Path: "src", IsDir: true},
			},
			"src": {{Name: "lib.go", Path: "src/lib.go"}},
		},
		files: map[string][]byte{
			"main.go":    []byte("package main\n"),
			"src/lib.go": []byte("package src\n"),
		},
	}
	cache := filepath.Join(t.TempDir(), "remote")
	session := &remoteProjectSession{server: service, cacheRoot: cache, baselines: map[string]string{}}
	if err := session.materialize(context.Background(), nil); err != nil {
		t.Fatalf("materialize remote project: %v", err)
	}
	if err := session.loadDirectory(context.Background(), "src", nil); err != nil {
		t.Fatalf("load nested remote directory: %v", err)
	}
	for name, want := range map[string]string{"main.go": "package main\n", "src/lib.go": "package src\n"} {
		got, err := os.ReadFile(filepath.Join(cache, name))
		if err != nil || string(got) != want {
			t.Fatalf("materialized %s = %q, %v", name, got, err)
		}
	}
	if session.baselines["main.go"] == "" || session.baselines["src/lib.go"] == "" {
		t.Fatalf("remote file baselines = %#v", session.baselines)
	}

	service.entries["."] = []remoteserver.DirectoryEntry{{Name: "main.go", Path: "main.go"}, {Name: "new.txt", Path: "new.txt"}}
	service.files["main.go"] = []byte("package main\n// remote update\n")
	service.files["new.txt"] = []byte("created remotely\n")
	delete(service.entries, "src")
	delete(service.files, "src/lib.go")
	if err := session.syncDirectory(context.Background(), ".", service.entries["."], nil); err != nil {
		t.Fatalf("sync changed remote directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cache, "src")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("deleted remote directory remains in cache: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(cache, "main.go")); err != nil || string(got) != string(service.files["main.go"]) {
		t.Fatalf("updated remote file = %q, %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(cache, "new.txt")); err != nil || string(got) != string(service.files["new.txt"]) {
		t.Fatalf("new remote file = %q, %v", got, err)
	}
}

func TestRemoteProjectCacheRejectsEscapingPaths(t *testing.T) {
	for _, name := range []string{"", ".", "../outside", "/outside", "sub/../../outside"} {
		if path, err := remoteCacheRelative(name); err == nil {
			t.Errorf("remote path %q became local path %q", name, path)
		}
	}
	for _, name := range []string{"main.go", "src/lib.go"} {
		if path, err := remoteCacheRelative(name); err != nil || filepath.IsAbs(path) {
			t.Errorf("valid remote path %q = %q, %v", name, path, err)
		}
	}
}

func TestRemoteTerminalStartupQuotesProjectPath(t *testing.T) {
	const directory = "/srv/work spaces/owner's project"
	want := "cd '/srv/work spaces/owner'\\''s project'"
	if got := remoteTerminalStartLine(directory); got != want {
		t.Fatalf("remote terminal start line = %q, want %q", got, want)
	}
}

func TestRemoteProjectCacheMetadataRoundTrip(t *testing.T) {
	dataDirectory := t.TempDir()
	configuration := workspace.SSHConfiguration{ID: "build-profile", Host: "build.example.test", User: "dev", Port: 22}
	identity := remoteProjectIdentity(configuration, "/srv/app")
	cacheRoot := remoteProjectCachePath(dataDirectory, identity)
	metadata := remoteProjectCacheMetadata{Version: 1, Identity: identity, SSHConfigurationID: "build-profile", ProjectPath: "/srv/app"}
	if err := writeRemoteProjectCacheMetadata(cacheRoot, metadata); err != nil {
		t.Fatalf("write remote cache metadata: %v", err)
	}
	metadataPath, ok := remoteProjectCacheMetadataPath(dataDirectory, cacheRoot)
	if !ok || metadataPath != cacheRoot+".json" {
		t.Fatalf("remote metadata path = %q, %v", metadataPath, ok)
	}
	got, err := readRemoteProjectCacheMetadata(metadataPath)
	if err != nil || got != metadata {
		t.Fatalf("remote cache metadata = %#v, %v", got, err)
	}
	if _, ok := remoteProjectCacheMetadataPath(dataDirectory, filepath.Join(cacheRoot, "nested")); ok {
		t.Fatal("nested project path was treated as a remote cache root")
	}
	containerIdentity := remoteDevContainerIdentity(filepath.Join(dataDirectory, "local project"), "")
	containerCache := remoteProjectCachePath(dataDirectory, containerIdentity)
	containerMetadata := remoteProjectCacheMetadata{Version: 2, Identity: containerIdentity,
		HostKind: remoteDevelopmentDevContainer, LocalPath: filepath.Join(dataDirectory, "local project"), ProjectPath: "/workspaces/app"}
	if err := writeRemoteProjectCacheMetadata(containerCache, containerMetadata); err != nil {
		t.Fatalf("write container cache metadata: %v", err)
	}
	containerMetadataPath, ok := remoteProjectCacheMetadataPath(dataDirectory, containerCache)
	if !ok {
		t.Fatal("container cache metadata path was rejected")
	}
	if got, err := readRemoteProjectCacheMetadata(containerMetadataPath); err != nil || got != containerMetadata {
		t.Fatalf("container cache metadata = %#v, %v", got, err)
	}
	wslIdentity := remoteWSLIdentity("Ubuntu-24.04", "/home/dev/app")
	wslCache := remoteProjectCachePath(dataDirectory, wslIdentity)
	wslMetadata := remoteProjectCacheMetadata{Version: 3, Identity: wslIdentity, HostKind: remoteDevelopmentWSL,
		WSLDistro: "Ubuntu-24.04", ProjectPath: "/home/dev/app"}
	if err := writeRemoteProjectCacheMetadata(wslCache, wslMetadata); err != nil {
		t.Fatalf("write WSL cache metadata: %v", err)
	}
	wslMetadataPath, ok := remoteProjectCacheMetadataPath(dataDirectory, wslCache)
	if !ok {
		t.Fatal("WSL cache metadata path was rejected")
	}
	if got, err := readRemoteProjectCacheMetadata(wslMetadataPath); err != nil || got != wslMetadata {
		t.Fatalf("WSL cache metadata = %#v, %v", got, err)
	}
	configuration.Host = "other.example.test"
	if remoteProjectIdentity(configuration, "/srv/app") == identity {
		t.Fatal("changing the SSH endpoint retained the previous project trust identity")
	}
}

func TestRemoteDraftSnapshotsPersistAtomicallyAndRejectUnsafeEntries(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "remote-cache")
	draft := remoteDraftSnapshot{Path: "src/main.go", Text: "package main\n// unsaved\n", Baseline: strings.Repeat("a", 64), Encoding: "UTF-8", Endings: "LF"}
	if err := writeRemoteDraftSnapshot(cache, draft); err != nil {
		t.Fatalf("write remote draft recovery snapshot: %v", err)
	}
	filename, err := remoteDraftFilename(draft.Path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(remoteDraftDirectory(cache), filename))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("remote draft permissions = %v, %v", info, err)
	}
	recovered, err := readRemoteDraftSnapshots(cache)
	if err != nil || recovered[draft.Path] != draft {
		t.Fatalf("recovered remote draft = %#v, %v", recovered, err)
	}
	if err := removeRemoteDraftSnapshot(cache, draft.Path); err != nil {
		t.Fatalf("remove saved remote draft: %v", err)
	}
	recovered, err = readRemoteDraftSnapshots(cache)
	if err != nil || len(recovered) != 0 {
		t.Fatalf("remote drafts after clean save = %#v, %v", recovered, err)
	}
	for _, unsafe := range []string{"../outside.go", "/tmp/outside.go", "src/../../outside.go"} {
		if err := writeRemoteDraftSnapshot(cache, remoteDraftSnapshot{Path: unsafe, Text: "draft"}); err == nil {
			t.Errorf("accepted unsafe remote draft path %q", unsafe)
		}
	}
}

func TestRemoteDirectoryRefreshMarksRecoveredDraftConflict(t *testing.T) {
	cache := t.TempDir()
	original := []byte("package main\n")
	digest := sha256.Sum256(original)
	baseline := hex.EncodeToString(digest[:])
	draft := remoteDraftSnapshot{Path: "main.go", Text: "package main\n// local draft\n", Baseline: baseline}
	service := &remoteProjectServiceFixture{
		entries: map[string][]remoteserver.DirectoryEntry{".": {{Name: "main.go", Path: "main.go"}}},
		files:   map[string][]byte{"main.go": []byte("package main\n// changed remotely\n")},
	}
	if err := os.WriteFile(filepath.Join(cache, "main.go"), original, 0o600); err != nil {
		t.Fatal(err)
	}
	session := &remoteProjectSession{server: service, cacheRoot: cache,
		baselines: map[string]string{"main.go": baseline}, drafts: map[string]remoteDraftSnapshot{"main.go": draft},
		draftConflicts: make(map[string]bool), protected: map[string]bool{"main.go": true}}
	if err := session.syncDirectory(context.Background(), ".", service.entries["."], session.protected); err != nil {
		t.Fatalf("refresh remote directory with a recovered draft: %v", err)
	}
	if !session.draftConflicts["main.go"] || session.baselines["main.go"] != baseline {
		t.Fatalf("recovered draft conflict = %t, baseline = %q", session.draftConflicts["main.go"], session.baselines["main.go"])
	}
	data, err := os.ReadFile(filepath.Join(cache, "main.go"))
	if err != nil || string(data) != string(original) {
		t.Fatalf("directory refresh replaced the recoverable base: %q, %v", data, err)
	}
}

func TestRemoteSessionBuildsLocalTerminalCommandsForWSLAndContainers(t *testing.T) {
	wsl := &remoteProjectSession{hostKind: remoteDevelopmentWSL, remotePath: "/home/dev/project",
		wslLauncher: "wsl.exe", wslDistro: "Ubuntu-24.04"}
	command, label, ok := wsl.terminalCommand("src/pkg")
	if !ok || label != "WSL: Ubuntu-24.04" || !slices.Equal(command,
		[]string{"wsl.exe", "-d", "Ubuntu-24.04", "--cd", "/home/dev/project/src/pkg"}) {
		t.Fatalf("WSL terminal command = %#v, %q, %t", command, label, ok)
	}
	if _, _, ok := wsl.terminalCommand("../../outside"); ok {
		t.Fatal("WSL terminal accepted a directory outside the project")
	}
	container := &remoteProjectSession{hostKind: remoteDevelopmentDevContainer, remotePath: "/workspaces/project",
		dockerPath: "/usr/bin/docker", container: workspace.RemoteDevContainer{ContainerID: "3f1c2b9a7d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8", User: "node"}}
	command, label, ok = container.terminalCommand("src")
	want := []string{"/usr/bin/docker", "exec", "-it", "-u", "node", "-w", "/workspaces/project/src",
		container.container.ContainerID, "/bin/sh", "-l"}
	if !ok || label != "Dev Container" || !slices.Equal(command, want) {
		t.Fatalf("container terminal command = %#v, %q, %t", command, label, ok)
	}
}

func TestRemoteProjectSaveKeepsLocalDraftOnRemoteFailure(t *testing.T) {
	initial := []byte("package main\n")
	service := &remoteProjectServiceFixture{
		files:    map[string][]byte{"main.go": slices.Clone(initial)},
		entries:  map[string][]remoteserver.DirectoryEntry{".": {{Name: "main.go", Path: "main.go"}}},
		writeErr: errors.New("remote file changed since it was read"),
	}
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "main.go"), initial, 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := workspace.OpenFolder(directory)
	if err != nil {
		t.Fatal(err)
	}
	document, err := root.OpenDocument("main.go")
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(initial)
	session := &remoteProjectSession{server: service, cacheRoot: directory,
		baselines: map[string]string{"main.go": hex.EncodeToString(digest[:])}, trusted: true, trustKnown: true}
	const draft = "package main\n\nfunc draft() {}\n"
	next, err := document.Save(draft)
	if err != nil {
		t.Fatalf("save local remote draft: %v", err)
	}
	_, err = session.saveDocument(context.Background(), next, draft)
	var remoteErr *remoteProjectSaveError
	if !errors.As(err, &remoteErr) {
		t.Fatalf("remote save error = %v, want a local baseline and remote error", err)
	}
	local, readErr := os.ReadFile(filepath.Join(directory, "main.go"))
	if readErr != nil || string(local) != draft {
		t.Fatalf("local draft = %q, %v", local, readErr)
	}
	if !slices.Equal(service.files["main.go"], initial) {
		t.Fatalf("remote file changed after rejected save: %q", service.files["main.go"])
	}
	service.writeErr = nil
	service.files["main.go"] = []byte("package main\n// changed remotely\n")
	if err := session.loadDirectory(context.Background(), ".", session.protected); err != nil {
		t.Fatalf("refresh remote directory with a protected draft: %v", err)
	}
	local, readErr = os.ReadFile(filepath.Join(directory, "main.go"))
	if readErr != nil || string(local) != draft {
		t.Fatalf("remote refresh replaced the local draft: %q, %v", local, readErr)
	}
	if _, err := session.saveDocument(context.Background(), next, draft); err == nil {
		t.Fatal("stale remote baseline accepted a save over an external change")
	}
	local, readErr = os.ReadFile(filepath.Join(directory, "main.go"))
	if readErr != nil || string(local) != draft {
		t.Fatalf("remote conflict discarded the local draft: %q, %v", local, readErr)
	}
}

func TestRemoteWorkbenchRunsGoTasksThroughRemoteSession(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\n")
	service := &remoteProjectServiceFixture{
		entries: map[string][]remoteserver.DirectoryEntry{".": {{Name: "main.go", Path: "main.go"}}},
		files:   map[string][]byte{"main.go": []byte("package main\n")},
	}
	tasks := make(chan workspace.GoTask, 1)
	service.run = func(_ context.Context, task workspace.GoTask, emit func(workspace.GoEvent)) error {
		tasks <- task
		emit(workspace.GoEvent{Action: "output", Stream: workspace.GoStdout, Output: "executed on the remote host\n"})
		return nil
	}
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:project-root-path", uiWait)
	app.Post(func() {
		tree := w.project.Get()
		tree.remote = &remoteProjectSession{server: service, cacheRoot: root, remotePath: "/srv/project",
			baselines: map[string]string{}, tree: tree, ctx: tree.ctx, watches: map[string]context.CancelFunc{},
			trusted: true, trustKnown: true}
		w.startExecution(tree, goRunConfig{Name: "Remote run", Task: workspace.GoTask{Kind: workspace.GoRun, Directory: "."}})
	})
	app.WaitUntil(uiWait, func() bool {
		tree := w.project.Get()
		if tree == nil || len(tree.executions.tabs.Get()) == 0 {
			return false
		}
		return strings.Contains(plainRunOutput(tree.executions.tabs.Get()[0].output.Get()), "executed on the remote host")
	})
	select {
	case task := <-tasks:
		if task.Kind != workspace.GoRun || task.Directory != "." || task.Package != "." {
			t.Fatalf("remote Go task = %#v", task)
		}
	case <-time.After(uiWait):
		t.Fatal("workbench did not dispatch the Go task to its remote session")
	}
}

func TestRemotePortDialogValidatesAndReportsForwardingErrors(t *testing.T) {
	root := t.TempDir()
	var w *workbench
	service := &remoteProjectServiceFixture{forwardPort: func(context.Context, int, int) (workspace.RemotePortForward, error) {
		return nil, errors.New("fixture port forward failed")
	}}
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:project-root-path", uiWait)
	app.Post(func() {
		tree := w.project.Get()
		tree.remote = &remoteProjectSession{server: service, remotePath: "/srv/project", tree: tree,
			ctx: tree.ctx, ports: make(map[int]remotePortHandle), trusted: true, trustKnown: true}
		w.runAction(remoteForwardPortID)
	})
	app.WaitFor("id:remote-ports.dialog", uiWait)
	app.Clear("id:remote-ports.number")
	app.Type("id:remote-ports.number", "invalid")
	app.Press("id:remote-ports.forward")
	app.WaitFor("id:remote-ports.error", uiWait)
	if got := app.Find("id:remote-ports.error").Text; !strings.Contains(got, "1 and 65535") {
		t.Fatalf("invalid remote port message = %q", got)
	}

	app.Clear("id:remote-ports.number")
	app.Type("id:remote-ports.number", "8123")
	app.Press("id:remote-ports.forward")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:remote-ports.error") && strings.Contains(app.Find("id:remote-ports.error").Text, "fixture port forward failed")
	})
}

func TestRemoteDevContainerTrustPrecedesLocalToolStartup(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".devcontainer"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, filepath.Join(".devcontainer", "devcontainer.json"), `{"image":"test"}`)
	emptyPath := t.TempDir()
	t.Setenv("PATH", emptyPath)
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) { w = value })
	app.Post(func() {
		preferences := defaultRemoteDevelopmentPreferences()
		preferences.HostKind, preferences.ProjectPath = remoteDevelopmentDevContainer, root
		w.connectRemoteProjectWithPreferences(preferences)
	})
	app.WaitFor("id:project-trust.dialog", uiWait)
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := app.Find("id:project-trust.path").Text; got != canonical {
		t.Fatalf("trust prompt path = %q, want the local workspace %q", got, canonical)
	}
	app.Press("id:project-trust.accept")
	app.WaitUntil(uiWait, func() bool { return w.folderError.Get() != "" })
	if got := w.folderError.Get(); !strings.Contains(got, "Dev Containers CLI") {
		t.Fatalf("missing CLI error = %q", got)
	}
	if trusted, _ := w.projectTrust.Get().Decision(canonical); !trusted {
		t.Fatal("the accepted local workspace trust was not recorded")
	}
}

func TestRemoteWSLOpensAProjectAfterTrust(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake WSL launcher is a shell script")
	}
	bin := t.TempDir()
	launcher := filepath.Join(bin, "wsl.exe")
	script := `#!/bin/sh
case "$*" in
  *printf*) printf '/home/dev\nLinux x86_64\n'; exit 0 ;;
  *--version*) exit 1 ;;
  *'mkdir -p'*) cat >/dev/null; exit 0 ;;
  *--stdio*) exec "$NATIVEIDEA_REMOTE_PROJECT_HELPER" -test.run '^TestRemoteProjectServiceFixtureProcess$' ;;
esac
echo "unexpected fake WSL command: $*" >&2
exit 9
`
	if err := os.WriteFile(launcher, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("NATIVEIDEA_REMOTE_PROJECT_HELPER", os.Args[0])
	t.Setenv("NATIVEIDEA_REMOTE_PROJECT_HELPER_MODE", "1")
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) { w = value })
	app.Post(func() {
		preferences := defaultRemoteDevelopmentPreferences()
		preferences.HostKind = remoteDevelopmentWSL
		preferences.WSLDistro = "Ubuntu-24.04"
		preferences.ProjectPath = "/workspaces/app"
		w.connectRemoteProjectWithPreferences(preferences)
	})
	app.WaitFor("id:project-trust.accept", uiWait)
	if got := app.Find("id:project-trust.path").Text; !strings.HasPrefix(got, "wsl://Ubuntu-24.04/") {
		t.Fatalf("WSL trust identity = %q", got)
	}
	app.Press("id:project-trust.accept")
	app.WaitUntil(uiWait, func() bool {
		tree := w.project.Get()
		return tree != nil && tree.remote != nil && tree.remote.hostKind == remoteDevelopmentWSL && tree.remote.wslDistro == "Ubuntu-24.04"
	})
	if tree := w.project.Get(); tree.remote.remotePath != "/workspaces/app" || !tree.trusted.Get() {
		t.Fatalf("attached WSL project = %q, trusted=%t", tree.remote.remotePath, tree.trusted.Get())
	}
}

func TestRemoteProjectServiceFixtureProcess(t *testing.T) {
	if os.Getenv("NATIVEIDEA_REMOTE_PROJECT_HELPER_MODE") != "1" {
		return
	}
	reader := bufio.NewReader(os.Stdin)
	for {
		frame, err := remoteserver.ReadFrame(reader)
		if err != nil {
			os.Exit(2)
		}
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.Unmarshal(frame, &request); err != nil {
			os.Exit(3)
		}
		response := map[string]any{"jsonrpc": "2.0", "id": request.ID}
		switch request.Method {
		case "initialize":
			response["result"] = remoteserver.ServerInfo{Version: remoteserver.Version, ProtocolVersion: remoteserver.ProtocolVersion,
				GOOS: "linux", GOARCH: "amd64", Home: "/home/dev"}
		case "open_project":
			response["result"] = remoteserver.ProjectInfo{Path: "/workspaces/app", Name: "app"}
		case "list_directory":
			response["result"] = []remoteserver.DirectoryEntry{}
		case "watch_directory":
			response["error"] = map[string]any{"code": -32800, "message": "fixture watch stopped"}
		case "set_project_trust":
			response["result"] = map[string]bool{"trusted": true}
		case "shutdown":
			response["result"] = map[string]bool{}
			_ = remoteserver.WriteFrame(os.Stdout, response)
			os.Exit(0)
		default:
			response["error"] = map[string]any{"code": -32601, "message": "unknown fixture request"}
		}
		if err := remoteserver.WriteFrame(os.Stdout, response); err != nil {
			os.Exit(4)
		}
	}
}

func TestProjectOpenCancelRunsPendingRemoteCleanup(t *testing.T) {
	var w *workbench
	closed := false
	app := startWelcomeFixture(t, func(value *workbench) { w = value })
	app.Post(func() {
		w.routeProjectOpen("/tmp/remote-workspace", func() {}, func() {}, func() { closed = true })
	})
	app.WaitFor("id:project.open.prompt", uiWait)
	app.Press("id:project.open.cancel")
	app.WaitUntil(uiWait, func() bool { return closed })
}

func TestReopenInContainerActionUsesTheTrustedProject(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".devcontainer"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, filepath.Join(".devcontainer", "devcontainer.json"), `{"image":"test"}`)
	t.Setenv("PATH", t.TempDir())
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:project-root-path", uiWait)
	app.Post(func() {
		if !w.runAction("remote.reopenInContainer") {
			t.Error("Reopen in Container action was not available for the trusted local project")
		}
	})
	app.WaitFor("id:notifications.balloon >> id:notifications.body", uiWait)
	if got := app.Find("id:notifications.balloon >> id:notifications.body").Text; !strings.Contains(got, "Dev Containers CLI") {
		t.Fatalf("container action preflight error = %q", got)
	}
	if app.Exists("id:folder-error") {
		t.Fatalf("unexpected top folder-error banner: %q", app.Find("id:folder-error").Text)
	}
}

func TestRemoteWorkbenchStartsGoLanguageServiceOnRemoteStream(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\n")
	service := &remoteProjectServiceFixture{
		entries: map[string][]remoteserver.DirectoryEntry{".": {{Name: "main.go", Path: "main.go"}}},
		files:   map[string][]byte{"main.go": []byte("package main\n")},
		languageStream: func(context.Context) (io.ReadWriteCloser, error) {
			clientSide, serverSide := net.Pipe()
			jsonrpc2.NewConn(context.Background(), jsonrpc2.NewBufferedStream(serverSide, jsonrpc2.VSCodeObjectCodec{}),
				jsonrpc2.HandlerWithError(func(_ context.Context, _ *jsonrpc2.Conn, request *jsonrpc2.Request) (any, error) {
					if request.Method == "initialize" {
						return map[string]any{"capabilities": map[string]any{"positionEncoding": "utf-16"}}, nil
					}
					return nil, nil
				}))
			return clientSide, nil
		},
	}
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:project-root-path", uiWait)
	started := make(chan *goSession, 1)
	var remote *remoteProjectSession
	app.Post(func() {
		tree := w.project.Get()
		remote = &remoteProjectSession{server: service, remotePath: "/srv/remote/sample",
			watches: make(map[string]context.CancelFunc), protected: make(map[string]bool), ports: make(map[int]remotePortHandle)}
		remote.attach(tree)
		started <- w.startGoSession(tree)
	})
	var goService *goSession
	app.WaitUntil(uiWait, func() bool {
		select {
		case goService = <-started:
			return true
		default:
			return false
		}
	})
	t.Cleanup(func() { remote.close() })
	select {
	case <-goService.ready:
	case <-time.After(uiWait):
		t.Fatal("remote Go language service did not initialize")
	}
	if goService.err != nil {
		t.Fatalf("start remote Go language service: %v", goService.err)
	}
	if got := goService.client.URI("main.go"); got != "file:///srv/remote/sample/main.go" {
		t.Fatalf("remote language service used URI %q", got)
	}
}

func TestRemoteDraftRecoveryRestoresUnsavedBufferAndConflict(t *testing.T) {
	rootPath := t.TempDir()
	writeSearchFixture(t, rootPath, "main.go", "package main\n")
	digest := sha256.Sum256([]byte("package main\n"))
	draft := remoteDraftSnapshot{Path: "main.go", Text: "package main\n// recovered after restart\n",
		Baseline: hex.EncodeToString(digest[:]), Encoding: "UTF-8", Endings: "LF"}
	cacheRoot := t.TempDir()
	if err := writeRemoteDraftSnapshot(cacheRoot, draft); err != nil {
		t.Fatalf("persist remote recovery draft: %v", err)
	}
	recoveredDrafts, err := readRemoteDraftSnapshots(cacheRoot)
	if err != nil || recoveredDrafts[draft.Path] != draft {
		t.Fatalf("read remote recovery draft after restart: %#v, %v", recoveredDrafts, err)
	}
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, rootPath)
	})
	app.WaitFor("id:project-root-path", uiWait)
	remote := &remoteProjectSession{
		server: &remoteProjectServiceFixture{}, remotePath: "/srv/remote/sample", cacheRoot: cacheRoot,
		baselines: map[string]string{}, drafts: recoveredDrafts,
		draftConflicts: map[string]bool{"main.go": true}, watches: make(map[string]context.CancelFunc),
		protected: make(map[string]bool), ports: make(map[int]remotePortHandle),
	}
	t.Cleanup(func() { app.Post(func() { remote.close() }) })
	app.Post(func() {
		project := w.project.Get()
		root := project.root
		w.openEditor(root, "main.go", editorOpening{inEditor: true, onReady: func(*buffer) {
			remote.attach(project)
		}})
	})
	app.WaitFor("id:document-editor >> text:recovered after restart", uiWait)
	app.WaitFor("id:document-dirty", uiWait)
	app.WaitFor("id:document-conflict", uiWait)
}

func TestRemoteDraftWatcherPersistsEditorChanges(t *testing.T) {
	rootPath := t.TempDir()
	initial := "package main\n"
	writeSearchFixture(t, rootPath, "main.go", initial)
	digest := sha256.Sum256([]byte(initial))
	cacheRoot := filepath.Join(t.TempDir(), "remote-cache")
	if err := os.MkdirAll(cacheRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	service := &remoteProjectServiceFixture{
		entries: map[string][]remoteserver.DirectoryEntry{".": {{Name: "main.go", Path: "main.go"}}},
		files:   map[string][]byte{"main.go": []byte(initial)},
	}
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, rootPath)
	})
	app.WaitFor("id:project-root-path", uiWait)
	var remote *remoteProjectSession
	app.Post(func() {
		tree := w.project.Get()
		remote = &remoteProjectSession{server: service, identity: "remote://draft-test", remotePath: "/srv/remote/sample",
			cacheRoot: cacheRoot, baselines: map[string]string{"main.go": hex.EncodeToString(digest[:])},
			drafts: make(map[string]remoteDraftSnapshot), draftConflicts: make(map[string]bool),
			watches: make(map[string]context.CancelFunc), protected: make(map[string]bool), ports: make(map[int]remotePortHandle)}
		w.openEditor(tree.root, "main.go", editorOpening{inEditor: true, onReady: func(*buffer) { remote.attach(tree) }})
	})
	t.Cleanup(func() { app.Post(func() { remote.close() }) })
	app.WaitFor("id:document-editor >> text:package main", uiWait)
	const change = "\n// automatically recovered\n"
	app.Commit("id:document-editor", change)
	app.WaitUntil(3*time.Second, func() bool {
		drafts, err := readRemoteDraftSnapshots(cacheRoot)
		return err == nil && strings.Contains(drafts["main.go"].Text, "// automatically recovered")
	})
}

func TestRemoteProjectDebugUsesPreparedRemoteGoTask(t *testing.T) {
	root := t.TempDir()
	module := "module example.test/remote\n\ngo 1.23\n"
	writeSearchFixture(t, root, "go.mod", module)
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")
	fixture := &remoteProjectServiceFixture{
		entries: map[string][]remoteserver.DirectoryEntry{".": {
			{Name: "go.mod", Path: "go.mod"}, {Name: "main.go", Path: "main.go"},
		}},
		files: map[string][]byte{"go.mod": []byte(module), "main.go": []byte("package main\nfunc main() {}\n")},
		startDebug: func(_ context.Context, task workspace.GoTask) (workspace.RemoteDebugTarget, error) {
			if task.Directory != "." || task.Package != "." {
				return workspace.RemoteDebugTarget{}, errors.New("debug task was not prepared for the remote root")
			}
			return workspace.RemoteDebugTarget{ToolID: "debug-session", Port: 2345}, nil
		},
	}
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:project-root-path", uiWait)
	type attached struct {
		session *remoteProjectSession
		tree    *projectTree
	}
	ready := make(chan attached, 1)
	app.Post(func() {
		tree := w.project.Get()
		session := &remoteProjectSession{server: fixture, remotePath: "/srv/remote/sample",
			watches: make(map[string]context.CancelFunc), protected: make(map[string]bool), ports: make(map[int]remotePortHandle)}
		session.attach(tree)
		ready <- attached{session: session, tree: tree}
	})
	var value attached
	app.WaitUntil(uiWait, func() bool {
		select {
		case value = <-ready:
			return true
		default:
			return false
		}
	})
	t.Cleanup(func() { value.session.close() })
	target, err := value.session.startGoDebug(value.tree.ctx, workspace.GoTask{Kind: workspace.GoRun, Directory: ".", Package: "."})
	if err != nil {
		t.Fatalf("start remote Go debug task: %v", err)
	}
	if target.ToolID != "debug-session" || target.Port != 2345 {
		t.Fatalf("remote debug target = %#v", target)
	}
}

type remoteProjectServiceFixture struct {
	entries        map[string][]remoteserver.DirectoryEntry
	files          map[string][]byte
	writeErr       error
	run            func(context.Context, workspace.GoTask, func(workspace.GoEvent)) error
	forwardPort    func(context.Context, int, int) (workspace.RemotePortForward, error)
	languageStream func(context.Context) (io.ReadWriteCloser, error)
	startDebug     func(context.Context, workspace.GoTask) (workspace.RemoteDebugTarget, error)
	hostResources  func(context.Context) (remoteserver.HostResourceSnapshot, error)
	mu             sync.Mutex
}

func (f *remoteProjectServiceFixture) OpenProject(_ context.Context, projectPath string) (remoteserver.ProjectInfo, error) {
	return remoteserver.ProjectInfo{Path: projectPath, Name: filepath.Base(projectPath)}, nil
}

func (f *remoteProjectServiceFixture) ListDirectory(_ context.Context, directory string) ([]remoteserver.DirectoryEntry, error) {
	entries, ok := f.entries[directory]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return slices.Clone(entries), nil
}

func (f *remoteProjectServiceFixture) WatchDirectory(ctx context.Context, _ string, _ func([]remoteserver.DirectoryEntry)) error {
	<-ctx.Done()
	return ctx.Err()
}

func (f *remoteProjectServiceFixture) ReadFile(_ context.Context, name string) (remoteserver.FileContent, error) {
	data, ok := f.files[name]
	if !ok {
		return remoteserver.FileContent{}, fs.ErrNotExist
	}
	digest := sha256.Sum256(data)
	return remoteserver.FileContent{Path: name, Size: int64(len(data)), SHA256: hex.EncodeToString(digest[:]), Data: slices.Clone(data)}, nil
}

func (f *remoteProjectServiceFixture) SetProjectTrusted(context.Context, bool) error { return nil }

func (f *remoteProjectServiceFixture) WriteFile(_ context.Context, name, expected string, data []byte) (remoteserver.WriteFileResult, error) {
	if f.writeErr != nil {
		return remoteserver.WriteFileResult{}, f.writeErr
	}
	current := sha256.Sum256(f.files[name])
	if hex.EncodeToString(current[:]) != expected {
		return remoteserver.WriteFileResult{}, errors.New("remote file changed since it was read")
	}
	f.files[name] = slices.Clone(data)
	digest := sha256.Sum256(data)
	return remoteserver.WriteFileResult{Path: name, Size: int64(len(data)), SHA256: hex.EncodeToString(digest[:])}, nil
}

func (f *remoteProjectServiceFixture) RunGo(ctx context.Context, task workspace.GoTask, emit func(workspace.GoEvent)) error {
	f.mu.Lock()
	run := f.run
	f.mu.Unlock()
	if run == nil {
		return errors.New("not implemented in fixture")
	}
	return run(ctx, task, emit)
}

func (f *remoteProjectServiceFixture) StartGoLanguageService(ctx context.Context) (io.ReadWriteCloser, error) {
	if f.languageStream != nil {
		return f.languageStream(ctx)
	}
	return nil, errors.New("not implemented in fixture")
}

func (f *remoteProjectServiceFixture) StartGoDebug(ctx context.Context, task workspace.GoTask) (workspace.RemoteDebugTarget, error) {
	if f.startDebug != nil {
		return f.startDebug(ctx, task)
	}
	return workspace.RemoteDebugTarget{}, errors.New("not implemented in fixture")
}

func (f *remoteProjectServiceFixture) StopRemoteTool(context.Context, string) error { return nil }

func (f *remoteProjectServiceFixture) ForwardPort(ctx context.Context, remotePort, localPort int) (workspace.RemotePortForward, error) {
	f.mu.Lock()
	forwardPort := f.forwardPort
	f.mu.Unlock()
	if forwardPort != nil {
		return forwardPort(ctx, remotePort, localPort)
	}
	return nil, errors.New("not implemented in fixture")
}

func (f *remoteProjectServiceFixture) HostResources(ctx context.Context) (remoteserver.HostResourceSnapshot, error) {
	f.mu.Lock()
	fn := f.hostResources
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return remoteserver.HostResourceSnapshot{GOOS: "linux", Hostname: "remote-host"}, nil
}

func (f *remoteProjectServiceFixture) Close() error { return nil }
