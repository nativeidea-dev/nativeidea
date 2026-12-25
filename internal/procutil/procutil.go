// Package procutil provides subprocess construction helpers that suppress stray
// console and Windows Terminal windows when spawning non-PTY child processes on
// Windows 10 and Windows 11.
package procutil

import (
	"context"
	"os/exec"
)

// Command returns an *exec.Cmd configured to run without creating a visible
// console or Windows Terminal window on Windows.
func Command(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	HideWindow(cmd)
	return cmd
}

// CommandContext returns an *exec.Cmd bound to ctx and configured to run
// without creating a visible console or Windows Terminal window on Windows.
func CommandContext(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	HideWindow(cmd)
	return cmd
}
