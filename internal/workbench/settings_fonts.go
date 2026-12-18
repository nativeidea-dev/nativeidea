package workbench

import (
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/locales"
)

type interfaceFontPreferences struct {
	Custom           bool
	Family, Fallback string
}

var settingsInterfaceSize = core.NewKey[func() core.Points]("settings interface size", nil)

func settingsSmallFontSize(cx *core.Scope) core.Points {
	if size := settingsInterfaceSize.Use(cx); size != nil {
		return max(1, size()-1)
	}
	return labelSize
}

func (p interfaceFontPreferences) fontFamily() string {
	if !p.Custom {
		return uiFont
	}
	family := strings.TrimSpace(p.Family)
	if family == "" {
		family = uiFont
	}
	if fallback := strings.TrimSpace(p.Fallback); fallback != "" {
		family += ", " + fallback
	}
	return family
}

func settingsFieldStyle(cx *core.Scope) core.Style {
	p := cx.Palette()
	return core.Style{Background: p.Colors["field"], BorderColor: p.Colors["fieldBorder"],
		Color: p.Colors["strong"], PlaceholderColor: p.Colors["textMuted"],
		FocusVisible: &core.Style{BorderColor: p.Focus, OutlineColor: p.Focus, OutlineWidth: 1},
		Disabled:     &core.Style{Color: p.Colors["faint"], BorderColor: p.Colors["line"]}}
}

func settingsFontStyle(p appearancePreferences) core.Style {
	size := bodySize
	if p.font.Custom {
		size = p.fontSize
	}
	style := core.Style{FontFamily: p.font.fontFamily(), FontSize: core.Points(size)}
	if p.font.Custom {
		style.FontWeight = core.FontWeightNormal
	}
	return style
}

func settingsUIFontFields(cx *core.Scope, draft *core.Signal[appearancePreferences]) core.Node {
	tr := locales.For(cx)
	disabled := func() bool { return !draft.Get().font.Custom }
	families, loading, refresh := newSettingsFontCatalog(cx)
	field := func(id string, label func() string, value func(*interfaceFontPreferences) *string, optional bool) core.Node {
		return settingsFontFamilyControl(cx, "settings.appearance."+id, label, func() string {
			font := draft.Get().font
			return *value(&font)
		}, func(text string) {
			draft.Update(func(p appearancePreferences) appearancePreferences {
				*value(&p.font) = text
				return p
			})
		}, families.Get, optional, disabled, loading.Get, refresh)
	}
	const id = "settings.appearance."
	selectFont := appearanceToggle(cx, draft, "customFont", tr.SettingsUseCustomFont, nil, func(p *appearancePreferences) *bool { return &p.font.Custom })
	family := field("fontFamily", tr.SettingsUIFontFamily,
		func(p *interfaceFontPreferences) *string { return &p.Family }, false)
	fallback := field("fontFallback", tr.SettingsFallbackFont,
		func(p *interfaceFontPreferences) *string { return &p.Fallback }, true)
	size := ui.NumberInput{TestID: id + "fontSize", LabelFunc: tr.WelcomeIDEFontSize, Min: 10, Max: 18,
		Step: 1, HideSteppers: true, Disabled: disabled, Style: core.Style{Width: core.Pt(64), Height: core.Pt(28)},
		Value: func() float64 { return float64(draft.Get().fontSize) },
		OnChange: func(size float64) {
			draft.Update(func(p appearancePreferences) appearancePreferences {
				p.fontSize = int(size)
				return p
			})
		}}
	return core.View{Style: core.Style{Gap: 4, MaxWidth: core.Pct(100)}, Children: []core.Node{
		core.View{Style: row.Merge(core.Style{AlignItems: core.AlignStart, Gap: 8, Wrap: core.Wrap}), Children: []core.Node{
			core.View{Style: core.Style{Width: core.Pt(127), MinHeight: core.Pt(28), JustifyContent: core.JustifyCenter}, Children: []core.Node{selectFont}},
			family,
			core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{core.Text{ContentFunc: tr.SettingsUIFontSizeLabel}, size}},
		}},
		labeledField(123, tr.SettingsFallbackFont, fallback),
	}}
}
