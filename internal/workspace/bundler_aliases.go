package workspace

import (
	"encoding/json"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// BundlerAlias describes a module import path alias parsed from tsconfig/jsconfig,
// Vite, Rollup, or esbuild configuration files without executing JavaScript.
type BundlerAlias struct {
	Find        string // prefix or wildcard pattern (e.g. "@", "@/*", "~components")
	Replacement string // project-relative slash path (e.g. "src", "src/components")
	Source      string // config file name, e.g. "vite.config.ts", "tsconfig.json"
	Exact       bool   // true when Find only matches exact specifier
}

var (
	// Matches: '@': path.resolve(__dirname, 'src') or "@": fileURLToPath(new URL('./src', import.meta.url)) or '@': './src'
	aliasObjEntryRe = regexp.MustCompile(`(?m)['"]([^'"\r\n]+)['"]\s*:\s*(?:path\.resolve\s*\([^,]+,\s*['"]([^'"\r\n]+)['"]\s*\)|resolve\s*\([^,]+,\s*['"]([^'"\r\n]+)['"]\s*\)|fileURLToPath\s*\(\s*new\s+URL\s*\(\s*['"]([^'"\r\n]+)['"]|new\s+URL\s*\(\s*['"]([^'"\r\n]+)['"]|['"]([^'"\r\n]+)['"])`)
	// Matches: { find: '@', replacement: path.resolve(__dirname, 'src') } or { find: /^@\/(.*)/, replacement: '/src/$1' }
	aliasArrayEntryRe = regexp.MustCompile(`(?s)\{[^\{\}]*?\bfind\s*:\s*['"]([^'"\r\n]+)['"][^\{\}]*?\breplacement\s*:\s*(?:path\.resolve\s*\([^,]+,\s*['"]([^'"\r\n]+)['"]\s*\)|resolve\s*\([^,]+,\s*['"]([^'"\r\n]+)['"]\s*\)|fileURLToPath\s*\(\s*new\s+URL\s*\(\s*['"]([^'"\r\n]+)['"]|['"]([^'"\r\n]+)['"])[^\{\}]*?\}`)
)

// LoadProjectBundlerAliases inspects tsconfig.json, jsconfig.json, vite.config.*,
// rollup.config.*, and esbuild config files in projectRoot (read-only) and returns
// merged import path aliases.
func LoadProjectBundlerAliases(projectRoot string) []BundlerAlias {
	if projectRoot == "" {
		return nil
	}
	var out []BundlerAlias
	seen := make(map[string]bool)
	add := func(a BundlerAlias) {
		a.Find = strings.TrimSpace(a.Find)
		a.Replacement = normalizeAliasReplacement(a.Replacement)
		if a.Find == "" || a.Replacement == "" {
			return
		}
		key := a.Find + "->" + a.Replacement
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, a)
	}

	// 1. Vite configs
	for _, name := range []string{
		"vite.config.ts", "vite.config.mts", "vite.config.js", "vite.config.mjs", "vite.config.cjs", "vite.config.cts",
	} {
		if data, err := readBoundedRegularFile(filepath.Join(projectRoot, name), jsMaxConfigBytes); err == nil {
			for _, a := range ParseViteAliases(string(data), name) {
				add(a)
			}
		}
	}

	// 2. Rollup configs
	for _, name := range []string{
		"rollup.config.ts", "rollup.config.mts", "rollup.config.js", "rollup.config.mjs", "rollup.config.cjs",
	} {
		if data, err := readBoundedRegularFile(filepath.Join(projectRoot, name), jsMaxConfigBytes); err == nil {
			for _, a := range ParseRollupAliases(string(data), name) {
				add(a)
			}
		}
	}

	// 3. esbuild configs
	for _, name := range []string{
		"esbuild.config.ts", "esbuild.config.js", "esbuild.config.mjs", "esbuild.config.cjs",
		"esbuild.ts", "esbuild.js", "esbuild.mjs",
	} {
		if data, err := readBoundedRegularFile(filepath.Join(projectRoot, name), jsMaxConfigBytes); err == nil {
			for _, a := range ParseEsbuildAliases(string(data), name) {
				add(a)
			}
		}
	}

	// 4. tsconfig.json / jsconfig.json
	for _, name := range []string{"tsconfig.json", "tsconfig.app.json", "jsconfig.json"} {
		if data, err := readBoundedRegularFile(filepath.Join(projectRoot, name), jsMaxConfigBytes); err == nil {
			for _, a := range ParseTSConfigAliases(string(data), name) {
				add(a)
			}
		}
	}

	return out
}

// ParseTSConfigAliases extracts `compilerOptions.paths` and `baseUrl` from tsconfig/jsconfig JSONC.
func ParseTSConfigAliases(text, source string) []BundlerAlias {
	cleaned := stripJSONCCommentsAndTrailingCommas(text)
	var cfg struct {
		CompilerOptions struct {
			BaseURL string              `json:"baseUrl"`
			Paths   map[string][]string `json:"paths"`
		} `json:"compilerOptions"`
	}
	if err := json.Unmarshal([]byte(cleaned), &cfg); err != nil {
		return nil
	}
	baseURL := normalizeAliasReplacement(cfg.CompilerOptions.BaseURL)
	var out []BundlerAlias
	for pattern, targets := range cfg.CompilerOptions.Paths {
		if len(targets) == 0 {
			continue
		}
		target := strings.TrimSpace(targets[0])
		if target == "" {
			continue
		}
		find := strings.TrimSpace(pattern)
		exact := !strings.HasSuffix(find, "*")
		find = strings.TrimSuffix(find, "*")
		rep := strings.TrimSuffix(target, "*")
		if baseURL != "" && baseURL != "." && !strings.HasPrefix(rep, "/") {
			rep = path.Join(baseURL, rep)
		}
		out = append(out, BundlerAlias{
			Find:        find,
			Replacement: normalizeAliasReplacement(rep),
			Source:      source,
			Exact:       exact && !strings.HasSuffix(find, "/"),
		})
	}
	return out
}

// ParseViteAliases parses `resolve.alias` object or array blocks from vite.config.*.
func ParseViteAliases(text, source string) []BundlerAlias {
	return parseAliasBlocks(text, source, []string{"alias"})
}

// ParseRollupAliases parses `@rollup/plugin-alias` `alias({ entries: ... })` blocks from rollup.config.*.
func ParseRollupAliases(text, source string) []BundlerAlias {
	aliases := parseAliasBlocks(text, source, []string{"entries", "alias"})
	return aliases
}

// ParseEsbuildAliases parses `alias: { ... }` blocks from esbuild build config files.
func ParseEsbuildAliases(text, source string) []BundlerAlias {
	return parseAliasBlocks(text, source, []string{"alias"})
}

func parseAliasBlocks(text, source string, keys []string) []BundlerAlias {
	var out []BundlerAlias
	seen := make(map[string]bool)
	add := func(find, rep string) {
		find = strings.TrimSpace(find)
		rep = normalizeAliasReplacement(rep)
		if find == "" || rep == "" {
			return
		}
		k := find + "->" + rep
		if seen[k] {
			return
		}
		seen[k] = true
		out = append(out, BundlerAlias{Find: find, Replacement: rep, Source: source})
	}

	for _, key := range keys {
		re := regexp.MustCompile(`\b` + regexp.QuoteMeta(key) + `\s*:\s*([\{\[])`)
		locs := re.FindAllStringSubmatchIndex(text, -1)
		for _, loc := range locs {
			openIdx := loc[2]
			openChar := text[openIdx]
			closeChar := byte('}')
			if openChar == '[' {
				closeChar = ']'
			}
			endIdx := findBalancedDelimiter(text, openIdx, openChar, closeChar)
			if endIdx <= openIdx {
				continue
			}
			block := text[openIdx : endIdx+1]
			if openChar == '[' {
				for _, m := range aliasArrayEntryRe.FindAllStringSubmatch(block, -1) {
					rep := firstNonEmpty(m[2], m[3], m[4], m[5])
					add(m[1], rep)
				}
			} else {
				for _, m := range aliasObjEntryRe.FindAllStringSubmatch(block, -1) {
					rep := firstNonEmpty(m[2], m[3], m[4], m[5], m[6])
					add(m[1], rep)
				}
			}
		}
	}
	return out
}

func findBalancedDelimiter(text string, start int, openCh, closeCh byte) int {
	depth := 0
	var quote byte
	inLineComment, inBlockComment := false, false
	for i := start; i < len(text); i++ {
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
		case openCh:
			depth++
		case closeCh:
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func normalizeAliasReplacement(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = filepath.ToSlash(s)
	s = strings.TrimPrefix(s, "./")
	s = strings.TrimPrefix(s, "/")
	s = strings.TrimSuffix(s, "/")
	if s == "" {
		return "."
	}
	return path.Clean(s)
}

// ResolveBundlerImportSpecifier expands aliases into a project-relative candidate path
// without checking disk existence.
func ResolveBundlerImportSpecifier(projectRoot, fromRelPath, specifier string, aliases []BundlerAlias) (string, bool) {
	spec := strings.TrimSpace(specifier)
	if spec == "" {
		return "", false
	}
	if strings.HasPrefix(spec, ".") {
		dir := path.Dir(filepath.ToSlash(fromRelPath))
		if dir == "." || dir == "" {
			return path.Clean(spec), true
		}
		return path.Clean(path.Join(dir, spec)), true
	}

	// Longest matching alias prefix wins.
	bestIdx := -1
	bestLen := -1
	for i, a := range aliases {
		if a.Exact {
			if spec == a.Find && len(a.Find) > bestLen {
				bestIdx = i
				bestLen = len(a.Find)
			}
			continue
		}
		if spec == a.Find {
			if len(a.Find) > bestLen {
				bestIdx = i
				bestLen = len(a.Find)
			}
			continue
		}
		prefix := a.Find
		if strings.HasSuffix(prefix, "/") {
			if strings.HasPrefix(spec, prefix) && len(prefix) > bestLen {
				bestIdx = i
				bestLen = len(prefix)
			}
		} else if strings.HasPrefix(spec, prefix+"/") && len(prefix) > bestLen {
			bestIdx = i
			bestLen = len(prefix)
		}
	}
	if bestIdx < 0 {
		return "", false
	}
	a := aliases[bestIdx]
	rest := strings.TrimPrefix(spec, a.Find)
	rest = strings.TrimPrefix(rest, "/")
	if rest == "" {
		return a.Replacement, true
	}
	return path.Clean(path.Join(a.Replacement, rest)), true
}

// ResolveBundlerImport resolves specifier against aliases/relative path and probes
// disk inside projectRoot for matching TS/JS/Vue/CSS source files.
func ResolveBundlerImport(projectRoot, fromRelPath, specifier string, aliases []BundlerAlias) (string, bool) {
	relCandidate, ok := ResolveBundlerImportSpecifier(projectRoot, fromRelPath, specifier, aliases)
	if !ok || projectRoot == "" {
		return "", false
	}
	absCandidate := filepath.Join(projectRoot, filepath.FromSlash(relCandidate))
	hit := probeTSFileOnDisk(absCandidate)
	if hit == "" {
		return "", false
	}
	rel, err := filepath.Rel(projectRoot, hit)
	if err != nil || !filepath.IsLocal(rel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

func probeTSFileOnDisk(absBase string) string {
	if fileExists(absBase) {
		return absBase
	}
	exts := []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs", ".vue", ".svelte", ".css", ".scss", ".less", ".json"}
	for _, ext := range exts {
		if fileExists(absBase + ext) {
			return absBase + ext
		}
	}
	for _, ext := range exts {
		cand := filepath.Join(absBase, "index"+ext)
		if fileExists(cand) {
			return cand
		}
	}
	return ""
}

func stripJSONCCommentsAndTrailingCommas(src string) string {
	var b strings.Builder
	var quote byte
	inLine, inBlock := false, false
	for i := 0; i < len(src); i++ {
		c := src[i]
		if inLine {
			if c == '\n' {
				inLine = false
				b.WriteByte('\n')
			}
			continue
		}
		if inBlock {
			if c == '*' && i+1 < len(src) && src[i+1] == '/' {
				inBlock = false
				i++
			}
			continue
		}
		if quote != 0 {
			b.WriteByte(c)
			if c == '\\' && i+1 < len(src) {
				i++
				b.WriteByte(src[i])
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '/' && i+1 < len(src) {
			if src[i+1] == '/' {
				inLine = true
				i++
				continue
			}
			if src[i+1] == '*' {
				inBlock = true
				i++
				continue
			}
		}
		if c == '"' {
			quote = '"'
		}
		b.WriteByte(c)
	}
	// Strip trailing commas before '}' or ']'.
	return reStripTrailingComma.ReplaceAllString(b.String(), "$1")
}

var reStripTrailingComma = regexp.MustCompile(`,(\s*[\}\]])`)
