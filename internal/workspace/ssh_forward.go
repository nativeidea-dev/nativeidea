package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
)

// SSHPortForward exposes a remote loopback port on a local loopback address.
// A local port of zero asks the operating system to select an available port.
type SSHPortForward struct {
	listener net.Listener
	cancel   context.CancelFunc
	done     chan struct{}
	mu       sync.Mutex
	active   map[net.Conn]struct{}
	close    sync.Once
	closed   bool
	err      error
}

// RemotePortForward exposes the local loopback endpoint of a remote port
// tunnel and owns the listener and every active connection it accepts.
type RemotePortForward interface {
	LocalPort() int
	Close() error
}

// ForwardPort forwards local loopback connections to a port on the SSH host.
// The remote destination is fixed to 127.0.0.1 to avoid turning this into a
// general-purpose proxy to arbitrary hosts reachable from the SSH server.
func (c *SSHConnection) ForwardPort(ctx context.Context, remotePort, localPort int) (*SSHPortForward, error) {
	if c == nil || c.client == nil {
		return nil, errors.New("SSH connection is closed")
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
	forwardContext, cancel := context.WithCancel(ctx)
	forward := &SSHPortForward{listener: listener, cancel: cancel, done: make(chan struct{}), active: make(map[net.Conn]struct{})}
	go forward.accept(forwardContext, c, remotePort)
	return forward, nil
}

// Address returns the local loopback endpoint clients should use.
func (f *SSHPortForward) Address() string {
	if f == nil || f.listener == nil {
		return ""
	}
	return f.listener.Addr().String()
}

// LocalPort returns the selected local TCP port.
func (f *SSHPortForward) LocalPort() int {
	if f == nil || f.listener == nil {
		return 0
	}
	_, value, err := net.SplitHostPort(f.Address())
	if err != nil {
		return 0
	}
	port, _ := strconv.Atoi(value)
	return port
}

func (f *SSHPortForward) accept(ctx context.Context, connection *SSHConnection, remotePort int) {
	defer close(f.done)
	stop := context.AfterFunc(ctx, func() { _ = f.listener.Close() })
	defer stop()
	remoteAddress := net.JoinHostPort("127.0.0.1", strconv.Itoa(remotePort))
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
		if ctx.Err() != nil {
			_ = local.Close()
			return
		}
		remote, err := connection.client.Dial("tcp", remoteAddress)
		if err != nil {
			_ = local.Close()
			continue
		}
		f.mu.Lock()
		if f.closed || ctx.Err() != nil {
			f.mu.Unlock()
			_ = local.Close()
			_ = remote.Close()
			return
		}
		f.active[local], f.active[remote] = struct{}{}, struct{}{}
		f.mu.Unlock()
		go f.copy(local, remote)
	}
}

func (f *SSHPortForward) copy(local, remote net.Conn) {
	finished := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(remote, local); finished <- struct{}{} }()
	go func() { _, _ = io.Copy(local, remote); finished <- struct{}{} }()
	<-finished
	_ = local.Close()
	_ = remote.Close()
	<-finished
	f.mu.Lock()
	delete(f.active, local)
	delete(f.active, remote)
	f.mu.Unlock()
}

// Close stops accepting local connections and closes every active tunnel.
func (f *SSHPortForward) Close() error {
	if f == nil {
		return nil
	}
	f.close.Do(func() {
		f.cancel()
		_ = f.listener.Close()
		f.mu.Lock()
		f.closed = true
		for connection := range f.active {
			_ = connection.Close()
		}
		f.mu.Unlock()
		<-f.done
	})
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.err
}

func (f *SSHPortForward) String() string {
	return fmt.Sprintf("127.0.0.1:%d", f.LocalPort())
}
