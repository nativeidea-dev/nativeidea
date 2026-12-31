package workbench

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) runView(cx *core.Scope, tree *projectTree) core.Node {
	tr, executions := locales.For(cx), tree.executions
	requestClose, closeDialog := executionTabClosing(cx, "run.terminate",
		func(s *goExecution) string { return s.config.Name }, func(s *goExecution) bool { return s.active.Get() },
		func(s *goExecution) bool { return w.effectiveRunPreferences(tree.root.Path).ConfirmTerminate },
		func(s *goExecution) { w.disableRunConfirmation(tree.root.Path, "ConfirmTerminate") },
		func(s *goExecution) { w.closeRunTab(tree, s) })
	hovered, optionsOpen := core.NewSignal(cx, false), core.NewSignal(cx, false)
	tabs := core.Scroll{Style: core.Style{Height: core.Pt(28), MinWidth: core.Pt(0), FlexShrink: core.Shrink(1)},
		Horizontal: true, HideIndicator: true, Children: []core.Node{
			base.Tabs{TestID: "run.tabs", LabelFunc: tr.RunSessionTabs, Style: row.Merge(core.Style{Gap: 2, Height: core.Pt(28)}),
				Children: []core.Node{core.Each(executions.tabs.Get, func(s *goExecution) *goExecution { return s },
					func(cx *core.Scope, current func() *goExecution, _ func() int) core.Node {
						return w.runSessionTab(cx, tree, current(), requestClose)
					})}},
		}}
	header := w.executionHeader(cx, tree, runPaneID, tr.Run, hovered.Get, optionsOpen, tabs)
	cx.Effect(func() {
		if w.pane.Get() == runPaneID && w.openDialog.Get() == "" {
			cx.OnKeyWith("mod+w", core.KeyOptions{When: core.KeyNotEditing}, func() {
				if session := executions.run.Get(); session != nil {
					requestClose(session)
				} else {
					w.hideDock(tree, runPaneID)
				}
			})
		}
	})
	return core.View{TestID: "run-tool-window", Role: core.RoleRegion, LabelFunc: tr.Run,
		OnMouseEnter: func(core.MouseEvent) { hovered.Set(true) },
		OnMouseLeave: func(core.MouseEvent) { hovered.Set(false) },
		Style:        fill.Merge(core.Style{Overflow: core.Hidden}), StyleFunc: func() core.Style {
			return core.Style{Background: w.toolWindowSurface(cx), CornerRadius: w.metrics().radius}
		}, Children: []core.Node{
			header,
			core.Dynamic(func(cx *core.Scope) core.Node {
				if session := executions.run.Get(); session != nil {
					return w.runSessionView(cx, tree, session)
				}
				return w.emptyRunView(cx)
			}),
			closeDialog,
		}}
}

func (w *workbench) emptyRunView(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	scroll := new(core.Ref)
	hint := func(label func() string) core.Node {
		return core.Text{ContentFunc: func() string { return "— " + label() }}
	}
	edit := base.Button{TestID: "run.empty.configure", LabelFunc: tr.EditRunConfigurations, Role: core.RoleLink,
		OnPress: func(core.PressEvent) { w.runAction(goConfigureID) },
		StyleFunc: func() core.Style {
			style := hoverStyle(cx)
			style.Color = role(cx, "link")()
			return style
		},
		Children: []core.Node{core.Text{ContentFunc: tr.RunEmptyConfiguration}}}
	return core.Scroll{TestID: "run.empty", Ref: scroll, Style: fill, Children: []core.Node{
		core.View{Style: center.Merge(core.Style{Padding: core.All(24)}), StyleFunc: func() core.Style {
			bounds, _ := scroll.ContentBox()
			return core.Style{MinHeight: core.Pt(bounds.Size.Height), Color: role(cx, "textMuted")()}
		}, Children: []core.Node{
			core.View{Style: core.Style{Gap: 4, MaxWidth: core.Pct(100), LineHeight: 18}, Children: []core.Node{
				core.Text{ContentFunc: tr.RunEmptyTitle},
				core.View{Children: []core.Node{
					hint(tr.RunEmptyGutter),
					hint(tr.RunEmptyMenu),
					core.View{Style: row.Merge(core.Style{Wrap: core.Wrap, ColumnGap: 3}), Children: []core.Node{
						hint(tr.RunEmptyLaunch), edit, core.Text{ContentFunc: func() string {
							if key := w.primaryShortcut(w.actions.byID(goChooseConfigID)); key != "" {
								return "(" + cx.KeyLabel(key) + ")"
							}
							return ""
						}},
					}},
				}},
			}},
		}},
	}}
}

func executionTabClosing[T any](cx *core.Scope, id string, name func(T) string, active func(T) bool,
	confirm func(T) bool, disable func(T), close func(T)) (func(...T), core.Node) {
	pending := core.NewSignalFunc(cx, []T(nil), nil)
	request := func(tabs ...T) {
		for i, tab := range tabs {
			if active(tab) && confirm(tab) {
				pending.Set(tabs[i:])
				return
			}
			close(tab)
		}
	}
	dialog := core.Show{When: func() bool { return len(pending.Get()) != 0 }, Then: func(dialogScope *core.Scope) core.Node {
		tabs := pending.Get()
		dismiss := func() { pending.Set(nil) }
		return executionCloseDialog(dialogScope, id, name(tabs[0]), dismiss, func() {
			dismiss()
			close(tabs[0])
			// Let the dialog finish handling this confirmation before opening the next one.
			cx.Post(func() { request(tabs[1:]...) })
		}, func() { disable(tabs[0]) })
	}}
	return request, dialog
}

func executionCloseDialog(cx *core.Scope, id, name string, dismiss, accept, disable func()) core.Node {
	tr := locales.For(cx)
	remember := core.NewSignal(cx, false)
	acceptWithPreference := func() {
		if remember.Get() {
			disable()
		}
		accept()
	}
	dialog := centeredDialog(cx, 420)
	dialog.TestID, dialog.LabelFunc, dialog.DefaultOpen = id, tr.TerminateRunProcess, true
	dialog.Animation = core.ModalNone
	dialog.OnCancel, dialog.OnConfirm = dismiss, acceptWithPreference
	dialog.Children = []core.Node{
		core.View{Style: core.Style{Padding: core.All(18), Gap: 12}, Children: []core.Node{
			core.Text{Role: core.RoleHeader, ContentFunc: tr.TerminateRunProcess, Style: core.Style{FontWeight: ui.Semibold}},
			core.Text{Content: tr.TerminateRunProcessPrompt(name)},
			welcomeCheckbox(cx, id+".remember", tr.SettingsDoNotAskAgain, remember.Get, remember.Set),
			core.View{Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd}), Children: []core.Node{
				recentRemovalButton(cx, id+".cancel", tr.Cancel, dismiss, false),
				recentRemovalButton(cx, id+".confirm", tr.StopExecution, acceptWithPreference, true),
			}},
		}},
	}
	return dialog
}

func (w *workbench) executionTabStyle(cx *core.Scope, pane string, selected bool) core.Style {
	style := hoverStyle(cx)
	style.Color, style.BorderColor = role(cx, "strong")(), core.Transparent
	if selected {
		style.Background, style.BorderColor = role(cx, "inactiveTabFill")(), role(cx, "inactiveTabEdge")()
		if w.pane.Get() == pane {
			style.Background, style.BorderColor = role(cx, "tabFill")(), role(cx, "tabEdge")()
		}
	}
	return style
}

func executionTabTrailing(cx *core.Scope, id, name string, pinned func() bool, togglePin, close func()) core.Node {
	tr := locales.For(cx)
	return core.Show{When: pinned, Then: func(cx *core.Scope) core.Node {
		pin := iconButton(cx, id+".unpin", tr.UnpinTab, icons.Pin, 16, togglePin)
		pin.NoFocus = true
		pin.Children = []core.Node{icons.View(icons.Pin, 14, nil)}
		return pin
	}, Else: func(cx *core.Scope) core.Node {
		button := iconButton(cx, id+".close", tr.CloseTab, icons.Close, 16, close)
		button.LabelFunc = func() string { return tr.RunCloseSession(name) }
		button.NoFocus = true
		button.Children = []core.Node{icons.View(icons.Close, 11, nil)}
		return button
	}}
}

func (w *workbench) runSessionTab(cx *core.Scope, tree *projectTree, session *goExecution, requestClose func(...*goExecution)) core.Node {
	tr := locales.For(cx)
	selected := func() bool { return tree.executions.run.Get() == session }
	close := func() { requestClose(session) }
	togglePin := func() { session.pinned.Set(!session.pinned.Get()) }
	tab := base.Tab{TestID: "run.tab", Label: session.config.Name, Selected: selected, Tooltip: core.Text{ContentFunc: session.status.Get},
		OnPress:   func(core.PressEvent) { tree.executions.run.Set(session) },
		Style:     row.Merge(core.Style{Gap: 6, Height: core.Pt(22), Padding: core.Edges{Left: 9, Right: 6}, CornerRadius: 6, BorderWidth: 1}),
		StyleFunc: func() core.Style { return w.executionTabStyle(cx, runPaneID, selected()) }, Children: []core.Node{
			icons.ViewOf(func() glyph {
				switch {
				case session.failed.Get():
					return icons.Error
				case session.config.TypeID == "spring-boot":
					return runConfigGlyph(session.config)
				case session.active.Get():
					return icons.Run
				default:
					return runConfigGlyph(session.config)
				}
			}, 14, nil),
			core.Text{Content: session.config.Name, MaxLines: 1, Style: core.Style{MaxWidth: core.Pt(230)}, StyleFunc: func() core.Style {
				if session.failed.Get() {
					return core.Style{Color: cx.Palette().Danger}
				}
				return core.Style{}
			}},
			executionTabTrailing(cx, "run.tab", session.config.Name, session.pinned.Get, togglePin, close),
		}}
	return core.View{OnMouseDown: w.withMouseKeymap(nil), OnContextMenu: func(e core.ContextMenuEvent) {
		tabs := tree.executions.tabs.Get()
		others := slices.DeleteFunc(slices.Clone(tabs), func(tab *goExecution) bool { return tab == session })
		pin := tr.PinTab()
		if session.pinned.Get() {
			pin = tr.UnpinTab()
		}
		showPopupMenu(cx, []desktop.MenuItem{
			{Label: tr.CloseTab(), OnSelect: close},
			{Label: tr.CloseAllTabs(), OnSelect: func() { requestClose(tabs...) }},
			{Label: tr.CloseOtherTabs(), Disabled: len(others) == 0, OnSelect: func() {
				tree.executions.run.Set(session)
				requestClose(others...)
			}},
			{Separator: true},
			{Label: pin, Icon: desktop.MenuIcon{SVG: icons.Pin.SVG(cx.Dark(), 14)}, OnSelect: togglePin},
		}, e.PagePosition, nil)
	}, OnAuxClick: func(e core.AuxClickEvent) {
		if e.Button == core.MouseButtonMiddle {
			e.StopPropagation()
			close()
		}
	}, Children: []core.Node{tab}}
}

func (w *workbench) closeRunTab(tree *projectTree, session *goExecution) {
	executions := tree.executions
	tabs := executions.tabs.Get()
	i := slices.Index(tabs, session)
	if i < 0 || w.project.Get() != tree {
		return
	}
	session.cancel()
	tabs = slices.Delete(slices.Clone(tabs), i, i+1)
	w.cx.Batch(func() {
		executions.tabs.Set(tabs)
		if len(tabs) == 0 {
			executions.run.Set(nil)
			w.removeDockButton(tree, runPaneID)
		} else if executions.run.Get() == session {
			executions.run.Set(tabs[min(i, len(tabs)-1)])
		}
	})
}

func (w *workbench) runSessionView(cx *core.Scope, tree *projectTree, session *goExecution) core.Node {
	tr := locales.For(cx)
	findOpen := session.findOpen
	findField := new(core.Ref)
	toggleFind := func() {
		findOpen.Set(!findOpen.Get())
		if findOpen.Get() {
			cx.Post(findField.Focus)
		}
	}
	cx.Effect(func() {
		if w.pane.Get() == runPaneID && w.openDialog.Get() == "" && tree.docks.visible(runPaneID) {
			cx.OnKeyWith("mod+f", core.KeyOptions{When: core.KeyAlways}, func() {
				findOpen.Set(true)
				cx.Post(findField.Focus)
			})
		}
	})
	stop := iconButton(cx, "run.stop", tr.StopExecution, icons.Stop, 24, session.cancel)
	stop.Disabled = func() bool { return !session.active.Get() }
	stop.StyleFunc = func() core.Style {
		style := hoverStyle(cx)
		if !session.active.Get() {
			style.Opacity = core.Alpha(.42)
		}
		return style
	}
	debug := iconButton(cx, "run.debug", tr.Debug, icons.Debug, 24, func() { w.debugGoConfig(tree, session.config) })
	debug.Disabled = func() bool {
		return tree.tools == nil || (!isDebuggableRunConfig(session.config) && session.config.Task.Directory == "")
	}
	find := runToggle(cx, "run.find", tr.RunFind, icons.Search, findOpen.Get, toggleFind)
	follow := runToggle(cx, "run.follow", tr.RunScrollToEnd, icons.ScrollDown, session.follow.Get, func() {
		session.follow.Set(!session.follow.Get())
	})
	wrap := runToggle(cx, "run.wrap", tr.RunSoftWrap, icons.SoftWrap, session.softWrap.Get, func() {
		session.softWrapOverride.Set(true)
		session.softWrap.Set(!session.softWrap.Get())
	})
	clearOutput := func() { session.output.Set(nil) }
	toolbar := core.View{TestID: "run.toolbar", Role: core.RoleToolbar, LabelFunc: tr.RunActions, Style: row.Merge(core.Style{
		Height: core.Pt(29), Gap: 2, Padding: core.Symmetric(0, 4), Borders: core.Edges{Bottom: 1},
	}), StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} }, Children: []core.Node{
		iconButton(cx, "run.rerun", tr.Rerun, icons.Rerun, 24, session.rerun),
		stop, debug,
		core.Show{When: func() bool { return isTestRunConfig(session.config) }, Then: func(cx *core.Scope) core.Node {
			return w.rerunFailedGoTestsButton(cx, tree, session)
		}},
		core.Show{When: func() bool { return isJSWatchableTestConfig(session.config) }, Then: func(cx *core.Scope) core.Node {
			return runToggle(cx, "run.watch-mode", tr.RunWatchMode, icons.Refresh,
				func() bool { return session.config.WatchMode },
				func() {
					session.config.WatchMode = !session.config.WatchMode
					w.rerunJSTestSession(tree, session, nil, "", false)
				})
		}},
		core.View{Style: core.Style{Width: core.Pt(4)}},
		find, follow, wrap, iconButton(cx, "run.clear", tr.RunClearAll, icons.Delete, 24, clearOutput),
		core.View{Style: core.Style{Width: core.Pt(4)}},
		toolbarMenu(cx, "run.session.more", tr.WelcomeMoreActions, icons.View(icons.More, 16, role(cx, "icon")), 24, 180,
			w.toolbarMenuAction(cx, goConfigureID, nil, icons.Settings),
			toolbarMenuItem(cx, "run.session.pin", func() string {
				if session.pinned.Get() {
					return tr.UnpinTab()
				}
				return tr.PinTab()
			}, icons.Pin, "", func() { session.pinned.Set(!session.pinned.Get()) }, nil, nil)),
	}}
	session.onSourceLink = func(link workspace.ConsoleSourceLink) {
		w.openConsoleSourceLink(tree, consoleLinkModuleDir(session.config), link)
	}
	showTestTree := isTestExecutionConfig(session.config) ||
		session.config.TypeID == "dotnet-test" ||
		session.config.TypeID == "ctest" ||
		session.config.TypeID == "swift-test" ||
		isTestRunConfig(session.config)
	if showTestTree {
		session.outputFilterKey = session.selectedTest.Get
		session.outputFilter = func() []runOutput {
			session.change.Get()
			sel := session.selectedTest.Get()
			if sel == "" {
				return nil
			}
			if item := session.tests[sel]; item != nil && len(item.output) > 0 {
				return item.output
			}
			return nil
		}
	}
	console := w.executionConsole(cx, runPaneID, "run-output", tr.RunConsoleOutput, &session.executionConsole, findField)
	var body core.Node = console
	if showTestTree {
		rightPane := core.View{Style: fill, Children: []core.Node{
			core.Show{When: func() bool {
				session.change.Get()
				sel := session.selectedTest.Get()
				return sel != "" && session.tests[sel] != nil && len(session.tests[sel].output) > 0
			}, Then: func(cx *core.Scope) core.Node {
				return core.View{TestID: "run.test.outputBar", Style: row.Merge(core.Style{
					Height: core.Pt(24), Padding: core.Symmetric(0, 8), Gap: 8, Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink,
				}), StyleFunc: func() core.Style {
					return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
				}, Children: []core.Node{
					core.Text{ContentFunc: func() string {
						if item := session.tests[session.selectedTest.Get()]; item != nil {
							return item.name
						}
						return ""
					}, MaxLines: 1, Style: fill.Merge(core.Style{FontSize: labelSize, FontWeight: ui.Medium})},
					core.Show{When: func() bool {
						session.change.Get()
						item := session.tests[session.selectedTest.Get()]
						return item != nil && item.snapshotFailed && isJSWatchableTestConfig(session.config)
					}, Then: func(cx *core.Scope) core.Node {
						return ui.Button{TestID: "run.test.outputBar.updateSnapshot", TextFunc: tr.RunUpdateSnapshot, Variant: ui.ButtonOutline, Size: ui.SizeSmall,
							Disabled: session.active.Get,
							OnPress: func() {
								if item := session.tests[session.selectedTest.Get()]; item != nil {
									w.updateJSSnapshotForTest(tree, session, item)
								}
							}}
					}},
					ui.Button{TestID: "run.test.showAllOutput", TextFunc: tr.RunShowAllOutput, Variant: ui.ButtonGhost, Size: ui.SizeSmall,
						OnPress: func() { session.selectedTest.Set("") }},
				}}
			}},
			console,
		}}
		body = base.ResizablePanelGroup{Axis: base.Horizontal, Style: fill, HandleLabel: tr.ResizeTestResults(),
			Panels: []base.ResizablePanel{
				{MinSize: 140, Size: func() core.Points { return max(140, cx.Env().Window().Width*.32) }, Children: []core.Node{w.goTestTree(cx, tree, session)}},
				{MinSize: 200, Children: []core.Node{rightPane}},
			}}
	}
	return core.View{TestID: "run.session", Role: core.RoleRegion, Label: session.config.Name, Style: fill, Children: []core.Node{
		core.View{TestID: "run-status", Role: core.RoleStatus, LabelFunc: session.status.Get, LiveRegion: core.LiveRegionPolite,
			Style: core.Style{Position: core.Absolute, Width: core.Pt(1), Height: core.Pt(1), PointerEvents: core.PointerEventsNone}},
		toolbar, body,
	}}
}

func (w *workbench) rerunFailedGoTestsButton(cx *core.Scope, tree *projectTree, session *goExecution) core.Node {
	tr := locales.For(cx)
	failed := func() []string {
		session.change.Get()
		if isPythonTestConfig(session.config) {
			return failedPythonTestTargets(session)
		}
		if isJSTestConfig(session.config) {
			files, pat := failedJSTestTargets(session)
			if len(files) > 0 {
				return files
			}
			if pat != "" {
				return []string{pat}
			}
			return nil
		}
		var names []string
		for _, key := range session.order {
			test := session.tests[key]
			if test.action == "fail" {
				name := regexp.QuoteMeta(test.name)
				// Use the parent test for failed subtests so Go can reproduce the same setup.
				if i := strings.IndexByte(name, '/'); i >= 0 {
					name = name[:i]
				}
				if !slices.Contains(names, name) {
					names = append(names, name)
				}
			}
		}
		return names
	}
	button := iconButton(cx, "run.rerun-failed", tr.RunRerunFailedTests, icons.Rerun, 24, func() {
		config := session.config
		if isPythonTestConfig(config) {
			targets := failed()
			task, taskErr := w.buildPythonTestTask(tree, config, targets)
			w.launchExecution(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
				if taskErr != nil {
					return nil, taskErr
				}
				return nil, tree.root.RunPythonTests(ctx, task, emit)
			}, session)
			return
		}
		if isJSTestConfig(config) {
			files, pat := failedJSTestTargets(session)
			w.rerunJSTestSession(tree, session, files, pat, false)
			return
		}
		config.Task.Test = "^(" + strings.Join(failed(), "|") + ")$"
		w.launchExecution(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			return nil, tree.root.RunGo(ctx, config.Task, emit)
		}, session)
	})
	button.Disabled = func() bool { return session.active.Get() || len(failed()) == 0 }
	return button
}

func runToggle(cx *core.Scope, id string, label func() string, icon glyph, selected func() bool, toggle func()) base.Button {
	button := iconButton(cx, id, label, icon, 24, toggle)
	button.Selected = selected
	button.StyleFunc = func() core.Style {
		style := hoverStyle(cx)
		if selected() {
			style.Background = cx.Palette().Selection
			style.Color = role(cx, "strong")()
		}
		return style
	}
	return button
}
