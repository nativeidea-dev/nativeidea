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

func listUnixProcsOS(ctx context.Context) (map[int]unixProcInfo, error) {
	if err := runUnixEnumHook(ctx); err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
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

// parseDarwinProcArgs2Env extracts ONLY the envp KEY=VALUE strings from an XNU
// KERN_PROCARGS2 sysctl buffer, strictly skipping exec_path and EXACTLY argc
// argv strings so an unrelated process whose argv contains the token string
// can NEVER match (P1-3).
func parseDarwinProcArgs2Env(buf []byte) ([]string, bool) {
	if len(buf) < 4 {
		return nil, false
	}
	argc := int(int32(binary.LittleEndian.Uint32(buf[:4])))
	if argc < 0 || argc > 1<<16 {
		return nil, false
	}
	pos := 4
	// 1. Skip exec_path (NUL-terminated).
	nul := bytes.IndexByte(buf[pos:], 0)
	if nul < 0 {
		return nil, false
	}
	pos += nul
	// 2. Skip NUL padding between exec_path and argv[0].
	for pos < len(buf) && buf[pos] == 0 {
		pos++
	}
	// 3. Skip EXACTLY argc NUL-terminated argv strings.
	for i := 0; i < argc; i++ {
		if pos >= len(buf) {
			return nil, true
		}
		next := bytes.IndexByte(buf[pos:], 0)
		if next < 0 {
			return nil, true
		}
		pos += next + 1
	}
	// 4. Collect remaining NUL-terminated envp strings (stop at empty entry).
	for pos < len(buf) && buf[pos] == 0 {
		pos++
	}
	var envp []string
	for pos < len(buf) {
		next := bytes.IndexByte(buf[pos:], 0)
		if next < 0 {
			if pos < len(buf) {
				envp = append(envp, string(buf[pos:]))
			}
			break
		}
		if next == 0 {
			break
		}
		envp = append(envp, string(buf[pos:pos+next]))
		pos += next + 1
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
			// Process may have exited concurrently or be an Apple SIP binary.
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
