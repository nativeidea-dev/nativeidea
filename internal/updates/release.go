package updates

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Channel controls which release stability tiers are eligible during discovery.
type Channel string

const (
	ChannelStable  Channel = "stable"
	ChannelBeta    Channel = "beta"
	ChannelNightly Channel = "nightly"
)

// Source identifies the release metadata source.
type Source string

const (
	SourceAutomatic Source = "automatic"
	SourceGitHub    Source = "github"
	SourceCNB       Source = "cnb"
)

// CheckStatus summarizes the result of a release discovery check.
type CheckStatus string

const (
	StatusUpToDate        CheckStatus = "up_to_date"
	StatusUpdateAvailable CheckStatus = "update_available"
)

var (
	// ErrNoMatchingRelease reports that no release matched the channel and platform.
	ErrNoMatchingRelease = errors.New("no matching release found")
	// ErrNoPlatformAsset reports that a release has no asset matching OS/arch.
	ErrNoPlatformAsset = errors.New("no matching asset for current platform")
)

// Semver represents a parsed SemVer 2.0.0 version.
type Semver struct {
	Major      int
	Minor      int
	Patch      int
	Prerelease string
	Build      string
}

func (v Semver) String() string {
	base := fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
	if v.Prerelease != "" {
		base += "-" + v.Prerelease
	}
	if v.Build != "" {
		base += "+" + v.Build
	}
	return base
}

// ParseVersion parses a semantic version string with an optional leading "v".
func ParseVersion(raw string) (Semver, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if s == "" {
		return Semver{}, errors.New("empty version")
	}
	var build string
	if core, b, hasBuild := strings.Cut(s, "+"); hasBuild {
		s = core
		build = b
	}
	var pre string
	if core, p, hasPre := strings.Cut(s, "-"); hasPre {
		s = core
		pre = p
		if pre == "" {
			return Semver{}, fmt.Errorf("invalid prerelease in version %q", raw)
		}
	}
	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return Semver{}, fmt.Errorf("invalid version %q", raw)
	}
	major, err := parseNonNegInt(parts[0])
	if err != nil {
		return Semver{}, fmt.Errorf("invalid major version in %q", raw)
	}
	minor, err := parseNonNegInt(parts[1])
	if err != nil {
		return Semver{}, fmt.Errorf("invalid minor version in %q", raw)
	}
	patch := 0
	if len(parts) == 3 {
		patch, err = parseNonNegInt(parts[2])
		if err != nil {
			return Semver{}, fmt.Errorf("invalid patch version in %q", raw)
		}
	}
	return Semver{Major: major, Minor: minor, Patch: patch, Prerelease: pre, Build: build}, nil
}

func parseNonNegInt(s string) (int, error) {
	if s == "" {
		return 0, errors.New("empty")
	}
	v, err := strconv.Atoi(s)
	if err != nil || v < 0 {
		return 0, errors.New("not a non-negative integer")
	}
	return v, nil
}

// CompareSemver compares two parsed semantic versions per SemVer 2.0.0.
// Returns -1 if a < b, 0 if a == b, +1 if a > b.
func CompareSemver(a, b Semver) int {
	if a.Major != b.Major {
		return cmpInt(a.Major, b.Major)
	}
	if a.Minor != b.Minor {
		return cmpInt(a.Minor, b.Minor)
	}
	if a.Patch != b.Patch {
		return cmpInt(a.Patch, b.Patch)
	}
	if a.Prerelease == b.Prerelease {
		return 0
	}
	if a.Prerelease == "" {
		return 1
	}
	if b.Prerelease == "" {
		return -1
	}
	ap := strings.Split(a.Prerelease, ".")
	bp := strings.Split(b.Prerelease, ".")
	limit := min(len(ap), len(bp))
	for i := range limit {
		if ap[i] == bp[i] {
			continue
		}
		ai, aErr := parseNonNegInt(ap[i])
		bi, bErr := parseNonNegInt(bp[i])
		switch {
		case aErr == nil && bErr == nil:
			return cmpInt(ai, bi)
		case aErr == nil:
			return -1 // numeric identifiers have lower precedence than non-numeric
		case bErr == nil:
			return 1
		default:
			return strings.Compare(ap[i], bp[i])
		}
	}
	return cmpInt(len(ap), len(bp))
}

// CompareVersion parses and compares two version strings.
func CompareVersion(a, b string) (int, error) {
	va, err := ParseVersion(a)
	if err != nil {
		return 0, err
	}
	vb, err := ParseVersion(b)
	if err != nil {
		return 0, err
	}
	return CompareSemver(va, vb), nil
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

// ReleaseAsset describes a single downloadable file belonging to a release.
type ReleaseAsset struct {
	Name        string `json:"name"`
	DownloadURL string `json:"downloadUrl"`
	Size        int64  `json:"size,omitempty"`
	ContentType string `json:"contentType,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
	OS          string `json:"os,omitempty"`
	Arch        string `json:"arch,omitempty"`
}

// Release describes a discovered release and its selected platform asset.
type Release struct {
	Version          string         `json:"version"`
	Tag              string         `json:"tag"`
	Name             string         `json:"name"`
	Channel          Channel        `json:"channel"`
	Notes            string         `json:"notes"`
	PublishedAt      time.Time      `json:"publishedAt"`
	HTMLURL          string         `json:"htmlUrl,omitempty"`
	Draft            bool           `json:"draft,omitempty"`
	Prerelease       bool           `json:"prerelease,omitempty"`
	Assets           []ReleaseAsset `json:"assets,omitempty"`
	Asset            ReleaseAsset   `json:"asset,omitempty"`
	ExpectedSHA256   string         `json:"expectedSha256,omitempty"`
	ChecksumAssetURL string         `json:"checksumAssetUrl,omitempty"`
}

// CheckResult is returned by Service.Check.
type CheckResult struct {
	Status         CheckStatus
	CurrentVersion string
	Latest         *Release
	CheckedAt      time.Time
	MirrorPrefix   string
}

type rawReleaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	DownloadURL        string `json:"download_url"`
	URL                string `json:"url"`
	Size               int64  `json:"size"`
	ContentType        string `json:"content_type"`
	Digest             string `json:"digest"`
	SHA256             string `json:"sha256"`
	OS                 string `json:"os"`
	Arch               string `json:"arch"`
}

type rawRelease struct {
	TagName     string            `json:"tag_name"`
	Version     string            `json:"version"`
	Name        string            `json:"name"`
	Channel     string            `json:"channel"`
	Body        string            `json:"body"`
	Notes       string            `json:"notes"`
	PublishedAt string            `json:"published_at"`
	HTMLURL     string            `json:"html_url"`
	Draft       bool              `json:"draft"`
	Prerelease  bool              `json:"prerelease"`
	Assets      []rawReleaseAsset `json:"assets"`
}

type rawManifest struct {
	Releases []rawRelease `json:"releases"`
}

// ParseReleasesJSON parses GitHub Releases API JSON (array or single release)
// or a release manifest JSON object into normalized Release values.
func ParseReleasesJSON(data []byte) ([]Release, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, errors.New("empty release response")
	}
	var rawList []rawRelease
	switch trimmed[0] {
	case '[':
		if err := json.Unmarshal(trimmed, &rawList); err != nil {
			return nil, fmt.Errorf("invalid release list JSON: %w", err)
		}
	case '{':
		var manifest rawManifest
		if err := json.Unmarshal(trimmed, &manifest); err != nil {
			return nil, fmt.Errorf("invalid release JSON: %w", err)
		}
		if manifest.Releases != nil {
			rawList = manifest.Releases
		} else {
			var single rawRelease
			if err := json.Unmarshal(trimmed, &single); err != nil {
				return nil, fmt.Errorf("invalid release JSON: %w", err)
			}
			if single.TagName == "" && single.Version == "" {
				return nil, errors.New("release JSON is missing tag_name/version and releases")
			}
			rawList = []rawRelease{single}
		}
	default:
		return nil, errors.New("unexpected release JSON payload")
	}

	out := make([]Release, 0, len(rawList))
	for _, item := range rawList {
		tag := strings.TrimSpace(item.TagName)
		verStr := strings.TrimSpace(item.Version)
		if verStr == "" {
			verStr = tag
		}
		if tag == "" {
			tag = verStr
		}
		parsedVer, err := ParseVersion(verStr)
		if err != nil {
			continue
		}
		notes := item.Body
		if notes == "" {
			notes = item.Notes
		}
		var published time.Time
		if item.PublishedAt != "" {
			if t, err := time.Parse(time.RFC3339, item.PublishedAt); err == nil {
				published = t
			}
		}
		ch := inferReleaseChannel(item.Channel, item.Prerelease, item.Name, parsedVer)
		assets := make([]ReleaseAsset, 0, len(item.Assets))
		for _, a := range item.Assets {
			dlURL := strings.TrimSpace(a.BrowserDownloadURL)
			if dlURL == "" {
				dlURL = strings.TrimSpace(a.DownloadURL)
			}
			if dlURL == "" {
				dlURL = strings.TrimSpace(a.URL)
			}
			sha := strings.TrimSpace(a.SHA256)
			if sha == "" {
				sha = strings.TrimSpace(a.Digest)
			}
			if sha != "" {
				if norm, err := NormalizeSHA256(sha); err == nil {
					sha = norm
				} else {
					sha = ""
				}
			}
			assets = append(assets, ReleaseAsset{
				Name:        strings.TrimSpace(a.Name),
				DownloadURL: dlURL,
				Size:        a.Size,
				ContentType: strings.TrimSpace(a.ContentType),
				SHA256:      sha,
				OS:          strings.ToLower(strings.TrimSpace(a.OS)),
				Arch:        strings.ToLower(strings.TrimSpace(a.Arch)),
			})
		}
		out = append(out, Release{
			Version:     parsedVer.String(),
			Tag:         tag,
			Name:        strings.TrimSpace(item.Name),
			Channel:     ch,
			Notes:       strings.TrimSpace(notes),
			PublishedAt: published,
			HTMLURL:     strings.TrimSpace(item.HTMLURL),
			Draft:       item.Draft,
			Prerelease:  item.Prerelease || parsedVer.Prerelease != "",
			Assets:      assets,
		})
	}
	return out, nil
}

func inferReleaseChannel(explicit string, prerelease bool, name string, v Semver) Channel {
	switch strings.ToLower(strings.TrimSpace(explicit)) {
	case string(ChannelStable):
		return ChannelStable
	case string(ChannelBeta):
		return ChannelBeta
	case string(ChannelNightly):
		return ChannelNightly
	}
	if !prerelease && v.Prerelease == "" {
		return ChannelStable
	}
	lowerPre := strings.ToLower(v.Prerelease + " " + name)
	if strings.Contains(lowerPre, "nightly") || strings.Contains(lowerPre, "canary") || strings.Contains(lowerPre, "dev") {
		return ChannelNightly
	}
	return ChannelBeta
}

func channelAllows(requested, releaseChannel Channel) bool {
	switch requested {
	case ChannelNightly:
		return true
	case ChannelBeta:
		return releaseChannel == ChannelStable || releaseChannel == ChannelBeta
	default:
		return releaseChannel == ChannelStable
	}
}

// SelectRelease picks the highest eligible release for channel and platform
// (goos/goarch) and compares it against currentVersion.
func SelectRelease(releases []Release, currentVersion string, channel Channel, goos, goarch string) (CheckResult, error) {
	if goos == "" {
		goos = runtime.GOOS
	}
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	if channel == "" {
		channel = ChannelStable
	}

	var best *Release
	var bestVer Semver
	var foundAnyEligible bool

	for _, rel := range releases {
		if rel.Draft {
			continue
		}
		if !channelAllows(channel, rel.Channel) {
			continue
		}
		v, err := ParseVersion(rel.Version)
		if err != nil {
			continue
		}
		foundAnyEligible = true
		asset, err := SelectAsset(rel.Assets, goos, goarch)
		if err != nil {
			continue
		}
		candidate := rel
		candidate.Asset = asset
		candidate.ExpectedSHA256 = asset.SHA256
		if candidate.ExpectedSHA256 == "" {
			if checksumAsset, ok := FindChecksumAsset(rel.Assets, asset.Name); ok {
				candidate.ChecksumAssetURL = checksumAsset.DownloadURL
			}
		}
		if best == nil || CompareSemver(v, bestVer) > 0 {
			copyRel := candidate
			best = &copyRel
			bestVer = v
		}
	}

	if best == nil {
		if foundAnyEligible {
			return CheckResult{}, fmt.Errorf("%w (%s/%s)", ErrNoPlatformAsset, goos, goarch)
		}
		return CheckResult{
			Status:         StatusUpToDate,
			CurrentVersion: currentVersion,
		}, nil
	}

	curVer, err := ParseVersion(currentVersion)
	if err != nil {
		// Unparseable or empty current version treats a discovered release as available.
		return CheckResult{
			Status:         StatusUpdateAvailable,
			CurrentVersion: currentVersion,
			Latest:         best,
		}, nil
	}

	if CompareSemver(bestVer, curVer) > 0 {
		return CheckResult{
			Status:         StatusUpdateAvailable,
			CurrentVersion: currentVersion,
			Latest:         best,
		}, nil
	}

	return CheckResult{
		Status:         StatusUpToDate,
		CurrentVersion: currentVersion,
		Latest:         best,
	}, nil
}

// SelectAsset picks the best release asset matching goos and goarch, excluding
// checksum and signature metadata files.
func SelectAsset(assets []ReleaseAsset, goos, goarch string) (ReleaseAsset, error) {
	osAliases := platformOSAliases(goos)
	archAliases := platformArchAliases(goarch)

	var best ReleaseAsset
	bestScore := -1
	for _, asset := range assets {
		if asset.Name == "" || asset.DownloadURL == "" || isMetadataAsset(asset.Name) {
			continue
		}
		score := scoreAssetMatch(asset, goos, goarch, osAliases, archAliases)
		if score > bestScore {
			bestScore = score
			best = asset
		}
	}
	if bestScore < 0 {
		return ReleaseAsset{}, fmt.Errorf("%w: %s/%s", ErrNoPlatformAsset, goos, goarch)
	}
	return best, nil
}

// DesktopTarget returns the NSGo desktop target identifier for goos/goarch
// (macos_arm64, macos_x64, windows_x64, windows_arm64, linux_x64, linux_arm64),
// or "" if the combination is not one of the supported desktop targets.
func DesktopTarget(goos, goarch string) string {
	var osName, archName string
	switch strings.ToLower(goos) {
	case "darwin", "macos":
		osName = "macos"
	case "windows":
		osName = "windows"
	case "linux":
		osName = "linux"
	default:
		return ""
	}
	switch strings.ToLower(goarch) {
	case "arm64", "aarch64":
		archName = "arm64"
	case "amd64", "x64", "x86_64", "x86-64":
		archName = "x64"
	default:
		return ""
	}
	return osName + "_" + archName
}

func scoreAssetMatch(asset ReleaseAsset, goos, goarch string, osAliases, archAliases []string) int {
	lowerName := strings.ToLower(asset.Name)
	tokens := splitAssetTokens(lowerName)

	osMatch := false
	if asset.OS != "" {
		osMatch = matchesAnyToken([]string{strings.ToLower(asset.OS)}, osAliases)
	} else {
		osMatch = matchesAnyToken(tokens, osAliases)
	}
	if !osMatch {
		return -1
	}

	archScore := 0
	if asset.Arch != "" {
		lowerArch := strings.ToLower(asset.Arch)
		if matchesArch(lowerArch, []string{lowerArch}, goarch, archAliases) {
			archScore = 20
		} else if goos == "darwin" && lowerArch == "universal" {
			archScore = 10
		} else {
			return -1
		}
	} else {
		if matchesArch(lowerName, tokens, goarch, archAliases) {
			archScore = 20
		} else if goos == "darwin" && matchesAnyToken(tokens, []string{"universal"}) {
			archScore = 10
		} else {
			return -1
		}
	}

	formatScore := 0
	switch goos {
	case "darwin":
		switch {
		case strings.HasSuffix(lowerName, ".tar.gz"), strings.HasSuffix(lowerName, ".tgz"):
			formatScore = 8
		case strings.HasSuffix(lowerName, ".zip"):
			formatScore = 7
		case strings.HasSuffix(lowerName, ".dmg"):
			formatScore = 6
		case strings.HasSuffix(lowerName, ".pkg"):
			formatScore = 5
		}
	case "linux":
		switch {
		case strings.HasSuffix(lowerName, ".pkg.tar.gz"):
			formatScore = 4
		case strings.HasSuffix(lowerName, ".tar.gz"), strings.HasSuffix(lowerName, ".tgz"):
			formatScore = 8
		case strings.HasSuffix(lowerName, ".appimage"):
			formatScore = 7
		case strings.HasSuffix(lowerName, ".zip"):
			formatScore = 5
		case strings.HasSuffix(lowerName, ".deb"), strings.HasSuffix(lowerName, ".rpm"), strings.HasSuffix(lowerName, ".flatpak"):
			formatScore = 4
		}
	case "windows":
		switch {
		case strings.HasSuffix(lowerName, ".zip"):
			formatScore = 8
		case strings.HasSuffix(lowerName, ".msix"), strings.HasSuffix(lowerName, ".msi"):
			formatScore = 7
		case strings.HasSuffix(lowerName, ".exe"):
			formatScore = 6
		}
	}
	return archScore + formatScore
}

func matchesArch(lowerValue string, tokens []string, goarch string, archAliases []string) bool {
	if matchesAnyToken(tokens, archAliases) {
		return true
	}
	if strings.ToLower(goarch) == "amd64" {
		// splitAssetTokens splits "x86_64" and "x86-64" into adjacent "x86" and "64" tokens.
		for i := 0; i+1 < len(tokens); i++ {
			if tokens[i] == "x86" && tokens[i+1] == "64" {
				return true
			}
		}
		if lowerValue == "x86_64" || lowerValue == "x86-64" {
			return true
		}
	}
	return false
}

func platformOSAliases(goos string) []string {
	switch strings.ToLower(goos) {
	case "darwin":
		return []string{"darwin", "macos", "osx", "mac"}
	case "linux":
		return []string{"linux"}
	case "windows":
		return []string{"windows", "win"}
	default:
		return []string{strings.ToLower(goos)}
	}
}

func platformArchAliases(goarch string) []string {
	switch strings.ToLower(goarch) {
	case "arm64":
		return []string{"arm64", "aarch64"}
	case "amd64":
		return []string{"amd64", "x86_64", "x64"}
	default:
		return []string{strings.ToLower(goarch)}
	}
}

func splitAssetTokens(name string) []string {
	return strings.FieldsFunc(name, func(r rune) bool {
		return r == '-' || r == '_' || r == '.' || r == '/' || r == ' '
	})
}

func matchesAnyToken(tokens, aliases []string) bool {
	for _, tok := range tokens {
		for _, alias := range aliases {
			if tok == alias {
				return true
			}
		}
	}
	return false
}

func isMetadataAsset(name string) bool {
	lower := strings.ToLower(path.Base(name))
	if lower == "checksums.txt" || lower == "sha256sums" || lower == "sha256sums.txt" || lower == "checksums.sha256" {
		return true
	}
	for _, suffix := range []string{".sha256", ".sha256sum", ".sha512", ".sig", ".asc", ".sbom", ".spdx.json", ".zsync", ".blockmap"} {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	return false
}

// FindChecksumAsset locates a per-asset .sha256 file or shared checksums.txt
// manifest in assets.
func FindChecksumAsset(assets []ReleaseAsset, assetName string) (ReleaseAsset, bool) {
	targetSidecar := strings.ToLower(assetName + ".sha256")
	var shared ReleaseAsset
	foundShared := false
	for _, asset := range assets {
		if asset.DownloadURL == "" {
			continue
		}
		lower := strings.ToLower(path.Base(asset.Name))
		if lower == targetSidecar {
			return asset, true
		}
		if !foundShared && (lower == "checksums.txt" || lower == "sha256sums" || lower == "sha256sums.txt" || lower == "checksums.sha256") {
			shared = asset
			foundShared = true
		}
	}
	return shared, foundShared
}
