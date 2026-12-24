package workbench

import (
	"context"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const mavenSettingsPage = "build.maven"

type mavenPreferences struct {
	Home, UserSettings, LocalRepository, Toolchains string
	RunnerJRE, ActiveProfiles, Threads, DaemonHome  string
	RunTestsUsing                                   string
	ProfileChoices, LinkedPOMs                      string
	UpdateSnapshots, Daemon                         bool
	DownloadSources, DelegateBuild                  bool
	Offline, SkipTests                              bool
}

type mavenSettings struct {
	Global   mavenPreferences
	Projects map[string]mavenPreferences
}

type mavenSettingsDraft struct {
	Global, Project               mavenPreferences
	ProjectScope, ProjectOverride bool
}

func defaultMavenPreferences() mavenPreferences { return mavenPreferences{} }

func normalizeMavenPreferences(preferences mavenPreferences) mavenPreferences {
	preferences.Threads = strings.TrimSpace(preferences.Threads)
	preferences.ActiveProfiles = strings.TrimSpace(preferences.ActiveProfiles)
	return preferences
}

func cloneMavenSettings(settings mavenSettings) mavenSettings {
	settings.Global = normalizeMavenPreferences(settings.Global)
	settings.Projects = maps.Clone(settings.Projects)
	if settings.Projects == nil {
		settings.Projects = make(map[string]mavenPreferences)
	}
	for root, preferences := range settings.Projects {
		settings.Projects[root] = normalizeMavenPreferences(preferences)
	}
	return settings
}

func (w *workbench) mavenSettingsDraft(root string) mavenSettingsDraft {
	settings := cloneMavenSettings(w.mavenPreferences.Get())
	project, overridden := settings.Projects[root]
	if !overridden {
		project = settings.Global
	}
	return mavenSettingsDraft{Global: settings.Global, Project: project, ProjectScope: root != "", ProjectOverride: overridden}
}

func (draft mavenSettingsDraft) dirty(saved mavenSettingsDraft) bool {
	return draft.Global != saved.Global || draft.ProjectOverride != saved.ProjectOverride ||
		draft.ProjectOverride && draft.Project != saved.Project
}

func mavenSettingsDraftEqual(a, b mavenSettingsDraft) bool {
	return a.Global == b.Global && a.Project == b.Project &&
		a.ProjectScope == b.ProjectScope && a.ProjectOverride == b.ProjectOverride
}

func (w *workbench) effectiveMavenPreferences(root string) mavenPreferences {
	settings := cloneMavenSettings(w.mavenPreferences.Get())
	if preferences, ok := settings.Projects[root]; root != "" && ok {
		return preferences
	}
	return settings.Global
}

func (w *workbench) applyMavenSettings(d *settingsDialog) error {
	next, saved := d.maven.Get(), d.savedMaven
	if !next.dirty(saved) {
		return nil
	}
	settings := cloneMavenSettings(w.mavenPreferences.Get())
	if next.Global != saved.Global {
		settings.Global = normalizeMavenPreferences(next.Global)
	}
	if d.projectRoot != "" && (next.ProjectOverride != saved.ProjectOverride ||
		next.ProjectOverride && next.Project != saved.Project) {
		preferences := normalizeMavenPreferences(next.Project)
		if !next.ProjectOverride || preferences == settings.Global {
			delete(settings.Projects, d.projectRoot)
		} else {
			settings.Projects[d.projectRoot] = preferences
		}
	}
	if err := w.mavenPreferences.Set(settings); err != nil {
		return err
	}
	d.savedMaven = w.mavenSettingsDraft(d.projectRoot)
	d.maven.Set(d.savedMaven)
	w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
	if tree := w.project.Get(); tree != nil && tree.root != nil &&
		(d.projectRoot == "" || tree.root.Path == d.projectRoot) && mavenProjectPresent(tree) {
		w.reloadMavenProject(tree)
	}
	return nil
}

func (w *workbench) updateMavenProjectPreferences(root string, mutate func(*mavenPreferences)) mavenPreferences {
	settings := cloneMavenSettings(w.mavenPreferences.Get())
	cur := settings.Global
	if root != "" {
		if projectPrefs, ok := settings.Projects[root]; ok {
			cur = projectPrefs
		}
	}
	mutate(&cur)
	cur = normalizeMavenPreferences(cur)
	if root != "" {
		if cur == settings.Global {
			delete(settings.Projects, root)
		} else {
			settings.Projects[root] = cur
		}
	} else {
		settings.Global = cur
	}
	w.storeSetting(w.mavenPreferences.Set(settings))
	return cur
}

func (w *workbench) toggleMavenOffline(root string) bool {
	return w.updateMavenProjectPreferences(root, func(p *mavenPreferences) {
		p.Offline = !p.Offline
	}).Offline
}

func (w *workbench) toggleMavenSkipTests(root string) bool {
	return w.updateMavenProjectPreferences(root, func(p *mavenPreferences) {
		p.SkipTests = !p.SkipTests
	}).SkipTests
}

func parseMavenProfileChoices(raw string) map[string]bool {
	out := make(map[string]bool)
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		id, val, ok := strings.Cut(entry, "=")
		id = strings.TrimSpace(id)
		if !ok || id == "" {
			continue
		}
		out[id] = val == "1" || strings.EqualFold(val, "true")
	}
	return out
}

func formatMavenProfileChoices(choices map[string]bool) string {
	if len(choices) == 0 {
		return ""
	}
	keys := make([]string, 0, len(choices))
	for k := range choices {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		if choices[k] {
			parts = append(parts, k+"=1")
		} else {
			parts = append(parts, k+"=0")
		}
	}
	return strings.Join(parts, ",")
}

func (w *workbench) mavenProfileChoices(root string) map[string]bool {
	return parseMavenProfileChoices(w.effectiveMavenPreferences(root).ProfileChoices)
}

func parseIdeaProfilesToChoices(activeProfiles string) map[string]bool {
	out := make(map[string]bool)
	for _, raw := range strings.Split(activeProfiles, ",") {
		tok := strings.TrimSpace(raw)
		if tok == "" {
			continue
		}
		if strings.HasPrefix(tok, "!") || strings.HasPrefix(tok, "-") {
			if id := strings.TrimSpace(strings.TrimLeft(tok, "!-")); id != "" {
				out[id] = false
			}
			continue
		}
		if id := strings.TrimSpace(strings.TrimLeft(tok, "+")); id != "" {
			out[id] = true
		}
	}
	return out
}

func (w *workbench) cachedIdeaMavenActiveProfiles(root string) string {
	if root == "" {
		return ""
	}
	tree := w.projectTreeForPath(root)
	if tree != nil && tree.root != nil && tree.root.Path == root {
		rev := tree.revision.Get()
		var model *workspace.MavenProjectModel
		if tree.maven != nil {
			model = tree.maven.model.GetUntracked()
		}
		if tree.ideaMavenProfilesValid && tree.ideaMavenProfilesRev == rev && tree.ideaMavenProfilesModel == model {
			return tree.ideaMavenProfiles
		}
		var pomProfileIDs []string
		if model != nil {
			for _, p := range collectAllMavenProfiles([]*workspace.MavenProjectModel{model}) {
				pomProfileIDs = append(pomProfileIDs, p.ID)
			}
		} else {
			pomProfileIDs = workspace.ProjectPOMProfileIDs(root)
		}
		resolved := workspace.ResolveIdeaMavenActiveProfiles(root, pomProfileIDs)
		tree.ideaMavenProfiles = resolved
		tree.ideaMavenProfilesRev = rev
		tree.ideaMavenProfilesModel = model
		tree.ideaMavenProfilesValid = true
		return resolved
	}
	return workspace.ResolveIdeaMavenActiveProfiles(root, workspace.ProjectPOMProfileIDs(root))
}

func (w *workbench) toggleMavenProfile(root string, profile workspace.MavenProfile) {
	var ideaActive string
	if root != "" {
		curPrefs := w.effectiveMavenPreferences(root)
		if strings.TrimSpace(curPrefs.ProfileChoices) == "" && strings.TrimSpace(curPrefs.ActiveProfiles) == "" {
			ideaActive = w.cachedIdeaMavenActiveProfiles(root)
		}
	}
	w.updateMavenProjectPreferences(root, func(p *mavenPreferences) {
		choices := parseMavenProfileChoices(p.ProfileChoices)
		if len(choices) == 0 && strings.TrimSpace(p.ActiveProfiles) == "" && ideaActive != "" {
			// Materialize .idea/misc.xml defaults on the first toggle so other
			// .idea-enabled/disabled profiles are preserved, then invert the clicked profile.
			choices = parseIdeaProfilesToChoices(ideaActive)
			choices[profile.ID] = !profile.Active
			p.ProfileChoices = formatMavenProfileChoices(choices)
			return
		}
		cur, exists := choices[profile.ID]
		// Cycle matches IntelliJ / standard Maven toggle:
		// explicit disabled -> explicit enabled -> default; from default -> opposite of active state.
		if exists && !cur {
			choices[profile.ID] = true
		} else if exists && cur {
			delete(choices, profile.ID)
		} else {
			choices[profile.ID] = !profile.Active
		}
		p.ProfileChoices = formatMavenProfileChoices(choices)
	})
}

func (w *workbench) mavenLinkedPOMs(root string) []string {
	raw := w.effectiveMavenPreferences(root).LinkedPOMs
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !slices.Contains(out, line) {
			out = append(out, line)
		}
	}
	return out
}

func (w *workbench) addMavenLinkedPOM(root, pomPath string) {
	pomPath = filepath.Clean(strings.TrimSpace(pomPath))
	if pomPath == "" {
		return
	}
	w.updateMavenProjectPreferences(root, func(p *mavenPreferences) {
		var list []string
		for _, line := range strings.Split(p.LinkedPOMs, "\n") {
			line = strings.TrimSpace(line)
			if line != "" && !slices.Contains(list, line) {
				list = append(list, line)
			}
		}
		if !slices.Contains(list, pomPath) {
			list = append(list, pomPath)
		}
		p.LinkedPOMs = strings.Join(list, "\n")
	})
}

func mergeMavenActiveProfiles(baseActive string, choices map[string]bool) string {
	var tokens []string
	seen := make(map[string]bool)
	for _, tok := range strings.Split(baseActive, ",") {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		cleanID := strings.TrimLeft(tok, "+!-")
		if _, overridden := choices[cleanID]; overridden {
			continue
		}
		if !seen[tok] {
			seen[tok] = true
			tokens = append(tokens, tok)
		}
	}
	keys := make([]string, 0, len(choices))
	for k := range choices {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, id := range keys {
		tok := id
		if !choices[id] {
			tok = "!" + id
		}
		if !seen[tok] {
			seen[tok] = true
			tokens = append(tokens, tok)
		}
	}
	return strings.Join(tokens, ",")
}

func (w *workbench) effectiveMavenExecutionSettings(root string) workspace.MavenExecutionSettings {
	preferences := w.effectiveMavenPreferences(root)
	runnerJRE := preferences.RunnerJRE
	if runnerJRE == "" {
		runnerJRE = w.effectiveJavaHome(root)
	}
	activeProfiles := mergeMavenActiveProfiles(preferences.ActiveProfiles, parseMavenProfileChoices(preferences.ProfileChoices))
	if activeProfiles == "" && root != "" && strings.TrimSpace(preferences.ActiveProfiles) == "" && strings.TrimSpace(preferences.ProfileChoices) == "" {
		activeProfiles = w.cachedIdeaMavenActiveProfiles(root)
	}
	return workspace.MavenExecutionSettings{
		Home: preferences.Home, UserSettings: preferences.UserSettings, LocalRepository: preferences.LocalRepository,
		Toolchains: preferences.Toolchains, RunnerJRE: runnerJRE, ActiveProfiles: activeProfiles,
		Threads: preferences.Threads, DaemonHome: preferences.DaemonHome,
		UpdateSnapshots: preferences.UpdateSnapshots, Daemon: preferences.Daemon,
		Offline: preferences.Offline, SkipTests: preferences.SkipTests,
	}
}

func (w *workbench) mavenSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	read := func() mavenPreferences {
		draft := d.maven.Get()
		if draft.ProjectScope {
			return draft.Project
		}
		return draft.Global
	}
	change := func(update func(*mavenPreferences)) {
		d.maven.Update(func(draft mavenSettingsDraft) mavenSettingsDraft {
			if draft.ProjectScope {
				if !draft.ProjectOverride {
					draft.Project = draft.Global
					draft.ProjectOverride = true
				}
				update(&draft.Project)
				draft.Project = normalizeMavenPreferences(draft.Project)
				if draft.Project == draft.Global {
					draft.ProjectOverride = false
					draft.Project = draft.Global
				}
				return draft
			}
			update(&draft.Global)
			draft.Global = normalizeMavenPreferences(draft.Global)
			return draft
		})
	}
	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.maven", func() bool { return d.maven.Get().ProjectScope }, func(project bool) {
			d.maven.Update(func(draft mavenSettingsDraft) mavenSettingsDraft {
				draft.ProjectScope = project
				return draft
			})
		})
	}
	settingsRow := func(label func() string, control core.Node, hint core.Node) core.Node {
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
	description := func(id string, label func() string) core.Node {
		return core.Text{TestID: "settings.maven." + id, ContentFunc: label, Style: core.Style{FontSize: labelSize, MaxWidth: core.Pt(560)},
			StyleFunc: ui.Colored(role(cx, "textMuted"))}
	}
	pathControl := func(id string, label, placeholder func() string, readValue func(mavenPreferences) string,
		write func(*mavenPreferences, string), title func() string, file bool) core.Node {
		input := core.Input{TestID: "settings.maven." + id, LabelFunc: label, PlaceholderFunc: placeholder,
			Value: func() string { return readValue(read()) }, NoAutoCorrect: true,
			OnChange:  func(text string) { change(func(p *mavenPreferences) { write(p, text) }) },
			Style:     core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4, FontFamily: codeFont, FlexGrow: 1, FlexBasis: core.Pt(230), MinWidth: core.Pt(140)},
			StyleFunc: func() core.Style { return settingsFieldStyle(cx) }}
		browse := iconButton(cx, "settings.maven."+id+".browse", title, icons.Folder, 28, func() {
			start := readValue(read())
			if file {
				cx.PickFiles(core.PickFilesOptions{Title: title(), Start: start}, func(files []core.File, err error) {
					if err == nil && len(files) == 1 {
						change(func(p *mavenPreferences) { write(p, files[0].Path) })
					}
				})
				return
			}
			cx.PickDirectories(core.PickDirectoriesOptions{Title: title(), Start: start}, func(dirs []core.Directory, err error) {
				if err == nil && len(dirs) == 1 {
					change(func(p *mavenPreferences) { write(p, dirs[0].Path) })
				}
			})
		})
		return core.View{Style: core.Style{Direction: core.Row, Gap: 6, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
			Children: []core.Node{input, browse}}
	}
	pathField := func(id string, label, placeholder func() string, readValue func(mavenPreferences) string,
		write func(*mavenPreferences, string), title func() string, file bool, hint func() string) core.Node {
		return settingsRow(label, pathControl(id, label, placeholder, readValue, write, title, file), description(id+".hint", hint))
	}
	checkbox := func(id string, label, hint func() string, readValue func(mavenPreferences) bool,
		write func(*mavenPreferences, bool)) core.Node {
		check := settingsCheckbox(cx, "settings.maven."+id, label,
			func() bool { return readValue(read()) }, func(value bool) { change(func(p *mavenPreferences) { write(p, value) }) })
		return settingsCheckboxHint(cx, check, hint)
	}
	threadCount := core.Input{TestID: "settings.maven.threads", LabelFunc: tr.SettingsMavenThreads,
		PlaceholderFunc: tr.SettingsMavenThreadsHint, Value: func() string { return read().Threads }, NoAutoCorrect: true,
		Invalid:  func() bool { value := read().Threads; return value != "" && !workspace.ValidMavenThreadCount(value) },
		OnChange: func(value string) { change(func(p *mavenPreferences) { p.Threads = value }) },
		Style:    core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4, FontFamily: codeFont, FlexGrow: 1, FlexBasis: core.Pt(160), MinWidth: core.Pt(140)},
		StyleFunc: func() core.Style {
			style := settingsFieldStyle(cx)
			if value := read().Threads; value != "" && !workspace.ValidMavenThreadCount(value) {
				style = style.Merge(core.Style{AriaInvalid: &core.Style{BorderColor: role(cx, "danger")()}})
			}
			return style
		}}
	threadControl := core.View{Style: core.Style{Direction: core.Row, Width: core.Pct(100), Gap: 6}, Children: []core.Node{threadCount}}
	threadHint := core.Text{TestID: "settings.maven.threads.hint", ContentFunc: func() string {
		if value := read().Threads; value != "" && !workspace.ValidMavenThreadCount(value) {
			return tr.SettingsMavenThreadsInvalid()
		}
		return tr.SettingsMavenThreadsDescription()
	}, Style: core.Style{FontSize: labelSize, MaxWidth: core.Pt(560)}, StyleFunc: func() core.Style {
		if value := read().Threads; value != "" && !workspace.ValidMavenThreadCount(value) {
			return ui.Colored(role(cx, "danger"))()
		}
		return ui.Colored(role(cx, "textMuted"))()
	}}
	profiles := core.Input{TestID: "settings.maven.activeProfiles", LabelFunc: tr.SettingsMavenActiveProfiles,
		PlaceholderFunc: tr.SettingsMavenActiveProfilesHint, Value: func() string { return read().ActiveProfiles }, NoAutoCorrect: true,
		OnChange:  func(value string) { change(func(p *mavenPreferences) { p.ActiveProfiles = value }) },
		Style:     core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4, FontFamily: codeFont, FlexGrow: 1, FlexBasis: core.Pt(230), MinWidth: core.Pt(140)},
		StyleFunc: func() core.Style { return settingsFieldStyle(cx) }}
	profilesControl := core.View{Style: core.Style{Direction: core.Row, Width: core.Pct(100), Gap: 6}, Children: []core.Node{profiles}}
	daemonEnabled := settingsCheckbox(cx, "settings.maven.daemon", tr.SettingsMavenDaemon,
		func() bool { return read().Daemon }, func(value bool) { change(func(p *mavenPreferences) { p.Daemon = value }) })
	daemonHome := core.View{Style: core.Style{Width: core.Pct(100)},
		StyleFunc: func() core.Style {
			if !read().Daemon {
				return core.Style{Display: core.DisplayNone}
			}
			return core.Style{}
		}, Children: []core.Node{pathField("daemonHome", tr.SettingsMavenDaemonHome, tr.SettingsMavenDaemonHomeHint,
			func(p mavenPreferences) string { return p.DaemonHome }, func(p *mavenPreferences, value string) { p.DaemonHome = value },
			tr.SettingsMavenChooseDaemonHome, false, tr.SettingsMavenDaemonHomeDescription)}}
	effectiveRepoDisplay := func() string {
		cur := read()
		repo, source := workspace.ResolveEffectiveMavenLocalRepository(d.projectRoot, workspace.MavenExecutionSettings{
			Home:            cur.Home,
			UserSettings:    cur.UserSettings,
			LocalRepository: cur.LocalRepository,
		})
		if repo == "" {
			return ""
		}
		if source == "" {
			return repo
		}
		return tr.SettingsMavenEffectiveLocalRepositoryValue(repo, source)
	}
	effectiveRepoNode := core.Text{
		TestID:      "settings.maven.effectiveLocalRepository",
		ContentFunc: effectiveRepoDisplay,
		Style:       core.Style{FontFamily: codeFont, FontSize: labelSize, Padding: core.Edges{Top: 6}, MaxWidth: core.Pt(560)},
		StyleFunc:   ui.Colored(role(cx, "text")),
	}
	detectedText := core.NewSignal(cx, tr.SettingsMavenDetecting())
	detectedError := core.NewSignal(cx, false)
	var detectGen uint64
	mavenSourceLabel := func(src workspace.MavenSource) string {
		switch src {
		case workspace.MavenSourceSettings:
			return tr.SettingsMavenSourceSettings()
		case workspace.MavenSourceWrapper:
			return tr.SettingsMavenSourceWrapper()
		case workspace.MavenSourceEnv:
			return tr.SettingsMavenSourceEnv()
		case workspace.MavenSourcePath:
			return tr.SettingsMavenSourcePath()
		case workspace.MavenSourceWellKnown:
			return tr.SettingsMavenSourceWellKnown()
		case workspace.MavenSourceDaemon:
			return tr.SettingsMavenSourceDaemon()
		default:
			return string(src)
		}
	}
	cx.Effect(func() {
		cur := read()
		detectGen++
		gen := detectGen
		home := strings.TrimSpace(cur.Home)
		daemon := cur.Daemon
		daemonHome := strings.TrimSpace(cur.DaemonHome)
		runnerJRE := strings.TrimSpace(cur.RunnerJRE)
		if runnerJRE == "" {
			runnerJRE = w.effectiveJavaHome(d.projectRoot)
		}
		projectRoot := d.projectRoot
		detectedError.Set(false)
		detectedText.Set(tr.SettingsMavenDetecting())
		go func() {
			resolved, err := workspace.DetectMaven(context.Background(), workspace.MavenResolveOptions{
				Settings: workspace.MavenExecutionSettings{
					Home:       home,
					RunnerJRE:  runnerJRE,
					Daemon:     daemon,
					DaemonHome: daemonHome,
				},
				ProjectRoot:  projectRoot,
				ProbeVersion: true,
			})
			cx.Post(func() {
				if w.settings != d || detectGen != gen {
					return
				}
				if err != nil {
					detectedError.Set(true)
					if home != "" || (daemon && daemonHome != "") {
						detectedText.Set(w.reason(err))
					} else {
						detectedText.Set(tr.SettingsMavenNotFoundStatus())
					}
					return
				}
				detectedError.Set(false)
				srcLabel := mavenSourceLabel(resolved.Source)
				if resolved.Version != "" {
					detectedText.Set(tr.SettingsMavenDetectedValue(resolved.Version, resolved.Executable, srcLabel))
				} else {
					detectedText.Set(tr.SettingsMavenDetectedPathOnly(resolved.Executable, srcLabel))
				}
			})
		}()
	})
	detectedNode := core.Text{
		TestID:      "settings.maven.detected",
		ContentFunc: detectedText.Get,
		Style:       core.Style{FontFamily: codeFont, FontSize: labelSize, Padding: core.Edges{Top: 6}, MaxWidth: core.Pt(560)},
		StyleFunc: func() core.Style {
			if detectedError.Get() {
				return ui.Colored(role(cx, "danger"))()
			}
			return ui.Colored(role(cx, "text"))()
		},
	}
	return settingsPageWithHeader(mavenSettingsPage,
		settingsBreadcrumbWithActions(cx, scope, tr.SettingsBuildExecutionDeployment, tr.SettingsMaven),
		settingsSectionTitle(cx, tr.SettingsMavenBuild),
		checkbox("updateSnapshots", tr.SettingsMavenUpdateSnapshots, tr.SettingsMavenUpdateSnapshotsDescription,
			func(p mavenPreferences) bool { return p.UpdateSnapshots }, func(p *mavenPreferences, value bool) { p.UpdateSnapshots = value }),
		settingsRow(tr.SettingsMavenThreads, threadControl, threadHint),
		settingsSectionTitle(cx, tr.SettingsMavenEnvironment),
		pathField("home", tr.SettingsMavenHome, tr.SettingsMavenHomeHint,
			func(p mavenPreferences) string { return p.Home }, func(p *mavenPreferences, value string) { p.Home = value },
			tr.SettingsMavenChooseHome, false, tr.SettingsMavenHomeDescription),
		settingsRow(tr.SettingsMavenDetected, detectedNode, core.Text{}),
		pathField("userSettings", tr.SettingsMavenUserSettings, tr.SettingsMavenUserSettingsHint,
			func(p mavenPreferences) string { return p.UserSettings }, func(p *mavenPreferences, value string) { p.UserSettings = value },
			tr.SettingsMavenChooseUserSettings, true, tr.SettingsMavenUserSettingsDescription),
		pathField("localRepository", tr.SettingsMavenLocalRepository, tr.SettingsMavenLocalRepositoryHint,
			func(p mavenPreferences) string { return p.LocalRepository }, func(p *mavenPreferences, value string) { p.LocalRepository = value },
			tr.SettingsMavenChooseLocalRepository, false, tr.SettingsMavenLocalRepositoryDescription),
		settingsRow(tr.SettingsMavenEffectiveLocalRepository, effectiveRepoNode, core.Text{}),
		pathField("toolchains", tr.SettingsMavenToolchains, tr.SettingsMavenToolchainsHint,
			func(p mavenPreferences) string { return p.Toolchains }, func(p *mavenPreferences, value string) { p.Toolchains = value },
			tr.SettingsMavenChooseToolchains, true, tr.SettingsMavenToolchainsDescription),
		settingsSectionTitle(cx, tr.SettingsMavenImporting),
		checkbox("downloadSources", tr.SettingsMavenDownloadSources, tr.SettingsMavenDownloadSourcesHint,
			func(p mavenPreferences) bool { return p.DownloadSources }, func(p *mavenPreferences, value bool) { p.DownloadSources = value }),
		settingsSectionTitle(cx, tr.SettingsMavenRunner),
		checkbox("delegateBuild", tr.SettingsMavenDelegateBuild, tr.SettingsMavenDelegateBuildHint,
			func(p mavenPreferences) bool { return p.DelegateBuild }, func(p *mavenPreferences, value bool) { p.DelegateBuild = value }),
		settingsRow(tr.SettingsMavenRunTestsUsing,
			w.welcomeSelect(cx, welcomePicker{
				id: "settings.maven.runTestsUsing", label: tr.SettingsMavenRunTestsUsing, minWidth: 180,
				options: []func() string{tr.SettingsGradleUsingNativeIDEA, tr.SettingsMaven},
				selected: func() int {
					if read().RunTestsUsing == "maven" {
						return 1
					}
					return 0
				},
				choose: func(i int) {
					val := "ide"
					if i == 1 {
						val = "maven"
					}
					change(func(p *mavenPreferences) { p.RunTestsUsing = val })
				},
			}),
			description("runTestsUsing.hint", tr.SettingsMavenRunTestsUsingHint)),
		pathField("runnerJre", tr.SettingsMavenRunnerJRE, tr.SettingsMavenRunnerJREHint,
			func(p mavenPreferences) string { return p.RunnerJRE }, func(p *mavenPreferences, value string) { p.RunnerJRE = value },
			tr.SettingsMavenChooseRunnerJRE, false, tr.SettingsMavenRunnerJREDescription),
		settingsRow(tr.SettingsMavenActiveProfiles, profilesControl, description("activeProfiles.hint", tr.SettingsMavenActiveProfilesDescription)),
		settingsCheckboxHint(cx, daemonEnabled, tr.SettingsMavenDaemonDescription),
		daemonHome,
	)
}

func mavenPageSearchTerms(tr locales.Messages) []string {
	en := locales.In("en")
	return []string{tr.SettingsMaven(), en.SettingsMaven(), tr.SettingsMavenUpdateSnapshots(), en.SettingsMavenUpdateSnapshots(),
		tr.SettingsMavenThreads(), en.SettingsMavenThreads(), tr.SettingsMavenHome(), en.SettingsMavenHome(),
		tr.SettingsMavenDetected(), en.SettingsMavenDetected(),
		tr.SettingsMavenUserSettings(), en.SettingsMavenUserSettings(), tr.SettingsMavenLocalRepository(), en.SettingsMavenLocalRepository(),
		tr.SettingsMavenEffectiveLocalRepository(), en.SettingsMavenEffectiveLocalRepository(),
		tr.SettingsMavenToolchains(), en.SettingsMavenToolchains(), tr.SettingsMavenImporting(), en.SettingsMavenImporting(),
		tr.SettingsMavenDownloadSources(), en.SettingsMavenDownloadSources(), tr.SettingsMavenDelegateBuild(), en.SettingsMavenDelegateBuild(),
		tr.SettingsMavenRunTestsUsing(), en.SettingsMavenRunTestsUsing(), tr.SettingsMavenRunnerJRE(), en.SettingsMavenRunnerJRE(),
		tr.SettingsMavenActiveProfiles(), en.SettingsMavenActiveProfiles(), tr.SettingsMavenDaemon(), en.SettingsMavenDaemon(),
		tr.SettingsMavenDaemonHome(), en.SettingsMavenDaemonHome(), "java", "jdk", "jvm", "mvn", "mvnw", "mvnd", "maven", "pom.xml"}
}
