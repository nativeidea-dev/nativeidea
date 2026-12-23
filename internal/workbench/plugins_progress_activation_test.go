package workbench

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nativeext"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	"github.com/nativeidea-dev/nativeidea/internal/plugins"
)

func buildStaticWorkbenchPackage(t *testing.T, id, publisher, name, version string, padBytes int, priv ed25519.PrivateKey) ([]byte, string) {
	t.Helper()
	stage := t.TempDir()
	manifest := fmt.Sprintf(`schema_version: 1
id: %s
name: %q
publisher: %s
version: %q
min_ide_version: "0.1.0"
description: "Test marketplace package"
permissions:
  - host_service
`, id, name, publisher, version)
	if err := os.WriteFile(filepath.Join(stage, plugins.PluginManifestFileName), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if padBytes > 0 {
		if err := os.WriteFile(filepath.Join(stage, "data.bin"), bytes.Repeat([]byte("P"), padBytes), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if priv != nil {
		if _, err := pluginapi.SignDirectory(stage, id, version, "universal", publisher+"-key", priv, true); err != nil {
			t.Fatal(err)
		}
	}
	zipBytes, err := plugins.BuildPackageZIP(stage)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(zipBytes)
	return zipBytes, hex.EncodeToString(sum[:])
}

// TestSettingsPluginsInlineProgressCancelAndStatusBar verifies:
//   - Clicking Install shows an inline progress bar + Cancel button on the plugin
//     row and detail pane without disabling unrelated plugins or showing "Loading plugins…".
//   - Closing Settings keeps the download running with live progress in the bottom
//     status bar, supports clicking to reopen Settings, and supports cancelling cleanly.
//   - Re-running install and releasing the stream finishes installation and clears UI.
func TestSettingsPluginsInlineProgressCancelAndStatusBar(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless UI interaction test")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	slowBytes, slowSHA := buildStaticWorkbenchPackage(t, "acme.slow", "acme", "Slow Plugin", "1.0.0", 96<<10, priv)
	otherBytes, otherSHA := buildStaticWorkbenchPackage(t, "acme.other", "acme", "Other Plugin", "1.0.0", 0, priv)

	var (
		mu             sync.Mutex
		firstChunkSent = make(chan struct{}, 4)
		releaseCh      = make(chan struct{})
	)
	resetGate := func() {
		mu.Lock()
		releaseCh = make(chan struct{})
		mu.Unlock()
	}
	releaseGate := func() {
		mu.Lock()
		ch := releaseCh
		mu.Unlock()
		select {
		case <-ch:
		default:
			close(ch)
		}
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/slow.niplugin":
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(slowBytes)))
			flusher, _ := w.(http.Flusher)
			half := len(slowBytes) / 2
			_, _ = w.Write(slowBytes[:half])
			if flusher != nil {
				flusher.Flush()
			}
			select {
			case firstChunkSent <- struct{}{}:
			default:
			}
			mu.Lock()
			ch := releaseCh
			mu.Unlock()
			select {
			case <-ch:
				_, _ = w.Write(slowBytes[half:])
				if flusher != nil {
					flusher.Flush()
				}
			case <-r.Context().Done():
				return
			}
		case "/other.niplugin":
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(otherBytes)))
			_, _ = w.Write(otherBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	pluginRoot := t.TempDir()
	t.Cleanup(func() { _ = plugins.RemoveReadOnlyTree(pluginRoot) })
	projectRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectRoot, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	idx := &plugins.RegistryIndex{
		SchemaVersion: 1,
		Publishers: map[string]plugins.RegistryPublisher{
			"acme": {
				Name:       "Acme Studio",
				Official:   true,
				PublicKeys: []string{base64.StdEncoding.EncodeToString(pub)},
			},
		},
		Plugins: []plugins.RegistryPlugin{
			{
				ID:          "acme.slow",
				Name:        "Slow Plugin",
				Publisher:   "acme",
				Description: "Streams slowly to exercise progress UI.",
				Category:    "tools",
				Downloads:   5000,
				Versions: []plugins.RegistryPluginVersion{
					{
						Version: "1.0.0",
						Artifacts: map[string]plugins.RegistryArtifact{
							"universal": {
								URL:    srv.URL + "/slow.niplugin",
								SHA256: slowSHA,
								Size:   int64(len(slowBytes)),
							},
						},
					},
				},
			},
			{
				ID:          "acme.other",
				Name:        "Other Plugin",
				Publisher:   "acme",
				Description: "Unrelated marketplace plugin that must remain interactive.",
				Category:    "tools",
				Downloads:   1000,
				Versions: []plugins.RegistryPluginVersion{
					{
						Version: "1.0.0",
						Artifacts: map[string]plugins.RegistryArtifact{
							"universal": {
								URL:    srv.URL + "/other.niplugin",
								SHA256: otherSHA,
								Size:   int64(len(otherBytes)),
							},
						},
					},
				},
			},
		},
	}

	var wb *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		wb = w
		w.setAppearance(islandsDark)
		w.plugins.resetRoot(pluginRoot, plugins.TrustPolicy{
			PublisherKeys: map[string][]ed25519.PublicKey{"acme": {pub}},
		})
		w.plugins.manager.Marketplace().HTTPClient = srv.Client()
		w.plugins.manager.SetIndex(idx)
		w.plugins.marketplaceIndex.Set(idx)
		openTrustedFixture(t, w, projectRoot)
		return w.view()
	}, nsgotest.Size(1180, 760), welcomeTestEnvironment, nsgotest.PendingAlerts())

	s := openSettingsPage(t, app, "Plugins")
	s.WaitFor("id:settings.plugins.marketplace.item.acme.slow", uiWait)
	s.Press("id:settings.plugins.marketplace.item.acme.slow")
	s.WaitFor("id:settings.plugins.marketplace.install.acme.slow", uiWait)
	s.Press("id:settings.plugins.marketplace.install.acme.slow")
	s.WaitFor("id:settings.plugins.installConfirm.accept", uiWait)
	s.Press("id:settings.plugins.installConfirm.accept")

	<-firstChunkSent

	// Inline progress + cancel on row and detail pane.
	s.WaitFor("id:settings.plugins.marketplace.progress.acme.slow", uiWait)
	s.WaitFor("id:settings.plugins.marketplace.progress.acme.slow.bar", uiWait)
	s.WaitFor("id:settings.plugins.marketplace.cancel.acme.slow", uiWait)
	s.WaitFor("id:settings.plugins.marketplace.detailProgress.acme.slow", uiWait)
	s.WaitFor("id:settings.plugins.marketplace.detailProgress.acme.slow.bar", uiWait)
	s.WaitFor("id:settings.plugins.marketplace.detailCancel.acme.slow", uiWait)

	// Progress percentage text is visible.
	s.WaitUntil(uiWait, func() bool {
		return strings.Contains(s.Find("id:settings.plugins.marketplace.detailProgress.acme.slow.text").Text, "%")
	})

	// Unrelated plugin Install button MUST NOT be disabled, and top bar MUST NOT say "Loading plugins…".
	if s.Find("id:settings.plugins.marketplace.rowAction.acme.other").Props.Disabled {
		t.Fatal("unrelated plugin Install button was disabled while another plugin installed")
	}
	if s.Exists("id:settings.plugins.topBar >> text:Loading plugins…") {
		t.Fatal("top bar should not show 'Loading plugins…' while installing an individual plugin")
	}

	// Close Settings dialog -> bottom status bar keeps showing active background install progress!
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	app.WaitFor("id:status-bar.plugin-install", uiWait)
	app.WaitFor("id:status-bar.plugin-install.progress", uiWait)
	app.WaitUntil(uiWait, func() bool {
		txt := app.Find("id:status-bar.plugin-install.text").Text
		return strings.Contains(txt, "Slow Plugin") && strings.Contains(txt, "%")
	})

	// Clicking status bar cancel button aborts download cleanly with no partial directory.
	app.Press("id:status-bar.plugin-install.cancel")
	app.WaitForGone("id:status-bar.plugin-install", uiWait)
	if _, ok := wb.plugins.manager.Get("acme.slow"); ok {
		t.Fatal("cancelled plugin should not be installed")
	}
	if _, statErr := os.Stat(filepath.Join(pluginRoot, "acme.slow")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("cancelled install left plugin dir behind: %v", statErr)
	}

	// Reopen Settings, start install again, let it complete, and verify installation succeeds.
	resetGate()
	s = openSettingsPage(t, app, "Plugins")
	s.WaitFor("id:settings.plugins.marketplace.item.acme.slow", uiWait)
	s.Press("id:settings.plugins.marketplace.item.acme.slow")
	s.WaitFor("id:settings.plugins.marketplace.install.acme.slow", uiWait)
	s.Press("id:settings.plugins.marketplace.install.acme.slow")
	s.WaitFor("id:settings.plugins.installConfirm.accept", uiWait)
	s.Press("id:settings.plugins.installConfirm.accept")

	<-firstChunkSent
	s.WaitFor("id:settings.plugins.marketplace.progress.acme.slow", uiWait)
	releaseGate()

	app.WaitUntil(uiWait, func() bool {
		_, ok := wb.plugins.manager.Get("acme.slow")
		return ok
	})
	app.WaitForGone("id:status-bar.plugin-install", uiWait)
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

// TestPendingRemoveExcludedFromSettingsSyncAndReinstallEnabled verifies:
//   - exportSyncablePlugins excludes resident plugins in PendingRemove state.
//   - Enable/ReloadPlugin reject PendingRemove with ErrPluginPendingRemove.
//   - Reinstalling over a PendingRemove resident plugin resets Enabled=true and
//     stages PendingActivate for next restart.
func TestPendingRemoveExcludedFromSettingsSyncAndReinstallEnabled(t *testing.T) {
	if !nativeext.Supported {
		t.Skip("desktop target required")
	}
	if nsgotest.Target() != "" {
		t.Skip("headless sync & PendingRemove regression test")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	v1Bytes, _ := buildWorkbenchSignedPluginPackage(t, "acme.syncrm", "acme", "Sync Remove Plugin", "1.0.0", false, priv)

	pluginRoot := t.TempDir()
	t.Cleanup(func() { _ = plugins.RemoveReadOnlyTree(pluginRoot) })

	var wb *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		wb = w
		w.plugins.resetRoot(pluginRoot, plugins.TrustPolicy{
			PublisherKeys: map[string][]ed25519.PublicKey{"acme": {pub}},
		})
		if _, err := w.plugins.manager.InstallPackageBytes(context.Background(), v1Bytes, plugins.SourceMarketplace, false); err != nil {
			t.Fatalf("install v1: %v", err)
		}
		if err := w.plugins.manager.ActivatePlugin(context.Background(), "acme.syncrm"); err != nil {
			t.Fatalf("activate v1: %v", err)
		}
		return w.view()
	}, nsgotest.Size(1120, 740), welcomeTestEnvironment, nsgotest.PendingAlerts())

	var beforeFound bool
	app.Post(func() {
		for _, entry := range wb.exportSyncablePlugins() {
			if entry.ID == "acme.syncrm" {
				beforeFound = true
			}
		}
	})
	app.Settle()
	if !beforeFound {
		t.Fatal("expected acme.syncrm in exportSyncablePlugins before uninstall")
	}

	var (
		afterFound  bool
		enableErr   error
		reloadErr   error
		reinstalled plugins.PluginStatus
		reinstErr   error
	)
	app.Post(func() {
		if err := wb.plugins.manager.Uninstall("acme.syncrm"); err != nil {
			t.Errorf("Uninstall: %v", err)
			return
		}
		for _, entry := range wb.exportSyncablePlugins() {
			if entry.ID == "acme.syncrm" {
				afterFound = true
			}
		}
		enableErr = wb.plugins.manager.Enable(context.Background(), "acme.syncrm")
		reloadErr = wb.plugins.manager.ReloadPlugin(context.Background(), "acme.syncrm")
		reinstalled, reinstErr = wb.plugins.manager.InstallPackageBytes(context.Background(), v1Bytes, plugins.SourceMarketplace, false)
	})
	app.Settle()

	if afterFound {
		t.Fatal("exportSyncablePlugins must skip plugins in PendingRemove state")
	}
	if !errors.Is(enableErr, plugins.ErrPluginPendingRemove) {
		t.Fatalf("Enable on PendingRemove = %v, want ErrPluginPendingRemove", enableErr)
	}
	if !errors.Is(reloadErr, plugins.ErrPluginPendingRemove) {
		t.Fatalf("ReloadPlugin on PendingRemove = %v, want ErrPluginPendingRemove", reloadErr)
	}
	if reinstErr != nil {
		t.Fatalf("reinstall over PendingRemove failed: %v", reinstErr)
	}
	if reinstalled.State.PendingAction != plugins.PendingActivate || !reinstalled.State.Enabled {
		t.Fatalf("expected PendingActivate with Enabled=true after reinstall, got %+v", reinstalled.State)
	}
}

// TestConcurrentMarketplaceInstallsStatusBarAndNonInterruptingTab verifies:
//   - Concurrent installs show "Installing 2 plugins…" in the status bar without
//     the ambiguous single-job cancel button.
//   - Finishing one install while another is still active and the user is browsing
//     a different Marketplace plugin does not force-switch away from Marketplace.
func TestConcurrentMarketplaceInstallsStatusBarAndNonInterruptingTab(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless UI interaction test")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p1Bytes, p1SHA := buildStaticWorkbenchPackage(t, "acme.bg1", "acme", "Background One", "1.0.0", 32<<10, priv)
	p2Bytes, p2SHA := buildStaticWorkbenchPackage(t, "acme.bg2", "acme", "Background Two", "1.0.0", 32<<10, priv)

	p1Chunk := make(chan struct{}, 2)
	p2Chunk := make(chan struct{}, 2)
	releaseP1 := make(chan struct{})
	releaseP2 := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher, _ := w.(http.Flusher)
		switch r.URL.Path {
		case "/p1.niplugin":
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(p1Bytes)))
			half := len(p1Bytes) / 2
			_, _ = w.Write(p1Bytes[:half])
			if flusher != nil {
				flusher.Flush()
			}
			select {
			case p1Chunk <- struct{}{}:
			default:
			}
			select {
			case <-releaseP1:
				_, _ = w.Write(p1Bytes[half:])
			case <-r.Context().Done():
			}
		case "/p2.niplugin":
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(p2Bytes)))
			half := len(p2Bytes) / 2
			_, _ = w.Write(p2Bytes[:half])
			if flusher != nil {
				flusher.Flush()
			}
			select {
			case p2Chunk <- struct{}{}:
			default:
			}
			select {
			case <-releaseP2:
				_, _ = w.Write(p2Bytes[half:])
			case <-r.Context().Done():
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	idx := &plugins.RegistryIndex{
		SchemaVersion: 1,
		Publishers: map[string]plugins.RegistryPublisher{
			"acme": {
				Name:       "Acme",
				Official:   true,
				PublicKeys: []string{base64.StdEncoding.EncodeToString(pub)},
			},
		},
		Plugins: []plugins.RegistryPlugin{
			{
				ID:        "acme.bg1",
				Name:      "Background One",
				Publisher: "acme",
				Category:  "tools",
				Downloads: 200,
				Versions: []plugins.RegistryPluginVersion{
					{
						Version: "1.0.0",
						Artifacts: map[string]plugins.RegistryArtifact{
							"universal": {URL: srv.URL + "/p1.niplugin", SHA256: p1SHA, Size: int64(len(p1Bytes))},
						},
					},
				},
			},
			{
				ID:        "acme.bg2",
				Name:      "Background Two",
				Publisher: "acme",
				Category:  "tools",
				Downloads: 100,
				Versions: []plugins.RegistryPluginVersion{
					{
						Version: "1.0.0",
						Artifacts: map[string]plugins.RegistryArtifact{
							"universal": {URL: srv.URL + "/p2.niplugin", SHA256: p2SHA, Size: int64(len(p2Bytes))},
						},
					},
				},
			},
		},
	}

	pluginRoot := t.TempDir()
	t.Cleanup(func() { _ = plugins.RemoveReadOnlyTree(pluginRoot) })
	projectRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectRoot, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var wb *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		wb = w
		w.plugins.resetRoot(pluginRoot, plugins.TrustPolicy{
			PublisherKeys: map[string][]ed25519.PublicKey{"acme": {pub}},
		})
		w.plugins.manager.Marketplace().HTTPClient = srv.Client()
		w.plugins.manager.SetIndex(idx)
		w.plugins.marketplaceIndex.Set(idx)
		openTrustedFixture(t, w, projectRoot)
		return w.view()
	}, nsgotest.Size(1180, 760), welcomeTestEnvironment, nsgotest.PendingAlerts())

	s := openSettingsPage(t, app, "Plugins")
	s.WaitFor("id:settings.plugins.marketplace.item.acme.bg1", uiWait)

	// Start installing acme.bg1.
	s.Press("id:settings.plugins.marketplace.item.acme.bg1")
	s.WaitFor("id:settings.plugins.marketplace.install.acme.bg1", uiWait)
	s.Press("id:settings.plugins.marketplace.install.acme.bg1")
	s.WaitFor("id:settings.plugins.installConfirm.accept", uiWait)
	s.Press("id:settings.plugins.installConfirm.accept")
	<-p1Chunk

	// Start installing acme.bg2 while acme.bg1 is still in flight (leaving acme.bg2 selected in Marketplace).
	s.Press("id:settings.plugins.marketplace.item.acme.bg2")
	s.WaitFor("id:settings.plugins.marketplace.install.acme.bg2", uiWait)
	s.Press("id:settings.plugins.marketplace.install.acme.bg2")
	s.WaitFor("id:settings.plugins.installConfirm.accept", uiWait)
	s.Press("id:settings.plugins.installConfirm.accept")
	<-p2Chunk

	// Status bar shows multi-job summary and omits single-job cancel button.
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:status-bar.plugin-install.text") &&
			strings.Contains(app.Find("id:status-bar.plugin-install.text").Text, "Installing 2 plugins")
	})
	if app.Exists("id:status-bar.plugin-install.cancel") {
		t.Fatal("multi-job status bar must not render ambiguous single-job cancel button")
	}

	// Finish acme.bg1 while acme.bg2 is selected & still installing -> stay on Marketplace tab!
	close(releaseP1)
	app.WaitUntil(uiWait, func() bool {
		_, ok := wb.plugins.manager.Get("acme.bg1")
		return ok
	})
	// Single remaining job restores single-job cancel button in status bar, and Marketplace list stays visible.
	app.WaitFor("id:status-bar.plugin-install.cancel", uiWait)
	if !s.Exists("id:settings.plugins.marketplace.list") {
		t.Fatal("finishing one background install while viewing another plugin interrupted Marketplace tab")
	}

	// Finish acme.bg2 cleanly.
	close(releaseP2)
	app.WaitUntil(uiWait, func() bool {
		_, ok := wb.plugins.manager.Get("acme.bg2")
		return ok
	})
	app.WaitForGone("id:status-bar.plugin-install", uiWait)
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

// TestPluginHotActivationOnAlreadyOpenProjectAndEditors verifies that freshly
// installing or re-enabling a workspace-activated or language-activated plugin
// immediately activates it against already-open project roots and already-open
// editor tabs without restarting or reopening files.
func TestPluginHotActivationOnAlreadyOpenProjectAndEditors(t *testing.T) {
	if !nativeext.Supported {
		t.Skip("desktop target required")
	}
	if nsgotest.Target() != "" {
		t.Skip("headless hot-activation test")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Workspace-activated plugin (onWorkspaceContains:**/*Mapper.xml, NOT onStartup).
	wsPkg := buildPhase1SignedPluginPackage(
		t, "acme.hotws", "acme", "Hot Workspace Plugin", "1.0.0",
		"onWorkspaceContains:**/*Mapper.xml", priv,
	)
	// 2. Language-activated plugin (onLanguage:xml, NOT onStartup).
	langPkg := buildPhase1SignedPluginPackage(
		t, "acme.hotlang", "acme", "Hot Language Plugin", "1.0.0",
		"onLanguage:xml", priv,
	)

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "src/App.java", "class App {}\n")
	writeSearchFixture(t, root, "src/UserMapper.xml", "<mapper namespace=\"UserMapper\"/>\n")

	pluginRoot := t.TempDir()
	t.Cleanup(func() { _ = plugins.RemoveReadOnlyTree(pluginRoot) })

	var wb *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		wb = w
		w.plugins.resetRoot(pluginRoot, plugins.TrustPolicy{
			PublisherKeys: map[string][]ed25519.PublicKey{"acme": {pub}},
		})
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Size(1120, 740), welcomeTestEnvironment, nsgotest.PendingAlerts())

	// Open BOTH UserMapper.xml and App.java BEFORE installing any plugin,
	// leaving App.java as the active tab so UserMapper.xml is an open background tab.
	app.WaitFor("id:folder-entries >> text:src", uiWait)
	app.Post(func() {
		wb.openFile(wb.project.Get().root, filepath.FromSlash("src/UserMapper.xml"), false)
	})
	app.WaitUntil(uiWait, func() bool {
		b := wb.active.Get()
		return b != nil && filepath.ToSlash(b.path.Get()) == "src/UserMapper.xml"
	})
	app.Post(func() {
		wb.openFile(wb.project.Get().root, filepath.FromSlash("src/App.java"), false)
	})
	app.WaitUntil(uiWait, func() bool {
		b := wb.active.Get()
		return b != nil && filepath.ToSlash(b.path.Get()) == "src/App.java"
	})

	// Freshly install workspace-activated plugin AFTER project is already open -> activates automatically!
	app.Post(func() {
		if _, err := wb.plugins.manager.InstallPackageBytes(context.Background(), wsPkg, plugins.SourceMarketplace, false); err != nil {
			t.Errorf("install wsPkg: %v", err)
		}
	})
	app.WaitUntil(uiWait, func() bool {
		ps, ok := wb.plugins.manager.Get("acme.hotws")
		return ok && ps.Active && ps.Loaded
	})

	// Freshly install language-activated plugin while xml tab is open in the background -> activates automatically!
	app.Post(func() {
		if _, err := wb.plugins.manager.InstallPackageBytes(context.Background(), langPkg, plugins.SourceMarketplace, false); err != nil {
			t.Errorf("install langPkg: %v", err)
		}
	})
	app.WaitUntil(uiWait, func() bool {
		ps, ok := wb.plugins.manager.Get("acme.hotlang")
		return ok && ps.Active && ps.Loaded
	})

	// Disable and re-enable an inactive workspace plugin -> hot-activates immediately on Enable!
	reEnablePkg := buildPhase1SignedPluginPackage(
		t, "acme.reenable", "acme", "Re-Enable Plugin", "1.0.0",
		"onWorkspaceContains:**/*LaterMarker.xml", priv,
	)
	app.Post(func() {
		if _, err := wb.plugins.manager.InstallPackageBytes(context.Background(), reEnablePkg, plugins.SourceLocal, false); err != nil {
			t.Errorf("install reEnablePkg: %v", err)
			return
		}
		if err := wb.plugins.manager.Disable("acme.reenable"); err != nil {
			t.Errorf("disable reEnablePkg: %v", err)
		}
	})
	app.Settle()
	if ps, ok := wb.plugins.manager.Get("acme.reenable"); !ok || ps.Active || ps.State.Enabled {
		t.Fatalf("expected acme.reenable disabled & inactive, got ok=%v ps=%+v", ok, ps)
	}
	writeSearchFixture(t, root, "src/LaterMarker.xml", "<mapper/>\n")
	app.Post(func() {
		if err := wb.plugins.manager.Enable(context.Background(), "acme.reenable"); err != nil {
			t.Errorf("enable reEnablePkg: %v", err)
		}
	})
	app.WaitUntil(uiWait, func() bool {
		ps, ok := wb.plugins.manager.Get("acme.reenable")
		return ok && ps.State.Enabled && ps.Active && ps.Loaded
	})
}

// TestPluginPendingRestartUIHidesStaleUpdateAndTriggersRestart verifies:
//   - Upgrading a resident plugin stages PendingActivate, hides stale Update
//     buttons across Installed & Marketplace rows/details, hides the updates
//     pill, and switches primary actions to highlighted Restart IDE buttons.
//   - Clicking Restart IDE invokes the IDE restart handler.
//   - Uninstalling a resident plugin enters PendingRemove and renders Restart IDE
//     on the plugin row and detail header.
func TestPluginPendingRestartUIHidesStaleUpdateAndTriggersRestart(t *testing.T) {
	if !nativeext.Supported {
		t.Skip("desktop target required")
	}
	if nsgotest.Target() != "" {
		t.Skip("headless UI interaction test")
	}
	target := plugins.CurrentTargetName()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	v1Bytes, _ := buildWorkbenchSignedPluginPackage(t, "acme.resui", "acme", "Resident UI Plugin", "1.0.0", false, priv)
	v2Bytes, v2SHA := buildWorkbenchSignedPluginPackage(t, "acme.resui", "acme", "Resident UI Plugin", "1.2.0", false, priv)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(v2Bytes)))
		_, _ = w.Write(v2Bytes)
	}))
	defer srv.Close()

	idx := &plugins.RegistryIndex{
		SchemaVersion: 1,
		Publishers: map[string]plugins.RegistryPublisher{
			"acme": {
				Name:       "Acme Labs",
				PublicKeys: []string{base64.StdEncoding.EncodeToString(pub)},
			},
		},
		Plugins: []plugins.RegistryPlugin{
			{
				ID:          "acme.resui",
				Name:        "Resident UI Plugin",
				Publisher:   "acme",
				Description: "Resident native plugin for PendingRestart UI verification.",
				Category:    "tools",
				Versions: []plugins.RegistryPluginVersion{
					{
						Version: "1.2.0",
						Artifacts: map[string]plugins.RegistryArtifact{
							target: {
								URL:    srv.URL + "/acme.resui-1.2.0.niplugin",
								SHA256: v2SHA,
								Size:   int64(len(v2Bytes)),
							},
						},
					},
				},
			},
		},
	}

	pluginRoot := t.TempDir()
	t.Cleanup(func() { _ = plugins.RemoveReadOnlyTree(pluginRoot) })
	projectRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectRoot, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var restartCalls atomic.Int32
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		w.setAppearance(islandsLight)
		w.plugins.resetRoot(pluginRoot, plugins.TrustPolicy{
			PublisherKeys: map[string][]ed25519.PublicKey{"acme": {pub}},
		})
		w.plugins.manager.Marketplace().HTTPClient = srv.Client()
		w.restartIDE = func() { restartCalls.Add(1) }
		if _, err := w.plugins.manager.InstallPackageBytes(context.Background(), v1Bytes, plugins.SourceMarketplace, false); err != nil {
			t.Fatalf("install v1: %v", err)
		}
		// Activate so the resident library is loaded in-process.
		if err := w.plugins.manager.ActivatePlugin(context.Background(), "acme.resui"); err != nil {
			t.Fatalf("activate v1: %v", err)
		}
		w.plugins.manager.SetIndex(idx)
		w.plugins.marketplaceIndex.Set(idx)
		openTrustedFixture(t, w, projectRoot)
		return w.view()
	}, nsgotest.Size(1180, 760), welcomeTestEnvironment, nsgotest.PendingAlerts())

	s := openSettingsPage(t, app, "Plugins")
	s.WaitFor("id:settings.plugins.tab.installed.updates", uiWait)
	s.Press("id:settings.plugins.tab.installed")
	s.WaitFor("id:settings.plugins.installed.item.acme.resui", uiWait)
	s.Press("id:settings.plugins.installed.item.acme.resui")
	s.WaitFor("id:settings.plugins.installed.update.acme.resui", uiWait)
	s.WaitFor("id:settings.plugins.installed.detailUpdate.acme.resui", uiWait)

	// Trigger upgrade -> stages PendingActivate for resident plugin.
	s.Press("id:settings.plugins.installed.update.acme.resui")

	// Installed row & detail switch to Restart IDE and hide stale Update buttons + update badge.
	s.WaitFor("id:settings.plugins.installed.restart.acme.resui", uiWait)
	s.WaitFor("id:settings.plugins.installed.detailRestart.acme.resui", uiWait)
	if s.Exists("id:settings.plugins.installed.update.acme.resui") {
		t.Fatal("stale row Update button must be hidden when upgrade is pending restart")
	}
	if s.Exists("id:settings.plugins.installed.detailUpdate.acme.resui") {
		t.Fatal("stale detail Update button must be hidden when upgrade is pending restart")
	}
	if s.Exists("id:settings.plugins.tab.installed.updates") {
		t.Fatal("updates badge must be hidden once upgrade is staged for restart")
	}

	// Clicking row Restart IDE invokes restart flow.
	s.Press("id:settings.plugins.installed.restart.acme.resui")
	if restartCalls.Load() != 1 {
		t.Fatalf("restartCalls after installed row press = %d, want 1", restartCalls.Load())
	}

	// Marketplace tab row & detail also switch to Restart IDE and hide stale Update/Install button.
	s.Press("id:settings.plugins.tab.marketplace")
	s.WaitFor("id:settings.plugins.marketplace.item.acme.resui", uiWait)
	s.Press("id:settings.plugins.marketplace.item.acme.resui")
	s.WaitFor("id:settings.plugins.marketplace.restart.acme.resui", uiWait)
	s.WaitFor("id:settings.plugins.marketplace.detailRestart.acme.resui", uiWait)
	if s.Exists("id:settings.plugins.marketplace.install.acme.resui") {
		t.Fatal("stale marketplace detail Install/Update button must be hidden when pending restart")
	}
	s.Press("id:settings.plugins.marketplace.detailRestart.acme.resui")
	if restartCalls.Load() != 2 {
		t.Fatalf("restartCalls after marketplace detail press = %d, want 2", restartCalls.Load())
	}

	// Uninstall resident plugin -> PendingRemove still shows Restart IDE in Installed row & detail!
	s.Press("id:settings.plugins.tab.installed")
	s.WaitFor("id:settings.plugins.installed.item.acme.resui", uiWait)
	s.Press("id:settings.plugins.installed.item.acme.resui")
	s.Press("id:settings.plugins.installed.remove.acme.resui")
	s.WaitFor("id:settings.plugins.installed.removeConfirm.acme.resui", uiWait)
	s.Press("id:settings.plugins.installed.removeConfirm.acme.resui")
	s.WaitFor("id:settings.plugins.installed.restart.acme.resui", uiWait)
	s.WaitFor("id:settings.plugins.installed.detailRestart.acme.resui", uiWait)
	s.Press("id:settings.plugins.installed.detailRestart.acme.resui")
	if restartCalls.Load() != 3 {
		t.Fatalf("restartCalls after uninstall detail press = %d, want 3", restartCalls.Load())
	}

	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
