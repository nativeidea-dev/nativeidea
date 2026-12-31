package workspace

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/nativeidea-dev/nativeidea/internal/remoteserver"
	"github.com/nativeidea-dev/nativeidea/internal/remoteserver/bundle"
)

func TestConnectRemoteGoServerUploadsInitializesAndCachesExecutable(t *testing.T) {
	skipNonPOSIXRemoteHostTests(t)
	server := startRemoteGoServerTestHost(t)
	profile := trustRemoteGoServerTestHost(t, server)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	remote, err := ConnectRemoteGoServer(ctx, profile)
	if err != nil {
		t.Fatalf("connect remote Go service: %v", err)
	}
	info := remote.ServerInfo()
	if info.Version != remoteserver.Version || info.ProtocolVersion != remoteserver.ProtocolVersion || info.Home != server.home {
		t.Fatalf("remote service info = %#v", info)
	}
	if err := remote.Ping(ctx); err != nil {
		t.Fatalf("ping remote Go service: %v", err)
	}
	projectRoot := t.TempDir()
	canonicalProjectRoot, err := filepath.EvalSymlinks(projectRoot)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectRoot, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(projectRoot, "internal"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectRoot, "internal", "lib.go"), []byte("package internal\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	project, err := remote.OpenProject(ctx, projectRoot)
	if err != nil || project.Path != canonicalProjectRoot {
		t.Fatalf("open remote project = %#v, %v (want path %q)", project, err, canonicalProjectRoot)
	}
	entries, err := remote.ListDirectory(ctx, ".")
	if err != nil || len(entries) != 2 || entries[0].Name != "internal" || entries[1].Name != "main.go" {
		t.Fatalf("remote project entries = %#v, %v", entries, err)
	}
	content, err := remote.ReadFile(ctx, "main.go")
	if err != nil || string(content.Data) != "package main\n" || content.SHA256 == "" {
		t.Fatalf("read remote project file = %#v, %v", content, err)
	}
	if _, err := remote.ReadFile(ctx, "../outside.go"); err == nil || !strings.Contains(err.Error(), "escapes") {
		t.Fatalf("remote project path traversal error = %v", err)
	}
	if _, err := remote.WriteFile(ctx, "main.go", content.SHA256, []byte("untrusted edit\n")); err == nil || !strings.Contains(err.Error(), "requires project trust") {
		t.Fatalf("untrusted remote write error = %v", err)
	}
	if err := remote.SetProjectTrusted(ctx, true); err != nil {
		t.Fatalf("trust remote test project: %v", err)
	}
	updated := []byte("package main\n\nfunc main() {}\n")
	writeResult, err := remote.WriteFile(ctx, "main.go", content.SHA256, updated)
	if err != nil || writeResult.Size != int64(len(updated)) || writeResult.SHA256 == content.SHA256 {
		t.Fatalf("write remote project file = %#v, %v", writeResult, err)
	}
	updatedContent, err := remote.ReadFile(ctx, "main.go")
	if err != nil || string(updatedContent.Data) != string(updated) || updatedContent.SHA256 != writeResult.SHA256 {
		t.Fatalf("read updated remote file = %#v, %v", updatedContent, err)
	}
	if err := remote.SetProjectTrusted(ctx, false); err != nil {
		t.Fatalf("revoke remote test project trust: %v", err)
	}
	if err := remote.Close(); err != nil {
		t.Fatalf("close remote Go service: %v", err)
	}

	installed := filepath.Join(server.home, ".nativeidea", "server", remoteserver.Version, info.GOOS+"-"+info.GOARCH)
	builds, err := os.ReadDir(installed)
	if err != nil || len(builds) != 1 || !builds[0].IsDir() {
		t.Fatalf("installed service builds = %#v, %v", builds, err)
	}
	binary := filepath.Join(installed, builds[0].Name(), "nativeidea-server")
	fileInfo, err := os.Stat(binary)
	if err != nil || fileInfo.Mode().Perm()&0o100 == 0 {
		t.Fatalf("installed service executable info = %#v, %v", fileInfo, err)
	}
	temporaryFiles, err := filepath.Glob(filepath.Join(installed, builds[0].Name(), ".nativeidea-server-*.tmp"))
	if err != nil || len(temporaryFiles) != 0 {
		t.Fatalf("staged service files remain = %#v, %v", temporaryFiles, err)
	}
	if server.activeProcesses.Load() != 0 {
		t.Fatalf("remote service process count = %d after Close", server.activeProcesses.Load())
	}

	corrupt := bytes.Repeat([]byte{0}, int(fileInfo.Size()))
	if err := os.WriteFile(binary, corrupt, 0o700); err != nil {
		t.Fatalf("corrupt cached test executable: %v", err)
	}
	second, err := ConnectRemoteGoServer(ctx, profile)
	if err != nil {
		t.Fatalf("replace invalid cached remote service: %v", err)
	}
	if err := second.Close(); err != nil {
		t.Fatalf("close replacement remote service: %v", err)
	}
	want, err := bundle.Read(info.GOOS, info.GOARCH)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(binary)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("cached remote service was not restored after corruption: %v", err)
	}
}

func TestStartRemoteGoServerProcess(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	server, err := StartRemoteGoServerProcess(ctx, "go", []string{"run", "../../cmd/nativeidea-server", "--stdio"},
		remoteGoPlatform{goos: runtime.GOOS, goarch: runtime.GOARCH})
	if err != nil {
		t.Fatalf("start remote service over a process stream: %v", err)
	}
	if err := server.Ping(ctx); err != nil {
		t.Fatalf("ping process-backed remote service: %v", err)
	}
	if err := server.Close(); err != nil {
		t.Fatalf("shut down process-backed remote service: %v", err)
	}
}

func TestConnectRemoteDevContainerWithCommandFixtures(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake runtime commands are shell scripts")
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".devcontainer"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".devcontainer", "devcontainer.json"), []byte(`{"image":"test"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cliPath := filepath.Join(t.TempDir(), "devcontainer")
	cliScript := "#!/bin/sh\n[ \"$1\" = up ] || exit 2\n[ \"$2\" = --workspace-folder ] || exit 3\nprintf '%s\\n' '{\"outcome\":\"success\",\"containerId\":\"3f1c2b9a7d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8\",\"remoteUser\":\"node\",\"remoteWorkspaceFolder\":\"/workspaces/app\"}'\n"
	if err := os.WriteFile(cliPath, []byte(cliScript), 0o700); err != nil {
		t.Fatal(err)
	}
	dockerPath := filepath.Join(t.TempDir(), "docker")
	dockerScript := `#!/bin/sh
if [ "$1" = context ]; then
  printf 'unix:///tmp/nativeidea-docker.sock\n'
  exit 0
fi
if [ "$1" = exec ]; then
  case "$*" in
    *printf*) printf '/home/node\nLinux x86_64\n'; exit 0 ;;
    *--version*) exit 1 ;;
    *'set -eu;'*) cat >/dev/null; exit 0 ;;
    *--stdio*) exec "$NATIVEIDEA_REMOTE_TEST_EXE" -test.run '^TestRemoteGoServerProcessHelper$' ;;
  esac
fi
printf 'unexpected fake docker command: %s\n' "$*" >&2
exit 9
`
	if err := os.WriteFile(dockerPath, []byte(dockerScript), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DOCKER_HOST", "")
	t.Setenv("NATIVEIDEA_REMOTE_TEST_EXE", os.Args[0])
	t.Setenv("NATIVEIDEA_REMOTE_SERVER_HELPER", "1")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	container, err := ConnectRemoteDevContainer(ctx, cliPath, dockerPath, root, "")
	if err != nil {
		t.Fatalf("start fake dev container: %v", err)
	}
	if container.ProjectPath() != "/workspaces/app" || container.ServerInfo().GOOS != "linux" || container.ServerInfo().GOARCH != "amd64" {
		t.Fatalf("connected container = %#v, server = %#v", container.container, container.ServerInfo())
	}
	project, err := container.OpenProject(ctx, container.ProjectPath())
	if err != nil || project.Path != "/workspaces/app" {
		t.Fatalf("open container project = %#v, %v", project, err)
	}
	if err := container.SetProjectTrusted(ctx, true); err != nil {
		t.Fatalf("trust container project: %v", err)
	}
	if err := container.Ping(ctx); err != nil {
		t.Fatalf("ping container service: %v", err)
	}
	if err := container.Close(); err != nil {
		t.Fatalf("close fake dev container service: %v", err)
	}
}

func TestRemoteGoServerProcessHelper(t *testing.T) {
	if os.Getenv("NATIVEIDEA_REMOTE_SERVER_HELPER") != "1" {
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
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(frame, &request); err != nil {
			os.Exit(3)
		}
		var result any
		switch request.Method {
		case "initialize":
			result = remoteserver.ServerInfo{Version: remoteserver.Version, ProtocolVersion: remoteserver.ProtocolVersion,
				GOOS: "linux", GOARCH: "amd64", Home: "/home/node"}
		case "ping":
			result = map[string]bool{"pong": true}
		case "open_project":
			result = remoteserver.ProjectInfo{Path: "/workspaces/app", Name: "app"}
		case "set_project_trust":
			result = map[string]bool{"trusted": true}
		case "shutdown":
			_ = remoteserver.WriteFrame(os.Stdout, map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": map[string]bool{}})
			os.Exit(0)
		default:
			_ = remoteserver.WriteFrame(os.Stdout, map[string]any{"jsonrpc": "2.0", "id": request.ID,
				"error": map[string]any{"code": -32601, "message": "unknown request"}})
			continue
		}
		if err := remoteserver.WriteFrame(os.Stdout, map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result}); err != nil {
			os.Exit(4)
		}
	}
}

func TestRemoteGoServerWatchesDirectoryAndCancelsOneRequest(t *testing.T) {
	skipNonPOSIXRemoteHostTests(t)
	server := startRemoteGoServerTestHost(t)
	profile := trustRemoteGoServerTestHost(t, server)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	remote, err := ConnectRemoteGoServer(ctx, profile)
	if err != nil {
		t.Fatalf("connect remote Go service: %v", err)
	}
	defer remote.Close()
	projectRoot := t.TempDir()
	if _, err := remote.OpenProject(ctx, projectRoot); err != nil {
		t.Fatalf("open remote test project: %v", err)
	}
	watchContext, cancelWatch := context.WithCancel(ctx)
	updates := make(chan []remoteserver.DirectoryEntry, 4)
	watchDone := make(chan error, 1)
	go func() {
		watchDone <- remote.WatchDirectory(watchContext, ".", func(entries []remoteserver.DirectoryEntry) {
			updates <- entries
		})
	}()
	select {
	case entries := <-updates:
		if len(entries) != 0 {
			t.Fatalf("initial remote directory = %#v, want empty", entries)
		}
	case err := <-watchDone:
		t.Fatalf("remote watcher returned before its initial directory: %v", err)
	case <-ctx.Done():
		t.Fatal("remote watcher did not report its initial directory")
	}
	if err := remote.Ping(ctx); err != nil {
		t.Fatalf("ping while directory watch is pending: %v", err)
	}
	if err := os.WriteFile(filepath.Join(projectRoot, "created.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case entries := <-updates:
		if len(entries) != 1 || entries[0].Name != "created.go" || entries[0].IsDir {
			t.Fatalf("updated remote directory = %#v", entries)
		}
	case <-ctx.Done():
		t.Fatal("remote watcher did not report the new file")
	}
	cancelWatch()
	select {
	case err := <-watchDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled remote watch error = %v, want context canceled", err)
		}
	case <-ctx.Done():
		t.Fatal("cancelled remote watch did not stop")
	}
	if err := remote.Ping(ctx); err != nil {
		t.Fatalf("ping after cancelling directory watch: %v", err)
	}
}

func TestRemoteGoServerRunsTestAndBuildTasks(t *testing.T) {
	skipNonPOSIXRemoteHostTests(t)
	server := startRemoteGoServerTestHost(t)
	profile := trustRemoteGoServerTestHost(t, server)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	remote, err := ConnectRemoteGoServer(ctx, profile)
	if err != nil {
		t.Fatalf("connect remote Go service: %v", err)
	}
	defer remote.Close()
	projectRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectRoot, "go.mod"), []byte("module example.test/remote\n\ngo 1.25\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectRoot, "main.go"), []byte("package main\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectRoot, "main_test.go"), []byte("package main\nimport \"testing\"\nfunc TestRemote(t *testing.T) {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := remote.OpenProject(ctx, projectRoot); err != nil {
		t.Fatalf("open remote Go task project: %v", err)
	}
	if err := remote.RunGo(ctx, GoTask{Kind: GoBuild, Directory: ".", Package: "."}, func(GoEvent) {}); err == nil || !strings.Contains(err.Error(), "requires project trust") {
		t.Fatalf("untrusted remote Go task error = %v", err)
	}
	if err := remote.SetProjectTrusted(ctx, true); err != nil {
		t.Fatalf("trust remote Go task project: %v", err)
	}
	var events []GoEvent
	if err := remote.RunGo(ctx, GoTask{Kind: GoTest, Directory: ".", Package: "."}, func(event GoEvent) {
		events = append(events, event)
	}); err != nil {
		t.Fatalf("run remote Go test: %v", err)
	}
	if !slices.ContainsFunc(events, func(event GoEvent) bool { return event.Action == "pass" && event.Test == "TestRemote" }) {
		t.Fatalf("remote test events do not contain TestRemote pass: %#v", events)
	}
	if err := remote.RunGo(ctx, GoTask{Kind: GoBuild, Directory: ".", Package: "."}, func(event GoEvent) {
		events = append(events, event)
	}); err != nil {
		t.Fatalf("run remote Go build: %v", err)
	}
}

func TestRemoteGoServerCancelsGoTaskWithoutClosingSession(t *testing.T) {
	skipNonPOSIXRemoteHostTests(t)
	server := startRemoteGoServerTestHost(t)
	profile := trustRemoteGoServerTestHost(t, server)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	remote, err := ConnectRemoteGoServer(ctx, profile)
	if err != nil {
		t.Fatalf("connect remote Go service: %v", err)
	}
	defer remote.Close()
	projectRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectRoot, "go.mod"), []byte("module example.test/remote\n\ngo 1.25\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	program := "package main\nimport \"time\"\nfunc main() { time.Sleep(30 * time.Second) }\n"
	if err := os.WriteFile(filepath.Join(projectRoot, "main.go"), []byte(program), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := remote.OpenProject(ctx, projectRoot); err != nil {
		t.Fatalf("open remote Go task project: %v", err)
	}
	if err := remote.SetProjectTrusted(ctx, true); err != nil {
		t.Fatalf("trust remote Go task project: %v", err)
	}
	taskContext, cancelTask := context.WithCancel(ctx)
	taskDone := make(chan error, 1)
	go func() {
		taskDone <- remote.RunGo(taskContext, GoTask{Kind: GoRun, Directory: ".", Package: "."}, func(GoEvent) {})
	}()
	time.Sleep(500 * time.Millisecond)
	cancelTask()
	select {
	case err := <-taskDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled remote Go task error = %v, want context canceled", err)
		}
	case <-ctx.Done():
		t.Fatal("cancelled remote Go task did not stop")
	}
	if err := remote.Ping(ctx); err != nil {
		t.Fatalf("ping after cancelling Go task: %v", err)
	}
}

func TestCancelRemoteGoServerConnectionStopsService(t *testing.T) {
	skipNonPOSIXRemoteHostTests(t)
	server := startRemoteGoServerTestHost(t)
	profile := trustRemoteGoServerTestHost(t, server)
	baseContext, cancelBase := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancelBase()
	ctx, cancelRemote := context.WithCancel(baseContext)

	remote, err := ConnectRemoteGoServer(ctx, profile)
	if err != nil {
		t.Fatalf("connect remote Go service: %v", err)
	}
	cancelRemote()
	deadline := time.Now().Add(3 * time.Second)
	for server.activeProcesses.Load() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if server.activeProcesses.Load() != 0 {
		t.Fatal("cancel did not stop the remote service process")
	}
	if err := remote.Ping(baseContext); err == nil {
		t.Fatal("canceled remote connection still accepted a request")
	}
}

func TestCancelRemoteGoServerUploadRemovesStagingFile(t *testing.T) {
	skipNonPOSIXRemoteHostTests(t)
	server := startRemoteGoServerTestHost(t)
	profile := trustRemoteGoServerTestHost(t, server)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	connection, err := ConnectSSH(ctx, profile.Configuration, profile.Secret)
	if err != nil {
		t.Fatalf("connect to SSH test host: %v", err)
	}
	defer connection.Close()

	uploadContext, cancelUpload := context.WithCancel(ctx)
	cancelUpload()
	_, err = installRemoteGoServer(uploadContext, connection, server.home,
		remoteGoPlatform{goos: "darwin", goarch: "arm64"}, []byte("sidecar fixture"))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled upload error = %v, want context canceled", err)
	}
	staged, err := filepath.Glob(filepath.Join(server.home, ".nativeidea", "server", remoteserver.Version,
		"darwin-arm64", "*", ".nativeidea-server-*.tmp"))
	if err != nil || len(staged) != 0 {
		t.Fatalf("staging files remain after canceled upload = %#v, %v", staged, err)
	}
}

func TestEmbeddedRemoteServerBinariesCoverSupportedPlatforms(t *testing.T) {
	targets := bundle.Targets()
	if len(targets) != 4 {
		t.Fatalf("embedded remote platform count = %d, want 4", len(targets))
	}
	for _, target := range targets {
		binary, err := bundle.Read(target.GOOS, target.GOARCH)
		if err != nil || len(binary) < 1<<20 {
			t.Fatalf("embedded binary for %s/%s has size %d: %v", target.GOOS, target.GOARCH, len(binary), err)
		}
	}
}

func trustRemoteGoServerTestHost(t *testing.T, server *remoteGoServerTestHost) SSHProfileCredential {
	t.Helper()
	skipNonPOSIXRemoteHostTests(t)
	t.Setenv("HOME", t.TempDir())
	configuration := SSHConfiguration{
		ID: "remote-test", Host: server.host(), Port: server.port(), User: "dev", Auth: SSHAuthenticationPassword,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := SSHTestConnection(ctx, configuration, "correct password")
	var hostKeyError *SSHConnectionError
	if !errors.As(err, &hostKeyError) || !hostKeyError.Trustable {
		t.Fatalf("initial SSH error = %v, want host-key confirmation", err)
	}
	if _, err := SSHTrustHostAndRetry(ctx, configuration, "correct password", hostKeyError.Fingerprint); err != nil {
		t.Fatalf("trust test host: %v", err)
	}
	return SSHProfileCredential{Configuration: configuration, Secret: "correct password"}
}

type remoteGoServerTestHost struct {
	listener        net.Listener
	key             ssh.Signer
	home            string
	activeProcesses atomic.Int32
}

func startRemoteGoServerTestHost(t *testing.T) *remoteGoServerTestHost {
	t.Helper()
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(privateKey)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &remoteGoServerTestHost{listener: listener, key: signer, home: t.TempDir()}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			go server.handle(connection)
		}
	}()
	return server
}

func (s *remoteGoServerTestHost) handle(connection net.Conn) {
	defer connection.Close()
	configuration := &ssh.ServerConfig{
		PasswordCallback: func(metadata ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			if metadata.User() != "dev" || string(password) != "correct password" {
				return nil, errors.New("authentication failed")
			}
			return nil, nil
		},
	}
	configuration.AddHostKey(s.key)
	serverConnection, channels, requests, err := ssh.NewServerConn(connection, configuration)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(requests)
	defer serverConnection.Close()
	for channel := range channels {
		if channel.ChannelType() != "session" {
			_ = channel.Reject(ssh.UnknownChannelType, "test server")
			continue
		}
		stream, channelRequests, err := channel.Accept()
		if err != nil {
			continue
		}
		go s.handleSession(stream, channelRequests)
	}
}

func (s *remoteGoServerTestHost) handleSession(stream ssh.Channel, requests <-chan *ssh.Request) {
	defer stream.Close()
	for request := range requests {
		switch request.Type {
		case "subsystem":
			var subsystem struct{ Name string }
			if err := ssh.Unmarshal(request.Payload, &subsystem); err != nil || subsystem.Name != "sftp" {
				_ = request.Reply(false, nil)
				return
			}
			if err := request.Reply(true, nil); err != nil {
				return
			}
			sftpServer, err := sftp.NewServer(stream, sftp.WithServerWorkingDirectory(s.home))
			if err != nil {
				return
			}
			_ = sftpServer.Serve()
			_ = sftpServer.Close()
			return
		case "exec":
			var command struct{ Command string }
			if err := ssh.Unmarshal(request.Payload, &command); err != nil {
				_ = request.Reply(false, nil)
				return
			}
			if err := request.Reply(true, nil); err != nil {
				return
			}
			_ = s.runCommand(stream, command.Command)
			return
		}
		_ = request.Reply(false, nil)
	}
}

func (s *remoteGoServerTestHost) runCommand(stream ssh.Channel, command string) error {
	process := exec.Command("/bin/sh", "-c", command)
	process.Dir = s.home
	process.Stdin = stream
	process.Stdout = stream
	process.Stderr = stream
	process.Env = replaceRemoteGoTestEnvironment(os.Environ(), "HOME", s.home)
	if err := process.Start(); err != nil {
		return err
	}
	s.activeProcesses.Add(1)
	defer s.activeProcesses.Add(-1)
	err := process.Wait()
	status := uint32(0)
	if err != nil {
		var exitError *exec.ExitError
		if errors.As(err, &exitError) {
			status = uint32(exitError.ExitCode())
		} else {
			status = 1
		}
	}
	_, sendErr := stream.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
	if sendErr != nil {
		return sendErr
	}
	return err
}

func replaceRemoteGoTestEnvironment(environment []string, name, value string) []string {
	result := make([]string, 0, len(environment)+1)
	prefix := name + "="
	for _, item := range environment {
		if !strings.HasPrefix(item, prefix) {
			result = append(result, item)
		}
	}
	return append(result, prefix+value)
}

func skipNonPOSIXRemoteHostTests(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("remote SSH integration test requires a POSIX host")
	}
}

func (s *remoteGoServerTestHost) host() string {
	host, _, _ := net.SplitHostPort(s.listener.Addr().String())
	return host
}

func (s *remoteGoServerTestHost) port() int {
	_, port, _ := net.SplitHostPort(s.listener.Addr().String())
	value, _ := strconv.Atoi(port)
	return value
}

func TestRemoteGoServerInfoRejectsMismatchedVersionAndPlatform(t *testing.T) {
	target := remoteGoPlatform{goos: "linux", goarch: "arm64"}
	valid := remoteserver.ServerInfo{Version: remoteserver.Version, ProtocolVersion: remoteserver.ProtocolVersion,
		GOOS: target.goos, GOARCH: target.goarch, Home: "/home/dev"}
	if err := validateRemoteGoServerInfo(valid, target); err != nil {
		t.Fatalf("valid server info rejected: %v", err)
	}
	valid.Version = "0.0.1"
	if err := validateRemoteGoServerInfo(valid, target); err == nil || !strings.Contains(err.Error(), "version") {
		t.Fatalf("mismatched version error = %v", err)
	}
	valid.Version = remoteserver.Version
	valid.GOARCH = "amd64"
	if err := validateRemoteGoServerInfo(valid, target); err == nil || !strings.Contains(err.Error(), "reports") {
		t.Fatalf("mismatched platform error = %v", err)
	}
}

func TestRemoteServerStreamPreservesErrNotExistOverRPC(t *testing.T) {
	projectRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectRoot, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	clientToServerR, clientToServerW := io.Pipe()
	serverToClientR, serverToClientW := io.Pipe()
	serveDone := make(chan error, 1)
	go func() {
		defer serverToClientW.Close()
		serveDone <- remoteserver.Serve(clientToServerR, serverToClientW)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	server, err := ConnectRemoteGoServerStream(ctx, clientToServerW, serverToClientR)
	if err != nil {
		t.Fatalf("connect in-process remote stream: %v", err)
	}
	defer func() {
		_ = server.Close()
		_ = clientToServerR.Close()
		_ = serverToClientR.Close()
		<-serveDone
	}()

	if _, err := server.OpenProject(ctx, projectRoot); err != nil {
		t.Fatalf("open remote project: %v", err)
	}
	if _, err := server.ListDirectory(ctx, "target"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ListDirectory(missing) error = %v, want errors.Is(_, fs.ErrNotExist)", err)
	}
	if _, err := server.ReadFile(ctx, "target/App.class"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ReadFile(missing) error = %v, want errors.Is(_, fs.ErrNotExist)", err)
	}
	if _, err := server.ListDirectory(ctx, "main.go"); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ListDirectory(file) error = %v, want non-NotExist error", err)
	}
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		noPerm := filepath.Join(projectRoot, "noperm")
		if err := os.Mkdir(noPerm, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(noPerm, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(noPerm, 0o700) })
		if _, err := server.ListDirectory(ctx, "noperm"); err == nil || errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("ListDirectory(noperm) error = %v, want non-NotExist permission error", err)
		}
	}
}

func TestEmbeddedRemoteServerBinaryReturnsErrNotExistForDeletedDir(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("embedded remote server binaries target darwin and linux")
	}
	binary, err := bundle.Read(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Fatalf("read embedded remote server binary for %s/%s: %v", runtime.GOOS, runtime.GOARCH, err)
	}
	binPath := filepath.Join(t.TempDir(), "nativeidea-server")
	if err := os.WriteFile(binPath, binary, 0o700); err != nil {
		t.Fatalf("extract embedded remote server binary: %v", err)
	}
	projectRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectRoot, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	targetClasses := filepath.Join(projectRoot, "target", "classes")
	if err := os.MkdirAll(targetClasses, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(targetClasses, "App.class"), []byte("compiled"), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	server, err := StartRemoteGoServerProcess(ctx, binPath, []string{"--stdio"}, remoteGoPlatform{goos: runtime.GOOS, goarch: runtime.GOARCH})
	if err != nil {
		t.Fatalf("start extracted embedded remote server binary: %v", err)
	}
	defer server.Close()
	if _, err := server.OpenProject(ctx, projectRoot); err != nil {
		t.Fatalf("open remote project on embedded binary: %v", err)
	}
	if err := os.RemoveAll(filepath.Join(projectRoot, "target")); err != nil {
		t.Fatal(err)
	}
	if _, err := server.ListDirectory(ctx, "target"); !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), "-32004") {
		t.Fatalf("embedded binary ListDirectory(deleted target) = %v, want fs.ErrNotExist with code -32004", err)
	}
	if err := server.WatchDirectory(ctx, "target", nil); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("embedded binary WatchDirectory(deleted target) = %v, want fs.ErrNotExist", err)
	}
	if _, err := server.ReadFile(ctx, "target/classes/App.class"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("embedded binary ReadFile(deleted file) = %v, want fs.ErrNotExist", err)
	}
	if _, err := server.ListDirectory(ctx, "main.go"); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("embedded binary ListDirectory(regular file) = %v, want non-NotExist error", err)
	}
}
