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
	"runtime"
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

type pypiFileEntry struct {
	Filename    string `json:"filename"`
	PackageType string `json:"packagetype"`
	URL         string `json:"url"`
	Yanked      bool   `json:"yanked"`
	Digests     struct {
		SHA256 string `json:"sha256"`
	} `json:"digests"`
}

// ResolvePackageWheel queries this trusted PyPI JSON API endpoint for pkgName,
// selects the highest non-yanked compatible wheel satisfying versionSpec (if
// non-empty) with a valid SHA-256 digest, and returns its ReleaseInfo.
func (p *PyPIReleaseProvider) ResolvePackageWheel(ctx context.Context, pkgName, versionSpec string) (ReleaseInfo, error) {
	pkgName = strings.TrimSpace(pkgName)
	if pkgName == "" {
		return ReleaseInfo{}, fmt.Errorf("%w: empty PyPI package name", ErrNoReleaseProvider)
	}
	base := strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	if base == "" {
		base = "https://pypi.org"
	}
	endpoint := base + "/pypi/" + url.PathEscape(pkgName) + "/json"
	if _, err := validateDownloadURL(endpoint); err != nil {
		return ReleaseInfo{}, err
	}
	resp, err := doHTTPGetWithRetry(ctx, p.httpClient(), endpoint, http.Header{
		"Accept":     {"application/json"},
		"User-Agent": {"NativeIDEA"},
	})
	if err != nil {
		return ReleaseInfo{}, fmt.Errorf("pypi dep lookup for %s%s: %w", pkgName, proxyRouteLabel(p.ProxyRoute, ctx, endpoint), err)
	}
	status := resp.StatusCode
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxMetadataResponseBytes))
	_ = resp.Body.Close()
	if readErr != nil {
		return ReleaseInfo{}, readErr
	}
	if status < 200 || status >= 300 {
		return ReleaseInfo{}, fmt.Errorf("pypi dep lookup for %s returned HTTP %d%s", pkgName, status, proxyRouteLabel(p.ProxyRoute, ctx, endpoint))
	}
	var payload struct {
		Info struct {
			Version string `json:"version"`
		} `json:"info"`
		URLs     []pypiFileEntry            `json:"urls"`
		Releases map[string][]pypiFileEntry `json:"releases"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ReleaseInfo{}, fmt.Errorf("decode pypi dep metadata for %s: %w", pkgName, err)
	}

	pickWheel := func(ver string, files []pypiFileEntry) *ReleaseAsset {
		var (
			bestScore = -1
			best      *ReleaseAsset
		)
		for _, u := range files {
			if u.Yanked {
				continue
			}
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
			if !strings.HasSuffix(lowerName, ".whl") {
				continue
			}
			score := wheelPlatformCompatibilityScore(lowerName)
			if score <= 0 {
				continue
			}
			if score > bestScore {
				bestScore = score
				best = &ReleaseAsset{
					Version: ver,
					URL:     rawURL,
					SHA256:  strings.ToLower(strings.TrimSpace(u.Digests.SHA256)),
				}
			}
		}
		return best
	}

	// Build candidate versions from releases (if present) plus info.version.
	type verCand struct {
		ver   string
		files []pypiFileEntry
	}
	var cands []verCand
	seenVer := make(map[string]bool)
	for rawVer, files := range payload.Releases {
		v := sanitizeInstalledVersion(rawVer)
		if v == "" || len(files) == 0 {
			continue
		}
		if !matchesPEP440Specifier(v, versionSpec) {
			continue
		}
		seenVer[v] = true
		cands = append(cands, verCand{ver: v, files: files})
	}
	if infoVer := sanitizeInstalledVersion(payload.Info.Version); infoVer != "" && len(payload.URLs) > 0 && !seenVer[infoVer] {
		if matchesPEP440Specifier(infoVer, versionSpec) {
			cands = append(cands, verCand{ver: infoVer, files: payload.URLs})
		}
	}
	if len(cands) == 0 {
		return ReleaseInfo{}, fmt.Errorf("no compatible PyPI release for %s%s", pkgName, versionSpec)
	}
	// Prefer highest non-prerelease version; fall back to prerelease only if none match.
	bestIdx := -1
	var bestAsset *ReleaseAsset
	for _, allowPre := range []bool{false, true} {
		for i := range cands {
			if !allowPre && isPrereleaseVersion(cands[i].ver) {
				continue
			}
			asset := pickWheel(cands[i].ver, cands[i].files)
			if asset == nil {
				continue
			}
			if bestIdx < 0 || compareVersion(cands[i].ver, cands[bestIdx].ver) > 0 {
				bestIdx = i
				bestAsset = asset
			}
		}
		if bestIdx >= 0 {
			break
		}
	}
	if bestIdx < 0 || bestAsset == nil {
		return ReleaseInfo{}, fmt.Errorf("%w: PyPI package %s%s has no compatible wheel with SHA-256 digest", ErrMissingChecksum, pkgName, versionSpec)
	}
	return ReleaseInfo{
		Version:    cands[bestIdx].ver,
		Prerelease: isPrereleaseVersion(cands[bestIdx].ver),
		Source:     ReleaseSourcePyPI,
		Asset:      bestAsset,
	}, nil
}

func wheelPlatformCompatibilityScore(lowerName string) int {
	if strings.HasSuffix(lowerName, "-none-any.whl") {
		return 100
	}
	// Platform-specific wheels: require OS + arch match.
	switch runtime.GOOS {
	case "darwin":
		if !strings.Contains(lowerName, "macosx") {
			return 0
		}
		if runtime.GOARCH == "arm64" && (strings.Contains(lowerName, "arm64") || strings.Contains(lowerName, "universal2")) {
			return 50
		}
		if runtime.GOARCH == "amd64" && (strings.Contains(lowerName, "x86_64") || strings.Contains(lowerName, "universal2")) {
			return 50
		}
		return 0
	case "linux":
		if !strings.Contains(lowerName, "manylinux") && !strings.Contains(lowerName, "linux_") {
			return 0
		}
		if runtime.GOARCH == "amd64" && strings.Contains(lowerName, "x86_64") {
			return 50
		}
		if runtime.GOARCH == "arm64" && strings.Contains(lowerName, "aarch64") {
			return 50
		}
		return 0
	case "windows":
		if runtime.GOARCH == "amd64" && strings.Contains(lowerName, "win_amd64") {
			return 50
		}
		if runtime.GOARCH == "arm64" && strings.Contains(lowerName, "win_arm64") {
			return 50
		}
		return 0
	default:
		return 0
	}
}

// matchesPEP440Specifier checks whether version satisfies a comma-separated
// PEP 440 specifier list (e.g. ">=1.1.2,<2.0", "==1.0.*", "~=1.2").
func matchesPEP440Specifier(version, spec string) bool {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return true
	}
	for _, rawClause := range strings.Split(spec, ",") {
		clause := strings.TrimSpace(rawClause)
		if clause == "" {
			continue
		}
		var op, target string
		for _, cand := range []string{"===", "==", "!=", "<=", ">=", "~=", "<", ">"} {
			if strings.HasPrefix(clause, cand) {
				op = cand
				target = strings.TrimSpace(strings.TrimPrefix(clause, cand))
				break
			}
		}
		if op == "" || target == "" {
			return false
		}
		if strings.HasSuffix(target, ".*") {
			prefix := strings.TrimSuffix(target, ".*")
			matched := version == prefix || strings.HasPrefix(version, prefix+".")
			if op == "==" && !matched {
				return false
			}
			if op == "!=" && matched {
				return false
			}
			continue
		}
		cmp := compareVersion(version, target)
		switch op {
		case "===":
			if version != target {
				return false
			}
		case "==":
			if cmp != 0 {
				return false
			}
		case "!=":
			if cmp == 0 {
				return false
			}
		case ">=":
			if cmp < 0 {
				return false
			}
		case "<=":
			if cmp > 0 {
				return false
			}
		case ">":
			if cmp <= 0 {
				return false
			}
		case "<":
			if cmp >= 0 {
				return false
			}
		case "~=":
			if cmp < 0 {
				return false
			}
			// Compatible release ~=X.Y.Z means >=X.Y.Z, ==X.Y.*
			parts := strings.Split(target, ".")
			if len(parts) >= 2 {
				prefix := strings.Join(parts[:len(parts)-1], ".")
				if version != prefix && !strings.HasPrefix(version, prefix+".") {
					return false
				}
			}
		}
	}
	return true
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
