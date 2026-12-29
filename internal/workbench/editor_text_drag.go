package workbench

import (
	"math"
	"slices"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func (w *workbench) editorTextDrag(cx *core.Scope, b *buffer, view *core.View) {
	if view.Responder == nil || view.OnPressDown == nil || b.isSystemReadOnly() {
		return
	}
	type drag struct {
		selection editor.Selection
		span      editor.Range
		down      core.Point
		version   uint64
		moved     bool
		copyText  bool
	}
	var current *drag
	press := view.OnPressDown
	view.OnPressDown = func(event core.PressEvent) {
		current = nil
		if event.Clicks == 1 && event.Modifiers == (core.Modifiers{}) && !b.isReadOnly() && !b.composing.Get() && w.currentEditorGeneral.Get().DragAndDrop {
			selections := b.ref.Selections()
			if len(selections) == 1 && selections[0].Head != selections[0].Anchor {
				selection := selections[0]
				start, end := selection.Anchor, selection.Head
				if comparePosition(start, end) > 0 {
					start, end = end, start
				}
				span := editor.Range{Start: start, End: end}
				if slices.ContainsFunc(b.ref.RangeBounds(span), func(bounds editor.Bounds) bool {
					return pointInBounds(event.PagePosition, bounds.Page)
				}) {
					current = &drag{selection: selection, span: span, down: event.PagePosition, version: b.version.Get()}
				}
			}
		}
		press(event)
	}
	move := view.OnMouseMove
	view.OnMouseMove = func(event core.MouseEvent) {
		if current != nil {
			current.copyText = event.Modifiers.Control
			if cx.Env().OS() == core.OSMacOS {
				current.copyText = event.Modifiers.Alt
			}
		}
		move(event)
	}
	responder := *view.Responder
	moving, end, cancel := responder.OnMove, responder.OnRelease, responder.OnTerminate
	responder.OnMove = func(event core.ResponderEvent) {
		if current != nil && !current.moved {
			if math.Hypot(float64(event.PagePosition.X-current.down.X), float64(event.PagePosition.Y-current.down.Y)) < 4 {
				return
			}
			current.moved = true
		}
		moving(event)
	}
	responder.OnRelease = func(event core.ResponderEvent) {
		pending := current
		current = nil
		end(event)
		if pending == nil || !pending.moved || pending.version != b.version.Get() || b.composing.Get() {
			return
		}
		position := b.caret.Get()
		b.ref.SetSelections([]editor.Selection{pending.selection})
		if pointInBounds(event.PagePosition, b.editorFrame) &&
			(comparePosition(position, pending.span.Start) < 0 || comparePosition(position, pending.span.End) > 0) {
			moveEditorSelection(b, pending.span, position, pending.copyText)
		}
	}
	responder.OnTerminate = func(event core.ResponderEvent) {
		pending := current
		current = nil
		cancel(event)
		if pending != nil && pending.moved && pending.version == b.version.Get() {
			b.ref.SetSelections([]editor.Selection{pending.selection})
		}
	}
	view.Responder = &responder
}

func pointInBounds(point core.Point, bounds core.Bounds) bool {
	return point.X >= bounds.Origin.X && point.X < bounds.Origin.X+bounds.Size.Width &&
		point.Y >= bounds.Origin.Y && point.Y < bounds.Origin.Y+bounds.Size.Height
}

func moveEditorSelection(b *buffer, selection editor.Range, destination editor.Position, copyText bool) {
	document := workspace.IndexText(b.text)
	start, end := document.Offset(workspace.Position(selection.Start)), document.Offset(workspace.Position(selection.End))
	text := document.Text[start:end]
	offset := document.Offset(workspace.Position(destination))
	edits := []editor.Edit{{Range: editor.Range{Start: destination, End: destination}, Text: text}}
	if !copyText {
		edits = append(edits, editor.Edit{Range: selection})
		if offset > end {
			offset -= len(text)
		}
	}
	b.ref.Edit(edits)
	updated := workspace.IndexText(b.text)
	b.ref.SetSelections([]editor.Selection{{
		Anchor: editor.Position(updated.Position(offset)), Head: editor.Position(updated.Position(offset + len(text))),
	}})
}
