package merge

import "strings"

// MarkerBlock identifies a complete Git conflict and its editable variants.
type MarkerBlock struct {
	Range
	Ours, Theirs string
	Lines        []Range
}

func Markers(text string) []MarkerBlock {
	if !strings.Contains(text, "<<<<<<<") {
		return nil
	}
	var blocks []MarkerBlock
	var block MarkerBlock
	open, separator, base := false, false, false
	offset, start, oursEnd := 0, 0, 0
	for line := range strings.SplitAfterSeq(text, "\n") {
		body := strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		marker := func(token string) bool {
			return body == token || strings.HasPrefix(body, token+" ")
		}
		span := Range{offset, offset + len(body)}
		end := offset + len(line)
		switch {
		case marker("<<<<<<<"):
			block = MarkerBlock{Range: Range{Start: offset}, Lines: []Range{span}}
			open, separator, base = true, false, false
			start = end
		case open && !separator && !base && marker("|||||||"):
			base, oursEnd = true, offset
			block.Lines = append(block.Lines, span)
		case open && !separator && marker("======="):
			if !base {
				oursEnd = offset
			}
			block.Ours = text[start:oursEnd]
			block.Lines = append(block.Lines, span)
			separator, start = true, end
		case open && separator && marker(">>>>>>>"):
			block.Theirs = text[start:offset]
			block.End = end
			block.Lines = append(block.Lines, span)
			blocks = append(blocks, block)
			open = false
		}
		offset = end
	}
	return blocks
}
