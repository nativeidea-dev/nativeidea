//go:build windows

package workspace

import "syscall"

var (
	kernel32ConsoleDLL  = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleOutCP = kernel32ConsoleDLL.NewProc("GetConsoleOutputCP")
	procGetACP          = kernel32ConsoleDLL.NewProc("GetACP")
)

func platformFallbackConsoleEncoding() string {
	var consoleCP, acp uint32
	if procGetConsoleOutCP.Find() == nil {
		r, _, _ := procGetConsoleOutCP.Call()
		consoleCP = uint32(r)
	}
	if consoleCP == 0 && procGetACP.Find() == nil {
		r, _, _ := procGetACP.Call()
		acp = uint32(r)
	}
	return ResolveWindowsCodePage(consoleCP, acp)
}
