package workbench

import (
	"cmp"
	"context"
	"fmt"
	"os"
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

const usagesPopupMaxExternalBytes = 512 * 1024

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
	tab            *buffer
	version        uint64
	initialCaret   editor.Position
	anchor         core.Bounds
	symbol         string
	signature      string
	container      string
	query          *goUsageQuery
	extraLocations []workspace.SourceLocation
	items          []usagesPopupItem
	selected       *core.Signal[int]
	ref            core.Ref
}

func normalizeNavigationPath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	if isPluginVirtualDocumentID(trimmed) {
		return trimmed
	}
	if filepath.IsAbs(trimmed) {
		return filepath.Clean(trimmed)
	}
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(trimmed)))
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
	slices.SortStableFunc(locs, func(a, b workspace.SourceLocation) int {
		return cmp.Or(
			strings.Compare(normalizeNavigationPath(a.Path), normalizeNavigationPath(b.Path)),
			cmp.Compare(a.Start.Line, b.Start.Line),
			cmp.Compare(a.Start.Column, b.Start.Column),
			cmp.Compare(a.End.Line, b.End.Line),
			cmp.Compare(a.End.Column, b.End.Column),
		)
	})
}

// dedupeNavigationLocations merges primary and extra navigation targets while preserving
// primary ordering and deduplicating targets that refer to the same file and symbol span
// (for example when a plugin returns a zero-width Start position and an LSP returns Start..End).
func dedupeNavigationLocations(primary, extra []workspace.SourceLocation) []workspace.SourceLocation {
	total := len(primary) + len(extra)
	if total == 0 {
		return nil
	}
	out := make([]workspace.SourceLocation, 0, total)
	add := func(loc workspace.SourceLocation) {
		norm := normalizeNavigationPath(loc.Path)
		if norm == "" {
			return
		}
		for i := range out {
			if normalizeNavigationPath(out[i].Path) != norm {
				continue
			}
			if rangesOverlapSameLine(out[i], loc) {
				// Upgrade zero-width target range to a richer Start..End range if available.
				if !rangeHasWidth(out[i]) && rangeHasWidth(loc) {
					out[i].Start = loc.Start
					out[i].End = loc.End
				}
				return
			}
		}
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
		// Reject expressions like `return foo(...)` or `new Foo(...)`.
		for _, kw := range fields {
			switch kw {
			case "return", "new", "throw", "else", "case", "assert":
				return false
			}
		}
		// Must look like a declaration header (ends with `;`, `{`, `throws ...`, or open multi-line param list).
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

func readNavigationFileText(root *workspace.Folder, openTexts map[string]string, extRoots []string, locPath string) (string, bool) {
	if text, ok := openTexts[locPath]; ok {
		return text, true
	}
	norm := normalizeNavigationPath(locPath)
	if text, ok := openTexts[norm]; ok {
		return text, true
	}
	if root != nil && filepath.IsLocal(locPath) {
		if doc, err := root.OpenDocument(locPath); err == nil && doc != nil {
			return doc.Text, true
		}
	}
	if filepath.IsAbs(locPath) {
		clean := filepath.Clean(locPath)
		allowed := false
		for _, extRoot := range extRoots {
			if extRoot == "" {
				continue
			}
			if rel, err := filepath.Rel(extRoot, clean); err == nil && filepath.IsLocal(rel) {
				allowed = true
				break
			}
		}
		if allowed {
			if info, err := os.Stat(clean); err == nil && info.Mode().IsRegular() && info.Size() <= usagesPopupMaxExternalBytes {
				if data, err := os.ReadFile(clean); err == nil {
					return string(data), true
				}
			}
		}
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
	indexCache := make(map[string]workspace.TextIndex, len(locs))
	textCache := make(map[string]string, len(locs))
	items := make([]usagesPopupItem, 0, len(locs))
	for i, loc := range locs {
		if ctx != nil && ctx.Err() != nil {
			break
		}
		norm := normalizeNavigationPath(loc.Path)
		text, loaded := textCache[norm]
		if !loaded {
			if t, ok := readNavigationFileText(root, openTexts, extRoots, loc.Path); ok {
				text = t
				textCache[norm] = t
				indexCache[norm] = workspace.IndexText(t)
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
	// If symbolName appears at or immediately after `at` (e.g. `id="insert"` with `at` on quote or `i`), prefer it.
	if symbolName != "" {
		searchFrom := max(0, at-2)
		if rel := strings.Index(line[searchFrom:], symbolName); rel >= 0 && rel <= 8 {
			s := searchFrom + rel
			return s, s + len(symbolName)
		}
	}
	// Otherwise expand word around `at` (stepping past a quote if needed).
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

func (w *workbench) showUsagesChooserPopup(
	tree *projectTree,
	tab *buffer,
	version uint64,
	wordRange editor.Range,
	symbolName, signature, container string,
	query *goUsageQuery,
	extraLocations []workspace.SourceLocation,
	items []usagesPopupItem,
) {
	if tree == nil || tab == nil || len(items) == 0 || tree.usagesPopup == nil {
		return
	}
	anchor := w.editorAnchorBounds(tab, wordRange)
	popup := &usagesPopup{
		tab:            tab,
		version:        version,
		initialCaret:   tab.caret.GetUntracked(),
		anchor:         anchor,
		symbol:         symbolName,
		signature:      signature,
		container:      container,
		query:          query,
		extraLocations: slices.Clone(extraLocations),
		items:          items,
		selected:       core.NewSignal(w.cx, 0),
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
		step := func(delta int) {
			n := len(popup.items)
			if n == 0 {
				return
			}
			cur := popup.selected.GetUntracked()
			popup.selected.Set((cur + delta + n) % n)
		}

		// Dismiss cleanly if project/tab/version/dialog/caret changes out from under the popup.
		cx.Effect(func() {
			if w.project.Get() != tree || w.active.Get() != popup.tab ||
				popup.tab.version.Get() != popup.version ||
				popup.tab.caret.Get() != popup.initialCaret ||
				w.openDialog.Get() != "" {
				closePopup(false)
			}
		})

		// Keyboard navigation while popup is open.
		cx.Effect(func() {
			repeat := core.KeyOptions{When: core.KeyAlways, Repeat: true}
			cx.OnKeyWith("up", repeat, func() { step(-1) })
			cx.OnKeyWith("down", repeat, func() { step(1) })
			cx.OnKeyWith("home", repeat, func() { popup.selected.Set(0) })
			cx.OnKeyWith("end", repeat, func() { popup.selected.Set(len(popup.items) - 1) })
			key := core.KeyOptions{When: core.KeyAlways}
			cx.OnKeyWith("escape", key, func() { closePopup(true) })
			cx.OnKeyWith("enter", key, func() { choose(popup.selected.GetUntracked()) })
		})

		tr := locales.For(cx)
		countText := func() string {
			if len(popup.items) == 1 {
				return tr.CodeVisionOneUsage()
			}
			return tr.CodeVisionUsageCount(strconv.Itoa(len(popup.items)))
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
			headerChildren = append(headerChildren,
				iconButton(cx, "usages.popup.open-tool-window", tr.SearchEverywhereOpenInFind, icons.OpenInToolWindow, 22, openInFindWindow),
			)
		}

		fileNameColWidth := core.Points(110)
		bodyFont := w.textStyle(bodySize)
		for _, it := range popup.items {
			mw := core.Points(cx.MeasureText(it.fileName, core.Font{Family: bodyFont.FontFamily, Size: bodyFont.FontSize}).Width) + 4
			if mw > fileNameColWidth {
				fileNameColWidth = mw
			}
		}
		fileNameColWidth = min(fileNameColWidth, 220)

		rowNodes := make([]core.Node, 0, len(popup.items))
		for idx, it := range popup.items {
			i := idx
			item := it
			rowNodes = append(rowNodes, w.usagesPopupRow(cx, popup, i, item, fileNameColWidth, func() { choose(i) }))
		}

		overlay := core.Overlay{
			TestID:        "usages.popup",
			Role:          core.RoleDialog,
			LabelFunc:     func() string { return tr.UsagesOf(popup.symbol) },
			AnchorBounds:  func() core.Bounds { return popup.anchor },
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
					Style:     core.Style{Overflow: core.Hidden},
					Children: []core.Node{
						// Header bar: symbol signature + container + count + open in Find Usages button.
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
						// Result rows list.
						core.Scroll{
							TestID:    "usages.popup.list",
							Role:      core.RoleListbox,
							LabelFunc: tr.GoFindUsages,
							Style:     core.Style{MinHeight: core.Pt(0), MaxHeight: core.Pt(280), Padding: core.Symmetric(4, 0), FlexShrink: core.Shrink(1)},
							Children:  rowNodes,
						},
						// Footer bar: muted relative path of highlighted item.
						core.View{
							Style: row.Merge(core.Style{
								Padding:    core.Symmetric(5, 10),
								Borders:    core.Edges{Top: 1},
								FlexShrink: core.NoShrink,
							}),
							StyleFunc: func() core.Style {
								return core.Style{BorderColor: role(cx, "popupBorder")()}
							},
							Children: []core.Node{
								core.Text{
									TestID: "usages.popup.footer",
									ContentFunc: func() string {
										sel := popup.selected.Get()
										if sel < 0 || sel >= len(popup.items) {
											return ""
										}
										return popup.items[sel].displayPath
									},
									MaxLines: 1,
									StyleFunc: func() core.Style {
										return w.textStyle(labelSize).Merge(core.Style{Color: cx.Palette().TextMuted})
									},
								},
							},
						},
					},
				},
			},
		}
		return overlay
	})
}

func (w *workbench) usagesPopupRow(cx *core.Scope, popup *usagesPopup, index int, item usagesPopupItem, fileNameWidth core.Points, onChoose func()) core.Node {
	ref := new(core.Ref)
	highlighted := func() bool { return popup.selected.Get() == index }
	cx.Effect(func() {
		if highlighted() {
			cx.Post(func() { ref.Reveal(core.RevealOptions{Vertical: core.ScrollAlignNearest}) })
		}
	})
	rowLabel := fmt.Sprintf("%s %d %s", item.fileName, item.lineNumber, item.lineText)
	return core.View{
		TestID:       fmt.Sprintf("usages.popup.item.%d", index),
		Role:         core.RoleOption,
		Ref:          ref,
		NoFocus:      true,
		Label:        rowLabel,
		Selected:     highlighted,
		OnMouseEnter: func(core.MouseEvent) { popup.selected.Set(index) },
		OnPress:      func(core.PressEvent) { onChoose() },
		Style: row.Merge(core.Style{
			Height:       core.Pt(max(24, w.metrics().row)),
			Padding:      core.Symmetric(0, 8),
			Margin:       core.Symmetric(0, 4),
			Gap:          8,
			CornerRadius: 4,
			FlexShrink:   core.NoShrink,
		}),
		StyleFunc: func() core.Style {
			if highlighted() {
				return core.Style{Background: cx.Palette().Selection}
			}
			return core.Style{}
		},
		Children: []core.Node{
			w.fileIconView(cx, fmt.Sprintf("usages.popup.item.%d.icon", index), func() string { return item.location.Path }, 15, nil),
			core.Text{
				Content:  item.fileName,
				MaxLines: 1,
				Style:    core.Style{MinWidth: core.Pt(fileNameWidth), MaxWidth: core.Pt(fileNameWidth), FlexShrink: core.NoShrink},
				StyleFunc: func() core.Style {
					return w.textStyle(bodySize).Merge(core.Style{Color: role(cx, "strong")()})
				},
			},
			core.Text{
				Content:  strconv.Itoa(item.lineNumber),
				MaxLines: 1,
				Style:    core.Style{MinWidth: core.Pt(28), TextAlign: core.TextAlignEnd, FlexShrink: core.NoShrink},
				StyleFunc: func() core.Style {
					return w.textStyle(labelSize).Merge(core.Style{Color: cx.Palette().TextMuted})
				},
			},
			core.Text{
				SpansFunc: func() []core.Span { return usagesPopupLineSpans(cx, item) },
				MaxLines:  1,
				Style:     core.Style{FontFamily: codeFont, FontSize: bodySize, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
			},
		},
	}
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
