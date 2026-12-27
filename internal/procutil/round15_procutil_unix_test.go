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

// TestFifteenPendingSample verifies P1-A:
//  1. SnapshotDescendants publishes verified parent-child links into ProcessTree
//     BEFORE slow environment scanning finishes, so a live child is immediately
//     visible to AliveStatus while env scanning is still blocked.
//  2. When an in-flight SnapshotDescendants is still scanning env for a detached
//     descendant whose parent already exited, AliveStatusBounded / KillBoundedConfirmed
//     MUST wait for the in-flight snapshot (within budget) or fail closed with
//     ProcessUnknown / confirmed=false on tight budget — NEVER falsely returning
//     ProcessDead / confirmed=true!
func TestFifteenPendingSample(t *testing.T) {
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

	restoreTracker := SetDisableProcTrackerForTest(true)
	defer restoreTracker()

	t.Run("parent-child-published-before-slow-env-scan", func(t *testing.T) {
		dir := t.TempDir()
		childPIDFile := dir + "/child.pid"
		token := NewSessionToken()

		launcherCode := `import os, subprocess, sys, time
p = subprocess.Popen([sys.argv[1], "3.0"], stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
open(sys.argv[2], "w").write(str(p.pid))
time.sleep(3.0)
`
		cmd := exec.Command(pyBin, "-c", launcherCode, sleepBin, childPIDFile)
		ConfigureProcessGroup(cmd)
		cmd.Env = InjectSessionToken(os.Environ(), token)
		if err := cmd.Start(); err != nil {
			t.Fatalf("start launcher: %v", err)
		}
		pt := AttachProcessTreeWithOptions(cmd, nil, token)
		defer func() {
			_ = pt.Kill()
			_ = cmd.Wait()
			_ = pt.Close()
		}()

		var childPID string
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if b, err := os.ReadFile(childPIDFile); err == nil && strings.TrimSpace(string(b)) != "" {
				childPID = strings.TrimSpace(string(b))
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if childPID == "" {
			t.Fatal("child pid missing")
		}
		t.Cleanup(func() { _ = exec.Command("kill", "-9", childPID).Run() })

		envEntered := make(chan struct{})
		releaseEnv := make(chan struct{})
		var envCalls atomic.Int32
		restoreEnv := SetEnvEnumHookForTest(func(ctx context.Context) error {
			if envCalls.Add(1) == 1 {
				close(envEntered)
				<-releaseEnv
			}
			return nil
		})
		defer restoreEnv()

		snapDone := make(chan struct{})
		go func() {
			defer close(snapDone)
			pt.SnapshotDescendants()
		}()

		select {
		case <-envEntered:
		case <-time.After(3 * time.Second):
			t.Fatal("SnapshotDescendants never entered env scan hook")
		}

		// Even while SnapshotDescendants is paused in slow env scan, parent-child
		// descendant MUST ALREADY be published in pt.descendants!
		pt.mu.Lock()
		descCount := len(pt.descendants)
		inFlight := pt.inFlightSnapshots
		pt.mu.Unlock()
		if descCount == 0 {
			close(releaseEnv)
			<-snapDone
			t.Fatal("expected parent-child descendant to be published BEFORE slow env scan!")
		}
		if inFlight != 1 {
			close(releaseEnv)
			<-snapDone
			t.Fatalf("inFlightSnapshots = %d, want 1", inFlight)
		}

		close(releaseEnv)
		<-snapDone
	})

	t.Run("inflight-snapshot-blocks-false-dead-and-returns-unknown-on-tight-budget", func(t *testing.T) {
		dir := t.TempDir()
		childPIDFile := dir + "/detached.pid"
		token := NewSessionToken()

		launcherCode := `import subprocess, sys
p = subprocess.Popen(
    [sys.executable, "-c", "import time; time.sleep(4.0)"],
    stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
    close_fds=True, start_new_session=True,
)
open(sys.argv[1], "w").write(str(p.pid))
sys.exit(0)
`
		cmd := exec.Command(pyBin, "-c", launcherCode, childPIDFile)
		ConfigureProcessGroup(cmd)
		cmd.Env = InjectSessionToken(os.Environ(), token)
		if err := cmd.Start(); err != nil {
			t.Fatalf("start launcher: %v", err)
		}
		pt := AttachProcessTreeWithOptions(cmd, nil, token)
		_ = cmd.Wait()
		defer func() {
			_ = pt.Kill()
			_ = pt.Close()
		}()

		var childPID string
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if b, err := os.ReadFile(childPIDFile); err == nil && strings.TrimSpace(string(b)) != "" {
				childPID = strings.TrimSpace(string(b))
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if childPID == "" {
			t.Fatal("detached child pid missing")
		}
		t.Cleanup(func() { _ = exec.Command("kill", "-9", childPID).Run() })

		// Pause the SnapshotDescendants env scan (call #1), while letting a
		// concurrent AliveStatusBounded's own env scan fail or simulate a
		// detached child whose env is only discovered by the in-flight snapshot.
		snapInEnv := make(chan struct{})
		releaseSnapEnv := make(chan struct{})
		var snapBlocked atomic.Bool
		snapBlocked.Store(true)
		var envCalls atomic.Int32
		restoreEnv := SetEnvEnumHookForTest(func(ctx context.Context) error {
			if snapBlocked.Load() && envCalls.Add(1) == 1 {
				close(snapInEnv)
				<-releaseSnapEnv
			}
			return nil
		})
		defer restoreEnv()

		snapDone := make(chan struct{})
		go func() {
			defer close(snapDone)
			pt.SnapshotDescendants()
		}()
		select {
		case <-snapInEnv:
		case <-time.After(3 * time.Second):
			t.Fatal("SnapshotDescendants never reached env hook")
		}
		snapBlocked.Store(false)

		// While SnapshotDescendants is in-flight, verify a tight-budget
		// AliveStatusBounded on a synthetic empty-token query (or real tree)
		// NEVER returns ProcessDead! To guarantee AliveStatusBounded reaches the
		// inFlightSnapshots check even before token scan, temporarily clear token
		// for AliveStatus check? Better: test with an empty-token ProcessTree
		// where SnapshotDescendants is in-flight on table scan!
		ptNoTok := &ProcessTree{
			pgid:        cmd.Process.Pid,
			rootStart:   pt.rootStart,
			descendants: make(map[int]trackedUnixDesc),
		}
		ptNoTok.beginSnapshot()

		// Tight 50ms budget while an in-flight snapshot is running -> MUST return ProcessUnknown (NEVER ProcessDead)!
		if st := ptNoTok.AliveStatusBounded(50 * time.Millisecond); st != ProcessUnknown {
			ptNoTok.endSnapshot()
			close(releaseSnapEnv)
			<-snapDone
			t.Fatalf("AliveStatusBounded(50ms) with inFlightSnapshots>0 = %v, want ProcessUnknown", st)
		}
		// Tight 50ms KillBoundedConfirmed with inFlightSnapshots>0 -> MUST return confirmed=false (NEVER true)!
		if confirmed, _ := ptNoTok.KillBoundedConfirmed(50 * time.Millisecond); confirmed {
			ptNoTok.endSnapshot()
			close(releaseSnapEnv)
			<-snapDone
			t.Fatal("KillBoundedConfirmed(50ms) returned confirmed=true while inFlightSnapshots>0!")
		}

		// Unbounded AliveStatus waits for the in-flight snapshot to publish the live descendant!
		unboundedCh := make(chan AliveStatus, 1)
		go func() {
			unboundedCh <- ptNoTok.AliveStatus()
		}()
		time.Sleep(40 * time.Millisecond)
		select {
		case st := <-unboundedCh:
			ptNoTok.endSnapshot()
			close(releaseSnapEnv)
			<-snapDone
			t.Fatalf("unbounded AliveStatus returned %v prematurely while inFlightSnapshots>0!", st)
		default:
		}

		// Publish the real live detached child and finish the in-flight snapshot!
		close(releaseSnapEnv)
		<-snapDone
		pt.mu.Lock()
		for pid, rec := range pt.descendants {
			ptNoTok.mu.Lock()
			ptNoTok.recordDescendantLocked(pid, rec.start, 1)
			ptNoTok.mu.Unlock()
		}
		pt.mu.Unlock()
		ptNoTok.endSnapshot()

		select {
		case st := <-unboundedCh:
			if st != ProcessAlive {
				t.Fatalf("unbounded AliveStatus after in-flight snapshot published live child = %v, want ProcessAlive", st)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("unbounded AliveStatus did not resume after in-flight snapshot completed")
		}

		if err := pt.Kill(); err != nil {
			t.Fatalf("pt.Kill: %v", err)
		}
		killDeadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(killDeadline) {
			if exec.Command("kill", "-0", childPID).Run() != nil {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("detached child pid=%s survived pt.Kill()", childPID)
	})
}
