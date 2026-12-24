//go:build unix

package workspace

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"time"
)

func sampleOSProcessMetrics(ctx context.Context, pid int) (ProcessMetricSample, error) {
	if pid <= 0 {
		return ProcessMetricSample{}, ErrProcessMetricsUnavailable
	}
	sample := ProcessMetricSample{
		Timestamp:   time.Now(),
		CPUPercent:  -1,
		HeapUsedMB:  -1,
		HeapMaxMB:   -1,
		RSSMB:       -1,
		ThreadCount: -1,
		Source:      "os",
	}
	pidStr := strconv.Itoa(pid)

	out, err := runBoundedCommand(ctx, "ps", []string{"-p", pidStr, "-o", "%cpu=,rss="}, 8<<10)
	if err != nil {
		return sample, err
	}
	cpu, rssMB, ok := ParsePSMetrics(out)
	if !ok {
		return sample, fmt.Errorf("unexpected ps output for pid %d", pid)
	}
	sample.CPUPercent = cpu
	sample.RSSMB = rssMB

	if runtime.GOOS == "linux" {
		if raw, rErr := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid)); rErr == nil {
			procRSS, threads, pOK := ParseProcStatusMetrics(string(raw))
			if pOK {
				if procRSS >= 0 {
					sample.RSSMB = procRSS
				}
				if threads > 0 {
					sample.ThreadCount = threads
				}
			}
		}
	} else if runtime.GOOS == "darwin" {
		if mOut, mErr := runBoundedCommand(ctx, "ps", []string{"-M", "-p", pidStr}, 64<<10); mErr == nil {
			if threads := ParseDarwinThreadCount(mOut); threads > 0 {
				sample.ThreadCount = threads
			}
		}
	}
	return sample, nil
}
