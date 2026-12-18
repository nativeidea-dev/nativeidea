package workspace

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

func TestRunGoOnTargetUsesSavedSSHProfileAndSFTP(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	server := startRunTargetSSHServer(t)
	configuration := SSHConfiguration{
		ID: "build", Name: "Build host", Host: server.host(), Port: server.port(), User: "dev",
		Auth: SSHAuthenticationPassword,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := SSHTestConnection(ctx, configuration, "correct password")
	var hostKeyError *SSHConnectionError
	if !errors.As(err, &hostKeyError) || !hostKeyError.Trustable {
		t.Fatalf("initial SSH profile connection error = %v, want host-key confirmation", err)
	}
	if _, err := SSHTrustHostAndRetry(ctx, configuration, "correct password", hostKeyError.Fingerprint); err != nil {
		t.Fatalf("trust SSH profile host: %v", err)
	}

	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(project, "nested", "__pycache__"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "nested", "app.pyc"), []byte("excluded"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "nested", "__pycache__", "module.py"), []byte("excluded"), 0o600); err != nil {
		t.Fatal(err)
	}
	folder, err := OpenFolder(project)
	if err != nil {
		t.Fatal(err)
	}
	target := RunTarget{
		Kind: RunTargetSSH, SSHProfileID: configuration.ID, SyncBeforeRun: true,
		SSHProfile: &SSHProfileCredential{Configuration: configuration, Secret: "correct password"},
	}
	var events []GoEvent
	var eventsMu sync.Mutex
	err = folder.RunGoOnTarget(ctx, GoTask{Kind: GoRun, Directory: ".", OutputEncoding: "UTF-8"}, target, func(event GoEvent) {
		eventsMu.Lock()
		events = append(events, event)
		eventsMu.Unlock()
	})
	if err != nil {
		t.Fatalf("run Go task using saved SSH profile: %v", err)
	}

	remoteProject := filepath.Join(server.home, runTargetProjectName(project))
	if data, err := os.ReadFile(filepath.Join(remoteProject, "main.go")); err != nil || string(data) != "package main\n" {
		t.Fatalf("synchronized remote source = %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(remoteProject, "nested", "app.pyc")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("excluded bytecode file exists remotely, stat error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(remoteProject, "nested", "__pycache__")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("excluded cache directory exists remotely, stat error = %v", err)
	}
	if got := <-server.commands; !strings.Contains(got, "'go' 'run'") || !strings.Contains(got, "cd '") {
		t.Fatalf("remote Go command = %q", got)
	}
	if encoded, err := json.Marshal(target); err != nil {
		t.Fatal(err)
	} else if strings.Contains(string(encoded), "correct password") || !strings.Contains(string(encoded), `"sshProfileId":"build"`) {
		t.Fatalf("run target JSON contains unexpected profile data: %s", encoded)
	}
	eventsMu.Lock()
	defer eventsMu.Unlock()
	for _, event := range events {
		if event.Action == "command" && strings.Contains(event.Output, "correct password") {
			t.Fatalf("command event exposed SSH credentials: %q", event.Output)
		}
	}
}

func TestGoTaskExitReadsSSHExitStatus(t *testing.T) {
	if code, ok := GoTaskExit(runTargetSSHExitError(7)); !ok || code != 7 {
		t.Fatalf("SSH exit result = %d, %t, want 7, true", code, ok)
	}
}

type runTargetSSHExitError int

func (err runTargetSSHExitError) Error() string   { return "remote command failed" }
func (err runTargetSSHExitError) ExitStatus() int { return int(err) }

type runTargetSSHServer struct {
	listener net.Listener
	key      ssh.Signer
	home     string
	commands chan string
}

func startRunTargetSSHServer(t *testing.T) *runTargetSSHServer {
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
	server := &runTargetSSHServer{listener: listener, key: signer, home: t.TempDir(), commands: make(chan string, 4)}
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

func (s *runTargetSSHServer) handle(connection net.Conn) {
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

func (s *runTargetSSHServer) handleSession(stream ssh.Channel, requests <-chan *ssh.Request) {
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
			server, err := sftp.NewServer(stream, sftp.WithServerWorkingDirectory(s.home))
			if err != nil {
				return
			}
			_ = server.Serve()
			_ = server.Close()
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
			if command.Command == `printf '%s' "$HOME"` {
				_, _ = io.WriteString(stream, s.home)
			} else {
				s.commands <- command.Command
				_, _ = io.WriteString(stream, "remote run output\n")
			}
			_, _ = stream.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
			return
		}
		_ = request.Reply(false, nil)
	}
}

func (s *runTargetSSHServer) host() string {
	host, _, _ := net.SplitHostPort(s.listener.Addr().String())
	return host
}

func (s *runTargetSSHServer) port() int {
	_, port, _ := net.SplitHostPort(s.listener.Addr().String())
	value, _ := strconv.Atoi(port)
	return value
}
