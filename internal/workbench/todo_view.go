package workbench

import (
	"path/filepath"
	"slices"
	"strconv"

	"github.com/nsgo-dev/nsgo/base"
	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func todoCount(tr locales.Messages, count int) string {
	if count == 1 {
		return tr.TodoOneItem()
	}
	return tr.TodoItemsCount(strconv.Itoa(count))
}

func (w *workbench) todoView(cx *core.Scope, tree *projectTree) core.Node {
	tr, todo := locales.For(cx), tree.todo
	results := core.NewMemo(cx, func() *todoResults { return w.todoResults(tree) })
	lead := core.NewSignal(cx, workspace.TODOItem{})
	selectedItem := func() workspace.TODOItem {
		r, id := results.Get(), todo.selected.Get()
		if item, ok := r.items[id]; ok {
			return item
		}
		for _, group := range r.groups {
			if group.ID == id {
				return r.items[group.Children[0].ID]
			}
		}
		return lead.Get()
	}
	open := func(id string) {
		if item, ok := results.Get().items[id]; ok {
			w.openTextHit(tree, workspace.TextHit{Path: item.Path, Start: item.Start})
		}
	}
	step := func(delta int) {
		order := results.Get().order
		if len(order) == 0 {
			return
		}
		i := slices.Index(order, todo.selected.Get())
		if i < 0 && delta < 0 {
			i = 0
		}
		next := order[(i+delta+len(order))%len(order)]
		todo.selected.Set(next)
		todo.ref.RevealItem(next)
		open(next)
	}
	cx.Effect(func() {
		if w.pane.Get() == todoPaneID && todo.activeReview.Get() == nil {
			cx.OnKeyWith("mod+alt+up", core.KeyOptions{When: core.KeyAlways}, func() { step(-1) })
			cx.OnKeyWith("mod+alt+down", core.KeyOptions{When: core.KeyAlways}, func() { step(1) })
		}
	})
	cx.Effect(func() {
		if todo.tab.Get() == todoChanges && tree.git.head.Get() != nil {
			cx.Untrack(func() { w.refreshGit(tree) })
		}
	})
	tabs := []struct {
		id    todoTab
		label string
	}{{todoProject, tr.Project()}, {todoCurrent, tr.TodoCurrentFile()}, {todoScope, tr.TodoScopeBased()}, {todoChanges, tr.GitChanges()}}
	var controls []core.Node
	for _, tab := range tabs {
		controls = append(controls, w.findTab(cx, tab.label, func() bool { return todo.activeReview.Get() == nil && todo.tab.Get() == tab.id }, func() {
			todo.activeReview.Set(nil)
			todo.tab.Set(tab.id)
			todo.selected.Set("")
			lead.Set(workspace.TODOItem{})
			w.cx.Post(todo.ref.Focus)
		}))
	}
	controls = append(controls, w.commitTODOReviewTabs(cx, todo))
	toggleStyle := func() core.Style {
		return hoverStyle(cx).Merge(core.Style{AriaSelected: &core.Style{Background: role(cx, "selection")()}})
	}
	filterButton := iconButton(cx, "todo.filter", tr.TodoFilterItems, icons.Filter, 24, nil)
	filterButton.StyleFunc = toggleStyle
	filterButton.Selected = func() bool {
		return todoFilterKeywords(w.todoSettings.Get(), todo.selectedFilter.Get()) != nil || len(todo.hidden.Get()) > 0
	}
	filter := popupButton(filterButton, func() []desktop.MenuItem { return w.todoFilterMenu(tr, todo) })
	matchCase := iconButton(cx, "todo.matchCase", tr.MatchCase, icons.MatchCase, 24, func() {
		w.storeSetting(w.todoSettings.Update(func(settings workspace.TODOSettings) workspace.TODOSettings {
			settings.Case = !settings.Case
			return settings
		}))
	})
	matchCase.StyleFunc = toggleStyle
	matchCase.Selected = func() bool { return w.todoSettings.Get().Case }
	refresh := iconButton(cx, "todo.refresh", tr.TodoRefresh, icons.Refresh, 24, func() { w.runAction(todoRefreshID) })
	refresh.Disabled = todo.scanning.Get
	treeView := base.Tree{
		TestID: "todo.items", Label: tr.TodoItems(), Ref: &todo.ref, Style: fill, EstimatedSize: w.metrics().row,
		Items: func() []base.TreeItem {
			groups := slices.Clone(results.Get().groups)
			for i := range groups {
				groups[i].Label = filepath.Base(groups[i].ID)
			}
			return groups
		},
		Expanded: func() []string {
			var expanded []string
			for _, group := range results.Get().groups {
				if !slices.Contains(todo.collapsed.Get(), group.ID) {
					expanded = append(expanded, group.ID)
				}
			}
			return expanded
		},
		OnExpandedChange: func(ids []string) {
			collapsed := slices.Clone(todo.collapsed.Get())
			for _, group := range results.Get().groups {
				closed := slices.Index(collapsed, group.ID)
				if slices.Contains(ids, group.ID) {
					if closed >= 0 {
						collapsed = slices.Delete(collapsed, closed, closed+1)
					}
				} else if closed < 0 {
					collapsed = append(collapsed, group.ID)
				}
			}
			todo.collapsed.Set(collapsed)
		},
		Selected: func() *string { id := todo.selected.Get(); return &id },
		OnSelectedChange: func(id string) {
			lead.Set(workspace.TODOItem{})
			todo.selected.Set(id)
			item := selectedItem()
			lead.Set(item)
			if w.todoAutoscroll.Get() && item.Path != "" {
				at := baseeditor.Position(item.Start)
				w.openEditor(tree.root, item.Path, editorOpening{position: &at, preview: true, keepFocus: true})
			}
		},
		OnAction: open,
		ItemStyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{Height: core.Pt(w.metrics().row), CornerRadius: 4,
				Hover: &core.Style{Background: p.SurfaceHover}, AriaSelected: &core.Style{Background: p.Selection}}
		},
		ListStyle: core.Style{Padding: core.Symmetric(1, 4)},
		Empty: core.Text{TestID: "todo.empty", ContentFunc: func() string {
			if todo.scanning.Get() {
				return tr.Searching()
			}
			return tr.TodoEmpty()
		}, Style: core.Style{Padding: core.All(8)}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		RenderItem: func(entry base.TreeEntry) core.Node {
			if entry.Folder {
				parent := filepath.ToSlash(filepath.Dir(entry.ID))
				count := 0
				for _, group := range results.Get().groups {
					if group.ID == entry.ID {
						count = len(group.Children)
						break
					}
				}
				parts := []core.Node{w.fileIconView(cx, "", func() string { return entry.ID }, 15, role(cx, "textMuted")),
					core.Text{Content: entry.Label, MaxLines: 1, Style: core.Style{FlexShrink: core.NoShrink},
						StyleFunc: func() core.Style { return w.textStyle(bodySize) }}}
				if parent != "." {
					parts = append(parts, core.Text{Content: parent, MaxLines: 1, Style: fill,
						StyleFunc: func() core.Style { return w.textStyle(labelSize).Merge(core.Style{Color: cx.Palette().TextMuted}) }})
				} else {
					parts = append(parts, core.View{Style: fill})
				}
				parts = append(parts, core.Text{Content: todoCount(tr, count), MaxLines: 1, Style: core.Style{FlexShrink: core.NoShrink, FontSize: labelSize},
					StyleFunc: ui.Colored(role(cx, "textMuted"))})
				return core.View{Style: row.Merge(core.Style{Gap: 5, Padding: core.Symmetric(0, 5), Height: core.Pct(100), Overflow: core.Hidden}),
					Tooltip: core.Text{Content: filepath.ToSlash(entry.ID)}, Children: parts}
			}
			item := results.Get().items[entry.ID]
			keywordEnd := workspace.IndexText(item.Text).Offset(workspace.Position{Column: item.KeywordEnd.Column - item.Start.Column})
			return core.View{Style: row.Merge(core.Style{Gap: 6, Padding: core.Edges{Left: 23, Right: 5}, Height: core.Pct(100)}), Children: []core.Node{
				core.Text{Content: strconv.Itoa(item.Start.Line + 1), Style: core.Style{FontFamily: codeFont, FontSize: labelSize},
					StyleFunc: ui.Colored(role(cx, "textMuted"))},
				core.Text{MaxLines: 1, Style: fill, StyleFunc: func() core.Style { return w.textStyle(bodySize) },
					Spans: []core.Span{
						{Content: item.Text[:keywordEnd], Style: core.Style{FontWeight: ui.Semibold}, StyleFunc: func() core.Style {
							return core.Style{Color: todoPatternColor(cx, workspace.TODOColorForKeyword(w.todoSettings.Get(), item.Keyword))}
						}},
						{Content: item.Text[keywordEnd:]},
					}},
			}}
		},
	}
	return core.View{TestID: "todo-tool-window", Role: core.RoleRegion, Label: tr.Todo(), Style: fill.Merge(core.Style{Overflow: core.Hidden}),
		StyleFunc: func() core.Style {
			return core.Style{Background: w.toolWindowSurface(cx), CornerRadius: w.metrics().radius}
		}, Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(2, 8)}), StyleFunc: func() core.Style {
				return core.Style{Height: core.Pt(w.metrics().header)}
			}, Children: []core.Node{
				core.Text{Content: tr.Todo(), Style: core.Style{FontWeight: ui.Semibold}},
				core.Scroll{Horizontal: true, HideIndicator: true, Style: fill.Merge(core.Style{Height: core.Pt(26)}), Children: []core.Node{
					core.View{Role: core.RoleTabList, Label: tr.TodoScopeLabel(), Style: row.Merge(core.Style{Gap: 4}), Children: controls},
				}},
				popupButton(iconButton(cx, "todo.options", tr.TodoOptions, icons.Settings, 24, nil), func() []desktop.MenuItem {
					return []desktop.MenuItem{
						{Label: tr.TodoShowPreview(), Checkable: true, Checked: w.todoPreview.Get(),
							OnSelect: func() { w.storeSetting(w.todoPreview.Set(!w.todoPreview.Get())) }},
						{Label: tr.TodoAutoscroll(), Checkable: true, Checked: w.todoAutoscroll.Get(),
							OnSelect: func() { w.storeSetting(w.todoAutoscroll.Set(!w.todoAutoscroll.Get())) }},
					}
				}),
				w.dockControls(cx, tree, todoPaneID, "todo.hide", tr.HideToolWindow),
			}},
			core.Dynamic(func(cx *core.Scope) core.Node {
				if review := todo.activeReview.Get(); review != nil {
					return w.commitTODOReviewView(cx, tree, review)
				}
				return core.Group{
					notice(cx, "todo.error", todo.message),
					core.Show{When: todo.limited.Get, Then: func(*core.Scope) core.Node {
						return core.Text{Content: tr.TodoLimit(strconv.Itoa(todoLimit)), Style: core.Style{Padding: core.Symmetric(2, 8)},
							StyleFunc: ui.Colored(role(cx, "textMuted"))}
					}},
					core.Show{When: func() bool { return todo.tab.Get() == todoScope }, Then: func(*core.Scope) core.Node {
						return ui.Select[namedFindScope]{TestID: "todo.scope", Label: tr.TodoScopeLabel(), Value: todo.scope.Get, OnChange: todo.scope.Set,
							Style: core.Style{Margin: core.Symmetric(2, 8)}, Options: []ui.Option[namedFindScope]{
								{Value: findProjectFiles, Label: tr.SearchProjectFiles()}, {Value: findProduction, Label: tr.SearchProductionFiles()},
								{Value: findTests, Label: tr.SearchTestFiles()}, {Value: findOpenFiles, Label: tr.SearchOpenFiles()},
							}}
					}},
					core.View{Style: fill.Merge(core.Style{Direction: core.Row, Padding: core.Symmetric(0, 5), Gap: 3}), Children: []core.Node{
						core.View{Role: core.RoleToolbar, Label: tr.TodoActions(), Style: core.Style{Gap: 2}, Children: []core.Node{
							iconButton(cx, "todo.previous", tr.TodoPrevious, icons.Up, 24, func() { step(-1) }),
							iconButton(cx, "todo.next", tr.TodoNext, icons.Down, 24, func() { step(1) }),
							filter,
							matchCase,
							refresh,
						}},
						base.ResizablePanelGroup{Axis: base.Horizontal, Style: fill, HandleLabel: tr.ResizeFindPreview(), Panels: []base.ResizablePanel{
							{MinSize: 140, Children: []core.Node{treeView}},
							{MinSize: 140, Visible: w.todoPreview.Get, Children: []core.Node{w.todoPreviewView(cx, tree, selectedItem)}},
						}},
					}},
				}
			}),
		}}
}

func (w *workbench) todoFilterMenu(tr locales.Messages, todo *projectTODO) []desktop.MenuItem {
	settings := w.todoSettings.Get()
	selected := todo.selectedFilter.Get()
	keywords := todoFilterKeywords(settings, selected)
	hidden := todo.hidden.Get()
	selectFilter := func(id string) {
		w.storeSetting(todo.selectedFilter.Set(id))
		todo.hidden.Set(nil)
	}
	items := []desktop.MenuItem{{Label: tr.TodoShowAll(), Checkable: true,
		Checked: keywords == nil && len(hidden) == 0, OnSelect: func() { selectFilter("") }}}
	for _, filter := range settings.Filters {
		items = append(items, desktop.MenuItem{Label: filter.Name, Checkable: true, Checked: selected == filter.ID,
			Disabled: len(todoFilterKeywords(settings, filter.ID)) == 0, OnSelect: func() { selectFilter(filter.ID) }})
	}
	active := workspace.ActiveTODOPatterns(settings)
	if keywords != nil {
		hidden = nil
		for _, pattern := range active {
			if !keywords[pattern.Keyword] {
				hidden = append(hidden, pattern.Keyword)
			}
		}
	}
	choices := make([]desktop.MenuItem, 0, len(active))
	for _, pattern := range active {
		index := slices.Index(hidden, pattern.Keyword)
		choices = append(choices, desktop.MenuItem{Label: pattern.Keyword, Checkable: true, Checked: index < 0,
			OnSelect: func() {
				next := slices.Clone(hidden)
				if index >= 0 {
					next = slices.Delete(next, index, index+1)
				} else {
					next = append(next, pattern.Keyword)
				}
				w.storeSetting(todo.selectedFilter.Set(""))
				todo.hidden.Set(next)
			}})
	}
	return append(items,
		desktop.MenuItem{Label: tr.TodoFilterByKeyword(), Items: choices, Disabled: len(choices) == 0},
		desktop.MenuItem{Separator: true},
		desktop.MenuItem{Label: tr.TodoEditFilters(), OnSelect: func() { w.runAction(todoSettingsID) }})
}

func (w *workbench) todoPreviewView(cx *core.Scope, tree *projectTree, selected func() workspace.TODOItem) core.Node {
	tr := locales.For(cx)
	path := core.NewMemo(cx, func() string { return selected().Path })
	type previewSource struct {
		path string
		disk *workspace.Document
		err  string
	}
	source := core.NewSignal(cx, previewSource{})
	cx.Effect(func() {
		name := path.Get()
		source.Set(previewSource{})
		if name == "" {
			return
		}
		if tab := core.Untracked(cx, func() *buffer { return w.openReplaceBuffer(name) }); tab != nil {
			source.Set(previewSource{path: name, disk: tab.disk})
			return
		}
		tree.todo.refresh.Get()
		ctx := cx.Context()
		go func() {
			doc, err := tree.root.OpenDocument(name)
			cx.Post(func() {
				if w.project.Get() != tree || ctx.Err() != nil {
					return
				}
				value := previewSource{path: name, disk: doc}
				if err != nil {
					value.err = tr.OpenFileFailed(name, w.reason(err))
				}
				source.Set(value)
			})
		}()
	})
	return core.View{TestID: "todo.preview", Style: fill, Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
		doc := source.Get()
		if doc.path == "" {
			return core.Text{Content: tr.TodoSelectItem(), Style: core.Style{Padding: core.All(8)}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
		}
		if doc.err != "" {
			return core.Text{Content: doc.err, Style: core.Style{Padding: core.All(8)}, StyleFunc: ui.Colored(role(cx, "danger"))}
		}
		return w.todoSourceEditor(cx, tree, doc.disk, selected)
	})}}
}

func (w *workbench) todoSourceEditor(cx *core.Scope, tree *projectTree, disk *workspace.Document, selected func() workspace.TODOItem) core.Node {
	tr := locales.For(cx)
	tab := core.NewMemo(cx, func() *buffer { return w.openReplaceBuffer(disk.Path) })
	ref := new(baseeditor.Ref)
	draft := core.NewSignal(cx, disk.Text)
	focused, composing := core.NewSignal(cx, false), core.NewSignal(cx, false)
	var starting *buffer
	var pending string
	value := func() string {
		if b := tab.Get(); b != nil && b != starting {
			b.version.Get()
			return b.text
		}
		return draft.Get()
	}
	edit := func(text string) {
		if w.project.Get() != tree || w.confirming || w.closing.Get() {
			return
		}
		b := tab.Get()
		if b != nil && b != starting {
			if text != b.text {
				applyMirrorEdit(b, []baseeditor.Edit{editorReplacement(b.text, text)})
			}
			return
		}
		draft.Set(text)
		pending = text
		if starting != nil {
			return
		}
		group := w.group.Get()
		b = w.newTab(group, w.newDocument(disk, disk.Path), false, false)
		starting = b
		w.tabUse++
		b.used = w.tabUse
		group.tabs.Update(func(tabs []*buffer) []*buffer { return append(slices.Clone(tabs), b) })
		if group.active.Get() == nil {
			w.setActiveTab(b)
		}
		w.warmTab(b, func() {
			if w.project.Get() == tree && slices.Contains(group.tabs.Get(), b) {
				applyMirrorEdit(b, []baseeditor.Edit{editorReplacement(b.text, pending)})
				w.enforceTabLimit(group)
			}
			starting = nil
		})
	}
	item := core.NewMemo(cx, selected)
	cx.Effect(func() {
		hit := item.Get()
		if hit.Path == disk.Path {
			cx.Post(func() {
				if !focused.Get() {
					at := baseeditor.Position(hit.Start)
					ref.SetSelections([]baseeditor.Selection{{Anchor: at, Head: at}})
					ref.RevealPosition(at, true)
				}
			})
		}
	})
	e := editor.Editor{Ref: ref, TestID: "todo.preview.editor", Label: tr.TodoPreview(), Value: value, Language: filepath.Base(disk.Path),
		FontFamily: codeFont, FontSize: bodySize, LineHeight: codeLine, Style: fill, OnChange: edit,
		OnFocus: func() { focused.Set(true) }, OnBlur: func() { focused.Set(false) },
		Decorations: func() []baseeditor.Decoration {
			hit := item.Get()
			if hit.Path == disk.Path {
				return todoDecorations(cx, []workspace.TODOItem{hit}, w.todoSettings.Get())
			}
			return nil
		}}
	// Keep the shared document's undo command above the embedded editor defaults.
	styled := e.Render(cx)
	view := styled.Render(cx).(core.View)
	for i, child := range view.Children {
		if input, ok := child.(core.Input); ok {
			change := input.OnCompositionChange
			input.OnCompositionChange = func(event core.Composition) {
				change(event)
				composing.Set(event.Composing)
			}
			view.Children[i] = input
			break
		}
	}
	view.Children = append(view.Children, core.Show{
		When: func() bool { return focused.Get() && !composing.Get() },
		Then: func(cx *core.Scope) core.Node {
			cx.OnKeyWith("mod+z", core.KeyOptions{When: core.KeyAlways}, func() { w.editorHistory(tab.Get(), baseeditor.Undo) })
			cx.OnKeyWith("mod+shift+z", core.KeyOptions{When: core.KeyAlways}, func() { w.editorHistory(tab.Get(), baseeditor.Redo) })
			return core.Group{}
		},
	})
	return view
}
