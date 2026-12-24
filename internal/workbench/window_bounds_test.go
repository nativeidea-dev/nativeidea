package workbench

import (
	"math"
	"slices"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/updater"
)

func TestClampWindowFrameToMonitors(t *testing.T) {
	primary := core.DisplayInfo{
		ID:           "primary",
		Main:         true,
		Frame:        core.Bounds{Origin: core.Point{X: 0, Y: 0}, Size: core.Size{Width: 1440, Height: 900}},
		VisibleFrame: core.Bounds{Origin: core.Point{X: 0, Y: 25}, Size: core.Size{Width: 1440, Height: 830}},
	}
	left := core.DisplayInfo{
		ID:           "left",
		Frame:        core.Bounds{Origin: core.Point{X: -1920, Y: 0}, Size: core.Size{Width: 1920, Height: 1080}},
		VisibleFrame: core.Bounds{Origin: core.Point{X: -1920, Y: 25}, Size: core.Size{Width: 1920, Height: 1020}},
	}

	t.Run("on-screen frame on primary display is preserved", func(t *testing.T) {
		in := desktop.WindowFrame{X: 120, Y: 80, Move: true, Width: 1180, Height: 740}
		got := clampWindowFrameToMonitors(in, []core.DisplayInfo{primary, left})
		if got != in {
			t.Fatalf("got %+v, want %+v", got, in)
		}
	})

	t.Run("on-screen frame on secondary negative-X display is preserved", func(t *testing.T) {
		in := desktop.WindowFrame{X: -1700, Y: 100, Move: true, Width: 1500, Height: 880}
		got := clampWindowFrameToMonitors(in, []core.DisplayInfo{primary, left})
		if got != in {
			t.Fatalf("got %+v, want %+v", got, in)
		}
	})

	t.Run("disconnected external monitor clamps size and centers on primary", func(t *testing.T) {
		in := desktop.WindowFrame{X: 2560, Y: 120, Move: true, Width: 1600, Height: 1000}
		got := clampWindowFrameToMonitors(in, []core.DisplayInfo{primary})
		want := desktop.WindowFrame{X: 0, Y: 25, Move: true, Width: 1440, Height: 830}
		if got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("partially off-screen frame clamps inside visible area", func(t *testing.T) {
		in := desktop.WindowFrame{X: 1200, Y: -30, Move: true, Width: 800, Height: 600}
		got := clampWindowFrameToMonitors(in, []core.DisplayInfo{primary})
		want := desktop.WindowFrame{X: 640, Y: 25, Move: true, Width: 800, Height: 600}
		if got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("size-only frame without position stays Move=false and clamps to monitor", func(t *testing.T) {
		in := desktop.WindowFrame{Width: 1800, Height: 1200}
		got := clampWindowFrameToMonitors(in, []core.DisplayInfo{primary})
		want := desktop.WindowFrame{Width: 1440, Height: 830}
		if got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("sanitize rejects non-finite or non-positive sizes and enforces minimum", func(t *testing.T) {
		if _, ok := sanitizeWindowFrame(desktop.WindowFrame{Width: 0, Height: 600}); ok {
			t.Fatal("expected zero width to be rejected")
		}
		if _, ok := sanitizeWindowFrame(desktop.WindowFrame{Width: core.Points(math.NaN()), Height: 600}); ok {
			t.Fatal("expected NaN width to be rejected")
		}
		got, ok := sanitizeWindowFrame(desktop.WindowFrame{
			X: 40, Y: 50, Move: true, Width: 200, Height: 150, Animated: true,
		})
		if !ok {
			t.Fatal("expected small positive frame to sanitize")
		}
		want := desktop.WindowFrame{X: 40, Y: 50, Move: true, Width: minMainWindowWidth, Height: minMainWindowHeight}
		if got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("sanitize clamps oversized dimensions and rejects extreme coordinates without monitors", func(t *testing.T) {
		got, ok := sanitizeWindowFrame(desktop.WindowFrame{
			X: 100000, Y: -100000, Move: true, Width: 100000, Height: 90000,
		})
		if !ok {
			t.Fatal("expected oversized finite frame to sanitize")
		}
		want := desktop.WindowFrame{Width: maxMainWindowWidth, Height: maxMainWindowHeight}
		if got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
		resolved, ok := resolveRestoredWindowBounds(savedWindowBounds{Frame: desktop.WindowFrame{
			X: 100000, Y: 50, Move: true, Width: 50000, Height: 40000,
		}}, nil)
		if !ok || resolved.Frame != want {
			t.Fatalf("resolved without monitors = %+v (ok=%v), want frame %+v", resolved, ok, want)
		}
	})
}

func TestMergeWindowBoundsSnapshotPreservesNormalFrame(t *testing.T) {
	normal := desktop.WindowFrame{X: 90, Y: 60, Move: true, Width: 1360, Height: 860}
	zoomed := desktop.WindowFrame{X: 0, Y: 25, Move: true, Width: 1728, Height: 1055}

	state, ok := mergeWindowBoundsSnapshot(savedWindowBounds{}, normal, false, false, false)
	if !ok || state.Frame != normal || state.Maximized || state.FullScreen {
		t.Fatalf("normal snapshot = %+v (ok=%v), want frame=%+v", state, ok, normal)
	}

	// Maximizing preserves the normal frame instead of replacing it with the zoomed rect.
	state, ok = mergeWindowBoundsSnapshot(state, zoomed, true, false, false)
	if !ok || state.Frame != normal || !state.Maximized || state.FullScreen {
		t.Fatalf("maximized snapshot = %+v (ok=%v), want preserved normal frame %+v", state, ok, normal)
	}

	// Minimizing ignores transient updates and leaves saved bounds intact.
	if _, ok := mergeWindowBoundsSnapshot(state, desktop.WindowFrame{}, false, false, true); ok {
		t.Fatal("minimized state should not overwrite saved window bounds")
	}

	// Entering full screen preserves the normal frame and marks FullScreen.
	state, ok = mergeWindowBoundsSnapshot(state, zoomed, false, true, false)
	if !ok || state.Frame != normal || state.Maximized || !state.FullScreen {
		t.Fatalf("fullscreen snapshot = %+v (ok=%v), want preserved normal frame %+v", state, ok, normal)
	}

	// Returning to normal updates to the new normal frame.
	resized := desktop.WindowFrame{X: 150, Y: 95, Move: true, Width: 1240, Height: 800}
	state, ok = mergeWindowBoundsSnapshot(state, resized, false, false, false)
	if !ok || state.Frame != resized || state.Maximized || state.FullScreen {
		t.Fatalf("restored normal snapshot = %+v (ok=%v), want %+v", state, ok, resized)
	}
}

func TestMainWindowBoundsPersistRestoreAndPreRestartFlush(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses headless nsgotest.StartApp surface inspection and shared storage")
	}

	monitor := core.DisplayInfo{
		ID:           "main",
		Main:         true,
		Frame:        core.Bounds{Origin: core.Point{X: 0, Y: 0}, Size: core.Size{Width: 1920, Height: 1080}},
		VisibleFrame: core.Bounds{Origin: core.Point{X: 0, Y: 25}, Size: core.Size{Width: 1920, Height: 1020}},
	}
	baseEnv := core.Environment{
		OS:            core.OSMacOS,
		Idiom:         core.IdiomDesktop,
		CanFullScreen: true,
		Displays:      []core.DisplayInfo{monitor},
		DisplayID:     monitor.ID,
	}

	// Launch 1: resize/move window and trigger update install BEFORE the
	// 300ms debounce timer fires; verify bounds flush synchronously before
	// updater.Install is invoked.
	clock1 := core.NewManualClock(time.Unix(1_700_000_000, 0))
	var (
		launch1       *desktopLaunchCoordinator
		flushedBefore string
		persisted1    savedWindowBounds
		preDebounce   savedWindowBounds
	)
	app1 := nsgotest.StartApp(t, func(cx *core.Scope) {
		launch1 = newDesktopLaunchCoordinator(cx)
		launch1.wire()
		launch1.applySavedWindowBounds()
		cx.SetMainView(launch1.openWindow)
	}, nsgotest.Environment(baseEnv), nsgotest.Clock(clock1))
	app1.WaitUntil(uiWait, func() bool { return launch1.activeWorkbench() != nil })

	resized := desktop.WindowFrame{X: 130, Y: 75, Move: true, Width: 1480, Height: 910}
	envResized := baseEnv
	envResized.WindowFrame = resized
	app1.SetEnvironment(envResized)
	app1.Settle()

	// Before debounce elapses, storage should not yet have written the resized frame,
	// confirming resize events are debounced rather than writing every frame.
	app1.Post(func() {
		preDebounce = launch1.activeWorkbench().mainWindowBounds.GetUntracked()
	})
	app1.Settle()
	if preDebounce.Frame == resized {
		t.Fatalf("expected debounced write before timer fires, already persisted %+v", preDebounce)
	}

	// Trigger update-triggered install immediately (0ms elapsed): bounds MUST be
	// flushed synchronously before nativeInstall runs.
	installedCalled := false
	app1.Post(func() {
		w := launch1.activeWorkbench()
		w.updateSession.nativeInstall = func(cx *core.Scope, done func(error)) {
			installedCalled = true
			if raw, ok := cx.Storage().GetItem(mainWindowBoundsKey); ok {
				flushedBefore = raw
			}
			done(nil)
		}
		u := updater.Update{Version: "0.2.0", Restart: true, Size: 1024}
		w.updateSession.state.Set(updateState{
			phase:        updatePhaseReadyToInstall,
			nativeUpdate: &u,
		})
		w.installStagedUpdate()
		persisted1 = w.mainWindowBounds.GetUntracked()
	})
	app1.Settle()
	if !installedCalled {
		t.Fatal("expected nativeInstall hook to run")
	}
	if flushedBefore == "" {
		t.Fatal("window bounds were not synchronously flushed before update install")
	}
	if persisted1.Frame != resized || persisted1.Maximized || persisted1.FullScreen {
		t.Fatalf("persisted bounds after pre-update flush = %+v, want frame %+v", persisted1, resized)
	}
	storageAfter1 := map[string]string{mainWindowBoundsKey: flushedBefore}

	// Launch 2: restart with persisted storage and verify main window opens at
	// the exact saved size and position on its first frame.
	clock2 := core.NewManualClock(time.Unix(1_700_000_100, 0))
	var launch2 *desktopLaunchCoordinator
	app2 := nsgotest.StartApp(t, func(cx *core.Scope) {
		launch2 = newDesktopLaunchCoordinator(cx)
		launch2.wire()
		launch2.applySavedWindowBounds()
		cx.SetMainView(launch2.openWindow)
	}, nsgotest.Environment(baseEnv), nsgotest.Storage(storageAfter1), nsgotest.Clock(clock2))
	app2.WaitUntil(uiWait, func() bool { return launch2.activeWorkbench() != nil })

	if len(app2.Opened) != 1 || !app2.Opened[0].Main {
		t.Fatalf("launch2 opened = %+v, want 1 main window", app2.Opened)
	}
	if app2.Opened[0].Frame != resized || app2.Opened[0].Maximized {
		t.Fatalf("launch2 opened frame=%+v maximized=%v, want frame=%+v maximized=false",
			app2.Opened[0].Frame, app2.Opened[0].Maximized, resized)
	}

	// Maximize/zoom in Launch 2, let debounce elapse, and verify debounced
	// persistence preserves the pre-zoom normal frame.
	envZoomed := baseEnv
	envZoomed.Maximized = true
	envZoomed.WindowFrame = desktop.WindowFrame{X: 0, Y: 25, Move: true, Width: 1920, Height: 1020}
	app2.SetEnvironment(envZoomed)
	app2.Advance(windowBoundsSaveDebounce + 50*time.Millisecond)
	app2.Settle()

	var (
		rawAfter2       string
		hasRawAfter2    bool
		persistedAfter2 savedWindowBounds
	)
	app2.Post(func() {
		w := launch2.activeWorkbench()
		persistedAfter2 = w.mainWindowBounds.GetUntracked()
		rawAfter2, hasRawAfter2 = w.cx.Storage().GetItem(mainWindowBoundsKey)
	})
	app2.Settle()
	if !hasRawAfter2 || !persistedAfter2.Maximized || persistedAfter2.Frame != resized {
		t.Fatalf("after debounced zoom save: ok=%v persisted=%+v, want Maximized=true frame=%+v",
			hasRawAfter2, persistedAfter2, resized)
	}
	storageAfter2 := map[string]string{mainWindowBoundsKey: rawAfter2}

	// Launch 3: restarts maximized while preserving the pre-zoom normal frame!
	var launch3 *desktopLaunchCoordinator
	app3 := nsgotest.StartApp(t, func(cx *core.Scope) {
		launch3 = newDesktopLaunchCoordinator(cx)
		launch3.wire()
		launch3.applySavedWindowBounds()
		cx.SetMainView(launch3.openWindow)
	}, nsgotest.Environment(baseEnv), nsgotest.Storage(storageAfter2))
	app3.WaitUntil(uiWait, func() bool { return launch3.activeWorkbench() != nil })

	if len(app3.Opened) != 1 || !app3.Opened[0].Maximized || app3.Opened[0].Frame != resized {
		t.Fatalf("launch3 opened = %+v, want Maximized=true with restored normal frame %+v", app3.Opened, resized)
	}

	// Launch 4: simulate smaller/disconnected display clamping on restart.
	smallMonitor := core.DisplayInfo{
		ID:           "laptop",
		Main:         true,
		Frame:        core.Bounds{Origin: core.Point{X: 0, Y: 0}, Size: core.Size{Width: 1280, Height: 800}},
		VisibleFrame: core.Bounds{Origin: core.Point{X: 0, Y: 25}, Size: core.Size{Width: 1280, Height: 740}},
	}
	smallEnv := baseEnv
	smallEnv.Displays = []core.DisplayInfo{smallMonitor}
	smallEnv.DisplayID = smallMonitor.ID
	var launch4 *desktopLaunchCoordinator
	app4 := nsgotest.StartApp(t, func(cx *core.Scope) {
		launch4 = newDesktopLaunchCoordinator(cx)
		launch4.wire()
		launch4.applySavedWindowBounds()
		cx.SetMainView(launch4.openWindow)
	}, nsgotest.Environment(smallEnv), nsgotest.Storage(storageAfter1))
	app4.WaitUntil(uiWait, func() bool { return launch4.activeWorkbench() != nil })

	wantClamped := desktop.WindowFrame{X: 0, Y: 25, Move: true, Width: 1280, Height: 740}
	if len(app4.Opened) != 1 || app4.Opened[0].Frame != wantClamped {
		t.Fatalf("launch4 clamped frame = %+v, want %+v", app4.Opened[0].Frame, wantClamped)
	}

	// Launch 5: persist FullScreen=true on quit, then restart and verify the
	// restored window preserves the normal frame, does not open zoomed, and
	// enters full screen once CanFullScreen is available.
	envFS := baseEnv
	envFS.FullScreen = true
	envFS.WindowFrame = desktop.WindowFrame{X: 0, Y: 0, Move: true, Width: 1920, Height: 1080}
	app3.SetEnvironment(envFS)
	app3.Settle()
	var (
		rawAfterFS string
		hasRawFS   bool
	)
	app3.Post(func() {
		w := launch3.activeWorkbench()
		w.saveAllClosingEditorSessions()
		rawAfterFS, hasRawFS = w.cx.Storage().GetItem(mainWindowBoundsKey)
	})
	app3.Settle()
	if !hasRawFS {
		t.Fatal("expected full-screen bounds to flush on close")
	}

	var launch5 *desktopLaunchCoordinator
	app5 := nsgotest.StartApp(t, func(cx *core.Scope) {
		launch5 = newDesktopLaunchCoordinator(cx)
		launch5.wire()
		launch5.applySavedWindowBounds()
		cx.SetMainView(launch5.openWindow)
	}, nsgotest.Environment(baseEnv), nsgotest.Storage(map[string]string{mainWindowBoundsKey: rawAfterFS}))
	app5.WaitUntil(uiWait, func() bool { return launch5.activeWorkbench() != nil })
	if len(app5.Opened) != 1 || app5.Opened[0].Maximized || app5.Opened[0].Frame != resized {
		t.Fatalf("launch5 opened = %+v, want Maximized=false and normal frame %+v", app5.Opened, resized)
	}
	if !slices.ContainsFunc(app5.Window, func(req nsgotest.WindowRequest) bool {
		return req.Action == nsgotest.WindowSetFullScreen && req.On
	}) {
		t.Fatalf("expected launch5 to request full-screen mode, got window requests %+v", app5.Window)
	}
}

func TestMultiWindowMainClosedAndDockReopenBoundsOwnership(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses headless nsgotest.StartApp multi-window surface inspection")
	}

	monitor := core.DisplayInfo{
		ID:           "main",
		Main:         true,
		Frame:        core.Bounds{Origin: core.Point{X: 0, Y: 0}, Size: core.Size{Width: 1920, Height: 1080}},
		VisibleFrame: core.Bounds{Origin: core.Point{X: 0, Y: 25}, Size: core.Size{Width: 1920, Height: 1020}},
	}
	baseEnv := core.Environment{
		OS:            core.OSMacOS,
		Idiom:         core.IdiomDesktop,
		CanFullScreen: true,
		Displays:      []core.DisplayInfo{monitor},
		DisplayID:     monitor.ID,
	}

	var (
		launch   *desktopLaunchCoordinator
		appScope *core.Scope
	)
	app := nsgotest.StartApp(t, func(cx *core.Scope) {
		appScope = cx
		launch = newDesktopLaunchCoordinator(cx)
		launch.wire()
		launch.applySavedWindowBounds()
		cx.SetMainView(launch.openWindow)
	}, nsgotest.Environment(baseEnv))
	app.WaitUntil(uiWait, func() bool { return launch.activeWorkbench() != nil })

	// Resize main window and flush its bounds.
	mainFrame := desktop.WindowFrame{X: 140, Y: 80, Move: true, Width: 1500, Height: 900}
	envMain := baseEnv
	envMain.WindowFrame = mainFrame
	app.SetEnvironment(envMain)
	app.Settle()

	var (
		mainWB      *workbench
		secondaryWB *workbench
	)
	app.Post(func() {
		mainWB = launch.primary
		mainWB.flushMainWindowBounds()
		mainWB.openNewWindow()
	})
	app.Settle()

	app.Post(func() {
		for _, candidate := range mainWB.liveWorkbenches() {
			if candidate != mainWB {
				secondaryWB = candidate
				break
			}
		}
	})
	app.Settle()
	if secondaryWB == nil {
		t.Fatal("expected secondary workbench window to open")
	}

	// Close the main window FIRST while the secondary window remains open.
	app.Post(func() {
		launch.main.Close()
	})
	app.Settle()

	// Secondary window must NOT take over mainWindowBounds ownership even after
	// the main window has closed, and resizing/flushing it must not overwrite storage.
	var (
		secOwnsAfterMainClose bool
		storedAfterSecFlush   savedWindowBounds
	)
	envSecondary := baseEnv
	envSecondary.WindowFrame = desktop.WindowFrame{X: 20, Y: 30, Move: true, Width: 700, Height: 500}
	envSecondary.Maximized = true
	app.SetEnvironment(envSecondary)
	app.Settle()
	app.Post(func() {
		secOwnsAfterMainClose = secondaryWB.ownsMainWindowBounds()
		secondaryWB.flushMainWindowBounds()
		secondaryWB.flushAllMainWindowBounds()
		secondaryWB.saveAllClosingEditorSessions()
		storedAfterSecFlush = readStoredMainWindowBounds(appScope)
	})
	app.Settle()
	if secOwnsAfterMainClose {
		t.Fatal("secondary window must not own mainWindowBounds after main window closes")
	}
	if storedAfterSecFlush.Frame != mainFrame || storedAfterSecFlush.Maximized {
		t.Fatalf("secondary window clobbered mainWindowBounds: got %+v, want frame %+v maximized=false",
			storedAfterSecFlush, mainFrame)
	}

	// Simulate macOS Dock reopen (ensureWindowOpen): must reopen at mainFrame
	// and register the new window as desktop.MainWindow(app).
	openedBefore := len(app.Opened)
	app.Post(func() {
		launch.ensureWindowOpen()
	})
	app.Settle()
	app.WaitUntil(uiWait, func() bool {
		return launch.primary != nil && launch.primary != mainWB
	})

	if len(app.Opened) <= openedBefore {
		t.Fatalf("expected ensureWindowOpen to open a new main window, opened=%d before=%d", len(app.Opened), openedBefore)
	}
	reopenedCfg := app.Opened[len(app.Opened)-1]
	if reopenedCfg.Frame != mainFrame || reopenedCfg.Maximized {
		t.Fatalf("reopened main window frame=%+v maximized=%v, want frame=%+v maximized=false",
			reopenedCfg.Frame, reopenedCfg.Maximized, mainFrame)
	}

	var (
		mainRegistered bool
		reopenedOwns   bool
		updatedStored  savedWindowBounds
	)
	reopenedFrame := desktop.WindowFrame{X: 180, Y: 90, Move: true, Width: 1560, Height: 940}
	envReopened := baseEnv
	envReopened.WindowFrame = reopenedFrame
	app.SetEnvironment(envReopened)
	app.Settle()
	app.Post(func() {
		mainRegistered = desktop.MainWindow(appScope) == launch.main && launch.main != nil && !launch.main.Closed()
		reopenedOwns = launch.primary.ownsMainWindowBounds()
		launch.primary.flushMainWindowBounds()
		updatedStored = readStoredMainWindowBounds(appScope)
	})
	app.Settle()
	if !mainRegistered {
		t.Fatal("ensureWindowOpen did not register the new window via desktop.SetMainWindow")
	}
	if !reopenedOwns {
		t.Fatal("reopened main window should own mainWindowBounds")
	}
	if updatedStored.Frame != reopenedFrame {
		t.Fatalf("reopened main window failed to persist updated frame: got %+v, want %+v",
			updatedStored.Frame, reopenedFrame)
	}
}

func TestDeferredFullScreenRestoreAfterFirstFrameAndNoOverwrite(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses headless nsgotest engine commit inspection")
	}

	monitor := core.DisplayInfo{
		ID:           "main",
		Main:         true,
		Frame:        core.Bounds{Origin: core.Point{X: 0, Y: 0}, Size: core.Size{Width: 1920, Height: 1080}},
		VisibleFrame: core.Bounds{Origin: core.Point{X: 0, Y: 25}, Size: core.Size{Width: 1920, Height: 1020}},
	}
	normalFrame := desktop.WindowFrame{X: 130, Y: 75, Move: true, Width: 1480, Height: 910}
	savedRaw := `{"version":0,"value":{"frame":{"X":130,"Y":75,"Move":true,"Width":1480,"Height":910},"fullScreen":true}}`
	baseEnv := core.Environment{
		OS:            core.OSWindows,
		Idiom:         core.IdiomDesktop,
		CanFullScreen: true,
		WindowFrame:   normalFrame,
		Displays:      []core.DisplayInfo{monitor},
		DisplayID:     monitor.ID,
	}

	clock := core.NewManualClock(time.Unix(1_700_000_500, 0))
	var (
		wb              *workbench
		requestedSyncFS bool
	)
	// Mount with workbench view delayed behind a gate so we can verify that
	// SetFullScreen is NOT emitted before first layout/presentation, and IS
	// emitted only after markWindowPresented posts to a subsequent commit.
	var gate *core.Signal[bool]
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		gate = core.NewSignal(cx, false)
		wb = newWorkbench(cx)
		wb.beginFullScreenRestore()
		// Must not have requested full screen synchronously before first layout.
		requestedSyncFS = wb.windowPresented.GetUntracked()
		return core.Show{
			When: gate.Get,
			Then: func(*core.Scope) core.Node { return wb.view() },
			Else: func(*core.Scope) core.Node { return core.View{} },
		}
	}, nsgotest.Environment(baseEnv), nsgotest.Storage(map[string]string{mainWindowBoundsKey: savedRaw}), nsgotest.Clock(clock))

	if requestedSyncFS {
		t.Fatal("windowPresented should be false during initial mount")
	}
	if slices.ContainsFunc(app.Window, func(req nsgotest.WindowRequest) bool {
		return req.Action == nsgotest.WindowSetFullScreen
	}) {
		t.Fatalf("SetFullScreen must not be called before first frame is presented, got %+v", app.Window)
	}

	// While restoreFullScreenPending is true before the platform enters full
	// screen, transient normal frame events and debounce expiration must NOT
	// clobber saved FullScreen=true or normalFrame.
	transientEnv := baseEnv
	transientEnv.WindowFrame = desktop.WindowFrame{X: 0, Y: 0, Move: true, Width: 1200, Height: 700}
	app.SetEnvironment(transientEnv)
	app.Advance(windowBoundsSaveDebounce + 100*time.Millisecond)
	app.Settle()

	var duringWait savedWindowBounds
	app.Post(func() {
		duringWait = readStoredMainWindowBounds(wb.cx)
	})
	app.Settle()
	if !duringWait.FullScreen || duringWait.Frame != normalFrame {
		t.Fatalf("saved bounds clobbered while waiting for full-screen restore: got %+v, want FullScreen=true frame=%+v",
			duringWait, normalFrame)
	}

	// Now present the workbench view so OnLayout fires markWindowPresented ->
	// cx.Post -> SetFullScreen(true) on a subsequent commit.
	app.Post(func() { gate.Set(true) })
	app.Settle()

	if !slices.ContainsFunc(app.Window, func(req nsgotest.WindowRequest) bool {
		return req.Action == nsgotest.WindowSetFullScreen && req.On
	}) {
		t.Fatalf("expected deferred SetFullScreen(true) after first frame presentation, got %+v", app.Window)
	}

	// Platform confirms FullScreen=true; guard clears, and later exiting full
	// screen persists the new normal frame cleanly.
	fsEnv := baseEnv
	fsEnv.FullScreen = true
	fsEnv.WindowFrame = desktop.WindowFrame{X: 0, Y: 0, Move: true, Width: 1920, Height: 1080}
	app.SetEnvironment(fsEnv)
	app.Settle()

	var pendingAfterFS bool
	app.Post(func() { pendingAfterFS = wb.restoreFullScreenPending })
	app.Settle()
	if pendingAfterFS {
		t.Fatal("restoreFullScreenPending should clear once FullScreen becomes true")
	}

	exitedFrame := desktop.WindowFrame{X: 200, Y: 100, Move: true, Width: 1320, Height: 840}
	exitEnv := baseEnv
	exitEnv.FullScreen = false
	exitEnv.WindowFrame = exitedFrame
	app.SetEnvironment(exitEnv)
	app.Advance(windowBoundsSaveDebounce + 50*time.Millisecond)
	app.Settle()

	var afterExit savedWindowBounds
	app.Post(func() { afterExit = readStoredMainWindowBounds(wb.cx) })
	app.Settle()
	if afterExit.FullScreen || afterExit.Frame != exitedFrame {
		t.Fatalf("after exiting full screen: got %+v, want FullScreen=false frame=%+v", afterExit, exitedFrame)
	}
}
