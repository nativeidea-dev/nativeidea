//go:build windows

package workspace

import (
	"context"
	"encoding/csv"
	"fmt"
	"strconv"
	"strings"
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
	out, err := runBoundedCommand(ctx, "tasklist", []string{"/FI", fmt.Sprintf("PID eq %d", pid), "/FO", "CSV", "/NH"}, 16<<10)
	if err != nil {
		return sample, err
	}
	rssMB, ok := parseWindowsTasklistRSSMB(out)
	if !ok {
		return sample, fmt.Errorf("process %d not found in tasklist", pid)
	}
	sample.RSSMB = rssMB
	return sample, nil
}

func parseWindowsTasklistRSSMB(output string) (float64, bool) {
	r := csv.NewReader(strings.NewReader(strings.TrimSpace(output)))
	records, err := r.ReadAll()
	if err != nil || len(records) == 0 || len(records[0]) < 5 {
		return 0, false
	}
	memStr := strings.TrimSpace(records[0][4])
	var digits strings.Builder
	for _, ch := range memStr {
		if ch >= '0' && ch <= '9' {
			digits.WriteRune(ch)
		}
	}
	if digits.Len() == 0 {
		return 0, false
	}
	kb, err := strconv.ParseFloat(digits.String(), 64)
	if err != nil {
		return 0, false
	}
	return kb / 1024.0, true
}
