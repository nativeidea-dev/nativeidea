package workbench

import (
	"context"
	"errors"
	"fmt"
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

// TestNineteenManager verifies P1-1:
// Under !hasKernelTracker (no-kqueue), finding >=1 sibling holding BOTH stdin
// and stdout (or 2 siblings splitting stdin/stdout) MUST NEVER clear
// stdioHandoffUnverified!
//   - Dual-Manager Stop & Revoke: target reads v1, closes stdio ~6ms later &
//     keeps running; sibling inherits BOTH stdin and stdout -> BOTH Stop &
//     Revoke assert alive=true && held=true && active==1.0.0!
//   - Standalone Session: 1 sibling holding BOTH endpoints AND 2 siblings
//     splitting stdin/stdout -> alive=true && held=true!
//   - Positive controls: normal single-process server exit under no-kqueue AND
//     macOS kqueue-enabled detached launcher exit cleanly release refs & upgrade!
func TestNineteenManager(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix no-kqueue P1-1 sibling-coverage handoff test")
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

	writeDualSiblingScenario := func(t *testing.T, dir string, splitTwoSiblings, keepTokenOnSibling bool) (launcherBin, targetPIDFile, initSeenFile string, sibPIDFiles []string) {
		t.Helper()
		targetPIDFile = filepath.Join(dir, "target.pid")
		initSeenFile = filepath.Join(dir, "init.seen")

		targetScript := filepath.Join(dir, "target_r19.py")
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
    os.execve(%q, [%q, "1.6"], {})
`, targetPIDFile, initSeenFile, sleepBin, sleepBin)
		if err := os.WriteFile(targetScript, []byte(targetCode), 0o644); err != nil {
			t.Fatal(err)
		}

		sibScript := filepath.Join(dir, "sib_r19.py")
		sibCode := `import os, sys, time
open(sys.argv[1], "w").write(str(os.getpid()))
time.sleep(2.5)
`
		if err := os.WriteFile(sibScript, []byte(sibCode), 0o644); err != nil {
			t.Fatal(err)
		}

		launcherPy := filepath.Join(dir, "launcher_r19.py")
		sibEnvExpr := "clean_env"
		if keepTokenOnSibling {
			sibEnvExpr = "os.environ"
		}
		var launcherCode string
		if !splitTwoSiblings {
			sibPIDFile := filepath.Join(dir, "sib_both.pid")
			sibPIDFiles = []string{sibPIDFile}
			launcherCode = fmt.Sprintf(`import os, subprocess, sys, time
clean_env = {k: v for k, v in os.environ.items() if k != "NATIVEIDEA_TOOL_SESSION_ID"}
time.sleep(0.06)
# Single sibling inherits BOTH stdin and stdout!
subprocess.Popen(
    [sys.executable, %q, %q],
    env=%s, stdin=sys.stdin, stdout=sys.stdout, stderr=subprocess.DEVNULL,
    close_fds=True, start_new_session=True,
)
# Target inherits stdin+stdout, reads initialize, closes stdio after 6ms and execs /bin/sleep!
subprocess.Popen(
    [sys.executable, %q],
    env=clean_env, stdin=sys.stdin, stdout=sys.stdout, stderr=sys.stderr,
    close_fds=True, start_new_session=True,
)
sys.exit(0)
`, sibScript, sibPIDFile, sibEnvExpr, targetScript)
		} else {
			sibInFile := filepath.Join(dir, "sib_in.pid")
			sibOutFile := filepath.Join(dir, "sib_out.pid")
			sibPIDFiles = []string{sibInFile, sibOutFile}
			launcherCode = fmt.Sprintf(`import os, subprocess, sys, time
clean_env = {k: v for k, v in os.environ.items() if k != "NATIVEIDEA_TOOL_SESSION_ID"}
time.sleep(0.06)
# Sibling A inherits stdin, Sibling B inherits stdout!
subprocess.Popen(
    [sys.executable, %q, %q],
    env=%s, stdin=sys.stdin, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
    close_fds=True, start_new_session=True,
)
subprocess.Popen(
    [sys.executable, %q, %q],
    env=%s, stdin=subprocess.DEVNULL, stdout=sys.stdout, stderr=subprocess.DEVNULL,
    close_fds=True, start_new_session=True,
)
# Target inherits stdin+stdout, reads initialize, closes stdio after 6ms and execs /bin/sleep!
subprocess.Popen(
    [sys.executable, %q],
    env=clean_env, stdin=sys.stdin, stdout=sys.stdout, stderr=sys.stderr,
    close_fds=True, start_new_session=True,
)
sys.exit(0)
`, sibScript, sibInFile, sibEnvExpr, sibScript, sibOutFile, sibEnvExpr, targetScript)
		}
		if err := os.WriteFile(launcherPy, []byte(launcherCode), 0o644); err != nil {
			t.Fatal(err)
		}
		launcherBin = filepath.Join(dir, "jdtls_r19.sh")
		if err := os.WriteFile(launcherBin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s'\n", pyBin, launcherPy)), 0o755); err != nil {
			t.Fatal(err)
		}
		return launcherBin, targetPIDFile, initSeenFile, sibPIDFiles
	}

	// 1. Dual-Manager Stop & Revoke with sibling holding BOTH stdin and stdout
	// (tested both when sibling strips the session token AND when sibling keeps it!).
	for _, tc := range []struct {
		mode               string
		keepTokenOnSibling bool
	}{
		{mode: "stop", keepTokenOnSibling: false},
		{mode: "revoke", keepTokenOnSibling: false},
		{mode: "stop", keepTokenOnSibling: true},
		{mode: "revoke", keepTokenOnSibling: true},
	} {
		mode := tc.mode
		keepTok := tc.keepTokenOnSibling
		name := "dual-manager-" + mode
		if keepTok {
			name = "dual-manager-token-sibling-" + mode
		}
		t.Run(name, func(t *testing.T) {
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
			launcherBin, targetPIDFile, initSeenFile, sibPIDFiles := writeDualSiblingScenario(t, dir, false, keepTok)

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
			var targetPID string
			sibPIDs := make([]string, len(sibPIDFiles))
			for time.Now().Before(deadline) {
				if _, err := os.Stat(initSeenFile); err == nil {
					if b, err := os.ReadFile(targetPIDFile); err == nil {
						targetPID = strings.TrimSpace(string(b))
					}
					allSibs := true
					for i, f := range sibPIDFiles {
						if b, err := os.ReadFile(f); err == nil && strings.TrimSpace(string(b)) != "" {
							sibPIDs[i] = strings.TrimSpace(string(b))
						} else {
							allSibs = false
						}
					}
					if targetPID != "" && allSibs {
						break
					}
				}
				time.Sleep(10 * time.Millisecond)
			}
			if targetPID == "" || sibPIDs[0] == "" {
				t.Fatalf("missing pids target=%q sibs=%v", targetPID, sibPIDs)
			}
			t.Cleanup(func() {
				_ = exec.Command("kill", "-9", targetPID).Run()
				for _, p := range sibPIDs {
					_ = exec.Command("kill", "-9", p).Run()
				}
			})

			publishV2()
			if r := mgrB.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug", ForceCheck: true}); r.Action != toolchain.SyncStaged {
				t.Fatalf("%s: stage v2 = %+v", mode, r)
			}

			// Let target finish 6ms stdio close + exec(/bin/sleep), then release scans
			// so sibling is found holding BOTH stdin and stdout!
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

			alive := exec.Command("kill", "-0", targetPID).Run() == nil
			held := mgrA.IsAnyVersionInUse("java-debug")
			_, actErr := mgrB.ActivatePending("java-debug")
			st, stErr := mgrB.State("java-debug")
			if !alive {
				t.Fatalf("%s: target pid=%s died prematurely", mode, targetPID)
			}
			if !held {
				t.Fatalf("%s: P1-1 violated: alive=true but held=false (sibling on stdin+stdout cleared handoff!)", mode)
			}
			if !errors.Is(actErr, toolchain.ErrToolInUse) {
				t.Fatalf("%s: P1-1 violated: ActivatePending = %v, want ErrToolInUse", mode, actErr)
			}
			if stErr != nil || st.ActiveVersion != "1.0.0" {
				t.Fatalf("%s: P1-1 violated: ActiveVersion=%q (err=%v), want 1.0.0", mode, st.ActiveVersion, stErr)
			}
		})
	}

	// 2. Standalone Session: 1 sibling holding BOTH endpoints AND 2 siblings splitting endpoints.
	for _, split := range []bool{false, true} {
		name := "standalone-one-sibling-both"
		if split {
			name = "standalone-two-siblings-split"
		}
		t.Run(name, func(t *testing.T) {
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

			dir := t.TempDir()
			launcherBin, targetPIDFile, initSeenFile, sibPIDFiles := writeDualSiblingScenario(t, dir, split, false)

			var held atomic.Bool
			var releaseOnce sync.Once
			sess := lsp.NewSession(lsp.SessionOptions{
				Root:       dir,
				Spec:       lsp.ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}},
				Executable: launcherBin,
				Trusted:    func() bool { return true },
				AcquireResources: func() func() {
					held.Store(true)
					return func() { releaseOnce.Do(func() { held.Store(false) }) }
				},
			})
			t.Cleanup(func() { sess.ReleaseUnverifiableHandoff() })

			go func() { _, _ = sess.EnsureStarted(context.Background()) }()

			deadline := time.Now().Add(5 * time.Second)
			var targetPID string
			sibPIDs := make([]string, len(sibPIDFiles))
			for time.Now().Before(deadline) {
				if _, err := os.Stat(initSeenFile); err == nil {
					if b, err := os.ReadFile(targetPIDFile); err == nil {
						targetPID = strings.TrimSpace(string(b))
					}
					allSibs := true
					for i, f := range sibPIDFiles {
						if b, err := os.ReadFile(f); err == nil && strings.TrimSpace(string(b)) != "" {
							sibPIDs[i] = strings.TrimSpace(string(b))
						} else {
							allSibs = false
						}
					}
					if targetPID != "" && allSibs {
						break
					}
				}
				time.Sleep(10 * time.Millisecond)
			}
			if targetPID == "" {
				t.Fatalf("missing target pid (sibs=%v)", sibPIDs)
			}
			t.Cleanup(func() {
				_ = exec.Command("kill", "-9", targetPID).Run()
				for _, p := range sibPIDs {
					_ = exec.Command("kill", "-9", p).Run()
				}
			})

			time.Sleep(55 * time.Millisecond)
			releaseEnum()
			time.Sleep(80 * time.Millisecond)

			_ = sess.StopAsync(context.Background())
			time.Sleep(150 * time.Millisecond)

			if exec.Command("kill", "-0", targetPID).Run() != nil {
				t.Fatalf("%s: target pid=%s died prematurely", name, targetPID)
			}
			if !held.Load() {
				t.Fatalf("%s: P1-1 violated: alive=true but held=false", name)
			}
		})
	}

	// 3. Positive control: normal single-process server exit under !hasKernelTracker
	// releases refs cleanly and upgrades to v2 without manual handoff recovery.
	t.Run("positive-control-single-process-nokqueue", func(t *testing.T) {
		restoreTracker := procutil.SetDisableProcTrackerForTest(true)
		defer restoreTracker()

		mgrA, mgrB, publishV2 := setupRound18DualManagers(t, "1.0.0", "2.0.0")
		dir := t.TempDir()
		srvBin := filepath.Join(dir, "normal_lsp.sh")
		if err := os.WriteFile(srvBin, []byte("#!/bin/sh\nexec '"+pyBin+"' -c 'import time; time.sleep(10)'\n"), 0o755); err != nil {
			t.Fatal(err)
		}

		sess := lsp.NewSession(lsp.SessionOptions{
			Root:       dir,
			Spec:       lsp.ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}},
			Executable: srvBin,
			Trusted:    func() bool { return true },
			AcquireResources: func() func() {
				return mgrA.AcquireVersion("java-debug", "1.0.0")
			},
		})
		go func() { _, _ = sess.EnsureStarted(context.Background()) }()
		time.Sleep(80 * time.Millisecond)

		publishV2()
		if r := mgrB.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug", ForceCheck: true}); r.Action != toolchain.SyncStaged {
			t.Fatalf("stage v2 = %+v", r)
		}

		stopCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		sess.Stop(stopCtx)

		if mgrA.IsAnyVersionInUse("java-debug") {
			t.Fatal("positive control: single-process ref stayed held after Stop")
		}
		if st, err := mgrB.ActivatePending("java-debug"); err != nil || st.ActiveVersion != "2.0.0" {
			t.Fatalf("positive control: ActivatePending = (%+v, %v), want 2.0.0", st, err)
		}
	})

	// 4. Positive control on macOS: kqueue NOTE_TRACK enabled (hasKernelTracker==true)
	// tracks & kills BOTH target and sibling and upgrades cleanly to v2!
	if runtime.GOOS == "darwin" {
		t.Run("positive-control-darwin-kqueue-detached", func(t *testing.T) {
			mgrA, mgrB, publishV2 := setupRound18DualManagers(t, "1.0.0", "2.0.0")
			dir := t.TempDir()
			launcherBin, targetPIDFile, initSeenFile, sibPIDFiles := writeDualSiblingScenario(t, dir, false, false)

			sess := lsp.NewSession(lsp.SessionOptions{
				Root:       dir,
				Spec:       lsp.ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}},
				Executable: launcherBin,
				Trusted:    func() bool { return true },
				AcquireResources: func() func() {
					return mgrA.AcquireVersion("java-debug", "1.0.0")
				},
			})
			go func() { _, _ = sess.EnsureStarted(context.Background()) }()

			deadline := time.Now().Add(5 * time.Second)
			var targetPID, sibPID string
			for time.Now().Before(deadline) {
				if _, err := os.Stat(initSeenFile); err == nil {
					if b, err := os.ReadFile(targetPIDFile); err == nil {
						targetPID = strings.TrimSpace(string(b))
					}
					if b, err := os.ReadFile(sibPIDFiles[0]); err == nil {
						sibPID = strings.TrimSpace(string(b))
					}
					if targetPID != "" && sibPID != "" {
						break
					}
				}
				time.Sleep(10 * time.Millisecond)
			}
			if targetPID == "" || sibPID == "" {
				t.Fatalf("kqueue control missing pids target=%q sib=%q", targetPID, sibPID)
			}
			t.Cleanup(func() {
				_ = exec.Command("kill", "-9", targetPID).Run()
				_ = exec.Command("kill", "-9", sibPID).Run()
			})

			publishV2()
			if r := mgrB.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug", ForceCheck: true}); r.Action != toolchain.SyncStaged {
				t.Fatalf("kqueue control stage v2 = %+v", r)
			}

			stopCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			sess.Stop(stopCtx)

			if mgrA.IsAnyVersionInUse("java-debug") {
				t.Fatal("kqueue control: ref stayed held after kqueue-tracked detached teardown")
			}
			if st, err := mgrB.ActivatePending("java-debug"); err != nil || st.ActiveVersion != "2.0.0" {
				t.Fatalf("kqueue control: ActivatePending = (%+v, %v), want 2.0.0", st, err)
			}
		})
	}
}

// TestNineteenKillWindow verifies P1-2:
// Under !hasKernelTracker (no-kqueue), launcher stays ALIVE and forks a
// sibling-less detached (setsid, close_fds=True, NO FD 3, scrubbed session
// token) target that closes stdio ~55-60ms after Stop/Revoke starts while the
// 120ms pre-kill scan is blocked/times out! By the time root is killed and
// cmd.Wait() returns, POLLHUP is ALREADY set on stdio — yet because the
// pre-kill scan timed out while root/pipes were live, ProcessTree MUST preserve
// ProcessUnknown so BOTH Stop and Revoke keep v1 (0.52.0) held and prevent
// Manager B from activating 0.53.0 while the detached target is alive!
func TestNineteenKillWindow(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix no-kqueue P1-2 blocked pre-kill scan window test")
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

			// Block proc-table scans while Stop/Revoke runs SnapshotStdioBeforeKill
			// (causing its 120ms pre-kill scan to time out while root is alive!),
			// then release scans AFTER target closed stdio at ~58ms and root exited!
			blockScans := make(chan struct{})
			var releaseOnce sync.Once
			releaseScans := func() { releaseOnce.Do(func() { close(blockScans) }) }
			t.Cleanup(releaseScans)

			restoreEnum := procutil.SetProcTableEnumHookForTest(func(ctx context.Context) error {
				select {
				case <-blockScans:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			})
			defer restoreEnum()

			mgrA, mgrB, publishV2 := setupRound18DualManagers(t, "0.52.0", "0.53.0")
			dir := t.TempDir()
			targetPIDFile := filepath.Join(dir, "target_kw.pid")
			closeTriggerFile := filepath.Join(dir, "close_stdio.flag")

			// Double-forked sibling-less detached target with NO FD 3 (close_fds=True)
			// and scrubbed session token; waits for close_stdio.flag, sleeps 58ms,
			// closes (0, 1, 2) BEFORE the 120ms pre-kill scan times out, and execs /bin/sleep!
			targetScript := filepath.Join(dir, "target_kw.py")
			targetCode := fmt.Sprintf(`import os, time
pid = os.fork()
if pid > 0:
    os._exit(0)
os.setsid()
open(%q, "w").write(str(os.getpid()))
while not os.path.exists(%q):
    time.sleep(0.005)
time.sleep(0.058)
for fd in (0, 1, 2):
    try: os.close(fd)
    except OSError: pass
os.execve(%q, [%q, "1.8"], {})
`, targetPIDFile, closeTriggerFile, sleepBin, sleepBin)
			if err := os.WriteFile(targetScript, []byte(targetCode), 0o644); err != nil {
				t.Fatal(err)
			}

			launcherPy := filepath.Join(dir, "launcher_kw.py")
			launcherCode := fmt.Sprintf(`import os, subprocess, sys, time
clean_env = {k: v for k, v in os.environ.items() if k != "NATIVEIDEA_TOOL_SESSION_ID"}
subprocess.Popen(
    [sys.executable, %q],
    env=clean_env, stdin=sys.stdin, stdout=sys.stdout, stderr=sys.stderr,
    close_fds=True, start_new_session=True,
)
# Launcher stays ALIVE so Stop/Revoke runs SnapshotStdioBeforeKill while root is alive!
time.sleep(10.0)
`, targetScript)
			if err := os.WriteFile(launcherPy, []byte(launcherCode), 0o644); err != nil {
				t.Fatal(err)
			}
			launcherBin := filepath.Join(dir, "jdtls_kw.sh")
			if err := os.WriteFile(launcherBin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s'\n", pyBin, launcherPy)), 0o755); err != nil {
				t.Fatal(err)
			}

			var trusted atomic.Bool
			trusted.Store(true)
			var releaseRefFn func()
			var releaseRefOnce sync.Once
			sess := lsp.NewSession(lsp.SessionOptions{
				Root:       dir,
				Spec:       lsp.ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}},
				Executable: launcherBin,
				Trusted:    func() bool { return trusted.Load() },
				AcquireResources: func() func() {
					rel := mgrA.AcquireVersion("java-debug", "0.52.0")
					releaseRefFn = func() { releaseRefOnce.Do(rel) }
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
			var targetPID string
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
			t.Cleanup(func() {
				_ = exec.Command("kill", "-9", targetPID).Run()
			})

			publishV2()
			if r := mgrB.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug", ForceCheck: true}); r.Action != toolchain.SyncStaged {
				t.Fatalf("%s: stage v2 = %+v", mode, r)
			}

			// Trigger target's 58ms stdio close right as Stop/Revoke enters the blocked 120ms pre-kill scan!
			if err := os.WriteFile(closeTriggerFile, []byte("1"), 0o644); err != nil {
				t.Fatal(err)
			}
			if mode == "revoke" {
				trusted.Store(false)
				_ = sess.RevokeTrustAsync()
			} else {
				_ = sess.StopAsync(context.Background())
			}

			// Wait past the 120ms pre-kill scan timeout + root kill (target already closed stdio -> POLLHUP!),
			// then unblock scans and verify ProcessUnknown is STILL preserved!
			time.Sleep(220 * time.Millisecond)
			releaseScans()
			time.Sleep(150 * time.Millisecond)

			alive := exec.Command("kill", "-0", targetPID).Run() == nil
			held := mgrA.IsAnyVersionInUse("java-debug")
			_, actErr := mgrB.ActivatePending("java-debug")
			st, stErr := mgrB.State("java-debug")
			if !alive {
				t.Fatalf("%s: target pid=%s died before observation point", mode, targetPID)
			}
			if !held {
				t.Fatalf("%s: P1-2 violated: alive=true but held=false (pre-kill timeout did not preserve Unknown!)", mode)
			}
			if !errors.Is(actErr, toolchain.ErrToolInUse) {
				t.Fatalf("%s: P1-2 violated: ActivatePending = %v, want ErrToolInUse", mode, actErr)
			}
			if stErr != nil || st.ActiveVersion != "0.52.0" {
				t.Fatalf("%s: P1-2 violated: ActiveVersion=%q (err=%v), want 0.52.0 while target alive", mode, st.ActiveVersion, stErr)
			}
		})
	}

	// Positive control: unblocked clean pre-kill scan + normal single-process exit releases & upgrades to 0.53.0!
	t.Run("positive-control-unblocked-normal-exit", func(t *testing.T) {
		restoreTracker := procutil.SetDisableProcTrackerForTest(true)
		defer restoreTracker()

		mgrA, mgrB, publishV2 := setupRound18DualManagers(t, "0.52.0", "0.53.0")
		dir := t.TempDir()
		srvBin := filepath.Join(dir, "clean_lsp.sh")
		if err := os.WriteFile(srvBin, []byte("#!/bin/sh\nexec '"+pyBin+"' -c 'import time; time.sleep(10)'\n"), 0o755); err != nil {
			t.Fatal(err)
		}

		sess := lsp.NewSession(lsp.SessionOptions{
			Root:       dir,
			Spec:       lsp.ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}},
			Executable: srvBin,
			Trusted:    func() bool { return true },
			AcquireResources: func() func() {
				return mgrA.AcquireVersion("java-debug", "0.52.0")
			},
		})
		go func() { _, _ = sess.EnsureStarted(context.Background()) }()
		time.Sleep(80 * time.Millisecond)

		publishV2()
		if r := mgrB.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug", ForceCheck: true}); r.Action != toolchain.SyncStaged {
			t.Fatalf("stage v2 = %+v", r)
		}

		stopCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		sess.Stop(stopCtx)

		if mgrA.IsAnyVersionInUse("java-debug") {
			t.Fatal("positive control: ref stayed held after clean unblocked Stop")
		}
		if st, err := mgrB.ActivatePending("java-debug"); err != nil || st.ActiveVersion != "0.53.0" {
			t.Fatalf("positive control: ActivatePending = (%+v, %v), want 0.53.0", st, err)
		}
	})
}

// TestNineteenNoKqueueRound6P1_02GrandchildProcessTree runs
// TestAutoSyncRound6P1_02GrandchildProcessTreeAndSharedRefProtection with macOS
// kqueue explicitly disabled (simulating Linux !hasKernelTracker) so same-PGID
// grandchild teardown on RevokeTrust never deadlocks in session.go:1430!
func TestNineteenNoKqueueRound6P1_02GrandchildProcessTree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix no-kqueue Round-6 grandchild teardown test")
	}
	restore := procutil.SetDisableProcTrackerForTest(true)
	defer restore()

	TestAutoSyncRound6P1_02GrandchildProcessTreeAndSharedRefProtection(t)
}
