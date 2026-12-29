//go:build linux

package procutil

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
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
	origStatUID := linuxStatProcUIDFn
	t.Cleanup(func() {
		linuxReadStatusFn = origStatus
		linuxReadStatFn = origStat
		linuxStatProcUIDFn = origStatUID
	})

	const targetPID = 987654
	const threadPID = 987655
	const gonePID = 987656
	selfUID := uint32(os.Getuid())

	linuxStatProcUIDFn = func(pid int) (uint32, bool, error) {
		switch pid {
		case targetPID:
			return selfUID, true, nil
		case gonePID:
			return 0, false, nil
		default:
			return origStatUID(pid)
		}
	}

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

type fakeFDDirEntry string

func (e fakeFDDirEntry) Name() string               { return string(e) }
func (e fakeFDDirEntry) IsDir() bool                { return false }
func (e fakeFDDirEntry) Type() fs.FileMode          { return fs.ModeSymlink }
func (e fakeFDDirEntry) Info() (fs.FileInfo, error) { return nil, nil }

// TestNineteenLinuxPerFDReadlinkAndFDInfoEACCES verifies P1-1 on Linux:
// A single EACCES (or non-ENOENT error) on /proc/<pid>/fd/<n> readlink OR
// /proc/<pid>/fdinfo/<n> read MUST set pipeEndpointHolders.incomplete=true in
// BOTH findProcsHoldingPipesOS and findProcsHoldingPipesFastOS so no-kqueue
// handoff verification preserves ProcessUnknown!
func TestNineteenLinuxPerFDReadlinkAndFDInfoEACCES(t *testing.T) {
	origStatus := linuxReadStatusFn
	origStat := linuxReadStatFn
	origStatUID := linuxStatProcUIDFn
	origFDDir := linuxReadFDDirFn
	origReadlink := linuxReadlinkFDFn
	origFDInfo := linuxReadFDInfoFn
	t.Cleanup(func() {
		linuxReadStatusFn = origStatus
		linuxReadStatFn = origStat
		linuxStatProcUIDFn = origStatUID
		linuxReadFDDirFn = origFDDir
		linuxReadlinkFDFn = origReadlink
		linuxReadFDInfoFn = origFDInfo
	})

	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer outR.Close()
	defer outW.Close()
	outLink, ok := linuxPipeInodeLinkForFile(outR)
	if !ok {
		t.Fatal("failed to resolve pipe inode link")
	}

	const rootPID = 900000
	const candPID = 900001
	selfUID := uint32(os.Getuid())
	procs := map[int]unixProcInfo{
		candPID: {pid: candPID, ppid: 1, pgid: candPID, uid: selfUID, start: "20000"},
	}

	linuxStatProcUIDFn = func(pid int) (uint32, bool, error) {
		if pid == candPID {
			return selfUID, true, nil
		}
		return 0, false, nil
	}

	linuxReadStatusFn = func(pid int) ([]byte, error) {
		if pid == candPID {
			return []byte("Name:\tworker\nTgid:\t900001\nPid:\t900001\n"), nil
		}
		return nil, os.ErrNotExist
	}
	linuxReadStatFn = func(pid int) ([]byte, error) {
		if pid == candPID {
			// Minimal valid /proc/<pid>/stat with starttime=20000
			return []byte("900001 (worker) S 1 900001 900001 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 20000 0 0\n"), nil
		}
		return nil, os.ErrNotExist
	}
	linuxReadFDDirFn = func(pid int) ([]os.DirEntry, error) {
		if pid == candPID {
			return []os.DirEntry{fakeFDDirEntry("1")}, nil
		}
		return nil, os.ErrNotExist
	}

	t.Run("single-readlink-EACCES-sets-incomplete", func(t *testing.T) {
		linuxReadlinkFDFn = func(pid int, fdName string) (string, error) {
			if pid == candPID && fdName == "1" {
				return "", syscall.EACCES
			}
			return "", os.ErrNotExist
		}
		linuxReadFDInfoFn = func(int, string) ([]byte, error) { return nil, os.ErrNotExist }

		fullRes, err := findProcsHoldingPipesOS(context.Background(), rootPID, "19999", outR, nil, procs)
		if err != nil {
			t.Fatalf("findProcsHoldingPipesOS err = %v", err)
		}
		if !fullRes.incomplete {
			t.Fatal("P1-1 violated: single readlink EACCES did not set fullRes.incomplete=true")
		}

		fastRes, err := findProcsHoldingPipesFastOS(context.Background(), rootPID, "19999", outR, nil)
		if err != nil {
			t.Fatalf("findProcsHoldingPipesFastOS err = %v", err)
		}
		if !fastRes.incomplete {
			t.Fatal("P1-1 violated: single readlink EACCES did not set fastRes.incomplete=true")
		}
	})

	t.Run("single-fdinfo-EACCES-sets-incomplete", func(t *testing.T) {
		linuxReadlinkFDFn = func(pid int, fdName string) (string, error) {
			if pid == candPID && fdName == "1" {
				return outLink, nil
			}
			return "", os.ErrNotExist
		}
		linuxReadFDInfoFn = func(pid int, fdName string) ([]byte, error) {
			if pid == candPID && fdName == "1" {
				return nil, syscall.EACCES
			}
			return nil, os.ErrNotExist
		}

		fullRes, err := findProcsHoldingPipesOS(context.Background(), rootPID, "19999", outR, nil, procs)
		if err != nil {
			t.Fatalf("findProcsHoldingPipesOS err = %v", err)
		}
		if !fullRes.incomplete {
			t.Fatal("P1-1 violated: single fdinfo EACCES did not set fullRes.incomplete=true")
		}

		fastRes, err := findProcsHoldingPipesFastOS(context.Background(), rootPID, "19999", outR, nil)
		if err != nil {
			t.Fatalf("findProcsHoldingPipesFastOS err = %v", err)
		}
		if !fastRes.incomplete {
			t.Fatal("P1-1 violated: single fdinfo EACCES did not set fastRes.incomplete=true")
		}
	})

	t.Run("readlink-EACCES-with-stat-UID-EACCES-sets-incomplete", func(t *testing.T) {
		linuxStatProcUIDFn = func(pid int) (uint32, bool, error) {
			if pid == candPID {
				return 0, false, syscall.EACCES
			}
			return 0, false, nil
		}
		linuxReadlinkFDFn = func(pid int, fdName string) (string, error) {
			if pid == candPID && fdName == "1" {
				return "", syscall.EACCES
			}
			return "", os.ErrNotExist
		}
		linuxReadFDInfoFn = func(int, string) ([]byte, error) { return nil, os.ErrNotExist }

		fastRes, err := findProcsHoldingPipesFastOS(context.Background(), rootPID, "19999", outR, nil)
		if err != nil {
			t.Fatalf("findProcsHoldingPipesFastOS err = %v", err)
		}
		if !fastRes.incomplete {
			t.Fatal("P1-1 violated: readlink+stat EACCES did not set fastRes.incomplete=true")
		}
	})

	t.Run("do-exit-zombie-EACCES-not-treated-as-live-incomplete", func(t *testing.T) {
		linuxStatProcUIDFn = func(pid int) (uint32, bool, error) {
			if pid == candPID {
				return selfUID, true, nil
			}
			return 0, false, nil
		}
		linuxReadStatFn = func(pid int) ([]byte, error) {
			if pid == candPID {
				// Process already transitioned to Z (zombie) after exit_mm() EACCES!
				return []byte("900001 (worker) Z 1 900001 900001 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 20000 0 0\n"), nil
			}
			return nil, os.ErrNotExist
		}
		linuxReadlinkFDFn = func(pid int, fdName string) (string, error) {
			if pid == candPID && fdName == "1" {
				return "", syscall.EACCES
			}
			return "", os.ErrNotExist
		}
		linuxReadFDInfoFn = func(int, string) ([]byte, error) { return nil, os.ErrNotExist }

		fullRes, err := findProcsHoldingPipesOS(context.Background(), rootPID, "19999", outR, nil, procs)
		if err != nil {
			t.Fatalf("findProcsHoldingPipesOS err = %v", err)
		}
		if fullRes.incomplete {
			t.Fatal("do_exit zombie EACCES should not mark fullRes.incomplete=true")
		}

		fastRes, err := findProcsHoldingPipesFastOS(context.Background(), rootPID, "19999", outR, nil)
		if err != nil {
			t.Fatalf("findProcsHoldingPipesFastOS err = %v", err)
		}
		if fastRes.incomplete {
			t.Fatal("do_exit zombie EACCES should not mark fastRes.incomplete=true")
		}
	})
}

func TestNineteenLinuxOpaqueEnvironDetection(t *testing.T) {
	origEnv := linuxReadEnvironFn
	origStat := linuxReadStatFn
	origStatUID := linuxStatProcUIDFn
	t.Cleanup(func() {
		linuxReadEnvironFn = origEnv
		linuxReadStatFn = origStat
		linuxStatProcUIDFn = origStatUID
	})

	const rootPID = 910000
	const tokenPID = 910001
	const scrubbedPID = 910002
	const normalOtherPID = 910003
	const parallelParentPID = 910004
	const parallelEmptyEnvPID = 910005
	const zombiePID = 910006
	selfUID := uint32(os.Getuid())

	linuxStatProcUIDFn = func(pid int) (uint32, bool, error) {
		switch pid {
		case tokenPID, scrubbedPID, normalOtherPID, parallelParentPID, parallelEmptyEnvPID, zombiePID:
			return selfUID, true, nil
		default:
			return 0, false, nil
		}
	}
	linuxReadStatFn = func(pid int) ([]byte, error) {
		switch pid {
		case scrubbedPID:
			return []byte("910002 (sleep) S 1 910002 910002 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 20010 0 0\n"), nil
		case zombiePID:
			// Linux kernel returns 0-byte /proc/<pid>/environ on a 'Z' zombie!
			return []byte("910006 (sleep) Z 1 910006 910006 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 20010 0 0\n"), nil
		default:
			return nil, os.ErrNotExist
		}
	}

	t.Run("token-matched-and-parallel-env-i-helper-are-not-opaque", func(t *testing.T) {
		procs := map[int]unixProcInfo{
			tokenPID:            {pid: tokenPID, ppid: 1, pgid: tokenPID, uid: selfUID, start: "20010"},
			normalOtherPID:      {pid: normalOtherPID, ppid: parallelParentPID, pgid: parallelParentPID, uid: selfUID, start: "20010"},
			parallelParentPID:   {pid: parallelParentPID, ppid: 500, pgid: parallelParentPID, uid: selfUID, start: "20005"},
			parallelEmptyEnvPID: {pid: parallelEmptyEnvPID, ppid: parallelParentPID, pgid: parallelParentPID, uid: selfUID, start: "20010"},
			zombiePID:           {pid: zombiePID, ppid: 1, pgid: zombiePID, uid: selfUID, start: "20010"},
		}
		linuxReadEnvironFn = func(pid int) ([]byte, error) {
			switch pid {
			case tokenPID:
				return []byte("PATH=/usr/bin\x00" + SessionEnvKey + "=tok-abc\x00"), nil
			case normalOtherPID, parallelParentPID:
				return []byte("PATH=/usr/bin\x00HOME=/home/test\x00"), nil
			case parallelEmptyEnvPID, zombiePID:
				return []byte{}, nil
			default:
				return nil, os.ErrNotExist
			}
		}
		matches, opaque, err := findProcsBySessionTokenWithOpaqueOS(context.Background(), rootPID, "20000", "tok-abc", procs)
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if len(matches) != 1 || matches[tokenPID] != "20010" {
			t.Fatalf("matches = %v, want tokenPID", matches)
		}
		if opaque {
			t.Fatal("expected opaque=false for zombie empty-env and non-orphan parallel env -i helper")
		}
	})

	t.Run("live-orphan-scrubbed-empty-env-is-opaque", func(t *testing.T) {
		procs := map[int]unixProcInfo{
			scrubbedPID: {pid: scrubbedPID, ppid: 1, pgid: scrubbedPID, uid: selfUID, start: "20010"},
		}
		linuxReadEnvironFn = func(pid int) ([]byte, error) {
			if pid == scrubbedPID {
				return []byte{}, nil
			}
			return nil, os.ErrNotExist
		}
		matches, opaque, err := findProcsBySessionTokenWithOpaqueOS(context.Background(), rootPID, "20000", "tok-abc", procs)
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if len(matches) != 0 {
			t.Fatalf("matches = %v, want empty", matches)
		}
		if !opaque {
			t.Fatal("expected opaque=true for live orphan scrubbed empty-env execve({}, /bin/sleep) process")
		}
	})

	t.Run("uid-eacces-outside-fast-scan-range-and-nested-subreaper", func(t *testing.T) {
		origStat := linuxReadStatFn
		origUID := linuxStatProcUIDFn
		origEnv := linuxReadEnvironFn
		origFD := linuxReadFDDirFn
		origTGID := linuxReadStatusFn
		t.Cleanup(func() {
			linuxReadStatFn = origStat
			linuxStatProcUIDFn = origUID
			linuxReadEnvironFn = origEnv
			linuxReadFDDirFn = origFD
			linuxReadStatusFn = origTGID
		})

		const (
			farPID     = rootPID + 500 // strictly outside fast-scan rootPID+1..32!
			subreaper  = 600
			nestedTgt  = rootPID + 600
			emptyTokID = rootPID + 601
		)
		linuxReadStatFn = func(pid int) ([]byte, error) {
			switch pid {
			case farPID:
				return []byte(fmt.Sprintf("%d (far) S 1 %d %d 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 20015 0 0", farPID, farPID, farPID)), nil
			case subreaper:
				return []byte(fmt.Sprintf("%d (subreaper) S 300 %d %d 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 500 0 0", subreaper, subreaper, subreaper)), nil
			case nestedTgt:
				return []byte(fmt.Sprintf("%d (nested) S %d %d %d 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 20018 0 0", nestedTgt, subreaper, nestedTgt, nestedTgt)), nil
			case emptyTokID:
				return []byte(fmt.Sprintf("%d (emptytok) S %d %d %d 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 20019 0 0", emptyTokID, subreaper, emptyTokID, emptyTokID)), nil
			default:
				return nil, os.ErrNotExist
			}
		}
		linuxStatProcUIDFn = func(pid int) (uint32, bool, error) {
			if pid == farPID {
				return 0, false, syscall.EACCES
			}
			return selfUID, true, nil
		}
		linuxReadEnvironFn = func(pid int) ([]byte, error) {
			switch pid {
			case farPID:
				return nil, syscall.EACCES
			case nestedTgt:
				return []byte("PATH=/usr/bin\x00"), nil
			case emptyTokID:
				return []byte("PATH=/usr/bin\x00" + SessionEnvKey + "=\x00"), nil
			default:
				return nil, os.ErrNotExist
			}
		}

		// Verify linuxParseProcStatKeepUIDUnknown preserves out-of-range UID EACCES!
		farInfo, ok := linuxParseProcStatKeepUIDUnknown(strconv.Itoa(farPID))
		if !ok || !farInfo.uidUnknown || farInfo.start != "20015" {
			t.Fatalf("expected farPID retained with uidUnknown=true, got (%+v, %v)", farInfo, ok)
		}

		procs := map[int]unixProcInfo{
			farPID:     farInfo,
			subreaper:  {pid: subreaper, ppid: 300, pgid: subreaper, sid: subreaper, uid: selfUID, start: "500"},
			nestedTgt:  {pid: nestedTgt, ppid: subreaper, pgid: nestedTgt, sid: nestedTgt, uid: selfUID, start: "20018"},
			emptyTokID: {pid: emptyTokID, ppid: subreaper, pgid: emptyTokID, sid: emptyTokID, uid: selfUID, start: "20019"},
		}
		det, err := findProcsBySessionTokenDetailedOS(context.Background(), rootPID, "20000", "tok-abc", procs)
		if err != nil {
			t.Fatalf("findProcsBySessionTokenDetailedOS err = %v", err)
		}
		for _, wantPID := range []int{farPID, nestedTgt, emptyTokID} {
			if _, found := det.opaquePIDs[wantPID]; !found {
				t.Fatalf("P1-1 violated: expected pid %d in opaquePIDs, got %+v", wantPID, det.opaquePIDs)
			}
		}

		// Also verify full-range pipe scan marks out-of-range UID EACCES incomplete!
		outR, outW, pipeErr := os.Pipe()
		if pipeErr != nil {
			t.Fatal(pipeErr)
		}
		defer outR.Close()
		defer outW.Close()
		holders, hErr := findProcsHoldingPipesOS(context.Background(), rootPID, "20000", outR, nil, map[int]unixProcInfo{farPID: farInfo})
		if hErr != nil {
			t.Fatalf("findProcsHoldingPipesOS err = %v", hErr)
		}
		if !holders.incomplete {
			t.Fatal("P1-1 violated: expected out-of-range UID EACCES to mark full pipe scan incomplete")
		}
		if _, found := holders.incompletePIDs[farPID]; !found {
			t.Fatalf("P1-1 violated: expected farPID %d in incompletePIDs, got %+v", farPID, holders.incompletePIDs)
		}
	})
}

type fakeProcDirEntry struct {
	name string
}

func (f fakeProcDirEntry) Name() string               { return f.name }
func (f fakeProcDirEntry) IsDir() bool                { return true }
func (f fakeProcDirEntry) Type() os.FileMode          { return os.ModeDir }
func (f fakeProcDirEntry) Info() (os.FileInfo, error) { return nil, nil }

// TestTwentyOneLifecycle verifies P1-2:
// When /proc/<pid>/stat consistently returns EPERM while /proc/<pid>/environ
// holds our valid session token, repeated AliveStatus() queries MUST return
// ProcessUnknown every single time (NEVER ProcessDead, identity retained with
// startUnknown=true!) until /proc/<pid> transitions to ENOENT or confirmed zombie!
func TestTwentyOneLifecycle(t *testing.T) {
	t.Run("stat-and-key", func(t *testing.T) {
		origProcDir := linuxReadProcDirFn
		origStatus := linuxReadStatusFn
		origStat := linuxReadStatFn
		origStatUID := linuxStatProcUIDFn
		origEnv := linuxReadEnvironFn
		t.Cleanup(func() {
			linuxReadProcDirFn = origProcDir
			linuxReadStatusFn = origStatus
			linuxReadStatFn = origStat
			linuxStatProcUIDFn = origStatUID
			linuxReadEnvironFn = origEnv
		})

		const (
			rootPID   = 920000
			targetPID = 920001
			tok       = "tok-round21-stat-eperm"
		)
		selfUID := uint32(os.Getuid())
		var targetPhase int // 0 = stat EPERM + valid token; 1 = ENOENT; 2 = zombie in status

		linuxReadProcDirFn = func() ([]os.DirEntry, error) {
			if targetPhase == 1 {
				return nil, nil
			}
			return []os.DirEntry{fakeProcDirEntry{name: strconv.Itoa(targetPID)}}, nil
		}
		linuxReadStatusFn = func(pid int) ([]byte, error) {
			if pid != targetPID {
				return nil, os.ErrNotExist
			}
			switch targetPhase {
			case 0:
				return []byte(fmt.Sprintf("Name:\tworker\nState:\tS (sleeping)\nTgid:\t%d\nPid:\t%d\n", targetPID, targetPID)), nil
			case 2:
				return []byte(fmt.Sprintf("Name:\tworker\nState:\tZ (zombie)\nTgid:\t%d\nPid:\t%d\n", targetPID, targetPID)), nil
			default:
				return nil, os.ErrNotExist
			}
		}
		linuxReadStatFn = func(pid int) ([]byte, error) {
			if pid == targetPID && targetPhase != 1 {
				return nil, syscall.EPERM
			}
			return nil, os.ErrNotExist
		}
		linuxStatProcUIDFn = func(pid int) (uint32, bool, error) {
			if pid == targetPID && targetPhase != 1 {
				return selfUID, true, nil
			}
			return 0, false, nil
		}
		linuxReadEnvironFn = func(pid int) ([]byte, error) {
			if pid == targetPID && targetPhase == 0 {
				return []byte("PATH=/usr/bin\x00" + SessionEnvKey + "=" + tok + "\x00"), nil
			}
			return nil, os.ErrNotExist
		}

		unreg := RegisterActiveSessionTokenForTest(tok)
		defer unreg()

		pt := &ProcessTree{
			pgid:         rootPID,
			rootStart:    "20000",
			sessionToken: tok,
			descendants:  make(map[int]trackedUnixDesc),
		}

		// 5 consecutive queries while stat=EPERM + valid environ token:
		// EVERY query MUST return ProcessUnknown (NEVER ProcessDead!) and
		// retain targetPID with startUnknown=true!
		for i := 1; i <= 5; i++ {
			st := pt.AliveStatus()
			if st != ProcessUnknown {
				t.Fatalf("query #%d with stat=EPERM + valid token: got %v, want ProcessUnknown", i, st)
			}
			pt.mu.Lock()
			rec, ok := pt.descendants[targetPID]
			pt.mu.Unlock()
			if !ok || !rec.startUnknown {
				t.Fatalf("query #%d: expected targetPID retained with startUnknown=true, got (%+v, %v)", i, rec, ok)
			}
		}

		// Transition to confirmed zombie ('Z' in status while stat still EPERM)
		// -> MUST cleanly report ProcessDead and remove targetPID!
		targetPhase = 2
		if st := pt.AliveStatus(); st != ProcessDead {
			t.Fatalf("after zombie transition: got %v, want ProcessDead", st)
		}
		pt.mu.Lock()
		_, stillTracked := pt.descendants[targetPID]
		pt.mu.Unlock()
		if stillTracked {
			t.Fatal("expected targetPID deleted after zombie transition")
		}

		// Repeat starting from phase 0, then transition to ENOENT -> ProcessDead!
		targetPhase = 0
		if st := pt.AliveStatus(); st != ProcessUnknown {
			t.Fatalf("re-acquire with stat=EPERM: got %v, want ProcessUnknown", st)
		}
		targetPhase = 1
		if st := pt.AliveStatus(); st != ProcessDead {
			t.Fatalf("after ENOENT transition: got %v, want ProcessDead", st)
		}
	})
}
