package remoteserver

import (
	"bufio"
	"encoding/json"
	"io"
	"math"
	"testing"
)

func TestRemoteHostMetricParsers(t *testing.T) {
	// Linux /proc/stat CPU delta
	prev := "cpu  1000 0 500 8500 0 0 0 0 0 0\n"
	curr := "cpu  1300 0 600 9100 0 0 0 0 0 0\n"
	// dTotal = 1000, dIdle = 600 -> 40% busy
	cpuPct, ok := ParseLinuxProcStat(prev, curr)
	if !ok || math.Abs(cpuPct-40.0) > 0.01 {
		t.Fatalf("ParseLinuxProcStat = (%v, %v), want (40.0, true)", cpuPct, ok)
	}

	// Linux /proc/meminfo
	memInfo := `MemTotal:       16384000 kB
MemFree:         2048000 kB
MemAvailable:    6144000 kB
`
	used, total, ok := ParseLinuxMemInfo(memInfo)
	if !ok || total != 16384000*1024 || used != (16384000-6144000)*1024 {
		t.Fatalf("ParseLinuxMemInfo = (%d, %d, %v)", used, total, ok)
	}

	// macOS vm_stat
	vmStat := `Mach Virtual Memory Statistics: (page size of 16384 bytes)
Pages free:                              100000.
Pages active:                            200000.
Pages inactive:                           50000.
Pages wired down:                        100000.
Pages occupied by compressor:             50000.
`
	totalBytes := uint64(16 * 1024 * 1024 * 1024)
	macUsed, macTotal, ok := ParseMacOSVMStat(vmStat, totalBytes)
	wantMacUsed := uint64(350000) * 16384
	if !ok || macUsed != wantMacUsed || macTotal != totalBytes {
		t.Fatalf("ParseMacOSVMStat = (%d, %d, %v), want (%d, %d, true)", macUsed, macTotal, ok, wantMacUsed, totalBytes)
	}

	// df -kP
	dfOut := `Filesystem 1024-blocks Used Available Capacity Mounted on
/dev/sda1 104857600 41943040 62914560 40% /workspaces
`
	dUsed, dTotal, mount, ok := ParseDFOutput(dfOut)
	if !ok || dUsed != 41943040*1024 || dTotal != 104857600*1024 || mount != "/workspaces" {
		t.Fatalf("ParseDFOutput = (%d, %d, %q, %v)", dUsed, dTotal, mount, ok)
	}

	// ps process stats
	psOut := "  1234  45.2  262144 /usr/bin/go\n  5678  12.0   65536 node\n"
	procs := ParseProcessStats(psOut, 5)
	if len(procs) != 2 || procs[0].Name != "go" || procs[0].PID != 1234 || math.Abs(procs[0].MemoryMB-256.0) > 0.1 {
		t.Fatalf("ParseProcessStats = %+v", procs)
	}

	// docker stats
	dockerStats := "api-web\t14.50%\t128MiB / 2GiB\t6.25%\n"
	cstats := ParseDockerStatsOutput(dockerStats, 5)
	if len(cstats) != 1 || cstats[0].Name != "api-web" || math.Abs(cstats[0].CPUPercent-14.5) > 0.01 {
		t.Fatalf("ParseDockerStatsOutput = %+v", cstats)
	}
}

func TestHostMetricsRPCEndpoint(t *testing.T) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- Serve(inR, outW)
	}()

	req := map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "host_metrics",
		"params":  map[string]any{},
	}
	if err := WriteFrame(inW, req); err != nil {
		t.Fatal(err)
	}
	frame, err := ReadFrame(bufio.NewReader(outR))
	if err != nil {
		t.Fatal(err)
	}
	var resp struct {
		Result HostResourceSnapshot `json:"result"`
		Error  *rpcError            `json:"error"`
	}
	if err := json.Unmarshal(frame, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Error != nil {
		t.Fatalf("host_metrics RPC error: %+v", resp.Error)
	}
	if resp.Result.GOOS == "" || resp.Result.CollectedAt.IsZero() {
		t.Fatalf("unexpected host_metrics snapshot: %+v", resp.Result)
	}
	_ = inW.Close()
	<-done
}
