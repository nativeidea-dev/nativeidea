package workspace

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/bmatcuk/doublestar/v4"
)

// EndpointProtocol identifies the transport or schema protocol of a discovered endpoint.
type EndpointProtocol string

const (
	EndpointProtocolHTTP      EndpointProtocol = "HTTP"
	EndpointProtocolWebSocket EndpointProtocol = "WebSocket"
	EndpointProtocolGraphQL   EndpointProtocol = "GraphQL"
	EndpointProtocolGRPC      EndpointProtocol = "gRPC"
	EndpointProtocolOpenAPI   EndpointProtocol = "OpenAPI"
)

// EndpointDirection distinguishes incoming server handlers, outgoing client calls, and API spec definitions.
type EndpointDirection string

const (
	EndpointDirectionServer EndpointDirection = "server"
	EndpointDirectionClient EndpointDirection = "client"
	EndpointDirectionSpec   EndpointDirection = "spec"
)

// EndpointParam describes a path, query, header, cookie, or GraphQL argument parameter.
type EndpointParam struct {
	Name        string
	In          string // "path", "query", "header", "cookie", "argument"
	Type        string
	Required    bool
	Default     string
	Description string
}

// EndpointField describes one property inside a request/response DTO, struct, proto message, or OpenAPI schema.
type EndpointField struct {
	Name     string
	Type     string
	Required bool
	Example  string
	Children []EndpointField
}

// Equal compares two EndpointField trees.
func (f EndpointField) Equal(o EndpointField) bool {
	return f.Name == o.Name &&
		f.Type == o.Type &&
		f.Required == o.Required &&
		f.Example == o.Example &&
		slices.EqualFunc(f.Children, o.Children, EndpointField.Equal)
}

// Clone returns a deep copy of f including nested Children.
func (f EndpointField) Clone() EndpointField {
	cp := f
	if len(f.Children) > 0 {
		cp.Children = make([]EndpointField, len(f.Children))
		for i, ch := range f.Children {
			cp.Children[i] = ch.Clone()
		}
	}
	return cp
}

// EndpointBody describes the request payload schema and synthesized sample JSON.
type EndpointBody struct {
	ContentType string
	TypeName    string
	Fields      []EndpointField
	SampleJSON  string
}

// Clone returns a deep copy of b (or nil if b is nil).
func (b *EndpointBody) Clone() *EndpointBody {
	if b == nil {
		return nil
	}
	cp := *b
	if len(b.Fields) > 0 {
		cp.Fields = make([]EndpointField, len(b.Fields))
		for i, f := range b.Fields {
			cp.Fields[i] = f.Clone()
		}
	}
	return &cp
}

// Equal compares two optional EndpointBody values.
func (b *EndpointBody) Equal(o *EndpointBody) bool {
	if b == o {
		return true
	}
	if b == nil || o == nil {
		return false
	}
	return b.ContentType == o.ContentType &&
		b.TypeName == o.TypeName &&
		b.SampleJSON == o.SampleJSON &&
		slices.EqualFunc(b.Fields, o.Fields, EndpointField.Equal)
}

// EndpointResponse describes a documented or inferred response status and schema.
type EndpointResponse struct {
	Status      string // "200", "201", "0 (OK)", etc.
	ContentType string
	TypeName    string
	Description string
	Fields      []EndpointField
}

// Equal compares two EndpointResponse values.
func (r EndpointResponse) Equal(o EndpointResponse) bool {
	return r.Status == o.Status &&
		r.ContentType == o.ContentType &&
		r.TypeName == o.TypeName &&
		r.Description == o.Description &&
		slices.EqualFunc(r.Fields, o.Fields, EndpointField.Equal)
}

// Clone returns a deep copy of r including nested Fields.
func (r EndpointResponse) Clone() EndpointResponse {
	cp := r
	if len(r.Fields) > 0 {
		cp.Fields = make([]EndpointField, len(r.Fields))
		for i, f := range r.Fields {
			cp.Fields[i] = f.Clone()
		}
	}
	return cp
}

// Endpoint describes one API endpoint discovered in a project's source or specification files.
type Endpoint struct {
	Method      string            // GET, POST, PUT, DELETE, PATCH, HEAD, OPTIONS, ANY, WS, RPC, QUERY, MUTATION, SUBSCRIPTION
	Path        string            // Full resolved path, e.g. /api/users/{id}
	Framework   string            // Spring, Spring WebFlux, Spring Client, JAX-RS, Flask, FastAPI, Django, Laravel, Symfony, Express, NestJS, Fastify, Hono, Elysia, Next.js, Go, Go (Gin), Go (Echo), Go (Fiber), Go (Chi), Go (Gorilla Mux), gRPC, GraphQL, OpenAPI, ...
	Protocol    EndpointProtocol  // HTTP, WebSocket, GraphQL, gRPC, OpenAPI
	Direction   EndpointDirection // server, client, spec
	Module      string            // Nearest workspace module name
	Handler     string            // Controller.method, handler function, or operationId
	File        string            // Project-relative slash path
	Line        int               // Zero-based line number for editor navigation
	Column      int               // Zero-based UTF-16 column
	BaseURL     string            // Optional inferred base URL (defaults to http://localhost:8080)
	Summary     string            // Short one-line summary from doc comment or OpenAPI
	Description string            // Full documentation comment / description
	Tags        []string          // Grouping tags (e.g., OpenAPI tags, gRPC service, GraphQL root)
	Consumes    []string          // Accepted request media types
	Produces    []string          // Returned response media types
	Params      []EndpointParam   // Path, query, header, cookie, or GraphQL argument parameters
	RequestBody *EndpointBody     // Request body schema & synthesized JSON sample
	Responses   []EndpointResponse
	Deprecated  bool
	SourceKind  string // "code", "openapi", "proto", "graphql"
}

// ID returns a stable unique identifier for UI lists and selection.
func (e Endpoint) ID() string {
	return fmt.Sprintf("%s|%s|%s|%s|%s|%d|%s", e.Protocol, e.Direction, e.Method, e.Path, e.File, e.Line, e.Handler)
}

// Equal compares two Endpoint values deeply for reactive UI signals.
func (e Endpoint) Equal(o Endpoint) bool {
	return e.Method == o.Method &&
		e.Path == o.Path &&
		e.Framework == o.Framework &&
		e.Protocol == o.Protocol &&
		e.Direction == o.Direction &&
		e.Module == o.Module &&
		e.Handler == o.Handler &&
		e.File == o.File &&
		e.Line == o.Line &&
		e.Column == o.Column &&
		e.BaseURL == o.BaseURL &&
		e.Summary == o.Summary &&
		e.Description == o.Description &&
		e.Deprecated == o.Deprecated &&
		e.SourceKind == o.SourceKind &&
		slices.Equal(e.Tags, o.Tags) &&
		slices.Equal(e.Consumes, o.Consumes) &&
		slices.Equal(e.Produces, o.Produces) &&
		slices.Equal(e.Params, o.Params) &&
		e.RequestBody.Equal(o.RequestBody) &&
		slices.EqualFunc(e.Responses, o.Responses, EndpointResponse.Equal)
}

// Clone returns a deep copy of e so callers and cross-file hydrators never mutate cached entries.
func (e Endpoint) Clone() Endpoint {
	cp := e
	cp.Tags = slices.Clone(e.Tags)
	cp.Consumes = slices.Clone(e.Consumes)
	cp.Produces = slices.Clone(e.Produces)
	cp.Params = slices.Clone(e.Params)
	cp.RequestBody = e.RequestBody.Clone()
	if len(e.Responses) > 0 {
		cp.Responses = make([]EndpointResponse, len(e.Responses))
		for i, r := range e.Responses {
			cp.Responses[i] = r.Clone()
		}
	}
	return cp
}

const (
	endpointMaxFiles       = 4000
	endpointMaxFileSize    = 512 << 10
	endpointMaxDirDepth    = 32
	endpointMaxWalkEntries = 50000
)

var endpointSkipDirs = map[string]bool{
	".git":          true,
	".hg":           true,
	".svn":          true,
	".idea":         true,
	".vscode":       true,
	"node_modules":  true,
	"vendor":        true,
	"target":        true,
	"build":         true,
	"dist":          true,
	"out":           true,
	"bin":           true,
	"obj":           true,
	"__pycache__":   true,
	".venv":         true,
	"venv":          true,
	".mypy_cache":   true,
	".pytest_cache": true,
	".next":         true,
	".nuxt":         true,
	".gradle":       true,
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

// GitignoreMatcher evaluates root .gitignore rules for project-relative slash paths.
type GitignoreMatcher struct {
	rules []gitignoreRule
}

// LoadGitignoreMatcher loads root .gitignore rules from overlays (if present) or rootFS.
func LoadGitignoreMatcher(rootFS *os.Root, overlays map[string]string) *GitignoreMatcher {
	var rules []gitignoreRule
	if giText, ok := overlays[".gitignore"]; ok {
		if len(giText) <= endpointMaxFileSize {
			rules = parseGitignore(giText)
		}
	} else if data, ok := readEndpointRootFile(rootFS, ".gitignore", endpointMaxFileSize); ok {
		rules = parseGitignore(string(data))
	}
	return &GitignoreMatcher{rules: rules}
}

// Match reports whether the project-relative slash path is matched by .gitignore rules.
func (m *GitignoreMatcher) Match(rel string, isDir bool) bool {
	if m == nil {
		return false
	}
	return matchesGitignore(m.rules, rel, isDir)
}

func isEndpointSourceExt(ext string) bool {
	switch ext {
	case ".java", ".kt", ".py", ".php", ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".mts", ".cts", ".go", ".proto", ".yaml", ".yml", ".json":
		return true
	default:
		return false
	}
}

func isSpecOrConfigExt(ext string) bool {
	return ext == ".yaml" || ext == ".yml" || ext == ".json"
}

// --- Incremental Endpoint Index ---

type cachedEndpointFile struct {
	size        int64
	modTimeNano int64
	hash        uint64
	isOverlay   bool
	ext         string

	endpoints   []Endpoint
	springTypes []springTypeInfo
	pyRoutes    []pythonPendingExport
	pyMounts    map[string]string
	jsRoutes    []jsPendingExport
	jsMounts    map[string]string
	dtos        map[string][]EndpointField
	portHint    string
}

type pythonPendingExport struct {
	ep                Endpoint
	receiver          string
	localPrefix       string
	rawPath           string
	bodyTypeCandidate string
}

type jsPendingExport struct {
	ep          Endpoint
	receiver    string
	localPrefix string
	rawPath     string
}

// EndpointIndex caches per-file endpoint analysis results keyed by file size,
// modification time, and overlay content hash so repeated scans on large projects
// only re-parse changed files while remaining safe for concurrent access.
type EndpointIndex struct {
	mu               sync.Mutex
	rootPath         string
	entries          map[string]cachedEndpointFile
	graphqlSig       uint64
	graphqlReady     bool
	graphqlEndpoints []Endpoint
}

// NewEndpointIndex creates an empty incremental endpoint index.
func NewEndpointIndex() *EndpointIndex {
	return &EndpointIndex{
		entries: make(map[string]cachedEndpointFile),
	}
}

// Invalidate drops cached entries (all if paths is empty, or only the named relative paths).
func (idx *EndpointIndex) Invalidate(paths ...string) {
	if idx == nil {
		return
	}
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if len(paths) == 0 {
		clear(idx.entries)
		idx.graphqlReady = false
		idx.graphqlEndpoints = nil
		return
	}
	for _, p := range paths {
		clean := filepath.ToSlash(filepath.Clean(p))
		delete(idx.entries, clean)
		if IsGraphQLFile(clean) || IsGraphQLConfig(clean) {
			idx.graphqlReady = false
			idx.graphqlEndpoints = nil
		}
	}
}

func fnv64aString(s string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(s))
	return h.Sum64()
}

// readEndpointRootFile safely reads a regular, non-symlink file inside rootFS with a hard byte limit.
func readEndpointRootFile(rootFS *os.Root, slashRel string, maxBytes int64) ([]byte, bool) {
	if rootFS == nil || slashRel == "" {
		return nil, false
	}
	nativeRel := filepath.FromSlash(filepath.Clean(slashRel))
	if !filepath.IsLocal(nativeRel) {
		return nil, false
	}
	info, err := rootFS.Lstat(nativeRel)
	if err != nil || info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() > maxBytes {
		return nil, false
	}
	f, err := rootFS.Open(nativeRel)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || int64(len(data)) > maxBytes {
		return nil, false
	}
	return data, true
}

func cloneEndpointSlice(in []Endpoint) []Endpoint {
	if len(in) == 0 {
		return nil
	}
	out := make([]Endpoint, len(in))
	for i, ep := range in {
		out[i] = ep.Clone()
	}
	return out
}

// DiscoverEndpoints scans project source and specification files (merging unsaved overlays)
// and extracts endpoints across HTTP/REST, WebSocket, GraphQL, gRPC, and OpenAPI/Swagger.
func DiscoverEndpoints(ctx context.Context, root *Folder, overlays map[string]string) ([]Endpoint, error) {
	return NewEndpointIndex().Discover(ctx, root, overlays)
}

// Discover performs incremental endpoint discovery against root using the index cache.
func (idx *EndpointIndex) Discover(ctx context.Context, root *Folder, overlays map[string]string) ([]Endpoint, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if root == nil || root.Path == "" {
		return nil, nil
	}

	rootFS, err := os.OpenRoot(root.Path)
	if err != nil {
		return nil, nil
	}
	defer rootFS.Close()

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
		if len(giText) <= endpointMaxFileSize {
			ignoreRules = parseGitignore(giText)
		}
	} else if data, ok := readEndpointRootFile(rootFS, ".gitignore", endpointMaxFileSize); ok {
		ignoreRules = parseGitignore(string(data))
	}

	// Snapshot existing cache for this root so filesystem I/O happens without holding idx.mu.
	idx.mu.Lock()
	if idx.rootPath != root.Path {
		idx.rootPath = root.Path
		idx.entries = make(map[string]cachedEndpointFile)
		idx.graphqlReady = false
		idx.graphqlEndpoints = nil
	}
	prevCache := maps.Clone(idx.entries)
	prevGraphQLReady := idx.graphqlReady
	prevGraphQLSig := idx.graphqlSig
	prevGraphQLEndpoints := cloneEndpointSlice(idx.graphqlEndpoints)
	idx.mu.Unlock()

	nextCache := make(map[string]cachedEndpointFile, len(prevCache))
	seen := make(map[string]bool)
	scannedCount := 0
	walkedEntries := 0
	var graphqlSigParts []string

	processFile := func(slashRel, ext, text string, size, modNano int64, hash uint64, isOverlay bool) {
		f := endpointSourceFile{rel: slashRel, ext: ext, text: text}
		entry := parseSingleEndpointFile(f)
		entry.size = size
		entry.modTimeNano = modNano
		entry.hash = hash
		entry.isOverlay = isOverlay
		entry.ext = ext
		nextCache[slashRel] = entry
	}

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
		walkedEntries++
		if walkedEntries > endpointMaxWalkEntries {
			return fs.SkipAll
		}
		// Never follow symlinks (prevents workspace escape and directory cycles).
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		rel, err := filepath.Rel(root.Path, p)
		if err != nil {
			return nil
		}
		slashRel := filepath.ToSlash(rel)
		name := d.Name()
		if d.IsDir() {
			if strings.Count(slashRel, "/") >= endpointMaxDirDepth ||
				endpointSkipDirs[name] || root.HiddenPath(slashRel) || matchesGitignore(ignoreRules, slashRel, true) {
				return filepath.SkipDir
			}
			return nil
		}
		if root.HiddenPath(slashRel) || matchesGitignore(ignoreRules, slashRel, false) {
			return nil
		}
		// Track GraphQL files for incremental GraphQL bridge caching.
		if IsGraphQLFile(name) || IsGraphQLConfig(name) {
			if ov, ok := normalizedOverlays[slashRel]; ok {
				graphqlSigParts = append(graphqlSigParts, fmt.Sprintf("ov:%s:%d:%x", slashRel, len(ov), fnv64aString(ov)))
			} else if info, statErr := d.Info(); statErr == nil && info.Mode().IsRegular() {
				graphqlSigParts = append(graphqlSigParts, fmt.Sprintf("fs:%s:%d:%d", slashRel, info.Size(), info.ModTime().UnixNano()))
			}
		}
		if scannedCount >= endpointMaxFiles {
			return fs.SkipAll
		}
		ext := strings.ToLower(filepath.Ext(name))
		if !isEndpointSourceExt(ext) {
			return nil
		}
		if ext == ".go" && strings.HasSuffix(strings.ToLower(name), "_test.go") {
			return nil
		}
		// Skip large/unrelated JSON/YAML lockfiles early.
		if isSpecOrConfigExt(ext) && isIgnoredJSONYAMLName(strings.ToLower(name)) {
			return nil
		}
		seen[slashRel] = true
		scannedCount++

		if overlay, ok := normalizedOverlays[slashRel]; ok {
			if len(overlay) > endpointMaxFileSize {
				return nil
			}
			h := fnv64aString(overlay)
			if cached, hit := prevCache[slashRel]; hit && cached.isOverlay && cached.hash == h && cached.size == int64(len(overlay)) {
				nextCache[slashRel] = cached
				return nil
			}
			processFile(slashRel, ext, overlay, int64(len(overlay)), 0, h, true)
			return nil
		}

		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() > endpointMaxFileSize {
			return nil
		}
		modNano := info.ModTime().UnixNano()
		if cached, hit := prevCache[slashRel]; hit && !cached.isOverlay && cached.size == info.Size() && cached.modTimeNano == modNano {
			nextCache[slashRel] = cached
			return nil
		}
		data, ok := readEndpointRootFile(rootFS, slashRel, endpointMaxFileSize)
		if !ok {
			return nil
		}
		processFile(slashRel, ext, string(data), int64(len(data)), modNano, 0, false)
		return nil
	})
	if walkErr != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}

	// Include unsaved overlay files that may not exist on disk yet.
	for slashRel, text := range normalizedOverlays {
		if IsGraphQLFile(slashRel) || IsGraphQLConfig(slashRel) {
			if !seen[slashRel] {
				graphqlSigParts = append(graphqlSigParts, fmt.Sprintf("ov-new:%s:%d:%x", slashRel, len(text), fnv64aString(text)))
			}
		}
		if seen[slashRel] || scannedCount >= endpointMaxFiles {
			continue
		}
		if len(text) > endpointMaxFileSize {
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
		scannedCount++
		h := fnv64aString(text)
		if cached, hit := prevCache[slashRel]; hit && cached.isOverlay && cached.hash == h && cached.size == int64(len(text)) {
			nextCache[slashRel] = cached
			continue
		}
		processFile(slashRel, ext, text, int64(len(text)), 0, h, true)
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// Incremental GraphQL bridge: only re-run DiscoverGraphQL when GraphQL files or configs changed.
	slices.Sort(graphqlSigParts)
	graphqlSig := fnv64aString(strings.Join(graphqlSigParts, "\n"))
	var gqlEndpoints []Endpoint
	if len(graphqlSigParts) == 0 {
		gqlEndpoints = nil
	} else if prevGraphQLReady && prevGraphQLSig == graphqlSig {
		gqlEndpoints = prevGraphQLEndpoints
	} else {
		gqlEndpoints = discoverGraphQLEndpoints(ctx, root, normalizedOverlays)
	}

	// Commit independent cloned maps/slices into idx so subsequent local reads never race with Invalidate().
	idx.mu.Lock()
	if idx.rootPath == root.Path {
		idx.entries = maps.Clone(nextCache)
		idx.graphqlSig = graphqlSig
		idx.graphqlReady = true
		idx.graphqlEndpoints = cloneEndpointSlice(gqlEndpoints)
	}
	idx.mu.Unlock()

	// Cross-file aggregation: DTOs, Spring inheritance, Python/JS router mounts, port hints.
	var allSpringTypes []springTypeInfo
	pyMounts := make(map[string]string)
	jsMounts := make(map[string]string)
	globalDTOs := make(map[string][]EndpointField)
	modulePortHints := make(map[string]string)

	modResolver := newEndpointModuleResolver(root.Path, rootFS, normalizedOverlays)

	// Sort keys for deterministic cross-file merge.
	keys := make([]string, 0, len(nextCache))
	for k := range nextCache {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	for _, rel := range keys {
		entry := nextCache[rel]
		allSpringTypes = append(allSpringTypes, entry.springTypes...)
		for k, v := range entry.pyMounts {
			pyMounts[k] = v
		}
		for k, v := range entry.jsMounts {
			jsMounts[k] = v
		}
		for k, v := range entry.dtos {
			if _, exists := globalDTOs[k]; !exists {
				globalDTOs[k] = v
			}
		}
		if entry.portHint != "" {
			_, modDir := modResolver.resolve(rel)
			if modulePortHints[modDir] == "" {
				modulePortHints[modDir] = entry.portHint
			}
		}
	}

	var result []Endpoint
	// 1. Direct per-file endpoints + deferred Python/JS mount-resolved routes (deep-cloned so cache is immutable).
	for _, rel := range keys {
		entry := nextCache[rel]
		for _, cachedEp := range entry.endpoints {
			result = append(result, cachedEp.Clone())
		}
		for _, pr := range entry.pyRoutes {
			ep := pr.ep.Clone()
			prefix := joinEndpointPaths(pyMounts[pr.receiver], pr.localPrefix)
			ep.Path = joinEndpointPaths(prefix, pr.rawPath)
			ep.Params = mergeEndpointParams(extractPathParams(ep.Path), ep.Params)
			if ep.RequestBody == nil && pr.bodyTypeCandidate != "" {
				if _, ok := globalDTOs[pr.bodyTypeCandidate]; ok {
					ep.RequestBody = &EndpointBody{
						ContentType: "application/json",
						TypeName:    pr.bodyTypeCandidate,
					}
				}
			}
			result = append(result, ep)
		}
		for _, jr := range entry.jsRoutes {
			ep := jr.ep.Clone()
			ep.Path = joinEndpointPaths(jsMounts[jr.receiver], jr.localPrefix, jr.rawPath)
			ep.Params = mergeEndpointParams(extractPathParams(ep.Path), ep.Params)
			result = append(result, ep)
		}
	}

	// 2. Spring cross-file class/interface inheritance resolution.
	result = append(result, resolveSpringTypes(allSpringTypes)...)

	// 3. Cached GraphQL schema & config bridge (deep-cloned).
	for _, gEp := range gqlEndpoints {
		result = append(result, gEp.Clone())
	}

	// 4. Hydrate DTOs, Module, Static BaseURL, default Protocol/Direction/SourceKind, deduplicate & sort.
	dedup := make([]Endpoint, 0, len(result))
	seenID := make(map[string]bool, len(result))
	for _, ep := range result {
		ep.Method = strings.ToUpper(strings.TrimSpace(ep.Method))
		if ep.Method == "" {
			ep.Method = "ANY"
		}
		if ep.Protocol == "" {
			ep.Protocol = EndpointProtocolHTTP
		}
		if ep.Direction == "" {
			ep.Direction = EndpointDirectionServer
		}
		if ep.SourceKind == "" {
			ep.SourceKind = "code"
		}
		if ep.Protocol != EndpointProtocolGraphQL {
			ep.Path = normalizeEndpointPath(ep.Path)
		}
		if len(ep.Params) == 0 && ep.Protocol != EndpointProtocolGRPC && ep.Protocol != EndpointProtocolGraphQL {
			ep.Params = extractPathParams(ep.Path)
		}

		// Hydrate DTO fields & sample JSON on the fresh deep-cloned endpoint (never mutates cache).
		hydrateEndpointDTOs(&ep, globalDTOs)

		// Assign Module & Static BaseURL.
		modName, modDir := modResolver.resolve(ep.File)
		if ep.Module == "" {
			ep.Module = modName
		}
		if ep.BaseURL == "" && ep.Direction == EndpointDirectionServer && (ep.Protocol == EndpointProtocolHTTP || ep.Protocol == EndpointProtocolWebSocket) {
			ep.BaseURL = modResolver.resolveBaseURL(modDir, ep.Framework, modulePortHints[modDir])
		}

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

// DiscoverForFile parses endpoints for a single project-relative file without
// walking the workspace directory tree. When the index already has cached
// cross-file context for the same root (Spring base types, Python/JS router
// mounts, DTOs, port hints), it reuses a read-only snapshot of that context.
func (idx *EndpointIndex) DiscoverForFile(ctx context.Context, root *Folder, relPath, text string) ([]Endpoint, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if root == nil || root.Path == "" || len(text) > endpointMaxFileSize {
		return nil, nil
	}
	rel := relPath
	if filepath.IsAbs(rel) {
		r, err := filepath.Rel(root.Path, rel)
		if err != nil || !filepath.IsLocal(r) {
			return nil, nil
		}
		rel = r
	}
	nativeRel := filepath.Clean(rel)
	if !filepath.IsLocal(nativeRel) {
		return nil, nil
	}
	slashRel := filepath.ToSlash(nativeRel)
	if slashRel == "" || slashRel == "." {
		return nil, nil
	}
	baseName := path.Base(slashRel)
	ext := strings.ToLower(path.Ext(baseName))

	if IsGraphQLFile(baseName) || IsGraphQLConfig(baseName) {
		gqlEndpoints := discoverGraphQLEndpoints(ctx, root, map[string]string{slashRel: text})
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var result []Endpoint
		seenID := make(map[string]bool, len(gqlEndpoints))
		for _, ep := range gqlEndpoints {
			if filepath.ToSlash(filepath.Clean(ep.File)) != slashRel {
				continue
			}
			ep = ep.Clone()
			ep.Method = strings.ToUpper(strings.TrimSpace(ep.Method))
			if ep.Method == "" {
				ep.Method = "ANY"
			}
			if ep.Protocol == "" {
				ep.Protocol = EndpointProtocolGraphQL
			}
			if ep.Direction == "" {
				ep.Direction = EndpointDirectionSpec
			}
			if ep.SourceKind == "" {
				ep.SourceKind = "graphql"
			}
			id := ep.ID()
			if seenID[id] {
				continue
			}
			seenID[id] = true
			result = append(result, ep)
		}
		slices.SortStableFunc(result, func(a, b Endpoint) int {
			return cmp.Or(
				cmp.Compare(a.Line, b.Line),
				cmp.Compare(a.Column, b.Column),
				cmp.Compare(a.Path, b.Path),
				cmp.Compare(a.Method, b.Method),
			)
		})
		return result, nil
	}

	if !isEndpointSourceExt(ext) {
		return nil, nil
	}
	if ext == ".go" && strings.HasSuffix(strings.ToLower(baseName), "_test.go") {
		return nil, nil
	}
	if isSpecOrConfigExt(ext) && isIgnoredJSONYAMLName(strings.ToLower(baseName)) {
		return nil, nil
	}

	rootFS, err := os.OpenRoot(root.Path)
	if err != nil {
		return nil, nil
	}
	defer rootFS.Close()

	entry := parseSingleEndpointFile(endpointSourceFile{
		rel:  slashRel,
		ext:  ext,
		text: text,
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// Snapshot any previously indexed cross-file context for this root without walking disk.
	var cachedEntries map[string]cachedEndpointFile
	if idx != nil {
		idx.mu.Lock()
		if idx.rootPath == root.Path && len(idx.entries) > 0 {
			cachedEntries = maps.Clone(idx.entries)
		}
		idx.mu.Unlock()
	}

	var allSpringTypes []springTypeInfo
	pyMounts := make(map[string]string)
	jsMounts := make(map[string]string)
	globalDTOs := make(map[string][]EndpointField)
	modulePortHints := make(map[string]string)
	modResolver := newEndpointModuleResolver(root.Path, rootFS, map[string]string{slashRel: text})

	if len(cachedEntries) > 0 {
		keys := make([]string, 0, len(cachedEntries))
		for k := range cachedEntries {
			if k != slashRel {
				keys = append(keys, k)
			}
		}
		slices.Sort(keys)
		for _, k := range keys {
			ce := cachedEntries[k]
			allSpringTypes = append(allSpringTypes, ce.springTypes...)
			for mk, mv := range ce.pyMounts {
				pyMounts[mk] = mv
			}
			for mk, mv := range ce.jsMounts {
				jsMounts[mk] = mv
			}
			for dk, dv := range ce.dtos {
				if _, exists := globalDTOs[dk]; !exists {
					globalDTOs[dk] = dv
				}
			}
			if ce.portHint != "" {
				_, modDir := modResolver.resolve(k)
				if modulePortHints[modDir] == "" {
					modulePortHints[modDir] = ce.portHint
				}
			}
		}
	}

	allSpringTypes = append(allSpringTypes, entry.springTypes...)
	for mk, mv := range entry.pyMounts {
		pyMounts[mk] = mv
	}
	for mk, mv := range entry.jsMounts {
		jsMounts[mk] = mv
	}
	for dk, dv := range entry.dtos {
		globalDTOs[dk] = dv
	}
	if entry.portHint != "" {
		_, modDir := modResolver.resolve(slashRel)
		modulePortHints[modDir] = entry.portHint
	}

	var raw []Endpoint
	for _, ep := range entry.endpoints {
		raw = append(raw, ep.Clone())
	}
	for _, pr := range entry.pyRoutes {
		ep := pr.ep.Clone()
		prefix := joinEndpointPaths(pyMounts[pr.receiver], pr.localPrefix)
		ep.Path = joinEndpointPaths(prefix, pr.rawPath)
		ep.Params = mergeEndpointParams(extractPathParams(ep.Path), ep.Params)
		if ep.RequestBody == nil && pr.bodyTypeCandidate != "" {
			if _, ok := globalDTOs[pr.bodyTypeCandidate]; ok {
				ep.RequestBody = &EndpointBody{
					ContentType: "application/json",
					TypeName:    pr.bodyTypeCandidate,
				}
			}
		}
		raw = append(raw, ep)
	}
	for _, jr := range entry.jsRoutes {
		ep := jr.ep.Clone()
		ep.Path = joinEndpointPaths(jsMounts[jr.receiver], jr.localPrefix, jr.rawPath)
		ep.Params = mergeEndpointParams(extractPathParams(ep.Path), ep.Params)
		raw = append(raw, ep)
	}
	if len(entry.springTypes) > 0 {
		for _, ep := range resolveSpringTypes(allSpringTypes) {
			if filepath.ToSlash(filepath.Clean(ep.File)) == slashRel {
				raw = append(raw, ep)
			}
		}
	}

	dedup := make([]Endpoint, 0, len(raw))
	seenID := make(map[string]bool, len(raw))
	for _, ep := range raw {
		if filepath.ToSlash(filepath.Clean(ep.File)) != slashRel {
			continue
		}
		ep.Method = strings.ToUpper(strings.TrimSpace(ep.Method))
		if ep.Method == "" {
			ep.Method = "ANY"
		}
		if ep.Protocol == "" {
			ep.Protocol = EndpointProtocolHTTP
		}
		if ep.Direction == "" {
			ep.Direction = EndpointDirectionServer
		}
		if ep.SourceKind == "" {
			ep.SourceKind = "code"
		}
		if ep.Protocol != EndpointProtocolGraphQL {
			ep.Path = normalizeEndpointPath(ep.Path)
		}
		if len(ep.Params) == 0 && ep.Protocol != EndpointProtocolGRPC && ep.Protocol != EndpointProtocolGraphQL {
			ep.Params = extractPathParams(ep.Path)
		}
		hydrateEndpointDTOs(&ep, globalDTOs)
		modName, modDir := modResolver.resolve(ep.File)
		if ep.Module == "" {
			ep.Module = modName
		}
		if ep.BaseURL == "" && ep.Direction == EndpointDirectionServer && (ep.Protocol == EndpointProtocolHTTP || ep.Protocol == EndpointProtocolWebSocket) {
			ep.BaseURL = modResolver.resolveBaseURL(modDir, ep.Framework, modulePortHints[modDir])
		}
		id := ep.ID()
		if seenID[id] {
			continue
		}
		seenID[id] = true
		dedup = append(dedup, ep)
	}

	slices.SortStableFunc(dedup, func(a, b Endpoint) int {
		return cmp.Or(
			cmp.Compare(a.Line, b.Line),
			cmp.Compare(a.Column, b.Column),
			cmp.Compare(a.Path, b.Path),
			cmp.Compare(a.Method, b.Method),
		)
	})
	return dedup, nil
}

func isIgnoredJSONYAMLName(lowerBase string) bool {
	switch lowerBase {
	case "package.json", "package-lock.json", "tsconfig.json", "jsconfig.json",
		"composer.json", "composer.lock", "pnpm-lock.yaml", "yarn.lock",
		"http-client.env.json", "http-client.private.env.json":
		return true
	}
	return false
}

func parseSingleEndpointFile(f endpointSourceFile) cachedEndpointFile {
	var out cachedEndpointFile
	switch f.ext {
	case ".java", ".kt":
		out.dtos = extractDTOTypes(f)
		if strings.Contains(f.text, "Mapping") || strings.Contains(f.text, "interface ") || strings.Contains(f.text, "implements ") || strings.Contains(f.text, "extends ") || strings.Contains(f.text, ":") {
			out.springTypes = parseSpringFile(f)
		}
		out.endpoints = append(out.endpoints, discoverExtraJVMEndpoints(f)...)
	case ".py":
		out.dtos = extractDTOTypes(f)
		out.pyMounts = extractPythonMountPrefixes(f.text)
		out.pyRoutes = append(parsePythonEndpointFile(f, out.dtos), parseFastAPIWebSocketRoutes(f)...)
		out.endpoints = append(out.endpoints, discoverExtraPythonEndpoints(f)...)
		out.portHint = detectGoPortHint(f.text)
	case ".php":
		out.endpoints = append(out.endpoints, discoverPHPEndpoints([]endpointSourceFile{f})...)
	case ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".mts", ".cts":
		out.dtos = extractDTOTypes(f)
		out.jsMounts = extractJSMountPrefixes(f.text)
		out.jsRoutes, out.endpoints = parseJSEndpointFile(f)
		out.endpoints = append(out.endpoints, discoverExtraJSEndpoints(f)...)
		out.portHint = detectGoPortHint(f.text)
	case ".go":
		out.dtos = extractDTOTypes(f)
		out.endpoints = append(out.endpoints, discoverGoEndpoints([]endpointSourceFile{f})...)
		out.portHint = detectGoPortHint(f.text)
	case ".proto":
		eps, msgs := discoverGRPCEndpoints(f)
		out.endpoints = eps
		out.dtos = msgs
	case ".yaml", ".yml", ".json":
		out.endpoints = discoverOpenAPIEndpoints(f)
	}
	return out
}

func hydrateEndpointDTOs(ep *Endpoint, dtos map[string][]EndpointField) {
	if len(dtos) == 0 {
		return
	}
	if ep.RequestBody != nil && len(ep.RequestBody.Fields) == 0 && ep.RequestBody.TypeName != "" {
		clean := sanitizeSchemaName(ep.RequestBody.TypeName)
		if fields, ok := dtos[clean]; ok && len(fields) > 0 {
			ep.RequestBody.Fields = expandNestedDTOFields(fields, dtos, map[string]bool{clean: true}, 0)
			if ep.RequestBody.SampleJSON == "" {
				ep.RequestBody.SampleJSON = synthesizeSampleJSON(ep.RequestBody.Fields, 0)
			}
		}
	}
	for i := range ep.Responses {
		if len(ep.Responses[i].Fields) == 0 && ep.Responses[i].TypeName != "" {
			clean := sanitizeSchemaName(ep.Responses[i].TypeName)
			if fields, ok := dtos[clean]; ok && len(fields) > 0 {
				ep.Responses[i].Fields = expandNestedDTOFields(fields, dtos, map[string]bool{clean: true}, 0)
			}
		}
	}
}

func expandNestedDTOFields(fields []EndpointField, dtos map[string][]EndpointField, visited map[string]bool, depth int) []EndpointField {
	if depth >= 4 || len(fields) == 0 {
		return fields
	}
	out := make([]EndpointField, len(fields))
	copy(out, fields)
	for i := range out {
		if len(out[i].Children) > 0 {
			continue
		}
		clean := sanitizeSchemaName(out[i].Type)
		if clean == "" || visited[clean] {
			continue
		}
		if sub, ok := dtos[clean]; ok && len(sub) > 0 {
			visited[clean] = true
			out[i].Children = expandNestedDTOFields(sub, dtos, visited, depth+1)
			delete(visited, clean)
		}
	}
	return out
}

// --- Module Detection & Static BaseURL Resolution ---

type endpointModuleInfo struct {
	name string
	dir  string // project-relative slash dir ("." for root)
}

type endpointModuleResolver struct {
	rootPath    string
	rootFS      *os.Root
	rootName    string
	overlays    map[string]string
	dirCache    map[string]endpointModuleInfo
	baseURLMemo map[string]string
}

func newEndpointModuleResolver(rootPath string, rootFS *os.Root, overlays map[string]string) *endpointModuleResolver {
	return &endpointModuleResolver{
		rootPath:    rootPath,
		rootFS:      rootFS,
		rootName:    filepath.Base(rootPath),
		overlays:    overlays,
		dirCache:    make(map[string]endpointModuleInfo),
		baseURLMemo: make(map[string]string),
	}
}

var (
	rePomArtifactID  = regexp.MustCompile(`<artifactId>\s*([^<\s]+)\s*</artifactId>`)
	reGradleRootName = regexp.MustCompile(`rootProject\.name\s*=\s*["']([^"']+)["']`)
	reGoModModule    = regexp.MustCompile(`(?m)^\s*module\s+(\S+)`)
	rePyProjectName  = regexp.MustCompile(`(?m)^\s*name\s*=\s*["']([^"']+)["']`)
	reJavaImplements = regexp.MustCompile(`\bimplements\s+([^;{]+)`)
	reJavaExtends    = regexp.MustCompile(`\bextends\s+([^;{]+)`)
)

func (r *endpointModuleResolver) readProjectFile(rel string) (string, bool) {
	rel = filepath.ToSlash(filepath.Clean(rel))
	if text, ok := r.overlays[rel]; ok {
		if len(text) > endpointMaxFileSize {
			return "", false
		}
		return text, true
	}
	data, ok := readEndpointRootFile(r.rootFS, rel, endpointMaxFileSize)
	if !ok {
		return "", false
	}
	return string(data), true
}

func (r *endpointModuleResolver) resolve(fileRel string) (moduleName, moduleDir string) {
	dir := "."
	if fileRel != "" {
		dir = path.Dir(filepath.ToSlash(fileRel))
		if dir == "" {
			dir = "."
		}
	}
	if cached, ok := r.dirCache[dir]; ok {
		return cached.name, cached.dir
	}

	var visited []string
	cur := dir
	found := endpointModuleInfo{name: r.rootName, dir: "."}
	for {
		if cached, ok := r.dirCache[cur]; ok {
			found = cached
			break
		}
		visited = append(visited, cur)
		if name, ok := r.detectManifestAt(cur); ok {
			found = endpointModuleInfo{name: name, dir: cur}
			break
		}
		if cur == "." || cur == "/" {
			break
		}
		cur = path.Dir(cur)
	}
	for _, d := range visited {
		r.dirCache[d] = found
	}
	return found.name, found.dir
}

func (r *endpointModuleResolver) detectManifestAt(dir string) (string, bool) {
	join := func(name string) string {
		if dir == "." {
			return name
		}
		return dir + "/" + name
	}
	fallbackName := r.rootName
	if dir != "." {
		fallbackName = path.Base(dir)
	}

	if text, ok := r.readProjectFile(join("pom.xml")); ok {
		// Skip <parent>'s artifactId when present.
		trimmed := text
		if endParent := strings.Index(trimmed, "</parent>"); endParent >= 0 {
			trimmed = trimmed[endParent+len("</parent>"):]
		}
		if m := rePomArtifactID.FindStringSubmatch(trimmed); len(m) > 1 {
			return m[1], true
		}
		return fallbackName, true
	}
	for _, gradle := range []string{"settings.gradle.kts", "settings.gradle", "build.gradle.kts", "build.gradle"} {
		if text, ok := r.readProjectFile(join(gradle)); ok {
			if m := reGradleRootName.FindStringSubmatch(text); len(m) > 1 {
				return m[1], true
			}
			return fallbackName, true
		}
	}
	if text, ok := r.readProjectFile(join("go.mod")); ok {
		if m := reGoModModule.FindStringSubmatch(text); len(m) > 1 {
			return path.Base(m[1]), true
		}
		return fallbackName, true
	}
	if text, ok := r.readProjectFile(join("package.json")); ok {
		var pkg struct {
			Name string `json:"name"`
		}
		if json.Unmarshal([]byte(text), &pkg) == nil && strings.TrimSpace(pkg.Name) != "" {
			return strings.TrimSpace(pkg.Name), true
		}
		return fallbackName, true
	}
	if text, ok := r.readProjectFile(join("pyproject.toml")); ok {
		if m := rePyProjectName.FindStringSubmatch(text); len(m) > 1 {
			return m[1], true
		}
		return fallbackName, true
	}
	if text, ok := r.readProjectFile(join("composer.json")); ok {
		var comp struct {
			Name string `json:"name"`
		}
		if json.Unmarshal([]byte(text), &comp) == nil && strings.TrimSpace(comp.Name) != "" {
			return strings.TrimSpace(comp.Name), true
		}
		return fallbackName, true
	}
	return "", false
}

func (r *endpointModuleResolver) resolveBaseURL(modDir, framework, codePortHint string) string {
	cacheKey := modDir + "|" + framework + "|" + codePortHint
	if cached, ok := r.baseURLMemo[cacheKey]; ok {
		return cached
	}
	join := func(name string) string {
		if modDir == "." || modDir == "" {
			return name
		}
		return modDir + "/" + name
	}

	resolved := ""
	// 1. Spring application.properties / application.yml / application.yaml (respecting overlays + module dir)
	if strings.HasPrefix(framework, "Spring") {
		candidates := []string{
			join("src/main/resources/application.properties"),
			join("src/main/resources/application.yml"),
			join("src/main/resources/application.yaml"),
			join("application.properties"),
			join("application.yml"),
			join("application.yaml"),
		}
		for _, c := range candidates {
			text, ok := r.readProjectFile(c)
			if !ok {
				continue
			}
			port := 8080
			ctxPath := ""
			if strings.HasSuffix(c, ".properties") {
				if m := reSpringPropPort.FindStringSubmatch(text); len(m) > 1 {
					if p, err := strconv.Atoi(m[1]); err == nil && p > 0 && p <= 65535 {
						port = p
					}
				}
				if m := reSpringPropCtx.FindStringSubmatch(text); len(m) > 1 {
					ctxPath = strings.Trim(m[1], `"'`)
				}
			} else {
				if m := reSpringYAMLPort.FindStringSubmatch(text); len(m) > 1 {
					if p, err := strconv.Atoi(m[1]); err == nil && p > 0 && p <= 65535 {
						port = p
					}
				}
				if m := reSpringYAMLCtx.FindStringSubmatch(text); len(m) > 1 {
					ctxPath = strings.Trim(m[1], `"'`)
				}
			}
			if port != 8080 || ctxPath != "" {
				if ctxPath != "" && !strings.HasPrefix(ctxPath, "/") {
					ctxPath = "/" + ctxPath
				}
				resolved = fmt.Sprintf("http://localhost:%d%s", port, strings.TrimRight(ctxPath, "/"))
			}
			break
		}
	}

	// 2. .env PORT / SERVER_PORT in module dir
	if resolved == "" {
		if envText, ok := r.readProjectFile(join(".env")); ok {
			if m := reEnvPortLine.FindStringSubmatch(envText); len(m) > 1 {
				if p, err := strconv.Atoi(m[1]); err == nil && p > 0 && p <= 65535 {
					resolved = fmt.Sprintf("http://localhost:%d", p)
				}
			}
		}
	}

	// 3. Code port hint (ListenAndServe, app.listen, uvicorn port)
	if resolved == "" && codePortHint != "" {
		if p, err := strconv.Atoi(codePortHint); err == nil && p > 0 && p <= 65535 {
			resolved = fmt.Sprintf("http://localhost:%d", p)
		}
	}

	r.baseURLMemo[cacheKey] = resolved
	return resolved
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
	reSpringMethod  = regexp.MustCompile(`RequestMethod\.(GET|POST|PUT|DELETE|PATCH|HEAD|OPTIONS)`)
	reQuotedString  = regexp.MustCompile(`"([^"]*)"|'([^']*)'`)
	reJavaTypeDecl  = regexp.MustCompile(`(?:^|\s)(?:public\s+|protected\s+|private\s+|abstract\s+|final\s+|sealed\s+|open\s+|internal\s+|data\s+)*(class|interface)\s+([A-Za-z_][A-Za-z0-9_]*)(?:<[^>]*>)?\s*([^{;]*)`)
	reJavaMethod    = regexp.MustCompile(`(?:^|\s)(?:public|protected|private|override|suspend|fun|default|static|final|synchronized)\b[^=;{}]*\b([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	reJavaMethodAlt = regexp.MustCompile(`^\s*(?:@[A-Za-z0-9_]+(?:\([^)]*\))?\s+)*(?:[A-Za-z_][A-Za-z0-9_<>,\s\[\]?]*)\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	reKotlinFun     = regexp.MustCompile(`\bfun\s+(?:<[^>]+>\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
)

type springRouteAnnotation struct {
	methods  []string
	paths    []string
	consumes []string
	produces []string
	line     int
}

type springMethodInfo struct {
	name        string
	line        int
	annotations []springRouteAnnotation
	params      []EndpointParam
	reqBody     *EndpointBody
	returnType  string
	summary     string
	description string
	deprecated  bool
}

type springTypeInfo struct {
	file        string
	name        string
	isInterface bool
	isFeign     bool
	feignURL    string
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
	var consumes, produces []string
	if cm := reSpringConsumes.FindStringSubmatch(args); len(cm) > 0 {
		consumes = extractAllQuotedStrings(cm[0])
	}
	if pm := reSpringProduces.FindStringSubmatch(args); len(pm) > 0 {
		produces = extractAllQuotedStrings(pm[0])
	}
	return springRouteAnnotation{methods: methods, paths: paths, consumes: consumes, produces: produces, line: line}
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
		if loc := reSpringNamedPathKey.FindStringIndex(args); loc != nil {
			rhs := strings.TrimSpace(args[loc[1]:])
			switch {
			case strings.HasPrefix(rhs, "arrayOf("):
				if inner := extractBalancedParensContent(rhs); inner != "" {
					return extractAllQuotedStrings(inner)
				}
			case strings.HasPrefix(rhs, "{"):
				if end := findMatchingBraceOutsideStrings(rhs); end > 0 {
					return extractAllQuotedStrings(rhs[1:end])
				}
			}
		}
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
	for _, re := range []*regexp.Regexp{reJavaImplements, reJavaExtends} {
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

func resolveSpringTypes(types []springTypeInfo) []Endpoint {
	byName := make(map[string]*springTypeInfo, len(types))
	for i := range types {
		byName[types[i].name] = &types[i]
	}

	buildEndpoint := func(verb, fullPath, fw string, dir EndpointDirection, handler, file string, line int, baseURL string, m springMethodInfo, ann springRouteAnnotation) Endpoint {
		params := mergeEndpointParams(extractPathParams(fullPath), m.params)
		var responses []EndpointResponse
		if m.returnType != "" {
			responses = []EndpointResponse{{Status: "200", ContentType: "application/json", TypeName: m.returnType}}
		}
		var body *EndpointBody
		if m.reqBody != nil {
			cp := *m.reqBody
			body = &cp
		}
		return Endpoint{
			Method:      verb,
			Path:        fullPath,
			Framework:   fw,
			Protocol:    EndpointProtocolHTTP,
			Direction:   dir,
			Handler:     handler,
			File:        file,
			Line:        line,
			BaseURL:     baseURL,
			Summary:     m.summary,
			Description: m.description,
			Consumes:    slices.Clone(ann.consumes),
			Produces:    slices.Clone(ann.produces),
			Params:      params,
			RequestBody: body,
			Responses:   responses,
			Deprecated:  m.deprecated,
			SourceKind:  "code",
		}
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
		classMethods := make(map[string]springMethodInfo, len(t.methods))
		for _, m := range t.methods {
			classMethods[m.name] = m
		}

		// 1. Direct annotated methods on this class.
		for _, m := range t.methods {
			for _, ann := range m.annotations {
				for _, prefix := range classPrefixes {
					for _, mp := range ann.paths {
						fullPath := joinEndpointPaths(prefix, mp)
						for _, verb := range ann.methods {
							endpoints = append(endpoints, buildEndpoint(verb, fullPath, "Spring", EndpointDirectionServer, t.name+"."+m.name, t.file, m.line, "", m, ann))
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
					if hasImpl && len(implMethod.annotations) > 0 {
						continue
					}
					targetFile, targetLine := t.file, t.line
					metaMethod := pm
					if hasImpl {
						targetLine = implMethod.line
						if len(implMethod.params) > 0 {
							metaMethod.params = mergeEndpointParams(pm.params, implMethod.params)
						}
						if implMethod.reqBody != nil {
							metaMethod.reqBody = implMethod.reqBody
						}
						if implMethod.summary != "" {
							metaMethod.summary = implMethod.summary
							metaMethod.description = implMethod.description
						}
					} else {
						targetFile, targetLine = parent.file, pm.line
					}
					for _, cp := range classPrefixes {
						for _, pp := range parentPrefixes {
							for _, ann := range pm.annotations {
								for _, mp := range ann.paths {
									fullPath := joinEndpointPaths(cp, pp, mp)
									for _, verb := range ann.methods {
										endpoints = append(endpoints, buildEndpoint(verb, fullPath, "Spring", EndpointDirectionServer, t.name+"."+pm.name, targetFile, targetLine, "", metaMethod, ann))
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
		fw := "Spring"
		dir := EndpointDirectionServer
		if t.isFeign {
			fw = "Spring Client"
			dir = EndpointDirectionClient
		}
		for _, m := range t.methods {
			for _, ann := range m.annotations {
				for _, prefix := range prefixes {
					for _, mp := range ann.paths {
						fullPath := joinEndpointPaths(prefix, mp)
						for _, verb := range ann.methods {
							endpoints = append(endpoints, buildEndpoint(verb, fullPath, fw, dir, t.name+"."+m.name, t.file, m.line, t.feignURL, m, ann))
						}
					}
				}
			}
		}
	}

	return endpoints
}

var (
	reSpringNamedPathKey   = regexp.MustCompile(`\b(?:value|path)\s*=\s*`)
	reSpringFeignPath      = regexp.MustCompile(`\bpath\s*=\s*"([^"]+)"`)
	reSpringAnnotationOpen = regexp.MustCompile(`@(RequestMapping|GetMapping|PostMapping|PutMapping|DeleteMapping|PatchMapping|FeignClient)\s*\(`)
	reSpringAnnotationName = regexp.MustCompile(`@(RequestMapping|GetMapping|PostMapping|PutMapping|DeleteMapping|PatchMapping|FeignClient)\b`)
)

type springAnnotationMatch struct {
	name     string
	args     string
	hasParen bool
	start    int
	end      int
}

func stripLineCommentOutsideStrings(line string) string {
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
		if !inSingle && !inDouble && c == '/' && i+1 < len(line) && line[i+1] == '/' {
			return strings.TrimSpace(line[:i])
		}
	}
	return strings.TrimSpace(line)
}

func findBalancedParenEnd(s string, openIdx int) int {
	if openIdx < 0 || openIdx >= len(s) || s[openIdx] != '(' {
		return -1
	}
	depth := 0
	inSingle, inDouble, escaped := false, false, false
	for i := openIdx; i < len(s); i++ {
		c := s[i]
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
		if c == '(' {
			depth++
		} else if c == ')' {
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func findMatchingBraceOutsideStrings(s string) int {
	if len(s) == 0 || s[0] != '{' {
		return -1
	}
	depth := 0
	inSingle, inDouble, escaped := false, false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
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
		if c == '{' {
			depth++
		} else if c == '}' {
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func extractSpringAnnotationMatches(s string) []springAnnotationMatch {
	var out []springAnnotationMatch
	pos := 0
	for pos < len(s) {
		loc := reSpringAnnotationName.FindStringSubmatchIndex(s[pos:])
		if loc == nil {
			break
		}
		start := pos + loc[0]
		nameEnd := pos + loc[1]
		name := s[pos+loc[2] : pos+loc[3]]
		j := nameEnd
		for j < len(s) && (s[j] == ' ' || s[j] == '\t') {
			j++
		}
		if j < len(s) && s[j] == '(' {
			closeIdx := findBalancedParenEnd(s, j)
			if closeIdx < 0 {
				pos = j + 1
				continue
			}
			out = append(out, springAnnotationMatch{
				name:     name,
				args:     s[j+1 : closeIdx],
				hasParen: true,
				start:    start,
				end:      closeIdx + 1,
			})
			pos = closeIdx + 1
			continue
		}
		out = append(out, springAnnotationMatch{
			name:  name,
			start: start,
			end:   nameEnd,
		})
		pos = nameEnd
	}
	return out
}

func stripSpringMappingAnnotations(s string) string {
	matches := extractSpringAnnotationMatches(s)
	if len(matches) == 0 {
		return s
	}
	var b strings.Builder
	last := 0
	for _, m := range matches {
		if m.name == "FeignClient" {
			continue
		}
		b.WriteString(s[last:m.start])
		last = m.end
	}
	b.WriteString(s[last:])
	return b.String()
}

func extractFirstFeignClientArgs(text string) (string, bool) {
	for _, m := range extractSpringAnnotationMatches(text) {
		if m.name == "FeignClient" && m.hasParen {
			return m.args, true
		}
	}
	return "", false
}

func collectSpringAnnotationLines(lines []string, lineNum int, trimmed string) (joined string, endLine int, endRemainder string) {
	base := stripLineCommentOutsideStrings(trimmed)
	loc := reSpringAnnotationOpen.FindStringIndex(base)
	if loc == nil {
		return base, lineNum, ""
	}
	if hasBalancedSignatureParens(base[loc[0]:]) {
		return base, lineNum, ""
	}
	acc := base
	for k := lineNum + 1; k < len(lines) && k <= lineNum+16; k++ {
		next := stripLineCommentOutsideStrings(lines[k])
		if next == "" || strings.HasPrefix(next, "*") || strings.HasPrefix(next, "/*") {
			continue
		}
		acc += " " + next
		openIdx := loc[0] + strings.IndexByte(acc[loc[0]:], '(')
		if closeIdx := findBalancedParenEnd(acc, openIdx); closeIdx >= 0 {
			return acc[:closeIdx+1], k, strings.TrimSpace(acc[closeIdx+1:])
		}
	}
	// Never advance past lineNum when parentheses remain unbalanced (e.g. live edit in progress).
	return base, lineNum, ""
}

func parseSpringFile(f endpointSourceFile) []springTypeInfo {
	isKotlin := f.ext == ".kt"
	lines := strings.Split(f.text, "\n")
	var types []springTypeInfo
	var current *springTypeInfo
	var pending []springRouteAnnotation
	pendingFeign := false
	pendingFeignURL := ""
	pendingFeignPath := ""
	pendingDeprecated := false
	braceDepth := 0
	typeBraceDepth := 0
	annEndLine := -1
	annEndRemainder := ""

	for lineNum, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "*") || strings.HasPrefix(trimmed, "/*") {
			continue
		}
		origTrimmed := trimmed
		if lineNum < annEndLine {
			braceDepth += countBracesOutsideStrings(origTrimmed)
			if current != nil && braceDepth < typeBraceDepth {
				types = append(types, *current)
				current = nil
				pending = nil
				pendingDeprecated = false
			}
			continue
		}
		if lineNum == annEndLine {
			annEndLine = -1
			trimmed = annEndRemainder
			annEndRemainder = ""
			if trimmed == "" {
				braceDepth += countBracesOutsideStrings(origTrimmed)
				if current != nil && braceDepth < typeBraceDepth {
					types = append(types, *current)
					current = nil
					pending = nil
					pendingDeprecated = false
				}
				continue
			}
		}

		codeLine := stripLineCommentOutsideStrings(trimmed)
		if codeLine == "" {
			continue
		}
		if strings.Contains(codeLine, "@Deprecated") {
			pendingDeprecated = true
		}

		annText, endLine, endRem := collectSpringAnnotationLines(lines, lineNum, codeLine)
		for _, m := range extractSpringAnnotationMatches(annText) {
			if m.name == "FeignClient" {
				pendingFeign = true
				if um := reSpringFeignURL.FindStringSubmatch(m.args); len(um) > 1 {
					pendingFeignURL = um[1]
				}
				if pm := reSpringFeignPath.FindStringSubmatch(m.args); len(pm) > 1 {
					pendingFeignPath = pm[1]
				}
				continue
			}
			pending = append(pending, parseSpringAnnotation(m.name, m.args, lineNum))
		}
		if endLine > lineNum {
			annEndLine = endLine
			annEndRemainder = endRem
			braceDepth += countBracesOutsideStrings(origTrimmed)
			if current != nil && braceDepth < typeBraceDepth {
				types = append(types, *current)
				current = nil
				pending = nil
				pendingDeprecated = false
			}
			continue
		}

		// Check class / interface declaration.
		if m := reJavaTypeDecl.FindStringSubmatch(codeLine); len(m) > 0 && !strings.HasPrefix(codeLine, "import ") && !strings.HasPrefix(codeLine, "package ") {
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
			if pendingFeignPath != "" {
				if len(prefixes) == 0 {
					prefixes = []string{pendingFeignPath}
				} else {
					for i, p := range prefixes {
						prefixes[i] = joinEndpointPaths(pendingFeignPath, p)
					}
				}
			}
			pending = nil
			t := springTypeInfo{
				file:        f.rel,
				name:        name,
				isInterface: kind == "interface",
				isFeign:     pendingFeign,
				feignURL:    pendingFeignURL,
				line:        lineNum,
				prefixes:    prefixes,
				implements:  parseSpringSuperTypes(clause, isKotlin),
			}
			pendingFeign = false
			pendingFeignURL = ""
			pendingFeignPath = ""
			pendingDeprecated = false
			current = &t
			typeBraceDepth = braceDepth + 1
		} else if current != nil && braceDepth == typeBraceDepth {
			// Detect method declaration at type member level.
			methodName := ""
			if isKotlin {
				if km := reKotlinFun.FindStringSubmatch(codeLine); len(km) > 1 {
					methodName = km[1]
				}
			} else {
				stripped := stripSpringMappingAnnotations(codeLine)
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
				// Gather full signature across continuation lines until parameter parens balance (up to 16 lines).
				sig := codeLine
				for k := lineNum + 1; k < len(lines) && k <= lineNum+16 && !hasBalancedSignatureParens(sig); k++ {
					sig += " " + stripLineCommentOutsideStrings(lines[k])
				}
				params, reqBody := parseSpringMethodParamsAndBody(sig)
				retType := parseSpringReturnType(sig, isKotlin)
				summary, desc := extractLeadingDocComment(lines, lineNum)
				current.methods = append(current.methods, springMethodInfo{
					name:        methodName,
					line:        lineNum,
					annotations: pending,
					params:      params,
					reqBody:     reqBody,
					returnType:  retType,
					summary:     summary,
					description: desc,
					deprecated:  pendingDeprecated,
				})
				pending = nil
				pendingDeprecated = false
			}
		}

		braceDepth += countBracesOutsideStrings(origTrimmed)
		if current != nil && braceDepth < typeBraceDepth {
			types = append(types, *current)
			current = nil
			pending = nil
			pendingDeprecated = false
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
	rePySummaryArg    = regexp.MustCompile(`summary\s*=\s*["']([^"']+)["']`)
	rePyTagsArg       = regexp.MustCompile(`tags\s*=\s*\[([^\]]+)\]`)
)

func extractPythonMountPrefixes(text string) map[string]string {
	var mounts map[string]string
	for _, m := range rePyIncludeRouter.FindAllStringSubmatch(text, -1) {
		if mounts == nil {
			mounts = make(map[string]string)
		}
		target, prefix := m[1], m[2]
		mounts[target] = prefix
		if dot := strings.LastIndex(target, "."); dot >= 0 {
			mounts[target[dot+1:]] = prefix
		}
	}
	return mounts
}

func parsePythonEndpointFile(f endpointSourceFile, dtos map[string][]EndpointField) []pythonPendingExport {
	hasFastAPI := strings.Contains(f.text, "fastapi") || strings.Contains(f.text, "FastAPI") || strings.Contains(f.text, "APIRouter")
	hasFlask := strings.Contains(f.text, "flask") || strings.Contains(f.text, "Flask") || strings.Contains(f.text, "Blueprint")
	if !hasFastAPI && !hasFlask && !strings.Contains(f.text, ".route(") {
		return nil
	}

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
		receiver   string
		framework  string
		methods    []string
		path       string
		summary    string
		tags       []string
		deprecated bool
		line       int
	}
	var pending []pendingPyRoute
	var out []pythonPendingExport

	for lineNum, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if dm := rePyDecorator.FindStringSubmatch(raw); len(dm) > 0 {
			recv, verb, args := dm[1], strings.ToLower(dm[2]), dm[3]
			routePath := extractFirstQuotedString(args)
			if routePath == "" && !strings.Contains(args, `""`) && !strings.Contains(args, `''`) {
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
			summary := ""
			if sm := rePySummaryArg.FindStringSubmatch(args); len(sm) > 1 {
				summary = sm[1]
			}
			var tags []string
			if tm := rePyTagsArg.FindStringSubmatch(args); len(tm) > 1 {
				tags = extractAllQuotedStrings(tm[1])
			}
			deprecated := strings.Contains(args, "deprecated=True") || strings.Contains(args, "deprecated = True")
			pending = append(pending, pendingPyRoute{
				receiver:   recv,
				framework:  fw,
				methods:    methods,
				path:       routePath,
				summary:    summary,
				tags:       tags,
				deprecated: deprecated,
				line:       lineNum,
			})
			continue
		}
		if len(pending) > 0 {
			if defm := rePyDef.FindStringSubmatch(raw); len(defm) > 1 {
				handler := defm[1]
				docSummary, docDesc := extractPythonDocstring(lines, lineNum)
				for _, pr := range pending {
					summary := pr.summary
					if summary == "" {
						summary = docSummary
					}
					params, reqBody, bodyCandidate := parsePythonHandlerParams(raw, extractPathParams(pr.path), dtos)
					for _, method := range pr.methods {
						out = append(out, pythonPendingExport{
							receiver:          pr.receiver,
							localPrefix:       localPrefixes[pr.receiver],
							rawPath:           pr.path,
							bodyTypeCandidate: bodyCandidate,
							ep: Endpoint{
								Method:      method,
								Path:        pr.path,
								Framework:   pr.framework,
								Protocol:    EndpointProtocolHTTP,
								Direction:   EndpointDirectionServer,
								Handler:     handler,
								File:        f.rel,
								Line:        lineNum,
								Summary:     summary,
								Description: docDesc,
								Tags:        pr.tags,
								Params:      params,
								RequestBody: reqBody,
								Deprecated:  pr.deprecated,
								SourceKind:  "code",
							},
						})
					}
				}
				pending = nil
			} else if !strings.HasPrefix(trimmed, "@") {
				pending = nil
			}
		}
	}
	return out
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

		type prefixFrame struct {
			prefix string
			depth  int
		}
		var prefixStack []prefixFrame
		braceDepth := 0

		currentClass := ""
		classPrefix := ""
		var pendingSymfony []springRouteAnnotation

		for lineNum, raw := range lines {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" || strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "*") {
				continue
			}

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

			if lm := reLaravelRoute.FindStringSubmatch(trimmed); len(lm) > 0 {
				verb := strings.ToUpper(lm[1])
				routePath := joinEndpointPaths(currentLaravelPrefix(), lm[2])
				handler := cleanPHPHandler(lm[3])
				summary, desc := extractLeadingDocComment(lines, lineNum)
				endpoints = append(endpoints, Endpoint{
					Method:      verb,
					Path:        routePath,
					Framework:   "Laravel",
					Protocol:    EndpointProtocolHTTP,
					Direction:   EndpointDirectionServer,
					Handler:     handler,
					File:        f.rel,
					Line:        lineNum,
					Summary:     summary,
					Description: desc,
					Params:      extractPathParams(routePath),
					SourceKind:  "code",
				})
			} else if mm := reLaravelMatch.FindStringSubmatch(trimmed); len(mm) > 0 {
				methods := extractAllQuotedStrings(mm[1])
				routePath := joinEndpointPaths(currentLaravelPrefix(), mm[2])
				handler := cleanPHPHandler(mm[3])
				for _, verb := range methods {
					endpoints = append(endpoints, Endpoint{
						Method:     strings.ToUpper(verb),
						Path:       routePath,
						Framework:  "Laravel",
						Protocol:   EndpointProtocolHTTP,
						Direction:  EndpointDirectionServer,
						Handler:    handler,
						File:       f.rel,
						Line:       lineNum,
						Params:     extractPathParams(routePath),
						SourceKind: "code",
					})
				}
			} else if rm := reLaravelResource.FindStringSubmatch(trimmed); len(rm) > 3 {
				endpoints = append(endpoints, expandLaravelResource(rm[1], rm[2], rm[3], currentLaravelPrefix(), f.rel, lineNum)...)
			}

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
				summary, desc := extractLeadingDocComment(lines, lineNum)
				for _, ann := range pendingSymfony {
					full := joinEndpointPaths(classPrefix, ann.paths[0])
					for _, verb := range ann.methods {
						endpoints = append(endpoints, Endpoint{
							Method:      verb,
							Path:        full,
							Framework:   "Symfony",
							Protocol:    EndpointProtocolHTTP,
							Direction:   EndpointDirectionServer,
							Handler:     handler,
							File:        f.rel,
							Line:        lineNum,
							Summary:     summary,
							Description: desc,
							Params:      extractPathParams(full),
							SourceKind:  "code",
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
	"axios": true,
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

func extractJSMountPrefixes(text string) map[string]string {
	var mounts map[string]string
	for _, m := range reJSUsePrefix.FindAllStringSubmatch(text, -1) {
		if mounts == nil {
			mounts = make(map[string]string)
		}
		mounts[m[2]] = m[1]
	}
	return mounts
}

func parseJSEndpointFile(f endpointSourceFile) ([]jsPendingExport, []Endpoint) {
	fw := detectJSFramework(f.text)
	if fw == "" {
		return nil, nil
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

	var deferred []jsPendingExport
	var direct []Endpoint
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
			if !strings.HasPrefix(routePath, "/") && localPrefixes[recv] == "" {
				continue
			}
			if verb == "ALL" {
				verb = "ANY"
			}
			if handler == "" || handler == "async" || handler == "function" {
				handler = recv + "." + strings.ToLower(verb)
			}
			summary, desc := extractLeadingDocComment(lines, lineNum)
			deferred = append(deferred, jsPendingExport{
				receiver:    recv,
				localPrefix: localPrefixes[recv],
				rawPath:     routePath,
				ep: Endpoint{
					Method:      verb,
					Path:        routePath,
					Framework:   fw,
					Protocol:    EndpointProtocolHTTP,
					Direction:   EndpointDirectionServer,
					Handler:     handler,
					File:        f.rel,
					Line:        lineNum,
					Summary:     summary,
					Description: desc,
					SourceKind:  "code",
				},
			})
		}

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
					routePath := normalizeEndpointPath(um[1])
					direct = append(direct, Endpoint{
						Method:     verb,
						Path:       routePath,
						Framework:  "Fastify",
						Protocol:   EndpointProtocolHTTP,
						Direction:  EndpointDirectionServer,
						Handler:    handler,
						File:       f.rel,
						Line:       lineNum,
						Params:     extractPathParams(routePath),
						SourceKind: "code",
					})
				}
			}
		}
	}
	return deferred, direct
}

// --- Go (net/http, gin, chi, echo, fiber, gorilla/mux, websocket) ---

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
		hasFiber := strings.Contains(f.text, "github.com/gofiber/fiber")
		hasGorillaMux := strings.Contains(f.text, "github.com/gorilla/mux")
		hasWS := strings.Contains(f.text, "gorilla/websocket") || strings.Contains(f.text, "coder/websocket") || strings.Contains(f.text, "nhooyr.io/websocket")
		if !hasNetHTTP && !hasGin && !hasEcho && !hasChi && !hasFiber && !hasGorillaMux {
			continue
		}

		// Map handler function name -> detected request DTO type & WebSocket usage within this file.
		handlerDTO := make(map[string]string)
		wsHandlers := make(map[string]bool)
		lines := strings.Split(f.text, "\n")
		curFunc := ""
		funcDepth := 0
		scanDepth := 0
		for _, raw := range lines {
			t := strings.TrimSpace(raw)
			if strings.HasPrefix(t, "func ") {
				if open := strings.IndexByte(t, '('); open > 5 {
					name := strings.TrimSpace(t[5:open])
					if name == "" {
						// method receiver `func (s *Srv) handleFoo(`
						if closeRecv := strings.IndexByte(t, ')'); closeRecv > open {
							rest := strings.TrimSpace(t[closeRecv+1:])
							if nextOpen := strings.IndexByte(rest, '('); nextOpen > 0 {
								name = strings.TrimSpace(rest[:nextOpen])
							}
						}
					}
					if name != "" {
						curFunc = name
						funcDepth = scanDepth + 1
					}
				}
			}
			if curFunc != "" {
				if reGoWSUpgrade.MatchString(t) {
					wsHandlers[curFunc] = true
				}
				if dm := reGoDecodeType.FindStringSubmatch(t); len(dm) > 2 && handlerDTO[curFunc] == "" {
					if strings.Contains(f.text, "Decode(&"+dm[1]) || strings.Contains(f.text, "ShouldBindJSON(&"+dm[1]) || strings.Contains(f.text, "Bind(&"+dm[1]) || strings.Contains(f.text, "BodyParser(&"+dm[1]) {
						handlerDTO[curFunc] = dm[2]
					}
				}
			}
			scanDepth += countBracesOutsideStrings(t)
			if curFunc != "" && scanDepth < funcDepth {
				curFunc = ""
			}
		}

		groupPrefixes := make(map[string]string)
		type chiFrame struct {
			prefix string
			depth  int
		}
		var chiStack []chiFrame
		braceDepth := 0

		for lineNum, raw := range lines {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" || strings.HasPrefix(trimmed, "//") {
				continue
			}

			if gm := reGoGroupAssign.FindStringSubmatch(trimmed); len(gm) > 0 {
				varName, parent, pfx := gm[1], gm[2], gm[3]
				groupPrefixes[varName] = joinEndpointPaths(groupPrefixes[parent], pfx)
			}
			if mm := reGoMuxPrefix.FindStringSubmatch(trimmed); len(mm) > 3 {
				groupPrefixes[mm[1]] = joinEndpointPaths(groupPrefixes[mm[2]], mm[3])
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

			makeBody := func(handler string) *EndpointBody {
				simple := handler
				if dot := strings.LastIndexByte(simple, '.'); dot >= 0 {
					simple = simple[dot+1:]
				}
				if dtoName := handlerDTO[simple]; dtoName != "" {
					return &EndpointBody{ContentType: "application/json", TypeName: dtoName}
				}
				return nil
			}
			isWSHandler := func(handler string) bool {
				if !hasWS {
					return false
				}
				simple := handler
				if dot := strings.LastIndexByte(simple, '.'); dot >= 0 {
					simple = simple[dot+1:]
				}
				return wsHandlers[simple]
			}

			if hasGorillaMux && reGoMuxHandle.MatchString(trimmed) && !strings.HasPrefix(trimmed, "http.") {
				if mm := reGoMuxHandle.FindStringSubmatch(trimmed); len(mm) > 3 {
					recv, routePath, handler := mm[1], mm[2], cleanGoHandler(mm[3])
					fullPath := joinEndpointPaths(groupPrefixes[recv], routePath)
					verbs := extractAllQuotedStrings(mm[4])
					if len(verbs) == 0 {
						verbs = []string{"ANY"}
					}
					summary, desc := extractLeadingDocComment(lines, lineNum)
					for _, v := range verbs {
						proto := EndpointProtocolHTTP
						verb := strings.ToUpper(v)
						if isWSHandler(handler) {
							proto = EndpointProtocolWebSocket
							verb = "WS"
						}
						endpoints = append(endpoints, Endpoint{
							Method:      verb,
							Path:        fullPath,
							Framework:   "Go (Gorilla Mux)",
							Protocol:    proto,
							Direction:   EndpointDirectionServer,
							Handler:     handler,
							File:        f.rel,
							Line:        lineNum,
							Summary:     summary,
							Description: desc,
							Params:      extractPathParams(fullPath),
							RequestBody: makeBody(handler),
							SourceKind:  "code",
						})
					}
				}
			} else if hm := reGoHTTPHandle.FindStringSubmatch(trimmed); len(hm) > 0 {
				pattern := strings.TrimSpace(hm[2])
				handler := cleanGoHandler(hm[3])
				verb := "ANY"
				routePath := pattern
				if vm := reGoMethodVerb.FindStringSubmatch(pattern); len(vm) > 0 {
					verb = vm[1]
					routePath = strings.TrimSpace(vm[2])
				}
				proto := EndpointProtocolHTTP
				if isWSHandler(handler) {
					proto = EndpointProtocolWebSocket
					verb = "WS"
				}
				normPath := normalizeEndpointPath(routePath)
				summary, desc := extractLeadingDocComment(lines, lineNum)
				endpoints = append(endpoints, Endpoint{
					Method:      verb,
					Path:        normPath,
					Framework:   "Go",
					Protocol:    proto,
					Direction:   EndpointDirectionServer,
					Handler:     handler,
					File:        f.rel,
					Line:        lineNum,
					Summary:     summary,
					Description: desc,
					Params:      extractPathParams(normPath),
					RequestBody: makeBody(handler),
					SourceKind:  "code",
				})
			} else if (hasGin || hasEcho || hasChi || hasFiber) && reGoFramework.MatchString(trimmed) {
				if fm := reGoFramework.FindStringSubmatch(trimmed); len(fm) > 0 {
					recv, rawVerb, routePath, handler := fm[1], fm[2], fm[3], cleanGoHandler(fm[4])
					verb := strings.ToUpper(rawVerb)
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
					case hasFiber:
						fw = "Go (Fiber)"
					case hasChi:
						fw = "Go (Chi)"
					}
					proto := EndpointProtocolHTTP
					if isWSHandler(handler) {
						proto = EndpointProtocolWebSocket
						verb = "WS"
					}
					fullPath := joinEndpointPaths(prefix, routePath)
					summary, desc := extractLeadingDocComment(lines, lineNum)
					endpoints = append(endpoints, Endpoint{
						Method:      verb,
						Path:        fullPath,
						Framework:   fw,
						Protocol:    proto,
						Direction:   EndpointDirectionServer,
						Handler:     handler,
						File:        f.rel,
						Line:        lineNum,
						Summary:     summary,
						Description: desc,
						Params:      extractPathParams(fullPath),
						RequestBody: makeBody(handler),
						SourceKind:  "code",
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
