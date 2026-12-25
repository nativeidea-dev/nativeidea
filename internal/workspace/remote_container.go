package workspace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
	"github.com/nativeidea-dev/nativeidea/internal/remoteserver"
	"github.com/nativeidea-dev/nativeidea/internal/remoteserver/bundle"
)

const devContainerStartupTimeout = 30 * time.Minute

// RemoteDevContainerSession owns the process connection to a started
// container and creates loopback forwards through docker exec.
type RemoteDevContainerSession struct {
	*RemoteGoServer
	container  RemoteDevContainer
	dockerPath string
	serverPath string
}

// ProjectPath returns the workspace directory inside the container.
func (s *RemoteDevContainerSession) ProjectPath() string {
	if s == nil {
		return ""
	}
	return s.container.ProjectPath
}

// ContainerInfo returns the validated remote container target.
func (s *RemoteDevContainerSession) ContainerInfo() RemoteDevContainer {
	if s == nil {
		return RemoteDevContainer{}
	}
	return s.container
}

// RemoteDevContainer describes the container and project path reported by the
// Dev Containers CLI after it has started a workspace.
type RemoteDevContainer struct {
	ContainerID string
	User        string
	ProjectPath string
}

type remoteDevContainerResult struct {
	Outcome               string `json:"outcome"`
	ContainerID           string `json:"containerId"`
	RemoteUser            string `json:"remoteUser"`
	RemoteWorkspaceFolder string `json:"remoteWorkspaceFolder"`
	Message               string `json:"message"`
	Description           string `json:"description"`
}

// ParseRemoteDevContainerUp reads the final JSON result printed by
// `devcontainer up`. Progress output may precede it on stdout.
func ParseRemoteDevContainerUp(output string) (RemoteDevContainer, error) {
	line := ""
	for _, candidate := range strings.Split(output, "\n") {
		candidate = strings.TrimSpace(candidate)
		if strings.HasPrefix(candidate, "{") {
			line = candidate
		}
	}
	if line == "" {
		return RemoteDevContainer{}, errors.New("devcontainer up did not report a result")
	}
	var result remoteDevContainerResult
	if err := json.Unmarshal([]byte(line), &result); err != nil {
		return RemoteDevContainer{}, fmt.Errorf("decode devcontainer up result: %w", err)
	}
	if result.Outcome != "success" {
		message := strings.TrimSpace(result.Message)
		if description := strings.TrimSpace(result.Description); description != "" {
			if message != "" {
				message += ": "
			}
			message += description
		}
		if message == "" {
			message = "the CLI reported an unsuccessful result"
		}
		return RemoteDevContainer{}, fmt.Errorf("devcontainer up failed: %s", message)
	}
	if !validContainerID(result.ContainerID) || !validRemoteContainerUser(result.RemoteUser) ||
		!path.IsAbs(result.RemoteWorkspaceFolder) || strings.ContainsAny(result.RemoteWorkspaceFolder, "\x00\r\n") {
		return RemoteDevContainer{}, errors.New("devcontainer up reported an unexpected container, user or project path")
	}
	return RemoteDevContainer{ContainerID: result.ContainerID, User: result.RemoteUser, ProjectPath: result.RemoteWorkspaceFolder}, nil
}

func validContainerID(value string) bool {
	if len(value) < 12 || len(value) > 64 {
		return false
	}
	for _, b := range []byte(value) {
		if !(b >= '0' && b <= '9') && !(b >= 'a' && b <= 'f') {
			return false
		}
	}
	return true
}

func validRemoteContainerUser(value string) bool {
	if len(value) == 0 || len(value) > 64 || value[0] == '-' {
		return false
	}
	for _, r := range value {
		if !(r >= 'a' && r <= 'z') && !(r >= 'A' && r <= 'Z') && !(r >= '0' && r <= '9') &&
			r != '_' && r != '-' && r != '.' && r != ':' {
			return false
		}
	}
	return true
}

// ConnectRemoteDevContainer runs the Dev Containers CLI for a trusted local
// workspace, installs the bundled service in the resulting Linux container,
// and starts the service over docker exec.
func ConnectRemoteDevContainer(ctx context.Context, cliPath, dockerPath, folder, config string) (*RemoteDevContainerSession, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if cliPath == "" || dockerPath == "" {
		return nil, errors.New("Dev Containers CLI and Docker must be installed")
	}
	folder, err := filepath.Abs(folder)
	if err != nil {
		return nil, fmt.Errorf("resolve local workspace: %w", err)
	}
	info, err := os.Stat(folder)
	if err != nil {
		return nil, fmt.Errorf("inspect local workspace: %w", err)
	}
	if !info.IsDir() {
		return nil, errors.New("local workspace is not a directory")
	}
	configPath, err := remoteDevContainerConfig(folder, config)
	if err != nil {
		return nil, err
	}
	if err := requireLocalDockerDaemon(ctx, dockerPath); err != nil {
		return nil, err
	}
	container, err := startDevContainer(ctx, cliPath, dockerPath, folder, configPath)
	if err != nil {
		return nil, err
	}
	home, platform, err := probeDevContainer(ctx, dockerPath, container)
	if err != nil {
		return nil, err
	}
	if platform.goos != "linux" {
		return nil, fmt.Errorf("dev container reports unsupported operating system %q", platform.goos)
	}
	binary, err := bundle.Read(platform.goos, platform.goarch)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(binary)
	buildID := fmt.Sprintf("%x", digest[:])
	versionDir := path.Join(home, ".nativeidea", "server", remoteserver.Version)
	buildDir := path.Join(versionDir, platform.goos+"-"+platform.goarch, buildID)
	serverPath := path.Join(buildDir, "nativeidea-server")
	if err := ensureDevContainerServer(ctx, dockerPath, container, buildDir, serverPath, binary); err != nil {
		return nil, err
	}
	args := []string{"exec", "-i", "-u", container.User, "-w", container.ProjectPath,
		container.ContainerID, serverPath, "--stdio"}
	server, err := StartRemoteGoServerProcess(ctx, dockerPath, args, platform)
	if err != nil {
		return nil, err
	}
	return &RemoteDevContainerSession{RemoteGoServer: server, container: container, dockerPath: dockerPath, serverPath: serverPath}, nil
}

func remoteDevContainerConfig(folder, config string) (string, error) {
	if config == "" {
		for _, candidate := range []string{filepath.Join(".devcontainer", "devcontainer.json"), ".devcontainer.json"} {
			info, err := os.Stat(filepath.Join(folder, candidate))
			if err == nil && info.Mode().IsRegular() {
				return filepath.Join(folder, candidate), nil
			}
		}
		return "", errors.New("local workspace has no devcontainer.json")
	}
	if !filepath.IsLocal(config) {
		return "", errors.New("devcontainer config must stay inside the local workspace")
	}
	configPath := filepath.Join(folder, config)
	info, err := os.Stat(configPath)
	if err != nil {
		return "", fmt.Errorf("inspect devcontainer config: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("devcontainer config is not a regular file")
	}
	return configPath, nil
}

func requireLocalDockerDaemon(ctx context.Context, dockerPath string) error {
	endpoint := os.Getenv("DOCKER_HOST")
	if endpoint == "" {
		output, err := procutil.CommandContext(ctx, dockerPath, "context", "inspect", "--format", "{{.Endpoints.docker.Host}}").Output()
		if err != nil {
			return fmt.Errorf("inspect Docker context: %w", err)
		}
		endpoint = strings.TrimSpace(string(output))
	}
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return fmt.Errorf("parse Docker endpoint: %w", err)
	}
	switch parsed.Scheme {
	case "unix", "npipe":
		return nil
	case "tcp":
		host := strings.ToLower(parsed.Hostname())
		if host == "localhost" || host == "127.0.0.1" || host == "::1" {
			return nil
		}
	}
	return errors.New("Dev Containers require a Docker daemon on this machine")
}

func startDevContainer(ctx context.Context, cliPath, dockerPath, folder, configPath string) (RemoteDevContainer, error) {
	ctx, cancel := context.WithTimeout(ctx, devContainerStartupTimeout)
	defer cancel()
	args := []string{"up", "--workspace-folder", folder}
	if configPath != "" {
		args = append(args, "--config", configPath)
	}
	args = append(args, "--docker-path", dockerPath)
	cmd := procutil.CommandContext(ctx, cliPath, args...)
	var stdout, stderr boundedTail
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return RemoteDevContainer{}, ctx.Err()
		}
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = err.Error()
		}
		return RemoteDevContainer{}, fmt.Errorf("devcontainer up failed: %s", message)
	}
	container, err := ParseRemoteDevContainerUp(stdout.String())
	if err != nil {
		if message := strings.TrimSpace(stderr.String()); message != "" {
			return RemoteDevContainer{}, fmt.Errorf("%w: %s", err, message)
		}
		return RemoteDevContainer{}, err
	}
	return container, nil
}

type boundedTail struct {
	bytes.Buffer
}

func (b *boundedTail) Write(data []byte) (int, error) {
	const limit = 1 << 20
	if len(data) >= limit {
		b.Buffer.Reset()
		_, _ = b.Buffer.Write(data[len(data)-limit:])
		return len(data), nil
	}
	if b.Len()+len(data) > limit {
		old := b.Bytes()
		keep := limit - len(data)
		b.Buffer.Reset()
		_, _ = b.Buffer.Write(old[len(old)-keep:])
	}
	return b.Buffer.Write(data)
}

func probeDevContainer(ctx context.Context, dockerPath string, container RemoteDevContainer) (string, remoteGoPlatform, error) {
	const script = "printf '%s\\n' \"$HOME\"; uname -sm"
	cmd := procutil.CommandContext(ctx, dockerPath, "exec", "-u", container.User, container.ContainerID, "sh", "-c", script)
	output, err := cmd.Output()
	if err != nil {
		return "", remoteGoPlatform{}, fmt.Errorf("inspect dev container: %w", err)
	}
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	if len(lines) != 2 || !path.IsAbs(strings.TrimSpace(lines[0])) || strings.ContainsAny(lines[0], "\x00\r\n") {
		return "", remoteGoPlatform{}, errors.New("dev container returned invalid home or platform information")
	}
	platform, err := parseRemoteGoPlatform(strings.TrimSpace(lines[1]))
	if err != nil {
		return "", remoteGoPlatform{}, err
	}
	return strings.TrimSpace(lines[0]), platform, nil
}

func ensureDevContainerServer(ctx context.Context, dockerPath string, container RemoteDevContainer, buildDir, serverPath string, binary []byte) error {
	if output, err := procutil.CommandContext(ctx, dockerPath, "exec", "-u", container.User, container.ContainerID, serverPath, "--version").Output(); err == nil && strings.TrimSpace(string(output)) == fmt.Sprintf("nativeidea-server %s (protocol %d)", remoteserver.Version, remoteserver.ProtocolVersion) {
		return nil
	}
	const script = "set -eu; mkdir -p \"$1\"; part=\"$1/nativeidea-server.part.$$\"; trap 'rm -f \"$part\"' EXIT; cat > \"$part\"; chmod 700 \"$part\"; mv -f \"$part\" \"$1/nativeidea-server\""
	cmd := procutil.CommandContext(ctx, dockerPath, "exec", "-i", "-u", container.User, container.ContainerID, "sh", "-c", script, "sh", buildDir)
	cmd.Stdin = bytes.NewReader(binary)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("install nativeidea-server in dev container: %s", strings.TrimSpace(string(output)))
	}
	return nil
}

func parseRemoteGoPlatform(output string) (remoteGoPlatform, error) {
	fields := strings.Fields(output)
	if len(fields) != 2 {
		return remoteGoPlatform{}, fmt.Errorf("remote uname returned an invalid platform: %q", strings.TrimSpace(output))
	}
	var target remoteGoPlatform
	switch fields[0] {
	case "Linux":
		target.goos = "linux"
	case "Darwin":
		target.goos = "darwin"
	default:
		return remoteGoPlatform{}, fmt.Errorf("remote Go service does not support operating system %q", fields[0])
	}
	switch fields[1] {
	case "x86_64", "amd64":
		target.goarch = "amd64"
	case "aarch64", "arm64":
		target.goarch = "arm64"
	default:
		return remoteGoPlatform{}, fmt.Errorf("remote Go service does not support architecture %q", fields[1])
	}
	return target, nil
}

// ForwardPort exposes a container loopback port through docker exec.
func (s *RemoteDevContainerSession) ForwardPort(ctx context.Context, remotePort, localPort int) (RemotePortForward, error) {
	if s == nil || s.RemoteGoServer == nil {
		return nil, errors.New("remote dev container is closed")
	}
	return listenDevContainerPort(ctx, s.dockerPath, s.container, s.serverPath, remotePort, localPort)
}

type devContainerPortForward struct {
	listener net.Listener
	cancel   context.CancelFunc
	done     chan struct{}
	mu       sync.Mutex
	active   map[net.Conn]struct{}
	workers  sync.WaitGroup
	close    sync.Once
	err      error
}

func listenDevContainerPort(ctx context.Context, dockerPath string, container RemoteDevContainer, serverPath string, remotePort, localPort int) (RemotePortForward, error) {
	if remotePort < 1 || remotePort > 65535 || localPort < 0 || localPort > 65535 {
		return nil, errors.New("port must be between 1 and 65535, or 0 for an automatic local port")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(localPort)))
	if err != nil {
		return nil, err
	}
	forwardCtx, cancel := context.WithCancel(ctx)
	forward := &devContainerPortForward{listener: listener, cancel: cancel, done: make(chan struct{}), active: make(map[net.Conn]struct{})}
	go forward.accept(forwardCtx, dockerPath, container, serverPath, remotePort)
	return forward, nil
}

func (f *devContainerPortForward) LocalPort() int {
	if f == nil || f.listener == nil {
		return 0
	}
	_, value, err := net.SplitHostPort(f.listener.Addr().String())
	if err != nil {
		return 0
	}
	port, _ := strconv.Atoi(value)
	return port
}

func (f *devContainerPortForward) accept(ctx context.Context, dockerPath string, container RemoteDevContainer, serverPath string, remotePort int) {
	defer close(f.done)
	stop := context.AfterFunc(ctx, func() { _ = f.listener.Close() })
	defer stop()
	for {
		local, err := f.listener.Accept()
		if err != nil {
			if ctx.Err() == nil {
				f.mu.Lock()
				f.err = err
				f.mu.Unlock()
			}
			return
		}
		f.mu.Lock()
		if ctx.Err() != nil {
			f.mu.Unlock()
			_ = local.Close()
			return
		}
		f.active[local] = struct{}{}
		f.workers.Add(1)
		f.mu.Unlock()
		go func() {
			defer f.workers.Done()
			forwardDevContainerConnection(ctx, dockerPath, container, serverPath, remotePort, local)
			_ = local.Close()
			f.mu.Lock()
			delete(f.active, local)
			f.mu.Unlock()
		}()
	}
}

func forwardDevContainerConnection(ctx context.Context, dockerPath string, container RemoteDevContainer, serverPath string, remotePort int, local net.Conn) {
	commandCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := procutil.CommandContext(commandCtx, dockerPath, "exec", "-i", "-u", container.User, container.ContainerID,
		serverPath, "--connect", "127.0.0.1", strconv.Itoa(remotePort))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		return
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return
	}
	go func() { _, _ = io.Copy(io.Discard, stderr) }()
	inputDone := make(chan struct{})
	outputDone := make(chan struct{})
	go func() {
		_, _ = io.Copy(stdin, local)
		_ = stdin.Close()
		close(inputDone)
	}()
	go func() {
		_, _ = io.Copy(local, stdout)
		close(outputDone)
	}()
	select {
	case <-ctx.Done():
	case <-outputDone:
	case <-inputDone:
		select {
		case <-outputDone:
		case <-time.After(5 * time.Second):
		}
	}
	cancel()
	_ = local.Close()
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	_ = cmd.Wait()
}

func (f *devContainerPortForward) Close() error {
	if f == nil {
		return nil
	}
	f.close.Do(func() {
		f.cancel()
		_ = f.listener.Close()
		f.mu.Lock()
		for connection := range f.active {
			_ = connection.Close()
		}
		f.mu.Unlock()
		<-f.done
		f.workers.Wait()
	})
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.err
}
