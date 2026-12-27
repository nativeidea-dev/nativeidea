package workbench

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
)

type toggleFailReleaseProvider struct {
	fail  atomic.Bool
	asset toolchain.ReleaseAsset
}

func (p *toggleFailReleaseProvider) LatestRelease(_ context.Context, spec toolchain.ToolSpec) (toolchain.ReleaseInfo, error) {
	if p.fail.Load() {
		return toolchain.ReleaseInfo{}, errors.New("simulated release resolution failure")
	}
	a := p.asset
	a.BinaryName = spec.BinaryName
	return toolchain.ReleaseInfo{
		Version: a.Version,
		Asset:   &a,
	}, nil
}

func TestLanguageServersInstallClearsStaleErrorOnSelectionAndRetry(t *testing.T) {
	root := t.TempDir()
	toolsRoot := t.TempDir()

	binBytes := []byte("#!/bin/sh\necho java-debug-adapter 0.60.1\n")
	sum := sha256.Sum256(binBytes)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(binBytes)
	}))
	defer srv.Close()

	provider := &toggleFailReleaseProvider{
		asset: toolchain.ReleaseAsset{
			Version: "0.60.1",
			URL:     srv.URL + "/java-debug-adapter",
			SHA256:  hex.EncodeToString(sum[:]),
			Format:  toolchain.ArchiveRaw,
		},
	}
	provider.fail.Store(true)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		w.toolchain = toolchain.NewManager(
			toolsRoot,
			toolchain.WithHTTPClient(srv.Client()),
			toolchain.WithAllowedDownloadHosts(srv.URL),
			toolchain.WithReleaseProvider(provider),
			toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
		)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1020, 740))

	app.Post(func() { w.showSettingsPage(languageServersSettingsPage) })
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.languageServers", uiWait)
	settings.WaitFor("id:settings.languageServers.tab.debuggers", uiWait)
	settings.Press("id:settings.languageServers.tab.debuggers")
	settings.WaitFor("id:settings.languageServers.row.java-debug", uiWait)
	settings.Press("id:settings.languageServers.row.java-debug")
	settings.WaitFor("id:settings.languageServers.install", uiWait)

	// 1. Trigger a failing install -> error banner appears.
	settings.Press("id:settings.languageServers.install")
	settings.WaitFor("id:settings.languageServers.status", uiWait)
	settings.WaitUntil(uiWait, func() bool {
		return settings.Exists("id:settings.languageServers.status") &&
			strings.Contains(settings.Find("id:settings.languageServers.status").Text, "simulated release resolution failure")
	})

	// 2. Switching to another row clears the stale error banner immediately.
	settings.Press("id:settings.languageServers.row.dlv")
	settings.WaitForGone("id:settings.languageServers.status", uiWait)

	// 3. Switch back to java-debug, enable success, retry install -> installs cleanly into NativeIDEA managed dir.
	provider.fail.Store(false)
	settings.Press("id:settings.languageServers.row.java-debug")
	settings.WaitFor("id:settings.languageServers.install", uiWait)
	settings.Press("id:settings.languageServers.install")
	settings.WaitUntil(uiWait, func() bool {
		return settings.Exists("id:settings.languageServers.badge.java-debug") &&
			settings.Find("id:settings.languageServers.badge.java-debug").Text == "Installed"
	})
	if got := settings.Find("id:settings.languageServers.binaryPathValue").Text; !strings.HasPrefix(got, filepath.Join(toolsRoot, "tools", "java-debug")) {
		t.Fatalf("installed java-debug path = %q, expected under NativeIDEA managed tools dir", got)
	}

	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestLanguageServersHidesInstallForNonInstallableSDKTools(t *testing.T) {
	root := t.TempDir()
	toolsRoot := t.TempDir()

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		w.toolchain = toolchain.NewManager(
			toolsRoot,
			toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
		)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1020, 740))

	app.Post(func() { w.showSettingsPage(languageServersSettingsPage) })
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.languageServers", uiWait)

	// 1. SDK-bundled Dart Language Server must NOT render a broken Install button,
	// and MUST display an explanation that managed installation is unavailable.
	settings.Type("id:settings.languageServers.filter", "dart-language-server")
	settings.WaitFor("id:settings.languageServers.row.dart-language-server", uiWait)
	settings.Press("id:settings.languageServers.row.dart-language-server")
	settings.WaitFor("id:settings.languageServers.customPath", uiWait)
	if settings.Exists("id:settings.languageServers.install") {
		t.Fatal("SDK-bundled dart-language-server should not show managed Install button")
	}
	settings.WaitFor("id:settings.languageServers.externalOnlyHint", uiWait)

	// 2. Primary Java language server (java-analyzer) MUST render Install button
	// and MUST NOT show the external-only hint.
	settings.Clear("id:settings.languageServers.filter")
	settings.Type("id:settings.languageServers.filter", "java-analyzer")
	settings.WaitFor("id:settings.languageServers.row.java-analyzer", uiWait)
	settings.Press("id:settings.languageServers.row.java-analyzer")
	settings.WaitFor("id:settings.languageServers.install", uiWait)
	if settings.Exists("id:settings.languageServers.externalOnlyHint") {
		t.Fatal("installable java-analyzer should not show external-only hint")
	}

	// 3. Managed Eclipse JDT.LS MUST render Install button and MUST NOT show external-only hint.
	settings.Clear("id:settings.languageServers.filter")
	settings.Type("id:settings.languageServers.filter", "jdtls")
	settings.WaitFor("id:settings.languageServers.row.jdtls", uiWait)
	settings.Press("id:settings.languageServers.row.jdtls")
	settings.WaitFor("id:settings.languageServers.install", uiWait)
	if settings.Exists("id:settings.languageServers.externalOnlyHint") {
		t.Fatal("installable jdtls should not show external-only hint")
	}

	// 4. Every managed debugger entry must report CanInstall=true.
	mgr := w.toolchainManager()
	for _, entry := range managedDebuggerEntries() {
		spec := debuggerToolSpec(entry.ToolID)
		if !mgr.CanInstall(spec) {
			t.Errorf("managed debugger %q must report CanInstall=true", entry.ToolID)
		}
	}

	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestJDTLSInitOptionsReceivesManagedJavaDebugOSGiBundle(t *testing.T) {
	root := t.TempDir()
	toolsRoot := t.TempDir()

	var vsixBuf bytes.Buffer
	zw := zip.NewWriter(&vsixBuf)
	wJar, err := zw.Create("extension/server/com.microsoft.java.debug.plugin-0.53.2.jar")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = wJar.Write([]byte("PK\x03\x04osgi-bundle"))
	_ = zw.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(vsixBuf.Bytes())
	}))
	defer srv.Close()

	mgr := toolchain.NewManager(toolsRoot, toolchain.WithHTTPClient(srv.Client()), toolchain.WithAllowedDownloadHosts(srv.URL))
	javaDebugSpec, ok := toolchain.LookupSpec("java-debug")
	if !ok {
		t.Fatal("java-debug spec missing")
	}
	if _, err := mgr.Install(context.Background(), javaDebugSpec, toolchain.ReleaseAsset{
		Version: "0.60.1",
		URL:     srv.URL + "/java-debug.vsix",
		Format:  toolchain.ArchiveVSIX,
	}, nil); err != nil {
		t.Fatalf("install java-debug VSIX: %v", err)
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.toolchain = mgr
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(960, 680))

	// cachedJavaDebugBundleJAR is non-blocking on cold cache; wait cleanly for
	// the background refresh to populate jdtls InitOptions["bundles"].
	var custom lspSessionCustomization
	app.WaitUntil(uiWait, func() bool {
		custom = readOnUI(app, func() lspSessionCustomization {
			return w.lspSessionCustomizationFor(w.project.Get(), lsp.ServerSpec{ID: "jdtls"})
		})
		bundles, ok := custom.InitOptions["bundles"].([]string)
		return ok && len(bundles) == 1 && strings.HasSuffix(bundles[0], "com.microsoft.java.debug.plugin-0.53.2.jar")
	})
	bundles, ok := custom.InitOptions["bundles"].([]string)
	if !ok || len(bundles) != 1 || !strings.HasSuffix(bundles[0], "com.microsoft.java.debug.plugin-0.53.2.jar") {
		t.Fatalf("jdtls InitOptions[bundles] = %#v, want [com.microsoft.java.debug.plugin-0.53.2.jar]", custom.InitOptions["bundles"])
	}
}
