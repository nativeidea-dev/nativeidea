package workbench

import (
	"maps"
	"strings"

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

	return settingsPageWithHeader(zigSettingsPage,
		settingsBreadcrumbWithActions(cx, scope, tr.LanguagesFrameworks, tr.SettingsZig),
		settingsRow(tr.SettingsZigToolchainSection,
			pathRow("executable", tr.SettingsZigToolchainSection, tr.SettingsZigExecutablePlaceholder, tr.SettingsZigChooseExecutable, false,
				func(p workspace.ZigSettings) string { return p.ExecutablePath },
				func(p *workspace.ZigSettings, v string) { p.ExecutablePath = v }),
			description("executable.hint", tr.SettingsZigToolchainHint)),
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
