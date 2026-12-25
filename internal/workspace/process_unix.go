//go:build unix

package workspace

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

func useProcessGroup(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}

func useProcessGroupWithGrace(cmd *exec.Cmd, grace time.Duration) func() {
	if cmd == nil {
		return func() {}
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	var mu sync.Mutex
	finished := false
	var forceTimer *time.Timer
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		pid := cmd.Process.Pid
		if grace <= 0 {
			err := syscall.Kill(-pid, syscall.SIGKILL)
			if errors.Is(err, syscall.ESRCH) {
				return os.ErrProcessDone
			}
			return err
		}
		if err := syscall.Kill(-pid, syscall.SIGINT); err != nil {
			if errors.Is(err, syscall.ESRCH) {
				return os.ErrProcessDone
			}
			return err
		}
		mu.Lock()
		if !finished {
			forceTimer = time.AfterFunc(grace, func() {
				mu.Lock()
				defer mu.Unlock()
				if !finished {
					_ = syscall.Kill(-pid, syscall.SIGKILL)
				}
			})
		}
		mu.Unlock()
		return nil
	}
	return func() {
		mu.Lock()
		finished = true
		if forceTimer != nil {
			forceTimer.Stop()
		}
		mu.Unlock()
	}
}

// ForceKillProcess immediately terminates pid (preferring its process group).
// It refuses invalid, system, or self/process-group PIDs to prevent collateral SIGKILL.
func ForceKillProcess(pid int) error {
	if pid <= 1 || pid == os.Getpid() || pid == syscall.Getpgrp() {
		return fmt.Errorf("refusing to force-kill unsafe pid %d", pid)
	}
	err := syscall.Kill(-pid, syscall.SIGKILL)
	if err == nil {
		return nil
	}
	// When pid is not a process group leader, Kill(-pid) returns ESRCH; fall back to killing pid directly.
	if err2 := syscall.Kill(pid, syscall.SIGKILL); err2 != nil {
		if errors.Is(err2, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err2
	}
	return nil
}
