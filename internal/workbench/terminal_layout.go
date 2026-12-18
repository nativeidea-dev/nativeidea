package workbench

import (
	"slices"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/locales"
)

type terminalGroup struct {
	selected *core.Signal[*terminalTab]
}

type terminalLayout struct {
	group         *terminalGroup
	axis          base.Axis
	first, second *terminalLayout
	sizes         *core.Signal[[2]core.Points]
}

func newTerminalGroup(cx *core.Scope) *terminalGroup {
	return &terminalGroup{selected: core.NewSignal[*terminalTab](cx, nil)}
}

func (layout *terminalLayout) firstGroup() *terminalGroup {
	if layout.group != nil {
		return layout.group
	}
	return layout.first.firstGroup()
}

func (layout *terminalLayout) topRightGroup() *terminalGroup {
	if layout.group != nil {
		return layout.group
	}
	if layout.axis == base.Horizontal {
		return layout.second.topRightGroup()
	}
	return layout.first.topRightGroup()
}

func (layout *terminalLayout) groups() []*terminalGroup {
	if layout.group != nil {
		return []*terminalGroup{layout.group}
	}
	return append(layout.first.groups(), layout.second.groups()...)
}

func (layout *terminalLayout) replace(group *terminalGroup, next *terminalLayout) *terminalLayout {
	if layout.group == group {
		return next
	}
	if layout.group != nil {
		return layout
	}
	first, second := layout.first.replace(group, next), layout.second.replace(group, next)
	switch {
	case first == nil:
		return second
	case second == nil:
		return first
	case first == layout.first && second == layout.second:
		return layout
	}
	replaced := *layout
	replaced.first, replaced.second = first, second
	return &replaced
}

func (pane *projectTerminal) groupTabs(group *terminalGroup) []*terminalTab {
	var tabs []*terminalTab
	for _, tab := range pane.tabs.Get() {
		if tab.group.Get() == group {
			tabs = append(tabs, tab)
		}
	}
	return tabs
}

func (pane *projectTerminal) activeGroup() *terminalGroup {
	if tab := pane.active.Get(); tab != nil {
		return tab.group.Get()
	}
	return pane.layout.Get().firstGroup()
}

func (pane *projectTerminal) selectTab(tab *terminalTab) {
	tab.group.Get().selected.Set(tab)
	pane.active.Set(tab)
	tab.unseenDone.Set(false)
}

func (w *workbench) focusTerminal(tree *projectTree, tab *terminalTab) {
	tree.terminals.selectTab(tab)
	w.focusDock(tree, terminalPaneID, tab.ref.Focus)
}

func (w *workbench) splitTerminal(tree *projectTree, tab *terminalTab, axis base.Axis, move bool) {
	pane := tree.terminals
	if tree.tools == nil || tab == nil || tab.group.Get() == nil || !slices.Contains(pane.tabs.Get(), tab) {
		return
	}
	source := tab.group.Get()
	tabs := pane.groupTabs(source)
	if move && len(tabs) < 2 {
		return
	}
	target := newTerminalGroup(w.cx)
	split := &terminalLayout{axis: axis, sizes: core.NewSignal(w.cx, [2]core.Points{}),
		first: &terminalLayout{group: source}, second: &terminalLayout{group: target}}
	w.cx.Batch(func() {
		pane.layout.Set(pane.layout.Get().replace(source, split))
		if move {
			if source.selected.Get() == tab {
				index := slices.Index(tabs, tab)
				source.selected.Set(tabs[(index+1)%len(tabs)])
			}
			tab.group.Set(target)
			w.focusTerminal(tree, tab)
		} else {
			name := ""
			if len(tab.command) != 0 {
				name = tab.command[len(tab.command)-1]
			}
			if next := w.newTerminalTab(tree, target, tab.shell, name, tab.command); next != nil {
				next.directory = tab.workingDirectory()
				pane.selectTab(next)
				w.launchTerminal(tree, next, "", nil)
			}
		}
	})
}

func (w *workbench) unsplitTerminal(tree *projectTree, from *terminalGroup) {
	pane := tree.terminals
	layout := pane.layout.Get()
	groups := layout.groups()
	index := slices.Index(groups, from)
	if index < 0 || len(groups) == 1 {
		return
	}
	target := groups[max(index-1, 0)]
	if index == 0 {
		target = groups[1]
	}
	w.cx.Batch(func() {
		for _, tab := range pane.groupTabs(from) {
			tab.group.Set(target)
		}
		pane.layout.Set(layout.replace(from, nil))
		w.focusTerminal(tree, from.selected.Get())
	})
}

func (w *workbench) terminalLayoutView(cx *core.Scope, tree *projectTree, layout *terminalLayout, title, controls *terminalGroup,
	hovered, optionsOpen *core.Signal[bool]) core.Node {
	if group := layout.group; group != nil {
		return w.terminalGroupView(cx, tree, group, group == title, group == controls, hovered, optionsOpen)
	}
	return base.ResizablePanelGroup{Axis: layout.axis, TestID: "terminal.split", Style: fill,
		HandleLabel:     locales.For(cx).TerminalResize(),
		HandleStyleFunc: func() core.Style { return core.Style{Background: role(cx, "line")()} },
		OnResize:        func(sizes []core.Points) { layout.sizes.Set([2]core.Points{sizes[0], sizes[1]}) },
		Panels: []base.ResizablePanel{
			{MinSize: 60, Size: func() core.Points { return layout.sizes.Get()[0] },
				Children: []core.Node{w.terminalLayoutView(cx, tree, layout.first, title, controls, hovered, optionsOpen)}},
			{MinSize: 60, Size: func() core.Points { return layout.sizes.Get()[1] },
				Children: []core.Node{w.terminalLayoutView(cx, tree, layout.second, title, controls, hovered, optionsOpen)}},
		},
	}
}
