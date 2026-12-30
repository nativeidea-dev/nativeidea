package workbench

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/base/editor"

	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

type symbolNavSnapshot struct {
	projectRoot   string
	path          string
	language      string
	text          string
	pos           workspace.Position
	openTexts     map[string]string
	externalRoots []string
}

type clickedSymbol struct {
	name       string
	qualifiers []string
	wordRange  editor.Range
	lineText   string
	byteStart  int
	byteEnd    int
}

func (w *workbench) snapshotSymbolNavigation(tree *projectTree, tab *buffer, pos editor.Position) symbolNavSnapshot {
	snap := symbolNavSnapshot{
		path:     tab.path.Get(),
		language: editorLanguage(tab.fileType),
		text:     tab.text,
		pos:      workspace.Position(pos),
	}
	if tree != nil {
		snap.projectRoot = tree.root.Path
		snap.externalRoots = tree.externalLibraryRoots()
	}
	open := make(map[string]string)
	for _, t := range w.allTabs() {
		if t.disk != nil && t.disk.Kind == workspace.TextFile {
			open[t.path.Get()] = t.text
		}
	}
	open[snap.path] = snap.text
	snap.openTexts = open
	return snap
}

func extractClickedSymbol(text string, pos workspace.Position) (clickedSymbol, bool) {
	index := workspace.IndexText(text)
	offset := index.Offset(pos)
	isWord := func(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }

	left, right := offset, offset
	for left > 0 {
		r, n := utf8.DecodeLastRuneInString(text[:left])
		if !isWord(r) {
			break
		}
		left -= n
	}
	for right < len(text) {
		r, n := utf8.DecodeRuneInString(text[right:])
		if !isWord(r) {
			break
		}
		right += n
	}
	if left == right {
		return clickedSymbol{}, false
	}
	name := text[left:right]
	firstRune, _ := utf8.DecodeRuneInString(name)
	if unicode.IsDigit(firstRune) {
		return clickedSymbol{}, false
	}

	lineStart := strings.LastIndexByte(text[:left], '\n') + 1
	lineEnd := strings.IndexByte(text[right:], '\n')
	if lineEnd < 0 {
		lineEnd = len(text)
	} else {
		lineEnd += right
	}
	lineText := strings.TrimSuffix(text[lineStart:lineEnd], "\r")

	// Extract preceding dot-separated qualifiers (e.g. a.b.c before .name).
	var qualifiers []string
	cur := left
	for cur > lineStart {
		// Skip spaces before dot? In code qualifiers are adjacent to '.'.
		if text[cur-1] != '.' {
			break
		}
		cur-- // consume '.'
		qEnd := cur
		for cur > lineStart {
			r, n := utf8.DecodeLastRuneInString(text[:cur])
			if !isWord(r) {
				break
			}
			cur -= n
		}
		if cur == qEnd {
			break
		}
		qualifiers = append(qualifiers, text[cur:qEnd])
	}
	slices.Reverse(qualifiers)

	start := lsp.OffsetToPosition(text, left, lsp.EncodingUTF16)
	end := lsp.OffsetToPosition(text, right, lsp.EncodingUTF16)
	return clickedSymbol{
		name:       name,
		qualifiers: qualifiers,
		wordRange: editor.Range{
			Start: editor.Position{Line: start.Line, Column: start.Character},
			End:   editor.Position{Line: end.Line, Column: end.Character},
		},
		lineText:  lineText,
		byteStart: left,
		byteEnd:   right,
	}, true
}

func resolveLocalSymbolDefinitions(ctx context.Context, snap symbolNavSnapshot) []workspace.SourceLocation {
	if ctx.Err() != nil {
		return nil
	}
	sym, ok := extractClickedSymbol(snap.text, snap.pos)
	if !ok {
		return nil
	}
	var results []workspace.SourceLocation
	switch snap.language {
	case "python":
		results = resolvePythonDefinitions(ctx, snap, sym)
	case "go":
		results = resolveGoDefinitions(ctx, snap, sym)
	default:
		results = resolveGenericDefinitions(ctx, snap, sym)
	}
	return filterSelfLocation(results, snap.path, snap.pos)
}

func filterSelfLocation(locs []workspace.SourceLocation, path string, pos workspace.Position) []workspace.SourceLocation {
	if len(locs) == 0 {
		return nil
	}
	var out []workspace.SourceLocation
	seen := make(map[workspace.SourceLocation]bool, len(locs))
	for _, loc := range locs {
		if loc.Path == "" {
			continue
		}
		if seen[loc] {
			continue
		}
		seen[loc] = true
		if sameNavigationPath(loc.Path, path) &&
			comparePosition(editor.Position(loc.Start), editor.Position(pos)) <= 0 &&
			comparePosition(editor.Position(pos), editor.Position(loc.End)) <= 0 {
			continue
		}
		out = append(out, loc)
	}
	return out
}

// --- Python Local / Workspace / External Library Symbol Resolution ---

type pythonImportEntry struct {
	module    string // e.g. "os.path", "helper", ".utils"
	symbol    string // empty for `import mod [as alias]`
	localName string // binding name in the current file
	level     int    // number of leading dots for relative imports
	isFrom    bool
}

type pythonDecl struct {
	name   string
	kind   string // "def", "class", "assign"
	indent int
	line   int
	start  workspace.Position
	end    workspace.Position
	class  string // enclosing class name if method
	bases  []string
}

var (
	pyDefRe         = regexp.MustCompile(`^([ \t]*)(?:async[ \t]+)?def[ \t]+([A-Za-z_][A-Za-z0-9_]*)\b`)
	pyClassRe       = regexp.MustCompile(`^([ \t]*)class[ \t]+([A-Za-z_][A-Za-z0-9_]*)\b(?:\(([^)]*)\))?`)
	pyAssignRe      = regexp.MustCompile(`^([ \t]*)([A-Za-z_][A-Za-z0-9_]*)[ \t]*(?::[^=]+)?=[ \t]*([A-Za-z_][A-Za-z0-9_.]*)[ \t]*\(`)
	pyTypeAnnotRe   = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*)[ \t]*:[ \t]*([A-Za-z_][A-Za-z0-9_.]*)`)
	pyTopAssignRe   = regexp.MustCompile(`^([ \t]*)([A-Za-z_][A-Za-z0-9_]*)[ \t]*(?::[^=]+)?=[^=]`)
	pyFromImportRe  = regexp.MustCompile(`^[ \t]*from[ \t]+(\.*[A-Za-z0-9_.]*)[ \t]+import[ \t]+(.+)$`)
	pyPlainImportRe = regexp.MustCompile(`^[ \t]*import[ \t]+(.+)$`)
)

func pythonIndent(ws string) int {
	n := 0
	for i := 0; i < len(ws); i++ {
		if ws[i] == '\t' {
			n += 4
		} else {
			n++
		}
	}
	return n
}

func parsePythonImports(source string) []pythonImportEntry {
	var imports []pythonImportEntry
	lines := strings.Split(source, "\n")
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSuffix(lines[i], "\r")
		if idx := strings.IndexByte(line, '#'); idx >= 0 {
			line = line[:idx]
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		// Join parenthesized multi-line `from ... import (...)`.
		if strings.HasPrefix(trimmed, "from ") && strings.Contains(trimmed, "(") && !strings.Contains(trimmed, ")") {
			var combined strings.Builder
			combined.WriteString(trimmed)
			for i+1 < len(lines) {
				i++
				next := strings.TrimSuffix(lines[i], "\r")
				if idx := strings.IndexByte(next, '#'); idx >= 0 {
					next = next[:idx]
				}
				combined.WriteByte(' ')
				combined.WriteString(strings.TrimSpace(next))
				if strings.Contains(next, ")") {
					break
				}
			}
			trimmed = combined.String()
		}
		if m := pyFromImportRe.FindStringSubmatch(trimmed); m != nil {
			rawMod := m[1]
			level := 0
			for level < len(rawMod) && rawMod[level] == '.' {
				level++
			}
			mod := rawMod[level:]
			rest := strings.Trim(strings.TrimSpace(m[2]), "()")
			for _, part := range strings.Split(rest, ",") {
				part = strings.TrimSpace(part)
				if part == "" || part == "*" {
					continue
				}
				orig, alias := splitPythonAlias(part)
				if orig == "" {
					continue
				}
				imports = append(imports, pythonImportEntry{
					module:    mod,
					symbol:    orig,
					localName: alias,
					level:     level,
					isFrom:    true,
				})
			}
			continue
		}
		if m := pyPlainImportRe.FindStringSubmatch(trimmed); m != nil {
			for _, part := range strings.Split(m[1], ",") {
				part = strings.TrimSpace(part)
				if part == "" {
					continue
				}
				orig, alias := splitPythonAlias(part)
				if orig == "" {
					continue
				}
				local := alias
				if local == orig {
					if dot := strings.IndexByte(orig, '.'); dot >= 0 {
						local = orig[:dot]
					}
				}
				imports = append(imports, pythonImportEntry{
					module:    orig,
					localName: local,
					isFrom:    false,
				})
			}
		}
	}
	return imports
}

func splitPythonAlias(part string) (orig, alias string) {
	fields := strings.Fields(part)
	if len(fields) == 0 {
		return "", ""
	}
	orig = fields[0]
	alias = orig
	if len(fields) >= 3 && fields[1] == "as" {
		alias = fields[2]
	}
	return orig, alias
}

func parsePythonDecls(source string) []pythonDecl {
	lines := strings.Split(source, "\n")
	var decls []pythonDecl
	type classFrame struct {
		name   string
		indent int
	}
	var stack []classFrame

	for lineNum, raw := range lines {
		line := strings.TrimSuffix(raw, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		wsLen := len(line) - len(strings.TrimLeft(line, " \t"))
		indent := pythonIndent(line[:wsLen])
		for len(stack) > 0 && indent <= stack[len(stack)-1].indent {
			stack = stack[:len(stack)-1]
		}
		enclosing := ""
		if len(stack) > 0 {
			enclosing = stack[len(stack)-1].name
		}
		if m := pyClassRe.FindStringSubmatchIndex(line); m != nil {
			name := line[m[4]:m[5]]
			var bases []string
			if m[6] >= 0 && m[7] >= 0 {
				for _, b := range strings.Split(line[m[6]:m[7]], ",") {
					b = strings.TrimSpace(b)
					if idx := strings.IndexByte(b, '['); idx >= 0 {
						b = strings.TrimSpace(b[:idx])
					}
					if b != "" && !strings.Contains(b, "=") {
						bases = append(bases, b)
					}
				}
			}
			decls = append(decls, pythonDecl{
				name:   name,
				kind:   "class",
				indent: indent,
				line:   lineNum,
				start:  workspace.Position{Line: lineNum, Column: workspace.UTF16Len(line[:m[4]])},
				end:    workspace.Position{Line: lineNum, Column: workspace.UTF16Len(line[:m[5]])},
				class:  enclosing,
				bases:  bases,
			})
			stack = append(stack, classFrame{name: name, indent: indent})
			continue
		}
		if m := pyDefRe.FindStringSubmatchIndex(line); m != nil {
			name := line[m[4]:m[5]]
			decls = append(decls, pythonDecl{
				name:   name,
				kind:   "def",
				indent: indent,
				line:   lineNum,
				start:  workspace.Position{Line: lineNum, Column: workspace.UTF16Len(line[:m[4]])},
				end:    workspace.Position{Line: lineNum, Column: workspace.UTF16Len(line[:m[5]])},
				class:  enclosing,
			})
			continue
		}
		if indent == 0 || enclosing != "" {
			if m := pyTopAssignRe.FindStringSubmatchIndex(line); m != nil {
				name := line[m[4]:m[5]]
				if name != "_" {
					decls = append(decls, pythonDecl{
						name:   name,
						kind:   "assign",
						indent: indent,
						line:   lineNum,
						start:  workspace.Position{Line: lineNum, Column: workspace.UTF16Len(line[:m[4]])},
						end:    workspace.Position{Line: lineNum, Column: workspace.UTF16Len(line[:m[5]])},
						class:  enclosing,
					})
				}
			}
		}
	}
	return decls
}

func enclosingPythonClass(source string, targetLine int) (string, []string) {
	lines := strings.Split(source, "\n")
	if targetLine < 0 || targetLine >= len(lines) {
		return "", nil
	}
	target := strings.TrimSuffix(lines[targetLine], "\r")
	targetIndent := pythonIndent(target[:len(target)-len(strings.TrimLeft(target, " \t"))])
	for i := targetLine - 1; i >= 0; i-- {
		line := strings.TrimSuffix(lines[i], "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := pythonIndent(line[:len(line)-len(strings.TrimLeft(line, " \t"))])
		if indent < targetIndent {
			if m := pyClassRe.FindStringSubmatch(line); m != nil {
				var bases []string
				if m[3] != "" {
					for _, b := range strings.Split(m[3], ",") {
						b = strings.TrimSpace(b)
						if idx := strings.IndexByte(b, '['); idx >= 0 {
							b = strings.TrimSpace(b[:idx])
						}
						if b != "" && !strings.Contains(b, "=") {
							bases = append(bases, b)
						}
					}
				}
				return m[2], bases
			}
			targetIndent = indent
		}
	}
	return "", nil
}

func inferPythonVarType(source string, targetLine int, varName string) string {
	lines := strings.Split(source, "\n")
	if targetLine >= len(lines) {
		targetLine = len(lines) - 1
	}
	// Scan upwards from targetLine for `varName = ClassName(...)` or `varName: ClassName`.
	for i := targetLine; i >= 0; i-- {
		line := strings.TrimSuffix(lines[i], "\r")
		if m := pyAssignRe.FindStringSubmatch(line); m != nil && m[2] == varName {
			return m[3]
		}
		for _, m := range pyTypeAnnotRe.FindAllStringSubmatch(line, -1) {
			if m[1] == varName && m[2] != "" {
				return m[2]
			}
		}
	}
	return ""
}

func pythonFileContent(snap symbolNavSnapshot, path string) (string, bool) {
	if text, ok := snap.openTexts[path]; ok {
		return text, true
	}
	full := path
	if !filepath.IsAbs(full) && snap.projectRoot != "" {
		full = filepath.Join(snap.projectRoot, path)
	}
	info, err := os.Stat(full)
	if err != nil || info.IsDir() || info.Size() > 2*1024*1024 {
		return "", false
	}
	raw, err := os.ReadFile(full)
	if err != nil {
		return "", false
	}
	return string(raw), true
}

func resolvePythonModuleFile(snap symbolNavSnapshot, mod string, level int) string {
	currentAbs := snap.path
	if !filepath.IsAbs(currentAbs) && snap.projectRoot != "" {
		currentAbs = filepath.Join(snap.projectRoot, snap.path)
	}
	currentDir := filepath.Dir(currentAbs)

	var searchDirs []string
	if level > 0 {
		dir := currentDir
		for i := 1; i < level; i++ {
			dir = filepath.Dir(dir)
		}
		searchDirs = append(searchDirs, dir)
	} else {
		if currentDir != "" {
			searchDirs = append(searchDirs, currentDir)
		}
		if snap.projectRoot != "" {
			searchDirs = append(searchDirs, snap.projectRoot, filepath.Join(snap.projectRoot, "src"))
		}
		searchDirs = append(searchDirs, snap.externalRoots...)
	}

	parts := strings.Split(mod, ".")
	if mod == "" {
		parts = nil
	}
	candidates := func(base string) []string {
		if len(parts) == 0 {
			return []string{
				filepath.Join(base, "__init__.py"),
				filepath.Join(base, "__init__.pyi"),
			}
		}
		joined := filepath.Join(append([]string{base}, parts...)...)
		return []string{
			joined + ".py",
			joined + ".pyi",
			filepath.Join(joined, "__init__.py"),
			filepath.Join(joined, "__init__.pyi"),
		}
	}

	normalizeResult := func(abs string) string {
		if snap.projectRoot != "" {
			if rel, err := filepath.Rel(snap.projectRoot, abs); err == nil && filepath.IsLocal(rel) && rel != "." {
				return rel
			}
		}
		return filepath.Clean(abs)
	}

	for _, dir := range searchDirs {
		if dir == "" {
			continue
		}
		for _, cand := range candidates(dir) {
			norm := normalizeResult(cand)
			if _, ok := snap.openTexts[norm]; ok {
				return norm
			}
			if info, err := os.Stat(cand); err == nil && !info.IsDir() {
				return norm
			}
		}
	}
	return ""
}

func findPythonDeclInSource(path, source, name, className string) []workspace.SourceLocation {
	decls := parsePythonDecls(source)
	var exact, fallback []workspace.SourceLocation
	for _, d := range decls {
		if d.name != name {
			continue
		}
		loc := workspace.SourceLocation{Path: path, Start: d.start, End: d.end}
		if className != "" {
			if d.class == className {
				exact = append(exact, loc)
			}
			continue
		}
		if d.kind == "def" || d.kind == "class" {
			if d.class == "" {
				exact = append(exact, loc)
			} else {
				fallback = append(fallback, loc)
			}
		} else {
			fallback = append(fallback, loc)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return fallback
}

func findPythonSymbolInModule(snap symbolNavSnapshot, mod string, level int, symbol string, depth int) []workspace.SourceLocation {
	if depth > 2 {
		return nil
	}
	modPath := resolvePythonModuleFile(snap, mod, level)
	if modPath == "" {
		// Try mod.symbol as a submodule (e.g. `from pkg import submod`).
		if symbol != "" {
			sub := symbol
			if mod != "" {
				sub = mod + "." + symbol
			}
			if subPath := resolvePythonModuleFile(snap, sub, level); subPath != "" {
				return []workspace.SourceLocation{{Path: subPath}}
			}
		}
		return nil
	}
	if symbol == "" {
		return []workspace.SourceLocation{{Path: modPath}}
	}
	text, ok := pythonFileContent(snap, modPath)
	if !ok {
		return []workspace.SourceLocation{{Path: modPath}}
	}
	if locs := findPythonDeclInSource(modPath, text, symbol, ""); len(locs) > 0 {
		return locs
	}
	// Follow one level of re-exports (e.g., `__init__.py` containing `from .core import Foo`).
	subSnap := snap
	subSnap.path = modPath
	subSnap.text = text
	for _, imp := range parsePythonImports(text) {
		if imp.isFrom && imp.localName == symbol {
			if locs := findPythonSymbolInModule(subSnap, imp.module, imp.level, imp.symbol, depth+1); len(locs) > 0 {
				return locs
			}
		}
	}
	// Try submodule file inside package.
	if strings.HasSuffix(modPath, "__init__.py") || strings.HasSuffix(modPath, "__init__.pyi") {
		sub := symbol
		if mod != "" {
			sub = mod + "." + symbol
		}
		if subPath := resolvePythonModuleFile(snap, sub, level); subPath != "" {
			return []workspace.SourceLocation{{Path: subPath}}
		}
	}
	return nil
}

func resolvePythonDefinitions(ctx context.Context, snap symbolNavSnapshot, sym clickedSymbol) []workspace.SourceLocation {
	imports := parsePythonImports(snap.text)
	trimmedLine := strings.TrimSpace(sym.lineText)

	// 1. Click directly on an import statement.
	if strings.HasPrefix(trimmedLine, "import ") || strings.HasPrefix(trimmedLine, "from ") {
		for _, imp := range imports {
			if imp.isFrom && (sym.name == imp.localName || sym.name == imp.symbol) {
				if locs := findPythonSymbolInModule(snap, imp.module, imp.level, imp.symbol, 0); len(locs) > 0 {
					return locs
				}
			}
			if imp.module != "" {
				full := strings.Join(append(slices.Clone(sym.qualifiers), sym.name), ".")
				if imp.module == full || strings.HasPrefix(imp.module, full+".") || imp.localName == sym.name {
					targetMod := imp.module
					if full != "" && strings.HasPrefix(imp.module, full+".") {
						targetMod = full
					}
					if modPath := resolvePythonModuleFile(snap, targetMod, imp.level); modPath != "" {
						return []workspace.SourceLocation{{Path: modPath}}
					}
				}
			}
		}
	}

	// Helper to resolve a class method (including base classes in same file or imported files).
	findClassMethod := func(className, methodName string) []workspace.SourceLocation {
		if locs := findPythonDeclInSource(snap.path, snap.text, methodName, className); len(locs) > 0 {
			return locs
		}
		// Check base classes declared in the current file.
		for _, d := range parsePythonDecls(snap.text) {
			if d.kind == "class" && d.name == className {
				for _, base := range d.bases {
					baseName := base
					if idx := strings.LastIndexByte(baseName, '.'); idx >= 0 {
						baseName = baseName[idx+1:]
					}
					if locs := findPythonDeclInSource(snap.path, snap.text, methodName, baseName); len(locs) > 0 {
						return locs
					}
				}
			}
		}
		// Check imported class definition.
		for _, imp := range imports {
			if imp.isFrom && imp.localName == className {
				if modPath := resolvePythonModuleFile(snap, imp.module, imp.level); modPath != "" {
					if text, ok := pythonFileContent(snap, modPath); ok {
						if locs := findPythonDeclInSource(modPath, text, methodName, imp.symbol); len(locs) > 0 {
							return locs
						}
					}
				}
			}
		}
		// Check workspace files for className.methodName.
		return scanWorkspacePythonMethod(ctx, snap, className, methodName)
	}

	// 2. Qualified access: `qual.name` (e.g. `self.foo`, `cls.bar`, `helper.greet`, `os.path.join`, `svc.run`).
	if len(sym.qualifiers) > 0 {
		first := sym.qualifiers[0]
		fullQual := strings.Join(sym.qualifiers, ".")

		// 2a. `self.method` / `cls.method`.
		if len(sym.qualifiers) == 1 && (first == "self" || first == "cls") {
			if cls, bases := enclosingPythonClass(snap.text, snap.pos.Line); cls != "" {
				if locs := findClassMethod(cls, sym.name); len(locs) > 0 {
					return locs
				}
				for _, base := range bases {
					if locs := findClassMethod(base, sym.name); len(locs) > 0 {
						return locs
					}
				}
			}
		}

		// 2b. Imported module qualifier (`import helper`, `import pkg.mod as m`, `from pkg import mod`).
		for _, imp := range imports {
			if !imp.isFrom {
				if imp.localName == first {
					mod := imp.module
					if len(sym.qualifiers) > 1 {
						// e.g. `import os.path` or `import pkg` with `pkg.sub.fn`
						if imp.localName == imp.module {
							mod = fullQual
						} else if strings.HasPrefix(imp.module, first+".") {
							mod = fullQual
						} else {
							mod = imp.module + "." + strings.Join(sym.qualifiers[1:], ".")
						}
					}
					if locs := findPythonSymbolInModule(snap, mod, 0, sym.name, 0); len(locs) > 0 {
						return locs
					}
				}
				if imp.module == fullQual {
					if locs := findPythonSymbolInModule(snap, imp.module, 0, sym.name, 0); len(locs) > 0 {
						return locs
					}
				}
			} else if imp.localName == first {
				// `from pkg import submod` -> `submod.func()` OR `from pkg import Cls` -> `Cls.method()`.
				subMod := imp.symbol
				if imp.module != "" {
					subMod = imp.module + "." + imp.symbol
				}
				if len(sym.qualifiers) > 1 {
					subMod += "." + strings.Join(sym.qualifiers[1:], ".")
				}
				if locs := findPythonSymbolInModule(snap, subMod, imp.level, sym.name, 0); len(locs) > 0 {
					return locs
				}
				if modPath := resolvePythonModuleFile(snap, imp.module, imp.level); modPath != "" {
					if text, ok := pythonFileContent(snap, modPath); ok {
						if locs := findPythonDeclInSource(modPath, text, sym.name, imp.symbol); len(locs) > 0 {
							return locs
						}
					}
				}
			}
		}

		// 2c. Receiver is a class name or typed/constructed local variable (`svc = Service()` -> `svc.method()`).
		lastQual := sym.qualifiers[len(sym.qualifiers)-1]
		if locs := findClassMethod(lastQual, sym.name); len(locs) > 0 {
			return locs
		}
		if inferred := inferPythonVarType(snap.text, snap.pos.Line, lastQual); inferred != "" {
			if dot := strings.LastIndexByte(inferred, '.'); dot >= 0 {
				modPart, typePart := inferred[:dot], inferred[dot+1:]
				for _, imp := range imports {
					if imp.localName == modPart {
						if modPath := resolvePythonModuleFile(snap, imp.module, imp.level); modPath != "" {
							if text, ok := pythonFileContent(snap, modPath); ok {
								if locs := findPythonDeclInSource(modPath, text, sym.name, typePart); len(locs) > 0 {
									return locs
								}
							}
						}
					}
				}
				inferred = typePart
			}
			if locs := findClassMethod(inferred, sym.name); len(locs) > 0 {
				return locs
			}
		}

		// 2d. Direct module lookup on workspace or external library roots (e.g. `helper.greet`).
		if locs := findPythonSymbolInModule(snap, fullQual, 0, sym.name, 0); len(locs) > 0 {
			return locs
		}

		// 2e. Fallback: any method/function named `sym.name` in current file or workspace.
		if locs := findPythonDeclInSource(snap.path, snap.text, sym.name, ""); len(locs) > 0 {
			return locs
		}
		return scanWorkspacePythonSymbol(ctx, snap, sym.name)
	}

	// 3. Unqualified identifier: check imports first (`from helper import greet`).
	for _, imp := range imports {
		if imp.localName != sym.name {
			continue
		}
		if imp.isFrom {
			if locs := findPythonSymbolInModule(snap, imp.module, imp.level, imp.symbol, 0); len(locs) > 0 {
				return locs
			}
		} else {
			if modPath := resolvePythonModuleFile(snap, imp.module, 0); modPath != "" {
				return []workspace.SourceLocation{{Path: modPath}}
			}
		}
	}

	// 4. Same-file declaration (`def`, `class`, top-level assignment).
	if locs := findPythonDeclInSource(snap.path, snap.text, sym.name, ""); len(locs) > 0 {
		return locs
	}

	// 5. Workspace `.py`/`.pyi` scan.
	return scanWorkspacePythonSymbol(ctx, snap, sym.name)
}

func scanWorkspacePythonMethod(ctx context.Context, snap symbolNavSnapshot, className, methodName string) []workspace.SourceLocation {
	var out []workspace.SourceLocation
	visitWorkspaceFiles(ctx, snap, []string{".py", ".pyi"}, func(relPath, content string) bool {
		if sameNavigationPath(relPath, snap.path) {
			return true
		}
		if locs := findPythonDeclInSource(relPath, content, methodName, className); len(locs) > 0 {
			out = append(out, locs...)
			return false
		}
		return true
	})
	return out
}

func scanWorkspacePythonSymbol(ctx context.Context, snap symbolNavSnapshot, name string) []workspace.SourceLocation {
	var out []workspace.SourceLocation
	visitWorkspaceFiles(ctx, snap, []string{".py", ".pyi"}, func(relPath, content string) bool {
		if sameNavigationPath(relPath, snap.path) {
			return true
		}
		if locs := findPythonDeclInSource(relPath, content, name, ""); len(locs) > 0 {
			out = append(out, locs...)
			if len(out) >= 16 {
				return false
			}
		}
		return true
	})
	return out
}

// --- Go Local / Workspace AST Fallback Symbol Resolution ---

func resolveGoDefinitions(ctx context.Context, snap symbolNavSnapshot, sym clickedSymbol) []workspace.SourceLocation {
	findInGoFile := func(path, source, name, recvType string) []workspace.SourceLocation {
		fset := token.NewFileSet()
		file, _ := parser.ParseFile(fset, path, source, parser.SkipObjectResolution)
		if file == nil {
			return nil
		}
		idx := workspace.IndexText(source)
		identLoc := func(id *ast.Ident) workspace.SourceLocation {
			start := fset.PositionFor(id.Pos(), false).Offset
			end := start + len(id.Name)
			return workspace.SourceLocation{
				Path:  path,
				Start: idx.Position(start),
				End:   idx.Position(end),
			}
		}
		var exact, fallback []workspace.SourceLocation
		for _, decl := range file.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Name == nil || d.Name.Name != name {
					continue
				}
				loc := identLoc(d.Name)
				if recvType != "" {
					if d.Recv != nil && len(d.Recv.List) > 0 {
						if goExprBaseName(d.Recv.List[0].Type) == recvType {
							exact = append(exact, loc)
							continue
						}
					}
					fallback = append(fallback, loc)
				} else if d.Recv == nil {
					exact = append(exact, loc)
				} else {
					fallback = append(fallback, loc)
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch s := spec.(type) {
					case *ast.TypeSpec:
						if s.Name != nil && s.Name.Name == name {
							exact = append(exact, identLoc(s.Name))
						}
					case *ast.ValueSpec:
						for _, id := range s.Names {
							if id.Name == name {
								exact = append(exact, identLoc(id))
							}
						}
					}
				}
			}
		}
		if len(exact) > 0 {
			return exact
		}
		return fallback
	}

	// If qualified `pkg.Sym`, try resolving workspace package directory from imports.
	if len(sym.qualifiers) == 1 {
		qual := sym.qualifiers[0]
		fset := token.NewFileSet()
		if file, _ := parser.ParseFile(fset, snap.path, snap.text, parser.ImportsOnly); file != nil {
			for _, imp := range file.Imports {
				impPath := strings.Trim(imp.Path.Value, `"`)
				alias := filepath.Base(impPath)
				if imp.Name != nil && imp.Name.Name != "" && imp.Name.Name != "_" && imp.Name.Name != "." {
					alias = imp.Name.Name
				}
				if alias != qual {
					continue
				}
				var pkgMatches []workspace.SourceLocation
				visitWorkspaceFiles(ctx, snap, []string{".go"}, func(relPath, content string) bool {
					dir := filepath.ToSlash(filepath.Dir(relPath))
					if dir == impPath || strings.HasSuffix("/"+dir, "/"+impPath) || filepath.Base(dir) == filepath.Base(impPath) {
						if locs := findInGoFile(relPath, content, sym.name, ""); len(locs) > 0 {
							pkgMatches = append(pkgMatches, locs...)
						}
					}
					return len(pkgMatches) < 8
				})
				if len(pkgMatches) > 0 {
					return pkgMatches
				}
			}
		}
	}

	// Current file first.
	if locs := findInGoFile(snap.path, snap.text, sym.name, ""); len(locs) > 0 {
		return locs
	}
	// Same directory `.go` files next.
	var sameDir, other []workspace.SourceLocation
	curDir := filepath.Dir(snap.path)
	visitWorkspaceFiles(ctx, snap, []string{".go"}, func(relPath, content string) bool {
		if sameNavigationPath(relPath, snap.path) {
			return true
		}
		locs := findInGoFile(relPath, content, sym.name, "")
		if len(locs) == 0 {
			return true
		}
		if filepath.Dir(relPath) == curDir {
			sameDir = append(sameDir, locs...)
		} else {
			other = append(other, locs...)
		}
		return len(sameDir) < 8 && len(other) < 16
	})
	if len(sameDir) > 0 {
		return sameDir
	}
	return other
}

func goExprBaseName(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.StarExpr:
		return goExprBaseName(e.X)
	case *ast.IndexExpr:
		return goExprBaseName(e.X)
	case *ast.IndexListExpr:
		return goExprBaseName(e.X)
	default:
		return ""
	}
}

// --- General Language Local / Workspace Fallback ---

func genericDeclPatterns(name string) []*regexp.Regexp {
	q := regexp.QuoteMeta(name)
	return []*regexp.Regexp{
		// function/method/class/interface/struct/type/trait/enum declarations
		regexp.MustCompile(`\b(?:func|function|def|fn|sub|class|interface|struct|trait|enum|type|protocol|record|actor)\s+(?:<[^>]+>\s+)?(` + q + `)\b`),
		// Java/C#/C++/TS/JS method definitions: `name(...) {` or `name(...): ReturnType {`
		regexp.MustCompile(`^[ \t]*(?:(?:public|private|protected|internal|static|final|abstract|virtual|override|async|export|default|readonly|const|inline|extern|suspend|fun)\s+)*[A-Za-z_][A-Za-z0-9_<>,\[\]\s*&?]*\b(` + q + `)\s*\([^;]*\)\s*(?::[^{;]+)?\{`),
		// JS/TS method shorthand inside class/object: `  methodName(args) {`
		regexp.MustCompile(`^[ \t]*(?:(?:public|private|protected|static|async|get|set)\s+)*(` + q + `)\s*(?:<[^>]+>)?\s*\([^;]*\)\s*(?::[^{;]+)?\{`),
		// JS/TS const/let/var arrow function: `const name = (...) =>`
		regexp.MustCompile(`\b(?:const|let|var)\s+(` + q + `)\s*(?::[^=]+)?=\s*(?:async\s*)?(?:\([^)]*\)|[A-Za-z_][A-Za-z0-9_]*)\s*=>`),
	}
}

func findGenericDeclInSource(path, source, name string) []workspace.SourceLocation {
	patterns := genericDeclPatterns(name)
	lines := strings.Split(source, "\n")
	var out []workspace.SourceLocation
	for lineNum, raw := range lines {
		line := strings.TrimSuffix(raw, "\r")
		if !strings.Contains(line, name) {
			continue
		}
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "/*") || strings.HasPrefix(trimmed, "*") {
			continue
		}
		for _, re := range patterns {
			if m := re.FindStringSubmatchIndex(line); m != nil && len(m) >= 4 && m[2] >= 0 {
				out = append(out, workspace.SourceLocation{
					Path:  path,
					Start: workspace.Position{Line: lineNum, Column: workspace.UTF16Len(line[:m[2]])},
					End:   workspace.Position{Line: lineNum, Column: workspace.UTF16Len(line[:m[3]])},
				})
				break
			}
		}
	}
	return out
}

func resolveGenericDefinitions(ctx context.Context, snap symbolNavSnapshot, sym clickedSymbol) []workspace.SourceLocation {
	if locs := findGenericDeclInSource(snap.path, snap.text, sym.name); len(locs) > 0 {
		return locs
	}
	ext := strings.ToLower(filepath.Ext(snap.path))
	exts := compatibleExtensions(ext)
	var out []workspace.SourceLocation
	visitWorkspaceFiles(ctx, snap, exts, func(relPath, content string) bool {
		if sameNavigationPath(relPath, snap.path) {
			return true
		}
		if locs := findGenericDeclInSource(relPath, content, sym.name); len(locs) > 0 {
			out = append(out, locs...)
			if len(out) >= 16 {
				return false
			}
		}
		return true
	})
	return out
}

func compatibleExtensions(ext string) []string {
	switch ext {
	case ".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs":
		return []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"}
	case ".c", ".h", ".cpp", ".cc", ".cxx", ".hpp", ".hh", ".hxx":
		return []string{".h", ".hpp", ".hh", ".hxx", ".c", ".cpp", ".cc", ".cxx"}
	default:
		if ext == "" {
			return nil
		}
		return []string{ext}
	}
}

func visitWorkspaceFiles(ctx context.Context, snap symbolNavSnapshot, exts []string, visit func(relPath, content string) bool) {
	visited := make(map[string]bool)
	matchesExt := func(p string) bool {
		if len(exts) == 0 {
			return true
		}
		ext := strings.ToLower(filepath.Ext(p))
		return slices.Contains(exts, ext)
	}
	// Check open tabs first (includes unsaved drafts).
	for path, content := range snap.openTexts {
		if ctx.Err() != nil {
			return
		}
		if !matchesExt(path) {
			continue
		}
		visited[normalizeNavigationPath(path)] = true
		if !visit(path, content) {
			return
		}
	}
	if snap.projectRoot == "" {
		return
	}
	const maxFiles = 250
	const maxFileBytes = 1024 * 1024
	count := 0
	_ = filepath.WalkDir(snap.projectRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil || ctx.Err() != nil {
			return fs.SkipAll
		}
		name := d.Name()
		if d.IsDir() {
			if path != snap.projectRoot && isSkippedNavDir(name) {
				return filepath.SkipDir
			}
			return nil
		}
		if !matchesExt(name) {
			return nil
		}
		rel, relErr := filepath.Rel(snap.projectRoot, path)
		if relErr != nil || !filepath.IsLocal(rel) || visited[normalizeNavigationPath(rel)] {
			return nil
		}
		count++
		if count > maxFiles {
			return fs.SkipAll
		}
		info, statErr := d.Info()
		if statErr != nil || info.Size() > maxFileBytes {
			return nil
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil
		}
		if !visit(rel, string(raw)) {
			return fs.SkipAll
		}
		return nil
	})
}

func isSkippedNavDir(name string) bool {
	switch name {
	case ".git", ".hg", ".svn", "node_modules", "target", "dist", "build", "__pycache__", ".venv", "venv", ".tox", ".mypy_cache", ".pytest_cache", ".idea", "vendor":
		return true
	default:
		return strings.HasPrefix(name, ".")
	}
}
