//go:build windows

package procutil

import (
	"context"
	"errors"
	"fmt"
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
	descHandles    map[int]windowsPinnedProc
	descVersion    uint64
}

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
	return pt
}

// SnapshotDescendants opens pinned OpenProcess handles (with creation-time
// verification) for current Windows descendant PIDs when Job Object assignment
// is unavailable. Synchronized against Close() via handleMu.RLock() so it NEVER
// uses a closed handle or writes to a nil map (P1-4, P2-5).
func (pt *ProcessTree) SnapshotDescendants() {
	_ = pt.snapshotDescendantsBounded(time.Time{})
}

func (pt *ProcessTree) snapshotDescendantsBounded(deadline time.Time) error {
	if pt == nil || pt.pid <= 0 {
		return nil
	}
	if !deadline.IsZero() && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	pt.handleMu.RLock()

	pt.mu.Lock()
	if pt.closed || pt.job != 0 {
		pt.mu.Unlock()
		pt.handleMu.RUnlock()
		return nil
	}
	rootPID := pt.pid
	pt.mu.Unlock()

	if !deadline.IsZero() && !time.Now().Before(deadline) {
		pt.handleMu.RUnlock()
		return context.DeadlineExceeded
	}
	snap, err := syscall.CreateToolhelp32Snapshot(th32csSnapProcess, 0)
	if err != nil {
		pt.handleMu.RUnlock()
		return err
	}
	defer syscall.CloseHandle(snap)

	childrenByPPID := make(map[int][]int, 64)
	var entry syscall.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	var budgetErr error
	if err := syscall.Process32First(snap, &entry); err == nil {
		for {
			if !deadline.IsZero() && !time.Now().Before(deadline) {
				budgetErr = context.DeadlineExceeded
				break
			}
			pid := int(entry.ProcessID)
			ppid := int(entry.ParentProcessID)
			if pid > 0 && ppid > 0 {
				childrenByPPID[ppid] = append(childrenByPPID[ppid], pid)
			}
			if err := syscall.Process32Next(snap, &entry); err != nil {
				break
			}
		}
	}
	if budgetErr != nil {
		pt.handleMu.RUnlock()
		return budgetErr
	}

	// SnapshotDescendants: collect stale handles without closing under RLock,
	// then close stale handles ONLY under exclusive handleMu.Lock() so concurrent
	// Kill/Alive callers holding handleMu.RLock() never see a closed handle (P2-D)!
	pt.mu.Lock()
	if pt.closed || pt.descHandles == nil {
		pt.mu.Unlock()
		pt.handleMu.RUnlock()
		return nil
	}
	queue := make([]int, 0, 1+len(pt.descHandles))
	visited := make(map[int]struct{}, 1+len(pt.descHandles))
	if pt.rootHandle != 0 {
		st := windowsHandleAliveStatus(pt.rootHandle)
		matches, known := windowsHandleCreateTimeStatus(pt.rootHandle, pt.rootCreateTime, pt.hasRootCT)
		if st == ProcessAlive && (!known || matches) {
			queue = append(queue, rootPID)
			visited[rootPID] = struct{}{}
		}
	}
	var staleHandles []syscall.Handle
	for d, p := range pt.descHandles {
		st := windowsHandleAliveStatus(p.handle)
		matches, known := windowsHandleCreateTimeStatus(p.handle, p.createTime, p.hasCT)
		if st == ProcessAlive && (!known || matches) {
			if _, ok := visited[d]; !ok {
				visited[d] = struct{}{}
				queue = append(queue, d)
			}
		} else if st == ProcessDead || (known && !matches) {
			staleHandles = append(staleHandles, p.handle)
			delete(pt.descHandles, d)
		}
		// If st == ProcessUnknown, retain handle conservatively rather than dropping it.
	}
	for len(queue) > 0 {
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			budgetErr = context.DeadlineExceeded
			break
		}
		cur := queue[0]
		queue = queue[1:]
		for _, child := range childrenByPPID[cur] {
			if !deadline.IsZero() && !time.Now().Before(deadline) {
				budgetErr = context.DeadlineExceeded
				break
			}
			if _, seen := visited[child]; seen {
				continue
			}
			visited[child] = struct{}{}
			if _, already := pt.descHandles[child]; !already {
				if h, openErr := syscall.OpenProcess(processQueryLimitedInfo|processSynchronize|processTerminate, false, uint32(child)); openErr == nil {
					ct, hasCT := windowsHandleCreateTime(h)
					pt.descHandles[child] = windowsPinnedProc{handle: h, createTime: ct, hasCT: hasCT}
					pt.descVersion++
				}
			}
			queue = append(queue, child)
		}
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
	return budgetErr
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

	if windowsHandleAliveStatus(dupRH) != ProcessAlive {
		return false, nil
	}
	matches, known := windowsHandleCreateTimeStatus(dupRH, rootCT, hasRootCT)
	if !known || !matches {
		return false, nil
	}
	err := syscall.TerminateProcess(dupRH, exitCode)
	if err != nil {
		if windowsHandleAliveStatus(dupRH) == ProcessDead {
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

func waitWindowsHandleDeadUntil(h syscall.Handle, deadline time.Time) AliveStatus {
	if h == 0 {
		return ProcessDead
	}
	if st := windowsHandleAliveStatus(h); st != ProcessAlive {
		return st
	}
	if deadline.IsZero() {
		deadline = time.Now().Add(200 * time.Millisecond)
	}
	rem := time.Until(deadline)
	if rem <= 0 {
		return windowsHandleAliveStatus(h)
	}
	ms := uint32(rem / time.Millisecond)
	if ms == 0 {
		ms = 1
	}
	state, err := syscall.WaitForSingleObject(h, ms)
	if err != nil {
		return ProcessUnknown
	}
	switch state {
	case syscall.WAIT_OBJECT_0:
		return ProcessDead
	case waitTimeout:
		return ProcessAlive
	default:
		return ProcessUnknown
	}
}

func queryJobAlive(job syscall.Handle) AliveStatus {
	if job == 0 {
		return ProcessDead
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
			return ProcessAlive
		}
		return ProcessDead
	}
	if callErr == errMoreData {
		return ProcessAlive
	}
	return ProcessUnknown
}

func waitJobDeadUntil(job syscall.Handle, deadline time.Time) AliveStatus {
	if job == 0 {
		return ProcessDead
	}
	if st := queryJobAlive(job); st == ProcessDead {
		return ProcessDead
	}
	if deadline.IsZero() {
		deadline = time.Now().Add(200 * time.Millisecond)
	}
	for time.Now().Before(deadline) {
		if st := queryJobAlive(job); st == ProcessDead {
			return ProcessDead
		}
		sleep := min(10*time.Millisecond, time.Until(deadline))
		if sleep <= 0 {
			break
		}
		time.Sleep(sleep)
	}
	return queryJobAlive(job)
}

// KillGroupFastBounded terminates the Win32 Job Object or verified pinned root
// handle using exitCode within a shared absolute deadline using owned duplicated
// handles so Close() can never race CloseHandle (P1-5, P2-4, P2-5, P2-06).
func (pt *ProcessTree) KillGroupFastBounded(exitCode uint32, timeout time.Duration) (bool, error) {
	if pt == nil {
		return false, nil
	}
	var deadline time.Time
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
	}

	var (
		dupJob    syscall.Handle
		dupRH     syscall.Handle
		rootCT    syscall.Filetime
		hasRootCT bool
		hadJob    bool
		dupErr    error
	)
	pt.handleMu.RLock()
	pt.mu.Lock()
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
		var err error
		dupRH, err = dupWindowsHandle(pt.rootHandle)
		if err != nil && dupErr == nil {
			dupErr = err
		}
		rootCT = pt.rootCreateTime
		hasRootCT = pt.hasRootCT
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
	if dupRH != 0 && windowsHandleAliveStatus(dupRH) == ProcessAlive {
		if matches, known := windowsHandleCreateTimeStatus(dupRH, rootCT, hasRootCT); known && matches {
			mainWasAlive = true
		}
	}

	if dupJob != 0 {
		ok, _, callErr := procTerminateJobObject.Call(uintptr(dupJob), uintptr(exitCode))
		if ok != 0 {
			if !deadline.IsZero() {
				_ = waitJobDeadUntil(dupJob, deadline)
			}
			// P2-4: Only report terminated=true when the main/root process itself
			// was alive (never solely because an auxiliary child lived in the job!).
			return mainWasAlive, nil
		}
		if queryJobAlive(dupJob) == ProcessDead {
			return false, nil
		}
		return false, callErr
	}
	if hadJob {
		return false, dupErr
	}
	if mainWasAlive {
		err := syscall.TerminateProcess(dupRH, exitCode)
		if err != nil && windowsHandleAliveStatus(dupRH) == ProcessDead {
			return false, nil
		}
		if err == nil && !deadline.IsZero() {
			_ = waitWindowsHandleDeadUntil(dupRH, deadline)
		}
		return err == nil, err
	}
	return false, dupErr
}

// KillBounded terminates the tracked Windows Job Object / pinned handles within
// a shared absolute deadline (P2-D, P2-06).
func (pt *ProcessTree) KillBounded(timeout time.Duration) error {
	_, err := pt.KillBoundedConfirmed(timeout)
	return err
}

// KillBoundedConfirmed terminates the tracked process tree within ONE shared
// absolute deadline using owned duplicated handles (zero raw unowned handles or
// PIDs across Close()), accounting for EVERY failed handle duplication/query
// and confirming actual process/job exit before returning confirmed=true
// (P2-A, P2-D, P2-06, P2-5).
func (pt *ProcessTree) KillBoundedConfirmed(timeout time.Duration) (bool, error) {
	if pt == nil {
		return true, nil
	}
	var deadline time.Time
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
	}

	var firstErr error
	hadUnknown := false
	if snapErr := pt.snapshotDescendantsBounded(deadline); snapErr != nil {
		hadUnknown = true
		firstErr = snapErr
	}
	if !deadline.IsZero() && !time.Now().Before(deadline) {
		if firstErr == nil {
			firstErr = context.DeadlineExceeded
		}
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
	pt.handleMu.RLock()
	pt.mu.Lock()
	if pt.closed {
		pt.mu.Unlock()
		pt.handleMu.RUnlock()
		return true, nil
	}
	pid = pt.pid
	seenVer = pt.descVersion
	if pt.job != 0 {
		hadJob = true
		var err error
		dupJob, err = dupWindowsHandle(pt.job)
		if err != nil {
			hadUnknown = true
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	if pt.rootHandle != 0 {
		hadRoot = true
		var err error
		dupRH, err = dupWindowsHandle(pt.rootHandle)
		if err != nil {
			hadUnknown = true
			if firstErr == nil {
				firstErr = err
			}
		}
		rootCT = pt.rootCreateTime
		hasRootCT = pt.hasRootCT
	}
	for _, p := range pt.descHandles {
		dh, err := dupWindowsHandle(p.handle)
		if err != nil {
			hadUnknown = true
			if firstErr == nil {
				firstErr = err
			}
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
		if firstErr == nil {
			firstErr = context.DeadlineExceeded
		}
		return false, firstErr
	}

	if hadJob {
		if dupJob != 0 {
			ok, _, callErr := procTerminateJobObject.Call(uintptr(dupJob), 1)
			if ok != 0 {
				// P2-06 & P2-5: Confirm actual job exit AND zero unknown/dup failures!
				st := waitJobDeadUntil(dupJob, deadline)
				return st == ProcessDead && !hadUnknown && firstErr == nil, firstErr
			}
			if queryJobAlive(dupJob) == ProcessDead {
				return !hadUnknown && firstErr == nil, firstErr
			}
			if firstErr == nil && callErr != nil {
				firstErr = callErr
			}
		}
		// Fallback when TerminateJobObject or Job handle duplication failed:
		// try owned verified dupRH + bounded taskkill, while NEVER returning
		// confirmed=true if Job handle itself could not be verified dead!
		if dupRH != 0 && windowsHandleAliveStatus(dupRH) == ProcessAlive {
			if matches, known := windowsHandleCreateTimeStatus(dupRH, rootCT, hasRootCT); known && matches {
				_ = syscall.TerminateProcess(dupRH, 1)
				if dupJob != 0 && waitJobDeadUntil(dupJob, deadline) == ProcessDead {
					return !hadUnknown && firstErr == nil, firstErr
				}
				if windowsHandleAliveStatus(dupRH) == ProcessAlive {
					rem := 5 * time.Second
					if !deadline.IsZero() {
						rem = time.Until(deadline)
					}
					if rem > 0 {
						if tkErr := taskkillTreeBounded(pid, rem); tkErr != nil {
							return false, fmt.Errorf("Windows job termination failed (%v) and taskkill failed: %w", firstErr, tkErr)
						}
						if dupJob != 0 && waitJobDeadUntil(dupJob, deadline) == ProcessDead {
							return !hadUnknown && firstErr == nil, firstErr
						}
					} else if firstErr == nil {
						firstErr = context.DeadlineExceeded
					}
				}
			}
		}
		if dupJob == 0 {
			return false, firstErr
		}
		return queryJobAlive(dupJob) == ProcessDead && !hadUnknown && firstErr == nil, firstErr
	}

	// Non-Job fallback path: verify & terminate root and every pinned descendant.
	if hadRoot && dupRH != 0 {
		st := windowsHandleAliveStatus(dupRH)
		matches, known := windowsHandleCreateTimeStatus(dupRH, rootCT, hasRootCT)
		if st == ProcessUnknown || !known {
			hadUnknown = true
		} else if st == ProcessAlive && matches {
			if err := syscall.TerminateProcess(dupRH, 1); err != nil && windowsHandleAliveStatus(dupRH) != ProcessDead {
				if firstErr == nil {
					firstErr = err
				}
			}
		}
	}
	for _, p := range dupPinned {
		if p.handle == 0 {
			continue
		}
		st := windowsHandleAliveStatus(p.handle)
		matches, known := windowsHandleCreateTimeStatus(p.handle, p.createTime, p.hasCT)
		if st == ProcessUnknown || !known {
			hadUnknown = true
			continue
		}
		if st == ProcessAlive && matches {
			if err := syscall.TerminateProcess(p.handle, 1); err != nil && windowsHandleAliveStatus(p.handle) != ProcessDead {
				if firstErr == nil {
					firstErr = err
				}
			}
		}
	}

	// Confirm actual exit of every owned duplicated handle within shared deadline!
	allDead := true
	if hadRoot && dupRH != 0 {
		matches, known := windowsHandleCreateTimeStatus(dupRH, rootCT, hasRootCT)
		if !known {
			hadUnknown = true
			allDead = false
		} else if matches {
			if waitWindowsHandleDeadUntil(dupRH, deadline) != ProcessDead {
				allDead = false
			}
		}
	}
	for _, p := range dupPinned {
		if p.handle == 0 {
			continue
		}
		matches, known := windowsHandleCreateTimeStatus(p.handle, p.createTime, p.hasCT)
		if !known {
			hadUnknown = true
			allDead = false
			continue
		}
		if matches {
			if waitWindowsHandleDeadUntil(p.handle, deadline) != ProcessDead {
				allDead = false
			}
		}
	}

	// Re-check under lock whether new descendants were recorded concurrently!
	pt.mu.Lock()
	if !pt.closed && pt.descVersion != seenVer {
		allDead = false
	}
	pt.mu.Unlock()

	return allDead && !hadUnknown && firstErr == nil, firstErr
}

// Kill forcefully terminates the tracked Windows Job Object or every pinned,
// creation-time-verified OpenProcess handle.
func (pt *ProcessTree) Kill() error {
	_, err := pt.KillBoundedConfirmed(0)
	return err
}

// AliveStatusBounded queries process-tree liveness within timeout (when > 0),
// returning ProcessUnknown if the budget expires or ANY Job/handle query fails
// (never returning ProcessDead on unknown/failed queries, P2-5).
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
	pt.handleMu.RLock()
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
	pt.mu.Lock()
	if pt.closed {
		pt.mu.Unlock()
		return ProcessDead
	}
	job := pt.job
	rh := pt.rootHandle
	rootCT := pt.rootCreateTime
	hasRootCT := pt.hasRootCT
	seenVer := pt.descVersion
	pinned := make([]windowsPinnedProc, 0, len(pt.descHandles))
	for _, p := range pt.descHandles {
		pinned = append(pinned, p)
	}
	pt.mu.Unlock()

	if job != 0 {
		return queryJobAlive(job)
	}

	sawUnknown := false
	if rh != 0 {
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			return ProcessUnknown
		}
		st := windowsHandleAliveStatus(rh)
		switch st {
		case ProcessAlive:
			matches, known := windowsHandleCreateTimeStatus(rh, rootCT, hasRootCT)
			if !known {
				sawUnknown = true
			} else if matches {
				return ProcessAlive
			}
		case ProcessUnknown:
			sawUnknown = true
		}
	}
	for _, p := range pinned {
		if p.handle == 0 {
			continue
		}
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			return ProcessUnknown
		}
		st := windowsHandleAliveStatus(p.handle)
		switch st {
		case ProcessAlive:
			matches, known := windowsHandleCreateTimeStatus(p.handle, p.createTime, p.hasCT)
			if !known {
				sawUnknown = true
			} else if matches {
				return ProcessAlive
			}
		case ProcessUnknown:
			sawUnknown = true
		}
	}
	if sawUnknown {
		return ProcessUnknown
	}
	pt.mu.Lock()
	changed := !pt.closed && pt.descVersion != seenVer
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
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	killCmd := CommandContext(ctx, "taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
	// P2-06: Set WaitDelay so CombinedOutput never hangs past ctx deadline if a
	// grandchild inherits stdout/stderr pipes!
	killCmd.WaitDelay = min(200*time.Millisecond, timeout)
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

func windowsHandleCreateTimeStatus(h syscall.Handle, want syscall.Filetime, hasWant bool) (matches bool, known bool) {
	if !hasWant {
		return true, true
	}
	got, ok := windowsHandleCreateTime(h)
	if !ok {
		return false, false
	}
	return got == want, true
}

func windowsHandleAliveStatus(h syscall.Handle) AliveStatus {
	if h == 0 {
		return ProcessDead
	}
	state, err := syscall.WaitForSingleObject(h, 0)
	if err != nil {
		return ProcessUnknown
	}
	switch state {
	case syscall.WAIT_OBJECT_0:
		return ProcessDead
	case waitTimeout:
		return ProcessAlive
	default:
		return ProcessUnknown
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
	return windowsHandleAliveStatus(h)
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
