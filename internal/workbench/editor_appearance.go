package workbench

import (
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func (w *workbench) bindEditorAppearance(cx *core.Scope, b *buffer, e *editor.Editor) func(*core.View) {
	prefs := func() editorAppearancePreferences { return w.effectiveEditorAppearance(b) }
	visible := core.NewSignal(cx, true)
	cx.Effect(func() {
		p := prefs()
		b.caret.Get()
		b.version.Get()
		visible.Set(true)
		if !b.editorFocus.Get() || w.active.Get() != b || !cx.Env().WindowFocused() ||
			cx.Env().Lifecycle() != core.LifecycleActive || b.composing.Get() ||
			p.NoCaretBlink || cx.Env().ReduceMotion() {
			return
		}
		period := time.Duration(min(2000, max(100, p.CaretPeriod))) * time.Millisecond
		var stop func() bool
		var blink func()
		blink = func() {
			visible.Update(func(on bool) bool { return !on })
			stop = cx.AfterFunc(period, blink)
		}
		stop = cx.AfterFunc(period, blink)
		cx.Cleanup(func() { stop() })
	})
	charWidth := editorDigitWidth(cx, e)
	base := e.StylesFunc
	// Keep caret blink opacity OUT of e.StylesFunc so blinking never invalidates
	// base/editor's stylesMemo (which would restyle every visible line, gutter
	// row, fold marker, and inlay twice per second). Instead, wrap only the
	// editor's caret layer in applyCaretBlink below.
	e.StylesFunc = func() editor.Styles {
		style := base()
		p := prefs()
		colors := cx.Palette().Colors
		caret := core.Style{Background: colors["caret"], Width: core.Pt(1), Opacity: core.Alpha(1)}
		if p.BlockCaret {
			caret.Width = core.Pt(max(1, charWidth))
			caret.Background = caret.Background.Faded(.55)
		}
		if !cx.Env().ReduceMotion() {
			if p.SmoothMovement {
				caret.Transition = core.Transition{Duration: 110 * time.Millisecond, Easing: core.Curve{X1: .16, Y1: 1, X2: .3, Y2: 1}, Properties: core.TransitionLayout}
				if p.Gliding {
					caret.Transition.Duration = 180 * time.Millisecond
					caret.Transition.Easing = core.Curve{X1: .45, X2: .25, Y2: 1}
				}
			}
			if p.SmoothBlink && !p.NoCaretBlink {
				caret.CornerRadius = 1
				if p.BlockCaret {
					caret.CornerRadius = 2
				}
			}
		}
		style.Caret = caret
		style.Ruler = core.Style{Background: colors["line"]}
		if p.NoRulers {
			style.Ruler.Background = core.Transparent
		}
		if p.NoGuides || p.RainbowGuides {
			style.IndentGuide.Background = core.Transparent
		}
		if p.NoNumbers || p.NumberMode != absoluteLineNumbers {
			style.LineNumber.Color, style.ActiveLineNumber.Color = core.Transparent, core.Transparent
		}
		if p.NoNumbers {
			style.LineNumber.Width = core.Pt(0)
		}
		return style
	}
	return func(text *core.View) {
		// NSGo base/editor textArea children end with:
		// [..., linkLayer, caretLayer, inlineView, placeholder (core.Show), handles]
		if text == nil || len(text.Children) < 4 {
			return
		}
		if _, isPlaceholder := text.Children[len(text.Children)-2].(core.Show); !isPlaceholder {
			return
		}
		caretIdx := len(text.Children) - 4
		caretLayer := text.Children[caretIdx]
		text.Children[caretIdx] = core.View{
			TestID:        "editor-caret-blink-layer",
			PointerEvents: core.PointerEventsNone,
			Style: core.Style{
				Position: core.Absolute,
				Left:     core.Pt(0),
				Top:      core.Pt(0),
				Right:    core.Pt(0),
				Bottom:   core.Pt(0),
			},
			StyleFunc: func() core.Style {
				st := core.Style{Opacity: core.Alpha(1)}
				if !visible.Get() {
					st.Opacity = core.Alpha(0)
				}
				if p := prefs(); p.SmoothBlink && !p.NoCaretBlink && !cx.Env().ReduceMotion() {
					st.Transition = core.Transition{
						Duration:   time.Duration(max(50, p.CaretPeriod/2)) * time.Millisecond,
						Easing:     core.Curve{X1: .7, X2: .3, Y2: 1},
						Properties: core.TransitionOpacity,
					}
				}
				return st
			},
			Children: []core.Node{caretLayer},
		}
	}
}

func (w *workbench) editorMethodSeparators(cx *core.Scope, b *buffer) func() []editor.Decoration {
	page := core.NewMemo(cx, func() [2]int {
		b.viewChanged.Get()
		r := b.ref.VisibleRange()
		pageStart := (r.Start.Line / syntaxViewportPageLines) * syntaxViewportPageLines
		pageEnd := ((r.End.Line / syntaxViewportPageLines) + 1) * syntaxViewportPageLines
		return [2]int{max(0, pageStart-syntaxViewportOverscan), pageEnd + syntaxViewportOverscan}
	})
	return func() []editor.Decoration {
		return w.methodSeparatorDecorationsInRange(cx, b, page.Get)
	}
}

func (w *workbench) methodSeparatorDecorationsInRange(cx *core.Scope, b *buffer, window func() [2]int) []editor.Decoration {
	if !w.editorAppearancePreferences.Get().MethodSeparators {
		return nil
	}
	outline := b.outline.Get()
	if outline == nil || outline.path != b.path.Get() {
		return nil
	}
	firstLine, lastLine := 0, int(^uint(0)>>1)
	if len(outline.symbols) > 200 {
		rng := window()
		firstLine, lastLine = rng[0], rng[1]
	}
	var decorations []editor.Decoration
	var add func([]workspace.Symbol)
	add = func(symbols []workspace.Symbol) {
		startIdx := 0
		if len(symbols) > 32 && firstLine > 0 {
			lo, hi := 0, len(symbols)
			for lo < hi {
				mid := lo + (hi-lo)/2
				if symbols[mid].Start.Line < firstLine {
					lo = mid + 1
				} else {
					hi = mid
				}
			}
			i := lo
			for i > 0 && symbols[i-1].End.Line >= firstLine {
				i--
			}
			if i == 0 || symbols[i-1].Start.Line <= symbols[min(i, len(symbols)-1)].Start.Line {
				startIdx = i
			}
		}
		for idx := startIdx; idx < len(symbols); idx++ {
			symbol := symbols[idx]
			if startIdx > 0 && symbol.Start.Line > lastLine {
				break
			}
			if symbol.Start.Line > 0 && symbol.Start.Line >= firstLine && symbol.Start.Line <= lastLine &&
				(symbol.Kind == workspace.SymbolFunction || symbol.Kind == workspace.SymbolMethod) {
				at := editor.Position{Line: symbol.Start.Line}
				decorations = append(decorations, editor.Decoration{
					Range:     editor.Range{Start: at, End: at},
					LineStyle: core.Style{Borders: core.Edges{Top: 1}, BorderColor: core.ThemeColor("line")},
				})
			}
			if len(symbol.Children) > 0 && symbol.End.Line >= firstLine && symbol.Start.Line <= lastLine {
				add(symbol.Children)
			}
		}
	}
	add(outline.symbols)
	return decorations
}

// Use the document positions reported by NSGo so these layers share the
// editor's scrolling, UTF-16 mapping and wrapped and folded line geometry.
func (w *workbench) editorAppearanceLayers(cx *core.Scope, b *buffer) editorAppearanceLayers {
	prefs := func() editorAppearancePreferences { return w.effectiveEditorAppearance(b) }
	lines := core.NewMemoFunc(cx, func() []string {
		p := prefs()
		if !p.Whitespaces && (p.NoGuides || !p.RainbowGuides) && (p.NoNumbers || p.NumberMode == absoluteLineNumbers) {
			return nil
		}
		b.version.Get()
		return strings.Split(b.text, "\n")
	}, nil)
	laidOut := core.NewSignal(cx, false)
	visibleLines := core.NewMemo(cx, func() [2]int {
		b.viewChanged.Get()
		r := b.ref.VisibleRange()
		return [2]int{r.Start.Line, r.End.Line}
	})
	rows := core.NewMemoFunc(cx, func() []appearanceRow {
		source := lines.Get()
		if len(source) == 0 || !laidOut.Get() {
			return nil
		}
		from := visibleLines.Get()
		folds := b.ref.Folds()
		var rows []appearanceRow
		for line := max(0, from[0]); line <= from[1] && line < len(source); line++ {
			hidden := false
			for _, fold := range folds {
				if line > fold.StartLine && line <= fold.EndLine {
					hidden = true
					break
				}
			}
			if !hidden {
				rows = append(rows, appearanceRow{line: line, text: source[line], boxes: editorLineBoxes(&b.ref, source, line)})
			}
		}
		return rows
	}, nil)
	return editorAppearanceLayers{rows: rows.Get, ready: func() {
		if !laidOut.GetUntracked() {
			laidOut.Set(true)
			b.viewChanged.Update(func(n uint64) uint64 { return n + 1 })
		}
	}}
}

type appearanceRow struct {
	line  int
	text  string
	boxes []editor.Bounds
}

type editorAppearanceLayers struct {
	rows  func() []appearanceRow
	ready func()
}

func editorLineBoxes(ref *editor.Ref, lines []string, line int) []editor.Bounds {
	start := editor.Position{Line: line}
	if line+1 < len(lines) {
		return ref.RangeBounds(editor.Range{Start: start, End: editor.Position{Line: line + 1}})
	}
	if lines[line] != "" {
		return ref.RangeBounds(editor.Range{Start: start, End: editor.Position{Line: line, Column: workspace.UTF16Len(lines[line])}})
	}
	if line == 0 {
		if box, ok := ref.CaretBounds(); ok {
			return []editor.Bounds{box}
		}
		return nil
	}
	previous := ref.RangeBounds(editor.Range{Start: editor.Position{Line: line - 1}, End: start})
	if len(previous) == 0 {
		return nil
	}
	box := previous[len(previous)-1]
	box.Frame.Origin.Y += box.Frame.Size.Height
	box.Page.Origin.Y += box.Page.Size.Height
	return []editor.Bounds{box}
}

func editorDigitWidth(cx *core.Scope, e *editor.Editor) core.Points {
	return core.Points(max(1, cx.MeasureText("0000000000", core.Font{Family: e.FontFamily, Size: e.FontSize}).Width/10))
}

func (w *workbench) editorLineNumbers(cx *core.Scope, b *buffer, e *editor.Editor, layer editorAppearanceLayers, numberEdge func() core.Points) core.Node {
	return core.Each(func() []appearanceRow {
		p := w.effectiveEditorAppearance(b)
		if p.NoNumbers || p.NumberMode == absoluteLineNumbers {
			return nil
		}
		return layer.rows()
	}, func(row appearanceRow) int { return row.line }, func(cx *core.Scope, row func() appearanceRow, _ func() int) core.Node {
		atCaret := func() bool { return b.caret.Get().Line == row().line }
		return core.Text{TestID: "editor-relative-number",
			Style: core.Style{Position: core.Absolute, Left: core.Pt(0),
				FontSize: max(1, e.FontSize-1), TextAlign: core.TextAlignEnd, LineHeight: e.LineHeight},
			StyleFunc: func() core.Style {
				b.viewChanged.Get()
				boxes := row().boxes
				if len(boxes) == 0 {
					return core.Style{Display: core.DisplayNone}
				}
				ink := role(cx, "gutter")()
				if atCaret() {
					ink = role(cx, "currentLineNumber")()
				}
				return core.Style{Top: core.Pt(boxes[0].Frame.Origin.Y + b.ref.ScrollOffset().Y),
					Width: core.Pt(numberEdge()), Height: core.Pt(e.LineHeight), Color: ink}
			},
			ContentFunc: func() string {
				line := row().line
				if atCaret() && w.editorAppearancePreferences.Get().NumberMode == hybridLineNumbers {
					return strconv.Itoa(line + 1)
				}
				delta := line - b.caret.Get().Line
				return strconv.Itoa(max(delta, -delta))
			}, OnPress: func(core.PressEvent) {
				if e.OnLineNumberPress != nil {
					e.OnLineNumberPress(row().line)
				}
			},
		}
	})
}

type editorAppearanceMark struct {
	x, y, height core.Points
	ink          core.Color
	glyph        string
}

var rainbowIndentColors = [...]core.Color{
	core.RGB(0xe5c07b), core.RGB(0xc678dd), core.RGB(0x56b6c2), core.RGB(0x98c379), core.RGB(0xe06c75),
}

func (w *workbench) editorTextAppearance(cx *core.Scope, b *buffer, e *editor.Editor, layer editorAppearanceLayers, text *core.Ref) core.Node {
	charWidth := editorDigitWidth(cx, e)
	marks := core.NewMemoFunc(cx, func() []editorAppearanceMark {
		p := w.effectiveEditorAppearance(b)
		if !p.Whitespaces && (p.NoGuides || !p.RainbowGuides) {
			return nil
		}
		rows := layer.rows()
		frame, attached := text.Bounds()
		if !attached {
			return nil
		}
		var marks []editorAppearanceMark
		for _, row := range rows {
			if len(row.boxes) == 0 {
				continue
			}
			inset := row.boxes[0].Page.Origin.X - frame.Origin.X
			if p.RainbowGuides && !p.NoGuides {
				tab := editorIndentWidth(e)
				columns := indentColumns(row.text, tab)
				for _, box := range row.boxes {
					for level := range columns / tab {
						marks = append(marks, editorAppearanceMark{x: inset + core.Points(level*tab)*charWidth,
							y: box.Page.Origin.Y - frame.Origin.Y, height: e.LineHeight,
							ink: rainbowIndentColors[level%len(rainbowIndentColors)].Faded(.48)})
					}
				}
			}
			if p.Whitespaces {
				marks = appendWhitespaceMarks(marks, &b.ref, row, p, frame.Origin, role(cx, "textMuted")().Faded(.7))
			}
		}
		return marks
	}, nil)
	return core.Each(func() []int {
		indexes := make([]int, len(marks.Get()))
		for i := range indexes {
			indexes[i] = i
		}
		return indexes
	}, func(i int) int { return i }, func(cx *core.Scope, index func() int, _ func() int) core.Node {
		mark := func() editorAppearanceMark {
			all := marks.Get()
			if i := index(); i < len(all) {
				return all[i]
			}
			return editorAppearanceMark{}
		}
		return core.View{TestID: "editor-appearance-mark", PointerEvents: core.PointerEventsNone,
			StyleFunc: func() core.Style {
				m := mark()
				style := core.Style{Position: core.Absolute, Left: core.Pt(m.x), Top: core.Pt(m.y),
					Width: core.Pt(charWidth), Height: core.Pt(m.height), AlignItems: core.AlignCenter}
				if m.glyph == "" {
					style.Width, style.Background = core.Pt(1), m.ink
				}
				return style
			}, Children: []core.Node{core.Text{ContentFunc: func() string { return mark().glyph },
				Style: core.Style{LineHeight: e.LineHeight}, StyleFunc: func() core.Style { return core.Style{Color: mark().ink} }}},
		}
	})
}

func appendWhitespaceMarks(marks []editorAppearanceMark, ref *editor.Ref, row appearanceRow, p editorAppearancePreferences, origin core.Point, color core.Color) []editorAppearanceMark {
	line := row.text
	leading := len(line) - len(strings.TrimLeftFunc(line, unicode.IsSpace))
	trailing := len(strings.TrimRightFunc(line, unicode.IsSpace))
	column := 0
	for offset, c := range line {
		next := column + utf16.RuneLen(c)
		if c == ' ' || c == '\t' {
			show := !p.NoInner
			switch {
			case leading == len(line):
				show = !p.NoLeading || !p.NoTrailing
			case offset < leading:
				show = !p.NoLeading
			case offset >= trailing:
				show = !p.NoTrailing
			}
			if show {
				for _, box := range ref.RangeBounds(editor.Range{Start: editor.Position{Line: row.line, Column: column},
					End: editor.Position{Line: row.line, Column: next}}) {
					glyph := "·"
					if c == '\t' {
						glyph = "→"
					}
					marks = append(marks, editorAppearanceMark{x: box.Page.Origin.X - origin.X,
						y: box.Page.Origin.Y - origin.Y, height: box.Frame.Size.Height, ink: color, glyph: glyph})
				}
			}
		}
		column = next
	}
	return marks
}

func editorIndentWidth(e *editor.Editor) int {
	if e.TabSize > 0 {
		return e.TabSize
	}
	switch strings.ToLower(e.Language) {
	case "typescript", "tsx", "javascript", "jsx", "json", "yaml", "html", "css", "markdown", "bash", "shell", "ruby":
		return 2
	default:
		return 4
	}
}

func indentColumns(line string, tab int) int {
	columns := 0
	for _, c := range line {
		switch c {
		case ' ':
			columns++
		case '\t':
			columns += tab - columns%tab
		default:
			return columns
		}
	}
	return columns
}
