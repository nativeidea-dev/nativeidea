package workbench

import (
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nativeidea-dev/nativeidea/internal/vim"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	vimToggleID         = "vim.toggle"
	vimReloadID         = "vim.reloadRC"
	vimSettingsActionID = "vim.settings"
)

func (w *workbench) vimActions() actionCatalog {
	return actionCatalog{
		{id: vimToggleID, label: locales.Messages.VimSettings, menu: locales.Messages.ToolsMenu,
			checked: func() bool { return w.vimSettings.Get().Enabled }, run: w.toggleVim},
		{id: vimReloadID, label: locales.Messages.VimReloadConfiguration, menu: locales.Messages.ToolsMenu,
			run: w.reloadVimRC},
		{id: vimSettingsActionID, label: locales.Messages.VimSettingsAction, menu: locales.Messages.ToolsMenu,
			run: func() { w.showSettingsPage(vimSettingsPage) }},
	}
}

func (w *workbench) toggleVim() {
	settings := vim.NormalizeSettings(w.vimSettings.Get())
	settings.Enabled = !settings.Enabled
	if err := w.vimSettings.Set(settings); err != nil {
		w.storeSetting(err)
		return
	}
	if settings.Enabled {
		w.reloadVimRC()
	}
}

func (w *workbench) reloadVimRC() {
	w.vimRCGeneration++
	generation := w.vimRCGeneration
	go func() {
		status := vim.ReadRCFile()
		w.cx.Post(func() {
			if w.disposed || generation != w.vimRCGeneration {
				return
			}
			w.vimRC.Set(status)
		})
	}()
}

func (w *workbench) vimStatus(cx *core.Scope, b *buffer) core.Node {
	tr := locales.For(cx)
	label := func() string {
		if !w.vimSettings.Get().Enabled {
			return tr.VimSettings()
		}
		mode := b.vimMode.Get()
		if mode == "" {
			mode = "normal"
		}
		return strings.ToUpper(mode)
	}
	button := base.Button{TestID: "vim.status", LabelFunc: label, Tooltip: core.Text{ContentFunc: tr.VimSettings},
		StyleFunc: func() core.Style { return statusBarButtonStyle(cx, w.metrics().status) },
		Children:  []core.Node{core.Text{ContentFunc: label, StyleFunc: func() core.Style { return w.textStyle(labelSize).Merge(core.Style{FontFamily: "monospace"}) }}}}
	return core.Func(func(cx *core.Scope) core.Node {
		menu := newPopupMenu(cx)
		return menu.anchorButton(cx, button, func() []contextMenuItem {
			return popupMenuItems([]desktop.MenuItem{
				w.menuAction(tr, vimToggleID),
				w.menuAction(tr, vimReloadID),
				w.menuAction(tr, vimSettingsActionID),
			})
		}, core.Overlay{Placement: core.PlaceTop, Align: core.AlignEnd, Offset: 4})
	})
}
