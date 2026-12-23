package workbench

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type goBuildResult struct {
	messages  []workspace.GoBuildMessage
	elapsed   time.Duration
	cancelled bool
	failed    bool
}

func buildMessageErrorCount(messages []workspace.GoBuildMessage) int {
	total := 0
	for _, msg := range messages {
		if msg.IsError() {
			total++
		}
	}
	return total
}

func projectHasGoBuild(tree *projectTree) bool {
	if tree == nil {
		return false
	}
	if tab := tree.w.active.Get(); tab != nil && goFile(tab.path.Get()) {
		return true
	}
	tree.revision.Get()
	if directory := tree.dirs["."]; directory != nil {
		for _, entry := range directory.Entries {
			if entry.Name() == "go.mod" || entry.Name() == "go.work" {
				return true
			}
		}
	}
	return false
}

func (w *workbench) defaultProjectBuildAction(tree *projectTree) string {
	if tab := w.active.Get(); tab != nil && goFile(tab.path.Get()) || projectHasGoBuild(tree) {
		return goBuildID
	}
	if cmakeProjectPresent(tree) {
		return cmakeBuildID
	}
	if javaProjectPresent(tree) {
		return javaBuildID
	}
	if dotnetProjectPresent(tree) {
		return dotnetBuildID
	}
	return goBuildID
}

func (w *workbench) goBuildView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	current := tree.executions.build.Get
	hovered, menuOpen := core.NewSignal(cx, false), core.NewSignal(cx, false)
	rerun := iconButton(cx, "build.rerun", tr.RebuildLast, icons.Rerun, 20, func() {
		if s := current(); s != nil {
			s.rerun()
		} else {
			w.runAction(w.defaultProjectBuildAction(tree))
		}
	})
	rerun.Disabled = func() bool {
		return !tree.trusted.Get() || current() != nil && current().active.Get()
	}
	stop := iconButton(cx, "build.stop", tr.StopBuild, icons.Stop, 20, func() { w.runAction(stopBuildID) })
	stop.Disabled = func() bool { return current() == nil || !current().active.Get() }
	return core.View{TestID: "build-tool-window", Role: core.RoleRegion, LabelFunc: tr.BuildMenu, Style: fill.Merge(core.Style{Overflow: core.Hidden}),
		OnMouseEnter: func(core.MouseEvent) { hovered.Set(true) },
		OnMouseLeave: func(core.MouseEvent) { hovered.Set(false) },
		StyleFunc: func() core.Style {
			return core.Style{Background: w.toolWindowSurface(cx), CornerRadius: w.metrics().radius}
		},
		Children: []core.Node{
			w.executionHeader(cx, tree, buildPaneID, tr.BuildMenu, hovered.Get, menuOpen, nil, rerun, stop),
			core.Dynamic(func(cx *core.Scope) core.Node {
				if session := current(); session != nil {
					return w.buildResults(cx, tree, session)
				}
				return executionEmpty(cx, "build.empty", tr.NoBuildOutput, core.Text{ContentFunc: tr.BuildEmptyHint})
			}),
		}}
}

func (w *workbench) executionHeader(cx *core.Scope, tree *projectTree, pane string, title func() string,
	hovered func() bool, menuOpen *core.Signal[bool], tabs core.Node, tools ...core.Node) core.Node {
	tr := locales.For(cx)
	options := iconButton(cx, pane+".window-options", tr.ToolWindowOptions, icons.MoreVertical, 20, nil)
	hide := iconButton(cx, pane+".hide", tr.HideToolWindowButton, icons.Hide, 20, func() { w.hideDock(tree, pane) })
	buttons := append(tools, menuButton(options, func() []core.MenuItem {
		return w.dockWindowMenuItems(tree, pane, tr)
	}, core.AlignEnd, menuOpen.Set), hide)
	return core.View{TestID: pane + ".header", Style: row.Merge(core.Style{Gap: 4, Padding: core.Symmetric(0, 8), FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			style := w.textStyle(bodySize).Merge(core.Style{Height: core.Pt(w.metrics().header)})
			if tabs != nil {
				style.Borders = core.Edges{Bottom: 1}
				style.BorderColor = role(cx, "line")()
			}
			return style
		},
		Children: []core.Node{
			core.Text{ContentFunc: title, Style: core.Style{FontWeight: ui.Semibold, Padding: core.Symmetric(0, 4), FlexShrink: core.NoShrink}},
			core.Show{When: func() bool { return tabs != nil }, Then: func(*core.Scope) core.Node {
				return core.View{Style: core.Style{Width: core.Pt(2)}}
			}},
			tabs,
			core.View{Style: fill, OnPress: func(e core.PressEvent) {
				if e.Clicks == 2 {
					w.toggleDockMaximize(tree, pane)
				}
			}, OnMouseDown: w.withMouseKeymap(func(e core.MouseButtonEvent) {
				if e.Button == core.MouseButtonMiddle {
					w.hideDock(tree, pane)
				}
			})},
			core.View{Style: row.Merge(core.Style{Gap: 2, FlexShrink: core.NoShrink}), StyleFunc: func() core.Style {
				if hovered() || w.pane.Get() == pane || menuOpen.Get() {
					return core.Style{}
				}
				return core.Style{Opacity: core.Alpha(0)}
			}, Children: buttons},
		}}
}

func executionEmpty(cx *core.Scope, id string, title func() string, hint core.Node) core.Node {
	scroll := new(core.Ref)
	return core.Scroll{TestID: id, Ref: scroll, Style: fill, Children: []core.Node{
		core.View{Style: center.Merge(core.Style{Gap: 8, Padding: core.All(16)}), StyleFunc: func() core.Style {
			box, _ := scroll.ContentBox()
			return core.Style{MinHeight: core.Pt(box.Size.Height), Color: role(cx, "textMuted")()}
		}, Children: []core.Node{core.Text{ContentFunc: title}, hint}},
	}}
}

func (w *workbench) buildResults(cx *core.Scope, tree *projectTree, session *goExecution) core.Node {
	tr := locales.For(cx)
	const rootID = "build"
	type results struct {
		items     []base.TreeItem
		expanded  []string
		locations map[string]workspace.GoBuildMessage
		counts    map[string]int
	}
	data := core.NewMemo(cx, func() *results {
		root := base.TreeItem{ID: rootID, Label: session.config.Name}
		r := &results{expanded: []string{rootID}, locations: make(map[string]workspace.GoBuildMessage), counts: make(map[string]int)}
		if completed := session.build.Get(); completed != nil {
			groups := make(map[string]int)
			for i, message := range completed.messages {
				id := "error:" + strconv.Itoa(i)
				r.locations[id] = message
				line, _, _ := strings.Cut(message.Text, "\n")
				item := base.TreeItem{ID: id, Label: line}
				if message.Path == "" {
					root.Children = append(root.Children, item)
					continue
				}
				index, exists := groups[message.Path]
				if !exists {
					index = len(root.Children)
					groups[message.Path] = index
					id := "file:" + message.Path
					r.locations[id] = message
					r.expanded = append(r.expanded, id)
					root.Children = append(root.Children, base.TreeItem{ID: id, Label: filepath.Base(message.Path)})
				}
				group := &root.Children[index]
				group.Children = append(group.Children, item)
				if message.IsError() {
					r.counts[group.ID]++
				}
			}
		}
		r.items = []base.TreeItem{root}
		return r
	})
	selected := core.NewSignal(cx, "")
	expanded := core.NewSignalFunc(cx, []string{rootID}, slices.Equal)
	var treeRef base.TreeRef
	cx.Effect(func() {
		expanded.Set(data.Get().expanded)
		if complete := session.build.Get(); complete != nil && len(complete.messages) > 0 {
			selected.Set("error:0")
			cx.Post(func() { treeRef.RevealItem("error:0") })
		}
	})
	open := func(id string) {
		if msg := data.Get().locations[id]; msg.Path != "" {
			w.openSourceLocation(tree, msg.SourceLocation)
		}
	}
	cx.Effect(func() {
		if w.pane.Get() == buildPaneID && w.openDialog.Get() == "" {
			cx.OnKeyWith("f4", core.KeyOptions{When: core.KeyNotEditing}, func() { open(selected.Get()) })
		}
	})
	list := base.Tree{TestID: "build-tree", Label: tr.BuildMenu(), Style: fill, Ref: &treeRef,
		EstimatedSize: w.metrics().row, ListStyle: core.Style{Padding: core.Symmetric(0, 6)},
		Items: func() []base.TreeItem { return data.Get().items }, Expanded: expanded.Get, OnExpandedChange: expanded.Set,
		Selected: func() *string { id := selected.Get(); return &id }, OnSelectedChange: selected.Set, OnAction: open,
		ItemStyleFunc: func() core.Style {
			color := role(cx, "inactiveRow")()
			if w.pane.Get() == buildPaneID {
				color = role(cx, "selection")()
			}
			return core.Style{Height: core.Pt(w.metrics().row), CornerRadius: 4,
				Hover: &core.Style{Background: cx.Palette().SurfaceHover}, AriaSelected: &core.Style{Background: color}}
		},
		Row: func(cx *core.Scope, info base.TreeRow) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				entry := info.Entry()
				if entry.ID == "" {
					return nil
				}
				results := data.Get()
				return w.buildResultRow(cx, session, entry, info, results.locations[entry.ID], results.counts[entry.ID])
			})
		}}
	size := core.NewSignal(cx, core.Points(0))
	return base.ResizablePanelGroup{TestID: "build.split", Axis: base.Horizontal, Style: fill, HandleLabel: tr.ResizeBuildOutput(),
		HandleStyleFunc: func() core.Style { return core.Style{Background: role(cx, "line")()} },
		OnLayout:        func(bounds core.Bounds) { size.Set(bounds.Size.Width) },
		Panels: []base.ResizablePanel{
			{MinSize: 120, Size: func() core.Points { return size.Get() / 3 }, Children: []core.Node{list}},
			{MinSize: 120, Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
				id := selected.Get()
				if strings.HasPrefix(id, "error:") {
					return w.buildMessageView(cx, data.Get().locations[id], func() { open(id) })
				}
				return w.buildConsole(cx, session)
			})}},
		}}
}

func (w *workbench) buildResultRow(cx *core.Scope, session *goExecution, entry base.TreeEntry, info base.TreeRow, msg workspace.GoBuildMessage, count int) core.Node {
	tr := locales.For(cx)
	indent := core.Points(0)
	if entry.Depth > 0 {
		indent = 20 * core.Points(entry.Depth)
	}
	var arrow core.Node = core.View{Style: core.Style{Width: core.Pt(14)}}
	if entry.Folder {
		button := iconButton(cx, "", tr.ToggleFolder, icons.ChevronDown, 14, info.Toggle)
		button.NoFocus = true
		button.Children = []core.Node{icons.ViewOf(func() glyph {
			if info.Expanded() {
				return icons.ChevronDown
			}
			return icons.ChevronRight
		}, 14, role(cx, "textMuted"))}
		arrow = button
	}
	var icon core.Node = icons.View(icons.Error, 14, nil)
	detail, elapsed := buildLocation(msg, false), ""
	style := core.Style{}
	if entry.Depth == 0 {
		if result := session.build.Get(); result == nil {
			icon, detail = ui.Spinner{Size: 14, LabelFunc: tr.BuildInProgress}, tr.ExecutionRunning()
		} else {
			elapsed = formatBuildDuration(result.elapsed)
			errors := buildMessageErrorCount(result.messages)
			switch {
			case result.cancelled:
				icon, detail = icons.View(icons.Warning, 14, nil), tr.ExecutionStopped()
			case errors != 0:
				detail = buildErrorCount(tr, errors)
			case result.failed:
				detail = tr.ExecutionFailed("")
			default:
				icon, detail = icons.View(icons.Success, 14, nil), tr.BuildFinished()
			}
		}
	} else if entry.Folder {
		icon = w.fileIconView(cx, "", func() string { return msg.Path }, 16, nil)
		style = core.Style{
			TextDecoration:          core.TextDecorationUnderline,
			TextDecorationStyle:     core.DecorationWavy,
			TextDecorationColor:     role(cx, "danger")(),
			TextDecorationThickness: core.Pt(diagnosticWavyThickness),
			TextUnderlineOffset:     core.Pt(diagnosticUnderlineOffset),
		}
		dir := filepath.Dir(msg.Path)
		if count > 0 {
			detail = buildErrorCount(tr, count)
			if dir != "." {
				detail = filepath.ToSlash(dir) + "  " + detail
			}
		} else if dir != "." {
			detail = filepath.ToSlash(dir)
		}
	} else if !msg.IsError() {
		icon = icons.View(icons.Warning, 14, nil)
	}
	id := ""
	if entry.Depth == 0 {
		id = "build-status"
	}
	return core.View{Style: row.Merge(core.Style{Height: core.Pct(100), Gap: 6, Padding: core.Edges{Left: 5 + indent, Right: 10}}),
		Children: []core.Node{arrow, icon, core.Text{Content: entry.Label, MaxLines: 1, Style: style},
			core.Text{TestID: id, Content: detail, MaxLines: 1, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			core.View{Style: fill},
			core.Text{Content: elapsed, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		}}
}

func formatBuildDuration(elapsed time.Duration) string {
	if elapsed < time.Second {
		return strconv.FormatInt(elapsed.Milliseconds(), 10) + " ms"
	}
	return strconv.FormatFloat(elapsed.Seconds(), 'f', 1, 64) + " s"
}

func buildErrorCount(tr locales.Messages, count int) string {
	word := tr.ProblemsErrors()
	if count == 1 {
		word = tr.ProblemsError()
	}
	return strconv.Itoa(count) + " " + word
}

func buildLocation(msg workspace.GoBuildMessage, withPath bool) string {
	if msg.Path == "" {
		return ""
	}
	path := ""
	if withPath {
		path = filepath.ToSlash(msg.Path)
	}
	return path + ":" + strconv.Itoa(msg.Start.Line+1) + ":" + strconv.Itoa(msg.Start.Column+1)
}

func (w *workbench) buildMessageView(cx *core.Scope, msg workspace.GoBuildMessage, open func()) core.Node {
	font := core.NewMemoFunc(cx, w.currentConsoleFont, consoleFontSpec.equal)
	return core.Scroll{TestID: "build.detail", Style: fill, Children: []core.Node{
		core.View{
			Style:     core.Style{Padding: core.Edges{Top: 4, Left: 12, Right: 12}, AlignItems: core.AlignStart},
			StyleFunc: func() core.Style { return font.Get().textStyle() },
			Children: []core.Node{
				core.Show{When: func() bool { return msg.Path != "" }, Then: func(cx *core.Scope) core.Node {
					location := buildLocation(msg, true)
					return base.Button{TestID: "build.source", Role: core.RoleLink, Label: location,
						OnPress: func(core.PressEvent) { open() }, StyleFunc: ui.Colored(role(cx, "link")),
						Children: []core.Node{core.Text{Content: location, StyleFunc: func() core.Style { return font.Get().textStyle() }}}}
				}},
				core.Text{Content: msg.Text, Selectable: core.SelectableOn, StyleFunc: func() core.Style {
					style := font.Get().textStyle()
					style.Color = role(cx, "danger")()
					return style
				}},
			},
		},
	}}
}

func (w *workbench) buildConsole(cx *core.Scope, session *goExecution) core.Node {
	tr := locales.For(cx)
	scroll := new(core.Ref)
	hscroll := new(core.Ref)
	viewportWidth := core.NewSignal(cx, core.Points(0))
	var hOffset core.Points
	var scrollOffset core.Points
	draggingScroll := false
	pendingDragEndFollow := false
	font := core.NewMemoFunc(cx, w.currentConsoleFont, consoleFontSpec.equal)
	lines := core.NewMemoFunc(cx, func() []consoleOutputLine {
		return consoleOutputLines(session.output.Get())
	}, nil)
	contentWidth := core.NewMemo(cx, func() core.Points {
		if session.softWrap.Get() {
			return 0
		}
		return consoleMaxContentWidth(cx, lines.Get(), nil, tr, font.Get())
	})
	hasHorizontalOverflow := func() bool {
		return !session.softWrap.Get() && contentWidth.Get() > viewportWidth.Get()+1
	}
	cx.Effect(func() {
		session.output.Get()
		session.softWrap.Get()
		font.Get()
		if session.follow.Get() && !draggingScroll {
			cx.Post(func() {
				if !draggingScroll && session.follow.GetUntracked() {
					scroll.ScrollToEnd(false)
				}
			})
		}
	})
	var hadOverflow bool
	cx.Effect(func() {
		softWrap := session.softWrap.Get()
		cw := contentWidth.Get()
		vw := viewportWidth.Get()
		empty := len(lines.Get()) == 0
		maxX := max(core.Points(0), cw-vw)
		switch {
		case softWrap || empty || !hasHorizontalOverflow():
			needReset := hOffset != 0 || hadOverflow || softWrap
			hOffset = 0
			if needReset {
				cx.Post(func() { hscroll.ScrollTo(core.Point{X: 0}, false) })
			}
		case hOffset > maxX:
			hOffset = maxX
			target := maxX
			cx.Post(func() { hscroll.ScrollTo(core.Point{X: target}, false) })
		}
		hadOverflow = !softWrap && !empty && hasHorizontalOverflow()
	})
	list := core.List{
		TestID:        "build-output.list",
		Ref:           scroll,
		HideIndicator: true,
		Style:         core.Style{Height: core.Pct(100), MinWidth: core.Pct(100), FlexShrink: core.NoShrink},
		StyleFunc: func() core.Style {
			return consoleListLayoutStyle(viewportWidth, contentWidth, session.softWrap.Get)
		},
		EstimatedSize: font.GetUntracked().RowHeight,
		Count:         func() int { return len(lines.Get()) },
		Key:           func(index int) any { return index },
		OnScrollDragStart: func(core.ScrollEvent) {
			draggingScroll = true
			pendingDragEndFollow = false
			session.follow.Set(false)
		},
		OnScrollDragEnd: func(event core.ScrollEvent) {
			draggingScroll = false
			if event.Stale {
				pendingDragEndFollow = true
				return
			}
			pendingDragEndFollow = false
			scrollOffset = event.Offset.Y
			session.follow.Set(event.Offset.Y >= event.ContentSize.Height-event.Size.Height-2)
		},
		OnScroll: func(event core.ScrollEvent) {
			if event.Stale || (scrollOffset == event.Offset.Y && !pendingDragEndFollow) {
				return
			}
			scrollOffset = event.Offset.Y
			if !draggingScroll {
				pendingDragEndFollow = false
				session.follow.Set(event.Offset.Y >= event.ContentSize.Height-event.Size.Height-2)
			}
		},
		Row: func(rowScope *core.Scope, info core.ListRow) core.Node {
			return core.Text{
				TestIDFunc: func() string {
					n := info.Index()
					if n <= 0 {
						return "build-output.text"
					}
					return "build-output.text." + strconv.Itoa(n)
				},
				Selectable: core.SelectableOn,
				SpansFunc: func() []core.Span {
					current := lines.Get()
					idx := info.Index()
					if idx < 0 || idx >= len(current) {
						return nil
					}
					return w.consoleLineSpans(cx, current[idx], nil, -1, session.preferences.Get().LogColors, nil)
				},
				Style: core.Style{Padding: core.Edges{Left: 12, Right: 12}},
				StyleFunc: func() core.Style {
					f := font.Get()
					style := f.textStyle()
					style.MinHeight = core.Pt(f.RowHeight)
					if session.softWrap.Get() {
						style.WhiteSpace = core.WhiteSpaceNormal
						style.Width = core.Pct(100)
						return style
					}
					style.WhiteSpace = core.WhiteSpaceNoWrap
					style.FlexShrink = core.NoShrink
					return style
				},
			}
		},
	}
	return core.View{
		TestID:    "build-output",
		Role:      core.RoleRegion,
		LabelFunc: tr.BuildMenu,
		Style:     fill,
		Children: []core.Node{
			core.Scroll{
				TestID:     "build-output.hscroll",
				Ref:        hscroll,
				Horizontal: true,
				Style:      fill,
				OnLayout: func(bounds core.Bounds) {
					if bounds.Size.Width != viewportWidth.GetUntracked() {
						viewportWidth.Set(bounds.Size.Width)
					}
				},
				OnScroll: func(event core.ScrollEvent) {
					if !event.Stale {
						hOffset = event.Offset.X
					}
				},
				Children: []core.Node{list},
			},
			w.consoleVerticalScrollbar(cx, "build-output.vbar", scroll, hasHorizontalOverflow),
		},
	}
}
