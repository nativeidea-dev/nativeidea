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
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "golang.org/x/image/webp"
)

const (
	// MaxPluginIconBytes caps custom plugin icons (both local and remote) at 2 MiB.
	MaxPluginIconBytes  = 2 << 20
	maxPluginIconPixels = 16_000_000
	iconFetchTimeout    = 30 * time.Second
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
	done chan struct{}
	icon CachedIcon
	err  error
}

// DetectIconFormat inspects the magic bytes of data and returns the canonical
// file extension (".png", ".jpg", or ".webp") when recognized.
func DetectIconFormat(data []byte) (string, bool) {
	if len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return ".png", true
	}
	if len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF {
		return ".jpg", true
	}
	if len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")) {
		return ".webp", true
	}
	return "", false
}

// ValidateIconBytes enforces the size cap, PNG/JPEG/WebP magic bytes, and
// decodable image header dimensions.
func ValidateIconBytes(data []byte) (ext string, width, height int, err error) {
	if len(data) == 0 {
		return "", 0, 0, ErrInvalidIconData
	}
	if len(data) > MaxPluginIconBytes {
		return "", 0, 0, ErrIconTooLarge
	}
	ext, ok := DetectIconFormat(data)
	if !ok {
		return "", 0, 0, ErrInvalidIconData
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return "", 0, 0, fmt.Errorf("%w: %v", ErrInvalidIconData, err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > maxPluginIconPixels {
		return "", 0, 0, ErrInvalidIconData
	}
	return ext, cfg.Width, cfg.Height, nil
}

// LoadLocalIcon safely resolves and validates manifest.Icon inside pluginDir.
// It returns (CachedIcon{}, false, nil) when manifest.Icon is unset.
func LoadLocalIcon(pluginDir string, manifest *PluginManifest) (CachedIcon, bool, error) {
	iconPath, hasIcon, err := manifest.ResolveIconPath(pluginDir)
	if err != nil || !hasIcon {
		return CachedIcon{}, hasIcon, err
	}
	f, err := os.Open(iconPath)
	if err != nil {
		return CachedIcon{}, true, err
	}
	defer f.Close()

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

func validateIconURL(rawURL string) (string, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "", fmt.Errorf("%w: empty URL", ErrInvalidIconURL)
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidIconURL, err)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if (scheme != "https" && scheme != "http") || parsed.Host == "" {
		return "", fmt.Errorf("%w: scheme %q is not allowed", ErrInvalidIconURL, parsed.Scheme)
	}
	return rawURL, nil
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
		if valErr != nil {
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
	target := filepath.Join(dir, iconURLHash(iconURL)+ext)
	tmp := target + ".tmp." + randomHex(6)
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return ""
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return ""
	}
	return target
}

// FetchIcon returns the validated icon for iconURL, reading from disk cache
// first and otherwise downloading via c.HTTPClient (applying githubMirror when
// GitHub-hosted) with concurrent request deduplication per iconURL.
func (c *MarketplaceClient) FetchIcon(ctx context.Context, iconURL, githubMirror string) (CachedIcon, error) {
	if c == nil {
		return CachedIcon{}, errors.New("plugins: marketplace client is nil")
	}
	normURL, err := validateIconURL(iconURL)
	if err != nil {
		return CachedIcon{}, err
	}
	if cached, ok := c.ReadCachedIcon(normURL); ok {
		return cached, nil
	}

	c.iconMu.Lock()
	if c.iconInflight == nil {
		c.iconInflight = make(map[string]*iconFlight)
	}
	if flight, exists := c.iconInflight[normURL]; exists {
		c.iconMu.Unlock()
		select {
		case <-flight.done:
			return flight.icon, flight.err
		case <-ctx.Done():
			return CachedIcon{}, ctx.Err()
		}
	}
	flight := &iconFlight{done: make(chan struct{})}
	c.iconInflight[normURL] = flight
	c.iconMu.Unlock()

	fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), iconFetchTimeout)
	go func() {
		defer cancel()
		icon, fetchErr := c.downloadIcon(fetchCtx, normURL, githubMirror)
		flight.icon = icon
		flight.err = fetchErr
		close(flight.done)

		c.iconMu.Lock()
		if cur, ok := c.iconInflight[normURL]; ok && cur == flight {
			delete(c.iconInflight, normURL)
		}
		c.iconMu.Unlock()
	}()

	select {
	case <-flight.done:
		return flight.icon, flight.err
	case <-ctx.Done():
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

func (c *MarketplaceClient) downloadIcon(ctx context.Context, normURL, githubMirror string) (CachedIcon, error) {
	if cached, ok := c.ReadCachedIcon(normURL); ok {
		return cached, nil
	}
	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: iconFetchTimeout}
	}
	effectiveURL := RewriteDownloadURL(normURL, githubMirror)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, effectiveURL, nil)
	if err != nil {
		return CachedIcon{}, err
	}
	req.Header.Set("Accept", "image/png, image/webp, image/jpeg")

	resp, err := httpClient.Do(req)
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
