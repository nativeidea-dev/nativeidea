package workbench

import (
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/filetypes"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func settingsLabel(cx *core.Scope, label func() string) core.Text {
	return core.Text{SpansFunc: func() []core.Span { return settingsMatchSpans(cx, label()) },
		Style: core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}}
}

func settingsLabelWithColon(cx *core.Scope, label func() string) func() string {
	return func() string { return locales.SettingsFieldLabel(cx, label()) }
}

func settingsSearchRow(cx *core.Scope, label func() string, control core.Node) core.View {
	return core.View{Style: core.Style{AlignSelf: core.AlignStretch, Padding: core.Symmetric(2, 6),
		Margin: core.Edges{Left: -6, Right: -6}, CornerRadius: 5},
		StyleFunc: func() core.Style {
			if settingsSearchMatches(cx, label()) {
				return core.Style{Background: role(cx, "warning")().Faded(.08)}
			}
			return core.Style{}
		}, Children: []core.Node{control},
	}
}

func editorSettingsRow(cx *core.Scope, label func() string, controls ...core.Node) core.Node {
	control := core.View{Style: row.Merge(core.Style{Gap: 6, Wrap: core.Wrap}), Children: controls}
	view := settingsSearchRow(cx, label, control)
	view.Style.Padding = core.Symmetric(1, 6)
	view.Style.MinHeight = core.Pt(26)
	view.Style.JustifyContent = core.JustifyCenter
	return view
}

func editorSettingsSection(cx *core.Scope, label func() string, first bool, fields ...core.Node) core.Node {
	title := settingsSectionTitle(cx, label)
	title.Children[0] = core.Text{Role: core.RoleHeader, SpansFunc: func() []core.Span { return settingsMatchSpans(cx, label()) }}
	title.Style.Margin.Bottom = 8
	title.Style.Margin.Top = 14
	if first {
		title.Style.Margin.Top = 1
	}
	return core.View{Style: core.Style{AlignSelf: core.AlignStretch}, Children: append([]core.Node{title}, fields...)}
}

func settingsCheckbox(cx *core.Scope, id string, label func() string, checked func() bool, change func(bool)) base.Checkbox {
	check := welcomeCheckbox(cx, id, label, checked, change)
	check.Children = []core.Node{settingsLabel(cx, label)}
	return check
}

func settingsDependentCheckbox(cx *core.Scope, check base.Checkbox, disabled func() bool) base.Checkbox {
	if disabled == nil {
		return check
	}
	check.Disabled = disabled
	style, indicator := check.StyleFunc, check.IndicatorStyleFunc
	check.StyleFunc = func() core.Style {
		return style().Merge(core.Style{Disabled: &core.Style{Color: role(cx, "faint")()}})
	}
	check.IndicatorStyleFunc = func() core.Style {
		if disabled() {
			line := role(cx, "line")()
			return core.Style{BorderColor: line, Background: core.Transparent, AriaChecked: &core.Style{Background: line, BorderColor: line}}
		}
		return indicator()
	}
	check.Indicator = core.Show{When: check.Checked, Then: func(cx *core.Scope) core.Node {
		return icons.View(icons.Check, 12, func() core.Color {
			if disabled() {
				return role(cx, "faint")()
			}
			return role(cx, "accentText")()
		})
	}}
	return check
}

func settingsLanguageRow(left, right core.Node) core.Node {
	column := core.Style{FlexGrow: 1, FlexBasis: core.Pt(0)}
	return core.View{Style: row.Merge(core.Style{Gap: 12, Width: core.Pct(100)}), Children: []core.Node{
		core.View{Style: column, Children: []core.Node{left}},
		core.View{Style: column, Children: []core.Node{right}},
	}}
}

func settingsLanguageSupported(id string) bool {
	switch id {
	case "", "plaintext", "log", "diff":
		return false
	default:
		return filetypes.ByID(id).ID != ""
	}
}

func settingsLanguageCatalog() []filetypes.Language {
	var languages []filetypes.Language
	for _, language := range filetypes.Languages() {
		if settingsLanguageSupported(language.ID) {
			languages = append(languages, language)
		}
	}
	slices.SortFunc(languages, func(a, b filetypes.Language) int {
		if order := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); order != 0 {
			return order
		}
		return strings.Compare(a.Name, b.Name)
	})
	return languages
}

func settingsLanguageLabel(tr locales.Messages, language filetypes.Language) string {
	switch language.ID {
	case "go.mod":
		return tr.SettingsLangGoModule()
	case "gotmpl":
		return tr.SettingsLangGoTemplate()
	case "helm-template":
		return tr.SettingsLangHelmTemplate()
	case "http":
		return tr.SettingsLangHTTPRequest()
	case "jsonc":
		return tr.SettingsLangJSONC()
	case "properties":
		return tr.SettingsLangProperties()
	case "shellscript":
		return tr.SettingsEditorSchemeShellScript()
	default:
		return language.Name
	}
}

func settingsLanguageChecklist(cx *core.Scope, idPrefix string, heading func() string, disabled func() bool,
	checked func(id string) bool, toggle func(id string, on bool)) core.Node {
	tr := locales.For(cx)
	columns := [2][]core.Node{}
	for index, language := range settingsLanguageCatalog() {
		language := language
		label := func() string { return settingsLanguageLabel(tr, language) }
		check := settingsCheckbox(cx, idPrefix+language.ID, label,
			func() bool { return checked(language.ID) },
			func(on bool) { toggle(language.ID, on) })
		rowView := settingsSearchRow(cx, label, settingsDependentCheckbox(cx, check, disabled))
		rowView.Style.Padding = core.Symmetric(1, 6)
		rowView.Style.MinHeight = core.Pt(26)
		columns[index%2] = append(columns[index%2], rowView)
	}
	column := core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), AlignItems: core.AlignStretch}
	grid := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignStart, Gap: 12, Width: core.Pct(100)}, Children: []core.Node{
		core.View{Style: column, Children: columns[0]},
		core.View{Style: column, Children: columns[1]},
	}}
	return core.View{Style: core.Style{AlignSelf: core.AlignStretch, Gap: 4}, Children: []core.Node{
		core.Text{ContentFunc: heading, Style: core.Style{FontSize: labelSize},
			StyleFunc: ui.Colored(role(cx, "textMuted"))},
		grid,
	}}
}

func settingsLanguageSearchTerms(tr, en locales.Messages) []string {
	languages := settingsLanguageCatalog()
	terms := make([]string, 0, len(languages)*2)
	for _, language := range languages {
		terms = append(terms, settingsLanguageLabel(tr, language), settingsLanguageLabel(en, language))
	}
	return terms
}

func settingsRadio(cx *core.Scope, id string, label func() string, checked, disabled func() bool, choose func()) base.Radio {
	return base.Radio{TestID: id, LabelFunc: label, Checked: checked, Disabled: disabled,
		OnChange: func(bool) { choose() },
		Style:    row.Merge(core.Style{Gap: 6, MaxWidth: core.Pct(100), FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return core.Style{FocusVisible: hoverStyle(cx).FocusVisible, Disabled: &core.Style{Opacity: core.Alpha(0.55)}}
		},
		Children: []core.Node{
			core.View{Style: center.Merge(core.Style{Width: core.Pt(16), Height: core.Pt(16), CornerRadius: 8, BorderWidth: 1, FlexShrink: core.NoShrink}),
				StyleFunc: func() core.Style {
					p := cx.Palette()
					if checked() {
						return core.Style{Background: p.Accent, BorderColor: p.Accent}
					}
					return core.Style{Background: p.Surface, BorderColor: p.Colors["fieldBorder"]}
				},
				Children: []core.Node{core.Show{When: checked, Then: func(cx *core.Scope) core.Node {
					return core.View{Style: core.Style{Width: core.Pt(6), Height: core.Pt(6), CornerRadius: 3},
						StyleFunc: ui.Filled(role(cx, "dialog"))}
				}}},
			},
			settingsLabel(cx, label),
		}}
}

func settingsInteger(cx *core.Scope, id string, label func() string, minimum, maximum int,
	value func() int, update func(int), disabled func() bool) core.Node {
	number := func(v int) *float64 {
		f := float64(v)
		return &f
	}
	hidden := core.Style{Display: core.DisplayNone}
	return base.NumberInput{TestID: id, LabelFunc: label, Disabled: disabled,
		Value: func() *float64 { return number(value()) }, Min: func() *float64 { return number(minimum) },
		Max: func() *float64 { return number(maximum) }, Snap: true, OnCommit: true, Live: true,
		OnChange: func(value *float64) {
			if value != nil {
				update(int(*value))
			}
		},
		Style:                core.Style{Width: core.Pt(64), Height: core.Pt(28), FlexShrink: core.NoShrink, Direction: core.Row, AlignItems: core.AlignStretch},
		InputStyle:           core.Style{Width: core.Pct(100), Height: core.Pt(28), MinWidth: core.Pt(32), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
		InputStyleFunc:       func() core.Style { return settingsFieldStyle(cx) },
		IncrementButtonStyle: hidden, DecrementButtonStyle: hidden,
	}
}
