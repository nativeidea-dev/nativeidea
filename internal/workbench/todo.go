package workbench

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	todoPaneID     = "todo"
	todoToolID     = "toolwindow.todo"
	todoCurrentID  = "todo.showCurrentFile"
	todoRefreshID  = "todo.refresh"
	todoSettingsID = "editor.todo"
	todoLimit      = 5000
)

type todoTab int

const (
	todoProject todoTab = iota
	todoCurrent
	todoScope
	todoChanges
)

type todoFile struct {
	text  string
	items []workspace.TODOItem
}

type todoLive struct {
	settings workspace.TODOSettings
	files    map[string]todoFile
}

type projectTODO struct {
	used, scanning, limited *core.Signal[bool]
	refresh                 *core.Signal[uint64]
	tab                     *core.Signal[todoTab]
	scope                   *core.Signal[namedFindScope]
	message                 *core.Signal[string]
	selected                *core.Signal[string]
	collapsed               *core.Signal[[]string]
	hidden                  *core.Signal[[]string]
	selectedFilter          *core.Persisted[string]
	reviews                 *core.Signal[[]*commitTODOReview]
	activeReview            *core.Signal[*commitTODOReview]
	disk                    *core.Signal[map[string][]workspace.TODOItem]
	diskSettings            workspace.TODOSettings
	live                    *core.Signal[todoLive]

	ref base.TreeRef
}

func newProjectTODO(cx *core.Scope, canonical string) *projectTODO {
	return &projectTODO{
		used: core.NewSignal(cx, false), scanning: core.NewSignal(cx, false), limited: core.NewSignal(cx, false),
		refresh: core.NewSignal(cx, uint64(0)), tab: core.NewSignal(cx, todoProject), scope: core.NewSignal(cx, findProjectFiles),
		message: core.NewSignal(cx, ""), selected: core.NewSignal(cx, ""),
		collapsed: core.NewSignalFunc(cx, []string(nil), slices.Equal), hidden: core.NewSignalFunc(cx, []string(nil), slices.Equal),
		selectedFilter: core.NewPersisted(cx, "todoViewFilter:"+canonical, "", core.PersistOptions{}),
		reviews:        core.NewSignalFunc(cx, []*commitTODOReview(nil), slices.Equal),
		activeReview:   core.NewSignal(cx, (*commitTODOReview)(nil)),
		disk:           core.NewSignalFunc(cx, map[string][]workspace.TODOItem(nil), nil), live: core.NewSignalFunc(cx, todoLive{}, nil),
	}
}

func (todo *projectTODO) invalidate() {
	todo.refresh.Update(func(revision uint64) uint64 { return revision + 1 })
}

func (w *workbench) todoActions(projectRequired func(locales.Messages) string) actionCatalog {
	return actionCatalog{
		{id: todoToolID, label: locales.Messages.Todo, menu: locales.Messages.ViewMenu, reason: projectRequired, run: w.toggleTODO},
		{id: todoCurrentID, label: locales.Messages.TodoCurrentAction, menu: locales.Messages.ToolsMenu,
			reason: projectRequired, run: func() {
				tree := w.project.Get()
				tree.todo.tab.Set(todoCurrent)
				w.focusTODO(tree)
			}},
		{id: todoRefreshID, label: locales.Messages.TodoRefresh, menu: locales.Messages.ToolsMenu, reason: projectRequired, run: func() {
			todo := w.project.Get().todo
			todo.used.Set(true)
			todo.invalidate()
		}},
		{id: todoSettingsID, label: locales.Messages.TodoSettings, menu: locales.Messages.ToolsMenu,
			run: func() { w.showSettingsPage(todoSettingsID) }},
	}
}

func (w *workbench) toggleTODO() {
	tree := w.project.Get()
	if w.hideFocusedDock(tree, todoPaneID) {
		return
	}
	w.focusTODO(tree)
}

func (w *workbench) focusTODO(tree *projectTree) {
	tree.todo.used.Set(true)
	tree.docks.show(todoPaneID)
	w.cx.Post(tree.todo.ref.Focus)
}

func (w *workbench) watchTODOs(cx *core.Scope, tree *projectTree) {
	todo := tree.todo
	settings := core.NewMemoFunc(cx, w.todoSettings.Get, sameTODOScanSettings)
	cx.Effect(func() {
		if !todo.used.Get() {
			return
		}
		todo.refresh.Get()
		patterns := settings.Get()
		if !sameTODOScanSettings(todo.diskSettings, patterns) {
			todo.disk.Set(nil)
			todo.diskSettings = patterns
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		todo.scanning.Set(true)
		todo.message.Set("")
		go func() {
			files, limited, err := tree.root.ScanTODOs(ctx, workspace.NewTODOScanner(patterns), todoLimit)
			cx.Post(func() {
				if ctx.Err() != nil {
					return
				}
				todo.scanning.Set(false)
				todo.disk.Set(files)
				todo.limited.Set(limited)
				if err != nil {
					todo.message.Set(locales.TodoScanFailed(cx, w.reason(err)))
				}
			})
		}()
	})
	drafts := core.NewMemoFunc(cx, func() map[string]string { return w.draftOverlaysFor(tree) }, maps.Equal)
	cx.Effect(func() {
		texts, patterns := drafts.Get(), settings.Get()
		previous := todo.live.GetUntracked()
		if len(texts) == 0 {
			todo.live.Set(todoLive{})
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		cx.AfterFunc(100*time.Millisecond, func() {
			go func() {
				scanner := workspace.NewTODOScanner(patterns)
				result := make(map[string]todoFile, len(texts))
				reuse := sameTODOScanSettings(previous.settings, patterns)
				for name, text := range texts {
					if cached, ok := previous.files[name]; reuse && ok && cached.text == text {
						result[name] = cached
					} else {
						result[name] = todoFile{text: text, items: scanner.Scan(ctx, name, text, todoLimit)}
					}
					if ctx.Err() != nil {
						return
					}
				}
				cx.Post(func() {
					if ctx.Err() == nil {
						todo.live.Set(todoLive{settings: patterns, files: result})
					}
				})
			}()
		})
	})
}

func sameTODOScanSettings(a, b workspace.TODOSettings) bool {
	return a.Case == b.Case && a.CommentsOnly == b.CommentsOnly && slices.Equal(a.Keywords, b.Keywords)
}

// A nil set means the saved filter is missing or Show All is selected.
func todoFilterKeywords(settings workspace.TODOSettings, id string) map[string]bool {
	for _, filter := range settings.Filters {
		if filter.ID == id {
			keywords := make(map[string]bool, len(filter.PatternIDs))
			for _, pattern := range settings.Patterns {
				if pattern.Enabled && pattern.Keyword != "" && slices.Contains(filter.PatternIDs, pattern.ID) {
					keywords[pattern.Keyword] = true
				}
			}
			return keywords
		}
	}
	return nil
}

func todoPersistOptions() core.PersistOptions {
	return core.PersistOptions{Version: 2, Migrate: func(_ int, data json.RawMessage) (json.RawMessage, error) {
		var settings workspace.TODOSettings
		if err := json.Unmarshal(data, &settings); err != nil {
			return nil, err
		}
		legacyColors := map[string]string{
			"var(--info)":           workspace.TODOColorInfo,
			"var(--danger)":         workspace.TODOColorDanger,
			"var(--warning)":        workspace.TODOColorWarning,
			"var(--success)":        workspace.TODOColorSuccess,
			"var(--syn-annotation)": workspace.TODOColorAnnotation,
			"var(--fg-muted)":       workspace.TODOColorMuted,
		}
		for i, pattern := range settings.Patterns {
			if color := legacyColors[pattern.Color]; color != "" {
				settings.Patterns[i].Color = color
			}
		}
		return json.Marshal(workspace.NormalizeTODOSettings(settings))
	}}
}

func (w *workbench) editorTODOs(cx *core.Scope, b *buffer) []editor.Decoration {
	tree := w.bufferProjectTree(b)
	if tree == nil {
		return nil
	}
	live := tree.todo.live.Get()
	file := live.files[b.path.Get()]
	if len(file.items) == 0 {
		return nil
	}
	settings := w.todoSettings.Get()
	if !sameTODOScanSettings(live.settings, settings) {
		return nil
	}
	return todoDecorations(cx, file.items, settings)
}

func todoDecorations(cx *core.Scope, items []workspace.TODOItem, settings workspace.TODOSettings) []editor.Decoration {
	var decorations []editor.Decoration
	for i, item := range items {
		ink := todoPatternColor(cx, workspace.TODOColorForKeyword(settings, item.Keyword))
		start, keywordEnd, end := editor.Position(item.Start), editor.Position(item.KeywordEnd), editor.Position(item.End)
		if i+1 < len(items) && items[i+1].Start.Line == item.Start.Line {
			end = editor.Position(items[i+1].Start)
		}
		decorations = append(decorations,
			editor.Decoration{Range: editor.Range{Start: start, End: keywordEnd}, Style: core.Style{Color: ink, FontWeight: 700}},
			editor.Decoration{Range: editor.Range{Start: keywordEnd, End: end}, Style: core.Style{Color: ink, FontStyle: core.FontStyleItalic}},
		)
	}
	return decorations
}

func todoPatternColor(cx *core.Scope, token string) core.Color {
	p := cx.Palette()
	if color, ok := p.Color(token); ok {
		return color
	}
	return p.TextMuted
}

type todoResults struct {
	groups []base.TreeItem
	items  map[string]workspace.TODOItem
	order  []string
}

func (w *workbench) projectTODOCount(tree *projectTree) int {
	if tree == nil || tree.todo == nil {
		return 0
	}
	todo := tree.todo
	disk := todo.disk.Get()
	drafts := w.draftOverlays()
	live := todo.live.Get()
	liveCurrent := sameTODOScanSettings(live.settings, w.todoSettings.Get())
	total := 0
	for path, list := range disk {
		if liveCurrent {
			if text, ok := drafts[path]; ok {
				if file, ok := live.files[path]; ok && file.text == text {
					continue
				}
			}
		}
		total += len(list)
	}
	if liveCurrent {
		for path, text := range drafts {
			if file, ok := live.files[path]; ok && file.text == text {
				total += len(file.items)
			}
		}
	}
	return total
}

func (w *workbench) todoResults(tree *projectTree) *todoResults {
	todo := tree.todo
	items := maps.Clone(todo.disk.Get())
	if items == nil {
		items = make(map[string][]workspace.TODOItem)
	}
	drafts := w.draftOverlaysFor(tree)
	live := todo.live.Get()
	liveCurrent := sameTODOScanSettings(live.settings, w.todoSettings.Get())
	for path, text := range drafts {
		if file, ok := live.files[path]; liveCurrent && ok && file.text == text {
			items[path] = file.items
		}
	}
	var current string
	if w.project.Get() == tree {
		if b := w.active.Get(); b != nil {
			current = b.path.Get()
		}
	}
	tab, scope := todo.tab.Get(), todo.scope.Get()
	changed := make(map[string]bool)
	if tab == todoChanges {
		if status := tree.git.status.Get(); status != nil {
			for _, change := range status.Changes {
				changed[change.Path] = !change.Untracked()
			}
		}
	}
	hidden := todo.hidden.Get()
	filterKeywords := todoFilterKeywords(w.todoSettings.Get(), todo.selectedFilter.Get())
	r := &todoResults{items: make(map[string]workspace.TODOItem)}
	for _, path := range slices.Sorted(maps.Keys(items)) {
		if tab == todoCurrent && path != current || tab == todoChanges && !changed[path] {
			continue
		}
		if tab == todoScope {
			test := strings.HasSuffix(path, "_test.go")
			_, open := drafts[path]
			if scope == findTests && !test || scope == findProduction && test || scope == findOpenFiles && !open {
				continue
			}
		}
		file := base.TreeItem{ID: path}
		for _, item := range items[path] {
			if filterKeywords != nil && !filterKeywords[item.Keyword] || filterKeywords == nil && slices.Contains(hidden, item.Keyword) {
				continue
			}
			key := path + "\x00" + strconv.Itoa(item.Start.Line) + ":" + strconv.Itoa(item.Start.Column)
			r.items[key] = item
			r.order = append(r.order, key)
			file.Children = append(file.Children, base.TreeItem{ID: key, Label: item.Text})
		}
		if len(file.Children) != 0 {
			r.groups = append(r.groups, file)
		}
	}
	return r
}
