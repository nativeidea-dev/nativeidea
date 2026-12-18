package workbench

import (
	"slices"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/postfix"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) applyPostfixSettings(d *settingsDialog) error {
	settings := postfix.NormalizeSettings(d.postfix.Get())
	if postfix.EqualSettings(settings, d.savedPostfix) {
		return nil
	}
	if err := w.postfixSettings.Set(settings); err != nil {
		return err
	}
	d.savedPostfix = postfix.CloneSettings(settings)
	d.postfix.Set(postfix.CloneSettings(settings))
	return nil
}

func (d *settingsDialog) updatePostfixSettings(change func(*postfix.Settings)) {
	d.postfix.Update(func(settings postfix.Settings) postfix.Settings {
		settings = postfix.CloneSettings(settings)
		change(&settings)
		return postfix.NormalizeSettings(settings)
	})
}

func (w *workbench) postfixCompletionSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	controls := core.View{Style: core.Style{Direction: core.Column, Gap: 4}, Children: []core.Node{
		settingsCheckbox(cx, "settings.postfix.enabled", tr.SettingsPostfixEnabled,
			func() bool { return d.postfix.Get().Enabled }, func(value bool) {
				d.updatePostfixSettings(func(settings *postfix.Settings) { settings.Enabled = value })
			}),
		settingsDependentCheckbox(cx, settingsCheckbox(cx, "settings.postfix.showInCompletion", tr.SettingsPostfixShowInCompletion,
			func() bool { return d.postfix.Get().ShowInCompletion }, func(value bool) {
				d.updatePostfixSettings(func(settings *postfix.Settings) { settings.ShowInCompletion = value })
			}), func() bool { return !d.postfix.Get().Enabled }),
		settingsDependentCheckbox(cx, settingsCheckbox(cx, "settings.postfix.expandWithTab", tr.SettingsPostfixExpandTab,
			func() bool { return d.postfix.Get().ExpandWithTab }, func(value bool) {
				d.updatePostfixSettings(func(settings *postfix.Settings) { settings.ExpandWithTab = value })
			}), func() bool { return !d.postfix.Get().Enabled }),
		core.Show{When: func() bool { return d.postfix.Get().ExpandWithTab }, Then: func(cx *core.Scope) core.Node {
			return core.Text{TestID: "settings.postfix.tabHint", ContentFunc: tr.SettingsPostfixTabHint,
				Style: core.Style{FontSize: labelSize, Padding: core.Edges{Left: 24}}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
		}},
	}}
	return settingsPage(cx, postfixCompletionSettingsPage, []func() string{tr.EditorSettings, tr.GeneralSettings, tr.SettingsPostfixCompletion},
		controls, w.postfixCompletionEditor(cx, d))
}

func (w *workbench) postfixCompletionEditor(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	selected := func(id string) bool { return d.postfixSelected.Get() == id }
	templates := postfix.Templates()
	groups := postfix.Groups()
	var languageTabs []core.Node
	for _, group := range groups {
		group := group
		isSelected := func() bool { return d.postfixLanguage.Get() == group.ID }
		languageTabs = append(languageTabs, core.View{
			TestID: "settings.postfix.language." + group.ID, Role: core.RoleTab, Selected: isSelected,
			OnPress: func(core.PressEvent) {
				d.postfixLanguage.Set(group.ID)
				for _, template := range templates {
					if slices.Contains(template.Languages, group.Language) {
						d.postfixSelected.Set(template.ID)
						break
					}
				}
			},
			Style: row.Merge(core.Style{Height: core.Pt(26), Padding: core.Symmetric(0, 9), CornerRadius: 4}),
			StyleFunc: func() core.Style {
				p := cx.Palette()
				if isSelected() {
					return core.Style{Background: p.Colors["treeHover"], Color: p.Colors["strong"]}
				}
				return core.Style{Color: p.Colors["textMuted"], Hover: &core.Style{Background: p.Colors["treeHover"], Color: p.Colors["strong"]}}
			},
			Children: []core.Node{core.Text{ContentFunc: postfixGroupLabel(tr, group.ID, group.Title), Style: core.Style{FontSize: labelSize}}},
		})
	}
	languageTabsView := core.View{TestID: "settings.postfix.languages", Role: core.RoleTabList, LabelFunc: tr.SettingsPostfixLanguages,
		Style:     row.Merge(core.Style{Gap: 3, Padding: core.All(2), BorderWidth: 1, CornerRadius: 5, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "fieldBorder")()} },
		Children:  languageTabs,
	}
	list := core.Dynamic(func(cx *core.Scope) core.Node {
		language := d.postfixLanguage.Get()
		group, exists := postfixGroupByID(groups, language)
		if !exists {
			return core.View{TestID: "settings.postfix.list", Role: core.RoleListbox, LabelFunc: tr.SettingsPostfixCompletion,
				Style: core.Style{Direction: core.Column, FlexGrow: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}}
		}
		var rows []core.Node
		for _, template := range templates {
			if !slices.Contains(template.Languages, group.Language) {
				continue
			}
			item := template
			id := item.ID
			checkbox := settingsCheckbox(cx, "settings.postfix.enabled."+id,
				func() string { return tr.SettingsPostfixTemplateEnable(item.Key) },
				func() bool { return !slices.Contains(d.postfix.Get().Disabled, id) }, func(value bool) {
					d.updatePostfixSettings(func(settings *postfix.Settings) {
						*settings = postfix.SetTemplateEnabled(*settings, id, value)
					})
				})
			rows = append(rows, core.View{
				TestID: "settings.postfix.template." + id,
				Role:   core.RoleOption,
				Selected: func() bool {
					return selected(id)
				},
				SelectionItem: func() bool { return true },
				OnPress:       func(core.PressEvent) { d.postfixSelected.Set(id) },
				Style:         row.Merge(core.Style{MinHeight: core.Pt(25), Padding: core.Symmetric(1, 8), Gap: 7, CornerRadius: 3}),
				StyleFunc: func() core.Style {
					p := cx.Palette()
					if selected(id) {
						return core.Style{Background: p.Colors["treeHover"], Color: p.Colors["strong"]}
					}
					return core.Style{Hover: &core.Style{Background: p.Colors["treeHover"]}}
				},
				Children: []core.Node{
					checkbox,
					core.Text{Content: "." + item.Key, Style: core.Style{FontFamily: codeFont, MinWidth: core.Pt(58)}},
					core.Text{Content: item.Description, MaxLines: 1,
						Style:     core.Style{MinWidth: core.Pt(0), FlexGrow: 1, FlexShrink: core.Shrink(1)},
						StyleFunc: ui.Colored(role(cx, "textMuted"))},
				},
			})
		}
		return core.View{TestID: "settings.postfix.list", Role: core.RoleListbox, LabelFunc: tr.SettingsPostfixCompletion,
			Style: core.Style{Direction: core.Column, FlexGrow: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: rows}
	})
	listScroll := core.Scroll{TestID: "settings.postfix.list.scroll", Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{list}}
	details := core.Dynamic(func(cx *core.Scope) core.Node {
		template, exists := postfix.TemplateByID(d.postfixSelected.Get())
		if !exists {
			return core.View{Style: center.Merge(core.Style{FlexGrow: 1, Padding: core.All(20)}),
				Children: []core.Node{core.Text{ContentFunc: tr.SettingsPostfixSelect, StyleFunc: ui.Colored(role(cx, "textMuted"))}}}
		}
		before, after := postfix.Preview(template)
		afterLabel := tr.SettingsPostfixAfter
		if template.Action != "" {
			afterLabel = tr.SettingsPostfixFallbackExpansion
		}
		return core.Scroll{TestID: "settings.postfix.preview.scroll", Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0), MinWidth: core.Pt(0)},
			Children: []core.Node{core.View{Style: core.Style{Direction: core.Column, Gap: 8, Padding: core.All(12), MinWidth: core.Pt(0)}, Children: []core.Node{
				core.Text{TestID: "settings.postfix.preview.description", Content: template.Description,
					Style: core.Style{FontWeight: ui.Semibold, MinWidth: core.Pt(0), FlexShrink: core.Shrink(1)}},
				postfixPreview(cx, "before", tr.SettingsPostfixBefore, before),
				postfixPreview(cx, "after", afterLabel, after),
			}}}}
	})
	split := base.ResizablePanelGroup{TestID: "settings.postfix.split", Axis: base.Horizontal, HandleLabel: tr.SettingsPostfixResize(),
		Style:     core.Style{Width: core.Pct(100), Height: core.Pt(460), MinHeight: core.Pt(320), BorderWidth: 1, CornerRadius: 5},
		StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
		Panels: []base.ResizablePanel{
			{TestID: "settings.postfix.split.list", Size: func() core.Points { return 330 }, MinSize: 180, MaxSize: 480,
				Style:     core.Style{Direction: core.Column, MinWidth: core.Pt(0), MinHeight: core.Pt(0), Borders: core.Edges{Right: 1}},
				StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} }, Children: []core.Node{listScroll}},
			{TestID: "settings.postfix.split.preview", Style: core.Style{Direction: core.Column, FlexGrow: 1, FlexBasis: core.Pt(0), MinWidth: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{details}},
		},
	}
	return core.View{TestID: "settings.postfix.editor", Style: core.Style{Direction: core.Column, Gap: 8, Width: core.Pct(100)},
		Children: []core.Node{languageTabsView, split}}
}

func postfixGroupByID(groups []postfix.Group, id string) (postfix.Group, bool) {
	for _, group := range groups {
		if group.ID == id {
			return group, true
		}
	}
	return postfix.Group{}, false
}

func postfixPreview(cx *core.Scope, id string, label func() string, source string) core.Node {
	return core.View{TestID: "settings.postfix.preview." + id, Style: core.Style{Direction: core.Column, AlignSelf: core.AlignStretch, Gap: 5}, Children: []core.Node{
		core.Text{ContentFunc: label, Style: core.Style{FontWeight: ui.Semibold}},
		core.View{Style: core.Style{MinHeight: core.Pt(48), Padding: core.All(10), BorderWidth: 1, CornerRadius: 4},
			StyleFunc: func() core.Style {
				p := cx.Palette()
				return core.Style{Background: p.Colors["editorSurface"], Color: p.Colors["editorText"], BorderColor: p.Colors["line"]}
			},
			Children: []core.Node{core.Text{Content: source, Style: core.Style{FontFamily: codeFont, FontSize: 12, LineHeight: codeLine}}},
		},
	}}
}

func postfixGroupLabel(tr locales.Messages, id, title string) func() string {
	switch id {
	case "ts":
		return tr.SettingsPostfixLanguageTypeScript
	case "rust":
		return tr.SettingsPostfixLanguageRust
	case "py":
		return tr.SettingsPostfixLanguagePython
	case "go":
		return tr.SettingsPostfixLanguageGo
	case "zig":
		return tr.SettingsPostfixLanguageZig
	case "java":
		return tr.SettingsPostfixLanguageJava
	case "kt":
		return tr.SettingsPostfixLanguageKotlin
	default:
		return func() string { return title }
	}
}
