package workbench

import (
	"context"
	"path/filepath"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/diff"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) gitLocalChangesPreview(cx *core.Scope, tree *projectTree, id, head string, paths []string, files map[string]workspace.GitChange) core.Node {
	return w.gitLocalChangesPreviewFor(cx, tree, tree.root, id, head, paths, files)
}

func (w *workbench) gitLocalChangesPreviewFor(cx *core.Scope, tree *projectTree, repo *workspace.Folder, id, head string, paths []string, files map[string]workspace.GitChange) core.Node {
	if repo == nil {
		repo = tree.root
	}
	tr := locales.For(cx)
	var items []base.TreeItem
	for _, path := range paths {
		items = append(items, base.TreeItem{ID: path, Label: filepath.ToSlash(path)})
	}
	active := core.NewSignal(cx, paths[0])
	patch, message := core.NewSignal(cx, ""), core.NewSignal(cx, "")
	cx.Effect(func() {
		path := active.Get()
		file := files[path]
		if file.Path == "" {
			file.Path = path
		}
		patch.Set("")
		message.Set("")
		ctx, done := context.WithCancel(cx.Context())
		cx.Cleanup(done)
		go func() {
			body, err := repo.GitComparisonPatch(ctx, workspace.GitComparison{BranchHash: head}, file, false)
			if err == nil && body == "" && file.Staged() {
				body, err = repo.GitDiff(ctx, file, true)
			}
			cx.Post(func() {
				if ctx.Err() == nil && w.project.Get() == tree {
					if err != nil {
						message.Set(w.gitError(err))
					} else {
						patch.Set(body)
					}
				}
			})
		}()
	})
	list := base.Tree{TestID: id + ".files", Label: tr.GitCommitFiles(), Style: fill, EstimatedSize: w.metrics().row,
		Items: func() []base.TreeItem { return items }, Selected: func() *string { path := active.Get(); return &path }, OnSelectedChange: active.Set,
		RenderItem: func(entry base.TreeEntry) core.Node {
			return core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
				w.fileIconView(cx, "", func() string { return entry.ID }, 14, ui.Inherited), core.Text{Content: entry.Label, MaxLines: 1},
			}}
		},
	}
	return base.ResizablePanelGroup{Axis: base.Horizontal, Style: fill, HandleLabel: tr.ResizeGitDiff(), Panels: []base.ResizablePanel{
		{Size: func() core.Points { return 180 }, MinSize: 90, Children: []core.Node{list}},
		{MinSize: 160, Children: []core.Node{
			notice(cx, id+".patch-error", message),
			diff.View{TestID: id + ".patch", Patch: patch.Get, Unified: true, Selectable: true, SoftWrap: true,
				StylesFunc: w.gitDiffStyles(cx),
				FontFamily: codeFont, FontSize: bodySize, Style: fill},
		}},
	}}
}

const gitMergeBlockersID = "git-merge-blockers"

type gitMergeBlockers struct {
	tree    *projectTree
	repo    *workspace.Folder
	problem *workspace.GitLocalChangesProblem
}

func (w *workbench) showGitMergeBlockers(tree *projectTree, problem *workspace.GitLocalChangesProblem) {
	w.showGitMergeBlockersFor(tree, tree.root, problem)
}

func (w *workbench) showGitMergeBlockersFor(tree *projectTree, repo *workspace.Folder, problem *workspace.GitLocalChangesProblem) {
	if tree == w.project.Get() && w.openDialog.Get() == "" && !w.closing.Get() {
		if repo == nil {
			repo = tree.root
		}
		w.mergeBlockers = &gitMergeBlockers{tree, repo, problem}
		w.openDialog.Set(gitMergeBlockersID)
	}
}

func (w *workbench) gitMergeBlockersView(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		d := w.mergeBlockers
		if w.openDialog.Get() != gitMergeBlockersID || d == nil {
			return nil
		}
		tr := locales.For(cx)
		close := func() {
			if w.mergeBlockers == d {
				w.mergeBlockers = nil
				w.openDialog.Set("")
			}
		}
		files := make(map[string]workspace.GitChange)
		for _, change := range d.problem.Changes {
			files[change.Path] = change
		}
		return ui.Dialog{TestID: gitMergeBlockersID, Title: tr.GitMergeBlockers(), Open: func() bool { return true },
			NoCloseOnBackdropPress: true, OnOpenChange: func(open bool, _ base.Reason) {
				if !open {
					close()
				}
			},
			TitleStyle: core.Style{FontSize: bodySize, FontWeight: ui.Semibold},
			StyleFunc:  func() core.Style { return gitReferenceDialogStyle(cx, 600) },
			Children: []core.Node{
				core.Text{Content: tr.GitMergeWouldOverwrite()},
				core.View{Style: core.Style{Height: core.Pt(285), MinHeight: core.Pt(100), FlexShrink: core.Shrink(1)}, Children: []core.Node{
					w.gitLocalChangesPreviewFor(cx, d.tree, d.repo, gitMergeBlockersID, d.problem.Head, d.problem.Files, files),
				}},
				gitDialogButtons(ui.Button{Text: tr.Close(), TestID: gitMergeBlockersID + ".close", Variant: ui.ButtonOutline,
					AutoFocus: true, OnPress: close}),
			}}
	})
}
