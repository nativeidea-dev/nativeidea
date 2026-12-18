package workbench

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) applyExternalToolsSettings(d *settingsDialog) error {
	tools := normalizeExternalTools(d.externalTools.Get())
	if reflect.DeepEqual(tools, d.savedExternalTools) {
		return nil
	}
	if err := w.externalTools.Set(cloneExternalTools(tools)); err != nil {
		return err
	}
	d.savedExternalTools = cloneExternalTools(tools)
	d.externalTools.Set(cloneExternalTools(tools))
	w.actions = w.registerActions()
	return nil
}

func (w *workbench) externalToolsSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	tools := d.externalTools
	selected := d.externalToolSelected
	advancedOpen := core.NewSignal(cx, false)
	current := func() (externalTool, bool) {
		id := selected.Get()
		items := tools.Get()
		index := slices.IndexFunc(items, func(tool externalTool) bool { return tool.ID == id })
		if index < 0 {
			return externalTool{}, false
		}
		return items[index], true
	}
	update := func(change func(*externalTool)) {
		tool, ok := current()
		if !ok {
			return
		}
		items := cloneExternalTools(tools.Get())
		index := slices.IndexFunc(items, func(item externalTool) bool { return item.ID == tool.ID })
		if index < 0 {
			return
		}
		change(&items[index])
		tools.Set(items)
	}
	add := func(copyCurrent bool) {
		items := cloneExternalTools(tools.Get())
		name := fmt.Sprintf("Tool %d", len(items)+1)
		tool := defaultExternalTool(name)
		if copyCurrent {
			if source, ok := current(); ok {
				tool = source
				tool.ID = newExternalToolID()
				tool.Name = source.Name + " (copy)"
			}
		}
		items = append(items, tool)
		tools.Set(items)
		selected.Set(tool.ID)
	}
	remove := func() {
		items := tools.Get()
		index := slices.IndexFunc(items, func(tool externalTool) bool { return tool.ID == selected.Get() })
		if index < 0 {
			return
		}
		next := slices.Delete(cloneExternalTools(items), index, index+1)
		tools.Set(next)
		selected.Set("")
		if len(next) != 0 {
			selected.Set(next[min(index, len(next)-1)].ID)
		}
	}
	move := func(direction int) {
		items := cloneExternalTools(tools.Get())
		index := slices.IndexFunc(items, func(tool externalTool) bool { return tool.ID == selected.Get() })
		target := index + direction
		if index < 0 || target < 0 || target >= len(items) {
			return
		}
		items[index], items[target] = items[target], items[index]
		tools.Set(items)
	}
	removeButton := iconButton(cx, "settings.externalTools.remove", tr.SettingsExternalToolRemove, icons.Minus, 24, remove)
	removeButton.Disabled = func() bool { _, ok := current(); return !ok }
	copyButton := iconButton(cx, "settings.externalTools.copy", tr.SettingsExternalToolCopy, icons.Copy, 24, func() { add(true) })
	copyButton.Disabled = func() bool { _, ok := current(); return !ok }
	moveUpButton := iconButton(cx, "settings.externalTools.moveUp", tr.SettingsExternalToolMoveUp, icons.Up, 24, func() { move(-1) })
	moveUpButton.Disabled = func() bool {
		items := tools.Get()
		return slices.IndexFunc(items, func(tool externalTool) bool { return tool.ID == selected.Get() }) <= 0
	}
	moveDownButton := iconButton(cx, "settings.externalTools.moveDown", tr.SettingsExternalToolMoveDown, icons.Down, 24, func() { move(1) })
	moveDownButton.Disabled = func() bool {
		items := tools.Get()
		index := slices.IndexFunc(items, func(tool externalTool) bool { return tool.ID == selected.Get() })
		return index < 0 || index >= len(items)-1
	}
	toolbar := core.View{Role: core.RoleToolbar, LabelFunc: tr.SettingsExternalToolList,
		Style:     row.Merge(core.Style{Gap: 2, Padding: core.Symmetric(2, 4), Borders: core.Edges{Bottom: 1}}),
		StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
		Children: []core.Node{
			iconButton(cx, "settings.externalTools.add", tr.SettingsExternalToolAdd, icons.Plus, 24, func() { add(false) }),
			removeButton, copyButton, moveUpButton, moveDownButton,
		}}
	list := core.Dynamic(func(cx *core.Scope) core.Node {
		items := tools.Get()
		rows := make([]core.Node, 0, len(items))
		for _, tool := range items {
			tool := tool
			isSelected := func() bool { return selected.Get() == tool.ID }
			enabledLabel := func() string { return tr.SettingsExternalToolEnabled(tool.Name) }
			enabled := welcomeCheckbox(cx, "settings.externalTools.enabled."+tool.ID, enabledLabel,
				func() bool { return toolEnabled(tools.Get(), tool.ID) }, func(value bool) {
					updateToolEnabled(tools, tool.ID, value)
				})
			enabled.Children = nil
			rows = append(rows, core.View{TestID: "settings.externalTools.item." + tool.ID, Role: core.RoleOption,
				Selected: isSelected, SelectionItem: func() bool { return true },
				OnPress: func(core.PressEvent) { selected.Set(tool.ID) },
				Style:   core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), CornerRadius: 3, Gap: 8, MinWidth: core.Pt(0)},
				StyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{Hover: &core.Style{Background: p.Colors["treeHover"]}, AriaSelected: &core.Style{Background: p.Selection}}
				},
				Children: []core.Node{enabled,
					core.Text{Content: tool.Name, MaxLines: 1, Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), MinWidth: core.Pt(0)}},
					core.Text{Content: tool.Group, MaxLines: 1, Style: core.Style{MaxWidth: core.Pct(45), FlexShrink: core.Shrink(1)},
						StyleFunc: ui.Colored(role(cx, "textMuted"))},
				},
			})
		}
		if len(rows) == 0 {
			rows = append(rows, core.Text{TestID: "settings.externalTools.empty", ContentFunc: tr.SettingsExternalToolNoItems,
				Style: core.Style{MinHeight: core.Pt(28), Padding: core.Symmetric(4, 8)}, StyleFunc: ui.Colored(role(cx, "textMuted"))})
		}
		return core.Scroll{TestID: "settings.externalTools.list.scroll", Style: core.Style{Height: core.Pt(min(220, max(120, cx.Env().Window().Height*.3)))},
			Children: []core.Node{core.View{TestID: "settings.externalTools.list", Role: core.RoleListbox, LabelFunc: tr.SettingsExternalToolList,
				Style: core.Style{Direction: core.Column, Padding: core.All(3), Gap: 2}, Children: rows}}}
	})
	listBox := core.View{Style: core.Style{BorderWidth: 1, CornerRadius: 4, Overflow: core.Hidden, AlignSelf: core.AlignStretch},
		StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} }, Children: []core.Node{toolbar, list}}

	textField := func(id string, label func() string, value func() string, set func(string), placeholder string, withMacros bool) core.Node {
		input := core.Input{TestID: "settings.externalTools." + id, LabelFunc: label, Value: value, OnChange: set,
			Placeholder: placeholder, NoAutoCorrect: true,
			Style: core.Style{Height: core.Pt(28), MinWidth: core.Pt(0), FlexGrow: 1, FlexBasis: core.Pt(0), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4,
				FontFamily: func() string {
					if withMacros {
						return codeFont
					}
					return ""
				}()},
			StyleFunc: func() core.Style { return settingsFieldStyle(cx) }}
		control := core.View{Style: row.Merge(core.Style{Gap: 6, MinWidth: core.Pt(0), FlexGrow: 1, FlexBasis: core.Pt(0), Wrap: core.Wrap}), Children: []core.Node{input}}
		if withMacros {
			macroItems := func() []desktop.MenuItem {
				var items []desktop.MenuItem
				for _, macro := range externalToolMacros(tr) {
					macro := macro
					items = append(items, desktop.MenuItem{Label: macro.Token, Shortcut: macro.Description, OnSelect: func() {
						currentValue := value()
						if currentValue != "" && !strings.HasSuffix(currentValue, " ") && !strings.HasSuffix(currentValue, "\n") {
							currentValue += " "
						}
						set(currentValue + macro.Token)
					}})
				}
				return items
			}
			button := base.Button{TestID: "settings.externalTools." + id + ".insertMacro", LabelFunc: tr.SettingsExternalToolInsertMacro,
				Style:     core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1},
				StyleFunc: func() core.Style { return hoverStyle(cx) },
				Children:  []core.Node{core.Text{ContentFunc: tr.SettingsExternalToolInsertMacro, Style: core.Style{FontSize: core.Points(12)}}}}
			control.Children = append(control.Children, menuButton(button, macroItems, core.AlignEnd, nil))
		}
		return labeledField(116, settingsLabelWithColon(cx, label), control)
	}

	detail := core.Dynamic(func(cx *core.Scope) core.Node {
		if selected.Get() == "" {
			return nil
		}
		field := func(id string, label func() string, value func(externalTool) string, set func(*externalTool, string), placeholder string, withMacros bool) core.Node {
			return textField(id, label, func() string {
				selectedTool, exists := current()
				if !exists {
					return ""
				}
				return value(selectedTool)
			}, func(text string) { update(func(tool *externalTool) { set(tool, text) }) }, placeholder, withMacros)
		}
		name := field("name", tr.SettingsExternalToolName, func(tool externalTool) string { return tool.Name }, func(tool *externalTool, value string) { tool.Name = value }, "", false)
		group := field("group", tr.SettingsExternalToolGroup, func(tool externalTool) string { return tool.Group }, func(tool *externalTool, value string) { tool.Group = value }, tr.SettingsExternalTools(), false)
		description := field("description", tr.SettingsExternalToolDescription, func(tool externalTool) string { return tool.Description }, func(tool *externalTool, value string) { tool.Description = value }, "", false)
		program := field("program", tr.SettingsExternalToolProgram, func(tool externalTool) string { return tool.Program }, func(tool *externalTool, value string) { tool.Program = value }, tr.SettingsExternalToolProgramPlaceholder(), true)
		arguments := field("arguments", tr.SettingsExternalToolArguments, func(tool externalTool) string { return tool.Arguments }, func(tool *externalTool, value string) { tool.Arguments = value }, "", true)
		workingDirectory := field("workingDirectory", tr.SettingsExternalToolWorkingDirectory, func(tool externalTool) string { return tool.WorkingDirectory }, func(tool *externalTool, value string) { tool.WorkingDirectory = value }, "$ProjectFileDir$", true)

		identity := core.View{Style: core.Style{Direction: core.Column, Gap: 6, Padding: core.Edges{Left: 18}}, Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				if cx.Env().Window().Width < 760 {
					return core.View{Style: core.Style{Direction: core.Column, Gap: 6}, Children: []core.Node{name, group, description}}
				}
				return core.View{Style: core.Style{Direction: core.Column, Gap: 6}, Children: []core.Node{settingsLanguageRow(name, group), description}}
			}),
		}}
		toolSettings := core.View{Role: core.RoleGroup, LabelFunc: tr.SettingsExternalToolSettings,
			Style: core.Style{Direction: core.Column, Gap: 6}, Children: []core.Node{
				settingsSectionTitle(cx, tr.SettingsExternalToolSettings), program, arguments, workingDirectory,
			}}
		hasAdvancedSearch := func() bool {
			return settingsSearchMatches(cx, tr.SettingsExternalToolAdvancedOptions()) ||
				settingsSearchMatches(cx, tr.SettingsExternalToolSynchronizeAfterExecution()) ||
				settingsSearchMatches(cx, tr.SettingsExternalToolOpenConsole())
		}
		advancedToggle := base.Button{TestID: "settings.externalTools.advanced.toggle", LabelFunc: tr.SettingsExternalToolAdvancedOptions,
			OnPress:   func(core.PressEvent) { advancedOpen.Set(!advancedOpen.Get()) },
			Style:     row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(3, 0), JustifyContent: core.JustifyStart}),
			StyleFunc: func() core.Style { return hoverStyle(cx) },
			Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
				if advancedOpen.Get() || hasAdvancedSearch() {
					return icons.View(icons.ChevronDown, 12, role(cx, "textMuted"))
				}
				return icons.View(icons.ChevronRight, 12, role(cx, "textMuted"))
			}),
				core.Text{ContentFunc: tr.SettingsExternalToolAdvancedOptions}}}
		advanced := core.View{Style: core.Style{Direction: core.Column, Gap: 4}, Children: []core.Node{
			advancedToggle,
			core.Show{When: func() bool { return advancedOpen.Get() || hasAdvancedSearch() }, Then: func(cx *core.Scope) core.Node {
				return core.View{Style: core.Style{Padding: core.Edges{Left: 18}, Direction: core.Column, Gap: 4}, Children: []core.Node{
					settingsSearchRow(cx, tr.SettingsExternalToolSynchronizeAfterExecution, settingsCheckbox(cx,
						"settings.externalTools.synchronizeAfterExecution", tr.SettingsExternalToolSynchronizeAfterExecution,
						func() bool { current, ok := current(); return ok && current.SynchronizeAfter }, func(value bool) {
							update(func(tool *externalTool) { tool.SynchronizeAfter = value })
						})),
					settingsSearchRow(cx, tr.SettingsExternalToolOpenConsole, settingsCheckbox(cx,
						"settings.externalTools.openConsole", tr.SettingsExternalToolOpenConsole,
						func() bool { current, ok := current(); return ok && current.OpenConsole }, func(value bool) {
							update(func(tool *externalTool) { tool.OpenConsole = value })
						})),
				}}
			}},
		}}
		return core.View{TestID: "settings.externalTools.details", Style: core.Style{Direction: core.Column, Gap: 10, MinWidth: core.Pt(0)},
			Children: []core.Node{identity, toolSettings, advanced}}
	})
	help := core.View{Style: row.Merge(core.Style{AlignItems: core.AlignStart, Gap: 6}), Children: []core.Node{
		core.View{Style: core.Style{Padding: core.Edges{Top: 2}, FlexShrink: core.NoShrink}, Children: []core.Node{icons.View(icons.Info, 14, role(cx, "textMuted"))}},
		core.Text{ContentFunc: tr.SettingsExternalToolHelp, Style: core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), LineHeight: 17},
			StyleFunc: ui.Colored(role(cx, "textMuted"))},
	}}
	return settingsPage(cx, externalToolsSettingsPage,
		[]func() string{tr.ToolsMenu, tr.SettingsExternalTools},
		settingsSectionTitle(cx, tr.SettingsExternalTools),
		listBox, detail, help,
	)
}

func toolEnabled(tools []externalTool, id string) bool {
	index := slices.IndexFunc(tools, func(tool externalTool) bool { return tool.ID == id })
	return index >= 0 && tools[index].Enabled
}

func updateToolEnabled(tools *core.Signal[[]externalTool], id string, enabled bool) {
	items := cloneExternalTools(tools.Get())
	if index := slices.IndexFunc(items, func(tool externalTool) bool { return tool.ID == id }); index >= 0 {
		items[index].Enabled = enabled
		tools.Set(items)
	}
}
