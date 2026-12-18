package workbench

import (
	"time"

	"github.com/nsgo-dev/nsgo/core"
)

const (
	minIdleSeconds = 1
	maxIdleSeconds = 3600
)

type fileSavePreferences struct {
	OnSwitch, OnIdle bool
	IdleSeconds      int
}

var defaultFileSavePreferences = fileSavePreferences{OnSwitch: true, IdleSeconds: 15}

func (p fileSavePreferences) idleSeconds() int {
	if p.IdleSeconds == 0 {
		return defaultFileSavePreferences.IdleSeconds
	}
	return min(maxIdleSeconds, max(minIdleSeconds, p.IdleSeconds))
}

func (w *workbench) watchAutoSave() {
	wasActive := w.cx.Env().Lifecycle() == core.LifecycleActive
	w.cx.Effect(func() {
		active := w.cx.Env().Lifecycle() == core.LifecycleActive
		leftWindow := wasActive && !active
		wasActive = active
		if leftWindow {
			w.cx.Post(w.autoSaveOnSwitch)
		}
	})
	w.cx.Effect(func() {
		prefs := w.fileSavePreferences.Get()
		if !prefs.OnIdle || w.project.Get() == nil || w.closing.Get() {
			return
		}
		core.KeysDown(w.cx)
		core.MouseButtonsDown(w.cx)
		// Changes to the editor, tab focus or caret reset the delay. NSGo
		// cancels this effect's timer before running the effect again.
		if active := w.active.Get(); active != nil {
			active.viewChanged.Get()
		}
		dirty := false
		for _, b := range w.allTabs() {
			if b.disk != nil && b.dirty.Get() {
				b.version.Get()
				b.composing.Get()
				dirty = true
			}
		}
		if dirty {
			w.cx.AfterFunc(time.Duration(prefs.idleSeconds())*time.Second, w.autoSaveDocuments)
		}
	})
}

func (w *workbench) autoSaveOnSwitch() {
	if w.fileSavePreferences.Get().OnSwitch {
		w.autoSaveDocuments()
	}
}

func (w *workbench) autoSaveDocuments() {
	if w.closing.Get() || w.confirming {
		return
	}
	for _, b := range w.allTabs() {
		// Saving is shared between split views. A save started here excludes
		// the other views of the same document from this pass.
		if b.disk != nil && !b.disk.ReadOnly && b.input == nil && !b.composing.Get() &&
			b.dirty.Get() && !b.saving.Get() && !b.conflict.Get() {
			w.writeDocument(b, false, true, nil)
		}
	}
}
