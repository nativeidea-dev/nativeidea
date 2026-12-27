//go:build darwin

package procutil

import (
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const darwinKqueueWakeIdent = 1

var disableDarwinTrackerForTest atomic.Bool

// SetDisableProcTrackerForTest disables the macOS kqueue process tracker so
// tests on macOS can deterministically exercise the Linux/no-kqueue discovery
// path (empty knownDescendants until /proc/table enumeration succeeds).
func SetDisableProcTrackerForTest(disable bool) func() {
	prev := disableDarwinTrackerForTest.Swap(disable)
	return func() { disableDarwinTrackerForTest.Store(prev) }
}

// unixProcTracker uses macOS kqueue EVFILT_PROC (NOTE_FORK | NOTE_EXEC | NOTE_EXIT)
// to observe child creation in real time across setsid(), close_fds=True, and
// exec() into Apple SIP binaries (e.g. /bin/sleep) where KERN_PROCARGS2 hides
// envp (P1-C, P1-D).
type unixProcTracker struct {
	pt       *ProcessTree
	kq       int
	stopping atomic.Bool
	stopOnce sync.Once
	done     chan struct{}

	syncMu  sync.Mutex
	syncReq []chan struct{}

	watchMu sync.Mutex
	watched map[int]struct{}
}

func startUnixProcTracker(pt *ProcessTree) *unixProcTracker {
	if pt == nil || pt.pgid <= 0 || disableDarwinTrackerForTest.Load() {
		return nil
	}
	kq, err := unix.Kqueue()
	if err != nil {
		return nil
	}
	unix.CloseOnExec(kq)

	// Register EVFILT_USER wakeup event so sync() and stop() wake Kevent cleanly.
	userEv := unix.Kevent_t{
		Ident:  darwinKqueueWakeIdent,
		Filter: unix.EVFILT_USER,
		Flags:  unix.EV_ADD | unix.EV_CLEAR,
	}
	rootEv := unix.Kevent_t{
		Ident:  uint64(pt.pgid),
		Filter: unix.EVFILT_PROC,
		Flags:  unix.EV_ADD | unix.EV_ENABLE | unix.EV_CLEAR,
		Fflags: unix.NOTE_EXIT | unix.NOTE_FORK | unix.NOTE_EXEC,
	}
	if _, err := unix.Kevent(kq, []unix.Kevent_t{userEv, rootEv}, nil, nil); err != nil {
		// If root already exited before attach, close kqueue cleanly.
		_ = unix.Close(kq)
		return nil
	}

	tr := &unixProcTracker{
		pt:      pt,
		kq:      kq,
		done:    make(chan struct{}),
		watched: map[int]struct{}{pt.pgid: {}},
	}
	go tr.loop()
	return tr
}

func (tr *unixProcTracker) watchPID(pid int) {
	if tr == nil || pid <= 1 || tr.stopping.Load() {
		return
	}
	tr.watchMu.Lock()
	if _, exists := tr.watched[pid]; exists {
		tr.watchMu.Unlock()
		return
	}
	tr.watched[pid] = struct{}{}
	tr.watchMu.Unlock()

	ev := unix.Kevent_t{
		Ident:  uint64(pid),
		Filter: unix.EVFILT_PROC,
		Flags:  unix.EV_ADD | unix.EV_ENABLE | unix.EV_CLEAR,
		Fflags: unix.NOTE_EXIT | unix.NOTE_FORK | unix.NOTE_EXEC,
	}
	if _, err := unix.Kevent(tr.kq, []unix.Kevent_t{ev}, nil, nil); err != nil {
		tr.watchMu.Lock()
		delete(tr.watched, pid)
		tr.watchMu.Unlock()
	}
}

func (tr *unixProcTracker) triggerUserWake() {
	ev := unix.Kevent_t{
		Ident:  darwinKqueueWakeIdent,
		Filter: unix.EVFILT_USER,
		Fflags: unix.NOTE_TRIGGER,
	}
	_, _ = unix.Kevent(tr.kq, []unix.Kevent_t{ev}, nil, nil)
}

func (tr *unixProcTracker) handleEvents(events []unix.Kevent_t) {
	var forkPIDs []int
	var rootExited bool
	for _, ev := range events {
		if ev.Filter != unix.EVFILT_PROC {
			continue
		}
		pid := int(ev.Ident)
		if ev.Fflags&unix.NOTE_FORK != 0 {
			forkPIDs = append(forkPIDs, pid)
		}
		if ev.Fflags&unix.NOTE_EXIT != 0 {
			tr.watchMu.Lock()
			delete(tr.watched, pid)
			tr.watchMu.Unlock()
			if pid == tr.pt.pgid {
				rootExited = true
			}
		}
	}
	if len(forkPIDs) == 0 && !rootExited {
		return
	}
	seq := tr.pt.nextSeq()
	procs, err := listUnixProcsRawOS()
	if err != nil {
		return
	}
	var tokenMatches map[int]string
	tr.pt.mu.Lock()
	token := tr.pt.sessionToken
	tr.pt.mu.Unlock()
	if token != "" {
		tokenMatches = findProcsBySessionTokenRawOS(token, procs)
	}
	newPIDs := tr.pt.mergeForkEvent(seq, forkPIDs, procs, tokenMatches)
	for _, pid := range newPIDs {
		tr.watchPID(pid)
	}
}

func (tr *unixProcTracker) drainSyncRequests() {
	tr.syncMu.Lock()
	reqs := tr.syncReq
	tr.syncReq = nil
	tr.syncMu.Unlock()
	for _, ch := range reqs {
		close(ch)
	}
}

func (tr *unixProcTracker) loop() {
	defer close(tr.done)
	defer func() {
		tr.drainSyncRequests()
		_ = unix.Close(tr.kq)
	}()

	events := make([]unix.Kevent_t, 32)
	zeroTimeout := unix.Timespec{}
	for {
		n, err := unix.Kevent(tr.kq, nil, events, nil)
		if err != nil {
			if err == syscall.EINTR {
				continue
			}
			return
		}
		if n > 0 {
			tr.handleEvents(events[:n])
		}
		// Drain any additional non-blocking kernel events queued right alongside
		// the wakeup so sync() sees all NOTE_FORK/NOTE_EXIT events up to now.
		for {
			m, nErr := unix.Kevent(tr.kq, nil, events, &zeroTimeout)
			if nErr != nil || m <= 0 {
				break
			}
			tr.handleEvents(events[:m])
		}
		tr.drainSyncRequests()
		if tr.stopping.Load() {
			return
		}
	}
}

// sync waits briefly for the kqueue watcher goroutine to drain all kernel
// NOTE_FORK/NOTE_EXIT events delivered so far.
func (tr *unixProcTracker) sync(timeout time.Duration) {
	if tr == nil || tr.stopping.Load() {
		return
	}
	ack := make(chan struct{})
	tr.syncMu.Lock()
	if tr.stopping.Load() {
		tr.syncMu.Unlock()
		return
	}
	tr.syncReq = append(tr.syncReq, ack)
	tr.syncMu.Unlock()

	tr.triggerUserWake()

	if timeout <= 0 {
		timeout = 25 * time.Millisecond
	}
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case <-ack:
	case <-tr.done:
	case <-t.C:
	}
}

func (tr *unixProcTracker) stop() {
	if tr == nil {
		return
	}
	tr.stopOnce.Do(func() {
		tr.stopping.Store(true)
		tr.triggerUserWake()
		<-tr.done
	})
}

// mergeForkEvent records children observed from a kernel NOTE_FORK event on
// tracked PID(s), returning any newly discovered descendant PIDs so the kqueue
// tracker can immediately attach EVFILT_PROC to them too.
func (pt *ProcessTree) mergeForkEvent(snapSeq uint64, forkPIDs []int, procs map[int]unixProcInfo, tokenMatches map[int]string) []int {
	pt.mergeSnapshot(snapSeq, procs, tokenMatches)

	// If a kernel-watched PID in our own process group just fired NOTE_FORK
	// (e.g. root `sh` forked `/bin/sleep 30` and exited before our sysctl ran,
	// reparenting `/bin/sleep` to PID 1 while still in pt.pgid), record all
	// same-UID members currently in pt.pgid under kernel-verified ownership.
	selfUID := uint32(os.Getuid())
	selfPID := os.Getpid()
	rootForked := false
	for _, fp := range forkPIDs {
		if fp == pt.pgid {
			rootForked = true
			break
		}
		if info, ok := procs[fp]; ok && info.pgid == pt.pgid {
			rootForked = true
			break
		}
	}

	var added []int
	pt.mu.Lock()
	if rootForked && pt.pgid > 0 {
		// Only attribute same-PGID children if pid == pt.pgid has NOT been reused
		// by a different unrelated root process!
		pgidRecycled := false
		if rootInfo, ok := procs[pt.pgid]; ok && (pt.rootStart == "" || rootInfo.start != pt.rootStart) {
			pgidRecycled = true
		}
		if !pgidRecycled {
			for pid, info := range procs {
				if pid <= 1 || pid == selfPID || pid == pt.pgid || info.pgid != pt.pgid {
					continue
				}
				if info.uid != selfUID {
					continue
				}
				if existing, exists := pt.descendants[pid]; !exists {
					pt.descendants[pid] = trackedUnixDesc{start: info.start, observedSeq: snapSeq}
					added = append(added, pid)
				} else if existing.start == info.start && snapSeq > existing.observedSeq {
					existing.observedSeq = snapSeq
					pt.descendants[pid] = existing
				}
			}
		}
	}
	for pid := range pt.descendants {
		added = append(added, pid)
	}
	pt.mu.Unlock()
	return added
}
