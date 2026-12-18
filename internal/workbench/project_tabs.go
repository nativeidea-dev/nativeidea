package workbench

import (
	"path/filepath"
	"slices"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	nextProjectTabID      = "window.nextTab"
	prevProjectTabID      = "window.previousTab"
	nextProjectWindowID   = "window.next"
	prevProjectWindowID   = "window.previous"
	mergeProjectWindowsID = "window.mergeAllWindows"
	detachProjectTabID    = "window.detachTab"
)

type projectTab struct {
	tree         *projectTree
	editorLayout *editorLayout
	group        *editorGroup
	closedTabs   []closedTab
	pane         string
	folderError  string
	fileError    string
}

func (w *workbench) projectTabActions() actionCatalog {
	macOS := w.cx.Env().OS() == core.OSMacOS
	nextTabKey, prevTabKey := "ctrl+alt+pagedown", "ctrl+alt+pageup"
	nextWinKey, prevWinKey := "ctrl+alt+]", "ctrl+alt+["
	if macOS {
		nextTabKey, prevTabKey = "mod+alt+pagedown", "mod+alt+pageup"
		nextWinKey, prevWinKey = "mod+alt+`", "mod+alt+shift+`"
	}
	multiTabs := func(tr locales.Messages) string {
		if len(w.projectTabs.Get()) < 2 {
			return tr.RequiresMultipleProjectTabs()
		}
		return ""
	}
	multiWindows := func(tr locales.Messages) string {
		if len(w.otherProjectWindows()) == 0 {
			return tr.RequiresMultipleProjectWindows()
		}
		return ""
	}
	cycleWindows := func(tr locales.Messages) string {
		if len(w.projectWindows()) < 2 && len(w.projectTabs.Get()) < 2 {
			return tr.RequiresMultipleProjectWindows()
		}
		return ""
	}
	windowMenu := locales.Messages.WindowMenu
	return actionCatalog{
		{id: nextProjectTabID, label: locales.Messages.NextProjectTab, menu: windowMenu, shortcut: nextTabKey,
			reason: multiTabs, run: func() { w.selectRelativeProjectTab(1) }},
		{id: prevProjectTabID, label: locales.Messages.PreviousProjectTab, menu: windowMenu, shortcut: prevTabKey,
			reason: multiTabs, run: func() { w.selectRelativeProjectTab(-1) }},
		{id: detachProjectTabID, label: locales.Messages.MoveTabToNewWindow, menu: windowMenu,
			reason: multiTabs, run: func() { w.detachProjectTab(w.activeProjectTab()) }},
		{id: mergeProjectWindowsID, label: locales.Messages.MergeAllProjectWindows, menu: windowMenu,
			reason: multiWindows, run: w.mergeAllProjectWindows},
		{id: nextProjectWindowID, label: locales.Messages.NextProjectWindow, menu: windowMenu, shortcut: nextWinKey,
			reason: cycleWindows, run: func() { w.selectRelativeProjectWindow(1) }},
		{id: prevProjectWindowID, label: locales.Messages.PreviousProjectWindow, menu: windowMenu, shortcut: prevWinKey,
			reason: cycleWindows, run: func() { w.selectRelativeProjectWindow(-1) }},
	}
}

func (w *workbench) activeProjectTab() *projectTab {
	current := w.project.Get()
	if current == nil {
		return nil
	}
	for _, tab := range w.projectTabs.Get() {
		if tab.tree == current {
			return tab
		}
	}
	return nil
}

func (w *workbench) syncActiveProjectTab() {
	tab := w.activeProjectTab()
	if tab == nil {
		return
	}
	tab.editorLayout = w.editorLayout.Get()
	tab.group = w.group.Get()
	tab.closedTabs = w.closedTabs.Get()
	tab.pane = w.pane.Get()
	tab.folderError = w.folderError.Get()
	tab.fileError = w.fileError.Get()
}

func (w *workbench) projectTabBuffers(tab *projectTab) []*buffer {
	if tab == nil {
		return nil
	}
	if tab.tree == w.project.Get() {
		return w.allTabs()
	}
	if tab.editorLayout == nil {
		return nil
	}
	var tabs []*buffer
	for _, g := range tab.editorLayout.groups() {
		tabs = append(tabs, g.tabs.Get()...)
	}
	return tabs
}

func (w *workbench) projectTreeBuffers(tree *projectTree) []*buffer {
	if tree == nil {
		return nil
	}
	if tree == w.project.Get() {
		return w.allTabs()
	}
	for _, tab := range w.projectTabs.Get() {
		if tab.tree == tree {
			return w.projectTabBuffers(tab)
		}
	}
	return nil
}

func (w *workbench) allWindowBuffers() []*buffer {
	projectTabs := w.projectTabs.Get()
	if len(projectTabs) == 0 {
		return w.allTabs()
	}
	var buffers []*buffer
	for _, tab := range projectTabs {
		buffers = append(buffers, w.projectTabBuffers(tab)...)
	}
	return buffers
}

func (w *workbench) disposeProjectTree(tree *projectTree) {
	if tree == nil {
		return
	}
	w.stopTypeScriptWatch(tree)
	tree.cancel()
	if tree.remote != nil {
		tree.remote.close()
	}
	tree.terminals.dispose()
	tree.pythonConsole.dispose()
}

func (w *workbench) disposeProjectTab(tab *projectTab) {
	if tab == nil {
		return
	}
	if tab.editorLayout != nil {
		var buffers []*buffer
		for _, g := range tab.editorLayout.groups() {
			buffers = append(buffers, g.tabs.Get()...)
			g.content.Dispose()
		}
		w.reconcileClosedTabs(buffers)
	}
	w.disposeProjectTree(tab.tree)
}

func (w *workbench) storeProjectTabSession(tab *projectTab, keepTabs bool) {
	if tab == nil || tab.tree == nil {
		return
	}
	if tab.tree == w.project.Get() {
		w.storeProjectSession(tab.tree, w.editorLayout.Get(), w.group.Get(), keepTabs)
		return
	}
	w.storeProjectSession(tab.tree, tab.editorLayout, tab.group, keepTabs)
}

func (w *workbench) saveAllEditorSessions(keepTabs bool) {
	tabs := w.projectTabs.Get()
	if len(tabs) == 0 {
		w.storeEditorSession(keepTabs)
		return
	}
	w.syncActiveProjectTab()
	for _, tab := range tabs {
		w.storeProjectTabSession(tab, keepTabs)
	}
}

func (w *workbench) saveAllClosingEditorSessions() {
	w.saveAllEditorSessions(!w.exitPreferences.Get().CloseTabs)
}

func (w *workbench) disposeAllProjectTabs() {
	tabs := w.projectTabs.GetUntracked()
	if len(tabs) == 0 {
		w.disposeProjectTree(w.project.GetUntracked())
		return
	}
	active := w.project.GetUntracked()
	for _, tab := range tabs {
		if tab.tree != active && tab.editorLayout != nil {
			for _, g := range tab.editorLayout.groups() {
				g.content.Dispose()
			}
		}
		w.disposeProjectTree(tab.tree)
	}
}

func (w *workbench) leaveAllProjects() {
	w.saveAllClosingEditorSessions()
	tabs := slices.Clone(w.projectTabs.Get())
	active := w.project.Get()
	for _, tab := range tabs {
		if tab.tree != active {
			w.disposeProjectTab(tab)
		} else {
			w.disposeProjectTree(tab.tree)
		}
		if tab.tree != nil && w.startupProject.Get() == tab.tree.root.Path {
			w.storeSetting(w.startupProject.Set(""))
		}
	}
	if len(tabs) == 0 && active != nil {
		w.disposeProjectTree(active)
		if w.startupProject.Get() == active.root.Path {
			w.storeSetting(w.startupProject.Set(""))
		}
	}
	w.projectTabs.Set(nil)
	w.clearTabs()
	w.lightEdit.Set(false)
	w.project.Set(nil)
	w.folderError.Set("")
}

func (w *workbench) openProjectInTab(path string) {
	w.loadProjectWithMode(path, false, nil, false, true)
}

func (w *workbench) openRecentProjectInTab(path string) {
	if w.openDialog.Get() != "" || w.confirming || w.closing.Get() {
		return
	}
	if w.openingRecentProject.Get() != path {
		w.loadProjectWithMode(path, true, nil, false, true)
	}
}

func (w *workbench) switchProjectTab(target *projectTab) {
	if target == nil || target.tree == nil || w.project.Get() == target.tree || w.confirming || w.closing.Get() {
		return
	}
	if !slices.Contains(w.projectTabs.Get(), target) {
		return
	}
	w.saveEditorSession()
	w.syncActiveProjectTab()
	if w.openDialog.Get() != "" {
		w.openDialog.Set("")
	}
	w.applyProjectTab(target)
	w.storeSetting(w.startupProject.Set(target.tree.root.Path))
}

func (w *workbench) applyProjectTab(target *projectTab) {
	if target.editorLayout == nil || target.group == nil {
		first := w.newEditorGroup()
		target.group = first
		target.editorLayout = &editorLayout{group: first}
	}
	w.group.Set(target.group)
	w.editorLayout.Set(target.editorLayout)
	w.closedTabs.Set(target.closedTabs)
	w.pane.Set(target.pane)
	w.folderError.Set(target.folderError)
	w.fileError.Set(target.fileError)
	w.project.Set(target.tree)
}

func (w *workbench) selectRelativeProjectTab(delta int) {
	tabs := w.projectTabs.Get()
	if len(tabs) < 2 {
		return
	}
	current := w.activeProjectTab()
	idx := slices.Index(tabs, current)
	if idx < 0 {
		idx = 0
	}
	next := (idx + delta + len(tabs)) % len(tabs)
	w.switchProjectTab(tabs[next])
}

func (w *workbench) projectWindows() []*workbench {
	var list []*workbench
	for _, candidate := range *w.workbenches {
		if !candidate.disposed && !candidate.cx.CurrentWindow().Closed() && len(candidate.projectTabs.Get()) > 0 {
			list = append(list, candidate)
		}
	}
	return list
}

func (w *workbench) otherProjectWindows() []*workbench {
	var list []*workbench
	for _, candidate := range w.projectWindows() {
		if candidate != w {
			list = append(list, candidate)
		}
	}
	return list
}

func (w *workbench) selectRelativeProjectWindow(delta int) {
	windows := w.projectWindows()
	if len(windows) < 2 {
		w.selectRelativeProjectTab(delta)
		return
	}
	idx := slices.Index(windows, w)
	if idx < 0 {
		idx = 0
	}
	next := windows[(idx+delta+len(windows))%len(windows)]
	next.cx.CurrentWindow().Focus()
}

func (w *workbench) closeProjectTab(target *projectTab) {
	if target == nil || w.confirming || w.closing.Get() {
		return
	}
	if !slices.Contains(w.projectTabs.Get(), target) {
		return
	}
	w.syncActiveProjectTab()
	buffers := w.projectTabBuffers(target)
	if target.tree != w.project.Get() && hasPendingChanges(buffers) {
		w.switchProjectTab(target)
	}
	w.cancelRemoteProjectConnect()
	w.projectRequest++
	w.clearProjectOpening()
	w.guardClose(buffers, func(ok bool) {
		if !ok {
			return
		}
		tabs := w.projectTabs.Get()
		idx := slices.Index(tabs, target)
		if idx < 0 {
			return
		}
		if len(tabs) <= 1 {
			w.leaveProject()
			if w.exitPreferences.Get().CloseWithoutWelcome {
				w.cx.CurrentWindow().Close()
			}
			return
		}
		w.storeProjectTabSession(target, !w.exitPreferences.Get().CloseTabs)
		remaining := append(slices.Clone(tabs[:idx]), tabs[idx+1:]...)
		if w.project.Get() == target.tree {
			nextIdx := min(idx, len(remaining)-1)
			nextTab := remaining[nextIdx]
			w.applyProjectTab(nextTab)
			w.projectTabs.Set(remaining)
			w.disposeProjectTab(target)
			w.storeSetting(w.startupProject.Set(nextTab.tree.root.Path))
			return
		}
		w.projectTabs.Set(remaining)
		w.disposeProjectTab(target)
	})
}

func (w *workbench) closeOtherProjectTabs(keep *projectTab) {
	if keep == nil || w.confirming || w.closing.Get() {
		return
	}
	tabs := w.projectTabs.Get()
	if len(tabs) < 2 || !slices.Contains(tabs, keep) {
		return
	}
	w.syncActiveProjectTab()
	var others []*projectTab
	var buffers []*buffer
	for _, tab := range tabs {
		if tab != keep {
			others = append(others, tab)
			buffers = append(buffers, w.projectTabBuffers(tab)...)
		}
	}
	w.guardClose(buffers, func(ok bool) {
		if !ok {
			return
		}
		if !slices.Contains(w.projectTabs.Get(), keep) {
			return
		}
		if w.project.Get() != keep.tree {
			w.applyProjectTab(keep)
		}
		w.projectTabs.Set([]*projectTab{keep})
		for _, tab := range others {
			w.storeProjectTabSession(tab, !w.exitPreferences.Get().CloseTabs)
			w.disposeProjectTab(tab)
		}
		w.storeSetting(w.startupProject.Set(keep.tree.root.Path))
	})
}

func (w *workbench) detachProjectTab(target *projectTab) {
	if target == nil || w.confirming || w.closing.Get() {
		return
	}
	tabs := w.projectTabs.Get()
	if len(tabs) < 2 || !slices.Contains(tabs, target) {
		return
	}
	w.syncActiveProjectTab()
	buffers := w.projectTabBuffers(target)
	if target.tree != w.project.Get() && hasPendingChanges(buffers) {
		w.switchProjectTab(target)
	}
	w.guardClose(buffers, func(ok bool) {
		if !ok {
			return
		}
		currentTabs := w.projectTabs.Get()
		idx := slices.Index(currentTabs, target)
		if idx < 0 || len(currentTabs) < 2 {
			return
		}
		path := target.tree.root.Path
		w.storeProjectTabSession(target, true)
		remaining := append(slices.Clone(currentTabs[:idx]), currentTabs[idx+1:]...)
		if w.project.Get() == target.tree {
			nextIdx := min(idx, len(remaining)-1)
			nextTab := remaining[nextIdx]
			w.applyProjectTab(nextTab)
			w.projectTabs.Set(remaining)
			w.disposeProjectTab(target)
			w.storeSetting(w.startupProject.Set(nextTab.tree.root.Path))
		} else {
			w.projectTabs.Set(remaining)
			w.disposeProjectTab(target)
		}
		w.openProjectWindow(path)
	})
}

func (w *workbench) mergeAllProjectWindows() {
	if w.confirming || w.closing.Get() {
		return
	}
	others := w.otherProjectWindows()
	if len(others) == 0 {
		return
	}
	guardWorkbenches(others, func(ok bool) {
		if !ok || w.disposed || w.cx.CurrentWindow().Closed() {
			return
		}
		existing := make(map[string]bool)
		for _, tab := range w.projectTabs.Get() {
			if tab.tree != nil {
				existing[tab.tree.canonical] = true
			}
		}
		var paths []string
		for _, other := range others {
			if other.disposed || other.cx.CurrentWindow().Closed() {
				continue
			}
			other.saveAllEditorSessions(true)
			for _, tab := range other.projectTabs.Get() {
				if tab.tree != nil && !existing[tab.tree.canonical] {
					existing[tab.tree.canonical] = true
					paths = append(paths, tab.tree.root.Path)
				}
			}
			other.leaveAllProjects()
			other.cx.CurrentWindow().Close()
		}
		w.cx.CurrentWindow().Focus()
		w.openMergedProjectTabs(paths)
	})
}

func (w *workbench) openMergedProjectTabs(paths []string) {
	if len(paths) == 0 || w.disposed || w.cx.CurrentWindow().Closed() {
		return
	}
	next, rest := paths[0], paths[1:]
	w.loadProjectWithMode(next, false, func(*workbench, *projectTree) {
		w.openMergedProjectTabs(rest)
	}, false, true)
}

func (w *workbench) openRecentMenuItems(tr locales.Messages) []desktop.MenuItem {
	recent := w.recent.Get()
	if len(recent) == 0 {
		return nil
	}
	limit := min(len(recent), 15)
	items := make([]desktop.MenuItem, 0, limit)
	for _, path := range recent[:limit] {
		p := path
		items = append(items, desktop.MenuItem{
			Label: filepath.Base(p),
			OnSelect: func() {
				w.openRecentProject(p, false)
			},
		})
	}
	return items
}

func (w *workbench) showProjectTabMenu(cx *core.Scope, tab *projectTab, at core.Point) {
	tr := locales.For(cx)
	items := []contextMenuItem{
		{label: tr.CloseProject(), icon: icons.Close, run: func() { w.closeProjectTab(tab) }},
		{label: tr.CloseOtherProjects(), disabled: len(w.projectTabs.Get()) < 2, run: func() { w.closeOtherProjectTabs(tab) }},
		{},
		{label: tr.MoveTabToNewWindow(), icon: icons.ExternalLink, disabled: len(w.projectTabs.Get()) < 2, run: func() { w.detachProjectTab(tab) }},
	}
	if len(w.otherProjectWindows()) > 0 {
		items = append(items, contextMenuItem{label: tr.MergeAllProjectWindows(), run: w.mergeAllProjectWindows})
	}
	w.contextMenu.open(items, core.Overlay{
		Label:        filepath.Base(tab.tree.root.Path),
		AnchorBounds: func() core.Bounds { return core.Bounds{Origin: at} },
		Placement:    core.PlaceBottom,
		Align:        core.AlignStart,
		Margin:       6,
	}, nil)
}

func (w *workbench) projectTabBar(cx *core.Scope) core.Node {
	return core.Show{
		When: func() bool { return len(w.projectTabs.Get()) >= 2 && !w.focusedViewMode() },
		Then: func(cx *core.Scope) core.Node {
			tr := locales.For(cx)
			hovered := core.NewSignal(cx, (*projectTab)(nil))
			macOS := cx.Env().OS() == core.OSMacOS
			return core.View{
				TestID:  "project-tabs",
				Role:    core.RoleTabList,
				Label:   tr.ProjectTabs(),
				Desktop: core.DesktopViewProps{WindowDrag: core.WindowDragOff},
				StyleFunc: func() core.Style {
					height := core.Points(34)
					padding := core.Edges{Left: 6, Right: 6, Top: 1, Bottom: 5}
					if w.compact.Get() {
						height = 30
						padding = core.Edges{Left: 6, Right: 6, Top: 1, Bottom: 4}
					}
					return core.Style{
						Direction:  core.Row,
						AlignItems: core.AlignCenter,
						Height:     core.Pt(height),
						Padding:    padding,
						FlexShrink: core.NoShrink,
					}
				},
				Children: []core.Node{
					core.Each(w.projectTabs.Get, func(tab *projectTab) string { return tab.tree.canonical }, func(cx *core.Scope, item func() *projectTab, index func() int) core.Node {
						tab := item()
						name := filepath.Base(tab.tree.root.Path)
						path := tab.tree.root.Path
						active := func() bool { return w.project.Get() == item().tree }
						isHovered := func() bool { return hovered.Get() == item() }
						divider := core.Show{
							When: func() bool { return index() > 0 },
							Then: func(cx *core.Scope) core.Node {
								return core.View{
									TestID: "project-tab.divider",
									StyleFunc: func() core.Style {
										height := core.Points(16)
										if w.compact.Get() {
											height = 14
										}
										color := core.Transparent
										i := index()
										tabs := w.projectTabs.Get()
										if i > 0 && i < len(tabs) {
											prev := tabs[i-1]
											curr := item()
											currentTree := w.project.Get()
											hoveredTab := hovered.Get()
											if currentTree != curr.tree && currentTree != prev.tree && hoveredTab != curr && hoveredTab != prev {
												color = cx.Palette().Border
											}
										}
										return core.Style{
											Width:      core.Pt(1),
											Height:     core.Pt(height),
											Background: color,
											FlexShrink: core.NoShrink,
										}
									},
								}
							},
						}
						closePos := core.Style{Position: core.Absolute, Top: core.Pt(0), Bottom: core.Pt(0), Right: core.Pt(8), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}
						if macOS {
							closePos = core.Style{Position: core.Absolute, Top: core.Pt(0), Bottom: core.Pt(0), Left: core.Pt(8), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}
						}
						closeButton := core.Show{
							When: isHovered,
							Then: func(cx *core.Scope) core.Node {
								return core.View{
									Style: closePos,
									Children: []core.Node{
										core.View{
											TestID:    "project-tab.close",
											Role:      core.RoleButton,
											NoFocus:   true,
											LabelFunc: func() string { return tr.CloseProjectTab(name) },
											Style:     center.Merge(core.Style{Width: core.Pt(18), Height: core.Pt(18), CornerRadius: 4}),
											StyleFunc: func() core.Style {
												return core.Style{
													Color: role(cx, "secondary")(),
													Hover: &core.Style{Background: cx.Palette().SurfaceHover, Color: role(cx, "icon")()},
												}
											},
											OnPress: func(core.PressEvent) { w.closeProjectTab(item()) },
											Children: []core.Node{
												icons.View(icons.Close, 12, ui.Inherited),
											},
										},
									},
								}
							},
						}
						tabButton := core.View{
							TestID:   "project-tab",
							Role:     core.RoleTab,
							Label:    name,
							Selected: active,
							Tooltip:  core.Text{Content: displayPath(path)},
							Style: core.Style{
								Direction:      core.Row,
								AlignItems:     core.AlignCenter,
								JustifyContent: core.JustifyCenter,
								FlexGrow:       1,
								FlexBasis:      core.Pt(0),
								FlexShrink:     core.Shrink(1),
								MinWidth:       core.Pt(0),
								Height:         core.Pct(100),
								CornerRadius:   8,
								Padding:        core.Symmetric(0, 30),
							},
							StyleFunc: func() core.Style {
								p := cx.Palette()
								style := core.Style{
									Background:   core.Transparent,
									FocusVisible: hoverStyle(cx).FocusVisible,
								}
								if active() {
									style.Background = p.Surface
									if border := p.Colors["islandBorder"]; border != core.Transparent {
										style.BorderWidth = 1
										style.BorderColor = border
									} else if !isDarkSurface(p.Background) {
										style.BorderWidth = 1
										style.BorderColor = p.Border.Faded(.45)
									}
								} else if isHovered() {
									style.Background = p.SurfaceHover
								}
								return style
							},
							OnPress: func(core.PressEvent) { w.switchProjectTab(item()) },
							OnMouseUp: func(e core.MouseButtonEvent) {
								if e.Button == core.MouseButtonMiddle {
									w.closeProjectTab(item())
								}
							},
							OnContextMenu: func(e core.ContextMenuEvent) { w.showProjectTabMenu(cx, item(), e.PagePosition) },
							Children: []core.Node{
								core.Text{
									TestID:   "project-tab.label",
									Content:  name,
									MaxLines: 1,
									Style: core.Style{
										MinWidth:   core.Pt(0),
										FlexShrink: core.Shrink(1),
										TextAlign:  core.TextAlignCenter,
									},
									StyleFunc: func() core.Style {
										s := w.textStyle(bodySize)
										if active() {
											s.Color = role(cx, "strong")()
										} else {
											s.Color = role(cx, "secondary")()
										}
										return s
									},
								},
							},
						}
						slot := core.View{
							TestID: "project-tab.slot",
							Style: row.Merge(core.Style{
								FlexGrow:   1,
								FlexBasis:  core.Pt(0),
								FlexShrink: core.Shrink(1),
								MinWidth:   core.Pt(0),
								Height:     core.Pct(100),
							}),
							OnMouseEnter: func(core.MouseEvent) { hovered.Set(item()) },
							OnMouseLeave: func(core.MouseEvent) {
								if hovered.Get() == item() {
									hovered.Set(nil)
								}
							},
							Children: []core.Node{tabButton, closeButton},
						}
						return core.Group{divider, slot}
					}),
				},
			}
		},
	}
}
