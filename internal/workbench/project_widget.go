package workbench

import (
	"path/filepath"
	"slices"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type projectPickerAction struct {
	id    string
	label func() string
	icon  glyph
}

type projectPickerRow struct {
	recentProjectRow
	action projectPickerAction
	window *workbench
	tab    *projectTab
}

func (r projectPickerRow) key() string {
	if r.action.label != nil {
		return "action:" + r.action.id
	}
	return r.recentProjectRow.key()
}

func (w *workbench) projectWidget(cx *core.Scope, tree *projectTree) core.Node {
	ref := new(core.Ref)
	open := core.NewSignal(cx, false)
	name, path := filepath.Base(tree.root.Path), tree.root.Path
	cx.Effect(func() {
		if w.openDialog.Get() != "" {
			open.Set(false)
		}
	})
	return core.Group{
		core.View{Ref: ref, TestID: "project.menu", Role: core.RoleButton, Label: name,
			Expanded: open.Get, ShowsExpanded: true, Tooltip: core.Text{Content: path},
			Desktop: core.DesktopViewProps{WindowDrag: core.WindowDragOff},
			Style:   row.Merge(core.Style{Gap: 6, CornerRadius: 6, Padding: core.Symmetric(0, 8), Height: core.Pt(30), MaxWidth: core.Pct(65), FlexShrink: core.Shrink(1)}),
			StyleFunc: func() core.Style {
				style := hoverStyle(cx)
				if cx.Env().Window().Width <= 560 {
					style.Padding, style.Gap = core.Symmetric(0, 4), 2
				}
				if open.Get() {
					style.Background = cx.Palette().SurfaceHover
				}
				return style
			},
			OnPress: func(core.PressEvent) {
				if open.Get() {
					open.Set(false)
					ref.Focus()
				} else {
					open.Set(true)
				}
			},
			Children: []core.Node{w.projectAvatar(cx, path, name, 20, nil),
				core.Text{TestID: "project-name", Content: name, MaxLines: 1, Style: core.Style{FlexShrink: core.Shrink(1)},
					StyleFunc: ui.Colored(role(cx, "strong"))},
				core.Show{When: func() bool { return cx.Env().Window().Width > 480 }, Then: func(cx *core.Scope) core.Node {
					return icons.View(icons.ChevronDown, 12, role(cx, "textMuted"))
				}}}},
		core.Show{When: open.Get, Then: func(cx *core.Scope) core.Node {
			close := func(focus bool) {
				open.Set(false)
				if focus {
					ref.Focus()
				}
			}
			return w.projectPicker(cx, ref, close)
		}},
	}
}

func (w *workbench) projectPickerRows(tr locales.Messages, query string) []projectPickerRow {
	var rows []projectPickerRow
	if query == "" {
		for _, action := range []projectPickerAction{
			{newProjectID, tr.NewProject, icons.Plus},
			{"project.openFolder", tr.ToolbarOpenProject, icons.OpenFolder},
			{cloneProjectID, tr.CloneRepository, icons.Branch},
			{"remote.connect", tr.ToolbarRemoteDevelopment, icons.Remote},
		} {
			rows = append(rows, projectPickerRow{action: action})
		}
	}
	var openPaths []string
	windows := make(map[string]*workbench)
	tabsByPath := make(map[string]*projectTab)
	for _, window := range *w.workbenches {
		if projectTabs := window.projectTabs.Get(); len(projectTabs) > 0 {
			for _, tab := range projectTabs {
				if tab.tree != nil && windows[tab.tree.root.Path] == nil {
					openPaths = append(openPaths, tab.tree.root.Path)
					windows[tab.tree.root.Path] = window
					tabsByPath[tab.tree.root.Path] = tab
				}
			}
		} else if tree := window.project.Get(); tree != nil && windows[tree.root.Path] == nil {
			openPaths = append(openPaths, tree.root.Path)
			windows[tree.root.Path] = window
		}
	}
	for _, project := range recentProjectRows(openPaths, nil, nil, query) {
		rows = append(rows, projectPickerRow{recentProjectRow: project, window: windows[project.path], tab: tabsByPath[project.path]})
	}
	paths := slices.DeleteFunc(slices.Clone(w.recent.Get()), func(path string) bool { return windows[path] != nil })
	groups := slices.Clone(w.recentGroups.Get())
	for i := range groups {
		groups[i].Expanded = true
	}
	for _, project := range recentProjectRows(paths, groups, nil, query) {
		if project.path != "" {
			rows = append(rows, projectPickerRow{recentProjectRow: project})
		}
	}
	return rows
}

func (w *workbench) projectPicker(cx *core.Scope, anchor *core.Ref, close func(bool)) core.Node {
	tr := locales.For(cx)
	query, composing := core.NewSignal(cx, ""), core.NewSignal(cx, false)
	active := core.NewSignal(cx, 0)
	search := new(core.Ref)
	searchFocused := core.NewSignal(cx, false)
	details := w.recentDetails(cx)
	contextMenu := core.NewSignal[*recentMenuRequest](cx, nil)
	rows := core.NewMemoFunc(cx, func() []projectPickerRow { return w.projectPickerRows(tr, query.Get()) }, nil)
	activate := func(i int, newWindow bool) {
		items := rows.Get()
		if composing.Get() || i >= len(items) {
			return
		}
		item := items[i]
		switch {
		case item.action.label != nil:
			close(true)
			w.runAction(item.action.id)
		case item.window != nil:
			close(true)
			if item.tab != nil && item.window.project.Get() != item.tab.tree {
				item.window.switchProjectTab(item.tab)
			}
			item.window.cx.CurrentWindow().Focus()
		default:
			close(true)
			w.openRecentProject(item.path, newWindow)
		}
	}
	navigated := core.NewSignal(cx, false)
	scrollRef := new(core.Ref)
	contentRef := new(core.Ref)
	var lastScrollOffset core.Point
	var openedScrollPos core.Point
	var hasOpenedScrollPos bool
	dismissContextMenu := func() {
		hasOpenedScrollPos = false
		if contextMenu.GetUntracked() != nil {
			contextMenu.Set(nil)
		}
	}
	cx.Effect(func() {
		if composing.Get() || contextMenu.Get() != nil {
			return
		}
		cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, func() { core.TriggerBack(cx) })
		if !searchFocused.Get() {
			return
		}
		bindings := core.KeyOptions{When: core.KeyAlways, Repeat: true}
		for key, delta := range map[string]int{"up": -1, "down": 1} {
			cx.OnKeyWith(key, bindings, func() {
				if n := len(rows.Get()); n != 0 {
					navigated.Set(true)
					active.Set((min(active.Get(), n-1) + delta + n) % n)
				}
			})
		}
		cx.OnKeyWith("home", bindings, func() {
			navigated.Set(true)
			active.Set(0)
		})
		cx.OnKeyWith("end", bindings, func() {
			navigated.Set(true)
			active.Set(max(0, len(rows.Get())-1))
		})
		cx.OnKeyWith("enter", core.KeyOptions{When: core.KeyAlways}, func() { activate(active.Get(), false) })
		cx.OnKeyWith("shift+enter", core.KeyOptions{When: core.KeyAlways}, func() { activate(active.Get(), true) })
	})
	changeQuery := func(text string) {
		dismissContextMenu()
		navigated.Set(false)
		query.Set(text)
		active.Set(0)
	}
	cx.Effect(func() {
		_ = cx.Env().Window()
		_ = rows.Get()
		dismissContextMenu()
	})
	searchVisible := func() bool { return query.Get() != "" || composing.Get() }
	return core.Overlay{TestID: "project-picker", Role: core.RoleDialog, LabelFunc: tr.ToolbarProjects,
		Anchor: anchor, Placement: core.PlaceBottom, Align: core.AlignStart, Offset: 4, Margin: 6, HoldToRoom: true,
		OnCancel: func() {
			if composing.Get() {
				return
			}
			if query.Get() != "" {
				changeQuery("")
				return
			}
			close(true)
		},
		OnPressOutside: func(core.Point) { close(false) },
		StyleFunc: func() core.Style {
			width := max(0, cx.Env().Window().Width-24)
			return welcomeMenuSurface(cx).Merge(core.Style{MinWidth: core.Pt(min(320, width)), MaxWidth: core.Pt(min(640, width)),
				Padding: core.Symmetric(6, 0)})
		},
		Children: []core.Node{
			core.View{StyleFunc: func() core.Style {
				if searchVisible() {
					return core.Style{Margin: core.Edges{Left: 6, Right: 6, Bottom: 4}, CornerRadius: 5,
						BorderWidth: 1, BorderColor: cx.Palette().Accent, Background: cx.Palette().Colors["field"]}
				}
				return core.Style{Position: core.Absolute, Width: core.Pt(1), Height: core.Pt(1), Overflow: core.Hidden, PointerEvents: core.PointerEventsNone}
			}, Children: []core.Node{
				core.Input{Ref: search, TestID: "project-picker.search", Role: core.RoleSearchField, LabelFunc: tr.SearchProjects,
					Value: query.Get, OnChange: changeQuery, NoAutoCorrect: true, AutoFocus: true, SubmitBehavior: core.SubmitBehaviorSubmit,
					OnFocus: func() { searchFocused.Set(true) }, OnBlur: func() { searchFocused.Set(false) },
					OnCompositionChange: func(event core.Composition) { composing.Set(event.Composing) },
					OnSubmit:            func(string) { activate(active.Get(), false) },
					Style:               core.Style{Height: core.Pt(24), Padding: core.Edges{Left: 26, Right: 8}},
					StyleFunc: func() core.Style {
						return w.interfaceStyle(bodySize).Merge(core.Style{Color: role(cx, "strong")(), CaretColor: cx.Palette().Accent})
					}},
				core.Show{When: searchVisible, Then: func(cx *core.Scope) core.Node {
					return core.View{Style: core.Style{Position: core.Absolute, Left: core.Pt(8), Top: core.Pt(5), PointerEvents: core.PointerEventsNone},
						Children: []core.Node{icons.View(icons.Search, 14, role(cx, "textMuted"))}}
				}},
			}},
			core.Scroll{
				Ref: scrollRef, Role: core.RoleListbox, LabelFunc: tr.ToolbarProjects, Style: core.Style{MinHeight: core.Pt(0), FlexShrink: core.Shrink(1)},
				OnScrollDragStart: func(core.ScrollEvent) { dismissContextMenu() },
				OnMomentumStart:   func(core.ScrollEvent) { dismissContextMenu() },
				OnScroll: func(e core.ScrollEvent) {
					if shouldDismissOnScroll(e, &lastScrollOffset, contextMenu.GetUntracked() != nil, contentRef, scrollRef, openedScrollPos, hasOpenedScrollPos) {
						dismissContextMenu()
					}
				},
				Children: []core.Node{core.View{Ref: contentRef, Children: []core.Node{
					core.Each(rows.Get, projectPickerRow.key, func(cx *core.Scope, item func() projectPickerRow, index func() int) core.Node {
						ref := new(core.Ref)
						selected := func() bool { return active.Get() == index() }
						cx.Effect(func() {
							if selected() && navigated.Get() {
								cx.Post(func() { ref.Reveal(core.RevealOptions{Vertical: core.ScrollAlignNearest}) })
							}
						})
						rowView := core.View{Ref: ref, Role: core.RoleOption, LabelFunc: func() string {
							if item().action.label != nil {
								return item().action.label()
							}
							return item().name
						}, Selected: selected, Style: welcomeMenuRow.Merge(core.Style{Padding: core.Symmetric(0, 8), Gap: 8}),
							StyleFunc: func() core.Style {
								style := core.Style{}
								if selected() {
									style.Background = cx.Palette().Selection
								}
								return style
							},
							OnMouseEnter: func(core.MouseEvent) {
								navigated.Set(false)
								active.Set(index())
							},
							OnPress: func(e core.PressEvent) {
								activate(index(), e.Modifiers.Shift || e.Modifiers.Control || e.Modifiers.Platform)
							},
						}
						if action := item().action; action.label != nil {
							rowView.TestID = "project-picker." + action.id
							var shade = role(cx, "strong")
							rowView.Children = []core.Node{icons.View(action.icon, 16, role(cx, "icon")),
								core.Text{ContentFunc: action.label, MaxLines: 1, StyleFunc: ui.Colored(shade)}}
							return rowView
						}
						rowView.TestID = "project-picker.project"
						rowView.Style.Height = core.Length{}
						rowView.Style = rowView.Style.Merge(core.Style{Padding: core.Symmetric(6, 8), AlignItems: core.AlignStart})
						info := func() workspace.RecentProjectDetails { return details.Get()[item().path] }
						rowView.OnContextMenu = func(event core.ContextMenuEvent) {
							navigated.Set(false)
							active.Set(index())
							project := item()
							var entries []contextMenuItem
							if project.window == nil {
								entries = w.recentRowMenu(tr, project.recentProjectRow, info(), anchor)
							} else {
								for _, action := range w.projectAppearanceMenu(project.path) {
									entries = append(entries, contextMenuItem{label: action.Label, run: action.OnSelect})
								}
							}
							openedScrollPos, hasOpenedScrollPos = refRelativeOrigin(contentRef, scrollRef)
							contextMenu.Set(&recentMenuRequest{at: event.PagePosition, label: tr.WelcomeProjectActions(), items: entries})
						}
						rowView.Children = w.projectPickerProject(cx, item, info)
						return core.Group{core.Dynamic(func(cx *core.Scope) core.Node {
							return projectPickerHeading(cx, item(), rows.Get(), index())
						}), rowView}
					}),
					core.Show{When: func() bool { return len(rows.Get()) == 0 }, Then: func(cx *core.Scope) core.Node {
						return core.Text{ContentFunc: tr.NoMatchingProjects, Style: core.Style{Padding: core.Symmetric(6, 16)},
							StyleFunc: ui.Colored(role(cx, "faint"))}
					}},
				}}}},
			core.Dynamic(func(cx *core.Scope) core.Node {
				request := contextMenu.Get()
				if request == nil {
					return nil
				}
				dismiss := func(run func()) {
					contextMenu.Set(nil)
					if run == nil {
						search.Focus()
						return
					}
					close(true)
					w.cx.Post(run)
				}
				return contextMenuPopup(cx, core.Overlay{TestID: "project-picker.actions", Label: request.label,
					AnchorBounds: func() core.Bounds { return core.Bounds{Origin: request.at} },
					Placement:    core.PlaceBottom, Align: core.AlignStart, Margin: 6,
					OnCancel: func() { dismiss(nil) }, OnPressOutside: func(core.Point) { dismiss(nil) },
				}, request.items, dismiss, nil)
			}),
		},
	}
}

func projectPickerHeading(cx *core.Scope, item projectPickerRow, items []projectPickerRow, index int) core.Node {
	tr := locales.For(cx)
	var previous projectPickerRow
	if index > 0 && index <= len(items) {
		previous = items[index-1]
	}
	var heading []core.Node
	if previous.path == "" || (previous.window != nil) != (item.window != nil) {
		label := tr.RecentProjects
		if item.window != nil {
			label = tr.ToolbarOpenProjects
		}
		var gap core.Points = 4
		if index > 0 {
			gap = 14
		}
		heading = append(heading, core.Text{ContentFunc: label, Role: core.RoleHeader,
			Style:     core.Style{FontSize: labelSize, FontWeight: ui.Semibold, Padding: core.Edges{Top: gap, Bottom: 2, Left: 16}},
			StyleFunc: ui.Colored(role(cx, "textMuted"))})
	}
	if item.group != previous.group {
		if item.group == "" && previous.group != "" {
			heading = append(heading, welcomeMenuSeparator(cx))
		} else if item.group != "" {
			heading = append(heading, core.View{Style: row.Merge(core.Style{Gap: 6, Padding: core.Edges{Top: 6, Bottom: 2, Left: 16}}),
				Children: []core.Node{icons.View(icons.Folder, 14, role(cx, "textMuted")),
					core.Text{Content: item.group, Style: core.Style{FontWeight: ui.Semibold}, MaxLines: 1}}})
		}
	}
	return core.Group(heading)
}

func (w *workbench) projectPickerProject(cx *core.Scope, item func() projectPickerRow, info func() workspace.RecentProjectDetails) []core.Node {
	return []core.Node{w.projectAvatar(cx, item().path, item().name, 20, func() bool { return info().Missing }),
		core.View{Style: core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
			core.Text{SpansFunc: func() []core.Span { return recentMatchSpans(cx, item().name, item().nameMatch) }, MaxLines: 1,
				StyleFunc: ui.Colored(role(cx, "strong"))},
			core.Text{SpansFunc: func() []core.Span { return recentMatchSpans(cx, displayPath(item().path), item().pathMatch) }, MaxLines: 1,
				Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			core.Show{When: func() bool { return info().Branch != "" }, Then: func(cx *core.Scope) core.Node {
				return core.View{Style: row.Merge(core.Style{Gap: 4}), Children: []core.Node{
					icons.View(icons.Branch, 12, role(cx, "textMuted")),
					core.Text{ContentFunc: func() string { return info().Branch }, MaxLines: 1,
						Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				}}
			}},
		}},
	}
}
