package toolchain

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

// TestRound11P2_2SameGroupSleepReapedAndBoundedEarlyExitCleanup verifies P2-2:
//
//	(a) When a version probe shell exits immediately leaving a same-group
//	    `/bin/sleep 30` child (TestEightReap pattern), runBoundedCommand reaps
//	    the same-group child cleanly!
//	(b) On early root exit under a 320ms slow process-enumeration hook,
//	    runBoundedCommand uses a bounded cleanup budget and NEVER blocks on an
//	    unbounded context.Background() scan!
func TestRound11P2_2SameGroupSleepReapedAndBoundedEarlyExitCleanup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell same-group sleep test")
	}
	sleepBin := "/bin/sleep"
	if _, err := os.Stat(sleepBin); err != nil {
		sleepBin, err = exec.LookPath("sleep")
		if err != nil {
			t.Skip("sleep binary required")
		}
	}

	t.Run("same-group-sleep-child-reaped", func(t *testing.T) {
		dir := t.TempDir()
		pidFile := filepath.Join(dir, "sleep.pid")
		script := filepath.Join(dir, "probe.sh")
		body := fmt.Sprintf("#!/bin/sh\n'%s' 30 </dev/null >/dev/null 2>&1 &\necho $! > '%s'\necho '1.0.0'\nexit 0\n", sleepBin, pidFile)
		if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		out, err := runBoundedCommand(ctx, script, nil, os.Environ())
		if err != nil {
			t.Fatalf("runBoundedCommand failed: %v (out=%q)", err, string(out))
		}
		if strings.TrimSpace(string(out)) != "1.0.0" {
			t.Fatalf("unexpected probe output: %q", string(out))
		}
		b, err := os.ReadFile(pidFile)
		if err != nil {
			t.Fatalf("sleep pid file missing: %v", err)
		}
		sleepPID := strings.TrimSpace(string(b))
		t.Cleanup(func() { _ = exec.Command("kill", "-9", sleepPID).Run() })

		// Same-group /bin/sleep child MUST be dead promptly after runBoundedCommand returns!
		deadline := time.Now().Add(1500 * time.Millisecond)
		for time.Now().Before(deadline) {
			if exec.Command("kill", "-0", sleepPID).Run() != nil {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("same-group %s child pid=%s survived runBoundedCommand early root exit!", sleepBin, sleepPID)
	})

	t.Run("early-exit-bounded-under-slow-proc-enum", func(t *testing.T) {
		restore := procutil.SetProcessEnumHookForTest(func(ctx context.Context) {
			select {
			case <-ctx.Done():
			case <-time.After(1500 * time.Millisecond):
			}
		})
		defer restore()

		dir := t.TempDir()
		script := filepath.Join(dir, "fast.sh")
		if err := os.WriteFile(script, []byte("#!/bin/sh\necho '1.0.0'\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		start := time.Now()
		out, err := runBoundedCommand(ctx, script, nil, os.Environ())
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("runBoundedCommand failed: %v (out=%q)", err, string(out))
		}
		// Must finish well under the 1.5s slow proc enum hook (proving bounded cleanup)!
		if elapsed >= 900*time.Millisecond {
			t.Fatalf("runBoundedCommand early-exit cleanup blocked for %v (want <900ms; unbounded proc scan?)", elapsed)
		}
	})
}

// TestRound11P2_5WaitTimeoutAlwaysClassifiedAbnormal verifies P2-5:
// An unconfirmed Wait timeout (errProbeWaitTimeout) MUST ALWAYS be classified as
// abnormal (probe failure), even when probeTriggeredKill and killSent are true.
func TestRound11P2_5WaitTimeoutAlwaysClassifiedAbnormal(t *testing.T) {
	if !classifyProbeExitAbnormal(errProbeWaitTimeout, true, true) {
		t.Fatal("errProbeWaitTimeout with probeTriggeredKill=true, killSent=true was classified normal, want abnormal")
	}
	if !classifyProbeExitAbnormal(errProbeWaitTimeout, true, false) {
		t.Fatal("errProbeWaitTimeout with probeTriggeredKill=true, killSent=false was classified normal, want abnormal")
	}
	wrapped := fmt.Errorf("probe cleanup: %w", errProbeWaitTimeout)
	if !classifyProbeExitAbnormal(wrapped, true, true) {
		t.Fatal("wrapped errProbeWaitTimeout was classified normal, want abnormal")
	}
}
