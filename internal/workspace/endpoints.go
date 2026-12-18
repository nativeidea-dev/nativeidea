package workspace

import (
	"cmp"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

// Endpoint describes one HTTP route discovered in a project's source files.
type Endpoint struct {
	Method    string // GET, POST, PUT, DELETE, PATCH, HEAD, OPTIONS, ANY
	Path      string // Full resolved path, e.g. /api/users/{id}
	Framework string // Spring, Flask, FastAPI, Laravel, Symfony, Express, Fastify, Hono, Elysia, Go
	Handler   string // Controller.method or handler function name
	File      string // Project-relative slash path
	Line      int    // Zero-based line number for editor navigation
	Column    int    // Zero-based UTF-16 column
	BaseURL   string // Optional inferred base URL (defaults to http://localhost:8080)
}

// ID returns a stable unique identifier for UI lists and selection.
func (e Endpoint) ID() string {
	return fmt.Sprintf("%s|%s|%s|%d|%s", e.Method, e.Path, e.File, e.Line, e.Handler)
}

// FormatEndpointHTTPRequest builds a runnable .http request document for an endpoint.
func FormatEndpointHTTPRequest(ep Endpoint) string {
	method := strings.ToUpper(strings.TrimSpace(ep.Method))
	if method == "" || method == "ANY" {
		method = "GET"
	}
	baseURL := strings.TrimRight(strings.TrimSpace(ep.BaseURL), "/")
	if baseURL == "" {
		baseURL = "http://localhost:8080"
	}
	route := strings.TrimSpace(ep.Path)
	if route == "" {
		route = "/"
	} else if !strings.HasPrefix(route, "/") && !strings.HasPrefix(route, "http://") && !strings.HasPrefix(route, "https://") {
		route = "/" + route
	}
	target := baseURL + route
	if strings.HasPrefix(route, "http://") || strings.HasPrefix(route, "https://") {
		target = route
	}
	var b strings.Builder
	title := method + " " + route
	if ep.Handler != "" {
		title += " (" + ep.Handler + ")"
	}
	b.WriteString("### " + title + "\n")
	if ep.File != "" {
		b.WriteString(fmt.Sprintf("# Source: %s:%d [%s]\n", ep.File, ep.Line+1, ep.Framework))
	}
	b.WriteString(method + " " + target + "\n")
	b.WriteString("Accept: application/json\n")
	if method == "POST" || method == "PUT" || method == "PATCH" {
		b.WriteString("Content-Type: application/json\n\n{\n}\n")
	} else {
		b.WriteString("\n")
	}
	return b.String()
}

const (
	endpointMaxFiles    = 4000
	endpointMaxFileSize = 512 << 10
)

var endpointSkipDirs = map[string]bool{
	".git":         true,
	".hg":          true,
	".svn":         true,
	".idea":        true,
	".vscode":      true,
	"node_modules": true,
	"vendor":       true,
	"target":       true,
	"build":        true,
	"dist":         true,
	"out":          true,
	"bin":          true,
	"obj":          true,
	"__pycache__":  true,
	".venv":        true,
	"venv":         true,
	".mypy_cache":  true,
	".pytest_cache": true,
	".next":        true,
	".nuxt":        true,
	".gradle":      true,
}

type endpointSourceFile struct {
	rel  string
	ext  string
	text string
}

type gitignoreRule struct {
	pattern  string
	dirOnly  bool
	negated  bool
	anchored bool
}

func parseGitignore(content string) []gitignoreRule {
	var rules []gitignoreRule
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		rule := gitignoreRule{}
		if strings.HasPrefix(line, "!") {
			rule.negated = true
			line = strings.TrimPrefix(line, "!")
		}
		if strings.HasSuffix(line, "/") {
			rule.dirOnly = true
			line = strings.TrimSuffix(line, "/")
		}
		if strings.HasPrefix(line, "/") {
			rule.anchored = true
			line = strings.TrimPrefix(line, "/")
		} else if strings.Contains(line, "/") {
			rule.anchored = true
		}
		if line == "" {
			continue
		}
		rule.pattern = line
		rules = append(rules, rule)
	}
	return rules
}

func matchesGitignore(rules []gitignoreRule, rel string, isDir bool) bool {
	if len(rules) == 0 {
		return false
	}
	rel = filepath.ToSlash(strings.TrimPrefix(rel, "./"))
	base := path.Base(rel)
	ignored := false
	for _, r := range rules {
		if r.dirOnly && !isDir {
			// A directory rule also ignores files inside that directory.
			matched := false
			for dir := path.Dir(rel); dir != "." && dir != "/"; dir = path.Dir(dir) {
				if matchGitignoreRule(r, dir, path.Base(dir)) {
					matched = true
					break
				}
			}
			if matched {
				ignored = !r.negated
			}
			continue
		}
		if matchGitignoreRule(r, rel, base) {
			ignored = !r.negated
		}
	}
	return ignored
}

func matchGitignoreRule(r gitignoreRule, rel, base string) bool {
	if r.anchored {
		if ok, _ := doublestar.Match(r.pattern, rel); ok {
			return true
		}
		return false
	}
	if ok, _ := doublestar.Match(r.pattern, base); ok {
		return true
	}
	if ok, _ := doublestar.Match("**/"+r.pattern, rel); ok {
		return true
	}
	return false
}

func isEndpointSourceExt(ext string) bool {
	switch ext {
	case ".java", ".kt", ".py", ".php", ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".go":
		return true
	default:
		return false
	}
}

// DiscoverEndpoints scans project source files (merging unsaved overlays) and
// extracts HTTP endpoints across Spring/Java/Kotlin, Python (Flask/FastAPI),
// PHP (Laravel/Symfony), JS/TS (Express/Fastify/Hono/Elysia), and Go.
func DiscoverEndpoints(ctx context.Context, root *Folder, overlays map[string]string) ([]Endpoint, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if root == nil || root.Path == "" {
		return nil, nil
	}

	normalizedOverlays := make(map[string]string, len(overlays))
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
			normalizedOverlays[rel] = v
		}
	}

	var ignoreRules []gitignoreRule
	if giText, ok := normalizedOverlays[".gitignore"]; ok {
		ignoreRules = parseGitignore(giText)
	} else if data, err := os.ReadFile(filepath.Join(root.Path, ".gitignore")); err == nil {
		ignoreRules = parseGitignore(string(data))
	}

	var files []endpointSourceFile
	seen := make(map[string]bool)

	walkErr := filepath.WalkDir(root.Path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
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
			if endpointSkipDirs[name] || root.HiddenPath(slashRel) || matchesGitignore(ignoreRules, slashRel, true) {
				return filepath.SkipDir
			}
			return nil
		}
		if len(files) >= endpointMaxFiles {
			return fs.SkipAll
		}
		if root.HiddenPath(slashRel) || matchesGitignore(ignoreRules, slashRel, false) {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(name))
		if !isEndpointSourceExt(ext) {
			return nil
		}
		if ext == ".go" && strings.HasSuffix(strings.ToLower(name), "_test.go") {
			return nil
		}
		seen[slashRel] = true
		if overlay, ok := normalizedOverlays[slashRel]; ok {
			files = append(files, endpointSourceFile{rel: slashRel, ext: ext, text: overlay})
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > endpointMaxFileSize {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		files = append(files, endpointSourceFile{rel: slashRel, ext: ext, text: string(data)})
		return nil
	})
	if walkErr != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}

	// Include unsaved overlay files that may not exist on disk yet.
	for slashRel, text := range normalizedOverlays {
		if seen[slashRel] || len(files) >= endpointMaxFiles {
			continue
		}
		ext := strings.ToLower(path.Ext(slashRel))
		if !isEndpointSourceExt(ext) {
			continue
		}
		if ext == ".go" && strings.HasSuffix(strings.ToLower(slashRel), "_test.go") {
			continue
		}
		if root.HiddenPath(slashRel) || matchesGitignore(ignoreRules, slashRel, false) {
			continue
		}
		files = append(files, endpointSourceFile{rel: slashRel, ext: ext, text: text})
	}

	var javaKotlin []endpointSourceFile
	var pythonFiles []endpointSourceFile
	var phpFiles []endpointSourceFile
	var jsFiles []endpointSourceFile
	var goFiles []endpointSourceFile

	for _, f := range files {
		switch f.ext {
		case ".java", ".kt":
			javaKotlin = append(javaKotlin, f)
		case ".py":
			pythonFiles = append(pythonFiles, f)
		case ".php":
			phpFiles = append(phpFiles, f)
		case ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs":
			jsFiles = append(jsFiles, f)
		case ".go":
			goFiles = append(goFiles, f)
		}
	}

	var result []Endpoint
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	result = append(result, discoverSpringEndpoints(javaKotlin)...)
	result = append(result, discoverPythonEndpoints(pythonFiles)...)
	result = append(result, discoverPHPEndpoints(phpFiles)...)
	result = append(result, discoverJSEndpoints(jsFiles)...)
	result = append(result, discoverGoEndpoints(goFiles)...)

	// Deduplicate and sort deterministically.
	dedup := make([]Endpoint, 0, len(result))
	seenID := make(map[string]bool, len(result))
	for _, ep := range result {
		ep.Method = strings.ToUpper(strings.TrimSpace(ep.Method))
		if ep.Method == "" {
			ep.Method = "ANY"
		}
		ep.Path = normalizeEndpointPath(ep.Path)
		id := ep.ID()
		if seenID[id] {
			continue
		}
		seenID[id] = true
		dedup = append(dedup, ep)
	}
	slices.SortStableFunc(dedup, func(a, b Endpoint) int {
		if c := cmp.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Method, b.Method); c != 0 {
			return c
		}
		if c := cmp.Compare(a.File, b.File); c != 0 {
			return c
		}
		return cmp.Compare(a.Line, b.Line)
	})
	return dedup, nil
}

func joinEndpointPaths(parts ...string) string {
	var cleaned []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || p == "/" {
			continue
		}
		p = strings.Trim(p, "/")
		if p != "" {
			cleaned = append(cleaned, p)
		}
	}
	if len(cleaned) == 0 {
		return "/"
	}
	return "/" + strings.Join(cleaned, "/")
}

func normalizeEndpointPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	for strings.Contains(p, "//") {
		p = strings.ReplaceAll(p, "//", "/")
	}
	if len(p) > 1 && strings.HasSuffix(p, "/") {
		p = strings.TrimRight(p, "/")
	}
	return p
}

// --- Spring (Java & Kotlin) ---

var (
	reSpringMapping = regexp.MustCompile(`@(RequestMapping|GetMapping|PostMapping|PutMapping|DeleteMapping|PatchMapping)\s*(?:\(([^)]*)\))?`)
	reSpringMethod  = regexp.MustCompile(`RequestMethod\.(GET|POST|PUT|DELETE|PATCH|HEAD|OPTIONS)`)
	reQuotedString  = regexp.MustCompile(`"([^"]*)"|'([^']*)'`)
	reJavaTypeDecl  = regexp.MustCompile(`(?:^|\s)(?:public\s+|protected\s+|private\s+|abstract\s+|final\s+|sealed\s+|open\s+|internal\s+|data\s+)*(class|interface)\s+([A-Za-z_][A-Za-z0-9_]*)(?:<[^>]*>)?\s*([^{;]*)`)
	reJavaMethod    = regexp.MustCompile(`(?:^|\s)(?:public|protected|private|override|suspend|fun|default|static|final|synchronized)\b[^=;{}]*\b([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	reJavaMethodAlt = regexp.MustCompile(`^\s*(?:@[A-Za-z0-9_]+(?:\([^)]*\))?\s+)*(?:[A-Za-z_][A-Za-z0-9_<>,\s\[\]?]*)\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	reKotlinFun     = regexp.MustCompile(`\bfun\s+(?:<[^>]+>\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
)

type springRouteAnnotation struct {
	methods []string
	paths   []string
	line    int
}

type springMethodInfo struct {
	name        string
	line        int
	annotations []springRouteAnnotation
}

type springTypeInfo struct {
	file        string
	name        string
	isInterface bool
	line        int
	prefixes    []string
	implements  []string
	methods     []springMethodInfo
}

func parseSpringAnnotation(name, args string, line int) springRouteAnnotation {
	var methods []string
	switch name {
	case "GetMapping":
		methods = []string{"GET"}
	case "PostMapping":
		methods = []string{"POST"}
	case "PutMapping":
		methods = []string{"PUT"}
	case "DeleteMapping":
		methods = []string{"DELETE"}
	case "PatchMapping":
		methods = []string{"PATCH"}
	case "RequestMapping":
		for _, m := range reSpringMethod.FindAllStringSubmatch(args, -1) {
			methods = append(methods, m[1])
		}
		if len(methods) == 0 {
			methods = []string{"ANY"}
		}
	}
	paths := extractSpringPaths(args)
	if len(paths) == 0 {
		paths = []string{""}
	}
	return springRouteAnnotation{methods: methods, paths: paths, line: line}
}

var (
	reSpringNamedPath = regexp.MustCompile(`(?:value|path)\s*=\s*(\{[^}]*\}|arrayOf\([^)]*\)|"[^"]*"|'[^']*')`)
	reFastifyMethod   = regexp.MustCompile(`method\s*:\s*['"]([A-Za-z]+)['"]`)
	reFastifyURL      = regexp.MustCompile(`url\s*:\s*['"]([^'"]+)['"]`)
	reFastifyHandler  = regexp.MustCompile(`handler\s*:\s*([A-Za-z_$][A-Za-z0-9_$.]*)`)
)

func extractSpringPaths(args string) []string {
	args = strings.TrimSpace(args)
	if args == "" {
		return nil
	}
	// If named parameters are present, prefer value= or path=.
	if strings.Contains(args, "=") {
		if m := reSpringNamedPath.FindStringSubmatch(args); len(m) > 1 {
			return extractAllQuotedStrings(m[1])
		}
		// Positional first arg before comma: e.g. @RequestMapping("/users", method = ...)
		firstPart := args
		if idx := strings.Index(args, ","); idx >= 0 {
			firstPart = args[:idx]
		}
		if !strings.Contains(firstPart, "=") {
			return extractAllQuotedStrings(firstPart)
		}
		return nil
	}
	return extractAllQuotedStrings(args)
}

func extractAllQuotedStrings(s string) []string {
	var out []string
	for _, m := range reQuotedString.FindAllStringSubmatch(s, -1) {
		if m[1] != "" || strings.Contains(m[0], `""`) {
			out = append(out, m[1])
		} else {
			out = append(out, m[2])
		}
	}
	return out
}

func parseSpringSuperTypes(clause string, isKotlin bool) []string {
	var out []string
	addList := func(s string) {
		// Strip generic parameters like Foo<Bar, Baz>
		depth := 0
		var clean strings.Builder
		for _, r := range s {
			switch r {
			case '<':
				depth++
			case '>':
				if depth > 0 {
					depth--
				}
			default:
				if depth == 0 {
					clean.WriteRune(r)
				}
			}
		}
		for _, part := range strings.Split(clean.String(), ",") {
			part = strings.TrimSpace(part)
			if idx := strings.IndexAny(part, " ("); idx >= 0 {
				part = part[:idx]
			}
			// Take simple name if package-qualified.
			if dot := strings.LastIndex(part, "."); dot >= 0 {
				part = part[dot+1:]
			}
			if part != "" && part != "extends" && part != "implements" {
				out = append(out, part)
			}
		}
	}
	if isKotlin {
		if idx := strings.Index(clause, ":"); idx >= 0 {
			rest := clause[idx+1:]
			if whereIdx := strings.Index(rest, " where "); whereIdx >= 0 {
				rest = rest[:whereIdx]
			}
			addList(rest)
		}
		return out
	}
	for _, kw := range []string{"implements", "extends"} {
		re := regexp.MustCompile(`\b` + kw + `\s+([^;{]+)`)
		if m := re.FindStringSubmatch(clause); len(m) > 1 {
			sub := m[1]
			if other := strings.Index(sub, " implements "); other >= 0 {
				sub = sub[:other]
			}
			if other := strings.Index(sub, " extends "); other >= 0 {
				sub = sub[:other]
			}
			addList(sub)
		}
	}
	return out
}

func discoverSpringEndpoints(files []endpointSourceFile) []Endpoint {
	var types []springTypeInfo
	byName := make(map[string]*springTypeInfo)

	for _, f := range files {
		if !strings.Contains(f.text, "Mapping") && !strings.Contains(f.text, "interface ") && !strings.Contains(f.text, "implements ") && !strings.Contains(f.text, "extends ") && !strings.Contains(f.text, ":") {
			continue
		}
		parsed := parseSpringFile(f)
		for i := range parsed {
			types = append(types, parsed[i])
		}
	}
	for i := range types {
		byName[types[i].name] = &types[i]
	}

	implementedInterfaces := make(map[string]bool)
	var endpoints []Endpoint

	for _, t := range types {
		if t.isInterface {
			continue
		}
		classPrefixes := t.prefixes
		if len(classPrefixes) == 0 {
			classPrefixes = []string{""}
		}
		// Index methods declared on this class by name.
		classMethods := make(map[string]springMethodInfo, len(t.methods))
		for _, m := range t.methods {
			classMethods[m.name] = m
		}

		// 1. Direct annotated methods on this class.
		for _, m := range t.methods {
			for _, ann := range m.annotations {
				for _, prefix := range classPrefixes {
					for _, mp := range ann.paths {
						for _, verb := range ann.methods {
							endpoints = append(endpoints, Endpoint{
								Method:    verb,
								Path:      joinEndpointPaths(prefix, mp),
								Framework: "Spring",
								Handler:   t.name + "." + m.name,
								File:      t.file,
								Line:      m.line,
							})
						}
					}
				}
			}
		}

		// 2. Inherited routes from implemented interfaces and superclasses (recursively).
		visitedParents := make(map[string]bool)
		var collectParents func(names []string)
		collectParents = func(names []string) {
			for _, parentName := range names {
				if visitedParents[parentName] {
					continue
				}
				visitedParents[parentName] = true
				parent, ok := byName[parentName]
				if !ok {
					continue
				}
				if parent.isInterface {
					implementedInterfaces[parentName] = true
				}
				parentPrefixes := parent.prefixes
				if len(parentPrefixes) == 0 {
					parentPrefixes = []string{""}
				}
				for _, pm := range parent.methods {
					if len(pm.annotations) == 0 {
						continue
					}
					implMethod, hasImpl := classMethods[pm.name]
					// If the class overrides the method WITH its own mapping annotations, those already took precedence.
					if hasImpl && len(implMethod.annotations) > 0 {
						continue
					}
					targetFile, targetLine := t.file, t.line
					if hasImpl {
						targetLine = implMethod.line
					} else {
						targetFile, targetLine = parent.file, pm.line
					}
					for _, cp := range classPrefixes {
						for _, pp := range parentPrefixes {
							for _, ann := range pm.annotations {
								for _, mp := range ann.paths {
									for _, verb := range ann.methods {
										endpoints = append(endpoints, Endpoint{
											Method:    verb,
											Path:      joinEndpointPaths(cp, pp, mp),
											Framework: "Spring",
											Handler:   t.name + "." + pm.name,
											File:      targetFile,
											Line:      targetLine,
										})
									}
								}
							}
						}
					}
				}
				collectParents(parent.implements)
			}
		}
		collectParents(t.implements)
	}

	// 3. Emit routes on standalone interfaces that have no implementing class in the workspace (e.g. Feign/HTTP interfaces).
	for _, t := range types {
		if !t.isInterface || implementedInterfaces[t.name] {
			continue
		}
		prefixes := t.prefixes
		if len(prefixes) == 0 {
			prefixes = []string{""}
		}
		for _, m := range t.methods {
			for _, ann := range m.annotations {
				for _, prefix := range prefixes {
					for _, mp := range ann.paths {
						for _, verb := range ann.methods {
							endpoints = append(endpoints, Endpoint{
								Method:    verb,
								Path:      joinEndpointPaths(prefix, mp),
								Framework: "Spring",
								Handler:   t.name + "." + m.name,
								File:      t.file,
								Line:      m.line,
							})
						}
					}
				}
			}
		}
	}

	return endpoints
}

func parseSpringFile(f endpointSourceFile) []springTypeInfo {
	isKotlin := f.ext == ".kt"
	lines := strings.Split(f.text, "\n")
	var types []springTypeInfo
	var current *springTypeInfo
	var pending []springRouteAnnotation
	braceDepth := 0
	typeBraceDepth := 0

	for lineNum, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "*") || strings.HasPrefix(trimmed, "/*") {
			continue
		}

		// Collect mapping annotations on this line.
		if matches := reSpringMapping.FindAllStringSubmatch(trimmed, -1); len(matches) > 0 {
			for _, m := range matches {
				pending = append(pending, parseSpringAnnotation(m[1], m[2], lineNum))
			}
		}

		// Check class / interface declaration.
		if m := reJavaTypeDecl.FindStringSubmatch(trimmed); len(m) > 0 && !strings.HasPrefix(trimmed, "import ") && !strings.HasPrefix(trimmed, "package ") {
			kind, name, clause := m[1], m[2], m[3]
			if current != nil {
				types = append(types, *current)
			}
			var prefixes []string
			for _, ann := range pending {
				for _, p := range ann.paths {
					if p != "" {
						prefixes = append(prefixes, p)
					}
				}
			}
			pending = nil
			t := springTypeInfo{
				file:        f.rel,
				name:        name,
				isInterface: kind == "interface",
				line:        lineNum,
				prefixes:    prefixes,
				implements:  parseSpringSuperTypes(clause, isKotlin),
			}
			current = &t
			typeBraceDepth = braceDepth + 1
		} else if current != nil && braceDepth == typeBraceDepth {
			// Detect method declaration at type member level.
			methodName := ""
			if isKotlin {
				if km := reKotlinFun.FindStringSubmatch(trimmed); len(km) > 1 {
					methodName = km[1]
				}
			} else {
				// Strip leading annotations before checking method signature.
				stripped := reSpringMapping.ReplaceAllString(trimmed, "")
				stripped = strings.TrimSpace(stripped)
				if !strings.HasPrefix(stripped, "@") && !strings.HasPrefix(stripped, "return ") && !strings.HasPrefix(stripped, "if ") && !strings.HasPrefix(stripped, "for ") && !strings.HasPrefix(stripped, "while ") && !strings.HasPrefix(stripped, "switch ") {
					if mm := reJavaMethod.FindStringSubmatch(stripped); len(mm) > 1 {
						methodName = mm[1]
					} else if mm := reJavaMethodAlt.FindStringSubmatch(stripped); len(mm) > 1 {
						methodName = mm[1]
					}
				}
			}
			if methodName != "" && methodName != current.name && !isControlKeyword(methodName) {
				current.methods = append(current.methods, springMethodInfo{
					name:        methodName,
					line:        lineNum,
					annotations: pending,
				})
				pending = nil
			}
		}

		braceDepth += countBracesOutsideStrings(trimmed)
		if current != nil && braceDepth < typeBraceDepth {
			types = append(types, *current)
			current = nil
			pending = nil
		}
	}
	if current != nil {
		types = append(types, *current)
	}
	return types
}

func isControlKeyword(s string) bool {
	switch s {
	case "if", "for", "while", "switch", "catch", "synchronized", "return", "new", "throw", "super", "this":
		return true
	}
	return false
}

func countBracesOutsideStrings(line string) int {
	delta := 0
	inSingle, inDouble, escaped := false, false, false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && (inSingle || inDouble) {
			escaped = true
			continue
		}
		if c == '\'' && !inDouble {
			inSingle = !inSingle
			continue
		}
		if c == '"' && !inSingle {
			inDouble = !inDouble
			continue
		}
		if inSingle || inDouble {
			continue
		}
		if c == '/' && i+1 < len(line) && line[i+1] == '/' {
			break
		}
		if c == '{' {
			delta++
		} else if c == '}' {
			delta--
		}
	}
	return delta
}

// --- Python (Flask & FastAPI) ---

var (
	rePyRouterDecl    = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*)\s*=\s*(APIRouter|Blueprint)\s*\(([^)]*)\)`)
	rePyPrefixArg     = regexp.MustCompile(`(?:url_prefix|prefix)\s*=\s*["']([^"']+)["']`)
	rePyIncludeRouter = regexp.MustCompile(`(?:include_router|register_blueprint)\s*\(\s*([A-Za-z_][A-Za-z0-9_.]*)[^)]*(?:prefix|url_prefix)\s*=\s*["']([^"']+)["']`)
	rePyDecorator     = regexp.MustCompile(`^\s*@([A-Za-z_][A-Za-z0-9_]*)\.(route|get|post|put|delete|patch|head|options)\s*\((.*)\)`)
	rePyMethods       = regexp.MustCompile(`methods\s*=\s*[\[\(]([^\]\)]+)[\]\)]`)
	rePyDef           = regexp.MustCompile(`^\s*(?:async\s+)?def\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
)

func discoverPythonEndpoints(files []endpointSourceFile) []Endpoint {
	// Pass 1: collect cross-file mount prefixes like app.include_router(users.router, prefix="/api/v1")
	mountPrefixes := make(map[string]string)
	for _, f := range files {
		for _, m := range rePyIncludeRouter.FindAllStringSubmatch(f.text, -1) {
			target := m[1]
			prefix := m[2]
			mountPrefixes[target] = prefix
			if dot := strings.LastIndex(target, "."); dot >= 0 {
				mountPrefixes[target[dot+1:]] = prefix
			}
		}
	}

	var endpoints []Endpoint
	for _, f := range files {
		hasFastAPI := strings.Contains(f.text, "fastapi") || strings.Contains(f.text, "FastAPI") || strings.Contains(f.text, "APIRouter")
		hasFlask := strings.Contains(f.text, "flask") || strings.Contains(f.text, "Flask") || strings.Contains(f.text, "Blueprint")
		if !hasFastAPI && !hasFlask && !strings.Contains(f.text, ".route(") {
			continue
		}

		// Local router prefixes & kinds.
		localPrefixes := make(map[string]string)
		routerFramework := make(map[string]string)
		for _, m := range rePyRouterDecl.FindAllStringSubmatch(f.text, -1) {
			varName, ctor, args := m[1], m[2], m[3]
			if ctor == "APIRouter" {
				routerFramework[varName] = "FastAPI"
			} else {
				routerFramework[varName] = "Flask"
			}
			if pm := rePyPrefixArg.FindStringSubmatch(args); len(pm) > 1 {
				localPrefixes[varName] = pm[1]
			}
		}

		lines := strings.Split(f.text, "\n")
		type pendingPyRoute struct {
			receiver  string
			framework string
			methods   []string
			path      string
			line      int
		}
		var pending []pendingPyRoute

		for lineNum, raw := range lines {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			if dm := rePyDecorator.FindStringSubmatch(raw); len(dm) > 0 {
				recv, verb, args := dm[1], strings.ToLower(dm[2]), dm[3]
				routePaths := extractFirstQuotedString(args)
				if routePaths == "" && !strings.Contains(args, `""`) && !strings.Contains(args, `''`) {
					continue
				}
				var methods []string
				if verb == "route" {
					if mm := rePyMethods.FindStringSubmatch(args); len(mm) > 1 {
						for _, s := range extractAllQuotedStrings(mm[1]) {
							methods = append(methods, strings.ToUpper(s))
						}
					}
					if len(methods) == 0 {
						methods = []string{"GET"}
					}
				} else {
					methods = []string{strings.ToUpper(verb)}
				}
				fw := routerFramework[recv]
				if fw == "" {
					if hasFastAPI && (!hasFlask || verb != "route") {
						fw = "FastAPI"
					} else {
						fw = "Flask"
					}
				}
				pending = append(pending, pendingPyRoute{
					receiver:  recv,
					framework: fw,
					methods:   methods,
					path:      routePaths,
					line:      lineNum,
				})
				continue
			}
			if len(pending) > 0 {
				if defm := rePyDef.FindStringSubmatch(raw); len(defm) > 1 {
					handler := defm[1]
					for _, pr := range pending {
						prefix := joinEndpointPaths(mountPrefixes[pr.receiver], localPrefixes[pr.receiver])
						full := joinEndpointPaths(prefix, pr.path)
						for _, method := range pr.methods {
							endpoints = append(endpoints, Endpoint{
								Method:    method,
								Path:      full,
								Framework: pr.framework,
								Handler:   handler,
								File:      f.rel,
								Line:      lineNum,
							})
						}
					}
					pending = nil
				} else if !strings.HasPrefix(trimmed, "@") {
					pending = nil
				}
			}
		}
	}
	return endpoints
}

func extractFirstQuotedString(s string) string {
	m := reQuotedString.FindStringSubmatch(s)
	if len(m) == 0 {
		return ""
	}
	if m[1] != "" {
		return m[1]
	}
	return m[2]
}

// --- PHP (Laravel & Symfony) ---

var (
	reLaravelRoute   = regexp.MustCompile(`Route::(get|post|put|delete|patch|options|any)\s*\(\s*['"]([^'"]*)['"]\s*,\s*([^)]+)\)`)
	reLaravelMatch   = regexp.MustCompile(`Route::match\s*\(\s*\[([^\]]+)\]\s*,\s*['"]([^'"]*)['"]\s*,\s*([^)]+)\)`)
	reLaravelPrefix  = regexp.MustCompile(`Route::(?:prefix\s*\(\s*['"]([^'"]+)['"]\s*\)|group\s*\(\s*\[\s*['"]prefix['"]\s*=>\s*['"]([^'"]+)['"])`)
	reSymfonyRoute   = regexp.MustCompile(`#\[Route\s*\(([^)]*)\)\]`)
	reSymfonyMethods = regexp.MustCompile(`methods\s*:\s*\[([^\]]+)\]`)
	rePHPClass       = regexp.MustCompile(`\bclass\s+([A-Za-z_][A-Za-z0-9_]*)`)
	rePHPFunction    = regexp.MustCompile(`\bfunction\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
)

func discoverPHPEndpoints(files []endpointSourceFile) []Endpoint {
	var endpoints []Endpoint
	for _, f := range files {
		if !strings.Contains(f.text, "Route::") && !strings.Contains(f.text, "#[Route") {
			continue
		}
		lines := strings.Split(f.text, "\n")

		// Laravel prefix stack tied to brace depth.
		type prefixFrame struct {
			prefix string
			depth  int
		}
		var prefixStack []prefixFrame
		braceDepth := 0

		// Symfony class/method attribute tracking.
		currentClass := ""
		classPrefix := ""
		var pendingSymfony []springRouteAnnotation

		for lineNum, raw := range lines {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" || strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "*") {
				continue
			}

			// Laravel prefix detection.
			if pm := reLaravelPrefix.FindStringSubmatch(trimmed); len(pm) > 0 {
				pfx := pm[1]
				if pfx == "" {
					pfx = pm[2]
				}
				if pfx != "" {
					prefixStack = append(prefixStack, prefixFrame{prefix: pfx, depth: braceDepth + 1})
				}
			}

			currentLaravelPrefix := func() string {
				parts := make([]string, 0, len(prefixStack))
				for _, pf := range prefixStack {
					parts = append(parts, pf.prefix)
				}
				return joinEndpointPaths(parts...)
			}

			// Laravel Route::get/post/...
			if lm := reLaravelRoute.FindStringSubmatch(trimmed); len(lm) > 0 {
				verb := strings.ToUpper(lm[1])
				routePath := joinEndpointPaths(currentLaravelPrefix(), lm[2])
				handler := cleanPHPHandler(lm[3])
				endpoints = append(endpoints, Endpoint{
					Method:    verb,
					Path:      routePath,
					Framework: "Laravel",
					Handler:   handler,
					File:      f.rel,
					Line:      lineNum,
				})
			} else if mm := reLaravelMatch.FindStringSubmatch(trimmed); len(mm) > 0 {
				methods := extractAllQuotedStrings(mm[1])
				routePath := joinEndpointPaths(currentLaravelPrefix(), mm[2])
				handler := cleanPHPHandler(mm[3])
				for _, verb := range methods {
					endpoints = append(endpoints, Endpoint{
						Method:    strings.ToUpper(verb),
						Path:      routePath,
						Framework: "Laravel",
						Handler:   handler,
						File:      f.rel,
						Line:      lineNum,
					})
				}
			}

			// Symfony #[Route(...)]
			if sm := reSymfonyRoute.FindAllStringSubmatch(trimmed, -1); len(sm) > 0 {
				for _, m := range sm {
					args := m[1]
					routePath := extractFirstQuotedString(args)
					var methods []string
					if mm := reSymfonyMethods.FindStringSubmatch(args); len(mm) > 1 {
						for _, v := range extractAllQuotedStrings(mm[1]) {
							methods = append(methods, strings.ToUpper(v))
						}
					}
					if len(methods) == 0 {
						methods = []string{"ANY"}
					}
					pendingSymfony = append(pendingSymfony, springRouteAnnotation{
						methods: methods,
						paths:   []string{routePath},
						line:    lineNum,
					})
				}
			}

			if cm := rePHPClass.FindStringSubmatch(trimmed); len(cm) > 1 {
				currentClass = cm[1]
				classPrefix = ""
				if len(pendingSymfony) > 0 {
					classPrefix = pendingSymfony[len(pendingSymfony)-1].paths[0]
					pendingSymfony = nil
				}
			} else if fm := rePHPFunction.FindStringSubmatch(trimmed); len(fm) > 1 && len(pendingSymfony) > 0 {
				fnName := fm[1]
				handler := fnName
				if currentClass != "" {
					handler = currentClass + "::" + fnName
				}
				for _, ann := range pendingSymfony {
					full := joinEndpointPaths(classPrefix, ann.paths[0])
					for _, verb := range ann.methods {
						endpoints = append(endpoints, Endpoint{
							Method:    verb,
							Path:      full,
							Framework: "Symfony",
							Handler:   handler,
							File:      f.rel,
							Line:      lineNum,
						})
					}
				}
				pendingSymfony = nil
			}

			braceDepth += countBracesOutsideStrings(trimmed)
			for len(prefixStack) > 0 && braceDepth < prefixStack[len(prefixStack)-1].depth {
				prefixStack = prefixStack[:len(prefixStack)-1]
			}
		}
	}
	return endpoints
}

func cleanPHPHandler(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "function") || strings.HasPrefix(raw, "fn") {
		return "closure"
	}
	if strings.HasPrefix(raw, "[") {
		raw = strings.Trim(raw, "[] ")
		parts := strings.Split(raw, ",")
		if len(parts) >= 2 {
			cls := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(parts[0]), "::class"))
			meth := strings.Trim(strings.TrimSpace(parts[1]), `"'`)
			return cls + "::" + meth
		}
	}
	return strings.Trim(raw, `"' `)
}

// --- JS / TS (Express / Fastify / Hono / Elysia) ---

var (
	reJSRouteCall    = regexp.MustCompile(`\b([A-Za-z_$][A-Za-z0-9_$]*)\.(get|post|put|delete|patch|options|head|all)\s*\(\s*['"` + "`" + `]([^'"` + "`" + `]*)['"` + "`" + `]\s*(?:,\s*([A-Za-z_$][A-Za-z0-9_$.]*))?`)
	reJSUsePrefix    = regexp.MustCompile(`\b[A-Za-z_$][A-Za-z0-9_$]*\.use\s*\(\s*['"]([^'"]+)['"]\s*,\s*([A-Za-z_$][A-Za-z0-9_$]*)`)
	reJSHonoBase     = regexp.MustCompile(`\b([A-Za-z_$][A-Za-z0-9_$]*)\s*=\s*new\s+Hono\s*\([^)]*\)(?:\s*\.basePath\s*\(\s*['"]([^'"]+)['"]\s*\))?`)
	reJSElysiaBase   = regexp.MustCompile(`\b([A-Za-z_$][A-Za-z0-9_$]*)\s*=\s*new\s+Elysia\s*\(\s*\{[^}]*prefix\s*:\s*['"]([^'"]+)['"]`)
	reJSFastifyRoute = regexp.MustCompile(`\.route\s*\(\s*\{([^}]+)\}`)
)

var jsIgnoredReceivers = map[string]bool{
	"map": true, "set": true, "cache": true, "headers": true, "searchparams": true,
	"urlsearchparams": true, "localstorage": true, "sessionstorage": true, "reflect": true,
	"formdata": true, "cookies": true, "store": true, "config": true, "env": true,
	"process": true, "document": true, "window": true, "object": true, "array": true,
}

func detectJSFramework(text string) string {
	lower := strings.ToLower(text)
	switch {
	case strings.Contains(lower, "'hono'") || strings.Contains(lower, `"hono"`) || strings.Contains(text, "new Hono"):
		return "Hono"
	case strings.Contains(lower, "'elysia'") || strings.Contains(lower, `"elysia"`) || strings.Contains(text, "new Elysia"):
		return "Elysia"
	case strings.Contains(lower, "'fastify'") || strings.Contains(lower, `"fastify"`):
		return "Fastify"
	case strings.Contains(lower, "'express'") || strings.Contains(lower, `"express"`) || strings.Contains(text, "express.Router"):
		return "Express"
	default:
		return ""
	}
}

func discoverJSEndpoints(files []endpointSourceFile) []Endpoint {
	// Pass 1: collect router prefixes mounted via app.use('/prefix', routerVar).
	routerPrefixes := make(map[string]string)
	for _, f := range files {
		for _, m := range reJSUsePrefix.FindAllStringSubmatch(f.text, -1) {
			routerPrefixes[m[2]] = m[1]
		}
	}

	var endpoints []Endpoint
	for _, f := range files {
		fw := detectJSFramework(f.text)
		if fw == "" {
			continue
		}
		localPrefixes := make(map[string]string)
		for _, m := range reJSHonoBase.FindAllStringSubmatch(f.text, -1) {
			if m[2] != "" {
				localPrefixes[m[1]] = m[2]
			}
		}
		for _, m := range reJSElysiaBase.FindAllStringSubmatch(f.text, -1) {
			localPrefixes[m[1]] = m[2]
		}

		lines := strings.Split(f.text, "\n")
		for lineNum, raw := range lines {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" || strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "*") {
				continue
			}
			for _, m := range reJSRouteCall.FindAllStringSubmatch(trimmed, -1) {
				recv, verb, routePath, handler := m[1], strings.ToUpper(m[2]), m[3], m[4]
				if jsIgnoredReceivers[strings.ToLower(recv)] {
					continue
				}
				if !strings.HasPrefix(routePath, "/") && localPrefixes[recv] == "" && routerPrefixes[recv] == "" {
					continue
				}
				if verb == "ALL" {
					verb = "ANY"
				}
				full := joinEndpointPaths(routerPrefixes[recv], localPrefixes[recv], routePath)
				if handler == "" || handler == "async" || handler == "function" {
					handler = recv + "." + strings.ToLower(verb)
				}
				endpoints = append(endpoints, Endpoint{
					Method:    verb,
					Path:      full,
					Framework: fw,
					Handler:   handler,
					File:      f.rel,
					Line:      lineNum,
				})
			}

			// Fastify .route({ method: 'GET', url: '/path', handler: ... })
			if fw == "Fastify" {
				if fm := reJSFastifyRoute.FindStringSubmatch(trimmed); len(fm) > 1 {
					body := fm[1]
					if um := reFastifyURL.FindStringSubmatch(body); len(um) > 1 {
						verb := "GET"
						if mm := reFastifyMethod.FindStringSubmatch(body); len(mm) > 1 {
							verb = strings.ToUpper(mm[1])
						}
						handler := "route"
						if hm := reFastifyHandler.FindStringSubmatch(body); len(hm) > 1 {
							handler = hm[1]
						}
						endpoints = append(endpoints, Endpoint{
							Method:    verb,
							Path:      normalizeEndpointPath(um[1]),
							Framework: "Fastify",
							Handler:   handler,
							File:      f.rel,
							Line:      lineNum,
						})
					}
				}
			}
		}
	}
	return endpoints
}

// --- Go (net/http, gin, chi, echo) ---

var (
	reGoHTTPHandle  = regexp.MustCompile(`\b[A-Za-z_][A-Za-z0-9_.]*\.(HandleFunc|Handle)\s*\(\s*"([^"]+)"\s*,\s*([^,)]+)`)
	reGoGroupAssign = regexp.MustCompile(`\b([A-Za-z_][A-Za-z0-9_]*)\s*:?=\s*([A-Za-z_][A-Za-z0-9_]*)\.Group\s*\(\s*"([^"]+)"`)
	reGoChiRoute    = regexp.MustCompile(`\b([A-Za-z_][A-Za-z0-9_]*)\.Route\s*\(\s*"([^"]+)"`)
	reGoFramework   = regexp.MustCompile(`\b([A-Za-z_][A-Za-z0-9_]*)\.(GET|POST|PUT|DELETE|PATCH|HEAD|OPTIONS|Any|Get|Post|Put|Delete|Patch|Head|Options)\s*\(\s*"([^"]*)"\s*,\s*([^,)]+)`)
	reGoMethodVerb  = regexp.MustCompile(`^(GET|POST|PUT|DELETE|PATCH|HEAD|OPTIONS)\s+(.+)$`)
)

func discoverGoEndpoints(files []endpointSourceFile) []Endpoint {
	var endpoints []Endpoint
	for _, f := range files {
		hasNetHTTP := strings.Contains(f.text, `"net/http"`)
		hasGin := strings.Contains(f.text, "github.com/gin-gonic/gin")
		hasEcho := strings.Contains(f.text, "github.com/labstack/echo")
		hasChi := strings.Contains(f.text, "github.com/go-chi/chi")
		if !hasNetHTTP && !hasGin && !hasEcho && !hasChi {
			continue
		}

		groupPrefixes := make(map[string]string)
		type chiFrame struct {
			prefix string
			depth  int
		}
		var chiStack []chiFrame
		braceDepth := 0

		lines := strings.Split(f.text, "\n")
		for lineNum, raw := range lines {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" || strings.HasPrefix(trimmed, "//") {
				continue
			}

			if gm := reGoGroupAssign.FindStringSubmatch(trimmed); len(gm) > 0 {
				varName, parent, pfx := gm[1], gm[2], gm[3]
				groupPrefixes[varName] = joinEndpointPaths(groupPrefixes[parent], pfx)
			}
			if cm := reGoChiRoute.FindStringSubmatch(trimmed); len(cm) > 0 {
				chiStack = append(chiStack, chiFrame{prefix: cm[2], depth: braceDepth + 1})
			}

			chiPrefix := func() string {
				parts := make([]string, 0, len(chiStack))
				for _, cf := range chiStack {
					parts = append(parts, cf.prefix)
				}
				return joinEndpointPaths(parts...)
			}

			if hm := reGoHTTPHandle.FindStringSubmatch(trimmed); len(hm) > 0 {
				pattern := strings.TrimSpace(hm[2])
				handler := cleanGoHandler(hm[3])
				verb := "ANY"
				routePath := pattern
				if vm := reGoMethodVerb.FindStringSubmatch(pattern); len(vm) > 0 {
					verb = vm[1]
					routePath = strings.TrimSpace(vm[2])
				}
				endpoints = append(endpoints, Endpoint{
					Method:    verb,
					Path:      normalizeEndpointPath(routePath),
					Framework: "Go",
					Handler:   handler,
					File:      f.rel,
					Line:      lineNum,
				})
			} else if (hasGin || hasEcho || hasChi) && reGoFramework.MatchString(trimmed) {
				if fm := reGoFramework.FindStringSubmatch(trimmed); len(fm) > 0 {
					recv, rawVerb, routePath, handler := fm[1], fm[2], fm[3], cleanGoHandler(fm[4])
					verb := strings.ToUpper(rawVerb)
					if verb == "ANY" {
						verb = "ANY"
					}
					prefix := groupPrefixes[recv]
					if len(chiStack) > 0 {
						prefix = joinEndpointPaths(prefix, chiPrefix())
					}
					fw := "Go"
					switch {
					case hasGin:
						fw = "Go (Gin)"
					case hasEcho:
						fw = "Go (Echo)"
					case hasChi:
						fw = "Go (Chi)"
					}
					endpoints = append(endpoints, Endpoint{
						Method:    verb,
						Path:      joinEndpointPaths(prefix, routePath),
						Framework: fw,
						Handler:   handler,
						File:      f.rel,
						Line:      lineNum,
					})
				}
			}

			braceDepth += countBracesOutsideStrings(trimmed)
			for len(chiStack) > 0 && braceDepth < chiStack[len(chiStack)-1].depth {
				chiStack = chiStack[:len(chiStack)-1]
			}
		}
	}
	return endpoints
}

func cleanGoHandler(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "func(") || strings.HasPrefix(raw, "func (") {
		return "func"
	}
	return strings.TrimRight(raw, ")")
}
