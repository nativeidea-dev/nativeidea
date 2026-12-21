package workbench

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const flutterDartSettingsPage = "languages.flutterDart"

type flutterDartSettingsStore struct {
	Global   workspace.FlutterDartSettings            `json:"global"`
	Projects map[string]workspace.FlutterDartSettings `json:"projects,omitempty"`
}

type flutterDartSettingsDraft struct {
	Global, Project               workspace.FlutterDartSettings
	ProjectScope, ProjectOverride bool
}

func cloneFlutterDartSettingsStore(store flutterDartSettingsStore) flutterDartSettingsStore {
	store.Global = workspace.NormalizeFlutterDartSettings(store.Global)
	projects := make(map[string]workspace.FlutterDartSettings, len(store.Projects))
	for root, prefs := range store.Projects {
		projects[root] = workspace.NormalizeFlutterDartSettings(prefs)
	}
	store.Projects = projects
	return store
}

func (draft flutterDartSettingsDraft) active() workspace.FlutterDartSettings {
	if draft.ProjectScope {
		return draft.Project
	}
	return draft.Global
}

func (draft flutterDartSettingsDraft) dirty(saved flutterDartSettingsDraft) bool {
	return draft.Global != saved.Global ||
		draft.ProjectOverride != saved.ProjectOverride ||
		draft.ProjectOverride && draft.Project != saved.Project
}

func flutterDartSettingsDraftEqual(a, b flutterDartSettingsDraft) bool {
	return a.Global == b.Global && a.Project == b.Project &&
		a.ProjectScope == b.ProjectScope && a.ProjectOverride == b.ProjectOverride
}

func (w *workbench) flutterDartSettingsDraft(root string) flutterDartSettingsDraft {
	store := cloneFlutterDartSettingsStore(w.flutterDartSettings.Get())
	project, overridden := store.Projects[root]
	if !overridden {
		project = store.Global
	}
	return flutterDartSettingsDraft{
		Global:          store.Global,
		Project:         project,
		ProjectScope:    root != "",
		ProjectOverride: overridden,
	}
}

func (w *workbench) effectiveFlutterDartPreferences(root string) workspace.FlutterDartSettings {
	store := cloneFlutterDartSettingsStore(w.flutterDartSettings.Get())
	if prefs, ok := store.Projects[root]; root != "" && ok {
		return prefs
	}
	return store.Global
}

func (w *workbench) applyFlutterDartSettings(d *settingsDialog) error {
	next, saved := d.flutterDart.Get(), d.savedFlutterDart
	if !next.dirty(saved) {
		return nil
	}
	store := cloneFlutterDartSettingsStore(w.flutterDartSettings.Get())
	if next.Global != saved.Global {
		store.Global = workspace.NormalizeFlutterDartSettings(next.Global)
	}
	if d.projectRoot != "" && (next.ProjectOverride != saved.ProjectOverride ||
		next.ProjectOverride && next.Project != saved.Project) {
		prefs := workspace.NormalizeFlutterDartSettings(next.Project)
		if !next.ProjectOverride || prefs == store.Global {
			delete(store.Projects, d.projectRoot)
		} else {
			store.Projects[d.projectRoot] = prefs
		}
	}
	if store.Projects == nil {
		store.Projects = map[string]workspace.FlutterDartSettings{}
	} else {
		store.Projects = maps.Clone(store.Projects)
	}
	if err := w.flutterDartSettings.Set(store); err != nil {
		return err
	}
	scope := next.ProjectScope
	reloaded := w.flutterDartSettingsDraft(d.projectRoot)
	reloaded.ProjectScope = scope
	d.savedFlutterDart = reloaded
	d.flutterDart.Set(reloaded)
	w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
	return nil
}

func (w *workbench) flutterDartSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	preferences := func() workspace.FlutterDartSettings { return d.flutterDart.Get().active() }
	change := func(update func(*workspace.FlutterDartSettings)) {
		d.flutterDart.Update(func(draft flutterDartSettingsDraft) flutterDartSettingsDraft {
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

	discoveredFlutter := core.NewSignalFunc(cx, []workspace.FlutterSDKCandidate(nil), func(a, b []workspace.FlutterSDKCandidate) bool {
		return slices.Equal(a, b)
	})
	projectHints := core.NewSignal(cx, workspace.FlutterDartProjectHints{})
	var hintFolder *workspace.Folder
	if tree := w.project.Get(); tree != nil && tree.root != nil && tree.root.Path == d.projectRoot {
		hintFolder = tree.root
	}
	go func() {
		flutters := workspace.DiscoverFlutterSDKs(d.projectRoot, "")
		var hints workspace.FlutterDartProjectHints
		if hintFolder != nil {
			hints = hintFolder.ReadFlutterDartProjectHints()
		}
		cx.Post(func() {
			if w.settings != d {
				return
			}
			discoveredFlutter.Set(flutters)
			projectHints.Set(hints)
		})
	}()

	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.flutterDart", func() bool { return d.flutterDart.Get().ProjectScope }, func(project bool) {
			d.flutterDart.Update(func(draft flutterDartSettingsDraft) flutterDartSettingsDraft {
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

	dirControl := func(id string, label, placeholder func() string, read func() string, write func(string), title func() string, extra ...core.Node) core.Node {
		input := core.Input{
			TestID: "settings.flutterDart." + id, LabelFunc: label, PlaceholderFunc: placeholder,
			Value: read, NoAutoCorrect: true, OnChange: write,
			Style:     core.Style{Height: core.Pt(28), FontFamily: codeFont, FlexGrow: 1, FlexBasis: core.Pt(220), MinWidth: core.Pt(140), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
			StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
		}
		browse := iconButton(cx, "settings.flutterDart."+id+".browse", title, icons.Folder, 28, func() {
			cx.PickDirectories(core.PickDirectoriesOptions{Title: title(), Start: read()}, func(dirs []core.Directory, err error) {
				if err == nil && len(dirs) == 1 {
					write(dirs[0].Path)
				}
			})
		})
		children := append([]core.Node{input, browse}, extra...)
		return core.View{Style: core.Style{Direction: core.Row, Gap: 6, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), AlignItems: core.AlignCenter},
			Children: children}
	}

	discoveredFlutterRow := core.Dynamic(func(cx *core.Scope) core.Node {
		items := discoveredFlutter.Get()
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
		picker := runConfigSelect(cx, "settings.flutterDart.discoveredFlutter", tr.SettingsFlutterDiscovered,
			func() string {
				current := preferences().FlutterSDKPath
				for _, item := range items {
					if item.Path == current {
						return current
					}
				}
				return ""
			},
			func(val string) {
				change(func(p *workspace.FlutterDartSettings) {
					p.FlutterSDKPath = val
					for _, item := range items {
						if item.Path == val && item.DartSDKPath != "" && p.DartSDKPath == "" {
							p.DartSDKPath = item.DartSDKPath
							break
						}
					}
				})
			},
			options...)
		return fieldRow(tr.SettingsFlutterDiscovered, picker, nil)
	})

	hintText := func() string {
		h := projectHints.Get()
		if !h.HasPubspec && h.FVMVersion == "" {
			return ""
		}
		var parts []string
		if h.PackageName != "" {
			parts = append(parts, h.PackageName)
		}
		if h.SDKConstraint != "" {
			parts = append(parts, "sdk "+h.SDKConstraint)
		}
		if h.FlutterConstraint != "" {
			parts = append(parts, "flutter "+h.FlutterConstraint)
		} else if h.UsesFlutter {
			parts = append(parts, "Flutter")
		}
		if h.FVMVersion != "" {
			parts = append(parts, "FVM "+h.FVMVersion)
		}
		if len(parts) == 0 {
			return ""
		}
		return tr.SettingsFlutterDartProjectHint(strings.Join(parts, " • "))
	}

	projectHintNode := core.Show{When: func() bool { return hintText() != "" }, Then: func(cx *core.Scope) core.Node {
		return core.Text{
			TestID:      "settings.flutterDart.projectHint",
			ContentFunc: hintText,
			Style:       core.Style{FontSize: labelSize},
			StyleFunc:   ui.Colored(role(cx, "textMuted")),
		}
	}}

	return settingsPageWithHeader(flutterDartSettingsPage,
		settingsBreadcrumbWithActions(cx, scope, tr.LanguagesFrameworks, tr.SettingsFlutterDart),
		discoveredFlutterRow,
		fieldRow(tr.SettingsFlutterSDKPath,
			dirControl("flutterSDK", tr.SettingsFlutterSDKPath, tr.SettingsFlutterSDKPlaceholder,
				func() string { return preferences().FlutterSDKPath },
				func(s string) { change(func(p *workspace.FlutterDartSettings) { p.FlutterSDKPath = s }) },
				tr.SettingsFlutterChooseSDK),
			projectHintNode),
	)
}

func flutterDartPageSearchTerms(tr locales.Messages) []string {
	en := locales.In("en")
	return []string{
		tr.SettingsFlutterDart(), en.SettingsFlutterDart(),
		tr.SettingsFlutterDartEnableDart(), en.SettingsFlutterDartEnableDart(),
		tr.SettingsFlutterSDKPath(), en.SettingsFlutterSDKPath(),
		tr.SettingsDartSDKPath(), en.SettingsDartSDKPath(),
		tr.SettingsDartAnalysisServerEnable(), en.SettingsDartAnalysisServerEnable(),
		tr.SettingsDartShowClosingLabels(), en.SettingsDartShowClosingLabels(),
		tr.SettingsDartPubGetOnChange(), en.SettingsDartPubGetOnChange(),
		tr.SettingsDartPubOffline(), en.SettingsDartPubOffline(),
		"flutter", "dart", "dart & flutter", "fvm", "pubspec.yaml", "pub get", "analysis server", "closing labels", "FLUTTER_ROOT", "DART_SDK",
	}
}
