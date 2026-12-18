package workbench

import (
	"slices"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/locales"
)

const languageSettingsPage = "language-and-region"

func (w *workbench) languageSettingsView(cx *core.Scope, draft *core.Signal[string]) core.Node {
	tr := locales.For(cx)
	languages := []string{"en", "zh-Hans"}
	options := []func() string{func() string { return "English" }, func() string { return "简体中文 (Chinese, Simplified)" }}
	picker := w.welcomeSelect(cx, welcomePicker{
		id: "settings.language.select", label: tr.SettingsLanguage, options: options, minWidth: 218,
		selected: func() int { return slices.Index(languages, draft.Get()) },
		choose:   func(index int) { draft.Set(languages[index]) },
	})
	labelWidth := core.Points(59)
	if i18n.Language(cx) == "zh-Hans" {
		labelWidth = 26
	}
	return settingsPage(cx, "settings.language", []func() string{tr.AppearanceAndBehavior, tr.SystemSettings, tr.SettingsLanguageAndRegion},
		labeledField(labelWidth, tr.SettingsLanguage,
			core.View{Style: core.Style{Gap: 4, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), AlignItems: core.AlignStart}, Children: []core.Node{
				picker,
				core.Text{ContentFunc: tr.SettingsLanguageHint, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			}}),
	)
}
