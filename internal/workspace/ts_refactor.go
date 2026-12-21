package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// TypeScriptCodeStyle holds TypeScript / JavaScript code-style preferences
// (semicolons, quote style, and spacing).
type TypeScriptCodeStyle struct {
	UseSemicolons               bool   `json:"useSemicolons"`
	QuoteStyle                  string `json:"quoteStyle"` // "double" or "single"
	SpacesWithinBraces          bool   `json:"spacesWithinBraces"`
	SpaceBeforeFunctionParen    bool   `json:"spaceBeforeFunctionParen"`
	SpaceAfterComma             bool   `json:"spaceAfterComma"`
	SpacesAroundOperators       bool   `json:"spacesAroundOperators"`
	ImportModuleSpecifier       string `json:"importModuleSpecifier,omitempty"`       // "shortest", "relative", "non-relative"
	ImportModuleSpecifierEnding string `json:"importModuleSpecifierEnding,omitempty"` // "auto", "minimal", "index", "js"
	AutoImportFileExclude       string `json:"autoImportFileExclude,omitempty"`       // semicolon-separated globs
}

// DefaultTypeScriptCodeStyle returns the standard TypeScript code style defaults.
func DefaultTypeScriptCodeStyle() TypeScriptCodeStyle {
	return TypeScriptCodeStyle{
		UseSemicolons:               true,
		QuoteStyle:                  "double",
		SpacesWithinBraces:          true,
		SpaceBeforeFunctionParen:    false,
		SpaceAfterComma:             true,
		SpacesAroundOperators:       true,
		ImportModuleSpecifier:       "shortest",
		ImportModuleSpecifierEnding: "auto",
	}
}

// NormalizeTypeScriptCodeStyle canonicalizes quote style and import preference values.
func NormalizeTypeScriptCodeStyle(s TypeScriptCodeStyle) TypeScriptCodeStyle {
	switch strings.ToLower(strings.TrimSpace(s.QuoteStyle)) {
	case "single":
		s.QuoteStyle = "single"
	default:
		s.QuoteStyle = "double"
	}
	switch strings.ToLower(strings.TrimSpace(s.ImportModuleSpecifier)) {
	case "relative", "non-relative":
		s.ImportModuleSpecifier = strings.ToLower(strings.TrimSpace(s.ImportModuleSpecifier))
	default:
		s.ImportModuleSpecifier = "shortest"
	}
	switch strings.ToLower(strings.TrimSpace(s.ImportModuleSpecifierEnding)) {
	case "minimal", "index", "js":
		s.ImportModuleSpecifierEnding = strings.ToLower(strings.TrimSpace(s.ImportModuleSpecifierEnding))
	default:
		s.ImportModuleSpecifierEnding = "auto"
	}
	return s
}

func (s TypeScriptCodeStyle) semi() string {
	if s.UseSemicolons {
		return ";"
	}
	return ""
}

func (s TypeScriptCodeStyle) quote(val string) string {
	if s.QuoteStyle == "single" {
		return "'" + val + "'"
	}
	return `"` + val + `"`
}

func (s TypeScriptCodeStyle) braceWrap(inner string) string {
	inner = strings.TrimSpace(inner)
	if s.SpacesWithinBraces {
		return "{ " + inner + " }"
	}
	return "{" + inner + "}"
}

// TSExtractPlan describes an in-file Extract Type Alias or Extract Interface refactoring.
type TSExtractPlan struct {
	Edits       []TextEdit
	Declaration string
	SymbolName  string
}

var tsIdentPattern = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*$`)

// IsValidTSIdentifier reports whether name is a valid TypeScript identifier.
func IsValidTSIdentifier(name string) bool {
	return tsIdentPattern.MatchString(strings.TrimSpace(name))
}

// PlanTSExtractTypeAlias extracts the selected TypeScript type expression (between
// byte offsets startOffset..endOffset) into a `type <typeName> = <selected>;`
// declaration placed directly above the enclosing statement, replacing the
// selection with `<typeName>`.
func PlanTSExtractTypeAlias(source string, startOffset, endOffset int, typeName string, style TypeScriptCodeStyle) (TSExtractPlan, error) {
	style = NormalizeTypeScriptCodeStyle(style)
	typeName = strings.TrimSpace(typeName)
	if !IsValidTSIdentifier(typeName) {
		return TSExtractPlan{}, fmt.Errorf("invalid TypeScript type alias name: %q", typeName)
	}
	if startOffset < 0 || endOffset <= startOffset || endOffset > len(source) {
		return TSExtractPlan{}, errors.New("select a TypeScript type expression to extract")
	}
	rawSelected := source[startOffset:endOffset]
	trimmed := strings.TrimSpace(rawSelected)
	if trimmed == "" {
		return TSExtractPlan{}, errors.New("selection is empty")
	}
	// Tighten offsets to trimmed range so surrounding whitespace is preserved.
	leadWS := len(rawSelected) - len(strings.TrimLeft(rawSelected, " \t\r\n"))
	trailWS := len(rawSelected) - len(strings.TrimRight(rawSelected, " \t\r\n"))
	selStart := startOffset + leadWS
	selEnd := endOffset - trailWS

	insertOff, indent := findEnclosingTSDeclStart(source, selStart)
	decl := fmt.Sprintf("%stype %s = %s%s\n\n", indent, typeName, trimmed, style.semi())

	idx := IndexText(source)
	edits := []TextEdit{
		{Start: idx.Position(insertOff), End: idx.Position(insertOff), Text: decl},
		{Start: idx.Position(selStart), End: idx.Position(selEnd), Text: typeName},
	}
	return TSExtractPlan{
		Edits:       edits,
		Declaration: strings.TrimSpace(decl),
		SymbolName:  typeName,
	}, nil
}

// PlanTSExtractInterface extracts a selected TypeScript object type literal `{ ... }`
// (or a type alias / object literal's property shape) into an `interface <ifaceName> { ... }`
// declaration placed above the enclosing statement, replacing the selected object type with `<ifaceName>`.
func PlanTSExtractInterface(source string, startOffset, endOffset int, ifaceName string, style TypeScriptCodeStyle) (TSExtractPlan, error) {
	style = NormalizeTypeScriptCodeStyle(style)
	ifaceName = strings.TrimSpace(ifaceName)
	if !IsValidTSIdentifier(ifaceName) {
		return TSExtractPlan{}, fmt.Errorf("invalid TypeScript interface name: %q", ifaceName)
	}
	if startOffset < 0 || endOffset <= startOffset || endOffset > len(source) {
		return TSExtractPlan{}, errors.New("select an object type literal to extract as an interface")
	}
	rawSelected := source[startOffset:endOffset]
	trimmed := strings.TrimSpace(rawSelected)
	if !strings.HasPrefix(trimmed, "{") || !strings.HasSuffix(trimmed, "}") {
		return TSExtractPlan{}, errors.New("Extract Interface requires a selected object type literal `{ ... }`")
	}
	leadWS := len(rawSelected) - len(strings.TrimLeft(rawSelected, " \t\r\n"))
	trailWS := len(rawSelected) - len(strings.TrimRight(rawSelected, " \t\r\n"))
	selStart := startOffset + leadWS
	selEnd := endOffset - trailWS

	inner := strings.TrimSpace(trimmed[1 : len(trimmed)-1])
	members := splitTSInterfaceMembers(inner)
	insertOff, indent := findEnclosingTSDeclStart(source, selStart)

	var b strings.Builder
	b.WriteString(indent)
	b.WriteString("interface ")
	b.WriteString(ifaceName)
	b.WriteString(" {\n")
	for _, member := range members {
		m := strings.TrimSpace(member)
		m = strings.TrimRight(m, ",;")
		if m == "" {
			continue
		}
		b.WriteString(indent)
		b.WriteString("  ")
		b.WriteString(m)
		b.WriteString(style.semi())
		b.WriteString("\n")
	}
	b.WriteString(indent)
	b.WriteString("}\n\n")
	decl := b.String()

	idx := IndexText(source)
	edits := []TextEdit{
		{Start: idx.Position(insertOff), End: idx.Position(insertOff), Text: decl},
		{Start: idx.Position(selStart), End: idx.Position(selEnd), Text: ifaceName},
	}
	return TSExtractPlan{
		Edits:       edits,
		Declaration: strings.TrimSpace(decl),
		SymbolName:  ifaceName,
	}, nil
}

func splitTSInterfaceMembers(inner string) []string {
	var out []string
	var cur strings.Builder
	depth := 0
	var quote byte
	for i := 0; i < len(inner); i++ {
		c := inner[i]
		if quote != 0 {
			cur.WriteByte(c)
			if c == '\\' && i+1 < len(inner) {
				i++
				cur.WriteByte(inner[i])
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'', '`':
			quote = c
			cur.WriteByte(c)
		case '(', '[', '{', '<':
			depth++
			cur.WriteByte(c)
		case ')', ']', '}', '>':
			if depth > 0 {
				depth--
			}
			cur.WriteByte(c)
		case ';', ',', '\n':
			if depth == 0 {
				if s := strings.TrimSpace(cur.String()); s != "" {
					out = append(out, s)
				}
				cur.Reset()
				continue
			}
			cur.WriteByte(c)
		default:
			cur.WriteByte(c)
		}
	}
	if s := strings.TrimSpace(cur.String()); s != "" {
		out = append(out, s)
	}
	return out
}

func findEnclosingTSDeclStart(source string, offset int) (int, string) {
	// Walk backwards line-by-line to find the start of the enclosing top-level or block statement.
	pos := offset
	if pos > len(source) {
		pos = len(source)
	}
	lineStart := strings.LastIndexByte(source[:pos], '\n') + 1
	best := lineStart
	for i := 0; i < 40; i++ {
		lineEnd := len(source)
		if nl := strings.IndexByte(source[lineStart:], '\n'); nl >= 0 {
			lineEnd = lineStart + nl
		}
		trimmed := strings.TrimSpace(source[lineStart:lineEnd])
		if hasTSDeclPrefix(trimmed) {
			best = lineStart
			break
		}
		if lineStart == 0 {
			break
		}
		prevEnd := lineStart - 1
		lineStart = strings.LastIndexByte(source[:prevEnd], '\n') + 1
	}
	// Extract indent of best line.
	endLine := len(source)
	if nl := strings.IndexByte(source[best:], '\n'); nl >= 0 {
		endLine = best + nl
	}
	indent := leadingWhitespace(source[best:endLine])
	return best, indent
}

func hasTSDeclPrefix(trimmed string) bool {
	for _, prefix := range []string{
		"export ", "function ", "async function ", "class ", "abstract class ",
		"interface ", "type ", "const ", "let ", "var ", "enum ",
	} {
		if strings.HasPrefix(trimmed, prefix) {
			return true
		}
	}
	return false
}

// TSMovePlan holds multi-file edits for TypeScript Move to File refactoring.
type TSMovePlan struct {
	SymbolName    string
	SourcePath    string
	TargetPath    string
	CreateTarget  bool
	TargetContent string
	FileEdits     []FileEdits
}

var (
	tsTopDeclNamePattern = regexp.MustCompile(`^(?:export\s+(?:default\s+)?)?(?:declare\s+)?(?:async\s+)?(?:abstract\s+)?(?:function\*?|class|interface|type|enum|const|let|var)\s+([A-Za-z_$][A-Za-z0-9_$]*)\b`)
	tsImportLinePattern  = regexp.MustCompile(`^(\s*import\s+(?:type\s+)?)(\{[^}]*\})(\s+from\s+)(['"])([^'"]+)(['"])(;?\s*)$`)
	tsDefaultImportLine  = regexp.MustCompile(`^(\s*import\s+(?:type\s+)?)([A-Za-z_$][A-Za-z0-9_$]*)(\s+from\s+)(['"])([^'"]+)(['"])(;?\s*)$`)
)

// PlanTSMoveToFile moves a top-level declaration named symbolName from sourceRelPath
// into targetRelPath and rewrites relative/aliased imports across all affected files.
func PlanTSMoveToFile(
	projectRoot string,
	sourceRelPath string,
	targetRelPath string,
	files map[string]string,
	symbolName string,
	aliases []BundlerAlias,
	style TypeScriptCodeStyle,
) (TSMovePlan, error) {
	style = NormalizeTypeScriptCodeStyle(style)
	sourceRelPath = filepath.ToSlash(filepath.Clean(sourceRelPath))
	targetRelPath = filepath.ToSlash(filepath.Clean(targetRelPath))
	symbolName = strings.TrimSpace(symbolName)
	if !IsValidTSIdentifier(symbolName) {
		return TSMovePlan{}, fmt.Errorf("invalid symbol name: %q", symbolName)
	}
	if sourceRelPath == "" || targetRelPath == "" || sourceRelPath == targetRelPath {
		return TSMovePlan{}, errors.New("target file must differ from source file")
	}
	if !filepath.IsLocal(filepath.FromSlash(targetRelPath)) {
		return TSMovePlan{}, errors.New("target file must be inside the project")
	}
	srcText, ok := files[sourceRelPath]
	if !ok {
		return TSMovePlan{}, fmt.Errorf("source file not found: %s", sourceRelPath)
	}

	declStart, declEnd, declText, found := findTopLevelTSDeclaration(srcText, symbolName)
	if !found {
		return TSMovePlan{}, fmt.Errorf("top-level declaration %q not found in %s", symbolName, sourceRelPath)
	}

	// Ensure moved declaration is exported.
	movedDecl := strings.TrimSpace(declText)
	if !strings.HasPrefix(movedDecl, "export ") {
		movedDecl = "export " + movedDecl
	}

	// Build updated source file (remove declaration, add import from target if still referenced).
	remStart, remEnd := expandRemovalBounds(srcText, declStart, declEnd)
	srcWithoutDecl := srcText[:remStart] + srcText[remEnd:]
	if tsContainsIdentifier(srcWithoutDecl, symbolName) {
		relSpec := computeTSRelativeSpecifier(sourceRelPath, targetRelPath)
		importStmt := fmt.Sprintf("import %s from %s%s\n", style.braceWrap(symbolName), style.quote(relSpec), style.semi())
		srcWithoutDecl = insertTSImportStatement(srcWithoutDecl, importStmt)
	}

	var fileEdits []FileEdits
	if srcWithoutDecl != srcText {
		idx := IndexText(srcText)
		fileEdits = append(fileEdits, FileEdits{
			Path: sourceRelPath,
			Edits: []TextEdit{{
				Start: Position{Line: 0, Column: 0},
				End:   idx.Position(len(srcText)),
				Text:  srcWithoutDecl,
			}},
		})
	}

	// Build target file content (create or append).
	existingTarget, targetExists := files[targetRelPath]
	var targetContent string
	if targetExists {
		base := strings.TrimRight(existingTarget, "\n")
		if base == "" {
			targetContent = movedDecl + "\n"
		} else {
			targetContent = base + "\n\n" + movedDecl + "\n"
		}
		tIdx := IndexText(existingTarget)
		fileEdits = append(fileEdits, FileEdits{
			Path: targetRelPath,
			Edits: []TextEdit{{
				Start: Position{Line: 0, Column: 0},
				End:   tIdx.Position(len(existingTarget)),
				Text:  targetContent,
			}},
		})
	} else {
		targetContent = movedDecl + "\n"
	}

	// Update imports in all other project files that import symbolName from sourceRelPath.
	otherPaths := make([]string, 0, len(files))
	for p := range files {
		if p != sourceRelPath && p != targetRelPath {
			otherPaths = append(otherPaths, p)
		}
	}
	slices.Sort(otherPaths)

	for _, relPath := range otherPaths {
		text := files[relPath]
		if !strings.Contains(text, symbolName) || !strings.Contains(text, "import") {
			continue
		}
		updated := rewriteMovedSymbolImports(projectRoot, relPath, sourceRelPath, targetRelPath, symbolName, text, aliases, style)
		if updated != text {
			idx := IndexText(text)
			fileEdits = append(fileEdits, FileEdits{
				Path: relPath,
				Edits: []TextEdit{{
					Start: Position{Line: 0, Column: 0},
					End:   idx.Position(len(text)),
					Text:  updated,
				}},
			})
		}
	}

	return TSMovePlan{
		SymbolName:    symbolName,
		SourcePath:    sourceRelPath,
		TargetPath:    targetRelPath,
		CreateTarget:  !targetExists,
		TargetContent: targetContent,
		FileEdits:     fileEdits,
	}, nil
}

func findTopLevelTSDeclaration(source, symbolName string) (start, end int, text string, ok bool) {
	lines := strings.Split(source, "\n")
	offsets := make([]int, len(lines)+1)
	pos := 0
	for i, line := range lines {
		offsets[i] = pos
		pos += len(line) + 1
	}
	offsets[len(lines)] = len(source)

	for i, line := range lines {
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			continue
		}
		trimmed := strings.TrimSpace(line)
		m := tsTopDeclNamePattern.FindStringSubmatch(trimmed)
		if m == nil || m[1] != symbolName {
			continue
		}
		// Include immediately preceding JSDoc or line comment block.
		declStartLine := i
		for declStartLine > 0 {
			prev := strings.TrimSpace(lines[declStartLine-1])
			if strings.HasPrefix(prev, "//") || strings.HasPrefix(prev, "/*") || strings.HasPrefix(prev, "*") || strings.HasSuffix(prev, "*/") {
				declStartLine--
			} else {
				break
			}
		}
		startOff := offsets[declStartLine]
		endOff := findTSDeclarationEnd(source, offsets[i])
		return startOff, endOff, source[startOff:endOff], true
	}
	return 0, 0, "", false
}

func findTSDeclarationEnd(source string, lineStart int) int {
	depth := 0
	sawBrace := false
	var quote byte
	inLineComment := false
	inBlockComment := false

	for i := lineStart; i < len(source); i++ {
		c := source[i]
		if inLineComment {
			if c == '\n' {
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			if c == '*' && i+1 < len(source) && source[i+1] == '/' {
				inBlockComment = false
				i++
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
		if c == '/' && i+1 < len(source) {
			if source[i+1] == '/' {
				inLineComment = true
				i++
				continue
			}
			if source[i+1] == '*' {
				inBlockComment = true
				i++
				continue
			}
		}
		switch c {
		case '"', '\'', '`':
			quote = c
		case '{', '(', '[':
			if c == '{' {
				sawBrace = true
			}
			depth++
		case '}', ')', ']':
			if depth > 0 {
				depth--
			}
			if c == '}' && sawBrace && depth == 0 {
				end := i + 1
				if end < len(source) && source[end] == ';' {
					end++
				}
				return end
			}
		case ';':
			if depth == 0 {
				return i + 1
			}
		case '\n':
			if depth == 0 && !sawBrace {
				trimmed := strings.TrimSpace(source[lineStart:i])
				if trimmed != "" && !strings.HasSuffix(trimmed, "=") && !strings.HasSuffix(trimmed, "|") && !strings.HasSuffix(trimmed, "&") {
					return i
				}
			}
		}
	}
	return len(source)
}

func expandRemovalBounds(source string, start, end int) (int, int) {
	for end < len(source) && (source[end] == ' ' || source[end] == '\t') {
		end++
	}
	if end < len(source) && source[end] == '\r' {
		end++
	}
	if end < len(source) && source[end] == '\n' {
		end++
	}
	if end < len(source) && source[end] == '\n' {
		end++
	}
	return start, end
}

func tsContainsIdentifier(text, ident string) bool {
	if ident == "" {
		return false
	}
	re := regexp.MustCompile(`\b` + regexp.QuoteMeta(ident) + `\b`)
	return re.FindStringIndex(text) != nil
}

func computeTSRelativeSpecifier(fromRelPath, toRelPath string) string {
	fromDir := path.Dir(filepath.ToSlash(fromRelPath))
	rel, err := filepath.Rel(filepath.FromSlash(fromDir), filepath.FromSlash(toRelPath))
	if err != nil {
		rel = toRelPath
	}
	slash := filepath.ToSlash(rel)
	// Strip standard TS/JS source extensions.
	for _, ext := range []string{".tsx", ".ts", ".mts", ".cts", ".jsx", ".js", ".mjs", ".cjs"} {
		if strings.HasSuffix(slash, ext) {
			slash = strings.TrimSuffix(slash, ext)
			break
		}
	}
	slash = strings.TrimSuffix(slash, "/index")
	if !strings.HasPrefix(slash, ".") {
		slash = "./" + slash
	}
	return slash
}

func insertTSImportStatement(source, importLine string) string {
	lines := strings.Split(source, "\n")
	insertAt := 0
	for i, line := range lines {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "import ") {
			insertAt = i + 1
			continue
		}
		if i == 0 && (strings.HasPrefix(t, `"use `) || strings.HasPrefix(t, `'use `) || strings.HasPrefix(t, "//")) {
			insertAt = i + 1
			continue
		}
		if t != "" {
			break
		}
	}
	out := make([]string, 0, len(lines)+1)
	out = append(out, lines[:insertAt]...)
	out = append(out, strings.TrimRight(importLine, "\n"))
	out = append(out, lines[insertAt:]...)
	return strings.Join(out, "\n")
}

func rewriteMovedSymbolImports(
	projectRoot, importerRel, sourceRel, targetRel, symbolName, text string,
	aliases []BundlerAlias,
	style TypeScriptCodeStyle,
) string {
	lines := strings.Split(text, "\n")
	var out []string
	changed := false

	matchesSource := func(specifier string) bool {
		// Compare relative resolution or alias resolution against sourceRel (without ext).
		if resolved, ok := ResolveBundlerImportSpecifier(projectRoot, importerRel, specifier, aliases); ok {
			if stripTSExt(resolved) == stripTSExt(sourceRel) {
				return true
			}
		}
		if strings.HasPrefix(specifier, ".") {
			joined := path.Clean(path.Join(path.Dir(importerRel), specifier))
			if stripTSExt(joined) == stripTSExt(sourceRel) || stripTSExt(joined+"/index") == stripTSExt(sourceRel) {
				return true
			}
		}
		return false
	}

	newSpec := computeTSRelativeSpecifier(importerRel, targetRel)

	for _, line := range lines {
		if m := tsImportLinePattern.FindStringSubmatch(line); m != nil {
			prefix, bracePart, fromPart, q1, spec, q2, semi := m[1], m[2], m[3], m[4], m[5], m[6], m[7]
			if matchesSource(spec) {
				inner := strings.TrimSpace(bracePart[1 : len(bracePart)-1])
				rawSpecs := strings.Split(inner, ",")
				var kept, moved []string
				for _, item := range rawSpecs {
					item = strings.TrimSpace(item)
					if item == "" {
						continue
					}
					origName := item
					origName = strings.TrimPrefix(origName, "type ")
					if before, _, hasAs := strings.Cut(origName, " as "); hasAs {
						origName = strings.TrimSpace(before)
					}
					if origName == symbolName {
						moved = append(moved, item)
					} else {
						kept = append(kept, item)
					}
				}
				if len(moved) > 0 {
					changed = true
					if len(kept) > 0 {
						out = append(out, prefix+style.braceWrap(strings.Join(kept, ", "))+fromPart+q1+spec+q2+semi)
					}
					out = append(out, prefix+style.braceWrap(strings.Join(moved, ", "))+fromPart+q1+newSpec+q2+semi)
					continue
				}
			}
		} else if m := tsDefaultImportLine.FindStringSubmatch(line); m != nil {
			prefix, imported, fromPart, q1, spec, q2, semi := m[1], m[2], m[3], m[4], m[5], m[6], m[7]
			if imported == symbolName && matchesSource(spec) {
				changed = true
				out = append(out, prefix+style.braceWrap(imported)+fromPart+q1+newSpec+q2+semi)
				continue
			}
		}
		out = append(out, line)
	}
	if !changed {
		return text
	}
	return strings.Join(out, "\n")
}

func stripTSExt(p string) string {
	p = filepath.ToSlash(filepath.Clean(p))
	for _, ext := range []string{".d.ts", ".d.mts", ".d.cts", ".tsx", ".ts", ".mts", ".cts", ".jsx", ".js", ".mjs", ".cjs"} {
		if strings.HasSuffix(p, ext) {
			return strings.TrimSuffix(p, ext)
		}
	}
	return p
}

// TSSourceTarget represents a resolved "Go to Source Definition" destination.
type TSSourceTarget struct {
	Path   string // project-relative slash path or absolute path for node_modules
	Line   int    // 0-based line
	Column int    // 0-based column
	Origin string // "source", "bundler-alias", "package-source", "dts-sibling"
}

// ResolveTSSourceDefinition resolves an import specifier or `.d.ts` declaration
// target to its concrete TypeScript/JavaScript source file and symbol line.
func ResolveTSSourceDefinition(projectRoot, fromRelPath, specifier, symbolName string, aliases []BundlerAlias) (TSSourceTarget, bool) {
	specifier = strings.TrimSpace(specifier)
	if specifier == "" && fromRelPath != "" && isDTSFile(fromRelPath) {
		if target, ok := resolveSiblingSourceForDTS(projectRoot, fromRelPath, symbolName); ok {
			return target, true
		}
		return TSSourceTarget{}, false
	}

	// 1. Try bundler aliases + tsconfig paths + relative imports.
	if resolved, ok := ResolveBundlerImport(projectRoot, fromRelPath, specifier, aliases); ok {
		if isDTSFile(resolved) {
			if sib, ok := resolveSiblingSourceForDTS(projectRoot, resolved, symbolName); ok {
				return sib, true
			}
		}
		line, col := findTSSymbolLocation(filepath.Join(projectRoot, filepath.FromSlash(resolved)), symbolName)
		return TSSourceTarget{
			Path:   resolved,
			Line:   line,
			Column: col,
			Origin: "bundler-alias",
		}, true
	}

	// 2. Try node_modules/<pkg>/package.json ("source", "exports", "module", "main") to bypass .d.ts types.
	if projectRoot != "" && !strings.HasPrefix(specifier, ".") && !strings.HasPrefix(specifier, "/") {
		pkgName, subpath := splitNodePackageSpecifier(specifier)
		pkgDir := filepath.Join(projectRoot, "node_modules", filepath.FromSlash(pkgName))
		if data, err := readBoundedRegularFile(filepath.Join(pkgDir, "package.json"), jsMaxConfigBytes); err == nil {
			var pkg struct {
				Source string `json:"source"`
				Module string `json:"module"`
				Main   string `json:"main"`
			}
			if json.Unmarshal(data, &pkg) == nil {
				var candidates []string
				if subpath != "" {
					candidates = append(candidates,
						filepath.Join(pkgDir, "src", subpath),
						filepath.Join(pkgDir, subpath),
					)
				} else {
					for _, field := range []string{pkg.Source, pkg.Module, pkg.Main, "src/index.ts", "index.js"} {
						if strings.TrimSpace(field) != "" {
							candidates = append(candidates, filepath.Join(pkgDir, filepath.FromSlash(field)))
						}
					}
				}
				for _, cand := range candidates {
					if hit := probeTSFileOnDisk(cand); hit != "" {
						rel := hit
						if r, err := filepath.Rel(projectRoot, hit); err == nil && filepath.IsLocal(r) {
							rel = filepath.ToSlash(r)
						}
						line, col := findTSSymbolLocation(hit, symbolName)
						return TSSourceTarget{
							Path:   rel,
							Line:   line,
							Column: col,
							Origin: "package-source",
						}, true
					}
				}
			}
		}
	}

	return TSSourceTarget{}, false
}

func isDTSFile(p string) bool {
	lower := strings.ToLower(p)
	return strings.HasSuffix(lower, ".d.ts") || strings.HasSuffix(lower, ".d.mts") || strings.HasSuffix(lower, ".d.cts")
}

func resolveSiblingSourceForDTS(projectRoot, dtsRel, symbolName string) (TSSourceTarget, bool) {
	base := stripTSExt(dtsRel)
	for _, ext := range []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"} {
		candRel := base + ext
		full := candRel
		if !filepath.IsAbs(full) && projectRoot != "" {
			full = filepath.Join(projectRoot, filepath.FromSlash(candRel))
		}
		if fileExists(full) {
			line, col := findTSSymbolLocation(full, symbolName)
			return TSSourceTarget{
				Path:   filepath.ToSlash(candRel),
				Line:   line,
				Column: col,
				Origin: "dts-sibling",
			}, true
		}
	}
	return TSSourceTarget{}, false
}

func splitNodePackageSpecifier(spec string) (pkgName, subpath string) {
	parts := strings.Split(spec, "/")
	if strings.HasPrefix(spec, "@") && len(parts) >= 2 {
		pkgName = parts[0] + "/" + parts[1]
		if len(parts) > 2 {
			subpath = strings.Join(parts[2:], "/")
		}
		return pkgName, subpath
	}
	pkgName = parts[0]
	if len(parts) > 1 {
		subpath = strings.Join(parts[1:], "/")
	}
	return pkgName, subpath
}

func findTSSymbolLocation(absPath, symbolName string) (int, int) {
	if symbolName == "" {
		return 0, 0
	}
	data, err := os.ReadFile(absPath)
	if err != nil || len(data) > 4<<20 {
		return 0, 0
	}
	re := regexp.MustCompile(`\b(?:export\s+(?:default\s+)?)?(?:async\s+)?(?:function\*?|class|interface|type|enum|const|let|var)\s+` + regexp.QuoteMeta(symbolName) + `\b`)
	lines := strings.Split(string(data), "\n")
	for i, line := range lines {
		if loc := re.FindStringIndex(line); loc != nil {
			col := strings.Index(line[loc[0]:], symbolName)
			if col < 0 {
				col = loc[0]
			} else {
				col += loc[0]
			}
			return i, col
		}
	}
	return 0, 0
}
