package workbench

import (
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/sergi/go-diff/diffmatchpatch"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) projectReplaceControls(cx *core.Scope, r *findResults, id string, run func(bool)) []core.Node {
	tr, rep := locales.For(cx), r.replacement
	disabled := func(all bool) bool {
		if r.running.Get() || rep.run.Get() != nil || r.message.Get() != "" {
			return true
		}
		return len(r.replaceHits(all)) == 0 && (!all || !r.limited.Get())
	}
	return []core.Node{
		ui.Checkbox{Text: tr.SearchPreview(), Checked: rep.preview.Get, OnChange: rep.preview.Set},
		core.Text{TestID: id + ".replace-status", ContentFunc: rep.status.Get, LiveRegion: core.LiveRegionPolite, MaxLines: 1,
			Style: core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, StyleFunc: func() core.Style {
				return w.textStyle(labelSize).Merge(core.Style{Color: cx.Palette().TextMuted})
			}},
		core.Show{When: func() bool { return rep.run.Get() != nil }, Then: func(*core.Scope) core.Node {
			return ui.Button{TestID: id + ".replace-stop", Text: tr.StopReplace(), Variant: ui.ButtonOutline, OnPress: func() {
				if run := rep.run.Get(); run != nil {
					run.cancel()
				}
			}}
		}},
		ui.Button{TestID: id + ".replace-all", Text: tr.ReplaceAll(), Variant: ui.ButtonOutline,
			Disabled: func() bool { return disabled(true) }, OnPress: func() { run(true) }},
		ui.Button{TestID: id + ".replace-selected", Text: tr.ReplaceText(), Variant: ui.ButtonPrimary,
			Disabled: func() bool { return disabled(false) }, OnPress: func() { run(false) }},
	}
}

func (w *workbench) findDockReplaceControls(cx *core.Scope, tree *projectTree, r *findResults) []core.Node {
	if r.replacement == nil {
		return nil
	}
	return []core.Node{core.View{Style: row.Merge(core.Style{Gap: 6, Wrap: core.Wrap, Padding: core.Symmetric(4, 8)}),
		Children: w.projectReplaceControls(cx, r, "find-tool", func(all bool) {
			w.requestProjectReplace(tree, r, all, nil)
		})}}
}

type replacementDiff struct {
	changes []diffmatchpatch.Diff
	message string
}

func (w *workbench) projectReplacePreview(cx *core.Scope, r *findResults, doc *findPreview) core.Node {
	tr, rep := locales.For(cx), r.replacement
	current := core.NewSignal(cx, (*replacementDiff)(nil))
	cx.Effect(func() {
		hit, ok := r.selectedHit()
		if !ok || hit.Path != doc.path {
			current.Set(nil)
			return
		}
		if rep.excluded.Get()[hit] {
			current.Set(&replacementDiff{message: tr.ExcludeMatch()})
			return
		}
		query, value, preserve := r.query, rep.text.Get(), rep.preserve.Get()
		ctx := cx.Context()
		go func() {
			out := &replacementDiff{}
			matcher, err := workspace.CompileTextQuery(query.TextQuery)
			if err == nil {
				var patch workspace.TextReplacement
				patch, err = planProjectReplacement(ctx, matcher, doc.text, replaceTarget{path: doc.path, only: []workspace.TextHit{hit}}, value, preserve, false)
				if err == nil && len(patch.Edits) > 0 {
					index := workspace.IndexText(doc.text)
					begin := index.Offset(workspace.Position{Line: hit.Start.Line})
					end := index.Offset(workspace.Position{Line: hit.End.Line + 1})
					if !strings.HasSuffix(doc.text, "\n") && end <= index.Offset(hit.End) {
						end = len(doc.text)
					}
					startMatch, endMatch := index.Offset(hit.Start), index.Offset(hit.End)
					sameLine := end >= endMatch && startMatch >= begin
					if sameLine {
						out.changes = []diffmatchpatch.Diff{
							{Type: diffmatchpatch.DiffEqual, Text: doc.text[begin:startMatch]},
							{Type: diffmatchpatch.DiffDelete, Text: doc.text[startMatch:endMatch]},
							{Type: diffmatchpatch.DiffInsert, Text: patch.Edits[0].Text},
							{Type: diffmatchpatch.DiffEqual, Text: doc.text[endMatch:end]},
						}
					}
				}
			}
			if err != nil {
				out.message = tr.SearchResultsChanged()
			} else if len(out.changes) == 0 {
				out.message = tr.NoReplacementChanges()
			}
			cx.Post(func() {
				if ctx.Err() == nil {
					current.Set(out)
				}
			})
		}()
	})
	return core.Dynamic(func(*core.Scope) core.Node {
		preview := current.Get()
		if preview == nil {
			return nil
		}
		if preview.message != "" {
			return core.Text{Content: preview.message, Style: core.Style{Padding: core.All(8)}, StyleFunc: func() core.Style { return w.textStyle(labelSize) }}
		}
		lines := func(skip diffmatchpatch.Operation, label string) core.Node {
			spans := make([]core.Span, 0, len(preview.changes))
			for _, change := range preview.changes {
				if change.Type == skip {
					continue
				}
				span := core.Span{Content: change.Text}
				switch change.Type {
				case diffmatchpatch.DiffDelete:
					span.Style = core.Style{Background: cx.Palette().Danger.Faded(.18), TextDecoration: core.TextDecorationLineThrough}
				case diffmatchpatch.DiffInsert:
					span.Style = core.Style{Background: cx.Palette().Success.Faded(.18)}
				}
				spans = append(spans, span)
			}
			return core.Text{Label: label, Spans: slices.Clip(spans), Style: core.Style{FontFamily: codeFont, FontSize: bodySize}}
		}
		return core.Scroll{TestID: "find-replacement-preview", Style: fill, Children: []core.Node{
			core.View{Style: core.Style{Gap: 6, Padding: core.All(8)}, Children: []core.Node{
				lines(diffmatchpatch.DiffInsert, tr.TextToFind()),
				lines(diffmatchpatch.DiffDelete, tr.ReplaceWith()),
			}},
		}}
	})
}
