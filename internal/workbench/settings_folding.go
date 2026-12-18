package workbench

import (
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const foldingSettingsPage = "editor.general.codeFolding"

type foldingPreferences struct {
	HideOutline, AlwaysShowOutline        bool
	KeepHeader, KeepImports, FoldComments bool
	KeepShortBlocks                       bool
}

func (p foldingPreferences) goOptions() workspace.GoFoldOptions {
	return workspace.GoFoldOptions{Header: !p.KeepHeader, Imports: !p.KeepImports,
		Comments: p.FoldComments, ShortBlocks: !p.KeepShortBlocks}
}

func (w *workbench) foldingSettingsView(cx *core.Scope, draft *core.Signal[foldingPreferences]) core.Node {
	tr := locales.For(cx)
	update := func(field func(*foldingPreferences) *bool, value bool) {
		draft.Update(func(p foldingPreferences) foldingPreferences {
			*field(&p) = value
			return p
		})
	}
	check := func(id string, label func() string, field func(*foldingPreferences) *bool, inverted bool) core.Node {
		return settingsCheckbox(cx, "settings.folding."+id, label, func() bool {
			p := draft.Get()
			return *field(&p) != inverted
		}, func(v bool) { update(field, v != inverted) })
	}
	return settingsPage(cx, "settings.folding", []func() string{tr.EditorSettings, tr.GeneralSettings, tr.SettingsCodeFolding},
		core.View{Style: row.Merge(core.Style{Gap: 6, Wrap: core.Wrap}), Children: []core.Node{
			check("outline", tr.SettingsFoldingOutline, func(p *foldingPreferences) *bool { return &p.HideOutline }, true),
			w.welcomeSelect(cx, welcomePicker{id: "settings.folding.visibility", label: tr.SettingsFoldingVisibility,
				minWidth: 90, disabled: func() bool { return draft.Get().HideOutline },
				options: []func() string{tr.SettingsFoldingOnHover, tr.SettingsFoldingAlways}, selected: func() int {
					if draft.Get().AlwaysShowOutline {
						return 1
					}
					return 0
				}, choose: func(i int) { update(func(p *foldingPreferences) *bool { return &p.AlwaysShowOutline }, i == 1) }}),
		}},
		settingsSectionTitle(cx, tr.SettingsFoldByDefault),
		check("header", tr.SettingsFoldingHeader, func(p *foldingPreferences) *bool { return &p.KeepHeader }, true),
		check("imports", tr.SettingsFoldingImports, func(p *foldingPreferences) *bool { return &p.KeepImports }, true),
		check("comments", tr.SettingsFoldingComments, func(p *foldingPreferences) *bool { return &p.FoldComments }, false),
		check("goShortBlocks", tr.SettingsFoldingShortBlocks, func(p *foldingPreferences) *bool { return &p.KeepShortBlocks }, true),
	)
}
