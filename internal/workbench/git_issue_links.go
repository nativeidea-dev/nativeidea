package workbench

import (
	"context"
	"slices"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func (w *workbench) gitIssueSpans(cx *core.Scope, tree *projectTree, content func() string) func() []core.Span {
	text := core.NewMemo(cx, content)
	rules := core.NewMemoFunc(cx, func() []workspace.IssueLinkRule {
		settings := w.issueNavigation.Get()
		if project := settings.Projects[tree.root.Path]; project != nil {
			return project
		}
		return settings.Global
	}, slices.Equal)
	type result struct {
		text  string
		links []workspace.IssueLink
	}
	matches := core.NewSignalFunc(cx, result{}, nil)
	cx.Effect(func() {
		source, configured := text.Get(), rules.Get()
		matches.Set(result{})
		if source == "" || len(configured) == 0 {
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			links := workspace.IssueLinks(ctx, source, configured)
			cx.Post(func() {
				if ctx.Err() == nil && w.project.Get() == tree {
					matches.Set(result{text: source, links: links})
				}
			})
		}()
	})
	return func() []core.Span {
		source, found := text.Get(), matches.Get()
		if found.text != source || len(found.links) == 0 {
			return []core.Span{{Content: source}}
		}
		spans := make([]core.Span, 0, len(found.links)*2+1)
		end := 0
		for _, match := range found.links {
			if match.Start > end {
				spans = append(spans, core.Span{Content: source[end:match.Start]})
			}
			label := source[match.Start:match.End]
			spans = append(spans, core.Span{Content: label, Attachment: &base.Link{Href: match.URL, Label: label,
				Tooltip: core.Text{Content: match.URL},
				Style:   core.Style{Cursor: core.CursorPointer, Group: "issue-link"},
				StyleFunc: func() core.Style {
					return core.Style{Color: role(cx, "link")(), FocusVisible: hoverStyle(cx).FocusVisible}
				},
				Children: []core.Node{core.Text{Content: label, MaxLines: 1, Style: core.Style{
					GroupStyle: &core.GroupStyle{Name: "issue-link", Hover: &core.Style{TextDecoration: core.TextDecorationUnderline}},
				}}},
			}})
			end = match.End
		}
		if end < len(source) {
			spans = append(spans, core.Span{Content: source[end:]})
		}
		return spans
	}
}
