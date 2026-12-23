package workbench

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nativeext"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/plugins"
)

// compileViewsV040BridgePlugin compiles a generic nativeext v1 C shared library
// that forwards arbitrary host-service invocations from Go tests over the real
// C-ABI and records every ViewEvent callback payload for verification.
func compileViewsV040BridgePlugin(t *testing.T, id, name, version string) (string, string, nativeext.ModuleFormat, string) {
	t.Helper()
	target, format, ok := nativeext.CurrentTarget()
	if !ok {
		t.Skip("nativeext unsupported on this target")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "nsgo_nativeext.h"), []byte(nativeext.CHeader()), 0o600); err != nil {
		t.Fatal(err)
	}
	cSrc := fmt.Sprintf(`
#include "nsgo_nativeext.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static nsgo_nativeext_host_v1 g_host;

#define MAX_EVENTS 256
static char *g_events[MAX_EVENTS];
static int g_event_count = 0;

static nsgo_nativeext_bytes_v1 sb(const char *s) {
	nsgo_nativeext_bytes_v1 b;
	b.ptr = (const uint8_t *)s;
	b.len = s ? (uint64_t)strlen(s) : 0;
	return b;
}

static void clear_events(void) {
	for (int i = 0; i < g_event_count; i++) {
		free(g_events[i]);
		g_events[i] = NULL;
	}
	g_event_count = 0;
}

static nsgo_nativeext_status_t on_event(
	nsgo_nativeext_handle_t inst,
	nsgo_nativeext_handle_t h,
	const nsgo_nativeext_bytes_v1 *in,
	nsgo_nativeext_buffer_v1 *out,
	uintptr_t ud
) {
	(void)inst; (void)h; (void)out; (void)ud;
	if (in && in->ptr && in->len > 0 && g_event_count < MAX_EVENTS) {
		char *copy = (char *)malloc((size_t)in->len + 1);
		if (copy) {
			memcpy(copy, in->ptr, (size_t)in->len);
			copy[in->len] = '\0';
			g_events[g_event_count++] = copy;
		}
	}
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t write_buf(nsgo_nativeext_buffer_v1 *out, const char *s, size_t n) {
	if (!out) return NSGO_NATIVEEXT_OK;
	out->len = (uint64_t)n;
	if (out->cap < (uint64_t)n) return NSGO_NATIVEEXT_ERR_BUFFER_TOO_SMALL;
	if (n > 0 && out->ptr) memcpy(out->ptr, s, n);
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t p_init(
	const nsgo_nativeext_host_v1 *host,
	const nsgo_nativeext_bytes_v1 *cfg,
	nsgo_nativeext_handle_t *out
) {
	(void)cfg;
	g_host = *host;
	clear_events();
	*out = 1;
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t p_activate(nsgo_nativeext_handle_t inst) {
	(void)inst;
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t p_deactivate(nsgo_nativeext_handle_t inst) {
	(void)inst;
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t p_destroy(nsgo_nativeext_handle_t inst) {
	(void)inst;
	clear_events();
	return NSGO_NATIVEEXT_OK;
}

/*
 * invoke commands:
 *  - "drain": returns JSON array of recorded ViewEvent payloads and clears buffer.
 *  - "call": payload is "<service>\n<method>\n<use_cb:0|1>\n<json>"
 *            returns {"status":N,"handle":H,"output":<raw-or-null>}
 */
static nsgo_nativeext_status_t p_invoke(
	nsgo_nativeext_handle_t inst,
	const nsgo_nativeext_bytes_v1 *method,
	const nsgo_nativeext_bytes_v1 *in,
	nsgo_nativeext_buffer_v1 *out
) {
	(void)inst;
	if (method && method->ptr && method->len == 5 && memcmp(method->ptr, "drain", 5) == 0) {
		size_t total = 2;
		for (int i = 0; i < g_event_count; i++) {
			total += strlen(g_events[i]) + 1;
		}
		char *buf = (char *)malloc(total + 16);
		if (!buf) return NSGO_NATIVEEXT_ERR_EXTENSION;
		size_t pos = 0;
		buf[pos++] = '[';
		for (int i = 0; i < g_event_count; i++) {
			if (i > 0) buf[pos++] = ',';
			size_t n = strlen(g_events[i]);
			memcpy(buf + pos, g_events[i], n);
			pos += n;
		}
		buf[pos++] = ']';
		buf[pos] = '\0';
		nsgo_nativeext_status_t st = write_buf(out, buf, pos);
		free(buf);
		if (st == NSGO_NATIVEEXT_OK) {
			clear_events();
		}
		return st;
	}

	if (method && method->ptr && method->len == 4 && memcmp(method->ptr, "call", 4) == 0) {
		if (!in || !in->ptr || in->len == 0) return NSGO_NATIVEEXT_ERR_INVALID_ARG;
		char *raw = (char *)malloc((size_t)in->len + 1);
		if (!raw) return NSGO_NATIVEEXT_ERR_EXTENSION;
		memcpy(raw, in->ptr, (size_t)in->len);
		raw[in->len] = '\0';

		char *nl1 = strchr(raw, '\n');
		if (!nl1) { free(raw); return NSGO_NATIVEEXT_ERR_INVALID_ARG; }
		*nl1 = '\0';
		char *nl2 = strchr(nl1 + 1, '\n');
		if (!nl2) { free(raw); return NSGO_NATIVEEXT_ERR_INVALID_ARG; }
		*nl2 = '\0';
		char *nl3 = strchr(nl2 + 1, '\n');
		if (!nl3) { free(raw); return NSGO_NATIVEEXT_ERR_INVALID_ARG; }
		*nl3 = '\0';

		const char *svc = raw;
		const char *meth = nl1 + 1;
		int use_cb = atoi(nl2 + 1);
		const char *payload = nl3 + 1;

		uint8_t resp_buf[16384];
		nsgo_nativeext_buffer_v1 resp;
		memset(&resp, 0, sizeof(resp));
		resp.ptr = resp_buf;
		resp.cap = sizeof(resp_buf) - 1;

		nsgo_nativeext_invoke_v1 req;
		memset(&req, 0, sizeof(req));
		req.struct_size = (uint32_t)sizeof(req);
		req.service = sb(svc);
		req.method = sb(meth);
		req.payload = sb(payload);
		req.output = &resp;
		if (use_cb) {
			req.callback = on_event;
		}
		nsgo_nativeext_status_t st = g_host.invoke_host(g_host.host_handle, &req);
		nsgo_nativeext_handle_t out_handle = req.out_handle;
		size_t rlen = (size_t)resp.len;
		if (rlen >= sizeof(resp_buf)) rlen = sizeof(resp_buf) - 1;
		resp_buf[rlen] = '\0';

		char *out_json = (char *)malloc(rlen + 128);
		if (!out_json) { free(raw); return NSGO_NATIVEEXT_ERR_EXTENSION; }
		int n;
		if (st == NSGO_NATIVEEXT_OK && rlen > 0 && (resp_buf[0] == '{' || resp_buf[0] == '[')) {
			n = snprintf(out_json, rlen + 128, "{\"status\":%%d,\"handle\":%%llu,\"output\":%%s}",
				(int)st, (unsigned long long)out_handle, (const char *)resp_buf);
		} else {
			n = snprintf(out_json, rlen + 128, "{\"status\":%%d,\"handle\":%%llu}",
				(int)st, (unsigned long long)out_handle);
		}
		free(raw);
		nsgo_nativeext_status_t wst = write_buf(out, out_json, (size_t)n);
		free(out_json);
		return wst;
	}

	return NSGO_NATIVEEXT_ERR_NOT_FOUND;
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
	out->invoke = p_invoke;
	return NSGO_NATIVEEXT_OK;
}
`, id, name, version)

	srcPath := filepath.Join(dir, "views_bridge.c")
	if err := os.WriteFile(srcPath, []byte(cSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	outPath := filepath.Join(dir, "libviewsbridge."+string(format))
	switch runtime.GOOS {
	case "darwin", "linux":
		cc, err := exec.LookPath("cc")
		if err != nil {
			t.Skip("no C compiler available")
		}
		cmd := exec.Command(cc, "-shared", "-fPIC", "-Wall", "-Wextra", "-I"+dir, "-o", outPath, srcPath)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("compile views bridge fixture: %v\n%s", err, out)
		}
	default:
		t.Skip("C bridge compiler helper supports darwin/linux")
	}
	sha, err := nativeext.FileSHA256(outPath)
	if err != nil {
		t.Fatal(err)
	}
	return outPath, target, format, sha
}

func buildViewsV040BridgePackage(t *testing.T, id string, priv ed25519.PrivateKey) []byte {
	t.Helper()
	libPath, target, format, libSHA := compileViewsV040BridgePlugin(t, id, "Views v0.4.0 Bridge", "1.0.0")
	stageDir := t.TempDir()
	libName := filepath.Base(libPath)
	if err := os.MkdirAll(filepath.Join(stageDir, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	libBytes, err := os.ReadFile(libPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageDir, "lib", libName), libBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	pluginYAML := fmt.Sprintf(`schema_version: 1
id: %s
name: "Views v0.4.0 Bridge"
publisher: acme
version: "1.0.0"
min_ide_version: "0.1.0"
permissions:
  - host_service
activation_events:
  - onStartup
`, id)
	extYAML := fmt.Sprintf(`schema_version: 1
id: %s
name: "Views v0.4.0 Bridge"
version: "1.0.0"
abi:
  major: 1
  minor: 0
unload_policy: resident
capabilities:
  required:
    - host_service
targets:
  %s:
    path: lib/%s
    format: %s
    sha256: %q
`, id, target, libName, format, libSHA)
	if err := os.WriteFile(filepath.Join(stageDir, "nativeidea-plugin.yaml"), []byte(pluginYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageDir, "nativeext.yaml"), []byte(extYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := pluginapi.SignDirectory(stageDir, id, "1.0.0", target, "acme-k1", priv, true); err != nil {
		t.Fatal(err)
	}
	pkgBytes, err := pluginapi.BuildPackageZIP(stageDir)
	if err != nil {
		t.Fatal(err)
	}
	return pkgBytes
}

type bridgeCallResult struct {
	Status int             `json:"status"`
	Handle uint64          `json:"handle"`
	Output json.RawMessage `json:"output"`
}

func startViewsV040BridgeHost(t *testing.T, pluginIDs ...string) (*nsgotest.App, *workbench, func(pluginID, service, method string, useCB bool, payload any) bridgeCallResult, func(pluginID string) []pluginapi.ViewEvent) {
	t.Helper()
	if !nativeext.Supported {
		t.Skip("desktop target required")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pkgs := make([][]byte, 0, len(pluginIDs))
	for _, id := range pluginIDs {
		pkgs = append(pkgs, buildViewsV040BridgePackage(t, id, priv))
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pluginRoot := filepath.Join(t.TempDir(), "plugins")
	t.Cleanup(func() { _ = plugins.RemoveReadOnlyTree(pluginRoot) })

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsLight)
		w.setProjectTrust(root, true, false)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1280, 820))

	policy := plugins.TrustPolicy{
		AllowUnverified: true,
		PublisherKeys:   map[string][]ed25519.PublicKey{"acme": {pub}},
	}
	app.Post(func() {
		w.plugins.resetRoot(pluginRoot, policy)
		for _, pkg := range pkgs {
			if _, err := w.plugins.manager.InstallPackageBytes(context.Background(), pkg, plugins.SourceLocal, false); err != nil {
				t.Errorf("InstallPackageBytes failed: %v", err)
				return
			}
		}
		w.openProject(root)
	})
	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	app.WaitUntil(uiWait, func() bool {
		if w.project.Get() == nil || !w.project.Get().trusted.Get() {
			return false
		}
		for _, id := range pluginIDs {
			if findLoadedExtension(w.plugins.host, id) == nil {
				return false
			}
		}
		return true
	})

	callHost := func(pluginID, service, method string, useCB bool, payload any) bridgeCallResult {
		t.Helper()
		rawJSON, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal %s.%s: %v", service, method, err)
		}
		cbFlag := 0
		if useCB {
			cbFlag = 1
		}
		reqStr := fmt.Sprintf("%s\n%s\n%d\n%s", service, method, cbFlag, string(rawJSON))
		var (
			res     bridgeCallResult
			callErr error
			done    bool
		)
		app.Post(func() {
			defer func() { done = true }()
			ext := findLoadedExtension(w.plugins.host, pluginID)
			if ext == nil {
				callErr = fmt.Errorf("extension %s not loaded", pluginID)
				return
			}
			out, err := ext.Invoke("call", []byte(reqStr))
			if err != nil {
				callErr = err
				return
			}
			callErr = json.Unmarshal(out, &res)
		})
		app.WaitUntil(uiWait, func() bool { return done })
		if callErr != nil {
			t.Fatalf("bridge call %s.%s failed: %v", service, method, callErr)
		}
		return res
	}

	drainEvents := func(pluginID string) []pluginapi.ViewEvent {
		t.Helper()
		var (
			events  []pluginapi.ViewEvent
			callErr error
			done    bool
		)
		app.Post(func() {
			defer func() { done = true }()
			ext := findLoadedExtension(w.plugins.host, pluginID)
			if ext == nil {
				callErr = fmt.Errorf("extension %s not loaded", pluginID)
				return
			}
			out, err := ext.Invoke("drain", nil)
			if err != nil {
				callErr = err
				return
			}
			callErr = json.Unmarshal(out, &events)
		})
		app.WaitUntil(uiWait, func() bool { return done })
		if callErr != nil {
			t.Fatalf("drain events failed: %v", callErr)
		}
		return events
	}

	return app, w, callHost, drainEvents
}

// TestPluginViewsV040HelpersAndIcons verifies database icon mapping, tree
// flattening, and structural shape hashing on all platforms without needing cc.
func TestPluginViewsV040HelpersAndIcons(t *testing.T) {
	if got := parsePluginIcon("database"); got != icons.ToolDatabase {
		t.Fatalf("parsePluginIcon(database) = %q, want %q", got, icons.ToolDatabase)
	}
	if svg := icons.ToolDatabase.SVG(false, 16); svg == nil {
		t.Fatal("icons.ToolDatabase.SVG(light) returned nil")
	}
	if svg := icons.ToolDatabase.SVG(true, 20); svg == nil {
		t.Fatal("icons.ToolDatabase.SVG(dark) returned nil")
	}
	if got := parsePluginIconOptional(""); got != "" {
		t.Fatalf("parsePluginIconOptional(empty) = %q, want empty", got)
	}

	// Verify flattenPluginListItems respects Expanded and HasChildren.
	items := []pluginapi.ViewListItem{
		{
			ID:          "db-1",
			Title:       "Prod",
			HasChildren: true,
			Expanded:    false,
			Children:    []pluginapi.ViewListItem{{ID: "tbl-1", Title: "users"}},
		},
		{
			ID:       "db-2",
			Title:    "Dev",
			Expanded: true,
			Children: []pluginapi.ViewListItem{{ID: "tbl-2", Title: "orders"}},
		},
	}
	flat := flattenPluginListItems(items, true)
	if len(flat) != 3 {
		t.Fatalf("flattenPluginListItems len = %d, want 3 (db-1, db-2, tbl-2)", len(flat))
	}
	if flat[0].item.ID != "db-1" || !flat[0].hasKids || flat[1].item.ID != "db-2" || flat[2].item.ID != "tbl-2" || flat[2].depth != 1 {
		t.Fatalf("unexpected flattened items: %+v", flat)
	}

	// Verify computePluginViewShape ignores text/value/items/active_tab changes so inputs stay mounted.
	n1 := pluginapi.ViewNode{
		ID: "col", Type: pluginapi.NodeColumn,
		Children: []pluginapi.ViewNode{
			{ID: "in", Type: pluginapi.NodeInput, Value: "a"},
			{ID: "txt", Type: pluginapi.NodeText, Text: "old"},
			{ID: "tabs", Type: pluginapi.NodeTabs, ActiveTab: "t1", Tabs: []pluginapi.ViewTab{{ID: "t1", Title: "One", Root: pluginapi.ViewNode{ID: "g", Type: pluginapi.NodeDataTable}}}},
		},
	}
	n2 := pluginapi.ViewNode{
		ID: "col", Type: pluginapi.NodeColumn,
		Children: []pluginapi.ViewNode{
			{ID: "in", Type: pluginapi.NodeInput, Value: "abc"},
			{ID: "txt", Type: pluginapi.NodeText, Text: "new"},
			{ID: "tabs", Type: pluginapi.NodeTabs, ActiveTab: "t2", Tabs: []pluginapi.ViewTab{{ID: "t1", Title: "Renamed", Root: pluginapi.ViewNode{ID: "g", Type: pluginapi.NodeDataTable}}}},
		},
	}
	if computePluginViewShape(n1) != computePluginViewShape(n2) {
		t.Fatalf("shape should remain identical for reactive prop updates: %q != %q", computePluginViewShape(n1), computePluginViewShape(n2))
	}
}

// TestViewsV040ToolWindowChromeTreeControlsAndDataTable exercises every v0.4.0
// views.v1 feature inside a tool window end-to-end through nativeext:
//   - LayoutMode "fill", Icon "database", sanitized IconSVG/IconSVGDark + XSS rejection
//   - Header Toolbar + UpdateToolbar preserve vs clear semantics
//   - Upgraded NodeTree: chevron expand/collapse, single-click select, double-click activate,
//     right-click context_menu preserving ItemID + MenuItemID
//   - NodeSplit (vertical), NodeTabs (tab_select + tab_close), NodeToolbar, NodeInput (focus preserved
//     across updateToolWindow & updateDataTable), NodeSelect, NodeCheckbox, NodeCode, NodeSpinner, NodeProgress
//   - NodeDataTable + incremental updateDataTable (sort, select with Row=0/Col=0, activate, inline edit_cell
//     value & SetNull, context_menu, copy, load_more)
func TestViewsV040ToolWindowChromeTreeControlsAndDataTable(t *testing.T) {
	app, w, callHost, drainEvents := startViewsV040BridgeHost(t, "acme.views", "acme.other")

	validSVG := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><circle cx="8" cy="8" r="6" fill="currentColor"/></svg>`
	validDarkSVG := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><circle cx="8" cy="8" r="6" fill="#ffffff"/></svg>`
	maliciousSVG := `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`

	// 1. Malicious IconSVG must be rejected by registerToolWindow.
	badRes := callHost("acme.views", pluginapi.ServiceViews, pluginapi.MethodViewRegisterToolWindow, true, pluginapi.RegisterToolWindowRequest{
		ID:      "acme.bad",
		Title:   "Bad SVG",
		IconSVG: maliciousSVG,
		Root:    pluginapi.ViewNode{Type: pluginapi.NodeText, Text: "nope"},
	})
	if badRes.Status == 0 {
		t.Fatal("expected malicious IconSVG to be rejected by registerToolWindow")
	}

	// 2. Register rich "fill" tool window with database icon, sanitized SVG, header toolbar,
	//    split, tree, tabs (datatable + controls).
	initialTreeItems := []pluginapi.ViewListItem{
		{
			ID:          "conn-prod",
			Title:       "Production DB",
			Subtitle:    "pg://localhost:5432",
			Badge:       "PG",
			Icon:        "database",
			StatusDot:   pluginapi.StatusDotConnected,
			HasChildren: true,
			Expanded:    false,
			Selected:    true,
			ContextMenu: []pluginapi.ViewMenuItem{
				{ID: "refresh", Label: "Refresh Schema", Icon: "refresh"},
				{Separator: true},
				{ID: "disabled-op", Label: "Locked Action", Disabled: true},
				{ID: "disconnect", Label: "Disconnect", Danger: true},
			},
			Children: []pluginapi.ViewListItem{
				{ID: "tbl-users", Title: "users", StatusDot: pluginapi.StatusDotReadOnly, Badge: "2"},
			},
		},
	}

	initialTable := &pluginapi.ViewDataTable{
		Columns: []pluginapi.ViewTableColumn{
			{Key: "id", Title: "ID", TypeLabel: "int64", Width: 80, Align: pluginapi.TableAlignRight, Sortable: true, Fixed: true},
			{Key: "name", Title: "Name", TypeLabel: "text", Width: 180, Align: pluginapi.TableAlignLeft, Sortable: true, Editable: true},
		},
		Rows: [][]pluginapi.ViewTableCell{
			{{Value: "1"}, {Value: "Alice", State: pluginapi.TableCellStateModified, Tooltip: "Modified row"}},
			{{Value: "2"}, {IsNull: true}},
		},
		TotalRows:   2,
		RowHeader:   true,
		CellSelect:  true,
		Editable:    true,
		EmptyText:   "No rows",
		ContextMenu: []pluginapi.ViewMenuItem{{ID: "copy-sql", Label: "Copy as SQL"}},
	}

	makeRoot := func(treeItems []pluginapi.ViewListItem, activeTab, inputVal string) pluginapi.ViewNode {
		return pluginapi.ViewNode{
			ID:        "split-main",
			Type:      pluginapi.NodeSplit,
			Direction: pluginapi.SplitVertical,
			Ratio:     0.38,
			First: &pluginapi.ViewNode{
				ID:    "db-tree",
				Type:  pluginapi.NodeTree,
				Items: treeItems,
			},
			Second: &pluginapi.ViewNode{
				ID:        "main-tabs",
				Type:      pluginapi.NodeTabs,
				ActiveTab: activeTab,
				Tabs: []pluginapi.ViewTab{
					{
						ID:        "grid-tab",
						Title:     "Data",
						Badge:     "2",
						Closeable: true,
						Root: pluginapi.ViewNode{
							ID:   "grid-col",
							Type: pluginapi.NodeColumn,
							Children: []pluginapi.ViewNode{
								{
									ID:   "inline-tb",
									Type: pluginapi.NodeToolbar,
									ToolbarItems: []pluginapi.ViewToolbarItem{
										{ID: "exec", Kind: pluginapi.ToolbarItemButton, Label: "Run", Primary: true},
										{ID: "ro", Kind: pluginapi.ToolbarItemToggle, Label: "RO", Active: false},
										{Kind: pluginapi.ToolbarItemSpacer},
										{Kind: pluginapi.ToolbarItemSeparator},
										{ID: "rows-badge", Kind: pluginapi.ToolbarItemBadge, Label: "2 rows"},
									},
								},
								{ID: "grid-1", Type: pluginapi.NodeDataTable, Table: initialTable},
							},
						},
					},
					{
						ID:    "controls-tab",
						Title: "Controls",
						Root: pluginapi.ViewNode{
							ID:   "ctrl-col",
							Type: pluginapi.NodeColumn,
							Children: []pluginapi.ViewNode{
								{ID: "filter-in", Type: pluginapi.NodeInput, Value: inputVal, Placeholder: "Filter...", SubmitOnEnter: true},
								{ID: "mode-sel", Type: pluginapi.NodeSelect, Value: "dev", Options: []string{"dev", "prod"}},
								{ID: "auto-chk", Type: pluginapi.NodeCheckbox, Label: "Auto refresh", Checked: false},
								{ID: "sql-code", Type: pluginapi.NodeCode, Language: "sql", Text: "SELECT * FROM users;", MaxLines: 4},
								{ID: "busy-spin", Type: pluginapi.NodeSpinner, Text: "Ready"},
								{ID: "sync-prog", Type: pluginapi.NodeProgress, Progress: 0.65, Text: "65%"},
							},
						},
					},
				},
			},
		}
	}

	regRes := callHost("acme.views", pluginapi.ServiceViews, pluginapi.MethodViewRegisterToolWindow, true, pluginapi.RegisterToolWindowRequest{
		ID:          "acme.db",
		Title:       "Database Explorer",
		Slot:        pluginapi.SlotRightTop,
		Icon:        "database",
		IconSVG:     validSVG,
		IconSVGDark: validDarkSVG,
		LayoutMode:  pluginapi.LayoutModeFill,
		Toolbar: []pluginapi.ViewToolbarItem{
			{ID: "hdr-add", Kind: pluginapi.ToolbarItemButton, Label: "Add", Icon: "plus", Primary: true, Value: "new"},
			{ID: "hdr-toggle", Kind: pluginapi.ToolbarItemToggle, Label: "Live", Active: false},
		},
		Root: makeRoot(initialTreeItems, "grid-tab", "init"),
	})
	if regRes.Status != 0 {
		t.Fatalf("registerToolWindow failed: status=%d", regRes.Status)
	}
	showRes := callHost("acme.views", pluginapi.ServiceViews, pluginapi.MethodViewShowToolWindow, false, pluginapi.ShowToolWindowRequest{
		ID:    "acme.db",
		Focus: true,
	})
	if showRes.Status != 0 {
		t.Fatalf("showToolWindow failed: status=%d", showRes.Status)
	}
	app.WaitFor("id:plugin-tool-window.acme.db", uiWait)
	app.WaitFor("id:plugin-tool-window.toolbar.acme.db.hdr-add", uiWait)
	app.WaitFor("id:plugin-view.acme.db.grid-1", uiWait)

	// 3. Test header toolbar click & toggle events.
	app.Press("id:plugin-tool-window.toolbar.acme.db.hdr-add")
	app.Press("id:plugin-tool-window.toolbar.acme.db.hdr-toggle")
	evs := drainEvents("acme.views")
	if len(evs) < 2 {
		t.Fatalf("expected 2 header toolbar events, got %+v", evs)
	}
	if evs[0].EventType != pluginapi.ViewEventToolbar || evs[0].NodeID != "hdr-add" || evs[0].ActionID != "hdr-add" || evs[0].Value != "new" {
		t.Fatalf("unexpected hdr-add event: %+v", evs[0])
	}
	if evs[1].EventType != pluginapi.ViewEventToolbar || evs[1].NodeID != "hdr-toggle" || !evs[1].BoolValue {
		t.Fatalf("unexpected hdr-toggle event: %+v", evs[1])
	}

	// 4. Test NodeTree: chevron expand (does NOT fire select), then expand -> children visible -> collapse,
	//    single-click select, double-click activate, right-click context_menu preserving ItemID + MenuItemID!
	app.Press("id:plugin-view.acme.db.item.conn-prod.toggle")
	evs = drainEvents("acme.views")
	if len(evs) != 1 || evs[0].EventType != pluginapi.ViewEventExpand || evs[0].NodeID != "db-tree" || evs[0].ItemID != "conn-prod" {
		t.Fatalf("expected single expand event from chevron, got %+v", evs)
	}

	// Update tree to expanded=true (and verify UpdateToolbar: false preserves header toolbar!).
	expandedTree := slices.Clone(initialTreeItems)
	expandedTree[0].Expanded = true
	updRes := callHost("acme.views", pluginapi.ServiceViews, pluginapi.MethodViewUpdateToolWindow, false, pluginapi.UpdateToolWindowRequest{
		ID:   "acme.db",
		Root: makeRoot(expandedTree, "grid-tab", "init"),
	})
	if updRes.Status != 0 {
		t.Fatalf("updateToolWindow preserve toolbar failed: %d", updRes.Status)
	}
	app.WaitFor("id:plugin-view.acme.db.item.tbl-users", uiWait)
	// Header toolbar button MUST still be present because UpdateToolbar was false!
	app.WaitFor("id:plugin-tool-window.toolbar.acme.db.hdr-add", uiWait)

	// Collapse chevron fires collapse.
	app.Press("id:plugin-view.acme.db.item.conn-prod.toggle")
	evs = drainEvents("acme.views")
	if len(evs) != 1 || evs[0].EventType != pluginapi.ViewEventCollapse || evs[0].ItemID != "conn-prod" {
		t.Fatalf("expected collapse event, got %+v", evs)
	}

	// Single click on child item -> select; double click -> activate.
	app.Press("id:plugin-view.acme.db.item.tbl-users")
	evs = drainEvents("acme.views")
	if len(evs) != 1 || evs[0].EventType != pluginapi.ViewEventSelect || evs[0].ItemID != "tbl-users" || evs[0].NodeID != "db-tree" {
		t.Fatalf("expected select event, got %+v", evs)
	}
	app.DoublePress("id:plugin-view.acme.db.item.tbl-users")
	evs = drainEvents("acme.views")
	hasActivate := slices.ContainsFunc(evs, func(ev pluginapi.ViewEvent) bool {
		return ev.EventType == pluginapi.ViewEventActivate && ev.ItemID == "tbl-users" && ev.NodeID == "db-tree"
	})
	if !hasActivate {
		t.Fatalf("expected activate event on double press, got %+v", evs)
	}

	// Right-click on conn-prod -> open context menu -> click "Refresh Schema" -> verify ItemID & MenuItemID!
	app.RightClick("id:plugin-view.acme.db.item.conn-prod")
	app.WaitFor("id:workbench-menu", uiWait)
	app.Press("id:workbench-menu >> text:Refresh Schema")
	evs = drainEvents("acme.views")
	if len(evs) != 1 || evs[0].EventType != pluginapi.ViewEventContextMenu ||
		evs[0].NodeID != "db-tree" || evs[0].ItemID != "conn-prod" || evs[0].MenuItemID != "refresh" {
		t.Fatalf("expected context_menu with ItemID=conn-prod & MenuItemID=refresh, got %+v", evs)
	}

	// 5. Test inline NodeToolbar button & toggle.
	app.Press("id:plugin-view.acme.db.inline-tb.exec")
	app.Press("id:plugin-view.acme.db.inline-tb.ro")
	evs = drainEvents("acme.views")
	if len(evs) < 2 || evs[0].EventType != pluginapi.ViewEventToolbar || evs[0].ActionID != "exec" ||
		evs[1].EventType != pluginapi.ViewEventToolbar || evs[1].ActionID != "ro" || !evs[1].BoolValue {
		t.Fatalf("unexpected inline toolbar events: %+v", evs)
	}

	// 6. Test NodeDataTable: NULL rendering, updateDataTable in-place, ownership check, sort, select (Row=0),
	//    double-click activate + inline cell edit (Apply & SetNull), context_menu, copy, load_more!
	app.WaitFor("id:plugin-view.acme.db.grid-1 >> text:Alice", uiWait)
	app.WaitFor("id:plugin-view.acme.db.grid-1 >> text:NULL", uiWait)

	// Ownership isolation: acme.other must NOT be able to update acme.views's datatable.
	unauthRes := callHost("acme.other", pluginapi.ServiceViews, pluginapi.MethodViewUpdateDataTable, false, pluginapi.UpdateDataTableRequest{
		SurfaceKind: pluginapi.SurfaceKindToolWindow,
		SurfaceID:   "acme.db",
		NodeID:      "grid-1",
		Table:       pluginapi.ViewDataTable{EmptyText: "hijacked"},
	})
	if unauthRes.Status == 0 {
		t.Fatal("expected unauthorized updateDataTable from another plugin to fail")
	}

	// Incremental updateDataTable updates rows in-place (with TotalRows > len(Rows) to trigger load_more).
	updDTRes := callHost("acme.views", pluginapi.ServiceViews, pluginapi.MethodViewUpdateDataTable, false, pluginapi.UpdateDataTableRequest{
		SurfaceKind: pluginapi.SurfaceKindToolWindow,
		SurfaceID:   "acme.db",
		NodeID:      "grid-1",
		Table: pluginapi.ViewDataTable{
			Columns: initialTable.Columns,
			Rows: [][]pluginapi.ViewTableCell{
				{{Value: "10"}, {Value: "Bob", State: pluginapi.TableCellStateInserted}},
				{{Value: "20"}, {IsNull: true}},
			},
			TotalRows:   100,
			PageOffset:  0,
			RowHeader:   true,
			CellSelect:  true,
			Editable:    true,
			EmptyText:   "No rows",
			ContextMenu: initialTable.ContextMenu,
		},
	})
	if updDTRes.Status != 0 {
		t.Fatalf("updateDataTable failed: status=%d", updDTRes.Status)
	}
	app.WaitFor("id:plugin-view.acme.db.grid-1 >> text:Bob", uiWait)

	// Verify load_more fired because TotalRows (100) > len(Rows) (2) and rows are visible.
	evs = drainEvents("acme.views")
	if !slices.ContainsFunc(evs, func(ev pluginapi.ViewEvent) bool {
		return ev.EventType == pluginapi.ViewEventLoadMore && ev.NodeID == "grid-1"
	}) {
		t.Fatalf("expected load_more event when TotalRows > len(Rows), got %+v", evs)
	}

	// Click sort indicator on column "name" -> verify sort event.
	app.Press("id:plugin-view.acme.db.grid-1 >> id:sort:name")
	evs = drainEvents("acme.views")
	if !slices.ContainsFunc(evs, func(ev pluginapi.ViewEvent) bool {
		return ev.EventType == pluginapi.ViewEventSort && ev.NodeID == "grid-1" && ev.ColumnKey == "name" && !ev.Descending
	}) {
		t.Fatalf("expected datatable sort event for column name, got %+v", evs)
	}

	// Single-click cell "Bob" (row 0, col 1) -> verify select event with non-nil Row=0, Column=1.
	app.Press("id:plugin-view.acme.db.grid-1 >> text:Bob")
	evs = drainEvents("acme.views")
	if !slices.ContainsFunc(evs, func(ev pluginapi.ViewEvent) bool {
		return ev.EventType == pluginapi.ViewEventSelect && ev.NodeID == "grid-1" &&
			ev.Row != nil && *ev.Row == 0 && ev.Column != nil && *ev.Column == 1
	}) {
		t.Fatalf("expected datatable select event for row 0 col 1, got %+v", evs)
	}

	// Copy shortcut mod+c on focused table -> fires copy event.
	app.Key("mod+c")
	evs = drainEvents("acme.views")
	if !slices.ContainsFunc(evs, func(ev pluginapi.ViewEvent) bool {
		return ev.EventType == pluginapi.ViewEventCopy && ev.NodeID == "grid-1"
	}) {
		t.Fatalf("expected datatable copy event on mod+c, got %+v", evs)
	}

	// Double-click editable cell "Bob" -> fires activate AND opens inline edit bar!
	app.DoublePress("id:plugin-view.acme.db.grid-1 >> text:Bob")
	app.WaitFor("id:plugin-view.acme.db.grid-1.edit.input", uiWait)
	evs = drainEvents("acme.views")
	if !slices.ContainsFunc(evs, func(ev pluginapi.ViewEvent) bool {
		return ev.EventType == pluginapi.ViewEventActivate && ev.NodeID == "grid-1" &&
			ev.Row != nil && *ev.Row == 0 && ev.Column != nil && *ev.Column == 1
	}) {
		t.Fatalf("expected datatable activate event on double-click, got %+v", evs)
	}

	// Type updated value and press Apply -> fires edit_cell with SetNull: false.
	app.Type("id:plugin-view.acme.db.grid-1.edit.input", "bie")
	app.Press("id:plugin-view.acme.db.grid-1.edit.confirm")
	app.WaitForGone("id:plugin-view.acme.db.grid-1.edit", uiWait)
	evs = drainEvents("acme.views")
	if !slices.ContainsFunc(evs, func(ev pluginapi.ViewEvent) bool {
		return ev.EventType == pluginapi.ViewEventEditCell && ev.NodeID == "grid-1" &&
			ev.Row != nil && *ev.Row == 0 && ev.Column != nil && *ev.Column == 1 &&
			ev.ColumnKey == "name" && ev.Value == "Bobbie" && !ev.SetNull
	}) {
		t.Fatalf("expected edit_cell confirm event with Value=Bobbie, got %+v", evs)
	}

	// Double-click again and press NULL -> fires edit_cell with SetNull: true.
	app.DoublePress("id:plugin-view.acme.db.grid-1 >> text:Bob")
	app.WaitFor("id:plugin-view.acme.db.grid-1.edit.null", uiWait)
	_ = drainEvents("acme.views")
	app.Press("id:plugin-view.acme.db.grid-1.edit.null")
	app.WaitForGone("id:plugin-view.acme.db.grid-1.edit", uiWait)
	evs = drainEvents("acme.views")
	if !slices.ContainsFunc(evs, func(ev pluginapi.ViewEvent) bool {
		return ev.EventType == pluginapi.ViewEventEditCell && ev.NodeID == "grid-1" &&
			ev.Row != nil && *ev.Row == 0 && ev.Column != nil && *ev.Column == 1 && ev.SetNull
	}) {
		t.Fatalf("expected edit_cell SetNull event, got %+v", evs)
	}

	// Right-click cell "Bob" -> open table context menu -> click "Copy as SQL".
	app.RightClick("id:plugin-view.acme.db.grid-1 >> text:Bob")
	app.WaitFor("id:workbench-menu", uiWait)
	app.Press("id:workbench-menu >> text:Copy as SQL")
	evs = drainEvents("acme.views")
	if !slices.ContainsFunc(evs, func(ev pluginapi.ViewEvent) bool {
		return ev.EventType == pluginapi.ViewEventContextMenu && ev.NodeID == "grid-1" &&
			ev.MenuItemID == "copy-sql" && ev.Row != nil && *ev.Row == 0 && ev.Column != nil && *ev.Column == 1
	}) {
		t.Fatalf("expected datatable context_menu event, got %+v", evs)
	}

	// 7. Test NodeTabs: close button on closeable tab + switching to Controls tab.
	app.Press("id:plugin-view.acme.db.main-tabs.tab.grid-tab.close")
	evs = drainEvents("acme.views")
	if !slices.ContainsFunc(evs, func(ev pluginapi.ViewEvent) bool {
		return ev.EventType == pluginapi.ViewEventTabClose && ev.NodeID == "main-tabs" && ev.TabID == "grid-tab"
	}) {
		t.Fatalf("expected tab_close event, got %+v", evs)
	}

	app.Press("id:plugin-view.acme.db.main-tabs.tab.controls-tab")
	evs = drainEvents("acme.views")
	if !slices.ContainsFunc(evs, func(ev pluginapi.ViewEvent) bool {
		return ev.EventType == pluginapi.ViewEventTabSelect && ev.NodeID == "main-tabs" && ev.TabID == "controls-tab"
	}) {
		t.Fatalf("expected tab_select event, got %+v", evs)
	}

	// 8. Test Controls tab: Input (focus preservation across updateToolWindow), Select, Checkbox, Code, Spinner, Progress!
	app.WaitFor("id:plugin-view.acme.db.filter-in", uiWait)
	app.WaitFor("id:plugin-view.acme.db.sql-code", uiWait)
	app.WaitFor("id:plugin-view.acme.db.busy-spin", uiWait)
	app.WaitFor("id:plugin-view.acme.db.sync-prog", uiWait)

	app.Type("id:plugin-view.acme.db.filter-in", "2")
	evs = drainEvents("acme.views")
	if !slices.ContainsFunc(evs, func(ev pluginapi.ViewEvent) bool {
		return ev.EventType == pluginapi.ViewEventChange && ev.NodeID == "filter-in" && ev.Value == "init2"
	}) {
		t.Fatalf("expected input change event with Value=init2, got %+v", evs)
	}

	// Echo updated value via updateToolWindow AND explicitly clear header toolbar (UpdateToolbar: true)!
	updClearRes := callHost("acme.views", pluginapi.ServiceViews, pluginapi.MethodViewUpdateToolWindow, false, pluginapi.UpdateToolWindowRequest{
		ID:            "acme.db",
		UpdateToolbar: true,
		Root:          makeRoot(expandedTree, "controls-tab", "init2"),
	})
	if updClearRes.Status != 0 {
		t.Fatalf("updateToolWindow clear toolbar failed: %d", updClearRes.Status)
	}
	app.WaitForGone("id:plugin-tool-window.toolbar.acme.db.hdr-add", uiWait)

	// Input must STILL hold focus and submit cleanly via Enter without remounting!
	if !app.Find("id:plugin-view.acme.db.filter-in").Focused {
		t.Fatal("expected NodeInput to keep focus across updateToolWindow with identical view shape")
	}
	app.KeyPress("id:plugin-view.acme.db.filter-in", "Enter")
	evs = drainEvents("acme.views")
	if !slices.ContainsFunc(evs, func(ev pluginapi.ViewEvent) bool {
		return ev.EventType == pluginapi.ViewEventSubmit && ev.NodeID == "filter-in" && ev.Value == "init2"
	}) {
		t.Fatalf("expected input submit event with Value=init2, got %+v", evs)
	}

	// Checkbox toggle -> fires change with BoolValue: true.
	app.Press("id:plugin-view.acme.db.auto-chk")
	evs = drainEvents("acme.views")
	if !slices.ContainsFunc(evs, func(ev pluginapi.ViewEvent) bool {
		return ev.EventType == pluginapi.ViewEventChange && ev.NodeID == "auto-chk" && ev.BoolValue
	}) {
		t.Fatalf("expected checkbox change event with BoolValue=true, got %+v", evs)
	}

	// Select dropdown -> pick "prod" -> fires change with Value: "prod".
	app.Press("id:plugin-view.acme.db.mode-sel")
	app.Press(`role:option "prod"`)
	evs = drainEvents("acme.views")
	if !slices.ContainsFunc(evs, func(ev pluginapi.ViewEvent) bool {
		return ev.EventType == pluginapi.ViewEventChange && ev.NodeID == "mode-sel" && ev.Value == "prod"
	}) {
		t.Fatalf("expected select change event with Value=prod, got %+v", evs)
	}

	// Sanity-check tool window surface still exists and has clean state.
	var hasTW bool
	app.Post(func() {
		_, hasTW = w.plugins.toolWindows["acme.db"]
	})
	app.WaitUntil(uiWait, func() bool { return hasTW })
}

// TestViewsV040CustomEditorTabsAndDeactivationCleanup verifies openEditorTab,
// updateEditorTab (metadata, dirty, icons, preserve/clear toolbar, root),
// updateDataTable targeting "editor_tab", closeEditorTab, UI tab close emitting
// "closed", and automatic handle-bound cleanup on plugin deactivation.
func TestViewsV040CustomEditorTabsAndDeactivationCleanup(t *testing.T) {
	app, w, callHost, drainEvents := startViewsV040BridgeHost(t, "acme.tabs")

	validSVG := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><rect width="12" height="12" x="2" y="2" fill="currentColor"/></svg>`
	maliciousSVG := `<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`

	// 1. Malicious SVG rejected on openEditorTab.
	bad := callHost("acme.tabs", pluginapi.ServiceViews, pluginapi.MethodViewOpenEditorTab, true, pluginapi.OpenEditorTabRequest{
		ID:      "tab.bad",
		Title:   "Bad",
		IconSVG: maliciousSVG,
		Root:    pluginapi.ViewNode{Type: pluginapi.NodeText, Text: "x"},
	})
	if bad.Status == 0 {
		t.Fatal("expected malicious IconSVG to be rejected on openEditorTab")
	}

	// 2. Open custom editor tab with Dirty: true, Subtitle, Toolbar, Fill layout & DataTable.
	openRes := callHost("acme.tabs", pluginapi.ServiceViews, pluginapi.MethodViewOpenEditorTab, true, pluginapi.OpenEditorTabRequest{
		ID:         "tab.users",
		Title:      "users",
		Subtitle:   "public.users",
		Icon:       "database",
		IconSVG:    validSVG,
		Dirty:      true,
		LayoutMode: pluginapi.LayoutModeFill,
		Toolbar: []pluginapi.ViewToolbarItem{
			{ID: "save-btn", Kind: pluginapi.ToolbarItemButton, Label: "Save", Primary: true},
		},
		Root: pluginapi.ViewNode{
			ID:   "users-grid",
			Type: pluginapi.NodeDataTable,
			Table: &pluginapi.ViewDataTable{
				Columns: []pluginapi.ViewTableColumn{{Key: "name", Title: "Name"}},
				Rows:    [][]pluginapi.ViewTableCell{{{Value: "InitialRow"}}},
			},
		},
		Focus: true,
	})
	if openRes.Status != 0 || openRes.Handle == 0 {
		t.Fatalf("openEditorTab failed: %+v", openRes)
	}
	var openPayload pluginapi.OpenEditorTabResponse
	if err := json.Unmarshal(openRes.Output, &openPayload); err != nil || openPayload.ID != "tab.users" {
		t.Fatalf("unexpected openEditorTab output: %s (err=%v)", openRes.Output, err)
	}

	app.WaitFor("id:plugin-editor-tab.tab.users", uiWait)
	app.WaitFor("id:plugin-editor-tab.subtitle.tab.users", uiWait)
	app.WaitFor("id:plugin-editor-tab.toolbar.tab.users.save-btn", uiWait)
	app.WaitFor("id:document-dirty", uiWait)
	app.WaitFor("id:plugin-view.tab.users.users-grid >> text:InitialRow", uiWait)

	// Click custom editor tab toolbar button -> verify EditorTabID is set on ViewEvent!
	app.Press("id:plugin-editor-tab.toolbar.tab.users.save-btn")
	evs := drainEvents("acme.tabs")
	if len(evs) != 1 || evs[0].EditorTabID != "tab.users" || evs[0].EventType != pluginapi.ViewEventToolbar || evs[0].NodeID != "save-btn" {
		t.Fatalf("unexpected editor tab toolbar event: %+v", evs)
	}

	// 3. updateDataTable targeting SurfaceKindEditorTab updates rows in-place.
	dtRes := callHost("acme.tabs", pluginapi.ServiceViews, pluginapi.MethodViewUpdateDataTable, false, pluginapi.UpdateDataTableRequest{
		SurfaceKind: pluginapi.SurfaceKindEditorTab,
		SurfaceID:   "tab.users",
		NodeID:      "users-grid",
		Table: pluginapi.ViewDataTable{
			Columns: []pluginapi.ViewTableColumn{{Key: "name", Title: "Name"}},
			Rows:    [][]pluginapi.ViewTableCell{{{Value: "StreamedRow"}}},
		},
	})
	if dtRes.Status != 0 {
		t.Fatalf("updateDataTable on editor_tab failed: %d", dtRes.Status)
	}
	app.WaitFor("id:plugin-view.tab.users.users-grid >> text:StreamedRow", uiWait)

	// 4. updateEditorTab: clear dirty, preserve toolbar (UpdateToolbar: false), then clear toolbar (UpdateToolbar: true).
	dirtyFalse := false
	updPreserve := callHost("acme.tabs", pluginapi.ServiceViews, pluginapi.MethodViewUpdateEditorTab, false, pluginapi.UpdateEditorTabRequest{
		ID:       "tab.users",
		Title:    "users (clean)",
		Subtitle: "public.users · synced",
		Dirty:    &dirtyFalse,
	})
	if updPreserve.Status != 0 {
		t.Fatalf("updateEditorTab preserve failed: %d", updPreserve.Status)
	}
	app.WaitForGone("id:document-dirty", uiWait)
	app.WaitFor("id:plugin-editor-tab.toolbar.tab.users.save-btn", uiWait)
	if got := app.Find("id:plugin-editor-tab.subtitle.tab.users").Text; got != "public.users · synced" {
		t.Fatalf("subtitle = %q, want %q", got, "public.users · synced")
	}

	updClear := callHost("acme.tabs", pluginapi.ServiceViews, pluginapi.MethodViewUpdateEditorTab, false, pluginapi.UpdateEditorTabRequest{
		ID:            "tab.users",
		UpdateToolbar: true,
	})
	if updClear.Status != 0 {
		t.Fatalf("updateEditorTab clear toolbar failed: %d", updClear.Status)
	}
	app.WaitForGone("id:plugin-editor-tab.toolbar.tab.users.save-btn", uiWait)

	// 5. Close tab via UI -> fires ViewEvent{EventType: "closed", EditorTabID: "tab.users"} and cleans up state.
	app.Press("id:document.close")
	app.WaitForGone("id:plugin-editor-tab.tab.users", uiWait)
	evs = drainEvents("acme.tabs")
	if !slices.ContainsFunc(evs, func(ev pluginapi.ViewEvent) bool {
		return ev.EventType == pluginapi.ViewEventClosed && ev.EditorTabID == "tab.users"
	}) {
		t.Fatalf("expected closed event on UI tab close, got %+v", evs)
	}
	var tabStillTracked bool
	var doneCheck bool
	app.Post(func() {
		_, tabStillTracked = w.plugins.editorTabs["tab.users"]
		doneCheck = true
	})
	app.WaitUntil(uiWait, func() bool { return doneCheck })
	if tabStillTracked {
		t.Fatal("closed custom editor tab still present in pluginHost.editorTabs")
	}

	// 6. Open a second tab and close via closeEditorTab RPC.
	open2 := callHost("acme.tabs", pluginapi.ServiceViews, pluginapi.MethodViewOpenEditorTab, true, pluginapi.OpenEditorTabRequest{
		ID:    "tab.orders",
		Title: "orders",
		Root:  pluginapi.ViewNode{ID: "txt", Type: pluginapi.NodeText, Text: "Orders view"},
		Focus: true,
	})
	if open2.Status != 0 {
		t.Fatalf("openEditorTab(tab.orders) failed: %d", open2.Status)
	}
	app.WaitFor("id:plugin-editor-tab.tab.orders", uiWait)

	close2 := callHost("acme.tabs", pluginapi.ServiceViews, pluginapi.MethodViewCloseEditorTab, false, pluginapi.CloseEditorTabRequest{
		ID: "tab.orders",
	})
	if close2.Status != 0 {
		t.Fatalf("closeEditorTab(tab.orders) failed: %d", close2.Status)
	}
	app.WaitForGone("id:plugin-editor-tab.tab.orders", uiWait)

	// 7. Open a third tab and deactivate the plugin -> BindHandle cleanup auto-closes it!
	open3 := callHost("acme.tabs", pluginapi.ServiceViews, pluginapi.MethodViewOpenEditorTab, true, pluginapi.OpenEditorTabRequest{
		ID:    "tab.audit",
		Title: "audit",
		Root:  pluginapi.ViewNode{ID: "txt", Type: pluginapi.NodeText, Text: "Audit view"},
		Focus: true,
	})
	if open3.Status != 0 {
		t.Fatalf("openEditorTab(tab.audit) failed: %d", open3.Status)
	}
	app.WaitFor("id:plugin-editor-tab.tab.audit", uiWait)

	var deactErr error
	var deactDone bool
	app.Post(func() {
		defer func() { deactDone = true }()
		deactErr = w.plugins.manager.Disable("acme.tabs")
	})
	app.WaitUntil(uiWait, func() bool { return deactDone })
	if deactErr != nil {
		t.Fatalf("disable plugin failed: %v", deactErr)
	}
	app.WaitForGone("id:plugin-editor-tab.tab.audit", uiWait)
	var remainingTabs int
	var checkDone bool
	app.Post(func() {
		remainingTabs = len(w.plugins.editorTabs)
		checkDone = true
	})
	app.WaitUntil(uiWait, func() bool { return checkDone })
	if remainingTabs != 0 {
		t.Fatalf("expected 0 remaining plugin editor tabs after deactivation, got %d", remainingTabs)
	}
}
