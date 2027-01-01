package workbench

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type projectTree struct {
	w                  *workbench
	root               *workspace.Folder
	canonical          string
	trusted            *core.Signal[bool]
	tools              context.Context
	stopTools          context.CancelFunc
	scopeContext       *core.Signal[workspace.ScopeContext]
	scopeRequest       uint64
	sdkRequest         uint64
	scopeView          projectScopeView
	scratchDir         string
	scratchFiles       *core.Signal[[]base.TreeItem]
	dirs               map[string]*workspace.Folder
	compactAliases     map[string]string
	reads              map[string]uint64
	nextReadSeq        uint64
	prunedSeq          map[string]uint64
	subtreeCommitSeq   map[string]uint64
	revision           *core.Signal[int]
	selected           *core.Signal[string]
	deploymentTargets  *core.Signal[[]string]
	expanded           *core.Signal[[]string]
	ref                base.TreeRef
	ctx                context.Context
	cancel             context.CancelFunc
	syncing            bool
	resync             bool
	resyncForced       bool
	focusGitMeta       focusGitMetaState
	focusGitStatus     focusGitMetaState
	deferredSyncCancel context.CancelFunc
	deferredSyncDelay  time.Duration
	navigation         *core.Signal[navigationHistory]
	find               *findDock
	usages             *findDock
	documentation      *core.Signal[documentationHistory]
	docPopup           *core.Signal[*documentationPopup]
	usagesPopup        *core.Signal[*usagesPopup]
	hierarchy          *goHierarchies
	duplicates         *projectDuplicates
	docRequest         uint64
	structure          *structureState
	goService          *core.Signal[*goSession]
	goLastErr          *core.Signal[string]
	goSessionGen       *core.Signal[uint64]
	goReadyGen         *core.Signal[uint64]
	goSessionSeq       atomic.Uint64
	goStartAttempts    atomic.Int64
	goSDKVersion       *core.Signal[string]
	pythonSDK          *core.Signal[workspace.PythonInterpreter]
	pythonSDKRequest   uint64
	externalDirs       map[string]*workspace.Folder
	externalDirsRev    *core.Signal[uint64]
	jarEntries         map[string][]string
	dartService        *core.Signal[*dartSession]
	dotnetModel        *core.Signal[workspace.DotnetWorkspaceModel]
	dotnetAutoRestored bool
	swiftModel         *core.Signal[workspace.SwiftWorkspaceModel]
	lsp                *projectLSP
	lombok             *projectLombokState
	toolSync           *projectToolSync
	goRevision         uint64
	problems           *goProblems
	terminals          *projectTerminal
	pythonConsole      *projectPythonConsole
	plots              *projectPlots
	jupyter            *projectJupyter
	docks              *projectDocks
	executions         *projectExecutions
	debug              *projectDebug
	git                *projectGit
	svn                *projectSVN
	todo               *projectTODO
	coverage           *projectCoverage
	notifications      *projectNotifications
	remoteHost         *deploymentRemoteHost
	remote             *remoteProjectSession
	remotePorts        *core.Signal[[]remotePortEntry]
	remoteResources    *remoteResourceMonitor
	localHistory       workspace.LocalHistory
	goCache            string
	javaHierarchy      *workspace.JavaHierarchyIndex
	springIndex        *workspace.SpringIndex
	profiler           *projectProfiler
	services           *projectServices
	graphql            *graphqlWorkbench
	maven              *mavenToolState
	gradle             *gradleToolState
	depAnalyzer        *projectDependencyAnalyzers
	frameworks         *projectFrameworks
	cssVars            *core.Signal[map[string]workspace.CSSCustomProperty]
	jsDepsState        workspace.JSDependencyState
	jsDepsPrompted     string
	refactorUndo       *core.Signal[*refactorPlan]
	bookmarksRef       core.Ref
	recentChanges      *core.Signal[[]navigationPlace]
	replaceRun         *replacementRun
	writing            map[string]chan struct{}
	writeRevision      uint64

	defaultRunConfigsValid     bool
	defaultRunConfigsRevision  int
	defaultRunConfigsHasGo     bool
	defaultRunConfigsHasJava   bool
	defaultRunConfigsHasDotnet bool
	defaultRunConfigsHasSwift  bool
	defaultRunConfigsItems     []goRunConfig

	javaRunTargets        *core.Signal[[]workspace.JavaRunTarget]
	javaRunTargetsStarted bool
	javaRunTargetsRev     int
	javaRunTargetsReq     uint64
	javaRunTargetsCancel  context.CancelFunc

	ideaMavenProfilesValid bool
	ideaMavenProfilesRev   int
	ideaMavenProfilesModel *workspace.MavenProjectModel
	ideaMavenProfiles      string

	pythonProjectCachedRev int
	pythonProjectCachedVal bool
	pythonProjectCached    bool

	goFilesCachedRev int
	goFilesCachedVal bool
	goFilesCached    bool

	editorLayout       *core.Signal[*editorLayout]
	activeGroup        *core.Signal[*editorGroup]
	branchWidgetAnchor *core.Ref
	runChooserAnchor   *core.Ref

	lspMarkerCacheRev int
	lspMarkerCache    map[lspMarkerCacheKey]lspMarkerCacheEntry

	jvmLayout        *core.Signal[workspace.JVMProjectLayout]
	jvmLayoutRequest uint64
	jvmFiles         map[string]jvmFileCacheEntry
	jvmPending       map[string]bool
	jvmVersions      map[string]int
	jvmBatchRunning  bool
	jvmRev           *core.Signal[int]
}

type lspMarkerCacheKey struct {
	dir  string
	rule lsp.MarkerRule
}

type lspMarkerCacheEntry struct {
	reason  string
	matched bool
}

func (t *projectTree) isPythonProject() bool {
	if t == nil || t.root == nil {
		return false
	}
	rev := t.revision.Get()
	if t.pythonProjectCached && t.pythonProjectCachedRev == rev {
		return t.pythonProjectCachedVal
	}
	val := workspace.IsPythonProject(t.root.Path)
	t.pythonProjectCached = true
	t.pythonProjectCachedRev = rev
	t.pythonProjectCachedVal = val
	return val
}

func (t *projectTree) ensureRunChooserAnchor() *core.Ref {
	if t == nil {
		return nil
	}
	if t.runChooserAnchor == nil {
		t.runChooserAnchor = new(core.Ref)
	}
	return t.runChooserAnchor
}

func (t *projectTree) activeTab() *buffer {
	if t == nil {
		return nil
	}
	if t.activeGroup != nil {
		if g := t.activeGroup.Get(); g != nil {
			return g.active.Get()
		}
		return nil
	}
	if t.w != nil && t.w.project.GetUntracked() == t {
		return t.w.active.Get()
	}
	return nil
}

func (t *projectTree) hasGoModOrWork() bool {
	if t == nil || t.root == nil {
		return false
	}
	t.revision.Get()
	if directory := t.dirs["."]; directory != nil {
		for _, entry := range directory.Entries {
			name := entry.Name()
			if name == "go.mod" || name == "go.work" {
				return true
			}
		}
	}
	return false
}

func (t *projectTree) hasGoFiles() bool {
	if t == nil || t.root == nil {
		return false
	}
	rev := t.revision.Get()
	if t.goFilesCached && t.goFilesCachedRev == rev {
		return t.goFilesCachedVal
	}
	val := false
	if directory := t.dirs["."]; directory != nil {
		for _, entry := range directory.Entries {
			name := entry.Name()
			if name == "go.mod" || name == "go.work" ||
				(!entry.IsDir() && strings.HasSuffix(strings.ToLower(name), ".go")) {
				val = true
				break
			}
		}
	} else {
		val = projectHasGoFiles(t.root.Path)
	}
	t.goFilesCached = true
	t.goFilesCachedRev = rev
	t.goFilesCachedVal = val
	return val
}

func (t *projectTree) matchLSPActivationMarkers(dir string, markers []lsp.MarkerRule) (string, bool) {
	if t == nil || dir == "" || len(markers) == 0 {
		return "", false
	}
	cleanDir := filepath.Clean(dir)
	rev := t.revision.GetUntracked()
	if t.lspMarkerCache == nil || t.lspMarkerCacheRev != rev {
		t.lspMarkerCache = make(map[lspMarkerCacheKey]lspMarkerCacheEntry, 16)
		t.lspMarkerCacheRev = rev
	}
	for _, rule := range markers {
		key := lspMarkerCacheKey{dir: cleanDir, rule: rule}
		if entry, ok := t.lspMarkerCache[key]; ok {
			if entry.matched {
				return entry.reason, true
			}
			continue
		}
		reason, matched := lsp.MatchActivationMarker(cleanDir, rule)
		t.lspMarkerCache[key] = lspMarkerCacheEntry{reason: reason, matched: matched}
		if matched {
			return reason, true
		}
	}
	return "", false
}

func deploymentTargetSelectionEqual(a, b []string) bool {
	return (a == nil) == (b == nil) && slices.Equal(a, b)
}

func isVirtualProjectTreeID(id string) bool {
	return strings.HasPrefix(id, "\x00")
}

func isOpenableProjectTreeFile(id string, folder bool) bool {
	return !folder && id != "" && id != "." &&
		!strings.HasSuffix(id, string(filepath.Separator)) &&
		!isVirtualProjectTreeID(id)
}

func (t *projectTree) updateDeploymentTargetSelection(id string, modifiers core.Modifiers) {
	if !modifiers.Platform && !modifiers.Control {
		t.deploymentTargets.Set(nil)
		return
	}
	if isVirtualProjectTreeID(id) {
		return
	}
	targets := t.deploymentTargets.Get()
	if targets == nil {
		targets = []string{}
		selected := t.selected.Get()
		if selected != "" && selected != id && !strings.HasPrefix(selected, "\x00") {
			targets = append(targets, selected)
		}
	} else {
		targets = slices.Clone(targets)
	}
	if index := slices.Index(targets, id); index >= 0 {
		targets = slices.Delete(targets, index, index+1)
	} else {
		targets = append(targets, id)
	}
	t.deploymentTargets.Set(targets)
}

func newProjectTree(w *workbench, root *workspace.Folder, canonical string) *projectTree {
	ctx, cancel := context.WithCancel(w.workbenchContext())
	root.SetFileRules(w.fileTypes.Get()[root.Path])
	trusted, _ := w.projectTrust.Get().Decision(canonical)
	root.SetRestricted(!trusted)
	root.SetGoCache(w.goCache)
	root.SetGoSettings(w.goProjectSettings(root.Path))
	root.SetGitSettings(w.gitProjectSettings(root.Path).toolSettings())
	tree := &projectTree{w: w, root: root, canonical: canonical, trusted: core.NewSignal(w.cx, trusted), scratchDir: w.scratchDirectory(),
		editorLayout:     core.NewSignal(w.cx, (*editorLayout)(nil)),
		activeGroup:      core.NewSignal(w.cx, (*editorGroup)(nil)),
		runChooserAnchor: new(core.Ref),
		scopeContext:     core.NewSignalFunc(w.cx, workspace.ScopeContext{ProjectRoot: root.Path, Modules: []workspace.ScopeModule{{Name: filepath.Base(root.Path)}}, OwnFolders: []string{w.scratchDirectory()}}, nil),
		scopeView:        newProjectScopeView(w.cx),
		scratchFiles:     core.NewSignalFunc(w.cx, []base.TreeItem(nil), nil),
		dirs:             map[string]*workspace.Folder{".": root}, reads: make(map[string]uint64),
		prunedSeq:        make(map[string]uint64),
		subtreeCommitSeq: make(map[string]uint64),
		revision:         core.NewSignal(w.cx, 0), selected: core.NewSignal(w.cx, ""),
		deploymentTargets: core.NewSignalFunc(w.cx, []string(nil), deploymentTargetSelectionEqual),
		expanded:          core.NewSignalFunc(w.cx, []string{"."}, slices.Equal[[]string]), ctx: ctx, cancel: cancel,
		navigation: core.NewSignalFunc(w.cx, navigationHistory{}, nil), find: newFindDock(w.cx), usages: newFindDock(w.cx),
		documentation: core.NewSignalFunc(w.cx, newDocumentationHistory(), documentationHistoryEqual),
		docPopup:      core.NewSignal(w.cx, (*documentationPopup)(nil)),
		usagesPopup:   core.NewSignal(w.cx, (*usagesPopup)(nil)),
		hierarchy:     newGoHierarchies(w.cx),
		duplicates:    newProjectDuplicates(w.cx),
		structure:     &structureState{}, writing: make(map[string]chan struct{}), goService: core.NewSignal(w.cx, (*goSession)(nil)),
		goLastErr:       core.NewSignal(w.cx, ""),
		goSessionGen:    core.NewSignal(w.cx, uint64(0)),
		goReadyGen:      core.NewSignal(w.cx, uint64(0)),
		dartService:     core.NewSignal(w.cx, (*dartSession)(nil)),
		dotnetModel:     core.NewSignalFunc(w.cx, workspace.DotnetWorkspaceModel{}, nil),
		swiftModel:      core.NewSignalFunc(w.cx, workspace.SwiftWorkspaceModel{}, nil),
		goSDKVersion:    core.NewSignal(w.cx, strings.TrimPrefix(runtime.Version(), "go")),
		pythonSDK:       core.NewSignalFunc(w.cx, workspace.PythonInterpreter{}, pythonInterpreterEqual),
		externalDirs:    make(map[string]*workspace.Folder),
		externalDirsRev: core.NewSignal(w.cx, uint64(0)),
		jarEntries:      make(map[string][]string),
		problems:        newGoProblems(w.cx), terminals: newProjectTerminal(w.cx), pythonConsole: newProjectPythonConsole(w.cx), plots: newProjectPlots(w.cx), jupyter: newProjectJupyter(w.cx), docks: w.newProjectDocks(),
		executions: newProjectExecutions(w.cx), debug: newProjectDebug(w.cx), git: newProjectGit(w.cx, canonical, func() bool {
			return w.commitPreferences.Get().enabled(root.Path, commitIncludeChanges)
		}),
		svn:  newProjectSVN(w.cx, canonical),
		todo: newProjectTODO(w.cx, canonical), coverage: newCoverage(w.cx), notifications: newProjectNotifications(w.cx), remoteHost: newDeploymentRemoteHost(w.cx),
		remotePorts:     core.NewSignalFunc(w.cx, []remotePortEntry(nil), func(a, b []remotePortEntry) bool { return slices.Equal(a, b) }),
		remoteResources: newRemoteResourceMonitor(w.cx),
		localHistory:    workspace.NewLocalHistory(w.cx.DataDir(), canonical),
		goCache:         w.goCache,
		javaHierarchy:   workspace.NewJavaHierarchyIndex(),
		springIndex:     workspace.NewSpringIndex(),
		profiler:        newProjectProfiler(w.cx),
		services:        newProjectServices(w.cx),
		graphql:         newGraphQLWorkbench(w.cx),
		maven:           newMavenToolState(w.cx),
		gradle:          newGradleToolState(w.cx),
		depAnalyzer:     newProjectDependencyAnalyzers(w.cx),
		frameworks:      newProjectFrameworks(w.cx),
		cssVars:         core.NewSignalFunc(w.cx, map[string]workspace.CSSCustomProperty{}, nil),
		refactorUndo:    core.NewSignal(w.cx, (*refactorPlan)(nil)),
		recentChanges:   core.NewSignalFunc(w.cx, []navigationPlace(nil), nil),
		javaRunTargets:  core.NewSignalFunc(w.cx, []workspace.JavaRunTarget(nil), slices.Equal[[]workspace.JavaRunTarget]),
		jvmLayout:       core.NewSignalFunc(w.cx, workspace.JVMProjectLayout{}, workspace.JVMProjectLayout.Equal),
		jvmFiles:        make(map[string]jvmFileCacheEntry),
		jvmPending:      make(map[string]bool),
		jvmRev:          core.NewSignal(w.cx, 0)}
	runPrefs := w.effectiveRunPreferences(root.Path)
	tree.services.showNewConfigs.Set(!runPrefs.ServicesHideNewConfigs)
	tree.services.alwaysSelectActive.Set(runPrefs.ServicesAlwaysSelectActive)
	tree.lsp = newProjectLSP(w.cx, ctx, func(uri string, merged []lsp.Diagnostic) {
		w.handleLSPMergedDiagnostics(tree, uri, merged)
	})
	tree.lombok = newProjectLombokState(w.cx)
	if trusted {
		tree.tools, tree.stopTools = context.WithCancel(ctx)
	}
	w.refreshProjectCSSVars(tree)
	tree.jsDepsState = workspace.ReadJSDependencyState(root.Path)
	tree.git.useStagingArea = func() bool {
		return w.nonModalCommit(tree) && w.gitProjectSettings(root.Path).useStagingArea()
	}
	tree.git.combineStashShelf = core.NewMemo(w.cx, func() bool {
		return readGitPreference(w.gitProjectSettings(root.Path), gitCombineStashShelfField, false)
	})
	w.pruneLocalHistory(tree, w.historyLimit.Get())
	tree.refreshScopeContext()
	tree.refreshJVMLayout()
	return tree
}

func sameDirEntries(a, b []fs.DirEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name() != b[i].Name() || a[i].IsDir() != b[i].IsDir() || a[i].Type() != b[i].Type() {
			return false
		}
	}
	return true
}

func isLocalProjectDirPath(t *projectTree, name string) (string, bool) {
	if name == "" || name == externalLibrariesRootID || strings.HasPrefix(name, externalJarPrefix) ||
		name == scratchRootID || (t.scratchDir != "" && filepath.Clean(name) == t.scratchDir) ||
		isVirtualProjectTreeID(name) || (filepath.IsAbs(name) && t.externalLibraryRootFor(name) != "") {
		return "", false
	}
	clean := filepath.Clean(name)
	if clean != "." && !filepath.IsLocal(clean) {
		return "", false
	}
	return clean, true
}

const maxCompactPrefetchDepth = 16

type dirBatchResult struct {
	path       string
	id         uint64
	dir        *workspace.Folder
	err        error
	prefetched bool
}

func (t *projectTree) nextBatchReadSeq() uint64 {
	t.nextReadSeq++
	return t.nextReadSeq
}

func (t *projectTree) nextDirReadSeq(path string) uint64 {
	seq := t.nextBatchReadSeq()
	t.reads[path] = seq
	return seq
}

func (t *projectTree) minSeqForPath(path string) uint64 {
	if len(t.prunedSeq) == 0 {
		return 0
	}
	clean := filepath.ToSlash(filepath.Clean(path))
	if clean == "" || clean == "." {
		return 0
	}
	var maxSeq uint64
	for cur := clean; cur != "" && cur != "."; {
		if seq := t.prunedSeq[cur]; seq > maxSeq {
			maxSeq = seq
		}
		slash := strings.LastIndexByte(cur, '/')
		if slash <= 0 {
			break
		}
		cur = cur[:slash]
	}
	return maxSeq
}

func (t *projectTree) isStaleDirRead(path string, seq uint64) bool {
	if t.reads[path] != seq {
		return true
	}
	if minSeq := t.minSeqForPath(path); minSeq > 0 && seq <= minSeq {
		return true
	}
	return false
}

func (t *projectTree) isStalePrefetchDirRead(path string, seq uint64) bool {
	if existing := t.reads[path]; existing > seq {
		return true
	}
	if minSeq := t.minSeqForPath(path); minSeq > 0 && seq <= minSeq {
		return true
	}
	return false
}

func (t *projectTree) recordSubtreeCommit(dir string, seq uint64) {
	if seq == 0 {
		return
	}
	if t.subtreeCommitSeq == nil {
		t.subtreeCommitSeq = make(map[string]uint64)
	}
	clean := filepath.ToSlash(filepath.Clean(dir))
	if clean == "" {
		return
	}
	for cur := clean; ; {
		if seq > t.subtreeCommitSeq[cur] {
			t.subtreeCommitSeq[cur] = seq
		}
		if cur == "." {
			break
		}
		slash := strings.LastIndexByte(cur, '/')
		if slash <= 0 {
			cur = "."
		} else {
			cur = cur[:slash]
		}
	}
}

func (t *projectTree) hasNewerDescendantCommit(dir string, seq uint64) bool {
	if seq == 0 || len(t.subtreeCommitSeq) == 0 {
		return false
	}
	clean := filepath.ToSlash(filepath.Clean(dir))
	if clean == "" {
		return false
	}
	return t.subtreeCommitSeq[clean] > seq
}

func pathEqualsOrDescendant(candidate, dir string) bool {
	cleanCandidate := filepath.ToSlash(filepath.Clean(candidate))
	cleanDir := filepath.ToSlash(filepath.Clean(dir))
	if cleanDir == "" || cleanDir == "." {
		return false
	}
	return cleanCandidate == cleanDir || strings.HasPrefix(cleanCandidate, cleanDir+"/")
}

func (t *projectTree) pruneMissingDir(dir string, atSeq uint64) bool {
	clean := filepath.Clean(dir)
	if clean == "." || clean == "" {
		return false
	}
	pruneSeq := atSeq
	if pruneSeq == 0 {
		pruneSeq = t.nextBatchReadSeq()
	}
	if t.prunedSeq == nil {
		t.prunedSeq = make(map[string]uint64)
	}
	slashClean := filepath.ToSlash(clean)
	for key, existing := range t.prunedSeq {
		if existing <= pruneSeq && pathEqualsOrDescendant(key, slashClean) {
			delete(t.prunedSeq, key)
		}
	}
	if pruneSeq > t.prunedSeq[slashClean] {
		t.prunedSeq[slashClean] = pruneSeq
	}
	pruned := false
	for key := range t.dirs {
		if pathEqualsOrDescendant(key, clean) {
			delete(t.dirs, key)
			pruned = true
		}
	}
	t.expanded.Update(func(open []string) []string {
		next := slices.DeleteFunc(slices.Clone(open), func(id string) bool {
			return pathEqualsOrDescendant(id, clean)
		})
		if len(next) != len(open) {
			pruned = true
		}
		return next
	})
	return pruned
}

// applyDirBatchResults applies a batch of off-engine directory reads inside a
// single reactive batch and increments t.revision at most once. It returns
// whether any directory changed and whether the project root "." changed.
func (t *projectTree) applyDirBatchResults(results []dirBatchResult) (anyChanged, rootChanged bool) {
	if len(results) == 0 || t.w == nil || t.w.disposed || t.w.cx.Disposed() || t.w.project.Get() != t {
		return false, false
	}
	var javaPaths []string
	var firstErr error
	var failedPaths []string
	var refreshStaleParents []string
	layout := t.jvmLayout.GetUntracked()

	// Pass 1: prune missing directories first so their subtree watermarks in
	// t.prunedSeq immediately invalidate any sibling descendant reads from the
	// same or earlier batches before updating t.dirs or starting watches.
	for _, r := range results {
		if r.prefetched || t.isStaleDirRead(r.path, r.id) {
			continue
		}
		if r.err != nil && r.path != "." && errors.Is(r.err, fs.ErrNotExist) {
			if t.hasNewerDescendantCommit(r.path, r.id) {
				if !slices.Contains(refreshStaleParents, r.path) {
					refreshStaleParents = append(refreshStaleParents, r.path)
				}
				continue
			}
			if t.pruneMissingDir(r.path, r.id) {
				anyChanged = true
			}
		}
	}

	// Pass 2: apply remaining directory reads and errors.
	for _, r := range results {
		if r.prefetched {
			if t.isStalePrefetchDirRead(r.path, r.id) || r.err != nil || r.dir == nil {
				continue
			}
			prev := t.dirs[r.path]
			if prev != nil && sameDirEntries(prev.Entries, r.dir.Entries) {
				t.dirs[r.path] = r.dir
				t.recordSubtreeCommit(r.path, r.id)
				continue
			}
			if t.hasNewerDescendantCommit(r.path, r.id) {
				if !slices.Contains(refreshStaleParents, r.path) {
					refreshStaleParents = append(refreshStaleParents, r.path)
				}
				continue
			}
			t.dirs[r.path] = r.dir
			t.reads[r.path] = r.id
			t.recordSubtreeCommit(r.path, r.id)
			anyChanged = true
		} else {
			if t.isStaleDirRead(r.path, r.id) {
				continue
			}
			if r.err != nil {
				if r.path != "." && errors.Is(r.err, fs.ErrNotExist) {
					continue
				}
				if firstErr == nil {
					firstErr = r.err
				}
				failedPaths = append(failedPaths, r.path)
				anyChanged = true
				continue
			}
			prev := t.dirs[r.path]
			if prev != nil && sameDirEntries(prev.Entries, r.dir.Entries) {
				t.dirs[r.path] = r.dir
				t.recordSubtreeCommit(r.path, r.id)
				continue
			}
			if t.hasNewerDescendantCommit(r.path, r.id) {
				if !slices.Contains(refreshStaleParents, r.path) {
					refreshStaleParents = append(refreshStaleParents, r.path)
				}
				continue
			}
			t.dirs[r.path] = r.dir
			t.recordSubtreeCommit(r.path, r.id)
			anyChanged = true
			if r.path == "." {
				rootChanged = true
			}
		}
		if t.remote != nil {
			t.remote.startWatch(t, r.path)
		}
		if !t.isExcludedFolderOrInside(r.path, layout) {
			for _, entry := range r.dir.Entries {
				if !entry.IsDir() && strings.EqualFold(filepath.Ext(entry.Name()), ".java") {
					javaPaths = append(javaPaths, filepath.Join(r.path, entry.Name()))
				}
			}
		}
	}
	if firstErr != nil {
		t.w.reportFolderError(locales.OpenFailed(t.w.cx, t.w.reason(firstErr)))
		t.expanded.Update(func(open []string) []string {
			return slices.DeleteFunc(slices.Clone(open), func(id string) bool {
				return slices.Contains(failedPaths, filepath.Clean(id))
			})
		})
	}
	if len(refreshStaleParents) > 0 {
		t.readDirsBatch(refreshStaleParents)
	}
	if !anyChanged {
		return false, false
	}
	t.revision.Update(func(n int) int { return n + 1 })
	if rootChanged {
		t.refreshJVMLayout()
	}
	if len(javaPaths) > 0 {
		t.enqueueJavaClassification(javaPaths)
	}
	if selected := t.selected.Get(); selected != "" && !filepath.IsAbs(selected) {
		t.ref.RevealItem(selected)
	}
	return anyChanged, rootChanged
}

// cancelDeferredUnexpandedCheck cancels any pending low-priority post-focus
// unexpanded-subdirectory check for this project tree.
func (t *projectTree) cancelDeferredUnexpandedCheck() {
	if t != nil && t.deferredSyncCancel != nil {
		t.deferredSyncCancel()
		t.deferredSyncCancel = nil
	}
}

func (t *projectTree) snapshotCachedDirKeys() map[string]bool {
	cached := make(map[string]bool, len(t.dirs))
	for key := range t.dirs {
		cached[key] = true
	}
	return cached
}

// readCompactChildrenInBatch chases uncached single-directory compact chains
// inside the same off-engine batch pass so post-build/sync updates never fan
// out into per-directory t.read goroutines and redundant revision bumps.
func (t *projectTree) readCompactChildrenInBatch(
	startPath string,
	startDir *workspace.Folder,
	batchSeq uint64,
	remoteSeq uint64,
	layout workspace.JVMProjectLayout,
	protected map[string]bool,
	cachedDirs map[string]bool,
	listed map[string]bool,
) []dirBatchResult {
	var extra []dirBatchResult
	curPath := startPath
	curDir := startDir
	for depth := 0; depth < maxCompactPrefetchDepth; depth++ {
		if t.ctx.Err() != nil {
			return extra
		}
		child := t.compactChildDir(curPath, curDir, layout)
		if child == "" || cachedDirs[child] || listed[child] {
			break
		}
		listed[child] = true
		var err error
		if t.remote != nil {
			err = t.remote.loadDirectoryWithSeq(t.ctx, filepath.ToSlash(child), protected, remoteSeq)
		}
		var folder *workspace.Folder
		if err == nil {
			folder, err = t.root.List(child)
		}
		if err != nil {
			break
		}
		extra = append(extra, dirBatchResult{path: child, id: batchSeq, dir: folder, prefetched: true})
		curPath = child
		curDir = folder
	}
	return extra
}

// readDirsBatch reloads a set of local project directories off the engine
// goroutine while reserving a monotonic batch read sequence up front on the UI
// thread so any concurrent tree.read(dir) or subtree prune cleanly supersedes
// stale results.
func (t *projectTree) readDirsBatch(dirs []string) {
	if t == nil || len(dirs) == 0 || t.w == nil || t.w.disposed || t.w.cx.Disposed() || t.w.project.Get() != t {
		return
	}
	type pendingDir struct {
		path string
		id   uint64
	}
	pending := make([]pendingDir, 0, len(dirs))
	seen := make(map[string]bool, len(dirs))
	var batchSeq uint64
	for _, dir := range dirs {
		clean, ok := isLocalProjectDirPath(t, dir)
		if !ok || seen[clean] {
			continue
		}
		seen[clean] = true
		if batchSeq == 0 {
			batchSeq = t.nextBatchReadSeq()
		}
		t.reads[clean] = batchSeq
		pending = append(pending, pendingDir{path: clean, id: batchSeq})
	}
	if len(pending) == 0 {
		return
	}
	compactFolders := t.w.projectCompactFolders.Get()
	layout := t.jvmLayout.GetUntracked()
	var cachedDirs map[string]bool
	if compactFolders {
		cachedDirs = t.snapshotCachedDirKeys()
	}
	var protected map[string]bool
	var remoteSeq uint64
	if t.remote != nil {
		protected = t.remoteProtectedDocuments()
		remoteSeq = t.remote.nextSyncSeq()
	}
	go func() {
		results := make([]dirBatchResult, 0, len(pending))
		listed := make(map[string]bool, len(pending))
		for _, p := range pending {
			listed[p.path] = true
		}
		for _, p := range pending {
			if t.ctx.Err() != nil {
				return
			}
			var err error
			if t.remote != nil {
				err = t.remote.loadDirectoryWithSeq(t.ctx, filepath.ToSlash(p.path), protected, remoteSeq)
				if errors.Is(err, errStaleRemoteParentSync) {
					continue
				}
			}
			var folder *workspace.Folder
			if err == nil {
				folder, err = t.root.List(p.path)
			}
			results = append(results, dirBatchResult{path: p.path, id: p.id, dir: folder, err: err})
			if err == nil && compactFolders {
				results = append(results, t.readCompactChildrenInBatch(p.path, folder, batchSeq, remoteSeq, layout, protected, cachedDirs, listed)...)
			}
		}
		t.w.cx.Post(func() {
			if t.ctx.Err() != nil || t.w.disposed || t.w.cx.Disposed() || t.w.project.Get() != t {
				return
			}
			t.w.cx.Batch(func() {
				t.applyDirBatchResults(results)
			})
		})
	}()
}

// A directory read belongs to this project and path. Expanding another branch
// can run concurrently. A later read of the same path wins.
func (t *projectTree) read(path string) {
	t.readDir(path, false)
}

func (t *projectTree) readDir(path string, quietMissing bool) {
	if path == externalLibrariesRootID {
		t.readGoSDKVersion()
		return
	}
	if strings.HasPrefix(path, externalJarPrefix) {
		t.readExternalJar(strings.TrimPrefix(path, externalJarPrefix))
		return
	}
	if path == scratchRootID || t.scratchDir != "" && filepath.Clean(path) == t.scratchDir {
		t.readScratches()
		return
	}
	if isVirtualProjectTreeID(path) {
		return
	}
	if filepath.IsAbs(path) && t.externalLibraryRootFor(path) != "" {
		t.readExternalDir(path)
		return
	}
	path = filepath.Clean(path)
	protected := t.remoteProtectedDocuments()
	id := t.nextDirReadSeq(path)
	var remoteSeq uint64
	if t.remote != nil {
		remoteSeq = t.remote.nextSyncSeq()
	}
	go func() {
		if t.ctx.Err() != nil {
			return
		}
		var err error
		if t.remote != nil {
			err = t.remote.loadDirectoryWithSeq(t.ctx, filepath.ToSlash(path), protected, remoteSeq)
			if errors.Is(err, errStaleRemoteParentSync) {
				return
			}
		}
		var dir *workspace.Folder
		if err == nil {
			dir, err = t.root.List(path)
		}
		t.w.cx.Post(func() {
			if t.w.disposed || t.w.cx.Disposed() || t.w.project.Get() != t || t.isStaleDirRead(path, id) {
				return
			}
			if err != nil {
				if quietMissing && path != "." && errors.Is(err, fs.ErrNotExist) {
					if t.hasNewerDescendantCommit(path, id) {
						t.readDirsBatch([]string{path})
						return
					}
					if t.pruneMissingDir(path, id) {
						t.revision.Update(func(n int) int { return n + 1 })
					}
					return
				}
				t.w.reportFolderError(locales.OpenFailed(t.w.cx, t.w.reason(err)))
				t.expanded.Update(func(open []string) []string {
					return slices.DeleteFunc(slices.Clone(open), func(id string) bool { return filepath.Clean(id) == path })
				})
				return
			}
			if prev := t.dirs[path]; prev == nil || !sameDirEntries(prev.Entries, dir.Entries) {
				if t.hasNewerDescendantCommit(path, id) {
					t.readDirsBatch([]string{path})
					return
				}
			}
			t.dirs[path] = dir
			t.recordSubtreeCommit(path, id)
			t.revision.Update(func(n int) int { return n + 1 })
			if t.remote != nil {
				t.remote.startWatch(t, path)
			}
			t.prefetchCompactChild(path, dir)
			if path == "." {
				t.refreshJVMLayout()
			}
			if !t.isExcludedFolderOrInside(path, t.jvmLayout.GetUntracked()) {
				var javaPaths []string
				for _, entry := range dir.Entries {
					if !entry.IsDir() && strings.EqualFold(filepath.Ext(entry.Name()), ".java") {
						javaPaths = append(javaPaths, filepath.Join(path, entry.Name()))
					}
				}
				if len(javaPaths) > 0 {
					t.enqueueJavaClassification(javaPaths)
				}
			}
			if selected := t.selected.Get(); selected != "" && !filepath.IsAbs(selected) {
				t.ref.RevealItem(selected)
			}
		})
	}()
}

func (t *projectTree) remoteProtectedDocuments() map[string]bool {
	protected := make(map[string]bool)
	if t == nil || t.remote == nil {
		return protected
	}
	for _, buffer := range t.w.allTabs() {
		if buffer.disk == nil || !buffer.dirty.Get() {
			continue
		}
		name := buffer.disk.Path
		if !filepath.IsLocal(name) {
			continue
		}
		protected[filepath.ToSlash(filepath.Clean(name))] = true
	}
	t.remote.mu.Lock()
	t.remote.protected = protected
	t.remote.mu.Unlock()
	return protected
}

func (t *projectTree) readGoSDKVersion() {
	if t.tools == nil {
		return
	}
	t.sdkRequest++
	request := t.sdkRequest
	go func() {
		version, err := t.root.GoSDKVersion(t.tools)
		t.w.cx.Post(func() {
			if err != nil || t.w.project.Get() != t || t.sdkRequest != request || version == "" {
				return
			}
			t.goSDKVersion.Set(version)
		})
	}()
}

func (t *projectTree) compactChildDir(path string, dir *workspace.Folder, layout workspace.JVMProjectLayout) string {
	if dir == nil {
		return ""
	}
	if path != "." && (layout.IsCompactBoundary(path) || t.root.ExcludedPath(path)) {
		return ""
	}
	var onlyDirectory string
	visible := 0
	for _, entry := range dir.Entries {
		entryPath := filepath.Join(path, entry.Name())
		if t.root.HiddenInTree(entryPath) {
			continue
		}
		visible++
		if visible > 1 || !entry.IsDir() {
			return ""
		}
		onlyDirectory = entryPath
	}
	if visible == 1 && onlyDirectory != "" && !layout.IsCompactBoundary(onlyDirectory) && !t.root.ExcludedPath(onlyDirectory) {
		return onlyDirectory
	}
	return ""
}

func (t *projectTree) compactChildToPrefetch(path string, dir *workspace.Folder, layout workspace.JVMProjectLayout) string {
	if !t.w.projectCompactFolders.Get() {
		return ""
	}
	child := t.compactChildDir(path, dir, layout)
	if child == "" || t.dirs[child] != nil {
		return ""
	}
	return child
}

func (t *projectTree) prefetchCompactChild(path string, dir *workspace.Folder) {
	if child := t.compactChildToPrefetch(path, dir, t.jvmLayout.GetUntracked()); child != "" {
		t.readDirsBatch([]string{child})
	}
}

func (w *workbench) setProjectCompactFolders(enabled bool) {
	tree := w.project.Get()
	if tree != nil && !enabled {
		expanded := slices.Clone(tree.expanded.Get())
		for _, id := range expanded {
			path := filepath.Clean(id)
			if !filepath.IsLocal(path) || path == "." {
				continue
			}
			for parent := filepath.Dir(path); parent != "." && parent != ""; parent = filepath.Dir(parent) {
				key := parent + string(filepath.Separator)
				if !slices.Contains(expanded, key) {
					expanded = append(expanded, key)
				}
			}
		}
		tree.expanded.Set(expanded)
	}
	w.storeSetting(w.projectCompactFolders.Set(enabled))
	if tree != nil {
		if enabled {
			layout := tree.jvmLayout.GetUntracked()
			var compactChildren []string
			for path, dir := range tree.dirs {
				if child := tree.compactChildToPrefetch(path, dir, layout); child != "" {
					compactChildren = append(compactChildren, child)
				}
			}
			if len(compactChildren) > 0 {
				tree.readDirsBatch(compactChildren)
			}
		}
		tree.revision.Update(func(n int) int { return n + 1 })
	}
}

func (t *projectTree) revealDirectory(path string) {
	t.revealEntry(path, path+string(filepath.Separator))
}

func (t *projectTree) revealEntry(directory, id string) {
	t.revealEntryWithFocus(directory, id, true)
}

func (t *projectTree) revealEntryWithFocus(directory, id string, focus bool) {
	expansion := t.activeExpansion()
	scoped := expansion != t.expanded
	next := slices.Clone(expansion.Get())
	for dir := directory; dir != "."; dir = filepath.Dir(dir) {
		key := dir + string(filepath.Separator)
		if !slices.Contains(next, key) {
			next = append(next, key)
		}
		if !scoped {
			t.read(dir)
		}
	}
	if scoped {
		if !slices.Contains(next, ".") {
			next = append(next, ".")
		}
	} else {
		t.read(".")
	}
	expansion.Set(next)
	t.selected.Set(id)
	if focus {
		t.w.focusProject()
	}
	t.w.cx.Post(func() {
		if t.w.project.Get() == t {
			t.ref.RevealItem(id)
		}
	})
}

func (t *projectTree) revealActiveFile() {
	file := t.w.active.Get()
	if file == nil {
		return
	}
	path := file.path.Get()
	if filepath.IsAbs(path) {
		relative, err := filepath.Rel(t.root.Path, path)
		if err != nil {
			return
		}
		path = relative
	}
	if !filepath.IsLocal(path) || path == "." {
		return
	}
	t.revealEntry(filepath.Dir(path), path)
}

func (t *projectTree) expandSelected() {
	selected := t.selected.Get()
	if selected == "" || strings.HasPrefix(selected, "\x00") {
		return
	}
	path := strings.TrimSuffix(selected, string(filepath.Separator))
	if path == selected && selected != "." {
		path = filepath.Dir(selected)
	}
	if !filepath.IsLocal(path) {
		return
	}
	key := path
	if path != "." {
		key += string(filepath.Separator)
	}
	expansion := t.activeExpansion()
	expansion.Update(func(ids []string) []string {
		if slices.Contains(ids, key) {
			return ids
		}
		return append(slices.Clone(ids), key)
	})
	if expansion == t.expanded {
		t.read(path)
	}
}

func (t *projectTree) canExpandSelected() bool {
	selected := t.selected.Get()
	return selected != "" && !strings.HasPrefix(selected, "\x00") && !filepath.IsAbs(selected)
}

// A virtual child keeps unloaded and empty directories expandable. Its ID
// starts with NUL, which cannot occur in a filesystem path.
func (t *projectTree) children(path string, open map[string]bool, tr locales.Messages) []base.TreeItem {
	hint := base.TreeItem{ID: "\x00" + path, Disabled: true}
	dir := t.dirs[path]
	if !open[path] || dir == nil {
		hint.Label = tr.Loading()
		return []base.TreeItem{hint}
	}
	entries := slices.Clone(dir.Entries)
	if !t.w.projectFoldersFirst.Get() {
		slices.SortStableFunc(entries, func(a, b fs.DirEntry) int {
			return strings.Compare(strings.ToLower(a.Name()), strings.ToLower(b.Name()))
		})
	}
	layout := t.jvmLayout.Get()
	t.jvmRev.Get()
	items := make([]base.TreeItem, 0, len(entries))
	for _, entry := range entries {
		id := filepath.Join(path, entry.Name())
		if t.root.HiddenInTree(id) {
			continue
		}
		label := entry.Name()
		if !entry.IsDir() {
			label = t.projectTreeJavaDisplayName(id, label, layout)
		}
		chain := []string{id}
		effectivePath := id
		chainOpen := open[filepath.Clean(id)]
		if t.w.projectCompactFolders.Get() && entry.IsDir() {
			sep := "/"
			if layout.IsCompactPackageChain(id) {
				sep = "."
			}
			for {
				if layout.IsCompactBoundary(effectivePath) || t.root.ExcludedPath(effectivePath) {
					break
				}
				current := t.dirs[effectivePath]
				if current == nil {
					break
				}
				var onlyDirectory string
				visible := 0
				for _, child := range current.Entries {
					childPath := filepath.Join(effectivePath, child.Name())
					if t.root.HiddenInTree(childPath) {
						continue
					}
					visible++
					if visible > 1 || !child.IsDir() {
						onlyDirectory = ""
						break
					}
					onlyDirectory = childPath
				}
				if visible != 1 || onlyDirectory == "" || layout.IsCompactBoundary(onlyDirectory) || t.root.ExcludedPath(onlyDirectory) {
					break
				}
				effectivePath = onlyDirectory
				chain = append(chain, effectivePath)
				label += sep + filepath.Base(effectivePath)
				chainOpen = chainOpen || open[filepath.Clean(effectivePath)]
			}
		}
		itemID := effectivePath
		if entry.IsDir() {
			itemID += string(filepath.Separator)
		}
		item := base.TreeItem{ID: itemID, Label: label}
		if entry.IsDir() {
			// Tree actions receive only an ID. A trailing separator identifies
			// a directory even before its children have been loaded.
			if t.compactAliases == nil {
				t.compactAliases = make(map[string]string)
			}
			for _, path := range chain {
				t.compactAliases[filepath.Clean(path)] = itemID
			}
			childrenOpen := open
			if chainOpen && !open[filepath.Clean(effectivePath)] {
				childrenOpen = cloneExpandedMap(open)
				childrenOpen[filepath.Clean(effectivePath)] = true
			}
			item.Children = t.children(effectivePath, childrenOpen, tr)
		}
		items = append(items, item)
	}
	if len(items) == 0 {
		hint.Label = tr.EmptyFolder()
		return []base.TreeItem{hint}
	}
	return items
}

func cloneExpandedMap(open map[string]bool) map[string]bool {
	clone := make(map[string]bool, len(open)+1)
	for path, expanded := range open {
		clone[path] = expanded
	}
	return clone
}

func (t *projectTree) visibleExpanded() []string {
	ids := t.activeExpansion().Get()
	visible := make([]string, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if compacted, ok := t.compactAliases[filepath.Clean(id)]; ok {
			id = compacted
		}
		if !seen[id] {
			visible = append(visible, id)
			seen[id] = true
		}
	}
	return visible
}

func displayPath(path string) string {
	home, err := os.UserHomeDir()
	if err == nil && home != "" {
		if path == home {
			return "~"
		}
		if rest, ok := strings.CutPrefix(path, home+string(filepath.Separator)); ok {
			return "~/" + filepath.ToSlash(rest)
		}
	}
	return path
}

func projectTreeSpecialIcon(id string) icons.Name {
	switch id {
	case ".":
		return icons.Module
	case externalLibrariesRootID:
		return icons.Library
	case externalGoSDKID:
		return icons.Go
	case externalGoModulesID:
		return icons.GoMod
	case externalPythonSDKID:
		return icons.Python
	case externalJavaJDKID:
		return icons.Java
	case externalJavaDepsID:
		return icons.Library
	case scratchRootID:
		return icons.Scratches
	default:
		if strings.HasPrefix(id, externalJarPrefix) {
			return icons.Archive
		}
		return ""
	}
}

func projectTreeEntrySpecialIcon(id string, goModules []string) icons.Name {
	if icon := projectTreeSpecialIcon(id); icon != "" {
		return icon
	}
	if strings.HasPrefix(id, "\x00") {
		return ""
	}
	path := filepath.ToSlash(filepath.Clean(id))
	for _, module := range goModules {
		if filepath.ToSlash(filepath.Clean(module)) == path {
			return icons.SourceRoot
		}
	}
	return ""
}

func (t *projectTree) view(cx *core.Scope) core.Node {
	w := t.w
	t.watchScopeView(cx)
	gitColors := core.NewMemoFunc(cx, func() projectTreeGitColors {
		highlightDirty := w.gitConfirmationFor(t.root.Path).DirtyDirs == confirmationOn
		return gitProjectTreeColors(t.git.projectTreeStatus(), highlightDirty)
	}, projectTreeGitColors.equal)
	cx.Effect(func() {
		if w.pane.Get() == "project" {
			cx.OnKeyWith("shift+f6", core.KeyOptions{When: core.KeyAlways}, func() { w.runAction(renameEntryID) })
			cx.OnKeyWith("mod+d", core.KeyOptions{When: core.KeyNotEditing}, func() { w.runAction(compareWithID) })
			cx.OnKeyWith("delete", core.KeyOptions{When: core.KeyNotEditing}, func() { w.runAction(trashEntryID) })
		}
	})
	cx.Effect(func() {
		if !w.projectAlwaysSelectOpened.Get() || w.project.Get() != t {
			return
		}
		file := w.active.Get()
		if file == nil {
			return
		}
		path := file.path.Get()
		if filepath.IsAbs(path) {
			relative, err := filepath.Rel(t.root.Path, path)
			if err != nil {
				return
			}
			path = relative
		}
		if filepath.IsLocal(path) && path != "." {
			t.revealEntryWithFocus(filepath.Dir(path), path, false)
		}
	})
	rowHeight := func() core.Points {
		_, options := w.fileIconTheme()
		if height, ok := options.Number(icons.RowHeightOption); ok {
			return core.Points(height)
		}
		return w.metrics().row
	}
	openFolders := core.NewMemoFunc(cx, func() map[string]bool {
		_, options := w.fileIconTheme()
		if !options.Toggles[icons.HollowFoldersOption] {
			return nil
		}
		folders := make(map[string]bool)
		for _, tab := range w.projectTreeBuffers(t) {
			if tab.disk == nil || tab.disk.Folder().Path != t.root.Path {
				continue
			}
			for dir := filepath.Dir(tab.path.Get()); filepath.IsLocal(dir) && dir != "."; dir = filepath.Dir(dir) {
				folders[dir] = true
			}
		}
		return folders
	}, maps.Equal)
	return base.Tree{TestID: "folder-entries", Label: locales.Project(cx), Ref: &t.ref, Style: fill, EstimatedSize: regular.row,
		Items: func() []base.TreeItem {
			t.revision.Get()
			t.jvmLayout.Get()
			t.jvmRev.Get()
			w.fileTypes.Get()
			t.compactAliases = make(map[string]string)
			if scopeName := t.scopeView.name.Get(); scopeName != "" {
				if scopeName == dotnetSolutionViewID {
					if items := dotnetSolutionTreeItems(t.dotnetModel.Get()); len(items) != 0 {
						return items
					}
					return []base.TreeItem{{ID: "\x00scope", Label: locales.SettingsDotnetNoProjects(cx), Disabled: true}}
				}
				if pane, ok := w.pluginProjectViewPaneByScope(scopeName); ok {
					if items := convertPluginProjectNodes(pane.id, pane.items.Get()); len(items) != 0 {
						return items
					}
					return []base.TreeItem{{ID: "\x00scope", Label: locales.ProjectScopeEmpty(cx), Disabled: true}}
				}
				if items := t.scopeView.items.Get(); len(items) != 0 {
					return items
				}
				return []base.TreeItem{{ID: "\x00scope", Label: locales.ProjectScopeEmpty(cx), Disabled: true}}
			}
			open := make(map[string]bool)
			for _, key := range t.expanded.Get() {
				open[filepath.Clean(key)] = true
			}
			tr := locales.For(cx)
			items := []base.TreeItem{
				{ID: ".", Label: filepath.Base(t.root.Path), Children: t.children(".", open, tr)},
				externalLibrariesTree(tr, t.scopeContext.Get().GoModules, t.goSDKVersion.Get(), t, open),
			}
			if t.scratchDir != "" {
				items = append(items, t.scratchTree(tr))
			}
			return items
		},
		Expanded: t.visibleExpanded, OnExpandedChange: func(ids []string) { t.activeExpansion().Set(ids) },
		OnExpand: func(id string) {
			if scopeName := t.scopeView.name.Get(); scopeName == "" {
				t.read(id)
			} else {
				w.handlePluginProjectViewAction(t, scopeName, id, "expand")
			}
		},
		Selected: func() *string {
			s := t.selected.Get()
			if s == "" {
				return nil
			}
			if compacted, ok := t.compactAliases[filepath.Clean(s)]; ok {
				s = compacted
			}
			return &s
		},
		OnSelectedChange: func(id string) {
			t.selected.Set(id)
			if scopeName := t.scopeView.name.Get(); scopeName != "" {
				w.handlePluginProjectViewAction(t, scopeName, id, "select")
			}
		},
		OnAction: func(id string) {
			if scopeName := t.scopeView.name.Get(); scopeName != "" && w.handlePluginProjectViewAction(t, scopeName, id, "activate") {
				return
			}
			if isOpenableProjectTreeFile(id, false) {
				w.openFile(t.root, id, false)
			}
		},
		ListStyleFunc: func() core.Style { return core.Style{Padding: core.Symmetric(2, 0)} },
		ItemStyleFunc: func() core.Style {
			return core.Style{Height: core.Pt(rowHeight())}
		}, Row: func(cx *core.Scope, item base.TreeRow) core.Node {
			return t.row(cx, item, gitColors.Get, openFolders.Get)
		}}
}

func (t *projectTree) row(cx *core.Scope, r base.TreeRow, gitColors func() projectTreeGitColors, openFolders func() map[string]bool) core.Node {
	w := t.w
	// Only row contents take double presses. The disclosure can be used
	// separately and base.Tree owns the arrow keys and the accessibility row.
	return core.Dynamic(func(cx *core.Scope) core.Node {
		e := r.Entry()
		if e.ID == "" {
			return nil
		}
		if e.Disabled {
			return core.Text{Content: e.Label, Style: core.Style{FontSize: labelSize}, StyleFunc: func() core.Style {
				return core.Style{Padding: core.Edges{Left: core.Points(e.Depth)*w.treeIndent(16) + 18}, Color: role(cx, "textMuted")()}
			}}
		}
		var disclosure core.Node = core.View{Style: core.Style{Width: core.Pt(16)}}
		svg := func(dark bool, size core.Points) *core.SVG { return w.fileSVG(e.ID, dark, size) }
		tint := role(cx, "textMuted")
		if e.Folder {
			svg = func(dark bool, size core.Points) *core.SVG {
				return w.folderSVG(filepath.Base(e.ID), e.ID, r.Expanded(), openFolders()[filepath.Clean(e.ID)], dark, size)
			}
			tint = role(cx, "subtle")
			disclosure = base.Button{NoFocus: true, LabelFunc: func() string { return locales.ToggleFolder(cx) }, Expanded: r.Expanded,
				Style:   center.Merge(core.Style{Width: core.Pt(16), Height: core.Pt(20)}),
				OnPress: func(core.PressEvent) { r.TakeKeys(); t.selected.Set(e.ID); r.Toggle() },
				Children: []core.Node{icons.ViewOf(func() icons.Name {
					if r.Expanded() {
						return icons.ChevronDown
					}
					return icons.ChevronRight
				}, 12, role(cx, "secondary"))}}
		}
		w.fileTypes.Get()
		layout := t.jvmLayout.Get()
		t.jvmRev.Get()
		hasPluginFileIcon := !e.Folder && w.pluginFileIconOverrideSVG(e.ID, cx.Dark()) != nil
		specialIcon := projectTreeEntrySpecialIcon(e.ID, t.scopeContext.Get().GoModules)
		jvmIcon, dimJVMIcon := t.projectTreeJVMIcon(e.ID, e.Folder, layout)
		if jvmIcon == "" && specialIcon == "" && e.Folder && t.isExcludedFolderOrInside(e.ID, layout) {
			jvmIcon, dimJVMIcon = icons.ExcludeRoot, true
		}
		icon := w.pathIcon(cx, "project-entry-icon", svg, 16, true, tint)
		if !hasPluginFileIcon && jvmIcon != "" {
			iconStyle := core.Style{Width: core.Pt(16), Height: core.Pt(16), Position: core.Relative, FlexShrink: core.NoShrink}
			if dimJVMIcon {
				iconStyle.Opacity = core.Alpha(0.65)
			}
			iconChildren := []core.Node{icons.View(jvmIcon, 16, tint)}
			if !e.Folder && t.isJavaFileRunnable(e.ID, layout) {
				iconChildren = append(iconChildren, core.View{
					TestID:        "project-entry-runnable-mark",
					PointerEvents: core.PointerEventsNone,
					Style: core.Style{
						Position: core.Absolute,
						Top:      core.Pt(0),
						Left:     core.Pt(0),
						Width:    core.Pt(16),
						Height:   core.Pt(16),
					},
					Children: []core.Node{icons.View(icons.RunnableMark, 16, nil)},
				})
			}
			icon = core.View{TestID: "project-entry-icon", Style: iconStyle, Children: iconChildren}
		} else if !hasPluginFileIcon && specialIcon != "" {
			icon = icons.View(specialIcon, 16, nil)
		}
		rowSelected := func() bool {
			selected := t.selected.Get()
			if compacted, ok := t.compactAliases[filepath.Clean(selected)]; ok {
				selected = compacted
			}
			return selected == e.ID || slices.Contains(t.deploymentTargets.Get(), e.ID)
		}
		label := core.Text{Content: e.Label, MaxLines: 1, Style: core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, StyleFunc: func() core.Style {
			s := w.textStyle(bodySize)
			s.Color = role(cx, "strong")()
			if e.ID == "." || (e.Folder && t.isSubmoduleFolder(e.ID, layout)) {
				s.FontWeight = ui.Semibold
			}
			if !e.Folder && t.isJavaFileDeprecated(e.ID) {
				s.TextDecoration = core.TextDecorationLineThrough
			}
			if e.ID != "." {
				if color := gitColors().colorFor(e.ID, e.Folder); color != "" {
					s.Color = role(cx, color)()
				} else if t.isExcludedFolderOrInside(e.ID, layout) {
					s.Color = role(cx, "textMuted")()
				}
			}
			return s
		}}
		var name core.Node = label
		if e.ID == "." {
			rootPath := t.root.Path
			if t.remote != nil {
				rootPath = t.remote.remotePath
			}
			label.Style = core.Style{MaxWidth: core.Pct(65)}
			name = core.View{Style: row.Merge(fill).Merge(core.Style{Gap: 4}), Tooltip: core.Text{Content: rootPath},
				Children: []core.Node{label, w.projectGitBranchStatus(cx, t), core.Show{When: w.projectShowRootPaths.Get, Then: func(cx *core.Scope) core.Node {
					return core.Text{Content: displayPath(rootPath), TestID: "project-root-path", MaxLines: 1,
						Style: core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Color: core.ColorTextMuted}}
				}}}}
		}
		content := core.View{TestID: "project-entry-content", Style: row.Merge(core.Style{Height: core.Pct(100), Gap: 4, Overflow: core.Hidden, CornerRadius: 4, Margin: core.Symmetric(0, w.metrics().gap)}), StyleFunc: func() core.Style {
			p := cx.Palette()
			chosen := p.Colors["inactiveRow"]
			if w.pane.Get() == "project" {
				chosen = p.Selection
			}
			look := core.Style{Padding: core.Edges{Left: core.Points(e.Depth)*w.treeIndent(16) + 2, Right: 4},
				Hover: &core.Style{Background: p.Colors["treeHover"]}}
			if rowSelected() {
				look.Background = chosen
				look.Hover = &core.Style{Background: chosen}
			}
			return look
		},
			OnContextMenu: func(event core.ContextMenuEvent) {
				if strings.HasPrefix(e.ID, "\x00") || t.externalLibraryRootFor(e.ID) != "" {
					return
				}
				t.selected.Set(e.ID)
				showPopupMenu(cx, w.projectEntryMenu(locales.For(cx), t, e.ID, !e.Folder && e.ID != "."), event.PagePosition, nil)
			},
			OnPress: func(event core.PressEvent) {
				t.updateDeploymentTargetSelection(e.ID, event.Modifiers)
				t.selected.Set(e.ID)
				r.TakeKeys()
				if event.Clicks == 2 {
					if e.Folder {
						r.Toggle()
					} else if isOpenableProjectTreeFile(e.ID, e.Folder) {
						w.openFile(t.root, e.ID, false)
					}
				} else if event.Clicks == 1 && isOpenableProjectTreeFile(e.ID, e.Folder) && w.previewTabsEnabled() &&
					!event.Modifiers.Shift && !event.Modifiers.Platform && !event.Modifiers.Control && !event.Modifiers.Alt {
					w.openFile(t.root, e.ID, true)
				}
			}, NoFocus: true, Children: []core.Node{disclosure, icon, name}}
		return core.View{TestID: "project-entry-color", Style: core.Style{Height: core.Pct(100)}, StyleFunc: func() core.Style {
			if e.ID == "." || strings.HasPrefix(e.ID, "\x00") {
				return core.Style{}
			}
			absolute := e.ID
			if !filepath.IsAbs(absolute) {
				absolute = filepath.Join(t.root.Path, absolute)
			}
			return core.Style{Background: w.fileColor(cx, t, absolute, e.Folder, false).Faded(.09)}
		}, Children: []core.Node{content}}
	})
}

type projectTreeGitColors struct {
	direct   map[string]string
	folders  map[string]string
	subtrees map[string]string
}

func (c projectTreeGitColors) equal(other projectTreeGitColors) bool {
	return maps.Equal(c.direct, other.direct) &&
		maps.Equal(c.folders, other.folders) &&
		maps.Equal(c.subtrees, other.subtrees)
}

func gitStatusColorRank(color string) int {
	switch color {
	case "vcsConflict":
		return 1
	case "vcsModified":
		return 2
	case "vcsAdded":
		return 3
	case "vcsDeleted":
		return 4
	case "vcsUntracked":
		return 5
	case "vcsIgnored":
		return 6
	default:
		return 0
	}
}

func setHigherPriorityVCSColor(dest *map[string]string, key, color string) {
	rank := gitStatusColorRank(color)
	if rank == 0 {
		return
	}
	if *dest == nil {
		*dest = make(map[string]string)
	}
	if existing := (*dest)[key]; existing != "" && gitStatusColorRank(existing) <= rank {
		return
	}
	(*dest)[key] = color
}

func (c projectTreeGitColors) colorFor(id string, folder bool) string {
	if id == "" || isVirtualProjectTreeID(id) {
		return ""
	}
	clean := filepath.Clean(id)
	if clean == "." || filepath.IsAbs(clean) || !filepath.IsLocal(clean) {
		return ""
	}
	direct := c.direct[clean]
	if folder {
		propagated := c.folders[clean]
		if direct != "" {
			if propagated != "" && gitStatusColorRank(propagated) < gitStatusColorRank(direct) {
				return propagated
			}
			return direct
		}
		if propagated != "" {
			return propagated
		}
	} else if direct != "" {
		return direct
	}
	if len(c.subtrees) > 0 {
		for dir := filepath.Dir(clean); dir != "." && filepath.IsLocal(dir); dir = filepath.Dir(dir) {
			if color := c.subtrees[dir]; color != "" {
				return color
			}
		}
	}
	return ""
}

func gitProjectTreeColors(status *workspace.GitStatus, highlightDirtyDirs bool) projectTreeGitColors {
	if status == nil {
		return projectTreeGitColors{}
	}
	var out projectTreeGitColors
	for _, raw := range status.Ignored {
		isSubtree := strings.HasSuffix(raw, "/")
		trimmed := strings.TrimSuffix(raw, "/")
		clean := filepath.Clean(filepath.FromSlash(trimmed))
		if clean == "" || clean == "." || !filepath.IsLocal(clean) {
			continue
		}
		setHigherPriorityVCSColor(&out.direct, clean, "vcsIgnored")
		if isSubtree {
			setHigherPriorityVCSColor(&out.subtrees, clean, "vcsIgnored")
		}
	}
	for _, change := range status.Changes {
		color := gitChangeStatusColor(change)
		if color == "" {
			continue
		}
		isSubtree := strings.HasSuffix(change.Path, "/")
		clean := filepath.Clean(filepath.FromSlash(strings.TrimSuffix(change.Path, "/")))
		if clean == "" || clean == "." || !filepath.IsLocal(clean) {
			continue
		}
		setHigherPriorityVCSColor(&out.direct, clean, color)
		if isSubtree {
			setHigherPriorityVCSColor(&out.subtrees, clean, color)
		}
		if highlightDirtyDirs {
			for dir := filepath.Dir(clean); dir != "." && filepath.IsLocal(dir); dir = filepath.Dir(dir) {
				setHigherPriorityVCSColor(&out.folders, dir, color)
			}
		}
	}
	return out
}

func gitChangeStatusColor(change workspace.GitChange) string {
	switch {
	case change.Conflicted():
		return "vcsConflict"
	case change.Untracked():
		return "vcsUntracked"
	case change.Index == 'A':
		if change.Worktree == 'D' {
			return ""
		}
		return "vcsAdded"
	case change.Worktree == 'D' || change.Index == 'D':
		return "vcsDeleted"
	case change.Index != ' ' || change.Worktree != ' ':
		return "vcsModified"
	default:
		return ""
	}
}

func gitStatusFileColor(status *workspace.GitStatus, root, path string) string {
	if status == nil {
		return ""
	}
	if filepath.IsAbs(path) {
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return ""
		}
		path = relative
	}
	if !filepath.IsLocal(path) || path == "." {
		return ""
	}
	return gitProjectTreeColors(status, false).colorFor(filepath.FromSlash(path), false)
}
