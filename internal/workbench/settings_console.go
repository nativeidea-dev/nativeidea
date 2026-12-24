package workbench

import (
	"maps"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/locales"
)

const consoleSettingsPage = "build.console"

const (
	consoleMinBufferKB     = 16
	consoleMaxBufferKB     = 1_048_576
	consoleDefaultBufferKB = 1024
)

var consoleEncodings = []string{
	"UTF-8", "UTF-16LE", "UTF-16BE", "ISO-8859-1", "windows-1250", "windows-1251", "windows-1252",
	"GBK", "GB18030", "Big5", "Shift_JIS", "EUC-JP", "EUC-KR", "KOI8-R",
}

var consoleColorNames = []string{"red", "yellow", "green", "cyan", "magenta"}

type consoleLogColors struct {
	Enabled bool
	Error   string
	Warn    string
	Info    string
	Debug   string
	Trace   string
}

type consolePreferences struct {
	SoftWrap       bool
	OverrideBuffer bool
	BufferKB       int
	Encoding       string
	FoldPatterns   []string
	LogColors      consoleLogColors
}

type consoleSettings struct {
	Global   consolePreferences
	Projects map[string]consolePreferences
}

type consoleSettingsDraft struct {
	Global, Project               consolePreferences
	ProjectScope, ProjectOverride bool
}

var defaultConsoleLogColors = consoleLogColors{
	Error: "red", Warn: "yellow", Info: "green", Debug: "cyan", Trace: "magenta",
}

func defaultConsolePreferences() consolePreferences {
	return consolePreferences{
		OverrideBuffer: true,
		BufferKB:       consoleDefaultBufferKB,
		Encoding:       "UTF-8",
		FoldPatterns: []string{
			"at java.base/jdk.internal.reflect.",
			"at java.base/java.lang.reflect.Method.invoke",
			"at org.junit.",
			"at node:internal/",
			"<frozen importlib._bootstrap",
		},
		LogColors: defaultConsoleLogColors,
	}
}

func defaultConsoleSettings() consoleSettings {
	return consoleSettings{Global: defaultConsolePreferences(), Projects: map[string]consolePreferences{}}
}

func emptyConsolePreferences(preferences consolePreferences) bool {
	return !preferences.SoftWrap && !preferences.OverrideBuffer && preferences.BufferKB == 0 && preferences.Encoding == "" &&
		preferences.FoldPatterns == nil && preferences.LogColors == (consoleLogColors{})
}

func normalizeConsolePreferences(preferences consolePreferences) consolePreferences {
	defaults := defaultConsolePreferences()
	if emptyConsolePreferences(preferences) {
		return defaults
	}
	if preferences.BufferKB < consoleMinBufferKB || preferences.BufferKB > consoleMaxBufferKB {
		preferences.BufferKB = defaults.BufferKB
	}
	if !slices.Contains(consoleEncodings, preferences.Encoding) {
		preferences.Encoding = defaults.Encoding
	}
	if preferences.FoldPatterns == nil {
		preferences.FoldPatterns = slices.Clone(defaults.FoldPatterns)
	} else {
		patterns := make([]string, 0, len(preferences.FoldPatterns))
		for _, pattern := range preferences.FoldPatterns {
			pattern = strings.TrimSpace(pattern)
			if pattern != "" && !slices.Contains(patterns, pattern) {
				patterns = append(patterns, pattern)
			}
		}
		preferences.FoldPatterns = patterns
	}
	if preferences.LogColors.Error == "" {
		preferences.LogColors = defaults.LogColors
	}
	for _, color := range []*string{&preferences.LogColors.Error, &preferences.LogColors.Warn, &preferences.LogColors.Info,
		&preferences.LogColors.Debug, &preferences.LogColors.Trace} {
		if !slices.Contains(consoleColorNames, *color) {
			*color = "red"
		}
	}
	return preferences
}

func consolePreferencesEqual(a, b consolePreferences) bool {
	return a.SoftWrap == b.SoftWrap && a.OverrideBuffer == b.OverrideBuffer && a.BufferKB == b.BufferKB &&
		a.Encoding == b.Encoding && slices.Equal(a.FoldPatterns, b.FoldPatterns) && a.LogColors == b.LogColors
}

func consoleSettingsDraftEqual(a, b consoleSettingsDraft) bool {
	return consolePreferencesEqual(a.Global, b.Global) && consolePreferencesEqual(a.Project, b.Project) &&
		a.ProjectScope == b.ProjectScope && a.ProjectOverride == b.ProjectOverride
}

func cloneConsoleSettings(settings consoleSettings) consoleSettings {
	settings.Global = normalizeConsolePreferences(settings.Global)
	settings.Projects = maps.Clone(settings.Projects)
	for root, preferences := range settings.Projects {
		settings.Projects[root] = normalizeConsolePreferences(preferences)
	}
	if settings.Projects == nil {
		settings.Projects = map[string]consolePreferences{}
	}
	return settings
}

func (w *workbench) consoleSettingsDraft(root string) consoleSettingsDraft {
	settings := cloneConsoleSettings(w.consolePreferences.Get())
	global := settings.Global
	project, overridden := settings.Projects[root]
	if !overridden {
		project = global
	}
	return consoleSettingsDraft{
		Global: global, Project: project, ProjectScope: root != "", ProjectOverride: overridden,
	}
}

func (d consoleSettingsDraft) preferences() consolePreferences {
	if d.ProjectScope {
		return normalizeConsolePreferences(d.Project)
	}
	return normalizeConsolePreferences(d.Global)
}

func (d consoleSettingsDraft) dirty(saved consoleSettingsDraft) bool {
	return !consolePreferencesEqual(d.Global, saved.Global) || d.ProjectOverride != saved.ProjectOverride ||
		d.ProjectOverride && !consolePreferencesEqual(d.Project, saved.Project)
}

func (w *workbench) effectiveConsolePreferences(root string) consolePreferences {
	settings := cloneConsoleSettings(w.consolePreferences.Get())
	if root != "" {
		if preferences, ok := settings.Projects[root]; ok {
			return preferences
		}
	}
	return settings.Global
}

func (w *workbench) applyConsoleSettings(d *settingsDialog) error {
	next := d.console.Get()
	saved := d.savedConsole
	next.Global = normalizeConsolePreferences(next.Global)
	next.Project = normalizeConsolePreferences(next.Project)
	if !next.dirty(saved) {
		return nil
	}
	settings := cloneConsoleSettings(w.consolePreferences.Get())
	if !consolePreferencesEqual(next.Global, saved.Global) {
		settings.Global = next.Global
	}
	if d.projectRoot != "" && (next.ProjectOverride != saved.ProjectOverride ||
		next.ProjectOverride && !consolePreferencesEqual(next.Project, saved.Project)) {
		if !next.ProjectOverride || consolePreferencesEqual(next.Project, next.Global) {
			delete(settings.Projects, d.projectRoot)
		} else {
			settings.Projects[d.projectRoot] = next.Project
		}
	}
	if err := w.consolePreferences.Set(settings); err != nil {
		return err
	}
	d.savedConsole = w.consoleSettingsDraft(d.projectRoot)
	d.console.Set(d.savedConsole)
	w.applyConsolePreferencesToSessions(d.projectRoot, w.effectiveConsolePreferences(d.projectRoot))
	return nil
}

func (w *workbench) consoleSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	change := func(update func(*consolePreferences)) {
		d.console.Update(func(draft consoleSettingsDraft) consoleSettingsDraft {
			preferences := &draft.Global
			if draft.ProjectScope {
				if !draft.ProjectOverride {
					draft.Project = draft.Global
					draft.ProjectOverride = true
				}
				preferences = &draft.Project
			}
			update(preferences)
			if draft.ProjectScope && consolePreferencesEqual(draft.Project, draft.Global) {
				draft.ProjectOverride = false
				draft.Project = draft.Global
			}
			return draft
		})
	}
	read := func() consolePreferences { return d.console.Get().preferences() }
	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.console", func() bool { return d.console.Get().ProjectScope }, func(project bool) {
			d.console.Update(func(draft consoleSettingsDraft) consoleSettingsDraft {
				draft.ProjectScope = project
				return draft
			})
		})
	}
	softWrap := settingsCheckbox(cx, "settings.console.softWrap", tr.SettingsConsoleSoftWrap,
		func() bool { return read().SoftWrap }, func(enabled bool) { change(func(p *consolePreferences) { p.SoftWrap = enabled }) })
	bufferEnabled := settingsCheckbox(cx, "settings.console.overrideBuffer", tr.SettingsConsoleOverrideBuffer,
		func() bool { return read().OverrideBuffer }, func(enabled bool) { change(func(p *consolePreferences) { p.OverrideBuffer = enabled }) })
	bufferSize := settingsLanguageRow(
		core.Text{ContentFunc: tr.SettingsConsoleBufferSize, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
			settingsInteger(cx, "settings.console.bufferKB", tr.SettingsConsoleBufferSize, consoleMinBufferKB, consoleMaxBufferKB,
				func() int { return read().BufferKB }, func(value int) { change(func(p *consolePreferences) { p.BufferKB = value }) },
				func() bool { return !read().OverrideBuffer }),
			core.Text{Content: "KB", Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		}},
	)
	encoding := w.welcomeSelect(cx, welcomePicker{
		id: "settings.console.encoding", label: tr.SettingsConsoleEncoding, minWidth: 190,
		options: consoleEncodingLabels(tr), selected: func() int { return slices.Index(consoleEncodings, read().Encoding) },
		choose: func(index int) { change(func(p *consolePreferences) { p.Encoding = consoleEncodings[index] }) },
	})
	encodingWithHint := core.View{Style: core.Style{Gap: 4}, Children: []core.Node{encoding,
		core.Text{ContentFunc: tr.SettingsConsoleEncodingHint, MaxLines: 2,
			Style: core.Style{FontSize: labelSize, MaxWidth: core.Pt(520)}, StyleFunc: ui.Colored(role(cx, "textMuted"))}}}
	patterns := consoleFoldPatternsView(cx, tr, read, change)
	logColors := consoleLogColorsView(w, cx, tr, read, change)
	return settingsPageWithHeader(consoleSettingsPage,
		settingsBreadcrumbWithActions(cx, scope, tr.SettingsBuildExecutionDeployment, tr.SettingsConsole),
		settingsSectionTitle(cx, tr.SettingsConsoleBehavior), softWrap,
		settingsSectionTitle(cx, tr.SettingsConsoleBuffer), settingsCheckboxHint(cx, bufferEnabled, tr.SettingsConsoleBufferHint), bufferSize,
		settingsSectionTitle(cx, tr.SettingsConsoleEncodingSection), encodingWithHint,
		settingsSectionTitle(cx, tr.SettingsConsoleFoldPatterns), patterns,
		settingsSectionTitle(cx, tr.SettingsConsoleLogColors), logColors)
}

func consoleEncodingLabels(tr locales.Messages) []func() string {
	labels := make([]func() string, len(consoleEncodings))
	for index, encoding := range consoleEncodings {
		value := encoding
		labels[index] = func() string { return value }
	}
	return labels
}

func consoleFoldPatternsView(cx *core.Scope, tr locales.Messages, read func() consolePreferences,
	change func(func(*consolePreferences))) core.Node {
	input := core.NewSignal(cx, "")
	add := func() {
		pattern := strings.TrimSpace(input.Get())
		if pattern == "" {
			return
		}
		change(func(preferences *consolePreferences) {
			if !slices.Contains(preferences.FoldPatterns, pattern) {
				preferences.FoldPatterns = append(slices.Clone(preferences.FoldPatterns), pattern)
			}
		})
		input.Set("")
	}
	return core.View{TestID: "settings.console.foldPatterns", Style: core.Style{Gap: 6}, Children: []core.Node{
		core.Text{ContentFunc: tr.SettingsConsoleFoldHint, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		core.Func(func(cx *core.Scope) core.Node {
			preferences := read()
			rows := make([]core.Node, 0, len(preferences.FoldPatterns))
			for index, pattern := range preferences.FoldPatterns {
				i, value := index, pattern
				rows = append(rows, core.View{TestID: "settings.console.foldPatterns.row." + strings.ReplaceAll(value, "/", "_"),
					Style: row.Merge(core.Style{Gap: 6, AlignItems: core.AlignCenter}), Children: []core.Node{
						core.Input{TestID: "settings.console.foldPatterns." + strings.TrimSpace(value), LabelFunc: tr.SettingsConsoleFoldPatterns,
							Value: func() string {
								current := read().FoldPatterns
								if i < len(current) {
									return current[i]
								}
								return ""
							},
							OnChange: func(next string) { changeConsolePattern(change, i, next) },
							Style: core.Style{Width: core.Pct(100), MaxWidth: core.Pt(430), Height: core.Pt(28), Padding: core.Symmetric(0, 8),
								CornerRadius: 4, BorderWidth: 1, FontFamily: codeFont}, StyleFunc: func() core.Style { return settingsFieldStyle(cx) }},
						ui.Button{TestID: "settings.console.foldPatterns.remove." + strings.TrimSpace(value), TextFunc: tr.SettingsConsoleRemovePattern,
							Variant: ui.ButtonOutline, OnPress: func() { changeConsolePatternList(change, i, nil) }},
					}})
			}
			rows = append(rows, core.View{Style: row.Merge(core.Style{Gap: 6, AlignItems: core.AlignCenter}), Children: []core.Node{
				core.Input{TestID: "settings.console.foldPatterns.new", LabelFunc: tr.SettingsConsoleAddPattern,
					PlaceholderFunc: tr.SettingsConsoleAddPattern, Value: input.Get, OnChange: input.Set,
					SubmitBehavior: core.SubmitBehaviorSubmit, OnSubmit: func(string) { add() },
					Style: core.Style{Width: core.Pct(100), MaxWidth: core.Pt(430), Height: core.Pt(28), Padding: core.Symmetric(0, 8),
						CornerRadius: 4, BorderWidth: 1, FontFamily: codeFont}, StyleFunc: func() core.Style { return settingsFieldStyle(cx) }},
				ui.Button{TestID: "settings.console.foldPatterns.add", TextFunc: tr.SettingsConsoleAddPattern, OnPress: add},
			}})
			return core.Group(rows)
		}),
	}}
}

func changeConsolePattern(change func(func(*consolePreferences)), index int, value string) {
	change(func(preferences *consolePreferences) {
		patterns := slices.Clone(preferences.FoldPatterns)
		if index >= len(patterns) {
			return
		}
		patterns[index] = value
		preferences.FoldPatterns = patterns
	})
}

func changeConsolePatternList(change func(func(*consolePreferences)), index int, value *string) {
	change(func(preferences *consolePreferences) {
		patterns := slices.Clone(preferences.FoldPatterns)
		if index < 0 || index >= len(patterns) {
			return
		}
		if value == nil {
			preferences.FoldPatterns = slices.Delete(patterns, index, index+1)
			return
		}
		patterns[index] = *value
		preferences.FoldPatterns = patterns
	})
}

func consoleLogColorsView(w *workbench, cx *core.Scope, tr locales.Messages, read func() consolePreferences,
	change func(func(*consolePreferences))) core.Node {
	levels := []struct {
		key   string
		label func() string
		read  func(consoleLogColors) string
		write func(*consoleLogColors) *string
	}{
		{"error", tr.SettingsConsoleError, func(c consoleLogColors) string { return c.Error }, func(c *consoleLogColors) *string { return &c.Error }},
		{"warning", tr.SettingsConsoleWarning, func(c consoleLogColors) string { return c.Warn }, func(c *consoleLogColors) *string { return &c.Warn }},
		{"info", tr.SettingsConsoleInfo, func(c consoleLogColors) string { return c.Info }, func(c *consoleLogColors) *string { return &c.Info }},
		{"debug", tr.SettingsConsoleDebug, func(c consoleLogColors) string { return c.Debug }, func(c *consoleLogColors) *string { return &c.Debug }},
		{"trace", tr.SettingsConsoleTrace, func(c consoleLogColors) string { return c.Trace }, func(c *consoleLogColors) *string { return &c.Trace }},
	}
	colorLabels := []func() string{tr.SettingsConsoleRed, tr.SettingsConsoleYellow, tr.SettingsConsoleGreen, tr.SettingsConsoleCyan, tr.SettingsConsoleMagenta}
	enabled := settingsCheckbox(cx, "settings.console.logColors.enabled", tr.SettingsConsoleColorByLevel,
		func() bool { return read().LogColors.Enabled }, func(value bool) { change(func(p *consolePreferences) { p.LogColors.Enabled = value }) })
	rows := make([]core.Node, 0, len(levels))
	for _, level := range levels {
		item := level
		rows = append(rows, core.Show{When: func() bool { return read().LogColors.Enabled }, Then: func(cx *core.Scope) core.Node {
			return settingsLanguageRow(settingsLabel(cx, item.label), w.welcomeSelect(cx, welcomePicker{
				id: "settings.console.logColors." + item.key, label: item.label, options: colorLabels, minWidth: 150,
				selected: func() int { return slices.Index(consoleColorNames, item.read(read().LogColors)) },
				choose: func(index int) {
					change(func(p *consolePreferences) { *item.write(&p.LogColors) = consoleColorNames[index] })
				},
			}))
		}})
	}
	return core.View{Style: core.Style{Gap: 6}, Children: append([]core.Node{settingsCheckboxHint(cx, enabled, tr.SettingsConsoleColorByLevelHint)}, rows...)}
}

func (w *workbench) addConsoleFoldPattern(cx *core.Scope, d *settingsDialog, pattern string) {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return
	}
	w.settingsPage = consoleSettingsPage
	d.navigation.selectPage(consoleSettingsPage)
	d.console.Update(func(draft consoleSettingsDraft) consoleSettingsDraft {
		preferences := &draft.Global
		if draft.ProjectScope {
			if !draft.ProjectOverride {
				draft.Project = draft.Global
				draft.ProjectOverride = true
			}
			preferences = &draft.Project
		}
		if !slices.Contains(preferences.FoldPatterns, pattern) {
			preferences.FoldPatterns = append(slices.Clone(preferences.FoldPatterns), pattern)
		}
		return draft
	})
}

func consolePageSearchTerms(tr locales.Messages) []string {
	en := locales.In("en")
	return []string{tr.SettingsConsole(), en.SettingsConsole(), tr.SettingsConsoleSoftWrap(), en.SettingsConsoleSoftWrap(),
		tr.SettingsConsoleBuffer(), en.SettingsConsoleBuffer(), tr.SettingsConsoleEncodingSection(), en.SettingsConsoleEncodingSection(),
		tr.SettingsConsoleFoldPatterns(), en.SettingsConsoleFoldPatterns(), tr.SettingsConsoleLogColors(), en.SettingsConsoleLogColors(),
		"run output", "encoding", "fold", "buffer", "colour", "color", "ANSI"}
}

func (w *workbench) applyConsolePreferencesToSessions(root string, preferences consolePreferences) {
	tree := w.project.Get()
	if tree == nil || tree.root.Path != root {
		return
	}
	preferences = normalizeConsolePreferences(preferences)
	apply := func(session *executionConsole) {
		session.applyPreferences(preferences)
	}
	for _, session := range tree.executions.tabs.Get() {
		apply(&session.executionConsole)
	}
	if build := tree.executions.build.Get(); build != nil {
		apply(&build.executionConsole)
	}
	for _, session := range tree.debug.tabs.Get() {
		apply(&session.executionConsole)
	}
	if tree.services != nil {
		for _, session := range tree.services.allRunSessions() {
			apply(&session.executionConsole)
		}
		for _, dumps := range tree.services.threadDumps.GetUntracked() {
			for _, dump := range dumps {
				apply(&dump.console)
			}
		}
	}
}
