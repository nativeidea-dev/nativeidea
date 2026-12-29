package workbench

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/procutil"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
)

// TestAutoSyncRound14P1_1DualManagerNoKqueueJavaDebugHeldOnStopAndRevoke verifies P1-1:
// With macOS kqueue tracker explicitly disabled (exercising the Linux/no-kqueue
// path), on BOTH Stop and Revoke:
//   - JDT.LS starts cleanly and holds java-debug 0.52.0 (`held=true`), then
//     spawns a detached setsid+close_fds grandchild that closes stdio and execs
//     /bin/sleep!
//   - During Stop / Revoke teardown, the shared java-debug v1 ref MUST stay
//     held (`held=true`) until /bin/sleep is confirmed dead — Manager B MUST NOT
//     upgrade active java-debug to 0.53.0 while /bin/sleep is still alive!
//   - Once teardown terminates /bin/sleep and releases the shared ref, Manager B
//     cleanly upgrades java-debug to 0.53.0.
func TestAutoSyncRound14P1_1DualManagerNoKqueueJavaDebugHeldOnStopAndRevoke(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix no-kqueue dual-Manager java-debug Stop/Revoke test")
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

	makeVSIX := func(ver string) ([]byte, string) {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		fw, _ := zw.Create("extension/server/com.microsoft.java.debug.plugin-" + ver + ".jar")
		_, _ = fw.Write([]byte("PK\x03\x04fake-jar-" + ver))
		_ = zw.Close()
		sum := sha256.Sum256(buf.Bytes())
		return buf.Bytes(), hex.EncodeToString(sum[:])
	}
	vsixV1, shaV1 := makeVSIX("0.52.0")
	vsixV2, shaV2 := makeVSIX("0.53.0")

	for _, mode := range []string{"stop", "revoke"} {
		t.Run(mode, func(t *testing.T) {
			var mu sync.Mutex
			servedVer, servedVSIX, servedSHA := "0.52.0", vsixV1, shaV1
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				b := servedVSIX
				mu.Unlock()
				_, _ = w.Write(b)
			}))
			defer srv.Close()

			prov := round5FuncProvider(func(_ context.Context, spec toolchain.ToolSpec) (toolchain.ReleaseInfo, error) {
				if spec.ID != "java-debug" {
					return toolchain.ReleaseInfo{}, toolchain.ErrNoReleaseProvider
				}
				mu.Lock()
				v, s := servedVer, servedSHA
				mu.Unlock()
				return toolchain.ReleaseInfo{
					Version: v,
					Asset:   &toolchain.ReleaseAsset{Version: v, URL: srv.URL + "/java-debug-" + v + ".vsix", Format: toolchain.ArchiveVSIX, SHA256: s},
				}, nil
			})

			sharedToolsDir := t.TempDir()
			mgrA := toolchain.NewManager(sharedToolsDir, toolchain.WithHTTPClient(srv.Client()), toolchain.WithAllowedDownloadHosts(srv.URL), toolchain.WithReleaseProvider(prov), toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))
			mgrB := toolchain.NewManager(sharedToolsDir, toolchain.WithHTTPClient(srv.Client()), toolchain.WithAllowedDownloadHosts(srv.URL), toolchain.WithReleaseProvider(prov), toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))

			if r := mgrA.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug"}); r.Action != toolchain.SyncInstalled {
				t.Fatalf("install java-debug v1 = %+v", r)
			}

			dir := t.TempDir()
			sleepPIDFile := filepath.Join(dir, "sleep.pid")

			// Detached grandchild writes its PID, briefly pauses so Session's
			// post-handshake SnapshotDescendants records its (pid, startTime),
			// then closes stdio and execs /bin/sleep!
			grandchildCode := fmt.Sprintf(`import os, sys, time
open(%q, "w").write(str(os.getpid()))
time.sleep(0.08)
for fd in (0, 1, 2):
    try: os.close(fd)
    except OSError: pass
os.execv(%q, [%q, "2.3"])
`, sleepPIDFile, sleepBin, sleepBin)
			grandchildScript := filepath.Join(dir, "grandchild.py")
			if err := os.WriteFile(grandchildScript, []byte(grandchildCode), 0o644); err != nil {
				t.Fatal(err)
			}

			// Main mock JDT.LS responds to initialize, spawns the detached setsid
			// grandchild, and stays alive until stdin EOF (Stop/Revoke).
			serverCode := fmt.Sprintf(`import json, subprocess, sys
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
        subprocess.Popen(
            [sys.executable, %q],
            stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
            close_fds=True, start_new_session=True,
        )
        send_msg({"jsonrpc":"2.0","id":m["id"],"result":{"capabilities":{}}})
    elif m.get("method") == "shutdown":
        send_msg({"jsonrpc":"2.0","id":m["id"],"result":None})
    elif m.get("method") == "exit":
        break
`, grandchildScript)
			serverScript := filepath.Join(dir, "jdtls_server.py")
			if err := os.WriteFile(serverScript, []byte(serverCode), 0o644); err != nil {
				t.Fatal(err)
			}
			launcherBin := filepath.Join(dir, "jdtls.sh")
			if err := os.WriteFile(launcherBin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s'\n", pyBin, serverScript)), 0o755); err != nil {
				t.Fatal(err)
			}

			var trusted atomic.Bool
			trusted.Store(true)
			var aliveAtRelease atomic.Bool
			var refReleased atomic.Bool
			var sleepPIDMu sync.Mutex
			var sleepPID string
			getSleepPID := func() string {
				sleepPIDMu.Lock()
				defer sleepPIDMu.Unlock()
				if sleepPID != "" {
					return sleepPID
				}
				if b, err := os.ReadFile(sleepPIDFile); err == nil {
					sleepPID = strings.TrimSpace(string(b))
				}
				return sleepPID
			}

			sess := lsp.NewSession(lsp.SessionOptions{
				Root:       dir,
				Spec:       lsp.ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}},
				Executable: launcherBin,
				Trusted:    func() bool { return trusted.Load() },
				AcquireResources: func() func() {
					releaseRef := mgrA.AcquireVersion("java-debug", "0.52.0")
					return func() {
						if p := getSleepPID(); p != "" && exec.Command("kill", "-0", p).Run() == nil {
							aliveAtRelease.Store(true)
						}
						releaseRef()
						refReleased.Store(true)
					}
				},
			})

			client, err := sess.EnsureStarted(context.Background())
			if err != nil || client == nil {
				t.Fatalf("%s: EnsureStarted failed: client=%v err=%v", mode, client, err)
			}

			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				if getSleepPID() != "" {
					break
				}
				time.Sleep(15 * time.Millisecond)
			}
			pid := getSleepPID()
			if pid == "" {
				t.Fatal("detached /bin/sleep grandchild PID missing")
			}
			t.Cleanup(func() { _ = exec.Command("kill", "-9", pid).Run() })

			// Wait for grandchild to close stdio & exec /bin/sleep 2.3!
			time.Sleep(150 * time.Millisecond)
			if exec.Command("kill", "-0", pid).Run() != nil {
				t.Fatalf("%s: expected /bin/sleep grandchild pid=%s to be alive before %s", mode, pid, mode)
			}

			// Stage java-debug 0.53.0 via Manager B while JDT.LS holds 0.52.0.
			mu.Lock()
			servedVer, servedVSIX, servedSHA = "0.53.0", vsixV2, shaV2
			mu.Unlock()
			syncRes := mgrB.SyncTool(context.Background(), toolchain.SyncToolRequest{
				ToolID:     "java-debug",
				ForceCheck: true,
			})
			if syncRes.Action != toolchain.SyncStaged {
				t.Fatalf("%s: expected Manager B SyncTool while JDT.LS active to stage 0.53.0, got %+v", mode, syncRes)
			}
			if !mgrA.IsAnyVersionInUse("java-debug") {
				t.Fatalf("%s: expected java-debug shared ref held=true before %s", mode, mode)
			}
			if _, actErr := mgrB.ActivatePending("java-debug"); !errors.Is(actErr, toolchain.ErrToolInUse) {
				t.Fatalf("%s: Manager B ActivatePending while /bin/sleep alive = %v, want ErrToolInUse", mode, actErr)
			}

			// Continuously race Manager B ActivatePending during Stop/Revoke teardown:
			// it MUST NEVER upgrade active to 0.53.0 while /bin/sleep pid is still alive!
			var earlyUpgrade atomic.Bool
			raceStop := make(chan struct{})
			raceDone := make(chan struct{})
			go func() {
				defer close(raceDone)
				for {
					select {
					case <-raceStop:
						return
					default:
						if st, err := mgrB.ActivatePending("java-debug"); err == nil && st.ActiveVersion == "0.53.0" {
							if exec.Command("kill", "-0", pid).Run() == nil {
								earlyUpgrade.Store(true)
							}
							return
						}
						time.Sleep(10 * time.Millisecond)
					}
				}
			}()

			var done <-chan struct{}
			if mode == "revoke" {
				trusted.Store(false)
				done = sess.RevokeTrustAsync()
			} else {
				done = sess.StopAsync(context.Background())
			}
			select {
			case <-done:
			case <-time.After(6 * time.Second):
				close(raceStop)
				<-raceDone
				t.Fatalf("%s did not complete within 6s", mode)
			}
			close(raceStop)
			<-raceDone

			if earlyUpgrade.Load() {
				t.Fatalf("%s (no-kqueue): Manager B upgraded java-debug to 0.53.0 while /bin/sleep pid=%s was still alive!", mode, pid)
			}
			if aliveAtRelease.Load() {
				t.Fatalf("%s (no-kqueue): shared java-debug ref released while /bin/sleep pid=%s was still alive!", mode, pid)
			}
			if !refReleased.Load() {
				t.Fatalf("%s (no-kqueue): shared ref never released after teardown", mode)
			}
			if exec.Command("kill", "-0", pid).Run() == nil {
				t.Fatalf("%s (no-kqueue): /bin/sleep pid=%s survived teardown!", mode, pid)
			}

			// After teardown completes and /bin/sleep is dead, Manager B cleanly promotes 0.53.0.
			st, stErr := mgrB.State("java-debug")
			if stErr != nil {
				t.Fatalf("mgrB.State: %v", stErr)
			}
			if st.ActiveVersion != "0.53.0" {
				promoted, actErr := mgrB.ActivatePending("java-debug")
				if actErr != nil || promoted.ActiveVersion != "0.53.0" {
					t.Fatalf("%s: Manager B ActivatePending after teardown = %+v err=%v, want active=0.53.0", mode, promoted, actErr)
				}
			}
		})
	}
}
