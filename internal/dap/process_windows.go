//go:build windows

package dap

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

var isWindowsAdapterExited = windowsAdapterProcessExited

const (
	windowsProcessQueryLimitedInformation = 0x1000
	windowsStillActive                    = 259
	windowsErrorInvalidParameter          = syscall.Errno(87)
)

func configureAdapterProcessGroup(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	procutil.HideWindow(cmd)
	cmd.SysProcAttr.CreationFlags |= syscall.CREATE_NEW_PROCESS_GROUP
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		return terminateWindowsAdapterTree(cmd.Process)
	}
}

func terminateAdapterProcessGroup(cmd *exec.Cmd, _ time.Duration) func() {
	if cmd == nil || cmd.Process == nil {
		return func() {}
	}
	_ = terminateWindowsAdapterTree(cmd.Process)
	return func() {}
}

func terminateWindowsAdapterTree(proc *os.Process) error {
	if proc == nil {
		return os.ErrProcessDone
	}
	if proc.Pid <= 4 || proc.Pid == os.Getpid() {
		return fmt.Errorf("refusing to terminate unsafe pid %d", proc.Pid)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// Terminate the entire process tree on Windows so child debuggees do not leak,
	// without flashing a console or Windows Terminal window for taskkill itself.
	kill := procutil.CommandContext(ctx, "taskkill", "/T", "/F", "/PID", strconv.Itoa(proc.Pid))
	if err := kill.Run(); err == nil {
		return nil
	}
	return normalizeWindowsAdapterKillError(proc.Pid, proc.Kill())
}

func normalizeWindowsAdapterKillError(pid int, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, os.ErrProcessDone) {
		return os.ErrProcessDone
	}
	if errors.Is(err, syscall.ERROR_ACCESS_DENIED) || errors.Is(err, syscall.EINVAL) {
		if isWindowsAdapterExited(pid) {
			return os.ErrProcessDone
		}
	}
	return err
}

func windowsAdapterProcessExited(pid int) bool {
	if pid <= 0 {
		return true
	}
	h, err := syscall.OpenProcess(windowsProcessQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return errors.Is(err, windowsErrorInvalidParameter)
	}
	defer syscall.CloseHandle(h)
	var exitCode uint32
	if err := syscall.GetExitCodeProcess(h, &exitCode); err != nil {
		return false
	}
	return exitCode != windowsStillActive
}
