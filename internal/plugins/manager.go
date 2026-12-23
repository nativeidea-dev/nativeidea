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
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/nativeext"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
)

// ErrPluginPendingRemove is returned when an operation targets a resident
// plugin that has been uninstalled and is waiting for an IDE restart.
var ErrPluginPendingRemove = errors.New("plugins: plugin is pending removal until IDE restart")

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

type offEngineCtxKey struct{}

// WithOffEngine marks ctx as running off the NSGo engine goroutine so Manager
// marshals native extension lifecycle calls (Initialize, Activate, Deactivate,
// Close) onto ManagerOptions.RunOnEngine while keeping disk I/O, verification,
// and dynamic library loading on the caller's background goroutine.
func WithOffEngine(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, offEngineCtxKey{}, true)
}

func isOffEngine(ctx context.Context) bool {
	return ctx != nil && ctx.Value(offEngineCtxKey{}) != nil
}

// ManagerOptions configures a plugin Manager.
type ManagerOptions struct {
	RootDir      string
	DataRootDir  string
	CacheRootDir string
	Host         *nativeext.Host
	IDEVersion   string
	Policy       TrustPolicy
	HTTPClient   *http.Client

	RunOnEngine       func(ctx context.Context, fn func() error) error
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

type activationFlight struct {
	done      chan struct{}
	err       error
	offEngine bool
	cancel    context.CancelFunc
}

// Manager owns plugin staging, verification, persistence, lazy activation,
// first-boot rollback, resident restart tracking, local links, project plugins,
// and marketplace operations.
type Manager struct {
	mu             sync.RWMutex
	pluginOpMu     sync.Mutex
	pluginOpLocks  map[string]*sync.Mutex
	rootDir        string
	dataRootDir    string
	cacheRootDir   string
	host           *nativeext.Host
	ideVersion     string
	policy         TrustPolicy
	marketplace    *MarketplaceClient
	index          *RegistryIndex
	revocations    RegistryRevocations
	state          RegistryState
	plugins        map[string]*managedPlugin
	activating     map[string]*activationFlight
	projectRoot    string
	projectTrust   bool
	projectSyncSeq uint64
	restartReq     bool

	runOnEngine       func(ctx context.Context, fn func() error) error
	onChange          func()
	onRollback        func(RollbackEvent)
	onRestartRequired func(pluginID string, reason string)
	onRevoked         func(RevokedEvent)
}

func isContextErr(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func (m *Manager) invokeOnEngine(ctx context.Context, fn func() error) error {
	if isOffEngine(ctx) && m.runOnEngine != nil {
		return m.runOnEngine(ctx, fn)
	}
	return fn()
}

func (m *Manager) closeOnEngine(ctx context.Context, ext *nativeext.Extension) {
	if ext == nil {
		return
	}
	if isOffEngine(ctx) && m.runOnEngine != nil {
		_ = m.runOnEngine(context.Background(), ext.Close)
		return
	}
	_ = ext.Close()
}

func (m *Manager) deactivateOnEngine(ctx context.Context, ext *nativeext.Extension) {
	if ext == nil {
		return
	}
	if isOffEngine(ctx) && m.runOnEngine != nil {
		_ = m.runOnEngine(context.Background(), ext.Deactivate)
		return
	}
	_ = ext.Deactivate()
}

func (m *Manager) isCurrentProjectSync(ctx context.Context, seq uint64) bool {
	if ctx != nil && ctx.Err() != nil {
		return false
	}
	m.mu.RLock()
	current := m.projectSyncSeq == seq
	m.mu.RUnlock()
	return current
}

func fileSHA256Hex(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (m *Manager) lockPluginOp(pluginID string) func() {
	m.pluginOpMu.Lock()
	if m.pluginOpLocks == nil {
		m.pluginOpLocks = make(map[string]*sync.Mutex)
	}
	mu, ok := m.pluginOpLocks[pluginID]
	if !ok {
		mu = &sync.Mutex{}
		m.pluginOpLocks[pluginID] = mu
	}
	m.pluginOpMu.Unlock()
	mu.Lock()
	return mu.Unlock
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
	dataRootDir := strings.TrimSpace(opts.DataRootDir)
	if dataRootDir == "" && opts.RootDir != "" {
		dataRootDir = filepath.Join(opts.RootDir, "plugin-data")
	}
	cacheRootDir := strings.TrimSpace(opts.CacheRootDir)
	if cacheRootDir == "" && opts.RootDir != "" {
		cacheRootDir = filepath.Join(opts.RootDir, "plugin-cache")
	}
	return &Manager{
		rootDir:           opts.RootDir,
		dataRootDir:       dataRootDir,
		cacheRootDir:      cacheRootDir,
		host:              opts.Host,
		ideVersion:        opts.IDEVersion,
		policy:            policy,
		marketplace:       NewMarketplaceClient(cacheDir, opts.HTTPClient),
		state:             RegistryState{SchemaVersion: 1, Plugins: make(map[string]PluginState)},
		plugins:           make(map[string]*managedPlugin),
		activating:        make(map[string]*activationFlight),
		runOnEngine:       opts.RunOnEngine,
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

// DataDir returns the deterministic, plugin-isolated persistent data directory
// path (<AppDataDir>/plugin-data/<sanitizedPluginID>) for pluginID.
func (m *Manager) DataDir(pluginID string) (string, error) {
	seg, err := SanitizePluginDirID(pluginID)
	if err != nil {
		return "", err
	}
	m.mu.RLock()
	base := m.dataRootDir
	m.mu.RUnlock()
	if base == "" {
		return "", errors.New("plugins: plugin data root directory not configured")
	}
	return resolvePluginScopedDir(base, seg)
}

// CacheDir returns the deterministic, plugin-isolated disposable cache directory
// path (<AppCacheDir>/plugin-cache/<sanitizedPluginID>) for pluginID.
func (m *Manager) CacheDir(pluginID string) (string, error) {
	seg, err := SanitizePluginDirID(pluginID)
	if err != nil {
		return "", err
	}
	m.mu.RLock()
	base := m.cacheRootDir
	m.mu.RUnlock()
	if base == "" {
		return "", errors.New("plugins: plugin cache root directory not configured")
	}
	return resolvePluginScopedDir(base, seg)
}

// EnsurePluginDirs validates pluginID and creates its isolated data_dir and
// cache_dir with 0700 permissions when configured.
func (m *Manager) EnsurePluginDirs(pluginID string) (dataDir string, cacheDir string, err error) {
	seg, err := SanitizePluginDirID(pluginID)
	if err != nil {
		return "", "", err
	}
	m.mu.RLock()
	dataRoot := m.dataRootDir
	cacheRoot := m.cacheRootDir
	m.mu.RUnlock()
	if dataRoot != "" {
		dataDir, err = ensurePluginScopedDir(dataRoot, seg)
		if err != nil {
			return "", "", fmt.Errorf("create plugin data_dir: %w", err)
		}
	}
	if cacheRoot != "" {
		cacheDir, err = ensurePluginScopedDir(cacheRoot, seg)
		if err != nil {
			return "", "", fmt.Errorf("create plugin cache_dir: %w", err)
		}
	}
	return dataDir, cacheDir, nil
}

// HasPermission reports whether pluginID is a known, enabled, non-revoked,
// trusted plugin whose manifest declares permission.
func (m *Manager) HasPermission(pluginID, permission string) bool {
	if m == nil {
		return false
	}
	id := strings.ToLower(strings.TrimSpace(pluginID))
	perm := strings.ToLower(strings.TrimSpace(permission))
	if id == "" || perm == "" {
		return false
	}
	m.mu.RLock()
	mp, ok := m.plugins[id]
	if !ok || mp == nil || mp.dual == nil || mp.dual.Plugin == nil {
		m.mu.RUnlock()
		return false
	}
	if !mp.state.Enabled || mp.state.RevokedReason != "" || mp.state.PendingAction == PendingRemove {
		m.mu.RUnlock()
		return false
	}
	if mp.state.Source == SourceProject && !m.projectTrust {
		m.mu.RUnlock()
		return false
	}
	ext := mp.ext
	wasActive := mp.active
	has := mp.dual.Plugin.HasPermission(perm)
	m.mu.RUnlock()
	if !has {
		return false
	}
	if wasActive && ext != nil && ext.Status().State != nativeext.StateActive {
		return false
	}
	return true
}

func resolvePluginScopedDir(baseDir, sanitizedID string) (string, error) {
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return "", err
	}
	target := filepath.Join(absBase, sanitizedID)
	if !pathStrictlyWithinDir(absBase, target) {
		return "", fmt.Errorf("%w: plugin directory %q escapes root", ErrInvalidPluginManifest, sanitizedID)
	}
	return target, nil
}

func ensurePluginScopedDir(baseDir, sanitizedID string) (string, error) {
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return "", err
	}
	appRoot := filepath.Dir(absBase)
	if appRoot == absBase {
		return "", fmt.Errorf("%w: invalid plugin base directory %q", ErrInvalidPluginManifest, absBase)
	}
	if err := os.MkdirAll(appRoot, 0o700); err != nil {
		return "", err
	}
	if err := ensureRegularDir0700(absBase, "plugin base directory"); err != nil {
		return "", err
	}
	realAppRoot, err := filepath.EvalSymlinks(appRoot)
	if err != nil {
		return "", err
	}
	realBase, err := filepath.EvalSymlinks(absBase)
	if err != nil {
		return "", err
	}
	if !pathStrictlyWithinDir(realAppRoot, realBase) {
		return "", fmt.Errorf("%w: plugin base directory %q escapes app directory via symlink", ErrInvalidPluginManifest, absBase)
	}

	target := filepath.Join(absBase, sanitizedID)
	if !pathStrictlyWithinDir(absBase, target) {
		return "", fmt.Errorf("%w: plugin directory %q escapes root", ErrInvalidPluginManifest, sanitizedID)
	}
	if err := ensureRegularDir0700(target, fmt.Sprintf("plugin directory %q", sanitizedID)); err != nil {
		return "", err
	}
	realTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", err
	}
	if !pathStrictlyWithinDir(realBase, realTarget) {
		return "", fmt.Errorf("%w: plugin directory %q escapes root via symlink", ErrInvalidPluginManifest, sanitizedID)
	}
	return target, nil
}

// ensureRegularDir0700 creates dir via os.Mkdir (never following symlinks),
// verifies via os.Lstat that an existing path is a regular directory rather
// than a symlink, and re-verifies via os.Lstat before tightening permissions
// to 0700.
func ensureRegularDir0700(dir, label string) error {
	if err := os.Mkdir(dir, 0o700); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		info, statErr := os.Lstat(dir)
		if statErr != nil {
			return statErr
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("%w: %s must be a regular directory", ErrInvalidPluginManifest, label)
		}
	}
	// Re-check via Lstat immediately before Chmod to avoid following a swapped symlink.
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%w: %s must be a regular directory", ErrInvalidPluginManifest, label)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	return nil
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
					st.PreviousDir = st.ActiveDir
				}
				st.ActiveVersion = st.PendingVersion
				st.ActiveDir = st.PendingDir
				st.PendingVersion = ""
				st.PendingDir = ""
				st.PendingAction = PendingNone
				st.BootPending = true
				st.UpdatedAt = time.Now().UTC()
				regState.Plugins[id] = st
				changed = true
			}
		}
	}

	// Clean orphaned version directories (keep only active, previous, and pending dirs).
	for id, st := range regState.Plugins {
		if st.Source == SourceLinked || st.Source == SourceProject {
			continue
		}
		pluginDir := filepath.Join(root, id)
		entries, readErr := os.ReadDir(pluginDir)
		if readErr != nil {
			continue
		}
		activeDir := versionDirName(st.ActiveVersion, st.ActiveDir)
		prevDir := versionDirName(st.PreviousVersion, st.PreviousDir)
		pendDir := versionDirName(st.PendingVersion, st.PendingDir)
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			ver := entry.Name()
			if ver != activeDir && ver != prevDir && ver != pendDir {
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
	return filepath.Join(m.rootDir, st.ID, versionDirName(st.ActiveVersion, st.ActiveDir))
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

// PreparedInstall represents an extracted, verified, read-only staged plugin
// package ready to be committed to a Manager's in-memory registry and state.
// PreparePackageBytesWithProgress performs all heavy disk/crypto work off the
// UI thread, while CommitPreparedInstall performs the lightweight state commit
// and optional startup activation on the host thread.
type PreparedInstall struct {
	mu           sync.Mutex
	root         string
	pluginID     string
	version      string
	subdir       string
	source       PluginSource
	dual         *DualManifest
	finalDir     string
	pluginParent string
	trustTier    TrustTier
	pkgSHA       string
	artSHA       string
	committed    bool
	cleaned      bool
}

// Cleanup removes the prepared staging directory if it has not been committed.
func (p *PreparedInstall) Cleanup() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.committed || p.cleaned {
		p.mu.Unlock()
		return
	}
	p.cleaned = true
	finalDir := p.finalDir
	parentDir := p.pluginParent
	p.mu.Unlock()

	if finalDir != "" {
		_ = RemoveReadOnlyTree(finalDir)
	}
	if parentDir != "" {
		_ = os.Remove(parentDir)
	}
}

// PreparePackageBytesWithProgress extracts, validates, verifies signatures, and
// stages a .niplugin archive into an isolated read-only directory without
// mutating existing installed directories or Manager state. Safe to execute on
// background goroutines; call CommitPreparedInstall to finish or Cleanup to
// discard.
func (m *Manager) PreparePackageBytesWithProgress(
	ctx context.Context,
	data []byte,
	source PluginSource,
	allowUnverifiedOverride bool,
	onProgress ProgressFunc,
) (*PreparedInstall, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	m.mu.RLock()
	root := m.rootDir
	policy := m.policy
	ideVer := m.ideVersion
	revoked := m.revocations
	m.mu.RUnlock()

	if root == "" {
		return nil, errors.New("plugins: manager root directory not configured")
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
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dm, err := LoadDualManifest(tmpDir)
	if err != nil {
		return nil, err
	}
	if !dm.Plugin.CompatibleWithIDE(ideVer) {
		return nil, fmt.Errorf("%w: requires %s, current %s", ErrIncompatibleIDE, dm.Plugin.MinIDEVersion, ideVer)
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
		return nil, fmt.Errorf("%w: %s", ErrPluginRevoked, reason)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	reportProgress(onProgress, InstallProgress{
		PluginID: dm.Plugin.ID,
		Version:  dm.Plugin.Version,
		Stage:    InstallStageVerifying,
	})
	verRes, err := VerifyPluginDir(tmpDir, dm, policy)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	reportProgress(onProgress, InstallProgress{
		PluginID: dm.Plugin.ID,
		Version:  dm.Plugin.Version,
		Stage:    InstallStageInstalling,
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// Atomically pick a conflict-free destination under <root>/<id>/ without
	// ever removing or overwriting an existing directory before commit succeeds.
	unlockOp := m.lockPluginOp(dm.Plugin.ID)
	pluginParentDir := filepath.Join(root, dm.Plugin.ID)
	candidateDir := filepath.Join(pluginParentDir, dm.Plugin.Version)

	m.mu.RLock()
	existing := m.plugins[dm.Plugin.ID]
	hasConflict := false
	if existing != nil {
		activeDir := filepath.Join(pluginParentDir, versionDirName(existing.state.ActiveVersion, existing.state.ActiveDir))
		prevDir := ""
		if existing.state.PreviousVersion != "" {
			prevDir = filepath.Join(pluginParentDir, versionDirName(existing.state.PreviousVersion, existing.state.PreviousDir))
		}
		pendDir := ""
		if existing.state.PendingVersion != "" {
			pendDir = filepath.Join(pluginParentDir, versionDirName(existing.state.PendingVersion, existing.state.PendingDir))
		}
		if existing.stageDir == candidateDir ||
			activeDir == candidateDir ||
			prevDir == candidateDir ||
			pendDir == candidateDir ||
			existing.state.ActiveVersion == dm.Plugin.Version ||
			existing.state.PreviousVersion == dm.Plugin.Version ||
			existing.state.PendingVersion == dm.Plugin.Version {
			hasConflict = true
		}
	}
	m.mu.RUnlock()

	if !hasConflict {
		if _, statErr := os.Lstat(candidateDir); statErr == nil {
			hasConflict = true
		}
	}

	finalDir := candidateDir
	subdir := dm.Plugin.Version
	if hasConflict {
		subdir = dm.Plugin.Version + "-" + nonce
		finalDir = filepath.Join(pluginParentDir, subdir)
	}

	if err := ctx.Err(); err != nil {
		unlockOp()
		return nil, err
	}
	if err := os.MkdirAll(pluginParentDir, 0o755); err != nil {
		unlockOp()
		return nil, err
	}
	if err := os.Rename(tmpDir, finalDir); err != nil {
		_ = os.Remove(pluginParentDir)
		unlockOp()
		return nil, err
	}
	cleanupTmp = false
	unlockOp()

	cleanupFinal := true
	defer func() {
		if cleanupFinal {
			_ = RemoveReadOnlyTree(finalDir)
			_ = os.Remove(pluginParentDir)
		}
	}()

	if err := MakeTreeReadOnly(finalDir); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// Reload DualManifest with finalDir as Dir.
	dm, err = LoadDualManifest(finalDir)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	cleanupFinal = false
	return &PreparedInstall{
		root:         root,
		pluginID:     dm.Plugin.ID,
		version:      dm.Plugin.Version,
		subdir:       subdir,
		source:       source,
		dual:         dm,
		finalDir:     finalDir,
		pluginParent: pluginParentDir,
		trustTier:    verRes.Tier,
		pkgSHA:       pkgSHA,
		artSHA:       artSHA,
	}, nil
}

// CommitPreparedInstall commits a previously prepared plugin stage into Manager
// state, handles resident restart transitions, cleans up any superseded
// unmapped directory only after state commit succeeds, and activates onStartup
// plugins.
func (m *Manager) CommitPreparedInstall(ctx context.Context, prep *PreparedInstall) (PluginStatus, error) {
	if prep == nil {
		return PluginStatus{}, errors.New("plugins: nil prepared install")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		prep.Cleanup()
		return PluginStatus{}, err
	}

	unlockOp := m.lockPluginOp(prep.pluginID)

	prep.mu.Lock()
	if prep.committed || prep.cleaned {
		prep.mu.Unlock()
		unlockOp()
		return PluginStatus{}, errors.New("plugins: prepared install already finalized")
	}
	prep.mu.Unlock()

	if err := ctx.Err(); err != nil {
		unlockOp()
		prep.Cleanup()
		return PluginStatus{}, err
	}

	now := time.Now().UTC()
	var needsRestart bool
	var activateNow bool
	var dirsToRemove []string

	customSubdir := ""
	if prep.subdir != prep.version {
		customSubdir = prep.subdir
	}

	m.mu.Lock()
	existing := m.plugins[prep.pluginID]
	if existing != nil && (existing.resident || (existing.loaded && existing.ext != nil)) {
		if existing.resident {
			existing.active = false
			if existing.state.PendingAction == PendingActivate && existing.state.PendingVersion != "" {
				oldPendDir := filepath.Join(prep.root, prep.pluginID, versionDirName(existing.state.PendingVersion, existing.state.PendingDir))
				if oldPendDir != prep.finalDir && oldPendDir != existing.stageDir {
					dirsToRemove = append(dirsToRemove, oldPendDir)
				}
			}
			existing.state.Enabled = true
			existing.state.PendingAction = PendingActivate
			existing.state.PendingVersion = prep.version
			existing.state.PendingDir = customSubdir
			existing.state.RevokedReason = ""
			existing.state.LastError = ""
			existing.state.UpdatedAt = now
			m.state.Plugins[prep.pluginID] = existing.state
			m.restartReq = true
			_ = saveRegistryState(prep.root, m.state)
			needsRestart = true
		} else {
			// Close currently loaded extension; if resident, defer activation until restart.
			ext := existing.ext
			m.mu.Unlock()
			_ = ext.Close()
			st := ext.Status()
			m.mu.Lock()
			existing = m.plugins[prep.pluginID]
			if existing != nil {
				existing.active = false
				if st.RestartRequired {
					existing.resident = true
					existing.state.Enabled = true
					existing.state.PendingAction = PendingActivate
					existing.state.PendingVersion = prep.version
					existing.state.PendingDir = customSubdir
					existing.state.RevokedReason = ""
					existing.state.LastError = ""
					existing.state.UpdatedAt = now
					m.state.Plugins[prep.pluginID] = existing.state
					m.restartReq = true
					_ = saveRegistryState(prep.root, m.state)
					needsRestart = true
				} else {
					existing.loaded = false
					existing.ext = nil
				}
			}
		}
	}

	if !needsRestart {
		prevVer := ""
		prevDir := ""
		installedAt := now
		bootPending := false
		if existing != nil {
			installedAt = existing.state.InstalledAt
			if existing.state.ActiveVersion != "" && existing.state.ActiveVersion != prep.version {
				prevVer = existing.state.ActiveVersion
				prevDir = existing.state.ActiveDir
				bootPending = true
			} else if existing.stageDir != "" && existing.stageDir != prep.finalDir &&
				existing.state.Source != SourceLinked && existing.state.Source != SourceProject {
				// Same-version reinstall of an unmapped plugin: remove superseded directory after commit.
				dirsToRemove = append(dirsToRemove, existing.stageDir)
			}
		}
		st := PluginState{
			ID:              prep.pluginID,
			ActiveVersion:   prep.version,
			ActiveDir:       customSubdir,
			PreviousVersion: prevVer,
			PreviousDir:     prevDir,
			Enabled:         true,
			BootPending:     bootPending,
			PendingAction:   PendingNone,
			PendingVersion:  "",
			PendingDir:      "",
			Source:          prep.source,
			TrustTier:       prep.trustTier,
			PackageSHA256:   prep.pkgSHA,
			ArtifactSHA256:  prep.artSHA,
			InstalledAt:     installedAt,
			UpdatedAt:       now,
		}
		m.state.Plugins[prep.pluginID] = st
		_ = saveRegistryState(prep.root, m.state)
		m.plugins[prep.pluginID] = &managedPlugin{
			state:     st,
			dual:      prep.dual,
			stageDir:  prep.finalDir,
			hasBinary: prep.dual.NativeExt != nil,
		}
		activateNow = prep.dual.Plugin.HasStartupActivation()
	}

	prep.mu.Lock()
	prep.committed = true
	prep.mu.Unlock()

	restartCB := m.onRestartRequired
	m.mu.Unlock()

	for _, dir := range dirsToRemove {
		_ = RemoveReadOnlyTree(dir)
	}
	unlockOp()

	m.emitChange()

	if needsRestart {
		if restartCB != nil {
			restartCB(prep.pluginID, "upgrade staged for restart")
		}
		ps, _ := m.Get(prep.pluginID)
		return ps, nil
	}
	if activateNow {
		if err := m.ActivatePlugin(ctx, prep.pluginID); err != nil {
			// If rollback occurred, ActivatePlugin handled it; return current status and error.
			ps, _ := m.Get(prep.pluginID)
			return ps, err
		}
	}
	ps, _ := m.Get(prep.pluginID)
	return ps, nil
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
	prep, err := m.PreparePackageBytesWithProgress(ctx, data, source, allowUnverifiedOverride, onProgress)
	if err != nil {
		return PluginStatus{}, err
	}
	return m.CommitPreparedInstall(ctx, prep)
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

	unlockOp := m.lockPluginOp(dm.Plugin.ID)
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
	unlockOp()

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
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}

	// Atomically advance the sync generation, update project root/trust, and
	// remove existing project plugins before any off-engine disk I/O.
	m.mu.Lock()
	if ctx != nil && ctx.Err() != nil {
		m.mu.Unlock()
		return ctx.Err()
	}
	m.projectSyncSeq++
	seq := m.projectSyncSeq
	var oldProjectExts []*nativeext.Extension
	hadOld := false
	for id, mp := range m.plugins {
		if mp.state.Source == SourceProject {
			hadOld = true
			if mp.ext != nil {
				oldProjectExts = append(oldProjectExts, mp.ext)
			}
			delete(m.plugins, id)
		}
	}
	m.projectRoot = projectRoot
	m.projectTrust = trusted
	m.mu.Unlock()

	for _, ext := range oldProjectExts {
		m.deactivateOnEngine(ctx, ext)
	}

	if !m.isCurrentProjectSync(ctx, seq) {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	}

	if !trusted || strings.TrimSpace(projectRoot) == "" {
		if hadOld {
			m.emitChange()
		}
		return nil
	}

	pluginsDir := filepath.Join(projectRoot, ".nativeidea", "plugins")
	entries, err := os.ReadDir(pluginsDir)
	if !m.isCurrentProjectSync(ctx, seq) {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	}
	if err != nil {
		if hadOld {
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

	type discoveredProjectPlugin struct {
		dir    string
		dual   *DualManifest
		verRes VerificationResult
	}
	var discovered []discoveredProjectPlugin
	for _, entry := range entries {
		if !m.isCurrentProjectSync(ctx, seq) {
			if ctx != nil && ctx.Err() != nil {
				return ctx.Err()
			}
			return nil
		}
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
		discovered = append(discovered, discoveredProjectPlugin{dir: dir, dual: dm, verRes: verRes})
	}

	var startupIDs []string
	m.mu.Lock()
	if (ctx != nil && ctx.Err() != nil) || m.projectSyncSeq != seq || !m.projectTrust || m.projectRoot != projectRoot {
		m.mu.Unlock()
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	}
	for _, item := range discovered {
		dm := item.dual
		if _, exists := m.plugins[dm.Plugin.ID]; !exists {
			st := PluginState{
				ID:            dm.Plugin.ID,
				ActiveVersion: dm.Plugin.Version,
				Enabled:       true,
				Source:        SourceProject,
				LinkedDir:     item.dir,
				TrustTier:     item.verRes.Tier,
			}
			m.plugins[dm.Plugin.ID] = &managedPlugin{
				state:     st,
				dual:      dm,
				stageDir:  item.dir,
				hasBinary: dm.NativeExt != nil,
			}
			if dm.Plugin.HasStartupActivation() {
				startupIDs = append(startupIDs, dm.Plugin.ID)
			}
		}
	}
	m.mu.Unlock()

	if !m.isCurrentProjectSync(ctx, seq) {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	}

	m.emitChange()
	for _, id := range startupIDs {
		if !m.isCurrentProjectSync(ctx, seq) {
			if ctx != nil && ctx.Err() != nil {
				return ctx.Err()
			}
			return nil
		}
		_ = m.ActivatePlugin(ctx, id)
	}
	return nil
}

// ActivatePlugin loads (if needed), initializes, and activates plugin id.
// Concurrent activations for the same plugin ID are deduplicated via an
// in-flight singleflight table without holding pluginOpLocks across engine
// hops. If an on-engine caller arrives while an off-engine activation is in
// flight, it cancels and supersedes the off-engine flight instead of waiting
// on it (preventing engine <-> background AB-BA deadlocks). Context
// cancellations do not record LastError or trigger BootPending rollbacks.
func (m *Manager) ActivatePlugin(ctx context.Context, id string) error {
	callerOffEngine := isOffEngine(ctx)
	for {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}

		m.mu.Lock()
		if ctx != nil && ctx.Err() != nil {
			m.mu.Unlock()
			return ctx.Err()
		}
		mp, ok := m.plugins[id]
		if !ok {
			m.mu.Unlock()
			return fmt.Errorf("%w: %s", ErrPluginNotFound, id)
		}
		if mp.state.PendingAction == PendingRemove {
			m.mu.Unlock()
			return fmt.Errorf("%w: %s", ErrPluginPendingRemove, id)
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

		if flight, inFlight := m.activating[id]; inFlight {
			if !callerOffEngine && flight.offEngine {
				// Never block the engine goroutine waiting on a background flight
				// that may itself be waiting on RunOnEngine (AB-BA deadlock).
				// Cancel the background flight and take over directly on-engine.
				if flight.cancel != nil {
					flight.cancel()
				}
			} else {
				m.mu.Unlock()
				if ctx == nil {
					<-flight.done
					if isContextErr(flight.err) {
						continue
					}
					return flight.err
				}
				select {
				case <-flight.done:
					if isContextErr(flight.err) && ctx.Err() == nil {
						continue
					}
					return flight.err
				case <-ctx.Done():
					return ctx.Err()
				}
			}
		}

		flightCtx := ctx
		var flightCancel context.CancelFunc
		if callerOffEngine {
			baseCtx := ctx
			if baseCtx == nil {
				baseCtx = context.Background()
			}
			flightCtx, flightCancel = context.WithCancel(baseCtx)
		}
		flight := &activationFlight{
			done:      make(chan struct{}),
			offEngine: callerOffEngine,
			cancel:    flightCancel,
		}
		if m.activating == nil {
			m.activating = make(map[string]*activationFlight)
		}
		m.activating[id] = flight

		alreadyLoaded := mp.loaded && mp.ext != nil && mp.ext.Status().State == nativeext.StateDeactivated
		existingExt := mp.ext
		stageDir := mp.stageDir
		dual := mp.dual
		policy := m.policy
		bootPending := mp.state.BootPending
		prevVer := mp.state.PreviousVersion
		failedVer := mp.state.ActiveVersion
		source := mp.state.Source
		expectedProjectRoot := m.projectRoot
		expectedVersion := mp.state.ActiveVersion
		m.mu.Unlock()

		finishFlight := func(err error) error {
			if flightCancel != nil {
				flightCancel()
			}
			m.mu.Lock()
			flight.err = err
			if m.activating[id] == flight {
				delete(m.activating, id)
			}
			close(flight.done)
			m.mu.Unlock()
			return err
		}

		// If already loaded and deactivated, reactivate directly on the engine goroutine.
		if alreadyLoaded {
			if err := m.invokeOnEngine(flightCtx, existingExt.Activate); err != nil {
				return finishFlight(err)
			}
			m.mu.Lock()
			cur, exists := m.plugins[id]
			superseded := m.activating[id] != flight
			alreadyActiveSame := exists && cur == mp && cur.ext == existingExt && cur.active
			stillValid := !superseded && exists && cur == mp && cur.ext == existingExt &&
				cur.state.Enabled && cur.state.PendingAction != PendingRemove &&
				cur.state.RevokedReason == "" &&
				(cur.state.Source != SourceProject || (m.projectTrust && m.projectRoot == expectedProjectRoot))
			if !stillValid {
				m.mu.Unlock()
				if !alreadyActiveSame {
					m.deactivateOnEngine(flightCtx, existingExt)
				}
				return finishFlight(context.Canceled)
			}
			cur.active = true
			cur.state.LastError = ""
			m.persistStateLocked(cur)
			m.mu.Unlock()
			_ = finishFlight(nil)
			m.emitChange()
			return nil
		}

		ext, err := m.loadInitActivate(flightCtx, stageDir, dual, policy)
		if err != nil {
			m.mu.RLock()
			superseded := m.activating[id] != flight
			m.mu.RUnlock()
			if !superseded && !isContextErr(err) && (flightCtx == nil || flightCtx.Err() == nil) {
				if bootPending {
					m.performRollback(flightCtx, id, failedVer, prevVer, source, err)
				} else {
					m.mu.Lock()
					if m.activating[id] == flight {
						if cur, exists := m.plugins[id]; exists && cur == mp && cur.stageDir == stageDir {
							cur.state.LastError = err.Error()
							m.persistStateLocked(cur)
						}
					}
					m.mu.Unlock()
					m.emitChange()
				}
			}
			if superseded && !isContextErr(err) {
				return finishFlight(context.Canceled)
			}
			return finishFlight(err)
		}

		m.mu.Lock()
		cur, exists := m.plugins[id]
		stillValid := m.activating[id] == flight &&
			exists && cur == mp && !cur.active &&
			cur.state.Enabled && cur.state.PendingAction != PendingRemove &&
			cur.state.RevokedReason == "" &&
			cur.state.ActiveVersion == expectedVersion && cur.stageDir == stageDir &&
			(cur.state.Source != SourceProject || (m.projectTrust && m.projectRoot == expectedProjectRoot))
		if !stillValid {
			m.mu.Unlock()
			m.closeOnEngine(flightCtx, ext)
			return finishFlight(context.Canceled)
		}
		cur.ext = ext
		cur.loaded = true
		cur.active = true
		cur.resident = ext.Status().Resident
		cur.state.BootPending = false
		cur.state.LastError = ""
		m.persistStateLocked(cur)
		m.mu.Unlock()
		_ = finishFlight(nil)
		m.emitChange()
		return nil
	}
}

func (m *Manager) loadInitActivate(ctx context.Context, stageDir string, dual *DualManifest, policy TrustPolicy) (*nativeext.Extension, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Run pure-Go signature, trust policy, and digest verification off the engine
	// goroutine before entering nativeext.Host.LoadManifest on the engine thread.
	if _, err := VerifyPluginDir(stageDir, dual, policy); err != nil {
		return nil, err
	}
	expectedSHA := ""
	if dual.NativeExt != nil {
		if target, _, ok := nativeext.CurrentTarget(); ok {
			if art, binPath, err := dual.NativeExt.ResolveTarget(target); err == nil {
				if art.SHA256 != "" {
					expectedSHA = art.SHA256
				} else if h, err := fileSHA256Hex(binPath); err == nil {
					expectedSHA = h
				}
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// Always keep AllowUnverified false on LoadOptions; the in-engine Verifier
	// enforces an O(1) digest check against the staged binary to prevent TOCTOU
	// tampering without repeating full-tree verification on the engine thread.
	loadOpts := nativeext.LoadOptions{
		AllowedCapabilities: nativeext.CapAll,
		Verifier: func(_ context.Context, info nativeext.VerificationInfo) error {
			if expectedSHA != "" && !strings.EqualFold(info.SHA256, expectedSHA) {
				return fmt.Errorf("%w: staged artifact digest mismatch", ErrTamperedPackage)
			}
			return nil
		},
		AllowUnverified: false,
	}
	manifestPath := filepath.Join(stageDir, NativeExtManifestFileName)
	dataDir, cacheDir, err := m.EnsurePluginDirs(dual.Plugin.ID)
	if err != nil {
		return nil, fmt.Errorf("provision plugin dirs for %s: %w", dual.Plugin.ID, err)
	}
	cfg, err := json.Marshal(pluginapi.InitConfig{
		PluginID: dual.Plugin.ID,
		Version:  dual.Plugin.Version,
		StageDir: stageDir,
		DataDir:  dataDir,
		CacheDir: cacheDir,
	})
	if err != nil {
		return nil, fmt.Errorf("encode init config for %s: %w", dual.Plugin.ID, err)
	}

	var (
		handoffMu sync.Mutex
		loadedExt *nativeext.Extension
		abandoned bool
	)
	err = m.invokeOnEngine(ctx, func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		ext, err := m.host.LoadManifest(ctx, manifestPath, loadOpts)
		if err != nil {
			return err
		}
		if err := ext.Initialize(cfg); err != nil {
			_ = ext.Close()
			return fmt.Errorf("initialize %s: %w", dual.Plugin.ID, err)
		}
		if err := ext.Activate(); err != nil {
			_ = ext.Close()
			return fmt.Errorf("activate %s: %w", dual.Plugin.ID, err)
		}
		handoffMu.Lock()
		if abandoned || ctx.Err() != nil {
			handoffMu.Unlock()
			_ = ext.Close()
			if err := ctx.Err(); err != nil {
				return err
			}
			return context.Canceled
		}
		loadedExt = ext
		handoffMu.Unlock()
		return nil
	})
	handoffMu.Lock()
	if err != nil {
		abandoned = true
		orphan := loadedExt
		loadedExt = nil
		handoffMu.Unlock()
		if orphan != nil {
			m.closeOnEngine(ctx, orphan)
		}
		return nil, err
	}
	ext := loadedExt
	handoffMu.Unlock()
	if ext == nil {
		return nil, context.Canceled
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
	prevSubdir := mp.state.PreviousDir
	if prevVer != "" && source != SourceLinked && source != SourceProject {
		candidate := filepath.Join(root, id, versionDirName(prevVer, prevSubdir))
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
			mp.state.ActiveDir = prevSubdir
			mp.state.PreviousVersion = ""
			mp.state.PreviousDir = ""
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
// handles cleanly) and marks it disabled in persisted state. Must be called on
// the engine goroutine when a native extension is active.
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
	if mp.state.PendingAction == PendingRemove {
		m.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrPluginPendingRemove, id)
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
// OnRestartRequired. Must be called on the engine goroutine when a native
// extension is loaded.
func (m *Manager) Uninstall(id string) error {
	unlockOp := m.lockPluginOp(id)
	m.mu.Lock()
	mp, ok := m.plugins[id]
	if !ok {
		m.mu.Unlock()
		unlockOp()
		return fmt.Errorf("%w: %s", ErrPluginNotFound, id)
	}
	ext := mp.ext
	alreadyResident := mp.resident
	source := mp.state.Source
	root := m.rootDir
	m.mu.Unlock()

	restartRequired := alreadyResident
	if ext != nil && !alreadyResident {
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
			mp.state.PendingVersion = ""
			mp.state.PendingDir = ""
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
	unlockOp()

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
	unlockOp := m.lockPluginOp(id)
	m.mu.RLock()
	mp, ok := m.plugins[id]
	if !ok {
		m.mu.RUnlock()
		unlockOp()
		return fmt.Errorf("%w: %s", ErrPluginNotFound, id)
	}
	if mp.state.PendingAction == PendingRemove {
		m.mu.RUnlock()
		unlockOp()
		return fmt.Errorf("%w: %s", ErrPluginPendingRemove, id)
	}
	stageDir := mp.stageDir
	policy := m.policy
	m.mu.RUnlock()

	dm, err := LoadDualManifest(stageDir)
	if err != nil {
		unlockOp()
		return err
	}
	verRes, err := VerifyPluginDir(stageDir, dm, policy)
	if err != nil {
		unlockOp()
		return err
	}
	m.mu.Lock()
	if cur, exists := m.plugins[id]; exists && cur.state.PendingAction != PendingRemove {
		cur.dual = dm
		cur.hasBinary = dm.NativeExt != nil
		cur.state.TrustTier = verRes.Tier
		cur.state.LastError = ""
		m.persistStateLocked(cur)
	}
	m.mu.Unlock()
	unlockOp()
	m.emitChange()
	return nil
}

// RollBack switches plugin id back to its stored PreviousVersion when present.
// Must be called on the engine goroutine.
func (m *Manager) RollBack(ctx context.Context, id string) error {
	return m.RollBackWithProgress(ctx, id, nil)
}

// RollBackWithProgress switches plugin id back to its stored PreviousVersion
// while reporting progress and honoring ctx cancellation. Must be called on
// the engine goroutine (never with WithOffEngine) so closing a loaded native
// extension never hops across threads while holding pluginOpLocks.
func (m *Manager) RollBackWithProgress(ctx context.Context, id string, onProgress ProgressFunc) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if isOffEngine(ctx) {
		return errors.New("plugins: RollBackWithProgress must be called on the engine goroutine")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	unlockOp := m.lockPluginOp(id)
	m.mu.Lock()
	mp, ok := m.plugins[id]
	if !ok {
		m.mu.Unlock()
		unlockOp()
		return fmt.Errorf("%w: %s", ErrPluginNotFound, id)
	}
	if mp.state.PendingAction == PendingRemove {
		m.mu.Unlock()
		unlockOp()
		return fmt.Errorf("%w: %s", ErrPluginPendingRemove, id)
	}
	prevVer := mp.state.PreviousVersion
	prevSubdir := mp.state.PreviousDir
	if prevVer == "" || mp.state.Source == SourceLinked || mp.state.Source == SourceProject {
		m.mu.Unlock()
		unlockOp()
		return fmt.Errorf("plugins: %s has no previous version to roll back to", id)
	}
	prevDir := filepath.Join(m.rootDir, id, versionDirName(prevVer, prevSubdir))
	if info, statErr := os.Stat(prevDir); statErr != nil || !info.IsDir() {
		m.mu.Unlock()
		unlockOp()
		return fmt.Errorf("plugins: previous version %s for %s is unavailable", prevVer, id)
	}
	ext := mp.ext
	wasLoaded := mp.loaded
	alreadyResident := mp.resident
	m.mu.Unlock()

	reportProgress(onProgress, InstallProgress{
		PluginID: id,
		Version:  prevVer,
		Stage:    InstallStageRollingBack,
	})
	if err := ctx.Err(); err != nil {
		unlockOp()
		return err
	}

	prevDual, err := LoadDualManifest(prevDir)
	if err != nil {
		unlockOp()
		return err
	}
	if err := ctx.Err(); err != nil {
		unlockOp()
		return err
	}

	restartRequired := alreadyResident
	if ext != nil && wasLoaded && !alreadyResident {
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
			mp.state.PendingDir = prevSubdir
			mp.state.UpdatedAt = time.Now().UTC()
			m.restartReq = true
		} else {
			mp.state.ActiveVersion = prevVer
			mp.state.ActiveDir = prevSubdir
			mp.state.PreviousVersion = ""
			mp.state.PreviousDir = ""
			mp.state.PendingAction = PendingNone
			mp.state.PendingVersion = ""
			mp.state.PendingDir = ""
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
	unlockOp()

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
