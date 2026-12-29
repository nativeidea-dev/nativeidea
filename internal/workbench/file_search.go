package workbench

import (
	"context"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const gotoFileID = "navigate.gotoFile"

var fileLocation = regexp.MustCompile(`^(.*?)(?::([0-9]+)(?::([0-9]+))?|\(([0-9]+)(?:[,:]([0-9]+))?\)):?$`)

type seFileSet uint8

const (
	seFileSetAll seFileSet = iota
	seFileSetProduction
	seFileSetTest
)

type seItemMeta struct {
	indices         []int
	container       string
	lineSuffix      string
	footerInfo      string
	previewPath     string
	previewDisplay  string
	previewLine     int
	previewCol      int
	previewEndCol   int
	previewExternal bool
	canSplit        bool
	isToggle        bool
	actionID        string
	isText          bool
	textPath        string
	textLine        int
	isSetting       bool
	isExternal      bool
	isSlash         bool
	slashTab        searchScope
	endpointBadge   string
	endpointMethod  string
}

func parseFileQuery(input, root string) (string, *editor.Position) {
	text := strings.TrimSpace(input)
	if len(text) >= 2 && (text[0] == '"' || text[0] == '\'') && text[0] == text[len(text)-1] {
		text = strings.TrimSpace(text[1 : len(text)-1])
	}
	if strings.HasPrefix(strings.ToLower(text), "file://") {
		text = text[len("file://"):]
		if decoded, err := url.PathUnescape(text); err == nil {
			text = decoded
		}
		if len(text) > 3 && text[0] == '/' && text[2] == ':' && text[3] == '/' {
			text = text[1:]
		}
	}
	text = strings.ReplaceAll(text, "\\", "/")
	if strings.HasPrefix(text, "//?/") || strings.HasPrefix(text, "//./") {
		text = text[4:]
	}
	var location *editor.Position
	if m := fileLocation.FindStringSubmatch(text); m != nil {
		line, column := m[2], m[3]
		if line == "" {
			line, column = m[4], m[5]
		}
		if p, ok := parsePosition(line); ok {
			if withColumn, ok := parsePosition(line + ":" + column); ok {
				p = withColumn
			}
			location, text = &p, m[1]
		}
	}
	basePath := strings.TrimRight(filepath.ToSlash(root), "/")
	if len(text) >= len(basePath) {
		head, tail := text[:len(basePath)], text[len(basePath):]
		if (head == basePath || filepath.VolumeName(root) != "" && strings.EqualFold(head, basePath)) &&
			(tail == "" || strings.HasPrefix(tail, "/")) {
			text = strings.TrimPrefix(tail, "/")
		}
	}
	return text, location
}

type fileSearchResults struct {
	items   *core.Signal[[]base.CommandItem]
	meta    *core.Signal[map[string]seItemMeta]
	loading *core.Signal[bool]
	err     *core.Signal[string]
}

func (w *workbench) fileSearch(cx *core.Scope, search *actionSearch, query *core.Signal[string],
	includeNonProject *core.Signal[bool], fileSet *core.Signal[seFileSet], fileTypeFilter *core.Signal[string]) fileSearchResults {
	results := newCommandResults(cx)
	tr := locales.For(cx)
	type fileIndex struct {
		tree    *projectTree
		entries []workspace.FileEntry
	}
	index := core.NewSignal(cx, (*fileIndex)(nil))
	type extIndex struct {
		tree    *projectTree
		entries []seExternalFileEntry
	}
	extFiles := core.NewSignal(cx, (*extIndex)(nil))

	type matchedFile struct {
		entry    workspace.FileEntry
		external bool
		display  string
		indices  []int
	}
	type fileMatches struct {
		tree     *projectTree
		entries  []matchedFile
		location *editor.Position
		recent   bool
	}
	matches := core.NewSignal(cx, (*fileMatches)(nil))

	// P2-4: Load project file index per active project, evicting & rebuilding on same-window project switch.
	var fileIndexGen uint64
	cx.Effect(func() {
		tree := w.project.Get()
		mode := search.mode.Get()
		if tree == nil {
			fileIndexGen++
			index.Set(nil)
			results.loading.Set(false)
			return
		}
		if cur := index.GetUntracked(); cur != nil && cur.tree != tree {
			fileIndexGen++
			index.Set(nil)
		}
		if mode != allScope && mode != filesScope {
			return
		}
		if cur := index.GetUntracked(); cur != nil && cur.tree == tree {
			return
		}
		fileIndexGen++
		myGen := fileIndexGen
		ctx := cx.Context()
		results.loading.Set(true)
		go func() {
			entries, err := tree.root.FileIndex(ctx)
			cx.Post(func() {
				if ctx.Err() != nil || fileIndexGen != myGen || w.project.GetUntracked() != tree {
					return
				}
				if err != nil {
					results.err.Set(locales.FileSearchFailed(cx, w.reason(err)))
				}
				index.Set(&fileIndex{tree: tree, entries: entries})
				results.loading.Set(false)
			})
		}()
	})

	// Lazily load external library files when Include non-project items is toggled on,
	// and cancel any in-flight external walk immediately if toggled back off or project switches.
	// P2-1: Never `defer cancel()` inside the worker goroutine before cx.Post
	// consumes the results; keep scanCtx alive until superseded, toggled off, or closed!
	var extScanGen uint64
	var cancelExtScan context.CancelFunc
	cx.Cleanup(func() {
		extScanGen++
		if cancelExtScan != nil {
			cancelExtScan()
			cancelExtScan = nil
		}
	})
	cx.Effect(func() {
		tree := w.project.Get()
		mode := search.mode.Get()
		on := includeNonProject.Get()
		if cur := extFiles.GetUntracked(); cur != nil && cur.tree != tree {
			extScanGen++
			if cancelExtScan != nil {
				cancelExtScan()
				cancelExtScan = nil
			}
			extFiles.Set(nil)
		}
		if !on || tree == nil {
			extScanGen++
			if cancelExtScan != nil {
				cancelExtScan()
				cancelExtScan = nil
			}
			return
		}
		if mode != allScope && mode != filesScope {
			return
		}
		if cur := extFiles.GetUntracked(); cur != nil && cur.tree == tree {
			return
		}
		roots := tree.externalLibraryRoots()
		if len(roots) == 0 {
			extFiles.Set(&extIndex{tree: tree})
			return
		}
		extScanGen++
		myGen := extScanGen
		if cancelExtScan != nil {
			cancelExtScan()
		}
		scanCtx, cancel := context.WithCancel(cx.Context())
		cancelExtScan = cancel
		go func() {
			// Brief debounce so a rapid toggle on->off (e.g. accidental Double Shift)
			// never launches a full external SDK filesystem walk.
			select {
			case <-time.After(150 * time.Millisecond):
			case <-scanCtx.Done():
				return
			}
			entries := seScanExternalFiles(scanCtx, roots, 3000)
			if scanCtx.Err() != nil {
				return
			}
			cx.Post(func() {
				if cx.Disposed() || extScanGen != myGen || scanCtx.Err() != nil || !includeNonProject.GetUntracked() || w.project.GetUntracked() != tree {
					return
				}
				extFiles.Set(&extIndex{tree: tree, entries: entries})
				if extScanGen == myGen && cancelExtScan != nil {
					cancelExtScan()
					cancelExtScan = nil
				}
			})
		}()
	})

	// Match files when query, scope, filter, project, or index changes.
	cx.Effect(func() {
		tree := w.project.Get()
		if tree == nil {
			matches.Set(nil)
			return
		}
		mode := search.mode.Get()
		if mode != allScope && mode != filesScope {
			return
		}
		rawQuery := query.Get()
		if _, isSlash := parseSlashQuery(rawQuery); isSlash {
			matches.Set(&fileMatches{tree: tree})
			return
		}
		nonProj := includeNonProject.Get()
		fsFilter := fileSet.Get()
		ftFilter := fileTypeFilter.Get()
		text, location := parseFileQuery(rawQuery, tree.root.Path)

		passesScope := func(rel string, dir bool) bool {
			if !nonProj {
				switch fsFilter {
				case seFileSetProduction:
					if !dir && isTestFilePath(rel) {
						return false
					}
				case seFileSetTest:
					if !dir && !isTestFilePath(rel) {
						return false
					}
				}
			}
			if ftFilter != "" && !dir && seFileTypeKey(rel) != ftFilter {
				return false
			}
			return true
		}

		if text == "" {
			var entries []matchedFile
			seen := make(map[string]bool)
			addRecent := func(path string) {
				if path == "" || seen[path] || !passesScope(path, false) {
					return
				}
				seen[path] = true
				entries = append(entries, matchedFile{entry: workspace.FileEntry{Path: path}})
			}
			// Persisted recent files first, then currently open tabs by recency.
			for _, p := range w.recentFilesFor(tree.root.Path) {
				addRecent(p)
				if len(entries) >= 20 {
					break
				}
			}
			tabs := slices.Clone(w.allTabs())
			slices.SortStableFunc(tabs, func(a, b *buffer) int {
				if a.used > b.used {
					return -1
				}
				if a.used < b.used {
					return 1
				}
				return 0
			})
			for _, b := range tabs {
				addRecent(b.path.Get())
				if len(entries) >= 20 {
					break
				}
			}
			matches.Set(&fileMatches{tree: tree, entries: entries, location: location, recent: true})
			return
		}

		files := index.Get()
		if files == nil || files.tree != tree {
			matches.Set(nil)
			return
		}
		var extList []seExternalFileEntry
		if nonProj {
			if ef := extFiles.Get(); ef != nil && ef.tree == tree {
				extList = ef.entries
			}
		}
		limit := 60
		if mode == allScope {
			limit = 15
		}
		ctx := cx.Context()
		go func() {
			qClean := strings.ReplaceAll(strings.TrimSpace(text), "\\", "/")
			onlyFolders := strings.HasSuffix(qClean, "/")
			type scored struct {
				item  matchedFile
				score int
				name  string
			}
			var found []scored
			for _, entry := range files.entries {
				if ctx.Err() != nil {
					return
				}
				if onlyFolders && !entry.Directory {
					continue
				}
				if !passesScope(entry.Path, entry.Directory) {
					continue
				}
				if s, idx, ok := seMatchFile(entry.Path, text); ok {
					found = append(found, scored{
						item:  matchedFile{entry: entry, indices: idx},
						score: s,
						name:  entry.Path,
					})
				}
			}
			if nonProj && !onlyFolders && len(extList) > 0 {
				for _, ext := range extList {
					if ctx.Err() != nil {
						return
					}
					if ftFilter != "" && seFileTypeKey(ext.display) != ftFilter {
						continue
					}
					if s, idx, ok := seMatchFile(ext.display, text); ok {
						// Slight penalty so project files rank above external library matches.
						found = append(found, scored{
							item: matchedFile{
								entry:    workspace.FileEntry{Path: ext.absPath},
								external: true,
								display:  ext.display,
								indices:  idx,
							},
							score: s - 500,
							name:  ext.display,
						})
					}
				}
			}
			slices.SortStableFunc(found, func(a, b scored) int {
				if a.score != b.score {
					if a.score > b.score {
						return -1
					}
					return 1
				}
				if a.item.entry.Directory != b.item.entry.Directory {
					if !a.item.entry.Directory {
						return -1
					}
					return 1
				}
				if len(a.name) != len(b.name) {
					if len(a.name) < len(b.name) {
						return -1
					}
					return 1
				}
				return strings.Compare(a.name, b.name)
			})
			if len(found) > limit {
				found = found[:limit]
			}
			out := make([]matchedFile, len(found))
			for i, f := range found {
				out[i] = f.item
			}
			cx.Post(func() {
				if ctx.Err() == nil && w.project.GetUntracked() == tree {
					matches.Set(&fileMatches{tree: tree, entries: out, location: location})
				}
			})
		}()
	})

	cx.Effect(func() {
		tree := w.project.Get()
		found := matches.Get()
		if tree == nil || found == nil || found.tree != tree {
			results.items.Set(nil)
			results.meta.Set(nil)
			return
		}
		dark := cx.Dark()
		mode := search.mode.Get()
		group := ""
		if found.recent {
			group = tr.RecentFiles()
		} else if mode == allScope {
			group = tr.FilesSearchScope()
		}
		items := make([]base.CommandItem, 0, len(found.entries))
		meta := make(map[string]seItemMeta, len(found.entries))
		for _, mf := range found.entries {
			entry := mf.entry
			displayPath := filepath.ToSlash(entry.Path)
			if mf.external && mf.display != "" {
				displayPath = mf.display
			}
			name, parent := filepath.Base(displayPath), filepath.Dir(displayPath)
			if parent == "." {
				parent = ""
			}
			prefix := "file:"
			var svg *core.SVG
			lineSuffix := ""
			if entry.Directory {
				prefix = "dir:"
				svg = w.folderSVG(name, entry.Path, false, false, dark, 16)
			} else {
				if mf.external {
					prefix = "extfile:"
				}
				svg = w.fileSVG(displayPath, dark, 16)
				if found.location != nil {
					lineSuffix = ":" + displayPosition(*found.location)
					name += lineSuffix
				}
			}
			id := prefix + entry.Path
			desc := parent
			if mf.external {
				if desc != "" {
					desc = tr.SearchEverywhereExternalLibrary() + " · " + desc
				} else {
					desc = tr.SearchEverywhereExternalLibrary()
				}
			}
			footerLine := 0
			if found.location != nil {
				footerLine = found.location.Line + 1
			}
			rootPath := ""
			if !mf.external {
				rootPath = tree.root.Path
			}
			footer := seBreadcrumbPath(rootPath, displayPath, footerLine)
			previewLine := 0
			previewCol := 0
			if found.location != nil {
				previewLine = found.location.Line
				previewCol = found.location.Column
			}
			items = append(items, base.CommandItem{
				ID:          id,
				Label:       name,
				Description: desc,
				Group:       group,
				Icon:        svg,
			})
			meta[id] = seItemMeta{
				indices:         mf.indices,
				lineSuffix:      lineSuffix,
				footerInfo:      footer,
				previewPath:     entry.Path,
				previewDisplay:  displayPath,
				previewLine:     previewLine,
				previewCol:      previewCol,
				previewExternal: mf.external,
				canSplit:        !entry.Directory,
				isExternal:      mf.external,
			}
		}
		results.items.Set(items)
		results.meta.Set(meta)
	})
	return results
}

func (w *workbench) openEditorInSplit(root *workspace.Folder, path string, open editorOpening, splitRight bool) {
	if !splitRight {
		w.openEditor(root, path, open)
		return
	}
	from := w.group.Get()
	if from == nil || len(from.tabs.Get()) == 0 {
		w.openEditor(root, path, open)
		return
	}
	if opposite := w.oppositeGroup(from); opposite != nil {
		w.setActiveEditorGroup(opposite)
		w.openEditor(root, path, open)
		return
	}
	to := w.newEditorGroup()
	next := w.editorLayout.Get().replace(from, &editorLayout{
		axis:   base.Horizontal,
		sizes:  core.NewSignal(w.cx, [2]core.Points{}),
		first:  &editorLayout{group: from},
		second: &editorLayout{group: to},
	})
	w.setActiveEditorLayout(next)
	w.setActiveEditorGroup(to)
	w.openEditor(root, path, open)
}

func (w *workbench) chooseSearchResult(search *actionSearch) {
	if search.chosen == "" {
		return
	}
	if pageID, ok := strings.CutPrefix(search.chosen, "setting:"); ok {
		w.showSettingsPage(pageID)
		return
	}
	if strings.HasPrefix(search.chosen, "endpoint:") {
		if ep, ok := search.endpoints[search.chosen]; ok && ep.File != "" &&
			search.project != nil && search.project == w.project.Get() {
			pos := editor.Position{Line: max(0, ep.Line), Column: max(0, ep.Column)}
			w.openEditorInSplit(search.project.root, ep.File, editorOpening{position: &pos}, search.splitRight)
		}
		return
	}
	if path, position, ok := searchExternalPosition(search.chosen); ok {
		if search.project != nil && search.project == w.project.Get() {
			w.openEditorInSplit(search.project.root, path, editorOpening{position: &position, externalReadOnly: true}, search.splitRight)
		}
		return
	}
	if path, position, ok := searchPosition(search.chosen); ok {
		if search.project != nil && search.project == w.project.Get() {
			w.openEditorInSplit(search.project.root, path, editorOpening{position: &position}, search.splitRight)
		}
		return
	}
	if value, ok := strings.CutPrefix(search.chosen, "loc:"); ok {
		i, err := strconv.Atoi(value)
		if err == nil && i >= 0 && i < len(search.locations) && search.project == w.project.Get() {
			w.openSourceLocation(search.project, search.locations[i])
		}
		return
	}
	if absPath, ok := strings.CutPrefix(search.chosen, "extfile:"); ok {
		if tree := search.project; tree != nil && tree == w.project.Get() {
			_, position := parseFileQuery(search.query, tree.root.Path)
			w.openEditorInSplit(tree.root, absPath, editorOpening{position: position, externalReadOnly: true}, search.splitRight)
		}
		return
	}
	for _, prefix := range []string{"file:", "dir:"} {
		path, ok := strings.CutPrefix(search.chosen, prefix)
		if !ok {
			continue
		}
		if tree := search.project; tree != nil && tree == w.project.Get() {
			if prefix == "dir:" {
				tree.revealDirectory(path)
			} else {
				_, position := parseFileQuery(search.query, tree.root.Path)
				w.openEditorInSplit(tree.root, path, editorOpening{position: position}, search.splitRight)
			}
		}
		return
	}
	if w.runAction(search.chosen) {
		w.rememberRecent(w.recentActions, search.chosen, 12)
	}
}
