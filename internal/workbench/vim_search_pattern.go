package workbench

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

type vimSearchMagic uint8

const (
	vimSearchMagicDefault vimSearchMagic = iota
	vimSearchMagicOff
	vimSearchVeryMagic
	vimSearchVeryMagicOff
)

type vimSearchPattern struct {
	compiled        *regexp.Regexp
	wordStartGroups []int
	wordEndGroups   []int
}

func compileVimSearchPattern(query string) (vimSearchPattern, error) {
	pattern, err := vimSearchRegexpPattern(query)
	if err != nil {
		return vimSearchPattern{}, err
	}
	compiled, err := regexp.Compile(pattern)
	if err != nil {
		return vimSearchPattern{}, err
	}
	result := vimSearchPattern{compiled: compiled}
	for index, name := range compiled.SubexpNames() {
		if strings.HasPrefix(name, "vimWordStart") {
			result.wordStartGroups = append(result.wordStartGroups, index)
		}
		if strings.HasPrefix(name, "vimWordEnd") {
			result.wordEndGroups = append(result.wordEndGroups, index)
		}
	}
	return result, nil
}

func (pattern vimSearchPattern) findMatches(text string, limit int) []vimSearchMatch {
	spans := pattern.compiled.FindAllStringSubmatchIndex(text, limit)
	matches := make([]vimSearchMatch, 0, len(spans))
	for _, span := range spans {
		valid := true
		for _, group := range pattern.wordStartGroups {
			at := span[group*2]
			if at >= 0 && !vimSearchWordBoundary(text, at, true) {
				valid = false
				break
			}
		}
		if valid {
			for _, group := range pattern.wordEndGroups {
				at := span[group*2]
				if at >= 0 && !vimSearchWordBoundary(text, at, false) {
					valid = false
					break
				}
			}
		}
		if valid && span[0] < span[1] {
			matches = append(matches, vimSearchMatch{start: span[0], end: span[1]})
		}
	}
	return matches
}

func vimSearchWordBoundary(text string, at int, start bool) bool {
	beforeWord := at > 0 && vimWordRune(runeAt(text, vimPreviousRune(text, at)))
	afterWord := at < len(text) && vimWordRune(runeAt(text, at))
	if start {
		return !beforeWord && afterWord
	}
	return beforeWord && !afterWord
}

func vimSearchRegexpPattern(query string) (string, error) {
	characters := []rune(query)
	var pattern strings.Builder
	mode := vimSearchMagicDefault
	branchStart := true
	inClass := false
	classFirst := false
	caseOverride := false
	caseInsensitive := false
	boundaryIndex := 0

	for i := 0; i < len(characters); {
		character := characters[i]
		if character == '\\' {
			if i+1 == len(characters) {
				return "", fmt.Errorf("trailing escape in Vim search pattern")
			}
			next := characters[i+1]
			if inClass {
				if next == ']' && (mode == vimSearchMagicOff || mode == vimSearchVeryMagicOff) {
					pattern.WriteRune(']')
					inClass = false
					classFirst = false
					i += 2
					branchStart = false
					continue
				}
				if class, ok := vimSearchClassEscape(next, true); ok {
					pattern.WriteString(class)
					classFirst = false
					i += 2
					continue
				}
				if next == 'n' || next == 'r' || next == 't' {
					pattern.WriteRune('\\')
					pattern.WriteRune(next)
				} else {
					pattern.WriteString(regexp.QuoteMeta(string(next)))
				}
				classFirst = false
				i += 2
				continue
			}

			switch next {
			case 'm':
				mode = vimSearchMagicDefault
				i += 2
				continue
			case 'M':
				mode = vimSearchMagicOff
				i += 2
				continue
			case 'v':
				mode = vimSearchVeryMagic
				i += 2
				continue
			case 'V':
				mode = vimSearchVeryMagicOff
				i += 2
				continue
			case 'c':
				caseOverride, caseInsensitive = true, true
				i += 2
				continue
			case 'C':
				caseOverride = true
				i += 2
				continue
			case '<', '>':
				boundary := "vimWordStart"
				if next == '>' {
					boundary = "vimWordEnd"
				}
				pattern.WriteString("(?P<")
				pattern.WriteString(boundary)
				pattern.WriteString(strconv.Itoa(boundaryIndex))
				pattern.WriteString(">)")
				boundaryIndex++
				i += 2
				continue
			case '_':
				if i+2 == len(characters) {
					return "", fmt.Errorf("missing atom after \\_ in Vim search pattern")
				}
				atom := characters[i+2]
				if atom == '.' {
					pattern.WriteString("(?s:.)")
				} else if class, ok := vimSearchClassEscape(atom, false); ok {
					pattern.WriteString("(?:")
					pattern.WriteString(class)
					pattern.WriteString("|\\n)")
				} else {
					return "", fmt.Errorf("unsupported multiline atom \\_%c in Vim search pattern", atom)
				}
				i += 3
				branchStart = false
				continue
			case '[', ']':
				if (mode == vimSearchMagicOff || mode == vimSearchVeryMagicOff) && next == '[' {
					pattern.WriteRune('[')
					inClass = true
					classFirst = true
					i += 2
					continue
				}
			case '{':
				if mode != vimSearchVeryMagic {
					repetition, nextIndex, err := vimSearchRepetition(characters, i+1, mode)
					if err != nil {
						return "", err
					}
					pattern.WriteString(repetition)
					i = nextIndex
					branchStart = false
					continue
				}
			case '%', '@', 'z', 'Z':
				return "", fmt.Errorf("unsupported Vim search escape \\%c", next)
			}

			if operator, ok := vimSearchEscapedOperator(next, mode); ok {
				pattern.WriteString(operator)
				switch next {
				case '(', '|':
					branchStart = true
				case ')':
					branchStart = false
				default:
					branchStart = false
				}
				i += 2
				continue
			}

			if class, ok := vimSearchClassEscape(next, false); ok {
				pattern.WriteString(class)
				branchStart = false
				i += 2
				continue
			}
			if next == 'n' || next == 'r' || next == 't' {
				pattern.WriteRune('\\')
				pattern.WriteRune(next)
				branchStart = false
				i += 2
				continue
			}
			switch next {
			case 'b':
				pattern.WriteString(`\x{8}`)
			case 'B':
				pattern.WriteString(`\B`)
			case 'e':
				pattern.WriteString(`\x{1B}`)
			case '1', '2', '3', '4', '5', '6', '7', '8', '9':
				return "", fmt.Errorf("Vim backreferences are not supported in search patterns")
			default:
				pattern.WriteString(regexp.QuoteMeta(string(next)))
			}
			branchStart = false
			i += 2
			continue
		}

		if inClass {
			if character == '[' && i+1 < len(characters) && characters[i+1] == ':' {
				if end := vimSearchPOSIXClassEnd(characters, i); end > i {
					for _, part := range characters[i:end] {
						pattern.WriteRune(part)
					}
					i = end
					classFirst = false
					continue
				}
			}
			if character == ']' {
				if classFirst {
					pattern.WriteString(`\]`)
					classFirst = false
					i++
					continue
				}
				pattern.WriteRune(']')
				inClass = false
				branchStart = false
				i++
				continue
			}
			pattern.WriteRune(character)
			if !(classFirst && character == '^') {
				classFirst = false
			}
			i++
			continue
		}

		if character == '[' && vimSearchRawClass(mode) {
			pattern.WriteRune('[')
			inClass = true
			classFirst = true
			i++
			continue
		}
		if character == '^' && mode != vimSearchVeryMagicOff && branchStart {
			pattern.WriteRune('^')
			i++
			continue
		}
		if character == '$' && mode != vimSearchVeryMagicOff && vimSearchDollarIsAnchor(characters, i, mode) {
			pattern.WriteRune('$')
			branchStart = false
			i++
			continue
		}
		if character == '{' && mode == vimSearchVeryMagic {
			repetition, nextIndex, err := vimSearchRepetition(characters, i, mode)
			if err != nil {
				return "", err
			}
			pattern.WriteString(repetition)
			branchStart = false
			i = nextIndex
			continue
		}
		if vimSearchRawOperator(character, mode) {
			pattern.WriteRune(character)
			switch character {
			case '(', '|':
				branchStart = true
			case ')':
				branchStart = false
			default:
				branchStart = false
			}
			i++
			continue
		}
		pattern.WriteString(regexp.QuoteMeta(string(character)))
		branchStart = false
		i++
	}

	if inClass {
		return "", fmt.Errorf("unterminated character class in Vim search pattern")
	}
	compiledPattern := pattern.String()
	if caseOverride {
		if caseInsensitive {
			compiledPattern = "(?i)" + compiledPattern
		} else {
			compiledPattern = "(?-i)" + compiledPattern
		}
	}
	return compiledPattern, nil
}

func vimSearchRawOperator(character rune, mode vimSearchMagic) bool {
	switch character {
	case '^', '$':
		return false
	case '.', '*', '[':
		return mode == vimSearchMagicDefault || mode == vimSearchVeryMagic
	case '+', '?', '|', '(', ')', '{', '}':
		return mode == vimSearchVeryMagic
	default:
		return false
	}
}

func vimSearchRawClass(mode vimSearchMagic) bool {
	return mode == vimSearchMagicDefault || mode == vimSearchVeryMagic
}

func vimSearchEscapedOperator(character rune, mode vimSearchMagic) (string, bool) {
	switch character {
	case '.', '*':
		if mode == vimSearchMagicOff || mode == vimSearchVeryMagicOff {
			return string(character), true
		}
	case '+', '?', '=', '|', '(', ')':
		if mode != vimSearchVeryMagic {
			if character == '=' {
				return "?", true
			}
			return string(character), true
		}
	case '^', '$':
		if mode == vimSearchVeryMagicOff {
			return string(character), true
		}
	}
	return "", false
}

func vimSearchClassEscape(character rune, inClass bool) (string, bool) {
	switch character {
	case 'd':
		if inClass {
			return `\d`, true
		}
		return `[0-9]`, true
	case 'D':
		if inClass {
			return `\D`, true
		}
		return `[^0-9]`, true
	case 's':
		if inClass {
			return `\s`, true
		}
		return `[[:space:]]`, true
	case 'S':
		if inClass {
			return `\S`, true
		}
		return `[^[:space:]]`, true
	case 'w':
		if inClass {
			return `\p{L}\p{N}_`, true
		}
		return `[\p{L}\p{N}_]`, true
	case 'W':
		if inClass {
			return `\W`, true
		}
		return `[^\p{L}\p{N}_]`, true
	case 'h':
		if inClass {
			return `\p{L}_`, true
		}
		return `[\p{L}_]`, true
	case 'H':
		if inClass {
			return `\H`, true
		}
		return `[^\p{L}_]`, true
	case 'a':
		if inClass {
			return `\p{L}`, true
		}
		return `[\p{L}]`, true
	case 'A':
		if inClass {
			return `\P{L}`, true
		}
		return `[^\p{L}]`, true
	case 'l':
		if inClass {
			return `[:lower:]`, true
		}
		return `[[:lower:]]`, true
	case 'L':
		if inClass {
			return `\P{Ll}`, true
		}
		return `[^[:lower:]]`, true
	case 'u':
		if inClass {
			return `[:upper:]`, true
		}
		return `[[:upper:]]`, true
	case 'U':
		if inClass {
			return `\P{Lu}`, true
		}
		return `[^[:upper:]]`, true
	case 'k':
		if inClass {
			return `\p{L}\p{N}_`, true
		}
		return `[\p{L}\p{N}_]`, true
	case 'K':
		if inClass {
			return `\W`, true
		}
		return `[^\p{L}\p{N}_]`, true
	case 'i':
		if inClass {
			return `\p{L}\p{N}_@`, true
		}
		return `[\p{L}\p{N}_@]`, true
	case 'I':
		if inClass {
			return `\I`, true
		}
		return `[^\p{L}\p{N}_@]`, true
	case 'f':
		if inClass {
			return `\p{L}\p{N}/._+,#$%~=@-`, true
		}
		return `[\p{L}\p{N}/._+,#$%~=@-]`, true
	case 'F':
		if inClass {
			return `\F`, true
		}
		return `[^\p{L}\p{N}/._+,#$%~=@-]`, true
	case 'p':
		if inClass {
			return `\P{C}`, true
		}
		return `[^\p{C}]`, true
	case 'P':
		if inClass {
			return `\p{C}`, true
		}
		return `[\p{C}]`, true
	case 'x':
		if inClass {
			return `0-9A-Fa-f`, true
		}
		return `[0-9A-Fa-f]`, true
	case 'X':
		if inClass {
			return `\X`, true
		}
		return `[^0-9A-Fa-f]`, true
	case 'o':
		if inClass {
			return `0-7`, true
		}
		return `[0-7]`, true
	case 'O':
		if inClass {
			return `\O`, true
		}
		return `[^0-7]`, true
	default:
		return "", false
	}
}

func vimSearchRepetition(characters []rune, start int, mode vimSearchMagic) (string, int, error) {
	end := start + 1
	for end < len(characters) {
		if characters[end] == '}' {
			break
		}
		if mode == vimSearchVeryMagicOff && characters[end] == '\\' && end+1 < len(characters) && characters[end+1] == '}' {
			break
		}
		end++
	}
	if end == len(characters) {
		return "", start, fmt.Errorf("unterminated repetition in Vim search pattern")
	}
	content := string(characters[start+1 : end])
	nonGreedy := strings.HasPrefix(content, "-")
	if nonGreedy {
		content = strings.TrimPrefix(content, "-")
	}
	if strings.HasPrefix(content, ",") {
		content = "0" + content
	}
	if content == "" && nonGreedy {
		return "*?", vimSearchAfterRepetition(characters, end, mode), nil
	}
	if content == "" {
		return "*", vimSearchAfterRepetition(characters, end, mode), nil
	}
	quantifier := "{" + content + "}"
	if nonGreedy {
		quantifier += "?"
	}
	return quantifier, vimSearchAfterRepetition(characters, end, mode), nil
}

func vimSearchAfterRepetition(characters []rune, end int, mode vimSearchMagic) int {
	if mode == vimSearchVeryMagicOff && end+1 < len(characters) && characters[end] == '\\' && characters[end+1] == '}' {
		return end + 2
	}
	return end + 1
}

func vimSearchPOSIXClassEnd(characters []rune, start int) int {
	for i := start + 2; i+1 < len(characters); i++ {
		if characters[i] == ':' && characters[i+1] == ']' {
			return i + 2
		}
	}
	return 0
}

func vimSearchDollarIsAnchor(characters []rune, position int, mode vimSearchMagic) bool {
	for i := position + 1; i < len(characters); i++ {
		if characters[i] == '\\' && i+1 < len(characters) {
			next := characters[i+1]
			if next == 'm' || next == 'M' || next == 'v' || next == 'V' || next == 'c' || next == 'C' {
				i++
				continue
			}
			if next == ')' || next == '|' {
				return mode != vimSearchVeryMagic
			}
			return false
		}
		if mode == vimSearchVeryMagic && (characters[i] == ')' || characters[i] == '|') {
			return true
		}
		return false
	}
	return true
}
