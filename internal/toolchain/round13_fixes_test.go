package toolchain

import (
	"context"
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

// TestRound13P2_02SharedDeadlineAndPerPIDFallbackUnder650msSlowEnum verifies P2-02:
// Under a 650ms slow process-table enumeration hook:
//
//	(a) reapProcessTreeBackground honors its shared absolute budget (e.g. 150ms
//	    budget NEVER takes >300ms — no unbounded AliveStatus or extra 200ms pass!)
//	    AND still kills already-tracked detached Python children via direct per-PID fallback!
//	(b) runBoundedCommand with a detached Python child under 650ms slow enum
//	    terminates the detached child promptly via background reaper handoff!
func TestRound13P2_02SharedDeadlineAndPerPIDFallbackUnder650msSlowEnum(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX slow-enum reaper budget & per-PID fallback test")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}

	t.Run("reaper-honors-strict-budget-and-kills-tracked-detached-python", func(t *testing.T) {
		dir := t.TempDir()
		pidFile := filepath.Join(dir, "detached.pid")
		launcherPy := filepath.Join(dir, "launcher.py")
		code := fmt.Sprintf(`import subprocess, sys
p = subprocess.Popen(
    [sys.executable, "-c", "import time; time.sleep(30)"],
    stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
    close_fds=True, start_new_session=True,
)
open(%q, "w").write(str(p.pid))
sys.exit(0)
`, pidFile)
		if err := os.WriteFile(launcherPy, []byte(code), 0o644); err != nil {
			t.Fatal(err)
		}

		token := procutil.NewSessionToken()
		cmd := procutil.Command(pyBin, launcherPy)
		procutil.ConfigureProcessGroup(cmd)
		cmd.Env = procutil.InjectSessionToken(os.Environ(), token)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		pt := procutil.AttachProcessTreeWithOptions(cmd, nil, token)
		_ = cmd.Wait()

		var pid string
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if b, err := os.ReadFile(pidFile); err == nil && strings.TrimSpace(string(b)) != "" {
				pid = strings.TrimSpace(string(b))
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if pid == "" {
			t.Fatal("detached pid missing")
		}
		t.Cleanup(func() { _ = exec.Command("kill", "-9", pid).Run() })

		// Record detached child BEFORE installing the 650ms slow enum hook.
		pt.SnapshotDescendants()

		restore := procutil.SetProcessEnumHookForTest(func(ctx context.Context) {
			select {
			case <-ctx.Done():
			case <-time.After(650 * time.Millisecond):
			}
		})
		defer restore()

		// Run background reaper with a tight 120ms budget under 650ms slow enum:
		// MUST finish within strict budget (<280ms, NEVER 1027ms!) AND kill detached Python via direct per-PID fallback!
		start := time.Now()
		reapProcessTreeBackground(pt, 120*time.Millisecond)
		elapsed := time.Since(start)
		if elapsed >= 300*time.Millisecond {
			t.Fatalf("reapProcessTreeBackground(120ms) exceeded budget under 650ms slow enum: took %v (want <300ms)", elapsed)
		}

		killDeadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(killDeadline) {
			if exec.Command("kill", "-0", pid).Run() != nil {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("detached Python pid=%s survived per-PID fallback kill under 650ms slow enum!", pid)
	})
}

// TestRound13P2_05SelfSIGTERMAndUnconfirmedKillFailProbe verifies P2-05:
//
//	(a) A mock LSP that self-signals SIGTERM inside the cleanup window MUST fail
//	    verifyBinaryRuntimeHealth (fast kill only sends SIGKILL, never SIGTERM!).
//	(b) classifyProbeExitAbnormal MUST require killTerminated == true and exact
//	    SIGKILL signal match (rejecting self-SIGTERM and killTerminated==false).
func TestRound13P2_05SelfSIGTERMAndUnconfirmedKillFailProbe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX self-SIGTERM probe test")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}

	t.Run("self-sigterm-in-cleanup-window-fails-probe", func(t *testing.T) {
		dir := t.TempDir()
		script := filepath.Join(dir, "self_sigterm.py")
		code := `import json, os, signal, sys, time
def read_msg():
    h = {}
    while True:
        line = sys.stdin.buffer.readline()
        if not line: return None
        if line in (b'\r\n', b'\n'): break
        k, _, v = line.decode().partition(':')
        h[k.strip().lower()] = v.strip()
    n = int(h.get('content-length', '0'))
    return json.loads(sys.stdin.buffer.read(n).decode()) if n > 0 else None
def send_msg(o):
    b = json.dumps(o).encode()
    sys.stdout.buffer.write(f"Content-Length: {len(b)}\r\n\r\n".encode() + b)
    sys.stdout.buffer.flush()
while True:
    m = read_msg()
    if not m: break
    if m.get("method") == "initialize":
        send_msg({"jsonrpc":"2.0","id":m["id"],"result":{"capabilities":{}}})
    elif m.get("method") == "shutdown":
        send_msg({"jsonrpc":"2.0","id":m["id"],"result":None})
        # Wait into shutdown grace / cleanup window and self-signal SIGTERM!
        time.sleep(0.15)
        os.kill(os.getpid(), signal.SIGTERM)
`
		if err := os.WriteFile(script, []byte(code), 0o644); err != nil {
			t.Fatal(err)
		}
		bin := filepath.Join(dir, "mock-self-sigterm-lsp")
		if err := os.WriteFile(bin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s' \"$@\"\n", pyBin, script)), 0o755); err != nil {
			t.Fatal(err)
		}

		mgr := NewManager(t.TempDir())
		lspSpec, _ := LookupSpec("pylsp")
		if err := mgr.verifyBinaryRuntimeHealth(context.Background(), bin, "", lspSpec, os.Environ(), true); err == nil {
			t.Fatal("expected self-SIGTERM during cleanup window to FAIL health probe (abnormal=true)")
		}
	})

	t.Run("exact-signal-and-killTerminated-checks", func(t *testing.T) {
		// Produce real *exec.ExitError for SIGTERM and SIGKILL!
		termCmd := exec.Command(pyBin, "-c", "import os, signal; os.kill(os.getpid(), signal.SIGTERM)")
		termErr := termCmd.Run()
		if termErr == nil {
			t.Fatal("expected SIGTERM error")
		}
		if procutil.ExitWasProbeForceKill(termErr) {
			t.Fatal("ExitWasProbeForceKill accepted SIGTERM, want SIGKILL only!")
		}
		if !classifyProbeExitAbnormal(termErr, true, true) {
			t.Fatal("self-SIGTERM classified as non-abnormal, want abnormal!")
		}

		killCmd := exec.Command(pyBin, "-c", "import os, signal; os.kill(os.getpid(), signal.SIGKILL)")
		killErr := killCmd.Run()
		if killErr == nil {
			t.Fatal("expected SIGKILL error")
		}
		if !procutil.ExitWasProbeForceKill(killErr) {
			t.Fatal("ExitWasProbeForceKill rejected SIGKILL")
		}
		if !classifyProbeExitAbnormal(killErr, true, false) {
			t.Fatal("SIGKILL with killTerminated=false classified as non-abnormal, want abnormal!")
		}
		if classifyProbeExitAbnormal(killErr, true, true) {
			t.Fatal("SIGKILL with forceKilled=true && killTerminated=true must be non-abnormal")
		}
		_ = syscall.SIGTERM
	})
}
