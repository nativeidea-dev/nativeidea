//go:build !unix && !windows

package workspace

import (
	"os/exec"
	"time"
)

func useProcessGroup(*exec.Cmd) {}

func useProcessGroupWithGrace(*exec.Cmd, time.Duration) func() { return func() {} }
