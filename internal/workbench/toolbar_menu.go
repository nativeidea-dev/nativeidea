package workbench

import (
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	toolbarButtonSize        core.Points = 30
	toolbarButtonCompactSize core.Points = 26
	toolbarIconSize          core.Points = 20
	toolbarIconCompactSize   core.Points = 16
	toolbarItemGap           core.Points = 10
	toolbarItemNarrowGap     core.Points = 2
	toolbarConfigGap         core.Points = 4
	toolbarConfigNarrowGap   core.Points = 2
)

func (w *workbench) toolbarIconDim() core.Points {
	if w.compact.Get() {
		return toolbarIconCompactSize
	}
	return toolbarIconSize
}

func (w *workbench) toolbarIcon(icon glyph) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		return icons.View(icon, w.toolbarIconDim(), ui.Inherited)
	})
}

func (w *workbench) toolbarItemGapStyle(cx *core.Scope) core.Style {
	gap := toolbarItemGap
	if cx.Env().Window().Width <= 560 {
		gap = toolbarItemNarrowGap
	}
	return core.Style{Gap: gap}
}

func (w *workbench) toolbarConfigGapStyle(cx *core.Scope) core.Style {
	gap := toolbarConfigGap
	if cx.Env().Window().Width <= 560 {
		gap = toolbarConfigNarrowGap
	}
	return core.Style{Gap: gap}
}

func (w *workbench) toolbarIconStyle(cx *core.Scope) core.Style {
	style := hoverStyle(cx)
	style.Color = role(cx, "icon")()
	size, radius := toolbarButtonSize, core.Points(6)
	if w.compact.Get() {
		size, radius = toolbarButtonCompactSize, 4
	}
	style.Width, style.Height, style.CornerRadius = core.Pt(size), core.Pt(size), radius
	style.FlexShrink = core.NoShrink
	return style
}

func toolbarMenu(cx *core.Scope, id string, label func() string, trigger core.Node, size, width core.Points, items ...core.Node) base.Menu {
	return base.Menu{TestID: id, LabelFunc: label, Tooltip: core.Text{ContentFunc: label},
		Trigger: core.View{
			Desktop:  core.DesktopViewProps{WindowDrag: core.WindowDragOff},
			Style:    center.Merge(core.Style{Width: core.Pct(100), Height: core.Pct(100)}),
			Children: []core.Node{trigger},
		},
		Placement: core.PlaceBottom, Align: core.AlignEnd, Offset: 4, Margin: 6,
		Style:      center.Merge(core.Style{Width: core.Pt(size), Height: core.Pt(size), CornerRadius: 6, FlexShrink: core.NoShrink}),
		StyleFunc:  func() core.Style { return hoverStyle(cx) },
		PopupStyle: core.Style{Padding: core.Symmetric(6, 0)},
		PopupStyleFunc: func() core.Style {
			return welcomeMenuSurface(cx).Merge(core.Style{MinWidth: core.Pt(min(width, max(0, cx.Env().Window().Width-12)))})
		}, Children: items}
}

func toolbarMenuItem(cx *core.Scope, id string, label func() string, icon glyph, shortcut string, run func(), disabled, checked func() bool) base.MenuItem {
	return toolbarMenuItemHint(cx, id, label, icon, shortcut, "", run, disabled, checked)
}

func toolbarMenuItemHint(cx *core.Scope, id string, label func() string, icon glyph, shortcut, rawHint string, run func(), disabled, checked func() bool) base.MenuItem {
	item := welcomeMenuItem(cx, label, icon, shortcut, run)
	item.TestID, item.Checked = id, checked
	if disabled != nil {
		item.Disabled = disabled
	}
	tint := func() core.Color {
		if item.Disabled() {
			return role(cx, "faint")()
		}
		return role(cx, "strong")()
	}
	iconTint := func() core.Color {
		if item.Disabled() {
			return role(cx, "faint")()
		}
		return role(cx, "icon")()
	}
	item.Children = welcomeMenuContent(cx, label, icon, tint, iconTint, shortcut)
	if shortcut == "" && rawHint != "" {
		item.Children = append(item.Children, core.Text{
			Content: rawHint, MaxLines: 1,
			Style:     core.Style{FontFamily: "system-ui", Margin: core.Edges{Left: 12}},
			StyleFunc: ui.Colored(role(cx, "textMuted")),
		})
	}
	if checked != nil {
		item.Children[0] = core.View{Style: center.Merge(core.Style{Width: core.Pt(16), FlexShrink: core.NoShrink}), Children: []core.Node{
			core.Show{When: checked, Then: func(cx *core.Scope) core.Node { return icons.View(icons.Check, 14, iconTint) }},
		}}
	}
	return item
}

func (w *workbench) toolbarMenuAction(cx *core.Scope, id string, label func() string, icon glyph) core.Node {
	return w.toolbarMenuActionHint(cx, id, label, icon, "")
}

func (w *workbench) toolbarMenuActionHint(cx *core.Scope, id string, label func() string, icon glyph, fallbackHint string) core.Node {
	action := w.actions.byID(id)
	if label == nil {
		label = func() string { return action.label(locales.For(cx)) }
	}
	shortcut := w.primaryShortcut(action)
	hint := ""
	if shortcut == "" {
		hint = fallbackHint
	}
	item := toolbarMenuItemHint(cx, "toolbar."+id, label, icon, shortcut, hint, func() { w.runAction(id) },
		func() bool {
			return w.openDialog.Get() != "" || w.closing.Get() || action.unavailable(locales.For(cx), w.pane.Get()) != ""
		}, action.checked)
	if action.radio {
		item.Role = core.RoleMenuItemRadio
	}
	return item
}

func toolbarSubmenu(cx *core.Scope, id, label string, items ...core.Node) core.Node {
	contents := welcomeMenuContent(cx, func() string { return label }, "", role(cx, "strong"), role(cx, "icon"), "")
	contents = append(contents, icons.View(icons.ChevronRight, 14, role(cx, "secondary")))
	return base.Submenu{TestID: id, Key: id, Label: label, Style: welcomeMenuRow,
		StyleFunc: func() core.Style {
			highlight := &core.Style{Background: cx.Palette().Selection}
			return core.Style{Hover: highlight, FocusVisible: highlight, Expanded: highlight}
		},
		Trigger:  core.View{Style: row.Merge(fill).Merge(core.Style{Gap: 6}), Children: contents},
		Children: items}
}

func (w *workbench) toolbarSettingsMenu(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	macOS := cx.Env().OS() == core.OSMacOS
	setting := func(id string, label func() string, icon glyph, page string) core.Node {
		return toolbarMenuItem(cx, id, label, icon, "", func() { w.showSettingsPage(page) }, nil, nil)
	}

	// Theme submenu: built-in themes + any imported custom UI themes + Appearance settings.
	themes := make([]core.Node, 0, len(themeOrder)+len(w.customUIThemes.Get())+3)
	for _, scheme := range themeOrder {
		themes = append(themes, w.toolbarMenuAction(cx, "appearance."+themeOptions[scheme].id, nil, ""))
	}
	if customThemes := w.customUIThemes.Get(); len(customThemes) > 0 {
		ids := make([]string, 0, len(customThemes))
		for id := range customThemes {
			ids = append(ids, id)
		}
		slices.SortFunc(ids, func(a, b string) int {
			return strings.Compare(strings.ToLower(customThemes[a].Name), strings.ToLower(customThemes[b].Name))
		})
		themes = append(themes, welcomeMenuSeparator(cx))
		for _, id := range ids {
			themeID := id
			themeName := customThemes[id].Name
			if themeName == "" {
				themeName = themeID
			}
			item := toolbarMenuItem(cx, "toolbar.appearance.custom."+themeID,
				func() string { return themeName }, "", "",
				func() { w.storeSetting(w.uiThemeID.Set(themeID)) },
				nil,
				func() bool { return w.uiThemeID.Get() == themeID })
			item.Role = core.RoleMenuItemRadio
			themes = append(themes, item)
		}
	}
	themes = append(themes, welcomeMenuSeparator(cx), setting("toolbar.theme.configure", tr.Appearance, "", appearanceSettingsPage))

	// Keymap submenu: all built-in + custom keymap profiles with live switching.
	keymapSettings := w.keymap.Get()
	customProfiles := keymapCustomProfiles(keymapSettings)
	profileOpts := keymapProfileOptions(tr, macOS, customProfiles)
	keymaps := make([]core.Node, 0, len(profileOpts)+2)
	for _, opt := range profileOpts {
		profileID := opt.Value
		profileLabel := opt.LabelFunc
		if profileLabel == nil {
			text := opt.Label
			profileLabel = func() string { return text }
		}
		item := toolbarMenuItem(cx, "toolbar.keymap."+profileID, profileLabel, "", "",
			func() { w.setKeymapProfile(profileID) },
			nil,
			func() bool { return selectedKeymapProfile(w.keymap.Get(), macOS) == profileID })
		item.Role = core.RoleMenuItemRadio
		keymaps = append(keymaps, item)
	}
	keymaps = append(keymaps, welcomeMenuSeparator(cx), setting("toolbar.keymap.configure", tr.ToolbarConfigureKeymap, "", keymapSettingsPage))

	// Customize Main Toolbar submenu: live visibility toggles + Appearance settings + Restore Default.
	toggleToolbarItem := func(id string, label func() string, get func(mainToolbarPreferences) bool, set func(*mainToolbarPreferences, bool)) core.Node {
		return toolbarMenuItem(cx, "toolbar.customize."+id, label, "", "", func() {
			prefs := w.mainToolbarItems.Get()
			set(&prefs, !get(prefs))
			w.storeSetting(w.mainToolbarItems.Set(prefs))
		}, nil, func() bool { return get(w.mainToolbarItems.Get()) })
	}
	customizeItems := []core.Node{
		toggleToolbarItem("project", tr.ToolbarItemProject,
			func(p mainToolbarPreferences) bool { return p.Project },
			func(p *mainToolbarPreferences, v bool) { p.Project = v }),
		toggleToolbarItem("branch", tr.ToolbarItemBranch,
			func(p mainToolbarPreferences) bool { return p.Branch },
			func(p *mainToolbarPreferences, v bool) { p.Branch = v }),
		toggleToolbarItem("run", tr.ToolbarItemRun,
			func(p mainToolbarPreferences) bool { return p.Run },
			func(p *mainToolbarPreferences, v bool) { p.Run = v }),
		toggleToolbarItem("search", tr.ToolbarItemSearch,
			func(p mainToolbarPreferences) bool { return p.Search },
			func(p *mainToolbarPreferences, v bool) { p.Search = v }),
		welcomeMenuSeparator(cx),
		setting("toolbar.customize.settings", tr.ToolbarCustomizeSettings, icons.Settings, appearanceSettingsPage),
		toolbarMenuItem(cx, "toolbar.customize.restore", tr.ToolbarRestoreDefault, icons.Refresh, "", func() {
			w.storeSetting(w.mainToolbarItems.Set(defaultMainToolbarPreferences))
		}, nil, nil),
	}

	runAnythingHint := "Ctrl Ctrl"
	if macOS {
		runAnythingHint = "⌃⌃"
	}

	menu := toolbarMenu(cx, "appearance.menu", tr.ToolbarSettings, w.toolbarIcon(icons.Settings), toolbarButtonSize, 240,
		w.toolbarMenuActionHint(cx, runAnythingID, nil, icons.Terminal, runAnythingHint),
		welcomeMenuSeparator(cx),
		w.toolbarMenuAction(cx, projectStructureActionID, nil, icons.Module),
		w.toolbarMenuAction(cx, settingsActionID, nil, icons.Settings),
		w.toolbarMenuAction(cx, pluginsActionID, tr.ToolbarPlugins, icons.Plugin),
		welcomeMenuSeparator(cx),
		toolbarSubmenu(cx, "toolbar.theme", tr.Theme(), themes...),
		toolbarSubmenu(cx, "toolbar.keymap", tr.WelcomeKeymap(), keymaps...),
		toolbarSubmenu(cx, "toolbar.view-mode", tr.ToolbarViewMode(),
			w.toolbarMenuAction(cx, presentationModeActionID, nil, ""),
			w.toolbarMenuAction(cx, distractionFreeActionID, nil, ""),
			w.toolbarMenuAction(cx, fullScreenActionID, nil, ""),
			w.toolbarMenuAction(cx, zenModeActionID, nil, ""),
		),
		welcomeMenuSeparator(cx),
		toolbarSubmenu(cx, "toolbar.customize", tr.ToolbarCustomize(), customizeItems...),
		welcomeMenuSeparator(cx),
		w.toolbarMenuAction(cx, "app.checkForUpdates", tr.WelcomeCheckForUpdates, ""),
	)
	menu.StyleFunc = func() core.Style { return w.toolbarIconStyle(cx) }
	open := core.NewSignal(cx, false)
	restoreEditor := false
	menu.OnOpenChange = func(isOpen bool, reason base.Reason) {
		open.Set(isOpen)
		if isOpen {
			b := w.active.Get()
			pane := w.pane.Get()
			restoreEditor = b != nil && (b.editorFocus.Get() || pane == "" || pane == "editor")
			return
		}
		if reason == base.ReasonCancel && restoreEditor {
			restoreEditor = false
			cx.Post(w.focusActiveEditor)
			return
		}
		restoreEditor = false
	}
	return core.Group{
		menu,
		core.Show{When: open.Get, Then: func(cx *core.Scope) core.Node {
			// When a toolbar menu is opened by pointer click while the editor
			// still holds focus, base.Editor's Escape binding (SingleSelection)
			// would otherwise consume Escape before core.Overlay's OnCancel.
			cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, func() {
				core.TriggerBack(cx)
			})
			return nil
		}},
	}
}
