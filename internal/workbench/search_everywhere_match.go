package workbench

import (
	"cmp"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

// seMatch performs IntelliJ-style CamelCase + word-boundary + fuzzy matching.
// It returns a relevance score and the matched rune indices in text.
func seMatch(text, query string) (int, []int, bool) {
	q := strings.TrimSpace(query)
	if q == "" {
		return 0, nil, true
	}
	textRunes := []rune(text)
	queryRunes := []rune(q)
	if len(queryRunes) > len(textRunes) {
		return 0, nil, false
	}
	lowerText := make([]rune, len(textRunes))
	for i, r := range textRunes {
		lowerText[i] = unicode.ToLower(r)
	}
	lowerQuery := make([]rune, len(queryRunes))
	for i, r := range queryRunes {
		lowerQuery[i] = unicode.ToLower(r)
	}

	// Fast exact / prefix / contiguous substring check first for crisp highlighting.
	if len(lowerText) == len(lowerQuery) && slices.Equal(lowerText, lowerQuery) {
		indices := make([]int, len(lowerQuery))
		for i := range indices {
			indices[i] = i
		}
		return 10000, indices, true
	}

	// Check if all query runes appear in order; compute best DP score preferring
	// CamelCase humps, word boundaries, prefix starts, and contiguous runs.
	n, m := len(lowerText), len(lowerQuery)
	// Verify subsequence quickly before allocating DP tables.
	qi := 0
	for i := 0; i < n && qi < m; i++ {
		if lowerText[i] == lowerQuery[qi] {
			qi++
		}
	}
	if qi < m {
		return 0, nil, false
	}

	// Bound DP size on huge lines (e.g. minified JS); fall back to greedy match.
	if n*m > 65536 {
		indices := make([]int, 0, m)
		qi = 0
		for i := 0; i < n && qi < m; i++ {
			if lowerText[i] == lowerQuery[qi] {
				indices = append(indices, i)
				qi++
			}
		}
		return 100, indices, true
	}

	isBoundary := make([]bool, n)
	isCamel := make([]bool, n)
	for i := 0; i < n; i++ {
		if i == 0 {
			isBoundary[i] = true
			continue
		}
		prev, cur := textRunes[i-1], textRunes[i]
		if prev == '/' || prev == '\\' || prev == '_' || prev == '-' || prev == '.' || prev == ' ' || prev == ':' || prev == '#' {
			isBoundary[i] = true
		} else if unicode.IsUpper(cur) && !unicode.IsUpper(prev) {
			isBoundary[i] = true
			isCamel[i] = true
		} else if unicode.IsLetter(cur) && unicode.IsDigit(prev) || unicode.IsDigit(cur) && unicode.IsLetter(prev) {
			isBoundary[i] = true
		}
	}

	const negInf = -1 << 28
	// dp[j][i] = best score matching query[0..j] ending at text[i].
	dp := make([]int, m*n)
	prevIdx := make([]int, m*n)
	for i := range dp {
		dp[i] = negInf
		prevIdx[i] = -1
	}

	charBonus := func(i, j int) int {
		b := 4
		if i == 0 {
			b += 45
		} else if isCamel[i] {
			b += 36
		} else if isBoundary[i] {
			b += 32
		}
		if textRunes[i] == queryRunes[j] && unicode.IsUpper(queryRunes[j]) {
			b += 14
		}
		return b
	}

	for i := 0; i < n; i++ {
		if lowerText[i] == lowerQuery[0] {
			dp[i] = charBonus(i, 0) - i
		}
	}

	for j := 1; j < m; j++ {
		bestPrev := negInf
		bestPos := -1
		rowOff := j * n
		prevOff := (j - 1) * n
		for i := j; i < n; i++ {
			if v := dp[prevOff+i-1]; v > negInf/2 {
				// Track best non-adjacent predecessor adjusted for gap decay.
				cand := v
				if cand > bestPrev {
					bestPrev = cand
					bestPos = i - 1
				}
			}
			if lowerText[i] != lowerQuery[j] {
				continue
			}
			// Adjacent match gets strong contiguous bonus.
			best := negInf
			from := -1
			if v := dp[prevOff+i-1]; v > negInf/2 {
				best = v + 28 + charBonus(i, j)
				from = i - 1
			}
			if bestPos >= 0 && bestPos < i-1 {
				gap := i - bestPos - 1
				if gap > 24 {
					gap = 24
				}
				cand := bestPrev + charBonus(i, j) - gap*2
				if cand > best {
					best = cand
					from = bestPos
				}
			}
			if best > negInf/2 {
				dp[rowOff+i] = best
				prevIdx[rowOff+i] = from
			}
		}
	}

	endScore := negInf
	endPos := -1
	lastRow := (m - 1) * n
	for i := m - 1; i < n; i++ {
		if dp[lastRow+i] > endScore {
			endScore = dp[lastRow+i]
			endPos = i
		}
	}
	if endPos < 0 {
		return 0, nil, false
	}

	indices := make([]int, m)
	pos := endPos
	for j := m - 1; j >= 0; j-- {
		indices[j] = pos
		pos = prevIdx[j*n+pos]
	}

	// Extra boosts for exact stem / prefix / word-start alignment.
	lowerStr := string(lowerText)
	lowerQStr := string(lowerQuery)
	stem, _, _ := strings.Cut(lowerStr, ".")
	if stem == lowerQStr {
		endScore += 3000
	} else if strings.HasPrefix(lowerStr, lowerQStr) {
		endScore += 800
	} else if strings.Contains(lowerStr, lowerQStr) {
		endScore += 250
	}
	// Slight preference for shorter target names.
	endScore -= n / 4
	return endScore, indices, true
}

// seMatchWordAligned matches a query against an action or setting label using
// word-aligned rules: contiguous substring, multi-word terms, or
// CamelCase / word-boundary initials (rejecting arbitrary scattered mid-word hits).
func seMatchWordAligned(text, query string) (int, []int, bool) {
	q := strings.TrimSpace(query)
	if q == "" {
		return 0, nil, true
	}
	textRunes := []rune(text)
	lowerText := make([]rune, len(textRunes))
	isBoundary := make([]bool, len(textRunes))
	for i, r := range textRunes {
		lowerText[i] = unicode.ToLower(r)
		if i == 0 {
			isBoundary[i] = true
		} else {
			prev := textRunes[i-1]
			if prev == ' ' || prev == '/' || prev == '\\' || prev == '_' || prev == '-' || prev == '.' || prev == ':' || prev == '(' || prev == '[' {
				isBoundary[i] = true
			} else if unicode.IsUpper(r) && !unicode.IsUpper(prev) {
				isBoundary[i] = true
			}
		}
	}
	lowerStr := string(lowerText)
	terms := strings.Fields(strings.ToLower(q))
	if len(terms) == 0 {
		return 0, nil, true
	}
	totalScore := 0
	var allIndices []int
	for _, term := range terms {
		tr := []rune(term)
		if lowerStr == term {
			totalScore += 10000
			for i := range lowerText {
				allIndices = append(allIndices, i)
			}
			continue
		}
		// Prefer boundary-aligned contiguous substring first.
		bestSub := -1
		bestSubScore := -1
		for i := 0; i <= len(lowerText)-len(tr); i++ {
			if slices.Equal(lowerText[i:i+len(tr)], tr) {
				sc := 600 - i
				if i == 0 {
					sc += 1200
				} else if isBoundary[i] {
					sc += 600
				}
				if sc > bestSubScore {
					bestSubScore = sc
					bestSub = i
				}
			}
		}
		if bestSub >= 0 {
			totalScore += bestSubScore
			for k := 0; k < len(tr); k++ {
				allIndices = append(allIndices, bestSub+k)
			}
			continue
		}
		// Fall back to word-boundary / CamelCase prefix progression (each jump must land on a boundary).
		var idx []int
		if matchWordHumps(lowerText, isBoundary, tr, 0, 0, &idx) {
			totalScore += 300 - idx[0]
			allIndices = append(allIndices, idx...)
			continue
		}
		return 0, nil, false
	}
	return totalScore, allIndices, true
}

func matchWordHumps(text []rune, boundary []bool, term []rune, ti, qi int, out *[]int) bool {
	if qi == len(term) {
		return true
	}
	for i := ti; i <= len(text)-(len(term)-qi); i++ {
		if text[i] != term[qi] {
			continue
		}
		// First rune of term must start on a boundary; subsequent runes must either
		// be contiguous with the previous matched rune or start on a new word boundary.
		if qi == 0 {
			if !boundary[i] {
				continue
			}
		} else {
			prev := (*out)[len(*out)-1]
			if i != prev+1 && !boundary[i] {
				continue
			}
		}
		*out = append(*out, i)
		if matchWordHumps(text, boundary, term, i+1, qi+1, out) {
			return true
		}
		*out = (*out)[:len(*out)-1]
	}
	return false
}

// seBreadcrumbPath formats a slash-separated path using IntelliJ-style breadcrumb
// separators (" › ") for the Search Everywhere status footer.
func seBreadcrumbPath(projectRoot, displayPath string, lineOneBased int) string {
	parts := strings.Split(strings.Trim(filepath.ToSlash(displayPath), "/"), "/")
	var clean []string
	if projectRoot != "" {
		if base := filepath.Base(projectRoot); base != "" && base != "." && base != "/" {
			clean = append(clean, base)
		}
	}
	for _, p := range parts {
		if p != "" && p != "." {
			clean = append(clean, p)
		}
	}
	out := strings.Join(clean, " › ")
	if lineOneBased > 0 {
		out += " · " + strconv.Itoa(lineOneBased)
	}
	return out
}

// seMatchFile matches a file relative path against a query, favoring filename matches.
func seMatchFile(relPath, query string) (score int, nameIndices []int, ok bool) {
	q := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(query), "\\", "/"), "./")
	q = strings.Trim(q, "/")
	if q == "" {
		return 0, nil, true
	}
	slash := filepath.ToSlash(relPath)
	name := filepath.Base(slash)
	if !strings.Contains(q, "/") {
		if s, idx, matched := seMatch(name, q); matched {
			return s + 10000, idx, true
		}
	}
	s, pathIdx, matched := seMatch(slash, q)
	if !matched {
		return 0, nil, false
	}
	nameStart := len([]rune(slash)) - len([]rune(name))
	for _, ri := range pathIdx {
		if ri >= nameStart {
			nameIndices = append(nameIndices, ri-nameStart)
		}
	}
	return s, nameIndices, true
}

// seMatchTextIndices returns matched rune indices in a single line for text search highlighting.
func seMatchTextIndices(line string, q workspace.TextQuery) []int {
	if strings.TrimSpace(q.Text) == "" || line == "" {
		return nil
	}
	matcher, err := workspace.CompileTextQuery(q)
	if err != nil {
		return nil
	}
	matches, err := matcher.FindFile(context.Background(), line, "line.txt", nil, 16)
	if err != nil || len(matches) == 0 {
		return nil
	}
	runes := []rune(line)
	// Map byte offset to rune index.
	byteToRune := make([]int, len(line)+1)
	ri := 0
	for bi := range line {
		byteToRune[bi] = ri
		ri++
	}
	byteToRune[len(line)] = len(runes)
	var out []int
	for _, hit := range matches {
		sByte, eByte := hit.Start, hit.End
		if sByte < 0 {
			sByte = 0
		}
		if eByte > len(line) {
			eByte = len(line)
		}
		startCol, endCol := byteToRune[sByte], byteToRune[eByte]
		for i := startCol; i < endCol; i++ {
			out = append(out, i)
		}
	}
	return out
}

// seHighlightedText renders text with matched rune indices highlighted cleanly.
func seHighlightedText(cx *core.Scope, text string, indices []int, baseStyle func() core.Style) core.Node {
	if len(indices) == 0 {
		return core.Text{Content: text, MaxLines: 1, Style: core.Style{FlexShrink: core.Shrink(1)}, StyleFunc: baseStyle}
	}
	runes := []rune(text)
	matched := make([]bool, len(runes))
	any := false
	for _, idx := range indices {
		if idx >= 0 && idx < len(runes) {
			matched[idx] = true
			any = true
		}
	}
	if !any {
		return core.Text{Content: text, MaxLines: 1, Style: core.Style{FlexShrink: core.Shrink(1)}, StyleFunc: baseStyle}
	}
	type segment struct {
		text string
		lit  bool
	}
	var segs []segment
	start := 0
	for start < len(runes) {
		lit := matched[start]
		end := start + 1
		for end < len(runes) && matched[end] == lit {
			end++
		}
		segs = append(segs, segment{text: string(runes[start:end]), lit: lit})
		start = end
	}
	return core.Text{
		MaxLines:  1,
		Style:     core.Style{FlexShrink: core.Shrink(1)},
		StyleFunc: baseStyle,
		SpansFunc: func() []core.Span {
			p := cx.Palette()
			hi := core.Style{
				FontWeight:   ui.Bold,
				Color:        p.Colors["strong"],
				Background:   p.Colors["tabFill"],
				CornerRadius: 2,
			}
			spans := make([]core.Span, len(segs))
			for i, seg := range segs {
				if seg.lit {
					spans[i] = core.Span{Content: seg.text, Style: hi}
				} else {
					spans[i] = core.Span{Content: seg.text}
				}
			}
			return spans
		},
	}
}

// seSlashCommand represents a "/" scope command or settings shortcut.
type seSlashCommand struct {
	name  string
	tab   searchScope
	label string
}

type seParsedSlash struct {
	switchTab bool
	tab       searchScope
	rest      string
	prefix    string
}

func parseSlashQuery(query string) (seParsedSlash, bool) {
	if !strings.HasPrefix(query, "/") {
		return seParsedSlash{}, false
	}
	// Do not treat absolute filesystem paths like /Users/foo/bar.go as slash commands.
	body := query[1:]
	if strings.Contains(body, "/") {
		return seParsedSlash{}, false
	}
	word, rest, hasSpace := strings.Cut(body, " ")
	lower := strings.ToLower(word)
	if hasSpace {
		switch lower {
		case "classes", "class", "c":
			return seParsedSlash{switchTab: true, tab: classesScope, rest: strings.TrimLeft(rest, " ")}, true
		case "files", "file", "f":
			return seParsedSlash{switchTab: true, tab: filesScope, rest: strings.TrimLeft(rest, " ")}, true
		case "symbols", "symbol", "s":
			return seParsedSlash{switchTab: true, tab: symbolsScope, rest: strings.TrimLeft(rest, " ")}, true
		case "actions", "action", "a":
			return seParsedSlash{switchTab: true, tab: actionsScope, rest: strings.TrimLeft(rest, " ")}, true
		case "text", "t":
			return seParsedSlash{switchTab: true, tab: textScope, rest: strings.TrimLeft(rest, " ")}, true
		default:
			return seParsedSlash{prefix: strings.TrimSpace(body)}, true
		}
	}
	return seParsedSlash{prefix: lower}, true
}

func seSlashCommands(tr locales.Messages) []seSlashCommand {
	return []seSlashCommand{
		{name: "/classes", tab: classesScope, label: tr.ClassesSearchScope()},
		{name: "/files", tab: filesScope, label: tr.FilesSearchScope()},
		{name: "/symbols", tab: symbolsScope, label: tr.SymbolsSearchScope()},
		{name: "/actions", tab: actionsScope, label: tr.Actions()},
		{name: "/text", tab: textScope, label: tr.TextSearchScope()},
	}
}

// seSettingsEntry is a searchable Settings page for Search Everywhere.
type seSettingsEntry struct {
	pageID   string
	title    string
	enTitle  string
	path     string
	keywords []string
}

func (w *workbench) seSettingsCatalog(tr locales.Messages, hasProject bool) []seSettingsEntry {
	en := locales.In("en")
	localTree := settingsSections(tr, "", hasProject, w.fileIconThemes.Get(), w.actions)
	enTree := settingsSections(en, "", hasProject, w.fileIconThemes.Get(), w.actions)
	enByID := make(map[string]string, 128)
	var collectEn func(items []base.TreeItem)
	collectEn = func(items []base.TreeItem) {
		for _, item := range items {
			enByID[item.ID] = item.Label
			collectEn(item.Children)
		}
	}
	collectEn(enTree)

	extraKeywords := map[string][]string{
		appearanceSettingsPage:        {"theme", "dark", "light", "islands", "ui", "外观", "主题"},
		editorColorSchemeSettingsPage: {"theme", "color", "scheme", "syntax", "配色", "主题"},
		fileIconThemesPage:            {"plugins", "plugin", "marketplace", "icons", "extension", "插件", "图标"},
		"editor":                      {"editor", "text", "code", "编辑器"},
		editorFontPage:                {"font", "ligatures", "size", "字体"},
		editorTabsSettingsPage:        {"tabs", "tab", "标签页"},
		keymapSettingsPage:            {"keymap", "shortcut", "shortcuts", "hotkeys", "按键映射", "快捷键"},
		terminalSettingsPage:          {"terminal", "shell", "zsh", "bash", "终端"},
		languageServersSettingsPage:   {"lsp", "language server", "gopls", "pyright", "语言服务器"},
		goSettingsPage:                {"go", "golang", "sdk", "goroot"},
		pythonSettingsPage:            {"python", "venv", "interpreter"},
		gitSettingsPage:               {"git", "vcs", "version control"},
		vimSettingsPage:               {"vim", "ideavim"},
		fileTypesSettingsPage:         {"file types", "associations", "文件类型"},
		fileEncodingsSettingsPage:     {"encoding", "utf-8", "编码"},
		notificationSettingsPage:      {"notifications", "alerts", "通知"},
		proxySettingsPage:             {"proxy", "http", "network", "socks", "pac", "代理"},
		settingsSyncPage:              {"settings sync", "sync", "backup", "git", "设置同步", "同步"},
		projectTrustPage:              {"project trust", "trust", "security", "restricted", "项目信任", "信任", "安全"},
		languageSettingsPage:          {"language", "locale", "chinese", "english", "语言"},
	}

	var out []seSettingsEntry
	seen := make(map[string]bool, 128)
	var walk func(items []base.TreeItem, parents []string)
	walk = func(items []base.TreeItem, parents []string) {
		for _, item := range items {
			if !seen[item.ID] {
				seen[item.ID] = true
				enTitle := enByID[item.ID]
				if enTitle == "" {
					enTitle = item.Label
				}
				kws := append([]string{item.ID, enTitle}, extraKeywords[item.ID]...)
				out = append(out, seSettingsEntry{
					pageID:   item.ID,
					title:    item.Label,
					enTitle:  enTitle,
					path:     strings.Join(parents, " | "),
					keywords: kws,
				})
			}
			if len(item.Children) > 0 {
				nextParents := append(slices.Clone(parents), item.Label)
				walk(item.Children, nextParents)
			}
		}
	}
	walk(localTree, nil)
	return out
}

// seSymbolKind classifies workspace symbols for icons & filtering.
type seSymbolKind uint8

const (
	seSymbolClass seSymbolKind = iota + 1
	seSymbolInterface
	seSymbolFunction
	seSymbolMethod
	seSymbolField
	seSymbolVariable
	seSymbolConstant
)

func (k seSymbolKind) isType() bool {
	return k == seSymbolClass || k == seSymbolInterface
}

func (k seSymbolKind) icon() icons.Name {
	switch k {
	case seSymbolClass:
		return icons.Class
	case seSymbolInterface:
		return icons.Interface
	case seSymbolFunction:
		return icons.Function
	case seSymbolMethod:
		return icons.Method
	case seSymbolField:
		return icons.Field
	case seSymbolVariable, seSymbolConstant:
		return icons.Variable
	default:
		return icons.Function
	}
}

type seWorkspaceSymbol struct {
	name      string
	container string
	kind      seSymbolKind
	path      string
	display   string // relative path or external library label
	pos       editor.Position
	external  bool
}

// seExtractFileSymbols extracts classes, types, functions, methods, fields, constants,
// and variables from source code in Go and major languages (Python, Java, TS/JS, Rust,
// C/C++, Kotlin, Swift, C#, PHP, Ruby, Dart, Zig, Scala).
func seExtractFileSymbols(relPath, displayPath, source string, external bool) []seWorkspaceSymbol {
	ext := strings.ToLower(filepath.Ext(relPath))
	if ext == ".go" {
		return seExtractGoSymbols(relPath, displayPath, source, external)
	}
	switch ext {
	case ".py", ".pyi":
		return seScanPythonSymbols(relPath, displayPath, source, external)
	case ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs":
		return seScanTSSymbols(relPath, displayPath, source, external)
	case ".java", ".kt", ".kts", ".scala", ".cs":
		return seScanJVMSymbols(relPath, displayPath, source, external)
	case ".rs":
		return seScanRustSymbols(relPath, displayPath, source, external)
	case ".c", ".h", ".cc", ".cpp", ".cxx", ".hpp", ".hh", ".swift", ".dart", ".php", ".rb", ".zig":
		return seScanGenericSymbols(relPath, displayPath, source, ext, external)
	default:
		return nil
	}
}

func seExtractGoSymbols(relPath, displayPath, source string, external bool) []seWorkspaceSymbol {
	outline := workspace.Outline("go", source)
	var out []seWorkspaceSymbol
	var walk func(syms []workspace.Symbol, container string)
	walk = func(syms []workspace.Symbol, container string) {
		for _, s := range syms {
			var kind seSymbolKind
			switch s.Kind {
			case workspace.SymbolType:
				kind = seSymbolClass
			case workspace.SymbolFunction:
				kind = seSymbolFunction
			case workspace.SymbolMethod:
				kind = seSymbolMethod
			case workspace.SymbolField:
				kind = seSymbolField
			case workspace.SymbolConstant:
				kind = seSymbolConstant
			case workspace.SymbolVariable:
				kind = seSymbolVariable
			default:
				continue
			}
			at := s.NameAt
			if at.Line == 0 && at.Column == 0 {
				at = s.Start
			}
			out = append(out, seWorkspaceSymbol{
				name:      s.Name,
				container: container,
				kind:      kind,
				path:      relPath,
				display:   displayPath,
				pos:       editor.Position(at),
				external:  external,
			})
			if len(s.Children) > 0 {
				walk(s.Children, s.Name)
			}
		}
	}
	walk(outline.Symbols, "")
	return out
}

var (
	rePyClass = regexp.MustCompile(`^(\s*)class\s+([A-Za-z_][A-Za-z0-9_]*)`)
	rePyDef   = regexp.MustCompile(`^(\s*)(?:async\s+)?def\s+([A-Za-z_][A-Za-z0-9_]*)`)
	rePyConst = regexp.MustCompile(`^([A-Z][A-Z0-9_]{2,})\s*(?::[^=]+)?=`)

	reTSType = regexp.MustCompile(`^\s*(?:export\s+)?(?:default\s+)?(?:declare\s+)?(?:abstract\s+)?(class|interface|type|enum)\s+([A-Za-z_$][A-Za-z0-9_$]*)`)
	reTSFunc = regexp.MustCompile(`^\s*(?:export\s+)?(?:default\s+)?(?:declare\s+)?(?:async\s+)?function\s*\*?\s+([A-Za-z_$][A-Za-z0-9_$]*)`)
	reTSVar  = regexp.MustCompile(`^\s*(?:export\s+)?(?:const|let|var)\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*(?::[^=]+)?=\s*(?:async\s*)?(?:\(|[A-Za-z_$][A-Za-z0-9_$]*\s*=>)`)

	reJVMType = regexp.MustCompile(`^\s*(?:(?:public|private|protected|internal|abstract|final|static|sealed|open|data|enum|value|partial|record)\s+)*(class|interface|enum|record|object|trait|struct)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reJVMFunc = regexp.MustCompile(`^\s*(?:(?:public|private|protected|internal|abstract|final|static|override|suspend|synchronized|inline|virtual|async)\s+)*(?:fun\s+|def\s+|(?:[A-Za-z0-9_<>\[\].,?]+\s+))([A-Za-z_][A-Za-z0-9_]*)\s*\(`)

	reRustType = regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?(struct|enum|trait|type|union)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reRustImpl = regexp.MustCompile(`^\s*impl(?:<[^>]*>)?\s+(?:[A-Za-z0-9_:<>]+\s+for\s+)?([A-Za-z_][A-Za-z0-9_]*)`)
	reRustFn   = regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?(?:async\s+)?(?:unsafe\s+)?(?:const\s+)?(?:extern\s+"[^"]*"\s+)?fn\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reRustCon  = regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?(const|static)\s+([A-Za-z_][A-Za-z0-9_]*)`)

	reGenType = regexp.MustCompile(`^\s*(?:(?:public|private|protected|internal|open|final|abstract|typedef|template\s*<[^>]*>)\s+)*(class|struct|interface|protocol|enum|union|module)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reGenFn   = regexp.MustCompile(`^\s*(?:(?:pub|public|private|protected|static|async|inline|virtual|extern|override)\s+)*(?:func|fn|function|def)\s+([A-Za-z_][A-Za-z0-9_]*)`)
)

func seScanPythonSymbols(relPath, displayPath, source string, external bool) []seWorkspaceSymbol {
	var out []seWorkspaceSymbol
	var curClass string
	curIndent := -1
	for lineNo, line := range strings.Split(source, "\n") {
		if m := rePyClass.FindStringSubmatchIndex(line); m != nil {
			indent := m[3] - m[2]
			name := line[m[4]:m[5]]
			curClass, curIndent = name, indent
			out = append(out, seWorkspaceSymbol{name: name, kind: seSymbolClass, path: relPath, display: displayPath, pos: editor.Position{Line: lineNo, Column: m[4]}, external: external})
			continue
		}
		if m := rePyDef.FindStringSubmatchIndex(line); m != nil {
			indent := m[3] - m[2]
			name := line[m[4]:m[5]]
			container := ""
			kind := seSymbolFunction
			if curClass != "" && indent > curIndent {
				container = curClass
				kind = seSymbolMethod
			} else if indent <= curIndent {
				curClass, curIndent = "", -1
			}
			out = append(out, seWorkspaceSymbol{name: name, container: container, kind: kind, path: relPath, display: displayPath, pos: editor.Position{Line: lineNo, Column: m[4]}, external: external})
			continue
		}
		if m := rePyConst.FindStringSubmatchIndex(line); m != nil {
			name := line[m[2]:m[3]]
			out = append(out, seWorkspaceSymbol{name: name, kind: seSymbolConstant, path: relPath, display: displayPath, pos: editor.Position{Line: lineNo, Column: m[2]}, external: external})
		}
	}
	return out
}

func seScanTSSymbols(relPath, displayPath, source string, external bool) []seWorkspaceSymbol {
	var out []seWorkspaceSymbol
	for lineNo, line := range strings.Split(source, "\n") {
		if m := reTSType.FindStringSubmatchIndex(line); m != nil {
			kw, name := line[m[2]:m[3]], line[m[4]:m[5]]
			kind := seSymbolClass
			if kw == "interface" {
				kind = seSymbolInterface
			}
			out = append(out, seWorkspaceSymbol{name: name, kind: kind, path: relPath, display: displayPath, pos: editor.Position{Line: lineNo, Column: m[4]}, external: external})
			continue
		}
		if m := reTSFunc.FindStringSubmatchIndex(line); m != nil {
			name := line[m[2]:m[3]]
			out = append(out, seWorkspaceSymbol{name: name, kind: seSymbolFunction, path: relPath, display: displayPath, pos: editor.Position{Line: lineNo, Column: m[2]}, external: external})
			continue
		}
		if m := reTSVar.FindStringSubmatchIndex(line); m != nil {
			name := line[m[2]:m[3]]
			out = append(out, seWorkspaceSymbol{name: name, kind: seSymbolFunction, path: relPath, display: displayPath, pos: editor.Position{Line: lineNo, Column: m[2]}, external: external})
		}
	}
	return out
}

func seScanJVMSymbols(relPath, displayPath, source string, external bool) []seWorkspaceSymbol {
	var out []seWorkspaceSymbol
	var curClass string
	for lineNo, line := range strings.Split(source, "\n") {
		if m := reJVMType.FindStringSubmatchIndex(line); m != nil {
			kw, name := line[m[2]:m[3]], line[m[4]:m[5]]
			kind := seSymbolClass
			if kw == "interface" || kw == "trait" {
				kind = seSymbolInterface
			}
			curClass = name
			out = append(out, seWorkspaceSymbol{name: name, kind: kind, path: relPath, display: displayPath, pos: editor.Position{Line: lineNo, Column: m[4]}, external: external})
			continue
		}
		if m := reJVMFunc.FindStringSubmatchIndex(line); m != nil {
			name := line[m[2]:m[3]]
			switch name {
			case "if", "for", "while", "switch", "catch", "return", "new", "throw", "synchronized", "when":
				continue
			}
			kind := seSymbolFunction
			if curClass != "" {
				kind = seSymbolMethod
			}
			out = append(out, seWorkspaceSymbol{name: name, container: curClass, kind: kind, path: relPath, display: displayPath, pos: editor.Position{Line: lineNo, Column: m[2]}, external: external})
		}
	}
	return out
}

func seScanRustSymbols(relPath, displayPath, source string, external bool) []seWorkspaceSymbol {
	var out []seWorkspaceSymbol
	var curImpl string
	for lineNo, line := range strings.Split(source, "\n") {
		if m := reRustImpl.FindStringSubmatchIndex(line); m != nil {
			curImpl = line[m[2]:m[3]]
			continue
		}
		if strings.HasPrefix(line, "}") {
			curImpl = ""
		}
		if m := reRustType.FindStringSubmatchIndex(line); m != nil {
			kw, name := line[m[2]:m[3]], line[m[4]:m[5]]
			kind := seSymbolClass
			if kw == "trait" {
				kind = seSymbolInterface
			}
			out = append(out, seWorkspaceSymbol{name: name, kind: kind, path: relPath, display: displayPath, pos: editor.Position{Line: lineNo, Column: m[4]}, external: external})
			continue
		}
		if m := reRustFn.FindStringSubmatchIndex(line); m != nil {
			name := line[m[2]:m[3]]
			kind := seSymbolFunction
			container := ""
			if curImpl != "" && strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
				kind = seSymbolMethod
				container = curImpl
			}
			out = append(out, seWorkspaceSymbol{name: name, container: container, kind: kind, path: relPath, display: displayPath, pos: editor.Position{Line: lineNo, Column: m[2]}, external: external})
			continue
		}
		if m := reRustCon.FindStringSubmatchIndex(line); m != nil {
			name := line[m[4]:m[5]]
			out = append(out, seWorkspaceSymbol{name: name, kind: seSymbolConstant, path: relPath, display: displayPath, pos: editor.Position{Line: lineNo, Column: m[4]}, external: external})
		}
	}
	return out
}

func seScanGenericSymbols(relPath, displayPath, source, ext string, external bool) []seWorkspaceSymbol {
	var out []seWorkspaceSymbol
	for lineNo, line := range strings.Split(source, "\n") {
		if m := reGenType.FindStringSubmatchIndex(line); m != nil {
			kw, name := line[m[2]:m[3]], line[m[4]:m[5]]
			kind := seSymbolClass
			if kw == "interface" || kw == "protocol" {
				kind = seSymbolInterface
			}
			out = append(out, seWorkspaceSymbol{name: name, kind: kind, path: relPath, display: displayPath, pos: editor.Position{Line: lineNo, Column: m[4]}, external: external})
			continue
		}
		if m := reGenFn.FindStringSubmatchIndex(line); m != nil {
			name := line[m[2]:m[3]]
			out = append(out, seWorkspaceSymbol{name: name, kind: seSymbolFunction, path: relPath, display: displayPath, pos: editor.Position{Line: lineNo, Column: m[2]}, external: external})
		}
	}
	return out
}

// seExternalFileEntry represents a file discovered under External Libraries or Scratches.
type seExternalFileEntry struct {
	absPath string
	display string // e.g. "std/fmt/print.go" or "External Library/..."
}

func seScanExternalFiles(ctx context.Context, roots []string, limit int) []seExternalFileEntry {
	if len(roots) == 0 || limit <= 0 {
		return nil
	}
	var out []seExternalFileEntry
	seen := make(map[string]bool)
	for _, root := range roots {
		if ctx.Err() != nil || len(out) >= limit {
			break
		}
		cleanRoot := filepath.Clean(root)
		rootBase := filepath.Base(cleanRoot)
		_ = filepath.WalkDir(cleanRoot, func(path string, d fs.DirEntry, err error) error {
			if ctx.Err() != nil || len(out) >= limit {
				return fs.SkipAll
			}
			if err != nil {
				return nil
			}
			name := d.Name()
			if d.IsDir() {
				if name == ".git" || name == "node_modules" || name == "__pycache__" || name == ".idea" || name == "testdata" {
					return fs.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() || seen[path] {
				return nil
			}
			seen[path] = true
			rel, relErr := filepath.Rel(cleanRoot, path)
			if relErr != nil {
				rel = name
			}
			display := filepath.ToSlash(filepath.Join(rootBase, rel))
			out = append(out, seExternalFileEntry{absPath: path, display: display})
			return nil
		})
	}
	return out
}

func isTestFilePath(rel string) bool {
	base := strings.ToLower(filepath.Base(rel))
	slash := strings.ToLower(filepath.ToSlash(rel))
	return strings.HasSuffix(base, "_test.go") ||
		strings.HasPrefix(base, "test_") ||
		strings.HasSuffix(base, "_test.py") ||
		strings.Contains(base, ".test.") ||
		strings.Contains(base, ".spec.") ||
		strings.HasSuffix(base, "test.java") ||
		strings.HasSuffix(base, "tests.java") ||
		strings.HasSuffix(base, "test.kt") ||
		strings.Contains(slash, "/test/") ||
		strings.Contains(slash, "/tests/") ||
		strings.Contains(slash, "/__tests__/")
}

func seFileTypeKey(rel string) string {
	ext := strings.ToLower(filepath.Ext(rel))
	switch ext {
	case ".go":
		return "go"
	case ".py", ".pyi":
		return "python"
	case ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs":
		return "js"
	case ".java", ".kt", ".kts", ".scala":
		return "jvm"
	case ".rs":
		return "rust"
	case ".c", ".h", ".cc", ".cpp", ".cxx", ".hpp":
		return "cpp"
	case ".md", ".mdx", ".txt":
		return "docs"
	case ".json", ".yaml", ".yml", ".toml", ".xml", ".ini":
		return "config"
	default:
		return "other"
	}
}

func seReadFileForIndex(root *workspace.Folder, rel string, overlays map[string]string) (string, bool) {
	if text, ok := overlays[rel]; ok {
		return text, true
	}
	full := filepath.Join(root.Path, filepath.FromSlash(rel))
	info, err := os.Stat(full)
	if err != nil || info.IsDir() || info.Size() > 512*1024 {
		return "", false
	}
	raw, err := os.ReadFile(full)
	if err != nil {
		return "", false
	}
	return string(raw), true
}

func seReadAbsFileForIndex(absPath string) (string, bool) {
	info, err := os.Stat(absPath)
	if err != nil || info.IsDir() || info.Size() > 512*1024 {
		return "", false
	}
	raw, err := os.ReadFile(absPath)
	if err != nil {
		return "", false
	}
	return string(raw), true
}

func seSortScored[T any](items []struct {
	item  T
	score int
	name  string
}) []T {
	slices.SortStableFunc(items, func(a, b struct {
		item  T
		score int
		name  string
	}) int {
		if a.score != b.score {
			return cmp.Compare(b.score, a.score)
		}
		if len(a.name) != len(b.name) {
			return cmp.Compare(len(a.name), len(b.name))
		}
		return strings.Compare(a.name, b.name)
	})
	out := make([]T, len(items))
	for i, s := range items {
		out[i] = s.item
	}
	return out
}
