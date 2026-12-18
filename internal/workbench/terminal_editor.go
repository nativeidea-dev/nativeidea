package workbench

import (
	"slices"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) terminalEditorTabs(tab *terminalTab) []*buffer {
	return slices.DeleteFunc(w.allTabs(), func(b *buffer) bool { return b.input == nil || b.input.terminal != tab })
}

func terminalEditorInput(tab *terminalTab) *editorInput {
	return &editorInput{
		key: tab.key, icon: icons.Terminal, terminal: tab,
		title:          func(locales.Messages) string { return tab.label() },
		view:           func(*core.Scope, *buffer) core.Node { return tab.content.Place() },
		draftModified:  tab.working.Get,
		discardTitle:   func(tr locales.Messages) string { return tr.TerminalTerminate(tab.label()) },
		discardMessage: func(tr locales.Messages) string { return tr.TerminalTerminatePrompt(tab.label()) },
	}
}

func (w *workbench) moveTerminalToEditor(tree *projectTree, tab *terminalTab) {
	if group := tab.group.Get(); group != nil && w.project.Get() == tree && slices.Contains(tree.terminals.tabs.Get(), tab) {
		index := slices.Index(tree.terminals.groupTabs(group), tab)
		w.cx.Batch(func() {
			tab.group.Set(nil)
			w.removeTerminalFromGroup(tree, group, tab, index)
			w.openInput(terminalEditorInput(tab))
		})
	}
}

func (w *workbench) moveTerminalToWindow(tree *projectTree, tab *terminalTab) {
	if tree == nil || tab.group.Get() != nil || w.project.Get() != tree || !slices.Contains(tree.terminals.tabs.Get(), tab) {
		return
	}
	w.cx.Batch(func() {
		tab.group.Set(tree.terminals.activeGroup())
		editorTabs := w.terminalEditorTabs(tab)
		for _, b := range editorTabs {
			w.detachTabs(b.group, []*buffer{b})
		}
		w.reconcileClosedTabs(editorTabs)
		w.setActiveTab(w.active.Get())
		tree.docks.show(terminalPaneID)
		w.focusTerminal(tree, tab)
	})
}

func (w *workbench) newTerminalNeighbor(tree *projectTree, tab *terminalTab) {
	if group := tab.group.Get(); group != nil {
		w.openTerminalInGroup(tree, group, "")
		return
	}
	if w.project.Get() == tree && w.openDialog.Get() == "" && !w.confirming && !w.closing.Get() {
		if next := w.newTerminalTab(tree, nil, "", "", nil); next != nil {
			w.openInput(terminalEditorInput(next))
			w.launchTerminal(tree, next, "", nil)
		}
	}
}

func (w *workbench) copyTerminalEditorInput(tab *terminalTab) *editorInput {
	tree := w.project.Get()
	if tree == nil {
		return nil
	}
	name := ""
	if len(tab.command) != 0 {
		name = tab.command[len(tab.command)-1]
	}
	next := w.newTerminalTab(tree, nil, tab.shell, name, tab.command)
	if next == nil {
		return nil
	}
	next.directory = tab.workingDirectory()
	w.launchTerminal(tree, next, "", nil)
	return terminalEditorInput(next)
}
