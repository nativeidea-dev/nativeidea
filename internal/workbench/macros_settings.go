package workbench

import (
	"errors"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/macros"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) applyMacroSettings(d *settingsDialog) error {
	current := macros.CloneSettings(d.macros.Get())
	selected := d.macroSelected.Get()
	for i := range current.Items {
		if current.Items[i].ID == selected {
			current.Items[i].Name = d.macroName.Get()
			break
		}
	}
	for _, item := range current.Items {
		if strings.TrimSpace(item.Name) == "" {
			return errors.New(locales.MacroNameRequired(w.cx))
		}
	}
	settings := macros.NormalizeSettings(current)
	if macros.EqualSettings(settings, d.savedMacros) {
		return nil
	}
	if err := w.macroSettings.Set(settings); err != nil {
		return err
	}
	d.savedMacros = macros.CloneSettings(settings)
	d.macros.Set(macros.CloneSettings(settings))
	if item, exists := macros.ByID(settings, selected); exists {
		d.macroName.Set(item.Name)
	}
	if _, exists := macros.ByID(settings, d.macroSelected.Get()); !exists {
		if len(settings.Items) == 0 {
			d.macroSelected.Set("")
			d.macroName.Set("")
		} else {
			d.macroSelected.Set(settings.Items[0].ID)
			d.macroName.Set(settings.Items[0].Name)
		}
	}
	return nil
}

func macroSettingsDraftIsSaved(d *settingsDialog) bool {
	if !macros.EqualSettings(d.macros.Get(), d.savedMacros) {
		return false
	}
	item, exists := macros.ByID(d.macros.Get(), d.macroSelected.Get())
	return !exists || item.Name == d.macroName.Get()
}

func (d *settingsDialog) updateMacroSettings(change func(*macros.Settings)) {
	d.macros.Update(func(settings macros.Settings) macros.Settings {
		settings = macros.CloneSettings(settings)
		change(&settings)
		return settings
	})
}

func (w *workbench) macrosSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	return settingsPage(cx, macrosSettingsPage, []func() string{tr.EditorSettings, tr.SettingsMacros},
		core.View{TestID: "settings.macros", Style: fill.Merge(core.Style{Width: core.Pct(100), Direction: core.Column, FlexGrow: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(260)}), Children: []core.Node{
			core.Show{When: func() bool { return w.macroRecording.Get() }, Then: func(cx *core.Scope) core.Node {
				return core.Text{TestID: "settings.macros.recording", ContentFunc: tr.MacroRecordingStatus,
					Style: core.Style{Padding: core.Symmetric(4, 8)}, StyleFunc: ui.Colored(role(cx, "warn"))}
			}},
			core.View{Style: core.Style{Width: core.Pct(100), Direction: core.Row, FlexGrow: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0), Gap: 12}, Children: []core.Node{
				w.macrosSettingsList(cx, d),
				core.View{Style: core.Style{Direction: core.Column, FlexGrow: 1, FlexBasis: core.Pt(0), MinWidth: core.Pt(0)}, Children: []core.Node{
					core.Dynamic(func(cx *core.Scope) core.Node { return w.macroSettingsDetails(cx, d) }),
				}},
			}},
		}})
}

func (w *workbench) macroSettingsDetails(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	item, exists := macros.ByID(d.macros.Get(), d.macroSelected.Get())
	if !exists {
		return core.View{TestID: "settings.macros.empty", Style: core.Style{FlexGrow: 1, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
			Children: []core.Node{core.Text{ContentFunc: tr.MacroNoSavedMacros, StyleFunc: ui.Colored(role(cx, "textMuted"))}}}
	}
	macroID := item.ID
	name := ui.Input{TestID: "settings.macros.name", LabelFunc: tr.MacroName, Value: d.macroName.Get, OnChange: d.macroName.Set}
	steps := core.Text{TestID: "settings.macros.steps", ContentFunc: func() string {
		current, ok := macros.ByID(d.macros.Get(), macroID)
		if !ok {
			return ""
		}
		return tr.MacroStepCount(strconv.Itoa(len(current.Steps)))
	}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
	play := ui.Button{TestID: "settings.macros.play", TextFunc: tr.MacroPlay, Variant: ui.ButtonPrimary, OnPress: func() {
		if current, ok := macros.ByID(d.macros.Get(), macroID); ok {
			w.playMacro(current)
		}
	}}
	remove := ui.Button{TestID: "settings.macros.remove", TextFunc: tr.MacroRemove, Variant: ui.ButtonOutline, OnPress: func() {
		d.updateMacroSettings(func(settings *macros.Settings) { *settings = macros.Remove(*settings, macroID) })
		items := d.macros.Get().Items
		d.macroSelected.Set("")
		d.macroName.Set("")
		if len(items) > 0 {
			d.macroSelected.Set(items[0].ID)
			d.macroName.Set(items[0].Name)
		}
	}}
	return core.View{TestID: "settings.macros.details", Style: core.Style{Direction: core.Column, FlexGrow: 1, FlexBasis: core.Pt(0), MinWidth: core.Pt(0), Gap: 10},
		Children: []core.Node{name, steps, core.View{Style: core.Style{Direction: core.Row, Gap: 8}, Children: []core.Node{play, remove}}}}
}

func (w *workbench) macrosSettingsList(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		settings := d.macros.Get()
		rows := make([]core.Node, 0, len(settings.Items))
		for _, item := range settings.Items {
			item := item
			selected := func() bool { return d.macroSelected.Get() == item.ID }
			rows = append(rows, core.View{TestID: "settings.macros.item." + item.ID, Role: core.RoleOption,
				Selected: selected, SelectionItem: func() bool { return true },
				OnPress: func(core.PressEvent) {
					d.macroSelected.Set(item.ID)
					d.macroName.Set(item.Name)
				},
				Style: core.Style{MinHeight: core.Pt(28), Padding: core.Symmetric(4, 8), CornerRadius: 3},
				StyleFunc: func() core.Style {
					p := cx.Palette()
					if selected() {
						return core.Style{Background: p.Colors["treeHover"], Color: p.Colors["strong"]}
					}
					return core.Style{Hover: &core.Style{Background: p.Colors["treeHover"]}}
				},
				Children: []core.Node{core.Text{Content: item.Name, MaxLines: 1}},
			})
		}
		if len(rows) == 0 {
			rows = append(rows, core.Text{TestID: "settings.macros.noItems", ContentFunc: tr.MacroNoSavedMacros,
				Style: core.Style{Padding: core.Symmetric(6, 8)}, StyleFunc: ui.Colored(role(cx, "textMuted"))})
		}
		return core.Scroll{TestID: "settings.macros.list.scroll", Style: core.Style{Width: core.Pt(220), MinWidth: core.Pt(160), FlexShrink: core.NoShrink,
			BorderWidth: 1, CornerRadius: 4}, Children: []core.Node{core.View{TestID: "settings.macros.list", Role: core.RoleListbox,
			LabelFunc: tr.SettingsMacros, Style: core.Style{Direction: core.Column, Padding: core.All(3), Gap: 2}, Children: rows}}}
	})
}
