package workbench

import (
	"context"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type gitLogBranch struct {
	ref, label string
}

const gitSubmoduleRowPrefix = "submodule:"

func (w *workbench) selectGitLogBranch(tree *projectTree, branch gitLogBranch, clear func()) {
	w.cx.Batch(func() {
		clear()
		tree.git.logSelectFirst.Set(false)
		tree.git.logBranch.Set(branch)
	})
}

func (w *workbench) gitLogBranches(cx *core.Scope, tree *projectTree, visible *core.Signal[bool], clear func()) core.Node {
	tr := locales.For(cx)
	query := core.NewSignal(cx, "")
	refs := core.NewSignalFunc(cx, []workspace.GitRef(nil), slices.Equal)
	submodules := core.NewSignalFunc(cx, []workspace.GitSubmodule(nil), slices.Equal)
	cx.Effect(func() {
		tree.git.refresh.Get()
		if !visible.Get() {
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			rows, err := tree.root.GitRefs(ctx)
			subs, _ := tree.root.GitSubmodules(ctx)
			cx.Post(func() {
				if ctx.Err() == nil && w.project.Get() == tree {
					if err == nil {
						refs.Set(rows)
					}
					submodules.Set(subs)
				}
			})
		}()
	})
	group := func(id string, label func() string, kind workspace.GitRefKind) base.TreeItem {
		item := base.TreeItem{ID: id, Label: label()}
		filter := strings.ToLower(strings.TrimSpace(query.Get()))
		for _, ref := range refs.Get() {
			if ref.Kind == kind && strings.Contains(strings.ToLower(ref.Name), filter) {
				item.Children = append(item.Children, base.TreeItem{ID: ref.FullName, Label: ref.Name})
			}
		}
		return item
	}
	submodulesGroup := func() base.TreeItem {
		item := base.TreeItem{ID: "submodules", Label: tr.GitSubmodules()}
		filter := strings.ToLower(strings.TrimSpace(query.Get()))
		for _, sub := range submodules.Get() {
			label := sub.Path
			if sub.Status != "" {
				label = "[" + sub.Status + "] " + label
			}
			if sub.Commit != "" && len(sub.Commit) >= 7 {
				label += " (" + sub.Commit[:7] + ")"
			}
			if filter == "" || strings.Contains(strings.ToLower(sub.Path+" "+sub.Name+" "+sub.URL), filter) {
				item.Children = append(item.Children, base.TreeItem{ID: gitSubmoduleRowPrefix + sub.Path, Label: label})
			}
		}
		return item
	}
	expanded := core.NewSignalFunc(cx, []string{"local", "remote", "tags", "submodules"}, slices.Equal)
	pick := func(id string) {
		if id == "HEAD" {
			w.selectGitLogBranch(tree, gitLogBranch{ref: id, label: id}, clear)
			return
		}
		if strings.HasPrefix(id, gitSubmoduleRowPrefix) {
			return
		}
		for _, ref := range refs.Get() {
			if ref.FullName == id {
				w.selectGitLogBranch(tree, gitLogBranch{ref: id, label: ref.Name}, clear)
				return
			}
		}
	}
	add := iconButton(cx, "git-log.new-branch", tr.NewGitBranch, icons.Plus, 22, func() { w.runAction(gitNewBranchID) })
	add.Disabled = func() bool { return w.gitWriteReason(tr) != "" }
	expandAll := iconButton(cx, "git-log.expand-branches", tr.GitLogExpandBranches, icons.ExpandAll, 22, func() {
		expanded.Set([]string{"local", "remote", "tags", "submodules"})
	})
	collapseAll := iconButton(cx, "git-log.collapse-branches", tr.GitLogCollapseBranches, icons.CollapseAll, 22, func() {
		expanded.Set(nil)
	})
	return core.View{Style: row.Merge(fill), Children: []core.Node{
		core.View{Style: core.Style{Width: core.Pt(24), Padding: core.Edges{Top: 3}, AlignItems: core.AlignCenter, AlignSelf: core.AlignStretch},
			Children: []core.Node{
				iconButton(cx, "git-log.hide-branches", tr.GitLogHideBranches, icons.Left, 22, func() {
					visible.Set(false)
					cx.Post(tree.git.logRef.Focus)
				}),
				add,
				expandAll,
				collapseAll,
				iconButton(cx, "git-log.refresh-branches", tr.RefreshGit, icons.Refresh, 22, func() { w.refreshGit(tree) }),
			}},
		core.View{Style: core.Style{Width: core.Pt(1), AlignSelf: core.AlignStretch}, StyleFunc: ui.Filled(role(cx, "line"))},
		core.View{Style: fill.Merge(core.Style{Padding: core.Symmetric(2, 6), Gap: 2, AlignSelf: core.AlignStretch}), Children: []core.Node{
			ui.Input{Ref: &tree.git.branchSearchRef, TestID: "git-log.branch-search", LabelFunc: tr.GitLogBranchSearch, PlaceholderFunc: tr.GitLogBranchSearch,
				Value: query.Get, OnChange: query.Set, NoAutoCorrect: true, Style: core.Style{Height: core.Pt(28)}},
			base.Tree{TestID: "git-log.branches", Label: tr.GitLogBranches(), Style: fill, EstimatedSize: w.metrics().row,
				Expanded: expanded.Get, OnExpandedChange: expanded.Set,
				Selected: func() *string { ref := tree.git.logBranch.Get().ref; return &ref }, OnSelectedChange: pick, OnAction: pick,
				Items: func() []base.TreeItem {
					var items []base.TreeItem
					if strings.Contains(strings.ToLower(tr.GitLogCurrentHead()), strings.ToLower(query.Get())) {
						items = append(items, base.TreeItem{ID: "HEAD", Label: tr.GitLogCurrentHead()})
					}
					for _, item := range []base.TreeItem{
						group("local", tr.GitLogLocal, workspace.GitLocalBranch),
						group("remote", tr.GitLogRemote, workspace.GitRemoteBranch),
						group("tags", tr.GitTags, workspace.GitTag),
						submodulesGroup(),
					} {
						if len(item.Children) > 0 {
							items = append(items, item)
						}
					}
					return items
				},
				ItemStyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{Height: core.Pt(w.metrics().row), CornerRadius: 4,
						Hover: &core.Style{Background: p.SurfaceHover}, AriaSelected: &core.Style{Background: p.Colors["inactiveRow"]}}
				},
				Row: func(cx *core.Scope, rowInfo base.TreeRow) core.Node {
					return core.Dynamic(func(cx *core.Scope) core.Node {
						entry := rowInfo.Entry()
						icon := icons.Branch
						var disclosure core.Node
						if entry.ID == "HEAD" {
							icon = icons.Commit
						} else if strings.HasPrefix(entry.ID, gitSubmoduleRowPrefix) {
							icon = icons.RepositoryFolder
						} else if entry.Folder {
							icon = icons.Folder
							arrow := icons.ChevronRight
							if rowInfo.Expanded() {
								arrow = icons.ChevronDown
							}
							disclosure = iconButton(cx, "", tr.ToggleFolder, arrow, 16, rowInfo.Toggle)
						}
						view := core.View{Style: row.Merge(core.Style{Gap: 5, Padding: core.Edges{Left: 4 + 16*core.Points(entry.Depth)}}),
							Children: []core.Node{disclosure, icons.View(icon, 14, role(cx, "textMuted")),
								core.Text{Content: entry.Label, MaxLines: 1, Style: fill}}}
						if entry.ID == "submodules" || strings.HasPrefix(entry.ID, gitSubmoduleRowPrefix) {
							subPath := strings.TrimPrefix(entry.ID, gitSubmoduleRowPrefix)
							if entry.ID == "submodules" {
								subPath = ""
							}
							view.OnContextMenu = func(event core.ContextMenuEvent) {
								disabled := w.gitWriteReason(tr) != ""
								showPopupMenu(cx, []desktop.MenuItem{
									{Label: tr.GitSubmoduleUpdateInit(), Disabled: disabled, OnSelect: func() { w.runGitSubmoduleUpdate(tree, subPath) }},
									{Label: tr.GitSubmoduleSync(), Disabled: disabled, OnSelect: func() { w.runGitSubmoduleSync(tree, subPath) }},
									{Label: tr.RefreshGit(), OnSelect: func() { w.refreshGit(tree) }},
								}, event.PagePosition, nil)
							}
						}
						return view
					})
				}},
		}},
	}}
}

func (w *workbench) gitLogFilterBar(cx *core.Scope, tree *projectTree, tab gitTab, searchRef *core.Ref, query *core.Signal[string],
	limit *core.Signal[int], branchVisible *core.Signal[bool], clear func()) core.Node {
	tr := locales.For(cx)
	search := ui.Input{Ref: searchRef, TestID: "git-log.search", LabelFunc: tr.SearchGitLog, PlaceholderFunc: tr.SearchGitLog,
		NoAutoCorrect: true, Value: query.Get, Style: core.Style{Height: core.Pt(28), FlexGrow: 1, MaxWidth: core.Pt(172)},
		OnChange: func(value string) {
			tree.git.logQueries[tab] = value
			cx.Batch(func() { query.Set(value); limit.Set(gitLogPage) })
		}}
	controls := []core.Node{search}
	if tab.kind == gitLogTab {
		controls = append(controls,
			core.Show{When: func() bool { return !branchVisible.Get() }, Then: func(cx *core.Scope) core.Node {
				return iconButton(cx, "git-log.show-branches", tr.GitLogBranches, icons.Branch, 22, func() { branchVisible.Set(true) })
			}},
			core.Show{When: func() bool { return tree.git.logBranch.Get().ref != "" }, Then: func(cx *core.Scope) core.Node {
				return core.View{Style: row.Merge(core.Style{Padding: core.Symmetric(0, 6), Gap: 4, Height: core.Pt(24), CornerRadius: 4}),
					StyleFunc: ui.Filled(role(cx, "selection")),
					Children: []core.Node{
						core.Text{ContentFunc: func() string { return tr.GitLogBranchFilter(tree.git.logBranch.Get().label) }, MaxLines: 1},
						iconButton(cx, "git-log.clear-branch", tr.GitLogClearBranch, icons.Close, 16,
							func() { w.selectGitLogBranch(tree, gitLogBranch{}, clear) }),
					}}
			}})
	}
	controls = append(controls, iconButton(cx, "git-log.refresh", tr.RefreshGit, icons.Refresh, 22, func() { w.refreshGit(tree) }))
	return core.View{Style: row.Merge(core.Style{Gap: 4, Height: core.Pt(30)}), Children: controls}
}
