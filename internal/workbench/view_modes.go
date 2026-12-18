package workbench

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	pluginsActionID          = "settings.plugins"
	presentationModeActionID = "view.presentationMode"
	fullScreenActionID       = "window.toggleFullScreen"
	zenModeActionID          = "view.zenMode"
)

type mainToolbarPreferences struct {
	Project bool `json:"project"`
	Branch  bool `json:"branch"`
	Build   bool `json:"build"`
	Run     bool `json:"run"`
	Search  bool `json:"search"`
}

var defaultMainToolbarPreferences = mainToolbarPreferences{
	Project: true,
	Branch:  true,
	Build:   true,
	Run:     true,
	Search:  true,
}

func (w *workbench) focusedViewMode() bool {
	return w.distractionFree.Get() || w.presentationMode.Get() || w.zenMode.Get()
}

func (w *workbench) setKeymapProfile(profile string) {
	macOS := w.cx.Env().OS() == core.OSMacOS
	next := switchKeymapProfile(w.keymap.Get(), profile, w.actions, macOS)
	if err := w.keymap.Set(next); err != nil {
		w.storeSetting(err)
	}
}

func (w *workbench) togglePresentationMode() {
	active := !w.presentationMode.Get()
	w.presentationMode.Set(active)
	w.refreshEditorTabs(func(b *buffer) bool {
		return b.input == nil && b.image == nil && b.hex == nil
	})
	tree := w.project.Get()
	if active && tree != nil {
		tr := locales.For(w.cx)
		w.notifyGroup(tree, notificationDistractionFree, icons.Info,
			tr.ViewPresentationTitle(), tr.ViewPresentationExitHint(),
			notificationAction{label: tr.ViewExitPresentationMode(), run: func() { w.runAction(presentationModeActionID) }})
	}
	w.cx.Post(w.focusActiveEditor)
}

func (w *workbench) toggleFullScreen() {
	w.fullScreen.Set(!w.fullScreen.Get())
	desktop.ToggleFullScreen(w.cx)
}

func (w *workbench) viewModeActions() actionCatalog {
	view := locales.Messages.ViewMenu
	needsWorkspace := func(tr locales.Messages) string {
		if w.project.Get() == nil && !w.lightEdit.Get() {
			return tr.RequiresProject()
		}
		return ""
	}
	fullScreenKey := ""
	if w.cx.Env().OS() == core.OSMacOS {
		fullScreenKey = "mod+ctrl+f"
	}
	return actionCatalog{
		{
			id: presentationModeActionID, menu: view,
			label: func(tr locales.Messages) string {
				if w.presentationMode.Get() {
					return tr.ViewExitPresentationMode()
				}
				return tr.ViewEnterPresentationMode()
			},
			checked: w.presentationMode.Get,
			reason:  needsWorkspace,
			run:     w.togglePresentationMode,
		},
		{
			id: fullScreenActionID, menu: view, shortcut: fullScreenKey,
			label: func(tr locales.Messages) string {
				if w.fullScreen.Get() {
					return tr.ViewExitFullScreen()
				}
				return tr.ViewEnterFullScreen()
			},
			checked: w.fullScreen.Get,
			run:     w.toggleFullScreen,
		},
		{
			id: zenModeActionID, menu: view,
			label: func(tr locales.Messages) string {
				if w.zenMode.Get() {
					return tr.ViewExitZenMode()
				}
				return tr.ViewEnterZenMode()
			},
			checked: w.zenMode.Get,
			reason:  needsWorkspace,
			run:     w.toggleZenMode,
		},
	}
}
