//go:build windows

package procutil

import (
	"os/exec"
	"syscall"
)

// CreateNoWindow is the Win32 CREATE_NO_WINDOW process creation flag
// (0x08000000). On Windows 11 with Windows Terminal set as the default console
// host, SysProcAttr.HideWindow alone does not stop Windows Terminal from
// popping up a visible window when a GUI-subsystem parent spawns a console
// child; combining HideWindow with CREATE_NO_WINDOW prevents console allocation
// altogether on both Windows 10 and Windows 11.
const CreateNoWindow uint32 = 0x08000000

// HideWindow configures cmd so spawning a non-PTY child process on Windows does
// not pop up a console or Windows Terminal window. Any existing SysProcAttr
// fields and CreationFlags (such as CREATE_NEW_PROCESS_GROUP) are preserved.
func HideWindow(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= CreateNoWindow
}
