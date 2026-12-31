package workbench

import (
	"os"
	"runtime"
	"runtime/debug"
	"sync"
	"time"
)

const (
	// defaultDesktopGCPercent balances low idle memory footprint with responsive
	// interactive editing. Default Go GOGC=100 allows a 2x heap multiple before
	// collecting; 50 keeps steady-state heap overhead much tighter.
	defaultDesktopGCPercent = 50

	// defaultDesktopMemoryLimitBytes provides a soft runtime memory ceiling so
	// Go proactively collects and scavenges before RSS can balloon during large
	// workspace indexing. Explicit GOGC / GOMEMLIMIT env vars always take priority.
	defaultDesktopMemoryLimitBytes = 512 << 20

	// osMemoryReleaseDebounce coalesces bursts of tab evictions or background
	// index completions into a single off-engine FreeOSMemory pass.
	osMemoryReleaseDebounce = 250 * time.Millisecond
)

var (
	runtimeMemoryConfigOnce sync.Once

	osMemoryReleaseMu      sync.Mutex
	osMemoryReleaseTimer   *time.Timer
	osMemoryReleaseForceGC bool
)

// configureDesktopRuntimeMemory applies desktop-friendly Go GC and soft memory
// limit defaults unless the user explicitly configured GOGC or GOMEMLIMIT.
func configureDesktopRuntimeMemory() {
	runtimeMemoryConfigOnce.Do(func() {
		if os.Getenv("GOGC") == "" {
			debug.SetGCPercent(defaultDesktopGCPercent)
		}
		if os.Getenv("GOMEMLIMIT") == "" {
			debug.SetMemoryLimit(defaultDesktopMemoryLimitBytes)
		}
	})
}

// scheduleOSMemoryRelease returns idle Go heap pages to the OS off the NSGo
// engine goroutine. Repeated calls coalesce into one release pass; forceGC
// escalates the pending pass to run runtime.GC before debug.FreeOSMemory.
func scheduleOSMemoryRelease(forceGC bool) {
	osMemoryReleaseMu.Lock()
	if forceGC {
		osMemoryReleaseForceGC = true
	}
	if osMemoryReleaseTimer != nil {
		if forceGC {
			osMemoryReleaseTimer.Reset(10 * time.Millisecond)
		}
		osMemoryReleaseMu.Unlock()
		return
	}
	delay := osMemoryReleaseDebounce
	if forceGC {
		delay = 10 * time.Millisecond
	}
	var timer *time.Timer
	timer = time.AfterFunc(delay, func() {
		osMemoryReleaseMu.Lock()
		runGC := osMemoryReleaseForceGC
		osMemoryReleaseForceGC = false
		if osMemoryReleaseTimer == timer {
			osMemoryReleaseTimer = nil
		}
		osMemoryReleaseMu.Unlock()
		if runGC {
			runtime.GC()
		}
		debug.FreeOSMemory()
	})
	osMemoryReleaseTimer = timer
	osMemoryReleaseMu.Unlock()
}
