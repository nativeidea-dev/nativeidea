package workbench

import (
	"reflect"
	"testing"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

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
	style := core.Style{TextDecoration: core.TextDecorationUnderline, TextDecorationStyle: core.DecorationWavy, TextDecorationColor: core.RGB(0x3d9950)}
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
