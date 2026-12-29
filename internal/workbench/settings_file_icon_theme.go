package workbench

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"path/filepath"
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

const (
	fileIconThemeControl  = "settings.appearance.fileIconTheme"
	fileIconThemesPage    = "plugins"
	fileIconThemePageBase = fileIconThemesPage + ".file-icon-theme."
)

type fileIconThemeChoice struct{ id, name string }

func fileIconThemeChoices(state fileIconThemeSettings) []fileIconThemeChoice {
	choices := make([]fileIconThemeChoice, 0, len(state.Themes))
	for id, theme := range state.Themes {
		choices = append(choices, fileIconThemeChoice{id, theme.Theme.Name})
	}
	slices.SortFunc(choices, func(a, b fileIconThemeChoice) int {
		if order := strings.Compare(strings.ToLower(a.name), strings.ToLower(b.name)); order != 0 {
			return order
		}
		return strings.Compare(a.id, b.id)
	})
	return choices
}

func (w *workbench) settingsFileIconThemeRow(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	choices := core.NewMemoFunc(cx, func() []fileIconThemeChoice {
		return fileIconThemeChoices(w.mergedFileIconThemes(d.fileIconThemes.Get()))
	}, slices.Equal)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		options := choices.Get()
		if len(options) == 0 {
			return nil
		}
		labels := []func() string{tr.SettingsFileIconThemeDefault}
		for _, option := range options {
			labels = append(labels, func() string { return option.name })
		}
		return appearanceThemeField(cx, tr.SettingsFileIconTheme, 20, w.welcomeSelect(cx, welcomePicker{
			id: fileIconThemeControl, label: tr.SettingsFileIconTheme, options: labels, minWidth: 180,
			selected: func() int {
				id := d.fileIconThemes.Get().Selected
				return 1 + slices.IndexFunc(options, func(option fileIconThemeChoice) bool { return option.id == id })
			},
			choose: func(index int) {
				id := ""
				if index > 0 && index <= len(options) {
					id = options[index-1].id
				}
				d.selectFileIconTheme(id)
			},
		}))
	})
}

func (d *settingsDialog) selectFileIconTheme(id string) {
	d.fileIconThemes.Update(func(s fileIconThemeSettings) fileIconThemeSettings {
		s.Selected = id
		return s
	})
}

func (w *workbench) fileIconThemesView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	button := core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 4}
	choices := core.NewMemoFunc(cx, func() []fileIconThemeChoice {
		return fileIconThemeChoices(d.fileIconThemes.Get())
	}, slices.Equal)
	return settingsPage(cx, "settings.plugins", []func() string{tr.WelcomePlugins},
		ui.Button{TestID: "settings.plugins.fileIconThemes.import", TextFunc: tr.SettingsFileIconThemeImport,
			Variant: ui.ButtonOutline, Style: button, OnPress: func() { w.importFileIconTheme(cx, d) }},
		core.Dynamic(func(cx *core.Scope) core.Node {
			var rows []core.Node
			for _, choice := range choices.Get() {
				active := func() bool { return d.fileIconThemes.Get().Selected == choice.id }
				action := func() string {
					if active() {
						return tr.SettingsFileIconThemeUseDefault()
					}
					return tr.SettingsFileIconThemeApply()
				}
				rows = append(rows, core.View{TestID: "settings.plugins.fileIconTheme." + choice.id,
					Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
						settingsLabel(cx, func() string { return choice.name }),
						ui.Button{TestID: "settings.plugins.fileIconThemes.select", TextFunc: action,
							Variant: ui.ButtonOutline, Style: button, OnPress: func() {
								if active() {
									d.selectFileIconTheme("")
								} else {
									d.selectFileIconTheme(choice.id)
								}
							}},
						ui.Button{TestID: "settings.plugins.fileIconThemes.remove", TextFunc: tr.SettingsUIThemePluginRemove,
							Variant: ui.ButtonOutline, Style: button, OnPress: func() {
								d.updateFileIconThemes(func(s *fileIconThemeSettings) {
									delete(s.Themes, choice.id)
									if s.Selected == choice.id {
										s.Selected = ""
									}
								})
							}},
					}})
			}
			return core.View{Style: core.Style{Gap: 6}, Children: rows}
		}),
	)
}

func fileIconThemeSections(tr locales.Messages, state fileIconThemeSettings, query string, matches map[string]bool) base.TreeItem {
	plugins := base.TreeItem{ID: fileIconThemesPage, Label: tr.WelcomePlugins()}
	if slices.ContainsFunc([]string{
		tr.SettingsFileIconThemeImport(), locales.In("en").SettingsFileIconThemeImport(),
		tr.PluginTabMarketplace(), locales.In("en").PluginTabMarketplace(),
		tr.PluginInstallFromDisk(), locales.In("en").PluginInstallFromDisk(),
		tr.PluginLinkLocal(), locales.In("en").PluginLinkLocal(),
		"marketplace", "plugin", "extension", "插件",
	},
		func(term string) bool { return strings.Contains(strings.ToLower(term), query) }) {
		matches[plugins.ID] = true
	}
	for _, choice := range fileIconThemeChoices(state) {
		theme := state.Themes[choice.id].Theme
		if len(theme.Settings) == 0 {
			continue
		}
		id := fileIconThemePageBase + choice.id
		plugins.Children = append(plugins.Children, base.TreeItem{ID: id, Label: choice.name})
		terms := make([]string, 0)
		for _, group := range theme.Groups {
			terms = append(terms, group.Name)
		}
		for _, choice := range theme.Choices {
			terms = append(terms, choice.Name)
		}
		for _, section := range theme.Settings {
			terms = append(terms, section.Title)
			for _, field := range section.Items {
				terms = append(terms, field.Label, field.Hint)
			}
		}
		if slices.ContainsFunc(terms, func(term string) bool { return strings.Contains(strings.ToLower(term), query) }) {
			matches[id] = true
		}
	}
	return plugins
}

func (w *workbench) importFileIconTheme(cx *core.Scope, d *settingsDialog) {
	d.fileIconImportGeneration++
	generation := d.fileIconImportGeneration
	tr := locales.For(cx)
	current := func() bool { return w.settings == d && d.fileIconImportGeneration == generation }
	report := func(err error) { d.message.Set(tr.SettingsFileIconThemeImportFailed(w.reason(err))) }
	cx.PickFiles(core.PickFilesOptions{Title: tr.SettingsFileIconThemeImportTitle(),
		Types: []string{".zip", ".oiplugin"}, TypesName: tr.SettingsFileIconThemeFileType()}, func(files []core.File, err error) {
		if !current() {
			return
		}
		if err != nil {
			report(err)
			return
		}
		if len(files) == 0 {
			return
		}
		file := files[0]
		go func() {
			name := file.Name
			if name == "" {
				name = filepath.Base(file.Path)
			}
			data, err := readThemeFile(file, icons.MaxFileIconThemeArchiveBytes)
			var themes []icons.FileIconTheme
			var digest [sha256.Size]byte
			if err == nil {
				themes, err = icons.ParseFileIconThemePackage(name, data)
				digest = sha256.Sum256(data)
			}
			w.cx.Post(func() {
				if !current() {
					return
				}
				if err != nil {
					report(err)
					return
				}
				d.updateFileIconThemes(func(s *fileIconThemeSettings) {
					for index, theme := range themes {
						id := fmt.Sprintf("%x.%d", digest, index)
						if _, exists := s.Themes[id]; !exists {
							theme.Name = uniqueFileIconThemeName(theme.Name, tr.SettingsFileIconThemeDefault(), s.Themes)
							s.Themes[id] = importedFileIconTheme{Theme: theme}
						}
						if s.Selected == "" {
							s.Selected = id
						}
					}
				})
				d.message.Set(tr.SettingsFileIconThemeImported(strconv.Itoa(len(themes))))
			})
		}()
	})
}

func uniqueFileIconThemeName(name, builtin string, themes map[string]importedFileIconTheme) string {
	names := make([]string, 0, len(themes)+1)
	names = append(names, builtin)
	for _, theme := range themes {
		names = append(names, theme.Theme.Name)
	}
	for candidate, suffix := name, 2; ; suffix++ {
		if !slices.ContainsFunc(names, func(other string) bool { return strings.EqualFold(candidate, other) }) {
			return candidate
		}
		candidate = fmt.Sprintf("%s (%d)", name, suffix)
	}
}

func (w *workbench) settingsFileIconThemeOptions(cx *core.Scope, d *settingsDialog, id string) core.Node {
	active := core.NewMemoFunc(cx, func() icons.FileIconTheme {
		return d.fileIconThemes.Get().Themes[id].Theme
	}, func(a, b icons.FileIconTheme) bool { return reflect.DeepEqual(a, b) })
	return core.Dynamic(func(cx *core.Scope) core.Node {
		theme := active.Get()
		if len(theme.Settings) == 0 {
			return w.fileIconThemesView(cx, d)
		}
		current := func() icons.FileIconThemeOptions { return d.fileIconThemes.Get().Themes[id].Options }
		change := func(update func(*icons.FileIconThemeOptions)) { d.changeFileIconThemeOptions(id, update) }
		var sections []core.Node
		for i, section := range theme.Settings {
			var children []core.Node
			for j, item := range section.Items {
				fieldID := fmt.Sprintf("settings.fileIconTheme.options.%d.%d", i, j)
				if field := w.fileIconThemeOption(cx, fieldID, item, theme, current, change); field != nil {
					children = append(children, field)
				}
			}
			if len(children) > 0 {
				title := func() string { return section.Title }
				if section.Title == "" {
					title = locales.For(cx).SettingsFileIconThemeOptions
				}
				sections = append(sections, editorSettingsSection(cx, title, len(sections) == 0, children...))
			}
		}
		return settingsPage(cx, "settings.fileIconTheme", []func() string{locales.For(cx).WelcomePlugins, func() string { return theme.Name }}, sections...)
	})
}

func (d *settingsDialog) changeFileIconThemeOptions(id string, update func(*icons.FileIconThemeOptions)) {
	d.updateFileIconThemes(func(s *fileIconThemeSettings) {
		current, ok := s.Themes[id]
		if ok {
			update(&current.Options)
			s.Themes[id] = current
		}
	})
}

func (w *workbench) fileIconThemeOption(cx *core.Scope, id string, field icons.FileIconThemeSetting, theme icons.FileIconTheme,
	current func() icons.FileIconThemeOptions, change func(func(*icons.FileIconThemeOptions))) core.Node {
	tr := locales.For(cx)
	labels := map[string]func() string{
		icons.HideFilesOption: tr.SettingsFileIconThemeHideFiles, icons.HideFoldersOption: tr.SettingsFileIconThemeHideFolders,
		icons.HideUIIconsOption: tr.SettingsFileIconThemeHideUIIcons, icons.HidePSIIconsOption: tr.SettingsFileIconThemeHideSymbolIcons,
		icons.HollowFoldersOption: tr.SettingsFileIconThemeHollowFolders, icons.OpacityOption: tr.SettingsFileIconThemeOpacity,
		icons.IconSizeOption: tr.SettingsFileIconThemeSize, icons.RowHeightOption: tr.SettingsFileIconThemeRowHeight,
		icons.GroupsOption: tr.SettingsFileIconThemeGroups, icons.SaturationOption: tr.SettingsFileIconThemeSaturation,
		icons.AccentOption: tr.SettingsFileIconThemeAccent, icons.MonochromeOption: tr.SettingsFileIconThemeMonochrome,
	}
	label := labels[field.Option]
	choiceIndex := slices.IndexFunc(theme.Choices, func(c icons.FileIconThemeChoice) bool { return c.ID == field.Choice })
	if field.Label != "" {
		label = func() string { return field.Label }
	} else if field.Option == icons.ChoiceOption && choiceIndex >= 0 {
		label = func() string { return theme.Choices[choiceIndex].Name }
	} else if field.Invert && field.Option == icons.HideFilesOption {
		label = tr.SettingsFileIconThemeShowFiles
	} else if field.Invert && field.Option == icons.HideFoldersOption {
		label = tr.SettingsFileIconThemeShowFolders
	}
	if label == nil {
		return nil
	}
	line := func(height core.Points, children ...core.Node) core.Node {
		return core.View{Style: row.Merge(core.Style{MinHeight: core.Pt(height), Gap: 8, Wrap: core.Wrap, AlignContent: core.AlignCenter}), Children: children}
	}
	var control core.Node
	switch field.Option {
	case icons.HideFilesOption, icons.HideFoldersOption, icons.HideUIIconsOption, icons.HidePSIIconsOption, icons.HollowFoldersOption:
		control = line(26, settingsCheckbox(cx, id, label, func() bool {
			return current().Toggles[field.Option] != field.Invert
		}, func(on bool) {
			change(func(o *icons.FileIconThemeOptions) {
				value := on != field.Invert
				o.Toggles = changedIconOption(o.Toggles, field.Option, value, value)
			})
		}))
	case icons.ChoiceOption:
		if choiceIndex < 0 {
			return nil
		}
		choice := theme.Choices[choiceIndex]
		options := make([]func() string, 0, len(choice.Options))
		for _, option := range choice.Options {
			options = append(options, func() string { return option.Name })
		}
		control = line(32, settingsLabel(cx, settingsLabelWithColon(cx, label)), w.welcomeSelect(cx, welcomePicker{
			id: id, label: label, options: options, minWidth: 64,
			selected: func() int { return choice.Index(current()) }, choose: func(index int) {
				change(func(o *icons.FileIconThemeOptions) {
					picked := choice.Options[index].ID
					o.Choices = changedIconOption(o.Choices, choice.ID, picked, picked != choice.Default)
				})
			},
		}))
	case icons.GroupsOption:
		groups := theme.Groups
		if len(groups) == 0 {
			return nil
		}
		columns := max(1, field.Columns)
		var rows []core.Node
		if field.Label != "" {
			rows = append(rows, settingsLabel(cx, label))
		}
		for groupRow := range slices.Chunk(groups, columns) {
			var cells []core.Node
			for _, group := range groupRow {
				check := welcomeCheckbox(cx, id+"."+group.ID, func() string { return group.Name },
					func() bool { return group.Checked(current()) }, func(on bool) {
						change(func(o *icons.FileIconThemeOptions) {
							o.Groups = changedIconOption(o.Groups, group.ID, on, on != group.Checked(icons.FileIconThemeOptions{}))
						})
					})
				cells = append(cells, core.View{Style: core.Style{FlexBasis: core.Pt(0), FlexGrow: 1}, Children: []core.Node{check}})
			}
			rows = append(rows, core.View{Style: row.Merge(core.Style{Gap: 24, MinHeight: core.Pt(24)}), Children: cells})
		}
		control = core.View{Style: core.Style{Gap: 2}, Children: rows}
	case icons.AccentOption, icons.MonochromeOption:
		fallback, _ := field.Default.(string)
		value := func() string { return current().Color(field.Option) }
		set := func(hex string) {
			change(func(o *icons.FileIconThemeOptions) {
				o.Colors = changedIconOption(o.Colors, field.Option, hex, hex != "")
			})
		}
		control = line(28,
			welcomeCheckbox(cx, id, label, func() bool { return value() != "" }, func(on bool) {
				if on {
					set(fallback)
				} else {
					set("")
				}
			}),
			core.Show{When: func() bool { return value() != "" }, Then: func(cx *core.Scope) core.Node {
				return fileIconColorPicker(cx, id, label, value, fallback, set)
			}},
		)
	default:
		low, high := icons.FileIconThemeNumberRange(field.Option)
		if high == 0 {
			return nil
		}
		fallback := low
		if suggested, ok := field.Default.(float64); ok && suggested >= float64(low) && suggested <= float64(high) {
			fallback = int(suggested)
		}
		enabled := func() bool { _, set := current().Number(field.Option); return set }
		set := func(n int, keep bool) {
			change(func(o *icons.FileIconThemeOptions) { o.Numbers = changedIconOption(o.Numbers, field.Option, n, keep) })
		}
		control = line(28,
			welcomeCheckbox(cx, id, label, enabled, func(on bool) { set(fallback, on) }),
			core.Show{When: enabled, Then: func(cx *core.Scope) core.Node {
				value := func() int { n, _ := current().Number(field.Option); return n }
				number := settingsInteger(cx, id+".value", label, low, high, value, func(n int) { set(n, true) }, nil)
				unit := "px"
				switch field.Option {
				case icons.OpacityOption:
					unit = "%"
				case icons.SaturationOption:
					return number
				}
				return core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
					number, core.Text{Content: unit, Style: core.Style{Color: core.ColorTextMuted}},
				}}
			}},
		)
	}
	if field.Hint != "" {
		return settingsCheckboxHint(cx, control, func() string { return field.Hint })
	}
	return control
}

func fileIconColorPicker(cx *core.Scope, id string, label func() string, value func() string, fallback string, set func(string)) core.Node {
	color := func() core.Color { return icons.FileIconThemeColor(value()) }
	defaultSelected := func() bool { return strings.EqualFold(value(), fallback) }
	swatch := center.Merge(core.Style{Width: core.Pt(22), Height: core.Pt(22), CornerRadius: 11, BorderWidth: 1})
	dot := core.Style{Width: core.Pt(14), Height: core.Pt(14), CornerRadius: 7}
	outline := func(selected bool) core.Style {
		p := cx.Palette()
		look := core.Style{BorderColor: p.Border, FocusVisible: hoverStyle(cx).FocusVisible}
		if selected {
			look.BorderWidth, look.BorderColor = 2, p.Colors["strong"]
		}
		return look
	}
	return core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
		base.Button{TestID: id + ".default", LabelFunc: locales.For(cx).SettingsFileIconThemeDefault,
			OnPress:   func(core.PressEvent) { set(fallback) },
			Style:     swatch,
			StyleFunc: func() core.Style { return outline(defaultSelected()) },
			Children:  []core.Node{core.View{Style: dot.Merge(core.Style{Background: icons.FileIconThemeColor(fallback)})}},
		},
		base.Popover{TestID: id + ".color", LabelFunc: label, Placement: core.PlaceBottom, Align: core.AlignStart, Offset: 4, Margin: 6,
			Style:     swatch,
			StyleFunc: func() core.Style { return outline(!defaultSelected()) },
			Trigger: core.View{Style: dot, StyleFunc: func() core.Style {
				if defaultSelected() {
					return core.Style{Gradients: []core.Gradient{core.ConicGradient(0, core.RGB(0xe08855), core.RGB(0xa1a359),
						core.RGB(0x24a394), core.RGB(0x3871e1), core.RGB(0x955ae0), core.RGB(0xe08855))}}
				}
				return core.Style{Background: color()}
			}},
			PopupStyle: core.Style{Padding: core.All(12)}, PopupStyleFunc: func() core.Style { return welcomeMenuSurface(cx) },
			Children: []core.Node{ui.ColorPicker{TestID: id + ".picker", Value: color, NoAlpha: true,
				OnChange: func(value core.Color, _ string) { set(fmt.Sprintf("#%06x", uint32(value)>>8)) }}},
		},
	}}
}

func changedIconOption[T any](options map[string]T, key string, value T, keep bool) map[string]T {
	next := make(map[string]T, len(options)+1)
	maps.Copy(next, options)
	if keep {
		next[key] = value
	} else {
		delete(next, key)
	}
	if len(next) == 0 {
		return nil
	}
	return next
}
