package plugins

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "golang.org/x/image/webp"
)

const (
	// MaxPluginIconBytes caps custom plugin icons (both local and remote) at 2 MiB.
	MaxPluginIconBytes = 2 << 20
	// MaxPluginIconDimension caps either width or height of a custom plugin icon.
	MaxPluginIconDimension = 4096
	maxPluginIconPixels    = 16_000_000
	maxPluginIconRedirects = 5
	iconFetchTimeout       = 30 * time.Second
)

var (
	ErrInvalidIconURL  = errors.New("plugins: invalid icon URL")
	ErrIconTooLarge    = errors.New("plugins: icon exceeds 2 MiB limit")
	ErrInvalidIconData = errors.New("plugins: unsupported or corrupted icon image")
)

var iconSupportedExts = []string{".png", ".jpg", ".webp"}

// CachedIcon holds validated custom icon image bytes and decoded dimensions.
type CachedIcon struct {
	Data   []byte
	Ext    string
	Width  int
	Height int
	Path   string
}

type iconFlight struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	icon    CachedIcon
	err     error
}

// DetectIconFormat inspects the magic bytes of data and returns the canonical
// file extension (".png", ".jpg", or ".webp") when recognized.
func DetectIconFormat(data []byte) (string, bool) {
	ext, _, ok := detectIconFormat(data)
	return ext, ok
}

func detectIconFormat(data []byte) (ext, format string, ok bool) {
	if len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return ".png", "png", true
	}
	if len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF {
		return ".jpg", "jpeg", true
	}
	if len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")) {
		return ".webp", "webp", true
	}
	return "", "", false
}

// ValidateIconBytes enforces the size cap, PNG/JPEG/WebP magic bytes, format
// agreement, single-side & total pixel caps, and full image decodability.
func ValidateIconBytes(data []byte) (ext string, width, height int, err error) {
	if len(data) == 0 {
		return "", 0, 0, ErrInvalidIconData
	}
	if len(data) > MaxPluginIconBytes {
		return "", 0, 0, ErrIconTooLarge
	}
	ext, expectedFormat, ok := detectIconFormat(data)
	if !ok {
		return "", 0, 0, ErrInvalidIconData
	}
	cfg, cfgFormat, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfgFormat != expectedFormat {
		return "", 0, 0, fmt.Errorf("%w: invalid %s header", ErrInvalidIconData, expectedFormat)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 ||
		cfg.Width > MaxPluginIconDimension || cfg.Height > MaxPluginIconDimension ||
		int64(cfg.Width)*int64(cfg.Height) > maxPluginIconPixels {
		return "", 0, 0, ErrInvalidIconData
	}
	if _, fullFormat, err := image.Decode(bytes.NewReader(data)); err != nil || fullFormat != expectedFormat {
		return "", 0, 0, fmt.Errorf("%w: decode %s failed", ErrInvalidIconData, expectedFormat)
	}
	return ext, cfg.Width, cfg.Height, nil
}

// LoadLocalIcon safely resolves, opens via os.OpenRoot (eliminating TOCTOU),
// requires a regular file, and fully validates manifest.Icon inside pluginDir.
// It returns (CachedIcon{}, false, nil) when manifest.Icon is unset.
func LoadLocalIcon(pluginDir string, manifest *PluginManifest) (CachedIcon, bool, error) {
	iconPath, hasIcon, err := manifest.ResolveIconPath(pluginDir)
	if err != nil || !hasIcon {
		return CachedIcon{}, hasIcon, err
	}
	root, err := os.OpenRoot(pluginDir)
	if err != nil {
		return CachedIcon{}, true, err
	}
	defer root.Close()

	normalized := strings.ReplaceAll(strings.TrimSpace(manifest.Icon), `\`, "/")
	cleanRel := filepath.Clean(filepath.FromSlash(normalized))
	// Stat through os.Root before opening so FIFOs/named pipes are rejected
	// without blocking in open(O_RDONLY).
	preInfo, err := root.Stat(cleanRel)
	if err != nil {
		return CachedIcon{}, true, err
	}
	if !preInfo.Mode().IsRegular() {
		return CachedIcon{}, true, fmt.Errorf("%w: icon path is not a regular file", ErrInvalidIconData)
	}
	if preInfo.Size() > MaxPluginIconBytes {
		return CachedIcon{}, true, ErrIconTooLarge
	}

	f, err := root.Open(cleanRel)
	if err != nil {
		return CachedIcon{}, true, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return CachedIcon{}, true, err
	}
	if !info.Mode().IsRegular() || !os.SameFile(preInfo, info) {
		return CachedIcon{}, true, fmt.Errorf("%w: icon path is not a regular file", ErrInvalidIconData)
	}
	if info.Size() > MaxPluginIconBytes {
		return CachedIcon{}, true, ErrIconTooLarge
	}

	data, err := io.ReadAll(io.LimitReader(f, MaxPluginIconBytes+1))
	if err != nil {
		return CachedIcon{}, true, err
	}
	ext, w, h, err := ValidateIconBytes(data)
	if err != nil {
		return CachedIcon{}, true, err
	}
	return CachedIcon{
		Data:   data,
		Ext:    ext,
		Width:  w,
		Height: h,
		Path:   iconPath,
	}, true, nil
}

func validateIconURL(rawURL string, allowTestLocalHTTP bool) (string, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "", fmt.Errorf("%w: empty URL", ErrInvalidIconURL)
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidIconURL, err)
	}
	scheme := strings.ToLower(parsed.Scheme)
	switch scheme {
	case "https":
		// always allowed subject to host checks below
	case "http":
		if !allowTestLocalHTTP {
			return "", fmt.Errorf("%w: scheme %q is not allowed (https required)", ErrInvalidIconURL, parsed.Scheme)
		}
	default:
		return "", fmt.Errorf("%w: scheme %q is not allowed", ErrInvalidIconURL, parsed.Scheme)
	}
	host := strings.TrimSpace(parsed.Hostname())
	if host == "" {
		return "", fmt.Errorf("%w: missing host", ErrInvalidIconURL)
	}
	lowerHost := strings.ToLower(strings.TrimSuffix(host, "."))
	if lowerHost == "localhost" || strings.HasSuffix(lowerHost, ".localhost") {
		if !allowTestLocalHTTP {
			return "", fmt.Errorf("%w: loopback host %q is not allowed", ErrInvalidIconURL, host)
		}
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		if isBlockedIconIP(addr, allowTestLocalHTTP) {
			return "", fmt.Errorf("%w: non-public IP %q is not allowed", ErrInvalidIconURL, host)
		}
	}
	return rawURL, nil
}

func isBlockedIconIP(addr netip.Addr, allowTestLoopback bool) bool {
	if addr.IsLoopback() {
		return !allowTestLoopback
	}
	return addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() ||
		!addr.IsGlobalUnicast()
}

func (c *MarketplaceClient) iconCacheDir() string {
	if c == nil || strings.TrimSpace(c.CacheDir) == "" {
		return ""
	}
	return filepath.Join(c.CacheDir, "icons")
}

func iconURLHash(iconURL string) string {
	sum := sha256.Sum256([]byte(iconURL))
	return hex.EncodeToString(sum[:])
}

// IconCachePath returns the on-disk cache path for iconURL and extension.
func (c *MarketplaceClient) IconCachePath(iconURL, ext string) string {
	dir := c.iconCacheDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, iconURLHash(strings.TrimSpace(iconURL))+ext)
}

// RemoveCachedIcon removes any on-disk cached icon files for iconURL.
func (c *MarketplaceClient) RemoveCachedIcon(iconURL string) {
	dir := c.iconCacheDir()
	normURL := strings.TrimSpace(iconURL)
	if dir == "" || normURL == "" {
		return
	}
	hash := iconURLHash(normURL)
	for _, ext := range iconSupportedExts {
		_ = os.Remove(filepath.Join(dir, hash+ext))
	}
}

// ReadCachedIcon reads and validates a previously cached icon for iconURL from
// <CacheDir>/icons/<hash>.<ext>, returning (CachedIcon{}, false) on cache miss.
func (c *MarketplaceClient) ReadCachedIcon(iconURL string) (CachedIcon, bool) {
	dir := c.iconCacheDir()
	if dir == "" {
		return CachedIcon{}, false
	}
	normURL := strings.TrimSpace(iconURL)
	if normURL == "" {
		return CachedIcon{}, false
	}
	hash := iconURLHash(normURL)
	for _, ext := range iconSupportedExts {
		p := filepath.Join(dir, hash+ext)
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		data, readErr := io.ReadAll(io.LimitReader(f, MaxPluginIconBytes+1))
		_ = f.Close()
		if readErr != nil {
			continue
		}
		detectedExt, w, h, valErr := ValidateIconBytes(data)
		if valErr != nil || detectedExt != ext {
			_ = os.Remove(p)
			continue
		}
		return CachedIcon{
			Data:   data,
			Ext:    detectedExt,
			Width:  w,
			Height: h,
			Path:   p,
		}, true
	}
	return CachedIcon{}, false
}

func (c *MarketplaceClient) writeCachedIcon(iconURL, ext string, data []byte) string {
	dir := c.iconCacheDir()
	if dir == "" {
		return ""
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	hash := iconURLHash(iconURL)
	target := filepath.Join(dir, hash+ext)
	tmp := target + ".tmp." + randomHex(6)
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return ""
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return ""
	}
	for _, otherExt := range iconSupportedExts {
		if otherExt != ext {
			_ = os.Remove(filepath.Join(dir, hash+otherExt))
		}
	}
	return target
}

// FetchIcon returns the validated icon for iconURL, reading from disk cache
// first and otherwise downloading via c.HTTPClient (applying githubMirror when
// GitHub-hosted) with concurrent request deduplication per (iconURL, githubMirror).
func (c *MarketplaceClient) FetchIcon(ctx context.Context, iconURL, githubMirror string) (CachedIcon, error) {
	if c == nil {
		return CachedIcon{}, errors.New("plugins: marketplace client is nil")
	}
	normURL, err := validateIconURL(iconURL, c.AllowTestLocalHTTP)
	if err != nil {
		return CachedIcon{}, err
	}
	mirror := strings.TrimSpace(githubMirror)
	effectiveURL := RewriteDownloadURL(normURL, mirror)
	if _, err := validateIconURL(effectiveURL, c.AllowTestLocalHTTP); err != nil {
		return CachedIcon{}, err
	}
	if cached, ok := c.ReadCachedIcon(normURL); ok {
		return cached, nil
	}

	flightKey := normURL + "\x00" + mirror

	c.iconMu.Lock()
	if c.iconInflight == nil {
		c.iconInflight = make(map[string]*iconFlight)
	}
	flight, joined := c.iconInflight[flightKey]
	if joined {
		flight.waiters++
		c.iconMu.Unlock()
	} else {
		fetchCtx, cancel := context.WithTimeout(context.Background(), iconFetchTimeout)
		flight = &iconFlight{
			done:    make(chan struct{}),
			cancel:  cancel,
			waiters: 1,
		}
		c.iconInflight[flightKey] = flight
		c.iconMu.Unlock()

		go func() {
			defer func() {
				if r := recover(); r != nil {
					flight.err = fmt.Errorf("plugins: icon download panic: %v", r)
				}
				cancel()
				c.iconMu.Lock()
				if cur, ok := c.iconInflight[flightKey]; ok && cur == flight {
					delete(c.iconInflight, flightKey)
				}
				c.iconMu.Unlock()
				close(flight.done)
			}()
			icon, fetchErr := c.downloadIcon(fetchCtx, normURL, effectiveURL)
			flight.icon = icon
			flight.err = fetchErr
		}()
	}

	select {
	case <-flight.done:
		return flight.icon, flight.err
	case <-ctx.Done():
		c.iconMu.Lock()
		flight.waiters--
		if flight.waiters <= 0 && flight.cancel != nil {
			flight.cancel()
		}
		c.iconMu.Unlock()
		return CachedIcon{}, ctx.Err()
	}
}

// FetchIconAsync fetches iconURL asynchronously off the caller's goroutine
// and delivers the result to onDone when finished.
func (c *MarketplaceClient) FetchIconAsync(ctx context.Context, iconURL, githubMirror string, onDone func(CachedIcon, error)) {
	go func() {
		icon, err := c.FetchIcon(ctx, iconURL, githubMirror)
		if onDone != nil {
			onDone(icon, err)
		}
	}()
}

func (c *MarketplaceClient) downloadIcon(ctx context.Context, normURL, effectiveURL string) (CachedIcon, error) {
	if cached, ok := c.ReadCachedIcon(normURL); ok {
		return cached, nil
	}
	baseClient := c.HTTPClient
	if baseClient == nil {
		baseClient = &http.Client{Timeout: iconFetchTimeout}
	}
	clientCopy := *baseClient
	allowLocal := c.AllowTestLocalHTTP
	checkResolvedIPs := func(ctx context.Context, raw string) error {
		if allowLocal {
			return nil
		}
		parsed, err := url.Parse(raw)
		if err != nil {
			return nil
		}
		if tr, ok := clientCopy.Transport.(*http.Transport); ok && tr != nil && tr.Proxy != nil {
			if pURL, pErr := tr.Proxy(&http.Request{URL: parsed}); pErr == nil && pURL != nil {
				return nil
			}
		}
		host := strings.TrimSpace(parsed.Hostname())
		if host == "" {
			return nil
		}
		if _, err := netip.ParseAddr(host); err == nil {
			return nil
		}
		addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil
		}
		for _, addr := range addrs {
			if isBlockedIconIP(addr.Unmap(), false) {
				return fmt.Errorf("%w: host %q resolved to non-public IP %s", ErrInvalidIconURL, host, addr)
			}
		}
		return nil
	}
	if err := checkResolvedIPs(ctx, effectiveURL); err != nil {
		return CachedIcon{}, err
	}
	clientCopy.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxPluginIconRedirects {
			return fmt.Errorf("%w: too many redirects", ErrInvalidIconURL)
		}
		if len(via) > 0 && strings.EqualFold(via[len(via)-1].URL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
			return fmt.Errorf("%w: https to %s redirect downgrade blocked", ErrInvalidIconURL, req.URL.Scheme)
		}
		if _, err := validateIconURL(req.URL.String(), allowLocal); err != nil {
			return err
		}
		if err := checkResolvedIPs(req.Context(), req.URL.String()); err != nil {
			return err
		}
		return nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, effectiveURL, nil)
	if err != nil {
		return CachedIcon{}, err
	}
	req.Header.Set("Accept", "image/png, image/webp, image/jpeg")

	resp, err := clientCopy.Do(req)
	if err != nil {
		return CachedIcon{}, fmt.Errorf("plugins: fetch icon %s: %w", effectiveURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return CachedIcon{}, fmt.Errorf("plugins: fetch icon HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > MaxPluginIconBytes {
		return CachedIcon{}, ErrIconTooLarge
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxPluginIconBytes+1))
	if err != nil {
		return CachedIcon{}, err
	}
	ext, w, h, err := ValidateIconBytes(data)
	if err != nil {
		return CachedIcon{}, err
	}
	cachePath := c.writeCachedIcon(normURL, ext, data)
	return CachedIcon{
		Data:   data,
		Ext:    ext,
		Width:  w,
		Height: h,
		Path:   cachePath,
	}, nil
}
