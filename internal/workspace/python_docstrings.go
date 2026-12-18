package workspace

import (
	"regexp"
	"slices"
	"strings"
)

// PythonDocstringFormat names one of the supported Python docstring styles.
type PythonDocstringFormat string

const (
	PythonDocstringPlain    PythonDocstringFormat = "Plain"
	PythonDocstringReST     PythonDocstringFormat = "reStructuredText"
	PythonDocstringGoogle   PythonDocstringFormat = "Google"
	PythonDocstringNumPy    PythonDocstringFormat = "NumPy"
	PythonDocstringEpytext  PythonDocstringFormat = "Epytext"
)

// AllPythonDocstringFormats lists the supported docstring formats in Settings order.
var AllPythonDocstringFormats = []PythonDocstringFormat{
	PythonDocstringPlain,
	PythonDocstringReST,
	PythonDocstringGoogle,
	PythonDocstringNumPy,
	PythonDocstringEpytext,
}

// NormalizePythonDocstringFormat returns a canonical docstring format name.
func NormalizePythonDocstringFormat(value string) PythonDocstringFormat {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "plain":
		return PythonDocstringPlain
	case "restructuredtext", "rest", "rst":
		return PythonDocstringReST
	case "google":
		return PythonDocstringGoogle
	case "numpy":
		return PythonDocstringNumPy
	case "epytext":
		return PythonDocstringEpytext
	default:
		return PythonDocstringReST
	}
}

// PythonDocstringOptions configures stub generation.
type PythonDocstringOptions struct {
	Format                 PythonDocstringFormat
	InsertTypePlaceholders bool
	AnalyzeDocstrings      bool
}

// PythonParam describes a parsed Python function parameter.
type PythonParam struct {
	Name    string
	Type    string
	Default string
	Star    string // "", "*", or "**"
}

// PythonDeclarationInfo holds signature & body metadata extracted for docstring generation.
type PythonDeclarationInfo struct {
	Name            string
	IsClass         bool
	Params          []PythonParam
	ReturnType      string
	HasReturnValue  bool
	Raises          []string
	HeaderStart     int
	HeaderEnd       int // byte offset right after the ':' of def/class header
	DeclIndent      string
	BodyIndent      string
	HasExistingDocs bool
}

var (
	pyDefHeaderRe   = regexp.MustCompile(`^([ \t]*)(?:async[ \t]+)?def[ \t]+([A-Za-z_][A-Za-z0-9_]*)[ \t]*\(`)
	pyClassHeaderRe = regexp.MustCompile(`^([ \t]*)class[ \t]+([A-Za-z_][A-Za-z0-9_]*)\b`)
	pyRaiseRe       = regexp.MustCompile(`^[ \t]*raise[ \t]+([A-Za-z_][A-Za-z0-9_.]*)`)
)

// PythonDocstringStubForTrigger generates a docstring stub when the user presses
// Enter after typing `"""` or `'''` inside a Python function/class or module.
func PythonDocstringStubForTrigger(source string, offset int, opts PythonDocstringOptions) (start, end int, replacement string, caretRel int, ok bool) {
	if offset < 0 || offset > len(source) {
		return 0, 0, "", 0, false
	}
	lineStart := strings.LastIndexByte(source[:offset], '\n') + 1
	lineEnd := len(source)
	if nl := strings.IndexByte(source[offset:], '\n'); nl >= 0 {
		lineEnd = offset + nl
	}
	before := source[lineStart:offset]
	after := source[offset:lineEnd]
	quote := strings.TrimSpace(before)
	if quote != `"""` && quote != `'''` {
		return 0, 0, "", 0, false
	}
	trimmedAfter := strings.TrimSpace(after)
	if trimmedAfter != "" && trimmedAfter != quote {
		return 0, 0, "", 0, false
	}
	next := strings.TrimLeft(source[lineEnd:], "\n \t\r")
	if strings.HasPrefix(next, quote) {
		return 0, 0, "", 0, false
	}
	indent := leadingWhitespace(before)

	var info PythonDeclarationInfo
	var hasDecl bool
	if opts.AnalyzeDocstrings {
		info, hasDecl = findEnclosingPythonDeclForDocstringLine(source, lineStart, indent)
	}
	body, caret := formatDocstringBody(info, hasDecl, indent, quote, opts)
	return offset, lineEnd, body, caret, true
}

// PythonDocstringStubForDeclaration generates a full docstring block to insert
// directly below the enclosing `def` / `async def` / `class` declaration at offset.
func PythonDocstringStubForDeclaration(source string, offset int, opts PythonDocstringOptions) (insertAt int, replacement string, caretRel int, ok bool) {
	info, found := FindPythonDeclarationAt(source, offset)
	if !found || info.HasExistingDocs {
		return 0, "", 0, false
	}
	insertAt = info.HeaderEnd
	// Advance to end of the header line (past trailing comment/spaces, before '\n').
	if nl := strings.IndexByte(source[insertAt:], '\n'); nl >= 0 {
		insertAt += nl
	} else {
		insertAt = len(source)
	}
	indent := info.BodyIndent
	if indent == "" {
		indent = info.DeclIndent + "    "
	}
	quote := `"""`
	prefix := "\n" + indent + quote
	body, caret := formatDocstringBody(info, opts.AnalyzeDocstrings, indent, quote, opts)
	return insertAt, prefix + body, len(prefix) + caret, true
}

// FormatPythonDocstring renders a complete triple-quoted docstring for info and opts.
func FormatPythonDocstring(info PythonDeclarationInfo, indent, quote string, opts PythonDocstringOptions) (string, int) {
	if quote == "" {
		quote = `"""`
	}
	prefix := indent + quote
	body, caret := formatDocstringBody(info, true, indent, quote, opts)
	return prefix + body, len(prefix) + caret
}

func formatDocstringBody(info PythonDeclarationInfo, analyze bool, indent, quote string, opts PythonDocstringOptions) (string, int) {
	format := NormalizePythonDocstringFormat(string(opts.Format))
	summaryLine := "\n" + indent
	caret := len(summaryLine)

	if !analyze || format == PythonDocstringPlain || info.IsClass {
		return summaryLine + "\n" + indent + quote, caret
	}

	params := visibleDocstringParams(info.Params)
	hasReturn := info.HasReturnValue || (info.ReturnType != "" && info.ReturnType != "None")
	raises := info.Raises

	if len(params) == 0 && !hasReturn && len(raises) == 0 {
		return summaryLine + "\n" + indent + quote, caret
	}

	var b strings.Builder
	b.WriteString(summaryLine)

	switch format {
	case PythonDocstringReST:
		b.WriteString("\n")
		for _, p := range params {
			b.WriteString("\n" + indent + ":param " + p.Name + ": ")
			if opts.InsertTypePlaceholders || p.Type != "" {
				typ := p.Type
				if typ == "" {
					typ = ""
				}
				if typ != "" {
					b.WriteString("\n" + indent + ":type " + p.Name + ": " + typ)
				} else if opts.InsertTypePlaceholders {
					b.WriteString("\n" + indent + ":type " + p.Name + ": ")
				}
			}
		}
		if hasReturn {
			b.WriteString("\n" + indent + ":return: ")
			if info.ReturnType != "" {
				b.WriteString("\n" + indent + ":rtype: " + info.ReturnType)
			} else if opts.InsertTypePlaceholders {
				b.WriteString("\n" + indent + ":rtype: ")
			}
		}
		for _, exc := range raises {
			b.WriteString("\n" + indent + ":raises " + exc + ": ")
		}

	case PythonDocstringEpytext:
		b.WriteString("\n")
		for _, p := range params {
			b.WriteString("\n" + indent + "@param " + p.Name + ": ")
			if p.Type != "" {
				b.WriteString("\n" + indent + "@type " + p.Name + ": " + p.Type)
			} else if opts.InsertTypePlaceholders {
				b.WriteString("\n" + indent + "@type " + p.Name + ": ")
			}
		}
		if hasReturn {
			b.WriteString("\n" + indent + "@return: ")
			if info.ReturnType != "" {
				b.WriteString("\n" + indent + "@rtype: " + info.ReturnType)
			} else if opts.InsertTypePlaceholders {
				b.WriteString("\n" + indent + "@rtype: ")
			}
		}
		for _, exc := range raises {
			b.WriteString("\n" + indent + "@raise " + exc + ": ")
		}

	case PythonDocstringGoogle:
		inner := indent + "    "
		if len(params) > 0 {
			b.WriteString("\n\n" + indent + "Args:")
			for _, p := range params {
				if p.Type != "" {
					b.WriteString("\n" + inner + p.Name + " (" + p.Type + "): ")
				} else if opts.InsertTypePlaceholders {
					b.WriteString("\n" + inner + p.Name + " (Any): ")
				} else {
					b.WriteString("\n" + inner + p.Name + ": ")
				}
			}
		}
		if hasReturn {
			b.WriteString("\n\n" + indent + "Returns:")
			if info.ReturnType != "" {
				b.WriteString("\n" + inner + info.ReturnType + ": ")
			} else if opts.InsertTypePlaceholders {
				b.WriteString("\n" + inner + "Any: ")
			} else {
				b.WriteString("\n" + inner)
			}
		}
		if len(raises) > 0 {
			b.WriteString("\n\n" + indent + "Raises:")
			for _, exc := range raises {
				b.WriteString("\n" + inner + exc + ": ")
			}
		}

	case PythonDocstringNumPy:
		if len(params) > 0 {
			b.WriteString("\n\n" + indent + "Parameters\n" + indent + "----------")
			for _, p := range params {
				if p.Type != "" {
					b.WriteString("\n" + indent + p.Name + " : " + p.Type)
				} else if opts.InsertTypePlaceholders {
					b.WriteString("\n" + indent + p.Name + " : Any")
				} else {
					b.WriteString("\n" + indent + p.Name)
				}
				b.WriteString("\n" + indent + "    ")
			}
		}
		if hasReturn {
			b.WriteString("\n\n" + indent + "Returns\n" + indent + "-------")
			if info.ReturnType != "" {
				b.WriteString("\n" + indent + info.ReturnType)
			} else if opts.InsertTypePlaceholders {
				b.WriteString("\n" + indent + "Any")
			}
			b.WriteString("\n" + indent + "    ")
		}
		if len(raises) > 0 {
			b.WriteString("\n\n" + indent + "Raises\n" + indent + "------")
			for _, exc := range raises {
				b.WriteString("\n" + indent + exc + "\n" + indent + "    ")
			}
		}
	}

	b.WriteString("\n" + indent + quote)
	return b.String(), caret
}

func visibleDocstringParams(params []PythonParam) []PythonParam {
	var out []PythonParam
	for i, p := range params {
		if i == 0 && (p.Name == "self" || p.Name == "cls") && p.Star == "" {
			continue
		}
		if p.Name == "" || p.Name == "/" || p.Name == "*" {
			continue
		}
		out = append(out, p)
	}
	return out
}

func findEnclosingPythonDeclForDocstringLine(source string, docLineStart int, docIndent string) (PythonDeclarationInfo, bool) {
	// Walk backwards over preceding non-empty lines to find a def/class header
	// whose indent is strictly smaller than docIndent and whose body starts right at docLineStart.
	pos := docLineStart
	for pos > 0 {
		prevEnd := pos - 1
		prevStart := strings.LastIndexByte(source[:prevEnd], '\n') + 1
		line := strings.TrimRight(source[prevStart:prevEnd], "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			pos = prevStart
			continue
		}
		// Find the start of the def/class header that ends on or before prevEnd.
		info, ok := parsePythonDeclEndingNear(source, prevStart, prevEnd, docLineStart)
		if ok && indentWidth(info.DeclIndent) < indentWidth(docIndent) {
			return info, true
		}
		return PythonDeclarationInfo{}, false
	}
	return PythonDeclarationInfo{}, false
}

// FindPythonDeclarationAt locates the Python def/async def/class declaration at or
// immediately enclosing offset.
func FindPythonDeclarationAt(source string, offset int) (PythonDeclarationInfo, bool) {
	if offset < 0 || offset > len(source) {
		return PythonDeclarationInfo{}, false
	}
	lineStart := strings.LastIndexByte(source[:offset], '\n') + 1
	lineEnd := len(source)
	if nl := strings.IndexByte(source[offset:], '\n'); nl >= 0 {
		lineEnd = offset + nl
	}
	// Try current line and scan upwards up to 12 lines for a multi-line signature.
	pos := lineStart
	for steps := 0; steps < 12; steps++ {
		end := lineEnd
		if steps > 0 {
			end = len(source)
			if nl := strings.IndexByte(source[pos:], '\n'); nl >= 0 {
				end = pos + nl
			}
		}
		line := strings.TrimRight(source[pos:end], "\r")
		if pyDefHeaderRe.MatchString(line) || pyClassHeaderRe.MatchString(line) {
			if info, ok := parsePythonDeclFromHeaderStart(source, pos, -1); ok {
				if offset >= info.HeaderStart && offset <= info.HeaderEnd+1 {
					return info, true
				}
			}
			break
		}
		if pos == 0 {
			break
		}
		prevEnd := pos - 1
		pos = strings.LastIndexByte(source[:prevEnd], '\n') + 1
	}
	return PythonDeclarationInfo{}, false
}

func parsePythonDeclEndingNear(source string, lastLineStart, lastLineEnd, docLineStart int) (PythonDeclarationInfo, bool) {
	pos := lastLineStart
	for steps := 0; steps < 20; steps++ {
		end := lastLineEnd
		if steps > 0 {
			end = len(source)
			if nl := strings.IndexByte(source[pos:], '\n'); nl >= 0 {
				end = pos + nl
			}
		}
		line := strings.TrimRight(source[pos:end], "\r")
		if pyDefHeaderRe.MatchString(line) || pyClassHeaderRe.MatchString(line) {
			info, ok := parsePythonDeclFromHeaderStart(source, pos, docLineStart)
			if ok && info.HeaderEnd <= docLineStart {
				return info, true
			}
			return PythonDeclarationInfo{}, false
		}
		if pos == 0 {
			break
		}
		prevEnd := pos - 1
		pos = strings.LastIndexByte(source[:prevEnd], '\n') + 1
	}
	return PythonDeclarationInfo{}, false
}

func parsePythonDeclFromHeaderStart(source string, headerStart, ignoreDocLineStart int) (PythonDeclarationInfo, bool) {
	lineEnd := len(source)
	if nl := strings.IndexByte(source[headerStart:], '\n'); nl >= 0 {
		lineEnd = headerStart + nl
	}
	firstLine := strings.TrimRight(source[headerStart:lineEnd], "\r")

	if m := pyClassHeaderRe.FindStringSubmatch(firstLine); m != nil {
		colon := findHeaderColon(source, headerStart)
		if colon < 0 {
			return PythonDeclarationInfo{}, false
		}
		info := PythonDeclarationInfo{
			Name:        m[2],
			IsClass:     true,
			HeaderStart: headerStart,
			HeaderEnd:   colon + 1,
			DeclIndent:  m[1],
		}
		analyzePythonBody(source, &info, ignoreDocLineStart)
		return info, true
	}

	m := pyDefHeaderRe.FindStringSubmatch(firstLine)
	if m == nil {
		return PythonDeclarationInfo{}, false
	}
	openParen := headerStart + strings.IndexByte(firstLine, '(')
	closeParen := findMatchingParen(source, openParen)
	if closeParen < 0 {
		return PythonDeclarationInfo{}, false
	}
	colon := findHeaderColon(source, closeParen+1)
	if colon < 0 {
		return PythonDeclarationInfo{}, false
	}

	paramsRaw := source[openParen+1 : closeParen]
	params := parsePythonParamList(paramsRaw)
	retRaw := strings.TrimSpace(source[closeParen+1 : colon])
	retType := ""
	if strings.HasPrefix(retRaw, "->") {
		retType = strings.TrimSpace(strings.TrimPrefix(retRaw, "->"))
	}

	info := PythonDeclarationInfo{
		Name:        m[2],
		Params:      params,
		ReturnType:  retType,
		HeaderStart: headerStart,
		HeaderEnd:   colon + 1,
		DeclIndent:  m[1],
	}
	analyzePythonBody(source, &info, ignoreDocLineStart)
	return info, true
}

func findMatchingParen(source string, openAt int) int {
	depth := 0
	var quote byte
	inComment := false
	for i := openAt; i < len(source); i++ {
		c := source[i]
		if inComment {
			if c == '\n' {
				inComment = false
			}
			continue
		}
		if quote != 0 {
			if c == '\\' && i+1 < len(source) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '#':
			inComment = true
		case '"', '\'':
			quote = c
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func findHeaderColon(source string, from int) int {
	depth := 0
	var quote byte
	inComment := false
	for i := from; i < len(source); i++ {
		c := source[i]
		if inComment {
			if c == '\n' {
				inComment = false
			}
			continue
		}
		if quote != 0 {
			if c == '\\' && i+1 < len(source) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '#':
			inComment = true
		case '"', '\'':
			quote = c
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth > 0 {
				depth--
			}
		case ':':
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func parsePythonParamList(raw string) []PythonParam {
	parts := splitTopLevel(raw, ',')
	var out []PythonParam
	for _, part := range parts {
		part = stripPythonComments(part)
		part = strings.TrimSpace(part)
		if part == "" || part == "/" || part == "*" {
			continue
		}
		var p PythonParam
		if strings.HasPrefix(part, "**") {
			p.Star = "**"
			part = strings.TrimSpace(part[2:])
		} else if strings.HasPrefix(part, "*") {
			p.Star = "*"
			part = strings.TrimSpace(part[1:])
		}
		// Split default value at top-level '='
		if eq := indexTopLevel(part, '='); eq >= 0 {
			p.Default = strings.TrimSpace(part[eq+1:])
			part = strings.TrimSpace(part[:eq])
		}
		// Split type annotation at top-level ':'
		if col := indexTopLevel(part, ':'); col >= 0 {
			p.Type = strings.TrimSpace(part[col+1:])
			part = strings.TrimSpace(part[:col])
		}
		p.Name = strings.TrimSpace(part)
		if p.Name != "" {
			out = append(out, p)
		}
	}
	return out
}

func stripPythonComments(s string) string {
	var out strings.Builder
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			out.WriteByte(c)
			if c == '\\' && i+1 < len(s) {
				i++
				out.WriteByte(s[i])
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '#' {
			for i < len(s) && s[i] != '\n' {
				i++
			}
			if i < len(s) {
				out.WriteByte('\n')
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
		}
		out.WriteByte(c)
	}
	return out.String()
}

func splitTopLevel(s string, sep byte) []string {
	var parts []string
	depth := 0
	var quote byte
	start := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth > 0 {
				depth--
			}
		default:
			if c == sep && depth == 0 {
				parts = append(parts, s[start:i])
				start = i + 1
			}
		}
	}
	parts = append(parts, s[start:])
	return parts
}

func indexTopLevel(s string, ch byte) int {
	depth := 0
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth > 0 {
				depth--
			}
		default:
			if c == ch && depth == 0 {
				return i
			}
		}
	}
	return -1
}

func analyzePythonBody(source string, info *PythonDeclarationInfo, ignoreDocLineStart int) {
	// Advance to first line after the header line.
	nl := strings.IndexByte(source[info.HeaderEnd:], '\n')
	if nl < 0 {
		return
	}
	pos := info.HeaderEnd + nl + 1
	declIndent := indentWidth(info.DeclIndent)
	firstStmtSeen := false

	for pos < len(source) {
		lineStart := pos
		lineEnd := len(source)
		if next := strings.IndexByte(source[pos:], '\n'); next >= 0 {
			lineEnd = pos + next
			pos = lineEnd + 1
		} else {
			pos = len(source)
		}
		line := strings.TrimRight(source[lineStart:lineEnd], "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		lineIndent := leadingWhitespace(line)
		w := indentWidth(lineIndent)
		if w <= declIndent {
			break
		}
		if info.BodyIndent == "" {
			info.BodyIndent = lineIndent
		}
		if !firstStmtSeen {
			firstStmtSeen = true
			if lineStart != ignoreDocLineStart && (strings.HasPrefix(trimmed, `"""`) || strings.HasPrefix(trimmed, `'''`)) {
				info.HasExistingDocs = true
			}
		}
		// Skip nested def/class bodies when checking returns & raises.
		if pyDefHeaderRe.MatchString(line) || pyClassHeaderRe.MatchString(line) {
			nestedIndent := w
			for pos < len(source) {
				nEnd := len(source)
				if next := strings.IndexByte(source[pos:], '\n'); next >= 0 {
					nEnd = pos + next
				}
				nLine := strings.TrimRight(source[pos:nEnd], "\r")
				nTrim := strings.TrimSpace(nLine)
				if nTrim != "" && !strings.HasPrefix(nTrim, "#") && indentWidth(leadingWhitespace(nLine)) <= nestedIndent {
					break
				}
				if nEnd < len(source) {
					pos = nEnd + 1
				} else {
					pos = len(source)
				}
			}
			continue
		}
		if strings.HasPrefix(trimmed, "return ") || (strings.HasPrefix(trimmed, "return\t")) {
			val := strings.TrimSpace(trimmed[len("return"):])
			if val != "" && val != "None" {
				info.HasReturnValue = true
			}
		}
		if strings.HasPrefix(trimmed, "yield ") || strings.HasPrefix(trimmed, "yield\t") {
			info.HasReturnValue = true
		}
		if rm := pyRaiseRe.FindStringSubmatch(line); rm != nil {
			exc := rm[1]
			if exc != "" && !slices.Contains(info.Raises, exc) {
				info.Raises = append(info.Raises, exc)
			}
		}
	}
}

func leadingWhitespace(s string) string {
	i := 0
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return s[:i]
}

func indentWidth(ws string) int {
	w := 0
	for i := 0; i < len(ws); i++ {
		if ws[i] == '\t' {
			w += 4
		} else {
			w++
		}
	}
	return w
}
