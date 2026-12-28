//go:build linux

package procutil

import (
	"context"
	"errors"
	"io/fs"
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
}
