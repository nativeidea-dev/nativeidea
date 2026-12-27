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
	if pt == nil || pt.pid <= 0 {
		return
	}
	pt.handleMu.RLock()

	pt.mu.Lock()
	if pt.closed || pt.job != 0 {
		pt.mu.Unlock()
		pt.handleMu.RUnlock()
		return
	}
	rootPID := pt.pid
	pt.mu.Unlock()

	snap, err := syscall.CreateToolhelp32Snapshot(th32csSnapProcess, 0)
	if err != nil {
		pt.handleMu.RUnlock()
		return
	}
	defer syscall.CloseHandle(snap)

	childrenByPPID := make(map[int][]int, 64)
	var entry syscall.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := syscall.Process32First(snap, &entry); err == nil {
		for {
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

	// SnapshotDescendants: collect stale handles without closing under RLock,
	// then close stale handles ONLY under exclusive handleMu.Lock() so concurrent
	// Kill/Alive callers holding handleMu.RLock() never see a closed handle (P2-D)!
	pt.mu.Lock()
	if pt.closed || pt.descHandles == nil {
		pt.mu.Unlock()
		pt.handleMu.RUnlock()
		return
	}
	queue := make([]int, 0, 1+len(pt.descHandles))
	visited := make(map[int]struct{}, 1+len(pt.descHandles))
	if pt.rootHandle != 0 && isWindowsHandleAlive(pt.rootHandle) && (!pt.hasRootCT || windowsHandleCreateTimeMatches(pt.rootHandle, pt.rootCreateTime)) {
		queue = append(queue, rootPID)
		visited[rootPID] = struct{}{}
	}
	var staleHandles []syscall.Handle
	for d, p := range pt.descHandles {
		if isWindowsHandleAlive(p.handle) && (!p.hasCT || windowsHandleCreateTimeMatches(p.handle, p.createTime)) {
			if _, ok := visited[d]; !ok {
				visited[d] = struct{}{}
				queue = append(queue, d)
			}
		} else {
			staleHandles = append(staleHandles, p.handle)
			delete(pt.descHandles, d)
		}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, child := range childrenByPPID[cur] {
			if _, seen := visited[child]; seen {
				continue
			}
			visited[child] = struct{}{}
			if _, already := pt.descHandles[child]; !already {
				if h, openErr := syscall.OpenProcess(processQueryLimitedInfo|processSynchronize|processTerminate, false, uint32(child)); openErr == nil {
					ct, hasCT := windowsHandleCreateTime(h)
					pt.descHandles[child] = windowsPinnedProc{handle: h, createTime: ct, hasCT: hasCT}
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
}

// KillGroupFast immediately terminates the Win32 Job Object or pinned root handle.
func (pt *ProcessTree) KillGroupFast() error {
	_, err := pt.KillGroupFastWithCode(1)
	return err
}

// KillGroupFastWithCode terminates the Win32 Job Object or verified pinned root
// handle using exitCode (e.g. ProbeForceKillExitCode for health probes, P1-5),
// holding handleMu.RLock() throughout so Close() cannot race CloseHandle (P2-5).
func (pt *ProcessTree) KillGroupFastWithCode(exitCode uint32) (bool, error) {
	return pt.KillGroupFastBounded(exitCode, 0)
}

func dupWindowsHandle(h syscall.Handle) (syscall.Handle, bool) {
	if h == 0 {
		return 0, false
	}
	cur, err := syscall.GetCurrentProcess()
	if err != nil {
		return 0, false
	}
	var dup syscall.Handle
	if err := syscall.DuplicateHandle(cur, h, cur, &dup, 0, false, syscall.DUPLICATE_SAME_ACCESS); err != nil {
		return 0, false
	}
	return dup, true
}

func waitWindowsHandleDeadUntil(h syscall.Handle, deadline time.Time) bool {
	if h == 0 {
		return true
	}
	if !isWindowsHandleAlive(h) {
		return true
	}
	if deadline.IsZero() {
		deadline = time.Now().Add(200 * time.Millisecond)
	}
	rem := time.Until(deadline)
	if rem <= 0 {
		return !isWindowsHandleAlive(h)
	}
	ms := uint32(rem / time.Millisecond)
	if ms == 0 {
		ms = 1
	}
	state, err := syscall.WaitForSingleObject(h, ms)
	if err != nil {
		return !isWindowsHandleAlive(h)
	}
	return state == syscall.WAIT_OBJECT_0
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

func waitJobDeadUntil(job syscall.Handle, deadline time.Time) bool {
	if job == 0 {
		return true
	}
	if queryJobAlive(job) == ProcessDead {
		return true
	}
	if deadline.IsZero() {
		deadline = time.Now().Add(200 * time.Millisecond)
	}
	for time.Now().Before(deadline) {
		if queryJobAlive(job) == ProcessDead {
			return true
		}
		sleep := min(10*time.Millisecond, time.Until(deadline))
		if sleep <= 0 {
			break
		}
		time.Sleep(sleep)
	}
	return queryJobAlive(job) == ProcessDead
}

// KillGroupFastBounded terminates the Win32 Job Object or verified pinned root
// handle using exitCode within a shared absolute deadline using owned duplicated
// handles so Close() can never race CloseHandle (P1-5, P2-5, P2-06).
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
	)
	pt.handleMu.RLock()
	pt.mu.Lock()
	if pt.closed {
		pt.mu.Unlock()
		pt.handleMu.RUnlock()
		return false, nil
	}
	if pt.job != 0 {
		dupJob, _ = dupWindowsHandle(pt.job)
	}
	if pt.rootHandle != 0 {
		dupRH, _ = dupWindowsHandle(pt.rootHandle)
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

	if dupJob != 0 {
		wasAlive := queryJobAlive(dupJob) == ProcessAlive
		ok, _, callErr := procTerminateJobObject.Call(uintptr(dupJob), uintptr(exitCode))
		if ok != 0 {
			if !deadline.IsZero() {
				_ = waitJobDeadUntil(dupJob, deadline)
			}
			return wasAlive, nil
		}
		if queryJobAlive(dupJob) == ProcessDead {
			return false, nil
		}
		return false, callErr
	}
	if dupRH != 0 && isWindowsHandleAlive(dupRH) && (!hasRootCT || windowsHandleCreateTimeMatches(dupRH, rootCT)) {
		err := syscall.TerminateProcess(dupRH, exitCode)
		if err != nil && !isWindowsHandleAlive(dupRH) {
			return false, nil
		}
		if err == nil && !deadline.IsZero() {
			_ = waitWindowsHandleDeadUntil(dupRH, deadline)
		}
		return err == nil, err
	}
	return false, nil
}

// KillBounded terminates the tracked Windows Job Object / pinned handles within
// a shared absolute deadline (P2-D, P2-06).
func (pt *ProcessTree) KillBounded(timeout time.Duration) error {
	_, err := pt.KillBoundedConfirmed(timeout)
	return err
}

// KillBoundedConfirmed terminates the tracked process tree within ONE shared
// absolute deadline using owned duplicated handles (zero raw unowned handles or
// PIDs across Close()), confirming actual process/job exit before returning
// confirmed=true (P2-A, P2-D, P2-06).
func (pt *ProcessTree) KillBoundedConfirmed(timeout time.Duration) (bool, error) {
	if pt == nil {
		return true, nil
	}
	var deadline time.Time
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
	}

	pt.SnapshotDescendants()
	if !deadline.IsZero() && !time.Now().Before(deadline) {
		return pt.AliveStatus() == ProcessDead, nil
	}

	var (
		dupJob    syscall.Handle
		dupRH     syscall.Handle
		rootCT    syscall.Filetime
		hasRootCT bool
		pid       int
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
	if pt.job != 0 {
		dupJob, _ = dupWindowsHandle(pt.job)
	}
	if pt.rootHandle != 0 {
		dupRH, _ = dupWindowsHandle(pt.rootHandle)
		rootCT = pt.rootCreateTime
		hasRootCT = pt.hasRootCT
	}
	for _, p := range pt.descHandles {
		if dh, ok := dupWindowsHandle(p.handle); ok {
			dupPinned = append(dupPinned, windowsPinnedProc{handle: dh, createTime: p.createTime, hasCT: p.hasCT})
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
		for _, p := range dupPinned {
			if p.handle != 0 {
				_ = syscall.CloseHandle(p.handle)
			}
		}
	}()

	if dupJob != 0 {
		ok, _, callErr := procTerminateJobObject.Call(uintptr(dupJob), 1)
		if ok != 0 {
			// P2-06: Confirm actual job exit within shared deadline before returning confirmed=true!
			return waitJobDeadUntil(dupJob, deadline), nil
		}
		if queryJobAlive(dupJob) == ProcessDead {
			return true, nil
		}
		// Prefer handle-based TerminateProcess on our owned verified dupRH first!
		if dupRH != 0 && isWindowsHandleAlive(dupRH) && (!hasRootCT || windowsHandleCreateTimeMatches(dupRH, rootCT)) {
			_ = syscall.TerminateProcess(dupRH, 1)
			if waitJobDeadUntil(dupJob, deadline) {
				return true, nil
			}
			// Fallback to bounded taskkill only while owned dupRH still proves root identity!
			if isWindowsHandleAlive(dupRH) && (!hasRootCT || windowsHandleCreateTimeMatches(dupRH, rootCT)) {
				rem := 5 * time.Second
				if !deadline.IsZero() {
					rem = time.Until(deadline)
				}
				if rem > 0 {
					if tkErr := taskkillTreeBounded(pid, rem); tkErr != nil {
						return false, fmt.Errorf("TerminateJobObject failed (%v) and taskkill failed: %w", callErr, tkErr)
					}
					return waitJobDeadUntil(dupJob, deadline), nil
				}
			}
		}
		return queryJobAlive(dupJob) == ProcessDead, callErr
	}

	var firstErr error
	if dupRH != 0 && isWindowsHandleAlive(dupRH) && (!hasRootCT || windowsHandleCreateTimeMatches(dupRH, rootCT)) {
		if err := syscall.TerminateProcess(dupRH, 1); err != nil && isWindowsHandleAlive(dupRH) {
			firstErr = err
		}
	}
	for _, p := range dupPinned {
		if p.handle != 0 && isWindowsHandleAlive(p.handle) && (!p.hasCT || windowsHandleCreateTimeMatches(p.handle, p.createTime)) {
			if err := syscall.TerminateProcess(p.handle, 1); err != nil && isWindowsHandleAlive(p.handle) && firstErr == nil {
				firstErr = err
			}
		}
	}

	// Confirm actual exit of every owned duplicated handle within shared deadline!
	allDead := true
	if dupRH != 0 && (!hasRootCT || windowsHandleCreateTimeMatches(dupRH, rootCT)) {
		if !waitWindowsHandleDeadUntil(dupRH, deadline) {
			allDead = false
		}
	}
	for _, p := range dupPinned {
		if p.handle != 0 && (!p.hasCT || windowsHandleCreateTimeMatches(p.handle, p.createTime)) {
			if !waitWindowsHandleDeadUntil(p.handle, deadline) {
				allDead = false
			}
		}
	}
	return allDead, firstErr
}

// Kill forcefully terminates the tracked Windows Job Object or every pinned,
// creation-time-verified OpenProcess handle.
func (pt *ProcessTree) Kill() error {
	_, err := pt.KillBoundedConfirmed(0)
	return err
}

// AliveStatusBounded matches the cross-platform ProcessTree interface.
func (pt *ProcessTree) AliveStatusBounded(_ time.Duration) AliveStatus {
	return pt.AliveStatus()
}

// AliveStatus queries the Win32 Job Object's active process count or pinned,
// creation-time-verified OpenProcess handles under handleMu.RLock() so Close()
// never closes handles mid-query (P1-3, P1-4, P2-5).
func (pt *ProcessTree) AliveStatus() AliveStatus {
	if pt == nil {
		return ProcessDead
	}
	pt.handleMu.RLock()
	defer pt.handleMu.RUnlock()
	return pt.aliveStatusRLocked()
}

func (pt *ProcessTree) aliveStatusRLocked() AliveStatus {
	pt.mu.Lock()
	if pt.closed {
		pt.mu.Unlock()
		return ProcessDead
	}
	job := pt.job
	rh := pt.rootHandle
	rootCT := pt.rootCreateTime
	hasRootCT := pt.hasRootCT
	pinned := make([]windowsPinnedProc, 0, len(pt.descHandles))
	for _, p := range pt.descHandles {
		pinned = append(pinned, p)
	}
	pt.mu.Unlock()

	if job != 0 {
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
	if rh != 0 && isWindowsHandleAlive(rh) && (!hasRootCT || windowsHandleCreateTimeMatches(rh, rootCT)) {
		return ProcessAlive
	}
	for _, p := range pinned {
		if p.handle != 0 && isWindowsHandleAlive(p.handle) && (!p.hasCT || windowsHandleCreateTimeMatches(p.handle, p.createTime)) {
			return ProcessAlive
		}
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
	if err != nil && isWindowsPIDAlive(pid) {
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

func windowsHandleCreateTimeMatches(h syscall.Handle, want syscall.Filetime) bool {
	got, ok := windowsHandleCreateTime(h)
	return ok && got == want
}

func isWindowsHandleAlive(h syscall.Handle) bool {
	if h == 0 {
		return false
	}
	state, err := syscall.WaitForSingleObject(h, 0)
	if err != nil {
		return false
	}
	return state == waitTimeout
}

func isWindowsPIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(processSynchronize, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	return isWindowsHandleAlive(h)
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
