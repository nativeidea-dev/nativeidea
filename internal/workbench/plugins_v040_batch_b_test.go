package workbench

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nativeext"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	"github.com/nativeidea-dev/nativeidea/internal/plugins"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestPluginVirtualDocPersistPathConfinement(t *testing.T) {
	base := t.TempDir()
	dataDir := filepath.Join(base, "plugins", "data", "acme.batchb")
	scratchDir := filepath.Join(base, "scratches")
	outsideDir := filepath.Join(base, "outside")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(scratchDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outsideDir, 0o700); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Relative path inside plugin data_dir succeeds.
	rootDir, rel, absPath, err := resolveConfinedVirtualPersistPath(dataDir, "consoles/query-1.sql")
	if err != nil {
		t.Fatalf("expected valid relative persist path, got err=%v", err)
	}
	if rel != "consoles/query-1.sql" {
		t.Fatalf("unexpected rel=%q", rel)
	}
	diskDoc, created, err := openConfinedVirtualPersistDocument(rootDir, rel, "SELECT 1;")
	if err != nil || !created || diskDoc == nil {
		t.Fatalf("openConfinedVirtualPersistDocument: doc=%v created=%v err=%v", diskDoc, created, err)
	}
	if raw, err := os.ReadFile(absPath); err != nil || string(raw) != "SELECT 1;" {
		t.Fatalf("persisted file mismatch: raw=%q err=%v", string(raw), err)
	}

	// 2. Absolute path inside plugin data_dir succeeds.
	if _, rel2, _, err := resolveConfinedVirtualPersistPath(dataDir, filepath.Join(dataDir, "nested", "q2.sql")); err != nil || rel2 != "nested/q2.sql" {
		t.Fatalf("expected abs path inside dataDir to succeed, rel=%q err=%v", rel2, err)
	}

	// 3. Shared host scratchDir MUST now be REJECTED (P1-3: strictly confined to calling plugin data_dir).
	if _, _, _, err := resolveConfinedVirtualPersistPath(dataDir, filepath.Join(scratchDir, "scratch.sql")); err == nil {
		t.Fatalf("expected shared scratchDir path to be rejected")
	}

	// 4. Traversal and out-of-bounds paths MUST be rejected.
	badPaths := []string{
		"",
		".",
		"..",
		"../escape.sql",
		"sub/../../escape.sql",
		`..\escape.sql`,
		filepath.Join(dataDir, "..", "other-plugin", "a.sql"),
		outsideFile,
		"/etc/passwd",
		"bad\x00name.sql",
		"consoles", // existing directory
	}
	for _, bad := range badPaths {
		if _, _, _, err := resolveConfinedVirtualPersistPath(dataDir, bad); err == nil {
			t.Fatalf("expected persist_path %q to be rejected", bad)
		}
	}

	// 5. Symlink escape (root data_dir symlink, directory symlink, and file symlink) MUST be rejected.
	symlinkRoot := filepath.Join(base, "plugins", "data", "acme.symlinkroot")
	if err := os.Symlink(outsideDir, symlinkRoot); err == nil {
		if _, _, _, err := resolveConfinedVirtualPersistPath(symlinkRoot, "escape.sql"); err == nil {
			t.Fatalf("expected symlink data_dir root to be rejected")
		}
	}
	dirLink := filepath.Join(dataDir, "escape-dir")
	if err := os.Symlink(outsideDir, dirLink); err == nil {
		if _, _, _, err := resolveConfinedVirtualPersistPath(dataDir, "escape-dir/pwn.sql"); err == nil {
			t.Fatalf("expected relative symlink dir escape to be rejected")
		}
		if _, _, _, err := resolveConfinedVirtualPersistPath(dataDir, filepath.Join(dirLink, "pwn.sql")); err == nil {
			t.Fatalf("expected absolute symlink dir escape to be rejected")
		}
	}
	fileLink := filepath.Join(dataDir, "escape-file.sql")
	if err := os.Symlink(outsideFile, fileLink); err == nil {
		if _, _, _, err := resolveConfinedVirtualPersistPath(dataDir, "escape-file.sql"); err == nil {
			t.Fatalf("expected file symlink escape to be rejected")
		}
	}

	// 6. Binary/non-text file MUST be rejected by openConfinedVirtualPersistDocument, and newly created
	// non-text files must be cleaned up rather than leaving residual files on disk.
	binPath := filepath.Join(dataDir, "existing.bin")
	if err := os.WriteFile(binPath, []byte{0x89, 'P', 'N', 'G', 0x00, 0x01, 0x02}, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := openConfinedVirtualPersistDocument(dataDir, "existing.bin", ""); err == nil {
		t.Fatalf("expected existing binary persist file to be rejected")
	}
	newBinAbs := filepath.Join(dataDir, "fresh-binary.dat")
	if _, _, err := openConfinedVirtualPersistDocument(dataDir, "fresh-binary.dat", "bad\x00binary"); err == nil {
		t.Fatalf("expected newly created binary persist file to be rejected")
	}
	if _, statErr := os.Stat(newBinAbs); !os.IsNotExist(statErr) {
		t.Fatalf("expected rejected newly created binary file to be cleaned up, statErr=%v", statErr)
	}
}

func TestPluginFileDialogFilterConversion(t *testing.T) {
	types, name, err := convertPluginFileDialogFilters([]pluginapi.FileDialogFilter{
		{Name: "SQL Files", Extensions: []string{"*.sql", ".SQL", "ddl", "*", "*.*", ""}},
		{Name: "CSV", Extensions: []string{"*.csv", ".json"}},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	wantTypes := []string{".sql", ".ddl", ".csv", ".json"}
	if !slices.Equal(types, wantTypes) {
		t.Fatalf("types = %v, want %v", types, wantTypes)
	}
	if name != "SQL Files, CSV" {
		t.Fatalf("typesName = %q, want %q", name, "SQL Files, CSV")
	}

	// Invalid filter extensions MUST be rejected (P1-4).
	badFilters := []string{
		".",
		"*.",
		"..",
		"a/b",
		`a\b`,
		"a*b",
		"a b",
		"a\x00b",
		"sql.",
		".a..b",
	}
	for _, bad := range badFilters {
		if _, _, err := convertPluginFileDialogFilters([]pluginapi.FileDialogFilter{
			{Name: "Bad", Extensions: []string{bad}},
		}); err == nil {
			t.Fatalf("expected invalid filter extension %q to be rejected", bad)
		}
	}
}

// compileBatchBFixturePlugin compiles a real nativeext v1 C shared library that
// forwards arbitrary host service RPCs and records callbacks from all Batch B
// surfaces (editor virtual docs/toolbar/gutter/diagnostics, language providers,
// actions with Args, stateful modal dialogs, and native file pickers).
func compileBatchBFixturePlugin(t *testing.T, id, name, version string) (string, string, nativeext.ModuleFormat, string) {
	t.Helper()
	target, format, ok := nativeext.CurrentTarget()
	if !ok {
		t.Skip("nativeext unsupported on this target")
	}
	dir := t.TempDir()
	headerPath := filepath.Join(dir, "nsgo_nativeext.h")
	if err := os.WriteFile(headerPath, []byte(nativeext.CHeader()), 0o600); err != nil {
		t.Fatal(err)
	}
	cSrc := `#include "nsgo_nativeext.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static nsgo_nativeext_host_v1 g_host;
static char g_init_config[2048] = "";
static char g_last_action_event[2048] = "";
static int g_action_calls = 0;
static char g_recursive_action[256] = "";
static int g_recursive_last_status = 0;

static char g_toolbar_events[8192] = "[";
static int g_toolbar_event_count = 0;

static char g_modal_results[8192] = "[";
static int g_modal_result_count = 0;
static int g_modal_return_error = 0;
static int g_modal_chain_on_submit = 0;
static int g_chain_vdoc_status = -1;
static int g_chain_tb_status = -1;
static int g_chain_dlg_status = -1;
static char g_chain_vdoc_resp[1024] = "";

static char g_pick_result[2048] = "";
static int g_pick_count = 0;

static char g_save_result[2048] = "";
static int g_save_count = 0;

static char g_gutter_event[2048] = "";
static int g_gutter_clicks = 0;

static char g_last_lang_path[512] = "";
static char g_vdoc_id_for_lang[512] = "";
static int g_comp_calls = 0;
static int g_hover_calls = 0;
static int g_format_calls = 0;
static int g_def_calls = 0;
static int g_code_action_calls = 0;
static int g_rename_calls = 0;

static nsgo_nativeext_bytes_v1 sb(const char *s) {
	nsgo_nativeext_bytes_v1 b;
	b.ptr = (const uint8_t *)s;
	b.len = s ? (uint64_t)strlen(s) : 0;
	return b;
}

static nsgo_nativeext_status_t write_resp(nsgo_nativeext_buffer_v1 *out, const char *s) {
	uint64_t n = s ? (uint64_t)strlen(s) : 0;
	if (!out) return NSGO_NATIVEEXT_OK;
	out->len = n;
	if (out->cap < n) return NSGO_NATIVEEXT_ERR_BUFFER_TOO_SMALL;
	if (n > 0 && out->ptr) memcpy(out->ptr, s, n);
	return NSGO_NATIVEEXT_OK;
}

static void copy_in_str(char *dst, size_t cap, const nsgo_nativeext_bytes_v1 *in) {
	if (!dst || cap == 0) return;
	if (!in || !in->ptr || in->len == 0) {
		dst[0] = '\0';
		return;
	}
	size_t n = (size_t)in->len < cap - 1 ? (size_t)in->len : cap - 1;
	memcpy(dst, in->ptr, n);
	dst[n] = '\0';
}

static void append_json_array(char *buf, size_t cap, int *count, const nsgo_nativeext_bytes_v1 *in) {
	size_t cur = strlen(buf);
	if (*count > 0 && cur + 1 < cap) {
		buf[cur++] = ',';
		buf[cur] = '\0';
	}
	if (in && in->ptr && in->len > 0) {
		size_t avail = cur + 2 < cap ? cap - cur - 2 : 0;
		size_t n = (size_t)in->len < avail ? (size_t)in->len : avail;
		if (n > 0) {
			memcpy(buf + cur, in->ptr, n);
			buf[cur + n] = '\0';
		}
	}
	(*count)++;
}

static void extract_json_path(const nsgo_nativeext_bytes_v1 *in, char *dst, size_t cap) {
	char tmp[4096];
	copy_in_str(tmp, sizeof(tmp), in);
	const char *p = strstr(tmp, "\"path\":\"");
	if (!p) return;
	p += 8;
	size_t i = 0;
	while (*p && *p != '"' && i + 1 < cap) {
		if (*p == '\\' && p[1] != '\0') p++;
		dst[i++] = *p++;
	}
	dst[i] = '\0';
}

static nsgo_nativeext_status_t invoke_host(
	const char *svc, const char *method, const char *json_in,
	nsgo_nativeext_handler_fn cb, nsgo_nativeext_buffer_v1 *out
);

static nsgo_nativeext_status_t on_action(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)ud;
	g_action_calls++;
	copy_in_str(g_last_action_event, sizeof(g_last_action_event), in);
	if (g_recursive_action[0] != '\0') {
		char req[512];
		snprintf(req, sizeof(req), "{\"action_id\":\"%s\",\"scope\":\"editor\"}", g_recursive_action);
		nsgo_nativeext_status_t rst = invoke_host("nativeidea.editor.v1", "executeAction", req, NULL, NULL);
		if (rst != NSGO_NATIVEEXT_OK) {
			g_recursive_last_status = (int)rst;
		}
	}
	return write_resp(out, "{\"ok\":true}");
}

static nsgo_nativeext_status_t on_toolbar(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)out; (void)ud;
	append_json_array(g_toolbar_events, sizeof(g_toolbar_events), &g_toolbar_event_count, in);
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t on_modal(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)out; (void)ud;
	append_json_array(g_modal_results, sizeof(g_modal_results), &g_modal_result_count, in);
	if (g_modal_chain_on_submit) {
		g_modal_chain_on_submit = 0;
		nsgo_nativeext_buffer_v1 vdoc_out;
		memset(&vdoc_out, 0, sizeof(vdoc_out));
		vdoc_out.ptr = (uint8_t *)g_chain_vdoc_resp;
		vdoc_out.cap = sizeof(g_chain_vdoc_resp) - 1;
		g_chain_vdoc_status = (int)invoke_host(
			"nativeidea.editor.v1",
			"openVirtualDocument",
			"{\"id\":\"chained-vdoc\",\"title\":\"Chained.sql\",\"language_id\":\"sql\",\"content\":\"SELECT 99;\",\"focus\":true}",
			NULL,
			&vdoc_out
		);
		g_chain_vdoc_resp[vdoc_out.len < sizeof(g_chain_vdoc_resp) ? vdoc_out.len : sizeof(g_chain_vdoc_resp) - 1] = '\0';
		g_chain_tb_status = (int)invoke_host(
			"nativeidea.editor.v1",
			"setEditorToolbar",
			"{\"id\":\"chained-bar\",\"language_id\":\"sql\",\"items\":[{\"id\":\"status\",\"kind\":\"badge\",\"label\":\"chained-v1\"}]}",
			on_toolbar,
			NULL
		);
		g_chain_dlg_status = (int)invoke_host(
			"nativeidea.ui.v1",
			"showModalDialog",
			"{\"id\":\"chained-dlg-2\",\"title\":\"Chained Dialog 2\",\"status_banner\":{\"severity\":\"info\",\"text\":\"Step 2\"},\"buttons\":[{\"id\":\"close\",\"label\":\"Close\",\"primary\":true}]}",
			on_modal,
			NULL
		);
	}
	if (g_modal_return_error) {
		return NSGO_NATIVEEXT_ERR_INTERNAL;
	}
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t on_pick(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)out; (void)ud;
	g_pick_count++;
	copy_in_str(g_pick_result, sizeof(g_pick_result), in);
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t on_save(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)out; (void)ud;
	g_save_count++;
	copy_in_str(g_save_result, sizeof(g_save_result), in);
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t on_gutter(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)out; (void)ud;
	g_gutter_clicks++;
	copy_in_str(g_gutter_event, sizeof(g_gutter_event), in);
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t on_completion(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)ud;
	g_comp_calls++;
	extract_json_path(in, g_last_lang_path, sizeof(g_last_lang_path));
	return write_resp(out, "{\"items\":[{\"label\":\"SELECT_VSQL\",\"insert_text\":\"SELECT * FROM users\",\"kind\":\"keyword\"}]}");
}

static nsgo_nativeext_status_t on_hover(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)ud;
	g_hover_calls++;
	extract_json_path(in, g_last_lang_path, sizeof(g_last_lang_path));
	return write_resp(out, "{\"handled\":true,\"markdown\":\"**Virtual SQL Table** users\"}");
}

static nsgo_nativeext_status_t on_format(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)ud;
	g_format_calls++;
	extract_json_path(in, g_last_lang_path, sizeof(g_last_lang_path));
	return write_resp(out, "{\"handled\":true,\"edits\":[{\"start_line\":0,\"start_column\":0,\"end_line\":0,\"end_column\":6,\"new_text\":\"SELECT\"}]}");
}

static nsgo_nativeext_status_t on_definition(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)ud;
	g_def_calls++;
	extract_json_path(in, g_last_lang_path, sizeof(g_last_lang_path));
	char resp[1024];
	snprintf(resp, sizeof(resp), "{\"handled\":true,\"locations\":[{\"path\":\"%s\",\"line\":0,\"column\":7}]}", g_vdoc_id_for_lang);
	return write_resp(out, resp);
}

static nsgo_nativeext_status_t on_code_action(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)ud;
	g_code_action_calls++;
	extract_json_path(in, g_last_lang_path, sizeof(g_last_lang_path));
	char resp[1024];
	snprintf(resp, sizeof(resp), "{\"actions\":[{\"id\":\"fix-sql\",\"title\":\"Uppercase SELECT\",\"kind\":\"quickfix\",\"edit\":{\"edits\":{\"%s\":[{\"start_line\":0,\"start_column\":0,\"end_line\":0,\"end_column\":6,\"new_text\":\"SELECT\"}]}}}]}", g_vdoc_id_for_lang);
	return write_resp(out, resp);
}

static nsgo_nativeext_status_t on_rename(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)ud;
	g_rename_calls++;
	extract_json_path(in, g_last_lang_path, sizeof(g_last_lang_path));
	char resp[1024];
	snprintf(resp, sizeof(resp), "{\"handled\":true,\"mode\":\"replace\",\"edits\":{\"%s\":[{\"start_line\":0,\"start_column\":14,\"end_line\":0,\"end_column\":19,\"new_text\":\"accounts\"}]}}", g_vdoc_id_for_lang);
	return write_resp(out, resp);
}

static nsgo_nativeext_status_t invoke_host(
	const char *svc, const char *method, const char *json_in,
	nsgo_nativeext_handler_fn cb, nsgo_nativeext_buffer_v1 *out
) {
	uint8_t local[8192];
	nsgo_nativeext_buffer_v1 tmp;
	memset(&tmp, 0, sizeof(tmp));
	tmp.ptr = local;
	tmp.cap = sizeof(local);

	nsgo_nativeext_invoke_v1 req;
	memset(&req, 0, sizeof(req));
	req.struct_size = (uint32_t)sizeof(req);
	req.service = sb(svc);
	req.method = sb(method);
	req.payload = sb(json_in);
	req.output = &tmp;
	req.callback = cb;

	nsgo_nativeext_status_t st = g_host.invoke_host(g_host.host_handle, &req);
	if (st != NSGO_NATIVEEXT_OK) {
		return st;
	}
	if (out) {
		out->len = tmp.len;
		if (out->cap < tmp.len) return NSGO_NATIVEEXT_ERR_BUFFER_TOO_SMALL;
		if (tmp.len > 0 && out->ptr) memcpy(out->ptr, tmp.ptr, (size_t)tmp.len);
	}
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t p_init(
	const nsgo_nativeext_host_v1 *host,
	const nsgo_nativeext_bytes_v1 *cfg,
	nsgo_nativeext_handle_t *out
) {
	if (!host || !out) return NSGO_NATIVEEXT_ERR_INVALID_ARG;
	g_host = *host;
	copy_in_str(g_init_config, sizeof(g_init_config), cfg);
	*out = 91;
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
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t p_invoke(
	nsgo_nativeext_handle_t inst,
	const nsgo_nativeext_bytes_v1 *method,
	const nsgo_nativeext_bytes_v1 *in,
	nsgo_nativeext_buffer_v1 *out
) {
	(void)inst;
	char mname[128];
	copy_in_str(mname, sizeof(mname), method);

	char *in_str = (char *)malloc((in ? (size_t)in->len : 0) + 1);
	if (!in_str) return NSGO_NATIVEEXT_ERR_INTERNAL;
	if (in && in->len > 0 && in->ptr) memcpy(in_str, in->ptr, (size_t)in->len);
	in_str[in ? (size_t)in->len : 0] = '\0';

	nsgo_nativeext_status_t st = NSGO_NATIVEEXT_OK;

	if (strcmp(mname, "init_config") == 0) {
		st = write_resp(out, g_init_config);
	} else if (strcmp(mname, "set_recursive_action") == 0) {
		strncpy(g_recursive_action, in_str, sizeof(g_recursive_action) - 1);
		g_recursive_action[sizeof(g_recursive_action) - 1] = '\0';
		g_recursive_last_status = 0;
		g_action_calls = 0;
	} else if (strcmp(mname, "recursive_status") == 0) {
		char buf[128];
		snprintf(buf, sizeof(buf), "{\"calls\":%d,\"last_status\":%d}", g_action_calls, g_recursive_last_status);
		st = write_resp(out, buf);
	} else if (strcmp(mname, "set_vdoc_lang_target") == 0) {
		strncpy(g_vdoc_id_for_lang, in_str, sizeof(g_vdoc_id_for_lang) - 1);
		g_vdoc_id_for_lang[sizeof(g_vdoc_id_for_lang) - 1] = '\0';
	} else if (strcmp(mname, "set_modal_error") == 0) {
		g_modal_return_error = atoi(in_str);
	} else if (strcmp(mname, "set_modal_chain") == 0) {
		g_modal_chain_on_submit = atoi(in_str);
		g_chain_vdoc_status = -1;
		g_chain_tb_status = -1;
		g_chain_dlg_status = -1;
		g_chain_vdoc_resp[0] = '\0';
	} else if (strcmp(mname, "chain_status") == 0) {
		char buf[1536];
		snprintf(buf, sizeof(buf), "{\"vdoc_status\":%d,\"tb_status\":%d,\"dlg_status\":%d,\"vdoc_resp\":%s}",
			g_chain_vdoc_status, g_chain_tb_status, g_chain_dlg_status,
			g_chain_vdoc_resp[0] ? g_chain_vdoc_resp : "null");
		st = write_resp(out, buf);
	} else if (strcmp(mname, "reset_modal_results") == 0) {
		strcpy(g_modal_results, "[");
		g_modal_result_count = 0;
	} else if (strcmp(mname, "modal_results") == 0) {
		char tmp[8200];
		snprintf(tmp, sizeof(tmp), "%s]", g_modal_results);
		st = write_resp(out, tmp);
	} else if (strcmp(mname, "toolbar_events") == 0) {
		char tmp[8200];
		snprintf(tmp, sizeof(tmp), "%s]", g_toolbar_events);
		st = write_resp(out, tmp);
	} else if (strcmp(mname, "last_action_event") == 0) {
		st = write_resp(out, g_last_action_event);
	} else if (strcmp(mname, "pick_result") == 0) {
		st = write_resp(out, g_pick_result);
	} else if (strcmp(mname, "save_result") == 0) {
		st = write_resp(out, g_save_result);
	} else if (strcmp(mname, "gutter_event") == 0) {
		st = write_resp(out, g_gutter_event);
	} else if (strcmp(mname, "stats") == 0) {
		char buf[1024];
		snprintf(buf, sizeof(buf),
			"{\"action_calls\":%d,\"toolbar_events\":%d,\"modal_results\":%d,\"pick_count\":%d,\"save_count\":%d,\"gutter_clicks\":%d,\"comp_calls\":%d,\"hover_calls\":%d,\"format_calls\":%d,\"def_calls\":%d,\"code_action_calls\":%d,\"rename_calls\":%d,\"last_lang_path\":\"%s\"}",
			g_action_calls, g_toolbar_event_count, g_modal_result_count, g_pick_count, g_save_count,
			g_gutter_clicks, g_comp_calls, g_hover_calls, g_format_calls, g_def_calls, g_code_action_calls,
			g_rename_calls, g_last_lang_path);
		st = write_resp(out, buf);
	} else if (strcmp(mname, "editor.openVirtualDocument") == 0) {
		st = invoke_host("nativeidea.editor.v1", "openVirtualDocument", in_str, NULL, out);
	} else if (strcmp(mname, "editor.getDocument") == 0) {
		st = invoke_host("nativeidea.editor.v1", "getDocument", in_str, NULL, out);
	} else if (strcmp(mname, "editor.applyEdit") == 0) {
		st = invoke_host("nativeidea.editor.v1", "applyEdit", in_str, NULL, out);
	} else if (strcmp(mname, "editor.setEditorToolbar") == 0) {
		st = invoke_host("nativeidea.editor.v1", "setEditorToolbar", in_str, on_toolbar, out);
	} else if (strcmp(mname, "editor.setGutterMarkers") == 0) {
		st = invoke_host("nativeidea.editor.v1", "setGutterMarkers", in_str, on_gutter, out);
	} else if (strcmp(mname, "editor.setDiagnostics") == 0) {
		st = invoke_host("nativeidea.editor.v1", "setDiagnostics", in_str, NULL, out);
	} else if (strcmp(mname, "editor.executeAction") == 0) {
		st = invoke_host("nativeidea.editor.v1", "executeAction", in_str, NULL, out);
	} else if (strcmp(mname, "editor.showLocations") == 0) {
		st = invoke_host("nativeidea.editor.v1", "showLocations", in_str, NULL, out);
	} else if (strcmp(mname, "workspace.applyWorkspaceEdit") == 0) {
		st = invoke_host("nativeidea.workspace.v1", "applyWorkspaceEdit", in_str, NULL, out);
	} else if (strcmp(mname, "actions.register") == 0) {
		st = invoke_host("nativeidea.actions.v1", "register", in_str, on_action, out);
	} else if (strcmp(mname, "actions.hasAction") == 0) {
		st = invoke_host("nativeidea.actions.v1", "hasAction", in_str, NULL, out);
	} else if (strcmp(mname, "languages.registerAll") == 0) {
		st = invoke_host("nativeidea.languages.v1", "registerCompletionProvider", "{\"id\":\"vsql.comp\",\"languages\":[\"sql\"]}", on_completion, NULL);
		if (st == NSGO_NATIVEEXT_OK) st = invoke_host("nativeidea.languages.v1", "registerHoverProvider", "{\"id\":\"vsql.hover\",\"languages\":[\"sql\"]}", on_hover, NULL);
		if (st == NSGO_NATIVEEXT_OK) st = invoke_host("nativeidea.languages.v1", "registerFormattingProvider", "{\"id\":\"vsql.fmt\",\"languages\":[\"sql\"]}", on_format, NULL);
		if (st == NSGO_NATIVEEXT_OK) st = invoke_host("nativeidea.languages.v1", "registerDefinitionProvider", "{\"id\":\"vsql.def\",\"languages\":[\"sql\"]}", on_definition, NULL);
		if (st == NSGO_NATIVEEXT_OK) st = invoke_host("nativeidea.languages.v1", "registerCodeActionProvider", "{\"id\":\"vsql.ca\",\"languages\":[\"sql\"]}", on_code_action, NULL);
		if (st == NSGO_NATIVEEXT_OK) st = invoke_host("nativeidea.languages.v1", "registerRenameProvider", "{\"id\":\"vsql.ren\",\"languages\":[\"sql\"]}", on_rename, NULL);
	} else if (strcmp(mname, "ui.showModalDialog") == 0) {
		st = invoke_host("nativeidea.ui.v1", "showModalDialog", in_str, on_modal, out);
	} else if (strcmp(mname, "ui.updateModalDialog") == 0) {
		st = invoke_host("nativeidea.ui.v1", "updateModalDialog", in_str, NULL, out);
	} else if (strcmp(mname, "ui.closeModalDialog") == 0) {
		st = invoke_host("nativeidea.ui.v1", "closeModalDialog", in_str, NULL, out);
	} else if (strcmp(mname, "ui.pickFiles") == 0) {
		st = invoke_host("nativeidea.ui.v1", "pickFiles", in_str, on_pick, out);
	} else if (strcmp(mname, "ui.chooseSaveDestination") == 0) {
		st = invoke_host("nativeidea.ui.v1", "chooseSaveDestination", in_str, on_save, out);
	} else {
		st = NSGO_NATIVEEXT_ERR_NOT_FOUND;
	}

	free(in_str);
	return st;
}

NSGO_NATIVEEXT_EXPORT nsgo_nativeext_status_t nsgo_nativeext_entry_v1(
	const nsgo_nativeext_handshake_v1 *hs,
	nsgo_nativeext_descriptor_v1 *out
) {
	if (!hs || !out) return NSGO_NATIVEEXT_ERR_ABI_MISMATCH;
	memset(out, 0, sizeof(*out));
	out->struct_size = (uint32_t)sizeof(*out);
	out->abi_major = NSGO_NATIVEEXT_ABI_MAJOR;
	out->abi_minor = NSGO_NATIVEEXT_ABI_MINOR;
	out->flags = NSGO_NATIVEEXT_FLAG_NONE;
	out->required_capabilities = NSGO_NATIVEEXT_CAP_HOST_SERVICE;
	out->id = sb("` + id + `");
	out->name = sb("` + name + `");
	out->version = sb("` + version + `");
	out->initialize = p_init;
	out->activate = p_activate;
	out->deactivate = p_deactivate;
	out->destroy = p_destroy;
	out->invoke = p_invoke;
	return NSGO_NATIVEEXT_OK;
}
`
	srcPath := filepath.Join(dir, "batchb_fixture.c")
	if err := os.WriteFile(srcPath, []byte(cSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	ext := ".so"
	if runtime.GOOS == "darwin" {
		ext = ".dylib"
	} else if runtime.GOOS == "windows" {
		ext = ".dll"
	}
	outPath := filepath.Join(dir, "libbatchbfixture"+ext)
	cc, err := exec.LookPath("cc")
	if err != nil {
		cc, err = exec.LookPath("clang")
	}
	if err != nil {
		t.Skip("no C compiler available for batch B fixture plugin")
	}
	args := []string{"-shared", "-O2", "-I", dir, srcPath, "-o", outPath}
	if runtime.GOOS != "windows" {
		args = append([]string{"-fPIC"}, args...)
	}
	if out, err := exec.Command(cc, args...).CombinedOutput(); err != nil {
		t.Fatalf("compile batch B fixture failed: %v\n%s", err, out)
	}
	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return outPath, target, format, hex.EncodeToString(sum[:])
}

func buildBatchBPluginPackage(t *testing.T, pluginID string, priv ed25519.PrivateKey) []byte {
	t.Helper()
	libPath, target, format, libSHA := compileBatchBFixturePlugin(t, pluginID, "Batch B Fixture", "1.0.0")
	stageDir := t.TempDir()
	libName := filepath.Base(libPath)
	if err := os.MkdirAll(filepath.Join(stageDir, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	libBytes, err := os.ReadFile(libPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageDir, "lib", libName), libBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	pluginYAML := fmt.Sprintf(`schema_version: 1
id: %s
name: "Batch B Fixture"
publisher: acme
version: "1.0.0"
min_ide_version: "0.1.0"
permissions:
  - host_service
activation_events:
  - onStartup
`, pluginID)
	extYAML := fmt.Sprintf(`schema_version: 1
id: %s
name: "Batch B Fixture"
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
`, pluginID, target, libName, format, libSHA)
	if err := os.WriteFile(filepath.Join(stageDir, "nativeidea-plugin.yaml"), []byte(pluginYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageDir, "nativeext.yaml"), []byte(extYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := pluginapi.SignDirectory(stageDir, pluginID, "1.0.0", target, "acme-k1", priv, true); err != nil {
		t.Fatal(err)
	}
	pkgBytes, err := pluginapi.BuildPackageZIP(stageDir)
	if err != nil {
		t.Fatal(err)
	}
	return pkgBytes
}

func startBatchBHostFixtures(t *testing.T, pluginIDs ...string) (*nsgotest.App, *workbench, string, func(pluginID, method string, payload any) ([]byte, error)) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pkgs := make([][]byte, 0, len(pluginIDs))
	for _, pid := range pluginIDs {
		pkgs = append(pkgs, buildBatchBPluginPackage(t, pid, priv))
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {}\n")

	var w *workbench
	pluginRoot := filepath.Join(t.TempDir(), "plugins")
	t.Cleanup(func() { _ = plugins.RemoveReadOnlyTree(pluginRoot) })
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setProjectTrust(root, true, false)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 740))

	policy := plugins.TrustPolicy{
		AllowUnverified: true,
		PublisherKeys:   map[string][]ed25519.PublicKey{"acme": {pub}},
	}
	app.Post(func() {
		w.plugins.resetRoot(pluginRoot, policy)
		for _, pkgBytes := range pkgs {
			if _, err := w.plugins.manager.InstallPackageBytes(context.Background(), pkgBytes, plugins.SourceLocal, false); err != nil {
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
		for _, pid := range pluginIDs {
			if findLoadedExtension(w.plugins.host, pid) == nil {
				return false
			}
		}
		return true
	})

	invokeExt := func(pluginID, method string, payload any) ([]byte, error) {
		var (
			out  []byte
			err  error
			done bool
		)
		app.Post(func() {
			defer func() { done = true }()
			ext := findLoadedExtension(w.plugins.host, pluginID)
			if ext == nil {
				err = fmt.Errorf("extension %s not loaded", pluginID)
				return
			}
			var in []byte
			switch v := payload.(type) {
			case nil:
			case string:
				in = []byte(v)
			default:
				in, err = json.Marshal(payload)
				if err != nil {
					return
				}
			}
			out, err = ext.Invoke(method, in)
		})
		app.WaitUntil(uiWait, func() bool { return done })
		return out, err
	}

	return app, w, root, invokeExt
}

func startBatchBHostFixture(t *testing.T, pluginID string) (*nsgotest.App, *workbench, string, func(method string, payload any) ([]byte, error)) {
	t.Helper()
	app, w, root, invokeFor := startBatchBHostFixtures(t, pluginID)
	return app, w, root, func(method string, payload any) ([]byte, error) {
		return invokeFor(pluginID, method, payload)
	}
}

func TestPluginV040BatchBEditorAndActionsEndToEnd(t *testing.T) {
	const pluginID = "acme.batchbeditor"
	app, w, root, invokeExt := startBatchBHostFixture(t, pluginID)

	// 0. Verify InitConfig contains host-provisioned data_dir and cache_dir.
	cfgBytes, err := invokeExt("init_config", nil)
	if err != nil {
		t.Fatalf("init_config: %v", err)
	}
	var initCfg pluginapi.InitConfig
	if err := json.Unmarshal(cfgBytes, &initCfg); err != nil {
		t.Fatalf("decode InitConfig: %v (%s)", err, cfgBytes)
	}
	if initCfg.PluginID != pluginID || initCfg.DataDir == "" || initCfg.CacheDir == "" {
		t.Fatalf("expected non-empty plugin_id/data_dir/cache_dir in InitConfig, got %+v", initCfg)
	}

	// Open a normal project file first so we can verify getDocument on both project & virtual buffers.
	app.Post(func() {
		w.openFile(w.project.Get().root, "main.go", false)
	})
	app.WaitUntil(uiWait, func() bool {
		return w.active.Get() != nil && w.active.Get().path.Get() == "main.go"
	})

	// 1. openVirtualDocument: create in-memory SQL scratch doc.
	vdocRaw, err := invokeExt("editor.openVirtualDocument", pluginapi.OpenVirtualDocumentRequest{
		ID:         "console-1",
		Title:      "Query 1.sql",
		LanguageID: "sql",
		Content:    "select * from users;",
		Focus:      true,
	})
	if err != nil {
		t.Fatalf("openVirtualDocument: %v", err)
	}
	var vdocResp pluginapi.OpenVirtualDocumentResponse
	if err := json.Unmarshal(vdocRaw, &vdocResp); err != nil {
		t.Fatalf("decode openVirtualDocument: %v", err)
	}
	if vdocResp.DocumentID == "" || vdocResp.Path != "" {
		t.Fatalf("unexpected openVirtualDocument response: %+v", vdocResp)
	}
	app.WaitFor("id:document-tab >> text:Query 1.sql", uiWait)

	// Reuse same plugin+ID updates in place without creating a second tab.
	vdocReuseRaw, err := invokeExt("editor.openVirtualDocument", pluginapi.OpenVirtualDocumentRequest{
		ID:         "console-1",
		Title:      "Console 1.sql",
		LanguageID: "sql",
		Content:    "select * from users",
		Focus:      true,
	})
	if err != nil {
		t.Fatalf("openVirtualDocument reuse: %v", err)
	}
	var vdocReuseResp pluginapi.OpenVirtualDocumentResponse
	if err := json.Unmarshal(vdocReuseRaw, &vdocReuseResp); err != nil {
		t.Fatal(err)
	}
	if vdocReuseResp.DocumentID != vdocResp.DocumentID {
		t.Fatalf("expected reused DocumentID %q, got %q", vdocResp.DocumentID, vdocReuseResp.DocumentID)
	}
	var tabCount int
	app.Post(func() { tabCount = len(w.allTabs()) })
	app.WaitUntil(uiWait, func() bool { return tabCount > 0 })
	if tabCount != 2 { // main.go + Console 1.sql
		t.Fatalf("expected 2 open tabs after virtual doc reuse, got %d", tabCount)
	}
	app.WaitFor("id:document-tab >> text:Console 1.sql", uiWait)

	// 2. ReadOnly virtual doc enforcement (both ApplyEdit RPC and UI editorChanged).
	roRaw, err := invokeExt("editor.openVirtualDocument", pluginapi.OpenVirtualDocumentRequest{
		ID:         "ddl-ro",
		Title:      "DDL.sql",
		LanguageID: "sql",
		Content:    "CREATE TABLE users (id INT);",
		ReadOnly:   true,
		Focus:      false,
	})
	if err != nil {
		t.Fatalf("openVirtualDocument readonly: %v", err)
	}
	var roResp pluginapi.OpenVirtualDocumentResponse
	_ = json.Unmarshal(roRaw, &roResp)
	start0, end6 := 0, 6
	if _, err := invokeExt("editor.applyEdit", pluginapi.ApplyEditRequest{
		DocumentID: roResp.DocumentID,
		Edits:      []pluginapi.EditorTextEdit{{StartOffsetUTF8: &start0, EndOffsetUTF8: &end6, Text: "DROP"}},
	}); err == nil {
		t.Fatalf("expected ApplyEdit on ReadOnly virtual document to be rejected")
	}
	var roMutated bool
	app.Post(func() {
		vb := w.plugins.findVirtualBuffer(roResp.DocumentID)
		before := vb.text
		w.editorChanged(vb, "MUTATED")
		roMutated = vb.text != before
	})
	app.WaitUntil(uiWait, func() bool { return true })
	if roMutated {
		t.Fatalf("expected UI editorChanged to refuse mutating ReadOnly virtual document")
	}

	// 3. PersistPath confinement: valid inside data_dir succeeds; traversal / outside fails.
	if _, err := invokeExt("editor.openVirtualDocument", pluginapi.OpenVirtualDocumentRequest{
		ID:          "bad-traverse",
		Title:       "Bad",
		PersistPath: "../escape.sql",
	}); err == nil {
		t.Fatalf("expected path traversal persist_path to be rejected")
	}
	if _, err := invokeExt("editor.openVirtualDocument", pluginapi.OpenVirtualDocumentRequest{
		ID:          "bad-abs",
		Title:       "BadAbs",
		PersistPath: filepath.Join(root, "main.go"),
	}); err == nil {
		t.Fatalf("expected persist_path outside data_dir/scratchDir to be rejected")
	}
	persistedRaw, err := invokeExt("editor.openVirtualDocument", pluginapi.OpenVirtualDocumentRequest{
		ID:          "persisted-1",
		Title:       "Saved.sql",
		LanguageID:  "sql",
		Content:     "SELECT 42;",
		PersistPath: "consoles/saved.sql",
		Focus:       false,
	})
	if err != nil {
		t.Fatalf("openVirtualDocument persisted: %v", err)
	}
	var persistedResp pluginapi.OpenVirtualDocumentResponse
	_ = json.Unmarshal(persistedRaw, &persistedResp)
	if persistedResp.Path == "" {
		t.Fatalf("expected non-empty Path for persisted virtual document")
	}
	if raw, err := os.ReadFile(persistedResp.Path); err != nil || string(raw) != "SELECT 42;" {
		t.Fatalf("persisted file content mismatch: raw=%q err=%v", string(raw), err)
	}

	// 4. getDocument: DocumentID takes precedence over Path; works on both virtual & normal buffers.
	docByIDRaw, err := invokeExt("editor.getDocument", pluginapi.GetDocumentRequest{
		DocumentID: vdocResp.DocumentID,
		Path:       "main.go", // must be ignored in favor of DocumentID
	})
	if err != nil {
		t.Fatalf("getDocument by ID: %v", err)
	}
	var docByID pluginapi.GetDocumentResponse
	_ = json.Unmarshal(docByIDRaw, &docByID)
	if !docByID.HasDocument || docByID.Document == nil || docByID.Document.ID != vdocResp.DocumentID ||
		docByID.Document.LanguageID != "sql" || docByID.Document.Text != "select * from users" {
		t.Fatalf("unexpected getDocument by ID response: %+v", docByID)
	}

	docByPathRaw, err := invokeExt("editor.getDocument", pluginapi.GetDocumentRequest{Path: "main.go"})
	if err != nil {
		t.Fatalf("getDocument by path: %v", err)
	}
	var docByPath pluginapi.GetDocumentResponse
	_ = json.Unmarshal(docByPathRaw, &docByPath)
	if !docByPath.HasDocument || docByPath.Document == nil || docByPath.Document.Path != "main.go" || !strings.Contains(docByPath.Document.Text, "package main") {
		t.Fatalf("unexpected getDocument by path response: %+v", docByPath)
	}

	// ApplyEdit on writable virtual doc marks it dirty and increments version.
	if _, err := invokeExt("editor.applyEdit", pluginapi.ApplyEditRequest{
		DocumentID: vdocResp.DocumentID,
		Edits:      []pluginapi.EditorTextEdit{{StartOffsetUTF8: &start0, EndOffsetUTF8: &end6, Text: "select"}},
	}); err != nil {
		t.Fatalf("applyEdit writable virtual doc: %v", err)
	}

	// 5. setEditorToolbar: AND matching, rendering native controls, event delivery, clear on empty.
	if _, err := invokeExt("editor.setEditorToolbar", pluginapi.SetEditorToolbarRequest{
		ID:         "sql-bar",
		DocumentID: vdocResp.DocumentID,
		LanguageID: "sql",
		Glob:       "*.sql",
		Items: []pluginapi.ViewToolbarItem{
			{ID: "run", Kind: pluginapi.ToolbarItemButton, Label: "Run SQL", Primary: true},
			{ID: "ro", Kind: pluginapi.ToolbarItemToggle, Label: "Tx", Active: false},
			{ID: "target", Kind: pluginapi.ToolbarItemSelect, Value: "primary", Options: []string{"primary", "replica"}},
			{ID: "limit", Kind: pluginapi.ToolbarItemInput, Placeholder: "Limit", Value: "100"},
			{Kind: pluginapi.ToolbarItemSeparator},
			{Kind: pluginapi.ToolbarItemSpacer},
			{ID: "badge", Kind: pluginapi.ToolbarItemBadge, Label: "PG16"},
		},
	}); err != nil {
		t.Fatalf("setEditorToolbar: %v", err)
	}
	// Register a second toolbar with mismatched Glob to verify AND semantics exclude it.
	if _, err := invokeExt("editor.setEditorToolbar", pluginapi.SetEditorToolbarRequest{
		ID:         "mismatch-bar",
		DocumentID: vdocResp.DocumentID,
		LanguageID: "sql",
		Glob:       "*.go",
		Items:      []pluginapi.ViewToolbarItem{{ID: "nope", Kind: pluginapi.ToolbarItemButton, Label: "ShouldNotShow"}},
	}); err != nil {
		t.Fatalf("setEditorToolbar mismatch: %v", err)
	}

	app.WaitFor("id:plugin-editor-toolbar.sql-bar", uiWait)
	if app.Exists("id:plugin-editor-toolbar.mismatch-bar") {
		t.Fatalf("expected AND-mismatched toolbar not to render")
	}
	if !app.Exists("id:plugin-editor-toolbar.sql-bar.badge") {
		t.Fatalf("expected badge item in editor toolbar")
	}

	// Click button, toggle, and type+submit input -> verify ViewEvents delivered.
	app.Press("id:plugin-editor-toolbar.sql-bar.run")
	app.Press("id:plugin-editor-toolbar.sql-bar.ro")
	app.Type("id:plugin-editor-toolbar.sql-bar.limit", "50")
	app.Submit("id:plugin-editor-toolbar.sql-bar.limit")

	app.WaitUntil(uiWait, func() bool {
		raw, _ := invokeExt("toolbar_events", nil)
		return strings.Contains(string(raw), `"item_id":"run"`) &&
			strings.Contains(string(raw), `"item_id":"ro"`) &&
			strings.Contains(string(raw), `"event_type":"submit"`)
	})
	tbRaw, err := invokeExt("toolbar_events", nil)
	if err != nil {
		t.Fatal(err)
	}
	var tbEvents []pluginapi.ViewEvent
	if err := json.Unmarshal(tbRaw, &tbEvents); err != nil {
		t.Fatalf("decode toolbar events: %v (%s)", err, tbRaw)
	}
	var sawRun, sawToggleTrue, sawSubmit bool
	for _, ev := range tbEvents {
		if ev.DocumentID != vdocResp.DocumentID {
			t.Fatalf("expected toolbar event DocumentID=%q, got %+v", vdocResp.DocumentID, ev)
		}
		if ev.ItemID == "run" && ev.EventType == pluginapi.ViewEventToolbar {
			sawRun = true
		}
		if ev.ItemID == "ro" && ev.EventType == pluginapi.ViewEventChange && ev.BoolValue {
			sawToggleTrue = true
		}
		if ev.ItemID == "limit" && ev.EventType == pluginapi.ViewEventSubmit && strings.Contains(ev.Value, "50") {
			sawSubmit = true
		}
	}
	if !sawRun || !sawToggleTrue || !sawSubmit {
		t.Fatalf("missing toolbar events: run=%v toggle=%v submit=%v all=%+v", sawRun, sawToggleTrue, sawSubmit, tbEvents)
	}

	// Clear toolbar with empty Items.
	if _, err := invokeExt("editor.setEditorToolbar", pluginapi.SetEditorToolbarRequest{
		ID:    "sql-bar",
		Items: nil,
	}); err != nil {
		t.Fatalf("clear setEditorToolbar: %v", err)
	}
	app.WaitUntil(uiWait, func() bool {
		return !app.Exists("id:plugin-editor-toolbar.sql-bar")
	})

	// 6. Virtual doc integration: gutter markers, diagnostics, and all 6 language providers!
	if _, err := invokeExt("editor.setGutterMarkers", pluginapi.SetGutterMarkersRequest{
		Namespace: "sql-exec",
		Path:      vdocResp.DocumentID,
		Markers: []pluginapi.GutterMarker{
			{ID: "exec-line-0", Line: 0, IconName: "run", Tooltip: "Execute statement", Payload: "stmt-0"},
		},
	}); err != nil {
		t.Fatalf("setGutterMarkers on virtual doc: %v", err)
	}
	if _, err := invokeExt("editor.setDiagnostics", pluginapi.SetDiagnosticsRequest{
		Path: vdocResp.DocumentID,
		Diagnostics: []pluginapi.EditorDiagnostic{
			{
				Range:    pluginapi.EditorRange{Start: pluginapi.EditorPosition{Line: 0, Column: 0}, End: pluginapi.EditorPosition{Line: 0, Column: 6}},
				Severity: "warning",
				Code:     "SQL001",
				Message:  "Prefer uppercase SELECT",
			},
		},
	}); err != nil {
		t.Fatalf("setDiagnostics on virtual doc: %v", err)
	}
	var gutterFound, diagFound bool
	app.Post(func() {
		vb := w.plugins.findVirtualBuffer(vdocResp.DocumentID)
		diags := w.pluginProblemsForBuffer(vb)
		diagFound = len(diags) == 1 && diags[0].Code == "SQL001"
		iconsFn := w.watchPluginGutterIcons(w.cx, vb)
		marks := iconsFn()
		if len(marks) == 1 && marks[0].line == 0 {
			gutterFound = true
			marks[0].run()
		}
	})
	app.WaitUntil(uiWait, func() bool { return gutterFound && diagFound })
	gutterEvRaw, _ := invokeExt("gutter_event", nil)
	if !strings.Contains(string(gutterEvRaw), `"marker_id":"exec-line-0"`) || !strings.Contains(string(gutterEvRaw), `"payload":"stmt-0"`) {
		t.Fatalf("unexpected gutter marker click event: %s", gutterEvRaw)
	}

	// Register all 6 language providers for "sql" and verify each works on the virtual document.
	if _, err := invokeExt("set_vdoc_lang_target", vdocResp.DocumentID); err != nil {
		t.Fatal(err)
	}
	if _, err := invokeExt("languages.registerAll", nil); err != nil {
		t.Fatalf("languages.registerAll: %v", err)
	}
	var langCheckDone bool
	var langCheckErr error
	app.Post(func() {
		defer func() { langCheckDone = true }()
		vb := w.plugins.findVirtualBuffer(vdocResp.DocumentID)
		vPath := filepath.ToSlash(bufferPluginPath(vb))
		ctx := context.Background()

		// Completion
		compProvs := w.matchingPluginCompletionProviders(vb.fileType)
		compItems, _ := invokePluginCompletionProviders(ctx, w.cx, true, nil, compProvs, pluginapi.CompletionProviderRequest{
			Path: vPath, LanguageID: vb.fileType, Line: 0, Column: 0, Text: vb.text,
		}, baseeditor.Range{})
		if len(compItems) != 1 || compItems[0].Label != "SELECT_VSQL" {
			langCheckErr = fmt.Errorf("completion on virtual doc failed: %+v", compItems)
			return
		}

		// Hover
		hoverProvs := w.matchingPluginHoverProviders(vb.fileType)
		md, _, handled := invokePluginHoverProviders(ctx, w.cx, true, nil, hoverProvs, pluginapi.HoverProviderRequest{
			Path: vPath, LanguageID: vb.fileType, Line: 0, Column: 14, Text: vb.text,
		})
		if !handled || !strings.Contains(md, "Virtual SQL Table") {
			langCheckErr = fmt.Errorf("hover on virtual doc failed: handled=%v md=%q", handled, md)
			return
		}

		// Definition targeting virtual doc
		defProvs := w.matchingPluginDefinitionProviders(vb.fileType)
		vSnap := w.plugins.snapshotVirtualDocKeys(false)
		locs, _, defHandled := invokePluginDefinitionProvidersWithVirtual(ctx, w.cx, true, nil, root, nil, vSnap, defProvs, pluginapi.DefinitionProviderRequest{
			Path: vPath, LanguageID: vb.fileType, Line: 0, Column: 14, Text: vb.text,
		})
		if !defHandled || len(locs) != 1 || locs[0].Path != vdocResp.DocumentID {
			langCheckErr = fmt.Errorf("definition on virtual doc failed: handled=%v locs=%+v", defHandled, locs)
			return
		}

		// Formatting on virtual doc
		fmtProvs := w.matchingPluginFormattingProviders(vb.fileType)
		rawEdits, after, fmtHandled, fmtErr := invokePluginFormattingProviders(ctx, w.cx, true, nil, fmtProvs, pluginapi.FormattingProviderRequest{
			Path: vPath, LanguageID: vb.fileType, Version: vb.version.Get(), Text: vb.text,
		})
		if fmtErr != nil || !fmtHandled || !strings.HasPrefix(after, "SELECT") || len(rawEdits) != 1 {
			langCheckErr = fmt.Errorf("formatting on virtual doc failed: handled=%v after=%q err=%v", fmtHandled, after, fmtErr)
			return
		}
		if applied, applyErr := w.applyPluginFormattingEdits(w.project.Get(), vb, vb.version.Get(), vb.text, rawEdits); applyErr != nil || !applied {
			langCheckErr = fmt.Errorf("applyPluginFormattingEdits on virtual doc failed: applied=%v err=%v", applied, applyErr)
			return
		}

		// Code Actions on virtual doc (includes virtual doc diagnostics + edit targeting virtual doc)
		caProvs := w.matchingPluginCodeActionProviders(vb.fileType, nil)
		actions := invokePluginCodeActionProviders(ctx, w.cx, true, nil, caProvs, pluginapi.CodeActionProviderRequest{
			Path: vPath, LanguageID: vb.fileType, Version: vb.version.Get(), Text: vb.text,
			Diagnostics: w.pluginDiagnosticsInRange(vb, baseeditor.Range{End: baseeditor.Position{Line: 0, Column: 6}}),
		}, nil)
		if len(actions) != 1 || actions[0].action.ID != "fix-sql" {
			langCheckErr = fmt.Errorf("code actions on virtual doc failed: %+v", actions)
			return
		}

		// Rename on virtual doc
		renProvs := w.matchingPluginRenameProviders(vb.fileType)
		wSnap := w.plugins.snapshotVirtualDocKeys(true)
		repEdits, _, hasRep, renErr := invokePluginRenameProvidersBackgroundWithVirtual(ctx, w.cx, true, nil, root, wSnap, renProvs, pluginapi.RenameProviderRequest{
			Path: vPath, LanguageID: vb.fileType, Line: 0, Column: 14, NewName: "accounts", Text: vb.text,
		})
		if renErr != nil || !hasRep || len(repEdits) != 1 || repEdits[0].Path != vdocResp.DocumentID {
			langCheckErr = fmt.Errorf("rename on virtual doc failed: hasRep=%v edits=%+v err=%v", hasRep, repEdits, renErr)
			return
		}
		plan, planErr := readRefactorPlan(ctx, w.project.Get().root, w.refactorSources(), repEdits, "")
		if planErr != nil || len(plan.files) != 1 || !strings.Contains(plan.files[0].after, "accounts") {
			langCheckErr = fmt.Errorf("rename plan on virtual doc failed: plan=%+v err=%v", plan, planErr)
			return
		}
	})
	app.WaitUntil(uiWait, func() bool { return langCheckDone })
	if langCheckErr != nil {
		t.Fatal(langCheckErr)
	}

	// 7. nativeidea.actions.v1 hasAction + executeAction with structured Args.
	if _, err := invokeExt("actions.register", pluginapi.RegisterActionRequest{
		ID:    "acme.batchb.exec",
		Title: "Batch B Execute",
	}); err != nil {
		t.Fatalf("actions.register: %v", err)
	}
	checkHas := func(id string, want bool) {
		t.Helper()
		raw, err := invokeExt("actions.hasAction", pluginapi.HasActionRequest{ID: id})
		if err != nil {
			t.Fatalf("hasAction(%q): %v", id, err)
		}
		var resp pluginapi.HasActionResponse
		if err := json.Unmarshal(raw, &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Exists != want {
			t.Fatalf("hasAction(%q) = %v, want %v", id, resp.Exists, want)
		}
	}
	checkHas("acme.batchb.exec", true)
	checkHas(closeTabID, true)
	checkHas("GotoDeclaration", true)
	checkHas("acme.does.not.exist", false)

	argsJSON := json.RawMessage(`{"source":"toolbar","limit":25,"nested":{"ok":true}}`)
	execRaw, err := invokeExt("editor.executeAction", pluginapi.ExecuteActionRequest{
		ActionID: "acme.batchb.exec",
		Scope:    "editor",
		Args:     argsJSON,
	})
	if err != nil {
		t.Fatalf("executeAction with args: %v", err)
	}
	var execResp pluginapi.ExecuteActionResponse
	_ = json.Unmarshal(execRaw, &execResp)
	if !execResp.Executed {
		t.Fatalf("expected executeAction to execute, got %+v", execResp)
	}
	actEvRaw, _ := invokeExt("last_action_event", nil)
	var actEv pluginapi.ActionInvokeEvent
	if err := json.Unmarshal(actEvRaw, &actEv); err != nil {
		t.Fatalf("decode ActionInvokeEvent: %v (%s)", err, actEvRaw)
	}
	if actEv.ActionID != "acme.batchb.exec" || string(actEv.Args) != string(argsJSON) {
		t.Fatalf("unexpected ActionInvokeEvent: %+v (args=%s)", actEv, actEv.Args)
	}

	// 8. Tab close removes virtual doc from registry, and deactivation cleans up remaining virtual docs.
	var closedCleanly bool
	app.Post(func() {
		vb := w.plugins.findVirtualBuffer(roResp.DocumentID)
		w.removeTabs([]*buffer{vb})
		_, stillTracked := w.plugins.editor.virtualDocs[roResp.DocumentID]
		closedCleanly = !stillTracked
	})
	app.WaitUntil(uiWait, func() bool { return closedCleanly })

	// Deactivate plugin -> remaining virtual docs, toolbars, gutter markers, diagnostics are cleaned up.
	var deactivated bool
	app.Post(func() {
		ext := findLoadedExtension(w.plugins.host, pluginID)
		_ = ext.Deactivate()
		deactivated = true
	})
	app.WaitUntil(uiWait, func() bool { return deactivated })
	var cleanAfterDeact bool
	app.Post(func() {
		cleanAfterDeact = len(w.plugins.editor.virtualDocs) == 0 &&
			len(w.plugins.editor.toolbars) == 0 &&
			len(w.plugins.editor.gutterMarkers) == 0 &&
			len(w.plugins.editor.diagnostics) == 0
	})
	app.WaitUntil(uiWait, func() bool { return cleanAfterDeact })
}

func TestPluginV040BatchBUIStatefulDialogAndPickersEndToEnd(t *testing.T) {
	const pluginID = "acme.batchbui"
	app, w, root, invokeExt := startBatchBHostFixture(t, pluginID)

	// 1. Stateful tabbed ShowModalDialog with read-only Body, StatusBanner, KeepOpen & Disabled buttons.
	if _, err := invokeExt("ui.showModalDialog", pluginapi.ShowModalDialogRequest{
		ID:      "conn.wizard",
		Title:   "Connection Wizard",
		Message: "Configure your target connection",
		Width:   560,
		Tabs: []pluginapi.ModalDialogTab{
			{
				ID:    "general",
				Title: "General",
				Fields: []pluginapi.SettingsField{
					{Key: "host", Type: pluginapi.FieldString, Label: "Host", Default: "127.0.0.1"},
					{Key: "ssl", Type: pluginapi.FieldBool, Label: "Use TLS", Default: true},
				},
			},
			{
				ID:    "preview",
				Title: "Preview",
				Fields: []pluginapi.SettingsField{
					{Key: "note", Type: pluginapi.FieldString, Label: "Note", Default: "prod"},
				},
				Body: &pluginapi.ViewNode{
					ID:   "summary",
					Type: pluginapi.NodeColumn,
					Children: []pluginapi.ViewNode{
						{ID: "hdr", Type: pluginapi.NodeHeading, Text: "Summary"},
						{ID: "kv", Type: pluginapi.NodeKV, Key: "Driver", Value: "pgx"},
						{ID: "bdg", Type: pluginapi.NodeBadge, Text: "TLS", Variant: "success"},
						{ID: "div", Type: pluginapi.NodeDivider},
						{ID: "code", Type: pluginapi.NodeCode, Language: "json", Text: `{"tls":true}`, MaxLines: 3},
						{ID: "spin", Type: pluginapi.NodeSpinner, Text: "Ready"},
						{ID: "prog", Type: pluginapi.NodeProgress, Progress: 0.5, Text: "50%"},
					},
				},
			},
		},
		StatusBanner: &pluginapi.ModalStatusBanner{
			Severity: pluginapi.SeverityInfo,
			Text:     "Enter credentials and click Test",
			Loading:  true,
		},
		Buttons: []pluginapi.ModalDialogButton{
			{ID: "test", Label: "Test Connection", KeepOpen: true},
			{ID: "cancel", Label: "Cancel"},
			{ID: "save", Label: "Save", Primary: true, Disabled: true},
		},
	}); err != nil {
		t.Fatalf("showModalDialog: %v", err)
	}

	app.WaitFor("id:plugin-modal.conn.wizard", uiWait)
	app.WaitFor("id:plugin-modal.status-banner.spinner", uiWait)
	var initialMountSeq uint64
	app.Post(func() { initialMountSeq = w.plugins.ext.modalMountSeq })
	app.WaitUntil(uiWait, func() bool { return initialMountSeq > 0 })

	// Edit field on tab 1, switch to tab 2, edit tab 2 field, switch back -> all values preserved without remount!
	app.Post(func() {
		st := w.plugins.ext.modalDialog.GetUntracked()
		st.values.Update(func(old map[string]any) map[string]any {
			old["host"] = "db.internal"
			return old
		})
	})
	app.Press("id:plugin-modal.tab.preview")
	app.WaitFor("id:plugin-modal.tab.preview.body.hdr", uiWait)
	app.Press("id:plugin-modal.tab.general")
	app.WaitFor("id:plugin-modal.field.host", uiWait)

	// Clicking KeepOpen button fires callback twice while keeping dialog open and preserving Handle.
	app.Press("id:plugin-modal.button.test")
	app.Post(func() {
		st := w.plugins.ext.modalDialog.GetUntracked()
		st.values.Update(func(old map[string]any) map[string]any {
			old["host"] = "db2.internal"
			return old
		})
	})
	app.Press("id:plugin-modal.button.test")
	app.WaitUntil(uiWait, func() bool {
		raw, _ := invokeExt("modal_results", nil)
		var results []pluginapi.ModalDialogResult
		_ = json.Unmarshal(raw, &results)
		return len(results) == 2
	})
	if !app.Exists("id:plugin-modal.conn.wizard") {
		t.Fatalf("expected KeepOpen dialog to remain open after KeepOpen button clicks")
	}
	resRaw, _ := invokeExt("modal_results", nil)
	var results []pluginapi.ModalDialogResult
	_ = json.Unmarshal(resRaw, &results)
	if len(results) != 2 || results[0].DialogID != "conn.wizard" || results[0].ButtonID != "test" || results[0].Cancelled ||
		results[0].Values["host"] != "db.internal" || results[0].Values["note"] != "prod" ||
		results[1].Values["host"] != "db2.internal" {
		t.Fatalf("unexpected KeepOpen modal results: %+v", results)
	}

	// updateModalDialog in-place (signal-driven, ZERO dialog remount!).
	if _, err := invokeExt("ui.updateModalDialog", pluginapi.UpdateModalDialogRequest{
		ID:    "conn.wizard",
		Title: "Connection Wizard (Verified)",
		StatusBanner: &pluginapi.ModalStatusBanner{
			Severity: pluginapi.SeveritySuccess,
			Text:     "Connection OK",
			Loading:  false,
		},
		FieldValues:    map[string]any{"host": "verified.internal"},
		FieldDisabled:  map[string]bool{"host": true},
		ButtonDisabled: map[string]bool{"save": false},
		Body:           &pluginapi.ViewNode{ID: "info", Type: pluginapi.NodeText, Text: "Latency 4ms"},
	}); err != nil {
		t.Fatalf("updateModalDialog: %v", err)
	}
	app.WaitFor("id:plugin-modal.conn.wizard >> text:Connection Wizard (Verified)", uiWait)
	app.WaitFor("id:plugin-modal.status-banner >> text:Connection OK", uiWait)
	app.WaitFor("id:plugin-modal.conn.wizard >> text:Latency 4ms", uiWait)
	if app.Exists("id:plugin-modal.status-banner.spinner") {
		t.Fatalf("expected spinner to hide when Loading=false")
	}
	var mountAfterUpdate uint64
	app.Post(func() { mountAfterUpdate = w.plugins.ext.modalMountSeq })
	app.WaitUntil(uiWait, func() bool { return mountAfterUpdate > 0 })
	if mountAfterUpdate != initialMountSeq {
		t.Fatalf("updateModalDialog remounted dialog! before=%d after=%d", initialMountSeq, mountAfterUpdate)
	}

	// ClearStatusBanner: true clears the banner explicitly.
	if _, err := invokeExt("ui.updateModalDialog", pluginapi.UpdateModalDialogRequest{
		ID:                "conn.wizard",
		ClearStatusBanner: true,
	}); err != nil {
		t.Fatalf("updateModalDialog ClearStatusBanner: %v", err)
	}
	app.WaitUntil(uiWait, func() bool { return !app.Exists("id:plugin-modal.status-banner") })

	// closeModalDialog closes silently WITHOUT emitting a Cancelled: true callback.
	if _, err := invokeExt("ui.closeModalDialog", pluginapi.CloseModalDialogRequest{ID: "conn.wizard"}); err != nil {
		t.Fatalf("closeModalDialog: %v", err)
	}
	app.WaitUntil(uiWait, func() bool { return !app.Exists("id:plugin-modal.conn.wizard") })
	// Give any pending UI tick a chance to settle, then verify still exactly 2 results (no Cancelled!).
	time.Sleep(30 * time.Millisecond)
	resRawAfterClose, _ := invokeExt("modal_results", nil)
	var afterClose []pluginapi.ModalDialogResult
	_ = json.Unmarshal(resRawAfterClose, &afterClose)
	if len(afterClose) != 2 {
		t.Fatalf("closeModalDialog MUST NOT emit Cancelled callback; got %+v", afterClose)
	}

	// 2. Escape cancels open modal dialog once with Cancelled: true.
	_, _ = invokeExt("reset_modal_results", nil)
	if _, err := invokeExt("ui.showModalDialog", pluginapi.ShowModalDialogRequest{
		ID:    "esc.dialog",
		Title: "Press Escape",
	}); err != nil {
		t.Fatalf("showModalDialog esc: %v", err)
	}
	app.WaitFor("id:plugin-modal.esc.dialog", uiWait)
	app.Key("escape")
	app.WaitUntil(uiWait, func() bool {
		if app.Exists("id:plugin-modal.esc.dialog") {
			return false
		}
		raw, _ := invokeExt("modal_results", nil)
		var r []pluginapi.ModalDialogResult
		_ = json.Unmarshal(raw, &r)
		return len(r) == 1 && r[0].Cancelled
	})

	// 3. Non-KeepOpen button closes dialog and detaches Handle even if callback returns an error.
	_, _ = invokeExt("reset_modal_results", nil)
	_, _ = invokeExt("set_modal_error", "1")
	if _, err := invokeExt("ui.showModalDialog", pluginapi.ShowModalDialogRequest{
		ID:    "err.dialog",
		Title: "Error On Submit",
		Buttons: []pluginapi.ModalDialogButton{
			{ID: "apply", Label: "Apply", Primary: true},
		},
	}); err != nil {
		t.Fatalf("showModalDialog err: %v", err)
	}
	app.WaitFor("id:plugin-modal.err.dialog", uiWait)
	app.Press("id:plugin-modal.button.apply")
	app.WaitUntil(uiWait, func() bool { return !app.Exists("id:plugin-modal.err.dialog") })
	_, _ = invokeExt("set_modal_error", "0")

	// 4. pickFiles (files, directories, cancel) & chooseSaveDestination (select, cancel) via test hooks.
	var (
		gotFileOpts core.PickFilesOptions
		gotDirOpts  core.PickDirectoriesOptions
		gotSaveOpts core.SaveOptions
	)
	app.Post(func() {
		w.plugins.ext.pickFilesHook = func(opts core.PickFilesOptions, done func([]core.File, error)) {
			gotFileOpts = opts
			if opts.Title == "CancelPick" {
				done(nil, nil)
				return
			}
			done([]core.File{{Path: filepath.Join(root, "ca.pem")}}, nil)
		}
		w.plugins.ext.pickDirectoriesHook = func(opts core.PickDirectoriesOptions, done func([]core.Directory, error)) {
			gotDirOpts = opts
			done([]core.Directory{{Path: root}}, nil)
		}
		w.plugins.ext.chooseSaveHook = func(opts core.SaveOptions, done func(string, error)) {
			gotSaveOpts = opts
			if opts.Name == "cancel.csv" {
				done("", nil)
				return
			}
			done(filepath.Join(root, "export.csv"), nil)
		}
	})

	// 4a. PickFiles with empty StartDir defaults to project root and converts bare extensions.
	if _, err := invokeExt("ui.pickFiles", pluginapi.PickFilesRequest{
		Title:    "Select Cert",
		Multiple: true,
		Filters:  []pluginapi.FileDialogFilter{{Name: "PEM", Extensions: []string{"pem", ".crt"}}},
	}); err != nil {
		t.Fatalf("pickFiles: %v", err)
	}
	var pickRes pluginapi.PickFilesResult
	rawPick, _ := invokeExt("pick_result", nil)
	_ = json.Unmarshal(rawPick, &pickRes)
	if pickRes.Cancelled || len(pickRes.Paths) != 1 || pickRes.Paths[0] != filepath.Join(root, "ca.pem") {
		t.Fatalf("unexpected pickFiles result: %+v", pickRes)
	}
	if gotFileOpts.Start != root || !gotFileOpts.Multiple || !slices.Equal(gotFileOpts.Types, []string{".pem", ".crt"}) || gotFileOpts.TypesName != "PEM" {
		t.Fatalf("unexpected core.PickFilesOptions: %+v", gotFileOpts)
	}

	// 4b. PickFiles cancellation.
	if _, err := invokeExt("ui.pickFiles", pluginapi.PickFilesRequest{Title: "CancelPick"}); err != nil {
		t.Fatalf("pickFiles cancel: %v", err)
	}
	rawPickCancel, _ := invokeExt("pick_result", nil)
	pickRes = pluginapi.PickFilesResult{}
	_ = json.Unmarshal(rawPickCancel, &pickRes)
	if !pickRes.Cancelled || len(pickRes.Paths) != 0 {
		t.Fatalf("expected Cancelled pickFiles result, got %+v", pickRes)
	}

	// 4c. PickFiles with Directories: true.
	if _, err := invokeExt("ui.pickFiles", pluginapi.PickFilesRequest{Title: "Select Folder", Directories: true}); err != nil {
		t.Fatalf("pickFiles directories: %v", err)
	}
	rawPickDir, _ := invokeExt("pick_result", nil)
	pickRes = pluginapi.PickFilesResult{}
	_ = json.Unmarshal(rawPickDir, &pickRes)
	if pickRes.Cancelled || len(pickRes.Paths) != 1 || pickRes.Paths[0] != root || gotDirOpts.Start != root {
		t.Fatalf("unexpected directories pickFiles result: %+v opts=%+v", pickRes, gotDirOpts)
	}

	// 4d. ChooseSaveDestination selection.
	if _, err := invokeExt("ui.chooseSaveDestination", pluginapi.ChooseSaveDestinationRequest{
		Title:       "Export CSV",
		DefaultName: "export.csv",
		Filters:     []pluginapi.FileDialogFilter{{Name: "CSV", Extensions: []string{"csv"}}},
	}); err != nil {
		t.Fatalf("chooseSaveDestination: %v", err)
	}
	var saveRes pluginapi.ChooseSaveDestinationResult
	rawSave, _ := invokeExt("save_result", nil)
	_ = json.Unmarshal(rawSave, &saveRes)
	if saveRes.Cancelled || saveRes.Path != filepath.Join(root, "export.csv") || gotSaveOpts.Start != root || gotSaveOpts.Name != "export.csv" {
		t.Fatalf("unexpected chooseSaveDestination result: %+v opts=%+v", saveRes, gotSaveOpts)
	}

	// 4e. ChooseSaveDestination cancel.
	if _, err := invokeExt("ui.chooseSaveDestination", pluginapi.ChooseSaveDestinationRequest{
		DefaultName: "cancel.csv",
	}); err != nil {
		t.Fatalf("chooseSaveDestination cancel: %v", err)
	}
	saveRes = pluginapi.ChooseSaveDestinationResult{}
	rawSaveCancel, _ := invokeExt("save_result", nil)
	_ = json.Unmarshal(rawSaveCancel, &saveRes)
	if !saveRes.Cancelled || saveRes.Path != "" {
		t.Fatalf("expected Cancelled chooseSaveDestination result, got %+v", saveRes)
	}
}

func buildDeepModalViewNode(depth int) *pluginapi.ViewNode {
	node := &pluginapi.ViewNode{ID: "leaf", Type: pluginapi.NodeText, Text: "leaf"}
	for d := 1; d < depth; d++ {
		node = &pluginapi.ViewNode{
			ID:       fmt.Sprintf("n%d", d),
			Type:     pluginapi.NodeColumn,
			Children: []pluginapi.ViewNode{*node},
		}
	}
	return node
}

func buildWideModalViewNode(totalNodes int) *pluginapi.ViewNode {
	children := make([]pluginapi.ViewNode, 0, totalNodes-1)
	for i := 0; i < totalNodes-1; i++ {
		children = append(children, pluginapi.ViewNode{
			ID:   fmt.Sprintf("c%d", i),
			Type: pluginapi.NodeText,
			Text: "x",
		})
	}
	return &pluginapi.ViewNode{
		ID:       "root",
		Type:     pluginapi.NodeColumn,
		Children: children,
	}
}

func TestPluginV040ReviewRegressionsEditorAndActions(t *testing.T) {
	const pluginID = "acme.batchbreg"
	app, w, _, invokeExt := startBatchBHostFixture(t, pluginID)

	// Open main.go as the active foreground tab so subsequent Focus:false tabs stay unmounted.
	app.Post(func() {
		w.openFile(w.project.Get().root, "main.go", false)
	})
	app.WaitUntil(uiWait, func() bool {
		return w.active.Get() != nil && w.active.Get().path.Get() == "main.go"
	})

	// P0-1: Background unmounted tab (Focus: false) -> applyEdit AND applyWorkspaceEdit must NOT wipe text to "".
	bgRaw, err := invokeExt("editor.openVirtualDocument", pluginapi.OpenVirtualDocumentRequest{
		ID:         "bg-unmounted",
		Title:      "Background.sql",
		LanguageID: "sql",
		Content:    "select id from users;",
		Focus:      false,
	})
	if err != nil {
		t.Fatalf("openVirtualDocument background: %v", err)
	}
	var bgResp pluginapi.OpenVirtualDocumentResponse
	_ = json.Unmarshal(bgRaw, &bgResp)

	var bgInitiallyMounted bool
	app.Post(func() {
		vb := w.plugins.findVirtualBuffer(bgResp.DocumentID)
		bgInitiallyMounted = vb != nil && vb.isEditorMounted()
	})
	app.WaitUntil(uiWait, func() bool { return true })
	if bgInitiallyMounted {
		t.Fatalf("expected Focus:false background tab to start unmounted")
	}

	// ApplyEdit on unmounted background tab: replace "select" -> "SELECT".
	s0, e6 := 0, 6
	if _, err := invokeExt("editor.applyEdit", pluginapi.ApplyEditRequest{
		DocumentID: bgResp.DocumentID,
		Edits:      []pluginapi.EditorTextEdit{{StartOffsetUTF8: &s0, EndOffsetUTF8: &e6, Text: "SELECT"}},
	}); err != nil {
		t.Fatalf("applyEdit on background tab: %v", err)
	}
	docRaw, err := invokeExt("editor.getDocument", pluginapi.GetDocumentRequest{DocumentID: bgResp.DocumentID})
	if err != nil {
		t.Fatalf("getDocument after background applyEdit: %v", err)
	}
	var bgDoc pluginapi.GetDocumentResponse
	_ = json.Unmarshal(docRaw, &bgDoc)
	if !bgDoc.HasDocument || bgDoc.Document == nil || bgDoc.Document.Text != "SELECT id from users;" || !bgDoc.Document.Dirty {
		t.Fatalf("P0-1 regression: background applyEdit corrupted buffer: %+v", bgDoc.Document)
	}

	// ApplyWorkspaceEdit on the SAME unmounted background tab: replace "users" -> "orders".
	if _, err := invokeExt("workspace.applyWorkspaceEdit", pluginapi.ApplyWorkspaceEditRequest{
		Edits: map[string][]pluginapi.LanguageTextEdit{
			bgResp.DocumentID: {{
				StartLine:   0,
				StartColumn: 15,
				EndLine:     0,
				EndColumn:   20,
				NewText:     "orders",
			}},
		},
	}); err != nil {
		t.Fatalf("applyWorkspaceEdit on background tab: %v", err)
	}
	docRaw2, err := invokeExt("editor.getDocument", pluginapi.GetDocumentRequest{DocumentID: bgResp.DocumentID})
	if err != nil {
		t.Fatalf("getDocument after background workspaceEdit: %v", err)
	}
	var bgDoc2 pluginapi.GetDocumentResponse
	_ = json.Unmarshal(docRaw2, &bgDoc2)
	if !bgDoc2.HasDocument || bgDoc2.Document == nil || bgDoc2.Document.Text != "SELECT id from orders;" {
		t.Fatalf("P0-1 regression: background workspaceEdit corrupted buffer: %+v", bgDoc2.Document)
	}

	// Now bring the background tab to the foreground and verify the mounted editor displays the updated text.
	app.Post(func() {
		vb := w.plugins.findVirtualBuffer(bgResp.DocumentID)
		w.activateTab(vb, true)
	})
	app.WaitUntil(uiWait, func() bool {
		cur := w.active.Get()
		return cur != nil && cur.virtualDoc != nil && cur.virtualDoc.documentID == bgResp.DocumentID && cur.isEditorMounted()
	})
	var mountedText string
	app.Post(func() {
		vb := w.plugins.findVirtualBuffer(bgResp.DocumentID)
		mountedText = vb.ref.Value()
	})
	app.WaitUntil(uiWait, func() bool { return mountedText != "" })
	if mountedText != "SELECT id from orders;" {
		t.Fatalf("P0-1 regression: mounted editor text = %q, want %q", mountedText, "SELECT id from orders;")
	}

	// P1-7: Reuse dirty virtual doc MUST NOT overwrite user's unsaved edits; title updates and helpers work.
	if _, err := invokeExt("editor.openVirtualDocument", pluginapi.OpenVirtualDocumentRequest{
		ID:         "bg-unmounted",
		Title:      "Query 1",
		LanguageID: "sql",
		Content:    "OVERWRITTEN_BY_PLUGIN",
		Focus:      true,
	}); err != nil {
		t.Fatalf("openVirtualDocument dirty reuse: %v", err)
	}
	var dirtyText, displayTitle, saveFileName string
	app.Post(func() {
		vb := w.plugins.findVirtualBuffer(bgResp.DocumentID)
		dirtyText = vb.text
		displayTitle = bufferDisplayTitle(vb)
		saveFileName = untitledSaveFileName(vb)
	})
	app.WaitUntil(uiWait, func() bool { return dirtyText != "" })
	if dirtyText != "SELECT id from orders;" {
		t.Fatalf("P1-7 regression: dirty virtual doc was overwritten: got %q", dirtyText)
	}
	if displayTitle != "Query 1" {
		t.Fatalf("P1-7 regression: bufferDisplayTitle = %q, want %q", displayTitle, "Query 1")
	}
	if saveFileName != "Query 1.sql" {
		t.Fatalf("P1-7 regression: untitledSaveFileName = %q, want %q", saveFileName, "Query 1.sql")
	}

	// P0-4: Persisted virtual doc (PersistPath != "") Rename via applyRefactor AND CodeAction via applyPluginWorkspaceEdit.
	persistedRaw, err := invokeExt("editor.openVirtualDocument", pluginapi.OpenVirtualDocumentRequest{
		ID:          "persisted-refactor",
		Title:       "Refactor.sql",
		LanguageID:  "sql",
		Content:     "select * from users;",
		PersistPath: "consoles/refactor.sql",
		Focus:       true,
	})
	if err != nil {
		t.Fatalf("openVirtualDocument persisted: %v", err)
	}
	var persistedResp pluginapi.OpenVirtualDocumentResponse
	_ = json.Unmarshal(persistedRaw, &persistedResp)
	app.WaitUntil(uiWait, func() bool {
		cur := w.active.Get()
		return cur != nil && cur.virtualDoc != nil && cur.virtualDoc.documentID == persistedResp.DocumentID && cur.isEditorMounted()
	})

	// Rename on persisted virtual doc via applyRefactor: "users" -> "accounts".
	var refactorErr error
	var refactorDone bool
	app.Post(func() {
		edits := []workspace.FileEdits{{
			Path: persistedResp.DocumentID,
			Edits: []workspace.TextEdit{{
				Start: workspace.Position{Line: 0, Column: 14},
				End:   workspace.Position{Line: 0, Column: 19},
				Text:  "accounts",
			}},
		}}
		plan, err := readRefactorPlan(context.Background(), w.project.Get().root, w.refactorSources(), edits, "")
		if err != nil {
			refactorErr = err
			refactorDone = true
			return
		}
		w.applyRefactor(w.project.Get(), plan, true, func(applyErr error) {
			refactorErr = applyErr
			refactorDone = true
		})
	})
	app.WaitUntil(uiWait, func() bool { return refactorDone })
	if refactorErr != nil {
		t.Fatalf("P0-4 applyRefactor failed: %v", refactorErr)
	}
	var afterRenameText string
	var afterRenameDirty bool
	app.Post(func() {
		vb := w.plugins.findVirtualBuffer(persistedResp.DocumentID)
		afterRenameText = vb.text
		afterRenameDirty = vb.dirty.GetUntracked()
	})
	app.WaitUntil(uiWait, func() bool { return afterRenameText != "" })
	if afterRenameText != "select * from accounts;" || afterRenameDirty {
		t.Fatalf("P0-4 regression: persisted virtual doc rename text=%q dirty=%v", afterRenameText, afterRenameDirty)
	}
	if diskRaw, err := os.ReadFile(persistedResp.Path); err != nil || string(diskRaw) != "select * from accounts;" {
		t.Fatalf("P0-4 regression: persisted virtual doc disk content after rename = %q (err=%v)", string(diskRaw), err)
	}

	// CodeAction / WorkspaceEdit on persisted virtual doc: "select" -> "SELECT".
	if _, err := invokeExt("workspace.applyWorkspaceEdit", pluginapi.ApplyWorkspaceEditRequest{
		Edits: map[string][]pluginapi.LanguageTextEdit{
			persistedResp.DocumentID: {{
				StartLine:   0,
				StartColumn: 0,
				EndLine:     0,
				EndColumn:   6,
				NewText:     "SELECT",
			}},
		},
	}); err != nil {
		t.Fatalf("P0-4 applyWorkspaceEdit on persisted virtual doc: %v", err)
	}
	if diskRaw, err := os.ReadFile(persistedResp.Path); err != nil || string(diskRaw) != "SELECT * from accounts;" {
		t.Fatalf("P0-4 regression: persisted virtual doc disk content after workspaceEdit = %q (err=%v)", string(diskRaw), err)
	}

	// P0-3: goIntentions MUST NOT enter Unified LSP / code actions on ReadOnly virtual docs (in-memory OR persisted).
	if _, err := invokeExt("languages.registerAll", nil); err != nil {
		t.Fatalf("languages.registerAll: %v", err)
	}
	roMemRaw, err := invokeExt("editor.openVirtualDocument", pluginapi.OpenVirtualDocumentRequest{
		ID:         "ro-mem-sql",
		Title:      "ROMem.sql",
		LanguageID: "sql",
		Content:    "select 1;",
		ReadOnly:   true,
		Focus:      true,
	})
	if err != nil {
		t.Fatalf("openVirtualDocument ro-mem: %v", err)
	}
	var roMemResp pluginapi.OpenVirtualDocumentResponse
	_ = json.Unmarshal(roMemRaw, &roMemResp)
	app.WaitUntil(uiWait, func() bool {
		cur := w.active.Get()
		return cur != nil && cur.virtualDoc != nil && cur.virtualDoc.documentID == roMemResp.DocumentID
	})
	var roMemDiskNil, roMemReadOnly bool
	app.Post(func() {
		tab := w.active.Get()
		roMemDiskNil = tab.disk == nil
		roMemReadOnly = tab.isReadOnly()
		w.goIntentions()
	})
	app.WaitUntil(uiWait, func() bool { return roMemReadOnly })
	if !roMemDiskNil || !roMemReadOnly {
		t.Fatalf("expected in-memory read-only virtual doc with disk==nil and isReadOnly==true, got diskNil=%v readOnly=%v", roMemDiskNil, roMemReadOnly)
	}

	roPersistedRaw, err := invokeExt("editor.openVirtualDocument", pluginapi.OpenVirtualDocumentRequest{
		ID:          "ro-persisted-sql",
		Title:       "ROPersisted.sql",
		LanguageID:  "sql",
		Content:     "select 1;",
		ReadOnly:    true,
		PersistPath: "consoles/ro-persisted.sql",
		Focus:       true,
	})
	if err != nil {
		t.Fatalf("openVirtualDocument ro-persisted: %v", err)
	}
	var roPersistedResp pluginapi.OpenVirtualDocumentResponse
	_ = json.Unmarshal(roPersistedRaw, &roPersistedResp)
	app.WaitUntil(uiWait, func() bool {
		cur := w.active.Get()
		return cur != nil && cur.virtualDoc != nil && cur.virtualDoc.documentID == roPersistedResp.DocumentID
	})
	var roTabReadOnly bool
	app.Post(func() {
		tab := w.active.Get()
		roTabReadOnly = tab.isReadOnly()
		w.goIntentions()
	})
	app.WaitUntil(uiWait, func() bool { return roTabReadOnly })
	time.Sleep(30 * time.Millisecond)
	statsRaw, _ := invokeExt("stats", nil)
	if !strings.Contains(string(statsRaw), `"code_action_calls":0`) {
		t.Fatalf("P0-3 regression: goIntentions invoked code action provider on read-only virtual doc: %s", statsRaw)
	}

	// P2-1: showLocations navigates to and focuses a virtual document by DocumentID.
	if _, err := invokeExt("editor.showLocations", pluginapi.ShowLocationsRequest{
		Title: "Jump to Virtual Doc",
		Locations: []pluginapi.EditorLocation{{
			Path:   bgResp.DocumentID,
			Line:   0,
			Column: 7,
		}},
	}); err != nil {
		t.Fatalf("P2-1 showLocations on virtual doc: %v", err)
	}
	app.WaitUntil(uiWait, func() bool {
		cur := w.active.Get()
		return cur != nil && cur.virtualDoc != nil && cur.virtualDoc.documentID == bgResp.DocumentID
	})

	// P1-1 & P1-2: Editor toolbar in-place update keeps input control alive and disposes child scope on clear.
	if _, err := invokeExt("editor.setEditorToolbar", pluginapi.SetEditorToolbarRequest{
		ID:         "inplace-bar",
		DocumentID: bgResp.DocumentID,
		Items: []pluginapi.ViewToolbarItem{
			{ID: "limit", Kind: pluginapi.ToolbarItemInput, Value: "100"},
			{ID: "status", Kind: pluginapi.ToolbarItemBadge, Label: "v1"},
		},
	}); err != nil {
		t.Fatalf("setEditorToolbar initial: %v", err)
	}
	app.WaitFor("id:plugin-editor-toolbar.inplace-bar.status >> text:v1", uiWait)
	var tbScope *core.Scope
	app.Post(func() {
		if tb := w.plugins.editor.toolbars[pluginID+"\x00inplace-bar"]; tb != nil {
			tbScope = tb.scope
		}
	})
	app.WaitUntil(uiWait, func() bool { return tbScope != nil })
	// Update badge in place with same toolbar ID & input ID.
	if _, err := invokeExt("editor.setEditorToolbar", pluginapi.SetEditorToolbarRequest{
		ID:         "inplace-bar",
		DocumentID: bgResp.DocumentID,
		Items: []pluginapi.ViewToolbarItem{
			{ID: "limit", Kind: pluginapi.ToolbarItemInput, Value: "100"},
			{ID: "status", Kind: pluginapi.ToolbarItemBadge, Label: "v2"},
		},
	}); err != nil {
		t.Fatalf("setEditorToolbar update: %v", err)
	}
	app.WaitFor("id:plugin-editor-toolbar.inplace-bar.status >> text:v2", uiWait)
	if !app.Exists("id:plugin-editor-toolbar.inplace-bar.limit") {
		t.Fatalf("P1-2 regression: toolbar input missing after in-place update")
	}
	// Clear toolbar -> child scope MUST be disposed (P1-1).
	if _, err := invokeExt("editor.setEditorToolbar", pluginapi.SetEditorToolbarRequest{
		ID:    "inplace-bar",
		Items: nil,
	}); err != nil {
		t.Fatalf("setEditorToolbar clear: %v", err)
	}
	var tbDisposed bool
	app.Post(func() { tbDisposed = tbScope.Disposed() })
	app.WaitUntil(uiWait, func() bool { return tbDisposed })

	// Close virtual doc -> its child scope MUST be disposed (P1-1).
	var vdocScope *core.Scope
	app.Post(func() {
		if vd := w.plugins.editor.virtualDocs[roPersistedResp.DocumentID]; vd != nil {
			vdocScope = vd.scope
		}
		if vb := w.plugins.findVirtualBuffer(roPersistedResp.DocumentID); vb != nil {
			w.removeTabs([]*buffer{vb})
		}
	})
	app.WaitUntil(uiWait, func() bool { return vdocScope != nil && vdocScope.Disposed() })

	// P1-6: executeAction recursion guard, Args > 256 KiB rejection, Args: null -> nil, built-in allowlist.
	if _, err := invokeExt("actions.register", pluginapi.RegisterActionRequest{
		ID:    "acme.batchbreg.recurse",
		Title: "Recursive Action",
	}); err != nil {
		t.Fatalf("actions.register recurse: %v", err)
	}

	// Args: null is normalized to nil (omitted in ActionInvokeEvent).
	if _, err := invokeExt("editor.executeAction", pluginapi.ExecuteActionRequest{
		ActionID: "acme.batchbreg.recurse",
		Args:     json.RawMessage("null"),
	}); err != nil {
		t.Fatalf("executeAction with null args: %v", err)
	}
	evRaw, _ := invokeExt("last_action_event", nil)
	var ev pluginapi.ActionInvokeEvent
	_ = json.Unmarshal(evRaw, &ev)
	if len(ev.Args) != 0 {
		t.Fatalf("P1-6 regression: expected Args: null to normalize to nil, got %s", ev.Args)
	}

	// Args > 256 KiB MUST be rejected.
	bigArgs := json.RawMessage(`"` + strings.Repeat("a", maxPluginActionArgsBytes+16) + `"`)
	if _, err := invokeExt("editor.executeAction", pluginapi.ExecuteActionRequest{
		ActionID: "acme.batchbreg.recurse",
		Args:     bigArgs,
	}); err == nil {
		t.Fatalf("P1-6 regression: expected executeAction with oversized Args to be rejected")
	}

	// Privileged built-in actions MUST be denied; safe built-in actions allowed.
	for _, deniedID := range []string{"project.close", "project.openFolder", "app.checkForUpdates"} {
		if _, err := invokeExt("editor.executeAction", pluginapi.ExecuteActionRequest{ActionID: deniedID}); err == nil {
			t.Fatalf("P1-6 regression: expected privileged built-in action %q to be denied", deniedID)
		}
	}
	if _, err := invokeExt("editor.executeAction", pluginapi.ExecuteActionRequest{ActionID: "appearance.compact"}); err != nil {
		t.Fatalf("P1-6 regression: expected safe built-in action appearance.compact to succeed, got %v", err)
	}

	// Synchronous self-recursion MUST stop at maxPluginActionDepth (8) without stack overflow.
	if _, err := invokeExt("set_recursive_action", "acme.batchbreg.recurse"); err != nil {
		t.Fatal(err)
	}
	if _, err := invokeExt("editor.executeAction", pluginapi.ExecuteActionRequest{ActionID: "acme.batchbreg.recurse"}); err != nil {
		t.Fatalf("top-level recursive executeAction: %v", err)
	}
	recRaw, _ := invokeExt("recursive_status", nil)
	var recStatus struct {
		Calls      int `json:"calls"`
		LastStatus int `json:"last_status"`
	}
	_ = json.Unmarshal(recRaw, &recStatus)
	if recStatus.Calls != maxPluginActionDepth || recStatus.LastStatus == 0 {
		t.Fatalf("P1-6 regression: expected recursion guard to stop at %d calls with non-zero error status, got %+v", maxPluginActionDepth, recStatus)
	}
	_, _ = invokeExt("set_recursive_action", "")
}

func TestPluginV040ReviewRegressionsModalAndPickers(t *testing.T) {
	const pluginA = "acme.modal.one"
	const pluginB = "acme.modal.two"
	app, w, _, invokeFor := startBatchBHostFixtures(t, pluginA, pluginB)

	// P0-2 & P2-4: Depth > 16, nodes > 512, and empty/duplicate tab IDs MUST be rejected in showModalDialog.
	if _, err := invokeFor(pluginA, "ui.showModalDialog", pluginapi.ShowModalDialogRequest{
		ID:    "too-deep",
		Title: "Too Deep",
		Body:  buildDeepModalViewNode(maxModalBodyDepth + 1),
	}); err == nil {
		t.Fatalf("P0-2 regression: expected depth %d modal Body to be rejected", maxModalBodyDepth+1)
	}
	if _, err := invokeFor(pluginA, "ui.showModalDialog", pluginapi.ShowModalDialogRequest{
		ID:    "tab-too-deep",
		Title: "Tab Too Deep",
		Tabs: []pluginapi.ModalDialogTab{{
			ID:    "t1",
			Title: "T1",
			Body:  buildDeepModalViewNode(maxModalBodyDepth + 1),
		}},
	}); err == nil {
		t.Fatalf("P0-2 regression: expected depth %d tab Body to be rejected", maxModalBodyDepth+1)
	}
	if _, err := invokeFor(pluginA, "ui.showModalDialog", pluginapi.ShowModalDialogRequest{
		ID:    "too-wide",
		Title: "Too Wide",
		Body:  buildWideModalViewNode(maxModalBodyNodes + 1),
	}); err == nil {
		t.Fatalf("P0-2 regression: expected %d-node modal Body to be rejected", maxModalBodyNodes+1)
	}
	if _, err := invokeFor(pluginA, "ui.showModalDialog", pluginapi.ShowModalDialogRequest{
		ID:    "empty-tab-id",
		Title: "Empty Tab ID",
		Tabs:  []pluginapi.ModalDialogTab{{ID: "  ", Title: "Bad"}},
	}); err == nil {
		t.Fatalf("P2-4 regression: expected empty tab ID to be rejected")
	}
	if _, err := invokeFor(pluginA, "ui.showModalDialog", pluginapi.ShowModalDialogRequest{
		ID:    "dup-tab-id",
		Title: "Dup Tab ID",
		Tabs: []pluginapi.ModalDialogTab{
			{ID: "same", Title: "A"},
			{ID: "same", Title: "B"},
		},
	}); err == nil {
		t.Fatalf("P2-4 regression: expected duplicate tab ID to be rejected")
	}

	// Open a valid tabbed modal dialog from Plugin A.
	if _, err := invokeFor(pluginA, "ui.showModalDialog", pluginapi.ShowModalDialogRequest{
		ID:    "dlg-a",
		Title: "Plugin A Dialog",
		Tabs: []pluginapi.ModalDialogTab{
			{
				ID:     "tab1",
				Title:  "Tab 1",
				Fields: []pluginapi.SettingsField{{Key: "host", Type: pluginapi.FieldString, Label: "Host", Default: "localhost"}},
			},
			{
				ID:     "tab2",
				Title:  "Tab 2",
				Fields: []pluginapi.SettingsField{{Key: "port", Type: pluginapi.FieldString, Label: "Port", Default: "5432"}},
				Body:   &pluginapi.ViewNode{ID: "b1", Type: pluginapi.NodeText, Text: "Initial body"},
			},
		},
		Buttons: []pluginapi.ModalDialogButton{
			{ID: "ok", Label: "OK", Primary: true},
		},
	}); err != nil {
		t.Fatalf("showModalDialog pluginA: %v", err)
	}
	app.WaitFor("id:plugin-modal.dlg-a", uiWait)

	var dlgAScope *core.Scope
	var fieldMountsBefore uint64
	app.Post(func() {
		if st := w.plugins.ext.modalDialog.GetUntracked(); st != nil {
			dlgAScope = st.scope
		}
		fieldMountsBefore = w.plugins.ext.modalFieldMountSeq
	})
	app.WaitUntil(uiWait, func() bool { return dlgAScope != nil && fieldMountsBefore > 0 })

	// P0-2 on updateModalDialog: over-deep Body and over-wide Tab Body MUST be rejected without disturbing dialog.
	if _, err := invokeFor(pluginA, "ui.updateModalDialog", pluginapi.UpdateModalDialogRequest{
		ID:   "dlg-a",
		Body: buildDeepModalViewNode(maxModalBodyDepth + 1),
	}); err == nil {
		t.Fatalf("P0-2 regression: expected updateModalDialog over-deep Body to be rejected")
	}
	if _, err := invokeFor(pluginA, "ui.updateModalDialog", pluginapi.UpdateModalDialogRequest{
		ID: "dlg-a",
		Tabs: []pluginapi.ModalDialogTab{{
			ID:    "tab1",
			Title: "Tab 1",
			Body:  buildWideModalViewNode(maxModalBodyNodes + 1),
		}},
	}); err == nil {
		t.Fatalf("P0-2 regression: expected updateModalDialog over-wide Tab Body to be rejected")
	}

	// P1-2: updateModalDialog updating Title, StatusBanner, Body, FieldValues, AND Tab Body MUST NOT remount Fields!
	if _, err := invokeFor(pluginA, "ui.updateModalDialog", pluginapi.UpdateModalDialogRequest{
		ID:    "dlg-a",
		Title: "Plugin A Dialog v2",
		StatusBanner: &pluginapi.ModalStatusBanner{
			Severity: pluginapi.SeverityInfo,
			Text:     "Testing...",
		},
		FieldValues: map[string]any{"host": "db.prod"},
		Body:        &pluginapi.ViewNode{ID: "footer", Type: pluginapi.NodeText, Text: "Updated footer"},
		Tabs: []pluginapi.ModalDialogTab{
			{
				ID:     "tab1",
				Title:  "Tab 1",
				Fields: []pluginapi.SettingsField{{Key: "host", Type: pluginapi.FieldString, Label: "Host", Default: "localhost"}},
			},
			{
				ID:     "tab2",
				Title:  "Tab 2",
				Fields: []pluginapi.SettingsField{{Key: "port", Type: pluginapi.FieldString, Label: "Port", Default: "5432"}},
				Body:   &pluginapi.ViewNode{ID: "b1", Type: pluginapi.NodeText, Text: "Updated body"},
			},
		},
	}); err != nil {
		t.Fatalf("updateModalDialog pluginA: %v", err)
	}
	app.WaitFor("id:plugin-modal.dlg-a >> text:Updated footer", uiWait)
	var fieldMountsAfter uint64
	app.Post(func() { fieldMountsAfter = w.plugins.ext.modalFieldMountSeq })
	app.WaitUntil(uiWait, func() bool { return fieldMountsAfter > 0 })
	if fieldMountsAfter != fieldMountsBefore {
		t.Fatalf("P1-2 regression: updateModalDialog remounted form fields! before=%d after=%d", fieldMountsBefore, fieldMountsAfter)
	}

	// P1-5: Multi-plugin isolation — Plugin B MUST NOT update, close, or hijack Plugin A's open dialog!
	if _, err := invokeFor(pluginB, "ui.updateModalDialog", pluginapi.UpdateModalDialogRequest{
		ID:    "dlg-a",
		Title: "Hijacked",
	}); err == nil {
		t.Fatalf("P1-5 regression: Plugin B was allowed to update Plugin A's modal dialog")
	}
	if _, err := invokeFor(pluginB, "ui.closeModalDialog", pluginapi.CloseModalDialogRequest{
		ID: "dlg-a",
	}); err == nil {
		t.Fatalf("P1-5 regression: Plugin B was allowed to close Plugin A's modal dialog")
	}
	if _, err := invokeFor(pluginB, "ui.showModalDialog", pluginapi.ShowModalDialogRequest{
		ID:    "dlg-b",
		Title: "Plugin B Hijack",
	}); err == nil {
		t.Fatalf("P1-5 regression: Plugin B was allowed to overwrite Plugin A's open modal dialog")
	}
	if !app.Exists("id:plugin-modal.dlg-a") {
		t.Fatalf("P1-5 regression: Plugin A dialog disappeared after rejected Plugin B calls")
	}

	// P1-5 + P1-1: Same plugin opening a second dialog emits Cancelled: true for the first and disposes its scope.
	if _, err := invokeFor(pluginA, "ui.showModalDialog", pluginapi.ShowModalDialogRequest{
		ID:    "dlg-a2",
		Title: "Plugin A Replacement",
	}); err != nil {
		t.Fatalf("showModalDialog replacement by same plugin: %v", err)
	}
	app.WaitFor("id:plugin-modal.dlg-a2", uiWait)
	app.WaitUntil(uiWait, func() bool {
		raw, _ := invokeFor(pluginA, "modal_results", nil)
		var res []pluginapi.ModalDialogResult
		_ = json.Unmarshal(raw, &res)
		return len(res) == 1 && res[0].DialogID == "dlg-a" && res[0].Cancelled
	})
	var firstScopeDisposed bool
	var dlgA2Scope *core.Scope
	app.Post(func() {
		firstScopeDisposed = dlgAScope.Disposed()
		if st := w.plugins.ext.modalDialog.GetUntracked(); st != nil {
			dlgA2Scope = st.scope
		}
	})
	app.WaitUntil(uiWait, func() bool { return firstScopeDisposed && dlgA2Scope != nil })

	// Close dlg-a2 silently via closeModalDialog -> scope MUST be disposed (P1-1).
	if _, err := invokeFor(pluginA, "ui.closeModalDialog", pluginapi.CloseModalDialogRequest{ID: "dlg-a2"}); err != nil {
		t.Fatalf("closeModalDialog dlg-a2: %v", err)
	}
	app.WaitUntil(uiWait, func() bool { return !app.Exists("id:plugin-modal.dlg-a2") && dlgA2Scope.Disposed() })

	// Now Plugin B can open its own dialog cleanly; submit non-KeepOpen button -> scope disposed (P1-1).
	if _, err := invokeFor(pluginB, "ui.showModalDialog", pluginapi.ShowModalDialogRequest{
		ID:    "dlg-b-ok",
		Title: "Plugin B Dialog",
		Buttons: []pluginapi.ModalDialogButton{
			{ID: "done", Label: "Done", Primary: true},
		},
	}); err != nil {
		t.Fatalf("showModalDialog pluginB after pluginA closed: %v", err)
	}
	app.WaitFor("id:plugin-modal.dlg-b-ok", uiWait)
	var dlgBScope *core.Scope
	app.Post(func() {
		if st := w.plugins.ext.modalDialog.GetUntracked(); st != nil {
			dlgBScope = st.scope
		}
	})
	app.WaitUntil(uiWait, func() bool { return dlgBScope != nil })
	app.Press("id:plugin-modal.button.done")
	app.WaitUntil(uiWait, func() bool { return !app.Exists("id:plugin-modal.dlg-b-ok") && dlgBScope.Disposed() })

	// P2-3 & P1-4: pickFiles and chooseSaveDestination reject NUL in StartDir and invalid filter extensions.
	if _, err := invokeFor(pluginA, "ui.pickFiles", pluginapi.PickFilesRequest{
		StartDir: "/tmp/bad\x00dir",
	}); err == nil {
		t.Fatalf("P2-3 regression: expected pickFiles NUL StartDir to be rejected")
	}
	if _, err := invokeFor(pluginA, "ui.chooseSaveDestination", pluginapi.ChooseSaveDestinationRequest{
		StartDir: "/tmp/bad\x00dir",
	}); err == nil {
		t.Fatalf("P2-3 regression: expected chooseSaveDestination NUL StartDir to be rejected")
	}
	if _, err := invokeFor(pluginA, "ui.pickFiles", pluginapi.PickFilesRequest{
		Filters: []pluginapi.FileDialogFilter{{Name: "Bad", Extensions: []string{"../bad"}}},
	}); err == nil {
		t.Fatalf("P1-4 regression: expected pickFiles invalid filter to be rejected")
	}
	if _, err := invokeFor(pluginA, "ui.chooseSaveDestination", pluginapi.ChooseSaveDestinationRequest{
		Filters: []pluginapi.FileDialogFilter{{Name: "Bad", Extensions: []string{"a*b"}}},
	}); err == nil {
		t.Fatalf("P1-4 regression: expected chooseSaveDestination invalid filter to be rejected")
	}
}

// TestPluginV040ChainedModalCallbackChildScopeOwnership verifies R2-P1-1:
// when a plugin's non-KeepOpen modal button callback synchronously calls
// openVirtualDocument, setEditorToolbar, and showModalDialog while the old
// modal dialog is closing, all three child scopes MUST be owned by the
// workbench root scope (via newWorkbenchChildScope) rather than the transient
// closing button owner, so none are prematurely disposed and subsequent
// in-place updates continue to propagate to the UI.
func TestPluginV040ChainedModalCallbackChildScopeOwnership(t *testing.T) {
	const pluginID = "acme.batchbchain"
	app, w, _, invokeExt := startBatchBHostFixture(t, pluginID)

	if _, err := invokeExt("ui.showModalDialog", pluginapi.ShowModalDialogRequest{
		ID:    "chain-dlg-1",
		Title: "Step 1",
		Buttons: []pluginapi.ModalDialogButton{
			{ID: "next", Label: "Next", Primary: true},
		},
	}); err != nil {
		t.Fatalf("showModalDialog step 1: %v", err)
	}
	app.WaitFor("id:plugin-modal.chain-dlg-1", uiWait)

	var dlg1Scope *core.Scope
	app.Post(func() {
		if st := w.plugins.ext.modalDialog.GetUntracked(); st != nil {
			dlg1Scope = st.scope
		}
	})
	app.WaitUntil(uiWait, func() bool { return dlg1Scope != nil })

	// Arm synchronous chaining inside the non-KeepOpen button callback.
	if _, err := invokeExt("set_modal_chain", "1"); err != nil {
		t.Fatalf("set_modal_chain: %v", err)
	}
	app.Press("id:plugin-modal.button.next")

	// Wait for all three chained resources to render after Dialog 1 closes.
	app.WaitFor("id:plugin-modal.chained-dlg-2", uiWait)
	app.WaitFor("id:document-tab >> text:Chained.sql", uiWait)
	app.WaitFor("id:plugin-editor-toolbar.chained-bar.status >> text:chained-v1", uiWait)

	chainRaw, err := invokeExt("chain_status", nil)
	if err != nil {
		t.Fatalf("chain_status: %v", err)
	}
	var chainStatus struct {
		VDocStatus int                                   `json:"vdoc_status"`
		TBStatus   int                                   `json:"tb_status"`
		DlgStatus  int                                   `json:"dlg_status"`
		VDocResp   pluginapi.OpenVirtualDocumentResponse `json:"vdoc_resp"`
	}
	if err := json.Unmarshal(chainRaw, &chainStatus); err != nil {
		t.Fatalf("decode chain_status: %v (%s)", err, chainRaw)
	}
	if chainStatus.VDocStatus != 0 || chainStatus.TBStatus != 0 || chainStatus.DlgStatus != 0 || chainStatus.VDocResp.DocumentID == "" {
		t.Fatalf("chained callbacks failed: %+v", chainStatus)
	}

	var (
		scopesChecked bool
		dlg1Disposed  bool
		vdocScope     *core.Scope
		tbScope       *core.Scope
		dlg2Scope     *core.Scope
	)
	app.Post(func() {
		dlg1Disposed = dlg1Scope.Disposed()
		if vd := w.plugins.editor.virtualDocs[chainStatus.VDocResp.DocumentID]; vd != nil {
			vdocScope = vd.scope
		}
		if tb := w.plugins.editor.toolbars[pluginID+"\x00chained-bar"]; tb != nil {
			tbScope = tb.scope
		}
		if st := w.plugins.ext.modalDialog.GetUntracked(); st != nil && st.id == "chained-dlg-2" {
			dlg2Scope = st.scope
		}
		scopesChecked = true
	})
	app.WaitUntil(uiWait, func() bool { return scopesChecked })

	if !dlg1Disposed {
		t.Fatalf("expected closed dialog 1 scope to be disposed")
	}
	if vdocScope == nil || vdocScope.Disposed() {
		t.Fatalf("R2-P1-1 regression: chained virtual doc scope is nil or prematurely disposed: %v", vdocScope)
	}
	if tbScope == nil || tbScope.Disposed() {
		t.Fatalf("R2-P1-1 regression: chained toolbar scope is nil or prematurely disposed: %v", tbScope)
	}
	if dlg2Scope == nil || dlg2Scope.Disposed() {
		t.Fatalf("R2-P1-1 regression: chained dialog 2 scope is nil or prematurely disposed: %v", dlg2Scope)
	}

	// Verify subsequent in-place updates still propagate reactively for all three resources.
	if _, err := invokeExt("editor.openVirtualDocument", pluginapi.OpenVirtualDocumentRequest{
		ID:         "chained-vdoc",
		Title:      "Chained Updated.sql",
		LanguageID: "sql",
		Focus:      true,
	}); err != nil {
		t.Fatalf("update chained virtual doc: %v", err)
	}
	app.WaitFor("id:document-tab >> text:Chained Updated.sql", uiWait)

	if _, err := invokeExt("editor.setEditorToolbar", pluginapi.SetEditorToolbarRequest{
		ID:         "chained-bar",
		LanguageID: "sql",
		Items:      []pluginapi.ViewToolbarItem{{ID: "status", Kind: pluginapi.ToolbarItemBadge, Label: "chained-v2"}},
	}); err != nil {
		t.Fatalf("update chained toolbar: %v", err)
	}
	app.WaitFor("id:plugin-editor-toolbar.chained-bar.status >> text:chained-v2", uiWait)

	if _, err := invokeExt("ui.updateModalDialog", pluginapi.UpdateModalDialogRequest{
		ID:    "chained-dlg-2",
		Title: "Chained Dialog 2 Updated",
		StatusBanner: &pluginapi.ModalStatusBanner{
			Severity: pluginapi.SeveritySuccess,
			Text:     "Step 2 OK",
		},
	}); err != nil {
		t.Fatalf("update chained dialog 2: %v", err)
	}
	app.WaitFor("id:plugin-modal.chained-dlg-2 >> text:Chained Dialog 2 Updated", uiWait)
	app.WaitFor("id:plugin-modal.status-banner >> text:Step 2 OK", uiWait)
}
