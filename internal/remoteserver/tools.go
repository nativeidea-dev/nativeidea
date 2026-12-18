package remoteserver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

type toolOutput struct {
	data []byte
	eof  bool
	err  error
}

type managedTool struct {
	command  *exec.Cmd
	cancel   context.CancelFunc
	input    io.WriteCloser
	output   chan toolOutput
	stop     chan struct{}
	done     chan struct{}
	readMu   sync.Mutex
	writeMu  sync.Mutex
	stopOnce sync.Once
	tempDir  string
	stream   bool
	exitErr  error
}

type toolRegistry struct {
	mu    sync.Mutex
	tools map[string]*managedTool
}

func newToolRegistry() *toolRegistry {
	return &toolRegistry{tools: make(map[string]*managedTool)}
}

func (r *toolRegistry) start(command *exec.Cmd, stream bool, tempDir string) (string, *managedTool, error) {
	if command == nil || command.Path == "" {
		return "", nil, errors.New("remote tool command is invalid")
	}
	var identifier [16]byte
	if _, err := rand.Read(identifier[:]); err != nil {
		return "", nil, err
	}
	id := hex.EncodeToString(identifier[:])
	path, args, directory, environment := command.Path, command.Args[1:], command.Dir, command.Env
	owner, cancel := context.WithCancel(context.Background())
	command = exec.CommandContext(owner, path, args...)
	command.Dir = directory
	command.Env = environment
	command.WaitDelay = time.Second
	tool := &managedTool{command: command, cancel: cancel, stop: make(chan struct{}), done: make(chan struct{}), tempDir: tempDir, stream: stream}
	if stream {
		input, err := command.StdinPipe()
		if err != nil {
			cancel()
			return "", nil, err
		}
		output, err := command.StdoutPipe()
		if err != nil {
			_ = input.Close()
			cancel()
			return "", nil, err
		}
		command.Stderr = io.Discard
		tool.input = input
		tool.output = make(chan toolOutput, 8)
		if err := command.Start(); err != nil {
			_ = input.Close()
			cancel()
			return "", nil, err
		}
		go tool.readOutput(output)
	} else {
		command.Stdin = nil
		command.Stdout = io.Discard
		command.Stderr = io.Discard
		if err := command.Start(); err != nil {
			cancel()
			return "", nil, err
		}
		go func() {
			tool.exitErr = command.Wait()
			close(tool.done)
		}()
	}
	r.mu.Lock()
	r.tools[id] = tool
	r.mu.Unlock()
	return id, tool, nil
}

func (t *managedTool) readOutput(output io.Reader) {
	defer close(t.output)
	defer close(t.done)
	chunk := make([]byte, 32<<10)
	for {
		count, err := output.Read(chunk)
		if count > 0 {
			value := toolOutput{data: append([]byte(nil), chunk[:count]...)}
			select {
			case t.output <- value:
			case <-t.stop:
				t.exitErr = t.command.Wait()
				return
			}
		}
		if err != nil {
			var waitErr error
			if !errors.Is(err, io.EOF) {
				waitErr = err
			}
			if processErr := t.command.Wait(); waitErr == nil && processErr != nil {
				waitErr = processErr
			}
			t.exitErr = waitErr
			select {
			case t.output <- toolOutput{eof: true, err: waitErr}:
			case <-t.stop:
			}
			return
		}
	}
}

func (t *managedTool) read(ctx context.Context) (toolOutput, error) {
	if !t.stream {
		return toolOutput{}, errors.New("remote tool does not expose a stream")
	}
	t.readMu.Lock()
	defer t.readMu.Unlock()
	select {
	case <-ctx.Done():
		return toolOutput{}, ctx.Err()
	case result, ok := <-t.output:
		if !ok {
			return toolOutput{eof: true}, nil
		}
		return result, nil
	}
}

func (t *managedTool) write(data []byte, closeInput bool) error {
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	if !t.stream || t.input == nil {
		return errors.New("remote tool does not accept input")
	}
	if len(data) > 64<<10 {
		return errors.New("remote tool input chunk exceeds the size limit")
	}
	for len(data) > 0 {
		count, err := t.input.Write(data)
		if err != nil {
			return err
		}
		data = data[count:]
	}
	if closeInput {
		if err := t.input.Close(); err != nil {
			return err
		}
		t.input = nil
	}
	return nil
}

func (t *managedTool) processError() error {
	select {
	case <-t.done:
		return t.exitErr
	default:
		return nil
	}
}

func (r *toolRegistry) get(id string) (*managedTool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	tool := r.tools[id]
	if tool == nil {
		return nil, errors.New("remote tool session is unavailable")
	}
	return tool, nil
}

func (r *toolRegistry) stop(id string) error {
	r.mu.Lock()
	tool := r.tools[id]
	delete(r.tools, id)
	r.mu.Unlock()
	if tool == nil {
		return nil
	}
	tool.stopOnce.Do(func() {
		close(tool.stop)
		tool.cancel()
		tool.writeMu.Lock()
		input := tool.input
		tool.input = nil
		tool.writeMu.Unlock()
		if input != nil {
			_ = input.Close()
		}
	})
	select {
	case <-tool.done:
	case <-time.After(2 * time.Second):
		if tool.command.Process != nil {
			_ = tool.command.Process.Kill()
		}
		<-tool.done
	}
	if tool.tempDir != "" {
		if err := os.RemoveAll(tool.tempDir); err != nil {
			return fmt.Errorf("remove remote tool directory: %w", err)
		}
	}
	return nil
}

func (r *toolRegistry) stopAll() {
	r.mu.Lock()
	ids := make([]string, 0, len(r.tools))
	for id := range r.tools {
		ids = append(ids, id)
	}
	r.mu.Unlock()
	for _, id := range ids {
		_ = r.stop(id)
	}
}
