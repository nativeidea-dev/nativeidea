//go:build unix && !darwin && !linux

package procutil

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func lookupUnixProc(pid int) (unixProcInfo, bool, error) {
	procs, err := listUnixProcsOS(context.Background())
	if err != nil {
		return unixProcInfo{}, false, err
	}
	info, ok := procs[pid]
	return info, ok, nil
}

func listUnixProcsOS(ctx context.Context) (map[int]unixProcInfo, error) {
	if err := runUnixEnumHook(ctx); err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	cmdCtx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(cmdCtx, "ps", "-axo", "pid=,ppid=,pgid=,lstart=").Output()
	if err != nil {
		return nil, err
	}
	procs := make(map[int]unixProcInfo, 128)
	for _, line := range bytes.Split(out, []byte{'\n'}) {
		s := strings.TrimSpace(string(line))
		if s == "" {
			continue
		}
		fields := strings.Fields(s)
		if len(fields) < 4 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		pgid, err3 := strconv.Atoi(fields[2])
		if err1 != nil || err2 != nil || err3 != nil || pid <= 1 {
			continue
		}
		start := strings.Join(fields[3:], " ")
		procs[pid] = unixProcInfo{pid: pid, ppid: ppid, pgid: pgid, start: start}
	}
	return procs, nil
}

func findProcsBySessionTokenOS(ctx context.Context, token string, _ map[int]unixProcInfo) (map[int]string, error) {
	res, err := findProcsBySessionTokenDetailedOS(ctx, 0, "", token, nil)
	return res.matches, err
}

func findProcsBySessionTokenWithOpaqueOS(ctx context.Context, _ int, _, token string, _ map[int]unixProcInfo) (map[int]string, bool, error) {
	res, err := findProcsBySessionTokenDetailedOS(ctx, 0, "", token, nil)
	return res.matches, res.opaqueGeneral || len(res.opaquePIDs) > 0, err
}

func findProcsBySessionTokenDetailedOS(ctx context.Context, _ int, _, token string, _ map[int]unixProcInfo) (unixOpaqueScanResult, error) {
	if token == "" {
		return unixOpaqueScanResult{}, nil
	}
	if err := runUnixEnvEnumHook(ctx); err != nil {
		return unixOpaqueScanResult{opaqueGeneral: true}, err
	}
	return unixOpaqueScanResult{opaqueGeneral: true}, errors.New("envp session-token inspection unsupported on this unix target")
}

func findProcsHoldingPipesFastOS(_ context.Context, _ int, _ string, _, _ *os.File) (pipeEndpointHolders, error) {
	return newPipeEndpointHolders(), nil
}

func findProcsHoldingPipesOS(_ context.Context, _ int, _ string, _, _ *os.File, _ map[int]unixProcInfo) (pipeEndpointHolders, error) {
	res := newPipeEndpointHolders()
	res.incomplete = true
	res.incompleteGeneral = true
	return res, nil
}

// WaitExitedNoReap is unsupported on this fallback Unix target.
func WaitExitedNoReap(int) bool { return false }
