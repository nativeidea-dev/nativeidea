package workbench

import (
	"context"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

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
	gitShowLogID                   = "vcs.showLog"
	gitShowConsoleID               = "vcs.showConsole"
	gitShowHistoryID               = "vcs.showHistory"
	gitLogChangesShowDiffID        = "vcs.log.changes.showDiff"
	gitLogCopyCommitSubjectID      = "vcs.log.copyCommitSubject"
	gitLogCopyRevisionID           = "vcs.log.copyRevision"
	gitLogEditMessageID            = "vcs.log.editMessage"
	gitLogGoToChildID              = "vcs.log.goToChild"
	gitLogGoToParentID             = "vcs.log.goToParent"
	gitLogGoToRefID                = "vcs.log.goToRef"
	gitLogNewBranchID              = "vcs.log.newBranch"
	gitLogToggleBookmarkID         = "vcs.log.toggleBookmark"
	gitLogToggleBookmarkMnemonicID = "vcs.log.toggleBookmarkWithMnemonic"
	gitLogFocusTextFilterID        = "vcs.log.focusTextFilter"
	gitLogRefreshID                = "vcs.log.refresh"
	gitLogPage                     = 100
)

type gitLogViewOptions struct {
	SortOrder             workspace.GitLogSortOrder
	FirstParent           bool
	NoMerges              bool
	CompactRefs           bool
	RefsOnLeft            bool
	HideTagNames          bool
	HideColumnHeaders     bool
	HideAuthor            bool
	HideDate              bool
	HideHash              bool
	HideDetails           bool
	HideDiffPreview       bool
	FlatFiles             bool
	DisableCompactFolders bool
	MergeFirstParentDiff  bool
	HighlightMyCommits    bool
	HighlightMergeCommits bool
}

func defaultGitLogViewOptions() gitLogViewOptions {
	return gitLogViewOptions{
		HideColumnHeaders:     true,
		HideHash:              true,
		HideDiffPreview:       true,
		HighlightMergeCommits: true,
	}
}

type gitLogDateFilter struct {
	preset string // "", "24h", "7d", "30d", "1y", "custom"
	after  string
	before string
}

func (f gitLogDateFilter) active() bool {
	return f.preset != "" || strings.TrimSpace(f.after) != "" || strings.TrimSpace(f.before) != ""
}

func (f gitLogDateFilter) bounds(now time.Time) (after, before string) {
	switch f.preset {
	case "24h":
		return now.Add(-24 * time.Hour).Format(time.RFC3339), ""
	case "7d":
		return now.AddDate(0, 0, -7).Format(time.RFC3339), ""
	case "30d":
		return now.AddDate(0, 0, -30).Format(time.RFC3339), ""
	case "1y":
		return now.AddDate(-1, 0, 0).Format(time.RFC3339), ""
	default:
		return strings.TrimSpace(f.after), strings.TrimSpace(f.before)
	}
}

func (f gitLogDateFilter) label(tr locales.Messages) string {
	switch f.preset {
	case "24h":
		return tr.GitLogDateLast24Hours()
	case "7d":
		return tr.GitLogDateLast7Days()
	case "30d":
		return tr.GitLogDateLast30Days()
	case "1y":
		return tr.GitLogDateLastYear()
	default:
		a, b := strings.TrimSpace(f.after), strings.TrimSpace(f.before)
		switch {
		case a != "" && b != "":
			return a + ".." + b
		case a != "":
			return "≥ " + a
		case b != "":
			return "≤ " + b
		default:
			return ""
		}
	}
}

type gitLogHandle struct {
	selectedCommits func() []workspace.GitCommit
	selectedChange  func() workspace.GitChange
	openChangeDiff  func()
	selectCommit    func(hash string)
	goToParent      func()
	goToChild       func()
	goToRef         func()
	focusSearch     func()
	refresh         func()
	toggleBookmark  func()
}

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
	logReason := func(tr locales.Messages) string {
		if reason := w.gitRepositoryRequired(tr); reason != "" {
			return reason
		}
		if w.project.Get().git.activeLog == nil {
			return tr.GitSelectDetailsCommit()
		}
		return ""
	}
	commitReason := func(tr locales.Messages) string {
		if reason := logReason(tr); reason != "" {
			return reason
		}
		if len(w.project.Get().git.activeLog.selectedCommits()) == 0 {
			return tr.GitSelectDetailsCommit()
		}
		return ""
	}
	singleCommitWriteReason := func(tr locales.Messages) string {
		if reason := w.gitWriteReason(tr); reason != "" {
			return reason
		}
		if log := w.project.Get().git.activeLog; log == nil || len(log.selectedCommits()) != 1 {
			return tr.GitSelectDetailsCommit()
		}
		return ""
	}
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
		{id: gitLogChangesShowDiffID, label: locales.Messages.ShowGitDiff, menu: locales.Messages.Git, reason: func(tr locales.Messages) string {
			if reason := commitReason(tr); reason != "" {
				return reason
			}
			if w.project.Get().git.activeLog.selectedChange().Path == "" {
				return tr.SelectGitChange()
			}
			return ""
		}, run: func() {
			if log := w.project.Get().git.activeLog; log != nil && log.openChangeDiff != nil {
				log.openChangeDiff()
			}
		}},
		{id: gitLogCopyCommitSubjectID, label: locales.Messages.GitLogCopyCommitSubject, menu: locales.Messages.Git, reason: commitReason,
			run: func() {
				if log := w.project.Get().git.activeLog; log != nil {
					chosen := log.selectedCommits()
					if len(chosen) > 0 {
						var subjects []string
						for _, c := range chosen {
							subjects = append(subjects, c.Subject)
						}
						w.cx.SetClipboard(strings.Join(subjects, "\n"))
					}
				}
			}},
		{id: gitLogCopyRevisionID, label: locales.Messages.GitCopyRevision, menu: locales.Messages.Git, reason: commitReason,
			run: func() {
				if log := w.project.Get().git.activeLog; log != nil {
					if chosen := log.selectedCommits(); len(chosen) > 0 {
						w.cx.SetClipboard(strings.Join(gitCommitHashes(chosen), " "))
					}
				}
			}},
		{id: gitLogEditMessageID, label: locales.Messages.GitLogEditCommitMessage, menu: locales.Messages.Git, reason: func(tr locales.Messages) string {
			if reason := singleCommitWriteReason(tr); reason != "" {
				return reason
			}
			if head := w.project.Get().git.head.Get(); head == nil || head.Branch == "" {
				return tr.GitDropDetached()
			}
			return ""
		},
			run: func() {
				tree := w.project.Get()
				if head := tree.git.head.Get(); head == nil || head.Branch == "" {
					return
				}
				if log := tree.git.activeLog; log != nil {
					if chosen := log.selectedCommits(); len(chosen) == 1 {
						w.openGitEditCommitMessage(tree, chosen[0])
					}
				}
			}},
		{id: gitLogGoToChildID, label: locales.Messages.GitLogGoToChild, menu: locales.Messages.Git, reason: commitReason,
			run: func() {
				if log := w.project.Get().git.activeLog; log != nil && log.goToChild != nil {
					log.goToChild()
				}
			}},
		{id: gitLogGoToParentID, label: locales.Messages.GitLogGoToParent, menu: locales.Messages.Git, reason: commitReason,
			run: func() {
				if log := w.project.Get().git.activeLog; log != nil && log.goToParent != nil {
					log.goToParent()
				}
			}},
		{id: gitLogGoToRefID, label: locales.Messages.GitLogGoToRef, menu: locales.Messages.Git, reason: logReason,
			run: func() {
				if log := w.project.Get().git.activeLog; log != nil && log.goToRef != nil {
					log.goToRef()
				}
			}},
		{id: gitLogNewBranchID, label: locales.Messages.GitLogNewBranchHere, menu: locales.Messages.Git, reason: singleCommitWriteReason,
			run: func() {
				tree := w.project.Get()
				if log := tree.git.activeLog; log != nil {
					if chosen := log.selectedCommits(); len(chosen) == 1 {
						w.openGitNewBranchFromCommit(tree, chosen[0])
					}
				}
			}},
		{id: gitLogToggleBookmarkID, label: locales.Messages.GitLogToggleBookmark, menu: locales.Messages.Git, reason: commitReason,
			run: func() {
				if log := w.project.Get().git.activeLog; log != nil && log.toggleBookmark != nil {
					log.toggleBookmark()
				}
			}},
		{id: gitLogToggleBookmarkMnemonicID, label: locales.Messages.GitLogToggleBookmark, menu: locales.Messages.Git, reason: commitReason,
			run: func() {
				if log := w.project.Get().git.activeLog; log != nil && log.toggleBookmark != nil {
					log.toggleBookmark()
				}
			}},
		{id: gitLogFocusTextFilterID, label: locales.Messages.GitLogFocusTextFilter, menu: locales.Messages.Git, reason: logReason,
			run: func() {
				if log := w.project.Get().git.activeLog; log != nil && log.focusSearch != nil {
					log.focusSearch()
				}
			}},
		{id: gitLogRefreshID, label: locales.Messages.GitLogRefreshAction, menu: locales.Messages.Git, reason: w.gitRepositoryRequired,
			run: func() {
				tree := w.project.Get()
				if log := tree.git.activeLog; log != nil && log.refresh != nil {
					log.refresh()
					return
				}
				w.refreshGit(tree)
			}},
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
	w.pane.Set(gitPaneID)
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
		w.cx.Post(g.logListRef.Focus)
	default:
		w.cx.Post(g.logListRef.Focus)
	}
}

func projectTreeAlive(tree *projectTree) bool {
	return tree != nil && (tree.ctx == nil || tree.ctx.Err() == nil)
}

func (w *workbench) gitRemotesReady(tree *projectTree) bool {
	return tree != nil && tree.git.remotesLoaded.Get() && tree.git.subRemotesLoaded.Get()
}

func (w *workbench) visibleGitTab(tree *projectTree, tab gitTab) gitTab {
	if w.nonModalCommit(tree) && (tab.kind == gitChangesTab || tab.kind.isStash()) {
		return gitTab{kind: gitLogTab}
	}
	if w.gitRemotesReady(tree) && !w.hasGitHubRemote(tree) &&
		(tab.kind == gitPullRequestsTab || tab.kind == gitIssuesTab || tab.kind == gitActionsTab) {
		return gitTab{kind: gitLogTab}
	}
	tab.kind = w.visibleStashTab(tree, tab.kind)
	return tab
}

func (w *workbench) gitTabBadgeCount(tree *projectTree, kind gitTabKind) int {
	g := tree.git
	switch kind {
	case gitChangesTab:
		if status := g.status.Get(); status != nil {
			return len(status.Changes)
		}
		return 0
	case gitStashTab:
		return len(g.stashes.Get())
	case gitShelfTab:
		return len(g.shelves.Get())
	case gitStashShelfTab:
		return len(g.stashes.Get()) + len(g.shelves.Get())
	default:
		return 0
	}
}

func (w *workbench) gitTabCountBadge(cx *core.Scope, tree *projectTree, kind gitTabKind) core.Node {
	var testID string
	switch kind {
	case gitChangesTab:
		testID = "git-tab.badge.commit"
	case gitStashTab:
		testID = "git-tab.badge.stash"
	case gitShelfTab:
		testID = "git-tab.badge.shelf"
	case gitStashShelfTab:
		testID = "git-tab.badge.stash-shelf"
	default:
		return nil
	}
	return core.Show{
		When: func() bool { return w.gitTabBadgeCount(tree, kind) > 0 },
		Then: func(cx *core.Scope) core.Node {
			return core.Text{
				TestID: testID,
				ContentFunc: func() string {
					return strconv.Itoa(w.gitTabBadgeCount(tree, kind))
				},
				MaxLines: 1,
				Style: core.Style{
					FontSize:     tinySize,
					FontFamily:   codeFont,
					CornerRadius: 8,
					Padding:      core.Symmetric(0, 5),
					MinWidth:     core.Pt(16),
					TextAlign:    core.TextAlignCenter,
					FlexShrink:   core.NoShrink,
				},
				StyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{
						Background: p.Colors["badge"],
						Color:      p.Colors["textMuted"],
					}
				},
			}
		},
	}
}

func (w *workbench) configuredGitHubHosts(tree *projectTree) []string {
	reviewPrefs := w.githubReviewPreferences.Get()
	extraHosts := make([]string, 0, len(reviewPrefs.Accounts)+2)
	for _, acc := range reviewPrefs.Accounts {
		if h := strings.TrimSpace(acc.Host); h != "" {
			extraHosts = append(extraHosts, h)
		}
	}
	if tree != nil && tree.root != nil {
		if h := reviewPrefs.projectAccountHost(tree.root.Path); h != "" {
			extraHosts = append(extraHosts, h)
		}
	}
	if h := strings.TrimSpace(w.githubPRAccount.Get().Host); h != "" {
		extraHosts = append(extraHosts, h)
	}
	return extraHosts
}

func (w *workbench) hasGitHubRemote(tree *projectTree) bool {
	if tree == nil {
		return false
	}
	remotes := tree.git.remotes.Get()
	subRemotes := tree.git.subRemotes.Get()
	if len(remotes) == 0 && len(subRemotes) == 0 {
		return false
	}
	extraHosts := w.configuredGitHubHosts(tree)
	return workspace.HasGitHubRemote(remotes, extraHosts) || workspace.HasGitHubRemote(subRemotes, extraHosts)
}

func (w *workbench) gitView(cx *core.Scope, tree *projectTree) core.Node {
	tr, g := locales.For(cx), tree.git
	hasHead := core.NewMemo(cx, func() bool { return g.head.Get() != nil })
	hasGitHub := core.NewMemo(cx, func() bool { return w.hasGitHubRemote(tree) })
	gitEnabled := core.NewMemo(cx, w.gitIntegrationEnabled)
	nonModal := core.NewMemo(cx, func() bool { return w.nonModalCommit(tree) })
	showShelfTab := core.NewMemo(cx, func() bool {
		return len(g.shelves.Get()) > 0 || g.tab.Get().kind == gitShelfTab
	})
	activeTab := core.NewMemo(cx, func() gitTab { return w.visibleGitTab(tree, g.tab.Get()) })
	cx.Effect(func() {
		if !w.gitRemotesReady(tree) || hasGitHub.Get() {
			return
		}
		cur := g.tab.Get()
		if cur.kind == gitPullRequestsTab || cur.kind == gitIssuesTab || cur.kind == gitActionsTab {
			g.tab.Set(gitTab{kind: gitLogTab})
		}
	})
	return core.View{TestID: "git-tool-window", Role: core.RoleRegion, Label: tr.Git(), Style: fill.Merge(core.Style{Overflow: core.Hidden}),
		StyleFunc: func() core.Style {
			return core.Style{Background: w.toolWindowSurface(cx), CornerRadius: w.metrics().radius}
		},
		Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Gap: 10, Padding: core.Edges{Left: 12, Right: 6}, FlexShrink: core.NoShrink}),
				StyleFunc: func() core.Style { return core.Style{Height: core.Pt(w.metrics().header)} },
				Children: []core.Node{
					core.Text{Content: tr.Git(), Style: core.Style{FontWeight: ui.Semibold, FontSize: bodySize + 0.5}},
					core.Scroll{Horizontal: true, HideIndicator: true, Style: fill.Merge(core.Style{Height: core.Pt(28)}),
						Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
							var tabs []gitTab
							if hasHead.Get() {
								if !nonModal.Get() {
									tabs = append(tabs, gitTab{kind: gitChangesTab})
									for _, tab := range w.gitStashTabs(tree) {
										if tab.kind != gitShelfTab || showShelfTab.Get() {
											tabs = append(tabs, tab)
										}
									}
								}
								tabs = append(tabs, gitTab{kind: gitLogTab})
							}
							tabs = append(tabs, g.logTabs.Get()...)
							if hasHead.Get() {
								tabs = append(tabs, gitTab{kind: gitConsoleTab}, gitTab{kind: gitWorktreesTab})
								curKind := activeTab.Get().kind
								if hasGitHub.Get() || (!w.gitRemotesReady(tree) && (curKind == gitPullRequestsTab || curKind == gitIssuesTab || curKind == gitActionsTab)) {
									tabs = append(tabs, gitTab{kind: gitPullRequestsTab}, gitTab{kind: gitIssuesTab}, gitTab{kind: gitActionsTab})
								}
							}
							nodes := make([]core.Node, 0, len(tabs))
							for _, tab := range tabs {
								title := tab.title(tr)
								selected := func() bool {
									return w.visibleGitTab(tree, g.tab.Get()) == tab
								}
								tabChildren := []core.Node{core.Text{Content: title, MaxLines: 1, Style: core.Style{FontSize: bodySize + 0.5, MaxWidth: core.Pt(175)}}}
								if badge := w.gitTabCountBadge(cx, tree, tab.kind); badge != nil {
									tabChildren = append(tabChildren, badge)
								}
								button := base.Button{Role: core.RoleTab, Label: title, Selected: selected,
									Style: row.Merge(core.Style{Gap: 4, Padding: core.Symmetric(0, 10), Height: core.Pt(24), CornerRadius: 5, BorderWidth: 1}),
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
									Children: tabChildren}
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

type gitLogLoadMoreGate struct {
	pending bool
}

func (g *gitLogLoadMoreGate) request(loading, hasMore bool) bool {
	if !hasMore {
		return false
	}
	if loading {
		g.pending = true
		return false
	}
	return true
}

func (g *gitLogLoadMoreGate) finish(hasMore bool) bool {
	if !g.pending {
		return false
	}
	g.pending = false
	return hasMore
}

func (g *gitLogLoadMoreGate) reset() {
	g.pending = false
}

func (w *workbench) gitLogView(cx *core.Scope, tree *projectTree, tab gitTab, searchRef *core.Ref) core.Node {
	tr, g := locales.For(cx), tree.git
	query := core.NewSignal(cx, g.logQueries[tab])
	regexSearch := core.NewSignal(cx, false)
	matchCase := core.NewSignal(cx, false)
	userFilter := core.NewSignal(cx, "")
	dateFilter := core.NewSignal(cx, gitLogDateFilter{})
	pathsFilter := core.NewSignalFunc(cx, []string(nil), slices.Equal)
	authors := core.NewSignalFunc(cx, []string(nil), slices.Equal)
	selfName := core.NewSignal(cx, "")
	limit := core.NewSignal(cx, gitLogPage)
	more := core.NewSignal(cx, false)
	loading := core.NewSignal(cx, true)
	var loadMoreGate gitLogLoadMoreGate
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
	selectedChange := core.NewSignal(cx, workspace.GitChange{})
	logFocused := core.NewSignal(cx, false)
	commitsFocused := core.NewSignal(cx, false)
	searchFocused := core.NewSignal(cx, false)
	listRef := &g.logListRef
	if searchRef == nil {
		searchRef = new(core.Ref)
	}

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

	resolveLogTargetRoot := func() string {
		if path != "" {
			if rootRel, _, ok := resolveFileGitRoot(tree, path); ok && rootRel != "" && rootRel != "." {
				return rootRel
			}
		}
		return ""
	}
	projectPathForLogFile := func(repoRel string) string {
		if repoRel == "" {
			return ""
		}
		if rootRel := resolveLogTargetRoot(); rootRel != "" {
			return filepath.ToSlash(filepath.Join(rootRel, repoRel))
		}
		return filepath.ToSlash(repoRel)
	}
	openLogRepo := func(rootRel string) (*workspace.Folder, error) {
		if rootRel != "" && rootRel != "." {
			return tree.root.GitRootFolder(rootRel)
		}
		return tree.root, nil
	}

	// Load authors and user identity for User filter & My Commits highlight.
	cx.Effect(func() {
		g.refresh.Get()
		targetRoot := resolveLogTargetRoot()
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			repo, err := openLogRepo(targetRoot)
			if err != nil {
				return
			}
			list, _ := repo.GitLogAuthors(ctx, 250)
			ident, _ := repo.GitUserIdentity(ctx)
			cx.Post(func() {
				if ctx.Err() == nil && projectTreeAlive(tree) {
					authors.Set(list)
					selfName.Set(strings.TrimSpace(ident.Name))
				}
			})
		}()
	})

	type gitLogQueryOpts struct {
		sortOrder   workspace.GitLogSortOrder
		firstParent bool
		noMerges    bool
	}
	logQueryOpts := core.NewMemo(cx, func() gitLogQueryOpts {
		o := g.logOptions.Get()
		return gitLogQueryOpts{sortOrder: o.SortOrder, firstParent: o.FirstParent, noMerges: o.NoMerges}
	})
	mergeFirstParentOpt := core.NewMemo(cx, func() bool {
		return g.logOptions.Get().MergeFirstParentDiff
	})

	cx.Effect(func() {
		message, maxCount := strings.TrimSpace(query.Get()), limit.Get()
		useRegex, caseSensitive := regexSearch.Get(), matchCase.Get()
		authorVal := strings.TrimSpace(userFilter.Get())
		df := dateFilter.Get()
		afterStr, beforeStr := df.bounds(cx.WallTime())
		filterPaths := pathsFilter.Get()
		qOpts := logQueryOpts.Get()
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
					history, err = repo.GitLogWithOptions(ctx, workspace.GitLogOptions{
						Ref:         revision,
						Path:        repoPath,
						Paths:       filterPaths,
						Query:       message,
						Regex:       useRegex,
						MatchCase:   caseSensitive,
						Author:      authorVal,
						After:       afterStr,
						Before:      beforeStr,
						SortOrder:   qOpts.sortOrder,
						FirstParent: qOpts.firstParent,
						NoMerges:    qOpts.noMerges,
						Limit:       maxCount + 1,
					})
				}
			}
			cx.Post(func() {
				if ctx.Err() != nil || !projectTreeAlive(tree) {
					return
				}
				loading.Set(false)
				if err != nil {
					loadMoreGate.reset()
					errText.Set(w.gitError(err))
					more.Set(false)
					commits.Set(nil)
					selection.Clear()
					return
				}
				hasMore := len(history) > maxCount && (historyCap == 0 || maxCount < historyCap)
				more.Set(hasMore)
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
				} else {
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
				}
				if loadMoreGate.finish(hasMore) {
					limit.Update(func(n int) int { return n + gitLogPage })
				}
			})
		}()
	})

	selectedCommits := func() []workspace.GitCommit {
		var chosen []workspace.GitCommit
		for _, candidate := range commits.Get() {
			if selection.Has(candidate.Hash) {
				chosen = append(chosen, candidate)
			}
		}
		return chosen
	}

	selectCommitHash := func(hash string) {
		if hash == "" {
			return
		}
		for _, c := range commits.Get() {
			if c.Hash == hash {
				selection.Set(hash)
				selection.SetCursor(hash)
				return
			}
		}
		// Commit not currently in loaded/filtered commits: clear filters and target it.
		cx.Batch(func() {
			loadMoreGate.reset()
			query.Set("")
			userFilter.Set("")
			dateFilter.Set(gitLogDateFilter{})
			pathsFilter.Set(nil)
			if tab.kind == gitLogTab {
				g.logBranch.Set(gitLogBranch{})
				g.logSelectFirst.Set(false)
				g.logTargetCommit.Set(hash)
			}
		})
	}

	goToParent := func() {
		chosen := selectedCommits()
		if len(chosen) == 0 || len(chosen[0].Parents) == 0 {
			return
		}
		selectCommitHash(chosen[0].Parents[0])
	}

	goToChild := func() {
		chosen := selectedCommits()
		if len(chosen) == 0 {
			return
		}
		target := chosen[0].Hash
		for _, c := range commits.Get() {
			if slices.Contains(c.Parents, target) {
				selectCommitHash(c.Hash)
				return
			}
		}
	}

	toggleBookmark := func() {
		chosen := selectedCommits()
		if len(chosen) == 0 {
			return
		}
		hash := chosen[0].Hash
		w.storeSetting(g.logBookmarks.Update(func(list []string) []string {
			next := slices.Clone(list)
			if idx := slices.Index(next, hash); idx >= 0 {
				return slices.Delete(next, idx, idx+1)
			}
			return append(next, hash)
		}))
	}

	openGoToRef := func() {
		w.openGitLogPrompt(&gitLogPromptState{
			tree:    tree,
			rootRel: resolveLogTargetRoot(),
			kind:    gitLogPromptGoToRef,
			onText: func(hash string) {
				selectCommitHash(hash)
				cx.Post(listRef.Focus)
			},
		})
	}

	// Shared commit details & patch state so Details column and toggleable Diff Preview column stay synced.
	details := core.NewSignalFunc(cx, workspace.GitCommitDetails{}, nil)
	detailsErr := core.NewSignal(cx, "")
	patch := core.NewSignal(cx, "")
	patchError := core.NewSignal(cx, "")
	primaryHash := func() string {
		if keys := selection.Keys(); len(keys) != 0 {
			if h, ok := keys[0].(string); ok {
				return h
			}
		}
		return ""
	}
	cx.Effect(func() {
		commit := primaryHash()
		targetRoot := resolveLogTargetRoot()
		mergeFirstParent := mergeFirstParentOpt.Get()
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		cx.Batch(func() {
			details.Set(workspace.GitCommitDetails{})
			selectedChange.Set(workspace.GitChange{})
			detailsErr.Set("")
		})
		if commit == "" {
			return
		}
		go func() {
			repo, err := openLogRepo(targetRoot)
			var result workspace.GitCommitDetails
			if err == nil {
				result, err = repo.GitCommitDetailsWithOptions(ctx, commit, workspace.GitCommitDetailsOptions{
					MergeFirstParent: mergeFirstParent,
				})
			}
			cx.Post(func() {
				if ctx.Err() != nil || !projectTreeAlive(tree) {
					return
				}
				if err != nil {
					detailsErr.Set(w.gitError(err))
				} else {
					details.Set(result)
				}
			})
		}()
	})
	cx.Effect(func() {
		commit, file := primaryHash(), selectedChange.Get()
		targetRoot := resolveLogTargetRoot()
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		patch.Set("")
		patchError.Set("")
		if commit == "" || file.Path == "" {
			return
		}
		go func() {
			repo, err := openLogRepo(targetRoot)
			var text string
			if err == nil {
				text, err = repo.GitCommitPatch(ctx, commit, file)
			}
			cx.Post(func() {
				if ctx.Err() != nil || !projectTreeAlive(tree) {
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

	openCommitFileDiff := func(filePath string) {
		commit := primaryHash()
		d := details.Get()
		all := d.Changes
		idx := slices.IndexFunc(all, func(f workspace.GitChange) bool { return f.Path == filePath })
		if idx < 0 || commit == "" {
			return
		}
		targetRoot := resolveLogTargetRoot()
		isRootCommit := len(d.Parents) == 0
		shortCommit := commit[:min(7, len(commit))]
		beforeImageLabel := commit + "~1"
		beforeTextLabel := shortCommit + "~1"
		if isRootCommit {
			beforeImageLabel = tr.GitDiffMissingFile()
			beforeTextLabel = tr.GitDiffMissingFile()
		}
		file := all[idx]
		if viewer.IsComparableImagePath(filePath) {
			beforePath := filePath
			if file.Original != "" {
				beforePath = file.Original
			}
			w.openGitImageDiff(&gitImageDiffSpec{
				tree:        tree,
				key:         "history-img\x00" + targetRoot + "\x00" + commit + "\x00" + filePath,
				path:        projectPathForLogFile(filePath),
				beforeLabel: beforeImageLabel,
				afterLabel:  commit,
				load: func(ctx context.Context) ([]byte, []byte, error) {
					repo, err := openLogRepo(targetRoot)
					if err != nil {
						return nil, nil, err
					}
					var before []byte
					if !isRootCommit {
						before, err = repo.GitShowBlob(ctx, commit+"~1", beforePath)
						if err != nil {
							return nil, nil, err
						}
					}
					after, err := repo.GitShowBlob(ctx, commit, filePath)
					return before, after, err
				},
			})
			return
		}
		navItems := make([]gitFileDiffItem, 0, len(all))
		startIdx := 0
		for _, f := range all {
			if viewer.IsComparableImagePath(f.Path) {
				continue
			}
			fCopy := f
			if f.Path == filePath {
				startIdx = len(navItems)
			}
			navItems = append(navItems, gitFileDiffItem{
				path:        fCopy.Path,
				localPath:   projectPathForLogFile(fCopy.Path),
				rootRel:     targetRoot,
				revision:    commit,
				noBlame:     fCopy.Index == 'D',
				beforeLabel: beforeTextLabel,
				afterLabel:  shortCommit,
				loadWithOptions: func(ctx context.Context, opts workspace.GitDiffOptions) (string, error) {
					repo, err := openLogRepo(targetRoot)
					if err != nil {
						return "", err
					}
					return repo.GitCommitPatchWithOptions(ctx, commit, fCopy, opts)
				},
			})
		}
		w.openGitFileDiff(&gitFileDiff{
			tree:        tree,
			key:         "history\x00" + targetRoot + "\x00" + commit + "\x00" + filePath,
			path:        filePath,
			localPath:   projectPathForLogFile(filePath),
			rootRel:     targetRoot,
			revision:    commit,
			noBlame:     file.Index == 'D',
			id:          "git-file-diff.patch",
			beforeLabel: beforeTextLabel,
			afterLabel:  shortCommit,
			files:       navItems,
			index:       startIdx,
			load: func(ctx context.Context) (string, error) {
				repo, err := openLogRepo(targetRoot)
				if err != nil {
					return "", err
				}
				return repo.GitCommitPatch(ctx, commit, file)
			},
			loadWithOptions: func(ctx context.Context, opts workspace.GitDiffOptions) (string, error) {
				repo, err := openLogRepo(targetRoot)
				if err != nil {
					return "", err
				}
				return repo.GitCommitPatchWithOptions(ctx, commit, file, opts)
			},
		})
	}

	handle := &gitLogHandle{
		selectedCommits: selectedCommits,
		selectedChange:  selectedChange.Get,
		openChangeDiff: func() {
			if f := selectedChange.Get(); f.Path != "" {
				openCommitFileDiff(f.Path)
			}
		},
		selectCommit:   selectCommitHash,
		goToParent:     goToParent,
		goToChild:      goToChild,
		goToRef:        openGoToRef,
		focusSearch:    func() { cx.Post(searchRef.Focus) },
		refresh:        func() { w.refreshGit(tree) },
		toggleBookmark: toggleBookmark,
	}
	g.activeLog = handle
	cx.Cleanup(func() {
		if g.activeLog == handle {
			g.activeLog = nil
		}
	})

	empty := core.Text{ContentFunc: func() string {
		if loading.Get() {
			return tr.Loading()
		}
		return tr.NoGitCommits()
	}, Style: core.Style{Padding: core.All(6)}, StyleFunc: ui.Colored(role(cx, "textMuted"))}

	resetLimit := func() {
		loadMoreGate.reset()
		limit.Set(gitLogPage)
	}
	resetPage := func() {
		selection.Clear()
		resetLimit()
	}
	filterState := &gitLogFilterState{
		tab:           tab,
		searchRef:     searchRef,
		query:         query,
		regex:         regexSearch,
		matchCase:     matchCase,
		user:          userFilter,
		date:          dateFilter,
		paths:         pathsFilter,
		authors:       authors,
		selfName:      selfName,
		limit:         limit,
		resetLimit:    resetLimit,
		branchVisible: branchVisible,
		searchFocused: searchFocused,
		clear:         resetPage,
		selected:      selectedCommits,
		selectCommit:  selectCommitHash,
		goToRef:       openGoToRef,
	}
	logFilterBar := w.gitLogFilterBar(cx, tree, filterState)

	detailsVisible := func() bool { return !g.logOptions.Get().HideDetails }
	diffVisible := func() bool { return !g.logOptions.Get().HideDiffPreview && len(selection.Keys()) > 0 }

	return core.View{
		Style:      fill,
		OnFocusIn:  func() { logFocused.Set(true); w.pane.Set(gitPaneID); g.activeLog = handle },
		OnFocusOut: func() { logFocused.Set(false) },
		Children: []core.Node{
			base.ResizablePanelGroup{Axis: base.Horizontal, TestID: "git-log.columns", Style: fill, HandleLabel: tr.ResizeGitLog(),
				HandleStyleFunc: ui.Filled(role(cx, "line")),
				OnLayout:        func(bounds core.Bounds) { panelWidth.Set(bounds.Size.Width) },
				Panels: []base.ResizablePanel{
					{TestID: "git-log.branch-column", MinSize: 170,
						Size: func() core.Points {
							pw := panelWidth.Get()
							if pw <= 0 {
								return 225
							}
							return max(core.Points(215), min(core.Points(245), pw*0.168))
						},
						Visible: branchVisible.Get, Children: []core.Node{w.gitLogBranches(cx, tree, branchVisible, resetPage)}},
					{MinSize: 240, Children: []core.Node{
						core.View{Style: fill, Children: []core.Node{
							logFilterBar,
							core.View{Style: core.Style{Height: core.Pt(1), FlexShrink: core.NoShrink}, StyleFunc: ui.Filled(role(cx, "line"))},
							notice(cx, "git-log-error", errText),
							w.gitLogCommitList(cx, tree, commits.Get, selection, listRef, commitsFocused, empty, selfName.Get, selectCommitHash, toggleBookmark, loading.Get, func() {
								if loadMoreGate.request(loading.Get(), more.Get()) {
									limit.Update(func(n int) int { return n + gitLogPage })
								}
							}),
						}},
					}},
					{TestID: "git-log.details-column", MinSize: 180, Visible: detailsVisible,
						Size: func() core.Points {
							pw := panelWidth.Get()
							if pw <= 0 {
								return 360
							}
							if diffVisible() {
								return pw * 0.21
							}
							return max(core.Points(340), pw*0.275)
						},
						Children: []core.Node{core.Show{When: func() bool { return len(selection.Keys()) > 0 },
							Then: func(cx *core.Scope) core.Node {
								return w.gitLogDetailsColumn(cx, tree, tab, resolveLogTargetRoot, projectPathForLogFile, primaryHash, details, detailsErr, selectedChange, openCommitFileDiff, selectCommitHash, resetPage)
							},
							Else: func(cx *core.Scope) core.Node { return gitPanelEmpty(cx, tr.GitSelectDetailsCommit) },
						}}},
					{TestID: "git-log.diff-column", MinSize: 140, Visible: diffVisible,
						Size: func() core.Points { return panelWidth.Get() * .21 },
						Children: []core.Node{
							w.gitLogDiffPreviewColumn(cx, tree, resolveLogTargetRoot, projectPathForLogFile, primaryHash, details, selectedChange, patch, patchError, openCommitFileDiff),
						}},
				}},
			core.Show{
				When: func() bool {
					return logFocused.Get() &&
						w.openDialog.Get() == "" && w.alertDialog.Get() == nil && !w.confirming
				},
				Then: func(cx *core.Scope) core.Node {
					cx.Effect(func() {
						w.keymap.Get()
						bind := func(id string, when core.KeyWhen) {
							a := w.actions.byID(id)
							if a.id == "" {
								return
							}
							a.keyWhen = when
							w.bindActionKeys(cx, a)
						}
						bind(gitLogGoToRefID, core.KeyAlways)
						bind(gitLogFocusTextFilterID, core.KeyAlways)
						bind(gitLogRefreshID, core.KeyAlways)
						bind(gitLogEditMessageID, core.KeyAlways)
						bind(gitLogToggleBookmarkID, core.KeyAlways)
						bind(gitLogToggleBookmarkMnemonicID, core.KeyAlways)
						bind(gitLogCopyRevisionID, core.KeyAlways)
						bind(gitLogCopyCommitSubjectID, core.KeyAlways)
						bind(gitLogNewBranchID, core.KeyAlways)
						bind(gitLogChangesShowDiffID, core.KeyAlways)
					})
					return nil
				},
			},
			core.Show{
				When: func() bool {
					return commitsFocused.Get() && !searchFocused.Get() &&
						w.openDialog.Get() == "" && w.alertDialog.Get() == nil && !w.confirming
				},
				Then: func(cx *core.Scope) core.Node {
					cx.Effect(func() {
						w.keymap.Get()
						bind := func(id string, when core.KeyWhen) {
							a := w.actions.byID(id)
							if a.id == "" {
								return
							}
							a.keyWhen = when
							w.bindActionKeys(cx, a)
						}
						bind(gitLogGoToChildID, core.KeyNotEditing)
						bind(gitLogGoToParentID, core.KeyNotEditing)
					})
					return nil
				},
			},
		},
	}
}

func compactGitChangeFolders(items []base.TreeItem) []base.TreeItem {
	result := make([]base.TreeItem, len(items))
	for i, item := range items {
		if len(item.Children) == 0 {
			result[i] = item
			continue
		}
		item.Children = compactGitChangeFolders(item.Children)
		for len(item.Children) == 1 && len(item.Children[0].Children) > 0 {
			child := item.Children[0]
			item.ID = child.ID
			item.Label = item.Label + "/" + child.Label
			item.Children = child.Children
		}
		result[i] = item
	}
	return result
}

func collectTreeFolderIDs(items []base.TreeItem) []string {
	var ids []string
	var walk func([]base.TreeItem)
	walk = func(nodes []base.TreeItem) {
		for _, n := range nodes {
			if len(n.Children) > 0 {
				ids = append(ids, n.ID)
				walk(n.Children)
			}
		}
	}
	walk(items)
	return ids
}

func (w *workbench) gitLogDetailsColumn(
	cx *core.Scope,
	tree *projectTree,
	tab gitTab,
	targetRoot func() string,
	projectPathForFile func(string) string,
	hash func() string,
	details *core.Signal[workspace.GitCommitDetails],
	detailsErr *core.Signal[string],
	selectedChange *core.Signal[workspace.GitChange],
	openDiff func(string),
	selectCommit func(string),
	resetPage func(),
) core.Node {
	tr, g := locales.For(cx), tree.git
	openRepo := func(rootRel string) (*workspace.Folder, error) {
		if rootRel != "" && rootRel != "." {
			return tree.root.GitRootFolder(rootRel)
		}
		return tree.root, nil
	}
	expanded := core.NewSignalFunc(cx, []string(nil), slices.Equal)

	fileTreeItems := core.NewMemoFunc(cx, func() []base.TreeItem {
		d := details.Get()
		rows := make([]base.TreeItem, 0, len(d.Changes))
		for _, file := range d.Changes {
			rows = append(rows, base.TreeItem{ID: file.Path, Label: filepath.ToSlash(file.Path)})
		}
		opts := g.logOptions.Get()
		if opts.FlatFiles {
			return rows
		}
		grouped := organizeGitChangeFolders("logfiles", rows)
		if !opts.DisableCompactFolders {
			grouped = compactGitChangeFolders(grouped)
		}
		return grouped
	}, nil)

	folderIDs := core.NewMemoFunc(cx, func() []string {
		if g.logOptions.Get().FlatFiles {
			return nil
		}
		return collectTreeFolderIDs(fileTreeItems.Get())
	}, slices.Equal)

	// Auto-expand directory tree folders only when the directory ID set actually changes.
	cx.Effect(func() {
		ids := folderIDs.Get()
		if len(ids) == 0 && g.logOptions.GetUntracked().FlatFiles {
			return
		}
		expanded.Set(ids)
	})

	fileMap := core.NewMemoFunc(cx, func() map[string]workspace.GitChange {
		d := details.Get()
		m := make(map[string]workspace.GitChange, len(d.Changes))
		for _, f := range d.Changes {
			m[f.Path] = f
		}
		return m
	}, nil)

	collectFolders := func() []string {
		return collectTreeFolderIDs(fileTreeItems.Get())
	}

	restoreFile := func(file workspace.GitChange, revert bool) {
		commit := hash()
		if commit == "" || w.gitWriteReason(tr) != "" {
			return
		}
		rootRel := targetRoot()
		short := commit[:min(7, len(commit))]
		title, prompt := tr.GitLogGetFromRevision(), tr.GitLogGetFromRevisionPrompt(file.Path, short)
		if revert {
			title, prompt = tr.GitLogRevertSelectedChanges(), tr.GitLogRevertSelectedPrompt(file.Path, short)
		}
		w.openConfirmDialog(title, prompt, title, revert, func() {
			w.saveBeforeClose(w.allTabs(), func(clean bool) {
				if !clean || w.project.Get() != tree || w.gitWriteReason(tr) != "" {
					return
				}
				w.gitMutation(tree, func(ctx context.Context) error {
					repo, err := openRepo(rootRel)
					if err != nil {
						return err
					}
					return repo.GitRestoreFileFromCommit(ctx, commit, file, revert)
				}, func(err error) {
					w.syncProject(tree)
					if err == nil {
						w.notify(tree, icons.Info, tr.GitLogRestoredFile(file.Path), "")
					}
				})
			})
		})
	}

	jumpSourceBtn := iconButton(cx, "git-log-files.jump-source", tr.GitJumpToSource, icons.AutoscrollToSource, 20, func() {
		if f := selectedChange.Get(); f.Path != "" {
			w.openFile(tree.root, projectPathForFile(f.Path), false)
		}
	})
	jumpSourceBtn.Disabled = func() bool { return selectedChange.Get().Path == "" }

	showDiffBtn := iconButton(cx, "git-log-files.diff", tr.ShowGitDiff, icons.Diff, 20, func() {
		if f := selectedChange.Get(); f.Path != "" {
			openDiff(f.Path)
		}
	})
	showDiffBtn.Disabled = func() bool { return selectedChange.Get().Path == "" }

	revertFileBtn := iconButton(cx, "git-log-files.revert", tr.GitLogRevertSelectedChanges, icons.Undo, 20, func() {
		if f := selectedChange.Get(); f.Path != "" {
			restoreFile(f, true)
		}
	})
	revertFileBtn.Disabled = func() bool { return selectedChange.Get().Path == "" || w.gitWriteReason(tr) != "" }

	togglePreviewBtn := iconButton(cx, "git-log-files.toggle-preview", tr.GitLogShowDiffPreview, icons.EditorPreview, 20, func() {
		w.storeSetting(g.logOptions.Update(func(p gitLogViewOptions) gitLogViewOptions {
			p.HideDiffPreview = !p.HideDiffPreview
			return p
		}))
	})
	togglePreviewBtn.Selected = func() bool { return !g.logOptions.Get().HideDiffPreview }
	togglePreviewBtn.StyleFunc = func() core.Style {
		style := hoverStyle(cx)
		if togglePreviewBtn.Selected() {
			style.Background = role(cx, "selection")()
		}
		return style
	}

	groupDirBtn := iconButton(cx, "git-log-files.group-dir", tr.GitLocalGroupByDirectory, icons.Changelist, 20, func() {
		w.storeSetting(g.logOptions.Update(func(p gitLogViewOptions) gitLogViewOptions {
			p.FlatFiles = !p.FlatFiles
			return p
		}))
	})
	groupDirBtn.Selected = func() bool { return !g.logOptions.Get().FlatFiles }

	filesViewOptsBtn := popupButton(iconButton(cx, "git-log-files.view-options", tr.GitLocalViewOptions, icons.Eye, 20, nil), func() []desktop.MenuItem {
		opts := g.logOptions.Get()
		update := func(fn func(*gitLogViewOptions)) {
			w.storeSetting(g.logOptions.Update(func(p gitLogViewOptions) gitLogViewOptions {
				fn(&p)
				return p
			}))
		}
		return []desktop.MenuItem{
			{Label: tr.GitLocalGroupByDirectory(), Checkable: true, Checked: !opts.FlatFiles,
				OnSelect: func() { update(func(p *gitLogViewOptions) { p.FlatFiles = !p.FlatFiles }) }},
			{Label: tr.GitLogCompactMiddlePackages(), Checkable: true, Checked: !opts.DisableCompactFolders,
				OnSelect: func() { update(func(p *gitLogViewOptions) { p.DisableCompactFolders = !p.DisableCompactFolders }) }},
			{Label: tr.GitLogMergeFirstParentDiff(), Checkable: true, Checked: opts.MergeFirstParentDiff,
				OnSelect: func() { update(func(p *gitLogViewOptions) { p.MergeFirstParentDiff = !p.MergeFirstParentDiff }) }},
			{Separator: true},
			{Label: tr.GitLogShowDiffPreview(), Checkable: true, Checked: !opts.HideDiffPreview,
				OnSelect: func() { update(func(p *gitLogViewOptions) { p.HideDiffPreview = !p.HideDiffPreview }) }},
		}
	})

	filesToolbar := core.View{
		TestID: "git-log-files.toolbar",
		Role:   core.RoleToolbar,
		Style:  row.Merge(core.Style{Gap: 2, Padding: core.Symmetric(0, 6), Height: core.Pt(32), FlexShrink: core.NoShrink}),
		Children: []core.Node{
			jumpSourceBtn,
			showDiffBtn,
			groupDirBtn,
			revertFileBtn,
			filesViewOptsBtn,
			core.Text{
				TestID: "git-log-files.summary",
				ContentFunc: func() string {
					d := details.Get()
					if d.Hash == "" {
						return ""
					}
					if len(d.Changes) == 0 {
						return tr.GitLocalFileCount("0")
					}
					var added, deleted int
					for _, st := range d.Stats {
						added += st.Added
						deleted += st.Deleted
					}
					count := tr.GitLocalFileCount(strconv.Itoa(len(d.Changes)))
					if len(d.Changes) == 1 {
						count = tr.GitLocalOneFile()
					}
					if added > 0 || deleted > 0 {
						return count + " (+" + strconv.Itoa(added) + "/-" + strconv.Itoa(deleted) + ")"
					}
					return count
				},
				MaxLines:  1,
				Style:     core.Style{FontSize: bodySize, Padding: core.Edges{Left: 4}, FlexShrink: core.NoShrink},
				StyleFunc: ui.Colored(role(cx, "textMuted")),
			},
			core.View{Style: fill},
			togglePreviewBtn,
			iconButton(cx, "git-log-files.expand", tr.StructureExpandAll, icons.ExpandAll, 20, func() { expanded.Set(collectFolders()) }),
			iconButton(cx, "git-log-files.collapse", tr.StructureCollapseAll, icons.CollapseAll, 20, func() { expanded.Set(nil) }),
		},
	}

	filesTree := base.Tree{
		TestID: "git-log-files", Label: tr.GitCommitFiles(), Style: fill, EstimatedSize: gitLogRowHeight,
		Expanded: expanded.Get, OnExpandedChange: expanded.Set,
		Empty: core.View{TestID: "git-log-files.empty", Style: fill},
		Selected: func() *string {
			if path := selectedChange.Get().Path; path != "" {
				return &path
			}
			return nil
		},
		Items: fileTreeItems.Get,
		OnSelectedChange: func(id string) {
			if file, ok := fileMap.Get()[id]; ok {
				selectedChange.Set(file)
			}
		},
		OnAction: func(id string) {
			if _, ok := fileMap.Get()[id]; ok {
				openDiff(id)
			}
		},
		ItemStyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{Padding: core.Symmetric(0, 4), Height: core.Pt(gitLogRowHeight), CornerRadius: 4,
				Hover: &core.Style{Background: p.SurfaceHover}, AriaSelected: &core.Style{Background: p.Selection}}
		},
		Row: func(cx *core.Scope, rowInfo base.TreeRow) core.Node {
			lookupFile := func() workspace.GitChange {
				entry := rowInfo.Entry()
				if entry.Folder {
					return workspace.GitChange{}
				}
				return fileMap.Get()[entry.ID]
			}
			lookupStat := func() workspace.GitDiffStat {
				entry := rowInfo.Entry()
				if entry.Folder {
					return workspace.GitDiffStat{}
				}
				return details.Get().Stats[entry.ID]
			}
			disclosure := base.Button{
				LabelFunc: tr.ToggleFolder,
				Style:     core.Style{Width: core.Pt(16), Height: core.Pt(16), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, CornerRadius: 3, FlexShrink: core.NoShrink},
				StyleFunc: func() core.Style {
					if !rowInfo.Entry().Folder {
						return core.Style{Display: core.DisplayNone}
					}
					return hoverStyle(cx)
				},
				OnPress: func(core.PressEvent) { rowInfo.Toggle() },
				Children: []core.Node{
					icons.ViewOf(func() icons.Name {
						if rowInfo.Expanded() {
							return icons.ChevronDown
						}
						return icons.ChevronRight
					}, 12, role(cx, "textMuted")),
				},
			}
			folderIcon := core.View{
				Style: core.Style{FlexShrink: core.NoShrink},
				StyleFunc: func() core.Style {
					if !rowInfo.Entry().Folder {
						return core.Style{Display: core.DisplayNone}
					}
					return core.Style{}
				},
				Children: []core.Node{icons.View(icons.Folder, 14, role(cx, "icon"))},
			}
			fileIcon := core.View{
				Style: core.Style{FlexShrink: core.NoShrink},
				StyleFunc: func() core.Style {
					if rowInfo.Entry().Folder {
						return core.Style{Display: core.DisplayNone}
					}
					return core.Style{}
				},
				Children: []core.Node{w.fileIconView(cx, "", func() string {
					entry := rowInfo.Entry()
					if entry.Folder {
						return ""
					}
					return entry.ID
				}, 14, role(cx, "textMuted"))},
			}
			return core.View{
				Style: row.Merge(core.Style{Gap: 4}),
				StyleFunc: func() core.Style {
					return core.Style{Padding: core.Edges{Left: 4 + 14*core.Points(rowInfo.Entry().Depth)}}
				},
				OnContextMenu: func(event core.ContextMenuEvent) {
					entry := rowInfo.Entry()
					if entry.Folder {
						return
					}
					file := fileMap.Get()[entry.ID]
					selectedChange.Set(file)
					commitHash := hash()
					rootRel := targetRoot()
					projPath := projectPathForFile(file.Path)
					commitObj := workspace.GitCommit{Hash: commitHash, Short: commitHash[:min(7, len(commitHash))]}
					writeDisabled := w.gitWriteReason(tr) != ""
					showPopupMenu(cx, []desktop.MenuItem{
						{Label: tr.ShowGitDiff(), OnSelect: func() { openDiff(entry.ID) }},
						{Label: tr.GitLogCompareWithLocal(), OnSelect: func() { w.openGitCompareCommitWithLocalInRoot(tree, rootRel, commitObj, file.Path, projPath) }},
						{Label: tr.GitJumpToSource(), OnSelect: func() { w.openFile(tree.root, projPath, false) }},
						{Separator: true},
						{Label: tr.GitCreatePatch(), OnSelect: func() {
							w.openGitPatch(tree, gitPatchOrigin{commits: []workspace.GitCommit{commitObj}, path: projPath})
						}},
						{Label: tr.GitCopyPatch(), OnSelect: func() {
							ctx := tree.ctx
							go func() {
								repo, err := openRepo(rootRel)
								var p string
								if err == nil {
									p, err = repo.GitCommitPatch(ctx, commitHash, file)
								}
								w.cx.Post(func() {
									if (ctx == nil || ctx.Err() == nil) && err == nil && p != "" {
										w.cx.SetClipboard(p)
										w.notify(tree, icons.Info, tr.GitPatchCopied(), "")
									}
								})
							}()
						}},
						{Separator: true},
						{Label: tr.GitLogRevertSelectedChanges(), Disabled: writeDisabled, OnSelect: func() { restoreFile(file, true) }},
						{Label: tr.GitLogGetFromRevision(), Disabled: writeDisabled, OnSelect: func() { restoreFile(file, false) }},
						{Separator: true},
						{Label: tr.ShowGitFileHistory(), OnSelect: func() { w.showGitFileHistory(tree, projPath) }},
						{Label: tr.GitLogCopyPath(), OnSelect: func() { cx.SetClipboard(filepath.ToSlash(projPath)) }},
					}, event.PagePosition, nil)
				},
				Children: []core.Node{
					disclosure,
					folderIcon,
					fileIcon,
					core.Text{
						ContentFunc: func() string {
							entry := rowInfo.Entry()
							if entry.Folder || g.logOptions.Get().FlatFiles {
								return entry.Label
							}
							return filepath.Base(entry.Label)
						},
						MaxLines: 1,
						Style:    fill.Merge(core.Style{FontSize: bodySize + 0.5, TextOverflow: core.EllipsizeTail}),
						StyleFunc: func() core.Style {
							if rowInfo.Entry().Folder {
								return core.Style{}
							}
							return core.Style{Color: role(cx, gitLocalFileColor(lookupFile()))()}
						},
					},
					core.Text{
						ContentFunc: func() string {
							st := lookupStat()
							if st.Binary || st.Added <= 0 {
								return ""
							}
							return "+" + strconv.Itoa(st.Added)
						},
						MaxLines: 1,
						Style:    core.Style{FontSize: labelSize, FontFamily: codeFont, FlexShrink: core.NoShrink},
						StyleFunc: func() core.Style {
							st := lookupStat()
							if st.Binary || st.Added <= 0 {
								return core.Style{Display: core.DisplayNone}
							}
							return core.Style{Color: role(cx, "vcsAdded")()}
						},
					},
					core.Text{
						ContentFunc: func() string {
							st := lookupStat()
							if st.Binary || st.Deleted <= 0 {
								return ""
							}
							return "-" + strconv.Itoa(st.Deleted)
						},
						MaxLines: 1,
						Style:    core.Style{FontSize: labelSize, FontFamily: codeFont, FlexShrink: core.NoShrink},
						StyleFunc: func() core.Style {
							st := lookupStat()
							if st.Binary || st.Deleted <= 0 {
								return core.Style{Display: core.DisplayNone}
							}
							return core.Style{Color: role(cx, "danger")()}
						},
					},
				},
			}
		},
	}

	metadataPanel := core.Scroll{
		TestID: "git-log.metadata",
		Style:  fill.Merge(core.Style{Padding: core.Symmetric(12, 14)}),
		Children: []core.Node{
			core.View{
				Style: core.Style{Gap: 6},
				Children: []core.Node{
					notice(cx, "git-log-details-error", detailsErr),
					core.Show{
						When: func() bool { return details.Get().Message != "" },
						Then: func(cx *core.Scope) core.Node {
							return core.Text{
								TestID:    "git-log-message",
								SpansFunc: w.gitIssueSpans(cx, tree, func() string { return details.Get().Message }),
								Style:     core.Style{FontWeight: ui.Semibold, FontSize: bodySize + 2, LineHeightEm: 1.38, Padding: core.Edges{Bottom: 2}},
								StyleFunc: ui.Colored(role(cx, "strong")),
							}
						},
					},
					core.Dynamic(func(cx *core.Scope) core.Node {
						d := details.Get()
						if d.Hash == "" {
							return nil
						}
						shortHash := d.Short
						if len(d.Hash) >= 8 {
							shortHash = d.Hash[:8]
						} else if shortHash == "" {
							shortHash = d.Hash
						}
						summaryItems := []core.Node{
							base.Button{
								TestID:  "git-log.meta-hash",
								Label:   shortHash,
								Tooltip: core.Text{Content: tr.GitCopyRevision() + " (" + d.Hash + ")"},
								Style:   core.Style{Padding: core.Symmetric(0, 1), CornerRadius: 3},
								StyleFunc: func() core.Style {
									s := hoverStyle(cx)
									s.Color = role(cx, "link")()
									return s
								},
								OnPress: func(core.PressEvent) { cx.SetClipboard(d.Hash) },
								Children: []core.Node{
									core.Text{Content: shortHash, Style: core.Style{FontFamily: codeFont, FontSize: bodySize}},
								},
							},
							core.Text{
								TestID:    "git-log.meta-author",
								Content:   d.AuthorName,
								Style:     core.Style{FontSize: bodySize},
								StyleFunc: ui.Colored(role(cx, "textMuted")),
							},
						}
						if d.AuthorEmail != "" {
							summaryItems = append(summaryItems, core.Text{
								Content:   "<" + d.AuthorEmail + ">",
								Style:     core.Style{FontSize: bodySize},
								StyleFunc: ui.Colored(role(cx, "textMuted")),
							})
						}
						if !d.AuthorDate.IsZero() {
							formatted := d.AuthorDate.Local().Format("2006/01/02 15:04:05")
							summaryItems = append(summaryItems, core.Text{
								TestID:    "git-log.meta-date",
								Content:   tr.GitLogMetaOnDate(formatted),
								Style:     core.Style{FontSize: bodySize},
								StyleFunc: ui.Colored(role(cx, "textMuted")),
							})
						}
						rows := []core.Node{
							core.View{
								Style:    row.Merge(core.Style{Gap: 4, RowGap: 3, Wrap: core.Wrap, AlignItems: core.AlignCenter}),
								Children: summaryItems,
							},
						}
						if d.CommitterName != "" && (d.CommitterName != d.AuthorName || d.CommitterEmail != d.AuthorEmail) {
							committerBase := d.CommitterName
							if d.CommitterEmail != "" {
								committerBase += " <" + d.CommitterEmail + ">"
							}
							line := tr.GitLogMetaCommittedBy(committerBase)
							if !d.CommitterDate.IsZero() {
								line += " " + tr.GitLogMetaOnDate(d.CommitterDate.Local().Format("2006/01/02 15:04:05"))
							}
							rows = append(rows, core.Text{
								TestID:    "git-log.meta-committer",
								Content:   line,
								MaxLines:  1,
								Style:     core.Style{FontSize: bodySize, TextOverflow: core.EllipsizeTail},
								StyleFunc: ui.Colored(role(cx, "textMuted")),
							})
						}
						if len(d.Parents) > 0 {
							parentLabel := tr.GitLogMetaParent()
							if len(d.Parents) > 1 {
								parentLabel = tr.GitLogMetaMergedFrom()
							}
							parentItems := []core.Node{
								core.Text{
									TestID:    "git-log.meta-parents-label",
									Content:   parentLabel,
									MaxLines:  1,
									Style:     core.Style{FontSize: bodySize, FlexShrink: core.NoShrink},
									StyleFunc: ui.Colored(role(cx, "textMuted")),
								},
							}
							for i, pHash := range d.Parents {
								pFull := pHash
								pID := pFull[:min(7, len(pFull))]
								pDisplay := pFull[:min(8, len(pFull))]
								btn := base.Button{
									TestID: "git-log.parent." + pID,
									Label:  pDisplay,
									Style:  core.Style{Padding: core.Symmetric(0, 1), CornerRadius: 3},
									StyleFunc: func() core.Style {
										s := hoverStyle(cx)
										s.Color = role(cx, "link")()
										return s
									},
									OnPress: func(core.PressEvent) { selectCommit(pFull) },
									Children: []core.Node{
										core.Text{Content: pDisplay, Style: core.Style{FontFamily: codeFont, FontSize: bodySize}},
									},
								}
								if i < len(d.Parents)-1 {
									parentItems = append(parentItems, core.View{
										Style: row.Merge(core.Style{Gap: 0, FlexShrink: core.NoShrink}),
										Children: []core.Node{
											btn,
											core.Text{
												Content:   ",",
												Style:     core.Style{FontSize: bodySize},
												StyleFunc: ui.Colored(role(cx, "textMuted")),
											},
										},
									})
								} else {
									parentItems = append(parentItems, btn)
								}
							}
							rows = append(rows, core.View{
								TestID:   "git-log.meta-parents",
								Style:    row.Merge(core.Style{Gap: 4, RowGap: 3, Wrap: core.Wrap, AlignItems: core.AlignCenter}),
								Children: parentItems,
							})
						}
						if d.Head || len(d.Refs) > 0 {
							refNodes := make([]core.Node, 0, len(d.Refs)+1)
							if d.Head {
								refNodes = append(refNodes, core.View{
									Style: row.Merge(core.Style{Gap: 4, FlexShrink: core.NoShrink}),
									Children: []core.Node{
										icons.View(icons.CurrentBranch, 13, nil),
										core.Text{
											Content:   "HEAD",
											MaxLines:  1,
											Style:     core.Style{FontSize: bodySize},
											StyleFunc: ui.Colored(role(cx, "textMuted")),
										},
									},
								})
							}
							for _, ref := range d.Refs {
								icon, colorRole := gitLogCommitRefBadgeVisual(ref)
								refNodes = append(refNodes, core.View{
									Style: row.Merge(core.Style{Gap: 4, FlexShrink: core.NoShrink}),
									Children: []core.Node{
										icons.View(icon, 13, role(cx, colorRole)),
										core.Text{
											Content:   ref.Name,
											MaxLines:  1,
											Style:     core.Style{FontSize: bodySize},
											StyleFunc: ui.Colored(role(cx, "textMuted")),
										},
									},
								})
							}
							rows = append(rows, core.View{
								TestID:   "git-log.meta-refs",
								Style:    row.Merge(core.Style{Gap: 10, RowGap: 3, Wrap: core.Wrap, AlignItems: core.AlignCenter, Padding: core.Edges{Top: 1}}),
								Children: refNodes,
							})
						}
						containingRefs := d.ContainingRefs
						if len(containingRefs) == 0 && len(d.Branches) > 0 {
							containingRefs = make([]workspace.GitContainingRef, 0, len(d.Branches))
							for _, bName := range d.Branches {
								containingRefs = append(containingRefs, workspace.GitContainingRef{
									FullName:  "refs/heads/" + bName,
									ShortName: bName,
								})
							}
						}
						if len(containingRefs) > 0 {
							sortedRefs := slices.Clone(containingRefs)
							headFull := ""
							if h := g.head.Get(); h != nil && h.Branch != "" {
								headFull = "refs/heads/" + h.Branch
							}
							slices.SortFunc(sortedRefs, func(a, b workspace.GitContainingRef) int {
								if a.FullName == headFull && b.FullName != headFull {
									return -1
								}
								if b.FullName == headFull && a.FullName != headFull {
									return 1
								}
								aRemote := a.IsRemote || strings.HasPrefix(a.FullName, "refs/remotes/")
								bRemote := b.IsRemote || strings.HasPrefix(b.FullName, "refs/remotes/")
								if aRemote != bRemote {
									if !aRemote {
										return -1
									}
									return 1
								}
								return strings.Compare(strings.ToLower(a.ShortName), strings.ToLower(b.ShortName))
							})
							const maxShownBranches = 12
							shown := sortedRefs
							extraCount := 0
							if len(shown) > maxShownBranches {
								extraCount = len(shown) - maxShownBranches
								shown = shown[:maxShownBranches]
							}
							branchNodes := []core.Node{
								core.Text{
									TestID:    "git-log.meta-branches-label",
									Content:   tr.GitLogMetaContainingBranches(),
									Style:     core.Style{FontSize: bodySize, FlexShrink: core.NoShrink},
									StyleFunc: ui.Colored(role(cx, "textMuted")),
								},
							}
							for i, item := range shown {
								ref := item
								btn := base.Button{
									TestID: "git-log.meta-branch." + ref.ShortName,
									Label:  ref.ShortName,
									Style:  core.Style{Padding: core.Symmetric(0, 1), CornerRadius: 3},
									StyleFunc: func() core.Style {
										s := hoverStyle(cx)
										s.Color = role(cx, "link")()
										return s
									},
									OnPress: func(core.PressEvent) {
										target := gitLogBranch{ref: ref.FullName, label: ref.ShortName}
										if tab.kind != gitLogTab {
											w.cx.Batch(func() {
												tree.git.logSelectFirst.Set(true)
												tree.git.logBranch.Set(target)
											})
											w.showGitTab(tree, gitTab{kind: gitLogTab})
											return
										}
										w.selectGitLogBranch(tree, target, resetPage)
									},
									Children: []core.Node{
										core.Text{Content: ref.ShortName, Style: core.Style{FontSize: bodySize}},
									},
								}
								if i < len(shown)-1 {
									branchNodes = append(branchNodes, core.View{
										Style: row.Merge(core.Style{Gap: 0, FlexShrink: core.NoShrink}),
										Children: []core.Node{
											btn,
											core.Text{
												Content:   ",",
												Style:     core.Style{FontSize: bodySize},
												StyleFunc: ui.Colored(role(cx, "textMuted")),
											},
										},
									})
								} else {
									branchNodes = append(branchNodes, btn)
								}
							}
							if extraCount > 0 {
								branchNodes = append(branchNodes, core.Text{
									Content:   "+" + strconv.Itoa(extraCount),
									Style:     core.Style{FontSize: bodySize},
									StyleFunc: ui.Colored(role(cx, "textMuted")),
								})
							}
							rows = append(rows, core.View{
								TestID:   "git-log.meta-branches",
								Style:    row.Merge(core.Style{Gap: 4, RowGap: 3, Wrap: core.Wrap, AlignItems: core.AlignCenter}),
								Children: branchNodes,
							})
						}
						return core.View{Style: core.Style{Gap: 5}, Children: rows}
					}),
				},
			},
		},
	}

	detailsHeight := core.NewSignal[core.Points](cx, 0)
	return base.ResizablePanelGroup{
		Axis:            base.Vertical,
		TestID:          "git-log.details-split",
		Style:           fill,
		HandleLabel:     tr.ResizeGitDiff(),
		HandleStyleFunc: ui.Filled(role(cx, "line")),
		OnLayout:        func(b core.Bounds) { detailsHeight.Set(b.Size.Height) },
		Panels: []base.ResizablePanel{
			{MinSize: 90, Size: func() core.Points {
				if h := detailsHeight.Get(); h > 0 {
					return h * 0.58
				}
				return 255
			}, Children: []core.Node{
				core.View{Style: fill, Children: []core.Node{
					filesToolbar,
					core.View{Style: core.Style{Height: core.Pt(1), FlexShrink: core.NoShrink}, StyleFunc: ui.Filled(role(cx, "line"))},
					filesTree,
				}},
			}},
			{MinSize: 90, Children: []core.Node{metadataPanel}},
		},
	}
}

func (w *workbench) gitLogDiffPreviewColumn(
	cx *core.Scope,
	tree *projectTree,
	targetRoot func() string,
	projectPathForFile func(string) string,
	hash func() string,
	details *core.Signal[workspace.GitCommitDetails],
	selectedChange *core.Signal[workspace.GitChange],
	patch *core.Signal[string],
	patchError *core.Signal[string],
	openDiff func(string),
) core.Node {
	tr, g := locales.For(cx), tree.git
	openRepo := func(rootRel string) (*workspace.Folder, error) {
		if rootRel != "" && rootRel != "." {
			return tree.root.GitRootFolder(rootRel)
		}
		return tree.root, nil
	}
	return core.View{
		Style: fill,
		Children: []core.Node{
			core.View{
				Style: row.Merge(core.Style{Gap: 4, Padding: core.Symmetric(2, 6), Height: core.Pt(26), FlexShrink: core.NoShrink}),
				Children: []core.Node{
					core.Text{
						ContentFunc: func() string {
							if f := selectedChange.Get(); f.Path != "" {
								return filepath.ToSlash(f.Path)
							}
							return tr.GitLogShowDiffPreview()
						},
						MaxLines:  1,
						Style:     fill.Merge(core.Style{FontSize: labelSize, TextOverflow: core.EllipsizeTail}),
						StyleFunc: ui.Colored(role(cx, "textMuted")),
					},
					core.Show{When: func() bool { return selectedChange.Get().Path != "" }, Then: func(cx *core.Scope) core.Node {
						return iconButton(cx, "git-log.open-diff-viewer", tr.ShowGitDiff, icons.ExternalLink, 20, func() {
							openDiff(selectedChange.Get().Path)
						})
					}},
					iconButton(cx, "git-log.close-diff-preview", tr.GitLogCloseDiffPreview, icons.Close, 20, func() {
						w.storeSetting(g.logOptions.Update(func(p gitLogViewOptions) gitLogViewOptions {
							p.HideDiffPreview = true
							return p
						}))
					}),
				},
			},
			core.View{Style: core.Style{Height: core.Pt(1)}, StyleFunc: ui.Filled(role(cx, "line"))},
			notice(cx, "git-log-patch-error", patchError),
			func() core.Node {
				previewMode := core.NewMemo(cx, func() string {
					commit, file := hash(), selectedChange.Get()
					if commit == "" || file.Path == "" {
						return "empty"
					}
					if viewer.IsComparableImagePath(file.Path) {
						return "image:" + targetRoot() + "\x00" + commit + "\x00" + file.Path
					}
					return "diff"
				})
				return core.Dynamic(func(cx *core.Scope) core.Node {
					mode := previewMode.Get()
					if mode == "empty" {
						return gitPanelEmpty(cx, tr.GitLogSelectFilePreview)
					}
					if strings.HasPrefix(mode, "image:") {
						commit, file := hash(), selectedChange.GetUntracked()
						beforePath := file.Path
						if file.Original != "" {
							beforePath = file.Original
						}
						rootRel := targetRoot()
						isRootCommit := len(details.Get().Parents) == 0
						beforeLabel := commit + "~1"
						if isRootCommit {
							beforeLabel = tr.GitDiffMissingFile()
						}
						return w.gitImageDiffView(cx, &gitImageDiffSpec{
							tree:        tree,
							key:         "log-inline-img\x00" + rootRel + "\x00" + commit + "\x00" + file.Path,
							path:        projectPathForFile(file.Path),
							beforeLabel: beforeLabel,
							afterLabel:  commit,
							load: func(ctx context.Context) ([]byte, []byte, error) {
								repo, err := openRepo(rootRel)
								if err != nil {
									return nil, nil, err
								}
								var before []byte
								if !isRootCommit {
									before, err = repo.GitShowBlob(ctx, commit+"~1", beforePath)
									if err != nil {
										return nil, nil, err
									}
								}
								after, err := repo.GitShowBlob(ctx, commit, file.Path)
								return before, after, err
							},
						})
					}
					return diff.View{
						TestID: "git-log-diff", Patch: patch.Get, Unified: true, Selectable: true, SoftWrap: true,
						StylesFunc: w.gitDiffStyles(cx),
						FontFamily: codeFont, FontSize: bodySize, SeparatorHeight: 22, Style: fill,
					}
				})
			}(),
		},
	}
}
