package workbench

import (
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/filetypes"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	markdownAskDirectory = iota
	markdownProjectDirectory
	markdownFileDirectory
)

const (
	markdownSoftBreaksStandard = iota
	markdownSoftBreaksSingleNewline
)

const (
	markdownMDXAsk = iota
	markdownMDXTrusted
	markdownMDXDisabled
)

func (w *workbench) markdownSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	update := func(change func(*markdownPreferences)) {
		d.markdown.Update(func(next markdownPreferences) markdownPreferences {
			change(&next)
			return next
		})
	}
	preview := settingsSectionTitle(cx, tr.MarkdownSettingsPreview)
	preview.Style.Margin.Top = 1
	markdownLabel := func() string { return "Markdown" }
	detect := settingsCheckbox(cx, "settings.markdown.commands", tr.MarkdownDetectCommands,
		func() bool { return !d.markdown.Get().DisableCommands },
		func(enabled bool) { update(func(p *markdownPreferences) { p.DisableCommands = !enabled }) })
	detect.Disabled = d.busy.Get
	return settingsPage(cx, "settings.markdown", []func() string{tr.LanguagesFrameworks, markdownLabel},
		preview,
		labeledField(126, settingsLabelWithColon(cx, tr.MarkdownPreviewLayout),
			w.welcomeSelect(cx, welcomePicker{id: "settings.markdown.layout", label: tr.MarkdownPreviewLayout, minWidth: 126,
				options: []func() string{tr.MarkdownSideBySide, tr.MarkdownStacked}, disabled: d.busy.Get, selected: func() int {
					if d.markdown.Get().Axis == base.Vertical {
						return 1
					}
					return 0
				}, choose: func(index int) {
					update(func(p *markdownPreferences) { p.Axis = []base.Axis{base.Horizontal, base.Vertical}[index] })
				}})),
		labeledField(126, settingsLabelWithColon(cx, tr.MarkdownPreviewFontSize),
			settingsInteger(cx, "settings.markdown.font", tr.MarkdownPreviewFontSize, 8, 72,
				func() int { return int(d.markdown.Get().previewFontSize()) },
				func(size int) { update(func(p *markdownPreferences) { p.FontSize = size }) }, d.busy.Get),
			core.Text{Content: "px"},
			ui.Button{TestID: "settings.markdown.font.reset", Text: tr.UseEditorFontSize(), Variant: ui.ButtonOutline,
				Disabled: func() bool { return d.busy.Get() || d.markdown.Get().FontSize == 0 },
				OnPress:  func() { update(func(p *markdownPreferences) { p.FontSize = 0 }) }}),
		labeledField(126, settingsLabelWithColon(cx, tr.MarkdownSoftLineBreaks),
			w.welcomeSelect(cx, welcomePicker{id: "settings.markdown.softLineBreaks", label: tr.MarkdownSoftLineBreaks, minWidth: 192,
				options: []func() string{tr.MarkdownSoftBreaksStandard, tr.MarkdownSoftBreaksSingleNewline}, disabled: d.busy.Get,
				selected: func() int {
					if d.markdown.Get().SoftLineBreaks == markdownSoftBreaksSingleNewline {
						return 1
					}
					return 0
				}, choose: func(index int) {
					update(func(p *markdownPreferences) { p.SoftLineBreaks = index })
				}})),
		labeledField(126, settingsLabelWithColon(cx, tr.MarkdownMDXExecution),
			w.welcomeSelect(cx, welcomePicker{id: "settings.markdown.mdxExecution", label: tr.MarkdownMDXExecution, minWidth: 220,
				options: []func() string{tr.MarkdownMDXAsk, tr.MarkdownMDXTrusted, tr.SettingsDisabled}, disabled: d.busy.Get,
				selected: func() int {
					return min(markdownMDXDisabled, max(markdownMDXAsk, d.markdown.Get().MDXExecution))
				}, choose: func(index int) {
					update(func(p *markdownPreferences) { p.MDXExecution = index })
				}})),
		settingsSectionTitle(cx, tr.MarkdownSettingsCommands),
		detect,
		labeledField(126, settingsLabelWithColon(cx, tr.MarkdownCommandsDirectory),
			w.welcomeSelect(cx, welcomePicker{id: "settings.markdown.commandDirectory", label: tr.MarkdownCommandsDirectory,
				minWidth: 192, allowEmpty: true,
				options:  []func() string{tr.MarkdownProjectDirectory, tr.MarkdownParentDirectory},
				disabled: func() bool { return d.busy.Get() || d.markdown.Get().DisableCommands },
				selected: func() int { return d.markdown.Get().CommandDirectory - 1 },
				choose:   func(index int) { update(func(p *markdownPreferences) { p.CommandDirectory = index + 1 }) }})),
	)
}

func stickySettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	disabled := func() bool { return d.busy.Get() || !d.markdown.Get().Sticky }
	change := func(fn func(*markdownPreferences)) {
		d.markdown.Update(func(p markdownPreferences) markdownPreferences {
			fn(&p)
			return p
		})
	}
	enabled := settingsCheckbox(cx, "settings.sticky.enabled", tr.ShowStickyLines,
		func() bool { return d.markdown.Get().Sticky }, func(on bool) {
			change(func(p *markdownPreferences) { p.Sticky = on })
		})
	enabled.Disabled = d.busy.Get
	return settingsPage(cx, "settings.sticky", []func() string{tr.EditorSettings, tr.GeneralSettings, tr.StickyLines},
		enabled,
		core.View{Style: core.Style{Padding: core.Edges{Left: 20}, MaxWidth: core.Pct(100)}, Children: []core.Node{
			labeledField(166, settingsLabelWithColon(cx, tr.StickyLinesMax),
				settingsInteger(cx, "settings.sticky.limit", tr.StickyLinesMax, 1, 20,
					func() int { return d.markdown.Get().stickyLimit() }, func(value int) {
						change(func(p *markdownPreferences) { p.StickyLimit = value })
					}, disabled)),
		}},
		settingsLanguageChecklist(cx, "settings.sticky.", settingsLabelWithColon(cx, tr.ShowStickyLinesFor), disabled,
			func(id string) bool { return d.markdown.Get().stickyLanguageEnabled(id) },
			func(id string, on bool) { change(func(p *markdownPreferences) { p.setStickyLanguage(id, on) }) }),
	)
}

func stickyLanguage(language string) bool {
	switch language {
	case "", "plaintext", "log", "diff":
		return false
	default:
		return filetypes.ByID(language).ID != ""
	}
}

func (s markdownPreferences) stickyLines(language string) bool {
	return s.Sticky && stickyLanguage(language) && s.stickyLanguageEnabled(language)
}

func (s markdownPreferences) stickyLanguageEnabled(language string) bool {
	switch language {
	case "go":
		return !s.DisableStickyGo
	case filetypes.Markdown:
		return s.StickyMarkdown
	default:
		return !slices.Contains(strings.Fields(s.DisabledStickyLanguages), language)
	}
}

func (s *markdownPreferences) setStickyLanguage(language string, on bool) {
	switch language {
	case "go":
		s.DisableStickyGo = !on
	case filetypes.Markdown:
		s.StickyMarkdown = on
	default:
		ids := strings.Fields(s.DisabledStickyLanguages)
		if on {
			ids = slices.DeleteFunc(ids, func(id string) bool { return id == language })
		} else if !slices.Contains(ids, language) {
			ids = append(ids, language)
			slices.Sort(ids)
		}
		s.DisabledStickyLanguages = strings.Join(ids, " ")
	}
}

func (s markdownPreferences) stickyLimit() int {
	if s.StickyLimit == 0 {
		return 5
	}
	return min(20, max(1, s.StickyLimit))
}
