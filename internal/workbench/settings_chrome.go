package workbench

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/locales"
)

type navigationBarPosition uint8

const (
	navigationInStatusBar navigationBarPosition = iota
	navigationAtTop
	navigationHidden
)

type antialiasingMode uint8

const (
	antialiasingSubpixel antialiasingMode = iota
	antialiasingGreyscale
	antialiasingNone
)

type chromePreferences struct {
	MainToolbar, StatusBar, ToolWindowBars, ProjectColors bool
	FullPathInTitle, DifferentToolWindowBackground        bool
	SmallTreeIndents, HideToolWindowBadges, Widescreen    bool
	RememberToolWindowSizes                               bool
	DndWithAltOnly, HideMenuIcons, MainMenuAlt            bool
	ToggleToolWindowsOnShortcut                           bool
	ProjectColorStrength                                  int
	IDEAntialiasing, EditorAntialiasing                   antialiasingMode
	Navigation                                            navigationBarPosition
}

func (p chromePreferences) projectColorStrength() int {
	if p.ProjectColorStrength <= 0 {
		return 100
	}
	return min(100, max(1, p.ProjectColorStrength))
}

var defaultChromePreferences = chromePreferences{
	MainToolbar: true, StatusBar: true, ToolWindowBars: true, ProjectColors: true,
}

func (w *workbench) settingsChromeOptions(cx *core.Scope, draft *core.Signal[appearancePreferences]) []core.Node {
	tr := locales.For(cx)
	toggle := func(id string, label, hint func() string, field func(*appearancePreferences) *bool) core.Node {
		return appearanceToggle(cx, draft, id, label, hint, field)
	}
	navigation := w.welcomeSelect(cx, welcomePicker{
		id: "settings.appearance.navigationBar", label: tr.SettingsNavigationBar, minWidth: 180,
		options:  []func() string{tr.SettingsStatusBar, tr.SettingsNavigationTop, tr.SettingsNavigationHidden},
		selected: func() int { return int(draft.Get().chrome.Navigation) },
		choose: func(index int) {
			draft.Update(func(p appearancePreferences) appearancePreferences {
				p.chrome.Navigation = navigationBarPosition(index)
				return p
			})
		},
	})
	aaPicker := func(id string, label func() string, field func(*chromePreferences) *antialiasingMode) core.Node {
		return labeledField(110, label, w.welcomeSelect(cx, welcomePicker{
			id: "settings.appearance." + id, label: label, minWidth: 180,
			options: []func() string{tr.SettingsAntialiasingSubpixel, tr.SettingsAntialiasingGreyscale, tr.SettingsAntialiasingNone},
			selected: func() int {
				c := draft.Get().chrome
				return min(int(antialiasingNone), int(*field(&c)))
			},
			choose: func(index int) {
				draft.Update(func(p appearancePreferences) appearancePreferences {
					*field(&p.chrome) = antialiasingMode(index)
					return p
				})
			},
		}))
	}
	noProjectColors := func() bool { return !draft.Get().chrome.ProjectColors }
	twoColGrid := func(left, right []core.Node) core.Node {
		return core.View{
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignStart, Gap: 24, AlignSelf: core.AlignStretch, Wrap: core.Wrap},
			Children: []core.Node{
				core.View{Style: core.Style{Direction: core.Column, Gap: 8, FlexGrow: 1, FlexBasis: core.Pt(250), MinWidth: core.Pt(220)}, Children: left},
				core.View{Style: core.Style{Direction: core.Column, Gap: 8, FlexGrow: 1, FlexBasis: core.Pt(250), MinWidth: core.Pt(220)}, Children: right},
			},
		}
	}
	projectColorStrengthControl := core.View{
		Style: row.Merge(core.Style{Gap: 8, AlignItems: core.AlignCenter}),
		Children: []core.Node{
			ui.Slider{
				TestID:    "settings.appearance.projectColorStrength.slider",
				LabelFunc: tr.SettingsProjectColorStrength,
				Min:       1,
				Max:       100,
				Step:      1,
				Disabled:  noProjectColors,
				Value:     func() float64 { return float64(draft.Get().chrome.projectColorStrength()) },
				OnChange: func(value float64) {
					draft.Update(func(p appearancePreferences) appearancePreferences {
						p.chrome.ProjectColorStrength = int(value + 0.5)
						return p
					})
				},
				Style: core.Style{Width: core.Pt(110)},
			},
			settingsInteger(cx, "settings.appearance.projectColorStrength", tr.SettingsProjectColorStrength, 1, 100,
				func() int { return draft.Get().chrome.projectColorStrength() },
				func(value int) {
					draft.Update(func(p appearancePreferences) appearancePreferences {
						p.chrome.ProjectColorStrength = value
						return p
					})
				}, noProjectColors),
			core.Text{Content: "%", StyleFunc: ui.Colored(role(cx, "textMuted"))},
		},
	}
	uiOptionsGrid := twoColGrid(
		[]core.Node{
			toggle("mainToolbar", tr.SettingsShowMainToolbar, nil, func(p *appearancePreferences) *bool { return &p.chrome.MainToolbar }),
			toggle("statusBar", tr.SettingsShowStatusBar, nil, func(p *appearancePreferences) *bool { return &p.chrome.StatusBar }),
			labeledField(110, tr.SettingsNavigationBar, navigation),
			toggle("compact", tr.CompactMode, tr.SettingsCompactHint, func(p *appearancePreferences) *bool { return &p.compact }),
			toggle("fullPathInTitle", tr.SettingsFullWindowPath, nil, func(p *appearancePreferences) *bool { return &p.chrome.FullPathInTitle }),
			toggle("projectColors", tr.SettingsProjectColors, tr.SettingsProjectColorsHint, func(p *appearancePreferences) *bool { return &p.chrome.ProjectColors }),
			core.View{Style: core.Style{Padding: core.Edges{Left: 20}}, Children: []core.Node{
				labeledField(160, tr.SettingsProjectColorStrength, projectColorStrengthControl),
			}},
		},
		[]core.Node{
			toggle("dndWithAltOnly", tr.SettingsDndWithAltOnly, tr.SettingsDndWithAltOnlyHint, func(p *appearancePreferences) *bool { return &p.chrome.DndWithAltOnly }),
			toggle("smallTreeIndents", tr.SettingsSmallTreeIndents, tr.SettingsSmallTreeIndentsHint, func(p *appearancePreferences) *bool { return &p.chrome.SmallTreeIndents }),
			welcomeCheckbox(cx, "settings.appearance.menuIcons", tr.SettingsMenuIcons,
				func() bool { return !draft.Get().chrome.HideMenuIcons }, func(value bool) {
					draft.Update(func(p appearancePreferences) appearancePreferences { p.chrome.HideMenuIcons = !value; return p })
				}),
			toggle("mainMenuAlt", tr.SettingsMainMenuAlt, tr.SettingsMainMenuAltHint, func(p *appearancePreferences) *bool { return &p.chrome.MainMenuAlt }),
			toggle("separateWindow", tr.SettingsSeparateWindow, tr.SettingsSeparateWindowHint, func(p *appearancePreferences) *bool { return &p.separateWindow }),
		},
	)
	toolWindowsGrid := twoColGrid(
		[]core.Node{
			toggle("toolWindowBars", tr.SettingsShowToolWindowBars, nil, func(p *appearancePreferences) *bool { return &p.chrome.ToolWindowBars }),
			toggle("toolNames", tr.ShowToolNames, nil, func(p *appearancePreferences) *bool { return &p.toolNames }),
			settingsCheckboxHint(cx,
				welcomeCheckbox(cx, "settings.appearance.toolBadges", tr.SettingsToolWindowBadges,
					func() bool { return !draft.Get().chrome.HideToolWindowBadges }, func(value bool) {
						draft.Update(func(p appearancePreferences) appearancePreferences { p.chrome.HideToolWindowBadges = !value; return p })
					}),
				tr.SettingsToolWindowBadgesHint),
		},
		[]core.Node{
			toggle("widescreen", tr.SettingsWidescreenToolWindows, tr.SettingsWidescreenHint, func(p *appearancePreferences) *bool { return &p.chrome.Widescreen }),
			toggle("rememberToolSizes", tr.SettingsRememberToolWindowSizes, tr.SettingsRememberToolWindowSizesHint,
				func(p *appearancePreferences) *bool { return &p.chrome.RememberToolWindowSizes }),
			toggle("toggleToolWindowsOnShortcut", tr.SettingsToggleToolWindowsOnShortcut, tr.SettingsToggleToolWindowsOnShortcutHint,
				func(p *appearancePreferences) *bool { return &p.chrome.ToggleToolWindowsOnShortcut }),
		},
	)
	return []core.Node{
		settingsSectionTitle(cx, tr.SettingsUIOptions),
		uiOptionsGrid,
		settingsSectionTitle(cx, tr.SettingsAntialiasing),
		aaPicker("ideAntialiasing", tr.SettingsAntialiasingIDE, func(c *chromePreferences) *antialiasingMode { return &c.IDEAntialiasing }),
		aaPicker("editorAntialiasing", tr.SettingsAntialiasingEditor, func(c *chromePreferences) *antialiasingMode { return &c.EditorAntialiasing }),
		settingsSectionTitle(cx, tr.ToolWindows),
		toolWindowsGrid,
	}
}

func (w *workbench) treeIndent(regular core.Points) core.Points {
	if w.chromePreferences.Get().SmallTreeIndents {
		return 10
	}
	return regular
}

func appearanceToggle(cx *core.Scope, draft *core.Signal[appearancePreferences], id string, label, hint func() string,
	field func(*appearancePreferences) *bool) core.Node {
	check := welcomeCheckbox(cx, "settings.appearance."+id, label,
		func() bool {
			prefs := draft.Get()
			return *field(&prefs)
		},
		func(value bool) {
			draft.Update(func(p appearancePreferences) appearancePreferences {
				*field(&p) = value
				return p
			})
		})
	if hint == nil {
		return check
	}
	return settingsCheckboxHint(cx, check, hint)
}

func settingsCheckboxHint(cx *core.Scope, check core.Node, hint func() string) core.Node {
	return core.View{Style: core.Style{Gap: 3, MaxWidth: core.Pct(100)}, Children: []core.Node{
		check,
		core.Text{ContentFunc: hint, Style: core.Style{FontSize: labelSize, Margin: core.Edges{Left: 24}},
			StyleFunc: ui.Colored(role(cx, "textMuted"))},
	}}
}

func (w *workbench) toolWindowSurface(cx *core.Scope) core.Color {
	p := cx.Palette()
	if w.chromePreferences.Get().DifferentToolWindowBackground {
		return p.Colors["raised"]
	}
	return p.Surface
}
