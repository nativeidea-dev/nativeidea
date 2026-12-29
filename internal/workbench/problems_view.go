package workbench

import (
	"path/filepath"
	"strconv"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"github.com/nativeidea-dev/nativeidea/internal/docking"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type problemsOptions struct {
	BySeverity, ByName, Preview, Autoscroll bool
	PreviewSplit                            [2]float32
}

func (w *workbench) goProblemsView(cx *core.Scope, tree *projectTree) core.Node {
	tr, pane := locales.For(cx), tree.problems
	activeBuf := w.activeBufferFor(cx, tree)
	currentPath := core.NewMemo(cx, func() string {
		if b := activeBuf.Get(); b != nil && b.disk != nil {
			return b.path.Get()
		}
		return ""
	})
	type problemsSnapshot struct {
		rev   uint64
		files map[string][]editor.Diagnostic
	}
	var lastProblems problemsSnapshot
	treeProblems := core.NewMemoFunc(cx, func() problemsSnapshot {
		if w.project.Get() == tree {
			lastProblems = problemsSnapshot{rev: lastProblems.rev + 1, files: w.problemFiles.Get()}
		}
		return lastProblems
	}, func(a, b problemsSnapshot) bool {
		return a.rev == b.rev
	})
	fileCount := core.NewMemo(cx, func() int {
		count := 0
		for _, item := range treeProblems.Get().files[currentPath.Get()] {
			if item.Severity <= editor.SeverityWarning {
				count++
			}
		}
		return count
	})
	collator := core.NewMemo(cx, func() *collate.Collator {
		return collate.New(language.Make(cx.Env().Locale()), collate.Loose, collate.Numeric)
	})
	ordering := core.NewMemo(cx, func() [2]bool {
		options := w.problemsOptions.Get()
		return [2]bool{options.BySeverity, options.ByName}
	})
	results := core.NewMemo(cx, func() *problemResults {
		order := ordering.Get()
		if pane.tsTab.Get() {
			return makeProblemResults(pane.tsWatch.diagnostics.Get(), "", true, pane.filter.Get(),
				order[0], order[1], collator.Get().CompareString)
		}
		return makeProblemResults(treeProblems.Get().files, currentPath.Get(), pane.wholeProject.Get(), pane.filter.Get(),
			order[0], order[1], collator.Get().CompareString)
	})
	selection := core.NewSignal(cx, "")
	selected := func() goProblem { return results.Get().targets[selection.Get()] }
	selectScope := func(project bool) {
		if pane.tsTab.Get() || pane.wholeProject.Get() != project {
			selection.Set("")
			pane.tsTab.Set(false)
			pane.wholeProject.Set(project)
		}
		w.focusDock(tree, problemsPaneID, pane.ref.Focus)
	}
	selectTypeScript := func() {
		if !pane.tsTab.Get() {
			selection.Set("")
			pane.tsTab.Set(true)
		}
		if !pane.tsWatch.running.Get() && tree.trusted.Get() && w.tsWatchEnabledForProject(tree) {
			w.startTypeScriptWatch(tree)
		}
		w.focusDock(tree, problemsPaneID, pane.ref.Focus)
	}
	open := func(target goProblem, focus bool, ready func(*buffer)) {
		if target.path != "" {
			w.openEditor(tree.root, target.path, editorOpening{
				position: &target.Range.Start, preview: !focus, keepFocus: !focus, onReady: ready,
			})
		}
	}
	selectRow := func(id string, scroll bool) {
		if selection.Get() == id {
			return
		}
		selection.Set(id)
		if scroll && w.problemsOptions.Get().Autoscroll && !results.Get().isFile(id) {
			open(selected(), false, nil)
		}
	}
	step := func(delta int) {
		result := results.Get()
		i := result.occurrence(selection.Get(), delta)
		if i < 0 {
			return
		}
		id := result.order[i]
		selection.Set(id)
		pane.ref.RevealItem(id)
		w.focusDock(tree, problemsPaneID, pane.ref.Focus)
		open(selected(), false, func(*buffer) {
			if w.project.Get() == tree && selection.Get() == id {
				w.showStatusMessage(tr.ProblemsOccurrence(strconv.Itoa(i+1), strconv.Itoa(len(result.order))))
			}
		})
	}

	quickFix := func(p goProblem) {
		open(p, true, func(b *buffer) {
			if _, spelling := w.spellingAtCaret(b); spelling || goFile(b.path.Get()) && tree.trusted.Get() {
				w.goIntentions()
			} else {
				w.showStatusMessage(tr.NoContextActions())
			}
		})
	}
	copyDescription := func(p goProblem) {
		if p.path == "" {
			return
		}
		text := p.Message
		if source := problemSource(p.Diagnostic); source != "" {
			text += " (" + source + ")"
		}
		cx.SetClipboard(text)
	}
	cx.Effect(func() {
		if w.pane.Get() != problemsPaneID || !tree.docks.visible(problemsPaneID) || w.openDialog.Get() != "" {
			return
		}
		keys := core.KeyOptions{When: core.KeyNotEditing}
		cx.OnKeyWith("mod+alt+up", core.KeyOptions{When: core.KeyAlways}, func() { step(-1) })
		cx.OnKeyWith("mod+alt+down", core.KeyOptions{When: core.KeyAlways}, func() { step(1) })
		cx.OnKeyWith("f4", keys, func() { open(selected(), true, nil) })
		cx.OnKeyWith("alt+enter", keys, func() { quickFix(selected()) })
		cx.OnKeyWith("mod+c", keys, func() {
			if !results.Get().isFile(selection.Get()) {
				copyDescription(selected())
			}
		})
	})

	emptyLabel := func() string {
		if pane.tsTab.Get() {
			if !tree.trusted.Get() {
				return tr.ProblemsTypeScriptRestricted()
			}
			if pane.tsWatch.compiling.Get() {
				return tr.ProblemsTypeScriptCompiling()
			}
			if status := pane.tsWatch.status.Get(); status != "" && !pane.tsWatch.running.Get() {
				return status
			}
			return tr.ProblemsTypeScriptNoErrors()
		}
		if pane.wholeProject.Get() {
			return tr.NoProblems()
		}
		if currentPath.Get() == "" {
			return tr.ProblemsNoFileOpen()
		}
		return tr.ProblemsCleanFile()
	}
	showContext := func(id string, at core.Point) {
		selectRow(id, false)
		pane.ref.Focus()
		w.showProblemRowMenu(cx, at, pane.ref.Focus, results.Get().isFile(id),
			func() { quickFix(results.Get().targets[id]) },
			func() { open(results.Get().targets[id], true, nil) },
			func() { copyDescription(results.Get().targets[id]) })
	}
	contents := w.problemTree(cx, results.Get, selection.Get, selectRow,
		func(id string) { open(results.Get().targets[id], true, nil) }, showContext, emptyLabel, &pane.ref)
	side := core.NewMemo(cx, func() bool {
		return tree.docks.layout.Get().Slot(problemsPaneID, docking.BottomLeft).Side() != docking.Bottom
	})
	hovered, optionsOpen := core.NewSignal(cx, false), core.NewSignal(cx, false)
	return core.View{TestID: "problems-tool-window", Role: core.RoleRegion, LabelFunc: tr.Problems,
		OnMouseEnter: func(core.MouseEvent) { hovered.Set(true) },
		OnMouseLeave: func(core.MouseEvent) { hovered.Set(false) },
		Style:        fill.Merge(core.Style{Overflow: core.Hidden}),
		StyleFunc: func() core.Style {
			return core.Style{Background: w.toolWindowSurface(cx), CornerRadius: w.metrics().radius}
		},
		Children: []core.Node{
			w.problemsHeader(cx, tree, currentPath.Get, fileCount.Get, selectScope, selectTypeScript, hovered.Get, optionsOpen),
			core.Dynamic(func(cx *core.Scope) core.Node {
				sideDocked := side.Get()
				return w.problemsBody(cx, sideDocked, w.problemsToolbar(cx, tree, pane, sideDocked, step),
					contents, selected)
			}),
		},
	}
}

func (w *workbench) problemsHeader(cx *core.Scope, tree *projectTree, path func() string, fileCount func() int,
	selectScope func(bool), selectTypeScript func(), hovered func() bool, optionsOpen *core.Signal[bool]) core.Node {
	tr := locales.For(cx)
	pane := tree.problems
	var tabScroll core.Ref
	tabsWidth, available := core.NewSignal(cx, core.Points(0)), core.NewSignal(cx, core.Points(0))
	title := base.Button{TestID: "problems.view-options", LabelFunc: tr.Problems,
		Style:     row.Merge(core.Style{Height: core.Pt(24), Gap: 4, FlexShrink: core.NoShrink, CornerRadius: 4, Padding: core.Symmetric(0, 5)}),
		StyleFunc: func() core.Style { return hoverStyle(cx).Merge(core.Style{Color: role(cx, "strong")()}) },
		Children: []core.Node{
			core.Text{ContentFunc: tr.Problems, Style: core.Style{FontWeight: ui.Semibold}},
			icons.View(icons.ChevronDown, 12, role(cx, "textMuted")),
		},
	}
	tabButton := func(id string, label func() string, selected func() bool, showFile bool, count func() int, onSelect func()) core.Node {
		return base.Tab{TestID: id, LabelFunc: label, Selected: selected, OnPress: func(core.PressEvent) { onSelect() },
			Style: row.Merge(core.Style{Height: core.Pt(22), Gap: 6, Padding: core.Symmetric(0, 9), BorderWidth: 1, CornerRadius: 6, FlexShrink: core.NoShrink}),
			StyleFunc: func() core.Style {
				s := hoverStyle(cx)
				s.Color, s.BorderColor = role(cx, "strong")(), core.Transparent
				if selected() {
					s.Background, s.BorderColor = role(cx, "inactiveTabFill")(), role(cx, "inactiveTabEdge")()
					if w.pane.Get() == problemsPaneID {
						s.Background, s.BorderColor = role(cx, "tabFill")(), role(cx, "tabEdge")()
					}
					s.Hover = &core.Style{Background: s.Background}
				}
				return s
			}, Children: []core.Node{
				core.Text{ContentFunc: label},
				core.Show{When: func() bool { return showFile && path() != "" }, Then: func(cx *core.Scope) core.Node {
					return core.Text{TestID: "problems.filename", ContentFunc: func() string { return filepath.Base(path()) },
						MaxLines: 1, Style: core.Style{MaxWidth: core.Pt(188), Margin: core.Edges{Left: 4}, Color: core.ColorTextMuted},
					}
				}},
				core.Show{When: func() bool { return count() > 0 },
					Then: func(cx *core.Scope) core.Node {
						return core.Text{TestID: id + ".count", ContentFunc: func() string {
							return strconv.Itoa(count())
						}, Style: core.Style{Color: core.ColorTextMuted}}
					}},
			}}
	}
	tsErrorTotal := func() int {
		if pane.tsWatch == nil {
			return 0
		}
		total := 0
		for _, list := range pane.tsWatch.diagnostics.Get() {
			total += len(list)
		}
		return total
	}
	overflow := func() bool { return available.Get() > 0 && tabsWidth.Get() > available.Get()+1 }
	cx.Effect(func() {
		project := pane.wholeProject.Get()
		tsActive := pane.tsTab.Get()
		if overflow() {
			cx.Post(func() {
				if project || tsActive {
					tabScroll.ScrollToEnd(false)
				} else {
					tabScroll.ScrollTo(core.Point{}, false)
				}
			})
		}
	})
	options := iconButton(cx, "problems.window-options", tr.ToolWindowOptions, icons.MoreVertical, 20, nil)
	hide := iconButton(cx, "problems.hide", tr.HideToolWindowButton, icons.Hide, 20, func() { w.hideDock(tree, problemsPaneID) })
	return core.View{TestID: "problems.header",
		Style: row.Merge(core.Style{Gap: 4, FlexShrink: core.NoShrink, Padding: core.Symmetric(0, 8), Borders: core.Edges{Bottom: 1}}),
		StyleFunc: func() core.Style {
			return w.textStyle(bodySize).Merge(core.Style{Height: core.Pt(w.metrics().header), BorderColor: role(cx, "line")()})
		},
		Children: []core.Node{
			contextMenuButton(title, func() []contextMenuItem { return w.problemsMenuItems(tr) }, core.AlignStart, nil),
			core.View{
				Style:    row.Merge(core.Style{MinWidth: core.Pt(0), Margin: core.Edges{Left: 6}, FlexShrink: core.Shrink(1)}),
				OnLayout: func(bounds core.Bounds) { available.Set(bounds.Size.Width) },
				Children: []core.Node{
					core.Scroll{Ref: &tabScroll, Horizontal: true, HideIndicator: true,
						Style: core.Style{Height: core.Pt(28), MinWidth: core.Pt(0), FlexShrink: core.Shrink(1)},
						Children: []core.Node{base.Tabs{TestID: "problems.tabs", LabelFunc: tr.ProblemsScope,
							Style:    row.Merge(core.Style{Gap: 2, Height: core.Pt(28)}),
							OnLayout: func(bounds core.Bounds) { tabsWidth.Set(bounds.Size.Width) },
							Children: []core.Node{
								tabButton("problems.file", tr.ProblemsFile, func() bool { return !pane.tsTab.Get() && !pane.wholeProject.Get() }, true, fileCount, func() { selectScope(false) }),
								tabButton("problems.project", tr.ProjectErrors, func() bool { return !pane.tsTab.Get() && pane.wholeProject.Get() }, false, w.problemErrorCount.Get, func() { selectScope(true) }),
								tabButton("problems.typescript", tr.ProblemsTypeScript, pane.tsTab.Get, false, tsErrorTotal, selectTypeScript),
							},
						}},
					},
					core.Show{When: overflow, Then: func(cx *core.Scope) core.Node {
						more := iconButton(cx, "problems.hidden-tabs", tr.ProblemsHiddenTabs, icons.ChevronDown, 20, nil)
						more.Style = more.Style.Merge(core.Style{FlexShrink: core.NoShrink, Margin: core.Symmetric(0, 4)})
						more.Children = []core.Node{icons.View(icons.ChevronDown, 10, nil)}
						return contextMenuButton(more, func() []contextMenuItem {
							project := pane.wholeProject.Get()
							tsActive := pane.tsTab.Get()
							return []contextMenuItem{
								{label: tr.ProblemsFile(), checked: !tsActive && !project, checkable: !tsActive && !project, run: func() { selectScope(false) }},
								{label: tr.ProjectErrors(), checked: !tsActive && project, checkable: !tsActive && project, run: func() { selectScope(true) }},
								{label: tr.ProblemsTypeScript(), checked: tsActive, checkable: tsActive, run: selectTypeScript},
							}
						}, core.AlignEnd, nil)
					}},
				},
			},
			core.View{Style: fill, OnPress: func(e core.PressEvent) {
				if e.Clicks == 2 {
					w.toggleDockMaximize(tree, problemsPaneID)
				}
			}, OnMouseDown: w.withMouseKeymap(nil), OnAuxClick: func(e core.AuxClickEvent) {
				if e.Button == core.MouseButtonMiddle {
					e.StopPropagation()
					w.hideDock(tree, problemsPaneID)
				}
			}},
			core.View{Style: row.Merge(core.Style{FlexShrink: core.NoShrink, Gap: 2}), StyleFunc: func() core.Style {
				if hovered() || w.pane.Get() == problemsPaneID || optionsOpen.Get() {
					return core.Style{}
				}
				return core.Style{Opacity: core.Alpha(0)}
			}, Children: []core.Node{
				contextMenuButton(options, func() []contextMenuItem {
					items := append(w.problemsMenuItems(tr), contextMenuItem{})
					return append(items, popupMenuItems(w.dockWindowMenuItems(tree, problemsPaneID, tr))...)
				}, core.AlignEnd, optionsOpen.Set),
				hide,
			}},
		},
	}
}

func (w *workbench) problemsMenuItems(tr locales.Messages) []contextMenuItem {
	toggle := func(label string, field func(*problemsOptions) *bool) contextMenuItem {
		p := w.problemsOptions.Get()
		return contextMenuItem{label: label, checkable: true, checked: *field(&p), run: func() {
			w.storeSetting(w.problemsOptions.Update(func(next problemsOptions) problemsOptions {
				value := field(&next)
				*value = !*value
				return next
			}))
		}}
	}
	return []contextMenuItem{
		{label: tr.ProblemsSortBy(), header: true},
		toggle(tr.ProblemsSeverity(), func(p *problemsOptions) *bool { return &p.BySeverity }),
		toggle(tr.ProblemsName(), func(p *problemsOptions) *bool { return &p.ByName }),
		{},
		toggle(tr.TodoShowPreview(), func(p *problemsOptions) *bool { return &p.Preview }),
		toggle(tr.ProblemsAutoscroll(), func(p *problemsOptions) *bool { return &p.Autoscroll }),
	}
}

func (w *workbench) problemsToolbar(cx *core.Scope, tree *projectTree, pane *goProblems, side bool, step func(int)) core.Node {
	tr := locales.For(cx)
	toolbarStyle := core.Style{Padding: core.All(4), Gap: 4, FlexShrink: core.NoShrink, Borders: core.Edges{Right: 1}}
	if side {
		toolbarStyle = row.Merge(core.Style{Padding: core.All(4), Gap: 4, FlexShrink: core.NoShrink, Wrap: core.Wrap, Borders: core.Edges{Bottom: 1}})
	}
	arrow := func(id string, label func() string, icon glyph, delta int) core.Node {
		b := iconButton(cx, id, label, icon, 20, func() { step(delta) })
		b.Style = b.Style.Merge(core.Style{CornerRadius: 4})
		b.StyleFunc = func() core.Style { return hoverStyle(cx).Merge(core.Style{Color: role(cx, "icon")()}) }
		return b
	}
	children := []core.Node{
		arrow("problems.previous", tr.FindPreviousOccurrence, icons.Up, -1),
		arrow("problems.next", tr.FindNextOccurrence, icons.Down, 1),
	}
	for i, label := range []func() string{tr.ShowErrors, tr.ShowWarnings, tr.ShowHints} {
		id := [3]string{"problems.errors", "problems.warnings", "problems.infos"}[i]
		b := iconButton(cx, id, label, problemIcon(editor.Severity(i)), 20, func() {
			pane.filter.Update(func(v [3]bool) [3]bool { v[i] = !v[i]; return v })
		})
		b.Style = b.Style.Merge(core.Style{CornerRadius: 4})
		b.Selected = func() bool { return pane.filter.Get()[i] }
		b.StyleFunc = func() core.Style {
			style := hoverStyle(cx)
			if b.Selected() {
				style.Background = role(cx, "toolbarSelected")()
				style.Hover = &core.Style{Background: role(cx, "toolbarSelectedHover")()}
			}
			return style
		}
		children = append(children, b)
	}
	children = append(children, core.Show{When: pane.tsTab.Get, Then: func(cx *core.Scope) core.Node {
		restart := iconButton(cx, "problems.typescript.restart", tr.ProblemsTypeScriptRestart, icons.Refresh, 20, func() {
			w.startTypeScriptWatch(tree)
		})
		restart.Style = restart.Style.Merge(core.Style{CornerRadius: 4})
		restart.Disabled = func() bool { return !tree.trusted.Get() }
		stop := iconButton(cx, "problems.typescript.stop", tr.ProblemsTypeScriptStop, icons.Stop, 20, func() {
			w.stopTypeScriptWatch(tree)
		})
		stop.Style = stop.Style.Merge(core.Style{CornerRadius: 4})
		stop.Disabled = func() bool { return !pane.tsWatch.running.Get() }
		return core.Group{restart, stop}
	}})
	return core.View{TestID: "problems.toolbar", Role: core.RoleToolbar, LabelFunc: tr.ProblemsActions,
		Style: toolbarStyle, StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} }, Children: children}
}
