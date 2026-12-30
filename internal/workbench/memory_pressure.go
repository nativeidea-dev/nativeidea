package workbench

import (
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/syntax"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func trimGlobalCaches() {
	icons.TrimCache()
	syntax.TrimCache()
}

func (w *workbench) handleMemoryPressure(level core.MemoryPressure) {
	if w == nil || w.disposed {
		return
	}
	trimGlobalCaches()
	if w.plugins != nil {
		w.plugins.trimIconCache()
	}
	critical := level == core.MemoryPressureCritical
	w.cx.Batch(func() {
		if layout := w.editorLayout.GetUntracked(); layout != nil {
			trimEditorLayoutCaches(layout, true, critical)
		}
		if critical {
			activeTree := w.project.GetUntracked()
			for _, tab := range w.projectTabs.GetUntracked() {
				if tab == nil || tab.tree == activeTree || tab.editorLayout == nil {
					continue
				}
				trimEditorLayoutCaches(tab.editorLayout, false, true)
			}
		}
	})
}

func trimEditorLayoutCaches(layout *editorLayout, preserveActive bool, critical bool) {
	if layout == nil {
		return
	}
	for _, g := range layout.groups() {
		if g == nil {
			continue
		}
		active := g.active.GetUntracked()
		if warm := g.warm.GetUntracked(); warm != nil && (!preserveActive || warm != active) {
			g.warm.Set(nil)
		}
		for _, b := range g.tabs.GetUntracked() {
			if b == nil || (preserveActive && b == active) {
				continue
			}
			trimBufferCaches(b, critical)
		}
	}
}

func trimBufferCaches(b *buffer, critical bool) {
	b.cachedIndex = workspace.TextIndex{}
	b.cachedIndexVersion = 0
	b.pythonRunTargetsValid = false
	b.pythonRunTargetsPath = ""
	b.pythonRunTargetsVersion = 0
	b.pythonRunTargets = nil
	if b.selectionMatchStop != nil {
		b.selectionMatchStop()
		b.selectionMatchStop = nil
	}
	b.selectionMatch.Set(selectionMatchState{})
	b.spelling.Set(spellingReport{})
	b.outline.Set(nil)
	if critical {
		b.completion.Set(nil)
		b.annotationPopup.Set(nil)
		if !b.annotations.GetUntracked() {
			b.annotationHistory.Set(nil)
		}
	}
}
