package workbench

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	dapclient "github.com/nativeidea-dev/nativeidea/internal/dap"
	"github.com/nativeidea-dev/nativeidea/internal/filetypes"
	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

const (
	defaultAutoToolSyncDebounce      = 350 * time.Millisecond
	defaultAutoToolSyncWatchInterval = 2 * time.Second
	autoToolSyncMaxScanDepth         = 4
	autoToolSyncMaxScanEntries       = 2048
	autoToolSyncMaxConcurrency       = 3
)

// activeToolSessionTracker tracks in-use LSP and DAP tool IDs across active
// sessions in a thread-safe manner so background upgrades never disrupt
// running sessions and never read NSGo signals off the engine goroutine.
type activeToolSessionTracker struct {
	mu     sync.Mutex
	counts map[string]int
}

func newActiveToolSessionTracker() *activeToolSessionTracker {
	return &activeToolSessionTracker{
		counts: make(map[string]int),
	}
}

func (t *activeToolSessionTracker) acquire(toolIDs ...string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.counts == nil {
		t.counts = make(map[string]int)
	}
	for _, id := range toolIDs {
		id = strings.TrimSpace(id)
		if id != "" {
			t.counts[id]++
		}
	}
}

func (t *activeToolSessionTracker) release(toolIDs ...string) []string {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var becameIdle []string
	for _, id := range toolIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if n := t.counts[id]; n <= 1 {
			delete(t.counts, id)
			if n > 0 {
				becameIdle = append(becameIdle, id)
			}
		} else {
			t.counts[id] = n - 1
		}
	}
	return becameIdle
}

func (t *activeToolSessionTracker) isActive(toolID string) bool {
	if t == nil || strings.TrimSpace(toolID) == "" {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.counts[strings.TrimSpace(toolID)] > 0
}

func (w *workbench) ensureActiveToolTracker() *activeToolSessionTracker {
	if w.activeToolSessions == nil {
		w.activeToolSessions = newActiveToolSessionTracker()
	}
	return w.activeToolSessions
}

func (w *workbench) isToolActive(toolID string) bool {
	toolID = strings.TrimSpace(toolID)
	if toolID == "" {
		return false
	}
	if w.activeToolSessions != nil && w.activeToolSessions.isActive(toolID) {
		return true
	}
	// Also inspect thread-safe LSP routers for any live running/starting session.
	w.activeRoutersMu.RLock()
	defer w.activeRoutersMu.RUnlock()
	for router := range w.activeRouters {
		if router == nil {
			continue
		}
		for _, sess := range router.Sessions() {
			st, _ := sess.State()
			if st != lsp.StateRunning && st != lsp.StateStarting {
				continue
			}
			spec := sess.Spec()
			sessToolID := spec.ToolID
			if sessToolID == "" {
				sessToolID = spec.ID
			}
			if sessToolID == toolID {
				return true
			}
			// jdtls loads java-debug as an OSGi bundle JAR at startup.
			if toolID == "java-debug" && spec.ID == "jdtls" {
				return true
			}
		}
	}
	return false
}

func (w *workbench) registerActiveRouter(router *lsp.Router) {
	if w == nil || router == nil {
		return
	}
	w.activeRoutersMu.Lock()
	if w.activeRouters == nil {
		w.activeRouters = make(map[*lsp.Router]struct{})
	}
	w.activeRouters[router] = struct{}{}
	w.activeRoutersMu.Unlock()
}

func (w *workbench) unregisterActiveRouter(router *lsp.Router) {
	if w == nil || router == nil {
		return
	}
	w.activeRoutersMu.Lock()
	delete(w.activeRouters, router)
	w.activeRoutersMu.Unlock()
}

func (w *workbench) debugSessionToolIDs(session *goDebugSession) []string {
	if session == nil {
		return nil
	}
	var ids []string
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if session.adapterID != "" {
		if spec, ok := w.debugAdapterRegistry().ByID(session.adapterID); ok {
			for _, id := range spec.AllToolIDs() {
				add(id)
			}
		} else {
			add(session.adapterID)
		}
	}
	if session.isJavaScript {
		add("js-debug")
	} else if isPythonConfig(session.config) {
		add("debugpy")
	} else if len(ids) == 0 {
		add("dlv")
	}
	return ids
}

func (w *workbench) trackActiveDebugSession(session *goDebugSession) {
	if w == nil || session == nil {
		return
	}
	toolIDs := w.debugSessionToolIDs(session)
	if len(toolIDs) == 0 {
		return
	}
	tracker := w.ensureActiveToolTracker()
	tracker.acquire(toolIDs...)
	prev := session.onFinished
	session.onFinished = func() {
		if prev != nil {
			prev()
		}
		becameIdle := tracker.release(toolIDs...)
		if len(becameIdle) > 0 {
			w.tryActivatePendingToolsAsync(becameIdle...)
		}
	}
}

func (w *workbench) tryActivatePendingTool(toolID string) bool {
	if w == nil || strings.TrimSpace(toolID) == "" {
		return false
	}
	if w.isToolActive(toolID) {
		return false
	}
	mgr := w.toolchainManager()
	if !mgr.HasPendingActivation(toolID) {
		return false
	}
	if _, err := mgr.ActivatePending(toolID); err != nil {
		return false
	}
	return true
}

func (w *workbench) tryActivatePendingToolsAsync(toolIDs ...string) {
	if w == nil || w.disposed {
		return
	}
	ids := slices.Clone(toolIDs)
	go func() {
		mgr := w.toolchainManager()
		if len(ids) == 0 {
			ids = mgr.PendingToolIDs()
		}
		if len(ids) == 0 {
			return
		}
		var activatedLSP, activatedDAP bool
		for _, id := range ids {
			if w.isToolActive(id) {
				continue
			}
			if !mgr.HasPendingActivation(id) {
				continue
			}
			if _, err := mgr.ActivatePending(id); err == nil {
				if isManagedDebuggerID(id) {
					activatedDAP = true
				} else {
					activatedLSP = true
				}
			}
		}
		if !activatedLSP && !activatedDAP {
			return
		}
		if w.cx != nil {
			w.cx.Post(func() {
				if w.disposed || w.cx.Disposed() {
					return
				}
				w.invalidateLanguageToolsCache()
				w.lspResolveCache = nil
				if activatedLSP && w.lspRevision != nil {
					w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
				}
				if activatedDAP && w.debuggerRevision != nil {
					w.debuggerRevision.Update(func(n uint64) uint64 { return n + 1 })
				}
			})
		}
	}()
}

// projectToolSyncReport summarizes a completed background sync pass for a project.
type projectToolSyncReport struct {
	ProjectRoot string
	Languages   []string
	Results     []toolchain.SyncToolResult
}

type projectToolSync struct {
	mu              sync.Mutex
	debounceTimer   *time.Timer
	cancelRun       context.CancelFunc
	runSeq          uint64
	lastFingerprint string
}

func (s *projectToolSync) stop() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.debounceTimer != nil {
		s.debounceTimer.Stop()
		s.debounceTimer = nil
	}
	if s.cancelRun != nil {
		s.cancelRun()
		s.cancelRun = nil
	}
	s.runSeq++
	s.mu.Unlock()
}

// projectToolSyncSnapshot is an immutable UI-thread snapshot of all preferences
// and settings needed to plan and execute background LSP + DAP synchronization
// without touching reactive signals off the NSGo engine goroutine.
type projectToolSyncSnapshot struct {
	projectRoot      string
	openFiles        []string
	openLanguages    []string
	fileTypes        filetypes.Settings
	lspGlobal        languageServersGlobalPreferences
	lspProject       languageServersProjectPreferences
	bridgeInputs     lspBridgeInputs
	debuggerSettings debuggerGeneralSettings
	cppPrefs         workspace.CppSettings
	dartPrefs        workspace.FlutterDartSettings
	swiftPrefs       workspace.SwiftSettings
	rubyPrefs        workspace.RubySettings
	dapSpecs         []dapclient.AdapterSpec
	managedToolsDir  string
}

func (w *workbench) autoToolSyncAllowed() bool {
	if w == nil {
		return false
	}
	if !testing.Testing() {
		return true
	}
	return w.autoToolSyncForTest
}

func (w *workbench) autoToolSyncDebounceDuration() time.Duration {
	if w != nil && w.autoToolSyncDebounce > 0 {
		return w.autoToolSyncDebounce
	}
	return defaultAutoToolSyncDebounce
}

func (w *workbench) autoToolSyncWatchIntervalDuration() time.Duration {
	if w != nil && w.autoToolSyncWatchInterval > 0 {
		return w.autoToolSyncWatchInterval
	}
	return defaultAutoToolSyncWatchInterval
}

func (w *workbench) captureProjectToolSyncSnapshot(tree *projectTree) projectToolSyncSnapshot {
	root := tree.root.Path
	mgr := w.toolchainManager()
	toolsDir := mgr.ToolsDir()

	var openFiles []string
	openLangSet := make(map[string]struct{})
	for _, tab := range w.projectTreeBuffers(tree) {
		if p := tab.path.GetUntracked(); p != "" {
			openFiles = append(openFiles, p)
		}
		if ft := strings.TrimSpace(tab.fileType); ft != "" {
			openLangSet[strings.ToLower(ft)] = struct{}{}
		}
	}
	openLangs := make([]string, 0, len(openLangSet))
	for lang := range openLangSet {
		openLangs = append(openLangs, lang)
	}
	sort.Strings(openLangs)

	return projectToolSyncSnapshot{
		projectRoot:      root,
		openFiles:        openFiles,
		openLanguages:    openLangs,
		fileTypes:        w.fileTypes.Get()[root],
		lspGlobal:        normalizeLSPGlobalPreferencesForToolsDir(w.lspPreferences.Get(), toolsDir),
		lspProject:       normalizeLSPProjectPreferencesForToolsDir(w.lspProjectPreferences.Get()[root], toolsDir),
		bridgeInputs:     w.snapshotLSPBridgeInputs(root),
		debuggerSettings: cloneDebuggerGeneralSettingsForToolsDir(w.debuggerGeneral.Get(), toolsDir),
		cppPrefs:         w.effectiveCppSettings(root),
		dartPrefs:        w.effectiveFlutterDartPreferences(root),
		swiftPrefs:       w.effectiveSwiftSettings(root),
		rubyPrefs:        w.effectiveRubyPreferences(root),
		dapSpecs:         w.debugAdapterRegistry().Specs(),
		managedToolsDir:  toolsDir,
	}
}

// watchProjectToolsSync attaches background LSP & DAP auto-provisioning and
// upgrade watchers for tree. It triggers asynchronously on project open,
// project trust grant, tree/manifest revisions, open tab changes, preference
// updates, and external manifest/source file changes on disk without ever
// blocking project opening or UI rendering.
func (w *workbench) watchProjectToolsSync(cx *core.Scope, tree *projectTree) {
	if tree == nil || tree.root == nil || tree.remote != nil {
		return
	}
	if tree.toolSync == nil {
		tree.toolSync = &projectToolSync{}
	}
	if tree.lsp != nil && tree.lsp.router != nil {
		w.registerActiveRouter(tree.lsp.router)
		cx.Cleanup(func() {
			w.unregisterActiveRouter(tree.lsp.router)
		})
	}
	cx.Cleanup(func() {
		tree.toolSync.stop()
	})

	// Reactive trigger: project open, trust change, project tree revision,
	// open tabs, and LSP/debugger preferences.
	cx.Effect(func() {
		if w.project.Get() != tree {
			return
		}
		trusted := tree.trusted.Get()
		_ = tree.revision.Get()
		_ = w.lspPreferences.Get()
		_ = w.lspProjectPreferences.Get()
		_ = w.debuggerGeneral.Get()
		for _, tab := range w.projectTreeBuffers(tree) {
			_ = tab.path.Get()
		}

		if !trusted || tree.tools == nil {
			tree.toolSync.stop()
			return
		}
		if !w.autoToolSyncAllowed() {
			return
		}
		snap := w.captureProjectToolSyncSnapshot(tree)
		w.scheduleProjectToolSync(tree, snap, false)
	})

	// Lightweight background watcher for external manifest/source file additions
	// or edits on disk (e.g. Cargo.toml, pyproject.toml, go.mod, pom.xml).
	watchCtx, cancelWatch := context.WithCancel(cx.Context())
	cx.Cleanup(cancelWatch)
	interval := w.autoToolSyncWatchIntervalDuration()

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		var lastFP string
		for {
			select {
			case <-watchCtx.Done():
				return
			case <-ticker.C:
			}
			if !w.autoToolSyncAllowed() {
				continue
			}
			// Only scan while project is trusted (tree.lsp.trusted is atomic).
			if tree.lsp == nil || !tree.lsp.trusted.Load() {
				lastFP = ""
				continue
			}
			_, fp := detectProjectLanguagesAndFingerprint(watchCtx, tree.root.Path, nil, nil, filetypes.Settings{})
			if fp == "" {
				continue
			}
			if lastFP == "" {
				lastFP = fp
				continue
			}
			if fp != lastFP {
				lastFP = fp
				cx.Post(func() {
					if cx.Disposed() || w.disposed || w.project.Get() != tree || !tree.trusted.Get() || tree.tools == nil {
						return
					}
					snap := w.captureProjectToolSyncSnapshot(tree)
					w.scheduleProjectToolSync(tree, snap, false)
				})
			}
		}
	}()
}

// triggerProjectToolSyncNow schedules an immediate debounced sync for tree
// (used by tests and explicit project resyncs).
func (w *workbench) triggerProjectToolSyncNow(tree *projectTree, force bool) {
	if w == nil || tree == nil || tree.root == nil || !tree.trusted.Get() || tree.tools == nil {
		return
	}
	if !w.autoToolSyncAllowed() {
		return
	}
	if tree.toolSync == nil {
		tree.toolSync = &projectToolSync{}
	}
	snap := w.captureProjectToolSyncSnapshot(tree)
	w.scheduleProjectToolSync(tree, snap, force)
}

func (w *workbench) scheduleProjectToolSync(tree *projectTree, snap projectToolSyncSnapshot, force bool) {
	if tree == nil || tree.toolSync == nil || tree.tools == nil {
		return
	}
	ts := tree.toolSync
	parentCtx := tree.tools
	debounce := w.autoToolSyncDebounceDuration()

	ts.mu.Lock()
	if ts.debounceTimer != nil {
		ts.debounceTimer.Stop()
	}
	ts.runSeq++
	seq := ts.runSeq
	ts.debounceTimer = time.AfterFunc(debounce, func() {
		if parentCtx.Err() != nil {
			return
		}
		ts.mu.Lock()
		if ts.runSeq != seq {
			ts.mu.Unlock()
			return
		}
		if ts.cancelRun != nil {
			ts.cancelRun()
		}
		runCtx, cancel := context.WithCancel(parentCtx)
		ts.cancelRun = cancel
		ts.mu.Unlock()

		go func() {
			defer cancel()
			w.runProjectToolSync(runCtx, tree, seq, snap, force)
		}()
	})
	ts.mu.Unlock()
}

func (w *workbench) runProjectToolSync(ctx context.Context, tree *projectTree, seq uint64, snap projectToolSyncSnapshot, force bool) {
	if ctx.Err() != nil {
		return
	}
	// Defense-in-depth trust check: never sync tools for untrusted projects.
	if tree.lsp != nil && !tree.lsp.trusted.Load() {
		return
	}

	languages, fp := detectProjectLanguagesAndFingerprint(ctx, snap.projectRoot, snap.openFiles, snap.openLanguages, snap.fileTypes)
	if ctx.Err() != nil {
		return
	}

	mgr := w.toolchainManager()
	plan := planProjectToolSync(mgr, snap, languages, force)
	if ctx.Err() != nil {
		return
	}

	// Build a combined fingerprint including detected languages, marker metadata,
	// and planned tool IDs + policy settings so unchanged rescans avoid noise.
	fullFP := fp + "|" + plan.policyFingerprint
	ts := tree.toolSync
	ts.mu.Lock()
	if ts.runSeq != seq {
		ts.mu.Unlock()
		return
	}
	ts.lastFingerprint = fullFP
	ts.mu.Unlock()

	if len(plan.requests) == 0 {
		if cb := w.autoToolSyncOnDone; cb != nil {
			cb(projectToolSyncReport{ProjectRoot: snap.projectRoot, Languages: languages})
		}
		return
	}

	results := make([]toolchain.SyncToolResult, len(plan.requests))
	sem := make(chan struct{}, autoToolSyncMaxConcurrency)
	var wg sync.WaitGroup
	for i, planned := range plan.requests {
		if ctx.Err() != nil {
			break
		}
		req := planned.req
		req.IsActive = w.isToolActive
		wg.Add(1)
		go func(idx int, r toolchain.SyncToolRequest) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				results[idx] = toolchain.SyncToolResult{ToolID: r.ToolID, Action: toolchain.SyncFailed, Err: ctx.Err()}
				return
			}
			if tree.lsp != nil && !tree.lsp.trusted.Load() {
				results[idx] = toolchain.SyncToolResult{ToolID: r.ToolID, Action: toolchain.SyncFailed, Err: lsp.ErrUntrustedProject}
				return
			}
			results[idx] = mgr.SyncTool(ctx, r)
		}(i, req)
	}
	wg.Wait()

	if ctx.Err() != nil {
		return
	}

	var changedLSP, changedDAP bool
	var installedLSPIDs []string
	for i, res := range results {
		kind := plan.requests[i].kind
		switch res.Action {
		case toolchain.SyncInstalled, toolchain.SyncUpgraded:
			if kind == toolKindDebugger {
				changedDAP = true
			} else {
				changedLSP = true
				installedLSPIDs = append(installedLSPIDs, plan.requests[i].serverID)
			}
			if kind == toolKindLSP && tree.lsp != nil && plan.requests[i].serverID != "" {
				tree.lsp.appendLog(plan.requests[i].serverID, fmt.Sprintf("auto-sync %s %s", res.Action, res.State.ActiveVersion))
			}
		case toolchain.SyncStaged:
			if kind == toolKindLSP && tree.lsp != nil && plan.requests[i].serverID != "" {
				tree.lsp.appendLog(plan.requests[i].serverID, fmt.Sprintf("staged update %s (will activate when session is idle)", res.State.PendingVersion))
			}
		case toolchain.SyncFailed:
			if kind == toolKindLSP && tree.lsp != nil && plan.requests[i].serverID != "" && res.Err != nil {
				tree.lsp.appendLog(plan.requests[i].serverID, "auto-sync deferred: "+res.Err.Error())
			}
		}
	}

	if (changedLSP || changedDAP) && w.cx != nil {
		w.cx.Post(func() {
			if w.disposed || w.cx.Disposed() {
				return
			}
			w.invalidateLanguageToolsCache()
			w.lspResolveCache = nil
			if changedLSP && w.lspRevision != nil {
				for _, sid := range installedLSPIDs {
					if tree.lsp != nil && sid != "" {
						delete(tree.lsp.promptedMissing, sid)
					}
				}
				w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
			}
			if changedDAP && w.debuggerRevision != nil {
				w.debuggerRevision.Update(func(n uint64) uint64 { return n + 1 })
			}
		})
	}

	if cb := w.autoToolSyncOnDone; cb != nil {
		cb(projectToolSyncReport{
			ProjectRoot: snap.projectRoot,
			Languages:   languages,
			Results:     results,
		})
	}
}

type plannedToolSync struct {
	kind     languageToolKind
	serverID string
	req      toolchain.SyncToolRequest
}

type projectToolSyncPlan struct {
	requests          []plannedToolSync
	policyFingerprint string
}

func planProjectToolSync(mgr *toolchain.Manager, snap projectToolSyncSnapshot, languages []string, force bool) projectToolSyncPlan {
	if len(languages) == 0 {
		return projectToolSyncPlan{}
	}
	var (
		out      []plannedToolSync
		seenTool = make(map[string]bool)
		fpParts  []string
	)

	// Build LSP catalog with built-ins + user custom servers so if a user has
	// configured a custom primary server for a language, SelectServers selects
	// it and we respect it without downloading a competing built-in server.
	catalog := make([]lsp.ServerSpec, len(defaultLSPCatalog), len(defaultLSPCatalog)+len(snap.lspGlobal.CustomServers))
	copy(catalog, defaultLSPCatalog)
	for _, cs := range snap.lspGlobal.CustomServers {
		norm := cs.Normalize()
		norm.Custom = true
		catalog = append(catalog, norm)
	}

	resolveForLSP := func(spec lsp.ServerSpec, opts toolchain.ResolveOptions) toolchain.Resolution {
		toolSpec, ok := toolchain.LookupSpec(spec.ToolID)
		if !ok {
			id := spec.ToolID
			if id == "" {
				id = spec.ID
			}
			bin := spec.Command
			if bin != "" {
				bin = filepath.Base(bin)
			}
			toolSpec = toolchain.ToolSpec{ID: id, Name: spec.Name, BinaryName: bin}
		}
		if spec.Custom && spec.Command != "" && opts.ProjectCustomPath == "" && opts.GlobalCustomPath == "" {
			if filepath.IsAbs(spec.Command) {
				opts.GlobalCustomPath = spec.Command
			}
		}
		return mgr.Resolve(toolSpec, opts)
	}

	effectiveLSPPin := func(serverID string) string {
		if p, ok := snap.lspProject.Overrides[serverID]; ok && strings.TrimSpace(p.PinnedVersion) != "" {
			return strings.TrimSpace(p.PinnedVersion)
		}
		if g, ok := snap.lspGlobal.Overrides[serverID]; ok && strings.TrimSpace(g.PinnedVersion) != "" {
			return strings.TrimSpace(g.PinnedVersion)
		}
		return ""
	}

	effectiveLSPOpts := func(serverID string, bridged map[string]lsp.ServerConfig) (bool, toolchain.ResolveOptions) {
		opts := toolchain.ResolveOptions{ProjectRoot: snap.projectRoot}
		var disabled bool
		if g, ok := snap.lspGlobal.Overrides[serverID]; ok {
			if g.Disabled != nil {
				disabled = *g.Disabled
			}
			if g.Mode != "" {
				opts.Mode = g.Mode
			}
			opts.GlobalCustomPath = g.CustomPath
		}
		if b, ok := bridged[serverID]; ok {
			if b.Disabled != nil {
				disabled = *b.Disabled
			}
			if b.Mode != "" && opts.Mode == "" {
				opts.Mode = b.Mode
			}
			if b.CustomPath != "" {
				opts.ProjectCustomPath = b.CustomPath
			}
		}
		if p, ok := snap.lspProject.Overrides[serverID]; ok {
			if p.Disabled != nil {
				disabled = *p.Disabled
			}
			if p.Mode != "" {
				opts.Mode = p.Mode
			}
			if p.CustomPath != "" {
				opts.ProjectCustomPath = p.CustomPath
			}
		}
		return disabled, opts
	}

	// 1. Plan LSP tools for every detected language.
	for _, lang := range languages {
		projPrimary := maps.Clone(snap.lspProject.PrimaryByLang)
		projOverrides := cloneLSPServerConfigMap(snap.lspProject.Overrides)
		projPrimary, projOverrides = resolveBridgedLSPSelection(snap.projectRoot, lang, snap.bridgeInputs, projPrimary, projOverrides)

		selPlan := lsp.SelectServers(lsp.SelectionRequest{
			LanguageID:       lang,
			ProjectRoot:      snap.projectRoot,
			Catalog:          catalog,
			ProjectPrimary:   projPrimary,
			GlobalPrimary:    snap.lspGlobal.PrimaryByLang,
			ProjectOverrides: projOverrides,
			GlobalOverrides:  snap.lspGlobal.Overrides,
			Resolver:         resolveForLSP,
		})

		// If the user explicitly disabled the top built-in primary (e.g. gopls or
		// basedpyright) and no other primary was explicitly chosen by the user,
		// do not silently fall back to installing a secondary server.
		if selPlan.Primary != nil && selPlan.Primary.Spec.Custom {
			fpParts = append(fpParts, "lsp-custom:"+selPlan.Primary.Spec.ID)
		}

		hasDisabledHigherPrimary := func(entry lsp.SelectionEntry) bool {
			if entry.Spec.Role != lsp.RolePrimary || entry.Reason != "Default (not installed)" {
				return false
			}
			for _, cand := range selPlan.Candidates {
				if cand.Spec.Role == lsp.RolePrimary && cand.Disabled && cand.Spec.Priority > entry.Spec.Priority {
					return true
				}
			}
			return false
		}

		for _, entry := range selPlan.ActiveServers() {
			if hasDisabledHigherPrimary(entry) {
				continue
			}
			spec := entry.Spec
			if spec.Custom || spec.ToolID == "" {
				continue
			}
			if _, trusted := toolchain.LookupSpec(spec.ToolID); !trusted {
				continue
			}
			if seenTool[spec.ToolID] {
				continue
			}
			seenTool[spec.ToolID] = true
			disabled, resolveOpts := effectiveLSPOpts(spec.ID, projOverrides)
			pin := effectiveLSPPin(spec.ID)
			fpParts = append(fpParts, fmt.Sprintf("lsp:%s:%t:%s:%s:%s", spec.ToolID, disabled, pin, resolveOpts.Mode, resolveOpts.ProjectCustomPath+resolveOpts.GlobalCustomPath))
			out = append(out, plannedToolSync{
				kind:     toolKindLSP,
				serverID: spec.ID,
				req: toolchain.SyncToolRequest{
					ToolID:        spec.ToolID,
					ResolveOpts:   resolveOpts,
					Disabled:      disabled,
					PinnedVersion: pin,
					ForceCheck:    force,
				},
			})
		}
	}

	// 2. Plan DAP debuggers for every detected language.
	for _, lang := range languages {
		adapter, ok := findDAPAdapterForLanguage(snap.dapSpecs, lang)
		if !ok {
			continue
		}
		toolID, customPath := selectDAPToolForSync(mgr, snap, adapter)
		if toolID == "" {
			continue
		}
		if _, trusted := toolchain.LookupSpec(toolID); !trusted {
			continue
		}
		if seenTool[toolID] {
			continue
		}
		seenTool[toolID] = true
		disabled, pin, globalCustom, projectCustom := debuggerAdapterPolicyFromSettings(snap.debuggerSettings, snap.projectRoot, adapter.ID, toolID)
		if customPath != "" && projectCustom == "" {
			projectCustom = customPath
		}
		resolveOpts := toolchain.ResolveOptions{
			ProjectRoot:       snap.projectRoot,
			GlobalCustomPath:  globalCustom,
			ProjectCustomPath: projectCustom,
		}
		fpParts = append(fpParts, fmt.Sprintf("dap:%s:%t:%s:%s", toolID, disabled, pin, projectCustom+globalCustom))
		out = append(out, plannedToolSync{
			kind: toolKindDebugger,
			req: toolchain.SyncToolRequest{
				ToolID:        toolID,
				ResolveOpts:   resolveOpts,
				Disabled:      disabled,
				PinnedVersion: pin,
				ForceCheck:    force,
			},
		})
	}

	sort.Strings(fpParts)
	return projectToolSyncPlan{
		requests:          out,
		policyFingerprint: strings.Join(fpParts, ";"),
	}
}

func findDAPAdapterForLanguage(specs []dapclient.AdapterSpec, lang string) (dapclient.AdapterSpec, bool) {
	for _, spec := range specs {
		if spec.MatchesLanguage(lang) {
			return spec, true
		}
	}
	return dapclient.AdapterSpec{}, false
}

// selectDAPToolForSync chooses the appropriate DAP tool ID for adapter,
// respecting language-specific custom debugger paths and fallback tools so we
// never overwrite a user's custom debugger or install a redundant fallback.
func selectDAPToolForSync(mgr *toolchain.Manager, snap projectToolSyncSnapshot, adapter dapclient.AdapterSpec) (toolID string, customPath string) {
	// Respect language-specific explicit debugger settings.
	switch adapter.ID {
	case "cpp-codelldb":
		switch snap.cppPrefs.PreferredDebugger {
		case "gdb":
			return "gdb", snap.cppPrefs.GDBPath
		case "lldb-dap":
			return "lldb-dap", snap.cppPrefs.LLDBDAPPath
		}
		if snap.cppPrefs.LLDBDAPPath != "" && !toolchain.IsThirdPartyIDEToolPath(snap.cppPrefs.LLDBDAPPath, snap.managedToolsDir) {
			return "lldb-dap", snap.cppPrefs.LLDBDAPPath
		}
		if snap.cppPrefs.GDBPath != "" && !toolchain.IsThirdPartyIDEToolPath(snap.cppPrefs.GDBPath, snap.managedToolsDir) {
			return "gdb", snap.cppPrefs.GDBPath
		}
	case "swift-lldb":
		if snap.swiftPrefs.ToolchainPath != "" {
			if cand := findBinaryInToolchainDir(snap.swiftPrefs.ToolchainPath, "lldb-dap"); cand != "" && !toolchain.IsThirdPartyIDEToolPath(cand, snap.managedToolsDir) {
				return "lldb-dap", cand
			}
		}
	case "rdbg":
		if snap.rubyPrefs.InterpreterPath != "" {
			if cand := findBinaryInToolchainDir(filepath.Dir(snap.rubyPrefs.InterpreterPath), "rdbg"); cand != "" && !toolchain.IsThirdPartyIDEToolPath(cand, snap.managedToolsDir) {
				return "rdbg", cand
			}
		}
	case "dart-debug":
		// SDK-bundled dart/flutter debug adapter; not separately downloadable.
		return "", ""
	}

	// Check if the primary or any fallback tool is already satisfied by a custom
	// path, project environment, or isolated system PATH.
	allToolIDs := adapter.AllToolIDs()
	for _, candidateID := range allToolIDs {
		spec, ok := toolchain.LookupSpec(candidateID)
		if !ok {
			continue
		}
		disabled, _, globalCustom, projectCustom := debuggerAdapterPolicyFromSettings(snap.debuggerSettings, snap.projectRoot, adapter.ID, candidateID)
		if disabled && candidateID == adapter.ToolID {
			return candidateID, ""
		}
		res := mgr.Resolve(spec, toolchain.ResolveOptions{
			ProjectRoot:       snap.projectRoot,
			GlobalCustomPath:  globalCustom,
			ProjectCustomPath: projectCustom,
		})
		if res.Found {
			return candidateID, ""
		}
	}
	return adapter.ToolID, ""
}

var skipScanDirs = map[string]bool{
	".git":          true,
	".hg":           true,
	".svn":          true,
	".idea":         true,
	".vscode":       true,
	".nativeidea":   true,
	".gradle":       true,
	".mvn":          true,
	".venv":         true,
	"venv":          true,
	"__pycache__":   true,
	".mypy_cache":   true,
	".ruff_cache":   true,
	".pytest_cache": true,
	"node_modules":  true,
	"vendor":        true,
	"target":        true,
	"build":         true,
	"dist":          true,
	"out":           true,
	".next":         true,
	".nuxt":         true,
	".dart_tool":    true,
	"pods":          true,
	"bin":           true,
	"obj":           true,
}

// nonAutoScanLanguages are generic data/documentation formats that commonly
// appear in every repository (README.md, CI YAML, lock/config JSON/TOML/XML)
// and should not trigger automatic LSP downloads unless explicitly opened.
var nonAutoScanLanguages = map[string]bool{
	"plaintext":        true,
	"ignore":           true,
	"log":              true,
	"ini":              true,
	"properties":       true,
	"diff":             true,
	"gitattributes":    true,
	"markdown":         true,
	"mdx":              true,
	"json":             true,
	"jsonc":            true,
	"yaml":             true,
	"xml":              true,
	"toml":             true,
	"html":             true,
	"css":              true,
	"scss":             true,
	"less":             true,
	"sass":             true,
	"dotenv":           true,
	"bat":              true,
	"http":             true,
	"restructuredtext": true,
}

// manifestLanguages maps well-known project manifest filenames to the
// programming language ecosystem(s) they declare. Project manifest files are
// NEVER executed and NEVER parsed for download URLs or install commands.
func manifestLanguagesForFilename(name string) (langs []string, isManifest bool) {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch lower {
	case "go.mod", "go.work":
		return []string{"go"}, true
	case "pyproject.toml", "requirements.txt", "setup.py", "setup.cfg", "pipfile", "pyrightconfig.json", "ruff.toml", ".ruff.toml":
		return []string{"python"}, true
	case "package.json", "jsconfig.json":
		return []string{"javascript"}, true
	case "tsconfig.json":
		return []string{"typescript"}, true
	case "deno.json", "deno.jsonc":
		return []string{"typescript"}, true
	case "cargo.toml", "rust-project.json":
		return []string{"rust"}, true
	case "pom.xml", "build.gradle", "settings.gradle":
		return []string{"java"}, true
	case "build.gradle.kts", "settings.gradle.kts":
		return []string{"kotlin"}, true
	case "cmakelists.txt", "compile_commands.json", ".clangd":
		return []string{"cpp"}, true
	case "build.zig", "build.zig.zon":
		return []string{"zig"}, true
	case "package.swift":
		return []string{"swift"}, true
	case "composer.json":
		return []string{"php"}, true
	case "gemfile", "rakefile", ".ruby-version":
		return []string{"ruby"}, true
	case "pubspec.yaml":
		return []string{"dart"}, true
	case "mix.exs":
		return []string{"elixir"}, true
	case "rebar.config":
		return []string{"erlang"}, true
	case "deps.edn", "project.clj":
		return []string{"clojure"}, true
	case "flake.nix":
		return []string{"nix"}, true
	case "buf.yaml", "buf.work.yaml":
		return []string{"proto"}, true
	case "ols.json":
		return []string{"odin"}, true
	case "build.sbt":
		return []string{"scala"}, true
	case "dune-project":
		return []string{"ocaml"}, true
	case "cabal.project", "stack.yaml":
		return []string{"haskell"}, true
	case "biome.json", "biome.jsonc",
		"eslint.config.js", "eslint.config.mjs", "eslint.config.cjs", "eslint.config.ts",
		".eslintrc", ".eslintrc.json", ".eslintrc.js", ".eslintrc.cjs", ".eslintrc.yml", ".eslintrc.yaml",
		"tailwind.config.js", "tailwind.config.ts", "tailwind.config.cjs", "tailwind.config.mjs":
		// Pure auxiliary activation marker files: tracked in fingerprint without adding generic json/js.
		return nil, true
	}
	ext := strings.ToLower(filepath.Ext(lower))
	switch ext {
	case ".csproj", ".sln", ".slnx":
		return []string{"csharp"}, true
	case ".fsproj":
		return []string{"fsharp"}, true
	}
	return nil, false
}

func isMarkerContentWatchedFile(lowerName string) bool {
	switch lowerName {
	case "pyproject.toml", "package.json", "ruff.toml", ".ruff.toml",
		"biome.json", "biome.jsonc", "deno.json", "deno.jsonc",
		"eslint.config.js", "eslint.config.mjs", "eslint.config.cjs", "eslint.config.ts",
		".eslintrc", ".eslintrc.json", ".eslintrc.js", ".eslintrc.cjs", ".eslintrc.yml", ".eslintrc.yaml",
		"tailwind.config.js", "tailwind.config.ts", "tailwind.config.cjs", "tailwind.config.mjs",
		"buf.yaml", "buf.work.yaml":
		return true
	default:
		return false
	}
}

// detectProjectLanguagesAndFingerprint scans projectRoot with strict depth and
// entry caps to determine all languages present via project manifests, source
// files, and open editor tabs, returning sorted language IDs and a stable
// change-detection fingerprint.
func detectProjectLanguagesAndFingerprint(
	ctx context.Context,
	projectRoot string,
	openFiles []string,
	openLanguages []string,
	ftSettings filetypes.Settings,
) ([]string, string) {
	langSet := make(map[string]struct{})
	var markerTokens []string

	addLang := func(lang string) {
		lang = strings.ToLower(strings.TrimSpace(lang))
		switch lang {
		case "":
			return
		case "go.mod", "go.work":
			lang = "go"
		case "ocaml.interface":
			lang = "ocaml"
		}
		langSet[lang] = struct{}{}
	}

	for _, lang := range openLanguages {
		if lang = strings.ToLower(strings.TrimSpace(lang)); lang != "" && !nonAutoScanLanguages[lang] {
			addLang(lang)
		}
	}
	for _, p := range openFiles {
		base := filepath.Base(p)
		if mLangs, isManifest := manifestLanguagesForFilename(base); isManifest {
			for _, ml := range mLangs {
				addLang(ml)
			}
			continue
		}
		if detected := ftSettings.Detect(base, ""); detected != "" && !nonAutoScanLanguages[strings.ToLower(detected)] {
			addLang(detected)
		}
	}

	if projectRoot != "" {
		cleanRoot := filepath.Clean(projectRoot)
		visited := 0
		_ = filepath.WalkDir(cleanRoot, func(path string, d fs.DirEntry, walkErr error) error {
			if ctx != nil && ctx.Err() != nil {
				return ctx.Err()
			}
			if walkErr != nil {
				return nil
			}
			if path == cleanRoot {
				return nil
			}
			rel, err := filepath.Rel(cleanRoot, path)
			if err != nil {
				return nil
			}
			depth := strings.Count(filepath.ToSlash(rel), "/") + 1
			name := d.Name()
			lower := strings.ToLower(name)
			if d.IsDir() {
				if skipScanDirs[lower] || depth > autoToolSyncMaxScanDepth {
					return filepath.SkipDir
				}
				return nil
			}
			visited++
			if visited > autoToolSyncMaxScanEntries {
				return filepath.SkipAll
			}

			if mLangs, isManifest := manifestLanguagesForFilename(name); isManifest {
				for _, ml := range mLangs {
					addLang(ml)
				}
				if depth == 1 && isMarkerContentWatchedFile(lower) {
					if info, statErr := d.Info(); statErr == nil {
						markerTokens = append(markerTokens, lower+":"+strconv.FormatInt(info.Size(), 10)+":"+strconv.FormatInt(info.ModTime().UnixNano(), 10))
					}
				} else {
					markerTokens = append(markerTokens, "m:"+filepath.ToSlash(rel))
				}
				return nil
			}

			if detected := ftSettings.Detect(name, ""); detected != "" {
				lowerDetected := strings.ToLower(detected)
				if !nonAutoScanLanguages[lowerDetected] {
					addLang(lowerDetected)
				}
			}
			return nil
		})
	}

	languages := make([]string, 0, len(langSet))
	for lang := range langSet {
		languages = append(languages, lang)
	}
	sort.Strings(languages)
	sort.Strings(markerTokens)
	fp := strings.Join(languages, ",") + "#" + strings.Join(markerTokens, ",")
	return languages, fp
}
