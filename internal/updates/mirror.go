package updates

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"path"
	"slices"
	"strings"
)

var (
	// ErrInvalidMirrorPrefix reports a malformed or disallowed Download Mirror prefix.
	ErrInvalidMirrorPrefix = errors.New("invalid download mirror prefix")
	// ErrUnsafeURL reports a download or API URL with an unsupported or insecure scheme.
	ErrUnsafeURL = errors.New("unsafe or unsupported URL")
)

// DownloadCandidate is one resolved download URL to attempt.
type DownloadCandidate struct {
	URL          string
	MirrorPrefix string
	Mirrored     bool
}

// ParseMirrorPrefixes splits a comma-separated Download Mirrors preference
// into validated, trailing-slash-normalized prefixes. Empty input returns nil.
func ParseMirrorPrefixes(raw string) ([]string, error) {
	if hasUnsafeControlChars(raw) {
		return nil, fmt.Errorf("%w: contains control characters", ErrInvalidMirrorPrefix)
	}
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		normalized, err := ValidateMirrorPrefix(trimmed)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(out, normalized) {
			out = append(out, normalized)
		}
	}
	return out, nil
}

// ValidateMirrorPrefix checks that a Download Mirror prefix is a valid HTTPS
// URL (or loopback HTTP URL for local proxies/tests) without embedded
// credentials, queries, or fragments, and normalizes it with a trailing slash.
func ValidateMirrorPrefix(prefix string) (string, error) {
	if hasUnsafeControlChars(prefix) {
		return "", fmt.Errorf("%w: contains control characters", ErrInvalidMirrorPrefix)
	}
	trimmed := strings.TrimSpace(prefix)
	if trimmed == "" {
		return "", fmt.Errorf("%w: prefix is empty", ErrInvalidMirrorPrefix)
	}
	u, err := ValidateURL(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidMirrorPrefix, err)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("%w: query and fragment are not allowed", ErrInvalidMirrorPrefix)
	}
	normalized := strings.TrimRight(u.String(), "/") + "/"
	return normalized, nil
}

// ValidateURL verifies that rawURL uses HTTPS, or HTTP exclusively on loopback
// hosts (localhost, 127.0.0.1, ::1), has a non-empty host, and has no embedded
// userinfo or control characters.
func ValidateURL(rawURL string) (*url.URL, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || hasControlChars(trimmed) {
		return nil, fmt.Errorf("%w: empty or malformed URL", ErrUnsafeURL)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnsafeURL, err)
	}
	scheme := strings.ToLower(u.Scheme)
	host := u.Hostname()
	if host == "" {
		return nil, fmt.Errorf("%w: missing host", ErrUnsafeURL)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: embedded credentials are not allowed", ErrUnsafeURL)
	}
	switch scheme {
	case "https":
		return u, nil
	case "http":
		if isLoopbackHost(host) {
			return u, nil
		}
		return nil, fmt.Errorf("%w: non-loopback HTTP is not allowed", ErrUnsafeURL)
	default:
		return nil, fmt.Errorf("%w: unsupported scheme %q", ErrUnsafeURL, u.Scheme)
	}
}

// IsGitHubReleaseAssetURL reports whether rawURL is a canonical HTTPS GitHub
// release asset URL of the form:
// https://github.com/<owner>/<repo>/releases/download/<tag>/<asset...>
func IsGitHubReleaseAssetURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	if !strings.EqualFold(u.Scheme, "https") || u.User != nil {
		return false
	}
	if !strings.EqualFold(u.Hostname(), "github.com") {
		return false
	}
	if port := u.Port(); port != "" && port != "443" {
		return false
	}
	trimmedPath := strings.TrimPrefix(u.Path, "/")
	segments := strings.Split(trimmedPath, "/")
	if len(segments) < 6 {
		return false
	}
	for _, seg := range segments {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	if segments[2] != "releases" || segments[3] != "download" {
		return false
	}
	cleaned := path.Clean("/" + trimmedPath)
	return strings.HasPrefix(cleaned, "/"+segments[0]+"/"+segments[1]+"/releases/download/")
}

// RewriteGitHubReleaseAssetURL applies mirrorPrefix to assetURL when assetURL
// is a GitHub release asset URL and mirrorPrefix is non-empty. Non-GitHub URLs
// are validated and returned unchanged.
func RewriteGitHubReleaseAssetURL(assetURL, mirrorPrefix string) (rewritten string, mirrored bool, err error) {
	u, err := ValidateURL(assetURL)
	if err != nil {
		return "", false, err
	}
	canonical := u.String()
	if strings.TrimSpace(mirrorPrefix) == "" {
		return canonical, false, nil
	}
	normalizedPrefix, err := ValidateMirrorPrefix(mirrorPrefix)
	if err != nil {
		return "", false, err
	}
	if !IsGitHubReleaseAssetURL(canonical) {
		return canonical, false, nil
	}
	return normalizedPrefix + canonical, true, nil
}

// CandidateURLs builds the ordered list of download URLs to try for assetURL,
// applying validated mirrorPrefixes in order when assetURL is a GitHub release
// asset URL and appending the canonical URL as fallback unless disableFallback
// is true.
func CandidateURLs(assetURL string, mirrorPrefixes []string, disableFallback bool) ([]DownloadCandidate, error) {
	u, err := ValidateURL(assetURL)
	if err != nil {
		return nil, err
	}
	canonical := u.String()
	if !IsGitHubReleaseAssetURL(canonical) || len(mirrorPrefixes) == 0 {
		return []DownloadCandidate{{URL: canonical}}, nil
	}
	candidates := make([]DownloadCandidate, 0, len(mirrorPrefixes)+1)
	seen := make([]string, 0, len(mirrorPrefixes))
	for _, rawPrefix := range mirrorPrefixes {
		trimmed := strings.TrimSpace(rawPrefix)
		if trimmed == "" {
			continue
		}
		normalized, err := ValidateMirrorPrefix(trimmed)
		if err != nil {
			return nil, err
		}
		if slices.Contains(seen, normalized) {
			continue
		}
		seen = append(seen, normalized)
		candidates = append(candidates, DownloadCandidate{
			URL:          normalized + canonical,
			MirrorPrefix: normalized,
			Mirrored:     true,
		})
	}
	if len(candidates) == 0 {
		return []DownloadCandidate{{URL: canonical}}, nil
	}
	if !disableFallback {
		candidates = append(candidates, DownloadCandidate{URL: canonical})
	}
	return candidates, nil
}

// ActiveMirrorPrefix returns the first valid mirror prefix that will rewrite
// assetURL, or "" if assetURL is not a GitHub release asset URL or no mirror
// prefix is configured.
func ActiveMirrorPrefix(assetURL string, mirrorPrefixes []string) string {
	candidates, err := CandidateURLs(assetURL, mirrorPrefixes, true)
	if err != nil || len(candidates) == 0 || !candidates[0].Mirrored {
		return ""
	}
	return candidates[0].MirrorPrefix
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func hasControlChars(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func hasUnsafeControlChars(s string) bool {
	for _, r := range s {
		if r == '\t' {
			continue
		}
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}
