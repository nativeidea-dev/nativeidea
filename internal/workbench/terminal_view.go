package workbench

import (
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/terminal"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) terminalView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	cx.Post(func() { w.loadTerminalShells(tree) })
	hovered := core.NewSignal(cx, false)
	optionsOpen := core.NewSignal(cx, false)
	return core.View{TestID: "terminal-tool-window", Role: core.RoleRegion, LabelFunc: tr.Terminal,
		OnMouseEnter: func(core.MouseEvent) { hovered.Set(true) },
		OnMouseLeave: func(core.MouseEvent) { hovered.Set(false) },
		Style:        fill.Merge(core.Style{Overflow: core.Hidden}), StyleFunc: func() core.Style {
			return core.Style{Background: w.toolWindowSurface(cx), CornerRadius: w.metrics().radius}
		}, Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				layout := tree.terminals.layout.Get()
				return w.terminalLayoutView(cx, tree, layout, layout.firstGroup(), layout.topRightGroup(), hovered, optionsOpen)
			}),
			core.Show{When: func() bool { return tree.terminals.connect.Get() != nil }, Then: func(cx *core.Scope) core.Node {
				return w.terminalSSHDialog(cx, tree, tree.terminals.connect.Get())
			}},
		},
	}
}

func (w *workbench) terminalGroupView(cx *core.Scope, tree *projectTree, group *terminalGroup, title, controls bool,
	hovered, optionsOpen *core.Signal[bool]) core.Node {
	tr, pane := locales.For(cx), tree.terminals
	var header []core.Node
	if title {
		header = append(header, core.Text{ContentFunc: tr.Terminal, TestID: "terminal.title", MaxLines: 1,
			Style: core.Style{FontWeight: ui.Semibold, Margin: core.Edges{Left: 4, Right: 14}, FlexShrink: core.NoShrink}})
	}
	tabs := core.Each(func() []*terminalTab { return pane.groupTabs(group) },
		func(tab *terminalTab) *terminalTab { return tab }, func(cx *core.Scope, tab func() *terminalTab, _ func() int) core.Node {
			return w.terminalTabView(cx, tree, group, tab())
		})
	newTab := terminalHeaderButton(cx, "terminal.new", tr.NewTerminal, icons.Plus, 22, 16, func() {
		w.openTerminalInGroup(tree, group, "")
	})
	newTab.Disabled = func() bool { return !tree.trusted.Get() }
	presets := terminalHeaderButton(cx, "terminal.presets", tr.TerminalPresets, icons.ToolbarExpand, 22, 16, nil)
	presets.Disabled = newTab.Disabled
	commandNavigation := core.Dynamic(func(cx *core.Scope) core.Node {
		tab := group.selected.Get()
		if tab == nil || !tab.hasCommandMarks.Get() {
			return nil
		}
		return core.View{Style: row.Merge(core.Style{FlexShrink: core.NoShrink}), Children: []core.Node{
			terminalHeaderButton(cx, "terminal.command.previous", tr.TerminalPreviousCommand, icons.Up, 22, 16, func() {
				if session := tab.terminal.Get(); session != nil {
					session.PreviousCommandMark()
				}
			}),
			terminalHeaderButton(cx, "terminal.command.next", tr.TerminalNextCommand, icons.Down, 22, 16, func() {
				if session := tab.terminal.Get(); session != nil {
					session.NextCommandMark()
				}
			}),
		}}
	})
	header = append(header,
		core.Scroll{Horizontal: true, HideIndicator: true, Style: core.Style{Height: core.Pt(28), MinWidth: core.Pt(0), FlexShrink: core.Shrink(1)},
			Children: []core.Node{base.Tabs{TestID: "terminal.tabs", LabelFunc: tr.TerminalSessions,
				Style: row.Merge(core.Style{Gap: 2, Height: core.Pt(28)}), Children: []core.Node{tabs}}}},
		core.View{Style: row.Merge(core.Style{FlexShrink: core.NoShrink, Padding: core.Symmetric(0, 2)}), Children: []core.Node{
			newTab, popupButton(presets, func() []desktop.MenuItem { return w.terminalPresetItems(cx, tree, group) }), commandNavigation,
		}},
		core.View{Style: fill},
	)
	if controls {
		options := terminalHeaderButton(cx, "terminal.window-options", tr.ToolWindowOptions, icons.MoreVertical, 20, 16, nil)
		hide := terminalHeaderButton(cx, "terminal.hide", tr.HideTerminal, icons.Hide, 20, 16, func() {
			w.hideDock(tree, terminalPaneID)
		})
		header = append(header, core.View{Style: row.Merge(core.Style{Gap: 2, FlexShrink: core.NoShrink}), StyleFunc: func() core.Style {
			if hovered.Get() || w.pane.Get() == terminalPaneID || optionsOpen.Get() {
				return core.Style{}
			}
			return core.Style{Display: core.DisplayNone}
		}, Children: []core.Node{
			menuButton(options, func() []desktop.MenuItem { return w.terminalWindowItems(cx, tree) }, core.AlignEnd, optionsOpen.Set),
			hide,
		}})
	}
	return core.View{TestID: "terminal.group", Style: fill, Children: []core.Node{
		core.View{TestID: "terminal.header", Style: row.Merge(core.Style{FlexShrink: core.NoShrink, Padding: core.Symmetric(0, 8), Borders: core.Edges{Bottom: 1}}),
			StyleFunc: func() core.Style {
				return core.Style{Height: core.Pt(w.metrics().header), BorderColor: role(cx, "line")()}
			}, Children: header},
		core.Dynamic(func(*core.Scope) core.Node {
			if selected := group.selected.Get(); selected != nil {
				return selected.content.Place()
			}
			return nil
		}),
	}}
}

func terminalHeaderButton(cx *core.Scope, id string, label func() string, icon glyph, size, glyphSize core.Points, action func()) base.Button {
	button := iconButton(cx, id, label, icon, size, action)
	button.Children = []core.Node{icons.View(icon, glyphSize, nil)}
	button.StyleFunc = func() core.Style {
		style := hoverStyle(cx)
		style.Color = role(cx, "icon")()
		return style
	}
	return button
}

func (w *workbench) terminalTabView(cx *core.Scope, tree *projectTree, group *terminalGroup, tab *terminalTab) core.Node {
	tr, pane := locales.For(cx), tree.terminals
	ref := new(core.Ref)
	hovered, renaming := core.NewSignal(cx, false), core.NewSignal(cx, false)
	selected := func() bool { return group.selected.Get() == tab }
	rename := func() { renaming.Set(true) }
	close := terminalHeaderButton(cx, "terminal.close", tr.CloseTab, icons.Close, 20, 12, func() {
		w.requestCloseTerminals(tree, []*terminalTab{tab})
	})
	close.StyleFunc = func() core.Style {
		style := hoverStyle(cx)
		style.Color = role(cx, "icon")()
		if !hovered.Get() && !selected() {
			style.Opacity = core.Alpha(0)
			style.FocusVisible = &core.Style{Opacity: core.Alpha(1), Color: role(cx, "strong")()}
		}
		return style
	}
	return core.View{Ref: ref, Style: row.Merge(core.Style{Height: core.Pt(22), CornerRadius: 6, BorderWidth: 1, FlexShrink: core.NoShrink}),
		OnMouseDown:  w.withMouseKeymap(nil),
		OnMouseEnter: func(core.MouseEvent) { hovered.Set(true) },
		OnMouseLeave: func(core.MouseEvent) { hovered.Set(false) },
		OnContextMenu: func(event core.ContextMenuEvent) {
			showPopupMenu(cx, w.terminalTabItems(cx, tree, tab, rename), event.PagePosition, tab.ref.Focus)
		},
		OnAuxClick: func(event core.AuxClickEvent) {
			if event.Button == core.MouseButtonMiddle {
				event.StopPropagation()
				w.requestCloseTerminals(tree, []*terminalTab{tab})
			}
		},
		StyleFunc: func() core.Style {
			p := cx.Palette()
			style := core.Style{BorderColor: core.Transparent, Hover: &core.Style{Background: p.SurfaceHover}, Color: p.Colors["strong"]}
			if selected() {
				style.Background, style.BorderColor = p.Colors["inactiveTabFill"], p.Colors["inactiveTabEdge"]
				if w.pane.Get() == terminalPaneID && pane.active.Get() == tab {
					style.Background, style.BorderColor = p.Colors["tabFill"], p.Colors["tabEdge"]
				}
				style.Hover = &core.Style{Background: style.Background}
			}
			return style
		}, Children: []core.Node{
			base.Tab{TestID: "terminal.tab", LabelFunc: tab.label, Selected: selected,
				Style: row.Merge(core.Style{Height: core.Pt(20), Padding: core.Edges{Left: 9, Right: 2}, Gap: 6, CornerRadius: 5}),
				StyleFunc: func() core.Style {
					return core.Style{FocusVisible: &core.Style{OutlineColor: cx.Palette().Focus, OutlineWidth: 2}}
				},
				OnPress: func(event core.PressEvent) {
					switch {
					case event.Modifiers.Shift:
						w.requestCloseTerminals(tree, []*terminalTab{tab})
					case event.Clicks == 2:
						rename()
					default:
						w.focusTerminal(tree, tab)
					}
				},
				Tooltip: core.Text{ContentFunc: func() string {
					path := tab.workingDirectory()
					if pid := tab.pid(); pid > 0 && !tab.exited.Get() {
						path += " (PID " + strconv.Itoa(pid) + ")"
					}
					if label := tab.label(); label != tab.name {
						return label + "\n" + path
					}
					return path
				}},
				Children: []core.Node{
					core.Text{ContentFunc: tab.label, MaxLines: 1, Style: core.Style{MaxWidth: core.Pt(260)},
						StyleFunc: func() core.Style {
							if tab.exited.Get() || tab.message.Get() != "" {
								return core.Style{Color: role(cx, "textMuted")(), FontStyle: core.FontStyleItalic}
							}
							return core.Style{}
						}},
					core.Dynamic(func(cx *core.Scope) core.Node {
						switch {
						case tab.starting.Get() || tab.working.Get():
							return w.busySpinner(cx, 10, tr.Loading)
						case tab.exited.Get(), tab.message.Get() != "", tab.unseenDone.Get():
							color, label := "textMuted", tr.TerminalExited
							if tab.message.Get() != "" {
								color, label = "danger", tr.TerminalFailed
							} else if tab.unseenDone.Get() && !tab.exited.Get() {
								color, label = "accent", tr.TerminalCommandFinished
							}
							return core.View{LabelFunc: label, Role: core.RoleStatus, Style: core.Style{Width: core.Pt(6), Height: core.Pt(6), CornerRadius: 3, Background: core.ThemeColor(color)}}
						}
						return nil
					}),
				}},
			core.View{Style: core.Style{Margin: core.Edges{Right: 3}}, Children: []core.Node{close}},
			core.Show{When: renaming.Get, Then: func(cx *core.Scope) core.Node {
				return terminalRenamePopup(cx, ref, tab, func() {
					renaming.Set(false)
					w.focusTerminal(tree, tab)
				})
			}},
		}}
}

func terminalRenamePopup(cx *core.Scope, anchor *core.Ref, tab *terminalTab, close func()) core.Node {
	tr := locales.For(cx)
	input := new(core.Ref)
	value := core.NewSignal(cx, core.Untracked(cx, tab.label))
	return core.Overlay{TestID: "terminal.rename", Role: core.RoleDialog, LabelFunc: tr.TerminalRename,
		Anchor: anchor, Placement: core.PlaceBottom, Align: core.AlignStart, Offset: 4, Margin: 6, OnCancel: close,
		OnPressOutside: func(core.Point) { close() }, StyleFunc: func() core.Style {
			return welcomeMenuSurface(cx).Merge(core.Style{Width: core.Pt(220), Padding: core.All(6)})
		}, Children: []core.Node{core.Input{TestID: "terminal.rename.name", Ref: input, LabelFunc: tr.TerminalTabName, AutoFocus: true,
			Value: value.Get, OnChange: value.Set, NoAutoCorrect: true,
			OnFocus: func() { input.SetSelection(0, core.UTF16Len(value.Get())) },
			OnSubmit: func(name string) {
				tab.customTitle.Set(strings.TrimSpace(name))
				close()
			},
			Style: core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4}, StyleFunc: func() core.Style {
				return settingsFieldStyle(cx)
			},
		}},
	}
}

func (w *workbench) terminalScreen(cx *core.Scope, tree *projectTree, tab *terminalTab) core.Node {
	tr := locales.For(cx)
	findOpen := core.NewSignal(cx, false)
	query := core.NewSignal(cx, "")
	searchOpts := core.NewSignal(cx, terminal.SearchOptions{})
	searchErr := core.NewSignal(cx, "")
	frame := core.NewSignal(cx, core.Size{})
	findRef := new(core.Ref)
	font := core.NewMemoFunc(cx, func() core.Font {
		return w.effectiveTerminalPreferences(projectRootPath(tree)).font(w.currentEditorFont.Get())
	}, core.Font.Equal)
	cx.Effect(func() {
		prefs := w.effectiveTerminalPreferences(projectRootPath(tree))
		tab.ref.SetGridSize(prefs.Columns, prefs.Rows)
	})
	cursorBlink := core.NewMemo(cx, func() bool {
		return w.effectiveTerminalPreferences(projectRootPath(tree)).CursorBlink
	})
	var syncedSession *terminal.Terminal
	var syncedBlink bool
	cx.Effect(func() {
		blink := cursorBlink.Get()
		session := tab.terminal.Get()
		if session == nil {
			syncedSession = nil
			return
		}
		if syncedSession == session && syncedBlink != blink {
			session.SetCursorBlink(blink)
		}
		syncedSession, syncedBlink = session, blink
	})
	theme := core.NewMemo(cx, func() terminal.Theme { return w.terminalTheme(cx) })
	showFind := func() {
		findOpen.Set(true)
		cx.Post(findRef.Focus)
	}
	closeFind := func() {
		findOpen.Set(false)
		searchErr.Set("")
		tab.ref.Focus()
	}
	cx.Effect(func() {
		session := tab.terminal.Get()
		if session == nil || !findOpen.Get() {
			searchErr.Set("")
			return
		}
		if err := session.SearchWith(query.Get(), searchOpts.Get()); err != nil {
			searchErr.Set(tr.InvalidRegularExpression())
		} else {
			searchErr.Set("")
		}
		cx.Cleanup(session.EndSearch)
	})
	return core.View{TestID: "terminal.output", Style: fill.Merge(core.Style{Position: core.Relative}),
		OnLayout: func(bounds core.Bounds) { frame.Set(bounds.Size) },
		OnContextMenu: func(e core.ContextMenuEvent) {
			tab.ref.Focus()
			showPopupMenu(cx, w.terminalScreenItems(cx, tree, tab, showFind), e.PagePosition, tab.ref.Focus)
		}, Children: []core.Node{
			notice(cx, "terminal-message", tab.message),
			core.Show{When: findOpen.Get, Then: func(cx *core.Scope) core.Node {
				return w.terminalFindBar(cx, tab, query, searchOpts, searchErr, findRef, frame, closeFind)
			}},
			func() core.Node {
				type terminalViewConfig struct {
					noLinkHighlight      bool
					optionAsMeta         bool
					overrideIDEShortcuts bool
					escapeToEditor       bool
					copyOnSelection      bool
				}
				viewCfg := core.NewMemo(cx, func() terminalViewConfig {
					p := w.effectiveTerminalPreferences(projectRootPath(tree))
					return terminalViewConfig{
						noLinkHighlight:      p.NoLinkHighlight,
						optionAsMeta:         p.OptionAsMeta,
						overrideIDEShortcuts: p.OverrideIDEShortcuts,
						escapeToEditor:       p.EscapeToEditor,
						copyOnSelection:      p.CopyOnSelection,
					}
				})
				return core.Dynamic(func(cx *core.Scope) core.Node {
					session := tab.terminal.Get()
					if session == nil {
						return nil
					}
					// The terminal inherits the project scheme and keeps the screen inside the pane's text inset.
					palette := theme.Get()
					cfg := viewCfg.Get()
					var initialCols, initialRows int
					cx.Untrack(func() {
						p := w.effectiveTerminalPreferences(projectRootPath(tree))
						initialCols, initialRows = p.Columns, p.Rows
					})
					termBoxRef := new(core.Ref)
					var passKeys []string
					if cfg.overrideIDEShortcuts {
						bind := func(key string, run func()) {
							passKeys = append(passKeys, key)
							cx.OnKeyWith(key, core.KeyOptions{When: core.KeyAlways, FocusWithin: termBoxRef}, run)
						}
						if cx.Env().AppleKeys() {
							bind("mod+t", func() { w.newTerminalNeighbor(tree, tab) })
							bind("mod+w", func() { w.requestCloseTerminals(tree, []*terminalTab{tab}) })
							bind("mod+k", func() { session.ClearScreen() })
						}
						bind("mod+f", showFind)
					}
					if cfg.escapeToEditor {
						passKeys = append(passKeys, "escape")
					}
					copyOnSelect := terminal.CopyOnSelectOff
					if cfg.copyOnSelection {
						copyOnSelect = terminal.CopyOnSelectClipboard
					}
					return core.View{Ref: termBoxRef, Style: fill.Merge(core.Style{Padding: core.Edges{Left: 8, Top: 6}}),
						OnMouseDown: w.withMouseKeymap(nil),
						OnAuxClick: func(event core.AuxClickEvent) {
							if event.Button == core.MouseButtonMiddle && w.effectiveTerminalPreferences(projectRootPath(tree)).PasteOnMiddle {
								event.StopPropagation()
								tab.ref.Paste()
							}
						}, Children: []core.Node{terminal.View{
							Terminal: session, Ref: &tab.ref, Font: font.Get(), LabelFunc: tr.Terminal, TestID: "terminal-session", Style: fill,
							CopyOnSelect:    copyOnSelect,
							NoLinkHighlight: cfg.noLinkHighlight, OptionAsMeta: cfg.optionAsMeta, Cols: initialCols, Rows: initialRows,
							PassKeys: passKeys,
							Theme:    &palette, DarkTheme: &palette, Padding: terminal.Padding{X: -1, Y: -1}, MinimumContrast: 4.5,
							RightClickAction: terminal.RightClickIgnore, MouseReporting: func() bool { return w.effectiveTerminalPreferences(projectRootPath(tree)).MouseReporting },
							OnOpenLink: func(link terminal.Link) bool { return w.openTerminalLink(tree, link) },
							OnFocus: func() {
								if tab.group.Get() != nil {
									tree.terminals.selectTab(tab)
								} else {
									tab.unseenDone.Set(false)
								}
								w.autoSaveOnSwitch()
							},
						}}}
				})
			}(),
		}}
}
