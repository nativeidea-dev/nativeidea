package workspace

import (
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var (
	cppHeaderExts = []string{".h", ".hpp", ".hh", ".hxx", ".h++", ".inl"}
	cppSourceExts = []string{".cpp", ".c", ".cc", ".cxx", ".c++", ".mm", ".m"}
)

// IsCppHeaderPath reports whether p has a C/C++/Obj-C header extension.
func IsCppHeaderPath(p string) bool {
	return slices.Contains(cppHeaderExts, strings.ToLower(path.Ext(strings.ReplaceAll(p, `\`, "/"))))
}

// IsCppSourcePath reports whether p has a C/C++/Obj-C source extension.
func IsCppSourcePath(p string) bool {
	return slices.Contains(cppSourceExts, strings.ToLower(path.Ext(strings.ReplaceAll(p, `\`, "/"))))
}

// SwitchHeaderSource locates the peer header or source file for relPath inside the project.
// Search order: same directory -> include/src mirror directories -> project-wide stem match.
func (f *Folder) SwitchHeaderSource(relPath string) (string, bool) {
	if f == nil || f.project == nil {
		return "", false
	}
	rel := path.Clean(strings.ReplaceAll(strings.TrimSpace(relPath), `\`, "/"))
	if rel == "" || rel == "." {
		return "", false
	}
	ext := strings.ToLower(path.Ext(rel))
	var targetExts []string
	switch {
	case slices.Contains(cppHeaderExts, ext):
		targetExts = cppSourceExts
	case slices.Contains(cppSourceExts, ext):
		targetExts = cppHeaderExts
	default:
		return "", false
	}
	dir := path.Dir(rel)
	base := path.Base(rel)
	stem := strings.TrimSuffix(base, path.Ext(base))
	if stem == "" {
		return "", false
	}

	root, err := f.project.open()
	if err != nil {
		return "", false
	}
	defer root.Close()

	exists := func(candidate string) bool {
		candidate = path.Clean(candidate)
		if candidate == "" || candidate == "." || strings.HasPrefix(candidate, "../") {
			return false
		}
		info, statErr := root.Lstat(filepath.FromSlash(candidate))
		return statErr == nil && info.Mode().IsRegular()
	}

	// 1. Same directory.
	for _, targetExt := range targetExts {
		cand := stem + targetExt
		if dir != "." {
			cand = dir + "/" + cand
		}
		if exists(cand) {
			return cand, true
		}
	}

	// 2. Peer include/ <-> src/ directories.
	mirrorDirs := cppMirrorDirectories(dir)
	for _, mdir := range mirrorDirs {
		for _, targetExt := range targetExts {
			cand := stem + targetExt
			if mdir != "." {
				cand = mdir + "/" + cand
			}
			if exists(cand) {
				return cand, true
			}
		}
	}

	// 3. Project-wide scan for matching basename stem + target extension.
	var best string
	bestRank := len(targetExts) + 1
	_ = fs.WalkDir(root.FS(), ".", func(entryPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if entryPath != "." && (strings.HasPrefix(name, ".") || name == "build" || strings.HasPrefix(name, "cmake-build-") || name == "node_modules" || name == "target") {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		e := strings.ToLower(path.Ext(entryPath))
		rank := slices.Index(targetExts, e)
		if rank < 0 || rank >= bestRank {
			return nil
		}
		entryBase := path.Base(entryPath)
		entryStem := strings.TrimSuffix(entryBase, path.Ext(entryBase))
		if strings.EqualFold(entryStem, stem) {
			best = path.Clean(entryPath)
			bestRank = rank
		}
		return nil
	})
	if best != "" {
		return best, true
	}
	return "", false
}

func cppMirrorDirectories(dir string) []string {
	parts := strings.Split(dir, "/")
	var out []string
	add := func(d string) {
		d = path.Clean(d)
		if d != "" && d != dir && !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	swaps := [][2]string{
		{"include", "src"},
		{"include", "source"},
		{"include", "lib"},
		{"inc", "src"},
		{"headers", "src"},
		{"src", "include"},
		{"source", "include"},
		{"lib", "include"},
	}
	for _, pair := range swaps {
		for i, seg := range parts {
			if strings.EqualFold(seg, pair[0]) {
				cp := slices.Clone(parts)
				cp[i] = pair[1]
				add(strings.Join(cp, "/"))
				// Also try stripping one extra namespace subdir under include/<pkg>/... -> src/...
				if pair[0] == "include" && i+1 < len(parts)-1 {
					collapsed := append(slices.Clone(parts[:i]), pair[1])
					collapsed = append(collapsed, parts[i+2:]...)
					add(strings.Join(collapsed, "/"))
				}
			}
		}
	}
	add("src")
	add("include")
	return out
}

// --- C/C++ Test Output Parsers (GoogleTest, Catch2, doctest, CTest) ---

var (
	gtestRunLine  = regexp.MustCompile(`^\[\s*RUN\s*\]\s+([^\s.]+)\.([^\s]+)\s*$`)
	gtestPassLine = regexp.MustCompile(`^\[\s*OK\s*\]\s+([^\s.]+)\.([^\s]+)\s+\((\d+)\s*ms\)`)
	gtestFailLine = regexp.MustCompile(`^\[\s*FAILED\s*\]\s+([^\s.]+)\.([^\s]+)(?:\s+\((\d+)\s*ms\))?`)
	gtestSkipLine = regexp.MustCompile(`^\[\s*SKIPPED\s*\]\s+([^\s.]+)\.([^\s]+)(?:\s+\((\d+)\s*ms\))?`)

	ctestResultLine = regexp.MustCompile(`^\s*\d+/\d+\s+Test\s+#\d+:\s+(.+?)\s+\.+\s*(Passed|\*\*\*Failed|\*\*\*Not Run|\*\*\*Timeout|Skipped)\s+([0-9.]+)\s+sec`)

	catch2TestCaseHeader = regexp.MustCompile(`^([^:\s][^:]*?):(\d+):\s+(PASSED|FAILED):`)
	catch2NamedCase      = regexp.MustCompile(`^TEST_CASE\(\s*"([^"]+)"`)
	doctestTestCaseLine  = regexp.MustCompile(`^TEST CASE:\s+(.+?)\s*$`)
	doctestErrorLine     = regexp.MustCompile(`^(.+?):(\d+):\s+(ERROR|FATAL ERROR):`)
	doctestPassLine      = regexp.MustCompile(`^\[doctest\]\s+test cases:\s+(\d+)\s+\|\s+(\d+)\s+passed\s+\|\s+(\d+)\s+failed`)
)

// CppTestStreamParser incrementally parses GoogleTest, Catch2, doctest, and CTest output
// into structured GoEvent records for the unified Run Test tree.
type CppTestStreamParser struct {
	pending           strings.Builder
	activeSuite       string
	activeTest        string
	activeFailed      bool
	inCatch2Block     bool
	catch2PendingName string
}

func NewCppTestStreamParser() *CppTestStreamParser {
	return &CppTestStreamParser{}
}

func (p *CppTestStreamParser) Feed(event GoEvent) []GoEvent {
	if event.Output == "" || event.Stream == GoSystem {
		return []GoEvent{event}
	}
	p.pending.WriteString(strings.ReplaceAll(event.Output, "\r\n", "\n"))
	text := p.pending.String()
	var events []GoEvent
	for {
		idx := strings.IndexByte(text, '\n')
		if idx < 0 {
			break
		}
		line := text[:idx]
		text = text[idx+1:]
		events = append(events, p.parseLine(line, event.Stream)...)
	}
	p.pending.Reset()
	p.pending.WriteString(text)
	return events
}

func (p *CppTestStreamParser) Flush() []GoEvent {
	var out []GoEvent
	if p.pending.Len() > 0 {
		line := p.pending.String()
		p.pending.Reset()
		out = append(out, p.parseLine(line, GoStdout)...)
	}
	if p.activeSuite == "doctest" && p.activeTest != "" {
		action := "pass"
		if p.activeFailed {
			action = "fail"
		}
		out = append(out, GoEvent{
			Action:  action,
			Package: p.activeSuite,
			Test:    p.activeTest,
			Stream:  GoStdout,
		})
		p.activeSuite = ""
		p.activeTest = ""
		p.activeFailed = false
	}
	return out
}

func (p *CppTestStreamParser) parseLine(line string, stream GoOutputStream) []GoEvent {
	trimmed := strings.TrimSpace(line)
	rawLine := line + "\n"

	// 1. GoogleTest
	if m := gtestRunLine.FindStringSubmatch(trimmed); m != nil {
		p.activeSuite, p.activeTest, p.activeFailed = m[1], m[2], false
		return []GoEvent{{Action: "run", Package: m[1], Test: m[2], Output: rawLine, Stream: stream}}
	}
	if m := gtestPassLine.FindStringSubmatch(trimmed); m != nil {
		ms, _ := strconv.ParseFloat(m[3], 64)
		p.activeSuite, p.activeTest = "", ""
		return []GoEvent{{Action: "pass", Package: m[1], Test: m[2], Elapsed: ms / 1000.0, Output: rawLine, Stream: stream}}
	}
	if m := gtestFailLine.FindStringSubmatch(trimmed); m != nil {
		ms, _ := strconv.ParseFloat(m[3], 64)
		p.activeSuite, p.activeTest = "", ""
		return []GoEvent{{Action: "fail", Package: m[1], Test: m[2], Elapsed: ms / 1000.0, Output: rawLine, Stream: stream}}
	}
	if m := gtestSkipLine.FindStringSubmatch(trimmed); m != nil {
		ms, _ := strconv.ParseFloat(m[3], 64)
		p.activeSuite, p.activeTest = "", ""
		return []GoEvent{{Action: "skip", Package: m[1], Test: m[2], Elapsed: ms / 1000.0, Output: rawLine, Stream: stream}}
	}

	// 2. CTest
	if m := ctestResultLine.FindStringSubmatch(trimmed); m != nil {
		name := strings.TrimSpace(m[1])
		status := m[2]
		sec, _ := strconv.ParseFloat(m[3], 64)
		action := "pass"
		switch {
		case strings.Contains(status, "Failed") || strings.Contains(status, "Timeout"):
			action = "fail"
		case strings.Contains(status, "Skipped") || strings.Contains(status, "Not Run"):
			action = "skip"
		}
		return []GoEvent{{Action: action, Package: "CTest", Test: name, Elapsed: sec, Output: rawLine, Stream: stream}}
	}

	// 3. doctest
	if m := doctestTestCaseLine.FindStringSubmatch(trimmed); m != nil {
		var events []GoEvent
		if p.activeSuite == "doctest" && p.activeTest != "" {
			prevAction := "pass"
			if p.activeFailed {
				prevAction = "fail"
			}
			events = append(events, GoEvent{Action: prevAction, Package: "doctest", Test: p.activeTest, Stream: stream})
		}
		p.activeSuite = "doctest"
		p.activeTest = strings.TrimSpace(m[1])
		p.activeFailed = false
		events = append(events, GoEvent{Action: "run", Package: "doctest", Test: p.activeTest, Output: rawLine, Stream: stream})
		return events
	}
	if p.activeSuite == "doctest" && doctestErrorLine.MatchString(trimmed) {
		p.activeFailed = true
		return []GoEvent{{Action: "output", Package: "doctest", Test: p.activeTest, Output: rawLine, Stream: stream}}
	}
	if p.activeSuite == "doctest" && doctestPassLine.MatchString(trimmed) {
		prevAction := "pass"
		if p.activeFailed {
			prevAction = "fail"
		}
		name := p.activeTest
		p.activeSuite, p.activeTest, p.activeFailed = "", "", false
		return []GoEvent{
			{Action: prevAction, Package: "doctest", Test: name, Stream: stream},
			{Action: "output", Output: rawLine, Stream: stream},
		}
	}

	// 4. Catch2
	if strings.HasPrefix(trimmed, "-------------------------------------------------------------------------------") {
		if p.inCatch2Block && p.catch2PendingName != "" {
			// Closing separator of the test case banner; keep catch2PendingName for the
			// following file:line: PASSED/FAILED line.
			p.inCatch2Block = false
		} else {
			p.inCatch2Block = true
			p.catch2PendingName = ""
		}
		return []GoEvent{{Action: "output", Output: rawLine, Stream: stream}}
	}
	if p.inCatch2Block && p.catch2PendingName == "" && trimmed != "" && !strings.HasPrefix(trimmed, "==") && !catch2TestCaseHeader.MatchString(trimmed) {
		p.catch2PendingName = trimmed
		return []GoEvent{{Action: "output", Output: rawLine, Stream: stream}}
	}
	if m := catch2NamedCase.FindStringSubmatch(trimmed); m != nil {
		p.catch2PendingName = m[1]
		return []GoEvent{{Action: "output", Output: rawLine, Stream: stream}}
	}
	if m := catch2TestCaseHeader.FindStringSubmatch(trimmed); m != nil {
		name := p.catch2PendingName
		if name == "" {
			name = filepath.Base(m[1]) + ":" + m[2]
		}
		action := "pass"
		if m[3] == "FAILED" {
			action = "fail"
		}
		p.inCatch2Block = false
		p.catch2PendingName = ""
		return []GoEvent{{Action: action, Package: "Catch2", Test: name, Output: rawLine, Stream: stream}}
	}

	if p.activeTest != "" {
		return []GoEvent{{Action: "output", Package: p.activeSuite, Test: p.activeTest, Output: rawLine, Stream: stream}}
	}
	return []GoEvent{{Action: "output", Output: rawLine, Stream: stream}}
}

// ParseCppTestOutput is a convenience helper that parses a full GoogleTest, Catch2,
// doctest, or CTest stdout/stderr transcript into GoEvent records.
func ParseCppTestOutput(output string) []GoEvent {
	parser := NewCppTestStreamParser()
	events := parser.Feed(GoEvent{Output: output, Stream: GoStdout})
	events = append(events, parser.Flush()...)
	return events
}

// --- C/C++ Code Generation Helpers ---

// CppField describes a member variable parsed from a C++ class or struct.
type CppField struct {
	Type string
	Name string
}

// CppClassInfo describes the enclosing C++ class/struct and its direct data members.
type CppClassInfo struct {
	Kind   string // "class" or "struct"
	Name   string
	Fields []CppField
}

var (
	cppClassDeclRe  = regexp.MustCompile(`^\s*(class|struct)\s+(?:[A-Z0-9_]+\s+)*([A-Za-z_][A-Za-z0-9_]*)\b`)
	cppMemberDeclRe = regexp.MustCompile(`^\s*(?:mutable\s+)?([A-Za-z_][A-Za-z0-9_:<>,\s*&]+?)\s+([A-Za-z_][A-Za-z0-9_]*)\s*(?:=[^;]+)?;\s*$`)
)

// ParseCppClassAtLine locates the enclosing (or nearest) C++ class/struct around
// zero-based line and extracts its member fields.
func ParseCppClassAtLine(source string, line int) (CppClassInfo, bool) {
	lines := strings.Split(strings.ReplaceAll(source, "\r\n", "\n"), "\n")
	if len(lines) == 0 {
		return CppClassInfo{}, false
	}
	if line < 0 {
		line = 0
	}
	if line >= len(lines) {
		line = len(lines) - 1
	}

	startLine := -1
	var kind, name string
	for i := line; i >= 0; i-- {
		if m := cppClassDeclRe.FindStringSubmatch(lines[i]); m != nil && !strings.HasSuffix(strings.TrimSpace(lines[i]), ";") {
			startLine = i
			kind, name = m[1], m[2]
			break
		}
	}
	if startLine < 0 {
		for i := line; i < len(lines); i++ {
			if m := cppClassDeclRe.FindStringSubmatch(lines[i]); m != nil && !strings.HasSuffix(strings.TrimSpace(lines[i]), ";") {
				startLine = i
				kind, name = m[1], m[2]
				break
			}
		}
	}
	if startLine < 0 {
		return CppClassInfo{}, false
	}

	depth := 0
	started := false
	var fields []CppField
	for i := startLine; i < len(lines); i++ {
		raw := lines[i]
		trimmed := strings.TrimSpace(raw)
		if idx := strings.Index(trimmed, "//"); idx >= 0 {
			trimmed = strings.TrimSpace(trimmed[:idx])
		}
		if !started {
			if strings.Contains(trimmed, "{") {
				started = true
				depth += strings.Count(trimmed, "{") - strings.Count(trimmed, "}")
			}
			continue
		}
		if depth == 1 && trimmed != "" && !strings.HasSuffix(trimmed, ":") && !strings.Contains(trimmed, "(") &&
			!strings.HasPrefix(trimmed, "using ") && !strings.HasPrefix(trimmed, "typedef ") &&
			!strings.HasPrefix(trimmed, "friend ") && !strings.HasPrefix(trimmed, "static ") {
			if m := cppMemberDeclRe.FindStringSubmatch(trimmed); m != nil {
				typ := strings.TrimSpace(m[1])
				fname := strings.TrimSpace(m[2])
				if typ != "" && typ != "return" && typ != "delete" && fname != "" {
					fields = append(fields, CppField{Type: typ, Name: fname})
				}
			}
		}
		depth += strings.Count(trimmed, "{") - strings.Count(trimmed, "}")
		if started && depth <= 0 {
			break
		}
	}
	return CppClassInfo{Kind: kind, Name: name, Fields: fields}, true
}

func cppTrimFieldName(name string) string {
	clean := strings.TrimPrefix(name, "m_")
	clean = strings.TrimPrefix(clean, "_")
	clean = strings.TrimSuffix(clean, "_")
	if clean == "" {
		return name
	}
	return clean
}

func cppCapitalize(s string) string {
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func cppIsTrivialType(t string) bool {
	base := strings.TrimSpace(strings.TrimPrefix(t, "const "))
	switch base {
	case "bool", "char", "signed char", "unsigned char", "short", "unsigned short",
		"int", "unsigned int", "long", "unsigned long", "long long", "unsigned long long",
		"float", "double", "size_t", "int8_t", "uint8_t", "int16_t", "uint16_t",
		"int32_t", "uint32_t", "int64_t", "uint64_t", "std::size_t":
		return true
	}
	return strings.HasSuffix(base, "*")
}

// GenerateCppConstructor generates a C++ member-initializer constructor for classInfo.
func GenerateCppConstructor(info CppClassInfo) string {
	if info.Name == "" {
		return ""
	}
	if len(info.Fields) == 0 {
		return fmt.Sprintf("%s() = default;\n", info.Name)
	}
	params := make([]string, 0, len(info.Fields))
	inits := make([]string, 0, len(info.Fields))
	for _, field := range info.Fields {
		paramName := cppTrimFieldName(field.Name)
		if cppIsTrivialType(field.Type) {
			params = append(params, fmt.Sprintf("%s %s", field.Type, paramName))
			inits = append(inits, fmt.Sprintf("%s(%s)", field.Name, paramName))
		} else {
			params = append(params, fmt.Sprintf("const %s& %s", field.Type, paramName))
			inits = append(inits, fmt.Sprintf("%s(%s)", field.Name, paramName))
		}
	}
	return fmt.Sprintf("%s(%s)\n    : %s {}\n", info.Name, strings.Join(params, ", "), strings.Join(inits, ", "))
}

// GenerateCppGettersSetters generates const getter and setter methods for each field.
func GenerateCppGettersSetters(info CppClassInfo) string {
	if info.Name == "" || len(info.Fields) == 0 {
		return ""
	}
	var b strings.Builder
	for _, field := range info.Fields {
		clean := cppTrimFieldName(field.Name)
		capName := cppCapitalize(clean)
		if cppIsTrivialType(field.Type) {
			fmt.Fprintf(&b, "%s get%s() const { return %s; }\n", field.Type, capName, field.Name)
			fmt.Fprintf(&b, "void set%s(%s value) { %s = value; }\n", capName, field.Type, field.Name)
		} else {
			fmt.Fprintf(&b, "const %s& get%s() const { return %s; }\n", field.Type, capName, field.Name)
			fmt.Fprintf(&b, "void set%s(const %s& value) { %s = value; }\n", capName, field.Type, field.Name)
		}
	}
	return b.String()
}

// GenerateCppEqualityOperators generates operator== and operator!= for classInfo.
func GenerateCppEqualityOperators(info CppClassInfo) string {
	if info.Name == "" {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "bool operator==(const %s& other) const {\n", info.Name)
	if len(info.Fields) == 0 {
		b.WriteString("    (void)other;\n    return true;\n")
	} else {
		conds := make([]string, 0, len(info.Fields))
		for _, field := range info.Fields {
			conds = append(conds, fmt.Sprintf("%s == other.%s", field.Name, field.Name))
		}
		fmt.Fprintf(&b, "    return %s;\n", strings.Join(conds, " &&\n           "))
	}
	b.WriteString("}\n")
	fmt.Fprintf(&b, "bool operator!=(const %s& other) const { return !(*this == other); }\n", info.Name)
	return b.String()
}

// GenerateCppStreamOperator generates a friend std::ostream& operator<< for classInfo.
func GenerateCppStreamOperator(info CppClassInfo) string {
	if info.Name == "" {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "friend std::ostream& operator<<(std::ostream& os, const %s& value) {\n", info.Name)
	fmt.Fprintf(&b, "    os << \"%s{\"", info.Name)
	for i, field := range info.Fields {
		prefix := ""
		if i > 0 {
			prefix = ", "
		}
		fmt.Fprintf(&b, " << \"%s%s=\" << value.%s", prefix, cppTrimFieldName(field.Name), field.Name)
	}
	b.WriteString(" << \"}\";\n    return os;\n}\n")
	return b.String()
}

// --- Java native method <-> JNI C/C++ Navigation ---

var (
	javaPackageRe      = regexp.MustCompile(`^\s*package\s+([A-Za-z0-9_.]+)\s*;`)
	javaClassRe        = regexp.MustCompile(`\b(?:class|interface|enum|record)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	javaNativeMethodRe = regexp.MustCompile(`\bnative\b[^;{}]*?\b([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	jniFuncSymbolRe    = regexp.MustCompile(`\b(Java_[A-Za-z0-9_]+)\s*\(`)
)

// JNIMangle encodes a Java package, class name, and method name into the standard
// JNI C symbol `Java_<pkg>_<class>_<method>` (escaping `_` as `_1`).
func JNIMangle(pkg, className, methodName string) string {
	escape := func(s string) string {
		s = strings.ReplaceAll(s, "_", "_1")
		s = strings.ReplaceAll(s, "$", "_00024")
		return s
	}
	var parts []string
	if strings.TrimSpace(pkg) != "" {
		for seg := range strings.SplitSeq(strings.TrimSpace(pkg), ".") {
			if seg != "" {
				parts = append(parts, escape(seg))
			}
		}
	}
	if className != "" {
		parts = append(parts, escape(className))
	}
	if methodName != "" {
		parts = append(parts, escape(methodName))
	}
	return "Java_" + strings.Join(parts, "_")
}

// JNIDemangle decodes a JNI C symbol like `Java_com_example_Foo_bar` into package,
// class name, and method name (handling `_1` escaped underscores and overload `__` suffixes).
func JNIDemangle(symbol string) (pkg, className, methodName string, ok bool) {
	rest, found := strings.CutPrefix(strings.TrimSpace(symbol), "Java_")
	if !found || rest == "" {
		return "", "", "", false
	}
	if idx := strings.Index(rest, "__"); idx >= 0 {
		rest = rest[:idx]
	}
	// Replace `_1` with a placeholder before splitting on `_`.
	const placeholder = "\x00"
	rest = strings.ReplaceAll(rest, "_1", placeholder)
	rawParts := strings.Split(rest, "_")
	parts := make([]string, 0, len(rawParts))
	for _, p := range rawParts {
		if p != "" {
			parts = append(parts, strings.ReplaceAll(p, placeholder, "_"))
		}
	}
	if len(parts) < 2 {
		return "", "", "", false
	}
	methodName = parts[len(parts)-1]
	className = parts[len(parts)-2]
	if len(parts) > 2 {
		pkg = strings.Join(parts[:len(parts)-2], ".")
	}
	return pkg, className, methodName, true
}

// FindJNITarget resolves navigation between a Java `native` method declaration and its
// JNI C/C++ `Java_...` implementation (in either direction).
func (f *Folder) FindJNITarget(relPath, source string, line int) (SourceLocation, bool) {
	if f == nil || f.project == nil {
		return SourceLocation{}, false
	}
	lines := strings.Split(strings.ReplaceAll(source, "\r\n", "\n"), "\n")
	if line < 0 || line >= len(lines) {
		return SourceLocation{}, false
	}
	ext := strings.ToLower(path.Ext(strings.ReplaceAll(relPath, `\`, "/")))

	if ext == ".java" {
		m := javaNativeMethodRe.FindStringSubmatch(lines[line])
		if m == nil {
			return SourceLocation{}, false
		}
		methodName := m[1]
		var pkg, className string
		for i := 0; i <= line; i++ {
			if pm := javaPackageRe.FindStringSubmatch(lines[i]); pm != nil {
				pkg = pm[1]
			}
			if cm := javaClassRe.FindStringSubmatch(lines[i]); cm != nil {
				className = cm[1]
			}
		}
		if className == "" {
			className = strings.TrimSuffix(path.Base(relPath), ".java")
		}
		symbol := JNIMangle(pkg, className, methodName)
		return f.findTextInExtensions(symbol, append(slices.Clone(cppSourceExts), cppHeaderExts...))
	}

	if IsCppSourcePath(relPath) || IsCppHeaderPath(relPath) {
		// Look on current line or immediately adjacent lines for Java_...
		var symbol string
		for delta := 0; delta <= 2; delta++ {
			for _, idx := range []int{line + delta, line - delta} {
				if idx >= 0 && idx < len(lines) {
					if m := jniFuncSymbolRe.FindStringSubmatch(lines[idx]); m != nil {
						symbol = m[1]
						break
					}
				}
			}
			if symbol != "" {
				break
			}
		}
		if symbol == "" {
			return SourceLocation{}, false
		}
		pkg, className, methodName, ok := JNIDemangle(symbol)
		if !ok {
			return SourceLocation{}, false
		}
		return f.findJavaNativeMethod(pkg, className, methodName)
	}
	return SourceLocation{}, false
}

func (f *Folder) findTextInExtensions(needle string, exts []string) (SourceLocation, bool) {
	root, err := f.project.open()
	if err != nil {
		return SourceLocation{}, false
	}
	defer root.Close()
	var found SourceLocation
	var ok bool
	_ = fs.WalkDir(root.FS(), ".", func(entryPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || ok {
			return nil
		}
		if d.IsDir() {
			if entryPath != "." && (strings.HasPrefix(d.Name(), ".") || d.Name() == "build" || strings.HasPrefix(d.Name(), "cmake-build-")) {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !slices.Contains(exts, strings.ToLower(path.Ext(entryPath))) {
			return nil
		}
		data, readErr := readBoundedDotnetFile(root, entryPath, 1<<20)
		if readErr != nil {
			return nil
		}
		text := string(data)
		if !strings.Contains(text, needle) {
			return nil
		}
		for i, l := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
			if col := strings.Index(l, needle); col >= 0 {
				pos := Position{Line: i, Column: UTF16Len(l[:col])}
				found = SourceLocation{Path: path.Clean(entryPath), Start: pos, End: pos}
				ok = true
				return fs.SkipAll
			}
		}
		return nil
	})
	return found, ok
}

func (f *Folder) findJavaNativeMethod(pkg, className, methodName string) (SourceLocation, bool) {
	root, err := f.project.open()
	if err != nil {
		return SourceLocation{}, false
	}
	defer root.Close()
	var found SourceLocation
	var ok bool
	_ = fs.WalkDir(root.FS(), ".", func(entryPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || ok {
			return nil
		}
		if d.IsDir() {
			if entryPath != "." && (strings.HasPrefix(d.Name(), ".") || d.Name() == "build" || d.Name() == "target") {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || strings.ToLower(path.Ext(entryPath)) != ".java" {
			return nil
		}
		data, readErr := readBoundedDotnetFile(root, entryPath, 1<<20)
		if readErr != nil {
			return nil
		}
		text := string(data)
		if !strings.Contains(text, className) || !strings.Contains(text, methodName) {
			return nil
		}
		lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
		filePkg := ""
		for _, l := range lines {
			if pm := javaPackageRe.FindStringSubmatch(l); pm != nil {
				filePkg = pm[1]
				break
			}
		}
		if pkg != "" && filePkg != pkg {
			return nil
		}
		for i, l := range lines {
			if m := javaNativeMethodRe.FindStringSubmatch(l); m != nil && m[1] == methodName {
				col := strings.Index(l, methodName)
				pos := Position{Line: i, Column: UTF16Len(l[:max(col, 0)])}
				found = SourceLocation{Path: path.Clean(entryPath), Start: pos, End: pos}
				ok = true
				return fs.SkipAll
			}
		}
		return nil
	})
	return found, ok
}
