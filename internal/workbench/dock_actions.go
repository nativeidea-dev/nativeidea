package workbench

import (
	"maps"
	"slices"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"github.com/nativeidea-dev/nativeidea/internal/docking"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	projectPaneID       = "project"
	structurePaneID     = "structure"
	findPaneID          = "find"
	problemsPaneID      = "problems"
	comparePaneID       = "compare"
	usagesPaneID        = "usages"
	projectToolID       = "toolwindow.project"
	runToolID           = "toolwindow.run"
	buildToolID         = "toolwindow.build"
	debugToolID         = "toolwindow.debug"
	coverageToolID      = "toolwindow.coverage"
	servicesToolID      = "toolwindow.services"
	remoteHostPaneID    = "remoteHost"
	remoteHostToolID    = "toolwindow.remoteHost"
	compareToolID       = "toolwindow.compare"
	usagesToolID        = "toolwindow.usages"
	documentationPaneID = "documentation"
	documentationToolID = "toolwindow.documentation"
	hierarchyPaneID     = "hierarchy"
	hierarchyToolID     = "toolwindow.hierarchy"
	hideAllDocksID      = "toolwindow.hideAll"
	hideDockID          = "toolwindow.hideActive"
	lastDockID          = "toolwindow.jumpToLast"
	moveMoreID          = "toolwindow.moveMore"
)

type toolWindow struct {
	id, action string
	slot       docking.Slot
	icon       icons.Name
	onUse      bool
}

// Default stripe placement and order follow the workbench tool-window registrations
// (excluding deferred Database and Agents): LeftTop (Project, Commit),
// LeftBottom (Structure), BottomLeft (Terminal, Problems, Git),
// RightTop (Notifications).
var toolWindows = []toolWindow{
	{projectPaneID, projectToolID, docking.LeftTop, icons.ToolProject, false},
	{commitPaneID, commitToolID, docking.LeftTop, icons.ToolCommit, false},
	{comparePaneID, compareToolID, docking.LeftTop, icons.Diff, true},
	{structurePaneID, structureToolID, docking.LeftBottom, icons.Structure, false},
	{bookmarksPaneID, bookmarksToolID, docking.LeftBottom, icons.ToolBookmarks, true},
	{notificationsPane, notificationsID, docking.RightTop, icons.ToolNotifications, false},
	{mavenPaneID, mavenToolID, docking.RightTop, icons.ToolMaven, false},
	{gradlePaneID, gradleToolID, docking.RightTop, icons.GradleProject, false},
	{remoteHostPaneID, remoteHostToolID, docking.RightTop, icons.Remote, true},
	{coveragePaneID, coverageToolID, docking.RightTop, icons.ToolCoverage, true},
	{hierarchyPaneID, hierarchyToolID, docking.RightTop, icons.ToolHierarchy, true},
	{frameworksPaneID, frameworksToolID, docking.RightTop, icons.Layers, true},
	{plotsPaneID, plotsToolID, docking.RightTop, icons.FileImage, true},
	{documentationPaneID, documentationToolID, docking.RightBottom, icons.Info, true},
	{findPaneID, findDockID, docking.BottomLeft, icons.ToolFind, true},
	{runPaneID, runToolID, docking.BottomLeft, icons.ToolRun, true},
	{buildPaneID, buildToolID, docking.BottomLeft, icons.ToolBuild, true},
	{servicesPaneID, servicesToolID, docking.BottomLeft, icons.ToolServices, true},
	{terminalPaneID, terminalToolID, docking.BottomLeft, icons.Terminal, false},
	{debugPaneID, debugToolID, docking.BottomLeft, icons.ToolDebug, true},
	{profilerPaneID, profilerToolID, docking.BottomLeft, icons.Sliders, true},
	{pythonConsolePaneID, pythonConsoleToolID, docking.BottomLeft, icons.Python, true},
	{jupyterVarsPaneID, jupyterVarsToolID, docking.BottomLeft, icons.Variable, true},
	{problemsPaneID, problemsToolID, docking.BottomLeft, icons.ToolProblems, false},
	{usagesPaneID, usagesToolID, docking.BottomLeft, icons.ToolUsages, true},
	{duplicatesPaneID, duplicatesToolID, docking.BottomLeft, icons.ToolDuplicates, true},
	{todoPaneID, todoToolID, docking.BottomLeft, icons.Todo, true},
	{graphqlPaneID, graphqlShowID, docking.BottomLeft, icons.GraphQL, true},
	{gitPaneID, gitToolID, docking.BottomLeft, icons.ToolGit, false},
	{gitHubActionsPaneID, gitHubActionsToolID, docking.BottomLeft, icons.GitHub, true},
	{svnPaneID, svnToolID, docking.BottomLeft, icons.Branch, true},
}

func toolWindowByID(id string) (toolWindow, bool) {
	for _, window := range toolWindows {
		if window.id == id {
			return window, true
		}
	}
	return toolWindow{}, false
}

type projectDocks struct {
	layout            *core.Signal[docking.Layout]
	stashed           *core.Signal[*docking.Layout]
	lastUsed          string
	lastActive        string
	pendingFocus      string
	focusRequest      uint64
	contentRefs       map[string]*core.Ref
	views             map[string]*core.Holder
	builtViews        map[string]bool
	stripes           [2]stripeRefs
	stripeDrag        *core.Signal[stripeDrag]
	rememberSizes     func() bool
	pluginToolWindows func() []toolWindow
}

func (d *projectDocks) allWindows() []toolWindow {
	if d == nil || d.pluginToolWindows == nil {
		return toolWindows
	}
	extra := d.pluginToolWindows()
	if len(extra) == 0 {
		return toolWindows
	}
	out := make([]toolWindow, 0, len(toolWindows)+len(extra))
	out = append(out, toolWindows...)
	out = append(out, extra...)
	return out
}

func (d *projectDocks) windowByID(id string) (toolWindow, bool) {
	if w, ok := toolWindowByID(id); ok {
		return w, true
	}
	if d != nil && d.pluginToolWindows != nil {
		for _, w := range d.pluginToolWindows() {
			if w.id == id {
				return w, true
			}
		}
	}
	return toolWindow{}, false
}

func (w *workbench) newProjectDocks() *projectDocks {
	cx := w.cx
	return &projectDocks{
		layout:        core.NewSignalFunc(cx, docking.Default(), nil),
		stashed:       core.NewSignal(cx, (*docking.Layout)(nil)),
		contentRefs:   make(map[string]*core.Ref, len(toolWindows)),
		views:         make(map[string]*core.Holder, len(toolWindows)),
		stripeDrag:    core.NewSignal(cx, stripeDrag{}),
		rememberSizes: func() bool { return w.chromePreferences.Get().RememberToolWindowSizes },
		pluginToolWindows: func() []toolWindow {
			if w.plugins == nil {
				return nil
			}
			return w.plugins.dockToolWindows()
		},
	}
}

func isSessionContentDock(id string) bool {
	switch id {
	case findPaneID, usagesPaneID, runPaneID, debugPaneID, plotsPaneID:
		return true
	default:
		return false
	}
}

func (t *projectTree) restoreDocks(saved *docking.Layout, projectHidden bool) {
	layout := docking.Default()
	if saved != nil {
		layout = *saved
	} else if projectHidden {
		layout.Visible[docking.LeftTop] = ""
	}
	for slot, id := range layout.Visible {
		if isSessionContentDock(id) {
			layout.Visible[slot] = ""
		}
	}
	t.applyDockLayout(layout)
}

func scrubRemovedDockID(layout *docking.Layout, id string) {
	if layout == nil || id == "" {
		return
	}
	for slot, vis := range layout.Visible {
		if vis == id {
			layout.Visible[slot] = ""
		}
	}
	if layout.Maximized == id {
		layout.Maximized = ""
	}
	if _, ok := layout.Placements[id]; ok {
		layout.Placements = maps.Clone(layout.Placements)
		delete(layout.Placements, id)
	}
	if _, ok := layout.Orders[id]; ok {
		layout.Orders = maps.Clone(layout.Orders)
		delete(layout.Orders, id)
	}
	if _, ok := layout.Buttons[id]; ok {
		layout.Buttons = maps.Clone(layout.Buttons)
		delete(layout.Buttons, id)
	}
	if _, ok := layout.ViewModes[id]; ok {
		layout.ViewModes = maps.Clone(layout.ViewModes)
		delete(layout.ViewModes, id)
	}
	if _, ok := layout.WindowSizes[id]; ok {
		layout.WindowSizes = maps.Clone(layout.WindowSizes)
		delete(layout.WindowSizes, id)
	}
	if _, ok := layout.MaximizedWindows[id]; ok {
		layout.MaximizedWindows = maps.Clone(layout.MaximizedWindows)
		delete(layout.MaximizedWindows, id)
	}
}

func (t *projectTree) applyDockLayout(layout docking.Layout) {
	scrubRemovedDockID(&layout, "endpoints")
	defaults := docking.Default()
	for side, size := range layout.Sizes {
		if size <= 0 {
			layout.Sizes[side] = defaults.Sizes[side]
		}
		if ratio := layout.Splits[side]; ratio <= 0 || ratio >= 1 {
			layout.Splits[side] = defaults.Splits[side]
		}
	}
	for slot, id := range layout.Visible {
		window, known := t.docks.windowByID(id)
		if !known || layout.Slot(id, window.slot) != docking.Slot(slot) || !t.dockHasContent(id) {
			layout.Visible[slot] = ""
		}
		switch layout.Visible[slot] {
		case todoPaneID:
			t.todo.used.Set(true)
		case graphqlPaneID:
			t.graphql.used.Set(true)
		}
	}
	if layout.Maximized != "" {
		if !slices.Contains(layout.Visible[:], layout.Maximized) {
			layout.Maximized = ""
		} else if !layout.MaximizedWindows[layout.Maximized] {
			layout.SetMaximized(layout.Maximized, true)
		}
	}
	t.docks.layout.Set(layout)
	t.docks.stashed.Set(nil)
}

func (t *projectTree) toolWindowAvailable(id string) bool {
	switch id {
	case mavenPaneID:
		return mavenProjectPresent(t)
	case gradlePaneID:
		return gradleProjectPresent(t)
	case gitPaneID:
		return t.w == nil || t.w.gitIntegrationEnabled()
	default:
		return true
	}
}

func (t *projectTree) dockHasContent(id string) bool {
	if !t.toolWindowAvailable(id) {
		return false
	}
	switch id {
	case usagesPaneID:
		return t.usages.active.Get() != nil
	case terminalPaneID:
		return t.terminals.active.Get() != nil
	case pythonConsolePaneID:
		return t.pythonConsole != nil && t.pythonConsole.used.Get()
	case plotsPaneID:
		return t.plots != nil && t.plots.used.Get()
	case jupyterVarsPaneID:
		return t.jupyter != nil && t.jupyter.used.Get()
	case comparePaneID:
		return t.git.comparison.Get() != nil
	case frameworksPaneID:
		return t.frameworks != nil && t.frameworks.snapshot.Get().Any()
	case gitHubActionsPaneID:
		return t.git.actionsOpened.Get()
	case svnPaneID:
		return t.svn != nil && t.svn.available.Get()
	default:
		return true
	}
}

func (d *projectDocks) visible(id string) bool {
	layout := d.layout.Get()
	slot := slices.Index(layout.Visible[:], id)
	return id != "" && slot >= 0 && sideShown(layout, docking.Slot(slot).Side())
}

func sideShown(layout docking.Layout, side docking.Side) bool {
	maximized := slices.Index(layout.Visible[:], layout.Maximized)
	return layout.Maximized == "" || maximized < 0 || docking.Slot(maximized).Side() == side
}

func (d *projectDocks) show(id string) {
	window, ok := d.windowByID(id)
	if !ok {
		return
	}
	layout := d.layout.Get()
	slot := layout.Slot(id, window.slot)
	wasMaximized := layout.Maximized
	if layout.MaximizedWindows[id] {
		layout.Maximized = id
	} else if !sideShown(layout, slot.Side()) || layout.Maximized != id && layout.Maximized == layout.Visible[slot] {
		layout.Maximized = ""
	}
	d.lastUsed, d.lastActive = id, id
	if layout.Visible[slot] != id || !layout.HasButton(id, window.onUse) || layout.Maximized != wasMaximized {
		if layout.Visible[slot] != id && d.rememberSizes() {
			if size := layout.WindowSizes[id][slot.Side()]; size > 0 {
				layout.Sizes[slot.Side()] = size
			}
		}
		layout.Visible[slot] = id
		layout.SetButton(id, true)
		d.layout.Set(layout)
	}
	d.stashed.Set(nil)
}

func (d *projectDocks) resizeSide(side docking.Side, size float32) {
	layout := d.layout.Get()
	layout.ResizeSide(side, size, d.rememberSizes())
	d.layout.Set(layout)
}

func (w *workbench) hideDock(tree *projectTree, id string) {
	if id == "" {
		return
	}
	d := tree.docks
	if d.pendingFocus == id {
		d.pendingFocus = ""
	}
	layout := d.layout.Get()
	if slot := slices.Index(layout.Visible[:], id); slot >= 0 {
		layout.Visible[slot] = ""
		if layout.Maximized == id {
			layout.Maximized = layout.Visible[slot^1]
		}
		d.layout.Set(layout)
		wasActive := d.lastActive == id
		if wasActive {
			d.lastActive = ""
		}
		if pane := w.pane.Get(); pane == id || pane == "" && wasActive {
			w.focusActiveEditor()
		}
	}
}

func (w *workbench) removeDockButton(tree *projectTree, id string) {
	w.cx.Batch(func() {
		w.hideDock(tree, id)
		layout := tree.docks.layout.Get()
		layout.SetButton(id, false)
		tree.docks.layout.Set(layout)
	})
}

// When ToggleToolWindowsOnShortcut is enabled, a shortcut hides any open tool
// window regardless of focus. Otherwise, the first press focuses an open
// unfocused window and a second press hides it.
func (w *workbench) hideFocusedDock(tree *projectTree, id string) bool {
	if !tree.docks.visible(id) {
		return false
	}
	if !w.chromePreferences.Get().ToggleToolWindowsOnShortcut && w.pane.Get() != id {
		return false
	}
	w.hideDock(tree, id)
	return true
}

func (w *workbench) focusDock(tree *projectTree, id string, focus func()) {
	d := tree.docks
	d.focusRequest++
	request := d.focusRequest
	d.pendingFocus = id
	w.cx.Post(func() {
		if d.focusRequest != request {
			return
		}
		if w.project.Get() == tree && d.visible(id) && w.openDialog.Get() == "" {
			focus()
			// AppKit can focus another panel while reparenting a native control.
			// Wait for the requested focus event, with a fallback if it cannot land.
			w.cx.AfterFunc(250*time.Millisecond, func() {
				if d.focusRequest == request {
					d.pendingFocus = ""
				}
			})
		} else {
			d.pendingFocus = ""
		}
	})
}

func (w *workbench) hideAllDocksLabel(tr locales.Messages) string {
	if tree := w.project.Get(); tree != nil && tree.docks.stashed.Get() != nil {
		return tr.RestoreToolWindows()
	}
	return tr.HideAllToolWindows()
}

func (w *workbench) hideAllDocks() {
	tree := w.project.Get()
	d := tree.docks
	layout := d.layout.Get()
	w.cx.Batch(func() {
		if layout.Visible != (docking.Visible{}) {
			snapshot := layout
			d.stashed.Set(&snapshot)
			layout.Visible = docking.Visible{}
			layout.Maximized = ""
			d.layout.Set(layout)
			if _, focused := d.windowByID(w.pane.Get()); focused {
				w.focusActiveEditor()
			}
		} else if stashed := d.stashed.Get(); stashed != nil {
			// Keep placement and stripe changes made while the windows were hidden.
			if stashed.Maximized != "" {
				layout.Maximized = stashed.Maximized
			}
			for _, id := range stashed.Visible {
				if window, known := d.windowByID(id); known {
					layout.Visible[layout.Slot(id, window.slot)] = id
				}
			}
			tree.applyDockLayout(layout)
		}
	})
}

func (w *workbench) dockActions(projectRequired func(locales.Messages) string) actionCatalog {
	windowMenu := locales.Messages.WindowMenu
	modifier := "alt+"
	if w.cx.Env().OS() == core.OSMacOS {
		modifier = "mod+"
	}
	activate := func(id, pane, shortcut string, label, reason func(locales.Messages) string) workbenchAction {
		return workbenchAction{id: id, label: label, menu: windowMenu, shortcut: shortcut, keyWhen: core.KeyAlways,
			reason: reason, run: func() {
				tree := w.project.Get()
				if !w.hideFocusedDock(tree, pane) {
					tree.docks.show(pane)
					w.focusDock(tree, pane, func() { tree.docks.contentRefs[pane].Focus() })
				}
			}}
	}
	mavenRequired := func(tr locales.Messages) string {
		if why := projectRequired(tr); why != "" {
			return why
		}
		if !mavenProjectPresent(w.project.Get()) {
			return tr.MavenToolWindowNeedsProject()
		}
		return ""
	}
	gradleRequired := func(tr locales.Messages) string {
		if why := projectRequired(tr); why != "" {
			return why
		}
		if !gradleProjectPresent(w.project.Get()) {
			return tr.GradleToolWindowNeedsProject()
		}
		return ""
	}
	return actionCatalog{
		activate(documentationToolID, documentationPaneID, "", locales.Messages.Documentation, projectRequired),
		activate(hierarchyToolID, hierarchyPaneID, "", locales.Messages.Hierarchy, projectRequired),
		activate(mavenToolID, mavenPaneID, "", locales.Messages.MavenToolWindow, mavenRequired),
		activate(gradleToolID, gradlePaneID, "", locales.Messages.GradleToolWindow, gradleRequired),
		activate(remoteHostToolID, remoteHostPaneID, "", locales.Messages.DeploymentRemoteHostTitle, projectRequired),
		activate(duplicatesToolID, duplicatesPaneID, "", locales.Messages.Duplicates, projectRequired),
		{id: locateDuplicatesID, label: locales.Messages.LocateDuplicates, menu: locales.Messages.CodeMenu, reason: projectRequired,
			run: func() { w.openDialog.Set(locateDuplicatesID) }},
		activate(runToolID, runPaneID, modifier+"4", locales.Messages.Run, projectRequired),
		activate(buildToolID, buildPaneID, "", locales.Messages.BuildMenu, projectRequired),
		activate(debugToolID, debugPaneID, modifier+"5", locales.Messages.Debug, projectRequired),
		activate(usagesToolID, usagesPaneID, "", locales.Messages.GoFindUsages, projectRequired),
		{id: servicesToolID, label: locales.Messages.Services, menu: windowMenu, shortcut: modifier + "8", keyWhen: core.KeyAlways,
			reason: projectRequired, run: w.toggleServices},
		{id: compareToolID, label: locales.Messages.Compare, menu: windowMenu, reason: func(tr locales.Messages) string {
			if why := projectRequired(tr); why != "" {
				return why
			}
			if !w.project.Get().dockHasContent(comparePaneID) {
				return tr.NoGitWorktreeComparison()
			}
			return ""
		}, run: func() {
			tree := w.project.Get()
			if !w.hideFocusedDock(tree, comparePaneID) {
				tree.docks.show(comparePaneID)
				w.focusDock(tree, comparePaneID, tree.docks.contentRefs[comparePaneID].Focus)
			}
		}},
		{id: hideAllDocksID, label: w.hideAllDocksLabel, menu: windowMenu, shortcut: "mod+shift+f12", keyWhen: core.KeyAlways,
			reason: projectRequired, run: w.hideAllDocks},
		{id: hideDockID, label: locales.Messages.HideActiveToolWindow, menu: windowMenu, shortcut: "shift+escape", keyWhen: core.KeyAlways,
			reason: projectRequired, run: func() {
				tree := w.project.Get()
				id := w.pane.Get()
				if _, ok := tree.docks.windowByID(id); !ok {
					id = tree.docks.lastActive
				}
				if id != "" {
					w.hideDock(tree, id)
				}
			}},
		{id: lastDockID, label: locales.Messages.JumpToLastToolWindow, menu: windowMenu, shortcut: "f12", keyWhen: core.KeyAlways,
			reason: projectRequired, run: func() {
				tree := w.project.Get()
				id := tree.docks.lastUsed
				if id == "" {
					id = projectPaneID
				}
				if window, ok := tree.docks.windowByID(id); ok {
					if w.pane.Get() != id || !tree.docks.visible(id) {
						if tree.docks.visible(id) {
							w.focusDock(tree, id, func() { tree.docks.contentRefs[id].Focus() })
						} else {
							w.runAction(window.action)
						}
					}
				}
			}},
		{id: moveMoreID, label: locales.Messages.MoveMoreToolWindows, menu: windowMenu, reason: projectRequired,
			run: func() { w.storeSetting(w.moreToolsRight.Set(!w.moreToolsRight.Get())) }},
	}
}

func (w *workbench) toolWindowMenu(tr locales.Messages, overflow bool) []desktop.MenuItem {
	var menu []desktop.MenuItem
	tree := w.project.Get()
	windows := toolWindows
	if tree != nil {
		windows = tree.docks.allWindows()
	}
	collator := collate.New(language.Make(w.cx.Env().Locale()), collate.Loose, collate.Numeric)
	if overflow {
		name := func(window toolWindow) string { return w.actions.byID(window.action).label(tr) }
		windows = slices.SortedStableFunc(slices.Values(windows), func(a, b toolWindow) int {
			return collator.CompareString(name(a), name(b))
		})
	}
	for _, window := range windows {
		if (window.id == mavenPaneID || window.id == gradlePaneID) && (tree == nil || !tree.toolWindowAvailable(window.id)) {
			continue
		}
		if window.id == gitPaneID && !w.gitIntegrationEnabled() {
			continue
		}
		if window.id == comparePaneID && (tree == nil || !tree.dockHasContent(comparePaneID)) {
			continue
		}
		if overflow && (window.id == pythonConsolePaneID || window.id == plotsPaneID || window.id == jupyterVarsPaneID) && tree != nil && !tree.isPythonProject() && !tree.dockHasContent(window.id) {
			continue
		}
		if overflow && window.id == gitHubActionsPaneID && (tree == nil || !tree.dockHasContent(gitHubActionsPaneID)) {
			continue
		}
		if overflow && window.id == svnPaneID && (tree == nil || !tree.dockHasContent(svnPaneID)) {
			continue
		}
		if window.id == frameworksPaneID && (tree == nil || !tree.dockHasContent(frameworksPaneID)) {
			continue
		}
		if window.id == commitPaneID && tree != nil && !w.nonModalCommit(tree) {
			continue
		}
		if overflow && tree != nil {
			layout := tree.docks.layout.Get()
			if layout.HasButton(window.id, window.onUse) || tree.docks.visible(window.id) {
				continue
			}
		}
		item := w.menuAction(tr, window.action)
		item.Icon = desktop.MenuIcon{SVG: window.icon.SVG(w.cx.Dark(), 16)}
		menu = append(menu, item)
	}
	if !overflow {
		slices.SortStableFunc(menu, func(a, b desktop.MenuItem) int { return collator.CompareString(a.Label, b.Label) })
		return append(menu, desktop.MenuItem{Separator: true}, w.menuAction(tr, hideAllDocksID))
	}
	return menu
}
