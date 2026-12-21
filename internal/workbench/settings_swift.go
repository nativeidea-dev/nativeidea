package workbench

import (
	"maps"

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
