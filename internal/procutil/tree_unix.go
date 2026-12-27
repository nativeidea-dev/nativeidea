//go:build unix

package procutil

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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

// unixEnumHookMu guards optional test hook for simulating slow process enumeration.
var (
	unixEnumHookMu sync.RWMutex
	unixEnumHook   func(ctx context.Context)
)

// SetProcessEnumHookForTest installs a test-only callback invoked before Unix
// process enumeration (returns a restore function).
func SetProcessEnumHookForTest(fn func(ctx context.Context)) func() {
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

func runUnixEnumHook(ctx context.Context) {
	unixEnumHookMu.RLock()
	fn := unixEnumHook
	unixEnumHookMu.RUnlock()
	if fn != nil {
		fn(ctx)
	}
}

// ProcessTree tracks a spawned Unix process group, PID+start-time verified
// descendant identities (preventing PID-reuse mis-kills), a unique per-session
// environment token (P1-03, P2-06), and an optional inherited sentinel pipe.
type ProcessTree struct {
	mu           sync.Mutex
	pgid         int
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
	pt := &ProcessTree{
		pgid:         cmd.Process.Pid,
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

type unixProcInfo struct {
	pid   int
	ppid  int
	start string // OS process start-time fingerprint (lstart on BSD/macOS, stat field 22 or lstart on Linux)
}

func listUnixProcs(ctx context.Context) map[int]unixProcInfo {
	runUnixEnumHook(ctx)
	if ctx.Err() != nil {
		return nil
	}
	// On Linux, read /proc/<pid>/stat directly (zero subprocesses) so ppid and
	// start-time use the exact same canonical field-22 jiffies format as
	// findProcsBySessionToken!
	if runtime.GOOS == "linux" {
		if entries, err := os.ReadDir("/proc"); err == nil {
			procs := make(map[int]unixProcInfo, len(entries))
			for _, ent := range entries {
				if !ent.IsDir() {
					continue
				}
				pid, convErr := strconv.Atoi(ent.Name())
				if convErr != nil || pid <= 1 {
					continue
				}
				ppid, start, ok := linuxProcPPIDAndStartTime(ent.Name())
				if !ok {
					continue
				}
				procs[pid] = unixProcInfo{pid: pid, ppid: ppid, start: start}
			}
			return procs
		}
	}

	cmdCtx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(cmdCtx, "ps", "-axo", "pid=,ppid=,lstart=").Output()
	if err != nil {
		return nil
	}
	procs := make(map[int]unixProcInfo, 128)
	for _, line := range bytes.Split(out, []byte{'\n'}) {
		s := strings.TrimSpace(string(line))
		if s == "" {
			continue
		}
		fields := strings.Fields(s)
		if len(fields) < 3 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil || pid <= 1 {
			continue
		}
		start := strings.Join(fields[2:], " ")
		procs[pid] = unixProcInfo{pid: pid, ppid: ppid, start: start}
	}
	return procs
}

func linuxProcPPIDAndStartTime(pidStr string) (int, string, bool) {
	b, err := os.ReadFile(filepath.Join("/proc", pidStr, "stat"))
	if err != nil {
		return 0, "", false
	}
	// Comm field is enclosed in parentheses and may contain spaces; split after last ')'.
	idx := bytes.LastIndexByte(b, ')')
	if idx < 0 || idx+2 >= len(b) {
		return 0, "", false
	}
	fields := strings.Fields(string(b[idx+2:]))
	// Field 3 (state)=fields[0], field 4 (ppid)=fields[1], field 22 (starttime)=fields[19].
	if len(fields) <= 19 {
		return 0, "", false
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil {
		return 0, "", false
	}
	return ppid, fields[19], true
}

// findProcsBySessionToken locates all live Unix processes whose environment
// carries SessionEnvKey=<token> (surviving setsid(), close_fds=True, and
// launcher exit!) returning pid -> start-time identity fingerprint.
func findProcsBySessionToken(ctx context.Context, token string) map[int]string {
	if token == "" {
		return nil
	}
	runUnixEnumHook(ctx)
	if ctx.Err() != nil {
		return nil
	}
	needle := SessionEnvKey + "=" + token
	selfPID := os.Getpid()
	matches := make(map[int]string)

	// Fast, zero-subprocess /proc scan on Linux.
	if runtime.GOOS == "linux" {
		entries, err := os.ReadDir("/proc")
		if err == nil {
			needleBytes := []byte(needle)
			for _, ent := range entries {
				if !ent.IsDir() {
					continue
				}
				pid, convErr := strconv.Atoi(ent.Name())
				if convErr != nil || pid <= 1 || pid == selfPID {
					continue
				}
				envBytes, readErr := os.ReadFile(filepath.Join("/proc", ent.Name(), "environ"))
				if readErr != nil || !linuxEnvironHasExact(envBytes, needleBytes) {
					continue
				}
				// Read /proc/<pid>/stat field 22 (starttime) as exact PID-reuse fingerprint.
				start := linuxProcStartTime(ent.Name())
				matches[pid] = start
			}
			return matches
		}
	}

	// Portable macOS/BSD/fallback scan via `ps eww -axo pid=,lstart=,command=`.
	cmdCtx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(cmdCtx, "ps", "eww", "-axo", "pid=,lstart=,command=").Output()
	if err != nil {
		return nil
	}
	for _, line := range bytes.Split(out, []byte{'\n'}) {
		s := strings.TrimSpace(string(line))
		if s == "" || !containsEnvToken(s, needle) {
			continue
		}
		fields := strings.Fields(s)
		// lstart has 5 fields (e.g. "Sun Dec 27 07:52:14 2026"), pid is field 0.
		if len(fields) < 7 {
			continue
		}
		pid, convErr := strconv.Atoi(fields[0])
		if convErr != nil || pid <= 1 || pid == selfPID {
			continue
		}
		start := strings.Join(fields[1:6], " ")
		matches[pid] = start
	}
	return matches
}

func linuxEnvironHasExact(envBytes, needle []byte) bool {
	for _, entry := range bytes.Split(envBytes, []byte{0}) {
		if bytes.Equal(entry, needle) {
			return true
		}
	}
	return false
}

func linuxProcStartTime(pidStr string) string {
	_, start, _ := linuxProcPPIDAndStartTime(pidStr)
	return start
}

func containsEnvToken(line, needle string) bool {
	idx := strings.Index(line, needle)
	for idx >= 0 {
		beforeOK := idx == 0 || line[idx-1] == ' ' || line[idx-1] == '\t'
		afterIdx := idx + len(needle)
		afterOK := afterIdx == len(line) || line[afterIdx] == ' ' || line[afterIdx] == '\t'
		if beforeOK && afterOK {
			return true
		}
		next := strings.Index(line[idx+1:], needle)
		if next < 0 {
			return false
		}
		idx = idx + 1 + next
	}
	return false
}

// SnapshotDescendants walks the Unix process table AND scans session-token
// processes, storing PID+start-time identity tuples (preventing PID-reuse
// mis-kills).
func (pt *ProcessTree) SnapshotDescendants() {
	if pt == nil || pt.pgid <= 0 {
		return
	}
	ctx := context.Background()
	procs := listUnixProcs(ctx)
	childrenByPPID := make(map[int][]int, len(procs))
	for _, p := range procs {
		if p.ppid > 0 {
			childrenByPPID[p.ppid] = append(childrenByPPID[p.ppid], p.pid)
		}
	}

	tokenMatches := findProcsBySessionToken(ctx, pt.sessionToken)

	pt.mu.Lock()
	defer pt.mu.Unlock()
	queue := make([]int, 0, 1+len(pt.descendants))
	visited := make(map[int]struct{}, 1+len(pt.descendants))
	queue = append(queue, pt.pgid)
	visited[pt.pgid] = struct{}{}
	for d, start := range pt.descendants {
		if info, alive := procs[d]; alive && (start == "" || info.start == start) {
			if _, ok := visited[d]; !ok {
				visited[d] = struct{}{}
				queue = append(queue, d)
			}
		} else if len(procs) > 0 {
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

// KillGroupFast immediately terminates ONLY the direct Unix process group
// (-pgid) with ZERO process enumeration overhead (P1-05, P2-05).
func (pt *ProcessTree) KillGroupFast() error {
	if pt == nil || pt.pgid <= 0 {
		return nil
	}
	err := syscall.Kill(-pt.pgid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

// Kill terminates the owned process group AND any verified descendant or
// session-token processes (re-checking start-time / token identity before
// signaling any PID outside -pgid to prevent PID-reuse mis-kills).
// Skips expensive process enumeration when -pgid is already dead and no
// session token, sentinel, or tracked descendants are active (P2-05).
func (pt *ProcessTree) Kill() error {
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
	pgAlive := ProcessGroupAlive(pt.pgid)

	// Fast path (P2-05): if nothing can possibly be alive outside -pgid and
	// -pgid itself is already dead, return immediately without spawning `ps`!
	if !pgAlive && !hasToken && !hasDescs && !sentinelOpen {
		return nil
	}

	// Capture descendants BEFORE killing the launcher (before reparenting!),
	// only enumerating when a session token, sentinel, or live group exists.
	var liveProcs map[int]unixProcInfo
	var tokenMatches map[int]string
	if hasToken || sentinelOpen || hasDescs {
		pt.SnapshotDescendants()
		ctx := context.Background()
		liveProcs = listUnixProcs(ctx)
		if hasToken {
			tokenMatches = findProcsBySessionToken(ctx, pt.sessionToken)
		}
	}

	var firstErr error
	if err := syscall.Kill(-pt.pgid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		firstErr = err
	}

	pt.mu.Lock()
	descs := make(map[int]string, len(pt.descendants))
	for pid, start := range pt.descendants {
		descs[pid] = start
	}
	pt.mu.Unlock()

	selfPID := os.Getpid()
	for pid, wantStart := range descs {
		if pid <= 1 || pid == pt.pgid || pid == selfPID {
			continue
		}
		// PID-reuse safety: verify the PID STILL matches our recorded start-time
		// fingerprint OR still carries our unique session token before signaling!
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
		if dpgid, gErr := syscall.Getpgid(pid); gErr == nil && dpgid == pid {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		}
		if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// Alive reports whether the tracked Unix process group, any identity-verified
// descendant PID, any live process carrying our sessionToken (P1-03), or the
// inherited sentinel pipe is still alive/open.
func (pt *ProcessTree) Alive() bool {
	if pt == nil || pt.pgid <= 0 {
		return false
	}
	if ProcessGroupAlive(pt.pgid) {
		return true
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
			return true
		}
	}

	if token != "" {
		tokenMatches := findProcsBySessionToken(context.Background(), token)
		if len(tokenMatches) > 0 {
			pt.mu.Lock()
			for pid, start := range tokenMatches {
				if pid > 1 && pid != os.Getpid() {
					pt.descendants[pid] = start
				}
			}
			pt.mu.Unlock()
			return true
		}
	}

	if len(descs) > 0 {
		liveProcs := listUnixProcs(context.Background())
		for pid, wantStart := range descs {
			if pid <= 1 {
				continue
			}
			if len(liveProcs) > 0 {
				info, ok := liveProcs[pid]
				if !ok || (wantStart != "" && info.start != wantStart) {
					// Exited or PID reused — evict!
					pt.mu.Lock()
					delete(pt.descendants, pid)
					pt.mu.Unlock()
					continue
				}
				return true
			}
			err := syscall.Kill(pid, 0)
			if err == nil || errors.Is(err, syscall.EPERM) {
				return true
			}
		}
	}
	return false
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
