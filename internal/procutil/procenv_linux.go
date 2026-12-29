//go:build linux

package procutil

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

var (
	linuxReadProcDirFn = func() ([]os.DirEntry, error) {
		return os.ReadDir("/proc")
	}
	linuxReadStatusFn = func(pid int) ([]byte, error) {
		return os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "status"))
	}
	linuxReadStatFn = func(pid int) ([]byte, error) {
		return os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	}
	linuxStatProcUIDFn = func(pid int) (uint32, bool, error) {
		st, err := os.Stat(filepath.Join("/proc", strconv.Itoa(pid)))
		if err != nil {
			if isLinuxNotExistErr(err) {
				return 0, false, nil
			}
			return 0, false, err
		}
		sys, ok := st.Sys().(*syscall.Stat_t)
		if !ok {
			return 0, false, nil
		}
		return sys.Uid, true, nil
	}
	linuxReadEnvironFn = func(pid int) ([]byte, error) {
		return os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "environ"))
	}
	linuxReadFDDirFn = func(pid int) ([]os.DirEntry, error) {
		return os.ReadDir(filepath.Join("/proc", strconv.Itoa(pid), "fd"))
	}
	linuxReadlinkFDFn = func(pid int, fdName string) (string, error) {
		return os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "fd", fdName))
	}
	linuxReadFDInfoFn = func(pid int, fdName string) ([]byte, error) {
		return os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "fdinfo", fdName))
	}
)

func linuxParseProcStatErr(pidStr string) (unixProcInfo, bool, error) {
	pid, err := strconv.Atoi(pidStr)
	if err != nil || pid <= 1 {
		return unixProcInfo{}, false, nil
	}
	b, err := linuxReadStatFn(pid)
	if err != nil {
		if isLinuxNotExistErr(err) {
			return unixProcInfo{}, false, nil
		}
		return unixProcInfo{}, false, err
	}
	parsed, ok := parseLinuxProcStatBytes(pid, b)
	if !ok {
		return unixProcInfo{}, false, nil
	}
	uid, uidOK, statErr := linuxStatProcUIDFn(pid)
	if statErr != nil {
		return unixProcInfo{}, false, statErr
	}
	if !uidOK {
		return unixProcInfo{}, false, nil
	}
	return unixProcInfo{
		pid:   parsed.pid,
		ppid:  parsed.ppid,
		pgid:  parsed.pgid,
		sid:   parsed.sid,
		uid:   uid,
		start: parsed.start,
	}, true, nil
}

// linuxParseProcStatKeepUIDUnknown parses /proc/<pid>/stat and /proc/<pid> UID
// WITHOUT silently dropping non-ENOENT UID/stat EACCES/EPERM errors across the
// full /proc scan range (P1-1!).
func linuxParseProcStatKeepUIDUnknown(pidStr string) (unixProcInfo, bool) {
	pid, err := strconv.Atoi(pidStr)
	if err != nil || pid <= 1 {
		return unixProcInfo{}, false
	}
	b, statErr := linuxReadStatFn(pid)
	if statErr != nil {
		if isLinuxNotExistErr(statErr) {
			return unixProcInfo{}, false
		}
		// /proc/<pid>/stat returned EACCES/EPERM: check UID; if UID also fails
		// or matches selfUID, retain pid with uidUnknown=true so full scans
		// mark it opaque/incomplete instead of silently dropping it!
		uid, uidOK, uErr := linuxStatProcUIDFn(pid)
		if uErr == nil && uidOK && uid != uint32(os.Getuid()) {
			return unixProcInfo{}, false
		}
		if uErr != nil && isLinuxNotExistErr(uErr) {
			return unixProcInfo{}, false
		}
		return unixProcInfo{pid: pid, uidUnknown: true}, true
	}
	parsed, ok := parseLinuxProcStatBytes(pid, b)
	if !ok {
		return unixProcInfo{}, false
	}
	uid, uidOK, uErr := linuxStatProcUIDFn(pid)
	if uErr != nil {
		if isLinuxNotExistErr(uErr) {
			return unixProcInfo{}, false
		}
		return unixProcInfo{
			pid:        parsed.pid,
			ppid:       parsed.ppid,
			pgid:       parsed.pgid,
			sid:        parsed.sid,
			uidUnknown: true,
			start:      parsed.start,
		}, true
	}
	if !uidOK {
		return unixProcInfo{}, false
	}
	return unixProcInfo{
		pid:   parsed.pid,
		ppid:  parsed.ppid,
		pgid:  parsed.pgid,
		sid:   parsed.sid,
		uid:   uid,
		start: parsed.start,
	}, true
}

func linuxParseProcStat(pidStr string) (unixProcInfo, bool) {
	info, ok, _ := linuxParseProcStatErr(pidStr)
	return info, ok
}

func linuxProcTGIDErr(pid int) (int, bool, error) {
	if pid <= 1 {
		return 0, false, nil
	}
	b, err := linuxReadStatusFn(pid)
	if err != nil {
		if isLinuxNotExistErr(err) {
			return 0, false, nil
		}
		return 0, false, err
	}
	tgid, ok := parseLinuxStatusTGID(b)
	return tgid, ok, nil
}

func linuxFDHasPeerAccessModeErr(pid int, fdName string, wantWrite bool) (bool, error) {
	b, err := linuxReadFDInfoFn(pid, fdName)
	if err != nil {
		if isLinuxNotExistErr(err) {
			return false, nil
		}
		return false, err
	}
	return parseLinuxFDInfoPeerAccessMode(b, wantWrite), nil
}

func lookupUnixProc(pid int) (unixProcInfo, bool, error) {
	if pid <= 1 {
		return unixProcInfo{}, false, nil
	}
	statusBytes, statusErr := linuxReadStatusFn(pid)
	var statBytes []byte
	var statErr error
	if statusErr == nil {
		if tgid, ok := parseLinuxStatusTGID(statusBytes); ok && tgid == pid {
			statBytes, statErr = linuxReadStatFn(pid)
		}
	} else if !isLinuxNotExistErr(statusErr) {
		statBytes, statErr = linuxReadStatFn(pid)
	}
	parsed, ok, err := classifyLinuxProcLookup(pid, statusBytes, statusErr, statBytes, statErr)
	if err != nil || !ok {
		return unixProcInfo{}, false, err
	}
	uid, uidOK, statOSErr := linuxStatProcUIDFn(pid)
	if statOSErr != nil {
		return unixProcInfo{}, false, statOSErr
	}
	if !uidOK {
		return unixProcInfo{}, false, nil
	}
	return unixProcInfo{
		pid:   parsed.pid,
		ppid:  parsed.ppid,
		pgid:  parsed.pgid,
		sid:   parsed.sid,
		uid:   uid,
		start: parsed.start,
	}, true, nil
}

func listUnixProcsOS(ctx context.Context) (map[int]unixProcInfo, error) {
	if err := runUnixEnumHook(ctx); err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	entries, err := linuxReadProcDirFn()
	if err != nil {
		return nil, err
	}
	procs := make(map[int]unixProcInfo, len(entries))
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		info, ok := linuxParseProcStatKeepUIDUnknown(ent.Name())
		if !ok {
			continue
		}
		procs[info.pid] = info
	}
	return procs, nil
}

func findProcsBySessionTokenOS(ctx context.Context, token string, procs map[int]unixProcInfo) (map[int]string, error) {
	res, err := findProcsBySessionTokenDetailedOS(ctx, 0, "", token, procs)
	return res.matches, err
}

func findProcsBySessionTokenWithOpaqueOS(ctx context.Context, rootPID int, rootStart, token string, procs map[int]unixProcInfo) (map[int]string, bool, error) {
	res, err := findProcsBySessionTokenDetailedOS(ctx, rootPID, rootStart, token, procs)
	return res.matches, res.opaqueGeneral || len(res.opaquePIDs) > 0, err
}

func findProcsBySessionTokenDetailedOS(ctx context.Context, rootPID int, rootStart, token string, procs map[int]unixProcInfo) (unixOpaqueScanResult, error) {
	var res unixOpaqueScanResult
	if token == "" {
		return res, nil
	}
	if err := runUnixEnvEnumHook(ctx); err != nil {
		return res, err
	}
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	if procs == nil {
		var err error
		procs, err = listUnixProcsOS(ctx)
		if err != nil {
			return res, err
		}
	}
	prefixBytes := []byte(SessionEnvKey + "=")
	needleBytes := []byte(SessionEnvKey + "=" + token)
	selfPID := os.Getpid()
	selfPPID := os.Getppid()
	selfUID := uint32(os.Getuid())
	res.matches = make(map[int]string)
	res.opaquePIDs = make(map[int]string)

	parsedProcs := make(map[int]linuxProcStatParsed, len(procs))
	for pid, info := range procs {
		parsedProcs[pid] = linuxProcStatParsed{
			pid:   info.pid,
			ppid:  info.ppid,
			pgid:  info.pgid,
			sid:   info.sid,
			start: info.start,
		}
	}

	for pid, info := range procs {
		if pid <= 1 || pid == selfPID || (selfPPID > 1 && pid == selfPPID) || pid == rootPID {
			continue
		}
		if !info.uidUnknown && info.uid != selfUID {
			continue
		}
		// Full-range UID/stat EACCES/EPERM outside the fast-scan PID range (P1-1, P1-2):
		// cannot confirm PID belongs to another UID -> inspect environ or treat as opaque!
		if info.uidUnknown {
			if info.start != "" && !linuxStartAtOrAfterRoot(info.start, rootStart) {
				continue
			}
			envBytes, err := linuxReadEnvironFn(pid)
			if err == nil && linuxEnvironHasExact(envBytes, needleBytes) {
				res.matches[pid] = info.start
				continue
			}
			if err == nil && linuxEnvironHasRegisteredOtherSessionToken(envBytes, prefixBytes, token, isRegisteredOtherSessionToken) {
				continue
			}
			if err != nil && isLinuxNotExistErr(err) {
				continue
			}
			if _, stillLive, statErr := linuxParseProcStatErr(strconv.Itoa(pid)); stillLive {
				res.opaquePIDs[pid] = info.start
			} else if statErr != nil && !isLinuxNotExistErr(statErr) {
				if statusBytes, sErr := linuxReadStatusFn(pid); sErr == nil && parseLinuxStatusDead(statusBytes) {
					continue
				}
				res.opaquePIDs[pid] = info.start
			}
			continue
		}
		isDetached := isLinuxDetachedOrSubreaperCandidate(parsedProcs[pid], parsedProcs, selfPID, rootPID, rootStart)
		envBytes, err := linuxReadEnvironFn(pid)
		if err != nil {
			if isLinuxEnvironOpaqueWithRegistry(nil, err, isDetached, prefixBytes, token, info.start, rootStart, isRegisteredOtherSessionToken) {
				// On Linux, a dying/zombie process mid-do_exit() can return
				// EACCES on /proc/<pid>/environ right before becoming 'Z'/ENOENT.
				// Re-check /proc/<pid>/stat: ignore already-dead/zombie PIDs!
				if _, stillLive, statErr := linuxParseProcStatErr(strconv.Itoa(pid)); stillLive || (statErr != nil && !isLinuxNotExistErr(statErr)) {
					res.opaquePIDs[pid] = info.start
				}
			}
			continue
		}
		if linuxEnvironHasExact(envBytes, needleBytes) {
			res.matches[pid] = info.start
			continue
		}
		if isLinuxEnvironOpaqueWithRegistry(envBytes, nil, isDetached, prefixBytes, token, info.start, rootStart, isRegisteredOtherSessionToken) {
			// On Linux, reading /proc/<zombie>/environ succeeds with 0 bytes
			// (err == nil) after exit_mm() clears task->mm! Re-check stat so a
			// just-killed zombie (e.g. our own SIGKILL'd /bin/sleep) NEVER
			// triggers a false opaque hold!
			if _, stillLive, statErr := linuxParseProcStatErr(strconv.Itoa(pid)); stillLive {
				res.opaquePIDs[pid] = info.start
			} else if statErr != nil && !isLinuxNotExistErr(statErr) {
				if statusBytes, sErr := linuxReadStatusFn(pid); sErr == nil && parseLinuxStatusDead(statusBytes) {
					continue
				}
				res.opaquePIDs[pid] = info.start
			}
		}
	}
	return res, nil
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
// stdio handoffs are captured before closing stdio, recording stdout and stdin
// peer holders independently (P1-1, P1-3).
func findProcsHoldingPipesFastOS(ctx context.Context, rootPID int, rootStart string, outR, inW *os.File) (pipeEndpointHolders, error) {
	res := newPipeEndpointHolders()
	if err := runUnixEnumHook(ctx); err != nil {
		return res, err
	}
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	outLink, hasOut := linuxPipeInodeLinkForFile(outR)
	inLink, hasIn := linuxPipeInodeLinkForFile(inW)
	if (!hasOut && !hasIn) || rootPID <= 1 {
		return res, nil
	}
	selfPID := os.Getpid()
	selfPPID := os.Getppid()
	selfUID := uint32(os.Getuid())
	for delta := 1; delta <= 32; delta++ {
		pid := rootPID + delta
		if pid <= 1 || pid == selfPID || (selfPPID > 1 && pid == selfPPID) || pid == rootPID {
			continue
		}
		pidStr := strconv.Itoa(pid)
		outFD, inFD := "", ""
		markIncompleteIfCandidate := func(fdErr error) {
			info, ok, lErr := linuxParseProcStatErr(pidStr)
			if shouldMarkLinuxFDIncomplete(fdErr, info.uid, selfUID, info.start, rootStart, ok, lErr) {
				res.markIncompletePID(pid, info.start)
			}
		}
		checkFD := func(fdName string) {
			target, rErr := linuxReadlinkFDFn(pid, fdName)
			if rErr != nil {
				markIncompleteIfCandidate(rErr)
				return
			}
			if hasOut && outFD == "" && target == outLink {
				outFD = fdName
			}
			if hasIn && inFD == "" && target == inLink {
				inFD = fdName
			}
		}
		checkFD("1")
		checkFD("0")
		if (hasOut && outFD == "") || (hasIn && inFD == "") {
			entries, err := linuxReadFDDirFn(pid)
			if err != nil {
				markIncompleteIfCandidate(err)
				continue
			}
			for _, ent := range entries {
				name := ent.Name()
				if name == "0" || name == "1" {
					continue
				}
				checkFD(name)
				if (!hasOut || outFD != "") && (!hasIn || inFD != "") {
					break
				}
			}
		}
		if outFD == "" && inFD == "" {
			continue
		}
		tgid, ok, tgidErr := linuxProcTGIDErr(pid)
		if tgidErr != nil {
			res.markIncompletePID(pid, "")
			continue
		}
		if !ok || tgid != pid || tgid == selfPID || (selfPPID > 1 && tgid == selfPPID) {
			continue
		}
		outMatched, inMatched := false, false
		if outFD != "" {
			m, fdErr := linuxFDHasPeerAccessModeErr(pid, outFD, true)
			if fdErr != nil {
				markIncompleteIfCandidate(fdErr)
			}
			outMatched = m
		}
		if inFD != "" {
			m, fdErr := linuxFDHasPeerAccessModeErr(pid, inFD, false)
			if fdErr != nil {
				markIncompleteIfCandidate(fdErr)
			}
			inMatched = m
		}
		if !outMatched && !inMatched {
			continue
		}
		if info, ok, lErr := linuxParseProcStatErr(pidStr); lErr == nil && ok && info.uid == selfUID && info.start != "" && linuxStartAtOrAfterRoot(info.start, rootStart) {
			h := unixPipeHolder{start: info.start, pgid: info.pgid}
			if outMatched {
				res.outHolders[pid] = h
			}
			if inMatched {
				res.inHolders[pid] = h
			}
		} else if lErr != nil && !isLinuxNotExistErr(lErr) {
			res.markIncompletePID(pid, "")
		}
	}
	return res, nil
}

// findProcsHoldingPipesOS positively identifies live same-UID processes holding
// the PEER end of our LSP stdout/stdin pipes on Linux independently per endpoint
// by matching fstat pipe:[<ino>] against /proc/<pid>/fd/* symlinks AND verifying
// the opposite access mode via /proc/<pid>/fdinfo/<fd> flags (P1-1, P1-3).
func findProcsHoldingPipesOS(ctx context.Context, rootPID int, rootStart string, outR, inW *os.File, procs map[int]unixProcInfo) (pipeEndpointHolders, error) {
	res := newPipeEndpointHolders()
	outLink, hasOut := linuxPipeInodeLinkForFile(outR)
	inLink, hasIn := linuxPipeInodeLinkForFile(inW)
	if !hasOut && !hasIn {
		return res, nil
	}
	if procs == nil {
		var err error
		procs, err = listUnixProcsOS(ctx)
		if err != nil {
			return res, err
		}
	}
	selfPID := os.Getpid()
	selfPPID := os.Getppid()
	selfUID := uint32(os.Getuid())
	for pid, info := range procs {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		if pid <= 1 || pid == selfPID || (selfPPID > 1 && pid == selfPPID) || pid == rootPID || (!info.uidUnknown && info.uid != selfUID) {
			continue
		}
		if info.uidUnknown {
			if info.start == "" || linuxStartAtOrAfterRoot(info.start, rootStart) {
				res.markIncompletePID(pid, info.start)
			}
			continue
		}
		if !linuxStartAtOrAfterRoot(info.start, rootStart) {
			continue
		}
		tgid, ok, tgidErr := linuxProcTGIDErr(pid)
		if tgidErr != nil {
			res.markIncompletePID(pid, info.start)
			continue
		}
		if !ok || tgid != pid || tgid == selfPID || (selfPPID > 1 && tgid == selfPPID) {
			continue
		}
		pidStr := strconv.Itoa(pid)
		markFullIncomplete := func(fdErr error) {
			if fdErr == nil || isLinuxNotExistErr(fdErr) {
				return
			}
			// On Linux, a SIGKILL'd process mid-do_exit() can transiently return
			// EACCES on /proc/<pid>/fd during exit_mm() right before turning
			// into a zombie ('Z') or disappearing (ENOENT). Re-check /proc/<pid>/stat:
			// if the process is ALREADY confirmed dead/zombie (ok==false && lErr==nil),
			// do not treat the do_exit() teardown race as a live inaccessible process!
			if _, stillLive, lErr := linuxParseProcStatErr(pidStr); lErr == nil && !stillLive {
				return
			}
			res.markIncompletePID(pid, info.start)
		}
		entries, err := linuxReadFDDirFn(pid)
		if err != nil {
			markFullIncomplete(err)
			continue
		}
		outMatched, inMatched := false, false
		for _, ent := range entries {
			name := ent.Name()
			target, rErr := linuxReadlinkFDFn(pid, name)
			if rErr != nil {
				markFullIncomplete(rErr)
				continue
			}
			if hasOut && !outMatched && target == outLink {
				m, fdErr := linuxFDHasPeerAccessModeErr(pid, name, true)
				if fdErr != nil {
					markFullIncomplete(fdErr)
				} else if m {
					outMatched = true
				}
			}
			if hasIn && !inMatched && target == inLink {
				m, fdErr := linuxFDHasPeerAccessModeErr(pid, name, false)
				if fdErr != nil {
					markFullIncomplete(fdErr)
				} else if m {
					inMatched = true
				}
			}
			if (!hasOut || outMatched) && (!hasIn || inMatched) {
				break
			}
		}
		if outMatched || inMatched {
			h := unixPipeHolder{start: info.start, pgid: info.pgid}
			if outMatched {
				res.outHolders[pid] = h
			}
			if inMatched {
				res.inHolders[pid] = h
			}
		}
	}
	return res, nil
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
