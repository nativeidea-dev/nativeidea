package workbench

import (
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/locales"
)

const smartKeysSettingsPage = "editor.general.smartKeys"

type smartKeysPreferences struct {
	PlainHome, NoBracketPairs, NoQuotePairs, CamelHumps, ReplaceSelection     bool
	NoTabOut, KeepSemicolon, SeparateTags, CopyIndent, NoDocStub              bool
	KeepLiteralPaste                                                          bool
	NoCopyLineWhenNoSelection, NoSelectCopiedLine                             bool
	SkipSnakeCase, SkipScreamingSnakeCase, SkipKebabCase                      bool
	SkipCamelCase, SkipPascalCase                                             bool
	Backspace, Paste, LinePasteMode                                           int
}

const (
	linePasteAbove = iota
	linePasteAtCaret
	linePasteTrim
)

const (
	backspaceProper = iota
	backspaceNearest
	backspaceDisabled
)

const (
	pasteIndentEachLine = iota
	pasteIndentBlock
	pasteUnchanged
)

func (w *workbench) smartKeysSettingsView(cx *core.Scope, draft *core.Signal[smartKeysPreferences]) core.Node {
	tr := locales.For(cx)
	const prefix = "settings.smartKeys"
	check := func(id string, label, hint func() string, field func(*smartKeysPreferences) *bool, inverted bool) core.Node {
		control := settingsCheckbox(cx, prefix+"."+id, label, func() bool {
			p := draft.Get()
			return *field(&p) != inverted
		}, func(on bool) {
			draft.Update(func(p smartKeysPreferences) smartKeysPreferences { *field(&p) = on != inverted; return p })
		})
		var content core.Node = control
		if hint != nil {
			content = settingsCheckboxHint(cx, control, hint)
		}
		return editorSettingsRow(cx, label, content)
	}
	picker := func(id string, label func() string, options []func() string, values []int,
		field func(*smartKeysPreferences) *int) core.Node {
		return editorSettingsRow(cx, label, labeledField(150, settingsLabelWithColon(cx, label),
			w.welcomeSelect(cx, welcomePicker{id: prefix + "." + id, label: label, minWidth: 180,
				options: options,
				selected: func() int {
					p := draft.Get()
					for i, value := range values {
						if value == *field(&p) {
							return i
						}
					}
					return 0
				}, choose: func(i int) {
					draft.Update(func(p smartKeysPreferences) smartKeysPreferences { *field(&p) = values[i]; return p })
				}})))
	}
	checkDisabled := func(id string, label, hint func() string, field func(*smartKeysPreferences) *bool, inverted bool, disabled func() bool) core.Node {
		control := settingsDependentCheckbox(cx, settingsCheckbox(cx, prefix+"."+id, label, func() bool {
			p := draft.Get()
			return *field(&p) != inverted
		}, func(on bool) {
			draft.Update(func(p smartKeysPreferences) smartKeysPreferences { *field(&p) = on != inverted; return p })
		}), disabled)
		var content core.Node = control
		if hint != nil {
			content = settingsCheckboxHint(cx, control, hint)
		}
		return editorSettingsRow(cx, label, content)
	}
	noLineCopy := func() bool { return draft.Get().NoCopyLineWhenNoSelection }
	body := core.View{Style: core.Style{AlignSelf: core.AlignStretch}, Children: []core.Node{
		check("home", tr.SettingsSmartHome, nil, func(p *smartKeysPreferences) *bool { return &p.PlainHome }, true),
		check("brackets", tr.SettingsPairBrackets, tr.SettingsPairBracketsHint, func(p *smartKeysPreferences) *bool { return &p.NoBracketPairs }, true),
		check("quotes", tr.SettingsPairQuotes, nil, func(p *smartKeysPreferences) *bool { return &p.NoQuotePairs }, true),
		check("camelHumps", tr.SettingsCamelHumps, tr.SettingsCamelHumpsHint, func(p *smartKeysPreferences) *bool { return &p.CamelHumps }, false),
		check("surround", tr.SettingsSurroundSelection, nil, func(p *smartKeysPreferences) *bool { return &p.ReplaceSelection }, true),
		check("tabOut", tr.SettingsTabOutOfPair, nil, func(p *smartKeysPreferences) *bool { return &p.NoTabOut }, true),
		check("semicolon", tr.SettingsSmartSemicolon, tr.SettingsSmartSemicolonHint, func(p *smartKeysPreferences) *bool { return &p.KeepSemicolon }, true),
		check("tags", tr.SettingsLinkedTags, nil, func(p *smartKeysPreferences) *bool { return &p.SeparateTags }, true),
		editorSettingsSection(cx, tr.SettingsSmartLineCopyPaste, false,
			check("noCopyLine", tr.SettingsSmartNoCopyLine, nil, func(p *smartKeysPreferences) *bool { return &p.NoCopyLineWhenNoSelection }, false),
			core.View{Style: core.Style{AlignSelf: core.AlignStretch, Padding: core.Edges{Left: 20}}, Children: []core.Node{
				checkDisabled("noSelectCopiedLine", tr.SettingsSmartNoSelectCopiedLine, nil, func(p *smartKeysPreferences) *bool { return &p.NoSelectCopiedLine }, false, noLineCopy),
			}},
			picker("linePasteMode", tr.SettingsSmartLinePasteMode,
				[]func() string{tr.SettingsSmartLinePasteAbove, tr.SettingsSmartLinePasteCaret, tr.SettingsSmartLinePasteTrim},
				[]int{linePasteAbove, linePasteAtCaret, linePasteTrim},
				func(p *smartKeysPreferences) *int { return &p.LinePasteMode })),
		editorSettingsSection(cx, tr.SettingsSmartEnter, false,
			check("indent", tr.SettingsSmartIndent, nil, func(p *smartKeysPreferences) *bool { return &p.CopyIndent }, true),
			check("docStub", tr.SettingsDocumentationStub, nil, func(p *smartKeysPreferences) *bool { return &p.NoDocStub }, true)),
		core.View{Style: core.Style{Margin: core.Edges{Top: 22}}, Children: []core.Node{
			picker("backspace", tr.SettingsBackspaceUnindent, []func() string{tr.SettingsProperIndent, tr.SettingsNearestIndent, tr.SettingsDisabled},
				[]int{backspaceProper, backspaceNearest, backspaceDisabled}, func(p *smartKeysPreferences) *int { return &p.Backspace }),
			picker("paste", tr.SettingsReformatPaste, []func() string{tr.SettingsNone, tr.SettingsIndentBlock, tr.SettingsIndentEachLine},
				[]int{pasteUnchanged, pasteIndentBlock, pasteIndentEachLine}, func(p *smartKeysPreferences) *int { return &p.Paste }),
			check("escapePaste", tr.SettingsEscapePaste, nil, func(p *smartKeysPreferences) *bool { return &p.KeepLiteralPaste }, true),
		}},
		editorSettingsSection(cx, tr.SettingsSmartCycleCase, false,
			check("cycleSnake", func() string { return "snake_case" }, nil, func(p *smartKeysPreferences) *bool { return &p.SkipSnakeCase }, true),
			check("cycleScreaming", func() string { return "SCREAMING_SNAKE_CASE" }, nil, func(p *smartKeysPreferences) *bool { return &p.SkipScreamingSnakeCase }, true),
			check("cycleKebab", func() string { return "kebab-case" }, nil, func(p *smartKeysPreferences) *bool { return &p.SkipKebabCase }, true),
			check("cycleCamel", func() string { return "camelCase" }, nil, func(p *smartKeysPreferences) *bool { return &p.SkipCamelCase }, true),
			check("cyclePascal", func() string { return "PascalCase" }, nil, func(p *smartKeysPreferences) *bool { return &p.SkipPascalCase }, true)),
	}}
	return settingsPage(cx, prefix, []func() string{tr.EditorSettings, tr.GeneralSettings, tr.SettingsSmartKeys}, body)
}
