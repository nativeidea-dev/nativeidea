package workbench

import (
	"slices"
	"strconv"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/locales"
)

var zoomLevels = []int{50, 67, 75, 80, 90, 100, 110, 125, 150, 175, 200, 250, 300}

func (w *workbench) zoomPercent() int { return min(300, max(50, w.uiZoom.Get())) }

func (w *workbench) zoomStyle(cx *core.Scope) core.Style {
	percent := w.zoomPercent()
	if percent == 100 {
		return core.Style{}
	}
	scale := float32(percent) / 100
	size := cx.Env().Window()
	return core.Style{Position: core.Absolute, Top: core.Pt(0), Left: core.Pt(0),
		Width: core.Pt(size.Width / core.Points(scale)), Height: core.Pt(size.Height / core.Points(scale)),
		Transform:       core.Transform{ScaleX: scale, ScaleY: scale},
		TransformOrigin: core.ObjectPosition{X: core.PositionStart, Y: core.PositionStart}}
}

func (w *workbench) zoomActions() actionCatalog {
	return actionCatalog{
		{id: "view.zoomIn", label: locales.Messages.SettingsZoomIn, menu: locales.Messages.ViewMenu,
			keyWhen: core.KeyAlways, shortcut: "ctrl+alt+=", run: func() { w.stepZoom(1) }},
		{id: "view.zoomOut", label: locales.Messages.SettingsZoomOut, menu: locales.Messages.ViewMenu,
			keyWhen: core.KeyAlways, shortcut: "ctrl+alt+-", run: func() { w.stepZoom(-1) }},
		{id: "view.resetZoom", label: locales.Messages.SettingsZoomReset, menu: locales.Messages.ViewMenu,
			keyWhen: core.KeyAlways, shortcut: "ctrl+alt+0", run: func() { w.storeSetting(w.uiZoom.Set(100)) }},
	}
}

func (w *workbench) stepZoom(direction int) {
	index, exact := slices.BinarySearch(zoomLevels, w.zoomPercent())
	if !exact && direction > 0 {
		index--
	}
	next := min(len(zoomLevels)-1, max(0, index+direction))
	w.storeSetting(w.uiZoom.Set(zoomLevels[next]))
}

func (w *workbench) settingsZoom(cx *core.Scope, draft *core.Signal[appearancePreferences]) core.Node {
	tr := locales.For(cx)
	levels := slices.Clone(zoomLevels)
	initial := core.Untracked(cx, func() int { return draft.Get().zoom })
	if _, found := slices.BinarySearch(levels, initial); !found {
		levels = append(levels, initial)
		slices.Sort(levels)
	}
	options := make([]func() string, 0, len(levels))
	for _, level := range levels {
		options = append(options, func() string { return strconv.Itoa(level) + "%" })
	}
	label := func(key string) string { return cx.KeyLabel(w.primaryShortcut(w.actions.byID(key))) }
	width := core.Points(43)
	if cx.Env().Language() == "zh-Hans" {
		width = 26
	}
	return labeledField(width, tr.SettingsZoom, w.welcomeSelect(cx, welcomePicker{
		id: "settings.appearance.zoom", label: tr.SettingsZoom, minWidth: 180,
		options: options, selected: func() int { return slices.Index(levels, draft.Get().zoom) },
		choose: func(index int) {
			draft.Update(func(p appearancePreferences) appearancePreferences { p.zoom = levels[index]; return p })
		},
	}), core.Text{Content: tr.SettingsZoomHint(label("view.zoomIn"), label("view.zoomOut"), label("view.resetZoom")),
		Style: core.Style{FontSize: labelSize, FlexShrink: core.Shrink(1)}, StyleFunc: ui.Colored(role(cx, "textMuted"))})
}
