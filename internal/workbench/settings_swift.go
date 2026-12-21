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

const swiftSettingsPage = "languages.swift"

type swiftSettingsState struct {
	Global   workspace.SwiftSettings            `json:"global"`
	Projects map[string]workspace.SwiftSettings `json:"projects,omitempty"`
}

type swiftSettingsDraft struct {
	Global, Project               workspace.SwiftSettings
	ProjectScope, ProjectOverride bool
}

func defaultSwiftSettingsState() swiftSettingsState {
	return swiftSettingsState{
		Global:   workspace.DefaultSwiftSettings(),
		Projects: make(map[string]workspace.SwiftSettings),
	}
}

func cloneSwiftSettingsState(settings swiftSettingsState) swiftSettingsState {
	settings.Global = workspace.NormalizeSwiftSettings(settings.Global)
	settings.Projects = maps.Clone(settings.Projects)
	if settings.Projects == nil {
		settings.Projects = make(map[string]workspace.SwiftSettings)
	}
	for root, prefs := range settings.Projects {
		settings.Projects[root] = workspace.NormalizeSwiftSettings(prefs)
	}
	return settings
}

func (w *workbench) swiftSettingsDraft(root string) swiftSettingsDraft {
	settings := cloneSwiftSettingsState(w.swiftPreferences.Get())
	project, overridden := settings.Projects[root]
	if !overridden {
		project = settings.Global
	}
	return swiftSettingsDraft{
		Global:          settings.Global,
		Project:         project,
		ProjectScope:    root != "",
		ProjectOverride: overridden,
	}
}

func (draft swiftSettingsDraft) dirty(saved swiftSettingsDraft) bool {
	return draft.Global != saved.Global || draft.ProjectOverride != saved.ProjectOverride ||
		draft.ProjectOverride && draft.Project != saved.Project
}

func swiftSettingsDraftEqual(a, b swiftSettingsDraft) bool {
	return a.Global == b.Global && a.Project == b.Project &&
		a.ProjectScope == b.ProjectScope && a.ProjectOverride == b.ProjectOverride
}

func (w *workbench) effectiveSwiftSettings(root string) workspace.SwiftSettings {
	settings := cloneSwiftSettingsState(w.swiftPreferences.Get())
	if prefs, ok := settings.Projects[root]; root != "" && ok {
		return prefs
	}
	return settings.Global
}

func (w *workbench) applySwiftSettings(d *settingsDialog) error {
	next, saved := d.swift.Get(), d.savedSwift
	if !next.dirty(saved) {
		return nil
	}
	settings := cloneSwiftSettingsState(w.swiftPreferences.Get())
	if next.Global != saved.Global {
		settings.Global = workspace.NormalizeSwiftSettings(next.Global)
	}
	if d.projectRoot != "" && (next.ProjectOverride != saved.ProjectOverride ||
		next.ProjectOverride && next.Project != saved.Project) {
		prefs := workspace.NormalizeSwiftSettings(next.Project)
		if !next.ProjectOverride || prefs == settings.Global {
			delete(settings.Projects, d.projectRoot)
		} else {
			settings.Projects[d.projectRoot] = prefs
		}
	}
	if err := w.swiftPreferences.Set(settings); err != nil {
		return err
	}
	scope := next.ProjectScope
	reloaded := w.swiftSettingsDraft(d.projectRoot)
	reloaded.ProjectScope = scope
	d.savedSwift = reloaded
	d.swift.Set(reloaded)
	w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
	return nil
}

func swiftSettingsSearchTerms(tr, en locales.Messages) []string {
	return []string{
		tr.SettingsSwift(), en.SettingsSwift(),
		tr.SettingsSwiftToolchainPath(), en.SettingsSwiftToolchainPath(),
		tr.SettingsSwiftSourceKitPath(), en.SettingsSwiftSourceKitPath(),
		tr.SettingsSwiftFormatPath(), en.SettingsSwiftFormatPath(),
		tr.SettingsSwiftBuildSystem(), en.SettingsSwiftBuildSystem(),
		tr.SettingsSwiftInlayHints(), en.SettingsSwiftInlayHints(),
		"swift", "sourcekit-lsp", "swift-format", "swiftpm", "package.swift", "xcode", "scheme", "simulator", "cocoapods", "swiftlint",
	}
}

func (w *workbench) swiftSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	read := func() workspace.SwiftSettings {
		draft := d.swift.Get()
		if draft.ProjectScope {
			return draft.Project
		}
		return draft.Global
	}
	change := func(update func(*workspace.SwiftSettings)) {
		d.swift.Update(func(draft swiftSettingsDraft) swiftSettingsDraft {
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
		scope = settingsScopeButtons(cx, "settings.swift", func() bool { return d.swift.Get().ProjectScope }, func(project bool) {
			d.swift.Update(func(draft swiftSettingsDraft) swiftSettingsDraft {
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
			var info workspace.SwiftToolchainInfo
			var err error
			if folder != nil {
				info, err = folder.DetectSwiftToolchain(ctx, snapshot)
			} else {
				info, err = workspace.DetectSwiftToolchainGlobal(ctx, "", snapshot)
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
				if info.SwiftVersion != "" {
					parts = append(parts, info.SwiftVersion)
				} else if info.SwiftPath != "" {
					parts = append(parts, "swift: "+info.SwiftPath)
				}
				if info.SourceKitVersion != "" {
					parts = append(parts, info.SourceKitVersion)
				} else if info.SourceKitLSPPath != "" {
					parts = append(parts, "sourcekit-lsp: "+info.SourceKitLSPPath)
				}
				if info.SwiftFormatVersion != "" {
					parts = append(parts, info.SwiftFormatVersion)
				} else if info.SwiftFormatPath != "" {
					parts = append(parts, "swift-format: "+info.SwiftFormatPath)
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

	pathRow := func(id string, label, placeholder, browseTitle func() string, get func() string, set func(string)) core.Node {
		input := core.Input{
			TestID: "settings.swift." + id, LabelFunc: label, PlaceholderFunc: placeholder,
			Value: get, NoAutoCorrect: true, OnChange: set,
			Style:     core.Style{Height: core.Pt(28), FontFamily: codeFont, FlexGrow: 1, FlexBasis: core.Pt(220), MinWidth: core.Pt(140), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
			StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
		}
		browse := iconButton(cx, "settings.swift."+id+".browse", browseTitle, icons.Folder, 28, func() {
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

	buildSystemPicker := runConfigSelect(cx, "settings.swift.buildSystem", tr.SettingsSwiftBuildSystem,
		func() string { return read().BuildSystem },
		func(val string) { change(func(p *workspace.SwiftSettings) { p.BuildSystem = val }) },
		runConfigOption[string]{value: "auto", label: tr.SettingsSwiftBuildSystemAuto},
		runConfigOption[string]{value: "swiftpm", label: tr.SettingsSwiftBuildSystemSwiftPM},
		runConfigOption[string]{value: "compilation-database", label: tr.SettingsSwiftBuildSystemCompDB},
	)

	inlayHints := settingsCheckbox(cx, "settings.swift.inlayHints", tr.SettingsSwiftInlayHints,
		func() bool { return read().InlayHints },
		func(on bool) { change(func(p *workspace.SwiftSettings) { p.InlayHints = on }) })

	destinations := core.NewSignalFunc(cx, []workspace.XcodeDestination{
		{ID: "macos", Name: "My Mac", Platform: "macOS", State: "Available"},
	}, nil)
	if tree := w.project.Get(); tree != nil && tree.root != nil && tree.trusted.Get() {
		folder := tree.root
		go func() {
			ctx, cancel := context.WithTimeout(cx.Context(), 5*time.Second)
			defer cancel()
			if found, err := folder.DiscoverXcodeDestinations(ctx); err == nil && len(found) > 0 {
				cx.Post(func() {
					if w.settings == d {
						destinations.Set(found)
					}
				})
			}
		}()
	}

	schemePicker := core.Dynamic(func(cx *core.Scope) core.Node {
		opts := []runConfigOption[string]{{value: "", label: tr.SettingsAutomatic}}
		if tree := w.project.Get(); tree != nil && tree.swiftModel != nil {
			for _, sc := range tree.swiftModel.Get().Schemes {
				name := sc.Name
				opts = append(opts, runConfigOption[string]{value: name, label: func() string { return name }})
			}
		}
		if cur := read().XcodeScheme; cur != "" {
			found := false
			for _, o := range opts {
				if o.value == cur {
					found = true
					break
				}
			}
			if !found {
				v := cur
				opts = append(opts, runConfigOption[string]{value: v, label: func() string { return v }})
			}
		}
		return runConfigSelect(cx, "settings.swift.xcodeScheme", tr.SettingsSwiftXcodeScheme,
			func() string { return read().XcodeScheme },
			func(val string) { change(func(p *workspace.SwiftSettings) { p.XcodeScheme = val }) },
			opts...)
	})

	destinationPicker := core.Dynamic(func(cx *core.Scope) core.Node {
		list := destinations.Get()
		opts := make([]runConfigOption[string], 0, len(list)+1)
		for _, dest := range list {
			arg, label := dest.DestinationArg(), dest.Name
			opts = append(opts, runConfigOption[string]{value: arg, label: func() string { return label }})
		}
		if cur := read().XcodeDestination; cur != "" {
			found := false
			for _, o := range opts {
				if o.value == cur {
					found = true
					break
				}
			}
			if !found {
				v := cur
				opts = append(opts, runConfigOption[string]{value: v, label: func() string { return v }})
			}
		}
		return runConfigSelect(cx, "settings.swift.xcodeDestination", tr.SettingsSwiftXcodeDestination,
			func() string { return read().XcodeDestination },
			func(val string) { change(func(p *workspace.SwiftSettings) { p.XcodeDestination = val }) },
			opts...)
	})

	detectBtn := ui.Button{
		TestID: "settings.swift.detect", TextFunc: tr.SettingsSwiftDetect, Variant: ui.ButtonOutline,
		Style:    core.Style{Height: core.Pt(28), MinWidth: core.Pt(96), CornerRadius: 4},
		Disabled: func() bool { return probing.Get() || d.busy.Get() }, OnPress: detect,
	}

	statusNode := core.Show{When: func() bool { return status.Get().text != "" }, Then: func(cx *core.Scope) core.Node {
		return core.Text{
			TestID:      "settings.swift.status",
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

	_ = buildSystemPicker
	_ = inlayHints
	_ = schemePicker
	_ = destinationPicker
	_ = detectBtn
	_ = statusNode
	_ = pathRow

	xcodeInput := core.Input{
		TestID: "settings.swift.toolchainPath", LabelFunc: tr.SettingsSwiftXcode,
		PlaceholderFunc: tr.SettingsSwiftToolchainPathPlaceholder,
		Value:           func() string { return read().ToolchainPath }, NoAutoCorrect: true,
		OnChange:  func(v string) { change(func(p *workspace.SwiftSettings) { p.ToolchainPath = v }) },
		Style:     core.Style{Height: core.Pt(28), FontFamily: codeFont, FlexGrow: 1, FlexBasis: core.Pt(220), MinWidth: core.Pt(140), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
		StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
	}
	xcodeBrowse := iconButton(cx, "settings.swift.toolchainPath.browse", tr.SettingsSwiftChooseToolchain, icons.Folder, 28, func() {
		cx.PickDirectories(core.PickDirectoriesOptions{Title: tr.SettingsSwiftChooseToolchain(), Start: read().ToolchainPath}, func(dirs []core.Directory, err error) {
			if err == nil && len(dirs) == 1 {
				change(func(p *workspace.SwiftSettings) { p.ToolchainPath = dirs[0].Path })
			}
		})
	})
	xcodeHint := core.Text{
		ContentFunc: tr.SettingsSwiftXcodeHint,
		Style:       core.Style{FontSize: labelSize, MaxWidth: core.Pt(540), LineHeight: 16},
		StyleFunc:   ui.Colored(role(cx, "textMuted")),
	}
	xcodeControl := core.View{
		Style: core.Style{Direction: core.Column, Gap: 4, FlexGrow: 1, MinWidth: core.Pt(0)},
		Children: []core.Node{
			core.View{
				Style:    core.Style{Direction: core.Row, Gap: 6, FlexGrow: 1, MinWidth: core.Pt(0), AlignItems: core.AlignCenter},
				Children: []core.Node{xcodeInput, xcodeBrowse},
			},
			xcodeHint,
		},
	}

	return settingsPageWithHeader(
		swiftSettingsPage,
		settingsBreadcrumbWithActions(cx, scope, tr.LanguagesFrameworks, tr.SettingsSwift),
		fieldRow(tr.SettingsSwiftXcode, xcodeControl),
	)
}
