package workspace

import (
	"regexp"
	"strings"
)

// JSDocParam describes a parsed JS/TS function parameter for JSDoc generation.
type JSDocParam struct {
	Name     string
	Type     string
	Optional bool
	Rest     bool
}

// JSFunctionSignature holds parsed signature metadata for JSDoc stub generation.
type JSFunctionSignature struct {
	Name           string
	Params         []JSDocParam
	ReturnType     string
	HasReturnValue bool
	LineStart      int
	Indent         string
}

var (
	jsFuncDeclRe = regexp.MustCompile(`^([ \t]*)(?:export\s+(?:default\s+)?)?(?:async\s+)?function\*?\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*(?:<[^>]*>)?\s*\(`)
	jsArrowVarRe = regexp.MustCompile(`^([ \t]*)(?:export\s+)?(?:const|let|var)\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*(?::[^=]+)?=\s*(?:async\s+)?(?:<[^>]*>)?\s*\(`)
	jsMethodRe   = regexp.MustCompile(`^([ \t]*)(?:(?:public|private|protected|static|readonly|override|async|get|set)\s+)*([A-Za-z_$#][A-Za-z0-9_$]*)\s*(?:<[^>]*>)?\s*\(`)
)

// JSDocStubForTrigger generates a JSDoc `@param` / `@returns` block when the user
// presses Enter right after typing `/**` directly above a JS/TS function or method.
func JSDocStubForTrigger(source string, offset int, isTypeScript bool) (start, end int, replacement string, caretRel int, ok bool) {
	if offset < 0 || offset > len(source) {
		return 0, 0, "", 0, false
	}
	lineStart := strings.LastIndexByte(source[:offset], '\n') + 1
	lineEnd := len(source)
	if nl := strings.IndexByte(source[offset:], '\n'); nl >= 0 {
		lineEnd = offset + nl
	}
	before := source[lineStart:offset]
	after := strings.TrimSpace(source[offset:lineEnd])
	if strings.TrimSpace(before) != "/**" {
		return 0, 0, "", 0, false
	}
	if after != "" && after != "*/" {
		return 0, 0, "", 0, false
	}
	indent := leadingWhitespace(before)

	// Find the next non-empty line below the `/**` trigger.
	nextStart := lineEnd
	if nextStart < len(source) && source[nextStart] == '\n' {
		nextStart++
	}
	sig, found := parseJSFunctionAtOrBelow(source, nextStart)
	body, caret := formatJSDocBody(sig, found, indent, isTypeScript)
	return offset, lineEnd, body, caret, true
}

// JSDocStubForDeclaration generates a complete `/** ... */` JSDoc comment to insert
// directly above the JS/TS function or method at offset.
func JSDocStubForDeclaration(source string, offset int, isTypeScript bool) (insertAt int, replacement string, caretRel int, ok bool) {
	if offset < 0 || offset > len(source) {
		return 0, "", 0, false
	}
	lineStart := strings.LastIndexByte(source[:offset], '\n') + 1
	sig, found := parseJSFunctionAtOrBelow(source, lineStart)
	if !found {
		return 0, "", 0, false
	}
	// Do not duplicate an existing JSDoc right above the declaration.
	if hasPrecedingJSDoc(source, sig.LineStart) {
		return 0, "", 0, false
	}
	prefix := sig.Indent + "/**"
	body, caret := formatJSDocBody(sig, true, sig.Indent, isTypeScript)
	full := prefix + body + "\n"
	return sig.LineStart, full, len(prefix) + caret, true
}

func hasPrecedingJSDoc(source string, declLineStart int) bool {
	if declLineStart <= 0 {
		return false
	}
	prevEnd := declLineStart - 1
	for prevEnd > 0 {
		prevStart := strings.LastIndexByte(source[:prevEnd], '\n') + 1
		trimmed := strings.TrimSpace(source[prevStart:prevEnd])
		if trimmed == "" || strings.HasPrefix(trimmed, "@") {
			if prevStart == 0 {
				return false
			}
			prevEnd = prevStart - 1
			continue
		}
		return strings.HasSuffix(trimmed, "*/")
	}
	return false
}

func formatJSDocBody(sig JSFunctionSignature, hasSig bool, indent string, isTypeScript bool) (string, int) {
	summary := "\n" + indent + " * "
	caret := len(summary)
	if !hasSig {
		return summary + "\n" + indent + " */", caret
	}

	var b strings.Builder
	b.WriteString(summary)
	hasReturn := sig.HasReturnValue || (sig.ReturnType != "" && sig.ReturnType != "void" && sig.ReturnType != "Promise<void>")
	if len(sig.Params) > 0 || hasReturn {
		b.WriteString("\n" + indent + " *")
	}
	for _, p := range sig.Params {
		b.WriteString("\n" + indent + " * @param ")
		if !isTypeScript {
			typ := p.Type
			if typ == "" {
				typ = "*"
			}
			b.WriteString("{" + typ + "} ")
		}
		if p.Optional {
			b.WriteString("[" + p.Name + "] ")
		} else {
			b.WriteString(p.Name + " ")
		}
	}
	if hasReturn {
		b.WriteString("\n" + indent + " * @returns ")
		if !isTypeScript && sig.ReturnType != "" {
			b.WriteString("{" + sig.ReturnType + "} ")
		}
	}
	b.WriteString("\n" + indent + " */")
	return b.String(), caret
}

func parseJSFunctionAtOrBelow(source string, startOff int) (JSFunctionSignature, bool) {
	pos := startOff
	for steps := 0; steps < 6 && pos < len(source); steps++ {
		lineEnd := len(source)
		if nl := strings.IndexByte(source[pos:], '\n'); nl >= 0 {
			lineEnd = pos + nl
		}
		line := strings.TrimRight(source[pos:lineEnd], "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "@") || strings.HasPrefix(trimmed, "//") {
			pos = lineEnd + 1
			continue
		}
		if sig, ok := parseJSFunctionHeader(source, pos, line); ok {
			return sig, true
		}
		break
	}
	return JSFunctionSignature{}, false
}

func parseJSFunctionHeader(source string, lineStart int, firstLine string) (JSFunctionSignature, bool) {
	var indent, name string
	if m := jsFuncDeclRe.FindStringSubmatch(firstLine); m != nil {
		indent, name = m[1], m[2]
	} else if m := jsArrowVarRe.FindStringSubmatch(firstLine); m != nil {
		indent, name = m[1], m[2]
	} else if m := jsMethodRe.FindStringSubmatch(firstLine); m != nil {
		kw := m[2]
		switch kw {
		case "if", "for", "while", "switch", "catch", "return", "typeof", "new":
			return JSFunctionSignature{}, false
		}
		indent, name = m[1], kw
	} else {
		return JSFunctionSignature{}, false
	}

	openRel := strings.IndexByte(firstLine, '(')
	if openRel < 0 {
		return JSFunctionSignature{}, false
	}
	openParen := lineStart + openRel
	closeParen := findMatchingParen(source, openParen)
	if closeParen < 0 {
		return JSFunctionSignature{}, false
	}
	params := parseJSParamList(source[openParen+1 : closeParen])

	// Scan after ')' for optional return type `: ReturnType` before `{` or `=>`.
	afterParen := source[closeParen+1:]
	retType := ""
	bodyStart := -1
	scanLimit := min(len(afterParen), 240)
	chunk := afterParen[:scanLimit]
	arrowIdx := strings.Index(chunk, "=>")
	braceIdx := strings.IndexByte(chunk, '{')
	headerEndRel := -1
	if arrowIdx >= 0 && (braceIdx < 0 || arrowIdx < braceIdx) {
		headerEndRel = arrowIdx
		bodyStart = closeParen + 1 + arrowIdx + 2
	} else if braceIdx >= 0 {
		headerEndRel = braceIdx
		bodyStart = closeParen + 1 + braceIdx
	}
	if headerEndRel > 0 {
		retChunk := strings.TrimSpace(chunk[:headerEndRel])
		if strings.HasPrefix(retChunk, ":") {
			retType = strings.TrimSpace(retChunk[1:])
		}
	}

	hasReturn := false
	if name != "constructor" && bodyStart > 0 && bodyStart < len(source) {
		if arrowIdx >= 0 && (braceIdx < 0 || arrowIdx < braceIdx) {
			// Expression-bodied arrow function: `() => expr` always returns a value unless block.
			restBody := strings.TrimSpace(source[bodyStart:])
			if !strings.HasPrefix(restBody, "{") {
				hasReturn = true
			} else {
				hasReturn = jsBodyHasReturnValue(source, bodyStart+strings.IndexByte(source[bodyStart:], '{'))
			}
		} else if braceIdx >= 0 {
			hasReturn = jsBodyHasReturnValue(source, bodyStart)
		}
	}

	return JSFunctionSignature{
		Name:           name,
		Params:         params,
		ReturnType:     retType,
		HasReturnValue: hasReturn,
		LineStart:      lineStart,
		Indent:         indent,
	}, true
}

func parseJSParamList(raw string) []JSDocParam {
	parts := splitTopLevel(raw, ',')
	var out []JSDocParam
	destructuredIdx := 0
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		// Strip TypeScript parameter visibility modifiers (public/private/protected/readonly).
		for _, mod := range []string{"public ", "private ", "protected ", "readonly "} {
			part = strings.TrimSpace(strings.TrimPrefix(part, mod))
		}
		var p JSDocParam
		if strings.HasPrefix(part, "...") {
			p.Rest = true
			part = strings.TrimSpace(part[3:])
		}
		if eq := indexTopLevel(part, '='); eq >= 0 {
			p.Optional = true
			part = strings.TrimSpace(part[:eq])
		}
		if col := indexTopLevel(part, ':'); col >= 0 {
			p.Type = strings.TrimSpace(part[col+1:])
			part = strings.TrimSpace(part[:col])
		}
		if strings.HasSuffix(part, "?") {
			p.Optional = true
			part = strings.TrimSpace(strings.TrimSuffix(part, "?"))
		}
		if strings.HasPrefix(part, "{") || strings.HasPrefix(part, "[") {
			destructuredIdx++
			if destructuredIdx == 1 {
				p.Name = "options"
			} else {
				p.Name = "options" + string(rune('0'+destructuredIdx))
			}
		} else {
			p.Name = strings.TrimSpace(part)
		}
		if p.Name != "" && p.Name != "this" {
			out = append(out, p)
		}
	}
	return out
}

var reJSDocReturn = regexp.MustCompile(`\breturn\s+[^;\r\n}]`)

func jsBodyHasReturnValue(source string, openBrace int) bool {
	if openBrace < 0 || openBrace >= len(source) || source[openBrace] != '{' {
		return false
	}
	closeBrace := findMatchingJSBrace(source, openBrace)
	if closeBrace < 0 {
		closeBrace = min(len(source), openBrace+2048)
	}
	body := source[openBrace+1 : closeBrace]
	return reJSDocReturn.FindStringIndex(body) != nil
}
