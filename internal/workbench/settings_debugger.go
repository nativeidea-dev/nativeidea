package workbench

import (
	"encoding/json"
	"maps"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	debuggerHotSwapAlways = "always"
	debuggerHotSwapAsk    = "ask"
	debuggerHotSwapNever  = "never"

	defaultBuiltInServerPort = 63342
	minBuiltInServerPort     = 1024
	maxBuiltInServerPort     = 65535
)

type debuggerGeneralPreferences struct {
	ShowOnBreakpoint       bool              `json:"showOnBreakpoint"`
	FocusAppOnBreakpoint   bool              `json:"focusAppOnBreakpoint"`
	HideOnTermination      bool              `json:"hideOnTermination"`
	HotSwapAfterCompile    string            `json:"hotSwapAfterCompile"`
	DebugServerPage        bool              `json:"debugServerPage"`
	FlutterHotReloadOnSave bool              `json:"flutterHotReloadOnSave"`
	BreakpointsAnyFile     bool              `json:"breakpointsAnyFile"`
	RunToCursorInlay       bool              `json:"runToCursorInlay"`
	BuiltInServerPort      int               `json:"builtInServerPort"`
	GDBExecutable          string            `json:"gdbExecutable,omitempty"`
	LLDBDAPExecutable      string            `json:"lldbDapExecutable,omitempty"`
	CustomPaths            map[string]string `json:"customPaths,omitempty"`
	Disabled               map[string]bool   `json:"disabled,omitempty"`
	PinnedVersions         map[string]string `json:"pinnedVersions,omitempty"`
}

// UnmarshalJSON initializes defaults before decoding so persisted settings
// from older versions inherit the current defaults for newly added fields.
func (p *debuggerGeneralPreferences) UnmarshalJSON(data []byte) error {
	type alias debuggerGeneralPreferences
	decoded := alias(defaultDebuggerGeneralPreferences())
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*p = normalizeDebuggerGeneralPreferences(debuggerGeneralPreferences(decoded))
	return nil
}

type debuggerGeneralSettings struct {
	Global   debuggerGeneralPreferences            `json:"global"`
	Projects map[string]debuggerGeneralPreferences `json:"projects,omitempty"`
}

type debuggerGeneralSettingsDraft struct {
	Global          debuggerGeneralPreferences
	Project         debuggerGeneralPreferences
	ProjectScope    bool
	ProjectOverride bool
}

func defaultDebuggerGeneralPreferences() debuggerGeneralPreferences {
	return debuggerGeneralPreferences{
		ShowOnBreakpoint:       true,
		HotSwapAfterCompile:    debuggerHotSwapAsk,
		FlutterHotReloadOnSave: true,
		RunToCursorInlay:       true,
		BuiltInServerPort:      defaultBuiltInServerPort,
		CustomPaths:            map[string]string{},
	}
}

func normalizeDebuggerHotSwap(policy string) string {
	switch strings.ToLower(strings.TrimSpace(policy)) {
	case debuggerHotSwapAlways:
		return debuggerHotSwapAlways
	case debuggerHotSwapNever:
		return debuggerHotSwapNever
	default:
		return debuggerHotSwapAsk
	}
}

func normalizeDebuggerBuiltInServerPort(port int) int {
	if port < minBuiltInServerPort || port > maxBuiltInServerPort {
		return defaultBuiltInServerPort
	}
	return port
}

func normalizeDebuggerGeneralPreferences(p debuggerGeneralPreferences) debuggerGeneralPreferences {
	return normalizeDebuggerGeneralPreferencesForToolsDir(p, "")
}

func normalizeDebuggerGeneralPreferencesForToolsDir(p debuggerGeneralPreferences, managedToolsDir string) debuggerGeneralPreferences {
	p.HotSwapAfterCompile = normalizeDebuggerHotSwap(p.HotSwapAfterCompile)
	p.BuiltInServerPort = normalizeDebuggerBuiltInServerPort(p.BuiltInServerPort)
	p.GDBExecutable = strings.TrimSpace(p.GDBExecutable)
	if toolchain.IsThirdPartyIDEToolPath(p.GDBExecutable, managedToolsDir) {
		p.GDBExecutable = ""
	}
	p.LLDBDAPExecutable = strings.TrimSpace(p.LLDBDAPExecutable)
	if toolchain.IsThirdPartyIDEToolPath(p.LLDBDAPExecutable, managedToolsDir) {
		p.LLDBDAPExecutable = ""
	}
	cleaned := make(map[string]string, len(p.CustomPaths))
	for k, v := range p.CustomPaths {
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k != "" && v != "" && !toolchain.IsThirdPartyIDEToolPath(v, managedToolsDir) {
			cleaned[k] = v
		}
	}
	p.CustomPaths = cleaned
	if len(p.Disabled) > 0 {
		disabled := make(map[string]bool, len(p.Disabled))
		for k, v := range p.Disabled {
			if k = strings.TrimSpace(k); k != "" && v {
				disabled[k] = true
			}
		}
		if len(disabled) > 0 {
			p.Disabled = disabled
		} else {
			p.Disabled = nil
		}
	} else {
		p.Disabled = nil
	}
	if len(p.PinnedVersions) > 0 {
		pinned := make(map[string]string, len(p.PinnedVersions))
		for k, v := range p.PinnedVersions {
			k = strings.TrimSpace(k)
			v = strings.TrimSpace(v)
			if k != "" && v != "" {
				pinned[k] = v
			}
		}
		if len(pinned) > 0 {
			p.PinnedVersions = pinned
		} else {
			p.PinnedVersions = nil
		}
	} else {
		p.PinnedVersions = nil
	}
	return p
}

func defaultDebuggerGeneralSettings() debuggerGeneralSettings {
	return debuggerGeneralSettings{
		Global:   defaultDebuggerGeneralPreferences(),
		Projects: map[string]debuggerGeneralPreferences{},
	}
}

func cloneDebuggerGeneralPreferences(p debuggerGeneralPreferences) debuggerGeneralPreferences {
	return normalizeDebuggerGeneralPreferences(p)
}

func equalDebuggerGeneralPreferences(a, b debuggerGeneralPreferences) bool {
	a = normalizeDebuggerGeneralPreferences(a)
	b = normalizeDebuggerGeneralPreferences(b)
	return a.ShowOnBreakpoint == b.ShowOnBreakpoint &&
		a.FocusAppOnBreakpoint == b.FocusAppOnBreakpoint &&
		a.HideOnTermination == b.HideOnTermination &&
		a.HotSwapAfterCompile == b.HotSwapAfterCompile &&
		a.DebugServerPage == b.DebugServerPage &&
		a.FlutterHotReloadOnSave == b.FlutterHotReloadOnSave &&
		a.BreakpointsAnyFile == b.BreakpointsAnyFile &&
		a.RunToCursorInlay == b.RunToCursorInlay &&
		a.BuiltInServerPort == b.BuiltInServerPort &&
		a.GDBExecutable == b.GDBExecutable &&
		a.LLDBDAPExecutable == b.LLDBDAPExecutable &&
		maps.Equal(a.CustomPaths, b.CustomPaths) &&
		maps.Equal(a.Disabled, b.Disabled) &&
		maps.Equal(a.PinnedVersions, b.PinnedVersions)
}

func cloneDebuggerGeneralSettings(settings debuggerGeneralSettings) debuggerGeneralSettings {
	settings.Global = cloneDebuggerGeneralPreferences(settings.Global)
	nextProjects := make(map[string]debuggerGeneralPreferences, len(settings.Projects))
	for root, prefs := range settings.Projects {
		nextProjects[root] = cloneDebuggerGeneralPreferences(prefs)
	}
	settings.Projects = nextProjects
	return settings
}

func cloneDebuggerGeneralSettingsDraft(d debuggerGeneralSettingsDraft) debuggerGeneralSettingsDraft {
	d.Global = cloneDebuggerGeneralPreferences(d.Global)
	d.Project = cloneDebuggerGeneralPreferences(d.Project)
	return d
}

func (d debuggerGeneralSettingsDraft) preferences() debuggerGeneralPreferences {
	if d.ProjectScope && d.ProjectOverride {
		return d.Project
	}
	return d.Global
}

func (d debuggerGeneralSettingsDraft) dirty(saved debuggerGeneralSettingsDraft) bool {
	if !equalDebuggerGeneralPreferences(d.Global, saved.Global) {
		return true
	}
	if d.ProjectOverride != saved.ProjectOverride {
		return true
	}
	return d.ProjectOverride && !equalDebuggerGeneralPreferences(d.Project, saved.Project)
}

func debuggerGeneralSettingsDraftEqual(a, b debuggerGeneralSettingsDraft) bool {
	return a.ProjectScope == b.ProjectScope && !a.dirty(b)
}

func cloneDebuggerGeneralSettingsForToolsDir(settings debuggerGeneralSettings, managedToolsDir string) debuggerGeneralSettings {
	settings.Global = normalizeDebuggerGeneralPreferencesForToolsDir(settings.Global, managedToolsDir)
	nextProjects := make(map[string]debuggerGeneralPreferences, len(settings.Projects))
	for root, prefs := range settings.Projects {
		nextProjects[root] = normalizeDebuggerGeneralPreferencesForToolsDir(prefs, managedToolsDir)
	}
	settings.Projects = nextProjects
	return settings
}

func (w *workbench) debuggerGeneralSettingsDraft(root string) debuggerGeneralSettingsDraft {
	toolsDir := w.toolchainManager().ToolsDir()
	settings := cloneDebuggerGeneralSettingsForToolsDir(w.debuggerGeneral.Get(), toolsDir)
	project, overridden := settings.Projects[root]
	if !overridden {
		project = normalizeDebuggerGeneralPreferencesForToolsDir(settings.Global, toolsDir)
	}
	return debuggerGeneralSettingsDraft{
		Global:          settings.Global,
		Project:         project,
		ProjectScope:    root != "",
		ProjectOverride: overridden,
	}
}

func (w *workbench) effectiveDebuggerGeneralPreferences(root string) debuggerGeneralPreferences {
	toolsDir := w.toolchainManager().ToolsDir()
	settings := cloneDebuggerGeneralSettingsForToolsDir(w.debuggerGeneral.Get(), toolsDir)
	if root != "" {
		if project, ok := settings.Projects[root]; ok {
			return project
		}
	}
	return settings.Global
}

func (w *workbench) currentDebuggerGeneralPreferences() debuggerGeneralPreferences {
	root := ""
	if tree := w.project.Get(); tree != nil {
		root = tree.root.Path
	}
	return w.effectiveDebuggerGeneralPreferences(root)
}

func debuggerPrefCustomPath(p debuggerGeneralPreferences, toolID string) string {
	switch toolID {
	case "gdb":
		if v := strings.TrimSpace(p.GDBExecutable); v != "" {
			return v
		}
	case "lldb-dap":
		if v := strings.TrimSpace(p.LLDBDAPExecutable); v != "" {
			return v
		}
	}
	return strings.TrimSpace(p.CustomPaths[toolID])
}

func (w *workbench) debuggerAdapterCustomPaths(root, toolID string) (globalPath, projectPath string) {
	toolsDir := w.toolchainManager().ToolsDir()
	settings := cloneDebuggerGeneralSettingsForToolsDir(w.debuggerGeneral.Get(), toolsDir)
	globalPath = debuggerPrefCustomPath(settings.Global, toolID)
	if root != "" {
		if proj, ok := settings.Projects[root]; ok {
			projectPath = debuggerPrefCustomPath(proj, toolID)
		}
	}
	return globalPath, projectPath
}

func debuggerAdapterPolicyFromSettings(settings debuggerGeneralSettings, root, adapterID, toolID string) (disabled bool, pinnedVersion, globalCustom, projectCustom string) {
	checkDisabled := func(p debuggerGeneralPreferences) bool {
		return (toolID != "" && p.Disabled[toolID]) || (adapterID != "" && p.Disabled[adapterID])
	}
	checkPinned := func(p debuggerGeneralPreferences) string {
		if toolID != "" {
			if v := strings.TrimSpace(p.PinnedVersions[toolID]); v != "" {
				return v
			}
		}
		if adapterID != "" {
			if v := strings.TrimSpace(p.PinnedVersions[adapterID]); v != "" {
				return v
			}
		}
		return ""
	}
	disabled = checkDisabled(settings.Global)
	pinnedVersion = checkPinned(settings.Global)
	globalCustom = debuggerPrefCustomPath(settings.Global, toolID)
	if root != "" {
		if proj, ok := settings.Projects[root]; ok {
			if checkDisabled(proj) {
				disabled = true
			}
			if v := checkPinned(proj); v != "" {
				pinnedVersion = v
			}
			projectCustom = debuggerPrefCustomPath(proj, toolID)
		}
	}
	return disabled, pinnedVersion, globalCustom, projectCustom
}

func (w *workbench) applyDebuggerGeneralSettings(d *settingsDialog) error {
	toolsDir := w.toolchainManager().ToolsDir()
	next := d.debuggerGeneral.Get()
	next.Global = normalizeDebuggerGeneralPreferencesForToolsDir(next.Global, toolsDir)
	next.Project = normalizeDebuggerGeneralPreferencesForToolsDir(next.Project, toolsDir)
	saved := d.savedDebuggerGeneral
	if !next.dirty(saved) {
		return nil
	}
	settings := cloneDebuggerGeneralSettingsForToolsDir(w.debuggerGeneral.Get(), toolsDir)
	if !equalDebuggerGeneralPreferences(next.Global, saved.Global) {
		settings.Global = next.Global
	}
	if d.projectRoot != "" {
		if !next.ProjectOverride || equalDebuggerGeneralPreferences(next.Project, settings.Global) {
			delete(settings.Projects, d.projectRoot)
		} else {
			settings.Projects[d.projectRoot] = next.Project
		}
	}
	if err := w.debuggerGeneral.Set(settings); err != nil {
		return err
	}
	w.debuggerRevision.Update(func(n uint64) uint64 { return n + 1 })
	committed := w.debuggerGeneralSettingsDraft(d.projectRoot)
	committed.ProjectScope = next.ProjectScope
	d.savedDebuggerGeneral = cloneDebuggerGeneralSettingsDraft(committed)
	d.debuggerGeneral.Set(cloneDebuggerGeneralSettingsDraft(committed))
	return nil
}

type managedDebuggerEntry struct {
	ToolID             string
	Name               string
	Languages          string
	LanguageIDs        []string
	Icon               icons.Name
	ManagedInstallable bool
	Keywords           []string
}

func managedDebuggerEntries() []managedDebuggerEntry {
	return []managedDebuggerEntry{
		{
			ToolID:             "dlv",
			Name:               "Delve (dlv)",
			Languages:          "Go",
			LanguageIDs:        []string{"go"},
			Icon:               icons.Go,
			ManagedInstallable: true,
			Keywords:           []string{"dlv", "delve", "go", "golang"},
		},
		{
			ToolID:             "debugpy",
			Name:               "debugpy",
			Languages:          "Python",
			LanguageIDs:        []string{"python"},
			Icon:               icons.Python,
			ManagedInstallable: true,
			Keywords:           []string{"debugpy", "python", "py"},
		},
		{
			ToolID:             "js-debug",
			Name:               "JavaScript Debugger (js-debug)",
			Languages:          "JavaScript, TypeScript, Node.js",
			LanguageIDs:        []string{"javascript", "typescript", "javascriptreact", "typescriptreact"},
			Icon:               languageIDIcon("javascript"),
			ManagedInstallable: true,
			Keywords:           []string{"js-debug", "vscode-js-debug", "javascript", "typescript", "node", "nodejs", "js", "ts"},
		},
		{
			ToolID:             "codelldb",
			Name:               "CodeLLDB (codelldb)",
			Languages:          "Rust, C / C++, Zig",
			LanguageIDs:        []string{"rust", "c", "cpp", "zig"},
			Icon:               languageIDIcon("rust"),
			ManagedInstallable: true,
			Keywords:           []string{"codelldb", "lldb", "rust", "c", "cpp", "c++", "zig"},
		},
		{
			ToolID:             "lldb-dap",
			Name:               "LLDB-DAP (lldb-dap)",
			Languages:          "Swift, C / C++, Objective-C",
			LanguageIDs:        []string{"swift", "c", "cpp", "objective-c"},
			Icon:               languageIDIcon("swift"),
			ManagedInstallable: true,
			Keywords:           []string{"lldb-dap", "lldb", "llvm", "swift", "c", "cpp", "objective-c"},
		},
		{
			ToolID:             "java-debug",
			Name:               "Java Debugger (java-debug)",
			Languages:          "Java, Kotlin",
			LanguageIDs:        []string{"java", "kotlin"},
			Icon:               icons.Java,
			ManagedInstallable: true,
			Keywords:           []string{"java-debug", "jdwp", "java", "kotlin"},
		},
		{
			ToolID:             "netcoredbg",
			Name:               "netcoredbg",
			Languages:          ".NET, C#, F#",
			LanguageIDs:        []string{"csharp", "fsharp"},
			Icon:               languageIDIcon("csharp"),
			ManagedInstallable: true,
			Keywords:           []string{"netcoredbg", "dotnet", ".net", "csharp", "c#", "fsharp", "f#"},
		},
		{
			ToolID:             "php-debug",
			Name:               "PHP Debug (Xdebug)",
			Languages:          "PHP",
			LanguageIDs:        []string{"php"},
			Icon:               languageIDIcon("php"),
			ManagedInstallable: true,
			Keywords:           []string{"php-debug", "xdebug", "php"},
		},
		{
			ToolID:             "rdbg",
			Name:               "rdbg",
			Languages:          "Ruby",
			LanguageIDs:        []string{"ruby"},
			Icon:               languageIDIcon("ruby"),
			ManagedInstallable: true,
			Keywords:           []string{"rdbg", "ruby", "rails"},
		},
	}
}

func isManagedDebuggerID(id string) bool {
	for _, entry := range managedDebuggerEntries() {
		if entry.ToolID == id {
			return true
		}
	}
	return false
}

func debuggerToolSpec(toolID string) toolchain.ToolSpec {
	if spec, ok := toolchain.LookupSpec(toolID); ok {
		return spec
	}
	return toolchain.ToolSpec{ID: toolID, Name: toolID, BinaryName: toolID}
}

func (w *workbench) debuggerSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	draft := d.debuggerGeneral

	mutatePrefs := func(fn func(*debuggerGeneralPreferences)) {
		draft.Update(func(dr debuggerGeneralSettingsDraft) debuggerGeneralSettingsDraft {
			next := cloneDebuggerGeneralSettingsDraft(dr)
			if next.ProjectScope {
				if !next.ProjectOverride {
					next.Project = cloneDebuggerGeneralPreferences(next.Global)
					next.ProjectOverride = true
				}
				fn(&next.Project)
			} else {
				fn(&next.Global)
			}
			return next
		})
	}

	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtonsWithPadding(cx, "settings.debugger", func() bool { return draft.Get().ProjectScope }, func(project bool) {
			draft.Update(func(dr debuggerGeneralSettingsDraft) debuggerGeneralSettingsDraft {
				dr.ProjectScope = project
				return dr
			})
		}, 6)
	}

	toggleRow := func(id string, label, hint func() string, read func(debuggerGeneralPreferences) bool, write func(*debuggerGeneralPreferences, bool)) core.Node {
		cb := settingsCheckbox(cx, "settings.debugger."+id, label,
			func() bool { return read(draft.Get().preferences()) },
			func(val bool) { mutatePrefs(func(p *debuggerGeneralPreferences) { write(p, val) }) })
		children := []core.Node{cb}
		if hint != nil {
			children = append(children, core.Text{
				ContentFunc: hint,
				Style:       core.Style{Margin: core.Edges{Top: 4, Left: 24}, Padding: core.Edges{Bottom: 2}, LineHeightEm: 1.4},
				StyleFunc: func() core.Style {
					return core.Style{FontSize: settingsSmallFontSize(cx), Color: role(cx, "textMuted")()}
				},
			})
		}
		return core.View{
			Style:    core.Style{MinHeight: core.Pt(26), Padding: core.Symmetric(2, 6), Margin: core.Edges{Left: -6, Right: -6}, AlignSelf: core.AlignStretch},
			Children: children,
		}
	}

	sectionTitle := func(label func() string) core.Node {
		title := settingsSectionTitle(cx, label)
		title.Style.Height = core.Pt(22)
		title.Style.Margin.Top = 18
		title.Style.Margin.Bottom = 6
		return title
	}

	fieldHint := func(hint func() string) core.Node {
		return core.Text{
			ContentFunc: hint,
			Style:       core.Style{Margin: core.Edges{Top: 4}, LineHeightEm: 1.4},
			StyleFunc: func() core.Style {
				return core.Style{FontSize: settingsSmallFontSize(cx), Color: role(cx, "textMuted")()}
			},
		}
	}

	hotSwapSelect := runConfigSelect(cx, "settings.debugger.hotSwapAfterCompile", tr.SettingsDebuggerHotSwapAfterCompile,
		func() string { return draft.Get().preferences().HotSwapAfterCompile },
		func(val string) {
			mutatePrefs(func(p *debuggerGeneralPreferences) {
				p.HotSwapAfterCompile = normalizeDebuggerHotSwap(val)
			})
		},
		runConfigOption[string]{value: debuggerHotSwapAlways, label: tr.SettingsDebuggerHotSwapAlways},
		runConfigOption[string]{value: debuggerHotSwapAsk, label: tr.SettingsDebuggerHotSwapAsk},
		runConfigOption[string]{value: debuggerHotSwapNever, label: tr.SettingsDebuggerHotSwapNever},
	)
	hotSwapRow := core.View{
		Style: core.Style{AlignSelf: core.AlignStretch, Gap: 2},
		Children: []core.Node{
			settingsSearchRow(cx, tr.SettingsDebuggerHotSwapAfterCompile, core.View{
				Style: row.Merge(core.Style{Gap: 12, AlignItems: core.AlignCenter, AlignSelf: core.AlignStretch}),
				Children: []core.Node{
					core.Text{
						SpansFunc: func() []core.Span {
							return settingsMatchSpans(cx, locales.SettingsFieldLabel(cx, tr.SettingsDebuggerHotSwapAfterCompile()))
						},
						Style: core.Style{Width: core.Pt(196), FlexShrink: core.NoShrink},
					},
					core.View{Style: core.Style{Width: core.Pt(160), FlexShrink: core.NoShrink}, Children: []core.Node{hotSwapSelect}},
				},
			}),
			fieldHint(tr.SettingsDebuggerHotSwapAfterCompileHint),
		},
	}

	portNumber := func(v int) *float64 {
		f := float64(v)
		return &f
	}
	hiddenSpin := core.Style{Display: core.DisplayNone}
	portInput := base.NumberInput{
		TestID:    "settings.debugger.builtInServerPort",
		LabelFunc: tr.SettingsDebuggerBuiltInServerPort,
		Value:     func() *float64 { return portNumber(draft.Get().preferences().BuiltInServerPort) },
		Min:       func() *float64 { return portNumber(minBuiltInServerPort) },
		Max:       func() *float64 { return portNumber(maxBuiltInServerPort) },
		Snap:      true,
		OnCommit:  true,
		Live:      true,
		OnChange: func(value *float64) {
			if value != nil {
				mutatePrefs(func(p *debuggerGeneralPreferences) {
					p.BuiltInServerPort = normalizeDebuggerBuiltInServerPort(int(*value))
				})
			}
		},
		Style:                core.Style{Width: core.Pt(88), Height: core.Pt(28), FlexShrink: core.NoShrink, Direction: core.Row, AlignItems: core.AlignStretch},
		InputStyle:           core.Style{Width: core.Pct(100), Height: core.Pt(28), MinWidth: core.Pt(64), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
		InputStyleFunc:       func() core.Style { return settingsFieldStyle(cx) },
		IncrementButtonStyle: hiddenSpin,
		DecrementButtonStyle: hiddenSpin,
	}
	builtInServerRow := core.View{
		Style: core.Style{AlignSelf: core.AlignStretch, Gap: 2},
		Children: []core.Node{
			settingsSearchRow(cx, tr.SettingsDebuggerBuiltInServerPort, core.View{
				Style: row.Merge(core.Style{Gap: 12, AlignItems: core.AlignCenter, AlignSelf: core.AlignStretch}),
				Children: []core.Node{
					core.Text{
						SpansFunc: func() []core.Span {
							return settingsMatchSpans(cx, locales.SettingsFieldLabel(cx, tr.SettingsDebuggerBuiltInServerPort()))
						},
						Style: core.Style{Width: core.Pt(196), FlexShrink: core.NoShrink},
					},
					portInput,
				},
			}),
			fieldHint(tr.SettingsDebuggerBuiltInServerPortHint),
		},
	}

	cppExecutableRow := func(inputID, browseID string, label, hint func() string, read func(debuggerGeneralPreferences) string, write func(*debuggerGeneralPreferences, string)) core.Node {
		setVal := func(val string) {
			mutatePrefs(func(p *debuggerGeneralPreferences) {
				write(p, strings.TrimSpace(val))
			})
		}
		execInput := core.Input{
			TestID:          inputID,
			LabelFunc:       label,
			PlaceholderFunc: tr.SettingsDebuggerAutoPlaceholder,
			NoAutoCorrect:   true,
			Value:           func() string { return read(draft.Get().preferences()) },
			OnChange:        setVal,
			Style: core.Style{
				FlexGrow:     1,
				FlexShrink:   core.Shrink(1),
				MinWidth:     core.Pt(160),
				Height:       core.Pt(28),
				Padding:      core.Symmetric(0, 8),
				BorderWidth:  1,
				CornerRadius: 4,
				FontFamily:   codeFont,
			},
			StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
		}
		execBrowse := base.Button{
			TestID:    browseID,
			LabelFunc: label,
			OnPress: func(core.PressEvent) {
				cx.PickFiles(core.PickFilesOptions{
					Title:    label(),
					Multiple: false,
				}, func(files []core.File, err error) {
					if err == nil && len(files) > 0 && strings.TrimSpace(files[0].Path) != "" {
						setVal(files[0].Path)
					}
				})
			},
			Style: core.Style{
				Width:          core.Pt(28),
				Height:         core.Pt(28),
				CornerRadius:   4,
				BorderWidth:    1,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				FlexShrink:     core.NoShrink,
			},
			StyleFunc: func() core.Style {
				p := cx.Palette()
				return core.Style{
					Background:  p.Surface,
					BorderColor: role(cx, "line")(),
					Hover:       &core.Style{Background: p.SurfaceHover},
				}
			},
			Children: []core.Node{icons.View(icons.OpenFolder, 14, role(cx, "secondary"))},
		}
		return core.View{
			Style: core.Style{AlignSelf: core.AlignStretch, Gap: 2, Margin: core.Edges{Bottom: 6}},
			Children: []core.Node{
				settingsSearchRow(cx, label, core.View{
					Style: row.Merge(core.Style{Gap: 8, AlignItems: core.AlignCenter, AlignSelf: core.AlignStretch}),
					Children: []core.Node{
						core.Text{
							SpansFunc: func() []core.Span { return settingsMatchSpans(cx, locales.SettingsFieldLabel(cx, label())) },
							Style:     core.Style{Width: core.Pt(196), FlexShrink: core.NoShrink},
						},
						execInput,
						execBrowse,
					},
				}),
				fieldHint(hint),
			},
		}
	}

	return core.View{
		TestID: debuggerSettingsPage,
		Style:  fill,
		Children: []core.Node{
			settingsBreadcrumbWithActionsResponsive(cx, scope, tr.SettingsBuildExecutionDeployment, tr.SettingsDebugger),
			core.Scroll{
				TestID: debuggerSettingsPage + ".scroll",
				Style:  fill,
				Children: []core.Node{
					core.View{
						Style: core.Style{
							Padding:      core.Edges{Top: 4, Left: 38, Right: 20, Bottom: 24},
							LineHeightEm: 1.4,
							AlignItems:   core.AlignStart,
						},
						Children: []core.Node{
							toggleRow("showOnBreakpoint", tr.SettingsDebuggerShowOnBreakpoint, nil,
								func(p debuggerGeneralPreferences) bool { return p.ShowOnBreakpoint },
								func(p *debuggerGeneralPreferences, v bool) { p.ShowOnBreakpoint = v }),
							toggleRow("focusAppOnBreakpoint", tr.SettingsDebuggerFocusAppOnBreakpoint, nil,
								func(p debuggerGeneralPreferences) bool { return p.FocusAppOnBreakpoint },
								func(p *debuggerGeneralPreferences, v bool) { p.FocusAppOnBreakpoint = v }),
							toggleRow("hideOnTermination", tr.SettingsDebuggerHideOnTermination, nil,
								func(p debuggerGeneralPreferences) bool { return p.HideOnTermination },
								func(p *debuggerGeneralPreferences, v bool) { p.HideOnTermination = v }),
							sectionTitle(tr.SettingsDebuggerHotSwapSection),
							hotSwapRow,
							sectionTitle(tr.SettingsDebuggerJavaScriptSection),
							toggleRow("debugServerPage", tr.SettingsDebuggerDebugServerPage, tr.SettingsDebuggerDebugServerPageHint,
								func(p debuggerGeneralPreferences) bool { return p.DebugServerPage },
								func(p *debuggerGeneralPreferences, v bool) { p.DebugServerPage = v }),
							sectionTitle(tr.SettingsDebuggerFlutterSection),
							toggleRow("flutterHotReloadOnSave", tr.SettingsDebuggerFlutterHotReloadOnSave, tr.SettingsDebuggerFlutterHotReloadOnSaveHint,
								func(p debuggerGeneralPreferences) bool { return p.FlutterHotReloadOnSave },
								func(p *debuggerGeneralPreferences, v bool) { p.FlutterHotReloadOnSave = v }),
							sectionTitle(tr.SettingsDebuggerBreakpointsSection),
							toggleRow("breakpointsAnyFile", tr.SettingsDebuggerBreakpointsAnyFile, tr.SettingsDebuggerBreakpointsAnyFileHint,
								func(p debuggerGeneralPreferences) bool { return p.BreakpointsAnyFile },
								func(p *debuggerGeneralPreferences, v bool) { p.BreakpointsAnyFile = v }),
							toggleRow("runToCursorInlay", tr.SettingsDebuggerRunToCursorInlay, nil,
								func(p debuggerGeneralPreferences) bool { return p.RunToCursorInlay },
								func(p *debuggerGeneralPreferences, v bool) { p.RunToCursorInlay = v }),
							sectionTitle(tr.SettingsDebuggerBuiltInServerSection),
							builtInServerRow,
							sectionTitle(tr.SettingsDebuggerCppSection),
							cppExecutableRow("settings.debugger.gdbExecutable", "settings.debugger.browseGdbExecutable",
								tr.SettingsDebuggerGDBExecutable, tr.SettingsDebuggerGDBExecutableHint,
								func(p debuggerGeneralPreferences) string { return p.GDBExecutable },
								func(p *debuggerGeneralPreferences, v string) { p.GDBExecutable = v }),
							cppExecutableRow("settings.debugger.lldbDapExecutable", "settings.debugger.browseLldbDapExecutable",
								tr.SettingsDebuggerLLDBDAPExecutable, tr.SettingsDebuggerLLDBDAPExecutableHint,
								func(p debuggerGeneralPreferences) string { return p.LLDBDAPExecutable },
								func(p *debuggerGeneralPreferences, v string) { p.LLDBDAPExecutable = v }),
						},
					},
				},
			},
		},
	}
}

func debuggerGeneralSearchTerms(tr locales.Messages) []string {
	en := locales.In("en")
	return []string{
		tr.SettingsDebugger(), en.SettingsDebugger(),
		tr.SettingsDebuggerShowOnBreakpoint(), en.SettingsDebuggerShowOnBreakpoint(),
		tr.SettingsDebuggerFocusAppOnBreakpoint(), en.SettingsDebuggerFocusAppOnBreakpoint(),
		tr.SettingsDebuggerHideOnTermination(), en.SettingsDebuggerHideOnTermination(),
		tr.SettingsDebuggerHotSwapSection(), en.SettingsDebuggerHotSwapSection(),
		tr.SettingsDebuggerHotSwapAfterCompile(), en.SettingsDebuggerHotSwapAfterCompile(),
		tr.SettingsDebuggerHotSwapAfterCompileHint(), en.SettingsDebuggerHotSwapAfterCompileHint(),
		tr.SettingsDebuggerHotSwapAlways(), en.SettingsDebuggerHotSwapAlways(),
		tr.SettingsDebuggerHotSwapAsk(), en.SettingsDebuggerHotSwapAsk(),
		tr.SettingsDebuggerHotSwapNever(), en.SettingsDebuggerHotSwapNever(),
		tr.SettingsDebuggerJavaScriptSection(), en.SettingsDebuggerJavaScriptSection(),
		tr.SettingsDebuggerDebugServerPage(), en.SettingsDebuggerDebugServerPage(),
		tr.SettingsDebuggerDebugServerPageHint(), en.SettingsDebuggerDebugServerPageHint(),
		tr.SettingsDebuggerFlutterSection(), en.SettingsDebuggerFlutterSection(),
		tr.SettingsDebuggerFlutterHotReloadOnSave(), en.SettingsDebuggerFlutterHotReloadOnSave(),
		tr.SettingsDebuggerFlutterHotReloadOnSaveHint(), en.SettingsDebuggerFlutterHotReloadOnSaveHint(),
		tr.SettingsDebuggerBreakpointsSection(), en.SettingsDebuggerBreakpointsSection(),
		tr.SettingsDebuggerBreakpointsAnyFile(), en.SettingsDebuggerBreakpointsAnyFile(),
		tr.SettingsDebuggerBreakpointsAnyFileHint(), en.SettingsDebuggerBreakpointsAnyFileHint(),
		tr.SettingsDebuggerRunToCursorInlay(), en.SettingsDebuggerRunToCursorInlay(),
		tr.SettingsDebuggerBuiltInServerSection(), en.SettingsDebuggerBuiltInServerSection(),
		tr.SettingsDebuggerBuiltInServerPort(), en.SettingsDebuggerBuiltInServerPort(),
		tr.SettingsDebuggerBuiltInServerPortHint(), en.SettingsDebuggerBuiltInServerPortHint(),
		tr.SettingsDebuggerCppSection(), en.SettingsDebuggerCppSection(),
		tr.SettingsDebuggerGDBExecutable(), en.SettingsDebuggerGDBExecutable(),
		tr.SettingsDebuggerGDBExecutableHint(), en.SettingsDebuggerGDBExecutableHint(),
		tr.SettingsDebuggerLLDBDAPExecutable(), en.SettingsDebuggerLLDBDAPExecutable(),
		tr.SettingsDebuggerLLDBDAPExecutableHint(), en.SettingsDebuggerLLDBDAPExecutableHint(),
		"debugger", "debug", "breakpoint", "breakpoints", "hotswap", "hot swap",
		"reload classes", "recompile", "built-in server", "port", "http", "63342",
		"vite", "next.js", "dev server", "flutter", "hot reload", "gdb", "lldb-dap",
		"调试器", "断点", "内置服务器", "端口", "热重载", "重新加载类", "开发服务器",
	}
}
