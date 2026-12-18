package workbench

import (
	"maps"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/locales"
)

const editorFontPage = "editor.font"

type editorFontPreferences struct {
	Family, Fallback                         string
	Size, LineHeight, MainWeight, BoldWeight int
	Proportional, Ligatures                  bool
}

var defaultEditorFontPreferences = editorFontPreferences{Family: codeFont, Size: 13, LineHeight: 22, MainWeight: 400, BoldWeight: 700}

func (p editorFontPreferences) fontFamily() string {
	family := strings.TrimSpace(p.Family)
	if family == "" {
		family = codeFont
	}
	if fallback := strings.TrimSpace(p.Fallback); fallback != "" {
		return family + ", " + fallback + ", " + core.FontMonospace
	}
	return family + ", " + core.FontMonospace
}

type editorFontSettings struct {
	Global   editorFontPreferences
	Projects map[string]editorGeneralOverrides
}

type editorFontDraft struct {
	global  editorFontPreferences
	project editorGeneralOverrides
	scoped  bool
}

func (d editorFontDraft) dirty(saved editorFontDraft) bool {
	return d.global != saved.global || !d.project.equal(saved.project)
}

func (d editorFontDraft) value() editorFontPreferences {
	if d.scoped {
		return applyEditorOverrides(d.project, d.global)
	}
	return d.global
}

func setEditorFont[T comparable](draft *core.Signal[editorFontDraft], name string, field func(*editorFontPreferences) *T, value T) {
	draft.Update(func(d editorFontDraft) editorFontDraft {
		if d.scoped {
			d.project = updateEditorOverride(d.project, name, *field(&d.global), value)
		} else {
			*field(&d.global) = value
		}
		return d
	})
}

func (w *workbench) editorFontDraft(root string) editorFontDraft {
	saved := w.editorFonts.Get()
	return editorFontDraft{global: saved.Global, project: saved.Projects[root]}
}

func (w *workbench) effectiveEditorFont() editorFontPreferences {
	prefs := w.editorFonts.Get()
	if tree := w.project.Get(); tree != nil {
		return applyEditorOverrides(prefs.Projects[tree.root.Path], prefs.Global)
	}
	return prefs.Global
}

func (w *workbench) applyEditorFont(d *settingsDialog) error {
	next := d.editorFont.Get()
	if !next.dirty(d.savedEditorFont) {
		return nil
	}
	before := w.currentEditorFont.Get()
	if err := w.editorFonts.Update(func(saved editorFontSettings) editorFontSettings {
		saved.Global = next.global
		if d.projectRoot != "" {
			saved.Projects = maps.Clone(saved.Projects)
			if saved.Projects == nil {
				saved.Projects = make(map[string]editorGeneralOverrides)
			}
			if len(next.project) == 0 {
				delete(saved.Projects, d.projectRoot)
			} else {
				saved.Projects[d.projectRoot] = next.project
			}
		}
		return saved
	}); err != nil {
		return err
	}
	d.savedEditorFont = next
	after := w.currentEditorFont.Get()
	if before.fontFamily() != after.fontFamily() || before.Size != after.Size || before.LineHeight != after.LineHeight {
		w.refreshEditorTabs(func(b *buffer) bool { return b.input == nil && b.image == nil && b.hex == nil })
		d.refocusEditor = w.active.Get() != nil
	}
	return nil
}

func editorFontLayout(p editorFontPreferences, zoom int) (size, line core.Points) {
	base := min(72, max(6, p.Size))
	size = core.Points(min(72, max(6, base+zoom)))
	return size, core.Points(min(120, max(8, p.LineHeight))) * size / core.Points(base)
}

func (w *workbench) editorFontView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	draft := d.editorFont
	value := core.NewMemo(cx, func() editorFontPreferences { return draft.Get().value() })
	families, loading, refresh := newSettingsFontCatalog(cx)
	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.editorFont", func() bool { return draft.Get().scoped }, func(on bool) {
			draft.Update(func(p editorFontDraft) editorFontDraft { p.scoped = on; return p })
		})
	}
	header := settingsBreadcrumbWithActions(cx, scope, tr.EditorSettings, tr.SettingsEditorFont)
	size := func() int { return value.Get().Size }
	line := func() int { return value.Get().LineHeight }
	flag := func(id string, label func() string, checked func() bool, name string, field func(*editorFontPreferences) *bool, invert bool) core.Node {
		return settingsCheckbox(cx, "settings.editorFont."+id, label, checked, func(on bool) { setEditorFont(draft, name, field, on != invert) })
	}
	family := func(id string, label func() string, field func(*editorFontPreferences) *string, value func() string, mono, optional bool) core.Node {
		return settingsFontFamilyControl(cx, "settings.editorFont."+strings.ToLower(id), label, value, func(text string) {
			setEditorFont(draft, id, field, text)
		}, func() []editorFontFamily {
			available := families.Get()
			if mono && !d.editorFont.Get().value().Proportional {
				return slices.DeleteFunc(slices.Clone(available), func(f editorFontFamily) bool { return !f.fixed })
			}
			return available
		}, optional, func() bool { return false }, loading.Get, refresh)
	}
	font := family("Family", tr.SettingsEditorFont, func(p *editorFontPreferences) *string { return &p.Family }, func() string { return value.Get().Family }, true, false)
	fallback := family("Fallback", tr.SettingsFallbackFont, func(p *editorFontPreferences) *string { return &p.Fallback }, func() string { return value.Get().Fallback }, false, true)
	rowWithUnits := func(id string, label func() string, minimum, maximum int, current func() int, update func(int)) core.Node {
		return core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
			settingsInteger(cx, "settings.editorFont."+id, label, minimum, maximum, current, update, nil),
			core.Text{Content: "px", StyleFunc: ui.Colored(role(cx, "textMuted"))},
		}}
	}
	labeled := func(label func() string, children ...core.Node) core.Node {
		caption := settingsLabel(cx, settingsLabelWithColon(cx, label))
		return settingsSearchRow(cx, label, core.View{Style: core.Style{Gap: 4}, Children: append([]core.Node{caption}, children...)})
	}
	options := core.Scroll{Style: fill, Children: []core.Node{
		core.View{Style: core.Style{Gap: 6, Padding: core.Edges{Top: 8, Bottom: 12, Left: 30, Right: 12}}, Children: []core.Node{
			labeled(tr.SettingsEditorFont, font, flag("mono", tr.SettingsEditorOnlyMonospaced, func() bool { return !value.Get().Proportional },
				"Proportional", func(p *editorFontPreferences) *bool { return &p.Proportional }, true)),
			labeled(tr.SettingsEditorFontSize, core.View{Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}), Children: []core.Node{
				rowWithUnits("size", tr.SettingsEditorFontSize, 6, 72, size, func(v int) {
					setEditorFont(draft, "Size", func(p *editorFontPreferences) *int { return &p.Size }, v)
				}),
				settingsLabel(cx, settingsLabelWithColon(cx, tr.SettingsEditorLineHeight)),
				rowWithUnits("lineHeight", tr.SettingsEditorLineHeight, 8, 120, line, func(v int) {
					setEditorFont(draft, "LineHeight", func(p *editorFontPreferences) *int { return &p.LineHeight }, v)
				}),
			}}),
			flag("ligatures", tr.SettingsEditorLigatures, func() bool { return value.Get().Ligatures },
				"Ligatures", func(p *editorFontPreferences) *bool { return &p.Ligatures }, false),
			editorSettingsSection(cx, tr.SettingsEditorTypography, false,
				labeled(tr.SettingsEditorMainWeight, w.editorWeightPicker(cx, "mainWeight", tr.SettingsEditorMainWeight, func() int { return value.Get().MainWeight }, func(weight int) {
					setEditorFont(draft, "MainWeight", func(p *editorFontPreferences) *int { return &p.MainWeight }, weight)
				})),
				labeled(tr.SettingsEditorBoldWeight, w.editorWeightPicker(cx, "boldWeight", tr.SettingsEditorBoldWeight, func() int { return value.Get().BoldWeight }, func(weight int) {
					setEditorFont(draft, "BoldWeight", func(p *editorFontPreferences) *int { return &p.BoldWeight }, weight)
				}), core.Text{ContentFunc: tr.SettingsEditorBoldWeightHint, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}),
				labeled(tr.SettingsFallbackFont, fallback, core.Text{ContentFunc: tr.SettingsEditorFallbackHint,
					Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))})),
		}},
	}}
	sample := core.NewSignal(cx, editorFontSample)
	preview := core.View{Style: fill, Children: []core.Node{
		core.View{Style: core.Style{Height: core.Pt(25), Padding: core.Symmetric(4, 12), Borders: core.Edges{Bottom: 1}},
			StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
			Children:  []core.Node{core.Text{ContentFunc: tr.SettingsDatePreview, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}}},
		core.Input{TestID: "settings.editorFont.preview", LabelFunc: tr.SettingsEditorFontPreview, Value: sample.Get, OnChange: sample.Set,
			Multiline: true, NoAutoCorrect: true, HideIndicator: true, Style: fill.Merge(core.Style{Padding: core.Symmetric(8, 12)}),
			StyleFunc: func() core.Style {
				p := value.Get()
				return core.Style{FontFamily: p.fontFamily(), FontSize: core.Points(p.Size), LineHeight: core.Points(p.LineHeight),
					FontWeight: core.FontWeight(p.MainWeight), FontFeatures: p.fontFeatures(), Background: role(cx, "dialog")(), Color: role(cx, "textMuted")()}
			}},
	}}
	narrow := core.NewSignal(cx, false)
	split := core.Dynamic(func(cx *core.Scope) core.Node {
		axis := base.Horizontal
		if narrow.Get() {
			axis = base.Vertical
		}
		return base.ResizablePanelGroup{TestID: "settings.editorFont.split", Axis: axis, Style: fill, HandleLabel: tr.SettingsEditorResizePreview(),
			HandleStyleFunc: ui.Filled(role(cx, "line")), Panels: []base.ResizablePanel{
				{MinSize: 96, Size: func() core.Points { return 52 }, Children: []core.Node{options}},
				{MinSize: 96, Size: func() core.Points { return 48 }, Children: []core.Node{preview}},
			}}
	})
	return core.View{TestID: "settings.editorFont", Style: fill, Children: []core.Node{header,
		core.View{Style: fill.Merge(core.Style{Overflow: core.Hidden, CornerRadius: 4, BorderWidth: 1,
			Margin: core.Edges{Top: 4, Bottom: 20, Left: 20, Right: 20}}), StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		}, OnLayout: func(bounds core.Bounds) { narrow.Set(bounds.Size.Width < 620) }, Children: []core.Node{split}},
	}}
}

const editorFontSample = "NativeIDEA is an IDE\nwith a high level of usability and outstanding\nadvanced code editing and refactoring support.\n\n" +
	"abcdefghijklmnopqrstuvwxyz 0123456789 (){}[]\nABCDEFGHIJKLMNOPQRSTUVWXYZ +-*/= .,;:!? #&$%@|^\n\n" +
	"<!-- -- != := === >= >- >=> |-> -> <$> </> #[ |||> |= ~@\n\n中文字体回退示例 · 日本語 · 한국어\n"

func (w *workbench) editorWeightPicker(cx *core.Scope, id string, label func() string, current func() int, set func(int)) core.Node {
	tr := locales.For(cx)
	options := []func() string{tr.SettingsFontThin, tr.SettingsFontExtraLight, tr.SettingsFontLight, tr.SettingsFontRegular,
		tr.SettingsFontMedium, tr.SettingsFontSemiBold, tr.SettingsFontBold, tr.SettingsFontExtraBold, tr.SettingsFontBlack, tr.SettingsFontCustom}
	custom := core.NewSignal(cx, false)
	index := func() int {
		n := current()
		if custom.Get() || n%100 != 0 || n < 100 || n > 900 {
			return len(options) - 1
		}
		return n/100 - 1
	}
	const prefix = "settings.editorFont."
	return core.View{Style: row.Merge(core.Style{Gap: 6, Wrap: core.Wrap}), Children: []core.Node{
		w.welcomeSelect(cx, welcomePicker{id: prefix + id, label: label, options: options, minWidth: 240, selected: index,
			choose: func(i int) {
				custom.Set(i == len(options)-1)
				if !custom.Get() {
					set((i + 1) * 100)
				}
			}}),
		core.Show{When: func() bool { return index() == len(options)-1 }, Then: func(cx *core.Scope) core.Node {
			return settingsInteger(cx, prefix+id+".custom", label, 100, 900, current, set, nil)
		}},
	}}
}
