package postfix

import (
	"go/scanner"
	"go/token"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxExpressionContextBytes = 2 << 20

func FindTarget(source string, caret int, language string) (Target, bool) {
	if !HasLanguage(language) || caret < 0 || caret > len(source) || caret > maxExpressionContextBytes {
		return Target{}, false
	}
	keyStart := caret
	for keyStart > 0 && isKeyByte(source[keyStart-1]) {
		keyStart--
	}
	if keyStart > 0 && source[keyStart-1] != '.' {
		return Target{}, false
	}
	dot := keyStart - 1
	if dot <= 0 || source[dot-1] == '.' {
		return Target{}, false
	}
	if language == "go" && goNonCodeAt(source, dot) || language != "go" && nonCodeAt(source, dot, language) {
		return Target{}, false
	}
	start := expressionStart(source, dot)
	if start < 0 || start >= dot {
		return Target{}, false
	}
	expression := strings.TrimSpace(source[start:dot])
	if expression == "" || numericLiteral(expression) {
		return Target{}, false
	}
	lineStart := strings.LastIndexByte(source[:start], '\n') + 1
	prefix := source[lineStart:start]
	statement := strings.Trim(prefix, " \t") == ""
	return Target{Dot: dot, End: caret, Key: source[keyStart:caret], Expression: expression, Start: start, Statement: statement}, true
}

func isKeyByte(value byte) bool {
	return value >= 'a' && value <= 'z' || value >= 'A' && value <= 'Z' || value == '_' || value >= '0' && value <= '9'
}

func goNonCodeAt(source string, offset int) bool {
	fset := token.NewFileSet()
	file := fset.AddFile("postfix.go", fset.Base(), len(source))
	var scan scanner.Scanner
	scan.Init(file, []byte(source), nil, scanner.ScanComments)
	for {
		position, kind, literal := scan.Scan()
		if kind == token.EOF {
			return false
		}
		start := fset.Position(position).Offset
		end := start + len(literal)
		if start <= offset && offset < end {
			switch kind {
			case token.COMMENT, token.STRING, token.CHAR:
				return true
			}
		}
		if start > offset {
			return false
		}
	}
}

func expressionStart(source string, end int) int {
	i := skipSpaceBack(source, end)
	if i == 0 {
		return -1
	}
	for {
		primaryWasGroup := false
		switch source[i-1] {
		case ')', ']', '}':
			open := matchingOpen(source, i)
			if open < 0 {
				return -1
			}
			i = open
			primaryWasGroup = true
		case '"', '\'', '`':
			start := matchingQuote(source, i)
			if start < 0 {
				return -1
			}
			i = start
		default:
			if isIdentifierEnd(source, i) {
				i = scanIdentifierBack(source, i)
			} else {
				return -1
			}
		}

		before := skipSpaceBack(source, i)
		if before > 0 && source[before-1] == '.' {
			separatorStart := before - 1
			if separatorStart > 0 && source[separatorStart-1] == '?' {
				separatorStart--
			}
			i = skipSpaceBack(source, separatorStart)
			if i == 0 {
				return -1
			}
			continue
		}
		if before > 1 && source[before-1] == ':' && source[before-2] == ':' {
			i = skipSpaceBack(source, before-2)
			if i == 0 {
				return -1
			}
			continue
		}
		if primaryWasGroup && isIdentifierEnd(source, before) {
			i = before
			continue
		}
		break
	}

	for i > 0 {
		before := skipSpaceBack(source, i)
		if before == 0 {
			break
		}
		if source[before-1] == '!' || source[before-1] == '-' || source[before-1] == '+' ||
			source[before-1] == '*' || source[before-1] == '&' || source[before-1] == '^' {
			operatorStart := before - 1
			if source[operatorStart] == '<' && operatorStart > 0 && source[operatorStart-1] == '-' {
				operatorStart--
			}
			if operatorStart == 0 || strings.ContainsRune("=(:,{[;!+-*/%&|^<>?", rune(source[operatorStart-1])) {
				i = operatorStart
				continue
			}
		}
		break
	}
	return i
}

func nonCodeAt(source string, offset int, language string) bool {
	for i := 0; i < len(source) && i <= offset; {
		if lineCommentStart(source, i, language) {
			end := strings.IndexByte(source[i:], '\n')
			if end < 0 {
				return offset >= i
			}
			end += i
			if offset < end {
				return true
			}
			i = end + 1
			continue
		}
		if blockCommentStart(source, i, language) {
			end := blockCommentEnd(source, i, language)
			if end < 0 {
				return offset >= i
			}
			if offset < end {
				return true
			}
			i = end
			continue
		}
		if end, ok := rawStringEnd(source, i, language); ok {
			if offset < end {
				return true
			}
			i = end
			continue
		}
		if quote, triple, ok := stringStart(source, i, language); ok {
			end := quotedEnd(source, i, quote, triple)
			if end < 0 {
				return offset >= i
			}
			if offset < end {
				return true
			}
			i = end
			continue
		}
		i++
	}
	return false
}

func lineCommentStart(source string, offset int, language string) bool {
	if language == "python" {
		return source[offset] == '#'
	}
	return offset+1 < len(source) && source[offset:offset+2] == "//"
}

func blockCommentStart(source string, offset int, language string) bool {
	return language != "python" && offset+1 < len(source) && source[offset:offset+2] == "/*"
}

func blockCommentEnd(source string, start int, language string) int {
	depth := 1
	for i := start + 2; i+1 < len(source); i++ {
		if language == "rust" && source[i:i+2] == "/*" {
			depth++
			i++
			continue
		}
		if source[i:i+2] == "*/" {
			depth--
			i++
			if depth == 0 {
				return i + 1
			}
		}
	}
	return -1
}

func rawStringEnd(source string, start int, language string) (int, bool) {
	if language != "rust" || source[start] != 'r' {
		return 0, false
	}
	quote := start + 1
	for quote < len(source) && source[quote] == '#' {
		quote++
	}
	if quote >= len(source) || source[quote] != '"' {
		return 0, false
	}
	closing := `"` + strings.Repeat("#", quote-start-1)
	end := strings.Index(source[quote+1:], closing)
	if end < 0 {
		return -1, true
	}
	return quote + 1 + end + len(closing), true
}

func stringStart(source string, offset int, language string) (byte, bool, bool) {
	quote := source[offset]
	if quote != '"' && quote != '\'' && quote != '`' {
		return 0, false, false
	}
	if quote == '`' && language != "typescript" && language != "typescriptreact" && language != "javascript" && language != "javascriptreact" {
		return 0, false, false
	}
	if language == "python" && offset+2 < len(source) && source[offset:offset+3] == strings.Repeat(string(quote), 3) {
		return quote, true, true
	}
	if language == "kotlin" && quote == '"' && offset+2 < len(source) && source[offset:offset+3] == `"""` {
		return quote, true, true
	}
	return quote, false, true
}

func quotedEnd(source string, start int, quote byte, triple bool) int {
	width := 1
	if triple {
		width = 3
	}
	for i := start + width; i+width <= len(source); i++ {
		if triple {
			if source[i:i+width] == strings.Repeat(string(quote), width) {
				return i + width
			}
			continue
		}
		if source[i] == '\\' {
			i++
			continue
		}
		if source[i] == quote {
			return i + 1
		}
	}
	return -1
}

func skipSpaceBack(source string, offset int) int {
	for offset > 0 && (source[offset-1] == ' ' || source[offset-1] == '\t' || source[offset-1] == '\r' || source[offset-1] == '\n') {
		offset--
	}
	return offset
}

func matchingOpen(source string, close int) int {
	closing := source[close-1]
	opening := byte('(')
	switch closing {
	case ']':
		opening = '['
	case '}':
		opening = '{'
	}
	depth := 0
	for i := close - 1; i >= 0; i-- {
		switch source[i] {
		case '"', '\'', '`':
			if start := matchingQuote(source, i+1); start >= 0 {
				i = start
			}
		case ')', ']', '}':
			depth++
		case '(', '[', '{':
			depth--
			if depth == 0 {
				if source[i] == opening {
					return i
				}
				return -1
			}
		}
	}
	return -1
}

func matchingQuote(source string, end int) int {
	quote := source[end-1]
	for i := end - 2; i >= 0; i-- {
		if source[i] != quote {
			continue
		}
		if quote == '`' {
			return i
		}
		backslashes := 0
		for j := i - 1; j >= 0 && source[j] == '\\'; j-- {
			backslashes++
		}
		if backslashes%2 == 0 {
			return i
		}
	}
	return -1
}

func isIdentifierEnd(source string, end int) bool {
	if end <= 0 {
		return false
	}
	r, _ := utf8.DecodeLastRuneInString(source[:end])
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

func scanIdentifierBack(source string, end int) int {
	for end > 0 && isIdentifierEnd(source, end) {
		_, size := utf8.DecodeLastRuneInString(source[:end])
		end -= size
	}
	return end
}

func numericLiteral(value string) bool {
	if value == "" {
		return false
	}
	if value[0] < '0' || value[0] > '9' {
		return false
	}
	for _, r := range value {
		if !unicode.IsDigit(r) && r != '.' && r != '_' && r != '+' && r != '-' && r != 'x' && r != 'X' && r != 'o' && r != 'O' && r != 'b' && r != 'B' &&
			(r < 'a' || r > 'f') && (r < 'A' || r > 'F') && r != 'p' && r != 'P' && r != 'e' && r != 'E' && r != 'i' {
			return false
		}
	}
	return true
}

func isCompound(expression string) bool {
	depth := 0
	for i := 0; i < len(expression); i++ {
		character := expression[i]
		if character == '"' || character == '\'' || character == '`' {
			end := matchingQuoteForward(expression, i, character)
			if end < 0 {
				return true
			}
			i = end
			continue
		}
		switch character {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		default:
			if depth == 0 && strings.ContainsRune("+-*/%<>=&|^?:,", rune(character)) {
				if character == ':' && (i > 0 && expression[i-1] == ':' || i+1 < len(expression) && expression[i+1] == ':') ||
					character == '?' && i+1 < len(expression) && expression[i+1] == '.' {
					continue
				}
				return true
			}
		}
	}
	return false
}

func matchingQuoteForward(source string, start int, quote byte) int {
	for i := start + 1; i < len(source); i++ {
		if source[i] != quote {
			continue
		}
		if quote == '`' {
			return i
		}
		backslashes := 0
		for j := i - 1; j > start && source[j] == '\\'; j-- {
			backslashes++
		}
		if backslashes%2 == 0 {
			return i
		}
	}
	return -1
}
