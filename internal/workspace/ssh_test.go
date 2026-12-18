package workspace

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestNormalizeSSHConfigurations(t *testing.T) {
	configurations := NormalizeSSHConfigurations([]SSHConfiguration{
		{ID: "same", Host: " first ", Auth: "invalid", Port: 70000},
		{ID: "same", Host: "second", Auth: SSHAuthenticationPassword, Port: 2222},
		{Host: "third"},
	})
	if len(configurations) != 3 {
		t.Fatalf("normalized configuration count = %d, want 3", len(configurations))
	}
	if configurations[0].ID != "same" || configurations[0].Host != "first" || configurations[0].Auth != SSHAuthenticationOpenSSH || configurations[0].Port != 0 {
		t.Fatalf("first normalized configuration = %#v", configurations[0])
	}
	if configurations[1].ID != "same_" || configurations[1].Auth != SSHAuthenticationPassword || configurations[1].Port != 2222 {
		t.Fatalf("second normalized configuration = %#v", configurations[1])
	}
	if configurations[2].ID != "ssh-3" || SSHConfigurationLabel(configurations[2]) != "third" {
		t.Fatalf("generated configuration = %#v", configurations[2])
	}
}

func TestResolveOpenSSHConfiguration(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	configFile := filepath.Join(sshDir, "config")
	contents := "Host build-box\n  HostName build.internal\n  User builder\n  Port 2207\n  IdentityFile ~/.ssh/build-key\n\nHost app-server\n  HostName app.internal\n  User deploy\n  ProxyJump bastion\n\nHost bastion\n  HostName bastion.internal\n  User tunnel\n  Port 2208\n  IdentityFile ~/.ssh/bastion-key\n\nHost *\n  User fallback\n"
	if err := os.WriteFile(configFile, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	resolved, err := resolveSSHConnection(SSHConfiguration{Host: "build-box", Auth: SSHAuthenticationOpenSSH})
	if err != nil {
		t.Fatal(err)
	}
	if resolved.host != "build.internal" || resolved.user != "builder" || resolved.port != 2207 {
		t.Fatalf("resolved connection = %#v", resolved)
	}
	if len(resolved.identityFiles) != 1 || resolved.identityFiles[0] != filepath.Join(sshDir, "build-key") {
		t.Fatalf("identity files = %#v", resolved.identityFiles)
	}

	resolved, err = resolveSSHConnection(SSHConfiguration{Host: "app-server", Auth: SSHAuthenticationOpenSSH})
	if err != nil {
		t.Fatal(err)
	}
	if resolved.host != "app.internal" || resolved.user != "deploy" || len(resolved.proxyJump) != 1 {
		t.Fatalf("resolved SSH ProxyJump connection = %#v", resolved)
	}
	jump := resolved.proxyJump[0]
	if jump.host != "bastion.internal" || jump.user != "tunnel" || jump.port != 2208 || len(jump.identityFiles) != 1 || jump.identityFiles[0] != filepath.Join(sshDir, "bastion-key") {
		t.Fatalf("resolved SSH ProxyJump hop = %#v", jump)
	}
}

func TestParsePuTTYPrivateKey(t *testing.T) {
	privateKey := `PuTTY-User-Key-File-2: ssh-rsa
Encryption: none
Comment: a@b
Public-Lines: 2
AAAAB3NzaC1yc2EAAAABJQAAAEEAqexbeyaaBw2rFZc2vwg4DqjOo6fQyOdfo9O2
20y96bUlHRYzRWmIDzHC5gZBzlHQ6M56dprxhCJbsIQig+sQ+w==
Private-Lines: 4
AAAAQBb2bTonz6AWmpQ3B2XsWpoyfMoB68gfREaSO04RShipjkwri4K8DmSX1+Nb
xUyFO7aS7rpsO3mitZtYt3bS3z0AAAAhANvUiZew5AgUZ3peSzSqaVch4vapHml4
7nx03dx4aS5JAAAAIQDF4bDGZq973zNxW62MVA6MsxKdNsIDILMFvhXFNc/VIwAA
ACEAgd1SYGV2aEEMQaMGQ4CnjQeiAuZL4z7OVTBTrtGap1A=
Private-MAC: 3c3a9bd98e8e912f6163be95321676b6103aaed8`
	signer, err := parseSSHPrivateKey([]byte(privateKey), "")
	if err != nil {
		t.Fatal(err)
	}
	if signer.PublicKey().Type() != ssh.KeyAlgoRSA {
		t.Fatalf("PuTTY private key algorithm = %q, want %q", signer.PublicKey().Type(), ssh.KeyAlgoRSA)
	}
}

func TestSSHTestConnectionTrustsUnknownHostAndRejectsChangedKey(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	server := startSSHPasswordServer(t)
	configuration := SSHConfiguration{
		ID: "test", Host: server.addressHost(), Port: server.addressPort(), User: "dev", Auth: SSHAuthenticationPassword,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err := SSHTestConnection(ctx, configuration, "correct password")
	var hostKeyError *SSHConnectionError
	if !errors.As(err, &hostKeyError) || hostKeyError.Kind != "unknownHostKey" || !hostKeyError.Trustable {
		t.Fatalf("first connection error = %v, want an unknown host key confirmation", err)
	}
	if hostKeyError.Fingerprint == "" {
		t.Fatal("unknown host key error has no fingerprint")
	}

	if _, err := SSHTrustHostAndRetry(ctx, configuration, "correct password", "SHA256:incorrect"); err == nil {
		t.Fatal("trust and retry accepted a fingerprint that was not confirmed")
	} else if !errors.As(err, &hostKeyError) || hostKeyError.Kind != "unknownHostKey" {
		t.Fatalf("mismatched fingerprint error = %v, want another unknown host key confirmation", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".ssh", "known_hosts")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("mismatched fingerprint wrote known_hosts, stat error = %v", err)
	}
	if _, err := SSHTrustHostAndRetry(ctx, configuration, "correct password", hostKeyError.Fingerprint); err != nil {
		t.Fatalf("trust and retry: %v", err)
	}
	if _, err := SSHTestConnection(ctx, configuration, "correct password"); err != nil {
		t.Fatalf("trusted host connection: %v", err)
	}
	knownHosts, err := os.ReadFile(filepath.Join(home, ".ssh", "known_hosts"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(knownHosts), "ssh-ed25519") {
		t.Fatalf("known_hosts entry = %q", knownHosts)
	}

	server.rotateHostKey(t)
	_, err = SSHTestConnection(ctx, configuration, "correct password")
	if !errors.As(err, &hostKeyError) || hostKeyError.Kind != "hostKeyChanged" || hostKeyError.Trustable {
		t.Fatalf("changed host key error = %v, want refusal without a trust action", err)
	}
}

func TestSSHConnectionExecutesRemoteSession(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	server := startSSHPasswordServer(t)
	configuration := SSHConfiguration{
		Host: server.addressHost(), Port: server.addressPort(), User: "dev", Auth: SSHAuthenticationPassword,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err := SSHTestConnection(ctx, configuration, "correct password")
	var unknownHost *SSHConnectionError
	if !errors.As(err, &unknownHost) || !unknownHost.Trustable {
		t.Fatalf("unknown host error = %v", err)
	}
	if _, err := SSHTrustHostAndRetry(ctx, configuration, "correct password", unknownHost.Fingerprint); err != nil {
		t.Fatal(err)
	}

	connection, err := ConnectSSH(ctx, configuration, "correct password")
	if err != nil {
		t.Fatal(err)
	}
	session, err := connection.NewSession()
	if err != nil {
		_ = connection.Close()
		t.Fatal(err)
	}
	output, err := session.CombinedOutput("printf remote")
	if err != nil {
		_ = connection.Close()
		t.Fatal(err)
	}
	if string(output) != "executed: printf remote" {
		t.Fatalf("remote command output = %q", output)
	}
	if err := connection.Close(); err != nil {
		t.Fatalf("close SSH connection: %v", err)
	}
}

func TestSSHConnectionRunsInteractiveTerminal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	server := startSSHPasswordServer(t)
	configuration := SSHConfiguration{Host: server.addressHost(), Port: server.addressPort(), User: "dev", Auth: SSHAuthenticationPassword}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := SSHTestConnection(ctx, configuration, "correct password")
	var unknownHost *SSHConnectionError
	if !errors.As(err, &unknownHost) || !unknownHost.Trustable {
		t.Fatalf("unknown host error = %v", err)
	}
	connection, err := ConnectSSHTrustHostAndRetry(ctx, configuration, "correct password", unknownHost.Fingerprint)
	if err != nil {
		t.Fatal(err)
	}
	terminalContext, cancelTerminal := context.WithCancel(ctx)
	defer cancelTerminal()
	session, err := connection.StartTerminal(terminalContext, 80, 24)
	if err != nil {
		_ = connection.Close()
		t.Fatal(err)
	}
	reader := bufio.NewReader(session)
	ready := make(chan string, 1)
	go func() {
		line, _ := reader.ReadString('\n')
		ready <- line
	}()
	select {
	case line := <-ready:
		if line != "shell-ready\n" {
			t.Fatalf("remote shell greeting = %q", line)
		}
	case <-ctx.Done():
		t.Fatal("remote shell did not start")
	}
	if err := session.Resize(132, 43); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(session, "whoami\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case input := <-server.terminalInputs:
		if input != "whoami\n" {
			t.Fatalf("remote terminal input = %q", input)
		}
	case <-ctx.Done():
		t.Fatal("remote shell did not receive terminal input")
	}
	line, err := reader.ReadString('\n')
	if err != nil || line != "executed: whoami\n" {
		t.Fatalf("remote command response = %q, %v", line, err)
	}
	blockedRead := make(chan error, 1)
	go func() { _, err := reader.ReadByte(); blockedRead <- err }()
	cancelTerminal()
	select {
	case err := <-blockedRead:
		if err == nil {
			t.Fatal("remote terminal read ended without an error after cancellation")
		}
	case <-ctx.Done():
		t.Fatal("canceling the terminal context did not unblock its reader")
	}
	if err := session.Close(); err != nil {
		t.Fatalf("close remote terminal: %v", err)
	}
	if err := session.Resize(0, 0); err == nil {
		t.Fatal("resizing a closed terminal succeeded")
	}
	if columns, rows := server.terminalCols.Load(), server.terminalRows.Load(); columns != 132 || rows != 43 {
		t.Fatalf("remote PTY size = %dx%d, want 132x43", columns, rows)
	}
}

func TestSSHTestConnectionRequiresCredentials(t *testing.T) {
	configuration := SSHConfiguration{Host: "localhost", User: "dev", Auth: SSHAuthenticationPassword}
	_, err := SSHTestConnection(context.Background(), configuration, "")
	if err == nil || !strings.Contains(err.Error(), "SSH password required") {
		t.Fatalf("missing password error = %v", err)
	}
	configuration.Host = ""
	if _, err := SSHTestConnection(context.Background(), configuration, "password"); err == nil || !strings.Contains(err.Error(), "SSH host is required") {
		t.Fatalf("missing host error = %v", err)
	}
}

type sshPasswordTestServer struct {
	listener       net.Listener
	key            atomic.Pointer[ssh.Signer]
	terminalCols   atomic.Int32
	terminalRows   atomic.Int32
	terminalInputs chan string
}

func startSSHPasswordServer(t *testing.T) *sshPasswordTestServer {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &sshPasswordTestServer{listener: listener, terminalInputs: make(chan string, 8)}
	server.rotateHostKey(t)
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

func (s *sshPasswordTestServer) handle(connection net.Conn) {
	defer connection.Close()
	signer := *s.key.Load()
	configuration := &ssh.ServerConfig{
		PasswordCallback: func(metadata ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			if metadata.User() != "dev" || string(password) != "correct password" {
				return nil, errors.New("authentication failed")
			}
			return nil, nil
		},
	}
	configuration.AddHostKey(signer)
	serverConnection, channels, requests, err := ssh.NewServerConn(connection, configuration)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(requests)
	for channel := range channels {
		if channel.ChannelType() != "session" {
			_ = channel.Reject(ssh.UnknownChannelType, "test server")
			continue
		}
		stream, channelRequests, err := channel.Accept()
		if err != nil {
			continue
		}
		go func() {
			defer stream.Close()
			shellStarted := false
			for request := range channelRequests {
				switch request.Type {
				case "pty-req":
					var ptyRequest struct {
						Term     string
						Columns  uint32
						Rows     uint32
						Width    uint32
						Height   uint32
						Modelist string
					}
					if err := ssh.Unmarshal(request.Payload, &ptyRequest); err != nil {
						_ = request.Reply(false, nil)
						continue
					}
					s.terminalCols.Store(int32(ptyRequest.Columns))
					s.terminalRows.Store(int32(ptyRequest.Rows))
					_ = request.Reply(true, nil)
				case "window-change":
					var dimensions struct{ Columns, Rows, Width, Height uint32 }
					if err := ssh.Unmarshal(request.Payload, &dimensions); err == nil {
						s.terminalCols.Store(int32(dimensions.Columns))
						s.terminalRows.Store(int32(dimensions.Rows))
					}
				case "shell":
					if err := request.Reply(true, nil); err != nil || shellStarted {
						continue
					}
					shellStarted = true
					_, _ = io.WriteString(stream, "shell-ready\n")
					go func() {
						reader := bufio.NewReader(stream)
						for {
							line, err := reader.ReadString('\n')
							if line != "" {
								select {
								case s.terminalInputs <- line:
								default:
								}
								_, _ = io.WriteString(stream, "executed: "+strings.TrimSpace(line)+"\n")
							}
							if err != nil {
								return
							}
						}
					}()
				case "exec":
					var command struct{ Command string }
					if err := ssh.Unmarshal(request.Payload, &command); err != nil {
						_ = request.Reply(false, nil)
						return
					}
					_ = request.Reply(true, nil)
					_, _ = io.WriteString(stream, "executed: "+command.Command)
					_, _ = stream.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
					return
				default:
					_ = request.Reply(false, nil)
				}
			}
		}()
	}
	_ = serverConnection.Close()
}

func (s *sshPasswordTestServer) rotateHostKey(t *testing.T) {
	t.Helper()
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(privateKey)
	if err != nil {
		t.Fatal(err)
	}
	s.key.Store(&signer)
}

func (s *sshPasswordTestServer) addressHost() string {
	host, _, _ := net.SplitHostPort(s.listener.Addr().String())
	return host
}

func (s *sshPasswordTestServer) addressPort() int {
	_, text, _ := net.SplitHostPort(s.listener.Addr().String())
	port, _ := strconv.Atoi(text)
	return port
}

func TestSSHHostKeyErrorDoesNotExposeCredentials(t *testing.T) {
	secret := "sensitive test credential"
	server := startSSHPasswordServer(t)
	configuration := SSHConfiguration{Host: server.addressHost(), Port: server.addressPort(), User: "dev", Auth: SSHAuthenticationPassword}
	_, err := SSHTestConnection(context.Background(), configuration, secret)
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("connection error leaked credential: %v", err)
	}
	if !strings.Contains(fmt.Sprint(err), "Unknown SSH host key") {
		t.Fatalf("connection error = %v", err)
	}
}
