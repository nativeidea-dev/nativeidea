package workbench

import (
	"context"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type recentProjectRow struct {
	path, name, group                 string
	nameMatch, pathMatch, branchMatch []int
	count                             int
	expanded                          bool
}

func (r recentProjectRow) key() string {
	if r.path != "" {
		return r.path
	}
	return "group:" + r.name
}

func recentProjectRows(paths []string, groups []recentProjectGroup, details map[string]workspace.RecentProjectDetails, query string) []recentProjectRow {
	query = strings.ToLower(strings.TrimSpace(query))
	projects := make([]recentProjectRow, 0, len(paths))
	var pathMatches []recentProjectRow
	var branchMatches []recentProjectRow
	for _, path := range paths {
		project := recentProjectRow{path: path, name: filepath.Base(path)}
		if query == "" {
			projects = append(projects, project)
			continue
		}
		if match := recentMatch(project.name, query); len(match) != 0 {
			project.nameMatch = match
			projects = append(projects, project)
		} else if match := recentMatch(displayPath(path), query); len(match) != 0 && match[len(match)-1]-match[0] < len(match)*6 {
			project.pathMatch = match
			pathMatches = append(pathMatches, project)
		} else if branch := details[path].Branch; branch != "" {
			if match := recentMatch(branch, query); len(match) != 0 {
				project.branchMatch = match
				branchMatches = append(branchMatches, project)
			}
		}
	}
	if query != "" {
		return append(append(projects, pathMatches...), branchMatches...)
	}
	grouped := make(map[string]bool)
	var rows []recentProjectRow
	for _, group := range groups {
		i := len(rows)
		rows = append(rows, recentProjectRow{name: group.Name, expanded: group.Expanded})
		for _, project := range projects {
			if grouped[project.path] || !slices.Contains(group.Paths, project.path) {
				continue
			}
			grouped[project.path] = true
			rows[i].count++
			if group.Expanded {
				project.group = group.Name
				rows = append(rows, project)
			}
		}
	}
	for _, project := range projects {
		if !grouped[project.path] {
			rows = append(rows, project)
		}
	}
	return rows
}

// Prefer a substring, then word and camel-case starts, then a subsequence.
func recentMatch(value, query string) []int {
	lower := strings.ToLower(value)
	if start := strings.Index(lower, query); start >= 0 {
		first := len([]rune(lower[:start]))
		match := make([]int, len([]rune(query)))
		for i := range match {
			match[i] = first + i
		}
		return match
	}
	needle := []rune(query)
	letters := []rune(value)
	for _, wordStarts := range []bool{true, false} {
		match := make([]int, 0, len(needle))
		for i, r := range letters {
			if unicode.ToLower(r) != needle[len(match)] {
				continue
			}
			atWordStart := i == 0 || unicode.IsSpace(letters[i-1]) || strings.ContainsRune("_-./\\:", letters[i-1]) ||
				unicode.IsUpper(r) && !unicode.IsUpper(letters[i-1])
			if wordStarts && !atWordStart && (len(match) == 0 || match[len(match)-1] != i-1) {
				continue
			}
			match = append(match, i)
			if len(match) == len(needle) {
				return match
			}
		}
	}
	return nil
}

func recentMatchSpans(cx *core.Scope, value string, match []int) []core.Span {
	if len(match) == 0 {
		return []core.Span{{Content: value}}
	}
	runes := []rune(value)
	var spans []core.Span
	cursor := 0
	for len(match) > 0 {
		start, end := match[0], match[0]+1
		match = match[1:]
		for len(match) > 0 && match[0] == end {
			end++
			match = match[1:]
		}
		if cursor < start {
			spans = append(spans, core.Span{Content: string(runes[cursor:start])})
		}
		spans = append(spans, core.Span{Content: string(runes[start:end]), Style: core.Style{CornerRadius: 3, Background: core.ThemeColor("searchMatch")}})
		cursor = end
	}
	if cursor < len(runes) {
		spans = append(spans, core.Span{Content: string(runes[cursor:])})
	}
	return spans
}

func (w *workbench) recentDetails(cx *core.Scope) *core.Signal[map[string]workspace.RecentProjectDetails] {
	details := core.NewSignalFunc(cx, map[string]workspace.RecentProjectDetails(nil), maps.Equal)
	cx.Effect(func() {
		paths := slices.Clone(w.recent.Get())
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			found := make(map[string]workspace.RecentProjectDetails, len(paths))
			for _, path := range paths {
				if ctx.Err() != nil {
					return
				}
				found[path] = workspace.InspectRecentProject(ctx, path)
			}
			cx.Post(func() {
				if ctx.Err() == nil {
					details.Set(found)
				}
			})
		}()
	})
	return details
}

func (w *workbench) recentPage(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	query := core.NewSignal(cx, "")
	active := core.NewSignal(cx, 0)
	searchFocused := core.NewSignal(cx, false)
	navigated := core.NewSignal(cx, false)
	selection := core.NewSignal(cx, core.TextRange{})
	var composing bool
	search := new(core.Ref)
	scrollRef := new(core.Ref)
	contentRef := new(core.Ref)
	refs := make(map[string]*core.Ref)
	details := w.recentDetails(cx)
	actionMenu := core.NewSignal[*recentMenuRequest](cx, nil)
	var lastScrollOffset core.Point
	var openedScrollPos core.Point
	var hasOpenedScrollPos bool
	dismissActionMenu := func() {
		hasOpenedScrollPos = false
		if actionMenu.GetUntracked() != nil {
			actionMenu.Set(nil)
		}
	}
	rows := core.NewMemoFunc(cx, func() []recentProjectRow {
		return recentProjectRows(w.recent.Get(), w.recentGroups.Get(), details.Get(), query.Get())
	}, nil)
	cx.Effect(func() {
		_ = cx.Env().Window()
		_ = rows.Get()
		dismissActionMenu()
	})
	index := func() int { return max(0, min(active.Get(), len(rows.Get())-1)) }
	current := func() recentProjectRow {
		if items := rows.Get(); len(items) > 0 {
			return items[index()]
		}
		return recentProjectRow{}
	}
	showMenu := func(item recentProjectRow, at core.Point) {
		label := tr.WelcomeProjectActions()
		if item.path == "" {
			label = tr.WelcomeGroupActions()
		}
		invoker := core.FocusedRef(cx)
		openedScrollPos, hasOpenedScrollPos = refRelativeOrigin(contentRef, scrollRef)
		actionMenu.Set(&recentMenuRequest{
			at: at, label: label, invoker: invoker, items: w.recentRowMenu(tr, item, details.Get()[item.path], invoker),
		})
	}
	keyboardMenu := func() {
		navigated.Set(true)
		item := current()
		if ref := refs[item.key()]; ref != nil {
			if bounds, ok := ref.Bounds(); ok {
				showMenu(item, core.Point{X: bounds.Origin.X + bounds.Size.Width - 40, Y: bounds.Origin.Y + 24})
			}
		}
	}
	open := func(newWindow bool) {
		item := current()
		if item.path != "" {
			w.openRecentProject(item.path, newWindow)
		} else if item.name != "" {
			w.expandRecentGroup(item.name, !item.expanded)
		}
	}
	cx.Effect(func() {
		if !searchFocused.Get() {
			return
		}
		bindings := core.KeyOptions{When: core.KeyAlways, Repeat: true}
		for _, move := range []struct {
			key   string
			delta int
		}{{"up", -1}, {"down", 1}, {"pageup", -8}, {"pagedown", 8}, {"home", -len(rows.Get())}, {"end", len(rows.Get())}} {
			cx.OnKeyWith(move.key, bindings, func() {
				if !composing {
					navigated.Set(true)
					active.Set(max(0, min(index()+move.delta, len(rows.Get())-1)))
				}
			})
		}
		cx.OnKeyWith("shift+enter", core.KeyOptions{When: core.KeyAlways}, func() {
			if !composing {
				open(true)
			}
		})
		cx.OnKeyWith("ctrl+enter", core.KeyOptions{When: core.KeyAlways}, func() {
			if !composing {
				open(true)
			}
		})
		cx.OnKeyWith("shift+f10", core.KeyOptions{When: core.KeyAlways}, keyboardMenu)
		remove := func() {
			if item := current(); item.path != "" && !composing {
				w.confirmRemoveRecent(item.path, false, core.FocusedRef(cx))
			}
		}
		cx.OnKeyWith("mod+backspace", core.KeyOptions{When: core.KeyAlways}, remove)
		if sel, length := selection.Get(), core.UTF16Len(query.Get()); sel.Start == length && sel.End == length {
			cx.OnKeyWith("delete", core.KeyOptions{When: core.KeyAlways}, remove)
		}
	})
	field := core.View{Style: fill.Merge(core.Style{JustifyContent: core.JustifyCenter, MinWidth: core.Pt(65)}), Children: []core.Node{
		core.Input{Ref: search, TestID: "recent.search", Role: core.RoleSearchField, LabelFunc: tr.SearchProjects, PlaceholderFunc: tr.SearchProjects,
			Value: query.Get, OnChange: func(text string) {
				dismissActionMenu()
				query.Set(text)
				active.Set(0)
				navigated.Set(strings.TrimSpace(text) != "")
			}, AutoFocus: true, NoAutoCorrect: true,
			OnFocus: func() { searchFocused.Set(true) },
			OnBlur: func() {
				searchFocused.Set(false)
				if strings.TrimSpace(query.Get()) == "" {
					navigated.Set(false)
				}
			},
			OnSelectionChange:   selection.Set,
			OnCompositionChange: func(event core.Composition) { composing = event.Composing },
			SubmitBehavior:      core.SubmitBehaviorSubmit, OnSubmit: func(string) {
				if !composing {
					open(false)
				}
			},
			Style: core.Style{Height: core.Pt(28), Padding: core.Edges{Left: 26, Right: 4}},
			StyleFunc: func() core.Style {
				return w.interfaceStyle(bodySize).Merge(core.Style{Color: role(cx, "strong")(), PlaceholderColor: role(cx, "textMuted")(),
					CaretColor: cx.Palette().Accent, SelectionColor: cx.Palette().Selection})
			}},
		core.View{Style: core.Style{Position: core.Absolute, Left: core.Pt(6), PointerEvents: core.PointerEventsNone},
			Children: []core.Node{icons.View(icons.Search, 14, role(cx, "textMuted"))}},
	}}
	return core.View{Style: fill, Children: []core.Node{
		core.View{TestID: "recent.header", Style: row.Merge(core.Style{
			Padding: core.Edges{Top: 6, Right: 10, Bottom: 6, Left: 10},
			Borders: core.Edges{Bottom: 1},
		}), StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		}, Children: []core.Node{field}},
		core.Scroll{
			Ref: scrollRef, TestID: "recent.list", Role: core.RoleListbox, LabelFunc: tr.RecentProjects, Style: fill,
			OnScrollDragStart: func(core.ScrollEvent) { dismissActionMenu() },
			OnMomentumStart:   func(core.ScrollEvent) { dismissActionMenu() },
			OnScroll: func(e core.ScrollEvent) {
				if shouldDismissOnScroll(e, &lastScrollOffset, actionMenu.GetUntracked() != nil, contentRef, scrollRef, openedScrollPos, hasOpenedScrollPos) {
					dismissActionMenu()
				}
			},
			Children: []core.Node{core.View{Ref: contentRef, Style: core.Style{Padding: core.Edges{Top: 8, Left: 8, Right: 8, Bottom: 12}, Gap: 2}, Children: []core.Node{
				core.Each(rows.Get, recentProjectRow.key, func(cx *core.Scope, item func() recentProjectRow, i func() int) core.Node {
					ref := new(core.Ref)
					key := item().key()
					refs[key] = ref
					cx.Cleanup(func() { delete(refs, key) })
					selected := func() bool { return i() == index() }
					cx.Effect(func() {
						if selected() && navigated.Get() {
							cx.Post(func() { ref.Reveal(core.RevealOptions{Vertical: core.ScrollAlignNearest}) })
						}
					})
					return w.recentRow(cx, ref, item, selected, navigated.Get, func() { active.Set(i()) }, func(at core.Point) {
						showMenu(item(), at)
					}, func() workspace.RecentProjectDetails {
						return details.Get()[item().path]
					})
				}),
				core.Show{When: func() bool { return len(rows.Get()) == 0 }, Then: func(cx *core.Scope) core.Node {
					return core.Text{ContentFunc: func() string { return locales.NoMatchingProjects(cx) },
						Style: core.Style{Padding: core.All(10), Color: core.ColorTextMuted}}
				}},
			}}}},
		core.Dynamic(func(cx *core.Scope) core.Node {
			request := actionMenu.Get()
			if request == nil {
				return nil
			}
			dismiss := func(run func()) {
				actionMenu.Set(nil)
				w.cx.Post(func() {
					if request.invoker != nil {
						request.invoker.Focus()
					}
					if run != nil {
						run()
					}
				})
			}
			return contextMenuPopup(cx, core.Overlay{
				TestID: "recent.actions", Label: request.label, Placement: core.PlaceBottom, Align: core.AlignStart, Offset: 2,
				AnchorBounds: func() core.Bounds { return core.Bounds{Origin: request.at} },
				OnCancel:     func() { dismiss(nil) }, OnPressOutside: func(core.Point) { dismiss(nil) },
			}, request.items, dismiss, nil)
		}),
	}}
}

func (w *workbench) recentRow(cx *core.Scope, ref *core.Ref, item func() recentProjectRow, selected, showSelected func() bool, selectRow func(),
	showMenu func(core.Point), details func() workspace.RecentProjectDetails) core.Node {
	tr := locales.For(cx)
	more := iconButton(cx, "recent.projectActions", func() string {
		if item().path == "" {
			return tr.WelcomeGroupActions()
		}
		return tr.WelcomeProjectActions()
	}, icons.MoreVertical, 24, nil)
	more.Ref = new(core.Ref)
	more.NoFocus = true
	more.OnPress = func(e core.PressEvent) {
		at := e.PagePosition
		if bounds, ok := more.Ref.Bounds(); ok {
			at = core.Point{X: bounds.Origin.X, Y: bounds.Origin.Y + bounds.Size.Height + 2}
		}
		selectRow()
		showMenu(at)
	}
	hover := core.NewSignal(cx, false)
	content := func() core.Node {
		if item().path == "" {
			chevron := func() icons.Name {
				if item().expanded {
					return icons.ChevronDown
				}
				return icons.ChevronRight
			}
			return core.Group{icons.ViewOf(chevron, 16, nil), icons.View(icons.Folder, 16, nil),
				core.Text{ContentFunc: func() string { return item().name }, Style: fill.Merge(core.Style{FontWeight: ui.Semibold}), MaxLines: 1},
				core.Text{ContentFunc: func() string { return strconv.Itoa(item().count) }, Style: core.Style{Color: core.ColorTextMuted}}}
		}
		project := item()
		path, name := project.path, project.name
		return core.Group{
			core.View{Style: core.Style{FlexShrink: core.NoShrink, Margin: core.Edges{Top: 2}}, StyleFunc: func() core.Style {
				if details().Missing {
					return core.Style{Opacity: core.Alpha(.5), Filters: []core.Filter{core.Grayscale(1)}}
				}
				return core.Style{}
			}, Children: []core.Node{w.projectAvatar(cx, path, name, 26, func() bool { return details().Missing })}},
			core.View{Style: fill.Merge(core.Style{Gap: 2}), Children: []core.Node{
				core.Text{SpansFunc: func() []core.Span { return recentMatchSpans(cx, name, item().nameMatch) }, MaxLines: 1,
					Style: core.Style{LineHeight: 18, FontWeight: ui.Medium}, StyleFunc: func() core.Style {
						s := w.interfaceStyle(bodySize)
						s.Color = role(cx, "strong")()
						if details().Missing {
							s.Color = role(cx, "textMuted")()
						}
						return s
					}},
				core.Text{SpansFunc: func() []core.Span { return recentMatchSpans(cx, displayPath(path), item().pathMatch) }, MaxLines: 1, Style: core.Style{LineHeight: 16},
					StyleFunc: func() core.Style {
						return w.interfaceStyle(labelSize).Merge(core.Style{Color: role(cx, "textMuted")()})
					}},
				core.Show{When: func() bool { return details().Branch != "" }, Then: func(cx *core.Scope) core.Node {
					return core.View{Style: row.Merge(core.Style{Gap: 5}), Children: []core.Node{icons.View(icons.Branch, 13, role(cx, "textMuted")),
						core.Text{SpansFunc: func() []core.Span { return recentMatchSpans(cx, details().Branch, item().branchMatch) }, MaxLines: 1,
							Style: fill.Merge(core.Style{LineHeight: 16}), StyleFunc: func() core.Style {
								return w.interfaceStyle(labelSize).Merge(core.Style{Color: role(cx, "textMuted")()})
							}}}}
				}},
			}},
		}
	}
	return core.View{Ref: ref, Role: core.RoleOption, LabelFunc: func() string {
		r := item()
		if r.path != "" {
			return r.path
		}
		return r.name
	}, Selected: selected, NoFocus: true,
		Style: row.Merge(core.Style{Position: core.Relative, Gap: 10, Padding: core.Edges{Top: 8, Bottom: 8, Left: 10, Right: 8}, CornerRadius: 6, MinHeight: core.Pt(34)}),
		StyleFunc: func() core.Style {
			p := cx.Palette()
			s := core.Style{Hover: &core.Style{Background: p.Colors["treeHover"]}}
			if showSelected() {
				s.AriaSelected = &core.Style{Background: ui.Mix(p.Colors["raised"], p.Selection, .7)}
			}
			if item().path != "" {
				s.AlignItems = core.AlignStart
			} else {
				s.Gap = 6
			}
			if item().group != "" {
				s.Padding = core.Edges{Left: 28, Right: 8, Top: 8, Bottom: 8}
			}
			return s
		},
		Tooltip: core.Text{ContentFunc: func() string {
			if r := item(); r.path != "" {
				if details().Missing {
					return tr.WelcomeUnavailable(r.path)
				}
				return r.path
			}
			return item().name
		}},
		OnMouseEnter: func(core.MouseEvent) { hover.Set(true) }, OnMouseLeave: func(core.MouseEvent) { hover.Set(false) },
		OnPress: func(e core.PressEvent) {
			selectRow()
			r := item()
			if r.path != "" {
				w.openRecentProject(r.path, !e.Modifiers.Alt && (e.Modifiers.Shift || primaryModifierHeld(core.Untracked(cx, cx.Env().AppleKeys), e.Modifiers)))
			} else {
				w.expandRecentGroup(r.name, !r.expanded)
			}
		},
		OnContextMenu: func(e core.ContextMenuEvent) { selectRow(); showMenu(e.PagePosition) },
		Children: []core.Node{content(),
			core.View{Style: center.Merge(core.Style{Position: core.Absolute, Right: core.Pt(6), Top: core.Pt(6), Width: core.Pt(24), Height: core.Pt(24), CornerRadius: 6}),
				StyleFunc: func() core.Style {
					opening := item().path != "" && w.openingRecentProject.Get() == item().path
					visible := opening || hover.Get() || (selected() && showSelected())
					if !visible {
						return core.Style{Opacity: core.Alpha(0)}
					}
					if hover.Get() {
						return core.Style{Background: role(cx, "raised")()}
					}
					return core.Style{}
				},
				Children: []core.Node{
					core.Show{When: func() bool { return item().path != "" && w.openingRecentProject.Get() == item().path },
						Then: func(cx *core.Scope) core.Node {
							return w.busySpinner(cx, 14, func() string { return tr.WelcomeOpeningProject(item().name) })
						}, Else: func(cx *core.Scope) core.Node {
							return core.Show{When: func() bool { return selected() || hover.Get() }, Then: func(cx *core.Scope) core.Node {
								return more
							}}
						}},
				}}},
	}
}
