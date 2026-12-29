package workbench

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nativeidea-dev/nativeidea/internal/gols"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type actionSearch struct {
	invoker          *core.Ref
	pane             string
	chosen           string
	splitRight       bool
	composing        bool
	mode             *core.Signal[searchScope]
	project          *projectTree
	query            string
	title            string
	locations        []gols.Location
	endpoints        map[string]workspace.Endpoint
	toggleNonProject func()
}

type searchScope uint8

const (
	actionsScope searchScope = iota
	filesScope
	allScope
	locationsScope
	classesScope
	symbolsScope
	textScope
	endpointsScope
	bookmarksScope
	recentFilesScope
	recentLocationsScope
)

var seTabOrder = []searchScope{allScope, classesScope, filesScope, symbolsScope, actionsScope, textScope, endpointsScope}

func navigationPickerTitle(tr locales.Messages, mode searchScope) string {
	switch mode {
	case bookmarksScope:
		return tr.Bookmarks()
	case recentFilesScope:
		return tr.RecentFiles()
	case recentLocationsScope:
		return tr.RecentLocations()
	default:
		return ""
	}
}

func (w *workbench) showFindAction() {
	w.showSearch(actionsScope)
}

func (w *workbench) showSearch(mode searchScope) {
	if w.actionSearch != nil {
		if w.openDialog.Get() == findActionID && w.actionSearch.toggleNonProject != nil &&
			mode == allScope && !w.actionSearch.composing {
			w.actionSearch.toggleNonProject()
		}
		return
	}
	w.actionSearch = &actionSearch{
		invoker: core.FocusedRef(w.cx), pane: w.pane.Get(), project: w.project.Get(),
		mode: core.NewSignal(w.cx, mode),
	}
	w.openDialog.Set(findActionID)
}

func (w *workbench) dismissFindAction(id string) {
	if w.openDialog.Get() != findActionID {
		return
	}
	w.actionSearch.chosen = id
	w.openDialog.Set("")
}

func (w *workbench) recordSearchHistory(mode searchScope, query string) {
	q := strings.TrimSpace(query)
	if q == "" {
		return
	}
	if w.seHistory == nil {
		w.seHistory = make(map[searchScope][]string)
	}
	old := w.seHistory[mode]
	next := make([]string, 0, min(len(old)+1, 20))
	next = append(next, q)
	for _, entry := range old {
		if entry != q && len(next) < 20 {
			next = append(next, entry)
		}
	}
	w.seHistory[mode] = next
}

func (w *workbench) searchHistoryFor(mode searchScope) []string {
	if w.seHistory == nil {
		return nil
	}
	return w.seHistory[mode]
}

func (w *workbench) actionDialog(cx *core.Scope) core.Node {
	return base.Dialog{Animation: core.ModalNone, TestID: "find-action", LabelFunc: func() string {
		if search := w.actionSearch; search != nil {
			if title := navigationPickerTitle(locales.For(cx), search.mode.Get()); title != "" {
				return title
			}
			switch search.mode.Get() {
			case locationsScope:
				if search.title != "" {
					return search.title
				}
				return locales.GoDeclaration(cx)
			case actionsScope:
			default:
				return locales.SearchEverywhere(cx)
			}
		}
		return locales.FindAction(cx)
	},
		Open: func() bool { return w.openDialog.Get() == findActionID }, OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				w.dismissFindAction("")
			}
		},
		// Wait for the host to remove the modal before restoring focus or
		// running an action that presents another native panel.
		OnClose: func() {
			search := w.actionSearch
			if search == nil {
				return
			}
			w.actionSearch = nil
			// Native focus arrives after dispatch. Apply the invoker's
			// pane now so a focus-sensitive action gets its original context.
			w.pane.Set(search.pane)
			if search.chosen == "" {
				if search.invoker != nil {
					if _, mounted := search.invoker.Frame(); mounted {
						search.invoker.Focus()
						return
					}
				}
				w.focusActiveEditor()
				return
			}
			beforeRequest := w.request
			beforeActive := w.active.Get()
			beforeGroup := w.group.Get()
			beforeDialog := w.openDialog.Get()
			beforeSettings := w.settings
			w.chooseSearchResult(search)
			if w.request == beforeRequest && w.active.Get() == beforeActive && w.group.Get() == beforeGroup &&
				w.openDialog.Get() == beforeDialog && w.settings == beforeSettings {
				if search.invoker != nil {
					if _, mounted := search.invoker.Frame(); mounted {
						search.invoker.Focus()
					}
				}
			}
		},
		// A composing field releases the command's Escape binding. Back can
		// then reach the modal itself, so this route also yields to the IME.
		NoCloseOnEscape: true, OnCancel: func() {
			if search := w.actionSearch; search != nil && !search.composing {
				w.dismissFindAction("")
			}
		},
		LayerStyle:     core.Style{JustifyContent: core.JustifyStart, AlignItems: core.AlignCenter},
		BackdropTestID: "find-action.backdrop", BackdropStyle: core.Style{Background: core.Transparent},
		PopupStyle: core.Style{BorderWidth: 1, CornerRadius: 10, Overflow: core.Hidden},
		PopupStyleFunc: func() core.Style {
			p := cx.Palette()
			size := cx.Env().Window()
			top := max(w.metrics().header, size.Height*.09)
			width := max(0, min(700, size.Width-24))
			return core.Style{
				Width:       core.Pt(width),
				MaxWidth:    core.Pt(max(0, size.Width-24)),
				MaxHeight:   core.Pt(max(0, min(600, size.Height*.82, size.Height-top-12))),
				Margin:      core.Edges{Top: top},
				Background:  p.Colors["popup"],
				BorderColor: p.Colors["popupBorder"],
				Shadows:     dialogShadows(p),
			}
		},
		Children: []core.Node{withPopupMenu(w.actionPicker)},
	}
}

func (w *workbench) actionResults(tr locales.Messages, query string, includeDisabled bool, groupAll bool) ([]base.CommandItem, map[string]seItemMeta) {
	en := locales.In("en")
	pane := w.pane.Get()
	if w.actionSearch != nil {
		pane = w.actionSearch.pane
	}
	trimmed := strings.TrimSpace(query)
	meta := make(map[string]seItemMeta, 64)

	buildItem := func(a workbenchAction, group string, indices []int) (base.CommandItem, seItemMeta, bool) {
		if a.mouseSelection {
			return base.CommandItem{}, seItemMeta{}, false
		}
		reason := a.unavailable(tr, pane)
		if reason != "" && !includeDisabled {
			return base.CommandItem{}, seItemMeta{}, false
		}
		menu := a.menu(tr)
		detail := menu
		if reason != "" {
			detail = reason
		}
		label := a.label(tr)
		keywords := append([]string{a.id, menu, a.label(en)}, a.keywords...)
		isToggle := a.checked != nil && !a.radio && reason == ""
		footer := label
		if menu != "" {
			footer = menu + " | " + label
		}
		if reason != "" {
			footer = reason
		}
		item := base.CommandItem{
			ID:          a.id,
			Label:       label,
			Description: detail,
			Group:       group,
			Shortcut:    w.primaryShortcut(a),
			Checked:     a.checked != nil && a.checked(),
			Disabled:    reason != "",
			Keywords:    keywords,
		}
		m := seItemMeta{
			indices:    indices,
			footerInfo: footer,
			isToggle:   isToggle,
			actionID:   a.id,
		}
		return item, m, true
	}

	if trimmed == "" {
		var recent []base.CommandItem
		for _, id := range w.recentActions.Get() {
			for _, a := range w.actions {
				if a.id == id {
					if item, m, ok := buildItem(a, tr.RecentActions(), nil); ok {
						recent = append(recent, item)
						meta[item.ID] = m
					}
					break
				}
			}
		}
		return recent, meta
	}

	type scoredAction struct {
		item  base.CommandItem
		meta  seItemMeta
		score int
		order int
	}
	var scored []scoredAction
	group := ""
	if groupAll {
		group = tr.Actions()
	}
	recentRank := make(map[string]int, len(w.recentActions.Get()))
	for i, id := range w.recentActions.Get() {
		recentRank[id] = i
	}
	for idx, a := range w.actions {
		if a.mouseSelection {
			continue
		}
		reason := a.unavailable(tr, pane)
		if reason != "" && !includeDisabled {
			continue
		}
		label := a.label(tr)
		enLabel := a.label(en)
		menu := a.menu(tr)
		bestScore := -1 << 28
		var bestIndices []int
		matched := false
		if s, ind, ok := seMatchWordAligned(label, trimmed); ok {
			bestScore, bestIndices, matched = s+400, ind, true
		} else if enLabel != label {
			if s, _, ok := seMatchWordAligned(enLabel, trimmed); ok {
				bestScore, matched = s+350, true
			}
		}
		if !matched {
			for _, extra := range append([]string{a.id, menu}, a.keywords...) {
				if extra == "" {
					continue
				}
				if s, _, ok := seMatchWordAligned(extra, trimmed); ok {
					if s > bestScore {
						bestScore = s
						matched = true
					}
				}
			}
		}
		if !matched {
			continue
		}
		if reason != "" {
			bestScore -= 300
		}
		if r, ok := recentRank[a.id]; ok {
			bestScore += max(10, 50-r*4)
		}
		item, m, ok := buildItem(a, group, bestIndices)
		if !ok {
			continue
		}
		scored = append(scored, scoredAction{item: item, meta: m, score: bestScore, order: idx})
	}
	slices.SortStableFunc(scored, func(a, b scoredAction) int {
		if a.score != b.score {
			if a.score > b.score {
				return -1
			}
			return 1
		}
		if a.order < b.order {
			return -1
		}
		return 1
	})
	limit := len(scored)
	if groupAll && limit > 12 {
		limit = 12
	}
	out := make([]base.CommandItem, 0, limit)
	for _, s := range scored[:limit] {
		out = append(out, s.item)
		meta[s.item.ID] = s.meta
	}
	return out, meta
}

func (w *workbench) settingsSearchResults(tr locales.Messages, query string, hasProject bool, limit int, dark bool) ([]base.CommandItem, map[string]seItemMeta) {
	q := strings.TrimSpace(query)
	catalog := w.seSettingsCatalog(tr, hasProject)
	type scoredSetting struct {
		entry   seSettingsEntry
		score   int
		indices []int
	}
	var found []scoredSetting
	for _, entry := range catalog {
		if q == "" {
			found = append(found, scoredSetting{entry: entry, score: 0})
			continue
		}
		bestScore := -1 << 28
		var bestIdx []int
		matched := false
		if s, ind, ok := seMatchWordAligned(entry.title, q); ok {
			bestScore, bestIdx, matched = s+300, ind, true
		} else if entry.enTitle != entry.title {
			if s, _, ok := seMatchWordAligned(entry.enTitle, q); ok {
				bestScore, matched = s+260, true
			}
		}
		if !matched {
			if s, _, ok := seMatchWordAligned(entry.path, q); ok {
				bestScore, matched = s+50, true
			}
		}
		if !matched {
			for _, kw := range entry.keywords {
				if s, _, ok := seMatchWordAligned(kw, q); ok {
					if s > bestScore {
						bestScore, matched = s, true
					}
				}
			}
		}
		if matched {
			found = append(found, scoredSetting{entry: entry, score: bestScore, indices: bestIdx})
		}
	}
	slices.SortStableFunc(found, func(a, b scoredSetting) int {
		if a.score != b.score {
			if a.score > b.score {
				return -1
			}
			return 1
		}
		return strings.Compare(a.entry.title, b.entry.title)
	})
	if limit > 0 && len(found) > limit {
		found = found[:limit]
	}
	items := make([]base.CommandItem, 0, len(found))
	meta := make(map[string]seItemMeta, len(found))
	settingsIcon := icons.Settings.SVG(dark, 16)
	for _, f := range found {
		id := "setting:" + f.entry.pageID
		desc := tr.Settings()
		footer := tr.Settings() + " | " + f.entry.title
		if f.entry.path != "" {
			desc = tr.Settings() + ": " + f.entry.path
			footer = tr.Settings() + " | " + f.entry.path + " | " + f.entry.title
		}
		items = append(items, base.CommandItem{
			ID:          id,
			Label:       f.entry.title,
			Description: desc,
			Group:       tr.Settings(),
			Icon:        settingsIcon,
		})
		meta[id] = seItemMeta{
			indices:    f.indices,
			footerInfo: footer,
			isSetting:  true,
		}
	}
	return items, meta
}

func (w *workbench) slashCommandResults(tr locales.Messages, parsed seParsedSlash, hasProject bool, dark bool) ([]base.CommandItem, map[string]seItemMeta) {
	items := make([]base.CommandItem, 0, 16)
	meta := make(map[string]seItemMeta, 16)
	searchIcon := icons.Search.SVG(dark, 16)
	if hasProject {
		for _, cmd := range seSlashCommands(tr) {
			if parsed.prefix == "" || strings.HasPrefix(strings.TrimPrefix(cmd.name, "/"), parsed.prefix) {
				id := "slash:" + strconv.Itoa(int(cmd.tab))
				items = append(items, base.CommandItem{
					ID:          id,
					Label:       cmd.name,
					Description: cmd.label,
					Group:       tr.SearchEverywhereSlashCommands(),
					Icon:        searchIcon,
				})
				meta[id] = seItemMeta{
					footerInfo: cmd.name + " — " + cmd.label,
					isSlash:    true,
					slashTab:   cmd.tab,
				}
			}
		}
	}
	// Match settings pages for /editor, /theme, /plugins, etc.
	settingLimit := 8
	if parsed.prefix == "" {
		// Show popular quick settings pages on bare "/".
		quickIDs := []string{"editor", appearanceSettingsPage, fileIconThemesPage, keymapSettingsPage, terminalSettingsPage}
		catalog := w.seSettingsCatalog(tr, hasProject)
		byID := make(map[string]seSettingsEntry, len(catalog))
		for _, e := range catalog {
			byID[e.pageID] = e
		}
		settingsIcon := icons.Settings.SVG(dark, 16)
		for _, pid := range quickIDs {
			entry, ok := byID[pid]
			if !ok {
				continue
			}
			id := "setting:" + entry.pageID
			desc := tr.Settings()
			if entry.path != "" {
				desc = tr.Settings() + ": " + entry.path
			}
			items = append(items, base.CommandItem{
				ID:          id,
				Label:       entry.title,
				Description: desc,
				Group:       tr.Settings(),
				Icon:        settingsIcon,
			})
			meta[id] = seItemMeta{
				footerInfo: tr.Settings() + " | " + entry.title,
				isSetting:  true,
			}
		}
		return items, meta
	}
	sItems, sMeta := w.settingsSearchResults(tr, parsed.prefix, hasProject, settingLimit, dark)
	items = append(items, sItems...)
	for k, v := range sMeta {
		meta[k] = v
	}
	return items, meta
}

func (w *workbench) actionPicker(cx *core.Scope) core.Node {
	w.externalTools.Get()
	if w.plugins != nil {
		w.plugins.revision.Get()
	}
	search := w.actionSearch
	if search == nil {
		return nil
	}
	tr := locales.For(cx)
	fixed := search.mode.GetUntracked() == locationsScope || navigationPickerTitle(tr, search.mode.GetUntracked()) != ""

	query := core.NewSignal(cx, "")
	includeDisabled := core.NewSignal(cx, false)
	includeNonProject := core.NewSignal(cx, false)
	fileSet := core.NewSignal(cx, seFileSetAll)
	fileTypeFilter := core.NewSignal(cx, "")
	symbolKindFilter := core.NewSignal(cx, "")
	textCase := core.NewSignal(cx, w.seTextCase)
	textWords := core.NewSignal(cx, w.seTextWords)
	textRegex := core.NewSignal(cx, w.seTextRegex)
	textMask := core.NewSignal(cx, w.seTextMask)
	previewOpen := core.NewSignal(cx, w.sePreview && !fixed && search.project != nil)
	changedOnly := core.NewSignal(cx, false)
	highlightedID := core.NewSignal(cx, "")
	toggleTick := core.NewSignal(cx, 0)

	// Persist text/preview preferences back onto workbench.
	cx.Effect(func() {
		w.seTextCase = textCase.Get()
		w.seTextWords = textWords.Get()
		w.seTextRegex = textRegex.Get()
		w.seTextMask = textMask.Get()
		if !fixed {
			w.sePreview = previewOpen.Get()
		}
	})

	// Wire Double Shift re-press to toggle Include non-project items (or Include disabled actions on Actions tab).
	if !fixed {
		search.toggleNonProject = func() {
			if search.mode.GetUntracked() == actionsScope {
				includeDisabled.Set(!includeDisabled.GetUntracked())
			} else {
				includeNonProject.Set(!includeNonProject.GetUntracked())
			}
		}
	}

	// History browsing state per picker session.
	historyPos := -1
	historyDraft := ""

	ref := new(base.CommandRef)
	historyBtnRef := new(core.Ref)
	scopeBtnRef := new(core.Ref)
	filterBtnRef := new(core.Ref)

	setQueryText := func(next string) {
		historyPos = -1
		if !fixed && search.project != nil {
			if parsed, ok := parseSlashQuery(next); ok && parsed.switchTab {
				search.mode.Set(parsed.tab)
				query.Set(parsed.rest)
				ref.Focus()
				return
			}
		}
		query.Set(next)
	}

	browseHistory := func(dir int) {
		h := w.searchHistoryFor(search.mode.GetUntracked())
		if len(h) == 0 {
			return
		}
		nextPos := historyPos + dir
		if nextPos < -1 {
			nextPos = -1
		}
		if nextPos >= len(h) {
			nextPos = len(h) - 1
		}
		if nextPos == historyPos {
			return
		}
		if historyPos < 0 {
			historyDraft = query.GetUntracked()
		}
		historyPos = nextPos
		if historyPos < 0 {
			query.Set(historyDraft)
		} else {
			query.Set(h[historyPos])
		}
	}

	// P2-4: Keep search.project synced whenever the active project switches in
	// the same window so navigation/open-result actions always target the current project.
	cx.Effect(func() {
		search.project = w.project.Get()
	})

	files := w.fileSearch(cx, search, query, includeNonProject, fileSet, fileTypeFilter)
	symbols := w.goSymbolSearch(cx, search, query, includeNonProject, fileSet, symbolKindFilter)
	text := w.everywhereTextSearch(cx, search, query, textCase, textWords, textRegex, textMask, includeNonProject, fileSet)
	endpoints := w.endpointsSearch(cx, search, query)

	type combinedResults struct {
		items []base.CommandItem
		meta  map[string]seItemMeta
	}

	combined := core.NewMemoFunc(cx, func() combinedResults {
		_ = toggleTick.Get()
		mode := search.mode.Get()
		q := query.Get()
		dark := cx.Dark()
		hasProject := w.project.Get() != nil

		merge := func(dst *[]base.CommandItem, dstMeta map[string]seItemMeta, items []base.CommandItem, meta map[string]seItemMeta, seen map[string]bool) {
			for _, it := range items {
				if seen[it.ID] {
					continue
				}
				seen[it.ID] = true
				*dst = append(*dst, it)
				if m, ok := meta[it.ID]; ok {
					dstMeta[it.ID] = m
				}
			}
		}

		switch mode {
		case bookmarksScope, recentFilesScope, recentLocationsScope:
			items := w.navigationResults(search, q, changedOnly.Get())
			meta := make(map[string]seItemMeta, len(items))
			for _, it := range items {
				_, ind, _ := seMatch(it.Label, q)
				m := seItemMeta{indices: ind, footerInfo: it.Description}
				if p, pos, ok := searchPosition(it.ID); ok {
					m.previewPath, m.previewDisplay, m.previewLine, m.previewCol, m.canSplit = p, filepath.ToSlash(p), pos.Line, pos.Column, true
					if m.footerInfo == "" {
						m.footerInfo = filepath.ToSlash(p)
					}
				}
				meta[it.ID] = m
			}
			return combinedResults{items: items, meta: meta}

		case locationsScope:
			items := make([]base.CommandItem, 0, len(search.locations))
			meta := make(map[string]seItemMeta, len(search.locations))
			for i, at := range search.locations {
				id := "loc:" + strconv.Itoa(i)
				desc := filepath.ToSlash(at.Path) + ":" + displayPosition(baseeditor.Position(at.Start))
				items = append(items, base.CommandItem{ID: id, Label: filepath.Base(at.Path), Description: desc})
				meta[id] = seItemMeta{footerInfo: desc, previewPath: at.Path, previewDisplay: filepath.ToSlash(at.Path), previewLine: at.Start.Line, previewCol: at.Start.Column, canSplit: true}
			}
			return combinedResults{items: base.FilterCommands(items, q), meta: meta}

		case filesScope:
			return combinedResults{items: files.items.Get(), meta: files.meta.Get()}

		case classesScope, symbolsScope:
			return combinedResults{items: symbols.items.Get(), meta: symbols.meta.Get()}

		case textScope:
			return combinedResults{items: text.items.Get(), meta: text.meta.Get()}

		case endpointsScope:
			return combinedResults{items: endpoints.items.Get(), meta: endpoints.meta.Get()}

		case allScope:
			if parsed, isSlash := parseSlashQuery(q); isSlash {
				sItems, sMeta := w.slashCommandResults(tr, parsed, hasProject, dark)
				var items []base.CommandItem
				meta := make(map[string]seItemMeta, len(sItems)+8)
				seen := make(map[string]bool, len(sItems)+8)
				merge(&items, meta, sItems, sMeta, seen)
				if hasProject {
					merge(&items, meta, endpoints.items.Get(), endpoints.meta.Get(), seen)
				}
				return combinedResults{items: items, meta: meta}
			}
			var items []base.CommandItem
			meta := make(map[string]seItemMeta, 64)
			seen := make(map[string]bool, 64)
			if strings.TrimSpace(q) == "" {
				// Empty query: Recent Files + Recent Actions (with clear section headers).
				merge(&items, meta, files.items.Get(), files.meta.Get(), seen)
				aItems, aMeta := w.actionResults(tr, "", includeDisabled.Get(), true)
				merge(&items, meta, aItems, aMeta, seen)
				return combinedResults{items: items, meta: meta}
			}
			// Grouped section order: Classes -> Files -> Symbols -> Endpoints -> Actions -> Settings -> Text
			symItems, symMeta := symbols.items.Get(), symbols.meta.Get()
			var classItems, nonClassItems []base.CommandItem
			for _, it := range symItems {
				if it.Group == tr.ClassesSearchScope() {
					classItems = append(classItems, it)
				} else {
					nonClassItems = append(nonClassItems, it)
				}
			}
			merge(&items, meta, classItems, symMeta, seen)
			merge(&items, meta, files.items.Get(), files.meta.Get(), seen)
			merge(&items, meta, nonClassItems, symMeta, seen)
			if hasProject {
				merge(&items, meta, endpoints.items.Get(), endpoints.meta.Get(), seen)
			}
			aItems, aMeta := w.actionResults(tr, q, includeDisabled.Get(), true)
			merge(&items, meta, aItems, aMeta, seen)
			sItems, sMeta := w.settingsSearchResults(tr, q, hasProject, 6, dark)
			merge(&items, meta, sItems, sMeta, seen)
			merge(&items, meta, text.items.Get(), text.meta.Get(), seen)
			return combinedResults{items: items, meta: meta}

		default: // actionsScope
			if parsed, isSlash := parseSlashQuery(q); isSlash {
				items, meta := w.slashCommandResults(tr, parsed, hasProject, dark)
				return combinedResults{items: items, meta: meta}
			}
			aItems, aMeta := w.actionResults(tr, q, includeDisabled.Get(), false)
			if strings.TrimSpace(q) == "" || !hasProject {
				return combinedResults{items: aItems, meta: aMeta}
			}
			items := slices.Clone(aItems)
			meta := make(map[string]seItemMeta, len(aMeta)+8)
			for k, v := range aMeta {
				meta[k] = v
			}
			sItems, sMeta := w.settingsSearchResults(tr, q, hasProject, 8, dark)
			for _, it := range sItems {
				items = append(items, it)
				meta[it.ID] = sMeta[it.ID]
			}
			return combinedResults{items: items, meta: meta}
		}
	}, nil)

	results := core.NewMemoFunc(cx, func() []base.CommandItem { return combined.Get().items }, nil)

	activeMeta := func() (seItemMeta, bool) {
		id := highlightedID.Get()
		c := combined.Get()
		if id != "" {
			if m, ok := c.meta[id]; ok {
				return m, true
			}
		}
		if len(c.items) > 0 {
			if m, ok := c.meta[c.items[0].ID]; ok {
				return m, true
			}
		}
		return seItemMeta{}, false
	}

	activeID := func() string {
		id := highlightedID.Get()
		c := combined.Get()
		if id != "" {
			for _, it := range c.items {
				if it.ID == id {
					return id
				}
			}
		}
		if len(c.items) > 0 {
			return c.items[0].ID
		}
		return ""
	}

	activateItem := func(id string, splitRight bool) {
		if id == "" {
			return
		}
		if m, ok := combined.Get().meta[id]; ok && m.isSlash {
			search.mode.Set(m.slashTab)
			query.Set("")
			ref.Focus()
			return
		}
		q := query.GetUntracked()
		w.recordSearchHistory(search.mode.GetUntracked(), q)
		search.query = q
		search.splitRight = splitRight
		w.dismissFindAction(id)
	}

	openInFindWindow := func() {
		tree := search.project
		if tree == nil {
			return
		}
		q := query.GetUntracked()
		c, wd, rx, mk, fs := textCase.GetUntracked(), textWords.GetUntracked(), textRegex.GetUntracked(), textMask.GetUntracked(), fileSet.GetUntracked()
		w.dismissFindAction("")
		w.cx.Post(func() {
			w.openSearchEverywhereInFindToolWindow(tree, q, c, wd, rx, mk, fs)
		})
	}

	cycleTab := func(dir int) {
		if fixed || search.project == nil {
			return
		}
		cur := search.mode.GetUntracked()
		idx := slices.Index(seTabOrder, cur)
		if idx < 0 {
			idx = 0
		}
		next := seTabOrder[(idx+dir+len(seTabOrder))%len(seTabOrder)]
		historyPos = -1
		search.mode.Set(next)
		ref.Focus()
	}

	// Keyboard bindings while Search Everywhere is open.
	cx.Effect(func() {
		key := func(chord string, run func()) {
			cx.OnKeyWith(chord, core.KeyOptions{When: core.KeyAlways}, func() {
				if search.composing {
					return
				}
				run()
			})
		}
		if !fixed && search.project != nil {
			key("tab", func() { cycleTab(1) })
			key("shift+tab", func() { cycleTab(-1) })
			key("mod+enter", openInFindWindow)
		}
		key("shift+enter", func() {
			if id := activeID(); id != "" {
				if m, ok := combined.Get().meta[id]; ok && m.canSplit {
					activateItem(id, true)
					return
				}
				activateItem(id, false)
			}
		})
		key("alt+up", func() { browseHistory(1) })
		key("alt+down", func() { browseHistory(-1) })
		if search.mode.Get() == textScope {
			key("alt+c", func() { textCase.Set(!textCase.GetUntracked()) })
			key("alt+w", func() { textWords.Set(!textWords.GetUntracked()) })
			key("alt+x", func() { textRegex.Set(!textRegex.GetUntracked()) })
		}
	})

	scopeButton := func(mode searchScope, label string) core.Node {
		selected := func() bool { return search.mode.Get() == mode }
		return base.Button{Role: core.RoleTab, Label: label, Selected: selected, OnPress: func(core.PressEvent) {
			historyPos = -1
			search.mode.Set(mode)
			ref.Focus()
		}, Style: center.Merge(core.Style{Height: core.Pt(26), CornerRadius: 4, BorderWidth: 1, Padding: core.Symmetric(0, 9), FlexShrink: core.NoShrink}),
			StyleFunc: func() core.Style {
				p := cx.Palette()
				s := hoverStyle(cx)
				s.Color = p.Text
				s.BorderColor = core.Transparent
				if selected() {
					s.Color = p.Colors["strong"]
					s.Background, s.BorderColor = p.Colors["tabFill"], p.Colors["tabEdge"]
				}
				return s
			}, Children: []core.Node{core.Text{Content: label, MaxLines: 1, StyleFunc: func() core.Style {
				s := w.textStyle(bodySize)
				if selected() {
					s.FontWeight = ui.Medium
				}
				return s
			}}}}
	}

	var scopes []core.Node
	if search.project != nil && !fixed {
		// Tab order: All, Classes, Files, Symbols, Actions, Text, Endpoints.
		scopes = append(scopes,
			scopeButton(allScope, tr.AllSearchScopes()),
			scopeButton(classesScope, tr.ClassesSearchScope()),
			scopeButton(filesScope, tr.FilesSearchScope()),
			scopeButton(symbolsScope, tr.SymbolsSearchScope()),
			scopeButton(actionsScope, tr.Actions()),
			scopeButton(textScope, tr.TextSearchScope()),
			scopeButton(endpointsScope, tr.Endpoints()),
		)
	} else if !fixed {
		scopes = append(scopes, scopeButton(actionsScope, tr.Actions()))
	}

	var headerLeft core.Node
	if fixed {
		headerLeft = core.View{Style: row.Merge(fill).Merge(core.Style{Padding: core.Edges{Left: 4}}), Children: []core.Node{
			core.Text{TestID: "find-action.title", ContentFunc: func() string {
				if title := navigationPickerTitle(locales.For(cx), search.mode.Get()); title != "" {
					return title
				}
				return locales.GoDeclaration(cx)
			}, MaxLines: 1, Style: core.Style{FontWeight: ui.Semibold}, StyleFunc: func() core.Style {
				return w.textStyle(bodySize).Merge(core.Style{Color: role(cx, "strong")()})
			}},
		}}
	} else {
		headerLeft = core.Scroll{Horizontal: true, HideIndicator: true, Style: fill.Merge(core.Style{Height: core.Pt(30)}), Children: []core.Node{
			core.View{Role: core.RoleTabList, Label: tr.SearchScope(), Style: row.Merge(core.Style{Gap: 2}), Children: scopes},
		}}
	}

	headerToggleBtn := func(id string, label string, glyph icons.Name, active func() bool, btnRef *core.Ref, run func()) core.Node {
		return base.Button{
			Ref:      btnRef,
			TestID:   id,
			Label:    label,
			Selected: active,
			NoFocus:  true,
			OnPress:  func(core.PressEvent) { run(); ref.Focus() },
			Style:    center.Merge(core.Style{Width: core.Pt(24), Height: core.Pt(24), CornerRadius: 4, BorderWidth: 1, FlexShrink: core.NoShrink}),
			StyleFunc: func() core.Style {
				p := cx.Palette()
				s := hoverStyle(cx)
				s.BorderColor = core.Transparent
				s.Color = p.Colors["icon"]
				if active != nil && active() {
					s.Background, s.BorderColor, s.Color = p.Colors["tabFill"], p.Colors["tabEdge"], p.Colors["strong"]
				}
				return s
			},
			Children: []core.Node{icons.View(glyph, 15, nil)},
		}
	}

	isFilterActive := func() bool {
		switch search.mode.Get() {
		case filesScope:
			return fileTypeFilter.Get() != ""
		case classesScope, symbolsScope:
			return symbolKindFilter.Get() != ""
		case textScope:
			return strings.TrimSpace(textMask.Get()) != ""
		default:
			return false
		}
	}

	openFilterMenu := func() {
		mode := search.mode.GetUntracked()
		var items []desktop.MenuItem
		switch mode {
		case filesScope:
			cur := fileTypeFilter.GetUntracked()
			opts := []struct{ key, label string }{
				{"", tr.SearchEverywhereFilterAll()},
				{"go", "Go"},
				{"python", "Python"},
				{"js", "JavaScript / TypeScript"},
				{"jvm", "Java / Kotlin"},
				{"rust", "Rust"},
				{"cpp", "C / C++"},
				{"docs", "Markdown / Text"},
				{"config", "JSON / YAML / TOML"},
			}
			for _, o := range opts {
				k := o.key
				items = append(items, desktop.MenuItem{
					Label: o.label, Checkable: true, Checked: cur == k,
					OnSelect: func() { fileTypeFilter.Set(k); ref.Focus() },
				})
			}
		case classesScope, symbolsScope:
			cur := symbolKindFilter.GetUntracked()
			opts := []struct{ key, label string }{
				{"", tr.SearchEverywhereFilterAll()},
				{"types", tr.SearchEverywhereFilterTypes()},
				{"functions", tr.SearchEverywhereFilterFunctions()},
				{"fields", tr.SearchEverywhereFilterFields()},
			}
			for _, o := range opts {
				k := o.key
				items = append(items, desktop.MenuItem{
					Label: o.label, Checkable: true, Checked: cur == k,
					OnSelect: func() { symbolKindFilter.Set(k); ref.Focus() },
				})
			}
		case textScope:
			cur := strings.TrimSpace(textMask.GetUntracked())
			masks := []string{"", "*.go", "*.py", "*.ts,*.tsx", "*.js,*.jsx", "*.java", "*.rs", "*.md"}
			for _, mk := range masks {
				m := mk
				lbl := m
				if lbl == "" {
					lbl = tr.SearchEverywhereFilterAll()
				}
				items = append(items, desktop.MenuItem{
					Label: lbl, Checkable: true, Checked: cur == m,
					OnSelect: func() { textMask.Set(m); ref.Focus() },
				})
			}
		}
		if len(items) > 0 {
			fieldMenu(cx, filterBtnRef, items)
		}
	}

	scopeLabel := func() string {
		if includeNonProject.Get() {
			return tr.SearchEverywhereAllPlaces()
		}
		switch fileSet.Get() {
		case seFileSetProduction:
			return tr.SearchProductionFiles()
		case seFileSetTest:
			return tr.SearchTestFiles()
		default:
			return tr.SearchProjectFiles()
		}
	}

	openScopeMenu := func() {
		nonProj := includeNonProject.GetUntracked()
		fs := fileSet.GetUntracked()
		items := []desktop.MenuItem{
			{Label: tr.SearchEverywhereAllPlaces(), Checkable: true, Checked: nonProj,
				OnSelect: func() { includeNonProject.Set(true); ref.Focus() }},
			{Label: tr.SearchProjectFiles(), Checkable: true, Checked: !nonProj && fs == seFileSetAll,
				OnSelect: func() { includeNonProject.Set(false); fileSet.Set(seFileSetAll); ref.Focus() }},
			{Label: tr.SearchProductionFiles(), Checkable: true, Checked: !nonProj && fs == seFileSetProduction,
				OnSelect: func() { includeNonProject.Set(false); fileSet.Set(seFileSetProduction); ref.Focus() }},
			{Label: tr.SearchTestFiles(), Checkable: true, Checked: !nonProj && fs == seFileSetTest,
				OnSelect: func() { includeNonProject.Set(false); fileSet.Set(seFileSetTest); ref.Focus() }},
		}
		fieldMenu(cx, scopeBtnRef, items)
	}

	header := core.View{Style: row.Merge(core.Style{Height: core.Pt(44), Padding: core.Symmetric(0, 8), Gap: 6, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{Background: p.Background, Shadows: []core.BoxShadow{ui.Inner(0, -1, 0, p.Colors["popupBorder"])}}
		},
		Children: []core.Node{
			headerLeft,
			// Right-side filter controls.
			core.Show{When: func() bool { return !fixed && search.mode.Get() == allScope }, Then: func(*core.Scope) core.Node {
				return ui.Checkbox{TestID: "find-action.includeNonProject", Text: tr.SearchEverywhereIncludeNonProject(),
					Checked: includeNonProject.Get, OnChange: func(on bool) { includeNonProject.Set(on); ref.Focus() }}
			}},
			core.Show{When: func() bool { return !fixed && search.mode.Get() == actionsScope }, Then: func(*core.Scope) core.Node {
				return ui.Checkbox{TestID: "find-action.includeDisabled", Text: tr.IncludeDisabled(), Checked: includeDisabled.Get,
					OnChange: func(on bool) { includeDisabled.Set(on); ref.Focus() }}
			}},
			core.Show{When: func() bool {
				if fixed || search.project == nil {
					return false
				}
				m := search.mode.Get()
				return m == classesScope || m == filesScope || m == symbolsScope || m == textScope
			}, Then: func(*core.Scope) core.Node {
				return base.Button{
					Ref: scopeBtnRef, TestID: "find-action.scope", LabelFunc: scopeLabel, NoFocus: true,
					OnPress: func(core.PressEvent) { openScopeMenu() },
					Style:   row.Merge(core.Style{Height: core.Pt(24), Padding: core.Symmetric(0, 7), Gap: 4, CornerRadius: 4, FlexShrink: core.NoShrink}),
					StyleFunc: func() core.Style {
						s := hoverStyle(cx)
						s.Color = cx.Palette().Text
						return s
					},
					Children: []core.Node{
						core.Text{ContentFunc: scopeLabel, MaxLines: 1, StyleFunc: func() core.Style { return w.textStyle(labelSize) }},
						icons.View(icons.ChevronDown, 12, role(cx, "textMuted")),
					},
				}
			}},
			core.Show{When: func() bool {
				if fixed || search.project == nil {
					return false
				}
				m := search.mode.Get()
				return m == classesScope || m == filesScope || m == symbolsScope || m == textScope
			}, Then: func(*core.Scope) core.Node {
				return headerToggleBtn("find-action.filter", tr.SearchEverywhereFilter(), icons.Filter, isFilterActive, filterBtnRef, openFilterMenu)
			}},
			core.Show{When: func() bool { return !fixed && search.project != nil }, Then: func(*core.Scope) core.Node {
				return core.View{Style: row.Merge(core.Style{Gap: 2, FlexShrink: core.NoShrink}), Children: []core.Node{
					headerToggleBtn("find-action.preview", tr.SearchEverywherePreview(), icons.EditorPreview, previewOpen.Get, nil, func() {
						previewOpen.Set(!previewOpen.GetUntracked())
					}),
					headerToggleBtn("find-action.openInFind", tr.SearchEverywhereOpenInFind(), icons.OpenInToolWindow, nil, nil, openInFindWindow),
				}}
			}},
			core.Show{When: func() bool {
				mode := search.mode.Get()
				return mode == recentFilesScope || mode == recentLocationsScope
			}, Then: func(*core.Scope) core.Node {
				return core.View{Style: row.Merge(core.Style{Gap: 5}), Children: []core.Node{
					ui.Checkbox{TestID: "recent-navigation.changed", Text: tr.ChangedOnly(), Checked: changedOnly.Get,
						OnChange: func(on bool) { changedOnly.Set(on); ref.Focus() }},
					ui.Button{TestID: "recent-navigation.switch", TextFunc: func() string {
						if search.mode.Get() == recentFilesScope {
							return tr.RecentLocations()
						}
						return tr.RecentFiles()
					}, Variant: ui.ButtonOutline, OnPress: func() {
						if search.mode.Get() == recentFilesScope {
							search.mode.Set(recentLocationsScope)
						} else {
							search.mode.Set(recentFilesScope)
						}
						ref.Focus()
					}},
				}}
			}},
		}}

	placeholder := func() string {
		tr := locales.For(cx)
		switch search.mode.Get() {
		case bookmarksScope:
			return tr.FilterBookmarks()
		case recentFilesScope:
			return tr.FilterRecentFiles()
		case recentLocationsScope:
			return tr.FilterRecentLocations()
		case locationsScope:
			return tr.GoDeclaration()
		case filesScope:
			return tr.SearchFiles()
		case classesScope:
			return tr.GoToClass()
		case symbolsScope:
			return tr.GoToSymbol()
		case textScope:
			return tr.TextToFind()
		case endpointsScope:
			return tr.EndpointsSearchPlaceholder()
		case allScope:
			return tr.SearchEverywhere()
		default:
			return tr.FindActions()
		}
	}

	// Leading search-history trigger (magnifier + chevron-down).
	searchPrefix := base.Button{
		Ref:     historyBtnRef,
		TestID:  "find-action.history",
		Label:   tr.SearchHistory(),
		NoFocus: true,
		OnPress: func(core.PressEvent) {
			h := w.searchHistoryFor(search.mode.GetUntracked())
			var items []desktop.MenuItem
			if len(h) == 0 {
				items = []desktop.MenuItem{{Label: tr.SearchEverywhereNoRecentSearches(), Disabled: true}}
			} else {
				for _, entry := range h {
					qVal := entry
					items = append(items, desktop.MenuItem{
						Label: qVal,
						OnSelect: func() {
							setQueryText(qVal)
							ref.Focus()
						},
					})
				}
			}
			fieldMenu(cx, historyBtnRef, items)
		},
		Style: row.Merge(core.Style{Height: core.Pt(24), Padding: core.Symmetric(0, 3), Gap: 1, CornerRadius: 4, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			s := hoverStyle(cx)
			s.Color = cx.Palette().TextMuted
			return s
		},
		Children: []core.Node{
			icons.View(icons.Search, 15, nil),
			icons.View(icons.ChevronDown, 10, nil),
		},
	}

	// Inline option toggle button for Text tab (Cc / W / .*).
	textOptBtn := func(id, label string, glyph icons.Name, sig *core.Signal[bool]) core.Node {
		return base.Button{
			TestID:   id,
			Label:    label,
			Selected: sig.Get,
			NoFocus:  true,
			OnPress:  func(core.PressEvent) { sig.Set(!sig.GetUntracked()); ref.Focus() },
			Style:    center.Merge(core.Style{Width: core.Pt(22), Height: core.Pt(22), CornerRadius: 4, BorderWidth: 1, FlexShrink: core.NoShrink}),
			StyleFunc: func() core.Style {
				p := cx.Palette()
				s := hoverStyle(cx)
				s.BorderColor = core.Transparent
				s.Color = p.Colors["icon"]
				if sig.Get() {
					s.Background, s.BorderColor, s.Color = p.Colors["tabFill"], p.Colors["tabEdge"], p.Colors["strong"]
				}
				return s
			},
			Children: []core.Node{icons.View(glyph, 14, nil)},
		}
	}

	searchSuffix := core.View{Style: row.Merge(core.Style{Gap: 4, FlexShrink: core.NoShrink}), Children: []core.Node{
		// Clear button when query is non-empty.
		core.Show{When: func() bool { return query.Get() != "" }, Then: func(*core.Scope) core.Node {
			return base.Button{
				TestID: "find-action.clear", Label: tr.SearchEverywhereClearQuery(), NoFocus: true,
				OnPress: func(core.PressEvent) { query.Set(""); ref.Focus() },
				Style:   center.Merge(core.Style{Width: core.Pt(20), Height: core.Pt(20), CornerRadius: 4}),
				StyleFunc: func() core.Style {
					s := hoverStyle(cx)
					s.Color = cx.Palette().TextMuted
					return s
				},
				Children: []core.Node{icons.View(icons.Close, 13, nil)},
			}
		}},
		// Inline Text tab toggles (Cc, W, .*) + optional active file mask pill.
		core.Show{When: func() bool { return search.mode.Get() == textScope }, Then: func(*core.Scope) core.Node {
			return core.View{Style: row.Merge(core.Style{Gap: 2, FlexShrink: core.NoShrink}), Children: []core.Node{
				core.Show{When: func() bool { return strings.TrimSpace(textMask.Get()) != "" }, Then: func(*core.Scope) core.Node {
					return base.Button{
						TestID: "find-action.maskBadge", Label: tr.FileMask(), NoFocus: true,
						OnPress: func(core.PressEvent) { openFilterMenu() },
						Style:   center.Merge(core.Style{Height: core.Pt(20), Padding: core.Symmetric(0, 6), CornerRadius: 4, BorderWidth: 1}),
						StyleFunc: func() core.Style {
							p := cx.Palette()
							return core.Style{Background: p.Colors["tabFill"], BorderColor: p.Colors["tabEdge"], Color: p.Colors["strong"]}
						},
						Children: []core.Node{core.Text{ContentFunc: textMask.Get, MaxLines: 1, StyleFunc: func() core.Style {
							return core.Style{FontFamily: codeFont, FontSize: labelSize}
						}}},
					}
				}},
				textOptBtn("find-action.case", tr.MatchCase(), icons.MatchCase, textCase),
				textOptBtn("find-action.words", tr.WholeWords(), icons.WholeWord, textWords),
				textOptBtn("find-action.regex", tr.RegularExpression(), icons.Regex, textRegex),
			}}
		}},
		// Subtle inline hint when query is empty on All tab.
		core.Show{When: func() bool { return !fixed && query.Get() == "" && search.mode.Get() == allScope }, Then: func(*core.Scope) core.Node {
			return core.Text{Content: tr.SearchEverywhereTypeSlashHint(), MaxLines: 1, StyleFunc: func() core.Style {
				return w.textStyle(labelSize).Merge(core.Style{Color: cx.Palette().Colors["faint"]})
			}}
		}},
	}}

	// Live Code Preview + Bottom Status Footer.
	previewPane := core.Show{When: func() bool {
		if fixed || !previewOpen.Get() || search.project == nil {
			return false
		}
		m, ok := activeMeta()
		return ok && m.previewPath != ""
	}, Then: func(cx *core.Scope) core.Node {
		return w.searchEverywherePreview(cx, search.project, activeMeta)
	}}

	footerBar := core.Show{When: func() bool { return !fixed }, Then: func(cx *core.Scope) core.Node {
		return core.View{
			TestID: "find-action.footer",
			Style:  row.Merge(core.Style{Height: core.Pt(30), Padding: core.Symmetric(0, 12), Gap: 10, FlexShrink: core.NoShrink}),
			StyleFunc: func() core.Style {
				p := cx.Palette()
				return core.Style{Background: p.Background, Shadows: []core.BoxShadow{ui.Inner(0, 1, 0, p.Colors["popupBorder"])}}
			},
			Children: []core.Node{
				core.Text{
					TestID: "find-action.footer.info",
					ContentFunc: func() string {
						if m, ok := activeMeta(); ok && m.footerInfo != "" {
							return m.footerInfo
						}
						return ""
					},
					MaxLines: 1,
					Style:    fill.Merge(core.Style{MinWidth: core.Pt(0)}),
					StyleFunc: func() core.Style {
						return w.textStyle(labelSize).Merge(core.Style{Color: cx.Palette().TextMuted})
					},
				},
				core.Show{When: func() bool {
					m, ok := activeMeta()
					return ok && m.canSplit
				}, Then: func(*core.Scope) core.Node {
					return base.Button{
						TestID: "find-action.openRightSplit", Label: tr.SearchEverywhereOpenInRightSplit(), NoFocus: true,
						OnPress: func(core.PressEvent) {
							if id := activeID(); id != "" {
								activateItem(id, true)
							}
						},
						Style: center.Merge(core.Style{Height: core.Pt(22), Padding: core.Symmetric(0, 4), CornerRadius: 4, FlexShrink: core.NoShrink}),
						StyleFunc: func() core.Style {
							s := hoverStyle(cx)
							s.Color = cx.Palette().Colors["link"]
							return s
						},
						Children: []core.Node{core.Text{Content: tr.SearchEverywhereOpenInRightSplit(), MaxLines: 1, StyleFunc: func() core.Style {
							return w.textStyle(labelSize)
						}}},
					}
				}},
				core.View{Style: row.Merge(core.Style{Gap: 8, FlexShrink: core.NoShrink}), Children: []core.Node{
					core.Text{Content: tr.SearchEverywhereHintSwitchTabs(), MaxLines: 1, StyleFunc: func() core.Style {
						return w.textStyle(labelSize).Merge(core.Style{Color: cx.Palette().Colors["faint"]})
					}},
					core.Text{Content: tr.SearchEverywhereHintNonProject(), MaxLines: 1, StyleFunc: func() core.Style {
						return w.textStyle(labelSize).Merge(core.Style{Color: cx.Palette().Colors["faint"]})
					}},
					core.Text{Content: tr.SearchEverywhereHintOpen(), MaxLines: 1, StyleFunc: func() core.Style {
						return w.textStyle(labelSize).Merge(core.Style{Color: cx.Palette().Colors["faint"]})
					}},
					core.Text{Content: tr.SearchEverywhereHintSplit(), MaxLines: 1, StyleFunc: func() core.Style {
						return w.textStyle(labelSize).Merge(core.Style{Color: cx.Palette().Colors["faint"]})
					}},
				}},
			},
		}
	}}

	footer := core.View{Style: core.Style{FlexShrink: core.NoShrink}, Children: []core.Node{previewPane, footerBar}}

	return base.Command{
		Ref: ref, AutoFocus: true, Label: tr.Actions(), SearchLabelFunc: placeholder, PlaceholderFunc: placeholder,
		Header: header, Footer: footer,
		Query: func() *string { text := query.Get(); return &text },
		// The native field below owns typing, deletion and IME edits. The
		// Command's separate request to clear a populated query comes from Escape.
		OnQueryChange: func(string) { w.dismissFindAction("") },
		OnCancel:      func() { w.dismissFindAction("") },
		OnHighlightChange: func(id *string) {
			if id == nil {
				highlightedID.Set("")
			} else {
				highlightedID.Set(*id)
			}
		},
		OnSelect: func(id string) { activateItem(id, false) },
		Items:    results.Get, NoFilter: true, NoSeparator: true,
		Style: core.Style{FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)},
		StyleFunc: func() core.Style {
			winH := cx.Env().Window().Height
			maxH := max(0, min(598, winH*.82-2))
			if previewOpen.Get() && !fixed && len(results.Get()) > 0 {
				return core.Style{Height: core.Pt(min(maxH, 540))}
			}
			if len(results.Get()) == 0 {
				return core.Style{}
			}
			// Keep a steady, generous IntelliJ-style height once results exist.
			return core.Style{MinHeight: core.Pt(min(maxH, max(44+34+30+10*w.metrics().row, 420)))}
		},
		SearchBarStyle: row.Merge(core.Style{Height: core.Pt(34), Margin: core.Symmetric(0, 12), Padding: core.Symmetric(0, 2), Gap: 6, FlexShrink: core.NoShrink}),
		SearchBarStyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{Shadows: []core.BoxShadow{ui.Inner(0, -1, 0, p.Border)},
				FocusWithin: &core.Style{Shadows: []core.BoxShadow{ui.Inner(0, -1, 0, p.Focus)}}}
		},
		SearchPrefix: searchPrefix,
		SearchSuffix: searchSuffix,
		SearchField: func(in core.Input) core.Node {
			in.TestID, in.NoAutoCorrect, in.OnChange = "find-action.query", true, setQueryText
			onComposition := in.OnCompositionChange
			in.OnCompositionChange = func(e core.Composition) {
				if search := w.actionSearch; search != nil {
					search.composing = e.Composing
				}
				onComposition(e)
			}
			in.Style = fill.Merge(core.Style{Height: core.Pct(100), Background: core.Transparent})
			in.StyleFunc = func() core.Style {
				p := cx.Palette()
				return w.textStyle(querySize).Merge(core.Style{Color: p.Text, PlaceholderColor: p.Colors["faint"], CaretColor: p.Text, SelectionColor: p.Selection})
			}
			return in
		},
		ListStyle: core.Style{Padding: core.Symmetric(4, 6), FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)},
		ItemStyle: row.Merge(core.Style{CornerRadius: 4, Gap: 6, Padding: core.Symmetric(0, 8)}),
		ItemStyleFunc: func() core.Style {
			p := cx.Palette()
			return w.textStyle(bodySize).Merge(core.Style{Height: core.Pt(max(w.metrics().row, 26)), Color: p.Text,
				Focus: &core.Style{Background: p.Selection}, Disabled: &core.Style{Color: p.Colors["faint"]}})
		},
		GroupStyle: core.Style{Padding: core.Edges{Left: 8, Right: 8, Top: 4, Bottom: 2}, JustifyContent: core.JustifyCenter},
		GroupStyleFunc: func() core.Style {
			return w.textStyle(labelSize).Merge(core.Style{Height: core.Pt(24), Color: cx.Palette().TextMuted, FontWeight: ui.Semibold})
		},
		RenderItem: func(e base.CommandEntry) core.Node {
			meta := combined.Get().meta[e.ID]
			var mark core.Node
			if e.Icon != nil {
				mark = icons.ThemeIcon(cx, core.Icon{SVG: e.Icon,
					Style: core.Style{Width: core.Pt(16), Height: core.Pt(16), Color: core.ColorTextMuted}})
			} else if e.Checked && !meta.isToggle {
				mark = icons.View(icons.Check, 13, nil)
			}

			// Primary label with matched character highlighting.
			labelStyle := func() core.Style {
				s := w.textStyle(bodySize)
				if meta.isText {
					s.FontFamily = codeFont
				}
				if e.Disabled {
					s.Color = cx.Palette().Colors["faint"]
				} else {
					s.Color = cx.Palette().Colors["strong"]
				}
				return s
			}
			var labelNode core.Node
			if meta.lineSuffix != "" && strings.HasSuffix(e.Label, meta.lineSuffix) {
				baseName := strings.TrimSuffix(e.Label, meta.lineSuffix)
				labelNode = core.View{Style: row.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}), Children: []core.Node{
					seHighlightedText(cx, baseName, meta.indices, labelStyle),
					core.Text{Content: meta.lineSuffix, MaxLines: 1, StyleFunc: func() core.Style {
						return w.textStyle(bodySize).Merge(core.Style{Color: cx.Palette().TextMuted})
					}},
				}}
			} else {
				labelNode = seHighlightedText(cx, e.Label, meta.indices, labelStyle)
			}

			children := []core.Node{
				core.View{Style: center.Merge(core.Style{Width: core.Pt(16), FlexShrink: core.NoShrink}), Children: []core.Node{mark}},
			}
			if meta.endpointBadge != "" {
				badgeText := meta.endpointBadge
				badgeMethod := meta.endpointMethod
				children = append(children, core.View{
					Style: center.Merge(core.Style{
						Padding:      core.Symmetric(1, 5),
						MinWidth:     core.Pt(38),
						CornerRadius: 3,
						FlexShrink:   core.NoShrink,
					}),
					StyleFunc: func() core.Style {
						_, bg := endpointMethodColors(cx.Dark(), badgeMethod)
						return core.Style{Background: bg}
					},
					Children: []core.Node{
						core.Text{
							Content:  badgeText,
							MaxLines: 1,
							Style:    core.Style{FontSize: tinySize, FontWeight: ui.Semibold, FontFamily: codeFont},
							StyleFunc: func() core.Style {
								fg, _ := endpointMethodColors(cx.Dark(), badgeMethod)
								return core.Style{Color: fg}
							},
						},
					},
				})
			}
			children = append(children, labelNode)

			// Optional muted container beside symbol name.
			if meta.container != "" {
				children = append(children, core.Text{Content: meta.container, MaxLines: 1, Style: core.Style{FlexShrink: core.Shrink(2)},
					StyleFunc: func() core.Style { return w.textStyle(labelSize).Merge(core.Style{Color: cx.Palette().TextMuted}) }})
			}

			// Flexible spacer pushing metadata / shortcut / toggle to the right.
			children = append(children, core.View{Style: fill})

			// Keyboard shortcut badge (rendered cleanly before description/toggle or on right).
			shortcutNode := func() core.Node {
				return core.View{
					Style: center.Merge(core.Style{Padding: core.Symmetric(1, 5), CornerRadius: 3, FlexShrink: core.NoShrink}),
					StyleFunc: func() core.Style {
						p := cx.Palette()
						return core.Style{Background: p.Colors["raised"]}
					},
					Children: []core.Node{core.Text{
						Content: e.ShortcutLabel, MaxLines: 1,
						Style: core.Style{FontFamily: "system-ui", FontWeight: ui.Semibold},
						StyleFunc: func() core.Style {
							return core.Style{FontSize: w.textStyle(labelSize).FontSize, Color: cx.Palette().TextMuted}
						},
					}},
				}
			}

			if meta.isToggle && !e.Disabled {
				if e.ShortcutLabel != "" {
					children = append(children, shortcutNode())
				}
				actionID := meta.actionID
				on := e.Checked
				children = append(children, w.seInlineToggle(cx, actionID, on, func() {
					a := w.actions.byID(actionID)
					if a.run != nil {
						a.run()
						w.rememberRecent(w.recentActions, actionID, 12)
						toggleTick.Set(toggleTick.GetUntracked() + 1)
					}
					ref.Focus()
				}))
			} else {
				if e.Description != "" {
					children = append(children, core.Text{
						Content: e.Description, MaxLines: 1,
						Style: core.Style{FlexShrink: core.Shrink(1), MaxWidth: core.Pct(45)},
						StyleFunc: func() core.Style {
							color := cx.Palette().TextMuted
							if e.Disabled {
								color = cx.Palette().Colors["faint"]
							}
							return w.textStyle(labelSize).Merge(core.Style{Color: color})
						},
					})
				}
				if e.ShortcutLabel != "" {
					children = append(children, shortcutNode())
				}
			}
			return core.View{Style: row.Merge(fill).Merge(core.Style{Gap: 6, MinWidth: core.Pt(0)}), Children: children}
		},
		Empty: core.View{Style: center.Merge(core.Style{Height: core.Pt(88), Gap: 6, Padding: core.Symmetric(0, 16)}), Children: []core.Node{
			core.Text{TestID: "find-action.empty", ContentFunc: func() string {
				mode := search.mode.Get()
				if mode == endpointsScope {
					return commandSearchStatus(tr, endpoints, tr.EndpointsEmpty())
				}
				if strings.TrimSpace(query.Get()) == "" {
					return tr.TypeToSearch()
				}
				switch mode {
				case classesScope, symbolsScope:
					return commandSearchStatus(tr, symbols, tr.NoMatchingSymbols())
				case textScope:
					return commandSearchStatus(tr, text, tr.NoTextMatches())
				case filesScope:
					return commandSearchStatus(tr, files, tr.NoFilesFound())
				case allScope:
					if files.loading.Get() || symbols.loading.Get() || text.loading.Get() || endpoints.loading.Get() {
						return tr.Searching()
					}
					if !includeNonProject.Get() && search.project != nil {
						return tr.SearchEverywhereNothingInProject()
					}
					return tr.SearchEverywhereNothingFound()
				case locationsScope:
					return tr.NoGoDeclaration()
				case bookmarksScope:
					return tr.NoBookmarks()
				case recentFilesScope, recentLocationsScope:
					return tr.NoSearchResults()
				default:
					return tr.NoActions()
				}
			}, LiveRegion: core.LiveRegionPolite, Style: core.Style{Color: core.ColorTextMuted}},
			core.Show{When: func() bool {
				mode := search.mode.Get()
				return !fixed && search.project != nil && strings.TrimSpace(query.Get()) != "" &&
					!includeNonProject.Get() && mode != actionsScope && mode != endpointsScope &&
					!files.loading.Get() && !symbols.loading.Get() && !text.loading.Get() && !endpoints.loading.Get()
			}, Then: func(*core.Scope) core.Node {
				return core.Text{Content: tr.SearchEverywherePressDoubleShiftHint(), MaxLines: 1, StyleFunc: func() core.Style {
					return w.textStyle(labelSize).Merge(core.Style{Color: cx.Palette().Colors["faint"]})
				}}
			}},
		}},
	}
}

// seInlineToggle draws a crisp, compact inline ON/OFF pill switch
// inside a Search Everywhere action row.
func (w *workbench) seInlineToggle(cx *core.Scope, actionID string, checked bool, onToggle func()) core.Node {
	return base.Button{
		TestID:   "find-action.toggle." + actionID,
		Label:    actionID,
		Role:     core.RoleSwitch,
		Selected: func() bool { return checked },
		NoFocus:  true,
		OnPress:  func(core.PressEvent) { onToggle() },
		Style: row.Merge(core.Style{
			Width: core.Pt(30), Height: core.Pt(16), CornerRadius: 8,
			Padding: core.All(2), FlexShrink: core.NoShrink,
		}),
		StyleFunc: func() core.Style {
			p := cx.Palette()
			if checked {
				return core.Style{Background: p.Accent, JustifyContent: core.JustifyEnd}
			}
			return core.Style{Background: p.Colors["checkboxBorder"], JustifyContent: core.JustifyStart}
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{Width: core.Pt(12), Height: core.Pt(12), CornerRadius: 6, Background: core.RGB(0xffffff)},
			},
		},
	}
}

func (w *workbench) searchEverywherePreview(cx *core.Scope, tree *projectTree, activeMeta func() (seItemMeta, bool)) core.Node {
	tr := locales.For(cx)
	type previewDoc struct {
		path, display, text, errMsg string
		line, col, endCol           int
	}
	targetKey := core.NewMemo(cx, func() string {
		m, ok := activeMeta()
		if !ok || m.previewPath == "" {
			return ""
		}
		return fmt.Sprintf("%t\x00%s\x00%d\x00%d\x00%d", m.previewExternal, m.previewPath, m.previewLine, m.previewCol, m.previewEndCol)
	})
	docSig := core.NewSignal(cx, (*previewDoc)(nil))
	cx.Effect(func() {
		_ = targetKey.Get()
		m, ok := activeMeta()
		if !ok || m.previewPath == "" {
			docSig.Set(nil)
			return
		}
		// Check open buffers first so unsaved drafts appear in preview.
		if !m.previewExternal {
			for _, tab := range w.allTabs() {
				if sameEditorPath(tab.path.Get(), m.previewPath) {
					tab.version.Get()
					next := previewDoc{
						path: m.previewPath, display: m.previewDisplay, text: tab.text,
						line: m.previewLine, col: m.previewCol, endCol: m.previewEndCol,
					}
					if prev := docSig.GetUntracked(); prev != nil && *prev == next {
						return
					}
					docSig.Set(&next)
					return
				}
			}
		}
		ctx := cx.Context()
		go func() {
			var text string
			var openErr error
			var externalMissing bool
			if m.previewExternal {
				if src, ok := seReadAbsFileForIndex(m.previewPath); ok {
					text = src
				} else {
					externalMissing = true
				}
			} else {
				doc, err := tree.root.OpenDocument(m.previewPath)
				if err != nil {
					openErr = err
				} else {
					text = doc.Text
				}
			}
			cx.Post(func() {
				if ctx.Err() != nil || tree != w.project.Get() {
					return
				}
				var errMsg string
				if externalMissing {
					errMsg = tr.OpenFileFailed(m.previewDisplay, "")
				} else if openErr != nil {
					errMsg = tr.OpenFileFailed(m.previewDisplay, w.reason(openErr))
				}
				docSig.Set(&previewDoc{
					path: m.previewPath, display: m.previewDisplay, text: text, errMsg: errMsg,
					line: m.previewLine, col: m.previewCol, endCol: m.previewEndCol,
				})
			})
		}()
	})

	return core.View{
		TestID: "find-action.previewPane",
		Style:  core.Style{Overflow: core.Hidden, FlexShrink: core.NoShrink},
		StyleFunc: func() core.Style {
			p := cx.Palette()
			h := min(240, max(170, cx.Env().Window().Height*.3))
			return core.Style{
				Height:      core.Pt(h),
				Borders:     core.Edges{Top: 1},
				BorderColor: p.Colors["popupBorder"],
				Background:  p.Colors["editorSurface"],
			}
		},
		Children: []core.Node{
			core.View{
				Style: row.Merge(core.Style{Height: core.Pt(26), Padding: core.Symmetric(0, 10), Gap: 6, Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
				StyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{Background: p.Colors["raised"], BorderColor: p.Colors["line"]}
				},
				Children: []core.Node{
					core.Dynamic(func(cx *core.Scope) core.Node {
						d := docSig.Get()
						if d == nil || d.display == "" {
							return nil
						}
						return icons.ThemeIcon(cx, core.Icon{
							SVG:   w.fileSVG(d.display, cx.Dark(), 14),
							Style: core.Style{Width: core.Pt(14), Height: core.Pt(14), Color: core.ColorTextMuted},
						})
					}),
					core.Text{
						ContentFunc: func() string {
							if d := docSig.Get(); d != nil {
								if d.line > 0 {
									return fmt.Sprintf("%s:%d", d.display, d.line+1)
								}
								return d.display
							}
							return ""
						},
						MaxLines: 1,
						StyleFunc: func() core.Style {
							return w.textStyle(labelSize).Merge(core.Style{Color: cx.Palette().TextMuted})
						},
					},
				},
			},
			core.Dynamic(func(cx *core.Scope) core.Node {
				d := docSig.Get()
				if d == nil {
					return nil
				}
				if d.errMsg != "" {
					return core.View{Style: fill.Merge(center), Children: []core.Node{
						core.Text{Content: d.errMsg, Style: core.Style{Color: core.ColorTextMuted}},
					}}
				}
				ref := new(baseeditor.Ref)
				at := baseeditor.Position{Line: d.line, Column: d.col}
				cx.Post(func() { ref.RevealPosition(at, true) })
				return editor.Editor{
					Ref: ref, TestID: "find-action.previewEditor", Label: tr.SearchEverywherePreview(),
					DefaultValue: d.text, ReadOnly: true, NoHighlighting: len(d.text) > 1<<20, NoFolding: len(d.text) > 1<<20,
					Language: filepath.Base(d.display), FontFamily: codeFont, FontSize: bodySize, LineHeight: codeLine,
					Style: fill,
					Decorations: func() []baseeditor.Decoration {
						if d.line == 0 && d.col == 0 && d.endCol == 0 {
							return nil
						}
						endCol := d.endCol
						if endCol <= d.col {
							endCol = d.col + 1
						}
						return []baseeditor.Decoration{{
							Range: baseeditor.Range{
								Start: baseeditor.Position{Line: d.line, Column: d.col},
								End:   baseeditor.Position{Line: d.line, Column: endCol},
							},
							Style: core.Style{Background: cx.Palette().Colors["searchMatch"], CornerRadius: 2},
						}}
					},
				}
			}),
		},
	}
}

func commandSearchStatus(tr locales.Messages, result fileSearchResults, empty string) string {
	if err := result.err.Get(); err != "" {
		return err
	}
	if result.loading.Get() {
		return tr.Searching()
	}
	return empty
}
