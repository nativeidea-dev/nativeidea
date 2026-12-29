//go:build unix

package procutil

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"testing"
	"time"
)

func TestRound17PipeFDReceiverIdentification(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("darwin/linux kernel pipe-FD identification test")
	}
	sleepBin := "/bin/sleep"
	if _, err := os.Stat(sleepBin); err != nil {
		var lErr error
		sleepBin, lErr = exec.LookPath("sleep")
		if lErr != nil {
			t.Skip("sleep required")
		}
	}
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer inW.Close()
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		t.Fatal(err)
	}
	defer outR.Close()

	cmd := exec.Command(sleepBin, "5")
	cmd.Stdin = inR
	cmd.Stdout = outW
	if err := cmd.Start(); err != nil {
		inR.Close()
		outW.Close()
		t.Fatal(err)
	}
	_ = inR.Close()
	_ = outW.Close()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	time.Sleep(30 * time.Millisecond)
	selfPID := os.Getpid()
	selfPPID := os.Getppid()

	holders, hErr := findProcsHoldingPipesOS(context.Background(), 0, "", outR, inW, nil)
	if hErr != nil {
		t.Fatalf("findProcsHoldingPipesOS error: %v", hErr)
	}
	if _, ok := holders.outHolders[cmd.Process.Pid]; !ok {
		t.Fatalf("findProcsHoldingPipesOS did not match child outW pid=%d; got out=%v in=%v", cmd.Process.Pid, holders.outHolders, holders.inHolders)
	}
	if _, ok := holders.inHolders[cmd.Process.Pid]; !ok {
		t.Fatalf("findProcsHoldingPipesOS did not match child inR pid=%d; got out=%v in=%v", cmd.Process.Pid, holders.outHolders, holders.inHolders)
	}
	if _, bad := holders.outHolders[selfPID]; bad {
		t.Fatalf("findProcsHoldingPipesOS matched os.Getpid()=%d!", selfPID)
	}
	if _, bad := holders.inHolders[selfPID]; bad {
		t.Fatalf("findProcsHoldingPipesOS matched os.Getpid()=%d in inHolders!", selfPID)
	}
	if selfPPID > 1 {
		if _, bad := holders.outHolders[selfPPID]; bad {
			t.Fatalf("findProcsHoldingPipesOS matched os.Getppid()=%d!", selfPPID)
		}
		if _, bad := holders.inHolders[selfPPID]; bad {
			t.Fatalf("findProcsHoldingPipesOS matched os.Getppid()=%d in inHolders!", selfPPID)
		}
	}

	// Self-owned anonymous pipe (both ends held ONLY by os.Getpid()!) must
	// NEVER return os.Getpid(), os.Getppid(), or any Linux thread TID of our
	// own process in either fast or full pipe-peer discovery!
	selfR, selfW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer selfR.Close()
	defer selfW.Close()

	// Exercise fast neighborhood probe directly around selfPID - 1 so
	// selfPID and any Go runtime OS thread TIDs near selfPID are scanned!
	probeBase := selfPID - 1
	if probeBase <= 1 {
		probeBase = 2
	}
	fastHolders, fErr := findProcsHoldingPipesFastOS(context.Background(), probeBase, "", selfR, selfW)
	if fErr != nil {
		t.Fatalf("findProcsHoldingPipesFastOS error: %v", fErr)
	}
	if len(fastHolders.outHolders) != 0 || len(fastHolders.inHolders) != 0 {
		t.Fatalf("findProcsHoldingPipesFastOS matched self-owned pipe holders out=%v in=%v (selfPID=%d)", fastHolders.outHolders, fastHolders.inHolders, selfPID)
	}
	fullHolders, fullErr := findProcsHoldingPipesOS(context.Background(), 0, "", selfR, selfW, nil)
	if fullErr != nil {
		t.Fatalf("findProcsHoldingPipesOS error on self pipe: %v", fullErr)
	}
	if len(fullHolders.outHolders) != 0 || len(fullHolders.inHolders) != 0 {
		t.Fatalf("findProcsHoldingPipesOS matched self-owned pipe holders out=%v in=%v (selfPID=%d)", fullHolders.outHolders, fullHolders.inHolders, selfPID)
	}
}

// TestRound17SelfAndParentPIDNeverTrackedOrKilled verifies the hard Unix
// defense-in-depth invariant: recordDescendantLocked MUST reject PID <= 1,
// os.Getpid(), and os.Getppid(), and ProcessTree.Kill / KillGroupFast /
// KillMainFast / KillProcessGroup MUST NEVER signal os.Getpid(), os.Getppid(),
// or our own process group (syscall.Getpgrp())!
func TestRound17SelfAndParentPIDNeverTrackedOrKilled(t *testing.T) {
	selfPID := os.Getpid()
	selfPPID := os.Getppid()
	selfPGID := syscall.Getpgrp()

	selfInfo, selfOK, err := lookupUnixProc(selfPID)
	if err != nil || !selfOK || selfInfo.start == "" {
		t.Fatalf("lookupUnixProc(self=%d) = (%+v, %v, %v)", selfPID, selfInfo, selfOK, err)
	}

	// 1. recordDescendantLocked MUST refuse self, parent, and PID <= 1.
	guardTree := &ProcessTree{
		pgid:        99999999,
		rootStart:   selfInfo.start,
		descendants: make(map[int]trackedUnixDesc),
	}
	guardTree.mu.Lock()
	for _, forbidden := range []int{0, 1, selfPID, selfPPID} {
		if guardTree.recordDescendantLocked(forbidden, selfInfo.start, 1) {
			guardTree.mu.Unlock()
			t.Fatalf("recordDescendantLocked accepted forbidden pid=%d", forbidden)
		}
	}
	if len(guardTree.descendants) != 0 {
		guardTree.mu.Unlock()
		t.Fatalf("expected empty descendants after forbidden inserts, got %v", guardTree.descendants)
	}
	guardTree.mu.Unlock()

	// 2. Adversarial ProcessTrees pointing directly at selfPID, selfPPID, and
	// selfPGID (both as root and pre-seeded in descendants!) MUST NEVER kill us!
	cases := []struct {
		name string
		pt   *ProcessTree
	}{
		{
			name: "root-is-selfPID",
			pt: &ProcessTree{
				pgid:        selfPID,
				rootStart:   selfInfo.start,
				descendants: map[int]trackedUnixDesc{selfPID: {start: selfInfo.start, observedSeq: 1}},
			},
		},
		{
			name: "root-is-selfPGID",
			pt: &ProcessTree{
				pgid:        selfPGID,
				rootStart:   selfInfo.start,
				descendants: map[int]trackedUnixDesc{selfPID: {start: selfInfo.start, observedSeq: 1}, selfPGID: {start: selfInfo.start, observedSeq: 1}},
			},
		},
		{
			name: "descendant-is-selfPID-and-selfPPID",
			pt: &ProcessTree{
				pgid:      99999998,
				rootStart: selfInfo.start,
				descendants: map[int]trackedUnixDesc{
					selfPID:  {start: selfInfo.start, observedSeq: 1},
					selfPPID: {start: selfInfo.start, observedSeq: 1},
					selfPGID: {start: selfInfo.start, observedSeq: 1},
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if term, kErr := tc.pt.KillMainFastWithCode(ProbeForceKillExitCode); term || kErr != nil {
				t.Fatalf("KillMainFastWithCode on protected target = (%v, %v), want (false, nil)", term, kErr)
			}
			if term, kErr := tc.pt.KillGroupFastWithCode(ProbeForceKillExitCode); term || kErr != nil {
				t.Fatalf("KillGroupFastWithCode on protected target = (%v, %v), want (false, nil)", term, kErr)
			}
			if err := tc.pt.Kill(); err != nil {
				t.Fatalf("Kill on protected target returned unexpected error: %v", err)
			}
		})
	}

	// 3. Direct KillProcessGroup on our own PGID / selfPID / selfPPID MUST be a no-op!
	KillProcessGroup(selfPGID)
	KillProcessGroup(selfPID)
	if selfPPID > 1 {
		KillProcessGroup(selfPPID)
	}
}
