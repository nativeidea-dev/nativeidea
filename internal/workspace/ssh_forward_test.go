package workspace

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestSSHPortForwardCopiesDataAndClosesCleanly(t *testing.T) {
	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		for {
			connection, err := echo.Accept()
			if err != nil {
				return
			}
			go func() {
				defer connection.Close()
				_, _ = io.Copy(connection, connection)
			}()
		}
	}()

	listener := startPortForwardSSHHost(t, echo.Addr().(*net.TCPAddr).Port)
	t.Setenv("HOME", t.TempDir())
	configuration := SSHConfiguration{Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port,
		User: "dev", Auth: SSHAuthenticationPassword}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err = SSHTestConnection(ctx, configuration, "secret")
	var unknownHost *SSHConnectionError
	if !errors.As(err, &unknownHost) || !unknownHost.Trustable {
		t.Fatalf("initial host key result = %v, want a trustable fingerprint", err)
	}
	connection, err := ConnectSSHTrustHostAndRetry(ctx, configuration, "secret", unknownHost.Fingerprint)
	if err != nil {
		t.Fatalf("connect to port-forward test host: %v", err)
	}
	forward, err := connection.ForwardPort(ctx, echo.Addr().(*net.TCPAddr).Port, 0)
	if err != nil {
		connection.Close()
		t.Fatalf("forward remote loopback port: %v", err)
	}
	local, err := net.DialTimeout("tcp", forward.Address(), 3*time.Second)
	if err != nil {
		forward.Close()
		connection.Close()
		t.Fatalf("connect to local forwarded port %s: %v", forward.Address(), err)
	}
	if _, err := io.WriteString(local, "forwarded data"); err != nil {
		t.Fatal(err)
	}
	if err := local.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, len("forwarded data"))
	if _, err := io.ReadFull(local, buffer); err != nil || string(buffer) != "forwarded data" {
		t.Fatalf("forwarded echo = %q, %v", buffer, err)
	}
	_ = local.Close()
	if forward.LocalPort() == 0 {
		t.Fatal("forward did not allocate a local TCP port")
	}
	if err := forward.Close(); err != nil {
		t.Fatalf("close forwarded port: %v", err)
	}
	connection.Close()
	probe, err := net.DialTimeout("tcp", forward.Address(), 200*time.Millisecond)
	if err == nil {
		_ = probe.Close()
		t.Fatal("local port remained open after the forward was closed")
	}
}

func startPortForwardSSHHost(t *testing.T, targetPort int) net.Listener {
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
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			network, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer network.Close()
				configuration := &ssh.ServerConfig{PasswordCallback: func(metadata ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
					if metadata.User() != "dev" || string(password) != "secret" {
						return nil, errors.New("authentication failed")
					}
					return nil, nil
				}}
				configuration.AddHostKey(signer)
				connection, channels, requests, err := ssh.NewServerConn(network, configuration)
				if err != nil {
					return
				}
				defer connection.Close()
				go ssh.DiscardRequests(requests)
				for incoming := range channels {
					if incoming.ChannelType() != "direct-tcpip" {
						_ = incoming.Reject(ssh.UnknownChannelType, "port forwarding only")
						continue
					}
					var request struct {
						Host       string
						Port       uint32
						OriginHost string
						OriginPort uint32
					}
					if err := ssh.Unmarshal(incoming.ExtraData(), &request); err != nil || int(request.Port) != targetPort {
						_ = incoming.Reject(ssh.Prohibited, "unexpected forwarding target")
						continue
					}
					channel, channelRequests, err := incoming.Accept()
					if err != nil {
						continue
					}
					go ssh.DiscardRequests(channelRequests)
					target, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(targetPort)))
					if err != nil {
						_ = channel.Close()
						continue
					}
					go relayPortForward(channel, target)
				}
			}()
		}
	}()
	return listener
}

func relayPortForward(local io.ReadWriteCloser, remote io.ReadWriteCloser) {
	finished := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(remote, local); finished <- struct{}{} }()
	go func() { _, _ = io.Copy(local, remote); finished <- struct{}{} }()
	<-finished
	_ = local.Close()
	_ = remote.Close()
	<-finished
}
