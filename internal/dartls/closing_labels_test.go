package dartls

import (
	"slices"
	"testing"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestClosingLabelHintsGroupAtLineEndAndDropStaleRanges(t *testing.T) {
	text := "Center(\n  child: Text('🙂'))\nRow(\nColumn(children: [])\n"
	line := "  child: Text('🙂'))"
	hints := ClosingLabelHints(text, []Label{
		{Range: Range{End: Position{Line: 1, Character: workspace.UTF16Len(line)}}, Label: "Text"},
		{Range: Range{End: Position{Line: 1, Character: workspace.UTF16Len(line)}}, Label: "Center"},
		{Range: Range{End: Position{Line: 2, Character: 3}}, Label: "Row"},
		{Range: Range{End: Position{Line: 3, Character: 20}}, Label: "Column"},
	})
	if len(hints) != 2 {
		t.Fatalf("closing labels = %#v, want two valid lines", hints)
	}
	if hints[0].Line != 1 || hints[0].Column != workspace.UTF16Len(line) || hints[0].Label != "// Text // Center" {
		t.Fatalf("grouped close label = %#v", hints[0])
	}
	if hints[1].Line != 3 || hints[1].Label != "// Column" {
		t.Fatalf("list close label = %#v", hints[1])
	}
}

func TestClosingLabelHintsRejectOutOfRangeAndSplitUTF16Positions(t *testing.T) {
	text := "Widget('🙂')\nList(items: [])\n"
	hints := ClosingLabelHints(text, []Label{
		{Range: Range{End: Position{Line: 0, Character: 12}}, Label: "Widget"},
		{Range: Range{End: Position{Line: 0, Character: 13}}, Label: "TooFar"},
		{Range: Range{End: Position{Line: 0, Character: 9}}, Label: "SplitEmoji"},
		{Range: Range{End: Position{Line: 1, Character: 15}}, Label: "List"},
	})
	if len(hints) != 2 || hints[0].Line != 0 || hints[0].Column != 12 || hints[0].Label != "// Widget" ||
		hints[1].Line != 1 || hints[1].Column != 15 || hints[1].Label != "// List" {
		t.Fatalf("closing labels with invalid UTF-16 positions = %#v", hints)
	}
}

func TestEqualClosingLabelSnapshots(t *testing.T) {
	a := ClosingLabelSnapshot{Path: "main.dart", Revision: 4, Hints: []ClosingHint{{Line: 1, Column: 9, Label: "// Center"}}}
	b := a
	b.Hints = slices.Clone(a.Hints)
	if !EqualClosingLabelSnapshots(a, b) {
		t.Fatal("equal closing-label snapshots did not compare equal")
	}
	b.Revision++
	if EqualClosingLabelSnapshots(a, b) {
		t.Fatal("a newer document revision compared equal")
	}
}
