package workbench

import (
	"errors"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/updates"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type toolDownloadPreferences struct {
	GitHubMirror             string `json:"githubMirror"`
	ConfiguredRegistriesOnly bool   `json:"configuredRegistriesOnly,omitempty"`
}

func normalizeToolDownloadPreferences(p toolDownloadPreferences) toolDownloadPreferences {
	p.GitHubMirror = strings.TrimSpace(p.GitHubMirror)
	return p
}

func (w *workbench) applyToolDownloadSettings(d *settingsDialog) error {
	prefs := normalizeToolDownloadPreferences(d.toolDownloads.Get())
	if prefs == d.savedToolDownloads {
		return nil
	}
	if _, err := updates.ParseMirrorPrefixes(prefs.GitHubMirror); err != nil {
		return errors.New(locales.For(w.cx).SettingsDownloadMirrorInvalid(w.reason(err)))
	}
	if err := w.toolDownloads.Set(prefs); err != nil {
		return err
	}
	d.savedToolDownloads = prefs
	d.toolDownloads.Set(prefs)
	return nil
}

func (w *workbench) downloadMirrorsSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	input := core.Input{TestID: "settings.downloadMirrors.githubMirror", LabelFunc: tr.SettingsDownloadMirrorPrefix,
		Placeholder: "https://gh-proxy.com/", NoAutoCorrect: true,
		Value: func() string { return d.toolDownloads.Get().GitHubMirror },
		OnChange: func(value string) {
			d.toolDownloads.Update(func(prefs toolDownloadPreferences) toolDownloadPreferences {
				prefs.GitHubMirror = value
				return prefs
			})
		},
		Style:     core.Style{Width: core.Pt(320), MaxWidth: core.Pct(100), MinWidth: core.Pt(0), Height: core.Pt(28), FlexShrink: core.Shrink(1), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
		StyleFunc: func() core.Style { return settingsFieldStyle(cx) }}
	hint := core.View{Style: row.Merge(core.Style{AlignItems: core.AlignStart, Gap: 6, MaxWidth: core.Pct(100)}), Children: []core.Node{
		core.View{Style: core.Style{Padding: core.Edges{Top: 2}, FlexShrink: core.NoShrink}, Children: []core.Node{icons.View(icons.Info, 14, role(cx, "textMuted"))}},
		core.Text{ContentFunc: tr.SettingsDownloadMirrorHint, Style: core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), LineHeight: 17},
			StyleFunc: ui.Colored(role(cx, "textMuted"))},
	}}
	control := core.View{Style: core.Style{Direction: core.Column, AlignItems: core.AlignStart, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 6},
		Children: []core.Node{input, hint}}
	return settingsPage(cx, downloadMirrorsSettingsPage,
		[]func() string{tr.ToolsMenu, tr.SettingsDownloadMirrors},
		settingsSectionTitle(cx, tr.SettingsDownloadMirrorSection),
		labeledField(202, settingsLabelWithColon(cx, tr.SettingsDownloadMirrorPrefix), control),
		settingsSectionTitle(cx, tr.SettingsDownloadPackageRegistries),
		settingsCheckboxHint(cx,
			settingsCheckbox(cx, "settings.downloadMirrors.configuredRegistriesOnly", tr.SettingsDownloadConfiguredRegistriesOnly,
				func() bool { return d.toolDownloads.Get().ConfiguredRegistriesOnly },
				func(on bool) {
					d.toolDownloads.Update(func(prefs toolDownloadPreferences) toolDownloadPreferences {
						prefs.ConfiguredRegistriesOnly = on
						return prefs
					})
				}),
			tr.SettingsDownloadConfiguredRegistriesOnlyHint),
	)
}
