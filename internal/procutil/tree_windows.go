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
	"sync/atomic"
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

// Injectable Win32 hooks (defaulting to the real syscalls) so Windows fault-model
// tests can deterministically exercise P1-B, P1-C, P2-C, and P2-D edge cases.
var (
	winOpenProcessFn      = syscall.OpenProcess
	winCloseHandleFn      = syscall.CloseHandle
	winGetProcessTimesFn  = syscall.GetProcessTimes
	winWaitForSingleObjFn = syscall.WaitForSingleObject
	winTerminateProcessFn = syscall.TerminateProcess
	winDuplicateHandleFn  = dupWindowsHandleRaw
	winTakeToolhelpFn     = takeToolhelpSnapshotRaw
	winQueryJobAliveFn    = queryJobAliveRaw
	winTerminateJobObjFn  = terminateJobObjectRaw
	winBgWG               sync.WaitGroup
)

func waitWindowsBackgroundForTest() {
	winBgWG.Wait()
}

func deadlineExpired(deadline time.Time) bool {
	return !deadline.IsZero() && !time.Now().Before(deadline)
}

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

// WaitExitedNoReap is a Unix-only waitid(WNOWAIT) helper; Windows uses Job Objects.
func WaitExitedNoReap(int) bool { return false }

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

type windowsOwnedHandle struct {
	h       syscall.Handle
	pt      *ProcessTree
	closeFn func(syscall.Handle) error
	refs    atomic.Int32 // starts at 1 (owner); each async Win32 op borrows (+1) and releases (-1)
}

func newWindowsOwnedHandle(pt *ProcessTree, h syscall.Handle) *windowsOwnedHandle {
	if h == 0 {
		return nil
	}
	oh := &windowsOwnedHandle{
		h:       h,
		pt:      pt,
		closeFn: winCloseHandleFn,
	}
	oh.refs.Store(1)
	return oh
}

func (oh *windowsOwnedHandle) raw() syscall.Handle {
	if oh == nil {
		return 0
	}
	return oh.h
}

func (oh *windowsOwnedHandle) borrow() bool {
	if oh == nil || oh.h == 0 {
		return false
	}
	for {
		cur := oh.refs.Load()
		if cur <= 0 {
			return false
		}
		if oh.refs.CompareAndSwap(cur, cur+1) {
			return true
		}
	}
}

// releaseAsync is called by a background Win32 syscall goroutine in defer (while
// still inside winBgWG and pt.bgOpWG). If this goroutine is the last user
// (foreground already released on timeout or Close()), it closes the handle
// cleanly and records any close error for Close() to return (P2-1).
func (oh *windowsOwnedHandle) releaseAsync() {
	if oh == nil {
		return
	}
	if oh.refs.Add(-1) == 0 && oh.h != 0 {
		closeFn := oh.closeFn
		if closeFn == nil {
			closeFn = winCloseHandleFn
		}
		if err := closeFn(oh.h); err != nil && oh.pt != nil {
			oh.pt.recordBgCloseErr(fmt.Errorf("CloseHandle(0x%x): %w", uintptr(oh.h), err))
		}
	}
}

// releaseOwnedHandlesBounded decrements the foreground owner reference on each
// handle; any handle whose refcount reaches 0 (no active async Win32 syscall)
// is closed bounded by deadline (using its captured closeFn), while any handle
// still borrowed by a timed-out async Win32 syscall is left for that async
// goroutine (last user!) to close once its syscall returns (P2-1).
func (pt *ProcessTree) releaseOwnedHandlesBounded(handles []*windowsOwnedHandle, deadline time.Time) error {
	var ready []*windowsOwnedHandle
	for _, oh := range handles {
		if oh == nil || oh.h == 0 {
			continue
		}
		if oh.refs.Add(-1) == 0 {
			ready = append(ready, oh)
		}
	}
	if len(ready) == 0 {
		if deadlineExpired(deadline) {
			return context.DeadlineExceeded
		}
		return nil
	}
	if deadline.IsZero() {
		var errs []error
		for _, oh := range ready {
			closeFn := oh.closeFn
			if closeFn == nil {
				closeFn = winCloseHandleFn
			}
			if err := closeFn(oh.h); err != nil {
				errs = append(errs, fmt.Errorf("CloseHandle(0x%x): %w", uintptr(oh.h), err))
			}
		}
		return errors.Join(errs...)
	}
	done := make(chan error, 1)
	winBgWG.Add(1)
	if pt != nil {
		pt.bgCloseWG.Add(1)
	}
	go func() {
		defer winBgWG.Done()
		if pt != nil {
			defer pt.bgCloseWG.Done()
		}
		var errs []error
		for _, oh := range ready {
			closeFn := oh.closeFn
			if closeFn == nil {
				closeFn = winCloseHandleFn
			}
			if err := closeFn(oh.h); err != nil {
				errs = append(errs, fmt.Errorf("CloseHandle(0x%x): %w", uintptr(oh.h), err))
			}
		}
		done <- errors.Join(errs...)
	}()
	offloadDrain := func() {
		winBgWG.Add(1)
		if pt != nil {
			pt.bgCloseWG.Add(1)
		}
		go func() {
			defer winBgWG.Done()
			if pt != nil {
				defer pt.bgCloseWG.Done()
			}
			if bgErr := <-done; bgErr != nil && pt != nil {
				pt.recordBgCloseErr(bgErr)
			}
		}()
	}
	if deadlineExpired(deadline) {
		offloadDrain()
		return context.DeadlineExceeded
	}
	rem := time.Until(deadline)
	if rem <= 0 {
		offloadDrain()
		return context.DeadlineExceeded
	}
	t := time.NewTimer(rem)
	defer t.Stop()
	select {
	case err := <-done:
		if err != nil {
			return err
		}
		if deadlineExpired(deadline) {
			return context.DeadlineExceeded
		}
		return nil
	case <-t.C:
		offloadDrain()
		return context.DeadlineExceeded
	}
}

type windowsPinnedProc struct {
	handle     syscall.Handle
	owned      *windowsOwnedHandle
	createTime syscall.Filetime
	hasCT      bool
}

type windowsParentLifetime struct {
	createTime      syscall.Filetime
	hasCT           bool
	exitTime        syscall.Filetime
	hasExitTime     bool
	postExitScanned bool // P1-3: true ONLY after a full Toolhelp rescan started strictly AFTER exit cleanly covered this parent!
}

type windowsBranchGap struct {
	seq uint64
	err error
}

type windowsTimeoutRecord struct {
	seq uint64
	err error
}

// ProcessTree tracks a Windows child process tree via a Win32 Job Object
// configured with JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE, falling back to pinned
// OpenProcess handles + GetProcessTimes creation-time verification.
// handleMu (RWMutex) synchronizes ALL Win32 HANDLE API calls (RLock) against
// Close() (Lock) so CloseHandle NEVER closes a handle while another goroutine
// is actively invoking Win32 APIs on it (P1-4, P2-5).
type ProcessTree struct {
	handleMu                sync.RWMutex
	mu                      sync.Mutex
	closed                  bool
	closeCoord              closeState // P2-E: broadcasts Close() completion and error to concurrent/subsequent callers
	pid                     int
	rootHandle              syscall.Handle
	rootCreateTime          syscall.Filetime
	hasRootCT               bool
	job                     syscall.Handle
	unrecoverableRootAttach bool                                 // P1-B: initial root OpenProcess failed; NEVER re-open bare numeric rootPID!
	attachErr               error                                // non-nil when root OpenProcess or GetProcessTimes failed without Job (P2-E, P2-C)
	trackErr                error                                // non-nil when descendant OpenProcess/CT capture was incomplete (P2-E, P1-C)
	enumErr                 error                                // non-nil when Toolhelp Process32First/Next returned a non-EOF error (P2-4, P1-C)
	enumErrSeq              uint64                               // P1-3: branchSeq at which enumErr was recorded
	branchGaps              map[int]windowsBranchGap             // P1-4 & P1-3: per-parent-branch & monotonic-sequence gaps
	exitedParents           map[int]windowsParentLifetime        // P1-3: retained lifetime intervals of exited tracked parents for child discovery
	branchSeq               atomic.Uint64                        // P1-3: strictly monotonic sequence guarding scanStartSeq > gapSeq
	unresolvedChildren      map[int]error                        // P1-C: child PIDs whose OpenProcess/CT/PPID verification failed
	unresolvedChildParent   map[int]int                          // P2-2: parent PID for each unresolvedChild so clean exited-parent rescans only clear resolved branches
	timeoutErr              atomic.Pointer[windowsTimeoutRecord] // P1-C & P1-3: lock-free persisted timeout/budget error with monotonic seq
	descHandles             map[int]windowsPinnedProc
	rawOwned                map[syscall.Handle]*windowsOwnedHandle // P2-1: refcounted ownership wrappers for tree-owned raw handles
	descVersion             uint64
	bgOpWG                  sync.WaitGroup // P2-2: tracks timed-out background Win32 ops so Close() waits before closing handles
	bgCloseWG               sync.WaitGroup // P2-2: tracks background handle closes so Close() collects post-timeout close errors
	bgCloseMu               sync.Mutex
	bgCloseErrs             []error
}

func (pt *ProcessTree) ownedForRawLocked(h syscall.Handle, existing *windowsOwnedHandle) *windowsOwnedHandle {
	if h == 0 {
		return nil
	}
	if existing != nil && existing.h == h {
		if pt.rawOwned == nil {
			pt.rawOwned = make(map[syscall.Handle]*windowsOwnedHandle)
		}
		pt.rawOwned[h] = existing
		return existing
	}
	if pt.rawOwned == nil {
		pt.rawOwned = make(map[syscall.Handle]*windowsOwnedHandle)
	}
	if oh, ok := pt.rawOwned[h]; ok && oh != nil && oh.h == h {
		return oh
	}
	oh := newWindowsOwnedHandle(pt, h)
	pt.rawOwned[h] = oh
	return oh
}

func (pt *ProcessTree) setUnresolvedChildLocked(childPID, parentPID int, err error) {
	if pt.unresolvedChildren == nil {
		pt.unresolvedChildren = make(map[int]error)
	}
	if pt.unresolvedChildParent == nil {
		pt.unresolvedChildParent = make(map[int]int)
	}
	pt.unresolvedChildren[childPID] = err
	if parentPID > 0 {
		pt.unresolvedChildParent[childPID] = parentPID
	}
}

func (pt *ProcessTree) clearUnresolvedChildLocked(childPID int) {
	delete(pt.unresolvedChildren, childPID)
	delete(pt.unresolvedChildParent, childPID)
}

func (pt *ProcessTree) hasUnresolvedChildForParentLocked(parentPID int) bool {
	for childPID := range pt.unresolvedChildren {
		p, ok := pt.unresolvedChildParent[childPID]
		if !ok || p == parentPID {
			return true
		}
	}
	return false
}

func (pt *ProcessTree) recordBgCloseErr(err error) {
	if pt == nil || err == nil {
		return
	}
	pt.bgCloseMu.Lock()
	pt.bgCloseErrs = append(pt.bgCloseErrs, err)
	pt.bgCloseMu.Unlock()
}

func (pt *ProcessTree) drainBgCloseErrs() error {
	if pt == nil {
		return nil
	}
	pt.bgCloseMu.Lock()
	errs := pt.bgCloseErrs
	pt.bgCloseErrs = nil
	pt.bgCloseMu.Unlock()
	return errors.Join(errs...)
}

func (pt *ProcessTree) recordBranchGapWithSeqLocked(parentPID int, seq uint64, err error) {
	if pt == nil || err == nil {
		return
	}
	if pt.branchGaps == nil {
		pt.branchGaps = make(map[int]windowsBranchGap)
	}
	if existing, ok := pt.branchGaps[parentPID]; ok && existing.seq > seq {
		return
	}
	pt.branchGaps[parentPID] = windowsBranchGap{seq: seq, err: err}
}

func (pt *ProcessTree) recordBranchGapLocked(parentPID int, err error) {
	if pt == nil || err == nil {
		return
	}
	pt.recordBranchGapWithSeqLocked(parentPID, pt.branchSeq.Add(1), err)
}

func (pt *ProcessTree) recordBranchGapsAllWithSeqLocked(seq uint64, err error) {
	if pt == nil || err == nil {
		return
	}
	if pt.pid > 0 {
		pt.recordBranchGapWithSeqLocked(pt.pid, seq, err)
	}
	for d := range pt.descHandles {
		pt.recordBranchGapWithSeqLocked(d, seq, err)
	}
	for exPID := range pt.exitedParents {
		pt.recordBranchGapWithSeqLocked(exPID, seq, err)
	}
}

func (pt *ProcessTree) recordBranchGapsAllLocked(err error) {
	if pt == nil || err == nil {
		return
	}
	pt.recordBranchGapsAllWithSeqLocked(pt.branchSeq.Add(1), err)
}

func (pt *ProcessTree) promoteTimeoutErrLocked() {
	if pt == nil || pt.job != 0 {
		return
	}
	if tRec := pt.loadTimeoutRec(); tRec != nil {
		pt.recordBranchGapsAllWithSeqLocked(tRec.seq, tRec.err)
	}
	if pt.enumErr != nil {
		seq := pt.enumErrSeq
		if seq == 0 {
			seq = pt.branchSeq.Add(1)
			pt.enumErrSeq = seq
		}
		pt.recordBranchGapsAllWithSeqLocked(seq, pt.enumErr)
	}
}

func (pt *ProcessTree) recordTimeoutErr(err error) uint64 {
	if pt == nil || err == nil {
		return 0
	}
	seq := pt.branchSeq.Add(1)
	rec := &windowsTimeoutRecord{seq: seq, err: err}
	for {
		cur := pt.timeoutErr.Load()
		if cur != nil && cur.seq > seq {
			return seq
		}
		if pt.timeoutErr.CompareAndSwap(cur, rec) {
			return seq
		}
	}
}

func (pt *ProcessTree) loadTimeoutRec() *windowsTimeoutRecord {
	if pt == nil {
		return nil
	}
	return pt.timeoutErr.Load()
}

func (pt *ProcessTree) loadTimeoutErr() error {
	if rec := pt.loadTimeoutRec(); rec != nil {
		return rec.err
	}
	return nil
}

func (pt *ProcessTree) hasUnscannedExitedParentLocked() bool {
	if pt == nil || pt.job != 0 {
		return false
	}
	for _, life := range pt.exitedParents {
		if !life.postExitScanned {
			return true
		}
	}
	return false
}

func (pt *ProcessTree) hasIncompleteTrackingLocked() bool {
	if pt == nil || pt.job != 0 {
		return false
	}
	return pt.unrecoverableRootAttach ||
		pt.attachErr != nil ||
		pt.trackErr != nil ||
		pt.enumErr != nil ||
		len(pt.branchGaps) > 0 ||
		len(pt.unresolvedChildren) > 0 ||
		pt.hasUnscannedExitedParentLocked() ||
		pt.loadTimeoutErr() != nil
}

func (pt *ProcessTree) firstIncompleteErrLocked() error {
	if pt == nil || pt.job != 0 {
		return nil
	}
	if pt.attachErr != nil {
		return pt.attachErr
	}
	if pt.trackErr != nil {
		return pt.trackErr
	}
	if pt.enumErr != nil {
		return pt.enumErr
	}
	for _, g := range pt.branchGaps {
		if g.err != nil {
			return g.err
		}
	}
	for _, err := range pt.unresolvedChildren {
		if err != nil {
			return err
		}
	}
	for exPID, life := range pt.exitedParents {
		if !life.postExitScanned {
			return fmt.Errorf("Windows exited parent pid %d requires post-exit rescan", exPID)
		}
	}
	if tErr := pt.loadTimeoutErr(); tErr != nil {
		return tErr
	}
	if pt.unrecoverableRootAttach {
		return fmt.Errorf("Windows root pid %d was never pinned during attach", pt.pid)
	}
	return nil
}

// RegisterStdioPipes is a no-op on Windows where Job Objects track descendants.
func (*ProcessTree) RegisterStdioPipes(_, _ *os.File) {}

// SnapshotStdioBeforeKill is a no-op on Windows where Job Objects track descendants.
func (*ProcessTree) SnapshotStdioBeforeKill(_, _ *os.File) {}

// PipeHasLiveWriter is a Unix-only kernel poll check; Windows uses Win32 Job Objects.
func PipeHasLiveWriter(*os.File) bool { return false }

// PipeHasLiveReader is a Unix-only kernel poll check; Windows uses Win32 Job Objects.
func PipeHasLiveReader(*os.File) bool { return false }

// MarkDetachedPipeHandoff is a no-op on Windows where Job Objects track descendants.
func (*ProcessTree) MarkDetachedPipeHandoff() {}

// ObserveDetachedStdioHandoff is a no-op on Windows where Job Objects track descendants.
func (*ProcessTree) ObserveDetachedStdioHandoff(_, _ *os.File) {}

// ObserveDetachedStdioHandoffWithKillState is a no-op on Windows.
func (*ProcessTree) ObserveDetachedStdioHandoffWithKillState(_, _ *os.File, _ bool) {}

// HasDetachedPipeHandoff is always false on Windows.
func (*ProcessTree) HasDetachedPipeHandoff() bool { return false }

// IsUnverifiableStdioHandoff is always false on Windows.
func (*ProcessTree) IsUnverifiableStdioHandoff() bool { return false }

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

func isProtectedWindowsPID(pid int) bool {
	if pid <= 0 {
		return true
	}
	if pid == os.Getpid() {
		return true
	}
	if ppid := os.Getppid(); ppid > 0 && pid == ppid {
		return true
	}
	return false
}

// AttachProcessTreeWithOptions attaches a Windows Job Object and opens a pinned
// root process handle with recorded creation time as a PID-reuse-safe fallback.
func AttachProcessTreeWithOptions(cmd *exec.Cmd, _ *SentinelPipe, _ string) *ProcessTree {
	if cmd == nil || cmd.Process == nil || isProtectedWindowsPID(cmd.Process.Pid) {
		return nil
	}
	pt := &ProcessTree{
		pid:                cmd.Process.Pid,
		descHandles:        make(map[int]windowsPinnedProc),
		branchGaps:         make(map[int]windowsBranchGap),
		exitedParents:      make(map[int]windowsParentLifetime),
		unresolvedChildren: make(map[int]error),
	}
	if rh, err := winOpenProcessFn(processQueryLimitedInfo|processSynchronize|processTerminate, false, uint32(cmd.Process.Pid)); err == nil {
		pt.rootHandle = rh
		pt.rootCreateTime, pt.hasRootCT = windowsHandleCreateTime(rh)
		if !pt.hasRootCT {
			// P2-C: Root handle IS pinned; GetProcessTimes can be retried
			// safely on this exact held handle without re-opening bare PID.
			pt.attachErr = fmt.Errorf("GetProcessTimes root pid %d failed during attach", cmd.Process.Pid)
		}
	} else if !errors.Is(err, errInvalidParameter) {
		// P1-B: Initial root OpenProcess failed with a non-EINVAL error.
		// NEVER re-open bare numeric rootPID later (PID reuse hazard!).
		pt.unrecoverableRootAttach = true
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
		_ = winCloseHandleFn(job)
		return pt
	}
	procHandle, err := winOpenProcessFn(processSetQuota|processTerminate, false, uint32(cmd.Process.Pid))
	if err != nil {
		_ = winCloseHandleFn(job)
		return pt
	}
	assigned, _, _ := procAssignProcessToJobObj.Call(uintptr(job), uintptr(procHandle))
	_ = winCloseHandleFn(procHandle)
	if assigned == 0 {
		_ = winCloseHandleFn(job)
		return pt
	}
	pt.job = job
	pt.attachErr = nil
	pt.unrecoverableRootAttach = false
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
	winBgWG.Add(1)
	go func() {
		defer winBgWG.Done()
		pt.handleMu.RLock()
		close(acquired)
	}()
	t := time.NewTimer(rem)
	defer t.Stop()
	select {
	case <-acquired:
		return true
	case <-t.C:
		winBgWG.Add(1)
		go func() {
			defer winBgWG.Done()
			<-acquired
			pt.handleMu.RUnlock()
		}()
		return false
	}
}

// lockHandleExclusiveBounded acquires pt.handleMu.Lock() within deadline so
// stale-handle cleanup cannot block past a bounded caller deadline (P2-D).
func (pt *ProcessTree) lockHandleExclusiveBounded(deadline time.Time) bool {
	if deadline.IsZero() {
		pt.handleMu.Lock()
		return true
	}
	rem := time.Until(deadline)
	if rem <= 0 {
		return false
	}
	acquired := make(chan struct{})
	winBgWG.Add(1)
	go func() {
		defer winBgWG.Done()
		pt.handleMu.Lock()
		close(acquired)
	}()
	t := time.NewTimer(rem)
	defer t.Stop()
	select {
	case <-acquired:
		return true
	case <-t.C:
		winBgWG.Add(1)
		go func() {
			defer winBgWG.Done()
			<-acquired
			pt.handleMu.Unlock()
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
	winBgWG.Add(1)
	go func() {
		defer winBgWG.Done()
		pt.mu.Lock()
		close(acquired)
	}()
	t := time.NewTimer(rem)
	defer t.Stop()
	select {
	case <-acquired:
		return true
	case <-t.C:
		winBgWG.Add(1)
		go func() {
			defer winBgWG.Done()
			<-acquired
			pt.mu.Unlock()
		}()
		return false
	}
}

func takeToolhelpSnapshotRaw(deadline time.Time) (map[int][]int, error) {
	if deadlineExpired(deadline) {
		return nil, context.DeadlineExceeded
	}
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
		if deadlineExpired(deadline) {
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
	if deadlineExpired(deadline) {
		return nil, context.DeadlineExceeded
	}
	return childrenByPPID, nil
}

// takeToolhelpSnapshotBounded captures the Windows PPID->children map via
// CreateToolhelp32Snapshot + Process32First/Next within deadline, treating any
// non-ERROR_NO_MORE_FILES enumeration error as an incomplete snapshot error (P2-E).
func takeToolhelpSnapshotBounded(deadline time.Time) (map[int][]int, error) {
	if deadlineExpired(deadline) {
		return nil, context.DeadlineExceeded
	}
	snapFn := winTakeToolhelpFn
	if deadline.IsZero() {
		return snapFn(deadline)
	}
	type snapRes struct {
		children map[int][]int
		err      error
	}
	ch := make(chan snapRes, 1)
	winBgWG.Add(1)
	go func() {
		defer winBgWG.Done()
		c, e := snapFn(deadline)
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
		if deadlineExpired(deadline) {
			return nil, context.DeadlineExceeded
		}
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
	_ = pt.snapshotDescendantsBounded(time.Now().Add(2 * time.Second))
}

// SnapshotTableDescendantsBounded mirrors the cross-platform ProcessTree interface
// sharing ctx's deadline and propagating snapshot/timeout errors (P2-B).
func (pt *ProcessTree) SnapshotTableDescendantsBounded(ctx context.Context) error {
	if pt == nil || pt.pid <= 0 {
		return nil
	}
	if ctx == nil {
		return pt.snapshotDescendantsBounded(time.Time{})
	}
	if err := ctx.Err(); err != nil {
		pt.recordTimeoutErr(err)
		return err
	}
	var deadline time.Time
	if d, ok := ctx.Deadline(); ok {
		deadline = d
	}
	return pt.snapshotDescendantsBounded(deadline)
}

// SnapshotUnreapedTableDescendants mirrors the cross-platform ProcessTree interface.
func (pt *ProcessTree) SnapshotUnreapedTableDescendants(ctx context.Context) error {
	return pt.SnapshotTableDescendantsBounded(ctx)
}

func windowsChildrenContains(children []int, target int) bool {
	for _, pid := range children {
		if pid == target {
			return true
		}
	}
	return false
}

// P2-1 & P2-2: Locally-captured, deadline-bounded Win32 wrappers with last-user
// refcounted handle ownership across all blocking hook types (snapshot, open,
// query/times/dup, terminate, wait, close) so foreground calls strictly respect
// tight budgets (e.g. 16ms) with zero hook data races, zero premature closes of
// in-use handles, and zero leaked/unclosed handles!

func (pt *ProcessTree) openProcessBounded(access uint32, inherit bool, pid uint32, deadline time.Time) (*windowsOwnedHandle, error) {
	if deadlineExpired(deadline) {
		return nil, context.DeadlineExceeded
	}
	openFn := winOpenProcessFn
	closeFn := winCloseHandleFn
	if deadline.IsZero() {
		h, err := openFn(access, inherit, pid)
		if err != nil {
			return nil, err
		}
		return newWindowsOwnedHandle(pt, h), nil
	}
	type openRes struct {
		h   syscall.Handle
		err error
	}
	ch := make(chan openRes, 1)
	var claimed atomic.Bool
	winBgWG.Add(1)
	if pt != nil {
		pt.bgOpWG.Add(1)
	}
	go func() {
		defer winBgWG.Done()
		if pt != nil {
			defer pt.bgOpWG.Done()
		}
		h, err := openFn(access, inherit, pid)
		if !claimed.CompareAndSwap(false, true) {
			if h != 0 {
				if cErr := closeFn(h); cErr != nil && pt != nil {
					pt.recordBgCloseErr(fmt.Errorf("CloseHandle(0x%x): %w", uintptr(h), cErr))
				}
			}
			return
		}
		ch <- openRes{h: h, err: err}
	}()
	rem := time.Until(deadline)
	if rem <= 0 {
		if !claimed.CompareAndSwap(false, true) {
			r := <-ch
			if r.h != 0 {
				if cErr := closeFn(r.h); cErr != nil && pt != nil {
					pt.recordBgCloseErr(fmt.Errorf("CloseHandle(0x%x): %w", uintptr(r.h), cErr))
				}
			}
		}
		return nil, context.DeadlineExceeded
	}
	t := time.NewTimer(rem)
	defer t.Stop()
	select {
	case r := <-ch:
		if deadlineExpired(deadline) {
			if r.h != 0 {
				if cErr := closeFn(r.h); cErr != nil && pt != nil {
					pt.recordBgCloseErr(fmt.Errorf("CloseHandle(0x%x): %w", uintptr(r.h), cErr))
				}
			}
			return nil, context.DeadlineExceeded
		}
		if r.err != nil {
			return nil, r.err
		}
		return newWindowsOwnedHandle(pt, r.h), nil
	case <-t.C:
		if !claimed.CompareAndSwap(false, true) {
			r := <-ch
			if r.h != 0 {
				if cErr := closeFn(r.h); cErr != nil && pt != nil {
					pt.recordBgCloseErr(fmt.Errorf("CloseHandle(0x%x): %w", uintptr(r.h), cErr))
				}
			}
		}
		return nil, context.DeadlineExceeded
	}
}

func (pt *ProcessTree) dupHandleBounded(src *windowsOwnedHandle, deadline time.Time) (*windowsOwnedHandle, error) {
	if src == nil || src.h == 0 {
		return nil, errors.New("cannot duplicate zero Windows handle")
	}
	if deadlineExpired(deadline) {
		return nil, context.DeadlineExceeded
	}
	dupFn := winDuplicateHandleFn
	closeFn := winCloseHandleFn
	if deadline.IsZero() {
		dh, err := dupFn(src.h)
		if err != nil {
			return nil, err
		}
		return newWindowsOwnedHandle(pt, dh), nil
	}
	if !src.borrow() {
		return nil, errors.New("Windows handle already closed")
	}
	type dupRes struct {
		h   syscall.Handle
		err error
	}
	ch := make(chan dupRes, 1)
	var claimed atomic.Bool
	winBgWG.Add(1)
	if pt != nil {
		pt.bgOpWG.Add(1)
	}
	go func() {
		defer winBgWG.Done()
		if pt != nil {
			defer pt.bgOpWG.Done()
		}
		defer src.releaseAsync()
		dh, err := dupFn(src.h)
		if !claimed.CompareAndSwap(false, true) {
			if dh != 0 {
				if cErr := closeFn(dh); cErr != nil && pt != nil {
					pt.recordBgCloseErr(fmt.Errorf("CloseHandle(0x%x): %w", uintptr(dh), cErr))
				}
			}
			return
		}
		ch <- dupRes{h: dh, err: err}
	}()
	rem := time.Until(deadline)
	if rem <= 0 {
		if !claimed.CompareAndSwap(false, true) {
			r := <-ch
			if r.h != 0 {
				if cErr := closeFn(r.h); cErr != nil && pt != nil {
					pt.recordBgCloseErr(fmt.Errorf("CloseHandle(0x%x): %w", uintptr(r.h), cErr))
				}
			}
		}
		return nil, context.DeadlineExceeded
	}
	t := time.NewTimer(rem)
	defer t.Stop()
	select {
	case r := <-ch:
		if deadlineExpired(deadline) {
			if r.h != 0 {
				if cErr := closeFn(r.h); cErr != nil && pt != nil {
					pt.recordBgCloseErr(fmt.Errorf("CloseHandle(0x%x): %w", uintptr(r.h), cErr))
				}
			}
			return nil, context.DeadlineExceeded
		}
		if r.err != nil {
			return nil, r.err
		}
		return newWindowsOwnedHandle(pt, r.h), nil
	case <-t.C:
		if !claimed.CompareAndSwap(false, true) {
			r := <-ch
			if r.h != 0 {
				if cErr := closeFn(r.h); cErr != nil && pt != nil {
					pt.recordBgCloseErr(fmt.Errorf("CloseHandle(0x%x): %w", uintptr(r.h), cErr))
				}
			}
		}
		return nil, context.DeadlineExceeded
	}
}

func (pt *ProcessTree) handleTimesBounded(oh *windowsOwnedHandle, deadline time.Time) (ct, et syscall.Filetime, hasExit, ok, timedOut bool) {
	if oh == nil || oh.h == 0 {
		return syscall.Filetime{}, syscall.Filetime{}, false, false, false
	}
	if deadlineExpired(deadline) {
		return syscall.Filetime{}, syscall.Filetime{}, false, false, true
	}
	timesFn := winGetProcessTimesFn
	if deadline.IsZero() {
		var kt, ut syscall.Filetime
		if err := timesFn(oh.h, &ct, &et, &kt, &ut); err != nil {
			return syscall.Filetime{}, syscall.Filetime{}, false, false, false
		}
		return ct, et, et.HighDateTime != 0 || et.LowDateTime != 0, true, false
	}
	if !oh.borrow() {
		return syscall.Filetime{}, syscall.Filetime{}, false, false, false
	}
	type timesRes struct {
		ct, et  syscall.Filetime
		hasExit bool
		ok      bool
	}
	ch := make(chan timesRes, 1)
	winBgWG.Add(1)
	if pt != nil {
		pt.bgOpWG.Add(1)
	}
	go func() {
		defer winBgWG.Done()
		if pt != nil {
			defer pt.bgOpWG.Done()
		}
		defer oh.releaseAsync()
		var rct, ret, kt, ut syscall.Filetime
		if err := timesFn(oh.h, &rct, &ret, &kt, &ut); err != nil {
			ch <- timesRes{}
			return
		}
		ch <- timesRes{ct: rct, et: ret, hasExit: ret.HighDateTime != 0 || ret.LowDateTime != 0, ok: true}
	}()
	rem := time.Until(deadline)
	if rem <= 0 {
		return syscall.Filetime{}, syscall.Filetime{}, false, false, true
	}
	t := time.NewTimer(rem)
	defer t.Stop()
	select {
	case r := <-ch:
		if deadlineExpired(deadline) {
			return syscall.Filetime{}, syscall.Filetime{}, false, false, true
		}
		return r.ct, r.et, r.hasExit, r.ok, false
	case <-t.C:
		return syscall.Filetime{}, syscall.Filetime{}, false, false, true
	}
}

func (pt *ProcessTree) handleCreateTimeStatusBounded(oh *windowsOwnedHandle, want syscall.Filetime, hasWant bool, deadline time.Time) (bool, error) {
	if !hasWant {
		return false, errors.New("Windows process creation time was not captured")
	}
	ct, _, _, ok, timedOut := pt.handleTimesBounded(oh, deadline)
	if timedOut {
		return false, context.DeadlineExceeded
	}
	if !ok {
		return false, errors.New("GetProcessTimes failed")
	}
	return ct == want, nil
}

func (pt *ProcessTree) waitForSingleObjBounded(oh *windowsOwnedHandle, ms uint32, deadline time.Time) (uint32, error) {
	if oh == nil || oh.h == 0 {
		return 0, errors.New("cannot wait on zero Windows handle")
	}
	if deadlineExpired(deadline) {
		return 0, context.DeadlineExceeded
	}
	waitFn := winWaitForSingleObjFn
	if deadline.IsZero() {
		return waitFn(oh.h, ms)
	}
	if !oh.borrow() {
		return 0, errors.New("Windows handle already closed")
	}
	type waitRes struct {
		state uint32
		err   error
	}
	ch := make(chan waitRes, 1)
	winBgWG.Add(1)
	if pt != nil {
		pt.bgOpWG.Add(1)
	}
	go func() {
		defer winBgWG.Done()
		if pt != nil {
			defer pt.bgOpWG.Done()
		}
		defer oh.releaseAsync()
		st, err := waitFn(oh.h, ms)
		ch <- waitRes{state: st, err: err}
	}()
	rem := time.Until(deadline)
	if rem <= 0 {
		return 0, context.DeadlineExceeded
	}
	t := time.NewTimer(rem)
	defer t.Stop()
	select {
	case r := <-ch:
		if deadlineExpired(deadline) {
			return 0, context.DeadlineExceeded
		}
		return r.state, r.err
	case <-t.C:
		return 0, context.DeadlineExceeded
	}
}

func (pt *ProcessTree) handleAliveStatusBounded(oh *windowsOwnedHandle, deadline time.Time) (AliveStatus, error) {
	if oh == nil || oh.h == 0 {
		return ProcessDead, nil
	}
	state, err := pt.waitForSingleObjBounded(oh, 0, deadline)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return ProcessUnknown, context.DeadlineExceeded
		}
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

func (pt *ProcessTree) terminateProcessBounded(oh *windowsOwnedHandle, exitCode uint32, deadline time.Time) error {
	if oh == nil || oh.h == 0 {
		return errors.New("cannot terminate zero Windows handle")
	}
	if deadlineExpired(deadline) {
		return context.DeadlineExceeded
	}
	termFn := winTerminateProcessFn
	if deadline.IsZero() {
		return termFn(oh.h, exitCode)
	}
	if !oh.borrow() {
		return errors.New("Windows handle already closed")
	}
	ch := make(chan error, 1)
	winBgWG.Add(1)
	if pt != nil {
		pt.bgOpWG.Add(1)
	}
	go func() {
		defer winBgWG.Done()
		if pt != nil {
			defer pt.bgOpWG.Done()
		}
		defer oh.releaseAsync()
		ch <- termFn(oh.h, exitCode)
	}()
	rem := time.Until(deadline)
	if rem <= 0 {
		return context.DeadlineExceeded
	}
	t := time.NewTimer(rem)
	defer t.Stop()
	select {
	case err := <-ch:
		if deadlineExpired(deadline) {
			return context.DeadlineExceeded
		}
		return err
	case <-t.C:
		return context.DeadlineExceeded
	}
}

func (pt *ProcessTree) queryJobAliveBounded(job *windowsOwnedHandle, deadline time.Time) (AliveStatus, error) {
	if job == nil || job.h == 0 {
		return ProcessDead, nil
	}
	if deadlineExpired(deadline) {
		return ProcessUnknown, context.DeadlineExceeded
	}
	queryFn := winQueryJobAliveFn
	if deadline.IsZero() {
		return queryFn(job.h)
	}
	if !job.borrow() {
		return ProcessUnknown, errors.New("Windows job handle already closed")
	}
	type qRes struct {
		st  AliveStatus
		err error
	}
	ch := make(chan qRes, 1)
	winBgWG.Add(1)
	if pt != nil {
		pt.bgOpWG.Add(1)
	}
	go func() {
		defer winBgWG.Done()
		if pt != nil {
			defer pt.bgOpWG.Done()
		}
		defer job.releaseAsync()
		st, err := queryFn(job.h)
		ch <- qRes{st: st, err: err}
	}()
	rem := time.Until(deadline)
	if rem <= 0 {
		return ProcessUnknown, context.DeadlineExceeded
	}
	t := time.NewTimer(rem)
	defer t.Stop()
	select {
	case r := <-ch:
		if deadlineExpired(deadline) {
			return ProcessUnknown, context.DeadlineExceeded
		}
		return r.st, r.err
	case <-t.C:
		return ProcessUnknown, context.DeadlineExceeded
	}
}

func (pt *ProcessTree) terminateJobObjectBounded(job *windowsOwnedHandle, exitCode uint32, deadline time.Time) (bool, error) {
	if job == nil || job.h == 0 {
		return false, errors.New("cannot terminate zero Windows job handle")
	}
	if deadlineExpired(deadline) {
		return false, context.DeadlineExceeded
	}
	termFn := winTerminateJobObjFn
	if deadline.IsZero() {
		return termFn(job.h, exitCode)
	}
	if !job.borrow() {
		return false, errors.New("Windows job handle already closed")
	}
	type tRes struct {
		ok  bool
		err error
	}
	ch := make(chan tRes, 1)
	winBgWG.Add(1)
	if pt != nil {
		pt.bgOpWG.Add(1)
	}
	go func() {
		defer winBgWG.Done()
		if pt != nil {
			defer pt.bgOpWG.Done()
		}
		defer job.releaseAsync()
		ok, err := termFn(job.h, exitCode)
		ch <- tRes{ok: ok, err: err}
	}()
	rem := time.Until(deadline)
	if rem <= 0 {
		return false, context.DeadlineExceeded
	}
	t := time.NewTimer(rem)
	defer t.Stop()
	select {
	case r := <-ch:
		if deadlineExpired(deadline) {
			return false, context.DeadlineExceeded
		}
		return r.ok, r.err
	case <-t.C:
		return false, context.DeadlineExceeded
	}
}

func (pt *ProcessTree) closeHandlesBounded(handles []syscall.Handle, deadline time.Time) error {
	return closeWindowsHandlesBoundedWithNotify(handles, deadline, pt)
}

func (pt *ProcessTree) snapshotDescendantsBounded(deadline time.Time) error {
	if pt == nil || pt.pid <= 0 {
		return nil
	}
	if deadlineExpired(deadline) {
		pt.recordTimeoutErr(context.DeadlineExceeded)
		return context.DeadlineExceeded
	}
	if !pt.rlockHandleBounded(deadline) {
		pt.recordTimeoutErr(context.DeadlineExceeded)
		return context.DeadlineExceeded
	}

	var (
		staleHandles []*windowsOwnedHandle
		firstErr     error
	)

	// P1-4: Hold handleMu.RLock inside a dedicated scoped closure with defer so
	// loop exhaustion, timeout, continue, break, and early returns ALWAYS release
	// handleMu.RUnlock() exactly once!
	func() {
		defer pt.handleMu.RUnlock()

		// P1-3: Loop so that whenever ANY tracked parent transitions from alive ->
		// dead during a pass (not yet in exitedBeforeSnap), we ALWAYS run a
		// mandatory post-exit full Toolhelp rescan started STRICTLY AFTER that
		// parent exited before declaring Dead / confirmed=true!
		const maxPasses = 16
		completed := false
		for pass := 0; pass < maxPasses; pass++ {
			var (
				stopEarly        bool
				rootPID          int
				exitedBeforeSnap map[int]bool
			)
			if !pt.lockMuBounded(deadline) {
				pt.recordTimeoutErr(context.DeadlineExceeded)
				if firstErr == nil {
					firstErr = context.DeadlineExceeded
				}
				return
			}
			func() {
				defer pt.mu.Unlock()
				if pt.closed || pt.job != 0 {
					stopEarly = true
					return
				}
				rootPID = pt.pid
				exitedBeforeSnap = make(map[int]bool, len(pt.exitedParents))
				for exPID, life := range pt.exitedParents {
					if life.hasCT && life.hasExitTime {
						exitedBeforeSnap[exPID] = true
					}
				}
			}()
			if stopEarly {
				return
			}

			// P1-3: Allocate a strictly monotonic scanStartSeq BEFORE starting the
			// Toolhelp snapshot so an earlier successful scan arriving late can NEVER
			// clear a branch gap recorded by a newer failed scan (gapSeq >= scanStartSeq)!
			scanStartSeq := pt.branchSeq.Add(1)

			childrenByPPID, snapErr := takeToolhelpSnapshotBounded(deadline)
			if snapErr != nil {
				errSeq := pt.recordTimeoutErr(snapErr)
				if pt.lockMuBounded(deadline) {
					func() {
						defer pt.mu.Unlock()
						if !pt.closed && pt.job == 0 {
							if errSeq >= pt.enumErrSeq {
								pt.enumErr = snapErr
								pt.enumErrSeq = errSeq
							}
							pt.recordBranchGapsAllWithSeqLocked(errSeq, snapErr)
						}
					}()
				}
				if firstErr == nil {
					firstErr = snapErr
				}
				return
			}

			if !pt.lockMuBounded(deadline) {
				pt.recordTimeoutErr(context.DeadlineExceeded)
				if firstErr == nil {
					firstErr = context.DeadlineExceeded
				}
				return
			}

			needPostExitPass := false
			aborted := false
			func() {
				defer pt.mu.Unlock()
				if pt.closed || pt.descHandles == nil {
					aborted = true
					return
				}
				if pt.unresolvedChildren == nil {
					pt.unresolvedChildren = make(map[int]error)
				}
				if pt.unresolvedChildParent == nil {
					pt.unresolvedChildParent = make(map[int]int)
				}
				if pt.branchGaps == nil {
					pt.branchGaps = make(map[int]windowsBranchGap)
				}
				if pt.exitedParents == nil {
					pt.exitedParents = make(map[int]windowsParentLifetime)
				}
				pt.promoteTimeoutErrLocked()

				rootOwned := pt.ownedForRawLocked(pt.rootHandle, nil)
				if rootOwned != nil && !pt.hasRootCT && !deadlineExpired(deadline) {
					if ct, _, _, hasCT, timedOut := pt.handleTimesBounded(rootOwned, deadline); !timedOut && hasCT {
						pt.rootCreateTime = ct
						pt.hasRootCT = true
						if !pt.unrecoverableRootAttach {
							pt.attachErr = nil
						}
					}
				}

				if pt.attachErr != nil && firstErr == nil {
					firstErr = pt.attachErr
				}
				hadOpenOrCTErr := pt.attachErr != nil || pt.unrecoverableRootAttach
				budgetExpired := deadlineExpired(deadline)
				if budgetExpired && firstErr == nil {
					firstErr = context.DeadlineExceeded
				}

				queue := make([]int, 0, 1+len(pt.descHandles)+len(pt.exitedParents))
				queuedParent := make(map[int]struct{}, 1+len(pt.descHandles)+len(pt.exitedParents))
				checkedCand := make(map[int]struct{}, 1+len(pt.descHandles))
				aliveParents := make(map[int]bool, 1+len(pt.descHandles))
				parentHandle := make(map[int]*windowsOwnedHandle, 1+len(pt.descHandles))
				parentCT := make(map[int]syscall.Filetime, 1+len(pt.descHandles)+len(pt.exitedParents))
				parentExit := make(map[int]syscall.Filetime, len(pt.exitedParents))
				coveredParents := make(map[int]bool, 1+len(pt.descHandles)+len(pt.exitedParents))

				enqueueParent := func(pid int) {
					if _, ok := queuedParent[pid]; !ok {
						queuedParent[pid] = struct{}{}
						queue = append(queue, pid)
					}
				}
				recordExitedParent := func(pid int, ct, et syscall.Filetime) {
					prev, hadPrev := pt.exitedParents[pid]
					pt.exitedParents[pid] = windowsParentLifetime{
						createTime:      ct,
						hasCT:           true,
						exitTime:        et,
						hasExitTime:     true,
						postExitScanned: hadPrev && prev.postExitScanned && prev.createTime == ct && prev.exitTime == et,
					}
				}

				if rootOwned != nil && !budgetExpired {
					st, stErr := pt.handleAliveStatusBounded(rootOwned, deadline)
					if errors.Is(stErr, context.DeadlineExceeded) || deadlineExpired(deadline) {
						budgetExpired = true
						if firstErr == nil {
							firstErr = context.DeadlineExceeded
						}
					} else if stErr != nil {
						hadOpenOrCTErr = true
						if firstErr == nil {
							firstErr = stErr
						}
					} else if !pt.hasRootCT {
						hadOpenOrCTErr = true
						ctErr := errors.New("Windows process creation time was not captured")
						if firstErr == nil {
							firstErr = ctErr
						}
					} else {
						ct, et, hasExit, ok, timedOut := pt.handleTimesBounded(rootOwned, deadline)
						if timedOut || deadlineExpired(deadline) {
							budgetExpired = true
							if firstErr == nil {
								firstErr = context.DeadlineExceeded
							}
						} else if !ok {
							hadOpenOrCTErr = true
							ctErr := errors.New("GetProcessTimes root failed")
							pt.recordBranchGapLocked(rootPID, ctErr)
							if firstErr == nil {
								firstErr = ctErr
							}
						} else if ct == pt.rootCreateTime {
							if st == ProcessAlive {
								aliveParents[rootPID] = true
								parentHandle[rootPID] = rootOwned
								parentCT[rootPID] = pt.rootCreateTime
								checkedCand[rootPID] = struct{}{}
								enqueueParent(rootPID)
							} else if st == ProcessDead {
								if hasExit {
									recordExitedParent(rootPID, pt.rootCreateTime, et)
									parentCT[rootPID] = pt.rootCreateTime
									parentExit[rootPID] = et
									enqueueParent(rootPID)
								} else {
									hadOpenOrCTErr = true
									exitErr := fmt.Errorf("GetProcessTimes exited root pid %d missing exit time", rootPID)
									pt.recordBranchGapLocked(rootPID, exitErr)
									if firstErr == nil {
										firstErr = exitErr
									}
								}
							}
						}
					}
				}

				for d, p := range pt.descHandles {
					if budgetExpired || deadlineExpired(deadline) {
						budgetExpired = true
						if firstErr == nil {
							firstErr = context.DeadlineExceeded
						}
						break
					}
					pOwned := pt.ownedForRawLocked(p.handle, p.owned)
					if p.owned != pOwned {
						p.owned = pOwned
						pt.descHandles[d] = p
					}
					if !p.hasCT {
						ct, _, _, hasCT, timedOut := pt.handleTimesBounded(pOwned, deadline)
						if timedOut || deadlineExpired(deadline) {
							budgetExpired = true
							if firstErr == nil {
								firstErr = context.DeadlineExceeded
							}
							break
						}
						if hasCT {
							p.createTime = ct
							p.hasCT = true
							pt.descHandles[d] = p
							pt.descVersion++
							pt.clearUnresolvedChildLocked(d)
						}
					}
					st, stErr := pt.handleAliveStatusBounded(pOwned, deadline)
					if errors.Is(stErr, context.DeadlineExceeded) || deadlineExpired(deadline) {
						budgetExpired = true
						if firstErr == nil {
							firstErr = context.DeadlineExceeded
						}
						break
					}
					if stErr != nil {
						hadOpenOrCTErr = true
						if firstErr == nil {
							firstErr = stErr
						}
					}
					if !p.hasCT {
						hadOpenOrCTErr = true
						ctErr := fmt.Errorf("Windows descendant pid %d creation time was not captured", d)
						pt.recordBranchGapLocked(d, ctErr)
						if firstErr == nil {
							firstErr = ctErr
						}
						continue
					}
					ct, et, hasExit, ok, timedOut := pt.handleTimesBounded(pOwned, deadline)
					if timedOut || deadlineExpired(deadline) {
						budgetExpired = true
						if firstErr == nil {
							firstErr = context.DeadlineExceeded
						}
						break
					}
					if !ok {
						hadOpenOrCTErr = true
						ctErr := fmt.Errorf("GetProcessTimes descendant pid %d failed", d)
						pt.recordBranchGapLocked(d, ctErr)
						if firstErr == nil {
							firstErr = ctErr
						}
						continue
					}
					matches := ct == p.createTime
					if st == ProcessAlive && matches {
						aliveParents[d] = true
						parentHandle[d] = pOwned
						parentCT[d] = p.createTime
						checkedCand[d] = struct{}{}
						enqueueParent(d)
					} else if st == ProcessDead && matches {
						if hasExit {
							recordExitedParent(d, p.createTime, et)
							parentCT[d] = p.createTime
							parentExit[d] = et
							enqueueParent(d)
						} else {
							hadOpenOrCTErr = true
							exitErr := fmt.Errorf("GetProcessTimes exited descendant pid %d missing exit time", d)
							pt.recordBranchGapLocked(d, exitErr)
							if firstErr == nil {
								firstErr = exitErr
							}
						}
						delete(pt.rawOwned, p.handle)
						staleHandles = append(staleHandles, pOwned)
						delete(pt.descHandles, d)
					} else if !matches {
						delete(pt.rawOwned, p.handle)
						staleHandles = append(staleHandles, pOwned)
						delete(pt.descHandles, d)
					}
				}

				if !budgetExpired {
					for exPID, life := range pt.exitedParents {
						if _, alreadyQueued := queuedParent[exPID]; alreadyQueued {
							continue
						}
						if !life.hasCT || !life.hasExitTime {
							hadOpenOrCTErr = true
							missErr := fmt.Errorf("exited parent pid %d missing lifetime bounds", exPID)
							pt.recordBranchGapLocked(exPID, missErr)
							if firstErr == nil {
								firstErr = missErr
							}
							continue
						}
						parentCT[exPID] = life.createTime
						parentExit[exPID] = life.exitTime
						enqueueParent(exPID)
					}
				}

				for len(queue) > 0 && !budgetExpired {
					if deadlineExpired(deadline) {
						budgetExpired = true
						if firstErr == nil {
							firstErr = context.DeadlineExceeded
						}
						break
					}
					cur := queue[0]
					queue = queue[1:]
					pCT, hasPCT := parentCT[cur]
					pET, hasPET := parentExit[cur]
					branchClean := hasPCT
					for _, child := range childrenByPPID[cur] {
						if deadlineExpired(deadline) {
							budgetExpired = true
							branchClean = false
							if firstErr == nil {
								firstErr = context.DeadlineExceeded
							}
							break
						}
						if isProtectedWindowsPID(child) {
							continue
						}
						if _, seen := checkedCand[child]; seen {
							continue
						}
						checkedCand[child] = struct{}{}
						if existing, already := pt.descHandles[child]; already {
							if existing.hasCT {
								parentCT[child] = existing.createTime
								parentHandle[child] = pt.ownedForRawLocked(existing.handle, existing.owned)
								enqueueParent(child)
							}
							continue
						}
						candH, openErr := pt.openProcessBounded(processQueryLimitedInfo|processSynchronize|processTerminate, false, uint32(child), deadline)
						if openErr != nil {
							if errors.Is(openErr, context.DeadlineExceeded) || deadlineExpired(deadline) {
								budgetExpired = true
								branchClean = false
								if firstErr == nil {
									firstErr = context.DeadlineExceeded
								}
								break
							}
							if errors.Is(openErr, errInvalidParameter) {
								// P1-3 (first-mid-exit): Intermediate parent exited BEFORE its
								// first OpenProcess! NEVER silently skip its subtree — inspect
								// childrenByPPID[child] AND (if empty) a post-exit snapshot for
								// live/unverified grandchildren created >= parentCT (read-only,
								// 0 blind kills!) and record an explicit unresolved subtree gap!
								midTable := childrenByPPID
								if len(midTable[child]) == 0 {
									postMid, postErr := takeToolhelpSnapshotBounded(deadline)
									if postErr != nil || deadlineExpired(deadline) {
										branchClean = false
										hadOpenOrCTErr = true
										mErr := postErr
										if mErr == nil {
											mErr = context.DeadlineExceeded
										}
										pt.setUnresolvedChildLocked(child, cur, mErr)
										pt.recordBranchGapLocked(cur, mErr)
										if pt.trackErr == nil {
											pt.trackErr = mErr
										}
										if firstErr == nil {
											firstErr = mErr
										}
										if deadlineExpired(deadline) || errors.Is(mErr, context.DeadlineExceeded) {
											budgetExpired = true
											break
										}
										continue
									}
									midTable = postMid
								}
								// BFS read-only check of any descendants under exited mid PID `child`.
								subQ := append([]int(nil), midTable[child]...)
								subSeen := map[int]bool{child: true}
								midUnresolved := false
								for len(subQ) > 0 && !midUnresolved && !budgetExpired {
									gc := subQ[0]
									subQ = subQ[1:]
									if isProtectedWindowsPID(gc) || subSeen[gc] {
										continue
									}
									subSeen[gc] = true
									for _, ggc := range midTable[gc] {
										if !subSeen[ggc] {
											subQ = append(subQ, ggc)
										}
									}
									if _, alreadyPinned := pt.descHandles[gc]; alreadyPinned {
										continue
									}
									gh, gErr := pt.openProcessBounded(processQueryLimitedInfo|processSynchronize, false, uint32(gc), deadline)
									if gErr != nil {
										if errors.Is(gErr, context.DeadlineExceeded) || deadlineExpired(deadline) {
											budgetExpired = true
											midUnresolved = true
											break
										}
										if !errors.Is(gErr, errInvalidParameter) {
											midUnresolved = true
										}
										continue
									}
									// NEVER terminate or add to descHandles — strictly read-only probe!
									// P2-1: Owned refcounted handle so if GetProcessTimes/WaitForSingleObject
									// times out, closeStale NEVER closes gh while async syscall is active!
									staleHandles = append(staleHandles, gh)
									gcCT, _, _, hasGCCT, gTimedOut := pt.handleTimesBounded(gh, deadline)
									if gTimedOut || deadlineExpired(deadline) {
										budgetExpired = true
										midUnresolved = true
										break
									}
									gcSt, gcStErr := pt.handleAliveStatusBounded(gh, deadline)
									if errors.Is(gcStErr, context.DeadlineExceeded) || deadlineExpired(deadline) {
										budgetExpired = true
										midUnresolved = true
										break
									}
									if gcStErr != nil || gcSt != ProcessDead {
										if !hasGCCT || !hasPCT || windowsFiletimeToUint64(gcCT) >= windowsFiletimeToUint64(pCT) {
											midUnresolved = true
										}
									}
								}
								if midUnresolved {
									branchClean = false
									hadOpenOrCTErr = true
									midErr := fmt.Errorf("Windows intermediate parent pid %d exited before first OpenProcess (error 87) leaving unverified subtree", child)
									if budgetExpired {
										midErr = context.DeadlineExceeded
									}
									pt.setUnresolvedChildLocked(child, cur, midErr)
									pt.recordBranchGapLocked(cur, midErr)
									if pt.trackErr == nil {
										pt.trackErr = midErr
									}
									if firstErr == nil {
										firstErr = midErr
									}
								}
								continue
							}
							branchClean = false
							hadOpenOrCTErr = true
							trackErr := fmt.Errorf("OpenProcess descendant pid %d failed: %w", child, openErr)
							pt.setUnresolvedChildLocked(child, cur, trackErr)
							pt.recordBranchGapLocked(cur, trackErr)
							if pt.trackErr == nil {
								pt.trackErr = trackErr
							}
							if firstErr == nil {
								firstErr = trackErr
							}
							continue
						}
						candCT, candET, candHasExit, hasCandCT, timedOut := pt.handleTimesBounded(candH, deadline)
						if timedOut || deadlineExpired(deadline) {
							staleHandles = append(staleHandles, candH)
							budgetExpired = true
							branchClean = false
							if firstErr == nil {
								firstErr = context.DeadlineExceeded
							}
							break
						}
						if !hasCandCT || !hasPCT {
							staleHandles = append(staleHandles, candH)
							branchClean = false
							hadOpenOrCTErr = true
							ctFail := fmt.Errorf("GetProcessTimes descendant pid %d failed", child)
							pt.setUnresolvedChildLocked(child, cur, ctFail)
							pt.recordBranchGapLocked(cur, ctFail)
							if pt.trackErr == nil {
								pt.trackErr = ctFail
							}
							if firstErr == nil {
								firstErr = ctFail
							}
							continue
						}
						if windowsFiletimeToUint64(candCT) < windowsFiletimeToUint64(pCT) {
							staleHandles = append(staleHandles, candH)
							continue
						}
						if hasPET && windowsFiletimeToUint64(candCT) > windowsFiletimeToUint64(pET) {
							staleHandles = append(staleHandles, candH)
							continue
						}

						if !hasPET {
							if pH := parentHandle[cur]; pH != nil {
								pSt, pStErr := pt.handleAliveStatusBounded(pH, deadline)
								if errors.Is(pStErr, context.DeadlineExceeded) || deadlineExpired(deadline) {
									staleHandles = append(staleHandles, candH)
									budgetExpired = true
									branchClean = false
									if firstErr == nil {
										firstErr = context.DeadlineExceeded
									}
									break
								}
								if pStErr != nil || pSt == ProcessUnknown {
									staleHandles = append(staleHandles, candH)
									branchClean = false
									hadOpenOrCTErr = true
									pErr := pStErr
									if pErr == nil {
										pErr = fmt.Errorf("parent pid %d liveness indeterminate during child verification", cur)
									}
									pt.setUnresolvedChildLocked(child, cur, pErr)
									pt.recordBranchGapLocked(cur, pErr)
									if pt.trackErr == nil {
										pt.trackErr = pErr
									}
									if firstErr == nil {
										firstErr = pErr
									}
									continue
								}
								if pSt == ProcessDead {
									_, curET, curHasExit, curOK, curTimedOut := pt.handleTimesBounded(pH, deadline)
									if curTimedOut || deadlineExpired(deadline) {
										staleHandles = append(staleHandles, candH)
										budgetExpired = true
										branchClean = false
										if firstErr == nil {
											firstErr = context.DeadlineExceeded
										}
										break
									}
									if !curOK || !curHasExit {
										staleHandles = append(staleHandles, candH)
										branchClean = false
										hadOpenOrCTErr = true
										exitErr := fmt.Errorf("GetProcessTimes parent pid %d missing exit time during child verification", cur)
										pt.setUnresolvedChildLocked(child, cur, exitErr)
										pt.recordBranchGapLocked(cur, exitErr)
										if pt.trackErr == nil {
											pt.trackErr = exitErr
										}
										if firstErr == nil {
											firstErr = exitErr
										}
										continue
									}
									pET = curET
									hasPET = true
									parentExit[cur] = curET
									recordExitedParent(cur, pCT, curET)
									if windowsFiletimeToUint64(candCT) > windowsFiletimeToUint64(pET) {
										staleHandles = append(staleHandles, candH)
										continue
									}
								}
							}
						}

						verifyByPPID, verifyErr := takeToolhelpSnapshotBounded(deadline)
						if verifyErr != nil || deadlineExpired(deadline) {
							staleHandles = append(staleHandles, candH)
							branchClean = false
							hadOpenOrCTErr = true
							vErr := verifyErr
							if vErr == nil {
								vErr = context.DeadlineExceeded
							}
							pt.setUnresolvedChildLocked(child, cur, vErr)
							pt.recordBranchGapLocked(cur, vErr)
							if pt.trackErr == nil {
								pt.trackErr = vErr
							}
							if firstErr == nil {
								firstErr = vErr
							}
							if deadlineExpired(deadline) || errors.Is(vErr, context.DeadlineExceeded) {
								budgetExpired = true
								break
							}
							continue
						}
						if !windowsChildrenContains(verifyByPPID[cur], child) {
							staleHandles = append(staleHandles, candH)
							branchClean = false
							hadOpenOrCTErr = true
							ppidErr := fmt.Errorf("post-open PPID verification failed for candidate pid %d (expected parent %d)", child, cur)
							pt.setUnresolvedChildLocked(child, cur, ppidErr)
							pt.recordBranchGapLocked(cur, ppidErr)
							if pt.trackErr == nil {
								pt.trackErr = ppidErr
							}
							if firstErr == nil {
								firstErr = ppidErr
							}
							continue
						}

						pt.ownedForRawLocked(candH.h, candH)
						pt.descHandles[child] = windowsPinnedProc{handle: candH.h, owned: candH, createTime: candCT, hasCT: true}
						pt.descVersion++
						pt.clearUnresolvedChildLocked(child)
						parentCT[child] = candCT
						parentHandle[child] = candH
						if candHasExit {
							parentExit[child] = candET
							recordExitedParent(child, candCT, candET)
						} else {
							aliveParents[child] = true
						}
						enqueueParent(child)
					}
					if aliveParents[cur] && branchClean && !budgetExpired && !deadlineExpired(deadline) {
						coveredParents[cur] = true
					}
					// P1-3 & P2-2: Mark exited parent's post-exit rescan satisfied
					// ONLY when cur was ALREADY confirmed dead BEFORE this snapshot
					// started AND its branch was scanned cleanly without errors or
					// budget expiry! Clear its branch gap ONLY if no unresolved child
					// remains for cur (so a transient denial that was later opened,
					// tracked, and exited recovers cleanly to Dead!).
					if exitedBeforeSnap[cur] && branchClean && !budgetExpired && !deadlineExpired(deadline) {
						if life, ok := pt.exitedParents[cur]; ok {
							life.postExitScanned = true
							pt.exitedParents[cur] = life
						}
						if !pt.hasUnresolvedChildForParentLocked(cur) {
							coveredParents[cur] = true
						}
					}
				}

				// P1-3 & P1-4: Trigger a follow-up post-exit full Toolhelp rescan
				// ONLY for parents that NEWLY transitioned to dead during THIS pass
				// (!exitedBeforeSnap[exPID]); an already-exited parent whose post-exit
				// scan hit a candidate OpenProcess denial stays marked unscanned/gap
				// without burning 16 tight retry passes!
				if !budgetExpired && !deadlineExpired(deadline) {
					for exPID, life := range pt.exitedParents {
						if !exitedBeforeSnap[exPID] && life.hasCT && life.hasExitTime && !life.postExitScanned {
							needPostExitPass = true
							break
						}
					}
				}
				if needPostExitPass {
					return
				}

				if budgetExpired || deadlineExpired(deadline) {
					budgetExpired = true
					errSeq := pt.recordTimeoutErr(context.DeadlineExceeded)
					if errSeq >= pt.enumErrSeq {
						pt.enumErr = context.DeadlineExceeded
						pt.enumErrSeq = errSeq
					}
					pt.recordBranchGapsAllWithSeqLocked(errSeq, context.DeadlineExceeded)
					if firstErr == nil {
						firstErr = context.DeadlineExceeded
					}
				} else {
					for coveredPID := range coveredParents {
						if gap, exists := pt.branchGaps[coveredPID]; exists && scanStartSeq > gap.seq {
							delete(pt.branchGaps, coveredPID)
						}
					}
					if len(pt.branchGaps) == 0 && len(pt.unresolvedChildren) == 0 && !pt.hasUnscannedExitedParentLocked() {
						if scanStartSeq > pt.enumErrSeq {
							pt.enumErr = nil
							pt.enumErrSeq = 0
						}
						if tRec := pt.loadTimeoutRec(); tRec != nil && scanStartSeq > tRec.seq {
							pt.timeoutErr.CompareAndSwap(tRec, nil)
						}
						if !hadOpenOrCTErr && pt.enumErr == nil && pt.loadTimeoutRec() == nil {
							pt.trackErr = nil
						}
					} else if firstErr == nil {
						firstErr = pt.firstIncompleteErrLocked()
					}
				}
				completed = true
			}()
			if aborted || completed {
				return
			}
			if !needPostExitPass {
				return
			}
		}

		// P1-4: All 16 passes exhausted — record explicit error & gaps while defer
		// guarantees handleMu.RUnlock() ALWAYS runs!
		exhaustErr := errors.New("Windows descendant snapshot exceeded maximum post-exit rescan passes")
		if pt.lockMuBounded(deadline) {
			func() {
				defer pt.mu.Unlock()
				if !pt.closed && pt.job == 0 {
					pt.recordBranchGapsAllLocked(exhaustErr)
					if pt.trackErr == nil {
						pt.trackErr = exhaustErr
					}
				}
			}()
		}
		if firstErr == nil {
			firstErr = exhaustErr
		}
	}()

	if len(staleHandles) > 0 {
		if closeErr := pt.releaseOwnedHandlesBounded(staleHandles, deadline); closeErr != nil {
			pt.recordTimeoutErr(closeErr)
			if firstErr == nil {
				firstErr = closeErr
			}
		}
	}

	if deadlineExpired(deadline) {
		pt.recordTimeoutErr(context.DeadlineExceeded)
		if firstErr == nil {
			firstErr = context.DeadlineExceeded
		}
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
		closed    bool
	)
	func() {
		pt.handleMu.RLock()
		defer pt.handleMu.RUnlock()
		pt.mu.Lock()
		defer pt.mu.Unlock()
		if pt.closed {
			closed = true
			return
		}
		if pt.rootHandle != 0 {
			dupRH, dupErr = dupWindowsHandle(pt.rootHandle)
			rootCT = pt.rootCreateTime
			hasRootCT = pt.hasRootCT
		}
	}()
	if closed {
		return false, nil
	}

	if dupRH == 0 {
		return false, dupErr
	}
	defer winCloseHandleFn(dupRH)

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
	err := winTerminateProcessFn(dupRH, exitCode)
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

func dupWindowsHandleRaw(h syscall.Handle) (syscall.Handle, error) {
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

func dupWindowsHandle(h syscall.Handle) (syscall.Handle, error) {
	return winDuplicateHandleFn(h)
}

func (pt *ProcessTree) waitHandleDeadUntil(oh *windowsOwnedHandle, deadline time.Time) (AliveStatus, error) {
	if oh == nil || oh.h == 0 {
		return ProcessDead, nil
	}
	if deadlineExpired(deadline) {
		return ProcessUnknown, context.DeadlineExceeded
	}
	if st, err := pt.handleAliveStatusBounded(oh, deadline); st != ProcessAlive {
		if deadlineExpired(deadline) {
			return ProcessUnknown, context.DeadlineExceeded
		}
		return st, err
	}
	if deadline.IsZero() {
		deadline = time.Now().Add(200 * time.Millisecond)
	}
	rem := time.Until(deadline)
	if rem <= 0 {
		return ProcessUnknown, context.DeadlineExceeded
	}
	ms := uint32(rem / time.Millisecond)
	if ms == 0 {
		ms = 1
	}
	state, err := pt.waitForSingleObjBounded(oh, ms, deadline)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return ProcessUnknown, context.DeadlineExceeded
		}
		return ProcessUnknown, fmt.Errorf("WaitForSingleObject failed: %w", err)
	}
	switch state {
	case syscall.WAIT_OBJECT_0:
		if deadlineExpired(deadline) {
			return ProcessUnknown, context.DeadlineExceeded
		}
		return ProcessDead, nil
	case waitTimeout:
		return ProcessAlive, context.DeadlineExceeded
	default:
		return ProcessUnknown, fmt.Errorf("WaitForSingleObject returned unexpected state 0x%x", state)
	}
}

func queryJobAliveRaw(job syscall.Handle) (AliveStatus, error) {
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

func queryJobAlive(job syscall.Handle) (AliveStatus, error) {
	return winQueryJobAliveFn(job)
}

func terminateJobObjectRaw(job syscall.Handle, exitCode uint32) (bool, error) {
	ok, _, callErr := procTerminateJobObject.Call(uintptr(job), uintptr(exitCode))
	if ok != 0 {
		return true, nil
	}
	if callErr == nil {
		callErr = errors.New("TerminateJobObject failed")
	}
	return false, callErr
}

func (pt *ProcessTree) waitJobDeadUntil(job *windowsOwnedHandle, deadline time.Time) (AliveStatus, error) {
	if job == nil || job.h == 0 {
		return ProcessDead, nil
	}
	if deadlineExpired(deadline) {
		return ProcessUnknown, context.DeadlineExceeded
	}
	if st, err := pt.queryJobAliveBounded(job, deadline); st == ProcessDead {
		if deadlineExpired(deadline) {
			return ProcessUnknown, context.DeadlineExceeded
		}
		return ProcessDead, nil
	} else if st == ProcessUnknown {
		return ProcessUnknown, err
	}
	if deadline.IsZero() {
		deadline = time.Now().Add(200 * time.Millisecond)
	}
	for time.Now().Before(deadline) {
		st, err := pt.queryJobAliveBounded(job, deadline)
		if st == ProcessDead {
			if deadlineExpired(deadline) {
				return ProcessUnknown, context.DeadlineExceeded
			}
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
	if deadlineExpired(deadline) {
		return ProcessUnknown, context.DeadlineExceeded
	}
	st, err := pt.queryJobAliveBounded(job, deadline)
	if err != nil {
		return st, err
	}
	if deadlineExpired(deadline) {
		return ProcessUnknown, context.DeadlineExceeded
	}
	if st == ProcessAlive {
		return ProcessAlive, context.DeadlineExceeded
	}
	return st, nil
}

// KillGroupFastBounded terminates the Win32 Job Object or verified pinned root
// handle using exitCode within a shared absolute deadline using owned duplicated
// handles so Close() can never race CloseHandle (P1-5, P2-4, P2-5, P2-06, P2-E, P2-D).
func (pt *ProcessTree) KillGroupFastBounded(exitCode uint32, timeout time.Duration) (terminated bool, retErr error) {
	if pt == nil {
		return false, nil
	}
	var deadline time.Time
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
	}
	if deadlineExpired(deadline) {
		return false, context.DeadlineExceeded
	}
	var (
		dupJob    *windowsOwnedHandle
		dupRH     *windowsOwnedHandle
		rootCT    syscall.Filetime
		hasRootCT bool
		hadJob    bool
		dupErr    error
		closed    bool
	)
	if !pt.rlockHandleBounded(deadline) {
		return false, context.DeadlineExceeded
	}
	lockOK := func() bool {
		defer pt.handleMu.RUnlock()
		if !pt.lockMuBounded(deadline) {
			return false
		}
		defer pt.mu.Unlock()
		if pt.closed {
			closed = true
			return true
		}
		if pt.job != 0 {
			hadJob = true
			if deadlineExpired(deadline) {
				dupErr = context.DeadlineExceeded
			} else {
				var err error
				dupJob, err = pt.dupHandleBounded(pt.ownedForRawLocked(pt.job, nil), deadline)
				if err != nil {
					dupErr = err
				}
			}
		}
		if pt.rootHandle != 0 {
			if deadlineExpired(deadline) {
				if dupErr == nil {
					dupErr = context.DeadlineExceeded
				}
			} else {
				var err error
				dupRH, err = pt.dupHandleBounded(pt.ownedForRawLocked(pt.rootHandle, nil), deadline)
				if err != nil && dupErr == nil {
					dupErr = err
				}
				rootCT = pt.rootCreateTime
				hasRootCT = pt.hasRootCT
			}
		}
		return true
	}()
	if !lockOK {
		return false, context.DeadlineExceeded
	}
	if closed {
		return false, nil
	}

	defer func() {
		toClose := make([]*windowsOwnedHandle, 0, 2)
		if dupJob != nil {
			toClose = append(toClose, dupJob)
		}
		if dupRH != nil {
			toClose = append(toClose, dupRH)
		}
		if closeErr := pt.releaseOwnedHandlesBounded(toClose, deadline); closeErr != nil {
			if retErr == nil {
				retErr = closeErr
			} else {
				retErr = errors.Join(retErr, closeErr)
			}
		} else if deadlineExpired(deadline) {
			if retErr == nil {
				retErr = context.DeadlineExceeded
			}
		}
	}()

	if deadlineExpired(deadline) {
		return false, context.DeadlineExceeded
	}

	mainWasAlive := false
	var queryErr error
	if dupRH != nil {
		st, stErr := pt.handleAliveStatusBounded(dupRH, deadline)
		if deadlineExpired(deadline) {
			return false, context.DeadlineExceeded
		}
		if stErr != nil {
			queryErr = stErr
		} else if st == ProcessAlive {
			matches, ctErr := pt.handleCreateTimeStatusBounded(dupRH, rootCT, hasRootCT, deadline)
			if deadlineExpired(deadline) {
				return false, context.DeadlineExceeded
			}
			if ctErr != nil {
				queryErr = ctErr
			} else if matches {
				mainWasAlive = true
			}
		}
	}

	if dupJob != nil {
		if deadlineExpired(deadline) {
			return mainWasAlive, context.DeadlineExceeded
		}
		ok, callErr := pt.terminateJobObjectBounded(dupJob, exitCode, deadline)
		if ok {
			if !deadline.IsZero() {
				if _, wErr := pt.waitJobDeadUntil(dupJob, deadline); wErr != nil {
					return mainWasAlive, wErr
				}
				if deadlineExpired(deadline) {
					return mainWasAlive, context.DeadlineExceeded
				}
			}
			// P2-4: Never discard dupErr (e.g. failed root handle duplication)!
			if dupErr != nil {
				return mainWasAlive, dupErr
			}
			return mainWasAlive, queryErr
		}
		if deadlineExpired(deadline) {
			return false, context.DeadlineExceeded
		}
		if st, qErr := pt.queryJobAliveBounded(dupJob, deadline); qErr == nil && st == ProcessDead {
			if deadlineExpired(deadline) {
				return false, context.DeadlineExceeded
			}
			if dupErr != nil {
				return false, dupErr
			}
			return false, queryErr
		} else if qErr != nil {
			return false, qErr
		}
		return false, callErr
	}
	if hadJob {
		return false, dupErr
	}
	if mainWasAlive {
		if deadlineExpired(deadline) {
			return false, context.DeadlineExceeded
		}
		err := pt.terminateProcessBounded(dupRH, exitCode, deadline)
		if err != nil {
			if deadlineExpired(deadline) {
				return false, context.DeadlineExceeded
			}
			if afterSt, afterErr := pt.handleAliveStatusBounded(dupRH, deadline); afterErr == nil && afterSt == ProcessDead {
				if deadlineExpired(deadline) {
					return false, context.DeadlineExceeded
				}
				return false, nil
			}
			return false, err
		}
		if !deadline.IsZero() {
			if _, wErr := pt.waitHandleDeadUntil(dupRH, deadline); wErr != nil {
				return true, wErr
			}
			if deadlineExpired(deadline) {
				return true, context.DeadlineExceeded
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
// query/cleanup failure with non-nil errors and confirming actual process/job
// exit AND bounded handle cleanup strictly within deadline before returning
// confirmed=true (P1-B, P1-C, P1-4, P1-5, P2-D, P2-3).
func (pt *ProcessTree) KillBoundedConfirmed(timeout time.Duration) (confirmed bool, retErr error) {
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
	if deadlineExpired(deadline) {
		return false, context.DeadlineExceeded
	}
	hadUnknown := false
	if snapErr := pt.snapshotDescendantsBounded(deadline); snapErr != nil {
		hadUnknown = true
		recordErr(snapErr)
	}
	if deadlineExpired(deadline) {
		recordErr(context.DeadlineExceeded)
		return false, firstErr
	}

	if !pt.rlockHandleBounded(deadline) {
		recordErr(context.DeadlineExceeded)
		return false, firstErr
	}

	var (
		hadJob    bool
		dupJob    *windowsOwnedHandle
		hadRoot   bool
		dupRH     *windowsOwnedHandle
		rootCT    syscall.Filetime
		hasRootCT bool
		pid       int
		seenVer   uint64
		dupPinned []windowsPinnedProc
		closed    bool
	)
	lockOK := func() bool {
		defer pt.handleMu.RUnlock()
		if !pt.lockMuBounded(deadline) {
			return false
		}
		defer pt.mu.Unlock()
		if pt.closed {
			closed = true
			return true
		}
		pid = pt.pid
		seenVer = pt.descVersion
		if pt.hasIncompleteTrackingLocked() {
			hadUnknown = true
			recordErr(pt.firstIncompleteErrLocked())
		}
		if pt.job != 0 {
			hadJob = true
			if deadlineExpired(deadline) {
				hadUnknown = true
				recordErr(context.DeadlineExceeded)
			} else {
				var err error
				dupJob, err = pt.dupHandleBounded(pt.ownedForRawLocked(pt.job, nil), deadline)
				if err != nil {
					hadUnknown = true
					recordErr(err)
				}
			}
		}
		if pt.rootHandle != 0 {
			hadRoot = true
			if deadlineExpired(deadline) {
				hadUnknown = true
				recordErr(context.DeadlineExceeded)
			} else {
				var err error
				dupRH, err = pt.dupHandleBounded(pt.ownedForRawLocked(pt.rootHandle, nil), deadline)
				if err != nil {
					hadUnknown = true
					recordErr(err)
				}
				rootCT = pt.rootCreateTime
				hasRootCT = pt.hasRootCT
			}
		}
		for _, p := range pt.descHandles {
			if deadlineExpired(deadline) {
				hadUnknown = true
				recordErr(context.DeadlineExceeded)
				break
			}
			dh, err := pt.dupHandleBounded(pt.ownedForRawLocked(p.handle, p.owned), deadline)
			if err != nil {
				hadUnknown = true
				recordErr(err)
				continue
			}
			dupPinned = append(dupPinned, windowsPinnedProc{handle: dh.h, owned: dh, createTime: p.createTime, hasCT: p.hasCT})
			if deadlineExpired(deadline) {
				hadUnknown = true
				recordErr(context.DeadlineExceeded)
				break
			}
		}
		return true
	}()
	if !lockOK {
		recordErr(context.DeadlineExceeded)
		return false, firstErr
	}
	if closed {
		if deadlineExpired(deadline) {
			recordErr(context.DeadlineExceeded)
			return false, firstErr
		}
		return true, nil
	}

	// P2-1, P2-2 & P2-3: Release duplicated handles with last-user refcounted
	// ownership within the shared absolute deadline BEFORE finalizing return
	// values; any handle still borrowed by a timed-out async Win32 syscall is
	// closed by that async goroutine when it returns (saving close errors for
	// subsequent Close()) and NEVER closed prematurely while in use!
	defer func() {
		toClose := make([]*windowsOwnedHandle, 0, 2+len(dupPinned))
		if dupJob != nil {
			toClose = append(toClose, dupJob)
		}
		if dupRH != nil {
			toClose = append(toClose, dupRH)
		}
		for _, p := range dupPinned {
			if p.owned != nil {
				toClose = append(toClose, p.owned)
			}
		}
		if closeErr := pt.releaseOwnedHandlesBounded(toClose, deadline); closeErr != nil {
			confirmed = false
			if retErr == nil {
				retErr = closeErr
			} else {
				retErr = errors.Join(retErr, closeErr)
			}
		} else if deadlineExpired(deadline) {
			confirmed = false
			if retErr == nil {
				retErr = context.DeadlineExceeded
			}
		}
	}()

	if deadlineExpired(deadline) {
		recordErr(context.DeadlineExceeded)
		return false, firstErr
	}

	if hadJob {
		if dupJob != nil {
			ok, callErr := pt.terminateJobObjectBounded(dupJob, 1, deadline)
			if ok {
				if deadlineExpired(deadline) {
					recordErr(context.DeadlineExceeded)
					return false, firstErr
				}
				st, wErr := pt.waitJobDeadUntil(dupJob, deadline)
				recordErr(wErr)
				if st != ProcessDead || hadUnknown || firstErr != nil || deadlineExpired(deadline) {
					if deadlineExpired(deadline) {
						recordErr(context.DeadlineExceeded)
					}
					if firstErr == nil {
						firstErr = fmt.Errorf("Windows job termination unconfirmed (status=%v)", st)
					}
					return false, firstErr
				}
				return true, nil
			}
			if deadlineExpired(deadline) {
				recordErr(context.DeadlineExceeded)
				return false, firstErr
			}
			if st, qErr := pt.queryJobAliveBounded(dupJob, deadline); qErr == nil && st == ProcessDead {
				if deadlineExpired(deadline) {
					recordErr(context.DeadlineExceeded)
					return false, firstErr
				}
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
			recordErr(callErr)
		}
		if dupRH != nil && !deadlineExpired(deadline) {
			st, stErr := pt.handleAliveStatusBounded(dupRH, deadline)
			recordErr(stErr)
			if st == ProcessAlive && !deadlineExpired(deadline) {
				matches, ctErr := pt.handleCreateTimeStatusBounded(dupRH, rootCT, hasRootCT, deadline)
				recordErr(ctErr)
				if ctErr == nil && matches && !deadlineExpired(deadline) {
					_ = pt.terminateProcessBounded(dupRH, 1, deadline)
					if dupJob != nil && !deadlineExpired(deadline) {
						if jst, jErr := pt.waitJobDeadUntil(dupJob, deadline); jst == ProcessDead && jErr == nil && !hadUnknown && firstErr == nil && !deadlineExpired(deadline) {
							return true, nil
						} else if jErr != nil {
							recordErr(jErr)
						}
					}
					if !deadlineExpired(deadline) {
						if afterSt, _ := pt.handleAliveStatusBounded(dupRH, deadline); afterSt == ProcessAlive {
							rem := 5 * time.Second
							if !deadline.IsZero() {
								rem = time.Until(deadline)
							}
							if rem > 0 {
								if tkErr := taskkillTreeBounded(pid, rem); tkErr != nil {
									return false, fmt.Errorf("Windows job termination failed (%v) and taskkill failed: %w", firstErr, tkErr)
								}
								if dupJob != nil && !deadlineExpired(deadline) {
									jst, jErr := pt.waitJobDeadUntil(dupJob, deadline)
									recordErr(jErr)
									if jst == ProcessDead && jErr == nil && !hadUnknown && firstErr == nil && !deadlineExpired(deadline) {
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
		}
		if dupJob == nil {
			if firstErr == nil {
				firstErr = errors.New("Windows job handle duplication failed")
			}
			return false, firstErr
		}
		if deadlineExpired(deadline) {
			recordErr(context.DeadlineExceeded)
			return false, firstErr
		}
		jst, jErr := pt.queryJobAliveBounded(dupJob, deadline)
		recordErr(jErr)
		if jst == ProcessDead && !hadUnknown && firstErr == nil && !deadlineExpired(deadline) {
			return true, nil
		}
		if deadlineExpired(deadline) {
			recordErr(context.DeadlineExceeded)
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
	terminatedAny := false
	if hadRoot && dupRH != nil {
		if deadlineExpired(deadline) {
			hadUnknown = true
			recordErr(context.DeadlineExceeded)
		} else {
			st, stErr := pt.handleAliveStatusBounded(dupRH, deadline)
			if deadlineExpired(deadline) {
				hadUnknown = true
				recordErr(context.DeadlineExceeded)
			} else if st == ProcessUnknown || stErr != nil {
				hadUnknown = true
				recordErr(stErr)
			} else if st == ProcessAlive {
				matches, ctErr := pt.handleCreateTimeStatusBounded(dupRH, rootCT, hasRootCT, deadline)
				if deadlineExpired(deadline) {
					hadUnknown = true
					recordErr(context.DeadlineExceeded)
				} else if ctErr != nil {
					hadUnknown = true
					recordErr(ctErr)
				} else if matches {
					terminatedAny = true
					if err := pt.terminateProcessBounded(dupRH, 1, deadline); err != nil {
						if deadlineExpired(deadline) {
							hadUnknown = true
							recordErr(context.DeadlineExceeded)
						} else if afterSt, afterErr := pt.handleAliveStatusBounded(dupRH, deadline); afterErr != nil || afterSt != ProcessDead {
							recordErr(err)
							recordErr(afterErr)
						}
					}
				}
			}
		}
	}
	for _, p := range dupPinned {
		if p.owned == nil {
			continue
		}
		if deadlineExpired(deadline) {
			hadUnknown = true
			recordErr(context.DeadlineExceeded)
			break
		}
		st, stErr := pt.handleAliveStatusBounded(p.owned, deadline)
		if deadlineExpired(deadline) {
			hadUnknown = true
			recordErr(context.DeadlineExceeded)
			break
		}
		if st == ProcessUnknown || stErr != nil {
			hadUnknown = true
			recordErr(stErr)
			continue
		}
		if st == ProcessAlive {
			matches, ctErr := pt.handleCreateTimeStatusBounded(p.owned, p.createTime, p.hasCT, deadline)
			if deadlineExpired(deadline) {
				hadUnknown = true
				recordErr(context.DeadlineExceeded)
				break
			}
			if ctErr != nil {
				hadUnknown = true
				recordErr(ctErr)
				continue
			}
			if matches {
				terminatedAny = true
				if err := pt.terminateProcessBounded(p.owned, 1, deadline); err != nil {
					if deadlineExpired(deadline) {
						hadUnknown = true
						recordErr(context.DeadlineExceeded)
						break
					}
					if afterSt, afterErr := pt.handleAliveStatusBounded(p.owned, deadline); afterErr != nil || afterSt != ProcessDead {
						recordErr(err)
						recordErr(afterErr)
					}
				}
			}
		}
	}

	// Confirm actual exit of every owned duplicated handle strictly within deadline!
	allDead := true
	if hadRoot && dupRH != nil {
		if deadlineExpired(deadline) {
			allDead = false
			hadUnknown = true
			recordErr(context.DeadlineExceeded)
		} else {
			matches, ctErr := pt.handleCreateTimeStatusBounded(dupRH, rootCT, hasRootCT, deadline)
			if deadlineExpired(deadline) {
				allDead = false
				hadUnknown = true
				recordErr(context.DeadlineExceeded)
			} else if ctErr != nil {
				hadUnknown = true
				allDead = false
				recordErr(ctErr)
			} else if matches {
				if wst, wErr := pt.waitHandleDeadUntil(dupRH, deadline); wst != ProcessDead || wErr != nil || deadlineExpired(deadline) {
					allDead = false
					if deadlineExpired(deadline) {
						recordErr(context.DeadlineExceeded)
					}
					recordErr(wErr)
				}
			}
		}
	}
	for _, p := range dupPinned {
		if p.owned == nil {
			continue
		}
		if deadlineExpired(deadline) {
			allDead = false
			hadUnknown = true
			recordErr(context.DeadlineExceeded)
			break
		}
		matches, ctErr := pt.handleCreateTimeStatusBounded(p.owned, p.createTime, p.hasCT, deadline)
		if deadlineExpired(deadline) {
			allDead = false
			hadUnknown = true
			recordErr(context.DeadlineExceeded)
			break
		}
		if ctErr != nil {
			hadUnknown = true
			allDead = false
			recordErr(ctErr)
			continue
		}
		if matches {
			if wst, wErr := pt.waitHandleDeadUntil(p.owned, deadline); wst != ProcessDead || wErr != nil || deadlineExpired(deadline) {
				allDead = false
				if deadlineExpired(deadline) {
					recordErr(context.DeadlineExceeded)
				}
				recordErr(wErr)
			}
		}
	}

	// P1-3: Whenever ANY non-Job tracked parent (root OR known child) was
	// terminated OR exited naturally after the initial snapshot (not yet
	// postExitScanned!), run a mandatory post-exit full Toolhelp rescan BEFORE
	// returning confirmed=true so children/grandchildren spawned right before
	// exit are never missed!
	needPostExit := terminatedAny
	if allDead && !hadUnknown && firstErr == nil && !deadlineExpired(deadline) && !needPostExit {
		if !pt.lockMuBounded(deadline) {
			allDead = false
			hadUnknown = true
			recordErr(context.DeadlineExceeded)
		} else {
			func() {
				defer pt.mu.Unlock()
				if pt.closed {
					return
				}
				if hadRoot {
					if life, ok := pt.exitedParents[pid]; !ok || !life.postExitScanned {
						needPostExit = true
					}
				}
				if len(pt.descHandles) > 0 || pt.hasUnscannedExitedParentLocked() {
					needPostExit = true
				}
			}()
		}
	}
	if allDead && !hadUnknown && firstErr == nil && needPostExit && !deadlineExpired(deadline) {
		if postErr := pt.snapshotDescendantsBounded(deadline); postErr != nil {
			allDead = false
			hadUnknown = true
			recordErr(postErr)
		}
	}

	// Re-check under lock whether new descendants or errors were recorded concurrently!
	if !pt.lockMuBounded(deadline) {
		allDead = false
		hadUnknown = true
		recordErr(context.DeadlineExceeded)
	} else {
		func() {
			defer pt.mu.Unlock()
			if !pt.closed && (pt.descVersion != seenVer || len(pt.descHandles) > 0) {
				allDead = false
				recordErr(errors.New("Windows descendant discovered after termination during KillBoundedConfirmed"))
			}
			if !pt.closed && pt.hasIncompleteTrackingLocked() {
				hadUnknown = true
				recordErr(pt.firstIncompleteErrLocked())
			}
		}()
	}

	if deadlineExpired(deadline) {
		allDead = false
		hadUnknown = true
		recordErr(context.DeadlineExceeded)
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
// attempting bounded recovery of retryable transient errors (P2-C: never for
// unrecoverable bare-PID attach failure!) and returning ProcessUnknown if the
// budget expires or ANY Job/handle/tracking query failed or is incomplete
// (never returning ProcessDead on unknown/failed/overdue queries, P1-C, P2-D).
func (pt *ProcessTree) AliveStatusBounded(timeout time.Duration) AliveStatus {
	if pt == nil {
		return ProcessDead
	}
	var deadline time.Time
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
		if deadlineExpired(deadline) {
			return ProcessUnknown
		}
	}

	// P2-C & P1-3: Loop so that if final Wait in aliveStatusRLocked discovers
	// ANY tracked parent (root OR known child) transitioned from alive -> dead
	// after the Toolhelp snapshot (not yet postExitScanned!), we loop back and
	// execute a mandatory post-exit full Toolhelp rescan before returning Dead!
	forceRescan := false
	for pass := 0; pass < 16; pass++ {
		shouldRescan := forceRescan
		if !shouldRescan {
			if !pt.lockMuBounded(deadline) {
				return ProcessUnknown
			}
			func() {
				defer pt.mu.Unlock()
				if !pt.closed && pt.job == 0 && !pt.unrecoverableRootAttach {
					shouldRescan = pt.rootHandle != 0 ||
						len(pt.descHandles) > 0 ||
						len(pt.exitedParents) > 0 ||
						pt.enumErr != nil ||
						pt.trackErr != nil ||
						len(pt.branchGaps) > 0 ||
						len(pt.unresolvedChildren) > 0 ||
						pt.loadTimeoutErr() != nil
				}
			}()
		}
		if shouldRescan {
			if deadlineExpired(deadline) {
				return ProcessUnknown
			}
			_ = pt.snapshotDescendantsBounded(deadline)
			if deadlineExpired(deadline) {
				return ProcessUnknown
			}
		}

		if !pt.rlockHandleBounded(deadline) {
			return ProcessUnknown
		}
		st, needPostExit := func() (AliveStatus, bool) {
			defer pt.handleMu.RUnlock()
			return pt.aliveStatusRLocked(deadline)
		}()
		if needPostExit && !deadlineExpired(deadline) {
			forceRescan = true
			continue
		}
		if needPostExit {
			return ProcessUnknown
		}
		return st
	}
	return ProcessUnknown
}

// AliveStatus queries the Win32 Job Object's active process count or pinned,
// creation-time-verified OpenProcess handles under handleMu.RLock() so Close()
// never closes handles mid-query (P1-3, P1-4, P2-5).
func (pt *ProcessTree) AliveStatus() AliveStatus {
	return pt.AliveStatusBounded(0)
}

func (pt *ProcessTree) aliveStatusRLocked(deadline time.Time) (AliveStatus, bool) {
	if deadlineExpired(deadline) {
		return ProcessUnknown, false
	}
	if !pt.lockMuBounded(deadline) {
		return ProcessUnknown, false
	}
	var (
		closed          bool
		job             *windowsOwnedHandle
		rh              *windowsOwnedHandle
		rootCT          syscall.Filetime
		hasRootCT       bool
		rootPostScanned bool
		seenVer         uint64
		incomplete      bool
		pinned          []windowsPinnedProc
	)
	func() {
		defer pt.mu.Unlock()
		if pt.closed {
			closed = true
			return
		}
		job = pt.ownedForRawLocked(pt.job, nil)
		rh = pt.ownedForRawLocked(pt.rootHandle, nil)
		rootCT = pt.rootCreateTime
		hasRootCT = pt.hasRootCT
		if life, ok := pt.exitedParents[pt.pid]; ok && life.postExitScanned {
			rootPostScanned = true
		}
		seenVer = pt.descVersion
		incomplete = pt.hasIncompleteTrackingLocked()
		pinned = make([]windowsPinnedProc, 0, len(pt.descHandles))
		for d, p := range pt.descHandles {
			pOwned := pt.ownedForRawLocked(p.handle, p.owned)
			if p.owned != pOwned {
				p.owned = pOwned
				pt.descHandles[d] = p
			}
			pinned = append(pinned, p)
		}
	}()
	if closed {
		if deadlineExpired(deadline) {
			return ProcessUnknown, false
		}
		return ProcessDead, false
	}

	if deadlineExpired(deadline) {
		return ProcessUnknown, false
	}
	if job != nil {
		st, _ := pt.queryJobAliveBounded(job, deadline)
		if deadlineExpired(deadline) {
			return ProcessUnknown, false
		}
		return st, false
	}

	sawUnknown := incomplete
	needPostExit := false
	if rh != nil {
		if deadlineExpired(deadline) {
			return ProcessUnknown, false
		}
		st, stErr := pt.handleAliveStatusBounded(rh, deadline)
		if deadlineExpired(deadline) {
			return ProcessUnknown, false
		}
		switch {
		case stErr != nil || st == ProcessUnknown:
			sawUnknown = true
		case st == ProcessAlive:
			matches, ctErr := pt.handleCreateTimeStatusBounded(rh, rootCT, hasRootCT, deadline)
			if deadlineExpired(deadline) {
				return ProcessUnknown, false
			}
			if ctErr != nil {
				sawUnknown = true
			} else if matches {
				return ProcessAlive, false
			}
		case st == ProcessDead:
			// P1-3 (late-root): Final Wait discovered root exited AFTER the
			// Toolhelp snapshot (not yet postExitScanned)! MUST rescan before Dead!
			if !rootPostScanned {
				needPostExit = true
			}
		}
	}
	for _, p := range pinned {
		if p.owned == nil {
			continue
		}
		if deadlineExpired(deadline) {
			return ProcessUnknown, false
		}
		st, stErr := pt.handleAliveStatusBounded(p.owned, deadline)
		if deadlineExpired(deadline) {
			return ProcessUnknown, false
		}
		switch {
		case stErr != nil || st == ProcessUnknown:
			sawUnknown = true
		case st == ProcessAlive:
			matches, ctErr := pt.handleCreateTimeStatusBounded(p.owned, p.createTime, p.hasCT, deadline)
			if deadlineExpired(deadline) {
				return ProcessUnknown, false
			}
			if ctErr != nil {
				sawUnknown = true
			} else if matches {
				return ProcessAlive, false
			}
		case st == ProcessDead:
			// P1-3 (late-child): A previously live tracked child exited AFTER
			// the Toolhelp snapshot -> MUST trigger a post-exit rescan to catch
			// any late-spawned grandchild!
			needPostExit = true
		}
	}
	if needPostExit {
		return ProcessUnknown, true
	}
	if sawUnknown {
		return ProcessUnknown, false
	}
	if !pt.lockMuBounded(deadline) {
		return ProcessUnknown, false
	}
	var changed bool
	func() {
		defer pt.mu.Unlock()
		changed = !pt.closed && (pt.descVersion != seenVer || pt.hasIncompleteTrackingLocked())
	}()
	if changed || deadlineExpired(deadline) {
		return ProcessUnknown, false
	}
	return ProcessDead, false
}

// Alive reports whether the tracked process tree is alive or indeterminate.
func (pt *ProcessTree) Alive() bool {
	return pt.AliveStatus() != ProcessDead
}

// Close acquires handleMu.Lock() (waiting for any in-flight Win32 handle calls
// to finish!), releases tree-owned refcounted handles with last-user ownership,
// waits for any timed-out background ops/closes, and broadcasts completion and
// the combined close error to any concurrent or subsequent Close() callers
// (P1-4, P2-1, P2-5, P2-2, P2-E).
func (pt *ProcessTree) Close() error {
	if pt == nil {
		return nil
	}
	var (
		closeDone chan struct{}
		isFirst   bool
		stolen    []*windowsOwnedHandle
	)
	func() {
		pt.handleMu.Lock()
		defer pt.handleMu.Unlock()
		pt.mu.Lock()
		defer pt.mu.Unlock()
		if pt.closed {
			closeDone = pt.closeCoord.done
			return
		}
		pt.closed = true
		closeDone, isFirst = pt.closeCoord.beginLocked()
		if !isFirst {
			return
		}
		if pt.job != 0 {
			stolen = append(stolen, pt.ownedForRawLocked(pt.job, nil))
			pt.job = 0
		}
		if pt.rootHandle != 0 {
			stolen = append(stolen, pt.ownedForRawLocked(pt.rootHandle, nil))
			pt.rootHandle = 0
		}
		for _, p := range pt.descHandles {
			if p.handle != 0 {
				stolen = append(stolen, pt.ownedForRawLocked(p.handle, p.owned))
			}
		}
		pt.descHandles = nil
		pt.rawOwned = nil
	}()
	if !isFirst {
		err := pt.closeCoord.wait(closeDone)
		pt.bgOpWG.Wait()
		pt.bgCloseWG.Wait()
		if lateErr := pt.drainBgCloseErrs(); lateErr != nil {
			return errors.Join(err, lateErr)
		}
		return err
	}

	return pt.closeCoord.complete(closeDone, func() error {
		// P2-1: Release owner refs on stolen handles; any handle still borrowed by a
		// timed-out async Win32 syscall stays open until that async goroutine (last
		// user!) finishes its syscall and closes it inside pt.bgOpWG!
		var errs []error
		if err := pt.releaseOwnedHandlesBounded(stolen, time.Time{}); err != nil {
			errs = append(errs, err)
		}
		// Wait OUTSIDE handleMu.Lock() for all in-flight async ops and offloaded
		// closes to finish (zero UAF, zero deadlock, and all async close errors collected!).
		pt.bgOpWG.Wait()
		pt.bgCloseWG.Wait()
		if bgErr := pt.drainBgCloseErrs(); bgErr != nil {
			errs = append(errs, bgErr)
		}
		return errors.Join(errs...)
	})
}

func taskkillTreeBounded(pid int, timeout time.Duration) error {
	if isProtectedWindowsPID(pid) {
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

func windowsFiletimeToUint64(ft syscall.Filetime) uint64 {
	return (uint64(ft.HighDateTime) << 32) | uint64(ft.LowDateTime)
}

func windowsHandleTimes(h syscall.Handle) (ct, et syscall.Filetime, hasExit, ok bool) {
	if h == 0 {
		return syscall.Filetime{}, syscall.Filetime{}, false, false
	}
	var kt, ut syscall.Filetime
	if err := winGetProcessTimesFn(h, &ct, &et, &kt, &ut); err != nil {
		return syscall.Filetime{}, syscall.Filetime{}, false, false
	}
	hasExit = et.HighDateTime != 0 || et.LowDateTime != 0
	return ct, et, hasExit, true
}

// closeWindowsHandlesBounded closes every non-zero handle AT MOST ONCE (zero
// double-close!) using a single owner goroutine when bounded by deadline,
// aggregates ALL CloseHandle errors via errors.Join, captures winCloseHandleFn
// before spawning to prevent hook data races (P2-1, P2-2), and returns
// context.DeadlineExceeded promptly within foreground deadline if closing blocks!
func closeWindowsHandlesBounded(handles []syscall.Handle, deadline time.Time) error {
	return closeWindowsHandlesBoundedWithNotify(handles, deadline, nil)
}

func closeWindowsHandlesBoundedWithNotify(handles []syscall.Handle, deadline time.Time, pt *ProcessTree) error {
	hs := make([]syscall.Handle, 0, len(handles))
	for _, h := range handles {
		if h != 0 {
			hs = append(hs, h)
		}
	}
	if len(hs) == 0 {
		if deadlineExpired(deadline) {
			return context.DeadlineExceeded
		}
		return nil
	}
	closeFn := winCloseHandleFn
	if deadline.IsZero() {
		var errs []error
		for _, h := range hs {
			if err := closeFn(h); err != nil {
				errs = append(errs, fmt.Errorf("CloseHandle(0x%x): %w", uintptr(h), err))
			}
		}
		return errors.Join(errs...)
	}
	done := make(chan error, 1)
	winBgWG.Add(1)
	if pt != nil {
		pt.bgCloseWG.Add(1)
	}
	go func() {
		defer winBgWG.Done()
		if pt != nil {
			defer pt.bgCloseWG.Done()
		}
		var errs []error
		for _, h := range hs {
			if err := closeFn(h); err != nil {
				errs = append(errs, fmt.Errorf("CloseHandle(0x%x): %w", uintptr(h), err))
			}
		}
		done <- errors.Join(errs...)
	}()
	offloadDrain := func() {
		winBgWG.Add(1)
		if pt != nil {
			pt.bgCloseWG.Add(1)
		}
		go func() {
			defer winBgWG.Done()
			if pt != nil {
				defer pt.bgCloseWG.Done()
			}
			if bgErr := <-done; bgErr != nil && pt != nil {
				pt.recordBgCloseErr(bgErr)
			}
		}()
	}
	if deadlineExpired(deadline) {
		offloadDrain()
		return context.DeadlineExceeded
	}
	rem := time.Until(deadline)
	if rem <= 0 {
		offloadDrain()
		return context.DeadlineExceeded
	}
	t := time.NewTimer(rem)
	defer t.Stop()
	select {
	case err := <-done:
		if err != nil {
			return err
		}
		if deadlineExpired(deadline) {
			return context.DeadlineExceeded
		}
		return nil
	case <-t.C:
		offloadDrain()
		return context.DeadlineExceeded
	}
}

func windowsHandleCreateTime(h syscall.Handle) (syscall.Filetime, bool) {
	ct, _, _, ok := windowsHandleTimes(h)
	return ct, ok
}

func windowsHandleCreateTimeStatus(h syscall.Handle, want syscall.Filetime, hasWant bool) (matches bool, err error) {
	// P2-4: NEVER treat missing initial creation time (hasWant == false) as a
	// verified identity match!
	if !hasWant {
		return false, errors.New("Windows process creation time was not captured")
	}
	var ct, et, kt, ut syscall.Filetime
	if err := winGetProcessTimesFn(h, &ct, &et, &kt, &ut); err != nil {
		return false, fmt.Errorf("GetProcessTimes failed: %w", err)
	}
	return ct == want, nil
}

func windowsHandleAliveStatus(h syscall.Handle) (AliveStatus, error) {
	if h == 0 {
		return ProcessDead, nil
	}
	state, err := winWaitForSingleObjFn(h, 0)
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
	h, err := winOpenProcessFn(processSynchronize, false, uint32(pid))
	if err != nil {
		if errors.Is(err, errInvalidParameter) {
			return ProcessDead
		}
		return ProcessUnknown
	}
	defer winCloseHandleFn(h)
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
