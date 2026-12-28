package workbench

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/sourcegraph/jsonrpc2"

	"github.com/nativeidea-dev/nativeidea/internal/gols"
	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/procutil"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

// TestTwentySibling verifies P1-1:
// Target reads initialize (v1 0.52.0), closes stdio, and retains EMPTY
// NATIVEIDEA_TOOL_SESSION_ID= (empty value, NOT omitted!), while a sibling
// holds BOTH stdout/stdin endpoints AND the real NATIVEIDEA_TOOL_SESSION_ID=<token>.
// Neither empty-value NATIVEIDEA_TOOL_SESSION_ID= NOR the sibling's token match
// may clear protection for the surviving target! After the sibling exits,
// target MUST still be alive, shared tool ref MUST remain held, and active
// version MUST remain 0.52.0 (Manager B ActivatePending == ErrToolInUse). Once
// the target exits, the ref MUST release automatically and activate 0.53.0!
func TestTwentySibling(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix no-kqueue P1-1 empty-session-token sibling-masking test")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}

	for _, mode := range []string{"sibling-both-token-clean-stop", "sibling-both-token-clean-revoke"} {
		t.Run(mode, func(t *testing.T) {
			restoreTracker := procutil.SetDisableProcTrackerForTest(true)
			defer restoreTracker()

			mgrA, mgrB, publishV2 := setupRound18DualManagers(t, "0.52.0", "0.53.0")
			dir := t.TempDir()
			targetPIDFile := filepath.Join(dir, "target.pid")
			sibPIDFile := filepath.Join(dir, "sibling.pid")
			initFile := filepath.Join(dir, "init.done")

			// Target: launched with EMPTY NATIVEIDEA_TOOL_SESSION_ID= (empty value,
			// NOT omitted!), double-forked detached, reads initialize from stdin,
			// closes stdio (0,1,2), and sleeps. Keeping sys.executable (non-SIP on
			// macOS) ensures KERN_PROCARGS2 / /proc/<pid>/environ is readable and
			// genuinely exercises empty-value NATIVEIDEA_TOOL_SESSION_ID= handling.
			targetScript := filepath.Join(dir, "target_empty_tok.py")
			targetCode := fmt.Sprintf(`import os, time
pid = os.fork()
if pid > 0:
    os._exit(0)
os.setsid()
# Read the initialize request line/bytes from stdin so target owns v1.
try:
    os.read(0, 4096)
except OSError:
    pass
open(%q, "w").write("ok")
open(%q, "w").write(str(os.getpid()))
for fd in (0, 1, 2):
    try:
        os.close(fd)
    except OSError:
        pass
time.sleep(15.0)
`, initFile, targetPIDFile)
			if err := os.WriteFile(targetScript, []byte(targetCode), 0o644); err != nil {
				t.Fatal(err)
			}

			// Sibling: holds BOTH stdin and stdout AND keeps the real token!
			sibScript := filepath.Join(dir, "sib_both_tok.py")
			sibCode := fmt.Sprintf(`import os, time
open(%q, "w").write(str(os.getpid()))
time.sleep(15.0)
`, sibPIDFile)
			if err := os.WriteFile(sibScript, []byte(sibCode), 0o644); err != nil {
				t.Fatal(err)
			}

			launcherPy := filepath.Join(dir, "launcher_sib.py")
			launcherCode := fmt.Sprintf(`import os, subprocess, sys, time
# Launch target with EMPTY NATIVEIDEA_TOOL_SESSION_ID= (empty value, NOT omitted!)
empty_tok_env = dict(os.environ)
empty_tok_env["NATIVEIDEA_TOOL_SESSION_ID"] = ""
subprocess.Popen(
    [sys.executable, %q],
    env=empty_tok_env, stdin=sys.stdin, stdout=sys.stdout, stderr=sys.stderr,
    close_fds=True, start_new_session=True,
)
# Launch sibling holding BOTH stdio endpoints AND real NATIVEIDEA_TOOL_SESSION_ID=<token>!
subprocess.Popen(
    [sys.executable, %q],
    stdin=sys.stdin, stdout=sys.stdout, stderr=sys.stderr,
    close_fds=True, start_new_session=True,
)
time.sleep(0.08)
sys.exit(0)
`, targetScript, sibScript)
			if err := os.WriteFile(launcherPy, []byte(launcherCode), 0o644); err != nil {
				t.Fatal(err)
			}
			launcherBin := filepath.Join(dir, "jdtls_sib.sh")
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
			var targetPID, sibPID string
			for time.Now().Before(deadline) {
				if _, err := os.Stat(initFile); err == nil {
					if b, err := os.ReadFile(targetPIDFile); err == nil && strings.TrimSpace(string(b)) != "" {
						targetPID = strings.TrimSpace(string(b))
					}
					if b, err := os.ReadFile(sibPIDFile); err == nil && strings.TrimSpace(string(b)) != "" {
						sibPID = strings.TrimSpace(string(b))
					}
					if targetPID != "" && sibPID != "" {
						break
					}
				}
				time.Sleep(15 * time.Millisecond)
			}
			if targetPID == "" || sibPID == "" {
				t.Fatalf("%s: missing pids target=%q sib=%q", mode, targetPID, sibPID)
			}
			t.Cleanup(func() {
				_ = exec.Command("kill", "-9", targetPID).Run()
				_ = exec.Command("kill", "-9", sibPID).Run()
			})

			publishV2()
			if r := mgrB.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug", ForceCheck: true}); r.Action != toolchain.SyncStaged {
				t.Fatalf("%s: stage v2 = %+v", mode, r)
			}

			var doneCh <-chan struct{}
			if strings.HasSuffix(mode, "-stop") {
				doneCh = sess.StopAsync(context.Background())
			} else {
				trusted.Store(false)
				doneCh = sess.RevokeTrustAsync()
			}

			// Wait until token-bearing sibling has been killed & exited.
			sibDeadDeadline := time.Now().Add(4 * time.Second)
			for time.Now().Before(sibDeadDeadline) && exec.Command("kill", "-0", sibPID).Run() == nil {
				time.Sleep(15 * time.Millisecond)
			}
			if exec.Command("kill", "-0", sibPID).Run() == nil {
				t.Fatalf("%s: expected token-bearing sibling pid=%s to be killed", mode, sibPID)
			}

			// Allow multiple AliveStatus checks after sibling exited.
			time.Sleep(250 * time.Millisecond)

			targetAlive := exec.Command("kill", "-0", targetPID).Run() == nil
			held := mgrA.IsAnyVersionInUse("java-debug")
			_, actErr := mgrB.ActivatePending("java-debug")
			st, stErr := mgrB.State("java-debug")
			if stErr != nil {
				t.Fatalf("%s: mgrB.State err = %v", mode, stErr)
			}
			if !targetAlive {
				t.Fatalf("%s: empty-token target pid=%s exited prematurely", mode, targetPID)
			}
			if !held || !errors.Is(actErr, toolchain.ErrToolInUse) || st.ActiveVersion != "0.52.0" {
				t.Fatalf("%s: P1-1 violated: target alive=%v, held=%v, actErr=%v, active=%q (want held=true, ErrToolInUse, active=0.52.0)",
					mode, targetAlive, held, actErr, st.ActiveVersion)
			}

			// Now terminate the target (NO manual ReleaseUnverifiableHandoff!) —
			// per-candidate (pid, startTime) tracking MUST auto-release the ref!
			_ = exec.Command("kill", "-9", targetPID).Run()
			select {
			case <-doneCh:
			case <-time.After(4 * time.Second):
				t.Fatalf("%s: teardown did not auto-release after empty-token target exited", mode)
			}
			if mgrA.IsAnyVersionInUse("java-debug") {
				t.Fatalf("%s: ref still held after empty-token target exited", mode)
			}
			if st2, err := mgrB.ActivatePending("java-debug"); err != nil || st2.ActiveVersion != "0.53.0" {
				t.Fatalf("%s: ActivatePending after target exit = (%+v, %v), want 0.53.0", mode, st2, err)
			}
		})
	}
}

// TestTwentyPark verifies P2-1:
// When two unrelated detached orphan PIDs cause ProcessUnknown during a
// no-kqueue handoff teardown, shared tool refs MUST remain held while either
// orphan PID is alive, and MUST release AUTOMATICALLY once both orphan PIDs
// exit (without permanent unverifiableExhausted parking or manual recovery!).
func TestTwentyPark(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix no-kqueue P2-1 per-candidate opaque auto-release test")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}
	sleepBin, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("sleep required")
	}

	restoreTracker := procutil.SetDisableProcTrackerForTest(true)
	defer restoreTracker()

	mgrA, mgrB, publishV2 := setupRound18DualManagers(t, "0.52.0", "0.53.0")
	dir := t.TempDir()
	childPIDFile := filepath.Join(dir, "child.pid")
	orphan1PIDFile := filepath.Join(dir, "orphan1.pid")
	orphan2PIDFile := filepath.Join(dir, "orphan2.pid")

	// Normal token-bearing detached child (inherits stdio & real token).
	childScript := filepath.Join(dir, "child_park.py")
	childCode := fmt.Sprintf(`import os, time
open(%q, "w").write(str(os.getpid()))
time.sleep(15.0)
`, childPIDFile)
	if err := os.WriteFile(childScript, []byte(childCode), 0o644); err != nil {
		t.Fatal(err)
	}
	launcherPy := filepath.Join(dir, "launcher_park.py")
	launcherCode := fmt.Sprintf(`import subprocess, sys, time
subprocess.Popen(
    [sys.executable, %q],
    stdin=sys.stdin, stdout=sys.stdout, stderr=sys.stderr,
    close_fds=True, start_new_session=True,
)
time.sleep(0.06)
sys.exit(0)
`, childScript)
	if err := os.WriteFile(launcherPy, []byte(launcherCode), 0o644); err != nil {
		t.Fatal(err)
	}
	launcherBin := filepath.Join(dir, "jdtls_park.sh")
	if err := os.WriteFile(launcherBin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s'\n", pyBin, launcherPy)), 0o755); err != nil {
		t.Fatal(err)
	}

	sess := lsp.NewSession(lsp.SessionOptions{
		Root:       dir,
		Spec:       lsp.ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}},
		Executable: launcherBin,
		Trusted:    func() bool { return true },
		AcquireResources: func() func() {
			return mgrA.AcquireVersion("java-debug", "0.52.0")
		},
	})
	t.Cleanup(func() { sess.ReleaseUnverifiableHandoff() })

	go func() { _, _ = sess.EnsureStarted(context.Background()) }()

	// Wait for the detached token-bearing child to start.
	deadline := time.Now().Add(5 * time.Second)
	var childPID string
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(childPIDFile); err == nil && strings.TrimSpace(string(b)) != "" {
			childPID = strings.TrimSpace(string(b))
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if childPID == "" {
		t.Fatal("detached child never started")
	}
	t.Cleanup(func() { _ = exec.Command("kill", "-9", childPID).Run() })

	// Spawn TWO unrelated double-forked orphan PIDs (ppid == 1, scrubbed env,
	// started >= rootStart) so AliveStatus sees two live opaque candidates!
	spawnOrphan := func(pidFile string) string {
		code := fmt.Sprintf(`import os
pid = os.fork()
if pid > 0:
    os._exit(0)
os.setsid()
for fd in (0, 1, 2):
    try:
        os.close(fd)
    except OSError:
        pass
open(%q, "w").write(str(os.getpid()))
os.execve(%q, [%q, "15"], {})
`, pidFile, sleepBin, sleepBin)
		cmd := exec.Command(pyBin, "-c", code)
		if err := cmd.Run(); err != nil {
			t.Fatalf("spawn unrelated orphan: %v", err)
		}
		waitEnd := time.Now().Add(4 * time.Second)
		for time.Now().Before(waitEnd) {
			if b, err := os.ReadFile(pidFile); err == nil && strings.TrimSpace(string(b)) != "" {
				return strings.TrimSpace(string(b))
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("unrelated orphan %s never wrote pid", pidFile)
		return ""
	}
	orphan1 := spawnOrphan(orphan1PIDFile)
	orphan2 := spawnOrphan(orphan2PIDFile)
	t.Cleanup(func() {
		_ = exec.Command("kill", "-9", orphan1).Run()
		_ = exec.Command("kill", "-9", orphan2).Run()
	})

	publishV2()
	if r := mgrB.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug", ForceCheck: true}); r.Action != toolchain.SyncStaged {
		t.Fatalf("stage v2 = %+v", r)
	}

	// Trigger StopAsync while both unrelated orphan PIDs are alive.
	doneCh := sess.StopAsync(context.Background())

	// Wait until session's own child is killed, then wait past multiple backoff
	// intervals (> 300ms — previously this permanently set unverifiableExhausted!).
	childDeadEnd := time.Now().Add(4 * time.Second)
	for time.Now().Before(childDeadEnd) && exec.Command("kill", "-0", childPID).Run() == nil {
		time.Sleep(15 * time.Millisecond)
	}
	time.Sleep(350 * time.Millisecond)

	// While both unrelated orphan PIDs are still alive, ref MUST stay held AND
	// neither unrelated orphan may have been killed!
	if exec.Command("kill", "-0", orphan1).Run() != nil || exec.Command("kill", "-0", orphan2).Run() != nil {
		t.Fatalf("unrelated orphan PIDs must NEVER be killed (orphan1=%s orphan2=%s)", orphan1, orphan2)
	}
	if !mgrA.IsAnyVersionInUse("java-debug") {
		t.Fatal("expected shared ref to remain held while unrelated opaque orphan PIDs are alive")
	}
	if _, err := mgrB.ActivatePending("java-debug"); !errors.Is(err, toolchain.ErrToolInUse) {
		t.Fatalf("ActivatePending while opaque orphans alive = %v, want ErrToolInUse", err)
	}

	// Kill orphan1 only -> orphan2 is STILL alive, so ref MUST STILL stay held!
	_ = exec.Command("kill", "-9", orphan1).Run()
	time.Sleep(250 * time.Millisecond)
	if !mgrA.IsAnyVersionInUse("java-debug") {
		t.Fatal("expected shared ref to remain held while second opaque orphan PID is still alive")
	}

	// Now kill orphan2 (WITHOUT calling ReleaseUnverifiableHandoff!) -> ref MUST
	// release AUTOMATICALLY!
	_ = exec.Command("kill", "-9", orphan2).Run()
	select {
	case <-doneCh:
	case <-time.After(4 * time.Second):
		t.Fatal("P2-1 violated: StopAsync stayed permanently parked after BOTH opaque orphan PIDs exited!")
	}
	if mgrA.IsAnyVersionInUse("java-debug") {
		t.Fatal("P2-1 violated: shared ref remained held after both opaque orphan PIDs exited")
	}
	if st, err := mgrB.ActivatePending("java-debug"); err != nil || st.ActiveVersion != "0.53.0" {
		t.Fatalf("ActivatePending after both orphans exited = (%+v, %v), want 0.53.0", st, err)
	}
}

// TestTwentyBoundary verifies P1-2:
// Launcher (root, still alive!) double-forks a detached target (intermediate
// parent already reaped -> ppid == 1); target reads initialize (v1 0.52.0) and
// closes stdio at ~57ms while scrubbing env. Pre-scan is released ON TIME at
// ~105ms (STRICTLY BEFORE the 150ms pre-scan timeout!) so pre-scan completes
// with err==nil and 0 pipe holders. Because pending handoff was registered
// BEFORE the first blocking scan and is NOT cleared by an on-time 0-holder
// pre-scan, BOTH Stop and Revoke MUST preserve held=true & active==0.52.0
// while target is alive, and auto-release once target exits!
func TestTwentyBoundary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix no-kqueue P1-2 on-time 0-holder pre-scan boundary test")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}
	sleepBin, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("sleep required")
	}

	for _, mode := range []string{"stop", "revoke"} {
		t.Run(mode, func(t *testing.T) {
			restoreTracker := procutil.SetDisableProcTrackerForTest(true)
			defer restoreTracker()

			mgrA, mgrB, publishV2 := setupRound18DualManagers(t, "0.52.0", "0.53.0")
			dir := t.TempDir()
			targetPIDFile := filepath.Join(dir, "target_bnd.pid")
			closeFlag := filepath.Join(dir, "close_bnd.flag")
			initFile := filepath.Join(dir, "init_bnd.done")

			var stopTriggered atomic.Bool
			var delayedOnce atomic.Bool
			restoreEnum := procutil.SetProcTableEnumHookForTest(func(ctx context.Context) error {
				// Delay ONLY the 150ms pre-kill SnapshotStdioBeforeKill scan by
				// ~105ms, triggering closeFlag right as the pre-scan begins so
				// target closes stdio at ~57ms while pre-scan STILL returns ON
				// TIME (< 150ms timeout!) with err==nil and 0 pipe holders!
				if stopTriggered.Load() {
					if dl, ok := ctx.Deadline(); ok && time.Until(dl) <= 165*time.Millisecond && delayedOnce.CompareAndSwap(false, true) {
						_ = os.WriteFile(closeFlag, []byte("go"), 0o644)
						timer := time.NewTimer(105 * time.Millisecond)
						defer timer.Stop()
						select {
						case <-timer.C:
							return nil
						case <-ctx.Done():
							return ctx.Err()
						}
					}
				}
				return nil
			})
			defer restoreEnum()

			targetScript := filepath.Join(dir, "target_bnd.py")
			targetCode := fmt.Sprintf(`import os, sys, time
pid = os.fork()
if pid > 0:
    os._exit(0)
os.setsid()
try:
    os.read(0, 4096)
except OSError:
    pass
open(%q, "w").write("ok")
open(%q, "w").write(str(os.getpid()))
while not os.path.exists(%q):
    time.sleep(0.005)
time.sleep(0.057)
for fd in (0, 1, 2):
    try:
        os.close(fd)
    except OSError:
        pass
os.execve(%q, [%q, "15"], {})
`, initFile, targetPIDFile, closeFlag, sleepBin, sleepBin)
			if err := os.WriteFile(targetScript, []byte(targetCode), 0o644); err != nil {
				t.Fatal(err)
			}

			launcherPy := filepath.Join(dir, "launcher_bnd.py")
			launcherCode := fmt.Sprintf(`import os, subprocess, sys, time
clean_env = {k: v for k, v in os.environ.items() if k != "NATIVEIDEA_TOOL_SESSION_ID"}
subprocess.Popen(
    [sys.executable, %q],
    env=clean_env, stdin=sys.stdin, stdout=sys.stdout, stderr=sys.stderr,
    close_fds=True, start_new_session=True,
)
# Root stays ALIVE while Stop/Revoke triggers SnapshotStdioBeforeKill!
time.sleep(15.0)
`, targetScript)
			if err := os.WriteFile(launcherPy, []byte(launcherCode), 0o644); err != nil {
				t.Fatal(err)
			}
			launcherBin := filepath.Join(dir, "jdtls_bnd.sh")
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
				if _, err := os.Stat(initFile); err == nil {
					if b, err := os.ReadFile(targetPIDFile); err == nil && strings.TrimSpace(string(b)) != "" {
						targetPID = strings.TrimSpace(string(b))
						break
					}
				}
				time.Sleep(15 * time.Millisecond)
			}
			if targetPID == "" {
				t.Fatalf("%s: double-forked target never started", mode)
			}
			t.Cleanup(func() { _ = exec.Command("kill", "-9", targetPID).Run() })

			publishV2()
			if r := mgrB.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug", ForceCheck: true}); r.Action != toolchain.SyncStaged {
				t.Fatalf("%s: stage v2 = %+v", mode, r)
			}

			stopTriggered.Store(true)

			var doneCh <-chan struct{}
			if mode == "stop" {
				doneCh = sess.StopAsync(context.Background())
			} else {
				trusted.Store(false)
				doneCh = sess.RevokeTrustAsync()
			}

			// Wait well past the 105ms on-time pre-scan + root kill + multiple AliveStatus checks.
			time.Sleep(450 * time.Millisecond)

			targetAlive := exec.Command("kill", "-0", targetPID).Run() == nil
			held := mgrA.IsAnyVersionInUse("java-debug")
			_, actErr := mgrB.ActivatePending("java-debug")
			st, stErr := mgrB.State("java-debug")
			if stErr != nil {
				t.Fatalf("%s: mgrB.State err = %v", mode, stErr)
			}
			if !targetAlive {
				t.Fatalf("%s: target pid=%s exited prematurely", mode, targetPID)
			}
			if !held || !errors.Is(actErr, toolchain.ErrToolInUse) || st.ActiveVersion != "0.52.0" {
				t.Fatalf("%s: P1-2 violated: target alive=%v, held=%v, actErr=%v, active=%q (want held=true, ErrToolInUse, active=0.52.0)",
					mode, targetAlive, held, actErr, st.ActiveVersion)
			}

			// Kill target -> ref MUST release automatically and activate 0.53.0!
			_ = exec.Command("kill", "-9", targetPID).Run()
			select {
			case <-doneCh:
			case <-time.After(4 * time.Second):
				t.Fatalf("%s: teardown did not auto-release after boundary target exited", mode)
			}
			if mgrA.IsAnyVersionInUse("java-debug") {
				t.Fatalf("%s: ref remained held after boundary target exited", mode)
			}
			if st2, err := mgrB.ActivatePending("java-debug"); err != nil || st2.ActiveVersion != "0.53.0" {
				t.Fatalf("%s: ActivatePending after target exit = (%+v, %v), want 0.53.0", mode, st2, err)
			}
		})
	}
}

// startMockGoRemoteClient creates an in-process JSON-RPC mock gopls server over
// net.Pipe() so P2-3 and P2-4 tests run deterministically on all OSes without
// requiring an external gopls binary.
func startMockGoRemoteClient(t *testing.T, remoteRoot string, onDiag func(gols.Diagnostics), onSymbols func(query string) []map[string]any) (*gols.Client, *jsonrpc2.Conn, context.CancelFunc) {
	t.Helper()
	owner, cancel := context.WithCancel(context.Background())
	clientSide, serverSide := net.Pipe()
	server := jsonrpc2.NewConn(context.Background(), jsonrpc2.NewBufferedStream(serverSide, jsonrpc2.VSCodeObjectCodec{}),
		jsonrpc2.HandlerWithError(func(_ context.Context, _ *jsonrpc2.Conn, req *jsonrpc2.Request) (any, error) {
			switch req.Method {
			case "initialize":
				return map[string]any{"capabilities": map[string]any{"positionEncoding": "utf-16"}}, nil
			case "workspace/symbol":
				if onSymbols != nil {
					return onSymbols(""), nil
				}
				return []map[string]any{}, nil
			case "shutdown":
				return nil, nil
			default:
				return nil, nil
			}
		}))
	t.Cleanup(func() {
		cancel()
		_ = server.Close()
		_ = clientSide.Close()
		_ = serverSide.Close()
	})
	client, err := gols.StartRemote(owner, remoteRoot, workspace.GoSettings{}, onDiag, clientSide)
	if err != nil {
		t.Fatalf("start mock remote gopls client: %v", err)
	}
	return client, server, cancel
}

// TestTwentySearchEverywhereRevokeClearsGoRemoteSymbols verifies P2-3:
//  1. Keeping the Search Everywhere query unchanged while revoking project trust
//     MUST immediately clear remote Go symbols!
//  2. An in-flight async workspace/symbol response returning AFTER trust is
//     revoked (or after Go session generation changes) MUST be discarded and
//     never written back to UI state!
func TestTwentySearchEverywhereRevokeClearsGoRemoteSymbols(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless test")
	}
	root := filepath.Join(t.TempDir(), "se-go-revoke")
	writeSearchFixture(t, root, "go.mod", "module example.com/serevoke\n\ngo 1.24\n")
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {}\n")

	const remoteRoot = "/srv/work/se-go-revoke"
	var gateMu sync.Mutex
	var symbolGate chan struct{}
	var symbolEntered chan struct{}

	mockSymbols := func(_ string) []map[string]any {
		gateMu.Lock()
		gate := symbolGate
		entered := symbolEntered
		gateMu.Unlock()
		if entered != nil {
			select {
			case entered <- struct{}{}:
			default:
			}
		}
		if gate != nil {
			<-gate
		}
		return []map[string]any{
			{
				"name":          "RemoteOnlyGoSymbol",
				"containerName": "pkg",
				"kind":          12, // Function
				"location": map[string]any{
					"uri": "file://" + remoteRoot + "/main.go",
					"range": map[string]any{
						"start": map[string]any{"line": 2, "character": 0},
						"end":   map[string]any{"line": 2, "character": 10},
					},
				},
			},
		}
	}

	client1, _, cancel1 := startMockGoRemoteClient(t, remoteRoot, nil, mockSymbols)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1240, 780))

	app.WaitFor("id:folder-entries", uiWait)
	app.Post(func() {
		w.openFile(w.project.Get().root, "main.go", false)
	})
	app.WaitFor("id:document-editor >> text:func main", uiWait)

	// Attach ready mock Go session gen-1 to the trusted project.
	app.Post(func() {
		tree := w.project.GetUntracked()
		ready := make(chan struct{})
		close(ready)
		sess := &goSession{
			gen:      tree.goSessionSeq.Add(1),
			ready:    ready,
			client:   client1,
			settings: make(chan workspace.GoSettings, 1),
			running:  core.NewSignal(w.cx, true),
			cancel:   cancel1,
		}
		tree.goService.Set(sess)
	})

	// 1. Open Search Everywhere -> Symbols tab -> query "RemoteOnlyGoSymbol"
	//    (not present in local files, ONLY from remote gopls!).
	app.Press("id:navigate.searchEverywhere")
	app.WaitFor(actionQuery, uiWait)
	app.Press("role:tab Symbols")
	app.Paste(actionQuery, core.PasteEvent{Text: "RemoteOnlyGoSymbol"})
	app.Advance(200 * time.Millisecond)
	app.WaitFor("role:option RemoteOnlyGoSymbol >> nth=0", uiWait)

	// Revoke project trust WITHOUT changing the Search Everywhere query string!
	app.Post(func() {
		w.setProjectTrust(w.project.GetUntracked().canonical, false, false)
	})
	app.WaitForGone("role:option RemoteOnlyGoSymbol >> nth=0", uiWait)

	// 2. Re-trust with a gated mock session gen-2, start an in-flight symbol
	//    query, revoke trust BEFORE the response arrives, then release the
	//    stale async response -> it MUST NOT be written back!
	client2, _, cancel2 := startMockGoRemoteClient(t, remoteRoot, nil, mockSymbols)
	gate := make(chan struct{})
	entered := make(chan struct{}, 1)
	gateMu.Lock()
	symbolGate = gate
	symbolEntered = entered
	gateMu.Unlock()
	t.Cleanup(func() {
		select {
		case <-gate:
		default:
			close(gate)
		}
	})

	app.Post(func() {
		tree := w.project.GetUntracked()
		w.setProjectTrust(tree.canonical, true, false)
		ready := make(chan struct{})
		close(ready)
		sess := &goSession{
			gen:      tree.goSessionSeq.Add(1),
			ready:    ready,
			client:   client2,
			settings: make(chan workspace.GoSettings, 1),
			running:  core.NewSignal(w.cx, true),
			cancel:   cancel2,
		}
		tree.goService.Set(sess)
		tree.goSessionGen.Update(func(n uint64) uint64 { return n + 1 })
	})
	app.Advance(200 * time.Millisecond)
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("in-flight workspace/symbol RPC never started")
	}

	// Revoke trust while RPC is still in flight, then release stale response.
	app.Post(func() {
		w.setProjectTrust(w.project.GetUntracked().canonical, false, false)
	})
	close(gate)
	app.Advance(200 * time.Millisecond)
	if app.Exists("role:option RemoteOnlyGoSymbol >> nth=0") {
		t.Fatal("P2-3 violated: stale async Go remote symbol was written back after trust revocation!")
	}
}

// TestTwentyGoProblemsDiagSeqResetsAcrossSessionGenerations verifies P2-4:
// After Go session gen-1 receives diagSeq=1,2,3 (setting lastSeq=3), restarting
// or re-trusting into gen-2 (fresh diagSeq starting at 1) MUST publish gen-2's
// first diagSeq=1 diagnostic instead of suppressing it against gen-1's lastSeq=3!
func TestTwentyGoProblemsDiagSeqResetsAcrossSessionGenerations(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless test")
	}
	root := filepath.Join(t.TempDir(), "go-diag-seq-gen")
	const src = "package main\n\nfunc main() { _ = badVar }\n"
	writeSearchFixture(t, root, "go.mod", "module example.com/diagseq\n\ngo 1.24\n")
	writeSearchFixture(t, root, "main.go", src)

	const remoteRoot = "/srv/work/go-diag-seq-gen"
	client1, _, cancel1 := startMockGoRemoteClient(t, remoteRoot, nil, nil)
	client2, _, cancel2 := startMockGoRemoteClient(t, remoteRoot, nil, nil)

	if err := client1.Synchronize(context.Background(), 1, map[string]string{"main.go": src}); err != nil {
		t.Fatalf("sync client1: %v", err)
	}
	if err := client2.Synchronize(context.Background(), 1, map[string]string{"main.go": src}); err != nil {
		t.Fatalf("sync client2: %v", err)
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1240, 780))

	app.WaitFor("id:folder-entries", uiWait)
	app.Post(func() {
		w.openFile(w.project.Get().root, "main.go", false)
	})
	app.WaitFor("id:document-editor >> text:badVar", uiWait)

	makeDiag := func(msg string) gols.Diagnostics {
		return gols.Diagnostics{
			URI: "file://" + remoteRoot + "/main.go",
			Items: []gols.Diagnostic{
				{
					Range:    gols.Range{Start: gols.Position{Line: 2, Character: 18}, End: gols.Position{Line: 2, Character: 24}},
					Severity: 1,
					Source:   "compiler",
					Message:  msg,
				},
			},
		}
	}

	// Attach gen-1 session and deliver 3 diagnostics (diagSeq = 1, 2, 3).
	var sess1 *goSession
	app.Post(func() {
		tree := w.project.GetUntracked()
		ready := make(chan struct{})
		close(ready)
		sess1 = &goSession{
			gen:      tree.goSessionSeq.Add(1),
			ready:    ready,
			client:   client1,
			settings: make(chan workspace.GoSettings, 1),
			running:  core.NewSignal(w.cx, true),
			cancel:   cancel1,
		}
		tree.goService.Set(sess1)
		w.receiveGoDiagnostics(tree, sess1, makeDiag("gen1-diag-1"))
		w.receiveGoDiagnostics(tree, sess1, makeDiag("gen1-diag-2"))
		w.receiveGoDiagnostics(tree, sess1, makeDiag("gen1-diag-3"))
	})

	app.WaitUntil(uiWait, func() bool {
		rep := w.project.GetUntracked().problems.reports.GetUntracked()["main.go"]
		return len(rep.items) == 1 && rep.items[0].Message == "gen1-diag-3"
	})

	// Simulate restart / re-trust into gen-2 (fresh diagSeq starting at 0 -> first
	// diagnostic has diagSeq=1, which is < gen-1's lastSeq=3!).
	// Intentionally test BOTH: direct session swap (relying on lastSeqGen) AND
	// trust revoke + re-trust reset!
	app.Post(func() {
		tree := w.project.GetUntracked()
		ready := make(chan struct{})
		close(ready)
		sess2 := &goSession{
			gen:      tree.goSessionSeq.Add(1),
			ready:    ready,
			client:   client2,
			settings: make(chan workspace.GoSettings, 1),
			running:  core.NewSignal(w.cx, true),
			cancel:   cancel2,
		}
		tree.goService.Set(sess2)
		w.receiveGoDiagnostics(tree, sess2, makeDiag("gen2-diag-1"))
	})

	app.WaitUntil(uiWait, func() bool {
		rep := w.project.GetUntracked().problems.reports.GetUntracked()["main.go"]
		return len(rep.items) == 1 && rep.items[0].Message == "gen2-diag-1"
	})

	// Also verify trust revocation + re-trust resets and publishes gen-3 diagSeq=1!
	client3, _, cancel3 := startMockGoRemoteClient(t, remoteRoot, nil, nil)
	if err := client3.Synchronize(context.Background(), 1, map[string]string{"main.go": src}); err != nil {
		t.Fatalf("sync client3: %v", err)
	}
	app.Post(func() {
		tree := w.project.GetUntracked()
		w.setProjectTrust(tree.canonical, false, false)
		w.setProjectTrust(tree.canonical, true, false)
		ready := make(chan struct{})
		close(ready)
		sess3 := &goSession{
			gen:      tree.goSessionSeq.Add(1),
			ready:    ready,
			client:   client3,
			settings: make(chan workspace.GoSettings, 1),
			running:  core.NewSignal(w.cx, true),
			cancel:   cancel3,
		}
		tree.goService.Set(sess3)
		w.receiveGoDiagnostics(tree, sess3, makeDiag("gen3-retrust-diag-1"))
	})

	app.WaitUntil(uiWait, func() bool {
		rep := w.project.GetUntracked().problems.reports.GetUntracked()["main.go"]
		return len(rep.items) == 1 && rep.items[0].Message == "gen3-retrust-diag-1"
	})
}
