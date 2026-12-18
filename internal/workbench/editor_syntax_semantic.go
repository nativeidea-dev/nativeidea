package workbench

import (
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"slices"
	"strings"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

type goSemanticInfo struct {
	declarations map[int]bool
	funcCalls    map[int]bool
	packages     map[int]bool
	typeNames    map[int]bool
	builtinTypes map[int]bool
	builtins     map[int]bool
	structFields map[int]bool
	constants    map[int]bool
	docComments  map[int]bool
}

var goBuiltinFunctions = map[string]bool{
	"append": true, "cap": true, "clear": true, "close": true, "complex": true,
	"copy": true, "delete": true, "imag": true, "len": true, "make": true,
	"max": true, "min": true, "new": true, "panic": true, "print": true,
	"println": true, "real": true, "recover": true,
}

var goBuiltinTypes = map[string]bool{
	"any": true, "bool": true, "byte": true, "comparable": true,
	"complex64": true, "complex128": true, "error": true,
	"float32": true, "float64": true,
	"int": true, "int8": true, "int16": true, "int32": true, "int64": true,
	"rune": true, "string": true,
	"uint": true, "uint8": true, "uint16": true, "uint32": true, "uint64": true, "uintptr": true,
}

var goKeywordConstants = map[string]bool{
	"true": true, "false": true, "nil": true, "iota": true,
}

func collectGoSemanticInfo(source string) *goSemanticInfo {
	files := token.NewFileSet()
	file, _ := parser.ParseFile(files, "", source, parser.ParseComments|parser.SkipObjectResolution)
	prefixLength := 0
	missingPackage := file == nil
	if file != nil {
		packageOffset := files.PositionFor(file.Package, false).Offset
		missingPackage = packageOffset < 0 || packageOffset+len("package") > len(source) ||
			!strings.HasPrefix(source[packageOffset:], "package")
	}
	if missingPackage {
		const prefix = "package main\n"
		files = token.NewFileSet()
		file, _ = parser.ParseFile(files, "", prefix+source, parser.ParseComments|parser.SkipObjectResolution)
		prefixLength = len(prefix)
	}
	if file == nil {
		return nil
	}

	info := &goSemanticInfo{
		declarations: make(map[int]bool),
		funcCalls:    make(map[int]bool),
		packages:     make(map[int]bool),
		typeNames:    make(map[int]bool),
		builtinTypes: make(map[int]bool),
		builtins:     make(map[int]bool),
		structFields: make(map[int]bool),
		constants:    make(map[int]bool),
		docComments:  make(map[int]bool),
	}

	posOffset := func(p token.Pos) (int, bool) {
		if !p.IsValid() {
			return 0, false
		}
		off := files.PositionFor(p, false).Offset - prefixLength
		return off, off >= 0 && off < len(source)
	}
	mark := func(m map[int]bool, p token.Pos) {
		if off, ok := posOffset(p); ok {
			m[off] = true
		}
	}

	// Track imported package identifiers and declared constants/types in this file.
	importedPkgs := make(map[string]bool)
	for _, imp := range file.Imports {
		if imp.Name != nil && imp.Name.Name != "_" && imp.Name.Name != "." {
			importedPkgs[imp.Name.Name] = true
			mark(info.packages, imp.Name.Pos())
		} else if imp.Path != nil {
			raw := strings.Trim(imp.Path.Value, `"`)
			if idx := strings.LastIndexByte(raw, '/'); idx >= 0 {
				raw = raw[idx+1:]
			}
			if raw != "" {
				importedPkgs[raw] = true
			}
		}
	}
	if file.Name != nil && !missingPackage {
		mark(info.packages, file.Name.Pos())
	}

	declaredTypes := make(map[string]bool)
	declaredConsts := make(map[string]bool)

	var markTypeExpr func(expr ast.Expr)
	markTypeExpr = func(expr ast.Expr) {
		if expr == nil {
			return
		}
		switch t := expr.(type) {
		case *ast.Ident:
			if goBuiltinTypes[t.Name] {
				mark(info.builtinTypes, t.Pos())
			} else if t.Name != "_" {
				mark(info.typeNames, t.Pos())
			}
		case *ast.SelectorExpr:
			if x, ok := t.X.(*ast.Ident); ok {
				mark(info.packages, x.Pos())
			}
			if t.Sel != nil {
				mark(info.typeNames, t.Sel.Pos())
			}
		case *ast.StarExpr:
			markTypeExpr(t.X)
		case *ast.ArrayType:
			markTypeExpr(t.Elt)
		case *ast.Ellipsis:
			markTypeExpr(t.Elt)
		case *ast.MapType:
			markTypeExpr(t.Key)
			markTypeExpr(t.Value)
		case *ast.ChanType:
			markTypeExpr(t.Value)
		case *ast.ParenExpr:
			markTypeExpr(t.X)
		case *ast.IndexExpr:
			markTypeExpr(t.X)
			markTypeExpr(t.Index)
		case *ast.IndexListExpr:
			markTypeExpr(t.X)
			for _, idx := range t.Indices {
				markTypeExpr(idx)
			}
		case *ast.FuncType:
			if t.TypeParams != nil {
				for _, f := range t.TypeParams.List {
					for _, n := range f.Names {
						mark(info.typeNames, n.Pos())
					}
					markTypeExpr(f.Type)
				}
			}
			if t.Params != nil {
				for _, f := range t.Params.List {
					markTypeExpr(f.Type)
				}
			}
			if t.Results != nil {
				for _, f := range t.Results.List {
					markTypeExpr(f.Type)
				}
			}
		case *ast.StructType:
			if t.Fields != nil {
				for _, f := range t.Fields.List {
					for _, n := range f.Names {
						mark(info.structFields, n.Pos())
					}
					markTypeExpr(f.Type)
				}
			}
		case *ast.InterfaceType:
			if t.Methods != nil {
				for _, f := range t.Methods.List {
					if len(f.Names) > 0 {
						for _, n := range f.Names {
							mark(info.declarations, n.Pos())
						}
					}
					markTypeExpr(f.Type)
				}
			}
		}
	}

	// Pass 1: declarations (functions, types, constants).
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Name != nil {
				mark(info.declarations, d.Name.Pos())
			}
			if d.Recv != nil {
				for _, f := range d.Recv.List {
					markTypeExpr(f.Type)
				}
			}
			if d.Type != nil {
				markTypeExpr(d.Type)
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					if s.Name != nil {
						declaredTypes[s.Name.Name] = true
						mark(info.typeNames, s.Name.Pos())
					}
					if s.TypeParams != nil {
						for _, f := range s.TypeParams.List {
							for _, n := range f.Names {
								mark(info.typeNames, n.Pos())
							}
							markTypeExpr(f.Type)
						}
					}
					markTypeExpr(s.Type)
				case *ast.ValueSpec:
					if d.Tok == token.CONST {
						for _, n := range s.Names {
							if n.Name != "_" && !goKeywordConstants[n.Name] {
								declaredConsts[n.Name] = true
								mark(info.constants, n.Pos())
							}
						}
					}
					markTypeExpr(s.Type)
				}
			}
		}
	}

	// Track which SelectorExpr nodes are part of CallExpr or type positions so we don't misclassify them.
	callSelectors := make(map[*ast.SelectorExpr]bool)
	typeSelectors := make(map[*ast.SelectorExpr]bool)

	// Pass 2: walk all AST nodes for calls, composite literals, type assertions, field accesses, and constants.
	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.CallExpr:
			switch fn := node.Fun.(type) {
			case *ast.Ident:
				switch {
				case goBuiltinFunctions[fn.Name]:
					mark(info.builtins, fn.Pos())
				case goBuiltinTypes[fn.Name]:
					mark(info.builtinTypes, fn.Pos())
				case declaredTypes[fn.Name]:
					mark(info.typeNames, fn.Pos())
				default:
					mark(info.funcCalls, fn.Pos())
				}
			case *ast.SelectorExpr:
				callSelectors[fn] = true
				if x, ok := fn.X.(*ast.Ident); ok && importedPkgs[x.Name] {
					mark(info.packages, x.Pos())
				}
				if fn.Sel != nil {
					mark(info.funcCalls, fn.Sel.Pos())
				}
			case *ast.ArrayType, *ast.MapType, *ast.ChanType, *ast.ParenExpr:
				markTypeExpr(fn)
			}
		case *ast.CompositeLit:
			if sel, ok := node.Type.(*ast.SelectorExpr); ok {
				typeSelectors[sel] = true
			}
			markTypeExpr(node.Type)
			for _, elt := range node.Elts {
				if kv, ok := elt.(*ast.KeyValueExpr); ok {
					if key, ok := kv.Key.(*ast.Ident); ok && !declaredConsts[key.Name] && !goKeywordConstants[key.Name] {
						mark(info.structFields, key.Pos())
					}
				}
			}
		case *ast.TypeAssertExpr:
			if sel, ok := node.Type.(*ast.SelectorExpr); ok {
				typeSelectors[sel] = true
			}
			markTypeExpr(node.Type)
		case *ast.FuncLit:
			markTypeExpr(node.Type)
		case *ast.ValueSpec:
			markTypeExpr(node.Type)
		}
		return true
	})

	// Pass 3: classify non-call SelectorExprs (struct field reads/writes & pkg.Symbol) and constant references.
	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.SelectorExpr:
			if callSelectors[node] || typeSelectors[node] {
				return true
			}
			if off, ok := posOffset(node.Sel.Pos()); ok && info.typeNames[off] {
				return true
			}
			if x, ok := node.X.(*ast.Ident); ok && importedPkgs[x.Name] {
				mark(info.packages, x.Pos())
				if node.Sel != nil {
					if isAllCapsOrGoConst(node.Sel.Name) {
						mark(info.constants, node.Sel.Pos())
					} else {
						mark(info.structFields, node.Sel.Pos())
					}
				}
			} else if node.Sel != nil {
				mark(info.structFields, node.Sel.Pos())
			}
		case *ast.Ident:
			if declaredConsts[node.Name] {
				off, ok := posOffset(node.Pos())
				if ok && !info.structFields[off] && !info.funcCalls[off] && !info.declarations[off] && !info.typeNames[off] {
					info.constants[off] = true
				}
			}
		}
		return true
	})

	for offset := range goDocCommentOffsets(files, file) {
		if offset -= prefixLength; offset >= 0 {
			info.docComments[offset] = true
		}
	}
	return info
}

func isAllCapsOrGoConst(name string) bool {
	if len(name) < 2 {
		return false
	}
	hasUpper := false
	for _, r := range name {
		if r >= 'a' && r <= 'z' {
			return false
		}
		if r >= 'A' && r <= 'Z' {
			hasUpper = true
		}
	}
	return hasUpper
}

func (g *goSemanticInfo) roleAt(offset int) string {
	if g == nil {
		return ""
	}
	switch {
	case g.declarations[offset]:
		return "syntaxFunction"
	case g.builtins[offset]:
		return "syntaxBuiltin"
	case g.builtinTypes[offset]:
		return "syntaxBuiltinType"
	case g.typeNames[offset]:
		return "syntaxType"
	case g.packages[offset]:
		return "syntaxPackage"
	case g.funcCalls[offset]:
		return "syntaxFunctionCall"
	case g.constants[offset]:
		return "syntaxConstant"
	case g.structFields[offset]:
		return "syntaxProperty"
	default:
		return ""
	}
}

var (
	reGoFormatVerb = regexp.MustCompile(`%(?:[-+# 0]*)(?:\*|\d+)?(?:\.(?:\*|\d+))?[vTtbcdoOqxXUeEfFgGspw%]`)

	rePyClassDecl      = regexp.MustCompile(`(?m)^\s*class\s+([A-Za-z_][A-Za-z0-9_]*)`)
	rePyIdent          = regexp.MustCompile(`\b[A-Za-z_][A-Za-z0-9_]*\b`)
	rePyKeywordArg     = regexp.MustCompile(`(?:[(,]\s*)([A-Za-z_][A-Za-z0-9_]*)\s*=`)
	rePyLineKeywordArg = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_]*)\s*=`)
	rePyAttrAccess     = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*)\.([A-Za-z_][A-Za-z0-9_]*)`)
	rePyDecorator      = regexp.MustCompile(`^\s*(@[A-Za-z_][A-Za-z0-9_.]*)`)
	rePyDunder         = regexp.MustCompile(`^__[A-Za-z0-9_]+__$`)
	rePyPropertyDef    = regexp.MustCompile(`(?m)^\s*@property\s*\n\s*def\s+([A-Za-z_][A-Za-z0-9_]*)`)
	rePyDocField       = regexp.MustCompile(`^\s*(?::|@)([a-zA-Z][\w.]*)(?:\s+([^:\s][^:]*))?:(?:\s|$)`)

	reJavadocTag       = regexp.MustCompile(`@[a-zA-Z]+`)
	reJavadocParamName = regexp.MustCompile(`@param\s+(<\w+>|[\w$]+)`)
	reJavadocMarkup    = regexp.MustCompile(`(?i)</?(?:a|abbr|b|big|blockquote|br|caption|cite|code|dd|del|details|div|dl|dt|em|h[1-6]|hr|i|img|ins|kbd|li|ol|p|pre|q|s|samp|section|small|span|strong|sub|summary|sup|table|tbody|td|th|thead|tr|tt|u|ul|var)\b[^<>]*>`)
	reJavaConstDecl    = regexp.MustCompile(`\bstatic\s+final\s+[A-Za-z0-9_<>,\[\]\s?]+\s+([A-Z][A-Z0-9_]*)\b`)
	reJavaStaticField  = regexp.MustCompile(`^\s*(?:private|protected|public)?\s*static\s+(?:transient\s+|volatile\s+)?[A-Za-z0-9_<>,\[\]?]+\s+([a-zA-Z_][A-Za-z0-9_]*)\s*[=;]`)
	reJavaStaticMethod = regexp.MustCompile(`\bstatic\s+(?:final\s+|synchronized\s+)?(?:<[^>]+>\s+)?[A-Za-z0-9_<>,\[\]?]+\s+([a-zA-Z_][A-Za-z0-9_]*)\s*\(`)
	reJavaFieldDecl    = regexp.MustCompile(`^\s*(?:private|protected|public)\s+(?:final\s+)?[A-Za-z0-9_<>,\[\]?]+\s+([a-z_][A-Za-z0-9_]*)\s*[=;]`)

	reTSInterfaceType = regexp.MustCompile(`\b(?:interface|type|class|enum)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reTSConstDecl     = regexp.MustCompile(`\bconst\s+([A-Z][A-Z0-9_]+)\b`)
	reTSStaticMethod  = regexp.MustCompile(`\bstatic\s+(?:async\s+)?([A-Za-z_$][A-Za-z0-9_$]*)\s*\(`)
	reTSPropAccess    = regexp.MustCompile(`\.([A-Za-z_$][A-Za-z0-9_$]*)`)
	reTSObjKey        = regexp.MustCompile(`(?:[{,]\s*)([A-Za-z_$][A-Za-z0-9_$]*)\s*:`)

	reRustLifetime  = regexp.MustCompile(`'(?:static|[a-z_][a-zA-Z0-9_]*)\b`)
	reRustMacro     = regexp.MustCompile(`\b([a-z_][a-zA-Z0-9_]*!)`)
	reRustAttr      = regexp.MustCompile(`#!?\[[^\]]+\]`)
	reRustTypeDecl  = regexp.MustCompile(`\b(?:struct|enum|trait|type)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reRustConstDecl = regexp.MustCompile(`\b(?:const|static)\s+(?:mut\s+)?([A-Z][A-Z0-9_]+)\b`)

	reCPreproc      = regexp.MustCompile(`^\s*(#\s*(?:include|define|undef|ifdef|ifndef|if|elif|else|endif|pragma|error|warning|line)\b)`)
	reCDefineMacro  = regexp.MustCompile(`^\s*#\s*define\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reCTypeDecl     = regexp.MustCompile(`\b(?:struct|class|enum(?:\s+class)?|union|namespace)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reCNamespaceUse = regexp.MustCompile(`\b([A-Za-z_][A-Za-z0-9_]*)::`)
)

var pyBuiltins = map[string]bool{
	"abs": true, "aiter": true, "all": true, "anext": true, "any": true, "ascii": true,
	"bin": true, "bool": true, "breakpoint": true, "bytearray": true, "bytes": true,
	"callable": true, "chr": true, "classmethod": true, "compile": true, "complex": true,
	"delattr": true, "dict": true, "dir": true, "divmod": true, "enumerate": true,
	"eval": true, "exec": true, "filter": true, "float": true, "format": true,
	"frozenset": true, "getattr": true, "globals": true, "hasattr": true, "hash": true,
	"help": true, "hex": true, "id": true, "input": true, "int": true,
	"isinstance": true, "issubclass": true, "iter": true, "len": true, "list": true,
	"locals": true, "map": true, "max": true, "memoryview": true, "min": true,
	"next": true, "object": true, "oct": true, "open": true, "ord": true,
	"pow": true, "print": true, "property": true, "range": true, "repr": true,
	"reversed": true, "round": true, "set": true, "setattr": true, "slice": true,
	"sorted": true, "staticmethod": true, "str": true, "sum": true, "super": true,
	"tuple": true, "type": true, "vars": true, "zip": true,
	"BaseException": true, "Exception": true, "ArithmeticError": true, "AssertionError": true,
	"AttributeError": true, "EOFError": true, "ImportError": true, "IndexError": true,
	"KeyError": true, "LookupError": true, "NameError": true, "NotImplementedError": true,
	"OSError": true, "OverflowError": true, "RuntimeError": true, "StopIteration": true,
	"SyntaxError": true, "TypeError": true, "UnboundLocalError": true, "ValueError": true,
	"ZeroDivisionError": true,
}

var pyKeywords = map[string]bool{
	"False": true, "None": true, "True": true, "and": true, "as": true, "assert": true,
	"async": true, "await": true, "break": true, "class": true, "continue": true,
	"def": true, "del": true, "elif": true, "else": true, "except": true, "finally": true,
	"for": true, "from": true, "global": true, "if": true, "import": true, "in": true,
	"is": true, "lambda": true, "nonlocal": true, "not": true, "or": true, "pass": true,
	"raise": true, "return": true, "try": true, "while": true, "with": true, "yield": true,
}

var tsPrimitiveTypes = map[string]bool{
	"string": true, "number": true, "boolean": true, "void": true, "never": true,
	"unknown": true, "any": true, "bigint": true, "symbol": true, "object": true,
}

var tsBuiltinTypes = map[string]bool{
	"Promise": true, "Record": true, "Partial": true, "Required": true, "Readonly": true,
	"Pick": true, "Omit": true, "Array": true, "Map": true, "Set": true, "Date": true,
}

// applyGoFormatVerbs overlays syntaxEscape spans for printf-style verbs (%s, %d, %+v)
// inside Go string literals, matching GoLand's string formatting highlights.
func applyGoFormatVerbs(source string, lines [][]editorSyntaxSpan) {
	sourceLines := strings.Split(source, "\n")
	for lineIdx := range lines {
		if lineIdx >= len(sourceLines) || len(lines[lineIdx]) == 0 {
			continue
		}
		text := sourceLines[lineIdx]
		if !strings.ContainsRune(text, '%') {
			continue
		}
		var extra []editorSyntaxSpan
		for _, sp := range lines[lineIdx] {
			if sp.role != "syntaxString" {
				continue
			}
			bStart := utf16ColumnToByteOffset(text, sp.start)
			bEnd := utf16ColumnToByteOffset(text, sp.end)
			if bStart < 0 || bEnd > len(text) || bEnd <= bStart {
				continue
			}
			segment := text[bStart:bEnd]
			if !strings.ContainsRune(segment, '%') {
				continue
			}
			for _, m := range reGoFormatVerb.FindAllStringIndex(segment, -1) {
				vStart := sp.start + workspace.UTF16Len(segment[:m[0]])
				vEnd := sp.start + workspace.UTF16Len(segment[:m[1]])
				extra = append(extra, editorSyntaxSpan{start: vStart, end: vEnd, role: "syntaxEscape"})
			}
		}
		if len(extra) > 0 {
			lines[lineIdx] = append(lines[lineIdx], extra...)
		}
	}
}

func utf16ColumnToByteOffset(line string, targetCol int) int {
	if targetCol <= 0 {
		return 0
	}
	col := 0
	for i, r := range line {
		if col >= targetCol {
			return i
		}
		if r > 0xFFFF {
			col += 2
		} else {
			col++
		}
	}
	return len(line)
}

func spanRoleAtColumn(spans []editorSyntaxSpan, startCol, endCol int) string {
	role := ""
	for _, sp := range spans {
		if sp.end <= startCol || sp.start >= endCol {
			continue
		}
		role = sp.role
	}
	return role
}

func isProtectedSyntaxRole(role string) bool {
	return role == "syntaxComment" || role == "syntaxDocComment" || role == "syntaxString" ||
		role == "syntaxPythonFString" || role == "syntaxPythonBytes" ||
		role == "syntaxDocstring" || role == "syntaxKeyword" || role == "syntaxEscape"
}

func upsertSyntaxSpan(spans []editorSyntaxSpan, startCol, endCol int, role string, bold, italic bool) []editorSyntaxSpan {
	for i := range spans {
		sp := &spans[i]
		if sp.start == startCol && sp.end == endCol {
			sp.role = role
			if bold {
				sp.bold = true
			}
			if italic {
				sp.italic = true
			}
			return spans
		}
	}
	return append(spans, editorSyntaxSpan{start: startCol, end: endCol, role: role, bold: bold, italic: italic})
}

// applyPythonSemanticRoles enriches Python syntax spans with semantic roles:
// self/cls, @decorators, __dunder__ special names, builtins, declared classes,
// keyword arguments, f-strings/bytes literals, triple-quoted docstrings (+ tags),
// instance vs class/@property attributes, and ALL_CAPS italic constants.
func applyPythonSemanticRoles(source string, lines [][]editorSyntaxSpan) {
	sourceLines := strings.Split(source, "\n")
	declaredClasses := make(map[string]bool)
	for _, m := range rePyClassDecl.FindAllStringSubmatch(source, -1) {
		declaredClasses[m[1]] = true
	}
	propertyNames := make(map[string]bool)
	for _, m := range rePyPropertyDef.FindAllStringSubmatch(source, -1) {
		propertyNames[m[1]] = true
	}

	// Pass 1: mark standalone triple-quoted docstrings (including multi-line) and docstring tags.
	appendPyDocstringTags := func(lineIdx int, text string) {
		if m := rePyDocField.FindStringSubmatchIndex(text); len(m) >= 4 && m[2] >= 0 && m[3] >= 0 {
			lines[lineIdx] = append(lines[lineIdx], editorSyntaxSpan{
				start: workspace.UTF16Len(text[:m[2]]),
				end:   workspace.UTF16Len(text[:m[3]]),
				role:  "syntaxDocTag",
			})
			if len(m) >= 6 && m[4] >= 0 && m[5] >= 0 {
				lines[lineIdx] = append(lines[lineIdx], editorSyntaxSpan{
					start: workspace.UTF16Len(text[:m[4]]),
					end:   workspace.UTF16Len(text[:m[5]]),
					role:  "syntaxDocTagValue",
				})
			}
		}
	}
	inDocDelim := ""
	for lineIdx, text := range sourceLines {
		if lineIdx >= len(lines) {
			break
		}
		trimmed := strings.TrimSpace(text)
		if inDocDelim != "" {
			endIdx := strings.Index(text, inDocDelim)
			endCol := workspace.UTF16Len(text)
			if endIdx >= 0 {
				endCol = workspace.UTF16Len(text[:endIdx+3])
				inDocDelim = ""
			}
			for i := range lines[lineIdx] {
				if lines[lineIdx][i].start < endCol && lines[lineIdx][i].role == "syntaxString" {
					lines[lineIdx][i].role = "syntaxDocstring"
					lines[lineIdx][i].italic = true
				}
			}
			appendPyDocstringTags(lineIdx, text)
			continue
		}
		for _, delim := range []string{`"""`, `'''`} {
			if strings.HasPrefix(trimmed, delim) || strings.HasPrefix(trimmed, "r"+delim) || strings.HasPrefix(trimmed, "R"+delim) {
				startIdx := strings.Index(text, delim)
				rest := text[startIdx+3:]
				closeIdx := strings.Index(rest, delim)
				docStartCol := workspace.UTF16Len(text[:startIdx])
				docEndCol := workspace.UTF16Len(text)
				if closeIdx >= 0 {
					docEndCol = workspace.UTF16Len(text[:startIdx+3+closeIdx+3])
				} else {
					inDocDelim = delim
				}
				for i := range lines[lineIdx] {
					sp := &lines[lineIdx][i]
					if sp.end > docStartCol && sp.start < docEndCol && (sp.role == "syntaxString" || sp.role == "syntaxDocstring") {
						sp.role = "syntaxDocstring"
						sp.italic = true
					}
				}
				appendPyDocstringTags(lineIdx, text)
				break
			}
		}
	}

	// Pass 1b: upgrade Python f-string and bytes literal spans (which start with a
	// syntaxPythonFString or syntaxPythonBytes affix token) so their literal segments
	// use the distinct Islands Dark #a5c261 tint while keeping {expr} interpolations normal.
	for lineIdx, text := range sourceLines {
		if lineIdx >= len(lines) || len(lines[lineIdx]) == 0 {
			continue
		}
		spans := lines[lineIdx]
		for i := 0; i < len(spans); i++ {
			affixRole := spans[i].role
			if affixRole != "syntaxPythonFString" && affixRole != "syntaxPythonBytes" {
				continue
			}
			// Find the quote character immediately following the affix.
			bStart := utf16ColumnToByteOffset(text, spans[i].end)
			if bStart >= len(text) || (text[bStart] != '"' && text[bStart] != '\'') {
				continue
			}
			quote := text[bStart]
			// Walk subsequent spans on this line until the closing quote span.
			interpDepth := 0
			opened := false
			for j := i + 1; j < len(spans); j++ {
				sp := &spans[j]
				bs := utf16ColumnToByteOffset(text, sp.start)
				be := utf16ColumnToByteOffset(text, sp.end)
				if bs < 0 || be > len(text) || be <= bs {
					continue
				}
				seg := text[bs:be]
				if sp.role == "syntaxEscape" && (seg == "{" || seg == "}") {
					if seg == "{" {
						interpDepth++
					} else if interpDepth > 0 {
						interpDepth--
					}
					continue
				}
				if interpDepth > 0 {
					continue
				}
				if sp.role == "syntaxString" {
					sp.role = affixRole
					if !opened && seg[0] == quote {
						opened = true
						if len(seg) >= 2 && seg[len(seg)-1] == quote {
							break
						}
					} else if opened && seg[len(seg)-1] == quote {
						break
					}
				} else if opened && sp.role != "syntaxEscape" {
					break
				}
			}
		}
		lines[lineIdx] = spans
	}

	// Pass 2: decorators, self/cls, __dunder__, builtins, classes, keyword args, attributes, constants.
	callParenDepth := 0
	inDefHeader := false
	for lineIdx, text := range sourceLines {
		if lineIdx >= len(lines) {
			break
		}
		spans := lines[lineIdx]
		trimmed := strings.TrimSpace(text)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "def ") || strings.HasPrefix(trimmed, "async def ") {
			inDefHeader = true
		} else if strings.HasPrefix(trimmed, "class ") {
			inDefHeader = false
			callParenDepth = 0
		}

		// Full decorator path (@dataclass, @app.route)
		if m := rePyDecorator.FindStringSubmatchIndex(text); len(m) >= 4 {
			sCol := workspace.UTF16Len(text[:m[2]])
			eCol := workspace.UTF16Len(text[:m[3]])
			spans = upsertSyntaxSpan(spans, sCol, eCol, "syntaxDecorator", false, false)
		}

		// Keyword arguments in calls (single-line AND multi-line inside parens) — skip def headers.
		if !inDefHeader {
			for _, m := range rePyKeywordArg.FindAllStringSubmatchIndex(text, -1) {
				if len(m) < 4 || (m[1] < len(text) && text[m[1]] == '=') {
					continue
				}
				word := text[m[2]:m[3]]
				if pyKeywords[word] {
					continue
				}
				sCol := workspace.UTF16Len(text[:m[2]])
				eCol := workspace.UTF16Len(text[:m[3]])
				if isProtectedSyntaxRole(spanRoleAtColumn(spans, sCol, eCol)) {
					continue
				}
				spans = upsertSyntaxSpan(spans, sCol, eCol, "syntaxKeywordArg", false, false)
			}
			if callParenDepth > 0 {
				if m := rePyLineKeywordArg.FindStringSubmatchIndex(text); len(m) >= 4 && !(m[1] < len(text) && text[m[1]] == '=') {
					word := text[m[2]:m[3]]
					if !pyKeywords[word] {
						sCol := workspace.UTF16Len(text[:m[2]])
						eCol := workspace.UTF16Len(text[:m[3]])
						if !isProtectedSyntaxRole(spanRoleAtColumn(spans, sCol, eCol)) {
							spans = upsertSyntaxSpan(spans, sCol, eCol, "syntaxKeywordArg", false, false)
						}
					}
				}
			}
		}

		// Track open call parentheses across lines (ignoring strings and comments).
		for byteIdx := 0; byteIdx < len(text); byteIdx++ {
			ch := text[byteIdx]
			if ch != '(' && ch != ')' && ch != ':' {
				continue
			}
			col := workspace.UTF16Len(text[:byteIdx])
			if isProtectedSyntaxRole(spanRoleAtColumn(spans, col, col+1)) {
				continue
			}
			switch ch {
			case '(':
				if !inDefHeader {
					callParenDepth++
				}
			case ')':
				if callParenDepth > 0 {
					callParenDepth--
				}
			case ':':
				if inDefHeader && callParenDepth == 0 {
					inDefHeader = false
				}
			}
		}

		// Attribute accesses (obj.attr) when not a method call (.foo()):
		// instance attributes follow --syn-python-instance-attribute (syntaxVariable),
		// while @property and class attributes (cls.attr / Class.attr) use syntaxProperty,
		// and ALL_CAPS attributes use italic syntaxConstant.
		for _, m := range rePyAttrAccess.FindAllStringSubmatchIndex(text, -1) {
			if len(m) < 6 {
				continue
			}
			owner := text[m[2]:m[3]]
			word := text[m[4]:m[5]]
			if rePyDunder.MatchString(word) || pyKeywords[word] {
				continue
			}
			after := m[5]
			if strings.HasPrefix(trimmed, "@") {
				continue
			}
			sCol := workspace.UTF16Len(text[:m[4]])
			eCol := workspace.UTF16Len(text[:m[5]])
			if isProtectedSyntaxRole(spanRoleAtColumn(spans, sCol, eCol)) {
				continue
			}
			if after < len(text) && text[after] == '(' {
				spans = upsertSyntaxSpan(spans, sCol, eCol, "syntaxFunctionCall", false, false)
				continue
			}
			switch {
			case propertyNames[word]:
				spans = upsertSyntaxSpan(spans, sCol, eCol, "syntaxProperty", false, false)
			case isAllCapsOrGoConst(word):
				spans = upsertSyntaxSpan(spans, sCol, eCol, "syntaxConstant", false, true)
			case owner == "cls" || declaredClasses[owner]:
				spans = upsertSyntaxSpan(spans, sCol, eCol, "syntaxProperty", false, false)
			default:
				spans = upsertSyntaxSpan(spans, sCol, eCol, "syntaxVariable", false, false)
			}
		}

		// Identifier-level semantic roles (self/cls, __dunder__, builtins, declared classes, ALL_CAPS constants).
		for _, loc := range rePyIdent.FindAllStringIndex(text, -1) {
			word := text[loc[0]:loc[1]]
			if pyKeywords[word] {
				continue
			}
			sCol := workspace.UTF16Len(text[:loc[0]])
			eCol := workspace.UTF16Len(text[:loc[1]])
			existing := spanRoleAtColumn(spans, sCol, eCol)
			if isProtectedSyntaxRole(existing) || existing == "syntaxDecorator" || existing == "syntaxKeywordArg" {
				continue
			}
			switch {
			case word == "self" || word == "cls":
				spans = upsertSyntaxSpan(spans, sCol, eCol, "syntaxSelf", false, false)
			case rePyDunder.MatchString(word):
				spans = upsertSyntaxSpan(spans, sCol, eCol, "syntaxMagic", false, false)
			case pyBuiltins[word]:
				if existing != "syntaxProperty" && existing != "syntaxFunction" && existing != "syntaxFunctionCall" {
					spans = upsertSyntaxSpan(spans, sCol, eCol, "syntaxBuiltin", false, false)
				}
			case declaredClasses[word]:
				if existing != "syntaxProperty" {
					spans = upsertSyntaxSpan(spans, sCol, eCol, "syntaxType", false, false)
				}
			case propertyNames[word] && existing == "syntaxFunction":
				spans = upsertSyntaxSpan(spans, sCol, eCol, "syntaxProperty", false, false)
			case isAllCapsOrGoConst(word) && len(word) >= 2 && existing != "syntaxProperty":
				spans = upsertSyntaxSpan(spans, sCol, eCol, "syntaxConstant", false, true)
			}
		}
		lines[lineIdx] = spans
	}
}

// applyJavaExtraSemanticRoles adds Javadoc/KDoc tag, value, and markup spans,
// static final constants, static fields/methods (italic), and instance field roles.
func applyJavaExtraSemanticRoles(source string, lines [][]editorSyntaxSpan) {
	sourceLines := strings.Split(source, "\n")
	constants := make(map[string]bool)
	staticFields := make(map[string]bool)
	staticMethods := make(map[string]bool)
	fields := make(map[string]bool)
	for _, m := range reJavaConstDecl.FindAllStringSubmatch(source, -1) {
		constants[m[1]] = true
	}
	for _, line := range sourceLines {
		if m := reJavaStaticField.FindStringSubmatch(line); len(m) >= 2 && !constants[m[1]] {
			staticFields[m[1]] = true
		}
		if m := reJavaStaticMethod.FindStringSubmatch(line); len(m) >= 2 {
			staticMethods[m[1]] = true
		}
		if m := reJavaFieldDecl.FindStringSubmatch(line); len(m) >= 2 && !constants[m[1]] && !staticFields[m[1]] {
			fields[m[1]] = true
		}
	}
	inJavadoc := false
	for lineIdx, text := range sourceLines {
		if lineIdx >= len(lines) {
			break
		}
		spans := lines[lineIdx]
		if strings.Contains(text, "/**") && !strings.Contains(text, "/**/") {
			inJavadoc = true
		}
		if inJavadoc {
			for i := range spans {
				if spans[i].role == "syntaxComment" {
					spans[i].role = "syntaxDocComment"
					spans[i].italic = true
				}
			}
			for _, m := range reJavadocTag.FindAllStringIndex(text, -1) {
				sCol := workspace.UTF16Len(text[:m[0]])
				eCol := workspace.UTF16Len(text[:m[1]])
				spans = append(spans, editorSyntaxSpan{start: sCol, end: eCol, role: "syntaxDocTag"})
			}
			for _, m := range reJavadocParamName.FindAllStringSubmatchIndex(text, -1) {
				if len(m) >= 4 {
					sCol := workspace.UTF16Len(text[:m[2]])
					eCol := workspace.UTF16Len(text[:m[3]])
					spans = append(spans, editorSyntaxSpan{start: sCol, end: eCol, role: "syntaxDocTagValue"})
				}
			}
			for _, m := range reJavadocMarkup.FindAllStringIndex(text, -1) {
				sCol := workspace.UTF16Len(text[:m[0]])
				eCol := workspace.UTF16Len(text[:m[1]])
				spans = append(spans, editorSyntaxSpan{start: sCol, end: eCol, role: "syntaxDocMarkup"})
			}
			if strings.Contains(text, "*/") {
				inJavadoc = false
			}
			lines[lineIdx] = spans
			continue
		}
		if len(constants) > 0 || len(staticFields) > 0 || len(staticMethods) > 0 || len(fields) > 0 {
			for _, loc := range reJavaIdentToken.FindAllStringIndex(text, -1) {
				word := text[loc[0]:loc[1]]
				sCol := workspace.UTF16Len(text[:loc[0]])
				eCol := workspace.UTF16Len(text[:loc[1]])
				existing := spanRoleAtColumn(spans, sCol, eCol)
				if isProtectedSyntaxRole(existing) || existing == "syntaxDecorator" {
					continue
				}
				if staticMethods[word] && existing == "syntaxFunction" {
					spans = upsertSyntaxSpan(spans, sCol, eCol, "syntaxFunction", false, true)
					continue
				}
				if existing == "syntaxFunction" {
					continue
				}
				role := ""
				italic := false
				switch {
				case constants[word]:
					role, italic = "syntaxConstant", true
				case staticFields[word]:
					role, italic = "syntaxStaticField", true
				case fields[word]:
					role = "syntaxProperty"
				}
				if role == "" {
					continue
				}
				spans = upsertSyntaxSpan(spans, sCol, eCol, role, false, italic)
			}
		}
		lines[lineIdx] = spans
	}
}

// applyWebStormSemanticRoles enriches TypeScript / JavaScript / TSX / JSX with
// interface/type names, stdlib built-in types, constants, static methods, JSDoc
// tags, and object property roles.
func applyWebStormSemanticRoles(source string, lines [][]editorSyntaxSpan, language string) {
	sourceLines := strings.Split(source, "\n")
	declaredTypes := make(map[string]bool)
	declaredConsts := make(map[string]bool)
	staticMethods := make(map[string]bool)
	for _, m := range reTSInterfaceType.FindAllStringSubmatch(source, -1) {
		declaredTypes[m[1]] = true
	}
	for _, m := range reTSConstDecl.FindAllStringSubmatch(source, -1) {
		declaredConsts[m[1]] = true
	}
	for _, m := range reTSStaticMethod.FindAllStringSubmatch(source, -1) {
		staticMethods[m[1]] = true
	}
	isTS := strings.HasPrefix(strings.ToLower(language), "ts") || strings.Contains(strings.ToLower(language), "typescript")
	inJSDoc := false
	for lineIdx, text := range sourceLines {
		if lineIdx >= len(lines) {
			break
		}
		spans := lines[lineIdx]
		if strings.Contains(text, "/**") && !strings.Contains(text, "/**/") {
			inJSDoc = true
		}
		if inJSDoc {
			for i := range spans {
				if spans[i].role == "syntaxComment" {
					spans[i].role = "syntaxDocComment"
					spans[i].italic = true
				}
			}
			for _, m := range reJavadocTag.FindAllStringIndex(text, -1) {
				sCol := workspace.UTF16Len(text[:m[0]])
				eCol := workspace.UTF16Len(text[:m[1]])
				spans = append(spans, editorSyntaxSpan{start: sCol, end: eCol, role: "syntaxDocTag"})
			}
			if strings.Contains(text, "*/") {
				inJSDoc = false
			}
			lines[lineIdx] = spans
			continue
		}
		// Property accesses (item.score, item.title) when not followed by '('
		for _, m := range reTSPropAccess.FindAllStringSubmatchIndex(text, -1) {
			if len(m) < 4 {
				continue
			}
			after := m[3]
			if after < len(text) && text[after] == '(' {
				continue
			}
			sCol := workspace.UTF16Len(text[:m[2]])
			eCol := workspace.UTF16Len(text[:m[3]])
			if isProtectedSyntaxRole(spanRoleAtColumn(spans, sCol, eCol)) {
				continue
			}
			spans = upsertSyntaxSpan(spans, sCol, eCol, "syntaxProperty", false, false)
		}
		// Object literal keys ({ title: ... })
		for _, m := range reTSObjKey.FindAllStringSubmatchIndex(text, -1) {
			if len(m) < 4 || (m[1] < len(text) && text[m[1]] == ':') {
				continue
			}
			sCol := workspace.UTF16Len(text[:m[2]])
			eCol := workspace.UTF16Len(text[:m[3]])
			existing := spanRoleAtColumn(spans, sCol, eCol)
			if isProtectedSyntaxRole(existing) {
				continue
			}
			spans = upsertSyntaxSpan(spans, sCol, eCol, "syntaxProperty", false, false)
		}
		// Declared types, TS primitive/stdlib types, constants, and static methods.
		for _, loc := range reJavaIdentToken.FindAllStringIndex(text, -1) {
			word := text[loc[0]:loc[1]]
			sCol := workspace.UTF16Len(text[:loc[0]])
			eCol := workspace.UTF16Len(text[:loc[1]])
			existing := spanRoleAtColumn(spans, sCol, eCol)
			if isProtectedSyntaxRole(existing) || existing == "syntaxTag" {
				continue
			}
			if staticMethods[word] && existing == "syntaxFunction" {
				spans = upsertSyntaxSpan(spans, sCol, eCol, "syntaxFunction", false, true)
				continue
			}
			if existing == "syntaxProperty" || existing == "syntaxFunction" {
				continue
			}
			role := ""
			italic := false
			switch {
			case declaredConsts[word]:
				role, italic = "syntaxConstant", true
			case declaredTypes[word]:
				role = "syntaxType"
			case isTS && tsPrimitiveTypes[word]:
				role = "syntaxType"
			case isTS && tsBuiltinTypes[word]:
				role = "syntaxBuiltinType"
			}
			if role == "" {
				continue
			}
			spans = upsertSyntaxSpan(spans, sCol, eCol, role, false, italic)
		}
		lines[lineIdx] = spans
	}
}

// applyRustSemanticRoles enriches Rust with lifetimes ('a), macros (println!),
// attributes (#[derive(...)]), constants (italic), and user types.
func applyRustSemanticRoles(source string, lines [][]editorSyntaxSpan) {
	sourceLines := strings.Split(source, "\n")
	declaredTypes := make(map[string]bool)
	declaredConsts := make(map[string]bool)
	for _, m := range reRustTypeDecl.FindAllStringSubmatch(source, -1) {
		declaredTypes[m[1]] = true
	}
	for _, m := range reRustConstDecl.FindAllStringSubmatch(source, -1) {
		declaredConsts[m[1]] = true
	}
	for lineIdx, text := range sourceLines {
		if lineIdx >= len(lines) {
			break
		}
		spans := lines[lineIdx]
		trimmed := strings.TrimSpace(text)
		if strings.HasPrefix(trimmed, "///") || strings.HasPrefix(trimmed, "//!") {
			for i := range spans {
				if spans[i].role == "syntaxComment" {
					spans[i].role = "syntaxDocComment"
					spans[i].italic = true
				}
			}
			lines[lineIdx] = spans
			continue
		}
		for _, m := range reRustAttr.FindAllStringIndex(text, -1) {
			sCol := workspace.UTF16Len(text[:m[0]])
			eCol := workspace.UTF16Len(text[:m[1]])
			existing := spanRoleAtColumn(spans, sCol, eCol)
			if existing == "syntaxString" || existing == "syntaxDocComment" {
				continue
			}
			spans = upsertSyntaxSpan(spans, sCol, eCol, "syntaxDecorator", false, false)
		}
		for _, m := range reRustLifetime.FindAllStringIndex(text, -1) {
			if m[1] < len(text) && text[m[1]] == '\'' {
				continue
			}
			sCol := workspace.UTF16Len(text[:m[0]])
			eCol := workspace.UTF16Len(text[:m[1]])
			existing := spanRoleAtColumn(spans, sCol, eCol)
			if existing == "syntaxComment" || existing == "syntaxDocComment" || existing == "syntaxString" {
				continue
			}
			spans = upsertSyntaxSpan(spans, sCol, eCol, "syntaxLifetime", false, false)
		}
		for _, m := range reRustMacro.FindAllStringSubmatchIndex(text, -1) {
			if len(m) < 4 {
				continue
			}
			sCol := workspace.UTF16Len(text[:m[2]])
			eCol := workspace.UTF16Len(text[:m[3]])
			if isProtectedSyntaxRole(spanRoleAtColumn(spans, sCol, eCol)) {
				continue
			}
			spans = upsertSyntaxSpan(spans, sCol, eCol, "syntaxMacro", false, false)
		}
		if len(declaredTypes) > 0 || len(declaredConsts) > 0 {
			for _, loc := range reJavaIdentToken.FindAllStringIndex(text, -1) {
				word := text[loc[0]:loc[1]]
				role := ""
				italic := false
				if declaredConsts[word] {
					role, italic = "syntaxConstant", true
				} else if declaredTypes[word] {
					role = "syntaxType"
				}
				if role == "" {
					continue
				}
				sCol := workspace.UTF16Len(text[:loc[0]])
				eCol := workspace.UTF16Len(text[:loc[1]])
				if isProtectedSyntaxRole(spanRoleAtColumn(spans, sCol, eCol)) {
					continue
				}
				spans = upsertSyntaxSpan(spans, sCol, eCol, role, false, italic)
			}
		}
		lines[lineIdx] = spans
	}
}

// applyCLionSemanticRoles enriches C/C++ with CLion preprocessor directives,
// macros, namespaces, and struct/class/enum types.
func applyCLionSemanticRoles(source string, lines [][]editorSyntaxSpan) {
	sourceLines := strings.Split(source, "\n")
	macros := make(map[string]bool)
	types := make(map[string]bool)
	for _, line := range sourceLines {
		if m := reCDefineMacro.FindStringSubmatch(line); len(m) >= 2 {
			macros[m[1]] = true
		}
	}
	for _, m := range reCTypeDecl.FindAllStringSubmatch(source, -1) {
		types[m[1]] = true
	}
	for lineIdx, text := range sourceLines {
		if lineIdx >= len(lines) {
			break
		}
		spans := lines[lineIdx]
		if m := reCPreproc.FindStringSubmatchIndex(text); len(m) >= 4 {
			sCol := workspace.UTF16Len(text[:m[2]])
			eCol := workspace.UTF16Len(text[:m[3]])
			spans = upsertSyntaxSpan(spans, sCol, eCol, "syntaxPreprocessor", false, false)
		}
		if m := reCDefineMacro.FindStringSubmatchIndex(text); len(m) >= 4 {
			sCol := workspace.UTF16Len(text[:m[2]])
			eCol := workspace.UTF16Len(text[:m[3]])
			spans = upsertSyntaxSpan(spans, sCol, eCol, "syntaxMacro", false, false)
		}
		for _, m := range reCNamespaceUse.FindAllStringSubmatchIndex(text, -1) {
			if len(m) < 4 {
				continue
			}
			sCol := workspace.UTF16Len(text[:m[2]])
			eCol := workspace.UTF16Len(text[:m[3]])
			if isProtectedSyntaxRole(spanRoleAtColumn(spans, sCol, eCol)) {
				continue
			}
			spans = upsertSyntaxSpan(spans, sCol, eCol, "syntaxPackage", false, false)
		}
		for _, loc := range reJavaIdentToken.FindAllStringIndex(text, -1) {
			word := text[loc[0]:loc[1]]
			role := ""
			switch {
			case macros[word] || (len(word) >= 3 && isAllCapsOrGoConst(word)):
				role = "syntaxMacro"
			case types[word]:
				role = "syntaxType"
			}
			if role == "" {
				continue
			}
			sCol := workspace.UTF16Len(text[:loc[0]])
			eCol := workspace.UTF16Len(text[:loc[1]])
			existing := spanRoleAtColumn(spans, sCol, eCol)
			if isProtectedSyntaxRole(existing) || existing == "syntaxPreprocessor" || existing == "syntaxPackage" {
				continue
			}
			spans = upsertSyntaxSpan(spans, sCol, eCol, role, false, false)
		}
		lines[lineIdx] = spans
	}
}

// Keep slices import used for potential span sorting helpers.
var _ = slices.Sort[[]int]
