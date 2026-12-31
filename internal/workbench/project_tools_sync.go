package workbench

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	dapclient "github.com/nativeidea-dev/nativeidea/internal/dap"
	"github.com/nativeidea-dev/nativeidea/internal/filetypes"
	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	defaultAutoToolSyncDebounce      = 350 * time.Millisecond
	defaultAutoToolSyncWatchInterval = 15 * time.Second
	defaultAutoToolSyncRecheck       = 1 * time.Hour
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

// liveToolPolicyState holds a thread-safe snapshot of current project trust,
// active project root, and per-tool AND per-adapter/server disable/pin/custom
// overrides updated on the UI goroutine so background workers and pending
// activation paths can re-verify policy at every boundary without touching NSGo
// signals off-thread.
type liveToolPolicyState struct {
	mu                 sync.RWMutex
	activeProjectRoot  string
	autoInstallEnabled bool
	trustedRoots       map[string]bool
	disabledTools      map[string]bool
	pinnedTools        map[string]string
	customTools        map[string]bool
	disabledByKey      map[string]bool
	pinnedByKey        map[string]string
	customByKey        map[string]bool
	toolAdapterKeys    map[string][]string
	demandsByProject   map[string]map[string][]string
	activeDemandSnap   *projectToolSyncSnapshot
	policyGen          uint64
}

func (w *workbench) ensureLiveToolPolicy() *liveToolPolicyState {
	if w.liveToolPolicy == nil {
		w.liveToolPolicy = &liveToolPolicyState{
			trustedRoots:     make(map[string]bool),
			disabledTools:    make(map[string]bool),
			pinnedTools:      make(map[string]string),
			customTools:      make(map[string]bool),
			disabledByKey:    make(map[string]bool),
			pinnedByKey:      make(map[string]string),
			customByKey:      make(map[string]bool),
			toolAdapterKeys:  make(map[string][]string),
			demandsByProject: make(map[string]map[string][]string),
		}
	}
	return w.liveToolPolicy
}

func (w *workbench) updateLiveToolPolicy(tree *projectTree, trusted bool) uint64 {
	gen, _ := w.updateLiveToolPolicyWithChange(tree, trusted)
	return gen
}

func (w *workbench) updateLiveToolPolicyWithChange(tree *projectTree, trusted bool) (uint64, bool) {
	lp := w.ensureLiveToolPolicy()
	root := ""
	if tree != nil && tree.root != nil {
		root = tree.root.Path
	}

	// P1-C: When a trust or preference event fires for an INACTIVE project root,
	// ONLY update that inactive root's trust state and drop its cached demands;
	// NEVER overwrite the currently active project's pins, disabled tools, or
	// authorization snapshot from an inactive root!
	activeTree := w.project.GetUntracked()
	if tree != nil && activeTree != nil && tree != activeTree {
		lp.mu.Lock()
		if root != "" {
			lp.trustedRoots[root] = trusted
			if !trusted {
				delete(lp.demandsByProject, root)
			}
		}
		gen := lp.policyGen
		lp.mu.Unlock()
		return gen, false
	}

	// Always compute global + project preferences, demands, and snapshot from
	// the SAME active project root.
	targetTree := activeTree
	if targetTree == nil {
		targetTree = tree
	}
	targetRoot := root
	if targetTree != nil && targetTree.root != nil {
		targetRoot = targetTree.root.Path
	}
	toolsDir := w.toolchainManager().ToolsDir()
	globalLSP := normalizeLSPGlobalPreferencesForToolsDir(w.lspPreferences.Get(), toolsDir)
	autoInstallEnabled := globalLSP.autoInstallEnabled()
	w.lspAutoInstallDisabled.Store(!autoInstallEnabled)
	projLSP := normalizeLSPProjectPreferencesForToolsDir(w.lspProjectPreferences.Get()[targetRoot], toolsDir)
	dbgSettings := cloneDebuggerGeneralSettingsForToolsDir(w.debuggerGeneral.Get(), toolsDir)

	disabled := make(map[string]bool)
	pinned := make(map[string]string)
	custom := make(map[string]bool)
	disabledByKey := make(map[string]bool)
	pinnedByKey := make(map[string]string)
	customByKey := make(map[string]bool)

	// Map each toolID to all server/adapter keys referencing it so pending
	// promotions check both toolID and adapter/server key policies.
	toolAdapterKeys := make(map[string][]string)
	addToolKey := func(toolID, key string) {
		if toolID == "" || key == "" {
			return
		}
		if !slices.Contains(toolAdapterKeys[toolID], key) {
			toolAdapterKeys[toolID] = append(toolAdapterKeys[toolID], key)
		}
	}
	for _, s := range defaultLSPCatalog {
		tid := s.ToolID
		if tid == "" {
			tid = s.ID
		}
		addToolKey(tid, s.ID)
	}
	for _, spec := range w.debugAdapterRegistry().Specs() {
		for _, tid := range spec.AllToolIDs() {
			addToolKey(tid, spec.ID)
		}
	}

	applyLSPMap := func(m map[string]lsp.ServerConfig) {
		for id, cfg := range m {
			toolID := id
			for _, s := range defaultLSPCatalog {
				if s.ID == id && s.ToolID != "" {
					toolID = s.ToolID
					break
				}
			}
			if cfg.Disabled != nil {
				if *cfg.Disabled {
					disabledByKey[id] = true
					disabled[toolID] = true
				} else {
					delete(disabledByKey, id)
					delete(disabled, toolID)
				}
			}
			if v := strings.TrimSpace(cfg.PinnedVersion); v != "" {
				pinnedByKey[id] = v
				pinned[toolID] = v
			}
			if cfg.Mode == toolchain.ModeCustom || strings.TrimSpace(cfg.CustomPath) != "" {
				customByKey[id] = true
				custom[toolID] = true
			}
		}
	}
	applyLSPMap(globalLSP.Overrides)
	applyLSPMap(projLSP.Overrides)

	applyDbgPrefs := func(p debuggerGeneralPreferences) {
		for id, isDis := range p.Disabled {
			if isDis {
				disabledByKey[id] = true
				if _, isBuiltinTool := toolchain.LookupSpec(id); isBuiltinTool {
					disabled[id] = true
				}
			} else {
				delete(disabledByKey, id)
				delete(disabled, id)
			}
		}
		for id, ver := range p.PinnedVersions {
			if v := strings.TrimSpace(ver); v != "" {
				pinnedByKey[id] = v
				if _, isBuiltinTool := toolchain.LookupSpec(id); isBuiltinTool {
					pinned[id] = v
				}
			}
		}
		for id, path := range p.CustomPaths {
			if strings.TrimSpace(path) != "" {
				customByKey[id] = true
				if _, isBuiltinTool := toolchain.LookupSpec(id); isBuiltinTool {
					custom[id] = true
				}
			}
		}
		if strings.TrimSpace(p.GDBExecutable) != "" {
			custom["gdb"] = true
			customByKey["gdb"] = true
		}
		if strings.TrimSpace(p.LLDBDAPExecutable) != "" {
			custom["lldb-dap"] = true
			customByKey["lldb-dap"] = true
		}
	}
	applyDbgPrefs(dbgSettings.Global)
	if targetRoot != "" {
		if projDbg, ok := dbgSettings.Projects[targetRoot]; ok {
			applyDbgPrefs(projDbg)
		}
	}

	var activeSnap *projectToolSyncSnapshot
	if targetTree != nil && targetTree.root != nil {
		s := w.captureProjectToolSyncSnapshot(targetTree, 0)
		activeSnap = &s
	}

	lp.mu.Lock()
	prevTrusted := targetRoot != "" && lp.trustedRoots[targetRoot]
	policyChanged := lp.activeProjectRoot != targetRoot ||
		prevTrusted != trusted ||
		lp.autoInstallEnabled != autoInstallEnabled ||
		!maps.Equal(lp.disabledTools, disabled) ||
		!maps.Equal(lp.pinnedTools, pinned) ||
		!maps.Equal(lp.customTools, custom) ||
		!maps.Equal(lp.disabledByKey, disabledByKey) ||
		!maps.Equal(lp.pinnedByKey, pinnedByKey) ||
		!maps.Equal(lp.customByKey, customByKey)
	if targetRoot != "" {
		lp.trustedRoots[targetRoot] = trusted
	}
	var asyncRoot string
	var asyncSnap *projectToolSyncSnapshot
	if targetTree != nil && targetTree.root != nil {
		lp.activeProjectRoot = targetTree.root.Path
		lp.activeDemandSnap = activeSnap
		// Drop cached demands for active project whenever preferences/project switch
		// occurs and recompute asynchronously from the actual sync plan.
		delete(lp.demandsByProject, targetTree.root.Path)
		if activeSnap != nil && lp.trustedRoots[targetTree.root.Path] {
			cp := *activeSnap
			asyncRoot = targetTree.root.Path
			asyncSnap = &cp
		}
	} else {
		lp.activeProjectRoot = targetRoot
		lp.activeDemandSnap = nil
	}
	lp.autoInstallEnabled = autoInstallEnabled
	lp.disabledTools = disabled
	lp.pinnedTools = pinned
	lp.customTools = custom
	lp.disabledByKey = disabledByKey
	lp.pinnedByKey = pinnedByKey
	lp.customByKey = customByKey
	lp.toolAdapterKeys = toolAdapterKeys
	lp.policyGen++
	gen := lp.policyGen
	lp.mu.Unlock()
	if asyncSnap != nil && !w.disposedAtomic.Load() && w.lspAutoInstallEnabledAtomic() {
		go w.recomputeActiveProjectDemandsAsync(asyncRoot, gen, *asyncSnap)
	}
	return gen, policyChanged
}

func (w *workbench) recomputeActiveProjectDemandsAsync(activeRoot string, policyGen uint64, snap projectToolSyncSnapshot) {
	if w == nil || w.disposedAtomic.Load() || activeRoot == "" {
		return
	}
	mgr := w.toolchainManager()
	if mgr == nil {
		return
	}
	langs, markerDirs, _ := detectProjectLanguagesMarkersAndFingerprint(
		context.Background(),
		snap.projectRoot,
		snap.openFiles,
		snap.openLanguages,
		snap.fileTypes,
		snap.managedToolsDir,
	)
	plan := planProjectToolSyncWithMarkers(mgr, snap, langs, markerDirs, false)
	lp := w.liveToolPolicy
	if lp == nil {
		return
	}
	lp.mu.Lock()
	if lp.activeProjectRoot == activeRoot && lp.policyGen == policyGen {
		if lp.demandsByProject == nil {
			lp.demandsByProject = make(map[string]map[string][]string)
		}
		lp.demandsByProject[activeRoot] = plan.demands
	}
	lp.mu.Unlock()
}

// ensureProjectToolDemandsReady ensures lp.demandsByProject[activeRoot] is
// populated from the actual sync plan (including fallback adapters such as
// lldb-dap for Rust) BEFORE entering Manager.ActivatePendingWithVersionPolicy,
// avoiding any lock ordering conflict with Manager.mu.
func (w *workbench) ensureProjectToolDemandsReady(mgr *toolchain.Manager) (activeRoot string, policyGen uint64, ok bool) {
	if w == nil || w.disposedAtomic.Load() || mgr == nil {
		return "", 0, false
	}
	lp := w.liveToolPolicy
	if lp == nil {
		return "", 0, false
	}
	lp.mu.RLock()
	activeRoot = lp.activeProjectRoot
	policyGen = lp.policyGen
	trusted := activeRoot != "" && lp.trustedRoots[activeRoot]
	_, hasDemands := lp.demandsByProject[activeRoot]
	var snapCopy *projectToolSyncSnapshot
	if !hasDemands && lp.activeDemandSnap != nil && lp.activeDemandSnap.projectRoot == activeRoot {
		cp := *lp.activeDemandSnap
		snapCopy = &cp
	}
	lp.mu.RUnlock()

	if !trusted || activeRoot == "" {
		return "", 0, false
	}
	if !hasDemands && snapCopy != nil {
		langs, markerDirs, _ := detectProjectLanguagesMarkersAndFingerprint(
			context.Background(),
			snapCopy.projectRoot,
			snapCopy.openFiles,
			snapCopy.openLanguages,
			snapCopy.fileTypes,
			snapCopy.managedToolsDir,
		)
		plan := planProjectToolSyncWithMarkers(mgr, *snapCopy, langs, markerDirs, false)
		lp.mu.Lock()
		if lp.activeProjectRoot == activeRoot && lp.policyGen == policyGen {
			if lp.demandsByProject == nil {
				lp.demandsByProject = make(map[string]map[string][]string)
			}
			lp.demandsByProject[activeRoot] = plan.demands
		} else {
			lp.mu.Unlock()
			return "", 0, false
		}
		lp.mu.Unlock()
	}
	return activeRoot, policyGen, true
}

func (w *workbench) checkLiveSyncPolicy(ctx context.Context, projectRoot, toolID, adapterKey, expectedPin string, expectedGen uint64) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	lp := w.liveToolPolicy
	if lp == nil {
		return nil
	}
	checkPinnedLocked := func() error {
		toolPin := lp.pinnedTools[toolID]
		adapterPin := ""
		if adapterKey != "" {
			adapterPin = lp.pinnedByKey[adapterKey]
		}
		if toolPin != "" && toolPin != expectedPin {
			return toolchain.ErrVersionPinned
		}
		if adapterPin != "" && adapterPin != expectedPin {
			return toolchain.ErrVersionPinned
		}
		// P2-01: Compare the full effective pin (including unpin: expectedPin != "" -> "")
		// so removing a pin invalidates stale pinned-generation requests!
		effectivePin := adapterPin
		if effectivePin == "" {
			effectivePin = toolPin
		}
		if effectivePin != expectedPin {
			return toolchain.ErrPolicyCanceled
		}
		return nil
	}
	checkStaticPolicyLocked := func() error {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if w.lspAutoInstallDisabled.Load() {
			return toolchain.ErrPolicyCanceled
		}
		if projectRoot != "" {
			if !lp.trustedRoots[projectRoot] {
				return lsp.ErrUntrustedProject
			}
			if lp.activeProjectRoot != "" && lp.activeProjectRoot != projectRoot {
				return toolchain.ErrPolicyCanceled
			}
		}
		if lp.disabledTools[toolID] || (adapterKey != "" && lp.disabledByKey[adapterKey]) {
			return toolchain.ErrPolicyCanceled
		}
		if lp.customTools[toolID] || (adapterKey != "" && lp.customByKey[adapterKey]) {
			return toolchain.ErrPolicyCanceled
		}
		return checkPinnedLocked()
	}

	lp.mu.RLock()
	// P1-03: Check ctx.Err() AFTER acquiring lp.mu.RLock() (inside checkStaticPolicyLocked)
	// so a cancellation arriving while blocked waiting for the policy lock NEVER succeeds!
	if err := checkStaticPolicyLocked(); err != nil {
		lp.mu.RUnlock()
		return err
	}
	curGen := lp.policyGen
	genChanged := expectedGen != 0 && curGen != expectedGen

	// P1-1 & P1-A: Whenever a newer generation arrived while this download/stage
	// was in flight, re-verify EVERY policy field (trust, activeRoot, disabled,
	// custom, BOTH pinnedByKey & pinnedTools including unpin, caller ctx, and
	// latest computed demands) under the SAME read lock on EVERY retry iteration!
	if genChanged && projectRoot != "" {
		lp.mu.RUnlock()
		for attempt := 0; attempt < 8; attempt++ {
			if ctx != nil && ctx.Err() != nil {
				return ctx.Err()
			}
			lp.mu.RLock()
			if err := checkStaticPolicyLocked(); err != nil {
				lp.mu.RUnlock()
				return err
			}
			curGen = lp.policyGen
			demands, hasDemands := lp.demandsByProject[projectRoot]
			var snapCopy *projectToolSyncSnapshot
			if !hasDemands && lp.activeDemandSnap != nil && lp.activeDemandSnap.projectRoot == projectRoot {
				cp := *lp.activeDemandSnap
				snapCopy = &cp
			}
			lp.mu.RUnlock()

			computedLazily := false
			if !hasDemands && snapCopy != nil {
				detectCtx := ctx
				if detectCtx == nil {
					detectCtx = context.Background()
				}
				langs, markerDirs, _ := detectProjectLanguagesMarkersAndFingerprint(
					detectCtx,
					snapCopy.projectRoot,
					snapCopy.openFiles,
					snapCopy.openLanguages,
					snapCopy.fileTypes,
					snapCopy.managedToolsDir,
				)
				computed := computeProjectToolDemands(*snapCopy, langs, markerDirs)
				computedLazily = true
				if hook := w.livePolicyRecomputeHookForTest; hook != nil {
					hook(curGen)
				}
				if ctx != nil && ctx.Err() != nil {
					return ctx.Err()
				}
				lp.mu.Lock()
				if lp.activeProjectRoot != projectRoot || lp.policyGen != curGen {
					// P1-1(b) & P1-A: activeRoot or policyGen changed while unlocked —
					// DISCARD stale `computed` and re-check pins/policy/demands on the latest gen!
					lp.mu.Unlock()
					continue
				}
				if err := checkStaticPolicyLocked(); err != nil {
					lp.mu.Unlock()
					return err
				}
				if lp.demandsByProject == nil {
					lp.demandsByProject = make(map[string]map[string][]string)
				}
				if _, exists := lp.demandsByProject[projectRoot]; !exists {
					lp.demandsByProject[projectRoot] = computed
				}
				demands = lp.demandsByProject[projectRoot]
				hasDemands = true
				lp.mu.Unlock()
			}

			if ctx != nil && ctx.Err() != nil {
				return ctx.Err()
			}
			if hasDemands {
				stillDemanded := len(demands[toolID]) > 0
				if !stillDemanded && computedLazily && adapterKey != "" {
					// Fallback debug adapters (e.g. lldb-dap for rust-codelldb) remain
					// valid as long as their adapterKey is still demanded by the project.
					for _, keys := range demands {
						if slices.Contains(keys, adapterKey) {
							stillDemanded = true
							break
						}
					}
				}
				if !stillDemanded {
					return toolchain.ErrPolicyCanceled
				}
			}
			if ctx != nil && ctx.Err() != nil {
				return ctx.Err()
			}
			return nil
		}
		// Fail closed if policyGen kept changing across all retry attempts.
		return toolchain.ErrPolicyCanceled
	}
	// P1-03: Final ctx.Err() re-check on same-generation fast path before returning nil!
	if ctx != nil && ctx.Err() != nil {
		lp.mu.RUnlock()
		return ctx.Err()
	}
	lp.mu.RUnlock()
	return nil
}

// checkPendingPromotionPolicy returns nil ONLY when pendingVersion of toolID is
// authorized for promotion under the CURRENTLY ACTIVE AND TRUSTED project's
// actual tool demand set:
//   - Active project exists and is trusted;
//   - Active project actually demands toolID (unrelated projects cannot promote
//     tools demanded only by another/untrusted project);
//   - At least one adapter/server key ACTUALLY demanded by the active project
//     for toolID is not disabled, not custom-overridden, and satisfies pin
//     constraints (e.g. disabling rust-codelldb in a Rust-only project blocks
//     codelldb promotion even though cpp-codelldb is enabled by default).
func (w *workbench) checkPendingPromotionPolicy(toolID, pendingVersion string) error {
	return w.checkPendingPromotionPolicyForGen(toolID, pendingVersion, "", 0)
}

func (w *workbench) checkPendingPromotionPolicyForGen(toolID, pendingVersion, expectedRoot string, expectedGen uint64) error {
	if w == nil || w.disposedAtomic.Load() || strings.TrimSpace(toolID) == "" {
		return toolchain.ErrPolicyCanceled
	}
	if w.lspAutoInstallDisabled.Load() {
		return toolchain.ErrPolicyCanceled
	}
	if w.isToolActive(toolID) {
		return toolchain.ErrToolInUse
	}
	lp := w.liveToolPolicy
	if lp == nil {
		return toolchain.ErrPolicyCanceled
	}
	lp.mu.RLock()
	activeRoot := lp.activeProjectRoot
	curGen := lp.policyGen
	trusted := activeRoot != "" && lp.trustedRoots[activeRoot]
	demands, hasDemands := lp.demandsByProject[activeRoot]
	var snapCopy *projectToolSyncSnapshot
	if !hasDemands && lp.activeDemandSnap != nil && lp.activeDemandSnap.projectRoot == activeRoot {
		cp := *lp.activeDemandSnap
		snapCopy = &cp
	}
	lp.mu.RUnlock()

	if expectedRoot != "" && activeRoot != expectedRoot {
		return toolchain.ErrPolicyCanceled
	}
	if expectedGen != 0 && curGen != expectedGen {
		return toolchain.ErrPolicyCanceled
	}
	if !trusted {
		return lsp.ErrUntrustedProject
	}
	if !hasDemands && snapCopy != nil {
		langs, markerDirs, _ := detectProjectLanguagesMarkersAndFingerprint(
			context.Background(),
			snapCopy.projectRoot,
			snapCopy.openFiles,
			snapCopy.openLanguages,
			snapCopy.fileTypes,
			snapCopy.managedToolsDir,
		)
		computed := computeProjectToolDemands(*snapCopy, langs, markerDirs)
		lp.mu.Lock()
		if lp.activeProjectRoot == activeRoot && (expectedGen == 0 || lp.policyGen == expectedGen) {
			if lp.demandsByProject == nil {
				lp.demandsByProject = make(map[string]map[string][]string)
			}
			if _, exists := lp.demandsByProject[activeRoot]; !exists {
				lp.demandsByProject[activeRoot] = computed
			}
			demands = lp.demandsByProject[activeRoot]
		}
		lp.mu.Unlock()
	}

	lp.mu.RLock()
	defer lp.mu.RUnlock()
	if w.lspAutoInstallDisabled.Load() {
		return toolchain.ErrPolicyCanceled
	}
	if lp.activeProjectRoot != activeRoot || !lp.trustedRoots[activeRoot] {
		return lsp.ErrUntrustedProject
	}
	if expectedRoot != "" && lp.activeProjectRoot != expectedRoot {
		return toolchain.ErrPolicyCanceled
	}
	if expectedGen != 0 && lp.policyGen != expectedGen {
		return toolchain.ErrPolicyCanceled
	}
	if lp.disabledTools[toolID] || lp.customTools[toolID] {
		return toolchain.ErrPolicyCanceled
	}
	if pin := lp.pinnedTools[toolID]; pin != "" && pendingVersion != "" && pin != pendingVersion {
		return toolchain.ErrVersionPinned
	}

	demandedKeys := demands[toolID]
	if len(demandedKeys) == 0 {
		// Current active trusted project does not demand this tool at all.
		return toolchain.ErrPolicyCanceled
	}
	var (
		hasEligibleKey bool
		blockedByPin   bool
	)
	for _, k := range demandedKeys {
		if lp.disabledByKey[k] || lp.customByKey[k] {
			continue
		}
		if kp := lp.pinnedByKey[k]; kp != "" && pendingVersion != "" && kp != pendingVersion {
			blockedByPin = true
			continue
		}
		hasEligibleKey = true
		break
	}
	if !hasEligibleKey {
		if blockedByPin {
			return toolchain.ErrVersionPinned
		}
		return toolchain.ErrPolicyCanceled
	}
	return nil
}

func (w *workbench) canPromotePendingTool(toolID, pendingVersion string) bool {
	return w.checkPendingPromotionPolicy(toolID, pendingVersion) == nil
}

func (w *workbench) ensureActiveToolTracker() *activeToolSessionTracker {
	if w.activeToolSessions == nil {
		w.activeToolSessions = newActiveToolSessionTracker()
	}
	return w.activeToolSessions
}

// acquireActiveLocalTool acquires thread-safe active occupancy for a local
// managed tool (and cross-Manager version refcount when managedVersion != "")
// and returns an idempotent release function safe to call from any exit path.
func (w *workbench) acquireActiveLocalTool(toolID, managedVersion string) func() {
	toolID = strings.TrimSpace(toolID)
	if w == nil || toolID == "" {
		return func() {}
	}
	tracker := w.ensureActiveToolTracker()
	tracker.acquire(toolID)
	var releaseVer func()
	if managedVersion != "" && w.toolchain != nil {
		releaseVer = w.toolchain.AcquireVersion(toolID, managedVersion)
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			if releaseVer != nil {
				releaseVer()
			}
			if becameIdle := tracker.release(toolID); len(becameIdle) > 0 {
				w.tryActivatePendingToolsAsync(becameIdle...)
			}
		})
	}
}

func (w *workbench) isToolActive(toolID string) bool {
	toolID = strings.TrimSpace(toolID)
	if toolID == "" {
		return false
	}
	// P1-3: Check shared-directory-level version references across ALL Managers
	// / windows first so window B never promotes while window A is using toolID.
	if w.toolchain != nil && w.toolchain.IsAnyVersionInUse(toolID) {
		return true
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
	var once sync.Once
	prev := session.onFinished
	session.onFinished = func() {
		once.Do(func() {
			if prev != nil {
				prev()
			}
			becameIdle := tracker.release(toolIDs...)
			if len(becameIdle) > 0 {
				w.tryActivatePendingToolsAsync(becameIdle...)
			}
		})
	}
}

// tryActivatePendingToolInBackground safely promotes a staged PendingVersion
// OFF the NSGo engine goroutine through the single unified policy gate,
// re-checking trust, active cross-Manager sessions, disable/custom overrides,
// and version pins atomically inside coord.ioMu before promoting.
func (w *workbench) tryActivatePendingToolInBackground(toolID string) bool {
	if w == nil || w.disposedAtomic.Load() || w.lspAutoInstallDisabled.Load() || strings.TrimSpace(toolID) == "" {
		return false
	}
	mgr := w.toolchainManager()
	state, err := mgr.State(toolID)
	if err != nil || state.PendingVersion == "" || state.PendingVersion == state.ActiveVersion {
		return false
	}
	activeRoot, policyGen, ok := w.ensureProjectToolDemandsReady(mgr)
	if !ok {
		return false
	}
	if _, err := mgr.ActivatePendingWithVersionPolicy(toolID, func(candidateVersion string) error {
		return w.checkPendingPromotionPolicyForGen(toolID, candidateVersion, activeRoot, policyGen)
	}); err != nil {
		return false
	}
	if toolID == "java-debug" {
		w.refreshJavaDebugBundleCacheInBackground()
	}
	return true
}

// cachedJavaDebugBundleJAR never performs synchronous disk I/O on the NSGo
// engine goroutine: on first call or stale stateVersion, it schedules a
// background refresh (which bumps lspRevision if a bundle is found) and returns
// the last known cached path immediately.
func (w *workbench) cachedJavaDebugBundleJAR() string {
	if w == nil {
		return ""
	}
	mgr := w.toolchainManager()
	curVer := mgr.StateVersion()
	w.javaDebugBundleCacheMu.RLock()
	loaded := w.javaDebugBundleCacheLoaded
	cachedMgr := w.javaDebugBundleCacheMgr
	cachedVer := w.javaDebugBundleCacheVer
	cachedPath := w.javaDebugBundleCachePath
	pending := w.javaDebugBundleCachePending
	w.javaDebugBundleCacheMu.RUnlock()
	if loaded && cachedMgr == mgr && cachedVer == curVer {
		return cachedPath
	}
	if !pending {
		w.javaDebugBundleCacheMu.Lock()
		if !w.javaDebugBundleCachePending {
			w.javaDebugBundleCachePending = true
			go w.refreshJavaDebugBundleCacheAndNotify()
		}
		w.javaDebugBundleCacheMu.Unlock()
	}
	if cachedMgr != mgr {
		return ""
	}
	return cachedPath
}

func (w *workbench) refreshJavaDebugBundleCacheAndNotify() {
	if w == nil || w.disposedAtomic.Load() {
		return
	}
	w.javaDebugBundleCacheMu.RLock()
	prev := w.javaDebugBundleCachePath
	w.javaDebugBundleCacheMu.RUnlock()

	jarPath := w.refreshJavaDebugBundleCacheInBackground()

	w.javaDebugBundleCacheMu.Lock()
	w.javaDebugBundleCachePending = false
	w.javaDebugBundleCacheMu.Unlock()

	if jarPath != prev && w.cx != nil {
		w.cx.Post(func() {
			if w.disposed || w.cx.Disposed() {
				return
			}
			if w.lspRevision != nil {
				w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
			}
		})
	}
}

func (w *workbench) refreshJavaDebugBundleCacheInBackground() string {
	if w == nil || w.disposedAtomic.Load() {
		return ""
	}
	mgr := w.toolchainManager()
	var jarPath string
	if spec, ok := toolchain.LookupSpec("java-debug"); ok {
		if p, found := mgr.ManagedBundleJAR(spec); found {
			jarPath = p
		}
	}
	ver := mgr.StateVersion()
	w.javaDebugBundleCacheMu.Lock()
	w.javaDebugBundleCacheMgr = mgr
	w.javaDebugBundleCachePath = jarPath
	w.javaDebugBundleCacheVer = ver
	w.javaDebugBundleCacheLoaded = true
	w.javaDebugBundleCacheMu.Unlock()
	return jarPath
}

func (w *workbench) tryActivatePendingToolsAsync(toolIDs ...string) {
	if w == nil || w.disposedAtomic.Load() {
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
			if w.tryActivatePendingToolInBackground(id) {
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

// handleManagedToolStartFailure automatically rolls back a newly promoted
// version to LastKnownGoodVersion (or PreviousVersion) and suppresses the
// broken version if first-start or protocol initialization fails.
func (w *workbench) handleManagedToolStartFailure(toolID, version string, isDebugger bool) {
	if w == nil || w.disposedAtomic.Load() || toolID == "" || version == "" {
		return
	}
	mgr := w.toolchainManager()
	_, rolled, err := mgr.ReportVersionStartFailure(toolID, version)
	if err != nil || !rolled {
		return
	}
	if toolID == "java-debug" {
		w.refreshJavaDebugBundleCacheInBackground()
	}
	if w.cx != nil {
		w.cx.Post(func() {
			if w.disposed || w.cx.Disposed() {
				return
			}
			w.invalidateLanguageToolsCache()
			if isDebugger {
				if w.debuggerRevision != nil {
					w.debuggerRevision.Update(func(n uint64) uint64 { return n + 1 })
				}
			} else if w.lspRevision != nil {
				w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
			}
		})
	}
}

func waitForLocalLoopbackPort(ctx context.Context, host string, port int, timeout time.Duration) bool {
	ok, _ := waitForLocalLoopbackPortOrExit(ctx, host, port, timeout, nil)
	return ok
}

// waitForLocalLoopbackPortOrExit waits until host:port accepts TCP connections,
// returning immediately with (false, exitErr) if procExited fires early (e.g.
// broken js-debug binary crashing before listening).
func waitForLocalLoopbackPortOrExit(ctx context.Context, host string, port int, timeout time.Duration, procExited <-chan error) (bool, error) {
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if procExited != nil {
			select {
			case err := <-procExited:
				if err == nil {
					err = fmt.Errorf("process exited with status 0 before listening on %s", addr)
				}
				return false, err
			default:
			}
		}
		conn, err := net.DialTimeout("tcp", addr, 150*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return true, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case err := <-procExited:
			if err == nil {
				err = fmt.Errorf("process exited with status 0 before listening on %s", addr)
			}
			return false, err
		case <-time.After(40 * time.Millisecond):
		}
	}
	return false, nil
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
	debounceSeq     uint64
	activeRunSeq    uint64
	running         bool
	pendingResync   bool
	pendingSnap     projectToolSyncSnapshot
	pendingForce    bool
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
	s.running = false
	s.pendingResync = false
	s.pendingForce = false
	s.debounceSeq++
	s.activeRunSeq++
	s.mu.Unlock()
}

func (s *projectToolSync) isIdle() bool {
	if s == nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.running && !s.pendingResync && s.debounceTimer == nil
}

func (s *projectToolSync) cancelInFlight() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.cancelRun != nil {
		s.cancelRun()
		s.cancelRun = nil
	}
	s.running = false
	s.pendingResync = false
	s.pendingForce = false
	s.debounceSeq++
	s.activeRunSeq++
	s.mu.Unlock()
}

// projectToolSyncSnapshot is an immutable UI-thread snapshot of all preferences
// and settings needed to plan and execute background LSP + DAP synchronization
// without touching reactive signals off the NSGo engine goroutine.
type projectToolSyncSnapshot struct {
	projectRoot      string
	policyGen        uint64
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

func (w *workbench) lspAutoInstallEnabled() bool {
	if w == nil || !w.autoToolSyncAllowed() {
		return false
	}
	if w.lspPreferences != nil {
		enabled := w.lspPreferences.Get().autoInstallEnabled()
		w.lspAutoInstallDisabled.Store(!enabled)
		return enabled
	}
	return !w.lspAutoInstallDisabled.Load()
}

func (w *workbench) lspAutoInstallEnabledAtomic() bool {
	if w == nil || !w.autoToolSyncAllowed() {
		return false
	}
	return !w.lspAutoInstallDisabled.Load()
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

func (w *workbench) autoToolSyncRecheckIntervalDuration() time.Duration {
	if w != nil && w.autoToolSyncRecheckInterval > 0 {
		return w.autoToolSyncRecheckInterval
	}
	return defaultAutoToolSyncRecheck
}

// isExcludedAutoSyncPath reports whether rawPath resides inside a third-party
// IDE directory or an excluded build/dependency/hidden directory (skipScanDirs)
// so opening tabs inside excluded folders never triggers language detection.
func isExcludedAutoSyncPath(projectRoot, rawPath, managedToolsDir string) bool {
	if strings.TrimSpace(rawPath) == "" {
		return false
	}
	full := rawPath
	if projectRoot != "" && !filepath.IsAbs(rawPath) {
		full = filepath.Join(projectRoot, rawPath)
	}
	if toolchain.IsThirdPartyIDEToolPath(full, managedToolsDir) {
		return true
	}
	if projectRoot != "" {
		if rel, err := filepath.Rel(filepath.Clean(projectRoot), filepath.Clean(full)); err == nil && !strings.HasPrefix(rel, "..") {
			parts := strings.Split(filepath.ToSlash(rel), "/")
			for _, seg := range parts[:max(0, len(parts)-1)] {
				if skipScanDirs[strings.ToLower(seg)] {
					return true
				}
			}
		}
	}
	return false
}

func (w *workbench) captureProjectToolSyncSnapshot(tree *projectTree, policyGen uint64) projectToolSyncSnapshot {
	root := tree.root.Path
	mgr := w.toolchainManager()
	toolsDir := mgr.ToolsDir()

	var openFiles []string
	openLangSet := make(map[string]struct{})
	for _, tab := range w.projectTreeBuffers(tree) {
		p := tab.path.GetUntracked()
		// P1-4: Filter excluded/third-party tabs BEFORE collecting openFiles or tab.fileType!
		if p != "" && isExcludedAutoSyncPath(root, p, toolsDir) {
			continue
		}
		if p != "" {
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
		policyGen:        policyGen,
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
// updates, external manifest/source file changes on disk, and periodic
// cooldown-respecting re-checks for long-lived idle projects without ever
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

	prevAutoInstallOn := true
	if w.lspPreferences != nil {
		prevAutoInstallOn = w.lspPreferences.GetUntracked().autoInstallEnabled()
	}

	// Reactive trigger: project switch, trust change, project tree revision,
	// open tabs, file-type overrides (when auto-sync is enabled), and
	// LSP/debugger preferences.
	cx.Effect(func() {
		activeTree := w.project.Get()
		trusted := tree.trusted.Get()
		_ = tree.revision.Get()
		_ = w.lspPreferences.Get()
		_ = w.lspProjectPreferences.Get()
		_ = w.debuggerGeneral.Get()
		for _, tab := range w.projectTreeBuffers(tree) {
			_ = tab.path.Get()
		}
		if w.autoToolSyncAllowed() {
			// P1-1(a): Explicitly subscribe to file-type overrides so
			// setProjectFileTypes(...WithoutPattern("rust", "*.rs")) invalidates
			// live demands & aborts no-longer-demanded in-flight downloads!
			_ = w.fileTypes.Get()
		}

		// Capture live policy & snapshot untracked so watchProjectToolsSync only
		// subscribes to its explicit signals above rather than 15+ unrelated
		// language settings pages.
		wasAutoInstallEnabled := prevAutoInstallOn
		type policyUpdate struct {
			gen     uint64
			changed bool
		}
		upd := core.Untracked(cx, func() policyUpdate {
			g, ch := w.updateLiveToolPolicyWithChange(tree, trusted)
			return policyUpdate{gen: g, changed: ch}
		})
		policyGen, policyChanged := upd.gen, upd.changed

		autoInstallOn := w.lspAutoInstallEnabled()
		prevAutoInstallOn = autoInstallOn
		reEnabled := !wasAutoInstallEnabled && autoInstallOn
		if activeTree != tree || !trusted || tree.tools == nil || !autoInstallOn {
			// Immediately cancel in-flight sync work when switching projects, revoking trust,
			// or disabling automatic LSP installation.
			tree.toolSync.stop()
			if tree.lsp != nil && tree.lsp.clearAutoSyncActive() {
				tree.lsp.revision.Update(func(n uint64) uint64 { return n + 1 })
			}
			return
		}
		if policyChanged || reEnabled {
			// Immediately cancel superseded in-flight downloads when preferences/policy change.
			tree.toolSync.cancelInFlight()
			if tree.lsp != nil {
				clear(tree.lsp.autoSyncAttempted)
				if reEnabled {
					for sid := range tree.lsp.autoSyncFailed {
						if spec, ok := w.lspSpecByID(sid); ok {
							if toolID := w.toolSpecForLSP(spec).ID; toolID != "" {
								w.toolchainManager().ClearFailureCooldown(toolID)
							}
						}
					}
					if tree.lsp.clearAllAutoSyncFailures(tree) {
						tree.lsp.revision.Update(func(n uint64) uint64 { return n + 1 })
					}
				}
			}
		}
		snap := core.Untracked(cx, func() projectToolSyncSnapshot {
			return w.captureProjectToolSyncSnapshot(tree, policyGen)
		})
		w.scheduleProjectToolSyncWithPolicy(tree, snap, false, policyChanged)
	})

	if !w.autoToolSyncAllowed() {
		return
	}

	// Lightweight background watcher for external manifest/source file additions
	// or edits on disk (including nested manifests) AND periodic re-check timer
	// for long-lived idle open projects.
	watchCtx, cancelWatch := context.WithCancel(cx.Context())
	cx.Cleanup(cancelWatch)
	interval := w.autoToolSyncWatchIntervalDuration()
	recheckInterval := w.autoToolSyncRecheckIntervalDuration()
	managedToolsDir := w.toolchainManager().ToolsDir()

	var (
		windowFocused atomic.Bool
		isForeground  atomic.Bool
		lastRegainNs  atomic.Int64
	)
	focusSettle := min(1500*time.Millisecond, recheckInterval)
	watchSettle := min(1500*time.Millisecond, interval)
	focusWake := make(chan struct{}, 1)
	notifyFocus := func(regained bool) {
		if windowFocused.Load() && isForeground.Load() {
			if regained {
				lastRegainNs.Store(time.Now().UnixNano())
			}
			select {
			case focusWake <- struct{}{}:
			default:
			}
		}
	}
	var focusEffectInit bool
	cx.Effect(func() {
		focused := cx.Env().Lifecycle() == core.LifecycleActive && cx.Env().WindowFocused()
		prev := windowFocused.Swap(focused)
		if !focusEffectInit {
			focusEffectInit = true
			if focused {
				notifyFocus(false)
			}
			return
		}
		if focused && !prev {
			notifyFocus(true)
		}
	})
	var fgEffectInit bool
	cx.Effect(func() {
		fg := w.project.Get() == tree
		prev := isForeground.Swap(fg)
		if !fgEffectInit {
			fgEffectInit = true
			if fg {
				notifyFocus(false)
			}
			return
		}
		if fg && !prev {
			notifyFocus(true)
		}
	})

	go func() {
		watchTicker := time.NewTicker(interval)
		defer watchTicker.Stop()
		recheckTicker := time.NewTicker(recheckInterval)
		defer recheckTicker.Stop()

		runRecheck := func() {
			if !w.lspAutoInstallEnabledAtomic() || !windowFocused.Load() || !isForeground.Load() {
				return
			}
			if tree.lsp == nil || !tree.lsp.trusted.Load() {
				return
			}
			cx.Post(func() {
				if cx.Disposed() || w.disposed || w.project.Get() != tree || !tree.trusted.Get() || tree.tools == nil || !w.lspAutoInstallEnabled() {
					return
				}
				policyGen := w.updateLiveToolPolicy(tree, true)
				snap := w.captureProjectToolSyncSnapshot(tree, policyGen)
				w.scheduleProjectToolSync(tree, snap, false)
			})
		}

		var (
			lastFP     string
			recheckDue bool
		)
		for {
			select {
			case <-watchCtx.Done():
				return
			case <-focusWake:
				if !recheckDue {
					continue
				}
				// Defer idle-accumulated rechecks briefly after focus regain so
				// initial clicks, keystrokes, and tab switches are never delayed.
				if focusSettle > 0 {
					settle := time.NewTimer(focusSettle)
					select {
					case <-watchCtx.Done():
						settle.Stop()
						return
					case <-settle.C:
					}
				}
				if !w.lspAutoInstallEnabledAtomic() || !windowFocused.Load() || !isForeground.Load() {
					continue
				}
				recheckDue = false
				runRecheck()
			case <-recheckTicker.C:
				if !w.lspAutoInstallEnabledAtomic() {
					continue
				}
				if !windowFocused.Load() || !isForeground.Load() {
					recheckDue = true
					continue
				}
				recheckDue = false
				runRecheck()
			case <-watchTicker.C:
				if !w.lspAutoInstallEnabledAtomic() || !windowFocused.Load() || !isForeground.Load() {
					continue
				}
				// Never delay initial baseline capture (lastFP == ""); only
				// defer ticks landing immediately after a real focus regain.
				if lastFP != "" && watchSettle > 0 {
					if regainedAt := lastRegainNs.Load(); regainedAt > 0 && time.Since(time.Unix(0, regainedAt)) < watchSettle {
						continue
					}
				}
				// Only scan while project is trusted (tree.lsp.trusted is atomic).
				if tree.lsp == nil || !tree.lsp.trusted.Load() {
					lastFP = ""
					continue
				}
				_, fp := detectProjectLanguagesAndFingerprint(watchCtx, tree.root.Path, nil, nil, filetypes.Settings{}, managedToolsDir)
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
						if cx.Disposed() || w.disposed || w.project.Get() != tree || !tree.trusted.Get() || tree.tools == nil || !w.lspAutoInstallEnabled() {
							return
						}
						policyGen := w.updateLiveToolPolicy(tree, true)
						snap := w.captureProjectToolSyncSnapshot(tree, policyGen)
						w.scheduleProjectToolSync(tree, snap, false)
					})
				}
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
	if !w.lspAutoInstallEnabled() {
		return
	}
	if tree.toolSync == nil {
		tree.toolSync = &projectToolSync{}
	}
	policyGen := w.updateLiveToolPolicy(tree, true)
	snap := w.captureProjectToolSyncSnapshot(tree, policyGen)
	w.scheduleProjectToolSync(tree, snap, force)
}

func (w *workbench) scheduleProjectToolSync(tree *projectTree, snap projectToolSyncSnapshot, force bool) {
	w.scheduleProjectToolSyncWithPolicy(tree, snap, force, false)
}

func (w *workbench) scheduleProjectToolSyncWithPolicy(tree *projectTree, snap projectToolSyncSnapshot, force bool, cancelRunning bool) {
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
	ts.debounceSeq++
	dSeq := ts.debounceSeq
	ts.debounceTimer = time.AfterFunc(debounce, func() {
		if parentCtx.Err() != nil {
			return
		}
		ts.mu.Lock()
		if ts.debounceSeq != dSeq {
			ts.mu.Unlock()
			return
		}
		ts.debounceTimer = nil
		if ts.running && !cancelRunning {
			// A healthy sync under the same policy is already in flight (e.g.
			// tree.revision updated mid-download on project open): let it finish
			// without cancelling and re-downloading, and coalesce one follow-up.
			ts.pendingResync = true
			ts.pendingSnap = snap
			ts.pendingForce = ts.pendingForce || force
			ts.mu.Unlock()
			return
		}
		if ts.cancelRun != nil {
			ts.cancelRun()
		}
		ts.activeRunSeq++
		runSeq := ts.activeRunSeq
		runCtx, cancel := context.WithCancel(parentCtx)
		ts.cancelRun = cancel
		ts.running = true
		ts.pendingResync = false
		ts.pendingForce = false
		ts.mu.Unlock()

		go w.launchProjectToolSync(runCtx, cancel, parentCtx, tree, runSeq, snap, force)
	})
	ts.mu.Unlock()
}

func (w *workbench) launchProjectToolSync(runCtx context.Context, cancel context.CancelFunc, parentCtx context.Context, tree *projectTree, seq uint64, snap projectToolSyncSnapshot, force bool) {
	defer cancel()
	w.runProjectToolSync(runCtx, tree, seq, snap, force)

	ts := tree.toolSync
	if ts == nil {
		return
	}
	ts.mu.Lock()
	if ts.activeRunSeq != seq {
		ts.mu.Unlock()
		return
	}
	if ts.pendingResync && parentCtx.Err() == nil {
		nextSnap := ts.pendingSnap
		nextForce := ts.pendingForce
		ts.pendingResync = false
		ts.pendingForce = false
		ts.activeRunSeq++
		nextSeq := ts.activeRunSeq
		nextCtx, nextCancel := context.WithCancel(parentCtx)
		ts.cancelRun = nextCancel
		ts.running = true
		ts.mu.Unlock()
		go w.launchProjectToolSync(nextCtx, nextCancel, parentCtx, tree, nextSeq, nextSnap, nextForce)
		return
	}
	ts.running = false
	ts.cancelRun = nil
	idleNow := ts.debounceTimer == nil
	ts.mu.Unlock()
	if idleNow && w.cx != nil && !w.disposedAtomic.Load() && tree.lsp != nil {
		w.cx.Post(func() {
			if w.disposed || w.cx.Disposed() || tree.lsp == nil {
				return
			}
			if tree.toolSync.isIdle() && tree.lsp.clearAutoSyncActive() {
				tree.lsp.revision.Update(func(n uint64) uint64 { return n + 1 })
			}
		})
	}
}

func (w *workbench) runProjectToolSync(ctx context.Context, tree *projectTree, seq uint64, snap projectToolSyncSnapshot, force bool) {
	if ctx.Err() != nil {
		return
	}
	// Defense-in-depth trust check: never sync tools for untrusted projects.
	if tree.lsp != nil && !tree.lsp.trusted.Load() {
		return
	}

	languages, markerDirs, fp := detectProjectLanguagesMarkersAndFingerprint(ctx, snap.projectRoot, snap.openFiles, snap.openLanguages, snap.fileTypes, snap.managedToolsDir)
	if ctx.Err() != nil {
		return
	}

	mgr := w.toolchainManager()
	plan := planProjectToolSyncWithMarkers(mgr, snap, languages, markerDirs, force)
	if ctx.Err() != nil {
		return
	}
	if lp := w.liveToolPolicy; lp != nil && snap.projectRoot != "" {
		lp.mu.Lock()
		if lp.activeProjectRoot == snap.projectRoot && (snap.policyGen == 0 || lp.policyGen == snap.policyGen) {
			if lp.demandsByProject == nil {
				lp.demandsByProject = make(map[string]map[string][]string)
			}
			lp.demandsByProject[snap.projectRoot] = plan.demands
		}
		lp.mu.Unlock()
	}

	fullFP := fp + "|" + plan.policyFingerprint
	ts := tree.toolSync
	ts.mu.Lock()
	if ts.activeRunSeq != seq {
		ts.mu.Unlock()
		return
	}
	ts.lastFingerprint = fullFP
	ts.mu.Unlock()

	if len(plan.requests) == 0 {
		if w.cx != nil && !w.disposedAtomic.Load() && tree.lsp != nil {
			w.cx.Post(func() {
				if w.disposed || w.cx.Disposed() || tree.lsp == nil {
					return
				}
				if tree.toolSync.isIdle() && tree.lsp.clearAutoSyncActive() {
					tree.lsp.revision.Update(func(n uint64) uint64 { return n + 1 })
				}
			})
		}
		if cb := w.autoToolSyncOnDone; cb != nil {
			cb(projectToolSyncReport{ProjectRoot: snap.projectRoot, Languages: languages})
		}
		return
	}

	var (
		attemptedLSPIDs []string
		missingLSPIDs   []string
	)
	for _, planned := range plan.requests {
		if planned.kind != toolKindLSP || planned.serverID == "" {
			continue
		}
		attemptedLSPIDs = append(attemptedLSPIDs, planned.serverID)
		if spec, ok := toolchain.LookupSpec(planned.req.ToolID); ok {
			if pre := mgr.Resolve(spec, planned.req.ResolveOpts); !pre.Found {
				missingLSPIDs = append(missingLSPIDs, planned.serverID)
			}
		}
	}
	if len(missingLSPIDs) > 0 && w.cx != nil && !w.disposedAtomic.Load() && tree.lsp != nil {
		activeIDs := slices.Clone(missingLSPIDs)
		w.cx.Post(func() {
			if w.disposed || w.cx.Disposed() || tree.lsp == nil || !tree.trusted.Get() || !w.lspAutoInstallEnabled() {
				return
			}
			changed := false
			for _, sid := range activeIDs {
				tree.lsp.autoSyncAttempted[sid] = true
				if !tree.lsp.autoSyncActive[sid] {
					tree.lsp.autoSyncActive[sid] = true
					changed = true
				}
			}
			if changed {
				tree.lsp.revision.Update(func(n uint64) uint64 { return n + 1 })
			}
		})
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
		toolID := req.ToolID
		adapterKey := planned.adapterKey
		if adapterKey == "" {
			adapterKey = planned.serverID
		}
		expectedPin := req.PinnedVersion
		req.PolicyCheck = func() error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if tree.lsp != nil && !tree.lsp.trusted.Load() {
				return lsp.ErrUntrustedProject
			}
			return w.checkLiveSyncPolicy(ctx, snap.projectRoot, toolID, adapterKey, expectedPin, snap.policyGen)
		}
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
			if err := r.PolicyCheck(); err != nil {
				results[idx] = toolchain.SyncToolResult{ToolID: r.ToolID, Action: toolchain.SyncFailed, Err: err}
				return
			}
			results[idx] = mgr.SyncTool(ctx, r)
		}(i, req)
	}
	wg.Wait()

	if ctx.Err() != nil {
		if len(attemptedLSPIDs) > 0 && w.cx != nil && !w.disposedAtomic.Load() && tree.lsp != nil {
			clearIDs := slices.Clone(attemptedLSPIDs)
			w.cx.Post(func() {
				if w.disposed || w.cx.Disposed() || tree.lsp == nil {
					return
				}
				changed := false
				for _, sid := range clearIDs {
					if tree.lsp.autoSyncActive[sid] {
						delete(tree.lsp.autoSyncActive, sid)
						changed = true
					}
				}
				if tree.toolSync.isIdle() && tree.lsp.clearAutoSyncActive() {
					changed = true
				}
				if changed {
					tree.lsp.revision.Update(func(n uint64) uint64 { return n + 1 })
				}
			})
		}
		return
	}

	var changedLSP, changedDAP, changedJavaDebug bool
	var installedLSPIDs []string
	var failedLSPs map[string]string
	var cooldownLSPIDs []string
	for i, res := range results {
		kind := plan.requests[i].kind
		sid := plan.requests[i].serverID
		switch res.Action {
		case toolchain.SyncInstalled, toolchain.SyncUpgraded:
			if kind == toolKindDebugger {
				changedDAP = true
				if res.ToolID == "java-debug" {
					changedJavaDebug = true
				}
			} else {
				changedLSP = true
				installedLSPIDs = append(installedLSPIDs, sid)
			}
			if kind == toolKindLSP && tree.lsp != nil && sid != "" {
				tree.lsp.appendLog(sid, fmt.Sprintf("auto-sync %s %s", res.Action, res.State.ActiveVersion))
			}
		case toolchain.SyncStaged:
			if kind == toolKindLSP && tree.lsp != nil && sid != "" {
				tree.lsp.appendLog(sid, fmt.Sprintf("staged update %s (will activate when session is idle)", res.State.PendingVersion))
			}
		case toolchain.SyncFailed:
			if kind == toolKindLSP && tree.lsp != nil && sid != "" && res.Err != nil {
				sanitized := sanitizeSyncLogMessage(res.Err.Error(), snap.managedToolsDir)
				tree.lsp.appendLog(sid, "auto-sync deferred: "+sanitized)
				if !res.Resolution.Found && res.State.ActiveVersion == "" && !isAutoSyncNonUserError(res.Err) {
					if failedLSPs == nil {
						failedLSPs = make(map[string]string)
					}
					failedLSPs[sid] = sanitized
				}
			}
		case toolchain.SyncSkippedCooldown:
			if kind == toolKindLSP && sid != "" && !res.Resolution.Found {
				cooldownLSPIDs = append(cooldownLSPIDs, sid)
			}
		}
	}
	if changedJavaDebug {
		w.refreshJavaDebugBundleCacheInBackground()
	}

	if (changedLSP || changedDAP || len(attemptedLSPIDs) > 0 || len(failedLSPs) > 0 || len(cooldownLSPIDs) > 0) && w.cx != nil {
		w.cx.Post(func() {
			if w.disposed || w.cx.Disposed() {
				return
			}
			lspStatusChanged := false
			if tree.lsp != nil {
				for _, sid := range attemptedLSPIDs {
					if tree.lsp.autoSyncActive[sid] {
						delete(tree.lsp.autoSyncActive, sid)
						lspStatusChanged = true
					}
				}
				if tree.toolSync.isIdle() && tree.lsp.clearAutoSyncActive() {
					lspStatusChanged = true
				}
				for _, sid := range installedLSPIDs {
					if sid != "" {
						delete(tree.lsp.promptedMissing, sid)
						tree.lsp.clearAutoSyncFailure(sid, tree)
						lspStatusChanged = true
					}
				}
				for sid, errMsg := range failedLSPs {
					if sid == "" {
						continue
					}
					tree.lsp.autoSyncFailed[sid] = errMsg
					lspStatusChanged = true
					if w.project.Get() == tree && tree.trusted.Get() &&
						!w.isMissingLSPIgnored(tree.root.Path, sid) &&
						!tree.lsp.autoSyncFailNotified[sid] &&
						w.projectHasTabUsingLSP(tree, sid) {
						tree.lsp.autoSyncFailNotified[sid] = true
						if spec, ok := w.lspSpecByID(sid); ok {
							w.notifyAutoInstallLSPFailed(tree, spec, errMsg)
						}
					}
				}
				if len(cooldownLSPIDs) > 0 {
					cooldownMsg := locales.For(w.cx).LspAutoInstallCooldownBody()
					for _, sid := range cooldownLSPIDs {
						if sid == "" {
							continue
						}
						if tree.lsp.autoSyncFailed[sid] == "" {
							tree.lsp.autoSyncFailed[sid] = cooldownMsg
							lspStatusChanged = true
						}
						errMsg := tree.lsp.autoSyncFailed[sid]
						if w.project.Get() == tree && tree.trusted.Get() &&
							!w.isMissingLSPIgnored(tree.root.Path, sid) &&
							!tree.lsp.autoSyncFailNotified[sid] &&
							w.projectHasTabUsingLSP(tree, sid) {
							tree.lsp.autoSyncFailNotified[sid] = true
							if spec, ok := w.lspSpecByID(sid); ok {
								w.notifyAutoInstallLSPFailed(tree, spec, errMsg)
							}
						}
					}
				}
				if lspStatusChanged {
					tree.lsp.revision.Update(func(n uint64) uint64 { return n + 1 })
				}
			}
			if changedLSP || changedDAP {
				w.invalidateLanguageToolsCache()
			}
			if changedLSP && w.lspRevision != nil {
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

func isAutoSyncNonUserError(err error) bool {
	return err == nil ||
		errors.Is(err, context.Canceled) ||
		errors.Is(err, toolchain.ErrPolicyCanceled) ||
		errors.Is(err, lsp.ErrUntrustedProject) ||
		errors.Is(err, toolchain.ErrVersionPinned)
}

var (
	logURLPattern    = regexp.MustCompile(`https?://[^\s)"'<>]+`)
	logBearerPattern = regexp.MustCompile(`(?i)\b(authorization\s*[:=]\s*(?:bearer|basic|token)|bearer|token\s*[:=]|password\s*[:=]|secret\s*[:=]|api[_-]?key\s*[:=])\s*([A-Za-z0-9._~+/=-]+)`)
)

// sanitizeSyncLogMessage removes URL query parameters, embedded URL credentials,
// bearer/auth tokens, and sensitive local path prefixes from background sync logs
// and bounds message length so raw subprocess stdout/stderr never leaks secrets.
func sanitizeSyncLogMessage(msg, managedToolsDir string) string {
	if msg == "" {
		return ""
	}
	cleaned := logURLPattern.ReplaceAllStringFunc(msg, func(raw string) string {
		u, err := url.Parse(raw)
		if err != nil || u == nil {
			return raw
		}
		if u.User != nil {
			u.User = url.User("redacted")
		}
		if u.RawQuery != "" {
			u.RawQuery = ""
		}
		u.Fragment = ""
		return u.String()
	})
	cleaned = logBearerPattern.ReplaceAllString(cleaned, "$1 [redacted]")
	if managedToolsDir != "" {
		cleaned = strings.ReplaceAll(cleaned, filepath.Clean(managedToolsDir), "<managed-tools>")
		cleaned = strings.ReplaceAll(cleaned, filepath.ToSlash(filepath.Clean(managedToolsDir)), "<managed-tools>")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cleaned = strings.ReplaceAll(cleaned, filepath.Clean(home), "~")
		cleaned = strings.ReplaceAll(cleaned, filepath.ToSlash(filepath.Clean(home)), "~")
	}
	cleaned = strings.ReplaceAll(cleaned, "\r\n", " ")
	cleaned = strings.ReplaceAll(cleaned, "\n", " ")
	if len(cleaned) > 400 {
		cleaned = cleaned[:400] + "..."
	}
	return cleaned
}

type plannedToolSync struct {
	kind       languageToolKind
	serverID   string
	adapterKey string
	req        toolchain.SyncToolRequest
}

type projectToolSyncPlan struct {
	requests          []plannedToolSync
	policyFingerprint string
	demands           map[string][]string
}

func planProjectToolSync(mgr *toolchain.Manager, snap projectToolSyncSnapshot, languages []string, force bool) projectToolSyncPlan {
	return planProjectToolSyncWithMarkers(mgr, snap, languages, nil, force)
}

func planProjectToolSyncWithMarkers(mgr *toolchain.Manager, snap projectToolSyncSnapshot, languages, markerDirs []string, force bool) projectToolSyncPlan {
	if len(languages) == 0 {
		return projectToolSyncPlan{demands: make(map[string][]string)}
	}
	var (
		out         []plannedToolSync
		seenTool    = make(map[string]bool)
		selectedLSP = make(map[string]bool)
		demands     = make(map[string][]string)
		fpParts     []string
	)
	addDemand := func(toolID, key string) {
		if toolID == "" || key == "" {
			return
		}
		if !slices.Contains(demands[toolID], key) {
			demands[toolID] = append(demands[toolID], key)
		}
	}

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
			MarkerRoots:      markerDirs,
			Catalog:          catalog,
			ProjectPrimary:   projPrimary,
			GlobalPrimary:    snap.lspGlobal.PrimaryByLang,
			ProjectOverrides: projOverrides,
			GlobalOverrides:  snap.lspGlobal.Overrides,
			Resolver:         resolveForLSP,
		})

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

		for _, cand := range selPlan.Candidates {
			if cand.Disabled && cand.Spec.Role == lsp.RolePrimary && !cand.Spec.Custom && cand.Spec.ToolID != "" {
				if _, trusted := toolchain.LookupSpec(cand.Spec.ToolID); trusted {
					addDemand(cand.Spec.ToolID, cand.Spec.ID)
				}
			}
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
			addDemand(spec.ToolID, spec.ID)
			disabled, resolveOpts := effectiveLSPOpts(spec.ID, projOverrides)
			if disabled {
				// Filter disabled BEFORE deduplicating shared tools.
				continue
			}
			selectedLSP[spec.ID] = true
			if seenTool[spec.ToolID] {
				continue
			}
			seenTool[spec.ToolID] = true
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

	// 2. Plan DAP debuggers for every detected language (aligned with real debug launch paths).
	for _, lang := range languages {
		adapter, ok := findDAPAdapterForLanguage(snap.dapSpecs, lang)
		if !ok {
			continue
		}
		// Unified debug launch alignment (P1-4):
		// - Go local debugging uses built-in in-process Delve (internal/godebug);
		//   never auto-download a redundant external `dlv` binary.
		if adapter.ID == "dlv" {
			if spec, ok := toolchain.LookupSpec("dlv"); ok {
				// Only check updates if user already has an IDE-managed dlv installed.
				if res := mgr.Resolve(spec, toolchain.ResolveOptions{ProjectRoot: snap.projectRoot}); !res.Found || res.Source != toolchain.SourceIDEManaged {
					continue
				}
			} else {
				continue
			}
		}
		// - Java `java-debug` is an OSGi bundle consumed by Eclipse JDT.LS via
		//   initializationOptions.bundles, not a standalone stdio DAP binary.
		//   Only auto-provision it when jdtls is selected for this project.
		if adapter.ID == "java-debug" && !selectedLSP["jdtls"] {
			continue
		}

		toolID, customPath := selectDAPToolForSync(mgr, snap, adapter)
		if toolID == "" {
			continue
		}
		if _, trusted := toolchain.LookupSpec(toolID); !trusted {
			continue
		}
		addDemand(toolID, adapter.ID)
		// P2: Filter disabled adapters BEFORE deduplicating shared tools (e.g.
		// disabling cpp-codelldb must NOT block rust-codelldb from installing codelldb).
		disabled, pin, globalCustom, projectCustom := debuggerAdapterPolicyFromSettings(snap.debuggerSettings, snap.projectRoot, adapter.ID, toolID)
		if disabled {
			fpParts = append(fpParts, fmt.Sprintf("dap-disabled:%s:%s", adapter.ID, toolID))
			continue
		}
		if seenTool[toolID] {
			continue
		}
		seenTool[toolID] = true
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
			kind:       toolKindDebugger,
			adapterKey: adapter.ID,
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
		demands:           demands,
	}
}

// computeProjectToolDemands returns the exact map of toolID -> demanded
// server/adapter keys for a project's detected languages WITHOUT touching
// toolchain.Manager locks (so it is safe to call from policyCheck callbacks
// inside ActivatePendingWithPolicy).
func computeProjectToolDemands(snap projectToolSyncSnapshot, languages, markerDirs []string) map[string][]string {
	demands := make(map[string][]string)
	if len(languages) == 0 {
		return demands
	}
	addDemand := func(toolID, key string) {
		if toolID == "" || key == "" {
			return
		}
		if !slices.Contains(demands[toolID], key) {
			demands[toolID] = append(demands[toolID], key)
		}
	}

	catalog := make([]lsp.ServerSpec, len(defaultLSPCatalog), len(defaultLSPCatalog)+len(snap.lspGlobal.CustomServers))
	copy(catalog, defaultLSPCatalog)
	for _, cs := range snap.lspGlobal.CustomServers {
		norm := cs.Normalize()
		norm.Custom = true
		catalog = append(catalog, norm)
	}
	// Pure non-locking resolver: demand determination depends on project
	// languages, markers, and overrides — never on toolchain.Manager.mu.
	noopResolve := func(_ lsp.ServerSpec, _ toolchain.ResolveOptions) toolchain.Resolution {
		return toolchain.Resolution{}
	}

	selectedLSP := make(map[string]bool)
	for _, lang := range languages {
		projPrimary := maps.Clone(snap.lspProject.PrimaryByLang)
		projOverrides := cloneLSPServerConfigMap(snap.lspProject.Overrides)
		projPrimary, projOverrides = resolveBridgedLSPSelection(snap.projectRoot, lang, snap.bridgeInputs, projPrimary, projOverrides)

		selPlan := lsp.SelectServers(lsp.SelectionRequest{
			LanguageID:       lang,
			ProjectRoot:      snap.projectRoot,
			MarkerRoots:      markerDirs,
			Catalog:          catalog,
			ProjectPrimary:   projPrimary,
			GlobalPrimary:    snap.lspGlobal.PrimaryByLang,
			ProjectOverrides: projOverrides,
			GlobalOverrides:  snap.lspGlobal.Overrides,
			Resolver:         noopResolve,
		})
		for _, entry := range selPlan.Candidates {
			spec := entry.Spec
			if spec.Custom || spec.ToolID == "" {
				continue
			}
			if _, trusted := toolchain.LookupSpec(spec.ToolID); !trusted {
				continue
			}
			if entry.Active {
				selectedLSP[spec.ID] = true
				addDemand(spec.ToolID, spec.ID)
			} else if entry.Disabled && entry.Spec.Role == lsp.RolePrimary {
				addDemand(spec.ToolID, spec.ID)
			}
		}
	}

	for _, lang := range languages {
		adapter, ok := findDAPAdapterForLanguage(snap.dapSpecs, lang)
		if !ok {
			continue
		}
		if adapter.ID == "java-debug" && !selectedLSP["jdtls"] {
			continue
		}
		toolID := selectDAPToolIDForDemand(snap, adapter)
		if toolID == "" {
			continue
		}
		if _, trusted := toolchain.LookupSpec(toolID); !trusted {
			continue
		}
		addDemand(toolID, adapter.ID)
	}
	return demands
}

func selectDAPToolIDForDemand(snap projectToolSyncSnapshot, adapter dapclient.AdapterSpec) string {
	switch adapter.ID {
	case "cpp-codelldb":
		switch snap.cppPrefs.PreferredDebugger {
		case "disabled":
			return ""
		case "codelldb":
			return "codelldb"
		case "gdb":
			return "gdb"
		case "lldb-dap":
			return "lldb-dap"
		}
		if snap.cppPrefs.LLDBDAPPath != "" && !toolchain.IsThirdPartyIDEToolPath(snap.cppPrefs.LLDBDAPPath, snap.managedToolsDir) {
			return "lldb-dap"
		}
		if snap.cppPrefs.GDBPath != "" && !toolchain.IsThirdPartyIDEToolPath(snap.cppPrefs.GDBPath, snap.managedToolsDir) {
			return "gdb"
		}
	case "dart-debug":
		return ""
	}
	if adapter.ToolID != "" {
		return adapter.ToolID
	}
	if all := adapter.AllToolIDs(); len(all) > 0 {
		return all[0]
	}
	return ""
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
	switch adapter.ID {
	case "cpp-codelldb":
		switch snap.cppPrefs.PreferredDebugger {
		case "disabled":
			return "", ""
		case "codelldb":
			return "codelldb", ""
		case "gdb":
			if snap.cppPrefs.GDBPath != "" && !toolchain.IsThirdPartyIDEToolPath(snap.cppPrefs.GDBPath, snap.managedToolsDir) {
				return "gdb", snap.cppPrefs.GDBPath
			}
			return "gdb", ""
		case "lldb-dap":
			if snap.cppPrefs.LLDBDAPPath != "" && !toolchain.IsThirdPartyIDEToolPath(snap.cppPrefs.LLDBDAPPath, snap.managedToolsDir) {
				return "lldb-dap", snap.cppPrefs.LLDBDAPPath
			}
			return "lldb-dap", ""
		}
		if snap.cppPrefs.LLDBDAPPath != "" && !toolchain.IsThirdPartyIDEToolPath(snap.cppPrefs.LLDBDAPPath, snap.managedToolsDir) {
			return "lldb-dap", snap.cppPrefs.LLDBDAPPath
		}
		if snap.cppPrefs.GDBPath != "" && !toolchain.IsThirdPartyIDEToolPath(snap.cppPrefs.GDBPath, snap.managedToolsDir) {
			return "gdb", snap.cppPrefs.GDBPath
		}
	case "swift-lldb":
		if snap.swiftPrefs.ToolchainPath != "" && !toolchain.IsThirdPartyIDEToolPath(snap.swiftPrefs.ToolchainPath, snap.managedToolsDir) {
			if cand := findBinaryInToolchainDir(snap.swiftPrefs.ToolchainPath, "lldb-dap"); cand != "" && !toolchain.IsThirdPartyIDEToolPath(cand, snap.managedToolsDir) {
				return "lldb-dap", cand
			}
		}
	case "rdbg":
		if snap.rubyPrefs.InterpreterPath != "" && !toolchain.IsThirdPartyIDEToolPath(snap.rubyPrefs.InterpreterPath, snap.managedToolsDir) {
			if cand := findBinaryInToolchainDir(filepath.Dir(snap.rubyPrefs.InterpreterPath), "rdbg"); cand != "" && !toolchain.IsThirdPartyIDEToolPath(cand, snap.managedToolsDir) {
				return "rdbg", cand
			}
		}
	case "dart-debug":
		// SDK-bundled dart/flutter debug adapter; not separately downloadable.
		return "", ""
	}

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
	".git":                true,
	".hg":                 true,
	".svn":                true,
	".idea":               true,
	".vscode":             true,
	".vscode-insiders":    true,
	".vscode-oss":         true,
	".vscode-server":      true,
	".cursor":             true,
	".cursor-server":      true,
	".windsurf":           true,
	".zed":                true,
	".jetbrains":          true,
	".antigravity":        true,
	".antigravity-server": true,
	".kiro":               true,
	".trae":               true,
	".nativeidea":         true,
	".gradle":             true,
	".mvn":                true,
	".venv":               true,
	"venv":                true,
	"__pycache__":         true,
	".mypy_cache":         true,
	".ruff_cache":         true,
	".pytest_cache":       true,
	"node_modules":        true,
	"vendor":              true,
	"target":              true,
	"build":               true,
	"dist":                true,
	"out":                 true,
	".next":               true,
	".nuxt":               true,
	".dart_tool":          true,
	"pods":                true,
	"bin":                 true,
	"obj":                 true,
}

// nonAutoScanLanguages are generic data/documentation formats that commonly
// appear in every repository (README.md, CI YAML, lock/config JSON/TOML/XML)
// and should not trigger automatic LSP downloads during passive directory scans.
// Explicitly opened editor tabs (such as HTML/CSS) are still recognized.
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

// openTabAutoSyncLanguages lists non-code markup/style/config languages that
// ARE recognized when the user explicitly opens a file of that type in an editor tab.
var openTabAutoSyncLanguages = map[string]bool{
	"html":             true,
	"css":              true,
	"scss":             true,
	"less":             true,
	"sass":             true,
	"json":             true,
	"jsonc":            true,
	"yaml":             true,
	"toml":             true,
	"xml":              true,
	"markdown":         true,
	"mdx":              true,
	"restructuredtext": true,
	"dotenv":           true,
}

// manifestLanguagesForFilename maps well-known project manifest filenames to
// the programming language ecosystem(s) they declare. Project manifest files
// are NEVER executed and NEVER parsed for download URLs or install commands.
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

// detectProjectLanguagesAndFingerprint scans projectRoot with strict depth,
// entry, and third-party IDE isolation bounds to determine all languages
// present via project manifests (including nested manifests), source files,
// and explicitly opened editor tabs (including HTML/CSS), returning sorted
// language IDs and a stable change-detection fingerprint.
func detectProjectLanguagesAndFingerprint(
	ctx context.Context,
	projectRoot string,
	openFiles []string,
	openLanguages []string,
	ftSettings filetypes.Settings,
	managedToolsDir string,
) ([]string, string) {
	langs, _, fp := detectProjectLanguagesMarkersAndFingerprint(ctx, projectRoot, openFiles, openLanguages, ftSettings, managedToolsDir)
	return langs, fp
}

// detectProjectLanguagesMarkersAndFingerprint additionally returns the sorted
// list of subproject directories containing manifest/marker files (SubmoduleMarkers)
// so auxiliary LSP servers (such as Ruff) activate for nested submodules too.
func detectProjectLanguagesMarkersAndFingerprint(
	ctx context.Context,
	projectRoot string,
	openFiles []string,
	openLanguages []string,
	ftSettings filetypes.Settings,
	managedToolsDir string,
) ([]string, []string, string) {
	langSet := make(map[string]struct{})
	markerDirSet := make(map[string]struct{})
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
		case "mdx":
			lang = "markdown"
		}
		langSet[lang] = struct{}{}
	}

	// Explicitly opened tabs recognize both code languages and web/config languages (HTML/CSS/etc.).
	for _, lang := range openLanguages {
		lang = strings.ToLower(strings.TrimSpace(lang))
		if lang == "" {
			continue
		}
		if !nonAutoScanLanguages[lang] || openTabAutoSyncLanguages[lang] {
			addLang(lang)
		}
	}
	for _, p := range openFiles {
		if isExcludedAutoSyncPath(projectRoot, p, managedToolsDir) {
			continue
		}
		for _, dir := range ancestorDirsWithinRoot(projectRoot, p) {
			markerDirSet[dir] = struct{}{}
		}
		base := filepath.Base(p)
		if mLangs, isManifest := manifestLanguagesForFilename(base); isManifest {
			for _, ml := range mLangs {
				addLang(ml)
			}
		}
		if detected := ftSettings.Detect(base, ""); detected != "" {
			ld := strings.ToLower(detected)
			if !nonAutoScanLanguages[ld] || openTabAutoSyncLanguages[ld] {
				addLang(ld)
			}
		}
	}

	if projectRoot != "" {
		cleanRoot := filepath.Clean(projectRoot)
		useFastExt := len(ftSettings.Associations) == 0 && len(ftSettings.Overrides) == 0 &&
			len(ftSettings.IgnoredNames) == 0 && len(ftSettings.Exclude) == 0
		rootIsThirdParty := toolchain.IsThirdPartyIDEToolPath(cleanRoot, managedToolsDir)
		visited := 0
		_ = filepath.WalkDir(cleanRoot, func(path string, d fs.DirEntry, walkErr error) error {
			if ctx != nil && ctx.Err() != nil {
				return ctx.Err()
			}
			if walkErr != nil {
				return nil
			}
			if path == cleanRoot {
				if rootIsThirdParty {
					return filepath.SkipDir
				}
				return nil
			}
			rel, err := filepath.Rel(cleanRoot, path)
			if err != nil {
				return nil
			}
			relSlash := filepath.ToSlash(rel)
			depth := strings.Count(relSlash, "/") + 1
			name := d.Name()
			lower := strings.ToLower(name)
			if d.IsDir() {
				// P1-1(b): Never traverse or detect languages from third-party IDE
				// or legacy brand directories inside or mounted beneath a project.
				if skipScanDirs[lower] || depth > autoToolSyncMaxScanDepth || toolchain.IsThirdPartyIDEToolPath(path, managedToolsDir) {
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
				if dir := filepath.Dir(path); dir != "" && dir != cleanRoot {
					markerDirSet[dir] = struct{}{}
				}
				// P2: Watch content changes (size + mtime) for manifest/marker files at
				// ANY scanned depth (root AND nested subproject directories).
				if isMarkerContentWatchedFile(lower) {
					if info, statErr := d.Info(); statErr == nil {
						markerTokens = append(markerTokens, relSlash+":"+strconv.FormatInt(info.Size(), 10)+":"+strconv.FormatInt(info.ModTime().UnixNano(), 10))
					}
				} else {
					markerTokens = append(markerTokens, "m:"+relSlash)
				}
				return nil
			}

			if useFastExt {
				if fastLang, known := fastAutoSyncLanguageByExt(lower); known {
					if fastLang != "" && !nonAutoScanLanguages[fastLang] {
						addLang(fastLang)
					}
					return nil
				}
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
	markerDirs := make([]string, 0, len(markerDirSet))
	for dir := range markerDirSet {
		markerDirs = append(markerDirs, dir)
	}
	sort.Strings(markerDirs)
	sort.Strings(markerTokens)
	fp := strings.Join(languages, ",") + "#" + strings.Join(markerTokens, ",")
	return languages, markerDirs, fp
}

func fastAutoSyncLanguageByExt(lowerName string) (string, bool) {
	dot := strings.LastIndexByte(lowerName, '.')
	if dot <= 0 || dot+1 >= len(lowerName) {
		return "", false
	}
	switch lowerName[dot:] {
	case ".java":
		return "java", true
	case ".kt", ".kts":
		return "kotlin", true
	case ".go":
		return "go", true
	case ".py", ".pyi":
		return "python", true
	case ".ts":
		return "typescript", true
	case ".tsx":
		return "typescriptreact", true
	case ".js", ".mjs", ".cjs":
		return "javascript", true
	case ".jsx":
		return "javascriptreact", true
	case ".rs":
		return "rust", true
	case ".c":
		return "c", true
	case ".cc", ".cpp", ".cxx", ".hpp", ".hh", ".hxx":
		return "cpp", true
	case ".h":
		return "c", true
	case ".cs":
		return "csharp", true
	case ".rb":
		return "ruby", true
	case ".php":
		return "php", true
	case ".swift":
		return "swift", true
	case ".dart":
		return "dart", true
	case ".zig":
		return "zig", true
	case ".xml":
		return "xml", true
	case ".json", ".jsonc":
		return "json", true
	case ".yaml", ".yml":
		return "yaml", true
	case ".html", ".htm":
		return "html", true
	case ".css":
		return "css", true
	case ".scss":
		return "scss", true
	case ".sql":
		return "sql", true
	case ".md", ".txt", ".properties", ".class", ".jar", ".png", ".jpg", ".jpeg", ".gif", ".svg", ".ico", ".woff", ".woff2", ".ttf", ".pdf", ".log":
		return "", true
	default:
		return "", false
	}
}
