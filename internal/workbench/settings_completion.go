package workbench

import (
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/locales"
)

const completionSettingsPage = "editor.general.codeCompletion"

type completionPreferences struct {
	IgnoreCase, MatchAll, KeepSingle, Alphabetical, Manual, CommitPunctuation, NoParentheses bool
	Documentation, NoParameters                                                              bool
	DocumentationMS, ParameterMS                                                             int
}

func (p completionPreferences) docsDelay() time.Duration {
	return time.Duration(min(5000, max(0, p.DocumentationMS))) * time.Millisecond
}

func (p completionPreferences) parametersDelay() time.Duration {
	return time.Duration(min(5000, max(0, p.ParameterMS))) * time.Millisecond
}

var defaultCompletionPreferences = completionPreferences{DocumentationMS: 500, ParameterMS: 1000}

func completionSettingsView(cx *core.Scope, draft *core.Signal[completionPreferences]) core.Node {
	tr := locales.For(cx)
	update := func(change func(*completionPreferences)) {
		draft.Update(func(p completionPreferences) completionPreferences { change(&p); return p })
	}
	checkbox := func(id string, label func() string, field func(*completionPreferences) *bool, invert bool) base.Checkbox {
		return settingsCheckbox(cx, "settings.completion."+id, label, func() bool {
			p := draft.Get()
			return *field(&p) != invert
		}, func(enabled bool) { update(func(p *completionPreferences) { *field(p) = enabled != invert }) })
	}
	match := checkbox("matchCase", tr.SettingsCompletionMatchCase, func(p *completionPreferences) *bool { return &p.IgnoreCase }, true)
	matchDisabled := func() bool { return draft.Get().IgnoreCase }
	caseOption := func(id string, label func() string, all bool) core.Node {
		return settingsRadio(cx, "settings.completion."+id, label, func() bool { return draft.Get().MatchAll == all },
			matchDisabled, func() { update(func(p *completionPreferences) { p.MatchAll = all }) })
	}
	typing := checkbox("automatic", tr.SettingsCompletionAutomatic, func(p *completionPreferences) *bool { return &p.Manual }, true)
	punctuation := checkbox("punctuation", tr.SettingsCompletionPunctuation, func(p *completionPreferences) *bool { return &p.CommitPunctuation }, false)
	punctuation.Disabled = func() bool { return draft.Get().Manual }
	delayRow := func(id string, label func() string, on func(*completionPreferences) *bool, milliseconds func(*completionPreferences) *int, invert bool) core.Node {
		checked := func() bool {
			p := draft.Get()
			return *on(&p) != invert
		}
		return core.View{Style: row.Merge(core.Style{Gap: 6, Wrap: core.Wrap}), Children: []core.Node{
			checkbox(id, label, on, invert),
			settingsInteger(cx, "settings.completion."+id+".delay", label, 0, 5000,
				func() int { p := draft.Get(); return *milliseconds(&p) },
				func(ms int) { update(func(p *completionPreferences) { *milliseconds(p) = ms }) },
				func() bool { return !checked() }),
			core.Text{Content: "ms"},
		}}
	}
	return settingsPage(cx, "settings.completion", []func() string{tr.EditorSettings, tr.GeneralSettings, tr.SettingsCodeCompletion},
		core.View{Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}), Children: []core.Node{
			match,
			base.RadioGroup{Label: tr.SettingsCompletionMatchCase(), Style: row.Merge(core.Style{Gap: 16, Wrap: core.Wrap}), Children: []core.Node{
				caseOption("matchFirst", tr.SettingsCompletionFirstLetter, false), caseOption("matchAll", tr.SettingsCompletionAllLetters, true),
			}},
		}},
		settingsCheckboxHint(cx, checkbox("single", tr.SettingsCompletionAutoInsert, func(p *completionPreferences) *bool { return &p.KeepSingle }, true), tr.SettingsCompletionAutoInsertHint),
		settingsCheckboxHint(cx, checkbox("alphabetical", tr.SettingsCompletionAlphabetical, func(p *completionPreferences) *bool { return &p.Alphabetical }, false), tr.SettingsCompletionAlphabeticalHint),
		typing,
		core.View{Style: core.Style{Margin: core.Edges{Left: 20}}, Children: []core.Node{punctuation}},
		delayRow("documentation", tr.SettingsCompletionDocumentation, func(p *completionPreferences) *bool { return &p.Documentation },
			func(p *completionPreferences) *int { return &p.DocumentationMS }, false),
		settingsCheckboxHint(cx, checkbox("parentheses", tr.SettingsCompletionParentheses, func(p *completionPreferences) *bool { return &p.NoParentheses }, true), tr.SettingsCompletionParenthesesHint),
		settingsSectionTitle(cx, tr.SettingsParameterInfo),
		delayRow("parameters", tr.SettingsParameterPopup, func(p *completionPreferences) *bool { return &p.NoParameters },
			func(p *completionPreferences) *int { return &p.ParameterMS }, true),
	)
}
