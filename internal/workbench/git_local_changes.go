package workbench

import (
	"context"
	"slices"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nativeidea-dev/nativeidea/internal/docking"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type gitLocalChangesOptions struct {
	HidePreview, GroupByDirectory, GroupByStaging, IncludeUnversioned, DoubleClickDiff bool
	UnifiedDiff, DisableDiffWrap                                                       bool
}

type gitLocalChangesControls struct {
	expandAll, collapseAll func()
	reveal                 func(string)
}

func gitLocalSplitAxis(tree *projectTree) base.Axis {
	if tree.docks.layout.Get().Slot(gitPaneID, docking.BottomLeft).Side() == docking.Bottom {
		return base.Horizontal
	}
	return base.Vertical
}

func (w *workbench) gitLocalChangesToolbar(cx *core.Scope, tree *projectTree, controls gitLocalChangesControls) core.Node {
	tr, g := locales.For(cx), tree.git
	action := func(id, testID string, icon glyph) base.Button {
		a := w.actions.byID(id)
		button := iconButton(cx, testID, func() string { return a.label(tr) }, icon, 22, func() { w.runAction(id) })
		button.Disabled = func() bool { return a.unavailable(tr, w.pane.Get()) != "" }
		return button
	}
	locate := iconButton(cx, "git-local.locate", tr.GitLocateOpenFile, icons.Locate, 22, func() {
		if file := w.active.Get(); file != nil {
			controls.reveal(file.path.Get())
		}
	})
	locate.Disabled = func() bool { return w.active.Get() == nil }
	rollback := iconButton(cx, "git-local.rollback", tr.GitLocalRollback, icons.Undo, 22, func() {
		w.openGitRollbackDialog(tree, w.defaultRollbackSelection(tree))
	})
	rollback.Disabled = func() bool {
		if w.gitWriteReason(tr) != "" {
			return true
		}
		status := g.status.Get()
		return status == nil || len(gitRollbackCandidates(status.Changes)) == 0
	}
	option := func(label string, field func(*gitLocalChangesOptions) *bool, inverse bool) desktop.MenuItem {
		current := g.localChanges.Get()
		return desktop.MenuItem{Label: label, Checked: *field(&current) != inverse, Checkable: true, OnSelect: func() {
			w.storeSetting(g.localChanges.Update(func(p gitLocalChangesOptions) gitLocalChangesOptions {
				*field(&p) = !*field(&p)
				return p
			}))
		}}
	}
	options := popupButton(iconButton(cx, "git-local.view-options", tr.GitLocalViewOptions, icons.Eye, 22, nil), func() []desktop.MenuItem {
		return []desktop.MenuItem{
			{Label: tr.GitLocalGroupBy(), Disabled: true},
			option(tr.GitLocalGroupByDirectory(), func(p *gitLocalChangesOptions) *bool { return &p.GroupByDirectory }, false),
			option(tr.GitLocalGroupByStaging(), func(p *gitLocalChangesOptions) *bool { return &p.GroupByStaging }, false),
			option(tr.GitLocalSeparateUnversioned(), func(p *gitLocalChangesOptions) *bool { return &p.IncludeUnversioned }, true),
			{Separator: true},
			option(tr.GitLocalShowPreview(), func(p *gitLocalChangesOptions) *bool { return &p.HidePreview }, true),
			option(tr.GitLocalOpenDiff(), func(p *gitLocalChangesOptions) *bool { return &p.DoubleClickDiff }, false),
		}
	})
	return core.View{Role: core.RoleToolbar, LabelFunc: tr.GitChanges, TestID: "git-local.toolbar",
		Style: row.Merge(core.Style{MinHeight: core.Pt(32), Padding: core.Symmetric(2, 6), Wrap: core.Wrap, AlignContent: core.AlignCenter}),
		Children: []core.Node{
			action(gitRefreshID, "git.refresh", icons.Refresh),
			action(gitCommitID, "git.commit", icons.Commit),
			rollback,
			action(gitNewChangelistID, "git-local.new-changelist", icons.Changelist),
			action(gitShelveSilentlyID, "git-local.shelve", icons.Shelve),
			action(gitUpdateID, "git-local.update", icons.GitPull),
			options,
			core.View{Style: core.Style{Width: core.Pt(6)}}, locate,
			iconButton(cx, "git-local.expand", tr.StructureExpandAll, icons.ExpandAll, 22, controls.expandAll),
			iconButton(cx, "git-local.collapse", tr.StructureCollapseAll, icons.CollapseAll, 22, controls.collapseAll),
		}}
}

func (w *workbench) rollbackGitLocalChange(tree *projectTree, selected trackedGitSelection) {
	g, tr := tree.git, locales.For(w.cx)
	if tree.tools == nil || g.busy.Get() || selected.change.Path == "" {
		return
	}
	ctx := tree.tools
	go func() {
		review, err := tree.root.GitReviewRollback(ctx, selected.change)
		w.cx.Post(func() {
			if ctx.Err() != nil || tree != w.project.Get() || selected != g.selected.Get() || g.busy.Get() {
				return
			}
			if err != nil {
				g.errorMessage.Set(w.gitError(err))
				return
			}
			w.confirmGitMerge(tr.GitLocalRollback(), tr.GitLocalRollbackPrompt(selected.change.Path), tr.GitLocalRollbackAction(), true, func() {
				affected := slices.DeleteFunc(w.allTabs(), func(tab *buffer) bool {
					path := tab.path.Get()
					return path != selected.change.Path && path != selected.change.Original
				})
				w.saveBeforeClose(affected, func(clean bool) {
					if !clean || w.project.Get() != tree || g.busy.Get() || !tree.trusted.Get() {
						return
					}
					w.gitMutation(tree, func(ctx context.Context) error {
						return tree.root.GitRollback(ctx, review)
					}, func(err error) {
						if err == nil {
							w.syncProject(tree)
						}
					})
				})
			})
		})
	}()
}
