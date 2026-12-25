package workbench

import (
	"path/filepath"
	"slices"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	copyAbsolutePathID = "project.copyAbsolutePath"
	copyFileNameID     = "project.copyFileName"
	copyRelativePathID = "project.copyRelativePath"
	keepTabID          = "editor.keepTab"
)

func (w *workbench) registerTabActions(fileRequired func(locales.Messages) string) actionCatalog {
	menu := locales.Messages.WindowMenu
	closeKey, nextKey, prevKey := "ctrl+f4", "alt+right", "alt+left"
	var nextAliases, prevAliases []string
	if w.cx.Env().OS() == core.OSMacOS {
		closeKey, nextKey, prevKey = "mod+w", "ctrl+right", "ctrl+left"
		nextAliases, prevAliases = []string{"mod+shift+]"}, []string{"mod+shift+["}
	}
	multiple := func(tr locales.Messages) string {
		if len(w.tabs.Get()) < 2 {
			return tr.RequiresMoreTabs()
		}
		return ""
	}
	actions := actionCatalog{
		{id: openEditorWindowID, label: locales.Messages.WelcomeOpenInNewWindow, menu: menu, reason: func(tr locales.Messages) string {
			b := w.active.Get()
			if b == nil || b.disk == nil || b.saving.Get() || b.composing.Get() {
				return tr.RequiresFile()
			}
			return ""
		}, run: func() { w.openEditorWindow(w.active.Get()) }},
		{id: closeTabID, label: locales.Messages.CloseTab, menu: menu, shortcut: closeKey, keyWhen: core.KeyAlways, editorOnly: true,
			reason: fileRequired, run: w.closeFile},
		{id: nextTabID, label: locales.Messages.NextTab, menu: menu, shortcut: nextKey, otherKeys: nextAliases, keyWhen: core.KeyAlways,
			reason: multiple, run: func() { w.cycleTabs(1) }},
		{id: prevTabID, label: locales.Messages.PreviousTab, menu: menu, shortcut: prevKey, otherKeys: prevAliases, keyWhen: core.KeyAlways,
			reason: multiple, run: func() { w.cycleTabs(-1) }},
		{id: reopenTabID, label: locales.Messages.ReopenClosedTab, menu: menu, reason: func(tr locales.Messages) string {
			if len(w.closedTabs.Get()) == 0 {
				return tr.NoClosedTabs()
			}
			return ""
		}, run: w.reopenClosedTab},
		{id: pinTabID, label: locales.Messages.PinUnpinTab, menu: menu, reason: fileRequired, run: func() { w.runTabAction(pinTabID, w.active.Get()) }},
		{id: keepTabID, label: locales.Messages.KeepTabOpen, menu: menu, reason: func(tr locales.Messages) string {
			if b := w.active.Get(); b == nil || !b.preview.Get() {
				return tr.RequiresPreviewTab()
			}
			return ""
		}, run: func() { w.keepTab(w.active.Get()) }},
	}
	for _, entry := range []struct {
		id    string
		label func(locales.Messages) string
	}{
		{closeOtherTabsID, locales.Messages.CloseOtherTabs},
		{closeAllTabsID, locales.Messages.CloseAllTabs},
		{closeUnmodifiedID, locales.Messages.CloseUnmodifiedTabs},
		{closeReadOnlyID, locales.Messages.CloseReadOnlyTabs},
		{closeUnpinnedID, locales.Messages.CloseUnpinnedTabs},
		{closeLeftID, locales.Messages.CloseLeftTabs},
		{closeRightID, locales.Messages.CloseRightTabs},
	} {
		actions = append(actions, workbenchAction{id: entry.id, label: entry.label, menu: menu,
			reason: func(tr locales.Messages) string {
				if len(w.tabTargets(entry.id, w.active.Get())) == 0 {
					return tr.NoMatchingTabs()
				}
				return ""
			}, run: func() {
				if entry.id == closeAllTabsID {
					tabs := w.allTabs()
					w.guardClose(tabs, func(ok bool) {
						if ok {
							w.removeTabs(tabs)
						}
					})
					return
				}
				w.runTabAction(entry.id, w.active.Get())
			}})
	}
	for _, entry := range []struct {
		id    string
		label func(locales.Messages) string
	}{
		{copyAbsolutePathID, locales.Messages.AbsolutePath},
		{copyFileNameID, locales.Messages.FileName},
		{copyRelativePathID, locales.Messages.PathFromContentRoot},
	} {
		actions = append(actions, workbenchAction{id: entry.id, label: entry.label, menu: locales.Messages.EditMenu,
			reason: fileRequired, run: func() { w.copyTabPath(entry.id, w.active.Get()) }})
	}
	return actions
}

func (w *workbench) editorTabsMenu(tr locales.Messages) []desktop.MenuItem {
	pin := w.menuAction(tr, pinTabID)
	pin.Label = tr.PinTab()
	if b := w.active.Get(); b != nil && b.pinned.Get() {
		pin.Label = tr.UnpinTab()
	}
	tabs := []desktop.MenuItem{
		w.menuAction(tr, nextTabID), w.menuAction(tr, prevTabID), {Separator: true},
		pin, w.menuAction(tr, closeTabID), w.menuAction(tr, closeOtherTabsID),
		w.menuAction(tr, closeAllTabsID), w.menuAction(tr, reopenTabID),
	}
	return append(append(tabs, desktop.MenuItem{Separator: true}), w.splitWindowItems(tr)...)
}

func (w *workbench) tabToolbar(cx *core.Scope, group *editorGroup, vertical bool) core.Node {
	tr := locales.For(cx)
	button := func(id string, label func() string, icon icons.Name, action func()) base.Button {
		b := iconButton(cx, id, label, icon, 20, action)
		b.Children = []core.Node{icons.View(icon, 14, role(cx, "icon"))}
		return b
	}
	split := button(splitRightID, tr.SplitRight, icons.SplitVertically, func() {
		if b := group.active.Get(); b != nil {
			w.runSplitAction(splitRightID, b)
		}
	})
	more := button("editor.tabActions", tr.TabActions, icons.MoreVertical, nil)
	menu := menuButton(more, func() []desktop.MenuItem {
		if b := group.active.Get(); b != nil {
			return w.tabMenuItems(cx, b)
		}
		return nil
	}, core.AlignEnd, nil)
	style := row.Merge(core.Style{FlexShrink: core.NoShrink, Gap: 2, Padding: core.Edges{Left: 8, Right: 6}})
	if vertical {
		style.AlignSelf = core.AlignEnd
	}
	return core.View{Style: style, Children: []core.Node{
		core.Dynamic(func(cx *core.Scope) core.Node {
			if b := group.active.Get(); b != nil {
				b.reload.Get()
				if b.markdown != nil {
					return w.markdownLayoutActions(cx, b)
				}
				if b.svgPreview != nil {
					return w.svgLayoutActions(cx, b)
				}
			}
			return nil
		}), split, menu,
	}}
}

func (w *workbench) showTabMenu(cx *core.Scope, b *buffer, at core.Point) {
	showPopupMenu(cx, w.tabMenuItems(cx, b), at, nil)
}

func (w *workbench) tabMenuItems(cx *core.Scope, b *buffer) []desktop.MenuItem {
	tr := locales.For(cx)
	var items []desktop.MenuItem
	addClose := func(id string) {
		action := w.actions.byID(id)
		label := action.label(tr)
		if id == closeTabID {
			label = tr.Close()
		}
		items = append(items, desktop.MenuItem{Label: label, Shortcut: w.primaryShortcut(action),
			Disabled: len(w.tabTargets(id, b)) == 0, OnSelect: func() { w.runTabAction(id, b) }})
	}
	for _, id := range []string{closeTabID, closeOtherTabsID, closeAllTabsID, closeUnmodifiedID} {
		addClose(id)
	}
	if pinnedTabs(b.group.tabs.Get()) > 0 {
		addClose(closeUnpinnedID)
	}
	addClose(closeLeftID)
	addClose(closeRightID)
	if len(w.tabTargets(closeReadOnlyID, b)) > 0 {
		addClose(closeReadOnlyID)
	}
	items = append(items, desktop.MenuItem{Separator: true})
	if b.disk != nil {
		var paths []desktop.MenuItem
		ids := []string{copyAbsolutePathID, copyFileNameID}
		if filepath.IsLocal(b.path.Get()) && w.project.Get() != nil {
			ids = append(ids, copyRelativePathID)
		}
		for _, id := range ids {
			paths = append(paths, desktop.MenuItem{Label: w.actions.byID(id).label(tr), OnSelect: func() { w.copyTabPath(id, b) }})
		}
		items = append(items, desktop.MenuItem{Label: tr.CopyPathReference(), Icon: desktop.MenuIcon{SVG: icons.Copy.SVG(cx.Dark(), 14)}, Items: paths}, desktop.MenuItem{Separator: true})
	}
	items = append(items, w.splitContextItems(cx, tr, b)...)
	items = append(items, desktop.MenuItem{Separator: true})
	pin := tr.PinTab()
	if b.pinned.Get() {
		pin = tr.UnpinTab()
	}
	items = append(items, terminalMenuItem(cx, pin, "", icons.Pin, func() { w.runTabAction(pinTabID, b) }))
	if b.preview.Get() {
		items = append(items, desktop.MenuItem{Label: tr.KeepTabOpen(), OnSelect: func() { w.keepTab(b) }})
	}
	if b.disk != nil {
		items = append(items, w.editorWindowMenuItem(cx, b))
	}
	if b.input != nil && b.input.terminal != nil {
		items = append(items, terminalMenuItem(cx, tr.TerminalMoveToWindow(), "", icons.Terminal, func() { w.moveTerminalToWindow(w.project.Get(), b.input.terminal) }))
	}
	items = append(items, desktop.MenuItem{Label: tr.SettingsTabConfigure(),
		Icon:     desktop.MenuIcon{SVG: icons.Settings.SVG(cx.Dark(), 14)},
		Shortcut: w.primaryShortcut(w.actions.byID(settingsActionID)), OnSelect: func() { w.showSettingsPage(editorTabsSettingsPage) }})
	if tree := w.project.Get(); b.disk != nil && tree != nil && filepath.IsLocal(b.path.Get()) {
		items = append(items, desktop.MenuItem{Separator: true})
		items = append(items, w.projectFileTabItems(cx, tree, b)...)
	}
	return items
}

func (w *workbench) projectFileTabItems(cx *core.Scope, tree *projectTree, b *buffer) []desktop.MenuItem {
	tr, path := locales.For(cx), b.path.Get()
	current := func(run func()) func() {
		return func() {
			if w.project.Get() == tree && slices.Contains(b.group.tabs.Get(), b) && b.path.Get() == path &&
				w.openDialog.Get() == "" && !w.closing.Get() && !w.confirming {
				run()
			}
		}
	}
	action := func(id string) func() {
		return current(func() {
			w.activateTab(b, false)
			w.runActionIn(id, "editor")
		})
	}
	var items []desktop.MenuItem
	if config, ok := goRunConfigForTab(b); ok {
		run := terminalMenuItem(cx, tr.RunNamedConfiguration(config.Name), "", icons.Run, current(func() { w.startExecution(tree, config) }))
		debug := terminalMenuItem(cx, tr.DebugNamedConfiguration(config.Name), "", icons.Debug, current(func() { w.debugGoConfig(tree, config) }))
		run.Disabled, debug.Disabled = tree.tools == nil, tree.tools == nil
		items = append(items, run, debug, desktop.MenuItem{Label: tr.TabMoreRunDebug(), Items: []desktop.MenuItem{
			{Label: tr.ChooseRunConfiguration(), OnSelect: action(goChooseConfigID)},
			{Label: tr.ChooseDebugConfiguration(), OnSelect: action(goChooseDebugID)},
		}}, desktop.MenuItem{Separator: true})
	}
	label := tr.TabAddBookmark()
	if slices.ContainsFunc(w.bookmarksFor(tree), func(mark sourceBookmark) bool {
		return mark.Path == path && mark.Line == b.caret.Get().Line
	}) {
		label = tr.RemoveBookmark()
	}
	items = append(items, terminalMenuItem(cx, label, "", icons.Bookmark, action(toggleBookmarkID)))
	if b.disk.Kind == workspace.TextFile {
		items = append(items, w.fileTypeMenu(tree, path)...)
	}
	open := []desktop.MenuItem{
		{Label: tr.TabOpenProjectView(), OnSelect: current(func() { tree.revealEntry(filepath.Dir(path), path) })},
		{Label: revealInFileManagerLabel(cx), OnSelect: current(func() {
			cx.RevealFile(absoluteDocumentPath(tree, path), func(err error) {
				if err != nil && w.project.Get() == tree {
					w.showWorkbenchError("", w.reason(err))
				}
			})
		})},
	}
	items = append(items, desktop.MenuItem{Label: tr.TabOpenIn(), Icon: desktop.MenuIcon{SVG: icons.ExternalLink.SVG(cx.Dark(), 14)}, Items: open}, desktop.MenuItem{Separator: true})
	if tree.localHistory.Enabled() && b.disk.Kind == workspace.TextFile {
		lh := w.localHistoryMenu(tr, tree, path)
		lh.Icon = desktop.MenuIcon{SVG: icons.History.SVG(cx.Dark(), 14)}
		items = append(items, lh)
	}
	if w.gitAnyRepositoryRequired(tr) == "" {
		items = append(items, desktop.MenuItem{
			Label: tr.Git(),
			Icon:  desktop.MenuIcon{SVG: icons.Branch.SVG(cx.Dark(), 14)},
			Items: w.gitContextMenuItems(cx, tree, path, true, false),
		})
	}
	if b.disk.Kind == workspace.TextFile {
		items = append(items, desktop.MenuItem{Separator: true})
		items = append(items, w.comparisonMenuItems(cx, path, true)...)
	}
	items = append(items, w.deploymentContextMenuItems(tr, tree, path)...)
	items = append(items, desktop.MenuItem{Separator: true}, desktop.MenuItem{Label: tr.TabRenameFile(),
		Icon:     desktop.MenuIcon{SVG: icons.Edit.SVG(cx.Dark(), 14)},
		Shortcut: w.primaryShortcut(w.actions.byID(renameEntryID)),
		OnSelect: action(renameEntryID)})
	return items
}

func (w *workbench) copyTabPath(id string, b *buffer) {
	if b == nil || b.disk == nil || !slices.Contains(b.group.tabs.Get(), b) {
		return
	}
	path := b.path.Get()
	switch id {
	case copyAbsolutePathID:
		path = b.disk.AbsolutePath()
	case copyFileNameID:
		path = filepath.Base(path)
	case copyRelativePathID:
		path = filepath.ToSlash(path)
	}
	w.cx.SetClipboard(path)
}
