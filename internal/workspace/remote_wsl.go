package workspace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
	"github.com/nativeidea-dev/nativeidea/internal/remoteserver"
	"github.com/nativeidea-dev/nativeidea/internal/remoteserver/bundle"
)

const wslDistroMaxLength = 64

// WSLRemoteSession owns the process stream to nativeidea-server in a WSL distro.
type WSLRemoteSession struct {
	*RemoteGoServer
	distro     string
	launcher   string
	serverPath string
}

// ValidateWSLDistroName checks the distro spelling before it reaches wsl.exe.
func ValidateWSLDistroName(name string) error {
	if name == "" || len(name) > wslDistroMaxLength || strings.HasPrefix(name, "-") {
		return errors.New("WSL distribution name is invalid")
	}
	for _, char := range name {
		if !(char >= 'a' && char <= 'z') && !(char >= 'A' && char <= 'Z') && !(char >= '0' && char <= '9') &&
			char != '.' && char != '_' && char != '-' {
			return errors.New("WSL distribution name is invalid")
		}
	}
	return nil
}

// DecodeWSLOutput handles wsl.exe management output, which is commonly UTF-16LE.
func DecodeWSLOutput(output []byte) string {
	if len(output) >= 2 && (bytes.HasPrefix(output, []byte{0xff, 0xfe}) || output[1] == 0) {
		if bytes.HasPrefix(output, []byte{0xff, 0xfe}) {
			output = output[2:]
		}
		if len(output)%2 != 0 {
			output = output[:len(output)-1]
		}
		units := make([]uint16, len(output)/2)
		for index := range units {
			units[index] = binary.LittleEndian.Uint16(output[index*2:])
		}
		return string(utf16.Decode(units))
	}
	return string(bytes.ToValidUTF8(output, []byte("�")))
}

// ParseWSLDistroList reads the output of `wsl.exe --list --quiet`, discarding
// localized status text and unsafe names.
func ParseWSLDistroList(output []byte) []string {
	text := DecodeWSLOutput(output)
	seen := make(map[string]bool)
	var distros []string
	for _, line := range strings.Split(text, "\n") {
		name := strings.Trim(line, " \t\r\ufeff")
		if ValidateWSLDistroName(name) == nil && !seen[name] {
			seen[name] = true
			distros = append(distros, name)
		}
	}
	return distros
}

// ListWSLDistros reads the installed distributions through the supplied WSL launcher.
func ListWSLDistros(ctx context.Context, launcher string) ([]string, error) {
	if launcher == "" {
		return nil, errors.New("wsl.exe is not installed or is not on PATH")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	output, err := procutil.CommandContext(ctx, launcher, "--list", "--quiet").Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("list WSL distributions: %w", err)
	}
	return ParseWSLDistroList(output), nil
}

// ConnectRemoteWSL installs and starts the embedded Go service inside distro.
func ConnectRemoteWSL(ctx context.Context, launcher, distro string) (*WSLRemoteSession, error) {
	if err := ValidateWSLDistroName(distro); err != nil {
		return nil, err
	}
	if launcher == "" {
		return nil, errors.New("wsl.exe is not installed or is not on PATH")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	const probeScript = "printf '%s\\n' \"$HOME\"; uname -sm"
	probe, err := runWSL(probeCtx, launcher, distro, "sh", "-c", probeScript, "sh")
	cancel()
	if err != nil {
		return nil, fmt.Errorf("inspect WSL distribution %q: %w", distro, err)
	}
	lines := strings.Split(strings.TrimSpace(DecodeWSLOutput(probe)), "\n")
	if len(lines) < 2 {
		return nil, errors.New("WSL returned invalid home directory or platform information")
	}
	home, uname := strings.TrimSpace(lines[len(lines)-2]), strings.TrimSpace(lines[len(lines)-1])
	if !path.IsAbs(home) || strings.ContainsAny(home, "\x00\r\n") {
		return nil, errors.New("WSL returned an invalid home directory")
	}
	platform, err := parseRemoteGoPlatform(uname)
	if err != nil {
		return nil, err
	}
	if platform.goos != "linux" {
		return nil, errors.New("WSL distributions must run Linux")
	}
	binary, err := bundle.Read(platform.goos, platform.goarch)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(binary)
	buildID := fmt.Sprintf("%x", digest[:])
	buildDir := path.Join(home, ".nativeidea", "server", remoteserver.Version, platform.goos+"-"+platform.goarch, buildID)
	serverPath := path.Join(buildDir, "nativeidea-server")
	installCtx, cancelInstall := context.WithTimeout(ctx, 5*time.Minute)
	defer cancelInstall()
	if err := ensureWSLServer(installCtx, launcher, distro, buildDir, serverPath, binary); err != nil {
		return nil, err
	}
	server, err := StartRemoteGoServerProcess(ctx, launcher,
		[]string{"-d", distro, "--exec", serverPath, "--stdio"}, platform)
	if err != nil {
		return nil, err
	}
	return &WSLRemoteSession{RemoteGoServer: server, distro: distro, launcher: launcher, serverPath: serverPath}, nil
}

func runWSL(ctx context.Context, launcher, distro string, args ...string) ([]byte, error) {
	if err := ValidateWSLDistroName(distro); err != nil {
		return nil, err
	}
	command := procutil.CommandContext(ctx, launcher, append([]string{"-d", distro, "--exec"}, args...)...)
	output, err := command.Output()
	if err == nil {
		return output, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var exitError *exec.ExitError
	if errors.As(err, &exitError) {
		message := strings.TrimSpace(DecodeWSLOutput(exitError.Stderr))
		if message != "" {
			return nil, fmt.Errorf("WSL command failed: %s", message)
		}
	}
	return nil, err
}

func ensureWSLServer(ctx context.Context, launcher, distro, buildDir, serverPath string, binary []byte) error {
	if output, err := runWSL(ctx, launcher, distro, serverPath, "--version"); err == nil &&
		strings.TrimSpace(DecodeWSLOutput(output)) == fmt.Sprintf("nativeidea-server %s (protocol %d)", remoteserver.Version, remoteserver.ProtocolVersion) {
		return nil
	}
	const installScript = "set -eu; mkdir -p \"$1\"; part=\"$1/nativeidea-server.part.$$\"; trap 'rm -f \"$part\"' EXIT; cat > \"$part\"; chmod 700 \"$part\"; mv -f \"$part\" \"$1/nativeidea-server\""
	command := procutil.CommandContext(ctx, launcher, "-d", distro, "--exec", "sh", "-c", installScript, "sh", buildDir)
	command.Stdin = bytes.NewReader(binary)
	output, err := command.CombinedOutput()
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("install nativeidea-server in WSL distribution %q: %s", distro, strings.TrimSpace(DecodeWSLOutput(output)))
	}
	return nil
}

// ForwardPort exposes a loopback port in the WSL distro on local loopback.
func (s *WSLRemoteSession) ForwardPort(ctx context.Context, remotePort, localPort int) (RemotePortForward, error) {
	if s == nil || s.RemoteGoServer == nil {
		return nil, errors.New("WSL remote service is closed")
	}
	if err := ValidateWSLDistroName(s.distro); err != nil {
		return nil, err
	}
	return listenWSLPort(ctx, s.launcher, s.distro, s.serverPath, remotePort, localPort)
}

type wslPortForward struct {
	listener net.Listener
	cancel   context.CancelFunc
	done     chan struct{}
	mu       sync.Mutex
	active   map[net.Conn]struct{}
	workers  sync.WaitGroup
	close    sync.Once
	err      error
}

func listenWSLPort(ctx context.Context, launcher, distro, serverPath string, remotePort, localPort int) (RemotePortForward, error) {
	if err := ValidateWSLDistroName(distro); err != nil {
		return nil, err
	}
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
	forward := &wslPortForward{listener: listener, cancel: cancel, done: make(chan struct{}), active: make(map[net.Conn]struct{})}
	go forward.accept(forwardCtx, launcher, distro, serverPath, remotePort)
	return forward, nil
}

func (f *wslPortForward) LocalPort() int {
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

func (f *wslPortForward) accept(ctx context.Context, launcher, distro, serverPath string, remotePort int) {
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
			forwardWSLConnection(ctx, launcher, distro, serverPath, remotePort, local)
			_ = local.Close()
			f.mu.Lock()
			delete(f.active, local)
			f.mu.Unlock()
		}()
	}
}

func forwardWSLConnection(ctx context.Context, launcher, distro, serverPath string, remotePort int, local net.Conn) {
	commandCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	command := procutil.CommandContext(commandCtx, launcher, "-d", distro, "--exec", serverPath, "--connect", "127.0.0.1", strconv.Itoa(remotePort))
	stdin, err := command.StdinPipe()
	if err != nil {
		return
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return
	}
	stderr, err := command.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		return
	}
	if err := command.Start(); err != nil {
		_ = stdin.Close()
		return
	}
	go func() { _, _ = io.Copy(io.Discard, stderr) }()
	inputDone, outputDone := make(chan struct{}), make(chan struct{})
	go func() { _, _ = io.Copy(stdin, local); _ = stdin.Close(); close(inputDone) }()
	go func() { _, _ = io.Copy(local, stdout); close(outputDone) }()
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
	if command.Process != nil {
		_ = command.Process.Kill()
	}
	_ = command.Wait()
}

func (f *wslPortForward) Close() error {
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
