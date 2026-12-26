//go:build unix

package procutil

import (
	"bytes"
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
// AttachProcessTreeWithSentinel after cmd.Start succeeds.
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

// ProcessTree tracks a spawned Unix process group, captured descendant PIDs
// (including detached setsid children), and an optional inherited sentinel pipe
// for reliable teardown and liveness checks.
type ProcessTree struct {
	mu          sync.Mutex
	pgid        int
	descendants map[int]struct{}
	sentinelR   *os.File
	sentinelEOF chan struct{}
}

// AttachProcessTree binds a ProcessTree handle to an already-started cmd.
func AttachProcessTree(cmd *exec.Cmd) *ProcessTree {
	return AttachProcessTreeWithSentinel(cmd, nil)
}

// AttachProcessTreeWithSentinel binds a ProcessTree handle and takes ownership
// of sentinel (closing the parent's write-end immediately so EOF fires only
// once every inheriting child/grandchild exits).
func AttachProcessTreeWithSentinel(cmd *exec.Cmd, sentinel *SentinelPipe) *ProcessTree {
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		if sentinel != nil {
			sentinel.CloseOnStartError()
		}
		return nil
	}
	pt := &ProcessTree{
		pgid:        cmd.Process.Pid,
		descendants: make(map[int]struct{}),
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

// SnapshotDescendants walks the Unix process table to capture all current
// descendant PIDs of the tracked root (and any already-known descendants)
// before the launcher exits and reparents detached children to PID 1.
func (pt *ProcessTree) SnapshotDescendants() {
	if pt == nil || pt.pgid <= 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-axo", "pid=,ppid=").Output()
	if err != nil {
		return
	}
	childrenByPPID := make(map[int][]int, 64)
	for _, line := range bytes.Split(out, []byte{'\n'}) {
		fields := strings.Fields(string(line))
		if len(fields) < 2 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil || pid <= 1 || ppid <= 0 {
			continue
		}
		childrenByPPID[ppid] = append(childrenByPPID[ppid], pid)
	}

	pt.mu.Lock()
	defer pt.mu.Unlock()
	queue := make([]int, 0, 1+len(pt.descendants))
	visited := make(map[int]struct{}, 1+len(pt.descendants))
	queue = append(queue, pt.pgid)
	visited[pt.pgid] = struct{}{}
	for d := range pt.descendants {
		if _, ok := visited[d]; !ok {
			visited[d] = struct{}{}
			queue = append(queue, d)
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
			pt.descendants[child] = struct{}{}
			queue = append(queue, child)
		}
	}
}

// Kill snapshots descendants (capturing any setsid children before launcher
// reparenting) and forcefully terminates the process group and every tracked
// descendant PID.
func (pt *ProcessTree) Kill() error {
	if pt == nil || pt.pgid <= 0 {
		return nil
	}
	pt.SnapshotDescendants()

	var firstErr error
	if err := syscall.Kill(-pt.pgid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		firstErr = err
	}

	pt.mu.Lock()
	descs := make([]int, 0, len(pt.descendants))
	for pid := range pt.descendants {
		descs = append(descs, pid)
	}
	pt.mu.Unlock()

	for _, pid := range descs {
		if pid <= 1 || pid == pt.pgid {
			continue
		}
		// If a descendant created its own session/process group (pgid == pid),
		// kill that group too without ever risking signaling the parent IDE's pgid.
		if dpgid, gErr := syscall.Getpgid(pid); gErr == nil && dpgid == pid {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		}
		if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// Alive reports whether the tracked Unix process group, any captured descendant
// PID, or the inherited sentinel pipe is still alive/open.
func (pt *ProcessTree) Alive() bool {
	if pt == nil || pt.pgid <= 0 {
		return false
	}
	if ProcessGroupAlive(pt.pgid) {
		return true
	}
	pt.mu.Lock()
	descs := make([]int, 0, len(pt.descendants))
	for pid := range pt.descendants {
		descs = append(descs, pid)
	}
	eofCh := pt.sentinelEOF
	pt.mu.Unlock()

	for _, pid := range descs {
		if pid <= 1 {
			continue
		}
		err := syscall.Kill(pid, 0)
		if err == nil || errors.Is(err, syscall.EPERM) {
			return true
		}
	}
	if eofCh != nil {
		select {
		case <-eofCh:
		default:
			return true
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
