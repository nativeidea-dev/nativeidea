//go:build !unix && !windows

package procutil

import (
	"context"
	"os"
	"os/exec"
	"time"
)

func PipeHasLiveWriter(*os.File) bool { return false }

func PipeHasLiveReader(*os.File) bool { return false }

type SentinelPipe struct{}

func PrepareSentinel(*exec.Cmd) *SentinelPipe { return nil }

func (*SentinelPipe) CloseOnStartError() {}

func SetProcessEnumHookForTest(func(context.Context)) func() { return func() {} }

func SetProcTableEnumHookForTest(func(context.Context) error) func() { return func() {} }

func SetEnvEnumHookForTest(func(context.Context) error) func() { return func() {} }

func SetDisableProcTrackerForTest(bool) func() { return func() {} }

func ExitWasNormalNonZero(err error) bool { return err != nil }

func ExitWasSignaledByKill(error) bool { return false }

func ExitWasProbeForceKill(error) bool { return false }

type ProcessTree struct{}

func ConfigureProcessGroup(*exec.Cmd) {}

func AttachProcessTree(*exec.Cmd) *ProcessTree { return nil }

func AttachProcessTreeWithSentinel(*exec.Cmd, *SentinelPipe) *ProcessTree { return nil }

func AttachProcessTreeWithOptions(*exec.Cmd, *SentinelPipe, string) *ProcessTree { return nil }

func (*ProcessTree) SnapshotDescendants() {}

func (*ProcessTree) SnapshotTableDescendants() {}

func (*ProcessTree) SnapshotTableDescendantsBounded(context.Context) error { return nil }

func (*ProcessTree) SnapshotUnreapedTableDescendants(context.Context) error { return nil }

func WaitExitedNoReap(int) bool { return false }

func (*ProcessTree) MarkDetachedPipeHandoff() {}

func (*ProcessTree) RegisterStdioPipes(_, _ *os.File) {}

func (*ProcessTree) SnapshotStdioBeforeKill(_, _ *os.File) {}

func (*ProcessTree) ObserveDetachedStdioHandoff(_, _ *os.File) {}

func (*ProcessTree) ObserveDetachedStdioHandoffWithKillState(_, _ *os.File, _ bool) {}

func (*ProcessTree) HasDetachedPipeHandoff() bool { return false }

func (*ProcessTree) IsUnverifiableStdioHandoff() bool { return false }

func (*ProcessTree) SentinelHasLiveWriter() bool { return false }

func (*ProcessTree) KillGroupFast() error { return nil }

func (*ProcessTree) KillMainFastWithCode(uint32) (bool, error) { return false, nil }

func (*ProcessTree) KillGroupFastWithCode(uint32) (bool, error) { return false, nil }

func (*ProcessTree) KillGroupFastBounded(uint32, time.Duration) (bool, error) { return false, nil }

func (*ProcessTree) Kill() error { return nil }

func (*ProcessTree) KillBounded(time.Duration) error { return nil }

func (*ProcessTree) KillBoundedConfirmed(time.Duration) (bool, error) { return true, nil }

func (*ProcessTree) AliveStatus() AliveStatus { return ProcessDead }

func (*ProcessTree) AliveStatusBounded(time.Duration) AliveStatus { return ProcessDead }

func (*ProcessTree) Alive() bool { return false }

func (*ProcessTree) Close() error { return nil }

func KillProcessGroup(int) {}

func ProcessGroupAlive(int) bool { return false }
