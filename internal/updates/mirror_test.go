package updates

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestMirrorPrefixRewriting(t *testing.T) {
	const ghAsset = "https://github.com/nativeidea-dev/nativeidea/releases/download/v0.2.0/nativeidea-darwin-arm64.tar.gz"
	const nonGH = "https://downloads.example.com/releases/nativeidea-darwin-arm64.tar.gz"

	t.Run("trailing and non-trailing slashes", func(t *testing.T) {
		for _, prefix := range []string{
			"https://gh-proxy.com",
			"https://gh-proxy.com/",
			"  https://gh-proxy.com///  ",
		} {
			got, mirrored, err := RewriteGitHubReleaseAssetURL(ghAsset, prefix)
			if err != nil {
				t.Fatalf("RewriteGitHubReleaseAssetURL(%q) error = %v", prefix, err)
			}
			want := "https://gh-proxy.com/" + ghAsset
			if !mirrored || got != want {
				t.Fatalf("prefix %q -> (%q, %v), want (%q, true)", prefix, got, mirrored, want)
			}
		}

		got, mirrored, err := RewriteGitHubReleaseAssetURL(ghAsset, "https://mirror.example/gh")
		if err != nil || !mirrored || got != "https://mirror.example/gh/"+ghAsset {
			t.Fatalf("path prefix rewrite = (%q, %v, %v)", got, mirrored, err)
		}
	})

	t.Run("mirror disabled leaves URL untouched", func(t *testing.T) {
		got, mirrored, err := RewriteGitHubReleaseAssetURL(ghAsset, "")
		if err != nil || mirrored || got != ghAsset {
			t.Fatalf("empty mirror -> (%q, %v, %v), want (%q, false, nil)", got, mirrored, err, ghAsset)
		}
	})

	t.Run("non-GitHub URLs untouched", func(t *testing.T) {
		got, mirrored, err := RewriteGitHubReleaseAssetURL(nonGH, "https://gh-proxy.com/")
		if err != nil || mirrored || got != nonGH {
			t.Fatalf("non-GitHub URL -> (%q, %v, %v), want (%q, false, nil)", got, mirrored, err, nonGH)
		}
		// GitHub non-release URLs should not be treated as release assets.
		nonAssetGH := "https://github.com/nativeidea-dev/nativeidea/issues/1"
		got, mirrored, err = RewriteGitHubReleaseAssetURL(nonAssetGH, "https://gh-proxy.com/")
		if err != nil || mirrored || got != nonAssetGH {
			t.Fatalf("non-asset GitHub URL -> (%q, %v, %v)", got, mirrored, err)
		}
	})

	t.Run("comma-separated prefixes parsed and deduplicated", func(t *testing.T) {
		prefixes, err := ParseMirrorPrefixes(" https://m1.example , https://m2.example/proxy/ , https://m1.example/ ")
		if err != nil {
			t.Fatalf("ParseMirrorPrefixes error = %v", err)
		}
		if len(prefixes) != 2 || prefixes[0] != "https://m1.example/" || prefixes[1] != "https://m2.example/proxy/" {
			t.Fatalf("prefixes = %#v", prefixes)
		}
		candidates, err := CandidateURLs(ghAsset, prefixes, false)
		if err != nil {
			t.Fatalf("CandidateURLs error = %v", err)
		}
		if len(candidates) != 3 {
			t.Fatalf("candidate count = %d, want 3 (2 mirrors + canonical)", len(candidates))
		}
		if !candidates[0].Mirrored || candidates[0].URL != "https://m1.example/"+ghAsset {
			t.Fatalf("candidate[0] = %#v", candidates[0])
		}
		if !candidates[1].Mirrored || candidates[1].URL != "https://m2.example/proxy/"+ghAsset {
			t.Fatalf("candidate[1] = %#v", candidates[1])
		}
		if candidates[2].Mirrored || candidates[2].URL != ghAsset {
			t.Fatalf("candidate[2] = %#v", candidates[2])
		}
	})

	t.Run("rejects unsafe schemes and malformed inputs", func(t *testing.T) {
		badPrefixes := []string{
			"ftp://mirror.example/",
			"file:///etc/passwd",
			"javascript:alert(1)",
			"http://insecure-remote.example/",
			"https://user:pass@mirror.example/",
			"https://mirror.example/?q=1",
			"https://mirror.example/#frag",
			"not-a-url",
			"https://mirror.example/\n",
		}
		for _, bad := range badPrefixes {
			if _, err := ParseMirrorPrefixes(bad); !errors.Is(err, ErrInvalidMirrorPrefix) {
				t.Fatalf("ParseMirrorPrefixes(%q) error = %v, want ErrInvalidMirrorPrefix", bad, err)
			}
		}

		badAssets := []string{
			"file:///tmp/asset.tar.gz",
			"ftp://github.com/o/r/releases/download/v1/a.tar.gz",
			"http://github.com/o/r/releases/download/v1/a.tar.gz",
			"https://user@github.com/o/r/releases/download/v1/a.tar.gz",
		}
		for _, bad := range badAssets {
			if _, _, err := RewriteGitHubReleaseAssetURL(bad, "https://gh-proxy.com/"); !errors.Is(err, ErrUnsafeURL) {
				t.Fatalf("RewriteGitHubReleaseAssetURL(%q) error = %v, want ErrUnsafeURL", bad, err)
			}
		}
	})

	t.Run("allows loopback HTTP for local proxies and tests", func(t *testing.T) {
		prefixes, err := ParseMirrorPrefixes("http://127.0.0.1:8080, http://localhost:9090/")
		if err != nil {
			t.Fatalf("loopback ParseMirrorPrefixes error = %v", err)
		}
		if len(prefixes) != 2 || prefixes[0] != "http://127.0.0.1:8080/" || prefixes[1] != "http://localhost:9090/" {
			t.Fatalf("loopback prefixes = %#v", prefixes)
		}
	})
}

func TestDownloaderMirrorRoutingAndFallback(t *testing.T) {
	const ghAsset = "https://github.com/nativeidea-dev/nativeidea/releases/download/v0.2.0/nativeidea-darwin-arm64.tar.gz"
	payload := bytes.Repeat([]byte("nativeidea-release-payload-"), 256)
	expectedSHA := sha256Hex(payload)

	var mirror1Hits int
	mirror1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mirror1Hits++
		if r.URL.Path != "/"+ghAsset {
			t.Errorf("mirror1 path = %q, want %q", r.URL.Path, "/"+ghAsset)
		}
		http.Error(w, "mirror unavailable", http.StatusBadGateway)
	}))
	defer mirror1.Close()

	var mirror2Path string
	mirror2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mirror2Path = r.URL.Path
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(payload)
	}))
	defer mirror2.Close()

	dest := filepath.Join(t.TempDir(), "staged", "asset.tar.gz")
	dl := NewDownloader(nil)
	res, err := dl.Download(context.Background(), DownloadRequest{
		URL:             ghAsset,
		DestPath:        dest,
		ExpectedSHA256:  expectedSHA,
		RequireChecksum: true,
		MirrorPrefixes:  []string{mirror1.URL, mirror2.URL},
		DisableFallback: true,
	})
	if err != nil {
		t.Fatalf("Download error = %v", err)
	}
	if mirror1Hits != 1 {
		t.Fatalf("mirror1Hits = %d, want 1", mirror1Hits)
	}
	if mirror2Path != "/"+ghAsset {
		t.Fatalf("mirror2Path = %q, want %q", mirror2Path, "/"+ghAsset)
	}
	if !res.UsedMirror || res.MirrorPrefix != mirror2.URL+"/" {
		t.Fatalf("res mirror info = (%v, %q), want (true, %q)", res.UsedMirror, res.MirrorPrefix, mirror2.URL+"/")
	}
	if len(res.Attempts) != 1 || res.Attempts[0].StatusCode != http.StatusBadGateway {
		t.Fatalf("res.Attempts = %#v, want 1 failed mirror1 attempt", res.Attempts)
	}
	gotBytes, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(gotBytes, payload) {
		t.Fatalf("downloaded file mismatch: err=%v len=%d", err, len(gotBytes))
	}

	// Canonical fallback when mirror fails (tested with an intercepting RoundTripper
	// so no real network call leaves localhost).
	var canonicalHits int
	mockClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.URL.String() == ghAsset {
				canonicalHits++
				return &http.Response{
					StatusCode:    http.StatusOK,
					Status:        "200 OK",
					Header:        make(http.Header),
					ContentLength: int64(len(payload)),
					Body:          io.NopCloser(bytes.NewReader(payload)),
					Request:       req,
				}, nil
			}
			return http.DefaultTransport.RoundTrip(req)
		}),
	}
	destFallback := filepath.Join(t.TempDir(), "fallback.tar.gz")
	resFallback, err := NewDownloader(mockClient).Download(context.Background(), DownloadRequest{
		URL:             ghAsset,
		DestPath:        destFallback,
		ExpectedSHA256:  expectedSHA,
		RequireChecksum: true,
		MirrorPrefixes:  []string{mirror1.URL},
	})
	if err != nil {
		t.Fatalf("canonical fallback Download error = %v", err)
	}
	if canonicalHits != 1 || resFallback.UsedMirror || resFallback.FinalURL != ghAsset {
		t.Fatalf("canonical fallback result = %#v (hits=%d)", resFallback, canonicalHits)
	}
}

func TestDownloaderProgressCancellationAndChecksum(t *testing.T) {
	t.Run("progress callbacks and verified write", func(t *testing.T) {
		payload := bytes.Repeat([]byte("0123456789abcdef"), 4096) // 64 KiB
		expectedSHA := sha256Hex(payload)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", "65536")
			for off := 0; off < len(payload); off += 8192 {
				_, _ = w.Write(payload[off : off+8192])
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
			}
		}))
		defer srv.Close()

		var events []Progress
		dest := filepath.Join(t.TempDir(), "ok.bin")
		res, err := NewDownloader(nil).Download(context.Background(), DownloadRequest{
			URL:             srv.URL + "/ok.bin",
			DestPath:        dest,
			ExpectedSHA256:  expectedSHA,
			RequireChecksum: true,
			OnProgress: func(p Progress) {
				events = append(events, p)
			},
		})
		if err != nil {
			t.Fatalf("Download error = %v", err)
		}
		if res.SHA256 != expectedSHA || res.Bytes != int64(len(payload)) {
			t.Fatalf("result = %#v", res)
		}
		if len(events) < 2 {
			t.Fatalf("expected >= 2 progress callbacks, got %d", len(events))
		}
		if events[len(events)-1].Downloaded != int64(len(payload)) || events[len(events)-1].Total != int64(len(payload)) {
			t.Fatalf("final progress = %#v", events[len(events)-1])
		}
		for i := 1; i < len(events); i++ {
			if events[i].Downloaded < events[i-1].Downloaded {
				t.Fatalf("progress moved backwards: %#v -> %#v", events[i-1], events[i])
			}
		}
	})

	t.Run("cancellation cleans up partial file", func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", "1048576")
			_, _ = w.Write(bytes.Repeat([]byte("a"), 16384))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			once.Do(func() { close(started) })
			select {
			case <-r.Context().Done():
			case <-release:
			}
		}))
		defer func() {
			close(release)
			srv.Close()
		}()

		dir := t.TempDir()
		dest := filepath.Join(dir, "cancelled.bin")
		ctx, cancel := context.WithCancel(context.Background())
		errCh := make(chan error, 1)
		go func() {
			_, err := NewDownloader(nil).Download(ctx, DownloadRequest{
				URL:             srv.URL + "/slow.bin",
				DestPath:        dest,
				ExpectedSHA256:  sha256Hex([]byte("unused")),
				RequireChecksum: true,
			})
			errCh <- err
		}()

		<-started
		cancel()
		err := <-errCh
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Download after cancel error = %v, want context.Canceled", err)
		}
		if _, statErr := os.Stat(dest); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("cancelled destination should not exist, statErr = %v", statErr)
		}
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".part") {
				t.Fatalf("leftover partial file found: %s", e.Name())
			}
		}
	})

	t.Run("tampered checksum rejected and deleted", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("tampered-payload"))
		}))
		defer srv.Close()

		dir := t.TempDir()
		dest := filepath.Join(dir, "tampered.bin")
		_, err := NewDownloader(nil).Download(context.Background(), DownloadRequest{
			URL:             srv.URL + "/tampered.bin",
			DestPath:        dest,
			ExpectedSHA256:  sha256Hex([]byte("expected-good-payload")),
			RequireChecksum: true,
		})
		if !errors.Is(err, ErrChecksumMismatch) {
			t.Fatalf("Download tampered error = %v, want ErrChecksumMismatch", err)
		}
		if _, statErr := os.Stat(dest); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("tampered destination should not exist, statErr = %v", statErr)
		}
		entries, _ := os.ReadDir(dir)
		if len(entries) != 0 {
			t.Fatalf("expected clean directory after mismatch, found %v", entries)
		}
	})

	t.Run("HTTP error reported clearly", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "not found", http.StatusNotFound)
		}))
		defer srv.Close()

		_, err := NewDownloader(nil).Download(context.Background(), DownloadRequest{
			URL:             srv.URL + "/missing.bin",
			DestPath:        filepath.Join(t.TempDir(), "missing.bin"),
			ExpectedSHA256:  sha256Hex([]byte("x")),
			RequireChecksum: true,
		})
		var dlErr *DownloadError
		if !errors.As(err, &dlErr) || len(dlErr.Attempts) != 1 || dlErr.Attempts[0].StatusCode != http.StatusNotFound {
			t.Fatalf("HTTP 404 error = %v, want DownloadError with 404", err)
		}
	})

	t.Run("missing checksum rejected before network call", func(t *testing.T) {
		called := false
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			called = true
			_, _ = w.Write([]byte("should-not-download"))
		}))
		defer srv.Close()

		_, err := NewDownloader(nil).Download(context.Background(), DownloadRequest{
			URL:             srv.URL + "/nochecksum.bin",
			DestPath:        filepath.Join(t.TempDir(), "nochecksum.bin"),
			RequireChecksum: true,
		})
		if !errors.Is(err, ErrMissingChecksum) {
			t.Fatalf("missing checksum error = %v, want ErrMissingChecksum", err)
		}
		if called {
			t.Fatal("downloader made HTTP request despite missing required checksum")
		}
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}
