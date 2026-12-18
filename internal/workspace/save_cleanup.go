package workspace

import (
	"strings"

	"github.com/sergi/go-diff/diffmatchpatch"
)

// SaveCleanup applies to editor text, which uses LF before the document service
// restores the original file encoding and line endings.
type SaveCleanup struct {
	TrimTrailing, AllLines, TrailingBlankLines, FinalNewline bool
	CaretLines                                               map[int]bool
}

func (s SaveCleanup) Apply(baseline, text string) string {
	if !s.TrimTrailing && !s.TrailingBlankLines && !s.FinalNewline {
		return text
	}
	finalNewline := s.FinalNewline && text != "" && !strings.HasSuffix(text, "\n")
	if s.TrimTrailing {
		lines := strings.Split(text, "\n")
		var modified []bool
		if !s.AllLines {
			modified = modifiedSaveLines(baseline, text, len(lines))
		}
		for n, line := range lines {
			if !s.CaretLines[n] && (s.AllLines || modified[n]) {
				lines[n] = strings.TrimRight(line, " \t")
			}
		}
		text = strings.Join(lines, "\n")
	}
	if s.TrailingBlankLines {
		end := len(strings.TrimRight(text, " \t\n"))
		if first := strings.IndexByte(text[end:], '\n'); first >= 0 && strings.ContainsRune(text[end+first+1:], '\n') {
			text = text[:end+first+1]
		}
	}
	if finalNewline && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return text
}

func modifiedSaveLines(baseline, text string, count int) []bool {
	changed := make([]bool, count)
	diff := diffmatchpatch.New()
	before, after, alphabet := diff.DiffLinesToRunes(baseline, text)
	parts := diff.DiffCharsToLines(diff.DiffMainRunes(before, after, false), alphabet)
	line := 0
	for _, part := range parts {
		n := strings.Count(part.Text, "\n")
		if part.Text != "" && !strings.HasSuffix(part.Text, "\n") {
			n++
		}
		switch part.Type {
		case diffmatchpatch.DiffEqual:
			line += n
		case diffmatchpatch.DiffInsert:
			for ; n > 0 && line < len(changed); n-- {
				changed[line] = true
				line++
			}
		}
	}
	return changed
}
