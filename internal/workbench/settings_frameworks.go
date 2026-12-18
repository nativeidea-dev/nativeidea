package workbench

import (
	"maps"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	webFrameworkSettingsPage       = "languages.web"
	cucumberFrameworkSettingsPage  = "languages.cucumber"
	railsFrameworkSettingsPage     = "languages.rails"
	thymeleafFrameworkSettingsPage = "languages.thymeleaf"
)

type frameworkSettingsStore struct {
	Global   workspace.FrameworkSettings
	Projects map[string]workspace.FrameworkSettings
}

type frameworkSettingsDraft struct {
	Global, Project               workspace.FrameworkSettings
	ProjectScope, ProjectOverride bool
	GlobalPortText                string
	ProjectPortText               string
}

func defaultFrameworkSettingsStore() frameworkSettingsStore {
	return frameworkSettingsStore{
		Global:   workspace.DefaultFrameworkSettings(),
		Projects: make(map[string]workspace.FrameworkSettings),
	}
}

func cloneFrameworkSettingsStore(store frameworkSettingsStore) frameworkSettingsStore {
	store.Global = workspace.NormalizeFrameworkSettings(store.Global)
	store.Projects = maps.Clone(store.Projects)
	if store.Projects == nil {
		store.Projects = make(map[string]workspace.FrameworkSettings)
	}
	for root, prefs := range store.Projects {
		store.Projects[root] = workspace.NormalizeFrameworkSettings(prefs)
	}
	return store
}

func formatFrameworkPort(port int) string {
	if port <= 0 {
		return ""
	}
	return strconv.Itoa(port)
}

func parseFrameworkPort(text string) (int, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, true
	}
	v, err := strconv.Atoi(text)
	if err != nil || v < 0 || v > 65535 {
		return 0, false
	}
	return v, true
}

func (w *workbench) frameworkSettingsDraft(root string) frameworkSettingsDraft {
	store := cloneFrameworkSettingsStore(w.frameworkPreferences.Get())
	project, overridden := store.Projects[root]
	if !overridden {
		project = store.Global
	}
	return frameworkSettingsDraft{
		Global:          store.Global,
		Project:         project,
		ProjectScope:    root != "",
		ProjectOverride: overridden,
		GlobalPortText:  formatFrameworkPort(store.Global.Web.DevServerPort),
		ProjectPortText: formatFrameworkPort(project.Web.DevServerPort),
	}
}

func (draft frameworkSettingsDraft) portInvalid() bool {
	if _, ok := parseFrameworkPort(draft.GlobalPortText); !ok {
		return true
	}
	if draft.ProjectOverride {
		if _, ok := parseFrameworkPort(draft.ProjectPortText); !ok {
			return true
		}
	}
	return false
}

func (draft frameworkSettingsDraft) activePortText() string {
	if draft.ProjectScope {
		return draft.ProjectPortText
	}
	return draft.GlobalPortText
}

func (draft frameworkSettingsDraft) dirty(saved frameworkSettingsDraft) bool {
	return draft.Global != saved.Global ||
		draft.GlobalPortText != saved.GlobalPortText ||
		draft.ProjectOverride != saved.ProjectOverride ||
		(draft.ProjectOverride && (draft.Project != saved.Project || draft.ProjectPortText != saved.ProjectPortText))
}

func frameworkSettingsDraftEqual(a, b frameworkSettingsDraft) bool {
	return a == b
}

func (w *workbench) effectiveFrameworkSettings(root string) workspace.FrameworkSettings {
	store := cloneFrameworkSettingsStore(w.frameworkPreferences.Get())
	if root != "" {
		if prefs, ok := store.Projects[root]; ok {
			return prefs
		}
	}
	return store.Global
}

func (w *workbench) applyFrameworkSettings(d *settingsDialog) error {
	next, saved := d.frameworks.Get(), d.savedFrameworks
	if !next.dirty(saved) {
		return nil
	}
	if next.portInvalid() {
		return nil
	}
	store := cloneFrameworkSettingsStore(w.frameworkPreferences.Get())
	if next.Global != saved.Global || next.GlobalPortText != saved.GlobalPortText {
		if port, ok := parseFrameworkPort(next.GlobalPortText); ok {
			next.Global.Web.DevServerPort = port
		}
		store.Global = workspace.NormalizeFrameworkSettings(next.Global)
	}
	if d.projectRoot != "" && (next.ProjectOverride != saved.ProjectOverride ||
		(next.ProjectOverride && (next.Project != saved.Project || next.ProjectPortText != saved.ProjectPortText))) {
		if port, ok := parseFrameworkPort(next.ProjectPortText); ok {
			next.Project.Web.DevServerPort = port
		}
		projectPrefs := workspace.NormalizeFrameworkSettings(next.Project)
		if !next.ProjectOverride || projectPrefs == store.Global {
			delete(store.Projects, d.projectRoot)
		} else {
			store.Projects[d.projectRoot] = projectPrefs
		}
	}
	if err := w.frameworkPreferences.Set(store); err != nil {
		return err
	}
	reloaded := w.frameworkSettingsDraft(d.projectRoot)
	reloaded.ProjectScope = next.ProjectScope
	d.savedFrameworks = reloaded
	d.frameworks.Set(reloaded)
	if tree := w.project.Get(); tree != nil && tree.frameworks != nil {
		tree.frameworks.reload.Update(func(n uint64) uint64 { return n + 1 })
	}
	return nil
}

func (d *settingsDialog) resetFrameworkSettings(page string) settingsReset {
	switch page {
	case webFrameworkSettingsPage:
		return settingsReset{
			pending: func() bool {
				cur, saved := d.frameworks.Get(), d.savedFrameworks
				return cur.Global.Web != saved.Global.Web ||
					cur.GlobalPortText != saved.GlobalPortText ||
					cur.Project.Web != saved.Project.Web ||
					cur.ProjectPortText != saved.ProjectPortText
			},
			discard: func() {
				d.frameworks.Update(func(cur frameworkSettingsDraft) frameworkSettingsDraft {
					cur.Global.Web = d.savedFrameworks.Global.Web
					cur.Project.Web = d.savedFrameworks.Project.Web
					cur.GlobalPortText = d.savedFrameworks.GlobalPortText
					cur.ProjectPortText = d.savedFrameworks.ProjectPortText
					cur.ProjectOverride = cur.Project != cur.Global
					return cur
				})
			},
		}
	case cucumberFrameworkSettingsPage:
		return settingsReset{
			pending: func() bool {
				cur, saved := d.frameworks.Get(), d.savedFrameworks
				return cur.Global.Cucumber != saved.Global.Cucumber || cur.Project.Cucumber != saved.Project.Cucumber
			},
			discard: func() {
				d.frameworks.Update(func(cur frameworkSettingsDraft) frameworkSettingsDraft {
					cur.Global.Cucumber = d.savedFrameworks.Global.Cucumber
					cur.Project.Cucumber = d.savedFrameworks.Project.Cucumber
					cur.ProjectOverride = cur.Project != cur.Global
					return cur
				})
			},
		}
	case railsFrameworkSettingsPage:
		return settingsReset{
			pending: func() bool {
				cur, saved := d.frameworks.Get(), d.savedFrameworks
				return cur.Global.Rails != saved.Global.Rails || cur.Project.Rails != saved.Project.Rails
			},
			discard: func() {
				d.frameworks.Update(func(cur frameworkSettingsDraft) frameworkSettingsDraft {
					cur.Global.Rails = d.savedFrameworks.Global.Rails
					cur.Project.Rails = d.savedFrameworks.Project.Rails
					cur.ProjectOverride = cur.Project != cur.Global
					return cur
				})
			},
		}
	case thymeleafFrameworkSettingsPage:
		return settingsReset{
			pending: func() bool {
				cur, saved := d.frameworks.Get(), d.savedFrameworks
				return cur.Global.Thymeleaf != saved.Global.Thymeleaf || cur.Project.Thymeleaf != saved.Project.Thymeleaf
			},
			discard: func() {
				d.frameworks.Update(func(cur frameworkSettingsDraft) frameworkSettingsDraft {
					cur.Global.Thymeleaf = d.savedFrameworks.Global.Thymeleaf
					cur.Project.Thymeleaf = d.savedFrameworks.Project.Thymeleaf
					cur.ProjectOverride = cur.Project != cur.Global
					return cur
				})
			},
		}
	}
	return settingsReset{pending: func() bool { return false }, discard: func() {}}
}

func frameworkSettingsRow(cx *core.Scope, label func() string, control core.Node, hint core.Node) core.Node {
	rightChildren := []core.Node{control}
	if hint != nil {
		rightChildren = append(rightChildren, hint)
	}
	right := core.View{
		Style:    core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), MinWidth: core.Pt(0), Gap: 4},
		Children: rightChildren,
	}
	return core.View{
		Style: core.Style{
			Direction: core.Row, Gap: 12, Width: core.Pct(100), AlignItems: core.AlignStart,
			Padding: core.Symmetric(2, 6), Margin: core.Edges{Left: -6, Right: -6}, CornerRadius: 5,
		},
		Children: []core.Node{
			core.View{
				Style:    core.Style{Width: core.Pt(175), FlexShrink: core.NoShrink, Padding: core.Edges{Top: 6}},
				Children: []core.Node{settingsLabel(cx, settingsLabelWithColon(cx, label))},
			},
			right,
		},
	}
}

func frameworkSettingsHint(cx *core.Scope, testID string, text func() string) core.Node {
	return core.Text{
		TestID:      testID,
		ContentFunc: text,
		Style:       core.Style{FontSize: labelSize, MaxWidth: core.Pt(540)},
		StyleFunc:   ui.Colored(role(cx, "textMuted")),
	}
}

func frameworkSettingsInput(cx *core.Scope, testID string, label, placeholder func() string, value func() string, onChange func(string)) core.Node {
	return core.Input{
		TestID:          testID,
		LabelFunc:       label,
		PlaceholderFunc: placeholder,
		Value:           value,
		NoAutoCorrect:   true,
		OnChange:        onChange,
		Style:           core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4, FontFamily: codeFont, Width: core.Pct(100), MinWidth: core.Pt(180)},
		StyleFunc:       func() core.Style { return settingsFieldStyle(cx) },
	}
}

func (d *settingsDialog) frameworkScopeNode(cx *core.Scope, prefix string) core.Node {
	if d.projectRoot == "" {
		return nil
	}
	return settingsScopeButtons(cx, prefix, func() bool { return d.frameworks.Get().ProjectScope }, func(project bool) {
		d.frameworks.Update(func(draft frameworkSettingsDraft) frameworkSettingsDraft {
			draft.ProjectScope = project
			return draft
		})
	})
}

func (d *settingsDialog) readFrameworkSettings() workspace.FrameworkSettings {
	draft := d.frameworks.Get()
	if draft.ProjectScope {
		return draft.Project
	}
	return draft.Global
}

func (d *settingsDialog) changeFrameworkSettings(update func(*workspace.FrameworkSettings)) {
	d.frameworks.Update(func(draft frameworkSettingsDraft) frameworkSettingsDraft {
		if draft.ProjectScope {
			if !draft.ProjectOverride {
				draft.Project = draft.Global
				draft.ProjectPortText = draft.GlobalPortText
				draft.ProjectOverride = true
			}
			update(&draft.Project)
			draft.ProjectOverride = draft.Project != draft.Global || draft.ProjectPortText != draft.GlobalPortText
			return draft
		}
		update(&draft.Global)
		if !draft.ProjectOverride {
			draft.Project = draft.Global
			draft.ProjectPortText = draft.GlobalPortText
		}
		return draft
	})
}

func (w *workbench) webFrameworkSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	scope := d.frameworkScopeNode(cx, "settings.web")
	read := func() workspace.WebFrameworkSettings { return d.readFrameworkSettings().Web }
	change := func(update func(*workspace.WebFrameworkSettings)) {
		d.changeFrameworkSettings(func(s *workspace.FrameworkSettings) { update(&s.Web) })
	}

	htmlSelect := ui.Select[string]{
		TestID:    "settings.web.htmlDialect",
		LabelFunc: tr.SettingsWebHTMLDialect,
		Value:     func() string { return read().HTMLDialect },
		OnChange:  func(v string) { change(func(s *workspace.WebFrameworkSettings) { s.HTMLDialect = v }) },
		Options: []ui.Option[string]{
			{Value: "html5", Label: "HTML5"},
			{Value: "xhtml", Label: "XHTML"},
			{Value: "html4", Label: "HTML 4.01"},
		},
		Style: core.Style{Width: core.Pt(220)},
	}
	cssSelect := ui.Select[string]{
		TestID:    "settings.web.cssDialect",
		LabelFunc: tr.SettingsWebCSSDialect,
		Value:     func() string { return read().CSSDialect },
		OnChange:  func(v string) { change(func(s *workspace.WebFrameworkSettings) { s.CSSDialect = v }) },
		Options: []ui.Option[string]{
			{Value: "css", Label: "CSS"},
			{Value: "scss", Label: "SCSS"},
			{Value: "less", Label: "Less"},
			{Value: "postcss", Label: "PostCSS"},
		},
		Style: core.Style{Width: core.Pt(220)},
	}
	validationCheck := settingsCheckbox(cx, "settings.web.enableValidation", tr.SettingsWebEnableValidation,
		func() bool { return read().EnableValidation },
		func(v bool) { change(func(s *workspace.WebFrameworkSettings) { s.EnableValidation = v }) })

	portInvalid := func() bool {
		_, ok := parseFrameworkPort(d.frameworks.Get().activePortText())
		return !ok
	}
	portInput := core.Input{
		TestID:        "settings.web.devServerPort",
		LabelFunc:     tr.SettingsWebDevServerPort,
		Placeholder:   "5173",
		Value:         func() string { return d.frameworks.Get().activePortText() },
		Invalid:       portInvalid,
		NoAutoCorrect: true,
		OnChange: func(text string) {
			d.frameworks.Update(func(draft frameworkSettingsDraft) frameworkSettingsDraft {
				port, ok := parseFrameworkPort(text)
				if draft.ProjectScope {
					if !draft.ProjectOverride {
						draft.Project = draft.Global
						draft.ProjectPortText = draft.GlobalPortText
						draft.ProjectOverride = true
					}
					draft.ProjectPortText = text
					if ok {
						draft.Project.Web.DevServerPort = port
					}
					draft.ProjectOverride = draft.Project != draft.Global || draft.ProjectPortText != draft.GlobalPortText
					return draft
				}
				draft.GlobalPortText = text
				if ok {
					draft.Global.Web.DevServerPort = port
				}
				if !draft.ProjectOverride {
					draft.Project = draft.Global
					draft.ProjectPortText = draft.GlobalPortText
				}
				return draft
			})
		},
		Style: core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4, FontFamily: codeFont, Width: core.Pt(140)},
		StyleFunc: func() core.Style {
			style := settingsFieldStyle(cx)
			if portInvalid() {
				style = style.Merge(core.Style{AriaInvalid: &core.Style{BorderColor: role(cx, "danger")()}})
			}
			return style
		},
	}
	portHint := core.Text{
		TestID: "settings.web.devServerPort.hint",
		ContentFunc: func() string {
			if portInvalid() {
				return tr.SettingsWebDevServerPortInvalid()
			}
			return ""
		},
		Style: core.Style{FontSize: labelSize},
		StyleFunc: func() core.Style {
			if portInvalid() {
				return ui.Colored(role(cx, "danger"))()
			}
			return core.Style{Display: core.DisplayNone}
		},
	}

	return settingsPageWithHeader(webFrameworkSettingsPage,
		settingsBreadcrumbWithActions(cx, scope, tr.LanguagesFrameworks, tr.SettingsWeb),
		settingsSectionTitle(cx, tr.SettingsWebDialectsSection),
		frameworkSettingsRow(cx, tr.SettingsWebHTMLDialect, htmlSelect, nil),
		frameworkSettingsRow(cx, tr.SettingsWebCSSDialect, cssSelect, nil),
		settingsCheckboxHint(cx, validationCheck, tr.SettingsWebEnableValidationHint),
		settingsSectionTitle(cx, tr.SettingsWebRootsSection),
		frameworkSettingsRow(cx, tr.SettingsWebTemplateRoots,
			frameworkSettingsInput(cx, "settings.web.templateRoots", tr.SettingsWebTemplateRoots, tr.SettingsWebTemplateRootsPlaceholder,
				func() string { return read().TemplateRoots },
				func(v string) { change(func(s *workspace.WebFrameworkSettings) { s.TemplateRoots = v }) }),
			frameworkSettingsHint(cx, "settings.web.templateRoots.hint", tr.SettingsWebTemplateRootsHint)),
		frameworkSettingsRow(cx, tr.SettingsWebDevServerURL,
			frameworkSettingsInput(cx, "settings.web.devServerURL", tr.SettingsWebDevServerURL, func() string { return "http://localhost" },
				func() string { return read().DevServerURL },
				func(v string) { change(func(s *workspace.WebFrameworkSettings) { s.DevServerURL = v }) }),
			nil),
		frameworkSettingsRow(cx, tr.SettingsWebDevServerPort, portInput, portHint),
		frameworkSettingsRow(cx, tr.SettingsWebPackageManagerBin,
			frameworkSettingsInput(cx, "settings.web.packageManagerBin", tr.SettingsWebPackageManagerBin, tr.SettingsWebPackageManagerBinPlaceholder,
				func() string { return read().PackageManagerBin },
				func(v string) { change(func(s *workspace.WebFrameworkSettings) { s.PackageManagerBin = v }) }),
			nil),
	)
}

func (w *workbench) cucumberFrameworkSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	scope := d.frameworkScopeNode(cx, "settings.cucumber")
	read := func() workspace.CucumberFrameworkSettings { return d.readFrameworkSettings().Cucumber }
	change := func(update func(*workspace.CucumberFrameworkSettings)) {
		d.changeFrameworkSettings(func(s *workspace.FrameworkSettings) { update(&s.Cucumber) })
	}

	autoGlue := settingsCheckbox(cx, "settings.cucumber.autoDetectGlue", tr.SettingsCucumberAutoDetectGlue,
		func() bool { return read().AutoDetectGlue },
		func(v bool) { change(func(s *workspace.CucumberFrameworkSettings) { s.AutoDetectGlue = v }) })

	return settingsPageWithHeader(cucumberFrameworkSettingsPage,
		settingsBreadcrumbWithActions(cx, scope, tr.LanguagesFrameworks, tr.SettingsCucumber),
		settingsSectionTitle(cx, tr.SettingsCucumberDiscoverySection),
		frameworkSettingsRow(cx, tr.SettingsCucumberFeatureDirs,
			frameworkSettingsInput(cx, "settings.cucumber.featureDirs", tr.SettingsCucumberFeatureDirs, tr.SettingsCucumberFeatureDirsPlaceholder,
				func() string { return read().FeatureDirs },
				func(v string) { change(func(s *workspace.CucumberFrameworkSettings) { s.FeatureDirs = v }) }),
			nil),
		frameworkSettingsRow(cx, tr.SettingsCucumberGluePaths,
			frameworkSettingsInput(cx, "settings.cucumber.gluePaths", tr.SettingsCucumberGluePaths, tr.SettingsCucumberGluePathsPlaceholder,
				func() string { return read().GluePaths },
				func(v string) { change(func(s *workspace.CucumberFrameworkSettings) { s.GluePaths = v }) }),
			nil),
		settingsCheckboxHint(cx, autoGlue, tr.SettingsCucumberAutoDetectGlueHint),
		settingsSectionTitle(cx, tr.SettingsCucumberRunnerSection),
		frameworkSettingsRow(cx, tr.SettingsCucumberRunnerCommand,
			frameworkSettingsInput(cx, "settings.cucumber.runnerCommand", tr.SettingsCucumberRunnerCommand, tr.SettingsCucumberRunnerCommandPlaceholder,
				func() string { return read().RunnerCommand },
				func(v string) { change(func(s *workspace.CucumberFrameworkSettings) { s.RunnerCommand = v }) }),
			nil),
		frameworkSettingsRow(cx, tr.SettingsCucumberTagsFilter,
			frameworkSettingsInput(cx, "settings.cucumber.tagsFilter", tr.SettingsCucumberTagsFilter, tr.SettingsCucumberTagsFilterPlaceholder,
				func() string { return read().TagsFilter },
				func(v string) { change(func(s *workspace.CucumberFrameworkSettings) { s.TagsFilter = v }) }),
			nil),
	)
}

func (w *workbench) railsFrameworkSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	scope := d.frameworkScopeNode(cx, "settings.rails")
	read := func() workspace.RailsFrameworkSettings { return d.readFrameworkSettings().Rails }
	change := func(update func(*workspace.RailsFrameworkSettings)) {
		d.changeFrameworkSettings(func(s *workspace.FrameworkSettings) { update(&s.Rails) })
	}

	envSelect := ui.Select[string]{
		TestID:    "settings.rails.environment",
		LabelFunc: tr.SettingsRailsEnvironment,
		Value:     func() string { return read().Environment },
		OnChange:  func(v string) { change(func(s *workspace.RailsFrameworkSettings) { s.Environment = v }) },
		Options: []ui.Option[string]{
			{Value: "development", Label: tr.SettingsRailsEnvDevelopment()},
			{Value: "test", Label: tr.SettingsRailsEnvTest()},
			{Value: "production", Label: tr.SettingsRailsEnvProduction()},
		},
		Style: core.Style{Width: core.Pt(220)},
	}
	preferBin := settingsCheckbox(cx, "settings.rails.preferBinRails", tr.SettingsRailsPreferBinRails,
		func() bool { return read().PreferBinRails },
		func(v bool) { change(func(s *workspace.RailsFrameworkSettings) { s.PreferBinRails = v }) })
	bundleExec := settingsCheckbox(cx, "settings.rails.useBundleExec", tr.SettingsRailsUseBundleExec,
		func() bool { return read().UseBundleExec },
		func(v bool) { change(func(s *workspace.RailsFrameworkSettings) { s.UseBundleExec = v }) })
	autoRefresh := settingsCheckbox(cx, "settings.rails.autoRefresh", tr.SettingsRailsAutoRefresh,
		func() bool { return read().AutoRefresh },
		func(v bool) { change(func(s *workspace.RailsFrameworkSettings) { s.AutoRefresh = v }) })

	return settingsPageWithHeader(railsFrameworkSettingsPage,
		settingsBreadcrumbWithActions(cx, scope, tr.LanguagesFrameworks, tr.SettingsRails),
		settingsSectionTitle(cx, tr.SettingsRailsProjectSection),
		frameworkSettingsRow(cx, tr.SettingsRailsRoot,
			frameworkSettingsInput(cx, "settings.rails.railsRoot", tr.SettingsRailsRoot, tr.SettingsRailsRootPlaceholder,
				func() string { return read().RailsRoot },
				func(v string) { change(func(s *workspace.RailsFrameworkSettings) { s.RailsRoot = v }) }),
			nil),
		frameworkSettingsRow(cx, tr.SettingsRailsEnvironment, envSelect, nil),
		settingsCheckboxHint(cx, autoRefresh, tr.SettingsRailsAutoRefreshHint),
		settingsSectionTitle(cx, tr.SettingsRailsRunnerSection),
		preferBin,
		bundleExec,
		frameworkSettingsRow(cx, tr.SettingsRailsRunnerCommand,
			frameworkSettingsInput(cx, "settings.rails.runnerCommand", tr.SettingsRailsRunnerCommand, tr.SettingsRailsRunnerCommandPlaceholder,
				func() string { return read().RunnerCommand },
				func(v string) { change(func(s *workspace.RailsFrameworkSettings) { s.RunnerCommand = v }) }),
			nil),
	)
}

func (w *workbench) thymeleafFrameworkSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	scope := d.frameworkScopeNode(cx, "settings.thymeleaf")
	read := func() workspace.ThymeleafFrameworkSettings { return d.readFrameworkSettings().Thymeleaf }
	change := func(update func(*workspace.ThymeleafFrameworkSettings)) {
		d.changeFrameworkSettings(func(s *workspace.FrameworkSettings) { update(&s.Thymeleaf) })
	}

	dialectSelect := ui.Select[string]{
		TestID:    "settings.thymeleaf.dialectVersion",
		LabelFunc: tr.SettingsThymeleafDialectVersion,
		Value:     func() string { return read().DialectVersion },
		OnChange:  func(v string) { change(func(s *workspace.ThymeleafFrameworkSettings) { s.DialectVersion = v }) },
		Options: []ui.Option[string]{
			{Value: "3.1", Label: "Thymeleaf 3.1"},
			{Value: "3.0", Label: "Thymeleaf 3.0"},
			{Value: "2.1", Label: "Thymeleaf 2.1"},
		},
		Style: core.Style{Width: core.Pt(220)},
	}
	enableChecks := settingsCheckbox(cx, "settings.thymeleaf.enableChecks", tr.SettingsThymeleafEnableChecks,
		func() bool { return read().EnableChecks },
		func(v bool) { change(func(s *workspace.ThymeleafFrameworkSettings) { s.EnableChecks = v }) })

	return settingsPageWithHeader(thymeleafFrameworkSettingsPage,
		settingsBreadcrumbWithActions(cx, scope, tr.LanguagesFrameworks, tr.SettingsThymeleaf),
		settingsSectionTitle(cx, tr.SettingsThymeleafTemplatesSection),
		frameworkSettingsRow(cx, tr.SettingsThymeleafTemplatePrefix,
			frameworkSettingsInput(cx, "settings.thymeleaf.templatePrefix", tr.SettingsThymeleafTemplatePrefix, tr.SettingsThymeleafTemplatePrefixPlaceholder,
				func() string { return read().TemplatePrefix },
				func(v string) { change(func(s *workspace.ThymeleafFrameworkSettings) { s.TemplatePrefix = v }) }),
			nil),
		frameworkSettingsRow(cx, tr.SettingsThymeleafTemplateSuffix,
			frameworkSettingsInput(cx, "settings.thymeleaf.templateSuffix", tr.SettingsThymeleafTemplateSuffix, tr.SettingsThymeleafTemplateSuffixPlaceholder,
				func() string { return read().TemplateSuffix },
				func(v string) { change(func(s *workspace.ThymeleafFrameworkSettings) { s.TemplateSuffix = v }) }),
			nil),
		frameworkSettingsRow(cx, tr.SettingsThymeleafDialectVersion, dialectSelect, nil),
		settingsSectionTitle(cx, tr.SettingsThymeleafValidationSection),
		settingsCheckboxHint(cx, enableChecks, tr.SettingsThymeleafEnableChecksHint),
	)
}

func webFrameworkSearchTerms(tr, en locales.Messages) []string {
	return []string{
		tr.SettingsWeb(), en.SettingsWeb(),
		tr.SettingsWebHTMLDialect(), en.SettingsWebHTMLDialect(),
		tr.SettingsWebCSSDialect(), en.SettingsWebCSSDialect(),
		tr.SettingsWebTemplateRoots(), en.SettingsWebTemplateRoots(),
		tr.SettingsWebDevServerURL(), en.SettingsWebDevServerURL(),
		tr.SettingsWebDevServerPort(), en.SettingsWebDevServerPort(),
		"html", "css", "scss", "vite", "webpack", "next", "astro", "vue", "react", "svelte", "dev server",
	}
}

func cucumberFrameworkSearchTerms(tr, en locales.Messages) []string {
	return []string{
		tr.SettingsCucumber(), en.SettingsCucumber(),
		tr.SettingsCucumberFeatureDirs(), en.SettingsCucumberFeatureDirs(),
		tr.SettingsCucumberGluePaths(), en.SettingsCucumberGluePaths(),
		tr.SettingsCucumberRunnerCommand(), en.SettingsCucumberRunnerCommand(),
		tr.SettingsCucumberTagsFilter(), en.SettingsCucumberTagsFilter(),
		tr.SettingsCucumberAutoDetectGlue(), en.SettingsCucumberAutoDetectGlue(),
		"gherkin", "feature", "scenario", "bdd", "glue", "step definitions",
	}
}

func railsFrameworkSearchTerms(tr, en locales.Messages) []string {
	return []string{
		tr.SettingsRails(), en.SettingsRails(),
		tr.SettingsRailsRoot(), en.SettingsRailsRoot(),
		tr.SettingsRailsEnvironment(), en.SettingsRailsEnvironment(),
		tr.SettingsRailsPreferBinRails(), en.SettingsRailsPreferBinRails(),
		tr.SettingsRailsUseBundleExec(), en.SettingsRailsUseBundleExec(),
		tr.SettingsRailsAutoRefresh(), en.SettingsRailsAutoRefresh(),
		"ruby on rails", "routes", "controllers", "models", "migrations", "bundle exec", "bin/rails",
	}
}

func thymeleafFrameworkSearchTerms(tr, en locales.Messages) []string {
	return []string{
		tr.SettingsThymeleaf(), en.SettingsThymeleaf(),
		tr.SettingsThymeleafTemplatePrefix(), en.SettingsThymeleafTemplatePrefix(),
		tr.SettingsThymeleafTemplateSuffix(), en.SettingsThymeleafTemplateSuffix(),
		tr.SettingsThymeleafDialectVersion(), en.SettingsThymeleafDialectVersion(),
		tr.SettingsThymeleafEnableChecks(), en.SettingsThymeleafEnableChecks(),
		"spring", "template", "fragment", "th:fragment", "th:replace", "th:insert",
	}
}
