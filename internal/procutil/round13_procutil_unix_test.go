//go:build unix

package procutil

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestRound13P1_01StalePreForkSnapshotNeverErasesNewerExecSleepDescendant verifies P1-01:
// When an early pre-fork snapshot pauses out-of-lock while the launcher forks a
// detached setsid+close_fds child that closes stdio and execs /bin/sleep (and a
// newer snapshot records its (pid, startTime)), releasing the stale pre-fork
// snapshot MUST NOT erase the newer descendant identity!
func TestRound13P1_01StalePreForkSnapshotNeverErasesNewerExecSleepDescendant(t *testing.T) {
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
	childPIDFile := dir + "/child.pid"
	goForkFile := dir + "/go-fork"
	token := NewSessionToken()

	childCode := `import os, sys, time
pid_file, sleep_bin = sys.argv[1], sys.argv[2]
open(pid_file, "w").write(str(os.getpid()))
time.sleep(0.06)
for fd in (0, 1, 2):
    try:
        os.close(fd)
    except OSError:
        pass
os.execv(sleep_bin, [sleep_bin, "3.0"])
`
	launcherCode := `import os, subprocess, sys, time
go_file = sys.argv[4]
deadline = time.time() + 10.0
while not os.path.exists(go_file) and time.time() < deadline:
    time.sleep(0.015)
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

	// Pause the FIRST table-enum call (pre-fork!) while letting all subsequent scans pass.
	staleEntered := make(chan struct{})
	releaseStale := make(chan struct{})
	var callNum atomic.Int32
	restore := SetProcTableEnumHookForTest(func(ctx context.Context) error {
		if callNum.Add(1) == 1 {
			close(staleEntered)
			<-releaseStale
		}
		return nil
	})
	defer restore()

	staleDone := make(chan struct{})
	go func() {
		defer close(staleDone)
		pt.SnapshotDescendants()
	}()
	<-staleEntered

	// Now let launcher fork the detached child and exit, wait for child to exec /bin/sleep!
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
		time.Sleep(15 * time.Millisecond)
	}
	if childPID == "" {
		t.Fatal("child PID file never written")
	}
	t.Cleanup(func() { _ = exec.Command("kill", "-9", childPID).Run() })

	// Newer snapshot records (childPID, startTime) before exec completes (and kqueue on macOS).
	pt.SnapshotDescendants()
	time.Sleep(150 * time.Millisecond)

	// Now release the STALE pre-fork snapshot! It MUST NOT erase childPID!
	close(releaseStale)
	<-staleDone

	if st := pt.AliveStatus(); st != ProcessAlive {
		t.Fatalf("stale pre-fork snapshot erased live exec'd %s child pid=%s: AliveStatus=%v, want ProcessAlive", sleepBin, childPID, st)
	}

	if err := pt.Kill(); err != nil {
		t.Fatalf("pt.Kill: %v", err)
	}
	killDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(killDeadline) {
		if exec.Command("kill", "-0", childPID).Run() != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if exec.Command("kill", "-0", childPID).Run() == nil {
		t.Fatalf("exec'd %s child pid=%s survived pt.Kill()", sleepBin, childPID)
	}
	if st := pt.AliveStatus(); st != ProcessDead {
		t.Fatalf("AliveStatus after Kill = %v, want ProcessDead", st)
	}
}

// TestRound13P1_01DirectVerifyKeepsLiveDescendantOnTableOmission verifies P1-01:
// Even when a newer snapshot's process table omits a live tracked descendant,
// mergeSnapshot MUST verify that PID directly via per-PID kernel lookup before
// deleting and keep it tracked when confirmed alive!
func TestRound13P1_01DirectVerifyKeepsLiveDescendantOnTableOmission(t *testing.T) {
	sleepBin := "/bin/sleep"
	if _, err := os.Stat(sleepBin); err != nil {
		sleepBin, err = exec.LookPath("sleep")
		if err != nil {
			t.Skip("sleep binary required")
		}
	}
	cmd := exec.Command(sleepBin, "10")
	ConfigureProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	t.Cleanup(func() {
		_ = exec.Command("kill", "-9", strconv.Itoa(pid)).Run()
		_ = cmd.Wait()
	})
	info, ok, err := lookupUnixProc(pid)
	if err != nil || !ok {
		t.Fatalf("lookupUnixProc(%d) failed: ok=%v err=%v", pid, ok, err)
	}

	pt := &ProcessTree{
		pgid:        pid + 99999,
		rootStart:   "1.000000",
		descendants: map[int]trackedUnixDesc{pid: {start: info.start, observedSeq: 1}},
		snapSeq:     1,
	}
	// Pass a NEWER snapSeq (2 > 1) with an EMPTY procs table!
	// Direct per-PID verification MUST see pid is still alive and KEEP it tracked!
	pt.mergeSnapshot(2, map[int]unixProcInfo{}, nil)

	pt.mu.Lock()
	_, stillTracked := pt.descendants[pid]
	pt.mu.Unlock()
	if !stillTracked {
		t.Fatalf("mergeSnapshot blindly deleted live descendant pid=%d omitted from table instead of verifying per-PID!", pid)
	}
}
