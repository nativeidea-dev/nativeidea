package workspace

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// RearrangeCode reorganizes imports and top-level declarations according to
// clean language-specific ordering rules while preserving comments and semantics.
// If the source cannot be safely rearranged or is already ordered, it returns text unchanged.
func RearrangeCode(path, language, text string) string {
	if strings.TrimSpace(text) == "" {
		return text
	}
	lang := strings.ToLower(strings.TrimSpace(language))
	if lang == "" {
		lang = inferRearrangeLanguage(path)
	}
	switch lang {
	case "go":
		return rearrangeGo(text)
	case "python":
		return rearrangePython(text)
	case "javascript", "javascriptreact", "typescript", "typescriptreact":
		return rearrangeJSOrTS(text)
	case "rust":
		return rearrangeRustUses(text)
	case "java", "kotlin":
		return rearrangeJavaImports(text)
	case "c", "cpp", "objective-c", "objective-cpp":
		return rearrangeCIncludes(text)
	case "json":
		return rearrangeJSON(text)
	default:
		return text
	}
}

func inferRearrangeLanguage(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".go":
		return "go"
	case ".py", ".pyi":
		return "python"
	case ".js", ".mjs", ".cjs", ".jsx":
		return "javascript"
	case ".ts", ".mts", ".cts", ".tsx":
		return "typescript"
	case ".rs":
		return "rust"
	case ".java":
		return "java"
	case ".kt", ".kts":
		return "kotlin"
	case ".c", ".h":
		return "c"
	case ".cc", ".cpp", ".cxx", ".hpp", ".hh":
		return "cpp"
	case ".json":
		return "json"
	default:
		return ""
	}
}

// rearrangeGo orders Go top-level declarations into canonical groups:
// imports -> const -> var -> type -> init -> exported funcs/methods -> unexported funcs/methods,
// preserving leading doc comments and formatting with go/format.
func rearrangeGo(text string) string {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "source.go", text, parser.ParseComments)
	if err != nil || len(file.Decls) <= 1 {
		return text
	}

	type declEntry struct {
		rank  int
		name  string
		index int
		src   string
	}

	// Find header end (right after package clause and any inline comment on package line).
	pkgEndOff := fset.Position(file.Name.End()).Offset
	for pkgEndOff < len(text) && text[pkgEndOff] != '\n' {
		pkgEndOff++
	}
	if pkgEndOff < len(text) && text[pkgEndOff] == '\n' {
		pkgEndOff++
	}

	firstDeclStart := declStartOffset(fset, file.Decls[0], text)
	if firstDeclStart < pkgEndOff {
		return text
	}
	header := text[:pkgEndOff]
	// Preserve any free-standing file comments between package line and first decl.
	between := strings.TrimSpace(text[pkgEndOff:firstDeclStart])

	entries := make([]declEntry, 0, len(file.Decls))
	lastEnd := firstDeclStart
	for i, decl := range file.Decls {
		start := declStartOffset(fset, decl, text)
		if start < lastEnd && i > 0 {
			start = lastEnd
		}
		end := fset.Position(decl.End()).Offset
		// Include trailing inline comment on the closing line of the declaration.
		for end < len(text) && text[end] != '\n' {
			end++
		}
		if end < len(text) && text[end] == '\n' {
			end++
		}
		if start > end || end > len(text) {
			return text
		}
		rank, name := goDeclOrder(decl)
		chunk := strings.TrimSpace(text[start:end])
		entries = append(entries, declEntry{
			rank:  rank,
			name:  name,
			index: i,
			src:   chunk,
		})
		lastEnd = end
	}
	trailing := strings.TrimSpace(text[lastEnd:])

	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].rank != entries[j].rank {
			return entries[i].rank < entries[j].rank
		}
		// Keep const/var/import blocks in relative order to preserve iota/init dependencies.
		if entries[i].rank <= 2 {
			return entries[i].index < entries[j].index
		}
		if entries[i].name != entries[j].name {
			return entries[i].name < entries[j].name
		}
		return entries[i].index < entries[j].index
	})

	var buf bytes.Buffer
	buf.WriteString(strings.TrimRight(header, "\n"))
	buf.WriteString("\n")
	if between != "" {
		buf.WriteString("\n")
		buf.WriteString(between)
		buf.WriteString("\n")
	}
	for _, entry := range entries {
		buf.WriteString("\n")
		buf.WriteString(entry.src)
		buf.WriteString("\n")
	}
	if trailing != "" {
		buf.WriteString("\n")
		buf.WriteString(trailing)
		buf.WriteString("\n")
	}

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return text
	}
	return string(formatted)
}

func declStartOffset(fset *token.FileSet, decl ast.Decl, text string) int {
	pos := decl.Pos()
	switch d := decl.(type) {
	case *ast.GenDecl:
		if d.Doc != nil && d.Doc.Pos() < pos {
			pos = d.Doc.Pos()
		}
	case *ast.FuncDecl:
		if d.Doc != nil && d.Doc.Pos() < pos {
			pos = d.Doc.Pos()
		}
	}
	off := fset.Position(pos).Offset
	// Extend back to start of line if only whitespace precedes.
	lineStart := off
	for lineStart > 0 && text[lineStart-1] != '\n' {
		lineStart--
	}
	if strings.TrimSpace(text[lineStart:off]) == "" {
		return lineStart
	}
	return off
}

func goDeclOrder(decl ast.Decl) (rank int, name string) {
	switch d := decl.(type) {
	case *ast.GenDecl:
		switch d.Tok {
		case token.IMPORT:
			return 0, ""
		case token.CONST:
			return 1, firstGenDeclName(d)
		case token.VAR:
			return 2, firstGenDeclName(d)
		case token.TYPE:
			n := firstGenDeclName(d)
			if ast.IsExported(n) {
				return 3, n
			}
			return 4, n
		}
	case *ast.FuncDecl:
		fnName := d.Name.Name
		if d.Recv == nil && fnName == "init" {
			return 5, "init"
		}
		if d.Recv == nil && fnName == "main" {
			return 6, "main"
		}
		recv := receiverTypeName(d.Recv)
		if recv != "" {
			if ast.IsExported(fnName) {
				return 7, recv + "." + fnName
			}
			return 8, recv + "." + fnName
		}
		if ast.IsExported(fnName) {
			return 7, fnName
		}
		return 8, fnName
	}
	return 9, ""
}

func firstGenDeclName(d *ast.GenDecl) string {
	for _, spec := range d.Specs {
		switch s := spec.(type) {
		case *ast.TypeSpec:
			return s.Name.Name
		case *ast.ValueSpec:
			if len(s.Names) > 0 {
				return s.Names[0].Name
			}
		}
	}
	return ""
}

func receiverTypeName(recv *ast.FieldList) string {
	if recv == nil || len(recv.List) == 0 {
		return ""
	}
	expr := recv.List[0].Type
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}
	if idx, ok := expr.(*ast.IndexExpr); ok {
		expr = idx.X
	}
	if idxList, ok := expr.(*ast.IndexListExpr); ok {
		expr = idxList.X
	}
	if ident, ok := expr.(*ast.Ident); ok {
		return ident.Name
	}
	return ""
}

// rearrangePython sorts contiguous leading import blocks into __future__,
// standard/third-party imports, and relative imports cleanly.
func rearrangePython(text string) string {
	lines := strings.Split(text, "\n")
	start := 0
	// Skip shebang, encoding comments, leading blank lines, and module docstring.
	for start < len(lines) {
		t := strings.TrimSpace(lines[start])
		if t == "" || strings.HasPrefix(t, "#") {
			start++
			continue
		}
		if strings.HasPrefix(t, `"""`) || strings.HasPrefix(t, `'''`) {
			quote := t[:3]
			if len(t) > 3 && strings.HasSuffix(t[3:], quote) {
				start++
				continue
			}
			start++
			for start < len(lines) && !strings.Contains(lines[start], quote) {
				start++
			}
			if start < len(lines) {
				start++
			}
			continue
		}
		break
	}
	end := start
	var imports []string
	for end < len(lines) {
		t := strings.TrimSpace(lines[end])
		if t == "" {
			// Look ahead to see if another import follows immediately.
			if end+1 < len(lines) && isPythonImportLine(lines[end+1]) {
				end++
				continue
			}
			break
		}
		if isPythonImportLine(lines[end]) && !strings.Contains(t, "(") && !strings.HasSuffix(t, `\`) {
			imports = append(imports, lines[end])
			end++
			continue
		}
		break
	}
	if len(imports) <= 1 {
		return text
	}
	var future, regular, relative []string
	for _, imp := range imports {
		t := strings.TrimSpace(imp)
		switch {
		case strings.HasPrefix(t, "from __future__ "):
			future = append(future, imp)
		case strings.HasPrefix(t, "from ."):
			relative = append(relative, imp)
		default:
			regular = append(regular, imp)
		}
	}
	sort.Strings(future)
	sort.Strings(regular)
	sort.Strings(relative)

	var groups [][]string
	for _, g := range [][]string{future, regular, relative} {
		if len(g) > 0 {
			groups = append(groups, g)
		}
	}
	var sorted []string
	for i, g := range groups {
		if i > 0 {
			sorted = append(sorted, "")
		}
		sorted = append(sorted, g...)
	}
	out := make([]string, 0, len(lines))
	out = append(out, lines[:start]...)
	out = append(out, sorted...)
	out = append(out, lines[end:]...)
	return strings.Join(out, "\n")
}

func isPythonImportLine(line string) bool {
	if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
		return false
	}
	return strings.HasPrefix(line, "import ") || strings.HasPrefix(line, "from ")
}

// rearrangeJSOrTS rearranges leading ES imports and class member declarations
// (static fields -> instance fields -> constructor -> accessors -> public/protected/private methods -> static methods).
func rearrangeJSOrTS(text string) string {
	out := rearrangeJSImports(text)
	return rearrangeJSClasses(out)
}

// rearrangeJSImports groups contiguous single-line ES imports into
// side-effect, external package, and relative imports, sorted alphabetically.
func rearrangeJSImports(text string) string {
	return rearrangeLineBlock(text,
		func(line string) bool {
			t := strings.TrimSpace(line)
			return strings.HasPrefix(t, "import ") && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") &&
				(strings.HasSuffix(t, ";") || strings.HasSuffix(t, "'") || strings.HasSuffix(t, `"`))
		},
		func(line string) int {
			t := strings.TrimSpace(line)
			if !strings.Contains(t, " from ") {
				return 0 // side-effect import
			}
			if strings.Contains(t, `"./`) || strings.Contains(t, `'./`) || strings.Contains(t, `"../`) || strings.Contains(t, `'../`) {
				return 2 // relative import
			}
			return 1 // package import
		},
	)
}

type jsClassMember struct {
	rank  int
	name  string
	index int
	src   string
}

func rearrangeJSClasses(text string) string {
	if !strings.Contains(text, "class ") {
		return text
	}
	var out strings.Builder
	pos := 0
	for pos < len(text) {
		idx := findNextJSClassBodyStart(text, pos)
		if idx < 0 {
			out.WriteString(text[pos:])
			break
		}
		bodyClose := findMatchingJSBrace(text, idx)
		if bodyClose < 0 {
			out.WriteString(text[pos:])
			break
		}
		out.WriteString(text[pos : idx+1])
		body := text[idx+1 : bodyClose]
		out.WriteString(rearrangeJSClassBody(body))
		out.WriteByte('}')
		pos = bodyClose + 1
	}
	return out.String()
}

func findNextJSClassBodyStart(text string, from int) int {
	var quote byte
	inLineComment, inBlockComment := false, false
	for i := from; i < len(text); i++ {
		c := text[i]
		if inLineComment {
			if c == '\n' {
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			if c == '*' && i+1 < len(text) && text[i+1] == '/' {
				inBlockComment = false
				i++
			}
			continue
		}
		if quote != 0 {
			if c == '\\' && i+1 < len(text) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '/' && i+1 < len(text) {
			if text[i+1] == '/' {
				inLineComment = true
				i++
				continue
			}
			if text[i+1] == '*' {
				inBlockComment = true
				i++
				continue
			}
		}
		if c == '"' || c == '\'' || c == '`' {
			quote = c
			continue
		}
		if strings.HasPrefix(text[i:], "class ") || strings.HasPrefix(text[i:], "class\t") {
			if i > 0 && isJSIdentChar(text[i-1]) {
				continue
			}
			// Scan forward to opening '{' of class body (ignoring generic <...> and strings).
			angle := 0
			for j := i + 5; j < len(text); j++ {
				ch := text[j]
				if ch == '<' {
					angle++
				} else if ch == '>' && angle > 0 {
					angle--
				} else if ch == '{' && angle == 0 {
					return j
				} else if ch == ';' && angle == 0 {
					break
				}
			}
		}
	}
	return -1
}

func isJSIdentChar(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_' || b == '$'
}

func findMatchingJSBrace(text string, openIdx int) int {
	depth := 0
	var quote byte
	inLineComment, inBlockComment := false, false
	for i := openIdx; i < len(text); i++ {
		c := text[i]
		if inLineComment {
			if c == '\n' {
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			if c == '*' && i+1 < len(text) && text[i+1] == '/' {
				inBlockComment = false
				i++
			}
			continue
		}
		if quote != 0 {
			if c == '\\' && i+1 < len(text) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '/' && i+1 < len(text) {
			if text[i+1] == '/' {
				inLineComment = true
				i++
				continue
			}
			if text[i+1] == '*' {
				inBlockComment = true
				i++
				continue
			}
		}
		switch c {
		case '"', '\'', '`':
			quote = c
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func rearrangeJSClassBody(body string) string {
	lines := strings.Split(body, "\n")
	if len(lines) < 3 {
		return body
	}
	// Preserve leading whitespace line (e.g. empty slice right after '{') and trailing closing-brace indent.
	closingIndent := lines[len(lines)-1]
	if strings.TrimSpace(closingIndent) != "" {
		return body
	}
	innerLines := lines[1 : len(lines)-1]

	var members []jsClassMember
	var cur []string
	depth := 0
	inBlockComment := false
	hasStatement := false

	flush := func() {
		if len(cur) == 0 {
			return
		}
		raw := strings.Join(cur, "\n")
		trimmed := strings.TrimSpace(raw)
		cur = nil
		hasStatement = false
		if trimmed == "" {
			return
		}
		rank, name := classifyJSClassMember(trimmed)
		members = append(members, jsClassMember{
			rank:  rank,
			name:  name,
			index: len(members),
			src:   strings.TrimRight(raw, " \t"),
		})
	}

	for _, line := range innerLines {
		t := strings.TrimSpace(line)
		if depth == 0 && !inBlockComment && t == "" {
			if hasStatement {
				flush()
			}
			continue
		}
		// Leading comments/decorators attach to the upcoming member.
		if depth == 0 && !inBlockComment && !hasStatement &&
			(strings.HasPrefix(t, "//") || strings.HasPrefix(t, "/*") || strings.HasPrefix(t, "*") || strings.HasPrefix(t, "@")) {
			cur = append(cur, line)
			if strings.HasPrefix(t, "/*") && !strings.Contains(t, "*/") {
				inBlockComment = true
			}
			continue
		}
		cur = append(cur, line)
		delta, nextComment := countJSClassBraceDelta(line, inBlockComment)
		inBlockComment = nextComment
		if !inBlockComment && t != "" && !strings.HasPrefix(t, "//") {
			hasStatement = true
		}
		prevDepth := depth
		depth += delta
		if depth < 0 {
			return body // unbalanced, bail safely
		}
		if depth == 0 && !inBlockComment && hasStatement {
			if prevDepth > 0 || strings.HasSuffix(t, ";") || strings.HasSuffix(t, "}") {
				flush()
			}
		}
	}
	if depth != 0 || inBlockComment {
		return body
	}
	flush()
	if len(members) <= 1 {
		return body
	}

	sorted := slices.Clone(members)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].rank != sorted[j].rank {
			return sorted[i].rank < sorted[j].rank
		}
		// Keep fields in declaration order to avoid initialization order bugs.
		if sorted[i].rank <= 2 {
			return sorted[i].index < sorted[j].index
		}
		if sorted[i].name != sorted[j].name {
			return sorted[i].name < sorted[j].name
		}
		return sorted[i].index < sorted[j].index
	})

	changed := false
	for i := range members {
		if members[i].index != sorted[i].index {
			changed = true
			break
		}
	}
	if !changed {
		return body
	}

	var b strings.Builder
	b.WriteByte('\n')
	for i, m := range sorted {
		if i > 0 {
			// Blank line between methods or when group changes.
			if m.rank >= 3 || sorted[i-1].rank != m.rank || strings.Contains(m.src, "\n") || strings.Contains(sorted[i-1].src, "\n") {
				b.WriteByte('\n')
			}
		}
		b.WriteString(m.src)
		b.WriteByte('\n')
	}
	b.WriteString(closingIndent)
	return b.String()
}

func countJSClassBraceDelta(line string, inBlockComment bool) (int, bool) {
	delta := 0
	var quote byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		if inBlockComment {
			if c == '*' && i+1 < len(line) && line[i+1] == '/' {
				inBlockComment = false
				i++
			}
			continue
		}
		if quote != 0 {
			if c == '\\' && i+1 < len(line) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '/' && i+1 < len(line) {
			if line[i+1] == '/' {
				break
			}
			if line[i+1] == '*' {
				inBlockComment = true
				i++
				continue
			}
		}
		switch c {
		case '"', '\'', '`':
			quote = c
		case '{':
			delta++
		case '}':
			delta--
		}
	}
	return delta, inBlockComment
}

func classifyJSClassMember(src string) (rank int, name string) {
	// Find the first non-comment, non-decorator declaration line.
	sig := ""
	for _, line := range strings.Split(src, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "//") || strings.HasPrefix(t, "/*") || strings.HasPrefix(t, "*") || strings.HasPrefix(t, "@") {
			continue
		}
		sig = t
		break
	}
	if sig == "" {
		return 9, ""
	}
	isStatic := false
	isPrivate := false
	isProtected := false
	isAccessor := false

	rest := sig
	for {
		switch {
		case strings.HasPrefix(rest, "public "):
			rest = strings.TrimSpace(rest[len("public "):])
		case strings.HasPrefix(rest, "protected "):
			isProtected = true
			rest = strings.TrimSpace(rest[len("protected "):])
		case strings.HasPrefix(rest, "private "):
			isPrivate = true
			rest = strings.TrimSpace(rest[len("private "):])
		case strings.HasPrefix(rest, "static "):
			isStatic = true
			rest = strings.TrimSpace(rest[len("static "):])
		case strings.HasPrefix(rest, "readonly "):
			rest = strings.TrimSpace(rest[len("readonly "):])
		case strings.HasPrefix(rest, "abstract "):
			rest = strings.TrimSpace(rest[len("abstract "):])
		case strings.HasPrefix(rest, "override "):
			rest = strings.TrimSpace(rest[len("override "):])
		case strings.HasPrefix(rest, "async "):
			rest = strings.TrimSpace(rest[len("async "):])
		case strings.HasPrefix(rest, "get "):
			isAccessor = true
			rest = strings.TrimSpace(rest[len("get "):])
		case strings.HasPrefix(rest, "set "):
			isAccessor = true
			rest = strings.TrimSpace(rest[len("set "):])
		default:
			goto doneModifiers
		}
	}
doneModifiers:
	if strings.HasPrefix(rest, "#") {
		isPrivate = true
	}
	// Extract member name up to '(', ':', '=', '?', '<', or whitespace.
	end := 0
	for end < len(rest) && (isJSIdentChar(rest[end]) || rest[end] == '#') {
		end++
	}
	name = rest[:end]
	afterName := strings.TrimSpace(rest[end:])
	isMethod := strings.HasPrefix(afterName, "(") || strings.HasPrefix(afterName, "<") || isAccessor

	if name == "constructor" {
		return 3, "constructor"
	}
	if !isMethod {
		if isStatic {
			return 0, name
		}
		if isPrivate {
			return 2, name
		}
		return 1, name
	}
	if isAccessor {
		return 4, name
	}
	if isStatic {
		return 8, name
	}
	if isPrivate {
		return 7, name
	}
	if isProtected {
		return 6, name
	}
	return 5, name
}

func rearrangeRustUses(text string) string {
	return rearrangeLineBlock(text,
		func(line string) bool {
			t := strings.TrimSpace(line)
			return strings.HasPrefix(t, "use ") && strings.HasSuffix(t, ";") && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t")
		},
		func(line string) int {
			t := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "use "))
			switch {
			case strings.HasPrefix(t, "std::"), strings.HasPrefix(t, "core::"), strings.HasPrefix(t, "alloc::"):
				return 0
			case strings.HasPrefix(t, "crate::"), strings.HasPrefix(t, "super::"), strings.HasPrefix(t, "self::"):
				return 2
			default:
				return 1
			}
		},
	)
}

func rearrangeJavaImports(text string) string {
	return rearrangeLineBlock(text,
		func(line string) bool {
			t := strings.TrimSpace(line)
			return strings.HasPrefix(t, "import ") && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t")
		},
		func(line string) int {
			t := strings.TrimSpace(line)
			switch {
			case strings.HasPrefix(t, "import static "):
				return 0
			case strings.HasPrefix(t, "import java."), strings.HasPrefix(t, "import javax."):
				return 1
			default:
				return 2
			}
		},
	)
}

func rearrangeCIncludes(text string) string {
	return rearrangeLineBlock(text,
		func(line string) bool {
			t := strings.TrimSpace(line)
			return strings.HasPrefix(t, "#include ")
		},
		func(line string) int {
			t := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "#include"))
			if strings.HasPrefix(t, "<") {
				return 0
			}
			return 1
		},
	)
}

func rearrangeLineBlock(text string, match func(string) bool, group func(string) int) string {
	lines := strings.Split(text, "\n")
	start := -1
	for i, line := range lines {
		if match(line) {
			start = i
			break
		}
		t := strings.TrimSpace(line)
		if t != "" && !strings.HasPrefix(t, "//") && !strings.HasPrefix(t, "package ") && !strings.HasPrefix(t, `"use `) && !strings.HasPrefix(t, `'use `) {
			break
		}
	}
	if start < 0 {
		return text
	}
	end := start
	var matched []string
	for end < len(lines) {
		if match(lines[end]) {
			matched = append(matched, lines[end])
			end++
			continue
		}
		if strings.TrimSpace(lines[end]) == "" && end+1 < len(lines) && match(lines[end+1]) {
			end++
			continue
		}
		break
	}
	if len(matched) <= 1 {
		return text
	}
	buckets := map[int][]string{}
	var keys []int
	for _, line := range matched {
		g := group(line)
		if _, exists := buckets[g]; !exists {
			keys = append(keys, g)
		}
		buckets[g] = append(buckets[g], line)
	}
	slices.Sort(keys)
	var sorted []string
	for idx, k := range keys {
		items := buckets[k]
		sort.Strings(items)
		if idx > 0 {
			sorted = append(sorted, "")
		}
		sorted = append(sorted, items...)
	}
	out := make([]string, 0, len(lines))
	out = append(out, lines[:start]...)
	out = append(out, sorted...)
	out = append(out, lines[end:]...)
	return strings.Join(out, "\n")
}

func rearrangeJSON(text string) string {
	var parsed any
	if err := json.Unmarshal([]byte(text), &parsed); err != nil {
		return text
	}
	// encoding/json sorts object keys lexicographically on MarshalIndent.
	encoded, err := json.MarshalIndent(parsed, "", "  ")
	if err != nil {
		return text
	}
	return string(encoded) + "\n"
}
