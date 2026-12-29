package workbench

import (
	"context"
	"path/filepath"
	"slices"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/diff"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) compareGitBranches(tree *projectTree, ref workspace.GitRef) {
	if w.project.Get() != tree || w.closing.Get() {
		return
	}
	w.saveAll()
	w.request++
	request := w.request
	go func() {
		comparison, err := tree.root.CompareGitBranch(tree.ctx, ref)
		w.cx.Post(func() {
			if tree != w.project.Get() || request != w.request || w.closing.Get() || w.openDialog.Get() != "" {
				return
			}
			if err != nil {
				w.showWorkbenchError("", w.gitError(err))
				return
			}
			w.clearStatusMessage()
			w.openInput(&editorInput{
				key:   comparison.Branch + "\x00" + comparison.Current + "\x00" + comparison.Range(true),
				title: func(tr locales.Messages) string { return tr.GitBranchComparison(comparison.Current, comparison.Branch) },
				icon:  icons.Diff,
				view:  func(cx *core.Scope, _ *buffer) core.Node { return w.gitComparisonView(cx, tree, comparison) },
			})
		})
	}()
}

func (w *workbench) gitComparisonView(cx *core.Scope, tree *projectTree, comparison workspace.GitComparison) core.Node {
	tr := locales.For(cx)
	pane := func(id, label string, incoming bool) core.Node {
		tab := gitTab{kind: gitBranchHistoryTab, target: comparison.Range(incoming)}
		return core.View{TestID: id, Role: core.RoleRegion, Label: label, Style: fill,
			Children: []core.Node{
				core.Text{Content: label, Role: core.RoleHeader, Style: core.Style{Padding: core.Symmetric(6, 8), FontWeight: ui.Semibold}},
				w.gitLogView(cx, tree, tab, nil),
			}}
	}
	return core.View{TestID: "git-branch-comparison", Style: fill, Children: []core.Node{
		core.View{Style: row.Merge(core.Style{Padding: core.Symmetric(4, 6)}), Children: []core.Node{
			base.Button{TestID: "git-compare.diff", Label: tr.ShowGitBranchDiff(), Style: row.Merge(core.Style{Padding: core.All(6), Gap: 6, CornerRadius: 4}),
				StyleFunc: func() core.Style { return hoverStyle(cx) },
				OnPress:   func(core.PressEvent) { w.openGitComparisonDiff(tree, comparison) },
				Children:  []core.Node{icons.View(icons.Diff, 16, nil), core.Text{Content: tr.ShowGitBranchDiff()}}},
		}},
		base.ResizablePanelGroup{Axis: base.Vertical, Style: fill, HandleLabel: tr.ResizeGitBranchComparison(),
			Panels: []base.ResizablePanel{
				{MinSize: 90, Children: []core.Node{pane("git-compare.incoming", tr.GitCommitsInBranch(comparison.Branch, comparison.Current), true)}},
				{MinSize: 90, Children: []core.Node{pane("git-compare.outgoing", tr.GitCommitsInBranch(comparison.Current, comparison.Branch), false)}},
			}},
	}}
}

func (w *workbench) openGitComparisonDiff(tree *projectTree, comparison workspace.GitComparison) {
	tr := locales.For(w.cx)
	desktop.OpenWindow(w.windowOwner, desktop.WindowOptions{
		Key:   "git-comparison:" + tree.root.Path + ":" + comparison.Range(true),
		Title: tr.GitCompareChanges(comparison.Branch, comparison.Current), Width: 960, Height: 640,
	}, func(cx *core.Scope) core.Node {
		w.applyAppearance(cx)
		cx.Effect(func() { w.applyAppearance(cx) })
		window, ctx := cx.CurrentWindow(), cx.Context()
		go func() {
			select {
			case <-tree.ctx.Done():
				cx.Post(window.Close)
			case <-ctx.Done():
			}
		}()
		return w.gitComparisonDiffView(cx, tree, comparison)
	})
}

func (w *workbench) gitComparisonDiffView(cx *core.Scope, tree *projectTree, comparison workspace.GitComparison) core.Node {
	tr := locales.For(cx)
	request := cx.Context()
	files := core.NewSignalFunc(cx, []workspace.GitChange(nil), slices.Equal)
	selected := core.NewSignal(cx, workspace.GitChange{})
	patch := core.NewSignal(cx, "")
	message := core.NewSignal(cx, "")
	loading := core.NewSignal(cx, true)
	go func() {
		list, err := tree.root.GitComparisonFiles(request, comparison)
		cx.Post(func() {
			loading.Set(false)
			if err != nil {
				message.Set(w.gitError(err))
				return
			}
			files.Set(list)
			if len(list) > 0 {
				selected.Set(list[0])
			} else {
				message.Set(tr.NoGitComparisonChanges())
			}
		})
	}()
	cx.Effect(func() {
		change := selected.Get()
		if change.Path == "" {
			return
		}
		ctx, cancel := context.WithCancel(request)
		cx.Cleanup(cancel)
		patch.Set("")
		message.Set("")
		go func() {
			body, err := tree.root.GitComparisonPatch(ctx, comparison, change, false)
			cx.Post(func() {
				if ctx.Err() == nil {
					if err != nil {
						message.Set(w.gitError(err))
					} else {
						patch.Set(body)
					}
				}
			})
		}()
	})
	return core.View{TestID: "git-comparison-diff-window", Style: fill.Merge(core.Style{FontFamily: uiFont, FontSize: bodySize}),
		StyleFunc: func() core.Style { return core.Style{Background: cx.Palette().Surface, Color: cx.Palette().Text} },
		Children: []core.Node{
			notice(cx, "git-comparison.error", message),
			core.Show{When: loading.Get, Then: func(cx *core.Scope) core.Node {
				return core.Text{Content: tr.Loading(), Style: core.Style{Padding: core.All(8)}}
			}},
			base.ResizablePanelGroup{Axis: base.Horizontal, Style: fill, HandleLabel: tr.ResizeGitDiff(),
				Panels: []base.ResizablePanel{
					{Size: func() core.Points { return 260 }, MinSize: 150, Children: []core.Node{
						base.Tree{TestID: "git-comparison.files", Label: tr.GitCommitFiles(), Style: fill, EstimatedSize: 24,
							Items: func() []base.TreeItem {
								changes := files.Get()
								rows := make([]base.TreeItem, 0, len(changes))
								for _, file := range changes {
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
								if i := slices.IndexFunc(files.Get(), func(change workspace.GitChange) bool { return change.Path == path }); i >= 0 {
									selected.Set(files.Get()[i])
								}
							},
							RenderItem: func(entry base.TreeEntry) core.Node {
								return core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
									w.fileIconView(cx, "", func() string { return entry.ID }, 14, nil), core.Text{Content: entry.Label, MaxLines: 1},
								}}
							}},
					}},
					{Children: []core.Node{diff.View{TestID: "git-comparison.patch", Patch: patch.Get, Selectable: true, SoftWrap: true,
						StylesFunc: w.gitDiffStyles(cx),
						FontFamily: codeFont, FontSize: bodySize, Style: fill}}},
				}},
		}}
}
