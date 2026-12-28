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

	// BeforeStart, when non-nil, runs at the beginning of startGeneration before
	// spawning the child process (e.g. awaiting project-level teardown of a
	// previous JDT.LS instance so two instances never overlap).
	BeforeStart func(ctx context.Context) error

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

type handoffRecovery struct {
	gen       uint64
	handoffID uint64
	ch        chan struct{}
	once      sync.Once
}

func (r *handoffRecovery) release() {
	if r == nil {
		return
	}
	r.once.Do(func() {
		close(r.ch)
	})
}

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
	activeCleanups map[chan struct{}]struct{}
	stopCh         chan struct{}
	client         *Client
	stopProc       func()
	snapshotProc   func()
	markInitDone   func()
	docFilter      func(uri string) bool
	intentional    bool
	restarts       []time.Time
	lastActivity   time.Time
	idleTimer      *time.Timer
	trackedDocs    map[string]OpenDocument
	logs           []string
	lastErr        error
	generation     uint64
	stopGen        uint64
	handoffSeq     uint64
	activeHandoffs map[uint64]*handoffRecovery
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
		opts:           opts,
		instanceID:     sessionInstanceSeq.Add(1),
		state:          StateStopped,
		trackedDocs:    make(map[string]OpenDocument),
		activeHandoffs: make(map[uint64]*handoffRecovery),
	}
}

// HasUnverifiableDetachedHandoff reports whether this session currently has an
// active parked cleanup waiting on an unverifiable no-kqueue detached stdio
// handoff (P2-A, P2-1).
func (s *Session) HasUnverifiableDetachedHandoff() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.activeHandoffs) > 0
}

// CurrentUnverifiableHandoffID returns the highest active parked handoff ID
// (or 0 if none), allowing callers to release a specific (generation, handoffID)
// without affecting any later generation (P2-1).
func (s *Session) CurrentUnverifiableHandoffID() uint64 {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var maxID uint64
	for id := range s.activeHandoffs {
		if id > maxID {
			maxID = id
		}
	}
	return maxID
}

// ReleaseUnverifiableHandoffID unblocks ONLY the specific parked handoff
// identified by handoffID (never affecting other generations/handoffs, P2-1).
func (s *Session) ReleaseUnverifiableHandoffID(handoffID uint64) {
	if s == nil || handoffID == 0 {
		return
	}
	s.mu.Lock()
	rec := s.activeHandoffs[handoffID]
	s.mu.Unlock()
	if rec != nil {
		rec.release()
	}
}

// ReleaseUnverifiableHandoffForGeneration unblocks ONLY parked handoffs
// belonging to generation gen (never affecting later generations, P2-1).
func (s *Session) ReleaseUnverifiableHandoffForGeneration(gen uint64) {
	if s == nil || gen == 0 {
		return
	}
	s.mu.Lock()
	var targets []*handoffRecovery
	for _, rec := range s.activeHandoffs {
		if rec.gen == gen {
			targets = append(targets, rec)
		}
	}
	s.mu.Unlock()
	for _, rec := range targets {
		rec.release()
	}
}

// ReleaseUnverifiableHandoff unblocks ONLY currently parked unverifiable
// handoffs (never pre-closing a shared channel for future generations, P2-1!).
func (s *Session) ReleaseUnverifiableHandoff() {
	if s == nil {
		return
	}
	s.mu.Lock()
	targets := make([]*handoffRecovery, 0, len(s.activeHandoffs))
	for _, rec := range s.activeHandoffs {
		targets = append(targets, rec)
	}
	s.mu.Unlock()
	for _, rec := range targets {
		rec.release()
	}
}

func (s *Session) registerActiveHandoff(gen uint64) *handoffRecovery {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handoffSeq++
	rec := &handoffRecovery{
		gen:       gen,
		handoffID: s.handoffSeq,
		ch:        make(chan struct{}),
	}
	if s.activeHandoffs == nil {
		s.activeHandoffs = make(map[uint64]*handoffRecovery)
	}
	s.activeHandoffs[rec.handoffID] = rec
	return rec
}

func (s *Session) unregisterActiveHandoff(rec *handoffRecovery) {
	if s == nil || rec == nil {
		return
	}
	s.mu.Lock()
	delete(s.activeHandoffs, rec.handoffID)
	s.mu.Unlock()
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

// StoppedIntentional reports whether the session was explicitly stopped or
// trust-revoked so pre-Stop queued document tasks do not auto-restart it (P2-07).
func (s *Session) StoppedIntentional() bool {
	if s == nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.intentional
}

// AllowStart clears the intentional-stop flag (used when re-trusting a project
// that reuses an existing Session instance, P1-02).
func (s *Session) AllowStart() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.intentional = false
	s.mu.Unlock()
}

// SetDocumentFilter installs a dynamic per-URI routing check consulted before
// replaying trackedDocs after EnsureStarted finishes (P2-D).
func (s *Session) SetDocumentFilter(fn func(uri string) bool) {
	s.mu.Lock()
	s.docFilter = fn
	s.mu.Unlock()
}

func (s *Session) isDocumentAllowed(uri string) bool {
	s.mu.Lock()
	fn := s.docFilter
	s.mu.Unlock()
	if fn == nil {
		return true
	}
	return fn(uri)
}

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
			entryStopGen := s.stopGen
			s.mu.Unlock()
			select {
			case <-ch:
				// P2-3: If Stop/RevokeTrust ran while we waited on startingCh,
				// abort with ErrServerStopped instead of clearing intentional
				// and launching a second undesired start!
				s.mu.Lock()
				stoppedWhileWaiting := s.stopGen != entryStopGen || s.intentional
				s.mu.Unlock()
				if stoppedWhileWaiting {
					return nil, ErrServerStopped
				}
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

	if s.opts.BeforeStart != nil {
		if err := s.opts.BeforeStart(ctx); err != nil {
			s.mu.Lock()
			superseded := s.generation != gen || s.intentional
			if !superseded {
				s.state = StateStopped
				s.lastErr = err
			}
			s.mu.Unlock()
			if superseded {
				return nil, ErrServerStopped
			}
			return nil, err
		}
	}
	// P1-04: Allocate and register the generation's cancel handle AND real-exit
	// barrier (`procExitDone`) in `s.activeCleanups` UNDER lock BEFORE acquiring
	// resources or invoking `opener`! Calling StopAsync/RevokeTrustAsync while a
	// child process is live inside `opener` will ALWAYS wait until `opener`
	// unwinds, the spawned process exits, and `releaseGen` drops refcount to 0!
	initCtx, initCancel := context.WithCancel(ctx)
	procExitDone := make(chan struct{})
	var (
		cleanupMu   sync.Mutex
		rawCleanup  func()
		releaseGen  func()
		releaseOnce sync.Once
	)
	finalizeGen := func() {
		releaseOnce.Do(func() {
			cleanupMu.Lock()
			rc := rawCleanup
			rg := releaseGen
			cleanupMu.Unlock()
			if rc != nil {
				rc()
			}
			if rg != nil {
				rg()
			}
			s.mu.Lock()
			if s.procExitDone == procExitDone {
				s.procExitDone = nil
			}
			delete(s.activeCleanups, procExitDone)
			s.mu.Unlock()
			close(procExitDone)
		})
	}

	s.mu.Lock()
	if s.generation != gen || s.intentional || !s.isTrusted() {
		s.mu.Unlock()
		initCancel()
		close(procExitDone)
		return nil, ErrServerStopped
	}
	if s.activeCleanups == nil {
		s.activeCleanups = make(map[chan struct{}]struct{})
	}
	s.activeCleanups[procExitDone] = struct{}{}
	s.startingCancel = initCancel
	s.procExitDone = procExitDone
	s.mu.Unlock()

	if s.opts.AcquireResources != nil {
		rg := s.opts.AcquireResources()
		cleanupMu.Lock()
		releaseGen = rg
		cleanupMu.Unlock()
		// P1-2 & P2-3: Re-check cancel/generation/trust immediately AFTER
		// AcquireResources returns so revoking trust or canceling start ctx
		// NEVER launches the child binary, AND reset state to StateStopped if
		// ctx canceled without a concurrent Stop!
		s.mu.Lock()
		aborted := s.generation != gen || s.intentional || !s.isTrusted() || initCtx.Err() != nil
		wasSameGen := s.generation == gen && !s.intentional
		if aborted {
			if s.generation == gen {
				s.startingCancel = nil
				s.stopProc = nil
				s.snapshotProc = nil
			}
			if wasSameGen {
				s.state = StateStopped
				s.lastErr = nil
			}
		}
		s.mu.Unlock()
		if aborted {
			initCancel()
			finalizeGen()
			// P2-B: Re-verify generation/state under lock AFTER slow finalizeGen
			// so a paused gen-1 resource release NEVER overwrites a newer gen-2
			// StateRunning callback with a stale StateStopped!
			s.mu.Lock()
			stillStopped := wasSameGen && s.generation == gen && !s.intentional && s.state == StateStopped
			s.mu.Unlock()
			if stillStopped {
				s.notifyState(StateStopped, nil)
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
			}
			return nil, ErrServerStopped
		}
	}

	opener := s.opts.StreamOpener
	if opener == nil {
		opener = func(openCtx context.Context) (io.ReadWriteCloser, func(), error) {
			return s.openStdioProcessForGen(openCtx, gen)
		}
	}
	stream, rc, err := opener(initCtx)
	if err != nil {
		initCancel()
		s.mu.Lock()
		if s.generation == gen {
			s.startingCancel = nil
			s.stopProc = nil
		}
		s.mu.Unlock()
		finalizeGen()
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

	cleanupMu.Lock()
	rawCleanup = rc
	cleanupMu.Unlock()
	cleanupAndRelease := finalizeGen

	// Register stopProc handle BEFORE awaiting initialize so Stop or RevokeTrust
	// mid-initialize tears down the spawned process and waits for real exit!
	s.mu.Lock()
	if s.generation != gen || s.intentional || !s.isTrusted() {
		s.mu.Unlock()
		initCancel()
		_ = stream.Close()
		cleanupAndRelease()
		return nil, ErrServerStopped
	}
	s.stopProc = cleanupAndRelease
	s.mu.Unlock()

	// P1-2: Gate EVERY client callback AND outbound config push/reply by BOTH
	// session generation AND exact client pointer AND current trust/non-stopped
	// state so a dying/superseded connection (even after re-trusting gen 2!) can
	// NEVER receive live config or fire workbench hooks!
	var genClient atomic.Pointer[Client]
	genActive := func() bool {
		s.mu.Lock()
		ok := s.generation == gen && !s.intentional && s.isTrusted()
		if c := genClient.Load(); c != nil && s.client != c {
			ok = false
		}
		s.mu.Unlock()
		return ok
	}
	hooks := s.opts.Hooks
	hooks.IsActive = genActive
	origLog := hooks.OnLogMessage
	hooks.OnLogMessage = func(serverID, msg string) {
		if !genActive() {
			return
		}
		s.appendLog(msg)
		if origLog != nil {
			origLog(serverID, msg)
		}
	}
	origDiag := hooks.OnDiagnostics
	if origDiag != nil {
		hooks.OnDiagnostics = func(serverID string, params PublishDiagnosticsParams) {
			if !genActive() {
				return
			}
			origDiag(serverID, params)
		}
	}
	origShow := hooks.OnShowMessage
	if origShow != nil {
		hooks.OnShowMessage = func(serverID, msg string) {
			if !genActive() {
				return
			}
			origShow(serverID, msg)
		}
	}
	origCfg := hooks.OnConfiguration
	if origCfg != nil {
		hooks.OnConfiguration = func(serverID, section string) any {
			if !genActive() {
				return nil
			}
			return origCfg(serverID, section)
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

		// P2-4: Re-check generation under lock AFTER slow cleanup so a late-failing
		// old generation can NEVER overwrite a newer running generation's state!
		s.mu.Lock()
		superseded := wasStopped || s.generation != gen || s.intentional
		if !superseded {
			if ctx.Err() != nil {
				s.state = StateStopped
				s.lastErr = nil
			} else {
				s.state = StateFailed
				s.lastErr = err
			}
		}
		s.mu.Unlock()
		if superseded {
			return nil, ErrServerStopped
		}
		if ctx.Err() != nil {
			s.appendLog("initialize canceled: " + err.Error())
			s.notifyState(StateStopped, nil)
			return nil, err
		}
		s.appendLog("initialize failed: " + err.Error())
		s.notifyState(StateFailed, err)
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
	genClient.Store(client)
	s.stopProc = cleanupAndRelease
	snapFn := s.snapshotProc
	markInitDone := s.markInitDone
	s.markInitDone = nil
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

	// P1-C: Stop continuous pre-handshake snapshot loop now that initialize has
	// completed, and perform an immediate post-handshake descendant snapshot.
	if markInitDone != nil {
		markInitDone()
	}

	// P1-3: Capture live descendant (pid, startTime) immediately after initialize
	// completes so if a child later execs into an Apple SIP binary (e.g. /bin/sleep)
	// preserving its PID & startTime, ProcessTree keeps tracking and killing it!
	if snapFn != nil {
		snapFn()
	}

	// P2-03 & P2-2: If Trusted() alone flipped false post-publish without a
	// concurrent Stop/RevokeTrustAsync, cleanly detach s.client, close
	// transport, release shared refs once, and transition to StateStopped so
	// refs/client never leak — and re-verify under lock AFTER slow cleanup
	// before emitting StateStopped so a newer gen-2 StateRunning is never clobbered!
	detachIfStillOwner := func() {
		s.mu.Lock()
		isOwner := s.generation == gen && s.client == client
		var detachGen uint64
		if isOwner {
			s.generation++
			detachGen = s.generation
			s.client = nil
			s.stopProc = nil
			s.snapshotProc = nil
			s.markInitDone = nil
			s.procExitDone = nil
			if s.idleTimer != nil {
				s.idleTimer.Stop()
				s.idleTimer = nil
			}
			if s.stopCh != nil {
				close(s.stopCh)
				s.stopCh = nil
			}
			s.state = StateStopped
			s.lastErr = nil
		}
		s.mu.Unlock()
		if isOwner {
			_ = client.Close()
			cleanupAndRelease()
			s.mu.Lock()
			stillStopped := s.generation == detachGen && s.client == nil && s.state == StateStopped
			s.mu.Unlock()
			if stillStopped {
				s.notifyState(StateStopped, nil)
			}
		}
	}

	// P2-B & P2-03: Re-verify (generation, client, state, trust) under lock AFTER
	// the synchronous post-initialize snapshot so Stop/RevokeTrust OR Trusted()
	// flipping false NEVER emits a stale StateRunning, leaks refs, or returns (oldClient, nil)!
	s.mu.Lock()
	stillRunning := s.generation == gen && s.client == client && !s.intentional && s.isTrusted() && s.state == StateRunning
	s.mu.Unlock()
	if !stillRunning {
		detachIfStillOwner()
		return nil, ErrServerStopped
	}

	s.appendLog(fmt.Sprintf("started %s (encoding=%s)", s.opts.Spec.ID, client.PositionEncoding()))
	s.notifyState(StateRunning, nil)

	// P1-2: Push initial workspace configuration ONLY if this exact (gen, client)
	// is STILL current & trusted BOTH before and after InitialConfiguration()!
	if s.opts.InitialConfiguration != nil && genActive() {
		if cfg := s.opts.InitialConfiguration(); cfg != nil && genActive() {
			_ = client.DidChangeConfiguration(ctx, cfg)
		}
	}

	// Re-sync any previously open documents onto the fresh server, re-checking
	// BOTH live trackedDocs membership AND current router document routing right
	// before each DidOpen so documents invalidated while EnsureStarted was in
	// flight are NEVER sent to deselected servers (P2-D).
	for _, doc := range docs {
		if !s.isDocumentAllowed(doc.URI) {
			s.UntrackDocument(doc.URI)
			continue
		}
		s.mu.Lock()
		latest, stillTracked := s.trackedDocs[doc.URI]
		stillCurrent := s.generation == gen && s.client == client
		s.mu.Unlock()
		if !stillTracked || !stillCurrent {
			continue
		}
		if !s.isDocumentAllowed(latest.URI) {
			s.UntrackDocument(latest.URI)
			continue
		}
		_ = client.DidOpen(ctx, latest.URI, latest.LanguageID, latest.Revision, latest.Text)
	}

	// P2-B & P2-03: Final check before returning client so a concurrent Stop,
	// RevokeTrust, or Trusted() flipping false during OnStateChange/InitialConfiguration/
	// doc-sync cleanly detaches resources and returns ErrServerStopped!
	if !genActive() {
		detachIfStillOwner()
		return nil, ErrServerStopped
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
	snapFn := s.snapshotProc
	// P2-3: Idle unload is NOT an explicit user Stop or trust revocation!
	// Advance generation (to filter late callbacks from the unloaded client)
	// and close stopCh (so monitorCrash does not auto-restart), while leaving
	// s.intentional=false so editing a document wakes the server cleanly!
	s.generation++
	idleGen := s.generation
	s.state = StateIdle
	s.client = nil
	s.stopProc = nil
	s.snapshotProc = nil
	if s.stopCh != nil {
		close(s.stopCh)
		s.stopCh = nil
	}
	s.mu.Unlock()

	s.appendLog(fmt.Sprintf("unloaded %s after %s idle", s.opts.Spec.ID, s.opts.IdleTimeout))
	if snapFn != nil {
		snapFn()
	}
	if client != nil {
		_ = client.Shutdown(context.Background())
	}
	if cleanup != nil {
		cleanup()
	}
	// P2-3: Re-verify generation under lock before publishing StateIdle so a
	// slow gen-1 idle teardown can NEVER overwrite gen-2 StateRunning!
	s.mu.Lock()
	stillIdle := s.generation == idleGen && s.state == StateIdle
	s.mu.Unlock()
	if stillIdle {
		s.notifyState(StateIdle, nil)
	}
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

// RevokeTrustAsync immediately marks the session stopped/unusable with ZERO
// blocking on the caller's thread (e.g. NSGo UI engine thread) and runs
// process-tree teardown asynchronously, returning a channel that closes ONLY
// after the process tree and any detached descendants have actually exited and
// released their generation-bound shared refs (P1-B, P2-C).
func (s *Session) RevokeTrustAsync() <-chan struct{} {
	s.appendLog("stopping server: project trust revoked")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	done := s.StopAsync(shutdownCtx)
	go func() {
		<-done
		cancel()
	}()
	return done
}

// RevokeTrust immediately stops the server session when Project Trust is
// revoked and waits until the child process tree has exited.
func (s *Session) RevokeTrust() {
	<-s.RevokeTrustAsync()
}

// StopAsync immediately marks the session stopped (blocking no new callers and
// preventing any new RPCs on the old client) with ZERO blocking on the caller's
// thread, runs graceful shutdown bounded by shutdownCtx, kills the process
// tree, and returns a channel that closes ONLY after the real process tree has
// exited and generation-bound shared resources have been released (P1-B, P2-C).
func (s *Session) StopAsync(shutdownCtx context.Context) <-chan struct{} {
	s.mu.Lock()
	s.intentional = true
	s.stopGen++
	s.generation++
	stopGen := s.generation
	if s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleTimer = nil
	}
	initCancel := s.startingCancel
	client := s.client
	cleanup := s.stopProc
	snapFn := s.snapshotProc
	exitDone := s.procExitDone
	pendingExits := make([]chan struct{}, 0, len(s.activeCleanups)+1)
	if exitDone != nil {
		pendingExits = append(pendingExits, exitDone)
	}
	for ch := range s.activeCleanups {
		if ch != exitDone {
			pendingExits = append(pendingExits, ch)
		}
	}
	s.startingCancel = nil
	s.client = nil
	s.stopProc = nil
	s.snapshotProc = nil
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

	notifyIfStillStopped := func() {
		s.mu.Lock()
		stillSame := s.generation == stopGen && s.state == StateStopped
		s.mu.Unlock()
		if stillSame {
			s.notifyState(StateStopped, nil)
		}
	}

	realDone := make(chan struct{})
	if client == nil && cleanup == nil && len(pendingExits) == 0 {
		notifyIfStillStopped()
		close(realDone)
		return realDone
	}

	if shutdownCtx == nil {
		shutdownCtx = context.Background()
	}
	go func() {
		defer close(realDone)
		// P1-3: Capture descendant (pid, startTime) BEFORE sending shutdown so
		// if the server closes stdio and execs into an Apple SIP binary (e.g.
		// /bin/sleep) during shutdown, its exact identity is already tracked!
		if snapFn != nil {
			snapFn()
		}
		if client != nil {
			_ = client.Shutdown(shutdownCtx)
		}
		if cleanup != nil {
			cleanup()
		}
		for _, ch := range pendingExits {
			if ch != nil {
				<-ch
			}
		}
		notifyIfStillStopped()
	}()
	return realDone
}

// Stop gracefully stops the running (or initializing) server without
// triggering crash restart, waiting until the child process has exited (or ctx
// expires, while keeping background reaping alive until real exit).
func (s *Session) Stop(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	beforeGen := s.generation
	s.mu.Unlock()
	realDone := s.StopAsync(ctx)
	stopGen := beforeGen + 1
	select {
	case <-realDone:
	case <-ctx.Done():
		s.mu.Lock()
		stillSame := s.generation == stopGen && s.state == StateStopped
		s.mu.Unlock()
		if stillSame {
			s.notifyState(StateStopped, nil)
		}
	}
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
	s.mu.Lock()
	gen := s.generation
	s.mu.Unlock()
	return s.openStdioProcessForGen(ctx, gen)
}

func (s *Session) openStdioProcessForGen(ctx context.Context, gen uint64) (io.ReadWriteCloser, func(), error) {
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
	sentinel := procutil.PrepareSentinel(cmd)
	cmd.Dir = s.opts.Root
	cmd.WaitDelay = time.Second
	// P1-4 & P1-03: Merge os.Environ() with s.opts.Env, uniformly sanitize PATH,
	// and inject a unique per-session environment token (`NATIVEIDEA_TOOL_SESSION_ID`)
	// that survives setsid(), close_fds=True, and launcher exit so detached JDT.LS
	// children remain bound to this generation's shared tool refs until real exit!
	sessionToken := procutil.NewSessionToken()
	baseEnv := toolpath.MergeAndCleanEnv(os.Environ(), s.opts.Env, s.opts.ManagedToolsDir)
	cmd.Env = procutil.InjectSessionToken(baseEnv, sessionToken)
	// P1-3: Use explicit os.Pipe pairs so cmd.Wait() can return the instant
	// rootPID exits (NOT blocked on stdout/stderr EOF!) and synchronously poll
	// outR/inW to detect kernel-guaranteed detached pipe inheritance!
	inR, inW, err := os.Pipe()
	if err != nil {
		sentinel.CloseOnStartError()
		cancel()
		return nil, nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		_ = inR.Close()
		_ = inW.Close()
		sentinel.CloseOnStartError()
		cancel()
		return nil, nil, err
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		_ = inR.Close()
		_ = inW.Close()
		_ = outR.Close()
		_ = outW.Close()
		sentinel.CloseOnStartError()
		cancel()
		return nil, nil, err
	}
	cmd.Stdin = inR
	cmd.Stdout = outW
	cmd.Stderr = errW
	// P1-2: Final cancel/trust/stop check right BEFORE cmd.Start() so a
	// cancellation arriving between opener entry and spawn never starts the binary!
	if ctx.Err() != nil || !s.isTrusted() || s.StoppedIntentional() {
		_ = inR.Close()
		_ = inW.Close()
		_ = outR.Close()
		_ = outW.Close()
		_ = errR.Close()
		_ = errW.Close()
		sentinel.CloseOnStartError()
		cancel()
		return nil, nil, ErrServerStopped
	}
	if err := cmd.Start(); err != nil {
		_ = inR.Close()
		_ = inW.Close()
		_ = outR.Close()
		_ = outW.Close()
		_ = errR.Close()
		_ = errW.Close()
		sentinel.CloseOnStartError()
		cancel()
		return nil, nil, err
	}
	_ = inR.Close()
	_ = outW.Close()
	_ = errW.Close()
	stdin := inW
	stdout := outR
	stderr := errR
	tree := procutil.AttachProcessTreeWithOptions(cmd, sentinel, sessionToken)
	initDone := make(chan struct{})
	var initDoneOnce sync.Once
	markInit := func() { initDoneOnce.Do(func() { close(initDone) }) }
	if tree != nil {
		// P1-2: Register active stdio pipe endpoints BEFORE any background or
		// pre-kill scan starts!
		tree.RegisterStdioPipes(outR, inW)
		s.mu.Lock()
		s.snapshotProc = tree.SnapshotDescendants
		s.markInitDone = markInit
		s.mu.Unlock()
	}

	// P1-C & P1-A: Continuously track detached setsid/setpgid descendants
	// throughout the ENTIRE pre-handshake window until initialize completes or
	// cleanup runs, tracking completion with snapDone so cleanup waits for any
	// already-started SnapshotDescendants to finish before finalizing exit checks!
	snapStop := make(chan struct{})
	snapDone := make(chan struct{})
	if tree != nil {
		go func() {
			defer close(snapDone)
			delays := []time.Duration{40 * time.Millisecond, 100 * time.Millisecond}
			for _, d := range delays {
				select {
				case <-snapStop:
					return
				case <-initDone:
					return
				case <-time.After(d):
					tree.SnapshotDescendants()
				}
			}
			ticker := time.NewTicker(120 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-snapStop:
					return
				case <-initDone:
					return
				case <-ticker.C:
					tree.SnapshotDescendants()
				}
			}
		}()
	} else {
		close(snapDone)
	}

	// P1-6: Pump real OS stdout through an io.Pipe so Conn.Close() can unblock
	// readLoop immediately via pipeR.Close() while our pump continues waiting for
	// true OS stdout EOF from EVERY descendant (including detached setsid/setpgid
	// children that inherited protocol stdout/stderr pipes!).
	pipeR, pipeW := io.Pipe()
	stdoutEOF := make(chan struct{})
	go func() {
		defer close(stdoutEOF)
		defer pipeW.Close()
		buf := make([]byte, 32*1024)
		for {
			n, rErr := stdout.Read(buf)
			if n > 0 {
				_, _ = pipeW.Write(buf[:n])
			}
			if rErr != nil {
				if tree != nil {
					tree.SnapshotDescendants()
				}
				return
			}
		}
	}()

	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		scanner := bufio.NewScanner(stderr)
		for scanner.Scan() {
			s.appendLog("[stderr] " + scanner.Text())
		}
	}()

	var killStarted atomic.Bool
	waitDone := make(chan struct{})
	go func() {
		defer close(waitDone)
		_ = cmd.Wait()
		// P1-A (POSIX kernel guarantee): The kernel has ALREADY closed all of
		// rootPID's FDs before waitpid() returns. If outR still has a live
		// writer (POLLHUP absent) or inW still has a live reader, a detached
		// descendant inherited the LSP stdio pipes! ALWAYS record an
		// independent unverified stdio handoff and attempt positive pipe-FD
		// receiver identification (NEVER bypassed by historical siblings or
		// unrelated FD 3 sentinel holders!), while distinguishing a same-PGID
		// child already dying from cleanup's own SIGKILL (killStarted == true).
		if tree != nil && (procutil.PipeHasLiveWriter(outR) || procutil.PipeHasLiveReader(inW)) {
			tree.ObserveDetachedStdioHandoffWithKillState(outR, inW, killStarted.Load())
			tree.SnapshotDescendants()
		}
		<-stderrDone
		<-stdoutEOF
		cancel()
	}()

	var stopOnce sync.Once
	cleanup := func() {
		stopOnce.Do(func() {
			close(snapStop)
			defer func() {
				_ = stdout.Close()
				_ = stderr.Close()
				if tree != nil {
					_ = tree.Close()
				}
			}()
			// P1-02, P1-6 & P1-2: Snapshot live stdio pipe holders STRICTLY
			// BEFORE sending SIGKILL to -pgid so verified same-PGID children
			// killed by our own SIGKILL can be distinguished from surviving
			// detached-session targets, while closing stdin + consumer pipeR
			// and waiting for cmd.Wait(), stderrDone, true OS stdoutEOF, and
			// !tree.Alive() to confirm exit!
			if tree != nil {
				tree.SnapshotStdioBeforeKill(outR, inW)
			}
			_ = stdin.Close()
			_ = pipeR.Close()
			killStarted.Store(true)
			if tree != nil {
				// Fast single-PID verified SIGKILL to -pgid FIRST so slow/gated
				// full-table enumeration can NEVER delay terminating root!
				_ = tree.KillGroupFast()
				_ = tree.KillBounded(250 * time.Millisecond)
			}
			cancel()
			ticker := time.NewTicker(100 * time.Millisecond)
			defer ticker.Stop()
		waitLoop:
			for {
				select {
				case <-waitDone:
					break waitLoop
				case <-ticker.C:
					if tree != nil {
						_ = tree.Kill()
					}
					if cmd.Process != nil {
						_ = cmd.Process.Kill()
					}
				}
			}
			<-stdoutEOF
			<-snapDone
			// P1-1, P1-2, P2-1: Fail closed on ProcessUnknown — NEVER release
			// generation shared refs while an in-flight snapshot or any tracked
			// opaque candidate (pid, startTime) is still alive! Register a
			// generation-scoped recovery handle (gen, handoffID) so explicit
			// recovery works immediately, while continuing bounded liveness
			// re-checks so refs release automatically once all recorded opaque
			// candidates exit (without permanent parking, P2-1!).
			backoff := 25 * time.Millisecond
			var rec *handoffRecovery
		aliveWaitLoop:
			for tree != nil {
				st := tree.AliveStatus()
				if st == procutil.ProcessDead {
					break
				}
				if st == procutil.ProcessUnknown && tree.HasDetachedPipeHandoff() {
					if rec == nil {
						rec = s.registerActiveHandoff(gen)
						s.appendLog(fmt.Sprintf("WARNING: unverified detached stdio handoff on no-kqueue host (gen=%d handoff=%d); monitoring opaque candidates until exit or explicit session recovery", rec.gen, rec.handoffID))
					}
					if tree.IsUnverifiableStdioHandoff() {
						<-rec.ch
						break aliveWaitLoop
					}
					t := time.NewTimer(backoff)
					select {
					case <-rec.ch:
						t.Stop()
						break aliveWaitLoop
					case <-t.C:
					}
					if backoff < 150*time.Millisecond {
						backoff *= 2
						if backoff > 150*time.Millisecond {
							backoff = 150 * time.Millisecond
						}
					}
					continue
				}
				if st == procutil.ProcessAlive {
					_ = tree.Kill()
					backoff = 25 * time.Millisecond
				} else if backoff < 250*time.Millisecond {
					backoff *= 2
					if backoff > 250*time.Millisecond {
						backoff = 250 * time.Millisecond
					}
				}
				time.Sleep(backoff)
			}
			if rec != nil {
				s.unregisterActiveHandoff(rec)
			}
		})
	}

	return stdioStream{Reader: pipeR, WriteCloser: stdin, closeExtra: pipeR.Close}, cleanup, nil
}
