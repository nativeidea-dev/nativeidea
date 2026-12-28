package toolchain

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

// TestEighteenDisconnect verifies P2-2:
//   - post-ack-error: when the final pre-reap / post-ack process-tree snapshot
//     fails persistently with EIO after DAP disconnect, verifyBinaryRuntimeHealth
//     MUST NOT swallow the error and return nil while the auxiliary 850ms helper
//     escapes unreaped — it MUST propagate the error and fail the probe!
//   - post-ack-transient-retry: when the first post-ack/pre-reap snapshot fails
//     transiently with EIO and the retry succeeds within probe budget, the probe
//     succeeds AND the clean-env same-PGID helper IS captured and reaped!
func TestEighteenDisconnect(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX no-kqueue DAP disconnect post-ack snapshot test")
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

	writeMockDAP := func(t *testing.T, dir, helperPIDFile, disconnectSeenFile string) string {
		t.Helper()
		script := filepath.Join(dir, "mock_dap_r18.py")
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
            [%q, "0.85"],
            env={},
            stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
            close_fds=True, start_new_session=False,
        )
        open(%q, "w").write(str(helper.pid))
        open(%q, "w").write("1")
        send_msg({
            "seq": 2,
            "type": "response",
            "request_seq": m["seq"],
            "success": True,
            "command": "disconnect",
        })
        sys.exit(0)
`, sleepBin, helperPIDFile, disconnectSeenFile)
		if err := os.WriteFile(script, []byte(code), 0o644); err != nil {
			t.Fatal(err)
		}
		bin := filepath.Join(dir, "mock-dap-r18")
		if err := os.WriteFile(bin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s' \"$@\"\n", pyBin, script)), 0o755); err != nil {
			t.Fatal(err)
		}
		return bin
	}

	t.Run("post-ack-error", func(t *testing.T) {
		restoreTracker := procutil.SetDisableProcTrackerForTest(true)
		defer restoreTracker()

		dir := t.TempDir()
		helperPIDFile := filepath.Join(dir, "helper_eio.pid")
		disconnectSeenFile := filepath.Join(dir, "disconnect.seen")
		bin := writeMockDAP(t, dir, helperPIDFile, disconnectSeenFile)

		// Inject persistent EIO on EVERY snapshot after disconnect handler starts!
		restoreEnum := procutil.SetProcTableEnumHookForTest(func(ctx context.Context) error {
			if _, err := os.Stat(disconnectSeenFile); err == nil {
				return syscall.EIO
			}
			return nil
		})
		defer restoreEnum()

		mgr := NewManager(t.TempDir())
		dapSpec, _ := LookupSpec("debugpy")
		dapSpec.LaunchArgs = nil

		probeErr := mgr.verifyBinaryRuntimeHealth(context.Background(), bin, "", dapSpec, os.Environ(), true)
		if b, rErr := os.ReadFile(helperPIDFile); rErr == nil {
			helperPID := strings.TrimSpace(string(b))
			t.Cleanup(func() { _ = exec.Command("kill", "-9", helperPID).Run() })
		}
		if probeErr == nil {
			t.Fatal("P2-2 violated: verifyBinaryRuntimeHealth swallowed persistent post-ack EIO and returned nil!")
		}
	})

	t.Run("post-ack-transient-retry", func(t *testing.T) {
		restoreTracker := procutil.SetDisableProcTrackerForTest(true)
		defer restoreTracker()

		dir := t.TempDir()
		helperPIDFile := filepath.Join(dir, "helper_retry.pid")
		disconnectSeenFile := filepath.Join(dir, "disconnect_retry.seen")
		bin := writeMockDAP(t, dir, helperPIDFile, disconnectSeenFile)

		// Fail the FIRST post-disconnect snapshot transiently with EIO, then succeed on retry!
		var postFailCount atomic.Int32
		restoreEnum := procutil.SetProcTableEnumHookForTest(func(ctx context.Context) error {
			if _, err := os.Stat(disconnectSeenFile); err == nil {
				if postFailCount.Add(1) == 1 {
					return syscall.EIO
				}
			}
			return nil
		})
		defer restoreEnum()

		mgr := NewManager(t.TempDir())
		dapSpec, _ := LookupSpec("debugpy")
		dapSpec.LaunchArgs = nil

		if err := mgr.verifyBinaryRuntimeHealth(context.Background(), bin, "", dapSpec, os.Environ(), true); err != nil {
			t.Fatalf("P2-2 transient retry: verifyBinaryRuntimeHealth failed: %v", err)
		}

		b, rErr := os.ReadFile(helperPIDFile)
		if rErr != nil {
			t.Fatalf("helper pid file missing: %v", rErr)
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
		t.Fatalf("P2-2 transient retry: clean-env helper pid=%s survived verifyBinaryRuntimeHealth!", helperPID)
	})
}
