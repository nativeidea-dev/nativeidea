package workbench

import (
	"context"
	"path/filepath"
	"slices"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) compareGitWorkingTree(tree *projectTree, ref workspace.GitRef) {
	if w.project.Get() != tree || w.closing.Get() {
		return
	}
	w.request++
	request := w.request
	go func() {
		comparison, err := tree.root.CompareGitWorkingTree(tree.ctx, ref)
		w.cx.Post(func() {
			if tree != w.project.Get() || request != w.request || w.closing.Get() {
				return
			}
			if err != nil {
				w.showWorkbenchError("", w.gitError(err))
				return
			}
			w.clearStatusMessage()
			tree.git.comparison.Set(&comparison)
			tree.docks.show(comparePaneID)
			w.focusDock(tree, comparePaneID, tree.docks.contentRefs[comparePaneID].Focus)
		})
	}()
}

func (w *workbench) workingComparisonWindow(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		comparison := tree.git.comparison.Get()
		if comparison == nil {
			return nil
		}
		files := core.NewSignalFunc(cx, []workspace.GitChange(nil), slices.Equal)
		selected := core.NewSignal(cx, workspace.GitChange{})
		swapped := core.NewSignal(cx, false)
		status := core.NewSignal(cx, tr.Loading())
		cx.Effect(func() {
			tree.git.refresh.Get()
			ctx, cancel := context.WithCancel(cx.Context())
			cx.Cleanup(cancel)
			go func() {
				result, err := tree.root.GitComparisonFiles(ctx, *comparison)
				cx.Post(func() {
					if ctx.Err() != nil || w.project.Get() != tree {
						return
					}
					status.Set("")
					if err != nil {
						status.Set(w.gitError(err))
					} else if len(result) == 0 {
						status.Set(tr.NoGitComparisonChanges())
					}
					files.Set(result)
					path := selected.GetUntracked().Path
					if i := slices.IndexFunc(result, func(file workspace.GitChange) bool { return file.Path == path }); i >= 0 {
						selected.Set(result[i])
					} else if len(result) > 0 {
						selected.Set(result[0])
					} else {
						selected.Set(workspace.GitChange{})
					}
				})
			}()
		})
		showDiff := func() {
			file := selected.Get()
			if file.Path != "" {
				w.openWorktreePatch(tree, *comparison, file, swapped.Get())
			}
		}
		filesTree := base.Tree{TestID: "worktree-comparison.files", Label: tr.GitCommitFiles(), Style: fill, EstimatedSize: w.metrics().row,
			Items: func() []base.TreeItem {
				var rows []base.TreeItem
				for _, file := range files.Get() {
					rows = append(rows, base.TreeItem{ID: file.Path, Label: filepath.ToSlash(file.Path)})
				}
				return rows
			},
			Selected: func() *string {
				if path := selected.Get().Path; path != "" {
					return &path
				}
				return nil
			},
			OnSelectedChange: func(path string) {
				if i := slices.IndexFunc(files.Get(), func(file workspace.GitChange) bool { return file.Path == path }); i >= 0 {
					selected.Set(files.Get()[i])
				}
			},
			OnAction: func(string) { showDiff() },
			RenderItem: func(entry base.TreeEntry) core.Node {
				return core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
					w.fileIconView(cx, "", func() string { return entry.ID }, 14, ui.Inherited), core.Text{Content: entry.Label, MaxLines: 1},
				}}
			},
		}
		return core.View{TestID: "worktree-comparison-window", Style: fill.Merge(core.Style{Overflow: core.Hidden}),
			StyleFunc: func() core.Style {
				return core.Style{Background: cx.Palette().Surface, CornerRadius: w.metrics().radius}
			},
			Children: []core.Node{
				core.View{Style: row.Merge(core.Style{Padding: core.Symmetric(4, 8)}), Children: []core.Node{
					core.Text{Content: tr.Compare(), Style: core.Style{FontWeight: ui.Semibold}}, core.View{Style: fill},
					w.dockControls(cx, tree, comparePaneID, "compare.hide", tr.HideToolWindow),
				}},
				core.View{Style: row.Merge(core.Style{Padding: core.Symmetric(0, 8), Gap: 4, Wrap: core.Wrap}), Children: []core.Node{
					ui.Button{TestID: "worktree-comparison.source", Text: tr.GoToSource(), Variant: ui.ButtonGhost,
						Disabled: func() bool { return selected.Get().Path == "" || selected.Get().Index == 'D' },
						OnPress:  func() { w.openFile(tree.root, selected.Get().Path, false) }},
					base.Button{TestID: "worktree-comparison.swap", Label: tr.SwapComparisonSides(), Selected: swapped.Get,
						Style: core.Style{Padding: core.All(6), CornerRadius: 4}, StyleFunc: func() core.Style { return hoverStyle(cx) },
						OnPress:  func(core.PressEvent) { swapped.Set(!swapped.Get()) },
						Children: []core.Node{core.Text{Content: tr.SwapComparisonSides()}}},
				}},
				core.Text{ContentFunc: func() string {
					if swapped.Get() {
						return tr.GitCompareChanges(tr.WorkingTree(), comparison.Branch)
					}
					return tr.GitCompareChanges(comparison.Branch, tr.WorkingTree())
				}, MaxLines: 2, Style: core.Style{Padding: core.All(8)}},
				notice(cx, "worktree-comparison.status", status),
				filesTree,
				core.View{Style: row.Merge(core.Style{Gap: 4, Wrap: core.Wrap, Padding: core.All(8)}), Children: []core.Node{
					ui.Button{TestID: "worktree-comparison.diff", Text: tr.ShowGitDiff(), Variant: ui.ButtonPrimary,
						Disabled: func() bool { return selected.Get().Path == "" }, OnPress: showDiff},
					ui.Button{TestID: "worktree-comparison.close", Text: tr.Close(), Variant: ui.ButtonOutline, OnPress: func() {
						w.removeDockButton(tree, comparePaneID)
						tree.git.comparison.Set(nil)
					}},
				}},
			}}
	})
}

func (w *workbench) openWorktreePatch(tree *projectTree, comparison workspace.GitComparison, file workspace.GitChange, swapped bool) {
	w.openWorktreePatchFor(tree, tree.root, comparison, file, swapped)
}

func (w *workbench) openWorktreePatchFor(tree *projectTree, repo *workspace.Folder, comparison workspace.GitComparison, file workspace.GitChange, swapped bool) {
	if repo == nil {
		repo = tree.root
	}
	key := "compare\x00" + comparison.BranchHash + "\x00" + gitProjectPathForRepo(tree, repo, file.Path)
	if swapped {
		key += "\x00reverse"
	}
	w.openGitFileDiff(&gitFileDiff{tree: tree, key: key, path: gitProjectPathForRepo(tree, repo, file.Path), id: "worktree-comparison.patch",
		load: func(ctx context.Context) (string, error) {
			return repo.GitComparisonPatch(ctx, comparison, file, swapped)
		},
	})
}
