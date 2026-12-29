//go:build unix

package procutil

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestRound12P1_DIndependentLeaderlessSleepNotAuthorizedForKill verifies P1-D:
// An independent short-lived /bin/sleep whose own group leader exited, paired
// with an hour-old stale root and mismatched token, MUST report Alive()==false
// AND MUST NOT be authorized for group SIGKILL (pgidBelongsToTree==false,
// KillGroupFastWithCode returns terminated==false, Kill leaves sleep alive)!
func TestRound12P1_DIndependentLeaderlessSleepNotAuthorizedForKill(t *testing.T) {
	sleepBin := "/bin/sleep"
	if _, err := os.Stat(sleepBin); err != nil {
		sleepBin, err = exec.LookPath("sleep")
		if err != nil {
			t.Skip("sleep binary required")
		}
	}

	dir := t.TempDir()
	sleepPIDFile := dir + "/sleep.pid"
	// Independent leader spawns same-PGID /bin/sleep 30 and exits immediately,
	// leaving an unrelated leaderless process group.
	leader := exec.Command("/bin/sh", "-c", "'"+sleepBin+"' 30 </dev/null >/dev/null 2>&1 & echo $! > '"+sleepPIDFile+"'; exit 0")
	ConfigureProcessGroup(leader)
	if err := leader.Start(); err != nil {
		t.Fatalf("start independent leader: %v", err)
	}
	leaderPID := leader.Process.Pid
	if err := leader.Wait(); err != nil {
		t.Fatalf("wait independent leader: %v", err)
	}

	var sleepPID string
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(sleepPIDFile); err == nil && strings.TrimSpace(string(b)) != "" {
			sleepPID = strings.TrimSpace(string(b))
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if sleepPID == "" {
		t.Fatal("independent sleep PID file not written")
	}
	t.Cleanup(func() {
		_ = exec.Command("kill", "-9", sleepPID).Run()
	})
	// Confirm independent sleep is alive and leader exited.
	if exec.Command("kill", "-0", sleepPID).Run() != nil {
		t.Fatalf("independent sleep pid=%s died prematurely", sleepPID)
	}

	// Construct a stale ProcessTree whose pgid happens to match leaderPID, with
	// an hour-old rootStart and mismatched token (ZERO verified ownership!).
	hourAgo := strconv.FormatFloat(float64(time.Now().Add(-time.Hour).Unix()), 'f', 6, 64)
	stale := &ProcessTree{
		pgid:         leaderPID,
		rootStart:    hourAgo,
		sessionToken: "mismatched-stale-token",
		descendants:  make(map[int]trackedUnixDesc),
	}

	if stale.Alive() {
		t.Fatal("stale ProcessTree wrongly reported Alive()==true for unrelated leaderless sleep")
	}
	terminated, err := stale.KillGroupFastWithCode(ProbeForceKillExitCode)
	if err != nil {
		t.Fatalf("KillGroupFastWithCode error: %v", err)
	}
	if terminated {
		t.Fatal("KillGroupFastWithCode wrongly authorized SIGKILL on unrelated leaderless PGID!")
	}
	if err := stale.Kill(); err != nil {
		t.Fatalf("stale.Kill error: %v", err)
	}
	time.Sleep(80 * time.Millisecond)
	if exec.Command("kill", "-0", sleepPID).Run() != nil {
		t.Fatalf("stale ProcessTree killed unrelated leaderless sleep pid=%s!", sleepPID)
	}
}

// TestRound12P1_CDelayedLauncherSetsidExecSleepTracked verifies P1-C:
// A launcher that sleeps 450ms (past early startup windows), spawns a detached
// setsid+close_fds=True child and exits, where the child closes stdio and execs
// /bin/sleep (Apple SIP on macOS), MUST remain tracked as ProcessAlive until
// /bin/sleep exits or is killed via pt.Kill().
func TestRound12P1_CDelayedLauncherSetsidExecSleepTracked(t *testing.T) {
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
	childPIDFile := dir + "/delayed-exec-sleep.pid"
	token := NewSessionToken()

	childCode := `import os, sys, time
pid_file, sleep_bin = sys.argv[1], sys.argv[2]
open(pid_file, "w").write(str(os.getpid()))
time.sleep(0.05)
for fd in (0, 1, 2):
    try:
        os.close(fd)
    except OSError:
        pass
os.execv(sleep_bin, [sleep_bin, "3.0"])
`
	launcherCode := `import subprocess, sys, time
time.sleep(0.45)
subprocess.Popen(
    [sys.executable, "-c", sys.argv[1], sys.argv[2], sys.argv[3]],
    close_fds=True, start_new_session=True,
)
sys.exit(0)
`
	cmd := exec.Command(pyBin, "-c", launcherCode, childCode, childPIDFile, sleepBin)
	ConfigureProcessGroup(cmd)
	cmd.Env = InjectSessionToken(os.Environ(), token)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start launcher: %v", err)
	}
	pt := AttachProcessTreeWithOptions(cmd, nil, token)
	defer pt.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("launcher wait: %v", err)
	}

	var childPID string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(childPIDFile); err == nil && strings.TrimSpace(string(b)) != "" {
			childPID = strings.TrimSpace(string(b))
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if childPID == "" {
		t.Fatal("delayed child never wrote PID")
	}
	t.Cleanup(func() { _ = exec.Command("kill", "-9", childPID).Run() })

	// Give child time to close stdio and exec into /bin/sleep 3.0!
	time.Sleep(200 * time.Millisecond)

	if st := pt.AliveStatus(); st != ProcessAlive {
		t.Fatalf("AliveStatus() while delayed exec'd %s child pid=%s is alive = %v, want ProcessAlive", sleepBin, childPID, st)
	}
	if err := pt.Kill(); err != nil {
		t.Fatalf("pt.Kill: %v", err)
	}
	killDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(killDeadline) {
		if exec.Command("kill", "-0", childPID).Run() != nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if exec.Command("kill", "-0", childPID).Run() == nil {
		t.Fatalf("delayed exec'd %s child pid=%s survived pt.Kill()!", sleepBin, childPID)
	}
	if st := pt.AliveStatus(); st != ProcessDead {
		t.Fatalf("AliveStatus() after killing delayed exec'd %s child = %v, want ProcessDead", sleepBin, st)
	}
}
