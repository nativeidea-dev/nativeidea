package workbench

import (
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type runChooserMode uint8

const (
	runChooserClosed runChooserMode = iota
	runChooserSelect
	runChooserRun
	runChooserDebug
)

const currentRunFileRow = "current-file"
const editRunConfigsRow = "edit-configurations"

type runChooserRow struct {
	id, label string
	config    *goRunConfig
	section   bool
}

func (w *workbench) runConfigShortcut(mac, other string) string {
	if w.cx.Env().OS() == core.OSMacOS {
		return mac
	}
	return other
}

func goConfigIcon() glyph { return icons.File("main.go") }

func (w *workbench) toggleRunChooser(mode runChooserMode) {
	if w.runChooser.Get() != runChooserClosed {
		mode = runChooserClosed
	}
	w.contextMenu.close(false)
	w.runChooser.Set(mode)
}

func (w *workbench) runConfigChooser(cx *core.Scope) core.Node {
	cx.Effect(func() {
		if w.openDialog.Get() != "" || w.project.Get() == nil {
			w.runChooser.Set(runChooserClosed)
		}
	})
	return core.Show{When: func() bool { return w.runChooser.Get() != runChooserClosed && w.project.Get() != nil },
		Then: func(cx *core.Scope) core.Node { return w.runChooserPopup(cx, w.project.Get()) }}
}

func runConfigGroupInfo(tr locales.Messages, config goRunConfig) (groupID, label string, icon glyph) {
	if config.TypeID == "" {
		return runConfigGroup, tr.GoBuildConfiguration(), goConfigIcon()
	}
	return "group:" + config.TypeID, runConfigTypeLabel(tr, config.TypeID), runConfigTypeIcon(config.TypeID)
}

func runConfigGroupIcon(groupID string) glyph {
	typeID, ok := strings.CutPrefix(groupID, "group:")
	if !ok || typeID == "" || typeID == "go" {
		return goConfigIcon()
	}
	return runConfigTypeIcon(typeID)
}

func runChooserRows(tr locales.Messages, configs projectRunConfigs, query string) []runChooserRow {
	var rows []runChooserRow
	matching := func(label string) bool {
		return len(base.FilterCommands([]base.CommandItem{{ID: label, Label: label}}, query)) != 0
	}
	seen := make(map[string]bool)
	group := func(id, label string, values []goRunConfig) {
		start := len(rows)
		for _, config := range values {
			if seen[config.ID] || !matching(config.Name) {
				continue
			}
			seen[config.ID] = true
			rows = append(rows, runChooserRow{id: config.ID, label: config.Name, config: &config})
		}
		if len(rows) != start {
			rows = slices.Insert(rows, start, runChooserRow{id: id, label: label, section: true})
		}
	}
	var pinned, recent []goRunConfig
	for _, config := range configs.Items {
		if config.Pinned {
			pinned = append(pinned, config)
		}
	}
	for _, id := range configs.Recent {
		if i := slices.IndexFunc(configs.Items, func(c goRunConfig) bool { return c.ID == id }); i >= 0 {
			recent = append(recent, configs.Items[i])
		}
	}
	group("group:pinned", tr.RunPinnedConfigurations(), pinned)
	group("group:recent", tr.RunRecentConfigurations(), recent)
	var groupOrder []string
	groupLabels := make(map[string]string)
	groupItems := make(map[string][]goRunConfig)
	for _, config := range configs.Items {
		gid, glabel, _ := runConfigGroupInfo(tr, config)
		if _, exists := groupItems[gid]; !exists {
			groupOrder = append(groupOrder, gid)
			groupLabels[gid] = glabel
		}
		groupItems[gid] = append(groupItems[gid], config)
	}
	for _, gid := range groupOrder {
		group(gid, groupLabels[gid], groupItems[gid])
	}
	if matching(tr.RunCurrentFile()) || matching("Current File") {
		if len(rows) > 0 {
			rows = append(rows, runChooserRow{id: "separator:current", section: true})
		}
		rows = append(rows, runChooserRow{id: currentRunFileRow, label: tr.RunCurrentFile()})
	}
	if len(rows) > 0 {
		rows = append(rows, runChooserRow{id: "separator:edit", section: true})
	}
	return append(rows, runChooserRow{id: editRunConfigsRow, label: tr.EditRunConfigurations()})
}

func (w *workbench) chooseRunConfig(tree *projectTree, id string) bool {
	if w.project.Get() != tree {
		return false
	}
	configs := w.runConfigs(tree)
	if id == currentRunFileRow {
		configs.CurrentFile = true
	} else {
		i := slices.IndexFunc(configs.Items, func(c goRunConfig) bool { return c.ID == id })
		if i < 0 {
			return false
		}
		configs.Selected, configs.CurrentFile = i, false
	}
	w.storeRunConfigs(tree, configs)
	return true
}

func (w *workbench) runChooserPopup(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	mode := w.runChooser.GetUntracked()
	query := core.NewSignal(cx, "")
	composing := core.NewSignal(cx, false)
	input := new(core.Ref)
	invoker := core.FocusedRef(cx)
	active := core.NewSignal(cx, currentRunFileRow)
	initial := w.runConfigs(tree)
	if !initial.CurrentFile && initial.Selected >= 0 {
		active.Set(initial.Items[initial.Selected].ID)
	}
	rows := core.NewMemoFunc(cx, func() []runChooserRow {
		return runChooserRows(tr, w.runConfigs(tree), strings.TrimSpace(query.Get()))
	}, nil)
	activeRow := func() runChooserRow {
		for _, item := range rows.Get() {
			if item.id == active.Get() {
				return item
			}
		}
		for _, item := range rows.Get() {
			if !item.section {
				return item
			}
		}
		return runChooserRow{}
	}
	anchor := tree.ensureRunChooserAnchor()
	focus := func() {
		if mode == runChooserSelect && anchor != nil {
			anchor.Focus()
		} else if invoker != nil {
			invoker.Focus()
		}
	}
	closePicker := func(restore bool) {
		w.runChooser.Set(runChooserClosed)
		if restore {
			w.cx.Post(focus)
		}
	}
	edit := func(id string) {
		closePicker(false)
		w.showRunConfigFor(id, anchor)
	}
	activate := func(item runChooserRow, executor runChooserMode) {
		if item.id == editRunConfigsRow {
			edit("")
			return
		}
		if composing.Get() || item.section || !w.chooseRunConfig(tree, item.id) {
			return
		}
		closePicker(executor == runChooserSelect)
		switch executor {
		case runChooserRun:
			w.runAction(goRunID)
		case runChooserDebug:
			w.runAction(debugGoID)
		}
	}
	indexes := func() []runChooserRow {
		return slices.DeleteFunc(slices.Clone(rows.Get()), func(item runChooserRow) bool { return item.section })
	}
	step := func(delta int) {
		items := indexes()
		if len(items) != 0 {
			at := slices.IndexFunc(items, func(item runChooserRow) bool { return item.id == activeRow().id })
			active.Set(items[(max(at, 0)+delta+len(items))%len(items)].id)
		}
	}
	cx.Effect(func() {
		if composing.Get() {
			return
		}
		repeat := core.KeyOptions{When: core.KeyAlways, Repeat: true}
		cx.OnKeyWith("up", repeat, func() { step(-1) })
		cx.OnKeyWith("down", repeat, func() { step(1) })
		cx.OnKeyWith("home", repeat, func() { active.Set(indexes()[0].id) })
		cx.OnKeyWith("end", repeat, func() { items := indexes(); active.Set(items[len(items)-1].id) })
		key := core.KeyOptions{When: core.KeyAlways}
		cx.OnKeyWith("escape", key, func() { core.TriggerBack(cx) })
		cx.OnKeyWith("enter", key, func() { activate(activeRow(), mode) })
		cx.OnKeyWith("shift+enter", key, func() {
			executor := runChooserDebug
			if mode == runChooserDebug {
				executor = runChooserRun
			}
			activate(activeRow(), executor)
		})
		for _, shortcut := range []string{"alt+enter", "mod+enter"} {
			cx.OnKeyWith(shortcut, key, func() { activate(activeRow(), runChooserRun) })
		}
		cx.OnKeyWith("f4", key, func() {
			item := activeRow()
			if item.config != nil {
				edit(item.id)
			}
		})
		if mode != runChooserSelect && query.Get() == "" {
			ordinal := 0
			for _, item := range indexes() {
				if item.config != nil && ordinal < 9 {
					ordinal++
					cx.OnKeyWith(strconv.Itoa(ordinal), key, func() { activate(item, mode) })
				}
			}
		}
	})
	cx.Post(input.Focus)

	overlay := core.Overlay{TestID: "run-chooser", Role: core.RoleDialog, LabelFunc: tr.RunDebugConfigurations,
		Anchor: anchor, Placement: core.PlaceBottom, Align: core.AlignEnd, Offset: 3, Margin: 8, HoldToRoom: true,
		OnCancel: func() {
			if !composing.Get() {
				closePicker(true)
			}
		},
		OnPressOutside: func(core.Point) { closePicker(false) },
		Style:          core.Style{Padding: core.Edges{Bottom: 4}, Overflow: core.Hidden},
		StyleFunc: func() core.Style {
			font := w.textStyle(bodySize)
			width := core.Points(310)
			for _, c := range w.runConfigs(tree).Items {
				width = max(width, core.Points(cx.MeasureText(c.Name, core.Font{Family: font.FontFamily, Size: font.FontSize}).Width)+160)
			}
			width = min(width, 500, max(0, cx.Env().Window().Width-16))
			return welcomeMenuSurface(cx).Merge(font).Merge(core.Style{Width: core.Pt(width), CornerRadius: 8})
		}}
	hasAnchorBounds := false
	if anchor != nil {
		_, hasAnchorBounds = anchor.Bounds()
	}
	if !hasAnchorBounds {
		overlay.Anchor = nil
		overlay.Align = core.AlignStart
		overlay.AnchorBounds = func() core.Bounds {
			return core.Bounds{Origin: core.Point{X: max(8, cx.Env().Window().Width/2-155), Y: w.metrics().header}}
		}
	}
	if mode != runChooserSelect {
		caption := tr.Run
		if mode == runChooserDebug {
			caption = tr.Debug
		}
		overlay.Children = append(overlay.Children, core.Text{ContentFunc: caption,
			Style:     core.Style{Padding: core.Edges{Left: 10, Top: 6}, FontWeight: ui.Medium},
			StyleFunc: ui.Colored(role(cx, "secondary"))})
	}
	listboxRef := new(core.Ref)
	optionRefs := newActiveRefTracker(cx)
	overlay.Children = append(overlay.Children,
		core.View{Style: row.Merge(core.Style{Padding: core.Symmetric(6, 12), Gap: 8, Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
			StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "popupBorder")()} },
			Children: []core.Node{icons.View(icons.Search, 16, role(cx, "textMuted")),
				core.Input{TestID: "run-chooser.search", Ref: input, Role: core.RoleSearchField, LabelFunc: tr.SearchRunConfigurations,
					Controls:             []*core.Ref{listboxRef},
					ActiveDescendantFunc: func() *core.Ref { return optionRefs.ref(activeRow().id) },
					PlaceholderFunc:      tr.SearchRunConfigurations, Value: query.Get, AutoFocus: true,
					OnChange:            func(value string) { query.Set(value); active.Set("") },
					OnCompositionChange: func(e core.Composition) { composing.Set(e.Composing) },
					NoAutoCorrect:       true, SubmitBehavior: core.SubmitBehaviorSubmit, OnSubmit: func(string) { activate(activeRow(), mode) },
					Style: fill.Merge(core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 2)}),
					StyleFunc: func() core.Style {
						return w.textStyle(bodySize).Merge(core.Style{Color: role(cx, "strong")(), PlaceholderColor: role(cx, "textMuted")()})
					}}}},
		core.Scroll{Ref: listboxRef, TestID: "run-chooser.list", Role: core.RoleListbox, LabelFunc: tr.RunConfigurations,
			Style:     core.Style{MinHeight: core.Pt(0), FlexShrink: core.Shrink(1)},
			StyleFunc: func() core.Style { return core.Style{MaxHeight: core.Pt(14 * w.metrics().row)} },
			Children: []core.Node{core.Each(rows.Get, func(r runChooserRow) string { return r.id },
				func(cx *core.Scope, item func() runChooserRow, _ func() int) core.Node {
					if item().section {
						if item().label == "" {
							return core.View{Style: core.Style{Height: core.Pt(9), JustifyContent: core.JustifyCenter,
								Padding: core.Symmetric(0, 10)}, Children: []core.Node{core.View{Style: core.Style{Height: core.Pt(1)},
								StyleFunc: ui.Filled(role(cx, "popupBorder"))}}}
						}
						return core.Text{ContentFunc: func() string { return item().label },
							Style:     core.Style{Height: core.Pt(w.metrics().row), Padding: core.Edges{Top: 4, Left: 12}, FontSize: labelSize},
							StyleFunc: ui.Colored(role(cx, "textMuted"))}
					}
					return w.runChooserOption(cx, tree, item, func() bool { return activeRow().id == item().id },
						func() { active.Set(item().id) }, func(executor runChooserMode) { activate(item(), executor) }, mode, edit, optionRefs)
				})}},
	)
	if mode != runChooserSelect {
		hint := tr.RunChooserRunHint
		if mode == runChooserDebug {
			hint = tr.RunChooserDebugHint
		}
		overlay.Children = append(overlay.Children, core.Text{ContentFunc: hint,
			Style:     core.Style{Padding: core.Edges{Left: 10, Right: 10, Top: 4}, FontSize: labelSize, FlexShrink: core.NoShrink},
			StyleFunc: ui.Colored(role(cx, "textMuted"))})
	}
	return overlay
}

func (w *workbench) runChooserOption(cx *core.Scope, tree *projectTree, item func() runChooserRow, highlighted func() bool,
	hover func(), activate func(runChooserMode), mode runChooserMode, edit func(string), optionRefs *activeRefTracker) core.Node {
	tr := locales.For(cx)
	ref := new(core.Ref)
	optionRefs.bind(cx, func() string { return item().id }, ref)
	cx.Effect(func() {
		if highlighted() {
			cx.Post(func() { ref.Reveal(core.RevealOptions{Vertical: core.ScrollAlignNearest}) })
		}
	})
	label := func() string { return item().label }
	icon := goConfigIcon()
	if config := item().config; config != nil {
		icon = runConfigGlyph(*config)
	}
	id := "run-chooser.config"
	if item().id == editRunConfigsRow {
		icon, id = icons.Edit, "run-chooser.edit"
	} else if item().id == currentRunFileRow {
		icon, id = icons.File(""), "run-chooser.current"
	}
	iconColor := role(cx, "textMuted")
	if item().config != nil {
		iconColor = nil
	}
	button := core.View{TestID: id, Role: core.RoleOption, Ref: ref, NoFocus: true, LabelFunc: label,
		Selected: highlighted, OnMouseEnter: func(core.MouseEvent) { hover() },
		OnPress: func(e core.PressEvent) {
			executor := mode
			if e.Modifiers.Shift {
				if mode == runChooserDebug {
					executor = runChooserRun
				} else {
					executor = runChooserDebug
				}
			}
			activate(executor)
		},
		Style: row.Merge(core.Style{Height: core.Pt(w.metrics().row), Padding: core.Symmetric(0, 6), Margin: core.Symmetric(0, 6), Gap: 6, CornerRadius: 5}),
		StyleFunc: func() core.Style {
			if highlighted() {
				return core.Style{Background: cx.Palette().Selection}
			}
			return core.Style{}
		}, Children: []core.Node{icons.View(icon, 13, iconColor),
			core.Text{ContentFunc: label, MaxLines: 1, Style: fill, StyleFunc: func() core.Style {
				style := w.textStyle(bodySize)
				configs := w.runConfigs(tree)
				if configs.CurrentFile && item().id == currentRunFileRow ||
					!configs.CurrentFile && configs.Selected >= 0 && configs.Items[configs.Selected].ID == item().id {
					style.FontWeight = ui.Medium
				} else if item().id == editRunConfigsRow {
					style.Color = role(cx, "secondary")()
				}
				return style
			}}}}
	if item().id == editRunConfigsRow {
		button.Children = append(button.Children, core.Text{ContentFunc: func() string {
			if key := w.primaryShortcut(w.actions.byID(goConfigureID)); key != "" {
				return cx.KeyLabel(key)
			}
			return ""
		}, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))})
	}
	if item().config != nil {
		button.Children = append(button.Children, core.Show{When: func() bool { return isTestRunConfig(*item().config) },
			Then: func(cx *core.Scope) core.Node {
				return core.Text{ContentFunc: tr.RunTestBadge, Style: core.Style{FontSize: tinySize, CornerRadius: 4,
					Height: core.Pt(16), Padding: core.Symmetric(0, 5)}, StyleFunc: func() core.Style {
					return core.Style{Background: role(cx, "inactiveRow")(), Color: role(cx, "textMuted")()}
				}}
			}},
			core.Show{When: highlighted, Then: func(cx *core.Scope) core.Node {
				action := func(id string, label func(string) string, icon glyph, size core.Points, mode runChooserMode) base.Button {
					b := iconButton(cx, id, func() string { return label(item().label) }, icon, 20, func() { activate(mode) })
					b.NoFocus = true
					b.Disabled = func() bool { return !tree.trusted.Get() }
					b.Children = []core.Node{icons.View(icon, size, ui.Inherited)}
					return b
				}
				more := iconButton(cx, "run-chooser.more", tr.WelcomeMoreActions, icons.MoreVertical, 20, nil)
				more.NoFocus = true
				return core.View{Style: row, Children: []core.Node{
					action("run-chooser.run", tr.RunNamedConfiguration, icons.Run, 11, runChooserRun),
					action("run-chooser.debug", tr.DebugNamedConfiguration, icons.Debug, 13, runChooserDebug),
					popupButton(more, func() []desktop.MenuItem {
						pin := tr.PinTab()
						if item().config.Pinned {
							pin = tr.UnpinTab()
						}
						return []desktop.MenuItem{
							{Label: tr.Run(), Disabled: !tree.trusted.Get(), OnSelect: func() { activate(runChooserRun) }},
							{Label: tr.Debug(), Disabled: !tree.trusted.Get(), OnSelect: func() { activate(runChooserDebug) }},
							{Label: tr.EditRunConfigurations(), Shortcut: "f4", OnSelect: func() { edit(item().id) }},
							{Separator: true},
							{Label: pin, OnSelect: func() {
								configs := w.runConfigs(tree)
								i := slices.IndexFunc(configs.Items, func(c goRunConfig) bool { return c.ID == item().id })
								if i >= 0 {
									configs.Items[i].Pinned = !configs.Items[i].Pinned
									w.storeRunConfigs(tree, configs)
								}
							}},
						}
					}),
				}}
			}})
	}
	return button
}
