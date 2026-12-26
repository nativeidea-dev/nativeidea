//go:build unix

package procutil

import (
	"os/exec"
	"syscall"
)

// ConfigureProcessGroup puts cmd into its own process group so teardown can
// terminate the entire spawned process tree (including grandchildren that
// inherit stdio/stderr pipes).
func ConfigureProcessGroup(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

// KillProcessGroup forcefully terminates the Unix process group led by pgid.
func KillProcessGroup(pgid int) {
	if pgid <= 0 {
		return
	}
	_ = syscall.Kill(-pgid, syscall.SIGKILL)
}

// ProcessGroupAlive reports whether any process in Unix process group pgid is
// still alive.
func ProcessGroupAlive(pgid int) bool {
	if pgid <= 0 {
		return false
	}
	err := syscall.Kill(-pgid, 0)
	return err == nil || err == syscall.EPERM
}
