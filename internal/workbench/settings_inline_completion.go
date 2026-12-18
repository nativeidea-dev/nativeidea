package workbench

import (
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/locales"
)

const inlineCompletionSettingsPage = "editor.general.inlineCompletion"

type inlineCompletionPreferences struct {
	Disabled          bool
	OnlyOnPause       bool
	PauseMS           int
	DisabledLanguages string
}

func (p inlineCompletionPreferences) pauseMS() int {
	if p.PauseMS == 0 {
		return 500
	}
	return min(3000, max(0, p.PauseMS))
}

func (p inlineCompletionPreferences) languageEnabled(language string) bool {
	return !slices.Contains(strings.Fields(p.DisabledLanguages), language)
}

func (p *inlineCompletionPreferences) setLanguageEnabled(language string, on bool) {
	ids := strings.Fields(p.DisabledLanguages)
	if on {
		ids = slices.DeleteFunc(ids, func(id string) bool { return id == language })
	} else if !slices.Contains(ids, language) {
		ids = append(ids, language)
		slices.Sort(ids)
	}
	p.DisabledLanguages = strings.Join(ids, " ")
}

func (p inlineCompletionPreferences) enabledFor(language string) bool {
	return !p.Disabled && settingsLanguageSupported(language) && p.languageEnabled(language)
}

func inlineCompletionSettingsView(cx *core.Scope, draft *core.Signal[inlineCompletionPreferences]) core.Node {
	tr := locales.For(cx)
	const prefix = "settings.inlineCompletion"
	update := func(change func(*inlineCompletionPreferences)) {
		draft.Update(func(p inlineCompletionPreferences) inlineCompletionPreferences {
			change(&p)
			return p
		})
	}
	disabled := func() bool { return draft.Get().Disabled }
	enable := settingsCheckbox(cx, prefix+".enabled", tr.SettingsInlineCompletionEnable,
		func() bool { return !draft.Get().Disabled },
		func(on bool) { update(func(p *inlineCompletionPreferences) { p.Disabled = !on }) })
	onlyOnPause := settingsDependentCheckbox(cx,
		settingsCheckbox(cx, prefix+".onlyOnPause", tr.SettingsInlineCompletionOnlyOnPause,
			func() bool { return draft.Get().OnlyOnPause },
			func(on bool) { update(func(p *inlineCompletionPreferences) { p.OnlyOnPause = on }) }),
		disabled)
	pauseDisabled := func() bool { return disabled() || !draft.Get().OnlyOnPause }
	pauseDelay := settingsInteger(cx, prefix+".pauseMs", tr.SettingsInlineCompletionOnlyOnPause, 0, 3000,
		func() int { return draft.Get().pauseMS() },
		func(ms int) { update(func(p *inlineCompletionPreferences) { p.PauseMS = ms }) },
		pauseDisabled)
	return settingsPage(cx, prefix, []func() string{tr.EditorSettings, tr.GeneralSettings, tr.SettingsInlineCompletion},
		core.Text{ContentFunc: tr.SettingsInlineCompletionNote, Style: core.Style{FontSize: labelSize, MaxWidth: core.Pct(100)},
			StyleFunc: ui.Colored(role(cx, "textMuted"))},
		editorSettingsRow(cx, tr.SettingsInlineCompletionEnable, enable),
		core.View{Style: core.Style{AlignSelf: core.AlignStretch, Padding: core.Edges{Left: 20}}, Children: []core.Node{
			editorSettingsRow(cx, tr.SettingsInlineCompletionOnlyOnPause, onlyOnPause, pauseDelay,
				core.Text{Content: "ms", StyleFunc: ui.Colored(role(cx, "textMuted"))}),
		}},
		editorSettingsSection(cx, tr.SettingsInlayHintsLanguages, false,
			settingsLanguageChecklist(cx, prefix+".language.", tr.SettingsInlineCompletionLanguages, disabled,
				func(id string) bool { return draft.Get().languageEnabled(id) },
				func(id string, on bool) { update(func(p *inlineCompletionPreferences) { p.setLanguageEnabled(id, on) }) })),
	)
}
