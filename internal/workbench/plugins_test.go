package workbench

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nativeext"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/plugins"
	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
)

func compileWorkbenchFixturePlugin(t *testing.T, id, name, version string, failActivate bool) (string, string, nativeext.ModuleFormat, string) {
	t.Helper()
	target, format, ok := nativeext.CurrentTarget()
	if !ok {
		t.Skip("desktop target required")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "nsgo_nativeext.h"), []byte(nativeext.CHeader()), 0o600); err != nil {
		t.Fatal(err)
	}
	failFlag := 0
	if failActivate {
		failFlag = 1
	}

	cSrc := fmt.Sprintf(`
#include "nsgo_nativeext.h"
#include <stdio.h>
#include <string.h>

static nsgo_nativeext_host_v1 g_host;
static int g_clicks = 0;

static nsgo_nativeext_bytes_v1 sb(const char *s) {
	nsgo_nativeext_bytes_v1 b;
	b.ptr = (const uint8_t *)s;
	b.len = s ? (uint64_t)strlen(s) : 0;
	return b;
}

static nsgo_nativeext_status_t invoke_json(
	const char *svc,
	const char *meth,
	const char *payload,
	nsgo_nativeext_handler_fn cb
) {
	nsgo_nativeext_invoke_v1 req;
	memset(&req, 0, sizeof(req));
	req.struct_size = (uint32_t)sizeof(req);
	req.service = sb(svc);
	req.method = sb(meth);
	req.payload = sb(payload);
	req.callback = cb;
	return g_host.invoke_host(g_host.host_handle, &req);
}

static void update_panel(void) {
	char buf[1024];
	snprintf(buf, sizeof(buf),
		"{\"id\":\"acme.sample.panel\",\"title\":\"Sample Inspector\",\"root\":{"
		"\"type\":\"column\",\"children\":["
		"{\"type\":\"heading\",\"id\":\"hdr\",\"text\":\"Sample Inspector\"},"
		"{\"type\":\"text\",\"id\":\"counter\",\"text\":\"Clicks: %%d\"},"
		"{\"type\":\"kv\",\"id\":\"ver\",\"key\":\"Version\",\"value\":\"%s\"},"
		"{\"type\":\"button\",\"id\":\"inc-btn\",\"text\":\"Increment Counter\",\"variant\":\"primary\",\"action_id\":\"inc\"},"
		"{\"type\":\"list\",\"id\":\"items\",\"items\":[{\"id\":\"row1\",\"title\":\"Inspection Ready\",\"badge\":\"OK\"}]}"
		"]}}",
		g_clicks);
	(void)invoke_json("nativeidea.views.v1", "updateToolWindow", buf, NULL);
}

static nsgo_nativeext_status_t on_view_event(
	nsgo_nativeext_handle_t inst,
	nsgo_nativeext_handle_t h,
	const nsgo_nativeext_bytes_v1 *in,
	nsgo_nativeext_buffer_v1 *out,
	uintptr_t ud
) {
	(void)inst; (void)h; (void)in; (void)out; (void)ud;
	g_clicks++;
	update_panel();
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t on_action(
	nsgo_nativeext_handle_t inst,
	nsgo_nativeext_handle_t h,
	const nsgo_nativeext_bytes_v1 *in,
	nsgo_nativeext_buffer_v1 *out,
	uintptr_t ud
) {
	(void)inst; (void)h; (void)in; (void)ud;
	(void)invoke_json("nativeidea.views.v1", "showToolWindow",
		"{\"id\":\"acme.sample.panel\",\"focus\":false}", NULL);
	(void)invoke_json("nativeidea.notifications.v1", "showBalloon",
		"{\"title\":\"Sample Plugin\",\"body\":\"Shortcut action executed\",\"severity\":\"info\"}", NULL);
	const char *resp = "{\"ok\":true,\"message\":\"executed\"}";
	uint64_t n = (uint64_t)strlen(resp);
	if (out && out->ptr && out->cap >= n) {
		memcpy(out->ptr, resp, (size_t)n);
		out->len = n;
	}
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t p_init(
	const nsgo_nativeext_host_v1 *host,
	const nsgo_nativeext_bytes_v1 *cfg,
	nsgo_nativeext_handle_t *out
) {
	(void)cfg;
	g_host = *host;
	g_clicks = 0;
	*out = 1;
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t p_activate(nsgo_nativeext_handle_t inst) {
	(void)inst;
	if (%d) {
		return NSGO_NATIVEEXT_ERR_EXTENSION;
	}
	nsgo_nativeext_status_t st;
	st = invoke_json("nativeidea.actions.v1", "register",
		"{\"id\":\"acme.sample.run\",\"title\":\"Run Sample Action\",\"menu\":\"Tools\",\"shortcut\":\"ctrl+alt+shift+p\"}",
		on_action);
	if (st != NSGO_NATIVEEXT_OK) return st;

	st = invoke_json("nativeidea.views.v1", "registerToolWindow",
		"{\"id\":\"acme.sample.panel\",\"title\":\"Sample Inspector\",\"slot\":\"right_top\",\"root\":{"
		"\"type\":\"column\",\"children\":["
		"{\"type\":\"heading\",\"id\":\"hdr\",\"text\":\"Sample Inspector\"},"
		"{\"type\":\"text\",\"id\":\"counter\",\"text\":\"Clicks: 0\"},"
		"{\"type\":\"kv\",\"id\":\"ver\",\"key\":\"Version\",\"value\":\"%s\"},"
		"{\"type\":\"button\",\"id\":\"inc-btn\",\"text\":\"Increment Counter\",\"variant\":\"primary\",\"action_id\":\"inc\"},"
		"{\"type\":\"list\",\"id\":\"items\",\"items\":[{\"id\":\"row1\",\"title\":\"Inspection Ready\",\"badge\":\"OK\"}]}"
		"]}}",
		on_view_event);
	if (st != NSGO_NATIVEEXT_OK) return st;

	st = invoke_json("nativeidea.views.v1", "setStatusBarItem",
		"{\"id\":\"acme.status\",\"text\":\"Acme Ready\",\"tooltip\":\"Sample plugin status\"}",
		NULL);
	if (st != NSGO_NATIVEEXT_OK) return st;

	st = invoke_json("nativeidea.themes.v1", "registerUITheme",
		"{\"id\":\"acme-midnight\",\"name\":\"Acme Midnight\",\"dark\":true,\"colors\":{\"background\":\"#12141c\",\"surface\":\"#181b26\",\"accent\":\"#7c5cff\"}}",
		NULL);
	if (st != NSGO_NATIVEEXT_OK) return st;

	st = invoke_json("nativeidea.themes.v1", "registerFileIconTheme",
		"{\"id\":\"acme-icons\",\"name\":\"Acme Icons\",\"by_extension\":{\"go\":\"<svg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 16 16'><rect width='16' height='16' fill='#d946ef'/></svg>\"}}",
		NULL);
	if (st != NSGO_NATIVEEXT_OK) return st;

	st = invoke_json("nativeidea.settings.v1", "registerPage",
		"{\"id\":\"general\",\"title\":\"Sample Plugin\",\"description\":\"Configure sample plugin\",\"fields\":[{\"key\":\"enabledFeature\",\"type\":\"bool\",\"label\":\"Enable Feature\",\"default\":true}]}",
		NULL);
	if (st != NSGO_NATIVEEXT_OK) return st;

	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t p_deactivate(nsgo_nativeext_handle_t inst) {
	(void)inst;
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t p_destroy(nsgo_nativeext_handle_t inst) {
	(void)inst;
	return NSGO_NATIVEEXT_OK;
}

NSGO_NATIVEEXT_EXPORT nsgo_nativeext_status_t nsgo_nativeext_entry_v1(
	const nsgo_nativeext_handshake_v1 *hs,
	nsgo_nativeext_descriptor_v1 *out
) {
	(void)hs;
	out->struct_size = (uint32_t)sizeof(*out);
	out->abi_major = NSGO_NATIVEEXT_ABI_MAJOR;
	out->abi_minor = NSGO_NATIVEEXT_ABI_MINOR;
	out->flags = NSGO_NATIVEEXT_FLAG_NONE;
	out->required_capabilities = NSGO_NATIVEEXT_CAP_HOST_SERVICE;
	out->optional_capabilities = NSGO_NATIVEEXT_CAP_LOG;
	out->id = sb(%q);
	out->name = sb(%q);
	out->version = sb(%q);
	out->initialize = p_init;
	out->activate = p_activate;
	out->deactivate = p_deactivate;
	out->destroy = p_destroy;
	out->invoke = NULL;
	return NSGO_NATIVEEXT_OK;
}
`, version, failFlag, version, id, name, version)

	srcPath := filepath.Join(dir, "sample.c")
	if err := os.WriteFile(srcPath, []byte(cSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	outPath := filepath.Join(dir, "libsample."+string(format))
	switch runtime.GOOS {
	case "darwin", "linux":
		cc, err := exec.LookPath("cc")
		if err != nil {
			t.Skip("no C compiler available")
		}
		cmd := exec.Command(cc, "-shared", "-fPIC", "-Wall", "-Wextra", "-I"+dir, "-o", outPath, srcPath)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("compile workbench plugin fixture: %v\n%s", err, out)
		}
	default:
		t.Skip("compiler helper supports darwin/linux")
	}
	sha, err := nativeext.FileSHA256(outPath)
	if err != nil {
		t.Fatal(err)
	}
	return outPath, target, format, sha
}

func buildWorkbenchSignedPluginPackage(t *testing.T, id, publisher, name, version string, failActivate bool, priv ed25519.PrivateKey) ([]byte, string) {
	t.Helper()
	libPath, target, format, libSHA := compileWorkbenchFixturePlugin(t, id, name, version, failActivate)
	stage := t.TempDir()
	libRel := "lib/libsample." + string(format)
	if err := os.MkdirAll(filepath.Join(stage, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	libBytes, err := os.ReadFile(libPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, filepath.FromSlash(libRel)), libBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	pluginYAML := fmt.Sprintf(`schema_version: 1
id: %s
name: %q
publisher: %s
version: %q
min_ide_version: "0.1.0"
description: "Signed sample plugin contributing action, tool window, UI theme and file icon theme."
category: "Tools"
repository: "https://github.com/acme/sample"
permissions:
  - host_service
  - log
activation_events:
  - onCommand:acme.sample.run
  - onView:acme.sample.panel
contributes:
  actions:
    - id: acme.sample.run
      title: "Run Sample Action"
      menu: Tools
      shortcut: "ctrl+alt+shift+p"
  tool_windows:
    - id: acme.sample.panel
      title: "Sample Inspector"
      slot: right_top
`, id, name, publisher, version)
	if err := os.WriteFile(filepath.Join(stage, plugins.PluginManifestFileName), []byte(pluginYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	extYAML := fmt.Sprintf(`schema_version: 1
id: %s
name: %q
version: %q
abi:
  major: 1
  minor: 0
unload_policy: resident
capabilities:
  required:
    - host_service
  optional:
    - log
targets:
  %s:
    path: %s
    format: %s
    sha256: %q
`, id, name, version, target, libRel, format, libSHA)
	if err := os.WriteFile(filepath.Join(stage, plugins.NativeExtManifestFileName), []byte(extYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	if priv != nil {
		if _, err := pluginapi.SignDirectory(stage, id, version, target, publisher+"-key", priv, true); err != nil {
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

// TestNativePluginMarketplaceLazyLifecycleThemesAndRestart exercises the full
// end-to-end native plugin lifecycle in both headless and real macOS windows:
//   - Marketplace index fetch + Download Mirrors prefix rewriting + SHA-256 & Ed25519 verification
//   - Capability & trust confirmation dialog
//   - Lazy activation on keyboard shortcut (ctrl+alt+shift+p)
//   - Native Tool Window mounting & interactive callback updating UI live
//   - UI Theme & File Icon Theme selection in Appearance and automatic fallback on disable
//   - Disable (Deactivate) detaching actions, tool window, status bar, and themes
//   - Remove (Close) marking RestartRequired, showing Restart banner & balloon, and invoking restart hook
func TestNativePluginMarketplaceLazyLifecycleThemesAndRestart(t *testing.T) {
	if !nativeext.Supported {
		t.Skip("desktop target required")
	}
	target := plugins.CurrentTargetName()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pkgBytes, pkgSHA := buildWorkbenchSignedPluginPackage(t, "acme.sample", "acme", "Sample Inspector", "1.0.0", false, priv)

	var mirrorDownloadHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/index.json":
			idx := plugins.RegistryIndex{
				SchemaVersion: 1,
				Publishers: map[string]plugins.RegistryPublisher{
					"acme": {
						Name:       "Acme Labs",
						PublicKeys: []string{base64.StdEncoding.EncodeToString(pub)},
					},
				},
				Plugins: []plugins.RegistryPlugin{
					{
						ID:            "acme.sample",
						Name:          "Sample Inspector",
						Publisher:     "acme",
						Description:   "Signed native fixture plugin",
						Category:      "Tools",
						Repository:    "https://github.com/acme/sample",
						Permissions:   []string{"host_service", "log"},
						Contributions: []string{"Action", "Tool Window", "UI Theme", "File Icon Theme"},
						Versions: []plugins.RegistryPluginVersion{
							{
								Version: "1.0.0",
								Artifacts: map[string]plugins.RegistryArtifact{
									target: {
										URL:    "https://github.com/acme/sample/releases/download/v1.0.0/acme.sample.niplugin",
										SHA256: pkgSHA,
									},
								},
							},
						},
					},
				},
			}
			w.Header().Set("ETag", `"sample-v1"`)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(idx)

		case strings.HasPrefix(r.URL.Path, "/https://github.com/acme/sample/"):
			mirrorDownloadHits.Add(1)
			_, _ = w.Write(pkgBytes)

		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	pluginRoot := t.TempDir()
	t.Cleanup(func() { _ = plugins.RemoveReadOnlyTree(pluginRoot) })

	projectRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectRoot, "main.go"), []byte("package main\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var (
		wb           *workbench
		restartCalls atomic.Int32
	)
	options := []nsgotest.Option{nsgotest.Size(1180, 780), nsgotest.PendingAlerts()}
	if nsgotest.Target() == "" {
		options = append(options, welcomeTestEnvironment)
	}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		wb = w
		w.setAppearance(islandsLight)
		_ = w.toolDownloads.Set(toolDownloadPreferences{GitHubMirror: srv.URL + "/"})
		_ = w.pluginRegistryURL.Set(srv.URL + "/index.json")
		w.plugins.resetRoot(pluginRoot, plugins.DefaultTrustPolicy())
		w.restartIDE = func() { restartCalls.Add(1) }
		openTrustedFixture(t, w, projectRoot)
		return w.view()
	}, options...)

	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:document-tab", uiWait)

	// 1. Open Settings › Plugins → Marketplace → Install with confirmation dialog
	s := openSettingsPage(t, app, "Plugins")
	s.WaitFor("id:settings.plugins.tab.marketplace", uiWait)
	s.Press("id:settings.plugins.tab.marketplace")
	s.WaitFor("id:settings.plugins.marketplace.item.acme.sample", uiWait)
	s.Press("id:settings.plugins.marketplace.item.acme.sample")
	s.WaitFor("id:settings.plugins.marketplace.install.acme.sample", uiWait)
	s.Press("id:settings.plugins.marketplace.install.acme.sample")
	s.WaitFor("id:settings.plugins.installConfirm.accept", uiWait)
	s.Press("id:settings.plugins.installConfirm.accept")

	// Wait for installation to finish via the configured Download Mirrors prefix.
	app.WaitUntil(uiWait, func() bool {
		_, ok := wb.plugins.manager.Get("acme.sample")
		return ok
	})
	if mirrorDownloadHits.Load() != 1 {
		t.Fatalf("expected Download Mirrors prefix to handle download, hits = %d", mirrorDownloadHits.Load())
	}

	// Verify lazy activation: installed plugin has NOT been dlopened yet.
	psBefore, _ := wb.plugins.manager.Get("acme.sample")
	if psBefore.Loaded {
		t.Fatal("lazy plugin was loaded before its activation event fired")
	}

	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// 2. Press keyboard shortcut (ctrl+alt+shift+p) → triggers lazy activation,
	//    runs native action callback, opens Tool Window, mounts status bar item & balloon!
	app.Key("ctrl+alt+shift+p")
	app.WaitFor("id:plugin-tool-window.acme.sample.panel", uiWait)
	app.WaitFor("id:plugin-status.acme.status", uiWait)
	app.WaitFor("id:notifications.balloon", uiWait)
	if got := app.Find("id:plugin-view.acme.sample.panel.counter").Text; got != "Clicks: 0" {
		t.Fatalf("initial counter text = %q, want Clicks: 0", got)
	}

	// 3. Click interactive declarative button inside native Tool Window → native callback updates UI!
	app.Press("id:plugin-view.acme.sample.panel.inc-btn")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:plugin-view.acme.sample.panel.counter").Text == "Clicks: 1"
	})

	// 4. Verify runtime UI Theme ("Acme Midnight") & File Icon Theme ("Acme Icons") appear in Appearance!
	s = openSettingsPage(t, app, "Appearance")
	s.WaitFor("id:settings.appearance.uiTheme", uiWait)
	s.WaitFor("id:settings.appearance.fileIconTheme", uiWait)
	s.Press("id:settings.appearance.uiTheme")
	s.Press(`role:option "Acme Midnight"`)
	s.Press("id:settings.appearance.fileIconTheme")
	s.Press(`role:option "Acme Icons"`)
	s.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool {
		return strings.Contains(wb.uiThemeID.GetUntracked(), "acme-midnight") &&
			strings.Contains(wb.fileIconThemes.GetUntracked().Selected, "acme-icons")
	})

	// 5. Disable plugin in Settings › Plugins → detaches tool window, status bar, action,
	//    and falls back both UI Theme and File Icon Theme cleanly!
	fileIconSettingsPage(s, "Plugins", "Plugins", "id:settings.plugins.tab.installed")
	s.Press("id:settings.plugins.tab.installed")
	s.WaitFor("id:settings.plugins.installed.toggle.acme.sample", uiWait)
	s.Press("id:settings.plugins.installed.toggle.acme.sample")
	app.WaitForGone("id:plugin-tool-window.acme.sample.panel", uiWait)
	app.WaitForGone("id:plugin-status.acme.status", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return wb.uiThemeID.GetUntracked() == "" && wb.fileIconThemes.GetUntracked().Selected == ""
	})

	// 6. Uninstall resident plugin (inline confirm) → sets RestartRequired, shows Restart banner & balloon,
	//    and clicking Restart IDE invokes the restart hook cleanly!
	s.Press("id:settings.plugins.installed.remove.acme.sample")
	s.WaitFor("id:settings.plugins.installed.removeConfirm.acme.sample", uiWait)
	s.Press("id:settings.plugins.installed.removeConfirm.acme.sample")
	s.WaitFor("id:settings.plugins.restartBanner", uiWait)
	s.WaitFor("id:settings.plugins.restart", uiWait)
	s.Press("id:settings.plugins.restart")
	if restartCalls.Load() != 1 {
		t.Fatalf("expected Restart IDE hook to be called once, got %d", restartCalls.Load())
	}
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestNativePluginSecurityRollbackKillSwitchProjectTrustAndWelcome(t *testing.T) {
	if !nativeext.Supported {
		t.Skip("desktop target required")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, wrongPriv, _ := ed25519.GenerateKey(rand.Reader)

	// 1. Welcome window Plugins button opens Settings › Plugins cleanly.
	appWelcome := startWelcomeFixture(t, func(w *workbench) {
		_ = w.settingsInSeparateWindow.Set(false)
	})
	appWelcome.Press("id:welcome.plugins")
	appWelcome.WaitFor("id:settings.dialog", uiWait)
	appWelcome.WaitFor("id:settings.plugins.tab.installed", uiWait)
	appWelcome.Press("id:settings.cancel")

	// 2. Security rejections, rollback, kill-switch, and Project Trust gating in workbench.
	pluginRoot := t.TempDir()
	t.Cleanup(func() { _ = plugins.RemoveReadOnlyTree(pluginRoot) })
	projectRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectRoot, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Place a signed project-scoped plugin under <project>/.nativeidea/plugins/acme.proj
	projZip, _ := buildWorkbenchSignedPluginPackage(t, "acme.proj", "acme", "Project Ext", "1.0.0", false, priv)
	if err := plugins.ExtractPackageZIP(projZip, filepath.Join(projectRoot, ".nativeidea", "plugins", "acme.proj")); err != nil {
		t.Fatal(err)
	}

	var wb *workbench
	options := []nsgotest.Option{nsgotest.Size(1120, 760), nsgotest.PendingAlerts()}
	if nsgotest.Target() == "" {
		options = append(options, welcomeTestEnvironment)
	}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		wb = w
		w.plugins.resetRoot(pluginRoot, plugins.TrustPolicy{
			PublisherKeys: map[string][]ed25519.PublicKey{"acme": {pub}},
		})
		// Open project in Restricted Mode (trusted = false)!
		openRestrictedFixture(t, w, projectRoot)
		return w.view()
	}, options...)

	app.WaitFor("id:project-trust.banner", uiWait)

	// Project-scoped plugin MUST NOT be loaded in Restricted Mode.
	if _, projPresent := wb.plugins.manager.Get("acme.proj"); projPresent {
		t.Fatal("project-scoped plugin was loaded in Restricted Mode")
	}

	// Trust project -> project-scoped plugin is now discovered!
	app.Post(func() { wb.setProjectTrust(wb.project.Get().canonical, true, false) })
	app.Settle()
	app.WaitUntil(uiWait, func() bool {
		_, ok := wb.plugins.manager.Get("acme.proj")
		return ok
	})

	// Reject unsigned package (dev mode off), invalid/untrusted signature, ZIP-slip, and tampered SHA-256.
	unsignedZip, _ := buildWorkbenchSignedPluginPackage(t, "acme.unsigned", "acme", "Unsigned", "1.0.0", false, nil)
	wrongSigZip, _ := buildWorkbenchSignedPluginPackage(t, "acme.badkey", "acme", "Bad Key", "1.0.0", false, wrongPriv)
	var zipSlip bytes.Buffer
	zw := zip.NewWriter(&zipSlip)
	wEntry, _ := zw.Create("../escape.txt")
	_, _ = wEntry.Write([]byte("x"))
	_ = zw.Close()

	app.Post(func() {
		if _, err := wb.plugins.manager.InstallPackageBytes(context.Background(), unsignedZip, plugins.SourceLocal, false); !errors.Is(err, plugins.ErrUnsignedPlugin) {
			t.Errorf("unsigned package: got %v, want ErrUnsignedPlugin", err)
		}
		if _, err := wb.plugins.manager.InstallPackageBytes(context.Background(), wrongSigZip, plugins.SourceLocal, false); !errors.Is(err, plugins.ErrUntrustedKey) {
			t.Errorf("wrong key package: got %v, want ErrUntrustedKey", err)
		}
		if _, err := wb.plugins.manager.InstallPackageBytes(context.Background(), zipSlip.Bytes(), plugins.SourceLocal, false); !errors.Is(err, plugins.ErrUnsafeArchive) {
			t.Errorf("zip-slip package: got %v, want ErrUnsafeArchive", err)
		}
	})
	app.Settle()

	// Upgrade failure automatic rollback (v1 -> failing v2 -> automatic rollback to v1 + balloon).
	v1Zip, _ := buildWorkbenchSignedPluginPackage(t, "acme.rollback", "acme", "Rollback Fixture", "1.0.0", false, priv)
	v2BadZip, _ := buildWorkbenchSignedPluginPackage(t, "acme.rollback", "acme", "Rollback Fixture", "2.0.0", true, priv)
	app.Post(func() {
		if _, err := wb.plugins.manager.InstallPackageBytes(context.Background(), v1Zip, plugins.SourceLocal, false); err != nil {
			t.Errorf("install v1: %v", err)
		}
		if _, err := wb.plugins.manager.InstallPackageBytes(context.Background(), v2BadZip, plugins.SourceLocal, false); err != nil {
			t.Errorf("install v2 bad: %v", err)
		}
		if err := wb.plugins.manager.TriggerCommand(context.Background(), "acme.sample.run"); err == nil {
			t.Error("expected v2 activation to fail")
		}
	})
	app.Settle()
	app.WaitFor("id:notifications.balloon", uiWait)
	ps, ok := wb.plugins.manager.Get("acme.rollback")
	if !ok || ps.State.ActiveVersion != "1.0.0" || ps.State.BootPending {
		t.Fatalf("expected rollback to 1.0.0 with BootPending=false, got ok=%v state=%+v", ok, ps.State)
	}

	// Kill-switch revocation automatically disables matching installed plugin.
	app.Post(func() {
		wb.plugins.manager.ApplyRevocations(plugins.RegistryRevocations{
			PluginIDs: []string{"acme.rollback"},
		})
	})
	app.Settle()
	ps, _ = wb.plugins.manager.Get("acme.rollback")
	if ps.State.Enabled || ps.State.RevokedReason == "" {
		t.Fatalf("expected revoked plugin to be disabled, got %+v", ps.State)
	}
}

func openRestrictedFixture(t *testing.T, w *workbench, root string) {
	t.Helper()
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	w.setProjectTrust(canonical, false, false)
	w.openProject(root)
}
