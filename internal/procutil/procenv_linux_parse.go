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
	// Field 3 (state)=fields[0], field 4 (ppid)=fields[1], field 5 (pgrp)=fields[2], field 22 (starttime)=fields[19].
	if len(fields) <= 19 {
		return linuxProcStatParsed{}, false
	}
	if fields[0] == "Z" || fields[0] == "X" {
		return linuxProcStatParsed{}, false
	}
	ppid, err1 := strconv.Atoi(fields[1])
	pgid, err2 := strconv.Atoi(fields[2])
	if err1 != nil || err2 != nil {
		return linuxProcStatParsed{}, false
	}
	return linuxProcStatParsed{
		pid:   pid,
		ppid:  ppid,
		pgid:  pgid,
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
