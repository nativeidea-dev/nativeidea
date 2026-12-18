package workbench

import (
	"maps"
	"path/filepath"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type fileEncodingPreferences struct {
	Global, Project, Properties string
	NativeToASCII               bool
	UTF8BOM                     string
}

type fileEncodingDraft struct {
	Global, Project               fileEncodingPreferences
	ProjectScope, ProjectOverride bool
}

func defaultFileEncodingPreferences() fileEncodingPreferences {
	return fileEncodingPreferences{
		Global: "utf-8", Project: "utf-8", Properties: "iso-8859-1", UTF8BOM: "never",
	}
}

func normalizeFileEncodingPreferences(value fileEncodingPreferences) fileEncodingPreferences {
	defaults := defaultFileEncodingPreferences()
	if canonical, ok := workspace.CanonicalFileEncoding(value.Global); ok {
		value.Global = canonical
	} else {
		value.Global = defaults.Global
	}
	if canonical, ok := workspace.CanonicalFileEncoding(value.Project); ok {
		value.Project = canonical
	} else {
		value.Project = defaults.Project
	}
	if canonical, ok := workspace.CanonicalFileEncoding(value.Properties); ok {
		value.Properties = canonical
	} else {
		value.Properties = defaults.Properties
	}
	switch strings.ToLower(strings.TrimSpace(value.UTF8BOM)) {
	case "always", "windows":
		value.UTF8BOM = strings.ToLower(strings.TrimSpace(value.UTF8BOM))
	default:
		value.UTF8BOM = "never"
	}
	return value
}

func sameFileEncodingPreferences(a, b fileEncodingPreferences) bool {
	return normalizeFileEncodingPreferences(a) == normalizeFileEncodingPreferences(b)
}

func (w *workbench) fileEncodingDraft(root string) fileEncodingDraft {
	global := normalizeFileEncodingPreferences(w.fileEncodingPreferences.Get())
	project := global
	projectOverride := false
	if root != "" {
		if configured, exists := w.fileEncodingProjects.Get()[root]; exists {
			project = normalizeFileEncodingPreferences(configured)
			projectOverride = true
		}
	}
	return fileEncodingDraft{Global: global, Project: project, ProjectOverride: projectOverride}
}

func (w *workbench) effectiveFileEncodingPreferences(root string) fileEncodingPreferences {
	preferences := normalizeFileEncodingPreferences(w.fileEncodingPreferences.Get())
	if root != "" {
		if project, exists := w.fileEncodingProjects.Get()[root]; exists {
			preferences = normalizeFileEncodingPreferences(project)
		}
	}
	return preferences
}

func (w *workbench) fileEncodingOptions(root, path string) workspace.EncodingOptions {
	preferences := w.effectiveFileEncodingPreferences(root)
	codeStyle := w.codeStylePreferences.Get()
	if root != "" {
		if project, exists := w.codeStyleProjects.Get()[root]; exists {
			codeStyle = project
		}
	}
	fallback := preferences.Global
	if root != "" {
		fallback = preferences.Project
	}
	return workspace.EncodingOptions{
		Fallback: fallback, Properties: preferences.Properties, NativeToASCII: preferences.NativeToASCII,
		ApplyASCII: !strings.EqualFold(filepath.Ext(path), ".properties"), EditorConfigDisabled: !codeStyle.General.EditorConfig,
	}
}

func (w *workbench) applyFileEncodingSettings(d *settingsDialog) error {
	state := d.fileEncodings.Get()
	state.Global = normalizeFileEncodingPreferences(state.Global)
	state.Project = normalizeFileEncodingPreferences(state.Project)
	if !sameFileEncodingPreferences(state.Global, d.savedFileEncodings.Global) {
		if err := w.fileEncodingPreferences.Set(state.Global); err != nil {
			return err
		}
		d.savedFileEncodings.Global = state.Global
	}
	clearProjectOverride := state.ProjectOverride && sameFileEncodingPreferences(state.Project, state.Global)
	projectChanged := state.ProjectOverride != d.savedFileEncodings.ProjectOverride ||
		state.ProjectOverride && !sameFileEncodingPreferences(state.Project, d.savedFileEncodings.Project) ||
		d.savedFileEncodings.ProjectOverride && clearProjectOverride
	if d.projectRoot != "" && projectChanged {
		if err := w.fileEncodingProjects.Update(func(previous map[string]fileEncodingPreferences) map[string]fileEncodingPreferences {
			next := maps.Clone(previous)
			if next == nil {
				next = map[string]fileEncodingPreferences{}
			}
			if !state.ProjectOverride || clearProjectOverride {
				delete(next, d.projectRoot)
			} else {
				next[d.projectRoot] = state.Project
			}
			return next
		}); err != nil {
			return err
		}
		if clearProjectOverride {
			state.ProjectOverride = false
			state.Project = state.Global
			d.fileEncodings.Set(state)
		}
		d.savedFileEncodings.Project = state.Project
		d.savedFileEncodings.ProjectOverride = state.ProjectOverride
	}
	d.savedFileEncodings.ProjectScope = state.ProjectScope
	d.savedFileEncodings.ProjectOverride = state.ProjectOverride
	d.fileEncodings.Set(state)
	return nil
}

func (w *workbench) toggleNativeToASCII() {
	root := ""
	if tree := w.project.Get(); tree != nil {
		root = tree.root.Path
	}
	if root == "" {
		w.storeSetting(w.fileEncodingPreferences.Update(func(p fileEncodingPreferences) fileEncodingPreferences {
			p.NativeToASCII = !p.NativeToASCII
			return p
		}))
		return
	}
	w.storeSetting(w.fileEncodingProjects.Update(func(previous map[string]fileEncodingPreferences) map[string]fileEncodingPreferences {
		next := maps.Clone(previous)
		if next == nil {
			next = map[string]fileEncodingPreferences{}
		}
		preferences, exists := next[root]
		if !exists {
			preferences = normalizeFileEncodingPreferences(w.fileEncodingPreferences.Get())
		}
		preferences.NativeToASCII = !preferences.NativeToASCII
		next[root] = preferences
		return next
	}))
}

func (d *settingsDialog) updateFileEncodingPreferences(update func(*fileEncodingPreferences)) {
	d.fileEncodings.Update(func(state fileEncodingDraft) fileEncodingDraft {
		if state.ProjectScope {
			if !state.ProjectOverride {
				state.Project = state.Global
				state.ProjectOverride = true
			}
			update(&state.Project)
		} else {
			update(&state.Global)
		}
		return state
	})
}

type fileEncodingSelectOption struct {
	value string
	label func() string
}

func (w *workbench) fileEncodingSelect(cx *core.Scope, id string, label func() string, value func() string, options []fileEncodingSelectOption, width core.Points, onChange func(string)) core.Node {
	labels := make([]func() string, len(options))
	for index, option := range options {
		labels[index] = option.label
	}
	selected := func() int {
		current := value()
		for index, option := range options {
			if option.value == current {
				return index
			}
		}
		return 0
	}
	return w.welcomeSelect(cx, welcomePicker{
		id: id, label: label, options: labels, selected: selected, minWidth: width,
		choose: func(index int) { onChange(options[index].value) },
	})
}

func (w *workbench) fileEncodingSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	encodingOptions := workspace.FileEncodings()
	options := make([]fileEncodingSelectOption, len(encodingOptions))
	for index, option := range encodingOptions {
		option := option
		options[index] = fileEncodingSelectOption{value: option.ID, label: func() string { return option.Label }}
	}
	state := func() fileEncodingPreferences {
		draft := d.fileEncodings.Get()
		if draft.ProjectScope {
			if draft.ProjectOverride {
				return draft.Project
			}
			return draft.Global
		}
		return draft.Global
	}
	field := func(id string, label, hint func() string, value func(fileEncodingPreferences) string, update func(*fileEncodingPreferences, string)) core.Node {
		return core.View{TestID: id + ".row", Style: core.Style{AlignSelf: core.AlignStretch, Gap: 5}, Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Gap: 12, AlignItems: core.AlignCenter}), Children: []core.Node{
				core.Text{ContentFunc: label, Style: core.Style{MinWidth: core.Pt(0), FlexShrink: core.NoShrink}},
				w.fileEncodingSelect(cx, id, label, func() string { return value(state()) }, options, 190, func(next string) {
					d.updateFileEncodingPreferences(func(p *fileEncodingPreferences) { update(p, next) })
				}),
			}},
			core.Show{When: func() bool { return hint() != "" }, Then: func(cx *core.Scope) core.Node {
				return core.Text{ContentFunc: hint, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
			}},
		}}
	}
	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.fileEncodings.scope", func() bool { return d.fileEncodings.Get().ProjectScope }, func(project bool) {
			d.fileEncodings.Update(func(p fileEncodingDraft) fileEncodingDraft { p.ProjectScope = project; return p })
		})
	}
	fields := []core.Node{
		field("settings.fileEncodings.global", tr.SettingsGlobalEncoding, tr.SettingsGlobalEncodingHint,
			func(p fileEncodingPreferences) string { return p.Global }, func(p *fileEncodingPreferences, value string) { p.Global = value }),
		field("settings.fileEncodings.project", tr.SettingsProjectEncoding, tr.SettingsProjectEncodingHint,
			func(p fileEncodingPreferences) string { return p.Project }, func(p *fileEncodingPreferences, value string) { p.Project = value }),
		settingsSectionTitle(cx, tr.SettingsPropertiesFiles),
		field("settings.fileEncodings.properties", tr.SettingsPropertiesEncoding, func() string { return "" },
			func(p fileEncodingPreferences) string { return p.Properties }, func(p *fileEncodingPreferences, value string) { p.Properties = value }),
		ui.Checkbox{TestID: "settings.fileEncodings.nativeToASCII", TextFunc: tr.SettingsNativeToASCII,
			Checked: func() bool { return state().NativeToASCII }, OnChange: func(enabled bool) {
				d.updateFileEncodingPreferences(func(p *fileEncodingPreferences) { p.NativeToASCII = enabled })
			}},
		settingsSectionTitle(cx, tr.SettingsCreateFiles),
		core.View{Style: core.Style{AlignSelf: core.AlignStretch, Gap: 5}, Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Gap: 12, AlignItems: core.AlignCenter}), Children: []core.Node{
				core.Text{ContentFunc: tr.SettingsCreateUTF8Files, Style: core.Style{MinWidth: core.Pt(0), FlexShrink: core.NoShrink}},
				w.fileEncodingSelect(cx, "settings.fileEncodings.utf8BOM", tr.SettingsCreateUTF8Files,
					func() string { return state().UTF8BOM }, []fileEncodingSelectOption{
						{value: "never", label: tr.SettingsBOMNever},
						{value: "always", label: tr.SettingsBOMAlways},
						{value: "windows", label: tr.SettingsBOMWindows},
					}, 190, func(value string) {
						d.updateFileEncodingPreferences(func(p *fileEncodingPreferences) { p.UTF8BOM = value })
					}),
			}},
			core.Text{ContentFunc: tr.SettingsEncodingEditorConfigHint, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		}},
	}
	return settingsPageWithHeader("settings.fileEncodings", settingsBreadcrumbWithActions(cx, scope, tr.EditorSettings, tr.SettingsFileEncodings), fields...)
}
