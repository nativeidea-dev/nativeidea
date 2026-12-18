package workspace

import (
	"context"
	"slices"
	"strings"
)

type TextEdit struct {
	Start, End Position
	Text       string
}

type TextReplacement struct {
	Text  string
	Edits []TextEdit
}

// ReplaceText derives a patch from one snapshot. A non-nil only selects
// exact match ranges. Exclusions also name both ends of the range.
func (m TextMatcher) ReplaceText(ctx context.Context, text, name, replacement string, preserve bool, only, excluded []TextHit) (TextReplacement, error) {
	matches, err := m.FindFile(ctx, text, name, nil, 0)
	if err != nil {
		return TextReplacement{}, err
	}
	index := IndexText(text)
	type matchRange struct{ start, end Position }
	ranges := func(hits []TextHit) map[matchRange]bool {
		positions := make(map[matchRange]bool, len(hits))
		for _, hit := range hits {
			positions[matchRange{hit.Start, hit.End}] = true
		}
		return positions
	}
	requested, skipped := ranges(only), ranges(excluded)
	var out strings.Builder
	var edits []TextEdit
	last := 0
	for _, match := range matches {
		if err := ctx.Err(); err != nil {
			return TextReplacement{}, err
		}
		at := matchRange{index.Position(match.Start), index.Position(match.End)}
		if only != nil && !requested[at] || skipped[at] {
			continue
		}
		delete(requested, at)
		replaced := strings.ReplaceAll(strings.ReplaceAll(m.Replacement(text, match, replacement, preserve), "\r\n", "\n"), "\r", "\n")
		if strings.ContainsRune(replaced, 0) {
			return TextReplacement{}, ErrText
		}
		if replaced == text[match.Start:match.End] {
			continue
		}
		out.WriteString(text[last:match.Start])
		out.WriteString(replaced)
		last = match.End
		edits = append(edits, TextEdit{Start: at.start, End: at.end, Text: replaced})
	}
	if len(requested) != 0 {
		return TextReplacement{}, ErrChanged
	}
	if len(edits) == 0 {
		return TextReplacement{Text: text}, nil
	}
	out.WriteString(text[last:])
	return TextReplacement{Text: out.String(), Edits: slices.Clip(edits)}, nil
}
