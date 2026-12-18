package workbench

import (
	"strings"

	"github.com/nsgo-dev/nsgo/base/commitgraph"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) gitLogCommitList(cx *core.Scope, tree *projectTree, commits func() []workspace.GitCommit, selection *ui.Selection, empty core.Node) core.Node {
	tr := locales.For(cx)
	history := commitgraph.NewHistory(cx, func() []commitgraph.Commit {
		all := commits()
		graph := make([]commitgraph.Commit, len(all))
		for i, commit := range all {
			graph[i] = commitgraph.Commit{Hash: commit.Hash, Parents: commit.Parents}
		}
		return graph
	}, selection)
	at := func(row int) workspace.GitCommit {
		index, all := history.At(row).Index, commits()
		if index >= 0 && index < len(all) {
			return all[index]
		}
		return workspace.GitCommit{}
	}
	listWidth := core.NewSignal(cx, core.Points(0))
	showDate := func() bool { return listWidth.Get() >= 420 }
	showAuthor := func() bool { return listWidth.Get() >= 560 }
	return core.View{Style: fill, OnLayout: func(b core.Bounds) { listWidth.Set(b.Size.Width) }, Children: []core.Node{
		ui.List{TestID: "git-log-commits", Label: tr.GitCommits(), Style: fill, Selection: selection,
			Count: history.Len, Empty: empty, EstimatedSize: commitgraph.RowHeight,
			Key: func(i int) any { return history.At(i).Hash }, RowLabel: func(i int) string { return at(i).Subject },
			RowStyle: core.Style{Height: core.Pt(commitgraph.RowHeight), MinHeight: core.Pt(commitgraph.RowHeight), Padding: core.Symmetric(0, 4), Gap: 0},
			Row: func(cx *core.Scope, cell core.ListRow) core.Node {
				item := func() commitgraph.Item { return history.At(cell.Index()) }
				commit := func() workspace.GitCommit { return at(cell.Index()) }
				ctxMenu := func(event core.ContextMenuEvent) {
					selected := commit()
					if selected.Hash == "" {
						return
					}
					if selection.Has(selected.Hash) {
						selection.SetCursor(selected.Hash)
					} else {
						selection.Set(selected.Hash)
					}
					var chosen []workspace.GitCommit
					for _, candidate := range commits() {
						if selection.Has(candidate.Hash) {
							chosen = append(chosen, candidate)
						}
					}
					applyUnavailable := !w.canApplyGitLogCommits(tree, chosen)
					dropLabel := tr.GitDropCommit()
					if len(chosen) > 1 {
						dropLabel = tr.GitDropCommits()
					}
					items := []desktop.MenuItem{
						{Label: tr.GitCopyRevision(), OnSelect: func() { cx.SetClipboard(strings.Join(gitCommitHashes(chosen), " ")) }},
						{Label: tr.GitCreatePatch(), OnSelect: func() { w.openGitPatch(tree, gitPatchOrigin{commits: chosen}) }},
						{Label: tr.GitCherryPickCommit(), Disabled: applyUnavailable,
							OnSelect: func() { w.applyGitLogCommits(tree, chosen, workspace.GitCherryPick) }},
						{Separator: true},
						{Label: tr.GitResetToHere(), Disabled: len(chosen) != 1 || w.gitResetReason(tr) != "",
							OnSelect: func() { w.openGitReset(tree, selected) }},
						{Label: tr.GitRevertCommit(), Disabled: applyUnavailable,
							OnSelect: func() { w.applyGitLogCommits(tree, chosen, workspace.GitRevertCommit) }},
						{Label: dropLabel, Disabled: applyUnavailable || tree.git.head.Get().Branch == "",
							OnSelect: func() { w.dropGitLogCommits(tree, chosen) }},
					}
					if len(chosen) == 1 {
						items = append(items, desktop.MenuItem{Label: tr.GitInteractiveRebaseAction(),
							Disabled: applyUnavailable || tree.git.head.Get().Branch == "",
							OnSelect: func() { w.openGitInteractiveRebase(tree, selected) }})
					}
					items = append(items, desktop.MenuItem{Separator: true},
						desktop.MenuItem{Label: tr.GitNewTag(), Disabled: len(chosen) != 1 || w.gitWriteReason(tr) != "", OnSelect: func() { w.openGitTag(tree, selected) }},
					)
					showPopupMenu(cx, items, event.PagePosition, nil)
				}
				return core.View{Style: fill.Merge(row).Merge(core.Style{Gap: 5, Overflow: core.Hidden}), OnContextMenu: ctxMenu, Children: []core.Node{
					commitgraph.Graph{History: history, Item: item, Color: func(line int) core.Color {
						roles := [...]string{"link", "vcsAdded", "warning", "info", "danger"}
						return role(cx, roles[max(line, 0)%len(roles)])()
					}},
					core.Text{SpansFunc: w.gitIssueSpans(cx, tree, func() string { return commit().Subject }), MaxLines: 1,
						Style: fill.Merge(core.Style{MinWidth: core.Pt(100), TextOverflow: core.EllipsizeTail}),
						StyleFunc: func() core.Style {
							if commit().Head {
								return core.Style{FontWeight: ui.Semibold}
							}
							return core.Style{}
						}},
					core.Dynamic(func(cx *core.Scope) core.Node { return gitLogRefLabels(cx, commit().Refs) }),
					core.Show{When: showAuthor, Then: func(cx *core.Scope) core.Node {
						return core.Text{ContentFunc: func() string { return commit().Author }, MaxLines: 1,
							Style:     core.Style{Width: core.Pt(116), FlexShrink: core.NoShrink, TextOverflow: core.EllipsizeTail, FontSize: labelSize},
							StyleFunc: ui.Colored(role(cx, "textMuted"))}
					}},
					core.Show{When: showDate, Then: func(cx *core.Scope) core.Node {
						return core.Text{TestID: "git-log.date", ContentFunc: func() string {
							return w.datePreferences.Get().format(cx, commit().Date, cx.WallTime().Local())
						}, MaxLines: 1, Style: core.Style{Width: core.Pt(126), FlexShrink: core.NoShrink, TextOverflow: core.EllipsizeTail, FontSize: labelSize},
							StyleFunc: ui.Colored(role(cx, "textMuted"))}
					}},
				}}
			}},
	}}
}

func gitLogRefLabels(cx *core.Scope, refs []workspace.GitRef) core.Node {
	if len(refs) == 0 {
		return nil
	}
	var labels []core.Node
	for _, ref := range refs {
		labels = append(labels, core.View{Style: row.Merge(core.Style{
			Gap: 3, Padding: core.Symmetric(1, 4), FlexShrink: core.NoShrink,
		}), Children: []core.Node{
			icons.View(icons.Tag, 12, role(cx, "vcsAdded")), core.Text{Content: ref.Name, MaxLines: 1,
				Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		}})
	}
	return core.View{Style: row.Merge(core.Style{MaxWidth: core.Pt(180), FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 3, Overflow: core.Hidden}), Children: labels}
}
