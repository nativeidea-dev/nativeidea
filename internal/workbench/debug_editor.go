package workbench

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/go-dap"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type debugInlineValue struct {
	variable dap.Variable
	label    string
}

func (w *workbench) debugBreakpointLayer(cx *core.Scope, b *buffer, e *editor.Editor, numberEdge func() core.Points) core.Node {
	type breakpointMark struct {
		line    int
		kind    debugBreakpointKind
		id      string
		name    string
		enabled bool
		top     core.Points
	}
	linesOf := core.NewMemoFunc(cx, func() []string {
		b.version.Get()
		return strings.Split(b.text, "\n")
	}, nil)
	marks := func() []breakpointMark {
		tree := w.bufferProjectTree(b)
		if tree == nil {
			return nil
		}
		path := b.path.Get()
		lineBPs := w.breakpoints.Get()[tree.root.Path][path]
		extra := w.projectExtraBreakpoints(tree)
		byLine := make(map[int]breakpointMark, len(lineBPs))
		for _, line := range lineBPs {
			byLine[line] = breakpointMark{
				line:    line,
				kind:    breakpointKindLine,
				enabled: !extra.LineProps[breakpointConditionKey(path, line)].Disabled,
			}
		}
		for _, m := range extra.Methods {
			if m.Path == path && m.Line >= 0 {
				byLine[m.Line] = breakpointMark{
					line:    m.Line,
					kind:    breakpointKindMethod,
					id:      m.ID,
					name:    m.Name,
					enabled: m.Enabled,
				}
			}
		}
		for _, f := range extra.Fields {
			if f.Path == path && f.Line >= 0 {
				byLine[f.Line] = breakpointMark{
					line:    f.Line,
					kind:    breakpointKindField,
					id:      f.ID,
					name:    f.Name,
					enabled: f.Enabled,
				}
			}
		}
		if len(byLine) == 0 {
			return nil
		}
		b.viewChanged.Get()
		visible := b.ref.VisibleRange()
		source := linesOf.Get()
		var rows []breakpointMark
		for _, m := range byLine {
			if m.line < visible.Start.Line || m.line > visible.End.Line || m.line < 0 || m.line >= len(source) || !b.refLineVisible(m.line) {
				continue
			}
			boxes := editorLineBoxes(&b.ref, source, m.line)
			if len(boxes) > 0 {
				m.top = boxes[0].Frame.Origin.Y + b.ref.ScrollOffset().Y
				rows = append(rows, m)
			}
		}
		slices.SortFunc(rows, func(a, b breakpointMark) int { return a.line - b.line })
		return rows
	}
	resolveIcon := func(m breakpointMark) glyph {
		tree := w.bufferProjectTree(b)
		if tree == nil {
			return breakpointGutterIcon(m.kind, m.enabled, false, false, false, false)
		}
		muted := tree.debug.muted.Get()
		switch m.kind {
		case breakpointKindMethod:
			active, _, verified, known, _ := w.methodBreakpointStatus(tree, m.id)
			return breakpointGutterIcon(m.kind, m.enabled, muted, active, verified, known)
		case breakpointKindField:
			active, _, verified, known, _ := w.fieldWatchpointStatus(tree, m.id)
			return breakpointGutterIcon(m.kind, m.enabled, muted, active, verified, known)
		default:
			active, verified, known, _ := w.lineBreakpointStatus(tree, b.path.Get(), m.line)
			return breakpointGutterIcon(breakpointKindLine, m.enabled, muted, active, verified, known)
		}
	}
	return core.Each(marks, func(m breakpointMark) int { return m.line }, func(cx *core.Scope, mark func() breakpointMark, _ func() int) core.Node {
		return core.View{TestID: "debug.breakpoint.mark", PointerEvents: core.PointerEventsNone,
			LabelFunc: func() string {
				m := mark()
				return string(resolveIcon(m))
			},
			Style: center.Merge(core.Style{Position: core.Absolute, Height: core.Pt(e.LineHeight), Width: core.Pt(16)}),
			StyleFunc: func() core.Style {
				bg := w.resolvedEditorGutterBackground(cx, e.Language)
				if b.editorFocus.Get() && b.caret.Get().Line == mark().line {
					bg = role(cx, "currentLine")()
				}
				return core.Style{Left: core.Pt(numberEdge() + 6), Top: core.Pt(mark().top), Background: bg}
			}, Children: []core.Node{icons.ViewOf(func() glyph { return resolveIcon(mark()) }, 14, nil)}}
	})
}

func (w *workbench) debugInlineValues(cx *core.Scope, b *buffer, e *editor.Editor, text *core.Ref) core.Node {
	type inlineRow struct {
		line   int
		at     core.Point
		values []debugInlineValue
	}
	linesOf := core.NewMemoFunc(cx, func() []string {
		b.version.Get()
		return strings.Split(b.text, "\n")
	}, nil)
	rows := func() []inlineRow {
		s, line, ok := w.debugFrameFor(b)
		if !ok || !w.currentDebuggerDataViewPreferences().InlineValues || len(s.vars.Get()) == 0 {
			return nil
		}
		b.viewChanged.Get()
		frame, attached := text.Bounds()
		if !attached {
			return nil
		}
		values := make(map[string]dap.Variable)
		for _, value := range s.vars.Get() {
			if _, exists := values[value.Name]; !exists {
				values[value.Name] = value
			}
		}
		visible := b.ref.VisibleRange()
		source := linesOf.Get()
		var items []inlineRow
		for i := max(0, line-60, visible.Start.Line); i <= min(line, visible.End.Line, len(source)-1); i++ {
			if !b.refLineVisible(i) {
				continue
			}
			lineText := source[i]
			parts := debugValuesOnLine(lineText, values)
			if len(parts) == 0 {
				continue
			}
			boxes := b.ref.RangeBounds(editor.Range{Start: editor.Position{Line: i},
				End: editor.Position{Line: i, Column: core.UTF16Len(lineText)}})
			if len(boxes) != 0 {
				end := boxes[len(boxes)-1].Page
				items = append(items, inlineRow{i, core.Point{X: end.Origin.X + end.Size.Width - frame.Origin.X + 24,
					Y: end.Origin.Y - frame.Origin.Y}, parts})
			}
		}
		return items
	}
	type valueHint struct {
		anchor *core.Ref
		value  dap.Variable
	}
	hint := core.NewSignal(cx, (*valueHint)(nil))
	dismiss := func() { hint.Set(nil) }
	cx.Effect(func() {
		s, _, ok := w.debugFrameFor(b)
		if ok {
			w.currentDebuggerDataViewPreferences()
			s.stopped.Get()
			s.frame.Get()
			b.viewChanged.Get()
		}
		b.version.Get()
		w.openDialog.Get()
		dismiss()
	})
	return core.Group{
		core.Each(rows, func(item inlineRow) int { return item.line }, func(cx *core.Scope, item func() inlineRow, _ func() int) core.Node {
			return core.View{PointerEvents: core.PointerEventsBoxNone,
				Style:     row.Merge(core.Style{Position: core.Absolute, Right: core.Pt(0), Overflow: core.Hidden, Height: core.Pt(e.LineHeight)}),
				StyleFunc: func() core.Style { return core.Style{Left: core.Pt(item().at.X), Top: core.Pt(item().at.Y)} },
				Children: []core.Node{core.Each(func() []debugInlineValue { return item().values }, func(part debugInlineValue) string {
					return part.variable.Name
				}, func(cx *core.Scope, part func() debugInlineValue, index func() int) core.Node {
					anchor := new(core.Ref)
					return core.View{TestID: "debug.inline.inspect", Ref: anchor, Role: core.RoleButton, NoFocus: true,
						LabelFunc: func() string { return part().label },
						OnPress:   func(core.PressEvent) { hint.Set(&valueHint{anchor, part().variable}) },
						Children: []core.Node{core.Text{TestID: "debug.inline.value", ContentFunc: func() string {
							if index()+1 < len(item().values) {
								return part().label + ", "
							}
							return part().label
						}, MaxLines: 1, Style: core.Style{FontFamily: e.FontFamily, FontSize: bodySize, LineHeight: e.LineHeight},
							StyleFunc: func() core.Style { return core.Style{Color: role(cx, "debugInline")()} }}},
					}
				})},
			}
		}),
		core.Dynamic(func(cx *core.Scope) core.Node {
			request := hint.Get()
			if request == nil {
				return nil
			}
			tree, session := w.project.Get(), w.goDebugSession()
			if tree == nil || session == nil || session.stopped.Get() == nil {
				return nil
			}
			return core.Overlay{TestID: "debug.inline.popup", Anchor: request.anchor, Placement: core.PlaceBottom, Align: core.AlignStart,
				Offset: 4, Margin: 8, Role: core.RoleRegion, Label: request.value.Name,
				OnCancel: dismiss, OnPressOutside: func(core.Point) { dismiss() },
				Style: core.Style{Width: core.Pt(380), Height: core.Pt(144), MaxWidth: core.Pct(100), Padding: core.Symmetric(4, 0),
					BorderWidth: 1, CornerRadius: 8, Overflow: core.Hidden},
				StyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{Background: p.Colors["popup"], BorderColor: p.Colors["popupBorder"], Shadows: dialogShadows(p)}
				}, Children: []core.Node{w.debugValueTree(cx, tree, session, "debug.inline.tree", locales.For(cx).DebuggerVariables,
					func() *dap.Variable { return &request.value }, nil, nil)},
			}
		}),
	}
}

func debugValuesOnLine(line string, locals map[string]dap.Variable) []debugInlineValue {
	seen := make(map[string]bool)
	var values []debugInlineValue
	isIdentStart := func(r rune) bool { return unicode.IsLetter(r) || r == '_' }
	isIdentPart := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' }
	var quote rune
	escaped := false
	for i := 0; i < len(line) && len(values) < 4; {
		r, size := utf8.DecodeRuneInString(line[i:])
		if quote != 0 {
			if escaped {
				escaped = false
			} else if r == '\\' && quote != '`' {
				escaped = true
			} else if r == quote {
				quote = 0
			}
			i += size
			continue
		}
		if r == '#' || (r == '/' && i+1 < len(line) && line[i+1] == '/') {
			break
		}
		if r == '"' || r == '\'' || r == '`' {
			quote = r
			i += size
			continue
		}
		if isIdentStart(r) {
			start := i
			i += size
			for i < len(line) {
				nr, ns := utf8.DecodeRuneInString(line[i:])
				if !isIdentPart(nr) {
					break
				}
				i += ns
			}
			name := line[start:i]
			if value, ok := locals[name]; ok && !seen[name] {
				seen[name] = true
				display := []rune(strings.ReplaceAll(value.Value, "\n", " "))
				text := string(display)
				if len(display) > 40 {
					text = string(display[:40]) + "…"
				}
				values = append(values, debugInlineValue{variable: value, label: name + ": " + text})
			}
			continue
		}
		i += size
	}
	return values
}

func (w *workbench) debugCursorInlay(cx *core.Scope, b *buffer, e *editor.Editor, text *core.View) core.Node {
	tr := locales.For(cx)
	type cursorInlay struct {
		line int
		at   core.Point
	}
	hovered := core.NewSignal(cx, cursorInlay{line: -1})
	dismiss := func() { hovered.Set(cursorInlay{line: -1}) }
	cx.Effect(func() {
		w.currentDebuggerGeneralPreferences()
		if session := w.goDebugSession(); session != nil {
			session.stopped.Get()
			session.frame.Get()
		}
		b.viewChanged.Get()
		b.version.Get()
		w.openDialog.Get()
		dismiss()
	})
	lines := core.NewMemoFunc(cx, func() []string {
		b.version.Get()
		return strings.Split(b.text, "\n")
	}, nil)
	charWidth := editorDigitWidth(cx, e)
	ref, move, leave := text.Ref, text.OnMouseMove, text.OnMouseLeave
	text.OnMouseMove = func(event core.MouseEvent) {
		if move != nil {
			move(event)
		}
		s := w.goDebugSession()
		if s == nil || s.stopped.GetUntracked() == nil || s.client.GetUntracked() == nil ||
			event.PressedButton != core.MouseButtonNone || event.Position.X > 4*charWidth+6 ||
			w.active.GetUntracked() != b || w.openDialog.GetUntracked() != "" ||
			!w.currentDebuggerGeneralPreferences().RunToCursorInlay {
			if hovered.GetUntracked().line >= 0 {
				dismiss()
			}
			return
		}
		editorBox, attached := ref.Bounds()
		if !attached {
			if hovered.GetUntracked().line >= 0 {
				dismiss()
			}
			return
		}
		visible, source := b.ref.VisibleRange(), lines.Get()
		for line := max(0, visible.Start.Line); line <= min(visible.End.Line, len(source)-1); line++ {
			content := source[line]
			trimmed := strings.TrimSpace(content)
			if trimmed == "" || !b.refLineVisible(line) {
				continue
			}
			boxes := editorLineBoxes(&b.ref, source, line)
			if len(boxes) == 0 {
				continue
			}
			start, p := boxes[0].Page, event.PagePosition
			if p.Y < start.Origin.Y || p.Y >= start.Origin.Y+start.Size.Height {
				continue
			}
			left := start.Origin.X - editorBox.Origin.X
			if p.X < start.Origin.X || p.X > start.Origin.X+4*charWidth {
				break
			}
			indent := len(content) - len(strings.TrimLeft(content, " \t"))
			indentWidth := core.Points(indentColumns(content[:indent], editorIndentWidth(e))) * charWidth
			hovered.Set(cursorInlay{line: line, at: core.Point{X: max(0, left+indentWidth-20),
				Y: start.Origin.Y - editorBox.Origin.Y + (e.LineHeight-20)/2}})
			return
		}
		dismiss()
	}
	text.OnMouseLeave = func(event core.MouseEvent) {
		if leave != nil {
			leave(event)
		}
		dismiss()
	}
	return core.Show{When: func() bool {
		return hovered.Get().line >= 0 && w.currentDebuggerGeneralPreferences().RunToCursorInlay
	}, Then: func(cx *core.Scope) core.Node {
		atExecution := func() bool {
			_, line, ok := w.debugFrameFor(b)
			return ok && line == hovered.Get().line
		}
		label := func() string {
			if atExecution() {
				return tr.Resume()
			}
			return tr.DebugRunToCursor()
		}
		action := iconButton(cx, "debug.cursor.inlay", label, icons.RunToCursor, 20, func() {
			line, resume := hovered.Get().line, atExecution()
			dismiss()
			if resume {
				w.runAction(debugContinueID)
			} else if line >= 0 {
				w.runDebugToLine(b.path.Get(), line, false)
			}
		})
		action.NoFocus = true
		action.Style = action.Style.Merge(core.Style{Position: core.Absolute, ZIndex: 3})
		action.StyleFunc = func() core.Style {
			at := hovered.Get().at
			style := hoverStyle(cx)
			style.Left, style.Top, style.Background = core.Pt(at.X), core.Pt(at.Y), role(cx, "popup")()
			return style
		}
		action.Children = []core.Node{icons.ViewOf(func() glyph {
			if atExecution() {
				return icons.Resume
			}
			return icons.RunToCursor
		}, 14, nil)}
		return action
	}}
}
