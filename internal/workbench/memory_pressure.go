package workbench

import (
	"cmp"
	"slices"

	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/syntax"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

// maxMountedInactiveTabs caps how many clean, recently used inactive editor
// tabs keep their mounted NSGo UI subtree in memory simultaneously. A cap of
// 12 keeps typical working sets warm with zero holder rebuilds on tab switch
// (preserving <16ms 60Hz tab switches) while still capping unbounded 20-50+
// tab sessions. Older clean inactive tabs preserve their exact caret,
// selection, scroll offset, and folds in b.initialView and lazily rebuild on
// re-activation. OS memory pressure trims all clean inactive tabs to 0.
const maxMountedInactiveTabs = 12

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
			w.evictInactiveEditorHoldersInLayout(layout, 0, true)
		}
		activeTree := w.project.GetUntracked()
		trimProjectTreeCaches(activeTree, critical)
		for _, tab := range w.projectTabs.GetUntracked() {
			if tab == nil || tab.tree == activeTree {
				continue
			}
			if tab.editorLayout != nil {
				trimEditorLayoutCaches(tab.editorLayout, !critical, critical)
				w.evictInactiveEditorHoldersInLayout(tab.editorLayout, 0, !critical)
			}
			trimProjectTreeCaches(tab.tree, critical)
		}
	})
	scheduleOSMemoryRelease(critical)
}

func trimProjectTreeCaches(tree *projectTree, critical bool) {
	if tree == nil {
		return
	}
	if tree.javaHierarchy != nil {
		if critical {
			tree.javaHierarchy.Reset()
		} else {
			tree.javaHierarchy.TrimCache()
		}
	}
	if tree.springIndex != nil {
		if critical {
			tree.springIndex.Reset()
		} else {
			tree.springIndex.TrimCache()
		}
	}
	if critical {
		clear(tree.lspMarkerCache)
		clear(tree.jarEntries)
		clear(tree.jvmFiles)
	}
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
	b.definitionLinkCacheVersion = 0
	b.definitionLinkCache = nil
	b.clearSelectionMatch()
	b.spelling.Set(spellingReport{})
	b.outline.Set(nil)
	if critical {
		b.completion.Set(nil)
		b.annotationPopup.Set(nil)
		b.gitGutterPopup.Set(nil)
		if !b.annotations.GetUntracked() {
			b.annotationHistory.Set(nil)
		}
	}
}

// scheduleInactiveEditorEviction coalesces and defers inactive editor holder
// eviction off the synchronous tab-activation frame so setActiveTab and
// switchProjectTab never stall a 60Hz frame on core.Holder.Dispose.
func (w *workbench) scheduleInactiveEditorEviction() {
	if w == nil || w.disposed || w.pendingHolderEviction {
		return
	}
	w.pendingHolderEviction = true
	w.cx.Post(func() {
		w.pendingHolderEviction = false
		if w.disposed || w.cx.Disposed() {
			return
		}
		w.evictInactiveEditorHolders(maxMountedInactiveTabs)
	})
}

// evictInactiveEditorHolders enforces an LRU cap on mounted inactive text
// editor tabs across the active layout (and any background project tabs).
func (w *workbench) evictInactiveEditorHolders(maxKeep int) int {
	if w == nil || w.disposed {
		return 0
	}
	evicted := 0
	w.cx.Batch(func() {
		if layout := w.editorLayout.GetUntracked(); layout != nil {
			evicted += w.evictInactiveEditorHoldersInLayout(layout, maxKeep, true)
		}
		activeTree := w.project.GetUntracked()
		for _, pt := range w.projectTabs.GetUntracked() {
			if pt == nil || pt.tree == activeTree || pt.editorLayout == nil {
				continue
			}
			// Keep each background project tab's currently active editor mounted so
			// switching project tabs stays instant with zero view teardown, while
			// evicting all clean inactive tabs in background project tabs.
			evicted += w.evictInactiveEditorHoldersInLayout(pt.editorLayout, 0, true)
		}
	})
	if evicted > 0 {
		scheduleOSMemoryRelease(false)
	}
	return evicted
}

func (w *workbench) canEvictInactiveBuffer(b *buffer, active, warm *buffer, preserveActive bool) bool {
	if b == nil || !b.editorMounted || b.content == nil {
		return false
	}
	if preserveActive && (b == active || b == warm) {
		return false
	}
	if !preserveActive && b == warm {
		return false
	}
	if b.input != nil || b.disk == nil || b.disk.Kind != workspace.TextFile {
		return false
	}
	if b.markdown != nil || b.svgPreview != nil || isJupyterNotebookFile(b.path.GetUntracked()) {
		return false
	}
	if b.dirty.GetUntracked() || b.composing.GetUntracked() {
		return false
	}
	if b.ref.CanUndo() || b.ref.CanRedo() {
		return false
	}
	if b.find != nil && b.find.open.GetUntracked() {
		return false
	}
	// Preserve the shared undo owner while another split tab is still viewing the same document.
	if b.document != nil && b == b.undoOwner && len(w.documentTabs(b.document)) > 1 {
		return false
	}
	return true
}

func (w *workbench) evictInactiveEditorHoldersInLayout(layout *editorLayout, maxKeep int, preserveActive bool) int {
	if layout == nil {
		return 0
	}
	var candidates []*buffer
	for _, g := range layout.groups() {
		if g == nil {
			continue
		}
		active := g.active.GetUntracked()
		warm := g.warm.GetUntracked()
		for _, b := range g.tabs.GetUntracked() {
			if w.canEvictInactiveBuffer(b, active, warm, preserveActive) {
				candidates = append(candidates, b)
			}
		}
	}
	if len(candidates) <= maxKeep {
		return 0
	}
	// Sort oldest-used first so the most recently used inactive tabs stay mounted.
	slices.SortFunc(candidates, func(a, b *buffer) int {
		return cmp.Compare(a.used, b.used)
	})
	toEvict := len(candidates) - maxKeep
	for i := 0; i < toEvict; i++ {
		w.evictBufferHolder(candidates[i])
	}
	return toEvict
}

func (w *workbench) evictBufferHolder(b *buffer) {
	if b == nil || b.content == nil {
		return
	}
	if b.editorMounted {
		view := &editorViewState{
			Selections: b.ref.Selections(),
			Scroll:     b.ref.ScrollOffset(),
			Folds:      b.ref.Folds(),
		}
		b.initialView = view
	}
	if b.document != nil && b.document.undoOwner == b {
		b.document.undoOwner = nil
	}
	b.content.Dispose()
	b.editorMounted = false
	b.contentEvicted = true
	b.ref = baseeditor.Ref{}
	b.scrollRef.Set(nil)
	b.content = w.newTabContentHolder(b)
	if b.contentRev != nil {
		b.contentRev.Update(func(n uint64) uint64 { return n + 1 })
	}
	trimBufferCaches(b, false)
}
