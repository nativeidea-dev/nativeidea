package workbench

import (
	"maps"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/locales"
)

type debuggerSteppingPreferences struct {
	SkipLibraryCode bool
}

type debuggerSteppingSettings struct {
	Global   debuggerSteppingPreferences
	Projects map[string]editorGeneralOverrides
}

type debuggerSteppingSettingsDraft struct {
	Global       debuggerSteppingPreferences
	Project      editorGeneralOverrides
	ProjectScope bool
}

func defaultDebuggerSteppingPreferences() debuggerSteppingPreferences {
	return debuggerSteppingPreferences{SkipLibraryCode: true}
}

func defaultDebuggerSteppingSettings() debuggerSteppingSettings {
	return debuggerSteppingSettings{
		Global:   defaultDebuggerSteppingPreferences(),
		Projects: map[string]editorGeneralOverrides{},
	}
}

func cloneDebuggerSteppingSettings(settings debuggerSteppingSettings) debuggerSteppingSettings {
	settings.Projects = maps.Clone(settings.Projects)
	if settings.Projects == nil {
		settings.Projects = make(map[string]editorGeneralOverrides)
	}
	for root, overrides := range settings.Projects {
		settings.Projects[root] = maps.Clone(overrides)
	}
	return settings
}

func (w *workbench) debuggerSteppingSettingsDraft(root string) debuggerSteppingSettingsDraft {
	settings := cloneDebuggerSteppingSettings(w.debuggerStepping.Get())
	return debuggerSteppingSettingsDraft{Global: settings.Global, Project: settings.Projects[root], ProjectScope: root != ""}
}

func (d debuggerSteppingSettingsDraft) preferences() debuggerSteppingPreferences {
	if d.ProjectScope {
		return applyEditorOverrides(d.Project, d.Global)
	}
	return d.Global
}

func (d debuggerSteppingSettingsDraft) dirty(saved debuggerSteppingSettingsDraft) bool {
	return d.Global != saved.Global || !d.Project.equal(saved.Project)
}

func debuggerSteppingSettingsDraftEqual(a, b debuggerSteppingSettingsDraft) bool {
	return a.ProjectScope == b.ProjectScope && !a.dirty(b)
}

func setDebuggerSteppingValue(draft *core.Signal[debuggerSteppingSettingsDraft], value bool) {
	draft.Update(func(d debuggerSteppingSettingsDraft) debuggerSteppingSettingsDraft {
		if d.ProjectScope {
			d.Project = updateEditorOverride(d.Project, "SkipLibraryCode", d.Global.SkipLibraryCode, value)
		} else {
			d.Global.SkipLibraryCode = value
		}
		return d
	})
}

func (w *workbench) effectiveDebuggerSteppingPreferences(root string) debuggerSteppingPreferences {
	settings := w.debuggerStepping.Get()
	if overrides, ok := settings.Projects[root]; root != "" && ok {
		return applyEditorOverrides(overrides, settings.Global)
	}
	return settings.Global
}

func (w *workbench) applyDebuggerSteppingSettings(d *settingsDialog) error {
	next, saved := d.debuggerStepping.Get(), d.savedDebuggerStepping
	if !next.dirty(saved) {
		return nil
	}
	settings := cloneDebuggerSteppingSettings(w.debuggerStepping.Get())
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
	if err := w.debuggerStepping.Set(settings); err != nil {
		return err
	}
	d.savedDebuggerStepping = w.debuggerSteppingSettingsDraft(d.projectRoot)
	d.savedDebuggerStepping.ProjectScope = next.ProjectScope
	d.debuggerStepping.Set(d.savedDebuggerStepping)
	return nil
}

func (w *workbench) debuggerSteppingSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	read := func() bool { return d.debuggerStepping.Get().preferences().SkipLibraryCode }
	control := settingsCheckbox(cx, "settings.debugger.stepping.skipLibraryCode", tr.SettingsDebuggerSkipLibraryCode,
		read, func(value bool) { setDebuggerSteppingValue(d.debuggerStepping, value) })
	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.debugger.stepping", func() bool {
			return d.debuggerStepping.Get().ProjectScope
		}, func(project bool) {
			d.debuggerStepping.Update(func(draft debuggerSteppingSettingsDraft) debuggerSteppingSettingsDraft {
				draft.ProjectScope = project
				return draft
			})
		})
	}
	return settingsPageWithHeader(debuggerSteppingSettingsPage,
		settingsBreadcrumbWithActions(cx, scope, tr.SettingsBuildExecutionDeployment, tr.SettingsDebugger, tr.SettingsStepping),
		settingsCheckboxHint(cx, control, tr.SettingsDebuggerSkipLibraryCodeHint))
}

func debuggerSteppingSearchTerms(tr locales.Messages) []string {
	en := locales.In("en")
	return []string{
		tr.SettingsStepping(), en.SettingsStepping(),
		tr.SettingsDebuggerSkipLibraryCode(), en.SettingsDebuggerSkipLibraryCode(),
		tr.SettingsDebuggerSkipLibraryCodeHint(), en.SettingsDebuggerSkipLibraryCodeHint(),
		"step into", "library", "just my code", "justmycode", "skipfiles", "node_modules",
	}
}
