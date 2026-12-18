package workbench

import (
	"context"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"

	"github.com/nativeidea-dev/nativeidea/internal/spelling"
	"github.com/nativeidea-dev/nativeidea/internal/syntax"
)

func freemarkerSpellingRegions(ctx context.Context, text string) []spelling.Region {
	var regions []spelling.Region
	var excluded []spelling.Region
	squareSyntax := -1
	for offset := 0; offset < len(text) && ctx.Err() == nil; {
		if text[offset] != '<' && text[offset] != '[' && text[offset] != '$' {
			offset++
			continue
		}
		opening, width := freemarkerOpening(text[offset:], squareSyntax)
		if width == 0 {
			offset++
			continue
		}
		if strings.HasSuffix(opening, "--") {
			closing := "-->"
			if opening[0] == '[' {
				closing = "--]"
			}
			end := strings.Index(text[offset+width:], closing)
			if end < 0 {
				regions = append(regions, spelling.Region{Start: offset, End: len(text), Kind: spelling.Comment})
				excluded = append(excluded, spelling.Region{Start: offset, End: len(text)})
				break
			}
			end += offset + width + len(closing)
			regions = append(regions, spelling.Region{Start: offset, End: end, Kind: spelling.Comment})
			excluded = append(excluded, spelling.Region{Start: offset, End: end})
			offset = end
			continue
		}
		expressionStart := offset + width
		closing := byte('>')
		if opening[0] == '[' && opening != "[=" {
			closing = ']'
		}
		if opening == "${" || opening == "[=" {
			closing = '}'
			if opening == "[=" {
				closing = ']'
			}
		}
		end := templateExpressionEnd(text, expressionStart, closing)
		if end < 0 {
			end = len(text)
		}
		appendFreeMarkerDeclarationRegions(ctx, &regions, text[expressionStart:end], expressionStart)
		appendQuotedSpellingRegions(ctx, &regions, text[expressionStart:end], expressionStart)
		if squareSyntax < 0 && opening[0] == '[' && opening != "[=" {
			squareSyntax = 1
		} else if squareSyntax < 0 && opening[0] == '<' && opening != "${" {
			squareSyntax = 0
		}
		if end < len(text) {
			end++
		}
		excluded = append(excluded, spelling.Region{Start: offset, End: end})
		offset = end
	}
	if ctx.Err() != nil {
		return nil
	}
	appendMaskedMarkupSpellingRegions(ctx, &regions, text, excluded)
	return sortedSpellingRegions(regions)
}

func appendFreeMarkerDeclarationRegions(ctx context.Context, regions *[]spelling.Region, expression string, offset int) {
	command, position := templateIdentifier(expression, 0)
	if command == "" {
		return
	}
	var nameStart, nameEnd int
	switch command {
	case "assign", "local", "global", "macro", "function":
		position = skipTemplateSpaces(expression, position)
		nameStart, nameEnd, position = templateIdentifierRange(expression, position)
	case "list":
		for position < len(expression) && ctx.Err() == nil {
			word, next := templateIdentifier(expression, position)
			if word == "as" {
				nameStart, nameEnd, _ = templateIdentifierRange(expression, next)
				break
			}
			if next == position {
				position++
			} else {
				position = next
			}
		}
	case "foreach":
		nameStart, nameEnd, _ = templateIdentifierRange(expression, position)
	}
	if nameEnd > nameStart && ctx.Err() == nil {
		*regions = append(*regions, spelling.Region{Start: offset + nameStart, End: offset + nameEnd, Kind: spelling.Name})
	}
}

func templateIdentifier(expression string, position int) (string, int) {
	start, end, next := templateIdentifierRange(expression, position)
	if end <= start {
		return "", next
	}
	return expression[start:end], next
}

func templateIdentifierRange(expression string, position int) (int, int, int) {
	position = skipTemplateSpaces(expression, position)
	start := position
	if position >= len(expression) || !templateIdentifierStart(expression[position]) {
		return start, start, position
	}
	position++
	for position < len(expression) && templateIdentifierPart(expression[position]) {
		position++
	}
	return start, position, position
}

func skipTemplateSpaces(expression string, position int) int {
	for position < len(expression) && (expression[position] == ' ' || expression[position] == '\t' || expression[position] == '\r' || expression[position] == '\n') {
		position++
	}
	return position
}

func templateIdentifierStart(value byte) bool {
	return value == '_' || value >= 'A' && value <= 'Z' || value >= 'a' && value <= 'z'
}

func templateIdentifierPart(value byte) bool {
	return templateIdentifierStart(value) || value >= '0' && value <= '9'
}

func jspSpellingRegions(ctx context.Context, text string) []spelling.Region {
	regions := make([]spelling.Region, 0)
	var excluded []spelling.Region
	for offset := 0; offset < len(text) && ctx.Err() == nil; {
		if strings.HasPrefix(text[offset:], "<%--") {
			end := strings.Index(text[offset+4:], "--%>")
			if end < 0 {
				regions = append(regions, spelling.Region{Start: offset, End: len(text), Kind: spelling.Comment})
				excluded = append(excluded, spelling.Region{Start: offset, End: len(text)})
				break
			}
			end += offset + 4 + len("--%>")
			regions = append(regions, spelling.Region{Start: offset, End: end, Kind: spelling.Comment})
			excluded = append(excluded, spelling.Region{Start: offset, End: end})
			offset = end
			continue
		}
		if strings.HasPrefix(text[offset:], "<%") {
			end := strings.Index(text[offset+2:], "%>")
			if end < 0 {
				end = len(text)
			} else {
				end += offset + 2
			}
			codeStart := offset + 2
			mode := byte(0)
			if codeStart < end && strings.ContainsRune("=!@", rune(text[codeStart])) {
				mode = text[codeStart]
				codeStart++
			}
			if codeStart < end {
				appendJSPJavaRegions(ctx, &regions, text[codeStart:end], codeStart, mode)
			}
			excluded = append(excluded, spelling.Region{Start: offset, End: min(end+2, len(text))})
			offset = min(end+2, len(text))
			continue
		}
		if strings.HasPrefix(text[offset:], "${") || strings.HasPrefix(text[offset:], "#{") {
			expressionStart := offset
			closing := templateExpressionEnd(text, offset+2, '}')
			if closing < 0 {
				closing = len(text)
			}
			appendQuotedSpellingRegions(ctx, &regions, text[offset+2:closing], offset+2)
			end := closing
			offset = closing
			if offset < len(text) {
				offset++
				end++
			}
			excluded = append(excluded, spelling.Region{Start: expressionStart, End: end})
			continue
		}
		offset++
	}
	if ctx.Err() != nil {
		return nil
	}
	appendMaskedMarkupSpellingRegions(ctx, &regions, text, excluded)
	return sortedSpellingRegions(regions)
}

func appendJSPJavaRegions(ctx context.Context, regions *[]spelling.Region, source string, offset int, mode byte) {
	var wrapped string
	var contentOffset int
	switch mode {
	case '!':
		wrapped = "class __JSP__ {\n" + source + "\n}"
		contentOffset = len("class __JSP__ {\n")
	case '=':
		prefix := "class __JSP__ { Object __render__() { return ("
		wrapped = prefix + source + "); } }"
		contentOffset = len(prefix)
	default:
		prefix := "class __JSP__ { void __render__() {\n"
		wrapped = prefix + source + "\n} }"
		contentOffset = len(prefix)
	}
	parsed, supported := syntax.SpellingRegions(ctx, "java", wrapped)
	if supported {
		contentEnd := contentOffset + len(source)
		for _, region := range parsed {
			if region.Start < contentOffset || region.End > contentEnd {
				continue
			}
			region.Start += offset - contentOffset
			region.End += offset - contentOffset
			*regions = append(*regions, region)
		}
		if len(parsed) != 0 {
			return
		}
	}
	appendChromaCommentStringRegions(ctx, regions, "java", source, offset)
}

func slintSpellingRegions(ctx context.Context, text string) []spelling.Region {
	var regions []spelling.Region
	for offset := 0; offset < len(text) && ctx.Err() == nil; {
		switch {
		case strings.HasPrefix(text[offset:], "//"):
			end := strings.IndexByte(text[offset+2:], '\n')
			if end < 0 {
				end = len(text)
			} else {
				end += offset + 2
			}
			regions = append(regions, spelling.Region{Start: offset, End: end, Kind: spelling.Comment})
			offset = end
		case strings.HasPrefix(text[offset:], "/*"):
			end := strings.Index(text[offset+2:], "*/")
			if end < 0 {
				regions = append(regions, spelling.Region{Start: offset, End: len(text), Kind: spelling.Comment})
				return regions
			}
			end += offset + 4
			regions = append(regions, spelling.Region{Start: offset, End: end, Kind: spelling.Comment})
			offset = end
		case text[offset] == '"' || text[offset] == '\'':
			end := quotedStringEnd(text, offset)
			regions = append(regions, spelling.Region{Start: offset, End: end, Kind: spelling.String})
			offset = end
		default:
			offset++
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	regions = append(regions, slintDeclarationRegions(ctx, text)...)
	return sortedSpellingRegions(regions)
}

type slintToken struct {
	text       string
	start, end int
	identifier bool
}

func slintDeclarationRegions(ctx context.Context, source string) []spelling.Region {
	tokens := slintTokens(ctx, source)
	var regions []spelling.Region
	add := func(token slintToken) {
		if token.identifier {
			regions = append(regions, spelling.Region{Start: token.start, End: token.end, Kind: spelling.Name})
		}
	}
	for index, token := range tokens {
		if ctx.Err() != nil {
			return nil
		}
		switch token.text {
		case "component", "global", "struct", "enum", "namespace":
			if index+1 < len(tokens) {
				add(tokens[index+1])
			}
		case "function", "callback":
			if index+1 < len(tokens) {
				add(tokens[index+1])
				if index+2 < len(tokens) && tokens[index+2].text == "(" {
					for parameter := index + 3; parameter+1 < len(tokens) && tokens[parameter].text != ")"; parameter++ {
						if tokens[parameter].identifier && tokens[parameter+1].text == ":" {
							add(tokens[parameter])
						}
					}
				}
			}
		case "property":
			name := index + 1
			if name < len(tokens) && tokens[name].text == "<" {
				for name < len(tokens) && tokens[name].text != ">" {
					name++
				}
				if name < len(tokens) {
					name++
				}
			} else if name+1 < len(tokens) && tokens[name].identifier && tokens[name+1].identifier {
				name++
			}
			if name < len(tokens) {
				add(tokens[name])
			}
		case "const", "let", "var":
			if index+1 < len(tokens) {
				add(tokens[index+1])
			}
		}
		if token.identifier && index+1 < len(tokens) && tokens[index+1].text == ":=" {
			add(token)
		}
	}
	return regions
}

func slintTokens(ctx context.Context, source string) []slintToken {
	tokens := make([]slintToken, 0)
	for offset := 0; offset < len(source) && ctx.Err() == nil; {
		if strings.HasPrefix(source[offset:], "//") {
			if end := strings.IndexByte(source[offset+2:], '\n'); end >= 0 {
				offset += end + 2
			} else {
				break
			}
			continue
		}
		if strings.HasPrefix(source[offset:], "/*") {
			if end := strings.Index(source[offset+2:], "*/"); end >= 0 {
				offset += end + 4
			} else {
				break
			}
			continue
		}
		if source[offset] == '"' || source[offset] == '\'' {
			offset = quotedStringEnd(source, offset)
			continue
		}
		start := offset
		r, width := utf8.DecodeRuneInString(source[offset:])
		if unicode.IsSpace(r) {
			offset += width
			continue
		}
		if r == '_' || unicode.IsLetter(r) {
			offset += width
			for offset < len(source) {
				r, width = utf8.DecodeRuneInString(source[offset:])
				if r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
					break
				}
				offset += width
			}
			tokens = append(tokens, slintToken{text: source[start:offset], start: start, end: offset, identifier: true})
			continue
		}
		if strings.HasPrefix(source[offset:], ":=") {
			offset += 2
			tokens = append(tokens, slintToken{text: ":=", start: start, end: offset})
			continue
		}
		offset += width
		tokens = append(tokens, slintToken{text: source[start:offset], start: start, end: offset})
	}
	return tokens
}

func freemarkerOpening(text string, squareSyntax int) (string, int) {
	for _, opening := range []string{"<#--", "[#--", "${", "[=", "</#", "</@", "[/#", "[/@", "<#", "<@", "[#", "[@"} {
		if !strings.HasPrefix(text, opening) {
			continue
		}
		if opening == "[=" && squareSyntax != 1 {
			continue
		}
		if squareSyntax >= 0 && (opening[0] == '[') != (squareSyntax == 1) {
			continue
		}
		return opening, len(opening)
	}
	return "", 0
}

func templateExpressionEnd(text string, start int, closing byte) int {
	quote := byte(0)
	depth := 0
	for offset := start; offset < len(text); offset++ {
		current := text[offset]
		if quote != 0 {
			if current == '\\' {
				offset++
			} else if current == quote {
				quote = 0
			}
			continue
		}
		if current == '"' || current == '\'' {
			quote = current
			continue
		}
		if current == '(' || current == '[' || current == '{' {
			depth++
			continue
		}
		if current == ')' || current == ']' || current == '}' {
			if depth == 0 && current == closing {
				return offset
			}
			if depth > 0 {
				depth--
			}
			continue
		}
		if depth == 0 && current == closing {
			return offset
		}
	}
	return -1
}

func quotedStringEnd(text string, start int) int {
	quote := text[start]
	for offset := start + 1; offset < len(text); offset++ {
		if text[offset] == '\\' {
			offset++
		} else if text[offset] == quote {
			return offset + 1
		}
	}
	return len(text)
}

func appendMaskedMarkupSpellingRegions(ctx context.Context, regions *[]spelling.Region, text string, excluded []spelling.Region) {
	if text == "" || ctx.Err() != nil {
		return
	}
	masked := []byte(text)
	for _, region := range excluded {
		for offset := region.Start; offset < region.End; offset++ {
			if masked[offset] != '\n' && masked[offset] != '\r' {
				masked[offset] = ' '
			}
		}
	}
	var markup []spelling.Region
	appendChromaCommentStringRegions(ctx, &markup, "html", string(masked), 0)
	for _, region := range markup {
		appendMarkupOutsideTemplate(regions, region, excluded)
	}
}

func appendMarkupOutsideTemplate(regions *[]spelling.Region, markup spelling.Region, excluded []spelling.Region) {
	position := markup.Start
	for _, hidden := range excluded {
		if hidden.End <= position || hidden.Start >= markup.End {
			continue
		}
		if hidden.Start > position {
			*regions = append(*regions, spelling.Region{Start: position, End: hidden.Start, Kind: markup.Kind})
		}
		position = max(position, hidden.End)
		if position >= markup.End {
			return
		}
	}
	if position < markup.End {
		*regions = append(*regions, spelling.Region{Start: position, End: markup.End, Kind: markup.Kind})
	}
}

func appendChromaCommentStringRegions(ctx context.Context, regions *[]spelling.Region, language, text string, offset int) {
	lexer := lexers.Get(language)
	if lexer == nil || ctx.Err() != nil {
		return
	}
	iterator, err := lexer.Tokenise(&chroma.TokeniseOptions{State: "root"}, text)
	if err != nil {
		return
	}
	position := 0
	for item := iterator(); item != chroma.EOF && ctx.Err() == nil; item = iterator() {
		end := position + len(item.Value)
		if end > len(text) || text[position:end] != item.Value {
			return
		}
		if item.Type.InCategory(chroma.Comment) {
			*regions = append(*regions, spelling.Region{Start: offset + position, End: offset + end, Kind: spelling.Comment})
		} else if item.Type.InSubCategory(chroma.LiteralString) {
			*regions = append(*regions, spelling.Region{Start: offset + position, End: offset + end, Kind: spelling.String})
		}
		position = end
	}
}

func appendQuotedSpellingRegions(ctx context.Context, regions *[]spelling.Region, text string, offset int) {
	for position := 0; position < len(text) && ctx.Err() == nil; {
		if text[position] != '"' && text[position] != '\'' {
			position++
			continue
		}
		end := quotedStringEnd(text, position)
		*regions = append(*regions, spelling.Region{Start: offset + position, End: offset + end, Kind: spelling.String})
		position = end
	}
}

func sortedSpellingRegions(regions []spelling.Region) []spelling.Region {
	slices.SortFunc(regions, func(a, b spelling.Region) int {
		if a.Start != b.Start {
			return a.Start - b.Start
		}
		return b.End - a.End
	})
	result := regions[:0]
	for _, region := range regions {
		if region.Start < 0 || region.End <= region.Start || len(result) > 0 && region.Start < result[len(result)-1].End {
			continue
		}
		result = append(result, region)
	}
	return result
}
