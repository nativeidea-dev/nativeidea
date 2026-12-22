package workbench

import (
	"context"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/viewer"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/diff"
)

const (
	gitShowLogID     = "vcs.showLog"
	gitShowConsoleID = "vcs.showConsole"
	gitShowHistoryID = "vcs.showHistory"
	gitLogPage       = 100
)

type gitTabKind int

const (
	gitChangesTab gitTabKind = iota
	gitLogTab
	gitWorktreesTab
	gitConsoleTab
	gitShelfTab
	gitStashTab
	gitStashShelfTab
	gitPullRequestsTab
	gitIssuesTab
	gitActionsTab
	gitBranchHistoryTab
	gitFileHistoryTab
	gitSelectionHistoryTab
)

type gitTab struct {
	kind   gitTabKind
	target string
	label  string
}

func (tab gitTab) title(tr locales.Messages) string {
	switch tab.kind {
	case gitChangesTab:
		return tr.GitLocalChanges()
	case gitWorktreesTab:
		return tr.GitWorktrees()
	case gitConsoleTab:
		return tr.GitConsole()
	case gitShelfTab:
		return tr.GitShelf()
	case gitStashTab:
		return tr.GitStash()
	case gitStashShelfTab:
		return tr.GitStashesAndShelves()
	case gitPullRequestsTab:
		return tr.GitPullRequests()
	case gitIssuesTab:
		return tr.GitHubIssues()
	case gitActionsTab:
		return tr.GitHubActions()
	case gitBranchHistoryTab:
		return tr.GitBranchLog(tab.label)
	case gitFileHistoryTab:
		return tr.GitFileHistory(filepath.Base(tab.target))
	case gitSelectionHistoryTab:
		parts := strings.Split(tab.target, "\x00")
		if len(parts) == 3 {
			return tr.GitSelectionHistory(filepath.Base(parts[0]), parts[1], parts[2])
		}
		return tr.GitFileHistory(filepath.Base(tab.target))
	default:
		return tr.GitLog()
	}
}

func (w *workbench) gitLogActions() actionCatalog {
	return actionCatalog{
		{id: gitShowLogID, label: locales.Messages.ShowGitLog, menu: locales.Messages.Git, reason: w.gitRepositoryRequired,
			run: func() {
				tree := w.project.Get()
				tree.git.logBranch.Set(gitLogBranch{})
				tree.git.logSelectFirst.Set(true)
				w.showGitTab(tree, gitTab{kind: gitLogTab})
			}},
		{id: gitShowConsoleID, label: locales.Messages.ShowGitConsole, menu: locales.Messages.Git, reason: w.gitRepositoryRequired,
			run: func() { w.showGitTab(w.project.Get(), gitTab{kind: gitConsoleTab}) }},
		{id: gitShowHistoryID, label: locales.Messages.ShowGitFileHistory, menu: locales.Messages.Git, reason: func(tr locales.Messages) string {
			if reason := w.gitRepositoryRequired(tr); reason != "" {
				return reason
			}
			if b := w.active.Get(); b == nil || b.disk == nil {
				return tr.RequiresFile()
			}
			return ""
		}, run: func() { w.showGitFileHistory(w.project.Get(), w.active.Get().path.Get()) }},
	}
}

func (w *workbench) gitRepositoryRequired(tr locales.Messages) string {
	if !w.gitIntegrationEnabled() {
		return tr.GitIntegrationDisabled()
	}
	tree := w.project.Get()
	if tree == nil {
		return tr.RequiresProject()
	}
	if tree.git.head.Get() == nil {
		return tr.NoGitRepository()
	}
	return ""
}

func (w *workbench) showGitFileHistory(tree *projectTree, path string) {
	w.showGitTab(tree, gitTab{kind: gitFileHistoryTab, target: path})
}

func (w *workbench) showGitCommitInLog(tree *projectTree, commit string) {
	if tree == nil || commit == "" {
		return
	}
	tree.git.logBranch.Set(gitLogBranch{})
	tree.git.logSelectFirst.Set(false)
	tree.git.logTargetCommit.Set(commit)
	w.showGitTab(tree, gitTab{kind: gitLogTab})
}

func (w *workbench) gitFileHistoryMenuItem(tr locales.Messages, tree *projectTree, path string) desktop.MenuItem {
	return desktop.MenuItem{Label: tr.ShowGitFileHistory(), OnSelect: func() { w.showGitFileHistory(tree, path) }}
}

func (w *workbench) showGitTab(tree *projectTree, tab gitTab) {
	if w.project.Get() != tree {
		return
	}
	g := tree.git
	if tab.kind.isStash() && w.nonModalCommit(tree) {
		w.showCommitStashTab(tree, tab.kind)
		return
	}
	tab = w.visibleGitTab(tree, tab)
	if tab.kind >= gitBranchHistoryTab && !slices.Contains(g.logTabs.Get(), tab) {
		g.logTabs.Update(func(tabs []gitTab) []gitTab { return append(slices.Clone(tabs), tab) })
	}
	g.tab.Set(tab)
	tree.docks.show(gitPaneID)
	switch w.visibleStashTab(tree, tab.kind) {
	case gitChangesTab:
		w.cx.Post(g.ref.Focus)
	case gitWorktreesTab:
		w.cx.Post(g.worktreesRef.Focus)
	case gitShelfTab:
		w.cx.Post(g.shelfRef.Focus)
	case gitStashTab, gitStashShelfTab:
		w.cx.Post(g.stashRef.Focus)
	case gitConsoleTab:
		w.cx.Post(g.consoleRef.Focus)
	case gitPullRequestsTab:
		w.cx.Post(g.pullRequestsRef.Focus)
	case gitIssuesTab:
		w.cx.Post(g.issuesRef.Focus)
	case gitActionsTab:
		w.cx.Post(g.actionsRef.Focus)
	case gitLogTab:
		w.cx.Post(g.branchSearchRef.Focus)
	default:
		w.cx.Post(g.logRef.Focus)
	}
}

func (w *workbench) visibleGitTab(tree *projectTree, tab gitTab) gitTab {
	if w.nonModalCommit(tree) && (tab.kind == gitChangesTab || tab.kind.isStash()) {
		return gitTab{kind: gitLogTab}
	}
	tab.kind = w.visibleStashTab(tree, tab.kind)
	return tab
}

func (w *workbench) gitView(cx *core.Scope, tree *projectTree) core.Node {
	tr, g := locales.For(cx), tree.git
	hasHead := core.NewMemo(cx, func() bool { return g.head.Get() != nil })
	gitEnabled := core.NewMemo(cx, w.gitIntegrationEnabled)
	activeTab := core.NewMemo(cx, func() gitTab { return w.visibleGitTab(tree, g.tab.Get()) })
	return core.View{TestID: "git-tool-window", Role: core.RoleRegion, Label: tr.Git(), Style: fill.Merge(core.Style{Overflow: core.Hidden}),
		StyleFunc: func() core.Style {
			return core.Style{Background: w.toolWindowSurface(cx), CornerRadius: w.metrics().radius}
		},
		Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Gap: 12, Padding: core.Edges{Left: 12, Right: 6}, FlexShrink: core.NoShrink}),
				StyleFunc: func() core.Style { return core.Style{Height: core.Pt(w.metrics().header)} },
				Children: []core.Node{
					core.Text{Content: tr.Git(), Style: core.Style{FontWeight: ui.Semibold}},
					core.Scroll{Horizontal: true, HideIndicator: true, Style: fill.Merge(core.Style{Height: core.Pt(28)}),
						Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
							var tabs []gitTab
							if hasHead.Get() {
								if !w.nonModalCommit(tree) {
									tabs = append(tabs, gitTab{kind: gitChangesTab})
									for _, tab := range w.gitStashTabs(tree) {
										if tab.kind != gitShelfTab || len(g.shelves.Get()) > 0 || g.tab.Get().kind == gitShelfTab {
											tabs = append(tabs, tab)
										}
									}
								}
								tabs = append(tabs, gitTab{kind: gitLogTab})
							}
							tabs = append(tabs, g.logTabs.Get()...)
							if hasHead.Get() {
								tabs = append(tabs, gitTab{kind: gitConsoleTab}, gitTab{kind: gitWorktreesTab}, gitTab{kind: gitPullRequestsTab}, gitTab{kind: gitIssuesTab}, gitTab{kind: gitActionsTab})
							}
							nodes := make([]core.Node, 0, len(tabs))
							for _, tab := range tabs {
								title := tab.title(tr)
								selected := func() bool {
									return w.visibleGitTab(tree, g.tab.Get()) == tab
								}
								button := base.Button{Role: core.RoleTab, Label: title, Selected: selected,
									Style: row.Merge(core.Style{Padding: core.Symmetric(0, 9), Height: core.Pt(22), CornerRadius: 6, BorderWidth: 1}),
									StyleFunc: func() core.Style {
										style := hoverStyle(cx)
										style.BorderColor = core.Transparent
										style.Color = role(cx, "strong")()
										if selected() {
											style.Background, style.BorderColor = role(cx, "inactiveTabFill")(), role(cx, "inactiveTabEdge")()
											if w.pane.Get() == gitPaneID {
												style.Background, style.BorderColor = role(cx, "tabFill")(), role(cx, "tabEdge")()
											}
										}
										return style
									},
									OnPress:  func(core.PressEvent) { w.showGitTab(tree, tab) },
									Children: []core.Node{core.Text{Content: title, MaxLines: 1, Style: core.Style{MaxWidth: core.Pt(175)}}}}
								if tab.kind == gitLogTab {
									button.TestID = "git-log.tab"
								} else if tab.kind == gitPullRequestsTab {
									button.TestID = "git-pr.tab"
								} else if tab.kind == gitIssuesTab {
									button.TestID = "git-issues.tab"
								} else if tab.kind == gitActionsTab {
									button.TestID = "git-actions.tab"
								}
								cell := core.View{Style: row, Children: []core.Node{button}}
								if tab.kind >= gitBranchHistoryTab {
									cell.Children = append(cell.Children, iconButton(cx, "", tr.CloseTab, icons.Close, 20, func() {
										if g.tab.Get() == tab {
											w.showGitTab(tree, gitTab{kind: gitLogTab})
										}
										delete(g.logQueries, tab)
										g.logTabs.Update(func(tabs []gitTab) []gitTab {
											return slices.DeleteFunc(slices.Clone(tabs), func(t gitTab) bool { return t == tab })
										})
									}))
								}
								nodes = append(nodes, cell)
							}
							return core.View{Role: core.RoleTabList, Label: tr.Git(), Style: row.Merge(core.Style{Gap: 2}), Children: nodes}
						})}},
					w.dockControls(cx, tree, gitPaneID, "git.hide", tr.HideToolWindow),
				}},
			core.View{Style: core.Style{Height: core.Pt(1), AlignSelf: core.AlignStretch}, StyleFunc: ui.Filled(role(cx, "line"))},
			notice(cx, "git-error", g.errorMessage),
			core.Dynamic(func(cx *core.Scope) core.Node {
				tab := activeTab.Get()
				if !gitEnabled.Get() {
					return gitPanelEmpty(cx, tr.GitIntegrationDisabled)
				}
				if !hasHead.Get() && tab.kind < gitBranchHistoryTab {
					return gitPanelEmpty(cx, tr.NoGitRepository)
				}
				switch tab.kind {
				case gitChangesTab:
					return w.gitChangesView(cx, tree)
				case gitWorktreesTab:
					return w.gitWorktreesView(cx, tree)
				case gitConsoleTab:
					return w.gitConsoleView(cx, g)
				case gitPullRequestsTab:
					return w.gitPullRequestsView(cx, tree)
				case gitIssuesTab:
					return w.gitIssuesView(cx, tree)
				case gitActionsTab:
					return w.gitActionsView(cx, tree)
				case gitShelfTab, gitStashTab, gitStashShelfTab:
					return w.gitStashTabContent(cx, tree, tab.kind)
				default:
					return w.gitLogView(cx, tree, tab, &g.logRef)
				}
			}),
		}}
}

func (w *workbench) gitLogView(cx *core.Scope, tree *projectTree, tab gitTab, searchRef *core.Ref) core.Node {
	tr, g := locales.For(cx), tree.git
	query := core.NewSignal(cx, g.logQueries[tab])
	limit := core.NewSignal(cx, gitLogPage)
	more := core.NewSignal(cx, false)
	loading := core.NewSignal(cx, true)
	commits := core.NewSignalFunc(cx, []workspace.GitCommit(nil), func(a, b []workspace.GitCommit) bool {
		return slices.EqualFunc(a, b, func(a, b workspace.GitCommit) bool {
			return a.Hash == b.Hash && a.Short == b.Short && a.Head == b.Head && a.Subject == b.Subject &&
				a.Author == b.Author && a.Date.Equal(b.Date) && slices.Equal(a.Parents, b.Parents) && slices.Equal(a.Refs, b.Refs)
		})
	})
	errText := core.NewSignal(cx, "")
	selection := ui.NewSelection(cx, true)
	branchVisible := core.NewSignal(cx, tab.kind == gitLogTab)
	panelWidth := core.NewSignal[core.Points](cx, 0)
	var ref, path string
	var selStart, selEnd int
	if tab.kind == gitBranchHistoryTab {
		ref = tab.target
	}
	if tab.kind == gitFileHistoryTab {
		path = tab.target
	}
	if tab.kind == gitSelectionHistoryTab {
		parts := strings.Split(tab.target, "\x00")
		if len(parts) == 3 {
			path = parts[0]
			selStart, _ = strconv.Atoi(parts[1])
			selEnd, _ = strconv.Atoi(parts[2])
		}
	}
	cx.Effect(func() {
		message, maxCount := strings.TrimSpace(query.Get()), limit.Get()
		revision, selectFirst := ref, true
		if tab.kind == gitLogTab {
			revision, selectFirst = g.logBranch.Get().ref, g.logSelectFirst.Get()
		}
		historyCap := 0
		if path != "" {
			if rules := w.gitConfirmationFor(tree.root.Path); rules.LimitHistory == confirmationOn {
				historyCap = rules.HistoryRows
				maxCount = min(maxCount, historyCap)
			}
		}
		g.refresh.Get()
		if tab.kind == gitLogTab {
			g.logTargetCommit.Get()
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		loading.Set(true)
		errText.Set("")
		var targetRoot, targetRepoPath string
		if path != "" {
			if rootRel, repoRel, ok := resolveFileGitRoot(tree, path); ok {
				targetRoot, targetRepoPath = rootRel, repoRel
			}
		}
		go func() {
			var (
				history []workspace.GitCommit
				err     error
			)
			repo := tree.root
			repoPath := path
			if targetRoot != "" {
				if sub, rootErr := tree.root.GitRootFolder(targetRoot); rootErr == nil {
					repo = sub
					repoPath = targetRepoPath
				} else {
					err = rootErr
				}
			}
			if err == nil {
				if tab.kind == gitSelectionHistoryTab && selStart > 0 && selEnd >= selStart && repoPath != "" {
					history, err = repo.GitLineRangeLog(ctx, repoPath, message, selStart, selEnd, maxCount+1)
				} else {
					history, err = repo.GitLog(ctx, revision, repoPath, message, maxCount+1)
				}
			}
			cx.Post(func() {
				if w.project.Get() != tree || ctx.Err() != nil {
					return
				}
				loading.Set(false)
				if err != nil {
					errText.Set(w.gitError(err))
					more.Set(false)
					commits.Set(nil)
					selection.Clear()
					return
				}
				more.Set(len(history) > maxCount && (historyCap == 0 || maxCount < historyCap))
				history = history[:min(maxCount, len(history))]
				commits.Set(history)
				visible := make(map[string]bool, len(history))
				for _, commit := range history {
					visible[commit.Hash] = true
				}
				targetCommit := ""
				if tab.kind == gitLogTab {
					targetCommit = g.logTargetCommit.GetUntracked()
				}
				if targetCommit != "" && visible[targetCommit] {
					selection.Set(targetCommit)
					selection.SetCursor(targetCommit)
					g.logTargetCommit.Set("")
					return
				}
				keys := selection.Keys()
				kept := slices.DeleteFunc(keys, func(key any) bool {
					hash, _ := key.(string)
					return !visible[hash]
				})
				refreshSelection := len(keys) != len(kept)
				if selectFirst && len(kept) == 0 && len(history) > 0 {
					kept = []any{history[0].Hash}
					refreshSelection = true
				}
				if refreshSelection {
					cursor := selection.Cursor()
					selection.Set(kept...)
					if slices.Contains(kept, cursor) {
						selection.SetCursor(cursor)
					}
				}
			})
		}()
	})
	empty := core.Text{ContentFunc: func() string {
		if loading.Get() {
			return tr.Loading()
		}
		return tr.NoGitCommits()
	}, Style: core.Style{Padding: core.All(6)}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
	logFilterBar := w.gitLogFilterBar(cx, tree, tab, searchRef, query, limit, branchVisible, selection.Clear)
	return base.ResizablePanelGroup{Axis: base.Horizontal, TestID: "git-log.columns", Style: fill, HandleLabel: tr.ResizeGitLog(),
		HandleStyleFunc: ui.Filled(role(cx, "line")),
		OnLayout:        func(bounds core.Bounds) { panelWidth.Set(bounds.Size.Width) },
		Panels: []base.ResizablePanel{
			{TestID: "git-log.branch-column", MinSize: 120,
				Size:    func() core.Points { return panelWidth.Get() * .18 },
				Visible: branchVisible.Get, Children: []core.Node{w.gitLogBranches(cx, tree, branchVisible, selection.Clear)}},
			{Children: []core.Node{
				core.View{Style: fill.Merge(core.Style{Padding: core.Symmetric(2, 6), Gap: 4}), Children: []core.Node{
					logFilterBar,
					notice(cx, "git-log-error", errText),
					w.gitLogCommitList(cx, tree, commits.Get, selection, empty),
					core.Show{When: more.Get, Then: func(cx *core.Scope) core.Node {
						return ui.Button{TestID: "git-log.load-more", Text: tr.LoadMoreGitCommits(), Variant: ui.ButtonGhost, Disabled: loading.Get,
							OnPress: func() { limit.Update(func(n int) int { return n + gitLogPage }) }}
					}},
				}},
			}},
			{TestID: "git-log.details-column", MinSize: 130, Size: func() core.Points { return panelWidth.Get() * .28 },
				Children: []core.Node{core.Show{When: func() bool { return len(selection.Keys()) > 0 },
					Then: func(cx *core.Scope) core.Node { return w.gitLogDetailsView(cx, tree, selection) },
					Else: func(cx *core.Scope) core.Node { return gitPanelEmpty(cx, tr.GitSelectDetailsCommit) },
				}}},
		}}
}

func (w *workbench) gitLogDetailsView(cx *core.Scope, tree *projectTree, selection *ui.Selection) core.Node {
	tr := locales.For(cx)
	details := core.NewSignalFunc(cx, workspace.GitCommitDetails{}, nil)
	change := core.NewSignal(cx, workspace.GitChange{})
	message := core.NewSignal(cx, "")
	patch := core.NewSignal(cx, "")
	hash := func() string {
		if keys := selection.Keys(); len(keys) != 0 {
			return keys[0].(string)
		}
		return ""
	}
	cx.Effect(func() {
		commit := hash()
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		cx.Batch(func() {
			details.Set(workspace.GitCommitDetails{})
			change.Set(workspace.GitChange{})
			message.Set("")
		})
		if commit == "" {
			return
		}
		go func() {
			result, err := tree.root.GitCommitDetails(ctx, commit)
			cx.Post(func() {
				if w.project.Get() != tree || ctx.Err() != nil {
					return
				}
				if err != nil {
					message.Set(w.gitError(err))
				} else {
					details.Set(result)
				}
			})
		}()
	})
	patchError := core.NewSignal(cx, "")
	cx.Effect(func() {
		commit, file := hash(), change.Get()
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		patch.Set("")
		patchError.Set("")
		if commit == "" || file.Path == "" {
			return
		}
		go func() {
			text, err := tree.root.GitCommitPatch(ctx, commit, file)
			cx.Post(func() {
				if w.project.Get() != tree || ctx.Err() != nil {
					return
				}
				if err != nil {
					patchError.Set(w.gitError(err))
				} else {
					patch.Set(text)
				}
			})
		}()
	})
	openDiff := func(path string) {
		commit := hash()
		for _, file := range details.Get().Changes {
			if file.Path == path && commit != "" {
				if viewer.IsComparableImagePath(path) {
					beforePath := path
					if file.Original != "" {
						beforePath = file.Original
					}
					w.openGitImageDiff(&gitImageDiffSpec{
						tree:        tree,
						key:         "history-img\x00" + commit + "\x00" + path,
						path:        path,
						beforeLabel: commit + "~1",
						afterLabel:  commit,
						load: func(ctx context.Context) ([]byte, []byte, error) {
							before, err := tree.root.GitShowBlob(ctx, commit+"~1", beforePath)
							if err != nil {
								return nil, nil, err
							}
							after, err := tree.root.GitShowBlob(ctx, commit, path)
							return before, after, err
						},
					})
					return
				}
				w.openGitFileDiff(&gitFileDiff{tree: tree, key: "history\x00" + commit + "\x00" + path,
					path: path, id: "git-file-diff.patch",
					load: func(ctx context.Context) (string, error) { return tree.root.GitCommitPatch(ctx, commit, file) }})
				return
			}
		}
	}
	files := base.Tree{TestID: "git-log-files", Label: tr.GitCommitFiles(), Style: fill, EstimatedSize: w.metrics().row,
		Selected: func() *string {
			if path := change.Get().Path; path != "" {
				return &path
			}
			return nil
		},
		Items: func() []base.TreeItem {
			var rows []base.TreeItem
			for _, file := range details.Get().Changes {
				rows = append(rows, base.TreeItem{ID: file.Path, Label: filepath.ToSlash(file.Path)})
			}
			return rows
		},
		OnSelectedChange: func(path string) {
			for _, file := range details.Get().Changes {
				if file.Path == path {
					change.Set(file)
					return
				}
			}
		},
		OnAction: openDiff,
		ItemStyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{Padding: core.Symmetric(0, 6), Height: core.Pt(w.metrics().row), CornerRadius: 4,
				Hover: &core.Style{Background: p.SurfaceHover}, AriaSelected: &core.Style{Background: p.Selection}}
		},
		RenderItem: func(entry base.TreeEntry) core.Node {
			return core.View{Style: row.Merge(core.Style{Gap: 4}), OnContextMenu: func(event core.ContextMenuEvent) {
				showPopupMenu(cx, []desktop.MenuItem{{Label: tr.ShowGitDiff(), OnSelect: func() { openDiff(entry.ID) }}}, event.PagePosition, nil)
			}, Children: []core.Node{
				w.fileIconView(cx, "", func() string { return entry.ID }, 14, role(cx, "textMuted")), core.Text{Content: entry.Label, MaxLines: 1, Style: fill},
			}}
		}}
	return core.View{Style: fill.Merge(core.Style{Padding: core.Symmetric(2, 6), Gap: 4}), Children: []core.Node{
		notice(cx, "git-log-details-error", message),
		core.Show{When: func() bool { return details.Get().Message != "" }, Then: func(cx *core.Scope) core.Node {
			return core.Scroll{Style: core.Style{MaxHeight: core.Pt(66)}, Children: []core.Node{
				core.Text{TestID: "git-log-message", SpansFunc: w.gitIssueSpans(cx, tree, func() string { return details.Get().Message }),
					Style: core.Style{Padding: core.All(4)}},
			}}
		}},
		base.ResizablePanelGroup{Axis: base.Horizontal, Style: fill, HandleLabel: tr.ResizeGitDiff(),
			Panels: []base.ResizablePanel{
				{Size: func() core.Points { return 148 }, Children: []core.Node{files}},
				{Children: []core.Node{
					notice(cx, "git-log-patch-error", patchError),
					core.Dynamic(func(cx *core.Scope) core.Node {
						commit, file := hash(), change.Get()
						if commit != "" && file.Path != "" && viewer.IsComparableImagePath(file.Path) {
							beforePath := file.Path
							if file.Original != "" {
								beforePath = file.Original
							}
							return w.gitImageDiffView(cx, &gitImageDiffSpec{
								tree:        tree,
								key:         "log-inline-img\x00" + commit + "\x00" + file.Path,
								path:        file.Path,
								beforeLabel: commit + "~1",
								afterLabel:  commit,
								load: func(ctx context.Context) ([]byte, []byte, error) {
									before, err := tree.root.GitShowBlob(ctx, commit+"~1", beforePath)
									if err != nil {
										return nil, nil, err
									}
									after, err := tree.root.GitShowBlob(ctx, commit, file.Path)
									return before, after, err
								},
							})
						}
						return diff.View{TestID: "git-log-diff", Patch: patch.Get, Unified: true, Selectable: true, SoftWrap: true,
							StylesFunc: w.gitDiffStyles(cx),
							FontFamily: codeFont, FontSize: bodySize, SeparatorHeight: 22, Style: fill}
					}),
				}},
			}},
	}}
}
