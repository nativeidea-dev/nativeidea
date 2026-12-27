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
	"regexp"
	"runtime"
	"strconv"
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

func (p *NPMRegistryProvider) metadataAllowedHosts() []string {
	base := strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	if base == "" {
		base = defaultNPMRegistryURL
	}
	return appendAllowedHost(nil, allowedHostFromBaseURL(base))
}

func (p *NPMRegistryProvider) artifactAllowedHosts() []string {
	allowed := []string{"registry.npmjs.org"}
	if h := allowedHostFromBaseURL(p.BaseURL); h != "" {
		allowed = appendAllowedHost(allowed, h)
	}
	return allowed
}

func (m *Manager) allowedHostsForNPMDownload(_ *url.URL) []string {
	var allowed []string
	if m != nil && m.provider != nil {
		if hp, ok := m.provider.(AllowedDownloadHostsProvider); ok {
			for _, h := range hp.AllowedDownloadHosts() {
				if strings.Contains(h, "://") {
					allowed = appendAllowedHost(allowed, allowedHostFromBaseURL(h))
				} else {
					allowed = appendAllowedHost(allowed, strings.ToLower(strings.TrimSpace(h)))
				}
			}
		}
		switch p := m.provider.(type) {
		case *NPMRegistryProvider:
			allowed = appendAllowedHosts(allowed, p.artifactAllowedHosts())
		case *CompositeReleaseProvider:
			if p.NPM != nil {
				allowed = appendAllowedHosts(allowed, p.NPM.artifactAllowedHosts())
			}
		}
	}
	if m != nil {
		allowed = appendAllowedHosts(allowed, m.allowedDownloadHosts)
	}
	if len(allowed) == 0 {
		allowed = []string{"registry.npmjs.org"}
	}
	return allowed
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
	allowed := []string{allowedHostFromBaseURL(base)}
	// Scoped npm packages like @vtsls/language-server use /@vtsls/language-server/latest.
	endpoint := fmt.Sprintf("%s/%s/latest", base, pkgName)
	headers := http.Header{"Accept": {"application/json"}, "User-Agent": {"NativeIDEA"}}
	resp, err := doHTTPGetWithAllowedHosts(ctx, p.httpClient(), endpoint, headers, allowed)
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
	artAllowed := p.artifactAllowedHosts()
	if tarball := strings.TrimSpace(payload.Dist.Tarball); tarball != "" {
		if parsedTar, urlErr := validateDownloadURL(tarball); urlErr == nil && hostMatchesAllowlist(parsedTar, artAllowed) {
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

func (p *PyPIReleaseProvider) metadataAllowedHosts() []string {
	base := strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	if base == "" {
		base = defaultPyPIBaseURL
	}
	if h := allowedHostFromBaseURL(base); h != "" {
		return []string{h}
	}
	return []string{"pypi.org"}
}

func (p *PyPIReleaseProvider) artifactAllowedHosts() []string {
	allowed := []string{"files.pythonhosted.org", "pypi.org"}
	base := strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	if base != "" {
		if h := allowedHostFromBaseURL(base); h != "" && h != "pypi.org" && h != "files.pythonhosted.org" {
			allowed = append(allowed, h)
		}
	}
	return allowed
}

type pypiFileEntry struct {
	Filename       string `json:"filename"`
	PackageType    string `json:"packagetype"`
	URL            string `json:"url"`
	Yanked         bool   `json:"yanked"`
	RequiresPython string `json:"requires_python"`
	Digests        struct {
		SHA256 string `json:"sha256"`
	} `json:"digests"`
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
	resp, err := doHTTPGetWithAllowedHosts(ctx, p.httpClient(), endpoint, headers, p.metadataAllowedHosts())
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
		URLs []pypiFileEntry `json:"urls"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ReleaseInfo{}, fmt.Errorf("decode pypi metadata for %s: %w", spec.ID, err)
	}
	ver := sanitizeInstalledVersion(payload.Info.Version)
	if ver == "" {
		return ReleaseInfo{}, fmt.Errorf("pypi metadata for %s missing version", spec.ID)
	}
	env := currentPEP508Env("")
	// Strictly prefer compatible wheels over sdist, skip yanked files and
	// incompatible requires_python / platform / ABI / Python tags, always
	// requiring a valid SHA-256 digest and allowed artifact host.
	// P2-A: If no file matches the assumed host Python env, preserve the best
	// non-yanked digested wheel (then sdist) from allowedArtifactHosts so
	// installPythonFromVerifiedArtifact can probe the ACTUAL target venv Python
	// and PEP 425 tags before making the final compatibility decision!
	allowedArtifactHosts := p.artifactAllowedHosts()
	var (
		bestScore         = -1
		asset             *ReleaseAsset
		fallbackScore     = -1
		fallbackAsset     *ReleaseAsset
		digestedWheelCnt  int
		singleUnconstrUni bool
	)
	for _, u := range payload.URLs {
		if u.Yanked {
			continue
		}
		rawURL := strings.TrimSpace(u.URL)
		if rawURL == "" || !isValidSHA256Hex(u.Digests.SHA256) {
			continue
		}
		parsedURL, urlErr := validateDownloadURL(rawURL)
		if urlErr != nil || !hostMatchesAllowlist(parsedURL, allowedArtifactHosts) {
			continue
		}
		cand := &ReleaseAsset{
			Version:    ver,
			URL:        rawURL,
			SHA256:     strings.ToLower(strings.TrimSpace(u.Digests.SHA256)),
			BinaryName: spec.BinaryName,
		}
		lowerName := strings.ToLower(strings.TrimSpace(u.Filename))
		if lowerName == "" {
			lowerName = strings.ToLower(rawURL)
		}
		fbScore := 10
		if u.PackageType == "bdist_wheel" || strings.HasSuffix(lowerName, ".whl") {
			fbScore = 100
			digestedWheelCnt++
			if strings.TrimSpace(u.RequiresPython) == "" &&
				(strings.HasSuffix(lowerName, "-py3-none-any.whl") || strings.HasSuffix(lowerName, "-py2.py3-none-any.whl")) {
				singleUnconstrUni = true
			}
		}
		if fbScore > fallbackScore {
			fallbackScore = fbScore
			fallbackAsset = cand
		}
		if strings.TrimSpace(u.RequiresPython) != "" && !matchesPEP440Specifier(env.PythonFullVersion, u.RequiresPython) {
			continue
		}
		score := scorePyPIFileForEnv(u, env, true)
		if score <= 0 {
			continue
		}
		if score > bestScore {
			bestScore = score
			asset = cand
		}
	}
	if asset == nil {
		asset = fallbackAsset
	}
	// P2-02: Unless the release has a single unconstrained universal wheel,
	// defer downloading until after the target venv Python/PEP 425 tags are
	// probed so incompatible wheels (e.g. broken/404 cp312 on a 3.9 venv) are
	// never downloaded!
	if asset != nil && !(digestedWheelCnt == 1 && singleUnconstrUni) {
		asset.DeferWheelSelection = true
	}
	return ReleaseInfo{
		Version:    ver,
		Prerelease: isPEP440Prerelease(ver) || isPrereleaseVersion(ver),
		Source:     ReleaseSourcePyPI,
		Asset:      asset,
	}, nil
}

// ResolvePackageWheel queries this trusted PyPI JSON API endpoint for pkgName
// using the host's default PEP 508 environment.
func (p *PyPIReleaseProvider) ResolvePackageWheel(ctx context.Context, pkgName, versionSpec string) (ReleaseInfo, error) {
	return p.ResolvePackageWheelWithEnv(ctx, pkgName, versionSpec, currentPEP508Env(""))
}

// ResolvePackageExactVersionWithEnv selects a compatible wheel for pkgName
// matching exactVersion using EXACT full PEP 440 identity (including any local
// `+...` version segment, P2-03), so re-selecting `2.0.0` never accidentally
// picks `2.0.0+1` when both exist in the PyPI index.
func (p *PyPIReleaseProvider) ResolvePackageExactVersionWithEnv(ctx context.Context, pkgName, exactVersion string, env pep508Env) (ReleaseInfo, error) {
	cands, err := p.ResolvePackageCandidatesWithEnv(ctx, pkgName, "=="+exactVersion, env)
	if err != nil {
		return ReleaseInfo{}, err
	}
	for _, c := range cands {
		if comparePEP440Version(c.Version, exactVersion) == 0 {
			return c, nil
		}
	}
	return ReleaseInfo{}, fmt.Errorf("no compatible PyPI wheel matching exact version %s==%s", pkgName, exactVersion)
}

// ResolvePackageWheelWithEnv queries this trusted PyPI JSON API endpoint for
// pkgName, selects the highest non-yanked compatible wheel matching env
// (requires_python + Python/ABI/platform PEP 425 tags) and versionSpec with a
// valid SHA-256 digest and allowed artifact host, and returns its ReleaseInfo.
func (p *PyPIReleaseProvider) ResolvePackageWheelWithEnv(ctx context.Context, pkgName, versionSpec string, env pep508Env) (ReleaseInfo, error) {
	cands, err := p.ResolvePackageCandidatesWithEnv(ctx, pkgName, versionSpec, env)
	if err != nil {
		return ReleaseInfo{}, err
	}
	return cands[0], nil
}

// ResolvePackageCandidatesWithEnv queries this trusted PyPI JSON API endpoint
// for pkgName and returns ALL non-yanked compatible wheel versions matching env
// and versionSpec sorted in preference order (stable versions highest-first,
// followed by prereleases highest-first) for bounded backtracking resolution (P1-C).
func (p *PyPIReleaseProvider) ResolvePackageCandidatesWithEnv(ctx context.Context, pkgName, versionSpec string, env pep508Env) ([]ReleaseInfo, error) {
	pkgName = strings.TrimSpace(pkgName)
	if pkgName == "" {
		return nil, fmt.Errorf("%w: empty PyPI package name", ErrNoReleaseProvider)
	}
	base := strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	if base == "" {
		base = defaultPyPIBaseURL
	}
	endpoint := base + "/pypi/" + url.PathEscape(pkgName) + "/json"
	resp, err := doHTTPGetWithAllowedHosts(ctx, p.httpClient(), endpoint, http.Header{
		"Accept":     {"application/json"},
		"User-Agent": {"NativeIDEA"},
	}, p.metadataAllowedHosts())
	if err != nil {
		return nil, fmt.Errorf("pypi dep lookup for %s%s: %w", pkgName, proxyRouteLabel(p.ProxyRoute, ctx, endpoint), err)
	}
	status := resp.StatusCode
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxMetadataResponseBytes))
	_ = resp.Body.Close()
	if readErr != nil {
		return nil, readErr
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("pypi dep lookup for %s returned HTTP %d%s", pkgName, status, proxyRouteLabel(p.ProxyRoute, ctx, endpoint))
	}
	var payload struct {
		Info struct {
			Version string `json:"version"`
		} `json:"info"`
		URLs     []pypiFileEntry            `json:"urls"`
		Releases map[string][]pypiFileEntry `json:"releases"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("decode pypi dep metadata for %s: %w", pkgName, err)
	}

	allowedArtifactHosts := p.artifactAllowedHosts()
	pickWheel := func(ver string, files []pypiFileEntry) *ReleaseAsset {
		var (
			bestScore = -1
			best      *ReleaseAsset
		)
		for _, u := range files {
			if u.Yanked {
				continue
			}
			if strings.TrimSpace(u.RequiresPython) != "" && !matchesPEP440Specifier(env.PythonFullVersion, u.RequiresPython) {
				continue
			}
			rawURL := strings.TrimSpace(u.URL)
			if rawURL == "" || !isValidSHA256Hex(u.Digests.SHA256) {
				continue
			}
			parsedURL, urlErr := validateDownloadURL(rawURL)
			if urlErr != nil || !hostMatchesAllowlist(parsedURL, allowedArtifactHosts) {
				continue
			}
			score := scorePyPIFileForEnv(u, env, false)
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

	type verCand struct {
		ver   string
		files []pypiFileEntry
	}
	var cands []verCand
	seenVer := make(map[string]bool)
	for rawVer, files := range payload.Releases {
		v := sanitizeInstalledVersion(rawVer)
		if v == "" || len(files) == 0 || !isValidPEP440Version(v) {
			continue
		}
		if !matchesPEP440Specifier(v, versionSpec) {
			continue
		}
		seenVer[v] = true
		cands = append(cands, verCand{ver: v, files: files})
	}
	if infoVer := sanitizeInstalledVersion(payload.Info.Version); infoVer != "" && len(payload.URLs) > 0 && !seenVer[infoVer] && isValidPEP440Version(infoVer) {
		if matchesPEP440Specifier(infoVer, versionSpec) {
			cands = append(cands, verCand{ver: infoVer, files: payload.URLs})
		}
	}
	if len(cands) == 0 {
		return nil, fmt.Errorf("no compatible PyPI release for %s%s", pkgName, versionSpec)
	}

	var stable, pre []ReleaseInfo
	for _, c := range cands {
		asset := pickWheel(c.ver, c.files)
		if asset == nil {
			continue
		}
		ri := ReleaseInfo{
			Version:    c.ver,
			Prerelease: isPEP440Prerelease(c.ver),
			Source:     ReleaseSourcePyPI,
			Asset:      asset,
		}
		if ri.Prerelease {
			pre = append(pre, ri)
		} else {
			stable = append(stable, ri)
		}
	}
	if len(stable) == 0 && len(pre) == 0 {
		return nil, fmt.Errorf("%w: PyPI package %s%s has no compatible wheel with SHA-256 digest", ErrMissingChecksum, pkgName, versionSpec)
	}
	sortDesc := func(list []ReleaseInfo) {
		for i := 0; i < len(list); i++ {
			for j := i + 1; j < len(list); j++ {
				if comparePEP440Version(list[j].Version, list[i].Version) > 0 {
					list[i], list[j] = list[j], list[i]
				}
			}
		}
	}
	sortDesc(stable)
	sortDesc(pre)
	return append(stable, pre...), nil
}

// scorePyPIFileForEnv scores a PyPI distribution file for target env, strictly
// preferring compatible wheels over sdist and rejecting incompatible PEP 425
// Python, ABI, and platform tags.
func scorePyPIFileForEnv(u pypiFileEntry, env pep508Env, allowSdistFallback bool) int {
	lowerName := strings.ToLower(strings.TrimSpace(u.Filename))
	if lowerName == "" {
		lowerName = strings.ToLower(strings.TrimSpace(u.URL))
	}
	isWheel := u.PackageType == "bdist_wheel" || strings.HasSuffix(lowerName, ".whl")
	if !isWheel {
		if allowSdistFallback && (u.PackageType == "sdist" || strings.HasSuffix(lowerName, ".tar.gz") || strings.HasSuffix(lowerName, ".zip")) {
			return 10
		}
		return 0
	}
	if !strings.HasSuffix(lowerName, ".whl") {
		return 0
	}
	return wheelPEP425Score(lowerName, env)
}

// wheelPEP425Score parses <dist>-<ver>[-<build>]-<pytag>-<abitag>-<plattag>.whl
// and scores compatibility against env (0 = incompatible).
func wheelPEP425Score(lowerName string, env pep508Env) int {
	stem := strings.TrimSuffix(lowerName, ".whl")
	if idx := strings.LastIndex(stem, "/"); idx >= 0 {
		stem = stem[idx+1:]
	}
	parts := strings.Split(stem, "-")
	if len(parts) < 5 {
		return 0
	}
	pyTag := parts[len(parts)-3]
	abiTag := parts[len(parts)-2]
	platTag := parts[len(parts)-1]

	targetMajor, targetMinor := parsePyMajorMinor(env.PythonVersion)
	if targetMajor == 0 {
		targetMajor, targetMinor = 3, 12
	}
	cpTag := fmt.Sprintf("cp%d%d", targetMajor, targetMinor)
	pyExact := fmt.Sprintf("py%d%d", targetMajor, targetMinor)
	pyMajor := fmt.Sprintf("py%d", targetMajor)

	pyOK := false
	pyExactMatch := false
	for _, tok := range strings.Split(pyTag, ".") {
		switch {
		case tok == cpTag || tok == pyExact:
			pyOK = true
			pyExactMatch = true
		case tok == pyMajor:
			pyOK = true
		case strings.HasPrefix(tok, "cp") && abiTag == "abi3":
			// abi3 wheel compiled for cp3X works on Python 3.Y where Y >= X.
			if maj, min, ok := parseCompactPyTag(tok[2:]); ok && maj == targetMajor && min <= targetMinor {
				pyOK = true
			}
		case strings.HasPrefix(tok, "py") && len(tok) > 2 && abiTag == "none":
			if maj, min, ok := parseCompactPyTag(tok[2:]); ok && maj == targetMajor && min <= targetMinor {
				pyOK = true
			}
		}
	}
	if !pyOK {
		return 0
	}

	wantABI := cpTag
	if env.FreeThreaded {
		wantABI = cpTag + "t"
	}
	abiOK := false
	abiScore := 0
	for _, tok := range strings.Split(abiTag, ".") {
		switch {
		case tok == "none":
			abiOK = true
			abiScore = max(abiScore, 20)
		case tok == wantABI:
			abiOK = true
			abiScore = max(abiScore, 30)
		case tok == "abi3" && !env.FreeThreaded:
			abiOK = true
			abiScore = max(abiScore, 25)
		}
	}
	if !abiOK {
		return 0
	}

	if platTag == "any" {
		if abiTag == "none" {
			return 100
		}
		return 0
	}
	if !wheelPlatformTagMatches(platTag, env) {
		return 0
	}
	score := 50 + abiScore
	if pyExactMatch {
		score += 10
	}
	return score
}

func parsePyMajorMinor(ver string) (int, int) {
	parts := strings.Split(strings.TrimSpace(ver), ".")
	if len(parts) < 2 {
		return 0, 0
	}
	maj, err1 := strconv.Atoi(parts[0])
	min, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return 0, 0
	}
	return maj, min
}

func parseCompactPyTag(digits string) (int, int, bool) {
	if len(digits) < 2 {
		return 0, 0, false
	}
	maj, err1 := strconv.Atoi(digits[:1])
	min, err2 := strconv.Atoi(digits[1:])
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return maj, min, true
}

var reMacOSXPlatTag = regexp.MustCompile(`^macosx_(\d+)_(\d+)_`)

func wheelPlatformTagMatches(platTag string, env pep508Env) bool {
	sysPlat := strings.ToLower(env.SysPlatform)
	if sysPlat == "" {
		sysPlat = runtime.GOOS
	}
	machine := strings.ToLower(env.PlatformMachine)
	if machine == "" {
		machine = runtime.GOARCH
	}
	for _, tok := range strings.Split(platTag, ".") {
		switch {
		case strings.HasPrefix(sysPlat, "darwin"):
			if !strings.Contains(tok, "macosx") {
				continue
			}
			// P2-1: Enforce macOS SDK major/minor compatibility (reject e.g. macosx_99_0).
			if m := reMacOSXPlatTag.FindStringSubmatch(tok); len(m) == 3 {
				tagMaj, err1 := strconv.Atoi(m[1])
				tagMin, err2 := strconv.Atoi(m[2])
				if err1 != nil || err2 != nil {
					continue
				}
				hostMaj, hostMin := env.MacOSMajor, env.MacOSMinor
				if hostMaj <= 0 {
					hostMaj, hostMin = 26, 99
				}
				if tagMaj > hostMaj || (tagMaj == hostMaj && tagMin > hostMin) {
					continue
				}
			}
			if (machine == "arm64" || machine == "aarch64") && (strings.Contains(tok, "arm64") || strings.Contains(tok, "universal2")) {
				return true
			}
			if (machine == "x86_64" || machine == "amd64") && (strings.Contains(tok, "x86_64") || strings.Contains(tok, "universal2")) {
				return true
			}
		case strings.HasPrefix(sysPlat, "linux"):
			if !strings.Contains(tok, "manylinux") && !strings.Contains(tok, "linux_") {
				continue
			}
			if (machine == "x86_64" || machine == "amd64") && strings.Contains(tok, "x86_64") {
				return true
			}
			if (machine == "aarch64" || machine == "arm64") && strings.Contains(tok, "aarch64") {
				return true
			}
		case sysPlat == "win32" || sysPlat == "windows":
			if (machine == "amd64" || machine == "x86_64") && strings.Contains(tok, "win_amd64") {
				return true
			}
			if (machine == "arm64" || machine == "aarch64") && strings.Contains(tok, "win_arm64") {
				return true
			}
		}
	}
	return false
}

// --- Strict PEP 440 version parser & comparator ---

var rePEP440Version = regexp.MustCompile(
	`(?i)^v?(?:(?P<epoch>\d+)!)?(?P<release>\d+(?:\.\d+)*)(?:[-._]?(?P<pre_l>alpha|beta|preview|pre|rc|a|b|c)[-._]?(?P<pre_n>\d+)?)?(?:(?:-(?P<post_n1>\d+))|(?:[-._]?(?P<post_l>post|rev|r)[-._]?(?P<post_n2>\d+)?))?(?:[-._]?dev[-._]?(?P<dev_n>\d+)?)?(?:\+(?P<local>[a-z0-9]+(?:[-._][a-z0-9]+)*))?$`,
)

type pep440LocalSeg struct {
	isNum bool
	num   int
	str   string
}

type pep440Version struct {
	epoch     int
	release   []int
	hasPre    bool
	preKind   int // 0=a, 1=b, 2=rc
	preNum    int
	hasPost   bool
	postNum   int
	hasDev    bool
	devNum    int
	local     string
	localSegs []pep440LocalSeg
}

func isValidPEP440Version(v string) bool {
	_, ok := parsePEP440Version(v)
	return ok
}

func isPEP440Prerelease(v string) bool {
	pv, ok := parsePEP440Version(v)
	if !ok {
		return isPrereleaseVersion(v)
	}
	return pv.hasPre || pv.hasDev
}

func parsePEP440Version(raw string) (pep440Version, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return pep440Version{}, false
	}
	m := rePEP440Version.FindStringSubmatch(s)
	if m == nil {
		return pep440Version{}, false
	}
	var pv pep440Version
	if m[1] != "" {
		ep, err := strconv.Atoi(m[1])
		if err != nil {
			return pep440Version{}, false
		}
		pv.epoch = ep
	}
	for _, seg := range strings.Split(m[2], ".") {
		n, err := strconv.Atoi(seg)
		if err != nil {
			return pep440Version{}, false
		}
		pv.release = append(pv.release, n)
	}
	if m[3] != "" {
		pv.hasPre = true
		switch strings.ToLower(m[3]) {
		case "a", "alpha":
			pv.preKind = 0
		case "b", "beta":
			pv.preKind = 1
		case "c", "rc", "pre", "preview":
			pv.preKind = 2
		}
		if m[4] != "" {
			pv.preNum, _ = strconv.Atoi(m[4])
		}
	}
	if m[5] != "" {
		pv.hasPost = true
		pv.postNum, _ = strconv.Atoi(m[5])
	} else if m[6] != "" {
		pv.hasPost = true
		if m[7] != "" {
			pv.postNum, _ = strconv.Atoi(m[7])
		}
	}
	// Check dev group (group 8 is dev_n, match substring for "dev").
	lowerS := strings.ToLower(s)
	noLocal, _, _ := strings.Cut(lowerS, "+")
	if strings.Contains(noLocal, "dev") {
		pv.hasDev = true
		if m[8] != "" {
			pv.devNum, _ = strconv.Atoi(m[8])
		}
	}
	pv.local = strings.ToLower(m[9])
	if pv.local != "" {
		for _, part := range strings.FieldsFunc(pv.local, func(r rune) bool {
			return r == '.' || r == '-' || r == '_'
		}) {
			if n, err := strconv.Atoi(part); err == nil {
				pv.localSegs = append(pv.localSegs, pep440LocalSeg{isNum: true, num: n})
			} else {
				pv.localSegs = append(pv.localSegs, pep440LocalSeg{str: part})
			}
		}
	}
	return pv, true
}

func comparePEP440Version(a, b string) int {
	pa, oka := parsePEP440Version(a)
	pb, okb := parsePEP440Version(b)
	if !oka || !okb {
		return compareVersion(a, b)
	}
	if pa.epoch != pb.epoch {
		if pa.epoch < pb.epoch {
			return -1
		}
		return 1
	}
	// Trailing-zero equivalence: 1.0 == 1.0.0 per PEP 440.
	maxLen := max(len(pa.release), len(pb.release))
	for i := 0; i < maxLen; i++ {
		va, vb := 0, 0
		if i < len(pa.release) {
			va = pa.release[i]
		}
		if i < len(pb.release) {
			vb = pb.release[i]
		}
		if va != vb {
			if va < vb {
				return -1
			}
			return 1
		}
	}
	// Phase ordering per PEP 440:
	// 0: release.devN (hasDev && !hasPre && !hasPost)
	// 1: pre-release (hasPre)
	// 2: final release (!hasPre && !hasPost && !hasDev)
	// 3: post-release (hasPost && !hasPre)
	phase := func(p pep440Version) int {
		switch {
		case !p.hasPre && !p.hasPost && p.hasDev:
			return 0
		case p.hasPre:
			return 1
		case !p.hasPost:
			return 2
		default:
			return 3
		}
	}
	pha, phb := phase(pa), phase(pb)
	if pha != phb {
		if pha < phb {
			return -1
		}
		return 1
	}
	if pa.hasPre && pb.hasPre {
		if pa.preKind != pb.preKind {
			if pa.preKind < pb.preKind {
				return -1
			}
			return 1
		}
		if pa.preNum != pb.preNum {
			if pa.preNum < pb.preNum {
				return -1
			}
			return 1
		}
	}
	if pa.hasPost != pb.hasPost {
		if !pa.hasPost {
			return -1
		}
		return 1
	}
	if pa.hasPost && pb.hasPost && pa.postNum != pb.postNum {
		if pa.postNum < pb.postNum {
			return -1
		}
		return 1
	}
	if pa.hasDev != pb.hasDev {
		// dev sorts BEFORE non-dev within same pre/post/final phase.
		if pa.hasDev {
			return -1
		}
		return 1
	}
	if pa.hasDev && pb.hasDev && pa.devNum != pb.devNum {
		if pa.devNum < pb.devNum {
			return -1
		}
		return 1
	}
	if len(pa.localSegs) != 0 || len(pb.localSegs) != 0 {
		// Per PEP 440: absence of local version sorts BEFORE any local version
		// (so 1.0+1 > 1.0 and 1.0+1 != 1.0); numeric segments compare numerically
		// (1.0+10 > 1.0+2) and sort AFTER string segments.
		if len(pa.localSegs) == 0 {
			return -1
		}
		if len(pb.localSegs) == 0 {
			return 1
		}
		minLen := min(len(pa.localSegs), len(pb.localSegs))
		for i := 0; i < minLen; i++ {
			sa, sb := pa.localSegs[i], pb.localSegs[i]
			if sa.isNum && sb.isNum {
				if sa.num != sb.num {
					if sa.num < sb.num {
						return -1
					}
					return 1
				}
				continue
			}
			if sa.isNum != sb.isNum {
				if sa.isNum {
					return 1
				}
				return -1
			}
			if sa.str != sb.str {
				if sa.str < sb.str {
					return -1
				}
				return 1
			}
		}
		if len(pa.localSegs) != len(pb.localSegs) {
			if len(pa.localSegs) < len(pb.localSegs) {
				return -1
			}
			return 1
		}
	}
	return 0
}

func matchesPEP440Wildcard(version, targetWithStar string) bool {
	prefix := strings.TrimSuffix(targetWithStar, ".*")
	pv, okv := parsePEP440Version(version)
	pp, okp := parsePEP440Version(prefix)
	if !okv || !okp {
		return version == prefix || strings.HasPrefix(version, prefix+".")
	}
	if pv.epoch != pp.epoch {
		return false
	}
	for i := 0; i < len(pp.release); i++ {
		vSeg := 0
		if i < len(pv.release) {
			vSeg = pv.release[i]
		}
		if vSeg != pp.release[i] {
			return false
		}
	}
	return true
}

// comparePEP440PublicVersion compares only the public version portion (epoch,
// release, pre/post/dev), ignoring any local (+...) version identifier per PEP
// 440 specifier matching rules.
func comparePEP440PublicVersion(a, b string) int {
	pa, oka := parsePEP440Version(a)
	pb, okb := parsePEP440Version(b)
	if !oka || !okb {
		pubA, _, _ := strings.Cut(a, "+")
		pubB, _, _ := strings.Cut(b, "+")
		return compareVersion(pubA, pubB)
	}
	pa.local = ""
	pa.localSegs = nil
	pb.local = ""
	pb.localSegs = nil
	if pa.epoch != pb.epoch {
		if pa.epoch < pb.epoch {
			return -1
		}
		return 1
	}
	maxLen := max(len(pa.release), len(pb.release))
	for i := 0; i < maxLen; i++ {
		va, vb := 0, 0
		if i < len(pa.release) {
			va = pa.release[i]
		}
		if i < len(pb.release) {
			vb = pb.release[i]
		}
		if va != vb {
			if va < vb {
				return -1
			}
			return 1
		}
	}
	phaseRank := func(v pep440Version) int {
		switch {
		case v.hasPre:
			return 0
		case v.hasDev && !v.hasPost:
			return -1
		case v.hasPost:
			return 2
		default:
			return 1
		}
	}
	ra, rb := phaseRank(pa), phaseRank(pb)
	if ra != rb {
		if ra < rb {
			return -1
		}
		return 1
	}
	if pa.hasPre && pb.hasPre {
		if pa.preKind != pb.preKind {
			if pa.preKind < pb.preKind {
				return -1
			}
			return 1
		}
		if pa.preNum != pb.preNum {
			if pa.preNum < pb.preNum {
				return -1
			}
			return 1
		}
	}
	if pa.hasPost && pb.hasPost && pa.postNum != pb.postNum {
		if pa.postNum < pb.postNum {
			return -1
		}
		return 1
	}
	if pa.hasDev != pb.hasDev {
		if pa.hasDev {
			return -1
		}
		return 1
	}
	if pa.hasDev && pb.hasDev && pa.devNum != pb.devNum {
		if pa.devNum < pb.devNum {
			return -1
		}
		return 1
	}
	return 0
}

// matchesPEP440Specifier checks whether version satisfies a comma-separated
// PEP 440 specifier list (e.g. ">=1.1.2,<2.0", "==1.0", "==3.*", "~=1.2").
// Per PEP 440 (P2-B), `==` / `!=` against a public-only target (no `+local`)
// compare public versions (so `==1.0` matches `1.0+1`), while a target with a
// local segment requires exact local match, and `===` stays exact string equality.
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
			matched := matchesPEP440Wildcard(version, target)
			switch op {
			case "==":
				if !matched {
					return false
				}
			case "!=":
				if matched {
					return false
				}
			default:
				return false
			}
			continue
		}
		cmp := comparePEP440Version(version, target)
		eqCmp := cmp
		if !strings.Contains(target, "+") {
			eqCmp = comparePEP440PublicVersion(version, target)
		}
		switch op {
		case "===":
			if version != target {
				return false
			}
		case "==":
			if eqCmp != 0 {
				return false
			}
		case "!=":
			if eqCmp == 0 {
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
			pt, ok := parsePEP440Version(target)
			if !ok || len(pt.release) < 2 {
				return false
			}
			prefixParts := make([]string, len(pt.release)-1)
			for i := 0; i < len(pt.release)-1; i++ {
				prefixParts[i] = strconv.Itoa(pt.release[i])
			}
			prefixStr := strings.Join(prefixParts, ".") + ".*"
			if pt.epoch > 0 {
				prefixStr = strconv.Itoa(pt.epoch) + "!" + prefixStr
			}
			if !matchesPEP440Wildcard(version, prefixStr) {
				return false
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
	allowed := []string{allowedHostFromBaseURL(base), "storage.googleapis.com"}
	endpoint := fmt.Sprintf("%s/%s/@latest", base, escapeGoModulePath(modPath))
	headers := http.Header{"Accept": {"application/json"}, "User-Agent": {"NativeIDEA"}}
	resp, err := doHTTPGetWithAllowedHosts(ctx, p.httpClient(), endpoint, headers, allowed)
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
