package toolchain

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	godap "github.com/google/go-dap"
	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

const (
	maxHealthProbeHeaderLineBytes = 8 << 10  // 8 KiB per header line
	maxHealthProbeHeadersBytes    = 32 << 10 // 32 KiB total headers per frame
	maxHealthProbeMessageBytes    = 1 << 20  // 1 MiB safety bound per protocol frame body
	maxHealthProbeOutputBytes     = 64 << 10 // 64 KiB cap for stderr / version probe output
	maxHealthProbeFrames          = 32
	healthProbeShutdownWindow     = 1200 * time.Millisecond
	healthProbeExitGraceWindow    = 1000 * time.Millisecond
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
// actually start and speak its configured protocol (LSP initialize, DAP stdio
// or loopback TCP initialize, or CLI exit-0) using the tool's catalog
// LaunchArgs and ProbeTransport. Never accepts --help exit 0 or malformed
// frames or crashing servers as healthy.
func (m *Manager) verifyBinaryRuntimeHealth(ctx context.Context, binPath, stagingVenv string, spec ToolSpec, env []string, versionExitOK bool) error {
	if binPath == "" {
		return nil
	}
	kind := spec.HealthProbe
	if kind == "" {
		kind = HealthProbeCLI
	}
	transport := spec.ProbeTransport
	switch kind {
	case HealthProbeLSP:
		return probeLSPInitializeHealth(ctx, binPath, stagingVenv, spec, env)
	case HealthProbeDAP:
		if transport == ProbeTransportTCPDAP {
			return probeTCPDAPInitializeHealth(ctx, binPath, stagingVenv, spec, env)
		}
		return probeDAPInitializeHealth(ctx, binPath, stagingVenv, spec, env)
	default:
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

// runBoundedCommand executes a short-lived probe command in its own process
// group/job with bounded stdout/stderr capture, a unique per-probe envp
// session token (P2-1), and immediate bounded pipe+group+detached cleanup on
// context cancellation or early root exit (P2-05, P2-2), using zero-subprocess
// OS inspection without ever running unbounded context.Background() scans.
func runBoundedCommand(ctx context.Context, name string, args []string, env []string) ([]byte, error) {
	cmd := procutil.Command(name, args...)
	procutil.ConfigureProcessGroup(cmd)
	sentinel := procutil.PrepareSentinel(cmd)
	token := procutil.NewSessionToken()
	cmd.Env = procutil.InjectSessionToken(env, token)

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		sentinel.CloseOnStartError()
		return nil, err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		_ = stdoutPipe.Close()
		sentinel.CloseOnStartError()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdoutPipe.Close()
		_ = stderrPipe.Close()
		sentinel.CloseOnStartError()
		return nil, err
	}
	tree := procutil.AttachProcessTreeWithOptions(cmd, sentinel, token)
	cleanupBudget := func() time.Duration {
		budget := 120 * time.Millisecond
		if dl, ok := ctx.Deadline(); ok {
			rem := time.Until(dl)
			if rem <= 0 {
				return 25 * time.Millisecond
			}
			if rem < budget {
				budget = rem
			}
		}
		if budget < 25*time.Millisecond {
			budget = 25 * time.Millisecond
		}
		return budget
	}
	var killOnce sync.Once
	killFast := func() {
		killOnce.Do(func() {
			if tree != nil {
				_, _ = tree.KillGroupFastBounded(procutil.ProbeForceKillExitCode, cleanupBudget())
			}
			if cmd.Process != nil && runtime.GOOS != "windows" {
				_ = cmd.Process.Kill()
			}
		})
	}
	var handedOff atomic.Bool
	reapDetached := func() {
		if tree == nil {
			return
		}
		confirmed, _ := tree.KillBoundedConfirmed(cleanupBudget())
		if confirmed {
			return
		}
		// P2-A: Synchronous cleanup did not confirm complete tree termination
		// (e.g. slow proc enumeration timed out the 120ms budget, or signaled
		// descendants are still exiting). Hand off ownership of the live
		// ProcessTree handle to a bounded background reaper without closing
		// tree prematurely!
		if handedOff.CompareAndSwap(false, true) {
			go reapProcessTreeBackground(tree, 5*time.Second)
		}
	}
	var detachedOnce sync.Once
	killDetached := func() {
		detachedOnce.Do(reapDetached)
	}
	defer func() {
		killFast()
		if tree != nil && !handedOff.Load() {
			_ = tree.Close()
		}
	}()

	out := newBoundedLockedBuffer(maxHealthProbeOutputBytes)
	var pipeWG sync.WaitGroup
	pipeWG.Add(2)
	go func() {
		defer pipeWG.Done()
		_, _ = io.Copy(out, stdoutPipe)
	}()
	go func() {
		defer pipeWG.Done()
		_, _ = io.Copy(out, stderrPipe)
	}()

	waitCh := make(chan error, 1)
	go func() {
		pipeWG.Wait()
		waitCh <- cmd.Wait()
	}()

	select {
	case runErr := <-waitCh:
		// Root has already exited; run a single bounded KillBounded pass covering
		// both surviving same-group children (TestEightReap) and detached-session
		// helpers without running two sequential full-table scans!
		killOnce.Do(func() {})
		killDetached()
		return out.Bytes(), runErr
	case <-ctx.Done():
		killFast()
		_ = stdoutPipe.Close()
		_ = stderrPipe.Close()
		select {
		case <-waitCh:
		case <-time.After(100 * time.Millisecond):
		}
		killDetached()
		return out.Bytes(), ctx.Err()
	}
}

func reapProcessTreeBackground(tree *procutil.ProcessTree, maxBudget time.Duration) {
	if tree == nil {
		return
	}
	defer func() {
		_ = tree.Close()
	}()
	if maxBudget <= 0 {
		maxBudget = 5 * time.Second
	}
	// P2-02 & P2-1: Share ONE strict absolute deadline across all cleanup &
	// liveness checks (never calling unbounded AliveStatus or running past
	// maxBudget!), and allow each discovery pass the full remaining budget
	// (rem — NOT truncated to 2s!) so slow >2s /proc enumerations on Linux
	// (no kqueue) finish and discover detached children instead of aborting and
	// restarting every 2s!
	deadline := time.Now().Add(maxBudget)
	backoff := 25 * time.Millisecond
	for {
		rem := time.Until(deadline)
		if rem <= 0 {
			return
		}
		if confirmed, _ := tree.KillBoundedConfirmed(rem); confirmed {
			return
		}
		sleep := min(backoff, time.Until(deadline))
		if sleep <= 0 {
			return
		}
		time.Sleep(sleep)
		if backoff < 120*time.Millisecond {
			backoff *= 2
			if backoff > 120*time.Millisecond {
				backoff = 120 * time.Millisecond
			}
		}
	}
}

func runBinaryProbeCommand(ctx context.Context, binPath, stagingVenv string, env []string, args ...string) ([]byte, error) {
	out, err := runBoundedCommand(ctx, binPath, args, env)
	if err != nil && stagingVenv != "" && (errors.Is(err, syscall.ENOEXEC) || errors.Is(err, syscall.ENOENT)) {
		if interp := shebangInterpreterWithinDir(binPath, stagingVenv); interp != "" {
			interpArgs := append([]string{binPath}, args...)
			return runBoundedCommand(ctx, interp, interpArgs, env)
		}
	}
	return out, err
}

// lockedBuffer is a concurrency-safe bounded writer used to capture subprocess
// stdout/stderr without unbounded memory growth or data races.
type lockedBuffer struct {
	mu  sync.Mutex
	max int
	buf bytes.Buffer
}

func newBoundedLockedBuffer(limit int) *lockedBuffer {
	if limit <= 0 {
		limit = maxHealthProbeOutputBytes
	}
	return &lockedBuffer{max: limit}
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.max > 0 {
		rem := b.max - b.buf.Len()
		if rem > 0 {
			if len(p) > rem {
				_, _ = b.buf.Write(p[:rem])
			} else {
				_, _ = b.buf.Write(p)
			}
		}
		return len(p), nil
	}
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *lockedBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	cp := make([]byte, b.buf.Len())
	copy(cp, b.buf.Bytes())
	return cp
}

func startProtocolProbeProcess(ctx context.Context, exe string, args []string, stagingVenv string, env []string) (*execCmdHandle, error) {
	startOne := func(command string, cmdArgs []string) (*execCmdHandle, error) {
		c := procutil.CommandContext(ctx, command, cmdArgs...)
		procutil.ConfigureProcessGroup(c)
		// P2-06: Tag every protocol health-probe process with a unique session
		// token so even detached-session helper children spawned during probing
		// are cleaned up on ALL exit paths (including early non-zero exit!).
		token := procutil.NewSessionToken()
		c.Env = procutil.InjectSessionToken(env, token)
		c.WaitDelay = time.Second
		stdin, err := c.StdinPipe()
		if err != nil {
			return nil, err
		}
		// P1-F: Use explicit os.Pipe pairs for stdout and stderr so c.Wait()
		// tracks ONLY the main process exit (NEVER blocked waiting for stderr
		// EOF from an orphan helper child that inherited stderr!).
		outR, outW, err := os.Pipe()
		if err != nil {
			_ = stdin.Close()
			return nil, err
		}
		errR, errW, err := os.Pipe()
		if err != nil {
			_ = stdin.Close()
			_ = outR.Close()
			_ = outW.Close()
			return nil, err
		}
		c.Stdout = outW
		c.Stderr = errW
		stderr := newBoundedLockedBuffer(maxHealthProbeOutputBytes)
		if err := c.Start(); err != nil {
			_ = stdin.Close()
			_ = outR.Close()
			_ = outW.Close()
			_ = errR.Close()
			_ = errW.Close()
			return nil, err
		}
		_ = outW.Close()
		_ = errW.Close()
		go func() {
			_, _ = io.Copy(stderr, errR)
			_ = errR.Close()
		}()
		tree := procutil.AttachProcessTreeWithOptions(c, nil, token)
		bgSnapCtx, bgSnapCancel := context.WithCancel(ctx)
		waitCh := make(chan error, 1)
		var preReapSnapErr atomic.Pointer[error]
		go func() {
			// P2-B & P2-2: Block on exit WITHOUT reaping first (POSIX waitid
			// WNOWAIT) so root's PID/PGID stays kernel-pinned while we snapshot
			// any clean-env same-PGID helpers spawned immediately before exit
			// (e.g. inside DAP disconnect before immediate exit 0). Retry on
			// transient failure using remaining probe budget, and PERSIST any
			// unrecovered snapshot error so the caller fails instead of
			// silently succeeding with leaked helpers!
			if tree != nil && c.Process != nil && procutil.WaitExitedNoReap(c.Process.Pid) {
				snapBudget := 2 * time.Second
				snapParent := ctx
				if snapParent == nil || snapParent.Err() != nil {
					snapParent = context.Background()
					snapBudget = 500 * time.Millisecond
				}
				snapCtx, snapCancel := context.WithTimeout(snapParent, snapBudget)
				var lastSnapErr error
				backoff := 20 * time.Millisecond
				for attempt := range 4 {
					lastSnapErr = tree.SnapshotUnreapedTableDescendants(snapCtx)
					if lastSnapErr == nil {
						break
					}
					if attempt == 3 || snapCtx.Err() != nil {
						break
					}
					t := time.NewTimer(backoff)
					select {
					case <-t.C:
					case <-snapCtx.Done():
						t.Stop()
					}
					backoff *= 2
				}
				snapCancel()
				if lastSnapErr != nil {
					e := lastSnapErr
					preReapSnapErr.Store(&e)
				}
			}
			bgSnapCancel()
			waitCh <- c.Wait()
		}()
		h := &execCmdHandle{
			probeCtx:       ctx,
			stdin:          stdin,
			stdout:         outR,
			stderrR:        errR,
			stderr:         stderr,
			waitCh:         waitCh,
			preReapSnapErr: &preReapSnapErr,
			stopBgSnap:     bgSnapCancel,
			killFast: func() bool {
				// P2-4: Strictly kill ONLY the verified live main probe process
				// (returning true IFF the main process itself was still alive
				// and signaled by us — NEVER returning true for post-exit
				// auxiliary same-group descendant cleanup!).
				if tree != nil {
					terminated, kErr := tree.KillMainFastWithCode(procutil.ProbeForceKillExitCode)
					if kErr == nil || runtime.GOOS == "windows" {
						// On Windows, NEVER fall back to c.Process.Kill() which hardcodes
						// exit code 1 and bypasses ProbeForceKillExitCode (P2-5)!
						return terminated
					}
				}
				if c.Process != nil && runtime.GOOS != "windows" {
					return c.Process.Kill() == nil
				}
				return false
			},
			killGroup: func() {
				if tree != nil {
					_ = tree.Kill()
				}
				if c.Process != nil && runtime.GOOS != "windows" {
					_ = c.Process.Kill()
				}
			},
			snapshotTree: func(sctx context.Context) error {
				if tree == nil {
					return nil
				}
				return tree.SnapshotTableDescendantsBounded(sctx)
			},
			closeTree: func() {
				if tree != nil {
					_ = tree.Close()
				}
			},
		}
		if tree != nil {
			// P2-B: Continuously snapshot same-PGID/parent-child helpers while
			// the probe process runs so short-lived adapters that exit right
			// after disconnect cannot outrun teardown.
			go func() {
				ticker := time.NewTicker(25 * time.Millisecond)
				defer ticker.Stop()
				for {
					select {
					case <-bgSnapCtx.Done():
						return
					case <-ticker.C:
						if h.exited.Load() {
							return
						}
						_ = tree.SnapshotTableDescendantsBounded(bgSnapCtx)
					}
				}
			}()
		}
		return h, nil
	}
	h, err := startOne(exe, args)
	if err != nil && stagingVenv != "" && (errors.Is(err, syscall.ENOEXEC) || errors.Is(err, syscall.ENOENT)) {
		if interp := shebangInterpreterWithinDir(exe, stagingVenv); interp != "" {
			interpArgs := append([]string{exe}, args...)
			return startOne(interp, interpArgs)
		}
	}
	return h, err
}

type execCmdHandle struct {
	probeCtx            context.Context
	stdin               io.WriteCloser
	stdout              io.ReadCloser
	stderrR             io.Closer
	stderr              *lockedBuffer
	waitCh              chan error
	preReapSnapErr      *atomic.Pointer[error]
	stopBgSnap          func()
	killFast            func() bool
	killGroup           func()
	snapshotTree        func(context.Context) error
	closeTree           func()
	closeOnce           sync.Once
	exited              atomic.Bool
	probeForceKilled    atomic.Bool
	probeKillTerminated atomic.Bool
	exitErr             error
	exitMu              sync.Mutex
}

func (h *execCmdHandle) preReapErr() error {
	if h == nil || h.preReapSnapErr == nil {
		return nil
	}
	if p := h.preReapSnapErr.Load(); p != nil {
		return *p
	}
	return nil
}

// snapshotTreeWithRetry retries transient post-ack snapshot errors within
// probeCtx's remaining budget before propagating persistent failure (P2-2).
func (h *execCmdHandle) snapshotTreeWithRetry(ctx context.Context) error {
	if h == nil || h.snapshotTree == nil {
		return nil
	}
	var lastErr error
	backoff := 20 * time.Millisecond
	for attempt := range 4 {
		lastErr = h.snapshotTree(ctx)
		if lastErr == nil {
			return nil
		}
		if attempt == 3 || ctx.Err() != nil {
			break
		}
		t := time.NewTimer(backoff)
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
		}
		backoff *= 2
	}
	return lastErr
}

func (h *execCmdHandle) recordExit(err error) {
	h.exitMu.Lock()
	h.exitErr = err
	h.exitMu.Unlock()
	h.exited.Store(true)
}

var errProbeWaitTimeout = errors.New("process did not exit after kill")

// classifyProbeExitAbnormal distinguishes genuine spontaneous crashes (including
// natural exit(1), self-SIGTERM, unconfirmed Wait timeouts, ECHILD, and unknown
// errors, P1-5, P2-5, P2-D, P2-05) from an exit explicitly confirmed as the
// probe's own post-grace fast force-kill (killTerminated==true AND SIGKILL on
// Unix or ProbeForceKillExitCode "NIDK" on Windows).
func classifyProbeExitAbnormal(err error, forceKilled, killTerminated bool) bool {
	if err == nil {
		return false
	}
	// P2-5, P2-D, P2-05: Only err == nil OR an explicitly verified probe
	// force-kill (where our fast kill ACTUALLY signaled/terminated the target
	// AND the Wait status matches SIGKILL / ProbeForceKillExitCode) is non-abnormal!
	if errors.Is(err, errProbeWaitTimeout) {
		return true
	}
	if procutil.ExitWasNormalNonZero(err) {
		return true
	}
	if !forceKilled || !killTerminated {
		return true
	}
	return !procutil.ExitWasProbeForceKill(err)
}

// isProbeAbnormalExit reports whether err reflects an abnormal process exit.
func (h *execCmdHandle) isProbeAbnormalExit(err error) bool {
	return classifyProbeExitAbnormal(err, h.probeForceKilled.Load(), h.probeKillTerminated.Load())
}

func (h *execCmdHandle) closeAndWait(grace time.Duration) error {
	h.closeOnce.Do(func() {
		defer func() {
			if h.stopBgSnap != nil {
				h.stopBgSnap()
			}
			// P2-5 & P2-06: Unconditionally clean up the probe's process group
			// AND any detached-session helper processes carrying our token on
			// EVERY exit path (even after early non-zero exit of the main LSP!).
			if h.killGroup != nil {
				h.killGroup()
			}
			if h.closeTree != nil {
				h.closeTree()
			}
			if h.stderrR != nil {
				_ = h.stderrR.Close()
			}
		}()
		// P2-D & P2-B: While the main probe process is still alive (before closing
		// stdin triggers graceful exit), capture any clean-env same-PGID
		// auxiliary helpers using a generous bounded context (never 120ms!).
		if !h.exited.Load() && h.snapshotTree != nil {
			snapBudget := max(2*time.Second, grace)
			snapParent := h.probeCtx
			if snapParent == nil || snapParent.Err() != nil {
				snapParent = context.Background()
				snapBudget = max(250*time.Millisecond, grace)
			}
			snapCtx, snapCancel := context.WithTimeout(snapParent, snapBudget)
			_ = h.snapshotTree(snapCtx)
			snapCancel()
		}
		if h.stopBgSnap != nil {
			h.stopBgSnap()
		}
		_ = h.stdin.Close()
		_ = h.stdout.Close()
		if h.exited.Load() {
			return
		}
		// Check whether the main process already exited before starting the
		// grace timer (e.g. grace == 0 or main self-killed before closeAndWait).
		select {
		case err := <-h.waitCh:
			h.recordExit(err)
			return
		default:
		}
		t := time.NewTimer(grace)
		defer t.Stop()
		select {
		case err := <-h.waitCh:
			h.recordExit(err)
		case <-t.C:
			// Check whether the child already exited right as the grace timer fired
			// before invoking force-kill so a natural exit(1) or self-SIGKILL is
			// never misclassified (P2-4).
			select {
			case err := <-h.waitCh:
				h.recordExit(err)
				return
			default:
			}
			// P1-5 & P2-4: Send fast main-process force-kill FIRST (using
			// ProbeForceKillExitCode on Windows and single-PID verified SIGKILL
			// on Unix) and ONLY mark probeForceKilled/probeKillTerminated true
			// if WE actually terminated the live main process!
			mainKilledByUs := false
			if h.killFast != nil {
				mainKilledByUs = h.killFast()
			}
			h.probeKillTerminated.Store(mainKilledByUs)
			h.probeForceKilled.Store(mainKilledByUs)
			select {
			case err := <-h.waitCh:
				h.recordExit(err)
			case <-time.After(time.Second):
				h.recordExit(errProbeWaitTimeout)
			}
		}
	})
	h.exitMu.Lock()
	defer h.exitMu.Unlock()
	return h.exitErr
}

func writeFramedProtocolMessage(w io.Writer, body []byte) error {
	header := fmt.Sprintf("Content-Length: %d\r\n\r\n", len(body))
	if _, err := io.WriteString(w, header); err != nil {
		return err
	}
	_, err := w.Write(body)
	return err
}

// readBoundedHeaderLine reads a single '\n'-terminated header line capped at
// maxBytes so a malicious or broken process cannot exhaust memory via an
// endless line without newlines.
func readBoundedHeaderLine(r *bufio.Reader, maxBytes int) (string, int, error) {
	var buf []byte
	for {
		chunk, err := r.ReadSlice('\n')
		if len(buf)+len(chunk) > maxBytes {
			return "", len(buf) + len(chunk), fmt.Errorf("protocol header line exceeds %d bytes", maxBytes)
		}
		buf = append(buf, chunk...)
		if err == nil {
			return string(buf), len(buf), nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return "", len(buf), err
	}
}

func readFramedProtocolMessage(r *bufio.Reader) ([]byte, error) {
	contentLen := -1
	totalHeaderBytes := 0
	for {
		line, n, err := readBoundedHeaderLine(r, maxHealthProbeHeaderLineBytes)
		if err != nil {
			return nil, err
		}
		totalHeaderBytes += n
		if totalHeaderBytes > maxHealthProbeHeadersBytes {
			return nil, fmt.Errorf("protocol headers exceed %d bytes", maxHealthProbeHeadersBytes)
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
			if contentLen >= 0 {
				return nil, errors.New("duplicate Content-Length header in protocol frame")
			}
			cl, convErr := strconv.Atoi(strings.TrimSpace(v))
			if convErr != nil || cl <= 0 || cl > maxHealthProbeMessageBytes {
				return nil, fmt.Errorf("invalid Content-Length %q", strings.TrimSpace(v))
			}
			contentLen = cl
		}
	}
	body := make([]byte, contentLen)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, fmt.Errorf("incomplete protocol frame body: %w", err)
	}
	return body, nil
}

func isJSONObject(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) < 2 || trimmed[0] != '{' || trimmed[len(trimmed)-1] != '}' {
		return false
	}
	var obj map[string]json.RawMessage
	return json.Unmarshal(trimmed, &obj) == nil && obj != nil
}

func validateStrictLSPInitializeResponse(body []byte) (isInitResp bool, err error) {
	var msg struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  json.RawMessage `json:"result"`
		Error   json.RawMessage `json:"error"`
		Method  string          `json:"method"`
	}
	if err := json.Unmarshal(body, &msg); err != nil {
		return false, fmt.Errorf("invalid JSON-RPC response: %w", err)
	}
	trimmedID := bytes.TrimSpace(msg.ID)
	if len(trimmedID) == 0 && msg.Method != "" {
		return false, nil
	}
	if msg.Method != "" && !bytes.Equal(trimmedID, []byte("1")) {
		return false, nil
	}
	if msg.JSONRPC != "2.0" {
		return false, fmt.Errorf("LSP response must declare jsonrpc 2.0, got %q", msg.JSONRPC)
	}
	if !bytes.Equal(trimmedID, []byte("1")) {
		return false, fmt.Errorf("unexpected JSON-RPC response id %s (expected numeric 1)", string(trimmedID))
	}
	trimmedErr := bytes.TrimSpace(msg.Error)
	if len(trimmedErr) > 0 && !bytes.Equal(trimmedErr, []byte("null")) {
		return false, fmt.Errorf("LSP initialize returned error: %s", string(trimmedErr))
	}
	resTrim := bytes.TrimSpace(msg.Result)
	if !isJSONObject(resTrim) {
		return false, fmt.Errorf("LSP initialize result must be a JSON object, got %s", string(resTrim))
	}
	// P1-4: Validate typed capabilities field matching internal/lsp/client.go:
	// if `capabilities` is present, it MUST be a JSON object (reject false/array/etc.).
	var resMap map[string]json.RawMessage
	if err := json.Unmarshal(resTrim, &resMap); err != nil || resMap == nil {
		return false, fmt.Errorf("LSP initialize result is not a valid JSON object: %s", string(resTrim))
	}
	if capRaw, hasCap := resMap["capabilities"]; hasCap {
		if !isJSONObject(capRaw) {
			return false, fmt.Errorf("LSP initialize result.capabilities must be a JSON object, got %s", string(bytes.TrimSpace(capRaw)))
		}
	}
	return true, nil
}

func validateStrictDAPInitializeResponse(body []byte) (isInitResp bool, err error) {
	var msg struct {
		Type       string          `json:"type"`
		RequestSeq json.RawMessage `json:"request_seq"`
		Command    string          `json:"command"`
		Success    bool            `json:"success"`
		Message    string          `json:"message"`
		Body       json.RawMessage `json:"body"`
	}
	if err := json.Unmarshal(body, &msg); err != nil {
		return false, fmt.Errorf("invalid DAP response: %w", err)
	}
	if msg.Type == "event" {
		return false, nil
	}
	trimmedSeq := bytes.TrimSpace(msg.RequestSeq)
	if msg.Type != "response" || !bytes.Equal(trimmedSeq, []byte("1")) {
		return false, fmt.Errorf("unexpected DAP frame (type=%q request_seq=%s): %s", msg.Type, string(trimmedSeq), string(body))
	}
	if msg.Command != "initialize" {
		return false, fmt.Errorf("unexpected DAP response command %q (expected initialize)", msg.Command)
	}
	if !msg.Success {
		return false, fmt.Errorf("DAP initialize failed: %s", msg.Message)
	}
	// P1-4: If DAP response includes `body` (non-null), it MUST be a JSON object.
	bodyTrim := bytes.TrimSpace(msg.Body)
	if len(bodyTrim) > 0 && !bytes.Equal(bodyTrim, []byte("null")) && !isJSONObject(bodyTrim) {
		return false, fmt.Errorf("DAP initialize body must be a JSON object, got %s", string(bodyTrim))
	}
	// P1-E: Reuse the exact runtime `github.com/google/go-dap` decoder used by
	// internal/dap/client.go so schema mismatches (e.g. non-boolean capability
	// fields like supportsConfigurationDoneRequest: "yes") are caught at install!
	decoded, decErr := godap.DecodeProtocolMessage(body)
	if decErr != nil {
		return false, fmt.Errorf("DAP initialize failed runtime go-dap decode: %w", decErr)
	}
	initResp, ok := decoded.(*godap.InitializeResponse)
	if !ok || !initResp.Success {
		return false, fmt.Errorf("DAP initialize did not decode as successful InitializeResponse")
	}
	return true, nil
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

	br := bufio.NewReaderSize(h.stdout, 16*1024)
	type readRes struct {
		err error
	}
	initDone := make(chan readRes, 1)
	go func() {
		for range maxHealthProbeFrames {
			body, readErr := readFramedProtocolMessage(br)
			if readErr != nil {
				initDone <- readRes{err: readErr}
				return
			}
			ok, valErr := validateStrictLSPInitializeResponse(body)
			if valErr != nil {
				initDone <- readRes{err: valErr}
				return
			}
			if ok {
				initDone <- readRes{err: nil}
				return
			}
		}
		initDone <- readRes{err: errors.New("exceeded max LSP frames without initialize response")}
	}()

	select {
	case <-probeCtx.Done():
		return fmt.Errorf("%w: %s LSP initialize timed out", ErrInvalidExecutable, spec.ID)
	case r := <-initDone:
		if r.err != nil {
			stderrStr := strings.TrimSpace(h.stderr.String())
			if stderrStr != "" {
				return fmt.Errorf("%w: %s LSP health probe failed: %v (stderr: %s)", ErrInvalidExecutable, spec.ID, r.err, stderrStr)
			}
			return fmt.Errorf("%w: %s LSP health probe failed: %v", ErrInvalidExecutable, spec.ID, r.err)
		}
	}

	// P2-D & P2-B: Record any clean-env same-PGID auxiliary helpers spawned during
	// initialize while the main probe process is still alive, sharing probeCtx's
	// budget instead of a hard 120ms cap and propagating snapshot failures!
	if h.snapshotTree != nil {
		if snapErr := h.snapshotTree(probeCtx); snapErr != nil {
			return fmt.Errorf("%w: %s LSP process-tree snapshot failed after initialize: %w", ErrInvalidExecutable, spec.ID, snapErr)
		}
	}

	// P1-4: Follow the standard LSP lifecycle (`initialize` -> `initialized` ->
	// `shutdown` -> `exit`) and treat ANY spontaneous non-zero exit occurring
	// before probe-initiated kill (including delayed post-frame crashes ~300ms
	// after initialize) as probe failure!
	_ = writeFramedProtocolMessage(h.stdin, []byte(`{"jsonrpc":"2.0","method":"initialized","params":{}}`))
	_ = writeFramedProtocolMessage(h.stdin, []byte(`{"jsonrpc":"2.0","id":2,"method":"shutdown","params":null}`))

	type shutdownRes struct {
		err error
	}
	shutdownAck := make(chan shutdownRes, 1)
	go func() {
		for range 16 {
			body, rErr := readFramedProtocolMessage(br)
			if rErr != nil {
				return
			}
			var resp struct {
				ID    json.RawMessage `json:"id"`
				Error json.RawMessage `json:"error"`
			}
			if json.Unmarshal(body, &resp) == nil && bytes.Equal(bytes.TrimSpace(resp.ID), []byte("2")) {
				trimErr := bytes.TrimSpace(resp.Error)
				if len(trimErr) > 0 && !bytes.Equal(trimErr, []byte("null")) {
					shutdownAck <- shutdownRes{err: fmt.Errorf("LSP shutdown returned error: %s", string(trimErr))}
					return
				}
				shutdownAck <- shutdownRes{err: nil}
				return
			}
		}
	}()

	postTimer := time.NewTimer(healthProbeShutdownWindow)
	defer postTimer.Stop()
	select {
	case exitErr := <-h.waitCh:
		h.recordExit(exitErr)
		if exitErr != nil {
			return fmt.Errorf("%w: %s LSP exited abnormally after initialize: %w", ErrInvalidExecutable, spec.ID, exitErr)
		}
		if preErr := h.preReapErr(); preErr != nil {
			return fmt.Errorf("%w: %s LSP pre-reap process-tree snapshot failed: %w", ErrInvalidExecutable, spec.ID, preErr)
		}
		return nil
	case sr := <-shutdownAck:
		if sr.err != nil {
			return fmt.Errorf("%w: %s %v", ErrInvalidExecutable, spec.ID, sr.err)
		}
		// P2-3, P2-B & P2-2: Capture any clean-env same-PGID helpers spawned
		// inside the server's shutdown handler BEFORE sending exit (while root
		// is alive!), retrying transient errors and propagating failures!
		if snapErr := h.snapshotTreeWithRetry(probeCtx); snapErr != nil {
			return fmt.Errorf("%w: %s LSP process-tree snapshot failed before exit: %w", ErrInvalidExecutable, spec.ID, snapErr)
		}
		_ = writeFramedProtocolMessage(h.stdin, []byte(`{"jsonrpc":"2.0","method":"exit","params":null}`))
		grace := time.NewTimer(healthProbeExitGraceWindow)
		defer grace.Stop()
		select {
		case exitErr := <-h.waitCh:
			h.recordExit(exitErr)
			if exitErr != nil {
				return fmt.Errorf("%w: %s LSP exited abnormally during shutdown: %w", ErrInvalidExecutable, spec.ID, exitErr)
			}
			if preErr := h.preReapErr(); preErr != nil {
				return fmt.Errorf("%w: %s LSP pre-reap process-tree snapshot failed during shutdown: %w", ErrInvalidExecutable, spec.ID, preErr)
			}
		case <-grace.C:
		}
	case <-postTimer.C:
		// Server stayed alive across the full shutdown liveness window without
		// crashing; snapshot any helpers before sending exit and observing teardown.
		if snapErr := h.snapshotTreeWithRetry(probeCtx); snapErr != nil {
			return fmt.Errorf("%w: %s LSP process-tree snapshot failed after shutdown window: %w", ErrInvalidExecutable, spec.ID, snapErr)
		}
		_ = writeFramedProtocolMessage(h.stdin, []byte(`{"jsonrpc":"2.0","method":"exit","params":null}`))
	}
	// P1-5: Wait a clean 600ms post-EOF observation window before force-kill so
	// broken servers that crash with exit(1) at EOF+390ms are caught cleanly!
	if closeErr := h.closeAndWait(600 * time.Millisecond); h.isProbeAbnormalExit(closeErr) {
		return fmt.Errorf("%w: %s LSP exited abnormally during teardown: %w", ErrInvalidExecutable, spec.ID, closeErr)
	}
	if preErr := h.preReapErr(); preErr != nil {
		return fmt.Errorf("%w: %s LSP pre-reap process-tree snapshot failed during teardown: %w", ErrInvalidExecutable, spec.ID, preErr)
	}
	return nil
}

func runDAPHandshakeOverStream(probeCtx context.Context, spec ToolSpec, rw io.ReadWriter, h *execCmdHandle) error {
	initReq := []byte(`{"seq":1,"type":"request","command":"initialize","arguments":{"adapterID":"nativeidea","linesStartAt1":true,"columnsStartAt1":true,"pathFormat":"path"}}`)
	if err := writeFramedProtocolMessage(rw, initReq); err != nil {
		return fmt.Errorf("%w: %s DAP write initialize: %w", ErrInvalidExecutable, spec.ID, err)
	}

	br := bufio.NewReaderSize(rw, 16*1024)
	type readRes struct {
		err error
	}
	initDone := make(chan readRes, 1)
	go func() {
		for range maxHealthProbeFrames {
			body, readErr := readFramedProtocolMessage(br)
			if readErr != nil {
				initDone <- readRes{err: readErr}
				return
			}
			ok, valErr := validateStrictDAPInitializeResponse(body)
			if valErr != nil {
				initDone <- readRes{err: valErr}
				return
			}
			if ok {
				initDone <- readRes{err: nil}
				return
			}
		}
		initDone <- readRes{err: errors.New("exceeded max DAP frames without initialize response")}
	}()

	select {
	case <-probeCtx.Done():
		return fmt.Errorf("%w: %s DAP initialize timed out", ErrInvalidExecutable, spec.ID)
	case r := <-initDone:
		if r.err != nil {
			stderrStr := strings.TrimSpace(h.stderr.String())
			if stderrStr != "" {
				return fmt.Errorf("%w: %s DAP health probe failed: %v (stderr: %s)", ErrInvalidExecutable, spec.ID, r.err, stderrStr)
			}
			return fmt.Errorf("%w: %s DAP health probe failed: %v", ErrInvalidExecutable, spec.ID, r.err)
		}
	}

	// P2-D & P2-B: Synchronously snapshot clean-env same-PGID auxiliary helpers
	// right BEFORE sending disconnect (while root is guaranteed alive!), sharing
	// probeCtx's budget and propagating snapshot errors!
	if h.snapshotTree != nil {
		if snapErr := h.snapshotTree(probeCtx); snapErr != nil {
			return fmt.Errorf("%w: %s DAP process-tree snapshot failed before disconnect: %w", ErrInvalidExecutable, spec.ID, snapErr)
		}
	}

	// Send disconnect and observe the full shutdown liveness window before
	// probe-initiated kill so any spontaneous non-zero crash after initialize is caught.
	_ = writeFramedProtocolMessage(rw, []byte(`{"seq":2,"type":"request","command":"disconnect","arguments":{"restart":false}}`))
	disconnectAck := make(chan struct{}, 1)
	go func() {
		for range 8 {
			body, rErr := readFramedProtocolMessage(br)
			if rErr != nil {
				return
			}
			var resp struct {
				Type       string          `json:"type"`
				RequestSeq json.RawMessage `json:"request_seq"`
			}
			if json.Unmarshal(body, &resp) == nil && resp.Type == "response" && bytes.Equal(bytes.TrimSpace(resp.RequestSeq), []byte("2")) {
				disconnectAck <- struct{}{}
				return
			}
		}
	}()

	postTimer := time.NewTimer(healthProbeShutdownWindow)
	defer postTimer.Stop()
	select {
	case exitErr := <-h.waitCh:
		h.recordExit(exitErr)
		if exitErr != nil {
			return fmt.Errorf("%w: %s DAP exited abnormally after initialize: %w", ErrInvalidExecutable, spec.ID, exitErr)
		}
		if preErr := h.preReapErr(); preErr != nil {
			return fmt.Errorf("%w: %s DAP pre-reap process-tree snapshot failed: %w", ErrInvalidExecutable, spec.ID, preErr)
		}
		return nil
	case <-disconnectAck:
		// P2-3, P2-B & P2-2: Capture any clean-env same-PGID helpers spawned
		// inside the adapter's disconnect handler while root is still alive,
		// retrying transient errors and propagating persistent failures!
		if snapErr := h.snapshotTreeWithRetry(probeCtx); snapErr != nil {
			return fmt.Errorf("%w: %s DAP process-tree snapshot failed after disconnect: %w", ErrInvalidExecutable, spec.ID, snapErr)
		}
		grace := time.NewTimer(healthProbeExitGraceWindow)
		defer grace.Stop()
		select {
		case exitErr := <-h.waitCh:
			h.recordExit(exitErr)
			if exitErr != nil {
				return fmt.Errorf("%w: %s DAP exited abnormally during disconnect: %w", ErrInvalidExecutable, spec.ID, exitErr)
			}
			if preErr := h.preReapErr(); preErr != nil {
				return fmt.Errorf("%w: %s DAP pre-reap process-tree snapshot failed during disconnect: %w", ErrInvalidExecutable, spec.ID, preErr)
			}
		case <-grace.C:
		}
	case <-postTimer.C:
		if snapErr := h.snapshotTreeWithRetry(probeCtx); snapErr != nil {
			return fmt.Errorf("%w: %s DAP process-tree snapshot failed after disconnect window: %w", ErrInvalidExecutable, spec.ID, snapErr)
		}
	}
	if closeErr := h.closeAndWait(600 * time.Millisecond); h.isProbeAbnormalExit(closeErr) {
		return fmt.Errorf("%w: %s DAP exited abnormally during teardown: %w", ErrInvalidExecutable, spec.ID, closeErr)
	}
	if preErr := h.preReapErr(); preErr != nil {
		return fmt.Errorf("%w: %s DAP pre-reap process-tree snapshot failed during teardown: %w", ErrInvalidExecutable, spec.ID, preErr)
	}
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

	rw := struct {
		io.Reader
		io.Writer
	}{Reader: h.stdout, Writer: h.stdin}
	return runDAPHandshakeOverStream(probeCtx, spec, rw, h)
}

func parseLoopbackListenAddr(line string) (string, bool) {
	lower := strings.ToLower(line)
	idx := strings.Index(lower, "listening at:")
	if idx < 0 {
		return "", false
	}
	rest := strings.TrimSpace(line[idx+len("listening at:"):])
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return "", false
	}
	addr := strings.TrimRight(fields[0], ".,;")
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil || !isLoopbackHost(host) {
		return "", false
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return "", false
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), true
}

// probeTCPDAPInitializeHealth launches a TCP-transport DAP server such as Delve
// (`dlv dap --listen=127.0.0.1:0`), parses its announced loopback listen address,
// dials loopback TCP, and performs a strict DAP initialize handshake.
func probeTCPDAPInitializeHealth(ctx context.Context, binPath, stagingVenv string, spec ToolSpec, env []string) error {
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	args := append([]string(nil), spec.LaunchArgs...)
	if len(args) == 0 {
		args = []string{"dap"}
	}
	hasListen := false
	for _, a := range args {
		if a == "--listen" || strings.HasPrefix(a, "--listen=") {
			hasListen = true
			break
		}
	}
	if !hasListen {
		args = append(args, "--listen=127.0.0.1:0")
	}

	h, err := startProtocolProbeProcess(probeCtx, binPath, args, stagingVenv, env)
	if err != nil {
		return fmt.Errorf("%w: %s TCP DAP startup failed: %w", ErrInvalidExecutable, spec.ID, err)
	}
	defer func() {
		_ = h.closeAndWait(500 * time.Millisecond)
	}()

	type addrRes struct {
		addr string
		err  error
	}
	addrCh := make(chan addrRes, 1)
	go func() {
		br := bufio.NewReaderSize(h.stdout, 8*1024)
		for range 64 {
			line, _, readErr := readBoundedHeaderLine(br, maxHealthProbeHeaderLineBytes)
			if addr, ok := parseLoopbackListenAddr(line); ok {
				addrCh <- addrRes{addr: addr}
				return
			}
			if readErr != nil {
				addrCh <- addrRes{err: readErr}
				return
			}
		}
		addrCh <- addrRes{err: errors.New("TCP DAP server did not announce loopback listen address")}
	}()

	var listenAddr string
	select {
	case <-probeCtx.Done():
		return fmt.Errorf("%w: %s TCP DAP listen timed out", ErrInvalidExecutable, spec.ID)
	case exitErr := <-h.waitCh:
		h.recordExit(exitErr)
		return fmt.Errorf("%w: %s TCP DAP exited before listening: %w", ErrInvalidExecutable, spec.ID, exitErr)
	case r := <-addrCh:
		if r.err != nil || r.addr == "" {
			stderrStr := strings.TrimSpace(h.stderr.String())
			if stderrStr != "" {
				return fmt.Errorf("%w: %s TCP DAP listen failed: %v (stderr: %s)", ErrInvalidExecutable, spec.ID, r.err, stderrStr)
			}
			return fmt.Errorf("%w: %s TCP DAP listen failed: %v", ErrInvalidExecutable, spec.ID, r.err)
		}
		listenAddr = r.addr
	}

	var dialer net.Dialer
	conn, err := dialer.DialContext(probeCtx, "tcp", listenAddr)
	if err != nil {
		return fmt.Errorf("%w: %s TCP DAP connect %s failed: %w", ErrInvalidExecutable, spec.ID, listenAddr, err)
	}
	defer conn.Close()
	if dl, ok := probeCtx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	return runDAPHandshakeOverStream(probeCtx, spec, conn, h)
}
