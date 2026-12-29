//go:build unix

package procutil

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestRound14P1_1LateObservationNeverReturnsProcessDead verifies P1-1:
// When a concurrent SnapshotDescendants merges a newly observed live
// (pid, startTime) descendant into ProcessTree while AliveStatusBounded (both
// unbounded and bounded 600ms) or KillBoundedConfirmed is mid-scan, and that
// child closes stdio and execs /bin/sleep:
//   - AliveStatus() / AliveStatusBounded(600ms) MUST re-check under lock and
//     NEVER return ProcessDead (returns ProcessAlive, or ProcessUnknown if the
//     bounded budget is already exhausted).
//   - KillBoundedConfirmed MUST NOT skip newly merged live descendants or
//     return confirmed=true while they are alive.
func TestRound14P1_1LateObservationNeverReturnsProcessDead(t *testing.T) {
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

	// Disable macOS kqueue tracker so macOS exercises the exact no-kqueue Linux path.
	restoreTracker := SetDisableProcTrackerForTest(true)
	defer restoreTracker()

	for _, tc := range []struct {
		name           string
		boundedTimeout time.Duration
		exhaustBudget  bool
	}{
		{name: "unbounded", boundedTimeout: 0, exhaustBudget: false},
		{name: "bounded-600ms", boundedTimeout: 600 * time.Millisecond, exhaustBudget: false},
		{name: "bounded-exhausted-fails-closed-unknown", boundedTimeout: 120 * time.Millisecond, exhaustBudget: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			childPIDFile := dir + "/child.pid"
			goForkFile := dir + "/go-fork"
			token := NewSessionToken()

			childCode := `import os, sys, time
pid_file, sleep_bin = sys.argv[1], sys.argv[2]
open(pid_file, "w").write(str(os.getpid()))
time.sleep(0.08)
for fd in (0, 1, 2):
    try:
        os.close(fd)
    except OSError:
        pass
os.execv(sleep_bin, [sleep_bin, "2.5"])
`
			launcherCode := `import os, subprocess, sys, time
go_file = sys.argv[4]
deadline = time.time() + 10.0
while not os.path.exists(go_file) and time.time() < deadline:
    time.sleep(0.01)
subprocess.Popen(
    [sys.executable, "-c", sys.argv[1], sys.argv[2], sys.argv[3]],
    close_fds=True, start_new_session=True,
)
sys.exit(0)
`
			cmd := exec.Command(pyBin, "-c", launcherCode, childCode, childPIDFile, sleepBin, goForkFile)
			ConfigureProcessGroup(cmd)
			cmd.Env = InjectSessionToken(os.Environ(), token)
			if err := cmd.Start(); err != nil {
				t.Fatalf("start launcher: %v", err)
			}
			pt := AttachProcessTreeWithOptions(cmd, nil, token)
			defer pt.Close()

			// Step 1: Pause AliveStatus's table/env scan AFTER AliveStatus copied an
			// empty descs map, while letting concurrent SnapshotDescendants run!
			// Specifically: let AliveStatus read the process table BEFORE the child
			// is forked (so liveProcs misses the child), then pause AliveStatus in
			// envp scan while launcher forks, SnapshotDescendants merges (childPID, startTime),
			// and child closes stdio & execs /bin/sleep!
			envEntered := make(chan struct{})
			releaseEnv := make(chan struct{})
			var envCall atomic.Int32
			var pauseEnv atomic.Bool
			pauseEnv.Store(true)
			restoreEnv := SetEnvEnumHookForTest(func(ctx context.Context) error {
				if pauseEnv.Load() && envCall.Add(1) == 1 {
					close(envEntered)
					if tc.exhaustBudget {
						// Sleep right up to (slightly past) the bounded deadline while
						// returning nil so AliveStatus reaches the lock re-check with
						// an exhausted budget!
						<-releaseEnv
						return nil
					}
					select {
					case <-releaseEnv:
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				return nil
			})
			defer restoreEnv()

			// Wait for launcher to be running, then kick off AliveStatus BEFORE fork!
			// Because launcher is still alive, wait for launcher to exit ONLY after
			// AliveStatus's initial root lookup? No: if root is alive, AliveStatus
			// returns ProcessAlive before scanning! So let's have launcher fork
			// AFTER root exits? Wait: launcher must fork BEFORE exiting, so we pause
			// AliveStatus's table scan while launcher is exiting!
			// Actually: let launcher fork a short intermediate helper, exit immediately,
			// and have the intermediate helper wait for goForkFile before exec'ing /bin/sleep?
			// Even cleaner: run AliveStatus right AFTER launcher exits while child
			// hasn't been observed yet, and pause AliveStatus's env scan (where
			// liveProcs already ran cleanly) while concurrent SnapshotDescendants
			// merges (childPID, startTime) and child execs /bin/sleep (whose envp
			// on macOS SIP is unreadable AND liveProcs didn't see the token)!
			if err := os.WriteFile(goForkFile, []byte("go"), 0o600); err != nil {
				t.Fatal(err)
			}
			_ = cmd.Wait()

			var childPID string
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				if b, err := os.ReadFile(childPIDFile); err == nil && strings.TrimSpace(string(b)) != "" {
					childPID = strings.TrimSpace(string(b))
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if childPID == "" {
				t.Fatal("child PID file never written")
			}
			t.Cleanup(func() { _ = exec.Command("kill", "-9", childPID).Run() })

			// Wait for child to exec /bin/sleep so its envp is stripped/hidden on macOS
			// and simulate AliveStatus's table scan returning empty (not yet tracked),
			// while a concurrent SnapshotDescendants merges (childPID, startTime)!
			// First capture real child startTime BEFORE child execs? Note child sleeps 80ms
			// before exec, so run SnapshotDescendants in a paused goroutine after AliveStatus
			// starts its scan!
			statusCh := make(chan AliveStatus, 1)
			go func() {
				if tc.boundedTimeout > 0 {
					statusCh <- pt.AliveStatusBounded(tc.boundedTimeout)
				} else {
					statusCh <- pt.AliveStatus()
				}
			}()

			select {
			case <-envEntered:
			case <-time.After(3 * time.Second):
				t.Fatal("AliveStatus never entered env enum hook")
			}

			// AliveStatus has already copied empty descs and finished listUnixProcsOS!
			// Now concurrently merge the live child (pid, startTime) via SnapshotDescendants!
			pauseEnv.Store(false)
			pt.SnapshotDescendants()

			// Wait for child to close stdio and exec /bin/sleep 2.5!
			if tc.exhaustBudget {
				time.Sleep(tc.boundedTimeout + 30*time.Millisecond)
			} else {
				time.Sleep(110 * time.Millisecond)
			}
			close(releaseEnv)

			st := <-statusCh
			if st == ProcessDead {
				t.Fatalf("%s: AliveStatus returned ProcessDead despite concurrent SnapshotDescendants merging live %s child pid=%s!", tc.name, sleepBin, childPID)
			}
			if tc.exhaustBudget {
				if st != ProcessUnknown && st != ProcessAlive {
					t.Fatalf("%s: expected ProcessUnknown or ProcessAlive on exhausted budget, got %v", tc.name, st)
				}
			} else if st != ProcessAlive {
				t.Fatalf("%s: expected ProcessAlive after late descendant merge, got %v", tc.name, st)
			}

			// Verify KillBoundedConfirmed kills the newly merged child cleanly and
			// does NOT report confirmed=true on the pass that had to signal it.
			confirmed, kErr := pt.KillBoundedConfirmed(600 * time.Millisecond)
			if kErr != nil {
				t.Fatalf("KillBoundedConfirmed error: %v", kErr)
			}
			if confirmed {
				t.Fatalf("KillBoundedConfirmed returned confirmed=true on pass that signaled live pid=%s", childPID)
			}
			killDeadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(killDeadline) {
				if exec.Command("kill", "-0", childPID).Run() != nil {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
			if exec.Command("kill", "-0", childPID).Run() == nil {
				t.Fatalf("child pid=%s survived KillBoundedConfirmed", childPID)
			}
			if finalSt := pt.AliveStatus(); finalSt != ProcessDead {
				t.Fatalf("AliveStatus after kill = %v, want ProcessDead", finalSt)
			}
		})
	}
}
