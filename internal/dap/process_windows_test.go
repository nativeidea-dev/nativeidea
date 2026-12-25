//go:build windows

package dap

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"testing"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

func TestConfigureAdapterProcessGroupSetsCreateNoWindowWithoutSWHide(t *testing.T) {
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
	// HideWindow must remain false (no STARTF_USESHOWWINDOW/SW_HIDE) so GUI debuggees stay visible.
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

func TestTerminateWindowsAdapterTreeRejectsUnsafePIDs(t *testing.T) {
	t.Parallel()

	if err := terminateWindowsAdapterTree(nil); !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("terminateWindowsAdapterTree(nil) = %v, want os.ErrProcessDone", err)
	}
	for _, pid := range []int{0, 1, 4, os.Getpid()} {
		if err := terminateWindowsAdapterTree(&os.Process{Pid: pid}); err == nil {
			t.Fatalf("terminateWindowsAdapterTree(pid=%d) succeeded, want error", pid)
		}
	}
}

func TestNormalizeWindowsAdapterKillError(t *testing.T) {
	orig := isWindowsAdapterExited
	t.Cleanup(func() { isWindowsAdapterExited = orig })

	if err := normalizeWindowsAdapterKillError(1234, nil); err != nil {
		t.Fatalf("nil error normalized to %v", err)
	}
	if err := normalizeWindowsAdapterKillError(1234, os.ErrProcessDone); !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("ErrProcessDone normalized to %v", err)
	}

	isWindowsAdapterExited = func(int) bool { return true }
	for _, rawErr := range []error{syscall.ERROR_ACCESS_DENIED, syscall.EINVAL} {
		if err := normalizeWindowsAdapterKillError(1234, rawErr); !errors.Is(err, os.ErrProcessDone) {
			t.Fatalf("exited pid with %v normalized to %v, want os.ErrProcessDone", rawErr, err)
		}
	}

	isWindowsAdapterExited = func(int) bool { return false }
	for _, rawErr := range []error{syscall.ERROR_ACCESS_DENIED, syscall.EINVAL} {
		if err := normalizeWindowsAdapterKillError(1234, rawErr); !errors.Is(err, rawErr) {
			t.Fatalf("live pid with %v normalized to %v, want %v", rawErr, err, rawErr)
		}
	}
}
