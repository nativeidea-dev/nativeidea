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

const rustSettingsPage = "languages.rust"

type rustSettings struct {
	Global   workspace.RustSettings
	Projects map[string]workspace.RustSettings
}

type rustSettingsDraft struct {
	Global, Project               workspace.RustSettings
	ProjectScope, ProjectOverride bool
}

func defaultRustSettingsState() rustSettings {
	return rustSettings{
		Global:   workspace.DefaultRustSettings(),
		Projects: make(map[string]workspace.RustSettings),
	}
}

func cloneRustSettingsState(settings rustSettings) rustSettings {
	settings.Global = workspace.NormalizeRustSettings(settings.Global)
	settings.Projects = maps.Clone(settings.Projects)
	if settings.Projects == nil {
		settings.Projects = make(map[string]workspace.RustSettings)
	}
	for root, prefs := range settings.Projects {
		settings.Projects[root] = workspace.NormalizeRustSettings(prefs)
	}
	return settings
}

func (w *workbench) rustSettingsDraft(root string) rustSettingsDraft {
	settings := cloneRustSettingsState(w.rustPreferences.Get())
	project, overridden := settings.Projects[root]
	if !overridden {
		project = settings.Global
	}
	return rustSettingsDraft{
		Global:          settings.Global,
		Project:         project,
		ProjectScope:    root != "",
		ProjectOverride: overridden,
	}
}

func (draft rustSettingsDraft) dirty(saved rustSettingsDraft) bool {
	return draft.Global != saved.Global || draft.ProjectOverride != saved.ProjectOverride ||
		draft.ProjectOverride && draft.Project != saved.Project
}

func rustSettingsDraftEqual(a, b rustSettingsDraft) bool {
	return a.Global == b.Global && a.Project == b.Project &&
		a.ProjectScope == b.ProjectScope && a.ProjectOverride == b.ProjectOverride
}

func (w *workbench) effectiveRustSettings(root string) workspace.RustSettings {
	settings := cloneRustSettingsState(w.rustPreferences.Get())
	if prefs, ok := settings.Projects[root]; root != "" && ok {
		return prefs
	}
	return settings.Global
}

func (w *workbench) applyRustSettings(d *settingsDialog) error {
	next, saved := d.rust.Get(), d.savedRust
	if !next.dirty(saved) {
		return nil
	}
	settings := cloneRustSettingsState(w.rustPreferences.Get())
	if next.Global != saved.Global {
		settings.Global = workspace.NormalizeRustSettings(next.Global)
	}
	if d.projectRoot != "" && (next.ProjectOverride != saved.ProjectOverride ||
		next.ProjectOverride && next.Project != saved.Project) {
		prefs := workspace.NormalizeRustSettings(next.Project)
		if !next.ProjectOverride || prefs == settings.Global {
			delete(settings.Projects, d.projectRoot)
		} else {
			settings.Projects[d.projectRoot] = prefs
		}
	}
	if err := w.rustPreferences.Set(settings); err != nil {
		return err
	}
	d.savedRust = w.rustSettingsDraft(d.projectRoot)
	d.rust.Set(d.savedRust)
	w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
	return nil
}

func rustSettingsSearchTerms(tr, en locales.Messages) []string {
	return []string{
		tr.SettingsRust(), en.SettingsRust(),
		tr.SettingsRustToolchainLocation(), en.SettingsRustToolchainLocation(),
		tr.SettingsRustStandardLibrary(), en.SettingsRustStandardLibrary(),
		tr.SettingsRustAnalyzerPath(), en.SettingsRustAnalyzerPath(),
		tr.SettingsRustCheckOnSave(), en.SettingsRustCheckOnSave(),
		tr.SettingsRustCheckCommand(), en.SettingsRustCheckCommand(),
		tr.SettingsRustCheckAllTargets(), en.SettingsRustCheckAllTargets(),
		tr.SettingsRustAllFeatures(), en.SettingsRustAllFeatures(),
		tr.SettingsRustFeatures(), en.SettingsRustFeatures(),
		tr.SettingsRustProcMacro(), en.SettingsRustProcMacro(),
		tr.SettingsRustMacroExpansion(), en.SettingsRustMacroExpansion(),
		tr.SettingsRustInlayHints(), en.SettingsRustInlayHints(),
		tr.SettingsRustfmtArgs(), en.SettingsRustfmtArgs(), "rustfmt",
		"rust", "cargo", "rustc", "rustup", "rust-analyzer", "clippy", "sysroot", "proc-macro", "inlay",
	}
}

func (w *workbench) rustSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	read := func() workspace.RustSettings {
		draft := d.rust.Get()
		if draft.ProjectScope {
			return draft.Project
		}
		return draft.Global
	}
	change := func(update func(*workspace.RustSettings)) {
		d.rust.Update(func(draft rustSettingsDraft) rustSettingsDraft {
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
		scope = settingsScopeButtons(cx, "settings.rust", func() bool { return d.rust.Get().ProjectScope }, func(project bool) {
			d.rust.Update(func(draft rustSettingsDraft) rustSettingsDraft {
				draft.ProjectScope = project
				return draft
			})
		})
	}

	// Read project rust-toolchain.toml / rust-toolchain hint purely in Go (safe in Restricted Mode).
	hint := core.NewSignal(cx, workspace.RustToolchainHint{})
	if tree := w.project.Get(); tree != nil && tree.root.Path == d.projectRoot {
		rootFolder := tree.root
		go func() {
			parsed, _ := rootFolder.ReadRustToolchainHint()
			cx.Post(func() {
				if w.settings == d {
					hint.Set(parsed)
				}
			})
		}()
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
			var info workspace.RustToolchainInfo
			var err error
			if folder != nil {
				info, err = folder.DetectRustToolchain(ctx, snapshot)
			} else {
				info, err = workspace.DetectRustToolchainGlobal(ctx, snapshot)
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
				status.Set(probeState{text: formatRustProbeSummary(info)})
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
				core.View{Style: core.Style{Width: core.Pt(184), FlexShrink: core.NoShrink, Padding: core.Edges{Top: 6}},
					Children: []core.Node{settingsLabel(cx, settingsLabelWithColon(cx, label))}},
				right,
			}}
	}
	description := func(id string, label func() string) core.Node {
		return core.Text{TestID: "settings.rust." + id, ContentFunc: label, Style: core.Style{FontSize: labelSize, MaxWidth: core.Pt(560)},
			StyleFunc: ui.Colored(role(cx, "textMuted"))}
	}
	pathRow := func(id string, label, placeholder, browseTitle func() string, file bool,
		get func(workspace.RustSettings) string, set func(*workspace.RustSettings, string), extra ...core.Node) core.Node {
		input := core.Input{
			TestID: "settings.rust." + id, LabelFunc: label, PlaceholderFunc: placeholder,
			Value: func() string { return get(read()) }, NoAutoCorrect: true,
			OnChange:  func(text string) { change(func(p *workspace.RustSettings) { set(p, text) }) },
			Style:     core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4, FontFamily: codeFont, FlexGrow: 1, FlexBasis: core.Pt(220), MinWidth: core.Pt(140)},
			StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
		}
		browse := iconButton(cx, "settings.rust."+id+".browse", browseTitle, icons.Folder, 28, func() {
			start := get(read())
			if file {
				cx.PickFiles(core.PickFilesOptions{Title: browseTitle(), Start: start}, func(files []core.File, err error) {
					if err == nil && len(files) == 1 {
						change(func(p *workspace.RustSettings) { set(p, files[0].Path) })
					}
				})
				return
			}
			cx.PickDirectories(core.PickDirectoriesOptions{Title: browseTitle(), Start: start}, func(dirs []core.Directory, err error) {
				if err == nil && len(dirs) == 1 {
					change(func(p *workspace.RustSettings) { set(p, dirs[0].Path) })
				}
			})
		})
		controls := append([]core.Node{input, browse}, extra...)
		return core.View{Style: core.Style{Direction: core.Row, Gap: 6, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: controls}
	}

	detectBtn := ui.Button{
		TestID: "settings.rust.detect", TextFunc: tr.SettingsRustDetect, Variant: ui.ButtonOutline,
		Style:    core.Style{Height: core.Pt(28), MinWidth: core.Pt(72), CornerRadius: 4, FlexShrink: core.NoShrink},
		Disabled: func() bool { return probing.Get() || d.busy.Get() },
		OnPress:  detect,
	}

	checkCmdValues := []workspace.RustCheckCommand{workspace.RustCheckCommandCheck, workspace.RustCheckCommandClippy}
	checkCmdPicker := w.welcomeSelect(cx, welcomePicker{
		id: "settings.rust.checkCommand", label: tr.SettingsRustCheckCommand, minWidth: 200,
		options: []func() string{tr.SettingsRustCheckCommandCheck, tr.SettingsRustCheckCommandClippy},
		selected: func() int {
			if read().Analyzer.CheckCommand == workspace.RustCheckCommandClippy {
				return 1
			}
			return 0
		},
		choose: func(idx int) {
			if idx >= 0 && idx < len(checkCmdValues) {
				change(func(p *workspace.RustSettings) { p.Analyzer.CheckCommand = checkCmdValues[idx] })
			}
		},
	})

	featuresInput := core.Input{
		TestID: "settings.rust.features", LabelFunc: tr.SettingsRustFeatures,
		PlaceholderFunc: tr.SettingsRustFeaturesPlaceholder,
		Value:           func() string { return read().Analyzer.Features },
		Disabled:        func() bool { return read().Analyzer.AllFeatures },
		NoAutoCorrect:   true,
		OnChange:        func(text string) { change(func(p *workspace.RustSettings) { p.Analyzer.Features = text }) },
		Style:           core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4, FontFamily: codeFont, FlexGrow: 1, FlexBasis: core.Pt(220), MinWidth: core.Pt(140)},
		StyleFunc:       func() core.Style { return settingsFieldStyle(cx) },
	}

	heading := settingsSectionTitle(cx, tr.SettingsRustToolchainSection)
	heading.Style.Margin.Top = 1

	return settingsPageWithHeader(rustSettingsPage,
		settingsBreadcrumbWithActions(cx, scope, tr.LanguagesFrameworks, tr.SettingsRust),
		heading,
		settingsRow(tr.SettingsRustToolchainLocation,
			pathRow("toolchainLocation", tr.SettingsRustToolchainLocation, tr.SettingsRustToolchainLocationPlaceholder, tr.SettingsRustChooseToolchain, false,
				func(p workspace.RustSettings) string { return p.ToolchainLocation },
				func(p *workspace.RustSettings, v string) { p.ToolchainLocation = v }, detectBtn),
			core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
				description("toolchainLocation.hint", tr.SettingsRustToolchainLocationHint),
				core.Show{When: func() bool { return hint.Get().Channel != "" }, Then: func(cx *core.Scope) core.Node {
					return core.Text{TestID: "settings.rust.hint", ContentFunc: func() string {
						h := hint.Get()
						return tr.SettingsRustHintPinned(h.Channel, h.Source)
					}, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
				}},
				core.Show{When: func() bool { return status.Get().text != "" }, Then: func(cx *core.Scope) core.Node {
					return core.Text{TestID: "settings.rust.status", Role: core.RoleStatus,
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
		settingsRow(tr.SettingsRustStandardLibrary,
			pathRow("stdlib", tr.SettingsRustStandardLibrary, tr.SettingsRustStandardLibraryPlaceholder, tr.SettingsRustChooseStdlib, false,
				func(p workspace.RustSettings) string { return p.StandardLibrary },
				func(p *workspace.RustSettings, v string) { p.StandardLibrary = v }),
			description("stdlib.hint", tr.SettingsRustStandardLibraryHint)),
		settingsSectionTitle(cx, tr.SettingsRustAnalyzerSection),
		settingsRow(tr.SettingsRustAnalyzerPath,
			pathRow("analyzerPath", tr.SettingsRustAnalyzerPath, tr.SettingsRustAnalyzerPathPlaceholder, tr.SettingsRustChooseAnalyzer, true,
				func(p workspace.RustSettings) string { return p.Analyzer.ExecutablePath },
				func(p *workspace.RustSettings, v string) { p.Analyzer.ExecutablePath = v }),
			description("analyzerPath.hint", tr.SettingsRustAnalyzerPathHint)),
		settingsCheckbox(cx, "settings.rust.checkOnSave", tr.SettingsRustCheckOnSave,
			func() bool { return read().Analyzer.CheckOnSave },
			func(v bool) { change(func(p *workspace.RustSettings) { p.Analyzer.CheckOnSave = v }) }),
		settingsRow(tr.SettingsRustCheckCommand, checkCmdPicker, nil),
		settingsCheckbox(cx, "settings.rust.checkAllTargets", tr.SettingsRustCheckAllTargets,
			func() bool { return read().Analyzer.CheckAllTargets },
			func(v bool) { change(func(p *workspace.RustSettings) { p.Analyzer.CheckAllTargets = v }) }),
		settingsCheckbox(cx, "settings.rust.allFeatures", tr.SettingsRustAllFeatures,
			func() bool { return read().Analyzer.AllFeatures },
			func(v bool) { change(func(p *workspace.RustSettings) { p.Analyzer.AllFeatures = v }) }),
		settingsRow(tr.SettingsRustFeatures,
			core.View{Style: core.Style{Direction: core.Row, Width: core.Pct(100)}, Children: []core.Node{featuresInput}},
			description("features.hint", tr.SettingsRustFeaturesHint)),
		settingsCheckbox(cx, "settings.rust.procMacro", tr.SettingsRustProcMacro,
			func() bool { return read().Analyzer.ProcMacroEnable },
			func(v bool) { change(func(p *workspace.RustSettings) { p.Analyzer.ProcMacroEnable = v }) }),
		settingsCheckbox(cx, "settings.rust.macroExpansion", tr.SettingsRustMacroExpansion,
			func() bool { return read().Analyzer.MacroExpansionEnable },
			func(v bool) { change(func(p *workspace.RustSettings) { p.Analyzer.MacroExpansionEnable = v }) }),
		settingsCheckbox(cx, "settings.rust.inlayHints", tr.SettingsRustInlayHints,
			func() bool { return read().Analyzer.InlayHintsEnable },
			func(v bool) { change(func(p *workspace.RustSettings) { p.Analyzer.InlayHintsEnable = v }) }),
		settingsSectionTitle(cx, func() string { return "Rustfmt" }),
		settingsRow(tr.SettingsRustfmtArgs,
			core.Input{
				TestID:        "settings.rust.rustfmtArgs",
				LabelFunc:     tr.SettingsRustfmtArgs,
				Placeholder:   "--edition 2021",
				Value:         func() string { return read().RustfmtArgs },
				NoAutoCorrect: true,
				OnChange:      func(v string) { change(func(p *workspace.RustSettings) { p.RustfmtArgs = v }) },
				Style:         core.Style{Height: core.Pt(28), FontFamily: codeFont, FlexGrow: 1, FlexBasis: core.Pt(240), MinWidth: core.Pt(140), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
				StyleFunc:     func() core.Style { return settingsFieldStyle(cx) },
			}, nil),
	)
}

func formatRustProbeSummary(info workspace.RustToolchainInfo) string {
	var parts []string
	if info.RustcVersion != "" {
		parts = append(parts, info.RustcVersion)
	}
	if info.CargoVersion != "" {
		parts = append(parts, info.CargoVersion)
	}
	if info.ActiveToolchain != "" {
		parts = append(parts, "toolchain: "+info.ActiveToolchain)
	}
	if info.StdlibPath != "" {
		parts = append(parts, "stdlib: "+info.StdlibPath)
	}
	if info.AnalyzerVersion != "" {
		parts = append(parts, info.AnalyzerVersion)
	}
	if len(info.Warnings) > 0 {
		parts = append(parts, "warnings: "+strings.Join(info.Warnings, "; "))
	}
	return strings.Join(parts, " · ")
}
