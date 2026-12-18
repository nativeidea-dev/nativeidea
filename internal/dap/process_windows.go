//go:build windows

package dap

import (
	"os/exec"
	"strconv"
	"time"
)

func configureAdapterProcessGroup(*exec.Cmd) {}

func terminateAdapterProcessGroup(cmd *exec.Cmd, _ time.Duration) func() {
	if cmd == nil || cmd.Process == nil {
		return func() {}
	}
	pid := strconv.Itoa(cmd.Process.Pid)
	// Terminate the entire process tree on Windows so child debuggees do not leak.
	_ = exec.Command("taskkill", "/T", "/F", "/PID", pid).Run()
	_ = cmd.Process.Kill()
	return func() {}
}
