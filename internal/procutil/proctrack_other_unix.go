//go:build unix && !darwin

package procutil

import "time"

type unixProcTracker struct{}

func startUnixProcTracker(*ProcessTree) *unixProcTracker { return nil }

func (*unixProcTracker) sync(time.Duration) {}

func (*unixProcTracker) stop() {}
