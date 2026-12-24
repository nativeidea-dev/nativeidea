package workspace

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// PytestFixture describes a pytest fixture definition discovered in conftest.py or a test file.
type PytestFixture struct {
	Name    string
	Scope   string // function, class, module, package, session
	Path    string // project-relative path (empty for built-in fixtures)
	Line    int    // 0-based line of `def <name>`
	Column  int    // 0-based UTF-16 column of `<name>`
	Builtin bool
	Doc     string
}

var builtinPytestFixtures = []PytestFixture{
	{Name: "tmp_path", Scope: "function", Builtin: true, Doc: "Temporary directory path (pathlib.Path) unique to the test invocation."},
	{Name: "tmp_path_factory", Scope: "session", Builtin: true, Doc: "Session-scoped factory to create temporary directories."},
	{Name: "monkeypatch", Scope: "function", Builtin: true, Doc: "Safely patch attributes, dicts, environment variables, and sys.path."},
	{Name: "capsys", Scope: "function", Builtin: true, Doc: "Capture sys.stdout and sys.stderr output."},
	{Name: "capfd", Scope: "function", Builtin: true, Doc: "Capture file descriptor 1 and 2 output."},
	{Name: "caplog", Scope: "function", Builtin: true, Doc: "Access and control log capturing."},
	{Name: "request", Scope: "function", Builtin: true, Doc: "Provides information on the requesting test function."},
	{Name: "pytestconfig", Scope: "session", Builtin: true, Doc: "Session-scoped access to the pytest Config object."},
	{Name: "recwarn", Scope: "function", Builtin: true, Doc: "Record warnings emitted by test functions."},
}

var (
	pytestFixtureDecoRE   = regexp.MustCompile(`^\s*@(?:pytest\.)?fixture\b(.*)$`)
	pytestFixtureScopeRE  = regexp.MustCompile(`scope\s*=\s*["']([a-z]+)["']`)
	pytestFixtureNameRE   = regexp.MustCompile(`name\s*=\s*["']([A-Za-z_][A-Za-z0-9_]*)["']`)
	pythonDefHeaderLineRE = regexp.MustCompile(`^(\s*)(?:async\s+)?def\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
)

// ParsePytestFixturesInSource extracts all @pytest.fixture definitions from a Python source string.
func ParsePytestFixturesInSource(relPath, source string) []PytestFixture {
	lines := strings.Split(strings.ReplaceAll(source, "\r\n", "\n"), "\n")
	var out []PytestFixture
	for i := 0; i < len(lines); i++ {
		m := pytestFixtureDecoRE.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		decoArgs := m[1]
		scope := "function"
		if sm := pytestFixtureScopeRE.FindStringSubmatch(decoArgs); len(sm) > 1 {
			scope = sm[1]
		}
		explicitName := ""
		if nm := pytestFixtureNameRE.FindStringSubmatch(decoArgs); len(nm) > 1 {
			explicitName = nm[1]
		}
		// Advance past any additional decorators or blank lines to find `def`.
		for j := i + 1; j < len(lines) && j <= i+8; j++ {
			trimmed := strings.TrimSpace(lines[j])
			if trimmed == "" || strings.HasPrefix(trimmed, "@") || strings.HasPrefix(trimmed, "#") {
				continue
			}
			if dm := pythonDefHeaderLineRE.FindStringSubmatchIndex(lines[j]); dm != nil {
				funcName := lines[j][dm[4]:dm[5]]
				fixtureName := funcName
				if explicitName != "" {
					fixtureName = explicitName
				}
				doc := ""
				if j+1 < len(lines) {
					nextTrim := strings.TrimSpace(lines[j+1])
					if strings.HasPrefix(nextTrim, `"""`) || strings.HasPrefix(nextTrim, `'''`) {
						doc = strings.Trim(nextTrim, `"' `)
					}
				}
				out = append(out, PytestFixture{
					Name:   fixtureName,
					Scope:  scope,
					Path:   filepath.ToSlash(relPath),
					Line:   j,
					Column: utf16Column(lines[j], dm[4]),
					Doc:    doc,
				})
				i = j
			}
			break
		}
	}
	return out
}

func readProjectFileOrOpen(root, relPath string, openFiles map[string]string) (string, bool) {
	slash := filepath.ToSlash(filepath.Clean(relPath))
	if openFiles != nil {
		if text, ok := openFiles[slash]; ok {
			return text, true
		}
		if text, ok := openFiles[filepath.FromSlash(slash)]; ok {
			return text, true
		}
	}
	if root == "" {
		return "", false
	}
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(slash)))
	if err != nil {
		return "", false
	}
	return string(data), true
}

// IndexPytestFixtures collects fixtures visible to filePath: same file first, then conftest.py
// walking upward to project root, then built-in pytest fixtures.
func IndexPytestFixtures(root, filePath, source string, openFiles map[string]string) []PytestFixture {
	var out []PytestFixture
	seen := make(map[string]bool)
	add := func(items []PytestFixture) {
		for _, item := range items {
			if !seen[item.Name] {
				seen[item.Name] = true
				out = append(out, item)
			}
		}
	}

	slashFile := filepath.ToSlash(filepath.Clean(filePath))
	if source != "" {
		add(ParsePytestFixturesInSource(slashFile, source))
	}

	// Walk conftest.py from file's directory up to project root.
	dir := filepath.Dir(filepath.FromSlash(slashFile))
	for {
		conftestRel := filepath.ToSlash(filepath.Clean(filepath.Join(dir, "conftest.py")))
		if conftestRel != slashFile {
			if text, ok := readProjectFileOrOpen(root, conftestRel, openFiles); ok {
				add(ParsePytestFixturesInSource(conftestRel, text))
			}
		}
		if dir == "." || dir == "" || dir == string(filepath.Separator) {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}

	add(builtinPytestFixtures)
	return out
}

type pythonParamSpan struct {
	name     string
	line     int
	startCol int // 0-based UTF-16 column
	endCol   int
}

type pythonFunctionParams struct {
	funcName   string
	isTest     bool
	isFixture  bool
	defLine    int
	bodyIndent int
	endLine    int // exclusive
	params     []pythonParamSpan
}

// parsePythonFunctionsAndParams scans a Python file for top-level and method functions and their parameters.
func parsePythonFunctionsAndParams(source string) []pythonFunctionParams {
	lines := strings.Split(strings.ReplaceAll(source, "\r\n", "\n"), "\n")
	var out []pythonFunctionParams
	for i := 0; i < len(lines); i++ {
		m := pythonDefHeaderLineRE.FindStringSubmatchIndex(lines[i])
		if m == nil {
			continue
		}
		indent := len(lines[i][m[2]:m[3]])
		funcName := lines[i][m[4]:m[5]]
		isFixture := false
		for back := i - 1; back >= 0 && back >= i-5; back-- {
			t := strings.TrimSpace(lines[back])
			if t == "" || strings.HasPrefix(t, "#") {
				continue
			}
			if !strings.HasPrefix(t, "@") {
				break
			}
			if pytestFixtureDecoRE.MatchString(lines[back]) {
				isFixture = true
				break
			}
		}
		isTest := strings.HasPrefix(funcName, "test_") || funcName == "test"

		// Collect parameter list across potentially multiple lines until matching ')'.
		openIdx := strings.IndexByte(lines[i][m[5]:], '(')
		if openIdx < 0 {
			continue
		}
		openIdx += m[5]
		depth := 0
		var params []pythonParamSpan
		inParamName := true
		curStartLine := i
		curStartByte := -1
		curBuf := strings.Builder{}
		endHeaderLine := i

		flushParam := func() {
			name := strings.TrimSpace(curBuf.String())
			name = strings.TrimLeft(name, "*")
			if name != "" && name != "self" && name != "cls" && isPythonIdent(name) && curStartByte >= 0 {
				lineText := lines[curStartLine]
				col := utf16Column(lineText, curStartByte)
				params = append(params, pythonParamSpan{
					name:     name,
					line:     curStartLine,
					startCol: col,
					endCol:   col + len(name),
				})
			}
			curBuf.Reset()
			curStartByte = -1
		}

		done := false
		for l := i; l < len(lines) && !done; l++ {
			endHeaderLine = l
			startC := 0
			if l == i {
				startC = openIdx
			}
			lineText := lines[l]
			for c := startC; c < len(lineText); c++ {
				ch := lineText[c]
				if ch == '#' {
					break
				}
				if ch == '(' || ch == '[' || ch == '{' {
					depth++
					if depth == 1 && ch == '(' {
						inParamName = true
					}
					continue
				}
				if ch == ')' || ch == ']' || ch == '}' {
					depth--
					if depth == 0 {
						flushParam()
						done = true
						break
					}
					continue
				}
				if depth != 1 {
					continue
				}
				if ch == ',' {
					flushParam()
					inParamName = true
					continue
				}
				if ch == ':' || ch == '=' {
					inParamName = false
					continue
				}
				if inParamName {
					if ch == ' ' || ch == '\t' || ch == '*' {
						continue
					}
					if curStartByte < 0 {
						curStartLine = l
						curStartByte = c
					}
					curBuf.WriteByte(ch)
				}
			}
		}

		// Determine body end line based on indentation.
		endLine := len(lines)
		for l := endHeaderLine + 1; l < len(lines); l++ {
			trimmed := strings.TrimSpace(lines[l])
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			lineIndent := len(lines[l]) - len(strings.TrimLeft(lines[l], " \t"))
			if lineIndent <= indent {
				endLine = l
				break
			}
		}

		out = append(out, pythonFunctionParams{
			funcName:   funcName,
			isTest:     isTest,
			isFixture:  isFixture,
			defLine:    i,
			bodyIndent: indent,
			endLine:    endLine,
			params:     params,
		})
	}
	return out
}

func isPythonIdent(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if i == 0 {
			if !(r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')) {
				return false
			}
		} else if !(r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')) {
			return false
		}
	}
	return true
}

// ResolvePytestFixtureDefinition resolves Go-to-Definition for a pytest fixture referenced as a
// parameter of a test function or another fixture.
func ResolvePytestFixtureDefinition(root, filePath, source string, pos Position, openFiles map[string]string) (SourceLocation, bool) {
	funcs := parsePythonFunctionsAndParams(source)
	var targetName string
	for _, fn := range funcs {
		if !fn.isTest && !fn.isFixture {
			continue
		}
		for _, p := range fn.params {
			if p.line == pos.Line && pos.Column >= p.startCol && pos.Column <= p.endCol {
				targetName = p.name
				break
			}
		}
		if targetName != "" {
			break
		}
	}
	if targetName == "" {
		return SourceLocation{}, false
	}
	for _, fx := range IndexPytestFixtures(root, filePath, source, openFiles) {
		if fx.Name == targetName && !fx.Builtin && fx.Path != "" {
			return SourceLocation{
				Path:  fx.Path,
				Start: Position{Line: fx.Line, Column: fx.Column},
				End:   Position{Line: fx.Line, Column: fx.Column + len(fx.Name)},
			}, true
		}
	}
	return SourceLocation{}, false
}

// CompletePytestFixtures returns pytest fixtures when pos is inside a test function or fixture parameter list.
func CompletePytestFixtures(root, filePath, source string, pos Position, openFiles map[string]string) []PytestFixture {
	lines := strings.Split(strings.ReplaceAll(source, "\r\n", "\n"), "\n")
	if pos.Line < 0 || pos.Line >= len(lines) {
		return nil
	}
	line := lines[pos.Line]
	byteCol := utf16ColToByteOffset(line, pos.Column)
	prefix := line[:byteCol]

	// Check if pos is inside `def test_*(...)` or `@pytest.fixture\ndef ...(...)` parameter list.
	inParamList := false
	if m := pythonDefHeaderLineRE.FindStringSubmatchIndex(line); m != nil {
		funcName := line[m[4]:m[5]]
		openIdx := strings.IndexByte(line[m[5]:], '(')
		closeIdx := strings.LastIndexByte(line, ')')
		if openIdx >= 0 {
			openIdx += m[5]
			isFixture := pos.Line > 0 && pytestFixtureDecoRE.MatchString(lines[pos.Line-1])
			if (strings.HasPrefix(funcName, "test_") || funcName == "test" || isFixture) &&
				byteCol > openIdx && (closeIdx < 0 || byteCol <= closeIdx) {
				inParamList = true
			}
		}
	}
	if !inParamList {
		return nil
	}

	// Extract partial identifier being typed.
	wordStart := len(prefix)
	for wordStart > 0 {
		ch := prefix[wordStart-1]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' {
			wordStart--
		} else {
			break
		}
	}
	query := strings.ToLower(prefix[wordStart:])

	all := IndexPytestFixtures(root, filePath, source, openFiles)
	var matched []PytestFixture
	for _, fx := range all {
		if query == "" || strings.Contains(strings.ToLower(fx.Name), query) {
			matched = append(matched, fx)
		}
	}
	return matched
}

// fixtureAtPosition returns the fixture name if pos is on a fixture definition or fixture parameter usage.
func fixtureAtPosition(root, filePath, source string, pos Position, openFiles map[string]string) (string, bool) {
	// 1. Check if caret is on a fixture definition itself
	for _, fx := range ParsePytestFixturesInSource(filePath, source) {
		if fx.Line == pos.Line && pos.Column >= fx.Column && pos.Column <= fx.Column+len(fx.Name) {
			return fx.Name, true
		}
	}
	// 2. Check if caret is on a test/fixture parameter that resolves to a known fixture
	funcs := parsePythonFunctionsAndParams(source)
	for _, fn := range funcs {
		if !fn.isTest && !fn.isFixture {
			continue
		}
		for _, p := range fn.params {
			if p.line == pos.Line && pos.Column >= p.startCol && pos.Column <= p.endCol {
				for _, fx := range IndexPytestFixtures(root, filePath, source, openFiles) {
					if fx.Name == p.name && !fx.Builtin {
						return p.name, true
					}
				}
			}
		}
	}
	return "", false
}

func collectProjectPythonFiles(root string, openFiles map[string]string) map[string]string {
	files := make(map[string]string)
	if root != "" {
		_ = filepath.WalkDir(root, func(fullPath string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if fullPath != root && skipFrameworkWalkDir(d.Name()) {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(strings.ToLower(d.Name()), ".py") {
				return nil
			}
			rel, rErr := filepath.Rel(root, fullPath)
			if rErr != nil {
				return nil
			}
			slash := filepath.ToSlash(rel)
			if openFiles != nil {
				if text, ok := openFiles[slash]; ok {
					files[slash] = text
					return nil
				}
			}
			if data, rErr := os.ReadFile(fullPath); rErr == nil {
				files[slash] = string(data)
			}
			return nil
		})
	}
	for k, v := range openFiles {
		slash := filepath.ToSlash(filepath.Clean(k))
		if strings.HasSuffix(strings.ToLower(slash), ".py") {
			files[slash] = v
		}
	}
	return files
}

// FindPytestFixtureUsages finds the fixture definition and every test/fixture parameter using it across the project.
func FindPytestFixtureUsages(root, filePath, source string, pos Position, openFiles map[string]string) ([]SourceLocation, string, bool) {
	name, ok := fixtureAtPosition(root, filePath, source, pos, openFiles)
	if !ok {
		return nil, "", false
	}
	mergedOpen := make(map[string]string, len(openFiles)+1)
	for k, v := range openFiles {
		mergedOpen[filepath.ToSlash(filepath.Clean(k))] = v
	}
	mergedOpen[filepath.ToSlash(filepath.Clean(filePath))] = source

	files := collectProjectPythonFiles(root, mergedOpen)
	relPaths := make([]string, 0, len(files))
	for p := range files {
		relPaths = append(relPaths, p)
	}
	sort.Strings(relPaths)

	var locs []SourceLocation
	for _, rel := range relPaths {
		text := files[rel]
		for _, fx := range ParsePytestFixturesInSource(rel, text) {
			if fx.Name == name {
				locs = append(locs, SourceLocation{
					Path:  rel,
					Start: Position{Line: fx.Line, Column: fx.Column},
					End:   Position{Line: fx.Line, Column: fx.Column + len(name)},
				})
			}
		}
		for _, fn := range parsePythonFunctionsAndParams(text) {
			if !fn.isTest && !fn.isFixture {
				continue
			}
			for _, p := range fn.params {
				if p.name == name {
					locs = append(locs, SourceLocation{
						Path:  rel,
						Start: Position{Line: p.line, Column: p.startCol},
						End:   Position{Line: p.line, Column: p.endCol},
					})
				}
			}
		}
	}
	return locs, name, len(locs) > 0
}

// PlanPytestFixtureRename creates multi-file TextEdits renaming a pytest fixture definition,
// every test/fixture parameter accepting it, and identifier usages inside those test bodies.
func PlanPytestFixtureRename(root, filePath, source string, pos Position, newName string, openFiles map[string]string) ([]FileEdits, string, bool) {
	if !isPythonIdent(newName) {
		return nil, "", false
	}
	oldName, ok := fixtureAtPosition(root, filePath, source, pos, openFiles)
	if !ok || oldName == newName {
		return nil, oldName, false
	}
	mergedOpen := make(map[string]string, len(openFiles)+1)
	for k, v := range openFiles {
		mergedOpen[filepath.ToSlash(filepath.Clean(k))] = v
	}
	mergedOpen[filepath.ToSlash(filepath.Clean(filePath))] = source

	files := collectProjectPythonFiles(root, mergedOpen)
	relPaths := make([]string, 0, len(files))
	for p := range files {
		relPaths = append(relPaths, p)
	}
	sort.Strings(relPaths)

	wordRE := regexp.MustCompile(`\b` + regexp.QuoteMeta(oldName) + `\b`)
	var result []FileEdits
	for _, rel := range relPaths {
		text := files[rel]
		lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
		var edits []TextEdit
		seenEdit := make(map[Position]bool)
		addEdit := func(line, col int) {
			p := Position{Line: line, Column: col}
			if seenEdit[p] {
				return
			}
			seenEdit[p] = true
			edits = append(edits, TextEdit{
				Start: p,
				End:   Position{Line: line, Column: col + len(oldName)},
				Text:  newName,
			})
		}

		for _, fx := range ParsePytestFixturesInSource(rel, text) {
			if fx.Name == oldName {
				addEdit(fx.Line, fx.Column)
			}
		}
		for _, fn := range parsePythonFunctionsAndParams(text) {
			if !fn.isTest && !fn.isFixture {
				continue
			}
			usesFixture := false
			for _, p := range fn.params {
				if p.name == oldName {
					usesFixture = true
					addEdit(p.line, p.startCol)
				}
			}
			if usesFixture {
				for l := fn.defLine + 1; l < fn.endLine && l < len(lines); l++ {
					for _, span := range findCodeIdentifierOccurrences(lines[l], oldName, wordRE) {
						addEdit(l, span)
					}
				}
			}
		}
		if len(edits) > 0 {
			sortTextEditsDesc(edits)
			result = append(result, FileEdits{Path: rel, Edits: edits})
		}
	}
	return result, oldName, len(result) > 0
}

// findCodeIdentifierOccurrences finds occurrences of ident outside comments and string literals on a single line.
func findCodeIdentifierOccurrences(line, ident string, wordRE *regexp.Regexp) []int {
	var cols []int
	// Mask strings and comments with spaces to avoid false matches.
	masked := maskPythonStringsAndCommentsLine(line)
	for _, m := range wordRE.FindAllStringIndex(masked, -1) {
		// Skip attribute access `obj.ident`
		if m[0] > 0 && masked[m[0]-1] == '.' {
			continue
		}
		cols = append(cols, utf16Column(line, m[0]))
	}
	return cols
}

func maskPythonStringsAndCommentsLine(line string) string {
	buf := []byte(line)
	var quote byte
	escaped := false
	for i := 0; i < len(buf); i++ {
		ch := buf[i]
		if quote != 0 {
			buf[i] = ' '
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '#' {
			for j := i; j < len(buf); j++ {
				buf[j] = ' '
			}
			break
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			buf[i] = ' '
		}
	}
	return string(buf)
}

func sortTextEditsDesc(edits []TextEdit) {
	slices.SortFunc(edits, func(a, b TextEdit) int {
		if a.Start.Line != b.Start.Line {
			return b.Start.Line - a.Start.Line
		}
		return b.Start.Column - a.Start.Column
	})
}

// PytestStubResult describes a generated pytest test file path and stub contents.
type PytestStubResult struct {
	TestRelPath  string
	ModuleImport string
	FunctionName string
	StubCode     string
}

// GeneratePytestStub builds a pytest stub for the Python function or class at caretLine (0-based)
// or explicit symbolName. If existingTestContent is non-empty, it returns the full updated file content
// with the new test function appended (without duplicating if already present).
func GeneratePytestStub(root, sourceRelPath, source string, caretLine int, symbolName, existingTestContent string) (PytestStubResult, error) {
	cleanRel := filepath.ToSlash(filepath.Clean(sourceRelPath))
	if !strings.HasSuffix(strings.ToLower(cleanRel), ".py") {
		return PytestStubResult{}, fmt.Errorf("not a Python source file: %s", sourceRelPath)
	}
	targetName := strings.TrimSpace(symbolName)
	var targetParams []string
	if targetName == "" {
		funcs := parsePythonFunctionsAndParams(source)
		bestLine := -1
		for _, fn := range funcs {
			if fn.defLine <= caretLine && fn.defLine >= bestLine && !fn.isTest {
				bestLine = fn.defLine
				targetName = fn.funcName
				targetParams = nil
				for _, p := range fn.params {
					targetParams = append(targetParams, p.name)
				}
			}
		}
	}
	if targetName == "" {
		// Fall back to first non-test def in the file.
		for _, fn := range parsePythonFunctionsAndParams(source) {
			if !fn.isTest {
				targetName = fn.funcName
				for _, p := range fn.params {
					targetParams = append(targetParams, p.name)
				}
				break
			}
		}
	}
	if targetName == "" {
		return PytestStubResult{}, fmt.Errorf("no Python function found to generate a test for")
	}

	baseName := strings.TrimSuffix(filepath.Base(cleanRel), ".py")
	testFileName := "test_" + baseName + ".py"
	testRelPath := testFileName
	if root != "" {
		if st, err := os.Stat(filepath.Join(root, "tests")); err == nil && st.IsDir() {
			testRelPath = "tests/" + testFileName
		} else if dir := filepath.Dir(cleanRel); dir != "." && dir != "" {
			testRelPath = filepath.ToSlash(filepath.Join(dir, testFileName))
		}
	}

	modName := pythonModuleNameFromRelPath(cleanRel)
	importLine := fmt.Sprintf("from %s import %s", modName, targetName)
	testFuncName := "test_" + targetName
	callArgs := strings.Join(targetParams, ", ")
	var stubBuilder strings.Builder
	stubBuilder.WriteString(fmt.Sprintf("def %s():\n", testFuncName))
	for _, p := range targetParams {
		stubBuilder.WriteString(fmt.Sprintf("    %s = None\n", p))
	}
	stubBuilder.WriteString(fmt.Sprintf("    result = %s(%s)\n", targetName, callArgs))
	stubBuilder.WriteString("    assert result is not None\n")
	funcStub := stubBuilder.String()

	var full string
	if strings.TrimSpace(existingTestContent) == "" {
		full = fmt.Sprintf("import pytest\n%s\n\n\n%s", importLine, funcStub)
	} else {
		full = existingTestContent
		if !strings.Contains(full, importLine) {
			full = importLine + "\n" + full
		}
		if !strings.Contains(full, "def "+testFuncName+"(") {
			if !strings.HasSuffix(full, "\n") {
				full += "\n"
			}
			full += "\n\n" + funcStub
		}
	}

	return PytestStubResult{
		TestRelPath:  testRelPath,
		ModuleImport: importLine,
		FunctionName: testFuncName,
		StubCode:     full,
	}, nil
}
