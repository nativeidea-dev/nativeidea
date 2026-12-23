package workbench

import (
	"context"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/go-dap"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (s *goDebugSession) evaluate(cx *core.Scope, expression, mode string, receive func(dap.Variable, error)) {
	s.evaluateContext(cx, s.ctx, expression, mode, receive)
}

func (s *goDebugSession) evaluateContext(cx *core.Scope, parent context.Context, expression, mode string, receive func(dap.Variable, error)) {
	client, stop, frame := s.client.Get(), s.stopped.Get(), s.frame.Get()
	if client == nil || stop == nil || frame == 0 {
		return
	}
	revision := s.frameRequest
	go func() {
		ctx, cancel := context.WithTimeout(parent, 5*time.Second)
		defer cancel()
		result, err := client.Evaluate(ctx, frame, expression, mode)
		cx.Post(func() {
			if parent.Err() == nil && s.active.Get() && s.stopped.Get() == stop && s.frameRequest == revision {
				receive(dap.Variable{Name: expression, Value: result.Result, Type: result.Type,
					VariablesReference: result.VariablesReference}, err)
			}
		})
	}()
}

var debugIndexName = regexp.MustCompile(`^\[?[0-9]+\]?$`)

// Keep the adapter's indices in row IDs so toggling sort preserves loaded children.
func debugVariableOrder(values []dap.Variable, sorted bool) []int {
	order := make([]int, len(values))
	indices := true
	for i, value := range values {
		order[i] = i
		indices = indices && debugIndexName.MatchString(value.Name)
	}
	if sorted && !indices {
		compare := collate.New(language.Und, collate.IgnoreCase, collate.IgnoreDiacritics, collate.Numeric)
		slices.SortStableFunc(order, func(a, b int) int { return compare.CompareString(values[a].Name, values[b].Name) })
	}
	return order
}

func (w *workbench) debugVariables(cx *core.Scope, tree *projectTree, session *goDebugSession) core.Node {
	tr := locales.For(cx)
	field := new(core.Ref)
	expression := core.NewSignal(cx, "")
	paused := func() bool { return session.stopped.Get() != nil && session.frame.Get() != 0 }
	liveWatchesEnabled := func() bool {
		return session.isJavaScript && session.active.Get() && w.effectiveDebuggerDataViewPreferences(tree.root.Path).LiveWatches
	}
	canEvaluateWatch := func() bool { return paused() || liveWatchesEnabled() }
	return core.Dynamic(func(cx *core.Scope) core.Node {
		stop, frame := session.stopped.Get(), session.frame.Get()
		result := core.NewSignal[*dap.Variable](cx, nil)
		revision := 0
		evaluate := func() {
			text := strings.TrimSpace(expression.Get())
			if text == "" || !paused() {
				return
			}
			revision++
			request := revision
			session.evaluate(cx, text, "watch", func(value dap.Variable, err error) {
				if request == revision {
					if err != nil {
						value.Value = err.Error()
					}
					result.Set(&value)
				}
			})
		}
		watches := core.NewSignalFunc(cx, []dap.Variable(nil), nil)
		cx.Effect(func() {
			names := w.debugWatches.Get()
			client := session.client.Get()
			active := session.active.Get()
			liveWatches := session.isJavaScript && active && w.effectiveDebuggerDataViewPreferences(tree.root.Path).LiveWatches
			if stop == nil || frame == 0 {
				if !liveWatches || client == nil || len(names) == 0 {
					watches.Set(nil)
					return
				}
				ctx, cancel := context.WithCancel(session.ctx)
				cx.Cleanup(cancel)
				interval := jsLiveWatchRefreshInterval
				if interval <= 0 {
					interval = time.Second
				}
				watchList := slices.Clone(names)
				go func() {
					evaluatePass := func() {
						passCtx, passCancel := context.WithTimeout(ctx, 4*time.Second)
						defer passCancel()
						values := make([]dap.Variable, 0, len(watchList))
						for _, name := range watchList {
							value, err := client.Evaluate(passCtx, 0, name, "watch")
							if err != nil {
								value.Result = err.Error()
							}
							values = append(values, dap.Variable{Name: name, Value: value.Result, Type: value.Type, VariablesReference: value.VariablesReference})
							if passCtx.Err() != nil {
								return
							}
						}
						cx.Post(func() {
							if ctx.Err() == nil && session.active.Get() && session.stopped.Get() == nil && session.client.Get() == client {
								watches.Set(values)
							}
						})
					}
					evaluatePass()
					ticker := time.NewTicker(interval)
					defer ticker.Stop()
					for {
						select {
						case <-ctx.Done():
							return
						case <-ticker.C:
							evaluatePass()
						}
					}
				}()
				return
			}
			if client == nil {
				return
			}
			ctx, cancel := context.WithTimeout(cx.Context(), 5*time.Second)
			cx.Cleanup(cancel)
			go func() {
				values := make([]dap.Variable, 0, len(names))
				for _, name := range names {
					value, err := client.Evaluate(ctx, frame, name, "watch")
					if err != nil {
						value.Result = err.Error()
					}
					values = append(values, dap.Variable{Name: name, Value: value.Result, Type: value.Type, VariablesReference: value.VariablesReference})
					if ctx.Err() != nil {
						break
					}
				}
				cx.Post(func() {
					if ctx.Err() == nil && session.stopped.Get() == stop && session.frame.Get() == frame {
						watches.Set(values)
					}
				})
			}()
		})
		addWatch := iconButton(cx, "debug.watch.add", tr.DebugAddWatch, icons.Plus, 22, func() {
			text := strings.TrimSpace(expression.Get())
			if w.addDebugWatch(text) {
				revision++
				if value := result.Get(); value != nil && value.Name == text {
					result.Set(nil)
				}
				expression.Set("")
			}
		})
		addWatch.Disabled = func() bool { return !canEvaluateWatch() || strings.TrimSpace(expression.Get()) == "" }
		history := iconButton(cx, "debug.watch.history", tr.DebugWatches, icons.ChevronDown, 22, nil)
		history.Disabled = func() bool { return !canEvaluateWatch() || len(w.debugWatches.Get()) == 0 }
		input := core.Input{TestID: "debug.evaluate", Ref: field, PlaceholderFunc: tr.DebugEvaluate, LabelFunc: tr.DebugEvaluate,
			Value: expression.Get, OnChange: expression.Set, Disabled: func() bool { return !canEvaluateWatch() },
			MaxLength: 4096, NoAutoCorrect: true,
			Style: fill.Merge(core.Style{Height: core.Pt(26), FontSize: bodySize}),
			StyleFunc: func() core.Style {
				return core.Style{Color: role(cx, "text")(), PlaceholderColor: role(cx, "textMuted")()}
			}}
		return core.View{Style: fill, Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Height: core.Pt(28), Gap: 2, Padding: core.Edges{Left: 8, Right: 4}, Borders: core.Edges{Bottom: 1}}),
				StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} }, Children: []core.Node{
					debugExpressionField(cx, input, evaluate), addWatch,
					menuButton(history, func() []desktop.MenuItem {
						var items []desktop.MenuItem
						for _, watch := range w.debugWatches.Get() {
							items = append(items, desktop.MenuItem{Label: watch, OnSelect: func() { expression.Set(watch); field.Focus() }})
						}
						return items
					}, core.AlignEnd, nil),
				}},
			core.Show{When: func() bool {
				return (stop == nil || frame == 0) && !(liveWatchesEnabled() && len(w.debugWatches.Get()) > 0)
			}, Then: func(cx *core.Scope) core.Node {
				return core.Text{ContentFunc: func() string {
					if session.active.Get() {
						return tr.DebugVariablesWhileSuspended()
					}
					return tr.DebugSessionFinished()
				}, Style: core.Style{Padding: core.Symmetric(4, 8)}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
			}, Else: func(cx *core.Scope) core.Node {
				return w.debugValueTree(cx, tree, session, "debug-variables", tr.DebuggerVariables,
					result.Get, watches.Get, session.vars.Get)
			}},
		}}
	})
}

func (w *workbench) addDebugWatch(text string) bool {
	if text == "" || slices.Contains(w.debugWatches.Get(), text) {
		return false
	}
	w.storeSetting(w.debugWatches.Set(append(slices.Clone(w.debugWatches.Get()), text)))
	return true
}

func debugExpressionField(cx *core.Scope, input core.Input, submit func()) core.Input {
	focused, composing := core.NewSignal(cx, false), core.NewSignal(cx, false)
	input.OnFocus = func() { focused.Set(true) }
	input.OnBlur = func() {
		focused.Set(false)
		composing.Set(false)
	}
	input.OnCompositionChange = func(event core.Composition) { composing.Set(event.Composing) }
	input.SubmitBehavior = core.SubmitBehaviorSubmit
	input.OnSubmit = func(string) {
		if !composing.Get() {
			submit()
		}
	}
	cx.Effect(func() {
		if focused.Get() && !composing.Get() && (input.Disabled == nil || !input.Disabled()) {
			cx.OnKeyWith("enter", core.KeyOptions{When: core.KeyAlways}, submit)
		}
	})
	return input
}

func (w *workbench) debugValueTree(cx *core.Scope, tree *projectTree, session *goDebugSession, id string, label func() string,
	evaluation func() *dap.Variable, watches, locals func() []dap.Variable, expanded ...string) core.Node {
	tr := locales.For(cx)
	var treeRef base.TreeRef
	children := core.NewSignalFunc(cx, map[string][]dap.Variable{}, nil)
	type valueRow struct {
		value dap.Variable
		watch bool
	}
	type results struct {
		items []base.TreeItem
		rows  map[string]valueRow
	}
	data := core.NewMemo(cx, func() *results {
		loaded := children.Get()
		sortValues := w.effectiveDebuggerDataViewPreferences(tree.root.Path).SortValues
		r := &results{rows: make(map[string]valueRow)}
		var node func(id string, value dap.Variable, watch bool) base.TreeItem
		node = func(id string, value dap.Variable, watch bool) base.TreeItem {
			r.rows[id] = valueRow{value: value, watch: watch}
			item := base.TreeItem{ID: id, Label: value.Name + " = " + value.Value}
			if value.VariablesReference > 0 {
				if values, ok := loaded[id]; ok {
					for _, i := range debugVariableOrder(values, sortValues) {
						item.Children = append(item.Children, node(id+"/"+strconv.Itoa(i), values[i], false))
					}
				} else {
					item.Children = []base.TreeItem{{ID: id + "/loading", Label: tr.Loading(), Disabled: true}}
				}
			}
			return item
		}
		if value := evaluation(); value != nil {
			r.items = append(r.items, node("eval:"+value.Name, *value, false))
		}
		if watches != nil {
			for _, value := range watches() {
				r.items = append(r.items, node("watch:"+value.Name, value, true))
			}
		}
		if locals != nil {
			values := locals()
			for _, i := range debugVariableOrder(values, sortValues) {
				r.items = append(r.items, node("value:"+strconv.Itoa(i), values[i], false))
			}
		}
		return r
	})
	loading := make(map[string]bool)
	loadChildren := func(id string) {
		entry := data.Get().rows[id]
		client := session.client.Get()
		_, loaded := children.Get()[id]
		if client == nil || entry.value.VariablesReference == 0 || loaded || loading[id] {
			return
		}
		loading[id] = true
		go func() {
			ctx, cancel := context.WithTimeout(session.ctx, 5*time.Second)
			defer cancel()
			values, err := client.Children(ctx, entry.value.VariablesReference)
			cx.Post(func() {
				delete(loading, id)
				if w.debugSessionCurrent(tree, session) && data.Get().rows[id].value.VariablesReference == entry.value.VariablesReference {
					if err != nil {
						values = []dap.Variable{{Name: err.Error()}}
					}
					next := maps.Clone(children.Get())
					next[id] = values
					children.Set(next)
				}
			})
		}()
	}
	if len(expanded) > 0 {
		cx.Post(func() {
			for _, id := range expanded {
				loadChildren(id)
			}
			treeRef.Focus()
		})
	}
	return base.Tree{TestID: id, Label: label(), Ref: &treeRef, Style: fill, DefaultExpanded: expanded,
		Items: func() []base.TreeItem { return data.Get().items }, OnExpand: loadChildren,
		EstimatedSize: w.metrics().row, ListStyle: core.Style{Padding: core.Symmetric(0, 4)},
		ItemStyleFunc: func() core.Style {
			return core.Style{Height: core.Pt(w.metrics().row), CornerRadius: 4,
				Hover: &core.Style{Background: cx.Palette().SurfaceHover}, AriaSelected: &core.Style{Background: cx.Palette().Selection}}
		}, Row: func(cx *core.Scope, rowInfo base.TreeRow) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				entry := rowInfo.Entry()
				rowValue, ok := data.Get().rows[entry.ID]
				if !ok {
					return core.Text{Content: entry.Label, Style: core.Style{Padding: core.Edges{Left: 32}}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
				}
				value := rowValue.value
				var arrow core.Node = core.View{Style: core.Style{Width: core.Pt(14)}}
				if entry.Folder {
					b := iconButton(cx, "", tr.ToggleFolder, icons.ChevronRight, 14, rowInfo.Toggle)
					b.NoFocus = true
					b.Children = []core.Node{icons.ViewOf(func() glyph {
						if rowInfo.Expanded() {
							return icons.ChevronDown
						}
						return icons.ChevronRight
					}, 14, role(cx, "textMuted"))}
					arrow = b
				}
				code := strings.ReplaceAll(value.Value, "\n", " ")
				text := []core.Span{{Content: value.Name, StyleFunc: ui.Colored(role(cx, "debugVariableName"))}}
				if code != "" {
					text = append(text, core.Span{Content: " = ", StyleFunc: ui.Colored(role(cx, "textMuted"))})
					if value.Type != "" {
						text = append(text, core.Span{Content: "{" + value.Type + "} ", StyleFunc: ui.Colored(role(cx, "textMuted"))})
					}
					span := core.Span{Content: code}
					if _, err := strconv.ParseFloat(code, 64); err == nil {
						span.StyleFunc = ui.Colored(role(cx, "debugNumber"))
					}
					text = append(text, span)
				}
				return core.View{Style: row.Merge(core.Style{Height: core.Pct(100), Padding: core.Edges{Left: 6 + core.Points(entry.Depth)*14}, Gap: 4}),
					OnContextMenu: func(e core.ContextMenuEvent) {
						items := []desktop.MenuItem{{Label: tr.EditorCopy(), Shortcut: "mod+c", OnSelect: func() { cx.SetClipboard(value.Value) }}}
						if rowValue.watch {
							items = append(items, desktop.MenuItem{Label: tr.DebugRemoveWatch(), OnSelect: func() {
								all := slices.DeleteFunc(slices.Clone(w.debugWatches.Get()), func(name string) bool { return name == value.Name })
								w.storeSetting(w.debugWatches.Set(all))
							}})
						}
						showPopupMenu(cx, items, e.PagePosition, treeRef.Focus)
					}, Children: []core.Node{
						arrow, icons.View(icons.Variable, 16, nil),
						core.Text{Spans: text, MaxLines: 1, Style: fill.Merge(core.Style{FontFamily: codeFont, FontSize: bodySize})},
					}}
			})
		}}
}

func (w *workbench) debugConsoleView(cx *core.Scope, tree *projectTree, s *goDebugSession) core.Node {
	tr := locales.For(cx)
	findRef := new(core.Ref)
	showFind := func() {
		s.findOpen.Set(true)
		cx.Post(findRef.Focus)
	}
	cx.Effect(func() {
		if w.pane.Get() == debugPaneID && w.openDialog.Get() == "" && tree.docks.visible(debugPaneID) {
			cx.OnKeyWith("mod+f", core.KeyOptions{When: core.KeyAlways}, showFind)
		}
	})
	tools := core.View{TestID: "debug.console-tools", Role: core.RoleToolbar, LabelFunc: tr.DebugConsoleActions,
		Style:     core.Style{Gap: 2, Padding: core.All(3), Borders: core.Edges{Right: 1}, FlexShrink: core.NoShrink},
		StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} }, Children: []core.Node{
			runToggle(cx, "debug.find", tr.RunFind, icons.Search, s.findOpen.Get, func() {
				if s.findOpen.Get() {
					s.findOpen.Set(false)
				} else {
					showFind()
				}
			}),
			runToggle(cx, "debug.follow", tr.RunScrollToEnd, icons.ScrollDown, s.follow.Get, func() { s.follow.Set(!s.follow.Get()) }),
			runToggle(cx, "debug.wrap", tr.RunSoftWrap, icons.SoftWrap, s.softWrap.Get, func() {
				s.softWrapOverride.Set(true)
				s.softWrap.Set(!s.softWrap.Get())
			}),
			iconButton(cx, "debug.clear", tr.DebugClearConsole, icons.Delete, 24, func() { s.output.Set(nil) }),
		}}
	command := core.NewSignal(cx, "")
	placeholder := func() string {
		if !s.active.Get() {
			return tr.DebugSessionFinished()
		}
		if s.stopped.Get() == nil {
			return tr.DebuggerRunningRequired()
		}
		return tr.DebugEvalConsole()
	}
	font := core.NewMemoFunc(cx, w.currentConsoleFont, consoleFontSpec.equal)
	input := core.Input{TestID: "debug.console.input", LabelFunc: tr.DebugConsoleInput, PlaceholderFunc: placeholder,
		Value: command.Get, OnChange: command.Set, MaxLength: 4096, NoAutoCorrect: true,
		Disabled: func() bool { return s.stopped.Get() == nil || s.frame.Get() == 0 },
		Style:    fill, StyleFunc: func() core.Style {
			f := font.Get()
			return core.Style{
				Height:           core.Pt(max(core.Points(26), f.RowHeight+6)),
				FontFamily:       f.Family,
				FontSize:         f.Size,
				FontWeight:       f.Weight,
				FontFeatures:     f.Features,
				Color:            role(cx, "text")(),
				PlaceholderColor: role(cx, "textMuted")(),
			}
		}}
	submit := func() {
		text := strings.TrimSpace(command.Get())
		if text == "" {
			return
		}
		command.Set("")
		s.appendOutput([]runOutput{{stream: workspace.GoSystem, text: "› " + text + "\n"}})
		s.evaluate(cx, text, "repl", func(value dap.Variable, err error) {
			chunk := runOutput{text: value.Value + "\n"}
			if err != nil {
				chunk = runOutput{stream: workspace.GoStderr, text: err.Error() + "\n"}
			}
			s.appendOutput([]runOutput{chunk})
		})
	}
	evaluate := core.View{TestID: "debug.console.evaluate", Style: row.Merge(core.Style{Gap: 6, Borders: core.Edges{Top: 1}, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			f := font.Get()
			return core.Style{
				Height:      core.Pt(max(core.Points(29), f.RowHeight+9)),
				BorderColor: role(cx, "line")(),
			}
		}, Children: []core.Node{
			core.Text{TestID: "debug.console.prompt", Content: "›", StyleFunc: func() core.Style {
				style := font.Get().textStyle()
				style.Color = role(cx, "textMuted")()
				return style
			}},
			debugExpressionField(cx, input, submit),
		}}
	s.onSourceLink = func(link workspace.PythonSourceLink) {
		w.openPythonSourceLink(tree, s.config.WorkingDirectory, link)
	}
	return core.View{Style: fill.Merge(core.Style{Direction: core.Row}), Children: []core.Node{
		tools,
		core.View{Style: fill, Children: []core.Node{
			w.executionConsole(cx, debugPaneID, "debug-console", tr.DebugConsole, &s.executionConsole, findRef),
			core.View{Style: core.Style{Padding: core.Symmetric(0, 12), FlexShrink: core.NoShrink}, Children: []core.Node{evaluate}},
		}},
	}}
}

func (w *workbench) debugBreakpointsDialog(cx *core.Scope, tree *projectTree, close func()) core.Node {
	tr := locales.For(cx)
	dialog := centeredDialog(cx, 500)
	dialog.TestID, dialog.LabelFunc, dialog.DefaultOpen = "debug.breakpoints-dialog", tr.DebugBreakpoints, true
	dialog.Animation = core.ModalNone
	dialog.OnCancel = close
	items := func() []workspace.SourceLocation {
		var all []workspace.SourceLocation
		for path, lines := range w.breakpoints.Get()[tree.root.Path] {
			for _, line := range lines {
				all = append(all, workspace.SourceLocation{Path: path, Start: workspace.Position{Line: line}})
			}
		}
		slices.SortFunc(all, func(a, b workspace.SourceLocation) int {
			if byFile := strings.Compare(a.Path, b.Path); byFile != 0 {
				return byFile
			}
			return a.Start.Line - b.Start.Line
		})
		return all
	}
	dialog.Children = []core.Node{
		core.View{Style: core.Style{Gap: 10, Padding: core.All(12)}, Children: []core.Node{
			centeredDialogTitle(cx, tr.DebugBreakpoints, close, nil),
			core.Scroll{Style: core.Style{MaxHeight: core.Pt(320)}, Children: []core.Node{
				core.Each(items, func(at workspace.SourceLocation) workspace.SourceLocation { return at },
					func(cx *core.Scope, selected func() workspace.SourceLocation, _ func() int) core.Node {
						at := selected()
						label := at.Path + ":" + strconv.Itoa(at.Start.Line+1)
						condInput := core.Input{
							TestID:          "debug.breakpoint.condition",
							LabelFunc:       tr.DebugBreakpointCondition,
							PlaceholderFunc: tr.DebugBreakpointConditionPlaceholder,
							NoAutoCorrect:   true,
							Value:           func() string { return w.breakpointCondition(tree, at.Path, at.Start.Line) },
							OnChange:        func(v string) { w.setBreakpointCondition(tree, at.Path, at.Start.Line, v) },
							Style: core.Style{
								Width: core.Pt(165), Height: core.Pt(24), Padding: core.Symmetric(0, 6),
								CornerRadius: 4, BorderWidth: 1, FontFamily: codeFont, FontSize: labelSize,
							},
							StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
						}
						return core.View{Style: row.Merge(core.Style{Gap: 5, Padding: core.Symmetric(2, 5)}), Children: []core.Node{
							icons.View(icons.Breakpoint, 16, nil),
							base.Button{Label: label, Style: row.Merge(fill), OnPress: func(core.PressEvent) { close(); w.openSourceLocation(tree, at) },
								StyleFunc: func() core.Style { return hoverStyle(cx) }, Children: []core.Node{core.Text{Content: label, MaxLines: 1}}},
							condInput,
							iconButton(cx, "debug.breakpoint.remove", tr.DebugRemoveBreakpoint, icons.Minus, 24,
								func() { w.toggleGoBreakpointAt(tree, at.Path, at.Start.Line) }),
						}}
					}),
				core.Show{When: func() bool { return len(items()) == 0 }, Then: func(*core.Scope) core.Node {
					return core.Text{ContentFunc: tr.DebugNoBreakpoints, StyleFunc: ui.Colored(role(cx, "textMuted"))}
				}},
			}},
			core.View{Style: row.Merge(core.Style{JustifyContent: core.JustifyEnd}),
				Children: []core.Node{recentRemovalButton(cx, "debug.breakpoints.close", tr.Close, close, true)}},
		}},
	}
	return dialog
}
