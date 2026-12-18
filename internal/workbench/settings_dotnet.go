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

const dotnetSettingsPage = "languages.dotnet"

type dotnetSettings struct {
	Global   workspace.DotnetSettings
	Projects map[string]workspace.DotnetSettings
}

type dotnetSettingsDraft struct {
	Global, Project               workspace.DotnetSettings
	ProjectScope, ProjectOverride bool
}

func defaultDotnetSettingsState() dotnetSettings {
	return dotnetSettings{
		Global:   workspace.DefaultDotnetSettings(),
		Projects: make(map[string]workspace.DotnetSettings),
	}
}

func cloneDotnetSettingsState(settings dotnetSettings) dotnetSettings {
	settings.Global = workspace.NormalizeDotnetSettings(settings.Global)
	settings.Projects = maps.Clone(settings.Projects)
	if settings.Projects == nil {
		settings.Projects = make(map[string]workspace.DotnetSettings)
	}
	for root, prefs := range settings.Projects {
		settings.Projects[root] = workspace.NormalizeDotnetSettings(prefs)
	}
	return settings
}

func (w *workbench) dotnetSettingsDraft(root string) dotnetSettingsDraft {
	settings := cloneDotnetSettingsState(w.dotnetPreferences.Get())
	project, overridden := settings.Projects[root]
	if !overridden {
		project = settings.Global
	}
	return dotnetSettingsDraft{
		Global:          settings.Global,
		Project:         project,
		ProjectScope:    root != "",
		ProjectOverride: overridden,
	}
}

func (draft dotnetSettingsDraft) dirty(saved dotnetSettingsDraft) bool {
	return draft.Global != saved.Global || draft.ProjectOverride != saved.ProjectOverride ||
		draft.ProjectOverride && draft.Project != saved.Project
}

func dotnetSettingsDraftEqual(a, b dotnetSettingsDraft) bool {
	return a.Global == b.Global && a.Project == b.Project &&
		a.ProjectScope == b.ProjectScope && a.ProjectOverride == b.ProjectOverride
}

func (w *workbench) effectiveDotnetSettings(root string) workspace.DotnetSettings {
	settings := cloneDotnetSettingsState(w.dotnetPreferences.Get())
	if prefs, ok := settings.Projects[root]; root != "" && ok {
		return prefs
	}
	return settings.Global
}

func (w *workbench) applyDotnetSettings(d *settingsDialog) error {
	next, saved := d.dotnet.Get(), d.savedDotnet
	if !next.dirty(saved) {
		return nil
	}
	settings := cloneDotnetSettingsState(w.dotnetPreferences.Get())
	if next.Global != saved.Global {
		settings.Global = workspace.NormalizeDotnetSettings(next.Global)
	}
	if d.projectRoot != "" && (next.ProjectOverride != saved.ProjectOverride ||
		next.ProjectOverride && next.Project != saved.Project) {
		prefs := workspace.NormalizeDotnetSettings(next.Project)
		if !next.ProjectOverride || prefs == settings.Global {
			delete(settings.Projects, d.projectRoot)
		} else {
			settings.Projects[d.projectRoot] = prefs
		}
	}
	if err := w.dotnetPreferences.Set(settings); err != nil {
		return err
	}
	d.savedDotnet = w.dotnetSettingsDraft(d.projectRoot)
	d.dotnet.Set(d.savedDotnet)
	w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
	return nil
}

func dotnetSettingsSearchTerms(tr, en locales.Messages) []string {
	return []string{
		tr.SettingsDotnet(), en.SettingsDotnet(),
		tr.SettingsDotnetCLIPath(), en.SettingsDotnetCLIPath(),
		tr.SettingsDotnetSDKVersion(), en.SettingsDotnetSDKVersion(),
		tr.SettingsDotnetBuildConfiguration(), en.SettingsDotnetBuildConfiguration(),
		tr.SettingsDotnetRestoreOnLoad(), en.SettingsDotnetRestoreOnLoad(),
		"dotnet", ".net", "csharp", "fsharp", "csproj", "sln", "slnx", "global.json", "sdk", "nuget", "restore",
	}
}

func (w *workbench) dotnetSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	read := func() workspace.DotnetSettings {
		draft := d.dotnet.Get()
		if draft.ProjectScope {
			return draft.Project
		}
		return draft.Global
	}
	change := func(update func(*workspace.DotnetSettings)) {
		d.dotnet.Update(func(draft dotnetSettingsDraft) dotnetSettingsDraft {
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
		scope = settingsScopeButtons(cx, "settings.dotnet", func() bool { return d.dotnet.Get().ProjectScope }, func(project bool) {
			d.dotnet.Update(func(draft dotnetSettingsDraft) dotnetSettingsDraft {
				draft.ProjectScope = project
				return draft
			})
		})
	}

	detectedSDKs := core.NewSignalFunc(cx, []string(nil), slices.Equal)
	globalPin := core.NewSignal(cx, (*workspace.DotnetGlobalJSON)(nil))
	if tree := w.project.Get(); tree != nil && tree.root.Path == d.projectRoot {
		rootFolder := tree.root
		go func() {
			pin, _ := rootFolder.ReadDotnetGlobalJSON()
			cx.Post(func() {
				if w.settings == d {
					globalPin.Set(pin)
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
			var info workspace.DotnetToolchainInfo
			var err error
			if folder != nil {
				info, err = folder.DetectDotnetToolchain(ctx, snapshot)
			} else {
				info, err = workspace.DetectDotnetToolchainGlobal(ctx, snapshot)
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
				versions := make([]string, 0, len(info.SDKs))
				for _, sdk := range info.SDKs {
					versions = append(versions, sdk.Version)
				}
				detectedSDKs.Set(versions)
				status.Set(probeState{text: formatDotnetProbeSummary(info)})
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
		return core.Text{TestID: "settings.dotnet." + id, ContentFunc: label, Style: core.Style{FontSize: labelSize, MaxWidth: core.Pt(560)},
			StyleFunc: ui.Colored(role(cx, "textMuted"))}
	}

	cliInput := core.Input{
		TestID: "settings.dotnet.cliPath", LabelFunc: tr.SettingsDotnetCLIPath,
		PlaceholderFunc: tr.SettingsDotnetCLIPathPlaceholder,
		Value:           func() string { return read().CLIPath }, NoAutoCorrect: true,
		OnChange:  func(text string) { change(func(p *workspace.DotnetSettings) { p.CLIPath = text }) },
		Style:     core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4, FontFamily: codeFont, FlexGrow: 1, FlexBasis: core.Pt(220), MinWidth: core.Pt(140)},
		StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
	}
	browseCLI := iconButton(cx, "settings.dotnet.cliPath.browse", tr.SettingsDotnetChooseCLI, icons.Folder, 28, func() {
		cx.PickFiles(core.PickFilesOptions{Title: tr.SettingsDotnetChooseCLI(), Start: read().CLIPath}, func(files []core.File, err error) {
			if err == nil && len(files) == 1 {
				change(func(p *workspace.DotnetSettings) { p.CLIPath = files[0].Path })
			}
		})
	})
	detectBtn := ui.Button{
		TestID: "settings.dotnet.detect", TextFunc: tr.SettingsDotnetDetect, Variant: ui.ButtonOutline,
		Style:    core.Style{Height: core.Pt(28), MinWidth: core.Pt(72), CornerRadius: 4, FlexShrink: core.NoShrink},
		Disabled: func() bool { return probing.Get() || d.busy.Get() },
		OnPress:  detect,
	}

	sdkPicker := core.Dynamic(func(cx *core.Scope) core.Node {
		values := []string{""}
		labels := []func() string{tr.SettingsDotnetSDKAutomatic}
		for _, ver := range detectedSDKs.Get() {
			v := ver
			if !slices.Contains(values, v) {
				values = append(values, v)
				labels = append(labels, func() string { return v })
			}
		}
		if current := read().SDKVersion; current != "" && !slices.Contains(values, current) {
			v := current
			values = append(values, v)
			labels = append(labels, func() string { return v })
		}
		return w.welcomeSelect(cx, welcomePicker{
			id: "settings.dotnet.sdkVersion", label: tr.SettingsDotnetSDKVersion, minWidth: 220,
			options: labels,
			selected: func() int {
				idx := slices.Index(values, read().SDKVersion)
				if idx < 0 {
					return 0
				}
				return idx
			},
			choose: func(idx int) {
				if idx >= 0 && idx < len(values) {
					change(func(p *workspace.DotnetSettings) { p.SDKVersion = values[idx] })
				}
			},
		})
	})

	configValues := []workspace.DotnetBuildConfiguration{workspace.DotnetConfigurationDebug, workspace.DotnetConfigurationRelease}
	configPicker := w.welcomeSelect(cx, welcomePicker{
		id: "settings.dotnet.configuration", label: tr.SettingsDotnetBuildConfiguration, minWidth: 160,
		options: []func() string{tr.SettingsDotnetConfigurationDebug, tr.SettingsDotnetConfigurationRelease},
		selected: func() int {
			if read().BuildConfiguration == workspace.DotnetConfigurationRelease {
				return 1
			}
			return 0
		},
		choose: func(idx int) {
			if idx >= 0 && idx < len(configValues) {
				change(func(p *workspace.DotnetSettings) { p.BuildConfiguration = configValues[idx] })
			}
		},
	})

	restoreCheck := settingsCheckboxHint(cx, settingsCheckbox(cx, "settings.dotnet.restoreOnLoad", tr.SettingsDotnetRestoreOnLoad,
		func() bool { return read().RestoreOnLoad },
		func(v bool) { change(func(p *workspace.DotnetSettings) { p.RestoreOnLoad = v }) }),
		tr.SettingsDotnetRestoreOnLoadHint)

	heading := settingsSectionTitle(cx, tr.SettingsDotnetSDKSection)
	heading.Style.Margin.Top = 1

	fields := []core.Node{
		heading,
		settingsRow(tr.SettingsDotnetCLIPath,
			core.View{Style: core.Style{Direction: core.Row, Gap: 6, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
				Children: []core.Node{cliInput, browseCLI, detectBtn}},
			core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
				description("cliPath.hint", tr.SettingsDotnetCLIPathHint),
				core.Show{When: func() bool { pin := globalPin.Get(); return pin != nil && pin.Version != "" }, Then: func(cx *core.Scope) core.Node {
					return core.Text{TestID: "settings.dotnet.globalJSON", ContentFunc: func() string {
						pin := globalPin.Get()
						if pin == nil {
							return ""
						}
						return tr.SettingsDotnetGlobalJSONPin(pin.Version)
					}, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
				}},
				core.Show{When: func() bool { return status.Get().text != "" }, Then: func(cx *core.Scope) core.Node {
					return core.Text{TestID: "settings.dotnet.status", Role: core.RoleStatus,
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
		settingsRow(tr.SettingsDotnetSDKVersion, sdkPicker, nil),
		settingsSectionTitle(cx, tr.SettingsDotnetBuildSection),
		settingsRow(tr.SettingsDotnetBuildConfiguration, configPicker, nil),
		restoreCheck,
	}

	if tree := w.project.Get(); tree != nil && tree.root.Path == d.projectRoot {
		vulnReport := core.NewSignal(cx, (*workspace.DotnetVulnerabilityReport)(nil))
		vulnBusy := core.NewSignal(cx, false)
		vulnErr := core.NewSignal(cx, "")
		pinStatus := core.NewSignal(cx, "")

		runVulnAudit := func() {
			if !tree.trusted.Get() {
				vulnErr.Set(tr.ProjectRestricted())
				return
			}
			vulnBusy.Set(true)
			vulnErr.Set("")
			snapshot := read()
			target := tree.dotnetModel.Get().DefaultBuildTarget()
			folder := tree.root
			go func() {
				ctx, cancel := context.WithTimeout(cx.Context(), 15*time.Second)
				defer cancel()
				report, err := folder.RunDotnetVulnerabilityAudit(ctx, snapshot, target)
				cx.Post(func() {
					if w.settings != d {
						return
					}
					vulnBusy.Set(false)
					if err != nil {
						vulnErr.Set(err.Error())
						return
					}
					copyReport := report
					vulnReport.Set(&copyReport)
				})
			}()
		}

		pinSDKBtn := ui.Button{
			TestID: "settings.dotnet.pinGlobalJSON", TextFunc: tr.SettingsDotnetPinGlobalJSON, Variant: ui.ButtonOutline,
			Style: core.Style{Height: core.Pt(26), CornerRadius: 4},
			Disabled: func() bool {
				return strings.TrimSpace(read().SDKVersion) == "" || d.busy.Get()
			},
			OnPress: func() {
				ver := strings.TrimSpace(read().SDKVersion)
				if ver == "" {
					return
				}
				if err := tree.root.WriteDotnetGlobalJSON(ver, "latestFeature"); err != nil {
					pinStatus.Set(err.Error())
					return
				}
				globalPin.Set(&workspace.DotnetGlobalJSON{Version: ver, RollForward: "latestFeature"})
				pinStatus.Set(tr.SettingsDotnetGlobalJSONPin(ver))
			},
		}

		auditBtn := ui.Button{
			TestID:   "settings.dotnet.auditVulnerable",
			TextFunc: tr.SettingsDotnetAuditVulnerable,
			Variant:  ui.ButtonOutline,
			Style:    core.Style{Height: core.Pt(26), CornerRadius: 4},
			Disabled: func() bool { return vulnBusy.Get() || d.busy.Get() },
			OnPress:  runVulnAudit,
		}

		fields = append(fields,
			core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
				pinSDKBtn,
				core.Show{When: func() bool { return pinStatus.Get() != "" }, Then: func(cx *core.Scope) core.Node {
					return core.Text{TestID: "settings.dotnet.pinStatus", ContentFunc: pinStatus.Get,
						Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "success"))}
				}},
			}},
			settingsSectionTitle(cx, tr.SettingsDotnetWorkspaceSection),
			core.Dynamic(func(cx *core.Scope) core.Node {
				model := tree.dotnetModel.Get()
				if !model.HasDotnet() {
					return core.Text{TestID: "settings.dotnet.workspace.empty", ContentFunc: tr.SettingsDotnetNoProjects,
						Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
				}
				var rows []core.Node
				for _, sln := range model.Solutions {
					rows = append(rows, core.Text{
						Content: tr.SettingsDotnetSolutionSummary(sln.Path, strconv.Itoa(len(sln.Projects)), strconv.Itoa(len(sln.Folders))),
						Style:   core.Style{FontSize: labelSize, FontFamily: codeFont},
					})
				}
				for _, proj := range model.Projects {
					tfms := strings.Join(proj.TargetFrameworks, ", ")
					if tfms == "" {
						tfms = tr.SettingsDotnetUnspecified()
					}
					kind := proj.OutputType
					if kind == "" {
						kind = tr.SettingsDotnetLibrary()
					}
					if proj.IsTestProject {
						kind += ", Test"
					}
					rows = append(rows, core.Text{
						Content: fmt.Sprintf("Project: %s [%s · %s · %d pkgs · %d refs]",
							proj.Path, tfms, kind, len(proj.PackageReferences), len(proj.ProjectReferences)),
						Style: core.Style{FontSize: labelSize, FontFamily: codeFont},
					})
				}
				if len(model.NuGetSources) > 0 {
					rows = append(rows, core.Text{
						TestID:  "settings.dotnet.nugetSources",
						Content: fmt.Sprintf("NuGet Sources (%d):", len(model.NuGetSources)),
						Style:   core.Style{FontSize: labelSize, FontWeight: ui.Semibold, Padding: core.Edges{Top: 4}},
					})
					for _, src := range model.NuGetSources {
						rows = append(rows, core.Text{
							Content: fmt.Sprintf("  %s → %s", src.Name, src.Value),
							Style:   core.Style{FontSize: labelSize, FontFamily: codeFont},
						})
					}
				}
				if model.ManagePackageVersionsCentrally {
					rows = append(rows, core.Text{
						TestID:  "settings.dotnet.cpm",
						Content: fmt.Sprintf("Central Package Management (Directory.Packages.props): %d PackageVersion entries", len(model.CentralPackages)),
						Style:   core.Style{FontSize: labelSize, FontFamily: codeFont, Padding: core.Edges{Top: 4}},
					})
				}
				if len(model.LaunchProfiles) > 0 {
					names := make([]string, 0, len(model.LaunchProfiles))
					for _, lp := range model.LaunchProfiles {
						names = append(names, lp.Name)
					}
					rows = append(rows, core.Text{
						TestID:  "settings.dotnet.launchSettings",
						Content: "launchSettings.json profiles: " + strings.Join(names, ", "),
						Style:   core.Style{FontSize: labelSize, FontFamily: codeFont},
					})
				}
				return core.View{TestID: "settings.dotnet.workspace", Style: core.Style{Gap: 4}, Children: rows}
			}),
			settingsSectionTitle(cx, tr.SettingsDotnetNuGetAuditSection),
			auditBtn,
			core.Dynamic(func(cx *core.Scope) core.Node {
				if errText := vulnErr.Get(); errText != "" {
					return core.Text{TestID: "settings.dotnet.audit.error", Content: errText,
						Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "danger"))}
				}
				rep := vulnReport.Get()
				if rep == nil {
					return nil
				}
				if len(rep.Packages) == 0 {
					return core.Text{TestID: "settings.dotnet.audit.clean", ContentFunc: tr.SettingsDotnetNoVulnerabilities,
						Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "success"))}
				}
				items := make([]core.Node, 0, len(rep.Packages))
				for idx, vp := range rep.Packages {
					items = append(items, core.Text{
						TestID:  fmt.Sprintf("settings.dotnet.audit.item.%d", idx),
						Content: fmt.Sprintf("[%s] %s %s (%s · %s)", vp.Severity, vp.ID, vp.ResolvedVersion, vp.Project, vp.Framework),
						Style:   core.Style{FontSize: labelSize, FontFamily: codeFont},
						StyleFunc: ui.Colored(role(cx, "danger")),
					})
				}
				return core.View{TestID: "settings.dotnet.audit.results", Style: core.Style{Gap: 2}, Children: items}
			}),
		)
	}

	return settingsPageWithHeader(dotnetSettingsPage,
		settingsBreadcrumbWithActions(cx, scope, tr.LanguagesFrameworks, tr.SettingsDotnet),
		fields...)
}

func formatDotnetProbeSummary(info workspace.DotnetToolchainInfo) string {
	var parts []string
	if info.SelectedSDK != "" {
		parts = append(parts, "SDK "+info.SelectedSDK)
	} else if info.Version != "" {
		parts = append(parts, "SDK "+info.Version)
	}
	if len(info.SDKs) > 0 {
		parts = append(parts, fmt.Sprintf("%d SDKs installed", len(info.SDKs)))
	}
	if info.GlobalJSON != nil && info.GlobalJSON.Version != "" {
		if info.GlobalMatched {
			parts = append(parts, "global.json matched ("+info.GlobalJSON.Version+")")
		} else {
			parts = append(parts, "global.json pinned ("+info.GlobalJSON.Version+")")
		}
	}
	if len(info.Warnings) > 0 {
		parts = append(parts, "warnings: "+strings.Join(info.Warnings, "; "))
	}
	return strings.Join(parts, " · ")
}
