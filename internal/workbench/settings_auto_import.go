package workbench

import (
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/locales"
)

const autoImportSettingsPage = "editor.general.autoImport"

const (
	importsAsk = iota
	importsAlways
	importsNever
)

type autoImportPreferences struct {
	Paste                 int
	Unambiguous, Optimize bool
}

func (w *workbench) autoImportSettingsView(cx *core.Scope, draft *core.Signal[autoImportPreferences]) core.Node {
	tr := locales.For(cx)
	choices := []int{importsAlways, importsAsk, importsNever}
	update := func(change func(*autoImportPreferences)) {
		draft.Update(func(p autoImportPreferences) autoImportPreferences { change(&p); return p })
	}
	check := func(id string, label, hint func() string, field func(*autoImportPreferences) *bool) core.Node {
		box := settingsCheckbox(cx, "settings.autoImport."+id, label, func() bool {
			p := draft.Get()
			return *field(&p)
		}, func(on bool) { update(func(p *autoImportPreferences) { *field(p) = on }) })
		return settingsCheckboxHint(cx, settingsSearchRow(cx, label, box), hint)
	}
	paste := core.View{Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}), Children: []core.Node{
		settingsLabel(cx, settingsLabelWithColon(cx, tr.SettingsImportsOnPaste)),
		w.welcomeSelect(cx, welcomePicker{
			id: "settings.autoImport.paste", label: tr.SettingsImportsOnPaste, minWidth: 180,
			options: []func() string{tr.SettingsImportsAlways, tr.SettingsImportsAsk, tr.SettingsImportsNever},
			selected: func() int {
				switch draft.Get().Paste {
				case importsAlways:
					return 0
				case importsNever:
					return 2
				default:
					return 1
				}
			},
			choose: func(i int) { update(func(p *autoImportPreferences) { p.Paste = choices[i] }) },
		}),
	}}
	return settingsPage(cx, "settings.autoImport", []func() string{tr.EditorSettings, tr.GeneralSettings, tr.SettingsAutoImport},
		settingsSearchRow(cx, tr.SettingsImportsOnPaste, paste),
		check("unambiguous", tr.SettingsUnambiguousImports, tr.SettingsUnambiguousImportsHint, func(p *autoImportPreferences) *bool { return &p.Unambiguous }),
		check("optimize", tr.SettingsOptimizeImportsOnFly, tr.SettingsOptimizeImportsOnFlyHint, func(p *autoImportPreferences) *bool { return &p.Optimize }),
	)
}
