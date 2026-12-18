// Programming identifier and natural-language word segmentation, Apache-2.0.
package spelling

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

type Kind uint8

const (
	Comment Kind = iota
	String
	RawString
	Name
	Prose
)

type Region struct {
	Start, End int
	Kind       Kind
}

type Typo struct {
	Start, End         int
	Word               string
	Kind               Kind
	NameStart, NameEnd int
}

type Scope struct{ Code, Literals, Comments bool }

func (s Scope) includes(kind Kind) bool {
	switch kind {
	case Name:
		return s.Code
	case String, RawString:
		return s.Literals
	case Comment:
		return s.Comments
	default:
		return true
	}
}

func wordCharacter(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r) || r == '_' || r == '\''
}

func words(text string, region Region) []Region {
	var out []Region
	chunkStart := -1
	source := text[region.Start:region.End]
	for i, r := range source + " " {
		if !unicode.IsSpace(r) {
			if chunkStart < 0 {
				chunkStart = i
			}
			continue
		}
		if chunkStart < 0 {
			continue
		}
		chunk := source[chunkStart:i]
		base := region.Start + chunkStart
		chunkStart = -1
		at := strings.IndexByte(chunk, '@')
		if strings.Contains(chunk, "://") || strings.HasPrefix(chunk, "www.") || at > 0 && strings.Contains(chunk[at+1:], ".") {
			continue
		}
		run := -1
		for offset := 0; offset < len(chunk); {
			r, size := utf8.DecodeRuneInString(chunk[offset:])
			if wordCharacter(r) {
				if run < 0 {
					run = offset
				}
				offset += size
				continue
			}
			if run >= 0 {
				out = append(out, tokenWords(chunk[run:offset], base+run, region.Kind)...)
				run = -1
			}
			offset += size
			if r == '\\' {
				switch region.Kind {
				case String:
					if offset < len(chunk) {
						_, size = utf8.DecodeRuneInString(chunk[offset:])
						offset += size
					}
				case Comment, Prose:
					for offset < len(chunk) {
						r, size = utf8.DecodeRuneInString(chunk[offset:])
						if !unicode.IsLetter(r) && !unicode.IsNumber(r) && r != '_' {
							break
						}
						offset += size
					}
				}
			}
		}
		if run >= 0 {
			out = append(out, tokenWords(chunk[run:], base+run, region.Kind)...)
		}
	}
	return out
}

func tokenWords(token string, base int, kind Kind) []Region {
	trimmed := strings.Trim(token, "'_")
	base += len(token) - len(strings.TrimLeft(token, "'_"))
	token = trimmed
	hex := len(token) >= 6
	for _, r := range token {
		if r >= '0' && r <= '9' {
			return nil
		}
		if !strings.ContainsRune("abcdefABCDEF", r) {
			hex = false
		}
	}
	if hex {
		return nil
	}
	var out []Region
	appendPiece := func(piece string, start int) {
		word := strings.Trim(piece, "'")
		start += len(piece) - len(strings.TrimLeft(piece, "'"))
		letters, lower := 0, false
		for _, r := range word {
			if r == '\'' {
				continue
			}
			if !unicode.IsLetter(r) || r >= 0x250 {
				return
			}
			letters++
			lower = lower || unicode.IsLower(r)
		}
		if letters >= 3 && lower {
			out = append(out, Region{Start: base + start, End: base + start + len(word), Kind: kind})
		}
	}
	partBase := 0
	for _, part := range strings.Split(token, "_") {
		start, previous := 0, rune(0)
		for i, r := range part {
			next, _ := utf8.DecodeRuneInString(part[i+utf8.RuneLen(r):])
			if i > 0 && (unicode.IsLower(previous) && unicode.IsUpper(r) || unicode.IsUpper(previous) && unicode.IsUpper(r) && unicode.IsLower(next)) {
				appendPiece(part[start:i], partBase+start)
				start = i
			}
			previous = r
		}
		appendPiece(part[start:], partBase+start)
		partBase += len(part) + 1
	}
	return out
}
