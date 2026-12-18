package workbench

import (
	"maps"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type gitCommitInclusion uint8

const (
	gitCommitExcluded gitCommitInclusion = iota
	gitCommitIndex
	gitCommitWorkingTree
)

func (g *projectGit) commitInclusion(change workspace.GitChange) gitCommitInclusion {
	if change.Conflicted() {
		return gitCommitExcluded
	}
	if include, ok := g.commitIncludes.Get()[change.Path]; ok {
		if include {
			return gitCommitWorkingTree
		}
		return gitCommitExcluded
	}
	lists := g.changelists.Get()
	if !g.includeChanges() || change.Untracked() || lists.ForFile(change.Path) != lists.Active {
		return gitCommitExcluded
	}
	if change.Staged() && change.Modified() && change.Index != 'A' {
		return gitCommitIndex
	}
	return gitCommitWorkingTree
}

func (g *projectGit) setCommitIncludes(changes []workspace.GitChange, included bool) {
	next := make(map[string]bool)
	maps.Copy(next, g.commitIncludes.Get())
	for _, change := range changes {
		if !change.Conflicted() {
			next[change.Path] = included
		}
	}
	g.commitIncludes.Set(next)
}

func (g *projectGit) pruneCommitIncludes(changes []workspace.GitChange) {
	old := g.commitIncludes.Get()
	next := make(map[string]bool, len(old))
	for _, change := range changes {
		if include, ok := old[change.Path]; ok {
			next[change.Path] = include
		}
	}
	if len(next) != len(old) {
		g.commitIncludes.Set(next)
	}
}

func (w *workbench) gitCommitMessageList(g *projectGit) string {
	if w.commitUsesIndex(g) {
		return workspace.DefaultGitChangelist
	}
	lists := g.changelists.Get()
	if status := g.status.Get(); status != nil && len(lists.Lists) > 1 {
		for _, change := range status.Changes {
			if !change.Untracked() && !gitCanceledAddition(change) && g.commitInclusion(change) != gitCommitExcluded {
				return lists.ForFile(change.Path)
			}
		}
	}
	return lists.Active
}

func (w *workbench) gitCommitMessage(g *projectGit, listID string) string {
	draft, exists := g.commitDrafts.Get()[listID]
	if draft != "" {
		return draft
	}
	if prepared := g.preparedMessage.Get(); prepared != "" {
		return prepared
	}
	if exists || w.commitUsesIndex(g) {
		return ""
	}
	list := g.changelists.Get().Find(listID)
	if strings.TrimSpace(list.Comment) != "" {
		return list.Comment
	}
	if list.ID != workspace.DefaultGitChangelist {
		return list.Name
	}
	return ""
}

func (w *workbench) commitUsesIndex(g *projectGit) bool {
	return g.useStagingArea() || g.conflicts.Get().context.Operation == "merge"
}

func (w *workbench) setGitCommitMessage(g *projectGit, listID, message string) {
	drafts := make(map[string]string, len(g.commitDrafts.Get())+1)
	maps.Copy(drafts, g.commitDrafts.Get())
	drafts[listID] = message
	w.cx.Batch(func() {
		g.preparedMessage.Set("")
		w.storeSetting(g.commitDrafts.Set(drafts))
	})
}

func gitCanceledAddition(change workspace.GitChange) bool {
	return change.Index == 'A' && change.Worktree == 'D'
}

func (w *workbench) commitView(cx *core.Scope, tree *projectTree) core.Node {
	tr, g := locales.For(cx), tree.git
	return core.View{TestID: "commit-tool-window", Role: core.RoleRegion, Label: tr.Commit(), Style: fill.Merge(core.Style{Overflow: core.Hidden}),
		StyleFunc: func() core.Style {
			return core.Style{Background: w.toolWindowSurface(cx), CornerRadius: w.metrics().radius}
		},
		Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Padding: core.Symmetric(4, 8)}), Children: []core.Node{
				w.commitTabs(cx, tree),
				core.Show{When: func() bool { return g.commitTab.Get() == gitChangesTab && !g.useStagingArea() }, Then: func(cx *core.Scope) core.Node {
					button := iconButton(cx, "commit.new-changelist", tr.GitNewChangelist, icons.Changelist, 24,
						func() { w.runAction(gitNewChangelistID) })
					button.Disabled = func() bool { return w.gitWriteReason(tr) != "" }
					return button
				}},
				iconButton(cx, "commit.stash", tr.GitStashAction, icons.Archive, 24, func() { w.runAction(gitStashID) }),
				iconButton(cx, "commit.refresh", tr.RefreshGit, icons.Refresh, 24, func() { w.refreshGit(tree) }),
				w.dockControls(cx, tree, commitPaneID, "commit.hide", tr.HideToolWindow),
			}},
			core.Dynamic(func(cx *core.Scope) core.Node {
				kind := w.visibleStashTab(tree, g.commitTab.Get())
				if kind.isStash() {
					return w.gitStashTabContent(cx, tree, kind)
				}
				return w.commitChangesView(cx, tree)
			}),
		}}
}

func (w *workbench) commitChangesView(cx *core.Scope, tree *projectTree) core.Node {
	g := tree.git
	return core.View{Style: fill, Children: []core.Node{
		w.gitChangesTree(cx, tree, true, nil),
		notice(cx, "commit-error", g.errorMessage),
		core.View{Style: core.Style{Padding: core.All(8), Gap: 6}, Children: []core.Node{
			w.commitMessageField(cx, tree, &g.messageRef),
			w.commitCheckSummary(cx, tree),
			core.View{Style: row.Merge(core.Style{Gap: 4, Wrap: core.Wrap}), Children: []core.Node{
				w.commitButton(cx, tree),
				w.commitPushButton(cx, tree),
				w.commitOptionsView(cx, tree),
			}},
		}},
	}}
}

func (w *workbench) commitButton(cx *core.Scope, tree *projectTree) ui.Button {
	tr := locales.For(cx)
	return ui.Button{TestID: "commit.apply", TextFunc: func() string {
		if feedback := w.currentCommitFeedback(tree); feedback != nil && feedback.review.HasProblems() {
			return tr.GitCommitAnyway()
		}
		return tr.Commit()
	}, Variant: ui.ButtonPrimary, Size: ui.SizeSmall, Disabled: tree.git.busy.Get,
		Style: core.Style{CornerRadius: 4, MinWidth: core.Pt(52), Padding: core.Symmetric(0, 8)}, OnPress: func() { w.gitCommit(tree, gitCommitLocal) }}
}

func (w *workbench) commitPushButton(cx *core.Scope, tree *projectTree) ui.Button {
	return ui.Button{TestID: "commit.push", TextFunc: locales.For(cx).GitCommitAndPush, Variant: ui.ButtonOutline, Size: ui.SizeSmall,
		Style: core.Style{CornerRadius: 4, Padding: core.Symmetric(0, 7)}, Disabled: tree.git.busy.Get,
		OnPress: func() { w.gitCommit(tree, gitCommitAndPush) }}
}
