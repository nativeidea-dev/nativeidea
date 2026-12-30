package workbench

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func hasMissingLSPPromptNotification(tree *projectTree) bool {
	if tree == nil || tree.notifications == nil {
		return false
	}
	for _, n := range tree.notifications.items.GetUntracked() {
		for _, a := range n.actions {
			if a.testID == "lsp.missing.install" {
				return true
			}
		}
		if strings.Contains(n.title, "is not installed") {
			return true
		}
	}
	return false
}

func countAutoInstallFailedNotifications(tree *projectTree, serverName string) int {
	if tree == nil || tree.notifications == nil {
		return 0
	}
	count := 0
	for _, n := range tree.notifications.items.GetUntracked() {
		if strings.Contains(n.title, "Could not install "+serverName) {
			count++
		}
	}
	return count
}

func countActiveAutoInstallFailedBalloons(tree *projectTree, serverName string) int {
	if tree == nil || tree.notifications == nil {
		return 0
	}
	count := 0
	for _, n := range tree.notifications.items.GetUntracked() {
		if n.balloon && strings.Contains(n.title, "Could not install "+serverName) {
			count++
		}
	}
	return count
}

// TestPreferencesLSPAutoInstallUpgradeDefaultAndOptOut verifies that:
//  1. Brand-new preferences default AutoInstall to true.
//  2. Upgrading from legacy v0.1.5/v0.1.6 JSON lacking the "autoInstall" key
//     preserves AutoInstall == true instead of zero-defaulting to false.
//  3. Explicit opt-out ("autoInstall": false) persists and toggles cleanly in
//     Language Servers Settings without breaking equality/dirty tracking.
func TestPreferencesLSPAutoInstallUpgradeDefaultAndOptOut(t *testing.T) {
	// 1. Direct JSON migration check for legacy v0.1.5 persisted preferences.
	legacyJSON := `{"overrides":{"ruff":{"disabled":false}},"ignoredMissing":{"marksman":true}}`
	var upgraded languageServersGlobalPreferences
	if err := json.Unmarshal([]byte(legacyJSON), &upgraded); err != nil {
		t.Fatalf("unmarshal legacy preferences: %v", err)
	}
	if !upgraded.autoInstallEnabled() {
		t.Fatalf("legacy preferences without autoInstall key defaulted to false, want true")
	}
	if upgraded.AutoInstall != nil {
		t.Fatalf("upgraded AutoInstall pointer = %v, want nil (canonical default true)", *upgraded.AutoInstall)
	}

	// Explicit true normalizes equal to default nil.
	explicitTrueJSON := `{"autoInstall":true}`
	var explicitTrue languageServersGlobalPreferences
	if err := json.Unmarshal([]byte(explicitTrueJSON), &explicitTrue); err != nil {
		t.Fatalf("unmarshal explicit true preferences: %v", err)
	}
	if !explicitTrue.autoInstallEnabled() {
		t.Fatal("explicit autoInstall=true returned false")
	}
	if !equalLSPGlobalPreferences(languageServersGlobalPreferences{}, explicitTrue) {
		t.Fatal("default nil and explicit autoInstall=true should compare equal")
	}

	// Explicit false survives marshal -> unmarshal round-trip.
	var optOut languageServersGlobalPreferences
	optOut.setAutoInstall(false)
	rawOptOut, err := json.Marshal(optOut)
	if err != nil {
		t.Fatalf("marshal opt-out preferences: %v", err)
	}
	if !strings.Contains(string(rawOptOut), `"autoInstall":false`) {
		t.Fatalf("marshaled opt-out JSON = %s, want autoInstall:false", string(rawOptOut))
	}
	var decodedOptOut languageServersGlobalPreferences
	if err := json.Unmarshal(rawOptOut, &decodedOptOut); err != nil {
		t.Fatalf("unmarshal opt-out preferences: %v", err)
	}
	if decodedOptOut.autoInstallEnabled() {
		t.Fatal("decoded explicit autoInstall=false returned true")
	}

	// 2. End-to-end persisted storage upgrade + Settings checkbox toggle.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "app.py", "x = 1\n")
	mgr, _, _ := newAutoSyncFixture(t, nil, nil, 24*time.Hour)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		// Seed legacy v0.1.5 storage payload lacking "autoInstall".
		if err := cx.Storage().SetItem("languages.lsp.v1", legacyJSON); err != nil {
			t.Fatalf("seed legacy storage: %v", err)
		}
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.toolchain = mgr
		w.autoToolSyncForTest = true
		w.settingsPage = languageServersSettingsPage
		w.setProjectTrust(root, true, false)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 740))

	if !readOnUI(app, func() bool { return w.lspAutoInstallEnabled() }) {
		t.Fatal("workbench loaded from legacy v0.1.5 storage had lspAutoInstallEnabled=false, want true")
	}

	app.Key("mod+,")
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.languageServers.autoInstall", uiWait)
	if !settings.Find("id:settings.languageServers.autoInstall").Props.Checked {
		t.Fatal("autoInstall checkbox should be checked by default for upgraded users")
	}

	// Toggle off -> Apply -> verify persisted false.
	settings.Press("id:settings.languageServers.autoInstall")
	settings.Press("id:settings.apply")
	if readOnUI(app, func() bool { return w.lspAutoInstallEnabled() }) {
		t.Fatal("disabling autoInstall in Settings did not disable lspAutoInstallEnabled")
	}

	// Toggle back on -> Apply -> verify persisted true.
	settings.Press("id:settings.languageServers.autoInstall")
	settings.Press("id:settings.apply")
	if !readOnUI(app, func() bool { return w.lspAutoInstallEnabled() }) {
		t.Fatal("re-enabling autoInstall in Settings did not re-enable lspAutoInstallEnabled")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

// TestAutoSyncSuppressesMissingLSPBalloonWhilePendingAndInstalling verifies that:
//  1. Opening a trusted project + opening a file with a missing auto-installable LSP
//     NEVER pops up the manual "not installed / Install" prompt balloon (neither
//     before the sync debounce fires nor while actively downloading).
//  2. The status bar shows background "Installing…" progress while downloading.
//  3. Once background auto-install finishes, the LSP binary is installed and started
//     automatically without any manual prompt ever appearing.
//  4. Opening a project in Restricted Mode with an open file and then granting Trust
//     also auto-installs without showing the manual Install prompt balloon.
func TestAutoSyncSuppressesMissingLSPBalloonWhilePendingAndInstalling(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "pyproject.toml", "[project]\nname = \"demo\"\n")
	writeSearchFixture(t, root, "app.py", "def greet():\n    return 'hi'\n")

	var payload []byte
	if runtime.GOOS == "windows" {
		payload = []byte("@echo off\r\nexit /b 0\r\n")
	} else {
		payload = []byte("#!/bin/sh\nexec sleep 60\n")
	}
	sum := sha256.Sum256(payload)
	shaHex := hex.EncodeToString(sum[:])

	downloadStarted := make(chan struct{}, 4)
	releaseDownload := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseDownload) }) }
	t.Cleanup(release)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "basedpyright") {
			select {
			case downloadStarted <- struct{}{}:
			default:
			}
			<-releaseDownload
		}
		_, _ = w.Write(payload)
	}))
	t.Cleanup(srv.Close)

	provider := &autoSyncMockProvider{
		releases:      make(map[string]autoSyncMockRelease),
		defaultVer:    "1.0.0",
		defaultBody:   payload,
		defaultSHA:    shaHex,
		baseURL:       srv.URL,
		checkCalls:    make(map[string]int),
		downloadCalls: make(map[string]int),
	}
	mgr := toolchain.NewManager(t.TempDir(),
		toolchain.WithHTTPClient(srv.Client()),
		toolchain.WithReleaseProvider(provider),
		toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
		toolchain.WithCheckInterval(24*time.Hour),
	)

	app, w, reports := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
		// Use a deliberate debounce window so we deterministically verify
		// zero manual prompt BEFORE sync even begins.
		w.autoToolSyncDebounce = 120 * time.Millisecond
		w.autoToolSyncWatchInterval = 5 * time.Second
	})

	// 1. Open in Restricted Mode -> open app.py -> no download, no balloon, status Restricted.
	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:project-trust.dialog", uiWait)
	app.Press("id:project-trust.preview")
	app.WaitFor("id:project-trust.banner", uiWait)
	app.DoublePress("id:folder-entries >> text:app.py")
	app.WaitFor("id:editor-text >> text:greet", uiWait)
	app.WaitFor("id:editor-lsp.status", uiWait)
	if got := app.Find("id:editor-lsp.status").Props.Label; !strings.Contains(got, "Restricted") {
		t.Fatalf("status label in Restricted Mode = %q, want Restricted", got)
	}
	if app.Exists("id:lsp.missing.install") {
		t.Fatal("manual missing-LSP balloon appeared in Restricted Mode")
	}

	// 2. Grant Trust -> IMMEDIATELY before debounce fires, NO manual Install balloon!
	app.Press("id:project.trust")
	app.WaitFor("id:project-trust.dialog", uiWait)
	app.Press("id:project-trust.accept")
	app.WaitForGone("id:project-trust.banner", uiWait)

	if app.Exists("id:lsp.missing.install") {
		t.Fatal("manual missing-LSP balloon popped up before background auto-install started")
	}
	if readOnUI(app, func() bool { return hasMissingLSPPromptNotification(w.project.Get()) }) {
		t.Fatal("project notifications received a manual missing-LSP prompt before debounce fired")
	}
	// Status bar should immediately indicate background Installing… progress.
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:editor-lsp.status") &&
			strings.Contains(app.Find("id:editor-lsp.status").Props.Label, "Installing")
	})

	// 3. Wait until background download is actively in flight -> STILL no manual balloon!
	select {
	case <-downloadStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for background auto-install of basedpyright to start")
	}
	app.Settle()
	if app.Exists("id:lsp.missing.install") {
		t.Fatal("manual missing-LSP balloon appeared while basedpyright was actively downloading")
	}
	if readOnUI(app, func() bool { return hasMissingLSPPromptNotification(w.project.Get()) }) {
		t.Fatal("project notifications received a manual missing-LSP prompt while downloading")
	}

	// 4. Release download -> sync completes, basedpyright is installed and LSP session starts!
	release()
	waitSyncReportSince(t, app, reports, 0, func(rep projectToolSyncReport) bool {
		for _, r := range rep.Results {
			if r.ToolID == "basedpyright" && r.Action == toolchain.SyncInstalled {
				return true
			}
		}
		return false
	})

	st, err := mgr.State("basedpyright")
	if err != nil || st.ActiveVersion != "1.0.0" {
		t.Fatalf("basedpyright state after auto-install = %+v err=%v, want 1.0.0", st, err)
	}
	app.WaitUntil(uiWait, func() bool {
		if !app.Exists("id:editor-lsp.status") {
			return false
		}
		lbl := app.Find("id:editor-lsp.status").Props.Label
		return strings.Contains(lbl, "basedpyright") &&
			!strings.Contains(lbl, "Not installed") &&
			!strings.Contains(lbl, "Installing")
	})
	if runtime.GOOS != "windows" {
		app.WaitUntil(uiWait, func() bool {
			return readOnUI(app, func() bool {
				tree := w.project.Get()
				return tree != nil && tree.lsp != nil && tree.lsp.router.Session("basedpyright") != nil
			})
		})
	}
	if readOnUI(app, func() bool { return hasMissingLSPPromptNotification(w.project.Get()) }) {
		t.Fatal("manual missing-LSP prompt notification was emitted during auto-install lifecycle")
	}
}

// TestAutoSyncPerFileDemandOpensNonRootLanguageWithoutPrompt verifies that
// opening files whose languages were NOT detected during the initial root scan
// (e.g. Markdown, MDX, YAML, XML) automatically triggers coalesced background
// auto-install WITHOUT popping up the manual missing-LSP prompt balloon.
func TestAutoSyncPerFileDemandOpensNonRootLanguageWithoutPrompt(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "go.mod", "module example.com/perfile\n\ngo 1.24\n")
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")
	writeSearchFixture(t, root, "README.md", "# Docs\n")
	writeSearchFixture(t, root, "config.yaml", "name: demo\n")
	writeSearchFixture(t, root, "layout.xml", "<root/>\n")
	writeSearchFixture(t, root, "guide.mdx", "# Guide\n")

	mgr, provider, _ := newAutoSyncFixture(t, nil, nil, 24*time.Hour)
	app, w, reports := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
		w.setProjectTrust(root, true, false)
	})

	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:go.mod", uiWait)

	// 1. Initial scan installs only gopls; passive scan must NOT download marksman/yaml/lemminx.
	waitSyncReportSince(t, app, reports, 0, func(rep projectToolSyncReport) bool {
		return slices.Contains(rep.Languages, "go")
	})
	for _, toolID := range []string{"marksman", "yaml-language-server", "lemminx"} {
		if provider.downloads(toolID) != 0 {
			t.Fatalf("passive root scan unexpectedly downloaded %s before opening a file", toolID)
		}
	}

	// 2. Open config.yaml -> auto-installs yaml-language-server with ZERO manual prompt balloon.
	sinceYAML := reports.count()
	app.DoublePress("id:folder-entries >> text:config.yaml")
	app.WaitFor("id:editor-text >> text:demo", uiWait)
	if app.Exists("id:lsp.missing.install") {
		t.Fatal("opening config.yaml popped up manual missing-LSP install balloon")
	}
	waitSyncReportSince(t, app, reports, sinceYAML, func(rep projectToolSyncReport) bool {
		for _, r := range rep.Results {
			if r.ToolID == "yaml-language-server" && r.Action == toolchain.SyncInstalled {
				return true
			}
		}
		return false
	})

	// 3. Open layout.xml -> auto-installs lemminx with ZERO manual prompt balloon.
	sinceXML := reports.count()
	app.DoublePress("id:folder-entries >> text:layout.xml")
	app.WaitFor("id:editor-text >> text:root", uiWait)
	if app.Exists("id:lsp.missing.install") {
		t.Fatal("opening layout.xml popped up manual missing-LSP install balloon")
	}
	waitSyncReportSince(t, app, reports, sinceXML, func(rep projectToolSyncReport) bool {
		for _, r := range rep.Results {
			if r.ToolID == "lemminx" && r.Action == toolchain.SyncInstalled {
				return true
			}
		}
		return false
	})

	// 4. Open guide.mdx (fileType mdx -> marksman) -> auto-installs marksman with ZERO manual prompt balloon.
	sinceMDX := reports.count()
	app.DoublePress("id:folder-entries >> text:guide.mdx")
	app.WaitFor("id:editor-text >> text:Guide", uiWait)
	if app.Exists("id:lsp.missing.install") {
		t.Fatal("opening guide.mdx popped up manual missing-LSP install balloon")
	}
	waitSyncReportSince(t, app, reports, sinceMDX, func(rep projectToolSyncReport) bool {
		for _, r := range rep.Results {
			if r.ToolID == "marksman" && r.Action == toolchain.SyncInstalled {
				return true
			}
		}
		return false
	})

	if readOnUI(app, func() bool { return hasMissingLSPPromptNotification(w.project.Get()) }) {
		t.Fatal("manual missing-LSP prompt appeared during per-file demand auto-install")
	}
}

// TestAutoSyncManualPromptPolicyOptOutRestrictedAndNonInstallable verifies that
// the manual missing-LSP prompt balloon STILL works ONLY when expected:
//  1. Explicit opt-out (autoInstall = false) -> shows manual Install prompt, no background download.
//  2. Restricted / untrusted project -> blocks auto-install AND shows no Install prompt.
//  3. Non-auto-installable server (e.g. sourcekit-lsp with CanInstall=false) -> shows
//     manual guidance balloon (Language Servers… / Don't show again, without Install)
//     even when autoInstall = true.
func TestAutoSyncManualPromptPolicyOptOutRestrictedAndNonInstallable(t *testing.T) {
	t.Run("explicit_opt_out", func(t *testing.T) {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		writeSearchFixture(t, root, "app.py", "def hi():\n    return 1\n")

		mgr, provider, _ := newAutoSyncFixture(t, nil, nil, 24*time.Hour)
		app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
			w.setProjectTrust(root, true, false)
			_ = w.lspPreferences.Update(func(p languageServersGlobalPreferences) languageServersGlobalPreferences {
				next := cloneLSPGlobalPreferences(p)
				next.setAutoInstall(false)
				return next
			})
		})

		app.Post(func() { w.openProject(root) })
		app.WaitFor("id:folder-entries >> text:app.py", uiWait)
		app.DoublePress("id:folder-entries >> text:app.py")
		app.WaitFor("id:editor-text >> text:hi", uiWait)

		app.WaitFor("id:lsp.missing.install", uiWait)
		app.WaitFor("id:lsp.missing.settings", uiWait)
		app.WaitFor("id:lsp.missing.dontShowAgain", uiWait)

		time.Sleep(120 * time.Millisecond)
		if d := provider.downloads("basedpyright"); d != 0 {
			t.Fatalf("explicit opt-out downloaded basedpyright %d times, want 0", d)
		}
	})

	t.Run("restricted_project_blocks_auto_install", func(t *testing.T) {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		writeSearchFixture(t, root, "app.py", "def hi():\n    return 1\n")

		mgr, provider, _ := newAutoSyncFixture(t, nil, nil, 24*time.Hour)
		app, w, _ := startAutoSyncWorkbench(t, mgr, nil)

		app.Post(func() { w.openProject(root) })
		app.WaitFor("id:project-trust.dialog", uiWait)
		app.Press("id:project-trust.preview")
		app.WaitFor("id:project-trust.banner", uiWait)

		app.DoublePress("id:folder-entries >> text:app.py")
		app.WaitFor("id:editor-text >> text:hi", uiWait)
		app.WaitFor("id:editor-lsp.status", uiWait)

		time.Sleep(120 * time.Millisecond)
		if d := provider.downloads("basedpyright"); d != 0 {
			t.Fatalf("restricted project downloaded basedpyright %d times, want 0", d)
		}
		if app.Exists("id:lsp.missing.install") {
			t.Fatal("restricted project showed missing-LSP Install prompt")
		}
		if got := app.Find("id:editor-lsp.status").Props.Label; !strings.Contains(got, "Restricted") {
			t.Fatalf("restricted status label = %q, want Restricted", got)
		}
	})

	t.Run("non_auto_installable_server", func(t *testing.T) {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		writeSearchFixture(t, root, "main.swift", "let answer = 42\n")

		// Use default Manager (without custom provider) so CanInstall("sourcekit-lsp") == false
		// matches real production behavior for SDK-bundled / non-auto-installable servers.
		mgr := toolchain.NewManager(t.TempDir(),
			toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
			toolchain.WithCheckInterval(24*time.Hour),
		)
		var spec lsp.ServerSpec
		for _, s := range defaultLSPCatalog {
			if s.ID == "sourcekit-lsp" {
				spec = s
				break
			}
		}
		if mgr.CanInstall(toolchain.ToolSpec{ID: spec.ToolID, Name: spec.Name, BinaryName: spec.Command}) {
			t.Skip("sourcekit-lsp is installable in this build")
		}

		app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
			w.setProjectTrust(root, true, false)
		})

		app.Post(func() { w.openProject(root) })
		app.WaitFor("id:folder-entries >> text:main.swift", uiWait)
		app.DoublePress("id:folder-entries >> text:main.swift")
		app.WaitFor("id:editor-text >> text:answer", uiWait)

		app.WaitFor("id:lsp.missing.settings", uiWait)
		app.WaitFor("id:lsp.missing.dontShowAgain", uiWait)
		if app.Exists("id:lsp.missing.install") {
			t.Fatal("non-auto-installable sourcekit-lsp should not show Install button")
		}
	})
}

// TestAutoSyncFailureNotificationRetryWithoutSpam verifies that:
//  1. When background auto-install fails (e.g. offline/network error), NativeIDEA
//     NEVER shows the misleading pre-install "not installed / Install now?" prompt.
//  2. Instead, it shows a single clear failure notification with a Retry action.
//  3. Switching tabs repeatedly does NOT spam duplicate failure notifications or
//     trigger infinite retry loops.
//  4. Clicking Retry once online clears cooldown, installs the LSP, and transitions
//     the status bar out of Not installed / Installing.
func TestAutoSyncFailureNotificationRetryWithoutSpam(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "app.py", "def offline_demo():\n    return 1\n")
	writeSearchFixture(t, root, "notes.txt", "plain text tab\n")

	mgr, provider, _ := newAutoSyncFixture(t, nil, nil, 24*time.Hour)
	var failCalls atomic.Int32
	provider.mu.Lock()
	provider.releases["basedpyright"] = autoSyncMockRelease{
		err: errors.New("dial tcp: network is unreachable"),
	}
	provider.mu.Unlock()

	app, w, reports := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
		w.setProjectTrust(root, true, false)
	})

	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:app.py", uiWait)
	app.DoublePress("id:folder-entries >> text:app.py")
	app.WaitFor("id:editor-text >> text:offline_demo", uiWait)

	// Wait for the offline auto-install attempt to fail.
	waitSyncReportSince(t, app, reports, 0, func(rep projectToolSyncReport) bool {
		for _, r := range rep.Results {
			if r.ToolID == "basedpyright" && r.Action == toolchain.SyncFailed {
				failCalls.Add(1)
				return true
			}
		}
		return false
	})

	// Failure notification with Retry appears; misleading pre-install prompt NEVER appears.
	app.WaitFor("id:lsp.autoinstall.retry", uiWait)
	if app.Exists("id:lsp.missing.install") {
		t.Fatal("offline auto-install failure showed misleading pre-install Install prompt")
	}
	if readOnUI(app, func() bool { return hasMissingLSPPromptNotification(w.project.Get()) }) {
		t.Fatal("offline auto-install failure recorded a pre-install prompt notification")
	}

	checksBeforeSwitch := provider.checks("basedpyright")
	// Switch to another tab and back to app.py multiple times -> zero spam, zero retry loop.
	app.DoublePress("id:folder-entries >> text:notes.txt")
	app.WaitFor("id:editor-text >> text:plain text tab", uiWait)
	app.DoublePress("id:folder-entries >> text:app.py")
	app.WaitFor("id:editor-text >> text:offline_demo", uiWait)
	app.DoublePress("id:folder-entries >> text:notes.txt")
	app.WaitFor("id:editor-text >> text:plain text tab", uiWait)
	app.DoublePress("id:folder-entries >> text:app.py")
	app.WaitFor("id:editor-text >> text:offline_demo", uiWait)
	time.Sleep(120 * time.Millisecond)

	if got := readOnUI(app, func() int { return countAutoInstallFailedNotifications(w.project.Get(), "basedpyright") }); got != 1 {
		t.Fatalf("failure notification count after repeated tab switches = %d, want 1 (no spam)", got)
	}
	if got := provider.checks("basedpyright"); got > checksBeforeSwitch {
		t.Fatalf("tab switching triggered extra release checks while in cooldown: before=%d after=%d", checksBeforeSwitch, got)
	}
	if failCalls.Load() == 0 {
		t.Fatal("expected at least one failed sync report")
	}

	// Restore network and press Retry -> installs basedpyright cleanly!
	provider.mu.Lock()
	delete(provider.releases, "basedpyright")
	provider.mu.Unlock()

	app.Press("id:lsp.autoinstall.retry")
	app.WaitUntil(uiWait, func() bool {
		st, err := mgr.State("basedpyright")
		if err != nil || st.ActiveVersion != "1.0.0" {
			return false
		}
		if !app.Exists("id:editor-lsp.status") {
			return false
		}
		lbl := app.Find("id:editor-lsp.status").Props.Label
		return strings.Contains(lbl, "basedpyright") &&
			!strings.Contains(lbl, "Not installed") &&
			!strings.Contains(lbl, "Installing")
	})
}

// TestAutoSyncRetryOfflineSingleCheckAndNoDuplicateBalloons verifies:
//  1. Clicking Retry while still offline performs exactly ONE remote check
//     (deltaChecks == 1) and replaces the failure notification with a single
//     retryable failure balloon (no duplicate stacked balloons, no non-retryable
//     Error balloon).
//  2. Clicking a leftover Retry action after revoking project trust is a strict
//     no-op (no cooldown clear, no remote check, no install).
func TestAutoSyncRetryOfflineSingleCheckAndNoDuplicateBalloons(t *testing.T) {
	t.Run("offline_retry_single_check_single_balloon", func(t *testing.T) {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		writeSearchFixture(t, root, "app.py", "def offline_retry():\n    return 1\n")

		mgr, provider, _ := newAutoSyncFixture(t, nil, nil, 24*time.Hour)
		provider.mu.Lock()
		provider.releases["basedpyright"] = autoSyncMockRelease{
			err: errors.New("dial tcp: network is unreachable"),
		}
		provider.mu.Unlock()

		app, w, reports := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
			w.setProjectTrust(root, true, false)
		})

		app.Post(func() { w.openProject(root) })
		app.WaitFor("id:folder-entries >> text:app.py", uiWait)
		app.DoublePress("id:folder-entries >> text:app.py")
		app.WaitFor("id:editor-text >> text:offline_retry", uiWait)

		waitSyncReportSince(t, app, reports, 0, func(rep projectToolSyncReport) bool {
			for _, r := range rep.Results {
				if r.ToolID == "basedpyright" && r.Action == toolchain.SyncFailed {
					return true
				}
			}
			return false
		})
		app.WaitFor("id:lsp.autoinstall.retry", uiWait)

		checksBefore := provider.checks("basedpyright")
		sinceRetry := reports.count()

		// Click Retry while STILL offline.
		app.Press("id:lsp.autoinstall.retry")
		waitSyncReportSince(t, app, reports, sinceRetry, func(rep projectToolSyncReport) bool {
			for _, r := range rep.Results {
				if r.ToolID == "basedpyright" && r.Action == toolchain.SyncFailed {
					return true
				}
			}
			return false
		})
		app.WaitFor("id:lsp.autoinstall.retry", uiWait)
		time.Sleep(120 * time.Millisecond)
		app.Settle()

		deltaChecks := provider.checks("basedpyright") - checksBefore
		if deltaChecks != 1 {
			t.Fatalf("offline Retry remote check count = %d, want 1", deltaChecks)
		}

		type failBalloonSummary struct {
			activeTotal        int
			activeWithRetry    int
			activeWithoutRetry int
			historyNoRetry     int
			missingInstall     bool
		}
		summary := readOnUI(app, func() failBalloonSummary {
			var s failBalloonSummary
			tree := w.project.Get()
			if tree == nil || tree.notifications == nil {
				return s
			}
			for _, n := range tree.notifications.items.GetUntracked() {
				hasRetry := false
				for _, a := range n.actions {
					if a.testID == "lsp.autoinstall.retry" {
						hasRetry = true
					}
					if a.testID == "lsp.missing.install" {
						s.missingInstall = true
					}
				}
				if strings.Contains(n.title, "Could not install basedpyright") {
					if !hasRetry {
						s.historyNoRetry++
					}
					if n.balloon {
						s.activeTotal++
						if hasRetry {
							s.activeWithRetry++
						} else {
							s.activeWithoutRetry++
						}
					}
				}
			}
			return s
		})
		if summary.activeTotal != 1 || summary.activeWithRetry != 1 || summary.activeWithoutRetry != 0 || summary.historyNoRetry != 0 {
			t.Fatalf("offline Retry failure balloons = %+v, want activeTotal=1 activeWithRetry=1 activeWithoutRetry=0 historyNoRetry=0", summary)
		}
		if summary.missingInstall {
			t.Fatal("offline Retry showed misleading pre-install missing-LSP prompt")
		}
	})

	t.Run("retry_after_trust_revocation_is_noop", func(t *testing.T) {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		writeSearchFixture(t, root, "app.py", "def untrusted_retry():\n    return 2\n")

		mgr, provider, _ := newAutoSyncFixture(t, nil, nil, 24*time.Hour)
		provider.mu.Lock()
		provider.releases["basedpyright"] = autoSyncMockRelease{
			err: errors.New("dial tcp: network is unreachable"),
		}
		provider.mu.Unlock()

		app, w, reports := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
			w.setProjectTrust(root, true, false)
		})

		app.Post(func() { w.openProject(root) })
		app.WaitFor("id:folder-entries >> text:app.py", uiWait)
		app.DoublePress("id:folder-entries >> text:app.py")
		app.WaitFor("id:editor-text >> text:untrusted_retry", uiWait)

		waitSyncReportSince(t, app, reports, 0, func(rep projectToolSyncReport) bool {
			for _, r := range rep.Results {
				if r.ToolID == "basedpyright" && r.Action == toolchain.SyncFailed {
					return true
				}
			}
			return false
		})
		app.WaitFor("id:lsp.autoinstall.retry", uiWait)

		// Capture the Retry callback from the active failure notification, then revoke trust.
		var retryRun func()
		app.Post(func() {
			tree := w.project.Get()
			if tree != nil && tree.notifications != nil {
				for _, n := range tree.notifications.items.GetUntracked() {
					for _, a := range n.actions {
						if a.testID == "lsp.autoinstall.retry" {
							retryRun = a.run
							break
						}
					}
				}
			}
			w.setProjectTrust(root, false, false)
		})
		app.WaitFor("id:project-trust.banner", uiWait)
		if retryRun == nil {
			t.Fatal("failed to locate lsp.autoinstall.retry callback")
		}

		// Even if network recovers, invoking a leftover Retry callback after trust
		// revocation must be a strict no-op: no cooldown clear, no remote check.
		provider.mu.Lock()
		delete(provider.releases, "basedpyright")
		provider.mu.Unlock()
		checksBefore := provider.checks("basedpyright")

		app.Post(func() {
			retryRun()
		})
		time.Sleep(120 * time.Millisecond)
		app.Settle()

		if got := provider.checks("basedpyright"); got != checksBefore {
			t.Fatalf("leftover Retry after trust revocation triggered remote checks: before=%d after=%d", checksBefore, got)
		}
		if res := mgr.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "basedpyright"}); res.Action != toolchain.SyncSkippedCooldown {
			t.Fatalf("leftover Retry after trust revocation cleared cooldown: SyncTool action = %s, want %s", res.Action, toolchain.SyncSkippedCooldown)
		}
		if active := readOnUI(app, func() bool {
			tree := w.project.Get()
			return tree != nil && tree.lsp != nil && tree.lsp.isInstalling("basedpyright")
		}); active {
			t.Fatal("leftover Retry after trust revocation marked basedpyright as installing")
		}
	})
}

// TestAutoSyncToggleFalseToTrueClearsFailureAndDismissesBalloon verifies that
// toggling autoInstall true -> false -> true after an auto-install failure
// accurately detects the false -> true transition, clears autoSyncFailed and
// autoSyncFailNotified, dismisses the stale autoSyncFailNoteID balloon, and
// retries installation cleanly.
func TestAutoSyncToggleFalseToTrueClearsFailureAndDismissesBalloon(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "app.py", "def toggle_demo():\n    return 3\n")

	mgr, provider, _ := newAutoSyncFixture(t, nil, nil, 24*time.Hour)
	provider.mu.Lock()
	provider.releases["basedpyright"] = autoSyncMockRelease{
		err: errors.New("dial tcp: network is unreachable"),
	}
	provider.mu.Unlock()

	app, w, reports := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
		w.setProjectTrust(root, true, false)
		// Keep debounce long enough to inspect cleared state immediately on false -> true.
		w.autoToolSyncDebounce = 120 * time.Millisecond
	})

	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:app.py", uiWait)
	app.DoublePress("id:folder-entries >> text:app.py")
	app.WaitFor("id:editor-text >> text:toggle_demo", uiWait)

	waitSyncReportSince(t, app, reports, 0, func(rep projectToolSyncReport) bool {
		for _, r := range rep.Results {
			if r.ToolID == "basedpyright" && r.Action == toolchain.SyncFailed {
				return true
			}
		}
		return false
	})
	app.WaitFor("id:lsp.autoinstall.retry", uiWait)

	type failureSnapshot struct {
		failedMsg string
		notified  bool
		noteID    uint64
		balloons  int
	}
	before := readOnUI(app, func() failureSnapshot {
		tree := w.project.Get()
		return failureSnapshot{
			failedMsg: tree.lsp.autoSyncFailed["basedpyright"],
			notified:  tree.lsp.autoSyncFailNotified["basedpyright"],
			noteID:    tree.lsp.autoSyncFailNoteID["basedpyright"],
			balloons:  countActiveAutoInstallFailedBalloons(tree, "basedpyright"),
		}
	})
	if before.failedMsg == "" || !before.notified || before.noteID == 0 || before.balloons != 1 {
		t.Fatalf("initial failure state = %+v, want non-empty failedMsg, notified=true, noteID!=0, balloons=1", before)
	}

	// Toggle autoInstall: true -> false.
	app.Post(func() {
		_ = w.lspPreferences.Update(func(p languageServersGlobalPreferences) languageServersGlobalPreferences {
			next := cloneLSPGlobalPreferences(p)
			next.setAutoInstall(false)
			return next
		})
	})
	app.Settle()

	// Restore network and toggle autoInstall: false -> true.
	provider.mu.Lock()
	delete(provider.releases, "basedpyright")
	provider.mu.Unlock()
	sinceReenable := reports.count()

	app.Post(func() {
		_ = w.lspPreferences.Update(func(p languageServersGlobalPreferences) languageServersGlobalPreferences {
			next := cloneLSPGlobalPreferences(p)
			next.setAutoInstall(true)
			return next
		})
	})
	app.Settle()

	// Immediately on false -> true (before debounce completes), failure state and
	// stale failure balloon must be cleared.
	afterToggle := readOnUI(app, func() failureSnapshot {
		tree := w.project.Get()
		return failureSnapshot{
			failedMsg: tree.lsp.autoSyncFailed["basedpyright"],
			notified:  tree.lsp.autoSyncFailNotified["basedpyright"],
			noteID:    tree.lsp.autoSyncFailNoteID["basedpyright"],
			balloons:  countActiveAutoInstallFailedBalloons(tree, "basedpyright"),
		}
	})
	if afterToggle.failedMsg != "" || afterToggle.notified || afterToggle.noteID != 0 || afterToggle.balloons != 0 {
		t.Fatalf("failure state after false->true toggle = %+v, want all cleared and balloon dismissed", afterToggle)
	}
	if app.Exists("id:lsp.autoinstall.retry") {
		t.Fatal("stale Retry balloon button still visible after false->true toggle")
	}

	// Re-enabled sync now installs basedpyright cleanly.
	waitSyncReportSince(t, app, reports, sinceReenable, func(rep projectToolSyncReport) bool {
		for _, r := range rep.Results {
			if r.ToolID == "basedpyright" && r.Action == toolchain.SyncInstalled {
				return true
			}
		}
		return false
	})
	st, err := mgr.State("basedpyright")
	if err != nil || st.ActiveVersion != "1.0.0" {
		t.Fatalf("basedpyright state after re-enabling autoInstall = %+v err=%v, want 1.0.0", st, err)
	}
}

// TestAutoSyncCooldownLocalizedAndImmediateNotification verifies that:
//  1. Cooldown copy is localized in both English and Simplified Chinese catalogs.
//  2. When a project opens a tab whose missing LSP is already in toolchain failure
//     cooldown, NativeIDEA immediately emits the localized failure notification
//     with Retry (without requiring a tab switch).
func TestAutoSyncCooldownLocalizedAndImmediateNotification(t *testing.T) {
	enCopy := locales.In("en").LspAutoInstallCooldownBody()
	zhCopy := locales.In("zh-Hans").LspAutoInstallCooldownBody()
	if enCopy == "" || zhCopy == "" || enCopy == zhCopy {
		t.Fatalf("expected distinct non-empty localized cooldown copy: en=%q zh-Hans=%q", enCopy, zhCopy)
	}

	for _, tc := range []struct {
		locale   string
		wantBody string
	}{
		{locale: "en", wantBody: enCopy},
		{locale: "zh-Hans", wantBody: zhCopy},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			writeSearchFixture(t, root, "app.py", "def cooldown_demo():\n    return 4\n")

			mgr, provider, _ := newAutoSyncFixture(t, nil, nil, 24*time.Hour)
			provider.mu.Lock()
			provider.releases["basedpyright"] = autoSyncMockRelease{
				err: errors.New("dial tcp: network is unreachable"),
			}
			provider.mu.Unlock()

			// Pre-populate toolchain failure cooldown (e.g. failed earlier in another project).
			if r := mgr.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "basedpyright"}); r.Action != toolchain.SyncFailed {
				t.Fatalf("seed cooldown SyncTool action = %s, want %s", r.Action, toolchain.SyncFailed)
			}

			app, w, reports := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
				w.cx.SetLocale(tc.locale)
				w.setProjectTrust(root, true, false)
			})

			app.Post(func() { w.openProject(root) })
			app.WaitFor("id:folder-entries >> text:app.py", uiWait)
			app.DoublePress("id:folder-entries >> text:app.py")
			app.WaitFor("id:editor-text >> text:cooldown_demo", uiWait)

			// Wait for sync to hit cooldown; do NOT switch tabs.
			waitSyncReportSince(t, app, reports, 0, func(rep projectToolSyncReport) bool {
				for _, r := range rep.Results {
					if r.ToolID == "basedpyright" && r.Action == toolchain.SyncSkippedCooldown {
						return true
					}
				}
				return false
			})

			// Notification must appear immediately with localized body and Retry action.
			app.WaitFor("id:lsp.autoinstall.retry", uiWait)
			wantTitle := locales.In(tc.locale).LspInstallFailedTitle("basedpyright")
			type noteCheck struct {
				storedMsg string
				matched   int
				gotBody   string
			}
			got := readOnUI(app, func() noteCheck {
				var nc noteCheck
				tree := w.project.Get()
				if tree == nil || tree.lsp == nil {
					return nc
				}
				nc.storedMsg = tree.lsp.autoSyncFailed["basedpyright"]
				for _, n := range tree.notifications.items.GetUntracked() {
					if n.title == wantTitle {
						nc.matched++
						nc.gotBody = n.body
					}
				}
				return nc
			})
			if got.storedMsg != tc.wantBody {
				t.Fatalf("stored cooldown message = %q, want %q", got.storedMsg, tc.wantBody)
			}
			if got.matched != 1 || got.gotBody != tc.wantBody {
				t.Fatalf("cooldown notification = %+v, want matched=1 body=%q", got, tc.wantBody)
			}
		})
	}
}

// TestAutoSyncDisabledBlocksPendingToolPromotion verifies that disabling
// autoInstall blocks staged pending version promotion in
// checkPendingPromotionPolicyForGen / tryActivatePendingToolInBackground, and
// re-enabling autoInstall allows promotion to proceed.
func TestAutoSyncDisabledBlocksPendingToolPromotion(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "pyproject.toml", "[project]\nname = \"promo\"\n")
	writeSearchFixture(t, root, "app.py", "def promo():\n    return 5\n")

	mgr, provider, _ := newAutoSyncFixture(t, nil, nil, 24*time.Hour)
	app, w, reports := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
		w.setProjectTrust(root, true, false)
	})

	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:app.py", uiWait)
	waitSyncReportSince(t, app, reports, 0, func(rep projectToolSyncReport) bool {
		for _, r := range rep.Results {
			if r.ToolID == "basedpyright" && r.Action == toolchain.SyncInstalled {
				return true
			}
		}
		return false
	})

	// Stage v2.0.0 as pending while simulating an active session.
	provider.mu.Lock()
	provider.releases["basedpyright"] = autoSyncMockRelease{
		version: "2.0.0",
		body:    provider.defaultBody,
		sha256:  provider.defaultSHA,
	}
	provider.mu.Unlock()
	res := mgr.SyncTool(context.Background(), toolchain.SyncToolRequest{
		ToolID:     "basedpyright",
		ForceCheck: true,
		IsActive:   func(string) bool { return true },
	})
	if res.Action != toolchain.SyncStaged || res.State.PendingVersion != "2.0.0" {
		t.Fatalf("stage v2.0.0 result = %+v, want SyncStaged pending 2.0.0", res)
	}

	// While autoInstall is enabled, promotion policy allows v2.0.0.
	if err := w.checkPendingPromotionPolicy("basedpyright", "2.0.0"); err != nil {
		t.Fatalf("checkPendingPromotionPolicy with autoInstall=true returned %v, want nil", err)
	}

	// Disable autoInstall -> pending promotion MUST be rejected!
	app.Post(func() {
		_ = w.lspPreferences.Update(func(p languageServersGlobalPreferences) languageServersGlobalPreferences {
			next := cloneLSPGlobalPreferences(p)
			next.setAutoInstall(false)
			return next
		})
	})
	app.Settle()

	if err := w.checkPendingPromotionPolicy("basedpyright", "2.0.0"); !errors.Is(err, toolchain.ErrPolicyCanceled) {
		t.Fatalf("checkPendingPromotionPolicy with autoInstall=false = %v, want ErrPolicyCanceled", err)
	}
	if w.canPromotePendingTool("basedpyright", "2.0.0") {
		t.Fatal("canPromotePendingTool returned true when autoInstall=false")
	}
	if w.tryActivatePendingToolInBackground("basedpyright") {
		t.Fatal("tryActivatePendingToolInBackground promoted pending version when autoInstall=false")
	}
	st, err := mgr.State("basedpyright")
	if err != nil || st.ActiveVersion != "1.0.0" || st.PendingVersion != "2.0.0" {
		t.Fatalf("state after blocked promotion = %+v err=%v, want active=1.0.0 pending=2.0.0", st, err)
	}

	// Re-enable autoInstall -> promotion policy allows and promotes v2.0.0.
	app.Post(func() {
		_ = w.lspPreferences.Update(func(p languageServersGlobalPreferences) languageServersGlobalPreferences {
			next := cloneLSPGlobalPreferences(p)
			next.setAutoInstall(true)
			return next
		})
	})
	app.Settle()

	if err := w.checkPendingPromotionPolicy("basedpyright", "2.0.0"); err != nil {
		t.Fatalf("checkPendingPromotionPolicy after re-enabling autoInstall = %v, want nil", err)
	}
	if !w.tryActivatePendingToolInBackground("basedpyright") {
		t.Fatal("tryActivatePendingToolInBackground failed to promote after re-enabling autoInstall")
	}
	st, err = mgr.State("basedpyright")
	if err != nil || st.ActiveVersion != "2.0.0" {
		t.Fatalf("state after allowed promotion = %+v err=%v, want active=2.0.0", st, err)
	}
}
