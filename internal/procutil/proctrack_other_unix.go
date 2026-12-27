//go:build unix && !darwin

package procutil

import "time"

type unixProcTracker struct{}

// SetDisableProcTrackerForTest is a no-op on non-Darwin Unix platforms (which
// already run without kqueue).
func SetDisableProcTrackerForTest(bool) func() { return func() {} }

func startUnixProcTracker(*ProcessTree) *unixProcTracker { return nil }

func (*unixProcTracker) sync(time.Duration) {}

func (*unixProcTracker) stop() {}
