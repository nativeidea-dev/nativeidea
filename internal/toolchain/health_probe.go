package toolchain

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

const (
	maxHealthProbeMessageBytes = 1 << 20 // 1 MiB safety bound per protocol frame
	maxHealthProbeFrames       = 32
)

// discoverBinaryVersion performs optional best-effort version discovery via
// spec.VersionArgs while rejecting clear runtime crashes (ModuleNotFoundError,
// ImportError, missing shared libraries, segfaults, silent non-zero exits).
// Version discovery is strictly decoupled from verifyBinaryRuntimeHealth.
func (m *Manager) discoverBinaryVersion(ctx context.Context, binPath, stagingVenv string, spec ToolSpec, env []string) (version string, exitOK bool, err error) {
	if binPath == "" || spec.NoVersionFlag || len(spec.VersionArgs) == 0 {
		return "", false, nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	out, runErr := runBinaryProbeCommand(probeCtx, binPath, stagingVenv, env, spec.VersionArgs...)
	if runErr == nil {
		if hasEntrypointRuntimeCrashOutput(out) {
			return "", false, fmt.Errorf("%w: %s entrypoint reported runtime error during version probe: %s", ErrInvalidExecutable, spec.ID, strings.TrimSpace(string(out)))
		}
		return parseVersionFromOutput(out), true, nil
	}
	if ctx.Err() != nil {
		return "", false, ctx.Err()
	}
	if isEntrypointRuntimeCrash(runErr, out) || !isUnsupportedVersionFlagOutput(out) {
		return "", false, fmt.Errorf("%w: %s entrypoint version probe failed: %w", ErrInvalidExecutable, spec.ID, formatSubprocessError(runErr, out))
	}
	return "", false, nil
}

// verifyBinaryRuntimeHealth validates that an installed package entrypoint can
// actually start and speak its configured protocol (LSP initialize, DAP
// initialize, or CLI exit-0) using the tool's catalog LaunchArgs. Never accepts
// `--help` exit 0 or malformed/unframed `Content-Length:` output as healthy.
func (m *Manager) verifyBinaryRuntimeHealth(ctx context.Context, binPath, stagingVenv string, spec ToolSpec, env []string, versionExitOK bool) error {
	if binPath == "" {
		return nil
	}
	kind := spec.HealthProbe
	if kind == "" {
		kind = HealthProbeCLI
	}
	switch kind {
	case HealthProbeLSP:
		return probeLSPInitializeHealth(ctx, binPath, stagingVenv, spec, env)
	case HealthProbeDAP:
		return probeDAPInitializeHealth(ctx, binPath, stagingVenv, spec, env)
	default:
		// Non-server CLI tools MUST exit 0 on VersionArgs (or explicit LaunchArgs).
		if versionExitOK {
			return nil
		}
		if len(spec.LaunchArgs) > 0 {
			probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			out, err := runBinaryProbeCommand(probeCtx, binPath, stagingVenv, env, spec.LaunchArgs...)
			if err == nil && !hasEntrypointRuntimeCrashOutput(out) {
				return nil
			}
			return fmt.Errorf("%w: %s CLI health probe failed: %w", ErrInvalidExecutable, spec.ID, formatSubprocessError(err, out))
		}
		return fmt.Errorf("%w: %s CLI entrypoint did not succeed on version probe", ErrInvalidExecutable, spec.ID)
	}
}

func runBinaryProbeCommand(ctx context.Context, binPath, stagingVenv string, env []string, args ...string) ([]byte, error) {
	cmd := procutil.CommandContext(ctx, binPath, args...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil && stagingVenv != "" && errors.Is(err, syscall.ENOEXEC) {
		if interp := shebangInterpreterWithinDir(binPath, stagingVenv); interp != "" {
			interpArgs := append([]string{binPath}, args...)
			retry := procutil.CommandContext(ctx, interp, interpArgs...)
			retry.Env = env
			return retry.CombinedOutput()
		}
	}
	return out, err
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func startProtocolProbeProcess(ctx context.Context, exe string, args []string, stagingVenv string, env []string) (cmd *execCmdHandle, err error) {
	startOne := func(command string, cmdArgs []string) (*execCmdHandle, error) {
		c := procutil.CommandContext(ctx, command, cmdArgs...)
		c.Env = env
		c.WaitDelay = time.Second
		stdin, err := c.StdinPipe()
		if err != nil {
			return nil, err
		}
		stdout, err := c.StdoutPipe()
		if err != nil {
			_ = stdin.Close()
			return nil, err
		}
		stderr := &lockedBuffer{}
		c.Stderr = stderr
		if err := c.Start(); err != nil {
			_ = stdin.Close()
			_ = stdout.Close()
			return nil, err
		}
		waitCh := make(chan error, 1)
		go func() {
			waitCh <- c.Wait()
		}()
		return &execCmdHandle{
			stdin:  stdin,
			stdout: stdout,
			stderr: stderr,
			waitCh: waitCh,
			kill: func() {
				if c.Process != nil {
					_ = c.Process.Kill()
				}
			},
		}, nil
	}
	h, err := startOne(exe, args)
	if err != nil && stagingVenv != "" && errors.Is(err, syscall.ENOEXEC) {
		if interp := shebangInterpreterWithinDir(exe, stagingVenv); interp != "" {
			interpArgs := append([]string{exe}, args...)
			return startOne(interp, interpArgs)
		}
	}
	return h, err
}

type execCmdHandle struct {
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr *lockedBuffer
	waitCh chan error
	kill   func()
}

func (h *execCmdHandle) closeAndWait(grace time.Duration) error {
	_ = h.stdin.Close()
	_ = h.stdout.Close()
	t := time.NewTimer(grace)
	defer t.Stop()
	select {
	case err := <-h.waitCh:
		return err
	case <-t.C:
		h.kill()
		select {
		case err := <-h.waitCh:
			return err
		case <-time.After(time.Second):
			return errors.New("process did not exit after kill")
		}
	}
}

func writeFramedProtocolMessage(w io.Writer, body []byte) error {
	header := fmt.Sprintf("Content-Length: %d\r\n\r\n", len(body))
	if _, err := io.WriteString(w, header); err != nil {
		return err
	}
	_, err := w.Write(body)
	return err
}

func readFramedProtocolMessage(r *bufio.Reader) ([]byte, error) {
	contentLen := -1
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed == "" {
			if contentLen < 0 {
				return nil, errors.New("protocol frame missing Content-Length header")
			}
			break
		}
		k, v, ok := strings.Cut(trimmed, ":")
		if !ok {
			return nil, fmt.Errorf("malformed protocol header line %q", trimmed)
		}
		if strings.EqualFold(strings.TrimSpace(k), "Content-Length") {
			n, convErr := strconv.Atoi(strings.TrimSpace(v))
			if convErr != nil || n <= 0 || n > maxHealthProbeMessageBytes {
				return nil, fmt.Errorf("invalid Content-Length %q", strings.TrimSpace(v))
			}
			contentLen = n
		}
	}
	body := make([]byte, contentLen)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, fmt.Errorf("incomplete protocol frame body: %w", err)
	}
	return body, nil
}

func probeLSPInitializeHealth(ctx context.Context, binPath, stagingVenv string, spec ToolSpec, env []string) error {
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	h, err := startProtocolProbeProcess(probeCtx, binPath, spec.LaunchArgs, stagingVenv, env)
	if err != nil {
		return fmt.Errorf("%w: %s LSP startup failed: %w", ErrInvalidExecutable, spec.ID, err)
	}
	defer func() {
		_ = h.closeAndWait(500 * time.Millisecond)
	}()

	initReq := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"processId":null,"rootUri":null,"capabilities":{}}}`)
	if err := writeFramedProtocolMessage(h.stdin, initReq); err != nil {
		return fmt.Errorf("%w: %s LSP write initialize: %w", ErrInvalidExecutable, spec.ID, err)
	}

	type readRes struct {
		err error
	}
	done := make(chan readRes, 1)
	go func() {
		br := bufio.NewReaderSize(h.stdout, 16*1024)
		for range maxHealthProbeFrames {
			body, readErr := readFramedProtocolMessage(br)
			if readErr != nil {
				done <- readRes{err: readErr}
				return
			}
			var msg struct {
				JSONRPC string          `json:"jsonrpc"`
				ID      json.RawMessage `json:"id"`
				Result  json.RawMessage `json:"result"`
				Error   json.RawMessage `json:"error"`
				Method  string          `json:"method"`
			}
			if err := json.Unmarshal(body, &msg); err != nil {
				done <- readRes{err: fmt.Errorf("invalid JSON-RPC response: %w", err)}
				return
			}
			// Ignore server-initiated notifications (e.g. window/logMessage) while waiting for id=1.
			if len(bytes.TrimSpace(msg.ID)) == 0 && msg.Method != "" {
				continue
			}
			idStr := strings.TrimSpace(string(msg.ID))
			if idStr != "1" && idStr != `"1"` {
				if msg.Method != "" {
					continue
				}
				done <- readRes{err: fmt.Errorf("unexpected JSON-RPC response without matching id=1: %s", string(body))}
				return
			}
			if len(bytes.TrimSpace(msg.Error)) > 0 && string(bytes.TrimSpace(msg.Error)) != "null" {
				done <- readRes{err: fmt.Errorf("LSP initialize returned error: %s", string(msg.Error))}
				return
			}
			resTrim := bytes.TrimSpace(msg.Result)
			if len(resTrim) == 0 || string(resTrim) == "null" {
				done <- readRes{err: fmt.Errorf("LSP initialize returned empty/null result: %s", string(body))}
				return
			}
			done <- readRes{err: nil}
			return
		}
		done <- readRes{err: errors.New("exceeded max LSP frames without initialize response")}
	}()

	select {
	case <-probeCtx.Done():
		return fmt.Errorf("%w: %s LSP initialize timed out", ErrInvalidExecutable, spec.ID)
	case r := <-done:
		if r.err != nil {
			stderrStr := strings.TrimSpace(h.stderr.String())
			if stderrStr != "" {
				return fmt.Errorf("%w: %s LSP health probe failed: %v (stderr: %s)", ErrInvalidExecutable, spec.ID, r.err, stderrStr)
			}
			return fmt.Errorf("%w: %s LSP health probe failed: %v", ErrInvalidExecutable, spec.ID, r.err)
		}
	}

	// Verify the server did not already crash with non-zero exit right after printing a bogus frame.
	select {
	case exitErr := <-h.waitCh:
		if exitErr != nil {
			return fmt.Errorf("%w: %s LSP exited non-zero during initialize: %w", ErrInvalidExecutable, spec.ID, exitErr)
		}
		return nil
	default:
	}

	// Cleanly send LSP shutdown + exit.
	_ = writeFramedProtocolMessage(h.stdin, []byte(`{"jsonrpc":"2.0","id":2,"method":"shutdown","params":null}`))
	_ = writeFramedProtocolMessage(h.stdin, []byte(`{"jsonrpc":"2.0","method":"exit","params":null}`))
	return nil
}

func probeDAPInitializeHealth(ctx context.Context, binPath, stagingVenv string, spec ToolSpec, env []string) error {
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	exe := binPath
	args := spec.LaunchArgs
	if spec.ID == "debugpy" && stagingVenv != "" {
		venvPy := filepath.Join(stagingVenv, "bin", "python")
		if runtime.GOOS == "windows" {
			venvPy = filepath.Join(stagingVenv, "Scripts", "python.exe")
		}
		if isExecutableFile(venvPy) {
			exe = venvPy
			args = []string{"-m", "debugpy.adapter"}
		}
	}

	h, err := startProtocolProbeProcess(probeCtx, exe, args, stagingVenv, env)
	if err != nil {
		return fmt.Errorf("%w: %s DAP startup failed: %w", ErrInvalidExecutable, spec.ID, err)
	}
	defer func() {
		_ = h.closeAndWait(500 * time.Millisecond)
	}()

	initReq := []byte(`{"seq":1,"type":"request","command":"initialize","arguments":{"adapterID":"nativeidea","linesStartAt1":true,"columnsStartAt1":true,"pathFormat":"path"}}`)
	if err := writeFramedProtocolMessage(h.stdin, initReq); err != nil {
		return fmt.Errorf("%w: %s DAP write initialize: %w", ErrInvalidExecutable, spec.ID, err)
	}

	type readRes struct {
		err error
	}
	done := make(chan readRes, 1)
	go func() {
		br := bufio.NewReaderSize(h.stdout, 16*1024)
		for range maxHealthProbeFrames {
			body, readErr := readFramedProtocolMessage(br)
			if readErr != nil {
				done <- readRes{err: readErr}
				return
			}
			var msg struct {
				Type       string `json:"type"`
				RequestSeq int    `json:"request_seq"`
				Command    string `json:"command"`
				Success    bool   `json:"success"`
				Message    string `json:"message"`
			}
			if err := json.Unmarshal(body, &msg); err != nil {
				done <- readRes{err: fmt.Errorf("invalid DAP response: %w", err)}
				return
			}
			if msg.Type == "event" {
				continue
			}
			if msg.Type != "response" || msg.RequestSeq != 1 {
				done <- readRes{err: fmt.Errorf("unexpected DAP frame (type=%q request_seq=%d): %s", msg.Type, msg.RequestSeq, string(body))}
				return
			}
			if !msg.Success {
				done <- readRes{err: fmt.Errorf("DAP initialize failed: %s", msg.Message)}
				return
			}
			done <- readRes{err: nil}
			return
		}
		done <- readRes{err: errors.New("exceeded max DAP frames without initialize response")}
	}()

	select {
	case <-probeCtx.Done():
		return fmt.Errorf("%w: %s DAP initialize timed out", ErrInvalidExecutable, spec.ID)
	case r := <-done:
		if r.err != nil {
			stderrStr := strings.TrimSpace(h.stderr.String())
			if stderrStr != "" {
				return fmt.Errorf("%w: %s DAP health probe failed: %v (stderr: %s)", ErrInvalidExecutable, spec.ID, r.err, stderrStr)
			}
			return fmt.Errorf("%w: %s DAP health probe failed: %v", ErrInvalidExecutable, spec.ID, r.err)
		}
	}

	select {
	case exitErr := <-h.waitCh:
		if exitErr != nil {
			return fmt.Errorf("%w: %s DAP exited non-zero during initialize: %w", ErrInvalidExecutable, spec.ID, exitErr)
		}
		return nil
	default:
	}

	_ = writeFramedProtocolMessage(h.stdin, []byte(`{"seq":2,"type":"request","command":"disconnect","arguments":{"terminateDebuggee":false}}`))
	return nil
}
