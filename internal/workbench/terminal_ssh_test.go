package workbench

import (
	"bufio"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/base/terminal"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"golang.org/x/crypto/ssh"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestTerminalUsesSavedSSHConfigurationAndCredential(t *testing.T) {
	if testing.Short() {
		t.Skip("opens an interactive workbench terminal")
	}
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	server := startWorkbenchSSHTerminalServer(t)
	configuration := workspace.SSHConfiguration{
		ID: "terminal-test", Name: "Build host", Host: server.host(), Port: server.port(), User: "dev",
		Auth: workspace.SSHAuthenticationPassword,
	}
	var w *workbench
	var profileCount atomic.Int32
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 760),
		nsgotest.Secrets(map[string]string{sshSecretAccount(configuration.ID, configuration.Auth): "correct password"}))
	waitProjectOpen(t, app, w)
	app.Post(func() {
		if err := w.sshConfigurations.Set([]workspace.SSHConfiguration{configuration}); err != nil {
			t.Error(err)
		}
		profileCount.Store(int32(len(w.sshConfigurations.Get())))
	})
	app.WaitUntil(uiWait, func() bool { return profileCount.Load() == 1 })
	app.Key("alt+f12")
	const (
		screen  = "id:terminal-session-screen"
		presets = "id:terminal.presets"
		profile = "id:terminal.ssh.profile"
	)
	app.WaitFor(screen, uiWait)
	app.Press(presets)
	chooseWorkbenchMenu(app, "SSH Session…")
	app.Press(profile)
	app.WaitFor(profile+".options", uiWait)
	app.Press(profile + ".options >> role:option Build host")
	app.Press("id:terminal.ssh.connect")
	app.WaitFor("id:terminal.ssh.trust", uiWait)
	app.Press("id:terminal.ssh.trust")
	app.WaitForGone("id:terminal.ssh.host", uiWait)
	app.WaitFor("id:terminal.tab >> text:Build host", uiWait)
	app.WaitFor(screen, uiWait)
	var current atomic.Pointer[terminal.Terminal]
	app.Post(func() { current.Store(w.project.Get().terminals.active.Get().terminal.Get()) })
	app.WaitUntil(uiWait, func() bool {
		term := current.Load()
		return term != nil && strings.Contains(term.Text(), "nativeidea-ssh-ready")
	})
	current.Load().Send([]byte("whoami\n"))
	app.WaitUntil(uiWait, func() bool { return strings.Contains(current.Load().Text(), "remote:whoami") })
	initialColumns, _ := current.Load().Size()
	app.Resize(920, 760)
	app.WaitUntil(uiWait, func() bool {
		columns, rows := current.Load().Size()
		return columns != initialColumns && server.columns.Load() == int32(columns) && server.rows.Load() == int32(rows)
	})
	app.ChooseMenu("File", "Close Project")
	app.WaitFor("id:welcome", uiWait)
	select {
	case <-current.Load().Done():
	case <-time.After(uiWait):
		t.Fatal("closing the project left the SSH terminal connected")
	}
}

type workbenchSSHTerminalServer struct {
	listener net.Listener
	key      ssh.Signer
	columns  atomic.Int32
	rows     atomic.Int32
}

func startWorkbenchSSHTerminalServer(t *testing.T) *workbenchSSHTerminalServer {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewSignerFromKey(privateKey)
	if err != nil {
		t.Fatal(err)
	}
	server := &workbenchSSHTerminalServer{listener: listener, key: key}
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

func (s *workbenchSSHTerminalServer) host() string {
	host, _, _ := net.SplitHostPort(s.listener.Addr().String())
	return host
}

func (s *workbenchSSHTerminalServer) port() int {
	_, port, _ := net.SplitHostPort(s.listener.Addr().String())
	value, _ := strconv.Atoi(port)
	return value
}

func (s *workbenchSSHTerminalServer) handle(connection net.Conn) {
	defer connection.Close()
	configuration := &ssh.ServerConfig{PasswordCallback: func(metadata ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
		if metadata.User() != "dev" || string(password) != "correct password" {
			return nil, errors.New("authentication failed")
		}
		return nil, nil
	}}
	configuration.AddHostKey(s.key)
	serverConnection, channels, requests, err := ssh.NewServerConn(connection, configuration)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(requests)
	for channel := range channels {
		if channel.ChannelType() != "session" {
			_ = channel.Reject(ssh.UnknownChannelType, "terminal test server")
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
					var dimensions struct {
						Term     string
						Columns  uint32
						Rows     uint32
						Width    uint32
						Height   uint32
						Modelist string
					}
					if err := ssh.Unmarshal(request.Payload, &dimensions); err != nil {
						_ = request.Reply(false, nil)
						continue
					}
					s.columns.Store(int32(dimensions.Columns))
					s.rows.Store(int32(dimensions.Rows))
					_ = request.Reply(true, nil)
				case "window-change":
					var dimensions struct{ Columns, Rows, Width, Height uint32 }
					if err := ssh.Unmarshal(request.Payload, &dimensions); err == nil {
						s.columns.Store(int32(dimensions.Columns))
						s.rows.Store(int32(dimensions.Rows))
					}
				case "shell":
					if err := request.Reply(true, nil); err != nil || shellStarted {
						continue
					}
					shellStarted = true
					_, _ = io.WriteString(stream, "nativeidea-ssh-ready\n")
					go func() {
						reader := bufio.NewReader(stream)
						for {
							line, err := reader.ReadString('\n')
							if line != "" {
								_, _ = io.WriteString(stream, "remote:"+strings.TrimSpace(line)+"\n")
							}
							if err != nil {
								return
							}
						}
					}()
				default:
					_ = request.Reply(false, nil)
				}
			}
		}()
	}
	_ = serverConnection.Close()
}
