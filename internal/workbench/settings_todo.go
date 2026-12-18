package workbench

import (
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type todoColorChoice struct {
	token string
	label func(locales.Messages) string
}

var todoColorChoices = [...]todoColorChoice{
	{workspace.TODOColorInfo, locales.Messages.SettingsTodoBlue},
	{workspace.TODOColorDanger, locales.Messages.SettingsTodoRed},
	{workspace.TODOColorWarning, locales.Messages.SettingsTodoYellow},
	{workspace.TODOColorSuccess, locales.Messages.SettingsTodoGreen},
	{workspace.TODOColorAnnotation, locales.Messages.SettingsTodoViolet},
	{workspace.TODOColorMuted, locales.Messages.SettingsTodoGrey},
}

func (w *workbench) todoSettingsView(cx *core.Scope, draft *core.Signal[workspace.TODOSettings]) core.Node {
	tr := locales.For(cx)
	update := func(change func(*workspace.TODOSettings)) {
		draft.Update(func(settings workspace.TODOSettings) workspace.TODOSettings {
			settings = workspace.NormalizeTODOSettings(settings)
			change(&settings)
			return workspace.NormalizeTODOSettings(settings)
		})
	}
	caseSensitive := settingsCheckbox(cx, "settings.todo.caseSensitive", tr.SettingsTodoCaseSensitive,
		func() bool { return draft.Get().Case }, func(value bool) { update(func(settings *workspace.TODOSettings) { settings.Case = value }) })
	commentsOnly := settingsCheckbox(cx, "settings.todo.commentsOnly", tr.TodoCommentsOnly,
		func() bool { return draft.Get().CommentsOnly }, func(value bool) { update(func(settings *workspace.TODOSettings) { settings.CommentsOnly = value }) })

	addPattern := iconButton(cx, "settings.todo.addPattern", tr.SettingsTodoAddPattern, icons.Plus, 24, func() {
		update(func(settings *workspace.TODOSettings) {
			settings.Patterns = append(settings.Patterns, workspace.TODOPattern{
				ID: todoUniqueID("pattern", settings.Patterns), Keyword: "NOTE", Color: workspace.TODOColorSuccess, Enabled: true,
			})
		})
	})
	patternCount := core.NewMemo(cx, func() int { return len(draft.Get().Patterns) })
	patternRows := core.Dynamic(func(cx *core.Scope) core.Node {
		count := patternCount.Get()
		rows := make([]core.Node, 0, count)
		for index := range count {
			id := "settings.todo.pattern." + strconv.Itoa(index)
			enabled := settingsCheckbox(cx, id+".enabled", func() string { return patternLabel(draft, index) },
				func() bool { return todoPatternAt(draft, index).Enabled }, func(value bool) {
					update(func(settings *workspace.TODOSettings) {
						if index < len(settings.Patterns) {
							settings.Patterns[index].Enabled = value
						}
					})
				})
			input := ui.Input{TestID: id + ".keyword", LabelFunc: tr.SettingsTodoPatternKeyword,
				Value: func() string { return todoPatternAt(draft, index).Keyword }, NoAutoCorrect: true,
				OnChange: func(value string) {
					update(func(settings *workspace.TODOSettings) {
						if index < len(settings.Patterns) {
							settings.Patterns[index].Keyword = strings.Join(strings.Fields(value), "")
						}
					})
				}, Style: core.Style{Width: core.Pt(120), Height: core.Pt(28), FontFamily: codeFont, CornerRadius: 4, Padding: core.Symmetric(0, 8)},
				StyleFunc: func() core.Style { return settingsFieldStyle(cx) }}
			colorOptions := make([]func() string, 0, len(todoColorChoices))
			for _, choice := range todoColorChoices {
				choice := choice
				colorOptions = append(colorOptions, func() string { return choice.label(tr) })
			}
			color := w.welcomeSelect(cx, welcomePicker{
				id: id + ".color", label: tr.SettingsTodoPatternColor, options: colorOptions,
				selected: func() int {
					value := todoPatternAt(draft, index).Color
					return slices.IndexFunc(todoColorChoices[:], func(choice todoColorChoice) bool { return choice.token == value })
				},
				choose: func(selected int) {
					if selected < 0 || selected >= len(todoColorChoices) {
						return
					}
					update(func(settings *workspace.TODOSettings) {
						if index < len(settings.Patterns) {
							settings.Patterns[index].Color = todoColorChoices[selected].token
						}
					})
				},
			})
			remove := iconButton(cx, id+".remove", tr.SettingsTodoRemovePattern, icons.Delete, 24, func() {
				update(func(settings *workspace.TODOSettings) {
					if index < len(settings.Patterns) {
						settings.Patterns = slices.Delete(settings.Patterns, index, index+1)
					}
				})
			})
			swatch := core.View{Style: core.Style{Width: core.Pt(10), Height: core.Pt(10), CornerRadius: 2, FlexShrink: core.NoShrink},
				StyleFunc: func() core.Style {
					return core.Style{Background: todoPatternColor(cx, todoPatternAt(draft, index).Color)}
				}}
			enabled.Children = nil
			rows = append(rows, core.View{TestID: id, Style: row.Merge(core.Style{Gap: 8, MinHeight: core.Pt(28), Padding: core.Symmetric(0, 8)}),
				Children: []core.Node{enabled, input, swatch, color, remove}})
		}
		return todoSettingsList(cx, "settings.todo.patterns", rows)
	})

	restore := ui.Button{TestID: "settings.todo.restoreDefaults", TextFunc: tr.SettingsTodoRestoreDefaults, Variant: ui.ButtonOutline,
		Size: ui.SizeSmall, Style: core.Style{CornerRadius: 4}, TextStyle: core.Style{FontSize: bodySize},
		OnPress: func() {
			update(func(settings *workspace.TODOSettings) {
				defaults := workspace.DefaultTODOSettings()
				defaults.Case, defaults.CommentsOnly, defaults.Filters = settings.Case, settings.CommentsOnly, settings.Filters
				*settings = defaults
			})
		}}

	editingFilter := core.NewSignal(cx, "")
	filterName := core.NewSignal(cx, "")
	selectedPatterns := core.NewSignalFunc(cx, []string(nil), slices.Equal)
	openFilter := func(id string) {
		editingFilter.Set(id)
		if id == "new" {
			filterName.Set("")
			selectedPatterns.Set(nil)
			return
		}
		for _, filter := range workspace.NormalizeTODOSettings(draft.Get()).Filters {
			if filter.ID == id {
				filterName.Set(filter.Name)
				selectedPatterns.Set(slices.Clone(filter.PatternIDs))
				return
			}
		}
	}
	closeFilter := func() { editingFilter.Set("") }
	addFilter := iconButton(cx, "settings.todo.addFilter", tr.SettingsTodoAddFilter, icons.Plus, 24, func() { openFilter("new") })
	addFilter.Disabled = func() bool {
		return !slices.ContainsFunc(draft.Get().Patterns, func(p workspace.TODOPattern) bool { return p.Keyword != "" })
	}
	filterList := core.NewMemoFunc(cx, func() []workspace.TODOFilter { return draft.Get().Filters },
		func(a, b []workspace.TODOFilter) bool { return reflect.DeepEqual(a, b) })
	filterRows := core.Dynamic(func(cx *core.Scope) core.Node {
		filters := filterList.Get()
		rows := make([]core.Node, 0, len(filters))
		for _, filter := range filters {
			edit := iconButton(cx, "settings.todo.filter."+filter.ID+".edit", tr.SettingsTodoEditFilter, icons.Edit, 24, func() { openFilter(filter.ID) })
			remove := iconButton(cx, "settings.todo.filter."+filter.ID+".remove", tr.SettingsTodoRemoveFilter, icons.Delete, 24, func() {
				update(func(settings *workspace.TODOSettings) {
					settings.Filters = slices.DeleteFunc(settings.Filters, func(candidate workspace.TODOFilter) bool { return candidate.ID == filter.ID })
				})
			})
			rows = append(rows, core.View{TestID: "settings.todo.filter." + filter.ID, Style: row.Merge(core.Style{Gap: 4, MinHeight: core.Pt(28), Padding: core.Symmetric(0, 8)}), Children: []core.Node{
				core.Text{Content: filter.Name, MaxLines: 1, Style: fill}, edit, remove,
			}})
		}
		if len(rows) == 0 {
			rows = append(rows, core.Text{TestID: "settings.todo.filters.empty", ContentFunc: tr.SettingsTodoNoFilters,
				Style: core.Style{Padding: core.Symmetric(4, 8)}, StyleFunc: ui.Colored(role(cx, "textMuted"))})
		}
		return todoSettingsList(cx, "settings.todo.filters", rows)
	})

	filterDialog := w.todoFilterDialog(cx, draft, editingFilter, filterName, selectedPatterns, closeFilter, update)
	return core.Group{
		paddedSettingsPage(todoSettingsID, settingsBreadcrumb(cx, tr.EditorSettings, tr.Todo),
			core.Edges{Top: 4, Left: 20, Right: 20, Bottom: 20},
			core.View{Style: row.Merge(core.Style{Gap: 18, Wrap: core.Wrap}), Children: []core.Node{caseSensitive, commentsOnly}},
			todoSettingsHeader(cx, tr.SettingsTodoPatterns, addPattern),
			patternRows,
			restore,
			todoSettingsHeader(cx, tr.SettingsTodoFilters, addFilter),
			filterRows,
		),
		filterDialog,
	}
}

func todoSettingsHeader(cx *core.Scope, label func() string, add core.Node) core.Node {
	return core.View{Style: row.Merge(core.Style{AlignSelf: core.AlignStretch}), Children: []core.Node{
		core.Text{Role: core.RoleHeader, ContentFunc: label, Style: fill, StyleFunc: ui.Colored(role(cx, "textMuted"))}, add,
	}}
}

func todoSettingsList(cx *core.Scope, id string, rows []core.Node) core.Node {
	return core.View{TestID: id, Style: core.Style{AlignSelf: core.AlignStretch, BorderWidth: 1, CornerRadius: 4,
		Padding: core.Symmetric(2, 0)}, StyleFunc: func() core.Style {
		return core.Style{BorderColor: role(cx, "fieldBorder")()}
	}, Children: rows}
}

func todoPatternAt(draft *core.Signal[workspace.TODOSettings], index int) workspace.TODOPattern {
	patterns := draft.Get().Patterns
	if index >= 0 && index < len(patterns) {
		return patterns[index]
	}
	return workspace.TODOPattern{}
}

func patternLabel(draft *core.Signal[workspace.TODOSettings], index int) string {
	return todoPatternAt(draft, index).Keyword
}

func todoUniqueID(prefix string, values any) string {
	stamp := strconv.FormatInt(time.Now().UnixNano(), 36)
	id := prefix + "-" + stamp
	for n := 1; todoIDExists(id, values); n++ {
		id = prefix + "-" + stamp + "-" + strconv.Itoa(n)
	}
	return id
}

func todoIDExists(id string, values any) bool {
	switch items := values.(type) {
	case []workspace.TODOPattern:
		return slices.ContainsFunc(items, func(item workspace.TODOPattern) bool { return item.ID == id })
	case []workspace.TODOFilter:
		return slices.ContainsFunc(items, func(item workspace.TODOFilter) bool { return item.ID == id })
	default:
		return false
	}
}

func (w *workbench) todoFilterDialog(cx *core.Scope, draft *core.Signal[workspace.TODOSettings], editing *core.Signal[string], name *core.Signal[string], selected *core.Signal[[]string], close func(), update func(func(*workspace.TODOSettings))) core.Node {
	tr := locales.For(cx)
	validName := func() string { return strings.TrimSpace(name.Get()) }
	duplicate := func() bool {
		id := editing.Get()
		return slices.ContainsFunc(workspace.NormalizeTODOSettings(draft.Get()).Filters, func(filter workspace.TODOFilter) bool {
			return filter.ID != id && filter.Name == validName()
		})
	}
	canSave := func() bool {
		return editing.Get() != "" && validName() != "" && !duplicate() && len(selected.Get()) > 0
	}
	save := func() {
		if !canSave() {
			return
		}
		id := editing.Get()
		filter := workspace.TODOFilter{ID: id, Name: validName(), PatternIDs: slices.Clone(selected.Get())}
		update(func(settings *workspace.TODOSettings) {
			if id == "new" {
				filter.ID = todoUniqueID("filter", settings.Filters)
				settings.Filters = append(settings.Filters, filter)
				return
			}
			for index := range settings.Filters {
				if settings.Filters[index].ID == id {
					settings.Filters[index] = filter
					return
				}
			}
		})
		close()
	}

	dialog := centeredDialog(cx, 380)
	dialog.TestID = "settings.todo.filterDialog"
	dialog.LabelFunc = func() string {
		if editing.Get() == "new" {
			return tr.SettingsTodoAddFilter()
		}
		return tr.SettingsTodoEditFilter()
	}
	dialog.Open = func() bool { return editing.Get() != "" }
	dialog.NoCloseOnBackdropPress = true
	dialog.NoCloseOnEscape = false
	dialog.OnCancel = close
	dialog.Children = []core.Node{
		centeredDialogTitle(cx, dialog.LabelFunc, close, nil),
		core.View{Style: core.Style{Gap: 12, AlignItems: core.AlignStretch, Padding: core.Symmetric(0, 2)}, Children: []core.Node{
			ui.Input{TestID: "settings.todo.filter.name", LabelFunc: tr.SettingsTodoFilterName, PlaceholderFunc: tr.SettingsTodoFilterName,
				Value: name.Get, OnChange: name.Set, OnSubmit: func(string) { save() }, AutoFocus: true, NoAutoCorrect: true,
				Style:     core.Style{Height: core.Pt(28), CornerRadius: 4, Padding: core.Symmetric(0, 8)},
				StyleFunc: func() core.Style { return settingsFieldStyle(cx) }},
			core.Show{When: duplicate, Then: func(cx *core.Scope) core.Node {
				return core.Text{ContentFunc: tr.SettingsTodoDuplicateFilter, StyleFunc: ui.Colored(role(cx, "danger"))}
			}},
			core.Dynamic(func(cx *core.Scope) core.Node {
				settings := draft.Get()
				rows := make([]core.Node, 0, len(settings.Patterns))
				for _, pattern := range settings.Patterns {
					if strings.TrimSpace(pattern.Keyword) == "" {
						continue
					}
					rows = append(rows, welcomeCheckbox(cx, "settings.todo.filter.pattern."+pattern.ID, func() string { return pattern.Keyword },
						func() bool { return slices.Contains(selected.Get(), pattern.ID) }, func(value bool) {
							selected.Update(func(ids []string) []string {
								next := slices.Clone(ids)
								if value {
									if !slices.Contains(next, pattern.ID) {
										next = append(next, pattern.ID)
									}
									return next
								}
								return slices.DeleteFunc(next, func(id string) bool { return id == pattern.ID })
							})
						}))
				}
				border := role(cx, "fieldBorder")
				return core.View{Role: core.RoleGroup, LabelFunc: tr.SettingsTodoFilterPatterns, Children: []core.Node{
					core.View{Style: row, Children: []core.Node{
						core.View{Style: core.Style{Width: core.Pt(8), Height: core.Pt(1)}, StyleFunc: ui.Filled(border)},
						core.Text{ContentFunc: tr.SettingsTodoFilterPatterns, Style: core.Style{Padding: core.Symmetric(0, 4)}},
						core.View{Style: fill.Merge(core.Style{Height: core.Pt(1)}), StyleFunc: ui.Filled(border)},
					}},
					core.View{Style: core.Style{Padding: core.Edges{Top: 12, Right: 8, Bottom: 8, Left: 8}, Margin: core.Edges{Top: -8},
						Borders: core.Edges{Left: 1, Right: 1, Bottom: 1}, CornerRadius: 4},
						StyleFunc: func() core.Style { return core.Style{BorderColor: border()} },
						Children: []core.Node{core.Scroll{Style: core.Style{MaxHeight: core.Pt(190)}, Children: []core.Node{
							core.View{Style: core.Style{Gap: 6}, Children: rows},
						}}}},
				}}
			}),
			core.Show{When: func() bool { return len(selected.Get()) == 0 }, Then: func(cx *core.Scope) core.Node {
				return core.Text{Role: core.RoleStatus, ContentFunc: tr.SettingsTodoSelectPattern}
			}},
		}},
		core.View{Style: row.Merge(core.Style{Gap: 12, JustifyContent: core.JustifyEnd, Padding: core.Symmetric(12, 16)}), Children: []core.Node{
			ui.Button{TestID: "settings.todo.filter.cancel", TextFunc: tr.Cancel, Variant: ui.ButtonOutline,
				Style: core.Style{MinWidth: core.Pt(72), CornerRadius: 4}, OnPress: close},
			ui.Button{TestID: "settings.todo.filter.save", TextFunc: tr.Ok, Variant: ui.ButtonPrimary,
				Style: core.Style{MinWidth: core.Pt(72), CornerRadius: 4}, Disabled: func() bool { return !canSave() }, OnPress: save},
		}},
	}
	return dialog
}
