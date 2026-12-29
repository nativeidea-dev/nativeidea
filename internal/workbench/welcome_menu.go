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

func (w *workbench) welcomeManageMenu(cx *core.Scope, placement core.Placement, align core.Align) core.Node {
	tr := locales.For(cx)
	logLabel := tr.WelcomeShowLog
	switch cx.Env().OS() {
	case core.OSMacOS:
		logLabel = tr.WelcomeShowLogMac
	case core.OSWindows:
		logLabel = tr.WelcomeShowLogWindows
	}
	settings := w.actions.byID(settingsActionID)
	return welcomeMenu(cx, "welcome.appearance", tr.WelcomeManage, icons.Settings, 18, placement, align,
		welcomeMenuItem(cx, tr.SettingsMenu, icons.Settings, w.primaryShortcut(settings), func() { w.runAction(settingsActionID) }),
		welcomeMenuItem(cx, tr.WelcomeKeymapMenu, icons.Keyboard, "", func() { w.showSettingsPage(keymapSettingsPage) }),
		welcomeMenuItem(cx, tr.WelcomeInstallPlugin, icons.Plugin, "", func() { w.showSettingsPage(fileIconThemesPage) }),
		welcomeMenuSeparator(cx),
		welcomeMenuItem(cx, tr.WelcomeKeymapReference, icons.Keyboard, "", func() { w.runAction(keymapReferenceActionID) }),
		welcomeMenuItem(cx, logLabel, "", "", func() { w.runAction(showLogActionID) }),
		welcomeMenuItem(cx, tr.WelcomeCheckForUpdates, "", "", func() { w.runAction("app.checkForUpdates") }),
		welcomeMenuSeparator(cx),
		welcomeMenuItem(cx, tr.WelcomeAbout, icons.Info, "", func() { w.showAboutDialog(cx) }),
	)
}

const aboutDialogID = "app.about"

func (w *workbench) showAboutDialog(cx *core.Scope) {
	if w.openDialog.Get() == "" && !w.confirming && !w.closing.Get() {
		w.openDialog.Set(aboutDialogID)
	}
}

func (w *workbench) aboutDialog(cx *core.Scope) core.Node {
	return core.Show{When: func() bool { return w.openDialog.Get() == aboutDialogID }, Then: func(cx *core.Scope) core.Node {
		tr := locales.For(cx)
		closeDialog := func() {
			if w.openDialog.Get() == aboutDialogID {
				w.openDialog.Set("")
			}
		}
		dialog := centeredDialog(cx, 400)
		dialog.TestID = "about.dialog"
		dialog.LabelFunc = tr.WelcomeAbout
		dialog.DefaultOpen = true
		dialog.OnCancel = closeDialog
		info := []core.Node{
			core.Text{TestID: "about.name", Content: "NativeIDEA", MaxLines: 1,
				Style: core.Style{FontWeight: ui.Semibold, LineHeight: 24}, StyleFunc: func() core.Style {
					return w.interfaceStyle(18).Merge(core.Style{Color: role(cx, "strong")()})
				}},
		}
		if version := w.appVersion; version != "" {
			info = append(info, core.Text{TestID: "about.version", Content: version, MaxLines: 1,
				Style: core.Style{LineHeight: 18, Color: core.ColorTextMuted}})
		}
		dialog.Children = []core.Node{
			centeredDialogTitle(cx, tr.WelcomeAbout, closeDialog, nil),
			core.View{Style: row.Merge(core.Style{AlignItems: core.AlignStart, Gap: 16,
				Padding: core.Edges{Top: 12, Left: 20, Right: 20, Bottom: 18}}), Children: []core.Node{
				core.View{TestID: "about.logo", Style: core.Style{FlexShrink: core.NoShrink},
					Children: []core.Node{icons.View(icons.WelcomeMark, 64, nil)}},
				core.View{Style: core.Style{MinWidth: core.Pt(0), FlexShrink: core.Shrink(1), Gap: 2}, Children: info},
			}},
			core.View{Style: row.Merge(core.Style{JustifyContent: core.JustifyEnd, Padding: core.Symmetric(10, 16),
				Borders: core.Edges{Top: 1}}), StyleFunc: func() core.Style {
				return core.Style{BorderColor: role(cx, "line")()}
			}, Children: []core.Node{
				ui.Button{TestID: "about.ok", TextFunc: tr.Ok, Variant: ui.ButtonPrimary, OnPress: closeDialog},
			}},
		}
		return dialog
	}}
}

func (w *workbench) welcomeQuickBar(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	return core.View{
		TestID: "welcome-quick-bar",
		Role:   core.RoleGroup,
		Label:  tr.WelcomeManage(),
		Style: row.Merge(core.Style{
			FlexShrink:     core.NoShrink,
			JustifyContent: core.JustifyCenter,
			AlignItems:     core.AlignCenter,
			Gap:            20,
			RowGap:         8,
			Wrap:           core.Wrap,
			Padding:        core.Edges{Top: 8, Bottom: 24, Left: 16, Right: 16},
		}),
		Children: []core.Node{
			base.Button{
				TestID:    "welcome.plugins",
				LabelFunc: tr.WelcomePlugins,
				OnPress:   func(core.PressEvent) { w.showSettingsPage(fileIconThemesPage) },
				Style:     welcomeQuickControlStyle,
				StyleFunc: func() core.Style { return welcomeQuickControlLook(cx) },
				Children: []core.Node{
					icons.View(icons.Plugin, 15, nil),
					core.Text{ContentFunc: tr.WelcomePlugins, MaxLines: 1, StyleFunc: func() core.Style {
						return w.interfaceStyle(bodySize)
					}},
				},
			},
			w.welcomeQuickThemeMenu(cx),
			w.welcomeQuickKeymapMenu(cx),
		},
	}
}

var welcomeQuickControlStyle = row.Merge(core.Style{
	Height:       core.Pt(28),
	Padding:      core.Symmetric(0, 8),
	Gap:          6,
	CornerRadius: 6,
	FlexShrink:   core.NoShrink,
})

func welcomeQuickControlLook(cx *core.Scope) core.Style {
	p := cx.Palette()
	return core.Style{
		Color:        p.Text,
		Hover:        &core.Style{Background: p.SurfaceHover, Color: p.Colors["strong"]},
		Active:       &core.Style{Background: p.SurfacePressed, Color: p.Colors["strong"]},
		FocusVisible: &core.Style{OutlineWidth: 2, OutlineOffset: -2, OutlineColor: p.Focus},
	}
}

func (w *workbench) welcomeCurrentThemeLabel(cx *core.Scope, tr locales.Messages) string {
	if w.currentAppearance() != followSystem {
		merged := w.mergedUIThemes(w.customUIThemes.Get())
		if id := w.uiThemeID.Get(); id != "" {
			if imported, ok := merged[id]; ok && ideaUIThemeAvailable(id, merged, w.uiThemePlugins.Get()) {
				return imported.Name
			}
		}
	}
	return themeOptions[w.activeTheme(cx)].label(tr)
}

func (w *workbench) welcomeQuickThemeMenu(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		merged := w.mergedUIThemes(w.customUIThemes.Get())
		customIDs := availableIdeaUIThemeIDs(merged, w.uiThemePlugins.Get())
		items := make([]core.Node, 0, len(themeOrder)+len(customIDs)+2)
		for _, scheme := range themeOrder {
			if scheme == followSystem {
				continue
			}
			s := scheme
			items = append(items, welcomeCheckMenuItem(cx, func() string { return themeOptions[s].label(tr) }, func() bool {
				return w.currentAppearance() == s && w.uiThemeID.Get() == ""
			}, func() { w.setAppearance(s) }))
		}
		if len(customIDs) > 0 {
			items = append(items, welcomeMenuSeparator(cx))
			for _, id := range customIDs {
				themeID := id
				theme := merged[id]
				items = append(items, welcomeCheckMenuItem(cx, func() string { return theme.Name }, func() bool {
					return w.currentAppearance() != followSystem && w.uiThemeID.Get() == themeID
				}, func() {
					w.storeSetting(w.uiThemeID.Set(themeID))
					w.storeSetting(w.appearance.Set(theme.Base))
				}))
			}
		}
		items = append(items,
			welcomeMenuSeparator(cx),
			welcomeCheckMenuItem(cx, tr.SystemTheme, func() bool {
				return w.currentAppearance() == followSystem
			}, func() { w.setAppearance(followSystem) }),
		)
		themeIcon := func() icons.Name {
			if cx.Dark() {
				return icons.Moon
			}
			return icons.Sun
		}
		return base.Menu{
			TestID:         "welcome.quickTheme",
			LabelFunc:      func() string { return tr.WelcomeQuickTheme(w.welcomeCurrentThemeLabel(cx, tr)) },
			Placement:      core.PlaceTop,
			Align:          core.AlignCenter,
			Offset:         6,
			Margin:         8,
			Style:          welcomeQuickControlStyle,
			StyleFunc:      func() core.Style { return welcomeQuickControlLook(cx) },
			PopupStyle:     core.Style{Padding: core.Symmetric(6, 0)},
			PopupStyleFunc: func() core.Style { return welcomeMenuSurface(cx) },
			Trigger: core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
				icons.ViewOf(themeIcon, 15, role(cx, "icon")),
				core.Text{
					ContentFunc: func() string { return tr.WelcomeQuickTheme(w.welcomeCurrentThemeLabel(cx, tr)) },
					MaxLines:    1,
					StyleFunc:   func() core.Style { return w.interfaceStyle(bodySize) },
				},
				icons.View(icons.ChevronDown, 12, role(cx, "textMuted")),
			}},
			Children: items,
		}
	})
}

func welcomeKeymapDisplayName(profile string, custom map[string]keymapCustomProfile, tr locales.Messages, macOS bool) string {
	switch profile {
	case keymapIntelliJMacOS:
		return tr.WelcomeKeymapIntelliJMacOS()
	case keymapIntelliJWindows:
		return tr.WelcomeKeymapIntelliJWindows()
	default:
		return keymapProfileName(profile, custom, tr, macOS)
	}
}

func (w *workbench) welcomeQuickKeymapMenu(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	macOS := cx.Env().OS() == core.OSMacOS
	return core.Dynamic(func(cx *core.Scope) core.Node {
		custom := keymapCustomProfiles(w.keymap.Get())
		builtIns := []string{
			keymapIntelliJMacOS,
			keymapIntelliJWindows,
			keymapVSCodeMacOS,
			keymapVSCodeWindows,
			keymapEclipseMacOS,
			keymapEclipseWindows,
		}
		customIDs := make([]string, 0, len(custom))
		for id := range custom {
			customIDs = append(customIDs, id)
		}
		slices.SortFunc(customIDs, func(a, b string) int { return strings.Compare(custom[a].Name, custom[b].Name) })

		selectProfile := func(profile string) {
			next := switchKeymapProfile(w.keymap.Get(), profile, w.actions, macOS)
			w.storeSetting(w.keymap.Set(next))
		}
		activeProfile := func() string {
			return selectedKeymapProfile(w.keymap.Get(), macOS)
		}

		items := make([]core.Node, 0, len(builtIns)+len(customIDs)+3)
		for _, id := range builtIns {
			profileID := id
			items = append(items, welcomeCheckMenuItem(cx, func() string {
				return welcomeKeymapDisplayName(profileID, custom, tr, macOS)
			}, func() bool {
				return activeProfile() == profileID
			}, func() { selectProfile(profileID) }))
		}
		if len(customIDs) > 0 {
			items = append(items, welcomeMenuSeparator(cx))
			for _, id := range customIDs {
				profileID := id
				name := custom[id].Name
				items = append(items, welcomeCheckMenuItem(cx, func() string { return name }, func() bool {
					return activeProfile() == profileID
				}, func() { selectProfile(profileID) }))
			}
		}
		items = append(items,
			welcomeMenuSeparator(cx),
			welcomeMenuItem(cx, tr.WelcomeConfigure, icons.Settings, "", func() { w.showSettingsPage(keymapSettingsPage) }),
		)

		currentLabel := func() string {
			settings := w.keymap.Get()
			profiles := keymapCustomProfiles(settings)
			return tr.WelcomeQuickKeymap(welcomeKeymapDisplayName(selectedKeymapProfileWithCustom(settings, profiles, macOS), profiles, tr, macOS))
		}
		return base.Menu{
			TestID:         "welcome.quickKeymap",
			LabelFunc:      currentLabel,
			Placement:      core.PlaceTop,
			Align:          core.AlignCenter,
			Offset:         6,
			Margin:         8,
			Style:          welcomeQuickControlStyle,
			StyleFunc:      func() core.Style { return welcomeQuickControlLook(cx) },
			PopupStyle:     core.Style{Padding: core.Symmetric(6, 0)},
			PopupStyleFunc: func() core.Style { return welcomeMenuSurface(cx) },
			Trigger: core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
				icons.View(icons.Keyboard, 15, role(cx, "icon")),
				core.Text{
					ContentFunc: currentLabel,
					MaxLines:    1,
					StyleFunc:   func() core.Style { return w.interfaceStyle(bodySize) },
				},
				icons.View(icons.ChevronDown, 12, role(cx, "textMuted")),
			}},
			Children: items,
		}
	})
}

func welcomeCheckMenuItem(cx *core.Scope, label func() string, checked func() bool, selectItem func()) base.MenuItem {
	return base.MenuItem{
		LabelFunc: label,
		OnSelect:  selectItem,
		Style:     welcomeMenuRow,
		StyleFunc: func() core.Style {
			p := cx.Palette()
			selected := &core.Style{Background: p.Selection}
			return core.Style{Hover: selected, FocusVisible: selected, Color: p.Colors["strong"]}
		},
		Children: []core.Node{
			core.View{Style: center.Merge(core.Style{Width: core.Pt(16), FlexShrink: core.NoShrink}), Children: []core.Node{
				core.Show{When: checked, Then: func(cx *core.Scope) core.Node {
					return icons.View(icons.Check, 13, role(cx, "icon"))
				}},
			}},
			core.Text{ContentFunc: label, Style: fill.Merge(core.Style{Color: core.ThemeColor("strong")}), MaxLines: 1},
		},
	}
}

func welcomeMenu(cx *core.Scope, id string, label func() string, icon glyph, size core.Points,
	placement core.Placement, align core.Align, items ...core.Node) core.Node {
	return base.Menu{TestID: id, LabelFunc: label, Placement: placement, Align: align, Offset: 4, Margin: 6,
		Style:          center.Merge(core.Style{Width: core.Pt(24), Height: core.Pt(24), CornerRadius: 6}),
		StyleFunc:      func() core.Style { return hoverStyle(cx) },
		Tooltip:        core.Text{ContentFunc: label},
		Trigger:        icons.View(icon, size, role(cx, "secondary")),
		PopupStyle:     core.Style{Padding: core.Symmetric(6, 0)},
		PopupStyleFunc: func() core.Style { return welcomeMenuSurface(cx) },
		Children:       items,
	}
}

func welcomeMenuSurface(cx *core.Scope) core.Style {
	p := cx.Palette()
	return core.Style{MinWidth: core.Pt(180), CornerRadius: 10, BorderWidth: 1,
		Background: p.Colors["popup"], BorderColor: p.Colors["popupBorder"], Color: p.Colors["strong"],
		Shadows: []core.BoxShadow{ui.Shadow(0, 6, 20, 0, p.Colors["popupShadow"])}}
}

var welcomeMenuRow = row.Merge(core.Style{
	Height: core.Pt(24), Padding: core.Edges{Left: 6, Right: 8}, Margin: core.Symmetric(0, 6), Gap: 6, CornerRadius: 5,
})

func welcomeMenuContent(cx *core.Scope, label func() string, icon glyph, textTint, iconTint func() core.Color, shortcut string) []core.Node {
	content := []core.Node{core.View{Style: center.Merge(core.Style{Width: core.Pt(16), FlexShrink: core.NoShrink}),
		Children: []core.Node{icons.View(icon, 14, iconTint)}},
		core.Text{ContentFunc: label, Style: fill, StyleFunc: func() core.Style { return core.Style{Color: textTint()} }, MaxLines: 1}}
	if shortcut != "" {
		content = append(content, core.Text{Content: cx.KeyLabel(shortcut), MaxLines: 1,
			Style: core.Style{FontFamily: "system-ui", Margin: core.Edges{Left: 12}, Color: core.ColorTextMuted}})
	}
	return content
}

func welcomeMenuItem(cx *core.Scope, label func() string, icon glyph, shortcut string, selectItem func()) base.MenuItem {
	textTint, iconTint := role(cx, "strong"), role(cx, "icon")
	if selectItem == nil {
		textTint, iconTint = role(cx, "faint"), role(cx, "faint")
	}
	return base.MenuItem{LabelFunc: label, OnSelect: selectItem, Disabled: func() bool { return selectItem == nil },
		Style: welcomeMenuRow,
		StyleFunc: func() core.Style {
			p := cx.Palette()
			selected := &core.Style{Background: p.Selection}
			return core.Style{Hover: selected, FocusVisible: selected, Color: p.Colors["strong"], Disabled: &core.Style{Color: p.Colors["faint"]}}
		},
		Children: welcomeMenuContent(cx, label, icon, textTint, iconTint, shortcut),
	}
}

func welcomeMenuSeparator(cx *core.Scope) core.Node {
	return base.MenuSeparator{Style: core.Style{Height: core.Pt(1), Margin: core.Symmetric(3, 14), Background: core.ThemeColor("popupBorder")}}
}
