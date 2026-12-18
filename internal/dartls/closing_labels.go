package dartls

import (
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func ClosingLabelHints(text string, labels []Label) []ClosingHint {
	lines := strings.Split(text, "\n")
	labelsByLine := make(map[int][]string)
	for _, label := range labels {
		lineNumber := label.Range.End.Line
		if lineNumber < 0 || lineNumber >= len(lines) || label.Label == "" || label.Range.End.Character < 0 {
			continue
		}
		line := strings.TrimSuffix(lines[lineNumber], "\r")
		offset, valid := utf16Offset(line, label.Range.End.Character)
		if !valid {
			continue
		}
		before := line[:offset]
		if strings.HasSuffix(before, ")") || strings.HasSuffix(before, "]") {
			labelsByLine[lineNumber] = append(labelsByLine[lineNumber], label.Label)
		}
	}
	orderedLines := make([]int, 0, len(labelsByLine))
	for line := range labelsByLine {
		orderedLines = append(orderedLines, line)
	}
	slices.Sort(orderedLines)
	hints := make([]ClosingHint, 0, len(orderedLines))
	for _, lineNumber := range orderedLines {
		line := strings.TrimSuffix(lines[lineNumber], "\r")
		hints = append(hints, ClosingHint{
			Line: lineNumber, Column: workspace.UTF16Len(line),
			Label: "// " + strings.Join(labelsByLine[lineNumber], " // "),
		})
	}
	return hints
}

func utf16Offset(line string, column int) (int, bool) {
	if column < 0 {
		return 0, false
	}
	units := 0
	for offset, r := range line {
		width := utf16.RuneLen(r)
		if column == units {
			return offset, true
		}
		if column < units+width {
			return 0, false
		}
		units += width
	}
	return len(line), column == units
}

func EqualClosingLabelSnapshots(a, b ClosingLabelSnapshot) bool {
	return a.Path == b.Path && a.Revision == b.Revision && slices.Equal(a.Hints, b.Hints)
}
