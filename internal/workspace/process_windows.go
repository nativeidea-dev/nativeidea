//go:build windows

package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

var (
	kernel32DLL                  = syscall.NewLazyDLL("kernel32.dll")
	procGenerateConsoleCtrlEvent = kernel32DLL.NewProc("GenerateConsoleCtrlEvent")
)

const windowsCtrlBreakEvent = 1

func useProcessGroup(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	procutil.HideWindow(cmd)
	cmd.SysProcAttr.CreationFlags |= syscall.CREATE_NEW_PROCESS_GROUP
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		return terminateWindowsProcessTree(cmd.Process)
	}
}

func useProcessGroupWithGrace(cmd *exec.Cmd, grace time.Duration) func() {
	if cmd == nil {
		return func() {}
	}
	procutil.HideWindow(cmd)
	cmd.SysProcAttr.CreationFlags |= syscall.CREATE_NEW_PROCESS_GROUP
	var mu sync.Mutex
	finished := false
	var forceTimer *time.Timer
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		pid := cmd.Process.Pid
		if pid <= 0 {
			return os.ErrProcessDone
		}
		if grace <= 0 {
			return terminateWindowsProcessTree(cmd.Process)
		}
		// Try sending CTRL_BREAK_EVENT to the child's process group first; with
		// CREATE_NO_WINDOW there is no shared console so this returns 0 and we
		// fall back immediately to killing the process tree without a popup.
		if r, _, _ := procGenerateConsoleCtrlEvent.Call(windowsCtrlBreakEvent, uintptr(uint32(pid))); r == 0 {
			return terminateWindowsProcessTree(cmd.Process)
		}
		mu.Lock()
		if !finished {
			proc := cmd.Process
			forceTimer = time.AfterFunc(grace, func() {
				mu.Lock()
				defer mu.Unlock()
				if !finished {
					_ = terminateWindowsProcessTree(proc)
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

func terminateWindowsProcessTree(proc *os.Process) error {
	if proc == nil {
		return os.ErrProcessDone
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	kill := procutil.CommandContext(ctx, "taskkill", "/T", "/F", "/PID", strconv.Itoa(proc.Pid))
	if err := kill.Run(); err == nil {
		return nil
	}
	if err := proc.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	return nil
}

// ForceKillProcess immediately terminates the Windows process tree rooted at pid.
// It refuses system or self PIDs and bounds taskkill with a timeout.
func ForceKillProcess(pid int) error {
	if pid <= 4 || pid == os.Getpid() {
		return fmt.Errorf("refusing to force-kill unsafe pid %d", pid)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	kill := procutil.CommandContext(ctx, "taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
	if err := kill.Run(); err == nil {
		return nil
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	if err := proc.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	return nil
}
