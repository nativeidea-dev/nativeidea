package plugins

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/nativeext"
)

// PluginStatus summarizes one installed, linked, or project-scoped plugin for UI and runtime.
type PluginStatus struct {
	State     PluginState
	Manifest  *PluginManifest
	NativeExt *nativeext.Manifest
	StageDir  string
	Loaded    bool
	Active    bool
	Resident  bool
	HasBinary bool
	UpdateVer string // newer version available in marketplace index, if any
}

// RollbackEvent reports an automatic rollback from a failed newly upgraded version.
type RollbackEvent struct {
	PluginID      string
	FailedVersion string
	RolledBackTo  string
	Reason        string
}

// RevokedEvent reports a plugin disabled automatically by the marketplace kill-switch.
type RevokedEvent struct {
	PluginID string
	Reason   string
}

// ManagerOptions configures a plugin Manager.
type ManagerOptions struct {
	RootDir    string
	Host       *nativeext.Host
	IDEVersion string
	Policy     TrustPolicy
	HTTPClient *http.Client

	OnChange          func()
	OnRollback        func(RollbackEvent)
	OnRestartRequired func(pluginID string, reason string)
	OnRevoked         func(RevokedEvent)
}

type managedPlugin struct {
	state     PluginState
	dual      *DualManifest
	stageDir  string
	ext       *nativeext.Extension
	active    bool
	loaded    bool
	resident  bool
	hasBinary bool
}

// Manager owns plugin staging, verification, persistence, lazy activation,
// first-boot rollback, resident restart tracking, local links, project plugins,
// and marketplace operations.
type Manager struct {
	mu           sync.RWMutex
	rootDir      string
	host         *nativeext.Host
	ideVersion   string
	policy       TrustPolicy
	marketplace  *MarketplaceClient
	index        *RegistryIndex
	revocations  RegistryRevocations
	state        RegistryState
	plugins      map[string]*managedPlugin
	projectRoot  string
	projectTrust bool
	restartReq   bool

	onChange          func()
	onRollback        func(RollbackEvent)
	onRestartRequired func(pluginID string, reason string)
	onRevoked         func(RevokedEvent)
}

// NewManager creates a plugin Manager rooted at opts.RootDir.
func NewManager(opts ManagerOptions) *Manager {
	policy := opts.Policy
	if len(policy.OfficialKeys) == 0 && len(policy.PublisherKeys) == 0 && !policy.AllowUnverified {
		policy = DefaultTrustPolicy()
	}
	if policy.PublisherKeys == nil {
		policy.PublisherKeys = make(map[string][]ed25519.PublicKey)
	}
	cacheDir := ""
	if opts.RootDir != "" {
		cacheDir = filepath.Join(opts.RootDir, "cache")
	}
	return &Manager{
		rootDir:           opts.RootDir,
		host:              opts.Host,
		ideVersion:        opts.IDEVersion,
		policy:            policy,
		marketplace:       NewMarketplaceClient(cacheDir, opts.HTTPClient),
		state:             RegistryState{SchemaVersion: 1, Plugins: make(map[string]PluginState)},
		plugins:           make(map[string]*managedPlugin),
		onChange:          opts.OnChange,
		onRollback:        opts.OnRollback,
		onRestartRequired: opts.OnRestartRequired,
		onRevoked:         opts.OnRevoked,
	}
}

// Policy returns a copy of the active TrustPolicy.
func (m *Manager) Policy() TrustPolicy {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.policy
}

// SetPolicy updates the active TrustPolicy (e.g. toggling developer mode).
func (m *Manager) SetPolicy(p TrustPolicy) {
	m.mu.Lock()
	m.policy = p
	if m.index != nil {
		m.index.ApplyPublisherKeys(&m.policy)
	}
	m.mu.Unlock()
	m.emitChange()
}

// SetAllowUnverified toggles developer mode (allowing unverified local plugins).
func (m *Manager) SetAllowUnverified(allow bool) {
	m.mu.Lock()
	m.policy.AllowUnverified = allow
	m.mu.Unlock()
	m.emitChange()
}

// RootDir returns the plugin storage directory.
func (m *Manager) RootDir() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.rootDir
}

// RestartRequired reports whether any resident plugin upgrade/removal requires an IDE restart.
func (m *Manager) RestartRequired() bool {
	m.mu.RLock()
	req := m.restartReq
	host := m.host
	m.mu.RUnlock()
	if req {
		return true
	}
	if host != nil && host.RestartRequired() {
		return true
	}
	return false
}

// Index returns the most recently fetched marketplace index, if any.
func (m *Manager) Index() *RegistryIndex {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.index
}

// Marketplace returns the underlying MarketplaceClient.
func (m *Manager) Marketplace() *MarketplaceClient {
	return m.marketplace
}

// Startup applies pending remove/activate actions from the prior session,
// cleans orphaned version directories, parses static manifests without calling
// dlopen, and activates only plugins declaring onStartup.
func (m *Manager) Startup(ctx context.Context) error {
	m.mu.Lock()
	root := m.rootDir
	m.mu.Unlock()
	if root == "" {
		return nil
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	// Clean any leftover staging directories from aborted installs.
	_ = RemoveReadOnlyTree(filepath.Join(root, ".staging"))

	regState, err := loadRegistryState(root)
	if err != nil {
		return err
	}

	// Apply pending actions from previous resident session before loading anything.
	changed := false
	for id, st := range regState.Plugins {
		switch st.PendingAction {
		case PendingRemove:
			if st.Source != SourceLinked && st.Source != SourceProject {
				_ = RemoveReadOnlyTree(filepath.Join(root, id))
			}
			delete(regState.Plugins, id)
			changed = true
		case PendingActivate:
			if st.PendingVersion != "" {
				if st.ActiveVersion != "" && st.ActiveVersion != st.PendingVersion {
					st.PreviousVersion = st.ActiveVersion
				}
				st.ActiveVersion = st.PendingVersion
				st.PendingVersion = ""
				st.PendingAction = PendingNone
				st.BootPending = true
				st.UpdatedAt = time.Now().UTC()
				regState.Plugins[id] = st
				changed = true
			}
		}
	}

	// Clean orphaned version directories (keep only ActiveVersion & PreviousVersion).
	for id, st := range regState.Plugins {
		if st.Source == SourceLinked || st.Source == SourceProject {
			continue
		}
		pluginDir := filepath.Join(root, id)
		entries, readErr := os.ReadDir(pluginDir)
		if readErr != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			ver := entry.Name()
			if ver != st.ActiveVersion && ver != st.PreviousVersion && ver != st.PendingVersion {
				_ = RemoveReadOnlyTree(filepath.Join(pluginDir, ver))
			}
		}
	}

	if changed {
		_ = saveRegistryState(root, regState)
	}

	m.mu.Lock()
	m.state = regState
	m.plugins = make(map[string]*managedPlugin, len(regState.Plugins))
	var startupIDs []string
	for id, st := range regState.Plugins {
		dir := m.resolvePluginDirLocked(st)
		dm, loadErr := LoadDualManifest(dir)
		if loadErr != nil {
			st.LastError = loadErr.Error()
			m.state.Plugins[id] = st
			continue
		}
		mp := &managedPlugin{
			state:     st,
			dual:      dm,
			stageDir:  dir,
			hasBinary: dm.NativeExt != nil,
		}
		m.plugins[id] = mp
		if st.Enabled && st.RevokedReason == "" && dm.Plugin.HasStartupActivation() {
			startupIDs = append(startupIDs, id)
		}
	}
	m.mu.Unlock()

	slices.Sort(startupIDs)
	m.emitChange()

	var errs []error
	for _, id := range startupIDs {
		if err := m.ActivatePlugin(ctx, id); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (m *Manager) resolvePluginDirLocked(st PluginState) string {
	if st.LinkedDir != "" {
		return st.LinkedDir
	}
	return filepath.Join(m.rootDir, st.ID, st.ActiveVersion)
}

// List returns a deterministic snapshot of all installed, linked, and active project plugins.
func (m *Manager) List() []PluginStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]PluginStatus, 0, len(m.plugins))
	for _, mp := range m.plugins {
		ps := PluginStatus{
			State:     mp.state,
			Manifest:  mp.dual.Plugin,
			NativeExt: mp.dual.NativeExt,
			StageDir:  mp.stageDir,
			Loaded:    mp.loaded,
			Active:    mp.active,
			Resident:  mp.resident,
			HasBinary: mp.hasBinary,
		}
		if m.index != nil && mp.state.PendingAction != PendingRemove {
			target := CurrentTargetName()
			effectiveVer := mp.state.ActiveVersion
			if mp.state.PendingAction == PendingActivate && mp.state.PendingVersion != "" && CompareVersions(mp.state.PendingVersion, effectiveVer) > 0 {
				effectiveVer = mp.state.PendingVersion
			}
			for _, rp := range m.index.Plugins {
				if rp.ID == mp.state.ID {
					if latest, ok := rp.LatestCompatibleVersion(target, m.ideVersion); ok && CompareVersions(latest.Version, effectiveVer) > 0 {
						ps.UpdateVer = latest.Version
					}
					break
				}
			}
		}
		out = append(out, ps)
	}
	slices.SortFunc(out, func(a, b PluginStatus) int {
		return strings.Compare(a.State.ID, b.State.ID)
	})
	return out
}

// Get returns the status snapshot for a single plugin ID.
func (m *Manager) Get(id string) (PluginStatus, bool) {
	for _, ps := range m.List() {
		if ps.State.ID == id {
			return ps, true
		}
	}
	return PluginStatus{}, false
}

// RefreshMarketplace fetches index.json with ETag caching / offline fallback,
// registers publisher Ed25519 keys into TrustPolicy, and enforces the revocation
// kill-switch against installed plugins.
func (m *Manager) RefreshMarketplace(ctx context.Context, registryURL, githubMirror string) (FetchIndexResult, error) {
	res, err := m.marketplace.FetchIndex(ctx, registryURL, githubMirror)
	if err != nil {
		return res, err
	}
	m.SetIndex(res.Index)
	return res, nil
}

// SetIndex installs a parsed RegistryIndex, registers publisher public keys,
// and applies the revocation kill-switch list immediately.
func (m *Manager) SetIndex(idx *RegistryIndex) {
	if idx == nil {
		return
	}
	m.mu.Lock()
	m.index = idx
	m.revocations = idx.Revoked
	idx.ApplyPublisherKeys(&m.policy)
	m.mu.Unlock()

	m.ApplyRevocations(idx.Revoked)
	m.emitChange()
}

// ApplyRevocations disables any installed plugin matching revoked.PluginIDs or
// revoked.SHA256s and emits OnRevoked notifications.
func (m *Manager) ApplyRevocations(revoked RegistryRevocations) []RevokedEvent {
	m.mu.Lock()
	m.revocations = revoked
	var matched []RevokedEvent
	for id, mp := range m.plugins {
		if reason, ok := revoked.IsRevoked(id, mp.state.PackageSHA256, mp.state.ArtifactSHA256); ok {
			if mp.state.Enabled || mp.state.RevokedReason != reason {
				matched = append(matched, RevokedEvent{PluginID: id, Reason: reason})
			}
		}
	}
	m.mu.Unlock()

	for _, ev := range matched {
		_ = m.Disable(ev.PluginID)
		m.mu.Lock()
		if mp, ok := m.plugins[ev.PluginID]; ok {
			mp.state.RevokedReason = ev.Reason
			mp.state.LastError = ev.Reason
			if mp.state.Source != SourceProject {
				m.state.Plugins[ev.PluginID] = mp.state
				_ = saveRegistryState(m.rootDir, m.state)
			}
		}
		cb := m.onRevoked
		m.mu.Unlock()
		if cb != nil {
			cb(ev)
		}
	}
	if len(matched) > 0 {
		m.emitChange()
	}
	return matched
}

// InstallFromMarketplace downloads the current target (or universal) artifact
// for pluginID (latest version if version == ""), verifies SHA-256 and Ed25519,
// and installs or stages an upgrade.
func (m *Manager) InstallFromMarketplace(ctx context.Context, pluginID, version, githubMirror string) (PluginStatus, error) {
	return m.InstallFromMarketplaceWithProgress(ctx, pluginID, version, githubMirror, nil)
}

// InstallFromMarketplaceWithProgress downloads, verifies, and installs (or
// stages an upgrade for) pluginID while reporting stage and byte progress and
// honoring ctx cancellation.
func (m *Manager) InstallFromMarketplaceWithProgress(
	ctx context.Context,
	pluginID, version, githubMirror string,
	onProgress ProgressFunc,
) (PluginStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return PluginStatus{}, err
	}
	reportProgress(onProgress, InstallProgress{
		PluginID: pluginID,
		Version:  version,
		Stage:    InstallStageResolving,
	})

	m.mu.RLock()
	idx := m.index
	ideVer := m.ideVersion
	m.mu.RUnlock()
	if idx == nil {
		return PluginStatus{}, errors.New("plugins: marketplace index not loaded")
	}
	var rp *RegistryPlugin
	for i := range idx.Plugins {
		if idx.Plugins[i].ID == pluginID {
			rp = &idx.Plugins[i]
			break
		}
	}
	if rp == nil {
		return PluginStatus{}, fmt.Errorf("%w: %s", ErrPluginNotFound, pluginID)
	}
	var chosenVer RegistryPluginVersion
	if version == "" {
		var ok bool
		chosenVer, ok = rp.LatestVersion()
		if !ok {
			return PluginStatus{}, fmt.Errorf("plugins: %s has no published versions", pluginID)
		}
	} else {
		found := false
		for _, v := range rp.Versions {
			if v.Version == version {
				chosenVer = v
				found = true
				break
			}
		}
		if !found {
			return PluginStatus{}, fmt.Errorf("plugins: version %s not found for %s", version, pluginID)
		}
	}
	_, art, err := chosenVer.SelectArtifact(CurrentTargetName())
	if err != nil {
		return PluginStatus{}, err
	}
	if !chosenVer.CompatibleWithIDE(ideVer) {
		return PluginStatus{}, fmt.Errorf("%w: requires %s, current %s", ErrIncompatibleIDE, chosenVer.MinIDEVersion, ideVer)
	}
	if reason, revoked := idx.Revoked.IsRevoked(pluginID, art.SHA256); revoked {
		return PluginStatus{}, fmt.Errorf("%w: %s", ErrPluginRevoked, reason)
	}
	if err := ctx.Err(); err != nil {
		return PluginStatus{}, err
	}

	var wrapped ProgressFunc
	if onProgress != nil {
		resolvedVer := chosenVer.Version
		wrapped = func(p InstallProgress) {
			if p.PluginID == "" {
				p.PluginID = pluginID
			}
			if p.Version == "" {
				p.Version = resolvedVer
			}
			onProgress(p)
		}
	}

	data, _, err := m.marketplace.DownloadArtifactWithProgress(ctx, art, githubMirror, wrapped)
	if err != nil {
		return PluginStatus{}, err
	}
	if err := ctx.Err(); err != nil {
		return PluginStatus{}, err
	}
	return m.InstallPackageBytesWithProgress(ctx, data, SourceMarketplace, false, wrapped)
}

// InstallPackageBytes safely extracts, verifies, stages read-only, and installs
// (or stages an upgrade for) a .niplugin ZIP archive.
func (m *Manager) InstallPackageBytes(ctx context.Context, data []byte, source PluginSource, allowUnverifiedOverride bool) (PluginStatus, error) {
	return m.InstallPackageBytesWithProgress(ctx, data, source, allowUnverifiedOverride, nil)
}

// InstallPackageBytesWithProgress safely extracts, verifies, stages read-only,
// and installs (or stages an upgrade for) a .niplugin ZIP archive while
// reporting stage progress and cleaning up temporary staging files if ctx is
// cancelled or an error occurs.
func (m *Manager) InstallPackageBytesWithProgress(
	ctx context.Context,
	data []byte,
	source PluginSource,
	allowUnverifiedOverride bool,
	onProgress ProgressFunc,
) (PluginStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return PluginStatus{}, err
	}

	m.mu.RLock()
	root := m.rootDir
	policy := m.policy
	ideVer := m.ideVersion
	revoked := m.revocations
	m.mu.RUnlock()

	if root == "" {
		return PluginStatus{}, errors.New("plugins: manager root directory not configured")
	}
	if allowUnverifiedOverride {
		policy.AllowUnverified = true
	}

	pkgSum := sha256.Sum256(data)
	pkgSHA := hex.EncodeToString(pkgSum[:])

	nonce := randomHex(8)
	tmpDir := filepath.Join(root, ".staging", "pkg-"+nonce)
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = RemoveReadOnlyTree(tmpDir)
		}
	}()

	reportProgress(onProgress, InstallProgress{
		Stage: InstallStageExtracting,
	})
	if err := ExtractPackageZIPContext(ctx, data, tmpDir); err != nil {
		return PluginStatus{}, err
	}
	if err := ctx.Err(); err != nil {
		return PluginStatus{}, err
	}
	dm, err := LoadDualManifest(tmpDir)
	if err != nil {
		return PluginStatus{}, err
	}
	if !dm.Plugin.CompatibleWithIDE(ideVer) {
		return PluginStatus{}, fmt.Errorf("%w: requires %s, current %s", ErrIncompatibleIDE, dm.Plugin.MinIDEVersion, ideVer)
	}
	var artSHA string
	if dm.NativeExt != nil {
		if target, _, ok := nativeext.CurrentTarget(); ok {
			if art, binPath, err := dm.NativeExt.ResolveTarget(target); err == nil {
				if sha, shaErr := nativeext.FileSHA256(binPath); shaErr == nil {
					artSHA = sha
				} else if art.SHA256 != "" {
					artSHA = art.SHA256
				}
			}
		}
	}
	if reason, isRev := revoked.IsRevoked(dm.Plugin.ID, pkgSHA, artSHA); isRev {
		return PluginStatus{}, fmt.Errorf("%w: %s", ErrPluginRevoked, reason)
	}
	if err := ctx.Err(); err != nil {
		return PluginStatus{}, err
	}

	reportProgress(onProgress, InstallProgress{
		PluginID: dm.Plugin.ID,
		Version:  dm.Plugin.Version,
		Stage:    InstallStageVerifying,
	})
	verRes, err := VerifyPluginDir(tmpDir, dm, policy)
	if err != nil {
		return PluginStatus{}, err
	}
	if err := ctx.Err(); err != nil {
		return PluginStatus{}, err
	}

	reportProgress(onProgress, InstallProgress{
		PluginID: dm.Plugin.ID,
		Version:  dm.Plugin.Version,
		Stage:    InstallStageInstalling,
	})

	// Stage read-only under <root>/<id>/<version>/ without overwriting any mapped version.
	finalDir := filepath.Join(root, dm.Plugin.ID, dm.Plugin.Version)
	pluginParentDir := filepath.Dir(finalDir)

	m.mu.Lock()
	existing := m.plugins[dm.Plugin.ID]
	sameVersionLoaded := existing != nil && existing.loaded && existing.state.ActiveVersion == dm.Plugin.Version
	m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return PluginStatus{}, err
	}
	if err := os.MkdirAll(pluginParentDir, 0o755); err != nil {
		return PluginStatus{}, err
	}
	if sameVersionLoaded {
		// Never overwrite a mapped version directory; stage under a distinct suffix.
		finalDir = filepath.Join(root, dm.Plugin.ID, dm.Plugin.Version+"-"+nonce)
	} else {
		_ = RemoveReadOnlyTree(finalDir)
	}

	if err := os.Rename(tmpDir, finalDir); err != nil {
		_ = os.Remove(pluginParentDir)
		return PluginStatus{}, err
	}
	cleanupTmp = false
	cleanupFinal := true
	defer func() {
		if cleanupFinal {
			_ = RemoveReadOnlyTree(finalDir)
			_ = os.Remove(pluginParentDir)
		}
	}()

	if err := MakeTreeReadOnly(finalDir); err != nil {
		return PluginStatus{}, err
	}
	if err := ctx.Err(); err != nil {
		return PluginStatus{}, err
	}

	// Reload DualManifest with finalDir as Dir.
	dm, err = LoadDualManifest(finalDir)
	if err != nil {
		return PluginStatus{}, err
	}
	if err := ctx.Err(); err != nil {
		return PluginStatus{}, err
	}

	now := time.Now().UTC()
	var needsRestart bool
	var activateNow bool

	m.mu.Lock()
	existing = m.plugins[dm.Plugin.ID]
	if existing != nil && existing.loaded && existing.ext != nil {
		// Close currently loaded extension; if resident, defer activation until restart.
		ext := existing.ext
		m.mu.Unlock()
		_ = ext.Close()
		st := ext.Status()
		m.mu.Lock()
		existing.active = false
		if st.RestartRequired {
			existing.resident = true
			existing.state.PendingAction = PendingActivate
			existing.state.PendingVersion = dm.Plugin.Version
			existing.state.UpdatedAt = now
			m.state.Plugins[dm.Plugin.ID] = existing.state
			m.restartReq = true
			_ = saveRegistryState(root, m.state)
			needsRestart = true
		} else {
			existing.loaded = false
			existing.ext = nil
		}
	}

	if !needsRestart {
		prevVer := ""
		installedAt := now
		bootPending := false
		if existing != nil {
			installedAt = existing.state.InstalledAt
			if existing.state.ActiveVersion != "" && existing.state.ActiveVersion != dm.Plugin.Version {
				prevVer = existing.state.ActiveVersion
				bootPending = true
			}
		}
		st := PluginState{
			ID:              dm.Plugin.ID,
			ActiveVersion:   dm.Plugin.Version,
			PreviousVersion: prevVer,
			Enabled:         true,
			BootPending:     bootPending,
			PendingAction:   PendingNone,
			Source:          source,
			TrustTier:       verRes.Tier,
			PackageSHA256:   pkgSHA,
			ArtifactSHA256:  artSHA,
			InstalledAt:     installedAt,
			UpdatedAt:       now,
		}
		m.state.Plugins[dm.Plugin.ID] = st
		_ = saveRegistryState(root, m.state)
		m.plugins[dm.Plugin.ID] = &managedPlugin{
			state:     st,
			dual:      dm,
			stageDir:  finalDir,
			hasBinary: dm.NativeExt != nil,
		}
		activateNow = dm.Plugin.HasStartupActivation()
	}
	cleanupFinal = false
	restartCB := m.onRestartRequired
	m.mu.Unlock()

	m.emitChange()

	if needsRestart {
		if restartCB != nil {
			restartCB(dm.Plugin.ID, "upgrade staged for restart")
		}
		ps, _ := m.Get(dm.Plugin.ID)
		return ps, nil
	}
	if activateNow {
		if err := m.ActivatePlugin(ctx, dm.Plugin.ID); err != nil {
			// If rollback occurred, ActivatePlugin handled it; return current status and error.
			ps, _ := m.Get(dm.Plugin.ID)
			return ps, err
		}
	}
	ps, _ := m.Get(dm.Plugin.ID)
	return ps, nil
}

// LinkDir links a local plugin development directory without copying it.
func (m *Manager) LinkDir(ctx context.Context, dir string) (PluginStatus, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return PluginStatus{}, err
	}
	dm, err := LoadDualManifest(absDir)
	if err != nil {
		return PluginStatus{}, err
	}
	m.mu.RLock()
	policy := m.policy
	root := m.rootDir
	m.mu.RUnlock()

	verRes, err := VerifyPluginDir(absDir, dm, policy)
	if err != nil {
		return PluginStatus{}, err
	}

	now := time.Now().UTC()
	st := PluginState{
		ID:            dm.Plugin.ID,
		ActiveVersion: dm.Plugin.Version,
		Enabled:       true,
		Source:        SourceLinked,
		LinkedDir:     absDir,
		TrustTier:     verRes.Tier,
		InstalledAt:   now,
		UpdatedAt:     now,
	}

	m.mu.Lock()
	m.state.Plugins[dm.Plugin.ID] = st
	if root != "" {
		_ = saveRegistryState(root, m.state)
	}
	m.plugins[dm.Plugin.ID] = &managedPlugin{
		state:     st,
		dual:      dm,
		stageDir:  absDir,
		hasBinary: dm.NativeExt != nil,
	}
	activateNow := dm.Plugin.HasStartupActivation()
	m.mu.Unlock()

	m.emitChange()
	if activateNow {
		_ = m.ActivatePlugin(ctx, dm.Plugin.ID)
	}
	ps, _ := m.Get(dm.Plugin.ID)
	return ps, nil
}

// Unlink removes a linked local plugin without deleting its source directory.
func (m *Manager) Unlink(id string) error {
	m.mu.RLock()
	mp, ok := m.plugins[id]
	m.mu.RUnlock()
	if !ok {
		return ErrPluginNotFound
	}
	if mp.state.Source != SourceLinked {
		return fmt.Errorf("plugins: %s is not a linked plugin", id)
	}
	return m.Uninstall(id)
}

// SyncProjectPlugins discovers and manages project-scoped plugins under
// <project>/.nativeidea/plugins/. Strictly gated by Project Trust: when
// trusted is false (Restricted Mode), no project plugin is ever read or loaded,
// and any previously loaded project plugins are immediately deactivated.
func (m *Manager) SyncProjectPlugins(ctx context.Context, projectRoot string, trusted bool) error {
	// Deactivate/clear existing project plugins first.
	m.mu.Lock()
	var oldProjectIDs []string
	for id, mp := range m.plugins {
		if mp.state.Source == SourceProject {
			oldProjectIDs = append(oldProjectIDs, id)
		}
	}
	m.projectRoot = projectRoot
	m.projectTrust = trusted
	m.mu.Unlock()

	for _, id := range oldProjectIDs {
		m.mu.Lock()
		mp := m.plugins[id]
		var ext *nativeext.Extension
		if mp != nil {
			ext = mp.ext
		}
		delete(m.plugins, id)
		m.mu.Unlock()
		if ext != nil {
			_ = ext.Deactivate()
		}
	}

	if !trusted || strings.TrimSpace(projectRoot) == "" {
		if len(oldProjectIDs) > 0 {
			m.emitChange()
		}
		return nil
	}

	pluginsDir := filepath.Join(projectRoot, ".nativeidea", "plugins")
	entries, err := os.ReadDir(pluginsDir)
	if err != nil {
		if len(oldProjectIDs) > 0 {
			m.emitChange()
		}
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}

	m.mu.RLock()
	policy := m.policy
	m.mu.RUnlock()

	var startupIDs []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(pluginsDir, entry.Name())
		dm, err := LoadDualManifest(dir)
		if err != nil {
			continue
		}
		verRes, err := VerifyPluginDir(dir, dm, policy)
		if err != nil {
			continue
		}
		m.mu.Lock()
		if _, exists := m.plugins[dm.Plugin.ID]; !exists {
			st := PluginState{
				ID:            dm.Plugin.ID,
				ActiveVersion: dm.Plugin.Version,
				Enabled:       true,
				Source:        SourceProject,
				LinkedDir:     dir,
				TrustTier:     verRes.Tier,
			}
			m.plugins[dm.Plugin.ID] = &managedPlugin{
				state:     st,
				dual:      dm,
				stageDir:  dir,
				hasBinary: dm.NativeExt != nil,
			}
			if dm.Plugin.HasStartupActivation() {
				startupIDs = append(startupIDs, dm.Plugin.ID)
			}
		}
		m.mu.Unlock()
	}

	m.emitChange()
	for _, id := range startupIDs {
		_ = m.ActivatePlugin(ctx, id)
	}
	return nil
}

// ActivatePlugin loads (if needed), initializes, and activates plugin id.
// If BootPending is true and any step fails, it automatically rolls back to
// PreviousVersion, clears BootPending, records LastError, and fires OnRollback.
func (m *Manager) ActivatePlugin(ctx context.Context, id string) error {
	m.mu.Lock()
	mp, ok := m.plugins[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrPluginNotFound, id)
	}
	if !mp.state.Enabled {
		m.mu.Unlock()
		return fmt.Errorf("plugins: %s is disabled", id)
	}
	if mp.state.RevokedReason != "" {
		reason := mp.state.RevokedReason
		m.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrPluginRevoked, reason)
	}
	if mp.state.Source == SourceProject && !m.projectTrust {
		m.mu.Unlock()
		return ErrProjectUntrusted
	}
	if mp.active {
		m.mu.Unlock()
		return nil
	}
	if !mp.hasBinary {
		mp.active = true
		if mp.state.BootPending {
			mp.state.BootPending = false
			mp.state.LastError = ""
			m.persistStateLocked(mp)
		}
		m.mu.Unlock()
		m.emitChange()
		return nil
	}
	if m.host == nil {
		m.mu.Unlock()
		return errors.New("plugins: nativeext host not configured")
	}

	// If already loaded and deactivated, reactivate directly.
	if mp.loaded && mp.ext != nil && mp.ext.Status().State == nativeext.StateDeactivated {
		ext := mp.ext
		m.mu.Unlock()
		if err := ext.Activate(); err != nil {
			return err
		}
		m.mu.Lock()
		mp.active = true
		mp.state.LastError = ""
		m.persistStateLocked(mp)
		m.mu.Unlock()
		m.emitChange()
		return nil
	}

	stageDir := mp.stageDir
	dual := mp.dual
	policy := m.policy
	bootPending := mp.state.BootPending
	prevVer := mp.state.PreviousVersion
	failedVer := mp.state.ActiveVersion
	source := mp.state.Source
	m.mu.Unlock()

	ext, err := m.loadInitActivate(ctx, stageDir, dual, policy)
	if err != nil {
		if bootPending {
			m.performRollback(ctx, id, failedVer, prevVer, source, err)
		} else {
			m.mu.Lock()
			if cur, exists := m.plugins[id]; exists {
				cur.state.LastError = err.Error()
				m.persistStateLocked(cur)
			}
			m.mu.Unlock()
			m.emitChange()
		}
		return err
	}

	m.mu.Lock()
	if cur, exists := m.plugins[id]; exists {
		cur.ext = ext
		cur.loaded = true
		cur.active = true
		cur.resident = ext.Status().Resident
		cur.state.BootPending = false
		cur.state.LastError = ""
		m.persistStateLocked(cur)
	}
	m.mu.Unlock()
	m.emitChange()
	return nil
}

func (m *Manager) loadInitActivate(ctx context.Context, stageDir string, dual *DualManifest, policy TrustPolicy) (*nativeext.Extension, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	// Re-verify signature and digests right before dlopen (mitigating tampering/TOCTOU).
	verifier := func(_ context.Context, _ nativeext.VerificationInfo) error {
		_, err := VerifyPluginDir(stageDir, dual, policy)
		return err
	}
	// Always keep AllowUnverified false on LoadOptions; verification is enforced
	// through our Verifier + manifest SHA-256.
	loadOpts := nativeext.LoadOptions{
		AllowedCapabilities: nativeext.CapAll,
		Verifier:            verifier,
		AllowUnverified:     false,
	}
	manifestPath := filepath.Join(stageDir, NativeExtManifestFileName)
	ext, err := m.host.LoadManifest(ctx, manifestPath, loadOpts)
	if err != nil {
		return nil, err
	}
	cfg, _ := json.Marshal(map[string]string{
		"plugin_id": dual.Plugin.ID,
		"version":   dual.Plugin.Version,
		"stage_dir": stageDir,
	})
	if err := ext.Initialize(cfg); err != nil {
		_ = ext.Close()
		return nil, fmt.Errorf("initialize %s: %w", dual.Plugin.ID, err)
	}
	if err := ext.Activate(); err != nil {
		_ = ext.Close()
		return nil, fmt.Errorf("activate %s: %w", dual.Plugin.ID, err)
	}
	return ext, nil
}

func (m *Manager) performRollback(ctx context.Context, id, failedVer, prevVer string, source PluginSource, cause error) {
	m.mu.Lock()
	mp, ok := m.plugins[id]
	if !ok {
		m.mu.Unlock()
		return
	}
	root := m.rootDir
	prevDir := ""
	if prevVer != "" && source != SourceLinked && source != SourceProject {
		candidate := filepath.Join(root, id, prevVer)
		if info, statErr := os.Stat(candidate); statErr == nil && info.IsDir() {
			prevDir = candidate
		}
	}

	ev := RollbackEvent{
		PluginID:      id,
		FailedVersion: failedVer,
		RolledBackTo:  prevVer,
		Reason:        cause.Error(),
	}

	if prevDir != "" {
		if prevDual, err := LoadDualManifest(prevDir); err == nil {
			mp.state.ActiveVersion = prevVer
			mp.state.PreviousVersion = ""
			mp.state.BootPending = false
			mp.state.LastError = fmt.Sprintf("Rolled back from %s: %v", failedVer, cause)
			mp.state.UpdatedAt = time.Now().UTC()
			mp.dual = prevDual
			mp.stageDir = prevDir
			mp.hasBinary = prevDual.NativeExt != nil
			mp.loaded = false
			mp.active = false
			mp.ext = nil
			m.persistStateLocked(mp)
		} else {
			prevDir = ""
		}
	}
	if prevDir == "" {
		ev.RolledBackTo = ""
		mp.state.BootPending = false
		mp.state.Enabled = false
		mp.state.LastError = fmt.Sprintf("Activation of %s failed: %v", failedVer, cause)
		m.persistStateLocked(mp)
	}
	cb := m.onRollback
	m.mu.Unlock()

	m.emitChange()
	if cb != nil {
		cb(ev)
	}
}

// Disable transitions an active plugin to deactivated (detaching all host-bound
// handles cleanly) and marks it disabled in persisted state.
func (m *Manager) Disable(id string) error {
	m.mu.Lock()
	mp, ok := m.plugins[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrPluginNotFound, id)
	}
	ext := mp.ext
	wasActive := mp.active
	mp.state.Enabled = false
	mp.active = false
	m.persistStateLocked(mp)
	m.mu.Unlock()

	var err error
	if ext != nil && wasActive {
		err = ext.Deactivate()
	}
	m.emitChange()
	return err
}

// Enable re-enables a disabled plugin and re-activates it if it was already
// loaded or declares onStartup.
func (m *Manager) Enable(ctx context.Context, id string) error {
	m.mu.Lock()
	mp, ok := m.plugins[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrPluginNotFound, id)
	}
	if mp.state.RevokedReason != "" {
		reason := mp.state.RevokedReason
		m.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrPluginRevoked, reason)
	}
	mp.state.Enabled = true
	shouldActivate := (mp.loaded && mp.ext != nil) || mp.dual.Plugin.HasStartupActivation()
	m.persistStateLocked(mp)
	m.mu.Unlock()

	m.emitChange()
	if shouldActivate {
		return m.ActivatePlugin(ctx, id)
	}
	return nil
}

// Uninstall closes and removes plugin id. When a loaded native library stays
// resident (RestartRequired == true), Uninstall marks PendingAction="remove",
// leaves the mapped binary directory intact until next Startup(), and emits
// OnRestartRequired.
func (m *Manager) Uninstall(id string) error {
	m.mu.Lock()
	mp, ok := m.plugins[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrPluginNotFound, id)
	}
	ext := mp.ext
	source := mp.state.Source
	root := m.rootDir
	m.mu.Unlock()

	var restartRequired bool
	if ext != nil {
		_ = ext.Close()
		st := ext.Status()
		restartRequired = st.RestartRequired
	}

	m.mu.Lock()
	mp = m.plugins[id]
	if mp != nil {
		mp.active = false
		if restartRequired {
			mp.resident = true
			mp.state.Enabled = false
			mp.state.PendingAction = PendingRemove
			mp.state.UpdatedAt = time.Now().UTC()
			if source != SourceProject {
				m.state.Plugins[id] = mp.state
				_ = saveRegistryState(root, m.state)
			}
			m.restartReq = true
		} else {
			delete(m.plugins, id)
			if source != SourceProject {
				delete(m.state.Plugins, id)
				_ = saveRegistryState(root, m.state)
			}
			if source != SourceLinked && source != SourceProject && root != "" {
				_ = RemoveReadOnlyTree(filepath.Join(root, id))
			}
		}
	}
	cb := m.onRestartRequired
	m.mu.Unlock()

	m.emitChange()
	if restartRequired && cb != nil {
		cb(id, "plugin removed; restart required")
	}
	return nil
}

// SetAllDownloadedEnabled enables or disables all downloaded (marketplace and
// local) plugins.
func (m *Manager) SetAllDownloadedEnabled(ctx context.Context, enabled bool) error {
	m.mu.RLock()
	var ids []string
	for id, mp := range m.plugins {
		if mp.state.Source != SourceMarketplace && mp.state.Source != SourceLocal {
			continue
		}
		if mp.state.PendingAction == PendingRemove || mp.state.RevokedReason != "" {
			continue
		}
		if mp.state.Enabled != enabled {
			ids = append(ids, id)
		}
	}
	m.mu.RUnlock()
	slices.Sort(ids)
	var errs []error
	for _, id := range ids {
		var err error
		if enabled {
			err = m.Enable(ctx, id)
		} else {
			err = m.Disable(id)
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// ReloadPlugin re-reads a plugin's manifest from disk and refreshes its status.
func (m *Manager) ReloadPlugin(ctx context.Context, id string) error {
	m.mu.RLock()
	mp, ok := m.plugins[id]
	if !ok {
		m.mu.RUnlock()
		return fmt.Errorf("%w: %s", ErrPluginNotFound, id)
	}
	stageDir := mp.stageDir
	policy := m.policy
	m.mu.RUnlock()

	dm, err := LoadDualManifest(stageDir)
	if err != nil {
		return err
	}
	verRes, err := VerifyPluginDir(stageDir, dm, policy)
	if err != nil {
		return err
	}
	m.mu.Lock()
	if cur, exists := m.plugins[id]; exists {
		cur.dual = dm
		cur.hasBinary = dm.NativeExt != nil
		cur.state.TrustTier = verRes.Tier
		cur.state.LastError = ""
		m.persistStateLocked(cur)
	}
	m.mu.Unlock()
	m.emitChange()
	return nil
}

// RollBack switches plugin id back to its stored PreviousVersion when present.
func (m *Manager) RollBack(ctx context.Context, id string) error {
	return m.RollBackWithProgress(ctx, id, nil)
}

// RollBackWithProgress switches plugin id back to its stored PreviousVersion
// while reporting progress and honoring ctx cancellation.
func (m *Manager) RollBackWithProgress(ctx context.Context, id string, onProgress ProgressFunc) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	mp, ok := m.plugins[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrPluginNotFound, id)
	}
	prevVer := mp.state.PreviousVersion
	if prevVer == "" || mp.state.Source == SourceLinked || mp.state.Source == SourceProject {
		m.mu.Unlock()
		return fmt.Errorf("plugins: %s has no previous version to roll back to", id)
	}
	prevDir := filepath.Join(m.rootDir, id, prevVer)
	if info, statErr := os.Stat(prevDir); statErr != nil || !info.IsDir() {
		m.mu.Unlock()
		return fmt.Errorf("plugins: previous version %s for %s is unavailable", prevVer, id)
	}
	ext := mp.ext
	wasLoaded := mp.loaded
	m.mu.Unlock()

	reportProgress(onProgress, InstallProgress{
		PluginID: id,
		Version:  prevVer,
		Stage:    InstallStageRollingBack,
	})
	if err := ctx.Err(); err != nil {
		return err
	}

	prevDual, err := LoadDualManifest(prevDir)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	var restartRequired bool
	if ext != nil && wasLoaded {
		_ = ext.Close()
		restartRequired = ext.Status().RestartRequired
	}

	m.mu.Lock()
	mp = m.plugins[id]
	if mp != nil {
		if restartRequired {
			mp.resident = true
			mp.state.PendingAction = PendingActivate
			mp.state.PendingVersion = prevVer
			mp.state.UpdatedAt = time.Now().UTC()
			m.restartReq = true
		} else {
			mp.state.ActiveVersion = prevVer
			mp.state.PreviousVersion = ""
			mp.state.PendingAction = PendingNone
			mp.state.PendingVersion = ""
			mp.state.BootPending = false
			mp.state.LastError = ""
			mp.state.UpdatedAt = time.Now().UTC()
			mp.dual = prevDual
			mp.stageDir = prevDir
			mp.hasBinary = prevDual.NativeExt != nil
			mp.loaded = false
			mp.active = false
			mp.ext = nil
		}
		m.persistStateLocked(mp)
	}
	cb := m.onRestartRequired
	m.mu.Unlock()

	m.emitChange()
	if restartRequired && cb != nil {
		cb(id, "rollback staged for restart")
	}
	return nil
}

// TriggerCommand lazily activates any enabled plugin listening to onCommand:<actionID>.
func (m *Manager) TriggerCommand(ctx context.Context, actionID string) error {
	return m.triggerByMatcher(ctx, func(pm *PluginManifest) bool {
		return pm.MatchesCommand(actionID)
	})
}

// TriggerView lazily activates any enabled plugin listening to onView:<viewID>.
func (m *Manager) TriggerView(ctx context.Context, viewID string) error {
	return m.triggerByMatcher(ctx, func(pm *PluginManifest) bool {
		return pm.MatchesView(viewID)
	})
}

// TriggerLanguage lazily activates any enabled plugin listening to onLanguage:<languageID>.
func (m *Manager) TriggerLanguage(ctx context.Context, languageID string) error {
	return m.triggerByMatcher(ctx, func(pm *PluginManifest) bool {
		return pm.MatchesLanguage(languageID)
	})
}

// HasPendingWorkspaceTrigger reports whether at least one enabled, inactive,
// non-revoked plugin declares an onWorkspaceContains:<glob> activation event
// that could be triggered for the current project trust state.
func (m *Manager) HasPendingWorkspaceTrigger() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, mp := range m.plugins {
		if !mp.state.Enabled || mp.active || mp.state.RevokedReason != "" || mp.state.PendingAction == PendingRemove {
			continue
		}
		if mp.state.Source == SourceProject && !m.projectTrust {
			continue
		}
		if mp.dual == nil || mp.dual.Plugin == nil {
			continue
		}
		for _, ev := range mp.dual.Plugin.ActivationEvents {
			if glob, ok := strings.CutPrefix(ev, "onWorkspaceContains:"); ok && glob != "" {
				return true
			}
		}
	}
	return false
}

// TriggerWorkspace lazily activates any enabled plugin listening to onWorkspaceContains:<glob>.
func (m *Manager) TriggerWorkspace(ctx context.Context, relFiles []string) error {
	if len(relFiles) == 0 {
		return nil
	}
	return m.triggerByMatcher(ctx, func(pm *PluginManifest) bool {
		return pm.MatchesWorkspace(relFiles)
	})
}

func (m *Manager) triggerByMatcher(ctx context.Context, match func(*PluginManifest) bool) error {
	m.mu.RLock()
	var toActivate []string
	for id, mp := range m.plugins {
		if !mp.state.Enabled || mp.active || mp.state.RevokedReason != "" || mp.state.PendingAction == PendingRemove {
			continue
		}
		if mp.state.Source == SourceProject && !m.projectTrust {
			continue
		}
		if mp.dual != nil && mp.dual.Plugin != nil && match(mp.dual.Plugin) {
			toActivate = append(toActivate, id)
		}
	}
	m.mu.RUnlock()

	slices.Sort(toActivate)
	var errs []error
	for _, id := range toActivate {
		if err := m.ActivatePlugin(ctx, id); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (m *Manager) persistStateLocked(mp *managedPlugin) {
	if mp == nil || mp.state.Source == SourceProject || m.rootDir == "" {
		return
	}
	m.state.Plugins[mp.state.ID] = mp.state
	_ = saveRegistryState(m.rootDir, m.state)
}

func (m *Manager) emitChange() {
	m.mu.RLock()
	cb := m.onChange
	m.mu.RUnlock()
	if cb != nil {
		cb()
	}
}

func randomHex(nBytes int) string {
	buf := make([]byte, nBytes)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}
