package workbench

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	endpointUsageMaxDepth   = 32
	endpointUsageMaxEntries = 50000
	endpointUsageMaxFileLen = 512 * 1024
	endpointUsageMaxHits    = 2000
)

type endpointUsageQuery struct {
	ep    workspace.Endpoint
	label string
}

var (
	httpRequestLineRE  = regexp.MustCompile(`(?i)^\s*(GET|POST|PUT|DELETE|PATCH|HEAD|OPTIONS|TRACE|CONNECT)\s+(.*)$`)
	httpSchemePrefixRE = regexp.MustCompile(`(?i)^https?://`)
	httpHostPathRE     = regexp.MustCompile(`(?i)^https?://[^/\s]+(/.*)$`)
	httpVarHostRE      = regexp.MustCompile(`^\{\{[^}]+\}\}(.*)$`)
	endpointQueryVerb  = []string{"GET ", "POST ", "PUT ", "DELETE ", "PATCH ", "HEAD ", "OPTIONS ", "WS ", "RPC ", "QUERY ", "MUTATION "}
)

// --- 1. Endpoint Find Usages ---

func (w *workbench) findEndpointUsages(tree *projectTree, ep workspace.Endpoint) {
	if tree == nil || tree.root == nil || tree.usages == nil || w.project.Get() != tree {
		return
	}
	label := strings.TrimSpace(endpointMethodBadgeLabel(ep.Method) + " " + ep.Path)
	if label == "" {
		label = ep.Handler
	}
	r := newFindResults(w.cx)
	r.dockTitle = locales.UsagesOf(w.cx, label)
	r.endpointUsages = &endpointUsageQuery{ep: ep, label: label}
	r.usageExpanded = core.NewSignalFunc(w.cx, usageExpansionState{}, func(a, b usageExpansionState) bool {
		return a.initialized == b.initialized && slices.Equal(a.ids, b.ids)
	})
	r.usageSelected = core.NewSignal(w.cx, "")
	dock := tree.usages
	dock.tabs.Set(append(slices.Clone(dock.tabs.Get()), r))
	dock.active.Set(r)
	tree.docks.show(usagesPaneID)
	w.cx.Post(dock.ref.Focus)
}

func (w *workbench) watchEndpointUsages(cx *core.Scope, tree *projectTree, r *findResults) {
	query := r.endpointUsages
	if query == nil {
		return
	}
	cx.Effect(func() {
		r.reload.Get()
		parentCtx := cx.Context()
		treeCtx := tree.ctx
		overlays := w.draftOverlaysFor(tree)
		root := tree.root
		ep := query.ep
		r.rows.Set(nil)
		r.message.Set("")
		r.limited.Set(false)
		r.running.Set(true)
		r.selection.Clear()
		go func() {
			runCtx, cancel := context.WithCancel(parentCtx)
			defer cancel()
			if treeCtx != nil {
				stop := context.AfterFunc(treeCtx, cancel)
				defer stop()
			}
			hits, limited, err := searchEndpointUsages(runCtx, root, overlays, ep)
			cx.Post(func() {
				if parentCtx.Err() != nil || (treeCtx != nil && treeCtx.Err() != nil) {
					return
				}
				r.running.Set(false)
				r.limited.Set(limited)
				if err != nil {
					r.message.Set(w.reason(err))
					return
				}
				r.rows.Set(hits)
				if len(hits) > 0 {
					r.selection.Set(0)
				} else {
					r.message.Set(locales.NoUsages(cx, query.label))
				}
			})
		}()
	})
}

func compileEndpointUsageMatcher(ep workspace.Endpoint) (*regexp.Regexp, bool) {
	switch ep.Protocol {
	case workspace.EndpointProtocolGraphQL:
		if _, op, ok := strings.Cut(ep.Path, "#"); ok && strings.TrimSpace(op) != "" {
			return regexp.MustCompile(`\b` + regexp.QuoteMeta(strings.TrimSpace(op)) + `\b`), true
		}
		if strings.TrimSpace(ep.Handler) != "" {
			return regexp.MustCompile(`\b` + regexp.QuoteMeta(strings.TrimSpace(ep.Handler)) + `\b`), true
		}
	case workspace.EndpointProtocolGRPC:
		p := strings.TrimSpace(ep.Path)
		parts := []string{}
		if p != "" {
			parts = append(parts, regexp.QuoteMeta(p))
			if idx := strings.LastIndex(p, "/"); idx >= 0 && idx+1 < len(p) {
				parts = append(parts, `\b`+regexp.QuoteMeta(p[idx+1:])+`\b`)
			}
		}
		if len(parts) > 0 {
			return regexp.MustCompile(strings.Join(parts, "|")), true
		}
	}

	raw := strings.TrimSpace(ep.Path)
	if idx := strings.IndexAny(raw, "?#"); idx >= 0 {
		raw = raw[:idx]
	}
	if raw == "" {
		return nil, false
	}
	if raw == "/" {
		return regexp.MustCompile(`(?:"/"|'/'|` + "`/`" + `)`), true
	}

	leadingSlash := strings.HasPrefix(raw, "/")
	trimmed := strings.Trim(raw, "/")
	if trimmed == "" {
		return nil, false
	}
	segs := strings.Split(trimmed, "/")
	var b strings.Builder
	if leadingSlash {
		b.WriteString("/")
	}
	const paramSegPattern = `(?:\$\{[^}\s]+\}|\{\{[^}\s]+\}\}|\{[^}\s/]+\}|:[A-Za-z0-9_]+|<[^>\s/]+>|[^/"'` + "`" + `\s?#\\]+)`
	hasLiteral := false
	for i, seg := range segs {
		if i > 0 {
			b.WriteString("/")
		}
		if isEndpointParamSegment(seg) {
			b.WriteString(paramSegPattern)
		} else {
			hasLiteral = true
			b.WriteString(regexp.QuoteMeta(seg))
		}
	}
	if !hasLiteral {
		return nil, false
	}
	rx, err := regexp.Compile(b.String())
	if err != nil {
		return nil, false
	}
	return rx, true
}

func isEndpointParamSegment(seg string) bool {
	if seg == "" || seg == "*" || seg == "**" {
		return true
	}
	if strings.HasPrefix(seg, ":") {
		return true
	}
	if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
		return true
	}
	if strings.HasPrefix(seg, "<") && strings.HasSuffix(seg, ">") {
		return true
	}
	return false
}

func isEndpointPathBoundaryBefore(text string, start int) bool {
	if start <= 0 {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(text[:start])
	if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
		// Allow host:port/path or hostname/path or {{host}}/path right before a leading '/'.
		if start < len(text) && text[start] == '/' {
			return true
		}
		return false
	}
	return true
}

func isEndpointPathBoundaryAfter(text string, end int) bool {
	if end >= len(text) {
		return true
	}
	r, _ := utf8.DecodeRuneInString(text[end:])
	return !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-')
}

func shouldSkipEndpointUsageDir(name string) bool {
	switch name {
	case ".git", ".hg", ".svn", ".idea", ".vscode", "node_modules", "vendor",
		"target", "build", "dist", "out", ".next", ".nuxt", ".venv", "venv",
		"__pycache__", ".gradle", ".mvn", "bin", "obj":
		return true
	default:
		return false
	}
}

func readBoundedRootFile(osRoot *os.Root, rel string) (string, bool) {
	info, err := osRoot.Lstat(rel)
	if err != nil || info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() > endpointUsageMaxFileLen {
		return "", false
	}
	f, err := osRoot.Open(rel)
	if err != nil {
		return "", false
	}
	defer f.Close()
	finfo, err := f.Stat()
	if err != nil || !finfo.Mode().IsRegular() || finfo.Size() > endpointUsageMaxFileLen || !os.SameFile(info, finfo) {
		return "", false
	}
	data, err := io.ReadAll(io.LimitReader(f, endpointUsageMaxFileLen+1))
	if err != nil || len(data) > endpointUsageMaxFileLen || bytes.IndexByte(data, 0) >= 0 {
		return "", false
	}
	return string(data), true
}

func searchEndpointUsages(ctx context.Context, root *workspace.Folder, overlays map[string]string, ep workspace.Endpoint) ([]workspace.TextHit, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if root == nil || root.Path == "" {
		return nil, false, nil
	}
	rx, ok := compileEndpointUsageMatcher(ep)
	if !ok {
		return nil, false, nil
	}
	osRoot, err := os.OpenRoot(root.Path)
	if err != nil {
		return nil, false, err
	}
	defer osRoot.Close()

	checkPathBoundaries := ep.Protocol != workspace.EndpointProtocolGraphQL && ep.Protocol != workspace.EndpointProtocolGRPC
	normOverlays := make(map[string]string, len(overlays))
	for k, v := range overlays {
		rel := k
		if filepath.IsAbs(k) {
			if r, relErr := filepath.Rel(root.Path, k); relErr == nil && filepath.IsLocal(r) {
				rel = r
			} else {
				continue
			}
		}
		clean := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(rel)), "./")
		if clean != "" && clean != "." && !strings.HasPrefix(clean, "../") {
			normOverlays[clean] = v
		}
	}
	gitignore := workspace.LoadGitignoreMatcher(osRoot, normOverlays)

	var hits []workspace.TextHit
	limited := false
	seenFiles := make(map[string]bool)
	entriesWalked := 0

	scanText := func(rel, text string) {
		if ctx.Err() != nil || limited || text == "" {
			return
		}
		if len(text) > endpointUsageMaxFileLen || strings.IndexByte(text, 0) >= 0 {
			return
		}
		locs := rx.FindAllStringIndex(text, -1)
		if len(locs) == 0 {
			return
		}
		index := workspace.IndexText(text)
		for _, loc := range locs {
			if checkPathBoundaries {
				if !isEndpointPathBoundaryBefore(text, loc[0]) || !isEndpointPathBoundaryAfter(text, loc[1]) {
					continue
				}
			}
			hits = append(hits, index.Hit(rel, workspace.TextMatch{
				ByteRange: workspace.ByteRange{Start: loc[0], End: loc[1]},
			}))
			if len(hits) >= endpointUsageMaxHits {
				limited = true
				return
			}
		}
	}

	walkErr := filepath.WalkDir(root.Path, func(fullPath string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return nil
		}
		if fullPath == root.Path {
			return nil
		}
		// Never follow symlinks to prevent workspace escape or symlink loops.
		if d.Type()&fs.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		entriesWalked++
		if entriesWalked > endpointUsageMaxEntries {
			limited = true
			return fs.SkipAll
		}
		relFS, relErr := filepath.Rel(root.Path, fullPath)
		if relErr != nil || !filepath.IsLocal(relFS) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel := filepath.ToSlash(relFS)
		if strings.Count(rel, "/") >= endpointUsageMaxDepth {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if shouldSkipEndpointUsageDir(d.Name()) || root.HiddenPath(rel) || gitignore.Match(rel, true) {
				return filepath.SkipDir
			}
			return nil
		}
		if root.HiddenPath(rel) || gitignore.Match(rel, false) {
			return nil
		}
		seenFiles[rel] = true
		if overlay, hasOverlay := normOverlays[rel]; hasOverlay {
			scanText(rel, overlay)
		} else if text, ok := readBoundedRootFile(osRoot, relFS); ok {
			scanText(rel, text)
		}
		if limited {
			return fs.SkipAll
		}
		return nil
	})
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if walkErr != nil && walkErr != fs.SkipAll {
		return nil, false, walkErr
	}

	// Scan any unsaved local overlays whose files aren't on disk yet.
	for rel, text := range normOverlays {
		if ctx.Err() != nil || limited {
			break
		}
		if seenFiles[rel] || !filepath.IsLocal(filepath.FromSlash(rel)) {
			continue
		}
		if root.HiddenPath(rel) || gitignore.Match(rel, false) {
			continue
		}
		scanText(rel, text)
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}

	slices.SortStableFunc(hits, func(a, b workspace.TextHit) int {
		return cmp.Or(
			strings.Compare(a.Path, b.Path),
			cmp.Compare(a.Start.Line, b.Start.Line),
			cmp.Compare(a.Start.Column, b.Start.Column),
		)
	})
	return hits, limited, nil
}

// --- 2. .http File URL Completion ---

type httpURLCompletionCtx struct {
	verb       string
	pathPrefix string
	replace    editor.Range
}

func parseHTTPCompletionContext(text string, request editor.CompletionRequest) (httpURLCompletionCtx, bool) {
	lines := strings.Split(text, "\n")
	if request.Position.Line < 0 || request.Position.Line >= len(lines) {
		return httpURLCompletionCtx{}, false
	}
	line := strings.TrimSuffix(lines[request.Position.Line], "\r")
	idx := workspace.IndexText(line)
	colByte := min(len(line), idx.Offset(workspace.Position{Line: 0, Column: request.Position.Column}))
	before := line[:colByte]
	m := httpRequestLineRE.FindStringSubmatchIndex(before)
	if m == nil {
		return httpURLCompletionCtx{}, false
	}
	verb := strings.ToUpper(before[m[2]:m[3]])
	urlStart := m[4]
	urlPart := before[urlStart:]
	// If the user already typed a space after the URL (e.g., "GET /users HTTP/1.1"), don't complete URL.
	if strings.ContainsAny(urlPart, " \t") {
		return httpURLCompletionCtx{}, false
	}

	pathStartByte := urlStart
	pathPrefix := urlPart
	switch {
	case httpSchemePrefixRE.MatchString(urlPart):
		// Require a non-empty host AND a leading '/' for the path before completing.
		hm := httpHostPathRE.FindStringSubmatchIndex(urlPart)
		if hm == nil {
			return httpURLCompletionCtx{}, false
		}
		pathStartByte = urlStart + hm[2]
		pathPrefix = urlPart[hm[2]:]
	case strings.HasPrefix(urlPart, "{{"):
		vm := httpVarHostRE.FindStringSubmatchIndex(urlPart)
		if vm == nil {
			return httpURLCompletionCtx{}, false
		}
		pathStartByte = urlStart + vm[2]
		pathPrefix = urlPart[vm[2]:]
	}
	// Do not replace when the caret is already inside query or fragment parts.
	if strings.ContainsAny(pathPrefix, "?#") {
		return httpURLCompletionCtx{}, false
	}

	startCol := workspace.UTF16Len(line[:pathStartByte])
	return httpURLCompletionCtx{
		verb:       verb,
		pathPrefix: pathPrefix,
		replace: editor.Range{
			Start: editor.Position{Line: request.Position.Line, Column: startCol},
			End:   request.Position,
		},
	}, true
}

func buildHTTPEndpointCompletionItems(endpoints []workspace.Endpoint, ctx httpURLCompletionCtx) []editor.CompletionItem {
	prefixLower := strings.ToLower(ctx.pathPrefix)
	seen := make(map[string]bool, len(endpoints))
	items := make([]editor.CompletionItem, 0, len(endpoints))
	for _, ep := range endpoints {
		if ep.Protocol == workspace.EndpointProtocolGRPC {
			continue
		}
		p := strings.TrimSpace(ep.Path)
		if p == "" {
			continue
		}
		if hashIdx := strings.IndexByte(p, '#'); hashIdx >= 0 {
			p = p[:hashIdx]
		}
		if !strings.HasPrefix(p, "/") {
			p = "/" + p
		}
		if prefixLower != "" {
			pLower := strings.ToLower(p)
			if !strings.HasPrefix(pLower, prefixLower) && !strings.Contains(pLower, strings.TrimPrefix(prefixLower, "/")) {
				continue
			}
		}
		method := strings.ToUpper(ep.Method)
		dedupKey := method + " " + p
		if seen[dedupKey] {
			continue
		}
		seen[dedupKey] = true

		// Prioritize endpoints matching the typed HTTP verb.
		rank := "1_"
		if method == ctx.verb || method == "" || method == "ANY" {
			rank = "0_"
		}
		detailParts := make([]string, 0, 3)
		if method != "" {
			detailParts = append(detailParts, method)
		}
		if ep.Framework != "" {
			detailParts = append(detailParts, ep.Framework)
		}
		if ep.Module != "" {
			detailParts = append(detailParts, ep.Module)
		}
		repRange := ctx.replace
		items = append(items, editor.CompletionItem{
			Label:      p,
			InsertText: p,
			FilterText: p,
			SortText:   rank + strings.ToLower(p),
			Kind:       "value",
			Detail:     strings.Join(detailParts, " · "),
			Range:      &repRange,
		})
	}
	return items
}

func (w *workbench) httpCompletion(b *buffer, request editor.CompletionRequest) {
	if w.active.Get() != b || b.composing.Get() || w.openDialog.Get() != "" {
		return
	}
	sequence, prefs, enabled := w.beginCompletion(b, request)
	if !enabled {
		return
	}
	liveItems := w.liveTemplateCompletionItems(b, request)
	urlCtx, isURL := parseHTTPCompletionContext(b.text, request)
	if !isURL {
		w.showCompletions(b, request, sequence, prefs, liveItems)
		return
	}
	tree := w.bufferProjectTree(b)
	if tree == nil || tree.endpoints == nil {
		w.showCompletions(b, request, sequence, prefs, liveItems)
		return
	}
	ep := tree.endpoints
	if ep.loaded && !ep.dirty && !ep.loading.GetUntracked() {
		items := append(buildHTTPEndpointCompletionItems(ep.items.GetUntracked(), urlCtx), liveItems...)
		w.showCompletions(b, request, sequence, prefs, items)
		return
	}
	// Reuse any in-flight single-flight discovery for the current refreshSeq,
	// or start one off-engine discovery run so rapid trigger characters never fan out.
	version := b.version.Get()
	if ep.pendingCompletions == nil {
		ep.pendingCompletions = make(map[*buffer]func([]workspace.Endpoint))
	}
	ep.pendingCompletions[b] = func(found []workspace.Endpoint) {
		if w.disposed || w.active.Get() != b || b.version.Get() != version ||
			b.completionRequest != sequence || b.composing.Get() || w.openDialog.Get() != "" {
			return
		}
		items := append(buildHTTPEndpointCompletionItems(found, urlCtx), liveItems...)
		w.showCompletions(b, request, sequence, prefs, items)
	}
	if !ep.hasCurrentInFlight() {
		w.refreshEndpoints(tree)
	}
}

// --- 3. Search Everywhere Endpoints Provider ---

func looksLikeEndpointQuery(raw string) bool {
	q := strings.TrimSpace(raw)
	if q == "" {
		return false
	}
	if strings.HasPrefix(q, "/") {
		return true
	}
	upper := strings.ToUpper(q)
	for _, verb := range endpointQueryVerb {
		if strings.HasPrefix(upper, verb) {
			return true
		}
	}
	return false
}

func matchEndpointForSearch(ep workspace.Endpoint, rawQuery string) (int, []int, bool) {
	q := strings.TrimSpace(rawQuery)
	if q == "" {
		return 100, nil, true
	}
	methodFilter := ""
	pathQuery := q
	if parts := strings.Fields(q); len(parts) >= 2 {
		first := strings.ToUpper(parts[0])
		switch first {
		case "GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS", "WS", "RPC", "QUERY", "MUTATION", "SUBSCRIPTION":
			methodFilter = first
			pathQuery = strings.TrimSpace(strings.TrimPrefix(q, parts[0]))
		}
	}
	badge := strings.ToUpper(endpointMethodBadgeLabel(ep.Method))
	if methodFilter != "" && badge != methodFilter && strings.ToUpper(ep.Method) != methodFilter {
		return 0, nil, false
	}
	if pathQuery == "" {
		return 300, nil, true
	}
	if score, ind, ok := seMatch(ep.Path, pathQuery); ok {
		return score + 400, ind, true
	}
	// Substring fallback on path for queries like "/orders" or "api/pay" using rune indices.
	if runeIdx, ind, ok := endpointSubstringRuneIndices(ep.Path, pathQuery); ok {
		return max(180, 320-runeIdx), ind, true
	}
	if ep.Handler != "" {
		if score, _, ok := seMatch(ep.Handler, pathQuery); ok {
			return score + 180, nil, true
		}
	}
	hay := strings.ToLower(ep.Framework + " " + ep.Module + " " + string(ep.Protocol) + " " + ep.Summary + " " + ep.File)
	if strings.Contains(hay, strings.ToLower(pathQuery)) {
		return 120, nil, true
	}
	return 0, nil, false
}

func endpointSubstringRuneIndices(target, query string) (int, []int, bool) {
	tRunes := []rune(target)
	qRunes := []rune(query)
	if len(qRunes) == 0 || len(qRunes) > len(tRunes) {
		return 0, nil, false
	}
	for i := 0; i <= len(tRunes)-len(qRunes); i++ {
		matched := true
		for j := range qRunes {
			if unicode.ToLower(tRunes[i+j]) != unicode.ToLower(qRunes[j]) {
				matched = false
				break
			}
		}
		if matched {
			ind := make([]int, len(qRunes))
			for j := range qRunes {
				ind[j] = i + j
			}
			return i, ind, true
		}
	}
	return 0, nil, false
}

func (w *workbench) endpointsSearch(cx *core.Scope, search *actionSearch, query *core.Signal[string]) fileSearchResults {
	results := newCommandResults(cx)
	tr := locales.For(cx)

	// Trigger lazy off-engine endpoint indexing when Endpoints tab is opened or All query looks like an endpoint.
	cx.Effect(func() {
		tree := w.project.Get()
		if tree == nil || tree.endpoints == nil {
			return
		}
		mode := search.mode.Get()
		q := query.Get()
		if mode != endpointsScope && (mode != allScope || !looksLikeEndpointQuery(q)) {
			return
		}
		if (!tree.endpoints.loaded || tree.endpoints.dirty) && !tree.endpoints.hasCurrentInFlight() {
			w.refreshEndpoints(tree)
		}
	})

	cx.Effect(func() {
		tree := w.project.Get()
		mode := search.mode.Get()
		q := query.Get()
		dark := cx.Dark()
		if tree == nil || tree.endpoints == nil {
			results.loading.Set(false)
			results.items.Set(nil)
			results.meta.Set(nil)
			return
		}
		if mode != endpointsScope && (mode != allScope || strings.TrimSpace(q) == "") {
			results.loading.Set(false)
			results.items.Set(nil)
			results.meta.Set(nil)
			return
		}
		if mode == allScope && !looksLikeEndpointQuery(q) && !tree.endpoints.loaded {
			results.loading.Set(false)
			results.items.Set(nil)
			results.meta.Set(nil)
			return
		}
		results.loading.Set(tree.endpoints.loading.Get())
		allEndpoints := tree.endpoints.items.Get()

		type scoredEP struct {
			item  base.CommandItem
			meta  seItemMeta
			ep    workspace.Endpoint
			score int
		}
		var scored []scoredEP
		group := ""
		if mode == allScope {
			group = tr.Endpoints()
		}
		for _, ep := range allEndpoints {
			score, ind, ok := matchEndpointForSearch(ep, q)
			if !ok {
				continue
			}
			// In All scope with non-endpoint-like query, require a direct path/handler match to keep All crisp.
			if mode == allScope && !looksLikeEndpointQuery(q) && score < 180 {
				continue
			}
			id := "endpoint:" + ep.ID()
			label := ep.Path
			if label == "" {
				label = ep.Handler
			}
			var containerParts []string
			if ep.Framework != "" {
				containerParts = append(containerParts, ep.Framework)
			}
			if ep.Module != "" {
				containerParts = append(containerParts, ep.Module)
			}
			container := strings.Join(containerParts, " · ")
			desc := ""
			if ep.File != "" {
				desc = filepath.Base(ep.File)
				if ep.Line >= 0 {
					desc = fmt.Sprintf("%s:%d", desc, ep.Line+1)
				}
			}
			footer := endpointMethodBadgeLabel(ep.Method) + " " + label
			if container != "" {
				footer += " | " + container
			}
			if ep.File != "" {
				footer += " | " + filepath.ToSlash(ep.File)
				if ep.Line >= 0 {
					footer += fmt.Sprintf(":%d", ep.Line+1)
				}
			}
			line0 := max(0, ep.Line)
			col0 := max(0, ep.Column)
			scored = append(scored, scoredEP{
				ep:    ep,
				score: score,
				item: base.CommandItem{
					ID:          id,
					Label:       label,
					Description: desc,
					Group:       group,
					Icon:        endpointNodeIcon(ep).SVG(dark, 16),
				},
				meta: seItemMeta{
					indices:        ind,
					container:      container,
					footerInfo:     footer,
					previewPath:    ep.File,
					previewDisplay: filepath.ToSlash(ep.File),
					previewLine:    line0,
					previewCol:     col0,
					canSplit:       ep.File != "",
					endpointBadge:  endpointMethodBadgeLabel(ep.Method),
					endpointMethod: ep.Method,
				},
			})
		}

		slices.SortStableFunc(scored, func(a, b scoredEP) int {
			return cmp.Or(
				cmp.Compare(b.score, a.score),
				strings.Compare(a.ep.Path, b.ep.Path),
				strings.Compare(a.ep.Method, b.ep.Method),
				strings.Compare(a.ep.File, b.ep.File),
			)
		})
		limit := 100
		if mode == allScope {
			limit = 8
		}
		if len(scored) > limit {
			scored = scored[:limit]
		}

		items := make([]base.CommandItem, 0, len(scored))
		meta := make(map[string]seItemMeta, len(scored))
		if search.endpoints == nil {
			search.endpoints = make(map[string]workspace.Endpoint, len(scored))
		}
		for _, s := range scored {
			items = append(items, s.item)
			meta[s.item.ID] = s.meta
			search.endpoints[s.item.ID] = s.ep
		}
		results.items.Set(items)
		results.meta.Set(meta)
	})

	return results
}
