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

// TestEighteenAnchor verifies P1-4:
// Without a Job, after an enumeration failure OR lock timeout while root is alive,
// if root exits while known sibling S survives and rescans cleanly, S's rescan
// MUST NOT clear root's branch gap! Once S exits while unpinned child C is still
// alive, AliveStatusBounded MUST remain ProcessUnknown and KillBoundedConfirmed
// MUST return confirmed=false! Positive control: clean rescan while root IS alive
// covers root's branch, discovers C, and cleanly reaches Dead once all exit.
func TestEighteenAnchor(t *testing.T) {
	for _, faultMode := range []string{"enum-failure", "lock-timeout"} {
		t.Run(faultMode, func(t *testing.T) {
			restoreWinHooks(t)

			const rootPID, sibPID, childPID = 11001, 11002, 11003
			rootH := syscall.Handle(0x5101)
			sibH := syscall.Handle(0x5102)
			rootCT := syscall.Filetime{LowDateTime: 100, HighDateTime: 1}
			sibCT := syscall.Filetime{LowDateTime: 110, HighDateTime: 1}

			var rootAlive atomic.Bool
			var sibAlive atomic.Bool
			rootAlive.Store(true)
			sibAlive.Store(true)
			var failSnap atomic.Bool
			failSnap.Store(faultMode == "enum-failure")

			winCloseHandleFn = func(syscall.Handle) error { return nil }
			winDuplicateHandleFn = func(h syscall.Handle) (syscall.Handle, error) { return h, nil }
			winTerminateProcessFn = func(syscall.Handle, uint32) error { return nil }
			winGetProcessTimesFn = func(h syscall.Handle, ct, et, kt, ut *syscall.Filetime) error {
				switch h {
				case rootH:
					*ct = rootCT
					return nil
				case sibH:
					*ct = sibCT
					return nil
				default:
					return errors.New("unexpected handle")
				}
			}
			winWaitForSingleObjFn = func(h syscall.Handle, ms uint32) (uint32, error) {
				switch h {
				case rootH:
					if rootAlive.Load() {
						return waitTimeout, nil
					}
					return syscall.WAIT_OBJECT_0, nil
				case sibH:
					if sibAlive.Load() {
						return waitTimeout, nil
					}
					return syscall.WAIT_OBJECT_0, nil
				default:
					return syscall.WAIT_OBJECT_0, nil
				}
			}
			winTakeToolhelpFn = func(time.Time) (map[int][]int, error) {
				if failSnap.Load() {
					return nil, errors.New("CreateToolhelp32Snapshot transient EIO")
				}
				return map[int][]int{
					// Root already exited (not in root's traversal), sibling has no children.
					sibPID: {},
				}, nil
			}

			pt := &ProcessTree{
				pid:                rootPID,
				rootHandle:         rootH,
				rootCreateTime:     rootCT,
				hasRootCT:          true,
				descHandles:        map[int]windowsPinnedProc{sibPID: {handle: sibH, createTime: sibCT, hasCT: true}},
				branchGaps:         make(map[int]windowsBranchGap),
				unresolvedChildren: make(map[int]error),
			}

			if faultMode == "enum-failure" {
				if err := pt.snapshotDescendantsBounded(time.Now().Add(time.Second)); err == nil {
					t.Fatal("expected initial Toolhelp failure")
				}
				failSnap.Store(false)
			} else {
				pt.mu.Lock()
				err := pt.snapshotDescendantsBounded(time.Now().Add(15 * time.Millisecond))
				pt.mu.Unlock()
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("expected lock timeout, got %v", err)
				}
			}

			// Root exits while sibling S survives (unpinned childPID=11003 is still alive!).
			_ = childPID
			rootAlive.Store(false)

			// Sibling S rescans cleanly — MUST clear ONLY S's gap, NEVER root's gap!
			_ = pt.snapshotDescendantsBounded(time.Now().Add(time.Second))

			// Now sibling S exits too!
			sibAlive.Store(false)

			if got := pt.AliveStatusBounded(time.Second); got != ProcessUnknown {
				t.Fatalf("P1-4 violated (%s): AliveStatus after sibling exit = %v, want ProcessUnknown", faultMode, got)
			}
			if confirmed, err := pt.KillBoundedConfirmed(time.Second); confirmed || err == nil {
				t.Fatalf("P1-4 violated (%s): KillBoundedConfirmed = (%v, %v), want (false, non-nil)", faultMode, confirmed, err)
			}
		})
	}

	// Positive control: clean rescan succeeds WHILE root is still alive -> clears
	// root's gap, discovers & pins child C, and cleanly reaches ProcessDead once all exit!
	t.Run("positive-control-root-alive-recovers-branch", func(t *testing.T) {
		restoreWinHooks(t)

		const rootPID, childPID = 12001, 12002
		rootH := syscall.Handle(0x5201)
		childH := syscall.Handle(0x5202)
		rootCT := syscall.Filetime{LowDateTime: 100, HighDateTime: 1}
		childCT := syscall.Filetime{LowDateTime: 120, HighDateTime: 1}

		var alive atomic.Bool
		alive.Store(true)
		var failSnap atomic.Bool
		failSnap.Store(true)

		winCloseHandleFn = func(syscall.Handle) error { return nil }
		winDuplicateHandleFn = func(h syscall.Handle) (syscall.Handle, error) { return h, nil }
		winOpenProcessFn = func(da uint32, inherit bool, pid uint32) (syscall.Handle, error) {
			if int(pid) == childPID {
				return childH, nil
			}
			return 0, errInvalidParameter
		}
		winGetProcessTimesFn = func(h syscall.Handle, ct, et, kt, ut *syscall.Filetime) error {
			switch h {
			case rootH:
				*ct = rootCT
				return nil
			case childH:
				*ct = childCT
				return nil
			default:
				return errors.New("unexpected handle")
			}
		}
		winWaitForSingleObjFn = func(syscall.Handle, uint32) (uint32, error) {
			if alive.Load() {
				return waitTimeout, nil
			}
			return syscall.WAIT_OBJECT_0, nil
		}
		winTakeToolhelpFn = func(time.Time) (map[int][]int, error) {
			if failSnap.Load() {
				return nil, errors.New("transient Toolhelp failure")
			}
			return map[int][]int{rootPID: {childPID}}, nil
		}

		pt := &ProcessTree{
			pid:                rootPID,
			rootHandle:         rootH,
			rootCreateTime:     rootCT,
			hasRootCT:          true,
			descHandles:        make(map[int]windowsPinnedProc),
			branchGaps:         make(map[int]windowsBranchGap),
			unresolvedChildren: make(map[int]error),
		}

		_ = pt.snapshotDescendantsBounded(time.Now().Add(time.Second))
		failSnap.Store(false)

		if got := pt.AliveStatusBounded(time.Second); got != ProcessAlive {
			t.Fatalf("positive control: AliveStatus while root+child alive = %v, want ProcessAlive", got)
		}
		alive.Store(false)
		if got := pt.AliveStatusBounded(time.Second); got != ProcessDead {
			t.Fatalf("positive control: AliveStatus after root+child exited = %v, want ProcessDead", got)
		}
	})
}

// TestEighteenPriorPID verifies P1-5:
// Candidate with createTime=50 predating current root createTime=100 (PID reuse
// of an earlier parent!) MUST be rejected with childTerminated==0; positive
// control with candCT=120 >= rootCT=100 IS tracked and terminated!
func TestEighteenPriorPID(t *testing.T) {
	restoreWinHooks(t)

	const rootPID, oldCandPID, newChildPID = 13001, 13002, 13003
	rootH := syscall.Handle(0x5301)
	oldCandH := syscall.Handle(0x5302)
	newChildH := syscall.Handle(0x5303)
	rootCT := syscall.Filetime{LowDateTime: 100, HighDateTime: 1}
	oldCandCT := syscall.Filetime{LowDateTime: 50, HighDateTime: 1}
	newChildCT := syscall.Filetime{LowDateTime: 120, HighDateTime: 1}

	var oldTerminated atomic.Int32
	var newTerminated atomic.Int32
	var newChildDead atomic.Bool
	var rootDead atomic.Bool

	winCloseHandleFn = func(syscall.Handle) error { return nil }
	winDuplicateHandleFn = func(h syscall.Handle) (syscall.Handle, error) { return h, nil }
	winOpenProcessFn = func(da uint32, inherit bool, pid uint32) (syscall.Handle, error) {
		switch int(pid) {
		case oldCandPID:
			return oldCandH, nil
		case newChildPID:
			return newChildH, nil
		default:
			return 0, errInvalidParameter
		}
	}
	winGetProcessTimesFn = func(h syscall.Handle, ct, et, kt, ut *syscall.Filetime) error {
		switch h {
		case rootH:
			*ct = rootCT
			return nil
		case oldCandH:
			*ct = oldCandCT
			return nil
		case newChildH:
			*ct = newChildCT
			return nil
		default:
			return errors.New("unexpected handle")
		}
	}
	winWaitForSingleObjFn = func(h syscall.Handle, ms uint32) (uint32, error) {
		switch h {
		case rootH:
			if rootDead.Load() {
				return syscall.WAIT_OBJECT_0, nil
			}
			return waitTimeout, nil
		case newChildH:
			if newChildDead.Load() {
				return syscall.WAIT_OBJECT_0, nil
			}
			return waitTimeout, nil
		default:
			return waitTimeout, nil
		}
	}
	winTerminateProcessFn = func(h syscall.Handle, code uint32) error {
		switch h {
		case rootH:
			rootDead.Store(true)
		case oldCandH:
			oldTerminated.Add(1)
		case newChildH:
			newTerminated.Add(1)
			newChildDead.Store(true)
		}
		return nil
	}
	winTakeToolhelpFn = func(time.Time) (map[int][]int, error) {
		return map[int][]int{rootPID: {oldCandPID, newChildPID}}, nil
	}

	pt := &ProcessTree{
		pid:                rootPID,
		rootHandle:         rootH,
		rootCreateTime:     rootCT,
		hasRootCT:          true,
		descHandles:        make(map[int]windowsPinnedProc),
		branchGaps:         make(map[int]windowsBranchGap),
		unresolvedChildren: make(map[int]error),
	}

	confirmed, err := pt.KillBoundedConfirmed(time.Second)
	if !confirmed || err != nil {
		t.Fatalf("KillBoundedConfirmed = (%v, %v), want (true, nil)", confirmed, err)
	}
	if oldTerminated.Load() != 0 {
		t.Fatalf("P1-5 violated: predating candidate (CT=50 < rootCT=100) was terminated %d times!", oldTerminated.Load())
	}
	if newTerminated.Load() != 1 {
		t.Fatalf("P1-5 positive control failed: genuine child (CT=120 >= rootCT=100) terminated %d times, want 1", newTerminated.Load())
	}
}

// TestEighteenWindowsDeadlineBeforeGetProcessTimesAndAfterClose verifies P2-3:
//  1. Once the 16ms budget expires during WaitForSingleObject, GetProcessTimes
//     MUST NOT be invoked at all (0 calls!).
//  2. If CloseHandle delays past the 16ms budget, KillBoundedConfirmed MUST NOT
//     return confirmed=true and MUST return context.DeadlineExceeded!
func TestEighteenWindowsDeadlineBeforeGetProcessTimesAndAfterClose(t *testing.T) {
	t.Run("no-GetProcessTimes-after-budget-expired", func(t *testing.T) {
		restoreWinHooks(t)

		rootH := syscall.Handle(0x5401)
		rootCT := syscall.Filetime{LowDateTime: 100, HighDateTime: 1}
		var getTimesCalls atomic.Int32

		winCloseHandleFn = func(syscall.Handle) error { return nil }
		winDuplicateHandleFn = func(h syscall.Handle) (syscall.Handle, error) { return h, nil }
		winTakeToolhelpFn = func(time.Time) (map[int][]int, error) { return map[int][]int{}, nil }
		winWaitForSingleObjFn = func(syscall.Handle, uint32) (uint32, error) {
			time.Sleep(25 * time.Millisecond)
			return waitTimeout, nil
		}
		winGetProcessTimesFn = func(h syscall.Handle, ct, et, kt, ut *syscall.Filetime) error {
			getTimesCalls.Add(1)
			time.Sleep(80 * time.Millisecond)
			*ct = rootCT
			return nil
		}

		pt := &ProcessTree{
			pid:                14001,
			rootHandle:         rootH,
			rootCreateTime:     rootCT,
			hasRootCT:          true,
			descHandles:        make(map[int]windowsPinnedProc),
			branchGaps:         make(map[int]windowsBranchGap),
			unresolvedChildren: make(map[int]error),
		}

		start := time.Now()
		confirmed, err := pt.KillBoundedConfirmed(16 * time.Millisecond)
		elapsed := time.Since(start)
		if confirmed || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("P2-3: KillBoundedConfirmed = (%v, %v), want (false, DeadlineExceeded)", confirmed, err)
		}
		if getTimesCalls.Load() != 0 {
			t.Fatalf("P2-3 violated: GetProcessTimes was invoked %d times AFTER 16ms budget expired!", getTimesCalls.Load())
		}
		if elapsed > 80*time.Millisecond {
			t.Fatalf("P2-3: elapsed=%v exceeded bounded deadline", elapsed)
		}
	})

	t.Run("delayed-CloseHandle-never-returns-confirmed-true", func(t *testing.T) {
		restoreWinHooks(t)

		jobH := syscall.Handle(0x5501)
		winDuplicateHandleFn = func(h syscall.Handle) (syscall.Handle, error) { return h, nil }
		winTerminateJobObjFn = func(syscall.Handle, uint32) (bool, error) { return true, nil }
		winQueryJobAliveFn = func(syscall.Handle) (AliveStatus, error) { return ProcessDead, nil }
		winCloseHandleFn = func(syscall.Handle) error {
			time.Sleep(60 * time.Millisecond)
			return nil
		}

		pt := &ProcessTree{
			pid:                15001,
			job:                jobH,
			descHandles:        make(map[int]windowsPinnedProc),
			branchGaps:         make(map[int]windowsBranchGap),
			unresolvedChildren: make(map[int]error),
		}

		confirmed, err := pt.KillBoundedConfirmed(16 * time.Millisecond)
		if confirmed || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("P2-3 violated: delayed CloseHandle returned (%v, %v), want (false, DeadlineExceeded)", confirmed, err)
		}
	})
}
