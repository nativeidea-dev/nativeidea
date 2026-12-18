package workbench

import (
	"maps"
	"slices"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const compilerSettingsPage = "build.compiler"

type buildToolWindowWhen string

const (
	buildToolWindowAlways  buildToolWindowWhen = "always"
	buildToolWindowOnError buildToolWindowWhen = "onError"
	buildToolWindowNever   buildToolWindowWhen = "never"
)

type buildPreferences struct {
	OpenToolWindow  buildToolWindowWhen
	FocusToolWindow buildToolWindowWhen
	XcodeIndexBuild bool
}

type buildSettings struct {
	Global   buildPreferences
	Projects map[string]buildPreferences
}

type buildSettingsDraft struct {
	Global, Project               buildPreferences
	ProjectScope, ProjectOverride bool
}

func defaultBuildPreferences() buildPreferences {
	return buildPreferences{OpenToolWindow: buildToolWindowAlways, FocusToolWindow: buildToolWindowNever}
}

func defaultBuildSettings() buildSettings {
	return buildSettings{Global: defaultBuildPreferences(), Projects: map[string]buildPreferences{}}
}

func normalizeBuildPreferences(preferences buildPreferences) buildPreferences {
	defaults := defaultBuildPreferences()
	if preferences == (buildPreferences{}) {
		return defaults
	}
	if !validBuildToolWindowWhen(preferences.OpenToolWindow) {
		preferences.OpenToolWindow = defaults.OpenToolWindow
	}
	if !validBuildToolWindowWhen(preferences.FocusToolWindow) {
		preferences.FocusToolWindow = defaults.FocusToolWindow
	}
	return preferences
}

func validBuildToolWindowWhen(value buildToolWindowWhen) bool {
	return value == buildToolWindowAlways || value == buildToolWindowOnError || value == buildToolWindowNever
}

func cloneBuildSettings(settings buildSettings) buildSettings {
	settings.Global = normalizeBuildPreferences(settings.Global)
	settings.Projects = maps.Clone(settings.Projects)
	for root, preferences := range settings.Projects {
		settings.Projects[root] = normalizeBuildPreferences(preferences)
	}
	if settings.Projects == nil {
		settings.Projects = make(map[string]buildPreferences)
	}
	return settings
}

func (w *workbench) buildSettingsDraft(root string) buildSettingsDraft {
	settings := cloneBuildSettings(w.buildPreferences.Get())
	project, overridden := settings.Projects[root]
	if !overridden {
		project = settings.Global
	}
	return buildSettingsDraft{Global: settings.Global, Project: project, ProjectScope: root != "", ProjectOverride: overridden}
}

func (draft buildSettingsDraft) preferences() buildPreferences {
	if draft.ProjectScope {
		return normalizeBuildPreferences(draft.Project)
	}
	return normalizeBuildPreferences(draft.Global)
}

func (draft buildSettingsDraft) dirty(saved buildSettingsDraft) bool {
	return draft.Global != saved.Global || draft.ProjectOverride != saved.ProjectOverride ||
		draft.ProjectOverride && draft.Project != saved.Project
}

func buildSettingsDraftEqual(a, b buildSettingsDraft) bool {
	return a.Global == b.Global && a.Project == b.Project && a.ProjectScope == b.ProjectScope && a.ProjectOverride == b.ProjectOverride
}

func (w *workbench) effectiveBuildPreferences(root string) buildPreferences {
	settings := cloneBuildSettings(w.buildPreferences.Get())
	if preferences, ok := settings.Projects[root]; root != "" && ok {
		return preferences
	}
	return settings.Global
}

func buildToolWindowWhenMatches(when buildToolWindowWhen, onError bool) bool {
	return when == buildToolWindowAlways || onError && when == buildToolWindowOnError
}

func (w *workbench) showBuildToolWindow(tree *projectTree, onError bool) {
	preferences := w.effectiveBuildPreferences(tree.root.Path)
	if !buildToolWindowWhenMatches(preferences.OpenToolWindow, onError) {
		return
	}
	tree.docks.show(buildPaneID)
	if buildToolWindowWhenMatches(preferences.FocusToolWindow, onError) {
		w.focusDockContent(tree, buildPaneID)
	}
}

func (w *workbench) applyBuildSettings(d *settingsDialog) error {
	next, saved := d.build.Get(), d.savedBuild
	next.Global = normalizeBuildPreferences(next.Global)
	next.Project = normalizeBuildPreferences(next.Project)
	if !next.dirty(saved) {
		return nil
	}
	settings := cloneBuildSettings(w.buildPreferences.Get())
	if next.Global != saved.Global {
		settings.Global = next.Global
	}
	if d.projectRoot != "" && (next.ProjectOverride != saved.ProjectOverride || next.ProjectOverride && next.Project != saved.Project) {
		if !next.ProjectOverride || next.Project == next.Global {
			delete(settings.Projects, d.projectRoot)
		} else {
			settings.Projects[d.projectRoot] = next.Project
		}
	}
	if err := w.buildPreferences.Set(settings); err != nil {
		return err
	}
	d.savedBuild = w.buildSettingsDraft(d.projectRoot)
	d.build.Set(d.savedBuild)
	return nil
}

func (w *workbench) compilerSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	read := func() buildPreferences { return d.build.Get().preferences() }
	change := func(update func(*buildPreferences)) {
		d.build.Update(func(draft buildSettingsDraft) buildSettingsDraft {
			preferences := &draft.Global
			if draft.ProjectScope {
				if !draft.ProjectOverride {
					draft.Project = draft.Global
					draft.ProjectOverride = true
				}
				preferences = &draft.Project
			}
			update(preferences)
			if draft.ProjectScope && draft.Project == draft.Global {
				draft.ProjectOverride = false
				draft.Project = draft.Global
			}
			return draft
		})
	}
	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.compiler", func() bool { return d.build.Get().ProjectScope }, func(project bool) {
			d.build.Update(func(draft buildSettingsDraft) buildSettingsDraft {
				draft.ProjectScope = project
				return draft
			})
		})
	}
	whenOptions := []func() string{tr.SettingsFoldingAlways, tr.SettingsBuildOnlyOnErrors, tr.SettingsGitFetchTagsNever}
	whenValues := []buildToolWindowWhen{buildToolWindowAlways, buildToolWindowOnError, buildToolWindowNever}
	selectWhen := func(id string, label, hint func() string, readValue func(buildPreferences) buildToolWindowWhen,
		writeValue func(*buildPreferences) *buildToolWindowWhen) core.Node {
		return core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
			settingsLanguageRow(settingsLabel(cx, settingsLabelWithColon(cx, label)), w.welcomeSelect(cx, welcomePicker{
				id: id, label: label, options: whenOptions, minWidth: 190,
				selected: func() int { return slices.Index(whenValues, readValue(read())) },
				choose: func(index int) {
					change(func(preferences *buildPreferences) { *writeValue(preferences) = whenValues[index] })
				},
			})),
			core.Text{ContentFunc: hint, Style: core.Style{FontSize: labelSize, MaxWidth: core.Pt(520)}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		}}
	}
	return settingsPageWithHeader(compilerSettingsPage,
		settingsBreadcrumbWithActions(cx, scope, tr.SettingsBuildExecutionDeployment, tr.SettingsBuildCompiler),
		selectWhen("settings.compiler.openToolWindow", tr.SettingsBuildOpenToolWindow, tr.SettingsBuildOpenToolWindowHint,
			func(preferences buildPreferences) buildToolWindowWhen { return preferences.OpenToolWindow },
			func(preferences *buildPreferences) *buildToolWindowWhen { return &preferences.OpenToolWindow }),
		selectWhen("settings.compiler.focusToolWindow", tr.SettingsBuildFocusToolWindow, tr.SettingsBuildFocusToolWindowHint,
			func(preferences buildPreferences) buildToolWindowWhen { return preferences.FocusToolWindow },
			func(preferences *buildPreferences) *buildToolWindowWhen { return &preferences.FocusToolWindow }),
		settingsCheckboxHint(cx,
			settingsCheckbox(cx, "settings.compiler.xcodeIndexBuild", tr.SettingsBuildXcodeIndexBuild,
				func() bool { return read().XcodeIndexBuild },
				func(on bool) { change(func(p *buildPreferences) { p.XcodeIndexBuild = on }) }),
			tr.SettingsBuildXcodeIndexBuildHint))
}

func compilerPageSearchTerms(tr locales.Messages) []string {
	en := locales.In("en")
	return []string{tr.SettingsBuildCompiler(), en.SettingsBuildCompiler(), tr.SettingsBuildOpenToolWindow(), en.SettingsBuildOpenToolWindow(),
		tr.SettingsBuildFocusToolWindow(), en.SettingsBuildFocusToolWindow(), tr.SettingsBuildXcodeIndexBuild(), en.SettingsBuildXcodeIndexBuild(),
		"build tool window", "automatic build", "before launch", "xcode"}
}
