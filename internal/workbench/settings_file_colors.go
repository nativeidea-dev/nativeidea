package workbench

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const fileColorsSettingsPage = "fileColors"

func (w *workbench) fileColorsView(cx *core.Scope, d *settingsDialog) core.Node {
	const prefix = "settings.fileColors."
	tr := locales.For(cx)
	draft := d.fileColors
	prefs := func() workspace.FileColorPreferences { return draft.Get().prefs() }
	rules := func() []workspace.FileColorRule { return prefs().Colors }
	selected := core.NewSignal(cx, 0)
	index := func() int { return min(selected.Get(), len(rules())-1) }
	current := func() workspace.FileColorRule {
		if at := index(); at >= 0 {
			return rules()[at]
		}
		return workspace.FileColorRule{}
	}
	scopeNames := func() []string {
		names := slices.Clone(workspace.BuiltinScopes)
		for _, scope := range d.scopes.Get().values(draft.Get().scoped) {
			if strings.TrimSpace(scope.Name) != "" {
				names = append(names, scope.Name)
			}
		}
		return names
	}
	setRules := func(next []workspace.FileColorRule) {
		draft.Update(func(p fileColorsDraft) fileColorsDraft {
			if !p.scoped {
				p.global.Colors = next
				return p
			}
			// The release's rule editor writes the complete File Colors value.
			// Its switches become explicit project values along with the rules.
			prefs := p.prefs()
			prefs.Colors = next
			p.project = fileColorOverrides(prefs)
			if sameFileColors(prefs, applyFileColorOverrides(d.savedFileColors.project, d.savedFileColors.inherited)) {
				p.project = d.savedFileColors.project
			}
			return p
		})
	}
	update := func(change func(*workspace.FileColorRule)) {
		if at := index(); at >= 0 {
			next := slices.Clone(rules())
			change(&next[at])
			setRules(next)
		}
	}
	setColor := func(value string) { update(func(rule *workspace.FileColorRule) { rule.Color = value }) }
	toggle := func(id string, label func() string, key string, field func(*workspace.FileColorPreferences) *bool, dependent bool) core.Node {
		check := settingsCheckbox(cx, prefix+id, label, func() bool { p := prefs(); return *field(&p) }, func(value bool) {
			setFileColorPreference(draft, d.savedFileColors, key, value, field, func(a, b bool) bool { return a == b })
		})
		if dependent {
			check = settingsDependentCheckbox(cx, check, func() bool { return !prefs().Enabled })
		}
		return check
	}
	add := iconButton(cx, prefix+"add", tr.AddConfiguration, icons.Plus, 20, func() {
		names := scopeNames()
		scope := names[0]
		for _, name := range names {
			if !slices.ContainsFunc(rules(), func(rule workspace.FileColorRule) bool { return rule.Scope == name }) {
				scope = name
				break
			}
		}
		next := append(slices.Clone(rules()), workspace.FileColorRule{Scope: scope, Color: "blue"})
		setRules(next)
		selected.Set(len(next) - 1)
	})
	remove := iconButton(cx, prefix+"remove", tr.RemoveConfiguration, icons.Minus, 20, func() {
		at := index()
		next := slices.Delete(slices.Clone(rules()), at, at+1)
		if next == nil {
			next = []workspace.FileColorRule{}
		}
		setRules(next)
	})
	remove.Disabled = func() bool { return index() < 0 }
	move := func(id string, label func() string, icon icons.Name, direction int) base.Button {
		button := iconButton(cx, prefix+id, label, icon, 20, func() {
			at := index()
			next := slices.Clone(rules())
			next[at], next[at+direction] = next[at+direction], next[at]
			setRules(next)
			selected.Set(at + direction)
		})
		button.Disabled = func() bool { at := index(); return at < 0 || at+direction < 0 || at+direction >= len(rules()) }
		return button
	}
	border := func() core.Style { return core.Style{BorderColor: role(cx, "border")()} }
	scopeCell := core.Style{Width: core.Pct(60), MinWidth: core.Pt(0), Padding: core.Symmetric(0, 8), FlexShrink: core.NoShrink}
	colorCell := scopeCell.Merge(core.Style{Width: core.Pct(40)})
	header := core.View{Role: core.RoleRow, Style: row.Merge(core.Style{Height: core.Pt(24), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style { return border().Merge(core.Style{Background: role(cx, "field")()}) },
		Children: []core.Node{
			core.Text{Role: core.RoleColumnHeader, ContentFunc: tr.SettingsFileColorScope, Style: scopeCell, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			core.Text{Role: core.RoleColumnHeader, ContentFunc: tr.SettingsFileColorColor, Style: colorCell, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		}}
	rows := core.Dynamic(func(cx *core.Scope) core.Node {
		length := len(rules())
		if length == 0 {
			return core.Text{TestID: prefix + "empty", ContentFunc: tr.SettingsFileColorsEmpty,
				Style: core.Style{Padding: core.All(8), TextAlign: core.TextAlignCenter}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
		}
		nodes := make([]core.Node, 0, length)
		for at := range length {
			rowRef := new(core.Ref)
			cx.Effect(func() {
				if index() == at {
					rowRef.Reveal(core.RevealOptions{Vertical: core.ScrollAlignNearest})
				}
			})
			rule := func() workspace.FileColorRule {
				if list := rules(); at < len(list) {
					return list[at]
				}
				return workspace.FileColorRule{}
			}
			label := func() string { return fileScopeLabel(tr, rule().Scope) }
			nodes = append(nodes, core.View{Ref: rowRef, TestID: prefix + "row." + strconv.Itoa(at), Role: core.RoleRow,
				Selected: func() bool { return index() == at }, SelectionItem: func() bool { return true },
				OnPress: func(core.PressEvent) { selected.Set(at) }, Style: row.Merge(core.Style{Height: core.Pt(24), FlexShrink: core.NoShrink}),
				StyleFunc: func() core.Style {
					return core.Style{Hover: &core.Style{Background: role(cx, "treeHover")()}, AriaSelected: &core.Style{Background: role(cx, "selection")()}}
				}, Children: []core.Node{
					core.View{Role: core.RoleCell, Style: scopeCell, Children: []core.Node{
						base.Button{TestID: prefix + "scope." + strconv.Itoa(at), LabelFunc: label, Selected: func() bool { return index() == at },
							OnPress: func(core.PressEvent) { selected.Set(at) }, Style: core.Style{Height: core.Pct(100), JustifyContent: core.JustifyCenter},
							StyleFunc: func() core.Style { return core.Style{FocusVisible: hoverStyle(cx).FocusVisible} },
							Children:  []core.Node{core.Text{ContentFunc: label, MaxLines: 1}}},
					}},
					core.View{Role: core.RoleCell, Style: row.Merge(colorCell).Merge(core.Style{Gap: 8}), Children: []core.Node{
						core.View{Style: core.Style{Width: core.Pt(24), Height: core.Pt(12), CornerRadius: 3, BorderWidth: 1, FlexShrink: core.NoShrink},
							StyleFunc: func() core.Style {
								return core.Style{Background: fileColorValue(cx, rule().Color), BorderColor: role(cx, "fieldBorder")()}
							}},
						core.Text{ContentFunc: func() string { return fileColorLabel(tr, rule().Color) }, MaxLines: 1},
					}},
				}})
		}
		return core.Group(nodes)
	})
	table := core.View{Style: core.Style{BorderWidth: 1, CornerRadius: 4, Overflow: core.Hidden, AlignSelf: core.AlignStretch}, StyleFunc: border,
		Children: []core.Node{
			core.View{Role: core.RoleToolbar, LabelFunc: tr.SettingsFileColorsActions,
				Style: row.Merge(core.Style{Gap: 2, Padding: core.Symmetric(2, 4), Borders: core.Edges{Bottom: 1}}), StyleFunc: border,
				Children: []core.Node{add, remove, move("up", tr.MoveUp, icons.Up, -1), move("down", tr.MoveDown, icons.Down, 1)}},
			core.View{Role: core.RoleTable, LabelFunc: tr.SettingsFileColors,
				StyleFunc: func() core.Style { return core.Style{Height: core.Pt(min(264, max(144, cx.Env().Window().Height*.3)))} },
				Children:  []core.Node{header, core.Scroll{TestID: prefix + "rows", Style: fill, Children: []core.Node{rows}}}},
		}}
	detail := core.Show{When: func() bool { return index() >= 0 }, Then: func(cx *core.Scope) core.Node {
		picker := core.Dynamic(func(cx *core.Scope) core.Node {
			names := scopeNames()
			name := current().Scope
			missing := !slices.Contains(names, name)
			if missing {
				names = append(names, name)
			}
			labels := make([]func() string, len(names))
			for i, name := range names {
				labels[i] = func() string { return fileScopeLabel(tr, name) }
				if missing && i == len(names)-1 {
					labels[i] = func() string { return tr.SettingsFileColorScopeMissing(name) }
				}
			}
			return w.welcomeSelect(cx, welcomePicker{id: prefix + "scope", label: tr.SettingsFileColorScope, minWidth: 180,
				options: labels, selected: func() int { return slices.Index(names, current().Scope) },
				choose: func(i int) { update(func(rule *workspace.FileColorRule) { rule.Scope = names[i] }) }})
		})
		field := func(label func() string, control core.Node) core.Node {
			field := formField(43, 8, settingsLabel(cx, settingsLabelWithColon(cx, label)), control)
			field.Style.Margin.Left = 18
			field.Style.Margin.Bottom = 4
			return field
		}
		title := settingsSectionTitle(cx, tr.SettingsFileColor)
		title.Style.Margin.Top, title.Style.Margin.Bottom, title.Style.Margin.Left = 0, 8, 0
		title.Style.Height = core.Pt(22)
		return core.View{Style: core.Style{AlignSelf: core.AlignStretch}, Children: []core.Node{title,
			field(tr.SettingsFileColorScope, picker),
			field(tr.SettingsFileColorColor, fileColorSwatches(cx, prefix, func() string { return current().Color }, setColor)),
		}}
	}}
	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.fileColors", func() bool { return draft.Get().scoped }, func(project bool) {
			draft.Update(func(p fileColorsDraft) fileColorsDraft { p.scoped = project; return p })
		})
	}
	pageHeader := core.View{Children: []core.Node{
		settingsBreadcrumbWithActions(cx, scope, tr.AppearanceAndBehavior, tr.SettingsFileColors),
		settingsStorageNote(cx, prefix+"scopeNote", func() bool { return draft.Get().scoped }),
	}}
	return paddedSettingsPage("settings.fileColors", pageHeader, core.Edges{Top: 7, Left: 38, Right: 24, Bottom: 20},
		core.View{Style: core.Style{AlignSelf: core.AlignStretch, MaxWidth: core.Pt(662), Gap: 12}, Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Gap: 16, Wrap: core.Wrap, Padding: core.Edges{Bottom: 7}}), Children: []core.Node{
				toggle("enabled", tr.SettingsFileColorsEnable, "Enabled", func(p *workspace.FileColorPreferences) *bool { return &p.Enabled }, false),
				toggle("tabs", tr.SettingsFileColorsTabs, "EditorTabs", func(p *workspace.FileColorPreferences) *bool { return &p.EditorTabs }, true),
				toggle("projectView", tr.SettingsFileColorsProject, "ProjectView", func(p *workspace.FileColorPreferences) *bool { return &p.ProjectView }, true),
			}}, table, detail,
		}},
	)
}

func settingsStorageNote(cx *core.Scope, id string, project func() bool) core.Node {
	tr := locales.For(cx)
	return core.View{TestID: id, Style: row.Merge(core.Style{Gap: 6, MinHeight: core.Pt(17), Margin: core.Edges{Left: 16, Right: 16, Bottom: 6}}),
		Children: []core.Node{icons.View(icons.Info, 14, nil),
			core.Text{ContentFunc: func() string {
				if project() {
					return tr.SettingsProjectStorageNote()
				}
				return tr.SettingsGlobalStorageNote()
			}, Style: core.Style{FontSize: labelSize, FlexShrink: core.Shrink(1)}, StyleFunc: ui.Colored(role(cx, "subtle"))},
		}}
}

func fileColorSwatches(cx *core.Scope, prefix string, value func() string, set func(string)) core.Node {
	tr := locales.For(cx)
	text := core.NewSignal[*string](cx, nil)
	isPreset := func() bool { return slices.Contains(workspace.FileColorNames, strings.ToLower(value())) }
	hex := func() string {
		if draft := text.Get(); draft != nil {
			return *draft
		}
		if isPreset() {
			return ""
		}
		return value()
	}
	invalid := func() bool {
		return hex() != "" && (!strings.HasPrefix(hex(), "#") || !workspace.ValidFileColor(hex()))
	}
	outline := func(checked bool) core.Style {
		style := core.Style{BorderColor: role(cx, "border")(), FocusVisible: hoverStyle(cx).FocusVisible}
		if checked {
			style.BorderWidth, style.BorderColor = 2, role(cx, "strong")()
		}
		return style
	}
	swatch := center.Merge(core.Style{Width: core.Pt(22), Height: core.Pt(22), CornerRadius: 11, BorderWidth: 1, FlexShrink: core.NoShrink})
	dot := core.Style{Width: core.Pt(14), Height: core.Pt(14), CornerRadius: 7}
	nodes := make([]core.Node, 0, 9)
	for _, name := range workspace.FileColorNames {
		label := func() string { return fileColorLabel(tr, name) }
		nodes = append(nodes, base.Radio{TestID: prefix + "color." + name, LabelFunc: label, Checked: func() bool { return strings.EqualFold(value(), name) },
			OnChange: func(bool) { text.Set(nil); set(name) }, Style: swatch,
			StyleFunc: func() core.Style { return outline(strings.EqualFold(value(), name)) },
			Children:  []core.Node{core.View{Style: dot, StyleFunc: func() core.Style { return core.Style{Background: fileColorValue(cx, name)} }}},
		})
	}
	color := func() core.Color {
		if !isPreset() && workspace.ValidFileColor(value()) {
			return fileColorValue(cx, value())
		}
		return core.RGB(0x808080)
	}
	nodes = append(nodes, base.Popover{TestID: prefix + "custom", LabelFunc: tr.SettingsFileColorCustom,
		Placement: core.PlaceBottom, Align: core.AlignStart, Offset: 4, Margin: 6,
		Style: swatch, StyleFunc: func() core.Style { return outline(!isPreset()) },
		Trigger: core.View{Style: dot, StyleFunc: func() core.Style {
			if isPreset() {
				return core.Style{Gradients: []core.Gradient{core.ConicGradient(0, role(cx, "danger")(), role(cx, "warning")(),
					role(cx, "success")(), role(cx, "info")(), role(cx, "annotation")(), role(cx, "danger")())}}
			}
			return core.Style{Background: color()}
		}},
		PopupStyle: core.Style{Padding: core.All(12)}, PopupStyleFunc: func() core.Style { return welcomeMenuSurface(cx) },
		Children: []core.Node{ui.ColorPicker{TestID: prefix + "picker", Value: color, NoAlpha: true,
			OnChange: func(value core.Color, _ string) { text.Set(nil); set(fmt.Sprintf("#%06x", uint32(value)>>8)) }}},
	}, core.Input{TestID: prefix + "hex", LabelFunc: tr.SettingsFileColorCustomHex, Placeholder: "#rrggbb", NoAutoCorrect: true,
		Value: hex, Invalid: invalid, OnChange: func(next string) {
			text.Set(&next)
			if strings.HasPrefix(next, "#") && workspace.ValidFileColor(next) {
				set(strings.ToLower(next))
			}
		}, OnBlur: func() { text.Set(nil) },
		Style: core.Style{Width: core.Pt(86), Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4, FontFamily: codeFont},
		StyleFunc: func() core.Style {
			return settingsFieldStyle(cx).Merge(core.Style{AriaInvalid: &core.Style{BorderColor: role(cx, "danger")()}})
		},
	})
	return base.RadioGroup{Label: tr.SettingsFileColorColor(), Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}), Children: nodes}
}
