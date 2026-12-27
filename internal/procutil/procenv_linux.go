//go:build linux

package procutil

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

func linuxParseProcStat(pidStr string) (unixProcInfo, bool) {
	pid, err := strconv.Atoi(pidStr)
	if err != nil || pid <= 1 {
		return unixProcInfo{}, false
	}
	b, err := os.ReadFile(filepath.Join("/proc", pidStr, "stat"))
	if err != nil {
		return unixProcInfo{}, false
	}
	// Comm field is enclosed in parentheses and may contain spaces; split after last ')'.
	idx := bytes.LastIndexByte(b, ')')
	if idx < 0 || idx+2 >= len(b) {
		return unixProcInfo{}, false
	}
	fields := strings.Fields(string(b[idx+2:]))
	// Field 3 (state)=fields[0], field 4 (ppid)=fields[1], field 5 (pgrp)=fields[2], field 22 (starttime)=fields[19].
	if len(fields) <= 19 {
		return unixProcInfo{}, false
	}
	if fields[0] == "Z" || fields[0] == "X" {
		return unixProcInfo{}, false
	}
	ppid, err1 := strconv.Atoi(fields[1])
	pgid, err2 := strconv.Atoi(fields[2])
	if err1 != nil || err2 != nil {
		return unixProcInfo{}, false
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
	}, true
}

func lookupUnixProc(pid int) (unixProcInfo, bool, error) {
	if pid <= 1 {
		return unixProcInfo{}, false, nil
	}
	info, ok := linuxParseProcStat(strconv.Itoa(pid))
	return info, ok, nil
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
