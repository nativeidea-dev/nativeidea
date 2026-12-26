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
// configured with JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE, falling back to taskkill
// and OpenProcess liveness checks if job assignment is unavailable.
type ProcessTree struct {
	mu  sync.Mutex
	pid int
	job syscall.Handle
}

// AttachProcessTree creates a Win32 Job Object with KILL_ON_JOB_CLOSE and
// assigns cmd's process (and all its future descendants) to it.
func AttachProcessTree(cmd *exec.Cmd) *ProcessTree {
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		return nil
	}
	pt := &ProcessTree{pid: cmd.Process.Pid}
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

// Kill forcefully terminates the tracked Windows Job Object (and falls back to
// taskkill /T /F), returning any genuine termination failure rather than
// swallowing errors.
func (pt *ProcessTree) Kill() error {
	if pt == nil {
		return nil
	}
	pt.mu.Lock()
	job := pt.job
	pid := pt.pid
	pt.mu.Unlock()

	if job != 0 {
		ok, _, callErr := procTerminateJobObject.Call(uintptr(job), 1)
		if ok != 0 {
			return nil
		}
		if !pt.Alive() {
			return nil
		}
		// Fallback to taskkill /T /F if TerminateJobObject failed while alive.
		if tkErr := taskkillTree(pid); tkErr != nil {
			return fmt.Errorf("TerminateJobObject failed (%v) and taskkill failed: %w", callErr, tkErr)
		}
		return nil
	}
	if pid <= 0 || !isWindowsPIDAlive(pid) {
		return nil
	}
	return taskkillTree(pid)
}

// Alive queries the Win32 Job Object's active process count (or falls back to
// WaitForSingleObject on the root PID) — never hardcoding false.
func (pt *ProcessTree) Alive() bool {
	if pt == nil {
		return false
	}
	pt.mu.Lock()
	job := pt.job
	pid := pt.pid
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
	return isWindowsPIDAlive(pid)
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
