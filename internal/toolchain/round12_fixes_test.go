package toolchain

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

// TestRound12P2_ABackgroundReaperHandoffSlowEnumAndIndependentSleep verifies P2-A:
// When KillBounded cannot confirm complete termination within its synchronous
// budget (e.g. 320ms slow proc enumeration on early exit or timeout, or detached
// /bin/sleep under normal enumeration), runBoundedCommand hands off the live
// ProcessTree to a bounded background reaper without prematurely closing it,
// ensuring detached descendants are reaped cleanly without blocking probe return!
func TestRound12P2_ABackgroundReaperHandoffSlowEnumAndIndependentSleep(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX detached setsid python3/sleep reaper handoff test")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}
	sleepBin := "/bin/sleep"
	if _, err := os.Stat(sleepBin); err != nil {
		sleepBin, err = exec.LookPath("sleep")
		if err != nil {
			t.Skip("sleep binary required")
		}
	}

	waitPIDDead := func(t *testing.T, pid string, timeout time.Duration) {
		t.Helper()
		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) {
			if exec.Command("kill", "-0", pid).Run() != nil {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("detached descendant pid=%s survived background reaper handoff after %v!", pid, timeout)
	}

	t.Run("slow-enum-early-exit-reaps-independent-python", func(t *testing.T) {
		restore := procutil.SetProcessEnumHookForTest(func(ctx context.Context) {
			select {
			case <-ctx.Done():
			case <-time.After(320 * time.Millisecond):
			}
		})
		defer restore()

		dir := t.TempDir()
		pidFile := filepath.Join(dir, "detached.pid")
		launcherPy := filepath.Join(dir, "launcher.py")
		code := fmt.Sprintf(`import os, subprocess, sys
p = subprocess.Popen(
    [sys.executable, "-c", "import time; time.sleep(30)"],
    stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
    close_fds=True, start_new_session=True,
)
open(%q, "w").write(str(p.pid))
print("1.0.0", flush=True)
sys.exit(0)
`, pidFile)
		if err := os.WriteFile(launcherPy, []byte(code), 0o644); err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		out, err := runBoundedCommand(ctx, pyBin, []string{launcherPy}, os.Environ())
		if err != nil {
			t.Fatalf("runBoundedCommand failed: %v (out=%q)", err, string(out))
		}
		b, err := os.ReadFile(pidFile)
		if err != nil {
			t.Fatalf("detached pid file missing: %v", err)
		}
		pid := strings.TrimSpace(string(b))
		t.Cleanup(func() { _ = exec.Command("kill", "-9", pid).Run() })

		// Background reaper handoff MUST reap the detached Python child!
		waitPIDDead(t, pid, 3*time.Second)
	})

	t.Run("slow-enum-timeout-reaps-independent-python", func(t *testing.T) {
		restore := procutil.SetProcessEnumHookForTest(func(ctx context.Context) {
			select {
			case <-ctx.Done():
			case <-time.After(320 * time.Millisecond):
			}
		})
		defer restore()

		dir := t.TempDir()
		pidFile := filepath.Join(dir, "detached-timeout.pid")
		launcherPy := filepath.Join(dir, "launcher_timeout.py")
		code := fmt.Sprintf(`import subprocess, sys, time
p = subprocess.Popen(
    [sys.executable, "-c", "import time; time.sleep(30)"],
    stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
    close_fds=True, start_new_session=True,
)
open(%q, "w").write(str(p.pid))
time.sleep(30)
`, pidFile)
		if err := os.WriteFile(launcherPy, []byte(code), 0o644); err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
		defer cancel()
		_, err := runBoundedCommand(ctx, pyBin, []string{launcherPy}, os.Environ())
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded, got %v", err)
		}
		b, rErr := os.ReadFile(pidFile)
		if rErr != nil {
			t.Fatalf("detached pid file missing: %v", rErr)
		}
		pid := strings.TrimSpace(string(b))
		t.Cleanup(func() { _ = exec.Command("kill", "-9", pid).Run() })

		waitPIDDead(t, pid, 3*time.Second)
	})

	t.Run("normal-enum-independent-sleep-reaped", func(t *testing.T) {
		dir := t.TempDir()
		pidFile := filepath.Join(dir, "detached-sleep.pid")
		launcherPy := filepath.Join(dir, "launcher_sleep.py")
		code := fmt.Sprintf(`import subprocess, sys
p = subprocess.Popen(
    [%q, "30"],
    stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
    close_fds=True, start_new_session=True,
)
open(%q, "w").write(str(p.pid))
print("1.0.0", flush=True)
sys.exit(0)
`, sleepBin, pidFile)
		if err := os.WriteFile(launcherPy, []byte(code), 0o644); err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		out, err := runBoundedCommand(ctx, pyBin, []string{launcherPy}, os.Environ())
		if err != nil {
			t.Fatalf("runBoundedCommand failed: %v (out=%q)", err, string(out))
		}
		b, err := os.ReadFile(pidFile)
		if err != nil {
			t.Fatalf("detached sleep pid file missing: %v", err)
		}
		pid := strings.TrimSpace(string(b))
		t.Cleanup(func() { _ = exec.Command("kill", "-9", pid).Run() })

		waitPIDDead(t, pid, 3*time.Second)
	})
}

// TestRound12P2_DNonTimeoutWaitErrorsClassifiedAbnormal verifies P2-D:
// Any non-timeout unconfirmed Wait error (such as ECHILD or an unknown error)
// MUST be classified as abnormal (probe failed) even when forceKilled==true
// and killTerminated==true.
func TestRound12P2_DNonTimeoutWaitErrorsClassifiedAbnormal(t *testing.T) {
	if !classifyProbeExitAbnormal(syscall.ECHILD, true, true) {
		t.Fatal("ECHILD with forceKilled=true, killTerminated=true was classified normal, want abnormal")
	}
	if !classifyProbeExitAbnormal(fmt.Errorf("wait failed: %w", syscall.ECHILD), true, true) {
		t.Fatal("wrapped ECHILD was classified normal, want abnormal")
	}
	if !classifyProbeExitAbnormal(errors.New("unexpected wait error"), true, true) {
		t.Fatal("unknown Wait error with forceKilled=true, killTerminated=true was classified normal, want abnormal")
	}
	if classifyProbeExitAbnormal(nil, true, true) {
		t.Fatal("nil error must be classified normal (abnormal=false)")
	}
}
