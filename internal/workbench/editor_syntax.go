package workbench

import (
	"context"
	"go/ast"
	"go/scanner"
	"go/token"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/filetypes"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

type editorSyntaxSpan struct {
	start, end                        int
	role                              string
	bold, italic, link, strikethrough bool
}

type editorSyntaxRange struct{ start, end int }

var (
	markdownInlineLink  = regexp.MustCompile(`!?\[([^\]]+)\]\(([^)]+)\)`)
	markdownAutolink    = regexp.MustCompile(`<https?://[^\s>]+>`)
	markdownHTMLTag     = regexp.MustCompile(`</?([A-Za-z][A-Za-z0-9:._-]*)(?:[ \t]+([^<>]*?))?[ \t]*/?>`)
	markdownHTMLAttr    = regexp.MustCompile(`([A-Za-z_:][A-Za-z0-9:._-]*)(?:[ \t]*=[ \t]*("[^"]*"|'[^']*'|[^\s"'=<>]+))?`)
	markdownHTMLComment = regexp.MustCompile(`(?s)<!--.*?-->`)
	markdownInlineCode  = regexp.MustCompile("`+[^`]+`+")
	markdownQuote       = regexp.MustCompile(`(?m)^[ \t]{0,3}(?:>[ \t]?)+([^\r\n]*)`)
	markdownRule        = regexp.MustCompile(`(?m)^[ \t]{0,3}(?:-(?:[ \t]*-){2,}|_(?:[ \t]*_){2,}|\*(?:[ \t]*\*){2,})[ \t]*$`)
	markdownURL         = regexp.MustCompile(`https?://[^\s<>()]+`)
)

const (
	// Viewport window constants shared with editor_appearance.go and large-file
	// on-demand chunking thresholds shared with editor_code_vision.go.
	syntaxViewportPageLines = 128
	syntaxViewportOverscan  = 160
	syntaxQuickLexThreshold = 600
	// Files above these thresholds (e.g. 67k-line generated files) lex on demand
	// synchronously in 128-line chunks inside Editor.LineSpans so every scroll
	// jump and thumb-drag frame renders syntax colors on frame 0 with zero
	// Decoration/setMarks churn and zero white flashes.
	syntaxOnDemandMaxLines  = 2500
	syntaxOnDemandMaxBytes  = 256 * 1024
	syntaxChunkLines        = 128
	syntaxMaxCachedChunks   = 64
	syntaxSyncChromaMaxByte = 32 * 1024
)

const (
	goLexStateNormal uint8 = iota
	goLexStateBlockComment
	goLexStateRawString
)

type syntaxLineIndex struct {
	offsets []int
	goEntry []uint8
}

func buildSyntaxLineIndex(source string, trackGoState bool) syntaxLineIndex {
	lineCount := strings.Count(source, "\n") + 1
	offsets := make([]int, 0, lineCount)
	offsets = append(offsets, 0)
	if !trackGoState {
		for i := 0; i < len(source); i++ {
			if source[i] == '\n' {
				offsets = append(offsets, i+1)
			}
		}
		return syntaxLineIndex{offsets: offsets}
	}
	goEntry := make([]uint8, 0, lineCount)
	goEntry = append(goEntry, goLexStateNormal)
	state := goLexStateNormal
	n := len(source)
	for i := 0; i < n; i++ {
		c := source[i]
		switch state {
		case goLexStateNormal:
			switch c {
			case '\n':
				offsets = append(offsets, i+1)
				goEntry = append(goEntry, state)
			case '/':
				if i+1 < n {
					if source[i+1] == '/' {
						i += 2
						for i < n && source[i] != '\n' {
							i++
						}
						if i < n && source[i] == '\n' {
							offsets = append(offsets, i+1)
							goEntry = append(goEntry, state)
						}
					} else if source[i+1] == '*' {
						state = goLexStateBlockComment
						i++
					}
				}
			case '`':
				state = goLexStateRawString
			case '"', '\'':
				quote := c
				i++
				for i < n {
					ch := source[i]
					if ch == '\\' && i+1 < n {
						i += 2
						continue
					}
					if ch == quote {
						break
					}
					if ch == '\n' {
						offsets = append(offsets, i+1)
						goEntry = append(goEntry, state)
						break
					}
					i++
				}
			}
		case goLexStateBlockComment:
			if c == '\n' {
				offsets = append(offsets, i+1)
				goEntry = append(goEntry, state)
			} else if c == '*' && i+1 < n && source[i+1] == '/' {
				state = goLexStateNormal
				i++
			}
		case goLexStateRawString:
			if c == '\n' {
				offsets = append(offsets, i+1)
				goEntry = append(goEntry, state)
			} else if c == '`' {
				state = goLexStateNormal
			}
		}
	}
	return syntaxLineIndex{offsets: offsets, goEntry: goEntry}
}

func (idx syntaxLineIndex) lineCount() int {
	return len(idx.offsets)
}

func (idx syntaxLineIndex) goStateAt(line int) uint8 {
	if line >= 0 && line < len(idx.goEntry) {
		return idx.goEntry[line]
	}
	return goLexStateNormal
}

func (idx syntaxLineIndex) slice(source string, startLine, endLine int) (string, bool) {
	n := len(idx.offsets)
	if n == 0 || startLine < 0 || startLine >= n || endLine <= startLine {
		return "", false
	}
	startByte := idx.offsets[startLine]
	endByte := len(source)
	if endLine < n {
		endByte = idx.offsets[endLine]
		if endByte > startByte && source[endByte-1] == '\n' {
			endByte--
		}
	}
	return source[startByte:endByte], true
}

type onDemandSyntaxCache struct {
	version    uint64
	source     string
	language   string
	lexer      chroma.Lexer
	idx        syntaxLineIndex
	chunks     map[int][][]editorSyntaxSpan
	chunkOrder []int
	inFlight   map[int]bool
}

func (c *onDemandSyntaxCache) getChunkSync(chunk int) ([][]editorSyntaxSpan, bool) {
	if spans, ok := c.chunks[chunk]; ok {
		return spans, true
	}
	nLines := c.idx.lineCount()
	cStart := chunk * syntaxChunkLines
	if cStart < 0 || cStart >= nLines {
		return nil, true
	}
	cEnd := min(nLines, cStart+syntaxChunkLines)
	sliceSrc, ok := c.idx.slice(c.source, cStart, cEnd)
	if !ok {
		return nil, true
	}
	var spans [][]editorSyntaxSpan
	switch {
	case c.language == "go":
		spans = lexGoSyntaxFast(sliceSrc, c.idx.goStateAt(cStart))
	case c.language == "go.mod" || c.language == "go.work":
		spans = lexGoModuleSyntax(context.Background(), sliceSrc)
	case len(sliceSrc) <= syntaxSyncChromaMaxByte:
		spans = lexEditorSyntax(context.Background(), c.lexer, sliceSrc, c.language)
	default:
		// Pathological huge single-line chunk (e.g. minified bundle): defer off-thread.
		return nil, false
	}
	c.putChunk(chunk, spans)
	return spans, true
}

func (c *onDemandSyntaxCache) putChunk(chunk int, spans [][]editorSyntaxSpan) {
	c.chunks[chunk] = spans
	c.chunkOrder = slices.DeleteFunc(c.chunkOrder, func(x int) bool { return x == chunk })
	c.chunkOrder = append(c.chunkOrder, chunk)
	for len(c.chunkOrder) > syntaxMaxCachedChunks {
		evict := c.chunkOrder[0]
		c.chunkOrder = c.chunkOrder[1:]
		delete(c.chunks, evict)
	}
}

// NSGo chooses its built-in syntax colors by light or dark appearance.
// Use Editor.LineSpans (#4097) to apply the editor scheme synchronously per
// mounted row with zero Decoration/setMarks churn while keeping editing,
// diagnostics, selection, decorations and folding layers intact.
func bindEditorSyntax(cx *core.Scope, w *workbench, b *buffer, e *editor.Editor) {
	if e.NoHighlighting || e.Language == "" {
		return
	}
	language := e.Language
	goModule := language == "go.mod" || language == "go.work"
	var lexer chroma.Lexer
	if !goModule {
		lexer = lexers.Get(language)
		if lexer == nil {
			lexer = lexers.Match(language)
		}
	}
	if lexer == nil && !goModule {
		return
	}
	e.NoHighlighting = true
	if lexer != nil {
		lexer = chroma.Coalesce(lexer)
	}
	type syntaxSnapshot struct {
		version   uint64
		lineCount int
		lines     [][]editorSyntaxSpan
		cache     *onDemandSyntaxCache
		cacheRev  uint64
		onDemand  bool
		complete  bool
	}
	type syntaxThemeState struct {
		colors       map[string]core.Color
		plainText    core.Color
		themeIdx     int
		customScheme importedEditorScheme
		hasCustom    bool
	}
	const syntaxFullRelexDebounce = 120 * time.Millisecond
	snapshot := core.NewSignalFunc(cx, syntaxSnapshot{}, nil)

	// Track theme/scheme inputs in one memo so switching appearance or color
	// scheme invalidates only the currently mounted editor rows via LineSpans.
	themeState := core.NewMemoFunc(cx, func() syntaxThemeState {
		colors, dark := cx.Palette().Colors, cx.Dark()
		schemeID := w.editorColorSchemeID.Get()
		customSchemes := w.customEditorColorSchemes.Get()
		customScheme, hasCustom := customSchemes[schemeID]
		return syntaxThemeState{
			colors:       colors,
			plainText:    colors["editorText"],
			themeIdx:     editorSyntaxThemeIndex(colors, dark),
			customScheme: customScheme,
			hasCustom:    hasCustom,
		}
	}, nil)

	var onDemandCtx context.Context
	var onDemandCancel context.CancelFunc
	cx.Cleanup(func() {
		if onDemandCancel != nil {
			onDemandCancel()
			onDemandCancel = nil
		}
	})

	scheduleAsyncChunk := func(cache *onDemandSyntaxCache, chunk int) {
		if cache == nil || cache.inFlight[chunk] {
			return
		}
		if cache.inFlight == nil {
			cache.inFlight = make(map[int]bool, 4)
		}
		cache.inFlight[chunk] = true
		ctx := onDemandCtx
		if ctx == nil {
			ctx = cx.Context()
		}
		nLines := cache.idx.lineCount()
		cStart := chunk * syntaxChunkLines
		cEnd := min(nLines, cStart+syntaxChunkLines)
		sliceSrc, ok := cache.idx.slice(cache.source, cStart, cEnd)
		if !ok {
			delete(cache.inFlight, chunk)
			return
		}
		version := cache.version
		go func() {
			partial := lexEditorSyntax(ctx, cache.lexer, sliceSrc, cache.language)
			if ctx.Err() != nil {
				return
			}
			cx.Post(func() {
				delete(cache.inFlight, chunk)
				if ctx.Err() != nil || b.version.Get() != version {
					return
				}
				cur := snapshot.GetUntracked()
				if !cur.onDemand || cur.cache != cache || cur.version != version {
					return
				}
				cache.putChunk(chunk, partial)
				snapshot.Set(syntaxSnapshot{
					version:   version,
					lineCount: cur.lineCount,
					cache:     cache,
					cacheRev:  cur.cacheRev + 1,
					onDemand:  true,
				})
			})
		}()
	}

	firstRun := true
	cx.Effect(func() {
		source, version := b.text, b.version.Get()
		initialVis := b.ref.VisibleRange()
		ctx := cx.Context()
		isEdit := !firstRun
		firstRun = false
		prevSnap := snapshot.GetUntracked()
		lineCount := strings.Count(source, "\n") + 1
		if (lineCount > syntaxOnDemandMaxLines || len(source) > syntaxOnDemandMaxBytes) && language != "markdown" {
			if onDemandCancel != nil {
				onDemandCancel()
			}
			onDemandCtx, onDemandCancel = context.WithCancel(cx.Context())
			idx := buildSyntaxLineIndex(source, language == "go")
			cache := &onDemandSyntaxCache{
				version:  version,
				source:   source,
				language: language,
				lexer:    lexer,
				idx:      idx,
				chunks:   make(map[int][][]editorSyntaxSpan, 8),
			}
			snapshot.Set(syntaxSnapshot{
				version:   version,
				lineCount: idx.lineCount(),
				cache:     cache,
				onDemand:  true,
			})
			return
		}
		if language == "go" && lineCount > syntaxQuickLexThreshold {
			// Immediately provide frame-0 Go syntax colors for the visible viewport
			// while Phase 2 full AST highlighting completes off-thread.
			qStart := max(0, initialVis.Start.Line-80)
			qEnd := min(lineCount, max(initialVis.End.Line+1, initialVis.Start.Line+60)+120)
			if sliceSrc, ok := lineSlice(source, qStart, qEnd); ok {
				quickIdx := buildSyntaxLineIndex(source, true)
				partial := lexGoSyntaxFast(sliceSrc, quickIdx.goStateAt(qStart))
				quickLines := make([][]editorSyntaxSpan, lineCount)
				if len(prevSnap.lines) == lineCount {
					copy(quickLines, prevSnap.lines)
				}
				for i, spans := range partial {
					if qStart+i < len(quickLines) {
						quickLines[qStart+i] = spans
					}
				}
				snapshot.Set(syntaxSnapshot{version: version, lineCount: lineCount, lines: quickLines, complete: false})
			}
		}
		go func() {
			if lineCount > syntaxQuickLexThreshold && language != "markdown" {
				if language != "go" {
					// Phase 1: Immediately highlight the visible viewport plus a generous
					// overscan buffer so the first frame and live edits color in ~1-2ms.
					qStart := max(0, initialVis.Start.Line-200)
					qEnd := min(lineCount, max(initialVis.End.Line, initialVis.Start.Line+60)+250)
					if sliceSrc, ok := lineSlice(source, qStart, qEnd); ok {
						partial := lexEditorSyntax(ctx, lexer, sliceSrc, language)
						if ctx.Err() == nil && len(partial) > 0 {
							quickLines := make([][]editorSyntaxSpan, lineCount)
							if len(prevSnap.lines) == lineCount {
								copy(quickLines, prevSnap.lines)
							}
							for i, spans := range partial {
								if qStart+i < len(quickLines) {
									quickLines[qStart+i] = spans
								}
							}
							cx.Post(func() {
								cur := snapshot.GetUntracked()
								if ctx.Err() == nil && b.version.Get() == version && !(cur.complete && cur.version == version) {
									snapshot.Set(syntaxSnapshot{version: version, lineCount: lineCount, lines: quickLines, complete: false})
								}
							})
						}
					}
				}
				// Debounce Phase 2 full-file re-lex during rapid typing so each keystroke
				// only pays ~0.03-2ms for the viewport window instead of re-lexing the whole file.
				if isEdit {
					select {
					case <-ctx.Done():
						return
					case <-time.After(syntaxFullRelexDebounce):
					}
				}
			}
			// Phase 2: Complete full-file highlighting in the background so scrolling
			// anywhere in the file has pre-computed syntax spans with zero white flash.
			lines := lexEditorSyntax(ctx, lexer, source, language)
			if ctx.Err() != nil {
				return
			}
			cx.Post(func() {
				if ctx.Err() == nil && b.version.Get() == version {
					snapshot.Set(syntaxSnapshot{version: version, lineCount: len(lines), lines: lines, complete: true})
				}
			})
		}()
	})

	prevLineSpans := e.LineSpans
	e.LineSpans = func(line int, text string) []editor.StyledSpan {
		var out []editor.StyledSpan
		if prevLineSpans != nil {
			out = prevLineSpans(line, text)
		}
		if len(text) == 0 || line < 0 {
			return out
		}
		s := snapshot.Get()
		th := themeState.Get()
		var lineSpans []editorSyntaxSpan
		if s.onDemand {
			if s.cache != nil && line < s.lineCount {
				chunkIdx := line / syntaxChunkLines
				chunk, ok := s.cache.getChunkSync(chunkIdx)
				if !ok {
					scheduleAsyncChunk(s.cache, chunkIdx)
				} else if off := line % syntaxChunkLines; off < len(chunk) {
					lineSpans = chunk[off]
				}
			}
		} else if line < len(s.lines) {
			lineSpans = s.lines[line]
		}
		if len(lineSpans) == 0 {
			return out
		}
		var utf16Bytes []int
		if !isASCIIText(text) {
			utf16Bytes = utf16ToByteOffsets(text)
		}
		if out == nil {
			out = make([]editor.StyledSpan, 0, len(lineSpans))
		}
		for _, span := range lineSpans {
			style := resolveEditorSyntaxStyle(th.colors, language, span, th.themeIdx, th.hasCustom, th.customScheme)
			// Skip spans whose resolved style matches plain editorText with no
			// font/decoration overrides so rowSpans stays minimal.
			if !th.hasCustom && style.Color == th.plainText && style.FontWeight == 0 && style.FontStyle == 0 && style.TextDecoration == 0 && style.Background == 0 {
				continue
			}
			var bStart, bEnd int
			if utf16Bytes == nil {
				bStart = max(0, min(span.start, len(text)))
				bEnd = max(bStart, min(span.end, len(text)))
			} else {
				maxCol := len(utf16Bytes) - 1
				sCol := max(0, min(span.start, maxCol))
				eCol := max(sCol, min(span.end, maxCol))
				bStart = utf16Bytes[sCol]
				bEnd = utf16Bytes[eCol]
			}
			if bEnd <= bStart {
				continue
			}
			out = append(out, editor.StyledSpan{
				Start: bStart,
				End:   bEnd,
				Style: style,
			})
		}
		return out
	}
}

func isASCIIText(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// utf16ToByteOffsets maps each UTF-16 code unit index in s to its starting
// UTF-8 byte offset (on a valid rune boundary), with a trailing entry len(s).
func utf16ToByteOffsets(s string) []int {
	offs := make([]int, 0, len(s)+1)
	for i, r := range s {
		offs = append(offs, i)
		if r >= 0x10000 {
			offs = append(offs, i)
		}
	}
	offs = append(offs, len(s))
	return offs
}

func lineSlice(source string, startLine, endLine int) (string, bool) {
	if endLine <= startLine || len(source) == 0 {
		return "", false
	}
	line := 0
	startByte := 0
	if startLine > 0 {
		found := false
		for i := 0; i < len(source); i++ {
			if source[i] == '\n' {
				line++
				if line == startLine {
					startByte = i + 1
					found = true
					break
				}
			}
		}
		if !found {
			return "", false
		}
	}
	endByte := len(source)
	for i := startByte; i < len(source); i++ {
		if source[i] == '\n' {
			line++
			if line >= endLine {
				endByte = i
				break
			}
		}
	}
	return source[startByte:endByte], true
}

func lexEditorSyntax(ctx context.Context, lexer chroma.Lexer, source, language string) [][]editorSyntaxSpan {
	if language == "go.mod" || language == "go.work" {
		return lexGoModuleSyntax(ctx, source)
	}
	if lexer == nil {
		return nil
	}
	lines := make([][]editorSyntaxSpan, strings.Count(source, "\n")+1)
	if language == "markdown" {
		return lexMarkdownSyntax(ctx, lexer, source, lines)
	}
	appendEditorSyntaxTokens(ctx, lexer, source, language, 0, 0, lines, nil, nil, nil, nil)
	switch normalizeSyntaxLanguage(language) {
	case "go":
		applyGoFormatVerbs(source, lines)
	case "python":
		applyPythonSemanticRoles(source, lines)
	case "java":
		applyJavaSemanticRoles(source, lines)
		applyJavaExtraSemanticRoles(source, lines)
	case "kotlin":
		applyJavaExtraSemanticRoles(source, lines)
	case "typescript", "javascript":
		applyWebStormSemanticRoles(source, lines, language)
	case "rust":
		applyRustSemanticRoles(source, lines)
	case "c", "cpp":
		applyCLionSemanticRoles(source, lines)
	}
	return lines
}

var (
	reJavaSyntaxInterface = regexp.MustCompile(`\binterface\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reJavaSyntaxAbstract  = regexp.MustCompile(`\babstract\s+class\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reJavaSyntaxEnum      = regexp.MustCompile(`\benum\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reJavaSyntaxTypeParam = regexp.MustCompile(`<\s*([A-Z][A-Za-z0-9_]*(?:\s+extends\s+[^,>]+)?(?:\s*,\s*[A-Z][A-Za-z0-9_]*(?:\s+extends\s+[^,>]+)?)*)\s*>`)
	reJavaIdentToken = regexp.MustCompile(`\b[A-Za-z_][A-Za-z0-9_]*\b`)
)

// applyJavaSemanticRoles upgrades or inserts spans for declared Java interface,
// abstract class, enum, and generic type-parameter symbols using their dedicated color roles.
func applyJavaSemanticRoles(source string, lines [][]editorSyntaxSpan) {
	interfaces := make(map[string]bool)
	abstracts := make(map[string]bool)
	enums := make(map[string]bool)
	typeParams := make(map[string]bool)

	for _, m := range reJavaSyntaxInterface.FindAllStringSubmatch(source, -1) {
		interfaces[m[1]] = true
	}
	for _, m := range reJavaSyntaxAbstract.FindAllStringSubmatch(source, -1) {
		abstracts[m[1]] = true
	}
	for _, m := range reJavaSyntaxEnum.FindAllStringSubmatch(source, -1) {
		enums[m[1]] = true
	}
	for _, line := range strings.Split(source, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.Contains(trimmed, "class ") || strings.Contains(trimmed, "interface ") || strings.Contains(trimmed, "enum ") || strings.Contains(trimmed, "record ") {
			for _, m := range reJavaSyntaxTypeParam.FindAllStringSubmatch(trimmed, -1) {
				for _, part := range strings.Split(m[1], ",") {
					fields := strings.Fields(strings.TrimSpace(part))
					if len(fields) > 0 && len(fields[0]) <= 12 {
						typeParams[fields[0]] = true
					}
				}
			}
		}
	}
	if len(interfaces) == 0 && len(abstracts) == 0 && len(enums) == 0 && len(typeParams) == 0 {
		return
	}

	classify := func(word string) string {
		switch {
		case interfaces[word]:
			return "syntaxInterface"
		case abstracts[word]:
			return "syntaxAbstractClass"
		case enums[word]:
			return "syntaxEnum"
		case typeParams[word]:
			return "syntaxTypeParameter"
		default:
			return ""
		}
	}

	sourceLines := strings.Split(source, "\n")
	for lineIdx := range lines {
		if lineIdx >= len(sourceLines) {
			break
		}
		text := sourceLines[lineIdx]
		spans := lines[lineIdx]
		for _, loc := range reJavaIdentToken.FindAllStringIndex(text, -1) {
			word := text[loc[0]:loc[1]]
			role := classify(word)
			if role == "" {
				continue
			}
			startCol := workspace.UTF16Len(text[:loc[0]])
			endCol := startCol + workspace.UTF16Len(word)
			matched := false
			skip := false
			for i := range spans {
				sp := &spans[i]
				if sp.end <= startCol || sp.start >= endCol {
					continue
				}
				if sp.role == "syntaxComment" || sp.role == "syntaxDocComment" || sp.role == "syntaxString" || sp.role == "syntaxKeyword" {
					skip = true
					break
				}
				if sp.start == startCol && sp.end == endCol {
					sp.role = role
					matched = true
					break
				}
			}
			if !skip && !matched {
				spans = append(spans, editorSyntaxSpan{start: startCol, end: endCol, role: role})
			}
		}
		lines[lineIdx] = spans
	}
}

type markdownFenceBlock struct {
	start, openEnd, bodyStart, bodyEnd, closeStart, closeEnd, end int
	info                                                          string
	hasClose                                                      bool
}

func lexMarkdownSyntax(ctx context.Context, markdownLexer chroma.Lexer, source string, lines [][]editorSyntaxSpan) [][]editorSyntaxSpan {
	links, urls := markdownSyntaxRanges(source)
	quotes := markdownQuoteRanges(source)
	frontmatter := markdownFrontmatterRange(source)
	blocks := markdownFenceBlocks(source)
	position := 0
	for _, block := range blocks {
		if ctx.Err() != nil {
			return nil
		}
		if position < block.start {
			appendEditorSyntaxTokens(ctx, markdownLexer, source[position:block.start], "markdown", position,
				strings.Count(source[:position], "\n"),
				lines, links, urls, quotes, frontmatter)
		}
		appendEditorSyntaxLine(lines, source, block.start, block.openEnd, "syntaxKeyword")
		if block.bodyStart < block.bodyEnd {
			language, lexer, ok := markdownFenceLanguage(block.info)
			if ok {
				bodyLines := lexEditorSyntax(ctx, lexer, source[block.bodyStart:block.bodyEnd], language)
				lineOffset := strings.Count(source[:block.bodyStart], "\n")
				for index, spans := range bodyLines {
					line := lineOffset + index
					if line < len(lines) {
						lines[line] = append(lines[line], spans...)
					}
				}
			}
		}
		if block.hasClose {
			appendEditorSyntaxLine(lines, source, block.closeStart, block.closeEnd, "syntaxKeyword")
		}
		position = block.end
	}
	if position < len(source) {
		appendEditorSyntaxTokens(ctx, markdownLexer, source[position:], "markdown", position,
			strings.Count(source[:position], "\n"),
			lines, links, urls, quotes, frontmatter)
	}
	for _, match := range markdownRule.FindAllStringIndex(source, -1) {
		if !overlapsMarkdownFence(match[0], match[1], blocks) {
			appendEditorSyntaxRange(lines, source, match[0], match[1], "syntaxKeyword")
		}
	}
	appendMarkdownHTMLSpans(lines, source, blocks)
	return lines
}

func markdownFenceBlocks(source string) []markdownFenceBlock {
	var blocks []markdownFenceBlock
	for lineStart := 0; lineStart < len(source); {
		lineContentEnd, lineEnd := markdownLineBounds(source, lineStart)
		character, length, info, opens := markdownFenceOpen(source[lineStart:lineContentEnd])
		if !opens {
			lineStart = lineEnd
			continue
		}
		block := markdownFenceBlock{
			start: lineStart, openEnd: lineContentEnd, bodyStart: lineEnd, bodyEnd: len(source), end: len(source), info: info,
		}
		for closeStart := lineEnd; closeStart < len(source); {
			closeContentEnd, closeLineEnd := markdownLineBounds(source, closeStart)
			if markdownFenceClose(source[closeStart:closeContentEnd], character, length) {
				block.bodyEnd, block.closeStart, block.closeEnd, block.end, block.hasClose = closeStart, closeStart, closeContentEnd, closeLineEnd, true
				break
			}
			if closeLineEnd == closeStart {
				break
			}
			closeStart = closeLineEnd
		}
		blocks = append(blocks, block)
		lineStart = block.end
	}
	return blocks
}

func markdownLineBounds(source string, start int) (contentEnd, end int) {
	end = strings.IndexByte(source[start:], '\n')
	if end < 0 {
		end = len(source)
	} else {
		end += start
	}
	contentEnd = end
	if contentEnd > start && source[contentEnd-1] == '\r' {
		contentEnd--
	}
	if end < len(source) {
		end++
	}
	return contentEnd, end
}

func markdownFenceOpen(line string) (character byte, length int, info string, ok bool) {
	indent := len(line) - len(strings.TrimLeft(line, " "))
	if indent > 3 || indent == len(line) {
		return 0, 0, "", false
	}
	line = line[indent:]
	character = line[0]
	if character != '`' && character != '~' {
		return 0, 0, "", false
	}
	for length < len(line) && line[length] == character {
		length++
	}
	if length < 3 || character == '`' && strings.ContainsRune(line[length:], '`') {
		return 0, 0, "", false
	}
	return character, length, strings.TrimSpace(line[length:]), true
}

func markdownFenceClose(line string, character byte, minimumLength int) bool {
	indent := len(line) - len(strings.TrimLeft(line, " "))
	if indent > 3 {
		return false
	}
	line = line[indent:]
	length := 0
	for length < len(line) && line[length] == character {
		length++
	}
	return length >= minimumLength && strings.TrimSpace(line[length:]) == ""
}

func markdownFenceLanguage(info string) (string, chroma.Lexer, bool) {
	fields := strings.Fields(info)
	if len(fields) == 0 {
		return "", nil, false
	}
	name := strings.ToLower(fields[0])
	switch name {
	case "text", "txt", "plaintext", "go.sum":
		return "", nil, false
	case "mod", "gomod", "go.mod":
		return "go.mod", nil, true
	case "work", "gowork", "go.work":
		return "go.work", nil, true
	}
	if language := filetypes.ByID(name); language.ID != "" {
		id := editorLanguage(name)
		if lexer := lexers.Get(id); lexer != nil {
			return id, chroma.Coalesce(lexer), true
		}
	}
	if language := (filetypes.Settings{}).Detect("fence."+name, ""); language != "" && language != filetypes.PlainText {
		id := editorLanguage(language)
		if lexer := lexers.Get(id); lexer != nil {
			return id, chroma.Coalesce(lexer), true
		}
	}
	if lexer := lexers.Get(name); lexer != nil {
		return name, chroma.Coalesce(lexer), true
	}
	return "", nil, false
}

func appendEditorSyntaxLine(lines [][]editorSyntaxSpan, source string, start, end int, role string) {
	appendEditorSyntaxRange(lines, source, start, end, role)
}

func appendEditorSyntaxRange(lines [][]editorSyntaxSpan, source string, start, end int, role string) {
	if end <= start {
		return
	}
	line := strings.Count(source[:start], "\n")
	lineStart := strings.LastIndex(source[:start], "\n") + 1
	column := workspace.UTF16Len(source[lineStart:start])
	value := source[start:end]
	for {
		part, rest, newline := strings.Cut(value, "\n")
		after := column + workspace.UTF16Len(part)
		if line < len(lines) && after > column {
			lines[line] = append(lines[line], editorSyntaxSpan{start: column, end: after, role: role})
		}
		if !newline {
			return
		}
		line++
		column, value = 0, rest
	}
}

func appendMarkdownHTMLSpans(lines [][]editorSyntaxSpan, source string, fences []markdownFenceBlock) {
	comments := syntaxRanges(markdownHTMLComment.FindAllStringIndex(source, -1))
	inlineCode := syntaxRanges(markdownInlineCode.FindAllStringIndex(source, -1))
	commentIndex := 0
	for _, match := range markdownHTMLTag.FindAllStringSubmatchIndex(source, -1) {
		start, end := match[0], match[1]
		for commentIndex < len(comments) && comments[commentIndex].end <= start {
			commentIndex++
		}
		inComment := commentIndex < len(comments) && start < comments[commentIndex].end && end > comments[commentIndex].start
		if overlapsMarkdownFence(start, end, fences) || inComment || overlapsEditorSyntaxRange(start, end, inlineCode) ||
			strings.HasPrefix(strings.ToLower(source[start:end]), "<http") {
			continue
		}
		appendEditorSyntaxRange(lines, source, start, end, "syntaxTag")
		if len(match) < 6 || match[4] < 0 || match[5] < 0 {
			continue
		}
		attributeStart, attributeEnd := match[4], match[5]
		for _, attribute := range markdownHTMLAttr.FindAllStringSubmatchIndex(source[attributeStart:attributeEnd], -1) {
			if len(attribute) >= 4 {
				appendEditorSyntaxRange(lines, source, attributeStart+attribute[2], attributeStart+attribute[3], "syntaxAttribute")
			}
			if len(attribute) >= 6 && attribute[4] >= 0 && attribute[5] >= 0 {
				appendEditorSyntaxRange(lines, source, attributeStart+attribute[4], attributeStart+attribute[5], "syntaxString")
			}
		}
	}
}

func syntaxRanges(matches [][]int) []editorSyntaxRange {
	ranges := make([]editorSyntaxRange, len(matches))
	for index, match := range matches {
		ranges[index] = editorSyntaxRange{start: match[0], end: match[1]}
	}
	return ranges
}

func overlapsMarkdownFence(start, end int, fences []markdownFenceBlock) bool {
	for _, fence := range fences {
		if start < fence.end && end > fence.start {
			return true
		}
	}
	return false
}

func appendEditorSyntaxTokens(ctx context.Context, lexer chroma.Lexer, source, language string, sourceOffset, lineOffset int,
	lines [][]editorSyntaxSpan, markdownLinks, markdownURLs, markdownQuotes []editorSyntaxRange,
	markdownFrontmatter *editorSyntaxRange,
) {
	next, err := lexer.Tokenise(&chroma.TokeniseOptions{State: "root"}, source)
	if err != nil {
		return
	}
	var goInfo *goSemanticInfo
	if language == "go" {
		goInfo = collectGoSemanticInfo(source)
	}
	offset, line, column := 0, 0, 0
	for tok := next(); tok != chroma.EOF && offset < len(source); tok = next() {
		if ctx.Err() != nil {
			return
		}
		end := min(offset+len(tok.Value), len(source))
		value := source[offset:end]
		if !strings.HasPrefix(tok.Value, value) {
			return
		}
		goRole := ""
		goDecl := false
		goDoc := false
		if goInfo != nil {
			goDecl = goInfo.declarations[offset]
			goDoc = goInfo.docComments[offset]
			if !tok.Type.InCategory(chroma.Comment) && tok.Type.SubCategory() != chroma.LiteralString &&
				!tok.Type.InCategory(chroma.Keyword) && tok.Type != chroma.Punctuation && tok.Type != chroma.Operator {
				goRole = goInfo.roleAt(offset)
			} else if tok.Type == chroma.KeywordType {
				goRole = "syntaxBuiltinType"
			}
		}
		consumed := 0
		for {
			part, rest, newline := strings.Cut(value, "\n")
			after := column + workspace.UTF16Len(part)
			if after > column {
				lineIndex := lineOffset + line
				if lineIndex < len(lines) {
					partStart := sourceOffset + offset + consumed
					for _, segment := range editorSyntaxSegments(language, tok.Type, goDecl, part, partStart,
						markdownLinks, markdownURLs, markdownQuotes, markdownFrontmatter) {
						span := segment.style
						if goRole != "" {
							span.role = goRole
						}
						if (span.role == "" && !span.bold && !span.italic && !span.link && !span.strikethrough) || segment.end <= segment.start {
							continue
						}
						span.start = column + workspace.UTF16Len(part[:segment.start])
						span.end = column + workspace.UTF16Len(part[:segment.end])
						if goDoc && tok.Type.InCategory(chroma.Comment) {
							span.role = "syntaxDocComment"
						}
						lines[lineIndex] = append(lines[lineIndex], span)
					}
				}
			}
			column = after
			if !newline {
				break
			}
			consumed += len(part) + 1
			line++
			column, value = 0, rest
		}
		offset = end
	}
}

type editorSyntaxSegment struct {
	start, end int
	style      editorSyntaxSpan
}

func editorSyntaxSegments(language string, kind chroma.TokenType, declaration bool, text string, sourceStart int,
	markdownLinks, markdownURLs, markdownQuotes []editorSyntaxRange, markdownFrontmatter *editorSyntaxRange,
) []editorSyntaxSegment {
	boundaries := []int{0, len(text)}
	if language != "markdown" {
		style := syntaxStyleForToken(language, kind, text, declaration, sourceStart, sourceStart+len(text), nil, nil, nil, nil)
		return []editorSyntaxSegment{{start: 0, end: len(text), style: style}}
	}
	addBoundaries := func(ranges []editorSyntaxRange) {
		for _, span := range ranges {
			for _, edge := range [...]int{span.start, span.end} {
				if edge > sourceStart && edge < sourceStart+len(text) {
					boundaries = append(boundaries, edge-sourceStart)
				}
			}
		}
	}
	addBoundaries(markdownLinks)
	addBoundaries(markdownURLs)
	addBoundaries(markdownQuotes)
	if markdownFrontmatter != nil {
		addBoundaries([]editorSyntaxRange{*markdownFrontmatter})
	}
	slices.Sort(boundaries)
	boundaries = slices.Compact(boundaries)
	segments := make([]editorSyntaxSegment, 0, len(boundaries)-1)
	for index := 0; index+1 < len(boundaries); index++ {
		start, end := boundaries[index], boundaries[index+1]
		style := syntaxStyleForToken(language, kind, text[start:end], false, sourceStart+start, sourceStart+end,
			markdownLinks, markdownURLs, markdownQuotes, markdownFrontmatter)
		segments = append(segments, editorSyntaxSegment{start: start, end: end, style: style})
	}
	return segments
}

func syntaxStyleForToken(language string, kind chroma.TokenType, value string, declaration bool, start, end int,
	markdownLinks, markdownURLs, markdownQuotes []editorSyntaxRange, markdownFrontmatter *editorSyntaxRange,
) editorSyntaxSpan {
	style := editorSyntaxSpan{role: syntaxRole(kind, language == "go", declaration)}
	switch language {
	case "python", "python3", "py":
		switch kind {
		case chroma.LiteralStringInterpol:
			style.role = "syntaxEscape"
		case chroma.NameFunctionMagic, chroma.NameVariableMagic:
			style.role = "syntaxMagic"
		case chroma.LiteralStringAffix:
			lower := strings.ToLower(value)
			switch {
			case strings.ContainsRune(lower, 'f'):
				style.role = "syntaxPythonFString"
			case strings.ContainsRune(lower, 'b'):
				style.role = "syntaxPythonBytes"
			default:
				style.role = "syntaxString"
			}
		}
	case "java":
		if kind == chroma.KeywordType || (kind == chroma.NameBuiltinPseudo && value == "this") {
			style.role = "syntaxKeyword"
		}
	case "javascript", "js", "jsx", "typescript", "ts", "tsx", "javascriptreact", "typescriptreact":
		if kind == chroma.NameBuiltinPseudo && (value == "this" || value == "super") {
			style.role = "syntaxKeyword"
		}
	case "rust", "rs":
		switch kind {
		case chroma.KeywordType:
			style.role = "syntaxBuiltinType"
		case chroma.CommentPreproc:
			style.role = "syntaxDecorator"
		case chroma.NameBuiltinPseudo:
			if value == "self" || value == "Self" {
				style.role = "syntaxKeyword"
			}
		}
	case "c", "cpp", "c++":
		switch kind {
		case chroma.CommentPreproc:
			style.role = "syntaxPreprocessor"
		case chroma.CommentPreprocFile:
			style.role = "syntaxString"
		case chroma.NameBuiltinPseudo:
			if value == "this" {
				style.role = "syntaxKeyword"
			}
		}
	case "sh", "bash", "zsh", "fish", "shell", "shellscript":
		if kind == chroma.NameBuiltin {
			style.role = "syntaxShellCommand"
		}
	case "yaml":
		if kind == chroma.NameTag || kind == chroma.NameAttribute {
			style.role = "syntaxKeyword"
		} else if kind == chroma.Literal || kind == chroma.KeywordConstant || kind.SubCategory() == chroma.LiteralNumber {
			style.role = ""
		}
	case "json", "jsonc":
		if kind == chroma.NameTag {
			style.role = "syntaxProperty"
		}
	case "toml":
		if kind == chroma.NameOther || kind == chroma.NameAttribute || kind == chroma.NameTag {
			style.role = "syntaxKeyword"
		} else if kind == chroma.LiteralDate {
			style.role = "syntaxBuiltin"
		}
	case "ini", "properties":
		if kind == chroma.NameAttribute || kind == chroma.NameOther {
			style.role = "syntaxProperty"
		}
	case "html", "xml":
		if kind == chroma.Punctuation && (strings.TrimSpace(value) == "<" || strings.TrimSpace(value) == ">") {
			style.role = "syntaxTag"
		}
	case "markdown":
		switch kind {
		case chroma.GenericHeading, chroma.GenericSubheading:
			style.role, style.bold = "syntaxMarkupHeading", true
		case chroma.GenericStrong:
			style.role, style.bold = "", true
		case chroma.GenericEmph:
			style.role, style.italic = "", true
		case chroma.GenericDeleted:
			style.role, style.strikethrough = "", true
		case chroma.LiteralStringBacktick:
			style.role = "syntaxMarkupCode"
		}
		if kind == chroma.Punctuation && (strings.TrimSpace(value) == "<" || strings.TrimSpace(value) == ">") {
			style.role = "syntaxTag"
		}
		if overlapsEditorSyntaxRange(start, end, markdownLinks) {
			style.role, style.link = "syntaxLink", true
		}
		if overlapsEditorSyntaxRange(start, end, markdownURLs) {
			style.role, style.italic, style.link = "syntaxFunction", true, true
		}
		if kind == chroma.GenericEmph && overlapsEditorSyntaxRange(start, end, markdownQuotes) {
			style.role, style.italic = "syntaxString", false
		}
		if markdownFrontmatter != nil && start >= markdownFrontmatter.start && end <= markdownFrontmatter.end {
			if kind == chroma.NameTag || kind == chroma.NameAttribute {
				style.role = "syntaxKeyword"
			} else if kind == chroma.Literal {
				style.role = "syntaxString"
			}
		}
	}
	return style
}

func markdownQuoteRanges(source string) []editorSyntaxRange {
	var ranges []editorSyntaxRange
	for _, match := range markdownQuote.FindAllStringSubmatchIndex(source, -1) {
		if len(match) >= 4 && match[2] >= 0 && match[3] >= 0 {
			ranges = append(ranges, editorSyntaxRange{start: match[2], end: match[3]})
		}
	}
	return ranges
}

func markdownSyntaxRanges(source string) (links, urls []editorSyntaxRange) {
	for _, match := range markdownInlineLink.FindAllStringSubmatchIndex(source, -1) {
		if len(match) >= 6 {
			links = append(links, editorSyntaxRange{start: match[0], end: match[1]})
			urls = append(urls, editorSyntaxRange{start: match[4], end: match[5]})
		}
	}
	for _, match := range markdownAutolink.FindAllStringIndex(source, -1) {
		links = append(links, editorSyntaxRange{start: match[0], end: match[1]})
	}
	for _, match := range markdownURL.FindAllStringIndex(source, -1) {
		urls = append(urls, editorSyntaxRange{start: match[0], end: match[1]})
	}
	return links, urls
}

func markdownFrontmatterRange(source string) *editorSyntaxRange {
	if !strings.HasPrefix(source, "---\n") && !strings.HasPrefix(source, "---\r\n") {
		return nil
	}
	contentStart := strings.IndexByte(source, '\n') + 1
	start := strings.Index(source[contentStart:], "\n---")
	if start < 0 {
		return nil
	}
	return &editorSyntaxRange{start: contentStart, end: contentStart + start}
}

func overlapsEditorSyntaxRange(start, end int, ranges []editorSyntaxRange) bool {
	for _, span := range ranges {
		if start < span.end && end > span.start {
			return true
		}
	}
	return false
}

var goModuleDirective = map[string]bool{
	"module": true, "go": true, "toolchain": true, "godebug": true, "require": true,
	"replace": true, "exclude": true, "retract": true, "tool": true, "ignore": true, "use": true,
}

var goModuleVersion = regexp.MustCompile(`^\[?v?[0-9]+(\.[0-9]+)*([+-][A-Za-z0-9_.-]+)*\]?$`)

func lexGoModuleSyntax(ctx context.Context, source string) [][]editorSyntaxSpan {
	lines := make([][]editorSyntaxSpan, strings.Count(source, "\n")+1)
	block, currentDirective := false, ""
	for lineNumber, raw := range strings.Split(source, "\n") {
		if ctx.Err() != nil {
			return nil
		}
		lineText := strings.TrimSuffix(raw, "\r")
		if !block {
			currentDirective = ""
		}
		expectVersion := false
		appendSpan := func(start, end int, role string) {
			if end <= start || role == "" {
				return
			}
			lines[lineNumber] = append(lines[lineNumber], editorSyntaxSpan{
				start: workspace.UTF16Len(lineText[:start]), end: workspace.UTF16Len(lineText[:end]), role: role,
			})
		}
		for offset := 0; offset < len(lineText); {
			if lineText[offset] == ' ' || lineText[offset] == '\t' {
				offset++
				continue
			}
			if strings.HasPrefix(lineText[offset:], "//") {
				appendSpan(offset, len(lineText), "syntaxComment")
				break
			}
			if strings.HasPrefix(lineText[offset:], "=>") {
				appendSpan(offset, offset+2, "syntaxPunctuation")
				expectVersion = false
				offset += 2
				continue
			}
			if lineText[offset] == '(' {
				appendSpan(offset, offset+1, "syntaxPunctuation")
				block = true
				offset++
				continue
			}
			if lineText[offset] == ')' {
				appendSpan(offset, offset+1, "syntaxPunctuation")
				block, currentDirective = false, ""
				offset++
				continue
			}
			start := offset
			if lineText[offset] == '"' || lineText[offset] == '`' {
				quote := lineText[offset]
				offset++
				for offset < len(lineText) {
					if quote == '"' && lineText[offset] == '\\' && offset+1 < len(lineText) {
						offset += 2
						continue
					}
					offset++
					if lineText[offset-1] == quote {
						break
					}
				}
				appendSpan(start, offset, "syntaxString")
				continue
			}
			for offset < len(lineText) && lineText[offset] != ' ' && lineText[offset] != '\t' && lineText[offset] != '(' && lineText[offset] != ')' {
				offset++
			}
			word := lineText[start:offset]
			switch {
			case !expectVersion && goModuleDirective[word]:
				currentDirective = word
				appendSpan(start, offset, "syntaxKeyword")
			case goModuleVersion.MatchString(word):
				expectVersion = false
				appendSpan(start, offset, "syntaxNumber")
			case currentDirective != "":
				expectVersion = true
				appendSpan(start, offset, "syntaxString")
			}
		}
	}
	return lines
}

func goDocCommentOffsets(files *token.FileSet, file *ast.File) map[int]bool {
	groups := make(map[*ast.CommentGroup]struct{})
	add := func(group *ast.CommentGroup) {
		if group != nil {
			groups[group] = struct{}{}
		}
	}
	ast.Inspect(file, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.File:
			add(node.Doc)
		case *ast.FuncDecl:
			add(node.Doc)
		case *ast.GenDecl:
			add(node.Doc)
		case *ast.ImportSpec:
			add(node.Doc)
		case *ast.TypeSpec:
			add(node.Doc)
		case *ast.ValueSpec:
			add(node.Doc)
		case *ast.Field:
			add(node.Doc)
		}
		return true
	})
	offsets := make(map[int]bool)
	for group := range groups {
		for _, comment := range group.List {
			offsets[files.PositionFor(comment.Pos(), false).Offset] = true
		}
	}
	return offsets
}

func syntaxRole(kind chroma.TokenType, goSource, declaration bool) string {
	if declaration {
		return "syntaxFunction"
	}
	switch {
	case kind.InCategory(chroma.Comment):
		return "syntaxComment"
	case kind == chroma.NameBuiltinPseudo:
		return "syntaxSelf"
	case kind == chroma.KeywordType || kind == chroma.NameBuiltin:
		return "syntaxBuiltin"
	case kind == chroma.KeywordConstant:
		return "syntaxKeyword"
	case kind.InCategory(chroma.Keyword) || kind == chroma.OperatorWord:
		return "syntaxKeyword"
	case kind == chroma.LiteralStringEscape:
		return "syntaxEscape"
	case kind == chroma.LiteralStringRegex:
		return "syntaxRegexp"
	case kind == chroma.LiteralStringDoc:
		return "syntaxDocstring"
	case kind.SubCategory() == chroma.LiteralString:
		return "syntaxString"
	case kind.SubCategory() == chroma.LiteralNumber:
		return "syntaxNumber"
	case kind == chroma.NameClass:
		return "syntaxType"
	case kind == chroma.NameNamespace || kind == chroma.NameException:
		return "syntaxType"
	case kind == chroma.NameConstant || kind == chroma.NameLabel:
		return "syntaxConstant"
	case kind == chroma.NameEntity:
		return "syntaxString"
	case kind == chroma.NameDecorator:
		return "syntaxDecorator"
	case kind == chroma.NameTag:
		return "syntaxTag"
	case kind == chroma.NameAttribute:
		return "syntaxAttribute"
	case kind == chroma.NameFunction && goSource:
		return "syntaxFunctionCall"
	case kind == chroma.NameFunction || kind == chroma.NameFunctionMagic:
		return "syntaxFunction"
	case kind == chroma.NameProperty || kind == chroma.NameVariableClass:
		return "syntaxProperty"
	case kind == chroma.NameVariable || kind == chroma.NameVariableGlobal || kind == chroma.NameVariableInstance:
		return "syntaxVariable"
	case kind == chroma.NameVariableMagic:
		return "syntaxSelf"
	case kind == chroma.Punctuation || kind == chroma.Operator:
		return "syntaxPunctuation"
	case kind == chroma.GenericInserted:
		return "vcsAdded"
	case kind == chroma.GenericDeleted:
		return "vcsDeleted"
	default:
		return ""
	}
}

type goFastTok struct {
	tok       token.Token
	lit       string
	line      int
	colStart  int
	colEnd    int
	byteStart int
	byteEnd   int
	hasNL     bool
}

// lexGoSyntaxFast tokenizes a Go source chunk in ~15-30µs using go/scanner and
// applies GoLand token & lightweight semantic roles without requiring a full
// parseable file (so arbitrary mid-function slices stay fully colored).
func lexGoSyntaxFast(source string, entryState uint8) [][]editorSyntaxSpan {
	lineCount := strings.Count(source, "\n") + 1
	lines := make([][]editorSyntaxSpan, lineCount)
	if len(source) == 0 {
		return lines
	}

	// Track line & UTF-16 column monotonically as byte offset advances.
	curOff, curLine, curCol := 0, 0, 0
	advanceTo := func(target int) {
		if target <= curOff {
			return
		}
		seg := source[curOff:target]
		for i := 0; i < len(seg); {
			b := seg[i]
			if b == '\n' {
				curLine++
				curCol = 0
				i++
				continue
			}
			if b < 0x80 {
				curCol++
				i++
				continue
			}
			nl := strings.IndexByte(seg[i:], '\n')
			if nl < 0 {
				curCol += workspace.UTF16Len(seg[i:])
				break
			}
			curCol += workspace.UTF16Len(seg[i : i+nl])
			curLine++
			curCol = 0
			i += nl + 1
		}
		curOff = target
	}

	appendMultiline := func(startByte, endByte int, role string) {
		if endByte <= startByte || role == "" {
			return
		}
		advanceTo(startByte)
		val := source[startByte:endByte]
		line, col := curLine, curCol
		for {
			part, rest, nl := strings.Cut(val, "\n")
			if len(part) > 0 && line < len(lines) {
				after := col + workspace.UTF16Len(part)
				if after > col {
					lines[line] = append(lines[line], editorSyntaxSpan{start: col, end: after, role: role})
				}
			}
			if !nl {
				break
			}
			line++
			col = 0
			val = rest
		}
		advanceTo(endByte)
	}

	scanStart := 0
	switch entryState {
	case goLexStateBlockComment:
		if idx := strings.Index(source, "*/"); idx >= 0 {
			scanStart = idx + 2
		} else {
			scanStart = len(source)
		}
		appendMultiline(0, scanStart, "syntaxComment")
	case goLexStateRawString:
		if idx := strings.IndexByte(source, '`'); idx >= 0 {
			scanStart = idx + 1
		} else {
			scanStart = len(source)
		}
		appendMultiline(0, scanStart, "syntaxString")
	}
	if scanStart >= len(source) {
		return lines
	}

	sub := source[scanStart:]
	fset := token.NewFileSet()
	file := fset.AddFile("", 1, len(sub))
	var sc scanner.Scanner
	sc.Init(file, []byte(sub), nil, scanner.ScanComments)

	// Collect all tokens (excluding auto-inserted semicolons).
	toks := make([]goFastTok, 0, len(sub)/8+16)
	for {
		pos, tok, lit := sc.Scan()
		if tok == token.EOF {
			break
		}
		if tok == token.SEMICOLON && lit == "\n" {
			continue
		}
		bStart := scanStart + int(pos) - 1
		if bStart < curOff || bStart >= len(source) {
			continue
		}
		litLen := len(lit)
		if litLen == 0 {
			litLen = len(tok.String())
		}
		bEnd := min(bStart+litLen, len(source))
		advanceTo(bStart)
		sLine, sCol := curLine, curCol
		hasNL := strings.IndexByte(source[bStart:bEnd], '\n') >= 0
		advanceTo(bEnd)
		toks = append(toks, goFastTok{
			tok:       tok,
			lit:       lit,
			line:      sLine,
			colStart:  sCol,
			colEnd:    curCol,
			byteStart: bStart,
			byteEnd:   bEnd,
			hasNL:     hasNL,
		})
	}

	// Build non-comment index mapping for fast prev/next semantic lookaround.
	nonComments := make([]int, 0, len(toks))
	ncIndex := make([]int, len(toks))
	for i := range toks {
		if toks[i].tok == token.COMMENT {
			ncIndex[i] = -1
		} else {
			ncIndex[i] = len(nonComments)
			nonComments = append(nonComments, i)
		}
	}

	// Pre-scan doc comments: contiguous comment lines immediately preceding a
	// top-level func/type/const/var declaration get syntaxDocComment.
	docComment := make([]bool, len(toks))
	for i := 0; i < len(toks); i++ {
		if toks[i].tok != token.COMMENT {
			continue
		}
		// Find the end of this contiguous comment group.
		j := i
		lastEndLine := toks[i].line
		if toks[i].hasNL {
			lastEndLine += strings.Count(source[toks[i].byteStart:toks[i].byteEnd], "\n")
		}
		for j+1 < len(toks) && toks[j+1].tok == token.COMMENT && toks[j+1].line <= lastEndLine+1 {
			j++
			lastEndLine = toks[j].line
			if toks[j].hasNL {
				lastEndLine += strings.Count(source[toks[j].byteStart:toks[j].byteEnd], "\n")
			}
		}
		if j+1 < len(toks) && toks[j+1].line == lastEndLine+1 && toks[j+1].colStart == 0 {
			switch toks[j+1].tok {
			case token.FUNC, token.TYPE, token.CONST, token.VAR, token.PACKAGE:
				for k := i; k <= j; k++ {
					docComment[k] = true
				}
			}
		}
		i = j
	}

	// Track func receiver/parameter signature headers so method names and
	// receiver/parameter/return types get accurate GoLand roles.
	funcDeclNames := make(map[int]bool)
	typeIdentPos := make(map[int]bool)
	pkgIdentPos := make(map[int]bool)
	fieldDeclPos := make(map[int]bool)
	constDeclPos := make(map[int]bool)
	declaredConsts := make(map[string]bool)
	for pos := 0; pos < len(nonComments); pos++ {
		t := toks[nonComments[pos]]
		switch t.tok {
		case token.STRUCT:
			if pos+1 < len(nonComments) && toks[nonComments[pos+1]].tok == token.LBRACE {
				depth := 1
				p := pos + 2
				for p < len(nonComments) && depth > 0 {
					lineStart := p
					lineNum := toks[nonComments[p]].line
					// Collect tokens on this line at depth 1 (tracking nested braces).
					var lineIdxs []int
					for p < len(nonComments) && depth > 0 {
						idx := nonComments[p]
						tk := toks[idx].tok
						if depth == 1 && toks[idx].line != lineNum {
							break
						}
						if tk == token.LBRACE {
							depth++
						} else if tk == token.RBRACE {
							depth--
							if depth == 0 {
								p++
								break
							}
						} else if depth == 1 {
							lineIdxs = append(lineIdxs, idx)
						}
						p++
					}
					if len(lineIdxs) == 0 {
						continue
					}
					// Strip optional struct tag string at end of line.
					if n := len(lineIdxs); n > 0 && toks[lineIdxs[n-1]].tok == token.STRING {
						lineIdxs = lineIdxs[:n-1]
					}
					if len(lineIdxs) == 0 {
						continue
					}
					// Determine if the line starts with named field(s): `Name Type` or `A, B Type`.
					// Skip embedded types like `Type`, `*Type`, `pkg.Type`, `*pkg.Type`.
					typeStart := 0
					if toks[lineIdxs[0]].tok == token.IDENT && len(lineIdxs) >= 2 && toks[lineIdxs[1]].tok != token.PERIOD {
						i := 0
						for i < len(lineIdxs) && toks[lineIdxs[i]].tok == token.IDENT {
							fieldDeclPos[lineIdxs[i]] = true
							i++
							if i < len(lineIdxs) && toks[lineIdxs[i]].tok == token.COMMA {
								i++
							} else {
								break
							}
						}
						typeStart = i
					}
					for i := typeStart; i < len(lineIdxs); i++ {
						if toks[lineIdxs[i]].tok != token.IDENT {
							continue
						}
						if i+2 < len(lineIdxs) && toks[lineIdxs[i+1]].tok == token.PERIOD && toks[lineIdxs[i+2]].tok == token.IDENT {
							pkgIdentPos[lineIdxs[i]] = true
							typeIdentPos[lineIdxs[i+2]] = true
							i += 2
						} else if !goBuiltinTypes[toks[lineIdxs[i]].lit] {
							typeIdentPos[lineIdxs[i]] = true
						}
					}
					_ = lineStart
				}
			}
		case token.PACKAGE:
			if pos+1 < len(nonComments) && toks[nonComments[pos+1]].tok == token.IDENT {
				pkgIdentPos[nonComments[pos+1]] = true
			}
		case token.TYPE:
			if pos+1 < len(nonComments) && toks[nonComments[pos+1]].tok == token.IDENT {
				typeIdentPos[nonComments[pos+1]] = true
			}
		case token.CONST:
			if pos+1 < len(nonComments) {
				nextIdx := nonComments[pos+1]
				if toks[nextIdx].tok == token.IDENT {
					if name := toks[nextIdx].lit; name != "_" && !goKeywordConstants[name] {
						constDeclPos[nextIdx] = true
						declaredConsts[name] = true
					}
				} else if toks[nextIdx].tok == token.LPAREN {
					depth := 1
					expectConstName := true
					lastLine := toks[nextIdx].line
					for p := pos + 2; p < len(nonComments) && depth > 0; p++ {
						idx := nonComments[p]
						ct := toks[idx]
						if ct.line != lastLine && depth == 1 {
							expectConstName = true
						}
						lastLine = ct.line
						switch ct.tok {
						case token.LPAREN:
							depth++
						case token.RPAREN:
							depth--
						case token.SEMICOLON:
							if depth == 1 {
								expectConstName = true
							}
						case token.ASSIGN:
							if depth == 1 {
								expectConstName = false
							}
						case token.IDENT:
							if depth == 1 && expectConstName {
								if ct.lit != "_" && !goKeywordConstants[ct.lit] {
									constDeclPos[idx] = true
									declaredConsts[ct.lit] = true
								}
								if p+1 >= len(nonComments) || toks[nonComments[p+1]].tok != token.COMMA {
									expectConstName = false
								}
							}
						}
					}
				}
			}
		case token.FUNC:
			p := pos + 1
			// Optional receiver: func (r *Type) Name(...)
			if p < len(nonComments) && toks[nonComments[p]].tok == token.LPAREN {
				depth := 1
				p++
				for p < len(nonComments) && depth > 0 {
					tk := toks[nonComments[p]].tok
					if tk == token.LPAREN {
						depth++
					} else if tk == token.RPAREN {
						depth--
					} else if depth == 1 && tk == token.IDENT {
						// Receiver type is the ident before ')' or after '.'/'*'.
						if p+1 < len(nonComments) {
							nt := toks[nonComments[p+1]].tok
							if nt == token.RPAREN || nt == token.LBRACK {
								typeIdentPos[nonComments[p]] = true
							} else if nt == token.PERIOD && p+2 < len(nonComments) && toks[nonComments[p+2]].tok == token.IDENT {
								pkgIdentPos[nonComments[p]] = true
								typeIdentPos[nonComments[p+2]] = true
							}
						}
					}
					p++
				}
			}
			// Function or method name:
			if p < len(nonComments) && toks[nonComments[p]].tok == token.IDENT {
				funcDeclNames[nonComments[p]] = true
				p++
			}
			// Skip optional type parameters [...]
			if p < len(nonComments) && toks[nonComments[p]].tok == token.LBRACK {
				depth := 1
				p++
				for p < len(nonComments) && depth > 0 {
					if toks[nonComments[p]].tok == token.LBRACK {
						depth++
					} else if toks[nonComments[p]].tok == token.RBRACK {
						depth--
					}
					p++
				}
			}
			// Parameter list (...): mark parameter types (e.g. `cx *core.Scope`, `t Translation`).
			if p < len(nonComments) && toks[nonComments[p]].tok == token.LPAREN {
				depth := 1
				p++
				for p < len(nonComments) && depth > 0 {
					tk := toks[nonComments[p]].tok
					if tk == token.LPAREN {
						depth++
					} else if tk == token.RPAREN {
						depth--
					} else if depth == 1 && tk == token.IDENT {
						if p+1 < len(nonComments) {
							nt := toks[nonComments[p+1]].tok
							if nt == token.PERIOD && p+2 < len(nonComments) && toks[nonComments[p+2]].tok == token.IDENT {
								pkgIdentPos[nonComments[p]] = true
								typeIdentPos[nonComments[p+2]] = true
							} else if (nt == token.COMMA || nt == token.RPAREN) && p > 0 {
								pt := toks[nonComments[p-1]].tok
								if pt == token.IDENT || pt == token.MUL || pt == token.RBRACK || pt == token.ELLIPSIS || pt == token.CHAN {
									typeIdentPos[nonComments[p]] = true
								}
							}
						}
					}
					p++
				}
			}
			// Return type(s) before '{' or newline:
			for p < len(nonComments) {
				tk := toks[nonComments[p]].tok
				if tk == token.LBRACE || toks[nonComments[p]].line != t.line {
					break
				}
				if tk == token.IDENT {
					if p+1 < len(nonComments) && toks[nonComments[p+1]].tok == token.PERIOD &&
						p+2 < len(nonComments) && toks[nonComments[p+2]].tok == token.IDENT {
						pkgIdentPos[nonComments[p]] = true
						typeIdentPos[nonComments[p+2]] = true
						p += 2
					} else if !goBuiltinTypes[toks[nonComments[p]].lit] {
						// Return type ident (skip parameter names followed by another ident/*/[).
						isParamName := p+1 < len(nonComments) && (toks[nonComments[p+1]].tok == token.IDENT ||
							toks[nonComments[p+1]].tok == token.MUL || toks[nonComments[p+1]].tok == token.LBRACK)
						if !isParamName {
							typeIdentPos[nonComments[p]] = true
						}
					}
				}
				p++
			}
		}
	}

	isExported := func(s string) bool {
		if len(s) == 0 {
			return false
		}
		for _, r := range s {
			return unicode.IsUpper(r)
		}
		return false
	}

	addSpan := func(line, start, end int, role string) {
		if role == "" || end <= start || line < 0 || line >= len(lines) {
			return
		}
		lines[line] = append(lines[line], editorSyntaxSpan{start: start, end: end, role: role})
	}

	emitString := func(t goFastTok) {
		raw := source[t.byteStart:t.byteEnd]
		if t.hasNL {
			line, col := t.line, t.colStart
			val := raw
			for {
				part, rest, nl := strings.Cut(val, "\n")
				if len(part) > 0 && line < len(lines) {
					after := col + workspace.UTF16Len(part)
					addSpan(line, col, after, "syntaxString")
				}
				if !nl {
					break
				}
				line++
				col = 0
				val = rest
			}
			return
		}
		addSpan(t.line, t.colStart, t.colEnd, "syntaxString")
		if len(raw) < 2 || raw[0] == '`' {
			return
		}
		// Highlight escape sequences (\n, \", \uXXXX) inside interpreted strings.
		if strings.IndexByte(raw, '\\') >= 0 {
			for i := 1; i < len(raw)-1; i++ {
				if raw[i] != '\\' {
					continue
				}
				escEnd := min(i+2, len(raw)-1)
				if i+1 < len(raw)-1 {
					switch raw[i+1] {
					case 'x':
						escEnd = min(i+4, len(raw)-1)
					case 'u':
						escEnd = min(i+6, len(raw)-1)
					case 'U':
						escEnd = min(i+10, len(raw)-1)
					case '0', '1', '2', '3', '4', '5', '6', '7':
						escEnd = min(i+4, len(raw)-1)
					}
				}
				vStart := t.colStart + workspace.UTF16Len(raw[:i])
				vEnd := t.colStart + workspace.UTF16Len(raw[:escEnd])
				addSpan(t.line, vStart, vEnd, "syntaxEscape")
				i = escEnd - 1
			}
		}
		if strings.IndexByte(raw, '%') >= 0 {
			for _, m := range reGoFormatVerb.FindAllStringIndex(raw, -1) {
				vStart := t.colStart + workspace.UTF16Len(raw[:m[0]])
				vEnd := t.colStart + workspace.UTF16Len(raw[:m[1]])
				addSpan(t.line, vStart, vEnd, "syntaxEscape")
			}
		}
	}

	for i, t := range toks {
		switch {
		case t.tok == token.COMMENT:
			role := "syntaxComment"
			if docComment[i] {
				role = "syntaxDocComment"
			}
			if t.hasNL {
				line, col := t.line, t.colStart
				val := source[t.byteStart:t.byteEnd]
				for {
					part, rest, nl := strings.Cut(val, "\n")
					if len(part) > 0 && line < len(lines) {
						after := col + workspace.UTF16Len(part)
						addSpan(line, col, after, role)
					}
					if !nl {
						break
					}
					line++
					col = 0
					val = rest
				}
			} else {
				addSpan(t.line, t.colStart, t.colEnd, role)
			}
		case t.tok == token.STRING || t.tok == token.CHAR:
			emitString(t)
		case t.tok == token.INT || t.tok == token.FLOAT || t.tok == token.IMAG:
			addSpan(t.line, t.colStart, t.colEnd, "syntaxNumber")
		case t.tok.IsKeyword():
			addSpan(t.line, t.colStart, t.colEnd, "syntaxKeyword")
		case t.tok == token.IDENT:
			role := ""
			nc := ncIndex[i]
			var prevTok, nextTok token.Token
			var prevLit, nextLit string
			if nc > 0 {
				pt := toks[nonComments[nc-1]]
				prevTok, prevLit = pt.tok, pt.lit
			}
			if nc+1 < len(nonComments) {
				nt := toks[nonComments[nc+1]]
				nextTok, nextLit = nt.tok, nt.lit
			}
			switch {
			case goKeywordConstants[t.lit]:
				role = "syntaxKeyword"
			case funcDeclNames[i]:
				role = "syntaxFunction"
			case pkgIdentPos[i]:
				role = "syntaxPackage"
			case fieldDeclPos[i]:
				role = "syntaxProperty"
			case typeIdentPos[i]:
				if goBuiltinTypes[t.lit] {
					role = "syntaxBuiltinType"
				} else {
					role = "syntaxType"
				}
			case constDeclPos[i]:
				role = "syntaxConstant"
			case goBuiltinTypes[t.lit] && prevTok != token.PERIOD:
				role = "syntaxBuiltinType"
			case goBuiltinFunctions[t.lit] && prevTok != token.PERIOD && nextTok == token.LPAREN:
				role = "syntaxBuiltin"
			case prevTok == token.PERIOD:
				if nextTok == token.LPAREN {
					role = "syntaxFunctionCall"
				} else if nextTok == token.LBRACE && isExported(t.lit) {
					role = "syntaxType"
				} else {
					role = "syntaxProperty"
				}
			case nextTok == token.LPAREN:
				role = "syntaxFunctionCall"
			case nextTok == token.LBRACE && isExported(t.lit):
				role = "syntaxType"
			case nextTok == token.COLON && prevTok != token.CASE && prevTok != token.DEFAULT &&
				(prevTok == token.LBRACE || prevTok == token.COMMA):
				// Composite literal field key: Messages{lang: Source, mark: true}
				role = "syntaxProperty"
			case declaredConsts[t.lit] && prevTok != token.PERIOD:
				role = "syntaxConstant"
			case nextTok == token.PERIOD && prevTok != token.PERIOD:
				// Package qualifier heuristic: lowercase identifier before `.Exported(...)` or `.Exported{}`
				// (e.g. `i18n.IsPseudo`, `core.Scope`, `fmt.Sprintf`), while keeping single-letter
				// receivers like `s.Foo` / `t.Bar` plain.
				if len(t.lit) >= 2 && t.lit != "msgs" && !isExported(t.lit) && nc+2 < len(nonComments) {
					selTok := toks[nonComments[nc+2]]
					if selTok.tok == token.IDENT && isExported(selTok.lit) && nc+3 < len(nonComments) {
						afterSel := toks[nonComments[nc+3]].tok
						if afterSel == token.LPAREN || afterSel == token.LBRACE {
							role = "syntaxPackage"
						}
					}
				}
			}
			_ = prevLit
			_ = nextLit
			if role != "" {
				addSpan(t.line, t.colStart, t.colEnd, role)
			}
		}
	}
	return lines
}
