package workbench

import (
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func editorNumberEdge(cx *core.Scope, b *buffer, e *editor.Editor) func() core.Points {
	font := core.Font{Family: e.FontFamily, Size: max(1, e.FontSize-1)}
	digitWidth := core.Points(cx.MeasureText("0000000000", font).Width / 10)
	return core.NewMemo(cx, func() core.Points {
		if e.NoLineNumbers {
			return 0
		}
		b.version.Get()
		digits := len(strconv.Itoa(strings.Count(b.text, "\n") + 1))
		return max(20, core.Points(digits)*digitWidth+4)
	}).Get
}

func (w *workbench) resolvedEditorCanvasBackground(cx *core.Scope, language string) core.Color {
	p := cx.Palette()
	bg := p.Colors["editorSurface"]
	if bg == 0 {
		bg = p.Surface
	}
	if scheme, ok := w.customEditorColorSchemes.Get()[w.editorColorSchemeID.Get()]; ok {
		if surface, exists := scheme.Colors["editorSurface"]; exists && surface != 0 {
			bg = surface
		}
		if attribute, found := editorSchemeAttributeFor(normalizeImportedEditorScheme(scheme), "editorText", language); found && attribute.HasBackground {
			bg = attribute.Background
		}
	}
	return bg
}

func (w *workbench) resolvedEditorGutterBackground(cx *core.Scope, language string) core.Color {
	if scheme, ok := w.customEditorColorSchemes.Get()[w.editorColorSchemeID.Get()]; ok {
		if bg, exists := scheme.Colors["editorGutterBackground"]; exists && bg != 0 {
			return bg
		}
	}
	return w.resolvedEditorCanvasBackground(cx, language)
}

func editorGutterDivider(cx *core.Scope) core.Node {
	return core.View{
		TestID:        "editor-gutter-divider",
		PointerEvents: core.PointerEventsNone,
		Style: core.Style{
			Position: core.Absolute,
			Top:      core.Pt(0),
			Bottom:   core.Pt(0),
			Right:    core.Pt(0),
			Width:    core.Pt(1),
		},
		StyleFunc: func() core.Style {
			return core.Style{Background: role(cx, "editorGutterBorder")()}
		},
	}
}

func (w *workbench) documentEditorStyles(cx *core.Scope, b *buffer, size, numberEdge core.Points) editor.Styles {
	p := cx.Palette()
	c := p.Colors
	selection := c["inactiveEditorSelection"]
	activeLine := core.Transparent
	if b.editorFocus.Get() {
		selection = c["editorSelection"]
		activeLine = c["currentLine"]
	}
	brace := c["matchingBracket"]
	if w.codeEditingPreferences.Get().HideBraceMatch {
		brace = core.Transparent
	}
	caretColor := p.Accent
	if col, ok := c["caret"]; ok {
		caretColor = col
	}
	charWidth := max(core.Points(6), size*0.62)
	var caretStyle core.Style
	switch w.pluginCaretShape() {
	case "block":
		caretStyle = core.Style{
			Background:  caretColor.Faded(0.42),
			Width:       core.Pt(charWidth),
			BorderWidth: 1,
			BorderColor: caretColor,
		}
	case "underline":
		caretStyle = core.Style{
			Background:  core.Transparent,
			Width:       core.Pt(charWidth),
			Borders:     core.Edges{Bottom: 2},
			BorderColor: caretColor,
		}
	case "beam":
		caretStyle = core.Style{Background: caretColor, Width: core.Pt(2)}
	}
	font := w.currentEditorFont.Get()
	gutterBg := w.resolvedEditorGutterBackground(cx, editorLanguage(b.fileType))
	return editor.Styles{
		Gutter: core.Style{Color: c["gutter"], Background: gutterBg},
		FoldMarker: w.foldMarkerStyle(cx).Merge(core.Style{
			Position: core.Absolute, Right: core.Pt(4), Top: core.Pt(0), Width: core.Pt(16),
		}),
		LineNumber: core.Style{
			Position: core.Absolute, Top: core.Pt(0), Left: core.Pt(0), Width: core.Pt(numberEdge),
			FontSize: max(1, size-1), Color: c["gutter"],
		},
		ActiveLineNumber:   core.Style{Color: c["currentLineNumber"]},
		ActiveLine:         core.Style{Background: activeLine},
		Content:            core.Style{Color: c["editorText"], FontWeight: core.FontWeight(font.MainWeight), FontFeatures: font.fontFeatures()},
		Selection:          core.Style{Background: selection, Color: c["editorSelectionText"]},
		Caret:              caretStyle,
		IndentGuide:        core.Style{Background: c["indentGuide"]},
		SearchMatch:        core.Style{Background: c["searchMatch"]},
		CurrentSearchMatch: core.Style{Background: c["currentSearchMatch"]},
		MatchingBracket:    core.Style{Background: brace, BorderColor: brace},
		DefinitionLink:     core.Style{Background: p.Accent},
		Inlay:              core.Style{Color: c["editorUsageHint"], FontSize: max(1, size-1)},
		DiagnosticError:    w.inspectionTextStyle(cx, "diagnosticError", editorLanguage(b.fileType)),
		DiagnosticWarning:  w.inspectionTextStyle(cx, "diagnosticWarning", editorLanguage(b.fileType)),
		DiagnosticInfo: core.Style{
			TextDecoration: core.TextDecorationUnderline, TextDecorationStyle: core.DecorationDotted,
			TextDecorationColor: p.TextMuted.Faded(.8), TextUnderlineOffset: core.Pt(diagnosticUnderlineOffset),
		},
		DiagnosticHint: core.Style{TextDecoration: core.TextDecorationNone},
	}
}

func editorSingleLineBoxes(ref *editor.Ref, text string, lineCount, line int) []editor.Bounds {
	start := editor.Position{Line: line}
	if line+1 < lineCount {
		return ref.RangeBounds(editor.Range{Start: start, End: editor.Position{Line: line + 1}})
	}
	lastLine := text
	if idx := strings.LastIndexByte(text, '\n'); idx >= 0 {
		lastLine = text[idx+1:]
	}
	if lastLine != "" {
		return ref.RangeBounds(editor.Range{Start: start, End: editor.Position{Line: line, Column: workspace.UTF16Len(lastLine)}})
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

func gutterCaretRow(cx *core.Scope, b *buffer, lineHeight core.Points) core.Node {
	lineCount := core.NewMemo(cx, func() int {
		b.version.Get()
		return strings.Count(b.text, "\n") + 1
	})
	caretLine := core.NewMemo(cx, func() int { return b.caret.Get().Line })
	visibleCaretLine := core.NewMemo(cx, func() int {
		if !b.editorFocus.Get() {
			return -1
		}
		line := caretLine.Get()
		count := lineCount.Get()
		if line < 0 || line >= count {
			return -1
		}
		b.viewChanged.Get()
		r := b.ref.VisibleRange()
		if line < r.Start.Line || line > r.End.Line {
			return -1
		}
		return line
	})
	return core.View{PointerEvents: core.PointerEventsNone,
		Style: core.Style{Position: core.Absolute, Left: core.Pt(0), Right: core.Pt(1), Height: core.Pt(lineHeight)},
		StyleFunc: func() core.Style {
			line := visibleCaretLine.Get()
			if line < 0 {
				return core.Style{Display: core.DisplayNone}
			}
			boxes := editorSingleLineBoxes(&b.ref, b.text, lineCount.Get(), line)
			if len(boxes) == 0 {
				return core.Style{Display: core.DisplayNone}
			}
			return core.Style{Top: core.Pt(boxes[0].Frame.Origin.Y + b.ref.ScrollOffset().Y),
				Background: role(cx, "currentLine")()}
		}}
}

func editorViewport(cx *core.Scope, scroll *core.Scroll, content *core.View, b *buffer) (*core.Signal[core.Size], *core.Signal[core.Points]) {
	viewport := core.NewSignal(cx, core.Size{})
	gutter := core.NewSignal(cx, core.Points(0))
	onLayout := scroll.OnLayout
	scroll.OnLayout = func(bounds core.Bounds) {
		if onLayout != nil {
			onLayout(bounds)
		}
		if bounds.Size.Width <= 0 || bounds.Size.Height <= 0 {
			return
		}
		prev := viewport.GetUntracked()
		cx.Batch(func() {
			viewport.Set(bounds.Size)
			restored := applyInitialEditorView(b)
			if b != nil && (bounds.Size != prev || restored) {
				b.viewChanged.Update(func(n uint64) uint64 { return n + 1 })
			}
		})
	}
	style := content.StyleFunc
	content.StyleFunc = func() core.Style {
		return style().Merge(core.Style{MinHeight: core.Pt(viewport.Get().Height)})
	}
	return viewport, gutter
}

// applyInitialEditorView restores saved folds, selections and scroll offset
// after the editor's scroll viewport has been laid out so clamping, reveal and
// viewport-dependent overlays (such as sticky lines) see the real viewport size.
func applyInitialEditorView(b *buffer) bool {
	if b == nil || b.initialView == nil {
		return false
	}
	state := b.initialView
	b.initialView = nil
	if len(state.Folds) != 0 {
		b.ref.SetFolds(state.Folds)
	}
	if len(state.Selections) > 0 {
		b.ref.SetSelections(state.Selections)
	}
	b.ref.SetScrollOffset(state.Scroll)
	b.lastScroll = b.ref.ScrollOffset()
	return true
}

func (w *workbench) editorHorizontalScrollbar(cx *core.Scope, ref *core.Ref, viewport *core.Signal[core.Size], gutter *core.Signal[core.Points]) core.Node {
	overflow := core.NewSignal(cx, false)
	target := func() *core.Ref { return ref }
	cx.WatchScroll(target, func(e core.ScrollEvent) {
		// Layout can round the text width and its viewport differently.
		overflow.Set(e.ContentSize.Width > e.Size.Width+1)
	})
	return core.Show{When: func() bool { return overflow.Get() && viewport.Get().Width > gutter.Get() },
		Then: func(cx *core.Scope) core.Node {
			return base.Scrollbar{TestID: "editor-horizontal-bar", Scroll: target, Horizontal: true,
				Mode:  func() base.ScrollbarMode { return base.ScrollbarAlways },
				Style: core.Style{Position: core.Absolute, Right: core.Pt(2), Bottom: core.Pt(1), Height: core.Pt(8), Padding: core.Symmetric(2, 0)},
				StyleFunc: func() core.Style {
					return core.Style{Left: core.Pt(gutter.Get() + 1)}
				},
				ThumbStyle: core.Style{CornerRadius: 2},
				ThumbStyleFunc: func() core.Style {
					p := cx.Palette()
					ink := p.Scrollbar
					if w.contrastScrollbars.Get() {
						ink = p.Text.Faded(.55)
					}
					return core.Style{Background: ink, Hover: &core.Style{Background: p.Text.Faded(.45)}}
				}}
		}}
}

func (w *workbench) editorInspection(cx *core.Scope, b *buffer, diagnostics func() []editor.Diagnostic) core.Node {
	tr := locales.For(cx)
	counts := core.NewMemo(cx, func() [4]int {
		var counts [4]int
		for _, d := range diagnostics() {
			counts[min(d.Severity, editor.SeverityHint)]++
		}
		return counts
	})
	hasProblems := func() bool { return counts.Get() != [4]int{} }
	label := func() string {
		c := counts.Get()
		if c == [4]int{} {
			return tr.NoProblems()
		}
		return tr.EditorInspectionProblems(strconv.Itoa(c[0] + c[1] + c[2] + c[3]))
	}
	focus := func() { w.activateTab(b, false) }
	summary := base.Button{TestID: "editor-inspection", LabelFunc: label,
		Style: row.Merge(core.Style{Height: core.Pt(22), MinWidth: core.Pt(22), JustifyContent: core.JustifyCenter,
			Gap: 6, Padding: core.Symmetric(0, 4), CornerRadius: 3}),
		StyleFunc: func() core.Style { return hoverStyle(cx) },
		OnPress:   func(core.PressEvent) { focus(); w.runAction(problemsToolID) },
		Tooltip:   core.Text{ContentFunc: label},
		Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			c := counts.Get()
			if c == [4]int{} {
				return icons.View(icons.Check, 14, role(cx, "icon"))
			}
			var nodes []core.Node
			for i, indicator := range []struct {
				icon icons.Name
				role string
			}{{icons.Error, "danger"}, {icons.Warning, "warning"}, {icons.Info, "textMuted"}, {icons.Info, "success"}} {
				if c[i] == 0 {
					continue
				}
				nodes = append(nodes, core.View{Style: row.Merge(core.Style{Gap: 2}), Children: []core.Node{
					icons.View(indicator.icon, 14, role(cx, indicator.role)),
					core.Text{Content: strconv.Itoa(c[i]), Style: core.Style{FontSize: labelSize}},
				}})
			}
			return core.Group(nodes)
		})}}
	return core.View{Style: row.Merge(core.Style{Position: core.Absolute, Top: core.Pt(4), Right: core.Pt(16), Padding: core.All(1), BorderWidth: 1, CornerRadius: 4}),
		StyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{Background: p.Colors["raised"], BorderColor: p.Colors["line"]}
		},
		Children: []core.Node{summary, core.Show{When: hasProblems, Then: func(cx *core.Scope) core.Node {
			prev := iconButton(cx, previousProblemID, tr.SettingsPreviousProblem, icons.ChevronUp, 22, func() { focus(); w.stepProblem(true) })
			next := iconButton(cx, nextProblemID, tr.SettingsNextProblem, icons.ChevronDown, 22, func() { focus(); w.stepProblem(false) })
			return core.View{Style: row.Merge(core.Style{Padding: core.Edges{Left: 4}}), Children: []core.Node{prev, next}}
		}}}}
}
