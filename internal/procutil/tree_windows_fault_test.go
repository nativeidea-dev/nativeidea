//go:build windows

package procutil

import (
	"context"
	"errors"
	"os"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func restoreWinHooks(t *testing.T) {
	t.Helper()
	origOpen := winOpenProcessFn
	origClose := winCloseHandleFn
	origTimes := winGetProcessTimesFn
	origWait := winWaitForSingleObjFn
	origTerm := winTerminateProcessFn
	origDup := winDuplicateHandleFn
	origSnap := winTakeToolhelpFn
	origJobAlive := winQueryJobAliveFn
	origTermJob := winTerminateJobObjFn
	t.Cleanup(func() {
		winOpenProcessFn = origOpen
		winCloseHandleFn = origClose
		winGetProcessTimesFn = origTimes
		winWaitForSingleObjFn = origWait
		winTerminateProcessFn = origTerm
		winDuplicateHandleFn = origDup
		winTakeToolhelpFn = origSnap
		winQueryJobAliveFn = origJobAlive
		winTerminateJobObjFn = origTermJob
	})
}

// TestRound17WindowsP1_BNeverReopensBareRootPID verifies P1-B:
// After an initial root OpenProcess failure (unrecoverableRootAttach == true),
// snapshotDescendantsBounded, AliveStatusBounded, and KillBoundedConfirmed MUST
// NEVER re-open bare numeric rootPID, NEVER call TerminateProcess on a reopened
// root handle, and NEVER clear attachErr!
func TestRound17WindowsP1_BNeverReopensBareRootPID(t *testing.T) {
	restoreWinHooks(t)

	const rootPID = 4242
	var openRootCalls atomic.Int32
	var terminateCalls atomic.Int32

	winOpenProcessFn = func(da uint32, inherit bool, pid uint32) (syscall.Handle, error) {
		if int(pid) == rootPID {
			openRootCalls.Add(1)
			return syscall.Handle(0x9001), nil
		}
		return 0, errInvalidParameter
	}
	winCloseHandleFn = func(syscall.Handle) error { return nil }
	winTerminateProcessFn = func(syscall.Handle, uint32) error {
		terminateCalls.Add(1)
		return nil
	}
	winTakeToolhelpFn = func(time.Time) (map[int][]int, error) {
		return map[int][]int{}, nil
	}

	pt := &ProcessTree{
		pid:                     rootPID,
		unrecoverableRootAttach: true,
		attachErr:               errors.New("OpenProcess root pid 4242 failed: access denied"),
		descHandles:             make(map[int]windowsPinnedProc),
		unresolvedChildren:      make(map[int]error),
	}

	if err := pt.snapshotDescendantsBounded(time.Now().Add(time.Second)); err == nil {
		t.Fatal("expected snapshotDescendantsBounded to preserve attachErr")
	}
	if got := pt.AliveStatusBounded(time.Second); got != ProcessUnknown {
		t.Fatalf("AliveStatusBounded = %v, want ProcessUnknown", got)
	}
	confirmed, killErr := pt.KillBoundedConfirmed(time.Second)
	if confirmed || killErr == nil {
		t.Fatalf("KillBoundedConfirmed = (%v, %v), want (false, non-nil)", confirmed, killErr)
	}
	if openRootCalls.Load() != 0 {
		t.Fatalf("P1-B violated: re-opened bare numeric rootPID %d times!", openRootCalls.Load())
	}
	if terminateCalls.Load() != 0 {
		t.Fatalf("P1-B violated: called TerminateProcess %d times after unrecoverable attach!", terminateCalls.Load())
	}
}

// TestRound17WindowsP1_CEmptyTraversalNeverClearsErrorsAndPersistsTimeout verifies P1-C:
//  1. Empty traversal after root exits (hadValidAnchor == false) MUST NOT clear
//     unresolved trackErr/enumErr/unresolvedChildren.
//  2. A timeout/budget error on snapshotDescendantsBounded is persisted lock-free
//     (atomic.Pointer[error]) even when pt.mu is contended past deadline so the
//     next AliveStatusBounded returns ProcessUnknown!
func TestRound17WindowsP1_CEmptyTraversalNeverClearsErrorsAndPersistsTimeout(t *testing.T) {
	restoreWinHooks(t)

	rootH := syscall.Handle(0x1001)
	rootCT := syscall.Filetime{LowDateTime: 100, HighDateTime: 1}
	winCloseHandleFn = func(syscall.Handle) error { return nil }
	winWaitForSingleObjFn = func(h syscall.Handle, ms uint32) (uint32, error) {
		return syscall.WAIT_OBJECT_0, nil // root already exited!
	}
	winGetProcessTimesFn = func(h syscall.Handle, ct, et, kt, ut *syscall.Filetime) error {
		*ct = rootCT
		return nil
	}
	winTakeToolhelpFn = func(time.Time) (map[int][]int, error) {
		return map[int][]int{}, nil
	}

	pt := &ProcessTree{
		pid:                5001,
		rootHandle:         rootH,
		rootCreateTime:     rootCT,
		hasRootCT:          true,
		trackErr:           errors.New("OpenProcess descendant pid 5002 failed"),
		unresolvedChildren: map[int]error{5002: errors.New("access denied")},
		descHandles:        make(map[int]windowsPinnedProc),
	}

	// Empty traversal after root exited MUST NOT clear trackErr!
	_ = pt.snapshotDescendantsBounded(time.Now().Add(time.Second))
	if got := pt.AliveStatusBounded(time.Second); got != ProcessUnknown {
		t.Fatalf("P1-C violated: empty traversal after root exit yielded AliveStatus=%v, want ProcessUnknown", got)
	}
	if confirmed, err := pt.KillBoundedConfirmed(time.Second); confirmed || err == nil {
		t.Fatalf("P1-C violated: KillBoundedConfirmed=(%v, %v), want (false, non-nil)", confirmed, err)
	}

	// Lock-free timeout persistence: hold pt.mu so snapshotDescendantsBounded times out
	// BEFORE acquiring pt.mu, then verify timeoutErr persists and AliveStatus returns ProcessUnknown!
	pt2 := &ProcessTree{
		pid:                6001,
		rootHandle:         rootH,
		rootCreateTime:     rootCT,
		hasRootCT:          true,
		descHandles:        make(map[int]windowsPinnedProc),
		unresolvedChildren: make(map[int]error),
	}
	pt2.mu.Lock()
	err := pt2.snapshotDescendantsBounded(time.Now().Add(15 * time.Millisecond))
	pt2.mu.Unlock()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded under contended pt.mu, got %v", err)
	}
	if pt2.loadTimeoutErr() == nil {
		t.Fatal("P1-C violated: timeoutErr was dropped when pt.mu timed out!")
	}
	// Root is dead (WAIT_OBJECT_0), so bounded rescan has hadValidAnchor==false and MUST keep timeoutErr!
	if got := pt2.AliveStatusBounded(time.Second); got != ProcessUnknown {
		t.Fatalf("P1-C violated: AliveStatus after persisted timeoutErr = %v, want ProcessUnknown", got)
	}
}

// TestRound17WindowsP2_CRecoverableHeldRootGetProcessTimesAndBoundedRescan verifies P2-C:
// When initial root OpenProcess SUCCEEDED (rootHandle is already held) and only
// GetProcessTimes failed transiently, AliveStatusBounded runs a bounded rescan,
// retries GetProcessTimes on the ALREADY-HELD rootHandle (ZERO OpenProcess on rootPID!),
// clears attachErr, and accurately reports ProcessAlive -> ProcessDead!
func TestRound17WindowsP2_CRecoverableHeldRootGetProcessTimesAndBoundedRescan(t *testing.T) {
	restoreWinHooks(t)

	rootH := syscall.Handle(0x2001)
	rootCT := syscall.Filetime{LowDateTime: 222, HighDateTime: 2}
	var openCalls atomic.Int32
	var rootAlive atomic.Bool
	rootAlive.Store(true)

	winOpenProcessFn = func(uint32, bool, uint32) (syscall.Handle, error) {
		openCalls.Add(1)
		return 0, errInvalidParameter
	}
	winCloseHandleFn = func(syscall.Handle) error { return nil }
	winGetProcessTimesFn = func(h syscall.Handle, ct, et, kt, ut *syscall.Filetime) error {
		if h == rootH {
			*ct = rootCT
			return nil
		}
		return errors.New("unexpected handle")
	}
	winWaitForSingleObjFn = func(h syscall.Handle, ms uint32) (uint32, error) {
		if rootAlive.Load() {
			return waitTimeout, nil
		}
		return syscall.WAIT_OBJECT_0, nil
	}
	winTakeToolhelpFn = func(time.Time) (map[int][]int, error) {
		return map[int][]int{}, nil
	}

	pt := &ProcessTree{
		pid:                7001,
		rootHandle:         rootH,
		hasRootCT:          false,
		attachErr:          errors.New("GetProcessTimes root pid 7001 failed during attach"),
		descHandles:        make(map[int]windowsPinnedProc),
		unresolvedChildren: make(map[int]error),
	}

	if got := pt.AliveStatusBounded(time.Second); got != ProcessAlive {
		t.Fatalf("P2-C: AliveStatusBounded after GetProcessTimes recovery = %v, want ProcessAlive", got)
	}
	if openCalls.Load() != 0 {
		t.Fatalf("P2-C: expected 0 OpenProcess calls on already-held rootHandle, got %d", openCalls.Load())
	}
	rootAlive.Store(false)
	if got := pt.AliveStatusBounded(time.Second); got != ProcessDead {
		t.Fatalf("P2-C: AliveStatusBounded after root exit = %v, want ProcessDead", got)
	}
}

// TestRound17WindowsP2_DStrictPerStepDeadlineChecks verifies P2-D:
// When a Win32 query (DuplicateHandle / QueryInformationJobObject) overruns the
// caller's deadline, AliveStatusBounded returns ProcessUnknown and
// KillBoundedConfirmed NEVER returns confirmed=true!
func TestRound17WindowsP2_DStrictPerStepDeadlineChecks(t *testing.T) {
	restoreWinHooks(t)

	jobH := syscall.Handle(0x3001)
	winCloseHandleFn = func(syscall.Handle) error { return nil }
	winDuplicateHandleFn = func(h syscall.Handle) (syscall.Handle, error) {
		time.Sleep(40 * time.Millisecond)
		return h, nil
	}
	winQueryJobAliveFn = func(syscall.Handle) (AliveStatus, error) {
		time.Sleep(40 * time.Millisecond)
		return ProcessDead, nil
	}
	winTerminateJobObjFn = func(syscall.Handle, uint32) (bool, error) {
		return true, nil
	}

	pt := &ProcessTree{
		pid:                8001,
		job:                jobH,
		descHandles:        make(map[int]windowsPinnedProc),
		unresolvedChildren: make(map[int]error),
	}

	if got := pt.AliveStatusBounded(15 * time.Millisecond); got != ProcessUnknown {
		t.Fatalf("P2-D: overdue QueryInformationJobObject returned %v, want ProcessUnknown", got)
	}
	confirmed, err := pt.KillBoundedConfirmed(15 * time.Millisecond)
	if confirmed || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("P2-D: overdue KillBoundedConfirmed = (%v, %v), want (false, DeadlineExceeded)", confirmed, err)
	}
}

// TestRound17WindowsProtectedSelfAndParentPID verifies defense-in-depth on
// Windows: snapshotDescendantsBounded MUST NEVER open or track os.Getpid() or
// os.Getppid() even if reported by Toolhelp.
func TestRound17WindowsProtectedSelfAndParentPID(t *testing.T) {
	restoreWinHooks(t)

	rootH := syscall.Handle(0x4001)
	rootCT := syscall.Filetime{LowDateTime: 444, HighDateTime: 4}
	selfPID := os.Getpid()
	ppid := os.Getppid()
	var openedForbidden atomic.Int32

	winOpenProcessFn = func(da uint32, inherit bool, pid uint32) (syscall.Handle, error) {
		if int(pid) == selfPID || (ppid > 0 && int(pid) == ppid) {
			openedForbidden.Add(1)
			return syscall.Handle(0x4999), nil
		}
		return 0, errInvalidParameter
	}
	winCloseHandleFn = func(syscall.Handle) error { return nil }
	winGetProcessTimesFn = func(h syscall.Handle, ct, et, kt, ut *syscall.Filetime) error {
		*ct = rootCT
		return nil
	}
	winWaitForSingleObjFn = func(syscall.Handle, uint32) (uint32, error) {
		return waitTimeout, nil
	}
	winTakeToolhelpFn = func(time.Time) (map[int][]int, error) {
		return map[int][]int{9001: {selfPID, ppid, 0}}, nil
	}

	pt := &ProcessTree{
		pid:                9001,
		rootHandle:         rootH,
		rootCreateTime:     rootCT,
		hasRootCT:          true,
		descHandles:        make(map[int]windowsPinnedProc),
		unresolvedChildren: make(map[int]error),
	}
	if err := pt.snapshotDescendantsBounded(time.Now().Add(time.Second)); err != nil {
		t.Fatalf("snapshotDescendantsBounded error: %v", err)
	}
	if openedForbidden.Load() != 0 {
		t.Fatalf("Windows defense-in-depth violated: opened self/parent PID %d times!", openedForbidden.Load())
	}
	if len(pt.descHandles) != 0 {
		t.Fatalf("expected 0 descHandles for self/parent PIDs, got %d", len(pt.descHandles))
	}
}
