package toolchain

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ulikunitz/xz"
)

const (
	defaultUpdateCheckInterval = 24 * time.Hour
	defaultFailureCooldown     = 15 * time.Minute
	maxDownloadBytes           = 1 << 30   // 1 GiB safety cap per downloaded artifact
	maxArchiveFileBytes        = 512 << 20 // 512 MiB safety cap per file
	maxArchiveTotalBytes       = 1 << 30   // 1 GiB safety cap per unpacked archive
	maxArchiveEntries          = 50000
)

// Option configures a toolchain Manager.
type Option func(*Manager)

// WithHTTPClient sets the HTTP client used for downloads and update checks.
func WithHTTPClient(client *http.Client) Option {
	return func(m *Manager) {
		if client != nil {
			m.httpClient = client
		}
	}
}

// WithMirrorPrefix provides a dynamic callback returning the configured GitHub mirror prefix.
func WithMirrorPrefix(fn func() string) Option {
	return func(m *Manager) {
		m.mirrorPrefix = fn
	}
}

// WithAllowedDownloadHosts registers explicit trusted download hosts or base
// URLs (e.g. corporate mirrors or local httptest servers in unit tests) in
// addition to the active channel provider's built-in host allowlist (P1-G).
func WithAllowedDownloadHosts(hostsOrURLs ...string) Option {
	return func(m *Manager) {
		for _, entry := range hostsOrURLs {
			trimmed := strings.TrimSpace(entry)
			if trimmed == "" {
				continue
			}
			if strings.Contains(trimmed, "://") {
				if h := allowedHostFromBaseURL(trimmed); h != "" {
					m.allowedDownloadHosts = appendAllowedHost(m.allowedDownloadHosts, h)
				}
				continue
			}
			m.allowedDownloadHosts = appendAllowedHost(m.allowedDownloadHosts, strings.ToLower(trimmed))
		}
	}
}

// AllowedDownloadHostsProvider may be implemented by custom ReleaseProviders
// (such as test fixture providers) to explicitly declare their trusted artifact
// download hosts rather than relying on implicit loopback trust.
type AllowedDownloadHostsProvider interface {
	AllowedDownloadHosts() []string
}

// WithReleaseProvider sets the release provider used for update checks and latest installs.
func WithReleaseProvider(provider ReleaseProvider) Option {
	return func(m *Manager) {
		m.provider = provider
		m.customProvider = provider != nil
	}
}

// WithCommandEnv configures the dynamic environment builder used when invoking
// subprocess package installers (e.g., go install, npm, uv/pip) so they inherit
// NativeIDEA's active HTTP/SOCKS proxy settings or clear proxy env vars under No proxy.
func WithCommandEnv(fn func(ctx context.Context) []string) Option {
	return func(m *Manager) {
		m.commandEnvFn = fn
	}
}

// WithProxyRoute configures a credential-free proxy route reporter for download
// error diagnostics (e.g., "http://127.0.0.1:7897" or "" for direct).
func WithProxyRoute(fn func(ctx context.Context, rawURL string) string) Option {
	return func(m *Manager) {
		m.proxyRouteFn = fn
	}
}

// WithClock overrides the time source (useful for deterministic throttle tests).
func WithClock(now func() time.Time) Option {
	return func(m *Manager) {
		if now != nil {
			m.now = now
		}
	}
}

// WithCheckInterval overrides the update check cooldown interval (default 24h).
func WithCheckInterval(interval time.Duration) Option {
	return func(m *Manager) {
		if interval >= 0 {
			m.checkInterval = interval
		}
	}
}

// WithFailureCooldown overrides the cooldown applied after a failed automatic
// check or download so offline/broken states do not enter retry loops.
func WithFailureCooldown(cooldown time.Duration) Option {
	return func(m *Manager) {
		if cooldown >= 0 {
			m.failureCooldown = cooldown
		}
	}
}

// WithCompatibilityCheck configures an optional compatibility validator invoked
// before automatically upgrading a managed tool to a newly discovered release.
func WithCompatibilityCheck(fn func(spec ToolSpec, activeVersion string, info ReleaseInfo) error) Option {
	return func(m *Manager) {
		m.compatCheck = fn
	}
}

// WithLookPath overrides system PATH lookup (useful for deterministic tests).
func WithLookPath(fn func(string) (string, error)) Option {
	return func(m *Manager) {
		if fn != nil {
			m.lookPath = fn
			m.customLookPath = true
		}
	}
}

// Manager coordinates discovery and versioned managed installs under <appDataDir>/tools.
type Manager struct {
	toolsDir             string
	httpClient           *http.Client
	mirrorPrefix         func() string
	provider             ReleaseProvider
	customProvider       bool
	now                  func() time.Time
	checkInterval        time.Duration
	failureCooldown      time.Duration
	compatCheck          func(spec ToolSpec, activeVersion string, info ReleaseInfo) error
	lookPath             func(string) (string, error)
	customLookPath       bool
	commandEnvFn         func(ctx context.Context) []string
	proxyRouteFn         func(ctx context.Context, rawURL string) string
	allowedDownloadHosts []string
	writeStateHook       func(toolRoot *os.Root, state ToolState) error

	mu           sync.Mutex
	stateVersion atomic.Uint64

	cooldownMu  sync.Mutex
	lastFailure map[string]time.Time
}

// StateVersion returns a monotonic counter incremented whenever managed tool
// state is written or uninstalled through this Manager.
func (m *Manager) StateVersion() uint64 {
	if m == nil {
		return 0
	}
	return m.stateVersion.Load()
}

// NewManager creates a Manager storing managed tools under filepath.Join(appDataDir, "tools").
// If appDataDir is empty or relative, the manager enters a non-writable state
// (ToolsDir() == "") and never silently writes to relative "./tools".
func NewManager(appDataDir string, opts ...Option) *Manager {
	toolsDir := ""
	if trimmed := strings.TrimSpace(appDataDir); trimmed != "" && filepath.IsAbs(trimmed) {
		toolsDir = filepath.Join(filepath.Clean(trimmed), "tools")
	}
	m := &Manager{
		toolsDir: toolsDir,
		httpClient: &http.Client{
			Timeout:       5 * time.Minute,
			CheckRedirect: SafeRedirectPolicy,
		},
		now:             time.Now,
		checkInterval:   defaultUpdateCheckInterval,
		failureCooldown: defaultFailureCooldown,
		lookPath:        exec.LookPath,
		lastFailure:     make(map[string]time.Time),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	if m.provider == nil {
		m.provider = newDefaultReleaseProvider(m.httpClient, m.mirrorPrefix, m.proxyRouteFn)
	}
	return m
}

func (m *Manager) commandEnv(ctx context.Context) []string {
	var env []string
	if m != nil && m.commandEnvFn != nil {
		env = m.commandEnvFn(ctx)
	} else {
		env = os.Environ()
	}
	return CleanEnvSlice(env, m.toolsDir)
}

func (m *Manager) proxyRouteSuffix(ctx context.Context, rawURL string) string {
	if m == nil || m.proxyRouteFn == nil {
		return ""
	}
	if via := strings.TrimSpace(m.proxyRouteFn(ctx, rawURL)); via != "" {
		return " via " + via
	}
	return ""
}

// ToolsDir returns the root directory for IDE-managed tools.
func (m *Manager) ToolsDir() string {
	return m.toolsDir
}

// ToolDir returns the managed directory for a specific tool ID.
func (m *Manager) ToolDir(toolID string) (string, error) {
	if m == nil || m.toolsDir == "" || !filepath.IsAbs(m.toolsDir) {
		return "", ErrInvalidToolsDir
	}
	if err := validateSegment(toolID); err != nil {
		return "", fmt.Errorf("%w: %q", ErrInvalidToolID, toolID)
	}
	return filepath.Join(m.toolsDir, toolID), nil
}

// State reads tools/<tool-id>/state.json. If no state file exists, an empty ToolState is returned.
func (m *Manager) State(toolID string) (ToolState, error) {
	// P2-2: state.json is updated atomically via temp-file + fsync + os.Rename,
	// so read-only State() only needs m.mu (never coord.ioMu) and can safely be
	// called from external policyCheck callbacks once writers release m.mu!
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.readStateLocked(toolID)
}

func (m *Manager) readStateLocked(toolID string) (ToolState, error) {
	if m == nil || m.toolsDir == "" || !filepath.IsAbs(m.toolsDir) {
		return ToolState{}, ErrInvalidToolsDir
	}
	if err := validateSegment(toolID); err != nil {
		return ToolState{}, fmt.Errorf("%w: %q", ErrInvalidToolID, toolID)
	}
	toolsRoot, toolRoot, _, _, err := openManagedToolDir(m.toolsDir, toolID, false)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ToolState{ToolID: toolID}, nil
		}
		return ToolState{}, err
	}
	defer toolsRoot.Close()
	defer toolRoot.Close()
	return readStateFromToolRoot(toolRoot, toolID)
}

func (m *Manager) writeStateLocked(state ToolState) error {
	if m == nil || m.toolsDir == "" || !filepath.IsAbs(m.toolsDir) {
		return ErrInvalidToolsDir
	}
	toolsRoot, toolRoot, _, _, err := openManagedToolDir(m.toolsDir, state.ToolID, true)
	if err != nil {
		return err
	}
	defer toolsRoot.Close()
	defer toolRoot.Close()
	if err := writeStateToToolRoot(toolRoot, state); err != nil {
		return err
	}
	m.stateVersion.Add(1)
	return nil
}

// Resolve locates a tool executable according to ResolveOptions while keeping
// IDE-managed, project-env, PATH, and custom sources explicitly separated.
func (m *Manager) Resolve(spec ToolSpec, opts ResolveOptions) Resolution {
	m.mu.Lock()
	state, _ := m.readStateLocked(spec.ID)
	m.mu.Unlock()

	mode := opts.Mode
	if mode == "" {
		mode = ModeAuto
	}

	resolveCustom := func(raw string) string {
		path := resolveExplicitPath(raw)
		if path == "" || IsThirdPartyIDEToolPath(path, m.toolsDir) {
			return ""
		}
		return path
	}

	// Custom mode only resolves an explicit custom path.
	if mode == ModeCustom {
		if path := resolveCustom(opts.ProjectCustomPath); path != "" {
			return Resolution{
				Found: true, Path: path, Source: SourceCustom,
				ManagedState: state, Reason: "Project custom path",
			}
		}
		if path := resolveCustom(opts.GlobalCustomPath); path != "" {
			return Resolution{
				Found: true, Path: path, Source: SourceCustom,
				ManagedState: state, Reason: "Custom path",
			}
		}
		return Resolution{Found: false, ManagedState: state, Reason: "Custom path not configured"}
	}

	// Managed-only mode only resolves from IDE-managed storage.
	if mode == ModeManagedOnly {
		if path := m.managedBinaryPath(spec, state); path != "" {
			return Resolution{
				Found: true, Path: path, Source: SourceIDEManaged,
				Version: state.ActiveVersion, ManagedState: state, Reason: "IDE-managed",
			}
		}
		return Resolution{Found: false, ManagedState: state, Reason: "IDE-managed tool not installed"}
	}

	// ModeAuto precedence:
	// 1. Explicit project custom path
	if path := resolveCustom(opts.ProjectCustomPath); path != "" {
		return Resolution{
			Found: true, Path: path, Source: SourceCustom,
			ManagedState: state, Reason: "Project custom path",
		}
	}
	// 2. Explicit global custom path
	if path := resolveCustom(opts.GlobalCustomPath); path != "" {
		return Resolution{
			Found: true, Path: path, Source: SourceCustom,
			ManagedState: state, Reason: "Custom path",
		}
	}
	// 3. Project environment discovery (e.g. .venv/bin, node_modules/.bin)
	if !spec.PreferManaged && opts.ProjectRoot != "" {
		if path, rel := m.findInProjectEnv(opts.ProjectRoot, spec); path != "" {
			return Resolution{
				Found: true, Path: path, Source: SourceProjectEnv,
				ManagedState: state, Reason: "Detected in " + rel,
			}
		}
	}
	// 4. IDE-managed installation
	if path := m.managedBinaryPath(spec, state); path != "" {
		return Resolution{
			Found: true, Path: path, Source: SourceIDEManaged,
			Version: state.ActiveVersion, ManagedState: state, Reason: "IDE-managed",
		}
	}
	// 5. System PATH fallback (strictly excluding third-party IDE managed directories)
	if spec.BinaryName != "" {
		if path, err := m.lookPathFiltered(spec.BinaryName); err == nil && path != "" {
			return Resolution{
				Found: true, Path: path, Source: SourceSystemPATH,
				ManagedState: state, Reason: "Found on PATH",
			}
		}
	}
	return Resolution{Found: false, ManagedState: state, Reason: "Not installed"}
}

// LookPathFiltered locates binaryName on isolated PATH (or the configured test
// lookPath override), strictly rejecting third-party IDE directories.
func (m *Manager) LookPathFiltered(binaryName string) (string, error) {
	return m.lookPathFiltered(binaryName)
}

func (m *Manager) lookPathFiltered(binaryName string) (string, error) {
	if strings.TrimSpace(binaryName) == "" {
		return "", exec.ErrNotFound
	}
	if m.customLookPath {
		path, err := m.lookPath(binaryName)
		if err != nil || path == "" {
			return "", err
		}
		if IsThirdPartyIDEToolPath(path, m.toolsDir) {
			return "", exec.ErrNotFound
		}
		return path, nil
	}
	return LookPathIsolated(binaryName, m.toolsDir)
}

func (m *Manager) managedBinaryPath(spec ToolSpec, state ToolState) string {
	if state.ActiveVersion == "" || validateSegment(state.ActiveVersion) != nil {
		return ""
	}
	dir, err := m.ToolDir(spec.ID)
	if err != nil {
		return ""
	}
	rel := state.ActiveBinary
	if rel == "" {
		rel = platformBinaryName(spec.BinaryName)
	}
	if rel == "" {
		return ""
	}
	verDir := filepath.Join(dir, state.ActiveVersion)
	if !isPathWithinDir(m.toolsDir, verDir) {
		return ""
	}
	candidate, err := safeJoin(verDir, rel)
	if err != nil {
		return ""
	}
	if isExecutableFile(candidate) && isPathWithinDir(verDir, candidate) {
		return candidate
	}
	return ""
}

func resolveExplicitPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if isExecutableFile(raw) {
		return raw
	}
	return ""
}

// FindInProjectEnv locates spec's binary inside projectRoot's configured
// ProjectEnvRelPaths directories, filtering third-party IDE directories before
// probing any executable path.
func (m *Manager) FindInProjectEnv(projectRoot string, spec ToolSpec) (string, string) {
	if m == nil {
		return "", ""
	}
	return m.findInProjectEnv(projectRoot, spec)
}

func (m *Manager) findInProjectEnv(projectRoot string, spec ToolSpec) (string, string) {
	if projectRoot == "" || spec.BinaryName == "" {
		return "", ""
	}
	bin := platformBinaryName(spec.BinaryName)
	candidates := []string{bin}
	if runtime.GOOS == "windows" && filepath.Ext(spec.BinaryName) == "" {
		candidates = append(candidates, spec.BinaryName+".cmd", spec.BinaryName+".bat")
	}
	for _, relDir := range spec.ProjectEnvRelPaths {
		dir := filepath.Join(projectRoot, filepath.FromSlash(relDir))
		if IsThirdPartyIDEToolPath(dir, m.toolsDir) {
			continue
		}
		for _, name := range candidates {
			candidate := filepath.Join(dir, name)
			if isExecutableFile(candidate) && !IsThirdPartyIDEToolPath(candidate, m.toolsDir) {
				return candidate, relDir
			}
		}
	}
	return "", ""
}

func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return info.Mode()&0o111 != 0
}

// ManagedBundleJAR locates the unpacked OSGi/plugin JAR (e.g. java-debug)
// inside the active IDE-managed tool directory, if installed.
func (m *Manager) ManagedBundleJAR(spec ToolSpec) (string, bool) {
	if m == nil || spec.ID == "" {
		return "", false
	}
	m.mu.Lock()
	state, err := m.readStateLocked(spec.ID)
	m.mu.Unlock()
	if err != nil || state.ActiveVersion == "" || validateSegment(state.ActiveVersion) != nil {
		return "", false
	}
	dir, err := m.ToolDir(spec.ID)
	if err != nil {
		return "", false
	}
	verDir := filepath.Join(dir, state.ActiveVersion)
	if !isPathWithinDir(m.toolsDir, verDir) {
		return "", false
	}
	relJar, err := locateMatchingJar(verDir, spec.JarEntryPattern)
	if err != nil {
		return "", false
	}
	full, err := safeJoin(verDir, relJar)
	if err != nil || !isPathWithinDir(verDir, full) {
		return "", false
	}
	return full, true
}

// Install downloads, verifies SHA-256, unpacks to tools/<id>/<version>/, atomically
// updates state.json (shifting ActiveVersion to PreviousVersion), and prunes older versions.
// Any failure cleans up staging artifacts without touching ActiveVersion.
func (m *Manager) Install(ctx context.Context, spec ToolSpec, asset ReleaseAsset, progress func(InstallProgress)) (ToolState, error) {
	return m.installOrStage(ctx, spec, asset, installOptions{stageOnly: false, requireIntegrity: false}, progress)
}

// Stage downloads, verifies SHA-256, and unpacks asset into tools/<id>/<version>/,
// recording PendingVersion in state.json WITHOUT modifying ActiveVersion or
// touching the currently running version directory. Call ActivatePending once
// active sessions for this tool have finished.
func (m *Manager) Stage(ctx context.Context, spec ToolSpec, asset ReleaseAsset, progress func(InstallProgress)) (ToolState, error) {
	return m.installOrStage(ctx, spec, asset, installOptions{stageOnly: true, requireIntegrity: false}, progress)
}

type installOptions struct {
	stageOnly        bool
	requireIntegrity bool
	requireNewerThan string
	pinnedVersion    string
	rejectedVersions []string
	enforceRejected  bool
	blockPrerelease  bool
	markPendingVer   bool
	policyCheck      func() error
	candidate        *ReleaseInfo
}

// validateCandidateForOptions enforces version validity, pin, RejectedVersions,
// anti-downgrade, and prerelease compatibility on every candidate BEFORE any
// download or activation across both primary and fallback channels.
func validateCandidateForOptions(spec ToolSpec, version string, prerelease bool, opts installOptions) error {
	ver := strings.TrimSpace(version)
	if ver == "" || validateSegment(ver) != nil {
		return fmt.Errorf("%w: %q", ErrInvalidVersion, version)
	}
	if pin := strings.TrimSpace(opts.pinnedVersion); pin != "" && ver != pin {
		return fmt.Errorf("%w: tool %s is pinned to %s (refusing %s)", ErrVersionPinned, spec.ID, pin, ver)
	}
	if (opts.enforceRejected || len(opts.rejectedVersions) > 0) && slices.Contains(opts.rejectedVersions, ver) {
		return fmt.Errorf("%w: %s %s is in RejectedVersions", ErrVersionRejected, spec.ID, ver)
	}
	if opts.requireNewerThan != "" && compareVersion(ver, opts.requireNewerThan) <= 0 {
		return fmt.Errorf("%w: candidate %q is not newer than %q", ErrDowngradeRejected, ver, opts.requireNewerThan)
	}
	if opts.blockPrerelease && (prerelease || isPrereleaseVersion(ver)) {
		return fmt.Errorf("%w: refusing automatic prerelease upgrade to %q for %s", ErrIncompatibleVersion, ver, spec.ID)
	}
	return nil
}

func (m *Manager) installOrStage(ctx context.Context, spec ToolSpec, asset ReleaseAsset, opts installOptions, progress func(InstallProgress)) (ToolState, error) {
	if opts.policyCheck != nil {
		if err := opts.policyCheck(); err != nil {
			return ToolState{}, err
		}
	}
	candPre := isPrereleaseVersion(asset.Version)
	if opts.candidate != nil {
		candPre = opts.candidate.Prerelease || candPre
	}
	if err := validateCandidateForOptions(spec, asset.Version, candPre, opts); err != nil {
		return ToolState{}, err
	}
	if opts.requireIntegrity && !hasTrustedIntegrity(asset) {
		return ToolState{}, fmt.Errorf("%w: %s %s has no trusted checksum or integrity digest", ErrMissingChecksum, spec.ID, asset.Version)
	}

	// Strictly enforce managed directory boundary (reject symlinks/junctions) before
	// creating any staging dir or touching disk.
	toolsRoot, toolRoot, _, canonToolDir, err := openManagedToolDir(m.toolsDir, spec.ID, true)
	if err != nil {
		return ToolState{}, err
	}
	defer toolsRoot.Close()
	defer toolRoot.Close()

	if opts.stageOnly {
		coord := getToolCoord(m.toolsDir, spec.ID)
		coord.ioMu.Lock()
		m.mu.Lock()
		existing, readErr := readStateFromToolRoot(toolRoot, spec.ID)
		m.mu.Unlock()
		coord.ioMu.Unlock()
		if readErr == nil && existing.PendingVersion == asset.Version {
			if m.verifyPendingBinaryLocked(toolRoot, canonToolDir, spec, existing) == nil {
				expectedSHA := strings.ToLower(strings.TrimSpace(asset.SHA256))
				if expectedSHA == "" || strings.EqualFold(existing.PendingSHA256, expectedSHA) {
					return existing, nil
				}
			} else {
				// Existing staged directory is corrupt or tampered; remove safely within toolRoot.
				coord.ioMu.Lock()
				if exists, subErr := verifyToolSubdirSafe(toolRoot, canonToolDir, existing.PendingVersion); subErr == nil && exists {
					_ = toolRoot.RemoveAll(existing.PendingVersion)
				}
				coord.ioMu.Unlock()
			}
		}
	}

	downloadURL := m.rewriteURL(asset.URL)
	parsedURL, err := validateDownloadURL(downloadURL)
	if err != nil {
		return ToolState{}, err
	}

	stagingName := ".staging-" + randomHexToken(8)
	if err := toolRoot.Mkdir(stagingName, 0o700); err != nil {
		return ToolState{}, err
	}
	stagingDir := filepath.Join(canonToolDir, stagingName)
	defer func() { _ = toolRoot.RemoveAll(stagingName) }()

	report := func(stage string, downloaded, total int64) {
		if progress != nil {
			progress(InstallProgress{
				ToolID:     spec.ID,
				Version:    asset.Version,
				Stage:      stage,
				Downloaded: downloaded,
				Total:      total,
			})
		}
	}

	if opts.policyCheck != nil {
		if err := opts.policyCheck(); err != nil {
			return ToolState{}, err
		}
	}

	// 1. Download into staging file while streaming SHA-256.
	// If a configured GitHub mirror prefix rewrote asset.URL and fails, fall back
	// to the canonical asset.URL once so broken mirrors never block downloads.
	report("downloading", 0, -1)
	candidates := []string{downloadURL}
	if canonical := strings.TrimSpace(asset.URL); canonical != "" && canonical != downloadURL {
		if _, err := validateDownloadURL(canonical); err == nil {
			candidates = append(candidates, canonical)
		}
	}
	var resp *http.Response
	var lastErr error
	var usedURL string
	for _, candidateURL := range candidates {
		usedURL = candidateURL
		allowedHosts := m.allowedHostsForSpecDownload(spec, candidateURL)
		resp, lastErr = doHTTPGetWithAllowedHosts(ctx, m.httpClient, candidateURL, nil, allowedHosts)
		if lastErr != nil {
			if ctx.Err() != nil {
				return ToolState{}, fmt.Errorf("download %s (%s%s): %w", spec.ID, candidateURL, m.proxyRouteSuffix(ctx, candidateURL), lastErr)
			}
			continue
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			lastErr = nil
			break
		}
		status := resp.StatusCode
		_ = resp.Body.Close()
		resp = nil
		lastErr = fmt.Errorf("download %s failed with HTTP %d (%s%s)", spec.ID, status, candidateURL, m.proxyRouteSuffix(ctx, candidateURL))
	}
	if lastErr != nil {
		if strings.Contains(lastErr.Error(), "download "+spec.ID) {
			return ToolState{}, lastErr
		}
		return ToolState{}, fmt.Errorf("download %s (%s%s): %w", spec.ID, usedURL, m.proxyRouteSuffix(ctx, usedURL), lastErr)
	}
	defer resp.Body.Close()

	archivePath := filepath.Join(stagingDir, "download.bin")
	outFile, err := os.OpenFile(archivePath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return ToolState{}, err
	}
	hasher := sha256.New()
	var downloaded int64
	buf := make([]byte, 32*1024)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			downloaded += int64(n)
			if downloaded > maxDownloadBytes {
				_ = outFile.Close()
				return ToolState{}, fmt.Errorf("%w: %s exceeded %d bytes", ErrDownloadTooLarge, spec.ID, maxDownloadBytes)
			}
			if _, writeErr := outFile.Write(buf[:n]); writeErr != nil {
				_ = outFile.Close()
				return ToolState{}, writeErr
			}
			_, _ = hasher.Write(buf[:n])
			report("downloading", downloaded, resp.ContentLength)
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			_ = outFile.Close()
			return ToolState{}, readErr
		}
	}
	if err := outFile.Close(); err != nil {
		return ToolState{}, err
	}

	// 2. Verify SHA-256 / SRI integrity (fail-closed when opts.requireIntegrity is set).
	report("verifying", downloaded, downloaded)
	actualSHA := hex.EncodeToString(hasher.Sum(nil))
	if err := verifyArchiveIntegrity(archivePath, actualSHA, asset.SHA256, asset.Integrity, opts.requireIntegrity); err != nil {
		return ToolState{}, err
	}

	// 3. Unpack into staging unpack directory.
	report("unpacking", downloaded, downloaded)
	unpackDir := filepath.Join(stagingDir, "unpacked")
	if err := os.MkdirAll(unpackDir, 0o755); err != nil {
		return ToolState{}, err
	}
	binaryName := asset.BinaryName
	if binaryName == "" {
		binaryName = spec.BinaryName
	}
	binaryName = platformBinaryName(binaryName)
	format := detectArchiveFormat(asset.Format, parsedURL.Path)
	rawAssetBase := filepath.Base(parsedURL.Path)
	lowerAssetPath := strings.ToLower(parsedURL.Path)
	switch format {
	case ArchiveZip, ArchiveVSIX:
		if err := unpackZip(archivePath, unpackDir); err != nil {
			return ToolState{}, err
		}
	case ArchiveTarGz:
		if err := unpackTarGz(archivePath, unpackDir); err != nil {
			return ToolState{}, err
		}
	case ArchiveTarXz:
		if err := unpackTarXz(archivePath, unpackDir); err != nil {
			return ToolState{}, err
		}
	case ArchiveGzip:
		dest := filepath.Join(unpackDir, binaryName)
		if err := unpackGzip(archivePath, dest); err != nil {
			return ToolState{}, err
		}
	default:
		destName := binaryName
		if strings.HasSuffix(lowerAssetPath, ".jar") || strings.HasSuffix(lowerAssetPath, ".phar") {
			if err := validateSegment(rawAssetBase); err != nil {
				return ToolState{}, fmt.Errorf("%w: %q", ErrUnsafeArchiveEntry, rawAssetBase)
			}
			if err := validateLauncherRelPath(rawAssetBase); err != nil {
				return ToolState{}, err
			}
			destName = rawAssetBase
		}
		dest := filepath.Join(unpackDir, destName)
		if err := os.Rename(archivePath, dest); err != nil {
			return ToolState{}, err
		}
		if _, err := chmodConfinedExecutable(unpackDir, dest); err != nil {
			return ToolState{}, err
		}
	}

	relBinary, err := m.resolveOrWrapUnpackedBinary(unpackDir, spec, binaryName, lowerAssetPath)
	if err != nil {
		return ToolState{}, err
	}
	unpackedBinPath := filepath.Join(unpackDir, filepath.FromSlash(relBinary))
	resolvedBinPath, err := chmodConfinedExecutable(unpackDir, unpackedBinPath)
	if err != nil {
		return ToolState{}, err
	}
	if err := validateManagedExecutableWithinDir(unpackDir, unpackedBinPath, runtime.GOOS); err != nil {
		return ToolState{}, err
	}
	binSHA, err := computeFileSHA256(resolvedBinPath)
	if err != nil {
		return ToolState{}, err
	}
	payloadManifest, err := computePayloadManifest(unpackDir, relBinary)
	if err != nil {
		return ToolState{}, err
	}

	// Re-check policy right before committing to disk.
	if ctx.Err() != nil {
		return ToolState{}, ctx.Err()
	}
	if opts.policyCheck != nil {
		if err := opts.policyCheck(); err != nil {
			return ToolState{}, err
		}
	}

	// 4. Atomically place version directory and update state.json via confined toolRoot.
	if opts.stageOnly {
		report("staging", downloaded, downloaded)
		return m.stageUnpacked(ctx, toolRoot, canonToolDir, stagingName, spec.ID, asset.Version, relBinary, actualSHA, binSHA, payloadManifest, opts)
	}
	report("activating", downloaded, downloaded)
	return m.activateUnpacked(ctx, toolRoot, canonToolDir, stagingName, spec.ID, asset.Version, relBinary, actualSHA, binSHA, payloadManifest, opts)
}

func (m *Manager) verifyPendingBinaryLocked(toolRoot *os.Root, canonToolDir string, spec ToolSpec, state ToolState) error {
	if state.PendingVersion == "" || validateSegment(state.PendingVersion) != nil {
		return ErrNoPendingVersion
	}
	exists, err := verifyToolSubdirSafe(toolRoot, canonToolDir, state.PendingVersion)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("%w: pending version directory %s missing", ErrNoPendingVersion, state.PendingVersion)
	}
	rel := state.PendingBinary
	if rel == "" {
		rel = platformBinaryName(spec.BinaryName)
	}
	if rel == "" {
		return fmt.Errorf("%w: pending binary unspecified", ErrNoPendingVersion)
	}
	verDir := filepath.Join(canonToolDir, state.PendingVersion)
	candidate, err := safeJoin(verDir, rel)
	if err != nil {
		return err
	}
	resolved, _, err := resolveConfinedTarget(verDir, candidate)
	if err != nil {
		return err
	}
	if err := validateManagedExecutableWithinDir(verDir, candidate, runtime.GOOS); err != nil {
		return err
	}
	if expBinSHA := strings.ToLower(strings.TrimSpace(state.PendingBinarySHA256)); expBinSHA != "" {
		gotBinSHA, hashErr := computeFileSHA256(resolved)
		if hashErr != nil {
			return hashErr
		}
		if gotBinSHA != expBinSHA {
			return fmt.Errorf("%w: staged binary %s tampered (got %s, want %s)", ErrChecksumMismatch, rel, gotBinSHA, expBinSHA)
		}
	} else {
		// Reject legacy or incomplete pending records that lack recorded integrity digests.
		return fmt.Errorf("%w: staged version %s missing PendingBinarySHA256 integrity record", ErrMissingChecksum, state.PendingVersion)
	}
	manifest := state.PendingPayloadManifest
	if len(manifest) == 0 && state.OwnedVersions != nil {
		manifest = state.OwnedVersions[state.PendingVersion].PayloadManifest
	}
	if len(manifest) == 0 {
		return fmt.Errorf("%w: staged version %s missing payload manifest integrity record", ErrMissingChecksum, state.PendingVersion)
	}
	if err := verifyPayloadManifest(verDir, manifest); err != nil {
		return err
	}
	return nil
}

func (m *Manager) writeStateViaRoot(toolRoot *os.Root, state ToolState) error {
	if m != nil && m.writeStateHook != nil {
		return m.writeStateHook(toolRoot, state)
	}
	return writeStateToToolRoot(toolRoot, state)
}

// verifyRecoveryCandidateLocked checks that ver inside canonToolDir is not
// rejected, exists safely inside toolRoot, passes executable validation, and
// passes payload manifest verification whenever an owned manifest is recorded.
func verifyRecoveryCandidateLocked(toolRoot *os.Root, canonToolDir string, state ToolState, ver, binRel string) bool {
	if ver == "" || validateSegment(ver) != nil {
		return false
	}
	if slices.Contains(state.RejectedVersions, ver) {
		return false
	}
	exists, err := verifyToolSubdirSafe(toolRoot, canonToolDir, ver)
	if err != nil || !exists {
		return false
	}
	verDir := filepath.Join(canonToolDir, ver)
	if binRel != "" {
		binPath, joinErr := safeJoin(verDir, binRel)
		if joinErr != nil || validateManagedExecutableWithinDir(verDir, binPath, runtime.GOOS) != nil {
			return false
		}
	}
	if meta, ok := state.OwnedVersions[ver]; ok && len(meta.PayloadManifest) > 0 {
		if verifyPayloadManifest(verDir, meta.PayloadManifest) != nil {
			return false
		}
	}
	return true
}

// preserveVerifiedBaseline ensures that a prior/legacy ActiveVersion (with no
// PendingVerificationVersion and no recorded LastKnownGoodVersion) is promoted
// into LastKnownGoodVersion before an upgrade overwrites ActiveVersion, provided
// it is not rejected and still passes executable + payload verification on disk.
func preserveVerifiedBaseline(toolRoot *os.Root, canonToolDir string, prev ToolState, next *ToolState) {
	if prev.ActiveVersion == "" || prev.PendingVerificationVersion != "" {
		return
	}
	// Never keep a previously rejected version as LastKnownGoodVersion.
	if next.LastKnownGoodVersion != "" && !slices.Contains(prev.RejectedVersions, next.LastKnownGoodVersion) && !slices.Contains(next.RejectedVersions, next.LastKnownGoodVersion) {
		return
	}
	if slices.Contains(prev.RejectedVersions, prev.ActiveVersion) || slices.Contains(next.RejectedVersions, prev.ActiveVersion) {
		next.LastKnownGoodVersion = ""
		next.LastKnownGoodBinary = ""
		next.LastKnownGoodSHA256 = ""
		next.LastKnownGoodBinarySHA256 = ""
		return
	}
	if !verifyRecoveryCandidateLocked(toolRoot, canonToolDir, prev, prev.ActiveVersion, prev.ActiveBinary) {
		return
	}
	next.LastKnownGoodVersion = prev.ActiveVersion
	next.LastKnownGoodBinary = prev.ActiveBinary
	next.LastKnownGoodSHA256 = prev.SHA256
	next.LastKnownGoodBinarySHA256 = prev.ActiveBinarySHA256
}

func (m *Manager) pendingBinaryPath(spec ToolSpec, state ToolState) string {
	if state.PendingVersion == "" || validateSegment(state.PendingVersion) != nil {
		return ""
	}
	toolsRoot, toolRoot, _, canonToolDir, err := openManagedToolDir(m.toolsDir, spec.ID, false)
	if err != nil {
		return ""
	}
	defer toolsRoot.Close()
	defer toolRoot.Close()
	if err := m.verifyPendingBinaryLocked(toolRoot, canonToolDir, spec, state); err != nil {
		return ""
	}
	rel := state.PendingBinary
	if rel == "" {
		rel = platformBinaryName(spec.BinaryName)
	}
	candidate, err := safeJoin(filepath.Join(canonToolDir, state.PendingVersion), rel)
	if err != nil {
		return ""
	}
	return candidate
}

func (m *Manager) stageUnpacked(ctx context.Context, toolRoot *os.Root, canonToolDir, stagingName, toolID, version, relBinary, actualSHA, binSHA string, payloadManifest map[string]string, opts installOptions) (ToolState, error) {
	coord := getToolCoord(m.toolsDir, toolID)
	coord.ioMu.Lock()
	defer coord.ioMu.Unlock()

	// P2-2: Evaluate external policyCheck WITHOUT holding m.mu so callbacks can
	// safely call m.State() or m.Resolve() without self-deadlocking!
	if ctx != nil && ctx.Err() != nil {
		return ToolState{}, ctx.Err()
	}
	if opts.policyCheck != nil {
		if err := opts.policyCheck(); err != nil {
			return ToolState{}, err
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if ctx != nil && ctx.Err() != nil {
		return ToolState{}, ctx.Err()
	}

	prevState, err := readStateFromToolRoot(toolRoot, toolID)
	if err != nil {
		return ToolState{}, err
	}
	if prevState.ActiveVersion == version {
		// Already active at this exact version; nothing to stage.
		return prevState, nil
	}
	if pin := strings.TrimSpace(prevState.PinnedVersion); pin != "" && pin != version {
		return ToolState{}, fmt.Errorf("%w: tool %s is pinned to %s (refusing stage %s)", ErrVersionPinned, toolID, pin, version)
	}
	if pin := strings.TrimSpace(opts.pinnedVersion); pin != "" && pin != version {
		return ToolState{}, fmt.Errorf("%w: tool %s is pinned to %s (refusing stage %s)", ErrVersionPinned, toolID, pin, version)
	}
	if opts.enforceRejected && slices.Contains(prevState.RejectedVersions, version) {
		return ToolState{}, fmt.Errorf("%w: tool %s version %s is rejected", ErrVersionRejected, toolID, version)
	}
	if opts.requireNewerThan != "" && compareVersion(version, opts.requireNewerThan) <= 0 {
		return ToolState{}, fmt.Errorf("%w: installed version %q is not newer than %q", ErrDowngradeRejected, version, opts.requireNewerThan)
	}
	if prevState.ActiveVersion != "" && opts.requireNewerThan != "" && compareVersion(version, prevState.ActiveVersion) <= 0 {
		return ToolState{}, fmt.Errorf("%w: installed version %q is not newer than active %q", ErrDowngradeRejected, version, prevState.ActiveVersion)
	}

	canonToolsDir := filepath.Dir(canonToolDir)
	exists, err := verifyToolSubdirSafe(toolRoot, canonToolDir, version)
	if err != nil {
		return ToolState{}, err
	}
	unpackRel := filepath.Join(stagingName, "unpacked")
	if err := writeOwnedDirMarker(filepath.Join(canonToolDir, unpackRel), canonToolsDir, toolID, version); err != nil {
		return ToolState{}, err
	}
	backupRel := filepath.Join(stagingName, "pending-backup")
	if exists {
		if !isVersionOwned(toolRoot, canonToolDir, canonToolsDir, prevState, toolID, version) {
			return ToolState{}, fmt.Errorf("%w: %s/%s", ErrUnownedVersionDirConflict, toolID, version)
		}
		if coord.isVersionInUse(version) {
			return ToolState{}, fmt.Errorf("%w: version %s is currently in use", ErrToolInUse, version)
		}
		if err := toolRoot.Rename(version, backupRel); err != nil {
			return ToolState{}, err
		}
		if err := toolRoot.Rename(unpackRel, version); err != nil {
			_ = toolRoot.Rename(backupRel, version)
			return ToolState{}, err
		}
	} else {
		if err := toolRoot.Rename(unpackRel, version); err != nil {
			return ToolState{}, err
		}
	}

	nextState := prevState
	nextState.ToolID = toolID
	nextState.PendingVersion = version
	nextState.PendingBinary = relBinary
	nextState.PendingSHA256 = actualSHA
	nextState.PendingBinarySHA256 = binSHA
	nextState.PendingPayloadManifest = payloadManifest
	if nextState.OwnedVersions == nil {
		nextState.OwnedVersions = make(map[string]OwnedVersionMeta)
	}
	nextState.OwnedVersions[version] = OwnedVersionMeta{
		InstalledAt:     m.now().UTC(),
		Binary:          relBinary,
		BinarySHA256:    binSHA,
		PayloadManifest: payloadManifest,
	}
	if err := m.writeStateViaRoot(toolRoot, nextState); err != nil {
		// Roll back directory placement on state.json write failure so retry succeeds cleanly.
		_ = toolRoot.RemoveAll(version)
		if exists {
			_ = toolRoot.Rename(backupRel, version)
		}
		return ToolState{}, err
	}
	m.stateVersion.Add(1)
	if pruned := safePruneOldVersions(toolRoot, canonToolDir, nextState, coord.isVersionInUse); len(pruned) > 0 {
		for _, p := range pruned {
			delete(nextState.OwnedVersions, p)
		}
		_ = m.writeStateViaRoot(toolRoot, nextState)
	}
	return nextState, nil
}

func (m *Manager) activateUnpacked(ctx context.Context, toolRoot *os.Root, canonToolDir, stagingName, toolID, version, relBinary, actualSHA, binSHA string, payloadManifest map[string]string, opts installOptions) (ToolState, error) {
	coord := getToolCoord(m.toolsDir, toolID)
	coord.ioMu.Lock()
	defer coord.ioMu.Unlock()

	// P2-2: Evaluate external policyCheck WITHOUT holding m.mu so callbacks can
	// safely call m.State() or m.Resolve() without self-deadlocking!
	if ctx != nil && ctx.Err() != nil {
		return ToolState{}, ctx.Err()
	}
	if opts.policyCheck != nil {
		if err := opts.policyCheck(); err != nil {
			return ToolState{}, err
		}
	}

	m.mu.Lock()
	muHeld := true
	unlockM := func() {
		if muHeld {
			muHeld = false
			m.mu.Unlock()
		}
	}
	lockM := func() {
		if !muHeld {
			m.mu.Lock()
			muHeld = true
		}
	}
	defer unlockM()
	if ctx != nil && ctx.Err() != nil {
		return ToolState{}, ctx.Err()
	}

	prevState, err := readStateFromToolRoot(toolRoot, toolID)
	if err != nil {
		return ToolState{}, err
	}
	if pin := strings.TrimSpace(prevState.PinnedVersion); pin != "" && pin != version {
		return ToolState{}, fmt.Errorf("%w: tool %s is pinned to %s (refusing activate %s)", ErrVersionPinned, toolID, pin, version)
	}
	if pin := strings.TrimSpace(opts.pinnedVersion); pin != "" && pin != version {
		return ToolState{}, fmt.Errorf("%w: tool %s is pinned to %s (refusing activate %s)", ErrVersionPinned, toolID, pin, version)
	}
	if opts.enforceRejected && slices.Contains(prevState.RejectedVersions, version) {
		return ToolState{}, fmt.Errorf("%w: tool %s version %s is rejected", ErrVersionRejected, toolID, version)
	}
	if opts.requireNewerThan != "" && compareVersion(version, opts.requireNewerThan) <= 0 {
		return ToolState{}, fmt.Errorf("%w: installed version %q is not newer than %q", ErrDowngradeRejected, version, opts.requireNewerThan)
	}
	if prevState.ActiveVersion != "" && opts.requireNewerThan != "" && compareVersion(version, prevState.ActiveVersion) <= 0 {
		return ToolState{}, fmt.Errorf("%w: installed version %q is not newer than active %q", ErrDowngradeRejected, version, prevState.ActiveVersion)
	}

	canonToolsDir := filepath.Dir(canonToolDir)
	exists, err := verifyToolSubdirSafe(toolRoot, canonToolDir, version)
	if err != nil {
		return ToolState{}, err
	}
	unpackRel := filepath.Join(stagingName, "unpacked")
	if err := writeOwnedDirMarker(filepath.Join(canonToolDir, unpackRel), canonToolsDir, toolID, version); err != nil {
		return ToolState{}, err
	}
	// P1-2: Prepare baseline metadata (which may hash the previous active
	// payload on disk) BEFORE the final cancellation/policy/occupancy checks
	// so ZERO slow disk I/O sits between final confirmation and committing active!
	nextState := prevState
	nextState.ToolID = toolID
	if prevState.ActiveVersion != "" && prevState.ActiveVersion != version {
		if opts.markPendingVer {
			preserveVerifiedBaseline(toolRoot, canonToolDir, prevState, &nextState)
			nextState.PendingVerificationVersion = version
		}
		nextState.PreviousVersion = prevState.ActiveVersion
		nextState.PreviousBinary = prevState.ActiveBinary
		nextState.PreviousSHA256 = prevState.SHA256
		nextState.PreviousBinarySHA256 = prevState.ActiveBinarySHA256
	} else if opts.markPendingVer || (prevState.ActiveVersion == "" && len(prevState.RejectedVersions) > 0) {
		// P2-6: Fresh install after prior quarantine (or explicit markPendingVer)
		// must also track PendingVerificationVersion so a failing first launch of
		// the newly installed version is quarantined properly.
		nextState.PendingVerificationVersion = version
	}
	if ctx != nil && ctx.Err() != nil {
		return ToolState{}, ctx.Err()
	}
	if opts.policyCheck != nil {
		unlockM()
		err := opts.policyCheck()
		lockM()
		if err != nil {
			return ToolState{}, err
		}
	}
	if ctx != nil && ctx.Err() != nil {
		return ToolState{}, ctx.Err()
	}

	backupRel := filepath.Join(stagingName, "prev-backup")
	if exists {
		if !isVersionOwned(toolRoot, canonToolDir, canonToolsDir, prevState, toolID, version) {
			return ToolState{}, fmt.Errorf("%w: %s/%s", ErrUnownedVersionDirConflict, toolID, version)
		}
		if coord.isVersionInUse(version) && prevState.ActiveVersion != version {
			return ToolState{}, fmt.Errorf("%w: version %s is currently in use", ErrToolInUse, version)
		}
		if err := toolRoot.Rename(version, backupRel); err != nil {
			return ToolState{}, err
		}
		if err := toolRoot.Rename(unpackRel, version); err != nil {
			_ = toolRoot.Rename(backupRel, version)
			return ToolState{}, err
		}
	} else {
		if err := toolRoot.Rename(unpackRel, version); err != nil {
			return ToolState{}, err
		}
	}

	nextState.ActiveVersion = version
	nextState.ActiveBinary = relBinary
	nextState.SHA256 = actualSHA
	nextState.ActiveBinarySHA256 = binSHA
	nextState.PendingVersion = ""
	nextState.PendingBinary = ""
	nextState.PendingSHA256 = ""
	nextState.PendingBinarySHA256 = ""
	nextState.PendingPayloadManifest = nil
	nextState.InstalledAt = m.now().UTC()
	if nextState.OwnedVersions == nil {
		nextState.OwnedVersions = make(map[string]OwnedVersionMeta)
	}
	nextState.OwnedVersions[version] = OwnedVersionMeta{
		InstalledAt:     nextState.InstalledAt,
		Binary:          relBinary,
		BinarySHA256:    binSHA,
		PayloadManifest: payloadManifest,
	}
	if nextState.LatestAvailableVersion == version {
		nextState.LatestAvailableDownload = nil
	}

	// P1-B & P1-C: Prepare & fsync .state-*.tmp BEFORE the commit critical
	// section (and serialize the atomic os.Rename under flight.mu when inside
	// SyncTool!), rolling back directory placement on any abort/failure!
	rollbackDir := func() {
		_ = toolRoot.RemoveAll(version)
		if exists {
			_ = toolRoot.Rename(backupRel, version)
		}
	}
	var commitErr error
	if m.writeStateHook == nil {
		prepared, prepErr := prepareStateFileToToolRoot(toolRoot, nextState)
		if prepErr != nil {
			rollbackDir()
			return ToolState{}, prepErr
		}
		defer prepared.Cleanup()
		if flight := syncFlightFromContext(ctx); flight != nil {
			act := SyncInstalled
			if prevState.ActiveVersion != "" {
				act = SyncUpgraded
			}
			// P2-2: Release m.mu across commitWithAuthorizedWaiter (which invokes
			// external waiter policy callbacks); coord.ioMu still serializes all writers!
			unlockM()
			commitErr = flight.commitWithAuthorizedWaiter(func() error {
				if coord.hasAnyInUse() {
					return fmt.Errorf("%w: %s has active sessions in another window or manager", ErrToolInUse, toolID)
				}
				return nil
			}, prepared.Commit, act, nextState)
			lockM()
		} else {
			if ctx != nil && ctx.Err() != nil {
				commitErr = ctx.Err()
			} else if opts.policyCheck != nil {
				unlockM()
				commitErr = opts.policyCheck()
				lockM()
			}
			if commitErr == nil && ctx != nil && ctx.Err() != nil {
				commitErr = ctx.Err()
			}
			if commitErr == nil {
				commitErr = prepared.Commit()
			}
		}
	} else {
		commitErr = m.writeStateViaRoot(toolRoot, nextState)
	}
	if commitErr != nil {
		rollbackDir()
		return ToolState{}, commitErr
	}
	m.stateVersion.Add(1)
	// P1-1: Mutate ONLY a private clone during post-commit pruning so no
	// published commitState or returned snapshot shares OwnedVersions!
	finalState := cloneToolState(nextState)
	if pruned := safePruneOldVersions(toolRoot, canonToolDir, finalState, coord.isVersionInUse); len(pruned) > 0 {
		for _, p := range pruned {
			delete(finalState.OwnedVersions, p)
		}
		_ = m.writeStateViaRoot(toolRoot, finalState)
	}
	return cloneToolState(finalState), nil
}

// ActivatePending atomically promotes a staged PendingVersion into ActiveVersion
// (shifting ActiveVersion to PreviousVersion for rollback) without rewriting
// version directories on disk, making activation safe across all platforms
// including Windows.
func (m *Manager) ActivatePending(toolID string) (ToolState, error) {
	return m.ActivatePendingWithPolicy(toolID, nil)
}

// ActivatePendingWithPolicy atomically promotes a staged PendingVersion into
// ActiveVersion while re-verifying inside the shared coord.ioMu lock that:
//   - No Manager sharing this managed directory currently holds an active version ref;
//   - policyCheck (if provided) still authorizes promotion;
//   - Tool is not pinned to a different version and is not downgrading;
//   - Staged binary and full runtime payload manifest pass integrity checks.
func (m *Manager) ActivatePendingWithPolicy(toolID string, policyCheck func() error) (ToolState, error) {
	if policyCheck == nil {
		return m.ActivatePendingWithVersionPolicyContext(context.Background(), toolID, nil)
	}
	return m.ActivatePendingWithVersionPolicyContext(context.Background(), toolID, func(string) error {
		return policyCheck()
	})
}

// ActivatePendingWithContext promotes a staged PendingVersion into ActiveVersion
// while verifying ctx.Err() == nil both before verification and immediately
// before writing state.json to disk (P1-03).
func (m *Manager) ActivatePendingWithContext(ctx context.Context, toolID string, policyCheck func() error) (ToolState, error) {
	if policyCheck == nil {
		return m.ActivatePendingWithVersionPolicyContext(ctx, toolID, nil)
	}
	return m.ActivatePendingWithVersionPolicyContext(ctx, toolID, func(string) error {
		return policyCheck()
	})
}

// ActivatePendingWithVersionPolicy atomically promotes a staged PendingVersion
// into ActiveVersion, verifying policyCheck against the exact candidate
// PendingVersion read under coord.ioMu both before integrity verification and
// once more immediately before committing the updated state file.
func (m *Manager) ActivatePendingWithVersionPolicy(toolID string, policyCheck func(pendingVersion string) error) (ToolState, error) {
	return m.ActivatePendingWithVersionPolicyContext(context.Background(), toolID, policyCheck)
}

// ActivatePendingWithVersionPolicyContext behaves like ActivatePendingWithVersionPolicy
// and additionally verifies ctx.Err() == nil right before committing active state to disk (P1-03).
func (m *Manager) ActivatePendingWithVersionPolicyContext(ctx context.Context, toolID string, policyCheck func(pendingVersion string) error) (ToolState, error) {
	if ctx != nil && ctx.Err() != nil {
		return ToolState{}, ctx.Err()
	}
	coord := getToolCoord(m.toolsDir, toolID)
	coord.ioMu.Lock()
	defer coord.ioMu.Unlock()
	m.mu.Lock()
	muHeld := true
	unlockM := func() {
		if muHeld {
			muHeld = false
			m.mu.Unlock()
		}
	}
	lockM := func() {
		if !muHeld {
			m.mu.Lock()
			muHeld = true
		}
	}
	defer unlockM()
	if ctx != nil && ctx.Err() != nil {
		return ToolState{}, ctx.Err()
	}

	if coord.hasAnyInUse() {
		return ToolState{}, fmt.Errorf("%w: %s has active sessions in another window or manager", ErrToolInUse, toolID)
	}

	toolsRoot, toolRoot, _, canonToolDir, err := openManagedToolDir(m.toolsDir, toolID, false)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ToolState{}, ErrNoPendingVersion
		}
		return ToolState{}, err
	}
	defer toolsRoot.Close()
	defer toolRoot.Close()

	state, err := readStateFromToolRoot(toolRoot, toolID)
	if err != nil {
		return ToolState{}, err
	}
	if state.PendingVersion == "" || validateSegment(state.PendingVersion) != nil {
		return ToolState{}, ErrNoPendingVersion
	}
	if slices.Contains(state.RejectedVersions, state.PendingVersion) {
		return ToolState{}, fmt.Errorf("%w: pending version %s of %s was previously rejected", ErrVersionRejected, state.PendingVersion, toolID)
	}
	if pin := strings.TrimSpace(state.PinnedVersion); pin != "" && state.PendingVersion != pin {
		return ToolState{}, fmt.Errorf("%w: tool %s is pinned to %s (refusing pending %s)", ErrVersionPinned, toolID, pin, state.PendingVersion)
	}
	if state.ActiveVersion != "" && compareVersion(state.PendingVersion, state.ActiveVersion) <= 0 {
		return ToolState{}, fmt.Errorf("%w: pending %s is not newer than active %s", ErrDowngradeRejected, state.PendingVersion, state.ActiveVersion)
	}
	if policyCheck != nil {
		// P2-2: Release m.mu across external policyCheck so callbacks can safely
		// call m.State() or m.Resolve() without deadlocking!
		pendingVer := state.PendingVersion
		unlockM()
		pErr := policyCheck(pendingVer)
		lockM()
		if pErr != nil {
			return ToolState{}, pErr
		}
		if ctx != nil && ctx.Err() != nil {
			return ToolState{}, ctx.Err()
		}
		if coord.hasAnyInUse() {
			return ToolState{}, fmt.Errorf("%w: %s has active sessions in another window or manager", ErrToolInUse, toolID)
		}
	}
	spec, _ := LookupSpec(toolID)
	if err := m.verifyPendingBinaryLocked(toolRoot, canonToolDir, spec, state); err != nil {
		// Clean up damaged staged dir ONLY if explicitly owned by NativeIDEA and not in use,
		// while preserving ActiveVersion and unowned directories intact.
		if isVersionOwnedByState(state, state.PendingVersion) && !coord.isVersionInUse(state.PendingVersion) {
			if exists, subErr := verifyToolSubdirSafe(toolRoot, canonToolDir, state.PendingVersion); subErr == nil && exists {
				_ = toolRoot.RemoveAll(state.PendingVersion)
			}
			delete(state.OwnedVersions, state.PendingVersion)
		}
		cleaned := state
		cleaned.PendingVersion = ""
		cleaned.PendingBinary = ""
		cleaned.PendingSHA256 = ""
		cleaned.PendingBinarySHA256 = ""
		cleaned.PendingPayloadManifest = nil
		_ = writeStateToToolRoot(toolRoot, cleaned)
		return ToolState{}, err
	}

	// P1-2, P1-B, P1-C: Prepare ALL slow work (preserveVerifiedBaseline disk
	// hashing, timestamping, JSON marshaling, creating & fsyncing .state-*.tmp)
	// BEFORE the final commit critical section so ONLY the fast atomic os.Rename
	// runs inside the critical section!
	next := state
	if state.ActiveVersion != "" && state.ActiveVersion != state.PendingVersion {
		preserveVerifiedBaseline(toolRoot, canonToolDir, state, &next)
		next.PreviousVersion = state.ActiveVersion
		next.PreviousBinary = state.ActiveBinary
		next.PreviousSHA256 = state.SHA256
		next.PreviousBinarySHA256 = state.ActiveBinarySHA256
		next.PendingVerificationVersion = state.PendingVersion
	}
	next.ActiveVersion = state.PendingVersion
	next.ActiveBinary = state.PendingBinary
	next.SHA256 = state.PendingSHA256
	next.ActiveBinarySHA256 = state.PendingBinarySHA256
	next.PendingVersion = ""
	next.PendingBinary = ""
	next.PendingSHA256 = ""
	next.PendingBinarySHA256 = ""
	next.PendingPayloadManifest = nil
	next.InstalledAt = m.now().UTC()
	if next.LatestAvailableVersion == next.ActiveVersion {
		next.LatestAvailableDownload = nil
	}

	prepared, err := prepareStateFileToToolRoot(toolRoot, next)
	if err != nil {
		return ToolState{}, err
	}
	defer prepared.Cleanup()

	if flight := syncFlightFromContext(ctx); flight != nil {
		// P1-B, P1-C, P2-2: Release m.mu across commitWithAuthorizedWaiter (which
		// invokes external waiter policies) while coord.ioMu serializes writers,
		// and serialize waiter departure & (waiterID, memberGen)-bound policy
		// authorization with the atomic os.Rename under flight.mu!
		unlockM()
		commitErr := flight.commitWithAuthorizedWaiter(func() error {
			if coord.hasAnyInUse() {
				return fmt.Errorf("%w: %s has active sessions in another window or manager", ErrToolInUse, toolID)
			}
			return nil
		}, prepared.Commit, SyncUpgraded, next)
		lockM()
		if commitErr != nil {
			return ToolState{}, commitErr
		}
	} else {
		// Standalone caller (outside SyncTool): run final ctx/occupancy/policy
		// checks right before the fast atomic os.Rename (releasing m.mu across
		// external policyCheck and re-checking ctx + occupancy immediately before rename!).
		if ctx != nil && ctx.Err() != nil {
			return ToolState{}, ctx.Err()
		}
		if coord.hasAnyInUse() {
			return ToolState{}, fmt.Errorf("%w: %s has active sessions in another window or manager", ErrToolInUse, toolID)
		}
		if policyCheck != nil {
			pendingVer := state.PendingVersion
			unlockM()
			pErr := policyCheck(pendingVer)
			lockM()
			if pErr != nil {
				return ToolState{}, pErr
			}
		}
		if ctx != nil && ctx.Err() != nil {
			return ToolState{}, ctx.Err()
		}
		if coord.hasAnyInUse() {
			return ToolState{}, fmt.Errorf("%w: %s has active sessions in another window or manager", ErrToolInUse, toolID)
		}
		if err := prepared.Commit(); err != nil {
			return ToolState{}, err
		}
	}
	m.stateVersion.Add(1)
	// P1-1: Clone before pruning so published flight.commitState and returned
	// state NEVER share the OwnedVersions map with post-commit pruning!
	finalState := cloneToolState(next)
	if pruned := safePruneOldVersions(toolRoot, canonToolDir, finalState, coord.isVersionInUse); len(pruned) > 0 {
		for _, p := range pruned {
			delete(finalState.OwnedVersions, p)
		}
		_ = writeStateToToolRoot(toolRoot, finalState)
	}
	return cloneToolState(finalState), nil
}

// HasPendingActivation reports whether toolID currently has a staged version
// waiting for safe activation.
func (m *Manager) HasPendingActivation(toolID string) bool {
	if m == nil || strings.TrimSpace(toolID) == "" {
		return false
	}
	state, err := m.State(toolID)
	return err == nil && state.PendingVersion != "" && state.PendingVersion != state.ActiveVersion
}

// PendingToolIDs returns all managed tool IDs that currently have a staged
// PendingVersion waiting to be activated.
func (m *Manager) PendingToolIDs() []string {
	if m == nil || m.toolsDir == "" || !filepath.IsAbs(m.toolsDir) {
		return nil
	}
	toolsRoot, _, err := openManagedToolsRoot(m.toolsDir, false)
	if err != nil {
		return nil
	}
	defer toolsRoot.Close()
	dirFile, err := toolsRoot.Open(".")
	if err != nil {
		return nil
	}
	entries, err := dirFile.ReadDir(-1)
	_ = dirFile.Close()
	if err != nil {
		return nil
	}
	var ids []string
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		state, err := m.State(entry.Name())
		if err == nil && state.PendingVersion != "" && state.PendingVersion != state.ActiveVersion {
			ids = append(ids, entry.Name())
		}
	}
	return ids
}

// SetPinnedVersion records or clears a version pin in state.json for toolID.
func (m *Manager) SetPinnedVersion(toolID, version string) (ToolState, error) {
	version = strings.TrimSpace(version)
	if version != "" {
		if err := validateSegment(version); err != nil {
			return ToolState{}, fmt.Errorf("%w: %q", ErrInvalidVersion, version)
		}
	}
	coord := getToolCoord(m.toolsDir, toolID)
	coord.ioMu.Lock()
	defer coord.ioMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	state, err := m.readStateLocked(toolID)
	if err != nil {
		return ToolState{}, err
	}
	state.ToolID = toolID
	state.PinnedVersion = version
	if err := m.writeStateLocked(state); err != nil {
		return ToolState{}, err
	}
	return state, nil
}

// ConfirmVersionHealthy clears PendingVerificationVersion and persists
// LastKnownGoodVersion once version has successfully started and completed
// protocol initialization, ensuring pruning never removes the last healthy
// version across consecutive upgrades or Manager restarts.
func (m *Manager) ConfirmVersionHealthy(toolID, version string) {
	if m == nil || strings.TrimSpace(toolID) == "" || strings.TrimSpace(version) == "" {
		return
	}
	coord := getToolCoord(m.toolsDir, toolID)
	coord.ioMu.Lock()
	defer coord.ioMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	state, err := m.readStateLocked(toolID)
	if err != nil || state.ActiveVersion == "" || state.ActiveVersion != version {
		return
	}
	changed := false
	if state.PendingVerificationVersion == version {
		state.PendingVerificationVersion = ""
		changed = true
	}
	if state.LastKnownGoodVersion != version || state.LastKnownGoodBinary != state.ActiveBinary {
		state.LastKnownGoodVersion = state.ActiveVersion
		state.LastKnownGoodBinary = state.ActiveBinary
		state.LastKnownGoodSHA256 = state.SHA256
		state.LastKnownGoodBinarySHA256 = state.ActiveBinarySHA256
		changed = true
	}
	if changed {
		_ = m.writeStateLocked(state)
	}
}

// ReportVersionStartFailure automatically rolls back an unverified newly
// promoted version to LastKnownGoodVersion (falling back to PreviousVersion
// when no LastKnownGoodVersion was recorded) and suppresses the broken version
// in RejectedVersions.
func (m *Manager) ReportVersionStartFailure(toolID, version string) (ToolState, bool, error) {
	if m == nil || strings.TrimSpace(toolID) == "" {
		return ToolState{}, false, nil
	}
	coord := getToolCoord(m.toolsDir, toolID)
	coord.ioMu.Lock()
	defer coord.ioMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()

	toolsRoot, toolRoot, _, canonToolDir, err := openManagedToolDir(m.toolsDir, toolID, false)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ToolState{}, false, nil
		}
		return ToolState{}, false, err
	}
	defer toolsRoot.Close()
	defer toolRoot.Close()

	state, err := readStateFromToolRoot(toolRoot, toolID)
	if err != nil {
		return ToolState{}, false, err
	}
	if state.ActiveVersion == "" || state.PendingVerificationVersion == "" {
		return state, false, nil
	}
	if version != "" && state.ActiveVersion != version {
		return state, false, nil
	}
	if state.ActiveVersion != state.PendingVerificationVersion {
		return state, false, nil
	}

	failedVer := state.ActiveVersion
	// Mark failedVer rejected before selecting a recovery candidate so neither
	// failedVer nor any previously rejected version can ever be revived.
	rejected := appendRejectedVersion(state.RejectedVersions, failedVer)
	checkState := state
	checkState.RejectedVersions = rejected

	// Prefer non-rejected verified LastKnownGoodVersion over PreviousVersion.
	type rollbackCand struct {
		ver    string
		bin    string
		sha    string
		binSHA string
	}
	var candidates []rollbackCand
	if state.LastKnownGoodVersion != "" && state.LastKnownGoodVersion != failedVer {
		candidates = append(candidates, rollbackCand{
			ver:    state.LastKnownGoodVersion,
			bin:    state.LastKnownGoodBinary,
			sha:    state.LastKnownGoodSHA256,
			binSHA: state.LastKnownGoodBinarySHA256,
		})
	}
	if state.PreviousVersion != "" && state.PreviousVersion != failedVer && state.PreviousVersion != state.LastKnownGoodVersion {
		candidates = append(candidates, rollbackCand{
			ver:    state.PreviousVersion,
			bin:    state.PreviousBinary,
			sha:    state.PreviousSHA256,
			binSHA: state.PreviousBinarySHA256,
		})
	}

	var chosen *rollbackCand
	for i := range candidates {
		c := &candidates[i]
		if !verifyRecoveryCandidateLocked(toolRoot, canonToolDir, checkState, c.ver, c.bin) {
			continue
		}
		chosen = c
		break
	}
	if chosen == nil {
		// P1-08 & P2-6: When no non-rejected healthy rollback candidate exists,
		// quarantine/deactivate the broken version instead of leaving
		// ActiveVersion == PendingVerificationVersion == Rejected, propagating
		// any state persistence error so memory and disk never diverge.
		prevStateSnapshot := state
		state.ActiveVersion = ""
		state.ActiveBinary = ""
		state.SHA256 = ""
		state.ActiveBinarySHA256 = ""
		state.PendingVerificationVersion = ""
		state.RejectedVersions = rejected
		if slices.Contains(state.RejectedVersions, state.LastKnownGoodVersion) {
			state.LastKnownGoodVersion = ""
			state.LastKnownGoodBinary = ""
			state.LastKnownGoodSHA256 = ""
			state.LastKnownGoodBinarySHA256 = ""
		}
		if writeErr := writeStateToToolRoot(toolRoot, state); writeErr != nil {
			return prevStateSnapshot, false, fmt.Errorf("persist quarantined state for %s: %w", toolID, writeErr)
		}
		m.stateVersion.Add(1)
		return state, false, fmt.Errorf("%w: no non-rejected healthy rollback candidate for %s", ErrNoPreviousVersion, toolID)
	}

	state.PreviousVersion = failedVer
	state.PreviousBinary = state.ActiveBinary
	state.PreviousSHA256 = state.SHA256
	state.PreviousBinarySHA256 = state.ActiveBinarySHA256
	state.ActiveVersion = chosen.ver
	state.ActiveBinary = chosen.bin
	state.SHA256 = chosen.sha
	state.ActiveBinarySHA256 = chosen.binSHA
	state.PendingVersion = ""
	state.PendingBinary = ""
	state.PendingSHA256 = ""
	state.PendingBinarySHA256 = ""
	state.PendingPayloadManifest = nil
	state.PendingVerificationVersion = ""
	state.RejectedVersions = rejected
	if slices.Contains(state.RejectedVersions, state.LastKnownGoodVersion) {
		state.LastKnownGoodVersion = chosen.ver
		state.LastKnownGoodBinary = chosen.bin
		state.LastKnownGoodSHA256 = chosen.sha
		state.LastKnownGoodBinarySHA256 = chosen.binSHA
	}

	if err := writeStateToToolRoot(toolRoot, state); err != nil {
		return state, false, err
	}
	m.stateVersion.Add(1)
	return state, true, nil
}

func hasConfiguredReleaseSource(spec ToolSpec) bool {
	return spec.EclipseJDTLS ||
		spec.HashiCorpProduct != "" ||
		spec.ZigDownloadIndex ||
		spec.OpenVSXExtension != "" ||
		spec.GitHubRepo != "" ||
		spec.MavenCoordinate != ""
}

func hasConfiguredPackageCheckChannel(spec ToolSpec) bool {
	if spec.PackageInstall == nil {
		return false
	}
	return len(spec.PackageInstall.NPMPackages) > 0 ||
		len(spec.PackageInstall.PipPackages) > 0 ||
		strings.TrimSpace(spec.PackageInstall.GoPackage) != ""
}

// CanInstall reports whether spec has a configured upstream release source
// or isolated package-manager installer (or a custom test ReleaseProvider).
func (m *Manager) CanInstall(spec ToolSpec) bool {
	if m != nil && m.customProvider {
		return true
	}
	return hasConfiguredReleaseSource(spec) || spec.PackageInstall != nil
}

// CanCheckUpdates reports whether spec has an upstream release source or
// package registry channel capable of checking for newer versions.
func (m *Manager) CanCheckUpdates(spec ToolSpec) bool {
	if m != nil && m.customProvider {
		return true
	}
	return hasConfiguredReleaseSource(spec) || hasConfiguredPackageCheckChannel(spec)
}

// InstallLatest queries the configured ReleaseProvider and installs the latest release,
// or uses an isolated package-manager install (with active proxy env vars) for tools
// that do not publish standalone platform binaries on upstream release feeds.
func (m *Manager) InstallLatest(ctx context.Context, spec ToolSpec, progress func(InstallProgress)) (ToolState, error) {
	return m.installOrStageLatest(ctx, spec, installOptions{stageOnly: false}, "", progress)
}

// StageLatest queries the configured ReleaseProvider (or isolated package-manager
// installer) and stages the latest release as PendingVersion without disrupting
// the currently active version.
func (m *Manager) StageLatest(ctx context.Context, spec ToolSpec, progress func(InstallProgress)) (ToolState, error) {
	return m.installOrStageLatest(ctx, spec, installOptions{stageOnly: true}, "", progress)
}

// shouldUsePackageInstaller reports whether spec should install via
// installFromPackage (with verified npm/PyPI/Go integrity) instead of direct
// binary archive extraction. Standard registry providers (NPMRegistryProvider,
// PyPIReleaseProvider, GoProxyReleaseProvider, CompositeReleaseProvider) route
// package-preferred tools through installFromPackage even when injected via
// WithReleaseProvider.
func (m *Manager) shouldUsePackageInstaller(spec ToolSpec) bool {
	if spec.PackageInstall == nil {
		return false
	}
	if !spec.PackageInstall.PreferPackage && hasConfiguredReleaseSource(spec) {
		return false
	}
	if !m.customProvider {
		return true
	}
	switch m.provider.(type) {
	case *NPMRegistryProvider, *PyPIReleaseProvider, *GoProxyReleaseProvider, *CompositeReleaseProvider:
		return true
	default:
		return false
	}
}

// installCandidate dispatches a single resolved ReleaseInfo strictly to the
// installer matching info.Source (NPM -> npm installer, PyPI -> Python/uv/pip
// installer, GoProxy -> go install, Archive -> direct archive/file installer).
func (m *Manager) installCandidate(ctx context.Context, spec ToolSpec, info ReleaseInfo, opts installOptions, targetVersion string, progress func(InstallProgress)) (ToolState, error) {
	candVer := sanitizeInstalledVersion(info.Version)
	if candVer == "" && info.Asset != nil {
		candVer = sanitizeInstalledVersion(info.Asset.Version)
	}
	if candVer != "" {
		if err := validateCandidateForOptions(spec, candVer, info.Prerelease, opts); err != nil {
			return ToolState{}, err
		}
	}

	candCopy := info
	candOpts := opts
	candOpts.candidate = &candCopy
	tv := candVer
	if tv == "" {
		tv = targetVersion
	}

	switch info.Source {
	case ReleaseSourceNPM, ReleaseSourcePyPI, ReleaseSourceGoProxy:
		if spec.PackageInstall == nil {
			return ToolState{}, fmt.Errorf("%w: %s has no package installer for source %s", ErrNoReleaseProvider, spec.ID, info.Source)
		}
		return m.installFromPackage(ctx, spec, candOpts, tv, progress)
	default:
		if info.Asset == nil {
			if !m.customProvider && spec.PackageInstall != nil {
				return m.installFromPackage(ctx, spec, opts, tv, progress)
			}
			return ToolState{}, fmt.Errorf("release %s for %s has no downloadable asset", info.Version, spec.ID)
		}
		asset := *info.Asset
		if asset.Version == "" {
			asset.Version = info.Version
		}
		return m.installOrStage(ctx, spec, asset, candOpts, progress)
	}
}

func (m *Manager) installOrStageLatest(ctx context.Context, spec ToolSpec, opts installOptions, targetVersion string, progress func(InstallProgress)) (ToolState, error) {
	// Hermetic CLI-stub tests (mocked LookPath, no custom provider, non-integrity
	// manual InstallLatest) invoke the mocked package manager directly without
	// querying live internet registries.
	if !opts.requireIntegrity && !m.customProvider && m.customLookPath && m.shouldUsePackageInstaller(spec) {
		return m.installFromPackage(ctx, spec, opts, targetVersion, progress)
	}
	if m.provider == nil {
		if spec.PackageInstall != nil {
			return m.installFromPackage(ctx, spec, opts, targetVersion, progress)
		}
		return ToolState{}, ErrNoReleaseProvider
	}

	// When provider supports ordered multi-source candidates (e.g. OpenVSX -> Maven,
	// or NPM -> PyPI -> GitHub for pyright/basedpyright), try each candidate in
	// canonical order, enforcing RejectedVersions/pin/anti-downgrade AND routing
	// strictly by candidate.Source (never sending an npm candidate to uv/pip!).
	if cp, ok := m.provider.(CandidateReleaseProvider); ok {
		candidates, err := cp.CandidateReleases(ctx, spec)
		if err != nil {
			if !m.customProvider && spec.PackageInstall != nil && ctx.Err() == nil && !opts.requireIntegrity {
				if state, pkgErr := m.installFromPackage(ctx, spec, opts, targetVersion, progress); pkgErr == nil {
					return state, nil
				} else {
					return ToolState{}, fmt.Errorf("%v (package fallback failed: %w)", err, pkgErr)
				}
			}
			return ToolState{}, err
		}
		var candErrs []error
		for _, info := range candidates {
			if ctx.Err() != nil {
				return ToolState{}, ctx.Err()
			}
			state, instErr := m.installCandidate(ctx, spec, info, opts, targetVersion, progress)
			if instErr == nil {
				return state, nil
			}
			// Non-recoverable policy/boundary/cancel errors stop immediately.
			if ctx.Err() != nil ||
				errors.Is(instErr, ErrPolicyCanceled) ||
				errors.Is(instErr, ErrUnsafeToolBoundary) ||
				errors.Is(instErr, ErrUnownedVersionDirConflict) {
				return ToolState{}, instErr
			}
			candErrs = append(candErrs, instErr)
		}
		if len(candErrs) > 0 {
			return ToolState{}, errors.Join(candErrs...)
		}
		return ToolState{}, fmt.Errorf("release for %s has no downloadable asset", spec.ID)
	}

	// Single-source provider: query once and dispatch strictly by its ReleaseSource.
	info, err := m.provider.LatestRelease(ctx, spec)
	if err != nil {
		if !m.customProvider && spec.PackageInstall != nil && ctx.Err() == nil && !opts.requireIntegrity {
			if state, pkgErr := m.installFromPackage(ctx, spec, opts, targetVersion, progress); pkgErr == nil {
				return state, nil
			} else {
				return ToolState{}, fmt.Errorf("%v (package fallback failed: %w)", err, pkgErr)
			}
		}
		return ToolState{}, err
	}
	if info.Source == ReleaseSourceUnknown {
		info.Source = releaseSourceForProvider(m.provider)
	}
	return m.installCandidate(ctx, spec, info, opts, targetVersion, progress)
}

func appendRejectedVersion(existing []string, version string) []string {
	version = strings.TrimSpace(version)
	if version == "" {
		return existing
	}
	if slices.Contains(existing, version) {
		return existing
	}
	out := append(slices.Clone(existing), version)
	if len(out) > 20 {
		out = out[len(out)-20:]
	}
	return out
}

// Rollback switches ActiveVersion back to PreviousVersion (1-click rollback),
// records the rolled-back version in RejectedVersions so automatic sync will
// not immediately re-upgrade to it, and atomically updates state.json.
func (m *Manager) Rollback(toolID string) (ToolState, error) {
	coord := getToolCoord(m.toolsDir, toolID)
	coord.ioMu.Lock()
	defer coord.ioMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()

	toolsRoot, toolRoot, _, canonToolDir, err := openManagedToolDir(m.toolsDir, toolID, false)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ToolState{}, ErrNoPreviousVersion
		}
		return ToolState{}, err
	}
	defer toolsRoot.Close()
	defer toolRoot.Close()

	state, err := readStateFromToolRoot(toolRoot, toolID)
	if err != nil {
		return ToolState{}, err
	}
	if state.PreviousVersion == "" || validateSegment(state.PreviousVersion) != nil {
		return ToolState{}, ErrNoPreviousVersion
	}
	if slices.Contains(state.RejectedVersions, state.PreviousVersion) {
		return ToolState{}, fmt.Errorf("%w: rollback target %s of %s was previously rejected", ErrVersionRejected, state.PreviousVersion, toolID)
	}
	exists, err := verifyToolSubdirSafe(toolRoot, canonToolDir, state.PreviousVersion)
	if err != nil {
		return ToolState{}, err
	}
	if !exists {
		return ToolState{}, fmt.Errorf("%w: version directory %s missing", ErrNoPreviousVersion, state.PreviousVersion)
	}
	prevDir := filepath.Join(canonToolDir, state.PreviousVersion)
	if state.PreviousBinary != "" {
		prevBin, joinErr := safeJoin(prevDir, state.PreviousBinary)
		if joinErr != nil || validateManagedExecutableWithinDir(prevDir, prevBin, runtime.GOOS) != nil {
			return ToolState{}, fmt.Errorf("%w: executable %s missing or invalid", ErrNoPreviousVersion, state.PreviousBinary)
		}
	}
	if meta, ok := state.OwnedVersions[state.PreviousVersion]; ok && len(meta.PayloadManifest) > 0 {
		if err := verifyPayloadManifest(prevDir, meta.PayloadManifest); err != nil {
			return ToolState{}, fmt.Errorf("%w: rollback target %s failed integrity verification: %v", ErrNoPreviousVersion, state.PreviousVersion, err)
		}
	}

	rejectedVer := state.ActiveVersion
	state.ActiveVersion, state.PreviousVersion = state.PreviousVersion, state.ActiveVersion
	state.ActiveBinary, state.PreviousBinary = state.PreviousBinary, state.ActiveBinary
	state.SHA256, state.PreviousSHA256 = state.PreviousSHA256, state.SHA256
	state.ActiveBinarySHA256, state.PreviousBinarySHA256 = state.PreviousBinarySHA256, state.ActiveBinarySHA256
	state.PendingVersion = ""
	state.PendingBinary = ""
	state.PendingSHA256 = ""
	state.PendingBinarySHA256 = ""
	state.PendingPayloadManifest = nil
	state.PendingVerificationVersion = ""
	if rejectedVer != "" && rejectedVer != state.ActiveVersion {
		state.RejectedVersions = appendRejectedVersion(state.RejectedVersions, rejectedVer)
	}
	// P1-G: Never leave LastKnownGoodVersion pointing to a rejected/rolled-back
	// version. Replace it with the verified rollback target if valid, or clear it.
	if state.LastKnownGoodVersion == "" || state.LastKnownGoodVersion == rejectedVer || slices.Contains(state.RejectedVersions, state.LastKnownGoodVersion) {
		if verifyRecoveryCandidateLocked(toolRoot, canonToolDir, state, state.ActiveVersion, state.ActiveBinary) {
			state.LastKnownGoodVersion = state.ActiveVersion
			state.LastKnownGoodBinary = state.ActiveBinary
			state.LastKnownGoodSHA256 = state.SHA256
			state.LastKnownGoodBinarySHA256 = state.ActiveBinarySHA256
		} else {
			state.LastKnownGoodVersion = ""
			state.LastKnownGoodBinary = ""
			state.LastKnownGoodSHA256 = ""
			state.LastKnownGoodBinarySHA256 = ""
		}
	}
	if err := writeStateToToolRoot(toolRoot, state); err != nil {
		return ToolState{}, err
	}
	m.stateVersion.Add(1)
	return state, nil
}

// Uninstall removes ONLY the IDE-managed directory tools/<tool-id>/ via a
// confined os.Root handle, strictly refusing symlinks/junctions and never
// touching user PATH, project-env, or external directories.
func (m *Manager) Uninstall(toolID string) error {
	if err := validateSegment(toolID); err != nil {
		return fmt.Errorf("%w: %q", ErrInvalidToolID, toolID)
	}
	coord := getToolCoord(m.toolsDir, toolID)
	coord.ioMu.Lock()
	defer coord.ioMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()

	toolsRoot, _, err := openManagedToolsRoot(m.toolsDir, false)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer toolsRoot.Close()

	sym, info, err := isRootEntrySymlinkOrJunction(toolsRoot, toolID)
	if err != nil {
		return err
	}
	if sym {
		return fmt.Errorf("%w: refusing to uninstall symlinked tool dir %q", ErrUnsafeToolBoundary, toolID)
	}
	if info == nil {
		return nil
	}
	if err := toolsRoot.RemoveAll(toolID); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	m.stateVersion.Add(1)
	return nil
}

// CheckForUpdates checks whether a newer version is available for a managed tool.
// Respects the configured quiet throttle (default 24h) unless opts.Force is true.
// Returns (state, performedNetworkCheck, error). Never installs or overwrites binaries.
func (m *Manager) CheckForUpdates(ctx context.Context, spec ToolSpec, opts CheckOptions) (ToolState, bool, error) {
	state, err := m.State(spec.ID)
	if err != nil {
		return ToolState{}, false, err
	}
	now := m.now().UTC()
	if !opts.Force && !state.LastCheckedAt.IsZero() && now.Sub(state.LastCheckedAt) < m.checkInterval {
		return state, false, nil
	}
	if m.provider == nil {
		return state, false, ErrNoReleaseProvider
	}
	info, err := m.provider.LatestRelease(ctx, spec)
	if err != nil {
		return state, true, err
	}

	coord := getToolCoord(m.toolsDir, spec.ID)
	coord.ioMu.Lock()
	defer coord.ioMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	fresh, err := m.readStateLocked(spec.ID)
	if err != nil {
		return state, true, err
	}
	fresh.ToolID = spec.ID
	fresh.LastCheckedAt = m.now().UTC()
	if info.Version != "" {
		fresh.LatestAvailableVersion = info.Version
		fresh.LatestAvailablePrerelease = info.Prerelease
		fresh.LatestAvailableSource = info.Source
	}
	if info.Asset != nil {
		copied := *info.Asset
		if copied.Version == "" {
			copied.Version = info.Version
		}
		fresh.LatestAvailableDownload = &copied
	} else {
		fresh.LatestAvailableDownload = nil
	}
	if err := m.writeStateLocked(fresh); err != nil {
		return fresh, true, err
	}
	return fresh, true, nil
}

// HasUpdate reports whether ToolState indicates a newer available version than ActiveVersion.
func HasUpdate(state ToolState) bool {
	if state.ActiveVersion == "" || state.LatestAvailableVersion == "" {
		return false
	}
	if state.ActiveVersion == state.LatestAvailableVersion {
		return false
	}
	return compareVersion(state.LatestAvailableVersion, state.ActiveVersion) > 0
}

func (m *Manager) rewriteURL(rawURL string) string {
	if m.mirrorPrefix == nil {
		return rawURL
	}
	return ApplyGitHubMirror(rawURL, m.mirrorPrefix())
}

func validateSegment(s string) error {
	if s == "" || s == "." || s == ".." || strings.HasPrefix(s, ".") {
		return errors.New("empty or dot path segment")
	}
	if strings.ContainsAny(s, "/\\\x00\r\n") {
		return errors.New("illegal path separator or control char")
	}
	return nil
}

func detectArchiveFormat(explicit ArchiveFormat, urlPath string) ArchiveFormat {
	if explicit != ArchiveAuto {
		return explicit
	}
	lower := strings.ToLower(urlPath)
	switch {
	case strings.HasSuffix(lower, ".vsix"):
		return ArchiveVSIX
	case strings.HasSuffix(lower, ".zip"):
		return ArchiveZip
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		return ArchiveTarGz
	case strings.HasSuffix(lower, ".tar.xz"), strings.HasSuffix(lower, ".txz"):
		return ArchiveTarXz
	case strings.HasSuffix(lower, ".gz"):
		return ArchiveGzip
	default:
		return ArchiveRaw
	}
}

func unpackGzip(archivePath, destPath string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()

	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	written, copyErr := io.Copy(out, io.LimitReader(gz, maxArchiveFileBytes+1))
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	if written > maxArchiveFileBytes {
		_ = os.Remove(destPath)
		return fmt.Errorf("%w: gzip payload exceeds %d bytes", ErrArchiveTooLarge, maxArchiveFileBytes)
	}
	return closeErr
}

func unpackZip(archivePath, destDir string) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return err
	}
	defer zr.Close()

	if len(zr.File) > maxArchiveEntries {
		return fmt.Errorf("%w: zip contains %d entries (limit %d)", ErrArchiveTooLarge, len(zr.File), maxArchiveEntries)
	}

	cleanDest := filepath.Clean(destDir)
	root, err := os.OpenRoot(cleanDest)
	if err != nil {
		return err
	}
	defer root.Close()

	var totalBytes int64
	for _, f := range zr.File {
		relPath, err := safeRelPath(cleanDest, f.Name)
		if err != nil {
			return err
		}
		if f.FileInfo().Mode()&os.ModeSymlink != 0 {
			rc, err := f.Open()
			if err != nil {
				return err
			}
			targetBytes, readErr := io.ReadAll(io.LimitReader(rc, 4096))
			_ = rc.Close()
			if readErr != nil {
				return readErr
			}
			linkTarget := strings.TrimSpace(string(targetBytes))
			safeTarget, err := validateSafeArchiveSymlink(cleanDest, relPath, linkTarget)
			if err != nil {
				return fmt.Errorf("%w: symlink %s -> %s", ErrUnsafeArchiveEntry, f.Name, linkTarget)
			}
			if dir := filepath.Dir(relPath); dir != "." && dir != "" {
				if err := root.MkdirAll(dir, 0o755); err != nil {
					return err
				}
			}
			if err := root.Symlink(safeTarget, relPath); err != nil {
				return err
			}
			continue
		}
		if relPath == "." {
			continue
		}
		if f.FileInfo().IsDir() {
			if err := root.MkdirAll(relPath, 0o755); err != nil {
				return err
			}
			continue
		}
		if dir := filepath.Dir(relPath); dir != "." && dir != "" {
			if err := root.MkdirAll(dir, 0o755); err != nil {
				return err
			}
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		mode := f.Mode().Perm()
		if mode == 0 {
			mode = 0o644
		}
		out, err := root.OpenFile(relPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			_ = rc.Close()
			return err
		}
		remaining := maxArchiveTotalBytes - totalBytes
		limit := min(int64(maxArchiveFileBytes), remaining)
		written, copyErr := io.Copy(out, io.LimitReader(rc, limit+1))
		closeErr := out.Close()
		_ = rc.Close()
		if copyErr != nil {
			return copyErr
		}
		if written > limit {
			return fmt.Errorf("%w: %s exceeds archive safety cap", ErrArchiveTooLarge, f.Name)
		}
		totalBytes += written
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

func unpackTarGz(archivePath, destDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()

	return unpackTarReader(tar.NewReader(gz), destDir)
}

func unpackTarXz(archivePath, destDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()

	xr, err := xz.NewReader(f)
	if err != nil {
		return err
	}
	return unpackTarReader(tar.NewReader(xr), destDir)
}

func unpackTarReader(tr *tar.Reader, destDir string) error {
	cleanDest := filepath.Clean(destDir)
	root, err := os.OpenRoot(cleanDest)
	if err != nil {
		return err
	}
	defer root.Close()

	var (
		entries    int
		totalBytes int64
	)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		entries++
		if entries > maxArchiveEntries {
			return fmt.Errorf("%w: tar contains more than %d entries", ErrArchiveTooLarge, maxArchiveEntries)
		}
		relPath, err := safeRelPath(cleanDest, hdr.Name)
		if err != nil {
			return err
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if relPath == "." {
				continue
			}
			if err := root.MkdirAll(relPath, 0o755); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if relPath == "." {
				continue
			}
			if dir := filepath.Dir(relPath); dir != "." && dir != "" {
				if err := root.MkdirAll(dir, 0o755); err != nil {
					return err
				}
			}
			mode := os.FileMode(hdr.Mode) & 0o777
			if mode == 0 {
				mode = 0o644
			}
			out, err := root.OpenFile(relPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return err
			}
			remaining := maxArchiveTotalBytes - totalBytes
			limit := min(int64(maxArchiveFileBytes), remaining)
			written, copyErr := io.Copy(out, io.LimitReader(tr, limit+1))
			closeErr := out.Close()
			if copyErr != nil {
				return copyErr
			}
			if written > limit {
				return fmt.Errorf("%w: %s exceeds archive safety cap", ErrArchiveTooLarge, hdr.Name)
			}
			totalBytes += written
			if closeErr != nil {
				return closeErr
			}
		case tar.TypeSymlink:
			safeTarget, linkErr := validateSafeArchiveSymlink(cleanDest, relPath, hdr.Linkname)
			if linkErr != nil {
				return fmt.Errorf("%w: symlink %s -> %s", ErrUnsafeArchiveEntry, hdr.Name, hdr.Linkname)
			}
			if dir := filepath.Dir(relPath); dir != "." && dir != "" {
				if err := root.MkdirAll(dir, 0o755); err != nil {
					return err
				}
			}
			if err := root.Symlink(safeTarget, relPath); err != nil {
				return err
			}
		case tar.TypeLink:
			return fmt.Errorf("%w: link %s", ErrUnsafeArchiveEntry, hdr.Name)
		}
	}
	return nil
}

// validateSafeArchiveSymlink permits ONLY relative symlinks whose every
// intermediate resolution step stays strictly inside cleanDest (e.g.
// node_modules/.bin/cli -> ../pkg/bin/cli.js), rejecting absolute paths,
// drive prefixes, and any parent traversal escaping the package staging root.
func validateSafeArchiveSymlink(cleanDest, relPath, linkTarget string) (string, error) {
	if linkTarget == "" || strings.ContainsRune(linkTarget, '\x00') {
		return "", ErrUnsafeArchiveEntry
	}
	norm := strings.ReplaceAll(linkTarget, "\\", "/")
	if strings.HasPrefix(norm, "/") || (len(norm) >= 2 && norm[1] == ':') {
		return "", ErrUnsafeArchiveEntry
	}
	// Walk every segment of norm from filepath.Dir(relPath) to make sure we
	// never dip outside cleanDest even transiently (e.g. ../../outside/../dest).
	curParts := []string{}
	baseDir := filepath.ToSlash(filepath.Dir(relPath))
	if baseDir != "." && baseDir != "" {
		curParts = strings.Split(baseDir, "/")
	}
	for _, seg := range strings.Split(norm, "/") {
		switch seg {
		case "", ".":
			continue
		case "..":
			if len(curParts) == 0 {
				return "", ErrUnsafeArchiveEntry
			}
			curParts = curParts[:len(curParts)-1]
		default:
			curParts = append(curParts, seg)
		}
	}
	if len(curParts) == 0 {
		return "", ErrUnsafeArchiveEntry
	}
	joined := filepath.Clean(filepath.Join(cleanDest, filepath.FromSlash(strings.Join(curParts, "/"))))
	if !isSubpathForOS(cleanDest, joined, runtime.GOOS) {
		return "", ErrUnsafeArchiveEntry
	}
	return filepath.FromSlash(norm), nil
}

func safeRelPath(base, rel string) (string, error) {
	if strings.ContainsRune(rel, '\x00') {
		return "", ErrUnsafeArchiveEntry
	}
	// Reject Windows-style drive prefixes or backslashes attempting traversal.
	normalized := strings.ReplaceAll(rel, "\\", "/")
	if strings.HasPrefix(normalized, "/") || (len(normalized) >= 2 && normalized[1] == ':') {
		return "", fmt.Errorf("%w: %s", ErrUnsafeArchiveEntry, rel)
	}
	cleaned := filepath.Clean(filepath.FromSlash(normalized))
	if filepath.IsAbs(cleaned) || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %s", ErrUnsafeArchiveEntry, rel)
	}
	target := filepath.Join(base, cleaned)
	relCheck, err := filepath.Rel(base, target)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %s", ErrUnsafeArchiveEntry, rel)
	}
	return relCheck, nil
}

func safeJoin(base, rel string) (string, error) {
	relCheck, err := safeRelPath(base, rel)
	if err != nil {
		return "", err
	}
	return filepath.Join(base, relCheck), nil
}

func (m *Manager) resolveIsolatedRuntimeCommand(runtimeCmd string) string {
	if m == nil {
		return runtimeCmd
	}
	if resolved, err := m.lookPathFiltered(runtimeCmd); err == nil && resolved != "" && filepath.IsAbs(resolved) && !IsThirdPartyIDEToolPath(resolved, m.toolsDir) {
		return resolved
	}
	return runtimeCmd
}

func resolveOrWrapUnpackedBinary(unpackDir string, spec ToolSpec, binaryName, lowerAssetPath string) (string, error) {
	return (*Manager)(nil).resolveOrWrapUnpackedBinary(unpackDir, spec, binaryName, lowerAssetPath)
}

func (m *Manager) resolveOrWrapUnpackedBinary(unpackDir string, spec ToolSpec, binaryName, lowerAssetPath string) (string, error) {
	// 1. Node.js entry point (e.g., js-debug dapDebugServer.js, php-debug phpDebug.js).
	if spec.NodeEntryPoint != "" {
		entryTarget, err := safeJoin(unpackDir, spec.NodeEntryPoint)
		if err != nil {
			return "", err
		}
		if info, statErr := os.Stat(entryTarget); statErr != nil || info.IsDir() {
			return "", fmt.Errorf("%w: node entry point %s", ErrBinaryNotFound, spec.NodeEntryPoint)
		}
		return writeManagedLauncher(unpackDir, binaryName, m.resolveIsolatedRuntimeCommand("node"), nil, spec.NodeEntryPoint)
	}

	// 2. Direct .jar download (Maven Central or GitHub JAR fallback).
	if strings.HasSuffix(lowerAssetPath, ".jar") {
		jarRel, err := locateMatchingJar(unpackDir, spec.JarEntryPattern)
		if err != nil {
			return "", err
		}
		if spec.OSGiBundle {
			return writeBundleShim(unpackDir, binaryName, jarRel)
		}
		return writeManagedLauncher(unpackDir, binaryName, m.resolveIsolatedRuntimeCommand("java"), []string{"-jar"}, jarRel)
	}

	// 3. PHP PHAR archive (phpactor, php-cs-fixer, pint).
	if spec.AllowPhar && strings.HasSuffix(lowerAssetPath, ".phar") {
		pharRel, err := locateMatchingExt(unpackDir, ".phar")
		if err != nil {
			return "", err
		}
		return writeManagedLauncher(unpackDir, binaryName, m.resolveIsolatedRuntimeCommand("php"), nil, pharRel)
	}

	// 4. Native binary or alias / platform-prefixed executable inside archive.
	relBinary, err := locateUnpackedBinaryForSpec(unpackDir, binaryName, spec.BinaryAliases, spec.BinaryPrefixes)
	if err == nil {
		return relBinary, nil
	}

	// 5. Embedded JAR inside unpacked .vsix / archive (e.g., java-debug plugin JAR, groovy-language-server-all.jar).
	if spec.JarEntryPattern != "" {
		if jarRel, jarErr := locateMatchingJar(unpackDir, spec.JarEntryPattern); jarErr == nil {
			if spec.OSGiBundle {
				return writeBundleShim(unpackDir, binaryName, jarRel)
			}
			return writeManagedLauncher(unpackDir, binaryName, m.resolveIsolatedRuntimeCommand("java"), []string{"-jar"}, jarRel)
		}
	}

	// 6. Python script entry point fallback (e.g., Eclipse JDT.LS bin/jdtls on Windows).
	if spec.PythonEntryPoint != "" {
		entryTarget, pyErr := safeJoin(unpackDir, spec.PythonEntryPoint)
		if pyErr == nil {
			if info, statErr := os.Stat(entryTarget); statErr == nil && !info.IsDir() {
				pyCmd := "python3"
				if runtime.GOOS == "windows" {
					pyCmd = "python"
				}
				return writeManagedLauncher(unpackDir, binaryName, m.resolveIsolatedRuntimeCommand(pyCmd), nil, spec.PythonEntryPoint)
			}
		}
	}
	return "", err
}

var pythonModuleNameRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

func validatePythonModuleName(moduleName string) error {
	if moduleName == "" || !pythonModuleNameRe.MatchString(moduleName) ||
		strings.HasPrefix(moduleName, "-") || strings.HasPrefix(moduleName, ".") ||
		strings.Contains(moduleName, "..") {
		return fmt.Errorf("%w: unsafe python module name %q", ErrUnsafeArchiveEntry, moduleName)
	}
	return nil
}

// validateLauncherRelPath ensures a relative path interpolated into a generated
// POSIX sh or Windows cmd launcher contains no path traversal or shell/batch
// metacharacters (\x00, \r, \n, ", ', `, $, %, !, &, |, ;, <, >, ^, (, ), etc.).
func validateLauncherRelPath(rel string) error {
	if rel == "" || strings.HasPrefix(rel, "/") || strings.Contains(rel, "\\") {
		return fmt.Errorf("%w: unsafe launcher path %q", ErrUnsafeArchiveEntry, rel)
	}
	if strings.ContainsAny(rel, "\x00\r\n\"'`$%!&|;<>^(){}[]*?~#") {
		return fmt.Errorf("%w: unsafe metacharacter in launcher path %q", ErrUnsafeArchiveEntry, rel)
	}
	cleaned := filepath.ToSlash(filepath.Clean(rel))
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return fmt.Errorf("%w: unsafe relative launcher path %q", ErrUnsafeArchiveEntry, rel)
	}
	if len(cleaned) >= 2 && cleaned[1] == ':' {
		return fmt.Errorf("%w: drive-prefixed launcher path %q", ErrUnsafeArchiveEntry, rel)
	}
	for _, r := range cleaned {
		ok := (r >= 'a' && r <= 'z') ||
			(r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') ||
			r == '.' || r == '_' || r == '-' || r == '/' || r == '+' || r == '@' || r == ' '
		if !ok {
			return fmt.Errorf("%w: disallowed character %q in launcher path %q", ErrUnsafeArchiveEntry, r, rel)
		}
	}
	return nil
}

func validateLauncherToken(tok string) error {
	if tok == "" || strings.ContainsAny(tok, " \t\x00\r\n\"'`$%!&|;<>^(){}[]*?~#\\") {
		return fmt.Errorf("%w: unsafe launcher token %q", ErrUnsafeArchiveEntry, tok)
	}
	return nil
}

func posixSingleQuoteEscape(s string) string {
	return strings.ReplaceAll(s, "'", "'\\''")
}

func validateLauncherRuntimeCmd(cmd string) error {
	if cmd == "" {
		return fmt.Errorf("%w: empty launcher runtime command", ErrUnsafeArchiveEntry)
	}
	if strings.ContainsAny(cmd, "\x00\r\n\"'`$%!&|;<>^(){}[]*?~#") {
		return fmt.Errorf("%w: unsafe launcher runtime command %q", ErrUnsafeArchiveEntry, cmd)
	}
	if !filepath.IsAbs(cmd) {
		return validateLauncherToken(cmd)
	}
	return nil
}

func writeManagedLauncher(unpackDir, binaryName, runtimeCmd string, runtimeArgs []string, targetRel string) (string, error) {
	return writeManagedLauncherForOS(unpackDir, binaryName, runtimeCmd, runtimeArgs, targetRel, runtime.GOOS)
}

func writeManagedLauncherForOS(unpackDir, binaryName, runtimeCmd string, runtimeArgs []string, targetRel, goos string) (string, error) {
	relSlash := filepath.ToSlash(filepath.Clean(targetRel))
	if err := validateLauncherRelPath(relSlash); err != nil {
		return "", err
	}
	if err := validateLauncherRuntimeCmd(runtimeCmd); err != nil {
		return "", err
	}
	for _, arg := range runtimeArgs {
		if err := validateLauncherToken(arg); err != nil {
			return "", err
		}
	}
	stem := strings.TrimSuffix(strings.TrimSuffix(binaryName, ".exe"), ".EXE")
	if err := validateSegment(stem); err != nil {
		return "", fmt.Errorf("%w: invalid launcher name %q", ErrUnsafeArchiveEntry, binaryName)
	}
	if err := validateLauncherRelPath(stem); err != nil {
		return "", err
	}
	var argsPart string
	if len(runtimeArgs) > 0 {
		argsPart = strings.Join(runtimeArgs, " ") + " "
	}
	if goos == "windows" {
		launcherName := stem + ".cmd"
		winTarget := strings.ReplaceAll(relSlash, "/", "\\")
		cmdExpr := runtimeCmd
		if filepath.IsAbs(runtimeCmd) {
			cmdExpr = `"` + runtimeCmd + `"`
		}
		script := fmt.Sprintf("@echo off\r\nsetlocal DisableDelayedExpansion\r\n%s %s\"%%~dp0%s\" %%*\r\n", cmdExpr, argsPart, winTarget)
		dest := filepath.Join(unpackDir, launcherName)
		if err := os.WriteFile(dest, []byte(script), 0o755); err != nil {
			return "", err
		}
		return launcherName, nil
	}
	launcherName := stem
	cleanPathBlock := `CLEAN_PATH=""
OLD_IFS=$IFS
IFS=:
for d in $PATH; do
  case "$d" in
    /*) ;;
    *) continue ;;
  esac
  case "$d" in
    */local.nativeidea.workbench/*|*/nativeidea/*) ;;
    */.vscode/*|*/.vscode-insiders/*|*/.vscode-oss/*|*/.vscode-server/*|*/.cursor/*|*/.cursor-server/*|*/.windsurf/*|*/.zed/*|*/.jetbrains/*|*/.antigravity/*|*/.antigravity-server/*|*/.kiro/*|*/.trae/*|*/extensions/*|*/Library/Application\ Support/*/tools*|*/Library/Application\ Support/*/extensions*|*/.local/share/*/tools*|*/.local/share/*/extensions*)
      continue ;;
  esac
  CLEAN_PATH="${CLEAN_PATH:+$CLEAN_PATH:}$d"
done
IFS=$OLD_IFS
PATH="$CLEAN_PATH"
export PATH
`
	var script string
	if filepath.IsAbs(runtimeCmd) {
		script = fmt.Sprintf("#!/bin/sh\nDIR=$(CDPATH= cd -- \"$(dirname -- \"$0\")\" && pwd)\n%sexec '%s' %s\"$DIR/\"'%s' \"$@\"\n", cleanPathBlock, posixSingleQuoteEscape(runtimeCmd), argsPart, posixSingleQuoteEscape(relSlash))
	} else {
		script = fmt.Sprintf("#!/bin/sh\nDIR=$(CDPATH= cd -- \"$(dirname -- \"$0\")\" && pwd)\n%sexec %s %s\"$DIR/\"'%s' \"$@\"\n", cleanPathBlock, runtimeCmd, argsPart, posixSingleQuoteEscape(relSlash))
	}
	dest := filepath.Join(unpackDir, launcherName)
	if err := os.WriteFile(dest, []byte(script), 0o755); err != nil {
		return "", err
	}
	return launcherName, nil
}

// writeBundleShim writes a safe executable descriptor shim for OSGi bundle JARs
// (such as com.microsoft.java.debug.plugin-*.jar) that have no Main-Class and
// are loaded by JDT.LS via initializationOptions.bundles rather than `java -jar`.
func writeBundleShim(unpackDir, binaryName, jarRel string) (string, error) {
	return writeBundleShimForOS(unpackDir, binaryName, jarRel, runtime.GOOS)
}

func writeBundleShimForOS(unpackDir, binaryName, jarRel, goos string) (string, error) {
	relSlash := filepath.ToSlash(filepath.Clean(jarRel))
	if err := validateLauncherRelPath(relSlash); err != nil {
		return "", err
	}
	stem := strings.TrimSuffix(strings.TrimSuffix(binaryName, ".exe"), ".EXE")
	if err := validateSegment(stem); err != nil {
		return "", fmt.Errorf("%w: invalid launcher name %q", ErrUnsafeArchiveEntry, binaryName)
	}
	if err := validateLauncherRelPath(stem); err != nil {
		return "", err
	}
	if goos == "windows" {
		launcherName := stem + ".cmd"
		winTarget := strings.ReplaceAll(relSlash, "/", "\\")
		script := fmt.Sprintf("@echo off\r\nsetlocal DisableDelayedExpansion\r\necho %%~dp0%s\r\n", winTarget)
		dest := filepath.Join(unpackDir, launcherName)
		if err := os.WriteFile(dest, []byte(script), 0o755); err != nil {
			return "", err
		}
		return launcherName, nil
	}
	launcherName := stem
	script := fmt.Sprintf("#!/bin/sh\nDIR=$(CDPATH= cd -- \"$(dirname -- \"$0\")\" && pwd)\nprintf '%%s\\n' \"$DIR/\"'%s'\n", posixSingleQuoteEscape(relSlash))
	dest := filepath.Join(unpackDir, launcherName)
	if err := os.WriteFile(dest, []byte(script), 0o755); err != nil {
		return "", err
	}
	return launcherName, nil
}

func locateMatchingJar(root, pattern string) (string, error) {
	patLower := strings.ToLower(strings.TrimSpace(pattern))
	var (
		exact    string
		fallback string
	)
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		lower := strings.ToLower(d.Name())
		if !strings.HasSuffix(lower, ".jar") {
			return nil
		}
		if strings.Contains(lower, "-sources.") || strings.Contains(lower, "-javadoc.") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if patLower != "" && strings.Contains(lower, patLower) {
			exact = relSlash
			return filepath.SkipAll
		}
		if fallback == "" {
			fallback = relSlash
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if exact != "" {
		return exact, nil
	}
	if patLower == "" && fallback != "" {
		return fallback, nil
	}
	return "", fmt.Errorf("%w: no matching .jar found (pattern %q)", ErrBinaryNotFound, pattern)
}

func locateMatchingExt(root, ext string) (string, error) {
	extLower := strings.ToLower(ext)
	var found string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		if strings.HasSuffix(strings.ToLower(d.Name()), extLower) {
			if rel, err := filepath.Rel(root, path); err == nil {
				found = filepath.ToSlash(rel)
				return filepath.SkipAll
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if found == "" {
		return "", fmt.Errorf("%w: no %s file found", ErrBinaryNotFound, ext)
	}
	return found, nil
}

func locateUnpackedBinary(root, binaryName string) (string, error) {
	return locateUnpackedBinaryForSpec(root, binaryName, nil, nil)
}

func locateUnpackedBinaryForSpec(root, binaryName string, aliases, prefixes []string) (string, error) {
	return locateUnpackedBinaryForOS(root, binaryName, aliases, prefixes, runtime.GOOS)
}

func locateUnpackedBinaryForOS(root, binaryName string, aliases, prefixes []string, goos string) (string, error) {
	if binaryName == "" && len(aliases) == 0 && len(prefixes) == 0 {
		return "", ErrBinaryNotFound
	}
	isWrongOSExt := func(name string) bool {
		lower := strings.ToLower(name)
		if goos == "windows" {
			return strings.HasSuffix(lower, ".sh")
		}
		return strings.HasSuffix(lower, ".bat") || strings.HasSuffix(lower, ".cmd") || strings.HasSuffix(lower, ".exe")
	}
	expand := func(names []string, filterWrongOS bool) []string {
		var out []string
		for _, n := range names {
			n = strings.TrimSpace(n)
			if n == "" {
				continue
			}
			if filterWrongOS && isWrongOSExt(n) {
				continue
			}
			out = append(out, n)
			if goos == "windows" {
				lower := strings.ToLower(n)
				if strings.HasSuffix(lower, ".bat") || strings.HasSuffix(lower, ".cmd") {
					continue
				}
				base := n
				if strings.HasSuffix(lower, ".exe") {
					base = n[:len(n)-4]
				}
				for _, ext := range []string{".exe", ".cmd", ".bat"} {
					cand := base + ext
					if !strings.EqualFold(cand, n) {
						out = append(out, cand)
					}
				}
			}
		}
		return out
	}
	primaryCandidates := expand([]string{binaryName}, false)
	aliasCandidates := expand(aliases, true)
	matchRank := func(name string, list []string) int {
		for idx, cand := range list {
			if goos == "windows" {
				if strings.EqualFold(name, cand) {
					return idx
				}
			} else if name == cand {
				return idx
			}
		}
		return -1
	}
	matchesPrefix := func(name string) bool {
		if isWrongOSExt(name) {
			return false
		}
		lower := strings.ToLower(name)
		// Never select metadata, checksum, or library files by prefix.
		for _, skip := range []string{".sha256", ".sha512", ".txt", ".md", ".json", ".xml", ".dll", ".so", ".dylib", ".pdb"} {
			if strings.HasSuffix(lower, skip) {
				return false
			}
		}
		for _, pfx := range prefixes {
			pl := strings.ToLower(strings.TrimSpace(pfx))
			if pl != "" && strings.HasPrefix(lower, pl) {
				if len(lower) == len(pl) || lower[len(pl)] == '-' || lower[len(pl)] == '_' || lower[len(pl)] == '.' {
					return true
				}
			}
		}
		return false
	}

	var (
		primaryFound string
		aliasFound   string
		aliasRank    = -1
		prefixFound  string
	)
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		name := d.Name()
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if matchRank(name, primaryCandidates) >= 0 {
			primaryFound = relSlash
			return filepath.SkipAll
		}
		if r := matchRank(name, aliasCandidates); r >= 0 && (aliasRank < 0 || r < aliasRank) {
			aliasRank = r
			aliasFound = relSlash
		}
		if prefixFound == "" && matchesPrefix(name) {
			prefixFound = relSlash
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	switch {
	case primaryFound != "":
		return primaryFound, nil
	case aliasFound != "":
		return aliasFound, nil
	case prefixFound != "":
		return prefixFound, nil
	default:
		return "", fmt.Errorf("%w: %s", ErrBinaryNotFound, binaryName)
	}
}

// compareVersion compares dotted numeric/semver strings (e.g. "v0.9.10" vs "0.9.2").
// Returns >0 if a > b, <0 if a < b, 0 if equal.
func compareVersion(a, b string) int {
	a = strings.TrimPrefix(strings.TrimSpace(a), "v")
	b = strings.TrimPrefix(strings.TrimSpace(b), "v")
	if a == b {
		return 0
	}
	aParts := strings.Split(a, ".")
	bParts := strings.Split(b, ".")
	n := max(len(aParts), len(bParts))
	for i := 0; i < n; i++ {
		var sa, sb string
		if i < len(aParts) {
			sa = aParts[i]
		}
		if i < len(bParts) {
			sb = bParts[i]
		}
		na, errA := strconv.Atoi(strings.SplitN(sa, "-", 2)[0])
		nb, errB := strconv.Atoi(strings.SplitN(sb, "-", 2)[0])
		if errA == nil && errB == nil {
			if na != nb {
				if na > nb {
					return 1
				}
				return -1
			}
			if sa != sb {
				// Release (no prerelease suffix) > prerelease.
				aPre := strings.Contains(sa, "-")
				bPre := strings.Contains(sb, "-")
				if aPre != bPre {
					if !aPre {
						return 1
					}
					return -1
				}
				if sa > sb {
					return 1
				}
				return -1
			}
			continue
		}
		if sa != sb {
			if sa > sb {
				return 1
			}
			return -1
		}
	}
	return 0
}

// GitHubReleaseProvider discovers latest releases from GitHub's releases API,
// automatically scanning recent releases when the latest release has no matching
// binary asset or when a monorepo ReleaseTagPrefix is configured, and falling
// back to GitHub web release redirects + expanded_assets when api.github.com is
// rate-limited or rejected by a mirror prefix.
type GitHubReleaseProvider struct {
	Client               *http.Client
	MirrorPrefix         func() string
	APIBaseURL           string // defaults to "https://api.github.com"
	WebBaseURL           string // defaults to "https://github.com" when APIBaseURL is empty or api.github.com
	AuthToken            func() string
	ProxyRoute           func(ctx context.Context, rawURL string) string
	GOOS                 string   // optional override for deterministic tests
	GOARCH               string   // optional override for deterministic tests
	ArtifactAllowedHosts []string // optional extra trusted CDN hosts (e.g. custom enterprise/test blob host)
}

type releaseCandidateAsset struct {
	Name   string
	URL    string
	SHA256 string
}

type githubReleasePayload struct {
	TagName    string `json:"tag_name"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
	Assets     []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
		Digest             string `json:"digest"`
	} `json:"assets"`
}

func (p *GitHubReleaseProvider) targetOSArch() (string, string) {
	goos := runtime.GOOS
	goarch := runtime.GOARCH
	if p != nil && p.GOOS != "" {
		goos = p.GOOS
	}
	if p != nil && p.GOARCH != "" {
		goarch = p.GOARCH
	}
	return goos, goarch
}

func (p *GitHubReleaseProvider) httpClient() *http.Client {
	if p != nil && p.Client != nil {
		return p.Client
	}
	return http.DefaultClient
}

func (p *GitHubReleaseProvider) token() string {
	if p != nil && p.AuthToken != nil {
		return strings.TrimSpace(p.AuthToken())
	}
	if tok := strings.TrimSpace(os.Getenv("GITHUB_TOKEN")); tok != "" {
		return tok
	}
	return strings.TrimSpace(os.Getenv("GH_TOKEN"))
}

func (p *GitHubReleaseProvider) proxyRouteSuffix(ctx context.Context, rawURL string) string {
	if p == nil || p.ProxyRoute == nil {
		return ""
	}
	if via := strings.TrimSpace(p.ProxyRoute(ctx, rawURL)); via != "" {
		return " via " + via
	}
	return ""
}

func (p *GitHubReleaseProvider) effectiveWebBase() string {
	if wb := strings.TrimRight(strings.TrimSpace(p.WebBaseURL), "/"); wb != "" {
		return wb
	}
	apiBase := strings.TrimRight(strings.TrimSpace(p.APIBaseURL), "/")
	if apiBase == "" || strings.EqualFold(apiBase, "https://api.github.com") {
		return "https://github.com"
	}
	return ""
}

func (p *GitHubReleaseProvider) LatestRelease(ctx context.Context, spec ToolSpec) (ReleaseInfo, error) {
	if spec.GitHubRepo == "" {
		return ReleaseInfo{}, fmt.Errorf("%w: %s has no GitHub repository", ErrNoReleaseProvider, spec.ID)
	}
	info, apiErr := p.latestReleaseFromAPI(ctx, spec)
	if apiErr == nil {
		return info, nil
	}
	if ctx.Err() != nil {
		return ReleaseInfo{}, apiErr
	}
	if webBase := p.effectiveWebBase(); webBase != "" {
		if webInfo, webErr := p.latestReleaseFromWeb(ctx, spec, webBase); webErr == nil {
			return webInfo, nil
		} else {
			return ReleaseInfo{}, fmt.Errorf("%v (web fallback failed: %w)", apiErr, webErr)
		}
	}
	return ReleaseInfo{}, apiErr
}

func (p *GitHubReleaseProvider) apiAllowedHosts() []string {
	base := strings.TrimRight(strings.TrimSpace(p.APIBaseURL), "/")
	if base == "" {
		base = "https://api.github.com"
	}
	allowed := appendAllowedHost(nil, allowedHostFromBaseURL(base))
	if p.MirrorPrefix != nil {
		allowed = appendAllowedHost(allowed, allowedHostFromBaseURL(p.MirrorPrefix()))
	}
	allowed = appendAllowedHosts(allowed, p.ArtifactAllowedHosts)
	return allowed
}

func (p *GitHubReleaseProvider) webAllowedHosts(webBase string) []string {
	base := strings.TrimRight(strings.TrimSpace(webBase), "/")
	if base == "" {
		base = "https://github.com"
	}
	allowed := appendAllowedHost(nil, allowedHostFromBaseURL(base))
	if p.MirrorPrefix != nil {
		allowed = appendAllowedHost(allowed, allowedHostFromBaseURL(p.MirrorPrefix()))
	}
	allowed = appendAllowedHosts(allowed, p.ArtifactAllowedHosts)
	return allowed
}

func (p *GitHubReleaseProvider) artifactAllowedHosts() []string {
	allowed := []string{
		"github.com",
		"api.github.com",
		"objects.githubusercontent.com",
		"release-assets.githubusercontent.com",
		"codeload.github.com",
		"github-releases.githubusercontent.com",
	}
	if h := allowedHostFromBaseURL(p.APIBaseURL); h != "" {
		allowed = appendAllowedHost(allowed, h)
	}
	if h := allowedHostFromBaseURL(p.WebBaseURL); h != "" {
		allowed = appendAllowedHost(allowed, h)
	}
	if p.MirrorPrefix != nil {
		allowed = appendAllowedHost(allowed, allowedHostFromBaseURL(p.MirrorPrefix()))
	}
	allowed = appendAllowedHosts(allowed, p.ArtifactAllowedHosts)
	return allowed
}

func (p *GitHubReleaseProvider) githubAPIRequest(ctx context.Context, canonical, toolID string) ([]byte, int, error) {
	candidates := []string{canonical}
	if p.MirrorPrefix != nil {
		if mirrored := ApplyGitHubMirror(canonical, p.MirrorPrefix()); mirrored != "" && mirrored != canonical {
			candidates = []string{mirrored, canonical}
		}
	}

	tok := p.token()
	allowed := p.apiAllowedHosts()
	var (
		lastErr    error
		lastStatus int
	)
	for _, endpoint := range candidates {
		headers := http.Header{
			"Accept":     {"application/vnd.github+json"},
			"User-Agent": {"NativeIDEA"},
		}
		if tok != "" {
			if u, err := url.Parse(endpoint); err == nil && strings.EqualFold(u.Hostname(), "api.github.com") {
				headers.Set("Authorization", "Bearer "+tok)
			}
		}
		resp, err := doHTTPGetWithAllowedHosts(ctx, p.httpClient(), endpoint, headers, allowed)
		if err != nil {
			lastErr = fmt.Errorf("github release check for %s failed (%s%s): %w", toolID, endpoint, p.proxyRouteSuffix(ctx, endpoint), err)
			if ctx.Err() != nil {
				return nil, 0, lastErr
			}
			continue
		}
		lastStatus = resp.StatusCode
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			rateLimited := resp.StatusCode == http.StatusTooManyRequests ||
				(resp.StatusCode == http.StatusForbidden && resp.Header.Get("X-RateLimit-Remaining") == "0")
			_ = resp.Body.Close()
			if rateLimited {
				lastErr = fmt.Errorf("github release check for %s returned HTTP %d (API rate limit exceeded%s)", toolID, resp.StatusCode, p.proxyRouteSuffix(ctx, endpoint))
			} else {
				lastErr = fmt.Errorf("github release check for %s returned HTTP %d%s", toolID, resp.StatusCode, p.proxyRouteSuffix(ctx, endpoint))
			}
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxMetadataResponseBytes))
		_ = resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		return body, resp.StatusCode, nil
	}
	return nil, lastStatus, lastErr
}

func (p *GitHubReleaseProvider) releaseInfoFromPayload(ctx context.Context, payload githubReleasePayload, spec ToolSpec) (ReleaseInfo, bool) {
	tag := strings.TrimSpace(payload.TagName)
	if tag == "" {
		return ReleaseInfo{}, false
	}
	if spec.ReleaseTagPrefix != "" && !strings.HasPrefix(tag, spec.ReleaseTagPrefix) {
		return ReleaseInfo{}, false
	}
	version := normalizeReleaseVersion(tag, spec.ReleaseTagPrefix)
	assets := make([]releaseCandidateAsset, 0, len(payload.Assets))
	for _, a := range payload.Assets {
		assets = append(assets, releaseCandidateAsset{
			Name:   a.Name,
			URL:    a.BrowserDownloadURL,
			SHA256: parseGitHubDigest(a.Digest),
		})
	}
	goos, goarch := p.targetOSArch()
	selected := selectBestPlatformAsset(assets, version, spec, goos, goarch)
	if selected != nil && selected.SHA256 == "" && ctx != nil {
		// Look for a companion checksum asset in the same release (e.g., <asset>.sha256 or SHA256SUMS).
		if sha := p.resolveCompanionSHA256(ctx, assets, selected); sha != "" {
			selected.SHA256 = sha
		}
	}
	return ReleaseInfo{
		Version:    version,
		Prerelease: payload.Prerelease || isPrereleaseVersion(version),
		Asset:      selected,
	}, true
}

func (p *GitHubReleaseProvider) resolveCompanionSHA256(ctx context.Context, assets []releaseCandidateAsset, selected *ReleaseAsset) string {
	if selected == nil || selected.URL == "" {
		return ""
	}
	selectedName := ""
	for _, a := range assets {
		if a.URL == selected.URL {
			selectedName = a.Name
			break
		}
	}
	if selectedName == "" {
		return ""
	}
	lowerSelected := strings.ToLower(selectedName)
	var sumURLs []string
	for _, a := range assets {
		ln := strings.ToLower(strings.TrimSpace(a.Name))
		if a.URL == "" {
			continue
		}
		if ln == lowerSelected+".sha256" || ln == lowerSelected+".sha256sum" {
			sumURLs = append([]string{a.URL}, sumURLs...)
		} else if ln == "sha256sums" || ln == "sha256sums.txt" || ln == "checksums.txt" || ln == "checksums.sha256" {
			sumURLs = append(sumURLs, a.URL)
		}
	}
	headers := http.Header{"Accept": {"text/plain"}, "User-Agent": {"NativeIDEA"}}
	allowed := p.artifactAllowedHosts()
	for _, u := range sumURLs {
		resp, err := doHTTPGetWithAllowedHosts(ctx, p.httpClient(), u, headers, allowed)
		if err != nil {
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
		status := resp.StatusCode
		_ = resp.Body.Close()
		if readErr != nil || status < 200 || status >= 300 {
			continue
		}
		if sha := parseChecksumFileForAsset(string(body), selectedName); sha != "" {
			return sha
		}
	}
	return ""
}

func parseChecksumFileForAsset(body, assetName string) string {
	lines := strings.Split(strings.TrimSpace(body), "\n")
	if len(lines) == 1 {
		fields := strings.Fields(strings.TrimSpace(lines[0]))
		if len(fields) == 1 && isValidSHA256Hex(fields[0]) {
			return strings.ToLower(fields[0])
		}
	}
	for _, line := range lines {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 2 || !isValidSHA256Hex(fields[0]) {
			continue
		}
		target := strings.TrimPrefix(fields[1], "*")
		target = filepath.Base(strings.ReplaceAll(target, "\\", "/"))
		if target == assetName {
			return strings.ToLower(fields[0])
		}
	}
	return ""
}

func normalizeReleaseVersion(tag, tagPrefix string) string {
	v := strings.TrimSpace(tag)
	if tagPrefix != "" && strings.HasPrefix(v, tagPrefix) {
		v = strings.TrimPrefix(v, tagPrefix)
	}
	if idx := strings.LastIndex(v, "@"); idx >= 0 && idx < len(v)-1 {
		v = v[idx+1:]
	}
	v = strings.TrimPrefix(v, "v")
	if cleaned := sanitizeInstalledVersion(v); cleaned != "" {
		return cleaned
	}
	return strings.TrimPrefix(strings.TrimSpace(tag), "v")
}

func (p *GitHubReleaseProvider) latestReleaseFromAPI(ctx context.Context, spec ToolSpec) (ReleaseInfo, error) {
	base := strings.TrimRight(strings.TrimSpace(p.APIBaseURL), "/")
	if base == "" {
		base = "https://api.github.com"
	}

	var latestFallback ReleaseInfo
	var latestErr error

	// 1. Check /releases/latest when no tag prefix filter is required.
	if spec.ReleaseTagPrefix == "" {
		canonical := fmt.Sprintf("%s/repos/%s/releases/latest", base, spec.GitHubRepo)
		body, status, err := p.githubAPIRequest(ctx, canonical, spec.ID)
		if err == nil {
			var payload githubReleasePayload
			if decodeErr := json.Unmarshal(body, &payload); decodeErr == nil {
				if info, ok := p.releaseInfoFromPayload(ctx, payload, spec); ok {
					if info.Asset != nil {
						return info, nil
					}
					latestFallback = info
				}
			} else {
				latestErr = fmt.Errorf("decode github release for %s: %w", spec.ID, decodeErr)
			}
		} else {
			latestErr = err
			// If rate-limited or network error, let web fallback take over immediately
			// rather than wasting another rate-limited API call.
			if status == http.StatusTooManyRequests || status == http.StatusForbidden || status == 0 {
				return ReleaseInfo{}, latestErr
			}
		}
	}

	// 2. Scan recent releases when ReleaseTagPrefix is set OR when /releases/latest
	// returned 404 or had no matching downloadable asset for this platform.
	listURL := fmt.Sprintf("%s/repos/%s/releases?per_page=30", base, spec.GitHubRepo)
	body, _, listErr := p.githubAPIRequest(ctx, listURL, spec.ID)
	if listErr == nil {
		var releases []githubReleasePayload
		if decodeErr := json.Unmarshal(body, &releases); decodeErr == nil {
			var prereleaseMatch *ReleaseInfo
			for _, rel := range releases {
				if rel.Draft {
					continue
				}
				info, ok := p.releaseInfoFromPayload(ctx, rel, spec)
				if !ok {
					continue
				}
				if latestFallback.Version == "" && !rel.Prerelease {
					latestFallback = info
				}
				if info.Asset != nil {
					if !rel.Prerelease {
						return info, nil
					}
					if prereleaseMatch == nil {
						cp := info
						prereleaseMatch = &cp
					}
				}
			}
			if prereleaseMatch != nil {
				return *prereleaseMatch, nil
			}
		}
	}

	if latestFallback.Version != "" {
		return latestFallback, nil
	}
	if latestErr != nil {
		return ReleaseInfo{}, latestErr
	}
	if listErr != nil {
		return ReleaseInfo{}, listErr
	}
	return ReleaseInfo{}, fmt.Errorf("github releases for %s returned no matching release", spec.ID)
}

var (
	githubExpandedAssetHrefRe = regexp.MustCompile(`href="([^"]+/releases/download/[^"]+)"`)
	githubReleaseTagHrefRe    = regexp.MustCompile(`href="[^"]+/releases/tag/([^"/?#]+)"`)
)

func (p *GitHubReleaseProvider) fetchGitHubWebPage(ctx context.Context, canonical string, headers http.Header, maxBytes int64) ([]byte, string, int, error) {
	candidates := []string{canonical}
	if p.MirrorPrefix != nil {
		if mirrored := ApplyGitHubMirror(canonical, p.MirrorPrefix()); mirrored != "" && mirrored != canonical {
			candidates = []string{mirrored, canonical}
		}
	}
	webBase := p.WebBaseURL
	if webBase == "" {
		webBase = canonical
	}
	allowed := p.webAllowedHosts(webBase)
	var lastErr error
	for _, endpoint := range candidates {
		resp, err := doHTTPGetWithAllowedHosts(ctx, p.httpClient(), endpoint, headers, allowed)
		if err != nil {
			lastErr = err
			if ctx.Err() != nil {
				return nil, "", 0, lastErr
			}
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
		finalURL := ""
		if resp.Request != nil && resp.Request.URL != nil {
			finalURL = resp.Request.URL.String()
		}
		status := resp.StatusCode
		_ = resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		if status >= 200 && status < 400 {
			return body, finalURL, status, nil
		}
		lastErr = fmt.Errorf("HTTP %d", status)
	}
	return nil, "", 0, lastErr
}

func (p *GitHubReleaseProvider) latestReleaseFromWeb(ctx context.Context, spec ToolSpec, webBase string) (ReleaseInfo, error) {
	headers := http.Header{
		"Accept":     {"text/html,application/xhtml+xml"},
		"User-Agent": {"NativeIDEA"},
	}
	goos, goarch := p.targetOSArch()
	resolveTag := func(tag string) (ReleaseInfo, error) {
		expandedURL := fmt.Sprintf("%s/%s/releases/expanded_assets/%s", webBase, spec.GitHubRepo, url.PathEscape(tag))
		expHTML, _, _, err := p.fetchGitHubWebPage(ctx, expandedURL, headers, 2*1024*1024)
		if err != nil {
			return ReleaseInfo{}, fmt.Errorf("expanded assets (%s%s): %w", expandedURL, p.proxyRouteSuffix(ctx, expandedURL), err)
		}
		assets := parseExpandedReleaseAssets(string(expHTML), webBase)
		version := normalizeReleaseVersion(tag, spec.ReleaseTagPrefix)
		selected := selectBestPlatformAsset(assets, version, spec, goos, goarch)
		if selected != nil && selected.SHA256 == "" && ctx != nil {
			if sha := p.resolveCompanionSHA256(ctx, assets, selected); sha != "" {
				selected.SHA256 = sha
			}
		}
		return ReleaseInfo{
			Version:    version,
			Prerelease: isPrereleaseVersion(version),
			Asset:      selected,
		}, nil
	}

	var fallback ReleaseInfo
	tried := make(map[string]struct{}, 8)

	// 1. Check /releases/latest redirect first when no tag prefix filter is required.
	if spec.ReleaseTagPrefix == "" {
		latestURL := fmt.Sprintf("%s/%s/releases/latest", webBase, spec.GitHubRepo)
		if bodyBytes, finalURL, _, err := p.fetchGitHubWebPage(ctx, latestURL, headers, 512*1024); err == nil {
			tag := extractReleaseTagFromURL(finalURL)
			if tag == "" {
				if m := githubReleaseTagHrefRe.FindSubmatch(bodyBytes); len(m) == 2 {
					tag = html.UnescapeString(string(m[1]))
				}
			}
			if tag != "" {
				tried[tag] = struct{}{}
				info, err := resolveTag(tag)
				if err == nil {
					if info.Asset != nil {
						return info, nil
					}
					fallback = info
				}
			}
		} else if ctx.Err() != nil {
			return ReleaseInfo{}, fmt.Errorf("web release check (%s%s): %w", latestURL, p.proxyRouteSuffix(ctx, latestURL), err)
		}
	}

	// 2. Scan recent tags from /releases when ReleaseTagPrefix is configured or /releases/latest lacked a matching asset.
	releasesURL := fmt.Sprintf("%s/%s/releases", webBase, spec.GitHubRepo)
	listHTML, _, _, listErr := p.fetchGitHubWebPage(ctx, releasesURL, headers, 1024*1024)
	if listErr == nil {
		matches := githubReleaseTagHrefRe.FindAllSubmatch(listHTML, -1)
		checked := 0
		for _, m := range matches {
			if len(m) != 2 || checked >= 8 {
				break
			}
			tag := strings.TrimSpace(html.UnescapeString(string(m[1])))
			if unescaped, err := url.PathUnescape(tag); err == nil {
				tag = strings.TrimSpace(unescaped)
			}
			if tag == "" {
				continue
			}
			if _, dup := tried[tag]; dup {
				continue
			}
			if spec.ReleaseTagPrefix != "" && !strings.HasPrefix(tag, spec.ReleaseTagPrefix) {
				continue
			}
			tried[tag] = struct{}{}
			checked++
			info, err := resolveTag(tag)
			if err != nil {
				if ctx.Err() != nil {
					return ReleaseInfo{}, err
				}
				continue
			}
			if fallback.Version == "" {
				fallback = info
			}
			if info.Asset != nil {
				return info, nil
			}
		}
	}

	if fallback.Version != "" {
		return fallback, nil
	}
	if listErr != nil {
		return ReleaseInfo{}, fmt.Errorf("web releases list (%s%s): %w", releasesURL, p.proxyRouteSuffix(ctx, releasesURL), listErr)
	}
	return ReleaseInfo{}, fmt.Errorf("could not determine latest release tag for %s", spec.GitHubRepo)
}

func extractReleaseTagFromURL(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u == nil {
		return ""
	}
	const marker = "/releases/tag/"
	idx := strings.Index(u.Path, marker)
	if idx < 0 {
		return ""
	}
	tag := strings.Trim(u.Path[idx+len(marker):], "/")
	if slash := strings.IndexByte(tag, '/'); slash >= 0 {
		tag = tag[:slash]
	}
	if unescaped, err := url.PathUnescape(tag); err == nil {
		tag = unescaped
	}
	return strings.TrimSpace(tag)
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "localhost" || h == "127.0.0.1" || h == "::1" {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func validateDownloadURL(rawURL string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed == nil || parsed.Host == "" {
		return nil, fmt.Errorf("%w: %q", ErrInvalidDownloadURL, rawURL)
	}
	scheme := strings.ToLower(parsed.Scheme)
	switch scheme {
	case "https":
		return parsed, nil
	case "http":
		if isLoopbackHost(parsed.Hostname()) {
			return parsed, nil
		}
		return nil, fmt.Errorf("%w: non-loopback http URL rejected (%q)", ErrInvalidDownloadURL, rawURL)
	default:
		return nil, fmt.Errorf("%w: unsupported scheme %q", ErrInvalidDownloadURL, parsed.Scheme)
	}
}

func isValidSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// SafeRedirectPolicy enforces HTTPS on non-loopback hosts, blocks HTTPS-to-HTTP
// downgrades and unsupported schemes, and strips Authorization headers across hosts.
func SafeRedirectPolicy(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if req == nil || req.URL == nil {
		return ErrInvalidDownloadURL
	}
	if _, err := validateDownloadURL(req.URL.String()); err != nil {
		return err
	}
	if len(via) > 0 && via[len(via)-1] != nil && via[len(via)-1].URL != nil {
		prevScheme := strings.ToLower(via[len(via)-1].URL.Scheme)
		nextScheme := strings.ToLower(req.URL.Scheme)
		if prevScheme == "https" && nextScheme != "https" {
			return fmt.Errorf("%w: refused https-to-%s redirect to %q", ErrInvalidDownloadURL, nextScheme, req.URL.String())
		}
		if via[0] != nil && via[0].URL != nil && !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
			req.Header.Del("Authorization")
			req.Header.Del("Cookie")
			req.Header.Del("Proxy-Authorization")
		}
	}
	return nil
}

func appendAllowedHost(allowed []string, host string) []string {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return allowed
	}
	for _, existing := range allowed {
		if strings.EqualFold(existing, h) {
			return allowed
		}
	}
	return append(allowed, h)
}

func appendAllowedHosts(allowed []string, more []string) []string {
	for _, h := range more {
		allowed = appendAllowedHost(allowed, h)
	}
	return allowed
}

// allowedHostsForSpecDownload computes the strict per-channel artifact host
// allowlist for downloading spec (including explicitly configured mirrors,
// provider hosts, and Manager allowedDownloadHosts). It NEVER auto-trusts
// unconfigured loopback or arbitrary hosts from incoming release metadata (P1-G).
func (m *Manager) allowedHostsForSpecDownload(spec ToolSpec, _ string) []string {
	var allowed []string

	var collectProvider func(p ReleaseProvider)
	collectProvider = func(p ReleaseProvider) {
		if p == nil {
			return
		}
		if hp, ok := p.(AllowedDownloadHostsProvider); ok {
			for _, h := range hp.AllowedDownloadHosts() {
				if strings.Contains(h, "://") {
					allowed = appendAllowedHost(allowed, allowedHostFromBaseURL(h))
				} else {
					allowed = appendAllowedHost(allowed, strings.ToLower(strings.TrimSpace(h)))
				}
			}
		}
		switch v := p.(type) {
		case *CompositeReleaseProvider:
			collectProvider(v.GitHub)
			collectProvider(v.OpenVSX)
			collectProvider(v.Maven)
			collectProvider(v.HashiCorp)
			collectProvider(v.Eclipse)
			collectProvider(v.Zig)
			collectProvider(v.NPM)
			collectProvider(v.PyPI)
			collectProvider(v.GoProxy)
		case *GitHubReleaseProvider:
			if spec.GitHubRepo != "" {
				allowed = appendAllowedHosts(allowed, v.artifactAllowedHosts())
			}
		case *OpenVSXReleaseProvider:
			if spec.OpenVSXExtension != "" {
				allowed = appendAllowedHosts(allowed, v.artifactAllowedHosts())
			}
		case *MavenCentralProvider:
			if spec.MavenCoordinate != "" {
				allowed = appendAllowedHosts(allowed, v.allowedHosts())
			}
		case *HashiCorpReleaseProvider:
			if spec.HashiCorpProduct != "" {
				allowed = appendAllowedHosts(allowed, v.allowedHosts())
			}
		case *EclipseJDTLSProvider:
			if spec.EclipseJDTLS {
				allowed = appendAllowedHosts(allowed, v.allowedHosts())
			}
		case *ZigReleaseProvider:
			if spec.ZigDownloadIndex {
				allowed = appendAllowedHosts(allowed, v.allowedHosts())
			}
		case *NPMRegistryProvider:
			if spec.PackageInstall != nil && len(spec.PackageInstall.NPMPackages) > 0 {
				allowed = appendAllowedHosts(allowed, v.artifactAllowedHosts())
			}
		case *PyPIReleaseProvider:
			if spec.PackageInstall != nil && len(spec.PackageInstall.PipPackages) > 0 {
				allowed = appendAllowedHosts(allowed, v.artifactAllowedHosts())
			}
		}
	}
	if m != nil {
		collectProvider(m.provider)
		if m.mirrorPrefix != nil {
			allowed = appendAllowedHost(allowed, allowedHostFromBaseURL(m.mirrorPrefix()))
		}
		allowed = appendAllowedHosts(allowed, m.allowedDownloadHosts)
	}

	// Derive channel defaults from ToolSpec when no built-in provider matched.
	if len(allowed) == 0 {
		if spec.GitHubRepo != "" {
			allowed = appendAllowedHosts(allowed, []string{
				"github.com", "api.github.com", "objects.githubusercontent.com",
				"release-assets.githubusercontent.com", "codeload.github.com",
				"github-releases.githubusercontent.com",
			})
		}
		if spec.OpenVSXExtension != "" {
			allowed = appendAllowedHosts(allowed, []string{"open-vsx.org", "cdn.open-vsx.org", "storage.googleapis.com"})
		}
		if spec.MavenCoordinate != "" {
			allowed = appendAllowedHosts(allowed, []string{"repo1.maven.org", "repo.maven.apache.org"})
		}
		if spec.HashiCorpProduct != "" {
			allowed = appendAllowedHost(allowed, "releases.hashicorp.com")
		}
		if spec.EclipseJDTLS {
			allowed = appendAllowedHosts(allowed, []string{"download.eclipse.org", "www.eclipse.org", "archive.eclipse.org"})
		}
		if spec.ZigDownloadIndex {
			allowed = appendAllowedHost(allowed, "ziglang.org")
		}
	}
	return allowed
}

func allowedHostFromBaseURL(rawBase string) string {
	u, err := url.Parse(strings.TrimSpace(rawBase))
	if err != nil || u == nil || u.Host == "" {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(u.Host))
}

func hostMatchesAllowlist(u *url.URL, allowed []string) bool {
	if u == nil || u.Host == "" {
		return false
	}
	hostPort := strings.ToLower(strings.TrimSpace(u.Host))
	hostname := strings.ToLower(strings.TrimSpace(u.Hostname()))
	for _, entry := range allowed {
		e := strings.ToLower(strings.TrimSpace(entry))
		if e == "" {
			continue
		}
		if strings.HasPrefix(e, ".") {
			if strings.HasSuffix(hostname, e) {
				return true
			}
			continue
		}
		if strings.Contains(e, ":") {
			if hostPort == e {
				return true
			}
			continue
		}
		// Entries without an explicit port match exact hostname (never matching
		// a different loopback port if an explicit loopback host:port was configured).
		if hostname == e {
			return true
		}
	}
	return false
}

func isAllowedExpandedAssetURL(u, baseURL *url.URL) bool {
	if u == nil || u.Host == "" {
		return false
	}
	if _, err := validateDownloadURL(u.String()); err != nil {
		return false
	}
	if baseURL != nil && strings.EqualFold(u.Scheme, baseURL.Scheme) && strings.EqualFold(u.Host, baseURL.Host) {
		return true
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "github.com" || strings.HasSuffix(host, ".githubusercontent.com")
}

func parseExpandedReleaseAssets(htmlBody, webBase string) []releaseCandidateAsset {
	base := strings.TrimRight(strings.TrimSpace(webBase), "/")
	baseURL, _ := url.Parse(base)
	matches := githubExpandedAssetHrefRe.FindAllStringSubmatch(htmlBody, -1)
	seen := make(map[string]struct{}, len(matches))
	assets := make([]releaseCandidateAsset, 0, len(matches))
	for _, m := range matches {
		if len(m) != 2 {
			continue
		}
		href := strings.TrimSpace(html.UnescapeString(m[1]))
		if href == "" || strings.HasPrefix(href, "//") {
			continue
		}
		fullURL := href
		if strings.HasPrefix(href, "/") {
			if base == "" {
				continue
			}
			fullURL = base + href
		}
		u, err := url.Parse(fullURL)
		if err != nil || !isAllowedExpandedAssetURL(u, baseURL) {
			continue
		}
		if _, dup := seen[fullURL]; dup {
			continue
		}
		seen[fullURL] = struct{}{}
		name := filepath.Base(u.Path)
		if unescaped, err := url.PathUnescape(name); err == nil {
			name = unescaped
		}
		if name == "" || name == "." || name == "/" {
			continue
		}
		assets = append(assets, releaseCandidateAsset{Name: name, URL: fullURL})
	}
	return assets
}

func doHTTPGetWithRetry(ctx context.Context, client *http.Client, targetURL string, headers http.Header) (*http.Response, error) {
	return doHTTPGetWithAllowedHosts(ctx, client, targetURL, headers, nil)
}

// doHTTPGetWithAllowedHosts performs a GET request with SafeRedirectPolicy and,
// when allowedHosts is non-empty, strictly enforces that BOTH the initial URL
// and EVERY HTTP redirect hop stay within allowedHosts while stripping
// sensitive headers across hosts.
func doHTTPGetWithAllowedHosts(ctx context.Context, client *http.Client, targetURL string, headers http.Header, allowedHosts []string) (*http.Response, error) {
	parsed, err := validateDownloadURL(targetURL)
	if err != nil {
		return nil, err
	}
	if len(allowedHosts) > 0 && !hostMatchesAllowlist(parsed, allowedHosts) {
		return nil, fmt.Errorf("%w: host %q is not in channel allowlist", ErrInvalidDownloadURL, parsed.Host)
	}
	checkRedirect := func(req *http.Request, via []*http.Request) error {
		if err := SafeRedirectPolicy(req, via); err != nil {
			return err
		}
		if len(allowedHosts) > 0 && !hostMatchesAllowlist(req.URL, allowedHosts) {
			return fmt.Errorf("%w: refused redirect to disallowed host %q", ErrInvalidDownloadURL, req.URL.Host)
		}
		return nil
	}
	if client == nil {
		client = &http.Client{CheckRedirect: checkRedirect}
	} else {
		copied := *client
		origCheck := client.CheckRedirect
		copied.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if err := checkRedirect(req, via); err != nil {
				return err
			}
			if origCheck != nil {
				return origCheck(req, via)
			}
			return nil
		}
		client = &copied
	}
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "NativeIDEA")
		for k, vals := range headers {
			req.Header[k] = append([]string(nil), vals...)
		}
		resp, err := client.Do(req)
		if err == nil {
			return resp, nil
		}
		lastErr = err
		if ctx.Err() != nil || !isRetryableProxyNetworkError(err) {
			break
		}
	}
	return nil, lastErr
}

func isRetryableProxyNetworkError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unexpected eof") ||
		strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "eof")
}

func selectBestPlatformAsset(assets []releaseCandidateAsset, version string, spec ToolSpec, goos, goarch string) *ReleaseAsset {
	bestScore := -1
	var best releaseCandidateAsset
	for _, a := range assets {
		score := scorePlatformAssetForSpec(a.Name, spec, goos, goarch)
		if score > bestScore {
			bestScore = score
			best = a
		} else if score >= 0 && score == bestScore && preferTiedAssetName(a.Name, best.Name) {
			best = a
		}
	}
	if bestScore < 0 {
		return nil
	}
	return &ReleaseAsset{
		Version:    version,
		URL:        best.URL,
		SHA256:     best.SHA256,
		BinaryName: spec.BinaryName,
	}
}

func preferTiedAssetName(candidate, current string) bool {
	if len(candidate) != len(current) {
		// Prefer shorter names (e.g., tinymist-aarch64-... over tinymist-extra-aarch64-...)
		return len(candidate) < len(current)
	}
	// Same length (e.g., erlang_ls-linux-27.tar.gz vs erlang_ls-linux-25.tar.gz): prefer higher version string.
	return candidate > current
}

func scorePlatformAsset(name, goos, goarch string) int {
	return scorePlatformAssetForSpec(name, ToolSpec{}, goos, goarch)
}

func scorePlatformAssetForSpec(name string, spec ToolSpec, goos, goarch string) int {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return -1
	}

	for _, badSuffix := range []string{
		".sha256", ".sha512", ".sha1", ".md5", ".sha256sum", ".sha512sum",
		".sig", ".asc", ".minisig", ".idsig", ".pem", ".pub",
		".json", ".jsonl", ".txt", ".md", ".sbom", ".spdx", ".cdx",
		".deb", ".rpm", ".apk", ".aar", ".aab", ".msi", ".dmg", ".pkg", ".whl",
		".appimage", ".pdb", ".dsym", ".dwp", ".zst", ".tar.zst", ".tar.bz2", ".tbz", ".7z",
		".bsdiff", ".debug", ".ps1", ".sh", ".tpz", ".nupkg", ".exe.zip.sha256",
	} {
		if strings.HasSuffix(lower, badSuffix) {
			return -1
		}
	}

	isVSIX := strings.HasSuffix(lower, ".vsix")
	if isVSIX && !spec.AllowVSIX {
		return -1
	}
	isPhar := strings.HasSuffix(lower, ".phar")
	if isPhar && !spec.AllowPhar {
		return -1
	}
	isJar := strings.HasSuffix(lower, ".jar")
	if isJar {
		if !spec.AllowJarFallback {
			return -1
		}
		if strings.Contains(lower, "-javadoc.") || strings.Contains(lower, "-sources.") || strings.Contains(lower, "eclipse-plugin") {
			return -1
		}
	}

	for _, badSubstr := range []string{
		"source", ".src.", "-src.", "_src.",
		"debug-info", "debug-symbols", "debug_symbols",
		"docs-tool", "-viewer-", "indexing_tools", "web_editor", "export_templates",
		"doxygen", "man_pages", "test-suite", "bootstrap",
		"figma-plugin", "completions", "omnisharp.http", "-mono_", "_mono_",
		"wasm32", "wasip", "submodules",
	} {
		if strings.Contains(lower, badSubstr) {
			return -1
		}
	}

	// Enforce explicit AssetPrefix when configured on a monorepo/multi-tool release.
	prefixBonus := 0
	if pfx := strings.ToLower(strings.TrimSpace(spec.AssetPrefix)); pfx != "" {
		if hasTokenPrefix(lower, pfx) {
			prefixBonus = 30
		} else {
			return -1
		}
	} else {
		for _, cand := range []string{spec.BinaryName, spec.ID} {
			cl := strings.ToLower(strings.TrimSpace(cand))
			if cl != "" && hasTokenPrefix(lower, cl) {
				prefixBonus = 10
				break
			}
		}
	}

	// Reject alpine and mobile Android archives explicitly (even when combined with "linux", e.g. linux-alpine / linux-android).
	if strings.Contains(lower, "alpine") {
		return -1
	}
	if goos != "android" && strings.Contains(lower, "android") {
		return -1
	}

	osGroups := map[string][]string{
		"darwin":  {"darwin", "apple", "macos", "osx", "-mac-", "_mac_", "-mac.", "_mac."},
		"linux":   {"linux"},
		"windows": {"windows", "win32", "win64", "pc-windows", "mingw64", "mingw32", "mingw", "-win-", "_win_", ".win-", ".win_"},
		"freebsd": {"freebsd"},
		"openbsd": {"openbsd"},
		"netbsd":  {"netbsd"},
		"android": {"android"},
		"alpine":  {"alpine"},
	}
	archGroups := map[string][]string{
		"arm64": {"arm64", "aarch64", "aarch_64"},
		"amd64": {"amd64", "x86_64", "x86-64", "x64", "64bit", "win64", "mingw64"},
		"386":   {"i686", "i386", "ia32", "x86", "386", "32bit", "x86_32", "mingw32"},
		"arm":   {"armv7", "armv6", "armhf", "arm32"},
		"s390x": {"s390x"},
		"ppc64": {"ppc64", "ppc64le"},
		"riscv": {"riscv64", "riscv32"},
		"loong": {"loongarch64"},
	}
	hasAny := func(tokens []string) bool {
		for _, tok := range tokens {
			if strings.Contains(lower, tok) {
				return true
			}
		}
		return false
	}
	hasArchGroup := func(group string) bool {
		for _, tok := range archGroups[group] {
			if matchesArchToken(lower, tok) {
				return true
			}
		}
		return false
	}

	matchesTargetOS := hasAny(osGroups[goos])
	if !matchesTargetOS && goos == "darwin" && (strings.HasSuffix(lower, "-mac") || strings.HasSuffix(lower, "_mac")) {
		matchesTargetOS = true
	}
	if !matchesTargetOS && goos != "darwin" && goos != "linux" && goos != "windows" {
		matchesTargetOS = strings.Contains(lower, goos)
	}
	matchesOtherOS := false
	for k, toks := range osGroups {
		if k == goos {
			continue
		}
		if hasAny(toks) {
			matchesOtherOS = true
			break
		}
	}
	// Bare Windows executables like marksman.exe have no OS keyword other than .exe.
	if !matchesTargetOS && !matchesOtherOS && strings.HasSuffix(lower, ".exe") {
		if goos == "windows" {
			matchesTargetOS = true
		} else {
			matchesOtherOS = true
		}
	}
	if matchesOtherOS && !matchesTargetOS {
		return -1
	}

	matchesTargetArch := hasArchGroup(goarch)
	if !matchesTargetArch && goarch != "arm64" && goarch != "amd64" {
		matchesTargetArch = matchesArchToken(lower, goarch)
	}
	matchesAMD64 := hasArchGroup("amd64")
	matchesNonAMD64OtherArch := false
	matchesOtherArch := false
	for k := range archGroups {
		if k == goarch {
			continue
		}
		if hasArchGroup(k) {
			matchesOtherArch = true
			if k != "amd64" {
				matchesNonAMD64OtherArch = true
			}
		}
	}
	allowWinArm64X64Fallback := goos == "windows" && goarch == "arm64" && matchesTargetOS && matchesAMD64 && !matchesNonAMD64OtherArch
	if matchesOtherArch && !matchesTargetArch && !allowWinArm64X64Fallback {
		return -1
	}

	isArchive := strings.HasSuffix(lower, ".zip") ||
		strings.HasSuffix(lower, ".tar.gz") ||
		strings.HasSuffix(lower, ".tgz") ||
		strings.HasSuffix(lower, ".tar.xz") ||
		strings.HasSuffix(lower, ".txz") ||
		isVSIX

	score := 0
	switch {
	case matchesTargetOS && matchesTargetArch:
		score = 100
	case matchesTargetOS && !matchesOtherArch && (goos == "darwin" || strings.Contains(lower, "universal")):
		// Universal macOS binaries/archives like marksman-macos or clangd-mac-23.1.0.zip.
		score = 60
	case matchesTargetOS && !matchesOtherArch && goarch == "amd64":
		// OS-tagged x86_64 archives without explicit arch suffix (clangd-linux-23.1.0.zip, sqls-linux, erlang_ls-linux, marksman.exe, lemminx-win32.zip).
		score = 55
	case matchesTargetOS && !matchesOtherArch && goos == "windows" && goarch == "arm64":
		// Arch-less Windows binaries/archives (marksman.exe, lemminx-win32.zip, clangd-windows-*.zip, sqls-windows-*.zip) on Windows ARM64.
		score = 45
	case !matchesTargetOS && !matchesOtherOS && !matchesTargetArch && !matchesOtherArch && isPhar:
		score = 25
	case !matchesTargetOS && !matchesOtherOS && !matchesTargetArch && !matchesOtherArch && isArchive:
		// Platform-independent JVM/script/VSIX archives like kotlin-language-server's server.zip, js-debug-dap.tar.gz, php-debug.vsix.
		score = 20
	case !matchesTargetOS && !matchesOtherOS && !matchesTargetArch && !matchesOtherArch && isJar:
		score = 15
		if pat := strings.ToLower(strings.TrimSpace(spec.JarEntryPattern)); pat != "" && strings.Contains(lower, pat) {
			score += 8
		} else if strings.Contains(lower, "all-deps") || strings.Contains(lower, "with-dependencies") || strings.Contains(lower, "standalone") || strings.Contains(lower, "uber") {
			score += 5
		}
	case allowWinArm64X64Fallback:
		// Windows 11 ARM64 runs x64 binaries natively via Prism when no ARM64 or platform-independent JVM artifact exists.
		score = 12
	default:
		return -1
	}

	score += prefixBonus

	switch {
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		score += 15
	case strings.HasSuffix(lower, ".zip"):
		score += 15
	case strings.HasSuffix(lower, ".tar.xz"), strings.HasSuffix(lower, ".txz"):
		score += 14
	case isVSIX:
		score += 13
	case strings.HasSuffix(lower, ".gz"):
		score += 12
	default:
		score += 10
	}
	if goos == "linux" {
		if strings.Contains(lower, "gnu") {
			score += 2
		}
		if strings.Contains(lower, "bionic") {
			score -= 3
		} else if strings.Contains(lower, "musl") {
			score -= 1
		}
	}
	if goos == "windows" && strings.Contains(lower, "msvc") {
		score += 2
	}
	return score
}

func matchesArchToken(lower, tok string) bool {
	if tok != "386" && tok != "x86" {
		return strings.Contains(lower, tok)
	}
	isDelim := func(b byte) bool {
		return b == '-' || b == '_' || b == '.'
	}
	for start := 0; start < len(lower); {
		idx := strings.Index(lower[start:], tok)
		if idx < 0 {
			return false
		}
		pos := start + idx
		end := pos + len(tok)
		start = pos + 1

		// Left boundary check: for numeric "386", require '-' or '_' (not '.' as in version 1.386.0).
		if pos > 0 {
			prev := lower[pos-1]
			if tok == "386" {
				if prev != '-' && prev != '_' {
					continue
				}
			} else if !isDelim(prev) {
				continue
			}
		}
		// Right boundary check.
		if end < len(lower) {
			next := lower[end]
			if !isDelim(next) {
				continue
			}
			// Do not match "x86" inside "x86_64" or "x86-64".
			if tok == "x86" && (strings.HasPrefix(lower[end:], "_64") || strings.HasPrefix(lower[end:], "-64")) {
				continue
			}
			// For "386", avoid matching version segments like "-386.1" (dot followed by digit).
			if tok == "386" && next == '.' && end+1 < len(lower) && lower[end+1] >= '0' && lower[end+1] <= '9' {
				continue
			}
		}
		return true
	}
	return false
}

func hasTokenPrefix(name, prefix string) bool {
	if !strings.HasPrefix(name, prefix) {
		return false
	}
	if len(name) == len(prefix) {
		return true
	}
	next := name[len(prefix)]
	return next == '-' || next == '_' || next == '.'
}
