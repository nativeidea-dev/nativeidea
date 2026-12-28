package workbench

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/gols"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	gotoClassID      = "navigate.gotoClass"
	gotoSymbolID     = "navigate.gotoSymbol"
	gotoURLMappingID = "navigate.urlMapping"
)

func (w *workbench) semanticSearchActions(reason func(locales.Messages) string) actionCatalog {
	classKey, symbolKey := "ctrl+n", "ctrl+alt+shift+n"
	if w.cx.Env().OS() == core.OSMacOS {
		classKey, symbolKey = "mod+o", "mod+alt+o"
	}
	return actionCatalog{
		{id: gotoClassID, label: locales.Messages.GoToClass, menu: locales.Messages.NavigateMenu, shortcut: classKey,
			keyWhen: core.KeyAlways, reason: reason, run: func() { w.showSearch(classesScope) }},
		{id: gotoSymbolID, label: locales.Messages.GoToSymbol, menu: locales.Messages.NavigateMenu, shortcut: symbolKey,
			keyWhen: core.KeyAlways, reason: reason, run: func() { w.showSearch(symbolsScope) }},
		{id: gotoURLMappingID, label: locales.Messages.GoToURLMapping, menu: locales.Messages.NavigateMenu, shortcut: "mod+shift+\\",
			keyWhen: core.KeyAlways, reason: reason, run: func() { w.showSearch(endpointsScope) }},
	}
}

func newCommandResults(cx *core.Scope) fileSearchResults {
	return fileSearchResults{
		items:   core.NewSignalFunc(cx, []base.CommandItem(nil), nil),
		meta:    core.NewSignalFunc(cx, map[string]seItemMeta(nil), nil),
		loading: core.NewSignal(cx, false),
		err:     core.NewSignal(cx, ""),
	}
}

func (w *workbench) goSymbolSearch(cx *core.Scope, search *actionSearch, query *core.Signal[string],
	includeNonProject *core.Signal[bool], fileSet *core.Signal[seFileSet], kindFilter *core.Signal[string]) fileSearchResults {
	results := newCommandResults(cx)
	tree := search.project
	if tree == nil {
		return results
	}
	tr := locales.For(cx)

	type symbolIndex struct{ symbols []seWorkspaceSymbol }
	localIndex := core.NewSignal(cx, (*symbolIndex)(nil))
	extIndex := core.NewSignal(cx, (*symbolIndex)(nil))
	lspSymbols := core.NewSignalFunc(cx, []gols.Symbol(nil), nil)

	// Build fast multi-language workspace symbol index once per popup session.
	cx.Effect(func() {
		mode := search.mode.Get()
		if (mode != allScope && mode != classesScope && mode != symbolsScope) || localIndex.Get() != nil {
			return
		}
		ctx, overlays := cx.Context(), w.draftOverlays()
		go func() {
			entries, err := tree.root.FileIndex(ctx)
			if err != nil {
				cx.Post(func() {
					if ctx.Err() == nil && w.project.Get() == tree {
						localIndex.Set(&symbolIndex{})
					}
				})
				return
			}
			var all []seWorkspaceSymbol
			const maxIndexedFiles = 800
			scanned := 0
			for _, entry := range entries {
				if ctx.Err() != nil || scanned >= maxIndexedFiles {
					break
				}
				if entry.Directory {
					continue
				}
				rel := filepath.ToSlash(entry.Path)
				if !seSupportsSymbolExt(rel) {
					continue
				}
				scanned++
				src, ok := seReadFileForIndex(tree.root, entry.Path, overlays)
				if !ok {
					continue
				}
				all = append(all, seExtractFileSymbols(entry.Path, rel, src, false)...)
			}
			cx.Post(func() {
				if ctx.Err() == nil && w.project.Get() == tree {
					localIndex.Set(&symbolIndex{symbols: all})
				}
			})
		}()
	})

	// Lazily index external library symbols when Include non-project items is toggled on,
	// and cancel any in-flight external scan immediately if toggled back off.
	// P2-1: Never `defer cancel()` before cx.Post consumes external symbols, and
	// strictly bound cumulative external bytes <= 4 MiB!
	var extIndexGen uint64
	var cancelExtIndex context.CancelFunc
	cx.Cleanup(func() {
		extIndexGen++
		if cancelExtIndex != nil {
			cancelExtIndex()
			cancelExtIndex = nil
		}
	})
	cx.Effect(func() {
		mode := search.mode.Get()
		on := includeNonProject.Get()
		if !on {
			extIndexGen++
			if cancelExtIndex != nil {
				cancelExtIndex()
				cancelExtIndex = nil
			}
			return
		}
		if (mode != allScope && mode != classesScope && mode != symbolsScope) || extIndex.Get() != nil {
			return
		}
		roots := tree.externalLibraryRoots()
		if len(roots) == 0 {
			extIndex.Set(&symbolIndex{})
			return
		}
		extIndexGen++
		myGen := extIndexGen
		if cancelExtIndex != nil {
			cancelExtIndex()
		}
		scanCtx, cancel := context.WithCancel(cx.Context())
		cancelExtIndex = cancel
		go func() {
			// Brief debounce so a rapid toggle on->off never burns CPU indexing
			// hundreds of system SDK/dist-packages files.
			select {
			case <-time.After(150 * time.Millisecond):
			case <-scanCtx.Done():
				return
			}
			extFiles := seScanExternalFiles(scanCtx, roots, 1500)
			var all []seWorkspaceSymbol
			const maxExtFiles = 250
			const maxExtTotalBytes = 4 * 1024 * 1024
			scanned := 0
			totalBytes := 0
			for _, ef := range extFiles {
				if scanCtx.Err() != nil || scanned >= maxExtFiles || totalBytes >= maxExtTotalBytes {
					break
				}
				if !seSupportsSymbolExt(ef.display) {
					continue
				}
				remaining := maxExtTotalBytes - totalBytes
				if remaining <= 0 {
					break
				}
				perFileLimit := int64(512 * 1024)
				if int64(remaining) < perFileLimit {
					perFileLimit = int64(remaining)
				}
				src, ok := seReadAbsFileForIndexBounded(ef.absPath, perFileLimit)
				if !ok {
					continue
				}
				scanned++
				totalBytes += len(src)
				all = append(all, seExtractFileSymbols(ef.absPath, ef.display, src, true)...)
			}
			if scanCtx.Err() != nil {
				return
			}
			cx.Post(func() {
				if cx.Disposed() || extIndexGen != myGen || scanCtx.Err() != nil || !includeNonProject.GetUntracked() || w.project.Get() != tree {
					return
				}
				extIndex.Set(&symbolIndex{symbols: all})
				if extIndexGen == myGen && cancelExtIndex != nil {
					cancelExtIndex()
					cancelExtIndex = nil
				}
			})
		}()
	})

	// Also query gopls workspace symbols when Go service is active or on Go files.
	// P2-3: Track tree.trusted and tree.goSessionGen so revoking project trust
	// or stopping/restarting gopls immediately clears remote Go symbols even
	// when the query string does not change, and verify (projectRoot, sessionGen,
	// trusted) before writing async results back!
	cx.Effect(func() {
		mode := search.mode.Get()
		trusted := tree.trusted.Get()
		if tree.goSessionGen != nil {
			_ = tree.goSessionGen.Get()
		}
		lspSymbols.Set(nil)
		results.err.Set("")
		if !trusted || tree.tools == nil || (tree.lsp != nil && tree.lsp.isManuallyStopped("gopls")) {
			results.loading.Set(false)
			return
		}
		if mode != allScope && mode != classesScope && mode != symbolsScope {
			results.loading.Set(false)
			return
		}
		rawQuery := query.Get()
		if _, isSlash := parseSlashQuery(rawQuery); isSlash {
			results.loading.Set(false)
			return
		}
		text, _ := parseFileQuery(rawQuery, tree.root.Path)
		if strings.TrimSpace(text) == "" {
			results.loading.Set(false)
			return
		}
		if mode == allScope && tree.goService.GetUntracked() == nil {
			tab := w.active.Get()
			if tab == nil || !goFile(tab.path.Get()) {
				results.loading.Set(false)
				return
			}
		}
		// Only start gopls if project actually has Go files.
		if tree.goService.GetUntracked() == nil {
			hasGo := false
			if tab := w.active.Get(); tab != nil && goFile(tab.path.Get()) {
				hasGo = true
			}
			if !hasGo {
				if idx := localIndex.GetUntracked(); idx != nil {
					for _, s := range idx.symbols {
						if strings.HasSuffix(strings.ToLower(s.path), ".go") {
							hasGo = true
							break
						}
					}
				}
			}
			if !hasGo {
				results.loading.Set(false)
				return
			}
		}
		ctx, snapshot := cx.Context(), w.goDocuments(tree)
		projectRoot := tree.root.Path
		results.loading.Set(localIndex.GetUntracked() == nil)
		cx.AfterFunc(120*time.Millisecond, func() {
			if ctx.Err() != nil || w.project.GetUntracked() != tree || !tree.trusted.GetUntracked() || tree.tools == nil {
				results.loading.Set(false)
				return
			}
			session := w.startGoSession(tree)
			if session == nil {
				results.loading.Set(false)
				return
			}
			sessionGen := session.gen
			go func() {
				client, err := session.wait(ctx)
				if err == nil {
					err = snapshot.sync(ctx, client)
				}
				var values []gols.Symbol
				if err == nil {
					values, err = client.Symbols(ctx, text)
				}
				cx.Post(func() {
					curTree := w.project.GetUntracked()
					if ctx.Err() != nil || curTree != tree || curTree == nil || curTree.root == nil ||
						curTree.root.Path != projectRoot || !curTree.trusted.GetUntracked() ||
						curTree.goService.GetUntracked() != session || session.gen != sessionGen {
						results.loading.Set(false)
						return
					}
					results.loading.Set(false)
					if err != nil {
						// Don't hide local multi-language symbols on gopls error.
						return
					}
					lspSymbols.Set(values)
				})
			}()
		})
	})

	// Merge local multi-language index + external index + gopls symbols reactively.
	cx.Effect(func() {
		mode := search.mode.Get()
		if mode != allScope && mode != classesScope && mode != symbolsScope {
			results.items.Set(nil)
			results.meta.Set(nil)
			return
		}
		rawQuery := query.Get()
		if _, isSlash := parseSlashQuery(rawQuery); isSlash {
			results.items.Set(nil)
			results.meta.Set(nil)
			return
		}
		text, to := parseFileQuery(rawQuery, tree.root.Path)
		text = strings.TrimSpace(text)
		if text == "" {
			results.items.Set(nil)
			results.meta.Set(nil)
			return
		}
		nonProj := includeNonProject.Get()
		fsFilter := fileSet.Get()
		kFilter := kindFilter.Get()
		dark := cx.Dark()

		passes := func(sym seWorkspaceSymbol) bool {
			if mode == classesScope && !sym.kind.isType() {
				return false
			}
			if kFilter != "" {
				switch kFilter {
				case "types":
					if !sym.kind.isType() {
						return false
					}
				case "functions":
					if sym.kind != seSymbolFunction && sym.kind != seSymbolMethod {
						return false
					}
				case "fields":
					if sym.kind != seSymbolField && sym.kind != seSymbolVariable && sym.kind != seSymbolConstant {
						return false
					}
				}
			}
			if !sym.external && !nonProj {
				switch fsFilter {
				case seFileSetProduction:
					if isTestFilePath(sym.display) {
						return false
					}
				case seFileSetTest:
					if !isTestFilePath(sym.display) {
						return false
					}
				}
			}
			return true
		}

		type scoredSym struct {
			sym     seWorkspaceSymbol
			score   int
			indices []int
		}
		var matches []scoredSym
		seenKey := make(map[string]bool)

		addCandidate := func(sym seWorkspaceSymbol, bonus int) {
			if !passes(sym) {
				return
			}
			s, idx, ok := seMatch(sym.name, text)
			if ok {
				s += 2000
			} else if sym.container != "" {
				s, _, ok = seMatch(sym.container+"."+sym.name, text)
				s -= 200
				idx = nil
			}
			if !ok {
				return
			}
			dedupe := fmt.Sprintf("%s\x00%d\x00%s", filepath.ToSlash(sym.path), sym.pos.Line, sym.name)
			if seenKey[dedupe] {
				return
			}
			seenKey[dedupe] = true
			matches = append(matches, scoredSym{sym: sym, score: s + bonus, indices: idx})
		}

		// Prefer gopls symbols first when available and project is trusted (P2-3).
		if tree.trusted.Get() {
			for _, v := range lspSymbols.Get() {
				kind := seSymbolFunction
				if v.IsType() {
					kind = seSymbolClass
				}
				addCandidate(seWorkspaceSymbol{
					name:    strings.Join(strings.Fields(v.Name), " "),
					kind:    kind,
					path:    v.Path,
					display: filepath.ToSlash(v.Path),
					pos:     editor.Position(v.Start),
				}, 100)
			}
		}

		if idx := localIndex.Get(); idx != nil {
			for _, sym := range idx.symbols {
				addCandidate(sym, 0)
			}
		}
		if nonProj {
			if idx := extIndex.Get(); idx != nil {
				for _, sym := range idx.symbols {
					addCandidate(sym, -500)
				}
			}
		}

		slices.SortStableFunc(matches, func(a, b scoredSym) int {
			if a.score != b.score {
				if a.score > b.score {
					return -1
				}
				return 1
			}
			if len(a.sym.name) != len(b.sym.name) {
				if len(a.sym.name) < len(b.sym.name) {
					return -1
				}
				return 1
			}
			return strings.Compare(a.sym.name, b.sym.name)
		})

		limit := 60
		if mode == allScope {
			limit = 20
		}
		items := make([]base.CommandItem, 0, min(len(matches), limit))
		meta := make(map[string]seItemMeta, min(len(matches), limit))
		seenID := make(map[string]bool)
		classCount, symCount := 0, 0

		for _, m := range matches {
			if len(items) >= limit {
				break
			}
			if mode == allScope {
				if m.sym.kind.isType() {
					if classCount >= 10 {
						continue
					}
					classCount++
				} else {
					if symCount >= 10 {
						continue
					}
					symCount++
				}
			}
			pos := m.sym.pos
			if to != nil {
				pos = *to
			}
			id := searchPositionID(m.sym.path, pos)
			if m.sym.external {
				id = searchExternalPositionID(m.sym.path, pos)
			}
			if seenID[id] {
				continue
			}
			seenID[id] = true

			group := ""
			if mode == allScope {
				if m.sym.kind.isType() {
					group = tr.ClassesSearchScope()
				} else {
					group = tr.SymbolsSearchScope()
				}
			}
			desc := m.sym.display
			if m.sym.external {
				desc = tr.SearchEverywhereExternalLibrary() + " · " + desc
			}
			rootPath := ""
			if !m.sym.external {
				rootPath = tree.root.Path
			}
			footer := seBreadcrumbPath(rootPath, m.sym.display, pos.Line+1)
			items = append(items, base.CommandItem{
				ID:          id,
				Label:       m.sym.name,
				Description: desc,
				Group:       group,
				Icon:        m.sym.kind.icon().SVG(dark, 16),
			})
			meta[id] = seItemMeta{
				indices:         m.indices,
				container:       m.sym.container,
				footerInfo:      footer,
				previewPath:     m.sym.path,
				previewDisplay:  m.sym.display,
				previewLine:     pos.Line,
				previewCol:      pos.Column,
				previewEndCol:   pos.Column + len(m.sym.name),
				previewExternal: m.sym.external,
				canSplit:        true,
				isExternal:      m.sym.external,
			}
		}
		results.items.Set(items)
		results.meta.Set(meta)
	})

	return results
}

func seSupportsSymbolExt(rel string) bool {
	switch strings.ToLower(filepath.Ext(rel)) {
	case ".go", ".py", ".pyi", ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs",
		".java", ".kt", ".kts", ".scala", ".cs", ".rs",
		".c", ".h", ".cc", ".cpp", ".cxx", ".hpp", ".hh",
		".swift", ".dart", ".php", ".rb", ".zig":
		return true
	default:
		return false
	}
}

func (w *workbench) everywhereTextSearch(cx *core.Scope, search *actionSearch, query *core.Signal[string],
	caseSensitive, wholeWord, regexMode *core.Signal[bool], fileMask *core.Signal[string],
	includeNonProject *core.Signal[bool], fileSet *core.Signal[seFileSet]) fileSearchResults {
	results := newCommandResults(cx)
	tree := search.project
	if tree == nil {
		return results
	}
	tr := locales.For(cx)
	cx.Effect(func() {
		mode := search.mode.Get()
		results.items.Set(nil)
		results.meta.Set(nil)
		results.loading.Set(false)
		results.err.Set("")
		if mode != allScope && mode != textScope {
			return
		}
		rawQuery := query.Get()
		if _, isSlash := parseSlashQuery(rawQuery); isSlash {
			return
		}
		text := rawQuery
		if len([]rune(strings.TrimSpace(text))) < 2 {
			return
		}
		tq := workspace.TextQuery{
			Text:  text,
			Case:  caseSensitive.Get(),
			Words: wholeWord.Get(),
			Regex: regexMode.Get(),
		}
		pq := workspace.ProjectTextQuery{
			TextQuery: tq,
			Mask:      strings.TrimSpace(fileMask.Get()),
		}
		if !includeNonProject.Get() {
			switch fileSet.Get() {
			case seFileSetProduction:
				pq.ExcludeTests = true
			case seFileSetTest:
				pq.OnlyTests = true
			}
		}
		limit := 60
		if mode == allScope {
			limit = 8
		}
		group := ""
		if mode == allScope {
			group = tr.TextSearchScope()
		}
		dark := cx.Dark()
		ctx, overlays := cx.Context(), w.draftOverlays()
		results.loading.Set(true)
		cx.AfterFunc(120*time.Millisecond, func() {
			go func() {
				items := make([]base.CommandItem, 0, limit)
				meta := make(map[string]seItemMeta, limit)
				seenLine := make(map[string]bool, limit)
				_, err := tree.root.SearchText(ctx, pq, overlays, limit,
					func(hits []workspace.TextHit) {
						for _, hit := range hits {
							lineKey := fmt.Sprintf("%s\x00%d", hit.Path, hit.Start.Line)
							if seenLine[lineKey] {
								continue
							}
							seenLine[lineKey] = true
							pos := editor.Position(hit.Start)
							id := searchPositionID(hit.Path, pos)
							lineText := strings.TrimSpace(hit.Line)
							slashPath := filepath.ToSlash(hit.Path)
							locDesc := slashPath + ":" + strconv.Itoa(hit.Start.Line+1)
							indices := seMatchTextIndices(lineText, tq)
							items = append(items, base.CommandItem{
								ID:          id,
								Group:       group,
								Label:       lineText,
								Description: locDesc,
								Icon:        icons.TextMatch.SVG(dark, 16),
							})
							meta[id] = seItemMeta{
								indices:        indices,
								footerInfo:     seBreadcrumbPath(tree.root.Path, slashPath, hit.Start.Line+1),
								previewPath:    hit.Path,
								previewDisplay: slashPath,
								previewLine:    hit.Start.Line,
								previewCol:     hit.Start.Column,
								previewEndCol:  hit.End.Column,
								canSplit:       true,
								isText:         true,
								textPath:       slashPath,
								textLine:       hit.Start.Line + 1,
							}
						}
					})
				cx.Post(func() {
					if ctx.Err() == nil && w.project.Get() == tree {
						results.loading.Set(false)
						results.items.Set(items)
						results.meta.Set(meta)
						if err != nil {
							results.err.Set(w.searchError(err))
						}
					}
				})
			}()
		})
	})
	return results
}

func (w *workbench) openSearchEverywhereInFindToolWindow(tree *projectTree, rawQuery string,
	caseSensitive, wholeWord, regexMode bool, mask string, fileSet seFileSet) {
	if tree == nil || w.project.Get() != tree {
		return
	}
	text := strings.TrimSpace(rawQuery)
	if text == "" {
		w.showProjectFind("", false)
		return
	}
	q := workspace.ProjectTextQuery{
		TextQuery: workspace.TextQuery{
			Text:  text,
			Case:  caseSensitive,
			Words: wholeWord,
			Regex: regexMode,
		},
		Mask: strings.TrimSpace(mask),
	}
	switch fileSet {
	case seFileSetProduction:
		q.ExcludeTests = true
	case seFileSetTest:
		q.OnlyTests = true
	}
	result := newFindResults(w.cx)
	result.query = q
	result.dockTitle = text
	result.running.Set(true)
	w.addFindTab(tree, result, true)
	w.startTextSearch(w.cx, tree.ctx, tree, result, q, w.draftOverlays(), 2000)
}

func searchPositionID(path string, position editor.Position) string {
	return "at\x00" + path + "\x00" + displayPosition(position)
}

func searchPosition(id string) (string, editor.Position, bool) {
	position, ok := strings.CutPrefix(id, "at\x00")
	if !ok {
		return "", editor.Position{}, false
	}
	path, coordinates, ok := strings.Cut(position, "\x00")
	parsed, valid := parsePosition(coordinates)
	return path, parsed, ok && valid
}

func searchExternalPositionID(path string, position editor.Position) string {
	return "extat\x00" + path + "\x00" + displayPosition(position)
}

func searchExternalPosition(id string) (string, editor.Position, bool) {
	position, ok := strings.CutPrefix(id, "extat\x00")
	if !ok {
		return "", editor.Position{}, false
	}
	path, coordinates, ok := strings.Cut(position, "\x00")
	parsed, valid := parsePosition(coordinates)
	return path, parsed, ok && valid
}
