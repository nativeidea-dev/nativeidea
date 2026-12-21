package workbench

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/terminal"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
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
	MaxFPS                                         int    // 0 (unlimited), 60, 30, 15, 10, 5
	CursorBlink                                    bool
	NoLinkHighlight, OptionAsMeta                  bool
	Cursor                                         terminal.CursorStyle
}

func (p terminalPreferences) lineHeight() float64 {
	if p.LineHeight <= 0 {
		return 1.0
	}
	return min(3.0, max(0.5, p.LineHeight))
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

func (p terminalPreferences) maxFPSOptionIndex() int {
	switch p.MaxFPS {
	case 60:
		return 1
	case 30:
		return 2
	case 15:
		return 3
	case 10:
		return 4
	case 5:
		return 5
	default:
		// 0 (default) and legacy -1 both represent Unlimited.
		return 0
	}
}

type terminalProjectPreferences struct {
	Directory   string
	Environment string
}

type terminalSettings struct {
	application     terminalPreferences
	projectApp      terminalPreferences
	projectOverride bool
	project         terminalProjectPreferences
	envRows         []terminalEnvRow
	projectScope    bool
}

func cloneTerminalSettings(s terminalSettings) terminalSettings {
	s.envRows = slices.Clone(s.envRows)
	return s
}

func terminalSettingsEqual(a, b terminalSettings) bool {
	return a.application == b.application &&
		a.projectApp == b.projectApp &&
		a.projectOverride == b.projectOverride &&
		a.project == b.project &&
		a.projectScope == b.projectScope &&
		slices.Equal(a.envRows, b.envRows)
}

func (s terminalSettings) activeApplication() terminalPreferences {
	if s.projectScope {
		return s.projectApp
	}
	return s.application
}

func (s terminalSettings) dirty(saved terminalSettings) bool {
	return s.application != saved.application ||
		s.projectOverride != saved.projectOverride ||
		(s.projectOverride && s.projectApp != saved.projectApp) ||
		s.project != saved.project
}

func (w *workbench) effectiveTerminalPreferences(root string) terminalPreferences {
	if root != "" && w.terminalProjectApps != nil {
		if override, ok := w.terminalProjectApps.Get()[root]; ok {
			return override
		}
	}
	return w.terminalPreferences.Get()
}

func (w *workbench) terminalSettingsDraft(root string) terminalSettings {
	global := w.terminalPreferences.Get()
	projectApp := global
	overridden := false
	if root != "" && w.terminalProjectApps != nil {
		if override, ok := w.terminalProjectApps.Get()[root]; ok {
			projectApp = override
			overridden = true
		}
	}
	proj := w.terminalProjects.Get()[root]
	return terminalSettings{
		application:     global,
		projectApp:      projectApp,
		projectOverride: overridden,
		project:         proj,
		envRows:         parseTerminalEnvRows(proj.Environment),
	}
}

var defaultTerminalPreferences = terminalPreferences{
	UseEditorFont: true, FontSize: bodySize, CloseOnExit: true, MouseReporting: true,
	AudibleBell: true, OverrideIDEShortcuts: true, OSC52Clipboard: true, PasteOnMiddle: true, CursorBlink: true,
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
	size = min(72, max(6, p.FontSize))
	if strings.TrimSpace(p.FontFamily) != "" {
		family = strings.TrimSpace(p.FontFamily)
	}
	if fallback := strings.TrimSpace(p.FontFallback); fallback != "" {
		family += ", " + fallback
	}
	return core.Font{Family: family, Size: core.Points(size)}
}

type terminalEnvRow struct {
	Name  string
	Value string
}

func sanitizeTerminalEnvName(name string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '=', '\r', '\n', '\x00':
			return -1
		default:
			return r
		}
	}, name)
}

func sanitizeTerminalEnvValue(value string) string {
	value = strings.ReplaceAll(value, "\r\n", " ")
	value = strings.ReplaceAll(value, "\r", " ")
	value = strings.ReplaceAll(value, "\n", " ")
	return strings.ReplaceAll(value, "\x00", "")
}

func parseTerminalEnvRows(raw string) []terminalEnvRow {
	if raw == "" {
		return nil
	}
	var rows []terminalEnvRow
	for line := range strings.SplitSeq(raw, "\n") {
		trimmed := strings.TrimSuffix(line, "\r")
		if trimmed == "" {
			continue
		}
		name, value, ok := strings.Cut(trimmed, "=")
		name = sanitizeTerminalEnvName(name)
		value = sanitizeTerminalEnvValue(value)
		if !ok {
			if strings.TrimSpace(name) != "" {
				rows = append(rows, terminalEnvRow{Name: name})
			}
			continue
		}
		if strings.TrimSpace(name) == "" {
			continue
		}
		rows = append(rows, terminalEnvRow{Name: name, Value: value})
	}
	return rows
}

func compactTerminalEnvRows(rows []terminalEnvRow) []terminalEnvRow {
	out := make([]terminalEnvRow, 0, len(rows))
	for _, row := range rows {
		name := strings.TrimSpace(sanitizeTerminalEnvName(row.Name))
		if name == "" {
			continue
		}
		out = append(out, terminalEnvRow{Name: name, Value: sanitizeTerminalEnvValue(row.Value)})
	}
	return out
}

func formatTerminalEnvRows(rows []terminalEnvRow) string {
	clean := compactTerminalEnvRows(rows)
	if len(clean) == 0 {
		return ""
	}
	lines := make([]string, 0, len(clean))
	for _, row := range clean {
		lines = append(lines, row.Name+"="+row.Value)
	}
	return strings.Join(lines, "\n")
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

func quoteShellPath(path string) string {
	return quoteShellPathForOS(path, runtime.GOOS)
}

func quoteShellPathForOS(path, goos string) string {
	if goos == "windows" {
		if !strings.ContainsAny(path, " \t\"") {
			return path
		}
		return `"` + strings.ReplaceAll(path, `"`, `\"`) + `"`
	}
	if strings.ContainsAny(path, " \t\"'") {
		return strconv.Quote(path)
	}
	return path
}

func writeTerminalProjectSettingsTOML(projectRoot string, proj terminalProjectPreferences, app *terminalPreferences) {
	if projectRoot == "" {
		return
	}
	if info, err := os.Stat(projectRoot); err != nil || !info.IsDir() {
		return
	}
	dir := filepath.Join(projectRoot, ".nativeidea")
	target := filepath.Join(dir, "settings.toml")
	var existing []string
	if raw, err := os.ReadFile(target); err == nil {
		inTerminal := false
		for line := range strings.SplitSeq(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
				inTerminal = trimmed == "[terminal]"
			}
			if !inTerminal {
				existing = append(existing, line)
			}
		}
		for len(existing) > 0 && strings.TrimSpace(existing[len(existing)-1]) == "" {
			existing = existing[:len(existing)-1]
		}
	}
	var section []string
	section = append(section, "[terminal]")
	if dirVal := strings.TrimSpace(proj.Directory); dirVal != "" {
		section = append(section, "start_directory = "+strconv.Quote(dirVal))
	}
	if env := formatTerminalEnvRows(parseTerminalEnvRows(proj.Environment)); env != "" {
		section = append(section, "environment = "+strconv.Quote(env))
	}
	if app != nil {
		if app.ShellPath != "" {
			section = append(section, "shell_path = "+strconv.Quote(app.ShellPath))
		}
		if app.TabName != "" {
			section = append(section, "tab_name = "+strconv.Quote(app.TabName))
		}
		section = append(section, fmt.Sprintf("use_editor_font = %t", app.UseEditorFont))
		if app.FontFamily != "" {
			section = append(section, "font_family = "+strconv.Quote(app.FontFamily))
		}
		if app.FontFallback != "" {
			section = append(section, "font_fallback = "+strconv.Quote(app.FontFallback))
		}
		section = append(section, fmt.Sprintf("font_size = %d", app.FontSize))
		section = append(section, fmt.Sprintf("max_fps = %d", app.MaxFPS))
		section = append(section, fmt.Sprintf("cursor_blink = %t", app.CursorBlink))
	}
	if len(section) == 1 && len(existing) == 0 {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	var out strings.Builder
	if len(existing) > 0 {
		out.WriteString(strings.Join(existing, "\n"))
		out.WriteString("\n\n")
	}
	if len(section) > 1 {
		out.WriteString(strings.Join(section, "\n"))
		out.WriteString("\n")
	}
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, []byte(out.String()), 0o600); err == nil {
		_ = os.Rename(tmp, target)
	}
}

func (w *workbench) applyTerminalSettings(d *settingsDialog) error {
	p := cloneTerminalSettings(d.terminal.Get())
	for _, shell := range []string{strings.TrimSpace(p.application.ShellPath), strings.TrimSpace(p.projectApp.ShellPath)} {
		if shell != "" {
			args, err := parseRunArguments(shell)
			if err != nil || len(args) == 0 {
				return errors.New("invalid shell command")
			}
		}
	}
	p.envRows = compactTerminalEnvRows(p.envRows)
	p.project.Environment = formatTerminalEnvRows(p.envRows)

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
	projectAppChanged := d.projectRoot != "" && (p.projectOverride != d.savedTerminal.projectOverride ||
		(p.projectOverride && p.projectApp != d.savedTerminal.projectApp))
	if projectAppChanged {
		blinkChanged := p.projectApp.CursorBlink != d.savedTerminal.projectApp.CursorBlink
		if err := w.terminalProjectApps.Update(func(old map[string]terminalPreferences) map[string]terminalPreferences {
			next := make(map[string]terminalPreferences, len(old)+1)
			maps.Copy(next, old)
			if !p.projectOverride || p.projectApp == p.application {
				delete(next, d.projectRoot)
			} else {
				next[d.projectRoot] = p.projectApp
			}
			return next
		}); err != nil {
			return err
		}
		d.savedTerminal.projectOverride = p.projectOverride && p.projectApp != p.application
		d.savedTerminal.projectApp = p.projectApp
		if blinkChanged {
			w.syncTerminalCursorBlink(w.effectiveTerminalPreferences(d.projectRoot).CursorBlink)
		}
	}
	projectChanged := p.project != d.savedTerminal.project
	if projectChanged {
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
	if (projectChanged || projectAppChanged) && d.projectRoot != "" {
		var appOverride *terminalPreferences
		if p.projectOverride && p.projectApp != p.application {
			copyApp := p.projectApp
			appOverride = &copyApp
		}
		writeTerminalProjectSettingsTOML(d.projectRoot, p.project, appOverride)
	}
	d.savedTerminal.envRows = slices.Clone(p.envRows)
	d.terminal.Set(p)
	return nil
}

func (w *workbench) terminalSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	readApp := func() terminalPreferences { return d.terminal.Get().activeApplication() }
	edit := func(fn func(*terminalPreferences)) {
		d.terminal.Update(func(p terminalSettings) terminalSettings {
			p = cloneTerminalSettings(p)
			if p.projectScope && d.projectRoot != "" {
				if !p.projectOverride {
					p.projectApp = p.application
					p.projectOverride = true
				}
				fn(&p.projectApp)
				p.projectOverride = p.projectApp != p.application
			} else {
				fn(&p.application)
				if !p.projectOverride {
					p.projectApp = p.application
				}
			}
			return p
		})
	}
	checkbox := func(id string, label func() string, flag func(*terminalPreferences) *bool) base.Checkbox {
		return settingsCheckbox(cx, "settings.terminal."+id, label, func() bool {
			p := readApp()
			return *flag(&p)
		}, func(value bool) { edit(func(p *terminalPreferences) { *flag(p) = value }) })
	}
	hintText := func(label func() string) core.Node {
		return core.Text{
			ContentFunc: label,
			Style:       core.Style{FontSize: labelSize, MaxWidth: core.Pt(460), LineHeight: 16},
			StyleFunc:   ui.Colored(role(cx, "textMuted")),
		}
	}
	editorFont := func() bool { return readApp().UseEditorFont }
	readProject := func() terminalProjectPreferences { return d.terminal.Get().project }
	editProject := func(fn func(*terminalProjectPreferences)) {
		d.terminal.Update(func(p terminalSettings) terminalSettings {
			p = cloneTerminalSettings(p)
			fn(&p.project)
			return p
		})
	}

	// Load installed shells off the UI goroutine.
	shells := core.NewSignalFunc(cx, []string(nil), slices.Equal)
	go func() {
		detected := workspace.TerminalShells()
		cx.Post(func() {
			if w.settings == d {
				shells.Set(detected)
			}
		})
	}()

	// Project Settings: Start directory + 2-column Environment variables table.
	startDirInput := core.Input{
		TestID:          "settings.terminal.directory",
		LabelFunc:       tr.SettingsTerminalDirectory,
		PlaceholderFunc: tr.SettingsTerminalProjectRoot,
		NoAutoCorrect:   true,
		Value:           func() string { return readProject().Directory },
		OnChange:        func(value string) { editProject(func(p *terminalProjectPreferences) { p.Directory = value }) },
		Style: core.Style{
			Width: core.Pt(340), MaxWidth: core.Pct(100), Height: core.Pt(28),
			FlexShrink: core.Shrink(1), MinWidth: core.Pt(0),
			Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1, FontFamily: codeFont,
		},
		StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
	}
	startDirField := labeledField(150, settingsLabelWithColon(cx, tr.SettingsTerminalDirectory),
		core.View{Style: core.Style{Gap: 4, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: []core.Node{
			startDirInput,
			hintText(tr.SettingsTerminalDirectoryHint),
		}})

	envSelected := core.NewSignal(cx, -1)
	envRows := func() []terminalEnvRow { return d.terminal.Get().envRows }
	envRowCount := core.NewSignal(cx, len(d.terminal.GetUntracked().envRows))
	cx.Effect(func() {
		n := len(envRows())
		if envRowCount.Get() != n {
			envRowCount.Set(n)
		}
		if idx := envSelected.Get(); idx >= n {
			envSelected.Set(n - 1)
		}
	})
	setEnvRows := func(rows []terminalEnvRow) {
		d.terminal.Update(func(p terminalSettings) terminalSettings {
			p = cloneTerminalSettings(p)
			p.envRows = slices.Clone(rows)
			p.project.Environment = formatTerminalEnvRows(p.envRows)
			return p
		})
	}
	addEnvRow := func() {
		rows := append(slices.Clone(envRows()), terminalEnvRow{})
		setEnvRows(rows)
		envRowCount.Set(len(rows))
		envSelected.Set(len(rows) - 1)
	}
	removeEnvRow := func() {
		rows := slices.Clone(envRows())
		idx := envSelected.Get()
		if idx < 0 || idx >= len(rows) {
			return
		}
		rows = slices.Delete(rows, idx, idx+1)
		setEnvRows(rows)
		envRowCount.Set(len(rows))
		if len(rows) == 0 {
			envSelected.Set(-1)
		} else {
			envSelected.Set(min(idx, len(rows)-1))
		}
	}
	envRemoveBtn := iconButton(cx, "settings.terminal.environment.remove", tr.RemoveConfiguration, icons.Minus, 22, removeEnvRow)
	envRemoveBtn.Disabled = func() bool {
		idx := envSelected.Get()
		return idx < 0 || idx >= envRowCount.Get()
	}
	envBorder := func() core.Style { return core.Style{BorderColor: role(cx, "line")()} }
	envTable := core.View{
		TestID: "settings.terminal.environment",
		Style: core.Style{
			Width: core.Pt(520), MaxWidth: core.Pct(100), AlignSelf: core.AlignStretch,
			BorderWidth: 1, CornerRadius: 4, Overflow: core.Hidden,
		},
		StyleFunc: envBorder,
		Children: []core.Node{
			core.View{
				Role:      core.RoleToolbar,
				LabelFunc: tr.SettingsTerminalEnvironment,
				Style:     row.Merge(core.Style{Gap: 2, Padding: core.Symmetric(2, 4), Borders: core.Edges{Bottom: 1}}),
				StyleFunc: envBorder,
				Children: []core.Node{
					iconButton(cx, "settings.terminal.environment.add", tr.AddConfiguration, icons.Plus, 22, addEnvRow),
					envRemoveBtn,
				},
			},
			core.View{
				Role:  core.RoleRow,
				Style: row.Merge(core.Style{Height: core.Pt(24), Borders: core.Edges{Bottom: 1}}),
				StyleFunc: func() core.Style {
					return envBorder().Merge(core.Style{Background: role(cx, "field")()})
				},
				Children: []core.Node{
					core.Text{
						Role: core.RoleColumnHeader, ContentFunc: tr.SettingsTerminalEnvName,
						Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), Padding: core.Symmetric(0, 8), FontSize: labelSize},
						StyleFunc: ui.Colored(role(cx, "textMuted")),
					},
					core.Text{
						Role: core.RoleColumnHeader, ContentFunc: tr.SettingsTerminalEnvValue,
						Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), Padding: core.Symmetric(0, 8), FontSize: labelSize},
						StyleFunc: ui.Colored(role(cx, "textMuted")),
					},
				},
			},
			core.Dynamic(func(cx *core.Scope) core.Node {
				count := envRowCount.Get()
				if count == 0 {
					return core.Text{
						TestID:      "settings.terminal.environment.empty",
						ContentFunc: tr.SettingsTerminalEnvEmpty,
						Style:       core.Style{Padding: core.Symmetric(8, 10), TextAlign: core.TextAlignCenter, FontSize: labelSize},
						StyleFunc:   ui.Colored(role(cx, "textMuted")),
					}
				}
				nodes := make([]core.Node, 0, count)
				for i := range count {
					idx := i
					isSelected := func() bool { return envSelected.Get() == idx }
					nameInput := core.Input{
						TestID:        "settings.terminal.environment.row." + strconv.Itoa(idx) + ".name",
						LabelFunc:     tr.SettingsTerminalEnvName,
						Placeholder:   "NAME",
						NoAutoCorrect: true,
						Value: func() string {
							r := envRows()
							if idx < len(r) {
								return r[idx].Name
							}
							return ""
						},
						OnFocus: func() { envSelected.Set(idx) },
						OnChange: func(v string) {
							r := slices.Clone(envRows())
							if idx < len(r) {
								r[idx].Name = sanitizeTerminalEnvName(v)
								setEnvRows(r)
							}
						},
						Style: core.Style{
							FlexGrow: 1, FlexBasis: core.Pt(0), MinWidth: core.Pt(0), Height: core.Pt(24),
							Padding: core.Symmetric(0, 6), CornerRadius: 3, BorderWidth: 1, FontFamily: codeFont,
						},
						StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
					}
					valueInput := core.Input{
						TestID:        "settings.terminal.environment.row." + strconv.Itoa(idx) + ".value",
						LabelFunc:     tr.SettingsTerminalEnvValue,
						Placeholder:   "value",
						NoAutoCorrect: true,
						Value: func() string {
							r := envRows()
							if idx < len(r) {
								return r[idx].Value
							}
							return ""
						},
						OnFocus: func() { envSelected.Set(idx) },
						OnChange: func(v string) {
							r := slices.Clone(envRows())
							if idx < len(r) {
								r[idx].Value = sanitizeTerminalEnvValue(v)
								setEnvRows(r)
							}
						},
						Style: core.Style{
							FlexGrow: 1, FlexBasis: core.Pt(0), MinWidth: core.Pt(0), Height: core.Pt(24),
							Padding: core.Symmetric(0, 6), CornerRadius: 3, BorderWidth: 1, FontFamily: codeFont,
						},
						StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
					}
					nodes = append(nodes, core.View{
						TestID:        "settings.terminal.environment.row." + strconv.Itoa(idx),
						Role:          core.RoleRow,
						Selected:      isSelected,
						SelectionItem: func() bool { return true },
						OnPress:       func(core.PressEvent) { envSelected.Set(idx) },
						Style:         row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(3, 6)}),
						StyleFunc: func() core.Style {
							return core.Style{
								Hover:        &core.Style{Background: role(cx, "treeHover")()},
								AriaSelected: &core.Style{Background: role(cx, "selection")()},
							}
						},
						Children: []core.Node{nameInput, valueInput},
					})
				}
				return core.View{Style: core.Style{Direction: core.Column}, Children: nodes}
			}),
		},
	}
	envSection := core.View{
		Style: core.Style{Direction: core.Column, Gap: 4, AlignSelf: core.AlignStretch, MaxWidth: core.Pt(560)},
		Children: []core.Node{
			settingsLabel(cx, settingsLabelWithColon(cx, tr.SettingsTerminalEnvironment)),
			envTable,
			hintText(tr.SettingsTerminalEnvironmentHint),
		},
	}

	// Font section: Use editor font + link, 2-col families, 3-col metrics.
	editorFontLink := base.Button{
		TestID: "settings.terminal.editorFontLink",
		Role:   core.RoleLink,
		LabelFunc: func() string {
			return tr.EditorSettings() + " › " + tr.SettingsEditorFont()
		},
		OnPress: func(core.PressEvent) {
			d.navigation.selectPage(editorFontPage)
		},
		Style: core.Style{MinHeight: core.Pt(18)},
		StyleFunc: func() core.Style {
			return core.Style{Color: role(cx, "link")(), Hover: &core.Style{Color: role(cx, "strong")()}}
		},
		Children: []core.Node{core.Text{
			ContentFunc: func() string { return tr.EditorSettings() + " › " + tr.SettingsEditorFont() },
			Style:       core.Style{FontSize: labelSize},
		}},
	}
	useEditorRow := core.View{
		Style: row.Merge(core.Style{Gap: 6, Wrap: core.Wrap, AlignItems: core.AlignCenter}),
		Children: []core.Node{
			checkbox("editorFont", tr.SettingsTerminalUseEditorFont, func(p *terminalPreferences) *bool { return &p.UseEditorFont }),
			core.Text{ContentFunc: tr.SettingsTerminalConfiguredIn, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			editorFontLink,
		},
	}

	families, loading, refresh := newSettingsFontCatalog(cx)
	fontPicker := settingsFontFamilyControlWithPlaceholder(cx, "settings.terminal.font", tr.SettingsTerminalFont, func() string { return codeFont },
		func() string {
			if editorFont() {
				if ef := strings.TrimSpace(d.editorFont.Get().value().Family); ef != "" {
					return ef
				}
				return codeFont
			}
			return readApp().FontFamily
		},
		func(text string) { edit(func(p *terminalPreferences) { p.FontFamily = text }) },
		func() []editorFontFamily {
			available := families.Get()
			if !readApp().FontProportional {
				return slices.DeleteFunc(slices.Clone(available), func(f editorFontFamily) bool { return !f.fixed })
			}
			return available
		}, editorFont, loading.Get, refresh)
	onlyMono := settingsDependentCheckbox(cx, settingsCheckbox(cx, "settings.terminal.mono", tr.SettingsEditorOnlyMonospaced,
		func() bool { return !readApp().FontProportional },
		func(on bool) { edit(func(p *terminalPreferences) { p.FontProportional = !on }) }), editorFont)
	fallbackPicker := settingsFontFamilyControlWithPlaceholder(cx, "settings.terminal.fallback", tr.SettingsFallbackFont,
		func() string {
			if editorFont() {
				if fb := strings.TrimSpace(d.editorFont.Get().value().Fallback); fb != "" {
					return fb
				}
			}
			return tr.SettingsNone()
		},
		func() string { return readApp().FontFallback },
		func(text string) { edit(func(p *terminalPreferences) { p.FontFallback = text }) },
		families.Get, func() bool { return false }, loading.Get, refresh)

	fontFamiliesRow := core.View{
		Style: row.Merge(core.Style{Gap: 20, Wrap: core.Wrap, AlignItems: core.AlignStart, AlignSelf: core.AlignStretch}),
		Children: []core.Node{
			core.View{
				Style: core.Style{Direction: core.Column, Gap: 4, MinWidth: core.Pt(240), FlexGrow: 1, FlexBasis: core.Pt(240)},
				Children: []core.Node{
					settingsLabel(cx, settingsLabelWithColon(cx, tr.SettingsTerminalFont)),
					fontPicker,
					onlyMono,
				},
			},
			core.View{
				Style: core.Style{Direction: core.Column, Gap: 4, MinWidth: core.Pt(240), FlexGrow: 1, FlexBasis: core.Pt(240)},
				Children: []core.Node{
					settingsLabel(cx, settingsLabelWithColon(cx, tr.SettingsFallbackFont)),
					fallbackPicker,
					hintText(tr.SettingsTerminalFallbackFontHint),
				},
			},
		},
	}

	fontSizeControl := core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
		settingsLabel(cx, settingsLabelWithColon(cx, tr.SettingsEditorFontSize)),
		settingsInteger(cx, "settings.terminal.fontSize", tr.SettingsEditorFontSize, 6, 72,
			func() int {
				if editorFont() {
					return d.editorFont.Get().value().Size
				}
				return readApp().FontSize
			},
			func(value int) { edit(func(p *terminalPreferences) { p.FontSize = value }) }, editorFont),
		core.Text{Content: "px", StyleFunc: ui.Colored(role(cx, "textMuted"))},
	}}
	lineHeightControl := core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
		settingsLabel(cx, settingsLabelWithColon(cx, tr.SettingsEditorLineHeight)),
		ui.NumberInput{
			TestID: "settings.terminal.lineHeight", LabelFunc: tr.SettingsEditorLineHeight,
			Min: 0.5, Max: 3.0, Step: 0.1, HideSteppers: true,
			Style:    core.Style{Width: core.Pt(72), Height: core.Pt(28)},
			Value:    func() float64 { return readApp().lineHeight() },
			OnChange: func(v float64) { edit(func(p *terminalPreferences) { p.LineHeight = v }) },
		},
	}}
	columnWidthControl := core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
		settingsLabel(cx, settingsLabelWithColon(cx, tr.SettingsTerminalColumnWidth)),
		ui.NumberInput{
			TestID: "settings.terminal.columnWidth", LabelFunc: tr.SettingsTerminalColumnWidth,
			Min: 0.5, Max: 2.0, Step: 0.1, HideSteppers: true,
			Style:    core.Style{Width: core.Pt(72), Height: core.Pt(28)},
			Value:    func() float64 { return readApp().columnWidth() },
			OnChange: func(v float64) { edit(func(p *terminalPreferences) { p.ColumnWidth = v }) },
		},
	}}
	fontMetricsRow := core.View{
		Style:    row.Merge(core.Style{Gap: 20, RowGap: 8, Wrap: core.Wrap, AlignItems: core.AlignCenter}),
		Children: []core.Node{fontSizeControl, lineHeightControl, columnWidthControl},
	}

	// Application Settings: Shell path (input + installed shells menu + browse), tab name, app title, 2-col checkbox grid, max FPS, cursor inline.
	shellPlaceholder := func() string {
		if list := shells.Get(); len(list) > 0 {
			return list[0]
		}
		return tr.SettingsTerminalLoginShell()
	}
	shellInput := core.Input{
		TestID:          "settings.terminal.shell",
		LabelFunc:       tr.SettingsTerminalShell,
		PlaceholderFunc: shellPlaceholder,
		NoAutoCorrect:   true,
		Value:           func() string { return readApp().ShellPath },
		OnChange:        func(value string) { edit(func(p *terminalPreferences) { p.ShellPath = value }) },
		Style: core.Style{
			Width: core.Pt(300), MaxWidth: core.Pct(100), Height: core.Pt(28),
			FlexShrink: core.Shrink(1), MinWidth: core.Pt(120),
			Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1, FontFamily: codeFont,
		},
		StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
	}
	shellMenuBtn := iconButton(cx, "settings.terminal.shell.menu", tr.SettingsTerminalInstalledShells, icons.ChevronDown, 26, func() {})
	shellMenuBtn.Disabled = func() bool { return len(shells.Get()) == 0 }
	shellMenu := menuButton(shellMenuBtn, func() []desktop.MenuItem {
		current := readApp().ShellPath
		list := shells.Get()
		items := make([]desktop.MenuItem, 0, len(list))
		for _, p := range list {
			shellPath := p
			quoted := quoteShellPath(shellPath)
			items = append(items, desktop.MenuItem{
				Label:   shellPath,
				Checked: quoted == current || shellPath == current,
				OnSelect: func() {
					edit(func(pref *terminalPreferences) { pref.ShellPath = quoted })
				},
			})
		}
		return items
	}, core.AlignEnd, nil)
	shellBrowseBtn := iconButton(cx, "settings.terminal.shell.browse", tr.SettingsTerminalBrowseShell, icons.OpenFolder, 26, func() {
		cx.PickFiles(core.PickFilesOptions{Title: tr.SettingsTerminalShell(), Multiple: false}, func(files []core.File, err error) {
			if err == nil && len(files) == 1 && w.settings == d {
				edit(func(p *terminalPreferences) { p.ShellPath = quoteShellPath(files[0].Path) })
			}
		})
	})
	shellField := labeledField(150, settingsLabelWithColon(cx, tr.SettingsTerminalShell),
		core.View{Style: core.Style{Gap: 4, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Gap: 4}), Children: []core.Node{shellInput, shellMenu, shellBrowseBtn}},
			hintText(tr.SettingsTerminalShellHint),
		}})

	tabNameField := labeledField(150, settingsLabelWithColon(cx, tr.SettingsTerminalDefaultTabName), core.Input{
		TestID:          "settings.terminal.tabName",
		LabelFunc:       tr.SettingsTerminalDefaultTabName,
		PlaceholderFunc: tr.SettingsTerminalLocal,
		NoAutoCorrect:   true,
		Value:           func() string { return readApp().TabName },
		OnChange:        func(value string) { edit(func(p *terminalPreferences) { p.TabName = value }) },
		Style: core.Style{
			Width: core.Pt(300), MaxWidth: core.Pct(100), Height: core.Pt(28),
			FlexShrink: core.Shrink(1), MinWidth: core.Pt(0),
			Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1,
		},
		StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
	})

	appTitleValues := []string{"running", "always", "off"}
	appTitlePicker := w.welcomeSelect(cx, welcomePicker{
		id: "settings.terminal.appTitleAsTabName", label: tr.SettingsTerminalAppTitleAsTabName, minWidth: 200,
		options: []func() string{
			tr.SettingsTerminalAppTitleRunning,
			tr.SettingsFoldingAlways,
			tr.SettingsGitFetchTagsNever,
		},
		selected: func() int {
			if idx := slices.Index(appTitleValues, readApp().appTitleAsTabName()); idx >= 0 {
				return idx
			}
			return 0
		},
		choose: func(idx int) { edit(func(p *terminalPreferences) { p.AppTitleAsTabName = appTitleValues[idx] }) },
	})

	keybindingsLink := base.Button{
		TestID:    "settings.terminal.keybindingsLink",
		Role:      core.RoleLink,
		LabelFunc: tr.SettingsTerminalConfigureKeybindings,
		Style:     core.Style{AlignSelf: core.AlignStart, Margin: core.Edges{Left: 24}},
		StyleFunc: func() core.Style {
			return core.Style{Color: role(cx, "link")(), Hover: &core.Style{Color: role(cx, "strong")()}}
		},
		OnPress: func(core.PressEvent) {
			d.navigation.selectPage(keymapSettingsPage)
			if setQuery := settingsQuerySetter.Use(cx); setQuery != nil {
				setQuery("Terminal")
			}
		},
		Children: []core.Node{core.Text{ContentFunc: tr.SettingsTerminalConfigureKeybindings, Style: core.Style{FontSize: labelSize}}},
	}

	leftOptions := []core.Node{
		checkbox("audibleBell", tr.SettingsTerminalAudibleBell, func(p *terminalPreferences) *bool { return &p.AudibleBell }),
		checkbox("closeOnExit", tr.SettingsTerminalCloseOnExit, func(p *terminalPreferences) *bool { return &p.CloseOnExit }),
		checkbox("mouseReporting", tr.SettingsTerminalMouseReporting, func(p *terminalPreferences) *bool { return &p.MouseReporting }),
		checkbox("copyOnSelection", tr.SettingsTerminalCopyOnSelection, func(p *terminalPreferences) *bool { return &p.CopyOnSelection }),
		settingsCheckboxHint(cx, checkbox("osc52Clipboard", tr.SettingsTerminalOSC52, func(p *terminalPreferences) *bool { return &p.OSC52Clipboard }), tr.SettingsTerminalOSC52Hint),
		checkbox("pasteOnMiddle", tr.SettingsTerminalPasteOnMiddle, func(p *terminalPreferences) *bool { return &p.PasteOnMiddle }),
		checkbox("rightClickPaste", tr.SettingsTerminalRightClickPaste, func(p *terminalPreferences) *bool { return &p.RightClickPaste }),
		settingsCheckboxHint(cx, checkbox("escapeToEditor", tr.SettingsTerminalEscape, func(p *terminalPreferences) *bool { return &p.EscapeToEditor }), tr.SettingsTerminalEscapeHint),
	}
	rightOptions := []core.Node{
		core.View{Style: core.Style{Gap: 3, MaxWidth: core.Pct(100)}, Children: []core.Node{
			checkbox("overrideIDEShortcuts", tr.SettingsTerminalOverrideIDEShortcuts, func(p *terminalPreferences) *bool { return &p.OverrideIDEShortcuts }),
			keybindingsLink,
		}},
		settingsCheckbox(cx, "settings.terminal.shellIntegration", tr.SettingsTerminalShellIntegration,
			func() bool { return !readApp().DisableIntegration },
			func(on bool) { edit(func(p *terminalPreferences) { p.DisableIntegration = !on }) }),
		settingsCheckbox(cx, "settings.terminal.linkHighlight", tr.SettingsTerminalLinkHighlight,
			func() bool { return !readApp().NoLinkHighlight },
			func(on bool) { edit(func(p *terminalPreferences) { p.NoLinkHighlight = !on }) }),
		settingsCheckboxHint(cx,
			settingsCheckbox(cx, "settings.terminal.runCommandsUsingIde", tr.SettingsTerminalRunCommandsUsingIDE,
				func() bool { return !readApp().DisableRunCommandsUsingIDE },
				func(on bool) { edit(func(p *terminalPreferences) { p.DisableRunCommandsUsingIDE = !on }) }),
			tr.SettingsTerminalRunCommandsUsingIDEHint),
	}
	if cx.Env().OS() == core.OSMacOS {
		rightOptions = append(rightOptions, checkbox("optionAsMeta", tr.SettingsTerminalOptionAsMeta, func(p *terminalPreferences) *bool { return &p.OptionAsMeta }))
	}
	optionsGrid := core.View{
		Style: core.Style{Direction: core.Row, AlignItems: core.AlignStart, Gap: 24, AlignSelf: core.AlignStretch, Wrap: core.Wrap},
		Children: []core.Node{
			core.View{Style: core.Style{Direction: core.Column, Gap: 8, FlexGrow: 1, FlexBasis: core.Pt(250), MinWidth: core.Pt(220)}, Children: leftOptions},
			core.View{Style: core.Style{Direction: core.Column, Gap: 8, FlexGrow: 1, FlexBasis: core.Pt(250), MinWidth: core.Pt(220)}, Children: rightOptions},
		},
	}

	fpsValues := []int{0, 60, 30, 15, 10, 5}
	maxFPSPicker := w.welcomeSelect(cx, welcomePicker{
		id: "settings.terminal.maxFps", label: tr.SettingsTerminalMaxFPS, minWidth: 180,
		options: []func() string{
			tr.SettingsTerminalMaxFPSUnlimited,
			tr.SettingsTerminalMaxFPS60,
			tr.SettingsTerminalMaxFPS30,
			tr.SettingsTerminalMaxFPS15,
			tr.SettingsTerminalMaxFPS10,
			tr.SettingsTerminalMaxFPS5,
		},
		selected: func() int { return readApp().maxFPSOptionIndex() },
		choose:   func(idx int) { edit(func(p *terminalPreferences) { p.MaxFPS = fpsValues[idx] }) },
	})
	maxFPSField := labeledField(150, settingsLabelWithColon(cx, tr.SettingsTerminalMaxFPS),
		core.View{Style: core.Style{Gap: 4, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: []core.Node{
			maxFPSPicker,
			hintText(tr.SettingsTerminalMaxFPSHint),
		}})

	shapes := []terminal.CursorStyle{terminal.CursorBlock, terminal.CursorUnderline, terminal.CursorBar}
	cursorPicker := w.welcomeSelect(cx, welcomePicker{
		id: "settings.terminal.cursor", label: tr.SettingsTerminalCursor, minWidth: 180,
		options: []func() string{tr.SettingsTerminalBlock, tr.SettingsTerminalUnderline, tr.SettingsTerminalVertical},
		selected: func() int {
			for index, shape := range shapes {
				if readApp().Cursor == shape {
					return index
				}
			}
			return 0
		},
		choose: func(index int) { edit(func(p *terminalPreferences) { p.Cursor = shapes[index] }) },
	})
	cursorRow := labeledField(150, settingsLabelWithColon(cx, tr.SettingsTerminalCursor),
		core.View{Style: row.Merge(core.Style{Gap: 12, Wrap: core.Wrap, AlignItems: core.AlignCenter}), Children: []core.Node{
			cursorPicker,
			checkbox("cursorBlink", tr.SettingsTerminalCursorBlink, func(p *terminalPreferences) *bool { return &p.CursorBlink }),
		}})

	var scopeControls core.Node
	if d.projectRoot != "" {
		scopeControls = settingsScopeButtons(cx, "settings.terminal",
			func() bool { return d.terminal.Get().projectScope },
			func(project bool) {
				d.terminal.Update(func(p terminalSettings) terminalSettings { p.projectScope = project; return p })
			})
	}
	header := core.View{Children: []core.Node{
		settingsBreadcrumbWithActions(cx, scopeControls, tr.ToolsMenu, tr.Terminal),
		core.Show{When: func() bool { return d.projectRoot != "" && d.terminal.Get().projectScope }, Then: func(cx *core.Scope) core.Node {
			return core.View{
				TestID: "settings.terminal.scopeNote",
				Style:  row.Merge(core.Style{Gap: 6, MinHeight: core.Pt(17), Margin: core.Edges{Left: 16, Right: 16, Bottom: 6}}),
				Children: []core.Node{
					icons.View(icons.Info, 14, role(cx, "textMuted")),
					core.Text{
						ContentFunc: tr.SettingsTerminalProjectStorageNote,
						Style:       core.Style{FontSize: labelSize, FlexShrink: core.Shrink(1)},
						StyleFunc:   ui.Colored(role(cx, "subtle")),
					},
				},
			}
		}},
	}}

	fields := []core.Node{
		settingsSectionTitle(cx, tr.SettingsTerminalProjectSettings),
		startDirField,
		envSection,
		settingsSectionTitle(cx, tr.SettingsTerminalFont),
		useEditorRow,
		fontFamiliesRow,
		fontMetricsRow,
		settingsSectionTitle(cx, tr.SettingsTerminalApplication),
		shellField,
		tabNameField,
		labeledField(150, settingsLabelWithColon(cx, tr.SettingsTerminalAppTitleAsTabName), appTitlePicker),
		optionsGrid,
		maxFPSField,
		cursorRow,
	}
	return settingsPageWithHeader("settings.terminal", header, fields...)
}
