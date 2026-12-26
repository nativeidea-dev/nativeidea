package lsp

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
	"github.com/nativeidea-dev/nativeidea/internal/toolpath"
)

// SessionState describes the lifecycle state of a managed LSP Session.
type SessionState string

const (
	StateStopped  SessionState = "stopped"
	StateStarting SessionState = "starting"
	StateRunning  SessionState = "running"
	StateIdle     SessionState = "idle"
	StateFailed   SessionState = "failed"
)

// StreamOpener opens a new LSP transport stream for a session (either a local
// stdio child process or a remote stream such as nativeidea-server).
type StreamOpener func(ctx context.Context) (io.ReadWriteCloser, func(), error)

// SessionOptions configures trust gating, restart backoff, and idle unload.
type SessionOptions struct {
	Root            string
	Spec            ServerSpec
	Executable      string
	Args            []string
	Env             []string
	ManagedToolsDir string
	Trusted         func() bool
	StreamOpener    StreamOpener // Optional custom opener (used for remote streams & tests)
	Hooks           ClientHooks
	// InitialConfiguration, when non-nil, returns workspace/didChangeConfiguration settings
	// pushed immediately after initialize/initialized (e.g. Python interpreter config).
	InitialConfiguration func() any

	InitialBackoff time.Duration
	MaxBackoff     time.Duration
	MaxRestarts    int
	BackoffWindow  time.Duration
	IdleTimeout    time.Duration

	// AcquireResources, when non-nil, is called right before spawning a child
	// process for a session generation and returns an idempotent release function
	// invoked ONLY after that exact generation's child process has exited.
	AcquireResources func() func()

	OnStateChange func(serverID string, state SessionState, err error)
}

type stdioStream struct {
	io.Reader
	io.WriteCloser
	closeExtra func() error
}

func (s stdioStream) Close() error {
	err1 := s.WriteCloser.Close()
	var err2 error
	if s.closeExtra != nil {
		err2 = s.closeExtra()
	}
	return errors.Join(err1, err2)
}

var sessionInstanceSeq atomic.Uint64

// Session manages the full lifecycle of a single language server: trust gating,
// crash restart with bounded backoff, configurable idle unload, document
// re-synchronization after restart, and bounded log history.
type Session struct {
	opts       SessionOptions
	instanceID uint64

	mu             sync.Mutex
	state          SessionState
	startingCh     chan struct{}
	startingCancel context.CancelFunc
	procExitDone   chan struct{}
	stopCh         chan struct{}
	client         *Client
	stopProc       func()
	intentional    bool
	restarts       []time.Time
	lastActivity   time.Time
	idleTimer      *time.Timer
	trackedDocs    map[string]OpenDocument
	logs           []string
	lastErr        error
	generation     uint64
}

const maxLogEntries = 200

// NewSession constructs a Session in StateStopped. Call EnsureStarted to start on demand.
func NewSession(opts SessionOptions) *Session {
	opts.Spec = opts.Spec.Normalize()
	if opts.InitialBackoff <= 0 {
		opts.InitialBackoff = 500 * time.Millisecond
	}
	if opts.MaxBackoff <= 0 {
		opts.MaxBackoff = 15 * time.Second
	}
	if opts.MaxRestarts <= 0 {
		opts.MaxRestarts = 5
	}
	if opts.BackoffWindow <= 0 {
		opts.BackoffWindow = 3 * time.Minute
	}
	return &Session{
		opts:        opts,
		instanceID:  sessionInstanceSeq.Add(1),
		state:       StateStopped,
		trackedDocs: make(map[string]OpenDocument),
	}
}

// InstanceID returns the unique monotonic identifier of this Session instance.
func (s *Session) InstanceID() uint64 {
	if s == nil {
		return 0
	}
	return s.instanceID
}

// Spec returns the session's ServerSpec.
func (s *Session) Spec() ServerSpec { return s.opts.Spec }

// Executable returns the resolved executable path configured for this session.
func (s *Session) Executable() string { return s.opts.Executable }

// Args returns a copy of the CLI arguments configured for this session.
func (s *Session) Args() []string { return slices.Clone(s.opts.Args) }

// Env returns a copy of the extra environment variables configured for this session.
func (s *Session) Env() []string { return slices.Clone(s.opts.Env) }

// NotifyConfiguration sends workspace/didChangeConfiguration to the running client, if any.
func (s *Session) NotifyConfiguration(ctx context.Context, settings any) error {
	client := s.Client()
	if client == nil {
		return nil
	}
	s.Touch()
	return client.DidChangeConfiguration(ctx, settings)
}

// State returns the current SessionState and last error.
func (s *Session) State() (SessionState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state, s.lastErr
}

// Logs returns a copy of recent log lines for this server session.
func (s *Session) Logs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.logs)
}

func (s *Session) appendLog(line string) {
	if line == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.logs) >= maxLogEntries {
		s.logs = append(s.logs[1:], line)
	} else {
		s.logs = append(s.logs, line)
	}
}

func (s *Session) isTrusted() bool {
	if s.opts.Trusted == nil {
		return true
	}
	return s.opts.Trusted()
}

// EnsureStarted starts the language server if not already running, enforcing
// Project Trust before launching any external binary. Concurrent callers wait
// on a single in-flight startup instead of spawning duplicate processes.
func (s *Session) EnsureStarted(ctx context.Context) (*Client, error) {
	if !s.isTrusted() {
		s.appendLog("blocked start: project is untrusted (Restricted Mode)")
		return nil, ErrUntrustedProject
	}

	for {
		s.mu.Lock()
		if s.client != nil && s.state == StateRunning {
			client := s.client
			s.touchLocked()
			s.mu.Unlock()
			return client, nil
		}
		if s.state == StateStarting && s.startingCh != nil {
			ch := s.startingCh
			s.mu.Unlock()
			select {
			case <-ch:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if s.state == StateFailed {
			err := s.lastErr
			s.mu.Unlock()
			if err == nil {
				err = ErrServerStopped
			}
			return nil, err
		}
		s.intentional = false
		s.state = StateStarting
		ch := make(chan struct{})
		s.startingCh = ch
		s.generation++
		gen := s.generation
		s.mu.Unlock()
		s.notifyState(StateStarting, nil)

		client, err := s.startGeneration(ctx, gen)
		s.mu.Lock()
		if s.startingCh == ch {
			s.startingCh = nil
		}
		close(ch)
		s.mu.Unlock()
		return client, err
	}
}

func (s *Session) startGeneration(ctx context.Context, gen uint64) (*Client, error) {
	if !s.isTrusted() {
		s.setState(StateStopped, ErrUntrustedProject)
		return nil, ErrUntrustedProject
	}

	var releaseGen func()
	if s.opts.AcquireResources != nil {
		releaseGen = s.opts.AcquireResources()
	}

	initCtx, initCancel := context.WithCancel(ctx)
	opener := s.opts.StreamOpener
	if opener == nil {
		opener = s.openStdioProcess
	}
	stream, rawCleanup, err := opener(initCtx)
	if err != nil {
		initCancel()
		if releaseGen != nil {
			releaseGen()
		}
		// P2-07: Check generation under lock before emitting StateFailed so a
		// late-failing old opener can NEVER overwrite a newer healthy generation.
		s.mu.Lock()
		superseded := s.generation != gen || s.intentional
		if !superseded {
			s.state = StateFailed
			s.lastErr = err
		}
		s.mu.Unlock()
		if superseded {
			return nil, ErrServerStopped
		}
		s.appendLog("start failed: " + err.Error())
		s.notifyState(StateFailed, err)
		return nil, err
	}

	procExitDone := make(chan struct{})
	var releaseOnce sync.Once
	cleanupAndRelease := func() {
		releaseOnce.Do(func() {
			if rawCleanup != nil {
				rawCleanup()
			}
			if releaseGen != nil {
				releaseGen()
			}
			close(procExitDone)
		})
	}

	// Register process cancel/cleanup handles BEFORE awaiting initialize so Stop
	// or RevokeTrust mid-initialize always tears down the spawned process and
	// waits for cmd.Wait() before releasing this generation's shared refs.
	s.mu.Lock()
	if s.generation != gen || s.intentional || !s.isTrusted() {
		s.mu.Unlock()
		initCancel()
		_ = stream.Close()
		cleanupAndRelease()
		return nil, ErrServerStopped
	}
	s.startingCancel = initCancel
	s.stopProc = cleanupAndRelease
	s.procExitDone = procExitDone
	s.mu.Unlock()

	hooks := s.opts.Hooks
	origLog := hooks.OnLogMessage
	hooks.OnLogMessage = func(serverID, msg string) {
		s.appendLog(msg)
		if origLog != nil {
			origLog(serverID, msg)
		}
	}

	client, err := StartClient(initCtx, s.opts.Root, s.opts.Spec, stream, hooks)
	initCancel()
	if err != nil {
		s.mu.Lock()
		wasStopped := s.generation != gen || s.intentional
		if s.generation == gen {
			s.startingCancel = nil
			s.stopProc = nil
			s.procExitDone = nil
		}
		s.mu.Unlock()

		cleanupAndRelease()

		if wasStopped {
			return nil, ErrServerStopped
		}
		if ctx.Err() != nil {
			s.appendLog("initialize canceled: " + err.Error())
			s.setState(StateStopped, nil)
			return nil, err
		}
		s.appendLog("initialize failed: " + err.Error())
		s.setState(StateFailed, err)
		return nil, err
	}

	s.mu.Lock()
	if s.generation != gen || s.intentional || !s.isTrusted() {
		s.mu.Unlock()
		_ = client.Close()
		cleanupAndRelease()
		return nil, ErrServerStopped
	}
	s.client = client
	s.stopProc = cleanupAndRelease
	s.startingCancel = nil
	s.procExitDone = procExitDone
	s.state = StateRunning
	s.lastErr = nil
	if s.stopCh == nil {
		s.stopCh = make(chan struct{})
	}
	stopCh := s.stopCh
	docs := make([]OpenDocument, 0, len(s.trackedDocs))
	for _, d := range s.trackedDocs {
		docs = append(docs, d)
	}
	s.touchLocked()
	s.mu.Unlock()

	s.appendLog(fmt.Sprintf("started %s (encoding=%s)", s.opts.Spec.ID, client.PositionEncoding()))
	s.notifyState(StateRunning, nil)

	// Push initial workspace configuration if configured (e.g. Python interpreter paths).
	if s.opts.InitialConfiguration != nil {
		if cfg := s.opts.InitialConfiguration(); cfg != nil {
			_ = client.DidChangeConfiguration(ctx, cfg)
		}
	}

	// Re-sync any previously open documents onto the fresh server.
	for _, doc := range docs {
		_ = client.DidOpen(ctx, doc.URI, doc.LanguageID, doc.Revision, doc.Text)
	}

	go s.watchDisconnect(client, cleanupAndRelease, gen, stopCh)
	return client, nil
}

func (s *Session) watchDisconnect(client *Client, cleanup func(), gen uint64, stopCh <-chan struct{}) {
	<-client.Done()
	if cleanup != nil {
		cleanup()
	}

	s.mu.Lock()
	if s.generation != gen {
		s.mu.Unlock()
		return
	}
	s.client = nil
	s.stopProc = nil
	if s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleTimer = nil
	}
	if s.intentional {
		state := s.state
		s.mu.Unlock()
		if state != StateIdle {
			s.setState(StateStopped, nil)
		}
		return
	}
	if !s.isTrusted() {
		s.mu.Unlock()
		s.setState(StateStopped, ErrUntrustedProject)
		return
	}

	// Bounded crash-restart backoff within rolling window.
	now := time.Now()
	cutoff := now.Add(-s.opts.BackoffWindow)
	recent := s.restarts[:0]
	for _, ts := range s.restarts {
		if ts.After(cutoff) {
			recent = append(recent, ts)
		}
	}
	recent = append(recent, now)
	s.restarts = recent
	attempts := len(recent)
	if attempts > s.opts.MaxRestarts {
		err := fmt.Errorf("%s crashed %d times within %s; auto-restart paused", s.opts.Spec.ID, attempts, s.opts.BackoffWindow)
		s.state = StateFailed
		s.lastErr = err
		s.mu.Unlock()
		s.appendLog(err.Error())
		s.notifyState(StateFailed, err)
		return
	}

	backoff := s.opts.InitialBackoff
	for i := 1; i < attempts; i++ {
		backoff *= 2
		if backoff > s.opts.MaxBackoff {
			backoff = s.opts.MaxBackoff
			break
		}
	}
	s.state = StateStarting
	s.mu.Unlock()

	s.appendLog(fmt.Sprintf("%s exited unexpectedly; restarting in %s (attempt %d/%d)", s.opts.Spec.ID, backoff, attempts, s.opts.MaxRestarts))
	s.notifyState(StateStarting, nil)

	timer := time.NewTimer(backoff)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-stopCh:
		return
	}

	s.mu.Lock()
	if s.generation != gen || s.intentional || !s.isTrusted() {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	_, _ = s.startGeneration(context.Background(), gen)
}

// TrackDocument records open document state so restarts/idle-wakeups re-sync cleanly.
func (s *Session) TrackDocument(doc OpenDocument) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.trackedDocs[doc.URI] = doc
	s.touchLocked()
}

// UntrackDocument removes a closed document from the tracked set.
func (s *Session) UntrackDocument(uri string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.trackedDocs, uri)
	s.touchLocked()
}

// Touch resets the idle unload timer.
func (s *Session) Touch() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.touchLocked()
}

func (s *Session) touchLocked() {
	s.lastActivity = time.Now()
	if s.opts.IdleTimeout <= 0 || s.state != StateRunning {
		return
	}
	gen := s.generation
	if s.idleTimer != nil {
		s.idleTimer.Stop()
	}
	s.idleTimer = time.AfterFunc(s.opts.IdleTimeout, func() {
		s.unloadIfIdle(gen)
	})
}

func (s *Session) unloadIfIdle(gen uint64) {
	s.mu.Lock()
	if s.generation != gen || s.state != StateRunning {
		s.mu.Unlock()
		return
	}
	if time.Since(s.lastActivity) < s.opts.IdleTimeout {
		s.mu.Unlock()
		return
	}
	client := s.client
	cleanup := s.stopProc
	s.intentional = true
	s.state = StateIdle
	s.client = nil
	s.stopProc = nil
	if s.stopCh != nil {
		close(s.stopCh)
		s.stopCh = nil
	}
	s.mu.Unlock()

	s.appendLog(fmt.Sprintf("unloaded %s after %s idle", s.opts.Spec.ID, s.opts.IdleTimeout))
	if client != nil {
		_ = client.Shutdown(context.Background())
	}
	if cleanup != nil {
		cleanup()
	}
	s.notifyState(StateIdle, nil)
}

// Restart resets crash-backoff history, stops any running instance, and starts fresh.
func (s *Session) Restart(ctx context.Context) (*Client, error) {
	s.Stop(ctx)
	s.mu.Lock()
	s.restarts = nil
	s.lastErr = nil
	s.state = StateStopped
	s.mu.Unlock()
	return s.EnsureStarted(ctx)
}

// RevokeTrust immediately stops the server session when Project Trust is revoked.
func (s *Session) RevokeTrust() {
	s.appendLog("stopping server: project trust revoked")
	s.Stop(context.Background())
}

// Stop gracefully stops the running (or initializing) server without
// triggering crash restart, waiting until the child process has exited and its
// generation-bound resources are released before firing StateStopped.
func (s *Session) Stop(ctx context.Context) {
	s.mu.Lock()
	s.intentional = true
	s.generation++
	if s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleTimer = nil
	}
	initCancel := s.startingCancel
	client := s.client
	cleanup := s.stopProc
	exitDone := s.procExitDone
	s.startingCancel = nil
	s.client = nil
	s.stopProc = nil
	s.procExitDone = nil
	if s.stopCh != nil {
		close(s.stopCh)
		s.stopCh = nil
	}
	s.state = StateStopped
	s.mu.Unlock()

	if initCancel != nil {
		initCancel()
	}
	if client != nil {
		_ = client.Shutdown(ctx)
	}
	// P1-02: Run teardown/reaping on a background reaper goroutine so that even
	// if caller's ctx times out, generation-bound shared refs (e.g. java-debug)
	// are NEVER released on timeout — ONLY after the process tree actually exits.
	if cleanup != nil {
		go cleanup()
	}
	if exitDone != nil {
		select {
		case <-exitDone:
			s.notifyState(StateStopped, nil)
		case <-ctx.Done():
			s.notifyState(StateStopped, nil)
			go func() {
				<-exitDone
				s.notifyState(StateStopped, nil)
			}()
		}
		return
	}
	s.notifyState(StateStopped, nil)
}

// Client returns the currently active Client if running, or nil.
func (s *Session) Client() *Client {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.client
}

func (s *Session) setState(state SessionState, err error) {
	s.mu.Lock()
	s.state = state
	s.lastErr = err
	s.mu.Unlock()
	s.notifyState(state, err)
}

func (s *Session) notifyState(state SessionState, err error) {
	if s.opts.OnStateChange != nil {
		s.opts.OnStateChange(s.opts.Spec.ID, state, err)
	}
}

func (s *Session) openStdioProcess(ctx context.Context) (io.ReadWriteCloser, func(), error) {
	exe := s.opts.Executable
	if exe == "" {
		exe = s.opts.Spec.Command
	}
	if exe == "" {
		return nil, nil, fmt.Errorf("no executable configured for %s", s.opts.Spec.ID)
	}
	args := s.opts.Args
	if args == nil {
		args = s.opts.Spec.Args
	}
	procCtx, cancel := context.WithCancel(context.Background())
	cmd := procutil.CommandContext(procCtx, exe, args...)
	procutil.ConfigureProcessGroup(cmd)
	cmd.Dir = s.opts.Root
	cmd.WaitDelay = time.Second
	// P1-4: Merge os.Environ() with s.opts.Env and uniformly sanitize PATH so
	// LSP child processes never inherit third-party IDE/legacy PATH entries.
	cmd.Env = toolpath.MergeAndCleanEnv(os.Environ(), s.opts.Env, s.opts.ManagedToolsDir)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		cancel()
		return nil, nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		cancel()
		return nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = stderr.Close()
		cancel()
		return nil, nil, err
	}
	pgid := 0
	if cmd.Process != nil {
		pgid = cmd.Process.Pid
	}

	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		scanner := bufio.NewScanner(stderr)
		for scanner.Scan() {
			s.appendLog("[stderr] " + scanner.Text())
		}
	}()

	waitDone := make(chan struct{})
	go func() {
		defer close(waitDone)
		<-stderrDone
		_ = cmd.Wait()
		cancel()
	}()

	var stopOnce sync.Once
	cleanup := func() {
		stopOnce.Do(func() {
			// P1-02: Terminate the entire process group (including grandchildren
			// inheriting stderr) and NEVER return early on a timeout while the
			// process tree is still alive.
			if pgid > 0 {
				procutil.KillProcessGroup(pgid)
			}
			cancel()
			_ = stdin.Close()
			_ = stdout.Close()
			ticker := time.NewTicker(100 * time.Millisecond)
			defer ticker.Stop()
		waitLoop:
			for {
				select {
				case <-waitDone:
					break waitLoop
				case <-ticker.C:
					if pgid > 0 {
						procutil.KillProcessGroup(pgid)
					}
					if cmd.Process != nil {
						_ = cmd.Process.Kill()
					}
				}
			}
			// Re-verify no surviving descendants remain in the Unix process group.
			for pgid > 0 && procutil.ProcessGroupAlive(pgid) {
				procutil.KillProcessGroup(pgid)
				time.Sleep(25 * time.Millisecond)
			}
		})
	}

	return stdioStream{Reader: stdout, WriteCloser: stdin, closeExtra: stdout.Close}, cleanup, nil
}
