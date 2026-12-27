package procutil

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

// TestRound10P1_4ConcurrentCloseAndSnapshotNoPanic verifies P1-4:
// Calling Close() concurrently with SnapshotDescendants(), Kill(), and
// AliveStatus() MUST NEVER panic (including Windows nil descHandles map race!).
func TestRound10P1_4ConcurrentCloseAndSnapshotNoPanic(t *testing.T) {
	dir := t.TempDir()
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("cmd", "/C", "ping -n 2 127.0.0.1 >nul")
	} else {
		p := filepath.Join(dir, "noop.sh")
		_ = os.WriteFile(p, []byte("#!/bin/sh\nsleep 0.2\n"), 0o755)
		cmd = exec.Command(p)
	}
	ConfigureProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start child: %v", err)
	}
	pt := AttachProcessTreeWithOptions(cmd, nil, NewSessionToken())
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pt.SnapshotDescendants()
			_ = pt.AliveStatus()
			_ = pt.Kill()
		}()
	}
	_ = pt.Close()
	wg.Wait()
	_ = cmd.Wait()
}
