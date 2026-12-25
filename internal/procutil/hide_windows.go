//go:build windows

package procutil

import (
	"os/exec"
	"syscall"
)

// CreateNoWindow is the Win32 CREATE_NO_WINDOW process creation flag
// (0x08000000). On Windows 10 and Windows 11 (including when Windows Terminal
// is the default console host), CREATE_NO_WINDOW prevents console allocation
// when a GUI-subsystem parent spawns console-subsystem children (java.exe,
// git.exe, mvn, python, etc.) without setting STARTF_USESHOWWINDOW/SW_HIDE,
// so user-launched GUI applications (Go/NSGo/Fyne/Win32, Java Swing/JavaFX,
// Python Tkinter/PyQt, .NET WinForms/WPF) still show their main windows.
const CreateNoWindow uint32 = 0x08000000

// HideWindow configures cmd so spawning a non-PTY child process on Windows does
// not create a visible console or Windows Terminal window. It suppresses the
// console window strictly via CreationFlags |= CreateNoWindow and intentionally
// leaves SysProcAttr.HideWindow untouched (false by default) so child GUI
// applications are not hidden via STARTF_USESHOWWINDOW + SW_HIDE. Any existing
// SysProcAttr fields and CreationFlags (such as CREATE_NEW_PROCESS_GROUP) are
// preserved.
func HideWindow(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= CreateNoWindow
}
