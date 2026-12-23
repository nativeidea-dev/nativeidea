package plugins

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/nativeext"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
)

// DefaultRegistryURL points to the static GitHub-hosted community marketplace index.
const DefaultRegistryURL = "https://raw.githubusercontent.com/nativeidea-dev/nativeidea-plugins/main/index.json"

var (
	ErrTargetNotAvailable = errors.New("plugins: no compatible artifact for current target")
	ErrDownloadIntegrity  = errors.New("plugins: downloaded artifact SHA-256 mismatch")
)

// RegistryIndex is the static JSON protocol served by the community marketplace.
type RegistryIndex struct {
	SchemaVersion int                          `json:"schema_version"`
	UpdatedAt     string                       `json:"updated_at,omitempty"`
	Publishers    map[string]RegistryPublisher `json:"publishers"`
	Plugins       []RegistryPlugin             `json:"plugins"`
	Revoked       RegistryRevocations          `json:"revoked,omitempty"`
}

// RegistryPublisher binds a publisher namespace (<publisher>.*) to Ed25519 keys.
type RegistryPublisher struct {
	Name       string   `json:"name"`
	Website    string   `json:"website,omitempty"`
	Official   bool     `json:"official,omitempty"`
	PublicKeys []string `json:"public_keys"`
}

// RegistryPlugin describes a catalog entry in index.json.
type RegistryPlugin struct {
	ID                 string                  `json:"id"`
	Name               string                  `json:"name"`
	Publisher          string                  `json:"publisher"`
	PublisherName      string                  `json:"publisher_name,omitempty"`
	Description        string                  `json:"description"`
	DescriptionLocales map[string]string       `json:"description_locales,omitempty"`
	Category           string                  `json:"category"`
	IconURL            string                  `json:"icon_url,omitempty"`
	Homepage           string                  `json:"homepage,omitempty"`
	Repository         string                  `json:"repository,omitempty"`
	Downloads          int                     `json:"downloads,omitempty"`
	Featured           bool                    `json:"featured,omitempty"`
	Example            bool                    `json:"example,omitempty"`
	Suggest            []string                `json:"suggest,omitempty"`
	Permissions        []string                `json:"permissions,omitempty"`
	Contributions      []string                `json:"contributions,omitempty"`
	Versions           []RegistryPluginVersion `json:"versions"`
}

// RegistryPluginVersion describes one release with per-target artifacts.
type RegistryPluginVersion struct {
	Version       string                      `json:"version"`
	MinIDEVersion string                      `json:"min_ide_version,omitempty"`
	ReleaseNotes  string                      `json:"release_notes,omitempty"`
	Artifacts     map[string]RegistryArtifact `json:"artifacts"`
}

// RegistryArtifact points to a downloadable .niplugin package for one target
// (e.g., macos_arm64, windows_x64, linux_x64, or universal).
type RegistryArtifact struct {
	URL       string `json:"url"`
	SHA256    string `json:"sha256"`
	Signature string `json:"signature,omitempty"`
	Size      int64  `json:"size,omitempty"`
}

// RegistryRevocations is the kill-switch list published in index.json.
type RegistryRevocations struct {
	PluginIDs []string `json:"plugin_ids,omitempty"`
	SHA256s   []string `json:"sha256s,omitempty"`
}

// LatestVersion returns the highest semver version in p.Versions.
func (p RegistryPlugin) LatestVersion() (RegistryPluginVersion, bool) {
	if len(p.Versions) == 0 {
		return RegistryPluginVersion{}, false
	}
	best := p.Versions[0]
	for _, v := range p.Versions[1:] {
		if CompareVersions(v.Version, best.Version) > 0 {
			best = v
		}
	}
	return best, true
}

// LatestCompatibleVersion returns the highest semver version in p.Versions
// that supports target (or "universal") and satisfies currentIDEVersion.
func (p RegistryPlugin) LatestCompatibleVersion(target, currentIDEVersion string) (RegistryPluginVersion, bool) {
	var best RegistryPluginVersion
	found := false
	for _, v := range p.Versions {
		if !v.TargetSupported(target) || !v.CompatibleWithIDE(currentIDEVersion) {
			continue
		}
		if !found || CompareVersions(v.Version, best.Version) > 0 {
			best = v
			found = true
		}
	}
	return best, found
}

// SelectArtifact picks the artifact matching target (usually nativeext.CurrentTarget())
// or falls back to "universal" for pure asset packs.
func (v RegistryPluginVersion) SelectArtifact(target string) (string, RegistryArtifact, error) {
	if target != "" {
		if art, ok := v.Artifacts[target]; ok && strings.TrimSpace(art.URL) != "" {
			return target, art, nil
		}
	}
	if art, ok := v.Artifacts["universal"]; ok && strings.TrimSpace(art.URL) != "" {
		return "universal", art, nil
	}
	return "", RegistryArtifact{}, fmt.Errorf("%w: %s", ErrTargetNotAvailable, target)
}

// TargetSupported reports whether v has an artifact for target or universal.
func (v RegistryPluginVersion) TargetSupported(target string) bool {
	_, _, err := v.SelectArtifact(target)
	return err == nil
}

// CompatibleWithIDE checks whether currentIDEVersion satisfies v.MinIDEVersion.
func (v RegistryPluginVersion) CompatibleWithIDE(currentIDEVersion string) bool {
	return ideVersionCompatible(v.MinIDEVersion, currentIDEVersion)
}

// PublisherTrustTier resolves the trust tier advertised by the index for publisher.
func (idx *RegistryIndex) PublisherTrustTier(publisher string) TrustTier {
	if idx == nil {
		return TrustUnverifiedLocal
	}
	pub, ok := idx.Publishers[strings.ToLower(strings.TrimSpace(publisher))]
	if !ok || len(pub.PublicKeys) == 0 {
		return TrustUnverifiedLocal
	}
	if pub.Official {
		return TrustOfficial
	}
	return TrustVerifiedCommunity
}

// ApplyPublisherKeys loads registered Ed25519 publisher keys from idx into policy.
func (idx *RegistryIndex) ApplyPublisherKeys(policy *TrustPolicy) {
	if idx == nil || policy == nil {
		return
	}
	if policy.PublisherKeys == nil {
		policy.PublisherKeys = make(map[string][]ed25519.PublicKey)
	}
	for namespace, pub := range idx.Publishers {
		ns := strings.ToLower(strings.TrimSpace(namespace))
		if ns == "" {
			continue
		}
		var keys []ed25519.PublicKey
		for _, raw := range pub.PublicKeys {
			if k, err := pluginapi.DecodePublicKey(raw); err == nil {
				keys = append(keys, k)
				if pub.Official && !containsPublicKey(policy.OfficialKeys, k) {
					policy.OfficialKeys = append(policy.OfficialKeys, k)
				}
			}
		}
		if len(keys) > 0 {
			policy.PublisherKeys[ns] = keys
		}
	}
}

func containsPublicKey(list []ed25519.PublicKey, target ed25519.PublicKey) bool {
	for _, k := range list {
		if subtle.ConstantTimeCompare(k, target) == 1 {
			return true
		}
	}
	return false
}

// IsRevoked reports whether a pluginID or any of the supplied SHA-256 digests
// matches the index revocation kill-switch.
func (r RegistryRevocations) IsRevoked(pluginID string, digests ...string) (string, bool) {
	id := strings.ToLower(strings.TrimSpace(pluginID))
	for _, revokedID := range r.PluginIDs {
		if strings.ToLower(strings.TrimSpace(revokedID)) == id && id != "" {
			return fmt.Sprintf("plugin %s is on the marketplace revocation list", pluginID), true
		}
	}
	for _, d := range digests {
		norm := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(d, "sha256:")))
		if norm == "" {
			continue
		}
		for _, revokedSHA := range r.SHA256s {
			revNorm := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(revokedSHA, "sha256:")))
			if revNorm != "" && norm == revNorm {
				return fmt.Sprintf("artifact digest %s is revoked", norm[:min(len(norm), 12)]), true
			}
		}
	}
	return "", false
}

// RewriteDownloadURL applies NativeIDEA's Tools › Download Mirrors GitHub
// mirror prefix to GitHub-hosted URLs. Non-GitHub URLs are returned unchanged.
func RewriteDownloadURL(rawURL, githubMirrorPrefix string) string {
	rawURL = strings.TrimSpace(rawURL)
	prefix := strings.TrimSpace(githubMirrorPrefix)
	if rawURL == "" || prefix == "" {
		return rawURL
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	host := strings.ToLower(parsed.Hostname())
	switch host {
	case "github.com", "raw.githubusercontent.com", "objects.githubusercontent.com",
		"releases.githubusercontent.com", "codeload.github.com":
		if !strings.HasSuffix(prefix, "/") {
			prefix += "/"
		}
		if strings.HasPrefix(rawURL, prefix) {
			return rawURL
		}
		return prefix + rawURL
	default:
		return rawURL
	}
}

type indexCacheMeta struct {
	URL       string    `json:"url"`
	ETag      string    `json:"etag,omitempty"`
	FetchedAt time.Time `json:"fetchedAt,omitempty"`
}

// FetchIndexResult describes the outcome of fetching index.json.
type FetchIndexResult struct {
	Index       *RegistryIndex
	ETag        string
	FromCache   bool
	NotModified bool
}

// MarketplaceClient fetches static registry indexes with ETag caching & offline
// fallback, and downloads target-matched .niplugin archives with SHA-256 checks.
type MarketplaceClient struct {
	CacheDir   string
	HTTPClient *http.Client

	// AllowTestLocalHTTP permits http:// and loopback (127.0.0.1 / ::1) icon URLs
	// in unit tests only. Production always enforces https:// and rejects loopback,
	// private, link-local, multicast, and unspecified icon targets.
	AllowTestLocalHTTP bool

	iconMu       sync.Mutex
	iconInflight map[string]*iconFlight
}

// NewMarketplaceClient creates a MarketplaceClient caching under cacheDir.
func NewMarketplaceClient(cacheDir string, httpClient *http.Client) *MarketplaceClient {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	return &MarketplaceClient{
		CacheDir:     cacheDir,
		HTTPClient:   httpClient,
		iconInflight: make(map[string]*iconFlight),
	}
}

func (c *MarketplaceClient) cachePaths() (indexPath, metaPath string) {
	return filepath.Join(c.CacheDir, "index.json"), filepath.Join(c.CacheDir, "index.meta.json")
}

func (c *MarketplaceClient) readCache() (*RegistryIndex, indexCacheMeta, error) {
	if c.CacheDir == "" {
		return nil, indexCacheMeta{}, os.ErrNotExist
	}
	indexPath, metaPath := c.cachePaths()
	data, err := os.ReadFile(indexPath)
	if err != nil {
		return nil, indexCacheMeta{}, err
	}
	var idx RegistryIndex
	if err := json.Unmarshal(data, &idx); err != nil {
		return nil, indexCacheMeta{}, err
	}
	var meta indexCacheMeta
	if rawMeta, err := os.ReadFile(metaPath); err == nil {
		_ = json.Unmarshal(rawMeta, &meta)
	}
	return &idx, meta, nil
}

func (c *MarketplaceClient) writeCache(data []byte, meta indexCacheMeta) {
	if c.CacheDir == "" {
		return
	}
	if err := os.MkdirAll(c.CacheDir, 0o755); err != nil {
		return
	}
	indexPath, metaPath := c.cachePaths()
	_ = os.WriteFile(indexPath+".tmp", data, 0o600)
	_ = os.Rename(indexPath+".tmp", indexPath)
	if rawMeta, err := json.MarshalIndent(meta, "", "  "); err == nil {
		_ = os.WriteFile(metaPath+".tmp", rawMeta, 0o600)
		_ = os.Rename(metaPath+".tmp", metaPath)
	}
}

// FetchIndex downloads registryURL (rewritten through githubMirror if GitHub),
// using If-None-Match ETag validation and falling back to cached index on error.
func (c *MarketplaceClient) FetchIndex(ctx context.Context, registryURL, githubMirror string) (FetchIndexResult, error) {
	if strings.TrimSpace(registryURL) == "" {
		registryURL = DefaultRegistryURL
	}
	effectiveURL := RewriteDownloadURL(registryURL, githubMirror)

	cachedIdx, cachedMeta, cacheErr := c.readCache()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, effectiveURL, nil)
	if err != nil {
		if cacheErr == nil && cachedIdx != nil {
			return FetchIndexResult{Index: cachedIdx, ETag: cachedMeta.ETag, FromCache: true}, nil
		}
		return FetchIndexResult{}, err
	}
	req.Header.Set("Accept", "application/json")
	if cacheErr == nil && cachedMeta.URL == registryURL && cachedMeta.ETag != "" {
		req.Header.Set("If-None-Match", cachedMeta.ETag)
	}

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		if cacheErr == nil && cachedIdx != nil {
			return FetchIndexResult{Index: cachedIdx, ETag: cachedMeta.ETag, FromCache: true}, nil
		}
		return FetchIndexResult{}, fmt.Errorf("plugins: fetch marketplace index: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified && cacheErr == nil && cachedIdx != nil {
		return FetchIndexResult{
			Index:       cachedIdx,
			ETag:        cachedMeta.ETag,
			FromCache:   true,
			NotModified: true,
		}, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if cacheErr == nil && cachedIdx != nil {
			return FetchIndexResult{Index: cachedIdx, ETag: cachedMeta.ETag, FromCache: true}, nil
		}
		return FetchIndexResult{}, fmt.Errorf("plugins: marketplace index HTTP %d", resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20+1))
	if err != nil {
		return FetchIndexResult{}, err
	}
	if len(data) > 8<<20 {
		return FetchIndexResult{}, errors.New("plugins: marketplace index exceeds 8 MiB")
	}
	var idx RegistryIndex
	if err := json.Unmarshal(data, &idx); err != nil {
		return FetchIndexResult{}, fmt.Errorf("plugins: decode marketplace index: %w", err)
	}
	etag := strings.TrimSpace(resp.Header.Get("ETag"))
	c.writeCache(data, indexCacheMeta{
		URL:       registryURL,
		ETag:      etag,
		FetchedAt: time.Now().UTC(),
	})
	return FetchIndexResult{
		Index: &idx,
		ETag:  etag,
	}, nil
}

// DownloadArtifact downloads the .niplugin package for art (applying
// githubMirror when art.URL is GitHub-hosted) and verifies its SHA-256 digest.
func (c *MarketplaceClient) DownloadArtifact(ctx context.Context, art RegistryArtifact, githubMirror string) ([]byte, string, error) {
	return c.DownloadArtifactWithProgress(ctx, art, githubMirror, nil)
}

// DownloadArtifactWithProgress downloads the .niplugin package for art while
// reporting byte-level download and verification progress and honoring ctx
// cancellation.
func (c *MarketplaceClient) DownloadArtifactWithProgress(
	ctx context.Context,
	art RegistryArtifact,
	githubMirror string,
	onProgress ProgressFunc,
) ([]byte, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	effectiveURL := RewriteDownloadURL(art.URL, githubMirror)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, effectiveURL, nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, "", ctxErr
		}
		return nil, "", fmt.Errorf("plugins: download %s: %w", effectiveURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("plugins: download %s returned HTTP %d", effectiveURL, resp.StatusCode)
	}
	if resp.ContentLength > MaxPackageArchiveBytes {
		return nil, "", ErrArchiveTooLarge
	}

	total := art.Size
	if resp.ContentLength > 0 {
		total = resp.ContentLength
	}
	reportProgress(onProgress, InstallProgress{
		Stage:           InstallStageDownloading,
		BytesDownloaded: 0,
		TotalBytes:      total,
	})

	var buf bytes.Buffer
	if resp.ContentLength > 0 && resp.ContentLength <= MaxPackageArchiveBytes {
		buf.Grow(int(resp.ContentLength))
	} else if total > 0 {
		buf.Grow(int(min(total, 1<<20)))
	}
	hasher := sha256.New()
	chunk := make([]byte, 32<<10)
	var downloaded int64
	limited := io.LimitReader(resp.Body, MaxPackageArchiveBytes+1)

	for {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		n, rerr := limited.Read(chunk)
		if n > 0 {
			downloaded += int64(n)
			if downloaded > MaxPackageArchiveBytes {
				return nil, "", ErrArchiveTooLarge
			}
			_, _ = buf.Write(chunk[:n])
			_, _ = hasher.Write(chunk[:n])
			reportProgress(onProgress, InstallProgress{
				Stage:           InstallStageDownloading,
				BytesDownloaded: downloaded,
				TotalBytes:      total,
			})
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, "", ctxErr
			}
			return nil, "", rerr
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	if total <= 0 {
		total = downloaded
	}
	reportProgress(onProgress, InstallProgress{
		Stage:           InstallStageVerifying,
		BytesDownloaded: downloaded,
		TotalBytes:      total,
	})

	sum := hasher.Sum(nil)
	actualHex := hex.EncodeToString(sum)

	expected := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(art.SHA256, "sha256:")))
	if expected == "" {
		return nil, "", fmt.Errorf("%w: artifact metadata missing sha256", ErrDownloadIntegrity)
	}
	wantBytes, err := hex.DecodeString(expected)
	if err != nil || len(wantBytes) != sha256.Size {
		return nil, "", fmt.Errorf("%w: invalid expected sha256 %q", ErrDownloadIntegrity, art.SHA256)
	}
	if subtle.ConstantTimeCompare(sum, wantBytes) != 1 {
		return nil, actualHex, fmt.Errorf("%w: got %s, want %s", ErrDownloadIntegrity, actualHex, expected)
	}
	return buf.Bytes(), actualHex, nil
}

// CurrentTargetName returns the current desktop target identifier or "".
func CurrentTargetName() string {
	target, _, ok := nativeext.CurrentTarget()
	if !ok {
		return ""
	}
	return target
}

// Categories returns sorted unique category names present in idx.
func (idx *RegistryIndex) Categories() []string {
	if idx == nil {
		return nil
	}
	seen := make(map[string]struct{})
	var out []string
	for _, p := range idx.Plugins {
		cat := strings.TrimSpace(p.Category)
		if cat == "" {
			continue
		}
		if _, ok := seen[cat]; !ok {
			seen[cat] = struct{}{}
			out = append(out, cat)
		}
	}
	slices.Sort(out)
	return out
}
