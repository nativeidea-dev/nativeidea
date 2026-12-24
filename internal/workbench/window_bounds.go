package workbench

import (
	"math"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
)

const (
	mainWindowBoundsKey = "mainWindowBounds"

	defaultMainWindowWidth  core.Points = 1120
	defaultMainWindowHeight core.Points = 760
	minMainWindowWidth      core.Points = 480
	minMainWindowHeight     core.Points = 320

	windowBoundsSaveDebounce = 300 * time.Millisecond
)

// savedWindowBounds records the main workbench window's last normal frame
// together with its maximized/zoomed and full-screen presentation state.
type savedWindowBounds struct {
	Frame      desktop.WindowFrame `json:"frame"`
	Maximized  bool                `json:"maximized,omitempty"`
	FullScreen bool                `json:"fullScreen,omitempty"`
}

func isFinitePoints(v core.Points) bool {
	f := float64(v)
	return !math.IsNaN(f) && !math.IsInf(f, 0)
}

func defaultMainWindowFrame() desktop.WindowFrame {
	return desktop.WindowFrame{
		Width:  defaultMainWindowWidth,
		Height: defaultMainWindowHeight,
	}
}

func sanitizeWindowFrame(f desktop.WindowFrame) (desktop.WindowFrame, bool) {
	if !isFinitePoints(f.Width) || !isFinitePoints(f.Height) || f.Width <= 0 || f.Height <= 0 {
		return desktop.WindowFrame{}, false
	}
	out := desktop.WindowFrame{
		Width:  max(f.Width, minMainWindowWidth),
		Height: max(f.Height, minMainWindowHeight),
	}
	if f.Move && isFinitePoints(f.X) && isFinitePoints(f.Y) {
		out.X = f.X
		out.Y = f.Y
		out.Move = true
	}
	return out, true
}

func usableMonitorArea(m core.DisplayInfo) core.Bounds {
	if m.VisibleFrame.Size.Width > 0 && m.VisibleFrame.Size.Height > 0 {
		return m.VisibleFrame
	}
	return m.Frame
}

func boundsIntersectionArea(ax, ay, aw, ah core.Points, b core.Bounds) float64 {
	left := max(ax, b.Origin.X)
	top := max(ay, b.Origin.Y)
	right := min(ax+aw, b.Origin.X+b.Size.Width)
	bottom := min(ay+ah, b.Origin.Y+b.Size.Height)
	if right <= left || bottom <= top {
		return 0
	}
	return float64(right-left) * float64(bottom-top)
}

// clampWindowFrameToMonitors clamps f to a valid size and, when monitors are
// available, ensures the window fits within a visible display area so a
// disconnected external display never leaves the window off-screen.
func clampWindowFrameToMonitors(f desktop.WindowFrame, monitors []core.DisplayInfo) desktop.WindowFrame {
	if len(monitors) == 0 {
		return f
	}
	var primary core.Bounds
	hasPrimary := false
	for _, m := range monitors {
		area := usableMonitorArea(m)
		if area.Size.Width <= 0 || area.Size.Height <= 0 {
			continue
		}
		if !hasPrimary || m.Main {
			primary = area
			hasPrimary = true
			if m.Main {
				break
			}
		}
	}
	if !hasPrimary {
		return f
	}

	target := primary
	bestOverlap := 0.0
	if f.Move {
		for _, m := range monitors {
			area := usableMonitorArea(m)
			if area.Size.Width <= 0 || area.Size.Height <= 0 {
				continue
			}
			if overlap := boundsIntersectionArea(f.X, f.Y, f.Width, f.Height, area); overlap > bestOverlap {
				bestOverlap = overlap
				target = area
			}
		}
	}

	minW := min(minMainWindowWidth, target.Size.Width)
	minH := min(minMainWindowHeight, target.Size.Height)
	f.Width = min(max(f.Width, minW), target.Size.Width)
	f.Height = min(max(f.Height, minH), target.Size.Height)

	if !f.Move {
		f.X, f.Y = 0, 0
		return f
	}
	if bestOverlap <= 0 {
		f.X = target.Origin.X + (target.Size.Width-f.Width)/2
		f.Y = target.Origin.Y + (target.Size.Height-f.Height)/2
		return f
	}
	maxX := target.Origin.X + target.Size.Width - f.Width
	maxY := target.Origin.Y + target.Size.Height - f.Height
	f.X = min(max(f.X, target.Origin.X), maxX)
	f.Y = min(max(f.Y, target.Origin.Y), maxY)
	return f
}

func resolveRestoredWindowBounds(saved savedWindowBounds, monitors []core.DisplayInfo) (savedWindowBounds, bool) {
	frame, ok := sanitizeWindowFrame(saved.Frame)
	if !ok {
		if !saved.Maximized && !saved.FullScreen {
			return savedWindowBounds{}, false
		}
		frame = defaultMainWindowFrame()
	}
	frame = clampWindowFrameToMonitors(frame, monitors)
	return savedWindowBounds{
		Frame:      frame,
		Maximized:  saved.Maximized && !saved.FullScreen,
		FullScreen: saved.FullScreen,
	}, true
}

// mergeWindowBoundsSnapshot combines the previous saved window bounds with the
// live window state reported by NSGo. While maximized or in full screen, the
// last normal (un-maximized) frame is preserved so restoring from maximized or
// full screen returns to the user's normal size and position.
func mergeWindowBoundsSnapshot(prev savedWindowBounds, frame desktop.WindowFrame, maximized, fullScreen, minimized bool) (savedWindowBounds, bool) {
	if minimized {
		return prev, false
	}
	prevFrame, prevValid := sanitizeWindowFrame(prev.Frame)
	curFrame, curValid := sanitizeWindowFrame(frame)
	fallbackFrame := func() desktop.WindowFrame {
		if prevValid {
			return prevFrame
		}
		if curValid {
			return curFrame
		}
		return defaultMainWindowFrame()
	}
	if fullScreen {
		return savedWindowBounds{
			Frame:      fallbackFrame(),
			Maximized:  false,
			FullScreen: true,
		}, true
	}
	if maximized {
		return savedWindowBounds{
			Frame:      fallbackFrame(),
			Maximized:  true,
			FullScreen: false,
		}, true
	}
	if !curValid {
		if prevValid && (prev.Maximized || prev.FullScreen) {
			return savedWindowBounds{
				Frame:      prevFrame,
				Maximized:  false,
				FullScreen: false,
			}, true
		}
		return prev, false
	}
	return savedWindowBounds{
		Frame:      curFrame,
		Maximized:  false,
		FullScreen: false,
	}, true
}

func loadSavedMainWindowBounds(cx *core.Scope) (savedWindowBounds, bool) {
	if cx == nil {
		return savedWindowBounds{}, false
	}
	stored := core.NewPersisted(cx, mainWindowBoundsKey, savedWindowBounds{}, core.PersistOptions{}).GetUntracked()
	return resolveRestoredWindowBounds(stored, desktop.Monitors(cx))
}

func applyMainWindowBoundsToRuntime(owner *core.Scope, bounds savedWindowBounds) {
	if owner == nil || owner.Disposed() {
		return
	}
	if bounds.Frame.Width > 0 && bounds.Frame.Height > 0 {
		desktop.SetMainWindowFrame(owner, bounds.Frame)
	}
	desktop.SetMainWindowMaximized(owner, bounds.Maximized && !bounds.FullScreen)
}

func mainWindowOptions(cx *core.Scope, title string) desktop.WindowOptions {
	opts := desktop.WindowOptions{
		Title:  title,
		Width:  defaultMainWindowWidth,
		Height: defaultMainWindowHeight,
	}
	if restored, ok := loadSavedMainWindowBounds(cx); ok {
		opts.Width = restored.Frame.Width
		opts.Height = restored.Frame.Height
		if restored.Frame.Move {
			opts.Frame = restored.Frame
		}
		opts.Maximized = restored.Maximized && !restored.FullScreen
	}
	return opts
}

func (w *workbench) ownsMainWindowBounds() bool {
	if w == nil || w.disposed || w.auxiliaryEditor || w.cx == nil || !desktop.IsAvailable(w.cx) {
		return false
	}
	cur := w.cx.CurrentWindow()
	main := desktop.MainWindow(w.cx)
	if cur != nil && main != nil && !main.Closed() && cur != main {
		return false
	}
	return true
}

func (w *workbench) baseWindowBounds() savedWindowBounds {
	if w.pendingWindowBounds != nil {
		return *w.pendingWindowBounds
	}
	if w.mainWindowBounds != nil {
		return w.mainWindowBounds.GetUntracked()
	}
	return savedWindowBounds{}
}

func (w *workbench) stopPendingWindowBoundsSave() {
	if w.stopWindowBoundsTimer != nil {
		w.stopWindowBoundsTimer()
		w.stopWindowBoundsTimer = nil
	}
}

func (w *workbench) watchMainWindowBounds() {
	cx := w.cx
	cx.Cleanup(func() {
		w.stopPendingWindowBoundsSave()
	})
	cx.Effect(func() {
		frame := desktop.Frame(cx)
		maximized := desktop.Maximized(cx)
		fullScreen := desktop.FullScreen(cx)
		minimized := desktop.Minimized(cx)
		if !w.ownsMainWindowBounds() {
			return
		}
		if w.restoreFullScreenPending {
			if fullScreen {
				w.restoreFullScreenPending = false
			} else if !minimized {
				// Avoid clobbering saved FullScreen: true before the native
				// full-screen transition completes on startup.
				fullScreen = true
			}
		}
		next, ok := mergeWindowBoundsSnapshot(w.baseWindowBounds(), frame, maximized, fullScreen, minimized)
		if !ok {
			return
		}
		w.pendingWindowBounds = &next
		applyMainWindowBoundsToRuntime(w.windowOwner, next)
		if next == w.mainWindowBounds.GetUntracked() {
			w.stopPendingWindowBoundsSave()
			return
		}
		w.stopPendingWindowBoundsSave()
		w.stopWindowBoundsTimer = cx.AfterFunc(windowBoundsSaveDebounce, func() {
			w.stopWindowBoundsTimer = nil
			w.flushMainWindowBounds()
		})
	})
}

func (w *workbench) beginFullScreenRestore() {
	if w == nil || w.disposed || w.auxiliaryEditor {
		return
	}
	w.restoreFullScreenPending = true
	w.stopPendingWindowBoundsSave()
	if base := w.baseWindowBounds(); !base.FullScreen {
		base.FullScreen = true
		base.Maximized = false
		w.pendingWindowBounds = &base
	}
	w.restorePendingFullScreen(w.cx)
}

func (w *workbench) restorePendingFullScreen(cx *core.Scope) {
	if !w.restoreFullScreenPending {
		return
	}
	requested := false
	// Clear the guard if the platform refuses or never enters full screen so
	// future normal window changes still persist cleanly.
	stopFallback := cx.AfterFunc(3*time.Second, func() {
		w.restoreFullScreenPending = false
	})
	cx.Cleanup(func() { stopFallback() })
	cx.Effect(func() {
		if !w.restoreFullScreenPending {
			return
		}
		if desktop.FullScreen(cx) {
			w.restoreFullScreenPending = false
			stopFallback()
			return
		}
		if requested || !desktop.CanFullScreen(cx) {
			return
		}
		requested = true
		desktop.SetFullScreen(cx, true)
	})
}

// flushMainWindowBounds synchronously writes the latest window bounds to
// persistent storage. Call before closing, quitting, or update-triggered
// restart so rapid resize/move changes are never lost to debouncing.
func (w *workbench) flushMainWindowBounds() {
	if w == nil || w.disposed || w.mainWindowBounds == nil {
		return
	}
	w.stopPendingWindowBoundsSave()
	if !w.ownsMainWindowBounds() {
		return
	}
	var (
		frame      desktop.WindowFrame
		maximized  bool
		fullScreen bool
		minimized  bool
	)
	w.cx.Untrack(func() {
		frame = desktop.Frame(w.cx)
		maximized = desktop.Maximized(w.cx)
		fullScreen = desktop.FullScreen(w.cx)
		minimized = desktop.Minimized(w.cx)
	})
	if w.restoreFullScreenPending && !fullScreen && !minimized {
		fullScreen = true
	}
	next, ok := mergeWindowBoundsSnapshot(w.baseWindowBounds(), frame, maximized, fullScreen, minimized)
	if !ok {
		if w.pendingWindowBounds == nil {
			return
		}
		next = *w.pendingWindowBounds
	}
	w.pendingWindowBounds = &next
	applyMainWindowBoundsToRuntime(w.windowOwner, next)
	if next == w.mainWindowBounds.GetUntracked() {
		return
	}
	w.storeSetting(w.mainWindowBounds.Set(next))
}

func (w *workbench) flushAllMainWindowBounds() {
	if w == nil {
		return
	}
	for _, candidate := range w.liveWorkbenches() {
		if candidate.ownsMainWindowBounds() {
			candidate.flushMainWindowBounds()
			return
		}
	}
	w.flushMainWindowBounds()
}
