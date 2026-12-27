//go:build linux

package procutil

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func linuxParseProcStatErr(pidStr string) (unixProcInfo, bool, error) {
	pid, err := strconv.Atoi(pidStr)
	if err != nil || pid <= 1 {
		return unixProcInfo{}, false, nil
	}
	b, err := os.ReadFile(filepath.Join("/proc", pidStr, "stat"))
	if err != nil {
		if os.IsNotExist(err) || errors.Is(err, syscall.ESRCH) {
			return unixProcInfo{}, false, nil
		}
		return unixProcInfo{}, false, err
	}
	// Comm field is enclosed in parentheses and may contain spaces; split after last ')'.
	idx := bytes.LastIndexByte(b, ')')
	if idx < 0 || idx+2 >= len(b) {
		return unixProcInfo{}, false, nil
	}
	fields := strings.Fields(string(b[idx+2:]))
	// Field 3 (state)=fields[0], field 4 (ppid)=fields[1], field 5 (pgrp)=fields[2], field 22 (starttime)=fields[19].
	if len(fields) <= 19 {
		return unixProcInfo{}, false, nil
	}
	if fields[0] == "Z" || fields[0] == "X" {
		return unixProcInfo{}, false, nil
	}
	ppid, err1 := strconv.Atoi(fields[1])
	pgid, err2 := strconv.Atoi(fields[2])
	if err1 != nil || err2 != nil {
		return unixProcInfo{}, false, nil
	}
	var uid uint32
	if st, statErr := os.Stat(filepath.Join("/proc", pidStr)); statErr == nil {
		if sys, ok := st.Sys().(*syscall.Stat_t); ok {
			uid = sys.Uid
		}
	}
	return unixProcInfo{
		pid:   pid,
		ppid:  ppid,
		pgid:  pgid,
		uid:   uid,
		start: fields[19],
	}, true, nil
}

func linuxParseProcStat(pidStr string) (unixProcInfo, bool) {
	info, ok, _ := linuxParseProcStatErr(pidStr)
	return info, ok
}

func linuxProcTGID(pid int) (int, bool) {
	if pid <= 1 {
		return 0, false
	}
	b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "status"))
	if err != nil {
		return 0, false
	}
	for _, line := range bytes.Split(b, []byte{'\n'}) {
		if bytes.HasPrefix(line, []byte("Tgid:")) {
			s := strings.TrimSpace(string(line[len("Tgid:"):]))
			tgid, convErr := strconv.Atoi(s)
			return tgid, convErr == nil && tgid > 0
		}
	}
	return 0, false
}

func linuxFDHasPeerAccessMode(pid int, fdName string, wantWrite bool) bool {
	b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "fdinfo", fdName))
	if err != nil {
		return false
	}
	for _, line := range bytes.Split(b, []byte{'\n'}) {
		if bytes.HasPrefix(line, []byte("flags:")) {
			s := strings.TrimSpace(string(line[len("flags:"):]))
			flags, convErr := strconv.ParseUint(s, 8, 64)
			if convErr != nil {
				return false
			}
			accMode := flags & unix.O_ACCMODE
			if wantWrite {
				return accMode == unix.O_WRONLY || accMode == unix.O_RDWR
			}
			return accMode == unix.O_RDONLY || accMode == unix.O_RDWR
		}
	}
	return false
}

func linuxStartAtOrAfterRoot(procStart, rootStart string) bool {
	if rootStart == "" {
		return true
	}
	rootTick, err1 := strconv.ParseUint(rootStart, 10, 64)
	if err1 != nil || rootTick == 0 {
		return true
	}
	pTick, err2 := strconv.ParseUint(procStart, 10, 64)
	if err2 != nil {
		return false
	}
	if rootTick > 100 && pTick < rootTick-100 {
		return false
	}
	return true
}

func lookupUnixProc(pid int) (unixProcInfo, bool, error) {
	if pid <= 1 {
		return unixProcInfo{}, false, nil
	}
	// On Linux, /proc/<tid>/stat succeeds for threads (CLONE_THREAD) inside our
	// own or another process! Verify Tgid == pid so a thread TID is NEVER
	// mistaken for a standalone process.
	tgid, ok := linuxProcTGID(pid)
	if !ok || tgid != pid {
		return unixProcInfo{}, false, nil
	}
	return linuxParseProcStatErr(strconv.Itoa(pid))
}

func listUnixProcsOS(ctx context.Context) (map[int]unixProcInfo, error) {
	if err := runUnixEnumHook(ctx); err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	procs := make(map[int]unixProcInfo, len(entries))
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		info, ok := linuxParseProcStat(ent.Name())
		if !ok {
			continue
		}
		procs[info.pid] = info
	}
	return procs, nil
}

func linuxEnvironHasExact(envBytes, needle []byte) bool {
	for _, entry := range bytes.Split(envBytes, []byte{0}) {
		if bytes.Equal(entry, needle) {
			return true
		}
	}
	return false
}

func findProcsBySessionTokenOS(ctx context.Context, token string, procs map[int]unixProcInfo) (map[int]string, error) {
	if token == "" {
		return nil, nil
	}
	if err := runUnixEnvEnumHook(ctx); err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if procs == nil {
		var err error
		procs, err = listUnixProcsOS(ctx)
		if err != nil {
			return nil, err
		}
	}
	needleBytes := []byte(SessionEnvKey + "=" + token)
	selfPID := os.Getpid()
	matches := make(map[int]string)

	for pid, info := range procs {
		if pid <= 1 || pid == selfPID {
			continue
		}
		envBytes, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "environ"))
		if err != nil {
			continue
		}
		if linuxEnvironHasExact(envBytes, needleBytes) {
			matches[pid] = info.start
		}
	}
	return matches, nil
}

func linuxPipeInodeLinkForFile(f *os.File) (string, bool) {
	if f == nil {
		return "", false
	}
	rc, err := f.SyscallConn()
	if err != nil {
		return "", false
	}
	var link string
	var ok bool
	_ = rc.Control(func(fd uintptr) {
		var st unix.Stat_t
		if unix.Fstat(int(fd), &st) == nil && st.Ino != 0 {
			link = fmt.Sprintf("pipe:[%d]", st.Ino)
			ok = true
		}
	})
	return link, ok
}

// findProcsHoldingPipesFastOS probes the immediate PID neighborhood of rootPID
// via /proc/<pid>/fd BEFORE doing a full /proc scan so short-lived detached
// stdio handoffs are captured before closing stdio.
// Strictly skips self/parent PIDs, rejects Linux thread TIDs (Tgid != pid or
// Tgid == os.Getpid()), enforces rootStart lower bound, and verifies via
// /proc/<pid>/fdinfo/<fd> flags that the peer holds the OPPOSITE pipe access
// mode (O_WRONLY/O_RDWR for our stdout read-end; O_RDONLY/O_RDWR for our stdin
// write-end) so our own process or sibling readers can NEVER match!
func findProcsHoldingPipesFastOS(ctx context.Context, rootPID int, rootStart string, outR, inW *os.File) (map[int]string, error) {
	if err := runUnixEnumHook(ctx); err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	// wantTargets maps "pipe:[<ino>]" -> wantWrite (true for outR peer, false for inW peer).
	wantTargets := make(map[string]bool, 2)
	if link, ok := linuxPipeInodeLinkForFile(outR); ok {
		wantTargets[link] = true
	}
	if link, ok := linuxPipeInodeLinkForFile(inW); ok {
		wantTargets[link] = false
	}
	if len(wantTargets) == 0 || rootPID <= 1 {
		return nil, nil
	}
	selfPID := os.Getpid()
	selfPPID := os.Getppid()
	selfUID := uint32(os.Getuid())
	matches := make(map[int]string)
	for delta := 1; delta <= 256; delta++ {
		pid := rootPID + delta
		if pid <= 1 || pid == selfPID || (selfPPID > 1 && pid == selfPPID) || pid == rootPID {
			continue
		}
		// Reject Linux thread TIDs (whose /proc/<tid>/fd aliases their parent TGID's
		// FDs — including our own process's outR/inW!).
		tgid, ok := linuxProcTGID(pid)
		if !ok || tgid != pid || tgid == selfPID || (selfPPID > 1 && tgid == selfPPID) {
			continue
		}
		fdDir := filepath.Join("/proc", strconv.Itoa(pid), "fd")
		entries, err := os.ReadDir(fdDir)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			target, rErr := os.Readlink(filepath.Join(fdDir, ent.Name()))
			if rErr != nil {
				continue
			}
			wantWrite, wanted := wantTargets[target]
			if !wanted {
				continue
			}
			if !linuxFDHasPeerAccessMode(pid, ent.Name(), wantWrite) {
				continue
			}
			if info, ok, lErr := lookupUnixProc(pid); lErr == nil && ok && info.uid == selfUID && info.start != "" && linuxStartAtOrAfterRoot(info.start, rootStart) {
				matches[pid] = info.start
			}
			break
		}
	}
	return matches, nil
}

// findProcsHoldingPipesOS positively identifies live same-UID processes holding
// the PEER end of our LSP stdout/stdin pipes on Linux by matching fstat
// pipe:[<ino>] against /proc/<pid>/fd/* symlinks AND verifying the opposite
// access mode via /proc/<pid>/fdinfo/<fd> flags (P1-A, P2-A).
func findProcsHoldingPipesOS(ctx context.Context, rootPID int, rootStart string, outR, inW *os.File, procs map[int]unixProcInfo) (map[int]string, error) {
	wantTargets := make(map[string]bool, 2)
	if link, ok := linuxPipeInodeLinkForFile(outR); ok {
		wantTargets[link] = true
	}
	if link, ok := linuxPipeInodeLinkForFile(inW); ok {
		wantTargets[link] = false
	}
	if len(wantTargets) == 0 {
		return nil, nil
	}
	if procs == nil {
		var err error
		procs, err = listUnixProcsOS(ctx)
		if err != nil {
			return nil, err
		}
	}
	selfPID := os.Getpid()
	selfPPID := os.Getppid()
	selfUID := uint32(os.Getuid())
	matches := make(map[int]string)
	for pid, info := range procs {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if pid <= 1 || pid == selfPID || (selfPPID > 1 && pid == selfPPID) || pid == rootPID || info.uid != selfUID {
			continue
		}
		if !linuxStartAtOrAfterRoot(info.start, rootStart) {
			continue
		}
		tgid, ok := linuxProcTGID(pid)
		if !ok || tgid != pid || tgid == selfPID || (selfPPID > 1 && tgid == selfPPID) {
			continue
		}
		fdDir := filepath.Join("/proc", strconv.Itoa(pid), "fd")
		entries, err := os.ReadDir(fdDir)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			target, rErr := os.Readlink(filepath.Join(fdDir, ent.Name()))
			if rErr != nil {
				continue
			}
			wantWrite, wanted := wantTargets[target]
			if !wanted {
				continue
			}
			if !linuxFDHasPeerAccessMode(pid, ent.Name(), wantWrite) {
				continue
			}
			matches[pid] = info.start
			break
		}
	}
	return matches, nil
}

// WaitExitedNoReap blocks until child pid has exited WITHOUT reaping its zombie
// (POSIX waitid WEXITED|WNOWAIT). Returning true guarantees the child's PID and
// PGID remain kernel-pinned and unrecyclable until the caller runs cmd.Wait().
func WaitExitedNoReap(pid int) bool {
	if pid <= 1 {
		return false
	}
	var siginfo unix.Siginfo
	for {
		err := unix.Waitid(unix.P_PID, pid, &siginfo, unix.WEXITED|unix.WNOWAIT, nil)
		if err == nil {
			return true
		}
		if errors.Is(err, unix.EINTR) {
			continue
		}
		return false
	}
}
