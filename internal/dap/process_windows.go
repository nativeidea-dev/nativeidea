//go:build windows

package dap

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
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
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// Terminate the entire process tree on Windows so child debuggees do not leak,
	// without flashing a console or Windows Terminal window for taskkill itself.
	kill := procutil.CommandContext(ctx, "taskkill", "/T", "/F", "/PID", strconv.Itoa(proc.Pid))
	if err := kill.Run(); err == nil {
		return nil
	}
	if err := proc.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	return nil
}
