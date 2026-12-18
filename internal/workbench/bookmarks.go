package workbench

import (
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nativeidea-dev/nativeidea/internal/icons"

	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	bookmarksToolID    = "toolwindow.bookmarks"
	toggleBookmarkID   = "navigate.toggleBookmark"
	mnemonicBookmarkID = "navigate.toggleBookmarkWithMnemonic"
	showBookmarksID    = "navigate.showBookmarks"
	nextBookmarkID     = "navigate.nextBookmark"
	prevBookmarkID     = "navigate.prevBookmark"
	recentFilesID      = "navigate.recentFiles"
	recentLocationsID  = "navigate.recentLocations"
	bookmarksPaneID    = "bookmarks"
)

type sourceBookmark struct {
	Path     string
	Line     int
	Mnemonic string
}

func (w *workbench) bookmarksFor(tree *projectTree) []sourceBookmark {
	return w.bookmarks.Get()[tree.root.Path]
}

func (w *workbench) navigateActions(projectRequired, editorRequired func(locales.Messages) string) actionCatalog {
	toggle, list, mnemonic, tool := "f11", "shift+f11", "ctrl+f11", "alt+2"
	if w.cx.Env().OS() == core.OSMacOS {
		toggle, list, mnemonic, tool = "f3", "mod+f3", "alt+f3", "mod+2"
	}
	has := func(tr locales.Messages) string {
		if why := projectRequired(tr); why != "" {
			return why
		}
		if len(w.bookmarksFor(w.project.Get())) == 0 {
			return tr.NoBookmarks()
		}
		return ""
	}
	items := actionCatalog{
		{id: toggleBookmarkID, label: locales.Messages.ToggleBookmark, menu: locales.Messages.NavigateMenu, shortcut: toggle, keyWhen: core.KeyAlways,
			editorOnly: true, reason: editorRequired, run: func() { w.toggleSourceBookmark("") }},
		{id: mnemonicBookmarkID, label: locales.Messages.ToggleBookmarkMnemonic, menu: locales.Messages.NavigateMenu, shortcut: mnemonic, keyWhen: core.KeyAlways,
			editorOnly: true, reason: editorRequired, run: w.bookmarkMnemonicMenu},
		{id: showBookmarksID, label: locales.Messages.ShowBookmarks, menu: locales.Messages.NavigateMenu, shortcut: list, keyWhen: core.KeyAlways,
			reason: projectRequired, run: func() { w.showNavigationPicker(bookmarksScope) }},
		{id: bookmarksToolID, label: locales.Messages.Bookmarks, menu: locales.Messages.ViewMenu, shortcut: tool, keyWhen: core.KeyAlways,
			reason: projectRequired, run: w.toggleBookmarkTool},
		{id: nextBookmarkID, label: locales.Messages.NextBookmark, menu: locales.Messages.NavigateMenu, reason: has, run: func() { w.stepBookmark(1) }},
		{id: prevBookmarkID, label: locales.Messages.PreviousBookmark, menu: locales.Messages.NavigateMenu, reason: has, run: func() { w.stepBookmark(-1) }},
		{id: recentFilesID, label: locales.Messages.RecentFiles, menu: locales.Messages.NavigateMenu, shortcut: "mod+e", keyWhen: core.KeyAlways,
			reason: projectRequired, run: func() { w.showNavigationPicker(recentFilesScope) }},
		{id: recentLocationsID, label: locales.Messages.RecentLocations, menu: locales.Messages.NavigateMenu, shortcut: "mod+shift+e", keyWhen: core.KeyAlways,
			reason: projectRequired, run: func() { w.showNavigationPicker(recentLocationsScope) }},
	}
	for i := 0; i < 10; i++ {
		n := strconv.Itoa(i)
		items = append(items, workbenchAction{id: "navigate.toggleBookmark" + n, label: func(tr locales.Messages) string { return tr.ToggleBookmarkNumber(n) },
			menu: locales.Messages.NavigateMenu, shortcut: "ctrl+shift+" + n, keyWhen: core.KeyAlways, editorOnly: true, reason: editorRequired,
			run: func() { w.toggleSourceBookmark(n) }})
		items = append(items, workbenchAction{id: "navigate.gotoBookmark" + n, label: func(tr locales.Messages) string { return tr.GotoBookmarkNumber(n) },
			menu: locales.Messages.NavigateMenu, shortcut: "ctrl+" + n, keyWhen: core.KeyAlways, reason: func(tr locales.Messages) string {
				if t := w.project.Get(); t != nil {
					if slices.ContainsFunc(w.bookmarksFor(t), func(mark sourceBookmark) bool { return mark.Mnemonic == n }) {
						return ""
					}
				}
				return tr.NoBookmarks()
			}, run: func() {
				t := w.project.Get()
				for _, mark := range w.bookmarksFor(t) {
					if mark.Mnemonic == n {
						w.openBookmark(t, mark)
						return
					}
				}
			}})
	}
	return items
}

func (w *workbench) updateBookmarks(tree *projectTree, list []sourceBookmark) {
	store := maps.Clone(w.bookmarks.Get())
	store[tree.root.Path] = list
	w.storeSetting(w.bookmarks.Set(store))
}

func (w *workbench) toggleSourceBookmark(mnemonic string) {
	tree, b := w.project.Get(), w.active.Get()
	if tree == nil || b == nil {
		return
	}
	path, line := b.path.Get(), b.caret.Get().Line
	list := slices.Clone(w.bookmarksFor(tree))
	match := func(mark sourceBookmark) bool { return mark.Path == path && mark.Line == line }
	index := slices.IndexFunc(list, match)
	if index >= 0 && (mnemonic == "" || list[index].Mnemonic == mnemonic) {
		list = slices.Delete(list, index, index+1)
	} else {
		list = slices.DeleteFunc(list, func(mark sourceBookmark) bool { return match(mark) || mnemonic != "" && mark.Mnemonic == mnemonic })
		list = append(list, sourceBookmark{Path: path, Line: line, Mnemonic: mnemonic})
	}
	w.updateBookmarks(tree, list)
}

func (w *workbench) bookmarkMnemonicMenu() {
	b := w.active.Get()
	var items []desktop.MenuItem
	for _, character := range "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ" {
		c := string(character)
		items = append(items, desktop.MenuItem{Label: c, OnSelect: func() {
			if w.active.Get() == b {
				w.toggleSourceBookmark(c)
			}
		}})
	}
	p := core.Point{X: 240, Y: 80}
	caret := b.caret.Get()
	if box := b.ref.RangeBounds(editor.Range{Start: caret, End: caret}); len(box) > 0 {
		bounds := box[0].Page
		p = core.Point{X: bounds.Origin.X, Y: bounds.Origin.Y + bounds.Size.Height}
	}
	showPopupMenu(w.cx, items, p, nil)
}

func (w *workbench) openBookmark(tree *projectTree, mark sourceBookmark) {
	p := editor.Position{Line: mark.Line}
	w.openEditor(tree.root, mark.Path, editorOpening{position: &p})
}

func (w *workbench) stepBookmark(direction int) {
	tree, b := w.project.Get(), w.active.Get()
	items := w.bookmarksFor(tree)
	if len(items) == 0 {
		return
	}
	index := 0
	if b != nil {
		i := slices.IndexFunc(items, func(m sourceBookmark) bool { return m.Path == b.path.Get() && m.Line == b.caret.Get().Line })
		if i >= 0 {
			index = (i + direction + len(items)) % len(items)
		}
	}
	w.openBookmark(tree, items[index])
}

func (w *workbench) toggleBookmarkTool() {
	tree := w.project.Get()
	if !w.hideFocusedDock(tree, bookmarksPaneID) {
		tree.docks.show(bookmarksPaneID)
		w.focusDock(tree, bookmarksPaneID, tree.bookmarksRef.Focus)
	}
}

func (w *workbench) bookmarkPanel(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	get := func(i int) sourceBookmark {
		marks := w.bookmarksFor(tree)
		if i >= 0 && i < len(marks) {
			return marks[i]
		}
		return sourceBookmark{}
	}
	label := func(i int) string {
		mark := get(i)
		text := filepath.ToSlash(mark.Path) + ":" + strconv.Itoa(mark.Line+1)
		if mark.Mnemonic != "" {
			text = mark.Mnemonic + "  " + text
		}
		return text
	}
	list := ui.List{TestID: "bookmark-list", Label: tr.Bookmarks(), Ref: &tree.bookmarksRef, Style: fill, Selection: ui.NewSelection(cx, false),
		Count: func() int { return len(w.bookmarksFor(tree)) }, RowLabel: label, OnActivate: func(i int) {
			if m := get(i); m.Path != "" {
				w.openBookmark(tree, m)
			}
		},
		Row: func(cx *core.Scope, index core.ListRow) core.Node {
			return core.View{Style: row.Merge(fill).Merge(core.Style{Gap: 5}), Children: []core.Node{
				icons.View(icons.Bookmark, 14, role(cx, "accent")),
				core.Text{ContentFunc: func() string { return label(index.Index()) }, MaxLines: 1, Style: fill, StyleFunc: func() core.Style { return w.textStyle(bodySize) }},
			}, OnContextMenu: func(e core.ContextMenuEvent) {
				mark := get(index.Index())
				if mark.Path == "" {
					return
				}
				showPopupMenu(cx, []desktop.MenuItem{
					{Label: tr.RemoveBookmark(), OnSelect: func() {
						w.updateBookmarks(tree, slices.DeleteFunc(slices.Clone(w.bookmarksFor(tree)), func(existing sourceBookmark) bool { return existing == mark }))
					}},
				}, e.PagePosition, nil)
			}}
		},
		Empty: core.Text{Content: tr.NoBookmarks(), Style: core.Style{Padding: core.All(8)}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
	}
	return core.View{TestID: "bookmarks-tool-window", Role: core.RoleRegion, Label: tr.Bookmarks(), Style: fill.Merge(core.Style{Overflow: core.Hidden}),
		StyleFunc: func() core.Style {
			return core.Style{Background: w.toolWindowSurface(cx), CornerRadius: w.metrics().radius}
		},
		Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(4, 8)}), Children: []core.Node{
				core.Text{Content: tr.Bookmarks(), Style: core.Style{FontWeight: ui.Semibold}}, core.View{Style: fill},
				w.dockControls(cx, tree, bookmarksPaneID, "bookmarks.hide", tr.HideToolWindow),
			}},
			list,
		}}
}

func (w *workbench) showNavigationPicker(mode searchScope) {
	w.showSearch(mode)
}

func (w *workbench) recentFilesFor(root string) []string {
	if w.recentFilesCache != nil {
		return w.recentFilesCache[root]
	}
	return w.recentFiles.Get()[root]
}

func (w *workbench) flushRecentFiles() {
	if w.recentFilesStop != nil {
		w.recentFilesStop()
		w.recentFilesStop = nil
	}
	if !w.recentFilesDirty || w.recentFilesCache == nil {
		return
	}
	w.recentFilesDirty = false
	next := maps.Clone(w.recentFilesCache)
	w.storeSetting(w.recentFiles.Set(next))
}

func (w *workbench) rememberRecentFile(tree *projectTree, path string) {
	if w.recentFilesCache == nil {
		w.recentFilesCache = maps.Clone(w.recentFiles.GetUntracked())
		if w.recentFilesCache == nil {
			w.recentFilesCache = make(map[string][]string)
		}
	}
	old := w.recentFilesCache[tree.root.Path]
	if len(old) > 0 && old[0] == path {
		return
	}
	out := []string{path}
	for _, name := range old {
		if name != path && len(out) < 100 {
			out = append(out, name)
		}
	}
	w.recentFilesCache[tree.root.Path] = out
	w.recentFilesDirty = true
	if w.recentFilesStop != nil {
		w.recentFilesStop()
	}
	w.recentFilesStop = w.cx.AfterFunc(500*time.Millisecond, w.flushRecentFiles)
}

func (w *workbench) navigationResults(search *actionSearch, query string, changedOnly bool) []base.CommandItem {
	t := search.project
	if t == nil {
		return nil
	}
	var items []base.CommandItem
	add := func(path string, p editor.Position, icon *core.SVG, mnemonic string) {
		name := filepath.Base(path)
		label := name
		if mnemonic != "" {
			label = mnemonic + " " + label
		}
		description := filepath.ToSlash(filepath.Dir(path))
		if description == "." {
			description = ""
		}
		if search.mode.Get() != recentFilesScope {
			description = filepath.ToSlash(path) + ":" + displayPosition(p)
		}
		items = append(items, base.CommandItem{ID: searchPositionID(path, p), Label: label, Description: description,
			Keywords: []string{filepath.ToSlash(path)}, Icon: icon})
	}
	switch search.mode.Get() {
	case bookmarksScope:
		for _, mark := range w.bookmarksFor(t) {
			add(mark.Path, editor.Position{Line: mark.Line}, icons.ThemedSVG(w.cx, icons.Bookmark, 16), mark.Mnemonic)
		}
	case recentFilesScope:
		loc := t.navigation.Get().places
		for _, name := range w.recentFilesFor(t.root.Path) {
			p := editor.Position{}
			for _, place := range slices.Backward(loc) {
				if place.path == name {
					p = place.position
					break
				}
			}
			if changedOnly && !slices.ContainsFunc(t.recentChanges.Get(), func(place navigationPlace) bool { return place.path == name }) {
				continue
			}
			add(name, p, w.fileSVG(name, w.cx.Dark(), 16), "")
		}
	case recentLocationsScope:
		recent := t.navigation.Get().places
		if changedOnly {
			recent = t.recentChanges.Get()
		}
		seen := make(map[navigationPlace]bool)
		for _, place := range slices.Backward(recent) {
			if seen[place] {
				continue
			}
			seen[place] = true
			add(place.path, place.position, w.fileSVG(place.path, w.cx.Dark(), 16), "")
		}
	}
	return base.FilterCommands(items, strings.TrimSpace(query))
}
