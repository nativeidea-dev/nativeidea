package workbench

import (
	"slices"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
)

const editorTabDragType = "nativeidea.editor-tab"

type editorTabDragPayload struct {
	source              *workbench
	tab                 *buffer
	path                string
	crossWindowAccepted bool
}

func (w *workbench) startEditorTabDrag(cx *core.Scope, b *buffer, dragging *core.Signal[bool]) {
	if w == nil || b == nil || !desktop.CanStartDrag(cx) {
		return
	}
	absPath := ""
	if b.input == nil {
		absPath = absoluteDocumentPath(w.project.Get(), b.path.Get())
	}
	payload := &editorTabDragPayload{
		source: w,
		tab:    b,
		path:   absPath,
	}
	dragging.Set(true)
	_, err := desktop.StartDrag(cx, desktop.DragOptions{
		Type:    editorTabDragType,
		Data:    []byte(absPath),
		Value:   payload,
		Actions: desktop.DragActionMove,
		OnEnd: func(res desktop.DragResult) {
			dragging.Set(false)
			if res.Operation == desktop.DragMoved && payload.crossWindowAccepted && !b.dirty.Get() {
				w.removeTabs([]*buffer{b})
			}
		},
	})
	if err != nil {
		dragging.Set(false)
	}
}

func editorTabDropSide(bounds core.Bounds, ok bool, pos core.Point, vertical bool) int {
	if !ok {
		return 1
	}
	if vertical {
		if pos.Y < bounds.Size.Height/2 {
			return -1
		}
		return 1
	}
	if pos.X < bounds.Size.Width/2 {
		return -1
	}
	return 1
}

func (w *workbench) editorTabDropPayload(e core.ValueDropEvent) *editorTabDragPayload {
	if e.Type != editorTabDragType {
		return nil
	}
	payload, _ := e.Value.(*editorTabDragPayload)
	return payload
}

func (w *workbench) dropEditorTabOnTab(e core.ValueDropEvent, target *buffer, after bool) {
	if w == nil || target == nil || target.group == nil {
		return
	}
	payload := w.editorTabDropPayload(e)
	if payload == nil || payload.tab == nil {
		return
	}
	if payload.source != w {
		w.acceptCrossWindowEditorTab(payload, target.group)
		return
	}
	src := payload.tab
	if src == target {
		return
	}
	if src.group == target.group {
		w.reorderEditorTabInGroup(target.group, src, target, after)
		return
	}
	w.moveEditorTabToGroupAt(src, target.group, target, after)
}

func (w *workbench) dropEditorTabOnGroup(e core.ValueDropEvent, group *editorGroup) {
	if w == nil || group == nil {
		return
	}
	payload := w.editorTabDropPayload(e)
	if payload == nil || payload.tab == nil {
		return
	}
	if payload.source != w {
		w.acceptCrossWindowEditorTab(payload, group)
		return
	}
	src := payload.tab
	if src.group == group {
		tabs := group.tabs.Get()
		if len(tabs) > 1 {
			last := tabs[len(tabs)-1]
			if last != src {
				w.reorderEditorTabInGroup(group, src, last, true)
			}
		}
		return
	}
	w.moveEditorTabToGroupAt(src, group, nil, true)
}

func (w *workbench) acceptCrossWindowEditorTab(payload *editorTabDragPayload, group *editorGroup) {
	if payload == nil || payload.path == "" {
		return
	}
	w.setActiveEditorGroup(group)
	if tree := w.project.Get(); tree != nil {
		if rel, ok := projectRelativeFilePath(tree.root.Path, payload.path); ok {
			payload.crossWindowAccepted = true
			w.openEditor(tree.root, rel, editorOpening{inEditor: true})
			return
		}
	}
	if w.lightEdit.Get() {
		payload.crossWindowAccepted = true
		w.openLightFiles([]string{payload.path}, editorOpening{inEditor: true})
	}
}

func (w *workbench) reorderEditorTabInGroup(group *editorGroup, src, target *buffer, after bool) {
	if group == nil || src == nil || target == nil || src == target {
		return
	}
	if w.editorTabPreferences.Get().SortAlphabetically {
		return
	}
	tabs := slices.Clone(group.tabs.Get())
	from := slices.Index(tabs, src)
	to := slices.Index(tabs, target)
	if from < 0 || to < 0 {
		return
	}
	pinned := pinnedTabs(tabs)
	srcPinned := src.pinned.Get()
	tabs = slices.Delete(tabs, from, from+1)
	if from < to {
		to--
	}
	insertAt := to
	if after {
		insertAt++
	}
	if srcPinned {
		maxPinned := max(0, pinned-1)
		insertAt = min(maxPinned, max(0, insertAt))
	} else {
		insertAt = min(len(tabs), max(pinned, insertAt))
	}
	tabs = slices.Insert(tabs, insertAt, src)
	group.tabs.Set(tabs)
	w.activateTab(src, true)
}

func (w *workbench) moveEditorTabToGroupAt(tab *buffer, to *editorGroup, target *buffer, after bool) {
	if tab == nil || to == nil || tab.group == nil || tab.group == to {
		return
	}
	from := tab.group
	for _, existing := range to.tabs.Get() {
		if existing.document == tab.document {
			w.detachTabs(from, []*buffer{tab})
			w.reconcileClosedTabs([]*buffer{tab})
			if target != nil && existing != target {
				w.reorderEditorTabInGroup(to, existing, target, after)
				return
			}
			w.activateTab(existing, true)
			return
		}
	}
	w.detachTabs(from, []*buffer{tab})
	tab.group = to
	w.keepTab(tab)
	tabs := slices.Clone(to.tabs.Get())
	pinned := pinnedTabs(tabs)
	index := len(tabs)
	if target != nil {
		if idx := slices.Index(tabs, target); idx >= 0 {
			index = idx
			if after {
				index++
			}
		}
	}
	if tab.pinned.Get() {
		index = min(pinned, max(0, index))
	} else {
		index = min(len(tabs), max(pinned, index))
	}
	to.tabs.Set(slices.Insert(tabs, index, tab))
	w.reconcileClosedTabs(nil)
	w.activateTab(tab, true)
	w.enforceTabLimit(to)
}
