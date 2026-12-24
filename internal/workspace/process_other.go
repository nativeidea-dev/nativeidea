//go:build !unix && !windows

package workspace

import (
	"os"
	"os/exec"
	"time"
)

func useProcessGroup(*exec.Cmd) {}

func useProcessGroupWithGrace(*exec.Cmd, time.Duration) func() { return func() {} }

// ForceKillProcess immediately terminates pid on unsupported platforms via os.Process.Kill.
func ForceKillProcess(pid int) error {
	if pid <= 0 {
		return os.ErrProcessDone
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return proc.Kill()
}
