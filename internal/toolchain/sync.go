package toolchain

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
)

type inflightSync struct {
	mu      sync.Mutex
	waiters int
	cancel  context.CancelFunc
	done    chan struct{}
	result  SyncToolResult
}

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
	if activeVersion != "" && !isPrereleaseVersion(activeVersion) && isPrereleaseVersion(candidate) {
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
// synchronization for a single built-in tool:
//   - Respects disabled tools, pinned versions, and custom/external configurations.
//   - Installs missing tools strictly into NativeIDEA's managed directory.
//   - Checks already-managed tools within the check cooldown and upgrades to
//     compatible newer versions.
//   - Never disrupts running sessions: upgrades are staged into a versioned
//     directory and only activated when IsActive(toolID) reports false.
//   - Preserves existing working versions intact on offline/network/checksum/unpack
//     failures and applies a failure cooldown to prevent retry loops.
func (m *Manager) SyncTool(ctx context.Context, req SyncToolRequest) SyncToolResult {
	toolID := strings.TrimSpace(req.ToolID)
	if toolID == "" || validateSegment(toolID) != nil {
		return SyncToolResult{ToolID: toolID, Action: SyncFailed, Err: fmt.Errorf("%w: %q", ErrInvalidToolID, req.ToolID)}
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

	if ctx == nil {
		ctx = context.Background()
	}

	// Single-flight deduplication per toolID with reference-counted cancellation.
	m.inflightMu.Lock()
	if m.inflight == nil {
		m.inflight = make(map[string]*inflightSync)
	}
	call, joining := m.inflight[toolID]
	if !joining {
		opCtx, cancel := context.WithCancel(context.Background())
		call = &inflightSync{
			waiters: 1,
			cancel:  cancel,
			done:    make(chan struct{}),
		}
		m.inflight[toolID] = call
		m.inflightMu.Unlock()

		go func() {
			defer func() {
				cancel()
				m.inflightMu.Lock()
				if m.inflight[toolID] == call {
					delete(m.inflight, toolID)
				}
				m.inflightMu.Unlock()
				close(call.done)
			}()
			call.result = m.syncToolOnce(opCtx, spec, req)
		}()
	} else {
		call.mu.Lock()
		call.waiters++
		call.mu.Unlock()
		m.inflightMu.Unlock()
	}

	select {
	case <-call.done:
		res := call.result
		if joining {
			res.Deduplicated = true
		}
		return res
	case <-ctx.Done():
		call.mu.Lock()
		call.waiters--
		if call.waiters <= 0 {
			call.cancel()
		}
		call.mu.Unlock()
		return SyncToolResult{ToolID: toolID, Action: SyncFailed, Err: ctx.Err()}
	}
}

func (m *Manager) syncToolOnce(ctx context.Context, spec ToolSpec, req SyncToolRequest) SyncToolResult {
	isActive := func() bool {
		if req.IsActive == nil {
			return false
		}
		return req.IsActive(spec.ID)
	}

	res := m.Resolve(spec, req.ResolveOpts)
	pin := strings.TrimSpace(req.PinnedVersion)
	if pin == "" {
		pin = strings.TrimSpace(res.ManagedState.PinnedVersion)
	}

	// If a previously staged version is waiting and no session is active right now,
	// promote it safely before deciding whether further work is needed.
	if res.Source == SourceIDEManaged && res.ManagedState.PendingVersion != "" && pin == "" && !isActive() {
		if activated, err := m.ActivatePending(spec.ID); err == nil {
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
		state, err := m.InstallLatest(ctx, spec, req.Progress)
		if err != nil {
			if ctx.Err() == nil {
				m.recordFailure(spec.ID)
			}
			return SyncToolResult{ToolID: spec.ID, Action: SyncFailed, State: res.ManagedState, Resolution: res, Err: err}
		}
		m.clearFailure(spec.ID)
		// Stamp LastCheckedAt on fresh install so immediately reopening the project
		// does not re-query the release provider during the check cooldown window.
		m.mu.Lock()
		if fresh, readErr := m.readStateLocked(spec.ID); readErr == nil && fresh.ActiveVersion == state.ActiveVersion {
			fresh.LastCheckedAt = m.now().UTC()
			fresh.LatestAvailableVersion = fresh.ActiveVersion
			fresh.LatestAvailableDownload = nil
			if writeErr := m.writeStateLocked(fresh); writeErr == nil {
				state = fresh
			}
		}
		m.mu.Unlock()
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
	if !m.CanCheckUpdates(spec) {
		return SyncToolResult{ToolID: spec.ID, Action: SyncUpToDate, State: res.ManagedState, Resolution: res}
	}
	if !req.ForceCheck && m.inFailureCooldown(spec.ID) {
		return SyncToolResult{ToolID: spec.ID, Action: SyncSkippedCooldown, State: res.ManagedState, Resolution: res}
	}

	state, _, err := m.CheckForUpdates(ctx, spec, CheckOptions{Force: req.ForceCheck})
	if err != nil {
		if ctx.Err() == nil {
			m.recordFailure(spec.ID)
		}
		return SyncToolResult{ToolID: spec.ID, Action: SyncFailed, State: res.ManagedState, Resolution: res, Err: err}
	}

	if !HasUpdate(state) {
		m.clearFailure(spec.ID)
		return SyncToolResult{ToolID: spec.ID, Action: SyncUpToDate, State: state, Resolution: res}
	}

	info := ReleaseInfo{
		Version: state.LatestAvailableVersion,
		Asset:   state.LatestAvailableDownload,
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

	// Stage the new version into tools/<id>/<newVersion>/ without touching the active version.
	var staged ToolState
	if state.PendingVersion == state.LatestAvailableVersion && m.pendingBinaryPath(spec, state) != "" {
		staged = state
	} else if state.LatestAvailableDownload != nil {
		asset := *state.LatestAvailableDownload
		if asset.Version == "" {
			asset.Version = state.LatestAvailableVersion
		}
		staged, err = m.Stage(ctx, spec, asset, req.Progress)
	} else {
		staged, err = m.StageLatest(ctx, spec, req.Progress)
	}
	if err != nil {
		if ctx.Err() == nil {
			m.recordFailure(spec.ID)
		}
		// Existing ActiveVersion remains completely intact.
		after := m.Resolve(spec, req.ResolveOpts)
		return SyncToolResult{ToolID: spec.ID, Action: SyncFailed, State: after.ManagedState, Resolution: after, Err: err}
	}
	m.clearFailure(spec.ID)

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

	activated, err := m.ActivatePending(spec.ID)
	if err != nil {
		if ctx.Err() == nil {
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
