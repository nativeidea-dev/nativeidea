package toolchain

import (
	"net/url"
	"strings"
)

// ApplyGitHubMirror rewrites a GitHub release or API URL using NativeIDEA's
// configured Tools › Download Mirrors GitHub mirror prefix.
// Non-GitHub URLs and empty prefixes are returned unchanged.
func ApplyGitHubMirror(rawURL, mirrorPrefix string) string {
	rawURL = strings.TrimSpace(rawURL)
	mirrorPrefix = strings.TrimSpace(mirrorPrefix)
	if rawURL == "" || mirrorPrefix == "" {
		return rawURL
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return rawURL
	}
	host := strings.ToLower(parsed.Hostname())
	if !isGitHubDownloadHost(host) {
		return rawURL
	}
	if _, err := url.Parse(mirrorPrefix); err != nil {
		return rawURL
	}
	prefix := strings.TrimRight(mirrorPrefix, "/") + "/"
	if strings.HasPrefix(rawURL, prefix) {
		return rawURL
	}
	return prefix + rawURL
}

func isGitHubDownloadHost(host string) bool {
	switch host {
	case "github.com",
		"api.github.com",
		"raw.githubusercontent.com",
		"objects.githubusercontent.com",
		"releases.githubusercontent.com",
		"codeload.github.com":
		return true
	default:
		return strings.HasSuffix(host, ".githubusercontent.com")
	}
}
