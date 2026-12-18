package workbench

import (
	"slices"
	"strconv"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) customizePage(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	syncWithOS := func() bool { return w.currentAppearance() == followSystem }
	return core.Scroll{TestID: "welcome-customize-page", Style: fill, Children: []core.Node{
		core.View{Style: core.Style{Padding: core.Symmetric(28, 32), Gap: 24, AlignItems: core.AlignStart, LineHeightEm: 1.4}, Children: []core.Node{
			welcomeSection(cx, tr.WelcomeColorTheme,
				welcomeField(tr.Theme, w.themePicker(cx, "appearance.theme", tr.WelcomeColorTheme,
					func() appearanceSetting { return w.activeTheme(cx) }, syncWithOS, w.setAppearance, 0),
					welcomeCheckbox(cx, "appearance.sync", tr.WelcomeSyncWithOS, syncWithOS, func(sync bool) {
						if sync {
							w.setAppearance(followSystem)
						} else {
							w.setAppearance(w.manualAppearance())
						}
					})),
				welcomeField(tr.WelcomeAccentColor, accentPicker(cx, "appearance.accent", w.accent.Get, func(value uint32) {
					w.storeSetting(w.accent.Set(value))
				}))),
			welcomeSection(cx, tr.WelcomeAccessibility, welcomeField(tr.WelcomeIDEFont,
				w.uiFontSizePicker(cx, "appearance.fontSize", w.uiSize, w.setUISize))),
			welcomeSection(cx, tr.WelcomeKeymap,
				welcomeField(tr.WelcomeKeymap, w.welcomeKeymap(cx),
					base.Button{TestID: "welcome.configureKeymap", LabelFunc: tr.WelcomeConfigure,
						OnPress: func(core.PressEvent) {
							if w.settings == nil {
								w.settingsPage = keymapSettingsPage
							}
							w.runAction(settingsActionID)
						},
						StyleFunc: ui.Colored(role(cx, "link")), Children: []core.Node{core.Text{ContentFunc: tr.WelcomeConfigure}}})),
			welcomeSection(cx, tr.WelcomeStartup,
				welcomeCheckbox(cx, "welcome.reopen", tr.WelcomeReopen, w.reopenLastProject.Get,
					func(v bool) { w.storeSetting(w.reopenLastProject.Set(v)) })),
			base.Button{TestID: "welcome.allSettings", LabelFunc: tr.WelcomeAllSettings, OnPress: func(core.PressEvent) { w.runAction(settingsActionID) },
				Style: core.Style{CornerRadius: 4}, StyleFunc: func() core.Style {
					return core.Style{Color: role(cx, "link")(), FocusVisible: hoverStyle(cx).FocusVisible}
				}, Children: []core.Node{core.Text{ContentFunc: tr.WelcomeAllSettings}}},
		}},
	}}
}

func welcomeSection(cx *core.Scope, title func() string, fields ...core.Node) core.Node {
	heading := core.Text{Role: core.RoleHeader, ContentFunc: title, Style: core.Style{FontWeight: ui.Semibold, Margin: core.Edges{Bottom: 2}},
		StyleFunc: ui.Colored(role(cx, "strong"))}
	return core.View{Role: core.RoleGroup, LabelFunc: title, Style: core.Style{Gap: 10, AlignItems: core.AlignStart, MaxWidth: core.Pct(100)},
		Children: append([]core.Node{heading}, fields...)}
}

func welcomeField(label func() string, controls ...core.Node) core.Node {
	return labeledField(96, label, controls...)
}

func labeledField(labelWidth core.Points, label func() string, controls ...core.Node) core.Node {
	return formField(labelWidth, 12, core.Text{ContentFunc: label}, controls...)
}

func formField(labelWidth, labelGap core.Points, label core.Node, controls ...core.Node) core.View {
	return core.View{Style: row.Merge(core.Style{AlignItems: core.AlignStart, Gap: labelGap, MaxWidth: core.Pct(100)}),
		Children: []core.Node{
			core.View{Style: core.Style{Width: core.Pt(labelWidth), MinHeight: core.Pt(28), FlexShrink: core.NoShrink, JustifyContent: core.JustifyCenter},
				Children: []core.Node{label}},
			core.View{Style: row.Merge(core.Style{Gap: 14, RowGap: 6, Wrap: core.Wrap, AlignContent: core.AlignCenter,
				FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), MinHeight: core.Pt(28)}), Children: controls},
		}}
}

func welcomeCheckbox(cx *core.Scope, id string, label func() string, checked func() bool, change func(bool)) base.Checkbox {
	return base.Checkbox{TestID: id, LabelFunc: label, Checked: checked, OnChange: change,
		Style: row.Merge(core.Style{Gap: 8, CornerRadius: 4, MaxWidth: core.Pct(100)}),
		StyleFunc: func() core.Style {
			return core.Style{FocusVisible: hoverStyle(cx).FocusVisible}
		},
		IndicatorStyle: center.Merge(core.Style{Width: core.Pt(16), Height: core.Pt(16), CornerRadius: 4, BorderWidth: 1, FlexShrink: core.NoShrink}),
		IndicatorStyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{Background: p.Surface, BorderColor: p.Colors["checkboxBorder"],
				AriaChecked: &core.Style{Background: p.Accent, BorderColor: p.Accent}}
		},
		Indicator: core.Show{When: checked, Then: func(cx *core.Scope) core.Node {
			return icons.View(icons.Check, 12, role(cx, "accentText"))
		}},
		Children: []core.Node{core.Text{ContentFunc: label, Style: core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}}},
	}
}

func (w *workbench) welcomeKeymap(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		tr := locales.For(cx)
		macOS := cx.Env().OS() == core.OSMacOS
		settings := w.keymap.Get()
		profiles := keymapCustomProfiles(settings)
		options := keymapProfileOptions(tr, macOS, profiles)
		ids := make([]string, len(options))
		labels := make([]func() string, len(options))
		for i, opt := range options {
			ids[i] = opt.Value
			if opt.LabelFunc != nil {
				labels[i] = opt.LabelFunc
			} else {
				label := opt.Label
				labels[i] = func() string { return label }
			}
		}
		return w.welcomeSelect(cx, welcomePicker{
			id: "appearance.keymap", label: tr.WelcomeKeymap, options: labels,
			selected: func() int {
				cur := selectedKeymapProfileWithCustom(w.keymap.Get(), keymapCustomProfiles(w.keymap.Get()), macOS)
				if i := slices.Index(ids, cur); i >= 0 {
					return i
				}
				return 0
			},
			choose: func(i int) {
				if i >= 0 && i < len(ids) {
					w.storeSetting(w.keymap.Set(switchKeymapProfile(w.keymap.Get(), ids[i], w.actions, macOS)))
				}
			},
		})
	})
}

func (w *workbench) themePicker(cx *core.Scope, id string, label func() string, current func() appearanceSetting,
	disabled func() bool, choose func(appearanceSetting), minWidth core.Points) core.Node {
	tr := locales.For(cx)
	var themes []appearanceSetting
	var labels []func() string
	for _, scheme := range themeOrder {
		if scheme == followSystem {
			continue
		}
		themes = append(themes, scheme)
		labels = append(labels, func() string { return themeOptions[scheme].label(tr) })
	}
	return w.welcomeSelect(cx, welcomePicker{
		id: id, label: label, options: labels, disabled: disabled, minWidth: minWidth,
		selected: func() int { return slices.Index(themes, current()) },
		choose:   func(i int) { choose(themes[i]) },
	})
}

func (w *workbench) uiFontSizePicker(cx *core.Scope, id string, value func() int, choose func(int)) core.Node {
	const firstSize = 10
	var labels []func() string
	for size := firstSize; size <= 18; size++ {
		label := strconv.Itoa(size)
		labels = append(labels, func() string { return label })
	}
	return w.welcomeSelect(cx, welcomePicker{
		id: id, label: locales.For(cx).WelcomeIDEFontSize, options: labels,
		selected: func() int { return value() - firstSize },
		choose:   func(i int) { choose(firstSize + i) },
	})
}

var accentPresets = [...]struct {
	id    string
	color uint32
	label func(locales.Messages) string
}{
	{"blue", defaultAccent, locales.Messages.WelcomeAccentBlue},
	{"teal", 0x24a394, locales.Messages.WelcomeAccentTeal},
	{"purple", 0x955ae0, locales.Messages.WelcomeAccentPurple},
	{"orange", 0xe08855, locales.Messages.WelcomeAccentOrange},
}

func accentPicker(cx *core.Scope, id string, value func() uint32, choose func(uint32)) core.Node {
	tr := locales.For(cx)
	group := base.RadioGroup{Label: tr.WelcomeAccentColor(), Style: row.Merge(core.Style{Gap: 8})}
	for _, accent := range accentPresets {
		color := core.RGB(accent.color)
		label := func() string { return accent.label(tr) }
		group.Children = append(group.Children, base.Radio{TestID: id + "." + accent.id, LabelFunc: label,
			Tooltip: core.Text{ContentFunc: label}, Checked: func() bool { return value() == accent.color },
			OnChange: func(bool) { choose(accent.color) },
			Style:    core.Style{Width: core.Pt(20), Height: core.Pt(20), CornerRadius: 10, Background: color},
			StyleFunc: func() core.Style {
				return core.Style{AriaChecked: &core.Style{OutlineWidth: 2, OutlineOffset: 2, OutlineColor: color},
					FocusVisible: &core.Style{OutlineWidth: 2, OutlineOffset: 3, OutlineColor: cx.Palette().Focus}}
			},
		})
	}
	group.Children = append(group.Children, core.Show{
		When: func() bool { return cx.Env().AccentColor() != 0 || value() == systemAccent },
		Then: func(cx *core.Scope) core.Node {
			return base.Radio{TestID: id + ".system", LabelFunc: tr.SystemTheme,
				Tooltip: core.Text{ContentFunc: tr.SystemTheme}, Checked: func() bool { return value() == systemAccent },
				OnChange: func(bool) { choose(systemAccent) },
				Style:    center.Merge(core.Style{Width: core.Pt(20), Height: core.Pt(20), CornerRadius: 10, BorderWidth: 1}),
				StyleFunc: func() core.Style {
					color := core.RGB(resolveAccentRGB(cx, systemAccent))
					return core.Style{
						Background:   color,
						BorderColor:  cx.Palette().Colors["strong"].Faded(.35),
						AriaChecked:  &core.Style{OutlineWidth: 2, OutlineOffset: 2, OutlineColor: color},
						FocusVisible: &core.Style{OutlineWidth: 2, OutlineOffset: 3, OutlineColor: cx.Palette().Focus},
					}
				},
			}
		},
	})
	return group
}
