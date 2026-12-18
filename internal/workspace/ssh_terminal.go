package workspace

import (
	"context"
	"errors"
	"io"
	"sync"

	"golang.org/x/crypto/ssh"
)

// SSHTerminalSession adapts an interactive SSH shell to the NSGo terminal
// connection interface.
type SSHTerminalSession struct {
	connection *SSHConnection
	session    *ssh.Session
	stdin      io.WriteCloser
	stdout     io.Reader
	stop       func() bool
	close      sync.Once
	err        error
}

// StartTerminal opens a remote interactive shell with a pseudo-terminal.
func (c *SSHConnection) StartTerminal(ctx context.Context, columns, rows int) (*SSHTerminalSession, error) {
	if c == nil || c.client == nil {
		return nil, errors.New("SSH connection is closed")
	}
	session, err := c.NewSession()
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
	if err := session.RequestPty("xterm-256color", max(rows, 1), max(columns, 1), ssh.TerminalModes{
		ssh.ECHO: 1, ssh.TTY_OP_ISPEED: 14400, ssh.TTY_OP_OSPEED: 14400,
	}); err != nil {
		_ = session.Close()
		return nil, err
	}
	if err := session.Shell(); err != nil {
		_ = session.Close()
		return nil, err
	}
	terminal := &SSHTerminalSession{connection: c, session: session, stdin: stdin, stdout: stdout}
	terminal.stop = context.AfterFunc(ctx, func() { _ = terminal.Close() })
	go func() {
		// Wait is required for the SSH client to consume the remote exit status.
		// Closing the session also unblocks the terminal reader when the shell
		// exits without producing another byte.
		_ = session.Wait()
		_ = session.Close()
	}()
	return terminal, nil
}

func (s *SSHTerminalSession) Read(p []byte) (int, error) {
	return s.stdout.Read(p)
}

func (s *SSHTerminalSession) Write(p []byte) (int, error) {
	return s.stdin.Write(p)
}

// Resize notifies the remote pseudo-terminal of its new dimensions.
func (s *SSHTerminalSession) Resize(columns, rows int) error {
	if s == nil || s.session == nil {
		return errors.New("SSH terminal session is closed")
	}
	return s.session.WindowChange(max(rows, 1), max(columns, 1))
}

func (s *SSHTerminalSession) Close() error {
	if s == nil {
		return nil
	}
	s.close.Do(func() {
		if s.stop != nil {
			s.stop()
		}
		if err := s.session.Close(); err != nil {
			s.err = err
		}
		if err := s.connection.Close(); err != nil && s.err == nil {
			s.err = err
		}
	})
	return s.err
}
