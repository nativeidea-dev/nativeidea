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
	tr := locales.For(cx)

	type symbolIndex struct {
		tree    *projectTree
		symbols []seWorkspaceSymbol
	}
	type lspSymbolState struct {
		tree    *projectTree
		symbols []gols.Symbol
	}
	localIndex := core.NewSignal(cx, (*symbolIndex)(nil))
	extIndex := core.NewSignal(cx, (*symbolIndex)(nil))
	lspSymbols := core.NewSignalFunc(cx, lspSymbolState{}, nil)

	// P2-4: Build fast multi-language workspace symbol index per active project,
	// immediately evicting & rebuilding whenever w.project switches in the same window!
	var localIndexGen uint64
	cx.Effect(func() {
		tree := w.project.Get()
		mode := search.mode.Get()
		if tree == nil {
			localIndexGen++
			localIndex.Set(nil)
			return
		}
		if cur := localIndex.GetUntracked(); cur != nil && cur.tree != tree {
			localIndexGen++
			localIndex.Set(nil)
		}
		if mode != allScope && mode != classesScope && mode != symbolsScope {
			return
		}
		if cur := localIndex.GetUntracked(); cur != nil && cur.tree == tree {
			return
		}
		localIndexGen++
		myGen := localIndexGen
		ctx, overlays := cx.Context(), w.draftOverlays()
		go func() {
			entries, err := tree.root.FileIndex(ctx)
			if err != nil {
				cx.Post(func() {
					if ctx.Err() == nil && localIndexGen == myGen && w.project.GetUntracked() == tree {
						localIndex.Set(&symbolIndex{tree: tree})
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
				if ctx.Err() == nil && localIndexGen == myGen && w.project.GetUntracked() == tree {
					localIndex.Set(&symbolIndex{tree: tree, symbols: all})
				}
			})
		}()
	})

	// Lazily index external library symbols when Include non-project items is toggled on,
	// and cancel any in-flight external scan immediately if toggled back off or project switches.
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
		tree := w.project.Get()
		mode := search.mode.Get()
		on := includeNonProject.Get()
		if cur := extIndex.GetUntracked(); cur != nil && cur.tree != tree {
			extIndexGen++
			if cancelExtIndex != nil {
				cancelExtIndex()
				cancelExtIndex = nil
			}
			extIndex.Set(nil)
		}
		if !on || tree == nil {
			extIndexGen++
			if cancelExtIndex != nil {
				cancelExtIndex()
				cancelExtIndex = nil
			}
			return
		}
		if mode != allScope && mode != classesScope && mode != symbolsScope {
			return
		}
		if cur := extIndex.GetUntracked(); cur != nil && cur.tree == tree {
			return
		}
		roots := tree.externalLibraryRoots()
		if len(roots) == 0 {
			extIndex.Set(&symbolIndex{tree: tree})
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
				if cx.Disposed() || extIndexGen != myGen || scanCtx.Err() != nil || !includeNonProject.GetUntracked() || w.project.GetUntracked() != tree {
					return
				}
				extIndex.Set(&symbolIndex{tree: tree, symbols: all})
				if extIndexGen == myGen && cancelExtIndex != nil {
					cancelExtIndex()
					cancelExtIndex = nil
				}
			})
		}()
	})

	// Also query gopls workspace symbols when Go service is active or on Go files.
	// P2-3 & P2-4: Track w.project, tree.trusted, tree.goSessionGen, and
	// tree.goReadyGen so revoking trust, switching projects, or natural Go
	// service disconnect immediately clears remote Go symbols even when the query
	// string is unchanged; when a rebuilt Go session reaches ready (running),
	// issue AT MOST ONE refresh for the current active query while preserving
	// anti-spin guards when gopls is missing!
	var (
		lastTree          *projectTree
		lastSessionGenSig uint64
		queriedTree       *projectTree
		queriedSessionGen uint64
		queriedText       string
		remoteReqSeq      uint64
	)
	cx.Effect(func() {
		tree := w.project.Get()
		mode := search.mode.Get()
		if tree == nil {
			lastTree = nil
			lastSessionGenSig = 0
			queriedTree = nil
			queriedSessionGen = 0
			queriedText = ""
			remoteReqSeq++
			lspSymbols.Set(lspSymbolState{})
			results.err.Set("")
			results.loading.Set(false)
			return
		}
		trusted := tree.trusted.Get()
		var curSessionGenSig uint64
		if tree.goSessionGen != nil {
			curSessionGenSig = tree.goSessionGen.Get()
		}
		var curReadyGen uint64
		if tree.goReadyGen != nil {
			curReadyGen = tree.goReadyGen.Get()
		}
		rawQuery := query.Get()

		treeChanged := lastTree != tree
		sessionGenChanged := !treeChanged && curSessionGenSig != lastSessionGenSig
		lastTree = tree
		lastSessionGenSig = curSessionGenSig

		if treeChanged {
			queriedTree = nil
			queriedSessionGen = 0
			queriedText = ""
		}

		active := tree.goService.GetUntracked()

		// Clear stale remote Go symbols immediately on project switch, untrust,
		// stop, disconnect, or mode/query exit.
		results.err.Set("")
		if !trusted || tree.tools == nil || (tree.lsp != nil && tree.lsp.isManuallyStopped("gopls")) {
			remoteReqSeq++
			queriedSessionGen = 0
			lspSymbols.Set(lspSymbolState{})
			results.loading.Set(false)
			return
		}
		if mode != allScope && mode != classesScope && mode != symbolsScope {
			remoteReqSeq++
			lspSymbols.Set(lspSymbolState{})
			results.loading.Set(false)
			return
		}
		if _, isSlash := parseSlashQuery(rawQuery); isSlash {
			remoteReqSeq++
			lspSymbols.Set(lspSymbolState{})
			results.loading.Set(false)
			return
		}
		text, _ := parseFileQuery(rawQuery, tree.root.Path)
		text = strings.TrimSpace(text)
		if text == "" {
			remoteReqSeq++
			queriedText = ""
			lspSymbols.Set(lspSymbolState{})
			results.loading.Set(false)
			return
		}

		// On natural Go service disconnect (goSessionGen bumped while active==nil),
		// immediately clear remote Go symbols and wait cleanly for the rebuilt
		// session to signal ready (goReadyGen) instead of spinning startGoSession!
		if sessionGenChanged && active == nil {
			remoteReqSeq++
			queriedSessionGen = 0
			lspSymbols.Set(lspSymbolState{})
			results.loading.Set(false)
			return
		}

		// If a Go session is already active and we ALREADY issued a query for
		// this exact (tree, session.gen, text), avoid duplicate refreshes (AT MOST ONE!).
		if active != nil && queriedTree == tree && queriedSessionGen == active.gen && queriedText == text {
			return
		}

		// If a Go session is currently starting (not yet running) and was NOT
		// started by us for this query, clear stale symbols from the previous
		// session and wait cleanly for goReadyGen when it becomes ready!
		if active != nil && !active.running.GetUntracked() && curReadyGen != active.gen &&
			(sessionGenChanged || queriedSessionGen != 0) {
			remoteReqSeq++
			lspSymbols.Set(lspSymbolState{})
			results.loading.Set(false)
			return
		}

		if mode == allScope && active == nil {
			tab := w.active.Get()
			if tab == nil || !goFile(tab.path.Get()) {
				remoteReqSeq++
				lspSymbols.Set(lspSymbolState{})
				results.loading.Set(false)
				return
			}
		}
		// Only start gopls if project actually has Go files.
		if active == nil {
			hasGo := false
			if tab := w.active.Get(); tab != nil && goFile(tab.path.Get()) {
				hasGo = true
			}
			if !hasGo {
				if idx := localIndex.GetUntracked(); idx != nil && idx.tree == tree {
					for _, s := range idx.symbols {
						if strings.HasSuffix(strings.ToLower(s.path), ".go") {
							hasGo = true
							break
						}
					}
				}
			}
			if !hasGo {
				remoteReqSeq++
				lspSymbols.Set(lspSymbolState{})
				results.loading.Set(false)
				return
			}
		}

		remoteReqSeq++
		myReq := remoteReqSeq
		lspSymbols.Set(lspSymbolState{})
		ctx, snapshot := cx.Context(), w.goDocuments(tree)
		projectRoot := tree.root.Path
		results.loading.Set(localIndex.GetUntracked() == nil)
		cx.AfterFunc(120*time.Millisecond, func() {
			if ctx.Err() != nil || remoteReqSeq != myReq || w.project.GetUntracked() != tree || !tree.trusted.GetUntracked() || tree.tools == nil {
				results.loading.Set(false)
				return
			}
			session := w.startGoSession(tree)
			if session == nil {
				results.loading.Set(false)
				return
			}
			sessionGen := session.gen
			queriedTree = tree
			queriedSessionGen = sessionGen
			queriedText = text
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
					if ctx.Err() != nil || remoteReqSeq != myReq || curTree != tree || curTree == nil || curTree.root == nil ||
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
					lspSymbols.Set(lspSymbolState{tree: tree, symbols: values})
				})
			}()
		})
	})

	// Merge local multi-language index + external index + gopls symbols reactively.
	cx.Effect(func() {
		tree := w.project.Get()
		if tree == nil {
			results.items.Set(nil)
			results.meta.Set(nil)
			return
		}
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

		// Prefer gopls symbols first when available and project is trusted (P2-3 & P2-4).
		if tree.trusted.Get() {
			if st := lspSymbols.Get(); st.tree == tree {
				for _, v := range st.symbols {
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
		}

		if idx := localIndex.Get(); idx != nil && idx.tree == tree {
			for _, sym := range idx.symbols {
				addCandidate(sym, 0)
			}
		}
		if nonProj {
			if idx := extIndex.Get(); idx != nil && idx.tree == tree {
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
	tr := locales.For(cx)
	cx.Effect(func() {
		tree := w.project.Get()
		mode := search.mode.Get()
		results.items.Set(nil)
		results.meta.Set(nil)
		results.loading.Set(false)
		results.err.Set("")
		if tree == nil {
			return
		}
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
