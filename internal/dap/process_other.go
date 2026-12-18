//go:build !unix && !windows

package dap

import (
	"os/exec"
	"time"
)

func configureAdapterProcessGroup(*exec.Cmd) {}

func terminateAdapterProcessGroup(cmd *exec.Cmd, _ time.Duration) func() {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	return func() {}
}
