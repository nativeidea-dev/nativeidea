package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func makeTestPNGBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 0x38, G: 0x82, B: 0xF6, A: 0xFF})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func makeTestJPEGBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 0x22, G: 0xC5, B: 0x5E, A: 0xFF})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	return buf.Bytes()
}

// minimal 1x1 lossless WebP (VP8L) image
var minimalTestWebPBytes = []byte{
	0x52, 0x49, 0x46, 0x46, 0x1a, 0x00, 0x00, 0x00,
	0x57, 0x45, 0x42, 0x50, 0x56, 0x50, 0x38, 0x4c,
	0x0d, 0x00, 0x00, 0x00, 0x2f, 0x00, 0x00, 0x00,
	0x10, 0x07, 0x10, 0x11, 0x11, 0x88, 0x88, 0xfe,
	0x07, 0x00,
}

func TestRegistryPluginIconURLJSON(t *testing.T) {
	raw := `{
		"schema_version": 1,
		"publishers": {},
		"plugins": [
			{
				"id": "nativeidea.vim",
				"name": "NativeVim",
				"publisher": "nativeidea",
				"description": "Modal editing",
				"category": "tools",
				"icon_url": "https://raw.githubusercontent.com/nativeidea-dev/nativeidea-official-plugins/main/plugins/nativevim/assets/icon.png",
				"versions": []
			},
			{
				"id": "nativeidea.noicon",
				"name": "No Icon",
				"publisher": "nativeidea",
				"description": "Plain plugin",
				"category": "tools",
				"versions": []
			}
		]
	}`
	var idx RegistryIndex
	if err := json.Unmarshal([]byte(raw), &idx); err != nil {
		t.Fatalf("unmarshal index: %v", err)
	}
	if len(idx.Plugins) != 2 {
		t.Fatalf("len(Plugins) = %d, want 2", len(idx.Plugins))
	}
	wantURL := "https://raw.githubusercontent.com/nativeidea-dev/nativeidea-official-plugins/main/plugins/nativevim/assets/icon.png"
	if idx.Plugins[0].IconURL != wantURL {
		t.Fatalf("IconURL = %q, want %q", idx.Plugins[0].IconURL, wantURL)
	}
	if idx.Plugins[1].IconURL != "" {
		t.Fatalf("second plugin IconURL = %q, want empty", idx.Plugins[1].IconURL)
	}
}

func TestPluginManifestIconValidationAndResolvePath(t *testing.T) {
	baseYAML := "schema_version: 1\nid: acme.demo\nname: Demo\npublisher: acme\nversion: 1.0.0\n"

	// Valid relative icon path parses and resolves inside plugin dir.
	pm, err := ParsePluginManifest([]byte(baseYAML + "icon: assets/icon.png\n"))
	if err != nil {
		t.Fatalf("ParsePluginManifest valid icon: %v", err)
	}
	if pm.Icon != "assets/icon.png" {
		t.Fatalf("Icon = %q, want assets/icon.png", pm.Icon)
	}
	pluginDir := t.TempDir()
	resolved, hasIcon, err := pm.ResolveIconPath(pluginDir)
	if err != nil || !hasIcon {
		t.Fatalf("ResolveIconPath = (%q, %v, %v), want valid path", resolved, hasIcon, err)
	}
	absDir, _ := filepath.Abs(pluginDir)
	wantPath := filepath.Join(absDir, "assets", "icon.png")
	if resolved != wantPath {
		t.Fatalf("ResolveIconPath = %q, want %q", resolved, wantPath)
	}

	// Empty icon returns (_, false, nil).
	pmEmpty, err := ParsePluginManifest([]byte(baseYAML))
	if err != nil {
		t.Fatalf("ParsePluginManifest without icon: %v", err)
	}
	if p, ok, err := pmEmpty.ResolveIconPath(pluginDir); err != nil || ok || p != "" {
		t.Fatalf("ResolveIconPath empty = (%q, %v, %v), want ('', false, nil)", p, ok, err)
	}

	// Traversal & absolute paths must fail both ParsePluginManifest and ResolveIconPath.
	badPaths := []string{
		"/etc/passwd",
		`\Windows\System32\icon.png`,
		`C:\evil\icon.png`,
		"../outside.png",
		"assets/../../outside.png",
		`assets\..\..\outside.png`,
		".",
		"..",
		"assets/icon\x00.png",
	}
	for _, bad := range badPaths {
		if _, err := ParsePluginManifest([]byte(baseYAML + "icon: " + bad + "\n")); err == nil {
			t.Errorf("ParsePluginManifest accepted unsafe icon path %q", bad)
		}
		badManifest := &PluginManifest{Icon: bad}
		if _, _, err := badManifest.ResolveIconPath(pluginDir); err == nil {
			t.Errorf("ResolveIconPath accepted unsafe icon path %q", bad)
		}
	}

	// Symlink escaping pluginDir must be rejected.
	if runtime.GOOS != "windows" {
		outsideDir := t.TempDir()
		outsideFile := filepath.Join(outsideDir, "secret.png")
		if err := os.WriteFile(outsideFile, makeTestPNGBytes(t, 16, 16), 0o600); err != nil {
			t.Fatal(err)
		}
		assetsDir := filepath.Join(pluginDir, "assets")
		if err := os.MkdirAll(assetsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		linkPath := filepath.Join(assetsDir, "escape.png")
		if err := os.Symlink(outsideFile, linkPath); err != nil {
			t.Fatal(err)
		}
		escManifest := &PluginManifest{Icon: "assets/escape.png"}
		if _, _, err := escManifest.ResolveIconPath(pluginDir); err == nil {
			t.Fatal("ResolveIconPath allowed symlink escaping plugin directory")
		}
	}
}

func TestLoadLocalIconValidation(t *testing.T) {
	dir := t.TempDir()
	assetsDir := filepath.Join(dir, "assets")
	if err := os.MkdirAll(assetsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Valid PNG
	pngBytes := makeTestPNGBytes(t, 32, 32)
	if err := os.WriteFile(filepath.Join(assetsDir, "ok.png"), pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	icon, ok, err := LoadLocalIcon(dir, &PluginManifest{Icon: "assets/ok.png"})
	if err != nil || !ok || icon.Ext != ".png" || icon.Width != 32 || icon.Height != 32 {
		t.Fatalf("LoadLocalIcon PNG = (%+v, %v, %v)", icon, ok, err)
	}

	// Valid WebP
	if err := os.WriteFile(filepath.Join(assetsDir, "ok.webp"), minimalTestWebPBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	webpIcon, ok, err := LoadLocalIcon(dir, &PluginManifest{Icon: "assets/ok.webp"})
	if err != nil || !ok || webpIcon.Ext != ".webp" || webpIcon.Width != 1 || webpIcon.Height != 1 {
		t.Fatalf("LoadLocalIcon WebP = (%+v, %v, %v)", webpIcon, ok, err)
	}

	// Corrupted/non-image file rejected
	if err := os.WriteFile(filepath.Join(assetsDir, "bad.png"), []byte("<html>not an image</html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadLocalIcon(dir, &PluginManifest{Icon: "assets/bad.png"}); !errors.Is(err, ErrInvalidIconData) {
		t.Fatalf("LoadLocalIcon HTML err = %v, want ErrInvalidIconData", err)
	}

	// Oversized file (> 2 MiB) rejected
	oversized := make([]byte, MaxPluginIconBytes+16)
	copy(oversized, pngBytes)
	if err := os.WriteFile(filepath.Join(assetsDir, "huge.png"), oversized, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadLocalIcon(dir, &PluginManifest{Icon: "assets/huge.png"}); !errors.Is(err, ErrIconTooLarge) {
		t.Fatalf("LoadLocalIcon oversized err = %v, want ErrIconTooLarge", err)
	}
}

func TestMarketplaceIconFetchCacheDedupAndValidation(t *testing.T) {
	pngBytes := makeTestPNGBytes(t, 48, 48)
	jpgBytes := makeTestJPEGBytes(t, 36, 36)
	oversized := make([]byte, MaxPluginIconBytes+32)
	copy(oversized, pngBytes)

	var pngHits atomic.Int32
	var dedupHits atomic.Int32
	dedupGate := make(chan struct{})
	dedupStarted := make(chan struct{}, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/icon.png":
			pngHits.Add(1)
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		case "/dedup.jpg":
			dedupHits.Add(1)
			select {
			case dedupStarted <- struct{}{}:
			default:
			}
			<-dedupGate
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(jpgBytes)
		case "/icon.webp":
			w.Header().Set("Content-Type", "image/webp")
			_, _ = w.Write(minimalTestWebPBytes)
		case "/html":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html><body>oops</body></html>"))
		case "/svg":
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`))
		case "/corrupt.png":
			// Valid PNG signature, truncated/invalid body.
			_, _ = w.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0x01})
		case "/oversized.png":
			_, _ = w.Write(oversized)
		default:
			if strings.HasPrefix(r.URL.Path, "/https://raw.githubusercontent.com/") {
				w.Header().Set("Content-Type", "image/png")
				_, _ = w.Write(pngBytes)
				return
			}
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cacheDir := t.TempDir()
	client := NewMarketplaceClient(cacheDir, srv.Client())

	// 1. Fetch PNG, cache to <CacheDir>/icons/<hash>.png, second fetch hits disk only.
	icon1, err := client.FetchIcon(context.Background(), srv.URL+"/icon.png", "")
	if err != nil {
		t.Fatalf("FetchIcon PNG: %v", err)
	}
	if icon1.Ext != ".png" || icon1.Width != 48 || icon1.Height != 48 {
		t.Fatalf("unexpected PNG icon metadata: %+v", icon1)
	}
	wantCachePath := client.IconCachePath(srv.URL+"/icon.png", ".png")
	if icon1.Path != wantCachePath {
		t.Fatalf("icon cache path = %q, want %q", icon1.Path, wantCachePath)
	}
	if _, err := os.Stat(wantCachePath); err != nil {
		t.Fatalf("cache file missing at %q: %v", wantCachePath, err)
	}
	icon2, err := client.FetchIcon(context.Background(), srv.URL+"/icon.png", "")
	if err != nil || !bytes.Equal(icon2.Data, pngBytes) {
		t.Fatalf("second FetchIcon failed: err=%v len=%d", err, len(icon2.Data))
	}
	if pngHits.Load() != 1 {
		t.Fatalf("PNG HTTP hits = %d, want 1 (cached on disk)", pngHits.Load())
	}

	// 2. Concurrent requests for the same URL deduplicate to 1 HTTP request.
	const callers = 6
	var wg sync.WaitGroup
	errs := make(chan error, callers)
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, fetchErr := client.FetchIcon(context.Background(), srv.URL+"/dedup.jpg", "")
			if fetchErr != nil {
				errs <- fetchErr
				return
			}
			if got.Ext != ".jpg" || got.Width != 36 || got.Height != 36 {
				errs <- errors.New("unexpected jpeg dimensions")
			}
		}()
	}
	<-dedupStarted
	close(dedupGate)
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatalf("concurrent FetchIcon error: %v", e)
	}
	if dedupHits.Load() != 1 {
		t.Fatalf("concurrent dedup HTTP hits = %d, want 1", dedupHits.Load())
	}

	// 3. WebP supported.
	webpIcon, err := client.FetchIcon(context.Background(), srv.URL+"/icon.webp", "")
	if err != nil || webpIcon.Ext != ".webp" || webpIcon.Width != 1 || webpIcon.Height != 1 {
		t.Fatalf("FetchIcon WebP = (%+v, %v)", webpIcon, err)
	}

	// 4. GitHub mirror prefix applied to raw.githubusercontent.com icon URLs.
	ghIconURL := "https://raw.githubusercontent.com/nativeidea-dev/nativeidea-official-plugins/main/plugins/nativevim/assets/icon.png"
	ghIcon, err := client.FetchIcon(context.Background(), ghIconURL, srv.URL+"/")
	if err != nil || ghIcon.Ext != ".png" || ghIcon.Width != 48 {
		t.Fatalf("FetchIcon via GitHub mirror = (%+v, %v)", ghIcon, err)
	}

	// 5. Invalid URL schemes rejected.
	for _, badURL := range []string{"", "file:///etc/passwd", "javascript:alert(1)", "data:image/png;base64,AAAA", "ftp://example.com/icon.png"} {
		if _, err := client.FetchIcon(context.Background(), badURL, ""); !errors.Is(err, ErrInvalidIconURL) {
			t.Errorf("FetchIcon(%q) err = %v, want ErrInvalidIconURL", badURL, err)
		}
	}

	// 6. Invalid payloads (HTML, SVG, corrupt PNG) and oversized (> 2 MiB) rejected without caching.
	for _, tc := range []struct {
		path    string
		wantErr error
	}{
		{"/html", ErrInvalidIconData},
		{"/svg", ErrInvalidIconData},
		{"/corrupt.png", ErrInvalidIconData},
		{"/oversized.png", ErrIconTooLarge},
	} {
		url := srv.URL + tc.path
		if _, err := client.FetchIcon(context.Background(), url, ""); !errors.Is(err, tc.wantErr) {
			t.Errorf("FetchIcon(%s) err = %v, want %v", tc.path, err, tc.wantErr)
		}
		if _, cached := client.ReadCachedIcon(url); cached {
			t.Errorf("invalid icon %s must not be written to cache", tc.path)
		}
	}
}
