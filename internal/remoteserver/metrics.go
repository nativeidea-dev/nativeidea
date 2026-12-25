package remoteserver

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

// ProcessStat captures one remote process resource sample.
type ProcessStat struct {
	PID        int     `json:"pid"`
	Name       string  `json:"name"`
	CPUPercent float64 `json:"cpuPercent"`
	MemoryMB   float64 `json:"memoryMB"`
}

// ContainerResourceStat captures one remote container resource sample.
type ContainerResourceStat struct {
	Name        string  `json:"name"`
	CPUPercent  float64 `json:"cpuPercent"`
	MemoryUsage string  `json:"memoryUsage"`
	MemoryPct   float64 `json:"memoryPercent"`
}

// HostResourceSnapshot represents a point-in-time CPU, RAM, disk, and process/container snapshot.
type HostResourceSnapshot struct {
	GOOS             string                  `json:"goos"`
	Hostname         string                  `json:"hostname"`
	CPUPercent       float64                 `json:"cpuPercent"`
	MemoryUsedBytes  uint64                  `json:"memoryUsedBytes"`
	MemoryTotalBytes uint64                  `json:"memoryTotalBytes"`
	DiskUsedBytes    uint64                  `json:"diskUsedBytes"`
	DiskTotalBytes   uint64                  `json:"diskTotalBytes"`
	DiskMount        string                  `json:"diskMount"`
	LoadAverage      string                  `json:"loadAverage,omitempty"`
	Processes        []ProcessStat           `json:"processes,omitempty"`
	Containers       []ContainerResourceStat `json:"containers,omitempty"`
	CollectedAt      time.Time               `json:"collectedAt"`
}

// ParseLinuxProcStat computes total CPU utilization percentage from two snapshots
// of /proc/stat (first "cpu ..." aggregate line).
func ParseLinuxProcStat(prev, curr string) (float64, bool) {
	pTotal, pIdle, ok1 := parseProcStatLine(prev)
	cTotal, cIdle, ok2 := parseProcStatLine(curr)
	if !ok1 || !ok2 || cTotal <= pTotal {
		return 0, false
	}
	dTotal := float64(cTotal - pTotal)
	dIdle := float64(cIdle - pIdle)
	if dIdle < 0 {
		dIdle = 0
	}
	pct := (dTotal - dIdle) * 100 / dTotal
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return pct, true
}

func parseProcStatLine(content string) (total uint64, idle uint64, ok bool) {
	for _, line := range strings.Split(content, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 5 && fields[0] == "cpu" {
			var vals []uint64
			for _, f := range fields[1:] {
				v, err := strconv.ParseUint(f, 10, 64)
				if err != nil {
					return 0, 0, false
				}
				vals = append(vals, v)
				total += v
			}
			// idle = idle (index 3) + iowait (index 4 if present)
			idle = vals[3]
			if len(vals) > 4 {
				idle += vals[4]
			}
			return total, idle, true
		}
	}
	return 0, 0, false
}

// ParseLinuxMemInfo parses /proc/meminfo and returns (usedBytes, totalBytes, ok).
func ParseLinuxMemInfo(content string) (usedBytes, totalBytes uint64, ok bool) {
	var memTotal, memAvailable, memFree, buffers, cached uint64
	hasAvail := false
	for _, line := range strings.Split(content, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		key := strings.TrimSuffix(fields[0], ":")
		valKB, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		valBytes := valKB * 1024
		switch key {
		case "MemTotal":
			memTotal = valBytes
		case "MemAvailable":
			memAvailable = valBytes
			hasAvail = true
		case "MemFree":
			memFree = valBytes
		case "Buffers":
			buffers = valBytes
		case "Cached":
			cached = valBytes
		}
	}
	if memTotal == 0 {
		return 0, 0, false
	}
	avail := memAvailable
	if !hasAvail {
		avail = memFree + buffers + cached
	}
	if avail > memTotal {
		avail = memTotal
	}
	return memTotal - avail, memTotal, true
}

// ParseMacOSVMStat parses `vm_stat` output together with total physical memory bytes
// (from `sysctl -n hw.memsize`) and returns (usedBytes, totalBytes, ok).
func ParseMacOSVMStat(vmStatOut string, totalMemBytes uint64) (usedBytes, totalBytes uint64, ok bool) {
	var pageSize uint64 = 4096
	var active, wired, compressed uint64
	foundAny := false
	for _, line := range strings.Split(vmStatOut, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.Contains(trimmed, "page size of ") {
			parts := strings.Split(trimmed, "page size of ")
			if len(parts) > 1 {
				numStr := strings.Fields(parts[1])[0]
				if ps, err := strconv.ParseUint(numStr, 10, 64); err == nil && ps > 0 {
					pageSize = ps
				}
			}
			continue
		}
		label, rest, hasColon := strings.Cut(trimmed, ":")
		if !hasColon {
			continue
		}
		valStr := strings.TrimRight(strings.TrimSpace(rest), ".")
		val, err := strconv.ParseUint(valStr, 10, 64)
		if err != nil {
			continue
		}
		switch strings.TrimSpace(label) {
		case "Pages active":
			active = val
			foundAny = true
		case "Pages wired down":
			wired = val
			foundAny = true
		case "Pages occupied by compressor":
			compressed = val
			foundAny = true
		}
	}
	if !foundAny || totalMemBytes == 0 {
		return 0, 0, false
	}
	used := (active + wired + compressed) * pageSize
	if used > totalMemBytes {
		used = totalMemBytes
	}
	return used, totalMemBytes, true
}

// ParseDFOutput parses `df -kP <path>` output into (usedBytes, totalBytes, mount, ok).
func ParseDFOutput(output string) (usedBytes, totalBytes uint64, mount string, ok bool) {
	lines := strings.Split(strings.TrimSpace(output), "\n")
	if len(lines) < 2 {
		return 0, 0, "", false
	}
	fields := strings.Fields(lines[len(lines)-1])
	if len(fields) < 6 {
		return 0, 0, "", false
	}
	totalKB, err1 := strconv.ParseUint(fields[1], 10, 64)
	usedKB, err2 := strconv.ParseUint(fields[2], 10, 64)
	if err1 != nil || err2 != nil || totalKB == 0 {
		return 0, 0, "", false
	}
	mount = strings.Join(fields[5:], " ")
	return usedKB * 1024, totalKB * 1024, mount, true
}

// ParseProcessStats parses `ps -eo pid=,pcpu=,rss=,comm=` lines (top N processes).
func ParseProcessStats(output string, limit int) []ProcessStat {
	if limit <= 0 {
		limit = 6
	}
	var out []ProcessStat
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		cpu, err2 := strconv.ParseFloat(fields[1], 64)
		rssKB, err3 := strconv.ParseFloat(fields[2], 64)
		if err1 != nil || err2 != nil || err3 != nil {
			continue
		}
		name := strings.Join(fields[3:], " ")
		if idx := strings.LastIndex(name, "/"); idx >= 0 && idx+1 < len(name) {
			name = name[idx+1:]
		}
		out = append(out, ProcessStat{
			PID:        pid,
			Name:       name,
			CPUPercent: cpu,
			MemoryMB:   rssKB / 1024.0,
		})
		if len(out) >= limit {
			break
		}
	}
	return out
}

// ParseDockerStatsOutput parses `docker stats --no-stream --format '{{.Name}}\t{{.CPUPerc}}\t{{.MemUsage}}\t{{.MemPerc}}'`.
func ParseDockerStatsOutput(output string, limit int) []ContainerResourceStat {
	if limit <= 0 {
		limit = 6
	}
	var out []ContainerResourceStat
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 4 {
			continue
		}
		cpu, _ := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(parts[1]), "%"), 64)
		memPct, _ := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(parts[3]), "%"), 64)
		out = append(out, ContainerResourceStat{
			Name:        strings.TrimSpace(parts[0]),
			CPUPercent:  cpu,
			MemoryUsage: strings.TrimSpace(parts[2]),
			MemoryPct:   memPct,
		})
		if len(out) >= limit {
			break
		}
	}
	return out
}

// CollectHostResources gathers lightweight CPU, RAM, disk, process, and optional
// container stats on the remote host without CGO.
func CollectHostResources(ctx context.Context, projectPath string) HostResourceSnapshot {
	if ctx == nil {
		ctx = context.Background()
	}
	pollCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	host, _ := os.Hostname()
	snap := HostResourceSnapshot{
		GOOS:        runtime.GOOS,
		Hostname:    host,
		CollectedAt: time.Now().UTC(),
	}
	targetPath := projectPath
	if targetPath == "" {
		targetPath = "."
	}

	switch runtime.GOOS {
	case "linux":
		if first, err := os.ReadFile("/proc/stat"); err == nil {
			select {
			case <-time.After(120 * time.Millisecond):
				if second, err := os.ReadFile("/proc/stat"); err == nil {
					if pct, ok := ParseLinuxProcStat(string(first), string(second)); ok {
						snap.CPUPercent = pct
					}
				}
			case <-pollCtx.Done():
			}
		}
		if mem, err := os.ReadFile("/proc/meminfo"); err == nil {
			if used, total, ok := ParseLinuxMemInfo(string(mem)); ok {
				snap.MemoryUsedBytes, snap.MemoryTotalBytes = used, total
			}
		}
		if load, err := os.ReadFile("/proc/loadavg"); err == nil {
			if fields := strings.Fields(string(load)); len(fields) >= 3 {
				snap.LoadAverage = strings.Join(fields[:3], " ")
			}
		}
		if dfOut, err := procutil.CommandContext(pollCtx, "df", "-kP", targetPath).Output(); err == nil {
			if used, total, mount, ok := ParseDFOutput(string(dfOut)); ok {
				snap.DiskUsedBytes, snap.DiskTotalBytes, snap.DiskMount = used, total, mount
			}
		}
		if psOut, err := procutil.CommandContext(pollCtx, "ps", "-eo", "pid=,pcpu=,rss=,comm=", "--sort=-pcpu").Output(); err == nil {
			snap.Processes = ParseProcessStats(string(psOut), 5)
		}

	case "darwin":
		var memSize uint64
		if out, err := procutil.CommandContext(pollCtx, "sysctl", "-n", "hw.memsize").Output(); err == nil {
			memSize, _ = strconv.ParseUint(strings.TrimSpace(string(out)), 10, 64)
		}
		if vmOut, err := procutil.CommandContext(pollCtx, "vm_stat").Output(); err == nil {
			if used, total, ok := ParseMacOSVMStat(string(vmOut), memSize); ok {
				snap.MemoryUsedBytes, snap.MemoryTotalBytes = used, total
			}
		}
		if loadOut, err := procutil.CommandContext(pollCtx, "sysctl", "-n", "vm.loadavg").Output(); err == nil {
			snap.LoadAverage = strings.Trim(strings.TrimSpace(string(loadOut)), "{} ")
		}
		if dfOut, err := procutil.CommandContext(pollCtx, "df", "-kP", targetPath).Output(); err == nil {
			if used, total, mount, ok := ParseDFOutput(string(dfOut)); ok {
				snap.DiskUsedBytes, snap.DiskTotalBytes, snap.DiskMount = used, total, mount
			}
		}
		if psOut, err := procutil.CommandContext(pollCtx, "ps", "-Arco", "pid=,pcpu=,rss=,comm=").Output(); err == nil {
			snap.Processes = ParseProcessStats(string(psOut), 5)
			var sumCPU float64
			for _, p := range snap.Processes {
				sumCPU += p.CPUPercent
			}
			cpus := float64(max(1, runtime.NumCPU()))
			snap.CPUPercent = min(100.0, sumCPU/cpus)
		}
	}

	if dockerBin, err := exec.LookPath("docker"); err == nil {
		if stOut, err := procutil.CommandContext(pollCtx, dockerBin, "stats", "--no-stream", "--format", "{{.Name}}\t{{.CPUPerc}}\t{{.MemUsage}}\t{{.MemPerc}}").Output(); err == nil {
			snap.Containers = ParseDockerStatsOutput(string(stOut), 5)
		}
	}

	return snap
}
