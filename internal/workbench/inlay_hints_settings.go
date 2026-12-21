package workbench

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/filetypes"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const inlayHintPreferencesVersion = 3

type inlayHintPreferences struct {
	Version                  int
	Enabled                  bool
	Types                    bool
	JSTypes                  bool
	ParameterNames           bool
	ClosingLabels            bool
	OtherHints               bool
	DisabledLanguages        []string
	CodeVisionUsages         bool
	CodeVisionNoUsages       bool
	CodeVisionAuthor         bool
	CodeVisionUsagesPosition string
	CodeVisionAuthorPosition string
	LegacyGoEnabled          bool `json:"-"`
}

var defaultInlayHintPreferences = inlayHintPreferences{
	Version: inlayHintPreferencesVersion, Enabled: true, LegacyGoEnabled: true,
	Types: true, JSTypes: true, ParameterNames: true, ClosingLabels: true, OtherHints: true,
	CodeVisionUsages: true, CodeVisionNoUsages: true, CodeVisionAuthor: true,
	CodeVisionUsagesPosition: "top", CodeVisionAuthorPosition: "top",
}

func (p *inlayHintPreferences) UnmarshalJSON(data []byte) error {
	type storedPreferences inlayHintPreferences
	var stored storedPreferences
	if err := json.Unmarshal(data, &stored); err != nil {
		return err
	}
	var legacy struct {
		GoEnabled *bool
		JSTypes   *bool
	}
	if err := json.Unmarshal(data, &legacy); err != nil {
		return err
	}
	stored.LegacyGoEnabled = legacy.GoEnabled == nil || *legacy.GoEnabled
	if legacy.JSTypes == nil {
		stored.JSTypes = true
	}
	*p = inlayHintPreferences(stored)
	return nil
}

func normalizeInlayHintPreferences(p inlayHintPreferences) inlayHintPreferences {
	if p.Version == 1 {
		p.CodeVisionUsages, p.CodeVisionNoUsages, p.CodeVisionAuthor = true, true, true
		p.CodeVisionUsagesPosition, p.CodeVisionAuthorPosition = "top", "top"
		p.Version = 2
	}
	if p.Version == 2 {
		if !p.LegacyGoEnabled && !slices.Contains(p.DisabledLanguages, "go") {
			p.DisabledLanguages = append(p.DisabledLanguages, "go")
		}
		p.Version = inlayHintPreferencesVersion
	}
	if p.Version != inlayHintPreferencesVersion {
		return defaultInlayHintPreferences
	}
	p.DisabledLanguages = normalizeInlayHintDisabledLanguages(p.DisabledLanguages)
	for _, position := range []*string{&p.CodeVisionUsagesPosition, &p.CodeVisionAuthorPosition} {
		if *position != "top" && *position != "right" {
			*position = "top"
		}
	}
	return p
}

func normalizeInlayHintDisabledLanguages(languages []string) []string {
	result := make([]string, 0, len(languages))
	for _, language := range languages {
		language = strings.TrimSpace(language)
		if language != "" && !slices.Contains(result, language) {
			result = append(result, language)
		}
	}
	slices.Sort(result)
	return result
}

func (p inlayHintPreferences) inlayHintsLanguageEnabled(language string) bool {
	return !slices.Contains(p.DisabledLanguages, language)
}

func cloneInlayHintPreferences(p inlayHintPreferences) inlayHintPreferences {
	p.DisabledLanguages = slices.Clone(p.DisabledLanguages)
	return p
}

func equalInlayHintPreferences(a, b inlayHintPreferences) bool {
	return a.Version == b.Version && a.Enabled == b.Enabled && a.Types == b.Types && a.JSTypes == b.JSTypes &&
		a.ParameterNames == b.ParameterNames && a.ClosingLabels == b.ClosingLabels && a.OtherHints == b.OtherHints &&
		a.CodeVisionUsages == b.CodeVisionUsages && a.CodeVisionNoUsages == b.CodeVisionNoUsages &&
		a.CodeVisionAuthor == b.CodeVisionAuthor && a.CodeVisionUsagesPosition == b.CodeVisionUsagesPosition &&
		a.CodeVisionAuthorPosition == b.CodeVisionAuthorPosition && a.LegacyGoEnabled == b.LegacyGoEnabled &&
		slices.Equal(a.DisabledLanguages, b.DisabledLanguages)
}

func (d *settingsDialog) updateInlayHints(change func(*inlayHintPreferences)) {
	d.inlayHints.Update(func(p inlayHintPreferences) inlayHintPreferences {
		p = normalizeInlayHintPreferences(p)
		change(&p)
		return p
	})
}

func setInlayHintLanguage(disabled []string, language string, enabled bool) []string {
	disabled = slices.Clone(disabled)
	if enabled {
		return normalizeInlayHintDisabledLanguages(slices.DeleteFunc(disabled, func(id string) bool { return id == language }))
	}
	if !slices.Contains(disabled, language) {
		disabled = append(disabled, language)
	}
	return normalizeInlayHintDisabledLanguages(disabled)
}

func (w *workbench) inlayHintsSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	prefix := "settings.inlayHints"
	checkbox := func(id string, label func() string, checked func() bool, change func(bool), disabled func() bool) core.Node {
		check := settingsCheckbox(cx, prefix+"."+id, label, checked, change)
		if id != "enabled" {
			check.Style.MinHeight = core.Pt(26)
		}
		return settingsDependentCheckbox(cx, check, disabled)
	}
	master := checkbox("enabled", tr.SettingsInlayHintsEnabled,
		func() bool { return d.inlayHints.Get().Enabled },
		func(on bool) { d.updateInlayHints(func(p *inlayHintPreferences) { p.Enabled = on }) }, nil)
	codeVision := checkbox("codeVision", tr.SettingsInlayHintsShowCodeVision,
		func() bool { return !d.codeEditing.Get().HideCodeVision }, func(on bool) {
			d.codeEditing.Update(func(p codeEditingPreferences) codeEditingPreferences {
				p.HideCodeVision = !on
				return p
			})
		}, nil)
	visionDisabled := func() bool { return d.codeEditing.Get().HideCodeVision }
	kind := func(id string, label func() string, field func(*inlayHintPreferences) *bool) core.Node {
		return checkbox(id, label, func() bool { p := d.inlayHints.Get(); return *field(&p) }, func(on bool) {
			d.updateInlayHints(func(p *inlayHintPreferences) { *field(p) = on })
		}, visionDisabled)
	}
	position := func(id string, field func(*inlayHintPreferences) *string, disabled func() bool) core.Node {
		view := editorSettingsRow(cx, tr.SettingsCodeVisionPosition,
			settingsLabel(cx, settingsLabelWithColon(cx, tr.SettingsCodeVisionPosition)),
			w.welcomeSelect(cx, welcomePicker{id: prefix + "." + id, label: tr.SettingsCodeVisionPosition,
				minWidth: 180, disabled: disabled,
				options: []func() string{tr.SettingsCodeVisionTop, tr.SettingsCodeVisionRight},
				selected: func() int {
					p := d.inlayHints.Get()
					if *field(&p) == "right" {
						return 1
					}
					return 0
				},
				choose: func(i int) {
					d.updateInlayHints(func(p *inlayHintPreferences) { *field(p) = []string{"top", "right"}[i] })
				},
			})).(core.View)
		view.Style.Padding = core.Symmetric(2, 6)
		return view
	}
	usagesDisabled := func() bool { return visionDisabled() || !d.inlayHints.Get().CodeVisionUsages }
	authorDisabled := func() bool { return visionDisabled() || !d.inlayHints.Get().CodeVisionAuthor }
	indent := func(children ...core.Node) core.Node {
		return core.View{Style: core.Style{Padding: core.Edges{Left: 20}, AlignSelf: core.AlignStretch}, Children: children}
	}
	noUsages := checkbox("codeVisionNoUsages", tr.SettingsCodeVisionNoUsages,
		func() bool { return d.inlayHints.Get().CodeVisionNoUsages },
		func(on bool) { d.updateInlayHints(func(p *inlayHintPreferences) { p.CodeVisionNoUsages = on }) }, usagesDisabled)
	return paddedSettingsPage(prefix, settingsBreadcrumb(cx, tr.EditorSettings, tr.SettingsInlayHints),
		core.Edges{Top: 6, Left: 40, Right: 30, Bottom: 20},
		master,
		inlayHintsExamplesView(cx, d),
		editorSettingsSection(cx, tr.SettingsInlayHintsCodeVision, false, codeVision,
			indent(kind("codeVisionUsages", tr.SettingsCodeVisionUsages, func(p *inlayHintPreferences) *bool { return &p.CodeVisionUsages }),
				indent(position("codeVisionUsagesPosition", func(p *inlayHintPreferences) *string { return &p.CodeVisionUsagesPosition }, usagesDisabled), noUsages),
				kind("codeVisionAuthor", tr.SettingsCodeVisionAuthor, func(p *inlayHintPreferences) *bool { return &p.CodeVisionAuthor }),
				indent(position("codeVisionAuthorPosition", func(p *inlayHintPreferences) *string { return &p.CodeVisionAuthorPosition }, authorDisabled)))),
		editorSettingsSection(cx, tr.SettingsInlayHintsLanguages, false, inlayHintLanguagesView(cx, d)),
	)
}

func inlayHintLanguages() []filetypes.Language {
	return settingsLanguageCatalog()
}

func inlayHintLanguagesView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	return settingsLanguageChecklist(cx, "settings.inlayHints.language.", tr.SettingsInlayHintsForLanguages,
		func() bool { return !d.inlayHints.Get().Enabled },
		func(id string) bool { return d.inlayHints.Get().inlayHintsLanguageEnabled(id) },
		func(id string, enabled bool) {
			d.updateInlayHints(func(p *inlayHintPreferences) {
				p.DisabledLanguages = setInlayHintLanguage(p.DisabledLanguages, id, enabled)
			})
		})
}
