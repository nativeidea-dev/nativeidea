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

// TestSixteenDetachedPipeHandoff verifies P1-3:
//  1. Exact no-kqueue P1-3 scenario: launcher sleeps 450ms -> forks detached
//     Python (closing extra FDs, inheriting stdin/stdout) -> launcher exits ->
//     child reads initialize (holding java-debug 0.52.0), closes stdio after 6ms,
//     and execs /bin/sleep 1.55. Even when table enumeration misses the 6ms
//     window, kernel poll on cmd.Wait() detects the live pipe handoff and fails
//     closed (ProcessUnknown) so BEFORE and AFTER Stop/Revoke, held=true and
//     Manager B MUST NOT upgrade java-debug to 0.53.0 while /bin/sleep is alive!
//  2. Control (normal single-process server): POLLHUP is immediately set when
//     cmd.Wait() returns -> detachedPipeHandoff=false -> held=false promptly!
//  3. Control (macOS kqueue enabled): kqueue tracks the detached child across
//     exec(/bin/sleep), kills/waits for it, and releases ref once /bin/sleep exits!
func TestSixteenDetachedPipeHandoff(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix POSIX kernel poll detached pipe handoff test")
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

	setupDualManagers := func(t *testing.T) (*toolchain.Manager, *toolchain.Manager, func()) {
		t.Helper()
		var mu sync.Mutex
		servedVer, servedVSIX, servedSHA := "0.52.0", vsixV1, shaV1
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			b := servedVSIX
			mu.Unlock()
			_, _ = w.Write(b)
		}))
		t.Cleanup(srv.Close)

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

		sharedDir := t.TempDir()
		mgrA := toolchain.NewManager(sharedDir, toolchain.WithHTTPClient(srv.Client()), toolchain.WithAllowedDownloadHosts(srv.URL), toolchain.WithReleaseProvider(prov), toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))
		mgrB := toolchain.NewManager(sharedDir, toolchain.WithHTTPClient(srv.Client()), toolchain.WithAllowedDownloadHosts(srv.URL), toolchain.WithReleaseProvider(prov), toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))

		if r := mgrA.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug"}); r.Action != toolchain.SyncInstalled {
			t.Fatalf("install java-debug v1 = %+v", r)
		}
		publishV2 := func() {
			mu.Lock()
			servedVer, servedVSIX, servedSHA = "0.53.0", vsixV2, shaV2
			mu.Unlock()
		}
		return mgrA, mgrB, publishV2
	}

	writeDetached450msLauncher := func(t *testing.T, dir, childPIDFile, initSeenFile string) string {
		t.Helper()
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
    time.sleep(0.006)
    for fd in (0, 1, 2):
        try: os.close(fd)
        except OSError: pass
    # Scrub environment (including NATIVEIDEA_TOOL_SESSION_ID) so /bin/sleep is
    # truly opaque on BOTH Linux (/proc/<pid>/environ) and macOS (SIP)!
    os.execve(%q, [%q, "1.55"], {})
`, childPIDFile, initSeenFile, sleepBin, sleepBin)
		childScript := filepath.Join(dir, "detached_child.py")
		if err := os.WriteFile(childScript, []byte(childCode), 0o644); err != nil {
			t.Fatal(err)
		}
		launcherPy := filepath.Join(dir, "launcher_450ms.py")
		launcherCode := fmt.Sprintf(`import subprocess, sys, time
time.sleep(0.45)
subprocess.Popen(
    [sys.executable, %q],
    stdin=sys.stdin, stdout=sys.stdout, stderr=sys.stderr,
    close_fds=True, start_new_session=True,
)
sys.exit(0)
`, childScript)
		if err := os.WriteFile(launcherPy, []byte(launcherCode), 0o644); err != nil {
			t.Fatal(err)
		}
		launcherBin := filepath.Join(dir, "jdtls_450ms.sh")
		if err := os.WriteFile(launcherBin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s'\n", pyBin, launcherPy)), 0o755); err != nil {
			t.Fatal(err)
		}
		return launcherBin
	}

	// Subtest 1: Exact P1-3 no-kqueue 450ms launcher + 6ms stdio close + exec /bin/sleep 1.55!
	// Gate proc-table scans until after exec(/bin/sleep) completes so polling is
	// guaranteed to miss the 6ms window, deterministically proving kernel
	// PipeHasLiveWriter + ProcessUnknown fail-closed protection holds java-debug
	// BEFORE and AFTER Stop/Revoke!
	for _, mode := range []string{"stop", "revoke"} {
		t.Run("no-kqueue-6ms-window-"+mode, func(t *testing.T) {
			restoreTracker := procutil.SetDisableProcTrackerForTest(true)
			defer restoreTracker()

			execDone := make(chan struct{})
			var execDoneOnce sync.Once
			releaseEnum := func() { execDoneOnce.Do(func() { close(execDone) }) }
			t.Cleanup(releaseEnum)

			restoreEnum := procutil.SetProcTableEnumHookForTest(func(ctx context.Context) error {
				select {
				case <-execDone:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			})
			defer restoreEnum()

			mgrA, mgrB, publishV2 := setupDualManagers(t)
			dir := t.TempDir()
			childPIDFile := filepath.Join(dir, "child.pid")
			initSeenFile := filepath.Join(dir, "init-seen")
			launcherBin := writeDetached450msLauncher(t, dir, childPIDFile, initSeenFile)

			var trusted atomic.Bool
			trusted.Store(true)
			var refReleased atomic.Bool
			var releaseRefFn func()
			var releaseOnce sync.Once
			sess := lsp.NewSession(lsp.SessionOptions{
				Root:       dir,
				Spec:       lsp.ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}},
				Executable: launcherBin,
				Trusted:    func() bool { return trusted.Load() },
				AcquireResources: func() func() {
					rel := mgrA.AcquireVersion("java-debug", "0.52.0")
					releaseRefFn = func() { releaseOnce.Do(rel) }
					return func() {
						refReleased.Store(true)
						releaseRefFn()
					}
				},
			})
			t.Cleanup(func() {
				sess.ReleaseUnverifiableHandoff()
				if releaseRefFn != nil {
					releaseRefFn()
				}
			})

			go func() {
				_, _ = sess.EnsureStarted(context.Background())
			}()

			// Wait for the detached child to read initialize (after 450ms),
			// then wait 40ms so it finishes its 6ms close + exec(/bin/sleep 1.55)
			// BEFORE releasing proc-table scans!
			deadline := time.Now().Add(5 * time.Second)
			var childPID string
			for time.Now().Before(deadline) {
				if _, err := os.Stat(initSeenFile); err == nil {
					if b, rErr := os.ReadFile(childPIDFile); rErr == nil && strings.TrimSpace(string(b)) != "" {
						childPID = strings.TrimSpace(string(b))
						break
					}
				}
				time.Sleep(15 * time.Millisecond)
			}
			if childPID == "" {
				t.Fatal("detached child never read initialize")
			}
			t.Cleanup(func() { _ = exec.Command("kill", "-9", childPID).Run() })

			// Stage v2 via Manager B while child is alive!
			publishV2()
			syncRes := mgrB.SyncTool(context.Background(), toolchain.SyncToolRequest{
				ToolID:     "java-debug",
				ForceCheck: true,
			})
			if syncRes.Action != toolchain.SyncStaged {
				t.Fatalf("%s: expected Manager B SyncTool to stage 0.53.0 while held, got %+v", mode, syncRes)
			}

			// Wait 60ms so 6ms close + exec(/bin/sleep 1.55) has definitely completed,
			// then release proc-table scans (which now see ONLY opaque /bin/sleep)!
			time.Sleep(60 * time.Millisecond)
			releaseEnum()
			time.Sleep(80 * time.Millisecond)

			if exec.Command("kill", "-0", childPID).Run() != nil {
				t.Fatalf("%s: expected /bin/sleep pid=%s still alive before %s", mode, childPID, mode)
			}
			if !mgrA.IsAnyVersionInUse("java-debug") {
				t.Fatalf("%s: BEFORE %s, held=false while /bin/sleep pid=%s is still alive!", mode, mode, childPID)
			}
			if _, actErr := mgrB.ActivatePending("java-debug"); !errors.Is(actErr, toolchain.ErrToolInUse) {
				t.Fatalf("%s: BEFORE %s, Manager B ActivatePending = %v, want ErrToolInUse", mode, mode, actErr)
			}

			// Now invoke explicit Stop / Revoke while /bin/sleep is STILL alive!
			if mode == "revoke" {
				trusted.Store(false)
				_ = sess.RevokeTrustAsync()
			} else {
				_ = sess.StopAsync(context.Background())
			}
			time.Sleep(120 * time.Millisecond)

			if exec.Command("kill", "-0", childPID).Run() != nil {
				t.Fatalf("%s: expected uncaptured /bin/sleep pid=%s still alive during check", mode, childPID)
			}
			if !mgrA.IsAnyVersionInUse("java-debug") {
				t.Fatalf("%s: AFTER %s, held=false while /bin/sleep pid=%s is still alive!", mode, mode, childPID)
			}
			if _, actErr := mgrB.ActivatePending("java-debug"); !errors.Is(actErr, toolchain.ErrToolInUse) {
				t.Fatalf("%s: AFTER %s, Manager B ActivatePending = %v while /bin/sleep alive, want ErrToolInUse", mode, mode, actErr)
			}
			if st, err := mgrB.State("java-debug"); err != nil || st.ActiveVersion != "0.52.0" {
				t.Fatalf("%s: AFTER %s, disk ActiveVersion=%q (err=%v) while /bin/sleep alive, want 0.52.0", mode, mode, st.ActiveVersion, err)
			}
			if refReleased.Load() {
				t.Fatalf("%s: shared ref was released prematurely despite kernel-detected detached pipe handoff!", mode)
			}
		})
	}

	// Subtest 2: Control — normal single-process server exits -> POLLHUP set -> held=false promptly!
	t.Run("control-single-process-server-releases-promptly", func(t *testing.T) {
		restoreTracker := procutil.SetDisableProcTrackerForTest(true)
		defer restoreTracker()

		mgrA, mgrB, publishV2 := setupDualManagers(t)
		dir := t.TempDir()
		script := filepath.Join(dir, "single_proc_lsp.py")
		code := `import json, sys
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
    elif m.get("method") == "exit":
        break
`
		if err := os.WriteFile(script, []byte(code), 0o644); err != nil {
			t.Fatal(err)
		}
		bin := filepath.Join(dir, "single_lsp.sh")
		if err := os.WriteFile(bin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s'\n", pyBin, script)), 0o755); err != nil {
			t.Fatal(err)
		}

		sess := lsp.NewSession(lsp.SessionOptions{
			Root:       dir,
			Spec:       lsp.ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}},
			Executable: bin,
			Trusted:    func() bool { return true },
			AcquireResources: func() func() {
				return mgrA.AcquireVersion("java-debug", "0.52.0")
			},
		})
		if _, err := sess.EnsureStarted(context.Background()); err != nil {
			t.Fatalf("EnsureStarted: %v", err)
		}

		publishV2()
		if r := mgrB.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug", ForceCheck: true}); r.Action != toolchain.SyncStaged {
			t.Fatalf("stage v2 = %+v", r)
		}

		stopCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		sess.Stop(stopCtx)

		if mgrA.IsAnyVersionInUse("java-debug") {
			t.Fatal("normal single-process server left java-debug ref held after Stop!")
		}
		promoted, err := mgrB.ActivatePending("java-debug")
		if err != nil || promoted.ActiveVersion != "0.53.0" {
			t.Fatalf("Manager B ActivatePending after normal single-process Stop = %+v err=%v, want 0.53.0", promoted, err)
		}
	})

	// Subtest 3: Control — macOS kqueue enabled tracks detached 450ms+6ms child & releases cleanly!
	if runtime.GOOS == "darwin" {
		t.Run("control-darwin-kqueue-tracks-and-releases-after-exit", func(t *testing.T) {
			mgrA, mgrB, publishV2 := setupDualManagers(t)
			dir := t.TempDir()
			childPIDFile := filepath.Join(dir, "child_kq.pid")
			initSeenFile := filepath.Join(dir, "init_kq")
			launcherBin := writeDetached450msLauncher(t, dir, childPIDFile, initSeenFile)

			sess := lsp.NewSession(lsp.SessionOptions{
				Root:       dir,
				Spec:       lsp.ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}},
				Executable: launcherBin,
				Trusted:    func() bool { return true },
				AcquireResources: func() func() {
					return mgrA.AcquireVersion("java-debug", "0.52.0")
				},
			})

			startDone := make(chan error, 1)
			go func() {
				_, err := sess.EnsureStarted(context.Background())
				startDone <- err
			}()

			deadline := time.Now().Add(5 * time.Second)
			var childPID string
			for time.Now().Before(deadline) {
				if _, err := os.Stat(initSeenFile); err == nil {
					if b, rErr := os.ReadFile(childPIDFile); rErr == nil && strings.TrimSpace(string(b)) != "" {
						childPID = strings.TrimSpace(string(b))
						break
					}
				}
				time.Sleep(15 * time.Millisecond)
			}
			if childPID == "" {
				t.Fatal("detached child never read initialize")
			}
			t.Cleanup(func() { _ = exec.Command("kill", "-9", childPID).Run() })

			publishV2()
			// Wait for kqueue-tracked teardown to finish killing /bin/sleep and release ref!
			select {
			case <-startDone:
			case <-time.After(5 * time.Second):
				t.Fatal("kqueue teardown did not finish within 5s")
			}
			if exec.Command("kill", "-0", childPID).Run() == nil {
				t.Fatalf("kqueue control: /bin/sleep pid=%s survived teardown!", childPID)
			}
			if mgrA.IsAnyVersionInUse("java-debug") {
				t.Fatal("kqueue control: ref stayed held after /bin/sleep was killed!")
			}
			if r := mgrB.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug", ForceCheck: true}); r.Action != toolchain.SyncUpgraded || r.State.ActiveVersion != "0.53.0" {
				t.Fatalf("kqueue control: Manager B upgrade after exit = %+v, want SyncUpgraded 0.53.0", r)
			}
		})
	}
}

// TestSixteenNoKqueueSentinelDetachedChildrenReleaseAfterExit runs the
// Round-7 and Round-8 sentinel-inheriting detached setsid child tests with
// macOS kqueue explicitly disabled (simulating Linux !hasKernelTracker) so
// both macOS and Linux CI permanently verify that sentinel-tracked detached
// children keep refs held while alive and release promptly once they exit!
func TestSixteenNoKqueueSentinelDetachedChildrenReleaseAfterExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix no-kqueue sentinel release test")
	}
	restore := procutil.SetDisableProcTrackerForTest(true)
	defer restore()

	t.Run("Round7P1_6-no-kqueue", TestAutoSyncRound7P1_6DetachedSetsidChildProtectsJavaDebugSharedRef)
	t.Run("Round8P1_B-no-kqueue", TestAutoSyncRound8P1_BRevokeTrustNeverBlocksUIEngineThread)
}
