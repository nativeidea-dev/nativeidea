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
	discoveredDart := core.NewSignalFunc(cx, []workspace.DartSDKCandidate(nil), func(a, b []workspace.DartSDKCandidate) bool {
		return slices.Equal(a, b)
	})
	projectHints := core.NewSignal(cx, workspace.FlutterDartProjectHints{})
	go func() {
		flutters := workspace.DiscoverFlutterSDKs(d.projectRoot, "")
		darts := workspace.DiscoverDartSDKs(d.projectRoot, "", "")
		var hints workspace.FlutterDartProjectHints
		if tree := w.project.GetUntracked(); tree != nil && tree.root != nil && tree.root.Path == d.projectRoot {
			hints = tree.root.ReadFlutterDartProjectHints()
		}
		cx.Post(func() {
			if w.settings != d {
				return
			}
			discoveredFlutter.Set(flutters)
			discoveredDart.Set(darts)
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
		d.flutterDart.Get()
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
			info, err := folder.ProbeFlutterDartSDK(ctx, prefs)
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
				var parts []string
				if info.FlutterVersion != "" {
					ver := info.FlutterVersion
					if info.FlutterChannel != "" {
						ver += " (" + info.FlutterChannel + ")"
					}
					parts = append(parts, tr.SettingsFlutterDetectedVersion(ver))
				}
				if info.DartVersion != "" {
					parts = append(parts, tr.SettingsDartDetectedVersion(info.DartVersion))
				}
				status.Set(probeResult{text: strings.Join(parts, " • ")})
			})
		}()
	}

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

	validateBtn := ui.Button{
		TestID: "settings.flutterDart.validate", TextFunc: tr.SettingsFlutterDartValidate, Variant: ui.ButtonOutline,
		Style:    core.Style{Height: core.Pt(28), MinWidth: core.Pt(76), CornerRadius: 4, FlexShrink: core.NoShrink},
		Disabled: func() bool { return validating.Get() || d.busy.Get() }, OnPress: validate,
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

	discoveredDartRow := core.Dynamic(func(cx *core.Scope) core.Node {
		items := discoveredDart.Get()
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
		picker := runConfigSelect(cx, "settings.flutterDart.discoveredDart", tr.SettingsDartDiscovered,
			func() string {
				current := preferences().DartSDKPath
				for _, item := range items {
					if item.Path == current {
						return current
					}
				}
				return ""
			},
			func(val string) { change(func(p *workspace.FlutterDartSettings) { p.DartSDKPath = val }) },
			options...)
		return fieldRow(tr.SettingsDartDiscovered, picker, nil)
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

	statusNode := core.Show{When: func() bool { return status.Get().text != "" }, Then: func(cx *core.Scope) core.Node {
		return core.Text{
			TestID:      "settings.flutterDart.status",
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

	enableDart := settingsCheckbox(cx, "settings.flutterDart.enableDart", tr.SettingsFlutterDartEnableDart,
		func() bool { return preferences().EnableDartSupport },
		func(on bool) { change(func(p *workspace.FlutterDartSettings) { p.EnableDartSupport = on }) })
	dartDisabled := func() bool { return !preferences().EnableDartSupport }

	analysisServer := settingsDependentCheckbox(cx,
		settingsCheckbox(cx, "settings.flutterDart.analysisServer", tr.SettingsDartAnalysisServerEnable,
			func() bool { return preferences().AnalysisServerEnabled },
			func(on bool) { change(func(p *workspace.FlutterDartSettings) { p.AnalysisServerEnabled = on }) }),
		dartDisabled)

	analysisArgs := core.Input{
		TestID: "settings.flutterDart.analysisArgs", LabelFunc: tr.SettingsDartAnalysisServerArgs,
		PlaceholderFunc: tr.SettingsDartAnalysisServerArgsPlaceholder, NoAutoCorrect: true,
		Value:     func() string { return preferences().AnalysisServerArgs },
		OnChange:  func(s string) { change(func(p *workspace.FlutterDartSettings) { p.AnalysisServerArgs = s }) },
		Style:     core.Style{Height: core.Pt(28), FontFamily: codeFont, FlexGrow: 1, MinWidth: core.Pt(180), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
		StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
	}

	// Cleanly reuse the existing Dart closing-labels preference stored in inlayHintPreferences.
	closingLabels := settingsCheckboxHint(cx,
		settingsDependentCheckbox(cx,
			settingsCheckbox(cx, "settings.flutterDart.closingLabels", tr.SettingsDartShowClosingLabels,
				func() bool { return d.inlayHints.Get().ClosingLabels },
				func(on bool) { d.updateInlayHints(func(p *inlayHintPreferences) { p.ClosingLabels = on }) }),
			dartDisabled),
		tr.SettingsDartClosingLabelsHint)

	pubGetOnChange := settingsDependentCheckbox(cx,
		settingsCheckbox(cx, "settings.flutterDart.pubGetOnChange", tr.SettingsDartPubGetOnChange,
			func() bool { return preferences().PubGetOnPubspecChange },
			func(on bool) { change(func(p *workspace.FlutterDartSettings) { p.PubGetOnPubspecChange = on }) }),
		dartDisabled)
	pubOffline := settingsDependentCheckbox(cx,
		settingsCheckbox(cx, "settings.flutterDart.pubOffline", tr.SettingsDartPubOffline,
			func() bool { return preferences().PubOffline },
			func(on bool) { change(func(p *workspace.FlutterDartSettings) { p.PubOffline = on }) }),
		dartDisabled)

	heading := settingsSectionTitle(cx, tr.SettingsFlutterDartSDKs)
	heading.Style.Margin.Top = 1
	return settingsPageWithHeader(flutterDartSettingsPage,
		settingsBreadcrumbWithActions(cx, scope, tr.LanguagesFrameworks, tr.SettingsFlutterDart),
		enableDart,
		projectHintNode,
		heading,
		discoveredFlutterRow,
		fieldRow(tr.SettingsFlutterSDKPath,
			dirControl("flutterSDK", tr.SettingsFlutterSDKPath, tr.SettingsFlutterSDKPlaceholder,
				func() string { return preferences().FlutterSDKPath },
				func(s string) { change(func(p *workspace.FlutterDartSettings) { p.FlutterSDKPath = s }) },
				tr.SettingsFlutterChooseSDK),
			nil),
		discoveredDartRow,
		fieldRow(tr.SettingsDartSDKPath,
			dirControl("dartSDK", tr.SettingsDartSDKPath, tr.SettingsDartSDKPlaceholder,
				func() string { return preferences().DartSDKPath },
				func(s string) { change(func(p *workspace.FlutterDartSettings) { p.DartSDKPath = s }) },
				tr.SettingsDartChooseSDK, validateBtn),
			statusNode),
		settingsSectionTitle(cx, tr.SettingsDartAnalysisSection),
		analysisServer,
		fieldRow(tr.SettingsDartAnalysisServerArgs, analysisArgs, nil),
		closingLabels,
		settingsSectionTitle(cx, tr.SettingsDartPubSection),
		pubGetOnChange,
		pubOffline,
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
