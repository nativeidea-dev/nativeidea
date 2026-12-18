package workbench

import (
	"maps"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	runSettingsPage           = "build.run"
	minimumTerminationTimeout = 0
	maximumTerminationTimeout = 600_000
	defaultTerminationTimeout = 3_000
)

type runPreferences struct {
	ConfirmRerun       bool
	ConfirmTerminate   bool
	ShowOnStart        bool
	PinTabs            bool
	TerminationTimeout int
}

type runSettings struct {
	Global   runPreferences
	Projects map[string]editorGeneralOverrides
}

type runSettingsDraft struct {
	Global       runPreferences
	Project      editorGeneralOverrides
	ProjectScope bool
}

func defaultRunPreferences() runPreferences {
	return runPreferences{ConfirmRerun: true, ConfirmTerminate: true, ShowOnStart: true, TerminationTimeout: defaultTerminationTimeout}
}

func normalizeRunPreferences(preferences runPreferences) runPreferences {
	defaults := defaultRunPreferences()
	if preferences == (runPreferences{}) {
		return defaults
	}
	if preferences.TerminationTimeout < minimumTerminationTimeout || preferences.TerminationTimeout > maximumTerminationTimeout {
		preferences.TerminationTimeout = defaults.TerminationTimeout
	}
	return preferences
}

func defaultRunSettings() runSettings {
	return runSettings{Global: defaultRunPreferences(), Projects: map[string]editorGeneralOverrides{}}
}

func cloneRunSettings(settings runSettings) runSettings {
	settings.Global = normalizeRunPreferences(settings.Global)
	settings.Projects = maps.Clone(settings.Projects)
	if settings.Projects == nil {
		settings.Projects = make(map[string]editorGeneralOverrides)
	}
	for root, overrides := range settings.Projects {
		settings.Projects[root] = maps.Clone(overrides)
	}
	return settings
}

func (w *workbench) runSettingsDraft(root string) runSettingsDraft {
	settings := cloneRunSettings(w.runPreferences.Get())
	return runSettingsDraft{Global: settings.Global, Project: settings.Projects[root], ProjectScope: root != ""}
}

func (d runSettingsDraft) preferences() runPreferences {
	if d.ProjectScope {
		return normalizeRunPreferences(applyEditorOverrides(d.Project, d.Global))
	}
	return normalizeRunPreferences(d.Global)
}

func (d runSettingsDraft) dirty(saved runSettingsDraft) bool {
	return d.Global != saved.Global || !d.Project.equal(saved.Project)
}

func runSettingsDraftEqual(a, b runSettingsDraft) bool {
	return a.ProjectScope == b.ProjectScope && !a.dirty(b)
}

func setRunValue[T comparable](draft *core.Signal[runSettingsDraft], key string, field func(*runPreferences) *T, value T) {
	draft.Update(func(d runSettingsDraft) runSettingsDraft {
		if d.ProjectScope {
			preferences := d.preferences()
			if *field(&preferences) == value {
				return d
			}
			d.Project = updateEditorOverride(d.Project, key, *field(&d.Global), value)
			return d
		}
		*field(&d.Global) = value
		return d
	})
}

func (w *workbench) effectiveRunPreferences(root string) runPreferences {
	settings := cloneRunSettings(w.runPreferences.Get())
	if overrides, ok := settings.Projects[root]; root != "" && ok {
		return normalizeRunPreferences(applyEditorOverrides(overrides, settings.Global))
	}
	return settings.Global
}

func (w *workbench) applyRunSettings(d *settingsDialog) error {
	next, saved := d.run.Get(), d.savedRun
	next.Global = normalizeRunPreferences(next.Global)
	if !next.dirty(saved) {
		return nil
	}
	settings := cloneRunSettings(w.runPreferences.Get())
	if next.Global != saved.Global {
		settings.Global = next.Global
	}
	if d.projectRoot != "" && !next.Project.equal(saved.Project) {
		if len(next.Project) == 0 {
			delete(settings.Projects, d.projectRoot)
		} else {
			settings.Projects[d.projectRoot] = maps.Clone(next.Project)
		}
	}
	if err := w.runPreferences.Set(settings); err != nil {
		return err
	}
	d.savedRun = w.runSettingsDraft(d.projectRoot)
	d.savedRun.ProjectScope = next.ProjectScope
	d.run.Set(d.savedRun)
	return nil
}

func (w *workbench) runSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	read := func() runPreferences { return d.run.Get().preferences() }
	check := func(id, key string, label func() string, field func(*runPreferences) *bool) core.Node {
		return settingsCheckbox(cx, "settings.run."+id, label, func() bool {
			preferences := read()
			return *field(&preferences)
		}, func(value bool) { setRunValue(d.run, key, field, value) })
	}
	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.run", func() bool { return d.run.Get().ProjectScope }, func(project bool) {
			d.run.Update(func(draft runSettingsDraft) runSettingsDraft { draft.ProjectScope = project; return draft })
		})
	}
	timeout := core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
		core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
			settingsLabel(cx, settingsLabelWithColon(cx, tr.SettingsRunTerminationTimeout)),
			settingsInteger(cx, "settings.run.terminationTimeout", tr.SettingsRunTerminationTimeout,
				minimumTerminationTimeout, maximumTerminationTimeout,
				func() int { return read().TerminationTimeout }, func(value int) {
					setRunValue(d.run, "TerminationTimeout", func(p *runPreferences) *int { return &p.TerminationTimeout }, value)
				}, nil),
			core.Text{Content: "ms", Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		}},
		core.Text{ContentFunc: tr.SettingsRunTerminationTimeoutHint, Style: core.Style{FontSize: labelSize, MaxWidth: core.Pt(520)}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
	}}
	return settingsPageWithHeader(runSettingsPage,
		settingsBreadcrumbWithActions(cx, scope, tr.SettingsBuildExecutionDeployment, tr.SettingsRunDebug),
		check("confirmRerun", "ConfirmRerun", tr.SettingsRunConfirmRerun, func(p *runPreferences) *bool { return &p.ConfirmRerun }),
		check("confirmTerminate", "ConfirmTerminate", tr.SettingsRunConfirmTerminate, func(p *runPreferences) *bool { return &p.ConfirmTerminate }),
		check("showOnStart", "ShowOnStart", tr.SettingsRunShowOnStart, func(p *runPreferences) *bool { return &p.ShowOnStart }),
		settingsCheckboxHint(cx, check("pinTabs", "PinTabs", tr.SettingsRunPinTabs, func(p *runPreferences) *bool { return &p.PinTabs }), tr.SettingsRunPinTabsHint),
		timeout)
}

func runSettingsSearchTerms(tr locales.Messages) []string {
	en := locales.In("en")
	return []string{
		tr.SettingsRunDebug(), en.SettingsRunDebug(), tr.SettingsRunConfirmRerun(), en.SettingsRunConfirmRerun(),
		tr.SettingsRunConfirmTerminate(), en.SettingsRunConfirmTerminate(), tr.SettingsRunShowOnStart(), en.SettingsRunShowOnStart(),
		tr.SettingsRunPinTabs(), en.SettingsRunPinTabs(), tr.SettingsRunPinTabsHint(), en.SettingsRunPinTabsHint(),
		tr.SettingsRunTerminationTimeout(), en.SettingsRunTerminationTimeout(), tr.SettingsRunTerminationTimeoutHint(), en.SettingsRunTerminationTimeoutHint(),
		"run configuration", "rerun", "terminate", "process", "launch", "termination", "termination timeout", "process termination timeout",
	}
}
