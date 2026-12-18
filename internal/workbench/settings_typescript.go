package workbench

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const typescriptSettingsPage = "languages.typescript"

type typescriptSettingsStore struct {
	Global   workspace.TypeScriptSettings            `json:"global"`
	Projects map[string]workspace.TypeScriptSettings `json:"projects,omitempty"`
}

type typescriptSettingsDraft struct {
	Global, Project               workspace.TypeScriptSettings
	ProjectScope, ProjectOverride bool
}

func cloneTypeScriptSettingsStore(store typescriptSettingsStore) typescriptSettingsStore {
	store.Global = workspace.NormalizeTypeScriptSettings(store.Global)
	projects := make(map[string]workspace.TypeScriptSettings, len(store.Projects))
	for root, prefs := range store.Projects {
		projects[root] = workspace.NormalizeTypeScriptSettings(prefs)
	}
	store.Projects = projects
	return store
}

func (draft typescriptSettingsDraft) active() workspace.TypeScriptSettings {
	if draft.ProjectScope {
		return draft.Project
	}
	return draft.Global
}

func (draft typescriptSettingsDraft) dirty(saved typescriptSettingsDraft) bool {
	return draft.Global != saved.Global ||
		draft.ProjectOverride != saved.ProjectOverride ||
		draft.ProjectOverride && draft.Project != saved.Project
}

func typescriptSettingsDraftEqual(a, b typescriptSettingsDraft) bool {
	return a.Global == b.Global && a.Project == b.Project &&
		a.ProjectScope == b.ProjectScope && a.ProjectOverride == b.ProjectOverride
}

func (w *workbench) typescriptSettingsDraft(root string) typescriptSettingsDraft {
	store := cloneTypeScriptSettingsStore(w.typescriptSettings.Get())
	project, overridden := store.Projects[root]
	if !overridden {
		project = store.Global
	}
	return typescriptSettingsDraft{
		Global:          store.Global,
		Project:         project,
		ProjectScope:    root != "",
		ProjectOverride: overridden,
	}
}

func (w *workbench) effectiveTypeScriptPreferences(root string) workspace.TypeScriptSettings {
	store := cloneTypeScriptSettingsStore(w.typescriptSettings.Get())
	if prefs, ok := store.Projects[root]; root != "" && ok {
		return prefs
	}
	return store.Global
}

func (w *workbench) applyTypeScriptSettings(d *settingsDialog) error {
	next, saved := d.typescript.Get(), d.savedTypeScript
	if !next.dirty(saved) {
		return nil
	}
	store := cloneTypeScriptSettingsStore(w.typescriptSettings.Get())
	if next.Global != saved.Global {
		store.Global = workspace.NormalizeTypeScriptSettings(next.Global)
	}
	if d.projectRoot != "" && (next.ProjectOverride != saved.ProjectOverride ||
		next.ProjectOverride && next.Project != saved.Project) {
		prefs := workspace.NormalizeTypeScriptSettings(next.Project)
		if !next.ProjectOverride || prefs == store.Global {
			delete(store.Projects, d.projectRoot)
		} else {
			store.Projects[d.projectRoot] = prefs
		}
	}
	if store.Projects == nil {
		store.Projects = map[string]workspace.TypeScriptSettings{}
	} else {
		store.Projects = maps.Clone(store.Projects)
	}
	if err := w.typescriptSettings.Set(store); err != nil {
		return err
	}
	scope := next.ProjectScope
	reloaded := w.typescriptSettingsDraft(d.projectRoot)
	reloaded.ProjectScope = scope
	d.savedTypeScript = reloaded
	d.typescript.Set(reloaded)
	w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
	if tree := w.project.Get(); tree != nil && tree.root != nil && (d.projectRoot == "" || tree.root.Path == d.projectRoot) {
		if w.tsWatchEnabledForProject(tree) {
			w.startTypeScriptWatch(tree)
		} else {
			w.stopTypeScriptWatch(tree)
		}
	}
	return nil
}

func (w *workbench) typescriptSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	preferences := func() workspace.TypeScriptSettings { return d.typescript.Get().active() }
	change := func(update func(*workspace.TypeScriptSettings)) {
		d.typescript.Update(func(draft typescriptSettingsDraft) typescriptSettingsDraft {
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

	discovered := core.NewSignalFunc(cx, []workspace.TypeScriptCandidate(nil), func(a, b []workspace.TypeScriptCandidate) bool {
		return slices.Equal(a, b)
	})
	projectHints := core.NewSignalFunc(cx, workspace.TypeScriptProjectHints{}, func(a, b workspace.TypeScriptProjectHints) bool {
		return a.HasTSConfig == b.HasTSConfig &&
			a.ProjectTypeScriptDir == b.ProjectTypeScriptDir &&
			a.PackageJSONVersion == b.PackageJSONVersion &&
			slices.Equal(a.TSConfigPaths, b.TSConfigPaths)
	})
	go func() {
		candidates := workspace.DiscoverTypeScriptInstallations(d.projectRoot, "", "")
		var hints workspace.TypeScriptProjectHints
		if tree := w.project.GetUntracked(); tree != nil && tree.root != nil && tree.root.Path == d.projectRoot {
			hints = tree.root.ReadTypeScriptProjectHints()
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

	cx.Effect(func() {
		d.typescript.Get()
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
			info, err := folder.ProbeTypeScriptService(ctx, prefs)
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
				status.Set(probeResult{text: tr.SettingsTypeScriptDetectedVersion(info.Version, info.ServerKind, info.ServerPath)})
			})
		}()
	}

	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.typescript", func() bool { return d.typescript.Get().ProjectScope }, func(project bool) {
			d.typescript.Update(func(draft typescriptSettingsDraft) typescriptSettingsDraft {
				draft.ProjectScope = project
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

	pathControl := func(id string, dir bool, label, placeholder func() string, read func() string, write func(string), title func() string, extra ...core.Node) core.Node {
		input := core.Input{
			TestID: "settings.typescript." + id, LabelFunc: label, PlaceholderFunc: placeholder,
			Value: read, NoAutoCorrect: true, OnChange: write,
			Style:     core.Style{Height: core.Pt(28), FontFamily: codeFont, FlexGrow: 1, FlexBasis: core.Pt(220), MinWidth: core.Pt(140), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
			StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
		}
		browse := iconButton(cx, "settings.typescript."+id+".browse", title, icons.Folder, 28, func() {
			if dir {
				cx.PickDirectories(core.PickDirectoriesOptions{Title: title(), Start: read()}, func(dirs []core.Directory, err error) {
					if err == nil && len(dirs) == 1 {
						write(dirs[0].Path)
					}
				})
				return
			}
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
		TestID: "settings.typescript.validate", TextFunc: tr.SettingsTypeScriptValidate, Variant: ui.ButtonOutline,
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
			val := item.Kind + "|" + item.Path
			options = append(options, runConfigOption[string]{
				value: val,
				label: func() string { return fmt.Sprintf("%s (%s, %s)", item.Path, item.Kind, item.Source) },
			})
		}
		picker := runConfigSelect(cx, "settings.typescript.discovered", tr.SettingsTypeScriptDiscovered,
			func() string {
				prefs := preferences()
				for _, item := range items {
					if item.Kind == "package" && item.Path == prefs.PackagePath {
						return item.Kind + "|" + item.Path
					}
					if item.Kind != "package" && item.Path == prefs.ServerPath {
						return item.Kind + "|" + item.Path
					}
				}
				return ""
			},
			func(val string) {
				if val == "" {
					change(func(p *workspace.TypeScriptSettings) {
						p.PackagePath = ""
						p.ServerPath = ""
					})
					return
				}
				kind, path, _ := strings.Cut(val, "|")
				change(func(p *workspace.TypeScriptSettings) {
					if kind == "package" {
						p.PackagePath = path
					} else {
						p.ServerPath = path
					}
				})
			},
			options...)
		return fieldRow(tr.SettingsTypeScriptDiscovered, picker, nil)
	})

	hintText := func() string {
		h := projectHints.Get()
		var parts []string
		if len(h.TSConfigPaths) > 0 {
			parts = append(parts, strings.Join(h.TSConfigPaths, ", "))
		}
		if h.PackageJSONVersion != "" {
			parts = append(parts, "package.json typescript "+h.PackageJSONVersion)
		}
		if len(parts) == 0 {
			return ""
		}
		return tr.SettingsTypeScriptProjectHint(strings.Join(parts, " • "))
	}

	projectHintNode := core.Show{When: func() bool { return hintText() != "" }, Then: func(cx *core.Scope) core.Node {
		return core.Text{
			TestID:      "settings.typescript.projectHint",
			ContentFunc: hintText,
			Style:       core.Style{FontSize: labelSize},
			StyleFunc:   ui.Colored(role(cx, "textMuted")),
		}
	}}

	statusNode := core.Show{When: func() bool { return status.Get().text != "" }, Then: func(cx *core.Scope) core.Node {
		return core.Text{
			TestID:      "settings.typescript.status",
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

	enabled := settingsCheckbox(cx, "settings.typescript.enabled", tr.SettingsTypeScriptEnable,
		func() bool { return preferences().Enabled },
		func(on bool) { change(func(p *workspace.TypeScriptSettings) { p.Enabled = on }) })
	serviceDisabled := func() bool { return !preferences().Enabled }

	showProjectErrors := settingsDependentCheckbox(cx,
		settingsCheckbox(cx, "settings.typescript.showProjectErrors", tr.SettingsTypeScriptShowProjectErrors,
			func() bool { return preferences().ShowProjectErrors },
			func(on bool) { change(func(p *workspace.TypeScriptSettings) { p.ShowProjectErrors = on }) }),
		serviceDisabled)
	recompileOnChanges := settingsDependentCheckbox(cx,
		settingsCheckbox(cx, "settings.typescript.recompileOnChanges", tr.SettingsTypeScriptRecompileOnChanges,
			func() bool { return preferences().RecompileOnChanges },
			func(on bool) { change(func(p *workspace.TypeScriptSettings) { p.RecompileOnChanges = on }) }),
		serviceDisabled)
	autoImports := settingsDependentCheckbox(cx,
		settingsCheckbox(cx, "settings.typescript.autoImports", tr.SettingsTypeScriptAutoImports,
			func() bool { return preferences().AutoImports },
			func(on bool) { change(func(p *workspace.TypeScriptSettings) { p.AutoImports = on }) }),
		serviceDisabled)
	inlayHints := settingsDependentCheckbox(cx,
		settingsCheckbox(cx, "settings.typescript.inlayHints", tr.SettingsTypeScriptInlayHints,
			func() bool { return preferences().InlayHints },
			func(on bool) { change(func(p *workspace.TypeScriptSettings) { p.InlayHints = on }) }),
		serviceDisabled)

	optionsInput := core.Input{
		TestID: "settings.typescript.options", LabelFunc: tr.SettingsTypeScriptOptions,
		PlaceholderFunc: tr.SettingsTypeScriptOptionsPlaceholder, NoAutoCorrect: true,
		Value:     func() string { return preferences().Options },
		OnChange:  func(s string) { change(func(p *workspace.TypeScriptSettings) { p.Options = s }) },
		Style:     core.Style{Height: core.Pt(28), FontFamily: codeFont, FlexGrow: 1, MinWidth: core.Pt(180), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
		StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
	}
	vueVersionInput := core.Input{
		TestID: "settings.typescript.vueVersion", LabelFunc: tr.SettingsTypeScriptVueVersion,
		PlaceholderFunc: tr.SettingsTypeScriptVueVersionPlaceholder, NoAutoCorrect: true,
		Value:     func() string { return preferences().VueServerVersion },
		OnChange:  func(s string) { change(func(p *workspace.TypeScriptSettings) { p.VueServerVersion = s }) },
		Style:     core.Style{Height: core.Pt(28), FontFamily: codeFont, FlexGrow: 1, MinWidth: core.Pt(180), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
		StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
	}
	showLogBtn := ui.Button{
		TestID: "settings.typescript.showLog", TextFunc: tr.TsShowServerLog, Variant: ui.ButtonOutline,
		Style: core.Style{Height: core.Pt(28), CornerRadius: 4, AlignSelf: core.AlignStart},
		OnPress: func() {
			w.showTypeScriptServerLog()
		},
	}

	heading := settingsSectionTitle(cx, tr.SettingsTypeScriptService)
	heading.Style.Margin.Top = 1
	return settingsPageWithHeader(typescriptSettingsPage,
		settingsBreadcrumbWithActions(cx, scope, tr.LanguagesFrameworks, tr.SettingsTypeScript),
		heading,
		enabled,
		discoveredRow,
		fieldRow(tr.SettingsTypeScriptPackagePath,
			pathControl("packagePath", true, tr.SettingsTypeScriptPackagePath, tr.SettingsTypeScriptPackagePlaceholder,
				func() string { return preferences().PackagePath },
				func(s string) { change(func(p *workspace.TypeScriptSettings) { p.PackagePath = s }) },
				tr.SettingsTypeScriptChoosePackage, validateBtn),
			statusNode),
		fieldRow(tr.SettingsTypeScriptServerPath,
			pathControl("serverPath", false, tr.SettingsTypeScriptServerPath, tr.SettingsTypeScriptServerPlaceholder,
				func() string { return preferences().ServerPath },
				func(s string) { change(func(p *workspace.TypeScriptSettings) { p.ServerPath = s }) },
				tr.SettingsTypeScriptChooseServer),
			nil),
		settingsSectionTitle(cx, tr.SettingsTypeScriptProject),
		fieldRow(tr.SettingsTypeScriptTSConfig,
			pathControl("tsconfig", false, tr.SettingsTypeScriptTSConfig, tr.SettingsTypeScriptTSConfigPlaceholder,
				func() string { return preferences().TSConfigPath },
				func(s string) { change(func(p *workspace.TypeScriptSettings) { p.TSConfigPath = s }) },
				tr.SettingsTypeScriptChooseTSConfig),
			projectHintNode),
		showProjectErrors,
		recompileOnChanges,
		fieldRow(tr.SettingsTypeScriptOptions, optionsInput, nil),
		settingsSectionTitle(cx, tr.SettingsTypeScriptEditorAssistance),
		autoImports,
		inlayHints,
		settingsSectionTitle(cx, tr.SettingsTypeScriptVueSection),
		fieldRow(tr.SettingsTypeScriptVueVersion, vueVersionInput, nil),
		fieldRow(tr.SettingsTypeScriptVuePath,
			pathControl("vueServerPath", false, tr.SettingsTypeScriptVuePath, tr.SettingsTypeScriptVuePathPlaceholder,
				func() string { return preferences().VueServerPath },
				func(s string) { change(func(p *workspace.TypeScriptSettings) { p.VueServerPath = s }) },
				tr.SettingsTypeScriptChooseVueServer),
			nil),
		showLogBtn,
	)
}

func typescriptPageSearchTerms(tr locales.Messages) []string {
	en := locales.In("en")
	return []string{
		tr.SettingsTypeScript(), en.SettingsTypeScript(),
		tr.SettingsTypeScriptService(), en.SettingsTypeScriptService(),
		tr.SettingsTypeScriptEnable(), en.SettingsTypeScriptEnable(),
		tr.SettingsTypeScriptPackagePath(), en.SettingsTypeScriptPackagePath(),
		tr.SettingsTypeScriptServerPath(), en.SettingsTypeScriptServerPath(),
		tr.SettingsTypeScriptTSConfig(), en.SettingsTypeScriptTSConfig(),
		tr.SettingsTypeScriptShowProjectErrors(), en.SettingsTypeScriptShowProjectErrors(),
		tr.SettingsTypeScriptRecompileOnChanges(), en.SettingsTypeScriptRecompileOnChanges(),
		tr.SettingsTypeScriptAutoImports(), en.SettingsTypeScriptAutoImports(),
		tr.SettingsTypeScriptInlayHints(), en.SettingsTypeScriptInlayHints(),
		"typescript", "tsserver", "typescript-language-server", "tsc", "tsconfig.json", "node_modules", "vue", "volar", "vue-language-server",
	}
}
