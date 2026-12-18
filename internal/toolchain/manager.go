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
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultUpdateCheckInterval = 24 * time.Hour
	maxArchiveFileBytes        = 512 << 20 // 512 MiB safety cap per file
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

// WithUpdateCheckInterval overrides the quiet update-check throttle window (default 24h).
func WithUpdateCheckInterval(d time.Duration) Option {
	return func(m *Manager) {
		if d > 0 {
			m.checkInterval = d
		}
	}
}

// WithLookPath overrides system PATH lookup (useful for deterministic tests).
func WithLookPath(fn func(string) (string, error)) Option {
	return func(m *Manager) {
		if fn != nil {
			m.lookPath = fn
		}
	}
}

// Manager coordinates discovery and versioned managed installs under <appDataDir>/tools.
type Manager struct {
	toolsDir       string
	httpClient     *http.Client
	mirrorPrefix   func() string
	provider       ReleaseProvider
	customProvider bool
	now            func() time.Time
	checkInterval  time.Duration
	lookPath       func(string) (string, error)
	commandEnvFn   func(ctx context.Context) []string
	proxyRouteFn   func(ctx context.Context, rawURL string) string

	mu           sync.Mutex
	stateVersion atomic.Uint64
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
func NewManager(appDataDir string, opts ...Option) *Manager {
	m := &Manager{
		toolsDir:      filepath.Join(appDataDir, "tools"),
		httpClient:    &http.Client{Timeout: 5 * time.Minute},
		now:           time.Now,
		checkInterval: defaultUpdateCheckInterval,
		lookPath:      exec.LookPath,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	if m.provider == nil {
		m.provider = &GitHubReleaseProvider{
			Client:       m.httpClient,
			MirrorPrefix: m.mirrorPrefix,
			ProxyRoute:   m.proxyRouteFn,
		}
	}
	return m
}

func (m *Manager) commandEnv(ctx context.Context) []string {
	if m != nil && m.commandEnvFn != nil {
		return m.commandEnvFn(ctx)
	}
	return os.Environ()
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
	if err := validateSegment(toolID); err != nil {
		return "", fmt.Errorf("%w: %q", ErrInvalidToolID, toolID)
	}
	return filepath.Join(m.toolsDir, toolID), nil
}

// State reads tools/<tool-id>/state.json. If no state file exists, an empty ToolState is returned.
func (m *Manager) State(toolID string) (ToolState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.readStateLocked(toolID)
}

func (m *Manager) readStateLocked(toolID string) (ToolState, error) {
	dir, err := m.ToolDir(toolID)
	if err != nil {
		return ToolState{}, err
	}
	data, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ToolState{ToolID: toolID}, nil
		}
		return ToolState{}, err
	}
	var state ToolState
	if err := json.Unmarshal(data, &state); err != nil {
		return ToolState{}, fmt.Errorf("decode toolchain state for %s: %w", toolID, err)
	}
	if state.ToolID == "" {
		state.ToolID = toolID
	}
	return state, nil
}

func (m *Manager) writeStateLocked(state ToolState) error {
	dir, err := m.ToolDir(state.ToolID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".state-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, filepath.Join(dir, "state.json")); err != nil {
		return err
	}
	ok = true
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

	// Custom mode only resolves an explicit custom path.
	if mode == ModeCustom {
		if path := resolveExplicitPath(opts.ProjectCustomPath); path != "" {
			return Resolution{
				Found: true, Path: path, Source: SourceCustom,
				ManagedState: state, Reason: "Project custom path",
			}
		}
		if path := resolveExplicitPath(opts.GlobalCustomPath); path != "" {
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
	if path := resolveExplicitPath(opts.ProjectCustomPath); path != "" {
		return Resolution{
			Found: true, Path: path, Source: SourceCustom,
			ManagedState: state, Reason: "Project custom path",
		}
	}
	// 2. Explicit global custom path
	if path := resolveExplicitPath(opts.GlobalCustomPath); path != "" {
		return Resolution{
			Found: true, Path: path, Source: SourceCustom,
			ManagedState: state, Reason: "Custom path",
		}
	}
	// 3. Project environment discovery (e.g. .venv/bin, node_modules/.bin)
	if !spec.PreferManaged && opts.ProjectRoot != "" {
		if path, rel := findInProjectEnv(opts.ProjectRoot, spec); path != "" {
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
	// 5. System PATH fallback
	if spec.BinaryName != "" {
		if path, err := m.lookPath(spec.BinaryName); err == nil && path != "" {
			return Resolution{
				Found: true, Path: path, Source: SourceSystemPATH,
				ManagedState: state, Reason: "Found on PATH",
			}
		}
	}
	return Resolution{Found: false, ManagedState: state, Reason: "Not installed"}
}

func (m *Manager) managedBinaryPath(spec ToolSpec, state ToolState) string {
	if state.ActiveVersion == "" {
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
	candidate := filepath.Join(dir, state.ActiveVersion, filepath.FromSlash(rel))
	if isExecutableFile(candidate) {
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

func findInProjectEnv(projectRoot string, spec ToolSpec) (string, string) {
	if projectRoot == "" || spec.BinaryName == "" {
		return "", ""
	}
	bin := platformBinaryName(spec.BinaryName)
	for _, relDir := range spec.ProjectEnvRelPaths {
		candidate := filepath.Join(projectRoot, filepath.FromSlash(relDir), bin)
		if isExecutableFile(candidate) {
			return candidate, relDir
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

// Install downloads, verifies SHA-256, unpacks to tools/<id>/<version>/, atomically
// updates state.json (shifting ActiveVersion to PreviousVersion), and prunes older versions.
// Any failure cleans up staging artifacts without touching ActiveVersion.
func (m *Manager) Install(ctx context.Context, spec ToolSpec, asset ReleaseAsset, progress func(InstallProgress)) (ToolState, error) {
	toolDir, err := m.ToolDir(spec.ID)
	if err != nil {
		return ToolState{}, err
	}
	if err := validateSegment(asset.Version); err != nil {
		return ToolState{}, fmt.Errorf("%w: %q", ErrInvalidVersion, asset.Version)
	}
	downloadURL := m.rewriteURL(asset.URL)
	parsedURL, err := url.Parse(downloadURL)
	if err != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") {
		return ToolState{}, fmt.Errorf("%w: %q", ErrInvalidDownloadURL, asset.URL)
	}
	if err := os.MkdirAll(toolDir, 0o755); err != nil {
		return ToolState{}, err
	}

	stagingDir, err := os.MkdirTemp(toolDir, ".staging-*")
	if err != nil {
		return ToolState{}, err
	}
	defer func() { _ = os.RemoveAll(stagingDir) }()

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

	// 1. Download into staging file while streaming SHA-256.
	// If a configured GitHub mirror prefix rewrote asset.URL and fails, fall back
	// to the canonical asset.URL once so broken mirrors never block downloads.
	report("downloading", 0, -1)
	candidates := []string{downloadURL}
	if canonical := strings.TrimSpace(asset.URL); canonical != "" && canonical != downloadURL {
		if cu, err := url.Parse(canonical); err == nil && (cu.Scheme == "http" || cu.Scheme == "https") {
			candidates = append(candidates, canonical)
		}
	}
	var resp *http.Response
	var lastErr error
	var usedURL string
	for _, candidateURL := range candidates {
		usedURL = candidateURL
		resp, lastErr = doHTTPGetWithRetry(ctx, m.httpClient, candidateURL, nil)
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
			if _, writeErr := outFile.Write(buf[:n]); writeErr != nil {
				_ = outFile.Close()
				return ToolState{}, writeErr
			}
			_, _ = hasher.Write(buf[:n])
			downloaded += int64(n)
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

	// 2. Verify SHA-256 checksum.
	report("verifying", downloaded, downloaded)
	actualSHA := hex.EncodeToString(hasher.Sum(nil))
	if expected := strings.ToLower(strings.TrimSpace(asset.SHA256)); expected != "" {
		if actualSHA != expected {
			return ToolState{}, fmt.Errorf("%w: got %s, want %s", ErrChecksumMismatch, actualSHA, expected)
		}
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
	switch format {
	case ArchiveZip:
		if err := unpackZip(archivePath, unpackDir); err != nil {
			return ToolState{}, err
		}
	case ArchiveTarGz:
		if err := unpackTarGz(archivePath, unpackDir); err != nil {
			return ToolState{}, err
		}
	case ArchiveGzip:
		dest := filepath.Join(unpackDir, binaryName)
		if err := unpackGzip(archivePath, dest); err != nil {
			return ToolState{}, err
		}
	default:
		dest := filepath.Join(unpackDir, binaryName)
		if err := os.Rename(archivePath, dest); err != nil {
			return ToolState{}, err
		}
		if err := os.Chmod(dest, 0o755); err != nil {
			return ToolState{}, err
		}
	}

	relBinary, err := locateUnpackedBinary(unpackDir, binaryName)
	if err != nil {
		return ToolState{}, err
	}
	if err := os.Chmod(filepath.Join(unpackDir, filepath.FromSlash(relBinary)), 0o755); err != nil {
		return ToolState{}, err
	}

	// 4. Atomically place version directory and update state.json.
	report("activating", downloaded, downloaded)
	return m.activateUnpacked(toolDir, stagingDir, unpackDir, spec.ID, asset.Version, relBinary, actualSHA)
}

func (m *Manager) activateUnpacked(toolDir, stagingDir, unpackDir, toolID, version, relBinary, actualSHA string) (ToolState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	prevState, err := m.readStateLocked(toolID)
	if err != nil {
		prevState = ToolState{ToolID: toolID}
	}

	versionDir := filepath.Join(toolDir, version)
	if prevState.ActiveVersion == version {
		// Reinstalling same version: swap via backup dir so we never lose a working binary.
		backupDir := filepath.Join(stagingDir, "prev-backup")
		if _, statErr := os.Stat(versionDir); statErr == nil {
			if err := os.Rename(versionDir, backupDir); err != nil {
				return ToolState{}, err
			}
		}
		if err := os.Rename(unpackDir, versionDir); err != nil {
			_ = os.Rename(backupDir, versionDir)
			return ToolState{}, err
		}
	} else {
		_ = os.RemoveAll(versionDir)
		if err := os.Rename(unpackDir, versionDir); err != nil {
			return ToolState{}, err
		}
	}

	nextState := prevState
	nextState.ToolID = toolID
	if prevState.ActiveVersion != "" && prevState.ActiveVersion != version {
		nextState.PreviousVersion = prevState.ActiveVersion
		nextState.PreviousBinary = prevState.ActiveBinary
		nextState.PreviousSHA256 = prevState.SHA256
	}
	nextState.ActiveVersion = version
	nextState.ActiveBinary = relBinary
	nextState.SHA256 = actualSHA
	nextState.InstalledAt = m.now().UTC()
	if nextState.LatestAvailableVersion == version {
		nextState.LatestAvailableDownload = nil
	}
	if err := m.writeStateLocked(nextState); err != nil {
		return ToolState{}, err
	}
	m.pruneOldVersionsLocked(toolDir, nextState)
	return nextState, nil
}

// InstallLatest queries the configured ReleaseProvider and installs the latest release,
// or uses an isolated package-manager install (with active proxy env vars) for tools
// that do not publish standalone platform binaries on GitHub Releases.
func (m *Manager) InstallLatest(ctx context.Context, spec ToolSpec, progress func(InstallProgress)) (ToolState, error) {
	if !m.customProvider && spec.PackageInstall != nil && (spec.PackageInstall.PreferPackage || spec.GitHubRepo == "") {
		return m.installFromPackage(ctx, spec, progress)
	}
	if m.provider == nil {
		if spec.PackageInstall != nil {
			return m.installFromPackage(ctx, spec, progress)
		}
		return ToolState{}, ErrNoReleaseProvider
	}
	info, err := m.provider.LatestRelease(ctx, spec)
	if err != nil {
		if !m.customProvider && spec.PackageInstall != nil && ctx.Err() == nil {
			if state, pkgErr := m.installFromPackage(ctx, spec, progress); pkgErr == nil {
				return state, nil
			}
		}
		return ToolState{}, err
	}
	if info.Asset == nil {
		if !m.customProvider && spec.PackageInstall != nil {
			return m.installFromPackage(ctx, spec, progress)
		}
		return ToolState{}, fmt.Errorf("release %s for %s has no downloadable asset", info.Version, spec.ID)
	}
	asset := *info.Asset
	if asset.Version == "" {
		asset.Version = info.Version
	}
	return m.Install(ctx, spec, asset, progress)
}

// Rollback switches ActiveVersion back to PreviousVersion (1-click rollback)
// and atomically updates state.json.
func (m *Manager) Rollback(toolID string) (ToolState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	state, err := m.readStateLocked(toolID)
	if err != nil {
		return ToolState{}, err
	}
	if state.PreviousVersion == "" {
		return ToolState{}, ErrNoPreviousVersion
	}
	toolDir, err := m.ToolDir(toolID)
	if err != nil {
		return ToolState{}, err
	}
	prevDir := filepath.Join(toolDir, state.PreviousVersion)
	if info, err := os.Stat(prevDir); err != nil || !info.IsDir() {
		return ToolState{}, fmt.Errorf("%w: version directory %s missing", ErrNoPreviousVersion, state.PreviousVersion)
	}
	if state.PreviousBinary != "" {
		if !isExecutableFile(filepath.Join(prevDir, filepath.FromSlash(state.PreviousBinary))) {
			return ToolState{}, fmt.Errorf("%w: executable %s missing", ErrNoPreviousVersion, state.PreviousBinary)
		}
	}

	state.ActiveVersion, state.PreviousVersion = state.PreviousVersion, state.ActiveVersion
	state.ActiveBinary, state.PreviousBinary = state.PreviousBinary, state.ActiveBinary
	state.SHA256, state.PreviousSHA256 = state.PreviousSHA256, state.SHA256
	if err := m.writeStateLocked(state); err != nil {
		return ToolState{}, err
	}
	return state, nil
}

// Uninstall removes ONLY the IDE-managed directory tools/<tool-id>/.
// It never touches user PATH or project-env binaries.
func (m *Manager) Uninstall(toolID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	toolDir, err := m.ToolDir(toolID)
	if err != nil {
		return err
	}
	// Safety invariant: ensure toolDir is strictly a direct child of m.toolsDir.
	cleanBase := filepath.Clean(m.toolsDir)
	cleanTarget := filepath.Clean(toolDir)
	if filepath.Dir(cleanTarget) != cleanBase {
		return ErrInvalidToolID
	}
	if err := os.RemoveAll(cleanTarget); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	m.stateVersion.Add(1)
	return nil
}

// CheckForUpdates checks whether a newer version is available for a managed tool.
// Respects the configured quiet throttle (default 24h) unless opts.Force is true.
// Returns (state, performedNetworkCheck, error). Never installs or overwrites binaries.
func (m *Manager) CheckForUpdates(ctx context.Context, spec ToolSpec, opts CheckOptions) (ToolState, bool, error) {
	m.mu.Lock()
	state, err := m.readStateLocked(spec.ID)
	m.mu.Unlock()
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

	m.mu.Lock()
	defer m.mu.Unlock()
	fresh, err := m.readStateLocked(spec.ID)
	if err != nil {
		fresh = state
	}
	fresh.ToolID = spec.ID
	fresh.LastCheckedAt = m.now().UTC()
	if info.Version != "" {
		fresh.LatestAvailableVersion = info.Version
	}
	if info.Asset != nil {
		copied := *info.Asset
		if copied.Version == "" {
			copied.Version = info.Version
		}
		fresh.LatestAvailableDownload = &copied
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

func (m *Manager) pruneOldVersionsLocked(toolDir string, state ToolState) {
	entries, err := os.ReadDir(toolDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || strings.HasPrefix(name, ".") {
			continue
		}
		if name == state.ActiveVersion || name == state.PreviousVersion {
			continue
		}
		_ = os.RemoveAll(filepath.Join(toolDir, name))
	}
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
	case strings.HasSuffix(lower, ".zip"):
		return ArchiveZip
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		return ArchiveTarGz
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
	_, copyErr := io.Copy(out, io.LimitReader(gz, maxArchiveFileBytes))
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func unpackZip(archivePath, destDir string) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return err
	}
	defer zr.Close()

	cleanDest := filepath.Clean(destDir)
	for _, f := range zr.File {
		target, err := safeJoin(cleanDest, f.Name)
		if err != nil {
			return err
		}
		if f.FileInfo().Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlink %s", ErrUnsafeArchiveEntry, f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		mode := f.Mode().Perm()
		if mode == 0 {
			mode = 0o644
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			_ = rc.Close()
			return err
		}
		_, copyErr := io.Copy(out, io.LimitReader(rc, maxArchiveFileBytes))
		closeErr := out.Close()
		_ = rc.Close()
		if copyErr != nil {
			return copyErr
		}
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

	tr := tar.NewReader(gz)
	cleanDest := filepath.Clean(destDir)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		target, err := safeJoin(cleanDest, hdr.Name)
		if err != nil {
			return err
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(hdr.Mode) & 0o777
			if mode == 0 {
				mode = 0o644
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(out, io.LimitReader(tr, maxArchiveFileBytes))
			closeErr := out.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		case tar.TypeSymlink, tar.TypeLink:
			return fmt.Errorf("%w: link %s", ErrUnsafeArchiveEntry, hdr.Name)
		}
	}
	return nil
}

func safeJoin(base, rel string) (string, error) {
	if strings.ContainsRune(rel, '\x00') {
		return "", ErrUnsafeArchiveEntry
	}
	cleaned := filepath.Clean(filepath.FromSlash(rel))
	if filepath.IsAbs(cleaned) || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %s", ErrUnsafeArchiveEntry, rel)
	}
	target := filepath.Join(base, cleaned)
	relCheck, err := filepath.Rel(base, target)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %s", ErrUnsafeArchiveEntry, rel)
	}
	return target, nil
}

func locateUnpackedBinary(root, binaryName string) (string, error) {
	if binaryName == "" {
		return "", ErrBinaryNotFound
	}
	candidates := []string{binaryName}
	if runtime.GOOS == "windows" {
		base := strings.TrimSuffix(binaryName, ".exe")
		if base != "" {
			for _, ext := range []string{".exe", ".cmd", ".bat"} {
				cand := base + ext
				if cand != binaryName {
					candidates = append(candidates, cand)
				}
			}
		}
	}
	matchesName := func(name string) bool {
		for _, cand := range candidates {
			if runtime.GOOS == "windows" {
				if strings.EqualFold(name, cand) {
					return true
				}
			} else if name == cand {
				return true
			}
		}
		return false
	}
	var found string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		if matchesName(d.Name()) {
			rel, err := filepath.Rel(root, path)
			if err == nil {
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
		return "", fmt.Errorf("%w: %s", ErrBinaryNotFound, binaryName)
	}
	return found, nil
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
// automatically falling back to GitHub web release redirects + expanded_assets
// when api.github.com is rate-limited (common on shared proxy exit IPs) or
// rejected by a mirror prefix.
type GitHubReleaseProvider struct {
	Client       *http.Client
	MirrorPrefix func() string
	APIBaseURL   string // defaults to "https://api.github.com"
	WebBaseURL   string // defaults to "https://github.com" when APIBaseURL is empty or api.github.com
	AuthToken    func() string
	ProxyRoute   func(ctx context.Context, rawURL string) string
}

type releaseCandidateAsset struct {
	Name string
	URL  string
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

func (p *GitHubReleaseProvider) latestReleaseFromAPI(ctx context.Context, spec ToolSpec) (ReleaseInfo, error) {
	base := strings.TrimRight(strings.TrimSpace(p.APIBaseURL), "/")
	if base == "" {
		base = "https://api.github.com"
	}
	canonical := fmt.Sprintf("%s/repos/%s/releases/latest", base, spec.GitHubRepo)
	candidates := []string{canonical}
	if p.MirrorPrefix != nil {
		if mirrored := ApplyGitHubMirror(canonical, p.MirrorPrefix()); mirrored != "" && mirrored != canonical {
			candidates = []string{mirrored, canonical}
		}
	}

	tok := p.token()
	var lastErr error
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
		resp, err := doHTTPGetWithRetry(ctx, p.httpClient(), endpoint, headers)
		if err != nil {
			lastErr = fmt.Errorf("github release check for %s failed (%s%s): %w", spec.ID, endpoint, p.proxyRouteSuffix(ctx, endpoint), err)
			if ctx.Err() != nil {
				return ReleaseInfo{}, lastErr
			}
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			rateLimited := resp.StatusCode == http.StatusTooManyRequests ||
				(resp.StatusCode == http.StatusForbidden && resp.Header.Get("X-RateLimit-Remaining") == "0")
			_ = resp.Body.Close()
			if rateLimited {
				lastErr = fmt.Errorf("github release check for %s returned HTTP %d (API rate limit exceeded%s)", spec.ID, resp.StatusCode, p.proxyRouteSuffix(ctx, endpoint))
			} else {
				lastErr = fmt.Errorf("github release check for %s returned HTTP %d%s", spec.ID, resp.StatusCode, p.proxyRouteSuffix(ctx, endpoint))
			}
			continue
		}
		var payload struct {
			TagName string `json:"tag_name"`
			Assets  []struct {
				Name               string `json:"name"`
				BrowserDownloadURL string `json:"browser_download_url"`
			} `json:"assets"`
		}
		decodeErr := json.NewDecoder(resp.Body).Decode(&payload)
		_ = resp.Body.Close()
		if decodeErr != nil {
			lastErr = fmt.Errorf("decode github release for %s: %w", spec.ID, decodeErr)
			continue
		}
		tag := strings.TrimSpace(payload.TagName)
		if tag == "" {
			lastErr = fmt.Errorf("github release for %s returned empty tag", spec.ID)
			continue
		}
		version := strings.TrimPrefix(tag, "v")
		assets := make([]releaseCandidateAsset, 0, len(payload.Assets))
		for _, a := range payload.Assets {
			assets = append(assets, releaseCandidateAsset{Name: a.Name, URL: a.BrowserDownloadURL})
		}
		info := ReleaseInfo{
			Version: version,
			Asset:   selectBestPlatformAsset(assets, version, spec, runtime.GOOS, runtime.GOARCH),
		}
		return info, nil
	}
	return ReleaseInfo{}, lastErr
}

var (
	githubExpandedAssetHrefRe = regexp.MustCompile(`href="([^"]+/releases/download/[^"]+)"`)
	githubReleaseTagHrefRe    = regexp.MustCompile(`href="[^"]+/releases/tag/([^"/?#]+)"`)
)

func (p *GitHubReleaseProvider) latestReleaseFromWeb(ctx context.Context, spec ToolSpec, webBase string) (ReleaseInfo, error) {
	latestURL := fmt.Sprintf("%s/%s/releases/latest", webBase, spec.GitHubRepo)
	headers := http.Header{
		"Accept":     {"text/html,application/xhtml+xml"},
		"User-Agent": {"NativeIDEA"},
	}
	resp, err := doHTTPGetWithRetry(ctx, p.httpClient(), latestURL, headers)
	if err != nil {
		return ReleaseInfo{}, fmt.Errorf("web release check (%s%s): %w", latestURL, p.proxyRouteSuffix(ctx, latestURL), err)
	}
	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	finalURL := ""
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	status := resp.StatusCode
	_ = resp.Body.Close()
	if status < 200 || status >= 400 {
		return ReleaseInfo{}, fmt.Errorf("web release check returned HTTP %d%s", status, p.proxyRouteSuffix(ctx, latestURL))
	}

	tag := extractReleaseTagFromURL(finalURL)
	if tag == "" {
		if m := githubReleaseTagHrefRe.FindSubmatch(bodyBytes); len(m) == 2 {
			tag = html.UnescapeString(string(m[1]))
		}
	}
	if tag == "" {
		return ReleaseInfo{}, fmt.Errorf("could not determine latest release tag for %s", spec.GitHubRepo)
	}

	expandedURL := fmt.Sprintf("%s/%s/releases/expanded_assets/%s", webBase, spec.GitHubRepo, url.PathEscape(tag))
	expResp, err := doHTTPGetWithRetry(ctx, p.httpClient(), expandedURL, headers)
	if err != nil {
		return ReleaseInfo{}, fmt.Errorf("expanded assets (%s%s): %w", expandedURL, p.proxyRouteSuffix(ctx, expandedURL), err)
	}
	expHTML, readErr := io.ReadAll(io.LimitReader(expResp.Body, 2*1024*1024))
	expStatus := expResp.StatusCode
	_ = expResp.Body.Close()
	if readErr != nil {
		return ReleaseInfo{}, readErr
	}
	if expStatus < 200 || expStatus >= 300 {
		return ReleaseInfo{}, fmt.Errorf("expanded assets returned HTTP %d%s", expStatus, p.proxyRouteSuffix(ctx, expandedURL))
	}

	assets := parseExpandedReleaseAssets(string(expHTML), webBase)
	version := strings.TrimPrefix(strings.TrimSpace(tag), "v")
	return ReleaseInfo{
		Version: version,
		Asset:   selectBestPlatformAsset(assets, version, spec, runtime.GOOS, runtime.GOARCH),
	}, nil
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

func parseExpandedReleaseAssets(htmlBody, webBase string) []releaseCandidateAsset {
	base := strings.TrimRight(strings.TrimSpace(webBase), "/")
	matches := githubExpandedAssetHrefRe.FindAllStringSubmatch(htmlBody, -1)
	seen := make(map[string]struct{}, len(matches))
	assets := make([]releaseCandidateAsset, 0, len(matches))
	for _, m := range matches {
		if len(m) != 2 {
			continue
		}
		href := strings.TrimSpace(html.UnescapeString(m[1]))
		if href == "" {
			continue
		}
		fullURL := href
		if strings.HasPrefix(href, "/") {
			fullURL = base + href
		}
		if _, dup := seen[fullURL]; dup {
			continue
		}
		seen[fullURL] = struct{}{}
		u, err := url.Parse(fullURL)
		if err != nil {
			continue
		}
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
	if client == nil {
		client = http.DefaultClient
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
		score := scorePlatformAsset(a.Name, goos, goarch)
		if score > bestScore {
			bestScore = score
			best = a
		}
	}
	if bestScore < 0 {
		return nil
	}
	return &ReleaseAsset{
		Version:    version,
		URL:        best.URL,
		BinaryName: spec.BinaryName,
	}
}

func scorePlatformAsset(name, goos, goarch string) int {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return -1
	}
	for _, badSuffix := range []string{
		".sha256", ".sha512", ".sha1", ".md5", ".sig", ".asc", ".pem", ".pub",
		".json", ".txt", ".md", ".sbom", ".spdx", ".cdx",
		".deb", ".rpm", ".apk", ".msi", ".dmg", ".pkg", ".vsix", ".whl",
		".appimage", ".pdb", ".dsym", ".dwp", ".zst", ".tar.xz", ".txz", ".tar.bz2", ".7z",
		".tar.zst", ".exe.zip.sha256",
	} {
		if strings.HasSuffix(lower, badSuffix) {
			return -1
		}
	}
	if strings.Contains(lower, "source") || strings.Contains(lower, ".src.") || strings.Contains(lower, "debug-info") {
		return -1
	}

	osGroups := map[string][]string{
		"darwin":  {"darwin", "apple", "macos", "osx", "-mac-", "_mac_", "-mac.", "_mac."},
		"linux":   {"linux"},
		"windows": {"windows", "win32", "win64", "pc-windows"},
		"freebsd": {"freebsd"},
		"openbsd": {"openbsd"},
		"netbsd":  {"netbsd"},
	}
	archGroups := map[string][]string{
		"arm64": {"arm64", "aarch64"},
		"amd64": {"amd64", "x86_64", "x64"},
		"386":   {"i686", "i386", "x86", "386"},
		"arm":   {"armv7", "armv6", "armhf"},
		"s390x": {"s390x"},
		"ppc64": {"ppc64", "ppc64le"},
		"riscv": {"riscv64"},
	}
	hasAny := func(tokens []string) bool {
		for _, tok := range tokens {
			if strings.Contains(lower, tok) {
				return true
			}
		}
		return false
	}

	matchesTargetOS := hasAny(osGroups[goos])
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
	if matchesOtherOS && !matchesTargetOS {
		return -1
	}

	matchesTargetArch := hasAny(archGroups[goarch])
	if !matchesTargetArch && goarch != "arm64" && goarch != "amd64" {
		matchesTargetArch = strings.Contains(lower, goarch)
	}
	matchesOtherArch := false
	for k, toks := range archGroups {
		if k == goarch {
			continue
		}
		// Avoid false positive: "x86_64" contains "x86"
		if k == "386" && (strings.Contains(lower, "x86_64") || strings.Contains(lower, "x86-64")) {
			continue
		}
		if hasAny(toks) {
			matchesOtherArch = true
			break
		}
	}
	if matchesOtherArch && !matchesTargetArch {
		return -1
	}

	score := 0
	switch {
	case matchesTargetOS && matchesTargetArch:
		score = 100
	case matchesTargetOS && !matchesOtherArch && (goos == "darwin" || strings.Contains(lower, "universal")):
		// Universal macOS binaries/archives like marksman-macos or clangd-mac-19.1.2.zip.
		score = 60
	case !matchesTargetOS && !matchesOtherOS && !matchesTargetArch && !matchesOtherArch &&
		(strings.HasSuffix(lower, ".zip") || strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz")):
		// Platform-independent JVM/script archives like kotlin-language-server's server.zip or jdtls tarball.
		score = 20
	default:
		return -1
	}

	switch {
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		score += 15
	case strings.HasSuffix(lower, ".zip"):
		score += 15
	case strings.HasSuffix(lower, ".gz"):
		score += 12
	default:
		score += 10
	}
	if goos == "linux" && strings.Contains(lower, "gnu") {
		score += 2
	}
	return score
}

func matchesPlatformAsset(name, goos, goarch string) bool {
	return scorePlatformAsset(name, goos, goarch) >= 60
}
