package workbench

import (
	"context"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/go-dap"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type debugExpression struct {
	span editor.Range
	text string
}

func debugSelectionExpression(source string, selections []editor.Selection) (debugExpression, bool) {
	if len(selections) != 1 || selections[0].Anchor == selections[0].Head {
		return debugExpression{}, false
	}
	index := workspace.IndexText(source)
	a, b := index.Offset(workspace.Position(selections[0].Anchor)), index.Offset(workspace.Position(selections[0].Head))
	start, end := min(a, b), max(a, b)
	text := strings.TrimSpace(source[start:end])
	if text == "" || strings.ContainsAny(text, "\r\n") || core.UTF16Len(text) > 200 {
		return debugExpression{}, false
	}
	return debugExpression{editor.Range{Start: editor.Position(index.Position(start)), End: editor.Position(index.Position(end))}, text}, true
}

// Hover follows the identifier's member chain to the left, without expanding calls.
func debugExpressionAt(source string, position editor.Position, selections []editor.Selection) (debugExpression, bool) {
	index := workspace.IndexText(source)
	at := index.Offset(workspace.Position(position))
	if len(selections) > 0 {
		a, b := index.Offset(workspace.Position(selections[0].Anchor)), index.Offset(workspace.Position(selections[0].Head))
		if a != b && at >= min(a, b) && at <= max(a, b) {
			start, end := min(a, b), max(a, b)
			text := strings.TrimSpace(source[start:end])
			return debugExpression{editor.Range{Start: editor.Position(index.Position(start)), End: editor.Position(index.Position(end))}, text},
				text != "" && !strings.ContainsAny(text, "\r\n")
		}
	}
	ident := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) || r == '_' || r == '$' }
	start, end := at, at
	for end < len(source) {
		r, size := utf8.DecodeRuneInString(source[end:])
		if !ident(r) {
			break
		}
		end += size
	}
	for start > 0 {
		r, size := utf8.DecodeLastRuneInString(source[:start])
		if ident(r) {
			start -= size
			continue
		}
		if r == '.' && start > 1 {
			previous, _ := utf8.DecodeLastRuneInString(source[:start-1])
			if ident(previous) {
				start--
				continue
			}
		}
		break
	}
	if start == end {
		return debugExpression{}, false
	}
	first, _ := utf8.DecodeRuneInString(source[start:end])
	if first >= '0' && first <= '9' {
		return debugExpression{}, false
	}
	return debugExpression{editor.Range{Start: editor.Position(index.Position(start)), End: editor.Position(index.Position(end))}, source[start:end]}, true
}

type debugValueHint struct {
	expression debugExpression
	value      dap.Variable
	selection  bool
	expanded   bool
}

func (w *workbench) debugValueTooltips(cx *core.Scope, b *buffer, e *editor.Editor) (core.Node, func(*core.View)) {
	hint := core.NewSignal[*debugValueHint](cx, nil)
	selectionRevision := core.NewSignal[uint64](cx, 0)
	navigationModifier := core.NewMemo(cx, func() bool {
		return core.KeyHeld(cx, "ctrl") || core.KeyHeld(cx, "meta")
	})
	editorCtx := cx.Context()
	var revision, leaveRevision, lastSelection uint64
	var cancel context.CancelFunc
	var stopTimer func() bool
	var stopLeaveTimer func() bool
	var pendingExpr debugExpression
	var hasPendingExpr bool
	var activeScroll core.Point
	var textRef *core.Ref
	popupHovered := false
	cancelLeave := func() {
		leaveRevision++
		if stopLeaveTimer != nil {
			stopLeaveTimer()
			stopLeaveTimer = nil
		}
	}
	clear := func() {
		revision++
		cancelLeave()
		hasPendingExpr = false
		pendingExpr = debugExpression{}
		activeScroll = core.Point{}
		if stopTimer != nil {
			stopTimer()
			stopTimer = nil
		}
		if cancel != nil {
			cancel()
			cancel = nil
		}
		popupHovered = false
		hint.Set(nil)
	}
	scheduleLeave := func() {
		if popupHovered {
			return
		}
		cancelLeave()
		leave := leaveRevision
		cx.Run(func() {
			stopLeaveTimer = cx.AfterFunc(editorHoverLeaveGraceDelay, func() {
				stopLeaveTimer = nil
				value := hint.GetUntracked()
				if leave == leaveRevision && !popupHovered && (value == nil || !value.expanded && !value.selection) {
					clear()
				}
			})
		})
	}
	cx.Cleanup(clear)
	currentSession := func() *goDebugSession {
		if w.active.Get() != b || w.openDialog.Get() != "" {
			return nil
		}
		session := w.goDebugSession()
		if session == nil || !session.active.Get() || session.stopped.Get() == nil || session.frame.Get() == 0 {
			return nil
		}
		return session
	}
	requestValue := func(session *goDebugSession, expr debugExpression, selection bool, delay time.Duration) {
		clear()
		request := revision
		scroll := b.ref.ScrollOffset()
		activeScroll = scroll
		if !selection {
			pendingExpr = expr
			hasPendingExpr = true
		}
		version, path, selected := b.version.Get(), b.path.Get(), selectionRevision.Get()
		prefs := w.currentDebuggerDataViewPreferences()
		valid := func() bool {
			return request == revision && currentSession() == session && b.version.Get() == version &&
				b.path.Get() == path && b.ref.ScrollOffset() == scroll && selectionRevision.Get() == selected &&
				w.currentDebuggerDataViewPreferences() == prefs && (selection || !navigationModifier.Get())
		}
		ctx, stop := context.WithCancel(editorCtx)
		cancel = stop
		cx.Run(func() {
			stopTimer = cx.AfterFunc(delay, func() {
				stopTimer = nil
				if !valid() {
					return
				}
				session.evaluateContext(cx, ctx, expr.text, "hover", func(value dap.Variable, err error) {
					if request == revision {
						hasPendingExpr = false
					}
					if err == nil && valid() {
						hint.Set(&debugValueHint{expression: expr, value: value, selection: selection})
						if selection {
							cx.Run(func() {
								stopTimer = cx.AfterFunc(60*time.Second, clear)
							})
						}
					}
				})
			})
		})
	}
	cx.Effect(func() {
		if navigationModifier.Get() {
			if value := hint.GetUntracked(); value == nil || !value.expanded && !value.selection {
				clear()
			}
		}
	})
	selectionChanged := e.OnSelectionChange
	e.OnSelectionChange = func(selections []editor.Selection) {
		if selectionChanged != nil {
			selectionChanged(selections)
		}
		selectionRevision.Update(func(n uint64) uint64 { return n + 1 })
	}
	cx.Effect(func() {
		next := selectionRevision.Get()
		changed := next != lastSelection
		lastSelection = next
		b.version.Get()
		b.path.Get()
		// Read every invalidating input even when the editor is covered by Settings.
		w.active.Get()
		w.openDialog.Get()
		lifecycle := cx.Env().Lifecycle()
		session := w.goDebugSession()
		var prefs debuggerDataViewPreferences
		if session != nil {
			session.active.Get()
			session.stopped.Get()
			session.frame.Get()
			prefs = w.currentDebuggerDataViewPreferences()
		}
		clear()
		if lifecycle != core.LifecycleActive {
			return
		}
		if changed && prefs.ValueTooltipOnSelection && b.editorFocus.GetUntracked() && currentSession() != nil {
			if expr, ok := debugSelectionExpression(b.text, b.ref.Selections()); ok {
				requestValue(session, expr, true, 400*time.Millisecond)
			}
		}
	})
	cx.Effect(func() {
		b.viewChanged.Get()
		if (hint.GetUntracked() != nil || hasPendingExpr) && b.ref.ScrollOffset() != activeScroll {
			clear()
		}
	})
	hover, hoverEnd := e.OnHover, e.OnHoverEnd
	e.OnHover = func(event editor.HoverEvent) {
		if cx.Env().Lifecycle() != core.LifecycleActive {
			clear()
			if hover != nil {
				hover(event)
			}
			return
		}
		session := currentSession()
		if session == nil || !w.currentDebuggerDataViewPreferences().ValueTooltip || event.Modifiers.Control || event.Modifiers.Platform {
			clear()
			if hover != nil {
				hover(event)
			}
			return
		}
		if popupHovered && hint.GetUntracked() != nil {
			return
		}
		if value := hint.GetUntracked(); value != nil && (value.expanded || value.selection) {
			return
		}
		if expr, ok := debugExpressionAt(b.text, event.Position, b.ref.Selections()); ok {
			if value := hint.GetUntracked(); value != nil && value.expression == expr {
				cancelLeave()
				return
			}
			if hasPendingExpr && pendingExpr == expr {
				cancelLeave()
				return
			}
			delay := w.currentDebuggerDataViewPreferences().ValueTooltipDelay
			requestValue(session, expr, false, time.Duration(max(0, delay-150))*time.Millisecond)
		}
	}
	e.OnHoverEnd = func() {
		if hoverEnd != nil {
			hoverEnd()
		}
		if hint.GetUntracked() == nil {
			if hasPendingExpr {
				clear()
			}
			return
		}
		scheduleLeave()
	}
	bindPointer := func(text *core.View) {
		textRef = text.Ref
		move, down := text.OnMouseMove, text.OnMouseDown
		text.OnMouseMove = func(event core.MouseEvent) {
			if move != nil {
				move(event)
			}
			mod := event.Modifiers.Control || event.Modifiers.Platform
			value := hint.GetUntracked()
			if value == nil {
				if stopTimer != nil || cancel != nil {
					if mod || !hasPendingExpr || !pointInEditorRange(b, pendingExpr.span, event.PagePosition) {
						clear()
					}
				}
				return
			}
			if mod {
				clear()
				return
			}
			if !value.expanded && !value.selection {
				if pointInEditorRange(b, value.expression.span, event.PagePosition) {
					cancelLeave()
					return
				}
				if stopLeaveTimer == nil {
					scheduleLeave()
				}
			}
		}
		text.OnMouseDown = func(event core.MouseButtonEvent) {
			clear()
			if down != nil {
				down(event)
			}
		}
	}
	popup := core.Dynamic(func(cx *core.Scope) core.Node {
		value, session, tree := hint.Get(), currentSession(), w.project.Get()
		if value == nil || session == nil || tree == nil {
			return nil
		}
		width := core.Points(460)
		if textRef != nil {
			if bounds, attached := textRef.Bounds(); attached {
				width = min(width, max(0, bounds.Size.Width-8))
			}
		}
		style := row.Merge(core.Style{Gap: 4, Padding: core.Symmetric(4, 8), MaxWidth: core.Pt(width),
			CornerRadius: 6, BorderWidth: 1, Overflow: core.Hidden, AlignItems: core.AlignStart})
		var children []core.Node
		if value.expanded {
			style = core.Style{Width: core.Pt(width), Height: core.Pt(260), MaxHeight: core.Pct(50),
				CornerRadius: 6, BorderWidth: 1, Overflow: core.Hidden}
			children = []core.Node{w.debugValueTree(cx, tree, session, "debug.value.tree", locales.For(cx).DebuggerVariables,
				func() *dap.Variable { return &value.value }, nil, nil, "eval:"+value.value.Name)}
		} else {
			if value.value.VariablesReference > 0 {
				children = append(children, iconButton(cx, "debug.value.expand", locales.For(cx).DebugExpandValue, icons.ChevronRight, 16, func() {
					next := *value
					next.expanded = true
					hint.Set(&next)
					if stopTimer != nil {
						stopTimer()
					}
				}))
			}
			shown := []rune(strings.ReplaceAll(value.value.Value, "\n", " "))
			if len(shown) > 400 {
				shown = append(shown[:400], '…')
			}
			spans := []core.Span{{Content: value.expression.text + " = ", StyleFunc: ui.Colored(role(cx, "text"))}, {Content: string(shown)}}
			if value.value.Type != "" {
				spans = append(spans, core.Span{Content: "  {" + value.value.Type + "}", StyleFunc: ui.Colored(role(cx, "textMuted"))})
			}
			children = append(children, icons.View(icons.Variable, 16, nil), core.Text{TestID: "debug.value.summary", Selectable: core.SelectableOn,
				Spans: spans, Style: core.Style{FontSize: bodySize, FontWeight: 700, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}})
		}
		return core.Overlay{TestID: "debug.value.popup", Label: value.expression.text, Role: core.RoleRegion,
			AnchorBounds: func() core.Bounds {
				if boxes := b.ref.RangeBounds(value.expression.span); len(boxes) > 0 {
					return boxes[0].Page
				}
				return core.Bounds{}
			}, Placement: core.PlaceTop, Align: core.AlignStart, Offset: 4, Margin: 8, HoldToRoom: true, PointerEvents: core.PointerEventsAuto,
			OnCancel: clear, OnPressOutside: func(core.Point) { clear() },
			OnMouseEnter: func(core.MouseEvent) { popupHovered = true; cancelLeave() },
			OnMouseLeave: func(core.MouseEvent) {
				popupHovered = false
				if !value.expanded && !value.selection {
					scheduleLeave()
				}
			}, Style: style, StyleFunc: func() core.Style { return documentationSurface(cx) }, Children: children}
	})
	return popup, bindPointer
}
