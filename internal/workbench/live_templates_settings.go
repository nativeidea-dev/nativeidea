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

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/livetemplates"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) applyLiveTemplatesSettings(d *settingsDialog) error {
	draft := d.liveTemplates.Get()
	if reflect.DeepEqual(draft, d.savedLiveTemplates) {
		return nil
	}
	settings := livetemplates.CloneSettings(draft.Settings)
	if settings.Custom.Templates == nil {
		settings.Custom.Templates = map[string]livetemplates.Template{}
	}
	if err := w.liveTemplatesSettings.Set(settings); err != nil {
		return err
	}
	d.savedLiveTemplates = livetemplates.Draft{Settings: livetemplates.CloneSettings(settings)}
	d.liveTemplates.Set(livetemplates.Draft{Settings: livetemplates.CloneSettings(settings)})
	return nil
}

func (d *settingsDialog) liveTemplateSettings() livetemplates.PersistentSettings {
	settings := d.liveTemplates.Get().Settings
	if settings.Custom.Templates == nil {
		settings.Custom.Templates = map[string]livetemplates.Template{}
	}
	return settings
}

func (d *settingsDialog) updateLiveTemplateSettings(change func(*livetemplates.PersistentSettings)) {
	d.liveTemplates.Update(func(draft livetemplates.Draft) livetemplates.Draft {
		settings := livetemplates.CloneSettings(draft.Settings)
		change(&settings)
		draft.Settings = settings
		return draft
	})
}

func (d *settingsDialog) saveLiveTemplate(template livetemplates.Template) {
	d.updateLiveTemplateSettings(func(settings *livetemplates.PersistentSettings) {
		settings.Custom = livetemplates.SaveTemplate(settings.Custom, template)
	})
}

func (d *settingsDialog) removeLiveTemplate(id string) {
	d.updateLiveTemplateSettings(func(settings *livetemplates.PersistentSettings) {
		settings.Custom = livetemplates.RemoveTemplate(settings.Custom, id)
	})
}

func (d *settingsDialog) resetLiveTemplate(id string) {
	d.updateLiveTemplateSettings(func(settings *livetemplates.PersistentSettings) {
		settings.Custom = livetemplates.ResetTemplate(settings.Custom, id)
	})
}

func (d *settingsDialog) currentLiveTemplate(id string) *livetemplates.Template {
	for _, template := range livetemplates.MergeTemplates(d.liveTemplateSettings().Custom) {
		if template.ID == id {
			clone := template
			clone.Contexts = slices.Clone(template.Contexts)
			clone.Variables = slices.Clone(template.Variables)
			return &clone
		}
	}
	return nil
}

func (w *workbench) liveTemplatesSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	return settingsPage(cx, liveTemplatesSettingsPage, []func() string{tr.EditorSettings, tr.SettingsLiveTemplates},
		settingsCheckbox(cx, "settings.liveTemplates.expandWithTab", tr.SettingsLiveTemplatesExpandTab,
			func() bool { return d.liveTemplates.Get().Settings.Options.ExpandWithTab }, func(value bool) {
				d.liveTemplates.Update(func(draft livetemplates.Draft) livetemplates.Draft {
					draft.Settings.Options.ExpandWithTab = value
					return draft
				})
			}),
		settingsCheckbox(cx, "settings.liveTemplates.completion", tr.SettingsLiveTemplatesCompletion,
			func() bool { return d.liveTemplates.Get().Settings.Options.ShowInCompletion }, func(value bool) {
				d.liveTemplates.Update(func(draft livetemplates.Draft) livetemplates.Draft {
					draft.Settings.Options.ShowInCompletion = value
					return draft
				})
			}),
		w.liveTemplatesEditor(cx, d),
	)
}

func (w *workbench) liveTemplatesEditor(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	add := iconButton(cx, "settings.liveTemplates.add", tr.SettingsLiveTemplatesAdd, icons.Plus, 22, func() {
		selected := d.currentLiveTemplate(d.liveTemplatesSelected.Get())
		id := "user." + strconv.FormatInt(time.Now().UnixNano(), 36)
		template := livetemplates.Template{ID: id, Group: "User", Abbrev: "abbr", Description: "", Body: "$END$", Contexts: []string{"any"}, Enabled: true, Scope: "code"}
		if selected != nil {
			template.Contexts = slices.Clone(selected.Contexts)
		}
		d.saveLiveTemplate(template)
		d.liveTemplatesSelected.Set(id)
	})
	remove := iconButton(cx, "settings.liveTemplates.remove", tr.SettingsLiveTemplatesRemove, icons.Minus, 22, func() {
		selected := d.currentLiveTemplate(d.liveTemplatesSelected.Get())
		if selected == nil {
			return
		}
		id := selected.ID
		d.removeLiveTemplate(id)
		filter := strings.ToLower(strings.TrimSpace(d.liveTemplatesFilter.Get()))
		for _, candidate := range livetemplates.MergeTemplates(d.liveTemplateSettings().Custom) {
			if filter != "" && !strings.Contains(strings.ToLower(candidate.Abbrev+" "+candidate.Description+" "+candidate.Group), filter) {
				continue
			}
			if candidate.ID != id {
				d.liveTemplatesSelected.Set(candidate.ID)
				return
			}
		}
		d.liveTemplatesSelected.Set("")
	})
	remove.Disabled = func() bool { return d.currentLiveTemplate(d.liveTemplatesSelected.Get()) == nil }
	filterInput := ui.Input{TestID: "settings.liveTemplates.filter", PlaceholderFunc: tr.SettingsLiveTemplatesFilter,
		Value: d.liveTemplatesFilter.Get, OnChange: d.liveTemplatesFilter.Set, Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0)}}
	toolbar := core.View{TestID: "settings.liveTemplates.toolbar", Style: row.Merge(core.Style{Height: core.Pt(30), Gap: 3, Padding: core.Symmetric(2, 4), Borders: core.Edges{Bottom: 1}}),
		StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} }, Children: []core.Node{add, remove, filterInput}}
	list := core.Dynamic(func(cx *core.Scope) core.Node {
		settings := d.liveTemplateSettings()
		templates := livetemplates.MergeTemplates(settings.Custom)
		filter := strings.ToLower(strings.TrimSpace(d.liveTemplatesFilter.Get()))
		filtered := slices.DeleteFunc(slices.Clone(templates), func(template livetemplates.Template) bool {
			return filter != "" && !strings.Contains(strings.ToLower(template.Abbrev+" "+template.Description+" "+template.Group), filter)
		})
		if d.currentLiveTemplate(d.liveTemplatesSelected.Get()) == nil && len(filtered) > 0 {
			d.liveTemplatesSelected.Set(filtered[0].ID)
		}
		items := make([]core.Node, 0, len(filtered)+4)
		group := ""
		for _, template := range filtered {
			if template.Group != group {
				group = template.Group
				items = append(items, core.Text{Content: group, Style: core.Style{FontWeight: ui.Semibold, Padding: core.Edges{Top: 8, Left: 8, Bottom: 3}}, StyleFunc: ui.Colored(role(cx, "textMuted"))})
			}
			item := template
			items = append(items, core.View{TestID: "settings.liveTemplates.item." + item.ID, Role: core.RoleOption, Selected: func() bool { return d.liveTemplatesSelected.Get() == item.ID },
				SelectionItem: func() bool { return true }, OnPress: func(core.PressEvent) { d.liveTemplatesSelected.Set(item.ID) },
				Style: row.Merge(core.Style{MinHeight: core.Pt(25), Padding: core.Symmetric(1, 8), Gap: 7, CornerRadius: 3}),
				StyleFunc: func() core.Style {
					p := cx.Palette()
					if d.liveTemplatesSelected.Get() == item.ID {
						return core.Style{Background: p.Colors["treeHover"], Color: p.Colors["strong"]}
					}
					if item.Enabled == false {
						return core.Style{Color: p.Colors["textMuted"], Hover: &core.Style{Background: p.Colors["treeHover"]}}
					}
					return core.Style{Hover: &core.Style{Background: p.Colors["treeHover"]}}
				}, Children: []core.Node{
					func() core.Node {
						cb := welcomeCheckbox(cx, "settings.liveTemplates.enabled."+item.ID, func() string { return "" },
							func() bool { current := d.currentLiveTemplate(item.ID); return current != nil && current.Enabled },
							func(value bool) {
								current := d.currentLiveTemplate(item.ID)
								if current != nil {
									current.Enabled = value
									d.saveLiveTemplate(*current)
								}
							})
						cb.LabelFunc = func() string { return tr.SettingsLiveTemplatesEnable(item.Abbrev) }
						cb.Disabled = func() bool {
							return !strings.HasPrefix(item.ID, "user.") && !livetemplates.IsModifiedBuiltin(settings.Custom, item.ID)
						}
						return cb
					}(),
					core.Text{Content: item.Abbrev, Style: core.Style{FontFamily: codeFont, MinWidth: core.Pt(55)}},
					core.Text{Content: item.Description, MaxLines: 1, Style: core.Style{MinWidth: core.Pt(0), FlexGrow: 1, FlexShrink: core.Shrink(1)}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				}})
		}
		return core.View{Role: core.RoleListbox, LabelFunc: tr.SettingsLiveTemplates, Style: core.Style{Direction: core.Column, FlexGrow: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: items}
	})
	editor := core.Dynamic(func(cx *core.Scope) core.Node {
		id := d.liveTemplatesSelected.Get()
		var selected *livetemplates.Template
		cx.Untrack(func() { selected = d.currentLiveTemplate(id) })
		if selected == nil {
			return core.View{Style: center.Merge(core.Style{FlexGrow: 1, Padding: core.All(20)}), Children: []core.Node{core.Text{ContentFunc: tr.SettingsLiveTemplatesSelect, StyleFunc: ui.Colored(role(cx, "textMuted"))}}}
		}
		return w.liveTemplateDetails(cx, d, *selected)
	})
	listScroll := core.Scroll{TestID: "settings.liveTemplates.list.scroll", Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{list}}
	return base.ResizablePanelGroup{TestID: "settings.liveTemplates.split", Axis: base.Horizontal, HandleLabel: tr.SettingsLiveTemplatesResize(), Style: core.Style{Width: core.Pct(100), Height: core.Pt(460), MinHeight: core.Pt(320), BorderWidth: 1, CornerRadius: 5}, StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
		Panels: []base.ResizablePanel{{TestID: "settings.liveTemplates.split.list", Size: func() core.Points { return 245 }, MinSize: 165, MaxSize: 370,
			Style:     core.Style{Direction: core.Column, MinWidth: core.Pt(0), MinHeight: core.Pt(0), Borders: core.Edges{Right: 1}},
			StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} }, Children: []core.Node{toolbar, listScroll}},
			{TestID: "settings.liveTemplates.split.editor", Style: core.Style{Direction: core.Column, FlexGrow: 1, FlexBasis: core.Pt(0), MinWidth: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{editor}}}}
}

func (w *workbench) liveTemplateDetails(cx *core.Scope, d *settingsDialog, template livetemplates.Template) core.Node {
	tr := locales.For(cx)
	bodyRevision := core.NewSignal(cx, uint64(0))
	modifiedRevision := core.NewSignal(cx, uint64(0))
	update := func(change func(*livetemplates.Template)) {
		current := d.currentLiveTemplate(template.ID)
		if current == nil {
			return
		}
		change(current)
		d.saveLiveTemplate(*current)
		modifiedRevision.Update(func(revision uint64) uint64 { return revision + 1 })
	}
	field := func(id string, label func() string, value func() string, change func(string)) core.Node {
		return ui.Input{TestID: id, LabelFunc: label, PlaceholderFunc: label, Value: value, OnChange: change, Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(80)}}
	}
	name := field("settings.liveTemplates.abbreviation", tr.SettingsLiveTemplatesAbbreviation, func() string {
		current := d.currentLiveTemplate(template.ID)
		if current == nil {
			return ""
		}
		return current.Abbrev
	}, func(value string) {
		update(func(current *livetemplates.Template) { current.Abbrev = strings.TrimSpace(value) })
	})
	description := field("settings.liveTemplates.description", tr.SettingsLiveTemplatesDescription, func() string {
		current := d.currentLiveTemplate(template.ID)
		if current == nil {
			return ""
		}
		return current.Description
	}, func(value string) { update(func(current *livetemplates.Template) { current.Description = value }) })
	group := field("settings.liveTemplates.group", tr.SettingsLiveTemplatesGroup, func() string {
		current := d.currentLiveTemplate(template.ID)
		if current == nil {
			return ""
		}
		return current.Group
	}, func(value string) { update(func(current *livetemplates.Template) { current.Group = value }) })
	body := ui.Input{TestID: "settings.liveTemplates.body", LabelFunc: tr.SettingsLiveTemplatesBody, Multiline: true, Value: func() string {
		current := d.currentLiveTemplate(template.ID)
		if current == nil {
			return ""
		}
		return current.Body
	}, OnChange: func(value string) {
		update(func(current *livetemplates.Template) { current.Body = value })
		bodyRevision.Update(func(revision uint64) uint64 { return revision + 1 })
	}, Style: core.Style{Height: core.Pt(165), Width: core.Pct(100), MinWidth: core.Pt(0), FontFamily: codeFont, FontSize: 12, TextAlignVertical: core.TextAlignVerticalTop}}
	contexts := field("settings.liveTemplates.contexts", tr.SettingsLiveTemplatesContexts, func() string {
		current := d.currentLiveTemplate(template.ID)
		if current == nil {
			return ""
		}
		return strings.Join(current.Contexts, ", ")
	}, func(value string) {
		update(func(current *livetemplates.Template) {
			current.Contexts = strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' })
		})
	})
	scope := settingsCheckbox(cx, "settings.liveTemplates.scope", tr.SettingsLiveTemplatesScope, func() bool {
		current := d.currentLiveTemplate(template.ID)
		return current != nil && current.Scope == "any"
	}, func(value bool) {
		update(func(current *livetemplates.Template) {
			if value {
				current.Scope = "any"
			} else {
				current.Scope = "code"
			}
		})
	})
	variableEditor := core.Dynamic(func(cx *core.Scope) core.Node {
		bodyRevision.Get()
		var current *livetemplates.Template
		cx.Untrack(func() { current = d.currentLiveTemplate(template.ID) })
		if current == nil {
			return nil
		}
		variables := livetemplates.BodyVariables(current.Body)
		rows := make([]core.Node, 0, len(variables))
		for _, name := range variables {
			name := name
			variable := func() livetemplates.Variable {
				current := d.currentLiveTemplate(template.ID)
				if current != nil {
					for _, candidate := range current.Variables {
						if candidate.Name == name {
							return candidate
						}
					}
				}
				return livetemplates.Variable{Name: name}
			}
			setVariable := func(change func(*livetemplates.Variable)) {
				update(func(current *livetemplates.Template) {
					for i := range current.Variables {
						if current.Variables[i].Name == name {
							change(&current.Variables[i])
							return
						}
					}
					next := livetemplates.Variable{Name: name}
					change(&next)
					current.Variables = append(current.Variables, next)
				})
			}
			expression := field("settings.liveTemplates.variable."+name+".expression", tr.SettingsLiveTemplatesExpression, func() string { return variable().Expression }, func(value string) {
				setVariable(func(item *livetemplates.Variable) { item.Expression = strings.TrimSpace(value) })
			})
			defaultValue := field("settings.liveTemplates.variable."+name+".default", tr.SettingsLiveTemplatesDefault, func() string { return variable().DefaultValue }, func(value string) { setVariable(func(item *livetemplates.Variable) { item.DefaultValue = value }) })
			skip := settingsCheckbox(cx, "settings.liveTemplates.variable."+name+".skip", func() string { return tr.SettingsLiveTemplatesSkip() + " " + name }, func() bool { return variable().SkipIfDefined }, func(value bool) { setVariable(func(item *livetemplates.Variable) { item.SkipIfDefined = value }) })
			rows = append(rows, core.View{Style: row.Merge(core.Style{Gap: 7, AlignItems: core.AlignCenter, Wrap: core.Wrap}), Children: []core.Node{core.Text{Content: name, Style: core.Style{Width: core.Pt(70), FontFamily: codeFont}}, expression, defaultValue, skip}})
		}
		if len(rows) == 0 {
			return nil
		}
		sectionTitle := settingsSectionTitle(cx, tr.SettingsLiveTemplatesVariable)
		sectionTitle.Style.Margin = core.Edges{Top: 6}
		return core.View{Style: core.Style{Direction: core.Column, AlignItems: core.AlignStretch, Gap: 6, MinWidth: core.Pt(0)}, Children: []core.Node{sectionTitle, core.View{Style: core.Style{Direction: core.Column, AlignItems: core.AlignStretch, Gap: 6, MinWidth: core.Pt(0)}, Children: rows}}}
	})
	modifiedBuiltin := core.Dynamic(func(cx *core.Scope) core.Node {
		modifiedRevision.Get()
		var modified bool
		cx.Untrack(func() { modified = livetemplates.IsModifiedBuiltin(d.liveTemplateSettings().Custom, template.ID) })
		if !modified {
			return nil
		}
		return core.View{Style: row.Merge(core.Style{JustifyContent: core.JustifyEnd}), Children: []core.Node{ui.Button{TestID: "settings.liveTemplates.restore", TextFunc: tr.SettingsLiveTemplatesRestore, Variant: ui.ButtonOutline, Size: ui.SizeSmall, OnPress: func() {
			d.resetLiveTemplate(template.ID)
			modifiedRevision.Update(func(revision uint64) uint64 { return revision + 1 })
		}}}}
	})
	fields := []core.Node{core.View{Style: row.Merge(core.Style{Gap: 10}), Children: []core.Node{name, description}}, group, body, core.Text{ContentFunc: tr.SettingsLiveTemplatesHint, Style: core.Style{FontSize: 11}, StyleFunc: ui.Colored(role(cx, "textMuted"))}, contexts, scope, variableEditor, modifiedBuiltin}
	return core.Scroll{TestID: "settings.liveTemplates.editor", Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0), MinWidth: core.Pt(0)}, Children: []core.Node{core.View{Style: core.Style{Direction: core.Column, AlignItems: core.AlignStretch, Gap: 8, Padding: core.Edges{Top: 10, Left: 12, Right: 12, Bottom: 18}, MinWidth: core.Pt(0)}, Children: fields}}}
}
