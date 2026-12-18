package lsp

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// LineColumnToOffset converts a 0-based (line, character) position in encoding
// (utf-8 byte column or utf-16 code-unit column) into a UTF-8 byte offset in text.
func LineColumnToOffset(text string, pos Position, enc PositionEncoding) int {
	if pos.Line < 0 {
		return 0
	}
	lineStart := 0
	curLine := 0
	for curLine < pos.Line && lineStart < len(text) {
		idx := strings.IndexByte(text[lineStart:], '\n')
		if idx < 0 {
			return len(text)
		}
		lineStart += idx + 1
		curLine++
	}
	if curLine < pos.Line {
		return len(text)
	}
	lineEnd := len(text)
	if idx := strings.IndexByte(text[lineStart:], '\n'); idx >= 0 {
		lineEnd = lineStart + idx
	}
	line := text[lineStart:lineEnd]
	if enc == EncodingUTF8 {
		col := pos.Character
		if col < 0 {
			col = 0
		}
		if col > len(line) {
			col = len(line)
		}
		return lineStart + col
	}
	// UTF-16 code units.
	units := 0
	for i, r := range line {
		if units >= pos.Character {
			return lineStart + i
		}
		units += utf16.RuneLen(r)
	}
	return lineEnd
}

// OffsetToPosition converts a UTF-8 byte offset in text into a 0-based LSP Position
// using the negotiated PositionEncoding (utf-8 or utf-16).
func OffsetToPosition(text string, offset int, enc PositionEncoding) Position {
	if offset < 0 {
		offset = 0
	}
	if offset > len(text) {
		offset = len(text)
	}
	line := 0
	lineStart := 0
	for i := 0; i < offset; i++ {
		if text[i] == '\n' {
			line++
			lineStart = i + 1
		}
	}
	prefix := text[lineStart:offset]
	if enc == EncodingUTF8 {
		return Position{Line: line, Character: len(prefix)}
	}
	units := 0
	for _, r := range prefix {
		units += utf16.RuneLen(r)
	}
	return Position{Line: line, Character: units}
}

// ConvertPosition converts a Position from srcEnc to dstEnc for the given document text.
func ConvertPosition(text string, pos Position, srcEnc, dstEnc PositionEncoding) Position {
	if srcEnc == dstEnc {
		return pos
	}
	off := LineColumnToOffset(text, pos, srcEnc)
	return OffsetToPosition(text, off, dstEnc)
}

// ConvertRange converts a Range from srcEnc to dstEnc for the given document text.
func ConvertRange(text string, r Range, srcEnc, dstEnc PositionEncoding) Range {
	if srcEnc == dstEnc {
		return r
	}
	return Range{
		Start: ConvertPosition(text, r.Start, srcEnc, dstEnc),
		End:   ConvertPosition(text, r.End, srcEnc, dstEnc),
	}
}

// ComputeIncrementalChange computes a minimal single-range LSP ContentChangeEvent
// transforming oldText into newText, encoded in enc.
func ComputeIncrementalChange(oldText, newText string, enc PositionEncoding) ContentChangeEvent {
	// Find longest common UTF-8 rune-aligned prefix.
	prefix := 0
	limit := min(len(oldText), len(newText))
	for prefix < limit && oldText[prefix] == newText[prefix] {
		prefix++
	}
	for prefix > 0 && ((prefix < len(oldText) && !utf8.RuneStart(oldText[prefix])) || (prefix < len(newText) && !utf8.RuneStart(newText[prefix]))) {
		prefix--
	}

	// Find longest common suffix after prefix.
	oldEnd := len(oldText)
	newEnd := len(newText)
	for oldEnd > prefix && newEnd > prefix && oldText[oldEnd-1] == newText[newEnd-1] {
		oldEnd--
		newEnd--
	}
	for oldEnd < len(oldText) && newEnd < len(newText) && (!utf8.RuneStart(oldText[oldEnd]) || !utf8.RuneStart(newText[newEnd])) {
		oldEnd++
		newEnd++
	}

	r := Range{
		Start: OffsetToPosition(oldText, prefix, enc),
		End:   OffsetToPosition(oldText, oldEnd, enc),
	}
	return ContentChangeEvent{
		Range: &r,
		Text:  newText[prefix:newEnd],
	}
}

func lineColToByteOffset(line string, col int, enc PositionEncoding) int {
	if col <= 0 {
		return 0
	}
	if enc == EncodingUTF8 {
		if col > len(line) {
			return len(line)
		}
		return col
	}
	units := 0
	for i, r := range line {
		if units >= col {
			return i
		}
		units += utf16.RuneLen(r)
	}
	return len(line)
}

func byteOffsetToLineCol(line string, offset int, enc PositionEncoding) int {
	if offset <= 0 {
		return 0
	}
	if offset > len(line) {
		offset = len(line)
	}
	if enc == EncodingUTF8 {
		return offset
	}
	units := 0
	for _, r := range line[:offset] {
		units += utf16.RuneLen(r)
	}
	return units
}

// ConvertSemanticTokens converts LSP 5-tuple semantic token data
// [deltaLine, deltaStartChar, length, tokenType, tokenModifiers] from srcEnc
// to dstEnc for the given document text.
func ConvertSemanticTokens(text string, data []uint32, srcEnc, dstEnc PositionEncoding) []uint32 {
	if srcEnc == dstEnc || len(data) < 5 {
		return data
	}
	lines := strings.Split(text, "\n")
	out := make([]uint32, len(data))
	copy(out, data)
	curLine := 0
	curSrcChar := 0
	prevDstChar := 0
	for i := 0; i+4 < len(out); i += 5 {
		deltaLine := int(out[i])
		deltaStart := int(out[i+1])
		length := int(out[i+2])
		if deltaLine > 0 {
			curLine += deltaLine
			curSrcChar = deltaStart
		} else {
			curSrcChar += deltaStart
		}
		if curLine < 0 || curLine >= len(lines) {
			if deltaLine > 0 {
				prevDstChar = deltaStart
			} else {
				prevDstChar += deltaStart
			}
			continue
		}
		line := lines[curLine]
		startByte := lineColToByteOffset(line, curSrcChar, srcEnc)
		endByte := lineColToByteOffset(line, curSrcChar+length, srcEnc)
		dstStart := byteOffsetToLineCol(line, startByte, dstEnc)
		dstEnd := byteOffsetToLineCol(line, endByte, dstEnc)
		dstLen := max(0, dstEnd-dstStart)
		dstDeltaStart := dstStart
		if deltaLine == 0 {
			dstDeltaStart = max(0, dstStart-prevDstChar)
		}
		out[i+1] = uint32(dstDeltaStart)
		out[i+2] = uint32(dstLen)
		prevDstChar = dstStart
	}
	return out
}

// ApplyTextEdits applies a set of non-overlapping LSP TextEdits (in enc coordinates)
// to text and returns the resulting string.
func ApplyTextEdits(text string, edits []TextEdit, enc PositionEncoding) (string, error) {
	if len(edits) == 0 {
		return text, nil
	}
	type span struct {
		start int
		end   int
		text  string
		index int
	}
	spans := make([]span, len(edits))
	for i, e := range edits {
		s := LineColumnToOffset(text, e.Range.Start, enc)
		end := LineColumnToOffset(text, e.Range.End, enc)
		if end < s {
			return "", fmt.Errorf("invalid edit range: end %d < start %d", end, s)
		}
		spans[i] = span{start: s, end: end, text: e.NewText, index: i}
	}
	sort.SliceStable(spans, func(i, j int) bool {
		if spans[i].start != spans[j].start {
			return spans[i].start < spans[j].start
		}
		if spans[i].end != spans[j].end {
			return spans[i].end < spans[j].end
		}
		return spans[i].index < spans[j].index
	})
	for i := 1; i < len(spans); i++ {
		if spans[i].start < spans[i-1].end {
			return "", fmt.Errorf("overlapping text edits at offset %d", spans[i].start)
		}
	}
	var b strings.Builder
	cursor := 0
	for _, sp := range spans {
		b.WriteString(text[cursor:sp.start])
		b.WriteString(sp.text)
		cursor = sp.end
	}
	b.WriteString(text[cursor:])
	return b.String(), nil
}
