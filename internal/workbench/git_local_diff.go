package workbench

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"

	basediff "github.com/nsgo-dev/nsgo/base/diff"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/diff"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/viewer"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) gitLocalDiffView(cx *core.Scope, tree *projectTree, preview gitLocalPreview, current func() bool) core.Node {
	tr, git := locales.For(cx), tree.git
	selection := preview.row
	if viewer.IsComparableImagePath(selection.change.Path) {
		beforeRev, afterRev := "HEAD", "WORKTREE"
		if selection.index {
			afterRev = ":0"
		} else if !preview.whole && selection.change.Staged() {
			beforeRev = ":0"
		}
		beforePath := selection.change.Path
		if selection.change.Original != "" {
			beforePath = selection.change.Original
		}
		return w.gitImageDiffView(cx, &gitImageDiffSpec{
			tree:        tree,
			key:         "local-img\x00" + selection.change.Path,
			path:        selection.change.Path,
			beforeLabel: beforeRev,
			afterLabel:  afterRev,
			load: func(ctx context.Context) ([]byte, []byte, error) {
				var before []byte
				var err error
				if !selection.change.Untracked() {
					before, err = tree.root.GitShowBlob(ctx, beforeRev, beforePath)
					if err != nil {
						return nil, nil, err
					}
				}
				after, err := tree.root.GitShowBlob(ctx, afterRev, selection.change.Path)
				return before, after, err
			},
		})
	}
	if !strings.Contains(preview.patch, "\n@@ ") {
		body := preview.patch
		if body == "" {
			body = tr.GitStagingNoDiff()
		}
		return core.Scroll{TestID: "git-diff", Style: fill, Children: []core.Node{
			core.Text{Content: body, Style: core.Style{FontFamily: codeFont, FontSize: bodySize, Padding: core.All(8)}},
		}}
	}
	hunks := strings.Count(preview.patch, "\n@@ ")
	ref := new(basediff.Ref)
	stage := func(hunk int) {
		if !git.busy.Get() && w.project.Get() == tree && git.selected.Get() == selection && current() {
			w.gitMutation(tree, func(ctx context.Context) error {
				return tree.root.GitStageHunk(ctx, selection.change, selection.index, preview.patch, hunk)
			}, nil)
		}
	}
	stageLabel, stageIcon := tr.StageGitHunk, icons.Plus
	if selection.index {
		stageLabel, stageIcon = tr.UnstageGitHunk, icons.Minus
	}
	canStage := !preview.whole && selection.change.SupportsHunkStaging(selection.index)
	mode := func(id string, label func() string, icon icons.Name, unified bool) core.Node {
		button := iconButton(cx, id, label, icon, 22, func() {
			w.storeSetting(git.localChanges.Update(func(p gitLocalChangesOptions) gitLocalChangesOptions {
				p.UnifiedDiff = unified
				return p
			}))
		})
		button.Selected = func() bool { return git.localChanges.Get().UnifiedDiff == unified }
		button.StyleFunc = func() core.Style {
			style := hoverStyle(cx)
			if button.Selected() {
				style.Background = role(cx, "selection")()
			}
			return style
		}
		return button
	}
	toolbar := []core.Node{
		iconButton(cx, "git-diff.previous", tr.GitDiffPrevious, icons.Up, 22, func() { ref.PreviousHunk() }),
		iconButton(cx, "git-diff.next", tr.GitDiffNext, icons.Down, 22, func() { ref.NextHunk() }),
		mode("git-diff.split", tr.GitDiffSplitViewer, icons.DiffSideBySide, false),
		mode("git-diff.unified", tr.GitDiffUnifiedViewer, icons.DiffUnified, true),
	}
	if canStage {
		button := iconButton(cx, "git-diff.stage-current", stageLabel, stageIcon, 22, func() {
			if hunk, ok := ref.CurrentHunk(); ok {
				stage(hunk)
			}
		})
		button.Disabled = git.busy.Get
		toolbar = append(toolbar, button)
	}
	count := tr.GitDiffDifferences(strconv.Itoa(hunks))
	if hunks == 1 {
		count = tr.GitDiffOneDifference()
	}
	toolbar = append(toolbar,
		iconButton(cx, "git-diff.refresh", tr.RefreshGit, icons.Refresh, 22, func() { w.refreshGit(tree) }),
		core.View{Style: fill},
		core.Text{Content: count, MaxLines: 1, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		iconButton(cx, "git-diff.open", tr.ShowGitDiff, icons.ExternalLink, 22, func() { w.openGitChangeDiff(tree, selection) }),
		popupButton(iconButton(cx, "git-diff.options", tr.GitLocalViewOptions, icons.Settings, 22, nil), func() []desktop.MenuItem {
			return []desktop.MenuItem{{Label: tr.GitDiffSoftWrap(), Checked: !git.localChanges.Get().DisableDiffWrap, Checkable: true,
				OnSelect: func() {
					w.storeSetting(git.localChanges.Update(func(p gitLocalChangesOptions) gitLocalChangesOptions {
						p.DisableDiffWrap = !p.DisableDiffWrap
						return p
					}))
				}}}
		}),
	)
	before, after := "HEAD", tr.GitLocalVersion()
	if selection.index {
		after = tr.GitStagedIndex()
	} else if !preview.whole && selection.change.Staged() {
		before = tr.GitStagedIndex()
	}
	if selection.change.Untracked() {
		before = tr.GitDiffMissingFile()
	}
	side := func(id, label string) core.Node {
		return core.Text{TestID: id, Content: label, MaxLines: 1,
			Style: fill.Merge(core.Style{FontSize: labelSize, Margin: core.Symmetric(0, 8)}), StyleFunc: ui.Colored(role(cx, "textMuted"))}
	}
	var lfsBanner core.Node
	if ptr, ok := workspace.ParseGitLFSPointerFromDiff(preview.patch); ok {
		lfsBanner = w.gitLFSPointerBanner(cx, tree, "git-local-diff.lfs-banner", selection.change.Path, ptr)
	}
	return core.View{
		Style: fill,
		OnContextMenu: func(event core.ContextMenuEvent) {
			if selection.change.Path == "" || selection.change.Untracked() ||
				selection.change.Index == 'D' || selection.change.Worktree == 'D' {
				return
			}
			items := []desktop.MenuItem{
				{
					Label: tr.AnnotateWithGitBlame(),
					OnSelect: func() {
						w.openFileWithGitBlame(tree, ".", selection.change.Path, "")
					},
				},
			}
			showPopupMenu(cx, items, event.PagePosition, nil)
		},
		Children: []core.Node{
			core.View{Role: core.RoleToolbar, LabelFunc: tr.ShowGitDiff, Style: row.Merge(core.Style{
				MinHeight: core.Pt(39), Padding: core.Symmetric(2, 6), Wrap: core.Wrap, AlignContent: core.AlignCenter,
			}), Children: toolbar},
			core.View{Style: core.Style{Height: core.Pt(1)}, StyleFunc: ui.Filled(role(cx, "line"))},
			lfsBanner,
			core.View{Style: row.Merge(core.Style{Height: core.Pt(23)}),
				Children: []core.Node{side("git-diff.before", before+"  "+filepath.Base(selection.change.Path)), side("git-diff.after", after)}},
			func() core.Node {
				disableWrap := core.NewMemo(cx, func() bool { return git.localChanges.Get().DisableDiffWrap })
				return core.Dynamic(func(cx *core.Scope) core.Node {
					view := diff.View{TestID: "git-diff", Ref: ref, Patch: func() string { return preview.patch },
						UnifiedFunc: func() bool { return git.localChanges.Get().UnifiedDiff },
						Selectable:  true, StylesFunc: w.gitDiffStyles(cx), SoftWrap: !disableWrap.Get(),
						FontFamily: codeFont, FontSize: bodySize, SeparatorHeight: 22, Style: fill}
					if canStage {
						view.RenderSeparator = func(cx *core.Scope, sep basediff.Separator) core.Node {
							button := iconButton(cx, "git.hunk."+strconv.Itoa(sep.Gap), stageLabel, stageIcon, 20, func() { stage(sep.Gap) })
							button.Disabled = git.busy.Get
							return core.View{Style: row.Merge(fill).Merge(core.Style{Gap: 4, Padding: core.Symmetric(0, 4)}),
								Children: []core.Node{core.Text{Content: sep.Header, MaxLines: 1, Style: fill.Merge(core.Style{
									FontFamily: codeFont, FontSize: labelSize,
								}), StyleFunc: ui.Colored(role(cx, "textMuted"))}, button}}
						}
					}
					return view
				})
			}(),
		},
	}
}
