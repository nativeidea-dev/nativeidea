package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/http/httpproxy"
)

type HTTPProxyMode string

const (
	HTTPProxyAuto   HTTPProxyMode = ""
	HTTPProxyNone   HTTPProxyMode = "none"
	HTTPProxyManual HTTPProxyMode = "manual"
)

var (
	ErrProxyEmptyHost   = errors.New("proxy host is empty")
	ErrProxyInvalidHost = errors.New("invalid proxy host")
	ErrProxyInvalidPort = errors.New("proxy port must be between 1 and 65535")
	ErrProxyEmptyLogin  = errors.New("proxy login is empty")
)

type HTTPProxySettings struct {
	Mode         HTTPProxyMode
	SOCKS        bool
	Host         string
	Port         int
	Exceptions   string
	Authenticate bool
	Login        string
	Password     string `json:"-"`
}

// AutoProxyConfig describes the auto-detected proxy configuration discovered
// from environment variables and OS system proxy settings.
type AutoProxyConfig struct {
	HTTPProxy  string
	HTTPSProxy string
	SOCKSProxy string
	PACURL     string
	NoProxy    []string
	Source     string // "env", "system", "pac", or ""
}

func (c AutoProxyConfig) IsZero() bool {
	return c.HTTPProxy == "" && c.HTTPSProxy == "" && c.SOCKSProxy == "" && c.PACURL == ""
}

// Summary returns a human-readable, credential-free summary of the detected
// auto-proxy configuration, or "" when direct connection is active.
func (c AutoProxyConfig) Summary() string {
	httpDisp := sanitizeProxyEndpoint(c.HTTPProxy)
	httpsDisp := sanitizeProxyEndpoint(c.HTTPSProxy)
	socksDisp := sanitizeProxyEndpoint(c.SOCKSProxy)
	var parts []string
	if httpDisp != "" && httpDisp == httpsDisp {
		parts = append(parts, formatSummaryEntry("HTTP/HTTPS", httpDisp))
	} else {
		if httpDisp != "" {
			parts = append(parts, formatSummaryEntry("HTTP", httpDisp))
		}
		if httpsDisp != "" {
			parts = append(parts, formatSummaryEntry("HTTPS", httpsDisp))
		}
	}
	if socksDisp != "" && socksDisp != httpDisp && socksDisp != httpsDisp {
		parts = append(parts, formatSummaryEntry("SOCKS5", socksDisp))
	}
	if len(parts) == 0 && strings.TrimSpace(c.PACURL) != "" {
		parts = append(parts, "PAC "+sanitizeProxyEndpoint(c.PACURL))
	}
	return strings.Join(parts, ", ")
}

func formatSummaryEntry(label, endpoint string) string {
	if u, err := url.Parse(endpoint); err == nil && u.Host != "" {
		switch strings.ToLower(u.Scheme) {
		case "socks5", "socks5h", "socks":
			return "SOCKS5 " + u.Host
		case "http", "https":
			return label + " " + u.Host
		}
	}
	return label + " " + endpoint
}

func sanitizeProxyEndpoint(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	return SanitizeProxyURL(u)
}

// SanitizeProxyURL formats a proxy URL without embedded credentials.
func SanitizeProxyURL(u *url.URL) string {
	if u == nil {
		return ""
	}
	cp := *u
	cp.User = nil
	return cp.String()
}

func (p HTTPProxySettings) Validate() error {
	if p.Mode != HTTPProxyManual {
		return nil
	}
	host := strings.Trim(strings.TrimSpace(p.Host), "[]")
	if host == "" {
		return ErrProxyEmptyHost
	}
	if strings.ContainsAny(host, "/@ \t\r\n?#\\") ||
		strings.Contains(host, ":") && net.ParseIP(host) == nil {
		return ErrProxyInvalidHost
	}
	if p.Port < 1 || p.Port > 65535 {
		return ErrProxyInvalidPort
	}
	if p.Authenticate && strings.TrimSpace(p.Login) == "" {
		return ErrProxyEmptyLogin
	}
	return nil
}

// DetectAutoProxy performs a fresh lookup of environment and OS system proxy
// settings. Callers should run this off the UI thread.
func DetectAutoProxy(ctx context.Context) AutoProxyConfig {
	return detectAutoProxy(ctx, true)
}

func detectAutoProxy(ctx context.Context, fresh bool) AutoProxyConfig {
	cfg := readEnvProxySettings()
	if cfg.HTTPProxy == "" || cfg.HTTPSProxy == "" {
		sys := readSystemHTTPProxy(ctx, fresh)
		if cfg.HTTPProxy == "" && sys.HTTPProxy != "" {
			cfg.HTTPProxy = sys.HTTPProxy
			if cfg.Source == "" {
				cfg.Source = sys.Source
			}
		}
		if cfg.HTTPSProxy == "" && sys.HTTPSProxy != "" {
			cfg.HTTPSProxy = sys.HTTPSProxy
			if cfg.Source == "" {
				cfg.Source = sys.Source
			}
		}
		if cfg.SOCKSProxy == "" && sys.SOCKSProxy != "" {
			cfg.SOCKSProxy = sys.SOCKSProxy
			if cfg.Source == "" {
				cfg.Source = sys.Source
			}
		}
		if cfg.PACURL == "" && sys.PACURL != "" {
			cfg.PACURL = sys.PACURL
			if cfg.Source == "" {
				cfg.Source = "pac"
			}
		}
		if len(sys.NoProxy) > 0 {
			cfg.NoProxy = appendUniquePatterns(cfg.NoProxy, sys.NoProxy...)
		}
	}
	if cfg.HTTPProxy == "" && cfg.SOCKSProxy != "" {
		cfg.HTTPProxy = cfg.SOCKSProxy
	}
	if cfg.HTTPSProxy == "" && cfg.SOCKSProxy != "" {
		cfg.HTTPSProxy = cfg.SOCKSProxy
	}
	return cfg
}

func readEnvProxySettings() AutoProxyConfig {
	getEnv := func(names ...string) string {
		for _, name := range names {
			if val := strings.TrimSpace(os.Getenv(name)); val != "" {
				return val
			}
		}
		return ""
	}
	var cfg AutoProxyConfig
	if v := getEnv("HTTP_PROXY", "http_proxy"); v != "" {
		cfg.HTTPProxy = formatProxyEndpoint(v, "http")
		cfg.Source = "env"
	}
	if v := getEnv("HTTPS_PROXY", "https_proxy"); v != "" {
		cfg.HTTPSProxy = formatProxyEndpoint(v, "http")
		cfg.Source = "env"
	}
	if v := getEnv("ALL_PROXY", "all_proxy"); v != "" {
		endpoint := formatProxyEndpoint(v, "http")
		if strings.HasPrefix(strings.ToLower(endpoint), "socks") {
			cfg.SOCKSProxy = endpoint
		}
		if cfg.HTTPProxy == "" {
			cfg.HTTPProxy = endpoint
		}
		if cfg.HTTPSProxy == "" {
			cfg.HTTPSProxy = endpoint
		}
		if cfg.Source == "" {
			cfg.Source = "env"
		}
	}
	if v := getEnv("NO_PROXY", "no_proxy"); v != "" {
		cfg.NoProxy = splitProxyExceptions(v)
	}
	return cfg
}

func formatProxyEndpoint(raw, defaultScheme string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if scheme, rest, ok := strings.Cut(raw, "://"); ok {
		switch strings.ToLower(scheme) {
		case "socks", "socks5":
			return "socks5h://" + rest
		default:
			return strings.ToLower(scheme) + "://" + rest
		}
	}
	return defaultScheme + "://" + raw
}

func splitProxyExceptions(raw string) []string {
	parts := strings.FieldsFunc(raw, func(c rune) bool {
		return c == ',' || c == ';' || c == '\n' || c == '\r'
	})
	var out []string
	for _, part := range parts {
		if item := strings.TrimSpace(part); item != "" {
			out = append(out, item)
		}
	}
	return out
}

func appendUniquePatterns(dst []string, items ...string) []string {
	seen := make(map[string]struct{}, len(dst)+len(items))
	for _, item := range dst {
		seen[strings.ToLower(strings.TrimSpace(item))] = struct{}{}
	}
	for _, item := range items {
		norm := strings.TrimSpace(item)
		if norm == "" {
			continue
		}
		key := strings.ToLower(norm)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		dst = append(dst, norm)
	}
	return dst
}

// ResolveProxy resolves the proxy URL for target according to p.
func (p HTTPProxySettings) ResolveProxy(ctx context.Context, target *url.URL, fresh bool) (*url.URL, error) {
	if target == nil {
		return nil, nil
	}
	switch p.Mode {
	case HTTPProxyNone:
		return nil, nil
	case HTTPProxyManual:
		if err := p.Validate(); err != nil {
			return nil, err
		}
		exceptions := splitProxyExceptions(p.Exceptions)
		if shouldBypassProxy(exceptions, target) {
			return nil, nil
		}
		scheme := "http"
		if p.SOCKS {
			scheme = "socks5h"
		}
		proxy := &url.URL{
			Scheme: scheme,
			Host:   net.JoinHostPort(strings.Trim(strings.TrimSpace(p.Host), "[]"), strconv.Itoa(p.Port)),
		}
		if p.Authenticate {
			proxy.User = url.UserPassword(strings.TrimSpace(p.Login), p.Password)
		}
		return proxy, nil
	default:
		cfg := detectAutoProxy(ctx, fresh)
		return ResolveAutoProxyURL(ctx, cfg, target, fresh)
	}
}

// ResolveAutoProxyURL evaluates an AutoProxyConfig against target, honoring
// NoProxy bypass rules, scheme-specific proxies, SOCKS5 fallback, and PAC URLs.
func ResolveAutoProxyURL(ctx context.Context, cfg AutoProxyConfig, target *url.URL, fresh bool) (*url.URL, error) {
	if target == nil || cfg.IsZero() {
		return nil, nil
	}
	if shouldBypassProxy(cfg.NoProxy, target) {
		return nil, nil
	}
	var raw string
	switch strings.ToLower(target.Scheme) {
	case "https", "wss":
		raw = cfg.HTTPSProxy
		if raw == "" {
			raw = cfg.HTTPProxy
		}
	default:
		raw = cfg.HTTPProxy
	}
	if raw == "" {
		raw = cfg.SOCKSProxy
	}
	if raw != "" {
		return parseProxyURL(raw)
	}
	if strings.TrimSpace(cfg.PACURL) != "" {
		return resolvePACProxy(ctx, cfg.PACURL, target, fresh)
	}
	return nil, nil
}

func parseProxyURL(raw string) (*url.URL, error) {
	raw = formatProxyEndpoint(raw, "http")
	if raw == "" {
		return nil, nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	if u.Host == "" {
		return nil, nil
	}
	return u, nil
}

func (p HTTPProxySettings) route(ctx context.Context) (func(*http.Request) (*url.URL, error), error) {
	return p.routeWithOptions(ctx, false)
}

func (p HTTPProxySettings) routeWithOptions(ctx context.Context, fresh bool) (func(*http.Request) (*url.URL, error), error) {
	switch p.Mode {
	case HTTPProxyNone:
		return nil, nil
	case HTTPProxyManual:
		if err := p.Validate(); err != nil {
			return nil, err
		}
		scheme := "http"
		if p.SOCKS {
			scheme = "socks5h"
		}
		proxy := &url.URL{
			Scheme: scheme,
			Host:   net.JoinHostPort(strings.Trim(strings.TrimSpace(p.Host), "[]"), strconv.Itoa(p.Port)),
		}
		if p.Authenticate {
			proxy.User = url.UserPassword(strings.TrimSpace(p.Login), p.Password)
		}
		exceptions := splitProxyExceptions(p.Exceptions)
		return func(request *http.Request) (*url.URL, error) {
			if request == nil || request.URL == nil || shouldBypassProxy(exceptions, request.URL) {
				return nil, nil
			}
			return proxy, nil
		}, nil
	default:
		cfg := detectAutoProxy(ctx, fresh)
		return func(req *http.Request) (*url.URL, error) {
			if req == nil || req.URL == nil {
				return nil, nil
			}
			return ResolveAutoProxyURL(req.Context(), cfg, req.URL, fresh)
		}, nil
	}
}

// NewProxyTransport returns an *http.Transport whose proxy is resolved
// dynamically for each request using the HTTPProxySettings returned by provider.
// Changing settings takes effect immediately without rebuilding clients.
func NewProxyTransport(provider func() HTTPProxySettings) *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSHandshakeTimeout = 20 * time.Second
	transport.ResponseHeaderTimeout = 60 * time.Second
	transport.Proxy = func(req *http.Request) (*url.URL, error) {
		if req == nil || req.URL == nil {
			return nil, nil
		}
		var settings HTTPProxySettings
		if provider != nil {
			settings = provider()
		}
		return settings.ResolveProxy(req.Context(), req.URL, false)
	}
	return transport
}

// ProxyRouteLabel resolves the active proxy for rawURL and returns a
// credential-free display URL (e.g. "http://127.0.0.1:7897"), or "" for direct.
func (p HTTPProxySettings) ProxyRouteLabel(ctx context.Context, rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u == nil || u.Host == "" {
		return ""
	}
	if ctx == nil {
		ctx = context.Background()
	}
	resolved, err := p.ResolveProxy(ctx, u, false)
	if err != nil || resolved == nil {
		return ""
	}
	return SanitizeProxyURL(resolved)
}

// EnvVars computes the subprocess proxy environment variables (both uppercase
// and lowercase variants) corresponding to p. Returns nil when direct
// connections should be used.
func (p HTTPProxySettings) EnvVars(ctx context.Context) map[string]string {
	if ctx == nil {
		ctx = context.Background()
	}
	switch p.Mode {
	case HTTPProxyNone:
		return nil
	case HTTPProxyManual:
		if err := p.Validate(); err != nil {
			return nil
		}
		scheme := "http"
		if p.SOCKS {
			scheme = "socks5h"
		}
		proxyURL := &url.URL{
			Scheme: scheme,
			Host:   net.JoinHostPort(strings.Trim(strings.TrimSpace(p.Host), "[]"), strconv.Itoa(p.Port)),
		}
		if p.Authenticate {
			proxyURL.User = url.UserPassword(strings.TrimSpace(p.Login), p.Password)
		}
		ep := proxyURL.String()
		noProxy := formatNoProxyEnv(splitProxyExceptions(p.Exceptions))
		return map[string]string{
			"HTTP_PROXY":  ep,
			"http_proxy":  ep,
			"HTTPS_PROXY": ep,
			"https_proxy": ep,
			"ALL_PROXY":   ep,
			"all_proxy":   ep,
			"NO_PROXY":    noProxy,
			"no_proxy":    noProxy,
		}
	default:
		cfg := detectAutoProxy(ctx, false)
		return autoProxyEnvVars(ctx, cfg)
	}
}

func autoProxyEnvVars(ctx context.Context, cfg AutoProxyConfig) map[string]string {
	httpProxy := strings.TrimSpace(cfg.HTTPProxy)
	httpsProxy := strings.TrimSpace(cfg.HTTPSProxy)
	socksProxy := strings.TrimSpace(cfg.SOCKSProxy)
	if httpProxy == "" && httpsProxy == "" && socksProxy == "" && strings.TrimSpace(cfg.PACURL) != "" {
		probeTarget, _ := url.Parse("https://github.com/")
		if resolved, err := resolvePACProxy(ctx, cfg.PACURL, probeTarget, false); err == nil && resolved != nil {
			ep := resolved.String()
			httpProxy = ep
			httpsProxy = ep
			if strings.HasPrefix(strings.ToLower(resolved.Scheme), "socks") {
				socksProxy = ep
			}
		}
	}
	if httpProxy == "" {
		httpProxy = socksProxy
	}
	if httpsProxy == "" {
		httpsProxy = httpProxy
	}
	if httpsProxy == "" {
		httpsProxy = socksProxy
	}
	allProxy := socksProxy
	if allProxy == "" {
		allProxy = httpsProxy
	}
	if allProxy == "" {
		allProxy = httpProxy
	}
	if httpProxy == "" && httpsProxy == "" && allProxy == "" {
		return nil
	}
	vars := make(map[string]string, 8)
	if httpProxy != "" {
		vars["HTTP_PROXY"] = httpProxy
		vars["http_proxy"] = httpProxy
	}
	if httpsProxy != "" {
		vars["HTTPS_PROXY"] = httpsProxy
		vars["https_proxy"] = httpsProxy
	}
	if allProxy != "" {
		vars["ALL_PROXY"] = allProxy
		vars["all_proxy"] = allProxy
	}
	noProxy := formatNoProxyEnv(cfg.NoProxy)
	if noProxy != "" {
		vars["NO_PROXY"] = noProxy
		vars["no_proxy"] = noProxy
	}
	return vars
}

func formatNoProxyEnv(patterns []string) string {
	merged := appendUniquePatterns([]string{"localhost", "127.0.0.1", "::1"}, patterns...)
	out := make([]string, 0, len(merged))
	for _, item := range merged {
		if strings.EqualFold(strings.TrimSpace(item), "<local>") {
			continue
		}
		out = append(out, item)
	}
	return strings.Join(out, ",")
}

// ApplyProxyEnv returns a copy of baseEnv with proxy environment variables
// synchronized to settings. Under HTTPProxyNone (or when auto-detect finds no
// proxy), conflicting proxy variables are removed so subprocesses connect
// directly. Under active Auto or Manual proxy settings, HTTP_PROXY,
// HTTPS_PROXY, ALL_PROXY, and NO_PROXY (upper and lower case) are injected.
func ApplyProxyEnv(baseEnv []string, settings HTTPProxySettings, ctx context.Context) []string {
	vars := settings.EnvVars(ctx)
	out := make([]string, 0, len(baseEnv)+len(vars))
	for _, entry := range baseEnv {
		key, _, ok := strings.Cut(entry, "=")
		if !ok {
			out = append(out, entry)
			continue
		}
		if isManagedProxyEnvKey(key) {
			continue
		}
		out = append(out, entry)
	}
	if len(vars) == 0 {
		return out
	}
	keys := make([]string, 0, len(vars))
	for k := range vars {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		out = append(out, k+"="+vars[k])
	}
	return out
}

func isManagedProxyEnvKey(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "http_proxy", "https_proxy", "all_proxy", "no_proxy",
		"npm_config_proxy", "npm_config_https_proxy":
		return true
	default:
		return false
	}
}

// shouldBypassProxy reports whether target should connect directly based on
// loopback rules and OS/env/manual exception patterns.
func shouldBypassProxy(exceptions []string, target *url.URL) bool {
	if target == nil {
		return true
	}
	host := strings.ToLower(strings.TrimSpace(target.Hostname()))
	if host == "" {
		return true
	}
	ip := net.ParseIP(host)
	if host == "localhost" || (ip != nil && ip.IsLoopback()) {
		return true
	}
	port := target.Port()
	for _, raw := range exceptions {
		pattern := strings.ToLower(strings.TrimSpace(raw))
		if pattern == "" {
			continue
		}
		if pattern == "*" {
			return true
		}
		if pattern == "<local>" {
			if !strings.Contains(host, ".") && ip == nil {
				return true
			}
			continue
		}
		if strings.Contains(pattern, "/") {
			if ip != nil && matchCIDRPattern(pattern, ip) {
				return true
			}
			continue
		}
		// Handle optional host:port pattern (avoid splitting bare IPv6 literals).
		patHost, patPort := pattern, ""
		if strings.Count(pattern, ":") == 1 {
			if h, p, ok := strings.Cut(pattern, ":"); ok && p != "" {
				patHost, patPort = h, p
			}
		} else if strings.HasPrefix(pattern, "[") {
			if h, p, err := net.SplitHostPort(pattern); err == nil {
				patHost, patPort = strings.Trim(h, "[]"), p
			}
		}
		if patPort != "" && port != "" && patPort != port {
			continue
		}
		if patPort != "" && port == "" {
			defaultPort := "80"
			if strings.EqualFold(target.Scheme, "https") {
				defaultPort = "443"
			}
			if patPort != defaultPort {
				continue
			}
		}
		if strings.HasPrefix(patHost, ".") {
			trimmed := strings.TrimPrefix(patHost, ".")
			if host == trimmed || strings.HasSuffix(host, patHost) {
				return true
			}
			continue
		}
		if matchProxyHost(patHost, host) {
			return true
		}
	}
	return false
}

// matchCIDRPattern supports both standard CIDRs (192.168.0.0/16) and macOS
// short IPv4 CIDRs reported by scutil (e.g. 169.254/16, 10/8).
func matchCIDRPattern(pattern string, ip net.IP) bool {
	if _, network, err := net.ParseCIDR(pattern); err == nil {
		return network.Contains(ip)
	}
	addr, mask, ok := strings.Cut(pattern, "/")
	if !ok || strings.Contains(addr, ":") {
		return false
	}
	octets := strings.Split(addr, ".")
	if len(octets) == 0 || len(octets) >= 4 {
		return false
	}
	for len(octets) < 4 {
		octets = append(octets, "0")
	}
	if _, network, err := net.ParseCIDR(strings.Join(octets, ".") + "/" + mask); err == nil {
		return network.Contains(ip)
	}
	return false
}

// An asterisk in an exception matches any characters, including periods.
func matchProxyHost(pattern, host string) bool {
	first, rest, wildcard := strings.Cut(pattern, "*")
	if !wildcard {
		return host == first
	}
	value, ok := strings.CutPrefix(host, first)
	if !ok {
		return false
	}
	parts := strings.Split(rest, "*")
	for _, part := range parts[:len(parts)-1] {
		_, tail, found := strings.Cut(value, part)
		if !found {
			return false
		}
		value = tail
	}
	return strings.HasSuffix(value, parts[len(parts)-1])
}

func (p HTTPProxySettings) transport(ctx context.Context) (*http.Transport, error) {
	route, err := p.route(ctx)
	if err != nil {
		return nil, err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = route
	return transport, nil
}

func (p HTTPProxySettings) CheckConnection(ctx context.Context, target string) (string, error) {
	status, _, err := p.CheckConnectionDetail(ctx, target)
	return status, err
}

// CheckConnectionDetail performs a live GET request against target using a
// fresh proxy resolution and returns the HTTP status plus the sanitized proxy
// URL actually used (or "" for a direct connection).
func (p HTTPProxySettings) CheckConnectionDetail(ctx context.Context, target string) (string, string, error) {
	ctx, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	route, err := p.routeWithOptions(ctx, true)
	if err != nil {
		return "", "", err
	}
	var usedMu sync.Mutex
	var usedProxy string
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if route != nil {
		transport.Proxy = func(req *http.Request) (*url.URL, error) {
			u, err := route(req)
			if err == nil {
				usedMu.Lock()
				usedProxy = SanitizeProxyURL(u)
				usedMu.Unlock()
			}
			return u, err
		}
	} else {
		transport.Proxy = nil
	}
	defer transport.CloseIdleConnections()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, withHTTPScheme(strings.TrimSpace(target)), nil)
	if err != nil {
		return "", "", err
	}
	if !isHTTPURL(request.URL) {
		return "", "", errors.New("request URL must use HTTP or HTTPS and include a host")
	}
	client := http.Client{Transport: transport}
	response, err := client.Do(request)
	usedMu.Lock()
	via := usedProxy
	usedMu.Unlock()
	if err != nil {
		return "", via, err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusProxyAuthRequired {
		return "", via, errors.New("proxy authentication required (407)")
	}
	return response.Status, via, nil
}

func withHTTPScheme(target string) string {
	scheme, _, ok := strings.Cut(target, "://")
	if ok && scheme != "" && !strings.ContainsAny(scheme, ":/?# \t") {
		return target
	}
	return "http://" + target
}

// --- PAC (Proxy Auto-Config) pure-Go fetcher & lightweight evaluator ---

type pacCacheEntry struct {
	script  string
	updated time.Time
}

var pacScriptCache struct {
	sync.Mutex
	entries map[string]pacCacheEntry
}

func resolvePACProxy(ctx context.Context, pacURL string, target *url.URL, fresh bool) (*url.URL, error) {
	script, err := fetchPACScript(ctx, pacURL, fresh)
	if err != nil || strings.TrimSpace(script) == "" {
		return nil, nil
	}
	return evaluatePACScript(script, target), nil
}

func fetchPACScript(ctx context.Context, rawURL string, fresh bool) (string, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "", nil
	}
	if !fresh {
		pacScriptCache.Lock()
		if entry, ok := pacScriptCache.entries[rawURL]; ok && time.Since(entry.updated) < 30*time.Second {
			pacScriptCache.Unlock()
			return entry.script, nil
		}
		pacScriptCache.Unlock()
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}
	var body []byte
	switch strings.ToLower(parsed.Scheme) {
	case "file":
		path := parsed.Path
		if parsed.Host != "" && !strings.EqualFold(parsed.Host, "localhost") {
			path = "//" + parsed.Host + path
		}
		path = filepath.FromSlash(path)
		f, err := os.Open(path)
		if err != nil {
			return "", err
		}
		defer f.Close()
		body, err = io.ReadAll(io.LimitReader(f, 256*1024))
		if err != nil {
			return "", err
		}
	case "http", "https":
		fetchCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.Proxy = nil // Never recurse proxy resolution when fetching PAC.
		defer transport.CloseIdleConnections()
		req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, rawURL, nil)
		if err != nil {
			return "", err
		}
		resp, err := (&http.Client{Transport: transport}).Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return "", fmt.Errorf("pac fetch status %d", resp.StatusCode)
		}
		body, err = io.ReadAll(io.LimitReader(resp.Body, 256*1024))
		if err != nil {
			return "", err
		}
	default:
		return "", fmt.Errorf("unsupported PAC scheme %q", parsed.Scheme)
	}
	script := string(body)
	pacScriptCache.Lock()
	if pacScriptCache.entries == nil {
		pacScriptCache.entries = make(map[string]pacCacheEntry)
	}
	pacScriptCache.entries[rawURL] = pacCacheEntry{script: script, updated: time.Now()}
	pacScriptCache.Unlock()
	return script, nil
}

var (
	pacDirectiveRe     = regexp.MustCompile(`(?i)\b(PROXY|HTTPS|SOCKS5|SOCKS)\s+([a-z0-9.\[\]:_-]+:\d+)`)
	pacStringLiteralRe = regexp.MustCompile(`["']([^"'\r\n]{1,512})["']`)
	pacDirectBypassRe  = regexp.MustCompile(`(?is)if\s*\(([^\r\n{};]{1,400})\)\s*\{?\s*return\s+["']DIRECT["']`)
	pacShExpMatchRe    = regexp.MustCompile(`(?i)shExpMatch\s*\(\s*host\s*,\s*["']([^"']+)["']\s*\)`)
	pacDnsDomainIsRe   = regexp.MustCompile(`(?i)dnsDomainIs\s*\(\s*host\s*,\s*["']([^"']+)["']\s*\)`)
	pacIsPlainHostRe   = regexp.MustCompile(`(?i)isPlainHostName\s*\(\s*host\s*\)`)
)

// evaluatePACScript extracts the effective proxy URL for target from common
// PAC scripts (Clash, Surge, V2Ray, Shadowsocks, corporate PAC) in pure Go.
func evaluatePACScript(script string, target *url.URL) *url.URL {
	if target == nil || strings.TrimSpace(script) == "" {
		return nil
	}
	host := strings.ToLower(strings.TrimSpace(target.Hostname()))
	// Check simple early-return DIRECT bypass guards like:
	//   if (isPlainHostName(host) || dnsDomainIs(host, ".local") || shExpMatch(host, "*.internal")) return "DIRECT";
	for _, m := range pacDirectBypassRe.FindAllStringSubmatch(script, -1) {
		cond := m[1]
		if pacIsPlainHostRe.MatchString(cond) && !strings.Contains(host, ".") && net.ParseIP(host) == nil {
			return nil
		}
		for _, dm := range pacDnsDomainIsRe.FindAllStringSubmatch(cond, -1) {
			suffix := strings.ToLower(strings.TrimSpace(dm[1]))
			if suffix != "" && (host == strings.TrimPrefix(suffix, ".") || strings.HasSuffix(host, suffix)) {
				return nil
			}
		}
		for _, sm := range pacShExpMatchRe.FindAllStringSubmatch(cond, -1) {
			if matchProxyHost(strings.ToLower(strings.TrimSpace(sm[1])), host) {
				return nil
			}
		}
	}
	// Scan string literals for PAC proxy directive chains (e.g. "PROXY 127.0.0.1:7890; SOCKS5 127.0.0.1:7891; DIRECT").
	for _, lit := range pacStringLiteralRe.FindAllStringSubmatch(script, -1) {
		if u := parsePACDirectiveChain(lit[1]); u != nil {
			return u
		}
	}
	return nil
}

func parsePACDirectiveChain(chain string) *url.URL {
	for entry := range strings.SplitSeq(chain, ";") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if strings.EqualFold(entry, "DIRECT") {
			return nil
		}
		m := pacDirectiveRe.FindStringSubmatch(entry)
		if len(m) != 3 {
			continue
		}
		kind, hostPort := strings.ToUpper(m[1]), strings.TrimSpace(m[2])
		var scheme string
		switch kind {
		case "PROXY":
			scheme = "http"
		case "HTTPS":
			scheme = "https"
		case "SOCKS5", "SOCKS":
			scheme = "socks5h"
		default:
			continue
		}
		if u, err := url.Parse(scheme + "://" + hostPort); err == nil && u.Host != "" {
			return u
		}
	}
	return nil
}

// parseWindowsAutoProxySettings converts WinINet Internet Settings ProxyEnable,
// ProxyServer, ProxyOverride, and AutoConfigURL registry values into an AutoProxyConfig.
func parseWindowsAutoProxySettings(enabled bool, proxyServer, proxyOverride, autoConfigURL string) AutoProxyConfig {
	var cfg AutoProxyConfig
	autoConfigURL = strings.TrimSpace(autoConfigURL)
	if autoConfigURL != "" {
		cfg.PACURL = autoConfigURL
		cfg.Source = "pac"
	}
	if !enabled {
		return cfg
	}
	proxyServer = strings.TrimSpace(proxyServer)
	if proxyServer == "" {
		return cfg
	}
	if !strings.Contains(proxyServer, "=") {
		endpoint := formatProxyEndpoint(proxyServer, "http")
		cfg.HTTPProxy = endpoint
		cfg.HTTPSProxy = endpoint
		cfg.Source = "system"
	} else {
		for entry := range strings.SplitSeq(proxyServer, ";") {
			entry = strings.TrimSpace(entry)
			if entry == "" {
				continue
			}
			key, value, ok := strings.Cut(entry, "=")
			if !ok {
				continue
			}
			switch strings.ToLower(strings.TrimSpace(key)) {
			case "http":
				cfg.HTTPProxy = formatProxyEndpoint(value, "http")
				cfg.Source = "system"
			case "https":
				cfg.HTTPSProxy = formatProxyEndpoint(value, "http")
				cfg.Source = "system"
			case "socks":
				cfg.SOCKSProxy = formatProxyEndpoint(value, "socks5h")
				cfg.Source = "system"
			}
		}
		if cfg.HTTPProxy == "" {
			cfg.HTTPProxy = cfg.SOCKSProxy
		}
		if cfg.HTTPSProxy == "" {
			cfg.HTTPSProxy = cfg.SOCKSProxy
		}
	}
	var exceptions []string
	for item := range strings.SplitSeq(proxyOverride, ";") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if strings.EqualFold(item, "<local>") {
			exceptions = append(exceptions, "<local>", "localhost", "127.0.0.1", "::1")
			continue
		}
		exceptions = append(exceptions, item)
	}
	cfg.NoProxy = appendUniquePatterns(nil, exceptions...)
	return cfg
}

// parseWindowsProxySettings converts WinINet Internet Settings ProxyServer and
// ProxyOverride registry values into an httpproxy.Config.
func parseWindowsProxySettings(proxyServer, proxyOverride string) httpproxy.Config {
	auto := parseWindowsAutoProxySettings(true, proxyServer, proxyOverride, "")
	var noProxy []string
	for _, item := range auto.NoProxy {
		if item == "<local>" {
			continue
		}
		noProxy = append(noProxy, item)
	}
	return httpproxy.Config{
		HTTPProxy:  auto.HTTPProxy,
		HTTPSProxy: auto.HTTPSProxy,
		NoProxy:    strings.Join(noProxy, ","),
	}
}

// parseMacProxySettings parses `scutil --proxy` output into an AutoProxyConfig.
func parseMacProxySettings(text string) AutoProxyConfig {
	values := make(map[string]string)
	var exceptions []string
	inExceptions := false
	for line := range strings.SplitSeq(text, "\n") {
		key, value, found := strings.Cut(line, " : ")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		switch {
		case key == "ExceptionsList":
			inExceptions = true
		case inExceptions && key == "}":
			inExceptions = false
		case inExceptions && found:
			if value != "" {
				exceptions = append(exceptions, value)
			}
		case found:
			values[key] = value
		}
	}
	address := func(kind, scheme string) string {
		if values[kind+"Enable"] == "1" && values[kind+"Proxy"] != "" && values[kind+"Port"] != "" {
			return scheme + "://" + net.JoinHostPort(values[kind+"Proxy"], values[kind+"Port"])
		}
		return ""
	}
	var cfg AutoProxyConfig
	cfg.HTTPProxy = address("HTTP", "http")
	cfg.HTTPSProxy = address("HTTPS", "http")
	cfg.SOCKSProxy = address("SOCKS", "socks5h")
	if cfg.HTTPProxy == "" && cfg.SOCKSProxy != "" {
		cfg.HTTPProxy = cfg.SOCKSProxy
	}
	if cfg.HTTPSProxy == "" && cfg.SOCKSProxy != "" {
		cfg.HTTPSProxy = cfg.SOCKSProxy
	}
	if values["ProxyAutoConfigEnable"] == "1" {
		if pac := strings.TrimSpace(values["ProxyAutoConfigURLString"]); pac != "" {
			cfg.PACURL = pac
		}
	}
	cfg.NoProxy = appendUniquePatterns(nil, exceptions...)
	switch {
	case cfg.HTTPProxy != "" || cfg.HTTPSProxy != "" || cfg.SOCKSProxy != "":
		cfg.Source = "system"
	case cfg.PACURL != "":
		cfg.Source = "pac"
	}
	return cfg
}

func parseGNOMEIgnoreHosts(raw string) []string {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimPrefix(raw, "@as ")
	raw = strings.TrimPrefix(raw, "[")
	raw = strings.TrimSuffix(raw, "]")
	var out []string
	for item := range strings.SplitSeq(raw, ",") {
		item = strings.Trim(strings.TrimSpace(item), "'\"")
		if item != "" {
			out = append(out, item)
		}
	}
	return out
}

func parseKDEProxySettings(text string) AutoProxyConfig {
	inSection := false
	values := make(map[string]string)
	for line := range strings.SplitSeq(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			inSection = strings.HasPrefix(trimmed, "[Proxy Settings]")
			continue
		}
		if !inSection {
			continue
		}
		if k, v, ok := strings.Cut(trimmed, "="); ok {
			values[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	switch values["ProxyType"] {
	case "2":
		pac := strings.TrimSpace(values["Proxy Config Script"])
		if pac == "" {
			return AutoProxyConfig{}
		}
		return AutoProxyConfig{PACURL: pac, Source: "pac"}
	case "1":
		parseKDEHost := func(val, scheme string) string {
			val = strings.TrimSpace(val)
			if val == "" {
				return ""
			}
			fields := strings.Fields(val)
			if len(fields) == 2 {
				host := fields[0]
				if _, err := strconv.Atoi(fields[1]); err == nil {
					if strings.Contains(host, "://") {
						return formatProxyEndpoint(strings.TrimRight(host, "/")+":"+fields[1], scheme)
					}
					return formatProxyEndpoint(net.JoinHostPort(host, fields[1]), scheme)
				}
			}
			return formatProxyEndpoint(val, scheme)
		}
		var cfg AutoProxyConfig
		cfg.HTTPProxy = parseKDEHost(values["httpProxy"], "http")
		cfg.HTTPSProxy = parseKDEHost(values["httpsProxy"], "http")
		cfg.SOCKSProxy = parseKDEHost(values["socksProxy"], "socks5h")
		if cfg.HTTPProxy == "" && cfg.SOCKSProxy != "" {
			cfg.HTTPProxy = cfg.SOCKSProxy
		}
		if cfg.HTTPSProxy == "" && cfg.SOCKSProxy != "" {
			cfg.HTTPSProxy = cfg.SOCKSProxy
		}
		if noProxy := values["NoProxyFor"]; noProxy != "" {
			cfg.NoProxy = splitProxyExceptions(noProxy)
		}
		if !cfg.IsZero() {
			cfg.Source = "system"
		}
		return cfg
	default:
		return AutoProxyConfig{}
	}
}
