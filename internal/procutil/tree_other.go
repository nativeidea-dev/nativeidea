//go:build !unix && !windows

package procutil

import "os/exec"

func ConfigureProcessGroup(*exec.Cmd) {}

func KillProcessGroup(int) {}

func ProcessGroupAlive(int) bool { return false }
