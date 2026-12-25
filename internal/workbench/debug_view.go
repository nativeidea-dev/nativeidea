package workbench

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/google/go-dap"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/docking"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) debugView(cx *core.Scope, tree *projectTree) core.Node {
	tr, state := locales.For(cx), tree.debug
	hovered, menuOpen := core.NewSignal(cx, false), core.NewSignal(cx, false)
	requestClose, closeDialog := executionTabClosing(cx, "debug.terminate",
		func(s *goDebugSession) string { return s.config.Name }, func(s *goDebugSession) bool { return s.active.Get() },
		func(s *goDebugSession) bool { return w.effectiveRunPreferences(tree.root.Path).ConfirmTerminate },
		func(s *goDebugSession) { w.disableRunConfirmation(tree.root.Path, "ConfirmTerminate") },
		func(s *goDebugSession) { w.closeDebugTab(tree, s) })
	cx.Effect(func() {
		if w.pane.Get() == debugPaneID && w.openDialog.Get() == "" {
			cx.OnKeyWith("mod+w", core.KeyOptions{When: core.KeyNotEditing}, func() {
				if session := state.session.Get(); session != nil {
					requestClose(session)
				} else {
					w.hideDock(tree, debugPaneID)
				}
			})
		}
	})
	tabs := core.Show{When: func() bool { return len(state.tabs.Get()) != 0 }, Then: func(cx *core.Scope) core.Node {
		return core.Scroll{Horizontal: true, HideIndicator: true, Style: core.Style{Height: core.Pt(28), MinWidth: core.Pt(0), FlexShrink: core.Shrink(1)},
			Children: []core.Node{base.Tabs{TestID: "debug.tabs", LabelFunc: tr.DebugSessions,
				Style: row.Merge(core.Style{Height: core.Pt(28), Gap: 2}),
				Children: []core.Node{core.Each(state.tabs.Get, func(s *goDebugSession) *goDebugSession { return s },
					func(cx *core.Scope, session func() *goDebugSession, _ func() int) core.Node {
						return w.debugTab(cx, tree, session(), requestClose)
					})},
			}},
		}
	}}
	return core.View{TestID: "debug-tool-window", Role: core.RoleRegion, LabelFunc: tr.Debug, Style: fill.Merge(core.Style{Overflow: core.Hidden}),
		OnMouseEnter: func(core.MouseEvent) { hovered.Set(true) },
		OnMouseLeave: func(core.MouseEvent) { hovered.Set(false) },
		StyleFunc: func() core.Style {
			return core.Style{Background: w.toolWindowSurface(cx), CornerRadius: w.metrics().radius}
		},
		Children: []core.Node{
			w.executionHeader(cx, tree, debugPaneID, tr.Debug, hovered.Get, menuOpen, tabs),
			core.Dynamic(func(cx *core.Scope) core.Node {
				s := state.session.Get()
				if s == nil {
					return executionEmpty(cx, "debug.empty", tr.DebugEmpty, core.Text{ContentFunc: func() string {
						return tr.DebugEmptyHint(cx.KeyLabel(w.primaryShortcut(w.actions.byID(debugGoID))))
					}})
				}
				return w.debugSessionView(cx, tree, s)
			}),
			closeDialog,
		}}
}

func (w *workbench) debugTab(cx *core.Scope, tree *projectTree, session *goDebugSession, requestClose func(...*goDebugSession)) core.Node {
	tr := locales.For(cx)
	close := func() { requestClose(session) }
	selected := func() bool { return tree.debug.session.Get() == session }
	pin := func() { session.pinned.Set(!session.pinned.Get()) }
	return core.View{OnMouseDown: w.withMouseKeymap(nil), OnContextMenu: func(e core.ContextMenuEvent) {
		pinLabel := tr.PinTab()
		if session.pinned.Get() {
			pinLabel = tr.UnpinTab()
		}
		tabs := tree.debug.tabs.Get()
		others := slices.DeleteFunc(slices.Clone(tabs), func(tab *goDebugSession) bool { return tab == session })
		showPopupMenu(cx, []desktop.MenuItem{
			{Label: tr.CloseTab(), OnSelect: close},
			{Label: tr.CloseAllTabs(), OnSelect: func() { requestClose(tabs...) }},
			{Label: tr.CloseOtherTabs(), Disabled: len(others) == 0, OnSelect: func() {
				tree.debug.session.Set(session)
				requestClose(others...)
			}},
			{Separator: true},
			{Label: pinLabel, Icon: desktop.MenuIcon{SVG: icons.Pin.SVG(cx.Dark(), 14)}, OnSelect: pin},
		}, e.PagePosition, nil)
	}, OnMouseUp: func(e core.MouseButtonEvent) {
		if e.Button == core.MouseButtonMiddle {
			close()
		}
	}, Children: []core.Node{
		base.Tab{TestID: "debug.tab", Label: session.config.Name, Tooltip: core.Text{ContentFunc: session.status.Get},
			Selected: selected, OnPress: func(core.PressEvent) { tree.debug.session.Set(session) },
			Style:     row.Merge(core.Style{Gap: 6, Height: core.Pt(22), Padding: core.Edges{Left: 9, Right: 6}, CornerRadius: 6, BorderWidth: 1}),
			StyleFunc: func() core.Style { return w.executionTabStyle(cx, debugPaneID, selected()) },
			Children: []core.Node{
				icons.ViewOf(func() glyph {
					if session.config.TypeID == "spring-boot" {
						return runConfigGlyph(session.config)
					}
					return icons.Debug
				}, 14, nil),
				core.Text{Content: session.config.Name, MaxLines: 1, Style: core.Style{MaxWidth: core.Pt(230)}, StyleFunc: func() core.Style {
					if !session.active.Get() {
						return core.Style{FontStyle: core.FontStyleItalic}
					}
					return core.Style{}
				}},
				executionTabTrailing(cx, "debug.tab", session.config.Name, session.pinned.Get, pin, close),
			}},
	}}
}

func (w *workbench) closeDebugTab(tree *projectTree, session *goDebugSession) {
	tabs := tree.debug.tabs.Get()
	index := slices.Index(tabs, session)
	if w.project.Get() != tree || index < 0 {
		return
	}
	session.cancel()
	tabs = slices.Delete(slices.Clone(tabs), index, index+1)
	w.cx.Batch(func() {
		tree.debug.tabs.Set(tabs)
		if len(tabs) == 0 {
			tree.debug.session.Set(nil)
			w.removeDockButton(tree, debugPaneID)
		} else if tree.debug.session.Get() == session {
			tree.debug.session.Set(tabs[min(index, len(tabs)-1)])
		}
	})
}

func (w *workbench) debugSessionView(cx *core.Scope, tree *projectTree, session *goDebugSession) core.Node {
	tr := locales.For(cx)
	button := func(id string, icon glyph) base.Button {
		action := w.actions.byID(id)
		b := iconButton(cx, id, func() string { return action.label(tr) }, icon, 24, func() { w.runAction(id) })
		b.Disabled = func() bool { return action.unavailable(tr, w.pane.Get()) != "" }
		b.StyleFunc = func() core.Style {
			style := hoverStyle(cx)
			if b.Disabled() {
				style.Opacity = core.Alpha(.42)
			}
			return style
		}
		return b
	}
	stop := iconButton(cx, "debug.stop", tr.StopExecution, icons.Stop, 24, session.cancel)
	stop.Disabled = func() bool { return !session.active.Get() }
	stop.StyleFunc = func() core.Style {
		style := hoverStyle(cx)
		if stop.Disabled() {
			style.Opacity = core.Alpha(.42)
		}
		return style
	}
	sep := core.View{Style: core.Style{Width: core.Pt(1), Height: core.Pt(16), Margin: core.Symmetric(0, 5)},
		StyleFunc: func() core.Style { return core.Style{Background: role(cx, "border")()} }}
	mute := runToggle(cx, "debug.mute", func() string {
		if tree.debug.muted.Get() {
			return tr.DebugUnmute()
		}
		return tr.DebugMute()
	}, icons.MuteBreakpoints, tree.debug.muted.Get, func() { w.toggleDebugMute(tree) })
	actions := core.View{TestID: "debug.actions", Role: core.RoleToolbar, LabelFunc: tr.DebugActions,
		Style: row.Merge(core.Style{Gap: 2, Wrap: core.Wrap, MinWidth: core.Pt(0)}), Children: []core.Node{
			button(debugRerunID, icons.Rerun), stop, sep,
			button(debugContinueID, icons.Resume), button(debugPauseID, icons.Pause),
			button(debugStepOverID, icons.StepOver), button(debugStepInID, icons.StepInto), button(debugStepOutID, icons.StepOut), sep,
			iconButton(cx, "debug.breakpoints", tr.DebugBreakpoints, icons.ViewBreakpoints, 24, func() { w.openBreakpointsDialog(nil) }),
			mute,
			popupButton(iconButton(cx, "debug.more", tr.DebugMore, icons.MoreVertical, 24, nil), func() []desktop.MenuItem {
				menuIcon := func(icon glyph) desktop.MenuIcon { return desktop.MenuIcon{SVG: icon.SVG(cx.Dark(), 16)} }
				item := func(id string, icon glyph) desktop.MenuItem {
					entry := w.menuAction(tr, id)
					entry.Icon = menuIcon(icon)
					return entry
				}
				return []desktop.MenuItem{
					item(debugForceOverID, icons.ForceStepOver),
					item(debugForceInID, icons.ForceStepInto),
					item(debugSmartInID, icons.SmartStepInto),
					{Separator: true},
					item(debugRunToID, icons.RunToCursor),
					item(debugForceRunToID, icons.ForceRunToCursor),
					{Separator: true},
					item(debugShowPointID, icons.ShowCurrentFrame),
					{Separator: true},
					item(debugEvaluateID, icons.EvaluateExpression),
					{Label: tr.DebugResetFrame(), Icon: menuIcon(icons.RestartFrame), Disabled: true},
					{Separator: true},
					{Label: tr.DebugDumpThreads(), Icon: menuIcon(icons.ThreadDump), Disabled: !session.active.Get(),
						OnSelect: func() { w.captureDebugThreadDump(tree, session) }},
				}
			}),
		}}
	session.ensureNativeState(cx)
	viewTab := func(tabID, id string, name func() string) base.Tab {
		selected := func() bool { return session.activeDebugViewTab() == tabID }
		return base.Tab{TestID: id, LabelFunc: name, Selected: selected, OnPress: func(core.PressEvent) {
			session.setDebugViewTab(cx, tabID)
			if tabID == debugViewDisassembly {
				ns := session.ensureNativeState(cx)
				if len(ns.disasmLines.GetUntracked()) == 0 {
					w.loadSessionDisassembly(tree, session, ns.disasmRef.GetUntracked(), 48)
				}
			}
			if tabID == debugViewMemory {
				ns := session.ensureNativeState(cx)
				if ns.memoryDump.GetUntracked() == nil && strings.TrimSpace(ns.memoryExpr.GetUntracked()) != "" {
					w.readSessionMemory(tree, session, ns.memoryExpr.GetUntracked(), ns.memoryCount.GetUntracked())
				}
			}
		},
			Style: row.Merge(core.Style{Height: core.Pt(24), Padding: core.Symmetric(0, 8), CornerRadius: 4}), StyleFunc: func() core.Style {
				style := hoverStyle(cx)
				style.Color = role(cx, "text")()
				if selected() {
					style.Background = role(cx, "toolbarSelected")()
					style.Hover = &core.Style{Background: style.Background}
				}
				return style
			}, Children: []core.Node{core.Text{ContentFunc: name, MaxLines: 1}}}
	}
	variablesTab := core.View{OnContextMenu: func(e core.ContextMenuEvent) {
		showPopupMenu(cx, []desktop.MenuItem{{Label: tr.DebugFocusOnBreakpoint(), Checkable: true, Checked: w.debugFocusOnBreakpoint.Get(),
			OnSelect: func() { w.storeSetting(w.debugFocusOnBreakpoint.Set(!w.debugFocusOnBreakpoint.Get())) }}}, e.PagePosition, nil)
	}, Children: []core.Node{viewTab(debugViewVariables, "debug.variables-tab", tr.DebuggerThreads)}}
	viewTabs := core.Dynamic(func(cx *core.Scope) core.Node {
		tabNodes := []core.Node{
			variablesTab,
			viewTab(debugViewConsole, "debug.console-tab", tr.DebugConsole),
		}
		if isNativeDebugSession(session) {
			tabNodes = append(tabNodes,
				viewTab(debugViewMemory, "debug.memory-tab", tr.DebugMemory),
				viewTab(debugViewDisassembly, "debug.disassembly-tab", tr.DebugDisassembly),
			)
		}
		ns := session.ensureNativeState(cx)
		if ns.threadDumpBusy.Get() || ns.threadDumpText.Get() != "" || ns.threadDumpErr.Get() != "" {
			tabNodes = append(tabNodes, viewTab(debugViewThreadDump, "debug.threaddump-tab", tr.ServicesThreadDump))
		}
		return base.Tabs{LabelFunc: tr.DebugViews, Style: row.Merge(core.Style{Gap: 2}), Children: tabNodes}
	})
	return core.View{Style: fill, Children: []core.Node{
		core.Text{TestID: "debug-status", Role: core.RoleStatus, LiveRegion: core.LiveRegionPolite, ContentFunc: session.status.Get,
			Style: core.Style{Position: core.Absolute, Width: core.Pt(1), Height: core.Pt(1), Overflow: core.Hidden}},
		core.View{TestID: "debug.toolbar", Style: row.Merge(core.Style{MinHeight: core.Pt(32), Gap: 8, Wrap: core.Wrap,
			Padding: core.Edges{Left: 4, Right: 8, Top: 2, Bottom: 2}, Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
			StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} }, Children: []core.Node{
				actions,
				viewTabs,
			}},
		w.debugpyMissingBanner(cx, tree, session),
		w.dapMissingBanner(cx, tree, session),
		core.Dynamic(func(cx *core.Scope) core.Node {
			switch session.activeDebugViewTab() {
			case debugViewConsole:
				return w.debugConsoleView(cx, tree, session)
			case debugViewMemory:
				return w.debugMemoryView(cx, tree, session)
			case debugViewDisassembly:
				return w.debugDisassemblyView(cx, tree, session)
			case debugViewThreadDump:
				return w.debugThreadDumpView(cx, tree, session)
			default:
				side := tree.docks.layout.Get().Slot(debugPaneID, docking.BottomLeft).Side() != docking.Bottom
				return w.debugInspectView(cx, tree, session, side)
			}
		}),
	}}
}

func (w *workbench) debugInspectView(cx *core.Scope, tree *projectTree, session *goDebugSession, side bool) core.Node {
	tr := locales.For(cx)
	axis, framesMin, varsMin := base.Horizontal, core.Points(160), core.Points(200)
	if side {
		axis, framesMin, varsMin = base.Vertical, 64, 64
	}
	size := core.NewSignal(cx, core.Points(0))
	return base.ResizablePanelGroup{TestID: "debug.split", Axis: axis, Style: fill, HandleLabel: tr.ResizeDebug(),
		HandleStyleFunc: func() core.Style { return core.Style{Background: role(cx, "line")()} },
		OnLayout: func(bounds core.Bounds) {
			if side {
				size.Set(bounds.Size.Height)
			} else {
				size.Set(bounds.Size.Width)
			}
		}, Panels: []base.ResizablePanel{
			{MinSize: framesMin, Size: func() core.Points { return size.Get() * .34 },
				Children: []core.Node{w.debugFrames(cx, tree, session)}},
			{MinSize: varsMin, Children: []core.Node{w.debugVariables(cx, tree, session)}},
		},
	}
}

func (w *workbench) debugFrames(cx *core.Scope, tree *projectTree, session *goDebugSession) core.Node {
	tr := locales.For(cx)
	showAll := core.NewSignal(cx, false)
	stop := session.stopped.Get
	allFrames := func() []dap.StackFrame {
		if s := stop(); s != nil {
			return s.frames
		}
		return nil
	}
	isProject := func(f dap.StackFrame) bool {
		if f.Source == nil {
			return false
		}
		path, err := filepath.Rel(session.root, f.Source.Path)
		return err == nil && filepath.IsLocal(path)
	}
	frames := core.NewMemoFunc(cx, func() []dap.StackFrame {
		all := allFrames()
		if showAll.Get() {
			return all
		}
		return slices.DeleteFunc(slices.Clone(all), func(f dap.StackFrame) bool {
			return len(all) > 0 && f.Id != all[0].Id && f.Id != session.frame.Get() && !isProject(f)
		})
	}, nil)
	selectedFrame := func() (dap.StackFrame, bool) {
		for _, f := range allFrames() {
			if f.Id == session.frame.Get() {
				return f, true
			}
		}
		return dap.StackFrame{}, false
	}
	jump := func() {
		if frame, ok := selectedFrame(); ok {
			w.openDebuggerFrame(tree, session, frame, true)
		}
	}
	var ref base.TreeRef
	focused := core.NewSignal(cx, false)
	cx.Effect(func() {
		if focused.Get() {
			cx.OnKeyWith("f4", core.KeyOptions{When: core.KeyNotEditing}, jump)
		}
	})
	treeView := base.Tree{TestID: "debug-frames", Label: tr.DebuggerFrames(), Style: fill, Ref: &ref,
		Items: func() []base.TreeItem {
			var items []base.TreeItem
			for _, f := range frames.Get() {
				items = append(items, base.TreeItem{ID: strconv.Itoa(f.Id), Label: f.Name})
			}
			if !showAll.Get() && len(allFrames()) > len(items) {
				items = append(items, base.TreeItem{ID: "library", Label: tr.DebugLibraryFrames(strconv.Itoa(len(allFrames()) - len(items)))})
			}
			return items
		}, Selected: func() *string { id := strconv.Itoa(session.frame.Get()); return &id },
		OnSelectedChange: func(id string) {
			if id == "library" {
				showAll.Set(true)
				return
			}
			for _, f := range frames.Get() {
				if id == strconv.Itoa(f.Id) {
					w.selectDebugFrame(tree, session, f, false)
					break
				}
			}
		}, OnAction: func(string) { jump() },
		EstimatedSize: w.metrics().row, ListStyle: core.Style{Padding: core.Edges{Top: 4, Left: 4, Right: 4}},
		ItemStyleFunc: func() core.Style {
			color := role(cx, "inactiveRow")()
			if focused.Get() {
				color = role(cx, "selection")()
			}
			return core.Style{Height: core.Pt(w.metrics().row), CornerRadius: 4,
				Hover: &core.Style{Background: cx.Palette().SurfaceHover}, AriaSelected: &core.Style{Background: color}}
		}, Row: func(cx *core.Scope, info base.TreeRow) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				entry := info.Entry()
				if entry.ID == "library" {
					return core.Text{Content: entry.Label, Style: core.Style{FontStyle: core.FontStyleItalic, Padding: core.Symmetric(3, 8)},
						StyleFunc: ui.Colored(role(cx, "textMuted"))}
				}
				for _, frame := range frames.Get() {
					if strconv.Itoa(frame.Id) != entry.ID {
						continue
					}
					label, detail := debugFrameLabels(frame)
					return core.View{Style: row.Merge(core.Style{Height: core.Pct(100), Padding: core.Symmetric(0, 8), Gap: 5}),
						OnContextMenu: func(e core.ContextMenuEvent) {
							w.selectDebugFrame(tree, session, frame, false)
							show := tr.DebugShowAllFrames()
							if showAll.Get() {
								show = tr.DebugHideFrames()
							}
							showPopupMenu(cx, []desktop.MenuItem{
								{Label: tr.GoToSource(), Shortcut: "f4", Disabled: !isProject(frame),
									OnSelect: func() { w.openDebuggerFrame(tree, session, frame, true) }},
								{Label: tr.DebugResetFrame(), Icon: desktop.MenuIcon{SVG: icons.RestartFrame.SVG(cx.Dark(), 16)}, Disabled: true},
								{Separator: true},
								{Label: show, OnSelect: func() { showAll.Set(!showAll.Get()) }},
								{Label: tr.DebugCopyStack(), OnSelect: func() {
									lines := make([]string, 0, len(allFrames()))
									for _, f := range allFrames() {
										label, detail := debugFrameLabels(f)
										lines = append(lines, label+detail)
									}
									cx.SetClipboard(strings.Join(lines, "\n"))
								}},
							}, e.PagePosition, ref.Focus)
						}, Children: []core.Node{
							icons.View(icons.Method, 16, nil),
							core.View{Style: row.Merge(core.Style{MinWidth: core.Pt(0), FlexShrink: core.Shrink(1)}), Children: []core.Node{
								core.Text{Content: label, MaxLines: 1},
								core.Text{Content: detail, MaxLines: 1, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
							}},
						}}
				}
				return nil
			})
		}}
	return core.View{Style: fill, Children: []core.Node{
		w.debugThreads(cx, tree, session),
		core.Show{When: func() bool { return stop() == nil }, Then: func(cx *core.Scope) core.Node {
			return core.Text{ContentFunc: func() string {
				if session.active.Get() {
					return tr.ExecutionRunning()
				}
				return tr.DebugFinished()
			}, Style: core.Style{Padding: core.Symmetric(4, 12)}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
		}},
		core.View{Style: fill, OnFocusIn: func() { focused.Set(true) }, OnFocusOut: func() { focused.Set(false) }, Children: []core.Node{treeView}},
	}}
}

func debugFrameLabels(f dap.StackFrame) (string, string) {
	if f.Source == nil {
		return f.Name, ""
	}
	return f.Name + ":" + strconv.Itoa(f.Line), ", " + filepath.Base(f.Source.Path)
}

func (w *workbench) debugThreads(cx *core.Scope, tree *projectTree, session *goDebugSession) core.Node {
	tr := locales.For(cx)
	icon := func(thread int) glyph {
		if !session.active.Get() {
			return ""
		}
		stop := session.stopped.Get()
		if stop == nil {
			return icons.ThreadRunning
		}
		if thread == stop.stoppedThread && stop.reason == "breakpoint" {
			return icons.ThreadBreakpoint
		}
		return icons.ThreadSuspended
	}
	return core.Show{When: func() bool { s := session.lastStop.Get(); return s != nil && len(s.threads) != 0 },
		Then: func(cx *core.Scope) core.Node {
			label := func() string {
				stop := session.lastStop.Get()
				for _, t := range stop.threads {
					if t.Id == stop.thread {
						return t.Name
					}
				}
				return tr.DebugThread()
			}
			button := base.Button{TestID: "debug.thread", LabelFunc: tr.DebugThread,
				Style: row.Merge(core.Style{Height: core.Pt(27), Padding: core.Symmetric(0, 8), Gap: 5}), StyleFunc: func() core.Style { return hoverStyle(cx) },
				Children: []core.Node{
					core.Show{When: session.active.Get, Then: func(cx *core.Scope) core.Node {
						return icons.ViewOf(func() glyph { return icon(session.lastStop.Get().thread) }, 16, nil)
					}},
					core.Text{ContentFunc: label, MaxLines: 1, Style: fill},
					icons.View(icons.ChevronDown, 12, role(cx, "textMuted")),
				}}
			return core.View{Style: core.Style{FlexShrink: core.NoShrink, Borders: core.Edges{Bottom: 1}},
				StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} }, Children: []core.Node{
					popupButton(button, func() []desktop.MenuItem {
						stop := session.lastStop.Get()
						var items []desktop.MenuItem
						for _, th := range stop.threads {
							items = append(items, desktop.MenuItem{Label: th.Name, Checkable: true, Checked: th.Id == stop.thread,
								Icon: desktop.MenuIcon{SVG: icon(th.Id).SVG(cx.Dark(), 14)}, OnSelect: func() {
									if th.Id == stop.thread {
										return
									}
									if !session.active.Get() {
										selected := *stop
										selected.thread = th.Id
										session.lastStop.Set(&selected)
									} else if client := session.client.Get(); client != nil && session.stopped.Get() == stop {
										w.loadDebugThread(tree, session, client, stop, th.Id, false)
									}
								}})
						}
						return items
					}),
				}}
		}}
}
