package workbench

import (
	"maps"

	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nativeidea-dev/nativeidea/internal/docking"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func cloneDockLayout(l docking.Layout) docking.Layout {
	l.Placements = maps.Clone(l.Placements)
	l.Orders = maps.Clone(l.Orders)
	l.Buttons = maps.Clone(l.Buttons)
	l.ViewModes = maps.Clone(l.ViewModes)
	l.WindowSizes = maps.Clone(l.WindowSizes)
	l.MaximizedWindows = maps.Clone(l.MaximizedWindows)
	return l
}

type zenModeSnapshot struct {
	wasDistractionFree bool
	wasFullScreen      bool
	chrome             chromePreferences
	dockLayout         *docking.Layout
}

func (w *workbench) isZenOrDistractionFree() bool {
	if w == nil {
		return false
	}
	if w.zenMode != nil && w.zenMode.Get() {
		return true
	}
	return w.distractionFree != nil && w.distractionFree.Get()
}

func (w *workbench) toggleZenMode() {
	if w.zenMode.Get() {
		w.exitZenMode()
		return
	}
	w.enterZenMode()
}

func (w *workbench) enterZenMode() {
	if w.zenMode.Get() {
		return
	}
	snap := &zenModeSnapshot{
		wasDistractionFree: w.distractionFree.Get(),
		wasFullScreen:      desktop.FullScreen(w.cx) || w.fullScreen.Get(),
		chrome:             w.chromePreferences.Get(),
	}
	tree := w.project.Get()
	if tree != nil && tree.docks != nil {
		saved := cloneDockLayout(tree.docks.layout.Get())
		snap.dockLayout = &saved
	}
	w.zenSnapshot = snap
	w.zenMode.Set(true)
	if !snap.wasDistractionFree {
		w.storeSetting(w.distractionFree.Set(true))
	}
	if !snap.wasFullScreen {
		w.fullScreen.Set(true)
		desktop.SetFullScreen(w.cx, true)
	}
	if tree != nil {
		tr := locales.For(w.cx)
		w.notifyGroup(tree, notificationDistractionFree, icons.Info, tr.ViewZenModeTitle(), tr.ViewZenModeHint(),
			notificationAction{label: tr.ViewZenModeExit(), run: w.exitZenMode})
	}
	w.cx.Post(w.focusActiveEditor)
}

func (w *workbench) exitZenMode() {
	if !w.zenMode.Get() {
		return
	}
	snap := w.zenSnapshot
	w.zenSnapshot = nil
	w.zenMode.Set(false)
	if snap != nil {
		w.storeSetting(w.distractionFree.Set(snap.wasDistractionFree))
		w.storeSetting(w.chromePreferences.Set(snap.chrome))
		if tree := w.project.Get(); tree != nil && tree.docks != nil && snap.dockLayout != nil {
			tree.docks.layout.Set(cloneDockLayout(*snap.dockLayout))
		}
		if !snap.wasFullScreen && (desktop.FullScreen(w.cx) || w.fullScreen.Get()) {
			w.fullScreen.Set(false)
			desktop.SetFullScreen(w.cx, false)
		}
	} else {
		w.storeSetting(w.distractionFree.Set(false))
	}
	w.cx.Post(w.focusActiveEditor)
}
