package workbench

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
)

func smartClosingCharacter(language string, typed byte) byte {
	switch typed {
	case '(':
		return ')'
	case '[':
		return ']'
	case '{':
		return '}'
	case '<':
		return '>'
	case '"':
		return typed
	case '\'':
		if language != "json" && language != "jsonc" && language != "rust" {
			return typed
		}
	case '\x60':
		switch language {
		case "go", "markdown", "javascript", "javascriptreact", "typescript", "typescriptreact", "shellscript":
			return typed
		}
	}
	return 0
}

// Keep byte positions while removing comments and literals from the code
// before the caret. The returned delimiter also identifies an open literal.
func smartCodePrefix(language, line string) (string, byte) {
	code := []byte(line)
	var open byte
	for i := 0; i < len(code); i++ {
		c := line[i]
		if open == '*' {
			code[i] = ' '
			if c == '*' && i+1 < len(code) && line[i+1] == '/' {
				i++
				code[i] = ' '
				open = 0
			}
			continue
		}
		if open != 0 {
			code[i] = ' '
			switch {
			case c == '\\' && !(language == "go" && open == '\x60') && i+1 < len(code):
				i++
				code[i] = ' '
			case c == open:
				open = 0
			}
			continue
		}
		if c == '/' && i+1 < len(code) && cComments(language) {
			switch line[i+1] {
			case '/':
				clear(code[i:])
				return string(code[:i]), '/'
			case '*':
				open = '*'
				code[i], code[i+1] = ' ', ' '
				i++
			}
		} else if language == "sql" && c == '-' && i+1 < len(code) && line[i+1] == '-' {
			clear(code[i:])
			return string(code[:i]), '-'
		} else if c == '#' && hashComments(language) {
			return string(code[:i]), '#'
		} else if (c == '"' || c == '\'' || c == '\x60') && smartClosingCharacter(language, c) != 0 {
			open = c
			code[i] = ' '
		}
	}
	return string(code), open
}

func cComments(language string) bool {
	switch language {
	case "go", "c", "cpp", "csharp", "objective-c", "objective-cpp", "java", "kotlin", "rust", "swift",
		"javascript", "javascriptreact", "typescript", "typescriptreact", "php", "dart", "scala", "groovy", "jsonc", "css", "less", "scss":
		return true
	}
	return false
}

func hashComments(language string) bool {
	switch language {
	case "python", "shellscript", "ruby", "yaml", "toml", "gdscript", "dockerfile", "graphql":
		return true
	}
	return false
}

func hasUnclosedBracket(before string, close byte) bool {
	open := byte(0)
	switch close {
	case ')':
		open = '('
	case ']':
		open = '['
	case '}':
		open = '{'
	case '>':
		open = '<'
	default:
		return false
	}
	return strings.Count(before, string(open)) > strings.Count(before, string(close))
}

func smartGenericStart(language, before string) bool {
	if before == "" || strings.HasSuffix(before, " ") || strings.HasSuffix(before, "\t") {
		return false
	}
	token := before[strings.LastIndexFunc(before, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
	})+1:]
	if token == "" {
		return false
	}
	first, _ := utf8.DecodeRuneInString(token)
	switch language {
	case "java", "kotlin", "csharp", "typescript", "typescriptreact", "rust", "swift", "dart", "scala":
		return unicode.IsUpper(first)
	case "cpp", "objective-cpp":
		return unicode.IsUpper(first) || strings.Contains(before, "std::"+token) || token == "template"
	}
	return false
}

func smartSemicolonTarget(language, text string, at int) (int, bool) {
	switch language {
	case "java", "javascript", "javascriptreact", "typescript", "typescriptreact", "c", "cpp",
		"csharp", "objective-c", "objective-cpp", "php", "rust", "dart":
	default:
		return 0, false
	}
	line, end := smartLine(text, at)
	tail := strings.TrimSpace(text[at:end])
	if !strings.HasSuffix(tail, ")") || strings.Trim(tail, ") \t") != "" {
		return 0, false
	}
	code, literal := smartCodePrefix(language, text[line:at])
	if literal != 0 {
		return 0, false
	}
	depth := strings.Count(tail, ")")
	for i := len(code) - 1; i >= 0; i-- {
		if code[i] == ')' {
			depth++
		} else if code[i] == '(' {
			depth--
			if depth == 0 {
				head := strings.TrimSpace(code[:i])
				words := strings.FieldsFunc(head, func(r rune) bool { return !unicode.IsLetter(r) && r != '_' })
				if len(words) == 0 {
					return 0, false
				}
				switch words[0] {
				case "for", "while", "if", "else", "switch", "catch", "try", "function", "func", "fn":
					return 0, false
				}
				next := strings.TrimLeft(text[end:], " \t\r\n")
				if next != "" && strings.ContainsRune(".?:+-*/%=&|,", rune(next[0])) {
					return 0, false
				}
				return at + strings.LastIndexByte(text[at:end], ')') + 1, true
			}
		}
	}
	return 0, false
}

func linkedTagLanguage(language string) bool {
	switch language {
	case "html", "vue", "svelte", "astro", "jsp", "django-html", "javascriptreact", "typescriptreact":
		return true
	}
	return false
}

func htmlTagNameRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' || r == ':' || r == '.' || r == '$'
}

func linkedTagEdit(text string, start, end int, insert string) (smartKeyEdit, bool) {
	first, _ := smartLine(text, start)
	head := text[first:start]
	left := strings.LastIndexByte(head, '<')
	if left == -1 || strings.ContainsFunc(strings.TrimPrefix(head[left+1:], "/"), func(r rune) bool { return !htmlTagNameRune(r) }) ||
		strings.ContainsFunc(insert, func(r rune) bool { return !htmlTagNameRune(r) }) {
		return smartKeyEdit{}, false
	}
	type nameRange struct {
		from, to int
		name     string
	}
	tokenizer := html.NewTokenizer(strings.NewReader(text))
	var open []nameRange
	offset := 0
	for kind := tokenizer.Next(); kind != html.ErrorToken; kind = tokenizer.Next() {
		raw := tokenizer.Raw()
		at := offset
		offset += len(raw)
		if kind != html.StartTagToken && kind != html.EndTagToken {
			continue
		}
		token := tokenizer.Token()
		nameStart := at + 1
		if kind == html.EndTagToken {
			nameStart++
		}
		name := text[nameStart:offset]
		nameEnd := strings.IndexFunc(name, func(r rune) bool { return !htmlTagNameRune(r) })
		if nameEnd <= 0 {
			continue
		}
		entry := nameRange{nameStart, nameStart + nameEnd, token.Data}
		if kind == html.StartTagToken {
			switch token.Data {
			case "area", "base", "br", "col", "embed", "hr", "img", "input", "link", "meta", "param", "source", "track", "wbr":
				continue
			}
			open = append(open, entry)
			continue
		}
		for i := len(open) - 1; i >= 0; i-- {
			pair := open[i]
			if pair.name != entry.name {
				continue
			}
			open = open[:i]
			if entry.from <= start && end <= entry.to {
				entry, pair = pair, entry
			}
			if pair.from <= start && end <= pair.to && pair.to-pair.from == entry.to-entry.from {
				from := entry.from + start - pair.from
				return smartKeyEdit{start: from, end: from + end - start, text: insert}, true
			}
			break
		}
	}
	return smartKeyEdit{}, false
}

func smartDocStub(language, document string, offset int) (smartKeyEdit, bool) {
	start, end := smartLine(document, offset)
	before, after := document[start:offset], document[offset:end]
	next := strings.TrimLeft(document[end:], "\n \t\r")
	indent := leadingIndent(before)
	if cComments(language) && strings.TrimSpace(before) == "/**" && (strings.TrimSpace(after) == "" || strings.TrimSpace(after) == "*/") &&
		!strings.HasPrefix(next, "*") {
		summary := "\n" + indent + " * "
		edit := smartKeyReplacement(offset, end, summary+"\n"+indent+" */")
		edit.anchor, edit.head = len(summary), len(summary)
		return edit, true
	}
	if language == "python" {
		quote := strings.TrimSpace(before)
		if (quote == "\"\"\"" || quote == "'''") && (strings.TrimSpace(after) == "" || strings.TrimSpace(after) == quote) &&
			!strings.HasPrefix(next, quote) {
			summary := "\n" + indent
			edit := smartKeyReplacement(offset, end, summary+"\n"+indent+quote)
			edit.anchor, edit.head = len(summary), len(summary)
			return edit, true
		}
	}
	return smartKeyEdit{}, false
}
