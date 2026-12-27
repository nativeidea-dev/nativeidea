package workbench

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type testLSPReleaseProvider struct {
	mu           sync.Mutex
	versions     map[string]string
	baseURL      string
	shaByVer     map[string]string
	latestReqs   atomic.Int64
	downloadReqs atomic.Int64
}

func (p *testLSPReleaseProvider) AllowedDownloadHosts() []string {
	if p == nil || p.baseURL == "" {
		return nil
	}
	return []string{p.baseURL}
}

func (p *testLSPReleaseProvider) setVersion(toolID, version string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.versions[toolID] = version
}

func (p *testLSPReleaseProvider) LatestRelease(_ context.Context, spec toolchain.ToolSpec) (toolchain.ReleaseInfo, error) {
	p.latestReqs.Add(1)
	p.mu.Lock()
	ver := p.versions[spec.ID]
	if ver == "" {
		ver = "1.0.0"
	}
	sha := p.shaByVer[ver]
	baseURL := p.baseURL
	p.mu.Unlock()
	return toolchain.ReleaseInfo{
		Version: ver,
		Asset: &toolchain.ReleaseAsset{
			Version:    ver,
			URL:        baseURL + "/" + spec.ID + "-" + ver,
			SHA256:     sha,
			Format:     toolchain.ArchiveRaw,
			BinaryName: spec.BinaryName,
		},
	}, nil
}

func newTestToolchainFixture(t *testing.T, pathTools map[string]string) (*toolchain.Manager, *testLSPReleaseProvider) {
	t.Helper()
	v1Body := []byte("#!/bin/sh\necho 1.0.0\n")
	v2Body := []byte("#!/bin/sh\necho 2.0.0\n")
	v1Sum := sha256.Sum256(v1Body)
	v2Sum := sha256.Sum256(v2Body)

	provider := &testLSPReleaseProvider{
		versions: map[string]string{
			"basedpyright": "1.0.0",
			"ruff":         "1.0.0",
			"vtsls":        "1.0.0",
			"deno":         "1.0.0",
			"biome":        "1.0.0",
		},
		shaByVer: map[string]string{
			"1.0.0": hex.EncodeToString(v1Sum[:]),
			"2.0.0": hex.EncodeToString(v2Sum[:]),
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		provider.downloadReqs.Add(1)
		if strings.HasSuffix(r.URL.Path, "-2.0.0") {
			_, _ = w.Write(v2Body)
			return
		}
		_, _ = w.Write(v1Body)
	}))
	t.Cleanup(srv.Close)
	provider.baseURL = srv.URL

	mgr := toolchain.NewManager(t.TempDir(),
		toolchain.WithHTTPClient(srv.Client()),
		toolchain.WithReleaseProvider(provider),
		toolchain.WithLookPath(func(name string) (string, error) {
			if p, ok := pathTools[name]; ok {
				return p, nil
			}
			return "", errors.New("not found")
		}),
	)
	return mgr, provider
}

func makeFakeExecutable(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write fake executable %s: %v", name, err)
	}
	return p
}

func TestLSPMissingNotificationBalloonTrustedRestrictedInstallSelectPathIgnore(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "app.py", "def greet():\n    return 'hi'\n")
	writeSearchFixture(t, root, "index.ts", "export const answer = 42;\n")

	mgr, provider := newTestToolchainFixture(t, nil)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.toolchain = mgr
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1040, 720))

	// 1. Open project in Restricted Mode -> open app.py -> NO missing-LSP balloon, status chip shows Restricted.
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
		t.Fatal("missing-LSP install balloon appeared in Restricted Mode")
	}

	// 2. Trust project -> missing-LSP balloon appears with expected actions
	//    (Install · Language Servers… · Don't show again; no Select Path…).
	app.Press("id:project.trust")
	app.WaitFor("id:project-trust.dialog", uiWait)
	app.Press("id:project-trust.accept")
	app.WaitForGone("id:project-trust.banner", uiWait)

	app.WaitFor("id:lsp.missing.install", uiWait)
	app.WaitFor("id:lsp.missing.settings", uiWait)
	app.WaitFor("id:lsp.missing.dontShowAgain", uiWait)
	if app.Exists("id:lsp.missing.selectPath") {
		t.Fatal("missing-LSP balloon must not show deprecated Select Path… button")
	}

	// Clicking Don't show again dismisses the balloon and persists dismissal for basedpyright.
	app.Press("id:lsp.missing.dontShowAgain")
	app.WaitForGone("id:lsp.missing.dontShowAgain", uiWait)
	var ignored bool
	app.Post(func() { ignored = w.lspPreferences.Get().IgnoredMissing["basedpyright"] })
	app.Settle()
	if !ignored {
		t.Fatal("Don't show again did not persist basedpyright dismissal")
	}

	// 3. Open index.ts -> missing vtsls balloon -> Language Servers… opens Language Servers Settings focused on vtsls.
	app.DoublePress("id:folder-entries >> text:index.ts")
	app.WaitFor("id:editor-text >> text:answer", uiWait)
	app.WaitFor("id:lsp.missing.settings", uiWait)
	app.Press("id:lsp.missing.settings")

	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.languageServers", uiWait)
	settings.WaitUntil(uiWait, func() bool {
		return w.settings != nil && w.settings.languageServerSelected.GetUntracked() == "vtsls"
	})
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// 4. Clear ignore & prompt guard for basedpyright, return to app.py, press Install -> downloads into managed dir.
	app.Post(func() {
		_ = w.lspPreferences.Update(func(p languageServersGlobalPreferences) languageServersGlobalPreferences {
			next := cloneLSPGlobalPreferences(p)
			delete(next.IgnoredMissing, "basedpyright")
			return next
		})
		delete(w.project.Get().lsp.promptedMissing, "basedpyright")
		w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
	})
	app.Settle()
	app.DoublePress("id:folder-entries >> text:app.py")
	app.WaitFor("id:lsp.missing.install", uiWait)
	app.Press("id:lsp.missing.install")

	// P2-04 & P2-3: Use app.WaitUntil (which pumps app.Settle() on every poll!)
	// and verify BOTH Manager ActiveVersion == "1.0.0" AND the installed UI
	// label inside that single predicate, keeping clear timeout diagnostics.
	var (
		lastLabel string
		lastState toolchain.ToolState
		lastErr   error
	)
	defer func() {
		if t.Failed() {
			balloonText := "<none>"
			if app.Exists("id:notifications.balloons") {
				balloonText = app.Find("id:notifications.balloons").Text
			}
			t.Logf("balloon install diagnostics: state=%+v err=%v statusLabel=%q balloon=%q latestReqs=%d downloadReqs=%d",
				lastState, lastErr, lastLabel, balloonText, provider.latestReqs.Load(), provider.downloadReqs.Load())
		}
	}()
	app.WaitUntil(uiWait, func() bool {
		if app.Exists("id:editor-lsp.status") {
			lastLabel = app.Find("id:editor-lsp.status").Props.Label
		}
		lastState, lastErr = mgr.State("basedpyright")
		return lastErr == nil && lastState.ActiveVersion == "1.0.0" &&
			strings.Contains(lastLabel, "basedpyright") &&
			!strings.Contains(lastLabel, "Not installed") &&
			!strings.Contains(lastLabel, "Installing")
	})
}

func TestLanguageServersSettingsSearchScopesCustomAndLifecycle(t *testing.T) {
	// Verify EN + ZH Settings Search.
	enItems := settingsSections(locales.In("en"), "basedpyright", true, fileIconThemeSettings{}, actionCatalog{})
	if !settingsContainsPage(enItems, languageServersSettingsPage) {
		t.Fatal("English search for basedpyright did not match Language Servers")
	}
	zhItems := settingsSections(locales.In("zh-Hans"), "语言服务器", true, fileIconThemeSettings{}, actionCatalog{})
	if page := findSettingsTreeItem(zhItems, languageServersSettingsPage); page == nil || page.Label != "语言服务器" {
		t.Fatalf("Chinese Language Servers tree item = %#v", page)
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "app.py", "x = 1\n")
	mgr, provider := newTestToolchainFixture(t, nil)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.toolchain = mgr
		w.settingsPage = languageServersSettingsPage
		w.setProjectTrust(root, true, false)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1040, 720))

	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:app.py", uiWait)

	app.Key("mod+,")
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.languageServers", uiWait)

	// 1. Global scope: select ruff in list, disable it via detail toggle, verify Reset restores it, then disable & Apply.
	settings.Press("id:settings.languageServers.global")
	settings.WaitFor("id:settings.languageServers.badge.ruff", uiWait)
	settings.Press("id:settings.languageServers.row.ruff")
	ruffToggle := "id:settings.languageServers.enable.ruff"
	settings.WaitFor(ruffToggle, uiWait)
	if !settings.Find(ruffToggle).Props.Checked {
		t.Fatal("ruff should be enabled by default")
	}
	settings.Press(ruffToggle)
	settings.WaitFor("id:settings.reset", uiWait)
	settings.Press("id:settings.reset")
	if !settings.Find(ruffToggle).Props.Checked {
		t.Fatal("Reset did not restore ruff enabled checkbox")
	}
	settings.Press(ruffToggle)
	settings.Press("id:settings.apply")
	if !settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Apply left global LSP settings pending")
	}

	// 2. Project scope: re-enable ruff, press Cancel, reopen and verify discarded; then Apply and verify persisted.
	settings.Press("id:settings.languageServers.project")
	settings.Press(ruffToggle)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	app.Key("mod+,")
	settings = app.Surface("id:settings.window")
	settings.WaitFor("id:settings.languageServers", uiWait)
	settings.Press("id:settings.languageServers.row.ruff")
	settings.WaitFor(ruffToggle, uiWait)
	if settings.Find(ruffToggle).Props.Checked {
		t.Fatal("Cancel persisted project-scoped ruff enablement")
	}
	settings.Press(ruffToggle)
	settings.Press("id:settings.apply")

	// 3. Add, Edit, Validate InitOptions JSON, Persist, and Remove Custom Server.
	settings.Press("id:settings.languageServers.addCustom")
	settings.WaitFor("id:settings.languageServers.custom.name", uiWait)
	settings.Clear("id:settings.languageServers.custom.name")
	settings.Type("id:settings.languageServers.custom.name", "My Custom Py")
	settings.Clear("id:settings.languageServers.custom.initOptions")
	settings.Type("id:settings.languageServers.custom.initOptions", "{bad json")
	settings.WaitFor("id:settings.languageServers.custom.error", uiWait)
	settings.Clear("id:settings.languageServers.custom.initOptions")
	settings.Type("id:settings.languageServers.custom.initOptions", `{"strict":true}`)
	settings.WaitForGone("id:settings.languageServers.custom.error", uiWait)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	// Reopen Settings and confirm custom server persisted.
	app.Key("mod+,")
	settings = app.Surface("id:settings.window")
	settings.WaitFor("id:settings.languageServers.row.custom-1", uiWait)
	settings.Press("id:settings.languageServers.row.custom-1")
	settings.WaitFor("id:settings.languageServers.removeCustom", uiWait)
	if got := settings.Find("id:settings.languageServers.custom.name").Text; got != "My Custom Py" {
		t.Fatalf("persisted custom server name = %q, want My Custom Py", got)
	}
	settings.Press("id:settings.languageServers.removeCustom")
	settings.Press("id:settings.apply")
	settings.WaitForGone("id:settings.languageServers.row.custom-1", uiWait)

	// 4. Managed Install -> Check for Updates -> Update -> Rollback -> Uninstall.
	waitVersion := func(step, want string) {
		t.Helper()
		defer func() {
			if t.Failed() {
				gotVer := "<missing>"
				if settings.Exists("id:settings.languageServers.versionValue") {
					gotVer = settings.Find("id:settings.languageServers.versionValue").Text
				}
				statusText := "<none>"
				if settings.Exists("id:settings.languageServers.status") {
					statusText = settings.Find("id:settings.languageServers.status").Text
				}
				state, stateErr := mgr.State("basedpyright")
				t.Logf("%s diagnostics: want=%q got=%q status=%q mgrState=%+v err=%v latestReqs=%d downloadReqs=%d",
					step, want, gotVer, statusText, state, stateErr, provider.latestReqs.Load(), provider.downloadReqs.Load())
			}
		}()
		settings.WaitUntil(uiWait, func() bool {
			return settings.Exists("id:settings.languageServers.versionValue") &&
				settings.Find("id:settings.languageServers.versionValue").Text == want
		})
	}
	settings.Press("id:settings.languageServers.row.basedpyright")
	settings.WaitFor("id:settings.languageServers.enable.basedpyright", uiWait)
	settings.WaitFor("id:settings.languageServers.install", uiWait)
	settings.Press("id:settings.languageServers.install")
	waitVersion("install", "1.0.0")

	provider.setVersion("basedpyright", "2.0.0")
	settings.Press("id:settings.languageServers.checkUpdates")
	settings.WaitFor("id:settings.languageServers.updateBadge.basedpyright", uiWait)
	settings.WaitFor("id:settings.languageServers.update", uiWait)

	settings.Press("id:settings.languageServers.update")
	waitVersion("update", "2.0.0")
	settings.WaitFor("id:settings.languageServers.rollback", uiWait)

	settings.Press("id:settings.languageServers.rollback")
	waitVersion("rollback", "1.0.0")

	settings.Press("id:settings.languageServers.uninstall")
	settings.WaitFor("id:settings.languageServers.install", uiWait)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestLSPStatusBarCompactChipPopupLifecycleAndMultiServer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock LSP wrapper requires a Unix-like host")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "notes.txt", "plain text file\n")
	writeSearchFixture(t, root, "Main.java", "public class Main {}\n")
	writeSearchFixture(t, root, "app.py", "def run():\n    pass\n")
	writeSearchFixture(t, root, "pyproject.toml", "[project]\nname = 'demo'\n[tool.ruff]\nline-length = 100\n")

	testExe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	v1Body := []byte(fmt.Sprintf("#!/bin/sh\nexport GO_WANT_MOCK_GENERIC_LSP=\"java-analyzer\"\nexec %q \"$@\"\n", testExe))
	v2Body := []byte(fmt.Sprintf("#!/bin/sh\n# v2.0.0\nexport GO_WANT_MOCK_GENERIC_LSP=\"java-analyzer\"\nexec %q \"$@\"\n", testExe))
	v1Sum := sha256.Sum256(v1Body)
	v2Sum := sha256.Sum256(v2Body)
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "-2.0.0") {
			_, _ = rw.Write(v2Body)
			return
		}
		_, _ = rw.Write(v1Body)
	}))
	t.Cleanup(srv.Close)

	binDir := t.TempDir()
	pathTools := map[string]string{
		"ruff": makeMockGenericLSPScript(t, binDir, "ruff", "ruff", ""),
	}
	provider := &testLSPReleaseProvider{
		versions: map[string]string{
			"java-analyzer": "1.0.0",
			"basedpyright":  "1.0.0",
		},
		baseURL: srv.URL,
		shaByVer: map[string]string{
			"1.0.0": hex.EncodeToString(v1Sum[:]),
			"2.0.0": hex.EncodeToString(v2Sum[:]),
		},
	}
	mgr := toolchain.NewManager(t.TempDir(),
		toolchain.WithHTTPClient(srv.Client()),
		toolchain.WithReleaseProvider(provider),
		toolchain.WithLookPath(func(name string) (string, error) {
			if p, ok := pathTools[name]; ok {
				return p, nil
			}
			return "", errors.New("not found")
		}),
	)

	// Pre-install managed java-analyzer 1.0.0 and record a newer 2.0.0 update so blue ↑ & Update button display.
	javaSpec, ok := toolchain.LookupSpec("java-analyzer")
	if !ok {
		t.Fatal("java-analyzer missing from toolchain catalog")
	}
	if _, err := mgr.InstallLatest(context.Background(), javaSpec, nil); err != nil {
		t.Fatalf("pre-install java-analyzer: %v", err)
	}
	provider.setVersion("java-analyzer", "2.0.0")
	if _, _, err := mgr.CheckForUpdates(context.Background(), javaSpec, toolchain.CheckOptions{Force: true}); err != nil {
		t.Fatalf("check updates for java-analyzer: %v", err)
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.toolchain = mgr
		w.setProjectTrust(root, true, false)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1040, 720))

	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:notes.txt", uiWait)

	// 1. Plain text file with no running LSPs -> compact chip stays hidden.
	app.DoublePress("id:folder-entries >> text:notes.txt")
	app.WaitFor("id:editor-text >> text:plain text file", uiWait)
	app.Settle()
	if app.Exists("id:editor-lsp.status") {
		t.Fatal("expected LSP status chip hidden for plain text file with no running servers")
	}

	// 2. Open Main.java -> real mock java-analyzer starts and transitions to Running -> chip shows compact icon + dot + blue ↑ update indicator.
	app.DoublePress("id:folder-entries >> text:Main.java")
	app.WaitFor("id:editor-text >> text:public class Main", uiWait)
	app.WaitFor("id:editor-lsp.status", uiWait)
	app.WaitUntil(goLanguageWait, func() bool {
		if !app.Exists("id:editor-lsp.status") {
			return false
		}
		lbl := app.Find("id:editor-lsp.status").Props.Label
		return strings.Contains(lbl, "java-analyzer") && strings.Contains(lbl, "Running")
	})

	app.WaitFor("id:editor-lsp.icon", uiWait)
	app.WaitFor("id:editor-lsp.dot", uiWait)
	app.WaitFor("id:editor-lsp.update-dot", uiWait)
	if app.Exists("id:editor-lsp.label") {
		t.Fatal("verbose text chip editor-lsp.label should not exist in compact icon chip")
	}

	// 3. Open popup -> verify 2 sections ("Running in current file" vs "Running in other files" -> "No language servers").
	app.Press("id:editor-lsp.status")
	app.WaitFor("id:editor-lsp.popup", uiWait)
	if got := app.Find("id:editor-lsp.header.current").Text; got != "Running in current file" {
		t.Fatalf("top section header = %q, want Running in current file", got)
	}
	if got := app.Find("id:editor-lsp.header.other").Text; got != "Running in other files" {
		t.Fatalf("bottom section header = %q, want Running in other files", got)
	}
	if got := app.Find("id:editor-lsp.name.java-analyzer").Text; got != "java-analyzer" {
		t.Fatalf("server name = %q, want java-analyzer", got)
	}
	if got := app.Find("id:editor-lsp.state.java-analyzer").Text; got != "Running" {
		t.Fatalf("server state = %q, want Running", got)
	}
	if got := app.Find("id:editor-lsp.langs.java-analyzer").Text; got != "java" {
		t.Fatalf("server language tag = %q, want java", got)
	}
	if got := app.Find("id:editor-lsp.otherEmpty").Text; got != "No language servers" {
		t.Fatalf("empty other section = %q, want No language servers", got)
	}
	app.Find("id:editor-lsp.update.java-analyzer")
	app.Find("id:editor-lsp.stop.java-analyzer")
	app.Find("id:editor-lsp.restart.java-analyzer")
	app.Find("id:editor-lsp.settings.java-analyzer")

	// 4. Simulate another running server (gopls + basedpyright) -> appears in "Running in other files" section!
	app.Post(func() {
		tree := w.project.Get()
		gs := &goSession{ready: make(chan struct{}), running: core.NewSignal(w.cx, true)}
		close(gs.ready)
		tree.goService.Set(gs)
		tree.lsp.mu.Lock()
		tree.lsp.statusByServer["basedpyright"] = lsp.StateRunning
		tree.lsp.mu.Unlock()
		tree.lsp.revision.Update(func(n uint64) uint64 { return n + 1 })
	})
	app.WaitFor("id:editor-lsp.section.other >> id:editor-lsp.entry.gopls", uiWait)
	app.WaitFor("id:editor-lsp.section.other >> id:editor-lsp.entry.basedpyright", uiWait)
	if app.Exists("id:editor-lsp.otherEmpty") {
		t.Fatal("otherEmpty should disappear when other servers are running")
	}

	// 5. Click Stop on gopls in "Running in other files" -> stops gopls cleanly and removes it from running other servers!
	app.Press("id:editor-lsp.stop.gopls")
	app.WaitForGone("id:editor-lsp.entry.gopls", uiWait)
	var goStopped bool
	app.Post(func() {
		tree := w.project.Get()
		goStopped = tree.goService.Get() == nil && tree.lsp.isManuallyStopped("gopls")
	})
	app.Settle()
	if !goStopped {
		t.Fatal("clicking Stop on gopls did not stop goService and record manual stop")
	}

	// 6. Click Stop on java-analyzer -> updates state live to Stopped and swaps Stop button to Start button!
	app.Press("id:editor-lsp.stop.java-analyzer")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:editor-lsp.state.java-analyzer") &&
			app.Find("id:editor-lsp.state.java-analyzer").Text == "Stopped"
	})
	app.WaitFor("id:editor-lsp.start.java-analyzer", uiWait)
	if app.Exists("id:editor-lsp.stop.java-analyzer") {
		t.Fatal("Stop button should be replaced by Start button once stopped")
	}

	// 7. Click Start on java-analyzer -> starts real mock java-analyzer back to Running!
	app.Press("id:editor-lsp.start.java-analyzer")
	app.WaitUntil(goLanguageWait, func() bool {
		return app.Exists("id:editor-lsp.state.java-analyzer") &&
			app.Find("id:editor-lsp.state.java-analyzer").Text == "Running"
	})
	app.WaitFor("id:editor-lsp.stop.java-analyzer", uiWait)

	// 8. Click Update on java-analyzer -> installs 2.0.0, restarts cleanly, and clears update indicator!
	app.Press("id:editor-lsp.update.java-analyzer")
	app.WaitUntil(goLanguageWait, func() bool {
		st, err := mgr.State("java-analyzer")
		return err == nil && st.ActiveVersion == "2.0.0"
	})
	app.WaitForGone("id:editor-lsp.update.java-analyzer", uiWait)
	app.WaitForGone("id:editor-lsp.update-dot", uiWait)
	app.WaitUntil(goLanguageWait, func() bool {
		return app.Exists("id:editor-lsp.state.java-analyzer") &&
			app.Find("id:editor-lsp.state.java-analyzer").Text == "Running"
	})

	// 9. Click Restart on java-analyzer -> restarts cleanly back to Running!
	app.Press("id:editor-lsp.restart.java-analyzer")
	app.WaitUntil(goLanguageWait, func() bool {
		return app.Exists("id:editor-lsp.state.java-analyzer") &&
			app.Find("id:editor-lsp.state.java-analyzer").Text == "Running"
	})

	// 10. Click Settings (⚙) on java-analyzer -> opens Settings › Language Servers pre-selected to java-analyzer!
	app.Press("id:editor-lsp.settings.java-analyzer")
	app.WaitForGone("id:editor-lsp.popup", uiWait)
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.languageServers", uiWait)
	var selectedServer string
	app.Post(func() {
		if w.settings != nil && w.settings.languageServerSelected != nil {
			selectedServer = w.settings.languageServerSelected.Get()
		}
	})
	app.Settle()
	if selectedServer != "java-analyzer" {
		t.Fatalf("Settings Language Servers pre-selected = %q, want java-analyzer", selectedServer)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// 11. Switch back to notes.txt while java-analyzer + basedpyright are running -> chip stays visible, top says "No language servers", bottom lists running servers!
	app.Press("role:tab notes.txt")
	app.WaitFor("id:editor-text >> text:plain text file", uiWait)
	app.WaitFor("id:editor-lsp.status", uiWait)
	app.Press("id:editor-lsp.status")
	app.WaitFor("id:editor-lsp.popup", uiWait)
	if got := app.Find("id:editor-lsp.currentEmpty").Text; got != "No language servers" {
		t.Fatalf("currentEmpty on plain text = %q, want No language servers", got)
	}
	app.WaitFor("id:editor-lsp.section.other >> id:editor-lsp.entry.java-analyzer", uiWait)
	app.WaitFor("id:editor-lsp.section.other >> id:editor-lsp.entry.basedpyright", uiWait)
	app.Key("Escape")
	app.WaitForGone("id:editor-lsp.popup", uiWait)

	// 12. Open app.py (basedpyright not installed in mgr) -> Install button visible in popup and installs cleanly!
	app.Post(func() {
		tree := w.project.Get()
		tree.lsp.mu.Lock()
		delete(tree.lsp.statusByServer, "basedpyright")
		tree.lsp.mu.Unlock()
		tree.lsp.revision.Update(func(n uint64) uint64 { return n + 1 })
	})
	app.DoublePress("id:folder-entries >> text:app.py")
	app.WaitFor("id:editor-text >> text:def run", uiWait)
	app.Press("id:editor-lsp.status")
	app.WaitFor("id:editor-lsp.popup", uiWait)
	app.WaitFor("id:editor-lsp.install.basedpyright", uiWait)
	app.Press("id:editor-lsp.install.basedpyright")
	app.WaitUntil(goLanguageWait, func() bool {
		st, err := mgr.State("basedpyright")
		return err == nil && st.ActiveVersion == "1.0.0"
	})
	app.WaitForGone("id:editor-lsp.install.basedpyright", uiWait)
}

func TestLSPStatusPopupButtonsSurviveConcurrentStatusRefresh(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock LSP wrapper requires a Unix-like host")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "app.py", "def run():\n    pass\n")
	writeSearchFixture(t, root, "index.ts", "export const n = 1;\n")
	writeSearchFixture(t, root, "pyproject.toml", "[project]\nname = 'demo'\n[tool.ruff]\nline-length = 100\n")

	v1Body := []byte("#!/bin/sh\necho 1.0.0\n")
	v1Sum := sha256.Sum256(v1Body)
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		_, _ = rw.Write(v1Body)
	}))
	t.Cleanup(srv.Close)

	binDir := t.TempDir()
	pathTools := map[string]string{
		"ruff": makeMockGenericLSPScript(t, binDir, "ruff", "ruff", ""),
	}
	provider := &testLSPReleaseProvider{
		versions: map[string]string{
			"basedpyright": "1.0.0",
			"vtsls":        "1.0.0",
		},
		baseURL:  srv.URL,
		shaByVer: map[string]string{"1.0.0": hex.EncodeToString(v1Sum[:])},
	}
	mgr := toolchain.NewManager(t.TempDir(),
		toolchain.WithHTTPClient(srv.Client()),
		toolchain.WithReleaseProvider(provider),
		toolchain.WithLookPath(func(name string) (string, error) {
			if p, ok := pathTools[name]; ok {
				return p, nil
			}
			return "", errors.New("not found")
		}),
	)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.toolchain = mgr
		w.setProjectTrust(root, true, false)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1040, 720))

	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:app.py", uiWait)

	// Open app.py and open the LSP status popup.
	app.DoublePress("id:folder-entries >> text:app.py")
	app.WaitFor("id:editor-text >> text:def run", uiWait)
	app.WaitFor("id:editor-lsp.status", uiWait)
	app.Press("id:editor-lsp.status")
	app.WaitFor("id:editor-lsp.popup", uiWait)
	app.WaitFor("id:editor-lsp.install.basedpyright", uiWait)
	app.WaitFor("id:editor-lsp.entry.ruff", uiWait)

	// 1. Sibling server state transitions and other-section changes must NOT unmount
	//    basedpyright's Install or Settings button nodes.
	installID := app.Find("id:editor-lsp.install.basedpyright").ID
	settingsID := app.Find("id:editor-lsp.settings.basedpyright").ID
	for _, st := range []lsp.SessionState{lsp.StateStarting, lsp.StateRunning, lsp.StateFailed, lsp.StateRunning} {
		state := st
		app.Post(func() {
			tree := w.project.Get()
			tree.lsp.mu.Lock()
			tree.lsp.statusByServer["ruff"] = state
			tree.lsp.statusByServer["java-analyzer"] = state
			tree.lsp.mu.Unlock()
			tree.lsp.revision.Update(func(n uint64) uint64 { return n + 1 })
		})
		app.Settle()
		if got := app.Find("id:editor-lsp.install.basedpyright").ID; got != installID {
			t.Fatalf("install button remounted during sibling status refresh (%s): got ID %d, want %d", state, got, installID)
		}
		if got := app.Find("id:editor-lsp.settings.basedpyright").ID; got != settingsID {
			t.Fatalf("settings button remounted during sibling status refresh (%s): got ID %d, want %d", state, got, settingsID)
		}
	}

	// 2. Deterministic Issue #16 reproduction: queue an unsettled background OnStateChange
	//    post (exactly like ruff finishing startup) right before Press("id:editor-lsp.install.basedpyright").
	//    During Press, nsgotest blurs the focused popup and settles pending posts before
	//    dispatching EventPress. The Install button must stay mounted and receive the press.
	w.cx.Post(func() {
		tree := w.project.Get()
		if tree == nil || tree.lsp == nil {
			return
		}
		tree.lsp.mu.Lock()
		tree.lsp.statusByServer["ruff"] = lsp.StateStarting
		tree.lsp.mu.Unlock()
		tree.lsp.revision.Update(func(n uint64) uint64 { return n + 1 })
	})
	app.Press("id:editor-lsp.install.basedpyright")
	app.WaitUntil(uiWait, func() bool {
		st, err := mgr.State("basedpyright")
		return err == nil && st.ActiveVersion == "1.0.0"
	})
	app.WaitForGone("id:editor-lsp.install.basedpyright", uiWait)
	if got := app.Find("id:editor-lsp.settings.basedpyright").ID; got != settingsID {
		t.Fatalf("settings button remounted during install lifecycle: got ID %d, want %d", got, settingsID)
	}

	// 3. Clicking Stop on a server while that SAME server transitions Starting -> Running
	//    must keep the Stop button mounted and deliver the click.
	app.Post(func() {
		tree := w.project.Get()
		tree.lsp.mu.Lock()
		tree.lsp.statusByServer["ruff"] = lsp.StateStarting
		tree.lsp.mu.Unlock()
		tree.lsp.revision.Update(func(n uint64) uint64 { return n + 1 })
	})
	app.WaitFor("id:editor-lsp.stop.ruff", uiWait)
	w.cx.Post(func() {
		tree := w.project.Get()
		if tree == nil || tree.lsp == nil {
			return
		}
		tree.lsp.mu.Lock()
		tree.lsp.statusByServer["ruff"] = lsp.StateRunning
		tree.lsp.mu.Unlock()
		tree.lsp.revision.Update(func(n uint64) uint64 { return n + 1 })
	})
	app.Press("id:editor-lsp.stop.ruff")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:editor-lsp.state.ruff") &&
			app.Find("id:editor-lsp.state.ruff").Text == "Stopped"
	})

	// 4. Stress test: concurrent background goroutine posting rapid status ticks while
	//    clicking Install on vtsls in index.ts.
	app.Key("Escape")
	app.WaitForGone("id:editor-lsp.popup", uiWait)
	app.DoublePress("id:folder-entries >> text:index.ts")
	app.WaitFor("id:editor-text >> text:export const n", uiWait)
	app.Press("id:editor-lsp.status")
	app.WaitFor("id:editor-lsp.popup", uiWait)
	app.WaitFor("id:editor-lsp.install.vtsls", uiWait)

	stopTicks := make(chan struct{})
	tickDone := make(chan struct{})
	firstTick := make(chan struct{})
	go func() {
		defer close(tickDone)
		states := []lsp.SessionState{lsp.StateStarting, lsp.StateRunning}
		for i := range 25 {
			select {
			case <-stopTicks:
				return
			default:
				st := states[i%len(states)]
				w.cx.Post(func() {
					tree := w.project.Get()
					if tree == nil || tree.lsp == nil {
						return
					}
					tree.lsp.mu.Lock()
					tree.lsp.statusByServer["java-analyzer"] = st
					tree.lsp.mu.Unlock()
					tree.lsp.revision.Update(func(n uint64) uint64 { return n + 1 })
				})
				if i == 0 {
					close(firstTick)
				}
				time.Sleep(3 * time.Millisecond)
			}
		}
	}()
	<-firstTick
	app.Press("id:editor-lsp.install.vtsls")
	close(stopTicks)
	<-tickDone
	app.WaitUntil(uiWait, func() bool {
		st, err := mgr.State("vtsls")
		return err == nil && st.ActiveVersion == "1.0.0"
	})
	app.WaitForGone("id:editor-lsp.install.vtsls", uiWait)
}

func TestLSPDirectManagedInstallAndIsolation(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "app.py", "def hello():\n    return 1\n")
	writeSearchFixture(t, root, "index.ts", "export const n = 1;\n")

	// Isolate HOME and PATH so no preinstalled language servers are discovered.
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("PATH", t.TempDir())

	// Use default PATH lookup with a local test HTTP server.
	v1Body := []byte("#!/bin/sh\necho 1.0.0\n")
	v1Sum := sha256.Sum256(v1Body)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(v1Body)
	}))
	t.Cleanup(srv.Close)
	provider := &testLSPReleaseProvider{
		versions: map[string]string{
			"basedpyright": "1.0.0",
			"vtsls":        "1.0.0",
		},
		baseURL:  srv.URL,
		shaByVer: map[string]string{"1.0.0": hex.EncodeToString(v1Sum[:])},
	}
	appData := t.TempDir()
	mgr := toolchain.NewManager(appData,
		toolchain.WithHTTPClient(srv.Client()),
		toolchain.WithReleaseProvider(provider),
	)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.toolchain = mgr
		w.settingsPage = languageServersSettingsPage
		w.setProjectTrust(root, true, false)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1040, 720))

	// Fail immediately if Install ever tries to open a directory or file chooser dialog.
	app.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory {
		t.Fatal("Install unexpectedly opened a directory picker dialog")
		return nil
	}
	app.PickFiles = func(nsgotest.FilePick) []core.File {
		t.Fatal("Install unexpectedly opened a file picker dialog")
		return nil
	}

	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:app.py", uiWait)

	// 1. Open Settings > Language Servers: basedpyright is not installed,
	//    and the old mode dropdown must not exist.
	app.Key("mod+,")
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.languageServers", uiWait)
	settings.Press("id:settings.languageServers.row.basedpyright")
	settings.WaitFor("id:settings.languageServers.install", uiWait)
	if settings.Exists("id:settings.languageServers.mode") {
		t.Fatal("obsolete Executable source mode picker should be removed")
	}
	if got := settings.Find("id:settings.languageServers.sourceValue").Text; got != "Not installed" {
		t.Fatalf("basedpyright source with empty PATH = %q, want Not installed", got)
	}

	// 2. Click Install -> installs directly into NativeIDEA's managed tools dir with no picker.
	settings.Press("id:settings.languageServers.install")
	settings.WaitUntil(uiWait, func() bool {
		return settings.Exists("id:settings.languageServers.versionValue") &&
			settings.Find("id:settings.languageServers.versionValue").Text == "1.0.0"
	})
	if got := settings.Find("id:settings.languageServers.sourceValue").Text; got != "IDE-managed" {
		t.Fatalf("basedpyright source after direct install = %q, want IDE-managed", got)
	}
	bpSpec, _ := toolchain.LookupSpec("basedpyright")
	res := mgr.Resolve(bpSpec, toolchain.ResolveOptions{ProjectRoot: root})
	if !res.Found || res.Source != toolchain.SourceIDEManaged || !strings.HasPrefix(res.Path, mgr.ToolsDir()) {
		t.Fatalf("resolved basedpyright after install = %+v, want under %q", res, mgr.ToolsDir())
	}

	// 3. Explicit custom binary path still works and clearing it restores auto-detection.
	customBin := makeFakeExecutable(t, t.TempDir(), "basedpyright-custom")
	settings.Type("id:settings.languageServers.customPath", customBin)
	settings.WaitUntil(uiWait, func() bool {
		return settings.Find("id:settings.languageServers.sourceValue").Text == "Custom"
	})
	settings.Clear("id:settings.languageServers.customPath")
	settings.WaitUntil(uiWait, func() bool {
		return settings.Find("id:settings.languageServers.sourceValue").Text == "IDE-managed"
	})
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// 4. Open index.ts -> open LSP status bar popup -> click Install -> installs directly into managed dir.
	app.DoublePress("id:folder-entries >> text:index.ts")
	app.WaitFor("id:editor-text >> text:export const n", uiWait)
	app.WaitFor("id:editor-lsp.status", uiWait)
	app.Press("id:editor-lsp.status")
	app.WaitFor("id:editor-lsp.install.vtsls", uiWait)
	app.Press("id:editor-lsp.install.vtsls")
	app.WaitUntil(uiWait, func() bool {
		state, err := mgr.State("vtsls")
		return err == nil && state.ActiveVersion == "1.0.0"
	})
	vtslsSpec, _ := toolchain.LookupSpec("vtsls")
	vtslsRes := mgr.Resolve(vtslsSpec, toolchain.ResolveOptions{ProjectRoot: root})
	if !vtslsRes.Found || vtslsRes.Source != toolchain.SourceIDEManaged || !strings.HasPrefix(vtslsRes.Path, mgr.ToolsDir()) {
		t.Fatalf("resolved vtsls after status-bar install = %+v, want under %q", vtslsRes, mgr.ToolsDir())
	}
}

func TestLanguageServerIconCoversCatalog(t *testing.T) {
	for _, spec := range lsp.DefaultCatalog() {
		icon := languageServerIcon(spec)
		if icon == "" {
			t.Fatalf("languageServerIcon(%q) returned empty icon", spec.ID)
		}
		if svg := icon.SVG(false, 16); svg == nil {
			t.Fatalf("languageServerIcon(%q) = %q failed light SVG load", spec.ID, icon)
		}
		if svg := icon.SVG(true, 16); svg == nil {
			t.Fatalf("languageServerIcon(%q) = %q failed dark SVG load", spec.ID, icon)
		}
	}
	cases := map[string]icons.Name{
		"gopls":                       icons.Go,
		"basedpyright":                icons.Python,
		"ruff":                        icons.Python,
		"rust-analyzer":               icons.Name("expui/fileTypes/rust"),
		"clangd":                      icons.Name("expui/fileTypes/cpp"),
		"sourcekit-lsp":               icons.Name("expui/fileTypes/swiftLang"),
		"vtsls":                       icons.Name("expui/fileTypes/typeScript"),
		"vue-language-server":         icons.Name("expui/fileTypes/vue"),
		"svelteserver":                icons.Name("nativeidea/fileTypes/svelte"),
		"tailwindcss-language-server": icons.Name("expui/fileTypes/css"),
		"godot":                       icons.Name("nativeidea/fileTypes/godot"),
		"helm-ls":                     icons.Name("expui/fileTypes/yaml"),
	}
	catalog := lsp.DefaultCatalog()
	for id, want := range cases {
		var found *lsp.ServerSpec
		for i := range catalog {
			if catalog[i].ID == id {
				found = &catalog[i]
				break
			}
		}
		if found == nil {
			t.Fatalf("catalog missing %q", id)
		}
		if got := languageServerIcon(*found); got != want {
			t.Errorf("languageServerIcon(%q) = %q, want %q", id, got, want)
		}
	}
	custom := lsp.ServerSpec{ID: "custom-1", Name: "Custom", Languages: []string{"rust"}}
	if got := languageServerIcon(custom); got != icons.Name("expui/fileTypes/rust") {
		t.Errorf("custom rust icon = %q, want rust", got)
	}
	unknown := lsp.ServerSpec{ID: "custom-2", Name: "Unknown"}
	if got := languageServerIcon(unknown); got != icons.FileCode {
		t.Errorf("custom fallback icon = %q, want %q", got, icons.FileCode)
	}
}

func TestLSPStatusChipUsesClassicJavaIconWithStatusDot(t *testing.T) {
	// 1. Verify lspStatusChipIcon maps Java files, Java language IDs, and other-file Java LSPs
	//    to the full-color classic Java icon (JavaBrand, mono=false), without altering other languages.
	for _, tc := range []struct {
		name     string
		snap     lspStatusSnapshot
		wantIcon icons.Name
		wantMono bool
	}{
		{
			name:     "java file path",
			snap:     lspStatusSnapshot{filePath: "/workspace/src/Main.java", languageID: "java"},
			wantIcon: icons.JavaBrand,
			wantMono: false,
		},
		{
			name:     "java language id without file path",
			snap:     lspStatusSnapshot{languageID: "java"},
			wantIcon: icons.JavaBrand,
			wantMono: false,
		},
		{
			name:     "text file with java server in other files",
			snap:     lspStatusSnapshot{filePath: "/workspace/notes.txt", other: []lspStatusRow{{languages: []string{"java"}}}},
			wantIcon: icons.JavaBrand,
			wantMono: false,
		},
		{
			name:     "python file keeps python icon",
			snap:     lspStatusSnapshot{filePath: "/workspace/app.py", languageID: "python"},
			wantIcon: icons.Python,
			wantMono: false,
		},
		{
			name:     "go file keeps go icon",
			snap:     lspStatusSnapshot{filePath: "/workspace/main.go", languageID: "go"},
			wantIcon: icons.Go,
			wantMono: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gotIcon, gotMono := lspStatusChipIcon(tc.snap)
			if gotIcon != tc.wantIcon || gotMono != tc.wantMono {
				t.Fatalf("lspStatusChipIcon() = (%q, %t), want (%q, %t)", gotIcon, gotMono, tc.wantIcon, tc.wantMono)
			}
		})
	}

	// 2. Verify live status bar renders editor-lsp.status with editor-lsp.icon and editor-lsp.dot intact.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "Main.java", "public class Main {\n    public static void main(String[] args) {}\n}\n")
	mgr, _ := newTestToolchainFixture(t, nil)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.toolchain = mgr
		w.setProjectTrust(root, true, false)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1040, 720))

	app.Post(func() {
		w.setAppearance(islandsDark)
		w.openProject(root)
	})
	app.WaitFor("id:folder-entries >> text:Main.java", uiWait)
	app.DoublePress("id:folder-entries >> text:Main.java")
	app.WaitFor("id:editor-text >> text:public class Main", uiWait)
	app.WaitFor("id:editor-lsp.status", uiWait)
	app.WaitFor("id:editor-lsp.icon", uiWait)
	app.WaitFor("id:editor-lsp.dot", uiWait)

	dot := app.Find("id:editor-lsp.dot")
	if dot.Bounds().Size.Width != 7 || dot.Bounds().Size.Height != 7 {
		t.Fatalf("editor-lsp.dot size = %+v, want 7×7 status indicator", dot.Bounds().Size)
	}
	if dot.Style.Background == 0 {
		t.Fatal("editor-lsp.dot missing status color background")
	}
	takeExecutionScreenshot(t, app, "lsp-status-java-dark")
	app.Post(func() { w.setAppearance(islandsLight) })
	app.WaitFor("id:editor-lsp.dot", uiWait)
	takeExecutionScreenshot(t, app, "lsp-status-java-light")
}
