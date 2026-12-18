package workbench

import (
	"os/exec"
	"path/filepath"
	"slices"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) loadTerminalShells(tree *projectTree) {
	pane := tree.terminals
	if pane.loaded || w.project.Get() != tree {
		return
	}
	pane.loaded = true
	go func() {
		shells := workspace.TerminalShells()
		ssh, err := exec.LookPath("ssh")
		w.cx.Post(func() {
			if w.project.Get() == tree {
				pane.shells.Set(shells)
				if err == nil && filepath.IsAbs(ssh) {
					pane.ssh.Set(ssh)
				}
			}
		})
	}()
}

func (w *workbench) openTerminalInGroup(tree *projectTree, group *terminalGroup, shell string) {
	if w.project.Get() == tree && w.openDialog.Get() == "" && !w.confirming && !w.closing.Get() {
		w.addTerminal(tree, group, shell, "", nil)
	}
}

func terminalMenuItem(cx *core.Scope, label, key string, icon glyph, run func()) desktop.MenuItem {
	return desktop.MenuItem{Label: label, Shortcut: key, Icon: desktop.MenuIcon{SVG: icon.SVG(cx.Dark(), 14)}, OnSelect: run}
}

func (w *workbench) terminalSettingsItem(cx *core.Scope) desktop.MenuItem {
	tr := locales.For(cx)
	return terminalMenuItem(cx, tr.Settings(), w.primaryShortcut(w.actions.byID(settingsActionID)), icons.Settings,
		func() { w.showSettingsPage(terminalSettingsPage) })
}

func (w *workbench) terminalPresetItems(cx *core.Scope, tree *projectTree, group *terminalGroup) []desktop.MenuItem {
	tr := locales.For(cx)
	shells := tree.terminals.shells.Get()
	counts := make(map[string]int, len(shells))
	for _, path := range shells {
		counts[workspace.TerminalShellName(path)]++
	}
	items := make([]desktop.MenuItem, 0, len(shells)+3)
	for _, path := range shells {
		name := workspace.TerminalShellName(path)
		if counts[name] > 1 {
			name += " (" + path + ")"
		}
		items = append(items, desktop.MenuItem{Label: name, OnSelect: func() { w.openTerminalInGroup(tree, group, path) }})
	}
	ssh := terminalMenuItem(cx, tr.TerminalSSHSession(), "", icons.Terminal, func() { tree.terminals.connect.Set(group) })
	ssh.Disabled = tree.terminals.ssh.Get() == ""
	return append(items, ssh, desktop.MenuItem{Separator: true}, w.terminalSettingsItem(cx))
}

func (w *workbench) terminalSplitItems(cx *core.Scope, tree *projectTree, tab *terminalTab, canMove bool) []desktop.MenuItem {
	tr := locales.For(cx)
	split := func(label string, icon glyph, axis base.Axis, move bool) desktop.MenuItem {
		item := terminalMenuItem(cx, label, "", icon, func() { w.splitTerminal(tree, tab, axis, move) })
		item.Disabled = tab == nil
		return item
	}
	items := []desktop.MenuItem{split(tr.SplitRight(), icons.SplitVertically, base.Horizontal, false)}
	if canMove {
		items = append(items, split(tr.SplitMoveRight(), "", base.Horizontal, true))
	}
	items = append(items, split(tr.SplitDown(), icons.SplitHorizontally, base.Vertical, false))
	if canMove {
		items = append(items, split(tr.SplitMoveDown(), "", base.Vertical, true))
	}
	return items
}

func (w *workbench) terminalWindowItems(cx *core.Scope, tree *projectTree) []desktop.MenuItem {
	items := w.terminalSplitItems(cx, tree, tree.terminals.active.Get(), false)
	items = append(items, desktop.MenuItem{Separator: true}, w.terminalSettingsItem(cx), desktop.MenuItem{Separator: true})
	return append(items, w.dockWindowMenuItems(tree, terminalPaneID, locales.For(cx))...)
}

func (w *workbench) terminalTabItems(cx *core.Scope, tree *projectTree, tab *terminalTab, rename func()) []desktop.MenuItem {
	tr, pane := locales.For(cx), tree.terminals
	group := tab.group.Get()
	tabs := pane.groupTabs(group)
	others := slices.DeleteFunc(tabs, func(t *terminalTab) bool { return t == tab })
	items := []desktop.MenuItem{
		terminalMenuItem(cx, tr.TerminalRename(), "", icons.Edit, rename),
		{Label: tr.TerminalMoveToEditor(), OnSelect: func() { w.moveTerminalToEditor(tree, tab) }},
		{Separator: true},
		terminalMenuItem(cx, tr.CloseTab(), "", icons.Close, func() { w.requestCloseTerminals(tree, []*terminalTab{tab}) }),
		{Label: tr.CloseOtherTabs(), Disabled: len(others) == 0, OnSelect: func() { w.requestCloseTerminals(tree, others) }},
		{Separator: true},
	}
	items = append(items, w.terminalSplitItems(cx, tree, tab, len(others) > 0)...)
	if pane.layout.Get().group == nil {
		items = append(items, desktop.MenuItem{Label: tr.Unsplit(), OnSelect: func() { w.unsplitTerminal(tree, group) }})
	}
	return items
}

func (w *workbench) terminalScreenItems(cx *core.Scope, tree *projectTree, tab *terminalTab, find func()) []desktop.MenuItem {
	tr := locales.For(cx)
	var findKey, newKey, clearKey string
	copyKey, pasteKey := "ctrl+shift+c", "ctrl+shift+v"
	if cx.Env().AppleKeys() {
		findKey, newKey, clearKey = "mod+f", "mod+t", "mod+k"
		copyKey, pasteKey = "mod+c", "mod+v"
	}
	items := []desktop.MenuItem{
		terminalMenuItem(cx, tr.TerminalFind(), findKey, icons.Search, find),
		terminalMenuItem(cx, tr.NewTerminal(), newKey, icons.Plus, func() { w.newTerminalNeighbor(tree, tab) }),
	}
	session := tab.terminal.Get()
	items[0].Disabled = session == nil
	if tab.hasCommandMarks.Get() {
		items = append(items, desktop.MenuItem{Separator: true},
			terminalMenuItem(cx, tr.TerminalPreviousCommand(), "", icons.Up, func() {
				if current := tab.terminal.Get(); current != nil {
					current.PreviousCommandMark()
				}
			}),
			terminalMenuItem(cx, tr.TerminalNextCommand(), "", icons.Down, func() {
				if current := tab.terminal.Get(); current != nil {
					current.NextCommandMark()
				}
			}))
	}
	if tab.exited.Get() || tab.message.Get() != "" {
		items = append(items, terminalMenuItem(cx, tr.TerminalRestart(), "", icons.Rerun,
			func() { w.launchTerminal(tree, tab, "", nil) }))
	}
	copy := terminalMenuItem(cx, tr.EditorCopy(), copyKey, icons.Copy, tab.ref.Copy)
	copy.Disabled = !tab.ref.Selected()
	paste := terminalMenuItem(cx, tr.EditorPaste(), pasteKey, "", tab.ref.Paste)
	paste.Disabled = session == nil || tab.exited.Get()
	selectAll := terminalMenuItem(cx, tr.TerminalSelectAll(), "", "", tab.ref.SelectAll)
	selectAll.Disabled = session == nil
	clear := terminalMenuItem(cx, tr.TerminalClearBuffer(), clearKey, "", func() {
		if session := tab.terminal.Get(); session != nil {
			session.ClearScreen()
		}
	})
	clear.Disabled = session == nil
	items = append(items,
		terminalMenuItem(cx, tr.TerminalCloseSession(), "", icons.Close, func() { w.requestCloseTerminals(tree, []*terminalTab{tab}) }),
		desktop.MenuItem{Separator: true}, copy,
		paste, selectAll, desktop.MenuItem{Separator: true}, clear,
		desktop.MenuItem{Separator: true},
	)
	if tab.group.Get() == nil {
		return append(items, terminalMenuItem(cx, tr.TerminalMoveToWindow(), "", icons.Terminal, func() { w.moveTerminalToWindow(tree, tab) }))
	}
	return append(items, w.terminalSplitItems(cx, tree, tab, false)...)
}

func (w *workbench) requestCloseTerminals(tree *projectTree, tabs []*terminalTab) {
	if w.project.Get() != tree || w.openDialog.Get() != "" || w.confirming || w.closing.Get() {
		return
	}
	for index, tab := range tabs {
		if !tab.working.Get() {
			w.closeTerminal(tree, tab)
			continue
		}
		w.confirmTerminalClose(tree, tab, tabs[index+1:])
		return
	}
}

func (w *workbench) confirmTerminalClose(tree *projectTree, tab *terminalTab, remaining []*terminalTab) {
	tr := locales.For(w.cx)
	w.confirming = true
	w.openAlertDialog(core.AlertConfig{Title: tr.TerminalTerminate(tab.label()), Message: tr.TerminalTerminatePrompt(tab.label()), Cancelable: true,
		Actions: []core.AlertAction{{Label: tr.Cancel(), Role: core.AlertCancel}, {Label: tr.TerminalTerminateButton(), Role: core.AlertDestructive}},
	}, func(choice int) {
		w.confirming = false
		if choice == 1 && w.project.Get() == tree {
			w.closeTerminal(tree, tab)
			w.requestCloseTerminals(tree, remaining)
		}
	})
}
