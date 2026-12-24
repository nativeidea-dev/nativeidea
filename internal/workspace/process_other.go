//go:build !unix && !windows

package workspace

import (
	"fmt"
	"os"
	"os/exec"
	"time"
)

func useProcessGroup(*exec.Cmd) {}

func useProcessGroupWithGrace(*exec.Cmd, time.Duration) func() { return func() {} }

// ForceKillProcess immediately terminates pid on unsupported platforms via os.Process.Kill.
func ForceKillProcess(pid int) error {
	if pid <= 1 || pid == os.Getpid() {
		return fmt.Errorf("refusing to force-kill unsafe pid %d", pid)
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return proc.Kill()
}
