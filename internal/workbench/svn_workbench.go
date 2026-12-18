package workbench

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	svnPaneID    = "subversion"
	svnToolID    = "toolwindow.subversion"
	svnUpdateID  = "vcs.svn.update"
	svnCommitID  = "vcs.svn.commit"
	svnRefreshID = "vcs.svn.refresh"
)

type svnTabKind uint8

const (
	svnChangesTab svnTabKind = iota
	svnLogTab
	svnBlameTab
	svnShelfTab
	svnRepoTab
	svnMergePropsTab
)

type projectSVN struct {
	available      *core.Signal[bool]
	notInstalled   *core.Signal[bool]
	info           *core.Signal[*workspace.SVNInfo]
	changes        *core.Signal[[]workspace.SVNChange]
	selectedPaths  *core.Signal[map[string]bool]
	activePath     *core.Signal[string]
	diffText       *core.Signal[string]
	propDiffMode   *core.Signal[bool]
	commitMessage  *core.Signal[string]
	logEntries     *core.Signal[[]workspace.SVNLogEntry]
	selectedLogRev *core.Signal[string]
	logDiffText    *core.Signal[string]
	blameTarget    *core.Signal[string]
	blameLines     *core.Signal[[]workspace.SVNBlameLine]
	shelves        *core.Persisted[[]workspace.SVNShelf]
	selectedShelf  *core.Signal[string]
	repoURL        *core.Signal[string]
	repoEntries    *core.Signal[[]workspace.SVNRepoEntry]
	mergeSourceURL *core.Signal[string]
	eligibleRevs   *core.Signal[[]string]
	mergeRevsInput *core.Signal[string]
	mergeReverse   *core.Signal[bool]
	mergeDryRun    *core.Signal[bool]
	ignoreTarget   *core.Signal[string]
	ignorePatterns *core.Signal[string]
	propsMap       *core.Signal[map[string]string]
	propDiffOutput *core.Signal[string]
	tab            *core.Signal[svnTabKind]
	updateOpen     *core.Signal[bool]
	exportOpen     *core.Signal[bool]
	busy           *core.Signal[bool]
	refresh        *core.Signal[uint64]
	errorMessage   *core.Signal[string]
	statusMessage  *core.Signal[string]
	contentRef     core.Ref
}

func newProjectSVN(cx *core.Scope, canonical string) *projectSVN {
	return &projectSVN{
		available:      core.NewSignal(cx, false),
		notInstalled:   core.NewSignal(cx, false),
		info:           core.NewSignal(cx, (*workspace.SVNInfo)(nil)),
		changes:        core.NewSignalFunc(cx, []workspace.SVNChange(nil), slices.Equal),
		selectedPaths:  core.NewSignalFunc(cx, map[string]bool{}, maps.Equal),
		activePath:     core.NewSignal(cx, ""),
		diffText:       core.NewSignal(cx, ""),
		propDiffMode:   core.NewSignal(cx, false),
		commitMessage:  core.NewSignal(cx, ""),
		logEntries:     core.NewSignalFunc(cx, []workspace.SVNLogEntry(nil), nil),
		selectedLogRev: core.NewSignal(cx, ""),
		logDiffText:    core.NewSignal(cx, ""),
		blameTarget:    core.NewSignal(cx, ""),
		blameLines:     core.NewSignalFunc(cx, []workspace.SVNBlameLine(nil), slices.Equal),
		shelves:        core.NewPersisted(cx, "svnShelves:"+canonical, []workspace.SVNShelf(nil), core.PersistOptions{}),
		selectedShelf:  core.NewSignal(cx, ""),
		repoURL:        core.NewSignal(cx, ""),
		repoEntries:    core.NewSignalFunc(cx, []workspace.SVNRepoEntry(nil), slices.Equal),
		mergeSourceURL: core.NewSignal(cx, ""),
		eligibleRevs:   core.NewSignalFunc(cx, []string(nil), slices.Equal),
		mergeRevsInput: core.NewSignal(cx, ""),
		mergeReverse:   core.NewSignal(cx, false),
		mergeDryRun:    core.NewSignal(cx, false),
		ignoreTarget:   core.NewSignal(cx, "."),
		ignorePatterns: core.NewSignal(cx, ""),
		propsMap:       core.NewSignalFunc(cx, map[string]string{}, maps.Equal),
		propDiffOutput: core.NewSignal(cx, ""),
		tab:            core.NewSignal(cx, svnChangesTab),
		updateOpen:     core.NewSignal(cx, false),
		exportOpen:     core.NewSignal(cx, false),
		busy:           core.NewSignal(cx, false),
		refresh:        core.NewSignal(cx, uint64(0)),
		errorMessage:   core.NewSignal(cx, ""),
		statusMessage:  core.NewSignal(cx, ""),
	}
}

func (w *workbench) svnActions(projectRequired func(locales.Messages) string) actionCatalog {
	return actionCatalog{
		{
			id:       svnToolID,
			label:    locales.Messages.Subversion,
			menu:     locales.Messages.ViewMenu,
			keywords: []string{"svn", "subversion", "vcs", "working copy"},
			reason:   projectRequired,
			run:      w.toggleSVN,
		},
		{
			id:       svnRefreshID,
			label:    locales.Messages.RefreshGit,
			menu:     locales.Messages.Subversion,
			keywords: []string{"svn", "subversion", "refresh", "status"},
			reason:   projectRequired,
			run: func() {
				if tree := w.project.Get(); tree != nil && tree.svn != nil {
					tree.svn.refresh.Update(func(n uint64) uint64 { return n + 1 })
				}
			},
		},
		{
			id:       svnUpdateID,
			label:    locales.Messages.SvnUpdate,
			menu:     locales.Messages.Subversion,
			keywords: []string{"svn", "subversion", "update"},
			reason: func(tr locales.Messages) string {
				if why := projectRequired(tr); why != "" {
					return why
				}
				return w.trustedProjectReason(tr)
			},
			run: func() {
				tree := w.project.Get()
				if tree == nil || tree.svn == nil {
					return
				}
				tree.docks.show(svnPaneID)
				tree.svn.tab.Set(svnChangesTab)
				tree.svn.updateOpen.Set(true)
			},
		},
		{
			id:       svnCommitID,
			label:    locales.Messages.SvnCommit,
			menu:     locales.Messages.Subversion,
			keywords: []string{"svn", "subversion", "commit"},
			reason: func(tr locales.Messages) string {
				if why := projectRequired(tr); why != "" {
					return why
				}
				return w.trustedProjectReason(tr)
			},
			run: func() {
				tree := w.project.Get()
				if tree == nil || tree.svn == nil {
					return
				}
				tree.docks.show(svnPaneID)
				tree.svn.tab.Set(svnChangesTab)
			},
		},
	}
}

func (w *workbench) toggleSVN() {
	tree := w.project.Get()
	if tree == nil || tree.svn == nil {
		return
	}
	if w.hideFocusedDock(tree, svnPaneID) {
		return
	}
	tree.svn.refresh.Update(func(n uint64) uint64 { return n + 1 })
	tree.docks.show(svnPaneID)
	w.focusDock(tree, svnPaneID, tree.svn.contentRef.Focus)
}

func (w *workbench) watchSVN(cx *core.Scope, tree *projectTree) {
	s := tree.svn
	if s == nil {
		return
	}
	cx.Effect(func() {
		s.refresh.Get()
		hasWC := tree.root.HasSVNWorkingCopy()
		s.available.Set(hasWC)
		if !hasWC {
			s.info.Set(nil)
			s.changes.Set(nil)
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		ctx = tree.root.SVNOperationContext(ctx)
		go func() {
			info, infoErr := tree.root.SVNInfo(ctx)
			changes, stErr := tree.root.SVNStatus(ctx)
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != tree {
					return
				}
				if errors.Is(infoErr, workspace.ErrSVNNotInstalled) || errors.Is(stErr, workspace.ErrSVNNotInstalled) {
					s.notInstalled.Set(true)
					s.info.Set(nil)
					s.changes.Set(nil)
					return
				}
				s.notInstalled.Set(false)
				if infoErr == nil {
					cp := info
					s.info.Set(&cp)
					if s.repoURL.Get() == "" && info.URL != "" {
						s.repoURL.Set(info.URL)
					}
				}
				if stErr != nil {
					s.errorMessage.Set(stErr.Error())
					return
				}
				s.errorMessage.Set("")
				s.changes.Set(changes)
				curSel := maps.Clone(s.selectedPaths.Get())
				nextSel := make(map[string]bool, len(changes))
				for _, ch := range changes {
					if v, existed := curSel[ch.Path]; existed {
						nextSel[ch.Path] = v
					} else {
						nextSel[ch.Path] = ch.ItemStatus != "unversioned"
					}
				}
				s.selectedPaths.Set(nextSel)
				if s.activePath.Get() == "" && len(changes) > 0 {
					s.activePath.Set(changes[0].Path)
				}
			})
		}()
	})
}

func (w *workbench) svnToolWindowView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	s := tree.svn
	if s == nil {
		return nil
	}
	tabs := []struct {
		kind  svnTabKind
		id    string
		label func() string
	}{
		{svnChangesTab, "svn.tab.changes", tr.SvnLocalChanges},
		{svnLogTab, "svn.tab.log", tr.SvnLog},
		{svnBlameTab, "svn.tab.blame", tr.SvnAnnotate},
		{svnShelfTab, "svn.tab.shelf", tr.SvnShelf},
		{svnRepoTab, "svn.tab.repo", tr.SvnRepoBrowser},
		{svnMergePropsTab, "svn.tab.merge", tr.SvnMergeProps},
	}

	tabNodes := make([]core.Node, 0, len(tabs))
	for _, t := range tabs {
		tk := t
		selected := func() bool { return s.tab.Get() == tk.kind }
		tabNodes = append(tabNodes, base.Button{
			TestID:   tk.id,
			Role:     core.RoleTab,
			LabelFunc: tk.label,
			Selected: selected,
			Style:    row.Merge(core.Style{Padding: core.Symmetric(0, 9), Height: core.Pt(22), CornerRadius: 6, BorderWidth: 1}),
			StyleFunc: func() core.Style {
				style := hoverStyle(cx)
				style.BorderColor = core.Transparent
				style.Color = role(cx, "strong")()
				if selected() {
					style.Background, style.BorderColor = role(cx, "tabFill")(), role(cx, "tabEdge")()
				}
				return style
			},
			OnPress:  func(core.PressEvent) { s.tab.Set(tk.kind) },
			Children: []core.Node{core.Text{ContentFunc: tk.label, MaxLines: 1}},
		})
	}

	return core.View{TestID: "svn-tool-window", Ref: &s.contentRef, Role: core.RoleRegion, Label: tr.SvnToolWindow(),
		Style: fill.Merge(core.Style{Overflow: core.Hidden}),
		StyleFunc: func() core.Style {
			return core.Style{Background: w.toolWindowSurface(cx), CornerRadius: w.metrics().radius}
		},
		Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Height: core.Pt(39), Gap: 10, Padding: core.Edges{Left: 12, Right: 6}}), Children: []core.Node{
				icons.View(icons.Branch, 16, ui.Inherited),
				core.Text{ContentFunc: tr.SvnToolWindow, Style: core.Style{FontWeight: ui.Semibold}},
				core.Scroll{Horizontal: true, HideIndicator: true, Style: fill.Merge(core.Style{Height: core.Pt(28)}),
					Children: []core.Node{core.View{Role: core.RoleTabList, Label: tr.SvnToolWindow(), Style: row.Merge(core.Style{Gap: 2}), Children: tabNodes}}},
				core.Show{When: func() bool { return s.info.Get() != nil }, Then: func(cx *core.Scope) core.Node {
					return core.Text{
						TestID: "svn.wc-info", MaxLines: 1,
						Style:     core.Style{FontSize: labelSize, MaxWidth: core.Pt(240)},
						StyleFunc: ui.Colored(role(cx, "textMuted")),
						ContentFunc: func() string {
							if info := s.info.Get(); info != nil {
								return tr.SvnWorkingCopyInfo(info.Revision, info.URL)
							}
							return ""
						},
					}
				}},
				w.dockControls(cx, tree, svnPaneID, "svn.hide", tr.HideToolWindow),
			}},
			core.View{Style: core.Style{Height: core.Pt(1), AlignSelf: core.AlignStretch}, StyleFunc: ui.Filled(role(cx, "line"))},
			notice(cx, "svn.error", s.errorMessage),
			core.Show{When: func() bool { return s.statusMessage.Get() != "" }, Then: func(cx *core.Scope) core.Node {
				return core.View{TestID: "svn.status", Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(4, 10), Borders: core.Edges{Bottom: 1}}),
					StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")(), Background: role(cx, "inactiveRow")()} },
					Children: []core.Node{
						icons.View(icons.Info, 14, role(cx, "accent")),
						core.Text{Role: core.RoleStatus, ContentFunc: s.statusMessage.Get, Style: core.Style{FontSize: labelSize, FlexShrink: core.Shrink(1)}},
					}}
			}},
			core.Dynamic(func(cx *core.Scope) core.Node {
				if s.notInstalled.Get() {
					return core.View{TestID: "svn.not-installed", Style: fill.Merge(center).Merge(core.Style{Gap: 8, Padding: core.All(16)}), Children: []core.Node{
						core.Text{ContentFunc: tr.SvnNotInstalled, StyleFunc: ui.Colored(role(cx, "textMuted"))},
						ui.Button{TestID: "svn.open-settings", TextFunc: tr.Settings, Variant: ui.ButtonOutline,
							OnPress: func() { w.showSettingsPage(svnSettingsPage) }},
					}}
				}
				if !s.available.Get() && s.tab.Get() != svnRepoTab {
					return gitPanelEmpty(cx, tr.SvnNoWorkingCopy)
				}
				switch s.tab.Get() {
				case svnLogTab:
					return w.svnLogView(cx, tree, s)
				case svnBlameTab:
					return w.svnBlameView(cx, tree, s)
				case svnShelfTab:
					return w.svnShelfView(cx, tree, s)
				case svnRepoTab:
					return w.svnRepoBrowserView(cx, tree, s)
				case svnMergePropsTab:
					return w.svnMergePropsView(cx, tree, s)
				default:
					return w.svnLocalChangesView(cx, tree, s)
				}
			}),
			w.svnUpdateDialog(cx, tree, s),
			w.svnExportDialog(cx, tree, s),
		}}
}

func svnCheckedPaths(s *projectSVN) []string {
	var paths []string
	sel := s.selectedPaths.Get()
	for _, ch := range s.changes.Get() {
		if sel[ch.Path] {
			paths = append(paths, ch.Path)
		}
	}
	return paths
}

func (w *workbench) runSVNWrite(tree *projectTree, s *projectSVN, op func(ctx context.Context) (string, error), after func()) {
	if s.busy.Get() || !tree.trusted.Get() {
		if !tree.trusted.Get() {
			s.errorMessage.Set(locales.For(w.cx).ProjectRestricted())
		}
		return
	}
	s.busy.Set(true)
	s.errorMessage.Set("")
	s.statusMessage.Set("")
	go func() {
		ctx := tree.root.SVNOperationContext(w.cx.Context())
		out, err := op(ctx)
		w.cx.Post(func() {
			s.busy.Set(false)
			if err != nil {
				s.errorMessage.Set(err.Error())
				return
			}
			if trimmed := strings.TrimSpace(out); trimmed != "" {
				first, _, _ := strings.Cut(trimmed, "\n")
				s.statusMessage.Set(first)
			}
			if after != nil {
				after()
			}
			s.refresh.Update(func(n uint64) uint64 { return n + 1 })
		})
	}()
}
