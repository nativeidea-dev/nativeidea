package workspace

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

func TestMetricsRingBufferConcurrencyAndEviction(t *testing.T) {
	buf := NewMetricsRingBuffer(5)
	for i := 1; i <= 8; i++ {
		buf.Push(ProcessMetricSample{
			Timestamp:   time.Unix(int64(i), 0),
			CPUPercent:  float64(i * 10),
			ThreadCount: i,
		})
	}
	if buf.Len() != 5 {
		t.Fatalf("Len() = %d, want 5", buf.Len())
	}
	snap := buf.Snapshot()
	if len(snap) != 5 || snap[0].ThreadCount != 4 || snap[4].ThreadCount != 8 {
		t.Fatalf("unexpected ring eviction order: %+v", snap)
	}
	latest, ok := buf.Latest()
	if !ok || latest.ThreadCount != 8 {
		t.Fatalf("Latest() = %+v, %v", latest, ok)
	}

	// Concurrent writers and readers under -race.
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 60; i++ {
				buf.Push(ProcessMetricSample{CPUPercent: float64(id + i), ThreadCount: i})
				_ = buf.Snapshot()
				_, _ = buf.Latest()
			}
		}(w)
	}
	wg.Wait()
	if buf.Len() != 5 {
		t.Fatalf("Len() after concurrent pushes = %d, want 5", buf.Len())
	}
	buf.Clear()
	if buf.Len() != 0 {
		t.Fatalf("Len() after Clear = %d, want 0", buf.Len())
	}
}

func TestProcessMetricsParsers(t *testing.T) {
	// 1. ps -p <pid> -o %cpu=,rss=
	cpu, rssMB, ok := ParsePSMetrics("  18.5  262144\n")
	if !ok || cpu != 18.5 || rssMB != 256.0 {
		t.Fatalf("ParsePSMetrics = (%v, %v, %v)", cpu, rssMB, ok)
	}
	// Comma decimal locale support
	cpu2, rss2, ok2 := ParsePSMetrics(" 4,2 10240\n")
	if !ok2 || cpu2 != 4.2 || rss2 != 10.0 {
		t.Fatalf("ParsePSMetrics comma locale = (%v, %v, %v)", cpu2, rss2, ok2)
	}
	// P2-1: NaN / Inf values must be rejected.
	if _, _, badOK := ParsePSMetrics("NaN 1024\n"); badOK {
		t.Fatal("ParsePSMetrics must reject NaN")
	}
	if _, _, badOK := ParsePSMetrics("Inf 1024\n"); badOK {
		t.Fatal("ParsePSMetrics must reject Inf")
	}

	// 2. macOS ps -M thread count
	psM := "USER PID TT %CPU STAT PRI STIME UTIME COMMAND\nuser 123 ?? 0.0 S 31T 0:00.01 0:00.02 java\nuser 123 ?? 0.0 S 31T 0:00.01 0:00.02\nuser 123 ?? 0.0 S 31T 0:00.01 0:00.02\n"
	if threads := ParseDarwinThreadCount(psM); threads != 3 {
		t.Fatalf("ParseDarwinThreadCount = %d, want 3", threads)
	}

	// 3. Linux /proc/<pid>/status
	procStatus := "Name:\tjava\nState:\tS (sleeping)\nVmRSS:\t  131072 kB\nThreads:\t27\n"
	pRSS, pThreads, pOK := ParseProcStatusMetrics(procStatus)
	if !pOK || pRSS != 128.0 || pThreads != 27 {
		t.Fatalf("ParseProcStatusMetrics = (%v, %v, %v)", pRSS, pThreads, pOK)
	}

	// 4. jstat -gc output
	jstatOut := ` S0C    S1C    S0U    S1U      EC       EU        OC         OU       MC     MU    CCSC   CCSU   YGC     YGCT    FGC    FGCT     GCT
10240.0 10240.0  0.0   5120.0 81920.0  40960.0  204800.0  102400.0  40960.0 38000.0 4096.0 3800.0     12    0.120     1    0.050    0.170
`
	usedMB, capMB, jOK := ParseJStatGC(jstatOut)
	if !jOK {
		t.Fatal("ParseJStatGC failed")
	}
	// Used = (0 + 5120 + 40960 + 102400) / 1024 = 145 MB
	// Cap  = (10240 + 10240 + 81920 + 204800) / 1024 = 300 MB
	if usedMB < 144.9 || usedMB > 145.1 || capMB < 299.9 || capMB > 300.1 {
		t.Fatalf("ParseJStatGC = (used=%.2f, cap=%.2f), want (145, 300)", usedMB, capMB)
	}
}

func TestSampleProcessMetricsActuatorAndJStatFallback(t *testing.T) {
	// 1. Actuator priority (zero subprocesses even when PID == 0).
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/actuator/metrics/process.cpu.usage":
			_, _ = w.Write([]byte(`{"name":"process.cpu.usage","measurements":[{"statistic":"VALUE","value":0.25}]}`))
		case "/actuator/metrics/jvm.memory.used":
			_, _ = w.Write([]byte(`{"name":"jvm.memory.used","measurements":[{"statistic":"VALUE","value":67108864}]}`))
		case "/actuator/metrics/jvm.memory.max":
			_, _ = w.Write([]byte(`{"name":"jvm.memory.max","measurements":[{"statistic":"VALUE","value":268435456}]}`))
		case "/actuator/metrics/jvm.threads.live":
			_, _ = w.Write([]byte(`{"name":"jvm.threads.live","measurements":[{"statistic":"VALUE","value":19}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	sample, err := SampleProcessMetrics(context.Background(), ProcessMetricsOptions{
		ActuatorClient: NewActuatorClient(srv.URL, "/actuator", nil),
	})
	if err != nil {
		t.Fatalf("SampleProcessMetrics actuator: %v", err)
	}
	if sample.Source != "actuator" || sample.CPUPercent != 25 || sample.HeapUsedMB != 64 || sample.HeapMaxMB != 256 || sample.ThreadCount != 19 {
		t.Fatalf("unexpected actuator sample: %+v", sample)
	}

	// 2. OS + fake jstat fallback for current process (Unix).
	if runtime.GOOS == "windows" {
		return
	}
	dir := t.TempDir()
	fakeJStat := filepath.Join(dir, "jstat")
	script := `#!/bin/sh
echo " S0C    S1C    S0U    S1U      EC       EU        OC         OU"
echo "1024.0 1024.0  0.0   512.0  4096.0   2048.0   16384.0    8192.0"
`
	if err := os.WriteFile(fakeJStat, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	osSample, err := SampleProcessMetrics(context.Background(), ProcessMetricsOptions{
		PID:         os.Getpid(),
		EnableJStat: true,
		JStatBin:    fakeJStat,
	})
	if err != nil {
		t.Fatalf("SampleProcessMetrics os+jstat: %v", err)
	}
	if osSample.Source != "os+jstat" || osSample.RSSMB <= 0 || osSample.HeapUsedMB < 10 || osSample.HeapUsedMB > 11 {
		t.Fatalf("unexpected os+jstat sample: %+v", osSample)
	}
}
