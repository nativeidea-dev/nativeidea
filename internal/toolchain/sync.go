package toolchain

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

var isoDateVersionRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// isPrereleaseVersion reports whether v looks like a prerelease tag
// (e.g. 2.0.0-alpha.1, 1.5.0-rc1, 0.9.0-beta) while treating date-based
// release tags such as 2025-03-10 as stable releases.
func isPrereleaseVersion(v string) bool {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if v == "" || isoDateVersionRe.MatchString(v) {
		return false
	}
	idx := strings.IndexByte(v, '-')
	if idx < 0 || idx == len(v)-1 {
		return false
	}
	suffix := v[idx+1:]
	for _, r := range suffix {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			return true
		}
	}
	return false
}

// IsCompatibleUpgrade verifies that a discovered release is safe and compatible
// for automatic background upgrade from activeVersion.
func (m *Manager) IsCompatibleUpgrade(spec ToolSpec, activeVersion string, info ReleaseInfo) error {
	candidate := strings.TrimSpace(info.Version)
	if candidate == "" || validateSegment(candidate) != nil {
		return fmt.Errorf("%w: invalid candidate version %q", ErrIncompatibleVersion, info.Version)
	}
	if activeVersion != "" && compareVersion(candidate, activeVersion) <= 0 {
		return fmt.Errorf("%w: candidate %q is not newer than %q", ErrIncompatibleVersion, candidate, activeVersion)
	}
	candidatePrerelease := info.Prerelease || isPrereleaseVersion(candidate)
	if activeVersion != "" && !isPrereleaseVersion(activeVersion) && candidatePrerelease {
		return fmt.Errorf("%w: refusing automatic prerelease upgrade from %q to %q", ErrIncompatibleVersion, activeVersion, candidate)
	}
	if info.Asset != nil {
		if _, err := validateDownloadURL(info.Asset.URL); err != nil {
			return fmt.Errorf("%w: %v", ErrIncompatibleVersion, err)
		}
	} else if !(!m.customProvider && spec.PackageInstall != nil) {
		return fmt.Errorf("%w: release %s for %s has no downloadable asset for this platform", ErrIncompatibleVersion, candidate, spec.ID)
	}
	if m != nil && m.compatCheck != nil {
		if err := m.compatCheck(spec, activeVersion, info); err != nil {
			return fmt.Errorf("%w: %v", ErrIncompatibleVersion, err)
		}
	}
	return nil
}

func (m *Manager) inFailureCooldown(toolID string) bool {
	if m == nil || m.failureCooldown <= 0 {
		return false
	}
	m.cooldownMu.Lock()
	ts, ok := m.lastFailure[toolID]
	m.cooldownMu.Unlock()
	if !ok {
		return false
	}
	return m.now().UTC().Sub(ts) < m.failureCooldown
}

func (m *Manager) recordFailure(toolID string) {
	if m == nil || toolID == "" {
		return
	}
	m.cooldownMu.Lock()
	if m.lastFailure == nil {
		m.lastFailure = make(map[string]time.Time)
	}
	m.lastFailure[toolID] = m.now().UTC()
	m.cooldownMu.Unlock()
}

func (m *Manager) clearFailure(toolID string) {
	if m == nil || toolID == "" {
		return
	}
	m.cooldownMu.Lock()
	delete(m.lastFailure, toolID)
	m.cooldownMu.Unlock()
}

// ClearFailureCooldown removes any recorded failure cooldown for toolID.
func (m *Manager) ClearFailureCooldown(toolID string) {
	m.clearFailure(toolID)
}

// SyncTool performs single-flight deduplicated provisioning or background update
// synchronization for a single built-in tool across all Manager instances
// sharing the same canonical managed directory:
//   - Validates strict os.Root directory boundaries (rejects symlinks/junctions).
//   - Respects disabled tools, pinned versions, custom/external paths, and live PolicyCheck.
//   - Installs missing tools strictly into NativeIDEA's managed directory with fail-closed integrity.
//   - Checks already-managed tools within the check cooldown and upgrades to
//     compatible newer non-rejected versions without downgrading.
//   - Never disrupts running sessions: upgrades are staged into a versioned
//     directory and only activated when IsActive(toolID) reports false and PolicyCheck passes.
//   - Preserves existing working versions intact on offline/network/checksum/unpack
//     failures and applies a failure cooldown to prevent retry loops.
func (m *Manager) SyncTool(ctx context.Context, req SyncToolRequest) SyncToolResult {
	toolID := strings.TrimSpace(req.ToolID)
	if toolID == "" || validateSegment(toolID) != nil {
		return SyncToolResult{ToolID: toolID, Action: SyncFailed, Err: fmt.Errorf("%w: %q", ErrInvalidToolID, req.ToolID)}
	}
	if m == nil || m.toolsDir == "" || !filepath.IsAbs(m.toolsDir) {
		return SyncToolResult{ToolID: toolID, Action: SyncFailed, Err: ErrInvalidToolsDir}
	}

	// Validate managed directory boundary BEFORE any reads, writes, or network calls.
	if err := validateManagedRootAncestors(m.toolsDir); err != nil {
		return SyncToolResult{ToolID: toolID, Action: SyncFailed, Err: err}
	}
	if toolsRoot, _, openErr := openManagedToolsRoot(m.toolsDir, false); openErr == nil {
		sym, _, lstatErr := isRootEntrySymlinkOrJunction(toolsRoot, toolID)
		_ = toolsRoot.Close()
		if lstatErr != nil {
			return SyncToolResult{ToolID: toolID, Action: SyncFailed, Err: lstatErr}
		}
		if sym {
			return SyncToolResult{ToolID: toolID, Action: SyncFailed, Err: fmt.Errorf("%w: tool directory %q is a symlink or junction", ErrUnsafeToolBoundary, toolID)}
		}
	}

	// Enforce trusted built-in catalog lookup so project content can never inject
	// download URLs, repositories, or install commands.
	requireBuiltin := req.RequireTrustedBuiltin == nil || *req.RequireTrustedBuiltin
	spec, ok := LookupSpec(toolID)
	if !ok && requireBuiltin {
		return SyncToolResult{ToolID: toolID, Action: SyncFailed, Err: fmt.Errorf("%w: %q", ErrUntrustedToolSpec, toolID)}
	}
	if !ok {
		return SyncToolResult{ToolID: toolID, Action: SyncSkippedUnsupported}
	}

	// Fast-path policy checks before entering single-flight.
	if req.Disabled {
		return SyncToolResult{ToolID: toolID, Action: SyncSkippedDisabled}
	}
	if req.ResolveOpts.Mode == ModeCustom ||
		strings.TrimSpace(req.ResolveOpts.ProjectCustomPath) != "" ||
		strings.TrimSpace(req.ResolveOpts.GlobalCustomPath) != "" {
		res := m.Resolve(spec, req.ResolveOpts)
		return SyncToolResult{ToolID: toolID, Action: SyncSkippedCustom, State: res.ManagedState, Resolution: res}
	}
	if req.PolicyCheck != nil {
		if err := req.PolicyCheck(); err != nil {
			return SyncToolResult{ToolID: toolID, Action: SyncFailed, Err: err}
		}
	}

	// Fast-path non-managed external resolution before joining cross-Manager
	// single-flight so a project with its own .venv/node_modules binary does not
	// interfere with another project needing a managed install.
	if preRes := m.Resolve(spec, req.ResolveOpts); preRes.Found && preRes.Source != SourceIDEManaged {
		action := SyncSkippedExternal
		if preRes.Source == SourceCustom {
			action = SyncSkippedCustom
		}
		return SyncToolResult{ToolID: toolID, Action: action, State: preRes.ManagedState, Resolution: preRes}
	}

	if ctx == nil {
		ctx = context.Background()
	}

	requireIntegrity := req.RequireIntegrity == nil || *req.RequireIntegrity
	flightKey := syncFlightKey{
		toolID:           toolID,
		mode:             req.ResolveOpts.Mode,
		pinnedVersion:    strings.TrimSpace(req.PinnedVersion),
		requireIntegrity: requireIntegrity,
		forceCheck:       req.ForceCheck,
	}

	// Cross-Manager single-flight deduplication keyed by (canonical toolsDir, policy-compatible key).
	// Canceling flights are atomically evicted from coord.flights so new callers never join a dying context.
	coord := getToolCoord(m.toolsDir, toolID)
	coord.flightMu.Lock()
	call, joining := coord.flights[flightKey]
	var waiterID uint64
	if joining {
		call.mu.Lock()
		if call.canceled {
			call.mu.Unlock()
			joining = false
		} else {
			if call.waiters == nil {
				call.waiters = make(map[uint64]syncWaiter)
			}
			call.nextWaiterID++
			waiterID = call.nextWaiterID
			call.waiters[waiterID] = syncWaiter{id: waiterID, ctx: ctx, policy: req.PolicyCheck}
			call.memberGen++
			call.mu.Unlock()
		}
	}
	if !joining {
		opCtx, cancel := context.WithCancel(context.Background())
		call = &inflightSync{
			waiters: map[uint64]syncWaiter{
				1: {id: 1, ctx: ctx, policy: req.PolicyCheck},
			},
			nextWaiterID: 1,
			memberGen:    1,
			cancel:       cancel,
			done:         make(chan struct{}),
		}
		waiterID = 1
		coord.flights[flightKey] = call
		coord.flightMu.Unlock()

		go func() {
			defer func() {
				cancel()
				coord.flightMu.Lock()
				if coord.flights[flightKey] == call {
					delete(coord.flights, flightKey)
				}
				coord.flightMu.Unlock()
				close(call.done)
			}()
			flightReq := req
			flightReq.PolicyCheck = call.anyPolicyAllowed
			call.result = m.syncToolOnce(withSyncFlight(opCtx, call), spec, flightReq, requireIntegrity)
		}()
	} else {
		coord.flightMu.Unlock()
	}

	select {
	case <-call.done:
		call.removeWaiterPolicy(waiterID)
		// P1-1: Deep-copy result so multiple joined waiters never share mutable maps/slices.
		res := cloneSyncToolResult(call.result)
		if joining {
			res.Deduplicated = true
		}
		return res
	case <-ctx.Done():
		coord.flightMu.Lock()
		call.mu.Lock()
		committed := call.committed
		commitAct := call.commitAction
		// P1-1: Deep-copy committed state under call.mu so concurrent post-commit
		// pruning or other waiters can NEVER race on OwnedVersions / slices!
		var commitSt ToolState
		if committed {
			commitSt = cloneToolState(call.commitState)
		}
		if _, ok := call.waiters[waiterID]; ok {
			delete(call.waiters, waiterID)
			call.memberGen++
		}
		shouldCancel := len(call.waiters) == 0
		if shouldCancel {
			call.canceled = true
			if coord.flights[flightKey] == call {
				delete(coord.flights, flightKey)
			}
		}
		call.mu.Unlock()
		coord.flightMu.Unlock()
		if shouldCancel {
			call.cancel()
		}
		// P1-B: If the atomic os.Rename commit ALREADY succeeded inside call.mu
		// before this waiter departed, return the deep-copied committed result
		// instead of context.Canceled so caller outcome and disk state are 100% consistent!
		if committed {
			return SyncToolResult{
				ToolID:       toolID,
				Action:       commitAct,
				State:        commitSt,
				Resolution:   m.Resolve(spec, req.ResolveOpts),
				Deduplicated: joining,
			}
		}
		return SyncToolResult{ToolID: toolID, Action: SyncFailed, Err: ctx.Err()}
	}
}

func (m *Manager) syncToolOnce(ctx context.Context, spec ToolSpec, req SyncToolRequest, requireIntegrity bool) SyncToolResult {
	checkPolicy := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if req.PolicyCheck != nil {
			return req.PolicyCheck()
		}
		return nil
	}
	isActive := func() bool {
		if m.IsAnyVersionInUse(spec.ID) {
			return true
		}
		if req.IsActive == nil {
			return false
		}
		return req.IsActive(spec.ID)
	}

	if err := checkPolicy(); err != nil {
		return SyncToolResult{ToolID: spec.ID, Action: SyncFailed, Err: err}
	}

	// Verify state can be read safely without boundary violations.
	if _, stateErr := m.State(spec.ID); stateErr != nil {
		return SyncToolResult{ToolID: spec.ID, Action: SyncFailed, Err: stateErr}
	}

	res := m.Resolve(spec, req.ResolveOpts)
	pin := strings.TrimSpace(req.PinnedVersion)
	if pin == "" {
		pin = strings.TrimSpace(res.ManagedState.PinnedVersion)
	}

	// If a previously staged version is waiting, policy still allows it, it is
	// not pinned/rejected, and no session is active right now across ANY Manager,
	// promote safely (re-verifying policy & active refs atomically inside ioMu).
	if res.Source == SourceIDEManaged && res.ManagedState.PendingVersion != "" &&
		pin == "" && !slices.Contains(res.ManagedState.RejectedVersions, res.ManagedState.PendingVersion) &&
		!isActive() {
		if err := checkPolicy(); err != nil {
			return SyncToolResult{ToolID: spec.ID, Action: SyncFailed, State: res.ManagedState, Resolution: res, Err: err}
		}
		if activated, err := m.ActivatePendingWithContext(ctx, spec.ID, checkPolicy); err == nil {
			res = m.Resolve(spec, req.ResolveOpts)
			res.ManagedState = activated
			if !HasUpdate(activated) && !req.ForceCheck {
				return SyncToolResult{
					ToolID:     spec.ID,
					Action:     SyncUpgraded,
					State:      activated,
					Resolution: res,
				}
			}
		} else if errors.Is(err, ErrVersionPinned) {
			return SyncToolResult{
				ToolID:     spec.ID,
				Action:     SyncSkippedPinned,
				State:      res.ManagedState,
				Resolution: res,
				Err:        err,
			}
		} else if errors.Is(err, ErrPolicyCanceled) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return SyncToolResult{
				ToolID:     spec.ID,
				Action:     SyncFailed,
				State:      res.ManagedState,
				Resolution: res,
				Err:        err,
			}
		}
	}

	// Branch 1: Tool is missing -> auto-install into NativeIDEA managed directory.
	if !res.Found {
		if pin != "" {
			return SyncToolResult{ToolID: spec.ID, Action: SyncSkippedPinned, State: res.ManagedState, Resolution: res}
		}
		if !m.CanInstall(spec) {
			return SyncToolResult{ToolID: spec.ID, Action: SyncSkippedUnsupported, State: res.ManagedState, Resolution: res}
		}
		if !req.ForceCheck && m.inFailureCooldown(spec.ID) {
			return SyncToolResult{ToolID: spec.ID, Action: SyncSkippedCooldown, State: res.ManagedState, Resolution: res}
		}
		if err := checkPolicy(); err != nil {
			return SyncToolResult{ToolID: spec.ID, Action: SyncFailed, State: res.ManagedState, Resolution: res, Err: err}
		}

		installOpts := installOptions{
			stageOnly:        false,
			requireIntegrity: requireIntegrity,
			pinnedVersion:    pin,
			rejectedVersions: res.ManagedState.RejectedVersions,
			enforceRejected:  true,
			markPendingVer:   len(res.ManagedState.RejectedVersions) > 0,
			policyCheck:      checkPolicy,
		}
		state, err := m.installOrStageLatest(ctx, spec, installOpts, "", req.Progress)
		if err != nil {
			if ctx.Err() == nil && req.PolicyCheck == nil {
				m.recordFailure(spec.ID)
			} else if ctx.Err() == nil && (req.PolicyCheck == nil || req.PolicyCheck() == nil) {
				m.recordFailure(spec.ID)
			}
			return SyncToolResult{ToolID: spec.ID, Action: SyncFailed, State: res.ManagedState, Resolution: res, Err: err}
		}
		m.clearFailure(spec.ID)
		// Stamp LastCheckedAt on fresh install so immediately reopening the project
		// does not re-query the release provider during the check cooldown window.
		coord := getToolCoord(m.toolsDir, spec.ID)
		coord.ioMu.Lock()
		m.mu.Lock()
		if fresh, readErr := m.readStateLocked(spec.ID); readErr == nil && fresh.ActiveVersion == state.ActiveVersion {
			fresh.LastCheckedAt = m.now().UTC()
			fresh.LatestAvailableVersion = fresh.ActiveVersion
			fresh.LatestAvailablePrerelease = false
			fresh.LatestAvailableDownload = nil
			if writeErr := m.writeStateLocked(fresh); writeErr == nil {
				state = fresh
			}
		}
		m.mu.Unlock()
		coord.ioMu.Unlock()
		after := m.Resolve(spec, req.ResolveOpts)
		return SyncToolResult{ToolID: spec.ID, Action: SyncInstalled, State: state, Resolution: after}
	}

	// Branch 2: Tool is provided by custom path, project env, or system PATH.
	if res.Source != SourceIDEManaged {
		action := SyncSkippedExternal
		if res.Source == SourceCustom {
			action = SyncSkippedCustom
		}
		return SyncToolResult{ToolID: spec.ID, Action: action, State: res.ManagedState, Resolution: res}
	}

	// Branch 3: Tool is IDE-managed -> check for compatible newer version & upgrade safely.
	if pin != "" {
		return SyncToolResult{ToolID: spec.ID, Action: SyncSkippedPinned, State: res.ManagedState, Resolution: res}
	}
	// P1-6: While the currently active version is still awaiting first-start
	// health verification, defer automatic consecutive upgrades so the rollback
	// baseline is never overwritten by chained unverified upgrades. An explicit
	// ForceCheck still queries and upgrades to a newer release while preserving
	// LastKnownGoodVersion for rollback.
	if !req.ForceCheck &&
		res.ManagedState.PendingVerificationVersion != "" &&
		res.ManagedState.PendingVerificationVersion == res.ManagedState.ActiveVersion {
		return SyncToolResult{ToolID: spec.ID, Action: SyncUpToDate, State: res.ManagedState, Resolution: res}
	}
	if !m.CanCheckUpdates(spec) {
		return SyncToolResult{ToolID: spec.ID, Action: SyncSkippedUnknown, State: res.ManagedState, Resolution: res}
	}
	if !req.ForceCheck && m.inFailureCooldown(spec.ID) {
		return SyncToolResult{ToolID: spec.ID, Action: SyncSkippedCooldown, State: res.ManagedState, Resolution: res}
	}
	if err := checkPolicy(); err != nil {
		return SyncToolResult{ToolID: spec.ID, Action: SyncFailed, State: res.ManagedState, Resolution: res, Err: err}
	}

	state, _, err := m.CheckForUpdates(ctx, spec, CheckOptions{Force: req.ForceCheck})
	if err != nil {
		if ctx.Err() == nil && (req.PolicyCheck == nil || req.PolicyCheck() == nil) {
			m.recordFailure(spec.ID)
		}
		return SyncToolResult{ToolID: spec.ID, Action: SyncFailed, State: res.ManagedState, Resolution: res, Err: err}
	}

	if !HasUpdate(state) {
		m.clearFailure(spec.ID)
		return SyncToolResult{ToolID: spec.ID, Action: SyncUpToDate, State: state, Resolution: res}
	}

	// Suppress previously rolled-back or broken versions until a newer version arrives.
	if slices.Contains(state.RejectedVersions, state.LatestAvailableVersion) {
		return SyncToolResult{
			ToolID:     spec.ID,
			Action:     SyncSkippedRejected,
			State:      state,
			Resolution: res,
		}
	}

	info := ReleaseInfo{
		Version:    state.LatestAvailableVersion,
		Prerelease: state.LatestAvailablePrerelease,
		Asset:      state.LatestAvailableDownload,
	}
	if compatErr := m.IsCompatibleUpgrade(spec, state.ActiveVersion, info); compatErr != nil {
		return SyncToolResult{
			ToolID:     spec.ID,
			Action:     SyncSkippedIncompatible,
			State:      state,
			Resolution: res,
			Err:        compatErr,
		}
	}
	if err := checkPolicy(); err != nil {
		return SyncToolResult{ToolID: spec.ID, Action: SyncFailed, State: state, Resolution: res, Err: err}
	}

	stageOpts := installOptions{
		stageOnly:        true,
		requireIntegrity: requireIntegrity,
		requireNewerThan: state.ActiveVersion,
		pinnedVersion:    pin,
		rejectedVersions: state.RejectedVersions,
		enforceRejected:  true,
		blockPrerelease:  state.ActiveVersion != "" && !isPrereleaseVersion(state.ActiveVersion),
		markPendingVer:   true,
		policyCheck:      checkPolicy,
	}

	// Stage the new version into tools/<id>/<newVersion>/ without touching the active version.
	canReusePending := false
	if state.PendingVersion == state.LatestAvailableVersion && m.pendingBinaryPath(spec, state) != "" {
		canReusePending = true
		if state.LatestAvailableDownload != nil {
			if requireIntegrity && !hasTrustedIntegrity(*state.LatestAvailableDownload) {
				canReusePending = false
			}
			if expSHA := strings.ToLower(strings.TrimSpace(state.LatestAvailableDownload.SHA256)); expSHA != "" && !strings.EqualFold(state.PendingSHA256, expSHA) {
				canReusePending = false
			}
		}
	}
	var staged ToolState
	if canReusePending {
		staged = state
	} else if m.shouldUsePackageInstaller(spec) {
		// Always route through installOrStageLatest so multi-source package tools
		// (e.g. pyright / basedpyright with NPM + PyPI) dispatch strictly by the
		// winning candidate's ReleaseSource and filter RejectedVersions on fallback.
		staged, err = m.installOrStageLatest(ctx, spec, stageOpts, state.LatestAvailableVersion, req.Progress)
	} else if state.LatestAvailableDownload != nil &&
		(state.LatestAvailableSource == ReleaseSourceUnknown || state.LatestAvailableSource == ReleaseSourceArchive) &&
		(!requireIntegrity || hasTrustedIntegrity(*state.LatestAvailableDownload)) {
		asset := *state.LatestAvailableDownload
		if asset.Version == "" {
			asset.Version = state.LatestAvailableVersion
		}
		staged, err = m.installOrStage(ctx, spec, asset, stageOpts, req.Progress)
		if err != nil && ctx.Err() == nil && !errors.Is(err, ErrPolicyCanceled) && !errors.Is(err, ErrUnsafeToolBoundary) {
			if _, isMulti := m.provider.(CandidateReleaseProvider); isMulti {
				if fbStaged, fbErr := m.installOrStageLatest(ctx, spec, stageOpts, state.LatestAvailableVersion, req.Progress); fbErr == nil {
					staged, err = fbStaged, nil
				} else if errors.Is(fbErr, ErrVersionRejected) {
					err = errors.Join(err, fbErr)
				}
			}
		}
	} else {
		staged, err = m.installOrStageLatest(ctx, spec, stageOpts, state.LatestAvailableVersion, req.Progress)
	}
	if err != nil {
		if ctx.Err() == nil && (req.PolicyCheck == nil || req.PolicyCheck() == nil) {
			m.recordFailure(spec.ID)
		}
		// Existing ActiveVersion remains completely intact.
		after := m.Resolve(spec, req.ResolveOpts)
		action := SyncFailed
		if errors.Is(err, ErrVersionRejected) && !errors.Is(err, ErrMissingChecksum) && !errors.Is(err, ErrChecksumMismatch) {
			action = SyncSkippedRejected
		}
		return SyncToolResult{ToolID: spec.ID, Action: action, State: after.ManagedState, Resolution: after, Err: err}
	}
	m.clearFailure(spec.ID)

	// Re-check policy & cancellation RIGHT BEFORE activation!
	if err := checkPolicy(); err != nil {
		after := m.Resolve(spec, req.ResolveOpts)
		return SyncToolResult{ToolID: spec.ID, Action: SyncFailed, State: after.ManagedState, Resolution: after, Err: err}
	}

	// Re-check active sessions right before activation (session-safe upgrade).
	if isActive() {
		after := m.Resolve(spec, req.ResolveOpts)
		return SyncToolResult{
			ToolID:     spec.ID,
			Action:     SyncStaged,
			State:      staged,
			Resolution: after,
		}
	}

	activated, err := m.ActivatePendingWithContext(ctx, spec.ID, checkPolicy)
	if err != nil {
		if errors.Is(err, ErrToolInUse) {
			after := m.Resolve(spec, req.ResolveOpts)
			return SyncToolResult{
				ToolID:     spec.ID,
				Action:     SyncStaged,
				State:      staged,
				Resolution: after,
			}
		}
		if ctx.Err() == nil && (req.PolicyCheck == nil || req.PolicyCheck() == nil) {
			m.recordFailure(spec.ID)
		}
		after := m.Resolve(spec, req.ResolveOpts)
		return SyncToolResult{ToolID: spec.ID, Action: SyncFailed, State: after.ManagedState, Resolution: after, Err: err}
	}
	after := m.Resolve(spec, req.ResolveOpts)
	return SyncToolResult{
		ToolID:     spec.ID,
		Action:     SyncUpgraded,
		State:      activated,
		Resolution: after,
	}
}
