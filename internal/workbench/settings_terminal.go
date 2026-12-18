package workbench

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base/terminal"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/locales"
)

const terminalSettingsPage = "tools.terminal"

type terminalPreferences struct {
	ShellPath, TabName, FontFamily, FontFallback   string
	FontSize                                       int
	LineHeight, ColumnWidth                        float64
	Columns, Rows                                  int
	UseEditorFont, FontProportional                bool
	CloseOnExit, MouseReporting                    bool
	AudibleBell, OverrideIDEShortcuts              bool
	DisableIntegration                             bool
	CopyOnSelection, PasteOnMiddle, EscapeToEditor bool
	OSC52Clipboard, RightClickPaste                bool
	DisableRunCommandsUsingIDE                     bool
	AppTitleAsTabName                              string // "", "running", "always", "off"
	MaxFPS                                         int    // 0 (auto/60), 30, 60, 120, -1 (unlimited)
	CursorBlink                                    bool
	NoLinkHighlight, OptionAsMeta                  bool
	Cursor                                         terminal.CursorStyle
}

func (p terminalPreferences) lineHeight() float64 {
	if p.LineHeight <= 0 {
		return 1.2
	}
	return min(3.0, max(0.8, p.LineHeight))
}

func (p terminalPreferences) columnWidth() float64 {
	if p.ColumnWidth <= 0 {
		return 1.0
	}
	return min(2.0, max(0.5, p.ColumnWidth))
}

func (p terminalPreferences) appTitleAsTabName() string {
	switch p.AppTitleAsTabName {
	case "running", "always", "off":
		return p.AppTitleAsTabName
	default:
		return "running"
	}
}

type terminalProjectPreferences struct {
	Directory   string
	Environment string
}

type terminalSettings struct {
	application terminalPreferences
	project     terminalProjectPreferences
}

var defaultTerminalPreferences = terminalPreferences{
	UseEditorFont: true, FontSize: bodySize, CloseOnExit: true, MouseReporting: true,
	AudibleBell: true, OverrideIDEShortcuts: true, PasteOnMiddle: true, CursorBlink: true,
}

// UnmarshalJSON keeps preferences written before a setting was introduced
// compatible with the current defaults. The persisted form is intentionally
// still the plain struct used by the rest of the workbench.
func (p *terminalPreferences) UnmarshalJSON(data []byte) error {
	type plain terminalPreferences
	value := plain(defaultTerminalPreferences)
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	value.Columns = min(65_535, max(0, value.Columns))
	value.Rows = min(65_535, max(0, value.Rows))
	*p = terminalPreferences(value)
	return nil
}

func (p terminalPreferences) font(editor editorFontPreferences) core.Font {
	size, family := bodySize, codeFont
	if p.UseEditorFont {
		if fallback := strings.TrimSpace(p.FontFallback); fallback != "" {
			editor.Fallback = fallback
		}
		return core.Font{Family: editor.fontFamily(), Size: core.Points(editor.Size), Weight: core.FontWeight(editor.MainWeight)}
	}
	size = min(72, max(8, p.FontSize))
	if strings.TrimSpace(p.FontFamily) != "" {
		family = strings.TrimSpace(p.FontFamily)
	}
	if fallback := strings.TrimSpace(p.FontFallback); fallback != "" {
		family += ", " + fallback
	}
	return core.Font{Family: family, Size: core.Points(size)}
}

func (p terminalProjectPreferences) environment() []string {
	var pairs []string
	for line := range strings.SplitSeq(p.Environment, "\n") {
		name, value, ok := strings.Cut(strings.TrimSuffix(line, "\r"), "=")
		if ok && name != "" && strings.TrimSpace(name) == name && !strings.ContainsAny(name+value, "\x00") {
			pairs = append(pairs, name+"="+value)
		}
	}
	return pairs
}

func (w *workbench) applyTerminalSettings(d *settingsDialog) error {
	p := d.terminal.Get()
	if shell := strings.TrimSpace(p.application.ShellPath); shell != "" {
		args, err := parseRunArguments(shell)
		if err != nil || len(args) == 0 {
			return errors.New("invalid shell command")
		}
	}
	if p.application != d.savedTerminal.application {
		blinkChanged := p.application.CursorBlink != d.savedTerminal.application.CursorBlink
		if err := w.terminalPreferences.Set(p.application); err != nil {
			return err
		}
		d.savedTerminal.application = p.application
		if blinkChanged {
			w.syncTerminalCursorBlink(p.application.CursorBlink)
		}
	}
	if p.project != d.savedTerminal.project {
		if err := w.terminalProjects.Update(func(old map[string]terminalProjectPreferences) map[string]terminalProjectPreferences {
			next := make(map[string]terminalProjectPreferences, len(old)+1)
			maps.Copy(next, old)
			next[d.projectRoot] = p.project
			return next
		}); err != nil {
			return err
		}
		d.savedTerminal.project = p.project
	}
	return nil
}

func (w *workbench) terminalSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	edit := func(fn func(*terminalPreferences)) {
		d.terminal.Update(func(p terminalSettings) terminalSettings { fn(&p.application); return p })
	}
	checkbox := func(id string, label func() string, flag func(*terminalPreferences) *bool) core.Node {
		return welcomeCheckbox(cx, "settings.terminal."+id, label, func() bool {
			p := d.terminal.Get().application
			return *flag(&p)
		}, func(value bool) { edit(func(p *terminalPreferences) { *flag(p) = value }) })
	}
	text := func(id string, label, placeholder func() string, value func() string, set func(string), off func() bool) core.Node {
		return labeledField(150, label, core.Input{TestID: "settings.terminal." + id, LabelFunc: label, PlaceholderFunc: placeholder,
			Value: value, OnChange: set, Disabled: off, NoAutoCorrect: true,
			Style: core.Style{Width: core.Pt(320), MaxWidth: core.Pct(100), Height: core.Pt(28), FlexShrink: core.Shrink(1), MinWidth: core.Pt(0),
				Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1},
			StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
		})
	}
	appText := func(id string, label, placeholder func() string, field func(*terminalPreferences) *string, off func() bool) core.Node {
		return text(id, label, placeholder, func() string {
			p := d.terminal.Get().application
			return *field(&p)
		}, func(value string) { edit(func(p *terminalPreferences) { *field(p) = value }) }, off)
	}
	editorFont := func() bool { return d.terminal.Get().application.UseEditorFont }
	readProject := func() terminalProjectPreferences { return d.terminal.Get().project }
	editProject := func(fn func(*terminalProjectPreferences)) {
		d.terminal.Update(func(p terminalSettings) terminalSettings { fn(&p.project); return p })
	}
	var fields []core.Node
	if d.projectRoot != "" {
		fields = append(fields, settingsSectionTitle(cx, tr.SettingsProject),
			text("directory", tr.SettingsTerminalDirectory, tr.SettingsTerminalProjectRoot,
				func() string { return readProject().Directory },
				func(value string) { editProject(func(p *terminalProjectPreferences) { p.Directory = value }) }, nil),
			labeledField(150, tr.SettingsTerminalEnvironment, core.Input{
				TestID: "settings.terminal.environment", LabelFunc: tr.SettingsTerminalEnvironment,
				Placeholder: "NAME=value", Multiline: true, NoAutoCorrect: true,
				Value: func() string { return readProject().Environment }, OnChange: func(value string) {
					editProject(func(p *terminalProjectPreferences) { p.Environment = value })
				},
				Style: core.Style{Width: core.Pt(320), MaxWidth: core.Pct(100), MinHeight: core.Pt(76), FlexShrink: core.Shrink(1),
					Padding: core.All(8), CornerRadius: 4, BorderWidth: 1, FontFamily: codeFont},
				StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
			}))
	}
	shapes := []terminal.CursorStyle{terminal.CursorBlock, terminal.CursorUnderline, terminal.CursorBar}
	cursor := w.welcomeSelect(cx, welcomePicker{
		id: "settings.terminal.cursor", label: tr.SettingsTerminalCursor, minWidth: 180,
		options: []func() string{tr.SettingsTerminalBlock, tr.SettingsTerminalUnderline, tr.SettingsTerminalVertical},
		selected: func() int {
			for index, shape := range shapes {
				if d.terminal.Get().application.Cursor == shape {
					return index
				}
			}
			return 0
		},
		choose: func(index int) { edit(func(p *terminalPreferences) { p.Cursor = shapes[index] }) },
	})
	families, loading, refresh := newSettingsFontCatalog(cx)
	fontPicker := settingsFontFamilyControlWithPlaceholder(cx, "settings.terminal.font", tr.SettingsTerminalFont, func() string { return codeFont },
		func() string { return d.terminal.Get().application.FontFamily },
		func(text string) { edit(func(p *terminalPreferences) { p.FontFamily = text }) },
		func() []editorFontFamily {
			available := families.Get()
			if !d.terminal.Get().application.FontProportional {
				return slices.DeleteFunc(slices.Clone(available), func(f editorFontFamily) bool { return !f.fixed })
			}
			return available
		}, editorFont, loading.Get, refresh)
	onlyMono := settingsDependentCheckbox(cx, settingsCheckbox(cx, "settings.terminal.mono", tr.SettingsEditorOnlyMonospaced,
		func() bool { return !d.terminal.Get().application.FontProportional },
		func(on bool) { edit(func(p *terminalPreferences) { p.FontProportional = !on }) }), editorFont)
	fallbackPicker := settingsFontFamilyControl(cx, "settings.terminal.fallback", tr.SettingsFallbackFont,
		func() string { return d.terminal.Get().application.FontFallback },
		func(text string) { edit(func(p *terminalPreferences) { p.FontFallback = text }) },
		families.Get, true, func() bool { return false }, loading.Get, refresh)
	fontSizeControl := core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
		settingsInteger(cx, "settings.terminal.fontSize", tr.SettingsEditorFontSize, 8, 72,
			func() int { return d.terminal.Get().application.FontSize }, func(value int) { edit(func(p *terminalPreferences) { p.FontSize = value }) }, editorFont),
		core.Text{Content: "px", StyleFunc: ui.Colored(role(cx, "textMuted"))},
	}}
	lineHeightControl := ui.NumberInput{
		TestID: "settings.terminal.lineHeight", LabelFunc: tr.SettingsEditorLineHeight,
		Min: 0.8, Max: 3.0, Step: 0.1, HideSteppers: true,
		Style: core.Style{Width: core.Pt(72), Height: core.Pt(28)},
		Value: func() float64 { return d.terminal.Get().application.lineHeight() },
		OnChange: func(v float64) { edit(func(p *terminalPreferences) { p.LineHeight = v }) },
	}
	columnWidthControl := ui.NumberInput{
		TestID: "settings.terminal.columnWidth", LabelFunc: tr.SettingsTerminalColumnWidth,
		Min: 0.5, Max: 2.0, Step: 0.1, HideSteppers: true,
		Style: core.Style{Width: core.Pt(72), Height: core.Pt(28)},
		Value: func() float64 { return d.terminal.Get().application.columnWidth() },
		OnChange: func(v float64) { edit(func(p *terminalPreferences) { p.ColumnWidth = v }) },
	}
	appTitleValues := []string{"running", "always", "off"}
	appTitlePicker := w.welcomeSelect(cx, welcomePicker{
		id: "settings.terminal.appTitleAsTabName", label: tr.SettingsTerminalAppTitleAsTabName, minWidth: 200,
		options: []func() string{
			tr.SettingsTerminalAppTitleRunning,
			tr.SettingsFoldingAlways,
			tr.SettingsGitFetchTagsNever,
		},
		selected: func() int {
			if idx := slices.Index(appTitleValues, d.terminal.Get().application.appTitleAsTabName()); idx >= 0 {
				return idx
			}
			return 0
		},
		choose: func(idx int) { edit(func(p *terminalPreferences) { p.AppTitleAsTabName = appTitleValues[idx] }) },
	})
	fpsValues := []int{0, 30, 60, 120, -1}
	maxFPSPicker := w.welcomeSelect(cx, welcomePicker{
		id: "settings.terminal.maxFps", label: tr.SettingsTerminalMaxFPS, minWidth: 180,
		options: []func() string{
			tr.SettingsAutomatic,
			func() string { return "30 fps" },
			func() string { return "60 fps" },
			func() string { return "120 fps" },
			tr.SettingsTerminalMaxFPSUnlimited,
		},
		selected: func() int {
			if idx := slices.Index(fpsValues, d.terminal.Get().application.MaxFPS); idx >= 0 {
				return idx
			}
			return 0
		},
		choose: func(idx int) { edit(func(p *terminalPreferences) { p.MaxFPS = fpsValues[idx] }) },
	})
	keybindingsLink := ui.Button{
		TestID:   "settings.terminal.keybindingsLink",
		TextFunc: tr.SettingsTerminalConfigureKeybindings,
		Variant:  ui.ButtonGhost,
		Style:    core.Style{Height: core.Pt(22), Padding: core.Symmetric(0, 4), Margin: core.Edges{Left: 20}},
		OnPress:  func() { d.navigation.selectPage(keymapSettingsPage) },
	}
	fontPreview := core.View{
		TestID: "settings.terminal.fontPreview",
		Style:  core.Style{Width: core.Pt(460), MaxWidth: core.Pct(100), CornerRadius: 4, BorderWidth: 1, Overflow: core.Hidden},
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")(), Background: role(cx, "dialog")()}
		},
		Children: []core.Node{
			core.View{
				Style:     core.Style{Height: core.Pt(24), Padding: core.Symmetric(3, 10), Borders: core.Edges{Bottom: 1}, JustifyContent: core.JustifyCenter},
				StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
				Children:  []core.Node{core.Text{ContentFunc: tr.SettingsDatePreview, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}},
			},
			core.Text{
				TestID:  "settings.terminal.fontPreview.sample",
				Content: terminalFontSample,
				Style:   core.Style{Padding: core.Symmetric(8, 10)},
				StyleFunc: func() core.Style {
					f := d.terminal.Get().application.font(d.editorFont.Get().value())
					return core.Style{FontFamily: f.Family, FontSize: f.Size, FontWeight: f.Weight, LineHeight: f.Size * 1.45, Color: role(cx, "text")()}
				},
			},
		},
	}
	fields = append(fields,
		settingsSectionTitle(cx, tr.SettingsTerminalFont),
		checkbox("editorFont", tr.SettingsTerminalUseEditorFont, func(p *terminalPreferences) *bool { return &p.UseEditorFont }),
		labeledField(150, tr.SettingsTerminalFont, core.View{Style: core.Style{Gap: 4}, Children: []core.Node{fontPicker, onlyMono}}),
		labeledField(150, tr.SettingsEditorFontSize, fontSizeControl),
		labeledField(150, tr.SettingsEditorLineHeight, lineHeightControl),
		labeledField(150, tr.SettingsTerminalColumnWidth, columnWidthControl),
		labeledField(150, tr.SettingsFallbackFont, fallbackPicker),
		labeledField(150, tr.SettingsEditorFontPreview, fontPreview),
		settingsSectionTitle(cx, tr.SettingsTerminalSize),
		labeledField(150, tr.SettingsTerminalColumns, settingsInteger(cx, "settings.terminal.columns", tr.SettingsTerminalColumns, 0, 65_535,
			func() int { return d.terminal.Get().application.Columns }, func(value int) { edit(func(p *terminalPreferences) { p.Columns = value }) }, nil)),
		labeledField(150, tr.SettingsTerminalRows, settingsInteger(cx, "settings.terminal.rows", tr.SettingsTerminalRows, 0, 65_535,
			func() int { return d.terminal.Get().application.Rows }, func(value int) { edit(func(p *terminalPreferences) { p.Rows = value }) }, nil)),
		core.Text{ContentFunc: tr.SettingsTerminalSizeHint, Style: core.Style{Margin: core.Edges{Left: 162}, FontSize: labelSize, MaxWidth: core.Pt(420)}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		settingsSectionTitle(cx, tr.SettingsTerminalApplication),
		appText("shell", tr.SettingsTerminalShell, tr.SettingsSystemDefault, func(p *terminalPreferences) *string { return &p.ShellPath }, nil),
		appText("tabName", tr.SettingsTerminalDefaultTabName, tr.SettingsTerminalLocal, func(p *terminalPreferences) *string { return &p.TabName }, nil),
		labeledField(150, tr.SettingsTerminalAppTitleAsTabName, appTitlePicker),
		checkbox("audibleBell", tr.SettingsTerminalAudibleBell, func(p *terminalPreferences) *bool { return &p.AudibleBell }),
		checkbox("closeOnExit", tr.SettingsTerminalCloseOnExit, func(p *terminalPreferences) *bool { return &p.CloseOnExit }),
		checkbox("mouseReporting", tr.SettingsTerminalMouseReporting, func(p *terminalPreferences) *bool { return &p.MouseReporting }),
		checkbox("copyOnSelection", tr.SettingsTerminalCopyOnSelection, func(p *terminalPreferences) *bool { return &p.CopyOnSelection }),
		settingsCheckboxHint(cx, checkbox("osc52Clipboard", tr.SettingsTerminalOSC52, func(p *terminalPreferences) *bool { return &p.OSC52Clipboard }), tr.SettingsTerminalOSC52Hint),
		checkbox("pasteOnMiddle", tr.SettingsTerminalPasteOnMiddle, func(p *terminalPreferences) *bool { return &p.PasteOnMiddle }),
		checkbox("rightClickPaste", tr.SettingsTerminalRightClickPaste, func(p *terminalPreferences) *bool { return &p.RightClickPaste }),
		checkbox("escapeToEditor", tr.SettingsTerminalEscape, func(p *terminalPreferences) *bool { return &p.EscapeToEditor }),
		checkbox("overrideIDEShortcuts", tr.SettingsTerminalOverrideIDEShortcuts, func(p *terminalPreferences) *bool { return &p.OverrideIDEShortcuts }),
		keybindingsLink,
		settingsCheckbox(cx, "settings.terminal.shellIntegration", tr.SettingsTerminalShellIntegration,
			func() bool { return !d.terminal.Get().application.DisableIntegration },
			func(on bool) { edit(func(p *terminalPreferences) { p.DisableIntegration = !on }) }),
		settingsCheckbox(cx, "settings.terminal.linkHighlight", tr.SettingsTerminalLinkHighlight,
			func() bool { return !d.terminal.Get().application.NoLinkHighlight },
			func(on bool) { edit(func(p *terminalPreferences) { p.NoLinkHighlight = !on }) }),
		settingsCheckboxHint(cx,
			settingsCheckbox(cx, "settings.terminal.runCommandsUsingIde", tr.SettingsTerminalRunCommandsUsingIDE,
				func() bool { return !d.terminal.Get().application.DisableRunCommandsUsingIDE },
				func(on bool) { edit(func(p *terminalPreferences) { p.DisableRunCommandsUsingIDE = !on }) }),
			tr.SettingsTerminalRunCommandsUsingIDEHint),
		checkbox("optionAsMeta", tr.SettingsTerminalOptionAsMeta, func(p *terminalPreferences) *bool { return &p.OptionAsMeta }),
		labeledField(150, tr.SettingsTerminalMaxFPS, maxFPSPicker),
		core.Text{ContentFunc: tr.SettingsTerminalMaxFPSHint, Style: core.Style{Margin: core.Edges{Left: 162}, FontSize: labelSize, MaxWidth: core.Pt(420)}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		labeledField(150, tr.SettingsTerminalCursor, cursor),
		checkbox("cursorBlink", tr.SettingsTerminalCursorBlink, func(p *terminalPreferences) *bool { return &p.CursorBlink }),
	)
	return settingsPage(cx, "settings.terminal", []func() string{tr.ToolsMenu, tr.Terminal}, fields...)
}

const terminalFontSample = "$ ls -la\ndrwxr-xr-x  12 dev  staff  384 main.go\n$ go test ./...  # PASS 0.42s · 中文字体回退示例"
