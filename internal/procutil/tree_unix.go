//go:build unix

package procutil

import (
	"errors"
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

// ProcessTree tracks a spawned Unix process group for teardown and liveness checks.
type ProcessTree struct {
	pgid int
}

// AttachProcessTree binds a ProcessTree handle to an already-started cmd.
func AttachProcessTree(cmd *exec.Cmd) *ProcessTree {
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		return nil
	}
	return &ProcessTree{pgid: cmd.Process.Pid}
}

// Kill forcefully terminates the tracked Unix process group.
func (pt *ProcessTree) Kill() error {
	if pt == nil || pt.pgid <= 0 {
		return nil
	}
	err := syscall.Kill(-pt.pgid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

// Alive reports whether any process in the tracked Unix process group is still alive.
func (pt *ProcessTree) Alive() bool {
	if pt == nil || pt.pgid <= 0 {
		return false
	}
	return ProcessGroupAlive(pt.pgid)
}

// Close releases any OS resources held by ProcessTree (no-op on Unix).
func (pt *ProcessTree) Close() error { return nil }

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
	return err == nil || errors.Is(err, syscall.EPERM)
}
