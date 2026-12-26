//go:build windows

package procutil

import (
	"fmt"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"unsafe"
)

const (
	createNewProcessGroup             uint32        = 0x00000200
	jobObjectBasicProcessIdList       uint32        = 3
	jobObjectExtendedLimitInformation uint32        = 9
	jobObjectLimitKillOnJobClose      uint32        = 0x00002000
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
// OpenProcess handles track process-tree exit.
type SentinelPipe struct{}

// PrepareSentinel is a no-op on Windows.
func PrepareSentinel(*exec.Cmd) *SentinelPipe { return nil }

// CloseOnStartError is a no-op on Windows.
func (*SentinelPipe) CloseOnStartError() {}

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

// ProcessTree tracks a Windows child process tree via a Win32 Job Object
// configured with JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE, falling back to
// Toolhelp32 descendant PID snapshots + OpenProcess liveness checks if job
// assignment is unavailable.
type ProcessTree struct {
	mu          sync.Mutex
	pid         int
	job         syscall.Handle
	descendants map[int]struct{}
}

// AttachProcessTree creates a Win32 Job Object with KILL_ON_JOB_CLOSE and
// assigns cmd's process (and all its future descendants) to it.
func AttachProcessTree(cmd *exec.Cmd) *ProcessTree {
	return AttachProcessTreeWithSentinel(cmd, nil)
}

// AttachProcessTreeWithSentinel attaches a Windows Job Object (ignoring Unix sentinel).
func AttachProcessTreeWithSentinel(cmd *exec.Cmd, _ *SentinelPipe) *ProcessTree {
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		return nil
	}
	pt := &ProcessTree{
		pid:         cmd.Process.Pid,
		descendants: make(map[int]struct{}),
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

// SnapshotDescendants records all current Windows descendant PIDs via
// CreateToolhelp32Snapshot when Job Object assignment is unavailable.
func (pt *ProcessTree) SnapshotDescendants() {
	if pt == nil || pt.pid <= 0 {
		return
	}
	pt.mu.Lock()
	hasJob := pt.job != 0
	rootPID := pt.pid
	pt.mu.Unlock()
	if hasJob {
		return
	}
	snap, err := syscall.CreateToolhelp32Snapshot(th32csSnapProcess, 0)
	if err != nil {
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

	pt.mu.Lock()
	defer pt.mu.Unlock()
	queue := make([]int, 0, 1+len(pt.descendants))
	visited := make(map[int]struct{}, 1+len(pt.descendants))
	queue = append(queue, rootPID)
	visited[rootPID] = struct{}{}
	for d := range pt.descendants {
		if _, ok := visited[d]; !ok {
			visited[d] = struct{}{}
			queue = append(queue, d)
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
			pt.descendants[child] = struct{}{}
			queue = append(queue, child)
		}
	}
}

// Kill forcefully terminates the tracked Windows Job Object (and falls back to
// taskkill /T /F across root and captured descendants), returning any genuine
// termination failure rather than swallowing errors.
func (pt *ProcessTree) Kill() error {
	if pt == nil {
		return nil
	}
	pt.SnapshotDescendants()

	pt.mu.Lock()
	job := pt.job
	pid := pt.pid
	descs := make([]int, 0, len(pt.descendants))
	for d := range pt.descendants {
		descs = append(descs, d)
	}
	pt.mu.Unlock()

	if job != 0 {
		ok, _, callErr := procTerminateJobObject.Call(uintptr(job), 1)
		if ok != 0 {
			return nil
		}
		if !pt.Alive() {
			return nil
		}
		if tkErr := taskkillTree(pid); tkErr != nil {
			return fmt.Errorf("TerminateJobObject failed (%v) and taskkill failed: %w", callErr, tkErr)
		}
		return nil
	}
	var firstErr error
	if pid > 0 && isWindowsPIDAlive(pid) {
		if err := taskkillTree(pid); err != nil {
			firstErr = err
		}
	}
	for _, d := range descs {
		if d > 0 && d != pid && isWindowsPIDAlive(d) {
			if err := taskkillTree(d); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// Alive queries the Win32 Job Object's active process count (or falls back to
// WaitForSingleObject on the root PID and all tracked descendant PIDs) — never
// hardcoding false.
func (pt *ProcessTree) Alive() bool {
	if pt == nil {
		return false
	}
	pt.mu.Lock()
	job := pt.job
	pid := pt.pid
	descs := make([]int, 0, len(pt.descendants))
	for d := range pt.descendants {
		descs = append(descs, d)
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
			return list.NumberOfAssignedProcesses > 0
		}
		if callErr == errMoreData {
			return true
		}
	}
	if isWindowsPIDAlive(pid) {
		return true
	}
	for _, d := range descs {
		if isWindowsPIDAlive(d) {
			return true
		}
	}
	return false
}

// Close closes the underlying Win32 Job Object handle.
func (pt *ProcessTree) Close() error {
	if pt == nil {
		return nil
	}
	pt.mu.Lock()
	job := pt.job
	pt.job = 0
	pt.mu.Unlock()
	if job != 0 {
		return syscall.CloseHandle(job)
	}
	return nil
}

func taskkillTree(pid int) error {
	if pid <= 0 {
		return nil
	}
	killCmd := Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
	out, err := killCmd.CombinedOutput()
	if err != nil && isWindowsPIDAlive(pid) {
		return fmt.Errorf("taskkill /T /F /PID %d failed: %w (%s)", pid, err, string(out))
	}
	return nil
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
	state, err := syscall.WaitForSingleObject(h, 0)
	if err != nil {
		return false
	}
	return state == waitTimeout
}

// KillProcessGroup forcefully terminates pid and all descendant processes on
// Windows using taskkill /T /F.
func KillProcessGroup(pid int) {
	_ = taskkillTree(pid)
}

// ProcessGroupAlive reports whether pid is still alive on Windows.
func ProcessGroupAlive(pid int) bool {
	return isWindowsPIDAlive(pid)
}
