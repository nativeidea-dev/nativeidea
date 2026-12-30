package workbench

import (
	"context"
	"maps"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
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
	cx.Effect(func() {
		g.refresh.Get()
		if g.head.Get() == nil || g.busy.Get() {
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			commits, err := tree.root.GitLog(ctx, "HEAD", "", "", 15)
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != tree {
					return
				}
				if err == nil {
					g.commitRecentLog.Set(commits)
				}
			})
		}()
	})
	focused := core.NewSignal(cx, false)
	cx.Effect(func() {
		if !focused.Get() {
			return
		}
		for _, id := range []string{gitToggleAmendID, gitShowMessageHistoryID} {
			a := w.actions.byID(id)
			a.keyWhen = core.KeyAlways
			w.bindActionKeys(cx, a)
		}
		if g.commitTab.Get() == gitChangesTab {
			cx.OnKeyWith("mod+enter", core.KeyOptions{When: core.KeyAlways}, func() {
				if w.openDialog.Get() == "" {
					w.submitCommitFromShortcut(tree, &g.messageRef, gitCommitLocal)
				}
			})
			cx.OnKeyWith("mod+alt+enter", core.KeyOptions{When: core.KeyAlways}, func() {
				if w.openDialog.Get() == "" {
					w.submitCommitFromShortcut(tree, &g.messageRef, gitCommitAndPush)
				}
			})
		}
	})
	return core.View{TestID: "commit-tool-window", Role: core.RoleRegion, Label: tr.Commit(), Style: fill.Merge(core.Style{Overflow: core.Hidden}),
		OnFocusIn: func() { focused.Set(true) }, OnFocusOut: func() { focused.Set(false) },
		StyleFunc: func() core.Style {
			return core.Style{Background: w.toolWindowSurface(cx), CornerRadius: w.metrics().radius}
		},
		Children: []core.Node{
			core.View{
				TestID: "commit-header",
				Style:  row.Merge(core.Style{Padding: core.Symmetric(0, 8), Gap: 4, Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
				StyleFunc: func() core.Style {
					return core.Style{Height: core.Pt(w.metrics().header), BorderColor: role(cx, "line")()}
				},
				Children: []core.Node{
					w.commitTabs(cx, tree),
					w.dockControls(cx, tree, commitPaneID, "commit.hide", tr.HideToolWindow),
				},
			},
			core.Dynamic(func(cx *core.Scope) core.Node {
				kind := w.visibleStashTab(tree, g.commitTab.Get())
				if kind.isStash() {
					return w.gitStashTabContent(cx, tree, kind)
				}
				return w.commitChangesView(cx, tree)
			}),
		}}
}

func (w *workbench) commitChangesToolbar(cx *core.Scope, tree *projectTree, controls *gitLocalChangesControls) core.Node {
	tr, g := locales.For(cx), tree.git
	rollback := iconButton(cx, "commit.rollback", tr.GitLocalRollback, icons.Undo, 22, func() {
		w.openGitRollbackDialog(tree, w.defaultRollbackSelection(tree))
	})
	rollback.Disabled = func() bool {
		if w.gitMultiRootWriteReason(tr) != "" {
			return true
		}
		status := g.projectTreeStatus()
		return status == nil || len(gitRollbackCandidates(status.Changes)) == 0
	}
	shelve := iconButton(cx, "commit.shelve", tr.GitShelveSilently, icons.Shelve, 22, func() {
		w.runAction(gitShelveSilentlyID)
	})
	shelve.Disabled = func() bool { return w.gitWriteReason(tr) != "" }
	update := iconButton(cx, "commit.update", tr.GitUpdateProject, icons.GitPull, 22, func() {
		w.runAction(gitUpdateID)
	})
	update.Disabled = func() bool { return w.gitMultiRootWriteReason(tr) != "" }
	option := func(label string, field func(*gitLocalChangesOptions) *bool, inverse bool) desktop.MenuItem {
		current := g.localChanges.Get()
		return desktop.MenuItem{Label: label, Checked: *field(&current) != inverse, Checkable: true, OnSelect: func() {
			w.storeSetting(g.localChanges.Update(func(p gitLocalChangesOptions) gitLocalChangesOptions {
				*field(&p) = !*field(&p)
				return p
			}))
		}}
	}
	viewOptions := popupButton(iconButton(cx, "commit.view-options", tr.GitLocalViewOptions, icons.Eye, 22, nil), func() []desktop.MenuItem {
		items := []desktop.MenuItem{
			{Label: tr.GitLocalGroupBy(), Disabled: true},
			option(tr.GitLocalGroupByDirectory(), func(p *gitLocalChangesOptions) *bool { return &p.GroupByDirectory }, false),
		}
		if !g.useStagingArea() {
			items = append(items, option(tr.GitLocalGroupByStaging(), func(p *gitLocalChangesOptions) *bool { return &p.GroupByStaging }, false))
		}
		items = append(items,
			desktop.MenuItem{Separator: true},
			option(tr.GitLocalSeparateUnversioned(), func(p *gitLocalChangesOptions) *bool { return &p.IncludeUnversioned }, true),
			option(tr.GitLocalOpenDiff(), func(p *gitLocalChangesOptions) *bool { return &p.DoubleClickDiff }, false),
			desktop.MenuItem{Separator: true},
		)
		if !g.useStagingArea() {
			items = append(items, w.menuAction(tr, gitNewChangelistID))
		}
		items = append(items, w.menuAction(tr, gitStashID), w.menuAction(tr, gitUpdateID))
		return items
	})
	previewDiff := iconButton(cx, "commit.preview-diff", tr.GitCommitPreviewDiff, icons.EditorPreview, 22, func() {
		w.storeSetting(g.commitDiffPreview.Set(!g.commitDiffPreview.Get()))
	})
	previewDiff.Selected = g.commitDiffPreview.Get
	previewDiff.StyleFunc = func() core.Style {
		s := hoverStyle(cx)
		if g.commitDiffPreview.Get() {
			s.Background = cx.Palette().Selection
			s.Color = role(cx, "strong")()
		}
		return s
	}
	locate := iconButton(cx, "commit.locate", tr.GitLocateOpenFile, icons.Locate, 22, func() {
		if file := w.active.Get(); file != nil && controls.reveal != nil {
			controls.reveal(file.path.Get())
		}
	})
	locate.Disabled = func() bool { return w.active.Get() == nil }
	expandAll := iconButton(cx, "commit.expand", tr.StructureExpandAll, icons.ExpandAll, 22, func() {
		if controls.expandAll != nil {
			controls.expandAll()
		}
	})
	collapseAll := iconButton(cx, "commit.collapse", tr.StructureCollapseAll, icons.CollapseAll, 22, func() {
		if controls.collapseAll != nil {
			controls.collapseAll()
		}
	})
	return core.View{
		TestID: "commit.toolbar",
		Role:   core.RoleToolbar,
		Label:  tr.GitChanges(),
		Style:  row.Merge(core.Style{MinHeight: core.Pt(30), Padding: core.Symmetric(2, 6), Gap: 8, Wrap: core.Wrap, FlexShrink: core.NoShrink}),
		Children: []core.Node{
			core.View{
				Style: row.Merge(core.Style{Gap: 2, Wrap: core.Wrap}),
				Children: []core.Node{
					iconButton(cx, "commit.refresh", tr.RefreshGit, icons.Refresh, 22, func() { w.refreshGit(tree) }),
					rollback,
					shelve,
					update,
					viewOptions,
					previewDiff,
				},
			},
			core.View{
				Style: row.Merge(core.Style{Gap: 2, Wrap: core.Wrap}),
				Children: []core.Node{
					locate,
					expandAll,
					collapseAll,
				},
			},
		},
	}
}

func (w *workbench) commitChangesView(cx *core.Scope, tree *projectTree) core.Node {
	g, tr := tree.git, locales.For(cx)
	var controls gitLocalChangesControls
	changesTree := w.gitChangesTree(cx, tree, true, &controls)
	compactComposer := core.NewSignal(cx, false)
	optionsOpen := core.NewSignal(cx, false)
	focusAuthor := core.NewSignal(cx, false)
	authorSummary := core.Show{
		When: func() bool {
			return strings.TrimSpace(g.commitAuthor.Get()) != "" || strings.TrimSpace(g.commitAuthorDate.Get()) != ""
		},
		Then: func(cx *core.Scope) core.Node {
			openAuthor := func() {
				focusAuthor.Set(true)
				optionsOpen.Set(true)
			}
			link := commitLink(cx, "commit.author-summary.edit", tr.GitCommitEditAuthor, func() string {
				if author := strings.TrimSpace(g.commitAuthor.Get()); author != "" {
					return author
				}
				return strings.TrimSpace(g.commitAuthorDate.Get())
			}, openAuthor)
			link.Disabled = g.busy.Get
			return core.View{
				TestID: "commit.author-summary",
				Style:  row.Merge(core.Style{Padding: core.Edges{Top: 4, Left: 12, Right: 8}, Gap: 4, Wrap: core.Wrap, FlexShrink: core.NoShrink}),
				Children: []core.Node{
					core.Text{ContentFunc: tr.GitCommitBy, Style: core.Style{FontSize: labelSize, FlexShrink: core.NoShrink, Color: core.ColorTextMuted}},
					link,
					core.Show{
						When: func() bool {
							return strings.TrimSpace(g.commitAuthor.Get()) != "" && strings.TrimSpace(g.commitAuthorDate.Get()) != ""
						},
						Then: func(cx *core.Scope) core.Node {
							return core.Text{
								TestID:      "commit.author-summary.date",
								ContentFunc: func() string { return strings.TrimSpace(g.commitAuthorDate.Get()) },
								MaxLines:    1,
								Style:       core.Style{FontSize: labelSize, TextOverflow: core.EllipsizeTail, Color: core.ColorTextMuted},
							}
						},
					},
				},
			}
		},
	}
	mainPane := core.View{
		Style: fill,
		OnLayout: func(b core.Bounds) {
			compactComposer.Set(b.Size.Height > 0 && b.Size.Height < 300)
		},
		Children: []core.Node{
			w.commitChangesToolbar(cx, tree, &controls),
			changesTree,
			core.View{
				TestID: "commit.composer",
				Style:  core.Style{Borders: core.Edges{Top: 1}, FlexShrink: core.NoShrink},
				StyleFunc: func() core.Style {
					return core.Style{BorderColor: role(cx, "line")()}
				},
				Children: []core.Node{
					authorSummary,
					w.commitMessageHeaderBar(cx, tree, &g.messageRef, true),
					w.commitMessageField(cx, tree, &g.messageRef, true, compactComposer.Get),
					core.Show{When: func() bool { return g.errorMessage.Get() != "" }, Then: func(cx *core.Scope) core.Node {
						return core.View{Style: core.Style{Padding: core.Edges{Left: 10, Right: 10, Top: 4}}, Children: []core.Node{
							notice(cx, "commit-error", g.errorMessage),
						}}
					}},
					core.Dynamic(func(cx *core.Scope) core.Node {
						if !g.commitChecking.Get() && w.currentCommitFeedback(tree) == nil {
							return nil
						}
						return core.View{Style: core.Style{Padding: core.Edges{Left: 10, Right: 10, Top: 4}}, Children: []core.Node{
							w.commitCheckSummary(cx, tree),
						}}
					}),
					core.View{
						TestID: "commit.actions",
						Style:  row.Merge(core.Style{Gap: 8, Padding: core.Edges{Top: 6, Left: 10, Right: 6, Bottom: 8}}),
						Children: []core.Node{
							w.commitButton(cx, tree),
							w.commitPushButton(cx, tree),
							core.View{Style: fill},
							w.commitOptionsView(cx, tree, optionsOpen, focusAuthor),
						},
					},
				},
			},
		},
	}
	return base.ResizablePanelGroup{
		TestID:        "commit-preview-split",
		Axis:          base.Vertical,
		Style:         fill,
		HandleLabel:   tr.ResizeGitDiff(),
		HandleStyleOf: splitHandleStyle,
		Panels: []base.ResizablePanel{
			{MinSize: 180, Children: []core.Node{mainPane}},
			{TestID: "commit.preview-diff-pane", MinSize: 120, Visible: g.commitDiffPreview.Get, Children: []core.Node{
				w.gitCommitDialogDiffPreview(cx, tree),
			}},
		},
	}
}

func (w *workbench) commitButton(cx *core.Scope, tree *projectTree) ui.Button {
	return w.commitButtonSized(cx, tree, ui.SizeSmall, 52)
}

func (w *workbench) commitButtonSized(cx *core.Scope, tree *projectTree, size ui.Size, minWidth core.Points) ui.Button {
	tr, g := locales.For(cx), tree.git
	return ui.Button{TestID: "commit.apply", TextFunc: func() string {
		if feedback := w.currentCommitFeedback(tree); feedback != nil && feedback.review.HasProblems() {
			return tr.GitCommitAnyway()
		}
		if g.commitAmend.Get() {
			return tr.GitCommitAmendButton()
		}
		return tr.Commit()
	}, Variant: ui.ButtonPrimary, Size: size, Disabled: g.busy.Get,
		Style:   core.Style{CornerRadius: 4, MinWidth: core.Pt(minWidth), FlexShrink: core.NoShrink},
		OnPress: func() { w.submitCommitFromShortcut(tree, w.activeCommitMessageRef(tree), gitCommitLocal) }}
}

func (w *workbench) commitPushButton(cx *core.Scope, tree *projectTree) ui.Button {
	return w.commitPushButtonSized(cx, tree, ui.SizeSmall, 0)
}

func (w *workbench) commitPushButtonSized(cx *core.Scope, tree *projectTree, size ui.Size, minWidth core.Points) ui.Button {
	tr, g := locales.For(cx), tree.git
	return ui.Button{TestID: "commit.push", TextFunc: func() string {
		if g.commitAmend.Get() {
			return tr.GitCommitAmendAndPush()
		}
		return tr.GitCommitAndPush()
	}, Variant: ui.ButtonOutline, Size: size,
		Style: core.Style{CornerRadius: 4, MinWidth: core.Pt(minWidth), FlexShrink: core.Shrink(1)}, Disabled: g.busy.Get,
		OnPress: func() { w.submitCommitFromShortcut(tree, w.activeCommitMessageRef(tree), gitCommitAndPush) }}
}
