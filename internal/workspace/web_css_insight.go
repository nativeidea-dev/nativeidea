package workspace

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// WebColorRGBA represents a resolved sRGB color with alpha [0..1].
type WebColorRGBA struct {
	R, G, B uint8
	Alpha   float32
}

// HexString returns a canonical #RRGGBB (or #RRGGBBAA when Alpha < 1) representation.
func (c WebColorRGBA) HexString() string {
	if c.Alpha < 0.999 {
		a := uint8(math.Round(float64(max(float32(0), min(float32(1), c.Alpha))) * 255))
		return fmt.Sprintf("#%02x%02x%02x%02x", c.R, c.G, c.B, a)
	}
	return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
}

// CSSCustomProperty describes a `--custom-prop: value;` declaration discovered across the project.
type CSSCustomProperty struct {
	Name       string
	RawValue   string
	Resolved   string
	Color      WebColorRGBA
	HasColor   bool
	FilePath   string
	Line       int
}

// WebColorOccurrence identifies a color preview swatch in source code (CSS var(), Tailwind class, or styled-components literal).
type WebColorOccurrence struct {
	Start int // byte offset start
	End   int // byte offset end
	Line  int // 0-based line
	Label string
	Color WebColorRGBA
	Kind  string // "css-var", "tailwind", "styled-css"
}

// StyledCSSDiagnostic represents a diagnostic found inside a styled-components or emotion template literal.
type StyledCSSDiagnostic struct {
	StartLine int
	StartCol  int
	EndLine   int
	EndCol    int
	Severity  string // "error" or "warning"
	Code      string
	Message   string
}

// StyledCSSCompletion represents a CSS completion candidate inside a styled-components/emotion template literal or CSS var().
type StyledCSSCompletion struct {
	Label      string
	InsertText string
	Detail     string
	Kind       string // "property", "value", "color", "variable"
	HasColor   bool
	Color      WebColorRGBA
}

var (
	cssVarDeclRe    = regexp.MustCompile(`(?m)(--[A-Za-z0-9_-]+)\s*:\s*([^;{}\r\n]+)`)
	cssVarUseRe     = regexp.MustCompile(`var\(\s*(--[A-Za-z0-9_-]+)(?:\s*,\s*([^)]+))?\)`)
	styledTagRe     = regexp.MustCompile(`(?s)(?:styled\.[A-Za-z0-9_$]+|styled\s*\([^)]*\)|css|createGlobalStyle|keyframes)\s*` + "`" + `([^` + "`" + `]*)` + "`")
	tailwindClassRe = regexp.MustCompile(`\b(?:[a-z0-9-]+:)*(?:bg|text|border|ring|outline|fill|stroke|from|via|to|accent|caret|decoration|divide|shadow|placeholder)-(?:\[[^\]]+\]|[a-z]+(?:-[0-9]{2,3})?)(?:/[0-9]{1,3})?\b`)
)

// ScanProjectCSSCustomProperties walks CSS/SCSS/Less/Vue/HTML/TSX files under projectRoot (bounded)
// and returns all project-wide CSS custom properties with resolved values and colors.
func ScanProjectCSSCustomProperties(projectRoot string) map[string]CSSCustomProperty {
	if projectRoot == "" {
		return nil
	}
	files := make(map[string]string)
	count := 0
	_ = filepath.WalkDir(projectRoot, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "node_modules" || name == "dist" || name == "build" || name == ".next" || name == ".nuxt" {
				return filepath.SkipDir
			}
			return nil
		}
		if count >= 400 {
			return filepath.SkipAll
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		switch ext {
		case ".css", ".scss", ".sass", ".less", ".vue", ".svelte", ".html", ".ts", ".tsx", ".js", ".jsx":
			info, statErr := d.Info()
			if statErr != nil || info.Size() > 512*1024 {
				return nil
			}
			data, readErr := os.ReadFile(p)
			if readErr != nil {
				return nil
			}
			if !strings.Contains(string(data), "--") {
				return nil
			}
			rel, relErr := filepath.Rel(projectRoot, p)
			if relErr == nil {
				files[filepath.ToSlash(rel)] = string(data)
				count++
			}
		}
		return nil
	})
	return ScanCSSCustomProperties(files)
}

// ScanCSSCustomProperties extracts and resolves all CSS `--custom-property: value` declarations from files.
func ScanCSSCustomProperties(files map[string]string) map[string]CSSCustomProperty {
	props := make(map[string]CSSCustomProperty)
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	slices.Sort(paths)

	for _, relPath := range paths {
		src := files[relPath]
		matches := cssVarDeclRe.FindAllStringSubmatchIndex(src, -1)
		for _, m := range matches {
			name := src[m[2]:m[3]]
			val := strings.TrimSpace(src[m[4]:m[5]])
			if val == "" {
				continue
			}
			line := strings.Count(src[:m[0]], "\n")
			// Prefer CSS files over JS/TS files when duplicates exist.
			if existing, exists := props[name]; exists {
				if strings.HasSuffix(existing.FilePath, ".css") && !strings.HasSuffix(relPath, ".css") {
					continue
				}
			}
			props[name] = CSSCustomProperty{
				Name:     name,
				RawValue: val,
				Resolved: val,
				FilePath: relPath,
				Line:     line,
			}
		}
	}

	// Resolve nested var(--other) references with cycle protection.
	var resolveVal func(val string, depth int) string
	resolveVal = func(val string, depth int) string {
		if depth > 8 || !strings.Contains(val, "var(") {
			return strings.TrimSpace(val)
		}
		return cssVarUseRe.ReplaceAllStringFunc(val, func(expr string) string {
			sub := cssVarUseRe.FindStringSubmatch(expr)
			if len(sub) < 2 {
				return expr
			}
			if target, ok := props[sub[1]]; ok {
				return resolveVal(target.RawValue, depth+1)
			}
			if len(sub) >= 3 && strings.TrimSpace(sub[2]) != "" {
				return resolveVal(strings.TrimSpace(sub[2]), depth+1)
			}
			return expr
		})
	}

	for name, prop := range props {
		resolved := resolveVal(prop.RawValue, 0)
		prop.Resolved = resolved
		if col, ok := ParseWebCSSColor(resolved); ok {
			prop.Color = col
			prop.HasColor = true
		}
		props[name] = prop
	}
	return props
}

// ParseWebCSSColor parses #hex, rgb/rgba(), hsl/hsla(), or common named CSS colors.
func ParseWebCSSColor(raw string) (WebColorRGBA, bool) {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return WebColorRGBA{}, false
	}
	if strings.HasPrefix(s, "#") {
		return parseHexColor(s[1:])
	}
	if strings.HasPrefix(s, "rgb(") || strings.HasPrefix(s, "rgba(") ||
		strings.HasPrefix(s, "hsl(") || strings.HasPrefix(s, "hsla(") {
		open := strings.IndexByte(s, '(')
		close := strings.LastIndexByte(s, ')')
		if open > 0 && close > open {
			return parseFunctionalColor(s[:open], s[open+1:close])
		}
	}
	switch s {
	case "white":
		return WebColorRGBA{255, 255, 255, 1}, true
	case "black":
		return WebColorRGBA{0, 0, 0, 1}, true
	case "red":
		return WebColorRGBA{255, 0, 0, 1}, true
	case "green":
		return WebColorRGBA{0, 128, 0, 1}, true
	case "blue":
		return WebColorRGBA{0, 0, 255, 1}, true
	case "yellow":
		return WebColorRGBA{255, 255, 0, 1}, true
	case "cyan", "aqua":
		return WebColorRGBA{0, 255, 255, 1}, true
	case "magenta", "fuchsia":
		return WebColorRGBA{255, 0, 255, 1}, true
	case "orange":
		return WebColorRGBA{255, 165, 0, 1}, true
	case "purple":
		return WebColorRGBA{128, 0, 128, 1}, true
	case "rebeccapurple":
		return WebColorRGBA{0x66, 0x33, 0x99, 1}, true
	case "gray", "grey":
		return WebColorRGBA{128, 128, 128, 1}, true
	case "transparent":
		return WebColorRGBA{0, 0, 0, 0}, true
	}
	return WebColorRGBA{}, false
}

func parseHexColor(hexStr string) (WebColorRGBA, bool) {
	if len(hexStr) == 3 || len(hexStr) == 4 {
		var b strings.Builder
		for i := range len(hexStr) {
			b.WriteByte(hexStr[i])
			b.WriteByte(hexStr[i])
		}
		hexStr = b.String()
	}
	if len(hexStr) != 6 && len(hexStr) != 8 {
		return WebColorRGBA{}, false
	}
	v, err := strconv.ParseUint(hexStr, 16, 32)
	if err != nil {
		return WebColorRGBA{}, false
	}
	if len(hexStr) == 6 {
		return WebColorRGBA{
			R:     uint8((v >> 16) & 0xff),
			G:     uint8((v >> 8) & 0xff),
			B:     uint8(v & 0xff),
			Alpha: 1,
		}, true
	}
	return WebColorRGBA{
		R:     uint8((v >> 24) & 0xff),
		G:     uint8((v >> 16) & 0xff),
		B:     uint8((v >> 8) & 0xff),
		Alpha: float32(v&0xff) / 255,
	}, true
}

func parseFunctionalColor(fn, body string) (WebColorRGBA, bool) {
	fields := strings.FieldsFunc(body, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\r' || r == '\n' || r == ',' || r == '/'
	})
	if len(fields) < 3 || len(fields) > 4 {
		return WebColorRGBA{}, false
	}
	var vals [4]float64
	for i, field := range fields {
		num, pct := strings.CutSuffix(field, "%")
		num = strings.TrimSuffix(num, "deg")
		f, err := strconv.ParseFloat(num, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return WebColorRGBA{}, false
		}
		if pct {
			f /= 100
		} else if i < 3 && strings.HasPrefix(fn, "rgb") {
			f /= 255
		}
		vals[i] = f
	}
	alpha := float32(1)
	if len(fields) == 4 {
		alpha = float32(max(0.0, min(1.0, vals[3])))
	}
	r, g, b := vals[0], vals[1], vals[2]
	if strings.HasPrefix(fn, "hsl") {
		h := math.Mod(r, 360) / 30
		if h < 0 {
			h += 12
		}
		s := max(0.0, min(1.0, g))
		l := max(0.0, min(1.0, b))
		channel := func(n float64) float64 {
			k := math.Mod(n+h, 12)
			return l - s*min(l, 1-l)*max(-1.0, min(k-3, 9-k, 1.0))
		}
		r, g, b = channel(0), channel(8), channel(4)
	}
	toByte := func(v float64) uint8 { return uint8(math.Round(max(0.0, min(1.0, v)) * 255)) }
	return WebColorRGBA{R: toByte(r), G: toByte(g), B: toByte(b), Alpha: alpha}, true
}

// ResolveTailwindColorClass resolves a Tailwind CSS color utility token such as
// "bg-blue-500", "text-emerald-400", "hover:border-rose-600/50", or "bg-[#1a2b3c]".
func ResolveTailwindColorClass(classToken string) (WebColorRGBA, bool) {
	token := strings.TrimSpace(classToken)
	if token == "" {
		return WebColorRGBA{}, false
	}
	// Strip state/responsive variant prefixes like hover:, dark:, md:focus:
	if lastColon := strings.LastIndexByte(token, ':'); lastColon >= 0 {
		token = token[lastColon+1:]
	}
	token = strings.TrimPrefix(token, "!")

	// Extract optional opacity modifier `/50` or `/[0.4]`
	alpha := float32(1)
	if slash := strings.LastIndexByte(token, '/'); slash >= 0 {
		opRaw := token[slash+1:]
		token = token[:slash]
		if strings.HasPrefix(opRaw, "[") && strings.HasSuffix(opRaw, "]") {
			if f, err := strconv.ParseFloat(opRaw[1:len(opRaw)-1], 64); err == nil {
				alpha = float32(max(0.0, min(1.0, f)))
			}
		} else if pct, err := strconv.Atoi(opRaw); err == nil && pct >= 0 && pct <= 100 {
			alpha = float32(pct) / 100
		}
	}

	prefixes := []string{
		"bg-", "text-", "border-", "ring-", "outline-", "fill-", "stroke-",
		"from-", "via-", "to-", "accent-", "caret-", "decoration-", "divide-",
		"shadow-", "placeholder-",
	}
	colorSpec := ""
	for _, p := range prefixes {
		if rest, ok := strings.CutPrefix(token, p); ok {
			colorSpec = rest
			break
		}
	}
	if colorSpec == "" {
		return WebColorRGBA{}, false
	}
	if strings.HasPrefix(colorSpec, "[") && strings.HasSuffix(colorSpec, "]") {
		col, ok := ParseWebCSSColor(colorSpec[1 : len(colorSpec)-1])
		if ok {
			col.Alpha *= alpha
		}
		return col, ok
	}
	if colorSpec == "white" {
		return WebColorRGBA{255, 255, 255, alpha}, true
	}
	if colorSpec == "black" {
		return WebColorRGBA{0, 0, 0, alpha}, true
	}
	if colorSpec == "transparent" {
		return WebColorRGBA{0, 0, 0, 0}, true
	}
	if hex, ok := tailwindColorPalette[colorSpec]; ok {
		col, ok := parseHexColor(hex)
		if ok {
			col.Alpha *= alpha
		}
		return col, ok
	}
	return WebColorRGBA{}, false
}

// FindWebColorOccurrences scans source for CSS `var(--...)` color references,
// Tailwind CSS color utility classes, and colors inside styled-components / emotion literals.
func FindWebColorOccurrences(language, source string, cssVars map[string]CSSCustomProperty) []WebColorOccurrence {
	var out []WebColorOccurrence
	lang := strings.ToLower(strings.TrimSpace(language))

	// 1. CSS var(--...) color usages
	for _, m := range cssVarUseRe.FindAllStringSubmatchIndex(source, -1) {
		name := source[m[2]:m[3]]
		var col WebColorRGBA
		var ok bool
		if prop, exists := cssVars[name]; exists && prop.HasColor {
			col, ok = prop.Color, true
		} else if m[4] >= 0 && m[5] > m[4] {
			col, ok = ParseWebCSSColor(source[m[4]:m[5]])
		}
		if ok {
			out = append(out, WebColorOccurrence{
				Start: m[0],
				End:   m[1],
				Line:  strings.Count(source[:m[0]], "\n"),
				Label: source[m[0]:m[1]] + " (" + col.HexString() + ")",
				Color: col,
				Kind:  "css-var",
			})
		}
	}

	// 2. Tailwind CSS utility class color swatches in HTML/JSX/TSX/JS/TS/Vue/Svelte
	switch lang {
	case "html", "vue", "svelte", "astro", "javascript", "javascriptreact", "typescript", "typescriptreact":
		for _, m := range tailwindClassRe.FindAllStringIndex(source, -1) {
			token := source[m[0]:m[1]]
			if col, ok := ResolveTailwindColorClass(token); ok {
				out = append(out, WebColorOccurrence{
					Start: m[0],
					End:   m[1],
					Line:  strings.Count(source[:m[0]], "\n"),
					Label: token + " (" + col.HexString() + ")",
					Color: col,
					Kind:  "tailwind",
				})
			}
		}
	}

	// 3. Direct hex/rgb/hsl colors inside styled-components / emotion template literals
	switch lang {
	case "javascript", "javascriptreact", "typescript", "typescriptreact":
		hexRe := regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b`)
		for _, m := range styledTagRe.FindAllStringSubmatchIndex(source, -1) {
			bodyStart, bodyEnd := m[2], m[3]
			body := source[bodyStart:bodyEnd]
			for _, hm := range hexRe.FindAllStringIndex(body, -1) {
				raw := body[hm[0]:hm[1]]
				if col, ok := ParseWebCSSColor(raw); ok {
					absStart := bodyStart + hm[0]
					absEnd := bodyStart + hm[1]
					out = append(out, WebColorOccurrence{
						Start: absStart,
						End:   absEnd,
						Line:  strings.Count(source[:absStart], "\n"),
						Label: raw,
						Color: col,
						Kind:  "styled-css",
					})
				}
			}
		}
	}

	sort.SliceStable(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out
}

// CSSVarCompletions returns completion candidates for project CSS custom properties
// matching prefix (e.g. "--" or "--pri").
func CSSVarCompletions(cssVars map[string]CSSCustomProperty, prefix string, wrapInVar bool) []StyledCSSCompletion {
	lower := strings.ToLower(strings.TrimSpace(prefix))
	var out []StyledCSSCompletion
	for _, prop := range cssVars {
		if lower != "" && !strings.Contains(strings.ToLower(prop.Name), lower) {
			continue
		}
		insert := prop.Name
		if wrapInVar {
			insert = "var(" + prop.Name + ")"
		}
		detail := prop.Resolved
		if prop.FilePath != "" {
			detail = prop.Resolved + "  (" + filepath.Base(prop.FilePath) + ")"
		}
		kind := "variable"
		if prop.HasColor {
			kind = "color"
		}
		out = append(out, StyledCSSCompletion{
			Label:      prop.Name,
			InsertText: insert,
			Detail:     detail,
			Kind:       kind,
			HasColor:   prop.HasColor,
			Color:      prop.Color,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	return out
}

// TailwindColorCompletions returns Tailwind utility color class completions when
// the user is typing a Tailwind color prefix like `bg-blue`, `text-em`, etc.
func TailwindColorCompletions(query string) []StyledCSSCompletion {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil
	}
	var variantPrefix string
	if idx := strings.LastIndexByte(q, ':'); idx >= 0 {
		variantPrefix = q[:idx+1]
		q = q[idx+1:]
	}
	matchedPrefix := ""
	for _, p := range []string{"bg-", "text-", "border-", "ring-", "outline-", "fill-", "stroke-", "from-", "via-", "to-"} {
		if strings.HasPrefix(q, p) {
			matchedPrefix = p
			break
		}
	}
	if matchedPrefix == "" {
		return nil
	}
	rest := strings.TrimPrefix(q, matchedPrefix)
	var out []StyledCSSCompletion
	for name, hex := range tailwindColorPalette {
		if rest != "" && !strings.Contains(name, rest) {
			continue
		}
		col, ok := parseHexColor(hex)
		if !ok {
			continue
		}
		full := variantPrefix + matchedPrefix + name
		out = append(out, StyledCSSCompletion{
			Label:      full,
			InsertText: full,
			Detail:     "#" + hex,
			Kind:       "color",
			HasColor:   true,
			Color:      col,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	if len(out) > 40 {
		out = out[:40]
	}
	return out
}

// IsOffsetInsideStyledTemplate reports whether byte offset falls inside a
// `styled.tag`, `styled(Comp)`, `css`, `createGlobalStyle`, or `keyframes` template literal.
func IsOffsetInsideStyledTemplate(source string, offset int) (bodyStart, bodyEnd int, ok bool) {
	if offset < 0 || offset > len(source) {
		return 0, 0, false
	}
	for _, m := range styledTagRe.FindAllStringSubmatchIndex(source, -1) {
		if offset >= m[2] && offset <= m[3] {
			return m[2], m[3], true
		}
	}
	return 0, 0, false
}

// StyledCSSCompletionsAt returns CSS property, value, and CSS `var(--...)` completions
// when offset is inside a styled-components / emotion CSS template literal.
func StyledCSSCompletionsAt(source string, offset int, cssVars map[string]CSSCustomProperty) []StyledCSSCompletion {
	bodyStart, _, ok := IsOffsetInsideStyledTemplate(source, offset)
	if !ok {
		return nil
	}
	lineStart := strings.LastIndexByte(source[:offset], '\n') + 1
	if lineStart < bodyStart {
		lineStart = bodyStart
	}
	before := source[lineStart:offset]
	trimmed := strings.TrimSpace(before)

	// If inside var(--...) or typing --..., suggest CSS custom properties.
	if idx := strings.LastIndex(before, "var("); idx >= 0 && !strings.Contains(before[idx:], ")") {
		prefix := strings.TrimSpace(before[idx+4:])
		return CSSVarCompletions(cssVars, prefix, false)
	}
	if strings.Contains(trimmed, ":") {
		// Suggest values & var(--...) for the current CSS property.
		propName, valPrefix, _ := strings.Cut(trimmed, ":")
		propName = strings.ToLower(strings.TrimSpace(propName))
		valPrefix = strings.ToLower(strings.TrimSpace(valPrefix))
		var items []StyledCSSCompletion
		for _, v := range commonCSSPropertyValues[propName] {
			if valPrefix == "" || strings.HasPrefix(v, valPrefix) {
				items = append(items, StyledCSSCompletion{
					Label:      v,
					InsertText: v,
					Detail:     "CSS value",
					Kind:       "value",
				})
			}
		}
		if strings.HasPrefix(valPrefix, "--") || strings.HasPrefix(valPrefix, "var") || valPrefix == "" {
			items = append(items, CSSVarCompletions(cssVars, strings.TrimPrefix(valPrefix, "var("), true)...)
		}
		return items
	}

	// Suggest CSS property names.
	query := strings.ToLower(trimmed)
	var items []StyledCSSCompletion
	for _, prop := range commonCSSProperties {
		if query == "" || strings.Contains(prop, query) {
			items = append(items, StyledCSSCompletion{
				Label:      prop,
				InsertText: prop + ": ",
				Detail:     "CSS property",
				Kind:       "property",
			})
		}
	}
	return items
}

// DiagnoseStyledComponents inspects all `styled.*` / `css` / `createGlobalStyle` / `keyframes`
// template literals in a JS/TS file and reports CSS syntax and undefined `var(--...)` diagnostics.
func DiagnoseStyledComponents(source string, cssVars map[string]CSSCustomProperty) []StyledCSSDiagnostic {
	if !strings.Contains(source, "`") {
		return nil
	}
	matches := styledTagRe.FindAllStringSubmatchIndex(source, -1)
	if len(matches) == 0 {
		return nil
	}
	idx := IndexText(source)
	var diags []StyledCSSDiagnostic

	for _, m := range matches {
		bodyStart, bodyEnd := m[2], m[3]
		body := source[bodyStart:bodyEnd]
		// Strip ${...} JS interpolations (preserving newlines so line numbers stay exact).
		sanitized := maskTemplateInterpolations(body)

		// 1. Check brace balance inside the template literal.
		depth := 0
		for i := 0; i < len(sanitized); i++ {
			switch sanitized[i] {
			case '{':
				depth++
			case '}':
				depth--
				if depth < 0 {
					p := idx.Position(bodyStart + i)
					diags = append(diags, StyledCSSDiagnostic{
						StartLine: p.Line, StartCol: p.Column,
						EndLine: p.Line, EndCol: p.Column + 1,
						Severity: "error", Code: "css-unexpected-brace",
						Message: "Unexpected '}' in styled CSS template",
					})
					depth = 0
				}
			}
		}
		if depth > 0 {
			p := idx.Position(bodyEnd)
			diags = append(diags, StyledCSSDiagnostic{
				StartLine: p.Line, StartCol: max(0, p.Column-1),
				EndLine: p.Line, EndCol: p.Column,
				Severity: "error", Code: "css-unclosed-brace",
				Message: "Unclosed '{' in styled CSS template",
			})
		}

		// 2. Validate line-level CSS declarations (missing value / malformed property / unknown var()).
		lineOff := bodyStart
		for _, rawLine := range strings.Split(sanitized, "\n") {
			trimmed := strings.TrimSpace(rawLine)
			if trimmed != "" &&
				!strings.HasPrefix(trimmed, "//") &&
				!strings.HasPrefix(trimmed, "/*") &&
				!strings.HasPrefix(trimmed, "*") &&
				!strings.HasPrefix(trimmed, "@") &&
				!strings.HasPrefix(trimmed, "&") &&
				!strings.ContainsAny(trimmed, "{}") &&
				!strings.HasSuffix(trimmed, ",") {
				if !strings.Contains(trimmed, ":") && strings.HasSuffix(trimmed, ";") && !strings.HasPrefix(trimmed, "__EXPR__") {
					pStart := idx.Position(lineOff + len(leadingWhitespace(rawLine)))
					pEnd := idx.Position(lineOff + len(strings.TrimRight(rawLine, " \t\r")))
					diags = append(diags, StyledCSSDiagnostic{
						StartLine: pStart.Line, StartCol: pStart.Column,
						EndLine: pEnd.Line, EndCol: pEnd.Column,
						Severity: "error", Code: "css-missing-colon",
						Message: "CSS declaration is missing ':'",
					})
				} else if colon := strings.IndexByte(trimmed, ':'); colon > 0 {
					val := strings.TrimSpace(strings.TrimSuffix(trimmed[colon+1:], ";"))
					if val == "" {
						pStart := idx.Position(lineOff + len(leadingWhitespace(rawLine)))
						pEnd := idx.Position(lineOff + len(strings.TrimRight(rawLine, " \t\r")))
						diags = append(diags, StyledCSSDiagnostic{
							StartLine: pStart.Line, StartCol: pStart.Column,
							EndLine: pEnd.Line, EndCol: pEnd.Column,
							Severity: "warning", Code: "css-empty-value",
							Message: "CSS property value is empty",
						})
					}
				}
			}
			lineOff += len(rawLine) + 1
		}

		// 3. Warn on undefined CSS custom properties when project defines custom properties.
		if len(cssVars) > 0 {
			for _, vm := range cssVarUseRe.FindAllStringSubmatchIndex(body, -1) {
				varName := body[vm[2]:vm[3]]
				hasFallback := vm[4] >= 0 && vm[5] > vm[4]
				if _, ok := cssVars[varName]; !ok && !hasFallback {
					pStart := idx.Position(bodyStart + vm[2])
					pEnd := idx.Position(bodyStart + vm[3])
					diags = append(diags, StyledCSSDiagnostic{
						StartLine: pStart.Line, StartCol: pStart.Column,
						EndLine: pEnd.Line, EndCol: pEnd.Column,
						Severity: "warning", Code: "css-unknown-var",
						Message: fmt.Sprintf("Undefined CSS custom property '%s'", varName),
					})
				}
			}
		}
	}
	return diags
}

func maskTemplateInterpolations(body string) string {
	var b strings.Builder
	b.Grow(len(body))
	for i := 0; i < len(body); i++ {
		if body[i] == '$' && i+1 < len(body) && body[i+1] == '{' {
			depth := 1
			j := i + 2
			b.WriteString("__EXPR__")
			for j < len(body) && depth > 0 {
				if body[j] == '{' {
					depth++
				} else if body[j] == '}' {
					depth--
				} else if body[j] == '\n' {
					b.WriteByte('\n')
				}
				j++
			}
			i = j - 1
			continue
		}
		b.WriteByte(body[i])
	}
	return b.String()
}

var commonCSSProperties = []string{
	"align-items", "align-self", "animation", "aspect-ratio", "backdrop-filter",
	"background", "background-color", "background-image", "border", "border-bottom",
	"border-color", "border-left", "border-radius", "border-right", "border-top",
	"border-width", "bottom", "box-shadow", "box-sizing", "color", "column-gap",
	"cursor", "display", "fill", "filter", "flex", "flex-direction", "flex-grow",
	"flex-shrink", "flex-wrap", "font-family", "font-size", "font-weight", "gap",
	"grid-column", "grid-row", "grid-template-columns", "grid-template-rows",
	"height", "inset", "justify-content", "left", "letter-spacing", "line-height",
	"margin", "margin-bottom", "margin-left", "margin-right", "margin-top",
	"max-height", "max-width", "min-height", "min-width", "opacity", "outline",
	"overflow", "overflow-x", "overflow-y", "padding", "padding-bottom",
	"padding-left", "padding-right", "padding-top", "pointer-events", "position",
	"right", "row-gap", "stroke", "text-align", "text-decoration", "text-overflow",
	"text-transform", "top", "transform", "transition", "user-select", "visibility",
	"white-space", "width", "z-index",
}

var commonCSSPropertyValues = map[string][]string{
	"display":         {"flex", "inline-flex", "grid", "inline-grid", "block", "inline-block", "inline", "none", "contents"},
	"position":        {"relative", "absolute", "fixed", "sticky", "static"},
	"flex-direction":  {"row", "row-reverse", "column", "column-reverse"},
	"justify-content": {"flex-start", "flex-end", "center", "space-between", "space-around", "space-evenly"},
	"align-items":     {"stretch", "flex-start", "flex-end", "center", "baseline"},
	"overflow":        {"hidden", "auto", "scroll", "visible", "clip"},
	"cursor":          {"pointer", "default", "not-allowed", "grab", "text", "move"},
	"text-align":      {"left", "center", "right", "justify"},
	"box-sizing":      {"border-box", "content-box"},
}

// Standard Tailwind CSS v3/v4 color palette (hex without leading '#').
var tailwindColorPalette = map[string]string{
	"slate-50": "f8fafc", "slate-100": "f1f5f9", "slate-200": "e2e8f0", "slate-300": "cbd5e1", "slate-400": "94a3b8", "slate-500": "64748b", "slate-600": "475569", "slate-700": "334155", "slate-800": "1e293b", "slate-900": "0f172a", "slate-950": "020617",
	"gray-50": "f9fafb", "gray-100": "f3f4f6", "gray-200": "e5e7eb", "gray-300": "d1d5db", "gray-400": "9ca3af", "gray-500": "6b7280", "gray-600": "4b5563", "gray-700": "374151", "gray-800": "1f2937", "gray-900": "111827", "gray-950": "030712",
	"zinc-50": "fafafa", "zinc-100": "f4f4f5", "zinc-200": "e4e4e7", "zinc-300": "d4d4d8", "zinc-400": "a1a1aa", "zinc-500": "71717a", "zinc-600": "52525b", "zinc-700": "3f3f46", "zinc-800": "27272a", "zinc-900": "18181b", "zinc-950": "09090b",
	"neutral-50": "fafafa", "neutral-100": "f5f5f5", "neutral-200": "e5e5e5", "neutral-300": "d4d4d4", "neutral-400": "a3a3a3", "neutral-500": "737373", "neutral-600": "525252", "neutral-700": "404040", "neutral-800": "262626", "neutral-900": "171717", "neutral-950": "0a0a0a",
	"stone-50": "fafaf9", "stone-100": "f5f5f4", "stone-200": "e7e5e4", "stone-300": "d6d3d1", "stone-400": "a8a29e", "stone-500": "78716c", "stone-600": "57534e", "stone-700": "44403c", "stone-800": "292524", "stone-900": "1c1917", "stone-950": "0c0a09",
	"red-50": "fef2f2", "red-100": "fee2e2", "red-200": "fecaca", "red-300": "fca5a5", "red-400": "f87171", "red-500": "ef4444", "red-600": "dc2626", "red-700": "b91c1c", "red-800": "991b1b", "red-900": "7f1d1d", "red-950": "450a0a",
	"orange-50": "fff7ed", "orange-100": "ffedd5", "orange-200": "fed7aa", "orange-300": "fdba74", "orange-400": "fb923c", "orange-500": "f97316", "orange-600": "ea580c", "orange-700": "c2410c", "orange-800": "9a3412", "orange-900": "7c2d12", "orange-950": "431407",
	"amber-50": "fffbeb", "amber-100": "fef3c7", "amber-200": "fde68a", "amber-300": "fcd34d", "amber-400": "fbbf24", "amber-500": "f59e0b", "amber-600": "d97706", "amber-700": "b45309", "amber-800": "92400e", "amber-900": "78350f", "amber-950": "451a03",
	"yellow-50": "fefce8", "yellow-100": "fef9c3", "yellow-200": "fef08a", "yellow-300": "fde047", "yellow-400": "facc15", "yellow-500": "eab308", "yellow-600": "ca8a04", "yellow-700": "a16207", "yellow-800": "854d0e", "yellow-900": "713f12", "yellow-950": "422006",
	"lime-50": "f7fee7", "lime-100": "ecfccb", "lime-200": "d9f99d", "lime-300": "bef264", "lime-400": "a3e635", "lime-500": "84cc16", "lime-600": "65a30d", "lime-700": "4d7c0f", "lime-800": "3f6212", "lime-900": "365314", "lime-950": "1a2e05",
	"green-50": "f0fdf4", "green-100": "dcfce7", "green-200": "bbf7d0", "green-300": "86efac", "green-400": "4ade80", "green-500": "22c55e", "green-600": "16a34a", "green-700": "15803d", "green-800": "166534", "green-900": "14532d", "green-950": "052e16",
	"emerald-50": "ecfdf5", "emerald-100": "d1fae5", "emerald-200": "a7f3d0", "emerald-300": "6ee7b7", "emerald-400": "34d399", "emerald-500": "10b981", "emerald-600": "059669", "emerald-700": "047857", "emerald-800": "065f46", "emerald-900": "064e3b", "emerald-950": "022c22",
	"teal-50": "f0fdfa", "teal-100": "ccfbf1", "teal-200": "99f6e4", "teal-300": "5eead4", "teal-400": "2dd4bf", "teal-500": "14b8a6", "teal-600": "0d9488", "teal-700": "0f766e", "teal-800": "115e59", "teal-900": "134e4a", "teal-950": "042f2e",
	"cyan-50": "ecfeff", "cyan-100": "cffafe", "cyan-200": "a5f3fc", "cyan-300": "67e8f9", "cyan-400": "22d3ee", "cyan-500": "06b6d4", "cyan-600": "0891b2", "cyan-700": "0e7490", "cyan-800": "155e75", "cyan-900": "164e63", "cyan-950": "083344",
	"sky-50": "f0f9ff", "sky-100": "e0f2fe", "sky-200": "bae6fd", "sky-300": "7dd3fc", "sky-400": "38bdf8", "sky-500": "0ea5e9", "sky-600": "0284c7", "sky-700": "0369a1", "sky-800": "075985", "sky-900": "0c4a6e", "sky-950": "082f49",
	"blue-50": "eff6ff", "blue-100": "dbeafe", "blue-200": "bfdbfe", "blue-300": "93c5fd", "blue-400": "60a5fa", "blue-500": "3b82f6", "blue-600": "2563eb", "blue-700": "1d4ed8", "blue-800": "1e40af", "blue-900": "1e3a8a", "blue-950": "172554",
	"indigo-50": "eef2ff", "indigo-100": "e0e7ff", "indigo-200": "c7d2fe", "indigo-300": "a5b4fc", "indigo-400": "818cf8", "indigo-500": "6366f1", "indigo-600": "4f46e5", "indigo-700": "4338ca", "indigo-800": "3730a3", "indigo-900": "312e81", "indigo-950": "1e1b4b",
	"violet-50": "f5f3ff", "violet-100": "ede9fe", "violet-200": "ddd6fe", "violet-300": "c4b5fd", "violet-400": "a78bfa", "violet-500": "8b5cf6", "violet-600": "7c3aed", "violet-700": "6d28d9", "violet-800": "5b21b6", "violet-900": "4c1d95", "violet-950": "2e1065",
	"purple-50": "faf5ff", "purple-100": "f3e8ff", "purple-200": "e9d5ff", "purple-300": "d8b4fe", "purple-400": "c084fc", "purple-500": "a855f7", "purple-600": "9333ea", "purple-700": "7e22ce", "purple-800": "6b21a8", "purple-900": "581c87", "purple-950": "3b0764",
	"fuchsia-50": "fdf4ff", "fuchsia-100": "fae8ff", "fuchsia-200": "f5d0fe", "fuchsia-300": "f0abfc", "fuchsia-400": "e879f9", "fuchsia-500": "d946ef", "fuchsia-600": "c026d3", "fuchsia-700": "a21caf", "fuchsia-800": "86198f", "fuchsia-900": "701a75", "fuchsia-950": "4a044e",
	"pink-50": "fdf2f8", "pink-100": "fce7f3", "pink-200": "fbcfe8", "pink-300": "f9a8d4", "pink-400": "f472b6", "pink-500": "ec4899", "pink-600": "db2777", "pink-700": "be185d", "pink-800": "9d174d", "pink-900": "831843", "pink-950": "500724",
	"rose-50": "fff1f2", "rose-100": "ffe4e6", "rose-200": "fecdd3", "rose-300": "fda4af", "rose-400": "fb7185", "rose-500": "f43f5e", "rose-600": "e11d48", "rose-700": "be123c", "rose-800": "9f1239", "rose-900": "881337", "rose-950": "4c0519",
}
