package workbench

import (
	"math"
	"path/filepath"

	"github.com/nsgo-dev/nsgo/base"
	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) problemsBody(cx *core.Scope, side bool, toolbar, tree core.Node, selected func() goProblem) core.Node {
	tr := locales.For(cx)
	options := w.problemsOptions
	axis, index, minimum := base.Horizontal, 0, core.Points(120)
	resultsStyle := fill.Merge(core.Style{Direction: core.Row})
	if side {
		axis, index, minimum = base.Vertical, 1, 60
		resultsStyle = fill
	}
	size := core.NewSignal(cx, core.Points(0))
	panelSize := func(preview bool) func() core.Points {
		return func() core.Points {
			split := options.Get().PreviewSplit[index]
			if split <= 0 || split >= 1 {
				split = 0.5
			}
			if preview {
				split = 1 - split
			}
			return size.Get() * core.Points(split)
		}
	}
	return base.ResizablePanelGroup{TestID: "problems.body", Axis: axis, Style: fill, HandleLabel: tr.ResizeFindPreview(),
		HandleStyleFunc: func() core.Style { return core.Style{Background: role(cx, "line")()} },
		OnLayout: func(b core.Bounds) {
			if side {
				size.Set(b.Size.Height)
			} else {
				size.Set(b.Size.Width)
			}
		},
		OnResize: func(sizes []core.Points) {
			if len(sizes) == 2 && sizes[0]+sizes[1] > 0 {
				w.storeSetting(options.Update(func(p problemsOptions) problemsOptions {
					p.PreviewSplit[index] = float32(sizes[0] / (sizes[0] + sizes[1]))
					return p
				}))
			}
		},
		Panels: []base.ResizablePanel{
			{Size: panelSize(false), MinSize: minimum, Children: []core.Node{
				core.View{Style: resultsStyle, Children: []core.Node{toolbar, tree}},
			}},
			{Size: panelSize(true), MinSize: minimum, Visible: func() bool { return options.Get().Preview }, Children: []core.Node{
				w.problemPreview(cx, selected),
			}},
		},
	}
}

func (w *workbench) problemEmptyText(cx *core.Scope, id string, message func() string) core.Node {
	return core.View{Style: center.Merge(core.Style{Position: core.Absolute, Top: core.Pt(0), Left: core.Pt(0),
		Right: core.Pt(0), Bottom: core.Pt(0), PointerEvents: core.PointerEventsNone,
		Padding: core.Symmetric(0, 8)}), Children: []core.Node{
		core.Text{TestID: id, ContentFunc: message, StyleFunc: func() core.Style {
			return w.textStyle(bodySize).Merge(core.Style{Color: role(cx, "textMuted")()})
		}},
	}}
}

func (w *workbench) problemPreview(cx *core.Scope, selected func() goProblem) core.Node {
	tr := locales.For(cx)
	document := core.NewMemo(cx, func() *document {
		if path := selected().path; path != "" {
			if b := w.openReplaceBuffer(path); b != nil {
				return b.document
			}
		}
		return nil
	})
	return core.View{TestID: "problems.preview", LabelFunc: tr.TodoShowPreview, Style: fill, StyleFunc: func() core.Style {
		return core.Style{Background: w.toolWindowSurface(cx)}
	}, Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
		doc := document.Get()
		if doc == nil {
			return w.problemEmptyText(cx, "problems.preview.empty", tr.ProblemsSelectPreview)
		}
		ref := new(baseeditor.Ref)
		cx.Effect(func() {
			at := selected().Range.Start
			cx.Post(func() {
				ref.SetSelections([]baseeditor.Selection{{Anchor: at, Head: at}})
				ref.RevealPosition(at, true)
			})
		})
		return editor.Editor{
			TestID: "problems.preview.editor", Label: tr.TodoShowPreview(), Ref: ref,
			Style:    fill.Merge(core.Style{Padding: core.Edges{Top: 4, Left: 12}}),
			ReadOnly: true, NoFolding: true, NoIndentGuides: true, ScrollBeyondLastLine: -1,
			NoHighlighting: len(doc.text) > 1<<20,
			LanguageFunc:   func() string { return filepath.Base(doc.path.Get()) },
			FontFamily:     codeFont, FontSize: bodySize, LineHeight: 19,
			Value: func() string { doc.version.Get(); return doc.text },
			StylesFunc: func() baseeditor.Styles {
				return baseeditor.Styles{
					Gutter:           core.Style{Color: role(cx, "gutter")()},
					ActiveLineNumber: core.Style{Color: role(cx, "textMuted")()},
					ActiveLine:       core.Style{Background: role(cx, "currentLine")()},
				}
			},
			Decorations: func() []baseeditor.Decoration {
				p := selected()
				if p.path != doc.path.Get() {
					return nil
				}
				r := p.Range
				if r.End.Line != r.Start.Line {
					r.End = baseeditor.Position{Line: r.Start.Line, Column: math.MaxInt32}
				}
				r.End.Column = max(r.End.Column, r.Start.Column+1)
				return []baseeditor.Decoration{{Range: r, Style: core.Style{Background: role(cx, "tabFill")(), CornerRadius: 2}}}
			},
		}
	})}}
}
