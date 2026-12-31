package workspace

import (
	"cmp"
	"context"
	"hash/fnv"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// JavaGutterKind identifies the inheritance/implementation navigation role of a Java gutter marker.
type JavaGutterKind string

const (
	// JavaGutterImplemented marks an interface/class or method that has implementing/overriding subtypes.
	JavaGutterImplemented JavaGutterKind = "java-implemented"
	// JavaGutterImplementing marks a class/interface or method that implements/overrides a supertype declaration.
	JavaGutterImplementing JavaGutterKind = "java-implementing"
)

// JavaTypeKind classifies a declared Java type.
type JavaTypeKind string

const (
	JavaTypeInterface JavaTypeKind = "interface"
	JavaTypeClass     JavaTypeKind = "class"
	JavaTypeEnum      JavaTypeKind = "enum"
	JavaTypeRecord    JavaTypeKind = "record"
)

// JavaNavigationTarget points to a Java type or method declaration in the workspace.
type JavaNavigationTarget struct {
	Label  string // e.g. "OrderServiceImpl" or "OrderServiceImpl.create()"
	Detail string // Project-relative slash path
	File   string // Project-relative slash path
	Line   int    // Zero-based line
	Column int    // Zero-based UTF-16 column
}

// JavaGutterMarker describes one implementation/overriding gutter icon on a specific line of a Java file.
type JavaGutterMarker struct {
	Kind       JavaGutterKind
	Line       int
	SymbolName string
	Targets    []JavaNavigationTarget
}

// JavaParsedMethod describes a parsed member method of a Java type.
type JavaParsedMethod struct {
	Name       string
	ParamCount int
	ParamTypes []string
	TypeParams []string
	Line       int
	Column     int
	IsStatic   bool
	IsPrivate  bool
	IsAbstract bool
	IsDefault  bool
}

// JavaParsedType describes a parsed Java type declaration and its methods.
type JavaParsedType struct {
	Kind          JavaTypeKind
	Name          string
	QualifiedName string
	Package       string
	File          string
	Line          int
	Column        int
	IsAbstract    bool
	TypeParams    []string
	Extends       []string
	Implements    []string
	Methods       []JavaParsedMethod
}

// JavaParsedFile holds all package, import, and type declarations parsed from a single .java file.
type JavaParsedFile struct {
	File      string
	Package   string
	Imports   map[string]string // SimpleName -> FQN
	Wildcards []string          // Package prefixes from `import foo.bar.*;`
	Types     []JavaParsedType
}

// JavaHierarchyModel holds the resolved type inheritance/implementation graph for a workspace.
type JavaHierarchyModel struct {
	byFile    map[string][]int // relPath -> indices into types
	types     []JavaParsedType
	byFQN     map[string][]int
	bySimple  map[string][]int
	directSub map[int][]int // superIdx -> direct subtype indices
	directSup map[int][]int // subIdx -> direct supertype indices
}

type javaTokKind uint8

const (
	jTokIdent javaTokKind = iota
	jTokPunct
)

type javaTok struct {
	kind javaTokKind
	text string
	line int
	col  int // UTF-16 column
}

func isJavaIdentStart(r rune) bool {
	return r == '_' || r == '$' || unicode.IsLetter(r)
}

func isJavaIdentPart(r rune) bool {
	return r == '_' || r == '$' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

func utf16RuneWidth(r rune) int {
	if r > 0xFFFF {
		return 2
	}
	return 1
}

// lexJavaTokens tokenizes Java source while skipping comments, string literals,
// text blocks, and char literals and preserving exact 0-based line and UTF-16 column.
func lexJavaTokens(src string) []javaTok {
	return lexJavaTokensInto(src, nil)
}

func lexJavaTokensInto(src string, dst []javaTok) []javaTok {
	need := len(src)/8 + 16
	var tokens []javaTok
	if cap(dst) >= need {
		tokens = dst[:0]
	} else {
		tokens = make([]javaTok, 0, need)
	}
	line := 0
	col := 0
	n := len(src)
	i := 0
	for i < n {
		b := src[i]
		if b == '\n' {
			line++
			col = 0
			i++
			continue
		}
		if b == '\r' {
			i++
			continue
		}
		if b == ' ' || b == '\t' || b == '\f' || b == '\v' {
			col++
			i++
			continue
		}
		// Comments
		if b == '/' && i+1 < n {
			next := src[i+1]
			if next == '/' {
				i += 2
				col += 2
				for i < n && src[i] != '\n' {
					r, sz := utf8.DecodeRuneInString(src[i:])
					i += sz
					col += utf16RuneWidth(r)
				}
				continue
			}
			if next == '*' {
				i += 2
				col += 2
				for i < n {
					if src[i] == '*' && i+1 < n && src[i+1] == '/' {
						i += 2
						col += 2
						break
					}
					if src[i] == '\n' {
						line++
						col = 0
						i++
						continue
					}
					r, sz := utf8.DecodeRuneInString(src[i:])
					i += sz
					col += utf16RuneWidth(r)
				}
				continue
			}
		}
		// Text block """...""" or double-quoted string "..."
		if b == '"' {
			if i+2 < n && src[i+1] == '"' && src[i+2] == '"' {
				i += 3
				col += 3
				for i < n {
					if src[i] == '\\' && i+1 < n {
						if src[i+1] == '\n' {
							line++
							col = 0
							i += 2
							continue
						}
						r, sz := utf8.DecodeRuneInString(src[i+1:])
						i += 1 + sz
						col += 1 + utf16RuneWidth(r)
						continue
					}
					if src[i] == '"' && i+2 < n && src[i+1] == '"' && src[i+2] == '"' {
						i += 3
						col += 3
						break
					}
					if src[i] == '\n' {
						line++
						col = 0
						i++
						continue
					}
					r, sz := utf8.DecodeRuneInString(src[i:])
					i += sz
					col += utf16RuneWidth(r)
				}
				continue
			}
			i++
			col++
			for i < n {
				if src[i] == '\\' && i+1 < n {
					if src[i+1] == '\n' {
						line++
						col = 0
						i += 2
						continue
					}
					r, sz := utf8.DecodeRuneInString(src[i+1:])
					i += 1 + sz
					col += 1 + utf16RuneWidth(r)
					continue
				}
				if src[i] == '"' {
					i++
					col++
					break
				}
				if src[i] == '\n' {
					line++
					col = 0
					i++
					break
				}
				r, sz := utf8.DecodeRuneInString(src[i:])
				i += sz
				col += utf16RuneWidth(r)
			}
			continue
		}
		// Char literal '...'
		if b == '\'' {
			i++
			col++
			for i < n {
				if src[i] == '\\' && i+1 < n {
					r, sz := utf8.DecodeRuneInString(src[i+1:])
					i += 1 + sz
					col += 1 + utf16RuneWidth(r)
					continue
				}
				if src[i] == '\'' {
					i++
					col++
					break
				}
				if src[i] == '\n' {
					line++
					col = 0
					i++
					break
				}
				r, sz := utf8.DecodeRuneInString(src[i:])
				i += sz
				col += utf16RuneWidth(r)
			}
			continue
		}
		// ASCII identifier fast path
		if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_' || b == '$' {
			start := i
			startCol := col
			i++
			col++
			for i < n {
				c := src[i]
				if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '$' {
					i++
					col++
					continue
				}
				if c >= utf8.RuneSelf {
					r, sz := utf8.DecodeRuneInString(src[i:])
					if isJavaIdentPart(r) {
						i += sz
						col += utf16RuneWidth(r)
						continue
					}
				}
				break
			}
			tokens = append(tokens, javaTok{kind: jTokIdent, text: src[start:i], line: line, col: startCol})
			continue
		}
		// Punctuation we care about
		switch b {
		case '{', '}', '(', ')', '[', ']', '<', '>', ';', ',', '.', '@', '=', ':', '*', '?', '&':
			tokens = append(tokens, javaTok{kind: jTokPunct, text: src[i : i+1], line: line, col: col})
			i++
			col++
			continue
		}
		// Non-ASCII identifier or other rune
		if b >= utf8.RuneSelf {
			r, sz := utf8.DecodeRuneInString(src[i:])
			if isJavaIdentStart(r) {
				start := i
				startCol := col
				i += sz
				col += utf16RuneWidth(r)
				for i < n {
					r2, sz2 := utf8.DecodeRuneInString(src[i:])
					if !isJavaIdentPart(r2) {
						break
					}
					i += sz2
					col += utf16RuneWidth(r2)
				}
				tokens = append(tokens, javaTok{kind: jTokIdent, text: src[start:i], line: line, col: startCol})
				continue
			}
			i += sz
			col += utf16RuneWidth(r)
			continue
		}
		// Numbers / operators (skip)
		i++
		col++
	}
	return tokens
}

func skipJavaBalanced(toks []javaTok, i int, open, close string) int {
	if i >= len(toks) || toks[i].text != open {
		return i
	}
	depth := 0
	for i < len(toks) {
		if toks[i].text == open {
			depth++
		} else if toks[i].text == close {
			depth--
			if depth == 0 {
				return i + 1
			}
		}
		i++
	}
	return i
}

// skipJavaAngles skips balanced `<...>` generic arguments/parameters, bailing out
// safely if an unexpected statement terminator `{`, `}`, `;` is encountered.
func skipJavaAngles(toks []javaTok, i int) int {
	if i >= len(toks) || toks[i].text != "<" {
		return i
	}
	depth := 0
	j := i
	for j < len(toks) {
		t := toks[j].text
		if t == "<" {
			depth++
		} else if t == ">" {
			depth--
			if depth == 0 {
				return j + 1
			}
		} else if t == ";" || t == "{" || t == "}" {
			return i + 1
		}
		j++
	}
	return i + 1
}

// skipJavaAnnotation skips `@Anno` or `@pkg.Anno(...)` starting at `@`.
func skipJavaAnnotation(toks []javaTok, i int) int {
	if i >= len(toks) || toks[i].text != "@" {
		return i
	}
	i++
	// Consume qualified annotation name
	for i < len(toks) && toks[i].kind == jTokIdent {
		i++
		if i < len(toks) && toks[i].text == "." {
			i++
		} else {
			break
		}
	}
	if i < len(toks) && toks[i].text == "(" {
		i = skipJavaBalanced(toks, i, "(", ")")
	}
	return i
}

// parseJavaTypeRefList parses comma-separated Java type references (e.g. `Foo<A, B>, com.bar.Baz<C>`),
// stopping at `{`, `;`, `implements`, `extends`, or `permits`.
func parseJavaTypeRefList(toks []javaTok, i int) ([]string, int) {
	var refs []string
	for i < len(toks) {
		t := toks[i]
		if t.text == "{" || t.text == ";" {
			break
		}
		if t.kind == jTokIdent && (t.text == "implements" || t.text == "extends" || t.text == "permits") {
			break
		}
		if t.text == "@" {
			i = skipJavaAnnotation(toks, i)
			continue
		}
		if t.text == "," {
			i++
			continue
		}
		if t.kind != jTokIdent {
			i++
			continue
		}
		var sb strings.Builder
		sb.WriteString(t.text)
		i++
		for i+1 < len(toks) && toks[i].text == "." && toks[i+1].kind == jTokIdent {
			sb.WriteByte('.')
			sb.WriteString(toks[i+1].text)
			i += 2
		}
		if i < len(toks) && toks[i].text == "<" {
			i = skipJavaAngles(toks, i)
		}
		// Handle nested inner type after generic outer, e.g. Outer<T>.Inner
		for i+1 < len(toks) && toks[i].text == "." && toks[i+1].kind == jTokIdent {
			sb.WriteByte('.')
			sb.WriteString(toks[i+1].text)
			i += 2
			if i < len(toks) && toks[i].text == "<" {
				i = skipJavaAngles(toks, i)
			}
		}
		if name := sb.String(); name != "" {
			refs = append(refs, name)
		}
	}
	return refs, i
}

// parseJavaTypeParamNames extracts type parameter identifiers from `<T, U extends Foo>`,
// returning the names and the token index immediately after the closing `>`.
func parseJavaTypeParamNames(toks []javaTok, openIdx int) ([]string, int) {
	if openIdx >= len(toks) || toks[openIdx].text != "<" {
		return nil, openIdx
	}
	endIdx := skipJavaAngles(toks, openIdx)
	if endIdx <= openIdx+1 {
		return nil, endIdx
	}
	var names []string
	depth := 1
	expectName := true
	i := openIdx + 1
	limit := endIdx - 1
	for i < limit {
		t := toks[i]
		if t.text == "@" && depth == 1 {
			i = skipJavaAnnotation(toks, i)
			continue
		}
		switch t.text {
		case "<":
			depth++
			i++
		case ">":
			depth--
			i++
		case ",":
			if depth == 1 {
				expectName = true
			}
			i++
		default:
			if depth == 1 && expectName && t.kind == jTokIdent {
				names = append(names, t.text)
				expectName = false
			}
			i++
		}
	}
	return names, endIdx
}

// parseJavaParamType extracts a normalized simple type name (preserving array/varargs dims)
// from a single formal parameter token slice, e.g. `@NotNull java.util.List<String> x` -> `"List"`,
// `byte[] buf` or `byte buf[]` -> `"byte[]"`, `String... args` -> `"String[]"`.
func parseJavaParamType(seg []javaTok) (string, bool) {
	if len(seg) == 0 {
		return "", false
	}
	// Java 8 receiver parameter (`Outer.this` / `MyClass this`) does not count as a formal parameter.
	if seg[len(seg)-1].kind == jTokIdent && seg[len(seg)-1].text == "this" {
		return "", false
	}
	i := 0
	for i < len(seg) {
		if seg[i].text == "@" {
			i = skipJavaAnnotation(seg, i)
			continue
		}
		if seg[i].kind == jTokIdent && seg[i].text == "final" {
			i++
			continue
		}
		break
	}
	if i >= len(seg) || seg[i].kind != jTokIdent {
		return "", true
	}
	baseName := seg[i].text
	i++
	for i < len(seg) {
		if seg[i].text == "." && i+1 < len(seg) && seg[i+1].kind == jTokIdent {
			baseName = seg[i+1].text
			i += 2
			continue
		}
		if seg[i].text == "<" {
			i = skipJavaAngles(seg, i)
			continue
		}
		if seg[i].text == "@" {
			i = skipJavaAnnotation(seg, i)
			continue
		}
		break
	}
	dims := 0
	for i < len(seg) {
		if seg[i].text == "@" {
			i = skipJavaAnnotation(seg, i)
			continue
		}
		if seg[i].text == "[" {
			dims++
			i = skipJavaBalanced(seg, i, "[", "]")
			continue
		}
		if seg[i].text == "." && i+2 < len(seg) && seg[i+1].text == "." && seg[i+2].text == "." {
			dims++
			i += 3
			continue
		}
		i++
	}
	if dims > 0 {
		baseName += strings.Repeat("[]", dims)
	}
	return baseName, true
}

// parseJavaParams extracts normalized parameter types inside `(...)`, where toks[openIdx].text == "(".
func parseJavaParams(toks []javaTok, openIdx int) ([]string, int) {
	if openIdx >= len(toks) || toks[openIdx].text != "(" {
		return nil, openIdx
	}
	i := openIdx + 1
	if i < len(toks) && toks[i].text == ")" {
		return nil, i + 1
	}
	parenDepth := 1
	angleDepth := 0
	braceDepth := 0
	segStart := i
	var params []string
	flushSeg := func(end int) {
		if end <= segStart {
			return
		}
		if typ, ok := parseJavaParamType(toks[segStart:end]); ok {
			params = append(params, typ)
		}
	}
	for i < len(toks) && parenDepth > 0 {
		t := toks[i].text
		switch t {
		case "(":
			parenDepth++
		case ")":
			parenDepth--
			if parenDepth == 0 {
				flushSeg(i)
				return params, i + 1
			}
		case "<":
			// Only track generic type-argument angle brackets at top-level parameter depth
			// so comparison operators inside annotation expressions like `@Guard(1 < 2)`
			// never swallow subsequent parameter commas.
			if parenDepth == 1 && braceDepth == 0 {
				angleDepth++
			}
		case ">":
			if parenDepth == 1 && braceDepth == 0 && angleDepth > 0 {
				angleDepth--
			}
		case "{":
			braceDepth++
		case "}":
			if braceDepth > 0 {
				braceDepth--
			}
		case ",":
			if parenDepth == 1 && angleDepth == 0 && braceDepth == 0 {
				flushSeg(i)
				segStart = i + 1
			}
		}
		i++
	}
	flushSeg(i)
	return params, i
}

var javaModifiers = map[string]bool{
	"public":       true,
	"protected":    true,
	"private":      true,
	"static":       true,
	"final":        true,
	"abstract":     true,
	"default":      true,
	"synchronized": true,
	"native":       true,
	"strictfp":     true,
	"transient":    true,
	"volatile":     true,
	"sealed":       true,
}

var javaNonMethodKeywords = map[string]bool{
	"if": true, "for": true, "while": true, "switch": true, "catch": true,
	"synchronized": true, "return": true, "new": true, "throw": true,
	"assert": true, "super": true, "this": true, "class": true,
	"interface": true, "enum": true,
}

func pruneUnusedHierarchyImports(pf *JavaParsedFile) {
	if pf == nil || (len(pf.Imports) == 0 && len(pf.Wildcards) == 0) {
		return
	}
	hasSuper := false
	for i := range pf.Types {
		if len(pf.Types[i].Extends) > 0 || len(pf.Types[i].Implements) > 0 {
			hasSuper = true
			break
		}
	}
	if !hasSuper {
		pf.Imports = nil
		pf.Wildcards = nil
		return
	}
	if len(pf.Imports) == 0 {
		return
	}
	var kept map[string]string
	keepRef := func(ref string) {
		if fqn, ok := pf.Imports[ref]; ok {
			if kept == nil {
				kept = make(map[string]string, 2)
			}
			kept[ref] = fqn
		}
		if dot := strings.IndexByte(ref, '.'); dot > 0 {
			head := ref[:dot]
			if fqn, ok := pf.Imports[head]; ok {
				if kept == nil {
					kept = make(map[string]string, 2)
				}
				kept[head] = fqn
			}
		}
	}
	for i := range pf.Types {
		for _, ref := range pf.Types[i].Extends {
			keepRef(ref)
		}
		for _, ref := range pf.Types[i].Implements {
			keepRef(ref)
		}
	}
	pf.Imports = kept
}

// ParseJavaHierarchyFile parses package, imports, type declarations, and member methods from Java source.
func ParseJavaHierarchyFile(relPath, src string) JavaParsedFile {
	pf, _ := parseJavaHierarchyFileWithScratch(relPath, src, nil, newStringInterner(32))
	return pf
}

func canonicalJavaTypeKind(tok string) JavaTypeKind {
	switch tok {
	case "interface":
		return JavaTypeInterface
	case "class":
		return JavaTypeClass
	case "enum":
		return JavaTypeEnum
	case "record":
		return JavaTypeRecord
	default:
		return JavaTypeKind(strings.Clone(tok))
	}
}

func parseJavaHierarchyFileWithScratch(relPath, src string, tokBuf []javaTok, intern *stringInterner) (JavaParsedFile, []javaTok) {
	fileRel := strings.Clone(filepath.ToSlash(filepath.Clean(relPath)))
	out := JavaParsedFile{
		File: fileRel,
	}
	if !strings.Contains(src, "class") && !strings.Contains(src, "interface") &&
		!strings.Contains(src, "enum") && !strings.Contains(src, "record") {
		return out, tokBuf
	}
	toks := lexJavaTokensInto(src, tokBuf)
	tokBuf = toks
	n := len(toks)

	type openType struct {
		idx          int
		bodyDepth    int
		inEnumConsts bool
	}
	var stack []openType
	braceDepth := 0

	// Modifiers accumulated for the upcoming declaration at the current scope.
	var modStatic, modPrivate, modAbstract, modDefault bool
	resetMods := func() {
		modStatic = false
		modPrivate = false
		modAbstract = false
		modDefault = false
	}

	i := 0
	for i < n {
		t := toks[i]

		// Track brace closing and pop types whose bodies ended.
		if t.text == "}" {
			braceDepth--
			for len(stack) > 0 && braceDepth < stack[len(stack)-1].bodyDepth {
				stack = stack[:len(stack)-1]
			}
			resetMods()
			i++
			continue
		}

		// Package declaration at top level
		if braceDepth == 0 && t.kind == jTokIdent && t.text == "package" {
			i++
			var sb strings.Builder
			for i < n && toks[i].text != ";" && toks[i].text != "{" {
				if toks[i].kind == jTokIdent || toks[i].text == "." {
					sb.WriteString(toks[i].text)
				}
				i++
			}
			out.Package = intern.intern(sb.String())
			if i < n && toks[i].text == ";" {
				i++
			}
			resetMods()
			continue
		}

		// Import declaration at top level
		if braceDepth == 0 && t.kind == jTokIdent && t.text == "import" {
			i++
			isStatic := false
			if i < n && toks[i].kind == jTokIdent && toks[i].text == "static" {
				isStatic = true
				i++
			}
			var sb strings.Builder
			for i < n && toks[i].text != ";" && toks[i].text != "{" {
				if toks[i].kind == jTokIdent || toks[i].text == "." || toks[i].text == "*" {
					sb.WriteString(toks[i].text)
				}
				i++
			}
			if i < n && toks[i].text == ";" {
				i++
			}
			if !isStatic {
				imp := intern.intern(sb.String())
				if prefix, ok := strings.CutSuffix(imp, ".*"); ok {
					out.Wildcards = append(out.Wildcards, intern.intern(prefix))
				} else if idx := strings.LastIndexByte(imp, '.'); idx >= 0 && idx+1 < len(imp) {
					if out.Imports == nil {
						out.Imports = make(map[string]string)
					}
					out.Imports[intern.intern(imp[idx+1:])] = imp
				}
			}
			resetMods()
			continue
		}

		// Inside an enum's constant list (before `;`), skip enum constants and their bodies.
		if len(stack) > 0 && braceDepth == stack[len(stack)-1].bodyDepth && stack[len(stack)-1].inEnumConsts {
			if t.text == ";" {
				stack[len(stack)-1].inEnumConsts = false
				resetMods()
				i++
				continue
			}
			if t.text == "(" {
				i = skipJavaBalanced(toks, i, "(", ")")
				continue
			}
			if t.text == "{" {
				i = skipJavaBalanced(toks, i, "{", "}")
				continue
			}
			i++
			continue
		}

		// Skip annotations (and `@interface` annotation type declarations!)
		if t.text == "@" {
			if i+1 < n && toks[i+1].kind == jTokIdent && toks[i+1].text == "interface" {
				// Skip `@interface Name { ... }` body completely.
				i += 2
				for i < n && toks[i].text != "{" && toks[i].text != ";" {
					i++
				}
				if i < n && toks[i].text == "{" {
					i = skipJavaBalanced(toks, i, "{", "}")
				} else if i < n {
					i++
				}
				resetMods()
				continue
			}
			i = skipJavaAnnotation(toks, i)
			continue
		}

		// Skip stray semicolons
		if t.text == ";" {
			resetMods()
			i++
			continue
		}

		// Handle non-sealed hyphenated modifier (`non` `-` `sealed` -> lexer skips `-`, leaves `non` `sealed`)
		if t.kind == jTokIdent && t.text == "non" && i+1 < n && toks[i+1].kind == jTokIdent && toks[i+1].text == "sealed" {
			i += 2
			continue
		}

		// Accumulate declaration modifiers
		if t.kind == jTokIdent && javaModifiers[t.text] {
			switch t.text {
			case "static":
				modStatic = true
			case "private":
				modPrivate = true
			case "abstract":
				modAbstract = true
			case "default":
				modDefault = true
			}
			i++
			continue
		}

		// Static / instance initializer block at class body level: `static { ... }` or `{ ... }`
		if t.text == "{" {
			i = skipJavaBalanced(toks, i, "{", "}")
			resetMods()
			continue
		}

		// Type declaration (`interface`, `class`, `enum`, `record`) at top-level or direct member of an open type
		atTypeLevel := braceDepth == 0 || (len(stack) > 0 && braceDepth == stack[len(stack)-1].bodyDepth)
		isTypeDecl := atTypeLevel && t.kind == jTokIdent &&
			(t.text == "interface" || t.text == "class" || t.text == "enum" ||
				(t.text == "record" && i+2 < n && (toks[i+2].text == "(" || toks[i+2].text == "<")))
		if isTypeDecl {
			kind := canonicalJavaTypeKind(t.text)
			if i+1 < n && toks[i+1].kind == jTokIdent {
				nameTok := toks[i+1]
				typeName := intern.intern(nameTok.text)
				i += 2
				var typeParams []string
				if len(stack) > 0 {
					typeParams = append(typeParams, out.Types[stack[len(stack)-1].idx].TypeParams...)
				}
				if i < n && toks[i].text == "<" {
					var ownParams []string
					ownParams, i = parseJavaTypeParamNames(toks, i)
					for _, p := range ownParams {
						typeParams = append(typeParams, intern.intern(p))
					}
				}
				if kind == JavaTypeRecord && i < n && toks[i].text == "(" {
					i = skipJavaBalanced(toks, i, "(", ")")
				}
				var extRefs, impRefs []string
				for i < n && toks[i].text != "{" && toks[i].text != ";" {
					if toks[i].kind == jTokIdent && toks[i].text == "extends" {
						var refs []string
						refs, i = parseJavaTypeRefList(toks, i+1)
						for _, r := range refs {
							extRefs = append(extRefs, intern.intern(r))
						}
						continue
					}
					if toks[i].kind == jTokIdent && toks[i].text == "implements" {
						var refs []string
						refs, i = parseJavaTypeRefList(toks, i+1)
						for _, r := range refs {
							impRefs = append(impRefs, intern.intern(r))
						}
						continue
					}
					if toks[i].kind == jTokIdent && toks[i].text == "permits" {
						_, i = parseJavaTypeRefList(toks, i+1)
						continue
					}
					i++
				}
				fqn := typeName
				if len(stack) > 0 {
					fqn = out.Types[stack[len(stack)-1].idx].QualifiedName + "." + typeName
				} else if out.Package != "" {
					fqn = out.Package + "." + typeName
				}
				parsed := JavaParsedType{
					Kind:          kind,
					Name:          typeName,
					QualifiedName: fqn,
					Package:       out.Package,
					File:          out.File,
					Line:          nameTok.line,
					Column:        nameTok.col,
					IsAbstract:    modAbstract || kind == JavaTypeInterface,
					TypeParams:    typeParams,
					Extends:       extRefs,
					Implements:    impRefs,
				}
				typeIdx := len(out.Types)
				out.Types = append(out.Types, parsed)
				resetMods()
				if i < n && toks[i].text == "{" {
					braceDepth++
					stack = append(stack, openType{
						idx:          typeIdx,
						bodyDepth:    braceDepth,
						inEnumConsts: kind == JavaTypeEnum,
					})
					i++
				}
				continue
			}
		}

		// Member method or field inside an open type body
		if len(stack) > 0 && braceDepth == stack[len(stack)-1].bodyDepth {
			curType := &out.Types[stack[len(stack)-1].idx]

			// Optional method type parameters: `<T extends Foo>`
			var methTypeParams []string
			if t.text == "<" {
				methTypeParams, i = parseJavaTypeParamNames(toks, i)
				// Skip any annotations placed between `<T>` and return type
				for i < n && toks[i].text == "@" {
					i = skipJavaAnnotation(toks, i)
				}
			}

			// Consume return type (or constructor name / field type)
			if i < n && toks[i].kind == jTokIdent {
				// Record compact constructor: `public User { ... }` (no parameter list `(`)
				if curType.Kind == JavaTypeRecord && toks[i].text == curType.Name && i+1 < n && toks[i+1].text == "{" {
					i = skipJavaBalanced(toks, i+1, "{", "}")
					resetMods()
					continue
				}
				// First identifier: could be constructor name `Foo(` OR return type `ReturnType methodName(`
				if i+1 < n && toks[i+1].text == "(" {
					// Constructor (or invalid method without return type): skip params + throws + body
					_, nextI := parseJavaParams(toks, i+1)
					i = nextI
					for i < n && toks[i].text != "{" && toks[i].text != ";" && toks[i].text != "}" {
						i++
					}
					if i < n && toks[i].text == "{" {
						i = skipJavaBalanced(toks, i, "{", "}")
					} else if i < n && toks[i].text == ";" {
						i++
					}
					resetMods()
					continue
				}

				// Consume qualified return type, optional generics `<...>`, and array brackets `[]`
				i++
				for i < n {
					if toks[i].text == "." && i+1 < len(toks) && toks[i+1].kind == jTokIdent {
						i += 2
						continue
					}
					if toks[i].text == "<" {
						i = skipJavaAngles(toks, i)
						continue
					}
					if toks[i].text == "[" {
						i = skipJavaBalanced(toks, i, "[", "]")
						continue
					}
					if toks[i].text == "@" {
						i = skipJavaAnnotation(toks, i)
						continue
					}
					break
				}

				// Check if next token is methodName followed by `(`
				if i+1 < n && toks[i].kind == jTokIdent && toks[i+1].text == "(" {
					nameTok := toks[i]
					paramTypes, nextI := parseJavaParams(toks, i+1)
					i = nextI
					// Handle trailing array dims on return type (`int foo()[]`) and `throws ...`
					for i < n && toks[i].text != "{" && toks[i].text != ";" && toks[i].text != "}" {
						i++
					}
					hasBody := i < n && toks[i].text == "{"
					if hasBody {
						i = skipJavaBalanced(toks, i, "{", "}")
					} else if i < n && toks[i].text == ";" {
						i++
					}
					if !javaNonMethodKeywords[nameTok.text] && nameTok.text != curType.Name && !modStatic && !modPrivate {
						isAbs := modAbstract || (curType.Kind == JavaTypeInterface && !modDefault && !hasBody)
						curType.Methods = append(curType.Methods, JavaParsedMethod{
							Name:       intern.intern(nameTok.text),
							ParamCount: len(paramTypes),
							ParamTypes: intern.internSlice(paramTypes),
							TypeParams: intern.internSlice(methTypeParams),
							Line:       nameTok.line,
							Column:     nameTok.col,
							IsStatic:   modStatic,
							IsPrivate:  modPrivate,
							IsAbstract: isAbs,
							IsDefault:  modDefault,
						})
					}
					resetMods()
					continue
				}

				// Otherwise it's a field declaration: skip to `;` (respecting `{...}` and `(...)` initializers)
				for i < n && toks[i].text != ";" && toks[i].text != "}" {
					if toks[i].text == "{" {
						i = skipJavaBalanced(toks, i, "{", "}")
						continue
					}
					if toks[i].text == "(" {
						i = skipJavaBalanced(toks, i, "(", ")")
						continue
					}
					i++
				}
				if i < n && toks[i].text == ";" {
					i++
				}
				resetMods()
				continue
			}
		}

		// Fallback advance
		if t.text == "{" {
			braceDepth++
		}
		resetMods()
		i++
	}
	return out, tokBuf
}

// BuildJavaHierarchyModel resolves type inheritance/implementation links across parsed Java files.
func BuildJavaHierarchyModel(files []JavaParsedFile) *JavaHierarchyModel {
	model := &JavaHierarchyModel{
		byFile:    make(map[string][]int, len(files)),
		byFQN:     make(map[string][]int, len(files)),
		bySimple:  make(map[string][]int, len(files)),
		directSub: make(map[int][]int),
		directSup: make(map[int][]int),
	}

	typeFile := make([]*JavaParsedFile, 0, len(files))
	for fi := range files {
		pf := &files[fi]
		for _, typ := range pf.Types {
			idx := len(model.types)
			model.types = append(model.types, typ)
			typeFile = append(typeFile, pf)
			model.byFile[typ.File] = append(model.byFile[typ.File], idx)
			if typ.QualifiedName != "" {
				model.byFQN[typ.QualifiedName] = append(model.byFQN[typ.QualifiedName], idx)
			}
			if typ.Name != "" {
				model.bySimple[typ.Name] = append(model.bySimple[typ.Name], idx)
			}
		}
	}

	resolveRef := func(pf *JavaParsedFile, typ *JavaParsedType, ref string) []int {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			return nil
		}
		// 1. Direct FQN match
		if ids := model.byFQN[ref]; len(ids) > 0 {
			return ids
		}
		// 2. Enclosing outer-type FQN chain match (e.g. `Callback` or `OuterA.Callback` inside `OuterA` / `OuterA.Impl`)
		if typ != nil && typ.QualifiedName != "" {
			pkgPrefix := ""
			if typ.Package != "" {
				pkgPrefix = typ.Package + "."
			}
			refHead, refRest, hasDot := strings.Cut(ref, ".")
			cur := typ.QualifiedName
			for {
				if ids := model.byFQN[cur+"."+ref]; len(ids) > 0 {
					return ids
				}
				if hasDot {
					curSimple := cur
					if dot := strings.LastIndexByte(cur, '.'); dot >= 0 {
						curSimple = cur[dot+1:]
					}
					if curSimple == refHead {
						if ids := model.byFQN[cur+"."+refRest]; len(ids) > 0 {
							return ids
						}
					}
				}
				dot := strings.LastIndexByte(cur, '.')
				if dot < 0 {
					break
				}
				parent := cur[:dot]
				if pkgPrefix != "" && len(parent) < len(pkgPrefix) {
					break
				}
				cur = parent
			}
		}
		// 3. Explicit single-type import match (including nested Outer.Inner via `import pkg.Outer;`).
		// If an explicit import binds the referenced name to an external/JDK type absent from
		// the workspace (e.g. `import java.io.Closeable`), return nil instead of falling through
		// to an unrelated workspace type with the same simple name.
		if fqn, ok := pf.Imports[ref]; ok {
			return model.byFQN[fqn]
		}
		if dot := strings.IndexByte(ref, '.'); dot > 0 {
			head, rest := ref[:dot], ref[dot+1:]
			if fqn, ok := pf.Imports[head]; ok {
				return model.byFQN[fqn+"."+rest]
			}
		}
		// 4. Same-package match
		if pf.Package != "" {
			if ids := model.byFQN[pf.Package+"."+ref]; len(ids) > 0 {
				return ids
			}
		}
		// 5. Wildcard import match
		for _, wpkg := range pf.Wildcards {
			if ids := model.byFQN[wpkg+"."+ref]; len(ids) > 0 {
				return ids
			}
		}
		// 6. Unique simple-name match fallback (unqualified names only so dotted external FQNs never false-match)
		if !strings.Contains(ref, ".") {
			if ids := model.bySimple[ref]; len(ids) == 1 {
				return ids
			}
		}
		return nil
	}

	addEdge := func(subIdx, supIdx int) {
		if subIdx == supIdx {
			return
		}
		if !slices.Contains(model.directSub[supIdx], subIdx) {
			model.directSub[supIdx] = append(model.directSub[supIdx], subIdx)
		}
		if !slices.Contains(model.directSup[subIdx], supIdx) {
			model.directSup[subIdx] = append(model.directSup[subIdx], supIdx)
		}
	}

	for idx := range model.types {
		typ := &model.types[idx]
		pf := typeFile[idx]
		for _, ref := range typ.Extends {
			for _, supIdx := range resolveRef(pf, typ, ref) {
				addEdge(idx, supIdx)
			}
		}
		for _, ref := range typ.Implements {
			for _, supIdx := range resolveRef(pf, typ, ref) {
				addEdge(idx, supIdx)
			}
		}
	}

	return model
}

func (m *JavaHierarchyModel) collectTransitive(start int, adj map[int][]int) []int {
	if m == nil || len(adj[start]) == 0 {
		return nil
	}
	visited := map[int]bool{start: true}
	queue := append([]int(nil), adj[start]...)
	var out []int
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if visited[cur] {
			continue
		}
		visited[cur] = true
		out = append(out, cur)
		for _, next := range adj[cur] {
			if !visited[next] {
				queue = append(queue, next)
			}
		}
	}
	return out
}

func sortJavaTargets(targets []JavaNavigationTarget) []JavaNavigationTarget {
	slices.SortStableFunc(targets, func(a, b JavaNavigationTarget) int {
		return cmp.Or(
			cmp.Compare(a.File, b.File),
			cmp.Compare(a.Line, b.Line),
			cmp.Compare(a.Column, b.Column),
			cmp.Compare(a.Label, b.Label),
		)
	})
	return slices.Compact(targets)
}

func splitJavaArrayDims(typeName string) (string, int) {
	dims := 0
	for strings.HasSuffix(typeName, "[]") {
		typeName = strings.TrimSuffix(typeName, "[]")
		dims++
	}
	return typeName, dims
}

func isJavaTypeParam(typ *JavaParsedType, meth JavaParsedMethod, name string) bool {
	if name == "" {
		return false
	}
	if slices.Contains(meth.TypeParams, name) {
		return true
	}
	if typ != nil && slices.Contains(typ.TypeParams, name) {
		return true
	}
	return false
}

// javaMethodsMatch reports whether two Java methods have compatible override/implementation
// signatures using normalized parameter types (with generic type-parameter compatibility).
func javaMethodsMatch(aType *JavaParsedType, a JavaParsedMethod, bType *JavaParsedType, b JavaParsedMethod) bool {
	if a.Name != b.Name || a.ParamCount != b.ParamCount {
		return false
	}
	if a.ParamCount == 0 {
		return true
	}
	if len(a.ParamTypes) != a.ParamCount || len(b.ParamTypes) != b.ParamCount {
		return true
	}
	for i := 0; i < a.ParamCount; i++ {
		pa, pb := a.ParamTypes[i], b.ParamTypes[i]
		if pa == "" || pb == "" || pa == pb {
			continue
		}
		baseA, dimsA := splitJavaArrayDims(pa)
		baseB, dimsB := splitJavaArrayDims(pb)
		if isJavaTypeParam(aType, a, baseA) && dimsB >= dimsA {
			continue
		}
		if isJavaTypeParam(bType, b, baseB) && dimsA >= dimsB {
			continue
		}
		return false
	}
	return true
}

// GutterMarkersForFile computes all Java implementation and overriding gutter icons for relPath.
func (m *JavaHierarchyModel) GutterMarkersForFile(relPath string) []JavaGutterMarker {
	if m == nil || relPath == "" {
		return nil
	}
	targetFile := filepath.ToSlash(filepath.Clean(relPath))
	typeIdxs := m.byFile[targetFile]
	if len(typeIdxs) == 0 {
		return nil
	}

	var markers []JavaGutterMarker
	for _, typeIdx := range typeIdxs {
		typ := &m.types[typeIdx]
		allSubs := m.collectTransitive(typeIdx, m.directSub)
		allSups := m.collectTransitive(typeIdx, m.directSup)

		// 1. Type-level inheritors (interface implemented by classes/sub-interfaces, or class subclassed)
		if len(allSubs) > 0 {
			targets := make([]JavaNavigationTarget, 0, len(allSubs))
			for _, subIdx := range allSubs {
				sub := &m.types[subIdx]
				targets = append(targets, JavaNavigationTarget{
					Label:  sub.Name,
					Detail: sub.File,
					File:   sub.File,
					Line:   sub.Line,
					Column: sub.Column,
				})
			}
			targets = sortJavaTargets(targets)
			if len(targets) > 0 {
				markers = append(markers, JavaGutterMarker{
					Kind:       JavaGutterImplemented,
					Line:       typ.Line,
					SymbolName: typ.Name,
					Targets:    targets,
				})
			}
		}

		// 2. Type-level supertypes (class implementing interface / extending superclass)
		if directSups := m.directSup[typeIdx]; len(directSups) > 0 {
			targets := make([]JavaNavigationTarget, 0, len(directSups))
			for _, supIdx := range directSups {
				sup := &m.types[supIdx]
				targets = append(targets, JavaNavigationTarget{
					Label:  sup.Name,
					Detail: sup.File,
					File:   sup.File,
					Line:   sup.Line,
					Column: sup.Column,
				})
			}
			targets = sortJavaTargets(targets)
			if len(targets) > 0 {
				markers = append(markers, JavaGutterMarker{
					Kind:       JavaGutterImplementing,
					Line:       typ.Line,
					SymbolName: typ.Name,
					Targets:    targets,
				})
			}
		}

		// 3. Method-level inheritors & supers
		for _, meth := range typ.Methods {
			if len(allSubs) > 0 {
				var targets []JavaNavigationTarget
				for _, subIdx := range allSubs {
					sub := &m.types[subIdx]
					for _, sm := range sub.Methods {
						if javaMethodsMatch(typ, meth, sub, sm) {
							targets = append(targets, JavaNavigationTarget{
								Label:  sub.Name + "." + sm.Name + "()",
								Detail: sub.File,
								File:   sub.File,
								Line:   sm.Line,
								Column: sm.Column,
							})
						}
					}
				}
				targets = sortJavaTargets(targets)
				if len(targets) > 0 {
					markers = append(markers, JavaGutterMarker{
						Kind:       JavaGutterImplemented,
						Line:       meth.Line,
						SymbolName: meth.Name,
						Targets:    targets,
					})
				}
			}
			if len(allSups) > 0 {
				var targets []JavaNavigationTarget
				for _, supIdx := range allSups {
					sup := &m.types[supIdx]
					for _, pm := range sup.Methods {
						if javaMethodsMatch(typ, meth, sup, pm) {
							targets = append(targets, JavaNavigationTarget{
								Label:  sup.Name + "." + pm.Name + "()",
								Detail: sup.File,
								File:   sup.File,
								Line:   pm.Line,
								Column: pm.Column,
							})
						}
					}
				}
				targets = sortJavaTargets(targets)
				if len(targets) > 0 {
					markers = append(markers, JavaGutterMarker{
						Kind:       JavaGutterImplementing,
						Line:       meth.Line,
						SymbolName: meth.Name,
						Targets:    targets,
					})
				}
			}
		}
	}

	slices.SortStableFunc(markers, func(a, b JavaGutterMarker) int {
		return cmp.Or(cmp.Compare(a.Line, b.Line), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.SymbolName, b.SymbolName))
	})
	return markers
}

type cachedJavaHierarchyEntry struct {
	modTime int64
	size    int64
	parsed  JavaParsedFile
}

// JavaHierarchyIndex caches per-file parsed Java declarations across a workspace
// so editing or switching tabs never rescans all files from disk.
type JavaHierarchyIndex struct {
	scanMu sync.Mutex // serializes disk scans so concurrent tab opens share one scan

	mu                sync.Mutex
	rootPath          string
	files             map[string]cachedJavaHierarchyEntry
	dirty             bool
	dirtyPaths        map[string]uint64
	invalGen          uint64
	fullInvalGen      uint64
	diskGen           uint64
	lastFullScan      time.Time
	cachedModel       *JavaHierarchyModel
	cachedModelGen    uint64
	cachedOverlayHash uint64
	onScanStart       func() // optional test hook called during active scan outside mu
}

// NewJavaHierarchyIndex creates an empty incremental Java hierarchy index.
func NewJavaHierarchyIndex() *JavaHierarchyIndex {
	return &JavaHierarchyIndex{
		files:      make(map[string]cachedJavaHierarchyEntry),
		dirty:      true,
		dirtyPaths: make(map[string]uint64),
	}
}

// TrimCache drops the derived hierarchy graph so it can be rebuilt lazily from
// the compact per-file summaries on next demand.
func (idx *JavaHierarchyIndex) TrimCache() {
	if idx == nil {
		return
	}
	idx.mu.Lock()
	idx.cachedModel = nil
	idx.mu.Unlock()
}

// Reset discards all cached per-file parses and the derived hierarchy model.
func (idx *JavaHierarchyIndex) Reset() {
	if idx == nil {
		return
	}
	idx.mu.Lock()
	idx.invalGen++
	idx.fullInvalGen = idx.invalGen
	idx.dirty = true
	idx.files = make(map[string]cachedJavaHierarchyEntry)
	idx.dirtyPaths = make(map[string]uint64)
	idx.cachedModel = nil
	idx.rootPath = ""
	idx.mu.Unlock()
}

// Invalidate marks the entire index or specific project-relative paths for refresh.
func (idx *JavaHierarchyIndex) Invalidate(paths ...string) {
	if idx == nil {
		return
	}
	idx.mu.Lock()
	defer idx.mu.Unlock()
	idx.invalGen++
	if len(paths) == 0 {
		idx.dirty = true
		idx.fullInvalGen = idx.invalGen
		idx.dirtyPaths = make(map[string]uint64)
		idx.cachedModel = nil
		return
	}
	if idx.dirtyPaths == nil {
		idx.dirtyPaths = make(map[string]uint64)
	}
	for _, p := range paths {
		clean := filepath.ToSlash(filepath.Clean(p))
		if clean != "" && clean != "." {
			idx.dirtyPaths[clean] = idx.invalGen
		}
	}
	idx.cachedModel = nil
}

func hashOverlays(overlays map[string]string, exts ...string) uint64 {
	if len(overlays) == 0 {
		return 0
	}
	keys := make([]string, 0, len(overlays))
	for k := range overlays {
		ext := strings.ToLower(path.Ext(k))
		if len(exts) == 0 || slices.Contains(exts, ext) {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return 0
	}
	slices.Sort(keys)
	h := fnv.New64a()
	for _, k := range keys {
		_, _ = h.Write([]byte(k))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(overlays[k]))
		_, _ = h.Write([]byte{0})
	}
	return h.Sum64()
}

func normalizeWorkspaceOverlays(root *Folder, overlays map[string]string) map[string]string {
	if len(overlays) == 0 || root == nil || root.Path == "" {
		return nil
	}
	out := make(map[string]string, len(overlays))
	for k, v := range overlays {
		rel := k
		if filepath.IsAbs(k) {
			if r, err := filepath.Rel(root.Path, k); err == nil && filepath.IsLocal(r) {
				rel = r
			} else {
				continue
			}
		}
		rel = filepath.ToSlash(filepath.Clean(rel))
		if rel != "." && rel != "" && !strings.HasPrefix(rel, "../") {
			out[rel] = v
		}
	}
	return out
}

// Model returns the resolved JavaHierarchyModel for root merged with unsaved overlays.
func (idx *JavaHierarchyIndex) Model(ctx context.Context, root *Folder, overlays map[string]string) (*JavaHierarchyModel, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if root == nil || root.Path == "" {
		return &JavaHierarchyModel{}, nil
	}
	if idx == nil {
		idx = NewJavaHierarchyIndex()
	}

	normOverlays := normalizeWorkspaceOverlays(root, overlays)
	overlayHash := hashOverlays(normOverlays, ".java")

	// Fast path: index is clean and cached model matches current overlays.
	idx.mu.Lock()
	if idx.rootPath == root.Path && !idx.dirty && len(idx.dirtyPaths) == 0 &&
		idx.cachedModel != nil && idx.cachedModelGen == idx.diskGen && idx.cachedOverlayHash == overlayHash {
		m := idx.cachedModel
		idx.mu.Unlock()
		return m, nil
	}
	idx.mu.Unlock()

	if err := idx.ensureSynced(ctx, root); err != nil {
		return nil, err
	}

	idx.mu.Lock()
	if !idx.dirty && len(idx.dirtyPaths) == 0 && idx.cachedModel != nil && idx.cachedModelGen == idx.diskGen && idx.cachedOverlayHash == overlayHash {
		m := idx.cachedModel
		idx.mu.Unlock()
		return m, nil
	}
	parsed := make([]JavaParsedFile, 0, len(idx.files)+len(normOverlays))
	seen := make(map[string]bool, len(idx.files))
	for rel, entry := range idx.files {
		if text, ok := normOverlays[rel]; ok {
			seen[rel] = true
			if len(text) <= maxJavaDiscoveryFileBytes {
				parsed = append(parsed, ParseJavaHierarchyFile(rel, text))
			}
			continue
		}
		parsed = append(parsed, entry.parsed)
	}
	diskGen := idx.diskGen
	idx.mu.Unlock()

	for rel, text := range normOverlays {
		if seen[rel] || strings.ToLower(path.Ext(rel)) != ".java" || len(text) > maxJavaDiscoveryFileBytes {
			continue
		}
		if root.HiddenPath(rel) {
			continue
		}
		parsed = append(parsed, ParseJavaHierarchyFile(rel, text))
	}

	model := BuildJavaHierarchyModel(parsed)

	idx.mu.Lock()
	if idx.rootPath == root.Path && idx.diskGen == diskGen && !idx.dirty && len(idx.dirtyPaths) == 0 {
		idx.cachedModel = model
		idx.cachedModelGen = diskGen
		idx.cachedOverlayHash = overlayHash
	}
	idx.mu.Unlock()
	return model, nil
}

// MarkersForFile returns Java implementation/overriding gutter markers for relPath.
func (idx *JavaHierarchyIndex) MarkersForFile(ctx context.Context, root *Folder, overlays map[string]string, relPath string) ([]JavaGutterMarker, error) {
	model, err := idx.Model(ctx, root, overlays)
	if err != nil {
		return nil, err
	}
	return model.GutterMarkersForFile(relPath), nil
}

func (idx *JavaHierarchyIndex) ensureSynced(ctx context.Context, root *Folder) error {
	idx.scanMu.Lock()
	defer idx.scanMu.Unlock()

	idx.mu.Lock()
	sameRoot := idx.rootPath == root.Path
	fullDirty := !sameRoot || idx.dirty
	startGen := idx.invalGen
	startFullGen := idx.fullInvalGen
	var scannedPaths map[string]uint64
	if !fullDirty && len(idx.dirtyPaths) > 0 {
		scannedPaths = make(map[string]uint64, len(idx.dirtyPaths))
		for p, gen := range idx.dirtyPaths {
			scannedPaths[p] = gen
		}
	}
	if !fullDirty && len(scannedPaths) == 0 {
		idx.mu.Unlock()
		return nil
	}
	existing := make(map[string]cachedJavaHierarchyEntry, len(idx.files))
	if sameRoot {
		for k, v := range idx.files {
			existing[k] = v
		}
	}
	hook := idx.onScanStart
	idx.mu.Unlock()

	if hook != nil {
		hook()
	}

	// Targeted single-file / multi-file refresh (e.g. after saving/renaming/deleting a file).
	// Explicitly invalidated paths are always re-read and re-parsed so equal-length edits
	// preserving identical mtime+size are never skipped.
	if !fullDirty && len(scannedPaths) > 0 {
		updated := make(map[string]cachedJavaHierarchyEntry, len(scannedPaths))
		removed := make([]string, 0)
		for rel := range scannedPaths {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if strings.ToLower(path.Ext(rel)) != ".java" {
				continue
			}
			absPath := filepath.Join(root.Path, filepath.FromSlash(rel))
			info, err := os.Stat(absPath)
			if err != nil || info.IsDir() || info.Size() > maxJavaDiscoveryFileBytes {
				removed = append(removed, rel)
				continue
			}
			data, err := os.ReadFile(absPath)
			if err != nil {
				removed = append(removed, rel)
				continue
			}
			parsed := ParseJavaHierarchyFile(rel, string(data))
			pruneUnusedHierarchyImports(&parsed)
			updated[rel] = cachedJavaHierarchyEntry{
				modTime: info.ModTime().UnixNano(),
				size:    info.Size(),
				parsed:  parsed,
			}
		}
		idx.mu.Lock()
		if idx.rootPath == root.Path {
			for _, rel := range removed {
				delete(idx.files, rel)
			}
			for rel, entry := range updated {
				idx.files[rel] = entry
			}
			for rel, gen := range scannedPaths {
				if curGen, ok := idx.dirtyPaths[rel]; ok && curGen == gen {
					delete(idx.dirtyPaths, rel)
				}
			}
			if len(updated) > 0 || len(removed) > 0 {
				idx.diskGen++
				idx.cachedModel = nil
			}
		}
		idx.mu.Unlock()
		return nil
	}

	// Full workspace walk with per-file (mtime, size) reuse and bounded parallel parse.
	var ignoreRules []gitignoreRule
	if data, err := os.ReadFile(filepath.Join(root.Path, ".gitignore")); err == nil {
		ignoreRules = parseGitignore(string(data))
	}

	type diskCandidate struct {
		rel     string
		absPath string
		modTime int64
		size    int64
	}
	nextFiles := make(map[string]cachedJavaHierarchyEntry, len(existing))
	var toParse []diskCandidate
	count := 0

	walkErr := filepath.WalkDir(root.Path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if p == root.Path {
			return nil
		}
		rel, err := filepath.Rel(root.Path, p)
		if err != nil {
			return nil
		}
		slashRel := filepath.ToSlash(rel)
		name := d.Name()
		if d.IsDir() {
			if sourceScanSkipDirs[name] || root.HiddenPath(slashRel) || matchesGitignore(ignoreRules, slashRel, true) {
				return filepath.SkipDir
			}
			return nil
		}
		if count >= maxJavaDiscoveryFiles {
			return fs.SkipAll
		}
		if !strings.EqualFold(filepath.Ext(name), ".java") {
			return nil
		}
		if root.HiddenPath(slashRel) || matchesGitignore(ignoreRules, slashRel, false) {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxJavaDiscoveryFileBytes {
			return nil
		}
		count++
		modTime := info.ModTime().UnixNano()
		size := info.Size()
		if prev, ok := existing[slashRel]; ok && prev.modTime == modTime && prev.size == size {
			nextFiles[slashRel] = prev
			return nil
		}
		toParse = append(toParse, diskCandidate{
			rel:     slashRel,
			absPath: p,
			modTime: modTime,
			size:    size,
		})
		return nil
	})
	if walkErr != nil && ctx.Err() != nil {
		return ctx.Err()
	}

	if len(toParse) > 0 {
		results := make([]cachedJavaHierarchyEntry, len(toParse))
		valid := make([]bool, len(toParse))
		workers := min(4, max(1, runtime.NumCPU()))
		if workers > len(toParse) {
			workers = len(toParse)
		}
		ch := make(chan int, len(toParse))
		for i := range toParse {
			ch <- i
		}
		close(ch)
		var wg sync.WaitGroup
		wg.Add(workers)
		for w := 0; w < workers; w++ {
			go func() {
				defer wg.Done()
				var tokBuf []javaTok
				readBuf := make([]byte, 0, 32<<10)
				intern := newStringInterner(1024)
				for i := range ch {
					if ctx.Err() != nil {
						return
					}
					c := toParse[i]
					var data []byte
					var ok bool
					data, readBuf, ok = readBoundedFileInto(c.absPath, maxJavaDiscoveryFileBytes, readBuf)
					if !ok {
						continue
					}
					var parsed JavaParsedFile
					parsed, tokBuf = parseJavaHierarchyFileWithScratch(c.rel, string(data), tokBuf, intern)
					pruneUnusedHierarchyImports(&parsed)
					results[i] = cachedJavaHierarchyEntry{
						modTime: c.modTime,
						size:    c.size,
						parsed:  parsed,
					}
					valid[i] = true
				}
			}()
		}
		wg.Wait()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		for i, ok := range valid {
			if ok {
				nextFiles[toParse[i].rel] = results[i]
			}
		}
	}

	idx.mu.Lock()
	if idx.fullInvalGen == startFullGen {
		idx.rootPath = root.Path
		idx.files = nextFiles
		idx.dirty = false
		for p, gen := range idx.dirtyPaths {
			if gen <= startGen {
				delete(idx.dirtyPaths, p)
			}
		}
		idx.diskGen++
		idx.lastFullScan = time.Now()
		idx.cachedModel = nil
	}
	idx.mu.Unlock()
	return nil
}
