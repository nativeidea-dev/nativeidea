//go:build windows

package procutil

import (
	"os/exec"
	"strconv"
	"syscall"
)

const createNewProcessGroup uint32 = 0x00000200

// ConfigureProcessGroup puts cmd into its own Windows process group while
// preserving HideWindow console suppression flags.
func ConfigureProcessGroup(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= createNewProcessGroup
}

// KillProcessGroup forcefully terminates pid and all descendant processes on
// Windows using taskkill /T /F.
func KillProcessGroup(pid int) {
	if pid <= 0 {
		return
	}
	killCmd := Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
	_ = killCmd.Run()
}

// ProcessGroupAlive returns false on Windows once cmd.Wait() has completed
// after taskkill /T /F.
func ProcessGroupAlive(int) bool {
	return false
}
