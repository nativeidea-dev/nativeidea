package workbench

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const phpSettingsPage = "languages.php"

type phpSettingsStore struct {
	Global   workspace.PHPSettings            `json:"global"`
	Projects map[string]workspace.PHPSettings `json:"projects,omitempty"`
}

type phpSettingsDraft struct {
	Global, Project               workspace.PHPSettings
	ProjectScope, ProjectOverride bool
	XdebugPortText                string
	ZendPortText                  string
	MaxConnectionsText            string
}

func clonePHPSettingsStore(store phpSettingsStore) phpSettingsStore {
	store.Global = workspace.NormalizePHPSettings(workspace.ClonePHPSettings(store.Global))
	projects := make(map[string]workspace.PHPSettings, len(store.Projects))
	for root, prefs := range store.Projects {
		projects[root] = workspace.NormalizePHPSettings(workspace.ClonePHPSettings(prefs))
	}
	store.Projects = projects
	return store
}

func (draft phpSettingsDraft) active() workspace.PHPSettings {
	if draft.ProjectScope {
		return draft.Project
	}
	return draft.Global
}

func (draft *phpSettingsDraft) syncTextFields() {
	active := draft.active()
	draft.XdebugPortText = strconv.Itoa(active.XdebugPort)
	draft.ZendPortText = strconv.Itoa(active.ZendDebuggerPort)
	draft.MaxConnectionsText = strconv.Itoa(active.MaxSimultaneousConnections)
}

func clonePHPSettingsDraft(draft phpSettingsDraft) phpSettingsDraft {
	draft.Global = workspace.ClonePHPSettings(draft.Global)
	draft.Project = workspace.ClonePHPSettings(draft.Project)
	return draft
}

func (w *workbench) phpSettingsDraft(root string) phpSettingsDraft {
	store := clonePHPSettingsStore(w.phpSettings.Get())
	project, overridden := store.Projects[root]
	if !overridden {
		project = workspace.ClonePHPSettings(store.Global)
	}
	draft := phpSettingsDraft{
		Global:          store.Global,
		Project:         project,
		ProjectScope:    root != "",
		ProjectOverride: overridden,
	}
	draft.syncTextFields()
	return draft
}

func (w *workbench) effectivePHPPreferences(root string) workspace.PHPSettings {
	store := clonePHPSettingsStore(w.phpSettings.Get())
	if prefs, ok := store.Projects[root]; root != "" && ok {
		return prefs
	}
	return store.Global
}

func (draft phpSettingsDraft) validationError(tr locales.Messages) string {
	if _, ok := parsePortText(draft.XdebugPortText); !ok {
		return tr.SettingsPHPPortInvalid()
	}
	if _, ok := parsePortText(draft.ZendPortText); !ok {
		return tr.SettingsPHPPortInvalid()
	}
	if _, ok := parseIntRange(draft.MaxConnectionsText, 1, 100); !ok {
		return tr.SettingsPHPMaxConnectionsInvalid()
	}
	return ""
}

func hasInvalidPHPDraft(d *settingsDialog) bool {
	if d == nil || d.php == nil {
		return false
	}
	draft := d.php.Get()
	_, okX := parsePortText(draft.XdebugPortText)
	_, okZ := parsePortText(draft.ZendPortText)
	_, okM := parseIntRange(draft.MaxConnectionsText, 1, 100)
	return !okX || !okZ || !okM
}

func parsePortText(s string) (int, bool) {
	return parseIntRange(s, 1, 65535)
}

func parseIntRange(s string, minVal, maxVal int) (int, bool) {
	v, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || v < minVal || v > maxVal {
		return 0, false
	}
	return v, true
}

func (draft phpSettingsDraft) dirty(saved phpSettingsDraft) bool {
	if !workspace.EqualPHPSettings(draft.Global, saved.Global) ||
		draft.ProjectOverride != saved.ProjectOverride ||
		draft.ProjectOverride && !workspace.EqualPHPSettings(draft.Project, saved.Project) {
		return true
	}
	active := draft.active()
	return strings.TrimSpace(draft.XdebugPortText) != strconv.Itoa(active.XdebugPort) ||
		strings.TrimSpace(draft.ZendPortText) != strconv.Itoa(active.ZendDebuggerPort) ||
		strings.TrimSpace(draft.MaxConnectionsText) != strconv.Itoa(active.MaxSimultaneousConnections)
}

func phpSettingsDraftEqual(a, b phpSettingsDraft) bool {
	return workspace.EqualPHPSettings(a.Global, b.Global) &&
		workspace.EqualPHPSettings(a.Project, b.Project) &&
		a.ProjectScope == b.ProjectScope &&
		a.ProjectOverride == b.ProjectOverride &&
		a.XdebugPortText == b.XdebugPortText &&
		a.ZendPortText == b.ZendPortText &&
		a.MaxConnectionsText == b.MaxConnectionsText
}

func (w *workbench) applyPHPSettings(d *settingsDialog) error {
	next, saved := d.php.Get(), d.savedPHP
	if !next.dirty(saved) {
		return nil
	}
	if hasInvalidPHPDraft(d) {
		return workspace.ValidatePHPSettings(workspace.PHPSettings{})
	}
	store := clonePHPSettingsStore(w.phpSettings.Get())
	if !workspace.EqualPHPSettings(next.Global, saved.Global) {
		store.Global = workspace.NormalizePHPSettings(workspace.ClonePHPSettings(next.Global))
	}
	if d.projectRoot != "" && (next.ProjectOverride != saved.ProjectOverride ||
		next.ProjectOverride && !workspace.EqualPHPSettings(next.Project, saved.Project)) {
		prefs := workspace.NormalizePHPSettings(workspace.ClonePHPSettings(next.Project))
		if !next.ProjectOverride || workspace.EqualPHPSettings(prefs, store.Global) {
			delete(store.Projects, d.projectRoot)
		} else {
			store.Projects[d.projectRoot] = prefs
		}
	}
	if store.Projects == nil {
		store.Projects = map[string]workspace.PHPSettings{}
	} else {
		store.Projects = maps.Clone(store.Projects)
	}
	if err := w.phpSettings.Set(store); err != nil {
		return err
	}
	scope := next.ProjectScope
	reloaded := w.phpSettingsDraft(d.projectRoot)
	reloaded.ProjectScope = scope
	reloaded.syncTextFields()
	d.savedPHP = clonePHPSettingsDraft(reloaded)
	d.php.Set(reloaded)
	w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
	return nil
}

func (w *workbench) phpSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	preferences := func() workspace.PHPSettings { return d.php.Get().active() }
	change := func(update func(*workspace.PHPSettings)) {
		d.php.Update(func(draft phpSettingsDraft) phpSettingsDraft {
			draft = clonePHPSettingsDraft(draft)
			if draft.ProjectScope {
				if !draft.ProjectOverride {
					draft.Project = workspace.ClonePHPSettings(draft.Global)
					draft.ProjectOverride = true
				}
				update(&draft.Project)
				if workspace.EqualPHPSettings(draft.Project, draft.Global) {
					draft.ProjectOverride = false
					draft.Project = workspace.ClonePHPSettings(draft.Global)
				}
				return draft
			}
			update(&draft.Global)
			if !draft.ProjectOverride {
				draft.Project = workspace.ClonePHPSettings(draft.Global)
			}
			return draft
		})
	}

	discovered := core.NewSignalFunc(cx, []workspace.PHPInterpreterCandidate(nil), func(a, b []workspace.PHPInterpreterCandidate) bool {
		return slices.Equal(a, b)
	})
	projectHints := core.NewSignal(cx, workspace.PHPProjectHints{})
	go func() {
		candidates := workspace.DiscoverPHPInterpreters("")
		var hints workspace.PHPProjectHints
		if tree := w.project.GetUntracked(); tree != nil && tree.root != nil && tree.root.Path == d.projectRoot {
			hints = tree.root.ReadPHPProjectHints()
		}
		cx.Post(func() {
			if w.settings != d {
				return
			}
			discovered.Set(candidates)
			projectHints.Set(hints)
		})
	}()

	type probeResult struct {
		text string
		bad  bool
	}
	status := core.NewSignal(cx, probeResult{})
	validating := core.NewSignal(cx, false)
	var cancelProbe context.CancelFunc
	var probeRequest uint64
	stopProbe := func() {
		probeRequest++
		if cancelProbe != nil {
			cancelProbe()
			cancelProbe = nil
		}
	}
	cx.Cleanup(stopProbe)

	interpreterPath := core.NewMemo(cx, func() string { return preferences().InterpreterPath })
	composerPath := core.NewMemo(cx, func() string { return preferences().ComposerPath })
	cx.Effect(func() {
		interpreterPath.Get()
		composerPath.Get()
		d.php.Get()
		stopProbe()
		validating.Set(false)
	})

	validate := func() {
		tree := w.project.Get()
		if tree == nil || tree.root == nil || (d.projectRoot != "" && tree.root.Path != d.projectRoot) {
			status.Set(probeResult{text: tr.RequiresProject(), bad: true})
			return
		}
		if !tree.trusted.Get() || tree.root.RequireTrust() != nil {
			status.Set(probeResult{text: tr.ProjectRestricted(), bad: true})
			return
		}
		prefs := preferences()
		ctx, finish := context.WithTimeout(cx.Context(), 10*time.Second)
		stopProbe()
		req := probeRequest
		cancelProbe = finish
		validating.Set(true)
		status.Set(probeResult{})
		folder := tree.root
		go func() {
			defer finish()
			info, err := folder.ProbePHPInterpreter(ctx, prefs.InterpreterPath, prefs.ComposerPath)
			cx.Post(func() {
				if req != probeRequest || w.settings != d {
					return
				}
				cancelProbe = nil
				validating.Set(false)
				if err != nil {
					status.Set(probeResult{text: w.reason(err), bad: true})
					return
				}
				parts := []string{tr.SettingsPHPDetectedVersion(info.Version, info.Path)}
				switch info.DebuggerKind {
				case "xdebug":
					label := "Xdebug"
					if info.DebuggerVersion != "" {
						label += " " + info.DebuggerVersion
					}
					parts = append(parts, tr.SettingsPHPDetectedDebugger(label))
				case "zend":
					label := "Zend Debugger"
					if info.DebuggerVersion != "" {
						label += " " + info.DebuggerVersion
					}
					parts = append(parts, tr.SettingsPHPDetectedDebugger(label))
				default:
					parts = append(parts, tr.SettingsPHPDetectedNoDebugger())
				}
				if info.ComposerVersion != "" {
					parts = append(parts, tr.SettingsPHPDetectedComposer(info.ComposerVersion))
				}
				status.Set(probeResult{text: strings.Join(parts, " • ")})
			})
		}()
	}

	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.php", func() bool { return d.php.Get().ProjectScope }, func(project bool) {
			d.php.Update(func(draft phpSettingsDraft) phpSettingsDraft {
				draft.ProjectScope = project
				draft.syncTextFields()
				return draft
			})
		})
	}

	fieldRow := func(label func() string, control, hint core.Node) core.Node {
		children := []core.Node{control}
		if hint != nil {
			children = append(children, hint)
		}
		right := core.View{Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), MinWidth: core.Pt(0), Gap: 4}, Children: children}
		return core.View{Style: core.Style{Direction: core.Row, Gap: 12, Width: core.Pct(100), AlignItems: core.AlignStart,
			Padding: core.Symmetric(2, 6), Margin: core.Edges{Left: -6, Right: -6}, CornerRadius: 5},
			Children: []core.Node{
				core.View{Style: core.Style{Width: core.Pt(180), FlexShrink: core.NoShrink, Padding: core.Edges{Top: 6}},
					Children: []core.Node{settingsLabel(cx, settingsLabelWithColon(cx, label))}},
				right,
			}}
	}

	filePathControl := func(id string, label, placeholder func() string, read func() string, write func(string), title func() string, extra ...core.Node) core.Node {
		input := core.Input{
			TestID: "settings.php." + id, LabelFunc: label, PlaceholderFunc: placeholder,
			Value: read, NoAutoCorrect: true, OnChange: write,
			Style:     core.Style{Height: core.Pt(28), FontFamily: codeFont, FlexGrow: 1, FlexBasis: core.Pt(220), MinWidth: core.Pt(140), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
			StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
		}
		browse := iconButton(cx, "settings.php."+id+".browse", title, icons.Folder, 28, func() {
			cx.PickFiles(core.PickFilesOptions{Title: title(), Start: read()}, func(files []core.File, err error) {
				if err == nil && len(files) == 1 && files[0].Path != "" {
					write(files[0].Path)
				}
			})
		})
		children := append([]core.Node{input, browse}, extra...)
		return core.View{Style: core.Style{Direction: core.Row, Gap: 6, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), AlignItems: core.AlignCenter},
			Children: children}
	}

	validateBtn := ui.Button{
		TestID: "settings.php.validate", TextFunc: tr.SettingsPHPValidate, Variant: ui.ButtonOutline,
		Style:    core.Style{Height: core.Pt(28), MinWidth: core.Pt(76), CornerRadius: 4, FlexShrink: core.NoShrink},
		Disabled: func() bool { return validating.Get() || d.busy.Get() }, OnPress: validate,
	}

	discoveredRow := core.Dynamic(func(cx *core.Scope) core.Node {
		items := discovered.Get()
		if len(items) == 0 {
			return nil
		}
		options := make([]runConfigOption[string], 0, len(items)+1)
		options = append(options, runConfigOption[string]{value: "", label: tr.SettingsAutomatic})
		for _, item := range items {
			item := item
			options = append(options, runConfigOption[string]{
				value: item.Path,
				label: func() string { return fmt.Sprintf("%s (%s)", item.Path, item.Source) },
			})
		}
		picker := runConfigSelect(cx, "settings.php.discovered", tr.SettingsPHPDiscoveredInterpreters,
			func() string {
				current := preferences().InterpreterPath
				for _, item := range items {
					if item.Path == current {
						return current
					}
				}
				return ""
			},
			func(val string) { change(func(p *workspace.PHPSettings) { p.InterpreterPath = val }) },
			options...)
		return fieldRow(tr.SettingsPHPDiscoveredInterpreters, picker, nil)
	})

	levelOptions := make([]runConfigOption[string], 0, len(workspace.PHPLanguageLevels)+1)
	levelOptions = append(levelOptions, runConfigOption[string]{value: "", label: tr.SettingsAutomatic})
	for _, level := range workspace.PHPLanguageLevels {
		level := level
		levelOptions = append(levelOptions, runConfigOption[string]{value: level, label: func() string { return level }})
	}
	levelSelect := runConfigSelect(cx, "settings.php.languageLevel", tr.SettingsPHPLanguageLevel,
		func() string { return preferences().LanguageLevel },
		func(val string) { change(func(p *workspace.PHPSettings) { p.LanguageLevel = val }) },
		levelOptions...)

	lspOptions := []runConfigOption[string]{
		{value: "auto", label: tr.SettingsAutomatic},
		{value: "intelephense", label: func() string { return "Intelephense" }},
		{value: "phpactor", label: func() string { return "Phpactor" }},
		{value: "phpantom", label: func() string { return "PHPantom" }},
	}
	lspSelect := runConfigSelect(cx, "settings.php.lspServer", tr.SettingsPHPLSPServer,
		func() string { return preferences().LSPServer },
		func(val string) { change(func(p *workspace.PHPSettings) { p.LSPServer = val }) },
		lspOptions...)

	dockerComposeInput := core.Input{
		TestID: "settings.php.dockerComposeFile", LabelFunc: tr.SettingsPHPDockerComposeFile,
		Placeholder: "docker-compose.yml",
		Value:       func() string { return preferences().DockerComposeFile }, NoAutoCorrect: true,
		OnChange:  func(s string) { change(func(p *workspace.PHPSettings) { p.DockerComposeFile = s }) },
		Style:     core.Style{Height: core.Pt(28), FontFamily: codeFont, FlexGrow: 1, MinWidth: core.Pt(180), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
		StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
	}
	dockerServiceInput := core.Input{
		TestID: "settings.php.dockerService", LabelFunc: tr.SettingsPHPDockerService,
		Placeholder: "app / php",
		Value:       func() string { return preferences().DockerService }, NoAutoCorrect: true,
		OnChange:  func(s string) { change(func(p *workspace.PHPSettings) { p.DockerService = s }) },
		Style:     core.Style{Height: core.Pt(28), FontFamily: codeFont, FlexGrow: 1, MinWidth: core.Pt(180), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
		StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
	}

	composerHint := core.Show{When: func() bool { return projectHints.Get().PHPConstraint != "" }, Then: func(cx *core.Scope) core.Node {
		return core.Text{
			TestID: "settings.php.composerHint",
			ContentFunc: func() string {
				hints := projectHints.Get()
				if hints.SuggestedLanguageLevel != "" {
					return tr.SettingsPHPComposerConstraintHint(hints.PHPConstraint, hints.SuggestedLanguageLevel)
				}
				return tr.SettingsPHPComposerConstraintOnlyHint(hints.PHPConstraint)
			},
			Style:     core.Style{FontSize: labelSize},
			StyleFunc: ui.Colored(role(cx, "textMuted")),
		}
	}}

	statusNode := core.Show{When: func() bool { return status.Get().text != "" }, Then: func(cx *core.Scope) core.Node {
		return core.Text{
			TestID:      "settings.php.status",
			Role:        core.RoleStatus,
			ContentFunc: func() string { return status.Get().text },
			Style:       core.Style{FontSize: labelSize},
			StyleFunc: func() core.Style {
				if status.Get().bad {
					return core.Style{Color: role(cx, "danger")()}
				}
				return core.Style{Color: role(cx, "success")()}
			},
		}
	}}

	numberInput := func(id string, label func() string, read func() string, onChange func(string)) core.Node {
		return core.Input{
			TestID: "settings.php." + id, LabelFunc: label, Value: read, NoAutoCorrect: true, OnChange: onChange,
			Style:     core.Style{Width: core.Pt(110), Height: core.Pt(28), FontFamily: codeFont, Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
			StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
		}
	}

	xdebugPort := numberInput("xdebugPort", tr.SettingsPHPXdebugPort,
		func() string { return d.php.Get().XdebugPortText },
		func(text string) {
			d.php.Update(func(draft phpSettingsDraft) phpSettingsDraft {
				draft = clonePHPSettingsDraft(draft)
				draft.XdebugPortText = text
				if port, ok := parsePortText(text); ok {
					if draft.ProjectScope {
						if !draft.ProjectOverride {
							draft.Project = workspace.ClonePHPSettings(draft.Global)
							draft.ProjectOverride = true
						}
						draft.Project.XdebugPort = port
						if workspace.EqualPHPSettings(draft.Project, draft.Global) {
							draft.ProjectOverride = false
						}
					} else {
						draft.Global.XdebugPort = port
						if !draft.ProjectOverride {
							draft.Project.XdebugPort = port
						}
					}
				}
				return draft
			})
		})

	zendPort := numberInput("zendPort", tr.SettingsPHPZendDebuggerPort,
		func() string { return d.php.Get().ZendPortText },
		func(text string) {
			d.php.Update(func(draft phpSettingsDraft) phpSettingsDraft {
				draft = clonePHPSettingsDraft(draft)
				draft.ZendPortText = text
				if port, ok := parsePortText(text); ok {
					if draft.ProjectScope {
						if !draft.ProjectOverride {
							draft.Project = workspace.ClonePHPSettings(draft.Global)
							draft.ProjectOverride = true
						}
						draft.Project.ZendDebuggerPort = port
						if workspace.EqualPHPSettings(draft.Project, draft.Global) {
							draft.ProjectOverride = false
						}
					} else {
						draft.Global.ZendDebuggerPort = port
						if !draft.ProjectOverride {
							draft.Project.ZendDebuggerPort = port
						}
					}
				}
				return draft
			})
		})

	maxConn := numberInput("maxConnections", tr.SettingsPHPMaxConnections,
		func() string { return d.php.Get().MaxConnectionsText },
		func(text string) {
			d.php.Update(func(draft phpSettingsDraft) phpSettingsDraft {
				draft = clonePHPSettingsDraft(draft)
				draft.MaxConnectionsText = text
				if n, ok := parseIntRange(text, 1, 100); ok {
					if draft.ProjectScope {
						if !draft.ProjectOverride {
							draft.Project = workspace.ClonePHPSettings(draft.Global)
							draft.ProjectOverride = true
						}
						draft.Project.MaxSimultaneousConnections = n
						if workspace.EqualPHPSettings(draft.Project, draft.Global) {
							draft.ProjectOverride = false
						}
					} else {
						draft.Global.MaxSimultaneousConnections = n
						if !draft.ProjectOverride {
							draft.Project.MaxSimultaneousConnections = n
						}
					}
				}
				return draft
			})
		})

	validationNotice := core.Show{When: func() bool { return d.php.Get().validationError(tr) != "" }, Then: func(cx *core.Scope) core.Node {
		return core.Text{
			TestID:      "settings.php.validationError",
			Role:        core.RoleStatus,
			ContentFunc: func() string { return d.php.Get().validationError(tr) },
			Style:       core.Style{FontSize: labelSize},
			StyleFunc:   ui.Colored(role(cx, "danger")),
		}
	}}

	breakFirst := settingsCheckbox(cx, "settings.php.breakAtFirstLine", tr.SettingsPHPBreakAtFirstLine,
		func() bool { return preferences().BreakAtFirstLine },
		func(on bool) { change(func(p *workspace.PHPSettings) { p.BreakAtFirstLine = on }) })

	mappingCount := core.NewMemo(cx, func() int { return len(preferences().PathMappings) })
	mappingsView := core.Dynamic(func(cx *core.Scope) core.Node {
		count := mappingCount.Get()
		rows := make([]core.Node, 0, count+1)
		for i := range count {
			idx := i
			localInput := core.Input{
				TestID: fmt.Sprintf("settings.php.mappings.%d.local", idx), LabelFunc: tr.SettingsPHPPathMappingLocal,
				PlaceholderFunc: tr.SettingsPHPPathMappingLocal, NoAutoCorrect: true,
				Value: func() string {
					list := preferences().PathMappings
					if idx < len(list) {
						return list[idx].LocalPath
					}
					return ""
				},
				OnChange: func(text string) {
					change(func(p *workspace.PHPSettings) {
						if idx < len(p.PathMappings) {
							p.PathMappings[idx].LocalPath = text
						}
					})
				},
				Style:     core.Style{Height: core.Pt(26), FontFamily: codeFont, FlexGrow: 1, MinWidth: core.Pt(100), Padding: core.Symmetric(0, 6), BorderWidth: 1, CornerRadius: 4},
				StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
			}
			remoteInput := core.Input{
				TestID: fmt.Sprintf("settings.php.mappings.%d.remote", idx), LabelFunc: tr.SettingsPHPPathMappingRemote,
				PlaceholderFunc: tr.SettingsPHPPathMappingRemote, NoAutoCorrect: true,
				Value: func() string {
					list := preferences().PathMappings
					if idx < len(list) {
						return list[idx].RemotePath
					}
					return ""
				},
				OnChange: func(text string) {
					change(func(p *workspace.PHPSettings) {
						if idx < len(p.PathMappings) {
							p.PathMappings[idx].RemotePath = text
						}
					})
				},
				Style:     core.Style{Height: core.Pt(26), FontFamily: codeFont, FlexGrow: 1, MinWidth: core.Pt(100), Padding: core.Symmetric(0, 6), BorderWidth: 1, CornerRadius: 4},
				StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
			}
			removeBtn := ui.Button{
				TestID: fmt.Sprintf("settings.php.mappings.%d.remove", idx), TextFunc: tr.SettingsPHPRemoveMapping,
				Variant: ui.ButtonOutline, Style: core.Style{Height: core.Pt(26), CornerRadius: 4, FlexShrink: core.NoShrink},
				OnPress: func() {
					change(func(p *workspace.PHPSettings) {
						if idx < len(p.PathMappings) {
							p.PathMappings = slices.Delete(p.PathMappings, idx, idx+1)
						}
					})
				},
			}
			rows = append(rows, core.View{
				Style:    core.Style{Direction: core.Row, Gap: 6, Width: core.Pct(100), AlignItems: core.AlignCenter},
				Children: []core.Node{localInput, remoteInput, removeBtn},
			})
		}
		addBtn := ui.Button{
			TestID: "settings.php.mappings.add", TextFunc: tr.SettingsPHPAddMapping,
			Variant: ui.ButtonOutline, Style: core.Style{Height: core.Pt(26), CornerRadius: 4},
			OnPress: func() {
				change(func(p *workspace.PHPSettings) {
					p.PathMappings = append(p.PathMappings, workspace.PHPPathMapping{LocalPath: ".", RemotePath: "/var/www/html"})
				})
			},
		}
		rows = append(rows, addBtn)
		return core.View{TestID: "settings.php.mappings", Style: core.Style{Gap: 6, Width: core.Pct(100), AlignItems: core.AlignStart}, Children: rows}
	})

	parseCSV := func(text string) []string {
		var out []string
		for _, part := range strings.Split(text, ",") {
			if v := strings.TrimSpace(part); v != "" {
				out = append(out, v)
			}
		}
		return out
	}
	includePathsInput := core.Input{
		TestID: "settings.php.includePaths", LabelFunc: tr.SettingsPHPIncludePaths,
		Placeholder: "/path/to/platform", Value: func() string { return strings.Join(preferences().IncludePaths, ", ") },
		NoAutoCorrect: true,
		OnChange:      func(s string) { change(func(p *workspace.PHPSettings) { p.IncludePaths = parseCSV(s) }) },
		Style:         core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4, FontFamily: codeFont, FlexGrow: 1, FlexBasis: core.Pt(240), MinWidth: core.Pt(140)},
		StyleFunc:     func() core.Style { return settingsFieldStyle(cx) },
	}
	additionalStubsInput := core.Input{
		TestID: "settings.php.additionalStubs", LabelFunc: tr.SettingsPHPAdditionalStubs,
		Placeholder: "wordpress, redis", Value: func() string { return strings.Join(preferences().AdditionalStubs, ", ") },
		NoAutoCorrect: true,
		OnChange:      func(s string) { change(func(p *workspace.PHPSettings) { p.AdditionalStubs = parseCSV(s) }) },
		Style:         core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4, FontFamily: codeFont, FlexGrow: 1, FlexBasis: core.Pt(240), MinWidth: core.Pt(140)},
		StyleFunc:     func() core.Style { return settingsFieldStyle(cx) },
	}

	heading := settingsSectionTitle(cx, tr.SettingsPHPCLIInterpreter)
	heading.Style.Margin.Top = 1
	return settingsPageWithHeader(phpSettingsPage,
		settingsBreadcrumbWithActions(cx, scope, tr.LanguagesFrameworks, tr.SettingsPHP),
		heading,
		discoveredRow,
		fieldRow(tr.SettingsPHPInterpreterPath,
			filePathControl("interpreter", tr.SettingsPHPInterpreterPath, tr.SettingsPHPInterpreterPlaceholder,
				func() string { return preferences().InterpreterPath },
				func(s string) { change(func(p *workspace.PHPSettings) { p.InterpreterPath = s }) },
				tr.SettingsPHPChooseInterpreter, validateBtn),
			statusNode),
		fieldRow(tr.SettingsPHPLanguageLevel, levelSelect, composerHint),
		fieldRow(tr.SettingsPHPIncludePaths, includePathsInput, nil),
		fieldRow(tr.SettingsPHPAdditionalStubs, additionalStubsInput, nil),
		fieldRow(tr.SettingsPHPLSPServer, lspSelect, nil),
		settingsSectionTitle(cx, func() string { return "PHPStan" }),
		fieldRow(tr.SettingsPHPStanConfig,
			filePathControl("phpstanConfig", tr.SettingsPHPStanConfig, func() string { return "phpstan.neon, phpstan.neon.dist" },
				func() string { return preferences().PHPStanConfig },
				func(s string) { change(func(p *workspace.PHPSettings) { p.PHPStanConfig = s }) },
				tr.SettingsPHPStanConfig),
			nil),
		settingsSectionTitle(cx, tr.SettingsPHPComposer),
		fieldRow(tr.SettingsPHPComposerPath,
			filePathControl("composer", tr.SettingsPHPComposerPath, tr.SettingsPHPComposerPlaceholder,
				func() string { return preferences().ComposerPath },
				func(s string) { change(func(p *workspace.PHPSettings) { p.ComposerPath = s }) },
				tr.SettingsPHPChooseComposer),
			nil),
		settingsSectionTitle(cx, tr.SettingsPHPDockerSection),
		fieldRow(tr.SettingsPHPDockerComposeFile, dockerComposeInput, nil),
		fieldRow(tr.SettingsPHPDockerService, dockerServiceInput, nil),
		settingsSectionTitle(cx, tr.SettingsPHPDebugger),
		fieldRow(tr.SettingsPHPXdebugPort, xdebugPort, nil),
		fieldRow(tr.SettingsPHPZendDebuggerPort, zendPort, nil),
		fieldRow(tr.SettingsPHPMaxConnections, maxConn, validationNotice),
		breakFirst,
		fieldRow(tr.SettingsPHPPathMappings, mappingsView, nil),
	)
}

func phpPageSearchTerms(tr locales.Messages) []string {
	en := locales.In("en")
	return []string{
		tr.SettingsPHP(), en.SettingsPHP(),
		tr.SettingsPHPCLIInterpreter(), en.SettingsPHPCLIInterpreter(),
		tr.SettingsPHPLanguageLevel(), en.SettingsPHPLanguageLevel(),
		tr.SettingsPHPComposer(), en.SettingsPHPComposer(),
		tr.SettingsPHPDebugger(), en.SettingsPHPDebugger(),
		tr.SettingsPHPXdebugPort(), en.SettingsPHPXdebugPort(),
		tr.SettingsPHPZendDebuggerPort(), en.SettingsPHPZendDebuggerPort(),
		tr.SettingsPHPBreakAtFirstLine(), en.SettingsPHPBreakAtFirstLine(),
		tr.SettingsPHPMaxConnections(), en.SettingsPHPMaxConnections(),
		tr.SettingsPHPPathMappings(), en.SettingsPHPPathMappings(),
		"php", "xdebug", "zend debugger", "composer", "composer.json", "9003", "interpreter", "phpenv", "phpantom", "intelephense", "phpactor", "docker", "phpstan",
	}
}
