package workbench

import (
	"reflect"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func inspectionProfileDisplayName(tr locales.Messages, d inspectionDraft, id string) string {
	switch id {
	case inspectionProfileDefault:
		return tr.SettingsInspectionDefault()
	case inspectionProfileProject:
		return tr.SettingsInspectionProjectDefault()
	default:
		return inspectionProfileLabel(d, id)
	}
}

func (w *workbench) inspectionsSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	query := core.NewSignal(cx, "")
	expanded := core.NewSignalFunc(cx, []string{}, slices.Equal)
	selected := core.NewSignal(cx, "")
	nodes := core.NewMemoFunc(cx, func() []inspectionNode {
		return inspectionTreeWithOverrides(d.inspections.Get(), w.inspectionSeenCodes.Get(), locales.For(cx))
	}, inspectionNodesEqual)
	nodeMap := core.NewMemoFunc(cx, func() map[string]inspectionNode { return inspectionNodeMap(nodes.Get()) }, nil)
	filtered := core.NewMemoFunc(cx, func() []inspectionNode { return filterInspectionNodes(nodes.Get(), query.Get()) }, inspectionNodesEqual)
	items := core.NewMemoFunc(cx, func() []base.TreeItem { return inspectionTreeItems(filtered.Get()) }, func(a, b []base.TreeItem) bool { return reflect.DeepEqual(a, b) })
	treeRef := new(base.TreeRef)
	cx.Effect(func() {
		focus := d.inspectionFocus.Get()
		if focus == "" {
			return
		}
		path := inspectionNodePath(nodes.Get(), focus)
		if len(path) == 0 {
			return
		}
		key := path[len(path)-1]
		query.Set("")
		expanded.Set(append(slices.Clone(expanded.GetUntracked()), path[:len(path)-1]...))
		selected.Set(key)
		d.inspectionFocus.Set("")
		cx.Post(func() { treeRef.RevealItem(key) })
	})
	active := func() string { return inspectionActiveProfile(d.inspections.Get()) }
	overrides := func() map[string]inspectionOverride { return inspectionActiveOverrides(d.inspections.Get()) }
	selectedNode := func() inspectionNode { return nodeMap.Get()[selected.Get()] }
	setEnabled := func(node inspectionNode, enabled bool) {
		next := d.inspections.Get()
		for _, id := range inspectionNodeIDs(node) {
			next = inspectionSetEnabled(next, active(), id, enabled)
		}
		d.inspections.Set(next)
	}
	nameMode, nameTarget, name := core.NewSignal(cx, ""), core.NewSignal(cx, "ide"), core.NewSignal(cx, "")
	deleteOpen := core.NewSignal(cx, false)
	openName := func(mode, level, initial string) {
		nameTarget.Set(level)
		name.Set(initial)
		nameMode.Set(mode)
	}
	nameError := func() string {
		if strings.TrimSpace(name.Get()) == "" {
			return tr.SettingsInspectionProfileNameRequired()
		}
		ownID := ""
		if nameMode.Get() == "rename" {
			ownID = active()
		}
		if inspectionProfileNameTaken(d.inspections.Get(), name.Get(), nameTarget.Get(), ownID) {
			return tr.SettingsInspectionProfileNameTaken(strings.TrimSpace(name.Get()))
		}
		return ""
	}
	saveName := func() {
		if nameError() != "" {
			return
		}
		next := d.inspections.Get()
		if nameMode.Get() == "rename" {
			next = inspectionRenameProfile(next, active(), name.Get())
		} else {
			next = inspectionCopyProfile(next, active(), name.Get(), nameTarget.Get())
		}
		d.inspections.Set(next)
		nameMode.Set("")
	}
	gear := contextMenuButton(iconButton(cx, "settings.inspections.actions", tr.SettingsInspectionProfileActions, icons.Settings, 24, nil),
		func() []contextMenuItem {
			state, id := d.inspections.Get(), active()
			level := inspectionProfileLevel(id)
			label := inspectionProfileLabel(state, id)
			other, copyLabel := "project", tr.SettingsInspectionCopyToProject()
			if level == "project" {
				other, copyLabel = "ide", tr.SettingsInspectionCopyToIDE()
			}
			items := []contextMenuItem{
				{label: tr.SettingsInspectionDuplicate(), icon: icons.Copy, run: func() {
					openName("copy", level, inspectionCopyProfileName(state, label, level))
				}},
				{label: copyLabel, disabled: other == "project" && d.projectRoot == "", run: func() {
					initial := label
					if inspectionProfileNameTaken(state, initial, other, "") {
						initial = inspectionCopyProfileName(state, label, other)
					}
					openName("copy", other, initial)
				}},
				{label: tr.SettingsInspectionRename(), icon: icons.Edit, disabled: !strings.Contains(id, ":"), run: func() { openName("rename", level, label) }},
				{label: tr.SettingsInspectionRestoreDefaults(), icon: icons.Undo, disabled: len(overrides()) == 0,
					run: func() { d.inspections.Set(inspectionRestoreProfile(d.inspections.Get(), active())) }},
			}
			if strings.Contains(id, ":") {
				items = append(items, contextMenuItem{}, contextMenuItem{label: tr.SettingsInspectionDelete(), icon: icons.Delete, danger: true, run: func() { deleteOpen.Set(true) }})
			}
			return items
		}, core.AlignStart, nil)
	profile := core.Dynamic(func(cx *core.Scope) core.Node {
		state := d.inspections.Get()
		ids := inspectionProfileOptions(state, d.projectRoot != "")
		var labels, details []func() string
		for _, id := range ids {
			labels = append(labels, func() string { return inspectionProfileDisplayName(locales.For(cx), state, id) })
			details = append(details, func() string {
				if inspectionProfileLevel(id) == "project" {
					return tr.SettingsInspectionProject()
				}
				return tr.SettingsInspectionIDE()
			})
		}
		return core.View{Style: core.Style{Width: core.Pt(220), MaxWidth: core.Pct(100), MinWidth: core.Pt(0)}, Children: []core.Node{
			w.welcomeSelect(cx, welcomePicker{id: "settings.inspections.profile", label: tr.SettingsInspectionProfile, options: labels, details: details,
				selected: func() int { return max(0, slices.Index(ids, active())) }, disabled: func() bool { return len(ids) < 2 },
				choose: func(index int) { d.inspections.Set(inspectionChooseProfile(d.inspections.Get(), ids[index])) }}),
		}}
	})
	profileRow := core.View{Style: row.Merge(core.Style{Gap: 12, Wrap: core.Wrap, MinHeight: core.Pt(30), Margin: core.Edges{Bottom: 8}, FlexShrink: core.NoShrink}), Children: []core.Node{
		core.View{Style: row.Merge(core.Style{Gap: 8, MinWidth: core.Pt(0)}), Children: []core.Node{
			core.Text{ContentFunc: settingsLabelWithColon(cx, tr.SettingsInspectionProfile)}, profile, gear,
		}},
		core.Text{TestID: "settings.inspections.storage", ContentFunc: func() string {
			if inspectionProfileLevel(active()) == "project" {
				return tr.SettingsInspectionStoredProject()
			}
			return tr.SettingsInspectionStoredIDE()
		}, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
	}}
	reset := iconButton(cx, "settings.inspections.resetRule", tr.SettingsInspectionResetRule, icons.Refresh, 24, func() {
		if id := selectedNode().ID; id != "" {
			d.inspections.Set(inspectionUpdateOverride(d.inspections.Get(), active(), id, func(override *inspectionOverride) { *override = inspectionOverride{} }))
		}
	})
	reset.Disabled = func() bool { _, ok := overrides()[selectedNode().ID]; return !ok || selectedNode().ID == "" }
	searchRef := new(core.Ref)
	search := core.View{Style: row.Merge(core.Style{Gap: 2, Margin: core.Edges{Bottom: 6}, FlexShrink: core.NoShrink}), Children: []core.Node{
		core.View{Style: row.Merge(core.Style{Height: core.Pt(28), FlexGrow: 1, MinWidth: core.Pt(0), MaxWidth: core.Pt(320),
			Margin: core.Edges{Right: 4}, Padding: core.Symmetric(0, 8), Gap: 4, BorderWidth: 1, CornerRadius: 4}),
			StyleFunc: func() core.Style { return settingsFieldStyle(cx) }, Children: []core.Node{
				icons.View(icons.Search, 14, role(cx, "textMuted")),
				core.Input{TestID: "settings.inspections.search", Ref: searchRef, Role: core.RoleSearchField,
					LabelFunc: tr.SettingsInspectionSearch, PlaceholderFunc: tr.SettingsInspectionSearch, NoAutoCorrect: true,
					Value: query.Get, OnChange: query.Set, Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}},
				core.Show{When: func() bool { return query.Get() != "" }, Then: func(cx *core.Scope) core.Node {
					return iconButton(cx, "settings.inspections.clearSearch", tr.SettingsClearSearch, icons.Close, 20, func() {
						query.Set("")
						searchRef.Focus()
					})
				}},
			}},
		iconButton(cx, "settings.inspections.expandAll", tr.SettingsInspectionExpandAll, icons.ExpandAll, 24, func() {
			expanded.Set(inspectionExpandedForQuery(nil, nodes.Get(), "*"))
		}),
		iconButton(cx, "settings.inspections.collapseAll", tr.SettingsInspectionCollapseAll, icons.CollapseAll, 24, func() { expanded.Set([]string{}) }), reset,
	}}
	treeFocused := core.NewSignal(cx, false)
	tree := core.View{Style: fill, OnFocusIn: func() { treeFocused.Set(true) }, OnFocusOut: func() { treeFocused.Set(false) },
		Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			keyDown := func(e core.KeyEvent) bool {
				if e.Key != "space" {
					// The reference disables tree typeahead while retaining navigation keys.
					return len([]rune(e.Key)) == 1 && !e.Modifiers.Control && !e.Modifiers.Platform && !e.Modifiers.Alt
				}
				if selected.Get() == "" {
					return false
				}
				on, _ := inspectionCheckState(overrides(), selectedNode())
				setEnabled(selectedNode(), !on)
				return true
			}
			view := (base.Tree{TestID: "settings.inspections.tree", Ref: treeRef, Label: tr.SettingsInspections(), Style: fill, EstimatedSize: 24,
				Items: items.Get, ListStyle: core.Style{Padding: core.Symmetric(0, 4)},
				Expanded: func() []string { return inspectionExpandedForQuery(expanded.Get(), filtered.Get(), query.Get()) },
				OnExpandedChange: func(ids []string) {
					if strings.TrimSpace(query.Get()) == "" {
						expanded.Set(ids)
					}
				},
				Selected: func() *string {
					value := selected.Get()
					if value == "" {
						return nil
					}
					return &value
				},
				OnSelectedChange: selected.Set,
				ItemStyle:        core.Style{Height: core.Pt(24), CornerRadius: 4},
				ItemStyleFunc: func() core.Style {
					selection := role(cx, "inactiveRow")()
					if treeFocused.Get() {
						selection = cx.Palette().Selection
					}
					return core.Style{Hover: &core.Style{Background: role(cx, "treeHover")()}, AriaSelected: &core.Style{Background: selection}}
				},
				Empty: core.Text{ContentFunc: tr.SettingsInspectionNothingToShow, Style: core.Style{Padding: core.Symmetric(8, 12)}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				Row: func(cx *core.Scope, cell base.TreeRow) core.Node {
					return core.Dynamic(func(cx *core.Scope) core.Node {
						node := nodeMap.Get()[cell.Entry().ID]
						checked, mixed := inspectionCheckState(overrides(), node)
						checkID := node.ID
						if checkID == "" {
							checkID = node.Key
						}
						check := welcomeCheckbox(cx, "settings.inspections.rule."+checkID, func() string { return tr.SettingsInspectionEnableRule(node.Name) },
							func() bool { on, _ := inspectionCheckState(overrides(), node); return on }, func(value bool) { cell.TakeKeys(); setEnabled(node, value) })
						check.Children = nil
						check.Style.FlexShrink = core.NoShrink
						check.Indeterminate = func() bool { _, mixed := inspectionCheckState(overrides(), node); return mixed }
						indicatorStyle := check.IndicatorStyleFunc
						check.IndicatorStyleFunc = func() core.Style {
							return indicatorStyle().Merge(core.Style{Indeterminate: &core.Style{Background: cx.Palette().Accent, BorderColor: cx.Palette().Accent}})
						}
						check.Indicator = core.Dynamic(func(cx *core.Scope) core.Node {
							checked, mixed := inspectionCheckState(overrides(), node)
							if mixed {
								return icons.View(icons.Minus, 12, role(cx, "accentText"))
							}
							if checked {
								return icons.View(icons.Check, 12, role(cx, "accentText"))
							}
							return nil
						})
						nameStyle := core.Style{FlexGrow: 1, MinWidth: core.Pt(0), TextOverflow: core.EllipsizeTail}
						if node.ID == "" {
							nameStyle.FontWeight = ui.Semibold
						}
						color := role(cx, "strong")
						if !checked && !mixed {
							color = role(cx, "textMuted")
						}
						var level core.Node
						if value := overrides()[node.ID].Severity; node.ID != "" && value != inspectionAsReported {
							level = core.Text{ContentFunc: func() string { return inspectionSeverityLabel(cx, value) }, MaxLines: 1, Style: core.Style{FontSize: labelSize, FlexShrink: core.NoShrink}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
						}
						return core.View{Style: row.Merge(core.Style{Height: core.Pct(100), Gap: 8, Padding: core.Edges{Left: 8 + 16*core.Points(cell.Entry().Depth), Right: 8}}),
							Children: []core.Node{workbenchTreeDisclosure(cx, cell, "settings.inspections.disclosure."+node.Key),
								core.Text{Content: node.Name, MaxLines: 1, Style: nameStyle, StyleFunc: ui.Colored(color)}, level, check}}
					})
				},
			}).Render(cx).(core.View)
			view.OnKeyDown = keyDown
			return view
		})}}
	narrow := core.NewSignal(cx, false)
	split := core.Dynamic(func(cx *core.Scope) core.Node {
		axis := base.Horizontal
		if narrow.Get() {
			axis = base.Vertical
		}
		size := core.NewSignal(cx, core.Points(0))
		part := func(details bool) func() core.Points {
			return func() core.Points {
				ratio := w.inspectionPaneRatio.Get()
				if ratio < .35 || ratio > .65 {
					ratio = .5
				}
				if details {
					ratio = 1 - ratio
				}
				return size.Get() * core.Points(ratio)
			}
		}
		return base.ResizablePanelGroup{TestID: "settings.inspections.split", Axis: axis, Style: fill,
			HandleLabel: tr.SettingsInspectionResizePanes(), HandleStyleFunc: ui.Filled(role(cx, "line")),
			OnLayout: func(bounds core.Bounds) {
				length := bounds.Size.Width
				if axis == base.Vertical {
					length = bounds.Size.Height
				}
				size.Set(length)
			}, OnResize: func(sizes []core.Points) {
				if len(sizes) == 2 && sizes[0]+sizes[1] > 0 {
					w.storeSetting(w.inspectionPaneRatio.Set(float32(sizes[0] / (sizes[0] + sizes[1]))))
				}
			}, Panels: []base.ResizablePanel{
				{TestID: "settings.inspections.treePane", Size: part(false), MinSize: 160, Style: core.Style{BorderWidth: 1, CornerRadius: 4, Padding: core.Symmetric(2, 0), Overflow: core.Hidden},
					StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "border")()} }, Children: []core.Node{tree}},
				{TestID: "settings.inspections.detailsPane", Size: part(true), MinSize: 160, Children: []core.Node{
					w.inspectionDetails(cx, selectedNode, overrides, func(id string, severity inspectionSeverity) {
						d.inspections.Set(inspectionSetSeverity(d.inspections.Get(), active(), id, severity))
					}, func(id, key string, value bool) {
						d.inspections.Set(inspectionSetOption(d.inspections.Get(), active(), id, key, value))
					}),
				}},
			}}
	})
	page := core.View{TestID: "settings.inspections", Style: fill, Children: []core.Node{
		settingsBreadcrumbWithActions(cx, nil, tr.EditorSettings, tr.SettingsInspections),
		core.View{Style: fill.Merge(core.Style{Padding: core.Edges{Top: 6, Left: 20, Right: 20, Bottom: 20}}), Children: []core.Node{
			profileRow, search,
			core.View{Style: fill, OnLayout: func(bounds core.Bounds) { narrow.Set(bounds.Size.Width < 560) }, Children: []core.Node{split}},
		}},
	}}
	return core.Group{page, inspectionProfileNameDialog(cx, nameMode, name, nameError, saveName),
		inspectionProfileDeleteDialog(cx, d, deleteOpen, func() {
			d.inspections.Set(inspectionDeleteProfile(d.inspections.Get(), active()))
			deleteOpen.Set(false)
		})}
}

func (w *workbench) inspectionDetails(cx *core.Scope, node func() inspectionNode, overrides func() map[string]inspectionOverride,
	setSeverity func(string, inspectionSeverity), setOption func(string, string, bool)) core.Node {
	tr := locales.For(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		current := node()
		description := tr.SettingsInspectionSelectRule()
		if current.Key != "" {
			description = current.Description
		}
		children := []core.Node{}
		if current.Key != "" {
			children = append(children, core.Text{TestID: "settings.inspections.detailTitle", Role: core.RoleHeader, Content: current.Name,
				Style: core.Style{FontWeight: ui.Semibold}, StyleFunc: ui.Colored(role(cx, "strong"))})
		}
		text := core.Text{Content: description, Style: core.Style{LineHeight: bodySize * 1.5}}
		if current.ID == "" {
			children = append(children, text)
		} else {
			options := inspectionSeverityOptions()
			var labels []func() string
			for _, severity := range options {
				labels = append(labels, func() string { return inspectionSeverityLabel(cx, severity) })
			}
			disabled := func() bool { return !inspectionCheckEnabled(overrides(), current.ID) }
			fields := []core.Node{core.View{Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}), Children: []core.Node{
				core.Text{ContentFunc: settingsLabelWithColon(cx, tr.SettingsInspectionSeverity)},
				core.View{Style: core.Style{Width: core.Pt(160), MaxWidth: core.Pct(100)}, Children: []core.Node{
					w.welcomeSelect(cx, welcomePicker{id: "settings.inspections.severity", label: tr.SettingsInspectionSeverity, options: labels,
						selected: func() int { return max(0, slices.Index(options, overrides()[current.ID].Severity)) }, disabled: disabled,
						choose: func(index int) { setSeverity(current.ID, options[index]) }}),
				}},
			}}}
			if len(current.Options) > 0 {
				optionFields := []core.Node{core.Text{ContentFunc: tr.SettingsInspectionOptions, StyleFunc: ui.Colored(role(cx, "textMuted"))}}
				for _, option := range current.Options {
					value := func() bool {
						if stored, ok := overrides()[current.ID].Options[option.Key]; ok {
							return stored
						}
						return option.Default
					}
					check := settingsCheckbox(cx, "settings.inspections.option."+option.Key, func() string { return option.Name(locales.For(cx)) }, value,
						func(value bool) { setOption(current.ID, option.Key, value) })
					optionFields = append(optionFields, settingsDependentCheckbox(cx, check, disabled))
				}
				fields = append(fields, core.View{Style: core.Style{Borders: core.Edges{Top: 1}, Padding: core.Edges{Top: 8}, Gap: 6},
					StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} }, Children: optionFields})
			}
			height := core.NewSignal(cx, core.Points(0))
			ratio := core.NewSignal(cx, core.Points(.45))
			children = append(children, core.Dynamic(func(cx *core.Scope) core.Node {
				minimum := height.Get() * .25
				return base.ResizablePanelGroup{TestID: "settings.inspections.ruleSplit", Axis: base.Vertical, Style: fill,
					HandleLabel: tr.SettingsInspectionResizeDescription(), HandleStyleFunc: ui.Filled(role(cx, "line")),
					OnLayout: func(bounds core.Bounds) { height.Set(bounds.Size.Height) },
					OnResize: func(sizes []core.Points) {
						if len(sizes) == 2 && sizes[0]+sizes[1] > 0 {
							ratio.Set(sizes[0] / (sizes[0] + sizes[1]))
						}
					},
					Panels: []base.ResizablePanel{
						{TestID: "settings.inspections.descriptionPane", MinSize: minimum, Size: func() core.Points { return ratio.Get() * height.Get() },
							Children: []core.Node{core.Scroll{Style: fill, Children: []core.Node{
								core.View{Style: core.Style{Padding: core.Edges{Bottom: 8}}, Children: []core.Node{text}},
							}}}},
						{TestID: "settings.inspections.optionsPane", MinSize: minimum, Size: func() core.Points { return (1 - ratio.Get()) * height.Get() },
							Children: []core.Node{core.Scroll{Style: fill, Children: []core.Node{
								core.View{Style: core.Style{Padding: core.Edges{Top: 8}, Gap: 8}, Children: fields},
							}}}},
					}}
			}))
		}
		return core.View{TestID: "settings.inspections.details", LabelFunc: tr.SettingsInspectionDetails,
			Style: fill.Merge(core.Style{Padding: core.All(12), Gap: 8}), Children: children}
	})
}

func inspectionProfileNameDialog(cx *core.Scope, mode, name *core.Signal[string], nameError func() string, save func()) core.Node {
	tr := locales.For(cx)
	close := func() { mode.Set("") }
	dialog := centeredDialog(cx, 380)
	dialog.TestID, dialog.LabelFunc = "settings.inspections.profileDialog", tr.SettingsInspectionProfileDialog
	dialog.Open, dialog.OnCancel = func() bool { return mode.Get() != "" }, close
	ref := new(core.Ref)
	dialog.Children = []core.Node{
		centeredDialogTitle(cx, func() string {
			if mode.Get() == "rename" {
				return tr.SettingsInspectionRenameProfile()
			}
			return tr.SettingsInspectionCopyProfile()
		}, close, nil),
		core.View{Style: core.Style{Padding: core.All(14), Gap: 8}, Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
				core.Text{ContentFunc: settingsLabelWithColon(cx, tr.SettingsInspectionProfileName), Style: core.Style{Width: core.Pt(60), FlexShrink: core.NoShrink}},
				core.Input{TestID: "settings.inspections.profileName", Ref: ref, LabelFunc: tr.SettingsInspectionProfileName, Value: name.Get, OnChange: name.Set,
					OnSubmit: func(string) { save() }, AutoFocus: true, NoAutoCorrect: true, Invalid: func() bool { return nameError() != "" },
					OnFocus: func() { ref.SetSelection(0, len(utf16.Encode([]rune(name.Get())))) },
					Style:   core.Style{FlexGrow: 1, MinWidth: core.Pt(0), Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
					StyleFunc: func() core.Style {
						return settingsFieldStyle(cx).Merge(core.Style{AriaInvalid: &core.Style{BorderColor: role(cx, "danger")()}})
					}},
			}},
			core.Show{When: func() bool { return strings.TrimSpace(name.Get()) != "" && nameError() != "" }, Then: func(cx *core.Scope) core.Node {
				return core.Text{TestID: "settings.inspections.profileNameError", Role: core.RoleStatus, ContentFunc: nameError, Style: core.Style{FontSize: labelSize, Padding: core.Edges{Left: 68}}, StyleFunc: ui.Colored(role(cx, "danger"))}
			}},
		}},
		core.View{Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd, Padding: core.Symmetric(12, 16)}), Children: []core.Node{
			ui.Button{TestID: "settings.inspections.profileCancel", TextFunc: tr.Cancel, Variant: ui.ButtonOutline, Style: core.Style{MinWidth: core.Pt(72), CornerRadius: 4}, OnPress: close},
			ui.Button{TestID: "settings.inspections.profileSave", TextFunc: tr.Ok, Variant: ui.ButtonPrimary, Style: core.Style{MinWidth: core.Pt(72), CornerRadius: 4}, Disabled: func() bool { return nameError() != "" }, OnPress: save},
		}},
	}
	return dialog
}

func inspectionProfileDeleteDialog(cx *core.Scope, d *settingsDialog, open *core.Signal[bool], confirm func()) core.Node {
	tr := locales.For(cx)
	close := func() { open.Set(false) }
	dialog := centeredDialog(cx, 420)
	dialog.TestID, dialog.LabelFunc = "settings.inspections.deleteDialog", tr.SettingsInspectionDeleteProfile
	dialog.Open, dialog.OnCancel = open.Get, close
	dialog.Children = []core.Node{
		centeredDialogTitle(cx, tr.SettingsInspectionDeleteProfile, close, nil),
		core.Text{ContentFunc: func() string {
			return tr.SettingsInspectionDeleteConfirm(inspectionProfileDisplayName(tr, d.inspections.Get(), inspectionActiveProfile(d.inspections.Get())))
		},
			Style: core.Style{Padding: core.Edges{Left: 16, Right: 16, Top: 8, Bottom: 8}}},
		core.View{Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd, Padding: core.Symmetric(12, 16)}), Children: []core.Node{
			ui.Button{TestID: "settings.inspections.deleteCancel", TextFunc: tr.Cancel, Variant: ui.ButtonOutline, Style: core.Style{MinWidth: core.Pt(72), CornerRadius: 4}, OnPress: close},
			ui.Button{TestID: "settings.inspections.deleteConfirm", TextFunc: tr.SettingsInspectionDelete, Variant: ui.ButtonDanger, Style: core.Style{MinWidth: core.Pt(72), CornerRadius: 4}, OnPress: confirm},
		}},
	}
	return dialog
}
