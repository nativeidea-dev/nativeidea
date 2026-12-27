//go:build windows

package procutil

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	createNewProcessGroup             uint32        = 0x00000200
	jobObjectBasicProcessIdList       uint32        = 3
	jobObjectExtendedLimitInformation uint32        = 9
	jobObjectLimitKillOnJobClose      uint32        = 0x00002000
	processQueryLimitedInfo           uint32        = 0x1000
	processSetQuota                   uint32        = 0x0100
	processTerminate                  uint32        = 0x0001
	processSynchronize                uint32        = 0x00100000
	waitTimeout                       uint32        = 0x00000102
	th32csSnapProcess                 uint32        = 0x00000002
	errNoMoreFiles                    syscall.Errno = 18
	errInvalidParameter               syscall.Errno = 87
	errMoreData                       syscall.Errno = 234
)

var (
	kernel32DLL                 = syscall.NewLazyDLL("kernel32.dll")
	procCreateJobObjectW        = kernel32DLL.NewProc("CreateJobObjectW")
	procSetInformationJobObject = kernel32DLL.NewProc("SetInformationJobObject")
	procAssignProcessToJobObj   = kernel32DLL.NewProc("AssignProcessToJobObject")
	procQueryInfoJobObject      = kernel32DLL.NewProc("QueryInformationJobObject")
	procTerminateJobObject      = kernel32DLL.NewProc("TerminateJobObject")
)

type jobObjectBasicLimitInfo struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type ioCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

type jobObjectExtendedLimitInfo struct {
	BasicLimitInformation jobObjectBasicLimitInfo
	IoInfo                ioCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

type jobObjectBasicProcessIDList struct {
	NumberOfAssignedProcesses uint32
	NumberOfProcessIdsInList  uint32
	ProcessIdList             [64]uintptr
}

// SentinelPipe is a no-op placeholder on Windows where Win32 Job Objects and
// pinned OpenProcess handles track process-tree exit.
type SentinelPipe struct{}

// PrepareSentinel is a no-op on Windows.
func PrepareSentinel(*exec.Cmd) *SentinelPipe { return nil }

// CloseOnStartError is a no-op on Windows.
func (*SentinelPipe) CloseOnStartError() {}

// SetProcessEnumHookForTest is a no-op on Windows.
func SetProcessEnumHookForTest(func(context.Context)) func() { return func() {} }

// SetProcTableEnumHookForTest is a no-op on Windows.
func SetProcTableEnumHookForTest(func(context.Context) error) func() { return func() {} }

// SetEnvEnumHookForTest is a no-op on Windows.
func SetEnvEnumHookForTest(func(context.Context) error) func() { return func() {} }

// ExitWasProbeForceKill reports whether err has Windows's distinct
// ProbeForceKillExitCode ("NIDK") sentinel exit code (P1-5).
func ExitWasProbeForceKill(err error) bool {
	if err == nil {
		return false
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ProcessState == nil {
		return false
	}
	return uint32(exitErr.ExitCode()) == ProbeForceKillExitCode
}

// ExitWasNormalNonZero reports whether err represents a spontaneous non-zero
// exit code (explicitly excluding ProbeForceKillExitCode so healthy persistent
// Windows LSP/DAP servers terminated by the probe are NOT rejected, P1-5).
func ExitWasNormalNonZero(err error) bool {
	if err == nil {
		return false
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ProcessState == nil {
		return false
	}
	code := exitErr.ExitCode()
	return code != 0 && uint32(code) != ProbeForceKillExitCode
}

// ExitWasSignaledByKill is always false on Windows (no POSIX signals).
func ExitWasSignaledByKill(error) bool { return false }

// ConfigureProcessGroup puts cmd into its own Windows process group while
// preserving HideWindow console suppression flags.
func ConfigureProcessGroup(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= createNewProcessGroup
}

type windowsPinnedProc struct {
	handle     syscall.Handle
	createTime syscall.Filetime
	hasCT      bool
}

// ProcessTree tracks a Windows child process tree via a Win32 Job Object
// configured with JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE, falling back to pinned
// OpenProcess handles + GetProcessTimes creation-time verification.
// handleMu (RWMutex) synchronizes ALL Win32 HANDLE API calls (RLock) against
// Close() (Lock) so CloseHandle NEVER closes a handle while another goroutine
// is actively invoking Win32 APIs on it (P1-4, P2-5).
type ProcessTree struct {
	handleMu       sync.RWMutex
	mu             sync.Mutex
	closed         bool
	pid            int
	rootHandle     syscall.Handle
	rootCreateTime syscall.Filetime
	hasRootCT      bool
	job            syscall.Handle
	attachErr      error // non-nil when neither Job nor rootHandle could be pinned (P2-E)
	trackErr       error // non-nil when descendant OpenProcess/CT capture was incomplete (P2-E)
	enumErr        error // non-nil when Toolhelp Process32First/Next returned a non-EOF error (P2-4)
	descHandles    map[int]windowsPinnedProc
	descVersion    uint64
}

// PipeHasLiveWriter is a Unix-only kernel poll check; Windows uses Win32 Job Objects.
func PipeHasLiveWriter(*os.File) bool { return false }

// PipeHasLiveReader is a Unix-only kernel poll check; Windows uses Win32 Job Objects.
func PipeHasLiveReader(*os.File) bool { return false }

// MarkDetachedPipeHandoff is a no-op on Windows where Job Objects track descendants.
func (*ProcessTree) MarkDetachedPipeHandoff() {}

// HasDetachedPipeHandoff is always false on Windows.
func (*ProcessTree) HasDetachedPipeHandoff() bool { return false }

// SentinelHasLiveWriter is always false on Windows.
func (*ProcessTree) SentinelHasLiveWriter() bool { return false }

// AttachProcessTree creates a Win32 Job Object with KILL_ON_JOB_CLOSE and
// assigns cmd's process (and all its future descendants) to it.
func AttachProcessTree(cmd *exec.Cmd) *ProcessTree {
	return AttachProcessTreeWithOptions(cmd, nil, "")
}

// AttachProcessTreeWithSentinel attaches a Windows Job Object.
func AttachProcessTreeWithSentinel(cmd *exec.Cmd, _ *SentinelPipe) *ProcessTree {
	return AttachProcessTreeWithOptions(cmd, nil, "")
}

// AttachProcessTreeWithOptions attaches a Windows Job Object and opens a pinned
// root process handle with recorded creation time as a PID-reuse-safe fallback.
func AttachProcessTreeWithOptions(cmd *exec.Cmd, _ *SentinelPipe, _ string) *ProcessTree {
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		return nil
	}
	pt := &ProcessTree{
		pid:         cmd.Process.Pid,
		descHandles: make(map[int]windowsPinnedProc),
	}
	if rh, err := syscall.OpenProcess(processQueryLimitedInfo|processSynchronize|processTerminate, false, uint32(cmd.Process.Pid)); err == nil {
		pt.rootHandle = rh
		pt.rootCreateTime, pt.hasRootCT = windowsHandleCreateTime(rh)
		if !pt.hasRootCT {
			pt.attachErr = fmt.Errorf("GetProcessTimes root pid %d failed during attach", cmd.Process.Pid)
		}
	} else if !errors.Is(err, errInvalidParameter) {
		pt.attachErr = fmt.Errorf("OpenProcess root pid %d failed: %w", cmd.Process.Pid, err)
	}
	r1, _, _ := procCreateJobObjectW.Call(0, 0)
	if r1 == 0 {
		return pt
	}
	job := syscall.Handle(r1)
	var info jobObjectExtendedLimitInfo
	info.BasicLimitInformation.LimitFlags = jobObjectLimitKillOnJobClose
	ok, _, _ := procSetInformationJobObject.Call(
		uintptr(job),
		uintptr(jobObjectExtendedLimitInformation),
		uintptr(unsafe.Pointer(&info)),
		unsafe.Sizeof(info),
	)
	if ok == 0 {
		_ = syscall.CloseHandle(job)
		return pt
	}
	procHandle, err := syscall.OpenProcess(processSetQuota|processTerminate, false, uint32(cmd.Process.Pid))
	if err != nil {
		_ = syscall.CloseHandle(job)
		return pt
	}
	assigned, _, _ := procAssignProcessToJobObj.Call(uintptr(job), uintptr(procHandle))
	_ = syscall.CloseHandle(procHandle)
	if assigned == 0 {
		_ = syscall.CloseHandle(job)
		return pt
	}
	pt.job = job
	pt.attachErr = nil
	return pt
}

// rlockHandleBounded acquires pt.handleMu.RLock() within deadline (when non-zero)
// so a blocking Close() cannot cause bounded Kill/AliveStatus calls to overrun
// their shared budget (P2-E).
func (pt *ProcessTree) rlockHandleBounded(deadline time.Time) bool {
	if deadline.IsZero() {
		pt.handleMu.RLock()
		return true
	}
	rem := time.Until(deadline)
	if rem <= 0 {
		return false
	}
	acquired := make(chan struct{})
	go func() {
		pt.handleMu.RLock()
		close(acquired)
	}()
	t := time.NewTimer(rem)
	defer t.Stop()
	select {
	case <-acquired:
		return true
	case <-t.C:
		go func() {
			<-acquired
			pt.handleMu.RUnlock()
		}()
		return false
	}
}

// lockMuBounded acquires pt.mu.Lock() within deadline (when non-zero) so inner
// lock contention cannot overrun a bounded caller budget (P2-4).
func (pt *ProcessTree) lockMuBounded(deadline time.Time) bool {
	if deadline.IsZero() {
		pt.mu.Lock()
		return true
	}
	rem := time.Until(deadline)
	if rem <= 0 {
		return false
	}
	acquired := make(chan struct{})
	go func() {
		pt.mu.Lock()
		close(acquired)
	}()
	t := time.NewTimer(rem)
	defer t.Stop()
	select {
	case <-acquired:
		return true
	case <-t.C:
		go func() {
			<-acquired
			pt.mu.Unlock()
		}()
		return false
	}
}

// takeToolhelpSnapshotBounded captures the Windows PPID->children map via
// CreateToolhelp32Snapshot + Process32First/Next within deadline, treating any
// non-ERROR_NO_MORE_FILES enumeration error as an incomplete snapshot error (P2-E).
func takeToolhelpSnapshotBounded(deadline time.Time) (map[int][]int, error) {
	if !deadline.IsZero() && !time.Now().Before(deadline) {
		return nil, context.DeadlineExceeded
	}
	run := func() (map[int][]int, error) {
		snap, err := syscall.CreateToolhelp32Snapshot(th32csSnapProcess, 0)
		if err != nil {
			return nil, fmt.Errorf("CreateToolhelp32Snapshot failed: %w", err)
		}
		defer syscall.CloseHandle(snap)

		childrenByPPID := make(map[int][]int, 64)
		var entry syscall.ProcessEntry32
		entry.Size = uint32(unsafe.Sizeof(entry))
		if err := syscall.Process32First(snap, &entry); err != nil {
			if errors.Is(err, errNoMoreFiles) {
				return childrenByPPID, nil
			}
			return nil, fmt.Errorf("Process32First failed: %w", err)
		}
		for {
			if !deadline.IsZero() && !time.Now().Before(deadline) {
				return nil, context.DeadlineExceeded
			}
			pid := int(entry.ProcessID)
			ppid := int(entry.ParentProcessID)
			if pid > 0 && ppid > 0 {
				childrenByPPID[ppid] = append(childrenByPPID[ppid], pid)
			}
			if err := syscall.Process32Next(snap, &entry); err != nil {
				if errors.Is(err, errNoMoreFiles) {
					break
				}
				return nil, fmt.Errorf("Process32Next failed: %w", err)
			}
		}
		return childrenByPPID, nil
	}
	if deadline.IsZero() {
		return run()
	}
	type snapRes struct {
		children map[int][]int
		err      error
	}
	ch := make(chan snapRes, 1)
	go func() {
		c, e := run()
		ch <- snapRes{children: c, err: e}
	}()
	rem := time.Until(deadline)
	if rem <= 0 {
		return nil, context.DeadlineExceeded
	}
	t := time.NewTimer(rem)
	defer t.Stop()
	select {
	case res := <-ch:
		return res.children, res.err
	case <-t.C:
		return nil, context.DeadlineExceeded
	}
}

// SnapshotDescendants opens pinned OpenProcess handles (with creation-time
// verification) for current Windows descendant PIDs when Job Object assignment
// is unavailable. Synchronized against Close() via handleMu.RLock() so it NEVER
// uses a closed handle or writes to a nil map (P1-4, P2-5, P2-E).
func (pt *ProcessTree) SnapshotDescendants() {
	_ = pt.snapshotDescendantsBounded(time.Time{})
}

// SnapshotTableDescendants mirrors the cross-platform ProcessTree interface.
func (pt *ProcessTree) SnapshotTableDescendants() {
	_ = pt.snapshotDescendantsBounded(time.Now().Add(120 * time.Millisecond))
}

func (pt *ProcessTree) snapshotDescendantsBounded(deadline time.Time) error {
	if pt == nil || pt.pid <= 0 {
		return nil
	}
	if !deadline.IsZero() && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	if !pt.rlockHandleBounded(deadline) {
		return context.DeadlineExceeded
	}

	if !pt.lockMuBounded(deadline) {
		pt.handleMu.RUnlock()
		return context.DeadlineExceeded
	}
	if pt.closed || pt.job != 0 {
		pt.mu.Unlock()
		pt.handleMu.RUnlock()
		return nil
	}
	rootPID := pt.pid
	pt.mu.Unlock()

	childrenByPPID, snapErr := takeToolhelpSnapshotBounded(deadline)
	if snapErr != nil {
		// P2-4: Persist non-EOF Toolhelp enumeration error onto tree state so
		// subsequent AliveStatus does NOT falsely return ProcessDead!
		if pt.lockMuBounded(deadline) {
			if !pt.closed && pt.job == 0 {
				pt.enumErr = snapErr
			}
			pt.mu.Unlock()
		}
		pt.handleMu.RUnlock()
		return snapErr
	}

	// SnapshotDescendants: collect stale handles without closing under RLock,
	// then close stale handles ONLY under exclusive handleMu.Lock() so concurrent
	// Kill/Alive callers holding handleMu.RLock() never see a closed handle (P2-D)!
	if !pt.lockMuBounded(deadline) {
		pt.handleMu.RUnlock()
		return context.DeadlineExceeded
	}
	if pt.closed || pt.descHandles == nil {
		pt.mu.Unlock()
		pt.handleMu.RUnlock()
		return nil
	}
	// Attempt recovery of initial root attachErr when no Job covers the tree (P2-4).
	if pt.rootHandle == 0 && pt.attachErr != nil && (deadline.IsZero() || time.Now().Before(deadline)) {
		if rh, openErr := syscall.OpenProcess(processQueryLimitedInfo|processSynchronize|processTerminate, false, uint32(rootPID)); openErr == nil {
			ct, hasCT := windowsHandleCreateTime(rh)
			pt.rootHandle = rh
			pt.rootCreateTime = ct
			pt.hasRootCT = hasCT
			if hasCT {
				pt.attachErr = nil
			}
		} else if errors.Is(openErr, errInvalidParameter) {
			// Root PID confirmed dead by kernel; if zero children belong to rootPID, clear attachErr.
			if len(childrenByPPID[rootPID]) == 0 {
				pt.attachErr = nil
			}
		}
	}
	var firstErr error
	if pt.attachErr != nil {
		firstErr = pt.attachErr
	}
	hadOpenOrCTErr := false
	budgetExpired := false
	queue := make([]int, 0, 1+len(pt.descHandles))
	visited := make(map[int]struct{}, 1+len(pt.descHandles))
	if pt.rootHandle != 0 {
		st, stErr := windowsHandleAliveStatus(pt.rootHandle)
		if stErr != nil && firstErr == nil {
			firstErr = stErr
		}
		matches, ctErr := windowsHandleCreateTimeStatus(pt.rootHandle, pt.rootCreateTime, pt.hasRootCT)
		if ctErr != nil && firstErr == nil {
			firstErr = ctErr
		}
		if st == ProcessAlive && (ctErr != nil || matches) {
			queue = append(queue, rootPID)
			visited[rootPID] = struct{}{}
		}
	}
	var staleHandles []syscall.Handle
	for d, p := range pt.descHandles {
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			budgetExpired = true
			if firstErr == nil {
				firstErr = context.DeadlineExceeded
			}
			break
		}
		st, stErr := windowsHandleAliveStatus(p.handle)
		if stErr != nil && firstErr == nil {
			firstErr = stErr
		}
		matches, ctErr := windowsHandleCreateTimeStatus(p.handle, p.createTime, p.hasCT)
		if ctErr != nil && firstErr == nil {
			firstErr = ctErr
		}
		if st == ProcessAlive && (ctErr != nil || matches) {
			if _, ok := visited[d]; !ok {
				visited[d] = struct{}{}
				queue = append(queue, d)
			}
		} else if st == ProcessDead || (ctErr == nil && !matches) {
			staleHandles = append(staleHandles, p.handle)
			delete(pt.descHandles, d)
		}
	}
	for len(queue) > 0 && !budgetExpired {
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			budgetExpired = true
			if firstErr == nil {
				firstErr = context.DeadlineExceeded
			}
			break
		}
		cur := queue[0]
		queue = queue[1:]
		for _, child := range childrenByPPID[cur] {
			if !deadline.IsZero() && !time.Now().Before(deadline) {
				budgetExpired = true
				if firstErr == nil {
					firstErr = context.DeadlineExceeded
				}
				break
			}
			if _, seen := visited[child]; seen {
				continue
			}
			visited[child] = struct{}{}
			if _, already := pt.descHandles[child]; !already {
				h, openErr := syscall.OpenProcess(processQueryLimitedInfo|processSynchronize|processTerminate, false, uint32(child))
				if openErr == nil {
					ct, hasCT := windowsHandleCreateTime(h)
					pt.descHandles[child] = windowsPinnedProc{handle: h, createTime: ct, hasCT: hasCT}
					pt.descVersion++
					if !hasCT {
						hadOpenOrCTErr = true
						ctFail := fmt.Errorf("GetProcessTimes descendant pid %d failed", child)
						if pt.trackErr == nil {
							pt.trackErr = ctFail
						}
						if firstErr == nil {
							firstErr = ctFail
						}
					}
				} else if !errors.Is(openErr, errInvalidParameter) {
					// P2-E & P2-4: Record incomplete descendant pinning so Kill/AliveStatus
					// NEVER falsely confirm dead while an unpinned child may live!
					hadOpenOrCTErr = true
					trackErr := fmt.Errorf("OpenProcess descendant pid %d failed: %w", child, openErr)
					if pt.trackErr == nil {
						pt.trackErr = trackErr
					}
					if firstErr == nil {
						firstErr = trackErr
					}
				}
			}
			queue = append(queue, child)
		}
	}
	// P2-4: Make enumErr / trackErr recoverable once a subsequent complete
	// clean Toolhelp + OpenProcess scan succeeds within budget!
	if !budgetExpired {
		pt.enumErr = nil
		if !hadOpenOrCTErr {
			pt.trackErr = nil
		}
	} else {
		pt.enumErr = context.DeadlineExceeded
	}
	pt.mu.Unlock()
	pt.handleMu.RUnlock()

	if len(staleHandles) > 0 {
		pt.handleMu.Lock()
		for _, h := range staleHandles {
			if h != 0 {
				_ = syscall.CloseHandle(h)
			}
		}
		pt.handleMu.Unlock()
	}
	return firstErr
}

// KillGroupFast immediately terminates the Win32 Job Object or pinned root handle.
func (pt *ProcessTree) KillGroupFast() error {
	_, err := pt.KillGroupFastWithCode(1)
	return err
}

// KillMainFastWithCode terminates ONLY the verified live main/root process
// handle using exitCode (e.g. ProbeForceKillExitCode for health probes, P2-4).
// Returns mainTerminated=true ONLY when the main process itself was verified
// alive and terminated — NEVER for auxiliary children inside the Job Object!
func (pt *ProcessTree) KillMainFastWithCode(exitCode uint32) (bool, error) {
	if pt == nil {
		return false, nil
	}
	var (
		dupRH     syscall.Handle
		rootCT    syscall.Filetime
		hasRootCT bool
		dupErr    error
	)
	pt.handleMu.RLock()
	pt.mu.Lock()
	if pt.closed {
		pt.mu.Unlock()
		pt.handleMu.RUnlock()
		return false, nil
	}
	if pt.rootHandle != 0 {
		dupRH, dupErr = dupWindowsHandle(pt.rootHandle)
		rootCT = pt.rootCreateTime
		hasRootCT = pt.hasRootCT
	}
	pt.mu.Unlock()
	pt.handleMu.RUnlock()

	if dupRH == 0 {
		return false, dupErr
	}
	defer syscall.CloseHandle(dupRH)

	st, stErr := windowsHandleAliveStatus(dupRH)
	if stErr != nil {
		return false, stErr
	}
	if st != ProcessAlive {
		return false, nil
	}
	matches, ctErr := windowsHandleCreateTimeStatus(dupRH, rootCT, hasRootCT)
	if ctErr != nil {
		return false, ctErr
	}
	if !matches {
		return false, nil
	}
	err := syscall.TerminateProcess(dupRH, exitCode)
	if err != nil {
		if afterSt, afterErr := windowsHandleAliveStatus(dupRH); afterErr == nil && afterSt == ProcessDead {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// KillGroupFastWithCode terminates the Win32 Job Object or verified pinned root
// handle using exitCode (e.g. ProbeForceKillExitCode for health probes, P1-5),
// holding handleMu.RLock() throughout so Close() cannot race CloseHandle (P2-5).
func (pt *ProcessTree) KillGroupFastWithCode(exitCode uint32) (bool, error) {
	return pt.KillGroupFastBounded(exitCode, 0)
}

func dupWindowsHandle(h syscall.Handle) (syscall.Handle, error) {
	if h == 0 {
		return 0, errors.New("cannot duplicate zero Windows handle")
	}
	cur, err := syscall.GetCurrentProcess()
	if err != nil {
		return 0, err
	}
	var dup syscall.Handle
	if err := syscall.DuplicateHandle(cur, h, cur, &dup, 0, false, syscall.DUPLICATE_SAME_ACCESS); err != nil {
		return 0, err
	}
	return dup, nil
}

func waitWindowsHandleDeadUntil(h syscall.Handle, deadline time.Time) (AliveStatus, error) {
	if h == 0 {
		return ProcessDead, nil
	}
	if st, err := windowsHandleAliveStatus(h); st != ProcessAlive {
		return st, err
	}
	if deadline.IsZero() {
		deadline = time.Now().Add(200 * time.Millisecond)
	}
	rem := time.Until(deadline)
	if rem <= 0 {
		st, err := windowsHandleAliveStatus(h)
		if err != nil {
			return st, err
		}
		if st == ProcessAlive {
			return ProcessAlive, context.DeadlineExceeded
		}
		return st, nil
	}
	ms := uint32(rem / time.Millisecond)
	if ms == 0 {
		ms = 1
	}
	state, err := syscall.WaitForSingleObject(h, ms)
	if err != nil {
		return ProcessUnknown, fmt.Errorf("WaitForSingleObject failed: %w", err)
	}
	switch state {
	case syscall.WAIT_OBJECT_0:
		return ProcessDead, nil
	case waitTimeout:
		return ProcessAlive, context.DeadlineExceeded
	default:
		return ProcessUnknown, fmt.Errorf("WaitForSingleObject returned unexpected state 0x%x", state)
	}
}

func queryJobAlive(job syscall.Handle) (AliveStatus, error) {
	if job == 0 {
		return ProcessDead, nil
	}
	var list jobObjectBasicProcessIDList
	var retLen uint32
	ok, _, callErr := procQueryInfoJobObject.Call(
		uintptr(job),
		uintptr(jobObjectBasicProcessIdList),
		uintptr(unsafe.Pointer(&list)),
		unsafe.Sizeof(list),
		uintptr(unsafe.Pointer(&retLen)),
	)
	if ok != 0 {
		if list.NumberOfAssignedProcesses > 0 {
			return ProcessAlive, nil
		}
		return ProcessDead, nil
	}
	if callErr == errMoreData {
		return ProcessAlive, nil
	}
	if callErr == nil {
		callErr = errors.New("QueryInformationJobObject failed")
	}
	return ProcessUnknown, fmt.Errorf("QueryInformationJobObject failed: %w", callErr)
}

func waitJobDeadUntil(job syscall.Handle, deadline time.Time) (AliveStatus, error) {
	if job == 0 {
		return ProcessDead, nil
	}
	if st, err := queryJobAlive(job); st == ProcessDead {
		return ProcessDead, nil
	} else if st == ProcessUnknown {
		return ProcessUnknown, err
	}
	if deadline.IsZero() {
		deadline = time.Now().Add(200 * time.Millisecond)
	}
	for time.Now().Before(deadline) {
		st, err := queryJobAlive(job)
		if st == ProcessDead {
			return ProcessDead, nil
		}
		if st == ProcessUnknown {
			return ProcessUnknown, err
		}
		sleep := min(10*time.Millisecond, time.Until(deadline))
		if sleep <= 0 {
			break
		}
		time.Sleep(sleep)
	}
	st, err := queryJobAlive(job)
	if err != nil {
		return st, err
	}
	if st == ProcessAlive {
		return ProcessAlive, context.DeadlineExceeded
	}
	return st, nil
}

// KillGroupFastBounded terminates the Win32 Job Object or verified pinned root
// handle using exitCode within a shared absolute deadline using owned duplicated
// handles so Close() can never race CloseHandle (P1-5, P2-4, P2-5, P2-06, P2-E).
func (pt *ProcessTree) KillGroupFastBounded(exitCode uint32, timeout time.Duration) (bool, error) {
	if pt == nil {
		return false, nil
	}
	var deadline time.Time
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
	}
	if !pt.rlockHandleBounded(deadline) {
		return false, context.DeadlineExceeded
	}

	var (
		dupJob    syscall.Handle
		dupRH     syscall.Handle
		rootCT    syscall.Filetime
		hasRootCT bool
		hadJob    bool
		dupErr    error
	)
	if !pt.lockMuBounded(deadline) {
		pt.handleMu.RUnlock()
		return false, context.DeadlineExceeded
	}
	if pt.closed {
		pt.mu.Unlock()
		pt.handleMu.RUnlock()
		return false, nil
	}
	if pt.job != 0 {
		hadJob = true
		var err error
		dupJob, err = dupWindowsHandle(pt.job)
		if err != nil {
			dupErr = err
		}
	}
	if pt.rootHandle != 0 {
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			if dupErr == nil {
				dupErr = context.DeadlineExceeded
			}
		} else {
			var err error
			dupRH, err = dupWindowsHandle(pt.rootHandle)
			if err != nil && dupErr == nil {
				dupErr = err
			}
			rootCT = pt.rootCreateTime
			hasRootCT = pt.hasRootCT
		}
	}
	pt.mu.Unlock()
	pt.handleMu.RUnlock()

	defer func() {
		if dupJob != 0 {
			_ = syscall.CloseHandle(dupJob)
		}
		if dupRH != 0 {
			_ = syscall.CloseHandle(dupRH)
		}
	}()

	if !deadline.IsZero() && !time.Now().Before(deadline) {
		return false, context.DeadlineExceeded
	}

	mainWasAlive := false
	var queryErr error
	if dupRH != 0 {
		st, stErr := windowsHandleAliveStatus(dupRH)
		if stErr != nil {
			queryErr = stErr
		} else if st == ProcessAlive {
			matches, ctErr := windowsHandleCreateTimeStatus(dupRH, rootCT, hasRootCT)
			if ctErr != nil {
				queryErr = ctErr
			} else if matches {
				mainWasAlive = true
			}
		}
	}

	if dupJob != 0 {
		ok, _, callErr := procTerminateJobObject.Call(uintptr(dupJob), uintptr(exitCode))
		if ok != 0 {
			if !deadline.IsZero() {
				if _, wErr := waitJobDeadUntil(dupJob, deadline); wErr != nil {
					return mainWasAlive, wErr
				}
			}
			// P2-4: Never discard dupErr (e.g. failed root handle duplication)!
			if dupErr != nil {
				return mainWasAlive, dupErr
			}
			return mainWasAlive, queryErr
		}
		if st, qErr := queryJobAlive(dupJob); qErr == nil && st == ProcessDead {
			if dupErr != nil {
				return false, dupErr
			}
			return false, queryErr
		} else if qErr != nil {
			return false, qErr
		}
		if callErr == nil {
			callErr = errors.New("TerminateJobObject failed")
		}
		return false, callErr
	}
	if hadJob {
		return false, dupErr
	}
	if mainWasAlive {
		err := syscall.TerminateProcess(dupRH, exitCode)
		if err != nil {
			if afterSt, afterErr := windowsHandleAliveStatus(dupRH); afterErr == nil && afterSt == ProcessDead {
				return false, nil
			}
			return false, err
		}
		if !deadline.IsZero() {
			if _, wErr := waitWindowsHandleDeadUntil(dupRH, deadline); wErr != nil {
				return true, wErr
			}
		}
		return true, nil
	}
	if dupErr != nil {
		return false, dupErr
	}
	return false, queryErr
}

// KillBounded terminates the tracked Windows Job Object / pinned handles within
// a shared absolute deadline (P2-D, P2-06).
func (pt *ProcessTree) KillBounded(timeout time.Duration) error {
	_, err := pt.KillBoundedConfirmed(timeout)
	return err
}

// KillBoundedConfirmed terminates the tracked process tree within ONE shared
// absolute deadline using owned duplicated handles (zero raw unowned handles or
// PIDs across Close()), accounting for EVERY initial/enumeration/duplication/
// query failure with non-nil errors and confirming actual process/job exit
// before returning confirmed=true (P2-A, P2-D, P2-06, P2-5, P2-E).
func (pt *ProcessTree) KillBoundedConfirmed(timeout time.Duration) (bool, error) {
	if pt == nil {
		return true, nil
	}
	var deadline time.Time
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
	}

	var firstErr error
	recordErr := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	hadUnknown := false
	if snapErr := pt.snapshotDescendantsBounded(deadline); snapErr != nil {
		hadUnknown = true
		recordErr(snapErr)
	}
	if !deadline.IsZero() && !time.Now().Before(deadline) {
		recordErr(context.DeadlineExceeded)
		return false, firstErr
	}

	if !pt.rlockHandleBounded(deadline) {
		recordErr(context.DeadlineExceeded)
		return false, firstErr
	}

	var (
		hadJob    bool
		dupJob    syscall.Handle
		hadRoot   bool
		dupRH     syscall.Handle
		rootCT    syscall.Filetime
		hasRootCT bool
		pid       int
		seenVer   uint64
		dupPinned []windowsPinnedProc
	)
	if !pt.lockMuBounded(deadline) {
		pt.handleMu.RUnlock()
		recordErr(context.DeadlineExceeded)
		return false, firstErr
	}
	if pt.closed {
		pt.mu.Unlock()
		pt.handleMu.RUnlock()
		return true, nil
	}
	pid = pt.pid
	seenVer = pt.descVersion
	if pt.job == 0 {
		if pt.attachErr != nil {
			hadUnknown = true
			recordErr(pt.attachErr)
		}
		if pt.trackErr != nil {
			hadUnknown = true
			recordErr(pt.trackErr)
		}
		if pt.enumErr != nil {
			hadUnknown = true
			recordErr(pt.enumErr)
		}
	}
	if pt.job != 0 {
		hadJob = true
		var err error
		dupJob, err = dupWindowsHandle(pt.job)
		if err != nil {
			hadUnknown = true
			recordErr(err)
		}
	}
	if pt.rootHandle != 0 {
		hadRoot = true
		var err error
		dupRH, err = dupWindowsHandle(pt.rootHandle)
		if err != nil {
			hadUnknown = true
			recordErr(err)
		}
		rootCT = pt.rootCreateTime
		hasRootCT = pt.hasRootCT
	}
	for _, p := range pt.descHandles {
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			hadUnknown = true
			recordErr(context.DeadlineExceeded)
			break
		}
		dh, err := dupWindowsHandle(p.handle)
		if err != nil {
			hadUnknown = true
			recordErr(err)
			continue
		}
		dupPinned = append(dupPinned, windowsPinnedProc{handle: dh, createTime: p.createTime, hasCT: p.hasCT})
	}
	pt.mu.Unlock()
	pt.handleMu.RUnlock()

	defer func() {
		if dupJob != 0 {
			_ = syscall.CloseHandle(dupJob)
		}
		if dupRH != 0 {
			_ = syscall.CloseHandle(dupRH)
		}
		for _, p := range dupPinned {
			if p.handle != 0 {
				_ = syscall.CloseHandle(p.handle)
			}
		}
	}()

	if !deadline.IsZero() && !time.Now().Before(deadline) {
		recordErr(context.DeadlineExceeded)
		return false, firstErr
	}

	if hadJob {
		if dupJob != 0 {
			ok, _, callErr := procTerminateJobObject.Call(uintptr(dupJob), 1)
			if ok != 0 {
				// P2-06, P2-5, P2-E: Confirm actual job exit AND zero unknown/dup failures!
				st, wErr := waitJobDeadUntil(dupJob, deadline)
				recordErr(wErr)
				if st != ProcessDead || hadUnknown || firstErr != nil {
					if firstErr == nil {
						firstErr = fmt.Errorf("Windows job termination unconfirmed (status=%v)", st)
					}
					return false, firstErr
				}
				return true, nil
			}
			if st, qErr := queryJobAlive(dupJob); qErr == nil && st == ProcessDead {
				if hadUnknown || firstErr != nil {
					if firstErr == nil {
						firstErr = errors.New("Windows job termination incomplete due to handle errors")
					}
					return false, firstErr
				}
				return true, nil
			} else if qErr != nil {
				recordErr(qErr)
			}
			if callErr == nil {
				callErr = errors.New("TerminateJobObject failed")
			}
			recordErr(callErr)
		}
		// Fallback when TerminateJobObject or Job handle duplication failed:
		// try owned verified dupRH + bounded taskkill, while NEVER returning
		// confirmed=true if Job handle itself could not be verified dead!
		if dupRH != 0 {
			st, stErr := windowsHandleAliveStatus(dupRH)
			recordErr(stErr)
			if st == ProcessAlive {
				matches, ctErr := windowsHandleCreateTimeStatus(dupRH, rootCT, hasRootCT)
				recordErr(ctErr)
				if ctErr == nil && matches {
					_ = syscall.TerminateProcess(dupRH, 1)
					if dupJob != 0 {
						if jst, jErr := waitJobDeadUntil(dupJob, deadline); jst == ProcessDead && jErr == nil && !hadUnknown && firstErr == nil {
							return true, nil
						} else if jErr != nil {
							recordErr(jErr)
						}
					}
					if afterSt, _ := windowsHandleAliveStatus(dupRH); afterSt == ProcessAlive {
						rem := 5 * time.Second
						if !deadline.IsZero() {
							rem = time.Until(deadline)
						}
						if rem > 0 {
							if tkErr := taskkillTreeBounded(pid, rem); tkErr != nil {
								return false, fmt.Errorf("Windows job termination failed (%v) and taskkill failed: %w", firstErr, tkErr)
							}
							if dupJob != 0 {
								jst, jErr := waitJobDeadUntil(dupJob, deadline)
								recordErr(jErr)
								if jst == ProcessDead && jErr == nil && !hadUnknown && firstErr == nil {
									return true, nil
								}
							}
						} else {
							recordErr(context.DeadlineExceeded)
						}
					}
				}
			}
		}
		if dupJob == 0 {
			if firstErr == nil {
				firstErr = errors.New("Windows job handle duplication failed")
			}
			return false, firstErr
		}
		jst, jErr := queryJobAlive(dupJob)
		recordErr(jErr)
		if jst == ProcessDead && !hadUnknown && firstErr == nil {
			return true, nil
		}
		if firstErr == nil {
			firstErr = fmt.Errorf("Windows job still active or indeterminate (status=%v)", jst)
		}
		return false, firstErr
	}

	// Non-Job fallback path: verify & terminate root and every pinned descendant.
	if !hadRoot && len(dupPinned) == 0 && hadUnknown {
		if firstErr == nil {
			firstErr = errors.New("Windows process tree has no pinned handles and incomplete tracking")
		}
		return false, firstErr
	}
	if hadRoot && dupRH != 0 {
		st, stErr := windowsHandleAliveStatus(dupRH)
		matches, ctErr := windowsHandleCreateTimeStatus(dupRH, rootCT, hasRootCT)
		if st == ProcessUnknown || stErr != nil || ctErr != nil {
			hadUnknown = true
			recordErr(stErr)
			recordErr(ctErr)
		} else if st == ProcessAlive && matches {
			if err := syscall.TerminateProcess(dupRH, 1); err != nil {
				if afterSt, afterErr := windowsHandleAliveStatus(dupRH); afterErr != nil || afterSt != ProcessDead {
					recordErr(err)
					recordErr(afterErr)
				}
			}
		}
	}
	for _, p := range dupPinned {
		if p.handle == 0 {
			continue
		}
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			hadUnknown = true
			recordErr(context.DeadlineExceeded)
			break
		}
		st, stErr := windowsHandleAliveStatus(p.handle)
		matches, ctErr := windowsHandleCreateTimeStatus(p.handle, p.createTime, p.hasCT)
		if st == ProcessUnknown || stErr != nil || ctErr != nil {
			hadUnknown = true
			recordErr(stErr)
			recordErr(ctErr)
			continue
		}
		if st == ProcessAlive && matches {
			if err := syscall.TerminateProcess(p.handle, 1); err != nil {
				if afterSt, afterErr := windowsHandleAliveStatus(p.handle); afterErr != nil || afterSt != ProcessDead {
					recordErr(err)
					recordErr(afterErr)
				}
			}
		}
	}

	// Confirm actual exit of every owned duplicated handle within shared deadline!
	allDead := true
	if hadRoot && dupRH != 0 {
		matches, ctErr := windowsHandleCreateTimeStatus(dupRH, rootCT, hasRootCT)
		if ctErr != nil {
			hadUnknown = true
			allDead = false
			recordErr(ctErr)
		} else if matches {
			if wst, wErr := waitWindowsHandleDeadUntil(dupRH, deadline); wst != ProcessDead || wErr != nil {
				allDead = false
				recordErr(wErr)
			}
		}
	}
	for _, p := range dupPinned {
		if p.handle == 0 {
			continue
		}
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			allDead = false
			hadUnknown = true
			recordErr(context.DeadlineExceeded)
			break
		}
		matches, ctErr := windowsHandleCreateTimeStatus(p.handle, p.createTime, p.hasCT)
		if ctErr != nil {
			hadUnknown = true
			allDead = false
			recordErr(ctErr)
			continue
		}
		if matches {
			if wst, wErr := waitWindowsHandleDeadUntil(p.handle, deadline); wst != ProcessDead || wErr != nil {
				allDead = false
				recordErr(wErr)
			}
		}
	}

	// Re-check under lock whether new descendants or errors were recorded concurrently!
	if !pt.lockMuBounded(deadline) {
		allDead = false
		hadUnknown = true
		recordErr(context.DeadlineExceeded)
	} else {
		if !pt.closed && pt.descVersion != seenVer {
			allDead = false
			recordErr(errors.New("concurrent Windows descendant update during KillBoundedConfirmed"))
		}
		if !pt.closed && pt.job == 0 && (pt.attachErr != nil || pt.trackErr != nil || pt.enumErr != nil) {
			hadUnknown = true
			recordErr(pt.attachErr)
			recordErr(pt.trackErr)
			recordErr(pt.enumErr)
		}
		pt.mu.Unlock()
	}

	if allDead && !hadUnknown && firstErr == nil {
		return true, nil
	}
	if firstErr == nil {
		firstErr = errors.New("Windows process tree exit could not be confirmed")
	}
	return false, firstErr
}

// Kill forcefully terminates the tracked Windows Job Object or every pinned,
// creation-time-verified OpenProcess handle.
func (pt *ProcessTree) Kill() error {
	_, err := pt.KillBoundedConfirmed(0)
	return err
}

// AliveStatusBounded queries process-tree liveness within timeout (when > 0),
// returning ProcessUnknown if the budget expires or ANY Job/handle/tracking
// query failed or is incomplete (never returning ProcessDead on unknown/failed
// queries, P2-5, P2-E).
func (pt *ProcessTree) AliveStatusBounded(timeout time.Duration) AliveStatus {
	if pt == nil {
		return ProcessDead
	}
	var deadline time.Time
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
		if !time.Now().Before(deadline) {
			return ProcessUnknown
		}
	}
	if !pt.rlockHandleBounded(deadline) {
		return ProcessUnknown
	}
	defer pt.handleMu.RUnlock()
	return pt.aliveStatusRLocked(deadline)
}

// AliveStatus queries the Win32 Job Object's active process count or pinned,
// creation-time-verified OpenProcess handles under handleMu.RLock() so Close()
// never closes handles mid-query (P1-3, P1-4, P2-5).
func (pt *ProcessTree) AliveStatus() AliveStatus {
	return pt.AliveStatusBounded(0)
}

func (pt *ProcessTree) aliveStatusRLocked(deadline time.Time) AliveStatus {
	if !deadline.IsZero() && !time.Now().Before(deadline) {
		return ProcessUnknown
	}
	if !pt.lockMuBounded(deadline) {
		return ProcessUnknown
	}
	if pt.closed {
		pt.mu.Unlock()
		return ProcessDead
	}
	job := pt.job
	rh := pt.rootHandle
	rootCT := pt.rootCreateTime
	hasRootCT := pt.hasRootCT
	seenVer := pt.descVersion
	incomplete := job == 0 && (pt.attachErr != nil || pt.trackErr != nil || pt.enumErr != nil)
	pinned := make([]windowsPinnedProc, 0, len(pt.descHandles))
	for _, p := range pt.descHandles {
		pinned = append(pinned, p)
	}
	pt.mu.Unlock()

	if job != 0 {
		st, _ := queryJobAlive(job)
		return st
	}

	sawUnknown := incomplete
	if rh != 0 {
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			return ProcessUnknown
		}
		st, stErr := windowsHandleAliveStatus(rh)
		switch {
		case stErr != nil || st == ProcessUnknown:
			sawUnknown = true
		case st == ProcessAlive:
			matches, ctErr := windowsHandleCreateTimeStatus(rh, rootCT, hasRootCT)
			if ctErr != nil {
				sawUnknown = true
			} else if matches {
				return ProcessAlive
			}
		}
	}
	for _, p := range pinned {
		if p.handle == 0 {
			continue
		}
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			return ProcessUnknown
		}
		st, stErr := windowsHandleAliveStatus(p.handle)
		switch {
		case stErr != nil || st == ProcessUnknown:
			sawUnknown = true
		case st == ProcessAlive:
			matches, ctErr := windowsHandleCreateTimeStatus(p.handle, p.createTime, p.hasCT)
			if ctErr != nil {
				sawUnknown = true
			} else if matches {
				return ProcessAlive
			}
		}
	}
	if sawUnknown {
		return ProcessUnknown
	}
	if !pt.lockMuBounded(deadline) {
		return ProcessUnknown
	}
	changed := !pt.closed && (pt.descVersion != seenVer || (pt.job == 0 && (pt.attachErr != nil || pt.trackErr != nil || pt.enumErr != nil)))
	pt.mu.Unlock()
	if changed {
		return ProcessUnknown
	}
	return ProcessDead
}

// Alive reports whether the tracked process tree is alive or indeterminate.
func (pt *ProcessTree) Alive() bool {
	return pt.AliveStatus() != ProcessDead
}

// Close acquires handleMu.Lock() (waiting for any in-flight Win32 handle calls
// to finish!) and closes all Win32 handles safely with zero UAF/race (P1-4, P2-5).
func (pt *ProcessTree) Close() error {
	if pt == nil {
		return nil
	}
	pt.handleMu.Lock()
	defer pt.handleMu.Unlock()

	pt.mu.Lock()
	if pt.closed {
		pt.mu.Unlock()
		return nil
	}
	pt.closed = true
	job := pt.job
	pt.job = 0
	rh := pt.rootHandle
	pt.rootHandle = 0
	handles := pt.descHandles
	pt.descHandles = nil
	pt.mu.Unlock()

	var firstErr error
	if job != 0 {
		if err := syscall.CloseHandle(job); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if rh != 0 {
		if err := syscall.CloseHandle(rh); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	for _, p := range handles {
		if p.handle != 0 {
			if err := syscall.CloseHandle(p.handle); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func taskkillTreeBounded(pid int, timeout time.Duration) error {
	if pid <= 0 {
		return nil
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	// P2-4: Split timeout into cmdTimeout + waitDelay so total wall time NEVER
	// stacks WaitDelay on top of the caller's remaining budget!
	waitDelay := min(200*time.Millisecond, timeout/4)
	if waitDelay < 10*time.Millisecond {
		waitDelay = min(timeout/2, 10*time.Millisecond)
	}
	cmdTimeout := timeout - waitDelay
	if cmdTimeout <= 0 {
		cmdTimeout = timeout
		waitDelay = 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), cmdTimeout)
	defer cancel()
	killCmd := CommandContext(ctx, "taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
	killCmd.WaitDelay = waitDelay
	out, err := killCmd.CombinedOutput()
	if err != nil && isWindowsPIDAliveStatus(pid) != ProcessDead {
		return fmt.Errorf("taskkill /T /F /PID %d failed: %w (%s)", pid, err, string(out))
	}
	return nil
}

func windowsHandleCreateTime(h syscall.Handle) (syscall.Filetime, bool) {
	if h == 0 {
		return syscall.Filetime{}, false
	}
	var ct, et, kt, ut syscall.Filetime
	if err := syscall.GetProcessTimes(h, &ct, &et, &kt, &ut); err != nil {
		return syscall.Filetime{}, false
	}
	return ct, true
}

func windowsHandleCreateTimeStatus(h syscall.Handle, want syscall.Filetime, hasWant bool) (matches bool, err error) {
	// P2-4: NEVER treat missing initial creation time (hasWant == false) as a
	// verified identity match!
	if !hasWant {
		return false, errors.New("Windows process creation time was not captured")
	}
	var ct, et, kt, ut syscall.Filetime
	if err := syscall.GetProcessTimes(h, &ct, &et, &kt, &ut); err != nil {
		return false, fmt.Errorf("GetProcessTimes failed: %w", err)
	}
	return ct == want, nil
}

func windowsHandleAliveStatus(h syscall.Handle) (AliveStatus, error) {
	if h == 0 {
		return ProcessDead, nil
	}
	state, err := syscall.WaitForSingleObject(h, 0)
	if err != nil {
		return ProcessUnknown, fmt.Errorf("WaitForSingleObject failed: %w", err)
	}
	switch state {
	case syscall.WAIT_OBJECT_0:
		return ProcessDead, nil
	case waitTimeout:
		return ProcessAlive, nil
	default:
		return ProcessUnknown, fmt.Errorf("WaitForSingleObject returned unexpected state 0x%x", state)
	}
}

func isWindowsPIDAliveStatus(pid int) AliveStatus {
	if pid <= 0 {
		return ProcessDead
	}
	h, err := syscall.OpenProcess(processSynchronize, false, uint32(pid))
	if err != nil {
		if errors.Is(err, errInvalidParameter) {
			return ProcessDead
		}
		return ProcessUnknown
	}
	defer syscall.CloseHandle(h)
	st, _ := windowsHandleAliveStatus(h)
	return st
}

func isWindowsPIDAlive(pid int) bool {
	return isWindowsPIDAliveStatus(pid) != ProcessDead
}

// KillProcessGroup terminates the Windows process tree led by pid.
func KillProcessGroup(pid int) {
	_ = taskkillTreeBounded(pid, 5*time.Second)
}

// SetDisableProcTrackerForTest is a no-op on Windows.
func SetDisableProcTrackerForTest(bool) func() { return func() {} }

// ProcessGroupAlive reports whether pid is still alive on Windows.
func ProcessGroupAlive(pid int) bool {
	return isWindowsPIDAlive(pid)
}
