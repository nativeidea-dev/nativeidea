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

// TestRound17P1_ASiblingSleepAndFD3Counterexamples verifies Round-17 P1-A and P2-A:
//  1. Short-lived 260ms sibling sleep exits before root exits, while an opaque
//     detached target closes stdio after 6ms and execs /bin/sleep 1.55:
//     historical siblings MUST NOT clear stdioHandoffUnverified! Both Stop and
//     Revoke keep java-debug held=true, HasUnverifiableDetachedHandoff()=true,
//     Manager B MUST NOT upgrade, and ReleaseUnverifiableHandoff() unparks the
//     non-spinning cleanup goroutine cleanly.
//  2. Sibling holds sentinel FD 3 while detached target closes FD 3 and stdio
//     and execs /bin/sleep 1.55: SentinelHasLiveWriter() MUST NOT skip
//     ObserveDetachedStdioHandoff! Even after the sibling exits and FD 3 closes,
//     held=true and Manager B MUST NOT upgrade while target /bin/sleep is alive.
//  3. Detached target holds sentinel FD 3 for 55ms past root exit, then closes
//     FD 3 and stdio and execs /bin/sleep 1.55 (with proc-table scans missing
//     the 55ms window): even after FD 3 closes, stdioHandoffUnverified stays
//     true, held=true, and Manager B MUST NOT upgrade!
func TestRound17P1_ASiblingSleepAndFD3Counterexamples(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix no-kqueue P1-A/P2-A counterexample test")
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

	// Subtests 1a & 1b: Short-lived 260ms sibling sleep + opaque detached target
	// closing stdio in 6ms and exec'ing /bin/sleep 1.55 (both Stop and Revoke).
	for _, mode := range []string{"stop", "revoke"} {
		t.Run("short-lived-260ms-sibling-sleep-"+mode, func(t *testing.T) {
			restoreTracker := procutil.SetDisableProcTrackerForTest(true)
			defer restoreTracker()

			var gateScans atomic.Bool
			execDone := make(chan struct{})
			var execDoneOnce sync.Once
			releaseEnum := func() { execDoneOnce.Do(func() { close(execDone) }) }
			t.Cleanup(releaseEnum)

			restoreEnum := procutil.SetProcTableEnumHookForTest(func(ctx context.Context) error {
				if !gateScans.Load() {
					return nil
				}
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
			childPIDFile := filepath.Join(dir, "target.pid")
			initSeenFile := filepath.Join(dir, "init-seen")
			siblingDoneFile := filepath.Join(dir, "sibling-done")

			targetScript := filepath.Join(dir, "target.py")
			targetCode := fmt.Sprintf(`import json, os, sys, time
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
    os.execve(%q, [%q, "1.55"], {})
`, childPIDFile, initSeenFile, sleepBin, sleepBin)
			if err := os.WriteFile(targetScript, []byte(targetCode), 0o644); err != nil {
				t.Fatal(err)
			}

			launcherPy := filepath.Join(dir, "launcher.py")
			launcherCode := fmt.Sprintf(`import subprocess, sys, time
# Spawn a 260ms sibling sleep FIRST so early snapshots record a historical descendant!
sib = subprocess.Popen([%q, "0.26"], stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
sib.wait()
open(%q, "w").write("1")
time.sleep(0.19)
subprocess.Popen(
    [sys.executable, %q],
    stdin=sys.stdin, stdout=sys.stdout, stderr=sys.stderr,
    close_fds=True, start_new_session=True,
)
sys.exit(0)
`, sleepBin, siblingDoneFile, targetScript)
			if err := os.WriteFile(launcherPy, []byte(launcherCode), 0o644); err != nil {
				t.Fatal(err)
			}
			launcherBin := filepath.Join(dir, "jdtls_sib.sh")
			if err := os.WriteFile(launcherBin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s'\n", pyBin, launcherPy)), 0o755); err != nil {
				t.Fatal(err)
			}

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

			// Wait until the 260ms sibling exits (early snapshot has already seen it),
			// then gate proc-table scans so pipe-FD scan misses the 6ms target window!
			sibDeadline := time.Now().Add(4 * time.Second)
			for time.Now().Before(sibDeadline) {
				if _, err := os.Stat(siblingDoneFile); err == nil {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			gateScans.Store(true)

			deadline := time.Now().Add(5 * time.Second)
			var childPID string
			for time.Now().Before(deadline) {
				if _, err := os.Stat(initSeenFile); err == nil {
					if b, rErr := os.ReadFile(childPIDFile); rErr == nil && strings.TrimSpace(string(b)) != "" {
						childPID = strings.TrimSpace(string(b))
						break
					}
				}
				time.Sleep(10 * time.Millisecond)
			}
			if childPID == "" {
				t.Fatal("detached target never read initialize")
			}
			t.Cleanup(func() { _ = exec.Command("kill", "-9", childPID).Run() })

			publishV2()
			if r := mgrB.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug", ForceCheck: true}); r.Action != toolchain.SyncStaged {
				t.Fatalf("%s: expected Manager B SyncTool to stage 0.53.0 while held, got %+v", mode, r)
			}

			// Wait 60ms so target's 6ms stdio close + execve(/bin/sleep) finishes, then release scans.
			time.Sleep(60 * time.Millisecond)
			releaseEnum()
			time.Sleep(80 * time.Millisecond)

			if exec.Command("kill", "-0", childPID).Run() != nil {
				t.Fatalf("%s: expected /bin/sleep pid=%s still alive", mode, childPID)
			}
			if !mgrA.IsAnyVersionInUse("java-debug") {
				t.Fatalf("%s: BEFORE %s, historical 260ms sibling caused held=false while target pid=%s alive!", mode, mode, childPID)
			}

			if mode == "revoke" {
				trusted.Store(false)
				_ = sess.RevokeTrustAsync()
			} else {
				_ = sess.StopAsync(context.Background())
			}
			time.Sleep(120 * time.Millisecond)

			if exec.Command("kill", "-0", childPID).Run() != nil {
				t.Fatalf("%s: target /bin/sleep pid=%s died prematurely", mode, childPID)
			}
			if !mgrA.IsAnyVersionInUse("java-debug") {
				t.Fatalf("%s: AFTER %s, held=false while target pid=%s is still alive!", mode, mode, childPID)
			}
			if !sess.HasUnverifiableDetachedHandoff() {
				t.Fatalf("%s: expected HasUnverifiableDetachedHandoff()==true (P2-A observable state)", mode)
			}
			if _, actErr := mgrB.ActivatePending("java-debug"); !errors.Is(actErr, toolchain.ErrToolInUse) {
				t.Fatalf("%s: Manager B ActivatePending = %v while target alive, want ErrToolInUse", mode, actErr)
			}
			if refReleased.Load() {
				t.Fatalf("%s: shared ref released despite unverifiable detached handoff!", mode)
			}

			// P2-A: Verify ReleaseUnverifiableHandoff cleanly unparks cleanup and releases ref!
			_ = exec.Command("kill", "-9", childPID).Run()
			sess.ReleaseUnverifiableHandoff()
			relDeadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(relDeadline) && !refReleased.Load() {
				time.Sleep(15 * time.Millisecond)
			}
			if !refReleased.Load() {
				t.Fatalf("%s: ReleaseUnverifiableHandoff did not unpark cleanup and release ref!", mode)
			}
		})
	}

	// Subtest 2: Sibling holds sentinel FD 3 while detached target closes FD 3 + stdio and execs /bin/sleep 1.55!
	t.Run("sibling-holds-fd3-target-closes-fd3", func(t *testing.T) {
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
		targetPIDFile := filepath.Join(dir, "target.pid")
		sibPIDFile := filepath.Join(dir, "sib.pid")
		initSeenFile := filepath.Join(dir, "init-seen")

		sibScript := filepath.Join(dir, "sib_fd3.py")
		sibCode := fmt.Sprintf(`import os, time
open(%q, "w").write(str(os.getpid()))
time.sleep(2.0)
`, sibPIDFile)
		if err := os.WriteFile(sibScript, []byte(sibCode), 0o644); err != nil {
			t.Fatal(err)
		}

		targetScript := filepath.Join(dir, "target_no_fd3.py")
		targetCode := fmt.Sprintf(`import json, os, sys, time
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
    os.execve(%q, [%q, "1.55"], {})
`, targetPIDFile, initSeenFile, sleepBin, sleepBin)
		if err := os.WriteFile(targetScript, []byte(targetCode), 0o644); err != nil {
			t.Fatal(err)
		}

		launcherPy := filepath.Join(dir, "launcher_fd3_sib.py")
		launcherCode := fmt.Sprintf(`import subprocess, sys, time
time.sleep(0.15)
# Sibling inherits FD 3 (pass_fds=(3,)) and closes stdio!
subprocess.Popen(
    [sys.executable, %q],
    stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
    pass_fds=(3,), close_fds=True, start_new_session=True,
)
# Detached target CLOSES FD 3 (close_fds=True) and inherits stdin/stdout!
subprocess.Popen(
    [sys.executable, %q],
    stdin=sys.stdin, stdout=sys.stdout, stderr=sys.stderr,
    close_fds=True, start_new_session=True,
)
sys.exit(0)
`, sibScript, targetScript)
		if err := os.WriteFile(launcherPy, []byte(launcherCode), 0o644); err != nil {
			t.Fatal(err)
		}
		launcherBin := filepath.Join(dir, "jdtls_fd3_sib.sh")
		if err := os.WriteFile(launcherBin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s'\n", pyBin, launcherPy)), 0o755); err != nil {
			t.Fatal(err)
		}

		var refReleased atomic.Bool
		var releaseRefFn func()
		var releaseOnce sync.Once
		sess := lsp.NewSession(lsp.SessionOptions{
			Root:       dir,
			Spec:       lsp.ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}},
			Executable: launcherBin,
			Trusted:    func() bool { return true },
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

		deadline := time.Now().Add(5 * time.Second)
		var targetPID, sibPID string
		for time.Now().Before(deadline) {
			if _, err := os.Stat(initSeenFile); err == nil {
				if b, rErr := os.ReadFile(targetPIDFile); rErr == nil && strings.TrimSpace(string(b)) != "" {
					targetPID = strings.TrimSpace(string(b))
				}
				if b, rErr := os.ReadFile(sibPIDFile); rErr == nil && strings.TrimSpace(string(b)) != "" {
					sibPID = strings.TrimSpace(string(b))
				}
				if targetPID != "" && sibPID != "" {
					break
				}
			}
			time.Sleep(15 * time.Millisecond)
		}
		if targetPID == "" || sibPID == "" {
			t.Fatalf("missing pids: target=%q sib=%q", targetPID, sibPID)
		}
		t.Cleanup(func() {
			_ = exec.Command("kill", "-9", targetPID).Run()
			_ = exec.Command("kill", "-9", sibPID).Run()
		})

		publishV2()
		if r := mgrB.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug", ForceCheck: true}); r.Action != toolchain.SyncStaged {
			t.Fatalf("stage v2 = %+v", r)
		}

		// Let target finish 6ms stdio close + exec(/bin/sleep), then release enum AND kill the FD-3 sibling!
		time.Sleep(60 * time.Millisecond)
		releaseEnum()
		_ = exec.Command("kill", "-9", sibPID).Run()
		time.Sleep(80 * time.Millisecond)

		_ = sess.StopAsync(context.Background())
		time.Sleep(120 * time.Millisecond)

		if exec.Command("kill", "-0", targetPID).Run() != nil {
			t.Fatalf("target /bin/sleep pid=%s died prematurely", targetPID)
		}
		if !mgrA.IsAnyVersionInUse("java-debug") {
			t.Fatalf("FD 3 sibling tricked session into releasing ref while target pid=%s is still alive!", targetPID)
		}
		if !sess.HasUnverifiableDetachedHandoff() {
			t.Fatal("expected HasUnverifiableDetachedHandoff()==true after sibling FD 3 closed")
		}
		if _, actErr := mgrB.ActivatePending("java-debug"); !errors.Is(actErr, toolchain.ErrToolInUse) {
			t.Fatalf("Manager B ActivatePending = %v, want ErrToolInUse", actErr)
		}
		if refReleased.Load() {
			t.Fatal("shared ref released prematurely when sibling held FD 3!")
		}
	})

	// Subtest 3: Detached target holds FD 3 for 55ms past root exit, then closes FD 3 + stdio and execs /bin/sleep 1.55!
	t.Run("target-holds-fd3-55ms-past-root-exit-then-closes", func(t *testing.T) {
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
		targetPIDFile := filepath.Join(dir, "target55.pid")
		initSeenFile := filepath.Join(dir, "init55-seen")

		targetScript := filepath.Join(dir, "target_fd3_55ms.py")
		targetCode := fmt.Sprintf(`import json, os, sys, time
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
    time.sleep(0.055)
    for fd in (0, 1, 2, 3):
        try: os.close(fd)
        except OSError: pass
    os.execve(%q, [%q, "1.55"], {})
`, targetPIDFile, initSeenFile, sleepBin, sleepBin)
		if err := os.WriteFile(targetScript, []byte(targetCode), 0o644); err != nil {
			t.Fatal(err)
		}

		launcherPy := filepath.Join(dir, "launcher_fd3_55ms.py")
		launcherCode := fmt.Sprintf(`import subprocess, sys, time
time.sleep(0.15)
subprocess.Popen(
    [sys.executable, %q],
    stdin=sys.stdin, stdout=sys.stdout, stderr=sys.stderr,
    pass_fds=(3,), close_fds=True, start_new_session=True,
)
sys.exit(0)
`, targetScript)
		if err := os.WriteFile(launcherPy, []byte(launcherCode), 0o644); err != nil {
			t.Fatal(err)
		}
		launcherBin := filepath.Join(dir, "jdtls_fd3_55ms.sh")
		if err := os.WriteFile(launcherBin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s'\n", pyBin, launcherPy)), 0o755); err != nil {
			t.Fatal(err)
		}

		var refReleased atomic.Bool
		var releaseRefFn func()
		var releaseOnce sync.Once
		sess := lsp.NewSession(lsp.SessionOptions{
			Root:       dir,
			Spec:       lsp.ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}},
			Executable: launcherBin,
			Trusted:    func() bool { return true },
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

		deadline := time.Now().Add(5 * time.Second)
		var targetPID string
		for time.Now().Before(deadline) {
			if _, err := os.Stat(initSeenFile); err == nil {
				if b, rErr := os.ReadFile(targetPIDFile); rErr == nil && strings.TrimSpace(string(b)) != "" {
					targetPID = strings.TrimSpace(string(b))
					break
				}
			}
			time.Sleep(15 * time.Millisecond)
		}
		if targetPID == "" {
			t.Fatal("target never read initialize")
		}
		t.Cleanup(func() { _ = exec.Command("kill", "-9", targetPID).Run() })

		publishV2()
		if r := mgrB.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug", ForceCheck: true}); r.Action != toolchain.SyncStaged {
			t.Fatalf("stage v2 = %+v", r)
		}

		// Wait 110ms so target's 55ms FD-3 hold + close + exec(/bin/sleep) finishes, then release scans.
		time.Sleep(110 * time.Millisecond)
		releaseEnum()
		time.Sleep(80 * time.Millisecond)

		_ = sess.StopAsync(context.Background())
		time.Sleep(120 * time.Millisecond)

		if exec.Command("kill", "-0", targetPID).Run() != nil {
			t.Fatalf("target /bin/sleep pid=%s died prematurely", targetPID)
		}
		if !mgrA.IsAnyVersionInUse("java-debug") {
			t.Fatalf("55ms FD 3 hold caused held=false after FD 3 closed while target pid=%s still alive!", targetPID)
		}
		if !sess.HasUnverifiableDetachedHandoff() {
			t.Fatal("expected HasUnverifiableDetachedHandoff()==true after 55ms FD 3 close")
		}
		if _, actErr := mgrB.ActivatePending("java-debug"); !errors.Is(actErr, toolchain.ErrToolInUse) {
			t.Fatalf("Manager B ActivatePending = %v, want ErrToolInUse", actErr)
		}
		if refReleased.Load() {
			t.Fatal("shared ref released prematurely after target closed FD 3 at +55ms!")
		}
	})
}
