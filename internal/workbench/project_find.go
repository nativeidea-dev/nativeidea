package workbench

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	findInFilesID      = "find.inPath"
	findDockID         = "toolwindow.find"
	findOpenInWindowID = "find.openInWindow"
)

type findScope uint8

const (
	findProject findScope = iota
	findModule
	findDirectory
	findNamed
)

type namedFindScope uint8

const (
	findProjectFiles namedFindScope = iota
	findProduction
	findTests
	findOpenFiles
	findRecentFiles
)

type projectFind struct {
	project                                *projectTree
	invoker                                *core.Ref
	pane                                   string
	query                                  *core.Signal[workspace.TextQuery]
	scope                                  *core.Signal[findScope]
	directory, module, mask                *core.Signal[string]
	named                                  *core.Signal[namedFindScope]
	maskEnabled, pinned, newTab, composing *core.Signal[bool]
	modules                                *core.Signal[[]string]
	results                                *findResults
	queryRef, listRef                      core.Ref
	replaceRef                             core.Ref
	onClose                                func()
}

type findResults struct {
	query            workspace.ProjectTextQuery
	rows             *core.Signal[[]workspace.TextHit]
	message          *core.Signal[string]
	running, limited *core.Signal[bool]
	selection        *base.Selection
	dockTitle        string
	source           *buffer
	sourceScope      editor.Range
	reload           *core.Signal[uint64]
	usageExpanded    *core.Signal[usageExpansionState]
	usageSelected    *core.Signal[string]
	replacement      *projectReplacement
	usages           *goUsageQuery
	extraUsages      []workspace.SourceLocation
	endpointUsages   *endpointUsageQuery
}

type usageExpansionState struct {
	ids         []string
	initialized bool
}

type findDock struct {
	tabs   *core.Signal[[]*findResults]
	active *core.Signal[*findResults]

	ref core.Ref
}

func newFindResults(cx *core.Scope) *findResults {
	return &findResults{
		rows: core.NewSignalFunc(cx, []workspace.TextHit(nil), nil), message: core.NewSignal(cx, ""),
		running: core.NewSignal(cx, false), limited: core.NewSignal(cx, false),
		selection: base.NewSelection(cx, false), reload: core.NewSignal(cx, uint64(0)),
	}
}

func newFindDock(cx *core.Scope) *findDock {
	return &findDock{
		tabs: core.NewSignalFunc(cx, []*findResults(nil), nil), active: core.NewSignal(cx, (*findResults)(nil)),
	}
}

func (w *workbench) findProjectActions(projectRequired func(locales.Messages) string) actionCatalog {
	findKey := "alt+3"
	if w.cx.Env().OS() == core.OSMacOS {
		findKey = "mod+3"
	}
	return actionCatalog{
		{id: findInFilesID, label: locales.Messages.FindInFiles, menu: locales.Messages.EditMenu,
			shortcut: "mod+shift+f", keyWhen: core.KeyAlways, reason: projectRequired, run: func() { w.showProjectFind("", false) }},
		{id: replaceInFilesID, label: locales.Messages.ReplaceInFiles, menu: locales.Messages.EditMenu,
			shortcut: "mod+shift+r", keyWhen: core.KeyAlways, reason: projectRequired, run: func() { w.showProjectFind("", true) }},
		{id: findDockID, label: locales.Messages.FindMenu, menu: locales.Messages.ViewMenu, shortcut: findKey, keyWhen: core.KeyAlways,
			reason: projectRequired, run: w.toggleFindDock},
		{id: findOpenInWindowID, label: locales.Messages.OpenFindResults, menu: locales.Messages.EditMenu,
			shortcut: "alt+f7", keyWhen: core.KeyAlways, editorOnly: true,
			reason: func(tr locales.Messages) string {
				if b := w.active.Get(); b != nil && b.find.open.Get() && !b.find.composing.Get() {
					if r := validEditorFind(b); r != nil && len(r.matches) > 0 {
						return ""
					}
				}
				return tr.NoTextMatches()
			}, run: w.exportEditorFind},
	}
}

func (w *workbench) showProjectFind(directory string, replace bool) {
	tree := w.project.Get()
	if tree == nil || w.projectFind != nil {
		return
	}
	cx := w.cx
	query := w.lastFindQuery
	if b := w.active.Get(); b != nil && w.pane.Get() == "editor" {
		if selected := b.ref.SelectedText(); selected != "" && core.UTF16Len(selected) < 10000 {
			query.Text = selected
			query.Regex = false
		}
	}
	scope := findProject
	if directory != "" {
		scope = findDirectory
	}
	find := &projectFind{
		project: tree, invoker: core.FocusedRef(cx), pane: w.pane.Get(), results: newFindResults(cx),
		query: core.NewSignal(cx, query), scope: core.NewSignal(cx, scope),
		directory: core.NewSignal(cx, directory), module: core.NewSignal(cx, "."),
		mask: core.NewSignal(cx, ""), named: core.NewSignal(cx, findProjectFiles),
		maskEnabled: core.NewSignal(cx, false), pinned: core.NewSignal(cx, false),
		newTab: core.NewSignal(cx, false), composing: core.NewSignal(cx, false),
		modules: core.NewSignalFunc(cx, []string{"."}, slices.Equal[[]string]),
	}
	if replace {
		find.results.replacement = newProjectReplacement(cx)
		find.results.selection = base.NewSelection(cx, true)
	}
	w.projectFind = find
	w.openDialog.Set(findInFilesID)
	cx.Post(func() {
		if w.projectFind == find && w.openDialog.Get() == findInFilesID {
			find.queryRef.Focus()
			find.queryRef.SetSelection(0, core.UTF16Len(query.Text))
		}
	})
}

func (w *workbench) dismissProjectFind(onClose func()) {
	find := w.projectFind
	if find == nil || w.openDialog.Get() != findInFilesID {
		return
	}
	find.onClose = onClose
	if rep := find.results.replacement; rep != nil {
		if run := rep.run.Get(); run != nil {
			run.cancel()
		}
	}
	if w.project.Get() == find.project {
		w.lastFindQuery = find.query.Get()
		var replacement *string
		if rep := find.results.replacement; rep != nil {
			value := rep.text.Get()
			replacement = &value
		}
		w.rememberSearch(w.lastFindQuery.Text, replacement)
	}
	w.openDialog.Set("")
}

func (w *workbench) draftOverlays() map[string]string {
	return w.draftOverlaysFromBuffers(w.allTabs())
}

func (w *workbench) draftOverlaysFor(tree *projectTree) map[string]string {
	return w.draftOverlaysFromBuffers(w.projectTreeBuffers(tree))
}

func (w *workbench) draftOverlaysFromBuffers(buffers []*buffer) map[string]string {
	texts := make(map[string]string)
	for _, b := range buffers {
		if name := b.path.Get(); filepath.IsLocal(name) && b.disk != nil && b.disk.Kind == workspace.TextFile && !b.disk.ReadOnly {
			b.version.Get()
			texts[name] = b.text
		}
	}
	return texts
}

func (w *workbench) watchProjectFind(cx *core.Scope, find *projectFind) {
	cx.Effect(func() {
		if find.scope.Get() != findModule {
			return
		}
		ctx, root := cx.Context(), find.project.root
		go func() {
			entries, err := root.FileIndex(ctx)
			if err != nil {
				return
			}
			var modules []string
			for _, entry := range entries {
				if !entry.Directory && filepath.Base(entry.Path) == "go.mod" {
					modules = append(modules, filepath.Dir(entry.Path))
				}
			}
			if len(modules) == 0 {
				modules = []string{"."}
			}
			cx.Post(func() {
				if ctx.Err() == nil && w.project.Get() == find.project {
					find.modules.Set(modules)
					if !slices.Contains(modules, find.module.Get()) {
						find.module.Set(modules[0])
					}
				}
			})
		}()
	})
	cx.Effect(func() {
		if w.project.Get() != find.project || w.openDialog.Get() != findInFilesID {
			return
		}
		r := find.results
		if r.replacement != nil && r.replacement.run.Get() != nil {
			return
		}
		r.reload.Get()
		query := workspace.ProjectTextQuery{TextQuery: find.query.Get()}
		if find.maskEnabled.Get() {
			query.Mask = find.mask.Get()
		}
		overlays := w.draftOverlays()
		switch find.scope.Get() {
		case findModule:
			query.Directory = find.module.Get()
		case findDirectory:
			query.Directory = relativeSearchDirectory(find.project.root.Path, find.directory.Get())
		case findNamed:
			switch find.named.Get() {
			case findOpenFiles:
				query.Paths = make([]string, 0, len(overlays))
				for name := range overlays {
					query.Paths = append(query.Paths, name)
				}
				slices.Sort(query.Paths)
			case findRecentFiles:
				query.Paths = []string{}
				for _, location := range find.project.navigation.Get().places {
					if !slices.Contains(query.Paths, location.path) {
						query.Paths = append(query.Paths, location.path)
					}
				}
			case findTests:
				query.OnlyTests = true
			case findProduction:
				query.ExcludeTests = true
			}
		}
		ctx := cx.Context()
		w.resetFindResults(r, query)
		if query.Text == "" {
			return
		}
		r.running.Set(true)
		cx.AfterFunc(150*time.Millisecond, func() { w.startTextSearch(cx, ctx, find.project, r, query, overlays, 2000) })
	})
}

func relativeSearchDirectory(root, display string) string {
	dir := filepath.Clean(strings.TrimSpace(display))
	if filepath.IsAbs(dir) {
		if rel, err := filepath.Rel(root, dir); err == nil {
			return rel
		}
	}
	return dir
}

func (w *workbench) resetFindResults(r *findResults, query workspace.ProjectTextQuery) {
	if r.replacement != nil && (r.query.TextQuery != query.TextQuery || r.query.Directory != query.Directory ||
		r.query.Mask != query.Mask || r.query.OnlyTests != query.OnlyTests || r.query.ExcludeTests != query.ExcludeTests ||
		!slices.Equal(r.query.Paths, query.Paths) || (r.query.Paths == nil) != (query.Paths == nil)) {
		r.replacement.excluded.Set(nil)
	}
	r.query = query
	r.rows.Set(nil)
	r.running.Set(false)
	r.limited.Set(false)
	r.message.Set("")
	r.selection.Clear()
	r.selection.SetCursor(nil)
}

func (w *workbench) startTextSearch(cx *core.Scope, ctx context.Context, tree *projectTree, results *findResults,
	query workspace.ProjectTextQuery, overlays map[string]string, limit int) {
	publish := func(rows []workspace.TextHit, done, limited bool, err error) {
		cx.Post(func() {
			if ctx.Err() != nil || tree.ctx.Err() != nil || w.project.Get() != tree {
				return
			}
			if len(rows) > 0 {
				current := results.rows.Get()
				results.rows.Set(append(current, rows...))
				if len(current) == 0 {
					results.selection.Set(0)
				}
			}
			if done {
				results.running.Set(false)
				results.limited.Set(limited)
				results.message.Set(w.searchError(err))
			}
		})
	}
	go func() {
		var batch []workspace.TextHit
		nextPost := time.Now()
		limited, err := tree.root.SearchText(ctx, query, overlays, limit, func(rows []workspace.TextHit) {
			batch = append(batch, rows...)
			if len(batch) >= 100 || time.Now().After(nextPost) {
				publish(batch, false, false, nil)
				batch = nil
				nextPost = time.Now().Add(20 * time.Millisecond)
			}
		})
		publish(batch, true, limited, err)
	}()
}

func (w *workbench) searchError(err error) string {
	tr := locales.For(w.cx)
	switch {
	case err == nil:
		return ""
	case errors.Is(err, workspace.ErrSearchPattern):
		return tr.InvalidRegularExpression()
	case errors.Is(err, workspace.ErrSearchMask):
		return tr.InvalidFileMask()
	case errors.Is(err, workspace.ErrSearchDirectory):
		return tr.InvalidSearchDirectory()
	case errors.Is(err, workspace.ErrSearchTimeout):
		return tr.SearchTimedOut()
	default:
		return tr.FileSearchFailed(w.reason(err))
	}
}

func (r *findResults) selectedHit() (workspace.TextHit, bool) {
	index, ok := r.selection.Cursor().(int)
	rows := r.rows.Get()
	if !ok || index < 0 || index >= len(rows) {
		return workspace.TextHit{}, false
	}
	return rows[index], true
}

func (w *workbench) openTextHit(tree *projectTree, hit workspace.TextHit) {
	if w.project.Get() != tree {
		return
	}
	at := editor.Position(hit.Start)
	w.openEditor(tree.root, hit.Path, editorOpening{position: &at})
}

func (w *workbench) toggleFindDock() {
	tree := w.project.Get()
	if tree == nil {
		return
	}
	if w.hideFocusedDock(tree, findPaneID) {
		return
	}
	tree.docks.show(findPaneID)
	w.focusDock(tree, findPaneID, tree.find.ref.Focus)
}

func (w *workbench) addFindTab(tree *projectTree, results *findResults, newTab bool) {
	if w.project.Get() != tree {
		return
	}
	dock := tree.find
	tabs := slices.Clone(dock.tabs.Get())
	if i := slices.Index(tabs, dock.active.Get()); i >= 0 && !newTab {
		tabs[i] = results
	} else {
		tabs = append(tabs, results)
	}
	dock.tabs.Set(tabs)
	dock.active.Set(results)
	tree.docks.show(findPaneID)
	w.cx.Post(dock.ref.Focus)
}

func (w *workbench) exportProjectFind(find *projectFind) {
	query := find.results.query
	if query.Text == "" || find.results.message.Get() != "" {
		return
	}
	w.dismissProjectFind(func() {
		result := newFindResults(w.cx)
		result.query, result.dockTitle = query, query.Text
		if rep := find.results.replacement; rep != nil {
			result.replacement = newProjectReplacement(w.cx)
			result.selection = base.NewSelection(w.cx, true)
			result.replacement.text.Set(rep.text.Get())
			result.replacement.preserve.Set(rep.preserve.Get())
			result.replacement.preview.Set(rep.preview.Get())
			result.replacement.excluded.Set(rep.excluded.Get())
		}
		w.addFindTab(find.project, result, find.newTab.Get())
	})
}

func (w *workbench) exportEditorFind() {
	b, tree := w.active.Get(), w.project.Get()
	if b == nil || tree == nil {
		return
	}
	search := validEditorFind(b)
	if search == nil || len(search.matches) == 0 {
		return
	}
	w.rememberEditorSearch(b, false)
	result := newFindResults(w.cx)
	result.query = workspace.ProjectTextQuery{TextQuery: search.query, Paths: []string{b.path.Get()}}
	result.dockTitle, result.source, result.sourceScope = search.query.Text, b, b.find.scope.Get()
	w.addFindTab(tree, result, true)
}

func (w *workbench) watchFindDockTab(cx *core.Scope, tree *projectTree, r *findResults) {
	if r.usages != nil {
		w.watchGoUsages(cx, tree, r)
		return
	}
	if r.endpointUsages != nil {
		w.watchEndpointUsages(cx, tree, r)
		return
	}
	query := r.query
	cx.Effect(func() {
		if r.replacement != nil && r.replacement.run.Get() != nil {
			return
		}
		r.reload.Get()
		ctx := cx.Context()
		w.resetFindResults(r, query)
		r.running.Set(true)
		if r.source == nil {
			w.startTextSearch(cx, ctx, tree, r, query, w.draftOverlays(), 10000)
			return
		}
		b := r.source
		b.version.Get()
		text, name, scope := b.text, b.path.Get(), r.sourceScope
		go func() {
			matcher, err := workspace.CompileTextQuery(query.TextQuery)
			var hits []workspace.TextHit
			if err == nil {
				index := workspace.IndexText(text)
				var within *workspace.ByteRange
				if scope.Start != scope.End {
					within = &workspace.ByteRange{Start: index.Offset(workspace.Position(scope.Start)), End: index.Offset(workspace.Position(scope.End))}
				}
				var matches []workspace.TextMatch
				matches, err = matcher.FindFile(ctx, text, name, within, 10001)
				for _, match := range matches {
					if ctx.Err() != nil {
						return
					}
					hits = append(hits, index.Hit(name, match))
				}
			}
			cx.Post(func() {
				if ctx.Err() != nil || tree != w.project.Get() {
					return
				}
				r.running.Set(false)
				r.message.Set(w.searchError(err))
				r.rows.Set(hits[:min(len(hits), 10000)])
				r.limited.Set(len(hits) > 10000)
				if len(hits) > 0 {
					r.selection.Set(0)
				}
			})
		}()
	})
}
