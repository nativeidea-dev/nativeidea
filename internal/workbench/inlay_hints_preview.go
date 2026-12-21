package workbench

import (
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/locales"
)

type inlayHintPreviewPart struct {
	text string
	hint bool
}

type inlayHintExample struct {
	id, language, file string
	label              func() string
	field              func(*inlayHintPreferences) *bool
	parts              []inlayHintPreviewPart
}

func inlayHintExamples(tr locales.Messages) []inlayHintExample {
	return []inlayHintExample{
		{id: "types", language: "rust", file: "total.rs", label: tr.SettingsInlayHintsTypes,
			field: func(p *inlayHintPreferences) *bool { return &p.Types },
			parts: []inlayHintPreviewPart{
				{text: "fn checkout() {\n    let total"}, {text: ": f64", hint: true},
				{text: " = 42.0 * 1.05;\n    println!(\"{total}\");\n}"},
			}},
		{id: "jsTypes", language: "typescript", file: "total.ts", label: tr.SettingsInlayJSTypes,
			field: func(p *inlayHintPreferences) *bool { return &p.JSTypes },
			parts: []inlayHintPreviewPart{
				{text: "function checkout(price: number)"}, {text: ": number", hint: true},
				{text: " {\n  const total"}, {text: ": number", hint: true},
				{text: " = price * 1.05;\n  return total;\n}"},
			}},
		{id: "parameterNames", language: "rust", file: "layout.rs", label: tr.SettingsInlayHintsParameterNames,
			field: func(p *inlayHintPreferences) *bool { return &p.ParameterNames },
			parts: []inlayHintPreviewPart{
				{text: "fn layout() {\n    resize("}, {text: "width:", hint: true},
				{text: "640, "}, {text: "height:", hint: true}, {text: "480);\n}"},
			}},
		{id: "closingLabels", language: "dart", file: "home.dart", label: tr.SettingsInlayHintsClosingLabels,
			field: func(p *inlayHintPreferences) *bool { return &p.ClosingLabels },
			parts: []inlayHintPreviewPart{
				{text: "Widget build(BuildContext context) {\n  return Center(\n    child: Text('Hi'),\n  );"},
				{text: "// Center", hint: true}, {text: "\n}"},
			}},
		{id: "otherHints", language: "go", file: "retry.go", label: tr.SettingsInlayHintsOther,
			field: func(p *inlayHintPreferences) *bool { return &p.OtherHints },
			parts: []inlayHintPreviewPart{
				{text: "package retry\n\nconst delay = 5 * 60"}, {text: "= 300", hint: true},
			}},
	}
}

func inlayHintsExamplesView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	examples := inlayHintExamples(tr)
	english := inlayHintExamples(locales.In("en"))
	selection := base.NewSelection(cx, false)
	selection.Set(0)
	type categorySelection struct {
		query string
		index int
	}
	chosen := core.NewSignal(cx, categorySelection{})
	query := func() string {
		if value := settingsQueryValue.Use(cx); value != nil {
			return value()
		}
		return ""
	}
	listFocus := new(core.Ref)
	choose := func(index int) {
		selection.Set(index)
		chosen.Set(categorySelection{query: query(), index: index})
		listFocus.Focus()
	}
	width := core.NewSignal(cx, core.Points(0))
	focused := core.NewSignal(cx, false)
	narrow := func() bool { return width.Get() > 0 && width.Get() <= 440 }
	cx.Effect(func() {
		current, value := chosen.Get(), query()
		index := current.index
		terms := strings.Fields(strings.ToLower(value))
		if len(terms) != 0 && current.query != value {
			for index, example := range examples {
				label := strings.ToLower(example.label() + " " + english[index].label())
				matches := true
				for _, term := range terms {
					matches = matches && strings.Contains(label, term)
				}
				if matches {
					selection.Set(index)
					return
				}
			}
		}
		selection.Set(index)
	})
	list := base.List{
		TestID: "settings.inlayHints.categories", Label: tr.SettingsInlayHintsCategories(), Selection: selection,
		Count: func() int { return len(examples) }, EstimatedSize: 24,
		OnSelectionChange: func(s *base.Selection) {
			index, _ := s.Cursor().(int)
			choose(index)
		},
		RowLabel: func(index int) string { return examples[index].label() },
		Row: func(cx *core.Scope, row core.ListRow) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				example := examples[row.Index()]
				label := settingsLabel(cx, example.label)
				label.TestID = "settings.inlayHints.category." + example.id
				label.MaxLines = 1
				label.OnPress = func(core.PressEvent) { choose(row.Index()) }
				return label
			})
		},
		Style:     core.Style{FlexGrow: 1, MinWidth: core.Pt(0), MinHeight: core.Pt(98), BorderWidth: 1, CornerRadius: 4},
		StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "fieldBorder")()} },
		ListStyle: core.Style{Padding: core.Edges{Left: 6, Right: 6}},
		ItemStyle: core.Style{Height: core.Pt(24), JustifyContent: core.JustifyCenter,
			Padding: core.Edges{Left: 8, Right: 8}, CornerRadius: 5},
		ItemStyleFunc: func() core.Style {
			selected := role(cx, "inactiveRow")()
			if focused.Get() {
				selected = cx.Palette().Selection
			}
			return core.Style{Color: role(cx, "strong")(),
				Hover:        &core.Style{Background: role(cx, "treeHover")()},
				AriaSelected: &core.Style{Background: selected}}
		},
	}
	// The outer list owns keyboard focus. Category presses move it away
	// from the search field, including when the selected category is pressed.
	listView := list.Render(cx).(core.View)
	listView.Ref = listFocus
	details := core.Dynamic(func(cx *core.Scope) core.Node {
		index, _ := selection.Cursor().(int)
		example := examples[index]
		check := settingsCheckbox(cx, "settings.inlayHints."+example.id, example.label, func() bool {
			prefs := d.inlayHints.Get()
			return *example.field(&prefs)
		}, func(enabled bool) {
			d.updateInlayHints(func(p *inlayHintPreferences) { *example.field(p) = enabled })
		})
		check.Style.MinHeight = core.Pt(26)
		return core.View{TestID: "settings.inlayHints.details", Style: core.Style{MinWidth: core.Pt(0), Gap: 8},
			StyleFunc: func() core.Style {
				if narrow() {
					return core.Style{Width: core.Pct(100)}
				}
				return core.Style{FlexGrow: 1, FlexBasis: core.Pt(0)}
			}, Children: []core.Node{
				settingsDependentCheckbox(cx, check, func() bool { return !d.inlayHints.Get().Enabled }),
				inlayHintsPreview(cx, d, example),
			}}
	})
	return core.View{TestID: "settings.inlayHints.examples", Style: core.Style{Width: core.Pct(100), Gap: 16,
		Margin: core.Edges{Top: -6}, Padding: core.Edges{Top: 8, Bottom: 8}},
		OnLayout: func(bounds core.Bounds) { width.Set(bounds.Size.Width) },
		StyleFunc: func() core.Style {
			if narrow() {
				return core.Style{Direction: core.Column}
			}
			return core.Style{Direction: core.Row}
		}, Children: []core.Node{
			core.View{TestID: "settings.inlayHints.categoryList", Style: core.Style{MinWidth: core.Pt(0)},
				OnFocusIn: func() { focused.Set(true) }, OnFocusOut: func() { focused.Set(false) },
				StyleFunc: func() core.Style {
					if narrow() {
						return core.Style{Width: core.Pct(100), Height: core.Pt(98)}
					}
					return core.Style{Width: core.Pct(45)}
				}, Children: []core.Node{listView}},
			details,
		}}
}

func inlayHintsPreview(cx *core.Scope, d *settingsDialog, example inlayHintExample) core.Node {
	tr := locales.For(cx)
	code := core.Text{TestID: "settings.inlayHints.preview.code",
		StyleFunc: func() core.Style {
			font := d.editorFont.Get().value()
			return core.Style{FontFamily: font.fontFamily(), FontSize: core.Points(font.Size), LineHeight: core.Points(font.LineHeight),
				FontWeight: 400,
				MinHeight:  core.Pt(core.Points(4*font.LineHeight + 24)), Padding: core.Symmetric(12, 8), Color: role(cx, "editorText")()}
		},
		SpansFunc: func() []core.Span {
			prefs := d.inlayHints.Get()
			shown := prefs.Enabled && *example.field(&prefs) && prefs.inlayHintsLanguageEnabled(example.language)
			var spans []core.Span
			for index, part := range example.parts {
				if !part.hint {
					spans = append(spans, core.Span{Content: part.text})
				} else if shown {
					spans = append(spans, core.Span{Attachment: core.Text{
						TestID: "settings.inlayHints.preview.hint." + strconv.Itoa(index), Content: part.text,
						Style: core.Style{Margin: core.Edges{Left: 2, Right: 2}, Padding: core.Edges{Left: 4, Right: 4}, CornerRadius: 4},
						StyleFunc: func() core.Style {
							font := d.editorFont.Get().value()
							return core.Style{FontFamily: d.appearance.Get().font.fontFamily(), FontSize: core.Points(font.Size) * .9,
								FontWeight: 400,
								Background: role(cx, "editorInlayBackground")(), Color: role(cx, "editorInlayText")()}
						},
					}})
				}
			}
			return spans
		},
	}
	return core.View{TestID: "settings.inlayHints.preview", Role: core.RoleGroup, LabelFunc: tr.SettingsInlayHintsPreview,
		Style: core.Style{BorderWidth: 1, CornerRadius: 4, MinWidth: core.Pt(0)},
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "fieldBorder")(), Background: role(cx, "editorSurface")()}
		}, Children: []core.Node{
			core.View{Style: row.Merge(core.Style{JustifyContent: core.JustifySpaceBetween, Wrap: core.Wrap, Gap: 8,
				Padding: core.Symmetric(4, 8)}),
				StyleFunc: func() core.Style {
					return core.Style{BorderColor: role(cx, "line")(), Color: role(cx, "textMuted")(), FontSize: 12}
				},
				Children: []core.Node{
					core.Text{ContentFunc: tr.SettingsInlayHintsPreview},
					core.Text{TestID: "settings.inlayHints.preview.file", Content: example.file},
				}},
			core.View{Style: core.Style{Height: core.Pt(1)}, StyleFunc: func() core.Style {
				return core.Style{Background: role(cx, "line")()}
			}},
			code,
		}}
}
