package workbench

import (
	"maps"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const gradleSettingsPage = "build.gradle"

type gradlePreferences struct {
	JVM, Distribution, Home, UserHome, RunUsing, TestUsing string
	IsolatedProjects                                       bool
}

type gradleSettings struct {
	Global   gradlePreferences
	Projects map[string]gradlePreferences
}

type gradleSettingsDraft struct {
	Global, Project               gradlePreferences
	ProjectScope, ProjectOverride bool
}

func defaultGradlePreferences() gradlePreferences {
	return gradlePreferences{Distribution: "wrapper", RunUsing: "gradle", TestUsing: "gradle"}
}

func normalizeGradlePreferences(preferences gradlePreferences) gradlePreferences {
	defaults := defaultGradlePreferences()
	if preferences.Distribution != "wrapper" && preferences.Distribution != "local" {
		preferences.Distribution = defaults.Distribution
	}
	if preferences.RunUsing != "gradle" && preferences.RunUsing != "ide" {
		preferences.RunUsing = defaults.RunUsing
	}
	if preferences.TestUsing != "gradle" && preferences.TestUsing != "ide" {
		preferences.TestUsing = preferences.RunUsing
	}
	return preferences
}

func cloneGradleSettings(settings gradleSettings) gradleSettings {
	settings.Global = normalizeGradlePreferences(settings.Global)
	settings.Projects = maps.Clone(settings.Projects)
	if settings.Projects == nil {
		settings.Projects = make(map[string]gradlePreferences)
	}
	for root, preferences := range settings.Projects {
		settings.Projects[root] = normalizeGradlePreferences(preferences)
	}
	return settings
}

func (w *workbench) gradleSettingsDraft(root string) gradleSettingsDraft {
	settings := cloneGradleSettings(w.gradlePreferences.Get())
	project, overridden := settings.Projects[root]
	if !overridden {
		project = settings.Global
	}
	return gradleSettingsDraft{Global: settings.Global, Project: project, ProjectScope: root != "", ProjectOverride: overridden}
}

func (draft gradleSettingsDraft) dirty(saved gradleSettingsDraft) bool {
	return draft.Global != saved.Global || draft.ProjectOverride != saved.ProjectOverride ||
		draft.ProjectOverride && draft.Project != saved.Project
}

func gradleSettingsDraftEqual(a, b gradleSettingsDraft) bool {
	return a.Global == b.Global && a.Project == b.Project &&
		a.ProjectScope == b.ProjectScope && a.ProjectOverride == b.ProjectOverride
}

func (w *workbench) effectiveGradlePreferences(root string) gradlePreferences {
	settings := cloneGradleSettings(w.gradlePreferences.Get())
	if preferences, ok := settings.Projects[root]; root != "" && ok {
		return preferences
	}
	return settings.Global
}

func (w *workbench) applyGradleSettings(d *settingsDialog) error {
	next, saved := d.gradle.Get(), d.savedGradle
	if !next.dirty(saved) {
		return nil
	}
	settings := cloneGradleSettings(w.gradlePreferences.Get())
	if next.Global != saved.Global {
		settings.Global = normalizeGradlePreferences(next.Global)
	}
	if d.projectRoot != "" && (next.ProjectOverride != saved.ProjectOverride ||
		next.ProjectOverride && next.Project != saved.Project) {
		preferences := normalizeGradlePreferences(next.Project)
		if !next.ProjectOverride || preferences == settings.Global {
			delete(settings.Projects, d.projectRoot)
		} else {
			settings.Projects[d.projectRoot] = preferences
		}
	}
	if err := w.gradlePreferences.Set(settings); err != nil {
		return err
	}
	d.savedGradle = w.gradleSettingsDraft(d.projectRoot)
	d.gradle.Set(d.savedGradle)
	w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
	return nil
}

func (w *workbench) gradleSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	preferences := func() gradlePreferences {
		draft := d.gradle.Get()
		if draft.ProjectScope {
			return draft.Project
		}
		return draft.Global
	}
	change := func(update func(*gradlePreferences)) {
		d.gradle.Update(func(draft gradleSettingsDraft) gradleSettingsDraft {
			if draft.ProjectScope {
				if !draft.ProjectOverride {
					draft.Project = draft.Global
					draft.ProjectOverride = true
				}
				update(&draft.Project)
				draft.Project = normalizeGradlePreferences(draft.Project)
				if draft.Project == draft.Global {
					draft.ProjectOverride = false
					draft.Project = draft.Global
				}
				return draft
			}
			update(&draft.Global)
			draft.Global = normalizeGradlePreferences(draft.Global)
			return draft
		})
	}
	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.gradle", func() bool { return d.gradle.Get().ProjectScope }, func(project bool) {
			d.gradle.Update(func(draft gradleSettingsDraft) gradleSettingsDraft {
				draft.ProjectScope = project
				return draft
			})
		})
	}
	settingsRow := func(label func() string, control, hint core.Node) core.Node {
		right := core.View{Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), MinWidth: core.Pt(0), Gap: 4},
			Children: []core.Node{control, hint}}
		return core.View{Style: core.Style{Direction: core.Row, Gap: 12, Width: core.Pct(100), AlignItems: core.AlignStart,
			Padding: core.Symmetric(2, 6), Margin: core.Edges{Left: -6, Right: -6}, CornerRadius: 5},
			Children: []core.Node{
				core.View{Style: core.Style{Width: core.Pt(160), FlexShrink: core.NoShrink, Padding: core.Edges{Top: 6}},
					Children: []core.Node{settingsLabel(cx, settingsLabelWithColon(cx, label))}},
				right,
			}}
	}
	pathControl := func(id string, label, placeholder func() string, read func(gradlePreferences) string,
		write func(*gradlePreferences, string), title func() string) core.Node {
		value := core.Input{TestID: "settings.gradle." + id, LabelFunc: label, PlaceholderFunc: placeholder,
			Value: func() string { return read(preferences()) }, NoAutoCorrect: true,
			OnChange:  func(text string) { change(func(p *gradlePreferences) { write(p, text) }) },
			Style:     core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4, FontFamily: codeFont, FlexGrow: 1, FlexBasis: core.Pt(230), MinWidth: core.Pt(140)},
			StyleFunc: func() core.Style { return settingsFieldStyle(cx) }}
		browse := iconButton(cx, "settings.gradle."+id+".browse", title, icons.Folder, 28, func() {
			start := read(preferences())
			cx.PickDirectories(core.PickDirectoriesOptions{Title: title(), Start: start}, func(dirs []core.Directory, err error) {
				if err == nil && len(dirs) == 1 {
					change(func(p *gradlePreferences) { write(p, dirs[0].Path) })
				}
			})
		})
		return core.View{Style: core.Style{Direction: core.Row, Gap: 6, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
			Children: []core.Node{value, browse}}
	}
	pathField := func(id string, label, placeholder func() string, read func(gradlePreferences) string,
		write func(*gradlePreferences, string), title func() string, hint core.Node) core.Node {
		control := pathControl(id, label, placeholder, read, write, title)
		return settingsRow(label, control, hint)
	}
	runUsing := runConfigSelect(cx, "settings.gradle.runUsing", tr.SettingsGradleBuildAndRunUsing,
		func() string { return preferences().RunUsing },
		func(value string) { change(func(p *gradlePreferences) { p.RunUsing = value }) },
		runConfigOption[string]{value: "gradle", label: tr.SettingsGradleUsingGradle},
		runConfigOption[string]{value: "ide", label: tr.SettingsGradleUsingNativeIDEA})
	testUsing := runConfigSelect(cx, "settings.gradle.testUsing", tr.SettingsGradleRunTestsUsing,
		func() string { return preferences().TestUsing },
		func(value string) { change(func(p *gradlePreferences) { p.TestUsing = value }) },
		runConfigOption[string]{value: "gradle", label: tr.SettingsGradleUsingGradle},
		runConfigOption[string]{value: "ide", label: tr.SettingsGradleUsingNativeIDEA})
	distribution := runConfigSelect(cx, "settings.gradle.distribution", tr.SettingsGradleDistribution,
		func() string { return preferences().Distribution },
		func(value string) { change(func(p *gradlePreferences) { p.Distribution = value }) },
		runConfigOption[string]{value: "wrapper", label: tr.SettingsGradleWrapper},
		runConfigOption[string]{value: "local", label: tr.SettingsGradleLocalInstallation})
	localHome := pathControl("home", tr.SettingsGradleHome, tr.SettingsGradleHomeHint,
		func(p gradlePreferences) string { return p.Home }, func(p *gradlePreferences, value string) { p.Home = value },
		tr.SettingsGradleChooseHome)
	localHomeField := core.View{Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), FlexBasis: core.Pt(230), MinWidth: core.Pt(0)},
		StyleFunc: func() core.Style {
			if preferences().Distribution != "local" {
				return core.Style{Display: core.DisplayNone}
			}
			return core.Style{}
		}, Children: []core.Node{localHome}}
	localDistribution := core.View{Style: core.Style{Direction: core.Row, Gap: 8, RowGap: 8, Wrap: core.Wrap, AlignItems: core.AlignCenter},
		Children: []core.Node{
			core.View{Style: core.Style{Width: core.Pt(180), FlexShrink: core.Shrink(1)}, Children: []core.Node{distribution}},
			localHomeField,
		}}
	description := func(id string, label func() string) core.Node {
		return core.Text{TestID: "settings.gradle." + id, ContentFunc: label, Style: core.Style{FontSize: labelSize, MaxWidth: core.Pt(520)},
			StyleFunc: ui.Colored(role(cx, "textMuted"))}
	}
	distributionHint := func() string {
		if preferences().Distribution == "local" {
			return tr.SettingsGradleLocalHint()
		}
		return tr.SettingsGradleWrapperHint()
	}
	isolatedProjectsCheck := settingsCheckbox(cx, "settings.gradle.isolatedProjects", tr.SettingsGradleIsolatedProjects,
		func() bool { return preferences().IsolatedProjects },
		func(value bool) { change(func(p *gradlePreferences) { p.IsolatedProjects = value }) })
	return settingsPageWithHeader(gradleSettingsPage,
		settingsBreadcrumbWithActions(cx, scope, tr.SettingsBuildExecutionDeployment, tr.SettingsGradle),
		pathField("userHome", tr.SettingsGradleUserHome, tr.SettingsGradleUserHomeHint,
			func(p gradlePreferences) string { return p.UserHome }, func(p *gradlePreferences, value string) { p.UserHome = value },
			tr.SettingsGradleChooseUserHome, description("userHome.hint", tr.SettingsGradleUserHomeDescription)),
		settingsSectionTitle(cx, tr.SettingsGradleBuildAndRun),
		settingsRow(tr.SettingsGradleBuildAndRunUsing, runUsing, core.Text{}),
		settingsRow(tr.SettingsGradleRunTestsUsing, testUsing, core.Text{}),
		settingsCheckboxHint(cx, isolatedProjectsCheck, tr.SettingsGradleIsolatedProjectsDescription),
		settingsSectionTitle(cx, tr.SettingsGradleRuntime),
		settingsRow(tr.SettingsGradleDistribution, localDistribution, description("distribution.hint", distributionHint)),
		pathField("jvm", tr.SettingsGradleJVM, tr.SettingsGradleJVMHint,
			func(p gradlePreferences) string { return p.JVM }, func(p *gradlePreferences, value string) { p.JVM = value },
			tr.SettingsGradleChooseJVM, description("jvm.hint", tr.SettingsGradleJVMDescription)),
	)
}

func gradlePageSearchTerms(tr locales.Messages) []string {
	en := locales.In("en")
	return []string{tr.SettingsGradle(), en.SettingsGradle(), tr.SettingsGradleJVM(), en.SettingsGradleJVM(),
		tr.SettingsGradleDistribution(), en.SettingsGradleDistribution(), tr.SettingsGradleHome(), en.SettingsGradleHome(),
		tr.SettingsGradleUserHome(), en.SettingsGradleUserHome(), tr.SettingsGradleUserHomeDescription(), en.SettingsGradleUserHomeDescription(),
		tr.SettingsGradleBuildAndRunUsing(), en.SettingsGradleBuildAndRunUsing(),
		tr.SettingsGradleRunTestsUsing(), en.SettingsGradleRunTestsUsing(),
		tr.SettingsGradleUsingGradle(), en.SettingsGradleUsingGradle(), tr.SettingsGradleUsingNativeIDEA(), en.SettingsGradleUsingNativeIDEA(),
		tr.SettingsGradleWrapperHint(), en.SettingsGradleWrapperHint(), tr.SettingsGradleLocalHint(), en.SettingsGradleLocalHint(),
		tr.SettingsGradleJVMDescription(), en.SettingsGradleJVMDescription(),
		tr.SettingsGradleIsolatedProjects(), en.SettingsGradleIsolatedProjects(),
		"java", "jvm", "jdk", "wrapper", "gradlew", "gradle user home", "gradle home", "GRADLE_USER_HOME", "isolated projects", "war"}
}
