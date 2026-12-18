package workbench

import (
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	goSettingsPage  = "languages.go"
	goBuildTagsPage = "languages.go.buildTags"
	goModulesPage   = "languages.go.modules"
)

type goSDKPreferences struct {
	Root, Path string
	Gofumpt    bool
}

type goProjectPreferences struct {
	BuildTags   workspace.GoBuildTags
	Modules     workspace.GoModules
	SDK         goSDKPreferences
	OverrideSDK bool
}

type goSettingsDraft struct {
	Global, Project goSDKPreferences
	Tags            workspace.GoBuildTags
	Modules         workspace.GoModules
	OverrideSDK     bool
	ProjectScope    bool
}

func (d goSettingsDraft) changes(saved goSettingsDraft) bool {
	d.ProjectScope = saved.ProjectScope
	return d != saved
}

func (d goSettingsDraft) sdk() goSDKPreferences {
	if d.ProjectScope && d.OverrideSDK {
		return d.Project
	}
	return d.Global
}

func (w *workbench) goProjectSettings(root string) workspace.GoSettings {
	project, global := w.goProjects.Get()[root], w.goSDKPreferences.Get()
	if project.OverrideSDK {
		global = project.SDK
	}
	return workspace.GoSettings{BuildTags: project.BuildTags, Modules: project.Modules, GoRoot: global.Root, GoPath: global.Path, Gofumpt: global.Gofumpt}
}

func (w *workbench) goSettingsDraft(root string) goSettingsDraft {
	project := w.goProjects.Get()[root]
	return goSettingsDraft{Global: w.goSDKPreferences.Get(), Project: project.SDK, Tags: project.BuildTags, Modules: project.Modules,
		OverrideSDK: project.OverrideSDK, ProjectScope: root != ""}
}

func (w *workbench) applyGoSettings(d *settingsDialog) error {
	next, saved := d.goSettings.Get(), d.savedGoSettings
	if !next.changes(saved) {
		return nil
	}
	if next.Global != saved.Global {
		if err := w.goSDKPreferences.Set(next.Global); err != nil {
			return err
		}
		d.savedGoSettings.Global = next.Global
	}
	if d.projectRoot != "" && (next.Project != saved.Project || next.Tags != saved.Tags || next.Modules != saved.Modules || next.OverrideSDK != saved.OverrideSDK) {
		project := goProjectPreferences{BuildTags: next.Tags, Modules: next.Modules, SDK: next.Project, OverrideSDK: next.OverrideSDK}
		if err := w.goProjects.Update(func(old map[string]goProjectPreferences) map[string]goProjectPreferences {
			projects := make(map[string]goProjectPreferences, len(old)+1)
			maps.Copy(projects, old)
			if project == (goProjectPreferences{}) {
				delete(projects, d.projectRoot)
			} else {
				projects[d.projectRoot] = project
			}
			return projects
		}); err != nil {
			return err
		}
	}
	d.savedGoSettings = next
	return nil
}

func (w *workbench) watchGoSettings(cx *core.Scope, tree *projectTree) {
	cx.Effect(func() {
		prefs := w.goProjectSettings(tree.root.Path)
		if reflect.DeepEqual(prefs, tree.root.GoSettings()) {
			return
		}
		tree.root.SetGoSettings(prefs)
		if slices.Contains(tree.expanded.Get(), externalLibrariesRootID) {
			tree.readGoSDKVersion()
		}
		if session := tree.goService.GetUntracked(); session != nil {
			select {
			case <-session.settings:
			default:
			}
			session.settings <- prefs
		}
	})
}

func (w *workbench) goSDKSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	draft := d.goSettings
	change := func(update func(*goSDKPreferences)) {
		draft.Update(func(p goSettingsDraft) goSettingsDraft {
			if p.ProjectScope {
				p.Project = p.sdk()
				update(&p.Project)
				p.OverrideSDK = p.Project != p.Global
				if !p.OverrideSDK {
					p.Project = goSDKPreferences{}
				}
			} else {
				update(&p.Global)
			}
			return p
		})
	}
	root := func() string { return draft.Get().sdk().Root }
	path := func() string { return draft.Get().sdk().Path }
	browse := func(id string, title func() string, value func() string, choose func(string)) core.Node {
		return iconButton(cx, id, title, icons.Folder, 28, func() {
			cx.PickDirectories(core.PickDirectoriesOptions{Title: title(), Start: value()}, func(dirs []core.Directory, err error) {
				if err == nil && len(dirs) == 1 {
					choose(dirs[0].Path)
				}
			})
		})
	}
	chooseRoot := func(s string) { change(func(p *goSDKPreferences) { p.Root = s }) }
	choosePath := func(s string) { change(func(p *goSDKPreferences) { p.Path = s }) }
	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.go", func() bool { return draft.Get().ProjectScope }, func(project bool) {
			draft.Update(func(p goSettingsDraft) goSettingsDraft { p.ProjectScope = project; return p })
		})
	}
	heading := settingsSectionTitle(cx, tr.SettingsGOROOT)
	heading.Style.Margin.Top = 1
	return settingsPageWithHeader("settings.go", settingsBreadcrumbWithActions(cx, scope, tr.LanguagesFrameworks, tr.SettingsGo),
		heading,
		labeledField(130, tr.SettingsGOROOT, goSettingsInput(cx, "settings.go.root", tr.SettingsGOROOT, tr.SettingsGoOnPath, root, chooseRoot),
			browse("settings.go.browseRoot", tr.SettingsChooseGOROOT, root, chooseRoot)),
		goSettingsHint(cx, tr.SettingsGOROOTHint),
		settingsSectionTitle(cx, tr.SettingsGOPATH),
		labeledField(130, tr.SettingsProjectGOPATH, goSettingsInput(cx, "settings.go.path", tr.SettingsProjectGOPATH, func() string { return "go env GOPATH" }, path, choosePath),
			browse("settings.go.browsePath", tr.SettingsChooseGOPATH, path, choosePath)),
		settingsSectionTitle(cx, tr.SettingsGoFormatting),
		settingsCheckboxHint(cx, settingsCheckbox(cx, "settings.go.gofumpt", tr.SettingsGofumpt,
			func() bool { return draft.Get().sdk().Gofumpt },
			func(enabled bool) { change(func(p *goSDKPreferences) { p.Gofumpt = enabled }) }), tr.SettingsGofumptHint),
	)
}

func goSettingsInput(cx *core.Scope, id string, label, placeholder, value func() string, change func(string)) core.Node {
	return core.Input{TestID: id, LabelFunc: label, PlaceholderFunc: placeholder, Value: value, OnChange: change, NoAutoCorrect: true,
		Style: core.Style{Width: core.Pt(240), MaxWidth: core.Pct(100), Height: core.Pt(28), Padding: core.Symmetric(0, 8),
			BorderWidth: 1, CornerRadius: 4},
		StyleFunc: func() core.Style { return settingsFieldStyle(cx) }}
}

func goSettingsHint(cx *core.Scope, label func() string) core.Node {
	return core.Text{ContentFunc: label, Style: core.Style{FontSize: labelSize, Margin: core.Edges{Left: 142}},
		StyleFunc: ui.Colored(role(cx, "textMuted"))}
}

func (w *workbench) goBuildTagsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	path := []func() string{tr.LanguagesFrameworks, tr.SettingsGo, tr.SettingsGoBuildTags}
	if d.projectRoot == "" {
		return settingsPage(cx, "settings.goBuildTags", path, core.Text{ContentFunc: tr.SettingsGoBuildTagsNeedsProject})
	}
	draft := d.goSettings
	update := func(field func(*workspace.GoBuildTags) *string, s string) {
		draft.Update(func(p goSettingsDraft) goSettingsDraft { *field(&p.Tags) = s; return p })
	}
	picker := func(id string, label func() string, field func(*workspace.GoBuildTags) *string, values []string, names []func() string) core.Node {
		values = append([]string{""}, values...)
		names = append([]func() string{tr.SettingsAutomatic}, names...)
		if len(names) != len(values) {
			for _, value := range values[1:] {
				names = append(names, func() string { return value })
			}
		}
		return labeledField(142, label, w.welcomeSelect(cx, welcomePicker{
			id: "settings.goBuildTags." + id, label: label, minWidth: 160, options: names,
			selected: func() int { state := draft.Get(); return max(0, slices.Index(values, *field(&state.Tags))) },
			choose:   func(index int) { update(field, values[index]) },
		}))
	}
	field := func(id string, label func() string, placeholder string, get func(*workspace.GoBuildTags) *string) core.Node {
		return labeledField(142, label, goSettingsInput(cx, "settings.goBuildTags."+id, label, func() string { return placeholder },
			func() string { state := draft.Get(); return *get(&state.Tags) }, func(s string) { update(get, s) }))
	}
	return settingsPage(cx, "settings.goBuildTags", path,
		picker("os", tr.SettingsGoOperatingSystem, func(tags *workspace.GoBuildTags) *string { return &tags.OS },
			strings.Fields("aix android darwin dragonfly freebsd illumos ios js linux netbsd openbsd plan9 solaris wasip1 windows"), nil),
		picker("arch", tr.SettingsGoArchitecture, func(tags *workspace.GoBuildTags) *string { return &tags.Arch },
			strings.Fields("386 amd64 arm arm64 loong64 mips mipsle mips64 mips64le ppc64 ppc64le riscv64 s390x wasm"), nil),
		field("version", tr.SettingsGoVersion, "go1.22", func(tags *workspace.GoBuildTags) *string { return &tags.Version }),
		picker("compiler", tr.SettingsGoCompiler, func(tags *workspace.GoBuildTags) *string { return &tags.Compiler }, []string{"gc", "gccgo"}, nil),
		picker("cgo", tr.SettingsGoCGO, func(tags *workspace.GoBuildTags) *string { return &tags.Cgo }, []string{"1", "0"},
			[]func() string{tr.SettingsEnabled, tr.SettingsDisabled}),
		field("custom", tr.SettingsGoCustomTags, "integration debug", func(tags *workspace.GoBuildTags) *string { return &tags.Custom }),
		field("experiments", tr.SettingsGoExperiments, "loopvar,rangefunc", func(tags *workspace.GoBuildTags) *string { return &tags.Experiments }),
	)
}

func goModulesSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	path := []func() string{tr.LanguagesFrameworks, tr.SettingsGo, tr.SettingsGoModules}
	if d.projectRoot == "" {
		return settingsPage(cx, "settings.goModules", path, core.Text{ContentFunc: tr.SettingsGoModulesNeedsProject})
	}
	draft := d.goSettings
	vendor := settingsCheckbox(cx, "settings.goModules.vendor", tr.SettingsGoAutoVendor,
		func() bool { return !draft.Get().Modules.DisableAutoVendor },
		func(enabled bool) {
			draft.Update(func(p goSettingsDraft) goSettingsDraft { p.Modules.DisableAutoVendor = !enabled; return p })
		})
	fields := []core.Node{vendor}
	for i, key := range workspace.GoModuleEnvironmentKeys {
		label := func() string { return key }
		fields = append(fields, labeledField(142, label, goSettingsInput(cx, "settings.goModules."+key, label, tr.SettingsInheritEnvironment,
			func() string { return draft.Get().Modules.Env[i] }, func(value string) {
				draft.Update(func(p goSettingsDraft) goSettingsDraft { p.Modules.Env[i] = value; return p })
			})))
	}
	return settingsPage(cx, "settings.goModules", path, fields...)
}
