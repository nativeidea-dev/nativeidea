package workbench

import (
	"maps"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const gutterIconWidth = 20

type editorGutterIcon struct {
	line  int
	group gutterIconGroup
	icon  icons.Name
	svg   func(dark bool) *core.SVG
	color core.Color
	label string
	run   func()
	menu  func(cx *core.Scope) []desktop.MenuItem
}

func (w *workbench) editorGutterIcons(cx *core.Scope, b *buffer, readOnly bool) func() []editorGutterIcon {
	tr := locales.For(cx)
	goIcons := w.watchGoGutterIcons(cx, b, readOnly)
	pyIcons := w.watchPythonGutterIcons(cx, b, readOnly)
	springIcons := w.watchSpringGutterIcons(cx, b, readOnly)
	javaIcons := w.watchJavaGutterIcons(cx, b, readOnly)
	endpointIcons := w.watchEndpointGutterIcons(cx, b, readOnly)
	pluginIcons := w.watchPluginGutterIcons(cx, b)
	colors := w.watchColorGutterIcons(cx, b)
	return core.NewMemoFunc(cx, func() []editorGutterIcon {
		if !w.effectiveGutterIconsEnabled(b) {
			return nil
		}
		prefs := w.gutterIconPreferences.Get()
		if prefs.Hidden {
			// Per-editor override explicitly enabled gutter icons even though global is hidden.
			prefs.Hidden = false
		}
		path, tree := b.path.Get(), w.bufferProjectTree(b)
		var marks []editorGutterIcon
		if tree != nil {
			if prefs.shows(gutterBookmarks) {
				for _, bookmark := range w.bookmarksFor(tree) {
					if bookmark.Path == path {
						marks = append(marks, editorGutterIcon{line: bookmark.Line, group: gutterBookmarks,
							icon: icons.Bookmark, label: tr.Bookmarks(), run: func() { w.openBookmark(tree, bookmark) }})
					}
				}
			}
			if prefs.shows(gutterRun) {
				for _, block := range b.httpBlocks.Get() {
					marks = append(marks, editorGutterIcon{line: block.Line, group: gutterRun,
						icon: icons.GutterRun, label: tr.Run(), run: func() { w.runHTTPRequests(b, false, block.Line) }})
				}
				for _, endpoint := range w.graphqlConfigEndpoints(b) {
					marks = append(marks, editorGutterIcon{line: endpoint.Line, group: gutterRun,
						icon: icons.GutterRun, label: tr.GraphQLRerunIntrospection(), run: func() {
							if !tree.graphql.discovering.Get() && w.openDialog.Get() == "" {
								w.introspectGraphQL(b, endpoint.Name)
							}
						}})
				}
				if strings.HasSuffix(strings.ToLower(path), ".swift") {
					b.version.Get()
					for _, tm := range workspace.FindSwiftTestsInSource(b.text) {
						filter := tm.Filter
						marks = append(marks, editorGutterIcon{line: tm.Line, group: gutterRun,
							icon: icons.GutterRun, label: tr.Run() + " " + tm.Name, run: func() {
								w.runSwiftSingleTest(tree, filter)
							}})
					}
				}
			}
		}
		return append(append(append(append(append(append(append(marks, goIcons()...), pyIcons()...), springIcons()...), endpointIcons()...), pluginIcons()...), javaIcons()...), colors()...)
	}, nil).Get
}

func (w *workbench) editorGutterIconLayer(cx *core.Scope, b *buffer, lineHeight core.Points, numberEdge func() core.Points,
	marks func() []editorGutterIcon) core.Node {
	layerCx := cx
	type iconRow struct {
		line  int
		top   core.Points
		marks []editorGutterIcon
	}
	lines := core.NewMemoFunc(cx, func() []string {
		b.version.Get()
		return strings.Split(b.text, "\n")
	}, nil)
	visibleLines := core.NewMemo(cx, func() [2]int {
		b.viewChanged.Get()
		r := b.ref.VisibleRange()
		return [2]int{r.Start.Line, r.End.Line}
	})
	rows := core.NewMemoFunc(cx, func() []iconRow {
		items := marks()
		if len(items) == 0 {
			return nil
		}
		visible := visibleLines.Get()
		folds := b.ref.Folds()
		source := lines.Get()
		onLine := make(map[int][]editorGutterIcon)
		for _, mark := range items {
			line := mark.line
			if line < visible[0] || line > visible[1] || line < 0 || line >= len(source) ||
				slices.ContainsFunc(folds, func(f editor.FoldRange) bool { return line > f.StartLine && line <= f.EndLine }) {
				continue
			}
			onLine[line] = append(onLine[line], mark)
		}
		var placed []iconRow
		for _, line := range slices.Sorted(maps.Keys(onLine)) {
			boxes := editorLineBoxes(&b.ref, source, line)
			if len(boxes) > 0 {
				placed = append(placed, iconRow{line: line, top: boxes[0].Frame.Origin.Y + b.ref.ScrollOffset().Y, marks: onLine[line]})
			}
		}
		return placed
	}, nil)
	return core.Each(rows.Get, func(r iconRow) int { return r.line },
		func(cx *core.Scope, value func() iconRow, _ func() int) core.Node {
			first := func() editorGutterIcon { return value().marks[0] }
			return core.View{Role: core.RoleButton, TestID: "editor-gutter-icon", LabelFunc: func() string { return first().label },
				NoFocus: true, Style: center.Merge(core.Style{Position: core.Absolute, Width: core.Pt(17), ZIndex: 2}),
				StyleFunc: func() core.Style {
					return core.Style{Left: core.Pt(numberEdge() + 7), Top: core.Pt(value().top), Height: core.Pt(lineHeight), CornerRadius: 3,
						Hover: &core.Style{Background: role(cx, "treeHover")()}}
				},
				Tooltip: core.Text{ContentFunc: func() string { return first().label }},
				OnPress: func(event core.PressEvent) {
					if !w.effectiveGutterIconsEnabled(b) {
						return
					}
					prefs := w.gutterIconPreferences.Get()
					if prefs.Hidden {
						prefs.Hidden = false
					}
					tree, path, version := w.bufferProjectTree(b), b.path.Get(), b.version.Get()
					if w.project.Get() != tree {
						return
					}
					var active []editorGutterIcon
					for _, mark := range value().marks {
						if prefs.shows(mark.group) {
							active = append(active, mark)
						}
					}
					if len(active) == 1 && active[0].menu != nil {
						if menuItems := active[0].menu(layerCx); len(menuItems) > 0 {
							showPopupMenu(layerCx, menuItems, event.PagePosition, nil)
						}
						return
					}
					var items []desktop.MenuItem
					for _, mark := range active {
						m := mark
						if m.menu != nil {
							items = append(items, desktop.MenuItem{Label: m.label, Items: m.menu(layerCx)})
							continue
						}
						items = append(items, desktop.MenuItem{Label: m.label, OnSelect: func() {
							if w.bufferProjectTree(b) == tree && w.project.Get() == tree &&
								b.path.Get() == path && b.version.Get() == version &&
								b.group.active.Get() == b && w.effectiveGutterIconsEnabled(b) && w.gutterIconPreferences.Get().Disabled&m.group == 0 {
								m.run()
							}
						}})
					}
					if len(items) == 1 {
						items[0].OnSelect()
					} else if len(items) > 1 {
						showPopupMenu(layerCx, items, event.PagePosition, nil)
					}
				},
				Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
					if first().group == gutterColors {
						return gutterColorSwatch(cx, func() core.Color { return first().color })
					}
					if first().svg != nil {
						return core.Icon{
							SVGFunc: func() *core.SVG {
								if fn := first().svg; fn != nil {
									return fn(cx.Dark())
								}
								return nil
							},
							Style: core.Style{Width: core.Pt(14), Height: core.Pt(14)},
						}
					}
					return icons.ViewOf(func() icons.Name { return first().icon }, 14, nil)
				})},
			}
		})
}

func gutterLineAtPageY(b *buffer, pageY core.Points) int {
	if b == nil {
		return -1
	}
	lines := strings.Split(b.text, "\n")
	visible := b.ref.VisibleRange()
	for line := max(0, visible.Start.Line); line <= min(visible.End.Line, len(lines)-1); line++ {
		if !b.refLineVisible(line) {
			continue
		}
		boxes := editorLineBoxes(&b.ref, lines, line)
		if len(boxes) == 0 {
			continue
		}
		frame := boxes[0].Page
		if pageY >= frame.Origin.Y && pageY < frame.Origin.Y+frame.Size.Height {
			return line
		}
	}
	return b.caret.GetUntracked().Line
}

func (w *workbench) gutterSettingsMenu(cx *core.Scope, b *buffer, event core.ContextMenuEvent) {
	tr := locales.For(cx)
	var items []desktop.MenuItem
	if line := gutterLineAtPageY(b, event.PagePosition.Y); line >= 0 {
		if bpItems := w.breakpointContextMenuItems(cx, b, line); len(bpItems) > 0 {
			items = append(items, bpItems...)
			items = append(items, desktop.MenuItem{Separator: true})
		}
	}
	if w.canAnnotateBuffer(b) {
		label := tr.AnnotateWithGitBlame()
		if b.annotations.Get() {
			label = tr.CloseGitAnnotations()
		}
		items = append(items,
			desktop.MenuItem{Label: label, Checkable: true, Checked: b.annotations.Get(), OnSelect: func() { w.toggleGitAnnotations(b) }},
			desktop.MenuItem{Separator: true},
		)
	}
	items = append(items,
		desktop.MenuItem{Label: tr.Appearance(), Items: []desktop.MenuItem{
			{Label: tr.SettingsShowGutterIcons(), Checkable: true, Checked: !w.gutterIconPreferences.Get().Hidden,
				OnSelect: func() {
					w.storeSetting(w.gutterIconPreferences.Update(func(p gutterIconPreferences) gutterIconPreferences {
						p.Hidden = !p.Hidden
						return p
					}))
				}},
		}},
		desktop.MenuItem{Label: tr.SettingsConfigureGutterIcons(), OnSelect: func() { w.showSettingsPage(gutterIconsSettingsPage) }},
	)
	showPopupMenu(cx, items, event.PagePosition, nil)
}
