package workbench

import (
	"maps"
	"path/filepath"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	pythonRuffSettingsPage       = "languages.python.ruff"
	pythonBlackSettingsPage      = "languages.python.black"
	pythonDocstringsSettingsPage = "languages.python.docstrings"
	pythonConsoleSettingsPage    = "languages.python.console"
)

const (
	pythonToolSourceAuto       = "auto"
	pythonToolSourceManaged    = "managed"
	pythonToolSourceProjectEnv = "project"
	pythonToolSourceCustom     = "custom"
)

const defaultPythonConsoleStartingScript = "import sys; print('Python %s on %s' % (sys.version, sys.platform))"

func normalizePythonToolSource(source string) string {
	switch strings.ToLower(strings.TrimSpace(source)) {
	case pythonToolSourceManaged:
		return pythonToolSourceManaged
	case pythonToolSourceProjectEnv:
		return pythonToolSourceProjectEnv
	case pythonToolSourceCustom:
		return pythonToolSourceCustom
	default:
		return pythonToolSourceAuto
	}
}

func cleanOptionalPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	return filepath.Clean(path)
}

// --- Python Ruff Settings ---

type pythonRuffPreferences struct {
	Enabled         bool   `json:"enabled"`
	Source          string `json:"source"`
	ExecutablePath  string `json:"executablePath,omitempty"`
	ConfigPath      string `json:"configPath,omitempty"`
	Lint            bool   `json:"lint"`
	Format          bool   `json:"format"`
	OrganizeImports bool   `json:"organizeImports"`
	FixOnSave       bool   `json:"fixOnSave"`
}

func defaultPythonRuffPreferences() pythonRuffPreferences {
	return pythonRuffPreferences{
		Enabled:         true,
		Source:          pythonToolSourceAuto,
		Lint:            true,
		Format:          true,
		OrganizeImports: true,
		FixOnSave:       false,
	}
}

func normalizePythonRuffPreferences(p pythonRuffPreferences) pythonRuffPreferences {
	p.Source = normalizePythonToolSource(p.Source)
	p.ExecutablePath = cleanOptionalPath(p.ExecutablePath)
	p.ConfigPath = cleanOptionalPath(p.ConfigPath)
	return p
}

type pythonRuffSettings struct {
	Global   pythonRuffPreferences            `json:"global"`
	Projects map[string]editorGeneralOverrides `json:"projects,omitempty"`
}

type pythonRuffSettingsDraft struct {
	Global       pythonRuffPreferences
	Project      editorGeneralOverrides
	ProjectScope bool
}

func defaultPythonRuffSettings() pythonRuffSettings {
	return pythonRuffSettings{
		Global:   defaultPythonRuffPreferences(),
		Projects: map[string]editorGeneralOverrides{},
	}
}

func clonePythonRuffSettings(s pythonRuffSettings) pythonRuffSettings {
	s.Global = normalizePythonRuffPreferences(s.Global)
	s.Projects = maps.Clone(s.Projects)
	if s.Projects == nil {
		s.Projects = make(map[string]editorGeneralOverrides)
	}
	for root, ov := range s.Projects {
		s.Projects[root] = maps.Clone(ov)
	}
	return s
}

func (w *workbench) pythonRuffSettingsDraft(root string) pythonRuffSettingsDraft {
	s := clonePythonRuffSettings(w.pythonRuff.Get())
	return pythonRuffSettingsDraft{Global: s.Global, Project: maps.Clone(s.Projects[root]), ProjectScope: root != ""}
}

func (d pythonRuffSettingsDraft) preferences() pythonRuffPreferences {
	if d.ProjectScope {
		return normalizePythonRuffPreferences(applyEditorOverrides(d.Project, d.Global))
	}
	return normalizePythonRuffPreferences(d.Global)
}

func (d pythonRuffSettingsDraft) dirty(saved pythonRuffSettingsDraft) bool {
	return normalizePythonRuffPreferences(d.Global) != normalizePythonRuffPreferences(saved.Global) || !d.Project.equal(saved.Project)
}

func pythonRuffSettingsDraftEqual(a, b pythonRuffSettingsDraft) bool {
	return a.ProjectScope == b.ProjectScope && !a.dirty(b)
}

func setPythonRuffValue[T comparable](draft *core.Signal[pythonRuffSettingsDraft], key string, field func(*pythonRuffPreferences) *T, value T) {
	draft.Update(func(d pythonRuffSettingsDraft) pythonRuffSettingsDraft {
		if d.ProjectScope {
			d.Project = updateEditorOverride(d.Project, key, *field(&d.Global), value)
		} else {
			*field(&d.Global) = value
		}
		return d
	})
}

func (w *workbench) effectivePythonRuffPreferences(root string) pythonRuffPreferences {
	s := w.pythonRuff.Get()
	base := normalizePythonRuffPreferences(s.Global)
	if ov, ok := s.Projects[root]; root != "" && ok {
		return normalizePythonRuffPreferences(applyEditorOverrides(ov, base))
	}
	return base
}

func (w *workbench) applyPythonRuffSettings(d *settingsDialog) error {
	next, saved := d.pythonRuff.Get(), d.savedPythonRuff
	if !next.dirty(saved) {
		return nil
	}
	s := clonePythonRuffSettings(w.pythonRuff.Get())
	normGlobal := normalizePythonRuffPreferences(next.Global)
	if normGlobal != normalizePythonRuffPreferences(saved.Global) {
		s.Global = normGlobal
	}
	if d.projectRoot != "" && !next.Project.equal(saved.Project) {
		if len(next.Project) == 0 {
			delete(s.Projects, d.projectRoot)
		} else {
			s.Projects[d.projectRoot] = maps.Clone(next.Project)
		}
	}
	if err := w.pythonRuff.Set(s); err != nil {
		return err
	}
	d.savedPythonRuff = w.pythonRuffSettingsDraft(d.projectRoot)
	d.savedPythonRuff.ProjectScope = next.ProjectScope
	d.pythonRuff.Set(d.savedPythonRuff)
	w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
	w.pythonRevision.Update(func(n uint64) uint64 { return n + 1 })
	return nil
}

// --- Python Black Settings ---

type pythonBlackPreferences struct {
	Enabled        bool   `json:"enabled"`
	Source         string `json:"source"`
	ExecutablePath string `json:"executablePath,omitempty"`
	LineLength     int    `json:"lineLength"`
	ExtraArgs      string `json:"extraArgs,omitempty"`
	UseOnReformat  bool   `json:"useOnReformat"`
	UseOnSave      bool   `json:"useOnSave"`
}

func defaultPythonBlackPreferences() pythonBlackPreferences {
	return pythonBlackPreferences{
		Enabled:       false,
		Source:        pythonToolSourceAuto,
		LineLength:    88,
		UseOnReformat: true,
		UseOnSave:     false,
	}
}

func normalizePythonBlackPreferences(p pythonBlackPreferences) pythonBlackPreferences {
	p.Source = normalizePythonToolSource(p.Source)
	p.ExecutablePath = cleanOptionalPath(p.ExecutablePath)
	p.ExtraArgs = strings.TrimSpace(p.ExtraArgs)
	if p.LineLength <= 0 {
		p.LineLength = 88
	}
	if p.LineLength > 1000 {
		p.LineLength = 1000
	}
	return p
}

type pythonBlackSettings struct {
	Global   pythonBlackPreferences           `json:"global"`
	Projects map[string]editorGeneralOverrides `json:"projects,omitempty"`
}

type pythonBlackSettingsDraft struct {
	Global       pythonBlackPreferences
	Project      editorGeneralOverrides
	ProjectScope bool
}

func defaultPythonBlackSettings() pythonBlackSettings {
	return pythonBlackSettings{
		Global:   defaultPythonBlackPreferences(),
		Projects: map[string]editorGeneralOverrides{},
	}
}

func clonePythonBlackSettings(s pythonBlackSettings) pythonBlackSettings {
	s.Global = normalizePythonBlackPreferences(s.Global)
	s.Projects = maps.Clone(s.Projects)
	if s.Projects == nil {
		s.Projects = make(map[string]editorGeneralOverrides)
	}
	for root, ov := range s.Projects {
		s.Projects[root] = maps.Clone(ov)
	}
	return s
}

func (w *workbench) pythonBlackSettingsDraft(root string) pythonBlackSettingsDraft {
	s := clonePythonBlackSettings(w.pythonBlack.Get())
	return pythonBlackSettingsDraft{Global: s.Global, Project: maps.Clone(s.Projects[root]), ProjectScope: root != ""}
}

func (d pythonBlackSettingsDraft) preferences() pythonBlackPreferences {
	if d.ProjectScope {
		return normalizePythonBlackPreferences(applyEditorOverrides(d.Project, d.Global))
	}
	return normalizePythonBlackPreferences(d.Global)
}

func (d pythonBlackSettingsDraft) dirty(saved pythonBlackSettingsDraft) bool {
	return normalizePythonBlackPreferences(d.Global) != normalizePythonBlackPreferences(saved.Global) || !d.Project.equal(saved.Project)
}

func pythonBlackSettingsDraftEqual(a, b pythonBlackSettingsDraft) bool {
	return a.ProjectScope == b.ProjectScope && !a.dirty(b)
}

func setPythonBlackValue[T comparable](draft *core.Signal[pythonBlackSettingsDraft], key string, field func(*pythonBlackPreferences) *T, value T) {
	draft.Update(func(d pythonBlackSettingsDraft) pythonBlackSettingsDraft {
		if d.ProjectScope {
			d.Project = updateEditorOverride(d.Project, key, *field(&d.Global), value)
		} else {
			*field(&d.Global) = value
		}
		return d
	})
}

func (w *workbench) effectivePythonBlackPreferences(root string) pythonBlackPreferences {
	s := w.pythonBlack.Get()
	base := normalizePythonBlackPreferences(s.Global)
	if ov, ok := s.Projects[root]; root != "" && ok {
		return normalizePythonBlackPreferences(applyEditorOverrides(ov, base))
	}
	return base
}

func (w *workbench) applyPythonBlackSettings(d *settingsDialog) error {
	next, saved := d.pythonBlack.Get(), d.savedPythonBlack
	if !next.dirty(saved) {
		return nil
	}
	s := clonePythonBlackSettings(w.pythonBlack.Get())
	normGlobal := normalizePythonBlackPreferences(next.Global)
	if normGlobal != normalizePythonBlackPreferences(saved.Global) {
		s.Global = normGlobal
	}
	if d.projectRoot != "" && !next.Project.equal(saved.Project) {
		if len(next.Project) == 0 {
			delete(s.Projects, d.projectRoot)
		} else {
			s.Projects[d.projectRoot] = maps.Clone(next.Project)
		}
	}
	if err := w.pythonBlack.Set(s); err != nil {
		return err
	}
	d.savedPythonBlack = w.pythonBlackSettingsDraft(d.projectRoot)
	d.savedPythonBlack.ProjectScope = next.ProjectScope
	d.pythonBlack.Set(d.savedPythonBlack)
	w.pythonRevision.Update(func(n uint64) uint64 { return n + 1 })
	return nil
}

// --- Python Docstrings Settings ---

type pythonDocstringsPreferences struct {
	Format                 workspace.PythonDocstringFormat `json:"format"`
	InsertTypePlaceholders bool                            `json:"insertTypePlaceholders"`
	AnalyzeDocstrings      bool                            `json:"analyzeDocstrings"`
}

func defaultPythonDocstringsPreferences() pythonDocstringsPreferences {
	return pythonDocstringsPreferences{
		Format:                 workspace.PythonDocstringReST,
		InsertTypePlaceholders: false,
		AnalyzeDocstrings:      true,
	}
}

func normalizePythonDocstringsPreferences(p pythonDocstringsPreferences) pythonDocstringsPreferences {
	p.Format = workspace.NormalizePythonDocstringFormat(string(p.Format))
	return p
}

func (p pythonDocstringsPreferences) options() workspace.PythonDocstringOptions {
	p = normalizePythonDocstringsPreferences(p)
	return workspace.PythonDocstringOptions{
		Format:                 p.Format,
		InsertTypePlaceholders: p.InsertTypePlaceholders,
		AnalyzeDocstrings:      p.AnalyzeDocstrings,
	}
}

type pythonDocstringsSettings struct {
	Global   pythonDocstringsPreferences      `json:"global"`
	Projects map[string]editorGeneralOverrides `json:"projects,omitempty"`
}

type pythonDocstringsSettingsDraft struct {
	Global       pythonDocstringsPreferences
	Project      editorGeneralOverrides
	ProjectScope bool
}

func defaultPythonDocstringsSettings() pythonDocstringsSettings {
	return pythonDocstringsSettings{
		Global:   defaultPythonDocstringsPreferences(),
		Projects: map[string]editorGeneralOverrides{},
	}
}

func clonePythonDocstringsSettings(s pythonDocstringsSettings) pythonDocstringsSettings {
	s.Global = normalizePythonDocstringsPreferences(s.Global)
	s.Projects = maps.Clone(s.Projects)
	if s.Projects == nil {
		s.Projects = make(map[string]editorGeneralOverrides)
	}
	for root, ov := range s.Projects {
		s.Projects[root] = maps.Clone(ov)
	}
	return s
}

func (w *workbench) pythonDocstringsSettingsDraft(root string) pythonDocstringsSettingsDraft {
	s := clonePythonDocstringsSettings(w.pythonDocstrings.Get())
	return pythonDocstringsSettingsDraft{Global: s.Global, Project: maps.Clone(s.Projects[root]), ProjectScope: root != ""}
}

func (d pythonDocstringsSettingsDraft) preferences() pythonDocstringsPreferences {
	if d.ProjectScope {
		return normalizePythonDocstringsPreferences(applyEditorOverrides(d.Project, d.Global))
	}
	return normalizePythonDocstringsPreferences(d.Global)
}

func (d pythonDocstringsSettingsDraft) dirty(saved pythonDocstringsSettingsDraft) bool {
	return normalizePythonDocstringsPreferences(d.Global) != normalizePythonDocstringsPreferences(saved.Global) || !d.Project.equal(saved.Project)
}

func pythonDocstringsSettingsDraftEqual(a, b pythonDocstringsSettingsDraft) bool {
	return a.ProjectScope == b.ProjectScope && !a.dirty(b)
}

func setPythonDocstringsValue[T comparable](draft *core.Signal[pythonDocstringsSettingsDraft], key string, field func(*pythonDocstringsPreferences) *T, value T) {
	draft.Update(func(d pythonDocstringsSettingsDraft) pythonDocstringsSettingsDraft {
		if d.ProjectScope {
			d.Project = updateEditorOverride(d.Project, key, *field(&d.Global), value)
		} else {
			*field(&d.Global) = value
		}
		return d
	})
}

func (w *workbench) effectivePythonDocstringsPreferences(root string) pythonDocstringsPreferences {
	s := w.pythonDocstrings.Get()
	base := normalizePythonDocstringsPreferences(s.Global)
	if ov, ok := s.Projects[root]; root != "" && ok {
		return normalizePythonDocstringsPreferences(applyEditorOverrides(ov, base))
	}
	return base
}

func (w *workbench) applyPythonDocstringsSettings(d *settingsDialog) error {
	next, saved := d.pythonDocstrings.Get(), d.savedPythonDocstrings
	if !next.dirty(saved) {
		return nil
	}
	s := clonePythonDocstringsSettings(w.pythonDocstrings.Get())
	normGlobal := normalizePythonDocstringsPreferences(next.Global)
	if normGlobal != normalizePythonDocstringsPreferences(saved.Global) {
		s.Global = normGlobal
	}
	if d.projectRoot != "" && !next.Project.equal(saved.Project) {
		if len(next.Project) == 0 {
			delete(s.Projects, d.projectRoot)
		} else {
			s.Projects[d.projectRoot] = maps.Clone(next.Project)
		}
	}
	if err := w.pythonDocstrings.Set(s); err != nil {
		return err
	}
	d.savedPythonDocstrings = w.pythonDocstringsSettingsDraft(d.projectRoot)
	d.savedPythonDocstrings.ProjectScope = next.ProjectScope
	d.pythonDocstrings.Set(d.savedPythonDocstrings)
	return nil
}

// --- Python Console Settings ---

type pythonConsolePreferences struct {
	WorkingDirectory string `json:"workingDirectory,omitempty"`
	Environment      string `json:"environment,omitempty"`
	StartingScript   string `json:"startingScript"`
	InterpreterPath  string `json:"interpreterPath,omitempty"`
}

func defaultPythonConsolePreferences() pythonConsolePreferences {
	return pythonConsolePreferences{
		StartingScript: defaultPythonConsoleStartingScript,
	}
}

func normalizePythonConsolePreferences(p pythonConsolePreferences) pythonConsolePreferences {
	p.WorkingDirectory = strings.TrimSpace(p.WorkingDirectory)
	p.InterpreterPath = cleanOptionalPath(p.InterpreterPath)
	p.Environment = strings.ReplaceAll(p.Environment, "\r\n", "\n")
	p.StartingScript = strings.ReplaceAll(p.StartingScript, "\r\n", "\n")
	return p
}

func parseEnvLines(raw string) []string {
	var pairs []string
	for line := range strings.SplitSeq(raw, "\n") {
		line = strings.TrimSuffix(line, "\r")
		name, value, ok := strings.Cut(line, "=")
		if ok && name != "" && strings.TrimSpace(name) == name && !strings.ContainsAny(name+value, "\x00") {
			pairs = append(pairs, name+"="+value)
		}
	}
	return pairs
}

type pythonConsoleSettings struct {
	Global   pythonConsolePreferences         `json:"global"`
	Projects map[string]editorGeneralOverrides `json:"projects,omitempty"`
}

type pythonConsoleSettingsDraft struct {
	Global       pythonConsolePreferences
	Project      editorGeneralOverrides
	ProjectScope bool
}

func defaultPythonConsoleSettings() pythonConsoleSettings {
	return pythonConsoleSettings{
		Global:   defaultPythonConsolePreferences(),
		Projects: map[string]editorGeneralOverrides{},
	}
}

func clonePythonConsoleSettings(s pythonConsoleSettings) pythonConsoleSettings {
	s.Global = normalizePythonConsolePreferences(s.Global)
	s.Projects = maps.Clone(s.Projects)
	if s.Projects == nil {
		s.Projects = make(map[string]editorGeneralOverrides)
	}
	for root, ov := range s.Projects {
		s.Projects[root] = maps.Clone(ov)
	}
	return s
}

func (w *workbench) pythonConsoleSettingsDraft(root string) pythonConsoleSettingsDraft {
	s := clonePythonConsoleSettings(w.pythonConsole.Get())
	return pythonConsoleSettingsDraft{Global: s.Global, Project: maps.Clone(s.Projects[root]), ProjectScope: root != ""}
}

func (d pythonConsoleSettingsDraft) preferences() pythonConsolePreferences {
	if d.ProjectScope {
		return normalizePythonConsolePreferences(applyEditorOverrides(d.Project, d.Global))
	}
	return normalizePythonConsolePreferences(d.Global)
}

func (d pythonConsoleSettingsDraft) dirty(saved pythonConsoleSettingsDraft) bool {
	return normalizePythonConsolePreferences(d.Global) != normalizePythonConsolePreferences(saved.Global) || !d.Project.equal(saved.Project)
}

func pythonConsoleSettingsDraftEqual(a, b pythonConsoleSettingsDraft) bool {
	return a.ProjectScope == b.ProjectScope && !a.dirty(b)
}

func setPythonConsoleValue[T comparable](draft *core.Signal[pythonConsoleSettingsDraft], key string, field func(*pythonConsolePreferences) *T, value T) {
	draft.Update(func(d pythonConsoleSettingsDraft) pythonConsoleSettingsDraft {
		if d.ProjectScope {
			d.Project = updateEditorOverride(d.Project, key, *field(&d.Global), value)
		} else {
			*field(&d.Global) = value
		}
		return d
	})
}

func (w *workbench) effectivePythonConsolePreferences(root string) pythonConsolePreferences {
	s := w.pythonConsole.Get()
	base := normalizePythonConsolePreferences(s.Global)
	if ov, ok := s.Projects[root]; root != "" && ok {
		return normalizePythonConsolePreferences(applyEditorOverrides(ov, base))
	}
	return base
}

func (w *workbench) applyPythonConsoleSettings(d *settingsDialog) error {
	next, saved := d.pythonConsole.Get(), d.savedPythonConsole
	if !next.dirty(saved) {
		return nil
	}
	s := clonePythonConsoleSettings(w.pythonConsole.Get())
	normGlobal := normalizePythonConsolePreferences(next.Global)
	if normGlobal != normalizePythonConsolePreferences(saved.Global) {
		s.Global = normGlobal
	}
	if d.projectRoot != "" && !next.Project.equal(saved.Project) {
		if len(next.Project) == 0 {
			delete(s.Projects, d.projectRoot)
		} else {
			s.Projects[d.projectRoot] = maps.Clone(next.Project)
		}
	}
	if err := w.pythonConsole.Set(s); err != nil {
		return err
	}
	d.savedPythonConsole = w.pythonConsoleSettingsDraft(d.projectRoot)
	d.savedPythonConsole.ProjectScope = next.ProjectScope
	d.pythonConsole.Set(d.savedPythonConsole)
	return nil
}

// --- Shared Responsive Layout Helpers for Python Settings Pages ---

func pythonFormRow(cx *core.Scope, narrow *core.Signal[bool], label func() string, control core.Node) core.Node {
	return core.View{
		Style: core.Style{Width: core.Pct(100), MaxWidth: core.Pct(100), MinWidth: core.Pt(0)},
		StyleFunc: func() core.Style {
			if narrow.Get() {
				return core.Style{Direction: core.Column, AlignItems: core.AlignStretch, Gap: 4}
			}
			return row.Merge(core.Style{Gap: 10, AlignItems: core.AlignCenter})
		},
		Children: []core.Node{
			core.View{
				StyleFunc: func() core.Style {
					if narrow.Get() {
						return core.Style{MinWidth: core.Pt(0), MaxWidth: core.Pct(100)}
					}
					return core.Style{Width: core.Pt(148), FlexShrink: core.NoShrink}
				},
				Children: []core.Node{settingsLabel(cx, settingsLabelWithColon(cx, label))},
			},
			core.View{
				Style:    core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), MaxWidth: core.Pct(100)},
				Children: []core.Node{control},
			},
		},
	}
}

func pythonSettingsInput(cx *core.Scope, id string, label, placeholder func() string, value func() string, onChange func(string), disabled func() bool) core.Node {
	return core.Input{
		TestID:          id,
		LabelFunc:       label,
		PlaceholderFunc: placeholder,
		Value:           value,
		OnChange:        onChange,
		Disabled:        disabled,
		NoAutoCorrect:   true,
		Style:           core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), MaxWidth: core.Pct(100), Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
		StyleFunc:       func() core.Style { return settingsFieldStyle(cx) },
	}
}

func pythonToolSourceValues() []string {
	return []string{pythonToolSourceAuto, pythonToolSourceManaged, pythonToolSourceProjectEnv, pythonToolSourceCustom}
}

func pythonToolSourceLabels(tr locales.Messages) []func() string {
	return []func() string{
		tr.SettingsPythonToolSourceAuto,
		tr.SettingsPythonToolSourceManaged,
		tr.SettingsPythonToolSourceProjectEnv,
		tr.SettingsPythonToolSourceCustom,
	}
}

// --- Settings › Languages & Frameworks › Python › Ruff ---

func (w *workbench) pythonRuffSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	narrow := core.NewSignal(cx, false)
	read := func() pythonRuffPreferences { return d.pythonRuff.Get().preferences() }
	disabled := func() bool { return !read().Enabled }

	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.python.ruff",
			func() bool { return d.pythonRuff.Get().ProjectScope },
			func(project bool) {
				d.pythonRuff.Update(func(draft pythonRuffSettingsDraft) pythonRuffSettingsDraft {
					draft.ProjectScope = project
					return draft
				})
			})
	}

	sourceValues := pythonToolSourceValues()
	sourcePicker := w.welcomeSelect(cx, welcomePicker{
		id:       "settings.python.ruff.source",
		label:    tr.SettingsPythonRuffSource,
		minWidth: 180,
		disabled: disabled,
		options:  pythonToolSourceLabels(tr),
		selected: func() int { return max(0, slicesIndex(sourceValues, read().Source)) },
		choose: func(idx int) {
			setPythonRuffValue(d.pythonRuff, "source", func(p *pythonRuffPreferences) *string { return &p.Source }, sourceValues[idx])
		},
	})

	exeDisabled := func() bool { return disabled() || read().Source != pythonToolSourceCustom }
	exeField := core.View{
		Style: row.Merge(core.Style{Gap: 6, Width: core.Pct(100), MinWidth: core.Pt(0), MaxWidth: core.Pct(100)}),
		Children: []core.Node{
			pythonSettingsInput(cx, "settings.python.ruff.executable", tr.SettingsPythonRuffExecutable, nil,
				func() string { return read().ExecutablePath },
				func(v string) {
					setPythonRuffValue(d.pythonRuff, "executablePath", func(p *pythonRuffPreferences) *string { return &p.ExecutablePath }, v)
				}, exeDisabled),
			ui.Button{
				TestID:   "settings.python.ruff.executable.browse",
				TextFunc: tr.SettingsPythonBrowse,
				Variant:  ui.ButtonOutline,
				Disabled: exeDisabled,
				OnPress: func() {
					cx.PickFiles(core.PickFilesOptions{Title: tr.SettingsPythonRuffExecutableTitle(), Multiple: false}, func(files []core.File, err error) {
						if err == nil && len(files) == 1 {
							setPythonRuffValue(d.pythonRuff, "executablePath", func(p *pythonRuffPreferences) *string { return &p.ExecutablePath }, files[0].Path)
						}
					})
				},
			},
		},
	}

	cfgField := core.View{
		Style: row.Merge(core.Style{Gap: 6, Width: core.Pct(100), MinWidth: core.Pt(0), MaxWidth: core.Pct(100)}),
		Children: []core.Node{
			pythonSettingsInput(cx, "settings.python.ruff.config", tr.SettingsPythonRuffConfigFile, tr.SettingsPythonRuffConfigFilePlaceholder,
				func() string { return read().ConfigPath },
				func(v string) {
					setPythonRuffValue(d.pythonRuff, "configPath", func(p *pythonRuffPreferences) *string { return &p.ConfigPath }, v)
				}, disabled),
			ui.Button{
				TestID:   "settings.python.ruff.config.browse",
				TextFunc: tr.SettingsPythonBrowse,
				Variant:  ui.ButtonOutline,
				Disabled: disabled,
				OnPress: func() {
					cx.PickFiles(core.PickFilesOptions{Title: tr.SettingsPythonRuffConfigFileTitle(), Types: []string{".toml"}, Multiple: false}, func(files []core.File, err error) {
						if err == nil && len(files) == 1 {
							setPythonRuffValue(d.pythonRuff, "configPath", func(p *pythonRuffPreferences) *string { return &p.ConfigPath }, files[0].Path)
						}
					})
				},
			},
		},
	}

	depCheck := func(id, key string, label func() string, field func(*pythonRuffPreferences) *bool) core.Node {
		return settingsDependentCheckbox(cx, settingsCheckbox(cx, "settings.python.ruff."+id, label,
			func() bool { p := read(); return *field(&p) },
			func(v bool) { setPythonRuffValue(d.pythonRuff, key, field, v) }), disabled)
	}

	body := core.View{
		Style: core.Style{Direction: core.Column, Gap: 10, Width: core.Pct(100), MinWidth: core.Pt(0)},
		OnLayout: func(b core.Bounds) {
			narrow.Set(b.Size.Width > 0 && b.Size.Width < 540)
		},
		Children: []core.Node{
			settingsCheckbox(cx, "settings.python.ruff.enabled", tr.SettingsPythonRuffEnable,
				func() bool { return read().Enabled },
				func(v bool) { setPythonRuffValue(d.pythonRuff, "enabled", func(p *pythonRuffPreferences) *bool { return &p.Enabled }, v) }),
			pythonFormRow(cx, narrow, tr.SettingsPythonRuffSource, sourcePicker),
			pythonFormRow(cx, narrow, tr.SettingsPythonRuffExecutable, exeField),
			pythonFormRow(cx, narrow, tr.SettingsPythonRuffConfigFile, cfgField),
			settingsSectionTitle(cx, tr.SettingsPythonRuffActionsSection),
			depCheck("lint", "lint", tr.SettingsPythonRuffLint, func(p *pythonRuffPreferences) *bool { return &p.Lint }),
			depCheck("format", "format", tr.SettingsPythonRuffFormat, func(p *pythonRuffPreferences) *bool { return &p.Format }),
			depCheck("organizeImports", "organizeImports", tr.SettingsPythonRuffOrganizeImports, func(p *pythonRuffPreferences) *bool { return &p.OrganizeImports }),
			depCheck("fixOnSave", "fixOnSave", tr.SettingsPythonRuffFixOnSave, func(p *pythonRuffPreferences) *bool { return &p.FixOnSave }),
			core.Text{
				ContentFunc: tr.SettingsPythonRuffHint,
				Style:       core.Style{FontSize: labelSize, MaxWidth: core.Pct(100), MinWidth: core.Pt(0)},
				StyleFunc:   ui.Colored(role(cx, "textMuted")),
			},
		},
	}

	return settingsPageWithHeader("settings.pythonRuff",
		settingsBreadcrumbWithActions(cx, scope, tr.LanguagesFrameworks, tr.SettingsPython, tr.SettingsPythonRuff),
		body)
}

// --- Settings › Languages & Frameworks › Python › Black ---

func (w *workbench) pythonBlackSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	narrow := core.NewSignal(cx, false)
	read := func() pythonBlackPreferences { return d.pythonBlack.Get().preferences() }
	disabled := func() bool { return !read().Enabled }

	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.python.black",
			func() bool { return d.pythonBlack.Get().ProjectScope },
			func(project bool) {
				d.pythonBlack.Update(func(draft pythonBlackSettingsDraft) pythonBlackSettingsDraft {
					draft.ProjectScope = project
					return draft
				})
			})
	}

	sourceValues := pythonToolSourceValues()
	sourcePicker := w.welcomeSelect(cx, welcomePicker{
		id:       "settings.python.black.source",
		label:    tr.SettingsPythonBlackSource,
		minWidth: 180,
		disabled: disabled,
		options:  pythonToolSourceLabels(tr),
		selected: func() int { return max(0, slicesIndex(sourceValues, read().Source)) },
		choose: func(idx int) {
			setPythonBlackValue(d.pythonBlack, "source", func(p *pythonBlackPreferences) *string { return &p.Source }, sourceValues[idx])
		},
	})

	exeDisabled := func() bool { return disabled() || read().Source != pythonToolSourceCustom }
	exeField := core.View{
		Style: row.Merge(core.Style{Gap: 6, Width: core.Pct(100), MinWidth: core.Pt(0), MaxWidth: core.Pct(100)}),
		Children: []core.Node{
			pythonSettingsInput(cx, "settings.python.black.executable", tr.SettingsPythonBlackExecutable, nil,
				func() string { return read().ExecutablePath },
				func(v string) {
					setPythonBlackValue(d.pythonBlack, "executablePath", func(p *pythonBlackPreferences) *string { return &p.ExecutablePath }, v)
				}, exeDisabled),
			ui.Button{
				TestID:   "settings.python.black.executable.browse",
				TextFunc: tr.SettingsPythonBrowse,
				Variant:  ui.ButtonOutline,
				Disabled: exeDisabled,
				OnPress: func() {
					cx.PickFiles(core.PickFilesOptions{Title: tr.SettingsPythonBlackExecutableTitle(), Multiple: false}, func(files []core.File, err error) {
						if err == nil && len(files) == 1 {
							setPythonBlackValue(d.pythonBlack, "executablePath", func(p *pythonBlackPreferences) *string { return &p.ExecutablePath }, files[0].Path)
						}
					})
				},
			},
		},
	}

	lineLengthInput := settingsInteger(cx, "settings.python.black.lineLength", tr.SettingsPythonBlackLineLength, 1, 1000,
		func() int { return read().LineLength },
		func(v int) {
			setPythonBlackValue(d.pythonBlack, "lineLength", func(p *pythonBlackPreferences) *int { return &p.LineLength }, v)
		}, disabled)

	extraArgsInput := pythonSettingsInput(cx, "settings.python.black.extraArgs", tr.SettingsPythonBlackExtraArgs, tr.SettingsPythonBlackExtraArgsPlaceholder,
		func() string { return read().ExtraArgs },
		func(v string) {
			setPythonBlackValue(d.pythonBlack, "extraArgs", func(p *pythonBlackPreferences) *string { return &p.ExtraArgs }, v)
		}, disabled)

	depCheck := func(id, key string, label func() string, field func(*pythonBlackPreferences) *bool) core.Node {
		return settingsDependentCheckbox(cx, settingsCheckbox(cx, "settings.python.black."+id, label,
			func() bool { p := read(); return *field(&p) },
			func(v bool) { setPythonBlackValue(d.pythonBlack, key, field, v) }), disabled)
	}

	body := core.View{
		Style: core.Style{Direction: core.Column, Gap: 10, Width: core.Pct(100), MinWidth: core.Pt(0)},
		OnLayout: func(b core.Bounds) {
			narrow.Set(b.Size.Width > 0 && b.Size.Width < 540)
		},
		Children: []core.Node{
			settingsCheckbox(cx, "settings.python.black.enabled", tr.SettingsPythonBlackEnable,
				func() bool { return read().Enabled },
				func(v bool) { setPythonBlackValue(d.pythonBlack, "enabled", func(p *pythonBlackPreferences) *bool { return &p.Enabled }, v) }),
			pythonFormRow(cx, narrow, tr.SettingsPythonBlackSource, sourcePicker),
			pythonFormRow(cx, narrow, tr.SettingsPythonBlackExecutable, exeField),
			pythonFormRow(cx, narrow, tr.SettingsPythonBlackLineLength, lineLengthInput),
			pythonFormRow(cx, narrow, tr.SettingsPythonBlackExtraArgs, extraArgsInput),
			settingsSectionTitle(cx, tr.SettingsPythonBlackExecutionSection),
			depCheck("useOnReformat", "useOnReformat", tr.SettingsPythonBlackUseOnReformat, func(p *pythonBlackPreferences) *bool { return &p.UseOnReformat }),
			depCheck("useOnSave", "useOnSave", tr.SettingsPythonBlackUseOnSave, func(p *pythonBlackPreferences) *bool { return &p.UseOnSave }),
			core.Text{
				ContentFunc: tr.SettingsPythonBlackHint,
				Style:       core.Style{FontSize: labelSize, MaxWidth: core.Pct(100), MinWidth: core.Pt(0)},
				StyleFunc:   ui.Colored(role(cx, "textMuted")),
			},
		},
	}

	return settingsPageWithHeader("settings.pythonBlack",
		settingsBreadcrumbWithActions(cx, scope, tr.LanguagesFrameworks, tr.SettingsPython, tr.SettingsPythonBlack),
		body)
}

// --- Settings › Languages & Frameworks › Python › Docstrings ---

func (w *workbench) pythonDocstringsSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	narrow := core.NewSignal(cx, false)
	read := func() pythonDocstringsPreferences { return d.pythonDocstrings.Get().preferences() }

	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.python.docstrings",
			func() bool { return d.pythonDocstrings.Get().ProjectScope },
			func(project bool) {
				d.pythonDocstrings.Update(func(draft pythonDocstringsSettingsDraft) pythonDocstringsSettingsDraft {
					draft.ProjectScope = project
					return draft
				})
			})
	}

	formats := workspace.AllPythonDocstringFormats
	formatLabels := []func() string{
		tr.SettingsPythonDocstringsPlain,
		tr.SettingsPythonDocstringsReST,
		tr.SettingsPythonDocstringsGoogle,
		tr.SettingsPythonDocstringsNumPy,
		tr.SettingsPythonDocstringsEpytext,
	}
	formatPicker := w.welcomeSelect(cx, welcomePicker{
		id:       "settings.python.docstrings.format",
		label:    tr.SettingsPythonDocstringsFormat,
		minWidth: 180,
		options:  formatLabels,
		selected: func() int {
			cur := read().Format
			for i, f := range formats {
				if f == cur {
					return i
				}
			}
			return 1
		},
		choose: func(idx int) {
			setPythonDocstringsValue(d.pythonDocstrings, "format", func(p *pythonDocstringsPreferences) *workspace.PythonDocstringFormat { return &p.Format }, formats[idx])
		},
	})

	sampleInfo := workspace.PythonDeclarationInfo{
		Name: "compute",
		Params: []workspace.PythonParam{
			{Name: "value", Type: "int"},
			{Name: "scale"},
		},
		ReturnType:     "float",
		HasReturnValue: true,
		Raises:         []string{"ValueError"},
	}

	previewBox := core.View{
		TestID: "settings.python.docstrings.preview",
		Style:  core.Style{Width: core.Pct(100), MaxWidth: core.Pct(100), MinWidth: core.Pt(0), Padding: core.All(10), BorderWidth: 1, CornerRadius: 6},
		StyleFunc: func() core.Style {
			return core.Style{Background: role(cx, "field")(), BorderColor: role(cx, "fieldBorder")()}
		},
		Children: []core.Node{
			core.Text{
				ContentFunc: func() string {
					prefs := read()
					stub, _ := workspace.FormatPythonDocstring(sampleInfo, "    ", `"""`, prefs.options())
					return "def compute(value: int, scale) -> float:\n" + stub
				},
				Style:     core.Style{FontFamily: codeFont, FontSize: labelSize, MaxWidth: core.Pct(100)},
				StyleFunc: ui.Colored(role(cx, "strong")),
			},
		},
	}

	body := core.View{
		Style: core.Style{Direction: core.Column, Gap: 10, Width: core.Pct(100), MinWidth: core.Pt(0)},
		OnLayout: func(b core.Bounds) {
			narrow.Set(b.Size.Width > 0 && b.Size.Width < 540)
		},
		Children: []core.Node{
			pythonFormRow(cx, narrow, tr.SettingsPythonDocstringsFormat, formatPicker),
			settingsCheckboxHint(cx,
				settingsCheckbox(cx, "settings.python.docstrings.insertTypes", tr.SettingsPythonDocstringsInsertTypePlaceholders,
					func() bool { return read().InsertTypePlaceholders },
					func(v bool) {
						setPythonDocstringsValue(d.pythonDocstrings, "insertTypePlaceholders", func(p *pythonDocstringsPreferences) *bool { return &p.InsertTypePlaceholders }, v)
					}),
				tr.SettingsPythonDocstringsInsertTypePlaceholdersHint),
			settingsCheckboxHint(cx,
				settingsCheckbox(cx, "settings.python.docstrings.analyze", tr.SettingsPythonDocstringsAnalyze,
					func() bool { return read().AnalyzeDocstrings },
					func(v bool) {
						setPythonDocstringsValue(d.pythonDocstrings, "analyzeDocstrings", func(p *pythonDocstringsPreferences) *bool { return &p.AnalyzeDocstrings }, v)
					}),
				tr.SettingsPythonDocstringsAnalyzeHint),
			settingsSectionTitle(cx, tr.SettingsPythonDocstringsPreview),
			previewBox,
		},
	}

	return settingsPageWithHeader("settings.pythonDocstrings",
		settingsBreadcrumbWithActions(cx, scope, tr.LanguagesFrameworks, tr.SettingsPython, tr.SettingsPythonDocstrings),
		body)
}

// --- Settings › Languages & Frameworks › Python › Console ---

func (w *workbench) pythonConsoleSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	narrow := core.NewSignal(cx, false)
	read := func() pythonConsolePreferences { return d.pythonConsole.Get().preferences() }

	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.python.console",
			func() bool { return d.pythonConsole.Get().ProjectScope },
			func(project bool) {
				d.pythonConsole.Update(func(draft pythonConsoleSettingsDraft) pythonConsoleSettingsDraft {
					draft.ProjectScope = project
					return draft
				})
			})
	}

	workDirField := core.View{
		Style: row.Merge(core.Style{Gap: 6, Width: core.Pct(100), MinWidth: core.Pt(0), MaxWidth: core.Pct(100)}),
		Children: []core.Node{
			pythonSettingsInput(cx, "settings.python.console.workingDir", tr.SettingsPythonConsoleWorkingDir, tr.SettingsPythonConsoleWorkingDirPlaceholder,
				func() string { return read().WorkingDirectory },
				func(v string) {
					setPythonConsoleValue(d.pythonConsole, "workingDirectory", func(p *pythonConsolePreferences) *string { return &p.WorkingDirectory }, v)
				}, nil),
			ui.Button{
				TestID:   "settings.python.console.workingDir.browse",
				TextFunc: tr.SettingsPythonBrowse,
				Variant:  ui.ButtonOutline,
				OnPress: func() {
					startDir := read().WorkingDirectory
					if startDir == "" {
						startDir = d.projectRoot
					}
					cx.PickDirectories(core.PickDirectoriesOptions{Title: tr.SettingsPythonConsoleWorkingDirTitle(), Start: startDir}, func(dirs []core.Directory, err error) {
						if err == nil && len(dirs) == 1 {
							setPythonConsoleValue(d.pythonConsole, "workingDirectory", func(p *pythonConsolePreferences) *string { return &p.WorkingDirectory }, dirs[0].Path)
						}
					})
				},
			},
		},
	}

	envInput := core.Input{
		TestID:        "settings.python.console.environment",
		LabelFunc:     tr.SettingsPythonConsoleEnvironment,
		Placeholder:   "NAME=value",
		Multiline:     true,
		NoAutoCorrect: true,
		Value:         func() string { return read().Environment },
		OnChange: func(v string) {
			setPythonConsoleValue(d.pythonConsole, "environment", func(p *pythonConsolePreferences) *string { return &p.Environment }, v)
		},
		Style:     core.Style{Width: core.Pct(100), MaxWidth: core.Pct(100), MinWidth: core.Pt(0), MinHeight: core.Pt(72), Padding: core.All(8), CornerRadius: 4, BorderWidth: 1, FontFamily: codeFont},
		StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
	}

	scriptInput := core.Input{
		TestID:        "settings.python.console.startingScript",
		LabelFunc:     tr.SettingsPythonConsoleStartingScript,
		Multiline:     true,
		NoAutoCorrect: true,
		Value:         func() string { return read().StartingScript },
		OnChange: func(v string) {
			setPythonConsoleValue(d.pythonConsole, "startingScript", func(p *pythonConsolePreferences) *string { return &p.StartingScript }, v)
		},
		Style:     core.Style{Width: core.Pct(100), MaxWidth: core.Pct(100), MinWidth: core.Pt(0), MinHeight: core.Pt(84), Padding: core.All(8), CornerRadius: 4, BorderWidth: 1, FontFamily: codeFont},
		StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
	}

	interpField := core.View{
		Style: row.Merge(core.Style{Gap: 6, Width: core.Pct(100), MinWidth: core.Pt(0), MaxWidth: core.Pct(100)}),
		Children: []core.Node{
			pythonSettingsInput(cx, "settings.python.console.interpreter", tr.SettingsPythonConsoleInterpreter, tr.SettingsPythonConsoleInterpreterProject,
				func() string { return read().InterpreterPath },
				func(v string) {
					setPythonConsoleValue(d.pythonConsole, "interpreterPath", func(p *pythonConsolePreferences) *string { return &p.InterpreterPath }, v)
				}, nil),
			ui.Button{
				TestID:   "settings.python.console.interpreter.browse",
				TextFunc: tr.SettingsPythonBrowse,
				Variant:  ui.ButtonOutline,
				OnPress: func() {
					cx.PickFiles(core.PickFilesOptions{Title: tr.SettingsPythonInterpretersSelectPathTitle(), Multiple: false}, func(files []core.File, err error) {
						if err == nil && len(files) == 1 {
							setPythonConsoleValue(d.pythonConsole, "interpreterPath", func(p *pythonConsolePreferences) *string { return &p.InterpreterPath }, files[0].Path)
						}
					})
				},
			},
		},
	}

	body := core.View{
		Style: core.Style{Direction: core.Column, Gap: 10, Width: core.Pct(100), MinWidth: core.Pt(0)},
		OnLayout: func(b core.Bounds) {
			narrow.Set(b.Size.Width > 0 && b.Size.Width < 540)
		},
		Children: []core.Node{
			pythonFormRow(cx, narrow, tr.SettingsPythonConsoleWorkingDir, workDirField),
			pythonFormRow(cx, narrow, tr.SettingsPythonConsoleEnvironment, envInput),
			pythonFormRow(cx, narrow, tr.SettingsPythonConsoleStartingScript, scriptInput),
			pythonFormRow(cx, narrow, tr.SettingsPythonConsoleInterpreter, interpField),
			core.Text{
				ContentFunc: tr.SettingsPythonConsoleHint,
				Style:       core.Style{FontSize: labelSize, MaxWidth: core.Pct(100), MinWidth: core.Pt(0)},
				StyleFunc:   ui.Colored(role(cx, "textMuted")),
			},
		},
	}

	return settingsPageWithHeader("settings.pythonConsole",
		settingsBreadcrumbWithActions(cx, scope, tr.LanguagesFrameworks, tr.SettingsPython, tr.SettingsPythonConsole),
		body)
}

// --- Search Terms (EN + ZH-Hans) ---

func pythonRuffSearchTerms(tr, en locales.Messages) []string {
	return []string{
		tr.SettingsPythonRuff(), en.SettingsPythonRuff(),
		tr.SettingsPythonRuffEnable(), en.SettingsPythonRuffEnable(),
		tr.SettingsPythonRuffSource(), en.SettingsPythonRuffSource(),
		tr.SettingsPythonRuffExecutable(), en.SettingsPythonRuffExecutable(),
		tr.SettingsPythonRuffConfigFile(), en.SettingsPythonRuffConfigFile(),
		tr.SettingsPythonRuffLint(), en.SettingsPythonRuffLint(),
		tr.SettingsPythonRuffFormat(), en.SettingsPythonRuffFormat(),
		tr.SettingsPythonRuffOrganizeImports(), en.SettingsPythonRuffOrganizeImports(),
		tr.SettingsPythonRuffFixOnSave(), en.SettingsPythonRuffFixOnSave(),
		"python", "ruff", "formatter", "linter", "ruff.toml", "pyproject.toml",
	}
}

func pythonBlackSearchTerms(tr, en locales.Messages) []string {
	return []string{
		tr.SettingsPythonBlack(), en.SettingsPythonBlack(),
		tr.SettingsPythonBlackEnable(), en.SettingsPythonBlackEnable(),
		tr.SettingsPythonBlackSource(), en.SettingsPythonBlackSource(),
		tr.SettingsPythonBlackExecutable(), en.SettingsPythonBlackExecutable(),
		tr.SettingsPythonBlackLineLength(), en.SettingsPythonBlackLineLength(),
		tr.SettingsPythonBlackExtraArgs(), en.SettingsPythonBlackExtraArgs(),
		tr.SettingsPythonBlackUseOnReformat(), en.SettingsPythonBlackUseOnReformat(),
		tr.SettingsPythonBlackUseOnSave(), en.SettingsPythonBlackUseOnSave(),
		"python", "black", "formatter", "line length", "pyproject.toml",
	}
}

func pythonDocstringsSearchTerms(tr, en locales.Messages) []string {
	return []string{
		tr.SettingsPythonDocstrings(), en.SettingsPythonDocstrings(),
		tr.SettingsPythonDocstringsFormat(), en.SettingsPythonDocstringsFormat(),
		tr.SettingsPythonDocstringsPlain(), en.SettingsPythonDocstringsPlain(),
		tr.SettingsPythonDocstringsReST(), en.SettingsPythonDocstringsReST(),
		tr.SettingsPythonDocstringsGoogle(), en.SettingsPythonDocstringsGoogle(),
		tr.SettingsPythonDocstringsNumPy(), en.SettingsPythonDocstringsNumPy(),
		tr.SettingsPythonDocstringsEpytext(), en.SettingsPythonDocstringsEpytext(),
		tr.SettingsPythonDocstringsInsertTypePlaceholders(), en.SettingsPythonDocstringsInsertTypePlaceholders(),
		tr.SettingsPythonDocstringsAnalyze(), en.SettingsPythonDocstringsAnalyze(),
		"python", "docstring", "docstrings", "restructuredtext", "google", "numpy", "epytext", "stub",
	}
}

func pythonConsoleSearchTerms(tr, en locales.Messages) []string {
	return []string{
		tr.SettingsPythonConsole(), en.SettingsPythonConsole(),
		tr.SettingsPythonConsoleWorkingDir(), en.SettingsPythonConsoleWorkingDir(),
		tr.SettingsPythonConsoleEnvironment(), en.SettingsPythonConsoleEnvironment(),
		tr.SettingsPythonConsoleStartingScript(), en.SettingsPythonConsoleStartingScript(),
		tr.SettingsPythonConsoleInterpreter(), en.SettingsPythonConsoleInterpreter(),
		"python", "console", "repl", "interactive", "starting script", "sys.version",
	}
}
