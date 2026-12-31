package workbench

import (
	"slices"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/locales"
)

type editorGroup struct {
	tabs    *core.Signal[[]*buffer]
	active  *core.Signal[*buffer]
	warm    *core.Signal[*buffer]
	content *core.Holder
}

type editorLayout struct {
	group         *editorGroup
	axis          base.Axis
	first, second *editorLayout
	sizes         *core.Signal[[2]core.Points]
}

type editorViewState struct {
	Folds          []editor.FoldRange `json:"-"`
	Selections     []editor.Selection
	Scroll         core.Point
	MarkdownMode   markdownMode
	MarkdownScroll core.Point
	MarkdownZoom   core.Points
	ImageView      imageTransform
	HexScroll      core.Points
	HexSelection   int64
	AsText         bool
}

func (w *workbench) newEditorGroup() *editorGroup {
	cx := w.cx
	g := &editorGroup{
		tabs:   core.NewSignalFunc(cx, []*buffer(nil), slices.Equal[[]*buffer]),
		active: core.NewSignal(cx, (*buffer)(nil)),
		warm:   core.NewSignal(cx, (*buffer)(nil)),
	}
	g.content = core.NewHolder(cx, func(cx *core.Scope) core.Node { return w.editorPane(cx, g) })
	return g
}

func (l *editorLayout) groups() []*editorGroup {
	if l.group != nil {
		return []*editorGroup{l.group}
	}
	return append(l.first.groups(), l.second.groups()...)
}

func (l *editorLayout) replace(g *editorGroup, with *editorLayout) *editorLayout {
	if l.group != nil {
		if l.group == g {
			return with
		}
		return l
	}
	a, b := l.first.replace(g, with), l.second.replace(g, with)
	switch {
	case a == nil:
		return b
	case b == nil:
		return a
	case a == l.first && b == l.second:
		return l
	}
	next := *l
	next.first, next.second = a, b
	return &next
}

func (w *workbench) allTabs() []*buffer {
	var tabs []*buffer
	for _, g := range w.editorLayout.Get().groups() {
		tabs = append(tabs, g.tabs.Get()...)
	}
	return tabs
}

func (w *workbench) editorLayoutView(cx *core.Scope, l *editorLayout) core.Node {
	if l.group != nil {
		return l.group.content.Place()
	}
	size := func(i int) func() core.Points { return func() core.Points { return l.sizes.Get()[i] } }
	return base.ResizablePanelGroup{
		Axis: l.axis, Style: fill, TestID: "editor-split", HandleLabel: locales.ResizeEditorGroups(cx),
		HandleStyleOf: dockHandleStyle,
		OnResize:      func(sizes []core.Points) { l.sizes.Set([2]core.Points{sizes[0], sizes[1]}) },
		Panels: []base.ResizablePanel{
			{Size: size(0), Children: []core.Node{w.editorLayoutView(cx, l.first)}},
			{Size: size(1), Children: []core.Node{w.editorLayoutView(cx, l.second)}},
		},
	}
}

func (w *workbench) splitTab(tab *buffer, axis base.Axis, move bool) {
	if tab == nil || (move && len(tab.group.tabs.Get()) < 2) {
		return
	}
	from, to := tab.group, w.newEditorGroup()
	next := w.editorLayout.Get().replace(from, &editorLayout{
		axis: axis, sizes: core.NewSignal(w.cx, [2]core.Points{}),
		first: &editorLayout{group: from}, second: &editorLayout{group: to},
	})
	if move {
		w.detachTabs(from, []*buffer{tab})
		tab.group = to
		w.keepTab(tab)
	} else {
		tab = w.copyTab(to, tab)
	}
	to.tabs.Set([]*buffer{tab})
	w.setActiveEditorLayout(next)
	w.activateTab(tab, true)
}

func cloneEditorViewState(tab *buffer, includeFolds bool) *editorViewState {
	if tab == nil {
		return nil
	}
	if tab.initialView != nil {
		cloned := *tab.initialView
		cloned.Selections = slices.Clone(tab.initialView.Selections)
		if includeFolds {
			cloned.Folds = slices.Clone(tab.initialView.Folds)
		} else {
			cloned.Folds = nil
		}
		return &cloned
	}
	if !tab.isEditorMounted() {
		return nil
	}
	view := &editorViewState{
		Selections: tab.ref.Selections(),
		Scroll:     tab.ref.ScrollOffset(),
	}
	if includeFolds {
		view.Folds = tab.ref.Folds()
	}
	return view
}

func (w *workbench) copyTab(to *editorGroup, tab *buffer) *buffer {
	if tab.input != nil && tab.input.terminal != nil {
		if input := w.copyTerminalEditorInput(tab.input.terminal); input != nil {
			return w.newTab(to, w.inputDocument(input), false, false)
		}
	}
	copy := w.newTab(to, tab.document, false, false)
	if tab.content != nil {
		copy.initialView = cloneEditorViewState(tab, false)
	}
	if tab.markdown != nil && copy.markdown != nil {
		copy.markdown.mode.Set(tab.markdown.mode.Get())
		copy.markdown.offset = tab.markdown.offset
		offset := tab.markdown.offset
		copy.markdown.restoreOffset = &offset
		copy.markdown.zoom.Set(tab.markdown.zoom.Get())
	}
	if tab.image != nil && copy.image != nil {
		copy.image.view.Set(tab.image.view.Get())
	}
	if tab.hex != nil && copy.hex != nil {
		copy.hex.scrollTop.Set(tab.hex.scrollTop.Get())
		copy.hex.selected.Set(tab.hex.selected.Get())
	}
	return copy
}

func (w *workbench) oppositeGroup(g *editorGroup) *editorGroup {
	groups := w.editorLayout.Get().groups()
	i := slices.Index(groups, g)
	if len(groups) < 2 || i < 0 {
		return nil
	}
	if i+1 < len(groups) {
		return groups[i+1]
	}
	return groups[i-1]
}

func (w *workbench) sendToOpposite(tab *buffer, move bool) {
	from := tab.group
	to := w.oppositeGroup(from)
	if to == nil {
		w.splitTab(tab, base.Horizontal, move)
		return
	}
	for _, existing := range to.tabs.Get() {
		if existing.document == tab.document {
			if move {
				w.detachTabs(from, []*buffer{tab})
				w.reconcileClosedTabs([]*buffer{tab})
			}
			w.activateTab(existing, true)
			return
		}
	}
	if move {
		w.detachTabs(from, []*buffer{tab})
		tab.group = to
		w.keepTab(tab)
	} else {
		tab = w.copyTab(to, tab)
	}
	tabs := slices.Clone(to.tabs.Get())
	index := max(pinnedTabs(tabs), slices.Index(tabs, to.active.Get())+1)
	if tab.pinned.Get() {
		index = pinnedTabs(tabs)
	}
	to.tabs.Set(slices.Insert(tabs, index, tab))
	if move {
		w.reconcileClosedTabs(nil)
	}
	w.activateTab(tab, true)
	w.enforceTabLimit(to)
}

func (w *workbench) cycleEditorGroups(delta int) {
	groups := w.editorLayout.Get().groups()
	if len(groups) < 2 {
		return
	}
	i := slices.Index(groups, w.group.Get())
	g := groups[(i+delta+len(groups))%len(groups)]
	if b := g.active.Get(); b != nil {
		w.activateTab(b, true)
	}
}

func (l *editorLayout) rotate(g *editorGroup) *editorLayout {
	if l.group != nil {
		return l
	}
	next := *l
	if l.first.group == g || l.second.group == g {
		next.axis = base.Vertical
		if l.axis == base.Vertical {
			next.axis = base.Horizontal
		}
		return &next
	}
	next.first, next.second = l.first.rotate(g), l.second.rotate(g)
	return &next
}

func (w *workbench) changeSplitterOrientation(g *editorGroup) {
	w.setActiveEditorLayout(w.editorLayout.Get().rotate(g))
	w.focusActiveEditor()
}

func (w *workbench) unsplit(g *editorGroup, all bool) {
	groups := w.editorLayout.Get().groups()
	if len(groups) < 2 {
		return
	}
	tabs := slices.Clone(g.tabs.Get())
	if all {
		tabs = nil
		for _, other := range groups {
			if other != g {
				tabs = append(tabs, other.tabs.Get()...)
			}
		}
	}
	w.guardClose(tabs, func(ok bool) {
		if ok {
			w.removeTabs(tabs)
		}
	})
}
