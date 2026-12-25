package workbench

import (
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const gutterIconsSettingsPage = "editor.general.gutterIcons"

type gutterIconGroup uint16

const (
	gutterRun gutterIconGroup = 1 << iota
	gutterBookmarks
	gutterInheritors
	gutterSupers
	gutterColors
	gutterSpring
	gutterPlugin
	gutterEndpoints
)

type gutterIconPreferences struct {
	Hidden   bool
	Disabled gutterIconGroup
}

func (p gutterIconPreferences) shows(group gutterIconGroup) bool {
	return !p.Hidden && p.Disabled&group == 0
}

func gutterIconsSettingsView(cx *core.Scope, draft *core.Signal[gutterIconPreferences]) core.Node {
	tr := locales.For(cx)
	const id = "settings.gutterIcons"
	show := settingsCheckbox(cx, id+".show", tr.SettingsShowGutterIcons,
		func() bool { return !draft.Get().Hidden }, func(on bool) {
			draft.Update(func(p gutterIconPreferences) gutterIconPreferences { p.Hidden = !on; return p })
		})
	master := editorSettingsRow(cx, tr.SettingsShowGutterIcons, show).(core.View)
	master.Style.Margin.Bottom = -2
	list := core.View{TestID: id + ".list", Style: core.Style{AlignSelf: core.AlignStretch,
		Padding: core.All(4), BorderWidth: 1, CornerRadius: 4},
		StyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{Background: p.Colors["field"], BorderColor: p.Colors["line"]}
		}}
	disabled := func() bool { return draft.Get().Hidden }
	for _, option := range []struct {
		id    string
		group gutterIconGroup
		label func() string
		icon  icons.Name
	}{
		{"run", gutterRun, tr.SettingsGutterRun, icons.GutterRun},
		{"bookmarks", gutterBookmarks, tr.Bookmarks, icons.Bookmark},
		{"inheritors", gutterInheritors, tr.SettingsGutterInheritors, icons.GutterImplemented},
		{"supers", gutterSupers, tr.SettingsGutterSupers, icons.GutterImplementing},
		{"spring", gutterSpring, tr.SettingsGutterSpring, icons.SpringBean},
		{"endpoints", gutterEndpoints, tr.SettingsGutterEndpoints, icons.GutterEndpoint},
		{"plugins", gutterPlugin, tr.WelcomePlugins, icons.ToolServices},
		{"colors", gutterColors, tr.SettingsGutterColorPreview, ""},
	} {
		check := settingsCheckbox(cx, id+"."+option.id, option.label,
			func() bool { return draft.Get().Disabled&option.group == 0 }, func(on bool) {
				draft.Update(func(p gutterIconPreferences) gutterIconPreferences {
					if on {
						p.Disabled &^= option.group
					} else {
						p.Disabled |= option.group
					}
					return p
				})
			})
		check = settingsDependentCheckbox(cx, check, disabled)
		check.Style = check.Style.Merge(core.Style{FlexGrow: 1, MinHeight: core.Pt(24)})
		var preview core.Node = icons.View(option.icon, 16, nil)
		if option.icon == "" {
			preview = gutterColorSwatch(cx, func() core.Color { return cx.Palette().Accent })
		}
		list.Children = append(list.Children, core.View{Style: row.Merge(core.Style{
			Gap: 8, Padding: core.Symmetric(0, 8), CornerRadius: 4}),
			StyleFunc: func() core.Style {
				if settingsSearchMatches(cx, option.label()) {
					return core.Style{Background: role(cx, "warning")().Faded(.08)}
				}
				if !disabled() {
					return core.Style{Hover: &core.Style{Background: role(cx, "treeHover")()}}
				}
				return core.Style{}
			},
			Children: []core.Node{core.View{Style: center.Merge(core.Style{Width: core.Pt(16), Height: core.Pt(16), FlexShrink: core.NoShrink}),
				StyleFunc: func() core.Style {
					if disabled() {
						return core.Style{Opacity: core.Alpha(.5)}
					}
					return core.Style{}
				}, Children: []core.Node{preview}}, check},
		})
	}
	return settingsPage(cx, id, []func() string{tr.EditorSettings, tr.GeneralSettings, tr.SettingsGutterIcons}, master, list)
}

func gutterColorSwatch(cx *core.Scope, color func() core.Color) core.Node {
	return core.View{Style: core.Style{Width: core.Pt(12), Height: core.Pt(12), BorderWidth: 1, CornerRadius: 4},
		StyleFunc: func() core.Style { return core.Style{Background: color(), BorderColor: role(cx, "fieldBorder")()} }}
}
