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

func jsFormatterValidationError(tr locales.Messages, mode, manualPath, fileGlob string) string {
	if mode == workspace.JSFormatterManual && strings.TrimSpace(manualPath) == "" {
		return tr.SettingsJSFormatterManualPathRequired()
	}
	if mode != workspace.JSFormatterDisabled && workspace.ValidateJSFormatterGlob(fileGlob) != nil {
		return tr.SettingsJSFormatterInvalidGlob()
	}
	return ""
}

func hasInvalidJSFormatterDraft(d *settingsDialog) bool {
	if d == nil || d.jsFormatters == nil {
		return false
	}
	draft := d.jsFormatters.Get()
	current := draft.Global
	if draft.ProjectScope {
		current = draft.Project
	}
	en := locales.In("en")
	switch d.page.Get() {
	case prettierSettingsPage:
		return jsFormatterValidationError(en, current.Prettier.Mode, current.Prettier.PackagePath, current.Prettier.FileGlob) != ""
	case oxfmtSettingsPage:
		return jsFormatterValidationError(en, current.Oxfmt.Mode, current.Oxfmt.ExecutablePath, current.Oxfmt.FileGlob) != ""
	case biomeSettingsPage:
		return jsFormatterValidationError(en, current.Biome.Mode, current.Biome.ExecutablePath, current.Biome.FileGlob) != ""
	case dprintSettingsPage:
		return jsFormatterValidationError(en, current.Dprint.Mode, current.Dprint.ExecutablePath, current.Dprint.FileGlob) != ""
	default:
		return false
	}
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

func (w *workbench) prettierSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	read, change := w.jsFormatterDraftHelpers(d)
	prefs := func() workspace.PrettierSettings { return read().Prettier }
	disabled := func() bool { return prefs().Mode == workspace.JSFormatterDisabled }
	validation := func() string {
		p := prefs()
		return jsFormatterValidationError(tr, p.Mode, p.PackagePath, p.FileGlob)
	}
	detectedCfg := core.NewSignal(cx, "")
	go func() {
		cfg := workspace.DetectPrettierConfig(d.projectRoot)
		cx.Post(func() {
			if w.settings != d {
				return
			}
			detectedCfg.Set(cfg)
		})
	}()
	configText := func() string {
		if cfg := detectedCfg.Get(); cfg != "" {
			return tr.SettingsJSFormatterConfigDetected(cfg)
		}
		return tr.SettingsJSFormatterConfigNone()
	}

	modeControl := jsFormatterModeSelect(cx, "settings.prettier.mode",
		func() string { return prefs().Mode },
		func(mode string) { change(func(s *workspace.JSFormattersSettings) { s.Prettier.Mode = mode }) })

	pathControl := jsFormatterFilePickerControl(cx, "settings.prettier.path",
		tr.SettingsPrettierPackage, func() string { return "node_modules/.bin/prettier" }, tr.SettingsPrettierChoosePackage,
		func() string { return prefs().PackagePath },
		func(val string) { change(func(s *workspace.JSFormattersSettings) { s.Prettier.PackagePath = val }) },
		func() bool {
			p := prefs()
			return p.Mode == workspace.JSFormatterManual && strings.TrimSpace(p.PackagePath) == ""
		})

	globInput := core.Input{
		TestID:          "settings.prettier.glob",
		LabelFunc:       tr.SettingsJSFormatterRunForFiles,
		PlaceholderFunc: func() string { return workspace.DefaultPrettierGlob },
		Value:           func() string { return prefs().FileGlob },
		NoAutoCorrect:   true,
		OnChange:        func(val string) { change(func(s *workspace.JSFormattersSettings) { s.Prettier.FileGlob = val }) },
		Invalid:         func() bool { return !disabled() && workspace.ValidateJSFormatterGlob(prefs().FileGlob) != nil },
		Style:           core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4, FontFamily: codeFont, FlexGrow: 1, FlexBasis: core.Pt(260), MinWidth: core.Pt(160)},
		StyleFunc:       func() core.Style { return settingsFieldStyle(cx) },
	}

	runOnReformat := settingsDependentCheckbox(cx, settingsCheckbox(cx, "settings.prettier.runOnReformat", tr.SettingsJSFormatterRunOnReformat,
		func() bool { return prefs().RunOnReformat },
		func(val bool) { change(func(s *workspace.JSFormattersSettings) { s.Prettier.RunOnReformat = val }) }), disabled)

	runOnSave := settingsDependentCheckbox(cx, settingsCheckbox(cx, "settings.prettier.runOnSave", tr.SettingsJSFormatterRunOnSave,
		func() bool { return prefs().RunOnSave },
		func(val bool) { change(func(s *workspace.JSFormattersSettings) { s.Prettier.RunOnSave = val }) }), disabled)

	return settingsPageWithHeader(prettierSettingsPage,
		settingsBreadcrumbWithActions(cx, w.jsFormatterScopeControl(cx, d, "settings.prettier"), tr.LanguagesFrameworks, tr.SettingsPrettier),
		jsFormatterSettingsRow(cx, tr.SettingsJSFormatterMode, modeControl,
			core.Text{TestID: "settings.prettier.configDetected", ContentFunc: configText,
				Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}),
		jsFormatterSettingsRow(cx, tr.SettingsPrettierPackage, pathControl,
			core.Text{ContentFunc: tr.SettingsPrettierPackageHint, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}),
		jsFormatterSettingsRow(cx, tr.SettingsJSFormatterRunForFiles, globInput, nil),
		runOnReformat,
		runOnSave,
		jsFormatterValidationNode(cx, "settings.prettier.validation", validation),
	)
}

func (w *workbench) oxfmtSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	read, change := w.jsFormatterDraftHelpers(d)
	prefs := func() workspace.OxfmtSettings { return read().Oxfmt }
	disabled := func() bool { return prefs().Mode == workspace.JSFormatterDisabled }
	validation := func() string {
		p := prefs()
		return jsFormatterValidationError(tr, p.Mode, p.ExecutablePath, p.FileGlob)
	}
	detectedCfg := core.NewSignal(cx, "")
	go func() {
		cfg := workspace.DetectOxfmtConfig(d.projectRoot)
		cx.Post(func() {
			if w.settings != d {
				return
			}
			detectedCfg.Set(cfg)
		})
	}()
	configText := func() string {
		if cfg := detectedCfg.Get(); cfg != "" {
			return tr.SettingsJSFormatterConfigDetected(cfg)
		}
		return tr.SettingsJSFormatterConfigNone()
	}

	modeControl := jsFormatterModeSelect(cx, "settings.oxfmt.mode",
		func() string { return prefs().Mode },
		func(mode string) { change(func(s *workspace.JSFormattersSettings) { s.Oxfmt.Mode = mode }) })

	pathControl := jsFormatterFilePickerControl(cx, "settings.oxfmt.path",
		tr.SettingsOxfmtExecutable, func() string { return "node_modules/.bin/oxfmt" }, tr.SettingsOxfmtChooseExecutable,
		func() string { return prefs().ExecutablePath },
		func(val string) { change(func(s *workspace.JSFormattersSettings) { s.Oxfmt.ExecutablePath = val }) },
		func() bool {
			p := prefs()
			return p.Mode == workspace.JSFormatterManual && strings.TrimSpace(p.ExecutablePath) == ""
		})

	globInput := core.Input{
		TestID:          "settings.oxfmt.glob",
		LabelFunc:       tr.SettingsJSFormatterRunForFiles,
		PlaceholderFunc: func() string { return workspace.DefaultOxfmtGlob },
		Value:           func() string { return prefs().FileGlob },
		NoAutoCorrect:   true,
		OnChange:        func(val string) { change(func(s *workspace.JSFormattersSettings) { s.Oxfmt.FileGlob = val }) },
		Invalid:         func() bool { return !disabled() && workspace.ValidateJSFormatterGlob(prefs().FileGlob) != nil },
		Style:           core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4, FontFamily: codeFont, FlexGrow: 1, FlexBasis: core.Pt(260), MinWidth: core.Pt(160)},
		StyleFunc:       func() core.Style { return settingsFieldStyle(cx) },
	}

	runOnReformat := settingsDependentCheckbox(cx, settingsCheckbox(cx, "settings.oxfmt.runOnReformat", tr.SettingsJSFormatterRunOnReformat,
		func() bool { return prefs().RunOnReformat },
		func(val bool) { change(func(s *workspace.JSFormattersSettings) { s.Oxfmt.RunOnReformat = val }) }), disabled)

	runOnSave := settingsDependentCheckbox(cx, settingsCheckbox(cx, "settings.oxfmt.runOnSave", tr.SettingsJSFormatterRunOnSave,
		func() bool { return prefs().RunOnSave },
		func(val bool) { change(func(s *workspace.JSFormattersSettings) { s.Oxfmt.RunOnSave = val }) }), disabled)

	return settingsPageWithHeader(oxfmtSettingsPage,
		settingsBreadcrumbWithActions(cx, w.jsFormatterScopeControl(cx, d, "settings.oxfmt"), tr.LanguagesFrameworks, tr.SettingsOxfmt),
		jsFormatterSettingsRow(cx, tr.SettingsJSFormatterMode, modeControl,
			core.Text{TestID: "settings.oxfmt.configDetected", ContentFunc: configText,
				Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}),
		jsFormatterSettingsRow(cx, tr.SettingsOxfmtExecutable, pathControl,
			core.Text{ContentFunc: tr.SettingsOxfmtExecutableHint, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}),
		jsFormatterSettingsRow(cx, tr.SettingsJSFormatterRunForFiles, globInput, nil),
		runOnReformat,
		runOnSave,
		jsFormatterValidationNode(cx, "settings.oxfmt.validation", validation),
	)
}

func (w *workbench) biomeSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	read, change := w.jsFormatterDraftHelpers(d)
	prefs := func() workspace.BiomeSettings { return read().Biome }
	disabled := func() bool { return prefs().Mode == workspace.JSFormatterDisabled }
	validation := func() string {
		p := prefs()
		return jsFormatterValidationError(tr, p.Mode, p.ExecutablePath, p.FileGlob)
	}
	detectedCfg := core.NewSignal(cx, "")
	var cfgSeq uint64
	cx.Effect(func() {
		cfgPath := prefs().ConfigPath
		cfgSeq++
		req := cfgSeq
		root := d.projectRoot
		go func() {
			cfg := workspace.DetectBiomeConfig(root, cfgPath)
			cx.Post(func() {
				if w.settings != d || req != cfgSeq {
					return
				}
				detectedCfg.Set(cfg)
			})
		}()
	})
	configText := func() string {
		if cfg := detectedCfg.Get(); cfg != "" {
			return tr.SettingsJSFormatterConfigDetected(cfg)
		}
		return tr.SettingsJSFormatterConfigNone()
	}

	modeControl := jsFormatterModeSelect(cx, "settings.biome.mode",
		func() string { return prefs().Mode },
		func(mode string) { change(func(s *workspace.JSFormattersSettings) { s.Biome.Mode = mode }) })

	pathControl := jsFormatterFilePickerControl(cx, "settings.biome.path",
		tr.SettingsBiomeExecutable, func() string { return "node_modules/.bin/biome" }, tr.SettingsBiomeChooseExecutable,
		func() string { return prefs().ExecutablePath },
		func(val string) { change(func(s *workspace.JSFormattersSettings) { s.Biome.ExecutablePath = val }) },
		func() bool {
			p := prefs()
			return p.Mode == workspace.JSFormatterManual && strings.TrimSpace(p.ExecutablePath) == ""
		})

	configControl := jsFormatterFilePickerControl(cx, "settings.biome.configPath",
		tr.SettingsBiomeConfigPath, func() string { return "biome.json" }, tr.SettingsBiomeChooseConfig,
		func() string { return prefs().ConfigPath },
		func(val string) { change(func(s *workspace.JSFormattersSettings) { s.Biome.ConfigPath = val }) },
		nil)

	globInput := core.Input{
		TestID:          "settings.biome.glob",
		LabelFunc:       tr.SettingsJSFormatterRunForFiles,
		PlaceholderFunc: func() string { return workspace.DefaultBiomeGlob },
		Value:           func() string { return prefs().FileGlob },
		NoAutoCorrect:   true,
		OnChange:        func(val string) { change(func(s *workspace.JSFormattersSettings) { s.Biome.FileGlob = val }) },
		Invalid:         func() bool { return !disabled() && workspace.ValidateJSFormatterGlob(prefs().FileGlob) != nil },
		Style:           core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4, FontFamily: codeFont, FlexGrow: 1, FlexBasis: core.Pt(260), MinWidth: core.Pt(160)},
		StyleFunc:       func() core.Style { return settingsFieldStyle(cx) },
	}

	formatCode := settingsDependentCheckbox(cx, settingsCheckbox(cx, "settings.biome.formatCode", tr.SettingsBiomeFormatCode,
		func() bool { return prefs().FormatOnAction },
		func(val bool) { change(func(s *workspace.JSFormattersSettings) { s.Biome.FormatOnAction = val }) }), disabled)

	organizeImports := settingsDependentCheckbox(cx, settingsCheckbox(cx, "settings.biome.organizeImports", tr.SettingsBiomeOrganizeImports,
		func() bool { return prefs().OrganizeImports },
		func(val bool) { change(func(s *workspace.JSFormattersSettings) { s.Biome.OrganizeImports = val }) }), disabled)

	runOnReformat := settingsDependentCheckbox(cx, settingsCheckbox(cx, "settings.biome.runOnReformat", tr.SettingsJSFormatterRunOnReformat,
		func() bool { return prefs().RunOnReformat },
		func(val bool) { change(func(s *workspace.JSFormattersSettings) { s.Biome.RunOnReformat = val }) }), disabled)

	runOnSave := settingsDependentCheckbox(cx, settingsCheckbox(cx, "settings.biome.runOnSave", tr.SettingsJSFormatterRunOnSave,
		func() bool { return prefs().RunOnSave },
		func(val bool) { change(func(s *workspace.JSFormattersSettings) { s.Biome.RunOnSave = val }) }), disabled)

	return settingsPageWithHeader(biomeSettingsPage,
		settingsBreadcrumbWithActions(cx, w.jsFormatterScopeControl(cx, d, "settings.biome"), tr.LanguagesFrameworks, tr.SettingsBiome),
		jsFormatterSettingsRow(cx, tr.SettingsJSFormatterMode, modeControl,
			core.Text{TestID: "settings.biome.configDetected", ContentFunc: configText,
				Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}),
		jsFormatterSettingsRow(cx, tr.SettingsBiomeExecutable, pathControl,
			core.Text{ContentFunc: tr.SettingsBiomeExecutableHint, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}),
		jsFormatterSettingsRow(cx, tr.SettingsBiomeConfigPath, configControl,
			core.Text{ContentFunc: tr.SettingsBiomeConfigPathHint, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}),
		jsFormatterSettingsRow(cx, tr.SettingsJSFormatterRunForFiles, globInput, nil),
		formatCode,
		organizeImports,
		runOnReformat,
		runOnSave,
		jsFormatterValidationNode(cx, "settings.biome.validation", validation),
	)
}

func (w *workbench) dprintSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	read, change := w.jsFormatterDraftHelpers(d)
	prefs := func() workspace.DprintSettings { return read().Dprint }
	disabled := func() bool { return prefs().Mode == workspace.JSFormatterDisabled }
	validation := func() string {
		p := prefs()
		return jsFormatterValidationError(tr, p.Mode, p.ExecutablePath, p.FileGlob)
	}
	detectedCfg := core.NewSignal(cx, "")
	var cfgSeq uint64
	cx.Effect(func() {
		cfgPath := prefs().ConfigPath
		cfgSeq++
		req := cfgSeq
		root := d.projectRoot
		go func() {
			cfg := workspace.DetectDprintConfig(root, cfgPath)
			cx.Post(func() {
				if w.settings != d || req != cfgSeq {
					return
				}
				detectedCfg.Set(cfg)
			})
		}()
	})
	configText := func() string {
		if cfg := detectedCfg.Get(); cfg != "" {
			return tr.SettingsJSFormatterConfigDetected(cfg)
		}
		return tr.SettingsJSFormatterConfigNone()
	}

	modeControl := jsFormatterModeSelect(cx, "settings.dprint.mode",
		func() string { return prefs().Mode },
		func(mode string) { change(func(s *workspace.JSFormattersSettings) { s.Dprint.Mode = mode }) })

	pathControl := jsFormatterFilePickerControl(cx, "settings.dprint.path",
		tr.SettingsDprintExecutable, func() string { return "node_modules/.bin/dprint" }, tr.SettingsDprintChooseExecutable,
		func() string { return prefs().ExecutablePath },
		func(val string) { change(func(s *workspace.JSFormattersSettings) { s.Dprint.ExecutablePath = val }) },
		func() bool {
			p := prefs()
			return p.Mode == workspace.JSFormatterManual && strings.TrimSpace(p.ExecutablePath) == ""
		})

	configControl := jsFormatterFilePickerControl(cx, "settings.dprint.configPath",
		tr.SettingsDprintConfigPath, func() string { return "dprint.json" }, tr.SettingsDprintChooseConfig,
		func() string { return prefs().ConfigPath },
		func(val string) { change(func(s *workspace.JSFormattersSettings) { s.Dprint.ConfigPath = val }) },
		nil)

	globInput := core.Input{
		TestID:          "settings.dprint.glob",
		LabelFunc:       tr.SettingsJSFormatterRunForFiles,
		PlaceholderFunc: func() string { return workspace.DefaultDprintGlob },
		Value:           func() string { return prefs().FileGlob },
		NoAutoCorrect:   true,
		OnChange:        func(val string) { change(func(s *workspace.JSFormattersSettings) { s.Dprint.FileGlob = val }) },
		Invalid:         func() bool { return !disabled() && workspace.ValidateJSFormatterGlob(prefs().FileGlob) != nil },
		Style:           core.Style{Height: core.Pt(28), FontFamily: codeFont, FlexGrow: 1, FlexBasis: core.Pt(260), MinWidth: core.Pt(160)},
		StyleFunc:       func() core.Style { return settingsFieldStyle(cx) },
	}

	runOnReformat := settingsDependentCheckbox(cx, settingsCheckbox(cx, "settings.dprint.runOnReformat", tr.SettingsJSFormatterRunOnReformat,
		func() bool { return prefs().RunOnReformat },
		func(val bool) { change(func(s *workspace.JSFormattersSettings) { s.Dprint.RunOnReformat = val }) }), disabled)

	runOnSave := settingsDependentCheckbox(cx, settingsCheckbox(cx, "settings.dprint.runOnSave", tr.SettingsJSFormatterRunOnSave,
		func() bool { return prefs().RunOnSave },
		func(val bool) { change(func(s *workspace.JSFormattersSettings) { s.Dprint.RunOnSave = val }) }), disabled)

	return settingsPageWithHeader(dprintSettingsPage,
		settingsBreadcrumbWithActions(cx, w.jsFormatterScopeControl(cx, d, "settings.dprint"), tr.LanguagesFrameworks, tr.SettingsDprint),
		jsFormatterSettingsRow(cx, tr.SettingsJSFormatterMode, modeControl,
			core.Text{TestID: "settings.dprint.configDetected", ContentFunc: configText,
				Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}),
		jsFormatterSettingsRow(cx, tr.SettingsDprintExecutable, pathControl,
			core.Text{ContentFunc: tr.SettingsDprintExecutableHint, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}),
		jsFormatterSettingsRow(cx, tr.SettingsDprintConfigPath, configControl,
			core.Text{ContentFunc: tr.SettingsDprintConfigPathHint, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}),
		jsFormatterSettingsRow(cx, tr.SettingsJSFormatterRunForFiles, globInput, nil),
		runOnReformat,
		runOnSave,
		jsFormatterValidationNode(cx, "settings.dprint.validation", validation),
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
