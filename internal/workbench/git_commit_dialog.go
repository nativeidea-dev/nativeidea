package workbench

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/diff"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/viewer"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const gitCommitDialogID = "git-commit-dialog"

type gitCommitDialog struct {
	tree    *projectTree
	invoker *core.Ref
}

func (w *workbench) openGitCommitDialog(tree *projectTree) {
	tr := locales.For(w.cx)
	if w.openDialog.Get() != "" || tree == nil || w.gitCommitReason(tr) != "" || w.trustedProjectReason(tr) != "" || tree.git.busy.Get() {
		return
	}
	w.commitDialog = &gitCommitDialog{tree: tree, invoker: core.FocusedRef(w.cx)}
	w.openDialog.Set(gitCommitDialogID)
}

func (w *workbench) closeGitCommitDialog(tree *projectTree) {
	if d := w.commitDialog; d != nil && d.tree == tree && w.openDialog.Get() == gitCommitDialogID && !tree.git.busy.Get() {
		w.openDialog.Set("")
	}
}

func (w *workbench) gitCommitDialogDiffPreview(cx *core.Scope, tree *projectTree) core.Node {
	tr, g := locales.For(cx), tree.git
	patch := core.NewSignal(cx, "")
	errText := core.NewSignal(cx, "")
	loading := core.NewSignal(cx, false)
	cx.Effect(func() {
		selected := g.selected.Get()
		g.refresh.Get()
		if selected.change.Path == "" || viewer.IsComparableImagePath(selected.change.Path) {
			patch.Set("")
			errText.Set("")
			loading.Set(false)
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		loading.Set(true)
		errText.Set("")
		go func() {
			body, err := tree.root.GitDiff(ctx, selected.change, selected.index)
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != tree {
					return
				}
				loading.Set(false)
				if err != nil {
					errText.Set(w.gitError(err))
					patch.Set("")
					return
				}
				patch.Set(body)
			})
		}()
	})
	return core.View{TestID: "commit.dialog.diff-preview", Style: fill, Children: []core.Node{
		core.View{Style: row.Merge(core.Style{Padding: core.Symmetric(4, 8), Gap: 6, Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
			StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
			Children: []core.Node{
				core.Text{ContentFunc: func() string {
					if sel := g.selected.Get(); sel.change.Path != "" {
						return tr.GitCommitDiffPreview() + " · " + filepath.ToSlash(sel.change.Path)
					}
					return tr.GitCommitDiffPreview()
				}, MaxLines: 1, Style: core.Style{FontSize: labelSize, FontWeight: ui.Semibold, Color: core.ColorTextMuted}},
			}},
		func() core.Node {
			previewMode := core.NewMemo(cx, func() string {
				sel := g.selected.Get()
				if sel.change.Path == "" {
					return "empty"
				}
				if viewer.IsComparableImagePath(sel.change.Path) {
					return "image:" + sel.change.Path + "\x00" + strconv.FormatBool(sel.index) + "\x00" + strconv.FormatBool(sel.change.Staged())
				}
				if loading.Get() {
					return "loading"
				}
				if errText.Get() != "" {
					return "error"
				}
				body := patch.Get()
				if body == "" {
					return "nodiff"
				}
				if !strings.Contains(body, "\n@@ ") {
					return "plain"
				}
				return "diff"
			})
			lfsBanner := core.Dynamic(func(cx *core.Scope) core.Node {
				sel := g.selected.Get()
				if ptr, ok := workspace.ParseGitLFSPointerFromDiff(patch.Get()); ok {
					return w.gitLFSPointerBanner(cx, tree, "commit.dialog.lfs-banner", sel.change.Path, ptr)
				}
				return core.Group{}
			})
			return core.Dynamic(func(cx *core.Scope) core.Node {
				mode := previewMode.Get()
				switch {
				case mode == "empty":
					return gitPanelEmpty(cx, tr.SelectGitChange)
				case strings.HasPrefix(mode, "image:"):
					sel := g.selected.GetUntracked()
					beforeRev, afterRev := "HEAD", "WORKTREE"
					if sel.index {
						afterRev = ":0"
					} else if sel.change.Staged() {
						beforeRev = ":0"
					}
					return w.gitImageDiffView(cx, &gitImageDiffSpec{
						tree:        tree,
						key:         "commit-img\x00" + sel.change.Path + "\x00" + strconv.FormatBool(sel.index) + "\x00" + strconv.FormatBool(sel.change.Staged()),
						path:        sel.change.Path,
						beforeLabel: beforeRev,
						afterLabel:  afterRev,
						load: func(ctx context.Context) ([]byte, []byte, error) {
							before, err := tree.root.GitShowBlob(ctx, beforeRev, sel.change.Path)
							if err != nil {
								return nil, nil, err
							}
							after, err := tree.root.GitShowBlob(ctx, afterRev, sel.change.Path)
							return before, after, err
						},
					})
				case mode == "loading":
					return gitPanelEmpty(cx, tr.Loading)
				case mode == "error":
					return gitPanelEmpty(cx, errText.Get)
				case mode == "nodiff":
					return gitPanelEmpty(cx, tr.GitStagingNoDiff)
				case mode == "plain":
					return core.View{Style: fill, Children: []core.Node{
						lfsBanner,
						core.Scroll{Style: fill, Children: []core.Node{
							core.Text{ContentFunc: patch.Get, Style: core.Style{FontFamily: codeFont, FontSize: labelSize, Padding: core.All(6)}},
						}},
					}}
				default:
					return core.View{Style: fill, Children: []core.Node{
						lfsBanner,
						diff.View{TestID: "commit.dialog.diff-view", Patch: patch.Get, Unified: true, Selectable: true, SoftWrap: true,
							StylesFunc: w.gitDiffStyles(cx), FontFamily: codeFont, FontSize: labelSize, Style: fill},
					}}
				}
			})
		}(),
	}}
}

func (w *workbench) gitCommitDialogView(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	return core.Show{When: func() bool { return w.openDialog.Get() == gitCommitDialogID }, Then: func(cx *core.Scope) core.Node {
		d := w.commitDialog
		tree, g := d.tree, d.tree.git
		close := func() { w.closeGitCommitDialog(tree) }
		cx.Cleanup(func() {
			if w.commitDialog == d {
				w.commitDialog = nil
			}
			w.cx.Post(func() {
				if w.project.Get() == tree && w.openDialog.Get() == "" && w.pane.Get() != todoPaneID && d.invoker != nil {
					d.invoker.Focus()
				}
			})
		})
		cx.Effect(func() {
			if w.project.Get() != tree {
				w.openDialog.Set("")
			}
		})
		cx.Post(func() { w.focusCommitMessage(tree, &g.dialogMessageRef) })
		dialog := centeredDialog(cx, 940)
		dialog.TestID, dialog.LabelFunc = gitCommitDialogID, tr.GitCommitDialogTitle
		dialog.DefaultOpen = true
		dialog.NoCloseOnEscape = true
		dialog.OnCancel = close
		var controls gitLocalChangesControls
		changesTree := w.gitChangesTree(cx, tree, true, &controls)
		dialogToolbar := w.gitCommitDialogToolbar(cx, tree, &controls)
		topPane := base.ResizablePanelGroup{Axis: base.Horizontal, Style: fill, HandleLabel: tr.GitCommitResizeOptions(), Panels: []base.ResizablePanel{
			{MinSize: 160, Size: func() core.Points { return min(550, max(170, cx.Env().Window().Width*.58)) },
				Children: []core.Node{core.View{Style: fill, Children: []core.Node{
					dialogToolbar,
					withPopupMenu(func(*core.Scope) core.Node { return changesTree }),
				}}}},
			{MinSize: 200, Children: []core.Node{
				core.Scroll{TestID: "commit.dialog.options-scroll", Style: fill.Merge(core.Style{Padding: core.Edges{Top: 4, Right: 16, Bottom: 12, Left: 16}}),
					Children: []core.Node{w.commitOptionsBody(cx, tree, nil, nil, nil, func() {})}},
			}},
		}}
		pane := base.ResizablePanelGroup{Axis: base.Vertical, Style: fill, HandleLabel: tr.ResizeGitDiff(),
			HandleStyleOf: splitHandleStyle,
			Panels: []base.ResizablePanel{
				{MinSize: 110, Size: func() core.Points { return 210 }, Children: []core.Node{topPane}},
				{MinSize: 90, Children: []core.Node{w.gitCommitDialogDiffPreview(cx, tree)}},
			}}
		dialog.Children = []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, func() { core.TriggerBack(cx) })
				cx.OnKeyWith("mod+enter", core.KeyOptions{When: core.KeyAlways}, func() {
					w.submitCommitFromShortcut(tree, &g.dialogMessageRef, gitCommitLocal)
				})
				cx.OnKeyWith("mod+alt+enter", core.KeyOptions{When: core.KeyAlways}, func() {
					w.submitCommitFromShortcut(tree, &g.dialogMessageRef, gitCommitAndPush)
				})
				macOS := cx.Env().OS() == core.OSMacOS
				settings := w.keymap.Get()
				for _, key := range w.actions.byID(gitCommitAndPushID).shortcuts(settings, macOS) {
					if !isMouseKeymapBinding(key) && !strings.Contains(key, " ") {
						cx.OnKeyWith(key, core.KeyOptions{When: core.KeyAlways}, func() {
							w.submitCommitFromShortcut(tree, &g.dialogMessageRef, gitCommitAndPush)
						})
					}
				}
				for _, key := range w.actions.byID(gitToggleAmendID).shortcuts(settings, macOS) {
					if !isMouseKeymapBinding(key) && !strings.Contains(key, " ") {
						cx.OnKeyWith(key, core.KeyOptions{When: core.KeyAlways}, func() {
							if !g.busy.Get() {
								w.toggleCommitAmend(tree, !g.commitAmend.Get(), &g.dialogMessageRef)
							}
						})
					}
				}
				for _, key := range w.actions.byID(gitShowMessageHistoryID).shortcuts(settings, macOS) {
					if !isMouseKeymapBinding(key) && !strings.Contains(key, " ") {
						cx.OnKeyWith(key, core.KeyOptions{When: core.KeyAlways}, func() {
							if !g.busy.Get() {
								g.commitHistoryTick.Update(func(n uint64) uint64 { return n + 1 })
							}
						})
					}
				}
				return centeredDialogTitle(cx, dialog.LabelFunc, close, g.busy.Get)
			}),
			core.View{Style: core.Style{Gap: 8, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0), Padding: core.Edges{Left: 14, Right: 14, Bottom: 12}},
				Children: []core.Node{
					core.View{Style: core.Style{BorderWidth: 1, CornerRadius: 4, MinHeight: core.Pt(180), FlexShrink: core.Shrink(1), Overflow: core.Hidden},
						StyleFunc: func() core.Style {
							return core.Style{BorderColor: role(cx, "line")(), Height: core.Pt(min(460, cx.Env().Window().Height*.58))}
						}, Children: []core.Node{pane}},
					w.commitMessageHeaderBar(cx, tree, &g.dialogMessageRef, false),
					w.commitMessageField(cx, tree, &g.dialogMessageRef, false, nil),
					notice(cx, "commit-error", g.errorMessage),
					w.commitCheckSummary(cx, tree),
					gitDialogButtons(
						ui.Button{TestID: "commit.dialog.cancel", TextFunc: tr.Cancel, Variant: ui.ButtonOutline,
							Style: core.Style{CornerRadius: 4, MinWidth: core.Pt(72)}, OnPress: close, Disabled: g.busy.Get},
						w.commitPushButtonSized(cx, tree, 0, 96),
						w.commitButtonSized(cx, tree, 0, 72),
					),
				}},
		}
		return dialog
	}}
}

func (w *workbench) gitCommitDialogToolbar(cx *core.Scope, tree *projectTree, controls *gitLocalChangesControls) core.Node {
	tr, g := locales.For(cx), tree.git
	rollback := iconButton(cx, "commit.dialog.rollback", tr.GitLocalRollback, icons.Undo, 22, func() {
		w.openDialog.Set("")
		w.openGitRollbackDialog(tree, w.defaultRollbackSelection(tree))
	})
	rollback.Disabled = func() bool {
		if w.gitMultiRootWriteReason(tr) != "" {
			return true
		}
		status := g.projectTreeStatus()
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
	viewOptions := popupButton(iconButton(cx, "commit.dialog.view-options", tr.GitLocalViewOptions, icons.Eye, 22, nil), func() []desktop.MenuItem {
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
		)
		return items
	})
	expandAll := iconButton(cx, "commit.dialog.expand", tr.StructureExpandAll, icons.ExpandAll, 22, func() {
		if controls.expandAll != nil {
			controls.expandAll()
		}
	})
	collapseAll := iconButton(cx, "commit.dialog.collapse", tr.StructureCollapseAll, icons.CollapseAll, 22, func() {
		if controls.collapseAll != nil {
			controls.collapseAll()
		}
	})
	return core.View{
		TestID: "commit.dialog.toolbar",
		Role:   core.RoleToolbar,
		Label:  tr.GitChanges(),
		Style:  row.Merge(core.Style{MinHeight: core.Pt(28), Padding: core.Symmetric(2, 6), Gap: 4, Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			iconButton(cx, "commit.dialog.refresh", tr.RefreshGit, icons.Refresh, 22, func() { w.refreshGit(tree) }),
			rollback,
			viewOptions,
			core.View{Style: fill},
			expandAll,
			collapseAll,
		},
	}
}
