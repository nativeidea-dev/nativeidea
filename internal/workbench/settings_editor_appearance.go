package workbench

import (
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/locales"
)

const editorAppearanceSettingsPage = "editor.general.appearance"

const (
	absoluteLineNumbers = iota
	relativeLineNumbers
	hybridLineNumbers
)

type editorAppearancePreferences struct {
	RenderDocComments, NoIntentionBulb                             bool
	DistractionFreeWidth                                           int
	NoCaretBlink, SmoothBlink, BlockCaret, SmoothMovement, Gliding bool
	NoRulers, NoNumbers, MethodSeparators, NoGuides, RainbowGuides bool
	RainbowGuidesFill                                              bool
	Whitespaces, NoLeading, NoInner, NoTrailing                    bool
	CaretPeriod, NumberMode                                        int
}

var defaultEditorAppearancePreferences = editorAppearancePreferences{CaretPeriod: 500, DistractionFreeWidth: 80}

func (w *workbench) editorAppearanceSettingsView(cx *core.Scope, draft *core.Signal[editorAppearancePreferences]) core.Node {
	tr := locales.For(cx)
	update := func(change func(*editorAppearancePreferences)) {
		draft.Update(func(p editorAppearancePreferences) editorAppearancePreferences { change(&p); return p })
	}
	check := func(id string, label func() string, field func(*editorAppearancePreferences) *bool, inverted bool, disabled func() bool, extra ...core.Node) core.Node {
		box := settingsCheckbox(cx, "settings.editorAppearance."+id, label, func() bool {
			p := draft.Get()
			return *field(&p) != inverted
		}, func(on bool) { update(func(p *editorAppearancePreferences) { *field(p) = on != inverted }) })
		return editorSettingsRow(cx, label, append([]core.Node{settingsDependentCheckbox(cx, box, disabled)}, extra...)...)
	}
	indent := func(nodes ...core.Node) core.Node {
		return core.View{Style: core.Style{AlignSelf: core.AlignStretch, Padding: core.Edges{Left: 20}}, Children: nodes}
	}
	noBlink := func() bool { return draft.Get().NoCaretBlink }
	noNumbers := func() bool { return draft.Get().NoNumbers }
	noGuides := func() bool { return draft.Get().NoGuides }
	noRainbow := func() bool { return draft.Get().NoGuides || !draft.Get().RainbowGuides }
	noSpaces := func() bool { return !draft.Get().Whitespaces }
	noMotion := func() bool { return !draft.Get().SmoothMovement }

	return settingsPage(cx, "settings.editorAppearance", []func() string{tr.EditorSettings, tr.GeneralSettings, tr.Appearance},
		editorSettingsSection(cx, tr.SettingsEditorCaret, true,
			check("blink", tr.SettingsEditorCaretBlink, func(p *editorAppearancePreferences) *bool { return &p.NoCaretBlink }, true, nil,
				settingsInteger(cx, "settings.editorAppearance.blinkPeriod", tr.SettingsEditorCaretBlink, 100, 2000,
					func() int { return draft.Get().CaretPeriod }, func(value int) {
						update(func(p *editorAppearancePreferences) { p.CaretPeriod = value })
					}, noBlink)),
			check("smoothBlink", tr.SettingsEditorSmoothBlink, func(p *editorAppearancePreferences) *bool { return &p.SmoothBlink }, false, noBlink),
			check("blockCaret", tr.SettingsEditorBlockCaret, func(p *editorAppearancePreferences) *bool { return &p.BlockCaret }, false, nil),
			check("smoothMovement", tr.SettingsEditorSmoothMovement, func(p *editorAppearancePreferences) *bool { return &p.SmoothMovement }, false, nil,
				w.welcomeSelect(cx, welcomePicker{id: "settings.editorAppearance.motion", label: tr.SettingsEditorSmoothMovement, minWidth: 180,
					options: []func() string{tr.SettingsEditorCaretSnappy, tr.SettingsEditorCaretGliding}, disabled: noMotion,
					selected: func() int {
						if draft.Get().Gliding {
							return 1
						}
						return 0
					}, choose: func(value int) { update(func(p *editorAppearancePreferences) { p.Gliding = value == 1 }) }}))),
		editorSettingsSection(cx, tr.SettingsEditorCodeStructure, false,
			check("rulers", tr.SettingsEditorVisualGuides, func(p *editorAppearancePreferences) *bool { return &p.NoRulers }, true, nil),
			check("lineNumbers", tr.SettingsEditorLineNumbers, func(p *editorAppearancePreferences) *bool { return &p.NoNumbers }, true, nil,
				w.welcomeSelect(cx, welcomePicker{id: "settings.editorAppearance.numberMode", label: tr.SettingsEditorLineNumbers, minWidth: 89,
					options: []func() string{tr.SettingsEditorAbsoluteNumbers, tr.SettingsEditorRelativeNumbers, tr.SettingsEditorHybridNumbers}, disabled: noNumbers,
					selected: func() int { return draft.Get().NumberMode }, choose: func(value int) {
						update(func(p *editorAppearancePreferences) { p.NumberMode = value })
					}})),
			check("separators", tr.SettingsEditorMethodSeparators, func(p *editorAppearancePreferences) *bool { return &p.MethodSeparators }, false, nil),
			check("indentGuides", tr.SettingsEditorIndentGuides, func(p *editorAppearancePreferences) *bool { return &p.NoGuides }, true, nil),
			indent(check("rainbowGuides", tr.SettingsEditorRainbowGuides, func(p *editorAppearancePreferences) *bool { return &p.RainbowGuides }, false, noGuides),
				indent(check("rainbowGuidesFill", tr.SettingsEditorRainbowGuidesFill, func(p *editorAppearancePreferences) *bool { return &p.RainbowGuidesFill }, false, noRainbow)))),
		editorSettingsSection(cx, tr.SettingsEditorPresentation, false,
			check("whitespaces", tr.SettingsEditorWhitespaces, func(p *editorAppearancePreferences) *bool { return &p.Whitespaces }, false, nil),
			indent(check("leading", tr.SettingsEditorLeading, func(p *editorAppearancePreferences) *bool { return &p.NoLeading }, true, noSpaces),
				check("inner", tr.SettingsEditorInner, func(p *editorAppearancePreferences) *bool { return &p.NoInner }, true, noSpaces),
				check("trailing", tr.SettingsEditorTrailing, func(p *editorAppearancePreferences) *bool { return &p.NoTrailing }, true, noSpaces)),
			check("renderDocs", tr.SettingsEditorRenderDocs, func(p *editorAppearancePreferences) *bool { return &p.RenderDocComments }, false, nil),
			editorSettingsRow(cx, tr.SettingsEditorDistractionWidth, settingsLabel(cx, tr.SettingsEditorDistractionWidth),
				settingsInteger(cx, "settings.editorAppearance.distractionWidth", tr.SettingsEditorDistractionWidth, 20, 500,
					func() int { return draft.Get().DistractionFreeWidth }, func(value int) {
						update(func(p *editorAppearancePreferences) { p.DistractionFreeWidth = value })
					}, nil),
				core.Text{ContentFunc: tr.SettingsEditorWidthUnit, StyleFunc: func() core.Style {
					return core.Style{Color: role(cx, "textMuted")()}
				}})),
		editorSettingsSection(cx, tr.SettingsEditorCodeAssistance, false,
			check("intentionBulb", tr.SettingsEditorIntentionBulb, func(p *editorAppearancePreferences) *bool { return &p.NoIntentionBulb }, true, nil)),
	)
}
