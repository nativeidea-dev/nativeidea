package workbench

import (
	"maps"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/locales"
)

type pythonDebuggerPreferences struct {
	AttachSubprocess bool
	Gevent           bool
}

type pythonDebuggerSettings struct {
	Global   pythonDebuggerPreferences
	Projects map[string]editorGeneralOverrides
}

type pythonDebuggerSettingsDraft struct {
	Global       pythonDebuggerPreferences
	Project      editorGeneralOverrides
	ProjectScope bool
}

func defaultPythonDebuggerPreferences() pythonDebuggerPreferences {
	return pythonDebuggerPreferences{AttachSubprocess: true}
}

func defaultPythonDebuggerSettings() pythonDebuggerSettings {
	return pythonDebuggerSettings{
		Global:   defaultPythonDebuggerPreferences(),
		Projects: map[string]editorGeneralOverrides{},
	}
}

func clonePythonDebuggerSettings(settings pythonDebuggerSettings) pythonDebuggerSettings {
	settings.Projects = maps.Clone(settings.Projects)
	if settings.Projects == nil {
		settings.Projects = make(map[string]editorGeneralOverrides)
	}
	for root, overrides := range settings.Projects {
		settings.Projects[root] = maps.Clone(overrides)
	}
	return settings
}

func (w *workbench) pythonDebuggerSettingsDraft(root string) pythonDebuggerSettingsDraft {
	settings := clonePythonDebuggerSettings(w.pythonDebugger.Get())
	return pythonDebuggerSettingsDraft{Global: settings.Global, Project: settings.Projects[root], ProjectScope: root != ""}
}

func (d pythonDebuggerSettingsDraft) preferences() pythonDebuggerPreferences {
	if d.ProjectScope {
		return applyEditorOverrides(d.Project, d.Global)
	}
	return d.Global
}

func (d pythonDebuggerSettingsDraft) dirty(saved pythonDebuggerSettingsDraft) bool {
	return d.Global != saved.Global || !d.Project.equal(saved.Project)
}

func pythonDebuggerSettingsDraftEqual(a, b pythonDebuggerSettingsDraft) bool {
	return a.ProjectScope == b.ProjectScope && !a.dirty(b)
}

func setPythonDebuggerValue[T comparable](draft *core.Signal[pythonDebuggerSettingsDraft], key string,
	field func(*pythonDebuggerPreferences) *T, value T) {
	draft.Update(func(d pythonDebuggerSettingsDraft) pythonDebuggerSettingsDraft {
		if d.ProjectScope {
			d.Project = updateEditorOverride(d.Project, key, *field(&d.Global), value)
		} else {
			*field(&d.Global) = value
		}
		return d
	})
}

func (w *workbench) effectivePythonDebuggerPreferences(root string) pythonDebuggerPreferences {
	settings := w.pythonDebugger.Get()
	if overrides, ok := settings.Projects[root]; root != "" && ok {
		return applyEditorOverrides(overrides, settings.Global)
	}
	return settings.Global
}

func (w *workbench) applyPythonDebuggerSettings(d *settingsDialog) error {
	next, saved := d.pythonDebugger.Get(), d.savedPythonDebugger
	if !next.dirty(saved) {
		return nil
	}
	settings := clonePythonDebuggerSettings(w.pythonDebugger.Get())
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
	if err := w.pythonDebugger.Set(settings); err != nil {
		return err
	}
	d.savedPythonDebugger = w.pythonDebuggerSettingsDraft(d.projectRoot)
	d.savedPythonDebugger.ProjectScope = next.ProjectScope
	d.pythonDebugger.Set(d.savedPythonDebugger)
	return nil
}

func (w *workbench) pythonDebuggerSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	read := func() pythonDebuggerPreferences { return d.pythonDebugger.Get().preferences() }
	check := func(id, key string, label func() string, field func(*pythonDebuggerPreferences) *bool) core.Node {
		return settingsCheckbox(cx, "settings.pythonDebugger."+id, label,
			func() bool {
				preferences := read()
				return *field(&preferences)
			},
			func(value bool) { setPythonDebuggerValue(d.pythonDebugger, key, field, value) })
	}
	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.pythonDebugger", func() bool {
			return d.pythonDebugger.Get().ProjectScope
		}, func(project bool) {
			d.pythonDebugger.Update(func(draft pythonDebuggerSettingsDraft) pythonDebuggerSettingsDraft {
				draft.ProjectScope = project
				return draft
			})
		})
	}
	return settingsPageWithHeader("build.pythonDebugger",
		settingsBreadcrumbWithActions(cx, scope, tr.SettingsBuildExecutionDeployment, tr.SettingsPythonDebugger),
		check("attachSubprocess", "AttachSubprocess", tr.SettingsPythonAttachSubprocess, func(p *pythonDebuggerPreferences) *bool { return &p.AttachSubprocess }),
		settingsCheckboxHint(cx,
			check("gevent", "Gevent", tr.SettingsPythonGevent, func(p *pythonDebuggerPreferences) *bool { return &p.Gevent }),
			tr.SettingsPythonGeventHint))
}

func pythonDebuggerSearchTerms(tr locales.Messages) []string {
	en := locales.In("en")
	return []string{
		tr.SettingsPythonDebugger(), en.SettingsPythonDebugger(),
		tr.SettingsPythonAttachSubprocess(), en.SettingsPythonAttachSubprocess(),
		tr.SettingsPythonGevent(), en.SettingsPythonGevent(),
		tr.SettingsPythonGeventHint(), en.SettingsPythonGeventHint(),
		"python", "debugpy", "gevent", "subprocess",
	}
}
