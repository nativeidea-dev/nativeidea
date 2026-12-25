package workbench

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	mavenPaneID = "maven"
	mavenToolID = "toolwindow.maven"
)

type mavenNodeKind uint8

const (
	mavenNodeProfiles mavenNodeKind = iota + 1
	mavenNodeProfile
	mavenNodeProject
	mavenNodeModule
	mavenNodeLifecycle
	mavenNodePhase
	mavenNodePlugins
	mavenNodePlugin
	mavenNodePluginGoal
	mavenNodeDependencies
	mavenNodeDependency
	mavenNodeRunConfigs
	mavenNodeRunConfig
)

type mavenNodeMeta struct {
	kind       mavenNodeKind
	projectDir string
	modulePath string
	label      string
	detail     string
	phase      string
	goal       string
	profile    workspace.MavenProfile
	runConfig  *goRunConfig
}

type mavenTreeSnapshot struct {
	items []base.TreeItem
	meta  map[string]mavenNodeMeta
}

type mavenToolState struct {
	model           *core.Signal[*workspace.MavenProjectModel]
	linkedModels    *core.Signal[[]*workspace.MavenProjectModel]
	loading         *core.Signal[bool]
	reloadPending   *core.Signal[bool]
	errorText       *core.Signal[string]
	selected        *core.Signal[string]
	expanded        *core.Signal[[]string]
	executeGoalOpen *core.Signal[bool]
	executeGoalText *core.Signal[string]
	expandedInited  bool
	request         uint64
}

func newMavenToolState(cx *core.Scope) *mavenToolState {
	return &mavenToolState{
		model:           core.NewSignal(cx, (*workspace.MavenProjectModel)(nil)),
		linkedModels:    core.NewSignalFunc(cx, []*workspace.MavenProjectModel(nil), nil),
		loading:         core.NewSignal(cx, false),
		reloadPending:   core.NewSignal(cx, false),
		errorText:       core.NewSignal(cx, ""),
		selected:        core.NewSignal(cx, ""),
		expanded:        core.NewSignalFunc(cx, []string{"mvn:project:0"}, slices.Equal[[]string]),
		executeGoalOpen: core.NewSignal(cx, false),
		executeGoalText: core.NewSignal(cx, ""),
	}
}

func (w *workbench) reloadMavenProject(tree *projectTree) {
	if tree == nil || tree.root == nil || tree.maven == nil || w.cx.Disposed() || w.disposed {
		return
	}
	state := tree.maven
	state.request++
	req := state.request
	state.loading.Set(true)
	state.reloadPending.Set(false)
	state.errorText.Set("")
	rootPath := tree.root.Path
	trusted := tree.trusted != nil && tree.trusted.GetUntracked()
	mavenSettings := w.effectiveMavenExecutionSettings(rootPath)
	jdkHome := w.effectiveJavaJDKForRoot(rootPath, mavenSettings.RunnerJRE)
	linkedPOMs := w.mavenLinkedPOMs(rootPath)
	go func() {
		if tree.ctx.Err() != nil || w.cx.Disposed() {
			return
		}
		jdkVersion := workspace.ReadJavaSDKVersionFromRelease(jdkHome)
		if jdkVersion == "" && trusted && jdkHome != "" {
			if sdk, err := workspace.ValidateJavaSDK(jdkHome); err == nil {
				jdkVersion = sdk.Version
			}
		}
		actCtx := workspace.DefaultMavenProfileActivationContext(rootPath, jdkVersion, mavenSettings.ActiveProfiles)
		model, err := tree.root.InspectMavenProjectWithOptions(actCtx, mavenSettings)
		var linked []*workspace.MavenProjectModel
		rootPOM := filepath.Clean(filepath.Join(rootPath, "pom.xml"))
		for _, pomPath := range linkedPOMs {
			clean := filepath.Clean(pomPath)
			if clean == rootPOM {
				continue
			}
			extCtx := workspace.DefaultMavenProfileActivationContext(filepath.Dir(clean), jdkVersion, mavenSettings.ActiveProfiles)
			if extModel, extErr := workspace.InspectMavenPOMFile(clean, extCtx, mavenSettings); extErr == nil && extModel != nil {
				linked = append(linked, extModel)
			}
		}
		if tree.ctx.Err() != nil || w.cx.Disposed() {
			return
		}
		w.cx.Post(func() {
			if tree.ctx.Err() != nil || w.cx.Disposed() || w.disposed || w.project.Get() != tree || state.request != req {
				return
			}
			state.loading.Set(false)
			if err != nil && len(linked) == 0 {
				state.model.Set(nil)
				state.linkedModels.Set(nil)
				state.errorText.Set(w.reason(err))
				tree.refreshJVMLayout()
				return
			}
			state.model.Set(model)
			state.linkedModels.Set(linked)
			if !state.expandedInited {
				state.expandedInited = true
				var initExpanded []string
				if model != nil {
					initExpanded = append(initExpanded, "mvn:project:0")
				}
				for i := range linked {
					initExpanded = append(initExpanded, "mvn:project:"+strconv.Itoa(i+1))
				}
				if len(initExpanded) > 0 {
					state.expanded.Set(initExpanded)
				}
			}
			tree.refreshJVMLayout()
		})
	}()
}

func collectAllMavenProfiles(models []*workspace.MavenProjectModel) []workspace.MavenProfile {
	seen := make(map[string]bool)
	var out []workspace.MavenProfile
	add := func(profs []workspace.MavenProfile) {
		for _, p := range profs {
			if p.ID == "" || seen[p.ID] {
				continue
			}
			seen[p.ID] = true
			out = append(out, p)
		}
	}
	var walkMods func(mods []workspace.MavenModule)
	walkMods = func(mods []workspace.MavenModule) {
		for _, m := range mods {
			add(m.Profiles)
			if len(m.Submodules) > 0 {
				walkMods(m.Submodules)
			}
		}
	}
	for _, m := range models {
		if m == nil {
			continue
		}
		add(m.Profiles)
		walkMods(m.Modules)
	}
	slices.SortStableFunc(out, func(a, b workspace.MavenProfile) int {
		return strings.Compare(strings.ToLower(a.ID), strings.ToLower(b.ID))
	})
	return out
}

func mavenRunConfigsForModule(configs []goRunConfig, isRoot bool, modulePath string) []goRunConfig {
	cleanMod := strings.Trim(filepath.ToSlash(strings.TrimSpace(modulePath)), "/")
	if cleanMod == "." {
		cleanMod = ""
	}
	var out []goRunConfig
	for _, cfg := range configs {
		switch cfg.TypeID {
		case "maven", "spring-boot", "application":
		default:
			continue
		}
		if cfg.TypeID == "application" && cfg.BuildTool != "maven-java" {
			continue
		}
		cfgMod := strings.Trim(filepath.ToSlash(strings.TrimSpace(cfg.ModuleDir)), "/")
		if cfgMod == "." {
			cfgMod = ""
		}
		if isRoot {
			if cfgMod == "" {
				out = append(out, cfg)
			}
		} else if cfgMod == cleanMod {
			out = append(out, cfg)
		}
	}
	return out
}

func buildMavenTreeSnapshot(models []*workspace.MavenProjectModel, configs []goRunConfig, tr locales.Messages) mavenTreeSnapshot {
	snap := mavenTreeSnapshot{
		meta: make(map[string]mavenNodeMeta),
	}
	if len(models) == 0 {
		return snap
	}

	profiles := collectAllMavenProfiles(models)
	if len(profiles) > 0 {
		profChildren := make([]base.TreeItem, 0, len(profiles))
		for _, prof := range profiles {
			id := "mvn:profile:" + prof.ID
			snap.meta[id] = mavenNodeMeta{
				kind:    mavenNodeProfile,
				label:   prof.ID,
				profile: prof,
			}
			profChildren = append(profChildren, base.TreeItem{
				ID:    id,
				Label: prof.ID,
			})
		}
		snap.meta["mvn:profiles"] = mavenNodeMeta{
			kind:  mavenNodeProfiles,
			label: tr.MavenToolProfiles(),
		}
		snap.items = append(snap.items, base.TreeItem{
			ID:       "mvn:profiles",
			Label:    tr.MavenToolProfiles(),
			Children: profChildren,
		})
	}

	buildLifecycleNode := func(prefix, projectDir, modulePath string, phases []string) base.TreeItem {
		if len(phases) == 0 {
			phases = workspace.StandardMavenLifecycles
		}
		lcID := prefix + ":lifecycle"
		snap.meta[lcID] = mavenNodeMeta{
			kind:       mavenNodeLifecycle,
			projectDir: projectDir,
			modulePath: modulePath,
			label:      tr.MavenToolLifecycle(),
		}
		phaseItems := make([]base.TreeItem, 0, len(phases))
		for _, phase := range phases {
			pid := lcID + ":" + phase
			snap.meta[pid] = mavenNodeMeta{
				kind:       mavenNodePhase,
				projectDir: projectDir,
				modulePath: modulePath,
				label:      phase,
				phase:      phase,
			}
			phaseItems = append(phaseItems, base.TreeItem{
				ID:    pid,
				Label: phase,
			})
		}
		return base.TreeItem{
			ID:       lcID,
			Label:    tr.MavenToolLifecycle(),
			Children: phaseItems,
		}
	}

	buildPluginsNode := func(prefix, projectDir, modulePath string, plugins []workspace.MavenPlugin) base.TreeItem {
		pluginsID := prefix + ":plugins"
		snap.meta[pluginsID] = mavenNodeMeta{
			kind:       mavenNodePlugins,
			projectDir: projectDir,
			modulePath: modulePath,
			label:      tr.MavenToolPlugins(),
		}
		pluginItems := make([]base.TreeItem, 0, len(plugins))
		for i, pl := range plugins {
			plID := pluginsID + ":" + strconv.Itoa(i) + ":" + pl.ArtifactID
			displayPrefix := pl.Prefix
			if displayPrefix == "" {
				displayPrefix = pl.ArtifactID
			}
			coords := "(" + pl.Coordinates() + ")"
			snap.meta[plID] = mavenNodeMeta{
				kind:       mavenNodePlugin,
				projectDir: projectDir,
				modulePath: modulePath,
				label:      displayPrefix,
				detail:     coords,
			}
			goalItems := make([]base.TreeItem, 0, len(pl.Goals))
			for _, g := range pl.Goals {
				gid := plID + ":" + g
				goalLabel := displayPrefix + ":" + g
				goalCmd := goalLabel
				if pl.GroupID != "" && pl.GroupID != "org.apache.maven.plugins" && pl.ArtifactID != "" {
					goalCmd = pl.Coordinates() + ":" + g
				}
				snap.meta[gid] = mavenNodeMeta{
					kind:       mavenNodePluginGoal,
					projectDir: projectDir,
					modulePath: modulePath,
					label:      goalLabel,
					goal:       goalCmd,
				}
				goalItems = append(goalItems, base.TreeItem{
					ID:    gid,
					Label: goalLabel,
				})
			}
			pluginItems = append(pluginItems, base.TreeItem{
				ID:       plID,
				Label:    displayPrefix,
				Children: goalItems,
			})
		}
		return base.TreeItem{
			ID:       pluginsID,
			Label:    tr.MavenToolPlugins(),
			Children: pluginItems,
		}
	}

	buildDependenciesNode := func(prefix, projectDir, modulePath string, deps []workspace.JavaDependency) (base.TreeItem, bool) {
		if len(deps) == 0 {
			return base.TreeItem{}, false
		}
		depsID := prefix + ":dependencies"
		snap.meta[depsID] = mavenNodeMeta{
			kind:       mavenNodeDependencies,
			projectDir: projectDir,
			modulePath: modulePath,
			label:      tr.MavenToolDependencies(),
		}
		depItems := make([]base.TreeItem, 0, len(deps))
		for i, dep := range deps {
			did := depsID + ":" + strconv.Itoa(i) + ":" + dep.Coordinate()
			detail := ""
			if dep.Scope != "" && dep.Scope != "compile" {
				if dep.Optional {
					detail = "(" + dep.Scope + ", optional)"
				} else {
					detail = "(" + dep.Scope + ")"
				}
			} else if dep.Optional {
				detail = "(optional)"
			}
			snap.meta[did] = mavenNodeMeta{
				kind:       mavenNodeDependency,
				projectDir: projectDir,
				modulePath: modulePath,
				label:      dep.Coordinate(),
				detail:     detail,
			}
			depItems = append(depItems, base.TreeItem{
				ID:    did,
				Label: dep.Coordinate(),
			})
		}
		return base.TreeItem{
			ID:       depsID,
			Label:    tr.MavenToolDependencies(),
			Children: depItems,
		}, true
	}

	buildRunConfigsNode := func(prefix, projectDir, modulePath string, modConfigs []goRunConfig) (base.TreeItem, bool) {
		if len(modConfigs) == 0 {
			return base.TreeItem{}, false
		}
		rcID := prefix + ":runconfigs"
		snap.meta[rcID] = mavenNodeMeta{
			kind:       mavenNodeRunConfigs,
			projectDir: projectDir,
			modulePath: modulePath,
			label:      tr.MavenToolRunConfigurations(),
		}
		rcItems := make([]base.TreeItem, 0, len(modConfigs))
		for i := range modConfigs {
			cfg := modConfigs[i]
			cid := rcID + ":" + strconv.Itoa(i) + ":" + cfg.ID
			snap.meta[cid] = mavenNodeMeta{
				kind:       mavenNodeRunConfig,
				projectDir: projectDir,
				modulePath: modulePath,
				label:      cfg.Name,
				runConfig:  &cfg,
			}
			rcItems = append(rcItems, base.TreeItem{
				ID:    cid,
				Label: cfg.Name,
			})
		}
		return base.TreeItem{
			ID:       rcID,
			Label:    tr.MavenToolRunConfigurations(),
			Children: rcItems,
		}, true
	}

	var buildModuleNode func(projPrefix, projectDir string, isPrimary bool, mod workspace.MavenModule) base.TreeItem
	buildModuleNode = func(projPrefix, projectDir string, isPrimary bool, mod workspace.MavenModule) base.TreeItem {
		modID := projPrefix + ":mod:" + mod.Path
		modLabel := mod.Name
		if modLabel == "" {
			modLabel = filepath.Base(mod.Path)
		}
		snap.meta[modID] = mavenNodeMeta{
			kind:       mavenNodeModule,
			projectDir: projectDir,
			modulePath: mod.Path,
			label:      modLabel,
		}
		children := []base.TreeItem{
			buildLifecycleNode(modID, projectDir, mod.Path, mod.Lifecycles),
			buildPluginsNode(modID, projectDir, mod.Path, mod.Plugins),
		}
		if depsNode, ok := buildDependenciesNode(modID, projectDir, mod.Path, mod.Dependencies); ok {
			children = append(children, depsNode)
		}
		if isPrimary {
			if rcNode, ok := buildRunConfigsNode(modID, projectDir, mod.Path, mavenRunConfigsForModule(configs, false, mod.Path)); ok {
				children = append(children, rcNode)
			}
		}
		for _, sub := range mod.Submodules {
			children = append(children, buildModuleNode(projPrefix, projectDir, isPrimary, sub))
		}
		return base.TreeItem{
			ID:       modID,
			Label:    modLabel,
			Children: children,
		}
	}

	for idx, m := range models {
		if m == nil {
			continue
		}
		projID := "mvn:project:" + strconv.Itoa(idx)
		isPrimary := idx == 0
		label := m.RootName
		if label == "" {
			label = m.ArtifactID
		}
		if label == "" {
			label = filepath.Base(m.ProjectDir)
		}
		snap.meta[projID] = mavenNodeMeta{
			kind:       mavenNodeProject,
			projectDir: m.ProjectDir,
			modulePath: "",
			label:      label,
		}
		children := []base.TreeItem{
			buildLifecycleNode(projID, m.ProjectDir, "", m.Lifecycles),
			buildPluginsNode(projID, m.ProjectDir, "", m.Plugins),
		}
		if depsNode, ok := buildDependenciesNode(projID, m.ProjectDir, "", m.Dependencies); ok {
			children = append(children, depsNode)
		}
		if isPrimary {
			if rcNode, ok := buildRunConfigsNode(projID, m.ProjectDir, "", mavenRunConfigsForModule(configs, true, "")); ok {
				children = append(children, rcNode)
			}
		}
		// Direct submodules directly under the parent Maven project (no intermediate wrapper folder).
		for _, mod := range m.Modules {
			children = append(children, buildModuleNode(projID, m.ProjectDir, isPrimary, mod))
		}
		snap.items = append(snap.items, base.TreeItem{
			ID:       projID,
			Label:    label,
			Children: children,
		})
	}
	return snap
}

func mavenExpandableIDs(items []base.TreeItem, meta map[string]mavenNodeMeta) []string {
	var out []string
	var walk func(list []base.TreeItem)
	walk = func(list []base.TreeItem) {
		for _, item := range list {
			if len(item.Children) == 0 {
				continue
			}
			if m, ok := meta[item.ID]; ok && m.kind == mavenNodeDependency {
				continue
			}
			out = append(out, item.ID)
			walk(item.Children)
		}
	}
	walk(items)
	return out
}

func (w *workbench) mavenToolWindowView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	state := tree.maven
	hovered, menuOpen := core.NewSignal(cx, false), core.NewSignal(cx, false)
	rootPath := tree.root.Path

	cx.Effect(func() {
		if mavenProjectPresent(tree) && state.model.GetUntracked() == nil && !state.loading.GetUntracked() {
			w.reloadMavenProject(tree)
		}
	})

	snapshot := core.NewMemoFunc(cx, func() mavenTreeSnapshot {
		var models []*workspace.MavenProjectModel
		if main := state.model.Get(); main != nil {
			models = append(models, main)
		}
		models = append(models, state.linkedModels.Get()...)
		configs := w.runConfigs(tree).Items
		return buildMavenTreeSnapshot(models, configs, tr)
	}, nil)

	currentTarget := func() (projectDir, modulePath string) {
		if meta, ok := snapshot.Get().meta[state.selected.Get()]; ok {
			return meta.projectDir, meta.modulePath
		}
		return "", ""
	}

	activateNode := func(id string) {
		meta, ok := snapshot.Get().meta[id]
		if !ok {
			return
		}
		switch meta.kind {
		case mavenNodeProfile:
			w.toggleMavenProfile(rootPath, meta.profile)
			w.reloadMavenProject(tree)
		case mavenNodePhase:
			w.startMavenGoalForModule(tree, meta.projectDir, meta.modulePath, meta.phase)
		case mavenNodePluginGoal:
			w.startMavenGoalForModule(tree, meta.projectDir, meta.modulePath, meta.goal)
		case mavenNodeRunConfig:
			if meta.runConfig != nil {
				w.startExecution(tree, *meta.runConfig)
			}
		}
	}

	runSelected := func() {
		id := state.selected.Get()
		if meta, ok := snapshot.Get().meta[id]; ok {
			switch meta.kind {
			case mavenNodePhase, mavenNodePluginGoal, mavenNodeRunConfig:
				activateNode(id)
				return
			default:
				w.startMavenGoalForModule(tree, meta.projectDir, meta.modulePath, "compile")
				return
			}
		}
		w.startMavenGoalForModule(tree, "", "", "compile")
	}

	// Header bar: ONLY Title ("Maven") + More (⋮) + Hide (—), matching desktop IDE layout.
	header := w.executionHeader(cx, tree, mavenPaneID, tr.MavenToolWindow, hovered.Get, menuOpen, nil)

	toolbarToggleButton := func(id string, label func() string, icon icons.Name, active func() bool, onPress func()) core.Node {
		return base.Button{
			TestID:    id,
			LabelFunc: label,
			Selected:  active,
			OnPress:   func(core.PressEvent) { onPress() },
			Tooltip:   core.Text{ContentFunc: label},
			Style:     center.Merge(core.Style{Width: core.Pt(20), Height: core.Pt(20), CornerRadius: 4, FlexShrink: core.NoShrink}),
			StyleFunc: func() core.Style {
				if active() {
					return core.Style{
						Background: role(cx, "selection")(),
						Hover:      &core.Style{Background: role(cx, "selection")()},
					}
				}
				return hoverStyle(cx)
			},
			Children: []core.Node{icons.View(icon, 14, func() core.Color {
				if active() {
					return role(cx, "accent")()
				}
				return role(cx, "icon")()
			})},
		}
	}

	toolbarDivider := func() core.Node {
		return core.View{
			Style: core.Style{Width: core.Pt(1), Height: core.Pt(14), Margin: core.Symmetric(0, 2), FlexShrink: core.NoShrink},
			StyleFunc: func() core.Style {
				return core.Style{Background: role(cx, "line")()}
			},
		}
	}

	reloadBtn := iconButton(cx, "maven.reload", tr.MavenToolReload, icons.Refresh, 20, func() {
		w.reloadMavenProject(tree)
	})

	genSourcesBtn := iconButton(cx, "maven.generateSources", tr.MavenToolGenerateSources, icons.GeneratedSourceRoot, 20, func() {
		projDir, modPath := currentTarget()
		w.startMavenGenerateSources(tree, projDir, modPath)
	})
	genSourcesBtn.Disabled = func() bool { return !tree.trusted.Get() }

	addProjectsBtn := iconButton(cx, "maven.addProjects", tr.MavenToolAddProjects, icons.Plus, 20, func() {
		cx.PickFiles(core.PickFilesOptions{
			Multiple:  true,
			Title:     tr.MavenToolAddProjects(),
			Start:     rootPath,
			Types:     []string{".xml"},
			TypesName: "Maven POM (pom.xml)",
		}, func(files []core.File, err error) {
			if err != nil || len(files) == 0 {
				return
			}
			for _, f := range files {
				if f.Path != "" {
					w.addMavenLinkedPOM(rootPath, f.Path)
				}
			}
			w.reloadMavenProject(tree)
		})
	})

	runGoalBtn := iconButton(cx, "maven.runGoal", tr.MavenToolRunBuild, icons.Run, 20, runSelected)
	runGoalBtn.Disabled = func() bool { return !tree.trusted.Get() }

	executeGoalBtn := toolbarToggleButton("maven.executeGoal", tr.MavenToolExecuteGoal, icons.RunAnything,
		state.executeGoalOpen.Get, func() {
			state.executeGoalOpen.Update(func(v bool) bool { return !v })
		})

	downloadSourcesBtn := iconButton(cx, "maven.downloadSources", tr.MavenToolDownloadSources, icons.Download, 20, func() {
		w.startMavenDownloadSources(tree, false)
	})
	downloadSourcesBtn.Disabled = func() bool { return !tree.trusted.Get() }

	offlineToggleBtn := toolbarToggleButton("maven.toggleOffline", tr.MavenToolToggleOffline, icons.BuildOffline,
		func() bool { return w.effectiveMavenPreferences(rootPath).Offline },
		func() { w.toggleMavenOffline(rootPath) })

	skipTestsToggleBtn := toolbarToggleButton("maven.toggleSkipTests", tr.MavenToolToggleSkipTests, icons.SkipTests,
		func() bool { return w.effectiveMavenPreferences(rootPath).SkipTests },
		func() { w.toggleMavenSkipTests(rootPath) })

	expandAllBtn := iconButton(cx, "maven.expandAll", tr.StructureExpandAll, icons.ExpandAll, 20, func() {
		snap := snapshot.Get()
		state.expanded.Set(mavenExpandableIDs(snap.items, snap.meta))
	})

	collapseAllBtn := iconButton(cx, "maven.collapseAll", tr.StructureCollapseAll, icons.CollapseAll, 20, func() {
		state.expanded.Set(nil)
	})

	analyzeDepsBtn := iconButton(cx, "maven.analyzeDependencies", tr.AnalyzeDependencies, icons.BuildDependencies, 20, func() {
		_, modPath := currentTarget()
		w.openDependencyAnalyzer(tree, dependencyAnalyzerTarget{
			buildSystem: workspace.DependencyBuildSystemMaven,
			moduleID:    modPath,
		})
	})

	settingsBtn := iconButton(cx, "maven.settings", tr.MavenToolSettings, icons.Settings, 20, func() {
		w.showSettingsPage(mavenSettingsPage)
	})

	toolbar := core.View{
		TestID: "maven.toolbar",
		Style: row.Merge(core.Style{
			Padding:    core.Symmetric(4, 6),
			Gap:        2,
			Borders:    core.Edges{Bottom: 1},
			FlexShrink: core.NoShrink,
		}),
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			reloadBtn,
			genSourcesBtn,
			addProjectsBtn,
			toolbarDivider(),
			runGoalBtn,
			executeGoalBtn,
			downloadSourcesBtn,
			analyzeDepsBtn,
			offlineToggleBtn,
			skipTestsToggleBtn,
			toolbarDivider(),
			expandAllBtn,
			collapseAllBtn,
			settingsBtn,
		},
	}

	submitGoal := func() {
		goal := strings.TrimSpace(state.executeGoalText.Get())
		if goal == "" {
			return
		}
		projDir, modPath := currentTarget()
		state.executeGoalOpen.Set(false)
		w.startMavenGoalForModule(tree, projDir, modPath, goal)
	}

	executeGoalBar := core.Show{
		When: state.executeGoalOpen.Get,
		Then: func(cx *core.Scope) core.Node {
			runBtn := iconButton(cx, "maven.executeGoal.submit", tr.MavenToolRunGoal, icons.Run, 22, submitGoal)
			runBtn.Disabled = func() bool { return !tree.trusted.Get() || strings.TrimSpace(state.executeGoalText.Get()) == "" }
			closeBtn := iconButton(cx, "maven.executeGoal.close", tr.Close, icons.Close, 20, func() {
				state.executeGoalOpen.Set(false)
			})
			return core.View{
				TestID: "maven.executeGoalBar",
				Style: row.Merge(core.Style{
					Padding:    core.Symmetric(4, 6),
					Gap:        4,
					Borders:    core.Edges{Bottom: 1},
					FlexShrink: core.NoShrink,
				}),
				StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
				Children: []core.Node{
					core.Input{
						TestID:          "maven.executeGoalInput",
						LabelFunc:       tr.MavenToolExecuteGoal,
						PlaceholderFunc: tr.MavenToolExecuteGoalHint,
						Value:           state.executeGoalText.Get,
						NoAutoCorrect:   true,
						OnChange:        state.executeGoalText.Set,
						OnSubmit:        func(string) { submitGoal() },
						Style: core.Style{
							Height: core.Pt(22), Padding: core.Symmetric(0, 6),
							BorderWidth: 1, CornerRadius: 4, FontFamily: codeFont, FontSize: labelSize,
							FlexGrow: 1, FlexBasis: core.Pt(0), MinWidth: core.Pt(0),
						},
						StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
					},
					runBtn,
					closeBtn,
				},
			}
		},
	}

	treeView := base.Tree{
		TestID: "maven.tree", Label: tr.MavenToolWindow(), Style: fill,
		EstimatedSize: w.metrics().row, ListStyle: core.Style{Padding: core.Symmetric(4, 6)},
		Items:    func() []base.TreeItem { return snapshot.Get().items },
		Expanded: state.expanded.Get, OnExpandedChange: state.expanded.Set,
		Selected: func() *string { id := state.selected.Get(); return &id }, OnSelectedChange: state.selected.Set,
		OnAction: activateNode,
		ItemStyleFunc: func() core.Style {
			return core.Style{
				Height: core.Pt(w.metrics().row), CornerRadius: 4,
				Hover:        &core.Style{Background: cx.Palette().SurfaceHover},
				AriaSelected: &core.Style{Background: role(cx, "selection")()},
			}
		},
		Row: func(cx *core.Scope, info base.TreeRow) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				entry := info.Entry()
				if entry.ID == "" {
					return nil
				}
				meta, ok := snapshot.Get().meta[entry.ID]
				if !ok {
					return nil
				}

				// Interactive checkbox row for Maven profiles.
				if meta.kind == mavenNodeProfile {
					prof := meta.profile
					checked := func() bool {
						choices := w.mavenProfileChoices(rootPath)
						if choice, hasChoice := choices[prof.ID]; hasChoice {
							return choice
						}
						return prof.Active
					}
					isDefault := func() bool {
						prefs := w.effectiveMavenPreferences(rootPath)
						choices := parseMavenProfileChoices(prefs.ProfileChoices)
						if _, hasChoice := choices[prof.ID]; hasChoice {
							return false
						}
						if len(choices) == 0 && strings.TrimSpace(prefs.ActiveProfiles) == "" {
							if _, inIdea := parseIdeaProfilesToChoices(w.cachedIdeaMavenActiveProfiles(rootPath))[prof.ID]; inIdea {
								return false
							}
						}
						return prof.Active && prof.ActiveByDefault
					}
					return core.View{
						Style: row.Merge(core.Style{Gap: 5, Padding: core.Edges{Left: core.Points(entry.Depth) * 12, Right: 6}}),
						Children: []core.Node{
							workbenchTreeDisclosure(cx, info, ""),
							base.Checkbox{
								TestID:  "maven.profile." + prof.ID,
								Label:   prof.ID,
								Checked: checked,
								OnChange: func(bool) {
									w.toggleMavenProfile(rootPath, prof)
									w.reloadMavenProject(tree)
								},
								Style: row.Merge(core.Style{Gap: 6, CornerRadius: 3, FlexGrow: 1, MinWidth: core.Pt(0)}),
								IndicatorStyle: center.Merge(core.Style{
									Width: core.Pt(14), Height: core.Pt(14), CornerRadius: 3, BorderWidth: 1, FlexShrink: core.NoShrink,
								}),
								IndicatorStyleFunc: func() core.Style {
									p := cx.Palette()
									checkedBg := p.Accent
									if isDefault() {
										checkedBg = role(cx, "textMuted")()
									}
									return core.Style{
										Background:  p.Surface,
										BorderColor: p.Colors["checkboxBorder"],
										AriaChecked: &core.Style{Background: checkedBg, BorderColor: checkedBg},
									}
								},
								Indicator: core.Show{When: checked, Then: func(cx *core.Scope) core.Node {
									return icons.View(icons.Check, 10, role(cx, "accentText"))
								}},
								Children: []core.Node{
									core.Text{
										Content:  prof.ID,
										MaxLines: 1,
										Style:    core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
										StyleFunc: func() core.Style {
											s := w.textStyle(bodySize)
											if isDefault() {
												s.Color = role(cx, "textMuted")()
											}
											return s
										},
									},
								},
							},
						},
					}
				}

				icon := mavenNodeIcon(meta)
				skipped := meta.kind == mavenNodePhase && meta.phase == "test" && w.effectiveMavenPreferences(rootPath).SkipTests

				labelNode := core.Text{
					Content:  meta.label,
					MaxLines: 1,
					Style:    core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
					StyleFunc: func() core.Style {
						s := w.textStyle(bodySize)
						if skipped {
							s.TextDecoration = core.TextDecorationLineThrough
							s.Color = role(cx, "textMuted")()
						}
						return s
					},
				}

				children := []core.Node{
					workbenchTreeDisclosure(cx, info, ""),
					icons.View(icon, 15, role(cx, "icon")),
					labelNode,
				}
				if meta.detail != "" {
					children = append(children, core.Text{
						Content:  meta.detail,
						MaxLines: 1,
						Style:    core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
						StyleFunc: func() core.Style {
							s := w.textStyle(labelSize)
							s.Color = role(cx, "textMuted")()
							return s
						},
					})
				}

				return core.View{
					Style: row.Merge(core.Style{Gap: 5, Padding: core.Edges{Left: core.Points(entry.Depth) * 12, Right: 6}}),
					OnContextMenu: func(event core.ContextMenuEvent) {
						state.selected.Set(entry.ID)
						var menuItems []desktop.MenuItem
						pomRel := resolveMavenNodePOMPath(rootPath, meta.projectDir, meta.modulePath)
						switch meta.kind {
						case mavenNodeProject:
							menuItems = []desktop.MenuItem{
								{
									Label: tr.AnalyzeDependencies(),
									Icon:  desktop.MenuIcon{SVG: icons.BuildDependencies.SVG(cx.Dark(), 14)},
									OnSelect: func() {
										w.openDependencyAnalyzer(tree, dependencyAnalyzerTarget{
											buildSystem: workspace.DependencyBuildSystemMaven,
										})
									},
								},
								{
									Label:    tr.MavenToolReload(),
									Icon:     desktop.MenuIcon{SVG: icons.Refresh.SVG(cx.Dark(), 14)},
									OnSelect: func() { w.reloadMavenProject(tree) },
								},
								{
									Label:    tr.DependencyAnalyzerGoToPOM(),
									Icon:     desktop.MenuIcon{SVG: icons.ExternalLink.SVG(cx.Dark(), 14)},
									OnSelect: func() { w.jumpToDependencyBuildFile(tree, pomRel, 0) },
								},
							}
						case mavenNodeModule, mavenNodeDependencies:
							modID := meta.modulePath
							menuItems = []desktop.MenuItem{
								{
									Label: tr.AnalyzeDependencies(),
									Icon:  desktop.MenuIcon{SVG: icons.BuildDependencies.SVG(cx.Dark(), 14)},
									OnSelect: func() {
										w.openDependencyAnalyzer(tree, dependencyAnalyzerTarget{
											buildSystem: workspace.DependencyBuildSystemMaven,
											moduleID:    modID,
										})
									},
								},
								{
									Label:    tr.DependencyAnalyzerGoToPOM(),
									Icon:     desktop.MenuIcon{SVG: icons.ExternalLink.SVG(cx.Dark(), 14)},
									OnSelect: func() { w.jumpToDependencyBuildFile(tree, pomRel, 0) },
								},
							}
						case mavenNodeDependency:
							coord := meta.label
							modID := meta.modulePath
							menuItems = []desktop.MenuItem{
								{
									Label: tr.AnalyzeDependencies(),
									Icon:  desktop.MenuIcon{SVG: icons.BuildDependencies.SVG(cx.Dark(), 14)},
									OnSelect: func() {
										w.openDependencyAnalyzer(tree, dependencyAnalyzerTarget{
											buildSystem: workspace.DependencyBuildSystemMaven,
											moduleID:    modID,
											coordinate:  coord,
										})
									},
								},
								{
									Label:    tr.DependencyAnalyzerCopyCoordinates(),
									Icon:     desktop.MenuIcon{SVG: icons.Copy.SVG(cx.Dark(), 14)},
									OnSelect: func() { w.copyDependencyCoordinate(tree, coord) },
								},
								{
									Label:    tr.DependencyAnalyzerGoToPOM(),
									Icon:     desktop.MenuIcon{SVG: icons.ExternalLink.SVG(cx.Dark(), 14)},
									OnSelect: func() { w.jumpToDependencyBuildFile(tree, pomRel, 0) },
								},
							}
						}
						if len(menuItems) > 0 {
							showPopupMenu(cx, menuItems, event.PagePosition, nil)
						}
					},
					Children: children,
				}
			})
		},
	}

	staleBanner := core.Show{
		When: state.reloadPending.Get,
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				TestID: "maven.staleBanner",
				Style: row.Merge(core.Style{
					Padding:    core.Symmetric(3, 10),
					Gap:        6,
					MinHeight:  core.Pt(28),
					Borders:    core.Edges{Bottom: 1},
					FlexShrink: core.NoShrink,
				}),
				StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
				Children: []core.Node{
					icons.View(icons.MavenLoadChanges, 16, nil),
					core.Text{
						ContentFunc: tr.BuildFilesChangedSinceReload,
						MaxLines:    1,
						Style:       core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), MinWidth: core.Pt(0), FontSize: labelSize, TextOverflow: core.EllipsizeTail},
						StyleFunc:   ui.Colored(role(cx, "textMuted")),
					},
					ui.Button{
						TestID:   "maven.staleBanner.reload",
						TextFunc: tr.LoadMavenChanges,
						Variant:  ui.ButtonGhost,
						Size:     ui.SizeSmall,
						Disabled: state.loading.Get,
						OnPress: func() {
							w.triggerFloatingBuildReload(tree, "maven")
						},
					},
				},
			}
		},
	}

	body := core.Dynamic(func(cx *core.Scope) core.Node {
		if errText := state.errorText.Get(); errText != "" {
			return core.Text{TestID: "maven.error", Content: errText, Style: core.Style{Padding: core.All(12)}, StyleFunc: ui.Colored(role(cx, "danger"))}
		}
		if state.model.Get() == nil && len(state.linkedModels.Get()) == 0 {
			return executionEmpty(cx, "maven.empty", tr.MavenToolWindow, core.Text{ContentFunc: tr.MavenToolWindowNeedsProject})
		}
		return core.View{Style: fill, Children: []core.Node{toolbar, staleBanner, executeGoalBar, treeView}}
	})

	return core.View{
		TestID: "maven-tool-window", Role: core.RoleRegion, LabelFunc: tr.MavenToolWindow,
		OnMouseEnter: func(core.MouseEvent) { hovered.Set(true) },
		OnMouseLeave: func(core.MouseEvent) { hovered.Set(false) },
		Style:        fill.Merge(core.Style{Overflow: core.Hidden}),
		StyleFunc: func() core.Style {
			return core.Style{Background: w.toolWindowSurface(cx), CornerRadius: w.metrics().radius}
		},
		Children: []core.Node{header, body},
	}
}

func mavenNodeIcon(meta mavenNodeMeta) icons.Name {
	switch meta.kind {
	case mavenNodeProfiles, mavenNodeProfile:
		return icons.MavenProfiles
	case mavenNodeProject:
		return icons.MavenProject
	case mavenNodeModule:
		return icons.MavenModule
	case mavenNodeLifecycle, mavenNodePlugins, mavenNodeRunConfigs:
		return icons.Folder
	case mavenNodePhase:
		return icons.MavenGoal
	case mavenNodePlugin:
		return icons.MavenPlugin
	case mavenNodePluginGoal:
		return icons.MavenPluginGoal
	case mavenNodeDependencies:
		return icons.LibraryFolder
	case mavenNodeDependency:
		return icons.Library
	case mavenNodeRunConfig:
		if meta.runConfig != nil {
			switch meta.runConfig.TypeID {
			case "spring-boot":
				return icons.SpringBoot
			case "application":
				return icons.Class
			}
		}
		return icons.MavenGoal
	default:
		return icons.Folder
	}
}
