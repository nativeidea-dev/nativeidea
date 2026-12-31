package workbench

import (
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/toast"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const keymapSettingsPage = "keymap"

func (w *workbench) keymapSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	draft := d.keymap
	macOS := cx.Env().OS() == core.OSMacOS
	query := core.NewSignal(cx, "")
	selected := core.NewSignal(cx, "")
	assign := core.NewSignal(cx, "")
	recordMouse := core.NewSignal(cx, false)
	byShortcut := core.NewSignal(cx, false)
	shortcut := core.NewSignal(cx, "")
	nameMode := core.NewSignal(cx, "")
	name := core.NewSignal(cx, "")
	deleteOpen := core.NewSignal(cx, false)
	importResult := core.NewSignal(cx, "")
	toaster := ui.NewToaster(cx)
	menu := newPopupMenu(cx)
	popupMenuKey.Provide(cx, menu)
	tree := new(base.TreeRef)
	rowRefs := make(map[string]*core.Ref)
	customProfiles := core.NewMemoFunc(cx, func() map[string]keymapCustomProfile {
		return keymapCustomProfiles(draft.Get())
	}, func(a, b map[string]keymapCustomProfile) bool { return reflect.DeepEqual(a, b) })
	w.externalTools.Get()
	baseTree := buildKeymapTree(w.actions, nil, tr, "", "", macOS)
	groups := expandedSettingsSections(baseTree)
	items := core.NewMemoFunc(cx, func() []base.TreeItem {
		w.externalTools.Get()
		q := query.Get()
		filter := ""
		if byShortcut.Get() {
			filter = shortcut.Get()
		}
		if strings.TrimSpace(q) == "" && filter == "" {
			return baseTree
		}
		return buildKeymapTree(w.actions, draft.Get(), tr, q, filter, macOS)
	}, nil).Get
	filtering := func() bool { return strings.TrimSpace(query.Get()) != "" || byShortcut.Get() && shortcut.Get() != "" }
	if settingsQuery := settingsQueryValue.Use(cx); settingsQuery != nil {
		cx.Effect(func() {
			value := strings.TrimSpace(settingsQuery())
			switch {
			case value == "", strings.EqualFold(value, tr.WelcomeKeymap()):
				query.Set("")
			case w.actions.matchesKeymapSearch(tr, value):
				query.Set(value)
			}
		})
	}
	selectedID := func() *string { id := selected.Get(); return &id }
	canChange := func() bool { return selected.Get() != "" && !strings.HasPrefix(selected.Get(), "group:") }
	modified := func(id string) bool {
		profile := selectedKeymapProfileWithCustom(draft.Get(), customProfiles.Get(), macOS)
		if custom, ok := customProfiles.Get()[profile]; ok {
			_, changed := custom.Overrides[id]
			_, aliasChanged := custom.Overrides[keymapActionAliases[id]]
			return changed || aliasChanged
		}
		_, changed := draft.Get()[id]
		return changed
	}
	actionMenu := func(id string) []desktop.MenuItem {
		action := w.actions.byID(id)
		items := []desktop.MenuItem{
			{Label: tr.KeymapAssign(), Icon: desktop.MenuIcon{SVG: icons.Keyboard.SVG(cx.Dark(), 14)}, Disabled: action.mouseSelection, OnSelect: func() { recordMouse.Set(false); assign.Set(id) }},
			{Label: tr.KeymapAddMouse(), OnSelect: func() { recordMouse.Set(true); assign.Set(id) }},
			{Separator: true},
		}
		bindings := action.shortcutsWithProfiles(draft.Get(), customProfiles.Get(), macOS)
		if len(bindings) == 0 {
			items = append(items, desktop.MenuItem{Label: tr.KeymapRemove(), Disabled: true})
		}
		for _, binding := range bindings {
			items = append(items, desktop.MenuItem{Label: tr.KeymapRemoveBinding(formatKeymapBinding(cx, binding)),
				Icon: desktop.MenuIcon{SVG: icons.Minus.SVG(cx.Dark(), 14)}, OnSelect: func() {
					draft.Set(action.removeKeymapBinding(draft.Get(), binding, macOS))
				}})
		}
		return append(items, desktop.MenuItem{Separator: true}, desktop.MenuItem{Label: tr.KeymapReset(),
			Icon: desktop.MenuIcon{SVG: icons.Undo.SVG(cx.Dark(), 14)}, Disabled: !modified(id), OnSelect: func() {
				profile := selectedKeymapProfileWithCustom(draft.Get(), customProfiles.Get(), macOS)
				draft.Set(updateKeymapOverride(draft.Get(), profile, id, nil, true))
			}})
	}
	expanded := core.NewSignalFunc(cx, slices.Clone(groups), slices.Equal)
	add := iconButton(cx, "settings.keymap.add", tr.KeymapAssign, icons.Plus, 24, func() {
		if canChange() && !w.actions.byID(selected.Get()).mouseSelection {
			recordMouse.Set(false)
			assign.Set(selected.Get())
		}
	})
	add.Disabled = func() bool { return !canChange() || w.actions.byID(selected.Get()).mouseSelection }
	buttons := core.View{Style: row.Merge(core.Style{Gap: 4, FlexShrink: core.NoShrink}), Children: []core.Node{
		iconButton(cx, "settings.keymap.expandAll", tr.KeymapExpandAll, icons.ExpandAll, 24, func() { expanded.Set(slices.Clone(groups)) }),
		iconButton(cx, "settings.keymap.collapseAll", tr.KeymapCollapseAll, icons.CollapseAll, 24, func() { expanded.Set(nil) }),
		add,
	}}
	selectProfile := func(id string) { draft.Set(switchKeymapProfile(draft.Get(), id, w.actions, macOS)) }
	hasAction := func(id string) bool {
		return slices.ContainsFunc(w.actions, func(a workbenchAction) bool { return a.id == id })
	}
	modifiedCount := func() int {
		profile := selectedKeymapProfileWithCustom(draft.Get(), customProfiles.Get(), macOS)
		if custom, ok := customProfiles.Get()[profile]; ok {
			count := 0
			for key := range custom.Overrides {
				if hasAction(key) {
					count++
				}
			}
			return count
		}
		count := 0
		for key := range draft.Get() {
			if key != keymapProfileSetting && key != keymapCustomProfilesSetting && hasAction(key) {
				count++
			}
		}
		return count
	}
	profileOptions := func() []ui.Option[string] {
		return keymapProfileOptions(tr, macOS, customProfiles.Get())
	}
	openNameDialog := func(mode, initial string) {
		name.Set(initial)
		nameMode.Set(mode)
	}
	nameError := func() string {
		candidate := strings.TrimSpace(name.Get())
		if candidate == "" {
			return ""
		}
		ownID := ""
		if nameMode.Get() == "rename" {
			ownID = selectedKeymapProfileWithCustom(draft.Get(), customProfiles.Get(), macOS)
		}
		if keymapCustomNameExists(candidate, customProfiles.Get(), ownID, keymapBuiltInNames(tr, macOS)) {
			return tr.KeymapNameExists(candidate)
		}
		return ""
	}
	canSaveName := func() bool { return strings.TrimSpace(name.Get()) != "" && nameError() == "" }
	saveName := func() {
		if !canSaveName() {
			return
		}
		if nameMode.Get() == "duplicate" {
			next, _ := duplicateKeymapProfile(draft.Get(), macOS, name.Get())
			draft.Set(next)
		} else {
			profile := selectedKeymapProfileWithCustom(draft.Get(), customProfiles.Get(), macOS)
			draft.Set(renameKeymapProfile(draft.Get(), profile, name.Get()))
		}
		nameMode.Set("")
	}
	deleteSelectedProfile := func() {
		profile := selectedKeymapProfileWithCustom(draft.Get(), customProfiles.Get(), macOS)
		draft.Set(deleteKeymapProfile(draft.Get(), profile, macOS))
		deleteOpen.Set(false)
	}
	importKeymap := func() {
		if w.settings != d {
			return
		}
		d.keymapImportGeneration++
		generation := d.keymapImportGeneration
		cx.PickFiles(core.PickFilesOptions{Title: tr.KeymapImportTitle(), Button: tr.KeymapImportButton(), Types: []string{".xml"}, TypesName: tr.KeymapImportFileType()},
			func(files []core.File, err error) {
				if err != nil {
					w.cx.Post(func() {
						if w.settings == d && d.keymapImportGeneration == generation {
							importResult.Set(tr.KeymapImportFailed(w.reason(err)))
						}
					})
					return
				}
				if len(files) == 0 || w.settings != d {
					return
				}
				file := files[0]
				go func() {
					data, readErr := readIdeaKeymapFile(file)
					var imported importedIdeaKeymap
					if readErr == nil {
						available := make(map[string]struct{}, len(w.actions))
						for _, action := range w.actions {
							available[action.id] = struct{}{}
						}
						imported, readErr = parseIdeaKeymap(data, available, macOS)
					}
					w.cx.Post(func() {
						if w.settings != d || generation != d.keymapImportGeneration {
							return
						}
						if readErr != nil {
							importResult.Set(tr.KeymapImportFailed(w.reason(readErr)))
							return
						}
						next, _, importedName := importedKeymapProfile(draft.Get(), imported, keymapBuiltInNames(tr, macOS))
						draft.Set(next)
						profiles := keymapCustomProfiles(next)
						profile := selectedKeymapProfileWithCustom(next, profiles, macOS)
						parentName := keymapProfileName(profiles[profile].Parent, profiles, tr, macOS)
						message := tr.KeymapImportResult(importedName, parentName, strconv.Itoa(imported.Applied))
						if len(imported.UnknownActions) > 0 {
							message += "\n" + tr.KeymapImportUnavailable(strconv.Itoa(len(imported.UnknownActions)), strings.Join(imported.UnknownActions, ", "))
						}
						if imported.Skipped > 0 {
							message += "\n" + tr.KeymapImportSkipped(strconv.Itoa(imported.Skipped))
						}
						importResult.Set(message)
					})
				}()
			})
	}
	exportKeymap := func() {
		if w.settings != d {
			return
		}
		settings := draft.Get()
		profiles := customProfiles.Get()
		profile := selectedKeymapProfileWithCustom(settings, profiles, macOS)
		name := keymapProfileName(profile, profiles, tr, macOS)
		basedOn := profile
		if custom, ok := profiles[profile]; ok {
			basedOn = custom.Parent
		}
		data, err := exportIdeaKeymapJSON(name, basedOn, w.actions, settings, profiles, macOS)
		if err != nil {
			toaster.Show(ui.ToastContent{ID: "keymap.export", Type: ui.ToastError, Title: tr.KeymapExportErrorTitle(), Description: w.reason(err)})
			return
		}
		cx.SaveFile(core.SaveOptions{Name: keymapExportFilename(name), MIME: "application/json", Data: data},
			func(saved bool, path string, saveErr error) {
				w.cx.Post(func() {
					if w.settings != d {
						return
					}
					if saveErr != nil {
						toaster.Show(ui.ToastContent{ID: "keymap.export", Type: ui.ToastError, Title: tr.KeymapExportErrorTitle(), Description: w.reason(saveErr)})
					} else if saved {
						toaster.Show(ui.ToastContent{ID: "keymap.export", Type: ui.ToastInfo, Title: tr.KeymapExportTitle(), Description: path})
					}
				})
			})
	}
	profileMenu := func() []desktop.MenuItem {
		profiles := customProfiles.Get()
		profile := selectedKeymapProfileWithCustom(draft.Get(), profiles, macOS)
		_, custom := profiles[profile]
		items := []desktop.MenuItem{
			{Label: tr.KeymapDuplicate(), Icon: desktop.MenuIcon{SVG: icons.Copy.SVG(cx.Dark(), 14)}, OnSelect: func() {
				openNameDialog("duplicate", keymapCopyName(profile, profiles, tr, macOS))
			}},
			{Label: tr.KeymapImportIdea(), OnSelect: importKeymap},
			{Label: tr.KeymapExportJSON(), OnSelect: exportKeymap},
			{Label: tr.KeymapRename(), Icon: desktop.MenuIcon{SVG: icons.Edit.SVG(cx.Dark(), 14)}, Disabled: !custom, OnSelect: func() {
				openNameDialog("rename", profiles[profile].Name)
			}},
			{Label: tr.KeymapRestoreDefaults(), Icon: desktop.MenuIcon{SVG: icons.Undo.SVG(cx.Dark(), 14)},
				Disabled: !keymapProfileModified(draft.Get(), profile), OnSelect: func() {
					draft.Set(resetKeymapProfile(draft.Get(), macOS))
				}},
		}
		if custom {
			items = append(items, desktop.MenuItem{Separator: true},
				desktop.MenuItem{Label: tr.KeymapDelete(), Icon: desktop.MenuIcon{SVG: icons.Delete.SVG(cx.Dark(), 14)}, OnSelect: func() {
					deleteOpen.Set(true)
				}})
		}
		return items
	}
	return core.Group{core.View{TestID: "settings.keymap", Style: fill, Children: []core.Node{
		settingsBreadcrumb(cx, tr.WelcomeKeymap),
		core.View{Style: fill.Merge(core.Style{Gap: 8, Padding: core.Edges{Left: 20, Right: 20, Bottom: 16}}), Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap, JustifyContent: core.JustifySpaceBetween}), Children: []core.Node{
				core.View{Style: row.Merge(core.Style{Gap: 8, Width: core.Pt(328), FlexShrink: core.Shrink(1)}), Children: []core.Node{
					core.Text{ContentFunc: tr.KeymapLabel, Style: core.Style{FlexShrink: core.NoShrink}},
					ui.Select[string]{TestID: "settings.keymap.profile", LabelFunc: tr.WelcomeKeymap, OptionsFunc: profileOptions,
						Value: func() string { return selectedKeymapProfileWithCustom(draft.Get(), customProfiles.Get(), macOS) }, OnChange: selectProfile,
						Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Height: core.Pt(28)}},
					popupButton(iconButton(cx, "settings.keymap.schemeMenu", tr.KeymapSchemeActions, icons.Settings, 24, func() {}), profileMenu),
				}},
				core.Show{When: func() bool { return modifiedCount() > 0 }, Then: func(cx *core.Scope) core.Node {
					return core.Text{TestID: "settings.keymap.modifiedCount", ContentFunc: func() string {
						if modifiedCount() == 1 {
							return tr.KeymapModifiedAction()
						}
						return tr.KeymapModifiedActions(strconv.Itoa(modifiedCount()))
					}, Style: core.Style{FontSize: 12, Color: core.ColorTextMuted}}
				}},
			}},
			core.View{Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap, JustifyContent: core.JustifySpaceBetween}), Children: []core.Node{
				buttons,
				core.View{Style: row.Merge(core.Style{Gap: 4, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(180), MaxWidth: core.Pt(392)}), Children: []core.Node{
					core.Dynamic(func(cx *core.Scope) core.Node {
						if byShortcut.Get() {
							ref := new(core.Ref)
							cx.Post(ref.Focus)
							field := keymapStrokeField(cx, "settings.keymap.filterStroke", tr.KeymapFindByShortcut, tr.KeymapFilterPlaceholder, shortcut, ref)
							field.Style = field.Style.Merge(core.Style{BorderWidth: 0, FlexGrow: 1, MinWidth: core.Pt(0), Padding: core.Edges{}})
							clear := iconButton(cx, "settings.keymap.clearShortcut", tr.KeymapClear, icons.Close, 20, func() { shortcut.Set(""); ref.Focus() })
							return core.View{Style: row.Merge(core.Style{FlexGrow: 1, MinWidth: core.Pt(0), Height: core.Pt(28), Gap: 4, Padding: core.Edges{Left: 8, Right: 4}, BorderWidth: 1, CornerRadius: 4}),
								StyleFunc: func() core.Style {
									style := settingsFieldStyle(cx)
									style.FocusWithin = &core.Style{BorderColor: role(cx, "accent")()}
									return style
								},
								Children: []core.Node{icons.View(icons.Keyboard, 14, role(cx, "textMuted")), field,
									core.Show{When: func() bool { return shortcut.Get() != "" }, Then: func(*core.Scope) core.Node { return clear }}}}
						}
						return core.View{Style: row.Merge(core.Style{FlexGrow: 1, MinWidth: core.Pt(0), Height: core.Pt(28), Gap: 4, Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4}),
							StyleFunc: func() core.Style { return settingsFieldStyle(cx) }, Children: []core.Node{
								icons.View(icons.Search, 14, role(cx, "textMuted")),
								core.Input{TestID: "settings.keymap.search", Role: core.RoleSearchField, LabelFunc: tr.KeymapSearch, PlaceholderFunc: tr.KeymapSearch,
									NoAutoCorrect: true, Value: query.Get, OnChange: query.Set, Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}},
							}}
					}),
					core.Func(func(cx *core.Scope) core.Node {
						button := iconButton(cx, "settings.keymap.byShortcut", tr.KeymapFindByShortcut, icons.Keyboard, 24, func() { byShortcut.Set(!byShortcut.Get()); shortcut.Set("") })
						button.Selected = byShortcut.Get
						button.StyleFunc = func() core.Style {
							style := hoverStyle(cx)
							if byShortcut.Get() {
								style.Background = role(cx, "selection")()
								style.Color = role(cx, "accent")()
							}
							return style
						}
						return button
					}),
					core.Func(func(cx *core.Scope) core.Node {
						button := iconButton(cx, "settings.keymap.clearFiltering", tr.KeymapClearFiltering, icons.Filter, 24, func() { query.Set(""); shortcut.Set("") })
						button.Disabled = func() bool { return !filtering() }
						return button
					}),
				}},
			}},
			base.Tree{TestID: "settings.keymap.actions", Ref: tree, Label: tr.KeymapActions(), Items: items, Style: fill.Merge(core.Style{BorderWidth: 1, CornerRadius: 4}),
				StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
				ListStyle: core.Style{Padding: core.Symmetric(2, 0)},
				Empty:     core.Text{TestID: "settings.keymap.empty", ContentFunc: tr.KeymapNothingToShow, Style: core.Style{Padding: core.Symmetric(8, 12), Color: core.ColorTextMuted}},
				Expanded: func() []string {
					if filtering() {
						return groups
					}
					return expanded.Get()
				}, OnExpandedChange: func(ids []string) {
					if !filtering() {
						expanded.Set(ids)
					}
				}, Selected: selectedID, OnSelectedChange: selected.Set, EstimatedSize: 24,
				OnAction: func(id string) {
					selected.Set(id)
					if canChange() {
						menu.open(popupMenuItems(actionMenu(id)), core.Overlay{
							Anchor: rowRefs[id], Placement: core.PlaceBottom, Align: core.AlignStart, Offset: 2,
						}, tree.Focus)
					}
				},
				ItemStyle: core.Style{Height: core.Pt(24)},
				ItemStyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{Hover: &core.Style{Background: p.Colors["treeHover"]}, AriaSelected: &core.Style{Background: p.Selection}}
				},
				Row: func(cx *core.Scope, item base.TreeRow) core.Node {
					ref := new(core.Ref)
					cx.Effect(func() {
						id := item.Entry().ID
						rowRefs[id] = ref
						cx.Cleanup(func() {
							if rowRefs[id] == ref {
								delete(rowRefs, id)
							}
						})
					})
					return core.View{Ref: ref, Style: row.Merge(fill).Merge(core.Style{Gap: 10, Padding: core.Edges{Right: 10}}),
						OnContextMenu: func(event core.ContextMenuEvent) {
							entry := item.Entry()
							if entry.ID != "" && !entry.Folder {
								selected.Set(entry.ID)
								item.TakeKeys()
								showPopupMenu(cx, actionMenu(entry.ID), event.PagePosition, tree.Focus)
							}
						}, Children: []core.Node{
							w.keymapTreeRow(cx, item, query.Get, modified),
							core.Dynamic(func(cx *core.Scope) core.Node {
								entry := item.Entry()
								if entry.ID == "" || entry.Folder {
									return nil
								}
								var labels []core.Node
								for _, binding := range w.actions.byID(entry.ID).shortcutsWithProfiles(draft.Get(), customProfiles.Get(), macOS) {
									labels = append(labels, core.Text{TestID: "settings.keymap.shortcut", Content: formatKeymapBinding(cx, binding), MaxLines: 1,
										Style: core.Style{FontSize: 12, FlexShrink: core.NoShrink}})
								}
								return core.View{Style: row.Merge(core.Style{Gap: 8, FlexShrink: core.NoShrink, Padding: core.Symmetric(0, 8), Color: core.ColorTextMuted}),
									Children: labels}
							}),
						}}
				},
			},
			core.Show{When: func() bool { return assign.Get() != "" }, Then: func(cx *core.Scope) core.Node {
				id := assign.Get()
				return w.recordShortcutView(cx, id, recordMouse.Get(), draft, func() { assign.Set("") }, func(key string, conflicts []keymapConflict, remove bool) {
					next := draft.Get()
					if remove {
						next = removeKeymapConflicts(next, conflicts, macOS)
					}
					draft.Set(w.actions.byID(id).addKeymapBinding(next, key, macOS))
					assign.Set("")
				})
			}},
			core.Show{When: func() bool { return nameMode.Get() != "" }, Then: func(cx *core.Scope) core.Node {
				return w.keymapNameDialog(cx, nameMode, name, nameError, canSaveName, saveName)
			}},
			core.Show{When: deleteOpen.Get, Then: func(cx *core.Scope) core.Node {
				return w.keymapDeleteDialog(cx, draft, macOS, deleteOpen, deleteSelectedProfile)
			}},
		}},
	}}, menu.view(),
		core.Func(func(cx *core.Scope) core.Node {
			close := func() { importResult.Set("") }
			dialog := centeredDialog(cx, 460)
			dialog.TestID, dialog.LabelFunc = "settings.keymap.importResult", tr.KeymapImportTitle
			dialog.Open = func() bool { return importResult.Get() != "" }
			dialog.OnCancel, dialog.OnConfirm = close, close
			dialog.Children = []core.Node{
				centeredDialogTitle(cx, tr.KeymapImportTitle, close, nil),
				core.Text{ContentFunc: importResult.Get, Style: core.Style{Padding: core.Symmetric(8, 16)}},
				core.View{Style: row.Merge(core.Style{JustifyContent: core.JustifyEnd, Padding: core.Symmetric(12, 16)}), Children: []core.Node{
					ui.Button{TestID: "settings.keymap.importOk", TextFunc: tr.Ok, Variant: ui.ButtonPrimary, OnPress: close},
				}},
			}
			return dialog
		}),
		ui.Toasts{Toaster: toaster, TestID: "settings.keymap.exportNotification", Placement: ui.ToastBottomEnd,
			Motion: toast.Motion{Duration: -1, ExitDuration: -1}},
	}
}

func keymapProfileOptions(tr locales.Messages, macOS bool, custom map[string]keymapCustomProfile) []ui.Option[string] {
	options := []ui.Option[string]{
		{Value: keymapIntelliJMacOS, LabelFunc: tr.KeymapMacOS},
		{Value: keymapIntelliJWindows, LabelFunc: tr.KeymapWindowsLinux},
		{Value: keymapVSCodeMacOS, LabelFunc: tr.KeymapVSCodeMacOS},
		{Value: keymapVSCodeWindows, LabelFunc: tr.KeymapVSCodeWindows},
		{Value: keymapEclipseMacOS, LabelFunc: tr.KeymapEclipseMacOS},
		{Value: keymapEclipseWindows, LabelFunc: tr.KeymapEclipseWindows},
		{Value: keymapVisualStudioMacOS, LabelFunc: tr.KeymapVisualStudioMacOS},
		{Value: keymapVisualStudioWindows, LabelFunc: tr.KeymapVisualStudioWindows},
		{Value: keymapReSharperMacOS, LabelFunc: tr.KeymapReSharperMacOS},
		{Value: keymapReSharperWindows, LabelFunc: tr.KeymapReSharperWindows},
		{Value: keymapNetBeansMacOS, LabelFunc: tr.KeymapNetBeansMacOS},
		{Value: keymapNetBeansWindows, LabelFunc: tr.KeymapNetBeansWindows},
	}
	ids := make([]string, 0, len(custom))
	for id := range custom {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b string) int { return strings.Compare(custom[a].Name, custom[b].Name) })
	for _, id := range ids {
		profile := custom[id]
		options = append(options, ui.Option[string]{Value: id, LabelFunc: func() string { return profile.Name },
			Trailing: core.Text{Content: tr.KeymapBasedOn(keymapProfileName(profile.Parent, nil, tr, macOS)), Style: core.Style{FontSize: 12}},
		})
	}
	return options
}

func keymapBuiltInNames(tr locales.Messages, macOS bool) []string {
	options := keymapProfileOptions(tr, macOS, nil)
	names := make([]string, 0, len(options))
	for _, option := range options {
		if option.LabelFunc != nil {
			names = append(names, option.LabelFunc())
		}
	}
	return names
}

func keymapProfileName(profile string, custom map[string]keymapCustomProfile, tr locales.Messages, macOS bool) string {
	if keymap, ok := custom[profile]; ok {
		return keymap.Name
	}
	for _, option := range keymapProfileOptions(tr, macOS, nil) {
		if option.Value == profile && option.LabelFunc != nil {
			return option.LabelFunc()
		}
	}
	return profile
}

func keymapCopyName(profile string, custom map[string]keymapCustomProfile, tr locales.Messages, macOS bool) string {
	base := keymapProfileName(profile, custom, tr, macOS) + " copy"
	name := base
	for suffix := 2; keymapCustomNameExists(name, custom, "", keymapBuiltInNames(tr, macOS)); suffix++ {
		name = base + " " + strconv.Itoa(suffix)
	}
	return name
}

func keymapProfileModified(settings map[string]string, profile string) bool {
	if custom, ok := keymapCustomProfiles(settings)[profile]; ok {
		return len(custom.Overrides) > 0
	}
	for action := range settings {
		if action != keymapProfileSetting && action != keymapCustomProfilesSetting {
			return true
		}
	}
	return false
}

func (w *workbench) keymapNameDialog(cx *core.Scope, mode *core.Signal[string], name *core.Signal[string],
	nameError func() string, canSave func() bool, save func()) core.Node {
	tr := locales.For(cx)
	close := func() { mode.Set("") }
	input := new(core.Ref)
	cx.Post(func() { input.Focus(); input.SetSelection(0, len(utf16.Encode([]rune(name.Get())))) })
	title := func() string {
		if mode.Get() == "rename" {
			return tr.KeymapRenameTitle()
		}
		return tr.KeymapDuplicateTitle()
	}
	dialog := centeredDialog(cx, 380)
	dialog.TestID, dialog.LabelFunc = "settings.keymap.nameDialog", title
	dialog.Open = func() bool { return mode.Get() != "" }
	dialog.OnCancel = close
	dialog.Children = []core.Node{
		centeredDialogTitle(cx, title, close, nil),
		core.View{Style: core.Style{Padding: core.All(14), Gap: 8}, Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
				core.Text{ContentFunc: tr.KeymapName, Style: core.Style{Width: core.Pt(120), FlexShrink: core.NoShrink}},
				ui.Input{TestID: "settings.keymap.name", Ref: input, LabelFunc: tr.KeymapName, Value: name.Get, OnChange: name.Set,
					OnSubmit: func(string) { save() }, AutoFocus: true, NoAutoCorrect: true,
					Style:     core.Style{Height: core.Pt(28), FlexGrow: 1, MinWidth: core.Pt(0), CornerRadius: 4, Padding: core.Symmetric(0, 8)},
					StyleFunc: func() core.Style { return settingsFieldStyle(cx) }},
			}},
			core.Show{When: func() bool { return nameError() != "" }, Then: func(cx *core.Scope) core.Node {
				return core.Text{TestID: "settings.keymap.nameError", Role: core.RoleStatus, ContentFunc: nameError,
					Style: core.Style{FontSize: 12, Padding: core.Edges{Left: 128}, Color: core.ColorDanger}}
			}},
		}},
		core.View{Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd, Padding: core.Symmetric(12, 16)}), Children: []core.Node{
			ui.Button{TestID: "settings.keymap.nameCancel", TextFunc: tr.Cancel, Variant: ui.ButtonOutline,
				Style: core.Style{MinWidth: core.Pt(72), CornerRadius: 4}, OnPress: close},
			ui.Button{TestID: "settings.keymap.nameSave", TextFunc: tr.Ok, Variant: ui.ButtonPrimary,
				Style: core.Style{MinWidth: core.Pt(72), CornerRadius: 4}, Disabled: func() bool { return !canSave() }, OnPress: save},
		}},
	}
	return dialog
}

func (w *workbench) keymapDeleteDialog(cx *core.Scope, draft *core.Signal[map[string]string], macOS bool,
	open *core.Signal[bool], confirm func()) core.Node {
	tr := locales.For(cx)
	customProfiles := core.NewMemoFunc(cx, func() map[string]keymapCustomProfile {
		return keymapCustomProfiles(draft.Get())
	}, func(a, b map[string]keymapCustomProfile) bool { return reflect.DeepEqual(a, b) })
	close := func() { open.Set(false) }
	profileName := func() string {
		profile := selectedKeymapProfileWithCustom(draft.Get(), customProfiles.Get(), macOS)
		return customProfiles.Get()[profile].Name
	}
	dialog := centeredDialog(cx, 460)
	dialog.TestID, dialog.LabelFunc = "settings.keymap.deleteDialog", tr.KeymapDeleteTitle
	dialog.Open = open.Get
	dialog.OnCancel = close
	dialog.Children = []core.Node{
		centeredDialogTitle(cx, tr.KeymapDeleteTitle, close, nil),
		core.Text{TestID: "settings.keymap.deleteMessage", ContentFunc: func() string { return tr.KeymapDeleteConfirm(profileName()) },
			Style: core.Style{Padding: core.Edges{Left: 16, Right: 16, Top: 8, Bottom: 4}}},
		core.View{Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd, Padding: core.Symmetric(12, 16)}), Children: []core.Node{
			ui.Button{TestID: "settings.keymap.deleteCancel", TextFunc: tr.Cancel, Variant: ui.ButtonOutline,
				Style: core.Style{MinWidth: core.Pt(72), CornerRadius: 4}, OnPress: close},
			ui.Button{TestID: "settings.keymap.deleteConfirm", TextFunc: tr.KeymapDelete, Variant: ui.ButtonDanger,
				Style: core.Style{MinWidth: core.Pt(72), CornerRadius: 4}, OnPress: confirm},
		}},
	}
	return dialog
}
