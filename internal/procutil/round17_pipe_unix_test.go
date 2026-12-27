//go:build unix

package procutil

import (
	"context"
	"os"
	"os/exec"
	"runtime"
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
	holders, hErr := findProcsHoldingPipesOS(context.Background(), 0, "", outR, inW, nil)
	if hErr != nil {
		t.Fatalf("findProcsHoldingPipesOS error: %v", hErr)
	}
	if _, ok := holders[cmd.Process.Pid]; !ok {
		t.Fatalf("findProcsHoldingPipesOS did not match child pid=%d; got holders=%v", cmd.Process.Pid, holders)
	}
}
