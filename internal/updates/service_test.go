package updates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestReleaseDiscoveryAndChannelFiltering(t *testing.T) {
	releasesJSON := `[
		{
			"tag_name": "v0.4.0-draft.1",
			"name": "Draft release",
			"draft": true,
			"prerelease": true,
			"body": "Draft notes",
			"assets": [
				{"name": "nativeidea-darwin-arm64.tar.gz", "browser_download_url": "https://github.com/nativeidea-dev/nativeidea/releases/download/v0.4.0-draft.1/nativeidea-darwin-arm64.tar.gz"}
			]
		},
		{
			"tag_name": "v0.3.0-nightly.20261208",
			"name": "Nightly build",
			"prerelease": true,
			"body": "Nightly fixes",
			"assets": [
				{"name": "nativeidea-darwin-arm64.tar.gz", "browser_download_url": "https://github.com/nativeidea-dev/nativeidea/releases/download/v0.3.0-nightly.20261208/nativeidea-darwin-arm64.tar.gz"},
				{"name": "checksums.txt", "browser_download_url": "https://github.com/nativeidea-dev/nativeidea/releases/download/v0.3.0-nightly.20261208/checksums.txt"}
			]
		},
		{
			"tag_name": "v0.2.1-beta.2",
			"name": "Beta 2",
			"prerelease": true,
			"body": "Beta improvements",
			"assets": [
				{"name": "nativeidea-darwin-arm64.tar.gz", "browser_download_url": "https://github.com/nativeidea-dev/nativeidea/releases/download/v0.2.1-beta.2/nativeidea-darwin-arm64.tar.gz"},
				{"name": "checksums.txt", "browser_download_url": "https://github.com/nativeidea-dev/nativeidea/releases/download/v0.2.1-beta.2/checksums.txt"}
			]
		},
		{
			"tag_name": "v0.2.0",
			"name": "NativeIDEA 0.2.0",
			"prerelease": false,
			"body": "Stable release notes",
			"assets": [
				{"name": "nativeidea-linux-amd64.tar.gz", "browser_download_url": "https://github.com/nativeidea-dev/nativeidea/releases/download/v0.2.0/nativeidea-linux-amd64.tar.gz"},
				{"name": "nativeidea-darwin-arm64.tar.gz", "browser_download_url": "https://github.com/nativeidea-dev/nativeidea/releases/download/v0.2.0/nativeidea-darwin-arm64.tar.gz"},
				{"name": "nativeidea-windows-amd64.zip", "browser_download_url": "https://github.com/nativeidea-dev/nativeidea/releases/download/v0.2.0/nativeidea-windows-amd64.zip"},
				{"name": "checksums.txt", "browser_download_url": "https://github.com/nativeidea-dev/nativeidea/releases/download/v0.2.0/checksums.txt"}
			]
		}
	]`

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(releasesJSON))
		case "/malformed":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{invalid json`))
		case "/error":
			http.Error(w, "upstream failure", http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	defer apiSrv.Close()

	svc := NewService(Config{
		CurrentVersion:  "0.1.0",
		ReleaseEndpoint: apiSrv.URL + "/releases",
		StagingDir:      filepath.Join(t.TempDir(), "staging"),
		GOOS:            "darwin",
		GOARCH:          "arm64",
	})

	// Stable channel ignores beta, nightly, and draft.
	res, err := svc.Check(context.Background(), CheckOptions{Channel: ChannelStable})
	if err != nil {
		t.Fatalf("stable Check error = %v", err)
	}
	if res.Status != StatusUpdateAvailable || res.Latest == nil || res.Latest.Version != "0.2.0" {
		t.Fatalf("stable Check = %#v, want 0.2.0 available", res)
	}
	if res.Latest.Asset.Name != "nativeidea-darwin-arm64.tar.gz" {
		t.Fatalf("selected asset = %q", res.Latest.Asset.Name)
	}
	if !strings.HasSuffix(res.Latest.ChecksumAssetURL, "/checksums.txt") {
		t.Fatalf("ChecksumAssetURL = %q", res.Latest.ChecksumAssetURL)
	}

	// Beta channel sees 0.2.1-beta.2 (ignores nightly and draft).
	resBeta, err := svc.Check(context.Background(), CheckOptions{Channel: ChannelBeta})
	if err != nil {
		t.Fatalf("beta Check error = %v", err)
	}
	if resBeta.Status != StatusUpdateAvailable || resBeta.Latest == nil || resBeta.Latest.Version != "0.2.1-beta.2" {
		t.Fatalf("beta Check = %#v, want 0.2.1-beta.2", resBeta)
	}

	// Nightly channel sees 0.3.0-nightly.20261208 (ignores draft).
	resNightly, err := svc.Check(context.Background(), CheckOptions{Channel: ChannelNightly})
	if err != nil {
		t.Fatalf("nightly Check error = %v", err)
	}
	if resNightly.Status != StatusUpdateAvailable || resNightly.Latest == nil || resNightly.Latest.Version != "0.3.0-nightly.20261208" {
		t.Fatalf("nightly Check = %#v, want 0.3.0-nightly.20261208", resNightly)
	}

	// Already up to date on 0.2.0.
	svcUpToDate := NewService(Config{
		CurrentVersion:  "0.2.0",
		ReleaseEndpoint: apiSrv.URL + "/releases",
		GOOS:            "darwin",
		GOARCH:          "arm64",
	})
	resCurrent, err := svcUpToDate.Check(context.Background(), CheckOptions{Channel: ChannelStable})
	if err != nil {
		t.Fatalf("up-to-date Check error = %v", err)
	}
	if resCurrent.Status != StatusUpToDate {
		t.Fatalf("expected StatusUpToDate, got %s", resCurrent.Status)
	}

	// Malformed JSON error.
	svcBad := NewService(Config{CurrentVersion: "0.1.0", ReleaseEndpoint: apiSrv.URL + "/malformed"})
	if _, err := svcBad.Check(context.Background(), CheckOptions{Channel: ChannelStable}); err == nil {
		t.Fatal("expected error for malformed JSON")
	}

	// HTTP 500 error.
	svcErr := NewService(Config{CurrentVersion: "0.1.0", ReleaseEndpoint: apiSrv.URL + "/error"})
	if _, err := svcErr.Check(context.Background(), CheckOptions{Channel: ChannelStable}); err == nil {
		t.Fatal("expected error for HTTP 500")
	}
}

func TestUpdateEndToEndWithMirrorStagingAndRollback(t *testing.T) {
	assetName := "nativeidea-darwin-arm64.tar.gz"
	ghBase := "https://github.com/nativeidea-dev/nativeidea/releases/download/v0.2.0"
	assetURL := ghBase + "/" + assetName
	checksumURL := ghBase + "/checksums.txt"

	payload := []byte("verified-nativeidea-0.2.0-release-archive")
	payloadSHA := sha256Hex(payload)
	checksumsTxt := fmt.Sprintf("%s  %s\n", payloadSHA, assetName)

	var mu sync.Mutex
	var mirrorPaths []string
	mirrorSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		mirrorPaths = append(mirrorPaths, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/" + checksumURL:
			_, _ = w.Write([]byte(checksumsTxt))
		case "/" + assetURL:
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mirrorSrv.Close()

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		manifest := map[string]any{
			"releases": []map[string]any{
				{
					"version": "0.2.0",
					"channel": "stable",
					"name":    "NativeIDEA 0.2.0",
					"notes":   "Adds mirror-aware updates and SHA-256 staging.",
					"assets": []map[string]any{
						{"name": assetName, "download_url": assetURL, "size": len(payload)},
						{"name": "checksums.txt", "download_url": checksumURL},
					},
				},
			},
		}
		_ = json.NewEncoder(w).Encode(manifest)
	}))
	defer apiSrv.Close()

	stagingDir := filepath.Join(t.TempDir(), "updates", "staging")
	mirrorPrefixes, err := ParseMirrorPrefixes(mirrorSrv.URL)
	if err != nil {
		t.Fatalf("ParseMirrorPrefixes error = %v", err)
	}

	svc := NewService(Config{
		CurrentVersion:        "0.1.0",
		ReleaseEndpoint:       apiSrv.URL + "/manifest.json",
		StagingDir:            stagingDir,
		GOOS:                  "darwin",
		GOARCH:                "arm64",
		DisableMirrorFallback: true,
	})

	checkRes, err := svc.Check(context.Background(), CheckOptions{
		Channel:        ChannelStable,
		MirrorPrefixes: mirrorPrefixes,
	})
	if err != nil {
		t.Fatalf("Check error = %v", err)
	}
	if checkRes.Status != StatusUpdateAvailable || checkRes.Latest == nil {
		t.Fatalf("Check result = %#v", checkRes)
	}
	if checkRes.MirrorPrefix != mirrorSrv.URL+"/" {
		t.Fatalf("Check MirrorPrefix = %q, want %q", checkRes.MirrorPrefix, mirrorSrv.URL+"/")
	}

	var sawMirroredProgress bool
	staged, err := svc.Download(context.Background(), *checkRes.Latest, DownloadOptions{
		MirrorPrefixes: mirrorPrefixes,
		OnProgress: func(p Progress) {
			if p.Mirrored && p.MirrorPrefix == mirrorSrv.URL+"/" {
				sawMirroredProgress = true
			}
		},
	})
	if err != nil {
		t.Fatalf("Download error = %v", err)
	}
	if !sawMirroredProgress {
		t.Fatal("expected mirrored progress callback")
	}
	if staged.Version != "0.2.0" || staged.PreviousVersion != "0.1.0" || staged.SHA256 != payloadSHA {
		t.Fatalf("staged = %#v", staged)
	}
	if staged.MirrorPrefix != mirrorSrv.URL+"/" {
		t.Fatalf("staged.MirrorPrefix = %q", staged.MirrorPrefix)
	}

	// Verify BOTH checksums.txt and asset were routed through the Download Mirror prefix.
	mu.Lock()
	gotPaths := append([]string(nil), mirrorPaths...)
	mu.Unlock()
	if len(gotPaths) != 2 || gotPaths[0] != "/"+checksumURL || gotPaths[1] != "/"+assetURL {
		t.Fatalf("mirror paths = %#v, want checksums.txt then asset URL", gotPaths)
	}

	// Verify owner-only permissions (0700) on staging directory and LoadStaged roundtrip.
	info, err := os.Stat(stagingDir)
	if err != nil {
		t.Fatalf("stat stagingDir: %v", err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("stagingDir mode = %o, want 0700", info.Mode().Perm())
	}
	loaded, err := svc.LoadStaged()
	if err != nil || loaded == nil || loaded.SHA256 != payloadSHA {
		t.Fatalf("LoadStaged = (%#v, %v)", loaded, err)
	}

	// Default StagedHandoffInstaller writes pending-install.json safely.
	handoffRes, err := svc.Install(context.Background(), *loaded)
	if err != nil {
		t.Fatalf("default Install error = %v", err)
	}
	if !handoffRes.RequiresRestart || handoffRes.InstalledVersion != "0.2.0" {
		t.Fatalf("handoffRes = %#v", handoffRes)
	}
	if _, err := os.Stat(filepath.Join(stagingDir, pendingInstallFile)); err != nil {
		t.Fatalf("pending-install.json missing: %v", err)
	}

	// AtomicFileInstaller: rollback when VerifyInstalled fails!
	targetFile := filepath.Join(t.TempDir(), "NativeIDEA.bin")
	if err := os.WriteFile(targetFile, []byte("old-version-0.1.0"), 0o700); err != nil {
		t.Fatalf("seed target: %v", err)
	}
	failingInstaller := AtomicFileInstaller{
		StagingDir: stagingDir,
		TargetPath: targetFile,
		VerifyInstalled: func(ctx context.Context, path string) error {
			return errors.New("simulated post-install health check failure")
		},
	}
	rbRes, err := failingInstaller.Install(context.Background(), *loaded)
	if err == nil {
		t.Fatal("expected failing post-install verification to return error")
	}
	if !rbRes.RolledBack {
		t.Fatalf("expected RolledBack=true, got %#v", rbRes)
	}
	restored, err := os.ReadFile(targetFile)
	if err != nil || string(restored) != "old-version-0.1.0" {
		t.Fatalf("target after rollback = %q (err=%v), want old-version-0.1.0", string(restored), err)
	}

	// AtomicFileInstaller: succeeds when verification passes.
	okInstaller := AtomicFileInstaller{
		StagingDir: stagingDir,
		TargetPath: targetFile,
		VerifyInstalled: func(ctx context.Context, path string) error {
			data, err := os.ReadFile(path)
			if err != nil || string(data) != string(payload) {
				return errors.New("unexpected installed bytes")
			}
			return nil
		},
	}
	okRes, err := okInstaller.Install(context.Background(), *loaded)
	if err != nil {
		t.Fatalf("AtomicFileInstaller success case error = %v", err)
	}
	if okRes.RolledBack || okRes.InstalledVersion != "0.2.0" {
		t.Fatalf("okRes = %#v", okRes)
	}
	updated, err := os.ReadFile(targetFile)
	if err != nil || string(updated) != string(payload) {
		t.Fatalf("installed target = %q, want %q", string(updated), string(payload))
	}
}

func TestUpdateTamperedChecksumAndPostStageTamperRejected(t *testing.T) {
	assetName := "nativeidea-darwin-arm64.tar.gz"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/tampered.tar.gz":
			_, _ = w.Write([]byte("corrupted-bytes"))
		case "/good.tar.gz":
			_, _ = w.Write([]byte("good-bytes"))
		}
	}))
	defer srv.Close()

	stagingDir := filepath.Join(t.TempDir(), "staging")
	svc := NewService(Config{CurrentVersion: "0.1.0", StagingDir: stagingDir, GOOS: "darwin", GOARCH: "arm64"})

	// 1. Tampered payload rejected before staging.
	_, err := svc.Download(context.Background(), Release{
		Version:        "0.2.0",
		Channel:        ChannelStable,
		Asset:          ReleaseAsset{Name: assetName, DownloadURL: srv.URL + "/tampered.tar.gz"},
		ExpectedSHA256: sha256Hex([]byte("expected-good-bytes")),
	}, DownloadOptions{})
	if !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("tampered Download error = %v, want ErrChecksumMismatch", err)
	}
	loaded, err := svc.LoadStaged()
	if err != nil || loaded != nil {
		t.Fatalf("expected no staged update after tamper, got (%#v, %v)", loaded, err)
	}

	// 2. Post-stage tamper caught before Install.
	staged, err := svc.Download(context.Background(), Release{
		Version:        "0.2.0",
		Channel:        ChannelStable,
		Asset:          ReleaseAsset{Name: assetName, DownloadURL: srv.URL + "/good.tar.gz"},
		ExpectedSHA256: sha256Hex([]byte("good-bytes")),
	}, DownloadOptions{})
	if err != nil {
		t.Fatalf("good Download error = %v", err)
	}
	if err := os.WriteFile(staged.StagedPath, []byte("evil-tampered-after-stage"), 0o600); err != nil {
		t.Fatalf("tamper staged file: %v", err)
	}
	if _, err := svc.Install(context.Background(), staged); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("Install of post-stage tampered file error = %v, want ErrChecksumMismatch", err)
	}
}

func TestUpdateDownloadCancelCleansUp(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1048576")
		_, _ = w.Write([]byte("partial-chunk"))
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

	stagingDir := filepath.Join(t.TempDir(), "staging")
	svc := NewService(Config{CurrentVersion: "0.1.0", StagingDir: stagingDir, GOOS: "darwin", GOARCH: "arm64"})
	ctx, cancel := context.WithCancel(context.Background())

	errCh := make(chan error, 1)
	go func() {
		_, err := svc.Download(ctx, Release{
			Version:        "0.2.0",
			Channel:        ChannelStable,
			Asset:          ReleaseAsset{Name: "nativeidea-darwin-arm64.tar.gz", DownloadURL: srv.URL + "/slow.tar.gz"},
			ExpectedSHA256: sha256Hex([]byte("expected")),
		}, DownloadOptions{})
		errCh <- err
	}()

	<-started
	cancel()
	if err := <-errCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled Service.Download error = %v, want context.Canceled", err)
	}
	loaded, err := svc.LoadStaged()
	if err != nil || loaded != nil {
		t.Fatalf("expected no staged metadata after cancel, got (%#v, %v)", loaded, err)
	}
}
