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

// KillGroupFastBounded matches the cross-platform ProcessTree interface.
func (pt *ProcessTree) KillGroupFastBounded(exitCode uint32, _ time.Duration) (bool, error) {
	if pt == nil {
		return false, nil
	}
	pt.handleMu.RLock()
	defer pt.handleMu.RUnlock()

	pt.mu.Lock()
	if pt.closed {
		pt.mu.Unlock()
		return false, nil
	}
	job := pt.job
	rh := pt.rootHandle
	rootCT := pt.rootCreateTime
	hasRootCT := pt.hasRootCT
	pt.mu.Unlock()

	if job != 0 {
		wasAlive := pt.aliveStatusRLocked() == ProcessAlive
		ok, _, callErr := procTerminateJobObject.Call(uintptr(job), uintptr(exitCode))
		if ok != 0 {
			return wasAlive, nil
		}
		if pt.aliveStatusRLocked() == ProcessDead {
			return false, nil
		}
		return false, callErr
	}
	if rh != 0 && isWindowsHandleAlive(rh) && (!hasRootCT || windowsHandleCreateTimeMatches(rh, rootCT)) {
		err := syscall.TerminateProcess(rh, exitCode)
		if err != nil && !isWindowsHandleAlive(rh) {
			return false, nil
		}
		return err == nil, err
	}
	return false, nil
}

// KillBounded terminates the tracked Windows Job Object / pinned handles and
// bounds any fallback taskkill /T /F execution to timeout (P2-D).
func (pt *ProcessTree) KillBounded(timeout time.Duration) error {
	_, err := pt.KillBoundedConfirmed(timeout)
	return err
}

// KillBoundedConfirmed terminates the tracked process tree within timeout and
// reports whether the tree is confirmed dead. Executes fallback taskkill /T /F
// OUTSIDE handleMu.RLock() with a bounded context timeout so Close() is never
// blocked indefinitely (P2-A & P2-D).
func (pt *ProcessTree) KillBoundedConfirmed(timeout time.Duration) (bool, error) {
	if pt == nil {
		return true, nil
	}
	pt.SnapshotDescendants()

	var (
		needTaskkill bool
		taskkillPID  int
		jobCallErr   error
		firstErr     error
	)

	pt.handleMu.RLock()
	pt.mu.Lock()
	if pt.closed {
		pt.mu.Unlock()
		pt.handleMu.RUnlock()
		return true, nil
	}
	job := pt.job
	pid := pt.pid
	rh := pt.rootHandle
	rootCT := pt.rootCreateTime
	hasRootCT := pt.hasRootCT
	pinned := make([]windowsPinnedProc, 0, len(pt.descHandles))
	for _, p := range pt.descHandles {
		pinned = append(pinned, p)
	}
	pt.mu.Unlock()

	if job != 0 {
		ok, _, callErr := procTerminateJobObject.Call(uintptr(job), 1)
		if ok != 0 || pt.aliveStatusRLocked() == ProcessDead {
			pt.handleMu.RUnlock()
			return true, nil
		}
		jobCallErr = callErr
		// Verify pinned root handle creation time while still holding handleMu.RLock(),
		// then run taskkill OUTSIDE handleMu.RLock() (P2-D)!
		if rh != 0 && isWindowsHandleAlive(rh) && (!hasRootCT || windowsHandleCreateTimeMatches(rh, rootCT)) {
			needTaskkill = true
			taskkillPID = pid
		}
		pt.handleMu.RUnlock()
		if needTaskkill {
			if tkErr := taskkillTreeBounded(taskkillPID, timeout); tkErr != nil {
				return false, fmt.Errorf("TerminateJobObject failed (%v) and taskkill failed: %w", jobCallErr, tkErr)
			}
			return pt.AliveStatus() == ProcessDead, nil
		}
		return false, jobCallErr
	}

	if rh != 0 && isWindowsHandleAlive(rh) && (!hasRootCT || windowsHandleCreateTimeMatches(rh, rootCT)) {
		if err := syscall.TerminateProcess(rh, 1); err != nil && isWindowsHandleAlive(rh) {
			firstErr = err
		}
	}
	for _, p := range pinned {
		if p.handle != 0 && isWindowsHandleAlive(p.handle) && (!p.hasCT || windowsHandleCreateTimeMatches(p.handle, p.createTime)) {
			if err := syscall.TerminateProcess(p.handle, 1); err != nil && isWindowsHandleAlive(p.handle) && firstErr == nil {
				firstErr = err
			}
		}
	}
	confirmed := pt.aliveStatusRLocked() == ProcessDead
	pt.handleMu.RUnlock()
	return confirmed, firstErr
}

// Kill forcefully terminates the tracked Windows Job Object or every pinned,
// creation-time-verified OpenProcess handle.
func (pt *ProcessTree) Kill() error {
	_, err := pt.KillBoundedConfirmed(0)
	return err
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
	ctx := context.Background()
	var cancel context.CancelFunc
	if timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	} else {
		ctx, cancel = context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
	}
	killCmd := CommandContext(ctx, "taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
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

// ProcessGroupAlive reports whether pid is still alive on Windows.
func ProcessGroupAlive(pid int) bool {
	return isWindowsPIDAlive(pid)
}
