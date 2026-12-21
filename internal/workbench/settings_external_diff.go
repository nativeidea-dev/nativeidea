package workbench

import (
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/locales"
)

type externalDiffPreferences struct {
	Enabled    bool   `json:"enabled"`
	Path       string `json:"path"`
	Parameters string `json:"parameters"`
}

var defaultExternalDiffPreferences = externalDiffPreferences{Parameters: "%1 %2 %3"}

func normalizeExternalDiffPreferences(preferences externalDiffPreferences) externalDiffPreferences {
	preferences.Path = strings.TrimSpace(preferences.Path)
	return preferences
}

func (w *workbench) applyExternalDiffSettings(d *settingsDialog) error {
	preferences := normalizeExternalDiffPreferences(d.externalDiff.Get())
	if preferences == d.savedExternalDiff {
		return nil
	}
	if err := w.externalDiff.Set(preferences); err != nil {
		return err
	}
	d.savedExternalDiff = preferences
	d.externalDiff.Set(preferences)
	return nil
}

func (w *workbench) externalDiffSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	textField := func(id string, label func() string, value func(externalDiffPreferences) string,
		set func(*externalDiffPreferences, string), placeholder string) core.Node {
		input := core.Input{TestID: "settings.externalDiff." + id, LabelFunc: label, Placeholder: placeholder,
			Value: func() string { return value(d.externalDiff.Get()) }, OnChange: func(text string) {
				d.externalDiff.Update(func(preferences externalDiffPreferences) externalDiffPreferences {
					set(&preferences, text)
					return preferences
				})
			}, NoAutoCorrect: true,
			Style: core.Style{Width: core.Pt(360), MaxWidth: core.Pct(100), MinWidth: core.Pt(0), Height: core.Pt(28),
				FlexShrink: core.Shrink(1), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4,
				FontFamily: codeFont},
			StyleFunc: func() core.Style { return settingsFieldStyle(cx) }}
		return settingsSearchRow(cx, label, labeledField(170, settingsLabelWithColon(cx, label), input))
	}
	enabledCheck := settingsCheckbox(cx, "settings.externalDiff.enabled",
		tr.SettingsExternalDiffEnabled, func() bool { return d.externalDiff.Get().Enabled }, func(value bool) {
			d.externalDiff.Update(func(preferences externalDiffPreferences) externalDiffPreferences {
				preferences.Enabled = value
				return preferences
			})
		})
	enabled := settingsSearchRow(cx, tr.SettingsExternalDiffEnabled, settingsCheckboxHint(cx, enabledCheck, tr.SettingsExternalDiffOfferHint))
	path := textField("path", tr.SettingsExternalDiffPath, func(preferences externalDiffPreferences) string {
		return preferences.Path
	}, func(preferences *externalDiffPreferences, value string) { preferences.Path = value }, "/usr/local/bin/bcomp")
	hint := core.Text{ContentFunc: tr.SettingsExternalDiffHint, Style: core.Style{FontSize: labelSize, MinWidth: core.Pt(0), MaxWidth: core.Pt(520), FlexShrink: core.Shrink(1), LineHeight: 17},
		StyleFunc: ui.Colored(role(cx, "textMuted"))}
	parametersInput := core.Input{
		TestID: "settings.externalDiff.parameters", LabelFunc: tr.SettingsExternalDiffParameters, Placeholder: "%1 %2 %3", NoAutoCorrect: true,
		Value: func() string { return d.externalDiff.Get().Parameters },
		OnChange: func(value string) {
			d.externalDiff.Update(func(preferences externalDiffPreferences) externalDiffPreferences {
				preferences.Parameters = value
				return preferences
			})
		},
		Style: core.Style{Width: core.Pt(380), MaxWidth: core.Pct(100), Height: core.Pt(28), MinWidth: core.Pt(0),
			FlexShrink: core.Shrink(1), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4,
			FontFamily: codeFont},
		StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
	}
	parameters := settingsSearchRow(cx, tr.SettingsExternalDiffParameters,
		labeledField(170, settingsLabelWithColon(cx, tr.SettingsExternalDiffParameters),
			core.View{Style: core.Style{Direction: core.Column, Gap: 4, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: []core.Node{parametersInput, hint}}))
	return settingsPage(cx, externalDiffSettingsPage,
		[]func() string{tr.ToolsMenu, tr.SettingsExternalDiffTools},
		enabled, path, parameters,
	)
}
