//go:build darwin

package procutil

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	darwinSZOMB             = 5
	darwinProcInfoCallPID   = 2
	darwinProcInfoCallPIDFD = 3
	darwinProcPIDListFDs    = 1
	darwinProcPIDFDPipeInfo = 6
	darwinProxFDTypePipe    = 6
	darwinSizeofProcFDInfo  = 8
	darwinSizeofPipeFDInfo  = 184
	darwinOffsetPipeHandle  = 160
	darwinOffsetPipePeer    = 168
	darwinWaitidPPID        = 1
	darwinWaitidWExited     = 4
	darwinWaitidWNoWait     = 32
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

// findProcsHoldingPipesFastOS probes the immediate PID neighborhood of rootPID
// via XNU proc_info BEFORE doing a full kern.proc.all table scan so short-lived
// detached stdio handoffs (sub-millisecond close after root exit) are captured
// in tens of microseconds. Respects runUnixEnumHook for deterministic tests.
func findProcsHoldingPipesFastOS(ctx context.Context, rootPID int, rootStart string, outR, inW *os.File) (map[int]string, error) {
	if err := runUnixEnumHook(ctx); err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	wantHandles := make(map[uint64]struct{}, 2)
	if peer, ok := darwinPipePeerHandleForFile(outR); ok {
		wantHandles[peer] = struct{}{}
	}
	if peer, ok := darwinPipePeerHandleForFile(inW); ok {
		wantHandles[peer] = struct{}{}
	}
	if len(wantHandles) == 0 || rootPID <= 1 {
		return nil, nil
	}
	selfPID := os.Getpid()
	selfPPID := os.Getppid()
	selfUID := uint32(os.Getuid())
	matches := make(map[int]string)
	fdBuf := make([]byte, 128*darwinSizeofProcFDInfo)
	for delta := 1; delta <= 256; delta++ {
		pid := rootPID + delta
		if pid <= 1 || pid == selfPID || (selfPPID > 1 && pid == selfPPID) || pid == rootPID {
			continue
		}
		n, _, errno := unix.Syscall6(
			unix.SYS_PROC_INFO,
			darwinProcInfoCallPID,
			uintptr(pid),
			darwinProcPIDListFDs,
			0,
			uintptr(unsafe.Pointer(&fdBuf[0])),
			uintptr(len(fdBuf)),
		)
		if errno != 0 || int(n) < darwinSizeofProcFDInfo {
			continue
		}
		count := int(n) / darwinSizeofProcFDInfo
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
			if _, wanted := wantHandles[h]; wanted {
				if info, ok, lErr := lookupUnixProc(pid); lErr == nil && ok && info.uid == selfUID && info.start != "" && darwinStartAtOrAfterRoot(info.start, rootStart) {
					matches[pid] = info.start
				}
				break
			}
		}
	}
	return matches, nil
}

// findProcsHoldingPipesOS positively identifies live same-UID processes holding
// the peer end of outR (LSP stdout) or inW (LSP stdin) using XNU proc_info
// PROC_PIDLISTFDS + PROC_PIDFDPIPEINFO pipe_handle matching (P1-A, P2-A).
func findProcsHoldingPipesOS(ctx context.Context, rootPID int, rootStart string, outR, inW *os.File, procs map[int]unixProcInfo) (map[int]string, error) {
	wantHandles := make(map[uint64]struct{}, 2)
	if peer, ok := darwinPipePeerHandleForFile(outR); ok {
		wantHandles[peer] = struct{}{}
	}
	if peer, ok := darwinPipePeerHandleForFile(inW); ok {
		wantHandles[peer] = struct{}{}
	}
	if len(wantHandles) == 0 {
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
	fdBuf := make([]byte, 256*darwinSizeofProcFDInfo)
	for pid, info := range procs {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if pid <= 1 || pid == selfPID || (selfPPID > 1 && pid == selfPPID) || pid == rootPID || info.uid != selfUID {
			continue
		}
		// Only processes started at or after rootStart (minus 1s slack for
		// clock jitter) could have inherited our freshly created stdio pipes!
		if !darwinStartAtOrAfterRoot(info.start, rootStart) {
			continue
		}
		n, _, errno := unix.Syscall6(
			unix.SYS_PROC_INFO,
			darwinProcInfoCallPID,
			uintptr(pid),
			darwinProcPIDListFDs,
			0,
			uintptr(unsafe.Pointer(&fdBuf[0])),
			uintptr(len(fdBuf)),
		)
		if errno != 0 || int(n) < darwinSizeofProcFDInfo {
			continue
		}
		if int(n) == len(fdBuf) {
			// Grow buffer once for processes with >256 open FDs.
			bigger := make([]byte, 2048*darwinSizeofProcFDInfo)
			n2, _, errno2 := unix.Syscall6(
				unix.SYS_PROC_INFO,
				darwinProcInfoCallPID,
				uintptr(pid),
				darwinProcPIDListFDs,
				0,
				uintptr(unsafe.Pointer(&bigger[0])),
				uintptr(len(bigger)),
			)
			if errno2 == 0 && int(n2) >= darwinSizeofProcFDInfo {
				fdBuf = bigger
				n = n2
			}
		}
		count := int(n) / darwinSizeofProcFDInfo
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
			if _, wanted := wantHandles[h]; wanted {
				matches[pid] = info.start
				break
			}
		}
	}
	return matches, nil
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
	needle := SessionEnvKey + "=" + token
	selfPID := os.Getpid()
	selfUID := uint32(os.Getuid())
	matches := make(map[int]string)

	for pid, info := range procs {
		if pid <= 1 || pid == selfPID {
			continue
		}
		// Only inspect same-UID processes (avoids EPERM on root/system daemons).
		if info.uid != selfUID {
			continue
		}
		raw, err := unix.SysctlRaw("kern.procargs2", pid)
		if err != nil {
			// Ignore EPERM/EACCES/ESRCH/EINVAL on unrelated system/SIP processes
			// (tracked descendants are independently verified by (pid, startTime)).
			continue
		}
		envp, ok := parseDarwinProcArgs2Env(raw)
		if !ok {
			continue
		}
		for _, entry := range envp {
			if entry == needle {
				matches[pid] = info.start
				break
			}
		}
	}
	return matches, nil
}
