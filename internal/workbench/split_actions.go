package workbench

import (
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	splitRightID     = "editor.splitRight"
	splitDownID      = "editor.splitDown"
	splitMoveRightID = "editor.splitAndMoveRight"
	splitMoveDownID  = "editor.splitAndMoveDown"
	splitMoveOtherID = "editor.moveToOppositeGroup"
	splitOpenOtherID = "editor.openInOppositeGroup"
	splitRotateID    = "editor.changeSplitOrientation"
	unsplitID        = "editor.unsplit"
	unsplitAllID     = "editor.unsplitAll"
	splitNextID      = "editor.nextSplitter"
	splitPrevID      = "editor.prevSplitter"
)

func (w *workbench) registerGroupActions(fileRequired func(locales.Messages) string) actionCatalog {
	menu := locales.Messages.WindowMenu
	rightKey := ""
	if w.cx.Env().OS() == core.OSMacOS {
		rightKey = "mod+\\"
	}
	splitRequired := func(tr locales.Messages) string {
		if w.editorLayout.Get().group != nil {
			return tr.RequiresEditorSplit()
		}
		return ""
	}
	moveRequired := func(tr locales.Messages) string {
		if len(w.tabs.Get()) < 2 {
			return tr.RequiresMoreTabs()
		}
		return ""
	}
	tabAction := func(id string, label func(locales.Messages) string, shortcut string, reason func(locales.Messages) string) workbenchAction {
		return workbenchAction{id: id, label: label, menu: menu, shortcut: shortcut, reason: reason, keyWhen: core.KeyAlways,
			run: func() {
				if tab := w.active.Get(); tab != nil {
					w.runSplitAction(id, tab)
				}
			}}
	}
	return actionCatalog{
		tabAction(splitRightID, locales.Messages.SplitRight, rightKey, fileRequired),
		tabAction(splitDownID, locales.Messages.SplitDown, "", fileRequired),
		tabAction(splitMoveRightID, locales.Messages.SplitMoveRight, "", moveRequired),
		tabAction(splitMoveDownID, locales.Messages.SplitMoveDown, "", moveRequired),
		tabAction(splitMoveOtherID, locales.Messages.MoveToOppositeGroup, "", splitRequired),
		tabAction(splitOpenOtherID, locales.Messages.OpenInOppositeGroup, "", splitRequired),
		tabAction(splitRotateID, locales.Messages.ChangeSplitterOrientation, "", splitRequired),
		tabAction(unsplitID, locales.Messages.Unsplit, "", splitRequired),
		tabAction(unsplitAllID, locales.Messages.UnsplitAll, "", splitRequired),
		{id: splitNextID, label: locales.Messages.NextSplitter, menu: menu, shortcut: "alt+tab", reason: splitRequired,
			keyWhen: core.KeyAlways, run: func() { w.cycleEditorGroups(1) }},
		{id: splitPrevID, label: locales.Messages.PreviousSplitter, menu: menu, shortcut: "alt+shift+tab", reason: splitRequired,
			keyWhen: core.KeyAlways, run: func() { w.cycleEditorGroups(-1) }},
	}
}

func (w *workbench) runSplitAction(id string, tab *buffer) {
	if w.closing.Get() || w.confirming || w.openDialog.Get() != "" {
		return
	}
	switch id {
	case splitRightID:
		w.splitTab(tab, base.Horizontal, false)
	case splitDownID:
		w.splitTab(tab, base.Vertical, false)
	case splitMoveRightID:
		w.splitTab(tab, base.Horizontal, true)
	case splitMoveDownID:
		w.splitTab(tab, base.Vertical, true)
	case splitMoveOtherID:
		w.sendToOpposite(tab, true)
	case splitOpenOtherID:
		w.sendToOpposite(tab, false)
	case splitRotateID:
		w.changeSplitterOrientation(tab.group)
	case unsplitID:
		w.unsplit(tab.group, false)
	case unsplitAllID:
		w.unsplit(tab.group, true)
	}
}

func (w *workbench) splitContextItems(cx *core.Scope, tr locales.Messages, tab *buffer) []desktop.MenuItem {
	var items []desktop.MenuItem
	add := func(id string) {
		a := w.actions.byID(id)
		item := desktop.MenuItem{Label: a.label(tr), Shortcut: w.primaryShortcut(a),
			Disabled: (id == splitMoveRightID || id == splitMoveDownID) && len(tab.group.tabs.Get()) < 2,
			OnSelect: func() { w.runSplitAction(id, tab) }}
		switch id {
		case splitRightID:
			item.Icon.SVG = icons.SplitVertically.SVG(cx.Dark(), 14)
		case splitDownID:
			item.Icon.SVG = icons.SplitHorizontally.SVG(cx.Dark(), 14)
		}
		items = append(items, item)
	}
	for _, id := range []string{splitRightID, splitMoveRightID, splitDownID, splitMoveDownID} {
		add(id)
	}
	if w.editorLayout.Get().group == nil {
		for _, id := range []string{splitMoveOtherID, splitOpenOtherID, splitRotateID, unsplitID, unsplitAllID} {
			add(id)
		}
	}
	return items
}

func (w *workbench) splitWindowItems(tr locales.Messages) []desktop.MenuItem {
	var items []desktop.MenuItem
	for _, id := range []string{
		splitRightID, splitDownID, unsplitID, splitMoveOtherID, splitOpenOtherID, splitRotateID, unsplitAllID, splitNextID, splitPrevID,
	} {
		items = append(items, w.menuAction(tr, id))
	}
	return items
}
