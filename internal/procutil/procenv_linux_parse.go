package procutil

import (
	"bytes"
	"strconv"
	"strings"
)

// Linux POSIX open(2) access-mode bits (identical across all Linux architectures).
const (
	linuxOAccMode uint64 = 0x3
	linuxORdOnly  uint64 = 0x0
	linuxOWrOnly  uint64 = 0x1
	linuxORdWr    uint64 = 0x2
)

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
