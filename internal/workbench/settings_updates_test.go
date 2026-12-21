package workbench

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/updater"
	"github.com/nsgo-dev/nsgo/updater/updatehttp"

	"github.com/nativeidea-dev/nativeidea/internal/updates"
)

func testSHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func testPlatformAssetName() string {
	ext := ".tar.gz"
	if runtime.GOOS == "windows" {
		ext = ".zip"
	}
	return fmt.Sprintf("nativeidea-%s-%s%s", runtime.GOOS, runtime.GOARCH, ext)
}

func TestUpdatesSettingsApplyResetCheckAndReopen(t *testing.T) {
	assetName := testPlatformAssetName()
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"tag_name": "v0.1.0",
				"name":     "NativeIDEA 0.1.0",
				"body":     "Current release",
				"assets": []map[string]any{
					{
						"name":                 assetName,
						"browser_download_url": "https://github.com/nativeidea-dev/nativeidea/releases/download/v0.1.0/" + assetName,
						"digest":               "sha256:" + testSHA256([]byte("current")),
					},
				},
			},
		})
	}))
	defer apiSrv.Close()

	stagingDir := filepath.Join(t.TempDir(), "staging")
	app := startWelcomeFixture(t, func(w *workbench) {
		w.appVersion = "0.1.0"
		w.updateSession.service = updates.NewService(updates.Config{
			CurrentVersion:  "0.1.0",
			ReleaseEndpoint: apiSrv.URL + "/releases",
			StagingDir:      stagingDir,
		})
	})

	settings := openSettingsPage(t, app, "Updates")
	if !settings.Find("id:settings.updates.autoCheck").Props.Checked || !settings.Find("id:settings.updates.showWhatsNew").Props.Checked {
		t.Fatal("updates defaults are not enabled")
	}
	if got := settings.Find("id:settings.updates.source").Props.Value.Text; got != "Automatic" {
		t.Fatalf("default update source = %q, want Automatic", got)
	}
	if got := settings.Find("id:settings.updates.channel").Props.Value.Text; got != "Stable" {
		t.Fatalf("default update channel = %q, want Stable", got)
	}
	if got := settings.Find("id:settings.updates.lastChecked").Text; got != "Never" {
		t.Fatalf("default last checked = %q, want Never", got)
	}

	settings.Press("id:settings.updates.autoCheck")
	settings.Press("id:settings.updates.source")
	settings.Press("id:settings.updates.source.options >> role:option GitHub")
	settings.Press("id:settings.updates.channel")
	if settings.Exists("id:settings.updates.channel.options >> role:option Beta") {
		t.Fatal("Beta channel should not be exposed in Updates channel dropdown")
	}
	settings.Press("id:settings.updates.channel.options >> role:option Nightly")
	settings.Press("id:settings.updates.checkNow")
	settings.WaitUntil(uiWait, func() bool {
		return settings.Exists("id:settings.updates.status") &&
			settings.Find("id:settings.updates.status").Text == "You are up to date."
	})
	if settings.Find("id:settings.updates.lastChecked").Text == "Never" {
		t.Fatal("Check Now did not update the last-checked status")
	}

	settings.Press("id:settings.reset")
	if !settings.Find("id:settings.updates.autoCheck").Props.Checked ||
		settings.Find("id:settings.updates.source").Props.Value.Text != "Automatic" ||
		settings.Find("id:settings.updates.channel").Props.Value.Text != "Stable" {
		t.Fatalf("Reset did not restore the updates draft: auto=%v source=%q channel=%q",
			settings.Find("id:settings.updates.autoCheck").Props.Checked,
			settings.Find("id:settings.updates.source").Props.Value.Text,
			settings.Find("id:settings.updates.channel").Props.Value.Text)
	}

	settings.Press("id:settings.updates.autoCheck")
	settings.Press("id:settings.updates.source")
	settings.Press("id:settings.updates.source.options >> role:option GitHub")
	settings.Press("id:settings.updates.channel")
	settings.Press("id:settings.updates.channel.options >> role:option Nightly")
	settings.Press("id:settings.apply")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsPage(t, app, "Updates")
	if settings.Find("id:settings.updates.autoCheck").Props.Checked ||
		settings.Find("id:settings.updates.source").Props.Value.Text != "GitHub" ||
		settings.Find("id:settings.updates.channel").Props.Value.Text != "Nightly" {
		t.Fatal("applied updates settings did not persist")
	}
	settings.Press("id:settings.updates.source")
	settings.Press("id:settings.updates.source.options >> role:option Automatic")
	settings.Press("id:settings.updates.channel")
	settings.Press("id:settings.updates.channel.options >> role:option Stable")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
}

func TestUpdatesEndToEndMirrorDownloadVerifyInstall(t *testing.T) {
	assetName := testPlatformAssetName()
	ghBase := "https://github.com/nativeidea-dev/nativeidea/releases/download/v0.2.0"
	assetURL := ghBase + "/" + assetName
	checksumURL := ghBase + "/checksums.txt"

	payload := []byte("nativeidea-0.2.0-verified-release-archive-bytes")
	payloadSHA := testSHA256(payload)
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
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)))
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mirrorSrv.Close()

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"tag_name":   "v0.2.0",
				"name":       "NativeIDEA 0.2.0",
				"body":       "Adds mirror-aware release downloads and SHA-256 staging.",
				"prerelease": false,
				"assets": []map[string]any{
					{"name": assetName, "browser_download_url": assetURL, "size": len(payload)},
					{"name": "checksums.txt", "browser_download_url": checksumURL},
				},
			},
		})
	}))
	defer apiSrv.Close()

	stagingDir := filepath.Join(t.TempDir(), "updates", "staging")
	app := startWelcomeFixture(t, func(w *workbench) {
		w.appVersion = "0.1.0"
		if err := w.toolDownloads.Set(toolDownloadPreferences{GitHubMirror: mirrorSrv.URL}); err != nil {
			panic(err)
		}
		w.updateSession.service = updates.NewService(updates.Config{
			CurrentVersion:        "0.1.0",
			ReleaseEndpoint:       apiSrv.URL + "/releases",
			StagingDir:            stagingDir,
			DisableMirrorFallback: true,
		})
	})

	settings := openSettingsPage(t, app, "Updates")
	settings.Press("id:settings.updates.checkNow")
	settings.WaitUntil(uiWait, func() bool {
		return settings.Exists("id:settings.updates.download") &&
			strings.Contains(settings.Find("id:settings.updates.status").Text, "0.2.0 is available")
	})

	if got := settings.Find("id:settings.updates.mirror").Text; !strings.Contains(got, mirrorSrv.URL+"/") {
		t.Fatalf("mirror indicator = %q, want prefix %q", got, mirrorSrv.URL+"/")
	}
	if got := settings.Find("id:settings.updates.notes").Text; !strings.Contains(got, "SHA-256 staging") {
		t.Fatalf("release notes = %q", got)
	}

	settings.Press("id:settings.updates.download")
	settings.WaitUntil(uiWait, func() bool {
		return settings.Exists("id:settings.updates.install") &&
			strings.Contains(settings.Find("id:settings.updates.status").Text, "verified and ready to install")
	})

	mu.Lock()
	gotPaths := append([]string(nil), mirrorPaths...)
	mu.Unlock()
	if len(gotPaths) != 2 || gotPaths[0] != "/"+checksumURL || gotPaths[1] != "/"+assetURL {
		t.Fatalf("mirror paths = %#v, want checksums.txt and asset routed through Download Mirror", gotPaths)
	}

	settings.Press("id:settings.updates.install")
	settings.WaitUntil(uiWait, func() bool {
		return strings.Contains(settings.Find("id:settings.updates.status").Text, "ready to apply on restart")
	})

	if _, err := os.Stat(filepath.Join(stagingDir, "pending-install.json")); err != nil {
		t.Fatalf("pending-install.json missing after install: %v", err)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestUpdatesCancelTamperAndRollbackUI(t *testing.T) {
	assetName := testPlatformAssetName()

	t.Run("cancel mid-download cleans up staging", func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/releases":
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{
						"tag_name": "v0.2.0",
						"body":     "Slow download test",
						"assets": []map[string]any{
							{
								"name":                 assetName,
								"browser_download_url": "https://github.com/nativeidea-dev/nativeidea/releases/download/v0.2.0/" + assetName,
								"size":                 1048576,
								"digest":               "sha256:" + testSHA256([]byte("expected")),
							},
						},
					},
				})
			default:
				w.Header().Set("Content-Length", "1048576")
				_, _ = w.Write([]byte("chunk-data-bytes"))
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				once.Do(func() { close(started) })
				select {
				case <-r.Context().Done():
				case <-release:
				}
			}
		}))
		defer func() {
			close(release)
			srv.Close()
		}()

		stagingDir := filepath.Join(t.TempDir(), "staging")
		app := startWelcomeFixture(t, func(w *workbench) {
			w.appVersion = "0.1.0"
			if err := w.toolDownloads.Set(toolDownloadPreferences{GitHubMirror: srv.URL}); err != nil {
				panic(err)
			}
			w.updateSession.service = updates.NewService(updates.Config{
				CurrentVersion:        "0.1.0",
				ReleaseEndpoint:       srv.URL + "/releases",
				StagingDir:            stagingDir,
				DisableMirrorFallback: true,
			})
		})

		settings := openSettingsPage(t, app, "Updates")
		settings.Press("id:settings.updates.checkNow")
		settings.WaitFor("id:settings.updates.download", uiWait)
		settings.Press("id:settings.updates.download")
		<-started
		settings.WaitFor("id:settings.updates.cancelDownload", uiWait)
		if !settings.Exists("id:settings.updates.progress") {
			t.Fatal("progress bar not rendered during download")
		}
		settings.Press("id:settings.updates.cancelDownload")
		settings.WaitUntil(uiWait, func() bool {
			return strings.Contains(settings.Find("id:settings.updates.status").Text, "cancelled")
		})
		if settings.Exists("id:settings.updates.install") {
			t.Fatal("Install button appeared after cancelled download")
		}
		if _, err := os.Stat(filepath.Join(stagingDir, "staged.json")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("staged.json should not exist after cancel: %v", err)
		}
		settings.Press("id:settings.cancel")
		waitSettingsWindowClosed(app)
	})

	t.Run("tampered checksum never stages or offers install", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/releases" {
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{
						"tag_name": "v0.2.0",
						"assets": []map[string]any{
							{
								"name":                 assetName,
								"browser_download_url": "https://github.com/nativeidea-dev/nativeidea/releases/download/v0.2.0/" + assetName,
								"digest":               "sha256:" + testSHA256([]byte("genuine-archive")),
							},
						},
					},
				})
				return
			}
			_, _ = w.Write([]byte("tampered-archive"))
		}))
		defer srv.Close()

		stagingDir := filepath.Join(t.TempDir(), "staging")
		app := startWelcomeFixture(t, func(w *workbench) {
			w.appVersion = "0.1.0"
			if err := w.toolDownloads.Set(toolDownloadPreferences{GitHubMirror: srv.URL}); err != nil {
				panic(err)
			}
			w.updateSession.service = updates.NewService(updates.Config{
				CurrentVersion:        "0.1.0",
				ReleaseEndpoint:       srv.URL + "/releases",
				StagingDir:            stagingDir,
				DisableMirrorFallback: true,
			})
		})

		settings := openSettingsPage(t, app, "Updates")
		settings.Press("id:settings.updates.checkNow")
		settings.WaitFor("id:settings.updates.download", uiWait)
		settings.Press("id:settings.updates.download")
		settings.WaitUntil(uiWait, func() bool {
			return strings.Contains(settings.Find("id:settings.updates.status").Text, "Verification failed")
		})
		if settings.Exists("id:settings.updates.install") {
			t.Fatal("Install button must not appear when SHA-256 verification fails")
		}
		if _, err := os.Stat(filepath.Join(stagingDir, "staged.json")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("staged.json should not exist after checksum mismatch: %v", err)
		}
		settings.Press("id:settings.cancel")
		waitSettingsWindowClosed(app)
	})

	t.Run("failed install surfaces rollback status and preserves target", func(t *testing.T) {
		payload := []byte("valid-update-0.2.0")
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/releases" {
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{
						"tag_name": "v0.2.0",
						"assets": []map[string]any{
							{
								"name":                 assetName,
								"browser_download_url": "https://github.com/nativeidea-dev/nativeidea/releases/download/v0.2.0/" + assetName,
								"digest":               "sha256:" + testSHA256(payload),
							},
						},
					},
				})
				return
			}
			_, _ = w.Write(payload)
		}))
		defer srv.Close()

		stagingDir := filepath.Join(t.TempDir(), "staging")
		targetFile := filepath.Join(t.TempDir(), "NativeIDEA.bin")
		if err := os.WriteFile(targetFile, []byte("previous-0.1.0"), 0o700); err != nil {
			t.Fatalf("seed target: %v", err)
		}

		app := startWelcomeFixture(t, func(w *workbench) {
			w.appVersion = "0.1.0"
			if err := w.toolDownloads.Set(toolDownloadPreferences{GitHubMirror: srv.URL}); err != nil {
				panic(err)
			}
			w.updateSession.service = updates.NewService(updates.Config{
				CurrentVersion:        "0.1.0",
				ReleaseEndpoint:       srv.URL + "/releases",
				StagingDir:            stagingDir,
				DisableMirrorFallback: true,
				Installer: updates.AtomicFileInstaller{
					StagingDir: stagingDir,
					TargetPath: targetFile,
					VerifyInstalled: func(ctx context.Context, path string) error {
						return errors.New("health check rejected binary")
					},
				},
			})
		})

		settings := openSettingsPage(t, app, "Updates")
		settings.Press("id:settings.updates.checkNow")
		settings.WaitFor("id:settings.updates.download", uiWait)
		settings.Press("id:settings.updates.download")
		settings.WaitFor("id:settings.updates.install", uiWait)
		settings.Press("id:settings.updates.install")
		settings.WaitUntil(uiWait, func() bool {
			return strings.Contains(settings.Find("id:settings.updates.status").Text, "rolled back to 0.1.0")
		})
		gotTarget, err := os.ReadFile(targetFile)
		if err != nil || string(gotTarget) != "previous-0.1.0" {
			t.Fatalf("target after rollback = %q (err=%v), want previous-0.1.0", string(gotTarget), err)
		}
		settings.Press("id:settings.cancel")
		waitSettingsWindowClosed(app)
	})
}

func TestNativeUpdaterCheckDownloadInstallRestart(t *testing.T) {
	payload := []byte("nativeidea-0.2.0-signed-package-bytes")
	payloadSHA := testSHA256(payload)

	var servedPaths []string
	var mu sync.Mutex
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		servedPaths = append(servedPaths, r.URL.Path)
		mu.Unlock()
		if r.URL.Path == "/releases/NativeIDEA-0.2.0-macos-arm64.zip" {
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)))
			_, _ = w.Write(payload)
			return
		}
		http.NotFound(w, r)
	}))
	defer tlsSrv.Close()

	var wb *workbench
	var installCalled int
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		wb = newWorkbench(cx)
		wb.appVersion = "0.1.0"
		wb.updateSession.nativeDownload = func(cx *core.Scope, u updater.Update, done func(error)) {
			go func() {
				dest := filepath.Join(t.TempDir(), "NativeIDEA-0.2.0-macos-arm64.zip")
				dl := updates.NewDownloader(tlsSrv.Client())
				_, err := dl.Download(context.Background(), updates.DownloadRequest{
					URL:             tlsSrv.URL + "/releases/NativeIDEA-0.2.0-macos-arm64.zip",
					DestPath:        dest,
					ExpectedSHA256:  payloadSHA,
					RequireChecksum: true,
				})
				cx.Post(func() { done(err) })
			}()
		}
		wb.updateSession.nativeInstall = func(cx *core.Scope, done func(error)) {
			installCalled++
			cx.RequestRestart()
			done(nil)
		}
		return wb.view()
	}, nsgotest.Size(1120, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS}), nsgotest.UpdaterState(core.UpdaterState{
		Managed:       updater.ManagedSelf,
		ReadsManifest: true,
	}))
	updatehttp.Use(tlsSrv.Client())
	t.Cleanup(func() { updatehttp.Use(nil) })

	downloadURL := tlsSrv.URL + "/releases/NativeIDEA-0.2.0-macos-arm64.zip"
	app.Update = func(background bool) core.UpdateCheck {
		return core.UpdateCheck{
			App:      "NativeIDEA",
			Current:  "0.1.0",
			Version:  "0.2.0",
			URL:      "https://github.com/nativeidea-dev/nativeidea/releases/tag/v0.2.0",
			Download: downloadURL,
			Sources:  []string{downloadURL},
			SHA256:   payloadSHA,
			Size:     int64(len(payload)),
			Releases: []core.UpdateRelease{{
				Version:   "0.2.0",
				Build:     "0.2.0",
				Published: time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC),
				Page:      "https://github.com/nativeidea-dev/nativeidea/releases/tag/v0.2.0",
				Notes:     []core.UpdateNotes{{Text: "- Native NSGo v0.7.0 self-update support"}},
			}},
		}
	}

	settings := openSettingsPage(t, app, "Updates")
	settings.Press("id:settings.updates.checkNow")
	settings.WaitUntil(uiWait, func() bool {
		return settings.Exists("id:settings.updates.updateAndRestart") &&
			strings.Contains(settings.Find("id:settings.updates.status").Text, "0.2.0 is available")
	})
	if got := settings.Find("id:settings.updates.notes").Text; !strings.Contains(got, "NSGo v0.7.0") {
		t.Fatalf("release notes = %q", got)
	}

	settings.Press("id:settings.updates.updateAndRestart")
	app.WaitUntil(uiWait, func() bool {
		return installCalled == 1 && app.Restarts == 1
	})
	if got := settings.Find("id:settings.updates.status").Text; !strings.Contains(got, "ready to apply on restart") {
		t.Fatalf("status after install = %q", got)
	}
	mu.Lock()
	gotPaths := append([]string(nil), servedPaths...)
	mu.Unlock()
	if len(gotPaths) != 1 || gotPaths[0] != "/releases/NativeIDEA-0.2.0-macos-arm64.zip" {
		t.Fatalf("downloaded paths = %v", gotPaths)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestNativeUpdaterStartupNotificationBalloon(t *testing.T) {
	projectDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectDir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var wb *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		wb = newWorkbench(cx)
		wb.appVersion = "0.1.0"
		return wb.view()
	}, nsgotest.Size(1120, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS}), nsgotest.UpdaterState(core.UpdaterState{
		Managed:       updater.ManagedSelf,
		ReadsManifest: true,
	}))

	// Use Restart: true to exercise NSGo's real updater.Download + updater.Install
	// + RequestRestart pipeline directly with zero test download/install hooks.
	app.Update = func(background bool) core.UpdateCheck {
		return core.UpdateCheck{
			App:     "NativeIDEA",
			Current: "0.1.0",
			Version: "0.2.1",
			URL:     "https://github.com/nativeidea-dev/nativeidea/releases/tag/v0.2.1",
			Restart: true,
		}
	}

	app.Post(func() {
		wb.openProject(projectDir)
	})
	app.WaitFor("id:project-trust.accept", uiWait)
	app.Press("id:project-trust.accept")
	app.WaitForGone("id:project-trust.dialog", uiWait)
	app.WaitFor("id:notifications.toggle", uiWait)

	app.Post(func() {
		wb.updateSession.enableStartupCheckForTest = true
		wb.updateSession.autoChecked = false
		wb.triggerAutoUpdateCheckOnStartup()
	})
	app.WaitFor("id:notifications.updates.install", uiWait)
	if len(app.UpdateChecks) == 0 || !app.UpdateChecks[len(app.UpdateChecks)-1] {
		t.Fatalf("expected background update check, got UpdateChecks=%v", app.UpdateChecks)
	}

	app.Press("id:notifications.updates.install")
	app.WaitUntil(uiWait, func() bool {
		return app.Restarts == 1
	})
}

func TestNativeUpdaterManagedPageStoreAndVerifyError(t *testing.T) {
	t.Run("page-only copy offers Open Release Page", func(t *testing.T) {
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			w := newWorkbench(cx)
			w.appVersion = "0.1.0"
			return w.view()
		}, nsgotest.Size(1120, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS}), nsgotest.UpdaterState(core.UpdaterState{
			Managed:       updater.ManagedPage,
			ReadsManifest: true,
		}))
		const releasePage = "https://github.com/nativeidea-dev/nativeidea/releases/tag/v0.2.0"
		app.Update = func(bool) core.UpdateCheck {
			return core.UpdateCheck{
				App:     "NativeIDEA",
				Current: "0.1.0",
				Version: "0.2.0",
				URL:     releasePage,
			}
		}

		settings := openSettingsPage(t, app, "Updates")
		settings.Press("id:settings.updates.checkNow")
		settings.WaitFor("id:settings.updates.openPage", uiWait)
		if settings.Exists("id:settings.updates.updateAndRestart") {
			t.Fatal("Update & Restart must not appear for page-only copy")
		}
		settings.Press("id:settings.updates.openPage")
		app.WaitUntil(uiWait, func() bool { return len(app.OpenedURLs) == 1 })
		if app.OpenedURLs[0] != releasePage {
			t.Fatalf("opened URL = %q, want %q", app.OpenedURLs[0], releasePage)
		}
		settings.Press("id:settings.cancel")
		waitSettingsWindowClosed(app)
	})

	t.Run("store-managed copy reports package manager", func(t *testing.T) {
		var wb *workbench
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			wb = newWorkbench(cx)
			wb.appVersion = "0.1.0"
			return wb.view()
		}, nsgotest.Size(1120, 760), nsgotest.Environment(core.Environment{OS: core.OSLinux}), nsgotest.UpdaterState(core.UpdaterState{
			Managed: updater.ManagedStore,
			Store:   "dpkg",
		}))
		app.Update = func(bool) core.UpdateCheck {
			return core.UpdateCheck{
				App:     "NativeIDEA",
				Current: "0.1.0",
				Managed: updater.ManagedStore,
				Store:   "dpkg",
			}
		}

		app.Post(func() { wb.showSettingsPage(updatesSettingsPage) })
		app.WaitFor("id:settings.updates.checkNow", uiWait)
		app.Press("id:settings.updates.checkNow")
		app.WaitUntil(uiWait, func() bool {
			return app.Exists("id:settings.updates.status") &&
				strings.Contains(app.Find("id:settings.updates.status").Text, "managed by dpkg")
		})
		app.Press("id:settings.cancel")
		app.WaitForGone("id:settings.updates", uiWait)
	})

	t.Run("tampered SHA-256 fails verification and never installs", func(t *testing.T) {
		tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			data := []byte("tampered-bytes")
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
			_, _ = w.Write(data)
		}))
		defer tlsSrv.Close()

		var installCalled int
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			w := newWorkbench(cx)
			w.appVersion = "0.1.0"
			w.updateSession.nativeDownload = func(cx *core.Scope, u updater.Update, done func(error)) {
				go func() {
					dest := filepath.Join(t.TempDir(), "NativeIDEA-0.2.0-macos-arm64.zip")
					dl := updates.NewDownloader(tlsSrv.Client())
					_, err := dl.Download(context.Background(), updates.DownloadRequest{
						URL:             tlsSrv.URL + "/releases/NativeIDEA-0.2.0-macos-arm64.zip",
						DestPath:        dest,
						ExpectedSHA256:  testSHA256([]byte("genuine-bytes!")),
						RequireChecksum: true,
					})
					cx.Post(func() { done(err) })
				}()
			}
			w.updateSession.nativeInstall = func(cx *core.Scope, done func(error)) {
				installCalled++
				done(nil)
			}
			return w.view()
		}, nsgotest.Size(1120, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS}), nsgotest.UpdaterState(core.UpdaterState{
			Managed:       updater.ManagedSelf,
			ReadsManifest: true,
		}))

		downloadURL := tlsSrv.URL + "/releases/NativeIDEA-0.2.0-macos-arm64.zip"
		app.Update = func(bool) core.UpdateCheck {
			return core.UpdateCheck{
				App:      "NativeIDEA",
				Current:  "0.1.0",
				Version:  "0.2.0",
				URL:      "https://github.com/nativeidea-dev/nativeidea/releases/tag/v0.2.0",
				Download: downloadURL,
				Sources:  []string{downloadURL},
				SHA256:   testSHA256([]byte("genuine-bytes!")),
				Size:     int64(len("tampered-bytes")),
			}
		}

		settings := openSettingsPage(t, app, "Updates")
		settings.Press("id:settings.updates.checkNow")
		settings.WaitFor("id:settings.updates.updateAndRestart", uiWait)
		settings.Press("id:settings.updates.updateAndRestart")
		settings.WaitUntil(uiWait, func() bool {
			return strings.Contains(settings.Find("id:settings.updates.status").Text, "Verification failed")
		})
		if installCalled != 0 || len(app.Installs) != 0 || app.Restarts != 0 {
			t.Fatalf("tampered download must not install or restart: calls=%d installs=%d restarts=%d", installCalled, len(app.Installs), app.Restarts)
		}
		settings.Press("id:settings.cancel")
		waitSettingsWindowClosed(app)
	})
}

func TestNativeUpdaterSyncsChannelAndHTTPSMirrors(t *testing.T) {
	var wb *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		wb = newWorkbench(cx)
		wb.appVersion = "0.1.0"
		return wb.view()
	}, nsgotest.Size(1120, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS}), nsgotest.UpdaterState(core.UpdaterState{
		Managed:       updater.ManagedSelf,
		ReadsManifest: true,
	}))

	var gotChannel string
	var gotMirrors []string
	app.Post(func() {
		_ = wb.updatePreferences.Set(updatePreferences{AutoCheck: true, Channel: updateChannelBeta})
		_ = wb.toolDownloads.Set(toolDownloadPreferences{GitHubMirror: "https://mirror.example.com, http://127.0.0.1:8080"})
	})
	app.WaitUntil(uiWait, func() bool {
		app.Post(func() {
			gotChannel = updater.Status(wb.cx).Channel
			gotMirrors = updater.Mirrors(wb.cx)
		})
		return gotChannel == "beta" && len(gotMirrors) == 1 && gotMirrors[0] == "https://mirror.example.com/"
	})
}
