package toolchain

import (
	"context"
	"crypto/sha1"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

const (
	defaultOpenVSXBaseURL     = "https://open-vsx.org/api"
	defaultMavenCentralURL    = "https://repo1.maven.org/maven2"
	defaultHashiCorpBaseURL   = "https://releases.hashicorp.com"
	defaultEclipseJDTLSBase   = "https://download.eclipse.org/jdtls"
	defaultZigDownloadBaseURL = "https://ziglang.org/download"
	maxMetadataResponseBytes  = 8 << 20 // 8 MiB safety bound for release JSON/HTML/XML metadata
)

// CompositeReleaseProvider routes each ToolSpec to the authoritative upstream
// release provider(s) configured for that tool (package registries when
// PreferPackage is enabled, Eclipse JDT.LS, HashiCorp, Zig official index,
// OpenVSX, GitHub Releases, and Maven Central).
type CompositeReleaseProvider struct {
	NPM       *NPMRegistryProvider
	PyPI      *PyPIReleaseProvider
	GoProxy   *GoProxyReleaseProvider
	GitHub    *GitHubReleaseProvider
	OpenVSX   *OpenVSXReleaseProvider
	Maven     *MavenCentralProvider
	HashiCorp *HashiCorpReleaseProvider
	Eclipse   *EclipseJDTLSProvider
	Zig       *ZigReleaseProvider
}

func newDefaultReleaseProvider(client *http.Client, mirrorPrefix func() string, proxyRoute func(ctx context.Context, rawURL string) string) ReleaseProvider {
	return &CompositeReleaseProvider{
		NPM: &NPMRegistryProvider{
			Client:     client,
			ProxyRoute: proxyRoute,
		},
		PyPI: &PyPIReleaseProvider{
			Client:     client,
			ProxyRoute: proxyRoute,
		},
		GoProxy: &GoProxyReleaseProvider{
			Client:     client,
			ProxyRoute: proxyRoute,
		},
		GitHub: &GitHubReleaseProvider{
			Client:       client,
			MirrorPrefix: mirrorPrefix,
			ProxyRoute:   proxyRoute,
		},
		OpenVSX: &OpenVSXReleaseProvider{
			Client:     client,
			ProxyRoute: proxyRoute,
		},
		Maven: &MavenCentralProvider{
			Client:     client,
			ProxyRoute: proxyRoute,
		},
		HashiCorp: &HashiCorpReleaseProvider{
			Client:     client,
			ProxyRoute: proxyRoute,
		},
		Eclipse: &EclipseJDTLSProvider{
			Client:     client,
			ProxyRoute: proxyRoute,
		},
		Zig: &ZigReleaseProvider{
			Client:     client,
			ProxyRoute: proxyRoute,
		},
	}
}

// CandidateReleaseProvider is optionally implemented by composite release
// providers that can return all candidate releases in priority order so
// integrity-enforced installs can fall back across trusted sources (e.g.
// OpenVSX -> Maven Central) when the primary source lacks a trusted digest.
type CandidateReleaseProvider interface {
	CandidateReleases(ctx context.Context, spec ToolSpec) ([]ReleaseInfo, error)
}

// orderedProviders returns all applicable release providers for spec in a
// single canonical priority order shared by query and installation.
func (c *CompositeReleaseProvider) orderedProviders(spec ToolSpec) []ReleaseProvider {
	if c == nil {
		return nil
	}
	var providers []ReleaseProvider
	// When a tool prefers a package manager channel (npm / PyPI / Go proxy),
	// query that channel's authoritative registry first so version checks match
	// what the package installer actually installs.
	if spec.PackageInstall != nil && spec.PackageInstall.PreferPackage {
		if len(spec.PackageInstall.NPMPackages) > 0 && c.NPM != nil {
			providers = append(providers, c.NPM)
		}
		if len(spec.PackageInstall.PipPackages) > 0 && c.PyPI != nil {
			providers = append(providers, c.PyPI)
		}
		if spec.PackageInstall.GoPackage != "" && c.GoProxy != nil {
			providers = append(providers, c.GoProxy)
		}
	}
	if spec.EclipseJDTLS && c.Eclipse != nil {
		providers = append(providers, c.Eclipse)
	}
	if spec.HashiCorpProduct != "" && c.HashiCorp != nil {
		providers = append(providers, c.HashiCorp)
	}
	if spec.ZigDownloadIndex && c.Zig != nil {
		providers = append(providers, c.Zig)
	}
	if spec.OpenVSXExtension != "" && c.OpenVSX != nil {
		providers = append(providers, c.OpenVSX)
	}
	if spec.GitHubRepo != "" && c.GitHub != nil {
		providers = append(providers, c.GitHub)
	}
	if spec.MavenCoordinate != "" && c.Maven != nil {
		providers = append(providers, c.Maven)
	}
	if spec.PackageInstall != nil && !spec.PackageInstall.PreferPackage {
		if len(spec.PackageInstall.NPMPackages) > 0 && c.NPM != nil {
			providers = append(providers, c.NPM)
		}
		if len(spec.PackageInstall.PipPackages) > 0 && c.PyPI != nil {
			providers = append(providers, c.PyPI)
		}
		if spec.PackageInstall.GoPackage != "" && c.GoProxy != nil {
			providers = append(providers, c.GoProxy)
		}
	}
	return providers
}

func releaseSourceForProvider(p ReleaseProvider) ReleaseSource {
	switch p.(type) {
	case *NPMRegistryProvider:
		return ReleaseSourceNPM
	case *PyPIReleaseProvider:
		return ReleaseSourcePyPI
	case *GoProxyReleaseProvider:
		return ReleaseSourceGoProxy
	default:
		return ReleaseSourceArchive
	}
}

// CandidateReleases queries all applicable providers for spec in canonical
// priority order and returns every resolved candidate release tagged with its
// authoritative ReleaseSource.
func (c *CompositeReleaseProvider) CandidateReleases(ctx context.Context, spec ToolSpec) ([]ReleaseInfo, error) {
	if c == nil {
		return nil, ErrNoReleaseProvider
	}
	providers := c.orderedProviders(spec)
	if len(providers) == 0 {
		return nil, fmt.Errorf("%w: %s has no configured release source", ErrNoReleaseProvider, spec.ID)
	}
	var (
		candidates []ReleaseInfo
		errs       []error
	)
	for _, p := range providers {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		info, err := p.LatestRelease(ctx, spec)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if info.Source == ReleaseSourceUnknown {
			info.Source = releaseSourceForProvider(p)
		}
		if info.Asset != nil || info.Version != "" {
			candidates = append(candidates, info)
		}
	}
	if len(candidates) > 0 {
		return candidates, nil
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("release resolution failed for %s: %w", spec.ID, errors.Join(errs...))
	}
	return nil, fmt.Errorf("release resolution failed for %s: no release candidates", spec.ID)
}

// LatestRelease resolves the latest downloadable release for spec by consulting
// each applicable upstream provider in priority order, preferring the first
// candidate with a trusted integrity digest before falling back to digest-less
// or version-only metadata.
func (c *CompositeReleaseProvider) LatestRelease(ctx context.Context, spec ToolSpec) (ReleaseInfo, error) {
	if c == nil {
		return ReleaseInfo{}, ErrNoReleaseProvider
	}
	providers := c.orderedProviders(spec)
	if len(providers) == 0 {
		return ReleaseInfo{}, fmt.Errorf("%w: %s has no configured release source", ErrNoReleaseProvider, spec.ID)
	}

	var (
		firstAsset   *ReleaseInfo
		firstVerOnly ReleaseInfo
		errs         []error
	)
	for _, p := range providers {
		if ctx.Err() != nil {
			return ReleaseInfo{}, ctx.Err()
		}
		info, err := p.LatestRelease(ctx, spec)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if info.Source == ReleaseSourceUnknown {
			info.Source = releaseSourceForProvider(p)
		}
		if info.Asset != nil {
			if hasTrustedIntegrity(*info.Asset) {
				return info, nil
			}
			if firstAsset == nil {
				cp := info
				firstAsset = &cp
			}
			continue
		}
		if firstVerOnly.Version == "" && info.Version != "" {
			firstVerOnly = info
		}
	}
	if firstAsset != nil {
		return *firstAsset, nil
	}
	if firstVerOnly.Version != "" {
		return firstVerOnly, nil
	}
	if len(errs) > 0 {
		return ReleaseInfo{}, fmt.Errorf("release resolution failed for %s: %w", spec.ID, errors.Join(errs...))
	}
	return ReleaseInfo{}, fmt.Errorf("release resolution failed for %s", spec.ID)
}

// OpenVSXReleaseProvider resolves downloadable .vsix packages from OpenVSX.
type OpenVSXReleaseProvider struct {
	Client     *http.Client
	BaseURL    string // defaults to "https://open-vsx.org/api"
	ProxyRoute func(ctx context.Context, rawURL string) string
	GOOS       string // optional override for deterministic tests
	GOARCH     string // optional override for deterministic tests
}

func (p *OpenVSXReleaseProvider) httpClient() *http.Client {
	if p != nil && p.Client != nil {
		return p.Client
	}
	return http.DefaultClient
}

func (p *OpenVSXReleaseProvider) targetOSArch() (string, string) {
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

func openVSXTargetPlatform(goos, goarch string) string {
	switch goos {
	case "darwin":
		if goarch == "arm64" {
			return "darwin-arm64"
		}
		if goarch == "amd64" {
			return "darwin-x64"
		}
	case "linux":
		if goarch == "arm64" {
			return "linux-arm64"
		}
		if goarch == "amd64" {
			return "linux-x64"
		}
	case "windows":
		if goarch == "arm64" {
			return "win32-arm64"
		}
		if goarch == "amd64" {
			return "win32-x64"
		}
	}
	return "universal"
}

func (p *OpenVSXReleaseProvider) metadataAllowedHosts() []string {
	base := strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	if base == "" {
		base = defaultOpenVSXBaseURL
	}
	return appendAllowedHost(nil, allowedHostFromBaseURL(base))
}

func (p *OpenVSXReleaseProvider) artifactAllowedHosts() []string {
	allowed := []string{"open-vsx.org", "cdn.open-vsx.org", "storage.googleapis.com"}
	if h := allowedHostFromBaseURL(p.BaseURL); h != "" {
		allowed = appendAllowedHost(allowed, h)
	}
	return allowed
}

func (p *OpenVSXReleaseProvider) LatestRelease(ctx context.Context, spec ToolSpec) (ReleaseInfo, error) {
	ext := strings.Trim(strings.TrimSpace(spec.OpenVSXExtension), "/")
	ns, name, ok := strings.Cut(ext, "/")
	if !ok || ns == "" || name == "" {
		return ReleaseInfo{}, fmt.Errorf("%w: invalid OpenVSX extension %q for %s", ErrNoReleaseProvider, spec.OpenVSXExtension, spec.ID)
	}
	base := strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	if base == "" {
		base = defaultOpenVSXBaseURL
	}
	goos, goarch := p.targetOSArch()
	targetPlat := openVSXTargetPlatform(goos, goarch)

	// Try platform-specific endpoint first (if not universal), then fall back to generic endpoint.
	endpoints := []string{
		fmt.Sprintf("%s/%s/%s", base, url.PathEscape(ns), url.PathEscape(name)),
	}
	if targetPlat != "universal" {
		endpoints = append([]string{
			fmt.Sprintf("%s/%s/%s/%s", base, url.PathEscape(ns), url.PathEscape(name), url.PathEscape(targetPlat)),
		}, endpoints...)
	}

	var lastErr error
	metaAllowed := p.metadataAllowedHosts()
	artAllowed := p.artifactAllowedHosts()
	for _, endpoint := range endpoints {
		headers := http.Header{"Accept": {"application/json"}, "User-Agent": {"NativeIDEA"}}
		resp, err := doHTTPGetWithAllowedHosts(ctx, p.httpClient(), endpoint, headers, metaAllowed)
		if err != nil {
			lastErr = fmt.Errorf("openvsx check for %s failed (%s%s): %w", spec.ID, endpoint, proxyRouteLabel(p.ProxyRoute, ctx, endpoint), err)
			if ctx.Err() != nil {
				return ReleaseInfo{}, lastErr
			}
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxMetadataResponseBytes))
		status := resp.StatusCode
		_ = resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		if status < 200 || status >= 300 {
			lastErr = fmt.Errorf("openvsx check for %s returned HTTP %d%s", spec.ID, status, proxyRouteLabel(p.ProxyRoute, ctx, endpoint))
			continue
		}
		var payload struct {
			Error   string `json:"error"`
			Version string `json:"version"`
			SHA256  string `json:"sha256"`
			Files   struct {
				Download string `json:"download"`
				SHA256   string `json:"sha256"`
			} `json:"files"`
			Downloads map[string]string `json:"downloads"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			lastErr = fmt.Errorf("decode openvsx metadata for %s: %w", spec.ID, err)
			continue
		}
		if payload.Error != "" {
			lastErr = fmt.Errorf("openvsx error for %s: %s", spec.ID, payload.Error)
			continue
		}
		dlURL := strings.TrimSpace(payload.Files.Download)
		if len(payload.Downloads) > 0 {
			if u := strings.TrimSpace(payload.Downloads[targetPlat]); u != "" {
				dlURL = u
			} else if goos == "windows" && goarch == "arm64" {
				if u := strings.TrimSpace(payload.Downloads["win32-x64"]); u != "" {
					dlURL = u
				}
			} else if u := strings.TrimSpace(payload.Downloads["universal"]); u != "" && dlURL == "" {
				dlURL = u
			}
		}
		version := sanitizeInstalledVersion(payload.Version)
		if version == "" || dlURL == "" {
			lastErr = fmt.Errorf("openvsx metadata for %s missing version or download URL", spec.ID)
			continue
		}
		parsedDL, urlErr := validateDownloadURL(dlURL)
		if urlErr != nil {
			lastErr = urlErr
			continue
		}
		if !hostMatchesAllowlist(parsedDL, artAllowed) {
			lastErr = fmt.Errorf("%w: openvsx download host %q is not in allowlist", ErrInvalidDownloadURL, parsedDL.Host)
			continue
		}
		expectedSHA := resolveOpenVSXSHA256(ctx, p.httpClient(), payload.SHA256, payload.Files.SHA256, dlURL, artAllowed)
		return ReleaseInfo{
			Version: version,
			Asset: &ReleaseAsset{
				Version:    version,
				URL:        dlURL,
				SHA256:     expectedSHA,
				Format:     ArchiveVSIX,
				BinaryName: spec.BinaryName,
			},
		}, nil
	}
	return ReleaseInfo{}, lastErr
}

// MavenCentralProvider resolves latest release JARs from Maven Central metadata.
type MavenCentralProvider struct {
	Client     *http.Client
	BaseURL    string // defaults to "https://repo1.maven.org/maven2"
	ProxyRoute func(ctx context.Context, rawURL string) string
}

func (p *MavenCentralProvider) httpClient() *http.Client {
	if p != nil && p.Client != nil {
		return p.Client
	}
	return http.DefaultClient
}

func (p *MavenCentralProvider) allowedHosts() []string {
	allowed := []string{"repo1.maven.org", "repo.maven.apache.org"}
	if h := allowedHostFromBaseURL(p.BaseURL); h != "" {
		allowed = appendAllowedHost(allowed, h)
	}
	return allowed
}

func (p *MavenCentralProvider) LatestRelease(ctx context.Context, spec ToolSpec) (ReleaseInfo, error) {
	coord := strings.TrimSpace(spec.MavenCoordinate)
	parts := strings.Split(coord, ":")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return ReleaseInfo{}, fmt.Errorf("%w: invalid Maven coordinate %q for %s", ErrNoReleaseProvider, spec.MavenCoordinate, spec.ID)
	}
	groupID, artifactID := parts[0], parts[1]
	classifier := ""
	if len(parts) >= 3 {
		classifier = parts[2]
	}
	base := strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	if base == "" {
		base = defaultMavenCentralURL
	}
	groupPath := strings.ReplaceAll(groupID, ".", "/")
	metaURL := fmt.Sprintf("%s/%s/%s/maven-metadata.xml", base, groupPath, artifactID)
	headers := http.Header{"Accept": {"application/xml,text/xml"}, "User-Agent": {"NativeIDEA"}}
	allowed := p.allowedHosts()
	resp, err := doHTTPGetWithAllowedHosts(ctx, p.httpClient(), metaURL, headers, allowed)
	if err != nil {
		return ReleaseInfo{}, fmt.Errorf("maven metadata check for %s failed (%s%s): %w", spec.ID, metaURL, proxyRouteLabel(p.ProxyRoute, ctx, metaURL), err)
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxMetadataResponseBytes))
	status := resp.StatusCode
	_ = resp.Body.Close()
	if readErr != nil {
		return ReleaseInfo{}, readErr
	}
	if status < 200 || status >= 300 {
		return ReleaseInfo{}, fmt.Errorf("maven metadata check for %s returned HTTP %d%s", spec.ID, status, proxyRouteLabel(p.ProxyRoute, ctx, metaURL))
	}
	var meta struct {
		Versioning struct {
			Release  string   `xml:"release"`
			Latest   string   `xml:"latest"`
			Versions []string `xml:"versions>version"`
		} `xml:"versioning"`
	}
	if err := xml.Unmarshal(body, &meta); err != nil {
		return ReleaseInfo{}, fmt.Errorf("decode maven metadata for %s: %w", spec.ID, err)
	}
	version := strings.TrimSpace(meta.Versioning.Release)
	if version == "" {
		version = strings.TrimSpace(meta.Versioning.Latest)
	}
	if version == "" && len(meta.Versioning.Versions) > 0 {
		version = strings.TrimSpace(meta.Versioning.Versions[len(meta.Versioning.Versions)-1])
	}
	cleanVersion := sanitizeInstalledVersion(version)
	if cleanVersion == "" {
		return ReleaseInfo{}, fmt.Errorf("maven metadata for %s has no release version", spec.ID)
	}
	jarName := fmt.Sprintf("%s-%s.jar", artifactID, version)
	if classifier != "" {
		jarName = fmt.Sprintf("%s-%s-%s.jar", artifactID, version, classifier)
	}
	jarURL := fmt.Sprintf("%s/%s/%s/%s/%s", base, groupPath, artifactID, version, jarName)
	sha256Hex, sri := fetchCompanionDigest(ctx, p.httpClient(), jarURL, jarName, []string{
		jarURL + ".sha256",
		jarURL + ".sha512",
		jarURL + ".sha1",
	}, allowed)
	return ReleaseInfo{
		Version: cleanVersion,
		Asset: &ReleaseAsset{
			Version:    cleanVersion,
			URL:        jarURL,
			SHA256:     sha256Hex,
			Integrity:  sri,
			Format:     ArchiveRaw,
			BinaryName: spec.BinaryName,
		},
	}, nil
}

// HashiCorpReleaseProvider resolves official releases from releases.hashicorp.com.
type HashiCorpReleaseProvider struct {
	Client     *http.Client
	BaseURL    string // defaults to "https://releases.hashicorp.com"
	ProxyRoute func(ctx context.Context, rawURL string) string
	GOOS       string
	GOARCH     string
}

func (p *HashiCorpReleaseProvider) httpClient() *http.Client {
	if p != nil && p.Client != nil {
		return p.Client
	}
	return http.DefaultClient
}

func (p *HashiCorpReleaseProvider) allowedHosts() []string {
	base := strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	if base == "" {
		base = defaultHashiCorpBaseURL
	}
	return appendAllowedHost(nil, allowedHostFromBaseURL(base))
}

func (p *HashiCorpReleaseProvider) LatestRelease(ctx context.Context, spec ToolSpec) (ReleaseInfo, error) {
	product := strings.TrimSpace(spec.HashiCorpProduct)
	if product == "" {
		return ReleaseInfo{}, fmt.Errorf("%w: %s has no HashiCorp product configured", ErrNoReleaseProvider, spec.ID)
	}
	base := strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	if base == "" {
		base = defaultHashiCorpBaseURL
	}
	indexURL := fmt.Sprintf("%s/%s/index.json", base, url.PathEscape(product))
	headers := http.Header{"Accept": {"application/json"}, "User-Agent": {"NativeIDEA"}}
	allowed := p.allowedHosts()
	resp, err := doHTTPGetWithAllowedHosts(ctx, p.httpClient(), indexURL, headers, allowed)
	if err != nil {
		return ReleaseInfo{}, fmt.Errorf("hashicorp release check for %s failed (%s%s): %w", spec.ID, indexURL, proxyRouteLabel(p.ProxyRoute, ctx, indexURL), err)
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxMetadataResponseBytes))
	status := resp.StatusCode
	_ = resp.Body.Close()
	if readErr != nil {
		return ReleaseInfo{}, readErr
	}
	if status < 200 || status >= 300 {
		return ReleaseInfo{}, fmt.Errorf("hashicorp release check for %s returned HTTP %d%s", spec.ID, status, proxyRouteLabel(p.ProxyRoute, ctx, indexURL))
	}
	var payload struct {
		Versions map[string]struct {
			Version string `json:"version"`
			Shasums string `json:"shasums"`
			Builds  []struct {
				OS       string `json:"os"`
				Arch     string `json:"arch"`
				Filename string `json:"filename"`
				URL      string `json:"url"`
			} `json:"builds"`
		} `json:"versions"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ReleaseInfo{}, fmt.Errorf("decode hashicorp index for %s: %w", spec.ID, err)
	}

	goos := runtime.GOOS
	goarch := runtime.GOARCH
	if p.GOOS != "" {
		goos = p.GOOS
	}
	if p.GOARCH != "" {
		goarch = p.GOARCH
	}

	versions := make([]string, 0, len(payload.Versions))
	for v := range payload.Versions {
		versions = append(versions, v)
	}
	// Sort descending by semver (preferring stable releases over prereleases).
	slices.SortFunc(versions, func(a, b string) int {
		aPre := strings.Contains(a, "-")
		bPre := strings.Contains(b, "-")
		if aPre != bPre {
			if !aPre {
				return -1
			}
			return 1
		}
		return compareVersion(b, a)
	})

	var fallbackVer string
	for _, v := range versions {
		entry := payload.Versions[v]
		if fallbackVer == "" {
			fallbackVer = sanitizeInstalledVersion(v)
		}
		selectedIdx := -1
		winArmFallbackIdx := -1
		for i, b := range entry.Builds {
			if strings.TrimSpace(b.URL) == "" {
				continue
			}
			if strings.EqualFold(b.OS, goos) && strings.EqualFold(b.Arch, goarch) {
				selectedIdx = i
				break
			}
			if goos == "windows" && goarch == "arm64" && winArmFallbackIdx < 0 &&
				strings.EqualFold(b.OS, "windows") && strings.EqualFold(b.Arch, "amd64") {
				winArmFallbackIdx = i
			}
		}
		if selectedIdx < 0 {
			selectedIdx = winArmFallbackIdx
		}
		if selectedIdx < 0 {
			continue
		}
		b := entry.Builds[selectedIdx]
		dlURL := strings.TrimSpace(b.URL)
		parsedDL, err := validateDownloadURL(dlURL)
		if err != nil {
			return ReleaseInfo{}, err
		}
		if !hostMatchesAllowlist(parsedDL, allowed) {
			return ReleaseInfo{}, fmt.Errorf("%w: hashicorp build host %q is not in allowlist", ErrInvalidDownloadURL, parsedDL.Host)
		}
		var expectedSHA string
		if shasumsFile := strings.TrimSpace(entry.Shasums); shasumsFile != "" && !strings.ContainsAny(shasumsFile, "/\\\r\n") {
			fname := strings.TrimSpace(b.Filename)
			if fname == "" {
				if parsed, err := url.Parse(dlURL); err == nil {
					parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
					if len(parts) > 0 {
						fname = parts[len(parts)-1]
					}
				}
			}
			if fname != "" {
				sumsURL := fmt.Sprintf("%s/%s/%s/%s", base, url.PathEscape(product), url.PathEscape(v), url.PathEscape(shasumsFile))
				sha, shaErr := p.fetchBuildSHA256(ctx, sumsURL, fname, spec.ID)
				if shaErr != nil {
					return ReleaseInfo{}, shaErr
				}
				expectedSHA = sha
			}
		}
		ver := sanitizeInstalledVersion(v)
		return ReleaseInfo{
			Version: ver,
			Asset: &ReleaseAsset{
				Version:    ver,
				URL:        dlURL,
				SHA256:     expectedSHA,
				Format:     ArchiveZip,
				BinaryName: spec.BinaryName,
			},
		}, nil
	}
	return ReleaseInfo{Version: fallbackVer}, nil
}

func (p *HashiCorpReleaseProvider) fetchBuildSHA256(ctx context.Context, sumsURL, filename, toolID string) (string, error) {
	headers := http.Header{"Accept": {"text/plain"}, "User-Agent": {"NativeIDEA"}}
	resp, err := doHTTPGetWithAllowedHosts(ctx, p.httpClient(), sumsURL, headers, p.allowedHosts())
	if err != nil {
		return "", fmt.Errorf("hashicorp checksum fetch for %s failed (%s%s): %w", toolID, sumsURL, proxyRouteLabel(p.ProxyRoute, ctx, sumsURL), err)
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	status := resp.StatusCode
	_ = resp.Body.Close()
	if readErr != nil {
		return "", readErr
	}
	if status < 200 || status >= 300 {
		return "", fmt.Errorf("hashicorp checksum fetch for %s returned HTTP %d%s", toolID, status, proxyRouteLabel(p.ProxyRoute, ctx, sumsURL))
	}
	for _, line := range strings.Split(string(body), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 2 {
			continue
		}
		target := strings.TrimPrefix(fields[1], "*")
		if target == filename {
			if !isValidSHA256Hex(fields[0]) {
				return "", fmt.Errorf("invalid sha256 checksum in %s for %s", sumsURL, filename)
			}
			return strings.ToLower(fields[0]), nil
		}
	}
	return "", fmt.Errorf("checksum entry for %s not found in %s", filename, sumsURL)
}

// EclipseJDTLSProvider resolves official Eclipse JDT.LS tarballs from download.eclipse.org.
type EclipseJDTLSProvider struct {
	Client     *http.Client
	BaseURL    string // defaults to "https://download.eclipse.org/jdtls"
	ProxyRoute func(ctx context.Context, rawURL string) string
}

func (p *EclipseJDTLSProvider) httpClient() *http.Client {
	if p != nil && p.Client != nil {
		return p.Client
	}
	return http.DefaultClient
}

var (
	eclipseJDTLSHrefVersionRe     = regexp.MustCompile(`href="(\d+\.\d+\.\d+)/?"`)
	eclipseJDTLSFilenameVersionRe = regexp.MustCompile(`jdt-language-server-(\d+\.\d+\.\d+)\b`)
)

func (p *EclipseJDTLSProvider) allowedHosts() []string {
	allowed := []string{"download.eclipse.org", "www.eclipse.org", "archive.eclipse.org"}
	if h := allowedHostFromBaseURL(p.BaseURL); h != "" {
		allowed = appendAllowedHost(allowed, h)
	}
	return allowed
}

func (p *EclipseJDTLSProvider) LatestRelease(ctx context.Context, spec ToolSpec) (ReleaseInfo, error) {
	base := strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	if base == "" {
		base = defaultEclipseJDTLSBase
	}
	headers := http.Header{"Accept": {"text/html,text/plain"}, "User-Agent": {"NativeIDEA"}}
	allowed := p.allowedHosts()

	// 1. Try latest milestone release first.
	milestonesURL := base + "/milestones/"
	if resp, err := doHTTPGetWithAllowedHosts(ctx, p.httpClient(), milestonesURL, headers, allowed); err == nil {
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxMetadataResponseBytes))
		status := resp.StatusCode
		_ = resp.Body.Close()
		if readErr == nil && status >= 200 && status < 300 {
			matches := eclipseJDTLSHrefVersionRe.FindAllStringSubmatch(string(body), -1)
			seen := make(map[string]struct{}, len(matches))
			versions := make([]string, 0, len(matches))
			for _, m := range matches {
				if len(m) == 2 {
					if _, dup := seen[m[1]]; !dup {
						seen[m[1]] = struct{}{}
						versions = append(versions, m[1])
					}
				}
			}
			slices.SortFunc(versions, func(a, b string) int { return compareVersion(b, a) })
			for _, ver := range versions[:min(len(versions), 5)] {
				latestTxtURL := fmt.Sprintf("%s/milestones/%s/latest.txt", base, ver)
				if info, ok := p.resolveJDTLSFileFromLatestTxt(ctx, latestTxtURL, fmt.Sprintf("%s/milestones/%s/", base, ver), ver, spec); ok {
					return info, nil
				}
			}
		}
	}

	// 2. Fallback to official snapshots/latest.txt.
	snapTxtURL := base + "/snapshots/latest.txt"
	if info, ok := p.resolveJDTLSFileFromLatestTxt(ctx, snapTxtURL, base+"/snapshots/", "", spec); ok {
		return info, nil
	}
	return ReleaseInfo{}, fmt.Errorf("eclipse jdtls release check failed (%s%s)", base, proxyRouteLabel(p.ProxyRoute, ctx, base))
}

func (p *EclipseJDTLSProvider) resolveJDTLSFileFromLatestTxt(ctx context.Context, latestTxtURL, dirPrefix, fallbackVersion string, spec ToolSpec) (ReleaseInfo, bool) {
	headers := http.Header{"Accept": {"text/plain"}, "User-Agent": {"NativeIDEA"}}
	allowed := p.allowedHosts()
	resp, err := doHTTPGetWithAllowedHosts(ctx, p.httpClient(), latestTxtURL, headers, allowed)
	if err != nil {
		return ReleaseInfo{}, false
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4096))
	status := resp.StatusCode
	_ = resp.Body.Close()
	if readErr != nil || status < 200 || status >= 300 {
		return ReleaseInfo{}, false
	}
	filename := strings.TrimSpace(string(body))
	if filename == "" || strings.ContainsAny(filename, "/\\\r\n") || !strings.HasSuffix(strings.ToLower(filename), ".tar.gz") {
		return ReleaseInfo{}, false
	}
	ver := fallbackVersion
	if ver == "" {
		if m := eclipseJDTLSFilenameVersionRe.FindStringSubmatch(filename); len(m) == 2 {
			ver = m[1]
		}
	}
	ver = sanitizeInstalledVersion(ver)
	if ver == "" {
		ver = "latest"
	}
	tarballURL := dirPrefix + filename
	sha256Hex, sri := fetchCompanionDigest(ctx, p.httpClient(), tarballURL, filename, []string{
		tarballURL + ".sha256",
		tarballURL + ".sha512",
		dirPrefix + "SHA256SUMS",
		dirPrefix + "checksums.sha256",
	}, allowed)
	return ReleaseInfo{
		Version: ver,
		Asset: &ReleaseAsset{
			Version:    ver,
			URL:        tarballURL,
			SHA256:     sha256Hex,
			Integrity:  sri,
			Format:     ArchiveTarGz,
			BinaryName: spec.BinaryName,
		},
	}, true
}

func resolveOpenVSXSHA256(ctx context.Context, client *http.Client, inlineSHA, filesSHA, dlURL string, allowedHosts []string) string {
	for _, raw := range []string{inlineSHA, filesSHA} {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if isValidSHA256Hex(s) {
			return strings.ToLower(s)
		}
		if parsed := parseGitHubDigest(s); parsed != "" {
			return parsed
		}
		if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
			if _, err := validateDownloadURL(s); err == nil {
				if hex256, _ := fetchCompanionDigest(ctx, client, dlURL, filepath.Base(dlURL), []string{s}, allowedHosts); hex256 != "" {
					return hex256
				}
			}
		}
	}
	if dlURL != "" {
		if hex256, _ := fetchCompanionDigest(ctx, client, dlURL, filepath.Base(dlURL), []string{dlURL + ".sha256"}, allowedHosts); hex256 != "" {
			return hex256
		}
	}
	return ""
}

// fetchCompanionDigest fetches trusted companion checksum files (.sha256,
// .sha512, .sha1, or SHA256SUMS manifests) enforcing allowedHosts on initial URL
// and every redirect hop, returning either a 64-char SHA-256 hex string or an
// SRI integrity string ("sha512-..." / "sha1-...").
func fetchCompanionDigest(ctx context.Context, client *http.Client, assetURL, assetName string, candidateURLs, allowedHosts []string) (sha256Hex string, sri string) {
	if ctx == nil {
		return "", ""
	}
	headers := http.Header{"Accept": {"text/plain"}, "User-Agent": {"NativeIDEA"}}
	if assetName == "" && assetURL != "" {
		if u, err := url.Parse(assetURL); err == nil {
			assetName = filepath.Base(u.Path)
		}
	}
	for _, u := range candidateURLs {
		if u == "" {
			continue
		}
		if _, err := validateDownloadURL(u); err != nil {
			continue
		}
		resp, err := doHTTPGetWithAllowedHosts(ctx, client, u, headers, allowedHosts)
		if err != nil {
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
		status := resp.StatusCode
		_ = resp.Body.Close()
		if readErr != nil || status < 200 || status >= 300 {
			continue
		}
		text := strings.TrimSpace(string(body))
		if text == "" {
			continue
		}
		if sha := parseChecksumFileForAsset(text, assetName); sha != "" {
			return sha, ""
		}
		// Single-token hex digest (.sha256 / .sha512 / .sha1) as served by Maven Central / Eclipse / OpenVSX.
		tok := strings.Fields(text)[0]
		tok = strings.TrimSpace(tok)
		if isValidSHA256Hex(tok) {
			return strings.ToLower(tok), ""
		}
		if len(tok) == sha512.Size*2 {
			if raw, decErr := hex.DecodeString(tok); decErr == nil && len(raw) == sha512.Size {
				return "", "sha512-" + base64.StdEncoding.EncodeToString(raw)
			}
		}
		if len(tok) == sha1.Size*2 {
			if raw, decErr := hex.DecodeString(tok); decErr == nil && len(raw) == sha1.Size {
				return "", "sha1-" + base64.StdEncoding.EncodeToString(raw)
			}
		}
	}
	return "", ""
}

// ZigReleaseProvider resolves official Zig toolchains from ziglang.org/download/index.json.
type ZigReleaseProvider struct {
	Client     *http.Client
	BaseURL    string // defaults to "https://ziglang.org/download"
	ProxyRoute func(ctx context.Context, rawURL string) string
	GOOS       string
	GOARCH     string
}

func (p *ZigReleaseProvider) httpClient() *http.Client {
	if p != nil && p.Client != nil {
		return p.Client
	}
	return http.DefaultClient
}

func zigPlatformKey(goos, goarch string) string {
	osPart := goos
	if goos == "darwin" {
		osPart = "macos"
	}
	archPart := goarch
	switch goarch {
	case "amd64":
		archPart = "x86_64"
	case "arm64":
		archPart = "aarch64"
	case "386":
		archPart = "x86"
	}
	return archPart + "-" + osPart
}

func (p *ZigReleaseProvider) allowedHosts() []string {
	base := strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	if base == "" {
		base = defaultZigDownloadBaseURL
	}
	return appendAllowedHost(nil, allowedHostFromBaseURL(base))
}

func (p *ZigReleaseProvider) LatestRelease(ctx context.Context, spec ToolSpec) (ReleaseInfo, error) {
	base := strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	if base == "" {
		base = defaultZigDownloadBaseURL
	}
	indexURL := base + "/index.json"
	headers := http.Header{"Accept": {"application/json"}, "User-Agent": {"NativeIDEA"}}
	allowed := p.allowedHosts()
	resp, err := doHTTPGetWithAllowedHosts(ctx, p.httpClient(), indexURL, headers, allowed)
	if err != nil {
		return ReleaseInfo{}, fmt.Errorf("zig release check failed (%s%s): %w", indexURL, proxyRouteLabel(p.ProxyRoute, ctx, indexURL), err)
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxMetadataResponseBytes))
	status := resp.StatusCode
	_ = resp.Body.Close()
	if readErr != nil {
		return ReleaseInfo{}, readErr
	}
	if status < 200 || status >= 300 {
		return ReleaseInfo{}, fmt.Errorf("zig release check returned HTTP %d%s", status, proxyRouteLabel(p.ProxyRoute, ctx, indexURL))
	}
	var raw map[string]map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return ReleaseInfo{}, fmt.Errorf("decode zig download index: %w", err)
	}

	goos := runtime.GOOS
	goarch := runtime.GOARCH
	if p.GOOS != "" {
		goos = p.GOOS
	}
	if p.GOARCH != "" {
		goarch = p.GOARCH
	}
	targetKey := zigPlatformKey(goos, goarch)

	versions := make([]string, 0, len(raw))
	for v := range raw {
		if v == "master" {
			continue
		}
		versions = append(versions, v)
	}
	slices.SortFunc(versions, func(a, b string) int { return compareVersion(b, a) })

	for _, ver := range versions {
		entry := raw[ver]
		rawTarget, ok := entry[targetKey]
		if !ok {
			continue
		}
		var target struct {
			Tarball string `json:"tarball"`
			Shasum  string `json:"shasum"`
		}
		if err := json.Unmarshal(rawTarget, &target); err != nil || strings.TrimSpace(target.Tarball) == "" {
			continue
		}
		tarballURL := strings.TrimSpace(target.Tarball)
		parsedTar, err := validateDownloadURL(tarballURL)
		if err != nil {
			return ReleaseInfo{}, err
		}
		if !hostMatchesAllowlist(parsedTar, allowed) {
			return ReleaseInfo{}, fmt.Errorf("%w: zig tarball host %q is not in allowlist", ErrInvalidDownloadURL, parsedTar.Host)
		}
		shasum := strings.ToLower(strings.TrimSpace(target.Shasum))
		if !isValidSHA256Hex(shasum) {
			return ReleaseInfo{}, fmt.Errorf("%w: zig release %s for %s missing valid sha256 checksum", ErrChecksumMismatch, ver, targetKey)
		}
		cleanVer := sanitizeInstalledVersion(ver)
		return ReleaseInfo{
			Version: cleanVer,
			Asset: &ReleaseAsset{
				Version:    cleanVer,
				URL:        tarballURL,
				SHA256:     shasum,
				BinaryName: spec.BinaryName,
			},
		}, nil
	}
	if len(versions) > 0 {
		return ReleaseInfo{Version: sanitizeInstalledVersion(versions[0])}, nil
	}
	return ReleaseInfo{}, fmt.Errorf("zig download index has no releases")
}

func proxyRouteLabel(fn func(ctx context.Context, rawURL string) string, ctx context.Context, rawURL string) string {
	if fn == nil {
		return ""
	}
	if via := strings.TrimSpace(fn(ctx, rawURL)); via != "" {
		return " via " + via
	}
	return ""
}
