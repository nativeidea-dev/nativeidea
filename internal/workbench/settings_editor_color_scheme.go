package workbench

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/locales"
)

type editorHighlightPreferences struct {
	SemanticHighlighting bool
	DimInactiveCode      bool
	RainbowBrackets      bool
	RainbowAngleBrackets bool
}

var defaultEditorHighlightPreferences = editorHighlightPreferences{
	DimInactiveCode: true,
}

func (w *workbench) editorColorSchemeSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	draft := d.appearance
	page := d.page.Get()
	change := func(update func(*appearancePreferences)) {
		next := draft.Get()
		update(&next)
		draft.Set(next)
	}
	controls := core.View{Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), MaxWidth: core.Pct(100)}), Children: []core.Node{
		w.editorSchemePicker(cx, "settings.editorColorScheme.scheme", func() string { return draft.Get().editorSchemeID }, d.editorSchemes.Get,
			func(id string) {
				change(func(p *appearancePreferences) { p.editorSchemeID = id })
				if scheme, ok := editorSchemeFromID(id); ok {
					change(func(p *appearancePreferences) { p.editorScheme = scheme })
				}
			}),
		ui.Button{TestID: "settings.editorColorScheme.import", TextFunc: tr.SettingsEditorSchemeImport,
			Variant: ui.ButtonOutline, OnPress: func() { w.importEditorColorScheme(cx, d) },
			Style: core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 4}},
		ui.Button{TestID: "settings.editorColorScheme.export", TextFunc: tr.SettingsEditorSchemeExport,
			Variant: ui.ButtonOutline, Disabled: func() bool {
				id := draft.Get().editorSchemeID
				if _, ok := d.editorSchemes.Get()[id]; ok {
					return false
				}
				_, ok := editorSchemeFromID(id)
				return !ok
			}, OnPress: func() { w.exportEditorColorScheme(cx, d) },
			Style: core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 4}},
		ui.Button{TestID: "settings.editorColorScheme.delete", TextFunc: tr.SettingsEditorSchemeDelete,
			Variant: ui.ButtonOutline, Disabled: func() bool {
				id := draft.Get().editorSchemeID
				if _, builtIn := editorSchemeFromID(id); builtIn {
					return true
				}
				_, ok := d.editorSchemes.Get()[id]
				return !ok
			}, OnPress: func() { d.editorSchemeDeleteOpen.Set(true) },
			Style: core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 4}},
	}}
	fields := []core.Node{
		appearanceThemeField(cx, tr.EditorColorScheme, 0, controls),
	}
	if page == editorColorSchemeLanguageDefaultsPage {
		fields = append(fields, w.editorSchemeLanguageDefaultsOptions(cx, d))
	}
	fields = append(fields,
		w.editorSchemeSubpageLinks(cx, d),
		w.editorSchemeAttributesView(cx, d, editorColorSchemeScopeForPage(page)),
	)
	crumbs := []func() string{tr.EditorSettings, tr.SettingsColorScheme}
	if sub := editorColorSchemePageLabel(tr, page); sub != nil {
		crumbs = append(crumbs, sub)
	}
	return core.Group{settingsPageWithHeader("settings.editorColorScheme", settingsBreadcrumb(cx, crumbs...), fields...),
		w.editorSchemeDeleteDialog(cx, d), w.editorSchemeImportConflictDialog(cx, d)}
}

func (w *workbench) editorSchemeLanguageDefaultsOptions(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	update := func(change func(*editorHighlightPreferences)) {
		d.editorHighlight.Update(func(p editorHighlightPreferences) editorHighlightPreferences {
			change(&p)
			return p
		})
	}
	check := func(id string, label, hint func() string, value func(editorHighlightPreferences) bool, set func(*editorHighlightPreferences, bool), disabled func() bool) core.Node {
		box := settingsCheckbox(cx, "settings.editorColorScheme."+id, label,
			func() bool { return value(d.editorHighlight.Get()) },
			func(on bool) { update(func(p *editorHighlightPreferences) { set(p, on) }) })
		if disabled != nil {
			box = settingsDependentCheckbox(cx, box, disabled)
		}
		return settingsCheckboxHint(cx, box, hint)
	}
	noRainbow := func() bool { return !d.editorHighlight.Get().RainbowBrackets }
	return core.View{
		TestID: "settings.editorColorScheme.languageDefaultsOptions",
		Style:  core.Style{Gap: 6, MaxWidth: core.Pt(720), AlignSelf: core.AlignStretch},
		Children: []core.Node{
			settingsSectionTitle(cx, tr.SettingsEditorSchemeLanguageDefaults),
			check("semanticHighlighting", tr.SettingsEditorSemanticHighlighting, tr.SettingsEditorSemanticHighlightingHint,
				func(p editorHighlightPreferences) bool { return p.SemanticHighlighting },
				func(p *editorHighlightPreferences, on bool) { p.SemanticHighlighting = on }, nil),
			check("dimInactiveCode", tr.SettingsEditorDimInactiveCode, tr.SettingsEditorDimInactiveCodeHint,
				func(p editorHighlightPreferences) bool { return p.DimInactiveCode },
				func(p *editorHighlightPreferences, on bool) { p.DimInactiveCode = on }, nil),
			check("rainbowBrackets", tr.SettingsEditorRainbowBrackets, tr.SettingsEditorRainbowBracketsHint,
				func(p editorHighlightPreferences) bool { return p.RainbowBrackets },
				func(p *editorHighlightPreferences, on bool) { p.RainbowBrackets = on }, nil),
			core.View{
				Style: core.Style{Padding: core.Edges{Left: 20}},
				Children: []core.Node{
					check("rainbowAngleBrackets", tr.SettingsEditorRainbowAngleBrackets, tr.SettingsEditorRainbowAngleBracketsHint,
						func(p editorHighlightPreferences) bool { return p.RainbowAngleBrackets },
						func(p *editorHighlightPreferences, on bool) { p.RainbowAngleBrackets = on }, noRainbow),
				},
			},
		},
	}
}

func (w *workbench) editorSchemeSubpageLinks(cx *core.Scope, d *settingsDialog) core.Node {
	return core.Show{When: func() bool { return d.page.Get() == editorColorSchemeSettingsPage }, Then: func(cx *core.Scope) core.Node {
		tr := locales.For(cx)
		links := editorColorSchemeSubpages(tr)
		children := make([]core.Node, 0, len(links)*2+1)
		children = append(children, settingsSectionTitle(cx, tr.SettingsEditorSchemePages))
		for _, page := range links {
			id := page.ID
			label := page.Label
			children = append(children, base.Button{TestID: "settings.editorColorScheme.page." + id, Label: label, OnPress: func(core.PressEvent) {
				d.navigation.selectPage(id)
			}, Style: core.Style{Padding: core.Symmetric(4, 6), CornerRadius: 4}, StyleFunc: func() core.Style {
				return hoverStyle(cx)
			}, Children: []core.Node{core.Text{Content: label}}})
		}
		return core.View{Style: core.Style{Gap: 2, MaxWidth: core.Pt(720)}, Children: children}
	}}
}

type editorSchemeAttributeChoice struct {
	name, label, scope string
}

func editorSchemeAttributeChoices(scheme importedEditorScheme, scope string) []editorSchemeAttributeChoice {
	choices := make([]editorSchemeAttributeChoice, 0, len(scheme.Attributes))
	for name, attribute := range scheme.Attributes {
		if attribute.Name == "" {
			attribute.Name = name
		}
		attributeScope := editorSchemeAttributeScope(attribute)
		if scope != "" && !strings.EqualFold(scope, attributeScope) {
			continue
		}
		choices = append(choices, editorSchemeAttributeChoice{name: name, label: editorSchemeAttributeLabel(attribute.Name), scope: attributeScope})
	}
	slices.SortFunc(choices, func(a, b editorSchemeAttributeChoice) int {
		if result := strings.Compare(a.label, b.label); result != 0 {
			return result
		}
		return strings.Compare(a.name, b.name)
	})
	return choices
}

func editorSchemeAttributeLabel(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "Text"
	}
	words := strings.FieldsFunc(strings.ToLower(name), func(r rune) bool { return r == '_' || r == '-' })
	for index, word := range words {
		if word == "default" || word == "text" {
			words[index] = strings.ToUpper(word[:1]) + word[1:]
			continue
		}
		if len(word) > 0 {
			words[index] = strings.ToUpper(word[:1]) + word[1:]
		}
	}
	return strings.Join(words, " ")
}

func editorSchemeAttributeScope(attribute editorSchemeAttribute) string {
	if language := strings.TrimSpace(attribute.Language); language != "" {
		return language
	}
	if attribute.Role == "editorText" || !strings.HasPrefix(attribute.Role, "syntax") {
		return "General"
	}
	return "Language Defaults"
}

func editorSchemeAttributeScopes(scheme importedEditorScheme) []string {
	scopes := []string{"General", "Language Defaults"}
	seen := map[string]bool{"General": true, "Language Defaults": true}
	for _, attribute := range scheme.Attributes {
		scope := editorSchemeAttributeScope(attribute)
		if seen[scope] {
			continue
		}
		seen[scope] = true
		scopes = append(scopes, scope)
	}
	slices.SortFunc(scopes[1:], strings.Compare)
	return scopes
}

func (w *workbench) builtInEditorSchemeWithAttributes(id string, setting appearanceSetting, tr locales.Messages) importedEditorScheme {
	scheme := w.builtInEditorSchemeForExport(id, setting, tr)
	resolved := setting
	if resolved == followSystem {
		resolved = w.preferredThemes.Get().theme(w.cx.Env().Dark())
	}
	theme, _ := workbenchTheme(resolved, resolveAccentRGB(w.cx, w.accent.Get()), w.appearanceAccessibility.Get().RedGreenVision)
	palette := theme.Light.Colors
	if resolved == islandsDark || resolved == highContrast || resolved == solarizedDark {
		palette = theme.Dark.Colors
	}
	attr := func(name, roleName, scope string) {
		color := palette[roleName]
		if color == 0 {
			color = palette["editorText"]
		}
		a := editorSchemeAttribute{
			Name:          name,
			Role:          roleName,
			Language:      scope,
			Foreground:    color,
			HasForeground: color != 0,
		}
		if name == "DEFAULT_TEXT" {
			if bg := palette["editorSurface"]; bg != 0 {
				a.Background, a.HasBackground = bg, true
			}
		}
		scheme.Attributes[name] = a
	}
	scheme.Attributes = make(map[string]editorSchemeAttribute)
	// General
	attr("DEFAULT_TEXT", "editorText", "")
	attr("CARET_ROW", "caretLine", "")
	attr("SELECTION", "selection", "")
	attr("LINE_NUMBER", "textMuted", "")
	// Language Defaults
	attr("DEFAULT_KEYWORD", "syntaxKeyword", "")
	attr("DEFAULT_STRING", "syntaxString", "")
	attr("DEFAULT_NUMBER", "syntaxNumber", "")
	attr("DEFAULT_LINE_COMMENT", "syntaxComment", "")
	attr("DEFAULT_FUNCTION_DECLARATION", "syntaxFunction", "")
	attr("DEFAULT_CLASS_NAME", "syntaxType", "")
	attr("DEFAULT_CONSTANT", "syntaxConstant", "")
	attr("DEFAULT_IDENTIFIER", "syntaxVariable", "")
	attr("DEFAULT_OPERATOR", "syntaxOperator", "")
	// Debugger
	attr("BREAKPOINT_ATTRIBUTES", "danger", "Debugger")
	attr("EXECUTIONPOINT_ATTRIBUTES", "accent", "Debugger")
	attr("DEBUGGER_INLINED_VALUES", "textMuted", "Debugger")
	// Console Colors
	attr("CONSOLE_NORMAL_OUTPUT", "editorText", "Console Colors")
	attr("CONSOLE_ERROR_OUTPUT", "danger", "Console Colors")
	attr("CONSOLE_SYSTEM_OUTPUT", "info", "Console Colors")
	attr("LOG_WARNING_OUTPUT", "warning", "Console Colors")
	// Git
	attr("FILESTATUS_ADDED", "success", "Git")
	attr("FILESTATUS_MODIFIED", "info", "Git")
	attr("FILESTATUS_DELETED", "textMuted", "Git")
	attr("FILESTATUS_MERGED_WITH_CONFLICTS", "danger", "Git")
	// Diff & Merge
	attr("DIFF_INSERTED", "success", "Diff & Merge")
	attr("DIFF_DELETED", "danger", "Diff & Merge")
	attr("DIFF_MODIFIED", "info", "Diff & Merge")
	attr("DIFF_CONFLICT", "warning", "Diff & Merge")
	scheme.DefaultAttributes = maps.Clone(scheme.Attributes)
	scheme.DefaultColors = maps.Clone(scheme.Colors)
	return scheme
}

func cloneImportedEditorScheme(scheme importedEditorScheme) importedEditorScheme {
	scheme.Colors = maps.Clone(scheme.Colors)
	scheme.Attributes = maps.Clone(scheme.Attributes)
	scheme.DefaultColors = maps.Clone(scheme.DefaultColors)
	scheme.DefaultAttributes = maps.Clone(scheme.DefaultAttributes)
	return scheme
}

func cloneEditorSchemes(schemes map[string]importedEditorScheme) map[string]importedEditorScheme {
	cloned := make(map[string]importedEditorScheme, len(schemes))
	for id, scheme := range schemes {
		cloned[id] = cloneImportedEditorScheme(scheme)
	}
	return cloned
}

func (w *workbench) editorSchemeAttributesView(cx *core.Scope, d *settingsDialog, pageScope string) core.Node {
	tr := locales.For(cx)
	selectedScope := core.NewSignal(cx, "General")
	selectedAttribute := core.NewSignal(cx, "")
	currentScheme := func() (importedEditorScheme, bool) {
		id := d.appearance.Get().editorSchemeID
		if scheme, ok := d.editorSchemes.Get()[id]; ok {
			return scheme, true
		}
		if setting, builtIn := editorSchemeFromID(id); builtIn {
			return w.builtInEditorSchemeWithAttributes(id, setting, tr), true
		}
		return importedEditorScheme{}, false
	}
	updateAttribute := func(name string, update func(*editorSchemeAttribute)) {
		id := d.appearance.Get().editorSchemeID
		d.editorSchemes.Update(func(schemes map[string]importedEditorScheme) map[string]importedEditorScheme {
			scheme, ok := schemes[id]
			if !ok {
				setting, builtIn := editorSchemeFromID(id)
				if !builtIn {
					return schemes
				}
				scheme = w.builtInEditorSchemeWithAttributes(id, setting, tr)
			}
			scheme = cloneImportedEditorScheme(normalizeImportedEditorScheme(scheme))
			if scheme.Attributes == nil {
				scheme.Attributes = make(map[string]editorSchemeAttribute)
			}
			if scheme.Colors == nil {
				scheme.Colors = make(map[string]core.Color)
			}
			attribute := scheme.Attributes[name]
			attribute.Name = name
			update(&attribute)
			scheme.Attributes[name] = attribute
			if attribute.Role != "" && attribute.Language == "" {
				if attribute.HasForeground {
					scheme.Colors[attribute.Role] = attribute.Foreground
				}
				if attribute.Role == "editorText" && attribute.HasBackground {
					scheme.Colors["editorSurface"] = attribute.Background
				}
			}
			schemes = cloneEditorSchemes(schemes)
			schemes[id] = scheme
			return schemes
		})
	}
	resetScheme := func() {
		id := d.appearance.Get().editorSchemeID
		d.editorSchemes.Update(func(schemes map[string]importedEditorScheme) map[string]importedEditorScheme {
			scheme, ok := schemes[id]
			if !ok {
				return schemes
			}
			schemes = cloneEditorSchemes(schemes)
			if _, builtIn := editorSchemeFromID(id); builtIn {
				delete(schemes, id)
				return schemes
			}
			schemes[id] = resetImportedEditorScheme(cloneImportedEditorScheme(scheme))
			return schemes
		})
	}
	attribute := func() (editorSchemeAttribute, bool) {
		scheme, ok := currentScheme()
		if !ok {
			return editorSchemeAttribute{}, false
		}
		name := selectedAttribute.Get()
		scope := pageScope
		if scope == "" {
			scope = selectedScope.Get()
		}
		if value, exists := scheme.Attributes[name]; exists && (scope == "" || strings.EqualFold(editorSchemeAttributeScope(value), scope)) {
			return value, true
		}
		for _, choice := range editorSchemeAttributeChoices(scheme, scope) {
			if value, exists := scheme.Attributes[choice.name]; exists {
				return value, true
			}
		}
		return editorSchemeAttribute{}, false
	}
	color := func(has func(editorSchemeAttribute) bool, value func(editorSchemeAttribute) core.Color, fallback func() core.Color) func() core.Color {
		return func() core.Color {
			if current, ok := attribute(); ok && has(current) {
				return value(current)
			}
			return fallback()
		}
	}
	colorField := func(id string, label func() string, value func() core.Color, set func(*editorSchemeAttribute, core.Color)) core.Node {
		return core.View{Style: row.Merge(core.Style{Gap: 8, AlignItems: core.AlignCenter, Wrap: core.Wrap}), Children: []core.Node{
			settingsLabel(cx, settingsLabelWithColon(cx, label)),
			ui.ColorWell{TestID: id, Label: label(), Value: value, Picker: ui.ColorPicker{NoAlpha: true}, OnChange: func(next core.Color) {
				name := selectedAttribute.Get()
				if name != "" {
					updateAttribute(name, func(attribute *editorSchemeAttribute) { set(attribute, next) })
				}
			}},
		}}
	}
	return core.Dynamic(func(cx *core.Scope) core.Node {
		scheme, ok := currentScheme()
		if !ok || len(scheme.Attributes) == 0 {
			return core.View{TestID: "settings.editorColorScheme.attributes", Style: core.Style{Gap: 6, MaxWidth: core.Pt(720)}, Children: []core.Node{
				settingsSectionTitle(cx, tr.SettingsEditorSchemeAttributes),
				core.Text{ContentFunc: tr.SettingsEditorSchemeNoAttributes, Style: core.Style{MaxWidth: core.Pt(600)}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				w.editorSchemePreview(cx, d, func() string { return pageScope }),
			}}
		}
		scopes := editorSchemeAttributeScopes(scheme)
		scope := pageScope
		if scope == "" {
			scope = selectedScope.Get()
		} else if !strings.EqualFold(selectedScope.Get(), scope) {
			selectedScope.Set(scope)
		}
		if !slices.ContainsFunc(scopes, func(value string) bool { return strings.EqualFold(value, scope) }) {
			if pageScope == "" {
				scope = scopes[0]
				selectedScope.Set(scope)
			}
		}
		choices := editorSchemeAttributeChoices(scheme, scope)
		if len(choices) == 0 {
			choices = editorSchemeAttributeChoices(scheme, "")
		}
		if !slices.ContainsFunc(choices, func(choice editorSchemeAttributeChoice) bool { return choice.name == selectedAttribute.Get() }) {
			selectedAttribute.Set(choices[0].name)
		}
		labels := make([]func() string, len(choices))
		for index := range choices {
			choice := choices[index]
			labels[index] = func() string { return choice.label }
		}
		scopeLabels := make([]func() string, len(scopes))
		for index := range scopes {
			scope := scopes[index]
			scopeLabels[index] = func() string {
				return editorColorSchemeScopeLabel(tr, scope)
			}
		}
		pickerChildren := []core.Node{settingsLabel(cx, settingsLabelWithColon(cx, tr.SettingsEditorSchemeScope))}
		if pageScope == "" {
			pickerChildren = append(pickerChildren, w.welcomeSelect(cx, welcomePicker{id: "settings.editorColorScheme.scope", label: tr.SettingsEditorSchemeScope, options: scopeLabels, minWidth: 150,
				selected: func() int {
					return max(0, slices.IndexFunc(scopes, func(value string) bool { return strings.EqualFold(value, selectedScope.Get()) }))
				},
				choose: func(index int) { selectedScope.Set(scopes[index]); selectedAttribute.Set("") }}))
		} else {
			pickerChildren = append(pickerChildren, core.View{TestID: "settings.editorColorScheme.scope", Style: core.Style{MinHeight: core.Pt(28), JustifyContent: core.JustifyCenter}, Children: []core.Node{
				core.Text{ContentFunc: func() string {
					return editorColorSchemeScopeLabel(tr, pageScope)
				}},
			}})
		}
		pickers := core.View{Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}), Children: append(pickerChildren,
			settingsLabel(cx, settingsLabelWithColon(cx, tr.SettingsEditorSchemeAttribute)),
			w.welcomeSelect(cx, welcomePicker{id: "settings.editorColorScheme.attribute", label: tr.SettingsEditorSchemeAttribute, options: labels, minWidth: 220,
				selected: func() int {
					return max(0, slices.IndexFunc(choices, func(choice editorSchemeAttributeChoice) bool { return choice.name == selectedAttribute.Get() }))
				},
				choose: func(index int) { selectedAttribute.Set(choices[index].name) }}))}
		selected := func() (editorSchemeAttribute, bool) { return attribute() }
		fontStyle := func(id string, label func() string, bit int) core.Node {
			return settingsCheckbox(cx, "settings.editorColorScheme."+id, label, func() bool {
				value, ok := selected()
				return ok && value.HasFontType && value.FontType&bit != 0
			}, func(on bool) {
				name := selectedAttribute.Get()
				if name != "" {
					updateAttribute(name, func(value *editorSchemeAttribute) {
						value.HasFontType = true
						if on {
							value.FontType |= bit
						} else {
							value.FontType &^= bit
						}
					})
				}
			})
		}
		effect := func(id string, label func() string, effectType int) core.Node {
			return settingsCheckbox(cx, "settings.editorColorScheme."+id, label, func() bool {
				value, ok := selected()
				return ok && value.HasEffectType && value.EffectType == effectType
			}, func(on bool) {
				name := selectedAttribute.Get()
				if name != "" {
					updateAttribute(name, func(value *editorSchemeAttribute) {
						value.HasEffectType = true
						if on {
							value.EffectType = effectType
						} else if value.EffectType == effectType {
							value.EffectType = 0
						}
					})
				}
			})
		}
		foreground := color(func(value editorSchemeAttribute) bool { return value.HasForeground }, func(value editorSchemeAttribute) core.Color { return value.Foreground }, func() core.Color { return role(cx, "editorText")() })
		background := color(func(value editorSchemeAttribute) bool { return value.HasBackground }, func(value editorSchemeAttribute) core.Color { return value.Background }, func() core.Color { return core.Transparent })
		effectColor := color(func(value editorSchemeAttribute) bool { return value.HasEffectColor }, func(value editorSchemeAttribute) core.Color { return value.EffectColor }, func() core.Color { return role(cx, "editorText")() })
		reset := ui.Button{TestID: "settings.editorColorScheme.reset", TextFunc: tr.SettingsEditorSchemeRestoreDefaults,
			Variant: ui.ButtonOutline, Disabled: func() bool {
				value, exists := currentScheme()
				return !exists || !importedEditorSchemeChangedFromDefaults(value)
			}, OnPress: func() { resetScheme() }, Style: core.Style{Height: core.Pt(26), Padding: core.Symmetric(0, 8), CornerRadius: 4}}
		return core.View{TestID: "settings.editorColorScheme.attributes", Style: core.Style{Gap: 6, MaxWidth: core.Pt(720)}, Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Gap: 8, AlignItems: core.AlignCenter}), Children: []core.Node{settingsSectionTitle(cx, tr.SettingsEditorSchemeAttributes), reset}}, pickers,
			colorField("settings.editorColorScheme.foreground", tr.SettingsEditorSchemeForeground, foreground, func(value *editorSchemeAttribute, color core.Color) {
				value.Foreground, value.HasForeground = color, true
			}),
			colorField("settings.editorColorScheme.background", tr.SettingsEditorSchemeBackground, background, func(value *editorSchemeAttribute, color core.Color) {
				value.Background, value.HasBackground = color, true
			}),
			colorField("settings.editorColorScheme.effectColor", tr.SettingsEditorSchemeEffectColor, effectColor, func(value *editorSchemeAttribute, color core.Color) {
				value.EffectColor, value.HasEffectColor = color, true
			}),
			colorField("settings.editorColorScheme.errorStripe", tr.SettingsEditorSchemeErrorStripe, color(func(value editorSchemeAttribute) bool { return value.HasErrorStripe }, func(value editorSchemeAttribute) core.Color { return value.ErrorStripeColor }, func() core.Color { return role(cx, "error")() }), func(value *editorSchemeAttribute, color core.Color) {
				value.ErrorStripeColor, value.HasErrorStripe = color, true
			}),
			editorSettingsSection(cx, tr.SettingsEditorSchemeFontStyle, false, core.View{Style: row.Merge(core.Style{Gap: 12, Wrap: core.Wrap}), Children: []core.Node{
				fontStyle("bold", tr.SettingsEditorSchemeBold, 1), fontStyle("italic", tr.SettingsEditorSchemeItalic, 2),
			}}),
			editorSettingsSection(cx, tr.SettingsEditorSchemeEffects, false, core.View{Style: row.Merge(core.Style{Gap: 12, Wrap: core.Wrap}), Children: []core.Node{
				effect("underline", tr.SettingsEditorSchemeUnderline, 2), effect("strikethrough", tr.SettingsEditorSchemeStrikethrough, 5),
			}}),
			w.editorSchemePreview(cx, d, func() string { return scope }),
		}}
	})
}

type editorSchemePreviewSegment struct {
	text, role, language string
}

func editorSchemePreviewLines(scope string) [][]editorSchemePreviewSegment {
	language := ""
	switch scope {
	case "Go":
		language = "Go"
	case "C", "C++", "C#", "Java", "Kotlin", "Python", "JavaScript", "TypeScript", "YAML", "JSON", "XML", "CSS", "SQL", "Markdown", "PHP", "Rust", "Ruby", "Shell Script", "Swift", "Odin":
		language = scope
	}
	if scope == "General" {
		return [][]editorSchemePreviewSegment{
			{{text: "Text in the editor", role: "editorText"}},
			{{text: "// TODO: inspect this line", role: "syntaxComment"}},
			{{text: "error", role: "syntaxKeyword"}, {text: "  ", role: "editorText"}, {text: "42", role: "syntaxNumber"}},
		}
	}
	if scope == "Python" {
		return [][]editorSchemePreviewSegment{
			{{text: "DEFAULT_TIMEOUT", role: "syntaxConstant", language: language}, {text: ": ", role: "syntaxPunctuation", language: language}, {text: "int", role: "syntaxBuiltin", language: language}, {text: " = ", role: "syntaxPunctuation", language: language}, {text: "30", role: "syntaxNumber", language: language}},
			{{text: "@dataclass", role: "syntaxDecorator", language: language}},
			{{text: "class ", role: "syntaxKeyword", language: language}, {text: "Worker", role: "syntaxType", language: language}, {text: ":", role: "syntaxPunctuation", language: language}},
			{{text: `    """Runs scheduled jobs."""`, role: "syntaxDocstring", language: language}},
			{{text: "    def ", role: "syntaxKeyword", language: language}, {text: "__init__", role: "syntaxMagic", language: language}, {text: "(", role: "syntaxPunctuation", language: language}, {text: "self", role: "syntaxSelf", language: language}, {text: ", name: ", role: "editorText", language: language}, {text: "str", role: "syntaxBuiltin", language: language}, {text: "):", role: "syntaxPunctuation", language: language}},
			{{text: "        ", role: "editorText", language: language}, {text: "self", role: "syntaxSelf", language: language}, {text: ".", role: "syntaxPunctuation", language: language}, {text: "name", role: "syntaxVariable", language: language}, {text: " = ", role: "syntaxPunctuation", language: language}, {text: `f"job:{name}"`, role: "syntaxPythonFString", language: language}},
			{{text: "        run(", role: "editorText", language: language}, {text: "timeout", role: "syntaxKeywordArg", language: language}, {text: "=", role: "syntaxPunctuation", language: language}, {text: "DEFAULT_TIMEOUT", role: "syntaxConstant", language: language}, {text: ")", role: "syntaxPunctuation", language: language}},
		}
	}
	if scope == "Go" {
		return [][]editorSchemePreviewSegment{
			{{text: "package ", role: "syntaxKeyword", language: language}, {text: "service", role: "syntaxPackage", language: language}},
			{{text: "const ", role: "syntaxKeyword", language: language}, {text: "MaxRetries", role: "syntaxConstant", language: language}, {text: " = ", role: "syntaxPunctuation", language: language}, {text: "3", role: "syntaxNumber", language: language}},
			{{text: "// NewService creates a service.", role: "syntaxDocComment", language: language}},
			{{text: "type ", role: "syntaxKeyword", language: language}, {text: "Service", role: "syntaxType", language: language}, {text: " struct { ", role: "syntaxKeyword", language: language}, {text: "Name", role: "syntaxProperty", language: language}, {text: " ", role: "editorText", language: language}, {text: "string", role: "syntaxBuiltinType", language: language}, {text: " }", role: "syntaxPunctuation", language: language}},
			{{text: "func ", role: "syntaxKeyword", language: language}, {text: "NewService", role: "syntaxFunction", language: language}, {text: "(n ", role: "editorText", language: language}, {text: "string", role: "syntaxBuiltinType", language: language}, {text: ") {", role: "syntaxPunctuation", language: language}},
			{{text: "    ", role: "editorText", language: language}, {text: "fmt", role: "syntaxPackage", language: language}, {text: ".", role: "syntaxPunctuation", language: language}, {text: "Printf", role: "syntaxFunctionCall", language: language}, {text: `("ready `, role: "syntaxString", language: language}, {text: "%s", role: "syntaxEscape", language: language}, {text: `", n)`, role: "syntaxString", language: language}},
			{{text: "}", role: "syntaxPunctuation", language: language}},
		}
	}
	if scope == "C" || scope == "C++" {
		return [][]editorSchemePreviewSegment{
			{{text: "#include ", role: "syntaxKeyword", language: language}, {text: "<iostream>", role: "syntaxString", language: language}},
			{{text: "// C/C++ color scheme preview", role: "syntaxComment", language: language}},
			{{text: "namespace ", role: "syntaxKeyword", language: language}, {text: "demo", role: "syntaxType", language: language}, {text: " {", role: "syntaxOperator", language: language}},
			{{text: "int ", role: "syntaxKeyword", language: language}, {text: "compute", role: "syntaxFunction", language: language}, {text: "(const ", role: "syntaxKeyword", language: language}, {text: "char", role: "syntaxType", language: language}, {text: "* label) {", role: "editorText", language: language}},
			{{text: "    return ", role: "syntaxKeyword", language: language}, {text: "42", role: "syntaxNumber", language: language}, {text: "; // ", role: "syntaxComment", language: language}, {text: `"ok"`, role: "syntaxString", language: language}},
			{{text: "}", role: "syntaxOperator", language: language}, {text: " }", role: "syntaxOperator", language: language}},
		}
	}
	return [][]editorSchemePreviewSegment{
		{{text: "package ", role: "syntaxKeyword", language: language}, {text: "main", role: "syntaxType", language: language}},
		{{text: "// Scheme preview", role: "syntaxComment", language: language}},
		{{text: "func ", role: "syntaxKeyword", language: language}, {text: "main", role: "syntaxFunction", language: language}, {text: "() {", role: "syntaxFunctionCall", language: language}},
		{{text: "    value := ", role: "editorText", language: language}, {text: `"hello"`, role: "syntaxString", language: language}, {text: " 42", role: "syntaxNumber", language: language}},
		{{text: "}", role: "syntaxOperator", language: language}},
	}
}

func (w *workbench) editorSchemePreview(cx *core.Scope, d *settingsDialog, scope func() string) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		id := d.appearance.Get().editorSchemeID
		scheme, hasScheme := d.editorSchemes.Get()[id]
		if hasScheme {
			scheme = normalizeImportedEditorScheme(scheme)
		}
		palette := cx.Palette().Colors
		background := palette["editorSurface"]
		if hasScheme {
			if color, ok := scheme.Colors["editorSurface"]; ok {
				background = color
			}
		}
		language := scope()
		lines := editorSchemePreviewLines(language)
		themeIdx := editorSyntaxThemeIndex(palette, cx.Dark())
		children := make([]core.Node, 0, len(lines))
		for index, segments := range lines {
			line := slices.Clone(segments)
			children = append(children, core.Text{TestID: "settings.editorColorScheme.preview.line." + strconv.Itoa(index), Style: core.Style{FontFamily: codeFont, FontSize: bodySize, LineHeight: codeLine}, SpansFunc: func() []core.Span {
				spans := make([]core.Span, 0, len(line))
				for _, segment := range line {
					style := resolveEditorSyntaxStyle(palette, segment.language, editorSyntaxSpan{role: segment.role}, themeIdx, hasScheme, scheme)
					spans = append(spans, core.Span{Content: segment.text, Style: style})
				}
				return spans
			}})
		}
		return core.View{TestID: "settings.editorColorScheme.preview", Style: core.Style{MaxWidth: core.Pt(720), MinHeight: core.Pt(150), Padding: core.All(10), Gap: 2, BorderWidth: 1, CornerRadius: 4, Background: background}, StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		}, Children: children}
	})
}
