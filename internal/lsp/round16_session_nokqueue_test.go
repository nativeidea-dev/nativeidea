package lsp

import (
	"runtime"
	"testing"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

// TestSixteenNoKqueueRound9P1_DReleasesAfterDetachedExit runs
// TestRound9P1_DDetachedSetsidClosedStdioKeepsSharedRefUntilExit with macOS
// kqueue explicitly disabled (simulating Linux !hasKernelTracker) to verify
// sentinel-tracked detached setsid children release shared refs cleanly on exit.
func TestSixteenNoKqueueRound9P1_DReleasesAfterDetachedExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix no-kqueue sentinel release test")
	}
	restore := procutil.SetDisableProcTrackerForTest(true)
	defer restore()

	TestRound9P1_DDetachedSetsidClosedStdioKeepsSharedRefUntilExit(t)
}

// TestSixteenNoKqueueRound7P1_02ProcessTreeTeardown runs
// TestRound7P1_02ProcessTreeTeardownAndTimeoutProtectsSharedRef with macOS
// kqueue explicitly disabled (simulating Linux !hasKernelTracker) so teardown
// of a killed process-group grandchild never deadlocks on unverifiable handoff.
func TestSixteenNoKqueueRound7P1_02ProcessTreeTeardown(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix no-kqueue teardown test")
	}
	restore := procutil.SetDisableProcTrackerForTest(true)
	defer restore()

	TestRound7P1_02ProcessTreeTeardownAndTimeoutProtectsSharedRef(t)
}

// TestSixteenNoKqueueRound10P1_03TokenTrackedChildReleasesAfterExit runs
// TestRound10P1_03DelayedLauncherCloseFDsDetachedChildHoldsRefUntilExit with
// macOS kqueue disabled (simulating Linux !hasKernelTracker where the detached
// child retains NATIVEIDEA_TOOL_SESSION_ID and zero opaque processes survive)
// to verify RevokeTrustAsync kills the child and releases refs cleanly!
func TestSixteenNoKqueueRound10P1_03TokenTrackedChildReleasesAfterExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix no-kqueue token-tracked release test")
	}
	restore := procutil.SetDisableProcTrackerForTest(true)
	defer restore()

	TestRound10P1_03DelayedLauncherCloseFDsDetachedChildHoldsRefUntilExit(t)
}
