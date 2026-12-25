package workbench

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	posixpath "path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	usagesPopupMaxPreviewBytes = 512 * 1024
	usagesPopupMaxItems        = 200
	usagesPopupMeasureSample   = 16
)

type usagesPopupItem struct {
	location    workspace.SourceLocation
	displayPath string
	fileName    string
	lineNumber  int // 1-based
	lineText    string
	matchStart  int // UTF-8 byte offset within lineText
	matchEnd    int // UTF-8 byte offset within lineText
	fromPlugin  bool
}

type usagesPopup struct {
	tab                *buffer
	version            uint64
	initialCaret       editor.Position
	initialViewChanged uint64
	wordRange          editor.Range
	anchor             core.Bounds
	atDeclaration      bool
	symbol             string
	signature          string
	container          string
	query              *goUsageQuery
	extraLocations     []workspace.SourceLocation
	items              []usagesPopupItem
	totalCount         int
	ref                core.Ref
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isWindowsDrivePath(s string) bool {
	return len(s) >= 2 && s[1] == ':' && isASCIILetter(s[0])
}

func normalizeNavigationPath(p string) string {
	return normalizeNavigationPathCached(p, nil)
}

func normalizeNavigationPathCached(p string, realCache map[string]string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	if isPluginVirtualDocumentID(trimmed) {
		return trimmed
	}
	// Windows drive-letter paths (e.g. c:\foo\bar or C:/foo/bar), handled identically on all platforms.
	if isWindowsDrivePath(trimmed) {
		drive := strings.ToUpper(trimmed[:1])
		rest := strings.ReplaceAll(trimmed[2:], "\\", "/")
		if strings.HasPrefix(rest, "/") {
			if realCache != nil {
				if cached, ok := realCache[trimmed]; ok {
					return cached
				}
			}
			native := drive + ":" + filepath.FromSlash(rest)
			if real, err := filepath.EvalSymlinks(native); err == nil {
				if isWindowsDrivePath(real) {
					drive = strings.ToUpper(real[:1])
					rest = strings.ReplaceAll(real[2:], "\\", "/")
				}
			}
			norm := drive + ":" + posixpath.Clean(rest)
			if realCache != nil {
				realCache[trimmed] = norm
			}
			return norm
		}
		return drive + ":" + posixpath.Clean(rest)
	}
	// POSIX absolute paths (including macOS /var -> /private/var canonicalization).
	if strings.HasPrefix(trimmed, "/") || filepath.IsAbs(trimmed) {
		if realCache != nil {
			if cached, ok := realCache[trimmed]; ok {
				return cached
			}
		}
		clean := filepath.Clean(trimmed)
		if real, err := filepath.EvalSymlinks(clean); err == nil {
			clean = filepath.Clean(real)
		}
		norm := filepath.ToSlash(clean)
		if isWindowsDrivePath(norm) {
			norm = strings.ToUpper(norm[:1]) + norm[1:]
		}
		if realCache != nil {
			realCache[trimmed] = norm
		}
		return norm
	}
	// Relative paths: normalize both `\` and `/` cleanly on every OS.
	slashed := strings.ReplaceAll(trimmed, "\\", "/")
	clean := posixpath.Clean(slashed)
	return strings.TrimPrefix(clean, "./")
}

func sameNavigationPath(a, b string) bool {
	return normalizeNavigationPath(a) == normalizeNavigationPath(b)
}

func rangeHasWidth(loc workspace.SourceLocation) bool {
	return comparePosition(editor.Position(loc.Start), editor.Position(loc.End)) < 0
}

func rangeContainsPosition(loc workspace.SourceLocation, pos editor.Position) bool {
	start := editor.Position(loc.Start)
	end := editor.Position(loc.End)
	if comparePosition(end, start) < 0 {
		end = start
	}
	return comparePosition(start, pos) <= 0 && comparePosition(pos, end) <= 0
}

func rangesOverlapSameLine(a, b workspace.SourceLocation) bool {
	if a.Start.Line != b.Start.Line {
		return false
	}
	if a.Start == b.Start {
		return true
	}
	aEnd := a.End
	if comparePosition(editor.Position(aEnd), editor.Position(a.Start)) < 0 {
		aEnd = a.Start
	}
	bEnd := b.End
	if comparePosition(editor.Position(bEnd), editor.Position(b.Start)) < 0 {
		bEnd = b.Start
	}
	if rangeHasWidth(a) && rangeContainsPosition(a, editor.Position(b.Start)) {
		return true
	}
	if rangeHasWidth(b) && rangeContainsPosition(b, editor.Position(a.Start)) {
		return true
	}
	if rangeHasWidth(a) && rangeHasWidth(b) &&
		comparePosition(editor.Position(a.Start), editor.Position(bEnd)) < 0 &&
		comparePosition(editor.Position(b.Start), editor.Position(aEnd)) < 0 {
		return true
	}
	return false
}

// locationMatchesCursor reports whether loc points at the symbol under position/wordRange
// in the current file (inclusive of range boundaries and zero-width symbol starts).
func locationMatchesCursor(loc workspace.SourceLocation, path string, position editor.Position, wordRange editor.Range) bool {
	if !sameNavigationPath(loc.Path, path) {
		return false
	}
	if rangeContainsPosition(loc, position) {
		return true
	}
	if wordRange.Start != wordRange.End {
		wordLoc := workspace.SourceLocation{
			Path:  path,
			Start: workspace.Position(wordRange.Start),
			End:   workspace.Position(wordRange.End),
		}
		if rangesOverlapSameLine(loc, wordLoc) {
			return true
		}
	}
	return false
}

func filterOutSelfLocations(locs []workspace.SourceLocation, path string, position editor.Position, wordRange editor.Range) []workspace.SourceLocation {
	if len(locs) == 0 {
		return nil
	}
	out := make([]workspace.SourceLocation, 0, len(locs))
	for _, loc := range locs {
		if locationMatchesCursor(loc, path, position, wordRange) {
			continue
		}
		out = append(out, loc)
	}
	return out
}

func sortNavigationLocations(locs []workspace.SourceLocation) {
	if len(locs) <= 1 {
		return
	}
	realCache := make(map[string]string, 16)
	slices.SortStableFunc(locs, func(a, b workspace.SourceLocation) int {
		return cmp.Or(
			strings.Compare(normalizeNavigationPathCached(a.Path, realCache), normalizeNavigationPathCached(b.Path, realCache)),
			cmp.Compare(a.Start.Line, b.Start.Line),
			cmp.Compare(a.Start.Column, b.Start.Column),
			cmp.Compare(a.End.Line, b.End.Line),
			cmp.Compare(a.End.Column, b.End.Column),
		)
	})
}

// dedupeNavigationLocations merges primary and extra navigation targets in ~O(N) time
// by bucketing entries on (normalizedPath, startLine) while preserving primary ordering
// and upgrading zero-width ranges when a duplicate supplies a full Start..End range.
func dedupeNavigationLocations(primary, extra []workspace.SourceLocation) []workspace.SourceLocation {
	total := len(primary) + len(extra)
	if total == 0 {
		return nil
	}
	type navBucketKey struct {
		path string
		line int
	}
	buckets := make(map[navBucketKey][]int, total)
	realCache := make(map[string]string, 16)
	out := make([]workspace.SourceLocation, 0, total)
	add := func(loc workspace.SourceLocation) {
		norm := normalizeNavigationPathCached(loc.Path, realCache)
		if norm == "" {
			return
		}
		key := navBucketKey{path: norm, line: loc.Start.Line}
		for _, idx := range buckets[key] {
			if rangesOverlapSameLine(out[idx], loc) {
				if !rangeHasWidth(out[idx]) && rangeHasWidth(loc) {
					out[idx].Start = loc.Start
					out[idx].End = loc.End
				}
				return
			}
		}
		buckets[key] = append(buckets[key], len(out))
		out = append(out, loc)
	}
	for _, loc := range primary {
		add(loc)
	}
	for _, loc := range extra {
		add(loc)
	}
	return out
}

// isDeclarationSite conservatively checks whether position/wordRange sits on a
// symbol declaration in text (for cases where an LSP returns empty on a declaration).
// It returns false for member call sites (e.g. `dao.insert(...)`) and markup files.
func isDeclarationSite(text, lang string, outline *fileOutline, version uint64, path string, position editor.Position, wordRange editor.Range) bool {
	if wordRange.Start == wordRange.End {
		return false
	}
	switch editorLanguage(lang) {
	case "xml", "html", "json", "yaml", "markdown", "http", "plaintext":
		return false
	}
	if outline != nil && outline.version == version && sameNavigationPath(outline.path, path) {
		var matchOutline func([]workspace.Symbol) bool
		matchOutline = func(syms []workspace.Symbol) bool {
			for _, s := range syms {
				if s.NameAt.Line == position.Line &&
					s.NameAt.Column >= wordRange.Start.Column &&
					s.NameAt.Column <= wordRange.End.Column {
					return true
				}
				if len(s.Children) > 0 && matchOutline(s.Children) {
					return true
				}
			}
			return false
		}
		if matchOutline(outline.symbols) {
			return true
		}
	}

	// Fallback line heuristic when outline is unavailable or not yet indexed.
	idx := workspace.IndexText(text)
	startByte := idx.Offset(workspace.Position(wordRange.Start))
	endByte := idx.Offset(workspace.Position(wordRange.End))
	if startByte < 0 || endByte <= startByte || endByte > len(text) {
		return false
	}
	lineStart := strings.LastIndexByte(text[:startByte], '\n') + 1
	lineEnd := strings.IndexByte(text[endByte:], '\n')
	if lineEnd < 0 {
		lineEnd = len(text)
	} else {
		lineEnd += endByte
	}
	prefix := strings.TrimSpace(text[lineStart:startByte])
	suffix := strings.TrimSpace(strings.TrimSuffix(text[endByte:lineEnd], "\r"))

	// Member access (`dao.insert(...)`, `obj->insert`, `ns::insert`) is a call/reference, not a declaration.
	if strings.HasSuffix(prefix, ".") || strings.HasSuffix(prefix, "->") || strings.HasSuffix(prefix, "::") {
		return false
	}
	if prefix == "" {
		return false
	}

	// Type / function keyword declarations.
	fields := strings.Fields(prefix)
	lastWord := fields[len(fields)-1]
	switch lastWord {
	case "func", "def", "fn", "function", "class", "interface", "enum", "struct", "trait", "record", "type", "protocol":
		return true
	case "return", "new", "throw", "yield", "await", "case", "if", "for", "while", "switch", "catch":
		return false
	}

	// Method/function declaration in Java/Kotlin/C#/C/C++/TS: `<modifiers/returnType> name(...)`
	// followed by `;`, `{`, `throws`, `:` or `->` (and no assignment `=` before name).
	if strings.HasPrefix(suffix, "(") && !strings.Contains(prefix, "=") &&
		!strings.Contains(prefix, "(") && !strings.Contains(prefix, ",") {
		for _, kw := range fields {
			switch kw {
			case "return", "new", "throw", "else", "case", "assert":
				return false
			}
		}
		if strings.HasSuffix(suffix, ";") || strings.HasSuffix(suffix, "{") ||
			strings.Contains(suffix, ") throws ") || strings.HasSuffix(suffix, ",") ||
			strings.HasSuffix(suffix, "(") {
			return true
		}
	}
	return false
}

func usagesPopupHeaderInfo(text, path string, outline *fileOutline, version uint64, pos editor.Position, symbolName string) (signature, container string) {
	signature = symbolName
	lines := strings.Split(text, "\n")
	if pos.Line >= 0 && pos.Line < len(lines) {
		line := strings.TrimSpace(strings.TrimSuffix(lines[pos.Line], "\r"))
		if symbolName != "" {
			if idx := strings.Index(line, symbolName); idx >= 0 {
				rest := line[idx:]
				if openParen := strings.IndexByte(rest, '('); openParen == len(symbolName) {
					if closeParen := strings.IndexByte(rest[openParen:], ')'); closeParen >= 0 {
						sig := strings.TrimSpace(rest[:openParen+closeParen+1])
						if len(sig) > 0 && len(sig) <= 96 {
							signature = sig
						}
					}
				}
			}
		}
	}

	// Extract package name (Java/Kotlin/Go) if available.
	pkgName := ""
	for i := 0; i < min(len(lines), 24); i++ {
		trimmed := strings.TrimSpace(strings.TrimSuffix(lines[i], "\r"))
		if rest, ok := strings.CutPrefix(trimmed, "package "); ok {
			rest = strings.TrimSpace(strings.TrimSuffix(rest, ";"))
			if rest != "" && !strings.ContainsAny(rest, " \t") {
				pkgName = rest
			}
			break
		}
	}

	// Find enclosing type/container from outline if available.
	if outline != nil && outline.version == version && sameNavigationPath(outline.path, path) {
		var findEnclosing func([]workspace.Symbol, string) string
		findEnclosing = func(syms []workspace.Symbol, current string) string {
			for _, s := range syms {
				if pos.Line >= s.Start.Line && pos.Line <= s.End.Line {
					next := current
					if s.Name != "" && s.Name != symbolName {
						if next != "" {
							next += "." + s.Name
						} else {
							next = s.Name
						}
					}
					if len(s.Children) > 0 {
						if deeper := findEnclosing(s.Children, next); deeper != "" {
							return deeper
						}
					}
					if next != "" {
						return next
					}
				}
			}
			return ""
		}
		container = findEnclosing(outline.symbols, "")
	}
	if container == "" {
		base := filepath.Base(path)
		if ext := filepath.Ext(base); ext != "" {
			container = strings.TrimSuffix(base, ext)
		} else {
			container = base
		}
	}
	if pkgName != "" && container != "" && !strings.HasPrefix(container, pkgName+".") {
		container = pkgName + "." + container
	}
	return signature, container
}

// readSafeRootFile reads a regular, non-symlink, UTF-8 text file confined within rootDir
// using os.OpenRoot + Lstat + SameFile + io.LimitReader to prevent symlink escapes,
// TOCTOU swaps, and unbounded reads of huge generated/binary files.
func readSafeRootFile(ctx context.Context, rootDir, rel string, maxBytes int64) (string, bool) {
	if ctx != nil && ctx.Err() != nil {
		return "", false
	}
	if rootDir == "" || rel == "" || maxBytes <= 0 {
		return "", false
	}
	relFS := filepath.FromSlash(rel)
	if !filepath.IsLocal(relFS) || relFS == "." {
		return "", false
	}
	osRoot, err := os.OpenRoot(rootDir)
	if err != nil {
		return "", false
	}
	defer osRoot.Close()
	info, err := osRoot.Lstat(relFS)
	if err != nil || info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() > maxBytes {
		return "", false
	}
	f, err := osRoot.Open(relFS)
	if err != nil {
		return "", false
	}
	defer f.Close()
	finfo, err := f.Stat()
	if err != nil || !finfo.Mode().IsRegular() || finfo.Size() > maxBytes || !os.SameFile(info, finfo) {
		return "", false
	}
	if ctx != nil && ctx.Err() != nil {
		return "", false
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || int64(len(data)) > maxBytes || bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return "", false
	}
	return strings.ReplaceAll(string(data), "\r\n", "\n"), true
}

// readSafeExternalLibraryFile safely reads an external library text file strictly confined
// to one of extRoots, rejecting symlink escapes (leaf or intermediate) and oversized/binary files.
func readSafeExternalLibraryFile(ctx context.Context, extRoots []string, absPath string, maxBytes int64) (string, bool) {
	if ctx != nil && ctx.Err() != nil {
		return "", false
	}
	libRoot, rel := resolveExternalLibraryPathInRoots(extRoots, absPath)
	if libRoot == "" || rel == "" || rel == "." {
		return "", false
	}
	return readSafeRootFile(ctx, libRoot, rel, maxBytes)
}

func normalizeOpenTextsMap(openTexts map[string]string) map[string]string {
	if len(openTexts) == 0 {
		return nil
	}
	norm := make(map[string]string, len(openTexts))
	realCache := make(map[string]string, 8)
	for k, v := range openTexts {
		nk := normalizeNavigationPathCached(k, realCache)
		if nk != "" {
			norm[nk] = v
		}
	}
	return norm
}

func readNavigationFileText(ctx context.Context, root *workspace.Folder, normOpenTexts map[string]string, extRoots []string, locPath string) (string, bool) {
	if ctx != nil && ctx.Err() != nil {
		return "", false
	}
	norm := normalizeNavigationPath(locPath)
	if normOpenTexts != nil {
		if text, ok := normOpenTexts[norm]; ok {
			if strings.IndexByte(text, 0) >= 0 || !utf8.ValidString(text) {
				return "", false
			}
			return text, true
		}
	}
	if root != nil && root.Path != "" {
		relFS := filepath.FromSlash(strings.ReplaceAll(locPath, "\\", "/"))
		if filepath.IsLocal(relFS) && relFS != "." {
			return readSafeRootFile(ctx, root.Path, relFS, usagesPopupMaxPreviewBytes)
		}
	}
	if filepath.IsAbs(locPath) || isWindowsDrivePath(locPath) {
		return readSafeExternalLibraryFile(ctx, extRoots, locPath, usagesPopupMaxPreviewBytes)
	}
	return "", false
}

func buildUsagesPopupItems(
	ctx context.Context,
	root *workspace.Folder,
	openTexts map[string]string,
	extRoots []string,
	locs []workspace.SourceLocation,
	pluginCount int,
	symbolName string,
) []usagesPopupItem {
	if len(locs) == 0 {
		return nil
	}
	limit := min(len(locs), usagesPopupMaxItems)
	normOpen := normalizeOpenTextsMap(openTexts)
	realCache := make(map[string]string, 16)
	indexCache := make(map[string]workspace.TextIndex, min(limit, 32))
	textCache := make(map[string]string, min(limit, 32))
	items := make([]usagesPopupItem, 0, limit)
	for i := 0; i < limit; i++ {
		if ctx != nil && ctx.Err() != nil {
			break
		}
		loc := locs[i]
		norm := normalizeNavigationPathCached(loc.Path, realCache)
		text, loaded := textCache[norm]
		if !loaded {
			if t, ok := readNavigationFileText(ctx, root, normOpen, extRoots, loc.Path); ok {
				text = t
				textCache[norm] = t
				indexCache[norm] = workspace.IndexText(t)
			} else {
				// Negative cache so repeated references to an unreadable/oversized file do not re-stat.
				textCache[norm] = ""
			}
		}
		lineText := ""
		matchStart, matchEnd := 0, 0
		if idx, ok := indexCache[norm]; ok {
			startByte := idx.Offset(loc.Start)
			endByte := idx.Offset(loc.End)
			if endByte < startByte {
				endByte = startByte
			}
			lineStart := strings.LastIndexByte(text[:min(startByte, len(text))], '\n') + 1
			lineEnd := strings.IndexByte(text[lineStart:], '\n')
			if lineEnd < 0 {
				lineEnd = len(text)
			} else {
				lineEnd += lineStart
			}
			rawLine := strings.TrimSuffix(text[lineStart:lineEnd], "\r")
			leadTrim := len(rawLine) - len(strings.TrimLeftFunc(rawLine, unicode.IsSpace))
			trimmed := strings.TrimSpace(rawLine)
			lineText = trimmed

			relStart := max(0, startByte-lineStart-leadTrim)
			relEnd := max(relStart, endByte-lineStart-leadTrim)
			if relStart > len(trimmed) {
				relStart = len(trimmed)
			}
			if relEnd > len(trimmed) {
				relEnd = len(trimmed)
			}
			// When a provider (such as MybatisX XML statement targets) supplies a zero-width
			// Start position, highlight the identifier/symbol at or near relStart.
			if relStart == relEnd && trimmed != "" {
				relStart, relEnd = inferHighlightSpan(trimmed, relStart, symbolName)
			}
			matchStart, matchEnd = relStart, relEnd
		}
		display := filepath.ToSlash(loc.Path)
		items = append(items, usagesPopupItem{
			location:    loc,
			displayPath: display,
			fileName:    filepath.Base(loc.Path),
			lineNumber:  loc.Start.Line + 1,
			lineText:    lineText,
			matchStart:  matchStart,
			matchEnd:    matchEnd,
			fromPlugin:  i < pluginCount,
		})
	}
	return items
}

func inferHighlightSpan(line string, at int, symbolName string) (int, int) {
	if at < 0 {
		at = 0
	}
	if at > len(line) {
		at = len(line)
	}
	isWord := func(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }
	if symbolName != "" {
		searchFrom := max(0, at-2)
		if rel := strings.Index(line[searchFrom:], symbolName); rel >= 0 && rel <= 8 {
			s := searchFrom + rel
			return s, s + len(symbolName)
		}
	}
	pos := at
	if pos < len(line) && (line[pos] == '"' || line[pos] == '\'') {
		pos++
	}
	left, right := pos, pos
	for left > 0 {
		r, n := utf8.DecodeLastRuneInString(line[:left])
		if !isWord(r) {
			break
		}
		left -= n
	}
	for right < len(line) {
		r, n := utf8.DecodeRuneInString(line[right:])
		if !isWord(r) {
			break
		}
		right += n
	}
	if right > left {
		return left, right
	}
	if symbolName != "" {
		if idx := strings.Index(line, symbolName); idx >= 0 {
			return idx, idx + len(symbolName)
		}
	}
	return 0, 0
}

func (w *workbench) editorAnchorBounds(tab *buffer, wordRange editor.Range) core.Bounds {
	if tab == nil {
		return core.Bounds{}
	}
	if wordRange.Start != wordRange.End {
		if boxes := tab.ref.RangeBounds(wordRange); len(boxes) > 0 {
			if b := boxes[0].Page; b.Size.Width > 0 || b.Size.Height > 0 {
				return b
			}
		}
	}
	if caret, ok := tab.ref.CaretBounds(); ok {
		return caret.Page
	}
	return core.Bounds{}
}

func isAnchorVisibleInWindow(b core.Bounds, win core.Size) bool {
	if b.Size.Width <= 0 && b.Size.Height <= 0 {
		return false
	}
	if win.Width > 0 && (b.Origin.X+b.Size.Width < 0 || b.Origin.X > win.Width) {
		return false
	}
	if win.Height > 0 && (b.Origin.Y+b.Size.Height < 0 || b.Origin.Y > win.Height) {
		return false
	}
	return true
}

func (w *workbench) fallbackUsagesPopupAnchor(win core.Size) core.Bounds {
	width := max(core.Points(480), win.Width)
	height := max(core.Points(320), win.Height)
	return core.Bounds{
		Origin: core.Point{
			X: max(8, width/2-220),
			Y: max(w.metrics().header+8, height/5),
		},
		Size: core.Size{Width: 1, Height: 1},
	}
}

func (w *workbench) showUsagesChooserPopup(
	tree *projectTree,
	tab *buffer,
	version uint64,
	wordRange editor.Range,
	atDeclaration bool,
	symbolName, signature, container string,
	query *goUsageQuery,
	extraLocations []workspace.SourceLocation,
	items []usagesPopupItem,
	totalCount int,
) {
	if tree == nil || tab == nil || len(items) == 0 || tree.usagesPopup == nil {
		return
	}
	if totalCount < len(items) {
		totalCount = len(items)
	}
	anchor := w.editorAnchorBounds(tab, wordRange)
	popup := &usagesPopup{
		tab:                tab,
		version:            version,
		initialCaret:       tab.caret.GetUntracked(),
		initialViewChanged: tab.viewChanged.GetUntracked(),
		wordRange:          wordRange,
		anchor:             anchor,
		atDeclaration:      atDeclaration,
		symbol:             symbolName,
		signature:          signature,
		container:          container,
		query:              query,
		extraLocations:     slices.Clone(extraLocations),
		items:              items,
		totalCount:         totalCount,
	}
	w.cx.Batch(func() {
		if tree.docPopup != nil && tree.docPopup.GetUntracked() != nil {
			tree.docPopup.Set(nil)
		}
		tree.usagesPopup.Set(popup)
	})
	w.cx.Post(func() {
		if !w.disposed && tree.usagesPopup.GetUntracked() == popup {
			popup.ref.Focus()
		}
	})
}

func (w *workbench) inlineUsagesPopup(cx *core.Scope, tree *projectTree) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if tree == nil || tree.usagesPopup == nil {
			return nil
		}
		popup := tree.usagesPopup.Get()
		if popup == nil || len(popup.items) == 0 {
			return nil
		}

		// Allocate selection and button-focus signals on this dynamic child scope
		// so they are automatically disposed when the popup closes.
		selected := core.NewSignal(cx, 0)
		openBtnFocused := core.NewSignal(cx, false)
		openBtnRef := new(core.Ref)
		var listRef core.Ref
		scrollY := core.Points(0)
		rowHeight := max(core.Points(24), w.metrics().row)
		hadInitialAnchor := isAnchorVisibleInWindow(popup.anchor, cx.Env().Window())

		closePopup := func(restoreFocus bool) {
			if tree.usagesPopup.GetUntracked() == popup {
				tree.usagesPopup.Set(nil)
			}
			if restoreFocus {
				w.focusActiveEditor()
			}
		}
		choose := func(idx int) {
			if idx < 0 || idx >= len(popup.items) {
				return
			}
			target := popup.items[idx].location
			closePopup(false)
			if tree.ctx.Err() == nil && w.project.Get() == tree {
				w.openSourceLocation(tree, target)
			}
		}
		openInFindWindow := func() {
			q := popup.query
			extras := popup.extraLocations
			closePopup(false)
			if q != nil && tree.ctx.Err() == nil && w.project.Get() == tree {
				w.showGoUsagesWithExtras(tree, *q, extras)
			}
		}
		scrollToSelection := func(idx int) {
			if bounds, ok := listRef.Bounds(); ok && bounds.Size.Height > 0 {
				top := core.Points(idx) * rowHeight
				bottom := core.Points(idx+1) * rowHeight
				if bottom > scrollY+bounds.Size.Height {
					scrollY = bottom - bounds.Size.Height
					listRef.ScrollTo(core.Point{Y: scrollY}, false)
				} else if top < scrollY {
					scrollY = top
					listRef.ScrollTo(core.Point{Y: scrollY}, false)
				}
			}
		}
		selectIndex := func(idx int) {
			n := len(popup.items)
			if n == 0 {
				return
			}
			idx = max(0, min(n-1, idx))
			selected.Set(idx)
			scrollToSelection(idx)
		}
		step := func(delta int) {
			n := len(popup.items)
			if n == 0 {
				return
			}
			next := (selected.GetUntracked() + delta + n) % n
			selected.Set(next)
			scrollToSelection(next)
		}

		// Dismiss cleanly on window deactivation, project/tab/version/dialog/caret changes,
		// or when scrolling moves the original symbol anchor off-screen.
		cx.Effect(func() {
			if cx.Env().Lifecycle() != core.LifecycleActive ||
				w.project.Get() != tree ||
				w.active.Get() != popup.tab ||
				popup.tab.version.Get() != popup.version ||
				popup.tab.caret.Get() != popup.initialCaret ||
				w.openDialog.Get() != "" {
				closePopup(false)
				return
			}
			if vc := popup.tab.viewChanged.Get(); hadInitialAnchor && vc != popup.initialViewChanged {
				live := w.editorAnchorBounds(popup.tab, popup.wordRange)
				if !isAnchorVisibleInWindow(live, cx.Env().Window()) {
					closePopup(false)
				}
			}
		})

		// Keyboard navigation while popup is open. Scope Enter so focusing the header
		// "Open in Find Tool Window" button lets Enter activate that button instead.
		cx.Effect(func() {
			repeat := core.KeyOptions{When: core.KeyAlways, Repeat: true}
			cx.OnKeyWith("up", repeat, func() { step(-1) })
			cx.OnKeyWith("down", repeat, func() { step(1) })
			cx.OnKeyWith("home", repeat, func() { selectIndex(0) })
			cx.OnKeyWith("end", repeat, func() { selectIndex(len(popup.items) - 1) })
			key := core.KeyOptions{When: core.KeyAlways}
			cx.OnKeyWith("escape", key, func() { closePopup(true) })
			if !openBtnFocused.Get() {
				cx.OnKeyWith("enter", key, func() {
					if core.FocusedRef(cx) == openBtnRef {
						openInFindWindow()
						return
					}
					choose(selected.GetUntracked())
				})
			}
		})

		tr := locales.For(cx)
		truncated := popup.totalCount > len(popup.items)
		countText := func() string {
			shownStr := strconv.Itoa(len(popup.items))
			totalStr := strconv.Itoa(popup.totalCount)
			if popup.atDeclaration {
				if truncated {
					return tr.UsagesPopupTruncatedCount(shownStr, totalStr)
				}
				if len(popup.items) == 1 {
					return tr.CodeVisionOneUsage()
				}
				return tr.CodeVisionUsageCount(shownStr)
			}
			if truncated {
				return tr.DeclarationsPopupTruncatedCount(shownStr, totalStr)
			}
			if len(popup.items) == 1 {
				return tr.DeclarationOneCount()
			}
			return tr.DeclarationCount(shownStr)
		}
		overlayLabel := func() string {
			if popup.atDeclaration {
				return tr.UsagesOf(popup.symbol)
			}
			return tr.DeclarationsOf(popup.symbol)
		}
		title := popup.signature
		if title == "" {
			title = popup.symbol
		}

		headerChildren := []core.Node{
			core.Text{
				TestID:   "usages.popup.title",
				Content:  title,
				MaxLines: 1,
				Style:    core.Style{FontWeight: ui.Semibold, FlexShrink: core.NoShrink},
				StyleFunc: func() core.Style {
					return w.textStyle(bodySize).Merge(core.Style{Color: role(cx, "strong")()})
				},
			},
		}
		if popup.container != "" {
			headerChildren = append(headerChildren, core.Text{
				TestID:   "usages.popup.container",
				Content:  popup.container,
				MaxLines: 1,
				Style:    core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
				StyleFunc: func() core.Style {
					return w.textStyle(labelSize).Merge(core.Style{Color: cx.Palette().TextMuted})
				},
			})
		}
		headerChildren = append(headerChildren,
			core.View{Style: fill},
			core.Text{
				TestID:      "usages.popup.count",
				ContentFunc: countText,
				MaxLines:    1,
				Style:       core.Style{FlexShrink: core.NoShrink},
				StyleFunc: func() core.Style {
					return w.textStyle(labelSize).Merge(core.Style{Color: cx.Palette().TextMuted})
				},
			},
		)
		if popup.query != nil {
			openBtn := iconButton(cx, "usages.popup.open-tool-window", tr.SearchEverywhereOpenInFind, icons.OpenInToolWindow, 22, openInFindWindow)
			openBtn.Ref = openBtnRef
			headerChildren = append(headerChildren, core.View{
				OnFocusIn:  func() { openBtnFocused.Set(true) },
				OnFocusOut: func() { openBtnFocused.Set(false) },
				Children:   []core.Node{openBtn},
			})
		}

		// Measure only a bounded sample of filenames so opening a capped list stays O(1).
		fileNameColWidth := core.Points(110)
		bodyFont := w.textStyle(bodySize)
		sampleLimit := min(len(popup.items), usagesPopupMeasureSample)
		for i := 0; i < sampleLimit; i++ {
			mw := core.Points(cx.MeasureText(popup.items[i].fileName, core.Font{Family: bodyFont.FontFamily, Size: bodyFont.FontSize}).Width) + 4
			if mw > fileNameColWidth {
				fileNameColWidth = mw
			}
		}
		fileNameColWidth = min(fileNameColWidth, 220)

		listHeight := min(core.Points(280), core.Points(len(popup.items))*rowHeight+8)

		listView := core.View{
			Role:  core.RoleListbox,
			Label: tr.GoFindUsages(),
			Style: core.Style{FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)},
			Children: []core.Node{
				core.List{
					Ref:           &listRef,
					TestID:        "usages.popup.list",
					Count:         func() int { return len(popup.items) },
					EstimatedSize: rowHeight,
					Key: func(i int) any {
						if i < 0 || i >= len(popup.items) {
							return i
						}
						it := popup.items[i]
						return fmt.Sprintf("%d:%s:%d:%d", i, it.displayPath, it.location.Start.Line, it.location.Start.Column)
					},
					OnScroll: func(e core.ScrollEvent) {
						scrollY = e.Offset.Y
					},
					Style: core.Style{
						Height:     core.Pt(listHeight),
						Padding:    core.Symmetric(4, 0),
						FlexShrink: core.Shrink(1),
						MinHeight:  core.Pt(0),
					},
					Row: func(cx *core.Scope, listRow core.ListRow) core.Node {
						get := func() usagesPopupItem {
							i := listRow.Index()
							if i < 0 || i >= len(popup.items) {
								return usagesPopupItem{}
							}
							return popup.items[i]
						}
						isSelected := core.NewMemo(cx, func() bool { return selected.Get() == listRow.Index() })
						return core.View{
							TestIDFunc: func() string { return fmt.Sprintf("usages.popup.item.%d", listRow.Index()) },
							Role:       core.RoleOption,
							NoFocus:    true,
							LabelFunc: func() string {
								it := get()
								return fmt.Sprintf("%s %d %s", it.fileName, it.lineNumber, it.lineText)
							},
							Selected:     isSelected.Get,
							OnMouseEnter: func(core.MouseEvent) { selected.Set(listRow.Index()) },
							OnPress:      func(core.PressEvent) { choose(listRow.Index()) },
							Style: row.Merge(core.Style{
								Height:       core.Pt(rowHeight),
								Padding:      core.Symmetric(0, 8),
								Margin:       core.Symmetric(0, 4),
								Gap:          8,
								CornerRadius: 4,
								FlexShrink:   core.NoShrink,
							}),
							StyleFunc: func() core.Style {
								if isSelected.Get() {
									return core.Style{Background: cx.Palette().Selection}
								}
								return core.Style{}
							},
							Children: []core.Node{
								w.fileIconView(cx, "", func() string { return get().location.Path }, 15, nil),
								core.Text{
									ContentFunc: func() string { return get().fileName },
									MaxLines:    1,
									Style:       core.Style{MinWidth: core.Pt(fileNameColWidth), MaxWidth: core.Pt(fileNameColWidth), FlexShrink: core.NoShrink},
									StyleFunc: func() core.Style {
										return w.textStyle(bodySize).Merge(core.Style{Color: role(cx, "strong")()})
									},
								},
								core.Text{
									ContentFunc: func() string { return strconv.Itoa(get().lineNumber) },
									MaxLines:    1,
									Style:       core.Style{MinWidth: core.Pt(28), TextAlign: core.TextAlignEnd, FlexShrink: core.NoShrink},
									StyleFunc: func() core.Style {
										return w.textStyle(labelSize).Merge(core.Style{Color: cx.Palette().TextMuted})
									},
								},
								core.Text{
									SpansFunc: func() []core.Span { return usagesPopupLineSpans(cx, get()) },
									MaxLines:  1,
									Style:     core.Style{FontFamily: codeFont, FontSize: bodySize, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
								},
							},
						}
					},
				},
			},
		}

		footerChildren := []core.Node{
			core.Text{
				TestID: "usages.popup.footer",
				ContentFunc: func() string {
					sel := selected.Get()
					if sel < 0 || sel >= len(popup.items) {
						return ""
					}
					return popup.items[sel].displayPath
				},
				MaxLines: 1,
				Style:    core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
				StyleFunc: func() core.Style {
					return w.textStyle(labelSize).Merge(core.Style{Color: cx.Palette().TextMuted})
				},
			},
		}
		if truncated && popup.query != nil {
			footerChildren = append(footerChildren,
				core.View{Style: fill},
				core.Text{
					TestID: "usages.popup.truncated-hint",
					ContentFunc: func() string {
						return tr.UsagesPopupTruncatedHint(strconv.Itoa(popup.totalCount))
					},
					MaxLines: 1,
					Style:    core.Style{FlexShrink: core.NoShrink},
					StyleFunc: func() core.Style {
						return w.textStyle(labelSize).Merge(core.Style{Color: cx.Palette().Accent})
					},
				},
			)
		}

		return core.Overlay{
			TestID:    "usages.popup",
			Role:      core.RoleDialog,
			LabelFunc: overlayLabel,
			AnchorBounds: func() core.Bounds {
				popup.tab.viewChanged.Get()
				win := cx.Env().Window()
				if live := w.editorAnchorBounds(popup.tab, popup.wordRange); isAnchorVisibleInWindow(live, win) {
					return live
				}
				if isAnchorVisibleInWindow(popup.anchor, win) {
					return popup.anchor
				}
				return w.fallbackUsagesPopupAnchor(win)
			},
			Placement:     core.PlaceBottom,
			Align:         core.AlignStart,
			Offset:        4,
			Margin:        8,
			HoldToRoom:    true,
			PointerEvents: core.PointerEventsAuto,
			OnPressOutside: func(core.Point) {
				closePopup(false)
			},
			OnCancel: func() {
				closePopup(true)
			},
			Style: core.Style{
				MinWidth:     core.Pt(440),
				MaxWidth:     core.Pt(720),
				MaxHeight:    core.Pt(380),
				CornerRadius: 8,
				BorderWidth:  1,
				Overflow:     core.Hidden,
			},
			StyleFunc: func() core.Style { return documentationSurface(cx) },
			Children: []core.Node{
				core.View{
					Ref:       &popup.ref,
					TestID:    "usages.popup-focus",
					Focusable: func() bool { return true },
					Style:     core.Style{FlexShrink: core.Shrink(1), MinHeight: core.Pt(0), Overflow: core.Hidden},
					Children: []core.Node{
						core.View{
							TestID: "usages.popup.header",
							Style: row.Merge(core.Style{
								Gap:        8,
								Padding:    core.Symmetric(6, 10),
								Borders:    core.Edges{Bottom: 1},
								FlexShrink: core.NoShrink,
							}),
							StyleFunc: func() core.Style {
								return core.Style{BorderColor: role(cx, "popupBorder")()}
							},
							Children: headerChildren,
						},
						listView,
						core.View{
							Style: row.Merge(core.Style{
								Gap:        8,
								Padding:    core.Symmetric(5, 10),
								Borders:    core.Edges{Top: 1},
								FlexShrink: core.NoShrink,
							}),
							StyleFunc: func() core.Style {
								return core.Style{BorderColor: role(cx, "popupBorder")()}
							},
							Children: footerChildren,
						},
					},
				},
			},
		}
	})
}

func usagesPopupLineSpans(cx *core.Scope, item usagesPopupItem) []core.Span {
	text := item.lineText
	if text == "" {
		return nil
	}
	normal := core.Style{Color: role(cx, "strong")()}
	if item.matchStart < 0 || item.matchEnd <= item.matchStart || item.matchEnd > len(text) {
		return []core.Span{{Content: text, Style: normal}}
	}
	bold := core.Style{Color: role(cx, "strong")(), FontWeight: ui.Bold}
	spans := make([]core.Span, 0, 3)
	if item.matchStart > 0 {
		spans = append(spans, core.Span{Content: text[:item.matchStart], Style: normal})
	}
	spans = append(spans, core.Span{Content: text[item.matchStart:item.matchEnd], Style: bold})
	if item.matchEnd < len(text) {
		spans = append(spans, core.Span{Content: text[item.matchEnd:], Style: normal})
	}
	return spans
}
