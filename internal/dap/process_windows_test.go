//go:build windows

package dap

import (
	"os/exec"
	"syscall"
	"testing"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

func TestConfigureAdapterProcessGroupHidesWindowAndPreservesFlags(t *testing.T) {
	t.Parallel()

	configureAdapterProcessGroup(nil)

	cmd := exec.Command("java-debug-adapter")
	const extraFlag uint32 = 0x00000020 // NORMAL_PRIORITY_CLASS
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags:    extraFlag,
		NoInheritHandles: true,
	}

	configureAdapterProcessGroup(cmd)

	if cmd.SysProcAttr == nil {
		t.Fatal("expected non-nil SysProcAttr")
	}
	if !cmd.SysProcAttr.HideWindow {
		t.Fatal("expected HideWindow == true")
	}
	if !cmd.SysProcAttr.NoInheritHandles {
		t.Fatal("expected existing NoInheritHandles to be preserved")
	}
	wantFlags := extraFlag | uint32(syscall.CREATE_NEW_PROCESS_GROUP) | procutil.CreateNoWindow
	if cmd.SysProcAttr.CreationFlags != wantFlags {
		t.Fatalf("CreationFlags = 0x%x, want 0x%x", cmd.SysProcAttr.CreationFlags, wantFlags)
	}
	if cmd.Cancel == nil {
		t.Fatal("expected non-nil cmd.Cancel")
	}
}
