package workbench

import (
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/docking"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func workbenchTreeDisclosure(cx *core.Scope, cell base.TreeRow, testID string) core.Node {
	style := center.Merge(core.Style{Width: core.Pt(16), Height: core.Pt(20), FlexShrink: core.NoShrink})
	if !cell.Entry().Folder {
		return core.View{Style: style}
	}
	return base.Button{TestID: testID, NoFocus: true, LabelFunc: locales.For(cx).ToggleFolder,
		Expanded: cell.Expanded, Style: style,
		OnPress: func(core.PressEvent) { cell.TakeKeys(); cell.Toggle() },
		Children: []core.Node{icons.ViewOf(func() icons.Name {
			if cell.Expanded() {
				return icons.ChevronDown
			}
			return icons.ChevronRight
		}, 12, role(cx, "secondary"))}}
}

func (w *workbench) dockFrame(cx *core.Scope, tree *projectTree) core.Node {
	d := tree.docks
	tr := locales.For(cx)
	cx.Effect(func() {
		if w.openDialog.Get() != "" || w.focusedViewMode() || !w.chromePreferences.Get().ToolWindowBars || cx.Env().Lifecycle() != core.LifecycleActive {
			if d.stripeDrag.GetUntracked().id != "" {
				d.stripeDrag.Set(stripeDrag{})
			}
		}
	})
	cx.Effect(func() {
		if !w.gitIntegrationEnabled() && d.visible(gitPaneID) {
			w.hideDock(tree, gitPaneID)
		}
	})
	cx.Effect(func() {
		if w.project.Get() != tree {
			return
		}
		if d.stripeDrag.Get().id != "" {
			cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, func() {
				d.stripeDrag.Set(stripeDrag{})
			})
			return
		}
		pane := w.pane.Get()
		escapesToEditor := (pane != terminalPaneID && pane != pythonConsolePaneID) ||
			w.effectiveTerminalPreferences(projectRootPath(tree)).EscapeToEditor
		if pane == runPaneID {
			session := tree.executions.run.Get()
			escapesToEditor = session == nil || !session.findOpen.Get()
		}
		if pane == debugPaneID {
			session := tree.debug.session.Get()
			escapesToEditor = session == nil || !session.consoleTab.Get() || !session.findOpen.Get()
		}
		if _, tool := d.windowByID(pane); tool && escapesToEditor && w.openDialog.Get() == "" {
			if pane == runPaneID {
				cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, func() { core.TriggerBack(cx) })
				cx.OnBackPress(func() bool { return w.runAction(focusEditorID) })
				return
			}
			cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, func() { w.runAction(focusEditorID) })
		}
	})
	if d.builtViews == nil {
		d.builtViews = make(map[string]bool)
	}
	ensureHolder := func(id string) *core.Holder {
		if holder, ok := d.views[id]; ok {
			return holder
		}
		ref := d.contentRefs[id]
		if ref == nil {
			ref = new(core.Ref)
			d.contentRefs[id] = ref
		}
		holder := core.NewHolder(cx, func(cx *core.Scope) core.Node {
			d.builtViews[id] = true
			if _, builtin := toolWindowByID(id); builtin {
				return core.View{Ref: ref, Style: fill, Focusable: func() bool { return true },
					OnFocusIn: func() { w.focusDockContent(tree, id) },
					OnFocusOut: func() {
						if w.pane.Get() == id {
							w.pane.Set("")
						}
					},
					Children: []core.Node{w.dockContent(cx, tree, id)},
				}
			}
			return w.pluginToolWindowWrapper(cx, tree, id)
		})
		d.views[id] = holder
		cx.Cleanup(func() {
			if d.views[id] == holder {
				delete(d.views, id)
			}
		})
		return holder
	}
	for _, window := range toolWindows {
		ensureHolder(window.id)
	}
	handle := func() core.Style { return core.Style{Background: cx.Palette().Background} }
	sidePanel := func(side docking.Side, minSize core.Points) base.ResizablePanel {
		first := docking.Slot(side * 2)
		return base.ResizablePanel{
			Visible: func() bool {
				layout := d.layout.Get()
				return !w.focusedViewMode() && sideShown(layout, side) && (dockSlotShown(layout, first, false) || dockSlotShown(layout, first+1, false))
			},
			Size: func() core.Points { return core.Points(d.layout.Get().Sizes[side]) },
			OnResize: func(size core.Points) {
				d.resizeSide(side, float32(size))
			},
			MinSize: minSize,
			StyleFunc: func() core.Style {
				gap := w.metrics().gap
				switch side {
				case docking.Left:
					return core.Style{Margin: core.Edges{Right: gap}}
				case docking.Right:
					return core.Style{Margin: core.Edges{Left: gap}}
				default:
					return core.Style{Margin: core.Edges{Top: gap}}
				}
			},
			Children: []core.Node{w.dockSide(cx, tree, side, false)},
		}
	}
	widescreen := core.NewMemo(cx, func() bool { return w.chromePreferences.Get().Widescreen })
	grid := core.Dynamic(func(cx *core.Scope) core.Node {
		sides := func(middle base.ResizablePanel) base.ResizablePanelGroup {
			return base.ResizablePanelGroup{Axis: base.Horizontal, Style: fill, TestID: "editor-side-docks", HandleLabel: tr.ResizeSideDock(),
				HandleStyleFunc: handle, Panels: []base.ResizablePanel{sidePanel(docking.Left, 80), middle, sidePanel(docking.Right, 80)}}
		}
		bottom := func(top base.ResizablePanel) base.ResizablePanelGroup {
			return base.ResizablePanelGroup{Axis: base.Vertical, Style: fill, TestID: "workbench-docks", HandleLabel: tr.ResizeBottomDock(),
				HandleStyleFunc: handle, Panels: []base.ResizablePanel{top, sidePanel(docking.Bottom, 80)}}
		}
		editor := base.ResizablePanel{MinSize: 200, Visible: func() bool { return w.focusedViewMode() || d.layout.Get().Maximized == "" },
			Children: []core.Node{w.editorIsland(cx, tree)}}
		if widescreen.Get() {
			return sides(base.ResizablePanel{MinSize: 200, Visible: func() bool {
				layout := d.layout.Get()
				return w.focusedViewMode() || layout.Maximized == "" || sideShown(layout, docking.Bottom)
			}, Children: []core.Node{bottom(editor)}})
		}
		return bottom(base.ResizablePanel{MinSize: 60, Visible: func() bool {
			layout := d.layout.Get()
			return w.focusedViewMode() || layout.Maximized == "" || !sideShown(layout, docking.Bottom)
		}, Children: []core.Node{sides(editor)}})
	})
	var frameRef core.Ref
	return core.View{Ref: &frameRef, Style: fill.Merge(core.Style{Direction: core.Row}), Children: []core.Node{
		w.toolStripe(cx, tree, false),
		core.View{Style: fill, Children: []core.Node{
			grid, w.undockedSide(cx, tree, docking.Left), w.undockedSide(cx, tree, docking.Right), w.undockedSide(cx, tree, docking.Bottom),
		}},
		w.toolStripe(cx, tree, true),
		core.Show{When: func() bool { return d.stripeDrag.Get().id != "" }, Then: func(cx *core.Scope) core.Node {
			return core.View{
				TestID:    "stripe.drag.ghost",
				LabelFunc: func() string { return d.stripeDrag.Get().label },
				Style:     center.Merge(core.Style{Position: core.Absolute, ZIndex: 20, PointerEvents: core.PointerEventsNone, Opacity: core.Alpha(0.9), BorderWidth: 1}),
				StyleFunc: func() core.Style {
					drag := d.stripeDrag.Get()
					m, p := w.metrics(), cx.Palette()
					size := m.stripe
					x, y := drag.point.X-size/2, drag.point.Y-size/2
					if frame, ok := frameRef.Bounds(); ok {
						x -= frame.Origin.X
						y -= frame.Origin.Y
					}
					radius := core.Points(6)
					if w.compact.Get() {
						radius = 4
					}
					return core.Style{
						Left:         core.Pt(x),
						Top:          core.Pt(y),
						Width:        core.Pt(size),
						Height:       core.Pt(size),
						CornerRadius: radius,
						Background:   p.Colors["popup"],
						BorderColor:  p.Colors["popupBorder"],
						Color:        p.Colors["strong"],
						Shadows:      balloonShadows(p),
					}
				},
				Children: []core.Node{
					core.Dynamic(func(cx *core.Scope) core.Node {
						drag := d.stripeDrag.Get()
						if drag.icon == "" {
							return nil
						}
						return w.chromeIcon(drag.icon)
					}),
				},
			}
		}},
	}}
}

func dockSlotShown(layout docking.Layout, slot docking.Slot, floating bool) bool {
	id := layout.Visible[slot]
	mode := layout.ViewModes[id] == docking.Undocked && layout.Maximized == ""
	return id != "" && mode == floating
}

func (w *workbench) undockedSide(cx *core.Scope, tree *projectTree, side docking.Side) core.Node {
	first := docking.Slot(side * 2)
	shown := core.NewMemo(cx, func() bool {
		layout := tree.docks.layout.Get()
		return !w.focusedViewMode() && (dockSlotShown(layout, first, true) || dockSlotShown(layout, first+1, true))
	})
	return core.Show{When: shown.Get, Then: func(cx *core.Scope) core.Node {
		return core.View{Style: core.Style{Position: core.Absolute, ZIndex: 4}, StyleFunc: func() core.Style {
			layout := tree.docks.layout.Get()
			size := core.Pt(core.Points(layout.Sizes[side]))
			switch side {
			case docking.Left:
				return core.Style{Top: core.Pt(0), Bottom: core.Pt(0), Left: core.Pt(0), Width: size, MaxWidth: core.Pct(100)}
			case docking.Right:
				return core.Style{Top: core.Pt(0), Bottom: core.Pt(0), Right: core.Pt(0), Width: size, MaxWidth: core.Pct(100)}
			default:
				return core.Style{Left: core.Pt(0), Right: core.Pt(0), Bottom: core.Pt(0), Height: size, MaxHeight: core.Pct(100)}
			}
		}, Children: []core.Node{w.dockSide(cx, tree, side, true)}}
	}}
}

func (w *workbench) dockSide(cx *core.Scope, tree *projectTree, side docking.Side, floating bool) core.Node {
	d := tree.docks
	first := docking.Slot(side * 2)
	axis, length := base.Vertical, func(s core.Size) core.Points { return s.Height }
	minSplit := core.Points(60)
	if side == docking.Bottom {
		axis, length, minSplit = base.Horizontal, func(s core.Size) core.Points { return s.Width }, 120
	}
	hasFirst := func() bool { return dockSlotShown(d.layout.Get(), first, floating) }
	hasSecond := func() bool { return dockSlotShown(d.layout.Get(), first+1, floating) }
	size := core.NewSignal(cx, core.Points(0))
	return base.ResizablePanelGroup{
		Axis: axis, Style: fill, HandleLabel: locales.ResizeToolWindowSplit(cx),
		HandleStyleFunc: func() core.Style { return core.Style{Background: cx.Palette().Background} },
		OnLayout:        func(b core.Bounds) { size.Set(length(b.Size)) },
		OnResize: func(sizes []core.Points) {
			if len(sizes) == 2 && sizes[0]+sizes[1] > 0 {
				layout := d.layout.Get()
				layout.Splits[side] = float32(sizes[0] / (sizes[0] + sizes[1]))
				d.layout.Set(layout)
			}
		},
		Panels: []base.ResizablePanel{
			{Visible: hasFirst, MinSize: minSplit,
				StyleFunc: func() core.Style {
					if !hasSecond() {
						return core.Style{}
					}
					gap := w.metrics().gap
					if side == docking.Bottom {
						return core.Style{Margin: core.Edges{Right: gap}}
					}
					return core.Style{Margin: core.Edges{Bottom: gap}}
				},
				Size: func() core.Points {
					if !hasSecond() {
						return 0
					}
					return max(0, size.Get()-w.metrics().gap) * core.Points(d.layout.Get().Splits[side])
				},
				Children: []core.Node{w.dockSlot(cx, tree, first, floating)}},
			{Visible: hasSecond, MinSize: minSplit,
				Children: []core.Node{w.dockSlot(cx, tree, first+1, floating)}},
		},
	}
}

func (w *workbench) dockSlot(cx *core.Scope, tree *projectTree, slot docking.Slot, floating bool) core.Node {
	d := tree.docks
	visibleID := core.NewMemo(cx, func() string {
		layout := d.layout.Get()
		if !dockSlotShown(layout, slot, floating) {
			return ""
		}
		return layout.Visible[slot]
	})
	return core.Dynamic(func(cx *core.Scope) core.Node {
		id := visibleID.Get()
		if id == "" {
			return nil
		}
		if holder, ok := d.views[id]; ok {
			return core.View{Style: fill, Children: []core.Node{holder.Place()}}
		}
		return core.View{Style: fill, Children: []core.Node{w.pluginToolWindowWrapper(cx, tree, id)}}
	})
}

func (w *workbench) dockContent(cx *core.Scope, tree *projectTree, id string) core.Node {
	switch id {
	case projectPaneID:
		return w.projectPane(cx, tree)
	case structurePaneID:
		return core.View{TestID: "structure-tool-window", Role: core.RoleRegion, Label: locales.Structure(cx),
			Style: fill.Merge(core.Style{Overflow: core.Hidden}), StyleFunc: func() core.Style {
				return core.Style{CornerRadius: w.metrics().radius, Background: w.toolWindowSurface(cx)}
			}, Children: []core.Node{w.structureContent(cx, tree, nil)}}
	case commitPaneID:
		return w.commitView(cx, tree)
	case comparePaneID:
		return w.workingComparisonWindow(cx, tree)
	case bookmarksPaneID:
		return w.bookmarkPanel(cx, tree)
	case notificationsPane:
		return w.notificationsView(cx, tree)
	case mavenPaneID:
		return w.mavenToolWindowView(cx, tree)
	case gradlePaneID:
		return w.gradleToolWindowView(cx, tree)
	case remoteHostPaneID:
		return w.deploymentRemoteHostView(cx, tree)
	case documentationPaneID:
		return w.documentationView(cx, tree)
	case hierarchyPaneID:
		return w.goHierarchyView(cx, tree)
	case duplicatesPaneID:
		return w.duplicatesView(cx, tree)
	case coveragePaneID:
		return w.coverageView(cx, tree)
	case graphqlPaneID:
		return w.graphqlWindow(cx, tree)
	case frameworksPaneID:
		return w.frameworksView(cx, tree)
	case findPaneID:
		return w.findDockView(cx, tree)
	case usagesPaneID:
		return w.usagesDockView(cx, tree)
	case gitPaneID:
		return w.gitView(cx, tree)
	case gitHubActionsPaneID:
		return w.gitHubActionsToolWindowView(cx, tree)
	case svnPaneID:
		return w.svnToolWindowView(cx, tree)
	case runPaneID:
		return w.runView(cx, tree)
	case buildPaneID:
		return w.goBuildView(cx, tree)
	case servicesPaneID:
		return w.servicesView(cx, tree)
	case endpointsPaneID:
		return w.endpointsView(cx, tree)
	case profilerPaneID:
		return w.profilerView(cx, tree)
	case terminalPaneID:
		return w.terminalView(cx, tree)
	case pythonConsolePaneID:
		return w.pythonConsoleView(cx, tree)
	case plotsPaneID:
		return w.plotsToolWindowView(cx, tree)
	case jupyterVarsPaneID:
		return w.jupyterVariablesView(cx, tree)
	case debugPaneID:
		return w.debugView(cx, tree)
	case problemsPaneID:
		return w.goProblemsView(cx, tree)
	case todoPaneID:
		return w.todoView(cx, tree)
	}
	return nil
}

func (w *workbench) islandSurfaceStyle(cx *core.Scope, background core.Color) core.Style {
	style := core.Style{CornerRadius: w.metrics().radius, Background: background}
	if border := cx.Palette().Colors["islandBorder"]; border != core.Transparent {
		style.BorderWidth = 1
		style.BorderColor = border
	}
	return style
}

func (w *workbench) editorIsland(cx *core.Scope, tree *projectTree) core.Node {
	tabLayout := w.editorLayoutFor(cx, tree)
	return core.View{TestID: "editor-island", Style: fill.Merge(core.Style{Overflow: core.Hidden}), StyleFunc: func() core.Style {
		return w.islandSurfaceStyle(cx, cx.Palette().Surface)
	},
		OnFocusIn: func() { w.focusDockContent(tree, "editor") }, OnFocusOut: func() {
			if w.pane.Get() == "editor" {
				w.pane.Set("")
			}
		},
		Children: []core.Node{notice(cx, "document-error", w.fileError), core.Dynamic(func(cx *core.Scope) core.Node {
			layout := tabLayout.Get()
			if layout == nil {
				return nil
			}
			return w.editorLayoutView(cx, layout)
		})}}
}

func (w *workbench) projectPane(cx *core.Scope, t *projectTree) core.Node {
	tr := locales.For(cx)
	viewName := func() string { return t.projectViewName(tr) }
	title := base.Button{TestID: "project.view-switcher", LabelFunc: viewName,
		Style:     row.Merge(core.Style{Height: core.Pt(24), Gap: 3, Padding: core.Symmetric(2, 5), CornerRadius: 5}),
		StyleFunc: func() core.Style { return hoverStyle(cx) },
		Children: []core.Node{
			core.Text{ContentFunc: viewName, MaxLines: 1, Style: core.Style{FontWeight: ui.Semibold, TextOverflow: core.EllipsizeTail}, StyleFunc: func() core.Style { return w.textStyle(bodySize) }},
			icons.View(icons.ChevronDown, 11, role(cx, "textMuted")),
		}}
	switcher := menuButton(title, func() []desktop.MenuItem {
		return t.projectViews(tr)
	}, core.AlignStart, nil)
	options := iconButton(cx, "project.window-options", tr.ToolWindowOptions, icons.More, 24, nil)
	projectOptions := menuButton(options, func() []desktop.MenuItem { return w.projectViewMenuItems(t, tr) }, core.AlignEnd, nil)

	selectOpened := iconButton(cx, "project.select-opened", tr.ProjectSelectOpenedFile, icons.Locate, 22, t.revealActiveFile)
	expandSelected := iconButton(cx, "project.expand-selected", tr.ProjectExpandSelected, icons.ExpandAll, 22, t.expandSelected)
	expandSelected.Disabled = func() bool { return !t.canExpandSelected() }
	collapseAll := iconButton(cx, "project.collapse-all", tr.ProjectCollapseAll, icons.CollapseAll, 22, func() {
		t.activeExpansion().Set(nil)
	})
	header := core.View{Role: core.RoleToolbar, TestID: "project-header", Style: row.Merge(core.Style{Padding: core.Symmetric(0, 10), Gap: 2}),
		StyleFunc: func() core.Style { return core.Style{Height: core.Pt(w.metrics().header)} },
		Children: []core.Node{
			switcher, core.View{Style: fill},
			core.Show{When: func() bool { return !w.projectAlwaysSelectOpened.Get() }, Then: func(*core.Scope) core.Node { return selectOpened }},
			expandSelected, collapseAll, projectOptions,
			w.dockHideButton(cx, t, projectPaneID, "project.hide", tr.HideToolWindow),
		}}
	return core.View{TestID: "project-pane", Style: fill.Merge(core.Style{Overflow: core.Hidden}), StyleFunc: func() core.Style {
		return w.islandSurfaceStyle(cx, w.toolWindowSurface(cx))
	},
		OnContextMenu: func(e core.ContextMenuEvent) {
			showPopupMenu(cx, []desktop.MenuItem{w.menuAction(locales.For(cx), previewTabsID)}, e.PagePosition, nil)
		},
		Children: []core.Node{header, t.view(cx)}}
}

func (w *workbench) projectViewMenuItems(tree *projectTree, tr locales.Messages) []desktop.MenuItem {
	toggle := func(label string, checked bool, selectOption func()) desktop.MenuItem {
		return desktop.MenuItem{Label: label, Checkable: true, Checked: checked, OnSelect: selectOption}
	}
	items := []desktop.MenuItem{
		{Label: tr.ProjectBehavior(), Items: []desktop.MenuItem{
			toggle(tr.ProjectAlwaysSelectOpenedFile(), w.projectAlwaysSelectOpened.Get(), func() {
				w.storeSetting(w.projectAlwaysSelectOpened.Set(!w.projectAlwaysSelectOpened.Get()))
			}),
		}},
		{Label: tr.ProjectAppearance(), Items: []desktop.MenuItem{
			toggle(tr.ProjectShowRootPaths(), w.projectShowRootPaths.Get(), func() {
				w.storeSetting(w.projectShowRootPaths.Set(!w.projectShowRootPaths.Get()))
			}),
			toggle(tr.ProjectCompactMiddlePackages(), w.projectCompactFolders.Get(), func() {
				w.setProjectCompactFolders(!w.projectCompactFolders.Get())
			}),
		}},
		{Label: tr.ProjectSortBy(), Items: []desktop.MenuItem{
			{Label: tr.ProjectSortByName(), Checkable: true, Checked: true, Disabled: true},
			{Separator: true},
			toggle(tr.ProjectFoldersFirst(), w.projectFoldersFirst.Get(), func() {
				w.storeSetting(w.projectFoldersFirst.Set(!w.projectFoldersFirst.Get()))
				tree.revision.Update(func(n int) int { return n + 1 })
			}),
		}},
		{Separator: true},
	}
	return append(items, w.dockWindowMenuItems(tree, projectPaneID, tr)...)
}
