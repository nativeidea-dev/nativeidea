package workbench

import (
	"context"
	"maps"
	"path/filepath"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const jsRuntimeSettingsPage = "languages.javascript"

type jsRuntimeSettings struct {
	Global   workspace.JSRuntimeSettings
	Projects map[string]workspace.JSRuntimeSettings
}

type jsRuntimeSettingsDraft struct {
	Global, Project               workspace.JSRuntimeSettings
	ProjectScope, ProjectOverride bool
}

func defaultJSRuntimeSettings() jsRuntimeSettings {
	return jsRuntimeSettings{
		Global:   workspace.DefaultJSRuntimeSettings(),
		Projects: map[string]workspace.JSRuntimeSettings{},
	}
}

func cloneJSRuntimeSettings(settings jsRuntimeSettings) jsRuntimeSettings {
	settings.Global = workspace.NormalizeJSRuntimeSettings(settings.Global)
	settings.Projects = maps.Clone(settings.Projects)
	if settings.Projects == nil {
		settings.Projects = make(map[string]workspace.JSRuntimeSettings)
	}
	for root, prefs := range settings.Projects {
		settings.Projects[root] = workspace.NormalizeJSRuntimeSettings(prefs)
	}
	return settings
}

func (w *workbench) jsRuntimeSettingsDraft(root string) jsRuntimeSettingsDraft {
	settings := cloneJSRuntimeSettings(w.jsRuntimePreferences.Get())
	project, overridden := settings.Projects[root]
	if !overridden {
		project = settings.Global
	}
	return jsRuntimeSettingsDraft{
		Global:          settings.Global,
		Project:         project,
		ProjectScope:    root != "",
		ProjectOverride: overridden,
	}
}

func (draft jsRuntimeSettingsDraft) dirty(saved jsRuntimeSettingsDraft) bool {
	return draft.Global != saved.Global || draft.ProjectOverride != saved.ProjectOverride ||
		draft.ProjectOverride && draft.Project != saved.Project
}

func jsRuntimeSettingsDraftEqual(a, b jsRuntimeSettingsDraft) bool {
	return a.Global == b.Global && a.Project == b.Project &&
		a.ProjectScope == b.ProjectScope && a.ProjectOverride == b.ProjectOverride
}

func (w *workbench) effectiveJSRuntimePreferences(root string) workspace.JSRuntimeSettings {
	settings := cloneJSRuntimeSettings(w.jsRuntimePreferences.Get())
	if prefs, ok := settings.Projects[root]; root != "" && ok {
		return prefs
	}
	return settings.Global
}

func (w *workbench) effectiveJSDiscoveryOptions() workspace.JSDiscoveryOptions {
	if w.jsDiscoveryOptions != nil {
		return *w.jsDiscoveryOptions
	}
	return workspace.JSDiscoveryOptions{}
}

func (w *workbench) applyJSRuntimeSettings(d *settingsDialog) error {
	next, saved := d.jsRuntime.Get(), d.savedJSRuntime
	if !next.dirty(saved) {
		return nil
	}
	settings := cloneJSRuntimeSettings(w.jsRuntimePreferences.Get())
	if next.Global != saved.Global {
		settings.Global = workspace.NormalizeJSRuntimeSettings(next.Global)
	}
	if d.projectRoot != "" && (next.ProjectOverride != saved.ProjectOverride ||
		next.ProjectOverride && next.Project != saved.Project) {
		prefs := workspace.NormalizeJSRuntimeSettings(next.Project)
		if !next.ProjectOverride || prefs == settings.Global {
			delete(settings.Projects, d.projectRoot)
		} else {
			settings.Projects[d.projectRoot] = prefs
		}
	}
	if err := w.jsRuntimePreferences.Set(settings); err != nil {
		return err
	}
	d.savedJSRuntime = w.jsRuntimeSettingsDraft(d.projectRoot)
	d.savedJSRuntime.ProjectScope = next.ProjectScope
	d.jsRuntime.Set(d.savedJSRuntime)
	w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
	return nil
}

func (w *workbench) jsRuntimeSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	preferences := func() workspace.JSRuntimeSettings {
		draft := d.jsRuntime.Get()
		if draft.ProjectScope {
			return draft.Project
		}
		return draft.Global
	}
	change := func(update func(*workspace.JSRuntimeSettings)) {
		d.jsRuntime.Update(func(draft jsRuntimeSettingsDraft) jsRuntimeSettingsDraft {
			if draft.ProjectScope {
				if !draft.ProjectOverride {
					draft.Project = draft.Global
					draft.ProjectOverride = true
				}
				update(&draft.Project)
				draft.Project = workspace.NormalizeJSRuntimeSettings(draft.Project)
				if draft.Project == draft.Global {
					draft.ProjectOverride = false
					draft.Project = draft.Global
				}
				return draft
			}
			update(&draft.Global)
			draft.Global = workspace.NormalizeJSRuntimeSettings(draft.Global)
			return draft
		})
	}

	detectedRuntimes := core.NewSignalFunc(cx, []workspace.JSDetectedRuntime(nil), nil)
	validationText := core.NewSignal(cx, "")
	validationError := core.NewSignal(cx, false)
	validating := core.NewSignal(cx, false)
	discoveryOpts := w.effectiveJSDiscoveryOptions()

	// Discover installed runtimes off the UI engine goroutine.
	cx.Effect(func() {
		opts := discoveryOpts
		opts.ProbeVersion = false
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			found := workspace.DiscoverJSRuntimes(ctx, opts)
			cx.Post(func() {
				if ctx.Err() == nil {
					detectedRuntimes.Set(found)
				}
			})
		}()
	})

	validateRuntime := func() {
		if validating.Get() {
			return
		}
		path := strings.TrimSpace(preferences().RuntimePath)
		tree := w.project.Get()
		if path == "" {
			if found := detectedRuntimes.Get(); len(found) > 0 {
				path = found[0].Path
			}
		}
		validating.Set(true)
		validationText.Set("")
		validationError.Set(false)
		go func() {
			var (
				rt  workspace.JSDetectedRuntime
				err error
			)
			if tree != nil && tree.root != nil {
				rt, err = tree.root.ProbeJSRuntime(cx.Context(), path)
			} else {
				rt, err = workspace.ValidateJSRuntimePath(cx.Context(), path)
			}
			cx.Post(func() {
				validating.Set(false)
				if err != nil {
					validationError.Set(true)
					validationText.Set(err.Error())
					return
				}
				validationError.Set(false)
				validationText.Set(tr.SettingsJSRuntimeValid(rt.Kind, rt.Version, rt.Path))
			})
		}()
	}

	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.js", func() bool { return d.jsRuntime.Get().ProjectScope }, func(project bool) {
			d.jsRuntime.Update(func(draft jsRuntimeSettingsDraft) jsRuntimeSettingsDraft {
				draft.ProjectScope = project
				return draft
			})
		})
	}

	settingsRow := func(label func() string, control, hint core.Node) core.Node {
		children := []core.Node{control}
		if hint != nil {
			children = append(children, hint)
		}
		right := core.View{Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), MinWidth: core.Pt(0), Gap: 4},
			Children: children}
		return core.View{Style: core.Style{Direction: core.Row, Gap: 12, Width: core.Pct(100), AlignItems: core.AlignStart,
			Padding: core.Symmetric(2, 6), Margin: core.Edges{Left: -6, Right: -6}, CornerRadius: 5},
			Children: []core.Node{
				core.View{Style: core.Style{Width: core.Pt(160), FlexShrink: core.NoShrink, Padding: core.Edges{Top: 6}},
					Children: []core.Node{settingsLabel(cx, settingsLabelWithColon(cx, label))}},
				right,
			}}
	}

	description := func(id string, label func() string) core.Node {
		return core.Text{TestID: "settings.js." + id, ContentFunc: label,
			Style:     core.Style{FontSize: labelSize, MaxWidth: core.Pt(520)},
			StyleFunc: ui.Colored(role(cx, "textMuted"))}
	}

	runtimeKind := runConfigSelect(cx, "settings.js.runtimeKind", tr.SettingsJSRuntime,
		func() string { return preferences().RuntimeKind },
		func(value string) { change(func(p *workspace.JSRuntimeSettings) { p.RuntimeKind = value }) },
		runConfigOption[string]{value: workspace.JSRuntimeAuto, label: tr.SettingsJSRuntimeAuto},
		runConfigOption[string]{value: workspace.JSRuntimeNode, label: tr.SettingsJSRuntimeNode},
		runConfigOption[string]{value: workspace.JSRuntimeDeno, label: tr.SettingsJSRuntimeDeno},
		runConfigOption[string]{value: workspace.JSRuntimeBun, label: tr.SettingsJSRuntimeBun})

	runtimePathInput := core.Input{
		TestID:          "settings.js.runtimePath",
		LabelFunc:       tr.SettingsJSRuntimePath,
		PlaceholderFunc: tr.SettingsJSRuntimeAuto,
		Value:           func() string { return preferences().RuntimePath },
		NoAutoCorrect:   true,
		OnChange: func(text string) {
			validationText.Set("")
			validationError.Set(false)
			change(func(p *workspace.JSRuntimeSettings) { p.RuntimePath = text })
		},
		Style:     core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4, FontFamily: codeFont, FlexGrow: 1, FlexBasis: core.Pt(230), MinWidth: core.Pt(140)},
		StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
	}
	runtimeBrowse := iconButton(cx, "settings.js.runtimePath.browse", tr.SettingsJSChooseRuntime, icons.Folder, 28, func() {
		start := preferences().RuntimePath
		if start != "" {
			start = filepath.Dir(start)
		}
		cx.PickFiles(core.PickFilesOptions{Title: tr.SettingsJSChooseRuntime(), Start: start}, func(files []core.File, err error) {
			if err == nil && len(files) == 1 {
				change(func(p *workspace.JSRuntimeSettings) {
					p.RuntimePath = files[0].Path
					p.RuntimeKind = workspace.DetectJSRuntimeKind(files[0].Path)
				})
			}
		})
	})
	hintText := func(label func() string) core.Node {
		return core.Text{ContentFunc: label, Style: core.Style{FontSize: labelSize, MaxWidth: core.Pt(520), LineHeight: 16}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
	}
	runTargetSelect := core.Dynamic(func(cx *core.Scope) core.Node {
		targets := d.runTargets.Get().targetSet().Targets
		opts := []runConfigOption[string]{
			{value: "", label: tr.SettingsRunInTargetDefault},
			{value: "local", label: tr.SettingsRunInTargetLocal},
		}
		cur := preferences().RunTarget
		foundCur := cur == "" || cur == "local"
		for _, t := range targets {
			id, name := t.ID, t.Name
			if id == cur {
				foundCur = true
			}
			opts = append(opts, runConfigOption[string]{value: id, label: func() string { return name }})
		}
		if !foundCur {
			missing := cur
			opts = append(opts, runConfigOption[string]{value: missing, label: func() string { return missing }})
		}
		return runConfigSelect(cx, "settings.js.runTarget", tr.SettingsRunInTarget,
			func() string { return preferences().RunTarget },
			func(value string) { change(func(p *workspace.JSRuntimeSettings) { p.RunTarget = value }) },
			opts...)
	})

	runtimePathControl := core.View{
		Style:    core.Style{Direction: core.Row, Gap: 6, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), AlignItems: core.AlignCenter},
		Children: []core.Node{runtimePathInput, runtimeBrowse},
	}

	packageManagerSelect := runConfigSelect(cx, "settings.js.packageManager", tr.SettingsJSPackageManager,
		func() string { return preferences().PackageManager },
		func(value string) { change(func(p *workspace.JSRuntimeSettings) { p.PackageManager = value }) },
		runConfigOption[string]{value: workspace.JSPackageManagerAuto, label: tr.SettingsJSPackageManagerAuto},
		runConfigOption[string]{value: workspace.JSPackageManagerNPM, label: func() string { return "npm" }},
		runConfigOption[string]{value: workspace.JSPackageManagerPNPM, label: func() string { return "pnpm" }},
		runConfigOption[string]{value: workspace.JSPackageManagerYarn, label: func() string { return "yarn" }},
		runConfigOption[string]{value: workspace.JSPackageManagerBun, label: func() string { return "bun" }})

	_ = detectedRuntimes
	_ = validationText
	_ = validationError
	_ = validating
	_ = validateRuntime
	_ = description

	return settingsPageWithHeader(jsRuntimeSettingsPage,
		settingsBreadcrumbWithActions(cx, scope, tr.LanguagesFrameworks, tr.SettingsJavaScript),
		settingsRow(tr.SettingsJSRuntime, runtimeKind, hintText(tr.SettingsJSPreferredRuntimeHint)),
		settingsRow(tr.SettingsJSPackageManager, packageManagerSelect, hintText(tr.SettingsJSPackageManagerHint)),
		settingsSectionTitle(cx, tr.SettingsJSNodeSection),
		settingsRow(tr.SettingsJSNodeInterpreter, runtimePathControl, hintText(tr.SettingsJSNodeInterpreterHint)),
		settingsRow(tr.SettingsRunInTarget, runTargetSelect, nil),
	)
}

func jsRuntimePageSearchTerms(tr locales.Messages) []string {
	en := locales.In("en")
	return []string{
		tr.SettingsJavaScript(), en.SettingsJavaScript(),
		tr.SettingsJSRuntimeSection(), en.SettingsJSRuntimeSection(),
		tr.SettingsJSRuntime(), en.SettingsJSRuntime(),
		tr.SettingsJSRuntimePath(), en.SettingsJSRuntimePath(),
		tr.SettingsJSPackageManager(), en.SettingsJSPackageManager(),
		"node", "node.js", "nodejs", "deno", "bun", "npm", "pnpm", "yarn",
		"nvm", "fnm", "volta", "mise", "asdf", "package.json", "lockfile",
	}
}
