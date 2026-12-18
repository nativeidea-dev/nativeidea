package workbench

import (
	"context"
	"maps"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const zigSettingsPage = "languages.zig"

type zigSettings struct {
	Global   workspace.ZigSettings
	Projects map[string]workspace.ZigSettings
}

type zigSettingsDraft struct {
	Global, Project               workspace.ZigSettings
	ProjectScope, ProjectOverride bool
}

func defaultZigSettingsState() zigSettings {
	return zigSettings{
		Global:   workspace.DefaultZigSettings(),
		Projects: make(map[string]workspace.ZigSettings),
	}
}

func cloneZigSettingsState(settings zigSettings) zigSettings {
	settings.Global = workspace.NormalizeZigSettings(settings.Global)
	settings.Projects = maps.Clone(settings.Projects)
	if settings.Projects == nil {
		settings.Projects = make(map[string]workspace.ZigSettings)
	}
	for root, prefs := range settings.Projects {
		settings.Projects[root] = workspace.NormalizeZigSettings(prefs)
	}
	return settings
}

func (w *workbench) zigSettingsDraft(root string) zigSettingsDraft {
	settings := cloneZigSettingsState(w.zigPreferences.Get())
	project, overridden := settings.Projects[root]
	if !overridden {
		project = settings.Global
	}
	return zigSettingsDraft{
		Global:          settings.Global,
		Project:         project,
		ProjectScope:    root != "",
		ProjectOverride: overridden,
	}
}

func (draft zigSettingsDraft) dirty(saved zigSettingsDraft) bool {
	return draft.Global != saved.Global || draft.ProjectOverride != saved.ProjectOverride ||
		draft.ProjectOverride && draft.Project != saved.Project
}

func zigSettingsDraftEqual(a, b zigSettingsDraft) bool {
	return a.Global == b.Global && a.Project == b.Project &&
		a.ProjectScope == b.ProjectScope && a.ProjectOverride == b.ProjectOverride
}

func (w *workbench) effectiveZigSettings(root string) workspace.ZigSettings {
	settings := cloneZigSettingsState(w.zigPreferences.Get())
	if prefs, ok := settings.Projects[root]; root != "" && ok {
		return prefs
	}
	return settings.Global
}

func (w *workbench) applyZigSettings(d *settingsDialog) error {
	next, saved := d.zig.Get(), d.savedZig
	if !next.dirty(saved) {
		return nil
	}
	settings := cloneZigSettingsState(w.zigPreferences.Get())
	if next.Global != saved.Global {
		settings.Global = workspace.NormalizeZigSettings(next.Global)
	}
	if d.projectRoot != "" && (next.ProjectOverride != saved.ProjectOverride ||
		next.ProjectOverride && next.Project != saved.Project) {
		prefs := workspace.NormalizeZigSettings(next.Project)
		if !next.ProjectOverride || prefs == settings.Global {
			delete(settings.Projects, d.projectRoot)
		} else {
			settings.Projects[d.projectRoot] = prefs
		}
	}
	if err := w.zigPreferences.Set(settings); err != nil {
		return err
	}
	d.savedZig = w.zigSettingsDraft(d.projectRoot)
	d.zig.Set(d.savedZig)
	w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
	return nil
}

func zigSettingsSearchTerms(tr, en locales.Messages) []string {
	return []string{
		tr.SettingsZig(), en.SettingsZig(),
		tr.SettingsZigExecutable(), en.SettingsZigExecutable(),
		tr.SettingsZigZLSExecutable(), en.SettingsZigZLSExecutable(),
		tr.SettingsZigStdlibPath(), en.SettingsZigStdlibPath(),
		tr.SettingsZigBuildOnSave(), en.SettingsZigBuildOnSave(),
		tr.SettingsZigSemanticTokens(), en.SettingsZigSemanticTokens(),
		tr.SettingsZigInlayHints(), en.SettingsZigInlayHints(),
		"zig", "zls", "zig env", "std_dir", "lib_dir", "semantic tokens", "inlay",
	}
}

func (w *workbench) zigSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	read := func() workspace.ZigSettings {
		draft := d.zig.Get()
		if draft.ProjectScope {
			return draft.Project
		}
		return draft.Global
	}
	change := func(update func(*workspace.ZigSettings)) {
		d.zig.Update(func(draft zigSettingsDraft) zigSettingsDraft {
			if draft.ProjectScope {
				if !draft.ProjectOverride {
					draft.Project = draft.Global
					draft.ProjectOverride = true
				}
				update(&draft.Project)
				if draft.Project == draft.Global {
					draft.ProjectOverride = false
					draft.Project = draft.Global
				}
				return draft
			}
			update(&draft.Global)
			return draft
		})
	}

	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.zig", func() bool { return d.zig.Get().ProjectScope }, func(project bool) {
			d.zig.Update(func(draft zigSettingsDraft) zigSettingsDraft {
				draft.ProjectScope = project
				return draft
			})
		})
	}

	type probeState struct {
		text string
		bad  bool
	}
	status := core.NewSignal(cx, probeState{})
	probing := core.NewSignal(cx, false)
	var cancelProbe context.CancelFunc
	var probeSeq uint64
	stopProbe := func() {
		probeSeq++
		if cancelProbe != nil {
			cancelProbe()
			cancelProbe = nil
		}
	}
	cx.Cleanup(stopProbe)

	detect := func() {
		tree := w.project.Get()
		if d.projectRoot != "" && (tree == nil || tree.root.Path != d.projectRoot || !tree.trusted.Get()) {
			status.Set(probeState{text: tr.ProjectRestricted(), bad: true})
			return
		}
		ctx, finish := context.WithTimeout(cx.Context(), 5*time.Second)
		stopProbe()
		seq := probeSeq
		cancelProbe = finish
		probing.Set(true)
		status.Set(probeState{})
		snapshot := read()
		var folder *workspace.Folder
		if tree != nil && tree.root.Path == d.projectRoot {
			folder = tree.root
		}
		go func() {
			defer finish()
			var info workspace.ZigToolchainInfo
			var err error
			if folder != nil {
				info, err = folder.DetectZigToolchain(ctx, snapshot)
			} else {
				info, err = workspace.DetectZigToolchainGlobal(ctx, snapshot)
			}
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			cx.Post(func() {
				if probeSeq != seq || w.settings != d {
					return
				}
				cancelProbe = nil
				probing.Set(false)
				if err != nil {
					status.Set(probeState{text: w.reason(err), bad: true})
					return
				}
				status.Set(probeState{text: formatZigProbeSummary(info)})
			})
		}()
	}

	settingsRow := func(label func() string, control core.Node, hintNode core.Node) core.Node {
		children := []core.Node{control}
		if hintNode != nil {
			children = append(children, hintNode)
		}
		right := core.View{Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), MinWidth: core.Pt(0), Gap: 4}, Children: children}
		return core.View{Style: core.Style{Direction: core.Row, Gap: 12, Width: core.Pct(100), AlignItems: core.AlignStart,
			Padding: core.Symmetric(2, 6), Margin: core.Edges{Left: -6, Right: -6}, CornerRadius: 5},
			Children: []core.Node{
				core.View{Style: core.Style{Width: core.Pt(160), FlexShrink: core.NoShrink, Padding: core.Edges{Top: 6}},
					Children: []core.Node{settingsLabel(cx, settingsLabelWithColon(cx, label))}},
				right,
			}}
	}
	description := func(id string, label func() string) core.Node {
		return core.Text{TestID: "settings.zig." + id, ContentFunc: label, Style: core.Style{FontSize: labelSize, MaxWidth: core.Pt(560)},
			StyleFunc: ui.Colored(role(cx, "textMuted"))}
	}
	pathRow := func(id string, label, placeholder, browseTitle func() string, file bool,
		get func(workspace.ZigSettings) string, set func(*workspace.ZigSettings, string), extra ...core.Node) core.Node {
		input := core.Input{
			TestID: "settings.zig." + id, LabelFunc: label, PlaceholderFunc: placeholder,
			Value: func() string { return get(read()) }, NoAutoCorrect: true,
			OnChange:  func(text string) { change(func(p *workspace.ZigSettings) { set(p, text) }) },
			Style:     core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4, FontFamily: codeFont, FlexGrow: 1, FlexBasis: core.Pt(220), MinWidth: core.Pt(140)},
			StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
		}
		browse := iconButton(cx, "settings.zig."+id+".browse", browseTitle, icons.Folder, 28, func() {
			start := get(read())
			if file {
				cx.PickFiles(core.PickFilesOptions{Title: browseTitle(), Start: start}, func(files []core.File, err error) {
					if err == nil && len(files) == 1 {
						change(func(p *workspace.ZigSettings) { set(p, files[0].Path) })
					}
				})
				return
			}
			cx.PickDirectories(core.PickDirectoriesOptions{Title: browseTitle(), Start: start}, func(dirs []core.Directory, err error) {
				if err == nil && len(dirs) == 1 {
					change(func(p *workspace.ZigSettings) { set(p, dirs[0].Path) })
				}
			})
		})
		controls := append([]core.Node{input, browse}, extra...)
		return core.View{Style: core.Style{Direction: core.Row, Gap: 6, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: controls}
	}

	detectBtn := ui.Button{
		TestID: "settings.zig.detect", TextFunc: tr.SettingsZigDetect, Variant: ui.ButtonOutline,
		Style:    core.Style{Height: core.Pt(28), MinWidth: core.Pt(72), CornerRadius: 4, FlexShrink: core.NoShrink},
		Disabled: func() bool { return probing.Get() || d.busy.Get() },
		OnPress:  detect,
	}

	semanticValues := []workspace.ZigSemanticTokensMode{
		workspace.ZigSemanticTokensFull,
		workspace.ZigSemanticTokensPartial,
		workspace.ZigSemanticTokensNone,
	}
	semanticPicker := w.welcomeSelect(cx, welcomePicker{
		id: "settings.zig.semanticTokens", label: tr.SettingsZigSemanticTokens, minWidth: 160,
		options: []func() string{
			tr.SettingsZigSemanticTokensFull,
			tr.SettingsZigSemanticTokensPartial,
			tr.SettingsZigSemanticTokensNone,
		},
		selected: func() int {
			switch read().ZLS.SemanticTokens {
			case workspace.ZigSemanticTokensPartial:
				return 1
			case workspace.ZigSemanticTokensNone:
				return 2
			default:
				return 0
			}
		},
		choose: func(idx int) {
			if idx >= 0 && idx < len(semanticValues) {
				change(func(p *workspace.ZigSettings) { p.ZLS.SemanticTokens = semanticValues[idx] })
			}
		},
	})

	heading := settingsSectionTitle(cx, tr.SettingsZigToolchainSection)
	heading.Style.Margin.Top = 1

	return settingsPageWithHeader(zigSettingsPage,
		settingsBreadcrumbWithActions(cx, scope, tr.LanguagesFrameworks, tr.SettingsZig),
		heading,
		settingsRow(tr.SettingsZigExecutable,
			pathRow("executable", tr.SettingsZigExecutable, tr.SettingsZigExecutablePlaceholder, tr.SettingsZigChooseExecutable, true,
				func(p workspace.ZigSettings) string { return p.ExecutablePath },
				func(p *workspace.ZigSettings, v string) { p.ExecutablePath = v }, detectBtn),
			core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
				description("executable.hint", tr.SettingsZigExecutableHint),
				core.Show{When: func() bool { return status.Get().text != "" }, Then: func(cx *core.Scope) core.Node {
					return core.Text{TestID: "settings.zig.status", Role: core.RoleStatus,
						ContentFunc: func() string { return status.Get().text },
						Style:       core.Style{FontSize: labelSize, MaxWidth: core.Pt(560)},
						StyleFunc: func() core.Style {
							if status.Get().bad {
								return core.Style{Color: role(cx, "danger")()}
							}
							return core.Style{Color: role(cx, "success")()}
						}}
				}},
			}}),
		settingsSectionTitle(cx, tr.SettingsZigZLSSection),
		settingsRow(tr.SettingsZigZLSExecutable,
			pathRow("zlsPath", tr.SettingsZigZLSExecutable, tr.SettingsZigZLSExecutablePlaceholder, tr.SettingsZigChooseZLS, true,
				func(p workspace.ZigSettings) string { return p.ZLS.ExecutablePath },
				func(p *workspace.ZigSettings, v string) { p.ZLS.ExecutablePath = v }),
			description("zlsPath.hint", tr.SettingsZigZLSExecutableHint)),
		settingsRow(tr.SettingsZigStdlibPath,
			pathRow("stdlibPath", tr.SettingsZigStdlibPath, tr.SettingsZigStdlibPathPlaceholder, tr.SettingsZigChooseStdlib, false,
				func(p workspace.ZigSettings) string { return p.ZLS.ZigLibPath },
				func(p *workspace.ZigSettings, v string) { p.ZLS.ZigLibPath = v }),
			description("stdlibPath.hint", tr.SettingsZigStdlibPathHint)),
		settingsCheckbox(cx, "settings.zig.buildOnSave", tr.SettingsZigBuildOnSave,
			func() bool { return read().ZLS.BuildOnSave },
			func(v bool) { change(func(p *workspace.ZigSettings) { p.ZLS.BuildOnSave = v }) }),
		settingsRow(tr.SettingsZigSemanticTokens, semanticPicker, nil),
		settingsCheckbox(cx, "settings.zig.inlayHints", tr.SettingsZigInlayHints,
			func() bool { return read().ZLS.InlayHints },
			func(v bool) { change(func(p *workspace.ZigSettings) { p.ZLS.InlayHints = v }) }),
	)
}

func formatZigProbeSummary(info workspace.ZigToolchainInfo) string {
	var parts []string
	if info.ZigVersion != "" {
		parts = append(parts, "zig "+info.ZigVersion)
	}
	if info.StdlibPath != "" {
		parts = append(parts, "std_dir: "+info.StdlibPath)
	} else if info.Env.LibDir != "" {
		parts = append(parts, "lib_dir: "+info.Env.LibDir)
	}
	if info.ZLSVersion != "" {
		parts = append(parts, "zls "+info.ZLSVersion)
	}
	if len(info.Warnings) > 0 {
		parts = append(parts, "warnings: "+strings.Join(info.Warnings, "; "))
	}
	return strings.Join(parts, " · ")
}
