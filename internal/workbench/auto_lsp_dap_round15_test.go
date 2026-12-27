package workbench

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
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

// TestFifteenGatedJava verifies P1-A end-to-end on no-kqueue dual-Manager Stop
// and Revoke:
//   - JDT.LS launcher spawns a detached setsid+close_fds child that reads
//     initialize, closes stdio, and execs /bin/sleep while an in-flight
//     pre-handshake SnapshotDescendants is gated in slow env scanning!
//   - Even when StopAsync / RevokeTrustAsync fires while that snapshot is
//     still in-flight in env scanning, parent-child links are ALREADY published
//     before slow env scan AND cleanup waits for snapDone + inFlightSnapshots==0!
//   - Shared java-debug 0.52.0 ref stays held (`held=true`) and Manager B MUST
//     NEVER upgrade active java-debug to 0.53.0 while /bin/sleep is alive!
func TestFifteenGatedJava(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix no-kqueue gated dual-Manager java-debug Stop/Revoke test")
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
			initSeenFile := filepath.Join(dir, "init-seen")
			goExecFile := filepath.Join(dir, "go-exec")

			// Detached setsid child reads initialize, signals initSeenFile, waits
			// for goExecFile (so pre-handshake SnapshotDescendants enters its slow
			// env scan right after reading the table!), then closes stdio & execs /bin/sleep!
			childCode := fmt.Sprintf(`import json, os, sys, time
open(%q, "w").write(str(os.getpid()))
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
m = read_msg()
if m and m.get("method") == "initialize":
    open(%q, "w").write("1")
    deadline = time.time() + 10.0
    while not os.path.exists(%q) and time.time() < deadline:
        time.sleep(0.01)
    for fd in (0, 1, 2):
        try: os.close(fd)
        except OSError: pass
    os.execv(%q, [%q, "2.3"])
`, sleepPIDFile, initSeenFile, goExecFile, sleepBin, sleepBin)
			childScript := filepath.Join(dir, "child.py")
			if err := os.WriteFile(childScript, []byte(childCode), 0o644); err != nil {
				t.Fatal(err)
			}
			launcherPy := filepath.Join(dir, "launcher.py")
			launcherCode := fmt.Sprintf(`import subprocess, sys, time
subprocess.Popen(
    [sys.executable, %q],
    stdin=sys.stdin, stdout=sys.stdout, stderr=sys.stderr,
    close_fds=True, start_new_session=True,
)
# Keep launcher alive briefly so pre-handshake snapshot sees parent-child link
# in the process table right before entering slow env scan!
time.sleep(0.25)
sys.exit(0)
`, childScript)
			if err := os.WriteFile(launcherPy, []byte(launcherCode), 0o644); err != nil {
				t.Fatal(err)
			}
			launcherBin := filepath.Join(dir, "jdtls.sh")
			if err := os.WriteFile(launcherBin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s'\n", pyBin, launcherPy)), 0o755); err != nil {
				t.Fatal(err)
			}

			// Gate the FIRST SnapshotDescendants env scan (after table read!) so
			// it stays in-flight when Stop/Revoke starts!
			envEntered := make(chan struct{})
			releaseEnv := make(chan struct{})
			var envCalls atomic.Int32
			var envOnce sync.Once
			restoreEnv := procutil.SetEnvEnumHookForTest(func(ctx context.Context) error {
				if envCalls.Add(1) == 1 {
					envOnce.Do(func() { close(envEntered) })
					<-releaseEnv
				}
				return nil
			})
			defer restoreEnv()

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

			startDone := make(chan error, 1)
			go func() {
				_, err := sess.EnsureStarted(context.Background())
				startDone <- err
			}()

			// Wait for child to receive initialize AND pre-handshake snapshot to enter slow env scan.
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				if _, err := os.Stat(initSeenFile); err == nil && getSleepPID() != "" {
					break
				}
				time.Sleep(15 * time.Millisecond)
			}
			pid := getSleepPID()
			if pid == "" {
				close(releaseEnv)
				t.Fatal("child PID missing")
			}
			t.Cleanup(func() { _ = exec.Command("kill", "-9", pid).Run() })

			select {
			case <-envEntered:
			case <-time.After(3 * time.Second):
				close(releaseEnv)
				t.Fatal("pre-handshake snapshot never entered slow env scan")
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
				close(releaseEnv)
				t.Fatalf("%s: expected Manager B SyncTool to stage 0.53.0, got %+v", mode, syncRes)
			}

			// Let detached child close stdio & exec /bin/sleep 2.3 while snapshot is STILL gated in slow env scan!
			if err := os.WriteFile(goExecFile, []byte("go"), 0o600); err != nil {
				close(releaseEnv)
				t.Fatal(err)
			}
			time.Sleep(120 * time.Millisecond)

			if !mgrA.IsAnyVersionInUse("java-debug") {
				close(releaseEnv)
				t.Fatalf("%s: expected held=true before %s", mode, mode)
			}

			// Continuously race Manager B ActivatePending during teardown!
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

			// Trigger Stop or Revoke while the pre-handshake snapshot is STILL paused in slow env scan!
			var done <-chan struct{}
			if mode == "revoke" {
				trusted.Store(false)
				done = sess.RevokeTrustAsync()
			} else {
				done = sess.StopAsync(context.Background())
			}

			// Hold the env scan gate briefly (80ms) during teardown, then release it.
			time.Sleep(80 * time.Millisecond)
			close(releaseEnv)

			select {
			case <-done:
			case <-time.After(6 * time.Second):
				close(raceStop)
				<-raceDone
				t.Fatalf("%s did not complete within 6s", mode)
			}
			<-startDone
			close(raceStop)
			<-raceDone

			if earlyUpgrade.Load() {
				t.Fatalf("%s (no-kqueue): Manager B upgraded java-debug to 0.53.0 while /bin/sleep pid=%s was alive!", mode, pid)
			}
			if aliveAtRelease.Load() {
				t.Fatalf("%s (no-kqueue): shared ref released while /bin/sleep pid=%s was alive!", mode, pid)
			}
			if !refReleased.Load() {
				t.Fatalf("%s (no-kqueue): shared ref never released after teardown", mode)
			}
			if exec.Command("kill", "-0", pid).Run() == nil {
				t.Fatalf("%s (no-kqueue): /bin/sleep pid=%s survived teardown!", mode, pid)
			}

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
