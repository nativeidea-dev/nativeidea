package workbench

import (
	"cmp"
	"slices"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

const (
	// Match IntelliJ IDEA EffectPainter2D.WAVE_UNDERSCORE (0.7pt THIN_STROKE).
	// NSGo's DecorationZigzag centers a 45° wave of half-amplitude max(t, 1.0)
	// with miter joins around baseline + offset + t/2, so an offset of 3.0pt
	// puts the top miter peaks at ~1.86pt below the baseline (zero collision
	// with baseline glyphs) and bottom peaks at ~4.85pt (within a 22pt row).
	diagnosticWavyThickness   core.Points = 0.7
	diagnosticUnderlineOffset core.Points = 3.0
)

func (w *workbench) inspectionTextStyle(cx *core.Scope, role, language string) core.Style {
	colors := cx.Palette().Colors
	style := core.Style{
		TextDecoration:          core.TextDecorationUnderline,
		TextDecorationStyle:     core.DecorationZigzag,
		TextDecorationColor:     colors[role],
		TextDecorationThickness: core.Pt(diagnosticWavyThickness),
		TextUnderlineOffset:     core.Pt(diagnosticUnderlineOffset),
	}
	if role == "diagnosticWarning" {
		style.Background = colors["diagnosticWarningBackground"]
		if colors[role] == core.Transparent {
			style.TextDecoration = core.TextDecorationNone
		}
	}
	if scheme, ok := w.customEditorColorSchemes.Get()[w.editorColorSchemeID.Get()]; ok {
		if attribute, found := editorSchemeAttributeFor(scheme, role, language); found {
			// Diagnostic attributes in the reference use effects and font styles.
			attribute.HasForeground, attribute.HasBackground = false, false
			style = style.Merge(attribute.style())
			if attribute.HasEffectColor {
				style.TextDecorationColor = attribute.EffectColor
				if !attribute.HasEffectType {
					style.TextDecoration = core.TextDecorationUnderline
				}
			}
		}
	}
	return style
}

func (w *workbench) inspectionTypoDecorations(cx *core.Scope, b *buffer) []editor.Decoration {
	tree := w.bufferProjectTree(b)
	overrides := w.inspectionOverridesFor(tree)
	var typos []editor.Range
	var diagnostics []editor.Diagnostic
	addProducer := func(producer string, items []editor.Diagnostic) {
		diagnostics = append(diagnostics, items...)
		for _, item := range items {
			if inspectionRuleLevelForDiagnostic(overrides, producer, item) == inspectionTypo {
				typos = append(typos, item.Range)
			}
		}
	}
	if tree != nil {
		if report := tree.problems.reports.Get()[b.path.Get()]; len(report.items) > 0 && report.text == b.text {
			addProducer("gopls", w.filteredInspectionsFor(tree, "gopls", report.items))
		}
		for _, g := range w.lspEditorProblemsGrouped(tree, b.path.Get()) {
			addProducer(g.producer, g.items)
		}
	}
	for _, g := range w.pluginDiagnosticsGroupedFor(tree, b.path.Get()) {
		addProducer(g.producer, g.items)
	}
	addProducer("syntax", w.graphqlDiagnostics(b))
	addProducer("spelling", w.spellingDiagnostics(b))
	mergeTypo := inspectionRuleLevel(overrides, inspectionProducerID("merge-conflict-markers"), "") == inspectionTypo
	if len(typos) == 0 && !mergeTypo {
		return nil
	}
	b.version.Get()
	conflicts := w.filteredInspectionsFor(tree, "merge-conflict-markers", gitMarkerDiagnostics(cx, b.text))
	diagnostics = append(diagnostics, conflicts...)
	if mergeTypo {
		for _, item := range conflicts {
			typos = append(typos, item.Range)
		}
	}
	return typoRangeDecorationsWithIndex(b.textIndex(), typos, diagnostics, w.inspectionTextStyle(cx, "diagnosticTypo", editorLanguage(b.fileType)))
}

// Typo marks leave the overlapping parts of errors, warnings and tagged text
// to the editor's diagnostic styles. Decorations otherwise overlay those styles.
func typoRangeDecorations(text string, typos []editor.Range, diagnostics []editor.Diagnostic, style core.Style) []editor.Decoration {
	if len(typos) == 0 {
		return nil
	}
	return typoRangeDecorationsWithIndex(workspace.IndexText(text), typos, diagnostics, style)
}

func typoRangeDecorationsWithIndex(index workspace.TextIndex, typos []editor.Range, diagnostics []editor.Diagnostic, style core.Style) []editor.Decoration {
	if len(typos) == 0 {
		return nil
	}
	var blocked []workspace.ByteRange
	for _, item := range diagnostics {
		if item.Severity <= editor.SeverityWarning || item.Has(editor.TagUnnecessary) || item.Has(editor.TagDeprecated) {
			blocked = append(blocked, inspectionHighlightRange(index, item.Range))
		}
	}
	slices.SortFunc(blocked, func(a, b workspace.ByteRange) int { return cmp.Compare(a.Start, b.Start) })
	var decorations []editor.Decoration
	appendRange := func(start, end int) {
		decorations = append(decorations, editor.Decoration{Range: editor.Range{
			Start: editor.Position(index.Position(start)), End: editor.Position(index.Position(end)),
		}, Style: style})
	}
	for _, span := range typos {
		area := inspectionHighlightRange(index, span)
		start := area.Start
		for _, other := range blocked {
			if other.End <= start {
				continue
			}
			if other.Start >= area.End {
				break
			}
			if other.Start > start {
				appendRange(start, other.Start)
			}
			start = max(start, other.End)
		}
		if start < area.End {
			appendRange(start, area.End)
		}
	}
	return decorations
}

func inspectionHighlightRange(index workspace.TextIndex, area editor.Range) workspace.ByteRange {
	start := index.Offset(workspace.Position(area.Start))
	end := max(start, index.Offset(workspace.Position(area.End)))
	if start == end {
		// Match NSGo's expansion of an empty diagnostic, including UTF-16 columns.
		if start < len(index.Text) && index.Text[start] != '\n' && index.Text[start] != '\r' {
			_, size := utf8.DecodeRuneInString(index.Text[start:])
			end += size
		} else if start > 0 && index.Text[start-1] != '\n' {
			_, size := utf8.DecodeLastRuneInString(index.Text[:start])
			start -= size
		}
	}
	return workspace.ByteRange{Start: start, End: end}
}
