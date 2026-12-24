package workspace

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultMetricsRingCapacity = 120
	defaultMetricsTimeout      = 1500 * time.Millisecond
)

// ErrProcessMetricsUnavailable indicates no live metric source succeeded for the process.
var ErrProcessMetricsUnavailable = errors.New("process metrics unavailable")

// ProcessMetricSample captures one point-in-time CPU, memory, and thread reading for a running service.
type ProcessMetricSample struct {
	Timestamp   time.Time
	CPUPercent  float64 // < 0 if unavailable
	HeapUsedMB  float64 // < 0 if unavailable
	HeapMaxMB   float64 // < 0 if unavailable
	RSSMB       float64 // < 0 if unavailable
	ThreadCount int     // < 0 if unavailable
	Source      string  // "actuator", "os+jstat", "os"
}

// ProcessMetricsOptions configures one process/JVM metric sampling pass.
type ProcessMetricsOptions struct {
	PID            int
	JDKHome        string
	ActuatorClient *ActuatorClient
	EnableJStat    bool
	JStatBin       string // optional override for deterministic tests
}

// MetricsRingBuffer is a thread-safe fixed-capacity ring buffer of ProcessMetricSample readings.
type MetricsRingBuffer struct {
	mu       sync.RWMutex
	samples  []ProcessMetricSample
	capacity int
	start    int
	count    int
}

// NewMetricsRingBuffer allocates a ring buffer holding up to capacity samples (default 120).
func NewMetricsRingBuffer(capacity int) *MetricsRingBuffer {
	if capacity <= 0 {
		capacity = defaultMetricsRingCapacity
	}
	return &MetricsRingBuffer{
		samples:  make([]ProcessMetricSample, capacity),
		capacity: capacity,
	}
}

// Push appends a sample, evicting the oldest entry when full.
func (b *MetricsRingBuffer) Push(s ProcessMetricSample) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.count < b.capacity {
		b.samples[(b.start+b.count)%b.capacity] = s
		b.count++
		return
	}
	b.samples[b.start] = s
	b.start = (b.start + 1) % b.capacity
}

// Snapshot returns a chronological copy of all buffered samples.
func (b *MetricsRingBuffer) Snapshot() []ProcessMetricSample {
	if b == nil {
		return nil
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.count == 0 {
		return nil
	}
	out := make([]ProcessMetricSample, b.count)
	for i := 0; i < b.count; i++ {
		out[i] = b.samples[(b.start+i)%b.capacity]
	}
	return out
}

// Latest returns the most recently pushed sample, if any.
func (b *MetricsRingBuffer) Latest() (ProcessMetricSample, bool) {
	if b == nil {
		return ProcessMetricSample{}, false
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.count == 0 {
		return ProcessMetricSample{}, false
	}
	idx := (b.start + b.count - 1) % b.capacity
	return b.samples[idx], true
}

// Len reports the number of buffered samples.
func (b *MetricsRingBuffer) Len() int {
	if b == nil {
		return 0
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.count
}

// Clear empties the ring buffer.
func (b *MetricsRingBuffer) Clear() {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.start = 0
	b.count = 0
}

// SampleProcessMetrics collects one live metric sample, preferring loopback Actuator /actuator/metrics
// (zero subprocesses) and falling back to OS process stats + optional jstat -gc.
// All attempts share a single bounded timeout budget (1.5s).
func SampleProcessMetrics(ctx context.Context, opts ProcessMetricsOptions) (ProcessMetricSample, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	sampleCtx, cancel := context.WithTimeout(ctx, defaultMetricsTimeout)
	defer cancel()

	if opts.ActuatorClient != nil && IsLoopbackURL(opts.ActuatorClient.BaseURL) {
		if sample, err := opts.ActuatorClient.FetchActuatorPerformanceSample(sampleCtx); err == nil {
			return sample, nil
		}
	}
	if opts.PID <= 0 || sampleCtx.Err() != nil {
		return ProcessMetricSample{}, ErrProcessMetricsUnavailable
	}

	sample, err := sampleOSProcessMetrics(sampleCtx, opts.PID)
	gotOS := err == nil
	if !gotOS {
		sample = ProcessMetricSample{
			Timestamp:   time.Now(),
			CPUPercent:  -1,
			HeapUsedMB:  -1,
			HeapMaxMB:   -1,
			RSSMB:       -1,
			ThreadCount: -1,
		}
	}

	gotJStat := false
	if opts.EnableJStat && sample.HeapUsedMB < 0 {
		if jstat := resolveJDKBinary(opts.JStatBin, opts.JDKHome, "jstat"); jstat != "" {
			if out, jErr := runBoundedCommand(sampleCtx, jstat, []string{"-gc", strconv.Itoa(opts.PID)}, 32<<10); jErr == nil {
				if usedMB, maxMB, ok := ParseJStatGC(out); ok {
					sample.HeapUsedMB = usedMB
					sample.HeapMaxMB = maxMB
					gotJStat = true
				}
			}
		}
	}

	if !gotOS && !gotJStat {
		if err != nil {
			return sample, fmt.Errorf("%w: %v", ErrProcessMetricsUnavailable, err)
		}
		return sample, ErrProcessMetricsUnavailable
	}
	if gotOS && gotJStat {
		sample.Source = "os+jstat"
	} else if gotJStat {
		sample.Source = "jstat"
	} else {
		sample.Source = "os"
	}
	return sample, nil
}

// ParsePSMetrics parses `ps -p <pid> -o %cpu=,rss=` output (RSS in KiB) into CPU% and RSS MB.
func ParsePSMetrics(output string) (cpuPct float64, rssMB float64, ok bool) {
	scanner := bufio.NewScanner(strings.NewReader(output))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		cpu, err1 := strconv.ParseFloat(strings.ReplaceAll(fields[0], ",", "."), 64)
		rssKB, err2 := strconv.ParseFloat(fields[1], 64)
		if err1 != nil || err2 != nil || math.IsNaN(cpu) || math.IsInf(cpu, 0) || math.IsNaN(rssKB) || math.IsInf(rssKB, 0) {
			continue
		}
		if cpu < 0 {
			cpu = 0
		}
		if rssKB < 0 {
			rssKB = 0
		}
		return cpu, rssKB / 1024.0, true
	}
	return 0, 0, false
}

// ParseDarwinThreadCount counts threads reported by `ps -M -p <pid>` (excluding the header line).
func ParseDarwinThreadCount(output string) int {
	lines := 0
	scanner := bufio.NewScanner(strings.NewReader(output))
	for scanner.Scan() {
		if strings.TrimSpace(scanner.Text()) != "" {
			lines++
		}
	}
	if lines <= 1 {
		return -1
	}
	return lines - 1
}

// ParseProcStatusMetrics parses Linux `/proc/<pid>/status` for VmRSS (in MB) and Threads count.
func ParseProcStatusMetrics(statusText string) (rssMB float64, threads int, ok bool) {
	rssMB = -1
	threads = -1
	scanner := bufio.NewScanner(strings.NewReader(statusText))
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.HasPrefix(line, "VmRSS:"):
			fields := strings.Fields(strings.TrimPrefix(line, "VmRSS:"))
			if len(fields) >= 1 {
				if kb, err := strconv.ParseFloat(fields[0], 64); err == nil && kb >= 0 {
					rssMB = kb / 1024.0
					ok = true
				}
			}
		case strings.HasPrefix(line, "Threads:"):
			fields := strings.Fields(strings.TrimPrefix(line, "Threads:"))
			if len(fields) >= 1 {
				if n, err := strconv.Atoi(fields[0]); err == nil && n > 0 {
					threads = n
					ok = true
				}
			}
		}
	}
	return rssMB, threads, ok
}

// ParseJStatGC parses `jstat -gc <pid>` output into JVM heap used MB and committed/max MB.
// Columns include S0C, S1C, S0U, S1U, EC, EU, OC, OU (all in KiB).
func ParseJStatGC(output string) (heapUsedMB float64, heapCapMB float64, ok bool) {
	var header, values []string
	scanner := bufio.NewScanner(strings.NewReader(output))
	for scanner.Scan() {
		fields := strings.Fields(strings.TrimSpace(scanner.Text()))
		if len(fields) < 8 {
			continue
		}
		if header == nil {
			header = fields
			continue
		}
		values = fields
		break
	}
	if len(header) == 0 || len(values) < len(header) {
		return 0, 0, false
	}
	col := make(map[string]float64, len(header))
	for i, name := range header {
		v, err := strconv.ParseFloat(strings.ReplaceAll(values[i], ",", "."), 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			continue
		}
		col[name] = v
	}
	// Require at least EU and OU (eden + old generation used).
	eu, hasEU := col["EU"]
	ou, hasOU := col["OU"]
	if !hasEU || !hasOU {
		return 0, 0, false
	}
	usedKB := col["S0U"] + col["S1U"] + eu + ou
	capKB := col["S0C"] + col["S1C"] + col["EC"] + col["OC"]
	if usedKB < 0 {
		usedKB = 0
	}
	if capKB < usedKB {
		capKB = usedKB
	}
	return usedKB / 1024.0, capKB / 1024.0, true
}
