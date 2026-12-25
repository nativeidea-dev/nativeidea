//go:build windows

package procutil_test

import (
	"context"
	"os/exec"
	"syscall"
	"testing"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

func TestCommandSetsCreateNoWindowWithoutSWHide(t *testing.T) {
	t.Parallel()

	cmd := procutil.Command("cmd.exe", "/c", "echo", "ok")
	if cmd.SysProcAttr == nil {
		t.Fatal("expected non-nil SysProcAttr")
	}
	if cmd.SysProcAttr.CreationFlags&procutil.CreateNoWindow == 0 {
		t.Fatalf("expected CREATE_NO_WINDOW (0x%x) in CreationFlags, got 0x%x", procutil.CreateNoWindow, cmd.SysProcAttr.CreationFlags)
	}
	// SysProcAttr.HideWindow sets STARTF_USESHOWWINDOW + SW_HIDE, which hides
	// the main window of user-launched GUI applications on their first ShowWindow call.
	if cmd.SysProcAttr.HideWindow {
		t.Fatal("expected SysProcAttr.HideWindow == false so GUI child apps remain visible")
	}
}

func TestCommandContextSetsCreateNoWindowWithoutSWHide(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cmd := procutil.CommandContext(ctx, "java.exe", "-version")
	if cmd.SysProcAttr == nil {
		t.Fatal("expected non-nil SysProcAttr")
	}
	if cmd.SysProcAttr.CreationFlags&procutil.CreateNoWindow == 0 {
		t.Fatalf("expected CREATE_NO_WINDOW (0x%x) in CreationFlags, got 0x%x", procutil.CreateNoWindow, cmd.SysProcAttr.CreationFlags)
	}
	if cmd.SysProcAttr.HideWindow {
		t.Fatal("expected SysProcAttr.HideWindow == false so GUI child apps remain visible")
	}
}

func TestHideWindowPreservesExistingSysProcAttrAndCreationFlags(t *testing.T) {
	t.Parallel()

	cmd := exec.Command("java.exe", "-version")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags:    syscall.CREATE_NEW_PROCESS_GROUP,
		NoInheritHandles: true,
	}

	procutil.HideWindow(cmd)
	procutil.HideWindow(cmd) // idempotent

	if cmd.SysProcAttr.HideWindow {
		t.Fatal("expected HideWindow == false so GUI child apps remain visible")
	}
	if !cmd.SysProcAttr.NoInheritHandles {
		t.Fatal("expected existing NoInheritHandles == true to be preserved")
	}
	wantFlags := uint32(syscall.CREATE_NEW_PROCESS_GROUP) | procutil.CreateNoWindow
	if cmd.SysProcAttr.CreationFlags != wantFlags {
		t.Fatalf("CreationFlags = 0x%x, want 0x%x", cmd.SysProcAttr.CreationFlags, wantFlags)
	}
}
