package workbench

import (
	"maps"
	"strconv"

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

	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.typescript", func() bool { return d.typescript.Get().ProjectScope }, func(project bool) {
			d.typescript.Update(func(draft typescriptSettingsDraft) typescriptSettingsDraft {
				draft.ProjectScope = project
				return draft
			})
		})
	}

	hint := func(label func() string) core.Node {
		return core.Text{ContentFunc: label, Style: core.Style{FontSize: labelSize, MaxWidth: core.Pt(520), LineHeight: 16}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
	}
	fieldRow := func(label func() string, control, note core.Node) core.Node {
		children := []core.Node{control}
		if note != nil {
			children = append(children, note)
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

	versionControl := core.Dynamic(func(cx *core.Scope) core.Node {
		cur := preferences().Version
		if cur == "" {
			cur = "bundled"
		}
		options := []runConfigOption[string]{
			{value: "bundled", label: tr.SettingsTypeScriptVersionBundled},
			{value: "workspace", label: tr.SettingsTypeScriptVersionWorkspace},
		}
		if cur != "bundled" && cur != "workspace" {
			custom := cur
			options = append(options, runConfigOption[string]{value: custom, label: func() string { return custom }})
		}
		picker := runConfigSelect(cx, "settings.typescript.version", tr.SettingsTypeScriptVersion,
			func() string {
				v := preferences().Version
				if v == "" {
					return "bundled"
				}
				return v
			},
			func(v string) {
				change(func(p *workspace.TypeScriptSettings) {
					p.Version = v
					switch v {
					case "bundled", "workspace":
						p.PackagePath = ""
					default:
						p.PackagePath = v
					}
				})
			},
			options...)
		browse := iconButton(cx, "settings.typescript.version.browse", tr.SettingsTypeScriptChoosePackage, icons.OpenFolder, 28, func() {
			cx.PickDirectories(core.PickDirectoriesOptions{Title: tr.SettingsTypeScriptChoosePackage(), Start: preferences().PackagePath}, func(dirs []core.Directory, err error) {
				if err == nil && len(dirs) == 1 && dirs[0].Path != "" {
					change(func(p *workspace.TypeScriptSettings) {
						p.Version = dirs[0].Path
						p.PackagePath = dirs[0].Path
					})
				}
			})
		})
		return core.View{
			Style:    core.Style{Direction: core.Row, Gap: 6, AlignItems: core.AlignCenter},
			Children: []core.Node{picker, browse},
		}
	})

	memoryValues := []int{0, 4096, 6144, 8192, 12288, 16384}
	memoryOptions := make([]runConfigOption[string], 0, len(memoryValues))
	for _, mb := range memoryValues {
		v := strconv.Itoa(mb)
		if mb == 0 {
			memoryOptions = append(memoryOptions, runConfigOption[string]{value: v, label: tr.SettingsTypeScriptMemoryAuto})
		} else {
			label := v + " MB"
			memoryOptions = append(memoryOptions, runConfigOption[string]{value: v, label: func() string { return label }})
		}
	}
	memorySelect := runConfigSelect(cx, "settings.typescript.memoryLimit", tr.SettingsTypeScriptMemoryLimit,
		func() string { return strconv.Itoa(preferences().TSServerMaxMemory) },
		func(v string) {
			mb, _ := strconv.Atoi(v)
			change(func(p *workspace.TypeScriptSettings) { p.TSServerMaxMemory = mb })
		},
		memoryOptions...)

	logSelect := runConfigSelect(cx, "settings.typescript.log", tr.SettingsTypeScriptLog,
		func() string {
			if l := preferences().TSServerLog; l != "" {
				return l
			}
			return "off"
		},
		func(v string) { change(func(p *workspace.TypeScriptSettings) { p.TSServerLog = v }) },
		runConfigOption[string]{value: "off", label: tr.SettingsTypeScriptLogOff},
		runConfigOption[string]{value: "terse", label: tr.SettingsTypeScriptLogTerse},
		runConfigOption[string]{value: "normal", label: tr.SettingsTypeScriptLogNormal},
		runConfigOption[string]{value: "requestTime", label: tr.SettingsTypeScriptLogRequestTime},
		runConfigOption[string]{value: "verbose", label: tr.SettingsTypeScriptLogVerbose},
	)

	return settingsPageWithHeader(typescriptSettingsPage,
		settingsBreadcrumbWithActions(cx, scope, tr.LanguagesFrameworks, tr.SettingsTypeScript),
		fieldRow(tr.SettingsTypeScriptVersion, versionControl, hint(tr.SettingsTypeScriptVersionHint)),
		fieldRow(tr.SettingsTypeScriptMemoryLimit, memorySelect, hint(tr.SettingsTypeScriptMemoryHint)),
		fieldRow(tr.SettingsTypeScriptLog, logSelect, hint(tr.SettingsTypeScriptLogHint)),
	)
}

func typescriptPageSearchTerms(tr locales.Messages) []string {
	en := locales.In("en")
	return []string{
		tr.SettingsTypeScript(), en.SettingsTypeScript(),
		tr.SettingsTypeScriptVersion(), en.SettingsTypeScriptVersion(),
		tr.SettingsTypeScriptMemoryLimit(), en.SettingsTypeScriptMemoryLimit(),
		tr.SettingsTypeScriptLog(), en.SettingsTypeScriptLog(),
		"typescript", "tsserver", "vtsls", "typescript-language-server", "maxTsServerMemory", "node_modules",
	}
}
