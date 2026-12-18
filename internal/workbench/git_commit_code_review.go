package workbench

import (
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func commitCodeMessage(tr locales.Messages, items []workspace.GitCommitCodeIssue) string {
	errors, warnings := 0, 0
	files := make(map[string]bool)
	for _, item := range items {
		if item.Warning {
			warnings++
		} else {
			errors++
		}
		files[item.Path] = true
	}
	var counts []string
	if errors == 1 {
		counts = append(counts, tr.GitCommitCodeOneError())
	} else if errors > 0 {
		counts = append(counts, tr.GitCommitCodeErrors(strconv.Itoa(errors)))
	}
	if warnings == 1 {
		counts = append(counts, tr.GitCommitCodeOneWarning())
	} else if warnings > 0 {
		counts = append(counts, tr.GitCommitCodeWarnings(strconv.Itoa(warnings)))
	}
	found := strings.Join(counts, tr.GitCommitCodeAnd())
	if len(files) == 1 {
		return tr.GitCommitCodeInOne(found)
	}
	return tr.GitCommitCodeInFiles(found, strconv.Itoa(len(files)))
}

func (w *workbench) openCommitCodeReview(tree *projectTree, review *workspace.GitCommitReview) {
	if w.project.Get() != tree || len(review.Code) == 0 || tree.git.busy.Get() {
		return
	}
	w.closeGitCommitDialog(tree)
	desktop.OpenWindow(w.cx, desktop.WindowOptions{Title: locales.GitCommitCodeReviewTitle(w.cx),
		Parent: desktop.CurrentWindow(w.cx), Width: 840, Height: 530}, func(cx *core.Scope) core.Node {
		window := desktop.CurrentWindow(cx)
		tr := locales.For(cx)
		cx.Effect(func() {
			if w.project.Get() != tree {
				cx.Post(window.Close)
			}
		})
		cx.OnKey("escape", window.Close)
		cx.SetTheme(w.cx.Theme())
		cx.SetSubtreeAppearance(core.AppearanceSystem)
		selected := core.NewSignal(cx, -1)
		ref := new(baseeditor.Ref)
		selectIssue := func(id string) {
			index, err := strconv.Atoi(id)
			if err != nil || index < 0 || index >= len(review.Code) {
				return
			}
			selected.Set(index)
			at := baseeditor.Position(review.Code[index].Start)
			cx.Post(func() {
				ref.SetSelections([]baseeditor.Selection{{Anchor: at, Head: at}})
				ref.RevealPosition(at, true)
			})
		}
		rows := make([]base.TreeItem, len(review.Code))
		for i, item := range review.Code {
			at := strconv.Itoa(item.Start.Line + 1)
			rows[i] = base.TreeItem{ID: strconv.Itoa(i), Label: item.Path + ":" + at + "  " + item.Message}
		}
		cx.Post(func() { selectIssue("0") })
		results := base.Tree{TestID: "commit.code.issues", Label: tr.GitCommitCodeReviewTitle(), Style: fill,
			Items: func() []base.TreeItem { return rows }, OnSelectedChange: selectIssue,
			Selected:  func() *string { id := strconv.Itoa(selected.Get()); return &id },
			ItemStyle: core.Style{MinHeight: core.Pt(w.metrics().row), Padding: core.Symmetric(2, 6)}}
		source := editor.Editor{Ref: ref, TestID: "commit.code.snapshot", Label: tr.TodoPreview(), Style: fill,
			FontFamily: codeFont, FontSize: bodySize, LineHeight: codeLine, ReadOnly: true, Language: "go",
			Value: func() string {
				if at := selected.Get(); at >= 0 {
					return review.CodeText[review.Code[at].Path]
				}
				return ""
			}}
		return core.View{TestID: "commit.code.review", Style: fill.Merge(core.Style{Padding: core.All(10), Gap: 8}),
			StyleFunc: ui.Filled(role(cx, "dialog")), Children: []core.Node{
				core.Text{Content: commitCodeMessage(tr, review.Code), Role: core.RoleHeader},
				base.ResizablePanelGroup{Axis: base.Horizontal, HandleLabel: tr.ResizeFindPreview(), Style: fill, Panels: []base.ResizablePanel{
					{MinSize: 150, Size: func() core.Points { return 300 }, Children: []core.Node{results}},
					{MinSize: 150, Children: []core.Node{source}},
				}},
			}}
	})
}
