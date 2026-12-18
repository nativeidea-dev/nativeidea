package workbench

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/gols"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) goHierarchyView(cx *core.Scope, tree *projectTree) core.Node {
	tr, hierarchy := locales.For(cx), tree.hierarchy
	return core.View{TestID: "hierarchy-tool-window", Role: core.RoleRegion, LabelFunc: tr.Hierarchy,
		Style: fill.Merge(core.Style{Overflow: core.Hidden}), StyleFunc: func() core.Style {
			return core.Style{Background: w.toolWindowSurface(cx), CornerRadius: w.metrics().radius}
		}, Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(0, 8)}),
				StyleFunc: func() core.Style { return core.Style{Height: core.Pt(w.metrics().header)} },
				Children: []core.Node{
					core.Text{ContentFunc: tr.Hierarchy, Style: core.Style{FontWeight: ui.Semibold}, StyleFunc: func() core.Style { return w.textStyle(bodySize) }},
					core.Scroll{Horizontal: true, HideIndicator: true, Style: fill, Children: []core.Node{
						core.View{Role: core.RoleTabList, LabelFunc: tr.Hierarchy, Style: row.Merge(core.Style{Gap: 4}), Children: []core.Node{
							core.Each(hierarchy.tabs.Get, func(tab *goHierarchyTab) uint64 { return tab.id }, func(cx *core.Scope, current func() *goHierarchyTab, _ func() int) core.Node {
								return w.goHierarchyTabView(cx, tree, current())
							}),
						}},
					}},
					w.dockControls(cx, tree, hierarchyPaneID, "hierarchy.hide", tr.HideToolWindow),
				}},
			core.Show{When: func() bool { return hierarchy.active.Get() == nil }, Then: func(cx *core.Scope) core.Node {
				return core.Text{TestID: "hierarchy.empty", ContentFunc: tr.HierarchyHint,
					Style: fill.Merge(center).Merge(core.Style{Padding: core.All(16), TextAlign: core.TextAlignCenter}),
					StyleFunc: ui.Colored(role(cx, "textMuted"))}
			}},
			core.Each(hierarchy.tabs.Get, func(tab *goHierarchyTab) uint64 { return tab.id }, func(cx *core.Scope, current func() *goHierarchyTab, _ func() int) core.Node {
				tab := current()
				holder := core.NewHolder(cx, func(cx *core.Scope) core.Node {
					return w.goHierarchyBody(cx, tree, tab)
				})
				isActive := core.NewMemo(cx, func() bool { return hierarchy.active.Get() == tab })
				return core.Show{When: isActive.Get, Then: func(*core.Scope) core.Node { return holder.Place() }}
			}),
		}}
}

func (w *workbench) goHierarchyTabView(cx *core.Scope, tree *projectTree, tab *goHierarchyTab) core.Node {
	tr, hierarchy := locales.For(cx), tree.hierarchy
	title := func() string {
		state := tab.state.Get()
		name := state.nodes[hierarchyRootID].item.Name
		if name == "" {
			if tab.mode == gols.TypeHierarchy {
				return tr.TypeHierarchy()
			}
			return tr.CallHierarchy()
		}
		if tab.mode == gols.TypeHierarchy {
			if state.direction == gols.HierarchyIncoming {
				return tr.HierarchySupertypesOf(name)
			}
			return tr.HierarchySubtypesOf(name)
		}
		if state.direction == gols.HierarchyIncoming {
			return tr.HierarchyCallersOf(name)
		}
		return tr.HierarchyCalleesOf(name)
	}
	close := func() { w.closeHierarchyTabs(tree, func(candidate *goHierarchyTab) bool { return candidate == tab }) }
	pin := func() { tab.pinned.Set(!tab.pinned.Get()) }
	pinLabel := func() string {
		if tab.pinned.Get() {
			return tr.UnpinTab()
		}
		return tr.PinTab()
	}
	id := strconv.FormatUint(tab.id, 10)
	return core.View{TestID: "hierarchy.tab." + id, Style: row.Merge(core.Style{Gap: 2, Height: core.Pt(24), Padding: core.Symmetric(0, 5), CornerRadius: 4}),
		StyleFunc: func() core.Style {
			if hierarchy.active.Get() == tab {
				return core.Style{Background: cx.Palette().Colors["inactiveRow"]}
			}
			return core.Style{}
		},
		OnContextMenu: func(event core.ContextMenuEvent) {
			showPopupMenu(cx, []desktop.MenuItem{
				{Label: tr.CloseTab(), OnSelect: close},
				{Label: tr.CloseAllTabs(), OnSelect: func() { w.closeHierarchyTabs(tree, func(*goHierarchyTab) bool { return true }) }},
				{Label: tr.CloseOtherTabs(), Disabled: len(hierarchy.tabs.Get()) < 2, OnSelect: func() {
					w.closeHierarchyTabs(tree, func(candidate *goHierarchyTab) bool { return candidate != tab })
				}},
				{Separator: true},
				{Label: pinLabel(), OnSelect: pin},
			}, event.PagePosition, nil)
		},
		Children: []core.Node{
			base.Button{Role: core.RoleTab, LabelFunc: title, Selected: func() bool { return hierarchy.active.Get() == tab },
				Style:     center.Merge(core.Style{Height: core.Pt(24), Padding: core.Symmetric(0, 2)}),
				StyleFunc: func() core.Style { return core.Style{FocusVisible: hoverStyle(cx).FocusVisible} },
				OnPress: func(core.PressEvent) {
					hierarchy.active.Set(tab)
					hierarchy.mode, hierarchy.direction = tab.mode, tab.state.Get().direction
				},
				Children: []core.Node{core.Text{ContentFunc: title, MaxLines: 1, StyleFunc: func() core.Style { return w.textStyle(bodySize) }}}},
			core.Show{When: tab.pinned.Get, Then: func(cx *core.Scope) core.Node {
				return iconButton(cx, "hierarchy.unpin."+id, pinLabel, icons.Pin, 20, pin)
			}, Else: func(cx *core.Scope) core.Node {
				return iconButton(cx, "hierarchy.close."+id, tr.CloseTab, icons.Close, 20, close)
			}},
		}}
}

func (w *workbench) goHierarchyBody(cx *core.Scope, tree *projectTree, tab *goHierarchyTab) core.Node {
	tr := locales.For(cx)
	var ref base.TreeRef
	state := tab.state.Get
	items := core.NewMemoFunc(cx, func() []base.TreeItem {
		if len(state().nodes) == 0 {
			return nil
		}
		return []base.TreeItem{hierarchyTreeItem(state(), hierarchyRootID, tr)}
	}, nil)
	move := func(delta int, focus bool) {
		var ids []string
		expanded := tab.expanded.Get()
		var visible func([]base.TreeItem)
		visible = func(items []base.TreeItem) {
			for _, item := range items {
				if item.Disabled {
					continue
				}
				ids = append(ids, item.ID)
				if slices.Contains(expanded, item.ID) {
					visible(item.Children)
				}
			}
		}
		visible(items.Get())
		if len(ids) == 0 {
			return
		}
		at := slices.Index(ids, tab.selected.Get())
		if at < 0 && delta < 0 {
			at = len(ids)
		}
		id := ids[(at+delta+len(ids))%len(ids)]
		tab.selected.Set(id)
		ref.RevealItem(id)
		w.openGoHierarchyNode(tree, tab, id, focus)
	}
	cx.Effect(func() {
		if tree.hierarchy.active.Get() == tab && tree.docks.visible(hierarchyPaneID) &&
			(w.pane.Get() == hierarchyPaneID || w.pane.Get() == "editor" && tree.docks.lastUsed == hierarchyPaneID) && w.openDialog.Get() == "" {
			cx.OnKeyWith("mod+alt+up", core.KeyOptions{When: core.KeyAlways}, func() { move(-1, true) })
			cx.OnKeyWith("mod+alt+down", core.KeyOptions{When: core.KeyAlways}, func() { move(1, true) })
		}
	})
	directionButton := func(direction gols.HierarchyDirection, icon icons.Name) base.Button {
		button := iconButton(cx, "hierarchy.direction."+string(direction), func() string {
			if tab.mode == gols.TypeHierarchy {
				if direction == gols.HierarchyIncoming {
					return tr.HierarchySupertypes()
				}
				return tr.HierarchySubtypes()
			}
			if direction == gols.HierarchyIncoming {
				return tr.HierarchyIncoming()
			}
			return tr.HierarchyOutgoing()
		}, icon, 24, func() {
			if state().direction != direction {
				tree.hierarchy.direction = direction
				w.loadGoHierarchy(tree, tab, direction)
			}
		})
		button.Selected = func() bool { return state().direction == direction }
		return button
	}
	autoscroll := iconButton(cx, "hierarchy.autoscroll", tr.AutoscrollToSource, icons.AutoscrollToSource, 24, func() {
		w.storeSetting(w.hierarchyAutoscroll.Set(!w.hierarchyAutoscroll.Get()))
	})
	autoscroll.Selected = w.hierarchyAutoscroll.Get
	previous := iconButton(cx, "hierarchy.previous", tr.FindPreviousOccurrence, icons.Up, 24, func() { move(-1, false) })
	next := iconButton(cx, "hierarchy.next", tr.FindNextOccurrence, icons.Down, 24, func() { move(1, false) })
	previous.Disabled = func() bool { return len(items.Get()) == 0 }
	next.Disabled = previous.Disabled
	toolbar := core.View{Role: core.RoleToolbar, LabelFunc: tr.HierarchyActions, Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap, Padding: core.Symmetric(2, 6)}),
		Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Gap: 2}), Children: []core.Node{
				directionButton(gols.HierarchyIncoming, icons.Up), directionButton(gols.HierarchyOutgoing, icons.Down),
			}},
			iconButton(cx, "hierarchy.refresh", tr.HierarchyRefresh, icons.Refresh, 24, func() {
				w.loadGoHierarchy(tree, tab, state().direction)
			}),
			core.View{Style: row.Merge(core.Style{Gap: 2}), Children: []core.Node{previous, next, autoscroll}},
		}}
	return core.View{Style: fill, Children: []core.Node{
		toolbar,
		base.Tree{TestID: "hierarchy.tree", Ref: &ref, Label: tr.Hierarchy(), Items: items.Get, Style: fill, EstimatedSize: w.metrics().row,
			Expanded: tab.expanded.Get, OnExpandedChange: tab.expanded.Set,
			OnExpand: func(id string) {
				w.loadGoHierarchyChildren(tree, tab, id)
				if tab.mode == gols.TypeHierarchy {
					w.prefetchTypeHierarchy(tree, tab, id)
				}
			},
			Selected: func() *string {
				id := tab.selected.Get()
				return &id
			},
			OnSelectedChange: func(id string) {
				tab.selected.Set(id)
				if w.hierarchyAutoscroll.Get() {
					w.openGoHierarchyNode(tree, tab, id, false)
				}
			},
			OnAction:  func(id string) { w.openGoHierarchyNode(tree, tab, id, true) },
			ListStyle: core.Style{Padding: core.Symmetric(0, 4)},
			ItemStyleFunc: func() core.Style {
				p := cx.Palette()
				background := p.Colors["inactiveRow"]
				if w.pane.Get() == hierarchyPaneID {
					background = p.Selection
				}
				return core.Style{Height: core.Pt(w.metrics().row), CornerRadius: 4,
					Hover:        &core.Style{Background: p.Colors["treeHover"]},
					AriaSelected: &core.Style{Background: background}}
			},
			Empty: core.Text{ContentFunc: func() string {
				if state().loading {
					return tr.HierarchyLoading()
				}
				return state().message
			}, Style: core.Style{Padding: core.Symmetric(6, 8)}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			Row: func(cx *core.Scope, row base.TreeRow) core.Node {
				return core.Dynamic(func(cx *core.Scope) core.Node {
					return w.goHierarchyRow(cx, row, tab)
				})
			},
		},
	}}
}

func hierarchyTreeItem(state goHierarchyState, id string, tr locales.Messages) base.TreeItem {
	node := state.nodes[id]
	item := base.TreeItem{ID: id, Label: node.item.Name}
	for _, child := range node.children {
		item.Children = append(item.Children, hierarchyTreeItem(state, child, tr))
	}
	if !node.recursive && node.children == nil {
		label := node.failure
		if label == "" {
			label = tr.HierarchyLoading()
		}
		item.Children = []base.TreeItem{{ID: id + "/status", Label: label, Disabled: true}}
	}
	return item
}

func (w *workbench) goHierarchyRow(cx *core.Scope, info base.TreeRow, tab *goHierarchyTab) core.Node {
	tr, entry := locales.For(cx), info.Entry()
	state := tab.state.Get()
	node, ok := state.nodes[entry.ID]
	secondary := func(text string) core.Node {
		return core.Text{Content: text, MaxLines: 1, StyleFunc: func() core.Style {
			return w.textStyle(tinySize).Merge(core.Style{Color: cx.Palette().TextMuted})
		}}
	}
	line := []core.Node{workbenchTreeDisclosure(cx, info, "hierarchy.expand."+entry.Label)}
	if !ok {
		line = append(line, secondary(entry.Label))
	} else {
		item := node.item
		line = append(line, icons.View(hierarchySymbolIcon(item.Kind), 14, role(cx, "icon")),
			core.Text{TestID: "hierarchy.node." + item.Name, Content: item.Name, MaxLines: 1, StyleFunc: func() core.Style { return w.textStyle(bodySize) }})
		if len(node.callRanges) > 1 {
			line = append(line, secondary(tr.HierarchyCallCount(strconv.Itoa(len(node.callRanges)))))
		}
		if node.recursive {
			line = append(line, secondary(tr.HierarchyRecursive()))
		}
		if entry.ID == hierarchyRootID && node.children != nil && len(node.children) == 0 {
			line = append(line, secondary(tr.HierarchyNoChildren()))
		}
		if item.Detail != "" {
			line = append(line, secondary(item.Detail))
		}
		line = append(line, secondary(fmt.Sprintf("%s:%d", filepath.Base(item.Path), item.SelectionRange.Start.Line+1)))
	}
	return core.View{Style: row.Merge(core.Style{Gap: 6}), StyleFunc: func() core.Style {
		return core.Style{Padding: core.Edges{Left: core.Points(entry.Depth) * w.treeIndent(14)}}
	}, Children: line}
}

func hierarchySymbolIcon(kind int) icons.Name {
	switch kind {
	case 5, 10, 23:
		return icons.Class
	case 6, 9:
		return icons.Method
	case 8:
		return icons.Field
	case 11:
		return icons.Interface
	case 13, 14:
		return icons.Variable
	default:
		return icons.Function
	}
}
