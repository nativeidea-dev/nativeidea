//go:build darwin

package procutil

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

const darwinSZOMB = 5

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
