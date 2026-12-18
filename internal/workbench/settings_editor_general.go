package workbench

import (
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/filetypes"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	editorGeneralSettingsPage      = "editor.general"
	defaultMaxCodeInsightFileSize  = 5
	maxCodeInsightFileSizeLimitMiB = 50
)

type editorGeneralPreferences struct {
	DragAndDrop                                                                           bool
	KeepTrailingOnCaretLine, TrimTrailing, TrimAllLines, TrailingBlankLines, FinalNewline bool
	SoftWrap, NoSoftWrapIndent, ScrollPastEnd, CenterCaret, WheelZoom, WheelZoomAll       bool
	NoHighlightModifiedLines, NoHighlightModifiedLinesInScrollbar                         bool
	MaxCodeInsightFileSizeMB                                                              int
	SoftWrapFiles, ImageFolder, ImageNamePattern                                          string
	ReformatOnSave                                                                        bool
}

func (p editorGeneralPreferences) maxCodeInsightFileSizeMB() int {
	if p.MaxCodeInsightFileSizeMB <= 0 {
		return defaultMaxCodeInsightFileSize
	}
	return min(maxCodeInsightFileSizeLimitMiB, max(1, p.MaxCodeInsightFileSizeMB))
}

func (p *editorGeneralPreferences) UnmarshalJSON(data []byte) error {
	type storedPreferences editorGeneralPreferences
	var stored storedPreferences
	if err := json.Unmarshal(data, &stored); err != nil {
		return err
	}
	var legacy struct {
		ReformatOnSave *bool `json:"ReformatOnSave"`
		ReformatGo     *bool `json:"ReformatGo"`
	}
	if err := json.Unmarshal(data, &legacy); err != nil {
		return err
	}
	*p = editorGeneralPreferences(stored)
	if legacy.ReformatOnSave != nil {
		p.ReformatOnSave = *legacy.ReformatOnSave
	} else if legacy.ReformatGo != nil {
		p.ReformatOnSave = *legacy.ReformatGo
	}
	return nil
}

var defaultEditorGeneralPreferences = editorGeneralPreferences{
	KeepTrailingOnCaretLine: true, TrimTrailing: true, FinalNewline: true,
	SoftWrap: true, SoftWrapFiles: "*.txt; *.rst; *.adoc",
	ImageFolder: "assets", ImageNamePattern: "image-{timestamp}", DragAndDrop: true,
}

type editorGeneralLayout struct {
	Wrap, BeyondEnd bool
}

func (p editorGeneralPreferences) layout(path string) editorGeneralLayout {
	layout := editorGeneralLayout{BeyondEnd: p.ScrollPastEnd}
	if !p.SoftWrap {
		return layout
	}
	patterns := strings.TrimSpace(p.SoftWrapFiles)
	if patterns == "" {
		patterns = "*"
	}
	name := strings.ToLower(filepath.Base(path))
	for pattern := range strings.SplitSeq(patterns, ";") {
		if filetypes.MatchName(strings.ToLower(strings.TrimSpace(pattern)), name) {
			layout.Wrap = true
			break
		}
	}
	return layout
}

func (w *workbench) editorGeneralSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	draft := d.editorGeneral
	read := core.NewMemo(cx, func() editorGeneralPreferences {
		state := draft.Get()
		prefs := state.prefs()
		prefs.ReformatOnSave = d.saveActions.Get().valuesForScope(d.projectRoot, state.projectScope).Reformat
		return prefs
	}).Get
	check := func(id, key string, label func() string, field func(*editorGeneralPreferences) *bool, disabled func() bool) base.Checkbox {
		b := settingsCheckbox(cx, "settings.editorGeneral."+id, label, func() bool {
			prefs := read()
			return *field(&prefs)
		}, func(on bool) {
			setEditorGeneralValue(draft, key, field, on)
		})
		b.Disabled = disabled
		return b
	}
	field := func(id, key string, label func() string, width core.Points, value func(*editorGeneralPreferences) *string, disabled func() bool) core.Node {
		return core.Input{TestID: "settings.editorGeneral." + id, LabelFunc: label, Disabled: disabled,
			NoAutoCorrect: true, Style: core.Style{Width: core.Pt(width), MaxWidth: core.Pct(100), Height: core.Pt(28),
				Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1},
			StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
			Value:     func() string { prefs := read(); return *value(&prefs) },
			OnChange:  func(s string) { setEditorGeneralValue(draft, key, value, s) },
		}
	}
	note := func(label func() string) core.Node {
		return core.Text{ContentFunc: label, Style: core.Style{FontSize: labelSize, MaxWidth: core.Pct(100)},
			StyleFunc: ui.Colored(role(cx, "textMuted"))}
	}
	imageField := func(id, key string, label, hint func() string, value func(*editorGeneralPreferences) *string) core.Node {
		return core.View{Style: row.Merge(core.Style{AlignItems: core.AlignStart, MaxWidth: core.Pct(100)}), Children: []core.Node{
			core.View{Style: core.Style{Width: core.Pt(135), Height: core.Pt(28), FlexShrink: core.NoShrink, JustifyContent: core.JustifyCenter},
				Children: []core.Node{core.Text{ContentFunc: settingsLabelWithColon(cx, label), MaxLines: 1}}},
			core.View{Style: core.Style{Gap: 3, MinWidth: core.Pt(0), FlexShrink: core.Shrink(1)}, Children: []core.Node{
				field(id, key, label, 240, value, nil), note(hint),
			}},
		}}
	}
	radio := func(id, key string, label func() string, value bool, prefs func(*editorGeneralPreferences) *bool, disabled func() bool) core.Node {
		return settingsRadio(cx, "settings.editorGeneral."+id, label, func() bool {
			p := read()
			return *prefs(&p) == value
		}, disabled, func() { setEditorGeneralValue(draft, key, prefs, value) })
	}
	indent := core.Style{Margin: core.Edges{Left: 20}, Gap: 4, MaxWidth: core.Pct(100)}
	wheelDisabled := func() bool { return !read().WheelZoom }
	wrapDisabled := func() bool { return !read().SoftWrap }
	modifiedGutterDisabled := func() bool { return read().NoHighlightModifiedLines }
	zoomAll := func(p *editorGeneralPreferences) *bool { return &p.WheelZoomAll }
	centerCaret := func(p *editorGeneralPreferences) *bool { return &p.CenterCaret }
	trimmingDisabled := func() bool { return !read().TrimTrailing }
	trim := core.View{Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}), Children: []core.Node{
		check("trimTrailing", "TrimTrailing", tr.SettingsEditorTrimTrailing, func(p *editorGeneralPreferences) *bool { return &p.TrimTrailing }, nil),
		w.welcomeSelect(cx, welcomePicker{
			id: "settings.editorGeneral.trimScope", label: tr.SettingsEditorTrimTrailing, minWidth: 130,
			options: []func() string{tr.SettingsModifiedLines, tr.SettingsAllLines}, disabled: trimmingDisabled,
			selected: func() int {
				if read().TrimAllLines {
					return 1
				}
				return 0
			},
			choose: func(index int) {
				setEditorGeneralValue(draft, "TrimAllLines", func(p *editorGeneralPreferences) *bool { return &p.TrimAllLines }, index == 1)
			},
		}),
	}}
	keep := check("keepTrailingOnCaret", "KeepTrailingOnCaretLine", tr.SettingsEditorKeepTrailing,
		func(p *editorGeneralPreferences) *bool { return &p.KeepTrailingOnCaretLine }, trimmingDisabled)
	reformat := settingsCheckbox(cx, "settings.editorGeneral.reformat", tr.SettingsEditorReformatOnSave,
		func() bool { return read().ReformatOnSave }, func(enabled bool) {
			d.saveActions.Update(func(p saveActionPreferences) saveActionPreferences {
				values := p.valuesForScope(d.projectRoot, draft.Get().projectScope)
				values.Reformat = enabled
				p.setValues(d.projectRoot, draft.Get().projectScope, values)
				return p
			})
			if !draft.Get().projectScope {
				draft.Update(func(p editorGeneralDraft) editorGeneralDraft { p.global.ReformatOnSave = enabled; return p })
			}
		})
	invCheck := func(id, key string, label func() string, field func(*editorGeneralPreferences) *bool, disabled func() bool) base.Checkbox {
		b := settingsCheckbox(cx, "settings.editorGeneral."+id, label, func() bool {
			prefs := read()
			return !*field(&prefs)
		}, func(on bool) {
			setEditorGeneralValue(draft, key, field, !on)
		})
		return settingsDependentCheckbox(cx, b, disabled)
	}
	heading := settingsSectionTitle(cx, tr.SettingsEditorMarkdownImages)
	heading.Style.Margin.Top = 1
	return settingsPageWithHeader("settings.editorGeneral", settingsBreadcrumbWithActions(cx, editorGeneralScope(cx, d), tr.EditorSettings, tr.GeneralSettings),
		heading,
		imageField("imageFolder", "ImageFolder", tr.SettingsEditorImageFolder, tr.SettingsEditorImageFolderHint,
			func(p *editorGeneralPreferences) *string { return &p.ImageFolder }),
		imageField("imagePattern", "ImageNamePattern", tr.SettingsEditorImagePattern,
			func() string { return tr.SettingsEditorImagePatternHint("{timestamp}") }, func(p *editorGeneralPreferences) *string { return &p.ImageNamePattern }),
		settingsSectionTitle(cx, tr.SettingsEditorMouseControl),
		check("wheelZoom", "WheelZoom", tr.SettingsEditorWheelZoom, func(p *editorGeneralPreferences) *bool { return &p.WheelZoom }, nil),
		base.RadioGroup{Label: tr.SettingsEditorWheelZoom(), Style: indent, Children: []core.Node{
			radio("zoomActive", "WheelZoomAll", tr.SettingsEditorActiveEditor, false, zoomAll, wheelDisabled),
			radio("zoomAll", "WheelZoomAll", tr.SettingsEditorAllEditors, true, zoomAll, wheelDisabled),
		}},
		check("dragAndDrop", "DragAndDrop", tr.SettingsEditorDragAndDrop, func(p *editorGeneralPreferences) *bool { return &p.DragAndDrop }, nil),
		settingsSectionTitle(cx, tr.SettingsEditorSoftWraps),
		core.View{Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap, AlignItems: core.AlignStart}), Children: []core.Node{
			check("softWrap", "SoftWrap", tr.SettingsEditorSoftWrap, func(p *editorGeneralPreferences) *bool { return &p.SoftWrap }, nil),
			core.View{Style: core.Style{Gap: 3}, Children: []core.Node{
				field("wrapFiles", "SoftWrapFiles", tr.SettingsEditorWrapFiles, 280, func(p *editorGeneralPreferences) *string { return &p.SoftWrapFiles }, wrapDisabled),
				note(tr.SettingsEditorWrapFilesHint),
			}},
		}},
		core.View{Style: indent, Children: []core.Node{
			invCheck("softWrapIndent", "NoSoftWrapIndent", tr.SettingsEditorSoftWrapIndent, func(p *editorGeneralPreferences) *bool { return &p.NoSoftWrapIndent }, wrapDisabled),
		}},
		settingsSectionTitle(cx, tr.SettingsEditorVirtualSpace),
		check("virtualSpace", "ScrollPastEnd", tr.SettingsEditorScrollPastEnd, func(p *editorGeneralPreferences) *bool { return &p.ScrollPastEnd }, nil),
		settingsSectionTitle(cx, tr.SettingsEditorScrolling),
		settingsLabel(cx, settingsLabelWithColon(cx, tr.SettingsEditorCaretScroll)),
		base.RadioGroup{Label: tr.SettingsEditorCaretScroll(), Style: indent, Children: []core.Node{
			radio("scrollCenter", "CenterCaret", tr.SettingsEditorScrollCenter, true, centerCaret, nil),
			radio("scrollMinimize", "CenterCaret", tr.SettingsEditorScrollMinimize, false, centerCaret, nil),
		}},
		settingsSectionTitle(cx, tr.SettingsEditorGutter),
		invCheck("highlightModifiedLines", "NoHighlightModifiedLines", tr.SettingsEditorHighlightModifiedLines,
			func(p *editorGeneralPreferences) *bool { return &p.NoHighlightModifiedLines }, nil),
		core.View{Style: indent, Children: []core.Node{
			invCheck("highlightModifiedLinesInScrollbar", "NoHighlightModifiedLinesInScrollbar", tr.SettingsEditorHighlightModifiedLinesScrollbar,
				func(p *editorGeneralPreferences) *bool { return &p.NoHighlightModifiedLinesInScrollbar }, modifiedGutterDisabled),
		}},
		settingsSectionTitle(cx, tr.SettingsEditorLargeFiles),
		core.View{Style: core.Style{Gap: 4, MaxWidth: core.Pct(100)}, Children: []core.Node{
			labeledField(210, settingsLabelWithColon(cx, tr.SettingsEditorMaxCodeInsightSize),
				settingsInteger(cx, "settings.editorGeneral.maxCodeInsightFileSizeMb", tr.SettingsEditorMaxCodeInsightSize, 1, maxCodeInsightFileSizeLimitMiB,
					func() int { return read().maxCodeInsightFileSizeMB() },
					func(v int) {
						setEditorGeneralValue(draft, "MaxCodeInsightFileSizeMB", func(p *editorGeneralPreferences) *int { return &p.MaxCodeInsightFileSizeMB }, v)
					}, nil),
				core.Text{Content: "MiB", StyleFunc: ui.Colored(role(cx, "textMuted"))}),
			core.Text{ContentFunc: tr.SettingsEditorMaxCodeInsightSizeHint, Style: core.Style{FontSize: labelSize, Margin: core.Edges{Left: 222}},
				StyleFunc: ui.Colored(role(cx, "textMuted"))},
		}},
		settingsSectionTitle(cx, tr.SettingsEditorSaveFiles), trim,
		core.View{Style: indent, Children: []core.Node{keep}},
		check("trailingBlankLines", "TrailingBlankLines", tr.SettingsEditorTrailingBlankLines, func(p *editorGeneralPreferences) *bool { return &p.TrailingBlankLines }, nil),
		check("finalNewline", "FinalNewline", tr.SettingsEditorFinalNewline, func(p *editorGeneralPreferences) *bool { return &p.FinalNewline }, nil),
		settingsCheckboxHint(cx, reformat, tr.SettingsEditorReformatOnSaveHint),
	)
}

func (w *workbench) editorSaveCleanup(b *buffer) workspace.SaveCleanup {
	prefs := w.currentEditorGeneral.Get()
	cleanup := workspace.SaveCleanup{TrimTrailing: prefs.TrimTrailing, AllLines: prefs.TrimAllLines,
		TrailingBlankLines: prefs.TrailingBlankLines, FinalNewline: prefs.FinalNewline}
	if !prefs.TrimTrailing || !prefs.KeepTrailingOnCaretLine {
		return cleanup
	}
	cleanup.CaretLines = make(map[int]bool)
	for _, tab := range w.allTabs() {
		if tab.document != b.document || tab.group.active.Get() != tab {
			continue
		}
		for _, sel := range tab.ref.Selections() {
			cleanup.CaretLines[sel.Head.Line] = true
		}
	}
	return cleanup
}
