//go:build unix

package procutil

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// ConfigureProcessGroup puts cmd into its own process group so teardown can
// terminate the entire spawned process tree (including grandchildren that
// inherit stdio/stderr pipes).
func ConfigureProcessGroup(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

// SentinelPipe is an inherited extra-FD pipe passed to a child process via
// cmd.ExtraFiles so the parent can observe true process-tree exit even when a
// detached setsid grandchild closes stdin/stdout/stderr (FDs 0, 1, 2).
type SentinelPipe struct {
	r *os.File
	w *os.File
}

// PrepareSentinel attaches a close-on-exec-disabled sentinel pipe write-end to
// cmd.ExtraFiles. Call CloseOnStartError if cmd.Start fails, or pass to
// AttachProcessTreeWithOptions after cmd.Start succeeds.
func PrepareSentinel(cmd *exec.Cmd) *SentinelPipe {
	if cmd == nil {
		return nil
	}
	r, w, err := os.Pipe()
	if err != nil {
		return nil
	}
	cmd.ExtraFiles = append(cmd.ExtraFiles, w)
	return &SentinelPipe{r: r, w: w}
}

// CloseOnStartError releases both ends of the sentinel pipe when cmd.Start fails.
func (s *SentinelPipe) CloseOnStartError() {
	if s == nil {
		return
	}
	if s.w != nil {
		_ = s.w.Close()
		s.w = nil
	}
	if s.r != nil {
		_ = s.r.Close()
		s.r = nil
	}
}

// ExitWasNormalNonZero reports whether err represents a process that exited
// voluntarily with a non-zero exit code (as opposed to being terminated by a
// signal such as SIGKILL/SIGTERM). Used by P1-05 to ensure natural crashes are
// NEVER misclassified as probe-initiated kills.
func ExitWasNormalNonZero(err error) bool {
	if err == nil {
		return false
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ProcessState == nil {
		return false
	}
	ws, ok := exitErr.Sys().(syscall.WaitStatus)
	if !ok {
		return exitErr.ExitCode() > 0
	}
	return ws.Exited() && ws.ExitStatus() != 0
}

// ExitWasSignaledByKill reports whether err represents a process terminated by
// SIGKILL or SIGTERM.
func ExitWasSignaledByKill(err error) bool {
	if err == nil {
		return false
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ProcessState == nil {
		return false
	}
	ws, ok := exitErr.Sys().(syscall.WaitStatus)
	if !ok {
		return false
	}
	return ws.Signaled() && (ws.Signal() == syscall.SIGKILL || ws.Signal() == syscall.SIGTERM)
}

// ExitWasProbeForceKill reports whether err represents the exact probe-initiated
// fast force-kill signal on Unix (SIGKILL only — NEVER self-SIGTERM, P2-05).
func ExitWasProbeForceKill(err error) bool {
	if err == nil {
		return false
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ProcessState == nil {
		return false
	}
	ws, ok := exitErr.Sys().(syscall.WaitStatus)
	if !ok {
		return false
	}
	return ws.Signaled() && ws.Signal() == syscall.SIGKILL
}

// Test hooks for simulating slow or failing Unix proc/env enumeration.
var (
	unixEnumHookMu sync.RWMutex
	unixEnumHook   func(ctx context.Context) error
	unixEnvHook    func(ctx context.Context) error
)

// SetProcessEnumHookForTest installs a test-only callback invoked before Unix
// process enumeration (returns a restore function).
func SetProcessEnumHookForTest(fn func(context.Context)) func() {
	var wrapped func(context.Context) error
	if fn != nil {
		wrapped = func(ctx context.Context) error {
			fn(ctx)
			return ctx.Err()
		}
	}
	return SetProcTableEnumHookForTest(wrapped)
}

// SetProcTableEnumHookForTest installs a test-only callback invoked before
// Unix process-table enumeration that can return an error to simulate proc
// enumeration failure/timeout (P1-3, P1-4).
func SetProcTableEnumHookForTest(fn func(context.Context) error) func() {
	unixEnumHookMu.Lock()
	prev := unixEnumHook
	unixEnumHook = fn
	unixEnumHookMu.Unlock()
	return func() {
		unixEnumHookMu.Lock()
		unixEnumHook = prev
		unixEnumHookMu.Unlock()
	}
}

// SetEnvEnumHookForTest installs a test-only callback invoked before Unix
// envp session-token enumeration that can return an error to simulate env
// enumeration failure/timeout (P1-3).
func SetEnvEnumHookForTest(fn func(context.Context) error) func() {
	unixEnumHookMu.Lock()
	prev := unixEnvHook
	unixEnvHook = fn
	unixEnumHookMu.Unlock()
	return func() {
		unixEnumHookMu.Lock()
		unixEnvHook = prev
		unixEnumHookMu.Unlock()
	}
}

func runUnixEnumHook(ctx context.Context) error {
	unixEnumHookMu.RLock()
	fn := unixEnumHook
	unixEnumHookMu.RUnlock()
	if fn != nil {
		return fn(ctx)
	}
	return nil
}

func runUnixEnvEnumHook(ctx context.Context) error {
	unixEnumHookMu.RLock()
	fn := unixEnvHook
	unixEnumHookMu.RUnlock()
	if fn != nil {
		return fn(ctx)
	}
	return nil
}

type unixProcInfo struct {
	pid        int
	ppid       int
	pgid       int
	sid        int
	uid        uint32
	uidUnknown bool
	start      string // OS kernel process start-time identity fingerprint
}

type unixOpaqueScanResult struct {
	matches       map[int]string // pid -> startTime (exact session token match)
	opaquePIDs    map[int]string // pid -> startTime (live opaque/unverified candidates; NEVER signaled/killed!)
	opaqueGeneral bool           // non-PID-attributable general opaque error (e.g. unsupported OS)
}

type trackedUnixDesc struct {
	start        string
	startUnknown bool // P1-2: true when /proc/<pid>/stat returned EPERM/EACCES; NEVER treat as dead!
	observedSeq  uint64
}

// PipeHasLiveWriter performs a zero-timeout synchronous POSIX poll on the read
// end of a pipe (e.g. LSP stdout right after cmd.Wait() returns). Because the
// kernel closes all of rootPID's FDs BEFORE waitpid() returns, POLLHUP absent
// proves a detached descendant process inherited the pipe write end (P1-3).
func PipeHasLiveWriter(readEnd *os.File) bool {
	if readEnd == nil {
		return false
	}
	rc, err := readEnd.SyscallConn()
	if err != nil {
		return false
	}
	live := false
	_ = rc.Control(func(fd uintptr) {
		pfd := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		for {
			n, pErr := unix.Poll(pfd, 0)
			if pErr == syscall.EINTR {
				continue
			}
			if pErr != nil || n < 0 {
				return
			}
			if pfd[0].Revents&(unix.POLLHUP|unix.POLLERR|unix.POLLNVAL) == 0 {
				live = true
			}
			return
		}
	})
	return live
}

// PipeHasLiveReader performs a zero-timeout synchronous POSIX poll on the write
// end of a pipe (e.g. LSP stdin right after cmd.Wait() returns). When all
// readers have closed the read end, POLLERR or POLLHUP is set; otherwise a live
// detached descendant still holds the read end open (P1-3).
func PipeHasLiveReader(writeEnd *os.File) bool {
	if writeEnd == nil {
		return false
	}
	rc, err := writeEnd.SyscallConn()
	if err != nil {
		return false
	}
	live := false
	_ = rc.Control(func(fd uintptr) {
		pfd := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLOUT}}
		for {
			n, pErr := unix.Poll(pfd, 0)
			if pErr == syscall.EINTR {
				continue
			}
			if pErr != nil || n < 0 {
				return
			}
			if pfd[0].Revents&(unix.POLLERR|unix.POLLHUP|unix.POLLNVAL) == 0 {
				live = true
			}
			return
		}
	})
	return live
}

type unixPipeHolder struct {
	start string
	pgid  int
}

type pipeEndpointHolders struct {
	outHolders        map[int]unixPipeHolder
	inHolders         map[int]unixPipeHolder
	incomplete        bool
	incompleteGeneral bool
	incompletePIDs    map[int]string
}

func newPipeEndpointHolders() pipeEndpointHolders {
	return pipeEndpointHolders{
		outHolders: make(map[int]unixPipeHolder),
		inHolders:  make(map[int]unixPipeHolder),
	}
}

func (h *pipeEndpointHolders) markIncompletePID(pid int, start string) {
	h.incomplete = true
	if pid <= 1 {
		h.incompleteGeneral = true
		return
	}
	if h.incompletePIDs == nil {
		h.incompletePIDs = make(map[int]string)
	}
	if existing, ok := h.incompletePIDs[pid]; !ok || existing == "" {
		h.incompletePIDs[pid] = start
	}
}

func (h *pipeEndpointHolders) mergeFrom(other pipeEndpointHolders) {
	if other.incomplete {
		h.incomplete = true
	}
	if other.incompleteGeneral {
		h.incompleteGeneral = true
	}
	for pid, start := range other.incompletePIDs {
		h.markIncompletePID(pid, start)
	}
	for pid, info := range other.outHolders {
		if _, exists := h.outHolders[pid]; !exists {
			h.outHolders[pid] = info
		}
	}
	for pid, info := range other.inHolders {
		if _, exists := h.inHolders[pid]; !exists {
			h.inHolders[pid] = info
		}
	}
}

// ProcessTree tracks a spawned Unix process group, root (pid, startTime)
// identity, PID+start-time verified descendant identities with monotonic
// snapshot sequence tracking (preventing stale-snapshot erasure and PID/PGID-
// reuse mis-kills, P1-01), a unique per-session envp token (P1-3), and an
// optional inherited sentinel pipe.
type ProcessTree struct {
	mu                     sync.Mutex
	pgid                   int
	rootStart              string
	sessionToken           string
	tokenRegistered        bool
	descendants            map[int]trackedUnixDesc // pid -> (startTime, observedSeq)
	descVersion            uint64                  // monotonic version bumped on every insert/update under mu
	stdioOutR              *os.File                // registered active LSP stdout read end (not owned/closed by ProcessTree, P1-2)
	stdioInW               *os.File                // registered active LSP stdin write end (not owned/closed by ProcessTree, P1-2)
	stdioHandoffUnverified bool                    // independent unverified stdio-handoff state (P1-A, P1-1: NEVER cleared by sibling pipe matches!)
	handoffScanIncomplete  bool                    // true if a pipe-FD handoff scan encountered EACCES/EPERM/error/incomplete coverage
	handoffSawDetached     bool                    // true if a pipe-FD handoff scan saw any non-PGID holder
	killInitiatedHandoff   bool                    // true if ObserveDetachedStdioHandoffWithKillState was invoked after killStarted
	everCapturedTokenDesc  bool                    // true once >=1 non-root descendant was positively captured via NATIVEIDEA_TOOL_SESSION_ID
	opaqueCandidates       map[int]string          // P1-1 & P2-1: per-candidate (pid, startTime) live opaque processes (liveness-monitored ONLY, NEVER killed!)
	unverifiableExhausted  bool                    // true ONLY for non-PID-attributable permanent scan failures (e.g. unsupported OS)
	preKillScanComplete    bool                    // true iff SnapshotStdioBeforeKill completed cleanly before tree.Kill()
	preKillScanIncomplete  bool                    // true if pre-kill scan timed out or was incomplete while root/pipes were live (P1-2)
	preKillHadDetached     bool                    // true if SnapshotStdioBeforeKill saw any non-PGID stdio holder
	preKillSamePGIDOut     map[int]string          // verified same-PGID outW holders captured strictly BEFORE tree.Kill()
	preKillSamePGIDIn      map[int]string          // verified same-PGID inR holders captured strictly BEFORE tree.Kill()
	snapSeq                uint64                  // monotonic sequence allocated under mu
	inFlightSnapshots      int                     // active SnapshotDescendants calls (P1-A)
	snapIdleCh             chan struct{}           // open while inFlightSnapshots > 0; closed on 1 -> 0
	sentinelR              *os.File
	sentinelEOF            chan struct{}
	tracker                *unixProcTracker
}

// RegisterStdioPipes binds the active LSP stdio pipe endpoints to ProcessTree
// BEFORE any background or pre-kill scan starts (P1-2). ProcessTree does not
// close outR or inW; the session owns their lifecycle.
func (pt *ProcessTree) RegisterStdioPipes(outR, inW *os.File) {
	if pt == nil {
		return
	}
	pt.mu.Lock()
	if outR != nil {
		pt.stdioOutR = outR
	}
	if inW != nil {
		pt.stdioInW = inW
	}
	pt.mu.Unlock()
}

// SnapshotStdioBeforeKill registers active stdio pipes BEFORE starting the
// bounded pre-kill scan, captures live stdio pipe holders (both same-PGID and
// detached-session) STRICTLY BEFORE cleanup() invokes tree.Kill(), and
// preserves ProcessUnknown (stdioHandoffUnverified + preKillScanIncomplete) if
// the pre-kill scan times out, errors, or is incomplete while root or stdio
// pipes were live (P1-2).
func (pt *ProcessTree) SnapshotStdioBeforeKill(outR, inW *os.File) {
	if pt == nil || pt.pgid <= 0 || pt.hasKernelTracker() {
		return
	}
	pt.RegisterStdioPipes(outR, inW)
	pt.mu.Lock()
	if outR == nil {
		outR = pt.stdioOutR
	}
	if inW == nil {
		inW = pt.stdioInW
	}
	pt.mu.Unlock()

	pt.beginSnapshot()
	defer pt.endSnapshot()

	// Determine whether root or stdio pipes are live BEFORE starting the
	// blocking scan so a pre-kill scan timeout/incompleteness OR an on-time
	// pre-scan after a detached target already closed stdio MUST preserve the
	// pending handoff until post-exit verification proves zero opaque survivors (P1-2).
	rootLiveAtStart := false
	if info, ok, lErr := lookupUnixProc(pt.pgid); lErr == nil && ok && pt.rootStart != "" && info.start == pt.rootStart {
		rootLiveAtStart = true
	} else if lErr != nil && !errors.Is(lErr, syscall.ESRCH) && !os.IsNotExist(lErr) {
		rootLiveAtStart = true
	}
	pipesLiveAtStart := PipeHasLiveWriter(outR) || PipeHasLiveReader(inW)

	// P1-2: Register the pending unverified handoff BEFORE the very first
	// blocking scan starts (whenever root or stdio pipes are live on a
	// no-kqueue host) and NEVER clear it merely because an on-time pre-scan
	// returned with 0 pipe holders!
	if rootLiveAtStart || pipesLiveAtStart {
		pt.mu.Lock()
		pt.stdioHandoffUnverified = true
		pt.unverifiableExhausted = false
		pt.mu.Unlock()
	}

	seq := pt.nextSeq()
	// Bound pre-kill snapshot (150ms) so normal hosts (including busy CI
	// runners) complete cleanly while slow/stalled process enumeration NEVER
	// stalls SIGKILL to -pgid past detached-handoff windows!
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()

	type preScanRes struct {
		holders pipeEndpointHolders
		err     error
	}
	scanCh := make(chan preScanRes, 1)
	go func() {
		procs, err := listUnixProcsOS(ctx)
		if err != nil {
			scanCh <- preScanRes{err: err}
			return
		}
		pt.publishTableDescendants(seq, procs)
		holders, hErr := findProcsHoldingPipesOS(ctx, pt.pgid, pt.rootStart, outR, inW, procs)
		scanCh <- preScanRes{holders: holders, err: hErr}
	}()

	var res preScanRes
	select {
	case res = <-scanCh:
	case <-ctx.Done():
		res.err = ctx.Err()
	}

	sameOut := make(map[int]string)
	sameIn := make(map[int]string)
	hadDetached := false

	pt.mu.Lock()
	for pid, h := range res.holders.outHolders {
		if isProtectedSelfOrParentPID(pid) || pid == pt.pgid {
			continue
		}
		pt.recordDescendantLocked(pid, h.start, seq)
		if h.pgid == pt.pgid {
			sameOut[pid] = h.start
		} else {
			hadDetached = true
		}
	}
	for pid, h := range res.holders.inHolders {
		if isProtectedSelfOrParentPID(pid) || pid == pt.pgid {
			continue
		}
		pt.recordDescendantLocked(pid, h.start, seq)
		if h.pgid == pt.pgid {
			sameIn[pid] = h.start
		} else {
			hadDetached = true
		}
	}
	for pid, start := range res.holders.incompletePIDs {
		if isProtectedSelfOrParentPID(pid) || pid == pt.pgid {
			continue
		}
		if pt.opaqueCandidates == nil {
			pt.opaqueCandidates = make(map[int]string)
		}
		if existing, exists := pt.opaqueCandidates[pid]; !exists || existing == "" {
			pt.opaqueCandidates[pid] = start
		}
	}
	if res.err != nil || res.holders.incomplete {
		if rootLiveAtStart || pipesLiveAtStart {
			pt.preKillScanIncomplete = true
			pt.stdioHandoffUnverified = true
			pt.unverifiableExhausted = false
		}
		pt.mu.Unlock()
		return
	}
	if hadDetached {
		pt.preKillHadDetached = true
		pt.stdioHandoffUnverified = true
		pt.unverifiableExhausted = false
	}
	pt.preKillScanComplete = true
	pt.preKillSamePGIDOut = sameOut
	pt.preKillSamePGIDIn = sameIn
	pt.mu.Unlock()
}

// MarkDetachedPipeHandoff records that a zero-timeout kernel poll immediately
// after root cmd.Wait() proved a detached descendant inherited the LSP stdio
// pipes without a positively verified stdio receiver yet (P1-A).
func (pt *ProcessTree) MarkDetachedPipeHandoff() {
	if pt == nil {
		return
	}
	pt.mu.Lock()
	pt.stdioHandoffUnverified = true
	pt.unverifiableExhausted = false
	pt.mu.Unlock()
}

// ObserveDetachedStdioHandoff records an independent unverified stdio handoff
// (never bypassed by historical siblings or unrelated FD 3 holders!) and
// attempts positive kernel pipe-FD receiver identification (matching outR/inW
// pipe handle/inode ONLY). Clears stdioHandoffUnverified ONLY when every live
// stdio pipe holder is positively captured into pt.descendants (P1-A, P2-A).
func (pt *ProcessTree) ObserveDetachedStdioHandoff(outR, inW *os.File) {
	pt.ObserveDetachedStdioHandoffWithKillState(outR, inW, false)
}

// ObserveDetachedStdioHandoffWithKillState ALWAYS registers an unverified
// detached stdio handoff first (NEVER skipping registration when killInitiated
// is true, P1-2!), tracks stdout and stdin pipe endpoints independently, and
// ALWAYS runs BOTH fast and full pipe-FD scans (NEVER letting a partial fast
// hit skip full scan or clear whole-handoff Unknown, P1-1!).
func (pt *ProcessTree) ObserveDetachedStdioHandoffWithKillState(outR, inW *os.File, killInitiated bool) {
	if pt == nil || pt.pgid <= 0 {
		return
	}
	pt.beginSnapshot()
	defer pt.endSnapshot()

	// Sample each stdio endpoint independently right at entry.
	outLive := PipeHasLiveWriter(outR)
	inLive := PipeHasLiveReader(inW)

	// P1-2: ALWAYS register the unverified handoff first — NEVER skip
	// registration just because cleanup() set killStarted!
	pt.mu.Lock()
	pt.stdioHandoffUnverified = true
	pt.unverifiableExhausted = false
	pt.mu.Unlock()

	if pt.hasKernelTracker() {
		// macOS kqueue NOTE_FORK tracks forked children directly across exec().
		return
	}

	seq := pt.nextSeq()
	ctx := context.Background()

	// Only query pipe handles/inodes for endpoints that were actually live!
	scanOut, scanIn := outR, inW
	if !outLive {
		scanOut = nil
	}
	if !inLive {
		scanIn = nil
	}

	// P1-1: Run ultra-fast PID-neighborhood probe to catch sub-millisecond
	// closers, AND ALWAYS ALSO run the full process-table + pipe-FD scan (NEVER
	// skip full scan because fast scan matched one sibling!).
	merged := newPipeEndpointHolders()
	fastHolders, fastErr := findProcsHoldingPipesFastOS(ctx, pt.pgid, pt.rootStart, scanOut, scanIn)
	if fastErr == nil {
		merged.mergeFrom(fastHolders)
	} else {
		merged.incomplete = true
		merged.incompleteGeneral = true
	}

	procs, procsErr := listUnixProcsOS(ctx)
	fullOK := false
	if procsErr == nil {
		pt.publishTableDescendants(seq, procs)
		fullHolders, fullErr := findProcsHoldingPipesOS(ctx, pt.pgid, pt.rootStart, scanOut, scanIn, procs)
		if fullErr == nil {
			merged.mergeFrom(fullHolders)
			fullOK = !merged.incomplete && !fullHolders.incomplete
		} else {
			merged.incomplete = true
			merged.incompleteGeneral = true
		}
	} else {
		merged.incomplete = true
		merged.incompleteGeneral = true
	}

	// Record EVERY positively discovered holder into pt.descendants regardless
	// of whether stdioHandoffUnverified can be cleared (so Stop/Kill still
	// terminates every open pipe holder, including high-FD holders!), AND record
	// per-candidate (pid, startTime) opaque processes into pt.opaqueCandidates
	// so a sibling's token match NEVER masks another live opaque target (P1-1!).
	var tokRes unixOpaqueScanResult
	if procsErr == nil && pt.sessionToken != "" {
		tokRes, _ = findProcsBySessionTokenDetailedOS(ctx, pt.pgid, pt.rootStart, pt.sessionToken, procs)
	}
	mergedHasDetached := false
	pt.mu.Lock()
	if killInitiated {
		pt.killInitiatedHandoff = true
	}
	for pid, start := range tokRes.matches {
		if !isProtectedSelfOrParentPID(pid) && pid != pt.pgid {
			pt.recordDescendantLocked(pid, start, seq)
			pt.everCapturedTokenDesc = true
		}
	}
	for pid, start := range tokRes.opaquePIDs {
		if !isProtectedSelfOrParentPID(pid) && pid != pt.pgid {
			if pt.opaqueCandidates == nil {
				pt.opaqueCandidates = make(map[int]string)
			}
			pt.opaqueCandidates[pid] = start
		}
	}
	for pid, h := range merged.outHolders {
		if !isProtectedSelfOrParentPID(pid) && pid != pt.pgid {
			pt.recordDescendantLocked(pid, h.start, seq)
			if h.pgid != pt.pgid {
				mergedHasDetached = true
			}
		}
	}
	for pid, h := range merged.inHolders {
		if !isProtectedSelfOrParentPID(pid) && pid != pt.pgid {
			pt.recordDescendantLocked(pid, h.start, seq)
			if h.pgid != pt.pgid {
				mergedHasDetached = true
			}
		}
	}
	if mergedHasDetached {
		pt.handoffSawDetached = true
	}
	preComplete := pt.preKillScanComplete && !pt.preKillScanIncomplete && !pt.preKillHadDetached
	preSameOut := make(map[int]string, len(pt.preKillSamePGIDOut))
	for k, v := range pt.preKillSamePGIDOut {
		preSameOut[k] = v
	}
	preSameIn := make(map[int]string, len(pt.preKillSamePGIDIn))
	for k, v := range pt.preKillSamePGIDIn {
		preSameIn[k] = v
	}
	// On Linux, a SIGKILL'd same-PGID child mid-do_exit() can transiently
	// return EACCES on /proc/<pid>/fd during exit_mm(). Check whether EVERY
	// incomplete PID in merged.incompletePIDs is one of our own verified
	// pre-kill same-PGID children (and zero general/unknown-PID errors occurred).
	incompleteOnlyPreSamePGID := false
	if merged.incomplete && !merged.incompleteGeneral && len(merged.incompletePIDs) > 0 {
		allPreSame := true
		for pid, start := range merged.incompletePIDs {
			sOut, okOut := preSameOut[pid]
			sIn, okIn := preSameIn[pid]
			if (!okOut || (start != "" && sOut != "" && sOut != start)) &&
				(!okIn || (start != "" && sIn != "" && sIn != start)) {
				allPreSame = false
				break
			}
		}
		incompleteOnlyPreSamePGID = allPreSame
	}
	if (merged.incomplete || !fullOK) && !(killInitiated && preComplete && !mergedHasDetached && incompleteOnlyPreSamePGID) {
		pt.handoffScanIncomplete = true
		for pid, start := range merged.incompletePIDs {
			if isProtectedSelfOrParentPID(pid) || pid == pt.pgid {
				continue
			}
			if sOut, okOut := preSameOut[pid]; okOut && (start == "" || sOut == "" || sOut == start) {
				continue
			}
			if sIn, okIn := preSameIn[pid]; okIn && (start == "" || sIn == "" || sIn == start) {
				continue
			}
			if pt.opaqueCandidates == nil {
				pt.opaqueCandidates = make(map[int]string)
			}
			if existing, exists := pt.opaqueCandidates[pid]; !exists || existing == "" {
				pt.opaqueCandidates[pid] = start
			}
		}
	}
	pt.mu.Unlock()

	// P1-1 & P1-2: Under !hasKernelTracker, NEVER clear stdioHandoffUnverified
	// merely because >=1 sibling PID was found holding stdin/stdout — user-space
	// FD polling cannot prove that no other detached child already read
	// initialize and closed stdio milliseconds earlier! ALWAYS propagate
	// merged.incomplete -> ProcessUnknown!
	// The ONLY case where post-root-exit live stdio is provably NOT a detached
	// handoff is when cleanup()'s own SIGKILL to -pgid killed root (killInitiated),
	// a complete pre-kill snapshot proved ONLY same-PGID children held stdio
	// (zero detached holders, zero incomplete scans), every such same-PGID
	// holder is now confirmed ProcessDead, and both pipes are now closed.
	waitAllPreDead := func(m map[int]string, pipeStillLive func() bool) bool {
		if len(m) == 0 {
			return false
		}
		// A same-PGID child killed by our own SIGKILL to -pgid may still be
		// mid-do_exit() after root's cmd.Wait() returns (especially under heavy
		// CI load); wait briefly for it to finish exiting and close the pipe
		// before deciding whether the endpoint is explained!
		waitDeadline := time.Now().Add(500 * time.Millisecond)
		for {
			allDead := true
			for pid, start := range m {
				if verifyDescendantAliveNow(pid, start) != ProcessDead {
					allDead = false
					break
				}
			}
			if allDead && !pipeStillLive() {
				return true
			}
			if !time.Now().Before(waitDeadline) {
				return false
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	scanCleanForSamePGID := (fullOK && !merged.incomplete) || incompleteOnlyPreSamePGID
	if killInitiated && scanCleanForSamePGID && preComplete && !mergedHasDetached {
		outExplained := (!outLive && len(preSameOut) == 0) || waitAllPreDead(preSameOut, func() bool { return PipeHasLiveWriter(outR) })
		inExplained := (!inLive && len(preSameIn) == 0) || waitAllPreDead(preSameIn, func() bool { return PipeHasLiveReader(inW) })
		if outExplained && inExplained && !PipeHasLiveWriter(outR) && !PipeHasLiveReader(inW) {
			pt.mu.Lock()
			if !pt.preKillScanIncomplete && !pt.preKillHadDetached && len(pt.opaqueCandidates) == 0 && !tokRes.opaqueGeneral {
				pt.stdioHandoffUnverified = false
				pt.unverifiableExhausted = false
			}
			pt.mu.Unlock()
		}
	}
}

// HasDetachedPipeHandoff reports whether an unverified detached stdio pipe
// handoff is currently active.
func (pt *ProcessTree) HasDetachedPipeHandoff() bool {
	if pt == nil {
		return false
	}
	pt.mu.Lock()
	v := pt.stdioHandoffUnverified
	pt.mu.Unlock()
	return v
}

// IsUnverifiableStdioHandoff reports whether a post-exit scan confirmed an
// unverified no-kqueue opaque stdio handoff (used by session.go to avoid busy
// 250ms polling while keeping shared version refs conservatively held, P2-A).
func (pt *ProcessTree) IsUnverifiableStdioHandoff() bool {
	if pt == nil {
		return false
	}
	pt.mu.Lock()
	v := !pt.hasKernelTracker() && pt.stdioHandoffUnverified && pt.unverifiableExhausted
	pt.mu.Unlock()
	return v
}

// SentinelHasLiveWriter performs a zero-timeout synchronous POSIX poll on the
// sentinel pipe read end (pt.sentinelR).
func (pt *ProcessTree) SentinelHasLiveWriter() bool {
	if pt == nil {
		return false
	}
	pt.mu.Lock()
	r := pt.sentinelR
	pt.mu.Unlock()
	if r == nil {
		return false
	}
	return PipeHasLiveWriter(r)
}

func (pt *ProcessTree) hasKernelTracker() bool {
	return pt != nil && pt.tracker != nil
}

func (pt *ProcessTree) beginSnapshot() {
	pt.mu.Lock()
	if pt.inFlightSnapshots == 0 {
		pt.snapIdleCh = make(chan struct{})
	}
	pt.inFlightSnapshots++
	pt.mu.Unlock()
}

func (pt *ProcessTree) endSnapshot() {
	pt.mu.Lock()
	pt.inFlightSnapshots--
	if pt.inFlightSnapshots == 0 && pt.snapIdleCh != nil {
		close(pt.snapIdleCh)
		pt.snapIdleCh = nil
	}
	pt.mu.Unlock()
}

func isProtectedSelfOrParentPID(pid int) bool {
	if pid <= 1 {
		return true
	}
	if pid == os.Getpid() {
		return true
	}
	if ppid := os.Getppid(); ppid > 1 && pid == ppid {
		return true
	}
	return false
}

func isProtectedSelfOrParentPGID(pgid int) bool {
	if isProtectedSelfOrParentPID(pgid) {
		return true
	}
	if selfPGID := syscall.Getpgrp(); selfPGID > 1 && pgid == selfPGID {
		return true
	}
	return false
}

func safeKillPID(pid int, sig syscall.Signal) (bool, error) {
	if isProtectedSelfOrParentPID(pid) {
		return false, nil
	}
	err := syscall.Kill(pid, sig)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, syscall.ESRCH) {
		return false, nil
	}
	return false, err
}

func safeKillPGID(pgid int, sig syscall.Signal) (bool, error) {
	if isProtectedSelfOrParentPGID(pgid) {
		return false, nil
	}
	err := syscall.Kill(-pgid, sig)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, syscall.ESRCH) {
		return false, nil
	}
	return false, err
}

func (pt *ProcessTree) recordDescendantLocked(pid int, start string, snapSeq uint64) bool {
	// HARD defense-in-depth invariant: NEVER insert PID <= 1, self, parent, or
	// root into pt.descendants!
	if isProtectedSelfOrParentPID(pid) || (pt != nil && pid == pt.pgid) {
		return false
	}
	unknown := start == ""
	if existing, exists := pt.descendants[pid]; exists {
		// P1-2: Never overwrite a previously known non-empty startTime with an
		// empty/unreadable startTime from a transient stat=EPERM!
		if !existing.startUnknown && existing.start != "" && unknown {
			if snapSeq > existing.observedSeq {
				existing.observedSeq = snapSeq
				pt.descendants[pid] = existing
				pt.descVersion++
			}
			return false
		}
		if existing.start == start && existing.startUnknown == unknown {
			if snapSeq > existing.observedSeq {
				existing.observedSeq = snapSeq
				pt.descendants[pid] = existing
				pt.descVersion++
			}
			return false
		}
		if existing.observedSeq < snapSeq || (existing.startUnknown && !unknown) {
			pt.descendants[pid] = trackedUnixDesc{start: start, startUnknown: unknown, observedSeq: snapSeq}
			pt.descVersion++
			return true
		}
		return false
	}
	pt.descendants[pid] = trackedUnixDesc{start: start, startUnknown: unknown, observedSeq: snapSeq}
	pt.descVersion++
	return true
}

func (pt *ProcessTree) nextSeq() uint64 {
	pt.mu.Lock()
	pt.snapSeq++
	seq := pt.snapSeq
	pt.mu.Unlock()
	return seq
}

// verifyDescendantAliveNow directly inspects a single PID via OS kernel lookup
// (kern.proc.pid / /proc/<pid>/stat) without a full process-table scan,
// distinguishing confirmed dead/PID-reused from live or unverifiable EPERM (P1-01).
func verifyDescendantAliveNow(pid int, wantStart string) AliveStatus {
	return verifyDescendantAliveWithUnknown(pid, wantStart, false)
}

// verifyDescendantAliveWithUnknown handles BOTH known startTime records AND
// P1-2 startUnknown records (where /proc/<pid>/stat returned EPERM/EACCES):
// an empty startTime with startUnknown=true NEVER returns ProcessDead until
// lookupUnixProc confirms ENOENT/ESRCH, zombie/dead state, or non-leader TID!
func verifyDescendantAliveWithUnknown(pid int, wantStart string, startUnknown bool) AliveStatus {
	if pid <= 1 {
		return ProcessDead
	}
	if !startUnknown && wantStart == "" {
		return ProcessDead
	}
	info, ok, err := lookupUnixProc(pid)
	if err != nil {
		if errors.Is(err, syscall.ESRCH) || os.IsNotExist(err) {
			return ProcessDead
		}
		return ProcessUnknown
	}
	if !ok {
		return ProcessDead
	}
	if startUnknown {
		return ProcessUnknown
	}
	if info.start != wantStart {
		return ProcessDead
	}
	return ProcessAlive
}

// AttachProcessTree binds a ProcessTree handle to an already-started cmd.
func AttachProcessTree(cmd *exec.Cmd) *ProcessTree {
	return AttachProcessTreeWithOptions(cmd, nil, "")
}

// AttachProcessTreeWithSentinel binds a ProcessTree handle with a sentinel pipe.
func AttachProcessTreeWithSentinel(cmd *exec.Cmd, sentinel *SentinelPipe) *ProcessTree {
	return AttachProcessTreeWithOptions(cmd, sentinel, "")
}

// AttachProcessTreeWithOptions binds a ProcessTree handle with an optional
// sentinel pipe and unique per-session environment token (SessionEnvKey).
func AttachProcessTreeWithOptions(cmd *exec.Cmd, sentinel *SentinelPipe, sessionToken string) *ProcessTree {
	if cmd == nil || cmd.Process == nil || isProtectedSelfOrParentPID(cmd.Process.Pid) {
		if sentinel != nil {
			sentinel.CloseOnStartError()
		}
		return nil
	}
	rootStart := ""
	if info, ok, err := lookupUnixProc(cmd.Process.Pid); err == nil && ok {
		rootStart = info.start
	}
	tok := strings.TrimSpace(sessionToken)
	pt := &ProcessTree{
		pgid:            cmd.Process.Pid,
		rootStart:       rootStart,
		sessionToken:    tok,
		tokenRegistered: tok != "",
		descendants:     make(map[int]trackedUnixDesc),
	}
	if tok != "" {
		registerActiveSessionToken(tok)
	}
	if sentinel != nil {
		if sentinel.w != nil {
			_ = sentinel.w.Close()
			sentinel.w = nil
		}
		if sentinel.r != nil {
			pt.sentinelR = sentinel.r
			pt.sentinelEOF = make(chan struct{})
			r := sentinel.r
			eofCh := pt.sentinelEOF
			go func() {
				defer close(eofCh)
				_, _ = io.Copy(io.Discard, r)
			}()
		}
	}
	pt.tracker = startUnixProcTracker(pt)
	return pt
}

// SnapshotDescendants walks the Unix process table AND scans envp session-token
// processes, publishing verified parent-child & same-PGID descendants BEFORE
// slow environment scanning (P1-A) and tracking in-flight scans so AliveStatus /
// Kill never falsely report ProcessDead / confirmed while a scan is in flight!
func (pt *ProcessTree) SnapshotDescendants() {
	if pt == nil || pt.pgid <= 0 {
		return
	}
	pt.beginSnapshot()
	defer pt.endSnapshot()

	pt.tracker.sync(25 * time.Millisecond)
	seq := pt.nextSeq()
	ctx := context.Background()
	procs, err := listUnixProcsOS(ctx)
	if err != nil {
		return
	}
	// P1-A: Immediately publish verified parent-child and same-PGID descendants
	// from the process table BEFORE running potentially slow envp scanning!
	pt.publishTableDescendants(seq, procs)

	var tokenMatches map[int]string
	if pt.sessionToken != "" {
		tokenMatches, _ = findProcsBySessionTokenOS(ctx, pt.sessionToken, procs)
	}
	pt.mergeSnapshot(seq, procs, tokenMatches)
}

// SnapshotTableDescendants captures verified parent-child and same-PGID
// descendants from the process table without slow envp scanning.
func (pt *ProcessTree) SnapshotTableDescendants() {
	_ = pt.SnapshotTableDescendantsBounded(context.Background())
}

// SnapshotTableDescendantsBounded captures verified parent-child and same-PGID
// descendants from the process table sharing ctx's deadline (NOT a tiny hard
// 120ms cap!) and returns any enumeration/timeout error (P2-B).
func (pt *ProcessTree) SnapshotTableDescendantsBounded(ctx context.Context) error {
	return pt.snapshotTableDescendantsCore(ctx, false)
}

// SnapshotUnreapedTableDescendants captures same-PGID and parent-child
// descendants while the caller guarantees root has NOT yet been reaped by
// cmd.Wait() (so root's PID/PGID cannot be recycled by the OS, P2-B).
func (pt *ProcessTree) SnapshotUnreapedTableDescendants(ctx context.Context) error {
	return pt.snapshotTableDescendantsCore(ctx, true)
}

func (pt *ProcessTree) snapshotTableDescendantsCore(ctx context.Context, rootUnreaped bool) error {
	if pt == nil || pt.pgid <= 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	pt.beginSnapshot()
	defer pt.endSnapshot()

	seq := pt.nextSeq()
	type scanRes struct {
		procs map[int]unixProcInfo
		err   error
	}
	ch := make(chan scanRes, 1)
	go func() {
		procs, err := listUnixProcsOS(ctx)
		ch <- scanRes{procs: procs, err: err}
	}()
	select {
	case res := <-ch:
		if res.err != nil {
			return res.err
		}
		pt.publishTableDescendantsCore(seq, res.procs, rootUnreaped)
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// publishTableDescendants monotonically inserts/updates verified parent-child
// and (when root is verified alive) same-PGID descendants into pt.descendants
// and bumps pt.descVersion BEFORE slow envp scanning runs (P1-A, P2-D).
func (pt *ProcessTree) publishTableDescendants(snapSeq uint64, procs map[int]unixProcInfo) {
	pt.publishTableDescendantsCore(snapSeq, procs, false)
}

func (pt *ProcessTree) publishTableDescendantsCore(snapSeq uint64, procs map[int]unixProcInfo, rootUnreaped bool) {
	if pt == nil || len(procs) == 0 {
		return
	}
	childrenByPPID := make(map[int][]int, len(procs))
	for _, p := range procs {
		if p.ppid > 0 {
			childrenByPPID[p.ppid] = append(childrenByPPID[p.ppid], p.pid)
		}
	}

	selfPID := os.Getpid()
	selfUID := uint32(os.Getuid())

	pt.mu.Lock()
	queue := make([]int, 0, 1+len(pt.descendants))
	visited := make(map[int]struct{}, 1+len(pt.descendants))
	rootAlive := false
	if rootInfo, ok := procs[pt.pgid]; ok && pt.rootStart != "" && rootInfo.start == pt.rootStart {
		rootAlive = true
		queue = append(queue, pt.pgid)
		visited[pt.pgid] = struct{}{}
	}
	for d, rec := range pt.descendants {
		if info, alive := procs[d]; alive && rec.start != "" && info.start == rec.start {
			if snapSeq > rec.observedSeq {
				rec.observedSeq = snapSeq
				pt.descendants[d] = rec
				pt.descVersion++
			}
			if _, ok := visited[d]; !ok {
				visited[d] = struct{}{}
				queue = append(queue, d)
			}
		}
	}
	// While verified root (pt.pgid, pt.rootStart) is alive — OR while root is
	// guaranteed unreaped by the caller (POSIX pins pt.pgid against recycling
	// until cmd.Wait() reaps the zombie) — any same-UID process in pt.pgid is
	// provably owned by this tree (capturing clean-env helpers even if reparented
	// or spawned immediately before root exits, P2-D, P2-B).
	if rootAlive || rootUnreaped {
		for pid, info := range procs {
			if pid <= 1 || pid == selfPID || pid == pt.pgid || info.pgid != pt.pgid || info.uid != selfUID {
				continue
			}
			pt.recordDescendantLocked(pid, info.start, snapSeq)
			if _, seen := visited[pid]; !seen {
				visited[pid] = struct{}{}
				queue = append(queue, pid)
			}
		}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, child := range childrenByPPID[cur] {
			if child == selfPID || child <= 1 || child == pt.pgid {
				continue
			}
			if _, seen := visited[child]; seen {
				continue
			}
			visited[child] = struct{}{}
			if info, ok := procs[child]; ok {
				pt.recordDescendantLocked(child, info.start, snapSeq)
			}
			queue = append(queue, child)
		}
	}
	pt.mu.Unlock()
}

func (pt *ProcessTree) mergeSnapshot(snapSeq uint64, procs map[int]unixProcInfo, tokenMatches map[int]string) {
	childrenByPPID := make(map[int][]int, len(procs))
	for _, p := range procs {
		if p.ppid > 0 {
			childrenByPPID[p.ppid] = append(childrenByPPID[p.ppid], p.pid)
		}
	}

	type verifyCandidate struct {
		pid          int
		start        string
		startUnknown bool
	}
	var toVerify []verifyCandidate

	pt.mu.Lock()
	queue := make([]int, 0, 1+len(pt.descendants))
	visited := make(map[int]struct{}, 1+len(pt.descendants))
	if rootInfo, ok := procs[pt.pgid]; ok && pt.rootStart != "" && rootInfo.start == pt.rootStart {
		queue = append(queue, pt.pgid)
		visited[pt.pgid] = struct{}{}
	}
	for d, rec := range pt.descendants {
		if info, alive := procs[d]; alive && !rec.startUnknown && rec.start != "" && info.start == rec.start {
			if snapSeq > rec.observedSeq {
				rec.observedSeq = snapSeq
				pt.descendants[d] = rec
			}
			if _, ok := visited[d]; !ok {
				visited[d] = struct{}{}
				queue = append(queue, d)
			}
		} else if rec.observedSeq >= snapSeq {
			// P1-01: Older snapshot MUST NEVER erase a newer descendant observation!
			continue
		} else {
			// P1-01 & P1-2: Do NOT blindly delete absent/startUnknown descendants —
			// verify directly via per-PID kernel lookup outside pt.mu first!
			toVerify = append(toVerify, verifyCandidate{pid: d, start: rec.start, startUnknown: rec.startUnknown})
		}
	}
	selfPID := os.Getpid()
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, child := range childrenByPPID[cur] {
			if child == selfPID || child <= 1 {
				continue
			}
			if _, seen := visited[child]; seen {
				continue
			}
			visited[child] = struct{}{}
			if info, ok := procs[child]; ok {
				pt.recordDescendantLocked(child, info.start, snapSeq)
			}
			queue = append(queue, child)
		}
	}
	for pid, start := range tokenMatches {
		if pid == selfPID || pid <= 1 || pid == pt.pgid {
			continue
		}
		pt.recordDescendantLocked(pid, start, snapSeq)
		pt.everCapturedTokenDesc = true
	}
	pt.mu.Unlock()

	// Verify candidates absent from this snapshot directly via per-PID lookup;
	// delete ONLY when confirmed dead/PID-reused and not superseded by a newer observation.
	if len(toVerify) > 0 {
		var dead []verifyCandidate
		for _, cand := range toVerify {
			if verifyDescendantAliveWithUnknown(cand.pid, cand.start, cand.startUnknown) == ProcessDead {
				dead = append(dead, cand)
			}
		}
		if len(dead) > 0 {
			pt.mu.Lock()
			for _, cand := range dead {
				if cur, ok := pt.descendants[cand.pid]; ok && cur.start == cand.start && cur.startUnknown == cand.startUnknown && cur.observedSeq <= snapSeq {
					delete(pt.descendants, cand.pid)
				}
			}
			pt.mu.Unlock()
		}
	}
}

// pgidBelongsToTree reports whether pt.pgid is verified to still belong to our
// original root (pid, rootStart) OR to at least one verified tracked descendant
// (including kernel kqueue NOTE_FORK verified members) OR a verified envp
// session-token member (P1-4, P1-C, P1-D). NEVER uses loose unbounded-time
// leaderless heuristics!
func (pt *ProcessTree) pgidBelongsToTree(procs map[int]unixProcInfo, tokenMatches map[int]string) bool {
	if pt == nil || isProtectedSelfOrParentPGID(pt.pgid) {
		return false
	}
	if rootInfo, ok := procs[pt.pgid]; ok {
		if pt.rootStart != "" && rootInfo.start == pt.rootStart && rootInfo.pgid == pt.pgid {
			return true
		}
		// Another unrelated process now holds pid == pt.pgid (PGID recycled!).
		return false
	}
	pt.mu.Lock()
	descs := make(map[int]trackedUnixDesc, len(pt.descendants))
	for pid, rec := range pt.descendants {
		descs[pid] = rec
	}
	pt.mu.Unlock()

	for pid, rec := range descs {
		if info, ok := procs[pid]; ok && rec.start != "" && info.start == rec.start && info.pgid == pt.pgid {
			return true
		}
	}
	for pid := range tokenMatches {
		if info, ok := procs[pid]; ok && info.pgid == pt.pgid {
			return true
		}
	}
	return false
}

// KillGroupFast immediately terminates ONLY the verified direct Unix process
// group (-pgid) after verifying root/member identity (preventing PGID-reuse
// mis-kills, P1-4) with bounded enumeration overhead (P1-05, P2-05, P2-2).
func (pt *ProcessTree) KillGroupFast() error {
	_, err := pt.KillGroupFastWithCode(ProbeForceKillExitCode)
	return err
}

// KillGroupFastWithCode verifies root/member ownership of -pgid and sends
// SIGKILL, returning terminated=true if a verified live process group was signaled.
// Uses a bounded timeout context so early root exit NEVER blocks unboundedly
// on slow proc enumeration (P2-2).
func (pt *ProcessTree) KillGroupFastWithCode(code uint32) (bool, error) {
	return pt.KillGroupFastBounded(code, 120*time.Millisecond)
}

// KillMainFastWithCode verifies that the original main/root process
// (pt.pgid, pt.rootStart) is STILL alive (non-zombie) and sends SIGKILL.
// When root is verified alive and leads pt.pgid, it signals -pt.pgid so BOTH
// the live main process AND any clean-env same-PGID auxiliary helpers are
// reaped atomically while PGID ownership is kernel-verified (P2-D).
// When root has ALREADY exited/zombied (e.g. main self-SIGKILL 45ms after EOF),
// it returns (false, nil) without signaling auxiliary children so main-process
// self-crash attribution is NEVER masked (P2-4).
func (pt *ProcessTree) KillMainFastWithCode(_ uint32) (bool, error) {
	if pt == nil || pt.pgid <= 0 {
		return false, nil
	}
	rootInfo, ok, err := lookupUnixProc(pt.pgid)
	if err != nil || !ok {
		return false, nil
	}
	if pt.rootStart == "" || rootInfo.start != pt.rootStart {
		// Root PID was reused by an unrelated process — NEVER signal!
		return false, nil
	}
	if rootInfo.pgid == pt.pgid && !isProtectedSelfOrParentPGID(pt.pgid) {
		return safeKillPGID(pt.pgid, syscall.SIGKILL)
	}
	return safeKillPID(pt.pgid, syscall.SIGKILL)
}

// KillGroupFastBounded verifies root/member ownership of -pgid within timeout
// and sends SIGKILL. Returns terminated=true ONLY when the original main/root
// process itself was verified alive and signaled (never for post-root-exit
// auxiliary same-group cleanup, P2-4).
func (pt *ProcessTree) KillGroupFastBounded(_ uint32, timeout time.Duration) (bool, error) {
	if pt == nil || isProtectedSelfOrParentPGID(pt.pgid) {
		return false, nil
	}
	pt.tracker.sync(20 * time.Millisecond)
	// Fast single-PID kernel lookup (<50µs, zero subprocesses, bypasses full-table enum hook).
	if rootInfo, ok, err := lookupUnixProc(pt.pgid); err == nil && ok {
		if pt.rootStart != "" && rootInfo.start == pt.rootStart && rootInfo.pgid == pt.pgid {
			return safeKillPGID(pt.pgid, syscall.SIGKILL)
		}
		// Root PID was reused by a different process — NEVER signal -pgid!
		return false, nil
	}

	// Root already exited — check bounded proc table for verified same-group
	// auxiliary members (e.g. TestEightReap same-group /bin/sleep) and clean
	// them up, while ALWAYS returning terminated=false because the main process
	// was NOT terminated by this call (P2-4).
	ctx := context.Background()
	var cancel context.CancelFunc
	if timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	pt.mu.Lock()
	token := pt.sessionToken
	pt.mu.Unlock()

	type fastScanRes struct {
		procs  map[int]unixProcInfo
		tokens map[int]string
		err    error
	}
	scanCh := make(chan fastScanRes, 1)
	go func() {
		procs, err := listUnixProcsOS(ctx)
		var tm map[int]string
		if err == nil && token != "" {
			tm, _ = findProcsBySessionTokenOS(ctx, token, procs)
		}
		scanCh <- fastScanRes{procs: procs, tokens: tm, err: err}
	}()
	var procs map[int]unixProcInfo
	var tokenMatches map[int]string
	select {
	case res := <-scanCh:
		if res.err != nil {
			return false, nil
		}
		procs, tokenMatches = res.procs, res.tokens
	case <-ctx.Done():
		return false, nil
	}
	if !pt.pgidBelongsToTree(procs, tokenMatches) {
		return false, nil
	}
	_, kErr := safeKillPGID(pt.pgid, syscall.SIGKILL)
	return false, kErr
}

// Kill terminates the identity-verified owned process group AND any verified
// descendant or envp session-token processes (re-checking start-time / envp
// token identity before signaling any PID or -pgid to prevent PID/PGID-reuse
// mis-kills, P1-3 & P1-4).
func (pt *ProcessTree) Kill() error {
	_, err := pt.KillBoundedConfirmed(0)
	return err
}

// KillBounded behaves like Kill but bounds proc/env enumeration to timeout
// (when timeout > 0) so short-lived version probes clean up detached-session
// helpers in milliseconds while never blocking indefinitely on a slow host (P2-1).
func (pt *ProcessTree) KillBounded(timeout time.Duration) error {
	_, err := pt.KillBoundedConfirmed(timeout)
	return err
}

// KillBoundedConfirmed behaves like KillBounded and also reports whether the
// process tree is confirmed dead (no enumeration timeout/error and no surviving
// tracked/root/token/sentinel members). Shares ONE absolute deadline across all
// phases and falls back to direct per-PID verification & signaling when full
// table enumeration times out so already-tracked detached descendants are NEVER
// skipped under slow enumeration (P2-A, P2-02).
func (pt *ProcessTree) KillBoundedConfirmed(timeout time.Duration) (bool, error) {
	if pt == nil || pt.pgid <= 0 {
		return true, nil
	}
	var deadline time.Time
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
	}
	syncBudget := 25 * time.Millisecond
	if !deadline.IsZero() {
		rem := time.Until(deadline)
		if rem/4 < syncBudget {
			syncBudget = max(5*time.Millisecond, rem/4)
		}
	}
	pt.tracker.sync(syncBudget)

	pt.mu.Lock()
	hasToken := pt.sessionToken != ""
	hasDescs := len(pt.descendants) > 0
	initDescVer := pt.descVersion
	eofCh := pt.sentinelEOF
	pt.mu.Unlock()

	sentinelOpen := false
	if eofCh != nil {
		select {
		case <-eofCh:
		default:
			sentinelOpen = true
		}
	}

	// Fast single-PID check: if root is already dead and nothing outside root can
	// exist (no token, no descendants, no open sentinel, no in-flight snapshot),
	// re-verify descVersion & inFlightSnapshots under lock before returning confirmed=true (P1-1, P1-A).
	rootInfo, rootAlive, rootErr := lookupUnixProc(pt.pgid)
	rootVerified := rootErr == nil && rootAlive && pt.rootStart != "" && rootInfo.start == pt.rootStart
	if !rootVerified && rootErr == nil && !hasToken && !hasDescs && !sentinelOpen {
		pt.mu.Lock()
		stillEmpty := pt.descVersion == initDescVer && len(pt.descendants) == 0 && pt.inFlightSnapshots == 0 && !pt.stdioHandoffUnverified
		pt.mu.Unlock()
		if stillEmpty {
			return true, nil
		}
	}

	seq := pt.nextSeq()
	ctx := context.Background()
	var cancel context.CancelFunc
	if !deadline.IsZero() {
		ctx, cancel = context.WithDeadline(ctx, deadline)
		defer cancel()
	}
	var liveProcs map[int]unixProcInfo
	var procsErr error
	var tokenMatches map[int]string
	var tokenErr error
	if !deadline.IsZero() {
		type scanRes struct {
			procs  map[int]unixProcInfo
			tokens map[int]string
			err    error
			tokErr error
		}
		scanCh := make(chan scanRes, 1)
		go func() {
			p, err := listUnixProcsOS(ctx)
			if err == nil {
				pt.publishTableDescendants(seq, p)
			}
			var tm map[int]string
			var tErr error
			if err == nil && hasToken {
				tm, tErr = findProcsBySessionTokenOS(ctx, pt.sessionToken, p)
			}
			scanCh <- scanRes{procs: p, tokens: tm, err: err, tokErr: tErr}
		}()
		select {
		case res := <-scanCh:
			liveProcs, tokenMatches, procsErr, tokenErr = res.procs, res.tokens, res.err, res.tokErr
		case <-ctx.Done():
			procsErr = ctx.Err()
		}
	} else {
		liveProcs, procsErr = listUnixProcsOS(ctx)
		if procsErr == nil {
			pt.publishTableDescendants(seq, liveProcs)
		}
		if procsErr == nil && hasToken {
			tokenMatches, tokenErr = findProcsBySessionTokenOS(ctx, pt.sessionToken, liveProcs)
		}
	}
	if procsErr == nil {
		pt.mergeSnapshot(seq, liveProcs, tokenMatches)
	}

	var firstErr error
	signaledAny := false
	// P1-4 & P1-D: Only signal -pgid if our root (pid, rootStart) or a verified
	// tracked/token member is actually in pt.pgid — NEVER blindly kill a recycled
	// or unverified leaderless PGID!
	canKillPGID := rootVerified && rootInfo.pgid == pt.pgid && !isProtectedSelfOrParentPGID(pt.pgid)
	if !canKillPGID && procsErr == nil {
		canKillPGID = pt.pgidBelongsToTree(liveProcs, tokenMatches)
	}
	if canKillPGID {
		if signaled, err := safeKillPGID(pt.pgid, syscall.SIGKILL); signaled {
			signaledAny = true
		} else if err != nil {
			firstErr = err
		}
	}

	pt.mu.Lock()
	seenVer := pt.descVersion
	descs := make(map[int]trackedUnixDesc, len(pt.descendants))
	for pid, rec := range pt.descendants {
		descs[pid] = rec
	}
	pt.mu.Unlock()

	checked := make(map[int]trackedUnixDesc, len(descs))
	sawUnknown := false

	// Helper to directly verify & signal any newly merged/unverified descendants
	// AND wait for any in-flight SnapshotDescendants under lock before
	// KillBoundedConfirmed finishes (P1-1, P1-A).
	verifyAndKillRemaining := func() {
		type descItem struct {
			pid int
			rec trackedUnixDesc
		}
		for {
			pt.mu.Lock()
			curVer := pt.descVersion
			inFlight := pt.inFlightSnapshots
			idleCh := pt.snapIdleCh
			var unverified []descItem
			for pid, rec := range pt.descendants {
				if isProtectedSelfOrParentPID(pid) || pid == pt.pgid {
					continue
				}
				if doneRec, ok := checked[pid]; ok && doneRec == rec {
					continue
				}
				unverified = append(unverified, descItem{pid: pid, rec: rec})
			}
			if curVer == seenVer && len(unverified) == 0 && inFlight == 0 {
				pt.mu.Unlock()
				return
			}
			seenVer = curVer
			pt.mu.Unlock()

			if len(unverified) == 0 {
				if inFlight > 0 && idleCh != nil {
					if deadline.IsZero() {
						<-idleCh
						continue
					}
					rem := time.Until(deadline)
					if rem <= 0 {
						sawUnknown = true
						return
					}
					t := time.NewTimer(rem)
					select {
					case <-idleCh:
						t.Stop()
						continue
					case <-t.C:
						sawUnknown = true
						return
					}
				}
				continue
			}
			if !deadline.IsZero() && !time.Now().Before(deadline) {
				// Budget exhausted with newly merged/unverified descendants -> NEVER confirm dead!
				sawUnknown = true
				return
			}
			for _, item := range unverified {
				if !deadline.IsZero() && !time.Now().Before(deadline) {
					sawUnknown = true
					return
				}
				if item.rec.startUnknown || item.rec.start == "" {
					// P1-2: startTime was unreadable (stat=EPERM); never blindly
					// signal or drop as dead — check kernel liveness and retain
					// while EPERM persists!
					if verifyDescendantAliveWithUnknown(item.pid, item.rec.start, true) == ProcessDead {
						checked[item.pid] = item.rec
						if item.rec.observedSeq <= seq {
							pt.mu.Lock()
							if cur, exists := pt.descendants[item.pid]; exists && cur == item.rec {
								delete(pt.descendants, item.pid)
							}
							pt.mu.Unlock()
						}
					} else {
						sawUnknown = true
						checked[item.pid] = item.rec
					}
					continue
				}
				info, ok, lErr := lookupUnixProc(item.pid)
				if lErr != nil {
					if errors.Is(lErr, syscall.ESRCH) || os.IsNotExist(lErr) {
						checked[item.pid] = item.rec
						if item.rec.observedSeq <= seq {
							pt.mu.Lock()
							if cur, exists := pt.descendants[item.pid]; exists && cur == item.rec {
								delete(pt.descendants, item.pid)
							}
							pt.mu.Unlock()
						}
					} else {
						sawUnknown = true
						checked[item.pid] = item.rec
					}
					continue
				}
				if !ok || info.start != item.rec.start {
					checked[item.pid] = item.rec
					if item.rec.observedSeq <= seq {
						pt.mu.Lock()
						if cur, exists := pt.descendants[item.pid]; exists && cur == item.rec {
							delete(pt.descendants, item.pid)
						}
						pt.mu.Unlock()
					}
					continue
				}
				if info.pgid == pt.pgid && !canKillPGID {
					if signaled, _ := safeKillPGID(pt.pgid, syscall.SIGKILL); signaled {
						signaledAny = true
					}
				}
				if info.pgid == item.pid {
					_, _ = safeKillPGID(item.pid, syscall.SIGKILL)
				}
				if signaled, err := safeKillPID(item.pid, syscall.SIGKILL); signaled {
					signaledAny = true
				} else if err != nil {
					sawUnknown = true
					if firstErr == nil {
						firstErr = err
					}
				}
				checked[item.pid] = item.rec
			}
		}
	}

	if procsErr != nil {
		// P2-02: Even when full-table enumeration timed out/failed, directly verify
		// and signal EVERY already-recorded (pid, startTime) descendant via fast
		// single-PID lookup instead of skipping them!
		for pid, rec := range descs {
			if isProtectedSelfOrParentPID(pid) || pid == pt.pgid || rec.start == "" {
				checked[pid] = rec
				continue
			}
			if rec.startUnknown || rec.start == "" {
				if verifyDescendantAliveWithUnknown(pid, rec.start, true) == ProcessDead {
					checked[pid] = rec
					if rec.observedSeq <= seq {
						pt.mu.Lock()
						if cur, exists := pt.descendants[pid]; exists && cur == rec {
							delete(pt.descendants, pid)
						}
						pt.mu.Unlock()
					}
				} else {
					checked[pid] = rec
				}
				continue
			}
			info, ok, lErr := lookupUnixProc(pid)
			if lErr != nil {
				checked[pid] = rec
				continue
			}
			if !ok || info.start != rec.start {
				checked[pid] = rec
				if rec.observedSeq <= seq {
					pt.mu.Lock()
					if cur, exists := pt.descendants[pid]; exists && cur.start == rec.start && cur.startUnknown == rec.startUnknown && cur.observedSeq <= seq {
						delete(pt.descendants, pid)
					}
					pt.mu.Unlock()
				}
				continue
			}
			if info.pgid == pt.pgid && !canKillPGID {
				if signaled, _ := safeKillPGID(pt.pgid, syscall.SIGKILL); signaled {
					signaledAny = true
				}
			}
			if info.pgid == pid {
				_, _ = safeKillPGID(pid, syscall.SIGKILL)
			}
			if signaled, err := safeKillPID(pid, syscall.SIGKILL); signaled {
				signaledAny = true
			} else if err != nil && firstErr == nil {
				firstErr = err
			}
			checked[pid] = rec
		}
		verifyAndKillRemaining()
		return false, firstErr
	}

	for pid, rec := range descs {
		if isProtectedSelfOrParentPID(pid) || pid == pt.pgid {
			checked[pid] = rec
			continue
		}
		// PID-reuse safety: verify the PID STILL matches our recorded start-time
		// fingerprint OR still carries our unique envp session token before signaling!
		verified := false
		var verifiedPGID int
		if tokStart, ok := tokenMatches[pid]; ok && (rec.start == "" || tokStart == "" || tokStart == rec.start) {
			verified = true
			if info, ok2 := liveProcs[pid]; ok2 {
				verifiedPGID = info.pgid
			}
		} else if info, ok := liveProcs[pid]; ok && rec.start != "" && info.start == rec.start {
			verified = true
			verifiedPGID = info.pgid
		} else if rec.observedSeq >= seq {
			// Newly observed after this table scan: verify directly via per-PID lookup!
			if info, ok, lErr := lookupUnixProc(pid); lErr == nil && ok && rec.start != "" && info.start == rec.start {
				verified = true
				verifiedPGID = info.pgid
			}
		}
		if !verified {
			switch verifyDescendantAliveWithUnknown(pid, rec.start, rec.startUnknown) {
			case ProcessDead:
				checked[pid] = rec
				if rec.observedSeq <= seq {
					pt.mu.Lock()
					if cur, exists := pt.descendants[pid]; exists && cur.start == rec.start && cur.startUnknown == rec.startUnknown && cur.observedSeq <= seq {
						delete(pt.descendants, pid)
					}
					pt.mu.Unlock()
				}
			case ProcessUnknown:
				sawUnknown = true
				checked[pid] = rec
			case ProcessAlive:
				// Re-check caught a live descendant that missed the table scan!
				if signaled, err := safeKillPID(pid, syscall.SIGKILL); signaled {
					signaledAny = true
				} else if err != nil {
					sawUnknown = true
					if firstErr == nil {
						firstErr = err
					}
				}
				checked[pid] = rec
			}
			continue
		}
		if verifiedPGID == pid {
			_, _ = safeKillPGID(pid, syscall.SIGKILL)
		}
		if signaled, err := safeKillPID(pid, syscall.SIGKILL); signaled {
			signaledAny = true
		} else if err != nil {
			sawUnknown = true
			if firstErr == nil {
				firstErr = err
			}
		}
		checked[pid] = rec
	}

	// P1-1 & P1-A: Re-check under lock for any newly merged/unverified descendants
	// AND refuse confirmed=true when !hasKernelTracker && stdioHandoffUnverified!
	verifyAndKillRemaining()
	pt.mu.Lock()
	unverifiableHandoff := !pt.hasKernelTracker() && pt.stdioHandoffUnverified
	pt.mu.Unlock()
	if tokenErr != nil || sentinelOpen || signaledAny || rootVerified || rootErr != nil || sawUnknown || unverifiableHandoff {
		return false, firstErr
	}
	return true, firstErr
}

// AliveStatus returns a tri-state liveness result (ProcessDead, ProcessAlive,
// or ProcessUnknown when proc/env enumeration fails or times out, P1-3 & P1-4).
// NEVER falls back to unverified kill(pid, 0) on potentially recycled PIDs!
func (pt *ProcessTree) AliveStatus() AliveStatus {
	return pt.AliveStatusBounded(0)
}

// AliveStatusBounded behaves like AliveStatus while bounding proc/env scans to
// timeout (when timeout > 0) so background reapers never block past their shared
// deadline (P2-02).
func (pt *ProcessTree) AliveStatusBounded(timeout time.Duration) AliveStatus {
	if pt == nil || pt.pgid <= 0 {
		return ProcessDead
	}
	var deadline time.Time
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
	}
	syncBudget := 25 * time.Millisecond
	if !deadline.IsZero() {
		rem := time.Until(deadline)
		if rem/4 < syncBudget {
			syncBudget = max(5*time.Millisecond, rem/4)
		}
	}
	pt.tracker.sync(syncBudget)

	pt.mu.Lock()
	// Only short-circuit for truly permanent non-PID-attributable failures
	// (e.g. unsupported Unix OS). Per-candidate opaque (pid, startTime) entries
	// MUST always be re-checked so refs release automatically when they exit (P2-1).
	if pt.unverifiableExhausted && pt.stdioHandoffUnverified && !pt.hasKernelTracker() && len(pt.opaqueCandidates) == 0 && pt.inFlightSnapshots == 0 && len(pt.descendants) == 0 {
		pt.mu.Unlock()
		return ProcessUnknown
	}
	seenVer := pt.descVersion
	descs := make(map[int]trackedUnixDesc, len(pt.descendants))
	for pid, rec := range pt.descendants {
		descs[pid] = rec
	}
	token := pt.sessionToken
	eofCh := pt.sentinelEOF
	pt.mu.Unlock()

	if eofCh != nil {
		select {
		case <-eofCh:
		default:
			return ProcessAlive
		}
	}

	// Fast single-PID kernel checks for root and tracked descendants before any
	// full-table scan (handles P1-01/P2-02 even under slow proc enumeration!).
	if rootInfo, ok, err := lookupUnixProc(pt.pgid); err == nil && ok && pt.rootStart != "" && rootInfo.start == pt.rootStart {
		return ProcessAlive
	}
	sawUnknown := false
	verifiedDead := make(map[int]trackedUnixDesc, len(descs))
	for pid, rec := range descs {
		switch verifyDescendantAliveWithUnknown(pid, rec.start, rec.startUnknown) {
		case ProcessAlive:
			return ProcessAlive
		case ProcessUnknown:
			sawUnknown = true
		}
	}

	seq := pt.nextSeq()
	ctx := context.Background()
	var cancel context.CancelFunc
	if !deadline.IsZero() {
		ctx, cancel = context.WithDeadline(ctx, deadline)
		defer cancel()
	}
	var liveProcs map[int]unixProcInfo
	var procsErr error
	if !deadline.IsZero() {
		type scanRes struct {
			procs map[int]unixProcInfo
			err   error
		}
		scanCh := make(chan scanRes, 1)
		go func() {
			p, err := listUnixProcsOS(ctx)
			scanCh <- scanRes{procs: p, err: err}
		}()
		select {
		case res := <-scanCh:
			liveProcs, procsErr = res.procs, res.err
		case <-ctx.Done():
			procsErr = ctx.Err()
		}
	} else {
		liveProcs, procsErr = listUnixProcsOS(ctx)
	}
	if procsErr != nil {
		// Fail closed: enumeration failed/timed out -> ProcessUnknown!
		return ProcessUnknown
	}
	// Publish any verified parent-child / same-PGID links observed in liveProcs immediately (P1-A).
	pt.publishTableDescendants(seq, liveProcs)

	if rootInfo, ok := liveProcs[pt.pgid]; ok && pt.rootStart != "" && rootInfo.start == pt.rootStart {
		return ProcessAlive
	}

	for pid, rec := range descs {
		if pid <= 1 {
			verifiedDead[pid] = rec
			continue
		}
		if info, ok := liveProcs[pid]; ok && !rec.startUnknown && rec.start != "" && info.start == rec.start {
			return ProcessAlive
		}
		// P1-01 & P1-2: Re-verify directly via per-PID kernel lookup before deleting;
		// never delete a newer observation, a startUnknown (stat=EPERM) entry, or
		// an unverifiable EPERM PID!
		if rec.observedSeq >= seq {
			switch verifyDescendantAliveWithUnknown(pid, rec.start, rec.startUnknown) {
			case ProcessAlive:
				return ProcessAlive
			case ProcessUnknown:
				sawUnknown = true
			case ProcessDead:
				verifiedDead[pid] = rec
			}
			continue
		}
		switch verifyDescendantAliveWithUnknown(pid, rec.start, rec.startUnknown) {
		case ProcessAlive:
			return ProcessAlive
		case ProcessUnknown:
			sawUnknown = true
		case ProcessDead:
			verifiedDead[pid] = rec
			pt.mu.Lock()
			if cur, exists := pt.descendants[pid]; exists && cur.start == rec.start && cur.startUnknown == rec.startUnknown && cur.observedSeq <= seq {
				delete(pt.descendants, pid)
			}
			pt.mu.Unlock()
		}
	}

	// Remove already-confirmed-dead tracked descendants from liveProcs before
	// opaque-env scanning so a just-killed child transitioning through do_exit()
	// never ghosts into findProcsBySessionTokenWithOpaqueOS as an empty-env zombie!
	for pid, deadRec := range verifiedDead {
		if deadRec.startUnknown {
			continue
		}
		if info, ok := liveProcs[pid]; ok && (deadRec.start == "" || info.start == deadRec.start) {
			delete(liveProcs, pid)
		}
	}

	tokenChecked := false
	var tokRes unixOpaqueScanResult
	if token != "" {
		var tokErr error
		if !deadline.IsZero() {
			type tokScanOut struct {
				res unixOpaqueScanResult
				err error
			}
			tokCh := make(chan tokScanOut, 1)
			go func() {
				r, err := findProcsBySessionTokenDetailedOS(ctx, pt.pgid, pt.rootStart, token, liveProcs)
				tokCh <- tokScanOut{res: r, err: err}
			}()
			select {
			case out := <-tokCh:
				tokRes, tokErr = out.res, out.err
			case <-ctx.Done():
				tokErr = ctx.Err()
			}
		} else {
			tokRes, tokErr = findProcsBySessionTokenDetailedOS(ctx, pt.pgid, pt.rootStart, token, liveProcs)
		}
		if tokErr != nil {
			// Fail closed: envp enumeration failed/timed out -> ProcessUnknown!
			if tokRes.opaqueGeneral {
				pt.mu.Lock()
				if pt.stdioHandoffUnverified {
					pt.unverifiableExhausted = true
				}
				pt.mu.Unlock()
			}
			return ProcessUnknown
		}
		tokenChecked = true
		if len(tokRes.opaquePIDs) > 0 {
			pt.mu.Lock()
			if pt.opaqueCandidates == nil {
				pt.opaqueCandidates = make(map[int]string)
			}
			for pid, start := range tokRes.opaquePIDs {
				if isProtectedSelfOrParentPID(pid) || pid == pt.pgid {
					continue
				}
				if deadRec, isDead := verifiedDead[pid]; isDead && !deadRec.startUnknown && (deadRec.start == "" || start == "" || deadRec.start == start) {
					continue
				}
				pt.opaqueCandidates[pid] = start
			}
			pt.mu.Unlock()
		}
		if len(tokRes.matches) > 0 {
			hasVerifiedAlive := false
			pt.mu.Lock()
			for pid, start := range tokRes.matches {
				if !isProtectedSelfOrParentPID(pid) && pid != pt.pgid {
					pt.recordDescendantLocked(pid, start, seq)
					pt.everCapturedTokenDesc = true
					// A positively matched descendant is tracked/killed in pt.descendants,
					// not an opaque candidate.
					delete(pt.opaqueCandidates, pid)
					if start != "" {
						hasVerifiedAlive = true
					} else {
						// P1-2: stat=EPERM with valid environ token — retain identity
						// with startUnknown=true and report ProcessUnknown!
						sawUnknown = true
					}
				}
			}
			pt.mu.Unlock()
			if hasVerifiedAlive {
				return ProcessAlive
			}
		}
	}

	// P1-1 & P2-1: Re-verify liveness of every previously recorded per-candidate
	// opaque (pid, startTime) entry (NEVER signaling/killing them!). Remove any
	// candidate confirmed ProcessDead so refs auto-release once all opaque PIDs exit!
	pt.mu.Lock()
	prevOpaque := make(map[int]string, len(pt.opaqueCandidates))
	for pid, start := range pt.opaqueCandidates {
		prevOpaque[pid] = start
	}
	pt.mu.Unlock()
	for pid, start := range prevOpaque {
		if _, stillOpaque := tokRes.opaquePIDs[pid]; stillOpaque {
			continue
		}
		if deadRec, isDead := verifiedDead[pid]; isDead && !deadRec.startUnknown && (deadRec.start == "" || start == "" || deadRec.start == start) {
			pt.mu.Lock()
			if curStart, ok := pt.opaqueCandidates[pid]; ok && curStart == start {
				delete(pt.opaqueCandidates, pid)
			}
			pt.mu.Unlock()
			continue
		}
		if verifyDescendantAliveWithUnknown(pid, start, start == "") == ProcessDead {
			pt.mu.Lock()
			if curStart, ok := pt.opaqueCandidates[pid]; ok && curStart == start {
				delete(pt.opaqueCandidates, pid)
			}
			pt.mu.Unlock()
		}
	}

	if sawUnknown {
		return ProcessUnknown
	}

	// P1-1 & P1-A: Before returning ProcessDead, re-acquire pt.mu and verify
	// that descVersion did not change, zero unverified descendants remain, AND
	// zero SnapshotDescendants calls are currently in flight! If an in-flight
	// snapshot is still running, wait for it within remaining budget (returning
	// ProcessUnknown if budget expires — NEVER ProcessDead!).
	type descItem struct {
		pid int
		rec trackedUnixDesc
	}
	for {
		pt.mu.Lock()
		curVer := pt.descVersion
		inFlight := pt.inFlightSnapshots
		idleCh := pt.snapIdleCh
		var unverified []descItem
		for pid, rec := range pt.descendants {
			if pid <= 1 {
				continue
			}
			if deadRec, ok := verifiedDead[pid]; ok && deadRec == rec {
				continue
			}
			unverified = append(unverified, descItem{pid: pid, rec: rec})
		}
		if curVer == seenVer && len(unverified) == 0 && inFlight == 0 {
			// P1-1, P1-2, P2-1: On no-kqueue hosts (!hasKernelTracker), when a
			// pending/detached stdio handoff is active:
			//   - NEVER let a sibling's token match clear protection for another
			//     live opaque/empty-token/SIP/EACCES candidate!
			//   - NEVER clear while ANY recorded per-candidate (pid, startTime)
			//     opaque process is still alive OR while stdio pipes are still open!
			//   - NEVER park permanently while tracking per-candidate (pid, startTime)
			//     liveness: once ALL tracked descs, root, AND ALL recorded opaque
			//     candidates are confirmed dead AND a clean rescan sees 0 remaining
			//     opaque/incomplete candidates AND both pipes are closed, clear the
			//     handoff automatically and return ProcessDead!
			if !pt.hasKernelTracker() && pt.stdioHandoffUnverified {
				pipesClosed := !PipeHasLiveWriter(pt.stdioOutR) && !PipeHasLiveReader(pt.stdioInW)
				if tokRes.opaqueGeneral {
					pt.unverifiableExhausted = true
					pt.mu.Unlock()
					return ProcessUnknown
				}
				if !pipesClosed || len(pt.opaqueCandidates) > 0 {
					pt.unverifiableExhausted = false
					pt.mu.Unlock()
					return ProcessUnknown
				}
				samePGIDKillExplained := pt.killInitiatedHandoff &&
					pt.preKillScanComplete &&
					!pt.preKillScanIncomplete &&
					!pt.preKillHadDetached &&
					!pt.handoffScanIncomplete &&
					!pt.handoffSawDetached &&
					(len(pt.preKillSamePGIDOut) > 0 || len(pt.preKillSamePGIDIn) > 0)
				if samePGIDKillExplained {
					for pid, start := range pt.preKillSamePGIDOut {
						if verifyDescendantAliveNow(pid, start) != ProcessDead {
							samePGIDKillExplained = false
							break
						}
					}
				}
				if samePGIDKillExplained {
					for pid, start := range pt.preKillSamePGIDIn {
						if verifyDescendantAliveNow(pid, start) != ProcessDead {
							samePGIDKillExplained = false
							break
						}
					}
				}
				cleanNoTokenFallback := token == "" &&
					!pt.preKillScanIncomplete && !pt.preKillHadDetached &&
					!pt.handoffScanIncomplete && !pt.handoffSawDetached
				if samePGIDKillExplained || tokenChecked || cleanNoTokenFallback {
					pt.stdioHandoffUnverified = false
					pt.unverifiableExhausted = false
					pt.preKillScanIncomplete = false
					pt.handoffScanIncomplete = false
					pt.mu.Unlock()
					break
				}
				pt.unverifiableExhausted = true
				pt.mu.Unlock()
				return ProcessUnknown
			}
			pt.mu.Unlock()
			break
		}
		seenVer = curVer
		pt.mu.Unlock()

		if len(unverified) == 0 {
			if inFlight > 0 && idleCh != nil {
				if deadline.IsZero() {
					<-idleCh
					continue
				}
				rem := time.Until(deadline)
				if rem <= 0 {
					return ProcessUnknown
				}
				t := time.NewTimer(rem)
				select {
				case <-idleCh:
					t.Stop()
					continue
				case <-t.C:
					return ProcessUnknown
				}
			}
			continue
		}
		// Newly merged / unverified descendants exist: if bounded budget is
		// exhausted, fail closed with ProcessUnknown (NEVER ProcessDead!).
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			return ProcessUnknown
		}
		for _, item := range unverified {
			if !deadline.IsZero() && !time.Now().Before(deadline) {
				return ProcessUnknown
			}
			switch verifyDescendantAliveWithUnknown(item.pid, item.rec.start, item.rec.startUnknown) {
			case ProcessAlive:
				return ProcessAlive
			case ProcessUnknown:
				return ProcessUnknown
			case ProcessDead:
				verifiedDead[item.pid] = item.rec
				if item.rec.observedSeq <= seq {
					pt.mu.Lock()
					if cur, exists := pt.descendants[item.pid]; exists && cur == item.rec {
						delete(pt.descendants, item.pid)
					}
					pt.mu.Unlock()
				}
			}
		}
	}
	return ProcessDead
}

// Alive reports whether the tracked process tree is alive or indeterminate
// (fail-closed: ProcessUnknown returns true).
func (pt *ProcessTree) Alive() bool {
	return pt.AliveStatus() != ProcessDead
}

// Close releases any OS resources held by ProcessTree.
func (pt *ProcessTree) Close() error {
	if pt == nil {
		return nil
	}
	pt.tracker.stop()
	pt.mu.Lock()
	r := pt.sentinelR
	pt.sentinelR = nil
	pt.stdioOutR = nil
	pt.stdioInW = nil
	unregTok := ""
	if pt.tokenRegistered {
		pt.tokenRegistered = false
		unregTok = pt.sessionToken
	}
	pt.mu.Unlock()
	if unregTok != "" {
		unregisterActiveSessionToken(unregTok)
	}
	if r != nil {
		return r.Close()
	}
	return nil
}

// KillProcessGroup forcefully terminates the Unix process group led by pgid.
func KillProcessGroup(pgid int) {
	_, _ = safeKillPGID(pgid, syscall.SIGKILL)
}

// ProcessGroupAlive reports whether any process in Unix process group pgid is
// still alive.
func ProcessGroupAlive(pgid int) bool {
	if pgid <= 0 {
		return false
	}
	err := syscall.Kill(-pgid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// FindProcsBySessionTokenForTest exposes exact envp token scanning for unit tests.
func FindProcsBySessionTokenForTest(ctx context.Context, token string) ([]int, error) {
	procs, err := listUnixProcsOS(ctx)
	if err != nil {
		return nil, err
	}
	matches, err := findProcsBySessionTokenOS(ctx, token, procs)
	if err != nil {
		return nil, err
	}
	out := make([]int, 0, len(matches))
	for pid := range matches {
		out = append(out, pid)
	}
	return out, nil
}
