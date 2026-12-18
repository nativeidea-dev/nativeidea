package workbench

import (
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type appearanceAccessibility struct {
	RedGreenVision, ReduceMotion bool
}

type contrastScrollbars struct {
	always bool
}

func (b contrastScrollbars) Scrollbar(cx *core.Scope, ref *core.Ref, horizontal bool) core.Node {
	theme := ui.ScrollbarTheme(cx)
	if b.always {
		theme.Mode = base.ScrollbarAlways
	}
	ink := func() core.Style {
		color := uint32(0)
		if cx.Dark() {
			color = 0xffffff
		}
		hover := &core.Style{Background: core.RGBA(color, .7)}
		return core.Style{Background: core.RGBA(color, .5), Hover: hover, Active: hover}
	}
	theme.Vertical.ThumbStyleFunc, theme.Horizontal.ThumbStyleFunc = ink, ink
	return theme.Scrollbar(cx, ref, horizontal)
}

func applyScrollbarContrast(cx *core.Scope, high, settings bool) {
	if high {
		cx.SetScrollbars(contrastScrollbars{always: settings})
	} else if settings {
		theme := ui.ScrollbarTheme(cx)
		theme.Mode = base.ScrollbarAlways
		base.SetScrollbarTheme(cx, theme)
	} else {
		cx.SetScrollbars(nil)
	}
}

func settingsAccessibility(cx *core.Scope, draft *core.Signal[appearancePreferences]) []core.Node {
	tr := locales.For(cx)
	reduceMotion := welcomeCheckbox(cx, "settings.appearance.reduceMotion", tr.SettingsReduceMotion,
		func() bool { return cx.Env().ReduceMotion() || draft.Get().accessibility.ReduceMotion }, func(value bool) {
			draft.Update(func(p appearancePreferences) appearancePreferences { p.accessibility.ReduceMotion = value; return p })
		})
	reduceMotion.Disabled = cx.Env().ReduceMotion
	return []core.Node{
		appearanceToggle(cx, draft, "contrastScrollbars", tr.SettingsContrastScrollbars, nil,
			func(p *appearancePreferences) *bool { return &p.contrastScrollbars }),
		appearanceToggle(cx, draft, "redGreenVision", tr.SettingsRedGreenVision, tr.SettingsRedGreenVisionHint,
			func(p *appearancePreferences) *bool { return &p.accessibility.RedGreenVision }),
		settingsCheckboxHint(cx, reduceMotion, tr.SettingsReduceMotionHint),
	}
}

func (w *workbench) busySpinner(cx *core.Scope, size core.Points, label func() string) core.Node {
	return core.Show{When: func() bool { return w.appearanceAccessibility.Get().ReduceMotion || cx.Env().ReduceMotion() },
		Then: func(cx *core.Scope) core.Node {
			return base.Progress{TestID: "progress.static", LabelFunc: label,
				Indeterminate: func() bool { return true }, TrackStyle: core.Style{Display: core.DisplayNone},
				Children: []core.Node{icons.View(icons.Refresh, size, role(cx, "accent"))}}
		}, Else: func(*core.Scope) core.Node {
			return ui.Spinner{TestID: "progress.animated", Size: size, LabelFunc: label}
		}}
}
