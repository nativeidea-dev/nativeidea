package workbench

import (
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type appearancePreferences struct {
	theme              appearanceSetting
	preferred          preferredThemes
	editorScheme       appearanceSetting
	editorSchemeID     string
	uiThemeID          string
	chrome             chromePreferences
	background         backgroundPreferences
	contrastScrollbars bool
	accessibility      appearanceAccessibility
	zoom               int
	accent             uint32
	fontSize           int
	font               interfaceFontPreferences
	sync, compact      bool
	toolNames          bool
	separateWindow     bool
}

func (a appearancePreferences) shownTheme(cx *core.Scope) appearanceSetting {
	if a.sync {
		return a.preferred.theme(cx.Env().Dark())
	}
	return a.theme
}

func previewSettingsAppearance(cx *core.Scope, prefs appearancePreferences, customThemes map[string]importedIdeaUITheme,
	plugins map[string]importedIdeaUIThemePlugin) {
	accent := resolveAccentRGB(cx, prefs.accent)
	theme, look := workbenchTheme(prefs.shownTheme(cx), accent, prefs.accessibility.RedGreenVision)
	if !prefs.sync {
		if imported, ok := customThemes[prefs.uiThemeID]; ok && ideaUIThemeAvailable(prefs.uiThemeID, customThemes, plugins) {
			theme, look = ideaUIThemePalette(imported, accent, prefs.accessibility.RedGreenVision)
		}
	}
	cx.SetTheme(theme)
	cx.SetSubtreeAppearance(look)
}

func (a appearancePreferences) effectiveTheme() appearanceSetting {
	if a.sync {
		return followSystem
	}
	return a.theme
}

func (w *workbench) applyAppearanceSettings(d *settingsDialog) error {
	next, saved := d.appearance.Get(), d.savedAppearance
	if err := w.applyFileIconThemes(d); err != nil {
		return err
	}
	if !reflect.DeepEqual(d.uiThemes.Get(), d.savedUIThemes) {
		if err := w.customUIThemes.Set(maps.Clone(d.uiThemes.Get())); err != nil {
			return err
		}
		d.savedUIThemes = maps.Clone(d.uiThemes.Get())
	}
	if !reflect.DeepEqual(d.uiThemePlugins.Get(), d.savedUIThemePlugins) {
		if err := w.uiThemePlugins.Set(maps.Clone(d.uiThemePlugins.Get())); err != nil {
			return err
		}
		d.savedUIThemePlugins = maps.Clone(d.uiThemePlugins.Get())
	}
	if d.editorHighlight.Get() != d.savedEditorHighlight {
		if err := w.editorHighlightPreferences.Set(d.editorHighlight.Get()); err != nil {
			return err
		}
		d.savedEditorHighlight = d.editorHighlight.Get()
	}
	if !reflect.DeepEqual(d.editorSchemes.Get(), d.savedEditorSchemes) {
		cloned := cloneEditorSchemes(d.editorSchemes.Get())
		if err := w.customEditorColorSchemes.Set(cloned); err != nil {
			return err
		}
		d.savedEditorSchemes = cloneEditorSchemes(cloned)
	}
	if next.preferred != saved.preferred {
		if err := w.preferredThemes.Set(next.preferred); err != nil {
			return err
		}
		d.savedAppearance.preferred = next.preferred
	}
	if next.editorScheme != saved.editorScheme {
		if err := w.editorColorScheme.Set(next.editorScheme); err != nil {
			return err
		}
		d.savedAppearance.editorScheme = next.editorScheme
	}
	if next.editorSchemeID != saved.editorSchemeID {
		if err := w.editorColorSchemeID.Set(next.editorSchemeID); err != nil {
			return err
		}
		d.savedAppearance.editorSchemeID = next.editorSchemeID
	}
	if next.uiThemeID != saved.uiThemeID {
		if err := w.uiThemeID.Set(next.uiThemeID); err != nil {
			return err
		}
		d.savedAppearance.uiThemeID = next.uiThemeID
	}
	if next.chrome != saved.chrome {
		if err := w.chromePreferences.Set(next.chrome); err != nil {
			return err
		}
		d.savedAppearance.chrome = next.chrome
	}
	if next.toolNames != saved.toolNames {
		if err := w.setToolNames(next.toolNames); err != nil {
			return err
		}
		d.savedAppearance.toolNames = next.toolNames
	}
	if next.background != saved.background {
		if err := w.background.Set(next.background); err != nil {
			return err
		}
		d.savedAppearance.background = next.background
	}
	if next.contrastScrollbars != saved.contrastScrollbars {
		if err := w.contrastScrollbars.Set(next.contrastScrollbars); err != nil {
			return err
		}
		d.savedAppearance.contrastScrollbars = next.contrastScrollbars
	}
	if next.accessibility != saved.accessibility {
		if err := w.appearanceAccessibility.Set(next.accessibility); err != nil {
			return err
		}
		d.savedAppearance.accessibility = next.accessibility
	}
	if next.zoom != saved.zoom {
		if err := w.uiZoom.Set(next.zoom); err != nil {
			return err
		}
		d.savedAppearance.zoom = next.zoom
	}
	if next.theme != saved.theme || next.sync != saved.sync {
		if next.sync {
			if err := w.themeBeforeSync.Set(next.theme); err != nil {
				return err
			}
		}
		if err := w.appearance.Set(next.effectiveTheme()); err != nil {
			return err
		}
		d.savedAppearance.theme, d.savedAppearance.sync = next.theme, next.sync
	}
	if next.accent != saved.accent {
		if err := w.accent.Set(next.accent); err != nil {
			return err
		}
		d.savedAppearance.accent = next.accent
	}
	if next.fontSize != saved.fontSize {
		if err := w.interfaceFontSize.Set(next.fontSize); err != nil {
			return err
		}
		d.savedAppearance.fontSize = next.fontSize
	}
	if next.font != saved.font {
		if err := w.interfaceFont.Set(next.font); err != nil {
			return err
		}
		d.savedAppearance.font = next.font
	}
	if next.compact != saved.compact {
		if err := w.compact.Set(next.compact); err != nil {
			return err
		}
		d.savedAppearance.compact = next.compact
	}
	if next.separateWindow != saved.separateWindow {
		if err := w.settingsInSeparateWindow.Set(next.separateWindow); err != nil {
			return err
		}
		d.savedAppearance.separateWindow = next.separateWindow
	}
	return nil
}

func (w *workbench) appearanceSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	draft := d.appearance
	sync := func() bool { return draft.Get().sync }
	change := func(update func(*appearancePreferences)) {
		next := draft.Get()
		update(&next)
		draft.Set(next)
	}
	fields := []core.Node{
		core.View{Style: core.Style{AlignSelf: core.AlignStretch, Gap: 2}, Children: []core.Node{
			appearanceThemeField(cx, tr.Theme, 0, core.View{Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}), Children: []core.Node{
				w.themePicker(cx, "settings.appearance.theme", tr.Theme,
					func() appearanceSetting { return draft.Get().shownTheme(cx) }, sync,
					func(value appearanceSetting) {
						change(func(p *appearancePreferences) { p.theme, p.uiThemeID = value, "" })
					}, 180),
				core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
					welcomeCheckbox(cx, "settings.appearance.sync", tr.WelcomeSyncWithOS, sync, func(value bool) {
						change(func(p *appearancePreferences) {
							p.sync = value
							if value {
								p.uiThemeID = ""
							}
						})
					}),
					w.preferredThemePicker(cx, draft, change),
				}},
			}}),
			base.Button{TestID: "settings.appearance.theme.getMore", LabelFunc: tr.SettingsAppearanceGetMoreThemes,
				OnPress: func(core.PressEvent) { d.navigation.selectPage(fileIconThemesPage) },
				Style:   core.Style{AlignSelf: core.AlignStart, MinHeight: core.Pt(15), Margin: core.Edges{Left: appearanceThemeControlInset}},
				StyleFunc: func() core.Style {
					return core.Style{FocusVisible: hoverStyle(cx).FocusVisible}
				},
				Children: []core.Node{core.Text{ContentFunc: tr.SettingsAppearanceGetMoreThemes, Style: core.Style{Color: core.ThemeColor("link")}}},
			},
		}},
		core.Show{When: func() bool {
			return len(availableIdeaUIThemeIDs(w.mergedUIThemes(d.uiThemes.Get()), d.uiThemePlugins.Get())) > 0
		}, Then: func(cx *core.Scope) core.Node {
			return appearanceThemeField(cx, tr.SettingsUITheme, 20, w.importedUIThemePicker(cx, d, change))
		}},
		core.Show{When: func() bool { return len(d.uiThemePlugins.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
			return core.View{Style: core.Style{Gap: 6}, Children: []core.Node{
				settingsSectionTitle(cx, tr.SettingsUIThemePlugins),
				w.uiThemePluginList(cx, d, change),
			}}
		}},
		core.View{Style: core.Style{AlignSelf: core.AlignStretch, Gap: 4}, Children: []core.Node{
			appearanceThemeField(cx, tr.EditorColorScheme, 20, w.editorSchemePicker(cx, "settings.appearance.editorScheme",
				func() string { return draft.Get().editorSchemeID }, d.editorSchemes.Get,
				func(id string) {
					change(func(p *appearancePreferences) {
						p.editorSchemeID = id
						if setting, ok := editorSchemeFromID(id); ok {
							p.editorScheme = setting
						}
					})
				})),
			w.settingsFileIconThemeRow(cx, d),
			appearanceThemeField(cx, tr.WelcomeAccentColor, 20, settingsAccentPicker(cx,
				func() uint32 { return draft.Get().accent },
				func(value uint32) { change(func(p *appearancePreferences) { p.accent = value }) })),
		}},
		core.View{Style: core.Style{Padding: core.Edges{Left: 20}}, Children: []core.Node{
			appearanceToggle(cx, draft, "toolWindowBackground", tr.SettingsToolWindowBackground, tr.SettingsToolWindowBackgroundHint,
				func(p *appearancePreferences) *bool { return &p.chrome.DifferentToolWindowBackground }),
		}},
		settingsUIFontFields(cx, draft),
	}
	fields = append(fields, w.settingsBackgroundFields(cx, draft)...)
	fields = append(fields, settingsSectionTitle(cx, tr.SettingsAccessibility), w.settingsZoom(cx, draft))
	fields = append(fields, settingsAccessibility(cx, draft)...)
	fields = append(fields, w.settingsChromeOptions(cx, draft)...)
	return settingsPage(cx, "settings.appearance", []func() string{tr.AppearanceAndBehavior, tr.Appearance}, fields...)
}

const appearanceThemeControlInset = 154

func appearanceThemeField(cx *core.Scope, label func() string, indent core.Points, controls ...core.Node) core.Node {
	const labelGap = 6
	field := formField(appearanceThemeControlInset-indent-labelGap, labelGap, settingsLabel(cx, settingsLabelWithColon(cx, label)), controls...)
	match := settingsSearchRow(cx, label, field)
	match.Style.Padding = core.Symmetric(0, 6)
	return core.View{Style: core.Style{AlignSelf: core.AlignStretch, Padding: core.Edges{Left: indent}}, Children: []core.Node{match}}
}

func settingsAccentPicker(cx *core.Scope, current func() uint32, choose func(uint32)) core.Node {
	tr := locales.For(cx)
	value := func() core.Color { return core.RGB(resolveAccentRGB(cx, current())) }
	customSelected := func() bool {
		color := current()
		if color == systemAccent {
			return false
		}
		for _, preset := range accentPresets {
			if preset.color == color {
				return false
			}
		}
		return true
	}
	custom := base.Popover{
		TestID: "settings.appearance.accent.custom", LabelFunc: tr.SettingsCustomAccent,
		Tooltip:   core.Text{ContentFunc: tr.SettingsCustomAccent},
		Placement: core.PlaceBottom, Align: core.AlignStart, Offset: 4, Margin: 6,
		Style: center.Merge(core.Style{Width: core.Pt(22), Height: core.Pt(22), CornerRadius: 11, BorderWidth: 1}),
		StyleFunc: func() core.Style {
			p := cx.Palette()
			style := core.Style{BorderColor: p.Border, FocusVisible: hoverStyle(cx).FocusVisible}
			if customSelected() {
				style.BorderColor, style.BorderWidth = p.Colors["strong"], 2
			}
			return style
		},
		Trigger: core.View{TestID: "settings.appearance.accent.swatch", Style: core.Style{Width: core.Pt(14), Height: core.Pt(14), CornerRadius: 7,
			Gradients: []core.Gradient{core.ConicGradient(0, core.RGB(0xe08855), core.RGB(0xa1a359),
				core.RGB(0x24a394), core.RGB(0x3871e1), core.RGB(0x955ae0), core.RGB(0xe08855))}},
			StyleFunc: func() core.Style {
				if customSelected() {
					return core.Style{Background: value()}
				}
				return core.Style{}
			}},
		PopupStyle: core.Style{Padding: core.All(12)},
		PopupStyleFunc: func() core.Style {
			return welcomeMenuSurface(cx).Merge(core.Style{MaxWidth: core.Pt(max(0, cx.Env().Window().Width-12))})
		},
		Children: []core.Node{ui.ColorPicker{TestID: "settings.appearance.accent.picker", Value: value, NoAlpha: true,
			OnChange: func(color core.Color, _ string) { choose(uint32(color) >> 8) }}},
	}
	return core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
		accentPicker(cx, "settings.appearance.accent", current, choose),
		custom,
	}}
}

func (w *workbench) editorSchemePicker(cx *core.Scope, id string, current func() string, custom func() map[string]importedEditorScheme, choose func(string)) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		tr := locales.For(cx)
		customSchemes := custom()
		schemes := []string{editorSchemeID(followSystem), editorSchemeID(islandsLight), editorSchemeID(islandsDark),
			editorSchemeID(highContrast), editorSchemeID(solarizedLight), editorSchemeID(solarizedDark)}
		customIDs := make([]string, 0, len(customSchemes))
		for id := range customSchemes {
			if _, builtIn := editorSchemeFromID(id); builtIn {
				continue
			}
			customIDs = append(customIDs, id)
		}
		slices.SortFunc(customIDs, func(a, b string) int { return strings.Compare(customSchemes[a].Name, customSchemes[b].Name) })
		schemes = append(schemes, customIDs...)
		labels := make([]func() string, len(schemes))
		for index, id := range schemes {
			scheme := id
			labels[index] = func() string { return editorSchemeName(scheme, customSchemes, tr) }
		}
		return w.welcomeSelect(cx, welcomePicker{
			id: id, label: tr.EditorColorScheme, options: labels, minWidth: 180,
			selected: func() int {
				index := slices.Index(schemes, current())
				if index < 0 {
					return 0
				}
				return index
			},
			choose: func(index int) { choose(schemes[index]) },
		})
	})
}

func (w *workbench) importEditorColorScheme(cx *core.Scope, d *settingsDialog) {
	if w.settings != d {
		return
	}
	d.editorSchemeConflict.Set(nil)
	d.editorSchemeImportGeneration++
	generation := d.editorSchemeImportGeneration
	tr := locales.For(cx)
	cx.PickFiles(core.PickFilesOptions{Title: tr.SettingsEditorSchemeImportTitle(),
		Types: []string{".icls", ".xml"}, TypesName: tr.SettingsEditorSchemeFileType()}, func(files []core.File, err error) {
		if err != nil {
			w.cx.Post(func() {
				if w.settings == d && d.editorSchemeImportGeneration == generation {
					d.message.Set(tr.SettingsEditorSchemeImportFailed(w.reason(err)))
				}
			})
			return
		}
		if len(files) == 0 || w.settings != d {
			return
		}
		file := files[0]
		go func() {
			data, readErr := readIdeaEditorSchemeFile(file)
			fallbackName := file.Name
			if fallbackName == "" {
				fallbackName = file.Path
			}
			fallbackName = editorSchemeFilenameName(fallbackName)
			var id string
			var scheme importedEditorScheme
			var applied int
			var parseErr error
			if readErr == nil {
				id, scheme, applied, parseErr = parseIdeaEditorScheme(data, fallbackName)
			}
			if readErr != nil {
				parseErr = readErr
			}
			w.cx.Post(func() {
				if w.settings != d || d.editorSchemeImportGeneration != generation {
					return
				}
				if parseErr != nil {
					d.message.Set(tr.SettingsEditorSchemeImportFailed(w.reason(parseErr)))
					return
				}
				schemes := cloneEditorSchemes(d.editorSchemes.Get())
				if existingID, exists, custom := editorSchemeNameConflict(scheme.Name, schemes, tr); exists {
					d.editorSchemeConflict.Set(&editorSchemeImportConflict{
						id: id, scheme: scheme, applied: applied, existingID: existingID, existingCustom: custom,
					})
					return
				}
				if _, exists := schemes[id]; exists {
					d.editorSchemeConflict.Set(&editorSchemeImportConflict{
						id: id, scheme: scheme, applied: applied, existingID: id, existingCustom: true,
					})
					return
				}
				scheme.Name = uniqueEditorSchemeImportName(scheme.Name, schemes, tr)
				w.applyImportedEditorScheme(cx, d, id, scheme, applied)
			})
		}()
	})
}

func (w *workbench) exportEditorColorScheme(cx *core.Scope, d *settingsDialog) {
	if w.settings != d {
		return
	}
	tr := locales.For(cx)
	id := d.appearance.Get().editorSchemeID
	scheme, ok := d.editorSchemes.Get()[id]
	if !ok {
		setting, builtIn := editorSchemeFromID(id)
		if !builtIn {
			d.message.Set(tr.SettingsEditorSchemeExportFailed("the selected scheme is unavailable"))
			return
		}
		scheme = w.builtInEditorSchemeForExport(id, setting, tr)
	}
	scheme = normalizeImportedEditorScheme(scheme)
	data, err := exportIdeaEditorScheme(scheme)
	if err != nil {
		d.message.Set(tr.SettingsEditorSchemeExportFailed(w.reason(err)))
		return
	}
	cx.SaveFile(core.SaveOptions{Name: editorSchemeExportFilename(scheme.Name), MIME: "application/xml", Data: data}, func(saved bool, path string, saveErr error) {
		w.cx.Post(func() {
			if w.settings != d {
				return
			}
			if saveErr != nil {
				d.message.Set(tr.SettingsEditorSchemeExportFailed(w.reason(saveErr)))
			} else if saved {
				d.message.Set(tr.SettingsEditorSchemeExported(scheme.Name))
			}
		})
	})
}

func (w *workbench) builtInEditorSchemeForExport(id string, setting appearanceSetting, tr locales.Messages) importedEditorScheme {
	if setting == followSystem {
		setting = w.preferredThemes.Get().Light
		if setting < islandsLight || setting > solarizedDark {
			setting = islandsLight
		}
	}
	theme, _ := workbenchTheme(setting, resolveAccentRGB(w.cx, w.accent.Get()), w.appearanceAccessibility.Get().RedGreenVision)
	palette := theme.Light
	if setting == islandsDark || setting == highContrast || setting == solarizedDark {
		palette = theme.Dark
	}
	scheme := importedEditorScheme{Name: editorSchemeName(id, nil, tr), Base: setting, Colors: make(map[string]core.Color)}
	for _, role := range ideaEditorColorNames {
		if color, exists := palette.Colors[role]; exists && color != 0 {
			scheme.Colors[role] = color
		}
	}
	if color, exists := palette.Colors["editorSurface"]; exists && color != 0 {
		scheme.Colors["editorSurface"] = color
	}
	scheme.DefaultColors = maps.Clone(scheme.Colors)
	scheme.DefaultAttributes = map[string]editorSchemeAttribute{}
	return scheme
}

func (w *workbench) importedUIThemePicker(cx *core.Scope, d *settingsDialog, change func(func(*appearancePreferences))) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		tr := locales.For(cx)
		themes := w.mergedUIThemes(d.uiThemes.Get())
		ids := availableIdeaUIThemeIDs(themes, d.uiThemePlugins.Get())
		ids = append([]string{""}, ids...)
		labels := make([]func() string, len(ids))
		for index, id := range ids {
			if id == "" {
				labels[index] = tr.SettingsUIThemeNone
				continue
			}
			name := themes[id].Name
			labels[index] = func() string { return name }
		}
		return w.welcomeSelect(cx, welcomePicker{
			id: "settings.appearance.uiTheme", label: tr.SettingsUITheme, options: labels, minWidth: 180,
			selected: func() int {
				index := slices.Index(ids, d.appearance.Get().uiThemeID)
				if index < 0 {
					return 0
				}
				return index
			},
			choose: func(index int) {
				id := ids[index]
				change(func(p *appearancePreferences) {
					p.uiThemeID = id
					if theme, ok := themes[id]; ok {
						p.theme = theme.Base
						p.sync = false
					}
				})
			},
		})
	})
}

func (w *workbench) uiThemePluginList(cx *core.Scope, d *settingsDialog,
	change func(func(*appearancePreferences))) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		tr := locales.For(cx)
		plugins := d.uiThemePlugins.Get()
		ids := make([]string, 0, len(plugins))
		for id := range plugins {
			ids = append(ids, id)
		}
		slices.SortFunc(ids, func(a, b string) int {
			if order := strings.Compare(plugins[a].Name, plugins[b].Name); order != 0 {
				return order
			}
			return strings.Compare(a, b)
		})
		rows := make([]core.Node, 0, len(ids))
		for _, id := range ids {
			plugin := plugins[id]
			rowID := "settings.appearance.uiThemePlugin." + ideaUIThemePluginKey(id)
			enabled := welcomeCheckbox(cx, rowID+".enabled", tr.SettingsUIThemePluginEnabled,
				func() bool { return d.uiThemePlugins.Get()[id].Enabled }, func(value bool) {
					w.setIdeaUIThemePluginEnabled(d, id, value, change)
				})
			remove := ui.Button{TestID: rowID + ".remove", TextFunc: tr.SettingsUIThemePluginRemove, Variant: ui.ButtonOutline,
				Style:   core.Style{Height: core.Pt(26), Padding: core.Symmetric(0, 8), CornerRadius: 4},
				OnPress: func() { w.removeIdeaUIThemePlugin(d, id, change) }}
			rows = append(rows, core.View{TestID: rowID, Style: row.Merge(core.Style{Gap: 8, MinHeight: core.Pt(32), Padding: core.Symmetric(0, 8)}),
				Children: []core.Node{
					core.View{Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
						core.Text{Content: plugin.Name, MaxLines: 1, Style: core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}},
						core.Text{ContentFunc: func() string { return tr.SettingsUIThemePluginThemes(strconv.Itoa(len(plugin.ThemeIDs))) },
							MaxLines: 1, Style: core.Style{Color: core.ColorTextMuted}},
					}}, enabled, remove,
				}})
		}
		return core.View{Style: core.Style{Gap: 4}, Children: rows}
	})
}

func (w *workbench) setIdeaUIThemePluginEnabled(d *settingsDialog, id string, enabled bool,
	change func(func(*appearancePreferences))) {
	plugins := maps.Clone(d.uiThemePlugins.Get())
	plugin, exists := plugins[id]
	if !exists || plugin.Enabled == enabled {
		return
	}
	plugin.Enabled = enabled
	plugins[id] = plugin
	d.uiThemePlugins.Set(plugins)
	selectedID := d.appearance.Get().uiThemeID
	if selectedID != "" && !ideaUIThemeAvailable(selectedID, d.uiThemes.Get(), plugins) {
		change(func(p *appearancePreferences) { p.uiThemeID = "" })
	}
}

func (w *workbench) removeIdeaUIThemePlugin(d *settingsDialog, id string,
	change func(func(*appearancePreferences))) {
	plugins := maps.Clone(d.uiThemePlugins.Get())
	plugin, exists := plugins[id]
	if !exists {
		return
	}
	delete(plugins, id)
	themes := maps.Clone(d.uiThemes.Get())
	for _, themeID := range plugin.ThemeIDs {
		if !ideaUIThemePluginOwnsAny(plugins, themeID) {
			delete(themes, themeID)
		}
	}
	d.uiThemePlugins.Set(plugins)
	d.uiThemes.Set(themes)
	selectedID := d.appearance.Get().uiThemeID
	if selectedID != "" && !ideaUIThemeAvailable(selectedID, themes, plugins) {
		change(func(p *appearancePreferences) { p.uiThemeID = "" })
	}
}

func (w *workbench) importIdeaUITheme(cx *core.Scope, d *settingsDialog) {
	if w.settings != d {
		return
	}
	d.uiThemeImportGeneration++
	generation := d.uiThemeImportGeneration
	tr := locales.For(cx)
	cx.PickFiles(core.PickFilesOptions{Title: tr.SettingsUIThemeImportTitle(),
		Types: []string{".theme.json", ".jar", ".zip"}, TypesName: tr.SettingsUIThemeFileType()}, func(files []core.File, err error) {
		if err != nil {
			w.cx.Post(func() {
				if w.settings == d && d.uiThemeImportGeneration == generation {
					d.message.Set(tr.SettingsUIThemeImportFailed(w.reason(err)))
				}
			})
			return
		}
		if len(files) == 0 || w.settings != d {
			return
		}
		file := files[0]
		go func() {
			data, readErr := readThemeFile(file, maxIdeaUIThemeFileBytes)
			path := file.Name
			if path == "" {
				path = file.Path
			}
			themes := map[string]importedIdeaUITheme(nil)
			applied := 0
			var parseErr error
			if readErr == nil {
				themes, applied, parseErr = parseIdeaUIThemeFile(path, data)
			} else {
				parseErr = readErr
			}
			w.cx.Post(func() {
				if w.settings != d || d.uiThemeImportGeneration != generation {
					return
				}
				if parseErr != nil {
					d.message.Set(tr.SettingsUIThemeImportFailed(w.reason(parseErr)))
					return
				}
				stored := maps.Clone(d.uiThemes.Get())
				ids := ideaUIThemePluginThemeIDs(themes)
				for _, id := range ids {
					theme := themes[id]
					if _, exists := stored[id]; !exists {
						theme.Name = uniqueIdeaUIThemeName(theme.Name, stored)
						stored[id] = theme
					}
				}
				selectedID := ids[0]
				plugins := maps.Clone(d.uiThemePlugins.Get())
				pluginName := uniqueIdeaUIThemePluginName(ideaUIThemePluginName(path, themes), ideaUIThemePluginID(data), plugins)
				plugins[ideaUIThemePluginID(data)] = importedIdeaUIThemePlugin{
					Name: pluginName, ThemeIDs: slices.Clone(ids), Enabled: true,
				}
				d.uiThemes.Set(stored)
				d.uiThemePlugins.Set(plugins)
				selected := stored[selectedID]
				d.appearance.Update(func(p appearancePreferences) appearancePreferences {
					p.theme, p.uiThemeID, p.sync = selected.Base, selectedID, false
					return p
				})
				d.message.Set(tr.SettingsUIThemeImported(selected.Name, strconv.Itoa(applied)))
			})
		}()
	})
}

func (w *workbench) preferredThemePicker(cx *core.Scope, draft *core.Signal[appearancePreferences], change func(func(*appearancePreferences))) core.Node {
	tr := locales.For(cx)
	open := core.NewSignal(cx, false)
	ref := new(core.Ref)
	enabled := func() bool { return draft.Get().sync }
	close := func() { open.Set(false) }
	trigger := core.View{TestID: "settings.appearance.preferred", Ref: ref, Role: core.RoleButton,
		LabelFunc: tr.SettingsPreferredThemes, Tooltip: core.Text{ContentFunc: tr.SettingsPreferredThemesHint},
		Style:     center.Merge(core.Style{Width: core.Pt(24), Height: core.Pt(24), CornerRadius: 6, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style { return hoverStyle(cx) }, Disabled: func() bool { return !enabled() },
		ShowsExpanded: true, Expanded: func() bool { return enabled() && open.Get() },
		OnPress:  func(core.PressEvent) { open.Set(!open.Get()) },
		Children: []core.Node{icons.View(icons.Settings, 14, nil)},
	}
	cx.Effect(func() {
		if !enabled() {
			close()
		}
	})
	return core.Group{trigger, core.Show{When: func() bool { return enabled() && open.Get() }, Then: func(cx *core.Scope) core.Node {
		choice := func(id string, label func() string, dark bool) core.Node {
			return labeledField(202, label,
				w.themePicker(cx, id, label, func() appearanceSetting { return draft.Get().preferred.theme(dark) }, nil,
					func(value appearanceSetting) {
						change(func(p *appearancePreferences) {
							if dark {
								p.preferred.Dark = value
							} else {
								p.preferred.Light = value
							}
						})
					}, 180))
		}
		return core.Overlay{TestID: "settings.appearance.preferred.popup", LabelFunc: tr.SettingsPreferredThemes, Role: core.RoleGroup,
			Anchor: ref, Placement: core.PlaceBottom, Align: core.AlignStart, Offset: 4, Margin: 6, HoldToRoom: true,
			OnCancel: func() { close(); ref.Focus() }, OnPressOutside: func(core.Point) { close() },
			Style: core.Style{Width: core.Pt(440), CornerRadius: 10, BorderWidth: 1},
			StyleFunc: func() core.Style {
				p := cx.Palette()
				return core.Style{MaxWidth: core.Pt(max(0, cx.Env().Window().Width-12)), Background: p.Colors["popup"],
					Color: p.Colors["strong"], BorderColor: p.Colors["popupBorder"],
					Shadows: []core.BoxShadow{ui.Shadow(0, 6, 20, 0, p.Colors["popupShadow"])}}
			},
			Children: []core.Node{core.Scroll{Style: core.Style{FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)}, Children: []core.Node{
				core.View{Style: core.Style{Padding: core.Symmetric(8, 12), Gap: 4}, Children: []core.Node{
					choice("settings.appearance.preferred.light", tr.SettingsPreferredLightTheme, false),
					choice("settings.appearance.preferred.dark", tr.SettingsPreferredDarkTheme, true),
				}},
			}}},
		}
	}}}
}
