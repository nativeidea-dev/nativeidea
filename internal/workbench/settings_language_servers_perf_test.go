package workbench

import (
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
)

func TestLanguageServersSwitchLatencyMeasure(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	repoRoot := filepath.Clean(filepath.Join(wd, "..", ".."))
	toolsRoot := t.TempDir()

	var lookPathCalls atomic.Int64
	var lookPathNanos atomic.Int64

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("zh-Hans")
		w = newWorkbench(cx)
		w.toolchain = toolchain.NewManager(toolsRoot, toolchain.WithLookPath(func(bin string) (string, error) {
			t0 := time.Now()
			p, err := exec.LookPath(bin)
			lookPathCalls.Add(1)
			lookPathNanos.Add(time.Since(t0).Nanoseconds())
			return p, err
		}))
		w.settingsPage = appearanceSettingsPage
		w.setProjectTrust(repoRoot, true, false)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 760))

	app.Post(func() { w.openProject(repoRoot) })
	app.WaitFor("id:folder-entries", uiWait)

	// Open Settings on Appearance page first.
	app.Key("mod+,")
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.appearance.mainToolbar", uiWait)

	measureSwitch := func(label string) time.Duration {
		lookPathCalls.Store(0)
		lookPathNanos.Store(0)
		start := time.Now()
		app.Post(func() { w.showSettingsPage(languageServersSettingsPage) })
		if !settings.Exists("id:settings.languageServers") {
			settings.WaitFor("id:settings.languageServers", uiWait)
		}
		total := time.Since(start)
		t.Logf("%s: total=%v lookPathCalls=%d lookPathTime=%v",
			label, total, lookPathCalls.Load(), time.Duration(lookPathNanos.Load()))
		return total
	}

	measureSwitch("first switch Appearance -> LanguageServers")
	// Wait briefly for the single background discovery pass to populate the cache.
	settings.WaitUntil(uiWait, func() bool {
		return w.lsToolsCache != nil && w.lsToolsCache.get().ready
	})

	// Switch back to Appearance, then switch to LanguageServers again (repeat visit — warm cache).
	app.Post(func() { w.showSettingsPage(appearanceSettingsPage) })
	settings.WaitFor("id:settings.appearance.mainToolbar", uiWait)
	secondDur := measureSwitch("second switch Appearance -> LanguageServers")
	if calls := lookPathCalls.Load(); calls != 0 {
		t.Fatalf("repeat switch triggered %d LookPath calls, want 0 from warm cache", calls)
	}

	// Switch back again and measure third visit.
	app.Post(func() { w.showSettingsPage(appearanceSettingsPage) })
	settings.WaitFor("id:settings.appearance.mainToolbar", uiWait)
	thirdDur := measureSwitch("third switch Appearance -> LanguageServers")
	if calls := lookPathCalls.Load(); calls != 0 {
		t.Fatalf("third switch triggered %d LookPath calls, want 0 from warm cache", calls)
	}
	_ = secondDur
	_ = thirdDur

	// Measure selecting a different row (zero LookPath calls).
	lookPathCalls.Store(0)
	lookPathNanos.Store(0)
	clickStart := time.Now()
	app.Post(func() {
		if w.settings != nil {
			w.settings.languageServerSelected.Set("ruff")
		}
	})
	settings.WaitFor("id:settings.languageServers.enable.ruff", uiWait)
	t.Logf("select row ruff: total=%v lookPathCalls=%d lookPathTime=%v",
		time.Since(clickStart), lookPathCalls.Load(), time.Duration(lookPathNanos.Load()))
	if calls := lookPathCalls.Load(); calls != 0 {
		t.Fatalf("selecting row triggered %d LookPath calls, want 0", calls)
	}

	// Measure typing in filter box (zero LookPath calls).
	lookPathCalls.Store(0)
	lookPathNanos.Store(0)
	filterStart := time.Now()
	settings.Type("id:settings.languageServers.filter", "go")
	settings.WaitFor("id:settings.languageServers.row.gopls", uiWait)
	t.Logf("filter type 'go': total=%v lookPathCalls=%d lookPathTime=%v",
		time.Since(filterStart), lookPathCalls.Load(), time.Duration(lookPathNanos.Load()))
	if calls := lookPathCalls.Load(); calls != 0 {
		t.Fatalf("filter typing triggered %d LookPath calls, want 0", calls)
	}
}

func TestLanguageServersSwitchDoesNotBlockUIThreadOnSlowDiscovery(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "go.mod", "module slowprobe\n\ngo 1.24\n")
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {}\n")
	toolsRoot := t.TempDir()

	// Each LookPath deliberately sleeps 6ms. Across 80+ tools, synchronous discovery
	// on the UI goroutine would stall for >480ms; async discovery must let the switch
	// render immediately on frame 1 well under 150ms.
	var slowCalls atomic.Int64
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.toolchain = toolchain.NewManager(toolsRoot, toolchain.WithLookPath(func(string) (string, error) {
			slowCalls.Add(1)
			time.Sleep(6 * time.Millisecond)
			return "", os.ErrNotExist
		}))
		w.settingsPage = appearanceSettingsPage
		w.setProjectTrust(root, true, false)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1040, 720))

	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries", uiWait)

	app.Key("mod+,")
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.appearance.mainToolbar", uiWait)

	start := time.Now()
	app.Post(func() { w.showSettingsPage(languageServersSettingsPage) })
	if !settings.Exists("id:settings.languageServers") {
		settings.WaitFor("id:settings.languageServers", uiWait)
	}
	switchDur := time.Since(start)
	t.Logf("first switch with 6ms/tool slow LookPath: %v (slowCalls so far=%d)", switchDur, slowCalls.Load())
	maxSwitch := 100 * time.Millisecond
	if raceDetectorEnabled {
		maxSwitch = 1 * time.Second
	}
	if switchDur > maxSwitch {
		t.Fatalf("switching to Language Servers blocked UI thread for %v (slowCalls=%d); expected non-blocking render", switchDur, slowCalls.Load())
	}

	// Background worker completes asynchronously and populates the cache.
	settings.WaitUntil(uiWait, func() bool {
		return w.lsToolsCache != nil && w.lsToolsCache.get().ready
	})
	if slowCalls.Load() == 0 {
		t.Fatal("expected background discovery to run LookPath asynchronously")
	}

	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
