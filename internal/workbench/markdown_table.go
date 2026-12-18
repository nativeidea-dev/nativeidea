package workbench

import (
	"github.com/nativeidea-dev/nativeidea/internal/markdown"
	"slices"
	"sort"

	"github.com/nsgo-dev/nsgo/base/textview"
	"github.com/nsgo-dev/nsgo/core"
)

type markdownTableRow struct{ block, row int }

// Zero-width attachments give the native table's laid-out rows scroll
// anchors while retaining its shared columns and selectable cell text.
func markdownTableAnchors(block int, table textview.Table) textview.Table {
	withAnchor := func(row []textview.TableCell, i int) []textview.TableCell {
		if len(row) == 0 {
			return row
		}
		row = slices.Clone(row)
		anchor := textview.Custom{Name: "table-row-anchor", Data: markdownTableRow{block, i}}
		row[0].Content = append([]textview.Inline{anchor}, row[0].Content...)
		return row
	}
	table.Head = withAnchor(table.Head, 0)
	table.Rows = slices.Clone(table.Rows)
	for i, row := range table.Rows {
		table.Rows[i] = withAnchor(row, i+1)
	}
	return table
}

func (m *markdownState) tableAnchorSpan(node textview.Custom) core.Span {
	row, ok := node.Data.(markdownTableRow)
	if !ok {
		return core.Span{Content: textview.PlainText([]textview.Inline{node})}
	}
	return core.Span{Attachment: core.Func(func(cx *core.Scope) core.Node {
		ref := new(core.Ref)
		m.tableRows[row] = ref
		cx.Cleanup(func() {
			if m.tableRows[row] == ref {
				delete(m.tableRows, row)
			}
		})
		return core.View{Ref: ref, PointerEvents: core.PointerEventsNone, Style: core.Style{
			Width: core.Pt(0), Height: core.Pt(1), VerticalAlign: core.VerticalAlignTextTop,
		}}
	})}
}

func (m *markdownState) tableRowBounds(block, row, count int, table core.Bounds) (core.Bounds, bool) {
	first, target := m.tableRows[markdownTableRow{block, 0}], m.tableRows[markdownTableRow{block, row}]
	if first == nil || target == nil {
		return core.Bounds{}, false
	}
	initial, firstPlaced := first.Bounds()
	current, placed := target.Bounds()
	if !firstPlaced || !placed {
		return core.Bounds{}, false
	}
	inset := initial.Origin.Y - table.Origin.Y
	top, bottom := current.Origin.Y-inset, table.Origin.Y+table.Size.Height
	if row+1 < count {
		next := m.tableRows[markdownTableRow{block, row + 1}]
		if next == nil {
			return core.Bounds{}, false
		}
		bounds, ok := next.Bounds()
		if !ok {
			return core.Bounds{}, false
		}
		bottom = bounds.Origin.Y - inset
	}
	table.Origin.Y, table.Size.Height = top, bottom-top
	return table, table.Size.Height > 0
}

func (m *markdownState) tableScrollRegion(block int, span markdown.Span, bounds core.Bounds, line int, at core.Points) (markdown.Span, core.Bounds) {
	if span.Kind != "table" || m.tableRows[markdownTableRow{block, 0}] == nil {
		return span, bounds
	}
	count := span.End - span.Start - 1
	row := max(0, min(count-1, line-span.Start-1))
	if line < 0 {
		row = min(count-1, sort.Search(count, func(row int) bool {
			frame, ok := m.tableRowBounds(block, row, count, bounds)
			return ok && frame.Origin.Y+frame.Size.Height > at
		}))
	}
	frame, ok := m.tableRowBounds(block, row, count, bounds)
	if !ok {
		return span, bounds
	}
	if row == 0 {
		span.End = span.Start + 2
	} else {
		span.Start += row + 1
		span.End = span.Start + 1
	}
	return span, frame
}
