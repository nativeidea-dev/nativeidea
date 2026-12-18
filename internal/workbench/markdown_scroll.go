package workbench

import (
	"sort"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func sameScrollPosition(a, b core.Points) bool { return max(a, b)-min(a, b) <= 1 }

func (m *markdownState) blockBounds(row int) (core.Bounds, bool) {
	if ref := m.blocks[row]; ref != nil {
		return ref.Bounds()
	}
	return core.Bounds{}, false
}

func (m *markdownState) previewScrollLimit() (core.Points, bool) {
	content, ok := m.content.Bounds()
	view, visible := m.scroll.Bounds()
	return max(0, content.Size.Height-view.Size.Height), ok && visible && view.Size.Height > 0
}

func (m *markdownState) scrollPreview(offset core.Points) bool {
	limit, ok := m.previewScrollLimit()
	if !ok {
		return false
	}
	offset = min(max(0, offset), limit)
	if !sameScrollPosition(offset, m.offset.Y) {
		m.previewScrollTarget = &offset
		m.scroll.ScrollTo(core.Point{Y: offset}, false)
	}
	return true
}

func (m *markdownState) revealSource(position editor.Position) {
	doc := m.doc.Get()
	if doc == nil || m.mode.Get() == markdownEditor || len(doc.Spans) == 0 {
		m.pendingPosition = &position
		return
	}
	i := max(0, sort.Search(len(doc.Spans), func(i int) bool { return doc.Spans[i].Start > position.Line })-1)
	block, ok := m.blockBounds(i)
	view, visible := m.scroll.Bounds()
	if !ok || block.Size.Height <= 0 || !visible {
		m.pendingPosition = &position
		return
	}
	span, block := m.tableScrollRegion(i, doc.Spans[i], block, position.Line, 0)
	start, end := doc.LineOffset(span.Start), doc.LineOffset(span.End)
	at := doc.Source.Offset(workspace.Position(position))
	progress := core.Points(min(max(at-start, 0), end-start)) / core.Points(max(1, end-start))
	y := m.offset.Y + block.Origin.Y - view.Origin.Y + progress*block.Size.Height
	if position == (editor.Position{}) {
		y = 0
	}
	m.pendingPosition = nil
	if !m.scrollPreview(y) {
		m.pendingPosition = &position
	}
}

func (m *markdownState) restorePreviewScroll() {
	if m.restoreOffset != nil && m.mode.Get() != markdownEditor && m.scrollPreview(m.restoreOffset.Y) {
		m.restoreOffset = nil
	}
}

func (w *workbench) markdownScrolled(b *buffer, e core.ScrollEvent) {
	m := b.markdown
	previous := m.offset.Y
	m.offset = e.Offset
	b.viewChanged.Update(func(n uint64) uint64 { return n + 1 })
	if target := m.previewScrollTarget; target != nil {
		if sameScrollPosition(e.Offset.Y, *target) {
			return
		}
		m.previewScrollTarget = nil
	}
	if previous == e.Offset.Y {
		return
	}
	doc, mode := m.doc.Get(), m.mode.Get()
	view, ok := m.scroll.Bounds()
	if !ok || doc == nil || doc.Version != b.version.Get() || len(doc.Spans) == 0 || b != w.active.Get() || mode == markdownEditor {
		return
	}
	i := sort.Search(len(doc.Spans), func(i int) bool {
		bounds, ok := m.blockBounds(i)
		return ok && bounds.Origin.Y+bounds.Size.Height > view.Origin.Y
	})
	i = min(i, len(doc.Spans)-1)
	block, ok := m.blockBounds(i)
	if !ok {
		return
	}
	span, block := m.tableScrollRegion(i, doc.Spans[i], block, -1, view.Origin.Y)
	progress := min(1, max(0, (view.Origin.Y-block.Origin.Y)/max(1, block.Size.Height)))
	start, end := doc.LineOffset(span.Start), doc.LineOffset(span.End)
	offset := min(start+int(progress*core.Points(end-start)), max(start, end-1))
	position := editor.Position(doc.Position(offset))
	if mode == markdownPreview {
		b.caret.Set(position)
		w.recordNavigation(b, false)
		return
	}
	if b.ref.VisibleRange().Start == position {
		return
	}

	before := b.ref.ScrollOffset()
	offset = doc.Source.Offset(workspace.Position(position))
	_, width := utf8.DecodeRuneInString(doc.Source.Text[offset:])
	afterPosition := editor.Position(doc.Position(min(offset+width, len(doc.Source.Text))))
	bounds := b.ref.RangeBounds(editor.Range{Start: position, End: afterPosition})
	if len(bounds) > 0 {
		b.ref.SetScrollOffset(core.Point{Y: before.Y + bounds[0].Frame.Origin.Y})
	} else {
		b.ref.RevealPosition(position, false)
	}
	if after := b.ref.ScrollOffset().Y; !sameScrollPosition(after, before.Y) {
		m.sourceScrollTarget = &after
	}
}

func (w *workbench) markdownSourceScrolled(b *buffer) {
	m := b.markdown
	if m == nil || m.mode.Get() != markdownSplit || b != w.active.Get() {
		return
	}
	offset := b.ref.ScrollOffset().Y
	if offset == m.lastSourceScroll {
		return
	}
	m.lastSourceScroll = offset
	if target := m.sourceScrollTarget; target != nil {
		if sameScrollPosition(offset, *target) {
			return
		}
		m.sourceScrollTarget = nil
	}
	if doc := m.doc.Get(); doc != nil && doc.Version == b.version.Get() {
		m.revealSource(b.ref.VisibleRange().Start)
	}
}
