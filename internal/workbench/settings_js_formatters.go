package workbench

import (
	"maps"
	"path/filepath"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	prettierSettingsPage = "languages.javascript.prettier"
	oxfmtSettingsPage    = "languages.javascript.oxfmt"
	biomeSettingsPage    = "languages.javascript.biome"
	dprintSettingsPage   = "languages.javascript.dprint"
)

type jsFormattersSettings struct {
	Global   workspace.JSFormattersSettings
	Projects map[string]workspace.JSFormattersSettings
}

type jsFormattersSettingsDraft struct {
	Global, Project               workspace.JSFormattersSettings
	ProjectScope, ProjectOverride bool
}

func defaultJSFormattersSettings() jsFormattersSettings {
	return jsFormattersSettings{
		Global:   workspace.DefaultJSFormattersSettings(),
		Projects: map[string]workspace.JSFormattersSettings{},
	}
}

func cloneJSFormattersSettings(settings jsFormattersSettings) jsFormattersSettings {
	settings.Global = workspace.NormalizeJSFormattersSettings(settings.Global)
	settings.Projects = maps.Clone(settings.Projects)
	if settings.Projects == nil {
		settings.Projects = make(map[string]workspace.JSFormattersSettings)
	}
	for root, prefs := range settings.Projects {
		settings.Projects[root] = workspace.NormalizeJSFormattersSettings(prefs)
	}
	return settings
}

func (w *workbench) jsFormattersSettingsDraft(root string) jsFormattersSettingsDraft {
	settings := cloneJSFormattersSettings(w.jsFormattersPreferences.Get())
	project, overridden := settings.Projects[root]
	if !overridden {
		project = settings.Global
	}
	return jsFormattersSettingsDraft{
		Global:          settings.Global,
		Project:         project,
		ProjectScope:    root != "",
		ProjectOverride: overridden,
	}
}

func (draft jsFormattersSettingsDraft) dirty(saved jsFormattersSettingsDraft) bool {
	return draft.Global != saved.Global || draft.ProjectOverride != saved.ProjectOverride ||
		draft.ProjectOverride && draft.Project != saved.Project
}

func jsFormattersSettingsDraftEqual(a, b jsFormattersSettingsDraft) bool {
	return a.Global == b.Global && a.Project == b.Project &&
		a.ProjectScope == b.ProjectScope && a.ProjectOverride == b.ProjectOverride
}

func (w *workbench) effectiveJSFormattersPreferences(root string) workspace.JSFormattersSettings {
	settings := cloneJSFormattersSettings(w.jsFormattersPreferences.Get())
	if prefs, ok := settings.Projects[root]; root != "" && ok {
		return prefs
	}
	return settings.Global
}

func formatterHasLanguage(csv, lang string) bool {
	for part := range strings.SplitSeq(csv, ",") {
		if strings.TrimSpace(part) == lang {
			return true
		}
	}
	return false
}

func formatterToggleLanguage(csv, lang string, on bool) string {
	var out []string
	for part := range strings.SplitSeq(csv, ",") {
		p := strings.TrimSpace(part)
		if p == "" || p == lang {
			continue
		}
		out = append(out, p)
	}
	if on {
		out = append(out, lang)
	}
	return strings.Join(out, ",")
}

var formatterLanguageLabels = map[string]string{
	"markdown":        "Markdown, MDX",
	"yaml":            "YAML",
	"css":             "CSS",
	"scss":            "SCSS",
	"less":            "Less",
	"html":            "HTML",
	"graphql":         "GraphQL",
	"javascript":      "JavaScript",
	"javascriptreact": "JavaScript JSX",
	"typescript":      "TypeScript",
	"typescriptreact": "TypeScript JSX",
	"json":            "JSON",
	"jsonc":           "JSON with Comments",
	"vue":             "Vue",
	"python":          "Python",
}

func jsFormatterValidationError(tr locales.Messages, mode, manualPath, fileGlob string) string {
	return ""
}

func hasInvalidJSFormatterDraft(d *settingsDialog) bool {
	return false
}

func (w *workbench) applyJSFormattersSettings(d *settingsDialog) error {
	next, saved := d.jsFormatters.Get(), d.savedJSFormatters
	if !next.dirty(saved) {
		return nil
	}
	settings := cloneJSFormattersSettings(w.jsFormattersPreferences.Get())
	if next.Global != saved.Global {
		settings.Global = workspace.NormalizeJSFormattersSettings(next.Global)
	}
	if d.projectRoot != "" && (next.ProjectOverride != saved.ProjectOverride ||
		next.ProjectOverride && next.Project != saved.Project) {
		prefs := workspace.NormalizeJSFormattersSettings(next.Project)
		if !next.ProjectOverride || prefs == settings.Global {
			delete(settings.Projects, d.projectRoot)
		} else {
			settings.Projects[d.projectRoot] = prefs
		}
	}
	if err := w.jsFormattersPreferences.Set(settings); err != nil {
		return err
	}
	d.savedJSFormatters = w.jsFormattersSettingsDraft(d.projectRoot)
	d.savedJSFormatters.ProjectScope = next.ProjectScope
	d.jsFormatters.Set(d.savedJSFormatters)
	w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
	return nil
}

func (w *workbench) jsFormatterDraftHelpers(d *settingsDialog) (
	read func() workspace.JSFormattersSettings,
	change func(func(*workspace.JSFormattersSettings)),
) {
	read = func() workspace.JSFormattersSettings {
		draft := d.jsFormatters.Get()
		if draft.ProjectScope {
			return draft.Project
		}
		return draft.Global
	}
	change = func(update func(*workspace.JSFormattersSettings)) {
		d.jsFormatters.Update(func(draft jsFormattersSettingsDraft) jsFormattersSettingsDraft {
			if draft.ProjectScope {
				if !draft.ProjectOverride {
					draft.Project = draft.Global
					draft.ProjectOverride = true
				}
				update(&draft.Project)
				if draft.Project == draft.Global {
					draft.ProjectOverride = false
					draft.Project = draft.Global
				}
				return draft
			}
			update(&draft.Global)
			return draft
		})
	}
	return read, change
}

func jsFormatterSettingsRow(cx *core.Scope, label func() string, control, hint core.Node) core.Node {
	children := []core.Node{control}
	if hint != nil {
		children = append(children, hint)
	}
	right := core.View{Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), MinWidth: core.Pt(0), Gap: 4},
		Children: children}
	return core.View{Style: core.Style{Direction: core.Row, Gap: 12, Width: core.Pct(100), AlignItems: core.AlignStart,
		Padding: core.Symmetric(2, 6), Margin: core.Edges{Left: -6, Right: -6}, CornerRadius: 5},
		Children: []core.Node{
			core.View{Style: core.Style{Width: core.Pt(170), FlexShrink: core.NoShrink, Padding: core.Edges{Top: 6}},
				Children: []core.Node{settingsLabel(cx, settingsLabelWithColon(cx, label))}},
			right,
		}}
}

func jsFormatterModeSelect(cx *core.Scope, id string, value func() string, set func(string)) core.Node {
	tr := locales.For(cx)
	return runConfigSelect(cx, id, tr.SettingsJSFormatterMode, value, set,
		runConfigOption[string]{value: workspace.JSFormatterDisabled, label: tr.SettingsJSFormatterDisabled},
		runConfigOption[string]{value: workspace.JSFormatterAutomatic, label: tr.SettingsJSFormatterAutomatic},
		runConfigOption[string]{value: workspace.JSFormatterManual, label: tr.SettingsJSFormatterManual})
}

func jsFormatterFilePickerControl(cx *core.Scope, id string, label, placeholder, browseTitle func() string,
	value func() string, onChange func(string), invalid func() bool) core.Node {
	input := core.Input{
		TestID:          id,
		LabelFunc:       label,
		PlaceholderFunc: placeholder,
		Value:           value,
		NoAutoCorrect:   true,
		OnChange:        onChange,
		Invalid:         invalid,
		Style:           core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4, FontFamily: codeFont, FlexGrow: 1, FlexBasis: core.Pt(230), MinWidth: core.Pt(140)},
		StyleFunc:       func() core.Style { return settingsFieldStyle(cx) },
	}
	browse := iconButton(cx, id+".browse", browseTitle, icons.Folder, 28, func() {
		start := value()
		if start != "" {
			start = filepath.Dir(start)
		}
		cx.PickFiles(core.PickFilesOptions{Title: browseTitle(), Start: start}, func(files []core.File, err error) {
			if err == nil && len(files) == 1 {
				onChange(files[0].Path)
			}
		})
	})
	return core.View{
		Style:    core.Style{Direction: core.Row, Gap: 6, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
		Children: []core.Node{input, browse},
	}
}

func jsFormatterValidationNode(cx *core.Scope, id string, errFunc func() string) core.Node {
	return core.Show{
		When: func() bool { return errFunc() != "" },
		Then: func(cx *core.Scope) core.Node {
			return core.Text{
				TestID:      id,
				Role:        core.RoleAlert,
				ContentFunc: errFunc,
				Style:       core.Style{FontSize: labelSize, MaxWidth: core.Pt(520)},
				StyleFunc:   ui.Colored(role(cx, "danger")),
			}
		},
	}
}

func (w *workbench) jsFormatterScopeControl(cx *core.Scope, d *settingsDialog, prefix string) core.Node {
	if d.projectRoot == "" {
		return nil
	}
	return settingsScopeButtons(cx, prefix, func() bool { return d.jsFormatters.Get().ProjectScope }, func(project bool) {
		d.jsFormatters.Update(func(draft jsFormattersSettingsDraft) jsFormattersSettingsDraft {
			draft.ProjectScope = project
			return draft
		})
	})
}

func jsFormatterEnabledLanguagesSection(cx *core.Scope, idPrefix string, langs []string, read func() string, write func(string)) core.Node {
	if len(langs) == 0 {
		return nil
	}
	tr := locales.For(cx)
	items := make([]core.Node, 0, len(langs)+1)
	items = append(items, settingsSectionTitle(cx, tr.SettingsFormatterEnabledLanguages))
	for _, lang := range langs {
		langID := lang
		label := formatterLanguageLabels[langID]
		if label == "" {
			label = langID
		}
		items = append(items, settingsCheckbox(cx, idPrefix+".lang."+langID, func() string { return label },
			func() bool { return formatterHasLanguage(read(), langID) },
			func(on bool) { write(formatterToggleLanguage(read(), langID, on)) }))
	}
	return core.View{
		TestID:   idPrefix + ".languages",
		Style:    core.Style{Direction: core.Column, Gap: 6, AlignSelf: core.AlignStretch},
		Children: items,
	}
}

func jsFormatterSyncMode(path string, prefer, runOnSave bool) string {
	if strings.TrimSpace(path) != "" {
		return workspace.JSFormatterManual
	}
	if prefer || runOnSave {
		return workspace.JSFormatterAutomatic
	}
	return workspace.JSFormatterDisabled
}

func (w *workbench) prettierSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	read, change := w.jsFormatterDraftHelpers(d)
	prefs := func() workspace.PrettierSettings { return read().Prettier }
	hint := func(label func() string) core.Node {
		return core.Text{ContentFunc: label, Style: core.Style{FontSize: labelSize, MaxWidth: core.Pt(520), LineHeight: 16}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
	}
	pathControl := jsFormatterFilePickerControl(cx, "settings.prettier.path",
		tr.SettingsPrettierPackage, tr.SettingsFormatterPathPlaceholder, tr.SettingsPrettierChoosePackage,
		func() string { return prefs().PackagePath },
		func(val string) {
			change(func(s *workspace.JSFormattersSettings) {
				s.Prettier.PackagePath = val
				s.Prettier.Mode = jsFormatterSyncMode(val, s.Prettier.Prefer, s.Prettier.RunOnSave)
			})
		}, nil)
	providerSelect := w.welcomeSelect(cx, welcomePicker{
		id: "settings.prettier.provider", label: tr.SettingsFormatterProvider, minWidth: 240,
		options: []func() string{tr.SettingsFormatterProviderAutoLSP, tr.SettingsPrettier},
		selected: func() int {
			if prefs().Prefer {
				return 1
			}
			return 0
		},
		choose: func(idx int) {
			change(func(s *workspace.JSFormattersSettings) {
				s.Prettier.Prefer = idx == 1
				s.Prettier.Mode = jsFormatterSyncMode(s.Prettier.PackagePath, s.Prettier.Prefer, s.Prettier.RunOnSave)
			})
		},
	})
	runOnSave := settingsCheckboxHint(cx, settingsCheckbox(cx, "settings.prettier.runOnSave", tr.SettingsFormatterRunOnSave,
		func() bool { return prefs().RunOnSave },
		func(val bool) {
			change(func(s *workspace.JSFormattersSettings) {
				s.Prettier.RunOnSave = val
				s.Prettier.Mode = jsFormatterSyncMode(s.Prettier.PackagePath, s.Prettier.Prefer, val)
			})
		}), tr.SettingsFormatterPrettierSaveHint)
	langs := strings.Split(workspace.DefaultPrettierLanguages, ",")
	return settingsPageWithHeader(prettierSettingsPage,
		settingsBreadcrumbWithActions(cx, w.jsFormatterScopeControl(cx, d, "settings.prettier"), tr.LanguagesFrameworks, tr.SettingsPrettier),
		settingsSectionTitle(cx, tr.SettingsPrettier),
		jsFormatterSettingsRow(cx, tr.SettingsPrettierPackage, pathControl, hint(tr.SettingsFormatterPathHintJS)),
		jsFormatterSettingsRow(cx, tr.SettingsFormatterProvider, providerSelect, nil),
		runOnSave,
		jsFormatterEnabledLanguagesSection(cx, "settings.prettier", langs,
			func() string { return prefs().EnabledLanguages },
			func(v string) { change(func(s *workspace.JSFormattersSettings) { s.Prettier.EnabledLanguages = v }) }),
	)
}

func (w *workbench) oxfmtSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	read, change := w.jsFormatterDraftHelpers(d)
	prefs := func() workspace.OxfmtSettings { return read().Oxfmt }
	hint := func(label func() string) core.Node {
		return core.Text{ContentFunc: label, Style: core.Style{FontSize: labelSize, MaxWidth: core.Pt(520), LineHeight: 16}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
	}
	pathControl := jsFormatterFilePickerControl(cx, "settings.oxfmt.path",
		tr.SettingsOxfmtExecutable, tr.SettingsFormatterPathPlaceholder, tr.SettingsOxfmtChooseExecutable,
		func() string { return prefs().ExecutablePath },
		func(val string) {
			change(func(s *workspace.JSFormattersSettings) {
				s.Oxfmt.ExecutablePath = val
				s.Oxfmt.Mode = jsFormatterSyncMode(val, s.Oxfmt.Prefer, s.Oxfmt.RunOnSave)
			})
		}, nil)
	providerSelect := w.welcomeSelect(cx, welcomePicker{
		id: "settings.oxfmt.provider", label: tr.SettingsFormatterProvider, minWidth: 240,
		options: []func() string{tr.SettingsFormatterProviderAutoLSP, tr.SettingsOxfmt},
		selected: func() int {
			if prefs().Prefer {
				return 1
			}
			return 0
		},
		choose: func(idx int) {
			change(func(s *workspace.JSFormattersSettings) {
				s.Oxfmt.Prefer = idx == 1
				s.Oxfmt.Mode = jsFormatterSyncMode(s.Oxfmt.ExecutablePath, s.Oxfmt.Prefer, s.Oxfmt.RunOnSave)
			})
		},
	})
	runOnSave := settingsCheckboxHint(cx, settingsCheckbox(cx, "settings.oxfmt.runOnSave", tr.SettingsFormatterRunOnSave,
		func() bool { return prefs().RunOnSave },
		func(val bool) {
			change(func(s *workspace.JSFormattersSettings) {
				s.Oxfmt.RunOnSave = val
				s.Oxfmt.Mode = jsFormatterSyncMode(s.Oxfmt.ExecutablePath, s.Oxfmt.Prefer, val)
			})
		}), tr.SettingsFormatterOxfmtSaveHint)
	langs := strings.Split(workspace.DefaultOxfmtLanguages, ",")
	return settingsPageWithHeader(oxfmtSettingsPage,
		settingsBreadcrumbWithActions(cx, w.jsFormatterScopeControl(cx, d, "settings.oxfmt"), tr.LanguagesFrameworks, tr.SettingsOxfmt),
		settingsSectionTitle(cx, tr.SettingsOxfmt),
		jsFormatterSettingsRow(cx, tr.SettingsOxfmtExecutable, pathControl, hint(tr.SettingsFormatterPathHintJS)),
		jsFormatterSettingsRow(cx, tr.SettingsFormatterProvider, providerSelect, hint(tr.SettingsFormatterOxfmtProviderHint)),
		runOnSave,
		jsFormatterEnabledLanguagesSection(cx, "settings.oxfmt", langs,
			func() string { return prefs().EnabledLanguages },
			func(v string) { change(func(s *workspace.JSFormattersSettings) { s.Oxfmt.EnabledLanguages = v }) }),
	)
}

func (w *workbench) biomeSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	read, change := w.jsFormatterDraftHelpers(d)
	prefs := func() workspace.BiomeSettings { return read().Biome }
	hint := func(label func() string) core.Node {
		return core.Text{ContentFunc: label, Style: core.Style{FontSize: labelSize, MaxWidth: core.Pt(520), LineHeight: 16}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
	}
	pathControl := jsFormatterFilePickerControl(cx, "settings.biome.path",
		tr.SettingsBiomeExecutable, tr.SettingsFormatterPathPlaceholder, tr.SettingsBiomeChooseExecutable,
		func() string { return prefs().ExecutablePath },
		func(val string) {
			change(func(s *workspace.JSFormattersSettings) {
				s.Biome.ExecutablePath = val
				s.Biome.Mode = jsFormatterSyncMode(val, s.Biome.Prefer, s.Biome.RunOnSave)
			})
		}, nil)
	providerSelect := w.welcomeSelect(cx, welcomePicker{
		id: "settings.biome.provider", label: tr.SettingsFormatterProvider, minWidth: 240,
		options: []func() string{tr.SettingsFormatterProviderAutoLSP, tr.SettingsBiome},
		selected: func() int {
			if prefs().Prefer {
				return 1
			}
			return 0
		},
		choose: func(idx int) {
			change(func(s *workspace.JSFormattersSettings) {
				s.Biome.Prefer = idx == 1
				s.Biome.Mode = jsFormatterSyncMode(s.Biome.ExecutablePath, s.Biome.Prefer, s.Biome.RunOnSave)
			})
		},
	})
	runOnSave := settingsCheckboxHint(cx, settingsCheckbox(cx, "settings.biome.runOnSave", tr.SettingsFormatterRunOnSave,
		func() bool { return prefs().RunOnSave },
		func(val bool) {
			change(func(s *workspace.JSFormattersSettings) {
				s.Biome.RunOnSave = val
				s.Biome.Mode = jsFormatterSyncMode(s.Biome.ExecutablePath, s.Biome.Prefer, val)
			})
		}), tr.SettingsFormatterBiomeSaveHint)
	langs := strings.Split(workspace.DefaultBiomeLanguages, ",")
	return settingsPageWithHeader(biomeSettingsPage,
		settingsBreadcrumbWithActions(cx, w.jsFormatterScopeControl(cx, d, "settings.biome"), tr.LanguagesFrameworks, tr.SettingsBiome),
		settingsSectionTitle(cx, tr.SettingsBiome),
		jsFormatterSettingsRow(cx, tr.SettingsBiomeExecutable, pathControl, hint(tr.SettingsFormatterPathHintJS)),
		jsFormatterSettingsRow(cx, tr.SettingsFormatterProvider, providerSelect, hint(tr.SettingsFormatterBiomeProviderHint)),
		runOnSave,
		jsFormatterEnabledLanguagesSection(cx, "settings.biome", langs,
			func() string { return prefs().EnabledLanguages },
			func(v string) { change(func(s *workspace.JSFormattersSettings) { s.Biome.EnabledLanguages = v }) }),
	)
}

func (w *workbench) dprintSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	read, change := w.jsFormatterDraftHelpers(d)
	prefs := func() workspace.DprintSettings { return read().Dprint }
	hint := func(label func() string) core.Node {
		return core.Text{ContentFunc: label, Style: core.Style{FontSize: labelSize, MaxWidth: core.Pt(520), LineHeight: 16}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
	}
	pathControl := jsFormatterFilePickerControl(cx, "settings.dprint.path",
		tr.SettingsDprintExecutable, tr.SettingsFormatterPathPlaceholder, tr.SettingsDprintChooseExecutable,
		func() string { return prefs().ExecutablePath },
		func(val string) {
			change(func(s *workspace.JSFormattersSettings) {
				s.Dprint.ExecutablePath = val
				s.Dprint.Mode = jsFormatterSyncMode(val, s.Dprint.Prefer, s.Dprint.RunOnSave)
			})
		}, nil)
	providerSelect := w.welcomeSelect(cx, welcomePicker{
		id: "settings.dprint.provider", label: tr.SettingsFormatterProvider, minWidth: 240,
		options: []func() string{tr.SettingsFormatterProviderAutoDprint, tr.SettingsDprint},
		selected: func() int {
			if prefs().Prefer {
				return 1
			}
			return 0
		},
		choose: func(idx int) {
			change(func(s *workspace.JSFormattersSettings) {
				s.Dprint.Prefer = idx == 1
				s.Dprint.Mode = jsFormatterSyncMode(s.Dprint.ExecutablePath, s.Dprint.Prefer, s.Dprint.RunOnSave)
			})
		},
	})
	runOnSave := settingsCheckboxHint(cx, settingsCheckbox(cx, "settings.dprint.runOnSave", tr.SettingsFormatterRunOnSave,
		func() bool { return prefs().RunOnSave },
		func(val bool) {
			change(func(s *workspace.JSFormattersSettings) {
				s.Dprint.RunOnSave = val
				s.Dprint.Mode = jsFormatterSyncMode(s.Dprint.ExecutablePath, s.Dprint.Prefer, val)
			})
		}), tr.SettingsFormatterDprintSaveHint)
	return settingsPageWithHeader(dprintSettingsPage,
		settingsBreadcrumbWithActions(cx, w.jsFormatterScopeControl(cx, d, "settings.dprint"), tr.LanguagesFrameworks, tr.SettingsDprint),
		settingsSectionTitle(cx, tr.SettingsDprint),
		jsFormatterSettingsRow(cx, tr.SettingsDprintExecutable, pathControl, hint(tr.SettingsFormatterPathHintJS)),
		jsFormatterSettingsRow(cx, tr.SettingsFormatterProvider, providerSelect, hint(tr.SettingsFormatterDprintProviderHint)),
		runOnSave,
	)
}

func dprintPageSearchTerms(tr locales.Messages) []string {
	en := locales.In("en")
	return []string{
		tr.SettingsDprint(), en.SettingsDprint(),
		tr.SettingsDprintExecutable(), en.SettingsDprintExecutable(),
		tr.SettingsDprintConfigPath(), en.SettingsDprintConfigPath(),
		"dprint", "dprint.json", "formatter", "javascript", "typescript",
	}
}

func prettierPageSearchTerms(tr locales.Messages) []string {
	en := locales.In("en")
	return []string{
		tr.SettingsPrettier(), en.SettingsPrettier(),
		tr.SettingsPrettierPackage(), en.SettingsPrettierPackage(),
		tr.SettingsJSFormatterRunForFiles(), en.SettingsJSFormatterRunForFiles(),
		tr.SettingsJSFormatterRunOnReformat(), en.SettingsJSFormatterRunOnReformat(),
		tr.SettingsJSFormatterRunOnSave(), en.SettingsJSFormatterRunOnSave(),
		"prettier", "prettierrc", "formatter", "javascript", "typescript",
	}
}

func oxfmtPageSearchTerms(tr locales.Messages) []string {
	en := locales.In("en")
	return []string{
		tr.SettingsOxfmt(), en.SettingsOxfmt(),
		tr.SettingsOxfmtExecutable(), en.SettingsOxfmtExecutable(),
		tr.SettingsJSFormatterRunForFiles(), en.SettingsJSFormatterRunForFiles(),
		tr.SettingsJSFormatterRunOnReformat(), en.SettingsJSFormatterRunOnReformat(),
		tr.SettingsJSFormatterRunOnSave(), en.SettingsJSFormatterRunOnSave(),
		"oxfmt", "oxc", "formatter", "javascript", "typescript",
	}
}

func biomePageSearchTerms(tr locales.Messages) []string {
	en := locales.In("en")
	return []string{
		tr.SettingsBiome(), en.SettingsBiome(),
		tr.SettingsBiomeExecutable(), en.SettingsBiomeExecutable(),
		tr.SettingsBiomeConfigPath(), en.SettingsBiomeConfigPath(),
		tr.SettingsBiomeFormatCode(), en.SettingsBiomeFormatCode(),
		tr.SettingsBiomeOrganizeImports(), en.SettingsBiomeOrganizeImports(),
		"biome", "biome.json", "biome.jsonc", "formatter", "organize imports", "javascript", "typescript",
	}
}
