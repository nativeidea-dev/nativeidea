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

const cppSettingsPage = "languages.cpp"

type cppSettingsState struct {
	Global   workspace.CppSettings            `json:"global"`
	Projects map[string]workspace.CppSettings `json:"projects,omitempty"`
}

type cppSettingsDraft struct {
	Global, Project               workspace.CppSettings
	ProjectScope, ProjectOverride bool
}

func defaultCppSettingsState() cppSettingsState {
	return cppSettingsState{
		Global:   workspace.DefaultCppSettings(),
		Projects: make(map[string]workspace.CppSettings),
	}
}

func cloneCppSettingsState(settings cppSettingsState) cppSettingsState {
	settings.Global = workspace.NormalizeCppSettings(settings.Global)
	settings.Projects = maps.Clone(settings.Projects)
	if settings.Projects == nil {
		settings.Projects = make(map[string]workspace.CppSettings)
	}
	for root, prefs := range settings.Projects {
		settings.Projects[root] = workspace.NormalizeCppSettings(prefs)
	}
	return settings
}

func (w *workbench) cppSettingsDraft(root string) cppSettingsDraft {
	settings := cloneCppSettingsState(w.cppPreferences.Get())
	project, overridden := settings.Projects[root]
	if !overridden {
		project = settings.Global
	}
	return cppSettingsDraft{
		Global:          settings.Global,
		Project:         project,
		ProjectScope:    root != "",
		ProjectOverride: overridden,
	}
}

func (draft cppSettingsDraft) dirty(saved cppSettingsDraft) bool {
	return draft.Global != saved.Global || draft.ProjectOverride != saved.ProjectOverride ||
		draft.ProjectOverride && draft.Project != saved.Project
}

func cppSettingsDraftEqual(a, b cppSettingsDraft) bool {
	return a.Global == b.Global && a.Project == b.Project &&
		a.ProjectScope == b.ProjectScope && a.ProjectOverride == b.ProjectOverride
}

func (w *workbench) effectiveCppSettings(root string) workspace.CppSettings {
	settings := cloneCppSettingsState(w.cppPreferences.Get())
	if prefs, ok := settings.Projects[root]; root != "" && ok {
		return prefs
	}
	return settings.Global
}

func (w *workbench) applyCppSettings(d *settingsDialog) error {
	next, saved := d.cpp.Get(), d.savedCpp
	if !next.dirty(saved) {
		return nil
	}
	settings := cloneCppSettingsState(w.cppPreferences.Get())
	if next.Global != saved.Global {
		settings.Global = workspace.NormalizeCppSettings(next.Global)
	}
	if d.projectRoot != "" && (next.ProjectOverride != saved.ProjectOverride ||
		next.ProjectOverride && next.Project != saved.Project) {
		prefs := workspace.NormalizeCppSettings(next.Project)
		if !next.ProjectOverride || prefs == settings.Global {
			delete(settings.Projects, d.projectRoot)
		} else {
			settings.Projects[d.projectRoot] = prefs
		}
	}
	if err := w.cppPreferences.Set(settings); err != nil {
		return err
	}
	scope := next.ProjectScope
	reloaded := w.cppSettingsDraft(d.projectRoot)
	reloaded.ProjectScope = scope
	d.savedCpp = reloaded
	d.cpp.Set(reloaded)
	w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
	return nil
}

func cppSettingsSearchTerms(tr, en locales.Messages) []string {
	return []string{
		tr.SettingsCpp(), en.SettingsCpp(),
		tr.SettingsCppClangdPath(), en.SettingsCppClangdPath(),
		tr.SettingsCppClangdArgs(), en.SettingsCppClangdArgs(),
		tr.SettingsCppClangFormatPath(), en.SettingsCppClangFormatPath(),
		tr.SettingsCppClangFormatStyle(), en.SettingsCppClangFormatStyle(),
		tr.SettingsCppCompileCommandsDir(), en.SettingsCppCompileCommandsDir(),
		tr.SettingsCppFallbackFlags(), en.SettingsCppFallbackFlags(),
		tr.SettingsCppInlayHints(), en.SettingsCppInlayHints(),
		"c", "c++", "cpp", "clangd", "clang-format", "compile_commands.json", "objective-c", "cmake", "gdb", "lldb-dap", "debugger",
	}
}

func (w *workbench) cppSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	read := func() workspace.CppSettings {
		draft := d.cpp.Get()
		if draft.ProjectScope {
			return draft.Project
		}
		return draft.Global
	}
	change := func(update func(*workspace.CppSettings)) {
		d.cpp.Update(func(draft cppSettingsDraft) cppSettingsDraft {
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
			if !draft.ProjectOverride {
				draft.Project = draft.Global
			}
			return draft
		})
	}

	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.cpp", func() bool { return d.cpp.Get().ProjectScope }, func(project bool) {
			d.cpp.Update(func(draft cppSettingsDraft) cppSettingsDraft {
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
			var info workspace.CppToolchainInfo
			var err error
			if folder != nil {
				info, err = folder.DetectCppToolchain(ctx, snapshot)
			} else {
				info, err = workspace.DetectCppToolchainGlobal(ctx, "", snapshot)
			}
			if ctx.Err() != nil {
				return
			}
			cx.Post(func() {
				if seq != probeSeq || w.settings != d {
					return
				}
				probing.Set(false)
				if err != nil {
					status.Set(probeState{text: err.Error(), bad: true})
					return
				}
				var parts []string
				if info.ClangdVersion != "" {
					parts = append(parts, info.ClangdVersion)
				} else if info.ClangdPath != "" {
					parts = append(parts, "clangd: "+info.ClangdPath)
				}
				if info.ClangFormatVersion != "" {
					parts = append(parts, info.ClangFormatVersion)
				} else if info.ClangFormatPath != "" {
					parts = append(parts, "clang-format: "+info.ClangFormatPath)
				}
				if info.LLDBDAPVersion != "" {
					parts = append(parts, info.LLDBDAPVersion)
				} else if info.LLDBDAPPath != "" {
					parts = append(parts, "lldb-dap: "+info.LLDBDAPPath)
				}
				if info.GDBVersion != "" {
					parts = append(parts, info.GDBVersion)
				} else if info.GDBPath != "" {
					parts = append(parts, "gdb: "+info.GDBPath)
				}
				status.Set(probeState{text: strings.Join(parts, " • ")})
			})
		}()
	}

	fieldRow := func(label func() string, control core.Node) core.Node {
		return core.View{
			Style: core.Style{
				Direction: core.Row, Gap: 12, Width: core.Pct(100), AlignItems: core.AlignCenter,
				Padding: core.Symmetric(2, 6), Margin: core.Edges{Left: -6, Right: -6}, CornerRadius: 5,
			},
			Children: []core.Node{
				core.View{
					Style:    core.Style{Width: core.Pt(170), FlexShrink: core.NoShrink},
					Children: []core.Node{settingsLabel(cx, settingsLabelWithColon(cx, label))},
				},
				core.View{Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), MinWidth: core.Pt(0)}, Children: []core.Node{control}},
			},
		}
	}

	pathRow := func(id string, dir bool, label, placeholder, browseTitle func() string, get func() string, set func(string)) core.Node {
		input := core.Input{
			TestID: "settings.cpp." + id, LabelFunc: label, PlaceholderFunc: placeholder,
			Value: get, NoAutoCorrect: true, OnChange: set,
			Style:     core.Style{Height: core.Pt(28), FontFamily: codeFont, FlexGrow: 1, FlexBasis: core.Pt(220), MinWidth: core.Pt(140), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
			StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
		}
		browse := iconButton(cx, "settings.cpp."+id+".browse", browseTitle, icons.Folder, 28, func() {
			if dir {
				cx.PickDirectories(core.PickDirectoriesOptions{Title: browseTitle(), Start: get()}, func(dirs []core.Directory, err error) {
					if err == nil && len(dirs) == 1 {
						set(dirs[0].Path)
					}
				})
				return
			}
			cx.PickFiles(core.PickFilesOptions{Title: browseTitle(), Start: get()}, func(files []core.File, err error) {
				if err == nil && len(files) == 1 {
					set(files[0].Path)
				}
			})
		})
		return fieldRow(label, core.View{
			Style:    core.Style{Direction: core.Row, Gap: 6, FlexGrow: 1, MinWidth: core.Pt(0), AlignItems: core.AlignCenter},
			Children: []core.Node{input, browse},
		})
	}

	textRow := func(id string, label, placeholder func() string, get func() string, set func(string)) core.Node {
		return fieldRow(label, core.Input{
			TestID: "settings.cpp." + id, LabelFunc: label, PlaceholderFunc: placeholder,
			Value: get, NoAutoCorrect: true, OnChange: set,
			Style:     core.Style{Height: core.Pt(28), FontFamily: codeFont, Width: core.Pct(100), MinWidth: core.Pt(160), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
			StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
		})
	}

	styleOptions := make([]runConfigOption[string], 0, len(workspace.CppClangFormatStyles))
	for _, st := range workspace.CppClangFormatStyles {
		style := st
		styleOptions = append(styleOptions, runConfigOption[string]{value: style, label: func() string { return style }})
	}
	stylePicker := runConfigSelect(cx, "settings.cpp.clangFormatStyle", tr.SettingsCppClangFormatStyle,
		func() string { return read().ClangFormatStyle },
		func(val string) { change(func(p *workspace.CppSettings) { p.ClangFormatStyle = val }) },
		styleOptions...)

	debuggerOptions := make([]runConfigOption[string], 0, len(workspace.CppDebuggerBackends))
	for _, dbg := range workspace.CppDebuggerBackends {
		backend := dbg
		debuggerOptions = append(debuggerOptions, runConfigOption[string]{value: backend, label: func() string {
			if backend == "auto" {
				return tr.SettingsAutomatic()
			}
			return backend
		}})
	}
	debuggerPicker := runConfigSelect(cx, "settings.cpp.preferredDebugger", tr.SettingsCppPreferredDebugger,
		func() string { return read().PreferredDebugger },
		func(val string) { change(func(p *workspace.CppSettings) { p.PreferredDebugger = val }) },
		debuggerOptions...)

	inlayHints := settingsCheckbox(cx, "settings.cpp.inlayHints", tr.SettingsCppInlayHints,
		func() bool { return read().InlayHints },
		func(on bool) { change(func(p *workspace.CppSettings) { p.InlayHints = on }) })

	actionsRow := core.View{
		Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}),
		Children: []core.Node{
			ui.Button{
				TestID: "settings.cpp.detect", TextFunc: tr.SettingsCppDetect, Variant: ui.ButtonOutline,
				Style:    core.Style{Height: core.Pt(28), MinWidth: core.Pt(96), CornerRadius: 4},
				Disabled: func() bool { return probing.Get() || d.busy.Get() }, OnPress: detect,
			},
			ui.Button{
				TestID: "settings.cpp.openCMake", TextFunc: tr.SettingsCppOpenCMake, Variant: ui.ButtonGhost,
				Style: core.Style{Height: core.Pt(28), CornerRadius: 4},
				OnPress: func() {
					if history := settingsNavigation.Use(cx); history != nil {
						history.selectPage(cmakeSettingsPage)
					} else {
						d.page.Set(cmakeSettingsPage)
					}
				},
			},
		},
	}

	statusNode := core.Show{When: func() bool { return status.Get().text != "" }, Then: func(cx *core.Scope) core.Node {
		return core.Text{
			TestID:      "settings.cpp.status",
			Role:        core.RoleStatus,
			ContentFunc: func() string { return status.Get().text },
			Style:       core.Style{FontSize: labelSize, MaxWidth: core.Pt(560)},
			StyleFunc: func() core.Style {
				if status.Get().bad {
					return core.Style{Color: role(cx, "danger")()}
				}
				return core.Style{Color: role(cx, "success")()}
			},
		}
	}}

	return settingsPageWithHeader(
		cppSettingsPage,
		settingsBreadcrumbWithActions(cx, scope, tr.LanguagesFrameworks, tr.SettingsCpp),
		settingsSectionTitle(cx, tr.SettingsCppSection),
		pathRow("clangdPath", false, tr.SettingsCppClangdPath, tr.SettingsCppClangdPathPlaceholder, tr.SettingsCppChooseClangd,
			func() string { return read().ClangdPath }, func(v string) { change(func(p *workspace.CppSettings) { p.ClangdPath = v }) }),
		textRow("clangdArgs", tr.SettingsCppClangdArgs, tr.SettingsCppClangdArgsPlaceholder,
			func() string { return read().ClangdArgs }, func(v string) { change(func(p *workspace.CppSettings) { p.ClangdArgs = v }) }),
		pathRow("compileCommandsDir", true, tr.SettingsCppCompileCommandsDir, tr.SettingsCppCompileCommandsDirPlaceholder, tr.SettingsCppChooseCompileCommandsDir,
			func() string { return read().CompileCommandsDir }, func(v string) { change(func(p *workspace.CppSettings) { p.CompileCommandsDir = v }) }),
		textRow("fallbackFlags", tr.SettingsCppFallbackFlags, tr.SettingsCppFallbackFlagsPlaceholder,
			func() string { return read().FallbackFlags }, func(v string) { change(func(p *workspace.CppSettings) { p.FallbackFlags = v }) }),
		pathRow("clangFormatPath", false, tr.SettingsCppClangFormatPath, tr.SettingsCppClangFormatPathPlaceholder, tr.SettingsCppChooseClangFormat,
			func() string { return read().ClangFormatPath }, func(v string) { change(func(p *workspace.CppSettings) { p.ClangFormatPath = v }) }),
		fieldRow(tr.SettingsCppClangFormatStyle, stylePicker),
		fieldRow(tr.SettingsCppPreferredDebugger, debuggerPicker),
		pathRow("lldbDapPath", false, tr.SettingsCppLLDBDAPPath, tr.SettingsCppLLDBDAPPathPlaceholder, tr.SettingsCppChooseLLDBDAP,
			func() string { return read().LLDBDAPPath }, func(v string) { change(func(p *workspace.CppSettings) { p.LLDBDAPPath = v }) }),
		pathRow("gdbPath", false, tr.SettingsCppGDBPath, tr.SettingsCppGDBPathPlaceholder, tr.SettingsCppChooseGDB,
			func() string { return read().GDBPath }, func(v string) { change(func(p *workspace.CppSettings) { p.GDBPath = v }) }),
		inlayHints,
		actionsRow,
		statusNode,
	)
}
