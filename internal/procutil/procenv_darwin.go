//go:build darwin

package procutil

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	darwinSZOMB              = 5
	darwinProcInfoCallPID    = 2
	darwinProcInfoCallPIDFD  = 3
	darwinProcPIDListFDs     = 1
	darwinProcPIDFDPipeInfo  = 6
	darwinProcPIDPathInfo    = 11
	darwinProcPIDPathMaxSize = 4096
	darwinProxFDTypePipe     = 6
	darwinSizeofProcFDInfo   = 8
	darwinSizeofPipeFDInfo   = 184
	darwinOffsetPipeHandle   = 160
	darwinOffsetPipePeer     = 168
	darwinWaitidPPID         = 1
	darwinWaitidWExited      = 4
	darwinWaitidWNoWait      = 32
)

// WaitExitedNoReap blocks until child pid has exited WITHOUT reaping its zombie
// (POSIX waitid WEXITED|WNOWAIT). Returning true guarantees the child's PID and
// PGID remain kernel-pinned and unrecyclable until the caller runs cmd.Wait().
func WaitExitedNoReap(pid int) bool {
	if pid <= 1 {
		return false
	}
	var siginfo [256]byte
	for {
		_, _, errno := unix.Syscall6(
			unix.SYS_WAITID,
			darwinWaitidPPID,
			uintptr(pid),
			uintptr(unsafe.Pointer(&siginfo[0])),
			darwinWaitidWExited|darwinWaitidWNoWait,
			0,
			0,
		)
		if errno == 0 {
			return true
		}
		if errno == unix.EINTR {
			continue
		}
		return false
	}
}

func darwinGetPipeHandles(pid int, fd int32) (handle, peer uint64, ok bool) {
	var buf [darwinSizeofPipeFDInfo]byte
	n, _, errno := unix.Syscall6(
		unix.SYS_PROC_INFO,
		darwinProcInfoCallPIDFD,
		uintptr(pid),
		darwinProcPIDFDPipeInfo,
		uintptr(uint64(fd)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
	)
	if errno != 0 || int(n) < darwinSizeofPipeFDInfo {
		return 0, 0, false
	}
	handle = binary.LittleEndian.Uint64(buf[darwinOffsetPipeHandle : darwinOffsetPipeHandle+8])
	peer = binary.LittleEndian.Uint64(buf[darwinOffsetPipePeer : darwinOffsetPipePeer+8])
	return handle, peer, handle != 0
}

func darwinPipePeerHandleForFile(f *os.File) (uint64, bool) {
	if f == nil {
		return 0, false
	}
	rc, err := f.SyscallConn()
	if err != nil {
		return 0, false
	}
	selfPID := os.Getpid()
	var peer uint64
	var ok bool
	_ = rc.Control(func(fd uintptr) {
		_, p, good := darwinGetPipeHandles(selfPID, int32(fd))
		if good && p != 0 {
			peer = p
			ok = true
		}
	})
	return peer, ok
}

func parseDarwinStartSec(s string) (int64, bool) {
	if s == "" {
		return 0, false
	}
	var sec int64
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '.' {
			return sec, i > 0
		}
		if c < '0' || c > '9' {
			return 0, false
		}
		sec = sec*10 + int64(c-'0')
	}
	return sec, len(s) > 0
}

func darwinStartAtOrAfterRoot(procStart, rootStart string) bool {
	if rootStart == "" {
		return true
	}
	rootSec, ok1 := parseDarwinStartSec(rootStart)
	if !ok1 {
		return true
	}
	pSec, ok2 := parseDarwinStartSec(procStart)
	if !ok2 {
		return false
	}
	return pSec >= rootSec-1
}

// darwinListFDs reads ALL open FDs for pid, dynamically growing the buffer so
// high FD numbers (e.g. FD 303/304) are never truncated! Returns errno when
// inspection fails (distinguishing EPERM/EACCES from ESRCH).
func darwinListFDs(pid int, buf []byte) (out []byte, count int, errno unix.Errno) {
	if len(buf) < 256*darwinSizeofProcFDInfo {
		buf = make([]byte, 256*darwinSizeofProcFDInfo)
	}
	for {
		n, _, e := unix.Syscall6(
			unix.SYS_PROC_INFO,
			darwinProcInfoCallPID,
			uintptr(pid),
			darwinProcPIDListFDs,
			0,
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(len(buf)),
		)
		if e != 0 {
			return buf, 0, e
		}
		if int(n) < darwinSizeofProcFDInfo {
			return buf, 0, 0
		}
		if int(n) < len(buf) || len(buf) >= 16384*darwinSizeofProcFDInfo {
			return buf, int(n) / darwinSizeofProcFDInfo, 0
		}
		buf = make([]byte, len(buf)*4)
	}
}

// findProcsHoldingPipesFastOS probes the immediate PID neighborhood of rootPID
// via XNU proc_info BEFORE doing a full kern.proc.all table scan, recording
// stdout and stdin peer holders independently and growing the FD buffer so high
// FDs (e.g. FD 303/304) are never truncated (P1-1).
func findProcsHoldingPipesFastOS(ctx context.Context, rootPID int, rootStart string, outR, inW *os.File) (pipeEndpointHolders, error) {
	res := newPipeEndpointHolders()
	if err := runUnixEnumHook(ctx); err != nil {
		return res, err
	}
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	outPeer, hasOut := darwinPipePeerHandleForFile(outR)
	inPeer, hasIn := darwinPipePeerHandleForFile(inW)
	if (!hasOut && !hasIn) || rootPID <= 1 {
		return res, nil
	}
	selfPID := os.Getpid()
	selfPPID := os.Getppid()
	selfUID := uint32(os.Getuid())
	fdBuf := make([]byte, 256*darwinSizeofProcFDInfo)
	for delta := 1; delta <= 32; delta++ {
		pid := rootPID + delta
		if pid <= 1 || pid == selfPID || (selfPPID > 1 && pid == selfPPID) || pid == rootPID {
			continue
		}
		var count int
		var errno unix.Errno
		fdBuf, count, errno = darwinListFDs(pid, fdBuf)
		if errno != 0 {
			if errno == unix.EPERM || errno == unix.EACCES {
				if info, ok, lErr := lookupUnixProc(pid); lErr == nil && ok && info.uid == selfUID && darwinStartAtOrAfterRoot(info.start, rootStart) {
					res.markIncompletePID(pid, info.start)
				}
			}
			continue
		}
		if count == 0 {
			continue
		}
		outMatched, inMatched := false, false
		for i := range count {
			off := i * darwinSizeofProcFDInfo
			fdType := binary.LittleEndian.Uint32(fdBuf[off+4 : off+8])
			if fdType != darwinProxFDTypePipe {
				continue
			}
			childFD := int32(binary.LittleEndian.Uint32(fdBuf[off : off+4]))
			h, _, ok := darwinGetPipeHandles(pid, childFD)
			if !ok {
				continue
			}
			if hasOut && !outMatched && h == outPeer {
				outMatched = true
			}
			if hasIn && !inMatched && h == inPeer {
				inMatched = true
			}
			if (!hasOut || outMatched) && (!hasIn || inMatched) {
				break
			}
		}
		if outMatched || inMatched {
			if info, ok, lErr := lookupUnixProc(pid); lErr == nil && ok && info.uid == selfUID && info.start != "" && darwinStartAtOrAfterRoot(info.start, rootStart) {
				h := unixPipeHolder{start: info.start, pgid: info.pgid}
				if outMatched {
					res.outHolders[pid] = h
				}
				if inMatched {
					res.inHolders[pid] = h
				}
			} else if errors.Is(lErr, unix.EPERM) || errors.Is(lErr, unix.EACCES) {
				res.markIncompletePID(pid, "")
			}
		}
	}
	return res, nil
}

// findProcsHoldingPipesOS positively identifies live same-UID processes holding
// the peer end of outR (LSP stdout) or inW (LSP stdin) independently per
// endpoint using XNU proc_info PROC_PIDLISTFDS + PROC_PIDFDPIPEINFO (P1-1).
func findProcsHoldingPipesOS(ctx context.Context, rootPID int, rootStart string, outR, inW *os.File, procs map[int]unixProcInfo) (pipeEndpointHolders, error) {
	res := newPipeEndpointHolders()
	outPeer, hasOut := darwinPipePeerHandleForFile(outR)
	inPeer, hasIn := darwinPipePeerHandleForFile(inW)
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
	fdBuf := make([]byte, 256*darwinSizeofProcFDInfo)
	for pid, info := range procs {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		if pid <= 1 || pid == selfPID || (selfPPID > 1 && pid == selfPPID) || pid == rootPID || info.uid != selfUID {
			continue
		}
		// Only processes started at or after rootStart (minus 1s slack for
		// clock jitter) could have inherited our freshly created stdio pipes!
		if !darwinStartAtOrAfterRoot(info.start, rootStart) {
			continue
		}
		var count int
		var errno unix.Errno
		fdBuf, count, errno = darwinListFDs(pid, fdBuf)
		if errno != 0 {
			if errno == unix.EPERM || errno == unix.EACCES {
				res.markIncompletePID(pid, info.start)
			}
			continue
		}
		if count == 0 {
			continue
		}
		outMatched, inMatched := false, false
		for i := range count {
			off := i * darwinSizeofProcFDInfo
			fdType := binary.LittleEndian.Uint32(fdBuf[off+4 : off+8])
			if fdType != darwinProxFDTypePipe {
				continue
			}
			childFD := int32(binary.LittleEndian.Uint32(fdBuf[off : off+4]))
			h, _, ok := darwinGetPipeHandles(pid, childFD)
			if !ok {
				continue
			}
			if hasOut && !outMatched && h == outPeer {
				outMatched = true
			}
			if hasIn && !inMatched && h == inPeer {
				inMatched = true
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

func formatDarwinStartTime(tv unix.Timeval) string {
	return fmt.Sprintf("%d.%06d", tv.Sec, tv.Usec)
}

func lookupUnixProc(pid int) (unixProcInfo, bool, error) {
	if pid <= 1 {
		return unixProcInfo{}, false, nil
	}
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		if errors.Is(err, unix.ESRCH) || errors.Is(err, unix.ENOENT) {
			return unixProcInfo{}, false, nil
		}
		// On macOS, x/sys/unix.SysctlKinfoProc returns an untyped size error when
		// kern.proc.pid returns 0 bytes for an exited PID. Cross-check with
		// kill(pid, 0): ESRCH proves the PID is dead, while EPERM/nil stays err!
		if kErr := unix.Kill(pid, 0); errors.Is(kErr, unix.ESRCH) {
			return unixProcInfo{}, false, nil
		}
		return unixProcInfo{}, false, err
	}
	if kp == nil || int(kp.Proc.P_pid) != pid || kp.Proc.P_stat == darwinSZOMB {
		return unixProcInfo{}, false, nil
	}
	return unixProcInfo{
		pid:   int(kp.Proc.P_pid),
		ppid:  int(kp.Eproc.Ppid),
		pgid:  int(kp.Eproc.Pgid),
		uid:   kp.Eproc.Ucred.Uid,
		start: formatDarwinStartTime(kp.Proc.P_starttime),
	}, true, nil
}

func listUnixProcsRawOS() (map[int]unixProcInfo, error) {
	kps, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, err
	}
	procs := make(map[int]unixProcInfo, len(kps))
	for i := range kps {
		kp := &kps[i]
		pid := int(kp.Proc.P_pid)
		if pid <= 1 || kp.Proc.P_stat == darwinSZOMB {
			continue
		}
		procs[pid] = unixProcInfo{
			pid:   pid,
			ppid:  int(kp.Eproc.Ppid),
			pgid:  int(kp.Eproc.Pgid),
			uid:   kp.Eproc.Ucred.Uid,
			start: formatDarwinStartTime(kp.Proc.P_starttime),
		}
	}
	return procs, nil
}

func listUnixProcsOS(ctx context.Context) (map[int]unixProcInfo, error) {
	if err := runUnixEnumHook(ctx); err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return listUnixProcsRawOS()
}

func findProcsBySessionTokenRawOS(token string, procs map[int]unixProcInfo) map[int]string {
	matches := make(map[int]string)
	if token == "" || len(procs) == 0 {
		return matches
	}
	needle := SessionEnvKey + "=" + token
	selfPID := os.Getpid()
	selfUID := uint32(os.Getuid())
	for pid, info := range procs {
		if pid <= 1 || pid == selfPID {
			continue
		}
		if info.uid != selfUID {
			continue
		}
		raw, err := unix.SysctlRaw("kern.procargs2", pid)
		if err != nil {
			continue
		}
		envp, ok := parseDarwinProcArgs2Env(raw)
		if !ok {
			continue
		}
		for _, kv := range envp {
			if kv == needle {
				matches[pid] = info.start
				break
			}
		}
	}
	return matches
}

// parseDarwinProcArgs2Env extracts ONLY the envp KEY=VALUE strings from an XNU
// KERN_PROCARGS2 sysctl buffer, strictly skipping exec_path and EXACTLY argc
// argv strings so an unrelated process whose argv contains the token string
// can NEVER match (P1-3). Rejects malformed/truncated/SIP-stripped buffers
// (argc <= 0, argc exceeding buffer, unterminated exec_path/argv/envp, or
// 0 env entries such as macOS SIP 33-byte short buffers) by returning ok=false!
func parseDarwinProcArgs2Env(buf []byte) ([]string, bool) {
	if len(buf) < 4 {
		return nil, false
	}
	argc := int(int32(binary.LittleEndian.Uint32(buf[:4])))
	if argc <= 0 || argc > 1<<16 {
		return nil, false
	}
	pos := 4
	// 1. Skip exec_path (must be NUL-terminated).
	nul := bytes.IndexByte(buf[pos:], 0)
	if nul <= 0 {
		return nil, false
	}
	pos += nul
	// 2. Skip NUL padding between exec_path and argv[0].
	for pos < len(buf) && buf[pos] == 0 {
		pos++
	}
	if pos >= len(buf) {
		return nil, false
	}
	// 3. Skip EXACTLY argc NUL-terminated argv strings (every argv must be
	// present and NUL-terminated; truncated buffers fail closed with ok=false!).
	for i := 0; i < argc; i++ {
		if pos >= len(buf) {
			return nil, false
		}
		next := bytes.IndexByte(buf[pos:], 0)
		if next < 0 {
			return nil, false
		}
		pos += next + 1
	}
	// 4. Skip optional NUL alignment padding between argv[argc-1] and envp[0].
	for pos < len(buf) && buf[pos] == 0 {
		pos++
	}
	if pos >= len(buf) {
		// SIP-stripped / truncated short buffer (e.g. 33 bytes with 0 env entries).
		return nil, false
	}
	// 5. Collect NUL-terminated envp strings; reject unterminated trailing entry.
	var envp []string
	for pos < len(buf) {
		next := bytes.IndexByte(buf[pos:], 0)
		if next < 0 {
			return nil, false
		}
		if next == 0 {
			break
		}
		envp = append(envp, string(buf[pos:pos+next]))
		pos += next + 1
	}
	if len(envp) == 0 {
		return nil, false
	}
	return envp, true
}

// darwinEnvHasOtherSessionToken reports whether envp contains a NON-EMPTY
// NATIVEIDEA_TOOL_SESSION_ID value belonging to another NativeIDEA session.
// An empty value (`NATIVEIDEA_TOOL_SESSION_ID=`) MUST NOT be treated as
// belonging to another session (P1-1)!
func darwinEnvHasOtherSessionToken(envp []string, prefix, needle string) bool {
	for _, entry := range envp {
		if strings.HasPrefix(entry, prefix) && entry != needle {
			if strings.TrimSpace(entry[len(prefix):]) != "" {
				return true
			}
		}
	}
	return false
}

// darwinEnvHasEmptySessionKey reports whether envp explicitly carries an empty
// NATIVEIDEA_TOOL_SESSION_ID= entry (scrubbed/cleared value, P1-1).
func darwinEnvHasEmptySessionKey(envp []string, prefix string) bool {
	for _, entry := range envp {
		if strings.HasPrefix(entry, prefix) && strings.TrimSpace(entry[len(prefix):]) == "" {
			return true
		}
	}
	return false
}

func isDarwinDetachedOrOrphanCandidate(info unixProcInfo, procs map[int]unixProcInfo, selfPID, rootPID int, rootStart string) bool {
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
		if !darwinStartAtOrAfterRoot(parent.start, rootStart) {
			// XNU has no PR_SET_CHILD_SUBREAPER: orphans on macOS always
			// reparent directly to launchd (pid 1), never to an older user
			// process. Reaching a live pre-root parent (e.g. a desktop app or
			// launchd agent whose own ppid == 1) proves this process belongs
			// to an unrelated pre-existing tree, not our session.
			return false
		}
		cur = parent
	}
	return false
}

func findProcsBySessionTokenOS(ctx context.Context, token string, procs map[int]unixProcInfo) (map[int]string, error) {
	res, err := findProcsBySessionTokenDetailedOS(ctx, 0, "", token, procs)
	return res.matches, err
}

func findProcsBySessionTokenWithOpaqueOS(ctx context.Context, rootPID int, rootStart, token string, procs map[int]unixProcInfo) (map[int]string, bool, error) {
	res, err := findProcsBySessionTokenDetailedOS(ctx, rootPID, rootStart, token, procs)
	return res.matches, res.opaqueGeneral || len(res.opaquePIDs) > 0, err
}

// darwinProcPath returns the executable path for pid via XNU PROC_PIDPATHINFO
// (works for same-UID SIP processes without reading envp).
func darwinProcPath(pid int) string {
	if pid <= 1 {
		return ""
	}
	var buf [darwinProcPIDPathMaxSize]byte
	_, _, errno := unix.Syscall6(
		unix.SYS_PROC_INFO,
		darwinProcInfoCallPID,
		uintptr(pid),
		darwinProcPIDPathInfo,
		0,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
	)
	if errno != 0 {
		return ""
	}
	if nul := bytes.IndexByte(buf[:], 0); nul > 0 {
		return string(buf[:nul])
	}
	return ""
}

// isDarwinLaunchdSystemService reports whether pid is an OS-managed macOS
// launchd agent/daemon, XPC service, or App Extension (ppid == 1) that cannot
// be a detached LSP child (e.g. remindd, ScreenTimeAgent, SiriNCService, bird).
// Only consulted for the unattributed opaque-orphan heuristic — never bypasses
// pipe-holder detection, exact session-token matching, or empty-token checks.
func isDarwinLaunchdSystemService(pid int, info unixProcInfo) bool {
	if info.ppid != 1 {
		return false
	}
	p := darwinProcPath(pid)
	if p == "" {
		return false
	}
	return strings.HasPrefix(p, "/System/Library/") ||
		strings.HasPrefix(p, "/System/Volumes/Preboot/Cryptexes/") ||
		strings.HasPrefix(p, "/usr/libexec/") ||
		strings.Contains(p, ".xpc/Contents/MacOS/") ||
		strings.Contains(p, ".appex/Contents/MacOS/")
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
	prefix := SessionEnvKey + "="
	needle := prefix + token
	selfPID := os.Getpid()
	selfPPID := os.Getppid()
	selfUID := uint32(os.Getuid())
	res.matches = make(map[int]string)
	res.opaquePIDs = make(map[int]string)

	for pid, info := range procs {
		if pid <= 1 || pid == selfPID || (selfPPID > 1 && pid == selfPPID) || pid == rootPID {
			continue
		}
		// Only inspect same-UID processes (avoids EPERM on root/system daemons).
		if info.uid != selfUID {
			continue
		}
		recent := darwinStartAtOrAfterRoot(info.start, rootStart)
		detached := recent && isDarwinDetachedOrOrphanCandidate(info, procs, selfPID, rootPID, rootStart)

		raw, err := unix.SysctlRaw("kern.procargs2", pid)
		if err != nil {
			if !errors.Is(err, unix.ESRCH) && !errors.Is(err, unix.ENOENT) && detached && !isDarwinLaunchdSystemService(pid, info) {
				res.opaquePIDs[pid] = info.start
			}
			continue
		}
		envp, ok := parseDarwinProcArgs2Env(raw)
		if !ok {
			if detached && !isDarwinLaunchdSystemService(pid, info) {
				res.opaquePIDs[pid] = info.start
			}
			continue
		}
		matched := false
		for _, entry := range envp {
			if entry == needle {
				res.matches[pid] = info.start
				matched = true
				break
			}
		}
		if matched {
			continue
		}
		if recent && darwinEnvHasEmptySessionKey(envp, prefix) {
			// Empty NATIVEIDEA_TOOL_SESSION_ID= is ALWAYS opaque regardless of PPID (P1-1)!
			res.opaquePIDs[pid] = info.start
			continue
		}
		if detached && !darwinEnvHasOtherSessionToken(envp, prefix, needle) && !isDarwinLaunchdSystemService(pid, info) {
			res.opaquePIDs[pid] = info.start
		}
	}
	return res, nil
}
