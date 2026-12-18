package workbench

import (
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/locales"
)

func (kind gitTabKind) isStash() bool {
	return kind == gitShelfTab || kind == gitStashTab || kind == gitStashShelfTab
}

func (w *workbench) visibleStashTab(tree *projectTree, kind gitTabKind) gitTabKind {
	if kind.isStash() && w.combineStashShelf(tree) {
		return gitStashShelfTab
	}
	if kind == gitStashShelfTab {
		return gitShelfTab
	}
	return kind
}

func (w *workbench) gitStashTabs(tree *projectTree) []gitTab {
	if w.combineStashShelf(tree) {
		return []gitTab{{kind: gitStashShelfTab}}
	}
	return []gitTab{{kind: gitShelfTab}, {kind: gitStashTab}}
}

func (w *workbench) showCommitStashTab(tree *projectTree, kind gitTabKind) {
	tree.git.commitTab.Set(kind)
	tree.docks.show(commitPaneID)
	if w.visibleStashTab(tree, kind) == gitShelfTab {
		w.focusDock(tree, commitPaneID, tree.git.shelfRef.Focus)
	} else {
		w.focusDock(tree, commitPaneID, tree.git.stashRef.Focus)
	}
}

func (w *workbench) gitStashTabContent(cx *core.Scope, tree *projectTree, kind gitTabKind) core.Node {
	if kind == gitShelfTab {
		return w.gitShelfView(cx, tree)
	}
	stashes := w.gitUnstashForm(cx, &gitStashDialog{tree: tree, restore: true, docked: true,
		composing: core.NewSignal(cx, false)}, func() {})
	if kind == gitStashTab {
		return stashes
	}
	return base.ResizablePanelGroup{TestID: "git-stashes-shelves", Axis: base.Vertical, Style: fill,
		HandleLabel: locales.For(cx).GitResizeStashesAndShelves(),
		Panels: []base.ResizablePanel{
			{MinSize: 80, Children: []core.Node{core.Scroll{Style: fill, Children: []core.Node{stashes}}}},
			{MinSize: 80, Children: []core.Node{w.gitShelfView(cx, tree)}},
		}}
}

func (w *workbench) commitTabs(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	return core.Scroll{Horizontal: true, HideIndicator: true, Style: fill.Merge(core.Style{Height: core.Pt(26)}),
		Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			tabs := []gitTab{{kind: gitChangesTab}}
			if tree.git.head.Get() != nil {
				for _, tab := range w.gitStashTabs(tree) {
					if tab.kind != gitShelfTab || len(tree.git.shelves.Get()) > 0 || tree.git.commitTab.Get() == gitShelfTab {
						tabs = append(tabs, tab)
					}
				}
			}
			var buttons []core.Node
			for _, tab := range tabs {
				label := tab.title(tr)
				if tab.kind == gitChangesTab {
					label = tr.Commit()
				}
				selected := func() bool { return w.visibleStashTab(tree, tree.git.commitTab.Get()) == tab.kind }
				buttons = append(buttons, base.Button{Label: label, Role: core.RoleTab, Selected: selected,
					Style: row.Merge(core.Style{Padding: core.Symmetric(0, 6), Height: core.Pt(26), CornerRadius: 5, FlexShrink: core.NoShrink}),
					StyleFunc: func() core.Style {
						style := hoverStyle(cx)
						if selected() {
							style.Background = cx.Palette().Selection
						}
						return style
					},
					OnPress: func(core.PressEvent) {
						if tab.kind == gitChangesTab {
							tree.git.commitTab.Set(gitChangesTab)
						} else {
							w.showCommitStashTab(tree, tab.kind)
						}
					},
					Children: []core.Node{core.Text{Content: label, MaxLines: 1}}})
			}
			return core.View{Role: core.RoleTabList, Label: tr.Commit(), Style: row.Merge(core.Style{Gap: 2}), Children: buttons}
		})}}
}
