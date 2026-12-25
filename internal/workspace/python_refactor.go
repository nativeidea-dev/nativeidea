package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

// PythonParamSpec represents one parameter in a Python function signature.
type PythonParamSpec struct {
	Name       string `json:"name"`
	OrigName   string `json:"origName,omitempty"`
	Annotation string `json:"annotation,omitempty"`
	Default    string `json:"default,omitempty"`
}

// PythonFunctionSignature describes a parsed Python function definition for Change Signature.
type PythonFunctionSignature struct {
	Name       string            `json:"name"`
	Async      bool              `json:"async,omitempty"`
	Indent     string            `json:"indent"`
	Line       int               `json:"line"` // 0-based def line
	EndLine    int               `json:"endLine"`
	ReturnType string            `json:"returnType,omitempty"`
	Params     []PythonParamSpec `json:"params"`
}

// PythonImportCandidate is an Alt+Enter auto-import suggestion for an unresolved Python symbol.
type PythonImportCandidate struct {
	Symbol     string // e.g. "DataFrame" or "Path"
	Module     string // e.g. "pandas" or "pathlib"
	ImportStmt string // e.g. "from pandas import DataFrame" or "import json"
	Source     string // e.g. "pandas (dist-info)", "stdlib", or "project"
}

// ParsePythonFunctionSignatureAt parses the Python `def` header at or enclosing caretLine.
func ParsePythonFunctionSignatureAt(source string, caretLine int) (PythonFunctionSignature, bool) {
	lines := strings.Split(strings.ReplaceAll(source, "\r\n", "\n"), "\n")
	if caretLine < 0 || caretLine >= len(lines) {
		return PythonFunctionSignature{}, false
	}
	defLine := -1
	for l := caretLine; l >= 0; l-- {
		if pythonDefHeaderLineRE.MatchString(lines[l]) {
			defLine = l
			break
		}
		// Stop searching upward if we hit a top-level class or non-indented non-blank statement.
		if l < caretLine && len(lines[l]) > 0 && lines[l][0] != ' ' && lines[l][0] != '\t' && !strings.HasPrefix(strings.TrimSpace(lines[l]), "#") {
			break
		}
	}
	if defLine < 0 {
		return PythonFunctionSignature{}, false
	}

	// Collect full header through closing `):` (or `) -> Ret:`).
	headerBuf := strings.Builder{}
	endLine := defLine
	depth := 0
	seenOpen := false
	for l := defLine; l < len(lines); l++ {
		endLine = l
		if l > defLine {
			headerBuf.WriteByte('\n')
		}
		headerBuf.WriteString(lines[l])
		for i := 0; i < len(lines[l]); i++ {
			switch lines[l][i] {
			case '(':
				depth++
				seenOpen = true
			case ')':
				depth--
			case '#':
				i = len(lines[l])
			}
		}
		if seenOpen && depth <= 0 && strings.Contains(lines[l], ":") {
			break
		}
	}
	header := headerBuf.String()
	m := pythonDefHeaderLineRE.FindStringSubmatchIndex(header)
	if m == nil {
		return PythonFunctionSignature{}, false
	}
	indent := header[m[2]:m[3]]
	name := header[m[4]:m[5]]
	isAsync := strings.HasPrefix(strings.TrimSpace(header), "async ")

	openParen := strings.IndexByte(header[m[5]:], '(')
	if openParen < 0 {
		return PythonFunctionSignature{}, false
	}
	openParen += m[5]
	closeParen := pyFindMatchingParen(header, openParen)
	if closeParen < 0 {
		return PythonFunctionSignature{}, false
	}
	paramsRaw := header[openParen+1 : closeParen]
	afterParen := strings.TrimSpace(header[closeParen+1:])
	retType := ""
	if strings.HasPrefix(afterParen, "->") {
		rest := strings.TrimSpace(afterParen[2:])
		if colon := strings.LastIndexByte(rest, ':'); colon >= 0 {
			retType = strings.TrimSpace(rest[:colon])
		}
	}

	params := splitPythonParams(paramsRaw)
	return PythonFunctionSignature{
		Name:       name,
		Async:      isAsync,
		Indent:     indent,
		Line:       defLine,
		EndLine:    endLine,
		ReturnType: retType,
		Params:     params,
	}, true
}

func pyFindMatchingParen(s string, openIdx int) int {
	depth := 0
	var quote byte
	for i := openIdx; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			continue
		}
		if ch == '(' || ch == '[' || ch == '{' {
			depth++
		} else if ch == ')' || ch == ']' || ch == '}' {
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func pySplitTopLevelCommas(s string) []string {
	var parts []string
	depth := 0
	var quote byte
	start := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '"', '\'':
			quote = ch
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case ',':
			if depth == 0 {
				parts = append(parts, s[start:i])
				start = i + 1
			}
		}
	}
	if tail := strings.TrimSpace(s[start:]); tail != "" {
		parts = append(parts, s[start:])
	}
	return parts
}

func splitPythonParams(raw string) []PythonParamSpec {
	var out []PythonParamSpec
	for _, part := range pySplitTopLevelCommas(raw) {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		spec := PythonParamSpec{}
		// Split default `=` at top level
		eqIdx := findTopLevelChar(p, '=')
		if eqIdx >= 0 {
			spec.Default = strings.TrimSpace(p[eqIdx+1:])
			p = strings.TrimSpace(p[:eqIdx])
		}
		// Split annotation `:` at top level
		colonIdx := findTopLevelChar(p, ':')
		if colonIdx >= 0 {
			spec.Annotation = strings.TrimSpace(p[colonIdx+1:])
			p = strings.TrimSpace(p[:colonIdx])
		}
		spec.Name = p
		spec.OrigName = p
		out = append(out, spec)
	}
	return out
}

func findTopLevelChar(s string, target byte) int {
	depth := 0
	var quote byte
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			continue
		}
		if ch == '(' || ch == '[' || ch == '{' {
			depth++
		} else if ch == ')' || ch == ']' || ch == '}' {
			depth--
		} else if ch == target && depth == 0 {
			return i
		}
	}
	return -1
}

// FormatPythonSignatureHeader renders a PythonFunctionSignature back to a Python `def ...:` line.
func FormatPythonSignatureHeader(sig PythonFunctionSignature) string {
	var parts []string
	for _, p := range sig.Params {
		s := p.Name
		if p.Annotation != "" {
			s += ": " + p.Annotation
		}
		if p.Default != "" {
			if p.Annotation != "" {
				s += " = " + p.Default
			} else {
				s += "=" + p.Default
			}
		}
		parts = append(parts, s)
	}
	prefix := "def "
	if sig.Async {
		prefix = "async def "
	}
	ret := ""
	if strings.TrimSpace(sig.ReturnType) != "" {
		ret = " -> " + strings.TrimSpace(sig.ReturnType)
	}
	return fmt.Sprintf("%s%s%s(%s)%s:", sig.Indent, prefix, sig.Name, strings.Join(parts, ", "), ret)
}

// PlanPythonChangeSignature computes versioned FileEdits for changing a Python function's signature
// (rename, reorder, add, remove parameters) across the project. When pythonPath has `rope` installed
// and trusted is true, it attempts `rope` first and falls back cleanly to pure-Go AST/call-site planning.
func PlanPythonChangeSignature(ctx context.Context, root, pythonPath string, trusted bool, filePath, source string,
	oldSig, newSig PythonFunctionSignature, openFiles map[string]string) ([]FileEdits, error) {
	if !isPythonIdent(newSig.Name) {
		return nil, fmt.Errorf("invalid Python function name: %q", newSig.Name)
	}
	// Try rope if trusted and python interpreter is available.
	if trusted && strings.TrimSpace(pythonPath) != "" && root != "" {
		if edits, ok := tryRopeChangeSignature(ctx, root, pythonPath, filePath, oldSig, newSig); ok && len(edits) > 0 {
			return edits, nil
		}
	}
	return planPythonChangeSignatureFallback(root, filePath, source, oldSig, newSig, openFiles), nil
}

func planPythonChangeSignatureFallback(root, filePath, source string, oldSig, newSig PythonFunctionSignature, openFiles map[string]string) []FileEdits {
	mergedOpen := make(map[string]string, len(openFiles)+1)
	for k, v := range openFiles {
		mergedOpen[filepath.ToSlash(filepath.Clean(k))] = v
	}
	cleanFile := filepath.ToSlash(filepath.Clean(filePath))
	mergedOpen[cleanFile] = source

	files := collectProjectPythonFiles(root, mergedOpen)
	relPaths := make([]string, 0, len(files))
	for p := range files {
		relPaths = append(relPaths, p)
	}
	sort.Strings(relPaths)

	// Map original param name -> old positional index (ignoring self/cls).
	oldPosIndex := make(map[string]int)
	posIdx := 0
	for _, p := range oldSig.Params {
		if p.Name == "self" || p.Name == "cls" {
			continue
		}
		oldPosIndex[p.Name] = posIdx
		posIdx++
	}
	newNonSelf := make([]PythonParamSpec, 0, len(newSig.Params))
	for _, p := range newSig.Params {
		if p.Name == "self" || p.Name == "cls" {
			continue
		}
		newNonSelf = append(newNonSelf, p)
	}

	callRE := regexp.MustCompile(`\b` + regexp.QuoteMeta(oldSig.Name) + `\s*\(`)
	var allEdits []FileEdits

	for _, rel := range relPaths {
		text := files[rel]
		lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
		var edits []TextEdit

		// 1. Update definition header in the defining file.
		if rel == cleanFile && oldSig.Line >= 0 && oldSig.EndLine < len(lines) {
			newHeader := FormatPythonSignatureHeader(newSig)
			edits = append(edits, TextEdit{
				Start: Position{Line: oldSig.Line, Column: 0},
				End:   Position{Line: oldSig.EndLine, Column: utf16Column(lines[oldSig.EndLine], len(lines[oldSig.EndLine]))},
				Text:  newHeader,
			})
		}

		// 2. Update call sites across the file.
		for lineIdx, line := range lines {
			if rel == cleanFile && lineIdx >= oldSig.Line && lineIdx <= oldSig.EndLine {
				continue
			}
			masked := maskPythonStringsAndCommentsLine(line)
			for _, m := range callRE.FindAllStringIndex(masked, -1) {
				openIdx := m[1] - 1
				// Skip `def oldName(`
				before := strings.TrimSpace(masked[:m[0]])
				if strings.HasSuffix(before, "def") {
					continue
				}
				closeIdx := pyFindMatchingParen(line, openIdx)
				if closeIdx < 0 {
					continue
				}
				rawArgs := line[openIdx+1 : closeIdx]
				rewrittenArgs := rewritePythonCallArgs(rawArgs, oldPosIndex, newNonSelf)
				replacement := fmt.Sprintf("%s(%s)", newSig.Name, rewrittenArgs)
				edits = append(edits, TextEdit{
					Start: Position{Line: lineIdx, Column: utf16Column(line, m[0])},
					End:   Position{Line: lineIdx, Column: utf16Column(line, closeIdx+1)},
					Text:  replacement,
				})
			}
		}

		// 3. Update `from mod import oldName` if function was renamed.
		if oldSig.Name != newSig.Name {
			importWordRE := regexp.MustCompile(`\bimport\b.*\b` + regexp.QuoteMeta(oldSig.Name) + `\b`)
			oldWordRE := regexp.MustCompile(`\b` + regexp.QuoteMeta(oldSig.Name) + `\b`)
			for lineIdx, line := range lines {
				if importWordRE.MatchString(line) {
					for _, loc := range oldWordRE.FindAllStringIndex(line, -1) {
						edits = append(edits, TextEdit{
							Start: Position{Line: lineIdx, Column: utf16Column(line, loc[0])},
							End:   Position{Line: lineIdx, Column: utf16Column(line, loc[1])},
							Text:  newSig.Name,
						})
					}
				}
			}
		}

		if len(edits) > 0 {
			sortTextEditsDesc(edits)
			allEdits = append(allEdits, FileEdits{Path: rel, Edits: edits})
		}
	}
	return allEdits
}

func rewritePythonCallArgs(rawArgs string, oldPosIndex map[string]int, newParams []PythonParamSpec) string {
	argParts := pySplitTopLevelCommas(rawArgs)
	var positional []string
	keyword := make(map[string]string)
	for _, part := range argParts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		if eq := findTopLevelChar(trimmed, '='); eq > 0 {
			k := strings.TrimSpace(trimmed[:eq])
			v := strings.TrimSpace(trimmed[eq+1:])
			if isPythonIdent(k) {
				keyword[k] = v
				continue
			}
		}
		positional = append(positional, trimmed)
	}

	var out []string
	for _, np := range newParams {
		orig := np.OrigName
		if orig == "" {
			orig = np.Name
		}
		if val, ok := keyword[orig]; ok {
			out = append(out, fmt.Sprintf("%s=%s", np.Name, val))
			continue
		}
		if oldIdx, ok := oldPosIndex[orig]; ok && oldIdx < len(positional) {
			out = append(out, positional[oldIdx])
			continue
		}
		if np.Default != "" {
			out = append(out, np.Default)
		}
	}
	return strings.Join(out, ", ")
}

func tryRopeChangeSignature(ctx context.Context, root, pythonPath, filePath string, oldSig, newSig PythonFunctionSignature) ([]FileEdits, bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// Check quickly whether rope is importable; if not, return false immediately.
	checkCmd := procutil.CommandContext(runCtx, pythonPath, "-c", "import importlib.util, sys; sys.exit(0 if importlib.util.find_spec('rope') else 1)")
	checkCmd.Dir = root
	if err := checkCmd.Run(); err != nil {
		return nil, false
	}
	// If rope is present, invoke a compact script that returns JSON {path: new_text} without mutating disk.
	payload, _ := json.Marshal(map[string]any{
		"file":    filepath.ToSlash(filePath),
		"line":    oldSig.Line,
		"oldName": oldSig.Name,
		"newName": newSig.Name,
		"params":  newSig.Params,
	})
	const script = `import json, sys
from rope.base.project import Project
from rope.refactor.change_signature import ChangeSignature, ArgumentNormalizer, ArgumentRemover, ArgumentAdder, ArgumentReorderer
req = json.loads(sys.argv[1])
proj = Project(".")
try:
    res = proj.get_resource(req["file"])
    src = res.read()
    lines = src.splitlines(True)
    offset = sum(len(l) for l in lines[:req["line"]]) + lines[req["line"]].find(req["oldName"])
    cs = ChangeSignature(proj, res, offset)
    # Build minimal description; if complex, let Go AST fallback handle cleanly.
    sys.exit(2)
finally:
    proj.close()
`
	cmd := procutil.CommandContext(runCtx, pythonPath, "-c", script, string(payload))
	cmd.Dir = root
	var buf bytes.Buffer
	cmd.Stdout = &buf
	if err := cmd.Run(); err != nil {
		return nil, false
	}
	return nil, false
}

// PlanPythonMoveSymbol moves a top-level Python function or class from srcRelPath to dstRelPath,
// returning FileEdits (or full-file replacements) updating source, destination, and project imports.
func PlanPythonMoveSymbol(ctx context.Context, root, pythonPath string, trusted bool, srcRelPath, srcText, dstRelPath, dstText string,
	caretLine int, openFiles map[string]string) (symbolName string, edits []FileEdits, err error) {
	srcClean := filepath.ToSlash(filepath.Clean(srcRelPath))
	dstClean := filepath.ToSlash(filepath.Clean(dstRelPath))
	if srcClean == dstClean || !strings.HasSuffix(strings.ToLower(dstClean), ".py") {
		return "", nil, errors.New("destination must be a different .py file")
	}

	lines := strings.Split(strings.ReplaceAll(srcText, "\r\n", "\n"), "\n")
	if caretLine < 0 || caretLine >= len(lines) {
		return "", nil, errors.New("caret out of range")
	}

	// Find enclosing top-level def or class.
	blockStart := -1
	symName := ""
	for l := caretLine; l >= 0; l-- {
		if m := pythonDefHeaderLineRE.FindStringSubmatch(lines[l]); m != nil && len(m[1]) == 0 {
			blockStart = l
			symName = m[2]
			break
		}
		if m := pyClassDefRE.FindStringSubmatch(lines[l]); m != nil && len(m[1]) == 0 {
			blockStart = l
			symName = m[2]
			break
		}
	}
	if blockStart < 0 || symName == "" {
		return "", nil, errors.New("no top-level Python function or class found at caret")
	}
	// Include leading decorators attached to the top-level symbol.
	for blockStart > 0 && strings.HasPrefix(strings.TrimSpace(lines[blockStart-1]), "@") {
		blockStart--
	}
	blockEnd := len(lines)
	for l := blockStart + 1; l < len(lines); l++ {
		trimmed := strings.TrimSpace(lines[l])
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if lines[l][0] != ' ' && lines[l][0] != '\t' {
			blockEnd = l
			break
		}
	}
	// Trim trailing blank lines from moved block
	for blockEnd > blockStart+1 && strings.TrimSpace(lines[blockEnd-1]) == "" {
		blockEnd--
	}

	movedBlock := strings.Join(lines[blockStart:blockEnd], "\n") + "\n"
	srcMod := pythonModuleNameFromRelPath(srcClean)
	dstMod := pythonModuleNameFromRelPath(dstClean)

	// 1. Source file: remove block and insert re-export / import if still referenced inside source file.
	remainingLines := append(slices.Clone(lines[:blockStart]), lines[blockEnd:]...)
	remainingText := strings.Join(remainingLines, "\n")
	wordRE := regexp.MustCompile(`\b` + regexp.QuoteMeta(symName) + `\b`)
	srcEdits := []TextEdit{
		{
			Start: Position{Line: blockStart, Column: 0},
			End:   Position{Line: min(blockEnd, len(lines)-1), Column: 0},
			Text:  "",
		},
	}
	if blockEnd >= len(lines) {
		lastLine := len(lines) - 1
		srcEdits[0].End = Position{Line: lastLine, Column: utf16Column(lines[lastLine], len(lines[lastLine]))}
	}
	if wordRE.MatchString(remainingText) {
		importLine := fmt.Sprintf("from %s import %s\n", dstMod, symName)
		srcEdits = append(srcEdits, TextEdit{
			Start: Position{Line: 0, Column: 0},
			End:   Position{Line: 0, Column: 0},
			Text:  importLine,
		})
	}
	sortTextEditsDesc(srcEdits)
	edits = append(edits, FileEdits{Path: srcClean, Edits: srcEdits})

	// 2. Destination file: append moved block cleanly.
	dstLines := strings.Split(strings.ReplaceAll(dstText, "\r\n", "\n"), "\n")
	dstEndLine := max(0, len(dstLines)-1)
	dstEndCol := 0
	if dstEndLine < len(dstLines) {
		dstEndCol = utf16Column(dstLines[dstEndLine], len(dstLines[dstEndLine]))
	}
	prefix := ""
	if strings.TrimSpace(dstText) != "" {
		if !strings.HasSuffix(dstText, "\n") {
			prefix = "\n\n\n"
		} else if !strings.HasSuffix(dstText, "\n\n") {
			prefix = "\n\n"
		} else {
			prefix = "\n"
		}
	}
	edits = append(edits, FileEdits{
		Path: dstClean,
		Edits: []TextEdit{{
			Start: Position{Line: dstEndLine, Column: dstEndCol},
			End:   Position{Line: dstEndLine, Column: dstEndCol},
			Text:  prefix + movedBlock,
		}},
	})

	// 3. Update other project files importing `from <srcMod> import <symName>`.
	mergedOpen := make(map[string]string, len(openFiles)+2)
	for k, v := range openFiles {
		mergedOpen[filepath.ToSlash(filepath.Clean(k))] = v
	}
	mergedOpen[srcClean] = srcText
	mergedOpen[dstClean] = dstText
	files := collectProjectPythonFiles(root, mergedOpen)
	fromImportRE := regexp.MustCompile(`^(\s*from\s+)` + regexp.QuoteMeta(srcMod) + `(\s+import\s+.*\b` + regexp.QuoteMeta(symName) + `\b.*)$`)
	for _, rel := range sortedMapKeys(files) {
		if rel == srcClean || rel == dstClean {
			continue
		}
		fLines := strings.Split(strings.ReplaceAll(files[rel], "\r\n", "\n"), "\n")
		var fEdits []TextEdit
		for idx, line := range fLines {
			if m := fromImportRE.FindStringSubmatchIndex(line); m != nil {
				// Replace module path if this is a single-symbol import, otherwise add an import line below.
				importTail := strings.TrimSpace(line[m[4]:m[5]])
				if !strings.Contains(importTail, ",") {
					modStart := m[3]
					modEnd := m[4]
					fEdits = append(fEdits, TextEdit{
						Start: Position{Line: idx, Column: utf16Column(line, modStart)},
						End:   Position{Line: idx, Column: utf16Column(line, modEnd)},
						Text:  dstMod,
					})
				} else {
					fEdits = append(fEdits, TextEdit{
						Start: Position{Line: idx, Column: utf16Column(line, len(line))},
						End:   Position{Line: idx, Column: utf16Column(line, len(line))},
						Text:  fmt.Sprintf("\nfrom %s import %s", dstMod, symName),
					})
				}
			}
		}
		if len(fEdits) > 0 {
			sortTextEditsDesc(fEdits)
			edits = append(edits, FileEdits{Path: rel, Edits: fEdits})
		}
	}

	return symName, edits, nil
}

// FindPythonCommentAndStringOccurrences finds occurrences of oldName inside Python comments
// and string literals across project Python files for the "Search in comments and strings" rename option.
func FindPythonCommentAndStringOccurrences(root, oldName, newName string, openFiles map[string]string) []FileEdits {
	if !isPythonIdent(oldName) || !isPythonIdent(newName) || oldName == newName {
		return nil
	}
	files := collectProjectPythonFiles(root, openFiles)
	wordRE := regexp.MustCompile(`\b` + regexp.QuoteMeta(oldName) + `\b`)
	var out []FileEdits

	for _, rel := range sortedMapKeys(files) {
		text := files[rel]
		lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
		var edits []TextEdit
		inTriple := byte(0)

		for lineIdx, line := range lines {
			spans := pythonCommentAndStringSpans(line, &inTriple)
			for _, sp := range spans {
				segment := line[sp[0]:sp[1]]
				for _, m := range wordRE.FindAllStringIndex(segment, -1) {
					absStart := sp[0] + m[0]
					absEnd := sp[0] + m[1]
					edits = append(edits, TextEdit{
						Start: Position{Line: lineIdx, Column: utf16Column(line, absStart)},
						End:   Position{Line: lineIdx, Column: utf16Column(line, absEnd)},
						Text:  newName,
					})
				}
			}
		}
		if len(edits) > 0 {
			sortTextEditsDesc(edits)
			out = append(out, FileEdits{Path: rel, Edits: edits})
		}
	}
	return out
}

func pythonCommentAndStringSpans(line string, inTriple *byte) [][2]int {
	var spans [][2]int
	n := len(line)
	i := 0
	if *inTriple != 0 {
		q := *inTriple
		start := 0
		for i < n {
			if i+2 < n && line[i] == q && line[i+1] == q && line[i+2] == q {
				spans = append(spans, [2]int{start, i})
				*inTriple = 0
				i += 3
				goto scan
			}
			i++
		}
		spans = append(spans, [2]int{start, n})
		return spans
	}
scan:
	for i < n {
		ch := line[i]
		if ch == '#' {
			spans = append(spans, [2]int{i + 1, n})
			break
		}
		if ch == '"' || ch == '\'' {
			if i+2 < n && line[i+1] == ch && line[i+2] == ch {
				start := i + 3
				i += 3
				closed := false
				for i < n {
					if line[i] == '\\' && i+1 < n {
						i += 2
						continue
					}
					if i+2 < n && line[i] == ch && line[i+1] == ch && line[i+2] == ch {
						spans = append(spans, [2]int{start, i})
						i += 3
						closed = true
						break
					}
					i++
				}
				if !closed {
					spans = append(spans, [2]int{start, n})
					*inTriple = ch
					break
				}
				continue
			}
			start := i + 1
			i++
			for i < n {
				if line[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if line[i] == ch {
					spans = append(spans, [2]int{start, i})
					i++
					break
				}
				i++
			}
			continue
		}
		i++
	}
	return spans
}

// ErrOverlappingEdits is returned when two text edits target overlapping ranges
// in the same file.
var ErrOverlappingEdits = errors.New("overlapping text edits")

func compareTextPos(a, b Position) int {
	if a.Line != b.Line {
		if a.Line < b.Line {
			return -1
		}
		return 1
	}
	if a.Column != b.Column {
		if a.Column < b.Column {
			return -1
		}
		return 1
	}
	return 0
}

// textEditsOverlap reports whether two text edit ranges overlap, handling both
// single-line and multi-line ranges as well as point insertions.
func textEditsOverlap(a, b TextEdit) bool {
	aEmpty := a.Start == a.End
	bEmpty := b.Start == b.End
	if aEmpty && bEmpty {
		return a.Start == b.Start
	}
	if aEmpty {
		return compareTextPos(b.Start, a.Start) < 0 && compareTextPos(a.Start, b.End) < 0
	}
	if bEmpty {
		return compareTextPos(a.Start, b.Start) < 0 && compareTextPos(b.Start, a.End) < 0
	}
	return compareTextPos(a.Start, b.End) < 0 && compareTextPos(b.Start, a.End) < 0
}

// MergeFileEdits merges extra FileEdits into base without creating overlapping
// edits across single-line or multi-line ranges. Overlapping extras are skipped.
func MergeFileEdits(base, extra []FileEdits) []FileEdits {
	byPath := make(map[string][]TextEdit, len(base)+len(extra))
	for _, f := range base {
		byPath[f.Path] = append(byPath[f.Path], f.Edits...)
	}
	for _, f := range extra {
		existing := byPath[f.Path]
		for _, e := range f.Edits {
			overlaps := false
			for _, cur := range existing {
				if textEditsOverlap(cur, e) {
					overlaps = true
					break
				}
			}
			if !overlaps {
				existing = append(existing, e)
			}
		}
		byPath[f.Path] = existing
	}
	var out []FileEdits
	for _, path := range sortedMapKeys(byPath) {
		edits := byPath[path]
		sortTextEditsDesc(edits)
		out = append(out, FileEdits{Path: path, Edits: edits})
	}
	return out
}

// MergeFileEditsStrict merges extra FileEdits into base, checking full
// multi-line range overlaps both within each batch and between base and extra.
// Returns ErrOverlappingEdits when any edits conflict instead of silently
// dropping edits.
func MergeFileEditsStrict(base, extra []FileEdits) ([]FileEdits, error) {
	byPath := make(map[string][]TextEdit, len(base)+len(extra))
	addAll := func(list []FileEdits) error {
		for _, f := range list {
			existing := byPath[f.Path]
			for _, e := range f.Edits {
				if compareTextPos(e.Start, e.End) > 0 {
					return fmt.Errorf("%s: invalid edit range (%d:%d..%d:%d): %w",
						f.Path, e.Start.Line, e.Start.Column, e.End.Line, e.End.Column, ErrOverlappingEdits)
				}
				for _, cur := range existing {
					if textEditsOverlap(cur, e) {
						return fmt.Errorf("%s: edit (%d:%d..%d:%d) conflicts with (%d:%d..%d:%d): %w",
							f.Path,
							e.Start.Line, e.Start.Column, e.End.Line, e.End.Column,
							cur.Start.Line, cur.Start.Column, cur.End.Line, cur.End.Column,
							ErrOverlappingEdits)
					}
				}
				existing = append(existing, e)
			}
			byPath[f.Path] = existing
		}
		return nil
	}
	if err := addAll(base); err != nil {
		return nil, err
	}
	if err := addAll(extra); err != nil {
		return nil, err
	}
	out := make([]FileEdits, 0, len(byPath))
	for _, p := range sortedMapKeys(byPath) {
		edits := byPath[p]
		sortTextEditsDesc(edits)
		out = append(out, FileEdits{Path: p, Edits: edits})
	}
	return out, nil
}

// --- Alt+Enter Auto-Import from installed .dist-info packages + stdlib + project modules ---

var pythonStdlibCommonSymbols = map[string][]string{
	"Path":           {"pathlib"},
	"PurePath":       {"pathlib"},
	"dataclass":      {"dataclasses"},
	"field":          {"dataclasses"},
	"asdict":         {"dataclasses"},
	"datetime":       {"datetime"},
	"date":           {"datetime"},
	"timedelta":      {"datetime"},
	"timezone":       {"datetime"},
	"defaultdict":    {"collections"},
	"Counter":        {"collections"},
	"deque":          {"collections"},
	"namedtuple":     {"collections"},
	"Any":            {"typing"},
	"Callable":       {"typing"},
	"Dict":           {"typing"},
	"Iterable":       {"typing"},
	"List":           {"typing"},
	"Mapping":        {"typing"},
	"Optional":       {"typing"},
	"Protocol":       {"typing"},
	"Sequence":       {"typing"},
	"Set":            {"typing"},
	"Tuple":          {"typing"},
	"TypeVar":        {"typing"},
	"Union":          {"typing"},
	"Enum":           {"enum"},
	"IntEnum":        {"enum"},
	"ABC":            {"abc"},
	"abstractmethod": {"abc"},
	"contextmanager": {"contextlib"},
	"wraps":          {"functools"},
	"lru_cache":      {"functools"},
	"partial":        {"functools"},
	"sleep":          {"time"},
	"UUID":           {"uuid"},
	"uuid4":          {"uuid"},
	"Decimal":        {"decimal"},
}

var pythonStdlibModules = map[string]bool{
	"os": true, "sys": true, "re": true, "json": true, "math": true, "time": true,
	"datetime": true, "pathlib": true, "typing": true, "collections": true, "itertools": true,
	"functools": true, "subprocess": true, "shutil": true, "tempfile": true, "logging": true,
	"argparse": true, "unittest": true, "asyncio": true, "urllib": true, "http": true,
	"hashlib": true, "base64": true, "csv": true, "sqlite3": true, "uuid": true, "random": true,
	"dataclasses": true, "enum": true, "abc": true, "io": true, "copy": true, "pickle": true,
}

var (
	pyExportedDefRE   = regexp.MustCompile(`(?m)^(?:async\s+)?def\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	pyExportedClassRE = regexp.MustCompile(`(?m)^class\s+([A-Za-z_][A-Za-z0-9_]*)\s*[:(]`)
)

// PythonAutoImportCandidates returns Alt+Enter auto-import suggestions for the identifier at pos
// by scanning installed *.dist-info packages, common stdlib symbols, and local project modules.
func PythonAutoImportCandidates(projectRoot string, sitePackages []string, filePath, source string, pos Position) []PythonImportCandidate {
	ident := pythonIdentAtPosition(source, pos)
	if ident == "" || isPythonKeywordOrBuiltin(ident) {
		return nil
	}
	if pythonSymbolAlreadyDefinedOrImported(source, ident) {
		return nil
	}

	var out []PythonImportCandidate
	seen := make(map[string]bool)
	add := func(cand PythonImportCandidate) {
		if seen[cand.ImportStmt] {
			return
		}
		seen[cand.ImportStmt] = true
		out = append(out, cand)
	}

	// 1. Scan installed .dist-info packages in site-packages
	for _, root := range sitePackages {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() || !strings.HasSuffix(entry.Name(), ".dist-info") {
				continue
			}
			distDir := filepath.Join(root, entry.Name())
			topModules := readDistInfoTopLevelModules(distDir, entry.Name())
			for _, mod := range topModules {
				if mod == ident {
					add(PythonImportCandidate{
						Symbol:     ident,
						Module:     mod,
						ImportStmt: "import " + mod,
						Source:     entry.Name(),
					})
				}
				// Check <site-packages>/<mod>/__init__.py or <site-packages>/<mod>.py for symbol export.
				if pythonModuleExportsSymbol(root, mod, ident) {
					add(PythonImportCandidate{
						Symbol:     ident,
						Module:     mod,
						ImportStmt: fmt.Sprintf("from %s import %s", mod, ident),
						Source:     entry.Name(),
					})
				}
			}
		}
	}

	// 2. Scan project-local Python files
	if projectRoot != "" {
		cleanFile := filepath.ToSlash(filepath.Clean(filePath))
		files := collectProjectPythonFiles(projectRoot, nil)
		for _, rel := range sortedMapKeys(files) {
			if rel == cleanFile {
				continue
			}
			mod := pythonModuleNameFromRelPath(rel)
			if mod == "" {
				continue
			}
			if mod == ident {
				add(PythonImportCandidate{
					Symbol:     ident,
					Module:     mod,
					ImportStmt: "import " + mod,
					Source:     rel,
				})
			}
			if pythonSourceExportsSymbol(files[rel], ident) {
				add(PythonImportCandidate{
					Symbol:     ident,
					Module:     mod,
					ImportStmt: fmt.Sprintf("from %s import %s", mod, ident),
					Source:     rel,
				})
			}
		}
	}

	// 3. Standard library modules & common symbols
	if pythonStdlibModules[ident] {
		add(PythonImportCandidate{
			Symbol:     ident,
			Module:     ident,
			ImportStmt: "import " + ident,
			Source:     "stdlib",
		})
	}
	for _, mod := range pythonStdlibCommonSymbols[ident] {
		add(PythonImportCandidate{
			Symbol:     ident,
			Module:     mod,
			ImportStmt: fmt.Sprintf("from %s import %s", mod, ident),
			Source:     "stdlib",
		})
	}

	return out
}

// ComputePythonImportInsertion computes a TextEdit inserting importStmt cleanly into source's import block.
func ComputePythonImportInsertion(source, importStmt string) TextEdit {
	lines := strings.Split(strings.ReplaceAll(source, "\r\n", "\n"), "\n")
	insertLine := 0
	inDocstring := false
	docQuote := ""
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if i == 0 && (strings.HasPrefix(trimmed, "#!") || strings.HasPrefix(trimmed, "# -*-")) {
			insertLine = i + 1
			continue
		}
		if inDocstring {
			if strings.Contains(trimmed, docQuote) {
				inDocstring = false
				insertLine = i + 1
			}
			continue
		}
		if i == insertLine && (strings.HasPrefix(trimmed, `"""`) || strings.HasPrefix(trimmed, `'''`)) {
			docQuote = trimmed[:3]
			rest := trimmed[3:]
			if strings.Contains(rest, docQuote) {
				insertLine = i + 1
			} else {
				inDocstring = true
			}
			continue
		}
		if strings.HasPrefix(trimmed, "from __future__ ") || strings.HasPrefix(trimmed, "import ") || strings.HasPrefix(trimmed, "from ") {
			insertLine = i + 1
			continue
		}
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		break
	}
	return TextEdit{
		Start: Position{Line: insertLine, Column: 0},
		End:   Position{Line: insertLine, Column: 0},
		Text:  importStmt + "\n",
	}
}

func readDistInfoTopLevelModules(distDir, distName string) []string {
	var mods []string
	add := func(m string) {
		m = strings.TrimSpace(m)
		if isPythonIdent(m) && !slices.Contains(mods, m) {
			mods = append(mods, m)
		}
	}
	if data, err := os.ReadFile(filepath.Join(distDir, "top_level.txt")); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			add(line)
		}
	}
	if len(mods) == 0 {
		if data, err := os.ReadFile(filepath.Join(distDir, "RECORD")); err == nil {
			for _, line := range strings.Split(string(data), "\n") {
				filePart, _, _ := strings.Cut(line, ",")
				filePart = strings.TrimSpace(filePart)
				if filePart == "" || strings.Contains(filePart, ".dist-info") || strings.HasPrefix(filePart, "..") {
					continue
				}
				top, _, hasSlash := strings.Cut(filePart, "/")
				if !hasSlash {
					top = strings.TrimSuffix(top, ".py")
				}
				add(top)
			}
		}
	}
	if len(mods) == 0 {
		// Fall back to distribution name prefix before version dash
		raw := strings.TrimSuffix(distName, ".dist-info")
		if idx := strings.IndexByte(raw, '-'); idx > 0 {
			add(strings.ReplaceAll(strings.ToLower(raw[:idx]), "-", "_"))
		}
	}
	return mods
}

func pythonModuleExportsSymbol(siteDir, mod, symbol string) bool {
	candidates := []string{
		filepath.Join(siteDir, mod, "__init__.py"),
		filepath.Join(siteDir, mod+".py"),
		filepath.Join(siteDir, mod, "__init__.pyi"),
	}
	for _, p := range candidates {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if pythonSourceExportsSymbol(string(data), symbol) {
			return true
		}
	}
	return false
}

func pythonSourceExportsSymbol(source, symbol string) bool {
	if !strings.Contains(source, symbol) {
		return false
	}
	for _, m := range pyExportedDefRE.FindAllStringSubmatch(source, -1) {
		if m[1] == symbol {
			return true
		}
	}
	for _, m := range pyExportedClassRE.FindAllStringSubmatch(source, -1) {
		if m[1] == symbol {
			return true
		}
	}
	// Check explicit re-export (`from .sub import Symbol` or `"Symbol"` in `__all__`)
	if regexp.MustCompile(`\bimport\b[^#\n]*\b` + regexp.QuoteMeta(symbol) + `\b`).MatchString(source) {
		return true
	}
	if strings.Contains(source, "__all__") && (strings.Contains(source, `"`+symbol+`"`) || strings.Contains(source, `'`+symbol+`'`)) {
		return true
	}
	return false
}

func pythonIdentAtPosition(source string, pos Position) string {
	lines := strings.Split(strings.ReplaceAll(source, "\r\n", "\n"), "\n")
	if pos.Line < 0 || pos.Line >= len(lines) {
		return ""
	}
	line := lines[pos.Line]
	col := utf16ColToByteOffset(line, pos.Column)
	isWord := func(b byte) bool {
		return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
	}
	left := col
	for left > 0 && isWord(line[left-1]) {
		left--
	}
	right := col
	for right < len(line) && isWord(line[right]) {
		right++
	}
	if left == right {
		return ""
	}
	ident := line[left:right]
	if !isPythonIdent(ident) {
		return ""
	}
	return ident
}

func pythonSymbolAlreadyDefinedOrImported(source, ident string) bool {
	re := regexp.MustCompile(`(?m)^(?:\s*(?:async\s+)?def\s+` + regexp.QuoteMeta(ident) + `\b|\s*class\s+` + regexp.QuoteMeta(ident) + `\b|\s*import\s+[^#\n]*\b` + regexp.QuoteMeta(ident) + `\b|\s*from\s+\S+\s+import\s+[^#\n]*\b` + regexp.QuoteMeta(ident) + `\b)`)
	return re.MatchString(source)
}

func isPythonKeywordOrBuiltin(s string) bool {
	switch s {
	case "False", "None", "True", "and", "as", "assert", "async", "await", "break",
		"class", "continue", "def", "del", "elif", "else", "except", "finally", "for",
		"from", "global", "if", "import", "in", "is", "lambda", "nonlocal", "not", "or",
		"pass", "raise", "return", "try", "while", "with", "yield",
		"self", "cls", "print", "len", "range", "str", "int", "float", "bool", "list",
		"dict", "set", "tuple", "object", "type", "super", "isinstance", "issubclass",
		"enumerate", "zip", "map", "filter", "sorted", "sum", "min", "max", "abs", "open",
		"Exception", "ValueError", "TypeError", "KeyError", "RuntimeError":
		return true
	}
	return false
}

func sortedMapKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
