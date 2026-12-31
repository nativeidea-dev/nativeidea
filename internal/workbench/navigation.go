package workbench

import (
	"slices"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	navigateBackID    = "navigate.back"
	navigateForwardID = "navigate.forward"
)

type navigationPlace struct {
	path     string
	position editor.Position
}

type navigationHistory struct {
	places []navigationPlace
	index  int
}

func (w *workbench) recordNavigation(tab *buffer, jump bool) {
	tree := w.project.Get()
	if tree == nil || tab == nil || tab.disk == nil || w.movingCaret || tab != w.active.Get() {
		return
	}
	history := tree.navigation.Get()
	place := navigationPlace{tab.path.Get(), tab.caret.Get()}
	if len(history.places) > 0 {
		current := history.places[history.index]
		if current.path == place.path && (!jump || current.position.Line == place.position.Line) {
			if current != place {
				// Same file and same history index: update the top place in place so
				// Back/Forward availability and macOS native menus are not rebuilt on
				// every cursor movement.
				history.places[history.index] = place
			}
			return
		}
		history.places = slices.Clone(history.places[:history.index+1])
		if history.index > 0 {
			previous := history.places[history.index-1]
			distance := previous.position.Line - current.position.Line
			if previous.path == current.path && distance > -4 && distance < 4 {
				history.places = slices.Delete(history.places, history.index-1, history.index)
			}
		}
	}
	history.places = append(history.places, place)
	if len(history.places) > 100 {
		history.places = history.places[len(history.places)-100:]
	}
	history.index = len(history.places) - 1
	tree.navigation.Set(history)
}

func (w *workbench) navigateHistory(delta int) {
	tree := w.project.Get()
	if tree == nil {
		return
	}
	history := tree.navigation.Get()
	index := history.index + delta
	if w.active.Get() == nil && delta < 0 {
		index = history.index
	}
	if index < 0 || index >= len(history.places) {
		return
	}
	place := history.places[index]
	w.openEditor(tree.root, place.path, editorOpening{position: &place.position, history: &index})
}

func (w *workbench) jumpTo(tab *buffer, p editor.Position, record bool) {
	w.revealEditorPosition(tab, p, record)
	w.focusBuffer(tab)
}

func (w *workbench) revealEditorPosition(tab *buffer, p editor.Position, record bool) {
	if tab.disk == nil || tab.disk.Kind != workspace.TextFile {
		w.recordNavigation(tab, record)
		return
	}
	if tab.initialView != nil {
		if len(tab.initialView.Folds) != 0 && tab.isEditorMounted() {
			tab.ref.SetFolds(tab.initialView.Folds)
		}
		tab.initialView = nil
	}
	w.movingCaret = true
	tab.ref.RevealPosition(p, true)
	tab.ref.SetSelections([]editor.Selection{{Anchor: p, Head: p}})
	tab.viewChanged.Update(func(n uint64) uint64 { return n + 1 })
	if tab.markdown != nil && tab.markdown.mode.Get() != markdownEditor {
		tab.markdown.revealSource(p)
	}
	w.movingCaret = false
	w.recordNavigation(tab, record)
}

func (w *workbench) navigationActions() actionCatalog {
	backKey, forwardKey := "ctrl+alt+left", "ctrl+alt+right"
	var backAliases, forwardAliases []string
	if w.cx.Env().OS() == core.OSMacOS {
		backKey, forwardKey = "mod+[", "mod+]"
		backAliases, forwardAliases = []string{"mod+alt+left"}, []string{"mod+alt+right"}
	}
	action := func(id string, label func(locales.Messages) string, key string, aliases []string, delta int) workbenchAction {
		return workbenchAction{id: id, label: label, menu: locales.Messages.NavigateMenu, shortcut: key, otherKeys: aliases, keyWhen: core.KeyAlways,
			reason: func(tr locales.Messages) string {
				if tree := w.project.Get(); tree != nil {
					history := tree.navigation.Get()
					index := history.index + delta
					if w.active.Get() == nil && delta < 0 {
						index = history.index
					}
					if index >= 0 && index < len(history.places) {
						return ""
					}
				}
				return tr.NoNavigationHistory()
			}, run: func() { w.navigateHistory(delta) }}
	}
	return actionCatalog{
		action(navigateBackID, locales.Messages.NavigateBack, backKey, backAliases, -1),
		action(navigateForwardID, locales.Messages.NavigateForward, forwardKey, forwardAliases, 1),
	}
}
