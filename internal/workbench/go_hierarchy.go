package workbench

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/gols"
	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const hierarchyRootID = "root"

type goHierarchies struct {
	tabs      *core.Signal[[]*goHierarchyTab]
	active    *core.Signal[*goHierarchyTab]
	nextID    uint64
	mode      gols.HierarchyMode
	direction gols.HierarchyDirection
}

type goHierarchyTab struct {
	id       uint64
	mode     gols.HierarchyMode
	path     string
	language string
	position workspace.Position
	pinned   *core.Signal[bool]
	state    *core.Signal[goHierarchyState]
	expanded *core.Signal[[]string]
	selected *core.Signal[string]

	request context.Context
	cancel  context.CancelFunc
}

type goHierarchyState struct {
	direction gols.HierarchyDirection
	nodes     map[string]goHierarchyNode
	message   string
	loading   bool
}

type goHierarchyNode struct {
	item        gols.HierarchyItem
	lspCallItem *lsp.CallHierarchyItem
	lspTypeItem *lsp.TypeHierarchyItem
	callRanges  []gols.Range
	children    []string // nil until requested
	ancestors   []string
	recursive   bool
	loading     bool
	failure     string
}

func newGoHierarchies(cx *core.Scope) *goHierarchies {
	return &goHierarchies{
		tabs:   core.NewSignalFunc(cx, []*goHierarchyTab(nil), slices.Equal),
		active: core.NewSignal(cx, (*goHierarchyTab)(nil)),
		mode:   gols.CallHierarchy, direction: gols.HierarchyIncoming,
	}
}

func hierarchyKey(item gols.HierarchyItem) string {
	position := item.SelectionRange.Start
	return fmt.Sprintf("%s:%d:%d:%s", item.Path, position.Line, position.Character, item.Name)
}

func (state *goHierarchyState) setChildren(id string, entries []gols.HierarchyEntry) {
	parent := state.nodes[id]
	parent.children = make([]string, 0, len(entries))
	parent.loading = false
	parent.failure = ""
	for _, entry := range entries {
		key := hierarchyKey(entry.Item)
		childID := id + "/" + key
		if _, exists := state.nodes[childID]; exists {
			continue
		}
		state.nodes[childID] = goHierarchyNode{
			item: entry.Item, callRanges: entry.CallRanges,
			ancestors: append(slices.Clone(parent.ancestors), key),
			recursive: slices.Contains(parent.ancestors, key),
		}
		parent.children = append(parent.children, childID)
	}
	state.nodes[id] = parent
}

func (w *workbench) showGoHierarchy(mode gols.HierarchyMode) {
	tree, source := w.project.Get(), w.active.Get()
	if tree == nil || source == nil || tree.tools == nil {
		return
	}
	hierarchy := tree.hierarchy
	current := hierarchy.active.Get()
	direction := hierarchy.direction
	if hierarchy.mode != mode {
		direction = gols.HierarchyIncoming
		if mode == gols.TypeHierarchy {
			direction = gols.HierarchyOutgoing
		}
	}
	hierarchy.mode, hierarchy.direction = mode, direction
	hierarchy.nextID++
	tab := &goHierarchyTab{
		id: hierarchy.nextID, mode: mode, path: source.path.Get(),
		language: source.fileType,
		position: workspace.Position(source.caret.Get()),
		pinned:   core.NewSignal(w.cx, false),
		state:    core.NewSignalFunc(w.cx, goHierarchyState{}, nil),
		expanded: core.NewSignalFunc(w.cx, []string{hierarchyRootID}, slices.Equal),
		selected: core.NewSignal(w.cx, ""),
	}
	tabs := slices.Clone(hierarchy.tabs.Get())
	if current != nil && !current.pinned.Get() {
		if current.cancel != nil {
			current.cancel()
		}
		tabs[slices.Index(tabs, current)] = tab
	} else {
		tabs = append(tabs, tab)
	}
	w.cx.Batch(func() {
		hierarchy.tabs.Set(tabs)
		hierarchy.active.Set(tab)
		w.loadGoHierarchy(tree, tab, direction)
		tree.docks.show(hierarchyPaneID)
	})
	w.focusDock(tree, hierarchyPaneID, tree.docks.contentRefs[hierarchyPaneID].Focus)
}

func (w *workbench) closeHierarchyTabs(tree *projectTree, close func(*goHierarchyTab) bool) {
	hierarchy := tree.hierarchy
	tabs := slices.Clone(hierarchy.tabs.Get())
	current := hierarchy.active.Get()
	index := slices.Index(tabs, current)
	tabs = slices.DeleteFunc(tabs, func(tab *goHierarchyTab) bool {
		if close(tab) {
			if tab.cancel != nil {
				tab.cancel()
			}
			return true
		}
		return false
	})
	w.cx.Batch(func() {
		hierarchy.tabs.Set(tabs)
		if len(tabs) == 0 {
			hierarchy.active.Set(nil)
			w.removeDockButton(tree, hierarchyPaneID)
		} else if !slices.Contains(tabs, current) {
			next := tabs[max(0, min(index, len(tabs)-1))]
			hierarchy.active.Set(next)
			hierarchy.mode, hierarchy.direction = next.mode, next.state.Get().direction
		}
	})
}

func (w *workbench) loadGoHierarchy(tree *projectTree, tab *goHierarchyTab, direction gols.HierarchyDirection) {
	if tab.cancel != nil {
		tab.cancel()
		tab.request, tab.cancel = nil, nil
	}
	tab.state.Set(goHierarchyState{direction: direction})
	tab.expanded.Set([]string{hierarchyRootID})
	tab.selected.Set("")
	if tree.tools == nil {
		tab.state.Set(goHierarchyState{direction: direction, message: locales.For(w.cx).ProjectRestricted()})
		return
	}
	if !goFile(tab.path) && tab.language != "" {
		w.loadLSPHierarchy(tree, tab, direction)
		return
	}
	parent, stop := context.WithCancel(tree.tools)
	tab.request, tab.cancel = parent, stop
	tab.state.Set(goHierarchyState{direction: direction, loading: true})
	snapshot, session := w.goDocuments(tree), w.startGoSession(tree)
	path, position := tab.path, tab.position
	go func() {
		ctx, cancel := context.WithTimeout(parent, 25*time.Second)
		defer cancel()
		client, err := session.wait(ctx)
		if err == nil {
			err = snapshot.sync(ctx, client)
		}
		var root *gols.HierarchyItem
		var entries []gols.HierarchyEntry
		if err == nil {
			root, err = client.PrepareHierarchy(ctx, path, position, tab.mode)
		}
		if err == nil && root == nil {
			source, open := snapshot.files[path]
			if !open {
				if doc, readErr := tree.root.OpenDocument(path); readErr == nil {
					source = doc.Text
				}
			}
			if symbol, ok := enclosingGoHierarchySymbol(source, position, tab.mode); ok && symbol.NameAt != position {
				root, err = client.PrepareHierarchy(ctx, path, symbol.NameAt, tab.mode)
			}
		}
		if err == nil && root != nil {
			entries, err = client.HierarchyChildren(ctx, *root, tab.mode, direction)
		}
		w.cx.Post(func() {
			if w.project.Get() != tree || tab.request != parent || !slices.Contains(tree.hierarchy.tabs.Get(), tab) {
				return
			}
			tr := locales.For(w.cx)
			state := goHierarchyState{direction: direction}
			switch {
			case !w.goHierarchyDraftsCurrent(snapshot):
				state.message = tr.HierarchyChanged()
			case err != nil:
				state.message = w.goLanguageError(tr, err)
			case root == nil:
				state.message = tr.HierarchyNoTarget()
			default:
				tab.path, tab.position = root.Path, gols.WorkbenchPosition(root.SelectionRange.Start)
				state.nodes = map[string]goHierarchyNode{hierarchyRootID: {item: *root, ancestors: []string{hierarchyKey(*root)}}}
				state.setChildren(hierarchyRootID, entries)
			}
			tab.state.Set(state)
			if len(state.nodes) > 0 && tab.mode == gols.TypeHierarchy {
				w.prefetchTypeHierarchy(tree, tab, hierarchyRootID)
			}
		})
	}()
}

func (w *workbench) goHierarchyDraftsCurrent(snapshot goSnapshot) bool {
	for _, tab := range w.allTabs() {
		path := tab.path.Get()
		if !goFile(path) {
			continue
		}
		previous, existed := snapshot.files[path]
		if existed && previous != tab.text || !existed && tab.dirty.Get() {
			return false
		}
	}
	return true
}

func enclosingGoHierarchySymbol(text string, position workspace.Position, mode gols.HierarchyMode) (workspace.Symbol, bool) {
	outline := workspace.Outline("go", text)
	var find func([]workspace.Symbol) (workspace.Symbol, bool)
	find = func(symbols []workspace.Symbol) (workspace.Symbol, bool) {
		for _, symbol := range symbols {
			if comparePosition(editor.Position(position), editor.Position(symbol.Start)) < 0 ||
				comparePosition(editor.Position(position), editor.Position(symbol.End)) > 0 {
				continue
			}
			if nested, ok := find(symbol.Children); ok {
				return nested, true
			}
			if mode == gols.TypeHierarchy && symbol.Kind == workspace.SymbolType ||
				mode == gols.CallHierarchy && (symbol.Kind == workspace.SymbolFunction || symbol.Kind == workspace.SymbolMethod) {
				return symbol, true
			}
		}
		return workspace.Symbol{}, false
	}
	return find(outline.Symbols)
}

func (w *workbench) loadGoHierarchyChildren(tree *projectTree, tab *goHierarchyTab, id string) {
	state := tab.state.Get()
	node, ok := state.nodes[id]
	parent := tab.request
	if !ok || node.loading || node.recursive || node.children != nil || parent == nil || parent.Err() != nil {
		return
	}
	if !goFile(tab.path) && tab.language != "" {
		w.loadLSPHierarchyChildren(tree, tab, id)
		return
	}
	node.loading, node.failure = true, ""
	state.nodes = maps.Clone(state.nodes)
	state.nodes[id] = node
	tab.state.Set(state)
	snapshot, session := w.goDocuments(tree), w.startGoSession(tree)
	direction := state.direction
	go func() {
		ctx, cancel := context.WithTimeout(parent, 25*time.Second)
		defer cancel()
		client, err := session.wait(ctx)
		if err == nil {
			err = snapshot.sync(ctx, client)
		}
		var entries []gols.HierarchyEntry
		if err == nil {
			entries, err = client.HierarchyChildren(ctx, node.item, tab.mode, direction)
		}
		w.cx.Post(func() {
			if w.project.Get() != tree || tab.request != parent || !slices.Contains(tree.hierarchy.tabs.Get(), tab) {
				return
			}
			current := tab.state.Get()
			current.nodes = maps.Clone(current.nodes)
			node.loading = false
			if !w.goHierarchyDraftsCurrent(snapshot) {
				node.failure = locales.For(w.cx).HierarchyChanged()
			} else if err != nil {
				node.failure = w.goLanguageError(locales.For(w.cx), err)
			}
			current.nodes[id] = node
			if node.failure == "" {
				current.setChildren(id, entries)
			}
			tab.state.Set(current)
			if tab.mode == gols.TypeHierarchy && slices.Contains(tab.expanded.Get(), id) {
				w.prefetchTypeHierarchy(tree, tab, id)
			}
		})
	}()
}

func (w *workbench) prefetchTypeHierarchy(tree *projectTree, tab *goHierarchyTab, id string) {
	for i, child := range tab.state.Get().nodes[id].children {
		// Keep look-ahead bounded on interfaces with many implementers.
		if i == 16 {
			break
		}
		node := tab.state.Get().nodes[child]
		if node.failure == "" {
			w.loadGoHierarchyChildren(tree, tab, child)
		}
	}
}

func (w *workbench) openGoHierarchyNode(tree *projectTree, tab *goHierarchyTab, id string, focus bool) {
	state := tab.state.Get()
	node, ok := state.nodes[id]
	if !ok {
		return
	}
	at := node.item.SelectionRange.Start
	if tab.mode == gols.CallHierarchy && state.direction == gols.HierarchyIncoming && len(node.callRanges) > 0 {
		at = node.callRanges[0].Start
	}
	position := editor.Position(gols.WorkbenchPosition(at))
	w.openEditor(tree.root, node.item.Path, editorOpening{position: &position, preview: !focus, keepFocus: !focus})
}

func (w *workbench) lspCallItemToGo(tree *projectTree, item lsp.CallHierarchyItem) gols.HierarchyItem {
	targetPath, _ := w.lspURIToPath(tree, item.URI)
	return gols.HierarchyItem{
		Name:   item.Name,
		Detail: item.Detail,
		Kind:   item.Kind,
		Path:   targetPath,
		Range: gols.Range{
			Start: gols.Position{Line: item.Range.Start.Line, Character: item.Range.Start.Character},
			End:   gols.Position{Line: item.Range.End.Line, Character: item.Range.End.Character},
		},
		SelectionRange: gols.Range{
			Start: gols.Position{Line: item.SelectionRange.Start.Line, Character: item.SelectionRange.Start.Character},
			End:   gols.Position{Line: item.SelectionRange.End.Line, Character: item.SelectionRange.End.Character},
		},
	}
}

func (w *workbench) lspTypeItemToGo(tree *projectTree, item lsp.TypeHierarchyItem) gols.HierarchyItem {
	targetPath, _ := w.lspURIToPath(tree, item.URI)
	return gols.HierarchyItem{
		Name:   item.Name,
		Detail: item.Detail,
		Kind:   item.Kind,
		Path:   targetPath,
		Range: gols.Range{
			Start: gols.Position{Line: item.Range.Start.Line, Character: item.Range.Start.Character},
			End:   gols.Position{Line: item.Range.End.Line, Character: item.Range.End.Character},
		},
		SelectionRange: gols.Range{
			Start: gols.Position{Line: item.SelectionRange.Start.Line, Character: item.SelectionRange.Start.Character},
			End:   gols.Position{Line: item.SelectionRange.End.Line, Character: item.SelectionRange.End.Character},
		},
	}
}

func lspRangesToGo(in []lsp.Range) []gols.Range {
	if len(in) == 0 {
		return nil
	}
	out := make([]gols.Range, len(in))
	for i, r := range in {
		out[i] = gols.Range{
			Start: gols.Position{Line: r.Start.Line, Character: r.Start.Character},
			End:   gols.Position{Line: r.End.Line, Character: r.End.Character},
		}
	}
	return out
}

func (w *workbench) loadLSPHierarchy(tree *projectTree, tab *goHierarchyTab, direction gols.HierarchyDirection) {
	parent, stop := context.WithCancel(tree.tools)
	tab.request, tab.cancel = parent, stop
	tab.state.Set(goHierarchyState{direction: direction, loading: true})
	lang := tab.language
	path := tab.path
	pos := tab.position
	plan := w.selectLSPForFile(tree, lang, path)
	w.reconcileLSPSessions(tree, plan)
	uri := w.lspDocumentURI(tree, path)
	snaps := w.lspSnapshotsForLanguage(tree, lang)
	var docVer uint64 = 1
	for _, s := range snaps {
		if s.path == path {
			docVer = s.revision
			break
		}
	}

	go func() {
		ctx, cancel := context.WithTimeout(parent, 25*time.Second)
		defer cancel()
		err := syncLSPSnapshots(ctx, tree.lsp.router, snaps)
		lspPos := lsp.Position{Line: pos.Line, Character: pos.Column}

		var rootNode *goHierarchyNode
		var children []goHierarchyNode
		var serverID string

		if err == nil {
			if tab.mode == gols.TypeHierarchy {
				var items []lsp.TypeHierarchyItem
				items, serverID, err = tree.lsp.router.PrepareTypeHierarchy(ctx, uri, lang, docVer, lspPos)
				if err == nil && len(items) > 0 {
					rootItem := items[0]
					goRoot := w.lspTypeItemToGo(tree, rootItem)
					rootNode = &goHierarchyNode{
						item:        goRoot,
						lspTypeItem: &rootItem,
						ancestors:   []string{hierarchyKey(goRoot)},
					}
					var next []lsp.TypeHierarchyItem
					if direction == gols.HierarchyIncoming {
						next, serverID, err = tree.lsp.router.TypeHierarchySupertypes(ctx, lang, rootItem)
					} else {
						next, serverID, err = tree.lsp.router.TypeHierarchySubtypes(ctx, lang, rootItem)
					}
					for i := range next {
						cp := next[i]
						children = append(children, goHierarchyNode{
							item:        w.lspTypeItemToGo(tree, cp),
							lspTypeItem: &cp,
						})
					}
				}
			} else {
				var items []lsp.CallHierarchyItem
				items, serverID, err = tree.lsp.router.PrepareCallHierarchy(ctx, uri, lang, docVer, lspPos)
				if err == nil && len(items) > 0 {
					rootItem := items[0]
					goRoot := w.lspCallItemToGo(tree, rootItem)
					rootNode = &goHierarchyNode{
						item:        goRoot,
						lspCallItem: &rootItem,
						ancestors:   []string{hierarchyKey(goRoot)},
					}
					if direction == gols.HierarchyIncoming {
						var calls []lsp.CallHierarchyIncomingCall
						calls, serverID, err = tree.lsp.router.CallHierarchyIncomingCalls(ctx, lang, rootItem)
						for i := range calls {
							cp := calls[i].From
							children = append(children, goHierarchyNode{
								item:        w.lspCallItemToGo(tree, cp),
								lspCallItem: &cp,
								callRanges:  lspRangesToGo(calls[i].FromRanges),
							})
						}
					} else {
						var calls []lsp.CallHierarchyOutgoingCall
						calls, serverID, err = tree.lsp.router.CallHierarchyOutgoingCalls(ctx, lang, rootItem)
						for i := range calls {
							cp := calls[i].To
							children = append(children, goHierarchyNode{
								item:        w.lspCallItemToGo(tree, cp),
								lspCallItem: &cp,
								callRanges:  lspRangesToGo(calls[i].FromRanges),
							})
						}
					}
				}
			}
		}

		w.cx.Post(func() {
			if w.project.Get() != tree || tab.request != parent || !slices.Contains(tree.hierarchy.tabs.Get(), tab) {
				return
			}
			tr := locales.For(w.cx)
			state := goHierarchyState{direction: direction}
			switch {
			case err != nil:
				state.message = w.lspLanguageError(tr, serverID, err)
			case rootNode == nil:
				state.message = tr.HierarchyNoTarget()
			default:
				if rootNode.item.Path != "" {
					tab.path = rootNode.item.Path
				}
				tab.position = gols.WorkbenchPosition(rootNode.item.SelectionRange.Start)
				state.nodes = map[string]goHierarchyNode{hierarchyRootID: *rootNode}
				setLSPHierarchyChildren(&state, hierarchyRootID, children)
			}
			tab.state.Set(state)
		})
	}()
}

func (w *workbench) loadLSPHierarchyChildren(tree *projectTree, tab *goHierarchyTab, id string) {
	state := tab.state.Get()
	node, ok := state.nodes[id]
	parent := tab.request
	if !ok || parent == nil || parent.Err() != nil {
		return
	}
	node.loading, node.failure = true, ""
	state.nodes = maps.Clone(state.nodes)
	state.nodes[id] = node
	tab.state.Set(state)
	lang := tab.language
	direction := state.direction

	go func() {
		ctx, cancel := context.WithTimeout(parent, 25*time.Second)
		defer cancel()
		var children []goHierarchyNode
		var serverID string
		var err error
		if tab.mode == gols.TypeHierarchy && node.lspTypeItem != nil {
			var next []lsp.TypeHierarchyItem
			if direction == gols.HierarchyIncoming {
				next, serverID, err = tree.lsp.router.TypeHierarchySupertypes(ctx, lang, *node.lspTypeItem)
			} else {
				next, serverID, err = tree.lsp.router.TypeHierarchySubtypes(ctx, lang, *node.lspTypeItem)
			}
			for i := range next {
				cp := next[i]
				children = append(children, goHierarchyNode{
					item:        w.lspTypeItemToGo(tree, cp),
					lspTypeItem: &cp,
				})
			}
		} else if tab.mode == gols.CallHierarchy && node.lspCallItem != nil {
			if direction == gols.HierarchyIncoming {
				var calls []lsp.CallHierarchyIncomingCall
				calls, serverID, err = tree.lsp.router.CallHierarchyIncomingCalls(ctx, lang, *node.lspCallItem)
				for i := range calls {
					cp := calls[i].From
					children = append(children, goHierarchyNode{
						item:        w.lspCallItemToGo(tree, cp),
						lspCallItem: &cp,
						callRanges:  lspRangesToGo(calls[i].FromRanges),
					})
				}
			} else {
				var calls []lsp.CallHierarchyOutgoingCall
				calls, serverID, err = tree.lsp.router.CallHierarchyOutgoingCalls(ctx, lang, *node.lspCallItem)
				for i := range calls {
					cp := calls[i].To
					children = append(children, goHierarchyNode{
						item:        w.lspCallItemToGo(tree, cp),
						lspCallItem: &cp,
						callRanges:  lspRangesToGo(calls[i].FromRanges),
					})
				}
			}
		}

		w.cx.Post(func() {
			if w.project.Get() != tree || tab.request != parent || !slices.Contains(tree.hierarchy.tabs.Get(), tab) {
				return
			}
			current := tab.state.Get()
			current.nodes = maps.Clone(current.nodes)
			node.loading = false
			if err != nil {
				node.failure = w.lspLanguageError(locales.For(w.cx), serverID, err)
			}
			current.nodes[id] = node
			if node.failure == "" {
				setLSPHierarchyChildren(&current, id, children)
			}
			tab.state.Set(current)
		})
	}()
}

func setLSPHierarchyChildren(state *goHierarchyState, id string, entries []goHierarchyNode) {
	parent := state.nodes[id]
	parent.children = make([]string, 0, len(entries))
	parent.loading = false
	parent.failure = ""
	for _, entry := range entries {
		key := hierarchyKey(entry.item)
		childID := id + "/" + key
		if _, exists := state.nodes[childID]; exists {
			continue
		}
		entry.ancestors = append(slices.Clone(parent.ancestors), key)
		entry.recursive = slices.Contains(parent.ancestors, key)
		state.nodes[childID] = entry
		parent.children = append(parent.children, childID)
	}
	state.nodes[id] = parent
}
