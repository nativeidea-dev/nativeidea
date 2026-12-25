//go:build windows

package workspace

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

func TestUseProcessGroupSetsCreateNoWindowWithoutSWHide(t *testing.T) {
	t.Parallel()

	useProcessGroup(nil)

	cmd := exec.Command("java.exe", "-version")
	const extraFlag uint32 = 0x00000020 // NORMAL_PRIORITY_CLASS
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags:    extraFlag,
		NoInheritHandles: true,
	}

	useProcessGroup(cmd)

	if cmd.SysProcAttr == nil {
		t.Fatal("expected non-nil SysProcAttr")
	}
	// HideWindow must remain false (no STARTF_USESHOWWINDOW/SW_HIDE) so GUI child apps stay visible.
	if cmd.SysProcAttr.HideWindow {
		t.Fatal("expected HideWindow == false so GUI child apps remain visible")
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

// Regression test for GitHub Issue #111: useProcessGroupWithGrace previously
// set only CREATE_NEW_PROCESS_GROUP without CREATE_NO_WINDOW, causing Windows 11
// (Windows Terminal) to pop up an external console window when running Java and
// other managed tasks. It must set CREATE_NO_WINDOW while keeping HideWindow false
// so user-launched GUI apps remain visible.
func TestUseProcessGroupWithGraceSetsCreateNoWindowWithoutSWHide(t *testing.T) {
	t.Parallel()

	cleanupNil := useProcessGroupWithGrace(nil, time.Second)
	cleanupNil()

	cmd := procutil.Command("java.exe", "-version")
	const extraFlag uint32 = 0x00000020 // NORMAL_PRIORITY_CLASS
	cmd.SysProcAttr.CreationFlags |= extraFlag
	cmd.SysProcAttr.NoInheritHandles = true

	cleanup := useProcessGroupWithGrace(cmd, 2*time.Second)
	defer cleanup()

	if cmd.SysProcAttr == nil {
		t.Fatal("expected non-nil SysProcAttr")
	}
	if cmd.SysProcAttr.HideWindow {
		t.Fatal("expected HideWindow == false so GUI child apps remain visible")
	}
	if !cmd.SysProcAttr.NoInheritHandles {
		t.Fatal("expected existing NoInheritHandles to be preserved")
	}
	if cmd.SysProcAttr.CreationFlags&procutil.CreateNoWindow == 0 {
		t.Fatalf("expected CREATE_NO_WINDOW (0x%x) in CreationFlags, got 0x%x", procutil.CreateNoWindow, cmd.SysProcAttr.CreationFlags)
	}
	if cmd.SysProcAttr.CreationFlags&syscall.CREATE_NEW_PROCESS_GROUP == 0 {
		t.Fatalf("expected CREATE_NEW_PROCESS_GROUP in CreationFlags, got 0x%x", cmd.SysProcAttr.CreationFlags)
	}
	if cmd.SysProcAttr.CreationFlags&extraFlag == 0 {
		t.Fatalf("expected pre-existing flag 0x%x to be preserved in CreationFlags, got 0x%x", extraFlag, cmd.SysProcAttr.CreationFlags)
	}
	if cmd.Cancel == nil {
		t.Fatal("expected non-nil cmd.Cancel")
	}
}

func TestTerminateWindowsProcessTreeRejectsUnsafePIDs(t *testing.T) {
	t.Parallel()

	if err := terminateWindowsProcessTree(nil); !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("terminateWindowsProcessTree(nil) = %v, want os.ErrProcessDone", err)
	}
	for _, pid := range []int{0, 1, 4, os.Getpid()} {
		if err := terminateWindowsProcessTree(&os.Process{Pid: pid}); err == nil {
			t.Fatalf("terminateWindowsProcessTree(pid=%d) succeeded, want error", pid)
		}
	}
}

func TestNormalizeWindowsKillError(t *testing.T) {
	orig := isWindowsProcessExited
	t.Cleanup(func() { isWindowsProcessExited = orig })

	if err := normalizeWindowsKillError(1234, nil); err != nil {
		t.Fatalf("nil error normalized to %v", err)
	}
	if err := normalizeWindowsKillError(1234, os.ErrProcessDone); !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("ErrProcessDone normalized to %v", err)
	}

	isWindowsProcessExited = func(int) bool { return true }
	for _, rawErr := range []error{syscall.ERROR_ACCESS_DENIED, syscall.EINVAL} {
		if err := normalizeWindowsKillError(1234, rawErr); !errors.Is(err, os.ErrProcessDone) {
			t.Fatalf("exited pid with %v normalized to %v, want os.ErrProcessDone", rawErr, err)
		}
	}

	isWindowsProcessExited = func(int) bool { return false }
	for _, rawErr := range []error{syscall.ERROR_ACCESS_DENIED, syscall.EINVAL} {
		if err := normalizeWindowsKillError(1234, rawErr); !errors.Is(err, rawErr) {
			t.Fatalf("live pid with %v normalized to %v, want %v", rawErr, err, rawErr)
		}
	}
}
