package toolchain

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"unicode"
)

const (
	defaultNPMRegistryURL = "https://registry.npmjs.org"
	defaultPyPIBaseURL    = "https://pypi.org"
	defaultGoProxyURL     = "https://proxy.golang.org"
)

// NPMRegistryProvider queries the npm registry for the latest published
// version and integrity metadata (dist.integrity / dist.shasum) of npm-based tools.
type NPMRegistryProvider struct {
	Client     *http.Client
	BaseURL    string // defaults to "https://registry.npmjs.org"
	ProxyRoute func(ctx context.Context, rawURL string) string
}

func (p *NPMRegistryProvider) httpClient() *http.Client {
	if p != nil && p.Client != nil {
		return p.Client
	}
	return http.DefaultClient
}

func (p *NPMRegistryProvider) LatestRelease(ctx context.Context, spec ToolSpec) (ReleaseInfo, error) {
	if spec.PackageInstall == nil || len(spec.PackageInstall.NPMPackages) == 0 {
		return ReleaseInfo{}, fmt.Errorf("%w: %s has no npm package configured", ErrNoReleaseProvider, spec.ID)
	}
	pkgName := stripNPMPackageVersion(spec.PackageInstall.NPMPackages[0])
	if pkgName == "" {
		return ReleaseInfo{}, fmt.Errorf("%w: %s has empty npm package name", ErrNoReleaseProvider, spec.ID)
	}
	base := strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	if base == "" {
		base = defaultNPMRegistryURL
	}
	// Scoped npm packages like @vtsls/language-server use /@vtsls/language-server/latest.
	endpoint := fmt.Sprintf("%s/%s/latest", base, pkgName)
	headers := http.Header{"Accept": {"application/json"}, "User-Agent": {"NativeIDEA"}}
	resp, err := doHTTPGetWithRetry(ctx, p.httpClient(), endpoint, headers)
	if err != nil {
		return ReleaseInfo{}, fmt.Errorf("npm registry check for %s failed (%s%s): %w", spec.ID, endpoint, proxyRouteLabel(p.ProxyRoute, ctx, endpoint), err)
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxMetadataResponseBytes))
	status := resp.StatusCode
	_ = resp.Body.Close()
	if readErr != nil {
		return ReleaseInfo{}, readErr
	}
	if status < 200 || status >= 300 {
		return ReleaseInfo{}, fmt.Errorf("npm registry check for %s returned HTTP %d%s", spec.ID, status, proxyRouteLabel(p.ProxyRoute, ctx, endpoint))
	}
	var payload struct {
		Version string `json:"version"`
		Dist    struct {
			Tarball   string `json:"tarball"`
			Integrity string `json:"integrity"`
			Shasum    string `json:"shasum"`
		} `json:"dist"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ReleaseInfo{}, fmt.Errorf("decode npm metadata for %s: %w", spec.ID, err)
	}
	ver := sanitizeInstalledVersion(payload.Version)
	if ver == "" {
		return ReleaseInfo{}, fmt.Errorf("npm metadata for %s missing version", spec.ID)
	}
	var asset *ReleaseAsset
	if tarball := strings.TrimSpace(payload.Dist.Tarball); tarball != "" {
		if _, urlErr := validateDownloadURL(tarball); urlErr == nil {
			integrity := strings.TrimSpace(payload.Dist.Integrity)
			if integrity == "" {
				if raw, decErr := hex.DecodeString(strings.TrimSpace(payload.Dist.Shasum)); decErr == nil && len(raw) == 20 {
					integrity = "sha1-" + base64.StdEncoding.EncodeToString(raw)
				}
			}
			asset = &ReleaseAsset{
				Version:    ver,
				URL:        tarball,
				Integrity:  integrity,
				Format:     ArchiveTarGz,
				BinaryName: spec.BinaryName,
			}
		}
	}
	return ReleaseInfo{
		Version:    ver,
		Prerelease: isPrereleaseVersion(ver),
		Source:     ReleaseSourceNPM,
		Asset:      asset,
	}, nil
}

// PyPIReleaseProvider queries PyPI JSON metadata for Python package tools.
type PyPIReleaseProvider struct {
	Client     *http.Client
	BaseURL    string // defaults to "https://pypi.org"
	ProxyRoute func(ctx context.Context, rawURL string) string
}

func (p *PyPIReleaseProvider) httpClient() *http.Client {
	if p != nil && p.Client != nil {
		return p.Client
	}
	return http.DefaultClient
}

func (p *PyPIReleaseProvider) LatestRelease(ctx context.Context, spec ToolSpec) (ReleaseInfo, error) {
	if spec.PackageInstall == nil || len(spec.PackageInstall.PipPackages) == 0 {
		return ReleaseInfo{}, fmt.Errorf("%w: %s has no pip package configured", ErrNoReleaseProvider, spec.ID)
	}
	pkgName := stripPipPackageSpec(spec.PackageInstall.PipPackages[0])
	if pkgName == "" {
		return ReleaseInfo{}, fmt.Errorf("%w: %s has empty pip package name", ErrNoReleaseProvider, spec.ID)
	}
	base := strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	if base == "" {
		base = defaultPyPIBaseURL
	}
	endpoint := fmt.Sprintf("%s/pypi/%s/json", base, url.PathEscape(pkgName))
	headers := http.Header{"Accept": {"application/json"}, "User-Agent": {"NativeIDEA"}}
	resp, err := doHTTPGetWithRetry(ctx, p.httpClient(), endpoint, headers)
	if err != nil {
		return ReleaseInfo{}, fmt.Errorf("pypi check for %s failed (%s%s): %w", spec.ID, endpoint, proxyRouteLabel(p.ProxyRoute, ctx, endpoint), err)
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxMetadataResponseBytes))
	status := resp.StatusCode
	_ = resp.Body.Close()
	if readErr != nil {
		return ReleaseInfo{}, readErr
	}
	if status < 200 || status >= 300 {
		return ReleaseInfo{}, fmt.Errorf("pypi check for %s returned HTTP %d%s", spec.ID, status, proxyRouteLabel(p.ProxyRoute, ctx, endpoint))
	}
	var payload struct {
		Info struct {
			Version string `json:"version"`
		} `json:"info"`
		URLs []struct {
			Filename    string `json:"filename"`
			PackageType string `json:"packagetype"`
			URL         string `json:"url"`
			Digests     struct {
				SHA256 string `json:"sha256"`
			} `json:"digests"`
		} `json:"urls"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ReleaseInfo{}, fmt.Errorf("decode pypi metadata for %s: %w", spec.ID, err)
	}
	ver := sanitizeInstalledVersion(payload.Info.Version)
	if ver == "" {
		return ReleaseInfo{}, fmt.Errorf("pypi metadata for %s missing version", spec.ID)
	}
	// Prefer a pure-Python universal wheel (py3-none-any / py2.py3-none-any),
	// then any wheel, then sdist — always requiring a valid SHA-256 digest.
	var (
		bestScore = -1
		asset     *ReleaseAsset
	)
	for _, u := range payload.URLs {
		rawURL := strings.TrimSpace(u.URL)
		if rawURL == "" || !isValidSHA256Hex(u.Digests.SHA256) {
			continue
		}
		if _, urlErr := validateDownloadURL(rawURL); urlErr != nil {
			continue
		}
		lowerName := strings.ToLower(strings.TrimSpace(u.Filename))
		if lowerName == "" {
			lowerName = strings.ToLower(rawURL)
		}
		score := 1
		switch {
		case u.PackageType == "bdist_wheel" && strings.Contains(lowerName, "-none-any.whl"):
			score = 4
		case strings.HasSuffix(lowerName, "-none-any.whl"):
			score = 4
		case u.PackageType == "bdist_wheel" || strings.HasSuffix(lowerName, ".whl"):
			score = 2
		case u.PackageType == "sdist" || strings.HasSuffix(lowerName, ".tar.gz") || strings.HasSuffix(lowerName, ".zip"):
			score = 3
		}
		if score > bestScore {
			bestScore = score
			asset = &ReleaseAsset{
				Version:    ver,
				URL:        rawURL,
				SHA256:     strings.ToLower(strings.TrimSpace(u.Digests.SHA256)),
				BinaryName: spec.BinaryName,
			}
		}
	}
	return ReleaseInfo{
		Version:    ver,
		Prerelease: isPrereleaseVersion(ver),
		Source:     ReleaseSourcePyPI,
		Asset:      asset,
	}, nil
}

// GoProxyReleaseProvider queries the Go module proxy for latest versions of
// go-installable tools (e.g. gopls, dlv).
type GoProxyReleaseProvider struct {
	Client     *http.Client
	BaseURL    string // defaults to "https://proxy.golang.org"
	ProxyRoute func(ctx context.Context, rawURL string) string
}

func (p *GoProxyReleaseProvider) httpClient() *http.Client {
	if p != nil && p.Client != nil {
		return p.Client
	}
	return http.DefaultClient
}

func escapeGoModulePath(mod string) string {
	var b strings.Builder
	for _, r := range mod {
		if unicode.IsUpper(r) {
			b.WriteByte('!')
			b.WriteRune(unicode.ToLower(r))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func goModulePathFromInstallPkg(goPkg string) string {
	pkg, _, _ := strings.Cut(strings.TrimSpace(goPkg), "@")
	// Known sub-package layouts where the Go module root differs from the cmd path.
	if idx := strings.Index(pkg, "/cmd/"); idx > 0 {
		return pkg[:idx]
	}
	return pkg
}

func (p *GoProxyReleaseProvider) LatestRelease(ctx context.Context, spec ToolSpec) (ReleaseInfo, error) {
	if spec.PackageInstall == nil || strings.TrimSpace(spec.PackageInstall.GoPackage) == "" {
		return ReleaseInfo{}, fmt.Errorf("%w: %s has no Go package configured", ErrNoReleaseProvider, spec.ID)
	}
	modPath := goModulePathFromInstallPkg(spec.PackageInstall.GoPackage)
	if modPath == "" {
		return ReleaseInfo{}, fmt.Errorf("%w: %s has empty Go module path", ErrNoReleaseProvider, spec.ID)
	}
	base := strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	if base == "" {
		base = defaultGoProxyURL
	}
	endpoint := fmt.Sprintf("%s/%s/@latest", base, escapeGoModulePath(modPath))
	headers := http.Header{"Accept": {"application/json"}, "User-Agent": {"NativeIDEA"}}
	resp, err := doHTTPGetWithRetry(ctx, p.httpClient(), endpoint, headers)
	if err != nil {
		return ReleaseInfo{}, fmt.Errorf("go proxy check for %s failed (%s%s): %w", spec.ID, endpoint, proxyRouteLabel(p.ProxyRoute, ctx, endpoint), err)
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxMetadataResponseBytes))
	status := resp.StatusCode
	_ = resp.Body.Close()
	if readErr != nil {
		return ReleaseInfo{}, readErr
	}
	if status < 200 || status >= 300 {
		return ReleaseInfo{}, fmt.Errorf("go proxy check for %s returned HTTP %d%s", spec.ID, status, proxyRouteLabel(p.ProxyRoute, ctx, endpoint))
	}
	var payload struct {
		Version string `json:"Version"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ReleaseInfo{}, fmt.Errorf("decode go proxy metadata for %s: %w", spec.ID, err)
	}
	ver := sanitizeInstalledVersion(payload.Version)
	if ver == "" {
		return ReleaseInfo{}, fmt.Errorf("go proxy metadata for %s missing version", spec.ID)
	}
	return ReleaseInfo{
		Version:    ver,
		Prerelease: isPrereleaseVersion(ver),
		Source:     ReleaseSourceGoProxy,
	}, nil
}

func stripPipPackageSpec(pkg string) string {
	pkg = strings.TrimSpace(pkg)
	for _, sep := range []string{"==", ">=", "<=", "~=", "!=", ">", "<", "[", ";"} {
		if idx := strings.Index(pkg, sep); idx >= 0 {
			pkg = pkg[:idx]
		}
	}
	return strings.TrimSpace(pkg)
}
