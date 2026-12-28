//go:build linux

package procutil

import (
	"errors"
	"os"
	"syscall"
	"testing"
)

// TestRound18LinuxEACCESRetainsTrackedDescendant verifies P1-3 end-to-end on
// Linux: when BOTH /proc/<pid>/status and /proc/<pid>/stat return EACCES for an
// already-tracked descendant PID, lookupUnixProc preserves EACCES,
// verifyDescendantAliveNow returns ProcessUnknown, and AliveStatus returns
// ProcessUnknown while retaining the tracked PID (retained=1)!
func TestRound18LinuxEACCESRetainsTrackedDescendant(t *testing.T) {
	origStatus := linuxReadStatusFn
	origStat := linuxReadStatFn
	t.Cleanup(func() {
		linuxReadStatusFn = origStatus
		linuxReadStatFn = origStat
	})

	const targetPID = 987654
	const threadPID = 987655
	const gonePID = 987656

	linuxReadStatusFn = func(pid int) ([]byte, error) {
		switch pid {
		case targetPID:
			return nil, syscall.EACCES
		case threadPID:
			return []byte("Name:\tgo\nTgid:\t900000\nPid:\t987655\n"), nil
		case gonePID:
			return nil, os.ErrNotExist
		default:
			return origStatus(pid)
		}
	}
	linuxReadStatFn = func(pid int) ([]byte, error) {
		switch pid {
		case targetPID:
			return nil, syscall.EACCES
		case gonePID:
			return nil, os.ErrNotExist
		default:
			return origStat(pid)
		}
	}

	// 1. status=EACCES && stat=EACCES -> error preserved -> ProcessUnknown & retained=1!
	if _, ok, err := lookupUnixProc(targetPID); ok || !errors.Is(err, syscall.EACCES) {
		t.Fatalf("lookupUnixProc(EACCES) = (ok=%v, err=%v), want (false, EACCES)", ok, err)
	}
	if st := verifyDescendantAliveNow(targetPID, "12345"); st != ProcessUnknown {
		t.Fatalf("verifyDescendantAliveNow(EACCES) = %v, want ProcessUnknown", st)
	}

	pt := &ProcessTree{
		pgid:        99999990,
		rootStart:   "12340",
		descendants: map[int]trackedUnixDesc{targetPID: {start: "12345", observedSeq: 1}},
	}
	if st := pt.AliveStatus(); st != ProcessUnknown {
		t.Fatalf("P1-3 violated: AliveStatus with EACCES descendant = %v, want ProcessUnknown", st)
	}
	pt.mu.Lock()
	retained := len(pt.descendants)
	pt.mu.Unlock()
	if retained != 1 {
		t.Fatalf("P1-3 violated: tracked EACCES descendant was deleted (retained=%d, want 1)", retained)
	}

	// 2. Confirmed thread Tgid != pid -> skipped (not alive, no error).
	if _, ok, err := lookupUnixProc(threadPID); err != nil || ok {
		t.Fatalf("lookupUnixProc(thread) = (ok=%v, err=%v), want (false, nil)", ok, err)
	}

	// 3. Confirmed ENOENT -> ProcessDead!
	if st := verifyDescendantAliveNow(gonePID, "12345"); st != ProcessDead {
		t.Fatalf("verifyDescendantAliveNow(ENOENT) = %v, want ProcessDead", st)
	}
}
