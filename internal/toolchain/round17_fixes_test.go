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

// TestRound17P2_BLSPShutdownSlowEnum205msReapsHelper verifies P2-B (LSP):
// When process-table enumeration takes 205ms (exceeding the old hardcoded 120ms
// cap!) on a no-kqueue host, probeLSPInitializeHealth shares probeCtx's budget
// between shutdown ack and exit so a clean-env same-PGID helper spawned inside
// the shutdown handler is STILL 100% captured and reaped!
func TestRound17P2_BLSPShutdownSlowEnum205msReapsHelper(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX no-kqueue slow-enum LSP shutdown helper test")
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

	restoreTracker := procutil.SetDisableProcTrackerForTest(true)
	defer restoreTracker()

	restoreEnum := procutil.SetProcTableEnumHookForTest(func(ctx context.Context) error {
		timer := time.NewTimer(205 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-timer.C:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	defer restoreEnum()

	dir := t.TempDir()
	helperPIDFile := filepath.Join(dir, "slow_enum_lsp_helper.pid")
	script := filepath.Join(dir, "slow_enum_lsp.py")
	code := fmt.Sprintf(`import json, subprocess, sys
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
        helper = subprocess.Popen(
            [%q, "2.5"],
            env={},
            stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
            close_fds=True, start_new_session=False,
        )
        open(%q, "w").write(str(helper.pid))
        send_msg({"jsonrpc":"2.0","id":m["id"],"result":None})
    elif m.get("method") == "exit":
        break
`, sleepBin, helperPIDFile)
	if err := os.WriteFile(script, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "mock-slow-enum-lsp")
	if err := os.WriteFile(bin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s' \"$@\"\n", pyBin, script)), 0o755); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(t.TempDir())
	lspSpec, _ := LookupSpec("pylsp")
	if err := mgr.verifyBinaryRuntimeHealth(context.Background(), bin, "", lspSpec, os.Environ(), true); err != nil {
		t.Fatalf("verifyBinaryRuntimeHealth failed with 205ms enum: %v", err)
	}

	b, rErr := os.ReadFile(helperPIDFile)
	if rErr != nil {
		t.Fatalf("shutdown helper pid file missing: %v", rErr)
	}
	helperPID := strings.TrimSpace(string(b))
	t.Cleanup(func() { _ = exec.Command("kill", "-9", helperPID).Run() })

	deadline := time.Now().Add(400 * time.Millisecond)
	for time.Now().Before(deadline) {
		if exec.Command("kill", "-0", helperPID).Run() != nil {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("no-kqueue + 205ms enum: clean-env same-PGID helper pid=%s survived verifyBinaryRuntimeHealth!", helperPID)
}

// TestRound17P2_BDAPImmediateExitOnDisconnectReapsHelper verifies P2-B (DAP):
// When a mock DAP adapter spawns a clean-env same-PGID helper inside its
// `disconnect` handler, writes the `disconnect` response, and IMMEDIATELY calls
// exit(0) on a no-kqueue host, WaitExitedNoReap + pre-reap same-PGID capture
// MUST record and reap the helper 100% of the time (12/12)!
func TestRound17P2_BDAPImmediateExitOnDisconnectReapsHelper(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX no-kqueue DAP disconnect immediate-exit helper test")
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

	restoreTracker := procutil.SetDisableProcTrackerForTest(true)
	defer restoreTracker()

	dir := t.TempDir()
	helperPIDFile := filepath.Join(dir, "dap_disconnect_helper.pid")
	script := filepath.Join(dir, "mock_dap_disconnect.py")
	code := fmt.Sprintf(`import json, subprocess, sys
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
    cmd = m.get("command")
    if cmd == "initialize":
        send_msg({
            "seq": 1,
            "type": "response",
            "request_seq": m["seq"],
            "success": True,
            "command": "initialize",
            "body": {"supportsConfigurationDoneRequest": True},
        })
    elif cmd == "disconnect":
        helper = subprocess.Popen(
            [%q, "2.5"],
            env={},
            stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
            close_fds=True, start_new_session=False,
        )
        open(%q, "w").write(str(helper.pid))
        send_msg({
            "seq": 2,
            "type": "response",
            "request_seq": m["seq"],
            "success": True,
            "command": "disconnect",
        })
        sys.exit(0)
`, sleepBin, helperPIDFile)
	if err := os.WriteFile(script, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "mock-dap-immediate-exit")
	if err := os.WriteFile(bin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s' \"$@\"\n", pyBin, script)), 0o755); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(t.TempDir())
	dapSpec, _ := LookupSpec("debugpy")
	dapSpec.LaunchArgs = nil
	if err := mgr.verifyBinaryRuntimeHealth(context.Background(), bin, "", dapSpec, os.Environ(), true); err != nil {
		t.Fatalf("verifyBinaryRuntimeHealth DAP failed: %v", err)
	}

	b, rErr := os.ReadFile(helperPIDFile)
	if rErr != nil {
		t.Fatalf("DAP disconnect helper pid file missing: %v", rErr)
	}
	helperPID := strings.TrimSpace(string(b))
	t.Cleanup(func() { _ = exec.Command("kill", "-9", helperPID).Run() })

	deadline := time.Now().Add(400 * time.Millisecond)
	for time.Now().Before(deadline) {
		if exec.Command("kill", "-0", helperPID).Run() != nil {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("no-kqueue DAP immediate exit: clean-env same-PGID helper pid=%s survived verifyBinaryRuntimeHealth!", helperPID)
}
