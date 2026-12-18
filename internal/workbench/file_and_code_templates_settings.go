package workbench

import (
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/fileandcodetemplates"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func normalizedFileAndCodeTemplatesSettings(settings fileandcodetemplates.PersistentSettings) fileandcodetemplates.PersistentSettings {
	settings = fileandcodetemplates.ClonePersistent(settings)
	settings.Default = fileandcodetemplates.Normalize(settings.Default)
	if settings.Projects == nil {
		settings.Projects = map[string]fileandcodetemplates.Preferences{}
	}
	if settings.Schemes == nil {
		settings.Schemes = map[string]fileandcodetemplates.Scheme{}
	}
	for root, scheme := range settings.Schemes {
		if scheme != fileandcodetemplates.SchemeProject {
			delete(settings.Schemes, root)
		}
	}
	for root, preferences := range settings.Projects {
		settings.Projects[root] = fileandcodetemplates.Normalize(preferences)
	}
	return settings
}

func (w *workbench) fileAndCodeTemplatesDraft(root string) fileandcodetemplates.Draft {
	settings := normalizedFileAndCodeTemplatesSettings(w.fileAndCodeTemplatesSettings.Get())
	scheme := settings.Schemes[root]
	if scheme != fileandcodetemplates.SchemeProject {
		scheme = fileandcodetemplates.SchemeDefault
	}
	project, initialized := settings.Projects[root]
	if !initialized {
		project = fileandcodetemplates.ClonePreferences(settings.Default)
	}
	return fileandcodetemplates.Draft{
		Default:            fileandcodetemplates.ClonePreferences(settings.Default),
		Project:            fileandcodetemplates.ClonePreferences(project),
		ProjectInitialized: initialized,
		Scheme:             scheme,
	}
}

func (w *workbench) effectiveFileAndCodeTemplatesPreferences(root string) fileandcodetemplates.Preferences {
	settings := normalizedFileAndCodeTemplatesSettings(w.fileAndCodeTemplatesSettings.Get())
	if root != "" && settings.Schemes[root] == fileandcodetemplates.SchemeProject {
		if project, ok := settings.Projects[root]; ok {
			return fileandcodetemplates.ClonePreferences(project)
		}
	}
	return fileandcodetemplates.ClonePreferences(settings.Default)
}

func fileAndCodeTemplatesDraftPreferences(d fileandcodetemplates.Draft) fileandcodetemplates.Preferences {
	if d.Scheme == fileandcodetemplates.SchemeProject {
		return fileandcodetemplates.ClonePreferences(d.Project)
	}
	return fileandcodetemplates.ClonePreferences(d.Default)
}

func (w *workbench) applyFileAndCodeTemplatesSettings(d *settingsDialog) error {
	draft := fileandcodetemplates.CloneDraft(d.fileAndCodeTemplates.Get())
	if reflectFileAndCodeTemplateDraftEqual(draft, d.savedFileAndCodeTemplates) {
		return nil
	}
	settings := normalizedFileAndCodeTemplatesSettings(w.fileAndCodeTemplatesSettings.Get())
	settings.Default = fileandcodetemplates.ClonePreferences(draft.Default)
	if d.projectRoot != "" {
		if draft.ProjectInitialized {
			if settings.Projects == nil {
				settings.Projects = map[string]fileandcodetemplates.Preferences{}
			}
			settings.Projects[d.projectRoot] = fileandcodetemplates.ClonePreferences(draft.Project)
		} else {
			delete(settings.Projects, d.projectRoot)
		}
		if draft.Scheme == fileandcodetemplates.SchemeProject {
			settings.Schemes[d.projectRoot] = fileandcodetemplates.SchemeProject
		} else {
			delete(settings.Schemes, d.projectRoot)
		}
	}
	if err := w.fileAndCodeTemplatesSettings.Set(settings); err != nil {
		return err
	}
	d.savedFileAndCodeTemplates = fileandcodetemplates.CloneDraft(draft)
	d.fileAndCodeTemplates.Set(draft)
	return nil
}

func (d *settingsDialog) updateFileAndCodeTemplatesPreferences(change func(*fileandcodetemplates.Preferences)) {
	d.fileAndCodeTemplates.Update(func(draft fileandcodetemplates.Draft) fileandcodetemplates.Draft {
		preferences := fileAndCodeTemplatesDraftPreferences(draft)
		change(&preferences)
		if draft.Scheme == fileandcodetemplates.SchemeProject {
			draft.Project = preferences
		} else {
			draft.Default = preferences
		}
		return draft
	})
}

func (d *settingsDialog) chooseFileAndCodeTemplateScheme(scheme fileandcodetemplates.Scheme) {
	d.fileAndCodeTemplates.Update(func(draft fileandcodetemplates.Draft) fileandcodetemplates.Draft {
		if scheme == fileandcodetemplates.SchemeProject && !draft.ProjectInitialized {
			draft.Project = fileandcodetemplates.ClonePreferences(draft.Default)
			draft.ProjectInitialized = true
		}
		draft.Scheme = scheme
		return draft
	})
}

func (d *settingsDialog) saveFileAndCodeTemplate(template fileandcodetemplates.Template) {
	d.updateFileAndCodeTemplatesPreferences(func(preferences *fileandcodetemplates.Preferences) {
		preferences.Templates[template.ID] = fileandcodetemplates.CloneTemplate(template)
		preferences.Deleted = removeTemplateID(preferences.Deleted, template.ID)
	})
}

func (d *settingsDialog) replaceFileAndCodeTemplatesPreferences(preferences fileandcodetemplates.Preferences) {
	d.fileAndCodeTemplates.Update(func(draft fileandcodetemplates.Draft) fileandcodetemplates.Draft {
		if draft.Scheme == fileandcodetemplates.SchemeProject {
			draft.Project = fileandcodetemplates.ClonePreferences(preferences)
		} else {
			draft.Default = fileandcodetemplates.ClonePreferences(preferences)
		}
		return draft
	})
}

func (d *settingsDialog) removeFileAndCodeTemplate(id string) {
	d.updateFileAndCodeTemplatesPreferences(func(preferences *fileandcodetemplates.Preferences) {
		delete(preferences.Templates, id)
		if isBuiltinFileAndCodeTemplateID(id) {
			preferences.Deleted = appendUnique(preferences.Deleted, id)
		}
	})
}

func (d *settingsDialog) resetFileAndCodeTemplate(id string) {
	d.updateFileAndCodeTemplatesPreferences(func(preferences *fileandcodetemplates.Preferences) {
		delete(preferences.Templates, id)
		preferences.Deleted = removeTemplateID(preferences.Deleted, id)
	})
}

func (d *settingsDialog) saveTemplateInclude(fragment fileandcodetemplates.Fragment, previous string) {
	d.updateFileAndCodeTemplatesPreferences(func(preferences *fileandcodetemplates.Preferences) {
		if previous != fragment.Name {
			delete(preferences.Includes, previous)
			if isBuiltinIncludeName(previous) {
				preferences.DeletedIncludes = appendUnique(preferences.DeletedIncludes, previous)
			}
		}
		preferences.Includes[fragment.Name] = fragment
		preferences.DeletedIncludes = removeTemplateID(preferences.DeletedIncludes, fragment.Name)
	})
}

func (d *settingsDialog) removeTemplateInclude(name string) {
	d.updateFileAndCodeTemplatesPreferences(func(preferences *fileandcodetemplates.Preferences) {
		delete(preferences.Includes, name)
		if isBuiltinIncludeName(name) {
			preferences.DeletedIncludes = appendUnique(preferences.DeletedIncludes, name)
		}
	})
}

func (d *settingsDialog) resetTemplateInclude(name string) {
	d.updateFileAndCodeTemplatesPreferences(func(preferences *fileandcodetemplates.Preferences) {
		delete(preferences.Includes, name)
		preferences.DeletedIncludes = removeTemplateID(preferences.DeletedIncludes, name)
	})
}

func (d *settingsDialog) saveCodeTemplate(name, body string) {
	d.updateFileAndCodeTemplatesPreferences(func(preferences *fileandcodetemplates.Preferences) {
		preferences.Code[name] = body
	})
}

func (d *settingsDialog) resetCodeTemplate(name string) {
	d.updateFileAndCodeTemplatesPreferences(func(preferences *fileandcodetemplates.Preferences) {
		delete(preferences.Code, name)
	})
}

func (w *workbench) fileAndCodeTemplatesSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	scheme := w.welcomeSelect(cx, welcomePicker{
		id: "settings.fileAndCodeTemplates.scheme", label: tr.SettingsFileAndCodeTemplatesScheme, minWidth: 180,
		options: []func() string{tr.SettingsFileAndCodeTemplatesDefault, tr.SettingsFileAndCodeTemplatesProject},
		selected: func() int {
			if d.fileAndCodeTemplates.Get().Scheme == fileandcodetemplates.SchemeProject {
				return 1
			}
			return 0
		},
		choose: func(index int) {
			if index == 1 {
				d.chooseFileAndCodeTemplateScheme(fileandcodetemplates.SchemeProject)
			} else {
				d.chooseFileAndCodeTemplateScheme(fileandcodetemplates.SchemeDefault)
			}
		},
		disabled: func() bool { return d.projectRoot == "" },
	})
	tab := func(id string, label func() string) core.Node {
		selected := func() bool { return d.fileAndCodeTemplatesTab.Get() == id }
		return core.View{TestID: "settings.fileAndCodeTemplates.tab." + id, Role: core.RoleTab, Selected: selected,
			OnPress: func(core.PressEvent) { d.fileAndCodeTemplatesTab.Set(id) },
			Style:   row.Merge(core.Style{Height: core.Pt(26), Padding: core.Symmetric(0, 9), CornerRadius: 4}),
			StyleFunc: func() core.Style {
				p := cx.Palette()
				if selected() {
					return core.Style{Background: p.Colors["treeHover"], Color: p.Colors["strong"]}
				}
				return core.Style{Color: p.Colors["textMuted"], Hover: &core.Style{Background: p.Colors["treeHover"], Color: p.Colors["strong"]}}
			},
			Children: []core.Node{core.Text{ContentFunc: label, Style: core.Style{FontSize: labelSize}}}}
	}
	tabs := core.View{Role: core.RoleTabList, LabelFunc: tr.SettingsFileAndCodeTemplatesKinds,
		Style:     row.Merge(core.Style{Gap: 3, Padding: core.All(2), BorderWidth: 1, CornerRadius: 5, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "fieldBorder")()} },
		Children:  []core.Node{tab("files", tr.SettingsFileAndCodeTemplatesFiles), tab("includes", tr.SettingsFileAndCodeTemplatesIncludes), tab("code", tr.SettingsFileAndCodeTemplatesCode)},
	}
	return settingsPageWithHeader("settings.fileAndCodeTemplates", settingsBreadcrumb(cx, tr.EditorSettings, tr.SettingsFileAndCodeTemplates),
		core.View{TestID: "settings.fileAndCodeTemplates.scheme.row", Style: row.Merge(core.Style{Gap: 12, AlignItems: core.AlignCenter, Wrap: core.Wrap}), Children: []core.Node{
			settingsLabel(cx, settingsLabelWithColon(cx, tr.SettingsFileAndCodeTemplatesScheme)), scheme,
			core.Show{When: func() bool { return d.fileAndCodeTemplates.Get().Scheme == fileandcodetemplates.SchemeProject }, Then: func(cx *core.Scope) core.Node {
				return core.Text{ContentFunc: tr.SettingsFileAndCodeTemplatesProjectOnly, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
			}},
		}},
		tabs,
		core.Dynamic(func(cx *core.Scope) core.Node {
			switch d.fileAndCodeTemplatesTab.Get() {
			case "includes":
				return w.fileAndCodeTemplatesIncludesTab(cx, d)
			case "code":
				return w.fileAndCodeTemplatesCodeTab(cx, d)
			default:
				return w.fileAndCodeTemplatesFilesTab(cx, d)
			}
		}),
	)
}

func (w *workbench) fileAndCodeTemplatesFilesTab(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	preferences := fileAndCodeTemplatesDraftPreferences(d.fileAndCodeTemplates.Get())
	templates := fileandcodetemplates.MergeTemplates(preferences)
	selected := templateByID(templates, d.fileAndCodeTemplatesSelected.Get())
	if selected == nil && len(templates) > 0 {
		selected = &templates[0]
	}
	items := make([]core.Node, 0, len(templates))
	for _, template := range templates {
		template := template
		isSelected := func() bool {
			return d.fileAndCodeTemplatesSelected.Get() == template.ID || d.fileAndCodeTemplatesSelected.Get() == "" && selected != nil && selected.ID == template.ID
		}
		modified := isBuiltinFileAndCodeTemplateID(template.ID) && hasFileAndCodeTemplateOverride(preferences, template.ID)
		check := welcomeCheckbox(cx, "settings.fileAndCodeTemplates.enabled."+template.ID,
			func() string { return tr.SettingsFileAndCodeTemplatesEnable(template.Name) },
			func() bool { current := currentTemplate(d, template.ID); return current != nil && current.Enabled },
			func(enabled bool) {
				if current := currentTemplate(d, template.ID); current != nil {
					current.Enabled = enabled
					d.saveFileAndCodeTemplate(*current)
				}
			})
		check.Children = nil
		check.Style = center.Merge(core.Style{Width: core.Pt(22), Height: core.Pt(22), FlexShrink: core.NoShrink})
		items = append(items, core.View{TestID: "settings.fileAndCodeTemplates.item." + template.ID, Role: core.RoleOption,
			Selected: isSelected, SelectionItem: func() bool { return true },
			OnPress: func(core.PressEvent) { d.fileAndCodeTemplatesSelected.Set(template.ID) },
			Style:   row.Merge(core.Style{MinHeight: core.Pt(25), Padding: core.Symmetric(1, 6), Gap: 6, CornerRadius: 3}),
			StyleFunc: func() core.Style {
				p := cx.Palette()
				if isSelected() {
					return core.Style{Background: p.Colors["treeHover"], Color: p.Colors["strong"]}
				}
				if modified {
					return core.Style{Color: p.Colors["accent"]}
				}
				return core.Style{Hover: &core.Style{Background: p.Colors["treeHover"]}}
			},
			Children: []core.Node{check, icons.View(fileAndCodeTemplatesIcon(template), 14, ui.Inherited),
				core.Text{Content: template.Name, MaxLines: 1, Style: core.Style{MinWidth: core.Pt(0), FlexGrow: 1, FlexShrink: core.Shrink(1)}}},
		})
	}
	add := iconButton(cx, "settings.fileAndCodeTemplates.add", tr.SettingsFileAndCodeTemplatesAdd, icons.Plus, 22, func() {
		id := "user." + strconv.FormatInt(time.Now().UnixNano(), 36)
		template := fileandcodetemplates.Template{ID: id, Name: tr.SettingsFileAndCodeTemplatesNewTemplate(), Icon: "file", Extension: "txt", NameStyle: fileandcodetemplates.NameAsTyped,
			Enabled: true, Kinds: []fileandcodetemplates.Kind{{ID: "default", Label: tr.SettingsFileAndCodeTemplatesDefaultKind(), Body: "$END$\n"}}}
		d.saveFileAndCodeTemplate(template)
		d.fileAndCodeTemplatesSelected.Set(id)
		d.fileAndCodeTemplatesKindSelected.Set("default")
	})
	remove := iconButton(cx, "settings.fileAndCodeTemplates.remove", tr.SettingsFileAndCodeTemplatesRemove, icons.Minus, 22, func() {
		if selected == nil {
			return
		}
		index := slices.IndexFunc(templates, func(template fileandcodetemplates.Template) bool { return template.ID == selected.ID })
		next := ""
		if len(templates) > 1 {
			next = templates[max(0, min(index, len(templates)-2))].ID
			if next == selected.ID {
				next = templates[len(templates)-1].ID
			}
		}
		d.removeFileAndCodeTemplate(selected.ID)
		d.fileAndCodeTemplatesSelected.Set(next)
	})
	remove.Disabled = func() bool { return selected == nil }
	toolbar := core.View{TestID: "settings.fileAndCodeTemplates.toolbar", Style: row.Merge(core.Style{Height: core.Pt(30), Gap: 3, Padding: core.Symmetric(2, 4), Borders: core.Edges{Bottom: 1}}),
		StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} }, Children: []core.Node{add, remove}}
	list := core.View{Role: core.RoleListbox, LabelFunc: tr.SettingsFileAndCodeTemplatesFiles, MultiSelectable: false,
		Style:    core.Style{Direction: core.Column, FlexGrow: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)},
		Children: items}
	var editor core.Node
	if selected != nil {
		editor = w.fileAndCodeTemplatesEditor(cx, d, *selected, preferences)
	} else {
		editor = core.View{Style: center.Merge(core.Style{FlexGrow: 1, Padding: core.All(20)}), Children: []core.Node{
			core.Text{ContentFunc: tr.SettingsFileAndCodeTemplatesSelect, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		}}
	}
	return fileAndCodeTemplatesSplit(cx, tr.SettingsFileAndCodeTemplatesResizePanes, toolbar, list, editor)
}

func (w *workbench) fileAndCodeTemplatesEditor(cx *core.Scope, d *settingsDialog, template fileandcodetemplates.Template, preferences fileandcodetemplates.Preferences) core.Node {
	tr := locales.For(cx)
	kinds := template.Kinds
	if len(kinds) == 0 {
		kinds = []fileandcodetemplates.Kind{{ID: "default", Label: tr.SettingsFileAndCodeTemplatesDefaultKind(), Body: ""}}
	}
	kind := kindByID(kinds, d.fileAndCodeTemplatesKindSelected.Get())
	if kind == nil {
		kind = &kinds[0]
	}
	update := func(change func(*fileandcodetemplates.Template)) {
		current := currentTemplate(d, template.ID)
		if current == nil {
			return
		}
		change(current)
		d.saveFileAndCodeTemplate(*current)
	}
	updateKind := func(change func(*fileandcodetemplates.Kind)) {
		update(func(current *fileandcodetemplates.Template) {
			for index := range current.Kinds {
				if current.Kinds[index].ID == kind.ID {
					change(&current.Kinds[index])
					return
				}
			}
		})
	}
	name := ui.Input{TestID: "settings.fileAndCodeTemplates.name", LabelFunc: tr.SettingsFileAndCodeTemplatesName, Value: func() string {
		current := currentTemplate(d, template.ID)
		if current == nil {
			return ""
		}
		return current.Name
	}, OnChange: func(value string) { update(func(current *fileandcodetemplates.Template) { current.Name = value }) },
		Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0)}}
	extension := ui.Input{TestID: "settings.fileAndCodeTemplates.extension", LabelFunc: tr.SettingsFileAndCodeTemplatesExtension, PlaceholderFunc: tr.SettingsFileAndCodeTemplatesNone,
		Value: func() string {
			current := currentTemplate(d, template.ID)
			if current == nil {
				return ""
			}
			return current.Extension
		}, OnChange: func(value string) {
			update(func(current *fileandcodetemplates.Template) {
				current.Extension = strings.TrimPrefix(strings.TrimSpace(value), ".")
			})
		},
		Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0)}}
	nameStyle := w.welcomeSelect(cx, welcomePicker{
		id: "settings.fileAndCodeTemplates.nameStyle", label: tr.SettingsFileAndCodeTemplatesNameStyle,
		options: []func() string{tr.SettingsFileAndCodeTemplatesAsTyped, tr.SettingsFileAndCodeTemplatesSnake, tr.SettingsFileAndCodeTemplatesPascal, tr.SettingsFileAndCodeTemplatesKebab}, minWidth: 155,
		selected: func() int {
			current := currentTemplate(d, template.ID)
			if current == nil {
				return 0
			}
			switch current.NameStyle {
			case fileandcodetemplates.NameSnake:
				return 1
			case fileandcodetemplates.NamePascal:
				return 2
			case fileandcodetemplates.NameKebab:
				return 3
			default:
				return 0
			}
		},
		choose: func(index int) {
			styles := []fileandcodetemplates.NameStyle{fileandcodetemplates.NameAsTyped, fileandcodetemplates.NameSnake, fileandcodetemplates.NamePascal, fileandcodetemplates.NameKebab}
			update(func(current *fileandcodetemplates.Template) { current.NameStyle = styles[index] })
		},
	})
	kindTabs := make([]core.Node, 0, len(kinds))
	for _, item := range kinds {
		item := item
		active := func() bool { return kind.ID == item.ID }
		kindTabs = append(kindTabs, core.View{TestID: "settings.fileAndCodeTemplates.kind." + item.ID, Role: core.RoleTab, Selected: active,
			OnPress: func(core.PressEvent) { d.fileAndCodeTemplatesKindSelected.Set(item.ID) },
			Style:   row.Merge(core.Style{Height: core.Pt(24), Padding: core.Symmetric(0, 7), CornerRadius: 3, MaxWidth: core.Pct(100)}),
			StyleFunc: func() core.Style {
				p := cx.Palette()
				if active() {
					return core.Style{Background: p.Colors["treeHover"], Color: p.Colors["strong"]}
				}
				return core.Style{Color: p.Colors["textMuted"], Hover: &core.Style{Background: p.Colors["treeHover"]}}
			},
			Children: []core.Node{core.Text{Content: item.Label, MaxLines: 1, Style: core.Style{FontSize: labelSize}}},
		})
	}
	addKind := iconButton(cx, "settings.fileAndCodeTemplates.addKind", tr.SettingsFileAndCodeTemplatesAddKind, icons.Plus, 20, func() {
		id := "kind." + strconv.FormatInt(time.Now().UnixNano(), 36)
		update(func(current *fileandcodetemplates.Template) {
			current.Kinds = append(current.Kinds, fileandcodetemplates.Kind{ID: id, Label: tr.SettingsFileAndCodeTemplatesNewKind(), Body: "$END$\n"})
		})
		d.fileAndCodeTemplatesKindSelected.Set(id)
	})
	removeKind := iconButton(cx, "settings.fileAndCodeTemplates.removeKind", tr.SettingsFileAndCodeTemplatesRemoveKind, icons.Minus, 20, func() {
		if len(kinds) < 2 {
			return
		}
		update(func(current *fileandcodetemplates.Template) {
			current.Kinds = slices.DeleteFunc(current.Kinds, func(candidate fileandcodetemplates.Kind) bool { return candidate.ID == kind.ID })
		})
		d.fileAndCodeTemplatesKindSelected.Set(kinds[0].ID)
	})
	removeKind.Disabled = func() bool { return len(kinds) < 2 }
	kindRow := core.View{Role: core.RoleTabList, LabelFunc: tr.SettingsFileAndCodeTemplatesKinds,
		Style: row.Merge(core.Style{Gap: 3, Wrap: core.Wrap, FlexGrow: 1, MinWidth: core.Pt(0)}), Children: kindTabs}
	kindLabel := ui.Input{TestID: "settings.fileAndCodeTemplates.kindLabel", LabelFunc: tr.SettingsFileAndCodeTemplatesKindLabel, Value: func() string {
		current := currentKind(d, template.ID, kind.ID)
		if current == nil {
			return ""
		}
		return current.Label
	}, OnChange: func(value string) { updateKind(func(current *fileandcodetemplates.Kind) { current.Label = value }) },
		Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0)}}
	body := ui.Input{TestID: "settings.fileAndCodeTemplates.body", LabelFunc: tr.SettingsFileAndCodeTemplatesBody, Multiline: true, Value: func() string {
		current := currentKind(d, template.ID, kind.ID)
		if current == nil {
			return ""
		}
		return current.Body
	}, OnChange: func(value string) { updateKind(func(current *fileandcodetemplates.Kind) { current.Body = value }) },
		Style: core.Style{Height: core.Pt(205), Width: core.Pct(100), MinWidth: core.Pt(0), FontFamily: codeFont, FontSize: 12,
			TextAlignVertical: core.TextAlignVerticalTop}}
	reformat := settingsCheckbox(cx, "settings.fileAndCodeTemplates.reformat", tr.SettingsFileAndCodeTemplatesReformat,
		func() bool {
			current := currentTemplate(d, template.ID)
			return current != nil && fileandcodetemplates.Reformats(*current)
		},
		func(enabled bool) {
			update(func(current *fileandcodetemplates.Template) { current.Reformat = &enabled })
		})
	fields := []core.Node{
		core.View{Style: row.Merge(core.Style{Gap: 12, AlignItems: core.AlignCenter}), Children: []core.Node{
			core.View{Style: core.Style{Width: core.Pt(92), FlexShrink: core.NoShrink}, Children: []core.Node{settingsLabel(cx, tr.SettingsFileAndCodeTemplatesName)}}, name,
		}},
		core.View{Style: row.Merge(core.Style{Gap: 12, AlignItems: core.AlignCenter}), Children: []core.Node{
			core.View{Style: core.Style{Width: core.Pt(92), FlexShrink: core.NoShrink}, Children: []core.Node{settingsLabel(cx, tr.SettingsFileAndCodeTemplatesExtension)}}, extension,
		}},
		core.View{Style: row.Merge(core.Style{Gap: 12, AlignItems: core.AlignCenter, Wrap: core.Wrap}), Children: []core.Node{
			core.View{Style: core.Style{Width: core.Pt(92), FlexShrink: core.NoShrink}, Children: []core.Node{settingsLabel(cx, tr.SettingsFileAndCodeTemplatesNameStyle)}}, nameStyle,
		}},
		core.View{Style: row.Merge(core.Style{Gap: 5, AlignItems: core.AlignStart}), Children: []core.Node{
			core.View{Style: core.Style{Width: core.Pt(92), FlexShrink: core.NoShrink, MinHeight: core.Pt(24)}, Children: []core.Node{settingsLabel(cx, tr.SettingsFileAndCodeTemplatesKinds)}},
			kindRow, addKind, removeKind,
		}},
		core.View{Style: row.Merge(core.Style{Gap: 12, AlignItems: core.AlignCenter}), Children: []core.Node{
			core.View{Style: core.Style{Width: core.Pt(92), FlexShrink: core.NoShrink}, Children: []core.Node{settingsLabel(cx, tr.SettingsFileAndCodeTemplatesKindLabel)}}, kindLabel,
		}},
		body,
		reformat,
		fileAndCodeTemplatesNotes(cx, tr),
	}
	if hasFileAndCodeTemplateOverride(preferences, template.ID) && isBuiltinFileAndCodeTemplateID(template.ID) {
		fields = append(fields, core.View{Style: row.Merge(core.Style{JustifyContent: core.JustifyEnd}), Children: []core.Node{
			ui.Button{TestID: "settings.fileAndCodeTemplates.restore", TextFunc: tr.SettingsFileAndCodeTemplatesRestoreDefault, Variant: ui.ButtonOutline,
				Size: ui.SizeSmall, OnPress: func() { d.resetFileAndCodeTemplate(template.ID) }},
		}})
	}
	return core.Scroll{TestID: "settings.fileAndCodeTemplates.editor", Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0), MinWidth: core.Pt(0)},
		Children: []core.Node{core.View{Style: core.Style{Direction: core.Column, Gap: 8, Padding: core.All(10), MinWidth: core.Pt(0)}, Children: fields}}}
}

func (w *workbench) fileAndCodeTemplatesIncludesTab(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	preferences := fileAndCodeTemplatesDraftPreferences(d.fileAndCodeTemplates.Get())
	includes := fileandcodetemplates.MergeIncludes(preferences)
	selected := fragmentByName(includes, d.fileAndCodeTemplatesIncludeSelected.Get())
	if selected == nil && len(includes) > 0 {
		selected = &includes[0]
	}
	items := make([]core.Node, 0, len(includes))
	for _, include := range includes {
		include := include
		active := func() bool {
			return d.fileAndCodeTemplatesIncludeSelected.Get() == include.Name || d.fileAndCodeTemplatesIncludeSelected.Get() == "" && selected != nil && selected.Name == include.Name
		}
		modified := isBuiltinIncludeName(include.Name) && hasIncludeOverride(preferences, include.Name)
		items = append(items, fragmentListItem(cx, "settings.fileAndCodeTemplates.include."+safeTemplateID(include.Name), include.Name,
			active, modified, func() {
				d.fileAndCodeTemplatesIncludeSelected.Set(include.Name)
				d.fileAndCodeTemplatesIncludeName.Set(include.Name)
			}))
	}
	add := iconButton(cx, "settings.fileAndCodeTemplates.addInclude", tr.SettingsFileAndCodeTemplatesAddInclude, icons.Plus, 22, func() {
		name := tr.SettingsFileAndCodeTemplatesNewInclude()
		for number := 2; containsInclude(includes, name); number++ {
			name = tr.SettingsFileAndCodeTemplatesNewInclude() + " " + strconv.Itoa(number)
		}
		d.saveTemplateInclude(fileandcodetemplates.Fragment{Name: name}, "")
		d.fileAndCodeTemplatesIncludeSelected.Set(name)
		d.fileAndCodeTemplatesIncludeName.Set(name)
	})
	remove := iconButton(cx, "settings.fileAndCodeTemplates.removeInclude", tr.SettingsFileAndCodeTemplatesRemoveInclude, icons.Minus, 22, func() {
		if selected == nil {
			return
		}
		d.removeTemplateInclude(selected.Name)
		d.fileAndCodeTemplatesIncludeSelected.Set("")
		d.fileAndCodeTemplatesIncludeName.Set("")
	})
	remove.Disabled = func() bool { return selected == nil }
	toolbar := core.View{TestID: "settings.fileAndCodeTemplates.includes.toolbar", Style: row.Merge(core.Style{Height: core.Pt(30), Gap: 3, Padding: core.Symmetric(2, 4), Borders: core.Edges{Bottom: 1}}),
		StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} }, Children: []core.Node{add, remove}}
	list := core.View{Role: core.RoleListbox, LabelFunc: tr.SettingsFileAndCodeTemplatesIncludes,
		Style: core.Style{Direction: core.Column, FlexGrow: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: items}
	var editor core.Node
	if selected == nil {
		editor = emptyTemplateEditor(cx, tr.SettingsFileAndCodeTemplatesSelect)
	} else {
		editor = w.fileAndCodeTemplatesIncludeEditor(cx, d, *selected, preferences, includes)
	}
	return fileAndCodeTemplatesSplit(cx, tr.SettingsFileAndCodeTemplatesResizePanes, toolbar, list, editor)
}

func (w *workbench) fileAndCodeTemplatesIncludeEditor(cx *core.Scope, d *settingsDialog, include fileandcodetemplates.Fragment,
	preferences fileandcodetemplates.Preferences, includes []fileandcodetemplates.Fragment) core.Node {
	tr := locales.For(cx)
	builtin := isBuiltinIncludeName(include.Name)
	name := ui.Input{TestID: "settings.fileAndCodeTemplates.includeName", LabelFunc: tr.SettingsFileAndCodeTemplatesName, Value: d.fileAndCodeTemplatesIncludeName.Get,
		Readonly: builtin, OnChange: d.fileAndCodeTemplatesIncludeName.Set, Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0)},
		OnBlur:   func() { w.commitFileAndCodeTemplateIncludeName(d, include, includes) },
		OnSubmit: func(string) { w.commitFileAndCodeTemplateIncludeName(d, include, includes) }}
	body := ui.Input{TestID: "settings.fileAndCodeTemplates.includeBody", LabelFunc: tr.SettingsFileAndCodeTemplatesIncludeBody, Multiline: true,
		Value: func() string {
			current := currentInclude(d, include.Name)
			if current == nil {
				return ""
			}
			return current.Body
		}, OnChange: func(value string) {
			current := currentInclude(d, include.Name)
			if current != nil {
				current.Body = value
				d.saveTemplateInclude(*current, include.Name)
			}
		}, Style: core.Style{Height: core.Pt(230), Width: core.Pct(100), MinWidth: core.Pt(0), FontFamily: codeFont, FontSize: 12,
			TextAlignVertical: core.TextAlignVerticalTop}}
	fields := []core.Node{
		core.View{Style: row.Merge(core.Style{Gap: 12, AlignItems: core.AlignCenter}), Children: []core.Node{
			core.View{Style: core.Style{Width: core.Pt(92), FlexShrink: core.NoShrink}, Children: []core.Node{settingsLabel(cx, tr.SettingsFileAndCodeTemplatesName)}}, name,
		}},
		body,
		core.View{Style: core.Style{Gap: 5, Padding: core.Edges{Top: 8}, Borders: core.Edges{Top: 1}},
			StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} }, Children: []core.Node{
				core.Text{ContentFunc: tr.SettingsFileAndCodeTemplatesIncludeHint, Style: core.Style{FontSize: labelSize, LineHeight: 18}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				core.Text{Content: "#parse(\"" + include.Name + "\")", Style: core.Style{FontFamily: codeFont, FontSize: 12}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			}},
	}
	if builtin && hasIncludeOverride(preferences, include.Name) {
		fields = append(fields, core.View{Style: row.Merge(core.Style{JustifyContent: core.JustifyEnd}), Children: []core.Node{
			ui.Button{TestID: "settings.fileAndCodeTemplates.restoreInclude", TextFunc: tr.SettingsFileAndCodeTemplatesRestoreDefault, Variant: ui.ButtonOutline,
				Size: ui.SizeSmall, OnPress: func() { d.resetTemplateInclude(include.Name); d.fileAndCodeTemplatesIncludeName.Set(include.Name) }},
		}})
	}
	return core.Scroll{TestID: "settings.fileAndCodeTemplates.includes.editor", Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0), MinWidth: core.Pt(0)},
		Children: []core.Node{core.View{Style: core.Style{Direction: core.Column, Gap: 10, Padding: core.All(10), MinWidth: core.Pt(0)}, Children: fields}}}
}

func (w *workbench) commitFileAndCodeTemplateIncludeName(d *settingsDialog, selected fileandcodetemplates.Fragment, includes []fileandcodetemplates.Fragment) {
	name := strings.TrimSpace(d.fileAndCodeTemplatesIncludeName.Get())
	if name == "" || name == selected.Name || containsInclude(includes, name) {
		d.fileAndCodeTemplatesIncludeName.Set(selected.Name)
		return
	}
	d.saveTemplateInclude(fileandcodetemplates.Fragment{Name: name, Body: selected.Body, Description: selected.Description}, selected.Name)
	d.fileAndCodeTemplatesIncludeSelected.Set(name)
	d.fileAndCodeTemplatesIncludeName.Set(name)
}

func (w *workbench) fileAndCodeTemplatesCodeTab(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	preferences := fileAndCodeTemplatesDraftPreferences(d.fileAndCodeTemplates.Get())
	code := fileandcodetemplates.MergeCodeTemplates(preferences)
	selected := fragmentByName(code, d.fileAndCodeTemplatesCodeSelected.Get())
	if selected == nil && len(code) > 0 {
		selected = &code[0]
	}
	items := make([]core.Node, 0, len(code))
	for _, item := range code {
		item := item
		active := func() bool {
			return d.fileAndCodeTemplatesCodeSelected.Get() == item.Name || d.fileAndCodeTemplatesCodeSelected.Get() == "" && selected != nil && selected.Name == item.Name
		}
		items = append(items, fragmentListItem(cx, "settings.fileAndCodeTemplates.code."+safeTemplateID(item.Name), item.Name,
			active, hasCodeOverride(preferences, item.Name), func() { d.fileAndCodeTemplatesCodeSelected.Set(item.Name) }))
	}
	list := core.View{Role: core.RoleListbox, LabelFunc: tr.SettingsFileAndCodeTemplatesCode,
		Style: core.Style{Direction: core.Column, FlexGrow: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: items}
	var editor core.Node
	if selected == nil {
		editor = emptyTemplateEditor(cx, tr.SettingsFileAndCodeTemplatesSelect)
	} else {
		fields := make([]core.Node, 0, 5)
		if selected.Description != "" {
			fields = append(fields, core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
				core.Text{ContentFunc: tr.SettingsFileAndCodeTemplatesUsedBy, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				core.Text{Content: selected.Description, Style: core.Style{FontSize: labelSize}},
			}})
		}
		body := ui.Input{TestID: "settings.fileAndCodeTemplates.codeBody", LabelFunc: tr.SettingsFileAndCodeTemplatesCodeBody, Multiline: true,
			Value: func() string {
				current := currentCodeTemplate(d, selected.Name)
				if current == nil {
					return ""
				}
				return current.Body
			},
			OnChange: func(value string) { d.saveCodeTemplate(selected.Name, value) },
			Style:    core.Style{Height: core.Pt(280), Width: core.Pct(100), MinWidth: core.Pt(0), FontFamily: codeFont, FontSize: 12, TextAlignVertical: core.TextAlignVerticalTop}}
		fields = append(fields, body,
			core.View{Style: core.Style{Gap: 5, Padding: core.Edges{Top: 8}, Borders: core.Edges{Top: 1}},
				StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} }, Children: []core.Node{
					core.Text{ContentFunc: tr.SettingsFileAndCodeTemplatesCodeHint, Style: core.Style{FontSize: labelSize, LineHeight: 18}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					core.Text{Content: "#parse(\"" + selected.Name + "\")", Style: core.Style{FontFamily: codeFont, FontSize: 12}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				}})
		if hasCodeOverride(preferences, selected.Name) {
			fields = append(fields, core.View{Style: row.Merge(core.Style{JustifyContent: core.JustifyEnd}), Children: []core.Node{
				ui.Button{TestID: "settings.fileAndCodeTemplates.restoreCode", TextFunc: tr.SettingsFileAndCodeTemplatesRestoreDefault, Variant: ui.ButtonOutline,
					Size: ui.SizeSmall, OnPress: func() { d.resetCodeTemplate(selected.Name) }},
			}})
		}
		editor = core.Scroll{TestID: "settings.fileAndCodeTemplates.code.editor", Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0), MinWidth: core.Pt(0)},
			Children: []core.Node{core.View{Style: core.Style{Direction: core.Column, Gap: 10, Padding: core.All(10), MinWidth: core.Pt(0)}, Children: fields}}}
	}
	return fileAndCodeTemplatesSplit(cx, tr.SettingsFileAndCodeTemplatesResizePanes, nil, list, editor)
}

func fileAndCodeTemplatesSplit(cx *core.Scope, resizeLabel func() string, toolbar, list, editor core.Node) core.Node {
	left := []core.Node{}
	if toolbar != nil {
		left = append(left, toolbar)
	}
	left = append(left, core.Scroll{TestID: "settings.fileAndCodeTemplates.list.scroll", Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{list}})
	return base.ResizablePanelGroup{TestID: "settings.fileAndCodeTemplates.split", Axis: base.Horizontal, HandleLabel: resizeLabel(),
		Style:           core.Style{Width: core.Pct(100), Height: core.Pt(430), MinHeight: core.Pt(320), BorderWidth: 1, CornerRadius: 5},
		StyleFunc:       func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
		HandleStyleFunc: func() core.Style { return core.Style{Color: role(cx, "line")(), Background: role(cx, "line")()} },
		Panels: []base.ResizablePanel{
			{TestID: "settings.fileAndCodeTemplates.split.list", Size: func() core.Points { return 225 }, MinSize: 165, MaxSize: 360,
				Style:     core.Style{Direction: core.Column, MinWidth: core.Pt(0), MinHeight: core.Pt(0), Borders: core.Edges{Right: 1}},
				StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} }, Children: left},
			{TestID: "settings.fileAndCodeTemplates.split.editor", Style: core.Style{Direction: core.Column, FlexGrow: 1, FlexBasis: core.Pt(0), MinWidth: core.Pt(0), MinHeight: core.Pt(0)},
				Children: []core.Node{editor}},
		}}
}

func fragmentListItem(cx *core.Scope, id, name string, active func() bool, modified bool, selectItem func()) core.Node {
	return core.View{TestID: id, Role: core.RoleOption, Selected: active, SelectionItem: func() bool { return true }, OnPress: func(core.PressEvent) { selectItem() },
		Style: row.Merge(core.Style{MinHeight: core.Pt(25), Padding: core.Symmetric(1, 8), Gap: 7, CornerRadius: 3}),
		StyleFunc: func() core.Style {
			p := cx.Palette()
			if active() {
				return core.Style{Background: p.Colors["treeHover"], Color: p.Colors["strong"]}
			}
			if modified {
				return core.Style{Color: p.Colors["accent"]}
			}
			return core.Style{Hover: &core.Style{Background: p.Colors["treeHover"]}}
		},
		Children: []core.Node{icons.View(icons.File("file"), 14, ui.Inherited), core.Text{Content: name, MaxLines: 1,
			Style: core.Style{MinWidth: core.Pt(0), FlexGrow: 1, FlexShrink: core.Shrink(1)}}},
	}
}

func emptyTemplateEditor(cx *core.Scope, label func() string) core.Node {
	return core.View{Style: center.Merge(core.Style{FlexGrow: 1, Padding: core.All(20)}), Children: []core.Node{
		core.Text{ContentFunc: label, StyleFunc: ui.Colored(role(cx, "textMuted"))},
	}}
}

func fileAndCodeTemplatesNotes(cx *core.Scope, tr locales.Messages) core.Node {
	code := func(value string) core.Node {
		return core.Text{Content: value, Style: core.Style{FontFamily: codeFont, FontSize: 11}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
	}
	return core.View{TestID: "settings.fileAndCodeTemplates.notes", Style: core.Style{Gap: 4, Padding: core.Edges{Top: 8}, Borders: core.Edges{Top: 1}},
		StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} }, Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Gap: 5, Wrap: core.Wrap}), Children: []core.Node{core.Text{ContentFunc: tr.SettingsFileAndCodeTemplatesVariables},
				code("$NAME$"), code("$PACKAGE$"), code("$FILE_NAME$"), code("$PROJECT_NAME$"), code("$USER$"), code("$DATE$"), code("$TIME$"), code("$YEAR$")}},
			core.View{Style: row.Merge(core.Style{Gap: 5, Wrap: core.Wrap}), Children: []core.Node{code("$END$"), core.Text{ContentFunc: tr.SettingsFileAndCodeTemplatesCaretHint},
				code("#parse(\"File Header\")"), core.Text{ContentFunc: tr.SettingsFileAndCodeTemplatesParseHint}}},
			core.Text{ContentFunc: tr.SettingsFileAndCodeTemplatesPackageHint, Style: core.Style{FontSize: labelSize, LineHeight: 18},
				StyleFunc: ui.Colored(role(cx, "textMuted"))},
		}}
}

func templateByID(templates []fileandcodetemplates.Template, id string) *fileandcodetemplates.Template {
	for index := range templates {
		if templates[index].ID == id {
			return &templates[index]
		}
	}
	return nil
}

func currentTemplate(d *settingsDialog, id string) *fileandcodetemplates.Template {
	preferences := fileAndCodeTemplatesDraftPreferences(d.fileAndCodeTemplates.Get())
	return templateByID(fileandcodetemplates.MergeTemplates(preferences), id)
}

func kindByID(kinds []fileandcodetemplates.Kind, id string) *fileandcodetemplates.Kind {
	for index := range kinds {
		if kinds[index].ID == id {
			return &kinds[index]
		}
	}
	return nil
}

func currentKind(d *settingsDialog, templateID, kindID string) *fileandcodetemplates.Kind {
	template := currentTemplate(d, templateID)
	if template == nil {
		return nil
	}
	return kindByID(template.Kinds, kindID)
}

func fragmentByName(fragments []fileandcodetemplates.Fragment, name string) *fileandcodetemplates.Fragment {
	for index := range fragments {
		if fragments[index].Name == name {
			return &fragments[index]
		}
	}
	return nil
}

func currentInclude(d *settingsDialog, name string) *fileandcodetemplates.Fragment {
	preferences := fileAndCodeTemplatesDraftPreferences(d.fileAndCodeTemplates.Get())
	return fragmentByName(fileandcodetemplates.MergeIncludes(preferences), name)
}

func currentCodeTemplate(d *settingsDialog, name string) *fileandcodetemplates.Fragment {
	preferences := fileAndCodeTemplatesDraftPreferences(d.fileAndCodeTemplates.Get())
	return fragmentByName(fileandcodetemplates.MergeCodeTemplates(preferences), name)
}

func fileAndCodeTemplatesIcon(template fileandcodetemplates.Template) icons.Name {
	name := template.FileName
	if name == "" {
		name = template.Name
	}
	if template.Extension != "" && !strings.Contains(name, ".") {
		name += "." + strings.TrimPrefix(template.Extension, ".")
	}
	return icons.File(name)
}

func safeTemplateID(name string) string {
	return strings.NewReplacer(" ", "-", ".", "-", "/", "-", "\\", "-").Replace(name)
}

func containsInclude(includes []fileandcodetemplates.Fragment, name string) bool {
	return slices.ContainsFunc(includes, func(include fileandcodetemplates.Fragment) bool { return include.Name == name })
}

func hasFileAndCodeTemplateOverride(preferences fileandcodetemplates.Preferences, id string) bool {
	_, ok := preferences.Templates[id]
	return ok
}

func hasIncludeOverride(preferences fileandcodetemplates.Preferences, name string) bool {
	_, ok := preferences.Includes[name]
	return ok
}

func hasCodeOverride(preferences fileandcodetemplates.Preferences, name string) bool {
	_, ok := preferences.Code[name]
	return ok
}

func isBuiltinFileAndCodeTemplateID(id string) bool {
	for _, template := range fileandcodetemplates.BuiltinTemplates() {
		if template.ID == id {
			return true
		}
	}
	return false
}

func isBuiltinIncludeName(name string) bool {
	for _, include := range fileandcodetemplates.BuiltinIncludes() {
		if include.Name == name {
			return true
		}
	}
	return false
}

func removeTemplateID(items []string, id string) []string {
	result := items[:0]
	for _, item := range items {
		if item != id {
			result = append(result, item)
		}
	}
	return result
}

func appendUnique(items []string, item string) []string {
	for _, existing := range items {
		if existing == item {
			return items
		}
	}
	return append(items, item)
}

func reflectFileAndCodeTemplateDraftEqual(a, b fileandcodetemplates.Draft) bool {
	return reflect.DeepEqual(a, b)
}
