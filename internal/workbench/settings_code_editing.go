package workbench

import (
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/locales"
)

type codeEditingPreferences struct {
	HideUsages, HideBraceMatch, HideHover, IncludeAllProblems bool
	HideCodeVision, HideDiagnosticSourceOnHover               bool
	HoverDelay                                                int
}

func (p codeEditingPreferences) hoverDelay() int {
	if p.HoverDelay == 0 {
		return 500
	}
	return min(5000, max(100, p.HoverDelay))
}

func codeEditingSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	update := func(change func(*codeEditingPreferences)) {
		d.codeEditing.Update(func(p codeEditingPreferences) codeEditingPreferences {
			change(&p)
			return p
		})
	}
	check := func(id string, label func() string, field func(*codeEditingPreferences) *bool) core.Node {
		return settingsCheckbox(cx, "settings.code-editing."+id, label, func() bool {
			p := d.codeEditing.Get()
			return !*field(&p)
		}, func(v bool) { update(func(p *codeEditingPreferences) { *field(p) = !v }) })
	}
	heading := settingsSectionTitle(cx, tr.SettingsCaretHighlight)
	heading.Style.Margin.Top = 1
	return settingsPage(cx, "settings.code-editing", []func() string{tr.EditorSettings, tr.CodeEditing},
		heading,
		check("usages", tr.SettingsHighlightUsages, func(p *codeEditingPreferences) *bool { return &p.HideUsages }),
		check("braces", tr.SettingsHighlightBraces, func(p *codeEditingPreferences) *bool { return &p.HideBraceMatch }),
		settingsCheckbox(cx, "settings.code-editing.selection-matches", tr.SettingsHighlightSelection,
			func() bool { return !d.markdown.Get().DisableSelectionMatches }, func(on bool) {
				d.markdown.Update(func(p markdownPreferences) markdownPreferences {
					p.DisableSelectionMatches = !on
					return p
				})
			}),
		settingsSectionTitle(cx, tr.SettingsQuickDocumentation),
		check("hover", tr.SettingsQuickDocumentationOnHover, func(p *codeEditingPreferences) *bool { return &p.HideHover }),
		core.View{Style: core.Style{Padding: core.Edges{Left: 20}}, Children: []core.Node{
			labeledField(100, settingsLabelWithColon(cx, tr.SettingsTooltipDelay),
				settingsInteger(cx, "settings.code-editing.hoverDelay", tr.SettingsTooltipDelay, 100, 5000,
					func() int { return d.codeEditing.Get().hoverDelay() }, func(value int) {
						update(func(p *codeEditingPreferences) { p.HoverDelay = value })
					}, func() bool { return d.codeEditing.Get().HideHover }), core.Text{Content: "ms"}),
		}},
		settingsSectionTitle(cx, tr.SettingsErrorHighlighting),
		check("priority", tr.SettingsHighPriorityErrors, func(p *codeEditingPreferences) *bool { return &p.IncludeAllProblems }),
		settingsCheckboxHint(cx,
			check("diagnosticSource", tr.SettingsShowDiagnosticSourceOnHover, func(p *codeEditingPreferences) *bool { return &p.HideDiagnosticSourceOnHover }),
			tr.SettingsShowDiagnosticSourceOnHoverHint),
	)
}
