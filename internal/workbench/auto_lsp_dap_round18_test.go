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

func setupRound18DualManagers(t *testing.T, v1, v2 string) (*toolchain.Manager, *toolchain.Manager, func()) {
	t.Helper()
	makeVSIX := func(ver string) ([]byte, string) {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		fw, _ := zw.Create("extension/server/com.microsoft.java.debug.plugin-" + ver + ".jar")
		_, _ = fw.Write([]byte("PK\x03\x04fake-jar-" + ver))
		_ = zw.Close()
		sum := sha256.Sum256(buf.Bytes())
		return buf.Bytes(), hex.EncodeToString(sum[:])
	}
	vsixV1, shaV1 := makeVSIX(v1)
	vsixV2, shaV2 := makeVSIX(v2)

	var mu sync.Mutex
	servedVer, servedVSIX, servedSHA := v1, vsixV1, shaV1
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
		t.Fatalf("install java-debug %s = %+v", v1, r)
	}
	publishV2 := func() {
		mu.Lock()
		servedVer, servedVSIX, servedSHA = v2, vsixV2, shaV2
		mu.Unlock()
	}
	return mgrA, mgrB, publishV2
}

// TestEighteenJava verifies P1-1:
// Launcher spawns a sibling that inherits ONLY stdout (outW), plus a detached
// target that inherits stdin+stdout, reads `initialize` (holding v1 1.0.0),
// closes stdio after 6ms, and execs opaque `/bin/sleep 1.55` with scrubbed env.
// Even when the sibling is found holding stdout, stdin was ALSO live at root
// exit and has 0 discovered holders -> stdioHandoffUnverified MUST remain true!
// Both Stop and Revoke assert simultaneously: alive=true && held=true && active==1.0.0!
func TestEighteenJava(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix no-kqueue P1-1 per-endpoint handoff test")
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

	for _, mode := range []string{"stop", "revoke"} {
		t.Run(mode, func(t *testing.T) {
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

			mgrA, mgrB, publishV2 := setupRound18DualManagers(t, "1.0.0", "2.0.0")
			dir := t.TempDir()
			sibPIDFile := filepath.Join(dir, "sib.pid")
			targetPIDFile := filepath.Join(dir, "target.pid")
			initSeenFile := filepath.Join(dir, "init.seen")

			sibScript := filepath.Join(dir, "sib_stdout.py")
			sibCode := fmt.Sprintf(`import os, time
open(%q, "w").write(str(os.getpid()))
time.sleep(2.5)
`, sibPIDFile)
			if err := os.WriteFile(sibScript, []byte(sibCode), 0o644); err != nil {
				t.Fatal(err)
			}

			targetScript := filepath.Join(dir, "target_init.py")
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

			launcherPy := filepath.Join(dir, "launcher_r18_java.py")
			launcherCode := fmt.Sprintf(`import subprocess, sys, time
time.sleep(0.08)
# Sibling inherits ONLY stdout (stdin=DEVNULL, close_fds=True)
subprocess.Popen(
    [sys.executable, %q],
    stdin=subprocess.DEVNULL, stdout=sys.stdout, stderr=subprocess.DEVNULL,
    close_fds=True, start_new_session=True,
)
# Target inherits stdin+stdout, reads initialize, closes stdio after 6ms and execs /bin/sleep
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
			launcherBin := filepath.Join(dir, "jdtls_r18_java.sh")
			if err := os.WriteFile(launcherBin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s'\n", pyBin, launcherPy)), 0o755); err != nil {
				t.Fatal(err)
			}

			var trusted atomic.Bool
			trusted.Store(true)
			var releaseRefFn func()
			var releaseOnce sync.Once
			sess := lsp.NewSession(lsp.SessionOptions{
				Root:       dir,
				Spec:       lsp.ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}},
				Executable: launcherBin,
				Trusted:    func() bool { return trusted.Load() },
				AcquireResources: func() func() {
					rel := mgrA.AcquireVersion("java-debug", "1.0.0")
					releaseRefFn = func() { releaseOnce.Do(rel) }
					return releaseRefFn
				},
			})
			t.Cleanup(func() {
				sess.ReleaseUnverifiableHandoff()
				if releaseRefFn != nil {
					releaseRefFn()
				}
			})

			go func() { _, _ = sess.EnsureStarted(context.Background()) }()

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
				time.Sleep(10 * time.Millisecond)
			}
			if targetPID == "" || sibPID == "" {
				t.Fatalf("missing pids target=%q sib=%q", targetPID, sibPID)
			}
			t.Cleanup(func() {
				_ = exec.Command("kill", "-9", targetPID).Run()
				_ = exec.Command("kill", "-9", sibPID).Run()
			})

			publishV2()
			if r := mgrB.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug", ForceCheck: true}); r.Action != toolchain.SyncStaged {
				t.Fatalf("%s: stage v2 = %+v", mode, r)
			}

			// Let target finish 6ms stdio close + exec(/bin/sleep), then release scans
			// (sibling STILL holds stdout, while target closed stdin+stdout!).
			time.Sleep(55 * time.Millisecond)
			releaseEnum()
			time.Sleep(80 * time.Millisecond)

			if mode == "revoke" {
				trusted.Store(false)
				_ = sess.RevokeTrustAsync()
			} else {
				_ = sess.StopAsync(context.Background())
			}
			time.Sleep(150 * time.Millisecond)

			// Simultaneously assert: target is STILL alive, ref is STILL held, AND active==1.0.0!
			alive := exec.Command("kill", "-0", targetPID).Run() == nil
			held := mgrA.IsAnyVersionInUse("java-debug")
			_, actErr := mgrB.ActivatePending("java-debug")
			st, stErr := mgrB.State("java-debug")
			if !alive {
				t.Fatalf("%s: target pid=%s died before observation point", mode, targetPID)
			}
			if !held {
				t.Fatalf("%s: P1-1 violated: alive=true but held=false (sibling stdout cleared stdin handoff!)", mode)
			}
			if !errors.Is(actErr, toolchain.ErrToolInUse) {
				t.Fatalf("%s: P1-1 violated: ActivatePending = %v, want ErrToolInUse", mode, actErr)
			}
			if stErr != nil || st.ActiveVersion != "1.0.0" {
				t.Fatalf("%s: P1-1 violated: ActiveVersion=%q (err=%v), want 1.0.0 while target alive", mode, st.ActiveVersion, stErr)
			}
		})
	}
}

// TestEighteenPartial verifies P1-1:
// Fast scan hits Sibling (holding stdout), while Target holds stdin on high FD
// 303/304 (dup2'd to FD 303/304 with 0/1/2 closed). Full scan MUST NOT be
// skipped and MUST inspect high FDs (>256) to capture & kill Target cleanly!
func TestEighteenPartial(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix no-kqueue high-FD partial-scan test")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}

	restoreTracker := procutil.SetDisableProcTrackerForTest(true)
	defer restoreTracker()

	mgrA, mgrB, publishV2 := setupRound18DualManagers(t, "1.0.0", "2.0.0")
	dir := t.TempDir()
	sibPIDFile := filepath.Join(dir, "sib_partial.pid")
	targetPIDFile := filepath.Join(dir, "target_fd303.pid")

	sibScript := filepath.Join(dir, "sib_partial.py")
	sibCode := fmt.Sprintf(`import os, time
open(%q, "w").write(str(os.getpid()))
time.sleep(3.0)
`, sibPIDFile)
	if err := os.WriteFile(sibScript, []byte(sibCode), 0o644); err != nil {
		t.Fatal(err)
	}

	// Target dups stdin/stdout to high FDs 303/304, closes 0/1/2, strips session token, and sleeps!
	targetScript := filepath.Join(dir, "target_fd303.py")
	targetCode := fmt.Sprintf(`import os, time
os.dup2(0, 303)
os.dup2(1, 304)
for fd in (0, 1, 2):
    try: os.close(fd)
    except OSError: pass
open(%q, "w").write(str(os.getpid()))
time.sleep(3.0)
`, targetPIDFile)
	if err := os.WriteFile(targetScript, []byte(targetCode), 0o644); err != nil {
		t.Fatal(err)
	}

	launcherPy := filepath.Join(dir, "launcher_partial.py")
	launcherCode := fmt.Sprintf(`import os, subprocess, sys, time
clean_env = {k: v for k, v in os.environ.items() if k != "NATIVEIDEA_TOOL_SESSION_ID"}
subprocess.Popen(
    [sys.executable, %q],
    env=clean_env, stdin=subprocess.DEVNULL, stdout=sys.stdout, stderr=subprocess.DEVNULL,
    close_fds=True, start_new_session=True,
)
subprocess.Popen(
    [sys.executable, %q],
    env=clean_env, stdin=sys.stdin, stdout=sys.stdout, stderr=subprocess.DEVNULL,
    close_fds=True, start_new_session=True,
)
time.sleep(0.08)
sys.exit(0)
`, sibScript, targetScript)
	if err := os.WriteFile(launcherPy, []byte(launcherCode), 0o644); err != nil {
		t.Fatal(err)
	}
	launcherBin := filepath.Join(dir, "jdtls_partial.sh")
	if err := os.WriteFile(launcherBin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s'\n", pyBin, launcherPy)), 0o755); err != nil {
		t.Fatal(err)
	}

	sess := lsp.NewSession(lsp.SessionOptions{
		Root:       dir,
		Spec:       lsp.ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}},
		Executable: launcherBin,
		Trusted:    func() bool { return true },
		AcquireResources: func() func() {
			return mgrA.AcquireVersion("java-debug", "1.0.0")
		},
	})
	t.Cleanup(func() { sess.ReleaseUnverifiableHandoff() })

	go func() { _, _ = sess.EnsureStarted(context.Background()) }()

	deadline := time.Now().Add(5 * time.Second)
	var sibPID, targetPID string
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(sibPIDFile); err == nil && strings.TrimSpace(string(b)) != "" {
			sibPID = strings.TrimSpace(string(b))
		}
		if b, err := os.ReadFile(targetPIDFile); err == nil && strings.TrimSpace(string(b)) != "" {
			targetPID = strings.TrimSpace(string(b))
		}
		if sibPID != "" && targetPID != "" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if sibPID == "" || targetPID == "" {
		t.Fatalf("missing pids sib=%q target=%q", sibPID, targetPID)
	}
	t.Cleanup(func() {
		_ = exec.Command("kill", "-9", sibPID).Run()
		_ = exec.Command("kill", "-9", targetPID).Run()
	})

	// Allow launcher to exit and ObserveDetachedStdioHandoff (fast+full) to complete.
	time.Sleep(150 * time.Millisecond)
	publishV2()
	if r := mgrB.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug", ForceCheck: true}); r.Action != toolchain.SyncStaged {
		t.Fatalf("stage v2 = %+v", r)
	}

	doneCh := sess.StopAsync(context.Background())

	// Target holding FD 303/304 (AND sibling on stdout) MUST BOTH have been
	// positively discovered by full scan and killed cleanly!
	killDeadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(killDeadline) {
		if exec.Command("kill", "-0", targetPID).Run() != nil && exec.Command("kill", "-0", sibPID).Run() != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if exec.Command("kill", "-0", targetPID).Run() == nil {
		t.Fatalf("expected FD 303/304 target pid=%s to be positively captured and killed by full scan", targetPID)
	}
	if exec.Command("kill", "-0", sibPID).Run() == nil {
		t.Fatalf("expected sibling pid=%s to be positively captured and killed by full scan", sibPID)
	}
	// Under !hasKernelTracker (no-kqueue), detached stdio handoff conservatively
	// keeps shared tool refs held until explicit per-generation/handoff recovery!
	sess.ReleaseUnverifiableHandoff()
	select {
	case <-doneCh:
	case <-time.After(3 * time.Second):
		t.Fatal("StopAsync did not finish after ReleaseUnverifiableHandoff")
	}
	if mgrA.IsAnyVersionInUse("java-debug") {
		t.Fatal("ref remained held after both sibling and FD 303/304 target were killed and handoff released")
	}
	if st, err := mgrB.ActivatePending("java-debug"); err != nil || st.ActiveVersion != "2.0.0" {
		t.Fatalf("Manager B ActivatePending after clean teardown = (%+v, %v), want 2.0.0", st, err)
	}
}

// TestEighteenHandoff verifies P1-2:
// Launcher stays ALIVE and forks a sibling-less detached-session (`setsid`)
// target inheriting stdio. Stop / Revoke is invoked while launcher is STILL
// alive (so killStarted is true BEFORE root exits!), while the detached target
// closes stdio ~290ms later and stays alive (`execve /bin/sleep`).
// ObserveDetachedStdioHandoff MUST NEVER skip handoff registration because of
// killStarted -> held=true and Manager B MUST NOT activate 0.53.0 while alive!
func TestEighteenHandoff(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix no-kqueue P1-2 kill-handoff test")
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

	for _, mode := range []string{"kill-stop", "kill-revoke"} {
		t.Run(mode, func(t *testing.T) {
			restoreTracker := procutil.SetDisableProcTrackerForTest(true)
			defer restoreTracker()

			// Gate proc-table scans while Stop/Revoke kills launcher, releasing
			// ONLY AFTER detached target closes stdio at +290ms and execs /bin/sleep!
			var gateScans atomic.Bool
			scansReleased := make(chan struct{})
			var releaseOnce sync.Once
			releaseScans := func() { releaseOnce.Do(func() { close(scansReleased) }) }
			t.Cleanup(releaseScans)

			restoreEnum := procutil.SetProcTableEnumHookForTest(func(ctx context.Context) error {
				if !gateScans.Load() {
					return nil
				}
				select {
				case <-scansReleased:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			})
			defer restoreEnum()

			mgrA, mgrB, publishV2 := setupRound18DualManagers(t, "0.52.0", "0.53.0")
			dir := t.TempDir()
			targetPIDFile := filepath.Join(dir, "target_handoff.pid")
			targetClosedFile := filepath.Join(dir, "target_closed.flag")

			targetScript := filepath.Join(dir, "detached_290ms.py")
			targetCode := fmt.Sprintf(`import os, time
pid = os.fork()
if pid > 0:
    os._exit(0)
os.setsid()
open(%q, "w").write(str(os.getpid()))
time.sleep(0.29)
for fd in (0, 1, 2):
    try: os.close(fd)
    except OSError: pass
open(%q, "w").write("1")
os.execve(%q, [%q, "1.8"], {})
`, targetPIDFile, targetClosedFile, sleepBin, sleepBin)
			if err := os.WriteFile(targetScript, []byte(targetCode), 0o644); err != nil {
				t.Fatal(err)
			}

			// Launcher forks detached setsid target (scrubbing token!) and STAYS ALIVE until killed!
			launcherPy := filepath.Join(dir, "launcher_alive.py")
			launcherCode := fmt.Sprintf(`import os, subprocess, sys, time
clean_env = {k: v for k, v in os.environ.items() if k != "NATIVEIDEA_TOOL_SESSION_ID"}
subprocess.Popen(
    [sys.executable, %q],
    env=clean_env, stdin=sys.stdin, stdout=sys.stdout, stderr=sys.stderr,
    close_fds=True, start_new_session=True,
)
time.sleep(10.0)
`, targetScript)
			if err := os.WriteFile(launcherPy, []byte(launcherCode), 0o644); err != nil {
				t.Fatal(err)
			}
			launcherBin := filepath.Join(dir, "jdtls_handoff.sh")
			if err := os.WriteFile(launcherBin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s'\n", pyBin, launcherPy)), 0o755); err != nil {
				t.Fatal(err)
			}

			var trusted atomic.Bool
			trusted.Store(true)
			var releaseRefFn func()
			var relOnce sync.Once
			sess := lsp.NewSession(lsp.SessionOptions{
				Root:       dir,
				Spec:       lsp.ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}},
				Executable: launcherBin,
				Trusted:    func() bool { return trusted.Load() },
				AcquireResources: func() func() {
					rel := mgrA.AcquireVersion("java-debug", "0.52.0")
					releaseRefFn = func() { relOnce.Do(rel) }
					return releaseRefFn
				},
			})
			t.Cleanup(func() {
				sess.ReleaseUnverifiableHandoff()
				if releaseRefFn != nil {
					releaseRefFn()
				}
			})

			// Gate proc-table scans BEFORE start so early snapshots do not
			// pre-capture the detached double-forked target before Stop/Revoke!
			gateScans.Store(true)
			go func() { _, _ = sess.EnsureStarted(context.Background()) }()

			var targetPID string
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				if b, err := os.ReadFile(targetPIDFile); err == nil && strings.TrimSpace(string(b)) != "" {
					targetPID = strings.TrimSpace(string(b))
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if targetPID == "" {
				t.Fatal("detached target never started")
			}
			t.Cleanup(func() { _ = exec.Command("kill", "-9", targetPID).Run() })

			publishV2()
			if r := mgrB.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug", ForceCheck: true}); r.Action != toolchain.SyncStaged {
				t.Fatalf("%s: stage v2 = %+v", mode, r)
			}

			// Invoke Stop / Revoke while launcher is STILL ALIVE!
			if mode == "kill-revoke" {
				trusted.Store(false)
				_ = sess.RevokeTrustAsync()
			} else {
				_ = sess.StopAsync(context.Background())
			}

			// Wait until detached target has closed stdio (~290ms) and exec'd /bin/sleep,
			// then release scans!
			closeDeadline := time.Now().Add(4 * time.Second)
			for time.Now().Before(closeDeadline) {
				if _, err := os.Stat(targetClosedFile); err == nil {
					break
				}
				time.Sleep(15 * time.Millisecond)
			}
			time.Sleep(40 * time.Millisecond)
			releaseScans()
			time.Sleep(150 * time.Millisecond)

			alive := exec.Command("kill", "-0", targetPID).Run() == nil
			held := mgrA.IsAnyVersionInUse("java-debug")
			_, actErr := mgrB.ActivatePending("java-debug")
			st, stErr := mgrB.State("java-debug")
			if !alive {
				t.Fatalf("%s: detached target pid=%s died prematurely", mode, targetPID)
			}
			if !held {
				t.Fatalf("%s: P1-2 violated: killStarted skipped handoff registration -> held=false while target pid=%s alive!", mode, targetPID)
			}
			if !errors.Is(actErr, toolchain.ErrToolInUse) {
				t.Fatalf("%s: P1-2 violated: Manager B ActivatePending = %v, want ErrToolInUse", mode, actErr)
			}
			if stErr != nil || st.ActiveVersion != "0.52.0" {
				t.Fatalf("%s: P1-2 violated: ActiveVersion=%q (err=%v), want 0.52.0", mode, st.ActiveVersion, stErr)
			}
		})
	}
}

// TestEighteenRecovery verifies P2-1:
// Manual recovery of generation 1's unverifiable handoff MUST NOT pre-close or
// prematurely release generation 2's later unverifiable handoff on the SAME
// Session instance!
func TestEighteenRecovery(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix no-kqueue P2-1 per-generation recovery test")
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

	var gateMu sync.Mutex
	gateCh := make(chan struct{})
	restoreEnum := procutil.SetProcTableEnumHookForTest(func(ctx context.Context) error {
		gateMu.Lock()
		ch := gateCh
		gateMu.Unlock()
		select {
		case <-ch:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	defer restoreEnum()
	releaseGate := func() {
		gateMu.Lock()
		select {
		case <-gateCh:
		default:
			close(gateCh)
		}
		gateMu.Unlock()
	}
	resetGate := func() {
		gateMu.Lock()
		gateCh = make(chan struct{})
		gateMu.Unlock()
	}
	t.Cleanup(releaseGate)

	mgrA, mgrB, publishV2 := setupRound18DualManagers(t, "1.0.0", "2.0.0")
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "gen.pid")
	initFile := filepath.Join(dir, "gen.init")

	targetScript := filepath.Join(dir, "gen_target.py")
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
    os.execve(%q, [%q, "1.8"], {})
`, pidFile, initFile, sleepBin, sleepBin)
	if err := os.WriteFile(targetScript, []byte(targetCode), 0o644); err != nil {
		t.Fatal(err)
	}
	launcherPy := filepath.Join(dir, "gen_launcher.py")
	launcherCode := fmt.Sprintf(`import subprocess, sys, time
time.sleep(0.08)
subprocess.Popen(
    [sys.executable, %q],
    stdin=sys.stdin, stdout=sys.stdout, stderr=sys.stderr,
    close_fds=True, start_new_session=True,
)
sys.exit(0)
`, targetScript)
	if err := os.WriteFile(launcherPy, []byte(launcherCode), 0o644); err != nil {
		t.Fatal(err)
	}
	launcherBin := filepath.Join(dir, "jdtls_gen.sh")
	if err := os.WriteFile(launcherBin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s'\n", pyBin, launcherPy)), 0o755); err != nil {
		t.Fatal(err)
	}

	var gen1Released atomic.Bool
	var gen2Released atomic.Bool
	var genCount atomic.Int32
	sess := lsp.NewSession(lsp.SessionOptions{
		Root:       dir,
		Spec:       lsp.ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}},
		Executable: launcherBin,
		Trusted:    func() bool { return true },
		AcquireResources: func() func() {
			n := genCount.Add(1)
			rel := mgrA.AcquireVersion("java-debug", "1.0.0")
			return func() {
				if n == 1 {
					gen1Released.Store(true)
				} else if n == 2 {
					gen2Released.Store(true)
				}
				rel()
			}
		},
	})
	t.Cleanup(func() { sess.ReleaseUnverifiableHandoff() })

	// --- Generation 1: trigger unverifiable handoff, park, then manually recover gen-1 ---
	go func() { _, _ = sess.EnsureStarted(context.Background()) }()
	deadline := time.Now().Add(5 * time.Second)
	var pid1 string
	for time.Now().Before(deadline) {
		if _, err := os.Stat(initFile); err == nil {
			if b, err := os.ReadFile(pidFile); err == nil && strings.TrimSpace(string(b)) != "" {
				pid1 = strings.TrimSpace(string(b))
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pid1 == "" {
		t.Fatal("gen-1 target never started")
	}
	t.Cleanup(func() { _ = exec.Command("kill", "-9", pid1).Run() })

	time.Sleep(55 * time.Millisecond)
	releaseGate()
	_ = sess.StopAsync(context.Background())

	parkDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(parkDeadline) && !sess.HasUnverifiableDetachedHandoff() {
		time.Sleep(15 * time.Millisecond)
	}
	if !sess.HasUnverifiableDetachedHandoff() {
		t.Fatal("gen-1 did not enter unverifiable handoff state")
	}
	handoff1ID := sess.CurrentUnverifiableHandoffID()
	if handoff1ID == 0 {
		t.Fatal("gen-1 handoffID == 0")
	}

	// Kill gen-1 target and manually recover gen-1!
	_ = exec.Command("kill", "-9", pid1).Run()
	sess.ReleaseUnverifiableHandoffID(handoff1ID)
	relDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(relDeadline) && !gen1Released.Load() {
		time.Sleep(15 * time.Millisecond)
	}
	if !gen1Released.Load() {
		t.Fatal("gen-1 manual recovery did not release gen-1 ref")
	}
	// Extra defensive call to ReleaseUnverifiableHandoff() after gen-1 exited:
	// MUST NOT pre-close gen-2's future recovery channel!
	sess.ReleaseUnverifiableHandoff()

	// --- Generation 2 on the SAME Session instance ---
	_ = os.Remove(pidFile)
	_ = os.Remove(initFile)
	resetGate()
	sess.AllowStart()

	go func() { _, _ = sess.EnsureStarted(context.Background()) }()
	deadline2 := time.Now().Add(5 * time.Second)
	var pid2 string
	for time.Now().Before(deadline2) {
		if _, err := os.Stat(initFile); err == nil {
			if b, err := os.ReadFile(pidFile); err == nil && strings.TrimSpace(string(b)) != "" {
				pid2 = strings.TrimSpace(string(b))
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pid2 == "" {
		t.Fatal("gen-2 target never started")
	}
	t.Cleanup(func() { _ = exec.Command("kill", "-9", pid2).Run() })

	publishV2()
	if r := mgrB.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug", ForceCheck: true}); r.Action != toolchain.SyncStaged {
		t.Fatalf("gen-2 stage v2 = %+v", r)
	}

	time.Sleep(55 * time.Millisecond)
	releaseGate()
	_ = sess.StopAsync(context.Background())

	park2Deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(park2Deadline) && !sess.HasUnverifiableDetachedHandoff() {
		time.Sleep(15 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)

	// Releasing old gen-1 handoffID MUST NOT release gen-2!
	sess.ReleaseUnverifiableHandoffID(handoff1ID)
	time.Sleep(80 * time.Millisecond)

	alive2 := exec.Command("kill", "-0", pid2).Run() == nil
	held2 := mgrA.IsAnyVersionInUse("java-debug")
	_, actErr := mgrB.ActivatePending("java-debug")
	if !alive2 {
		t.Fatalf("gen-2 target pid=%s died prematurely", pid2)
	}
	if gen2Released.Load() || !held2 {
		t.Fatalf("P2-1 violated: gen-1 recovery prematurely released gen-2 (gen2Released=%v held2=%v)!", gen2Released.Load(), held2)
	}
	if !errors.Is(actErr, toolchain.ErrToolInUse) {
		t.Fatalf("P2-1 violated: Manager B ActivatePending during gen-2 = %v, want ErrToolInUse", actErr)
	}

	// Now cleanly recover gen-2 by its own handoffID!
	handoff2ID := sess.CurrentUnverifiableHandoffID()
	if handoff2ID == 0 || handoff2ID == handoff1ID {
		t.Fatalf("expected distinct gen-2 handoffID, got %d (gen-1=%d)", handoff2ID, handoff1ID)
	}
	_ = exec.Command("kill", "-9", pid2).Run()
	sess.ReleaseUnverifiableHandoffID(handoff2ID)
	rel2Deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(rel2Deadline) && !gen2Released.Load() {
		time.Sleep(15 * time.Millisecond)
	}
	if !gen2Released.Load() {
		t.Fatal("gen-2 recovery by handoff2ID did not release gen-2 ref")
	}
}
