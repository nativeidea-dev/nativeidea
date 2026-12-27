//go:build unix

package procutil

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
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

// ExitWasProbeForceKill reports whether err represents a probe-initiated force kill.
func ExitWasProbeForceKill(err error) bool {
	return ExitWasSignaledByKill(err)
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
	pid   int
	ppid  int
	pgid  int
	uid   uint32
	start string // OS kernel process start-time identity fingerprint
}

// ProcessTree tracks a spawned Unix process group, root (pid, startTime)
// identity, PID+start-time verified descendant identities (preventing
// PID/PGID-reuse mis-kills), a unique per-session envp token (P1-3), and an
// optional inherited sentinel pipe.
type ProcessTree struct {
	mu           sync.Mutex
	pgid         int
	rootStart    string
	sessionToken string
	descendants  map[int]string // pid -> start-time identity fingerprint
	sentinelR    *os.File
	sentinelEOF  chan struct{}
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
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		if sentinel != nil {
			sentinel.CloseOnStartError()
		}
		return nil
	}
	rootStart := ""
	if info, ok, err := lookupUnixProc(cmd.Process.Pid); err == nil && ok {
		rootStart = info.start
	}
	pt := &ProcessTree{
		pgid:         cmd.Process.Pid,
		rootStart:    rootStart,
		sessionToken: strings.TrimSpace(sessionToken),
		descendants:  make(map[int]string),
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
	return pt
}

// SnapshotDescendants walks the Unix process table AND scans envp session-token
// processes, storing PID+start-time identity tuples (preventing PID-reuse
// mis-kills).
func (pt *ProcessTree) SnapshotDescendants() {
	if pt == nil || pt.pgid <= 0 {
		return
	}
	ctx := context.Background()
	procs, err := listUnixProcsOS(ctx)
	if err != nil {
		return
	}
	var tokenMatches map[int]string
	if pt.sessionToken != "" {
		tokenMatches, _ = findProcsBySessionTokenOS(ctx, pt.sessionToken, procs)
	}
	pt.mergeSnapshot(procs, tokenMatches)
}

func (pt *ProcessTree) mergeSnapshot(procs map[int]unixProcInfo, tokenMatches map[int]string) {
	childrenByPPID := make(map[int][]int, len(procs))
	for _, p := range procs {
		if p.ppid > 0 {
			childrenByPPID[p.ppid] = append(childrenByPPID[p.ppid], p.pid)
		}
	}

	pt.mu.Lock()
	defer pt.mu.Unlock()
	queue := make([]int, 0, 1+len(pt.descendants))
	visited := make(map[int]struct{}, 1+len(pt.descendants))
	if rootInfo, ok := procs[pt.pgid]; ok && pt.rootStart != "" && rootInfo.start == pt.rootStart {
		queue = append(queue, pt.pgid)
		visited[pt.pgid] = struct{}{}
	}
	for d, start := range pt.descendants {
		if info, alive := procs[d]; alive && start != "" && info.start == start {
			if _, ok := visited[d]; !ok {
				visited[d] = struct{}{}
				queue = append(queue, d)
			}
		} else {
			// Process exited or PID was reused by an unrelated process — drop!
			delete(pt.descendants, d)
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
				pt.descendants[child] = info.start
			}
			queue = append(queue, child)
		}
	}
	for pid, start := range tokenMatches {
		if pid == selfPID || pid <= 1 || pid == pt.pgid {
			continue
		}
		if _, exists := pt.descendants[pid]; !exists {
			pt.descendants[pid] = start
		}
	}
}

// pgidBelongsToTree reports whether pt.pgid is verified to still belong to our
// original root (pid, rootStart) OR to at least one verified tracked descendant,
// verified envp session-token member, OR same-group child whose group leader
// (pid == pt.pgid) exited without being recycled (fixing TestEightReap same-group
// SIP /bin/sleep cleanup while NEVER killing a recycled unrelated PGID, P1-4 & P2-2).
func (pt *ProcessTree) pgidBelongsToTree(procs map[int]unixProcInfo, tokenMatches map[int]string) bool {
	if pt == nil || pt.pgid <= 0 {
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
	descs := make(map[int]string, len(pt.descendants))
	for pid, start := range pt.descendants {
		descs[pid] = start
	}
	eofCh := pt.sentinelEOF
	pt.mu.Unlock()

	for pid, wantStart := range descs {
		if info, ok := procs[pid]; ok && wantStart != "" && info.start == wantStart && info.pgid == pt.pgid {
			return true
		}
	}
	for pid := range tokenMatches {
		if info, ok := procs[pid]; ok && info.pgid == pt.pgid {
			return true
		}
	}
	// Root leader (pid == pt.pgid) has exited and NO new process has reused
	// pid == pt.pgid! In POSIX/XNU/Linux, pgid stays reserved while any child
	// from our original process group remains alive. Verify same UID and
	// startTime >= pt.rootStart (and reasonable proximity or open sentinel) so
	// same-group SIP binaries (e.g. /bin/sleep in TestEightReap) are reaped
	// cleanly while stale recycled PGIDs are never touched!
	if pt.rootStart != "" {
		selfUID := uint32(os.Getuid())
		sentinelOpen := false
		if eofCh != nil {
			select {
			case <-eofCh:
			default:
				sentinelOpen = true
			}
		}
		for pid, info := range procs {
			if pid == pt.pgid || info.pgid != pt.pgid {
				continue
			}
			if info.uid != 0 && info.uid != selfUID {
				continue
			}
			if sentinelOpen || info.ppid == pt.pgid || unixStartTimeAtOrAfter(info.start, pt.rootStart) {
				return true
			}
		}
	}
	return false
}

func unixStartTimeAtOrAfter(candidate, rootStart string) bool {
	if candidate == "" || rootStart == "" {
		return false
	}
	parseNum := func(s string) (float64, bool) {
		v, err := strconv.ParseFloat(s, 64)
		return v, err == nil
	}
	c, ok1 := parseNum(candidate)
	r, ok2 := parseNum(rootStart)
	if !ok1 || !ok2 {
		return false
	}
	// Child must have started at or after root (allowing tiny clock jitter) and
	// reject bogus synthetic stale timestamps like "0.000001".
	return r > 1.0 && c+0.05 >= r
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

// KillGroupFastBounded verifies root/member ownership of -pgid within timeout
// and sends SIGKILL.
func (pt *ProcessTree) KillGroupFastBounded(_ uint32, timeout time.Duration) (bool, error) {
	if pt == nil || pt.pgid <= 0 {
		return false, nil
	}
	// Fast single-PID kernel lookup (<50µs, zero subprocesses, bypasses full-table enum hook).
	if rootInfo, ok, err := lookupUnixProc(pt.pgid); err == nil && ok {
		if pt.rootStart != "" && rootInfo.start == pt.rootStart && rootInfo.pgid == pt.pgid {
			kErr := syscall.Kill(-pt.pgid, syscall.SIGKILL)
			if errors.Is(kErr, syscall.ESRCH) {
				return false, nil
			}
			return kErr == nil, kErr
		}
		// Root PID was reused by a different process — NEVER signal -pgid!
		return false, nil
	}

	// Root already exited — check bounded proc table for verified same-group
	// members (e.g. TestEightReap same-group /bin/sleep) without blocking!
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
	kErr := syscall.Kill(-pt.pgid, syscall.SIGKILL)
	if errors.Is(kErr, syscall.ESRCH) {
		return false, nil
	}
	return kErr == nil, kErr
}

// Kill terminates the identity-verified owned process group AND any verified
// descendant or envp session-token processes (re-checking start-time / envp
// token identity before signaling any PID or -pgid to prevent PID/PGID-reuse
// mis-kills, P1-3 & P1-4).
func (pt *ProcessTree) Kill() error {
	return pt.KillBounded(0)
}

// KillBounded behaves like Kill but bounds proc/env enumeration to timeout
// (when timeout > 0) so short-lived version probes clean up detached-session
// helpers in milliseconds while never blocking indefinitely on a slow host (P2-1).
func (pt *ProcessTree) KillBounded(timeout time.Duration) error {
	if pt == nil || pt.pgid <= 0 {
		return nil
	}
	pt.mu.Lock()
	hasToken := pt.sessionToken != ""
	hasDescs := len(pt.descendants) > 0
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
	// exist (no token, no descendants, no open sentinel), return immediately!
	rootInfo, rootAlive, rootErr := lookupUnixProc(pt.pgid)
	rootVerified := rootErr == nil && rootAlive && pt.rootStart != "" && rootInfo.start == pt.rootStart
	if !rootVerified && !hasToken && !hasDescs && !sentinelOpen {
		return nil
	}

	ctx := context.Background()
	var cancel context.CancelFunc
	if timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	var liveProcs map[int]unixProcInfo
	var procsErr error
	var tokenMatches map[int]string
	if timeout > 0 {
		type scanRes struct {
			procs  map[int]unixProcInfo
			tokens map[int]string
			err    error
		}
		scanCh := make(chan scanRes, 1)
		go func() {
			p, err := listUnixProcsOS(ctx)
			var tm map[int]string
			if err == nil && hasToken {
				tm, _ = findProcsBySessionTokenOS(ctx, pt.sessionToken, p)
			}
			scanCh <- scanRes{procs: p, tokens: tm, err: err}
		}()
		select {
		case res := <-scanCh:
			liveProcs, tokenMatches, procsErr = res.procs, res.tokens, res.err
		case <-ctx.Done():
			procsErr = ctx.Err()
		}
	} else {
		liveProcs, procsErr = listUnixProcsOS(ctx)
		if procsErr == nil && hasToken {
			tokenMatches, _ = findProcsBySessionTokenOS(ctx, pt.sessionToken, liveProcs)
		}
	}
	if procsErr == nil {
		pt.mergeSnapshot(liveProcs, tokenMatches)
	}

	var firstErr error
	// P1-4: Only signal -pgid if our root (pid, rootStart) or a verified member
	// is actually in pt.pgid — NEVER blindly kill a recycled/unrelated PGID!
	canKillPGID := rootVerified && rootInfo.pgid == pt.pgid
	if !canKillPGID && procsErr == nil {
		canKillPGID = pt.pgidBelongsToTree(liveProcs, tokenMatches)
	}
	if canKillPGID {
		if err := syscall.Kill(-pt.pgid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			firstErr = err
		}
	}

	pt.mu.Lock()
	descs := make(map[int]string, len(pt.descendants))
	for pid, start := range pt.descendants {
		descs[pid] = start
	}
	pt.mu.Unlock()

	if procsErr != nil {
		return firstErr
	}

	selfPID := os.Getpid()
	for pid, wantStart := range descs {
		if pid <= 1 || pid == pt.pgid || pid == selfPID {
			continue
		}
		// PID-reuse safety: verify the PID STILL matches our recorded start-time
		// fingerprint OR still carries our unique envp session token before signaling!
		verified := false
		if tokStart, ok := tokenMatches[pid]; ok && (wantStart == "" || tokStart == "" || tokStart == wantStart) {
			verified = true
		} else if info, ok := liveProcs[pid]; ok && wantStart != "" && info.start == wantStart {
			verified = true
		}
		if !verified {
			pt.mu.Lock()
			delete(pt.descendants, pid)
			pt.mu.Unlock()
			continue
		}
		if info, ok := liveProcs[pid]; ok && info.pgid == pid {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		}
		if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// AliveStatus returns a tri-state liveness result (ProcessDead, ProcessAlive,
// or ProcessUnknown when proc/env enumeration fails or times out, P1-3 & P1-4).
// NEVER falls back to unverified kill(pid, 0) on potentially recycled PIDs!
func (pt *ProcessTree) AliveStatus() AliveStatus {
	if pt == nil || pt.pgid <= 0 {
		return ProcessDead
	}
	pt.mu.Lock()
	descs := make(map[int]string, len(pt.descendants))
	for pid, start := range pt.descendants {
		descs[pid] = start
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

	ctx := context.Background()
	liveProcs, procsErr := listUnixProcsOS(ctx)
	if procsErr != nil {
		// Fail closed: enumeration failed/timed out -> ProcessUnknown!
		return ProcessUnknown
	}

	if rootInfo, ok := liveProcs[pt.pgid]; ok && pt.rootStart != "" && rootInfo.start == pt.rootStart {
		return ProcessAlive
	}

	for pid, wantStart := range descs {
		if pid <= 1 {
			continue
		}
		info, ok := liveProcs[pid]
		if !ok || wantStart == "" || info.start != wantStart {
			pt.mu.Lock()
			delete(pt.descendants, pid)
			pt.mu.Unlock()
			continue
		}
		return ProcessAlive
	}

	if token != "" {
		tokenMatches, tokErr := findProcsBySessionTokenOS(ctx, token, liveProcs)
		if tokErr != nil {
			// Fail closed: envp enumeration failed/timed out -> ProcessUnknown!
			return ProcessUnknown
		}
		if len(tokenMatches) > 0 {
			pt.mu.Lock()
			for pid, start := range tokenMatches {
				if pid > 1 && pid != os.Getpid() {
					pt.descendants[pid] = start
				}
			}
			pt.mu.Unlock()
			return ProcessAlive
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
	pt.mu.Lock()
	r := pt.sentinelR
	pt.sentinelR = nil
	pt.mu.Unlock()
	if r != nil {
		return r.Close()
	}
	return nil
}

// KillProcessGroup forcefully terminates the Unix process group led by pgid.
func KillProcessGroup(pgid int) {
	if pgid <= 0 {
		return
	}
	_ = syscall.Kill(-pgid, syscall.SIGKILL)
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
