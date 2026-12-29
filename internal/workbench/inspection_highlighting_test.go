package workbench

import (
	"reflect"
	"testing"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestInspectionHighlightRanges(t *testing.T) {
	index := workspace.IndexText("😀abc\n\nxy\n")
	for _, tc := range []struct {
		name string
		at   editor.Position
		want workspace.ByteRange
	}{
		{"supplementary character", editor.Position{}, workspace.ByteRange{Start: 0, End: 4}},
		{"after supplementary character", editor.Position{Column: 2}, workspace.ByteRange{Start: 4, End: 5}},
		{"line end", editor.Position{Column: 5}, workspace.ByteRange{Start: 6, End: 7}},
		{"empty line", editor.Position{Line: 1}, workspace.ByteRange{Start: 8, End: 8}},
		{"later line end", editor.Position{Line: 2, Column: 2}, workspace.ByteRange{Start: 10, End: 11}},
		{"document end", editor.Position{Line: 3}, workspace.ByteRange{Start: 12, End: 12}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := inspectionHighlightRange(index, editor.Range{Start: tc.at, End: tc.at}); got != tc.want {
				t.Fatalf("highlight range = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestInspectionTypoRangePriority(t *testing.T) {
	span := func(start, end int) editor.Range {
		return editor.Range{Start: editor.Position{Column: start}, End: editor.Position{Column: end}}
	}
	style := core.Style{TextDecoration: core.TextDecorationUnderline, TextDecorationStyle: core.DecorationZigzag, TextDecorationColor: core.RGB(0x3d9950)}
	items := []editor.Diagnostic{
		{Range: span(0, 8), Severity: editor.SeverityInfo},
		{Range: span(7, 8), Severity: editor.SeverityInfo, Tags: []editor.DiagnosticTag{editor.TagUnnecessary}},
		{Range: span(5, 6), Severity: editor.SeverityError},
		{Range: span(3, 4), Severity: editor.SeverityWarning},
	}
	got := typoRangeDecorations("😀abcdef", []editor.Range{span(0, 8)}, items, style)
	want := []editor.Decoration{{Range: span(0, 3), Style: style}, {Range: span(4, 5), Style: style}, {Range: span(6, 7), Style: style}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("typo decorations = %#v, want %#v", got, want)
	}
	items = append(items, editor.Diagnostic{Range: span(0, 8), Severity: editor.SeverityError})
	if got := typoRangeDecorations("😀abcdef", []editor.Range{span(0, 8)}, items, style); len(got) != 0 {
		t.Fatal("a typo overrode an error on the same range")
	}
	zero := editor.Range{Start: editor.Position{Column: 2}, End: editor.Position{Column: 2}}
	got = typoRangeDecorations("😀a", []editor.Range{zero}, nil, style)
	if len(got) != 1 || got[0].Range != span(2, 3) {
		t.Fatal("an empty typo range did not expand to its character")
	}
}

func TestDiagnosticWavyUnderlineMetrics(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless unit test for diagnostic wavy underline metrics")
	}
	var w *workbench
	var b *buffer
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		b = &buffer{
			fileType:    "go",
			editorFocus: core.NewSignal(cx, true),
		}
		entry := base.TreeEntry{ID: "main.go", Label: "main.go", Depth: 1, Folder: true}
		info := base.TreeRow{
			Entry:    func() base.TreeEntry { return entry },
			Expanded: func() bool { return true },
			Toggle:   func() {},
		}
		session := &goExecution{build: core.NewSignal[*goBuildResult](cx, nil)}
		msg := workspace.GoBuildMessage{
			SourceLocation: workspace.SourceLocation{Path: "main.go"},
			Text:           "undefined: foo",
		}
		return core.View{Children: []core.Node{
			core.View{TestID: "test.problem.row", Style: row, Children: w.problemFileRow(cx, entry, info, [3]int{1, 0, 0})},
			core.View{TestID: "test.build.row", Children: []core.Node{w.buildResultRow(cx, session, entry, info, msg, 1)}},
		}}
	}, nsgotest.Size(640, 200))

	wantThickness := core.Pt(diagnosticWavyThickness)
	wantOffset := core.Pt(diagnosticUnderlineOffset)

	checkZigzag := func(name string, got core.Style, wantColor core.Color) {
		t.Helper()
		if got.TextDecoration != core.TextDecorationUnderline || got.TextDecorationStyle != core.DecorationZigzag {
			t.Errorf("%s decoration = (%v, %v), want underline zigzag", name, got.TextDecoration, got.TextDecorationStyle)
		}
		if got.TextDecorationColor != wantColor {
			t.Errorf("%s color = %#x, want %#x", name, got.TextDecorationColor, wantColor)
		}
		if got.TextDecorationThickness != wantThickness {
			t.Errorf("%s thickness = %v, want %v", name, got.TextDecorationThickness, wantThickness)
		}
		if got.TextUnderlineOffset != wantOffset {
			t.Errorf("%s offset = %v, want %v", name, got.TextUnderlineOffset, wantOffset)
		}
	}

	app.Post(func() {
		w.cx.Run(func() {
			// Islands Dark: Error, Warning, Typo all use thin zigzag underlines close to the baseline.
			darkStyles := w.documentEditorStyles(w.cx, b, 13, 20)
			checkZigzag("dark DiagnosticError", darkStyles.DiagnosticError, core.RGB(0xfa6675))
			checkZigzag("dark DiagnosticWarning", darkStyles.DiagnosticWarning, core.RGB(0xf2c55c))
			if darkStyles.DiagnosticWarning.Background != core.Transparent {
				t.Errorf("dark DiagnosticWarning background = %#x, want transparent", darkStyles.DiagnosticWarning.Background)
			}
			if darkStyles.DiagnosticInfo.TextDecorationStyle != core.DecorationDotted || darkStyles.DiagnosticInfo.TextUnderlineOffset != wantOffset {
				t.Errorf("dark DiagnosticInfo = (%v, offset=%v), want dotted at %v", darkStyles.DiagnosticInfo.TextDecorationStyle, darkStyles.DiagnosticInfo.TextUnderlineOffset, wantOffset)
			}
			if darkStyles.DiagnosticHint.TextDecoration != core.TextDecorationNone {
				t.Errorf("dark DiagnosticHint decoration = %v, want none", darkStyles.DiagnosticHint.TextDecoration)
			}
			checkZigzag("dark diagnosticTypo", w.inspectionTextStyle(w.cx, "diagnosticTypo", "go"), core.RGB(0x59a869))
		})
	})

	// Non-editor tool-window file rows also render with the tuned zigzag underline metrics.
	for _, selector := range []string{
		"id:test.problem.row >> text:main.go",
		"id:test.build.row >> text:main.go",
	} {
		span := app.SpanStyle(selector)
		if span.Decoration != core.TextDecorationUnderline || span.DecorationStyle != core.DecorationZigzag {
			t.Errorf("%s decoration = (%v, %v), want underline zigzag", selector, span.Decoration, span.DecorationStyle)
		}
		if span.DecorationThickness != diagnosticWavyThickness {
			t.Errorf("%s thickness = %v, want %v", selector, span.DecorationThickness, diagnosticWavyThickness)
		}
		if span.UnderlineOffset != wantOffset {
			t.Errorf("%s offset = %v, want %v", selector, span.UnderlineOffset, wantOffset)
		}
	}

	app.Post(func() {
		w.setAppearance(islandsLight)
	})
	app.Post(func() {
		w.cx.Run(func() {
			// Islands Light: Error and Typo stay zigzag with tuned metrics; Warning stays background-only.
			lightStyles := w.documentEditorStyles(w.cx, b, 13, 20)
			checkZigzag("light DiagnosticError", lightStyles.DiagnosticError, core.RGB(0xf50000))
			if lightStyles.DiagnosticWarning.TextDecoration != core.TextDecorationNone || lightStyles.DiagnosticWarning.Background != core.RGB(0xfcf4d4) {
				t.Errorf("light DiagnosticWarning = (deco=%v, bg=%#x), want none + #fcf4d4", lightStyles.DiagnosticWarning.TextDecoration, lightStyles.DiagnosticWarning.Background)
			}
			if lightStyles.DiagnosticInfo.TextDecorationStyle != core.DecorationDotted || lightStyles.DiagnosticInfo.TextUnderlineOffset != wantOffset {
				t.Errorf("light DiagnosticInfo = (%v, offset=%v), want dotted at %v", lightStyles.DiagnosticInfo.TextDecorationStyle, lightStyles.DiagnosticInfo.TextUnderlineOffset, wantOffset)
			}
			checkZigzag("light diagnosticTypo", w.inspectionTextStyle(w.cx, "diagnosticTypo", "go"), core.RGB(0x3d9950))
		})
	})

	// Imported .icls wavy effect (EFFECT_TYPE=3) shares the same zigzag metrics.
	wavyAttr := editorSchemeAttribute{
		HasEffectType:  true,
		EffectType:     3,
		HasEffectColor: true,
		EffectColor:    core.RGB(0xf2c55c),
	}
	checkZigzag("icls EffectType=3", wavyAttr.style(), core.RGB(0xf2c55c))
}
