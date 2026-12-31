package workspace

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
	"github.com/nativeidea-dev/nativeidea/internal/remoteserver"
	"github.com/nativeidea-dev/nativeidea/internal/remoteserver/bundle"
)

// RemoteGoServer owns one stdio session to the Go workbench service on an SSH host.
// The installed executable is cached on the remote host by application version and
// content hash, while the running process belongs to this connection.
type RemoteGoServer struct {
	mu           sync.Mutex
	writeMu      sync.Mutex
	connection   *SSHConnection
	session      *ssh.Session
	process      *exec.Cmd
	processWait  sync.Once
	processErr   error
	stdin        io.WriteCloser
	stdout       *bufio.Reader
	context      context.Context
	stopOnCancel func() bool
	serverInfo   remoteserver.ServerInfo
	nextID       uint64
	pending      map[uint64]chan remoteResponseResult
	closed       bool
	closing      bool
}

type RemoteDebugTarget struct {
	server    *RemoteGoServer
	ToolID    string
	Port      int
	Program   string
	Directory string
}

type remoteToolStream struct {
	server   *RemoteGoServer
	toolID   string
	ctx      context.Context
	cancel   context.CancelFunc
	readMu   sync.Mutex
	writeMu  sync.Mutex
	buffer   []byte
	eof      bool
	close    sync.Once
	closeErr error
}

type remoteResponseResult struct {
	response remoteRPCResponse
	err      error
}

type remoteRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type remoteRPCError struct {
	code    int
	message string
	target  error
}

func (e *remoteRPCError) Error() string {
	return fmt.Sprintf("remote Go service error %d: %s", e.code, e.message)
}

func (e *remoteRPCError) Unwrap() error {
	return e.target
}

// ConnectRemoteGoServerStream connects to an already-running remote workbench
// service over a framed JSON-RPC stream pair (e.g. an in-process remoteserver.Serve
// connected via io.Pipe) and initializes the session.
func ConnectRemoteGoServerStream(ctx context.Context, stdin io.WriteCloser, stdout io.Reader) (*RemoteGoServer, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	server := &RemoteGoServer{
		stdin:   stdin,
		stdout:  bufio.NewReader(stdout),
		context: ctx,
		nextID:  1,
		pending: make(map[uint64]chan remoteResponseResult),
	}
	go server.readResponses()
	var info remoteserver.ServerInfo
	if err := server.invoke(ctx, "initialize", map[string]string{"clientVersion": remoteserver.Version}, &info); err != nil {
		server.abort()
		return nil, fmt.Errorf("initialize remote Go service: %w", err)
	}
	server.serverInfo = info
	server.stopOnCancel = context.AfterFunc(ctx, server.abort)
	if err := ctx.Err(); err != nil {
		server.abort()
		return nil, err
	}
	return server, nil
}

// ServerInfo returns the version and platform reported by the remote service.
func (s *RemoteGoServer) ServerInfo() remoteserver.ServerInfo {
	if s == nil {
		return remoteserver.ServerInfo{}
	}
	return s.serverInfo
}

// ConnectRemoteGoServer installs the embedded service for the SSH host's
// platform when needed, starts it over an SSH exec channel and validates its
// initialize response.
func ConnectRemoteGoServer(ctx context.Context, profile SSHProfileCredential) (*RemoteGoServer, error) {
	connection, err := ConnectSSH(ctx, profile.Configuration, profile.Secret)
	if err != nil {
		return nil, err
	}
	stopOnCancel := context.AfterFunc(ctx, func() { _ = connection.Close() })
	defer stopOnCancel()
	keepConnection := false
	defer func() {
		if !keepConnection {
			_ = connection.Close()
		}
	}()

	target, err := probeRemoteGoPlatform(ctx, connection)
	if err != nil {
		return nil, err
	}
	binary, err := bundle.Read(target.goos, target.goarch)
	if err != nil {
		return nil, err
	}
	home, err := resolveSSHRemoteRoot(ctx, connection, "~")
	if err != nil {
		return nil, err
	}
	if strings.ContainsAny(home, "\x00\r\n") {
		return nil, errors.New("remote home directory contains an invalid character")
	}
	remoteBinary, err := installRemoteGoServer(ctx, connection, home, target, binary)
	if err != nil {
		return nil, err
	}

	session, err := connection.NewSession()
	if err != nil {
		return nil, err
	}
	stdin, err := session.StdinPipe()
	if err != nil {
		_ = session.Close()
		return nil, err
	}
	stdout, err := session.StdoutPipe()
	if err != nil {
		_ = session.Close()
		return nil, err
	}
	stderr, err := session.StderrPipe()
	if err != nil {
		_ = session.Close()
		return nil, err
	}
	go func() { _, _ = io.Copy(io.Discard, stderr) }()
	if err := session.Start(shellQuote(remoteBinary) + " --stdio"); err != nil {
		_ = session.Close()
		return nil, err
	}

	server := &RemoteGoServer{
		connection: connection,
		session:    session,
		stdin:      stdin,
		stdout:     bufio.NewReader(stdout),
		context:    ctx,
		nextID:     1,
		pending:    make(map[uint64]chan remoteResponseResult),
	}
	go server.readResponses()
	var info remoteserver.ServerInfo
	err = server.invoke(ctx, "initialize", map[string]string{"clientVersion": remoteserver.Version}, &info)
	if err != nil {
		server.abort()
		return nil, fmt.Errorf("initialize remote Go service: %w", err)
	}
	if err := validateRemoteGoServerInfo(info, target); err != nil {
		server.abort()
		return nil, err
	}
	server.serverInfo = info
	server.stopOnCancel = context.AfterFunc(ctx, server.abort)
	stopOnCancel()
	if err := ctx.Err(); err != nil {
		server.abort()
		return nil, err
	}
	keepConnection = true
	return server, nil
}

// StartRemoteGoServerProcess connects to a service that is already installed
// and starts it through a local transport command such as docker exec.
func StartRemoteGoServerProcess(ctx context.Context, command string, args []string, target remoteGoPlatform) (*RemoteGoServer, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := procutil.CommandContext(ctx, command, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("open remote service stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("open remote service stdout: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("open remote service stderr: %w", err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("start remote service transport: %w", err)
	}
	go func() { _, _ = io.Copy(io.Discard, stderr) }()
	server := &RemoteGoServer{stdin: stdin, stdout: bufio.NewReader(stdout), process: cmd,
		context: ctx, nextID: 1, pending: make(map[uint64]chan remoteResponseResult)}
	go server.readResponses()
	var info remoteserver.ServerInfo
	if err := server.invoke(ctx, "initialize", map[string]string{"clientVersion": remoteserver.Version}, &info); err != nil {
		server.abort()
		return nil, fmt.Errorf("initialize remote Go service: %w", err)
	}
	if err := validateRemoteGoServerInfo(info, target); err != nil {
		server.abort()
		return nil, err
	}
	server.serverInfo = info
	server.stopOnCancel = context.AfterFunc(ctx, server.abort)
	if err := ctx.Err(); err != nil {
		server.abort()
		return nil, err
	}
	return server, nil
}

type remoteGoPlatform struct {
	goos   string
	goarch string
}

func probeRemoteGoPlatform(ctx context.Context, connection *SSHConnection) (remoteGoPlatform, error) {
	session, err := connection.NewSession()
	if err != nil {
		return remoteGoPlatform{}, err
	}
	output, err := session.Output("uname -sm")
	_ = session.Close()
	if err != nil {
		if ctx.Err() != nil {
			return remoteGoPlatform{}, ctx.Err()
		}
		return remoteGoPlatform{}, fmt.Errorf("detect remote service platform with uname -sm: %w", err)
	}
	return parseRemoteGoPlatform(string(output))
}

func installRemoteGoServer(ctx context.Context, connection *SSHConnection, home string, target remoteGoPlatform, binary []byte) (string, error) {
	client, err := connection.NewSFTPClient()
	if err != nil {
		return "", err
	}
	defer client.Close()

	buildDigest := sha256.Sum256(binary)
	buildID := hex.EncodeToString(buildDigest[:])
	platformDir := path.Join(home, ".nativeidea", "server", remoteserver.Version, target.goos+"-"+target.goarch)
	buildDir := path.Join(platformDir, buildID)
	for _, directory := range []string{path.Join(home, ".nativeidea"), path.Join(home, ".nativeidea", "server"),
		path.Join(home, ".nativeidea", "server", remoteserver.Version), platformDir, buildDir} {
		if err := ensureRemoteDirectory(client, directory); err != nil {
			return "", err
		}
	}
	remoteBinary := path.Join(buildDir, "nativeidea-server")
	if info, err := client.Lstat(remoteBinary); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return "", fmt.Errorf("remote service path is not a regular file: %s", remoteBinary)
		}
		if info.Size() == int64(len(binary)) {
			if info.Mode().Perm()&0o100 == 0 {
				if err := client.Chmod(remoteBinary, 0o700); err != nil {
					return "", fmt.Errorf("make cached remote Go service executable: %w", err)
				}
			}
			current, err := verifyRemoteGoServerBinary(ctx, connection, remoteBinary)
			if err != nil {
				return "", err
			}
			if current {
				return remoteBinary, nil
			}
		}
		if err := client.Remove(remoteBinary); err != nil {
			return "", fmt.Errorf("replace remote Go service: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("inspect remote Go service: %w", err)
	}

	temporaryID := make([]byte, 12)
	if _, err := rand.Read(temporaryID); err != nil {
		return "", err
	}
	temporaryPath := path.Join(buildDir, ".nativeidea-server-"+hex.EncodeToString(temporaryID)+".tmp")
	remoteFile, err := client.OpenFile(temporaryPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return "", fmt.Errorf("create remote Go service upload: %w", err)
	}
	_, copyErr := io.Copy(remoteFile, &contextReader{ctx: ctx, reader: bytes.NewReader(binary)})
	closeErr := remoteFile.Close()
	if copyErr != nil {
		_ = client.Remove(temporaryPath)
		return "", fmt.Errorf("upload remote Go service: %w", copyErr)
	}
	if closeErr != nil {
		_ = client.Remove(temporaryPath)
		return "", fmt.Errorf("finish remote Go service upload: %w", closeErr)
	}
	if err := client.Chmod(temporaryPath, 0o700); err != nil {
		_ = client.Remove(temporaryPath)
		return "", fmt.Errorf("make remote Go service executable: %w", err)
	}
	if err := client.Rename(temporaryPath, remoteBinary); err != nil {
		_ = client.Remove(temporaryPath)
		if info, statErr := client.Lstat(remoteBinary); statErr == nil && info.Mode().IsRegular() && info.Size() == int64(len(binary)) {
			return remoteBinary, nil
		}
		return "", fmt.Errorf("install remote Go service: %w", err)
	}
	return remoteBinary, nil
}

func verifyRemoteGoServerBinary(ctx context.Context, connection *SSHConnection, remoteBinary string) (bool, error) {
	session, err := connection.NewSession()
	if err != nil {
		return false, err
	}
	output, runErr := session.Output(shellQuote(remoteBinary) + " --version")
	_ = session.Close()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if runErr != nil {
		return false, nil
	}
	expected := fmt.Sprintf("nativeidea-server %s (protocol %d)", remoteserver.Version, remoteserver.ProtocolVersion)
	return strings.TrimSpace(string(output)) == expected, nil
}

func ensureRemoteDirectory(client *sftp.Client, directory string) error {
	info, err := client.Lstat(directory)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("remote service directory is not a real directory: %s", directory)
		}
		if err := client.Chmod(directory, 0o700); err != nil {
			return fmt.Errorf("secure remote service directory %s: %w", directory, err)
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect remote service directory %s: %w", directory, err)
	}
	if err := client.Mkdir(directory); err != nil {
		return fmt.Errorf("create remote service directory %s: %w", directory, err)
	}
	if err := client.Chmod(directory, 0o700); err != nil {
		return fmt.Errorf("secure remote service directory %s: %w", directory, err)
	}
	return nil
}

func validateRemoteGoServerInfo(info remoteserver.ServerInfo, target remoteGoPlatform) error {
	if info.Version != remoteserver.Version {
		return fmt.Errorf("remote Go service version %q does not match application version %q", info.Version, remoteserver.Version)
	}
	if info.ProtocolVersion != remoteserver.ProtocolVersion {
		return fmt.Errorf("remote Go service protocol %d is incompatible with client protocol %d", info.ProtocolVersion, remoteserver.ProtocolVersion)
	}
	if info.GOOS != target.goos || info.GOARCH != target.goarch {
		return fmt.Errorf("remote Go service reports %s/%s after %s/%s was selected", info.GOOS, info.GOARCH, target.goos, target.goarch)
	}
	if !path.IsAbs(info.Home) || strings.ContainsAny(info.Home, "\x00\r\n") {
		return errors.New("remote Go service returned an invalid home directory")
	}
	return nil
}

// OpenProject opens a remote project root for read-only browsing.
func (s *RemoteGoServer) OpenProject(ctx context.Context, projectPath string) (remoteserver.ProjectInfo, error) {
	var result remoteserver.ProjectInfo
	err := s.invoke(ctx, "open_project", map[string]string{"path": projectPath}, &result)
	return result, err
}

// ListDirectory lists regular files and directories under the opened project root.
func (s *RemoteGoServer) ListDirectory(ctx context.Context, relativePath string) ([]remoteserver.DirectoryEntry, error) {
	var result []remoteserver.DirectoryEntry
	err := s.invoke(ctx, "list_directory", map[string]string{"path": relativePath}, &result)
	return result, err
}

// WatchDirectory reports the initial directory contents, then reports each
// later snapshot after the remote service observes a change. Cancel ctx to
// stop the current watch request without closing the service session.
func (s *RemoteGoServer) WatchDirectory(ctx context.Context, relativePath string, onChange func([]remoteserver.DirectoryEntry)) error {
	entries, err := s.ListDirectory(ctx, relativePath)
	if err != nil {
		return err
	}
	if onChange != nil {
		onChange(append([]remoteserver.DirectoryEntry(nil), entries...))
	}
	for {
		params := struct {
			Path         string `json:"path"`
			SnapshotHash string `json:"snapshotHash"`
		}{Path: relativePath, SnapshotHash: remoteserver.DirectorySnapshotHash(entries)}
		var next []remoteserver.DirectoryEntry
		if err := s.invoke(ctx, "watch_directory", params, &next); err != nil {
			return err
		}
		entries = next
		if onChange != nil {
			onChange(append([]remoteserver.DirectoryEntry(nil), entries...))
		}
	}
}

// ReadFile reads a regular remote project file and returns its content hash.
func (s *RemoteGoServer) ReadFile(ctx context.Context, relativePath string) (remoteserver.FileContent, error) {
	var result remoteserver.FileContent
	err := s.invoke(ctx, "read_file", map[string]string{"path": relativePath}, &result)
	return result, err
}

// SetProjectTrusted updates the session's explicit permission to mutate its open project.
func (s *RemoteGoServer) SetProjectTrusted(ctx context.Context, trusted bool) error {
	return s.invoke(ctx, "set_project_trust", map[string]bool{"trusted": trusted}, nil)
}

// WriteFile atomically replaces a remote file after checking the SHA-256 baseline.
// An empty baseline creates a new file only when the target does not exist.
func (s *RemoteGoServer) WriteFile(ctx context.Context, relativePath, expectedSHA256 string, data []byte) (remoteserver.WriteFileResult, error) {
	var result remoteserver.WriteFileResult
	err := s.invoke(ctx, "write_file", struct {
		Path           string `json:"path"`
		ExpectedSHA256 string `json:"expectedSha256"`
		Data           []byte `json:"data"`
	}{Path: relativePath, ExpectedSHA256: expectedSHA256, Data: data}, &result)
	return result, err
}

// RunGo executes a Go run, test or build task on the remote project service.
// The service starts the Go tool with an explicit argument vector after the
// project has been trusted.
func (s *RemoteGoServer) RunGo(ctx context.Context, task GoTask, emit func(GoEvent)) error {
	if task.OutputDirectory != "" {
		return errors.New("remote Go builds with an output directory are not supported")
	}
	var result struct {
		Stdout    string `json:"stdout"`
		Stderr    string `json:"stderr"`
		ExitCode  int    `json:"exitCode"`
		Truncated bool   `json:"truncated"`
	}
	params := struct {
		Kind            int      `json:"kind"`
		Directory       string   `json:"directory"`
		Package         string   `json:"package"`
		Test            string   `json:"test"`
		Arguments       []string `json:"arguments"`
		ToolArguments   []string `json:"toolArguments"`
		Environment     []string `json:"environment"`
		Scope           string   `json:"scope"`
		Rebuild         bool     `json:"rebuild"`
		TestProgramArgs bool     `json:"testProgramArgs"`
	}{
		Kind: int(task.Kind), Directory: task.workingDirectory(), Package: task.Package,
		Test: task.Test, Arguments: task.Arguments, ToolArguments: task.ToolArguments,
		Environment: task.Environment, Scope: task.Scope, Rebuild: task.Rebuild,
		TestProgramArgs: task.TestProgramArgs,
	}
	if err := s.invoke(ctx, "run_go", params, &result); err != nil {
		return err
	}
	args := remoteGoTaskCommand(task)
	emit(GoEvent{Action: "command", Stream: GoSystem, Output: renderTaskCommand(append([]string{"go"}, args...))})
	stdout := goTaskOutput{report: emit, tests: task.Kind == GoTest, encodingName: task.OutputEncoding}
	stderr := goTaskOutput{report: emit, stream: GoStderr, encodingName: task.OutputEncoding}
	_, _ = stdout.Write([]byte(result.Stdout))
	stdout.flush()
	_, _ = stderr.Write([]byte(result.Stderr))
	stderr.flush()
	if result.Truncated {
		emit(GoEvent{Action: "output", Stream: GoSystem, Output: "\n[remote output truncated at 8 MiB per stream]\n"})
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if result.ExitCode != 0 {
		return remoteGoExitError(result.ExitCode)
	}
	return nil
}

// StartGoLanguageService starts gopls on the remote host and exposes its
// standard input and output as one cancellable stream.
func (s *RemoteGoServer) StartGoLanguageService(ctx context.Context) (io.ReadWriteCloser, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var result struct {
		ToolID string `json:"toolID"`
	}
	if err := s.invoke(ctx, "start_gopls", struct{}{}, &result); err != nil {
		return nil, err
	}
	if result.ToolID == "" {
		return nil, errors.New("remote Go service did not return the gopls session ID")
	}
	streamContext, cancel := context.WithCancel(context.Background())
	return &remoteToolStream{server: s, toolID: result.ToolID, ctx: streamContext, cancel: cancel}, nil
}

// StartGoDebug builds and starts a trusted Go debug target on the remote host.
// The returned loopback port must be forwarded before attaching Delve.
func (s *RemoteGoServer) StartGoDebug(ctx context.Context, task GoTask) (RemoteDebugTarget, error) {
	var result struct {
		ToolID    string `json:"toolID"`
		Port      int    `json:"port"`
		Program   string `json:"program"`
		Directory string `json:"directory"`
	}
	params := struct {
		Kind            int      `json:"kind"`
		Directory       string   `json:"directory"`
		Package         string   `json:"package"`
		Test            string   `json:"test"`
		Arguments       []string `json:"arguments"`
		ToolArguments   []string `json:"toolArguments"`
		Environment     []string `json:"environment"`
		TestProgramArgs bool     `json:"testProgramArgs"`
	}{
		Kind: int(task.Kind), Directory: task.workingDirectory(), Package: task.Package,
		Test: task.Test, Arguments: task.Arguments, ToolArguments: task.ToolArguments,
		Environment: task.Environment, TestProgramArgs: task.TestProgramArgs,
	}
	if err := s.invoke(ctx, "start_go_debug", params, &result); err != nil {
		return RemoteDebugTarget{}, err
	}
	if result.ToolID == "" || result.Port < 1 || result.Port > 65535 || result.Program == "" || result.Directory == "" {
		return RemoteDebugTarget{}, errors.New("remote Go service returned an invalid debug target")
	}
	return RemoteDebugTarget{server: s, ToolID: result.ToolID, Port: result.Port,
		Program: result.Program, Directory: result.Directory}, nil
}

// Close stops the remote Delve server and removes its temporary debug binary.
func (d *RemoteDebugTarget) Close() error {
	if d == nil || d.server == nil || d.ToolID == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return d.server.StopRemoteTool(ctx, d.ToolID)
}

func (s *RemoteGoServer) StopRemoteTool(ctx context.Context, id string) error {
	return s.invoke(ctx, "stop_tool", map[string]string{"toolID": id}, nil)
}

func (t *remoteToolStream) Read(destination []byte) (int, error) {
	t.readMu.Lock()
	defer t.readMu.Unlock()
	if len(destination) == 0 {
		return 0, nil
	}
	for len(t.buffer) == 0 {
		if t.eof {
			return 0, io.EOF
		}
		var result struct {
			Data  []byte `json:"data"`
			EOF   bool   `json:"eof"`
			Error string `json:"error"`
		}
		if err := t.server.invoke(t.ctx, "read_tool", map[string]string{"toolID": t.toolID}, &result); err != nil {
			return 0, err
		}
		t.buffer = result.Data
		t.eof = result.EOF
		if result.Error != "" {
			return 0, errors.New(result.Error)
		}
		if len(t.buffer) == 0 && t.eof {
			return 0, io.EOF
		}
	}
	count := copy(destination, t.buffer)
	t.buffer = t.buffer[count:]
	return count, nil
}

func (t *remoteToolStream) Write(source []byte) (int, error) {
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	if t.ctx.Err() != nil {
		return 0, t.ctx.Err()
	}
	written := 0
	for len(source) > 0 {
		count := min(len(source), 64<<10)
		params := struct {
			ToolID     string `json:"toolID"`
			Data       []byte `json:"data"`
			CloseInput bool   `json:"closeInput"`
		}{ToolID: t.toolID, Data: source[:count]}
		if err := t.server.invoke(t.ctx, "write_tool", params, nil); err != nil {
			return written, err
		}
		written += count
		source = source[count:]
	}
	return written, nil
}

func (t *remoteToolStream) Close() error {
	if t == nil {
		return nil
	}
	t.close.Do(func() {
		t.cancel()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		t.closeErr = t.server.StopRemoteTool(ctx, t.toolID)
	})
	return t.closeErr
}

// ForwardPort exposes a remote loopback port through the authenticated SSH
// connection. The returned listener is bound only to local loopback.
func (s *RemoteGoServer) ForwardPort(ctx context.Context, remotePort, localPort int) (RemotePortForward, error) {
	if s == nil {
		return nil, errors.New("remote Go service is closed")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errors.New("remote Go service is closed")
	}
	connection := s.connection
	s.mu.Unlock()
	if connection == nil {
		return nil, errors.New("remote Go service does not use SSH port forwarding")
	}
	return connection.ForwardPort(ctx, remotePort, localPort)
}

type remoteGoExitError int

func (e remoteGoExitError) Error() string {
	return fmt.Sprintf("remote Go task exited with status %d", int(e))
}
func (e remoteGoExitError) ExitStatus() int { return int(e) }

func remoteGoTaskCommand(task GoTask) []string {
	args := []string{"run"}
	switch task.Kind {
	case GoTest:
		args = []string{"test", "-json"}
		if task.Test != "" {
			args = append(args, "-run", task.Test)
		}
	case GoBuild:
		args = []string{"build"}
		if task.Rebuild {
			args = append(args, "-a")
		}
	}
	args = append(args, task.ToolArguments...)
	target := task.Package
	if target == "" {
		if task.Kind != GoRun && task.Scope == "" {
			target = "./..."
		} else {
			target = "."
		}
	}
	if task.Scope == "directory" && target != "." && target != ".." && !filepath.IsAbs(target) && filepath.IsLocal(target) && !strings.HasPrefix(target, "./") {
		target = "./" + filepath.ToSlash(target)
	}
	args = append(args, strings.Split(target, "|")...)
	if task.Kind == GoTest && task.TestProgramArgs && len(task.Arguments) != 0 {
		args = append(args, "-args")
	}
	return append(args, task.Arguments...)
}

// HostResources fetches a lightweight CPU, RAM, disk, process, and container snapshot.
func (s *RemoteGoServer) HostResources(ctx context.Context) (remoteserver.HostResourceSnapshot, error) {
	var snap remoteserver.HostResourceSnapshot
	if err := s.invoke(ctx, "host_metrics", struct{}{}, &snap); err != nil {
		return remoteserver.HostResourceSnapshot{}, err
	}
	return snap, nil
}

// Ping verifies that the remote service is responsive after initialization.
func (s *RemoteGoServer) Ping(ctx context.Context) error {
	var result struct {
		Pong bool `json:"pong"`
	}
	if err := s.invoke(ctx, "ping", struct{}{}, &result); err != nil {
		return err
	}
	if !result.Pong {
		return errors.New("remote Go service returned an invalid ping response")
	}
	return nil
}

func (s *RemoteGoServer) invoke(ctx context.Context, method string, params, result any) error {
	if s == nil {
		return errors.New("remote Go service is closed")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	paramsJSON, err := json.Marshal(params)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("remote Go service is closed")
	}
	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		return err
	}
	id := s.nextID
	s.nextID++
	responseChannel := make(chan remoteResponseResult, 1)
	s.pending[id] = responseChannel
	s.mu.Unlock()
	request := struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      uint64          `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params,omitempty"`
	}{JSONRPC: "2.0", ID: id, Method: method, Params: paramsJSON}
	if err := s.writeMessage(request); err != nil {
		s.removePending(id)
		s.abort()
		return err
	}
	stop := context.AfterFunc(ctx, func() { s.sendCancel(id) })
	select {
	case responseResult := <-responseChannel:
		stop()
		if err := ctx.Err(); err != nil {
			return err
		}
		if responseResult.err != nil {
			return responseResult.err
		}
		response := responseResult.response
		var responseID uint64
		if response.JSONRPC != "2.0" || json.Unmarshal(response.ID, &responseID) != nil || responseID != id {
			return errors.New("remote Go service returned a mismatched JSON-RPC response")
		}
		if response.Error != nil {
			var target error
			if response.Error.Code == remoteserver.ErrorCodeNotExist {
				target = fs.ErrNotExist
			}
			return &remoteRPCError{code: response.Error.Code, message: response.Error.Message, target: target}
		}
		if result != nil {
			if err := json.Unmarshal(response.Result, result); err != nil {
				return fmt.Errorf("decode remote Go service result: %w", err)
			}
		}
		return nil
	case <-ctx.Done():
		stop()
		s.sendCancel(id)
		s.removePending(id)
		return ctx.Err()
	}
}

func (s *RemoteGoServer) writeMessage(message any) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return remoteserver.WriteFrame(s.stdin, message)
}

func (s *RemoteGoServer) sendCancel(id uint64) {
	notification := struct {
		JSONRPC string `json:"jsonrpc"`
		Method  string `json:"method"`
		Params  struct {
			ID uint64 `json:"id"`
		} `json:"params"`
	}{JSONRPC: "2.0", Method: "$/cancelRequest"}
	notification.Params.ID = id
	_ = s.writeMessage(notification)
}

func (s *RemoteGoServer) removePending(id uint64) {
	s.mu.Lock()
	delete(s.pending, id)
	s.mu.Unlock()
}

func (s *RemoteGoServer) readResponses() {
	for {
		body, err := remoteserver.ReadFrame(s.stdout)
		if err != nil {
			s.mu.Lock()
			if s.closing && errors.Is(err, io.EOF) {
				s.closed = true
				s.mu.Unlock()
				return
			}
			s.abortLockedWithError(err)
			s.mu.Unlock()
			return
		}
		var response remoteRPCResponse
		if err := json.Unmarshal(body, &response); err != nil {
			s.mu.Lock()
			s.abortLockedWithError(fmt.Errorf("decode remote Go service response: %w", err))
			s.mu.Unlock()
			return
		}
		var id uint64
		if len(response.ID) == 0 || json.Unmarshal(response.ID, &id) != nil {
			continue
		}
		s.mu.Lock()
		responseChannel := s.pending[id]
		delete(s.pending, id)
		s.mu.Unlock()
		if responseChannel != nil {
			responseChannel <- remoteResponseResult{response: response}
		}
	}
}

func (s *RemoteGoServer) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	if err := s.context.Err(); err != nil {
		s.abortLockedWithError(err)
		s.mu.Unlock()
		return err
	}
	if s.stopOnCancel != nil {
		s.stopOnCancel()
		s.stopOnCancel = nil
	}
	s.closing = true
	s.mu.Unlock()
	shutdownContext, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	err := s.invoke(shutdownContext, "shutdown", nil, nil)
	cancel()
	if err != nil {
		s.abort()
		return err
	}
	_ = s.stdin.Close()
	var waitErr error
	if s.session != nil {
		waitErr = s.session.Wait()
	} else if s.process != nil {
		waitErr = s.waitProcess()
	}
	var connectionErr error
	if s.connection != nil {
		connectionErr = s.connection.Close()
	}
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	if waitErr != nil {
		return waitErr
	}
	return connectionErr
}

func (s *RemoteGoServer) abort() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.abortLockedWithError(errors.New("remote Go service is closed"))
	s.mu.Unlock()
}

func (s *RemoteGoServer) abortLockedWithError(err error) {
	if s.closed {
		return
	}
	s.closed = true
	if s.stopOnCancel != nil {
		s.stopOnCancel()
		s.stopOnCancel = nil
	}
	if s.stdin != nil {
		_ = s.stdin.Close()
	}
	if s.session != nil {
		_ = s.session.Close()
	}
	if s.process != nil && s.process.Process != nil {
		_ = s.process.Process.Kill()
		go func() { _ = s.waitProcess() }()
	}
	if s.connection != nil {
		_ = s.connection.Close()
	}
	for id, responseChannel := range s.pending {
		delete(s.pending, id)
		responseChannel <- remoteResponseResult{err: err}
	}
}

func (s *RemoteGoServer) waitProcess() error {
	s.processWait.Do(func() { s.processErr = s.process.Wait() })
	return s.processErr
}
