package workbench

import (
	"strconv"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nativeidea-dev/nativeidea/internal/icons"

	"github.com/nativeidea-dev/nativeidea/locales"
)

func markdownFootnoteBacklinks(cx *core.Scope, m *markdownState, row int) core.Node {
	tr := locales.For(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		doc := m.doc.Get()
		if doc == nil || row < len(doc.Content.Blocks) || row >= len(doc.Content.Blocks)+len(doc.Content.Footnotes) {
			return nil
		}
		note := doc.Content.Footnotes[row-len(doc.Content.Blocks)]
		var links []core.Node
		for citation, target := range doc.Citations[note.Label] {
			button := iconButton(cx, "markdown-footnote.back", func() string {
				return tr.ReturnToFootnoteReference(strconv.Itoa(citation + 1))
			}, icons.Undo, 22, func() { m.revealBlock(target) })
			links = append(links, button)
		}
		return core.View{Style: rowStyleForFootnotes, Children: links}
	})
}

var rowStyleForFootnotes = row.Merge(core.Style{Gap: 2, Wrap: core.Wrap})

func (m *markdownState) revealBlock(row int) {
	if ref := m.blocks[row]; ref != nil {
		ref.Reveal(core.RevealOptions{Vertical: core.ScrollAlignNearest})
	}
}
