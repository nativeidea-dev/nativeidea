package workbench

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type commitTODOReview struct {
	result  *workspace.GitCommitReview
	subject string
}

func (w *workbench) showCommitTODOReview(tree *projectTree, result *workspace.GitCommitReview, subject string) {
	if tree != w.project.Get() || !result.HasTODOs() {
		return
	}
	todo := tree.todo
	tabs := todo.reviews.Get()
	index := slices.IndexFunc(tabs, func(tab *commitTODOReview) bool { return tab.result == result })
	var active *commitTODOReview
	if index >= 0 {
		active = tabs[index]
	} else {
		active = &commitTODOReview{result: result, subject: subject}
		todo.reviews.Set(append(slices.Clone(tabs), active))
	}
	todo.activeReview.Set(active)
	w.focusTODO(tree)
}

func (w *workbench) commitTODOReviewTabs(cx *core.Scope, todo *projectTODO) core.Node {
	tr := locales.For(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		tabs := todo.reviews.Get()
		rows := make(core.Group, 0, len(tabs))
		for _, tab := range tabs {
			title := tr.GitCommitTodoReviewTab()
			if tab.result.Revision != "" {
				title = tr.GitCommittedTodoReviewTab()
			}
			if tab.subject != "" {
				title = title + " · " + tab.subject
			}
			close := func() {
				todo.reviews.Update(func(old []*commitTODOReview) []*commitTODOReview {
					return slices.DeleteFunc(slices.Clone(old), func(item *commitTODOReview) bool { return item == tab })
				})
				if todo.activeReview.Get() == tab {
					todo.activeReview.Set(nil)
					w.cx.Post(todo.ref.Focus)
				}
			}
			rows = append(rows, core.View{Style: row.Merge(core.Style{Gap: 2}), Children: []core.Node{
				w.findTab(cx, title, func() bool { return todo.activeReview.Get() == tab }, func() {
					todo.activeReview.Set(tab)
					w.cx.Post(todo.ref.Focus)
				}),
				iconButton(cx, "todo.review.close", tr.CloseTab, icons.Close, 18, close),
			}})
		}
		return rows
	})
}

func (w *workbench) commitTODOReviewView(cx *core.Scope, tree *projectTree, review *commitTODOReview) core.Node {
	tr, todo := locales.For(cx), tree.todo
	type rowLocation struct {
		file *workspace.GitCommitTODOFile
		item workspace.TODOItem
	}
	locations := make(map[string]rowLocation)
	var groups []base.TreeItem
	var expanded []string
	var first string
	for i := range review.result.Files {
		file := &review.result.Files[i]
		group := base.TreeItem{ID: file.Path, Label: filepath.Base(file.Path)}
		for index, item := range file.Items {
			id := file.Path + "\x00" + strconv.Itoa(index)
			if first == "" {
				first = id
			}
			group.Children = append(group.Children, base.TreeItem{ID: id, Label: item.Text})
			locations[id] = rowLocation{file: file, item: item}
		}
		groups = append(groups, group)
		expanded = append(expanded, group.ID)
		locations[group.ID] = rowLocation{file: file, item: file.Items[0]}
	}
	for _, path := range review.result.Skipped {
		groups = append(groups, base.TreeItem{ID: path, Label: path})
	}
	selected := core.NewSignal(cx, first)
	ref := new(baseeditor.Ref)
	selection := core.NewMemo(cx, func() rowLocation { return locations[selected.Get()] })
	cx.Effect(func() {
		hit := selection.Get()
		if hit.file == nil {
			return
		}
		at := baseeditor.Position(hit.item.Start)
		cx.Post(func() {
			ref.SetSelections([]baseeditor.Selection{{Anchor: at, Head: at}})
			ref.RevealPosition(at, true)
		})
	})
	resultTree := base.Tree{Ref: &todo.ref, TestID: "todo.review.items", Label: tr.TodoItems(), Style: fill,
		Items: func() []base.TreeItem { return groups }, DefaultExpanded: expanded, EstimatedSize: w.metrics().row,
		Selected: func() *string { id := selected.Get(); return &id }, OnSelectedChange: selected.Set,
		OnAction: func(id string) {
			hit := locations[id]
			if hit.file != nil {
				w.openCommitTodoLocation(tree, hit.file, hit.item, ref)
			}
		},
		Row: func(cx *core.Scope, cell base.TreeRow) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				entry := cell.Entry()
				icon := w.fileIconView(cx, "", func() string { return entry.Label }, 14, role(cx, "textMuted"))
				if !entry.Folder {
					if hit := locations[entry.ID]; hit.file != nil {
						icon = icons.View(icons.Todo, 14, role(cx, "textMuted"))
					} else {
						icon = icons.View(icons.Warning, 14, role(cx, "textMuted"))
					}
				}
				return core.View{Style: row.Merge(core.Style{Gap: 6, Height: core.Pt(w.metrics().row),
					Padding: core.Edges{Left: 4 + 14*core.Points(entry.Depth)}}), Children: []core.Node{
					gitShelfDisclosure(cx, cell), icon,
					core.Text{Content: entry.Label, MaxLines: 1},
				}}
			})
		},
	}
	preview := editor.Editor{Ref: ref, TestID: "todo.review.preview", Label: tr.TodoPreview(), ReadOnly: true, Style: fill,
		FontFamily: codeFont, FontSize: bodySize, LineHeight: codeLine,
		Value: func() string {
			if hit := selection.Get(); hit.file != nil {
				return hit.file.Text
			}
			return ""
		},
		Decorations: func() []baseeditor.Decoration {
			hit := selection.Get()
			if hit.file == nil {
				return nil
			}
			return todoDecorations(cx, []workspace.TODOItem{hit.item}, w.todoSettings.Get())
		},
	}
	return core.View{TestID: "todo.review", Style: fill, Children: []core.Node{
		core.Text{Content: commitTODOMessage(tr, review.result), Style: core.Style{Padding: core.Symmetric(4, 8)},
			StyleFunc: ui.Colored(role(cx, "textMuted"))},
		base.ResizablePanelGroup{Axis: base.Horizontal, Style: fill, HandleLabel: tr.ResizeFindPreview(), Panels: []base.ResizablePanel{
			{MinSize: 140, Children: []core.Node{resultTree}},
			{MinSize: 140, Visible: w.todoPreview.Get, Children: []core.Node{preview}},
		}},
	}}
}

func (w *workbench) openCommitTodoLocation(tree *projectTree, file *workspace.GitCommitTODOFile, item workspace.TODOItem, preview *baseeditor.Ref) {
	lineAt := func(text string) string {
		line := 0
		for value := range strings.SplitSeq(text, "\n") {
			if line == item.Start.Line {
				return value
			}
			line++
		}
		return ""
	}
	want := lineAt(file.Text)
	open := func(text string) {
		if lineAt(text) == want {
			w.openSourceLocation(tree, workspace.SourceLocation{Path: file.Path, Start: item.Start})
		} else {
			preview.Focus()
		}
	}
	if tab := w.openReplaceBuffer(file.Path); tab != nil {
		open(tab.text)
		return
	}
	review := tree.todo.activeReview.Get()
	go func() {
		doc, err := tree.root.OpenDocument(file.Path)
		w.cx.Post(func() {
			if tree != w.project.Get() || tree.todo.activeReview.Get() != review {
				return
			}
			if tab := w.openReplaceBuffer(file.Path); tab != nil {
				open(tab.text)
			} else if err == nil {
				open(doc.Text)
			} else {
				preview.Focus()
			}
		})
	}()
}
