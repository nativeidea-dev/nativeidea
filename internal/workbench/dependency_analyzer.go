package workbench

import (
	"context"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const analyzeDependenciesID = "build.analyzeDependencies"

type dependencyAnalyzerViewMode string

const (
	depAnalyzerViewList dependencyAnalyzerViewMode = "list"
	depAnalyzerViewTree dependencyAnalyzerViewMode = "tree"
)

type dependencyAnalyzerTarget struct {
	buildSystem workspace.DependencyBuildSystem
	moduleID    string
	keepModule  bool
	coordinate  string
}

type dependencyAnalyzerState struct {
	buildSystem     workspace.DependencyBuildSystem
	result          *core.Signal[*workspace.DependencyAnalysisResult]
	loading         *core.Signal[bool]
	stale           *core.Signal[bool]
	errorText       *core.Signal[string]
	selectedModule  *core.Signal[string]
	selectedScope   *core.Signal[string]
	conflictsOnly   *core.Signal[bool]
	viewMode        *core.Signal[dependencyAnalyzerViewMode]
	query           *core.Signal[string]
	composing       *core.Signal[bool]
	selectedDepID   *core.Signal[string]
	depExpanded     *core.Signal[[]string]
	selectedUsageID *core.Signal[string]
	usageExpanded   *core.Signal[[]string]
	pendingSelect   string
	cancel          context.CancelFunc
	request         uint64
	buildFileRev    uint64
	activeViews     int
}

type projectDependencyAnalyzers struct {
	maven  *dependencyAnalyzerState
	gradle *dependencyAnalyzerState
}

func newProjectDependencyAnalyzers(cx *core.Scope) *projectDependencyAnalyzers {
	return &projectDependencyAnalyzers{
		maven:  newDependencyAnalyzerState(cx, workspace.DependencyBuildSystemMaven),
		gradle: newDependencyAnalyzerState(cx, workspace.DependencyBuildSystemGradle),
	}
}

func newDependencyAnalyzerState(cx *core.Scope, bs workspace.DependencyBuildSystem) *dependencyAnalyzerState {
	return &dependencyAnalyzerState{
		buildSystem:     bs,
		result:          core.NewSignal(cx, (*workspace.DependencyAnalysisResult)(nil)),
		loading:         core.NewSignal(cx, false),
		stale:           core.NewSignal(cx, false),
		errorText:       core.NewSignal(cx, ""),
		selectedModule:  core.NewSignal(cx, ""),
		selectedScope:   core.NewSignal(cx, ""),
		conflictsOnly:   core.NewSignal(cx, false),
		viewMode:        core.NewSignal(cx, depAnalyzerViewList),
		query:           core.NewSignal(cx, ""),
		composing:       core.NewSignal(cx, false),
		selectedDepID:   core.NewSignal(cx, ""),
		depExpanded:     core.NewSignalFunc(cx, []string(nil), slices.Equal[[]string]),
		selectedUsageID: core.NewSignal(cx, ""),
		usageExpanded:   core.NewSignalFunc(cx, []string(nil), slices.Equal[[]string]),
	}
}

func (a *projectDependencyAnalyzers) forSystem(bs workspace.DependencyBuildSystem) *dependencyAnalyzerState {
	if a == nil {
		return nil
	}
	if bs == workspace.DependencyBuildSystemGradle {
		return a.gradle
	}
	return a.maven
}

func (a *projectDependencyAnalyzers) cancelAll() {
	if a == nil {
		return
	}
	for _, s := range []*dependencyAnalyzerState{a.maven, a.gradle} {
		if s != nil && s.cancel != nil {
			s.cancel()
			s.cancel = nil
		}
	}
}

func resolveMavenNodePOMPath(rootPath, projectDir, modulePath string) string {
	if projectDir != "" && filepath.Clean(projectDir) != filepath.Clean(rootPath) {
		full := filepath.Join(projectDir, filepath.FromSlash(modulePath), "pom.xml")
		if rel, err := filepath.Rel(rootPath, full); err == nil {
			cleanRel := filepath.Clean(rel)
			if filepath.IsLocal(cleanRel) {
				return filepath.ToSlash(cleanRel)
			}
		}
		return filepath.Clean(full)
	}
	if modulePath != "" {
		return filepath.ToSlash(filepath.Join(modulePath, "pom.xml"))
	}
	return "pom.xml"
}

func (w *workbench) dependencyAnalyzerAction(projectRequired func(locales.Messages) string) workbenchAction {
	return workbenchAction{
		id:       analyzeDependenciesID,
		label:    locales.Messages.AnalyzeDependencies,
		menu:     locales.Messages.BuildMenu,
		keywords: []string{"maven", "gradle", "dependencies", "conflicts", "usages", "tree", "analyzer"},
		reason: func(tr locales.Messages) string {
			if why := projectRequired(tr); why != "" {
				return why
			}
			tree := w.project.Get()
			if !mavenProjectPresent(tree) && !gradleProjectPresent(tree) {
				return tr.DependencyAnalyzerNeedsBuildProject()
			}
			return ""
		},
		run: func() {
			w.openDependencyAnalyzer(w.project.Get(), dependencyAnalyzerTarget{})
		},
	}
}

func (w *workbench) openDependencyAnalyzer(tree *projectTree, target dependencyAnalyzerTarget) {
	if tree == nil || w.project.Get() != tree || tree.depAnalyzer == nil {
		return
	}
	bs := target.buildSystem
	if bs == "" {
		switch {
		case mavenProjectPresent(tree):
			bs = workspace.DependencyBuildSystemMaven
		case gradleProjectPresent(tree):
			bs = workspace.DependencyBuildSystemGradle
		default:
			w.notify(tree, icons.Warning, locales.For(w.cx).AnalyzeDependencies(), locales.For(w.cx).DependencyAnalyzerNeedsBuildProject())
			return
		}
	}

	state := tree.depAnalyzer.forSystem(bs)
	if state == nil {
		return
	}

	if !target.keepModule {
		state.selectedModule.Set(target.moduleID)
	}
	if target.coordinate != "" {
		artifactKey := depArtifactKeyFromCoordinate(target.coordinate)
		if res := state.result.GetUntracked(); res != nil {
			state.pendingSelect = ""
			w.selectDependencyArtifact(state, res, artifactKey)
		} else {
			state.pendingSelect = artifactKey
		}
	}

	titleLabel := "Maven"
	if bs == workspace.DependencyBuildSystemGradle {
		titleLabel = "Gradle"
	}
	key := "dependency-analyzer:" + string(bs)
	w.openInput(&editorInput{
		key:  key,
		icon: icons.BuildDependencies,
		title: func(tr locales.Messages) string {
			return tr.DependencyAnalyzerTabTitle(titleLabel)
		},
		view: func(cx *core.Scope, _ *buffer) core.Node {
			return w.dependencyAnalyzerView(cx, tree, state)
		},
	})

	if state.result.GetUntracked() == nil && !state.loading.GetUntracked() {
		w.runDependencyAnalysis(tree, state)
	}
}

func (w *workbench) runDependencyAnalysis(tree *projectTree, state *dependencyAnalyzerState) {
	if tree == nil || state == nil || w.project.Get() != tree {
		return
	}
	if state.cancel != nil {
		state.cancel()
		state.cancel = nil
	}
	parentCtx := tree.ctx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(parentCtx)
	state.cancel = cancel
	state.request++
	req := state.request
	startRev := state.buildFileRev
	state.loading.Set(true)
	state.errorText.Set("")

	rootPath := tree.root.Path
	mavenSettings := w.effectiveMavenExecutionSettings(rootPath)
	gradleSettings := w.effectiveGradleExecutionSettings(rootPath)
	jdkHome := w.effectiveJavaJDKForRoot(rootPath, mavenSettings.RunnerJRE)
	if state.buildSystem == workspace.DependencyBuildSystemGradle {
		jdkHome = w.effectiveJavaJDKForRoot(rootPath, gradleSettings.JVM)
	}
	encoding := w.effectiveConsolePreferences(rootPath).Encoding
	linkedPOMs := w.mavenLinkedPOMs(rootPath)
	opts := workspace.AnalyzeDependenciesOptions{
		BuildSystem:     state.buildSystem,
		MavenSettings:   mavenSettings,
		GradleSettings:  gradleSettings,
		JDKHome:         jdkHome,
		OutputEncoding:  encoding,
		LinkedMavenPOMs: linkedPOMs,
	}

	go func() {
		defer cancel()
		res, err := tree.root.AnalyzeDependencies(ctx, opts)
		canceled := ctx.Err() != nil
		w.cx.Post(func() {
			if w.cx.Disposed() || w.disposed || w.project.Get() != tree || state.request != req || canceled {
				return
			}
			state.cancel = nil
			state.loading.Set(false)
			if err != nil {
				state.errorText.Set(w.reason(err))
				return
			}
			state.stale.Set(state.buildFileRev != startRev)
			state.result.Set(res)
			w.applyInitialDependencyAnalyzerSelection(state, res)
		})
	}()
}

func (w *workbench) selectDependencyArtifact(state *dependencyAnalyzerState, res *workspace.DependencyAnalysisResult, artifactKey string) {
	if state == nil || res == nil || artifactKey == "" {
		return
	}
	if state.viewMode.GetUntracked() == depAnalyzerViewTree {
		modFilter := state.selectedModule.GetUntracked()
		var matchedNode *workspace.DependencyNode
		for i := range res.Nodes {
			n := &res.Nodes[i]
			if n.Key() != artifactKey {
				continue
			}
			if modFilter != "" && n.ModuleID != modFilter {
				continue
			}
			matchedNode = n
			if n.Conflict || n.Direct {
				break
			}
		}
		if matchedNode != nil {
			expanded := slices.Clone(state.depExpanded.GetUntracked())
			addExp := func(id string) {
				if !slices.Contains(expanded, id) {
					expanded = append(expanded, id)
				}
			}
			addExp(depTreeModuleRowID(matchedNode.ModuleID))
			cur := *matchedNode
			for cur.ParentID != "" {
				parent, ok := res.Node(cur.ParentID)
				if !ok {
					break
				}
				addExp(depTreeNodeRowID(parent.ID))
				cur = parent
			}
			state.depExpanded.Set(expanded)
			state.selectedDepID.Set(depTreeNodeRowID(matchedNode.ID))
			return
		}
	}
	for _, a := range res.Artifacts {
		if a.Key == artifactKey {
			state.selectedDepID.Set(depListRowID(a.Key))
			return
		}
	}
	state.query.Set(artifactKey)
}

func (w *workbench) applyInitialDependencyAnalyzerSelection(state *dependencyAnalyzerState, res *workspace.DependencyAnalysisResult) {
	if state == nil || res == nil {
		return
	}
	if modID := state.selectedModule.GetUntracked(); modID != "" {
		if _, ok := res.Module(modID); !ok {
			state.selectedModule.Set("")
		}
	}
	var expanded []string
	for _, m := range res.Modules {
		expanded = append(expanded, depTreeModuleRowID(m.ID))
	}
	state.depExpanded.Set(expanded)

	if state.pendingSelect != "" {
		key := state.pendingSelect
		state.pendingSelect = ""
		w.selectDependencyArtifact(state, res, key)
		return
	}
	if cur := state.selectedDepID.GetUntracked(); cur == "" && len(res.Artifacts) > 0 {
		if state.viewMode.GetUntracked() == depAnalyzerViewTree {
			for _, m := range res.Modules {
				if len(m.RootNodeIDs) > 0 {
					state.selectedDepID.Set(depTreeNodeRowID(m.RootNodeIDs[0]))
					return
				}
			}
		}
		state.selectedDepID.Set(depListRowID(res.Artifacts[0].Key))
	}
}

func depArtifactKeyFromCoordinate(coord string) string {
	coord = strings.TrimSpace(coord)
	parts := strings.Split(coord, ":")
	if len(parts) >= 2 {
		return parts[0] + ":" + parts[1]
	}
	return coord
}

func depListRowID(artifactKey string) string {
	return "dep-art:" + artifactKey
}

func depTreeModuleRowID(moduleID string) string {
	return "dep-mod:" + moduleID
}

func depTreeNodeRowID(nodeID string) string {
	return "dep-node:" + nodeID
}

type depRowKind uint8

const (
	depRowArtifact depRowKind = iota + 1
	depRowModule
	depRowNode
)

type depRowMeta struct {
	kind          depRowKind
	artifactKey   string
	moduleID      string
	nodeID        string
	label         string
	versionText   string
	conflictBadge string
	scopeBadge    string
	coordinate    string
	buildFile     string
	buildFileLine int
	conflict      bool
	omitted       bool
	omittedReason string
}

type depTreeSnapshot struct {
	items         []base.TreeItem
	meta          map[string]depRowMeta
	visibleCount  int
	conflictCount int
}

type usageRowKind uint8

const (
	usageRowDependency usageRowKind = iota + 1
	usageRowModule
)

type usageRowMeta struct {
	kind          usageRowKind
	chainID       string
	nodeID        string
	moduleID      string
	label         string
	detail        string
	conflictBadge string
	scopeBadge    string
	coordinate    string
	buildFile     string
	buildFileLine int
	conflict      bool
	omitted       bool
}

type usageTreeSnapshot struct {
	items      []base.TreeItem
	meta       map[string]usageRowMeta
	chains     map[string]workspace.DependencyUsageChain
	expandIDs  []string
	chainOrder []string
}

func buildDependenciesSnapshot(
	res *workspace.DependencyAnalysisResult,
	mode dependencyAnalyzerViewMode,
	moduleFilter string,
	scopeFilter string,
	conflictsOnly bool,
	query string,
	tr locales.Messages,
) depTreeSnapshot {
	snap := depTreeSnapshot{
		meta: make(map[string]depRowMeta),
	}
	if res == nil {
		return snap
	}
	q := strings.ToLower(strings.TrimSpace(query))

	// Compute conflict count scoped to the active module/scope/query filters (independent of conflictsOnly toggle).
	for _, art := range res.Artifacts {
		if !art.HasConflict {
			continue
		}
		if moduleFilter != "" && !slices.Contains(art.ModuleIDs, moduleFilter) {
			continue
		}
		if scopeFilter != "" && !slices.Contains(art.Scopes, scopeFilter) {
			continue
		}
		if q != "" {
			hay := strings.ToLower(art.Key + ":" + art.ResolvedVersion + " " + strings.Join(art.RequestedVersions, " ") + " " + strings.Join(art.Scopes, " "))
			if !strings.Contains(hay, q) {
				continue
			}
		}
		snap.conflictCount++
	}

	nodeMatches := func(n workspace.DependencyNode) bool {
		if moduleFilter != "" && n.ModuleID != moduleFilter {
			return false
		}
		if scopeFilter != "" && n.NormalizedScope != scopeFilter {
			return false
		}
		if conflictsOnly && !n.Conflict {
			return false
		}
		if q != "" {
			hay := strings.ToLower(n.Coordinate() + " " + n.RequestedCoordinate() + " " + n.Scope + " " + n.ModuleName)
			if !strings.Contains(hay, q) {
				return false
			}
		}
		return true
	}

	if mode == depAnalyzerViewList {
		for _, art := range res.Artifacts {
			if moduleFilter != "" && !slices.Contains(art.ModuleIDs, moduleFilter) {
				continue
			}
			if scopeFilter != "" && !slices.Contains(art.Scopes, scopeFilter) {
				continue
			}
			if conflictsOnly && !art.HasConflict {
				continue
			}
			if q != "" {
				hay := strings.ToLower(art.Key + ":" + art.ResolvedVersion + " " + strings.Join(art.RequestedVersions, " ") + " " + strings.Join(art.Scopes, " "))
				if !strings.Contains(hay, q) {
					continue
				}
			}
			id := depListRowID(art.Key)
			conflictBadge := ""
			if art.HasConflict {
				conflictBadge = formatArtifactConflictBadge(art, tr)
			}
			scopeBadge := strings.Join(art.Scopes, ", ")
			var buildFile string
			var buildLine int
			for _, occID := range art.OccurrenceIDs {
				if n, ok := res.Node(occID); ok {
					if moduleFilter != "" && n.ModuleID != moduleFilter {
						continue
					}
					if buildFile == "" && n.BuildFile != "" {
						buildFile = n.BuildFile
						buildLine = n.BuildFileLine
					}
					if n.Direct && n.BuildFileLine > 0 {
						buildFile = n.BuildFile
						buildLine = n.BuildFileLine
						break
					}
				}
			}
			label := art.Key
			if art.ResolvedVersion != "" {
				label = art.Key + ":" + art.ResolvedVersion
			}
			snap.meta[id] = depRowMeta{
				kind:          depRowArtifact,
				artifactKey:   art.Key,
				label:         label,
				versionText:   art.ResolvedVersion,
				conflictBadge: conflictBadge,
				scopeBadge:    scopeBadge,
				coordinate:    art.Coordinate(),
				buildFile:     buildFile,
				buildFileLine: buildLine,
				conflict:      art.HasConflict,
			}
			snap.items = append(snap.items, base.TreeItem{
				ID:    id,
				Label: label,
			})
		}
		snap.visibleCount = len(snap.items)
		return snap
	}

	var buildNodeItem func(nodeID string, visited map[string]bool) (base.TreeItem, bool)
	buildNodeItem = func(nodeID string, visited map[string]bool) (base.TreeItem, bool) {
		if visited[nodeID] {
			return base.TreeItem{}, false
		}
		node, ok := res.Node(nodeID)
		if !ok {
			return base.TreeItem{}, false
		}
		visited[nodeID] = true
		defer delete(visited, nodeID)

		var childItems []base.TreeItem
		for _, cid := range node.Children {
			if childItem, keep := buildNodeItem(cid, visited); keep {
				childItems = append(childItems, childItem)
			}
		}

		selfMatch := nodeMatches(node)
		if !selfMatch && len(childItems) == 0 {
			return base.TreeItem{}, false
		}
		if selfMatch {
			snap.visibleCount++
		}

		rowID := depTreeNodeRowID(node.ID)
		label := node.RequestedCoordinate()
		if label == "" {
			label = node.Coordinate()
		}
		conflictBadge := formatNodeConflictBadge(node, tr)
		snap.meta[rowID] = depRowMeta{
			kind:          depRowNode,
			artifactKey:   node.Key(),
			moduleID:      node.ModuleID,
			nodeID:        node.ID,
			label:         label,
			versionText:   node.EffectiveVersion(),
			conflictBadge: conflictBadge,
			scopeBadge:    node.Scope,
			coordinate:    node.Coordinate(),
			buildFile:     node.BuildFile,
			buildFileLine: node.BuildFileLine,
			conflict:      node.Conflict,
			omitted:       node.Omitted,
			omittedReason: node.OmittedReason,
		}
		return base.TreeItem{
			ID:       rowID,
			Label:    label,
			Children: childItems,
		}, true
	}

	for _, mod := range res.Modules {
		if moduleFilter != "" && mod.ID != moduleFilter {
			continue
		}
		var modChildren []base.TreeItem
		visited := make(map[string]bool)
		for _, rootID := range mod.RootNodeIDs {
			if item, keep := buildNodeItem(rootID, visited); keep {
				modChildren = append(modChildren, item)
			}
		}
		if len(modChildren) == 0 {
			continue
		}
		modRowID := depTreeModuleRowID(mod.ID)
		snap.meta[modRowID] = depRowMeta{
			kind:      depRowModule,
			moduleID:  mod.ID,
			label:     mod.Name,
			buildFile: mod.BuildFile,
		}
		snap.items = append(snap.items, base.TreeItem{
			ID:       modRowID,
			Label:    mod.Name,
			Children: modChildren,
		})
	}
	return snap
}

func formatArtifactConflictBadge(art workspace.DependencyArtifactSummary, tr locales.Messages) string {
	var differing []string
	for _, v := range art.RequestedVersions {
		if v != "" && v != art.ResolvedVersion {
			differing = append(differing, v)
		}
	}
	if len(differing) > 0 && art.ResolvedVersion != "" {
		return differing[0] + " → " + art.ResolvedVersion
	}
	return tr.DependencyAnalyzerConflictBadge()
}

func formatNodeConflictBadge(node workspace.DependencyNode, tr locales.Messages) string {
	switch {
	case node.OmittedReason == "conflict" && node.ConflictWinner != "":
		return tr.DependencyAnalyzerOmittedConflict(node.ConflictWinner)
	case node.Conflict && node.Version != "" && node.EffectiveVersion() != "" && node.Version != node.EffectiveVersion():
		return node.Version + " → " + node.EffectiveVersion()
	case node.ManagedFrom != "" && node.ManagedFrom != node.Version:
		return tr.DependencyAnalyzerManagedFrom(node.ManagedFrom)
	case node.OmittedReason == "duplicate":
		return tr.DependencyAnalyzerOmittedDuplicate()
	case node.OmittedReason == "cycle":
		return tr.DependencyAnalyzerOmittedCycle()
	case node.Conflict:
		return tr.DependencyAnalyzerConflictBadge()
	default:
		return ""
	}
}

func buildUsagesSnapshot(
	res *workspace.DependencyAnalysisResult,
	selectedDepID string,
	depSnap depTreeSnapshot,
	moduleFilter string,
	scopeFilter string,
	tr locales.Messages,
) usageTreeSnapshot {
	snap := usageTreeSnapshot{
		meta:   make(map[string]usageRowMeta),
		chains: make(map[string]workspace.DependencyUsageChain),
	}
	if res == nil || selectedDepID == "" {
		return snap
	}
	rowMeta, ok := depSnap.meta[selectedDepID]
	if !ok || rowMeta.kind == depRowModule {
		return snap
	}

	var chains []workspace.DependencyUsageChain
	if rowMeta.kind == depRowNode && rowMeta.nodeID != "" {
		if chain, found := res.UsageForNode(rowMeta.nodeID); found {
			chains = []workspace.DependencyUsageChain{chain}
		}
	} else if rowMeta.artifactKey != "" {
		chains = res.UsagesForArtifact(rowMeta.artifactKey, moduleFilter, scopeFilter)
	}

	for _, chain := range chains {
		if len(chain.Path) == 0 {
			continue
		}
		snap.chains[chain.ID] = chain
		snap.chainOrder = append(snap.chainOrder, chain.ID)

		modRowID := chain.ID + ":module"
		detail := chain.BuildFile
		if detail != "" && chain.BuildFileLine > 0 {
			detail += ":" + strconv.Itoa(chain.BuildFileLine)
		}
		snap.meta[modRowID] = usageRowMeta{
			kind:          usageRowModule,
			chainID:       chain.ID,
			moduleID:      chain.ModuleID,
			label:         chain.ModuleName,
			detail:        detail,
			buildFile:     chain.BuildFile,
			buildFileLine: chain.BuildFileLine,
		}
		leaf := base.TreeItem{
			ID:    modRowID,
			Label: chain.ModuleName,
		}

		curChild := leaf
		for i := len(chain.Path) - 1; i >= 0; i-- {
			node := chain.Path[i]
			rowID := chain.ID + ":step:" + strconv.Itoa(i)
			label := node.RequestedCoordinate()
			if label == "" {
				label = node.Coordinate()
			}
			conflictBadge := formatNodeConflictBadge(node, tr)
			bf := node.BuildFile
			line := node.BuildFileLine
			if bf == "" {
				bf = chain.BuildFile
			}
			if line == 0 {
				line = chain.BuildFileLine
			}
			snap.meta[rowID] = usageRowMeta{
				kind:          usageRowDependency,
				chainID:       chain.ID,
				nodeID:        node.ID,
				moduleID:      node.ModuleID,
				label:         label,
				conflictBadge: conflictBadge,
				scopeBadge:    node.Scope,
				coordinate:    node.Coordinate(),
				buildFile:     bf,
				buildFileLine: line,
				conflict:      node.Conflict,
				omitted:       node.Omitted,
			}
			snap.expandIDs = append(snap.expandIDs, rowID)
			curChild = base.TreeItem{
				ID:       rowID,
				Label:    label,
				Children: []base.TreeItem{curChild},
			}
		}
		snap.items = append(snap.items, curChild)
	}
	return snap
}

func depAnalyzerModuleIcon(bs workspace.DependencyBuildSystem) icons.Name {
	if bs == workspace.DependencyBuildSystemGradle {
		return icons.GradleModule
	}
	return icons.MavenModule
}

func depAnalyzerProjectIcon(bs workspace.DependencyBuildSystem) icons.Name {
	if bs == workspace.DependencyBuildSystemGradle {
		return icons.GradleProject
	}
	return icons.MavenProject
}

// depAnalyzerDisclosure renders a tree disclosure button without core.Dynamic inside Row.
func depAnalyzerDisclosure(cx *core.Scope, cell base.TreeRow) core.Node {
	boxStyle := center.Merge(core.Style{Width: core.Pt(16), Height: core.Pt(20), FlexShrink: core.NoShrink})
	return core.View{
		Style: boxStyle,
		Children: []core.Node{
			core.Show{
				When: func() bool { return cell.Entry().Folder },
				Then: func(cx *core.Scope) core.Node {
					return base.Button{
						NoFocus:   true,
						LabelFunc: locales.For(cx).ToggleFolder,
						Expanded:  cell.Expanded,
						Style:     boxStyle,
						OnPress: func(core.PressEvent) {
							cell.TakeKeys()
							cell.Toggle()
						},
						Children: []core.Node{
							icons.ViewOf(func() icons.Name {
								if cell.Expanded() {
									return icons.ChevronDown
								}
								return icons.ChevronRight
							}, 12, role(cx, "secondary")),
						},
					}
				},
			},
		},
	}
}

func (w *workbench) jumpToDependencyBuildFile(tree *projectTree, buildFile string, line int) {
	if tree == nil || buildFile == "" {
		return
	}
	target := buildFile
	open := editorOpening{}
	if !filepath.IsAbs(target) {
		target = filepath.ToSlash(filepath.Clean(target))
	} else {
		target = filepath.Clean(target)
		open.externalReadOnly = true
	}
	if line > 0 {
		pos := editor.Position{Line: line - 1, Column: 0}
		open.position = &pos
	}
	w.openEditor(tree.root, target, open)
}

func (w *workbench) copyDependencyCoordinate(tree *projectTree, coord string) {
	coord = strings.TrimSpace(coord)
	if coord == "" {
		return
	}
	w.cx.SetClipboard(coord)
	tr := locales.For(w.cx)
	w.notify(tree, icons.Info, tr.DependencyAnalyzerCopyCoordinates(), tr.DependencyAnalyzerCoordinatesCopied(coord))
}

func (w *workbench) excludeDependencyFromChain(tree *projectTree, state *dependencyAnalyzerState, chain workspace.DependencyUsageChain) {
	if tree == nil || state == nil || len(chain.Path) == 0 {
		return
	}
	tr := locales.For(w.cx)
	target := chain.Path[0]
	buildFile := chain.BuildFile
	if buildFile == "" {
		return
	}

	if len(chain.Path) == 1 {
		w.notify(tree, icons.Info, tr.DependencyAnalyzerExcludeDependency(), tr.DependencyAnalyzerExcludeDirectHint(buildFile))
		w.jumpToDependencyBuildFile(tree, buildFile, chain.BuildFileLine)
		return
	}

	direct := chain.Path[len(chain.Path)-1]
	excludedKey := target.Key()
	directKey := direct.Key()
	w.openConfirmDialog(
		tr.DependencyAnalyzerExcludeConfirmTitle(),
		tr.DependencyAnalyzerExcludeConfirmMessage(excludedKey, directKey, buildFile),
		tr.DependencyAnalyzerExcludeDependency(),
		false,
		func() {
			w.applyDependencyExclusion(tree, state, buildFile, direct.GroupID, direct.ArtifactID, target.GroupID, target.ArtifactID, chain.BuildFileLine)
		},
	)
}

func (w *workbench) applyBufferReplacement(tab *buffer, updated string) {
	if tab == nil {
		return
	}
	owner := tab.undoOwner
	if owner == nil || owner.owner.disposed {
		owner = tab
	}
	before := owner.text
	if before == updated {
		return
	}
	edit := editorReplacement(before, updated)
	owner.ref.Edit([]editor.Edit{edit})
	if actual := owner.ref.Value(); actual == updated {
		w.editorChanged(owner, actual)
		return
	}
	// When the buffer is not currently mounted in an active editor view, sync the
	// document state directly and reload so the next mount displays updated text.
	w.editorChanged(owner, updated)
	owner.reload.Update(func(n uint64) uint64 { return n + 1 })
}

func (w *workbench) applyDependencyExclusion(
	tree *projectTree,
	state *dependencyAnalyzerState,
	buildFile, directGroup, directArtifact, excludeGroup, excludeArtifact string,
	fallbackLine int,
) {
	if tree == nil || state == nil || w.project.Get() != tree {
		return
	}
	tr := locales.For(w.cx)
	kotlinDSL := strings.HasSuffix(strings.ToLower(buildFile), ".kts")
	bs := state.buildSystem

	snippet := workspace.BuildMavenExclusionSnippet(excludeGroup, excludeArtifact)
	if bs == workspace.DependencyBuildSystemGradle {
		snippet = workspace.BuildGradleExclusionSnippet(excludeGroup, excludeArtifact, kotlinDSL)
	}

	cleanTarget := filepath.ToSlash(filepath.Clean(buildFile))
	for _, tab := range w.allTabs() {
		if filepath.ToSlash(filepath.Clean(tab.path.Get())) != cleanTarget {
			continue
		}
		if tab.isReadOnly() {
			w.cx.SetClipboard(snippet)
			w.notify(tree, icons.Warning, tr.DependencyAnalyzerExcludeDependency(), tr.DependencyAnalyzerExcludeReadOnly(buildFile))
			w.jumpToDependencyBuildFile(tree, buildFile, fallbackLine)
			return
		}
		if tab.dirty.Get() {
			updated, line, changed, err := workspace.ExcludeDependencyInBuildFile(tab.text, bs, kotlinDSL, directGroup, directArtifact, excludeGroup, excludeArtifact)
			if err != nil {
				w.cx.SetClipboard(snippet)
				w.notify(tree, icons.Warning, tr.DependencyAnalyzerExcludeDependency(), tr.DependencyAnalyzerExcludeSnippetCopied(buildFile))
				w.jumpToDependencyBuildFile(tree, buildFile, fallbackLine)
				return
			}
			if !changed {
				w.notify(tree, icons.Info, tr.DependencyAnalyzerExcludeDependency(), tr.DependencyAnalyzerExcludeAlreadyPresent(excludeGroup+":"+excludeArtifact, buildFile))
				w.jumpToDependencyBuildFile(tree, buildFile, line)
				return
			}
			w.applyBufferReplacement(tab, updated)
			w.notify(tree, icons.Info, tr.DependencyAnalyzerExcludeDependency(), tr.DependencyAnalyzerExcludeApplied(excludeGroup+":"+excludeArtifact, directGroup+":"+directArtifact, buildFile))
			w.jumpToDependencyBuildFile(tree, buildFile, line)
			return
		}
	}

	go func() {
		doc, err := tree.root.OpenDocument(buildFile)
		if err != nil {
			w.cx.Post(func() {
				if w.cx.Disposed() || w.disposed || w.project.Get() != tree {
					return
				}
				w.cx.SetClipboard(snippet)
				w.notify(tree, icons.Warning, tr.DependencyAnalyzerExcludeDependency(), tr.DependencyAnalyzerExcludeSnippetCopied(buildFile))
				w.jumpToDependencyBuildFile(tree, buildFile, fallbackLine)
			})
			return
		}
		if doc.ReadOnly {
			w.cx.Post(func() {
				if w.cx.Disposed() || w.disposed || w.project.Get() != tree {
					return
				}
				w.cx.SetClipboard(snippet)
				w.notify(tree, icons.Warning, tr.DependencyAnalyzerExcludeDependency(), tr.DependencyAnalyzerExcludeReadOnly(buildFile))
				w.jumpToDependencyBuildFile(tree, buildFile, fallbackLine)
			})
			return
		}
		updated, line, changed, patchErr := workspace.ExcludeDependencyInBuildFile(doc.Text, bs, kotlinDSL, directGroup, directArtifact, excludeGroup, excludeArtifact)
		if patchErr != nil {
			w.cx.Post(func() {
				if w.cx.Disposed() || w.disposed || w.project.Get() != tree {
					return
				}
				w.cx.SetClipboard(snippet)
				w.notify(tree, icons.Warning, tr.DependencyAnalyzerExcludeDependency(), tr.DependencyAnalyzerExcludeSnippetCopied(buildFile))
				w.jumpToDependencyBuildFile(tree, buildFile, fallbackLine)
			})
			return
		}
		if !changed {
			w.cx.Post(func() {
				if w.cx.Disposed() || w.disposed || w.project.Get() != tree {
					return
				}
				w.notify(tree, icons.Info, tr.DependencyAnalyzerExcludeDependency(), tr.DependencyAnalyzerExcludeAlreadyPresent(excludeGroup+":"+excludeArtifact, buildFile))
				w.jumpToDependencyBuildFile(tree, buildFile, line)
			})
			return
		}
		savedDoc, saveErr := doc.Save(updated)
		w.cx.Post(func() {
			if w.cx.Disposed() || w.disposed || w.project.Get() != tree {
				return
			}
			if saveErr != nil {
				w.cx.SetClipboard(snippet)
				w.notify(tree, icons.Warning, tr.DependencyAnalyzerExcludeDependency(), tr.DependencyAnalyzerExcludeSnippetCopied(buildFile))
				w.jumpToDependencyBuildFile(tree, buildFile, fallbackLine)
				return
			}
			for _, tab := range w.allTabs() {
				if filepath.ToSlash(filepath.Clean(tab.path.Get())) == cleanTarget && !tab.dirty.Get() {
					tab.disk = savedDoc
					tab.text = savedDoc.Text
					tab.endings.Set(savedDoc.LineEndings)
					tab.reload.Update(func(n uint64) uint64 { return n + 1 })
				}
			}
			w.noteBuildFileChanged(tree, buildFile)
			w.notify(tree, icons.Info, tr.DependencyAnalyzerExcludeDependency(), tr.DependencyAnalyzerExcludeApplied(excludeGroup+":"+excludeArtifact, directGroup+":"+directArtifact, buildFile))
			w.jumpToDependencyBuildFile(tree, buildFile, line)
		})
	}()
}

func (w *workbench) dependencyAnalyzerView(cx *core.Scope, tree *projectTree, state *dependencyAnalyzerState) core.Node {
	tr := locales.For(cx)
	modIcon := depAnalyzerModuleIcon(state.buildSystem)

	state.activeViews++
	cx.Cleanup(func() {
		state.activeViews--
		if state.activeViews <= 0 {
			state.activeViews = 0
			if state.cancel != nil {
				state.cancel()
				state.cancel = nil
			}
			state.request++
			if !w.cx.Disposed() && !w.disposed {
				state.loading.Set(false)
			}
		}
	})

	effectiveQuery := core.NewSignal(cx, state.query.GetUntracked())
	cx.Effect(func() {
		q := state.query.Get()
		if !state.composing.Get() {
			effectiveQuery.Set(q)
		}
	})

	depSnap := core.NewMemoFunc(cx, func() depTreeSnapshot {
		return buildDependenciesSnapshot(
			state.result.Get(),
			state.viewMode.Get(),
			state.selectedModule.Get(),
			state.selectedScope.Get(),
			state.conflictsOnly.Get(),
			effectiveQuery.Get(),
			tr,
		)
	}, nil)

	usageSnap := core.NewMemoFunc(cx, func() usageTreeSnapshot {
		return buildUsagesSnapshot(
			state.result.Get(),
			state.selectedDepID.Get(),
			depSnap.Get(),
			state.selectedModule.Get(),
			state.selectedScope.Get(),
			tr,
		)
	}, nil)

	cx.Effect(func() {
		snap := usageSnap.Get()
		if len(snap.expandIDs) > 0 {
			state.usageExpanded.Set(snap.expandIDs)
		} else {
			state.usageExpanded.Set(nil)
		}
		if len(snap.items) > 0 {
			cur := state.selectedUsageID.GetUntracked()
			if _, ok := snap.meta[cur]; !ok {
				state.selectedUsageID.Set(snap.items[0].ID)
			}
		} else {
			state.selectedUsageID.Set("")
		}
	})

	activeUsageChain := func() (workspace.DependencyUsageChain, bool) {
		uSnap := usageSnap.Get()
		if selID := state.selectedUsageID.Get(); selID != "" {
			if m, ok := uSnap.meta[selID]; ok {
				if chain, found := uSnap.chains[m.chainID]; found {
					return chain, true
				}
			}
		}
		if len(uSnap.chainOrder) > 0 {
			if chain, found := uSnap.chains[uSnap.chainOrder[0]]; found {
				return chain, true
			}
		}
		return workspace.DependencyUsageChain{}, false
	}

	activeSelectedCoordinate := func() string {
		if selID := state.selectedUsageID.Get(); selID != "" {
			if m, ok := usageSnap.Get().meta[selID]; ok && m.coordinate != "" {
				return m.coordinate
			}
		}
		if selID := state.selectedDepID.Get(); selID != "" {
			if m, ok := depSnap.Get().meta[selID]; ok && m.coordinate != "" {
				return m.coordinate
			}
		}
		return ""
	}

	activeBuildLocation := func() (string, int) {
		if selID := state.selectedUsageID.Get(); selID != "" {
			if m, ok := usageSnap.Get().meta[selID]; ok && m.buildFile != "" {
				return m.buildFile, m.buildFileLine
			}
		}
		if chain, ok := activeUsageChain(); ok && chain.BuildFile != "" {
			return chain.BuildFile, chain.BuildFileLine
		}
		if selID := state.selectedDepID.Get(); selID != "" {
			if m, ok := depSnap.Get().meta[selID]; ok && m.buildFile != "" {
				return m.buildFile, m.buildFileLine
			}
		}
		return "", 0
	}

	moduleOptions := func() []ui.Option[string] {
		opts := []ui.Option[string]{
			{
				Value:     "",
				LabelFunc: tr.DependencyAnalyzerAllModules,
				Leading:   icons.View(depAnalyzerProjectIcon(state.buildSystem), 14, role(cx, "icon")),
			},
		}
		res := state.result.Get()
		if res == nil {
			return opts
		}
		for _, mod := range res.Modules {
			modName := mod.Name
			opts = append(opts, ui.Option[string]{
				Value:   mod.ID,
				Label:   modName,
				Leading: icons.View(modIcon, 14, role(cx, "icon")),
			})
		}
		return opts
	}

	scopeOptions := func() []ui.Option[string] {
		opts := []ui.Option[string]{
			{Value: "", LabelFunc: tr.DependencyAnalyzerAllScopes},
		}
		res := state.result.Get()
		if res == nil {
			return opts
		}
		for _, sc := range res.AvailableScopes {
			opts = append(opts, ui.Option[string]{Value: sc, Label: sc})
		}
		return opts
	}

	moduleSelect := core.View{
		Style: row.Merge(core.Style{Gap: 4, FlexShrink: core.NoShrink}),
		Children: []core.Node{
			icons.View(modIcon, 14, role(cx, "icon")),
			ui.Select[string]{
				TestID:      "dep-analyzer.module",
				LabelFunc:   tr.DependencyAnalyzerModuleFilter,
				Placement:   core.PlaceBottom,
				Value:       state.selectedModule.Get,
				OnChange:    state.selectedModule.Set,
				OptionsFunc: moduleOptions,
				Style:       core.Style{Width: core.Pt(160), Height: core.Pt(24)},
			},
		},
	}

	scopeSelect := ui.Select[string]{
		TestID:      "dep-analyzer.scope",
		LabelFunc:   tr.DependencyAnalyzerScopeFilter,
		Placement:   core.PlaceBottom,
		Value:       state.selectedScope.Get,
		OnChange:    state.selectedScope.Set,
		OptionsFunc: scopeOptions,
		Style:       core.Style{Width: core.Pt(118), Height: core.Pt(24), FlexShrink: core.NoShrink},
	}

	conflictsToggle := base.Button{
		TestID:    "dep-analyzer.conflictsOnly",
		LabelFunc: tr.DependencyAnalyzerShowConflictsOnly,
		Selected:  state.conflictsOnly.Get,
		OnPress: func(core.PressEvent) {
			state.conflictsOnly.Update(func(v bool) bool { return !v })
		},
		Style: row.Merge(core.Style{
			Height: core.Pt(24), Padding: core.Symmetric(0, 8), Gap: 5,
			CornerRadius: 4, BorderWidth: 1, FlexShrink: core.NoShrink,
		}),
		StyleFunc: func() core.Style {
			if state.conflictsOnly.Get() {
				c := role(cx, "warning")()
				return core.Style{
					Background:  c.Faded(0.18),
					BorderColor: c,
				}
			}
			return settingsFieldStyle(cx).Merge(hoverStyle(cx))
		},
		Children: []core.Node{
			icons.View(icons.Warning, 13, func() core.Color {
				if state.conflictsOnly.Get() {
					return role(cx, "warning")()
				}
				return role(cx, "icon")()
			}),
			core.Text{
				ContentFunc: func() string {
					if count := depSnap.Get().conflictCount; count > 0 {
						return tr.DependencyAnalyzerShowConflictsOnly() + " (" + strconv.Itoa(count) + ")"
					}
					return tr.DependencyAnalyzerShowConflictsOnly()
				},
				MaxLines: 1,
				Style:    core.Style{FontSize: labelSize},
				StyleFunc: func() core.Style {
					if state.conflictsOnly.Get() {
						return core.Style{Color: role(cx, "strong")(), FontWeight: core.FontWeightMedium}
					}
					return core.Style{Color: role(cx, "text")()}
				},
			},
		},
	}

	viewModeToggle := base.Button{
		TestID: "dep-analyzer.viewMode",
		LabelFunc: func() string {
			if state.viewMode.Get() == depAnalyzerViewTree {
				return tr.DependencyAnalyzerViewTree()
			}
			return tr.DependencyAnalyzerViewList()
		},
		OnPress: func(core.PressEvent) {
			if state.viewMode.Get() == depAnalyzerViewList {
				state.viewMode.Set(depAnalyzerViewTree)
			} else {
				state.viewMode.Set(depAnalyzerViewList)
			}
		},
		Style: row.Merge(core.Style{
			Height: core.Pt(24), Padding: core.Symmetric(0, 8), Gap: 5,
			CornerRadius: 4, BorderWidth: 1, FlexShrink: core.NoShrink,
		}),
		StyleFunc: func() core.Style {
			return settingsFieldStyle(cx).Merge(hoverStyle(cx))
		},
		Children: []core.Node{
			core.Text{
				ContentFunc: func() string {
					if state.viewMode.Get() == depAnalyzerViewTree {
						return tr.DependencyAnalyzerViewTree()
					}
					return tr.DependencyAnalyzerViewList()
				},
				MaxLines: 1,
				Style:    core.Style{FontSize: labelSize},
			},
		},
	}

	searchInput := core.Input{
		TestID:          "dep-analyzer.search",
		Role:            core.RoleSearchField,
		LabelFunc:       tr.DependencyAnalyzerSearchPlaceholder,
		PlaceholderFunc: tr.DependencyAnalyzerSearchPlaceholder,
		Value:           state.query.Get,
		OnChange:        state.query.Set,
		OnCompositionChange: func(e core.Composition) {
			state.composing.Set(e.Composing)
		},
		NoAutoCorrect: true,
		Style: core.Style{
			FlexGrow: 1, FlexBasis: core.Pt(120), MinWidth: core.Pt(120),
			Height: core.Pt(24), Padding: core.Symmetric(0, 8),
			CornerRadius: 4, BorderWidth: 1,
		},
		StyleFunc: func() core.Style {
			return w.textStyle(labelSize).Merge(settingsFieldStyle(cx))
		},
	}

	refreshBtn := iconButton(cx, "dep-analyzer.refresh", tr.DependencyAnalyzerRefresh, icons.Refresh, 24, func() {
		w.runDependencyAnalysis(tree, state)
	})
	refreshBtn.Disabled = state.loading.Get

	toolbar := core.View{
		TestID: "dep-analyzer.toolbar",
		Role:   core.RoleToolbar,
		Style: row.Merge(core.Style{
			Padding:    core.Symmetric(6, 10),
			Gap:        8,
			Wrap:       core.Wrap,
			Borders:    core.Edges{Bottom: 1},
			FlexShrink: core.NoShrink,
		}),
		StyleFunc: func() core.Style {
			return core.Style{
				Background:  w.toolWindowSurface(cx),
				BorderColor: role(cx, "line")(),
			}
		},
		Children: []core.Node{
			icons.View(icons.BuildDependencies, 16, role(cx, "icon")),
			moduleSelect,
			scopeSelect,
			conflictsToggle,
			viewModeToggle,
			searchInput,
			refreshBtn,
		},
	}

	staleBanner := core.Show{
		When: state.stale.Get,
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				TestID: "dep-analyzer.staleBanner",
				Style: row.Merge(core.Style{
					Padding:    core.Symmetric(4, 10),
					Gap:        8,
					MinHeight:  core.Pt(30),
					Borders:    core.Edges{Bottom: 1},
					FlexShrink: core.NoShrink,
				}),
				StyleFunc: func() core.Style {
					return core.Style{
						Background:  role(cx, "warning")().Faded(0.10),
						BorderColor: role(cx, "line")(),
					}
				},
				Children: []core.Node{
					icons.View(icons.MavenLoadChanges, 16, nil),
					core.Text{
						ContentFunc: tr.DependencyAnalyzerStaleNotice,
						MaxLines:    1,
						Style:       core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), MinWidth: core.Pt(0), FontSize: labelSize, TextOverflow: core.EllipsizeTail},
						StyleFunc:   ui.Colored(role(cx, "strong")),
					},
					ui.Button{
						TestID:   "dep-analyzer.staleBanner.reload",
						TextFunc: tr.DependencyAnalyzerReanalyze,
						Variant:  ui.ButtonGhost,
						Size:     ui.SizeSmall,
						Disabled: state.loading.Get,
						OnPress: func() {
							w.runDependencyAnalysis(tree, state)
						},
					},
				},
			}
		},
	}

	fallbackBanner := core.Show{
		When: func() bool {
			res := state.result.Get()
			return res != nil && res.FallbackReason != "" && !state.loading.Get()
		},
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				TestID: "dep-analyzer.fallbackBanner",
				Style: row.Merge(core.Style{
					Padding:    core.Symmetric(3, 10),
					Gap:        6,
					Borders:    core.Edges{Bottom: 1},
					FlexShrink: core.NoShrink,
				}),
				StyleFunc: func() core.Style {
					return core.Style{
						Background:  cx.Palette().Surface,
						BorderColor: role(cx, "line")(),
					}
				},
				Children: []core.Node{
					icons.View(icons.Info, 14, role(cx, "textMuted")),
					core.Text{
						ContentFunc: func() string {
							res := state.result.Get()
							if res == nil || res.FallbackReason == "" {
								return ""
							}
							lower := strings.ToLower(res.FallbackReason)
							if strings.Contains(lower, "restricted") || strings.Contains(lower, "trust") {
								return tr.DependencyAnalyzerFallbackRestricted()
							}
							return tr.DependencyAnalyzerFallbackNotice(res.FallbackReason)
						},
						MaxLines:  1,
						Style:     core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), MinWidth: core.Pt(0), FontSize: tinySize, TextOverflow: core.EllipsizeTail},
						StyleFunc: ui.Colored(role(cx, "textMuted")),
					},
				},
			}
		},
	}

	errorBanner := core.Show{
		When: func() bool { return state.errorText.Get() != "" },
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				TestID: "dep-analyzer.error",
				Style: row.Merge(core.Style{
					Padding:    core.Symmetric(4, 10),
					Gap:        6,
					Borders:    core.Edges{Bottom: 1},
					FlexShrink: core.NoShrink,
				}),
				StyleFunc: func() core.Style {
					return core.Style{BorderColor: role(cx, "line")()}
				},
				Children: []core.Node{
					icons.View(icons.Error, 14, role(cx, "danger")),
					core.Text{
						ContentFunc: state.errorText.Get,
						MaxLines:    2,
						Style:       core.Style{FlexGrow: 1, FontSize: labelSize},
						StyleFunc:   ui.Colored(role(cx, "danger")),
					},
				},
			}
		},
	}

	depTree := base.Tree{
		TestID:           "dep-analyzer.dependencies",
		Label:            tr.DependencyAnalyzerDependenciesHeader(),
		Style:            fill,
		EstimatedSize:    w.metrics().row,
		ListStyle:        core.Style{Padding: core.Symmetric(4, 6)},
		Items:            func() []base.TreeItem { return depSnap.Get().items },
		Expanded:         state.depExpanded.Get,
		OnExpandedChange: state.depExpanded.Set,
		Selected: func() *string {
			id := state.selectedDepID.Get()
			if id == "" {
				return nil
			}
			return &id
		},
		OnSelectedChange: state.selectedDepID.Set,
		OnAction: func(id string) {
			state.selectedDepID.Set(id)
			if m, ok := depSnap.Get().meta[id]; ok && m.buildFile != "" {
				w.jumpToDependencyBuildFile(tree, m.buildFile, m.buildFileLine)
			}
		},
		ItemStyleFunc: func() core.Style {
			return core.Style{
				Height:       core.Pt(w.metrics().row),
				CornerRadius: 4,
				Hover:        &core.Style{Background: cx.Palette().SurfaceHover},
				AriaSelected: &core.Style{Background: role(cx, "selection")()},
			}
		},
		Empty: core.Text{
			TestID: "dep-analyzer.dependencies.empty",
			ContentFunc: func() string {
				if state.loading.Get() {
					return tr.DependencyAnalyzerLoading()
				}
				return tr.DependencyAnalyzerNoDependencies()
			},
			Style:     core.Style{Padding: core.All(12), FontSize: labelSize},
			StyleFunc: ui.Colored(role(cx, "textMuted")),
		},
		Row: func(rowCx *core.Scope, info base.TreeRow) core.Node {
			metaOf := func() depRowMeta {
				return depSnap.Get().meta[info.Entry().ID]
			}
			return core.View{
				Style: row.Merge(fill).Merge(core.Style{Gap: 6, Overflow: core.Hidden}),
				StyleFunc: func() core.Style {
					return core.Style{Padding: core.Edges{Left: core.Points(info.Entry().Depth) * 14, Right: 6}}
				},
				OnContextMenu: func(ev core.ContextMenuEvent) {
					e := info.Entry()
					if e.ID == "" {
						return
					}
					state.selectedDepID.Set(e.ID)
					m := depSnap.Get().meta[e.ID]
					var items []desktop.MenuItem
					if m.buildFile != "" {
						items = append(items, desktop.MenuItem{
							Label:    tr.DependencyAnalyzerGoToBuildFile(),
							Icon:     desktop.MenuIcon{SVG: icons.ExternalLink.SVG(cx.Dark(), 14)},
							OnSelect: func() { w.jumpToDependencyBuildFile(tree, m.buildFile, m.buildFileLine) },
						})
					}
					if m.coordinate != "" {
						items = append(items, desktop.MenuItem{
							Label:    tr.DependencyAnalyzerCopyCoordinates(),
							Icon:     desktop.MenuIcon{SVG: icons.Copy.SVG(cx.Dark(), 14)},
							OnSelect: func() { w.copyDependencyCoordinate(tree, m.coordinate) },
						})
					}
					if chain, ok := activeUsageChain(); ok && len(chain.Path) > 0 {
						items = append(items, desktop.MenuItem{
							Label:    tr.DependencyAnalyzerExcludeDependency(),
							Icon:     desktop.MenuIcon{SVG: icons.Delete.SVG(cx.Dark(), 14)},
							OnSelect: func() { w.excludeDependencyFromChain(tree, state, chain) },
						})
					}
					if len(items) > 0 {
						showPopupMenu(cx, items, ev.PagePosition, nil)
					}
				},
				Children: []core.Node{
					depAnalyzerDisclosure(rowCx, info),
					icons.ViewOf(func() icons.Name {
						m := metaOf()
						switch {
						case m.kind == depRowModule:
							return modIcon
						case m.conflict:
							return icons.Warning
						default:
							return icons.Library
						}
					}, 14, func() core.Color {
						m := metaOf()
						if m.conflict {
							return role(rowCx, "warning")()
						}
						return role(rowCx, "icon")()
					}),
					core.Text{
						ContentFunc: func() string {
							if m := metaOf(); m.label != "" {
								return m.label
							}
							return info.Entry().Label
						},
						MaxLines: 1,
						Style:    core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), MinWidth: core.Pt(60), TextOverflow: core.EllipsizeTail},
						StyleFunc: func() core.Style {
							m := metaOf()
							s := w.textStyle(bodySize)
							if m.kind == depRowModule {
								s.FontWeight = ui.Semibold
							}
							if m.omitted {
								s.Color = role(rowCx, "textMuted")()
								if m.omittedReason == "conflict" {
									s.TextDecoration = core.TextDecorationLineThrough
								}
							}
							return s
						},
					},
					core.Show{
						When: func() bool { return metaOf().conflictBadge != "" },
						Then: func(badgeCx *core.Scope) core.Node {
							return core.Text{
								ContentFunc: func() string { return metaOf().conflictBadge },
								MaxLines:    1,
								Style: core.Style{
									FontSize: tinySize, CornerRadius: 4,
									Padding: core.Symmetric(1, 5), FlexShrink: core.NoShrink,
								},
								StyleFunc: func() core.Style {
									m := metaOf()
									if m.conflict {
										c := role(badgeCx, "danger")()
										return core.Style{Background: c.Faded(0.14), Color: c}
									}
									c := role(badgeCx, "textMuted")()
									return core.Style{Background: c.Faded(0.12), Color: c}
								},
							}
						},
					},
					core.Show{
						When: func() bool { return metaOf().scopeBadge != "" },
						Then: func(scopeCx *core.Scope) core.Node {
							return core.Text{
								ContentFunc: func() string { return metaOf().scopeBadge },
								MaxLines:    1,
								Style: core.Style{
									FontSize: tinySize, CornerRadius: 4,
									Padding: core.Symmetric(1, 5), FlexShrink: core.NoShrink,
								},
								StyleFunc: func() core.Style {
									p := scopeCx.Palette()
									return core.Style{
										Background: p.SurfaceHover,
										Color:      role(scopeCx, "textMuted")(),
									}
								},
							}
						},
					},
				},
			}
		},
	}

	leftHeader := core.View{
		Style: row.Merge(core.Style{
			Padding: core.Symmetric(4, 10), Gap: 6, Height: core.Pt(26),
			Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink,
		}),
		StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
		Children: []core.Node{
			core.Text{
				ContentFunc: func() string {
					return tr.DependencyAnalyzerDependenciesHeader() + " (" + strconv.Itoa(depSnap.Get().visibleCount) + ")"
				},
				MaxLines:  1,
				Style:     core.Style{FlexGrow: 1, FontSize: labelSize, FontWeight: ui.Semibold},
				StyleFunc: ui.Colored(role(cx, "strong")),
			},
			core.Show{
				When: func() bool {
					return depSnap.Get().conflictCount > 0
				},
				Then: func(cx *core.Scope) core.Node {
					return core.Text{
						TestID: "dep-analyzer.conflictSummary",
						ContentFunc: func() string {
							return tr.DependencyAnalyzerConflictsCount(strconv.Itoa(depSnap.Get().conflictCount))
						},
						MaxLines: 1,
						Style:    core.Style{FontSize: tinySize, CornerRadius: 4, Padding: core.Symmetric(1, 6)},
						StyleFunc: func() core.Style {
							c := role(cx, "warning")()
							return core.Style{Background: c.Faded(0.16), Color: c}
						},
					}
				},
			},
		},
	}

	leftPane := core.View{
		TestID: "dep-analyzer.dependenciesPane",
		Style:  fill,
		Children: []core.Node{
			leftHeader,
			depTree,
		},
	}

	goToBuildBtn := ui.Button{
		TestID:   "dep-analyzer.goToBuildFile",
		TextFunc: tr.DependencyAnalyzerGoToBuildFile,
		Variant:  ui.ButtonGhost,
		Size:     ui.SizeSmall,
		Disabled: func() bool {
			bf, _ := activeBuildLocation()
			return bf == ""
		},
		OnPress: func() {
			if bf, line := activeBuildLocation(); bf != "" {
				w.jumpToDependencyBuildFile(tree, bf, line)
			}
		},
	}

	copyCoordBtn := ui.Button{
		TestID:   "dep-analyzer.copyCoordinates",
		TextFunc: tr.DependencyAnalyzerCopyCoordinates,
		Variant:  ui.ButtonGhost,
		Size:     ui.SizeSmall,
		Disabled: func() bool { return activeSelectedCoordinate() == "" },
		OnPress: func() {
			if coord := activeSelectedCoordinate(); coord != "" {
				w.copyDependencyCoordinate(tree, coord)
			}
		},
	}

	excludeBtn := ui.Button{
		TestID:   "dep-analyzer.exclude",
		TextFunc: tr.DependencyAnalyzerExcludeDependency,
		Variant:  ui.ButtonGhost,
		Size:     ui.SizeSmall,
		Disabled: func() bool {
			chain, ok := activeUsageChain()
			return !ok || chain.BuildFile == ""
		},
		OnPress: func() {
			if chain, ok := activeUsageChain(); ok {
				w.excludeDependencyFromChain(tree, state, chain)
			}
		},
	}

	rightHeader := core.View{
		Style: row.Merge(core.Style{
			Padding: core.Symmetric(3, 10), Gap: 6, MinHeight: core.Pt(26),
			Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink,
		}),
		StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
		Children: []core.Node{
			core.Text{
				ContentFunc: tr.DependencyAnalyzerUsagesHeader,
				MaxLines:    1,
				Style:       core.Style{FlexGrow: 1, FontSize: labelSize, FontWeight: ui.Semibold},
				StyleFunc:   ui.Colored(role(cx, "strong")),
			},
			goToBuildBtn,
			copyCoordBtn,
			excludeBtn,
		},
	}

	usageTree := base.Tree{
		TestID:           "dep-analyzer.usages",
		Label:            tr.DependencyAnalyzerUsagesHeader(),
		Style:            fill,
		EstimatedSize:    w.metrics().row,
		ListStyle:        core.Style{Padding: core.Symmetric(4, 6)},
		Items:            func() []base.TreeItem { return usageSnap.Get().items },
		Expanded:         state.usageExpanded.Get,
		OnExpandedChange: state.usageExpanded.Set,
		Selected: func() *string {
			id := state.selectedUsageID.Get()
			if id == "" {
				return nil
			}
			return &id
		},
		OnSelectedChange: state.selectedUsageID.Set,
		OnAction: func(id string) {
			state.selectedUsageID.Set(id)
			if m, ok := usageSnap.Get().meta[id]; ok && m.buildFile != "" {
				w.jumpToDependencyBuildFile(tree, m.buildFile, m.buildFileLine)
			}
		},
		ItemStyleFunc: func() core.Style {
			return core.Style{
				Height:       core.Pt(w.metrics().row),
				CornerRadius: 4,
				Hover:        &core.Style{Background: cx.Palette().SurfaceHover},
				AriaSelected: &core.Style{Background: role(cx, "selection")()},
			}
		},
		Empty: core.Text{
			TestID: "dep-analyzer.usages.empty",
			ContentFunc: func() string {
				if state.selectedDepID.Get() == "" {
					return tr.DependencyAnalyzerSelectDependencyHint()
				}
				return tr.DependencyAnalyzerNoUsages()
			},
			Style:     core.Style{Padding: core.All(12), FontSize: labelSize},
			StyleFunc: ui.Colored(role(cx, "textMuted")),
		},
		Row: func(rowCx *core.Scope, info base.TreeRow) core.Node {
			metaOf := func() usageRowMeta {
				return usageSnap.Get().meta[info.Entry().ID]
			}
			return core.View{
				Style: row.Merge(fill).Merge(core.Style{Gap: 6, Overflow: core.Hidden}),
				StyleFunc: func() core.Style {
					return core.Style{Padding: core.Edges{Left: core.Points(info.Entry().Depth) * 14, Right: 6}}
				},
				OnContextMenu: func(ev core.ContextMenuEvent) {
					e := info.Entry()
					if e.ID == "" {
						return
					}
					state.selectedUsageID.Set(e.ID)
					uSnap := usageSnap.Get()
					m := uSnap.meta[e.ID]
					var items []desktop.MenuItem
					if m.buildFile != "" {
						items = append(items, desktop.MenuItem{
							Label:    tr.DependencyAnalyzerGoToBuildFile(),
							Icon:     desktop.MenuIcon{SVG: icons.ExternalLink.SVG(cx.Dark(), 14)},
							OnSelect: func() { w.jumpToDependencyBuildFile(tree, m.buildFile, m.buildFileLine) },
						})
					}
					if m.coordinate != "" {
						items = append(items, desktop.MenuItem{
							Label:    tr.DependencyAnalyzerCopyCoordinates(),
							Icon:     desktop.MenuIcon{SVG: icons.Copy.SVG(cx.Dark(), 14)},
							OnSelect: func() { w.copyDependencyCoordinate(tree, m.coordinate) },
						})
					}
					if chain, ok := uSnap.chains[m.chainID]; ok && chain.BuildFile != "" {
						items = append(items, desktop.MenuItem{
							Label:    tr.DependencyAnalyzerExcludeDependency(),
							Icon:     desktop.MenuIcon{SVG: icons.Delete.SVG(cx.Dark(), 14)},
							OnSelect: func() { w.excludeDependencyFromChain(tree, state, chain) },
						})
					}
					if len(items) > 0 {
						showPopupMenu(cx, items, ev.PagePosition, nil)
					}
				},
				Children: []core.Node{
					depAnalyzerDisclosure(rowCx, info),
					icons.ViewOf(func() icons.Name {
						m := metaOf()
						switch {
						case m.kind == usageRowModule:
							return modIcon
						case m.conflict:
							return icons.Warning
						default:
							return icons.Library
						}
					}, 14, func() core.Color {
						m := metaOf()
						if m.conflict {
							return role(rowCx, "warning")()
						}
						return role(rowCx, "icon")()
					}),
					core.Text{
						ContentFunc: func() string {
							if m := metaOf(); m.label != "" {
								return m.label
							}
							return info.Entry().Label
						},
						MaxLines: 1,
						Style:    core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(40), TextOverflow: core.EllipsizeTail},
						StyleFunc: func() core.Style {
							m := metaOf()
							s := w.textStyle(bodySize)
							if m.kind == usageRowModule {
								s.FontWeight = ui.Semibold
							}
							if m.omitted {
								s.Color = role(rowCx, "textMuted")()
							}
							return s
						},
					},
					core.Show{
						When: func() bool { return metaOf().detail != "" },
						Then: func(detailCx *core.Scope) core.Node {
							return core.Text{
								ContentFunc: func() string { return metaOf().detail },
								MaxLines:    1,
								Style:       core.Style{FontSize: tinySize, FlexShrink: core.NoShrink},
								StyleFunc:   ui.Colored(role(detailCx, "textMuted")),
							}
						},
					},
					core.Show{
						When: func() bool { return metaOf().conflictBadge != "" },
						Then: func(badgeCx *core.Scope) core.Node {
							return core.Text{
								ContentFunc: func() string { return metaOf().conflictBadge },
								MaxLines:    1,
								Style: core.Style{
									FontSize: tinySize, CornerRadius: 4,
									Padding: core.Symmetric(1, 5), FlexShrink: core.NoShrink,
								},
								StyleFunc: func() core.Style {
									m := metaOf()
									if m.conflict {
										c := role(badgeCx, "danger")()
										return core.Style{Background: c.Faded(0.14), Color: c}
									}
									c := role(badgeCx, "textMuted")()
									return core.Style{Background: c.Faded(0.12), Color: c}
								},
							}
						},
					},
					core.Show{
						When: func() bool { return metaOf().scopeBadge != "" },
						Then: func(scopeCx *core.Scope) core.Node {
							return core.Text{
								ContentFunc: func() string { return metaOf().scopeBadge },
								MaxLines:    1,
								Style: core.Style{
									FontSize: tinySize, CornerRadius: 4,
									Padding: core.Symmetric(1, 5), FlexShrink: core.NoShrink,
								},
								StyleFunc: func() core.Style {
									p := scopeCx.Palette()
									return core.Style{
										Background: p.SurfaceHover,
										Color:      role(scopeCx, "textMuted")(),
									}
								},
							}
						},
					},
				},
			}
		},
	}

	rightPane := core.View{
		TestID: "dep-analyzer.usagesPane",
		Style:  fill,
		Children: []core.Node{
			rightHeader,
			usageTree,
		},
	}

	split := base.ResizablePanelGroup{
		TestID:          "dep-analyzer.split",
		Axis:            base.Horizontal,
		Style:           fill,
		HandleLabel:     tr.DependencyAnalyzerResizeSplit(),
		HandleStyleFunc: ui.Filled(role(cx, "line")),
		Panels: []base.ResizablePanel{
			{MinSize: 220, Children: []core.Node{leftPane}},
			{MinSize: 220, Children: []core.Node{rightPane}},
		},
	}

	return core.View{
		TestID:    "dependency-analyzer",
		Role:      core.RoleRegion,
		LabelFunc: tr.DependencyAnalyzerTitle,
		Style:     fill.Merge(core.Style{Overflow: core.Hidden}),
		StyleFunc: func() core.Style {
			return core.Style{Background: cx.Palette().Background}
		},
		Children: []core.Node{
			toolbar,
			staleBanner,
			fallbackBanner,
			errorBanner,
			split,
		},
	}
}
