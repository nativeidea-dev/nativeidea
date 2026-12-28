package procutil

import (
	"bytes"
	"errors"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// Linux POSIX open(2) access-mode bits (identical across all Linux architectures).
const (
	linuxOAccMode uint64 = 0x3
	linuxORdOnly  uint64 = 0x0
	linuxOWrOnly  uint64 = 0x1
	linuxORdWr    uint64 = 0x2
)

type linuxProcStatParsed struct {
	pid   int
	ppid  int
	pgid  int
	sid   int
	start string
}

// parseLinuxProcStatBytes parses Linux /proc/<pid>/stat contents, returning
// (parsed, true) for live non-zombie processes and (zero, false) for zombies/exited.
func parseLinuxProcStatBytes(pid int, b []byte) (linuxProcStatParsed, bool) {
	if pid <= 1 {
		return linuxProcStatParsed{}, false
	}
	idx := bytes.LastIndexByte(b, ')')
	if idx < 0 || idx+2 >= len(b) {
		return linuxProcStatParsed{}, false
	}
	fields := strings.Fields(string(b[idx+2:]))
	// Field 3 (state)=fields[0], field 4 (ppid)=fields[1], field 5 (pgrp)=fields[2], field 6 (session)=fields[3], field 22 (starttime)=fields[19].
	if len(fields) <= 19 {
		return linuxProcStatParsed{}, false
	}
	if fields[0] == "Z" || fields[0] == "X" {
		return linuxProcStatParsed{}, false
	}
	ppid, err1 := strconv.Atoi(fields[1])
	pgid, err2 := strconv.Atoi(fields[2])
	sid, err3 := strconv.Atoi(fields[3])
	if err1 != nil || err2 != nil || err3 != nil {
		return linuxProcStatParsed{}, false
	}
	return linuxProcStatParsed{
		pid:   pid,
		ppid:  ppid,
		pgid:  pgid,
		sid:   sid,
		start: fields[19],
	}, true
}

func isLinuxNotExistErr(err error) bool {
	return err != nil && (os.IsNotExist(err) || errors.Is(err, syscall.ESRCH))
}

// classifyLinuxProcLookup combines /proc/<pid>/status (Tgid check) and
// /proc/<pid>/stat results while PRESERVING permission errors (EACCES/EPERM, P1-3):
//   - Confirmed disappeared (ENOENT/ESRCH on status) -> (zero, false, nil)
//   - Confirmed non-leader thread (Tgid != pid)      -> (zero, false, nil)
//   - status EACCES/EPERM + stat EACCES/EPERM        -> (zero, false, err)  [ProcessUnknown, RETAIN!]
//   - status EACCES/EPERM + stat readable & live     -> (parsed, true, nil) [ProcessAlive, RETAIN!]
func classifyLinuxProcLookup(pid int, statusBytes []byte, statusErr error, statBytes []byte, statErr error) (linuxProcStatParsed, bool, error) {
	if pid <= 1 {
		return linuxProcStatParsed{}, false, nil
	}
	if statusErr != nil {
		if isLinuxNotExistErr(statusErr) {
			return linuxProcStatParsed{}, false, nil
		}
		// Permission/transient error reading status: fall back to stat, and
		// NEVER silently drop the error if stat also fails!
		if statErr != nil {
			if isLinuxNotExistErr(statErr) {
				return linuxProcStatParsed{}, false, nil
			}
			return linuxProcStatParsed{}, false, statErr
		}
		if parsed, ok := parseLinuxProcStatBytes(pid, statBytes); ok {
			return parsed, true, nil
		}
		return linuxProcStatParsed{}, false, statusErr
	}
	tgid, ok := parseLinuxStatusTGID(statusBytes)
	if !ok || tgid != pid {
		// Confirmed non-leader thread (Tgid != pid) or malformed status.
		return linuxProcStatParsed{}, false, nil
	}
	if statErr != nil {
		if isLinuxNotExistErr(statErr) {
			return linuxProcStatParsed{}, false, nil
		}
		return linuxProcStatParsed{}, false, statErr
	}
	parsed, statOK := parseLinuxProcStatBytes(pid, statBytes)
	return parsed, statOK, nil
}

// parseLinuxStatusTGID extracts the numeric Tgid field from Linux
// /proc/<pid>/status contents so Linux thread TIDs (where Tgid != pid) can be
// rejected reliably.
func parseLinuxStatusTGID(statusBytes []byte) (int, bool) {
	for _, line := range bytes.Split(statusBytes, []byte{'\n'}) {
		if bytes.HasPrefix(line, []byte("Tgid:")) {
			s := strings.TrimSpace(string(line[len("Tgid:"):]))
			tgid, err := strconv.Atoi(s)
			return tgid, err == nil && tgid > 0
		}
	}
	return 0, false
}

// parseLinuxFDInfoPeerAccessMode parses Linux /proc/<pid>/fdinfo/<fd> contents
// (where `flags:` is formatted in octal, e.g. `flags:\t02000001`) and reports
// whether the FD holds the expected peer pipe access mode:
//   - wantWrite == true  (peer of our stdout read-end): O_WRONLY or O_RDWR
//   - wantWrite == false (peer of our stdin write-end): O_RDONLY or O_RDWR
func parseLinuxFDInfoPeerAccessMode(fdinfoBytes []byte, wantWrite bool) bool {
	for _, line := range bytes.Split(fdinfoBytes, []byte{'\n'}) {
		if bytes.HasPrefix(line, []byte("flags:")) {
			s := strings.TrimSpace(string(line[len("flags:"):]))
			if s == "" {
				return false
			}
			flags, err := strconv.ParseUint(s, 8, 64)
			if err != nil {
				return false
			}
			accMode := flags & linuxOAccMode
			if wantWrite {
				return accMode == linuxOWrOnly || accMode == linuxORdWr
			}
			return accMode == linuxORdOnly || accMode == linuxORdWr
		}
	}
	return false
}

// linuxStartAtOrAfterRoot compares Linux /proc/<pid>/stat field-22 start ticks
// against rootStart (with a 100-tick slack) so older unrelated processes cannot
// match freshly created pipes.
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

// shouldMarkLinuxFDIncomplete decides whether an error reading /proc/<pid>/fd,
// /proc/<pid>/fd/<n>, or /proc/<pid>/fdinfo/<n> during fast PID-neighborhood
// probing must mark the scan incomplete (P1-1):
//   - ENOENT/ESRCH on the FD read -> false (process/FD exited cleanly)
//   - Non-ENOENT FD error + non-ENOENT stat/UID error -> true (cannot rule out candidate)
//   - Non-ENOENT FD error + same-UID process started at/after root -> true
//   - Non-ENOENT FD error + confirmed different UID or older process -> false
func shouldMarkLinuxFDIncomplete(fdErr error, uid, selfUID uint32, procStart, rootStart string, statOK bool, statErr error) bool {
	if fdErr == nil || isLinuxNotExistErr(fdErr) {
		return false
	}
	if statErr != nil {
		return !isLinuxNotExistErr(statErr)
	}
	return statOK && uid == selfUID && linuxStartAtOrAfterRoot(procStart, rootStart)
}

func linuxEnvironHasExact(envBytes, needle []byte) bool {
	for _, entry := range bytes.Split(envBytes, []byte{0}) {
		if bytes.Equal(entry, needle) {
			return true
		}
	}
	return false
}

// linuxEnvironHasOtherSessionToken reports whether envBytes contains a NON-EMPTY
// NATIVEIDEA_TOOL_SESSION_ID value (excluding empty `NATIVEIDEA_TOOL_SESSION_ID=`,
// P1-1!).
func linuxEnvironHasOtherSessionToken(envBytes, prefix []byte) bool {
	for _, entry := range bytes.Split(envBytes, []byte{0}) {
		if bytes.HasPrefix(entry, prefix) {
			if len(bytes.TrimSpace(entry[len(prefix):])) > 0 {
				return true
			}
		}
	}
	return false
}

// linuxEnvironHasEmptySessionKey reports whether envBytes explicitly carries an
// empty `NATIVEIDEA_TOOL_SESSION_ID=` entry (scrubbed/cleared value, P1-1).
func linuxEnvironHasEmptySessionKey(envBytes, prefix []byte) bool {
	for _, entry := range bytes.Split(envBytes, []byte{0}) {
		if bytes.HasPrefix(entry, prefix) && len(bytes.TrimSpace(entry[len(prefix):])) == 0 {
			return true
		}
	}
	return false
}

// isLinuxOrphanCandidate reports whether a process in procs could be a
// detached/reparented descendant of an already-exited root:
//   - ppid == 1 (reparented to PID 1 / container init),
//   - ppid is absent from procs (parent just exited mid-snapshot), or
//   - ppid is a boot-time subreaper (e.g. systemd --user: parent.ppid == 1 and
//     parent started strictly before rootStart).
func isLinuxOrphanCandidate(ppid int, parentPPID int, parentStart string, parentExists bool, rootStart string) bool {
	if ppid <= 1 {
		return true
	}
	if !parentExists {
		return true
	}
	return parentPPID == 1 && !linuxStartAtOrAfterRoot(parentStart, rootStart)
}

// isLinuxDetachedOrSubreaperCandidate walks the Linux parent chain to arbitrary
// depth so BOTH direct orphans (ppid == 1), boot-time subreapers (systemd --user),
// AND nested subreaper branches (ppid != 1, e.g. container/systemd/PR_SET_CHILD_SUBREAPER
// where a detached child's pgid or sid differs from its pre-root adopter) are
// detected, while still excluding normal in-PGID children of unrelated pre-root
// parallel processes (such as parallel `go test` packages, P1-1!).
func isLinuxDetachedOrSubreaperCandidate(info linuxProcStatParsed, procs map[int]linuxProcStatParsed, selfPID, rootPID int, rootStart string) bool {
	cur := info
	visited := make(map[int]bool, 8)
	for range 64 {
		if cur.ppid <= 1 {
			return true
		}
		if cur.ppid == selfPID {
			return false
		}
		if cur.ppid == rootPID {
			return true
		}
		if visited[cur.ppid] {
			return false
		}
		visited[cur.ppid] = true
		parent, ok := procs[cur.ppid]
		if !ok {
			return true
		}
		if !linuxStartAtOrAfterRoot(parent.start, rootStart) {
			if parent.ppid <= 1 {
				return true
			}
			// Nested subreaper of arbitrary depth: detached descendant entered
			// its own PGID or session (setsid/setpgid) distinct from adopter.
			if cur.pgid != parent.pgid {
				return true
			}
			if cur.sid != 0 && parent.sid != 0 && cur.sid != parent.sid {
				return true
			}
			return false
		}
		cur = parent
	}
	return false
}

// isLinuxEnvironOpaque reports whether a live same-UID non-matching process
// started at/after root cannot be ruled out as a stripped/opaque detached
// descendant during no-kqueue handoff verification:
//   - Empty `NATIVEIDEA_TOOL_SESSION_ID=` value (ALWAYS opaque regardless of PPID, P1-1!),
//   - Unreadable /proc/<pid>/environ (EACCES/EPERM/other non-ENOENT error),
//   - Completely empty/scrubbed environ (e.g. os.execve(..., {})), or
//   - Detached/orphan/subreaper process lacking any non-empty NativeIDEA session token.
func isLinuxEnvironOpaque(envBytes []byte, envErr error, isOrphan bool, sessionKeyPrefix []byte, procStart, rootStart string) bool {
	if !linuxStartAtOrAfterRoot(procStart, rootStart) {
		return false
	}
	if envErr == nil && linuxEnvironHasEmptySessionKey(envBytes, sessionKeyPrefix) {
		return true
	}
	if !isOrphan {
		return false
	}
	if envErr != nil {
		return !isLinuxNotExistErr(envErr)
	}
	if len(bytes.Trim(envBytes, "\x00")) == 0 {
		return true
	}
	if !linuxEnvironHasOtherSessionToken(envBytes, sessionKeyPrefix) {
		return true
	}
	return false
}
