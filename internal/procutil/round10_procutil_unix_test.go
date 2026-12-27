//go:build unix

package procutil

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestRound10P1_3ArgvTokenNeverMatchedOrKilled verifies P1-3:
// An unrelated process whose argv contains NATIVEIDEA_TOOL_SESSION_ID=<token>
// (while its envp does NOT contain that token) MUST NEVER be matched by
// session-token scanning or killed by ProcessTree.Kill()!
func TestRound10P1_3ArgvTokenNeverMatchedOrKilled(t *testing.T) {
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}

	token := NewSessionToken()
	decoyArg := SessionEnvKey + "=" + token

	// Start an unrelated decoy process in its own process group whose ARGV
	// contains the exact token string, with NATIVEIDEA_TOOL_SESSION_ID absent from envp!
	decoy := exec.Command(pyBin, "-c", "import time; time.sleep(30)", decoyArg)
	ConfigureProcessGroup(decoy)
	cleanEnv := make([]string, 0, len(os.Environ()))
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, SessionEnvKey+"=") {
			cleanEnv = append(cleanEnv, kv)
		}
	}
	decoy.Env = cleanEnv
	if err := decoy.Start(); err != nil {
		t.Fatalf("start decoy: %v", err)
	}
	t.Cleanup(func() {
		KillProcessGroup(decoy.Process.Pid)
		_ = decoy.Wait()
	})
	time.Sleep(80 * time.Millisecond)

	// Start a short-lived target process carrying token in its REAL envp.
	target := exec.Command(pyBin, "-c", "import time; time.sleep(0.05)")
	ConfigureProcessGroup(target)
	target.Env = InjectSessionToken(cleanEnv, token)
	if err := target.Start(); err != nil {
		t.Fatalf("start target: %v", err)
	}
	pt := AttachProcessTreeWithOptions(target, nil, token)
	defer pt.Close()

	matches, err := FindProcsBySessionTokenForTest(context.Background(), token)
	if err != nil {
		t.Fatalf("FindProcsBySessionTokenForTest: %v", err)
	}
	for _, pid := range matches {
		if pid == decoy.Process.Pid {
			t.Fatalf("decoy process pid=%d with token ONLY in argv was wrongly matched as envp owner!", pid)
		}
	}

	_ = pt.Kill()
	_ = target.Wait()

	// Decoy process MUST STILL BE ALIVE!
	if exec.Command("kill", "-0", strconv.Itoa(decoy.Process.Pid)).Run() != nil {
		t.Fatalf("ProcessTree.Kill() killed unrelated decoy process pid=%d whose argv contained token!", decoy.Process.Pid)
	}
}

// TestRound10P1_3EnvEnumFailureReturnsUnknown verifies P1-3:
// When envp enumeration fails or times out, AliveStatus() MUST return
// ProcessUnknown (fail-closed) rather than ProcessDead!
func TestRound10P1_3EnvEnumFailureReturnsUnknown(t *testing.T) {
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}
	token := NewSessionToken()
	cmd := exec.Command(pyBin, "-c", "pass")
	ConfigureProcessGroup(cmd)
	cmd.Env = InjectSessionToken(os.Environ(), token)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pt := AttachProcessTreeWithOptions(cmd, nil, token)
	defer pt.Close()
	_ = cmd.Wait()

	restore := SetEnvEnumHookForTest(func(ctx context.Context) error {
		return errors.New("simulated envp enumeration timeout")
	})
	defer restore()

	if st := pt.AliveStatus(); st != ProcessUnknown {
		t.Fatalf("AliveStatus() on env enum failure = %v, want ProcessUnknown", st)
	}
	if !pt.Alive() {
		t.Fatal("Alive() must fail closed (true) on ProcessUnknown")
	}
}

// TestRound10P1_4ReusedPGIDNotKilledByStaleProcessTree verifies P1-4:
// If a ProcessTree's original root has exited and its PGID now belongs to an
// unrelated process group (different startTime), Kill() and KillGroupFast()
// MUST NOT signal or kill the unrelated process group!
func TestRound10P1_4ReusedPGIDNotKilledByStaleProcessTree(t *testing.T) {
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}

	unrelated := exec.Command(pyBin, "-c", "import time; time.sleep(30)")
	ConfigureProcessGroup(unrelated)
	if err := unrelated.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		KillProcessGroup(unrelated.Process.Pid)
		_ = unrelated.Wait()
	})
	time.Sleep(60 * time.Millisecond)

	// Construct a stale ProcessTree whose pgid happens to equal unrelated's PID
	// (simulating PGID reuse) with a completely different recorded rootStart!
	stale := &ProcessTree{
		pgid:        unrelated.Process.Pid,
		rootStart:   "0.000001-stale-previous-process",
		descendants: make(map[int]trackedUnixDesc),
	}

	terminated, err := stale.KillGroupFastWithCode(ProbeForceKillExitCode)
	if err != nil {
		t.Fatalf("KillGroupFastWithCode error: %v", err)
	}
	if terminated {
		t.Fatal("KillGroupFastWithCode claimed it terminated a recycled PGID!")
	}
	if err := stale.Kill(); err != nil {
		t.Fatalf("stale.Kill error: %v", err)
	}
	time.Sleep(60 * time.Millisecond)

	if exec.Command("kill", "-0", strconv.Itoa(unrelated.Process.Pid)).Run() != nil {
		t.Fatalf("stale ProcessTree killed unrelated recycled PGID pid=%d!", unrelated.Process.Pid)
	}
	if st := stale.AliveStatus(); st != ProcessDead {
		t.Fatalf("stale ProcessTree AliveStatus on recycled PGID = %v, want ProcessDead", st)
	}
}

// TestRound11P1_3ChildExecIntoSleepStaysTrackedUntilExit verifies P1-3:
// When a detached child that was tracked via SnapshotDescendants closes stdio
// and execs into a system binary (/bin/sleep — Apple SIP on macOS, whose
// KERN_PROCARGS2 env is hidden), ProcessTree MUST preserve the tracked
// (pid, startTime), report ProcessAlive while sleep is running, and kill it
// cleanly on Kill().
func TestRound11P1_3ChildExecIntoSleepStaysTrackedUntilExit(t *testing.T) {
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

	dir := t.TempDir()
	childPIDFile := dir + "/exec-sleep.pid"
	goFile := dir + "/trigger-exec"
	token := NewSessionToken()

	childCode := `import os, sys, time
pid_file, go_file, sleep_bin = sys.argv[1], sys.argv[2], sys.argv[3]
open(pid_file, "w").write(str(os.getpid()))
deadline = time.time() + 10.0
while not os.path.exists(go_file) and time.time() < deadline:
    time.sleep(0.02)
for fd in (0, 1, 2):
    try:
        os.close(fd)
    except OSError:
        pass
os.execv(sleep_bin, [sleep_bin, "2.5"])
`
	launcherCode := `import subprocess, sys
subprocess.Popen(
    [sys.executable, "-c", sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4]],
    close_fds=True, start_new_session=True,
)
sys.exit(0)
`
	cmd := exec.Command(pyBin, "-c", launcherCode, childCode, childPIDFile, goFile, sleepBin)
	ConfigureProcessGroup(cmd)
	cmd.Env = InjectSessionToken(os.Environ(), token)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start launcher: %v", err)
	}
	pt := AttachProcessTreeWithOptions(cmd, nil, token)
	defer pt.Close()
	_ = cmd.Wait()

	// Wait for detached child to write its PID, then snapshot descendants BEFORE exec!
	var childPIDStr string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(childPIDFile); err == nil && strings.TrimSpace(string(b)) != "" {
			childPIDStr = strings.TrimSpace(string(b))
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if childPIDStr == "" {
		t.Fatal("detached child never wrote PID")
	}
	t.Cleanup(func() { _ = exec.Command("kill", "-9", childPIDStr).Run() })

	pt.SnapshotDescendants()

	// Now let child close stdio and exec into /bin/sleep 2.5!
	if err := os.WriteFile(goFile, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)

	// Child is now /bin/sleep 2.5 (same PID + same startTime): MUST still be Alive!
	if st := pt.AliveStatus(); st != ProcessAlive {
		t.Fatalf("AliveStatus() while tracked child exec'd into %s = %v, want ProcessAlive", sleepBin, st)
	}

	// Kill MUST terminate the /bin/sleep child cleanly!
	if err := pt.Kill(); err != nil {
		t.Fatalf("pt.Kill: %v", err)
	}
	killDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(killDeadline) {
		if exec.Command("kill", "-0", childPIDStr).Run() != nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if exec.Command("kill", "-0", childPIDStr).Run() == nil {
		t.Fatalf("exec'd %s child pid=%s survived pt.Kill()!", sleepBin, childPIDStr)
	}
	if st := pt.AliveStatus(); st != ProcessDead {
		t.Fatalf("AliveStatus() after killing exec'd %s child = %v, want ProcessDead", sleepBin, st)
	}
}

// TestRound11P1_3UnrelatedEPERMNeverFailsEnvScan verifies P1-3:
// Scanning process environments on a live Unix host where PID 1 / root
// processes return EPERM MUST ignore those unrelated PIDs and succeed without
// returning a scan error that would hang cleanup.
func TestRound11P1_3UnrelatedEPERMNeverFailsEnvScan(t *testing.T) {
	token := NewSessionToken()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	matches, err := FindProcsBySessionTokenForTest(ctx, token)
	if err != nil {
		t.Fatalf("FindProcsBySessionTokenForTest failed on unrelated system PIDs: %v", err)
	}
	if len(matches) != 0 {
		t.Fatalf("unexpected matches for unused token: %v", matches)
	}
}
