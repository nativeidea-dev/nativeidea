//go:build darwin

package workspace

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestMacSystemAutoProxyDetectionAndLiveScutilSanity(t *testing.T) {
	// 1. Live read-only check on the current macOS host: verify ResolveAutoProxyURL
	// never produces a broken https:// scheme for HTTP CONNECT proxies.
	liveCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	liveCfg := DetectAutoProxy(liveCtx)
	for _, raw := range []string{"https://api.github.com/repos/astral-sh/ruff/releases/latest", "https://github.com/astral-sh/ruff/releases/latest"} {
		target, _ := url.Parse(raw)
		resolved, err := ResolveAutoProxyURL(liveCtx, liveCfg, target, false)
		if err != nil {
			t.Fatalf("live ResolveAutoProxyURL(%s) error: %v", raw, err)
		}
		if resolved != nil {
			scheme := strings.ToLower(resolved.Scheme)
			if scheme != "http" && scheme != "socks5h" && scheme != "socks5" {
				t.Fatalf("live ResolveAutoProxyURL(%s) returned unexpected scheme %q (%s)", raw, scheme, resolved)
			}
		}
	}

	// 2. Deterministic macOS scutil hook test matching the exact Clash/Mihomo output
	// (HTTP + HTTPS + SOCKS5 on 127.0.0.1:7897) with clean env vars.
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("http_proxy", "")
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("https_proxy", "")
	t.Setenv("ALL_PROXY", "")
	t.Setenv("all_proxy", "")
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")

	prevReader := readMacScutilOutput
	t.Cleanup(func() {
		readMacScutilOutput = prevReader
		macProxyCache.Lock()
		macProxyCache.updated = time.Time{}
		macProxyCache.values = AutoProxyConfig{}
		macProxyCache.Unlock()
	})
	readMacScutilOutput = func(context.Context) (string, error) {
		return `<dictionary> {
  ExceptionsList : <array> {
    0 : 127.0.0.1
    1 : 192.168.0.0/16
    2 : 10.0.0.0/8
    3 : localhost
    4 : *.local
    5 : <local>
  }
  HTTPEnable : 1
  HTTPPort : 7897
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 1
  HTTPSPort : 7897
  HTTPSProxy : 127.0.0.1
  ProxyAutoConfigEnable : 0
  SOCKSEnable : 1
  SOCKSPort : 7897
  SOCKSProxy : 127.0.0.1
}`, nil
	}

	detected := DetectAutoProxy(context.Background())
	if detected.HTTPProxy != "http://127.0.0.1:7897" || detected.HTTPSProxy != "http://127.0.0.1:7897" || detected.SOCKSProxy != "socks5h://127.0.0.1:7897" {
		t.Fatalf("detected mac proxy = %+v", detected)
	}
	settings := HTTPProxySettings{Mode: HTTPProxyAuto}
	for _, raw := range []string{"https://api.github.com/repos", "https://github.com/org/repo/releases/latest"} {
		u, _ := url.Parse(raw)
		p, err := settings.ResolveProxy(context.Background(), u, false)
		if err != nil || p == nil || p.String() != "http://127.0.0.1:7897" {
			t.Fatalf("ResolveProxy(%s) = %v, %v; want http://127.0.0.1:7897", raw, p, err)
		}
	}
	envVars := settings.EnvVars(context.Background())
	if envVars["HTTP_PROXY"] != "http://127.0.0.1:7897" || envVars["HTTPS_PROXY"] != "http://127.0.0.1:7897" || envVars["ALL_PROXY"] != "socks5h://127.0.0.1:7897" {
		t.Fatalf("auto mac proxy env vars = %+v", envVars)
	}
}
