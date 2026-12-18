package workbench

import (
	"slices"
	"strings"
	"unicode"

	"github.com/sergi/go-diff/diffmatchpatch"

	"github.com/nativeidea-dev/nativeidea/internal/merge"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

type comparisonWhitespace uint8

const (
	compareWhitespaceExact comparisonWhitespace = iota
	compareWhitespaceTrim
	compareWhitespaceIgnore
	compareWhitespaceIgnoreBlank
)

type comparisonHighlight uint8

const (
	compareHighlightWords comparisonHighlight = iota
	compareHighlightLines
	compareHighlightNone
)

type comparisonText struct {
	value      [2]string
	whitespace comparisonWhitespace
	highlight  comparisonHighlight
}

type comparisonChange struct {
	spans [2]merge.Range
	lines [2][2]int
	words [2][]merge.Range
}

type comparisonModel struct {
	input   comparisonText
	indexes [2]workspace.TextIndex
	changes []comparisonChange
}

type comparisonLines struct {
	text         string
	keys         []int
	starts, ends []int
}

func normalizedComparisonLines(text string, policy comparisonWhitespace) comparisonLines {
	out := comparisonLines{keys: []int{0}}
	var normalized strings.Builder
	offset := 0
	for line := range strings.SplitAfterSeq(text, "\n") {
		if line == "" {
			break
		}
		start := offset
		offset += len(line)
		key, newline := strings.CutSuffix(line, "\n")
		switch policy {
		case compareWhitespaceTrim:
			key = strings.TrimSpace(key)
		case compareWhitespaceIgnore, compareWhitespaceIgnoreBlank:
			key = strings.Map(func(r rune) rune {
				if unicode.IsSpace(r) {
					return -1
				}
				return r
			}, key)
		}
		if policy == compareWhitespaceIgnoreBlank && key == "" {
			continue
		}
		normalized.WriteString(key)
		if newline {
			normalized.WriteByte('\n')
		} else if key == "" {
			// Keep a whitespace-only final line distinct from a missing line.
			normalized.WriteByte(' ')
		}
		out.starts = append(out.starts, start)
		out.ends = append(out.ends, offset)
		out.keys = append(out.keys, normalized.Len())
	}
	out.starts = append(out.starts, len(text))
	out.text = normalized.String()
	return out
}

func (l comparisonLines) span(start, end int) merge.Range {
	i, _ := slices.BinarySearch(l.keys, start)
	j, _ := slices.BinarySearch(l.keys, end)
	if i == j {
		return merge.Range{Start: l.starts[i], End: l.starts[i]}
	}
	return merge.Range{Start: l.starts[i], End: l.ends[j-1]}
}

func compareText(input comparisonText) *comparisonModel {
	a, b := normalizedComparisonLines(input.value[0], input.whitespace), normalizedComparisonLines(input.value[1], input.whitespace)
	model := &comparisonModel{input: input, indexes: [2]workspace.TextIndex{workspace.IndexText(input.value[0]), workspace.IndexText(input.value[1])}}
	delta := 0
	for _, edit := range merge.LineEdits(a.text, b.text) {
		otherStart := edit.Start + delta
		otherEnd := otherStart + len(edit.Text)
		change := comparisonChange{spans: [2]merge.Range{a.span(edit.Start, edit.End), b.span(otherStart, otherEnd)}}
		delta = otherEnd - edit.End
		for side, span := range change.spans {
			index := model.indexes[side]
			first, last := index.Position(span.Start).Line, index.Position(span.End).Line
			if span.End > span.Start && index.Text[span.End-1] != '\n' {
				last++
			}
			change.lines[side] = [2]int{first, last}
		}
		if input.highlight == compareHighlightWords {
			change.words = comparisonWordRanges(input.value, change.spans)
		}
		model.changes = append(model.changes, change)
	}
	return model
}

func comparisonWordRanges(text [2]string, spans [2]merge.Range) [2][]merge.Range {
	var words [2][]merge.Range
	a, b := spans[0], spans[1]
	if a.Start == a.End || b.Start == b.End || a.End-a.Start+b.End-b.Start > 8192 {
		return words
	}
	differ := diffmatchpatch.New()
	parts := differ.DiffCleanupSemantic(differ.DiffMain(text[0][a.Start:a.End], text[1][b.Start:b.End], false))
	at := [2]int{a.Start, b.Start}
	for _, part := range parts {
		length := len(part.Text)
		switch part.Type {
		case diffmatchpatch.DiffEqual:
			at[0] += length
			at[1] += length
		case diffmatchpatch.DiffDelete:
			words[0] = append(words[0], merge.Range{Start: at[0], End: at[0] + length})
			at[0] += length
		case diffmatchpatch.DiffInsert:
			words[1] = append(words[1], merge.Range{Start: at[1], End: at[1] + length})
			at[1] += length
		}
	}
	return words
}
