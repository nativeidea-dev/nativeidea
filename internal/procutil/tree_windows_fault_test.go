//go:build windows

package procutil

import (
	"context"
	"errors"
	"os"
	"sync"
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
		waitWindowsBackgroundForTest()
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
			if !rootAlive.Load() {
				*et = syscall.Filetime{LowDateTime: 250, HighDateTime: 2}
			}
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
				if !alive.Load() {
					*et = syscall.Filetime{LowDateTime: 200, HighDateTime: 1}
				}
				return nil
			case childH:
				*ct = childCT
				if !alive.Load() {
					*et = syscall.Filetime{LowDateTime: 210, HighDateTime: 1}
				}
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

	// P1-3: Root exits FIRST (before any child was opened, with NO prior error!)
	// while live child C (ppid=rootPID) is still alive -> MUST traverse exited
	// root's retained [createTime, exitTime] interval, discover & track C, and
	// NEVER return dead=true or confirmed=true while C is alive!
	t.Run("no-prior-error", func(t *testing.T) {
		restoreWinHooks(t)

		const rootPID, childPID = 12501, 12502
		rootH := syscall.Handle(0x5251)
		childH := syscall.Handle(0x5252)
		rootCT := syscall.Filetime{LowDateTime: 100, HighDateTime: 1}
		rootET := syscall.Filetime{LowDateTime: 160, HighDateTime: 1}
		childCT := syscall.Filetime{LowDateTime: 120, HighDateTime: 1}

		var openChildCalls atomic.Int32
		var childAlive atomic.Bool
		childAlive.Store(true)

		winCloseHandleFn = func(syscall.Handle) error { return nil }
		winDuplicateHandleFn = func(h syscall.Handle) (syscall.Handle, error) { return h, nil }
		winOpenProcessFn = func(da uint32, inherit bool, pid uint32) (syscall.Handle, error) {
			if int(pid) == childPID {
				openChildCalls.Add(1)
				return childH, nil
			}
			return 0, errInvalidParameter
		}
		winGetProcessTimesFn = func(h syscall.Handle, ct, et, kt, ut *syscall.Filetime) error {
			switch h {
			case rootH:
				*ct = rootCT
				*et = rootET
				return nil
			case childH:
				*ct = childCT
				return nil
			default:
				return errors.New("unexpected handle")
			}
		}
		winWaitForSingleObjFn = func(h syscall.Handle, ms uint32) (uint32, error) {
			switch h {
			case rootH:
				return syscall.WAIT_OBJECT_0, nil // root already exited BEFORE any child opened!
			case childH:
				if childAlive.Load() {
					return waitTimeout, nil
				}
				return syscall.WAIT_OBJECT_0, nil
			default:
				return syscall.WAIT_OBJECT_0, nil
			}
		}
		winTerminateProcessFn = func(h syscall.Handle, code uint32) error {
			// Simulate child surviving/refusing kill so confirmed MUST be false while alive.
			if h == childH {
				return errors.New("access denied terminating child")
			}
			return nil
		}
		winTakeToolhelpFn = func(time.Time) (map[int][]int, error) {
			return map[int][]int{rootPID: {childPID}}, nil
		}

		pt := &ProcessTree{
			pid:                rootPID,
			rootHandle:         rootH,
			rootCreateTime:     rootCT,
			hasRootCT:          true,
			descHandles:        make(map[int]windowsPinnedProc),
			branchGaps:         make(map[int]windowsBranchGap),
			exitedParents:      make(map[int]windowsParentLifetime),
			unresolvedChildren: make(map[int]error),
		}

		if got := pt.AliveStatusBounded(time.Second); got != ProcessAlive {
			t.Fatalf("P1-3 violated (no-prior-error): AliveStatusBounded = %v, want ProcessAlive (openChild=%d)", got, openChildCalls.Load())
		}
		if openChildCalls.Load() == 0 {
			t.Fatal("P1-3 violated (no-prior-error): exited root was not traversed (openChild=0)")
		}
		confirmed, killErr := pt.KillBoundedConfirmed(80 * time.Millisecond)
		if confirmed || killErr == nil {
			t.Fatalf("P1-3 violated (no-prior-error): KillBoundedConfirmed = (%v, %v), want (false, non-nil) while live child survived", confirmed, killErr)
		}
	})

	// P1-3: If an exited parent's exitTime is unavailable, preserve ProcessUnknown!
	t.Run("exited-parent-missing-exit-time-preserves-unknown", func(t *testing.T) {
		restoreWinHooks(t)

		const rootPID = 12601
		rootH := syscall.Handle(0x5261)
		rootCT := syscall.Filetime{LowDateTime: 100, HighDateTime: 1}

		winCloseHandleFn = func(syscall.Handle) error { return nil }
		winDuplicateHandleFn = func(h syscall.Handle) (syscall.Handle, error) { return h, nil }
		winGetProcessTimesFn = func(h syscall.Handle, ct, et, kt, ut *syscall.Filetime) error {
			*ct = rootCT
			// *et intentionally left zero (exitTime unavailable)
			return nil
		}
		winWaitForSingleObjFn = func(syscall.Handle, uint32) (uint32, error) {
			return syscall.WAIT_OBJECT_0, nil
		}
		winTakeToolhelpFn = func(time.Time) (map[int][]int, error) {
			return map[int][]int{}, nil
		}

		pt := &ProcessTree{
			pid:                rootPID,
			rootHandle:         rootH,
			rootCreateTime:     rootCT,
			hasRootCT:          true,
			descHandles:        make(map[int]windowsPinnedProc),
			branchGaps:         make(map[int]windowsBranchGap),
			exitedParents:      make(map[int]windowsParentLifetime),
			unresolvedChildren: make(map[int]error),
		}

		if got := pt.AliveStatusBounded(time.Second); got != ProcessUnknown {
			t.Fatalf("P1-3 violated: missing exitTime on exited root yielded %v, want ProcessUnknown", got)
		}
		if confirmed, err := pt.KillBoundedConfirmed(time.Second); confirmed || err == nil {
			t.Fatalf("P1-3 violated: missing exitTime KillBoundedConfirmed = (%v, %v), want (false, non-nil)", confirmed, err)
		}
	})
}

// TestNineteenLateBranch verifies P1-3:
// An earlier successful snapshot (scanStartSeq=1) that arrives LATE MUST NOT
// clear a branch error gap recorded by a newer failed snapshot (gapSeq=2)!
func TestNineteenLateBranch(t *testing.T) {
	restoreWinHooks(t)

	const rootPID = 16001
	rootH := syscall.Handle(0x5601)
	rootCT := syscall.Filetime{LowDateTime: 100, HighDateTime: 1}
	rootET := syscall.Filetime{LowDateTime: 200, HighDateTime: 1}

	var rootAlive atomic.Bool
	rootAlive.Store(true)
	var snapCall atomic.Int32
	earlyEntered := make(chan struct{})
	releaseEarly := make(chan struct{})

	winCloseHandleFn = func(syscall.Handle) error { return nil }
	winDuplicateHandleFn = func(h syscall.Handle) (syscall.Handle, error) { return h, nil }
	winGetProcessTimesFn = func(h syscall.Handle, ct, et, kt, ut *syscall.Filetime) error {
		*ct = rootCT
		if !rootAlive.Load() {
			*et = rootET
		}
		return nil
	}
	winWaitForSingleObjFn = func(syscall.Handle, uint32) (uint32, error) {
		if rootAlive.Load() {
			return waitTimeout, nil
		}
		return syscall.WAIT_OBJECT_0, nil
	}
	winTakeToolhelpFn = func(time.Time) (map[int][]int, error) {
		n := snapCall.Add(1)
		if n == 1 {
			close(earlyEntered)
			<-releaseEarly
			return map[int][]int{rootPID: {}}, nil
		}
		if n == 2 {
			return nil, errors.New("newer Toolhelp failure at gapSeq=2")
		}
		return map[int][]int{rootPID: {}}, nil
	}

	pt := &ProcessTree{
		pid:                rootPID,
		rootHandle:         rootH,
		rootCreateTime:     rootCT,
		hasRootCT:          true,
		descHandles:        make(map[int]windowsPinnedProc),
		branchGaps:         make(map[int]windowsBranchGap),
		exitedParents:      make(map[int]windowsParentLifetime),
		unresolvedChildren: make(map[int]error),
	}

	// Start early scan (scanStartSeq=1), wait until it enters Toolhelp.
	earlyDone := make(chan error, 1)
	go func() {
		earlyDone <- pt.snapshotDescendantsBounded(time.Now().Add(2 * time.Second))
	}()
	<-earlyEntered

	// Run newer scan (scanStartSeq=2) which FAILS and records gapSeq > 1!
	if err := pt.snapshotDescendantsBounded(time.Now().Add(time.Second)); err == nil {
		t.Fatal("expected newer scan to fail")
	}

	// Now let early scan (scanStartSeq=1) finish LATE — it MUST NOT clear the newer gap!
	close(releaseEarly)
	<-earlyDone

	// Root now exits; because the newer gap was preserved, AliveStatusBounded
	// MUST return ProcessUnknown and KillBoundedConfirmed MUST return confirmed=false!
	rootAlive.Store(false)
	if got := pt.AliveStatusBounded(time.Second); got != ProcessUnknown {
		t.Fatalf("P1-3 violated (late-branch): AliveStatusBounded = %v, want ProcessUnknown", got)
	}
	if confirmed, err := pt.KillBoundedConfirmed(time.Second); confirmed || err == nil {
		t.Fatalf("P1-3 violated (late-branch): KillBoundedConfirmed = (%v, %v), want (false, non-nil)", confirmed, err)
	}
}

// TestNineteenLifetime verifies P1-4:
//   - stale-child-pid: Between Toolhelp snapshot #1 and OpenProcess(candPID), the
//     child exits and its PID is recycled by an unrelated process with a DIFFERENT
//     ppid whose createTime happens to fall inside [rootCT, rootET]. Post-open
//     re-verification while holding hCand MUST reject it with cKills==0 and
//     confirmed==false (and ProcessUnknown)!
//   - positive-control: Post-open re-verification confirms ppid==rootPID and valid
//     lifetime -> child IS pinned, terminated (cKills==1), and confirmed==true!
func TestNineteenLifetime(t *testing.T) {
	t.Run("stale-child-pid", func(t *testing.T) {
		restoreWinHooks(t)

		const rootPID, candPID, otherParentPID = 17001, 17002, 17999
		rootH := syscall.Handle(0x5701)
		candH := syscall.Handle(0x5702)
		rootCT := syscall.Filetime{LowDateTime: 100, HighDateTime: 1}
		rootET := syscall.Filetime{LowDateTime: 200, HighDateTime: 1}
		// Unrelated reused process happened to start at 150, inside [100, 200]!
		reusedCT := syscall.Filetime{LowDateTime: 150, HighDateTime: 1}

		var pidReused atomic.Bool
		var cKills atomic.Int32
		var rootDead atomic.Bool

		winCloseHandleFn = func(syscall.Handle) error { return nil }
		winDuplicateHandleFn = func(h syscall.Handle) (syscall.Handle, error) { return h, nil }
		winOpenProcessFn = func(da uint32, inherit bool, pid uint32) (syscall.Handle, error) {
			if int(pid) == candPID {
				// Simulate PID reuse happening right before OpenProcess!
				pidReused.Store(true)
				return candH, nil
			}
			return 0, errInvalidParameter
		}
		winGetProcessTimesFn = func(h syscall.Handle, ct, et, kt, ut *syscall.Filetime) error {
			switch h {
			case rootH:
				*ct = rootCT
				if rootDead.Load() {
					*et = rootET
				}
				return nil
			case candH:
				*ct = reusedCT
				return nil
			default:
				return errors.New("unexpected handle")
			}
		}
		winWaitForSingleObjFn = func(h syscall.Handle, ms uint32) (uint32, error) {
			if h == rootH && rootDead.Load() {
				return syscall.WAIT_OBJECT_0, nil
			}
			return waitTimeout, nil
		}
		winTerminateProcessFn = func(h syscall.Handle, code uint32) error {
			if h == rootH {
				rootDead.Store(true)
			}
			if h == candH {
				cKills.Add(1)
			}
			return nil
		}
		winTakeToolhelpFn = func(time.Time) (map[int][]int, error) {
			if !pidReused.Load() {
				return map[int][]int{rootPID: {candPID}}, nil
			}
			// Post-open snapshot while hCand is pinned reveals candPID now has otherParentPID!
			return map[int][]int{otherParentPID: {candPID}}, nil
		}

		pt := &ProcessTree{
			pid:                rootPID,
			rootHandle:         rootH,
			rootCreateTime:     rootCT,
			hasRootCT:          true,
			descHandles:        make(map[int]windowsPinnedProc),
			branchGaps:         make(map[int]windowsBranchGap),
			exitedParents:      make(map[int]windowsParentLifetime),
			unresolvedChildren: make(map[int]error),
		}

		confirmed, err := pt.KillBoundedConfirmed(time.Second)
		if cKills.Load() != 0 {
			t.Fatalf("P1-4 violated (stale-child-pid): terminated recycled unrelated process %d times (want 0)!", cKills.Load())
		}
		if confirmed || err == nil {
			t.Fatalf("P1-4 violated (stale-child-pid): KillBoundedConfirmed = (%v, %v), want (false, non-nil)", confirmed, err)
		}
		if got := pt.AliveStatusBounded(time.Second); got != ProcessUnknown {
			t.Fatalf("P1-4 violated (stale-child-pid): AliveStatusBounded = %v, want ProcessUnknown", got)
		}
	})

	t.Run("positive-control-verified-child", func(t *testing.T) {
		restoreWinHooks(t)

		const rootPID, childPID = 17101, 17102
		rootH := syscall.Handle(0x5711)
		childH := syscall.Handle(0x5712)
		rootCT := syscall.Filetime{LowDateTime: 100, HighDateTime: 1}
		rootET := syscall.Filetime{LowDateTime: 200, HighDateTime: 1}
		childCT := syscall.Filetime{LowDateTime: 130, HighDateTime: 1}
		childET := syscall.Filetime{LowDateTime: 210, HighDateTime: 1}

		var cKills atomic.Int32
		var rootDead atomic.Bool
		var childDead atomic.Bool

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
				if rootDead.Load() {
					*et = rootET
				}
				return nil
			case childH:
				*ct = childCT
				if childDead.Load() {
					*et = childET
				}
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
			case childH:
				if childDead.Load() {
					return syscall.WAIT_OBJECT_0, nil
				}
				return waitTimeout, nil
			default:
				return syscall.WAIT_OBJECT_0, nil
			}
		}
		winTerminateProcessFn = func(h syscall.Handle, code uint32) error {
			switch h {
			case rootH:
				rootDead.Store(true)
			case childH:
				cKills.Add(1)
				childDead.Store(true)
			}
			return nil
		}
		winTakeToolhelpFn = func(time.Time) (map[int][]int, error) {
			return map[int][]int{rootPID: {childPID}}, nil
		}

		pt := &ProcessTree{
			pid:                rootPID,
			rootHandle:         rootH,
			rootCreateTime:     rootCT,
			hasRootCT:          true,
			descHandles:        make(map[int]windowsPinnedProc),
			branchGaps:         make(map[int]windowsBranchGap),
			exitedParents:      make(map[int]windowsParentLifetime),
			unresolvedChildren: make(map[int]error),
		}

		confirmed, err := pt.KillBoundedConfirmed(time.Second)
		if !confirmed || err != nil {
			t.Fatalf("P1-4 positive control: KillBoundedConfirmed = (%v, %v), want (true, nil)", confirmed, err)
		}
		if cKills.Load() != 1 {
			t.Fatalf("P1-4 positive control: cKills = %d, want 1", cKills.Load())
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
			if rootDead.Load() {
				*et = syscall.Filetime{LowDateTime: 200, HighDateTime: 1}
			}
			return nil
		case oldCandH:
			*ct = oldCandCT
			return nil
		case newChildH:
			*ct = newChildCT
			if newChildDead.Load() {
				*et = syscall.Filetime{LowDateTime: 210, HighDateTime: 1}
			}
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

// TestNineteenWindowsCloseHandleErrorsAndBudget verifies P2-1 and P2-2:
//  1. If ANY CloseHandle call fails (e.g. 3 of 4 succeed, 1 fails),
//     KillBoundedConfirmed MUST aggregate the error and NEVER return
//     confirmed=true, err=nil!
//  2. Under a 16ms foreground budget with a 65ms blocking CloseHandle,
//     foreground MUST return promptly (<45ms) with confirmed=false and
//     context.DeadlineExceeded, AND every handle MUST be closed AT MOST ONCE
//     (zero double-close, zero DATA RACE under -race!).
func TestNineteenWindowsCloseHandleErrorsAndBudget(t *testing.T) {
	t.Run("partial-close-error-prevents-confirmed-true", func(t *testing.T) {
		restoreWinHooks(t)

		const rootPID, c1PID, c2PID, c3PID = 18001, 18002, 18003, 18004
		rootH := syscall.Handle(0x5801)
		c1H := syscall.Handle(0x5802)
		c2H := syscall.Handle(0x5803)
		c3H := syscall.Handle(0x5804)
		ctBase := syscall.Filetime{LowDateTime: 100, HighDateTime: 1}
		etBase := syscall.Filetime{LowDateTime: 200, HighDateTime: 1}

		closeErrSentinel := errors.New("CloseHandle failed on 4th handle")
		var closedOK atomic.Int32

		winDuplicateHandleFn = func(h syscall.Handle) (syscall.Handle, error) { return h, nil }
		winTakeToolhelpFn = func(time.Time) (map[int][]int, error) { return map[int][]int{}, nil }
		winGetProcessTimesFn = func(h syscall.Handle, ct, et, kt, ut *syscall.Filetime) error {
			*ct = ctBase
			*et = etBase
			return nil
		}
		winWaitForSingleObjFn = func(syscall.Handle, uint32) (uint32, error) {
			return syscall.WAIT_OBJECT_0, nil
		}
		winCloseHandleFn = func(h syscall.Handle) error {
			if h == c3H {
				return closeErrSentinel
			}
			closedOK.Add(1)
			return nil
		}

		pt := &ProcessTree{
			pid:            rootPID,
			rootHandle:     rootH,
			rootCreateTime: ctBase,
			hasRootCT:      true,
			descHandles: map[int]windowsPinnedProc{
				c1PID: {handle: c1H, createTime: ctBase, hasCT: true},
				c2PID: {handle: c2H, createTime: ctBase, hasCT: true},
				c3PID: {handle: c3H, createTime: ctBase, hasCT: true},
			},
			branchGaps:         make(map[int]windowsBranchGap),
			exitedParents:      make(map[int]windowsParentLifetime),
			unresolvedChildren: make(map[int]error),
		}

		confirmed, err := pt.KillBoundedConfirmed(time.Second)
		if confirmed || !errors.Is(err, closeErrSentinel) {
			t.Fatalf("P2-1 violated: partial CloseHandle error returned (%v, %v), want (false, wrapping closeErrSentinel)", confirmed, err)
		}
		if closedOK.Load() < 3 {
			t.Fatalf("expected remaining handles to be closed, closedOK=%d", closedOK.Load())
		}
	})

	t.Run("blocking-close-16ms-foreground-budget-no-double-close", func(t *testing.T) {
		restoreWinHooks(t)

		jobH := syscall.Handle(0x5901)
		rootH := syscall.Handle(0x5902)
		var jobCloses atomic.Int32
		var rootCloses atomic.Int32

		winDuplicateHandleFn = func(h syscall.Handle) (syscall.Handle, error) { return h, nil }
		winTerminateJobObjFn = func(syscall.Handle, uint32) (bool, error) { return true, nil }
		winQueryJobAliveFn = func(syscall.Handle) (AliveStatus, error) { return ProcessDead, nil }
		winWaitForSingleObjFn = func(syscall.Handle, uint32) (uint32, error) { return syscall.WAIT_OBJECT_0, nil }
		winCloseHandleFn = func(h syscall.Handle) error {
			time.Sleep(65 * time.Millisecond)
			switch h {
			case jobH:
				jobCloses.Add(1)
			case rootH:
				rootCloses.Add(1)
			}
			return nil
		}

		pt := &ProcessTree{
			pid:                18101,
			job:                jobH,
			rootHandle:         rootH,
			rootCreateTime:     syscall.Filetime{LowDateTime: 100, HighDateTime: 1},
			hasRootCT:          true,
			descHandles:        make(map[int]windowsPinnedProc),
			branchGaps:         make(map[int]windowsBranchGap),
			exitedParents:      make(map[int]windowsParentLifetime),
			unresolvedChildren: make(map[int]error),
		}

		start := time.Now()
		confirmed, err := pt.KillBoundedConfirmed(16 * time.Millisecond)
		elapsed := time.Since(start)
		if confirmed || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("P2-1 violated: blocking CloseHandle returned (%v, %v), want (false, DeadlineExceeded)", confirmed, err)
		}
		if elapsed >= 45*time.Millisecond {
			t.Fatalf("P2-1 violated: foreground blocked for %v under 16ms budget (65ms CloseHandle)", elapsed)
		}

		// Drain background closer and verify ZERO double-close!
		waitWindowsBackgroundForTest()
		if jobCloses.Load() != 1 || rootCloses.Load() != 1 {
			t.Fatalf("P2-1 violated: expected exactly 1 close per handle (no double-close), got job=%d root=%d", jobCloses.Load(), rootCloses.Load())
		}
	})
}

// TestTwentyTransitions verifies P1-3:
//   - after-table: Toolhelp snapshot #1 is taken while root is still alive;
//     AFTER snapshot #1 returns, root spawns child and exits. The first query
//     MUST perform a mandatory post-exit full Toolhelp rescan, discover child,
//     and NEVER return Dead / confirmed=true while child is alive!
//   - first-mid-exit: Intermediate parent `mid` exits BEFORE its first
//     OpenProcess (returning ERROR_INVALID_PARAMETER = 87) while grandchild `gc`
//     is alive. MUST record an explicit unresolved subtree gap and return
//     ProcessUnknown / confirmed=false with ZERO blind kills on `gc`!
func TestTwentyTransitions(t *testing.T) {
	t.Run("after-table", func(t *testing.T) {
		restoreWinHooks(t)

		const (
			rootPID  = 21001
			childPID = 21002
		)
		rootH := syscall.Handle(0x9101)
		childH := syscall.Handle(0x9102)
		rootCT := syscall.Filetime{LowDateTime: 100, HighDateTime: 1}
		childCT := syscall.Filetime{LowDateTime: 150, HighDateTime: 1}
		rootET := syscall.Filetime{LowDateTime: 200, HighDateTime: 1}

		var rootAlive atomic.Bool
		rootAlive.Store(true)
		var childSpawned atomic.Bool
		var childAlive atomic.Bool
		childAlive.Store(true)
		var snapNum atomic.Int32

		winCloseHandleFn = func(syscall.Handle) error { return nil }
		winDuplicateHandleFn = func(h syscall.Handle) (syscall.Handle, error) { return h, nil }
		winTerminateProcessFn = func(h syscall.Handle, _ uint32) error {
			if h == childH {
				childAlive.Store(false)
			}
			return nil
		}
		winOpenProcessFn = func(da uint32, inherit bool, pid uint32) (syscall.Handle, error) {
			if int(pid) == childPID && childSpawned.Load() {
				return childH, nil
			}
			return 0, errInvalidParameter
		}
		winGetProcessTimesFn = func(h syscall.Handle, ct, et, kt, ut *syscall.Filetime) error {
			switch h {
			case rootH:
				*ct = rootCT
				if !rootAlive.Load() {
					*et = rootET
				}
				return nil
			case childH:
				*ct = childCT
				if !childAlive.Load() {
					*et = syscall.Filetime{LowDateTime: 300, HighDateTime: 1}
				}
				return nil
			default:
				return errInvalidParameter
			}
		}
		winWaitForSingleObjFn = func(h syscall.Handle, _ uint32) (uint32, error) {
			switch h {
			case rootH:
				if rootAlive.Load() {
					return waitTimeout, nil
				}
				return syscall.WAIT_OBJECT_0, nil
			case childH:
				if childAlive.Load() {
					return waitTimeout, nil
				}
				return syscall.WAIT_OBJECT_0, nil
			default:
				return syscall.WAIT_OBJECT_0, nil
			}
		}
		winTakeToolhelpFn = func(time.Time) (map[int][]int, error) {
			n := snapNum.Add(1)
			if n == 1 {
				// Snapshot #1 runs while root is alive (0 children), then
				// right AFTER snapshot #1 root spawns child and exits!
				childSpawned.Store(true)
				rootAlive.Store(false)
				return map[int][]int{rootPID: {}}, nil
			}
			// Post-exit rescan snapshot #2+ sees child under rootPID!
			return map[int][]int{rootPID: {childPID}}, nil
		}

		pt := &ProcessTree{
			pid:                rootPID,
			rootHandle:         rootH,
			rootCreateTime:     rootCT,
			hasRootCT:          true,
			descHandles:        make(map[int]windowsPinnedProc),
			branchGaps:         make(map[int]windowsBranchGap),
			exitedParents:      make(map[int]windowsParentLifetime),
			unresolvedChildren: make(map[int]error),
		}

		if got := pt.AliveStatusBounded(time.Second); got != ProcessAlive {
			t.Fatalf("P1-3 violated (after-table): AliveStatusBounded = %v, want ProcessAlive (snaps=%d)", got, snapNum.Load())
		}
		if snapNum.Load() < 2 {
			t.Fatalf("P1-3 violated (after-table): expected mandatory post-exit rescan (>=2 snapshots), got %d", snapNum.Load())
		}
	})

	t.Run("first-mid-exit", func(t *testing.T) {
		restoreWinHooks(t)

		const (
			rootPID = 22001
			midPID  = 22002
			gcPID   = 22003
		)
		rootH := syscall.Handle(0x9201)
		gcH := syscall.Handle(0x9203)
		rootCT := syscall.Filetime{LowDateTime: 100, HighDateTime: 1}
		rootET := syscall.Filetime{LowDateTime: 200, HighDateTime: 1}
		gcCT := syscall.Filetime{LowDateTime: 160, HighDateTime: 1}

		var gcTerminated atomic.Int32

		winCloseHandleFn = func(syscall.Handle) error { return nil }
		winDuplicateHandleFn = func(h syscall.Handle) (syscall.Handle, error) { return h, nil }
		winTerminateProcessFn = func(h syscall.Handle, _ uint32) error {
			if h == gcH {
				gcTerminated.Add(1)
			}
			return nil
		}
		winOpenProcessFn = func(da uint32, inherit bool, pid uint32) (syscall.Handle, error) {
			switch int(pid) {
			case midPID:
				// Intermediate parent exited BEFORE its first OpenProcess -> error 87!
				return 0, errInvalidParameter
			case gcPID:
				return gcH, nil
			default:
				return 0, errInvalidParameter
			}
		}
		winGetProcessTimesFn = func(h syscall.Handle, ct, et, kt, ut *syscall.Filetime) error {
			switch h {
			case rootH:
				*ct = rootCT
				*et = rootET
				return nil
			case gcH:
				*ct = gcCT
				return nil
			default:
				return errInvalidParameter
			}
		}
		winWaitForSingleObjFn = func(h syscall.Handle, _ uint32) (uint32, error) {
			if h == rootH {
				return syscall.WAIT_OBJECT_0, nil
			}
			if h == gcH {
				return waitTimeout, nil // grandchild is STILL ALIVE!
			}
			return syscall.WAIT_OBJECT_0, nil
		}
		winTakeToolhelpFn = func(time.Time) (map[int][]int, error) {
			return map[int][]int{
				rootPID: {midPID},
				midPID:  {gcPID},
			}, nil
		}

		pt := &ProcessTree{
			pid:                rootPID,
			rootHandle:         rootH,
			rootCreateTime:     rootCT,
			hasRootCT:          true,
			descHandles:        make(map[int]windowsPinnedProc),
			branchGaps:         make(map[int]windowsBranchGap),
			exitedParents:      make(map[int]windowsParentLifetime),
			unresolvedChildren: make(map[int]error),
		}

		if got := pt.AliveStatusBounded(time.Second); got != ProcessUnknown {
			t.Fatalf("P1-3 violated (first-mid-exit): AliveStatusBounded = %v, want ProcessUnknown", got)
		}
		confirmed, err := pt.KillBoundedConfirmed(time.Second)
		if confirmed || err == nil {
			t.Fatalf("P1-3 violated (first-mid-exit): KillBoundedConfirmed = (%v, %v), want (false, non-nil)", confirmed, err)
		}
		if gcTerminated.Load() != 0 {
			t.Fatalf("P1-3 violated (first-mid-exit): blindly terminated unverified grandchild %d times (want 0)", gcTerminated.Load())
		}
	})
}

// TestTwentyWindowsSixBlockingHooks16msBudgetAndCloseError verifies P2-2:
//   - All 6 potentially blocking hook types (snapshot, open, query, terminate,
//     wait, close) sleeping 65ms under a 16ms budget MUST return promptly in the
//     foreground (< 40ms, never 65ms!) with confirmed=false / DeadlineExceeded
//     (or ProcessUnknown) and zero -race issues!
//   - A post-timeout background CloseHandle error MUST be saved and returned by
//     subsequent pt.Close()!
func TestTwentyWindowsSixBlockingHooks16msBudgetAndCloseError(t *testing.T) {
	const (
		budget   = 16 * time.Millisecond
		blockDur = 65 * time.Millisecond
		maxFG    = 45 * time.Millisecond
	)

	newPT := func(useJob bool) *ProcessTree {
		pt := &ProcessTree{
			pid:                23001,
			rootHandle:         syscall.Handle(0x9301),
			rootCreateTime:     syscall.Filetime{LowDateTime: 100, HighDateTime: 1},
			hasRootCT:          true,
			descHandles:        make(map[int]windowsPinnedProc),
			branchGaps:         make(map[int]windowsBranchGap),
			exitedParents:      make(map[int]windowsParentLifetime),
			unresolvedChildren: make(map[int]error),
		}
		if useJob {
			pt.job = syscall.Handle(0x9300)
		}
		return pt
	}

	t.Run("snapshot", func(t *testing.T) {
		restoreWinHooks(t)
		winCloseHandleFn = func(syscall.Handle) error { return nil }
		winDuplicateHandleFn = func(h syscall.Handle) (syscall.Handle, error) { return h, nil }
		winTakeToolhelpFn = func(time.Time) (map[int][]int, error) {
			time.Sleep(blockDur)
			return map[int][]int{}, nil
		}
		pt := newPT(false)
		start := time.Now()
		confirmed, err := pt.KillBoundedConfirmed(budget)
		elapsed := time.Since(start)
		if confirmed || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("snapshot: got (%v, %v), want (false, DeadlineExceeded)", confirmed, err)
		}
		if elapsed >= maxFG {
			t.Fatalf("snapshot: foreground blocked %v >= %v", elapsed, maxFG)
		}
	})

	t.Run("open", func(t *testing.T) {
		restoreWinHooks(t)
		winCloseHandleFn = func(syscall.Handle) error { return nil }
		winDuplicateHandleFn = func(h syscall.Handle) (syscall.Handle, error) { return h, nil }
		winWaitForSingleObjFn = func(syscall.Handle, uint32) (uint32, error) { return waitTimeout, nil }
		winGetProcessTimesFn = func(_ syscall.Handle, ct, et, kt, ut *syscall.Filetime) error {
			*ct = syscall.Filetime{LowDateTime: 100, HighDateTime: 1}
			return nil
		}
		winTakeToolhelpFn = func(time.Time) (map[int][]int, error) {
			return map[int][]int{23001: {23002}}, nil
		}
		winOpenProcessFn = func(uint32, bool, uint32) (syscall.Handle, error) {
			time.Sleep(blockDur)
			return syscall.Handle(0x9302), nil
		}
		pt := newPT(false)
		start := time.Now()
		confirmed, err := pt.KillBoundedConfirmed(budget)
		elapsed := time.Since(start)
		if confirmed || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("open: got (%v, %v), want (false, DeadlineExceeded)", confirmed, err)
		}
		if elapsed >= maxFG {
			t.Fatalf("open: foreground blocked %v >= %v", elapsed, maxFG)
		}
	})

	t.Run("query", func(t *testing.T) {
		restoreWinHooks(t)
		winCloseHandleFn = func(syscall.Handle) error { return nil }
		winDuplicateHandleFn = func(h syscall.Handle) (syscall.Handle, error) { return h, nil }
		winWaitForSingleObjFn = func(syscall.Handle, uint32) (uint32, error) { return waitTimeout, nil }
		winTakeToolhelpFn = func(time.Time) (map[int][]int, error) { return map[int][]int{}, nil }
		winGetProcessTimesFn = func(_ syscall.Handle, ct, et, kt, ut *syscall.Filetime) error {
			time.Sleep(blockDur)
			*ct = syscall.Filetime{LowDateTime: 100, HighDateTime: 1}
			return nil
		}
		pt := newPT(false)
		start := time.Now()
		confirmed, err := pt.KillBoundedConfirmed(budget)
		elapsed := time.Since(start)
		if confirmed || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("query: got (%v, %v), want (false, DeadlineExceeded)", confirmed, err)
		}
		if elapsed >= maxFG {
			t.Fatalf("query: foreground blocked %v >= %v", elapsed, maxFG)
		}
	})

	t.Run("terminate", func(t *testing.T) {
		restoreWinHooks(t)
		winCloseHandleFn = func(syscall.Handle) error { return nil }
		winDuplicateHandleFn = func(h syscall.Handle) (syscall.Handle, error) { return h, nil }
		winWaitForSingleObjFn = func(syscall.Handle, uint32) (uint32, error) { return waitTimeout, nil }
		winTakeToolhelpFn = func(time.Time) (map[int][]int, error) { return map[int][]int{}, nil }
		winGetProcessTimesFn = func(_ syscall.Handle, ct, et, kt, ut *syscall.Filetime) error {
			*ct = syscall.Filetime{LowDateTime: 100, HighDateTime: 1}
			return nil
		}
		winTerminateProcessFn = func(syscall.Handle, uint32) error {
			time.Sleep(blockDur)
			return nil
		}
		pt := newPT(false)
		start := time.Now()
		confirmed, err := pt.KillBoundedConfirmed(budget)
		elapsed := time.Since(start)
		if confirmed || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("terminate: got (%v, %v), want (false, DeadlineExceeded)", confirmed, err)
		}
		if elapsed >= maxFG {
			t.Fatalf("terminate: foreground blocked %v >= %v", elapsed, maxFG)
		}
	})

	t.Run("wait", func(t *testing.T) {
		restoreWinHooks(t)
		winCloseHandleFn = func(syscall.Handle) error { return nil }
		winDuplicateHandleFn = func(h syscall.Handle) (syscall.Handle, error) { return h, nil }
		winTakeToolhelpFn = func(time.Time) (map[int][]int, error) { return map[int][]int{}, nil }
		winGetProcessTimesFn = func(_ syscall.Handle, ct, et, kt, ut *syscall.Filetime) error {
			*ct = syscall.Filetime{LowDateTime: 100, HighDateTime: 1}
			return nil
		}
		winWaitForSingleObjFn = func(syscall.Handle, uint32) (uint32, error) {
			time.Sleep(blockDur)
			return waitTimeout, nil
		}
		pt := newPT(false)
		start := time.Now()
		confirmed, err := pt.KillBoundedConfirmed(budget)
		elapsed := time.Since(start)
		if confirmed || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("wait: got (%v, %v), want (false, DeadlineExceeded)", confirmed, err)
		}
		if elapsed >= maxFG {
			t.Fatalf("wait: foreground blocked %v >= %v", elapsed, maxFG)
		}
	})

	t.Run("close-and-propagate-bg-close-err", func(t *testing.T) {
		restoreWinHooks(t)
		errCloseBoom := errors.New("post-timeout CloseHandle boom")
		winDuplicateHandleFn = func(h syscall.Handle) (syscall.Handle, error) { return h, nil }
		winTerminateJobObjFn = func(syscall.Handle, uint32) (bool, error) { return true, nil }
		winQueryJobAliveFn = func(syscall.Handle) (AliveStatus, error) { return ProcessDead, nil }
		winWaitForSingleObjFn = func(syscall.Handle, uint32) (uint32, error) { return syscall.WAIT_OBJECT_0, nil }
		var firstClose atomic.Bool
		winCloseHandleFn = func(h syscall.Handle) error {
			if firstClose.CompareAndSwap(false, true) {
				time.Sleep(blockDur)
				return errCloseBoom
			}
			return nil
		}

		pt := newPT(true)
		start := time.Now()
		confirmed, err := pt.KillBoundedConfirmed(budget)
		elapsed := time.Since(start)
		if confirmed || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("close: got (%v, %v), want (false, DeadlineExceeded)", confirmed, err)
		}
		if elapsed >= maxFG {
			t.Fatalf("close: foreground blocked %v >= %v", elapsed, maxFG)
		}

		// Subsequent pt.Close() MUST return the saved post-timeout background close error!
		closeErr := pt.Close()
		if !errors.Is(closeErr, errCloseBoom) {
			t.Fatalf("P2-2 violated: pt.Close() = %v, want errors.Is(_, errCloseBoom)", closeErr)
		}
	})
}

// TestTwentyOneLastWindow verifies P1-3:
// When a tracked parent (root OR known child) is still alive during the initial
// Toolhelp snapshot, then spawns a child/grandchild and exits naturally BEFORE
// the final Wait confirms exit, BOTH AliveStatusBounded and KillBoundedConfirmed
// MUST trigger a mandatory post-exit full Toolhelp rescan covering that parent's
// final [createTime, exitTime] and MUST NOT return Dead / confirmed=true while
// the late-spawned descendant is alive!
func TestTwentyOneLastWindow(t *testing.T) {
	t.Run("late-root", func(t *testing.T) {
		for _, op := range []string{"alive", "kill"} {
			t.Run(op, func(t *testing.T) {
				restoreWinHooks(t)
				const (
					rootPID  = 61001
					childPID = 61002
					rootH    = syscall.Handle(0x6101)
					childH   = syscall.Handle(0x6102)
				)
				rootCT := syscall.Filetime{LowDateTime: 100, HighDateTime: 1}
				rootET := syscall.Filetime{LowDateTime: 250, HighDateTime: 1}
				childCT := syscall.Filetime{LowDateTime: 220, HighDateTime: 1}

				var snapCount atomic.Int32
				var rootDead atomic.Bool
				var childKilled atomic.Bool

				winTakeToolhelpFn = func(time.Time) (map[int][]int, error) {
					n := snapCount.Add(1)
					if n == 1 {
						// Initial snapshot while root is STILL alive (child not yet spawned).
						return map[int][]int{}, nil
					}
					// Post-exit snapshot: child was spawned before root exited!
					return map[int][]int{rootPID: {childPID}}, nil
				}
				winOpenProcessFn = func(_ uint32, _ bool, pid uint32) (syscall.Handle, error) {
					if int(pid) == childPID {
						return childH, nil
					}
					return 0, errInvalidParameter
				}
				var waitCalls atomic.Int32
				winWaitForSingleObjFn = func(h syscall.Handle, _ uint32) (uint32, error) {
					switch h {
					case rootH:
						// First Wait (inside initial snapshot) sees root alive,
						// then root spawns child and exits naturally BEFORE final Wait!
						if waitCalls.Add(1) == 1 {
							return waitTimeout, nil
						}
						rootDead.Store(true)
						return syscall.WAIT_OBJECT_0, nil
					case childH:
						if childKilled.Load() {
							return syscall.WAIT_OBJECT_0, nil
						}
						return waitTimeout, nil
					default:
						return syscall.WAIT_OBJECT_0, nil
					}
				}
				winGetProcessTimesFn = func(h syscall.Handle, ct, et, kt, ut *syscall.Filetime) error {
					switch h {
					case rootH:
						*ct = rootCT
						if rootDead.Load() {
							*et = rootET
						}
						return nil
					case childH:
						*ct = childCT
						return nil
					default:
						return errors.New("unknown handle")
					}
				}
				winDuplicateHandleFn = func(h syscall.Handle) (syscall.Handle, error) { return h, nil }
				winTerminateProcessFn = func(h syscall.Handle, _ uint32) error {
					if h == childH {
						childKilled.Store(true)
					}
					return nil
				}
				winCloseHandleFn = func(syscall.Handle) error { return nil }

				pt := &ProcessTree{
					pid:                rootPID,
					rootHandle:         rootH,
					rootCreateTime:     rootCT,
					hasRootCT:          true,
					descHandles:        make(map[int]windowsPinnedProc),
					branchGaps:         make(map[int]windowsBranchGap),
					exitedParents:      make(map[int]windowsParentLifetime),
					unresolvedChildren: make(map[int]error),
				}
				defer pt.Close()

				if op == "alive" {
					st := pt.AliveStatusBounded(200 * time.Millisecond)
					if st == ProcessDead {
						t.Fatal("P1-3 late-root violated: AliveStatusBounded returned ProcessDead while late-spawned child is alive!")
					}
					if st != ProcessAlive {
						t.Fatalf("P1-3 late-root: expected ProcessAlive after post-exit rescan discovered child, got %v", st)
					}
				} else {
					confirmed, err := pt.KillBoundedConfirmed(200 * time.Millisecond)
					if confirmed || err == nil {
						t.Fatalf("P1-3 late-root violated: KillBoundedConfirmed returned (%v, %v) while late-spawned child is alive!", confirmed, err)
					}
				}
				pt.mu.Lock()
				_, foundChild := pt.descHandles[childPID]
				pt.mu.Unlock()
				if !foundChild {
					t.Fatalf("P1-3 late-root (%s): expected post-exit rescan to discover and pin childPID %d", op, childPID)
				}
			})
		}
	})

	t.Run("late-child", func(t *testing.T) {
		for _, op := range []string{"alive", "kill"} {
			t.Run(op, func(t *testing.T) {
				restoreWinHooks(t)
				const (
					rootPID  = 62001
					childPID = 62002
					gcPID    = 62003
					rootH    = syscall.Handle(0x6201)
					childH   = syscall.Handle(0x6202)
					gcH      = syscall.Handle(0x6203)
				)
				rootCT := syscall.Filetime{LowDateTime: 100, HighDateTime: 1}
				rootET := syscall.Filetime{LowDateTime: 150, HighDateTime: 1}
				childCT := syscall.Filetime{LowDateTime: 120, HighDateTime: 1}
				childET := syscall.Filetime{LowDateTime: 260, HighDateTime: 1}
				gcCT := syscall.Filetime{LowDateTime: 230, HighDateTime: 1}

				var snapCount atomic.Int32
				var childDead atomic.Bool
				var childWaitCalls atomic.Int32

				winTakeToolhelpFn = func(time.Time) (map[int][]int, error) {
					n := snapCount.Add(1)
					if n == 1 {
						// Initial snapshot while known child is still alive (grandchild not yet spawned).
						return map[int][]int{rootPID: {childPID}}, nil
					}
					// Post-exit snapshot after child exited naturally: grandchild is present!
					return map[int][]int{childPID: {gcPID}}, nil
				}
				winOpenProcessFn = func(_ uint32, _ bool, pid uint32) (syscall.Handle, error) {
					if int(pid) == gcPID {
						return gcH, nil
					}
					return 0, errInvalidParameter
				}
				winWaitForSingleObjFn = func(h syscall.Handle, _ uint32) (uint32, error) {
					switch h {
					case rootH:
						return syscall.WAIT_OBJECT_0, nil
					case childH:
						if childWaitCalls.Add(1) == 1 {
							return waitTimeout, nil
						}
						childDead.Store(true)
						return syscall.WAIT_OBJECT_0, nil
					case gcH:
						return waitTimeout, nil
					default:
						return syscall.WAIT_OBJECT_0, nil
					}
				}
				winGetProcessTimesFn = func(h syscall.Handle, ct, et, kt, ut *syscall.Filetime) error {
					switch h {
					case rootH:
						*ct = rootCT
						*et = rootET
						return nil
					case childH:
						*ct = childCT
						if childDead.Load() {
							*et = childET
						}
						return nil
					case gcH:
						*ct = gcCT
						return nil
					default:
						return errors.New("unknown handle")
					}
				}
				winDuplicateHandleFn = func(h syscall.Handle) (syscall.Handle, error) { return h, nil }
				winTerminateProcessFn = func(syscall.Handle, uint32) error { return nil }
				winCloseHandleFn = func(syscall.Handle) error { return nil }

				pt := &ProcessTree{
					pid:            rootPID,
					rootHandle:     rootH,
					rootCreateTime: rootCT,
					hasRootCT:      true,
					descHandles: map[int]windowsPinnedProc{
						childPID: {handle: childH, createTime: childCT, hasCT: true},
					},
					branchGaps: make(map[int]windowsBranchGap),
					exitedParents: map[int]windowsParentLifetime{
						rootPID: {createTime: rootCT, hasCT: true, exitTime: rootET, hasExitTime: true, postExitScanned: true},
					},
					unresolvedChildren: make(map[int]error),
				}
				defer pt.Close()

				if op == "alive" {
					st := pt.AliveStatusBounded(200 * time.Millisecond)
					if st == ProcessDead {
						t.Fatal("P1-3 late-child violated: AliveStatusBounded returned ProcessDead while late-spawned grandchild is alive!")
					}
					if st != ProcessAlive {
						t.Fatalf("P1-3 late-child: expected ProcessAlive after post-exit rescan discovered grandchild, got %v", st)
					}
				} else {
					confirmed, err := pt.KillBoundedConfirmed(200 * time.Millisecond)
					if confirmed || err == nil {
						t.Fatalf("P1-3 late-child violated: KillBoundedConfirmed returned (%v, %v) while late-spawned grandchild is alive!", confirmed, err)
					}
				}
				pt.mu.Lock()
				_, foundGC := pt.descHandles[gcPID]
				pt.mu.Unlock()
				if !foundGC {
					t.Fatalf("P1-3 late-child (%s): expected post-exit rescan to discover and pin gcPID %d", op, gcPID)
				}
			})
		}
	})
}

// TestTwentyOneExhaustion verifies P1-4:
// 16 consecutive candidate open failures (and chained 16-pass post-exit
// exhaustion) MUST NEVER leak handleMu.RUnlock(): after drain, handleMu.TryLock()
// MUST return true, Close() MUST complete without hanging, background cleanup
// MUST complete, and restoreWinHooks MUST complete cleanly!
func TestTwentyOneExhaustion(t *testing.T) {
	restoreWinHooks(t)
	const (
		rootPID = 63001
		rootH   = syscall.Handle(0x6301)
	)
	rootCT := syscall.Filetime{LowDateTime: 100, HighDateTime: 1}
	rootET := syscall.Filetime{LowDateTime: 200, HighDateTime: 1}

	var openCalls atomic.Int32
	winTakeToolhelpFn = func(time.Time) (map[int][]int, error) {
		return map[int][]int{rootPID: {63101, 63102}}, nil
	}
	winOpenProcessFn = func(_ uint32, _ bool, _ uint32) (syscall.Handle, error) {
		openCalls.Add(1)
		return 0, syscall.EACCES
	}
	winWaitForSingleObjFn = func(syscall.Handle, uint32) (uint32, error) {
		return syscall.WAIT_OBJECT_0, nil
	}
	winGetProcessTimesFn = func(_ syscall.Handle, ct, et, kt, ut *syscall.Filetime) error {
		*ct = rootCT
		*et = rootET
		return nil
	}
	winCloseHandleFn = func(syscall.Handle) error { return nil }

	pt := &ProcessTree{
		pid:                rootPID,
		rootHandle:         rootH,
		rootCreateTime:     rootCT,
		hasRootCT:          true,
		descHandles:        make(map[int]windowsPinnedProc),
		branchGaps:         make(map[int]windowsBranchGap),
		exitedParents:      make(map[int]windowsParentLifetime),
		unresolvedChildren: make(map[int]error),
	}

	// Trigger 16 consecutive calls with candidate open denials.
	for i := 0; i < 16; i++ {
		st := pt.AliveStatusBounded(100 * time.Millisecond)
		if st != ProcessUnknown {
			t.Fatalf("call #%d: got %v, want ProcessUnknown", i+1, st)
		}
	}
	if openCalls.Load() < 16 {
		t.Fatalf("expected >= 16 candidate open attempts, got %d", openCalls.Load())
	}

	waitWindowsBackgroundForTest()

	// P1-4: handleMu MUST NOT be leaked! TryLock MUST succeed immediately!
	if !pt.handleMu.TryLock() {
		t.Fatal("P1-4 violated: handleMu.TryLock() == false (handleMu.RUnlock leaked!)")
	}
	pt.handleMu.Unlock()

	closeDone := make(chan error, 1)
	go func() { closeDone <- pt.Close() }()
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("pt.Close() err = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("P1-4 violated: pt.Close() hung after exhaustion!")
	}
	waitWindowsBackgroundForTest()
}

// TestTwentyOneBorrow verifies P2-1:
// Last-user refcounted handle ownership across ALL 5 async Win32 paths under a
// tight 16ms foreground timeout: no handle may EVER be closed while a timed-out
// async Win32 syscall is still using it, every handle is closed AT MOST ONCE by
// its last user, and concurrent Close() shares completion cleanly without UAF
// or double-close!
func TestTwentyOneBorrow(t *testing.T) {
	const (
		budget   = 16 * time.Millisecond
		blockDur = 80 * time.Millisecond
	)

	// Helper to track active in-use handles and catch premature or double closes!
	type handleTracker struct {
		mu        sync.Mutex
		inUse     map[syscall.Handle]int
		closedCnt map[syscall.Handle]int
		premature []syscall.Handle
		double    []syscall.Handle
		nextH     uintptr
	}
	newTracker := func() *handleTracker {
		return &handleTracker{
			inUse:     make(map[syscall.Handle]int),
			closedCnt: make(map[syscall.Handle]int),
			nextH:     0x7000,
		}
	}
	allocH := func(tr *handleTracker) syscall.Handle {
		tr.mu.Lock()
		defer tr.mu.Unlock()
		tr.nextH++
		return syscall.Handle(tr.nextH)
	}
	beginUse := func(tr *handleTracker, h syscall.Handle) {
		tr.mu.Lock()
		tr.inUse[h]++
		tr.mu.Unlock()
	}
	endUse := func(tr *handleTracker, h syscall.Handle) {
		tr.mu.Lock()
		tr.inUse[h]--
		tr.mu.Unlock()
	}
	recordClose := func(tr *handleTracker, h syscall.Handle) error {
		tr.mu.Lock()
		defer tr.mu.Unlock()
		if tr.inUse[h] > 0 {
			tr.premature = append(tr.premature, h)
		}
		tr.closedCnt[h]++
		if tr.closedCnt[h] > 1 {
			tr.double = append(tr.double, h)
		}
		return nil
	}
	assertClean := func(t *testing.T, tr *handleTracker, path string) {
		t.Helper()
		tr.mu.Lock()
		defer tr.mu.Unlock()
		if len(tr.premature) > 0 {
			t.Fatalf("P2-1 (%s): handle(s) closed while still in use by async syscall: %v", path, tr.premature)
		}
		if len(tr.double) > 0 {
			t.Fatalf("P2-1 (%s): handle(s) double-closed: %v", path, tr.double)
		}
	}

	// Path 1: KillGroupFastBounded duplicated handle timeout
	t.Run("1-kill-group-fast", func(t *testing.T) {
		restoreWinHooks(t)
		tr := newTracker()
		jobH := allocH(tr)
		rootH := allocH(tr)
		winDuplicateHandleFn = func(syscall.Handle) (syscall.Handle, error) { return allocH(tr), nil }
		winCloseHandleFn = func(h syscall.Handle) error { return recordClose(tr, h) }
		winWaitForSingleObjFn = func(h syscall.Handle, _ uint32) (uint32, error) {
			beginUse(tr, h)
			defer endUse(tr, h)
			time.Sleep(blockDur)
			return waitTimeout, nil
		}
		pt := &ProcessTree{
			pid:                64001,
			job:                jobH,
			rootHandle:         rootH,
			rootCreateTime:     syscall.Filetime{LowDateTime: 10, HighDateTime: 1},
			hasRootCT:          true,
			descHandles:        make(map[int]windowsPinnedProc),
			branchGaps:         make(map[int]windowsBranchGap),
			exitedParents:      make(map[int]windowsParentLifetime),
			unresolvedChildren: make(map[int]error),
		}
		_, err := pt.KillGroupFastBounded(1, budget)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("got err=%v, want DeadlineExceeded", err)
		}
		if err := pt.Close(); err != nil {
			t.Fatalf("Close err=%v", err)
		}
		waitWindowsBackgroundForTest()
		assertClean(t, tr, "KillGroupFastBounded")
	})

	// Path 2: KillBoundedConfirmed duplicated handles timeout
	t.Run("2-kill-bounded-confirmed", func(t *testing.T) {
		restoreWinHooks(t)
		tr := newTracker()
		rootH := allocH(tr)
		childH := allocH(tr)
		rootCT := syscall.Filetime{LowDateTime: 10, HighDateTime: 1}
		childCT := syscall.Filetime{LowDateTime: 20, HighDateTime: 1}
		winTakeToolhelpFn = func(time.Time) (map[int][]int, error) { return map[int][]int{}, nil }
		winDuplicateHandleFn = func(syscall.Handle) (syscall.Handle, error) { return allocH(tr), nil }
		winCloseHandleFn = func(h syscall.Handle) error { return recordClose(tr, h) }
		winWaitForSingleObjFn = func(h syscall.Handle, _ uint32) (uint32, error) { return waitTimeout, nil }
		winGetProcessTimesFn = func(_ syscall.Handle, ct, et, kt, ut *syscall.Filetime) error {
			*ct = rootCT
			return nil
		}
		winTerminateProcessFn = func(h syscall.Handle, _ uint32) error {
			beginUse(tr, h)
			defer endUse(tr, h)
			time.Sleep(blockDur)
			return nil
		}
		pt := &ProcessTree{
			pid:            64002,
			rootHandle:     rootH,
			rootCreateTime: rootCT,
			hasRootCT:      true,
			descHandles: map[int]windowsPinnedProc{
				64003: {handle: childH, createTime: childCT, hasCT: true},
			},
			branchGaps:         make(map[int]windowsBranchGap),
			exitedParents:      make(map[int]windowsParentLifetime),
			unresolvedChildren: make(map[int]error),
		}
		confirmed, err := pt.KillBoundedConfirmed(budget)
		if confirmed || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("got (%v, %v), want (false, DeadlineExceeded)", confirmed, err)
		}
		if err := pt.Close(); err != nil {
			t.Fatalf("Close err=%v", err)
		}
		waitWindowsBackgroundForTest()
		assertClean(t, tr, "KillBoundedConfirmed")
	})

	// Path 3: snapshotDescendantsBounded candidate handle candH timeout during GetProcessTimes
	t.Run("3-snapshot-candidate-handle", func(t *testing.T) {
		restoreWinHooks(t)
		tr := newTracker()
		rootH := allocH(tr)
		candH := allocH(tr)
		rootCT := syscall.Filetime{LowDateTime: 10, HighDateTime: 1}
		winTakeToolhelpFn = func(time.Time) (map[int][]int, error) { return map[int][]int{64010: {64011}}, nil }
		winOpenProcessFn = func(_ uint32, _ bool, pid uint32) (syscall.Handle, error) {
			if pid == 64011 {
				return candH, nil
			}
			return 0, errInvalidParameter
		}
		winCloseHandleFn = func(h syscall.Handle) error { return recordClose(tr, h) }
		winWaitForSingleObjFn = func(syscall.Handle, uint32) (uint32, error) { return waitTimeout, nil }
		winGetProcessTimesFn = func(h syscall.Handle, ct, et, kt, ut *syscall.Filetime) error {
			if h == candH {
				beginUse(tr, h)
				defer endUse(tr, h)
				time.Sleep(blockDur)
			}
			*ct = rootCT
			return nil
		}
		pt := &ProcessTree{
			pid:                64010,
			rootHandle:         rootH,
			rootCreateTime:     rootCT,
			hasRootCT:          true,
			descHandles:        make(map[int]windowsPinnedProc),
			branchGaps:         make(map[int]windowsBranchGap),
			exitedParents:      make(map[int]windowsParentLifetime),
			unresolvedChildren: make(map[int]error),
		}
		err := pt.snapshotDescendantsBounded(time.Now().Add(budget))
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("got err=%v, want DeadlineExceeded", err)
		}
		if err := pt.Close(); err != nil {
			t.Fatalf("Close err=%v", err)
		}
		waitWindowsBackgroundForTest()
		assertClean(t, tr, "snapshot-candidate-handle")
	})

	// Path 4: snapshotDescendantsBounded mid-exit read-only grandchild probe handle gh timeout
	t.Run("4-snapshot-mid-exit-probe-handle", func(t *testing.T) {
		restoreWinHooks(t)
		tr := newTracker()
		rootH := allocH(tr)
		gcH := allocH(tr)
		rootCT := syscall.Filetime{LowDateTime: 10, HighDateTime: 1}
		winTakeToolhelpFn = func(time.Time) (map[int][]int, error) {
			return map[int][]int{64020: {64021}, 64021: {64022}}, nil
		}
		winOpenProcessFn = func(_ uint32, _ bool, pid uint32) (syscall.Handle, error) {
			switch pid {
			case 64021:
				return 0, errInvalidParameter
			case 64022:
				return gcH, nil
			default:
				return 0, errInvalidParameter
			}
		}
		winCloseHandleFn = func(h syscall.Handle) error { return recordClose(tr, h) }
		winWaitForSingleObjFn = func(h syscall.Handle, _ uint32) (uint32, error) {
			if h == gcH {
				beginUse(tr, h)
				defer endUse(tr, h)
				time.Sleep(blockDur)
			}
			return waitTimeout, nil
		}
		winGetProcessTimesFn = func(_ syscall.Handle, ct, et, kt, ut *syscall.Filetime) error {
			*ct = rootCT
			return nil
		}
		pt := &ProcessTree{
			pid:                64020,
			rootHandle:         rootH,
			rootCreateTime:     rootCT,
			hasRootCT:          true,
			descHandles:        make(map[int]windowsPinnedProc),
			branchGaps:         make(map[int]windowsBranchGap),
			exitedParents:      make(map[int]windowsParentLifetime),
			unresolvedChildren: make(map[int]error),
		}
		err := pt.snapshotDescendantsBounded(time.Now().Add(budget))
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("got err=%v, want DeadlineExceeded", err)
		}
		if err := pt.Close(); err != nil {
			t.Fatalf("Close err=%v", err)
		}
		waitWindowsBackgroundForTest()
		assertClean(t, tr, "snapshot-mid-exit-probe-handle")
	})

	// Path 5: AliveStatusBounded + concurrent Close() while async op on tree-owned handle is in flight
	t.Run("5-alive-and-concurrent-close", func(t *testing.T) {
		restoreWinHooks(t)
		tr := newTracker()
		rootH := allocH(tr)
		rootCT := syscall.Filetime{LowDateTime: 10, HighDateTime: 1}
		entered := make(chan struct{}, 1)
		winTakeToolhelpFn = func(time.Time) (map[int][]int, error) { return map[int][]int{}, nil }
		winCloseHandleFn = func(h syscall.Handle) error { return recordClose(tr, h) }
		winWaitForSingleObjFn = func(h syscall.Handle, _ uint32) (uint32, error) {
			beginUse(tr, h)
			defer endUse(tr, h)
			select {
			case entered <- struct{}{}:
			default:
			}
			time.Sleep(blockDur)
			return waitTimeout, nil
		}
		winGetProcessTimesFn = func(_ syscall.Handle, ct, et, kt, ut *syscall.Filetime) error {
			*ct = rootCT
			return nil
		}
		pt := &ProcessTree{
			pid:                64030,
			rootHandle:         rootH,
			rootCreateTime:     rootCT,
			hasRootCT:          true,
			descHandles:        make(map[int]windowsPinnedProc),
			branchGaps:         make(map[int]windowsBranchGap),
			exitedParents:      make(map[int]windowsParentLifetime),
			unresolvedChildren: make(map[int]error),
		}
		st := pt.AliveStatusBounded(budget)
		if st != ProcessUnknown {
			t.Fatalf("got %v, want ProcessUnknown", st)
		}
		<-entered
		// Close concurrently while timed-out async WaitForSingleObject is STILL executing on rootH!
		if err := pt.Close(); err != nil {
			t.Fatalf("Close err=%v", err)
		}
		waitWindowsBackgroundForTest()
		assertClean(t, tr, "alive-and-concurrent-close")
	})
}

// TestTwentyOneFiveRescans verifies P2-2:
// When an exited parent branch hits one transient OpenProcess denial on a
// grandchild, subsequent clean full rescans that positively open/track that
// grandchild and then confirm its exit MUST clear the exited-parent branch gap
// so AliveStatus recovers cleanly to ProcessDead!
func TestTwentyOneFiveRescans(t *testing.T) {
	t.Run("transient-denied", func(t *testing.T) {
		restoreWinHooks(t)
		const (
			rootPID = 65001
			midPID  = 65002
			gcPID   = 65003
			rootH   = syscall.Handle(0x6501)
			gcH     = syscall.Handle(0x6503)
		)
		rootCT := syscall.Filetime{LowDateTime: 100, HighDateTime: 1}
		rootET := syscall.Filetime{LowDateTime: 200, HighDateTime: 1}
		midCT := syscall.Filetime{LowDateTime: 120, HighDateTime: 1}
		midET := syscall.Filetime{LowDateTime: 180, HighDateTime: 1}
		gcCT := syscall.Filetime{LowDateTime: 150, HighDateTime: 1}
		gcET := syscall.Filetime{LowDateTime: 250, HighDateTime: 1}

		var denyOnce atomic.Bool
		var gcDead atomic.Bool

		winTakeToolhelpFn = func(time.Time) (map[int][]int, error) {
			if gcDead.Load() {
				return map[int][]int{}, nil
			}
			return map[int][]int{midPID: {gcPID}}, nil
		}
		winOpenProcessFn = func(_ uint32, _ bool, pid uint32) (syscall.Handle, error) {
			if int(pid) == gcPID {
				if denyOnce.CompareAndSwap(false, true) {
					// Transient denial on the very first attempt!
					return 0, syscall.EACCES
				}
				return gcH, nil
			}
			return 0, errInvalidParameter
		}
		winWaitForSingleObjFn = func(h syscall.Handle, _ uint32) (uint32, error) {
			switch h {
			case rootH:
				return syscall.WAIT_OBJECT_0, nil
			case gcH:
				if gcDead.Load() {
					return syscall.WAIT_OBJECT_0, nil
				}
				return waitTimeout, nil
			default:
				return syscall.WAIT_OBJECT_0, nil
			}
		}
		winGetProcessTimesFn = func(h syscall.Handle, ct, et, kt, ut *syscall.Filetime) error {
			switch h {
			case rootH:
				*ct = rootCT
				*et = rootET
				return nil
			case gcH:
				*ct = gcCT
				if gcDead.Load() {
					*et = gcET
				}
				return nil
			default:
				return errors.New("unknown handle")
			}
		}
		winCloseHandleFn = func(syscall.Handle) error { return nil }

		pt := &ProcessTree{
			pid:            rootPID,
			rootHandle:     rootH,
			rootCreateTime: rootCT,
			hasRootCT:      true,
			descHandles:    make(map[int]windowsPinnedProc),
			branchGaps:     make(map[int]windowsBranchGap),
			exitedParents: map[int]windowsParentLifetime{
				rootPID: {createTime: rootCT, hasCT: true, exitTime: rootET, hasExitTime: true, postExitScanned: true},
				midPID:  {createTime: midCT, hasCT: true, exitTime: midET, hasExitTime: true, postExitScanned: false},
			},
			unresolvedChildren: make(map[int]error),
		}
		defer pt.Close()

		// Scan 1: transient denial on gcPID under exited parent midPID -> ProcessUnknown with gap!
		if st := pt.AliveStatusBounded(200 * time.Millisecond); st != ProcessUnknown {
			t.Fatalf("scan 1 (transient denied): got %v, want ProcessUnknown", st)
		}

		// Scan 2: denial clears -> gcPID is positively opened & tracked -> ProcessAlive!
		if st := pt.AliveStatusBounded(200 * time.Millisecond); st != ProcessAlive {
			t.Fatalf("scan 2 (gcPID opened & tracked): got %v, want ProcessAlive", st)
		}

		// gcPID exits -> subsequent rescans MUST clear the exited-parent branch gap
		// and recover cleanly to ProcessDead!
		gcDead.Store(true)
		var finalSt AliveStatus
		for i := 0; i < 5; i++ {
			finalSt = pt.AliveStatusBounded(200 * time.Millisecond)
			if finalSt == ProcessDead {
				break
			}
		}
		pt.mu.Lock()
		gaps := len(pt.branchGaps)
		unres := len(pt.unresolvedChildren)
		pt.mu.Unlock()
		if finalSt != ProcessDead || gaps != 0 || unres != 0 {
			t.Fatalf("P2-2 violated: after 5 rescans got status=%v gaps=%d unresolved=%d, want ProcessDead gaps=0 unresolved=0",
				finalSt, gaps, unres)
		}
	})
}

// TestTwentyOneConcurrentClose verifies Round-21 P2-E on Windows:
// Overlapping ProcessTree.Close() calls MUST wait until the first Close()
// finishes closing handles and draining background WaitGroups, return the exact
// same error (review-EIO), invoke CloseHandle exactly once per handle, and
// return the same error on subsequent sequential Close() calls without closing
// again. Also verifies combined P2-1 + P2-E behavior with a borrowed in-flight
// async Win32 syscall and panic-safety on waiters.
func TestTwentyOneConcurrentClose(t *testing.T) {
	t.Run("overlapping-root-close-eio", func(t *testing.T) {
		restoreWinHooks(t)
		const (
			rootPID = 66001
			rootH   = syscall.Handle(0x6601)
		)
		errReviewEIO := errors.New("review-EIO")

		var (
			closeCalls    atomic.Int32
			closeFinished atomic.Bool
			closeEntered  = make(chan struct{})
			releaseClose  = make(chan struct{})
		)
		winCloseHandleFn = func(h syscall.Handle) error {
			if h != rootH {
				return nil
			}
			closeCalls.Add(1)
			select {
			case <-closeEntered:
			default:
				close(closeEntered)
			}
			<-releaseClose
			time.Sleep(20 * time.Millisecond)
			closeFinished.Store(true)
			return errReviewEIO
		}

		pt := &ProcessTree{
			pid:                rootPID,
			rootHandle:         rootH,
			rootCreateTime:     syscall.Filetime{LowDateTime: 10, HighDateTime: 1},
			hasRootCT:          true,
			descHandles:        make(map[int]windowsPinnedProc),
			branchGaps:         make(map[int]windowsBranchGap),
			exitedParents:      make(map[int]windowsParentLifetime),
			unresolvedChildren: make(map[int]error),
		}

		errCh1 := make(chan error, 1)
		errCh2 := make(chan error, 1)

		go func() { errCh1 <- pt.Close() }()
		select {
		case <-closeEntered:
		case <-time.After(2 * time.Second):
			t.Fatal("first Close() never entered winCloseHandleFn")
		}
		go func() { errCh2 <- pt.Close() }()

		// Neither overlapping Close() may return early before root handle close completes.
		select {
		case err := <-errCh1:
			t.Fatalf("first Close() returned early (%v) before releaseClose", err)
		case err := <-errCh2:
			t.Fatalf("P2-E violated: second overlapping Close() returned early (%v) before first Close() completed", err)
		case <-time.After(50 * time.Millisecond):
		}
		if closeFinished.Load() {
			t.Fatal("root handle close finished before releaseClose")
		}

		close(releaseClose)

		err1 := <-errCh1
		if !closeFinished.Load() {
			t.Fatal("first Close() returned before root handle close finished")
		}
		err2 := <-errCh2
		if !closeFinished.Load() {
			t.Fatal("second Close() returned before root handle close finished")
		}
		if !errors.Is(err1, errReviewEIO) || !errors.Is(err2, errReviewEIO) || err1 != err2 {
			t.Fatalf("P2-E violated: err1=%v err2=%v, want both identical review-EIO", err1, err2)
		}
		if got := closeCalls.Load(); got != 1 {
			t.Fatalf("P2-E violated: CloseHandle invoked %d times, want exactly 1", got)
		}

		// Third sequential Close() after completion returns the same error without closing again.
		err3 := pt.Close()
		if !errors.Is(err3, errReviewEIO) || err3 != err1 {
			t.Fatalf("third sequential Close() = %v, want %v", err3, err1)
		}
		if got := closeCalls.Load(); got != 1 {
			t.Fatalf("CloseHandle invoked %d times after 3rd Close(), want exactly 1", got)
		}
		waitWindowsBackgroundForTest()
	})

	t.Run("overlapping-close-with-borrowed-async-handle", func(t *testing.T) {
		restoreWinHooks(t)
		const (
			budget   = 16 * time.Millisecond
			blockDur = 70 * time.Millisecond
			rootPID  = 66002
			rootH    = syscall.Handle(0x6602)
		)
		errReviewEIO := errors.New("review-EIO")
		rootCT := syscall.Filetime{LowDateTime: 10, HighDateTime: 1}

		var (
			inUse         atomic.Int32
			premature     atomic.Bool
			closeCalls    atomic.Int32
			closeFinished atomic.Bool
			waitEntered   = make(chan struct{}, 1)
		)
		winTakeToolhelpFn = func(time.Time) (map[int][]int, error) { return map[int][]int{}, nil }
		winGetProcessTimesFn = func(_ syscall.Handle, ct, et, kt, ut *syscall.Filetime) error {
			*ct = rootCT
			return nil
		}
		winWaitForSingleObjFn = func(h syscall.Handle, _ uint32) (uint32, error) {
			if h == rootH {
				inUse.Add(1)
				defer inUse.Add(-1)
				select {
				case waitEntered <- struct{}{}:
				default:
				}
				time.Sleep(blockDur)
			}
			return waitTimeout, nil
		}
		winCloseHandleFn = func(h syscall.Handle) error {
			if h != rootH {
				return nil
			}
			if inUse.Load() > 0 {
				premature.Store(true)
			}
			closeCalls.Add(1)
			closeFinished.Store(true)
			return errReviewEIO
		}

		pt := &ProcessTree{
			pid:                rootPID,
			rootHandle:         rootH,
			rootCreateTime:     rootCT,
			hasRootCT:          true,
			descHandles:        make(map[int]windowsPinnedProc),
			branchGaps:         make(map[int]windowsBranchGap),
			exitedParents:      make(map[int]windowsParentLifetime),
			unresolvedChildren: make(map[int]error),
		}

		if st := pt.AliveStatusBounded(budget); st != ProcessUnknown {
			t.Fatalf("got %v, want ProcessUnknown", st)
		}
		<-waitEntered

		// Overlap two Close() calls while timed-out async WaitForSingleObject still borrows rootH.
		errCh1 := make(chan error, 1)
		errCh2 := make(chan error, 1)
		go func() { errCh1 <- pt.Close() }()
		go func() { errCh2 <- pt.Close() }()

		err1 := <-errCh1
		if !closeFinished.Load() {
			t.Fatal("first Close() returned before borrowed async handle close finished")
		}
		err2 := <-errCh2
		if !closeFinished.Load() {
			t.Fatal("second Close() returned before borrowed async handle close finished")
		}
		if premature.Load() {
			t.Fatal("P2-1 violated: rootH was closed while async WaitForSingleObject was still using it")
		}
		if !errors.Is(err1, errReviewEIO) || !errors.Is(err2, errReviewEIO) || err1 != err2 {
			t.Fatalf("P2-E violated: err1=%v err2=%v, want both identical review-EIO", err1, err2)
		}
		if got := closeCalls.Load(); got != 1 {
			t.Fatalf("CloseHandle invoked %d times, want exactly 1", got)
		}

		err3 := pt.Close()
		if !errors.Is(err3, errReviewEIO) || err3 != err1 {
			t.Fatalf("third sequential Close() = %v, want %v", err3, err1)
		}
		if got := closeCalls.Load(); got != 1 {
			t.Fatalf("CloseHandle invoked %d times after 3rd Close(), want exactly 1", got)
		}
		waitWindowsBackgroundForTest()
	})

	t.Run("panic-unblocks-concurrent-waiter", func(t *testing.T) {
		restoreWinHooks(t)
		const (
			rootPID = 66003
			rootH   = syscall.Handle(0x6603)
		)
		closeEntered := make(chan struct{})
		releasePanic := make(chan struct{})
		winCloseHandleFn = func(h syscall.Handle) error {
			if h == rootH {
				close(closeEntered)
				<-releasePanic
				panic("simulated CloseHandle panic")
			}
			return nil
		}

		pt := &ProcessTree{
			pid:                rootPID,
			rootHandle:         rootH,
			rootCreateTime:     syscall.Filetime{LowDateTime: 10, HighDateTime: 1},
			hasRootCT:          true,
			descHandles:        make(map[int]windowsPinnedProc),
			branchGaps:         make(map[int]windowsBranchGap),
			exitedParents:      make(map[int]windowsParentLifetime),
			unresolvedChildren: make(map[int]error),
		}

		panicCh := make(chan any, 1)
		go func() {
			defer func() { panicCh <- recover() }()
			_ = pt.Close()
		}()
		<-closeEntered

		waiterCh := make(chan error, 1)
		go func() { waiterCh <- pt.Close() }()
		time.Sleep(15 * time.Millisecond)
		close(releasePanic)

		if r := <-panicCh; r == nil {
			t.Fatal("expected panic from first Close()")
		}
		select {
		case <-waiterCh:
		case <-time.After(2 * time.Second):
			t.Fatal("P2-E violated: concurrent Close() waiter deadlocked after panic in first Close()")
		}
		waitWindowsBackgroundForTest()
	})
}
