//go:build !unix && !windows

package procutil

import "os/exec"

type ProcessTree struct{}

func ConfigureProcessGroup(*exec.Cmd) {}

func AttachProcessTree(*exec.Cmd) *ProcessTree { return nil }

func (*ProcessTree) Kill() error { return nil }

func (*ProcessTree) Alive() bool { return false }

func (*ProcessTree) Close() error { return nil }

func KillProcessGroup(int) {}

func ProcessGroupAlive(int) bool { return false }
