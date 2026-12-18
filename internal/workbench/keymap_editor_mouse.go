package workbench

import (
	"slices"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	addMouseCaretID  = "editor.addOrRemoveCaret"
	rectangleMouseID = "editor.createRectangularSelectionOnMouseDrag"
)

func (w *workbench) editorMouseSelectionActions(editorRequired func(locales.Messages) string) actionCatalog {
	return actionCatalog{
		{id: addMouseCaretID, label: locales.Messages.KeymapAddOrRemoveCaret, editorOnly: true, mouseSelection: true, reason: editorRequired},
		{id: rectangleMouseID, label: locales.Messages.KeymapRectangularSelection, editorOnly: true, mouseSelection: true, reason: editorRequired,
			omitDefaultMiddleClick: w.cx.Env().OS() == core.OSLinux},
	}
}

func (w *workbench) editorMouseSelectionBound(id, binding string) bool {
	if binding == "" || w.settings != nil || w.openDialog.Get() != "" || w.contextMenu.request.Get() != nil || w.closing.Get() || w.confirming {
		return false
	}
	return w.actions.byID(id).hasKeymapBinding(w.keymap.Get(), binding, w.cx.Env().OS() == core.OSMacOS)
}

func (w *workbench) editorMouseKeymap(cx *core.Scope, b *buffer, text *core.View) {
	positionCaret := text.OnPressDown
	if positionCaret == nil || text.Responder == nil {
		return
	}
	w.editorTextDrag(cx, b, text)
	press := text.OnPressDown
	sdkResponder := *text.Responder
	responder := sdkResponder
	var rectangleWithMiddle bool
	type caretDrag struct {
		start   []editor.Selection
		anchor  editor.Position
		version uint64
	}
	var caret *caretDrag
	blockModifiers := core.Modifiers{Alt: true, Shift: true}
	resetDrag := func() {
		caret = nil
		if rectangleWithMiddle {
			sdkResponder.OnTerminate(core.ResponderEvent{})
			rectangleWithMiddle = false
		}
	}
	activate := func() {
		if w.active.Get() != b && b.group.active.Get() == b {
			w.activateTab(b, false)
		}
	}
	text.OnPressDown = func(event core.PressEvent) {
		resetDrag()
		stroke := keymapMouseStroke(core.MouseButtonEvent{Button: core.MouseButtonLeft, Modifiers: event.Modifiers})
		if !b.composing.Get() && w.editorMouseSelectionBound(addMouseCaretID, stroke) {
			start := b.ref.Selections()
			event.Modifiers, event.Clicks = core.Modifiers{}, 1
			positionCaret(event)
			at := b.caret.Get()
			caret = &caretDrag{start: start, anchor: at, version: b.version.Get()}
			b.ref.SetSelections(toggleMouseCaret(start, at, at))
			return
		}
		if !b.composing.Get() && w.editorMouseSelectionBound(rectangleMouseID, stroke) {
			event.Modifiers, event.Clicks = blockModifiers, 1
			positionCaret(event)
			return
		}
		if action := w.mouseKeymapAction(stroke, "editor"); action.id != "" {
			activate()
			event.Modifiers, event.Clicks = core.Modifiers{}, 1
			positionCaret(event)
			w.runActionIn(action.id, "editor")
			return
		}
		if event.Modifiers.Alt {
			// NSGo's built-in Alt gestures would bypass a removed or rebound shortcut.
			event.Modifiers = core.Modifiers{Shift: event.Modifiers.Shift}
			positionCaret(event)
			return
		}
		press(event)
	}
	text.OnMouseDown = func(event core.MouseButtonEvent) {
		if event.Button == core.MouseButtonLeft || event.Button == core.MouseButtonRight {
			return
		}
		stroke := keymapMouseStroke(event)
		if event.Button == core.MouseButtonMiddle && !b.composing.Get() && w.editorMouseSelectionBound(rectangleMouseID, stroke) {
			resetDrag()
			positionCaret(core.PressEvent{Position: event.Position, PagePosition: event.PagePosition, Modifiers: blockModifiers, Clicks: 1})
			rectangleWithMiddle = true
			return
		}
		if action := w.mouseKeymapAction(stroke, "editor"); action.id != "" {
			activate()
			if event.Button == core.MouseButtonMiddle {
				positionCaret(core.PressEvent{Position: event.Position, PagePosition: event.PagePosition, Clicks: 1})
			}
			w.runActionIn(action.id, "editor")
		}
	}
	move := text.OnMouseMove
	text.OnMouseMove = func(event core.MouseEvent) {
		if rectangleWithMiddle && event.PressedButton == core.MouseButtonMiddle {
			sdkResponder.OnMove(core.ResponderEvent{Position: event.Position, PagePosition: event.PagePosition})
			return
		}
		move(event)
	}
	text.OnMouseUp = func(event core.MouseButtonEvent) {
		if event.Button == core.MouseButtonMiddle && rectangleWithMiddle {
			if event.Clicks > 0 {
				sdkResponder.OnMove(core.ResponderEvent{Position: event.Position, PagePosition: event.PagePosition})
			}
			sdkResponder.OnRelease(core.ResponderEvent{Position: event.Position, PagePosition: event.PagePosition})
			rectangleWithMiddle = false
		}
	}
	responder.OnMove = func(event core.ResponderEvent) {
		sdkResponder.OnMove(event)
		if caret != nil && caret.version == b.version.Get() {
			b.ref.SetSelections(toggleMouseCaret(caret.start, caret.anchor, b.caret.Get()))
		}
	}
	responder.OnRelease = func(event core.ResponderEvent) {
		caret = nil
		sdkResponder.OnRelease(event)
	}
	responder.OnTerminate = func(event core.ResponderEvent) {
		caret = nil
		sdkResponder.OnTerminate(event)
	}
	text.Responder = &responder
}

func toggleMouseCaret(start []editor.Selection, anchor, head editor.Position) []editor.Selection {
	selections := slices.Clone(start)
	if anchor == head && len(selections) > 1 {
		if index := slices.Index(selections, editor.Selection{Anchor: head, Head: head}); index >= 0 {
			return slices.Delete(selections, index, index+1)
		}
	}
	return append(selections, editor.Selection{Anchor: anchor, Head: head})
}
