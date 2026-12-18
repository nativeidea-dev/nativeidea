package workspace

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/dlclark/regexp2/v2"
)

type Position struct {
	Line   int
	Column int
}

type SourceLocation struct {
	Path       string
	Start, End Position
}

type TextIndex struct {
	Text  string
	lines []int
}

func IndexText(text string) TextIndex {
	lines := []int{0}
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' {
			lines = append(lines, i+1)
		}
	}
	return TextIndex{Text: text, lines: lines}
}

func (t TextIndex) Position(offset int) Position {
	offset = min(max(offset, 0), len(t.Text))
	line, exact := slices.BinarySearch(t.lines, offset)
	if !exact {
		line--
	}
	return Position{Line: line, Column: UTF16Len(t.Text[t.lines[line]:offset])}
}

func (t TextIndex) Offset(p Position) int {
	line := min(max(p.Line, 0), len(t.lines)-1)
	start, end := t.lines[line], len(t.Text)
	if line+1 < len(t.lines) {
		end = t.lines[line+1] - 1
	}
	units := 0
	for i, r := range t.Text[start:end] {
		if units >= p.Column {
			return start + i
		}
		units += utf16.RuneLen(r)
	}
	return end
}

func UTF16Len(text string) int {
	units := 0
	for _, r := range text {
		units += utf16.RuneLen(r)
	}
	return units
}

type ByteRange struct{ Start, End int }

type TextQuery struct {
	Text               string
	Regex, Case, Words bool
	Context            SearchContext
}

type TextMatcher struct {
	query      TextQuery
	re         *regexp2.Regexp
	exact      bool
	asciiLower string
}

func isASCIIText(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func CompileTextQuery(query TextQuery) (TextMatcher, error) {
	if !query.Regex {
		if query.Text == "" {
			return TextMatcher{query: query, exact: true}, nil
		}
		if query.Case || strings.ToLower(query.Text) == strings.ToUpper(query.Text) {
			return TextMatcher{query: query, exact: true}, nil
		}
		if isASCIIText(query.Text) {
			return TextMatcher{query: query, asciiLower: strings.ToLower(query.Text)}, nil
		}
	}
	expr := query.Text
	if !query.Regex {
		expr = regexp.QuoteMeta(expr)
	}
	flags := regexp2.ECMAScript | regexp2.Unicode | regexp2.Multiline
	if !query.Case {
		flags |= regexp2.IgnoreCase
	}
	re, err := regexp2.Compile(expr, flags)
	if err == nil && query.Regex {
		re.MatchTimeout = 150 * time.Millisecond
	}
	return TextMatcher{query: query, re: re}, err
}

type TextMatch struct {
	ByteRange
	captures *regexp2.Match
}

// Find scans in source order. A positive limit bounds the number of returned matches.
func (m TextMatcher) Find(ctx context.Context, text string, within *ByteRange, limit int) ([]TextMatch, error) {
	return m.find(ctx, text, within, limit, nil)
}

func (m TextMatcher) find(ctx context.Context, text string, within *ByteRange, limit int, accept func(int) bool) ([]TextMatch, error) {
	if m.query.Text == "" || ctx.Err() != nil {
		return nil, ctx.Err()
	}
	begin, end := 0, len(text)
	if within != nil {
		begin, end = within.Start, within.End
	}
	if begin < 0 {
		begin = 0
	}
	if end > len(text) {
		end = len(text)
	}
	if begin >= end {
		return nil, nil
	}
	if m.exact {
		return m.findExact(ctx, text, begin, end, limit, accept)
	}
	if m.asciiLower != "" {
		return m.findASCIICaseInsensitive(ctx, text, begin, end, limit, accept)
	}
	capture, err := m.re.FindStringMatchStartingAt(text, begin)
	var matches []TextMatch
	for capture != nil && err == nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		at, length := capture.ByteRange()
		if at >= end {
			break
		}
		if length > 0 && at+length <= end && (!m.query.Words || wordBoundaries(text, at, at+length)) &&
			(accept == nil || accept(at)) {
			match := TextMatch{ByteRange: ByteRange{Start: at, End: at + length}}
			if m.query.Regex {
				match.captures = capture
			}
			matches = append(matches, match)
			if limit > 0 && len(matches) >= limit {
				return matches, nil
			}
		}
		capture, err = m.re.FindNextMatch(capture)
	}
	return matches, err
}

func (m TextMatcher) findExact(ctx context.Context, text string, begin, end, limit int, accept func(int) bool) ([]TextMatch, error) {
	needle := m.query.Text
	nlen := len(needle)
	var matches []TextMatch
	pos := begin
	steps := 0
	for pos+nlen <= end {
		steps++
		if steps&255 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		idx := strings.Index(text[pos:end], needle)
		if idx < 0 {
			break
		}
		at := pos + idx
		if (!m.query.Words || wordBoundaries(text, at, at+nlen)) && (accept == nil || accept(at)) {
			matches = append(matches, TextMatch{ByteRange: ByteRange{Start: at, End: at + nlen}})
			if limit > 0 && len(matches) >= limit {
				return matches, nil
			}
			pos = at + nlen
		} else {
			pos = at + 1
		}
	}
	return matches, ctx.Err()
}

func (m TextMatcher) findASCIICaseInsensitive(ctx context.Context, text string, begin, end, limit int, accept func(int) bool) ([]TextMatch, error) {
	needle := m.asciiLower
	nlen := len(needle)
	c0 := needle[0]
	isAlpha0 := c0 >= 'a' && c0 <= 'z'
	var matches []TextMatch
	pos := begin
	for pos+nlen <= end {
		if (pos-begin)&0xFFFF == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !isAlpha0 {
			idx := strings.IndexByte(text[pos:end-nlen+1], c0)
			if idx < 0 {
				break
			}
			pos += idx
		} else {
			b := text[pos]
			if b != c0 && b != c0-('a'-'A') {
				pos++
				continue
			}
		}
		matched := true
		for j := 1; j < nlen; j++ {
			b := text[pos+j]
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			if b != needle[j] {
				matched = false
				break
			}
		}
		if matched && (!m.query.Words || wordBoundaries(text, pos, pos+nlen)) && (accept == nil || accept(pos)) {
			matches = append(matches, TextMatch{ByteRange: ByteRange{Start: pos, End: pos + nlen}})
			if limit > 0 && len(matches) >= limit {
				return matches, nil
			}
			pos += nlen
		} else {
			pos++
		}
	}
	return matches, ctx.Err()
}

func wordBoundaries(text string, start, end int) bool {
	left, _ := utf8.DecodeLastRuneInString(text[:start])
	right, _ := utf8.DecodeRuneInString(text[end:])
	word := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) || r == '_' }
	return !word(left) && !word(right)
}

var replacementEscape = strings.NewReplacer(`\n`, "\n", `\r`, "\r", `\t`, "\t", `\\`, `\`)
var replacementReference = regexp.MustCompile(`\$([$&]|[0-9]+)`)

func (m TextMatcher) Replacement(text string, match TextMatch, replacement string, preserveCase bool) string {
	if m.query.Regex {
		replacement = replacementReference.ReplaceAllStringFunc(replacementEscape.Replace(replacement), func(ref string) string {
			switch ref {
			case "$$":
				return "$"
			case "$&":
				return text[match.Start:match.End]
			}
			for n := len(ref); n > 1; n-- {
				if group, err := strconv.Atoi(ref[1:n]); err == nil && group > 0 {
					if capture := match.captures.GroupByNumber(group); capture != nil {
						return capture.String() + ref[n:]
					}
				}
			}
			return ref
		})
	}
	if preserveCase && replacement != "" {
		existing := text[match.Start:match.End]
		var first rune
		letters, upper := 0, 0
		for _, r := range existing {
			if unicode.ToUpper(r) != unicode.ToLower(r) {
				if letters == 0 {
					first = r
				}
				letters++
				if unicode.IsUpper(r) {
					upper++
				}
			}
		}
		if letters > 1 && letters == upper {
			return strings.ToUpper(replacement)
		}
		if letters > 0 {
			head, size := utf8.DecodeRuneInString(replacement)
			if unicode.IsUpper(first) {
				return string(unicode.ToUpper(head)) + replacement[size:]
			}
			return string(unicode.ToLower(head)) + replacement[size:]
		}
	}
	return replacement
}
