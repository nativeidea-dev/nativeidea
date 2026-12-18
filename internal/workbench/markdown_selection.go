package workbench

import (
	"context"
	"strings"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/markdown"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func markdownSelectionText(text string) string {
	if len(text) > 800 || strings.Contains(text, "\n") {
		return ""
	}
	if fields := strings.Fields(text); len(fields) == 1 {
		text = strings.TrimRightFunc(text, func(r rune) bool { return r == ' ' || r == '\t' })
	}
	if n := core.UTF16Len(text); n < 2 || n > 200 || strings.TrimSpace(text) == "" {
		return ""
	}
	return text
}

func (m *markdownState) updateSourceSelection(ref *editor.Ref, selections []editor.Selection) {
	var text string
	if len(selections) == 1 {
		s := selections[0]
		width := max(s.Head.Column, s.Anchor.Column) - min(s.Head.Column, s.Anchor.Column)
		if s.Head.Line == s.Anchor.Line && width <= 200 {
			text = markdownSelectionText(ref.SelectedText())
		}
	}
	m.sourceSelection.Set(text)
}

func (w *workbench) watchMarkdownSelection(cx *core.Scope, b *buffer) *core.Signal[*markdown.Matches] {
	m := b.markdown
	matches := core.NewSignal(cx, (*markdown.Matches)(nil))
	var cancel context.CancelFunc
	cx.Cleanup(func() {
		if cancel != nil {
			cancel()
		}
	})
	cx.Effect(func() {
		if cancel != nil {
			cancel()
		}
		matches.Set(nil)
		doc := m.doc.Get()
		if doc == nil || m.mode.Get() == markdownEditor || w.markdownPreferences.Get().DisableSelectionMatches {
			return
		}
		text := markdownSelectionText(m.selected.Get())
		if text == "" && m.mode.Get() == markdownSplit && !b.find.open.Get() {
			text = m.sourceSelection.Get()
		}
		if text == "" {
			return
		}
		const limit = 500
		ctx, stop := context.WithCancel(cx.Context())
		cancel = stop
		go func() {
			found := markdown.Scan(ctx, doc, workspace.TextQuery{Text: text, Case: true}, limit+1)
			cx.Post(func() {
				if ctx.Err() == nil && len(found.Hits) <= limit {
					matches.Set(found)
				}
			})
		}()
	})
	return matches
}

func markdownSelectionColor(cx *core.Scope) core.Color {
	return cx.Palette().Colors["editorText"].Faded(.09)
}

func (w *workbench) markdownSourceMatches(cx *core.Scope, b *buffer) []editor.Decoration {
	m := b.markdown
	if m == nil || m.mode.Get() != markdownSplit || w.markdownPreferences.Get().DisableSelectionMatches || b.find.open.Get() {
		return nil
	}
	query := markdownSelectionText(m.selected.Get())
	doc := m.doc.Get()
	if query == "" || doc == nil || doc.Version != b.version.Get() {
		return nil
	}
	b.viewChanged.Get()
	visible := b.ref.VisibleRange()
	index := doc.Source
	start, end := index.Offset(workspace.Position(visible.Start)), index.Offset(workspace.Position(visible.End))
	style := core.Style{Background: markdownSelectionColor(cx)}
	var decorations []editor.Decoration
	for start < end {
		offset := strings.Index(index.Text[start:end], query)
		if offset < 0 {
			break
		}
		from, to := start+offset, start+offset+len(query)
		r := editor.Range{Start: editor.Position(index.Position(from)), End: editor.Position(index.Position(to))}
		decorations = append(decorations, editor.Decoration{Range: r, Style: style})
		if len(decorations) > 500 {
			return nil
		}
		start = to
	}
	return decorations
}
