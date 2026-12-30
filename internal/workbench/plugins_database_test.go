package workbench

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nativeext"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	"github.com/nativeidea-dev/nativeidea/internal/plugins"
)

type databaseCallResult struct {
	Status int    `json:"status"`
	Handle uint64 `json:"handle"`
	Output string `json:"output"`
}

type databaseFixtureStats struct {
	ProviderCalls      int      `json:"provider_calls"`
	LastProviderOp     string   `json:"last_provider_op"`
	LastProviderDS     string   `json:"last_provider_ds"`
	ReenterDSStatus    int      `json:"reenter_ds_status"`
	ReenterTableStatus int      `json:"reenter_table_status"`
	ReenterDescStatus  int      `json:"reenter_desc_status"`
	SubEvents          []string `json:"sub_events"`
}

// compileDatabaseV1FixturePlugin compiles a real nativeext v1 C shared library
// that can act as both a database schema provider and consumer over
// nativeidea.database.v1, supporting configurable provider responses,
// synchronous re-entrancy probing, subscriber event recording, handle release,
// and dynamic output buffer growth for large responses (2000+ tables).
func compileDatabaseV1FixturePlugin(t *testing.T, id, name, version string) (string, string, nativeext.ModuleFormat, string) {
	t.Helper()
	target, format, ok := nativeext.CurrentTarget()
	if !ok {
		t.Skip("nativeext unsupported on this target")
	}
	cc, err := exec.LookPath("cc")
	if err != nil {
		cc, err = exec.LookPath("clang")
	}
	if err != nil {
		t.Skip("no C compiler available for database.v1 fixture plugin")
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

static int g_provider_calls = 0;
static char g_last_op[64] = "";
static char g_last_ds[128] = "";
static int g_reenter_mode = 0;
static int g_reenter_ds_status = -1;
static int g_reenter_table_status = -1;
static int g_reenter_desc_status = -1;

static char *g_resp_list_ds = NULL;
static char *g_resp_list_tables = NULL;
static char *g_resp_describe = NULL;

#define MAX_EVENTS 64
static char *g_events[MAX_EVENTS];
static int g_event_count = 0;

static nsgo_nativeext_bytes_v1 sb(const char *s) {
	nsgo_nativeext_bytes_v1 b;
	b.ptr = (const uint8_t *)s;
	b.len = s ? (uint64_t)strlen(s) : 0;
	return b;
}

static nsgo_nativeext_status_t write_resp(nsgo_nativeext_buffer_v1 *out, const char *s, size_t n) {
	if (!out) return NSGO_NATIVEEXT_OK;
	out->len = (uint64_t)n;
	if (out->cap < (uint64_t)n) return NSGO_NATIVEEXT_ERR_BUFFER_TOO_SMALL;
	if (n > 0 && out->ptr) memcpy(out->ptr, s, n);
	return NSGO_NATIVEEXT_OK;
}

static void set_str(char **dst, const char *in, size_t n) {
	if (*dst) {
		free(*dst);
		*dst = NULL;
	}
	*dst = (char *)malloc(n + 1);
	if (*dst) {
		if (n > 0) memcpy(*dst, in, n);
		(*dst)[n] = '\0';
	}
}

static void clear_events(void) {
	for (int i = 0; i < g_event_count; i++) {
		free(g_events[i]);
		g_events[i] = NULL;
	}
	g_event_count = 0;
}

static void extract_json_string(const char *json, const char *key, char *dst, size_t dst_cap) {
	dst[0] = '\0';
	if (!json || !key || dst_cap == 0) return;
	char pat[96];
	snprintf(pat, sizeof(pat), "\"%s\":\"", key);
	const char *p = strstr(json, pat);
	if (!p) return;
	p += strlen(pat);
	size_t i = 0;
	while (p[i] && p[i] != '"' && i + 1 < dst_cap) {
		dst[i] = p[i];
		i++;
	}
	dst[i] = '\0';
}

/* Dynamically grow output buffer when invoke_host returns BUFFER_TOO_SMALL. */
static nsgo_nativeext_status_t invoke_host_dyn(
	const char *svc, size_t svc_len,
	const char *method, size_t method_len,
	const char *payload, size_t payload_len,
	nsgo_nativeext_handler_fn cb,
	uint64_t *out_handle,
	char **out_buf, size_t *out_len
) {
	size_t cap = 4096;
	char *buf = (char *)malloc(cap);
	if (!buf) return NSGO_NATIVEEXT_ERR_INTERNAL;

	for (int attempt = 0; attempt < 2; attempt++) {
		nsgo_nativeext_buffer_v1 out;
		memset(&out, 0, sizeof(out));
		out.ptr = (uint8_t *)buf;
		out.cap = (uint64_t)cap;

		nsgo_nativeext_invoke_v1 req;
		memset(&req, 0, sizeof(req));
		req.struct_size = (uint32_t)sizeof(req);
		req.service.ptr = (const uint8_t *)svc;
		req.service.len = (uint64_t)svc_len;
		req.method.ptr = (const uint8_t *)method;
		req.method.len = (uint64_t)method_len;
		req.payload.ptr = (const uint8_t *)payload;
		req.payload.len = (uint64_t)payload_len;
		req.callback = cb;
		req.output = &out;

		nsgo_nativeext_status_t st = g_host.invoke_host(g_host.host_handle, &req);
		if (st == NSGO_NATIVEEXT_ERR_BUFFER_TOO_SMALL && out.len > cap && out.len <= (16u << 20)) {
			cap = (size_t)out.len;
			char *grown = (char *)realloc(buf, cap);
			if (!grown) {
				free(buf);
				return NSGO_NATIVEEXT_ERR_INTERNAL;
			}
			buf = grown;
			continue;
		}
		if (out_handle) *out_handle = req.out_handle;
		if (out_buf) *out_buf = buf;
		else free(buf);
		if (out_len) *out_len = (size_t)out.len;
		return st;
	}
	free(buf);
	return NSGO_NATIVEEXT_ERR_INTERNAL;
}

static nsgo_nativeext_status_t provider_callback(
	nsgo_nativeext_handle_t inst, nsgo_nativeext_handle_t h,
	const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud
) {
	(void)inst; (void)h; (void)ud;
	g_provider_calls++;

	char *in_str = (char *)malloc((in ? (size_t)in->len : 0) + 1);
	if (!in_str) return NSGO_NATIVEEXT_ERR_INTERNAL;
	if (in && in->ptr && in->len > 0) memcpy(in_str, in->ptr, (size_t)in->len);
	in_str[in ? (size_t)in->len : 0] = '\0';

	extract_json_string(in_str, "op", g_last_op, sizeof(g_last_op));
	extract_json_string(in_str, "data_source_id", g_last_ds, sizeof(g_last_ds));
	free(in_str);

	if (g_reenter_mode) {
		char *tmp = NULL;
		size_t tmp_len = 0;
		g_reenter_ds_status = (int)invoke_host_dyn(
			"nativeidea.database.v1", strlen("nativeidea.database.v1"),
			"listDataSources", strlen("listDataSources"),
			"{}", 2, NULL, NULL, &tmp, &tmp_len);
		free(tmp); tmp = NULL;

		g_reenter_table_status = (int)invoke_host_dyn(
			"nativeidea.database.v1", strlen("nativeidea.database.v1"),
			"listTables", strlen("listTables"),
			"{}", 2, NULL, NULL, &tmp, &tmp_len);
		free(tmp); tmp = NULL;

		g_reenter_desc_status = (int)invoke_host_dyn(
			"nativeidea.database.v1", strlen("nativeidea.database.v1"),
			"describeTable", strlen("describeTable"),
			"{\"table\":\"t_user\"}", strlen("{\"table\":\"t_user\"}"),
			NULL, NULL, &tmp, &tmp_len);
		free(tmp); tmp = NULL;
	}

	const char *resp = "{}";
	if (strcmp(g_last_op, "list_data_sources") == 0 && g_resp_list_ds) {
		resp = g_resp_list_ds;
	} else if (strcmp(g_last_op, "list_tables") == 0 && g_resp_list_tables) {
		resp = g_resp_list_tables;
	} else if (strcmp(g_last_op, "describe_table") == 0 && g_resp_describe) {
		resp = g_resp_describe;
	}
	return write_resp(out, resp, strlen(resp));
}

static nsgo_nativeext_status_t subscriber_callback(
	nsgo_nativeext_handle_t inst, nsgo_nativeext_handle_t h,
	const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud
) {
	(void)inst; (void)h; (void)out; (void)ud;
	if (g_event_count < MAX_EVENTS) {
		size_t n = in ? (size_t)in->len : 0;
		char *copy = (char *)malloc(n + 1);
		if (copy) {
			if (n > 0 && in && in->ptr) memcpy(copy, in->ptr, n);
			copy[n] = '\0';
			g_events[g_event_count++] = copy;
		}
	}
	return NSGO_NATIVEEXT_OK;
}

static void append_json_escaped(char **buf, size_t *len, size_t *cap, const char *s, size_t n) {
	size_t needed = *len + n * 6 + 16;
	if (needed > *cap) {
		size_t next = *cap ? *cap : 4096;
		while (next < needed) next *= 2;
		char *grown = (char *)realloc(*buf, next);
		if (!grown) return;
		*buf = grown;
		*cap = next;
	}
	for (size_t i = 0; i < n; i++) {
		unsigned char c = (unsigned char)s[i];
		if (c == '"' || c == '\\') {
			(*buf)[(*len)++] = '\\';
			(*buf)[(*len)++] = (char)c;
		} else if (c == '\n') {
			(*buf)[(*len)++] = '\\';
			(*buf)[(*len)++] = 'n';
		} else if (c == '\r') {
			(*buf)[(*len)++] = '\\';
			(*buf)[(*len)++] = 'r';
		} else if (c == '\t') {
			(*buf)[(*len)++] = '\\';
			(*buf)[(*len)++] = 't';
		} else if (c < 0x20) {
			*len += (size_t)snprintf(*buf + *len, *cap - *len, "\\u%04x", c);
		} else {
			(*buf)[(*len)++] = (char)c;
		}
	}
	(*buf)[*len] = '\0';
}

static void append_raw(char **buf, size_t *len, size_t *cap, const char *s) {
	size_t n = strlen(s);
	size_t needed = *len + n + 16;
	if (needed > *cap) {
		size_t next = *cap ? *cap : 4096;
		while (next < needed) next *= 2;
		char *grown = (char *)realloc(*buf, next);
		if (!grown) return;
		*buf = grown;
		*cap = next;
	}
	memcpy(*buf + *len, s, n);
	*len += n;
	(*buf)[*len] = '\0';
}

static void split_request(const char *in, size_t len, const char **svc, size_t *svc_len,
	const char **method, size_t *method_len, const char **payload, size_t *payload_len) {
	*svc = in;
	*svc_len = 0;
	*method = "";
	*method_len = 0;
	*payload = "";
	*payload_len = 0;
	const char *nl1 = (const char *)memchr(in, '\n', len);
	if (!nl1) {
		*svc_len = len;
		return;
	}
	*svc_len = (size_t)(nl1 - in);
	const char *rest1 = nl1 + 1;
	size_t rem1 = len - (size_t)(rest1 - in);
	const char *nl2 = (const char *)memchr(rest1, '\n', rem1);
	if (!nl2) {
		*method = rest1;
		*method_len = rem1;
		return;
	}
	*method = rest1;
	*method_len = (size_t)(nl2 - rest1);
	*payload = nl2 + 1;
	*payload_len = len - (size_t)(*payload - in);
}

static nsgo_nativeext_status_t on_initialize(const nsgo_nativeext_host_v1 *host, const nsgo_nativeext_bytes_v1 *cfg, nsgo_nativeext_handle_t *out_inst) {
	(void)cfg;
	g_host = *host;
	*out_inst = 1;
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t on_activate(nsgo_nativeext_handle_t inst) {
	(void)inst;
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t on_deactivate(nsgo_nativeext_handle_t inst) {
	(void)inst;
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t on_destroy(nsgo_nativeext_handle_t inst) {
	(void)inst;
	free(g_resp_list_ds); g_resp_list_ds = NULL;
	free(g_resp_list_tables); g_resp_list_tables = NULL;
	free(g_resp_describe); g_resp_describe = NULL;
	clear_events();
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t on_invoke(
	nsgo_nativeext_handle_t inst, const nsgo_nativeext_bytes_v1 *method,
	const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out
) {
	(void)inst;
	if (!method || !method->ptr) return NSGO_NATIVEEXT_ERR_INVALID_ARG;

	if (method->len == 11 && memcmp(method->ptr, "set_list_ds", 11) == 0) {
		set_str(&g_resp_list_ds, in ? (const char *)in->ptr : "", in ? (size_t)in->len : 0);
		return write_resp(out, "ok", 2);
	}
	if (method->len == 15 && memcmp(method->ptr, "set_list_tables", 15) == 0) {
		set_str(&g_resp_list_tables, in ? (const char *)in->ptr : "", in ? (size_t)in->len : 0);
		return write_resp(out, "ok", 2);
	}
	if (method->len == 12 && memcmp(method->ptr, "set_describe", 12) == 0) {
		set_str(&g_resp_describe, in ? (const char *)in->ptr : "", in ? (size_t)in->len : 0);
		return write_resp(out, "ok", 2);
	}
	if (method->len == 11 && memcmp(method->ptr, "set_reenter", 11) == 0) {
		g_reenter_mode = (in && in->len > 0 && in->ptr[0] == '1') ? 1 : 0;
		g_reenter_ds_status = -1;
		g_reenter_table_status = -1;
		g_reenter_desc_status = -1;
		return write_resp(out, "ok", 2);
	}
	if (method->len == 11 && memcmp(method->ptr, "reset_stats", 11) == 0) {
		g_provider_calls = 0;
		g_last_op[0] = '\0';
		g_last_ds[0] = '\0';
		clear_events();
		return write_resp(out, "ok", 2);
	}
	if (method->len == 14 && memcmp(method->ptr, "release_handle", 14) == 0) {
		char tmp[32];
		size_t n = (in && in->len < sizeof(tmp) - 1) ? (size_t)in->len : 0;
		if (n > 0) memcpy(tmp, in->ptr, n);
		tmp[n] = '\0';
		uint64_t h = (uint64_t)strtoull(tmp, NULL, 10);
		nsgo_nativeext_status_t st = g_host.release_handle(g_host.host_handle, h);
		char res[64];
		int rn = snprintf(res, sizeof(res), "{\"status\":%d}", (int)st);
		return write_resp(out, res, (size_t)rn);
	}
	if (method->len == 5 && memcmp(method->ptr, "stats", 5) == 0) {
		char *buf = NULL;
		size_t len = 0, cap = 0;
		char hdr[512];
		snprintf(hdr, sizeof(hdr),
			"{\"provider_calls\":%d,\"last_provider_op\":\"%s\",\"last_provider_ds\":\"%s\","
			"\"reenter_ds_status\":%d,\"reenter_table_status\":%d,\"reenter_desc_status\":%d,\"sub_events\":[",
			g_provider_calls, g_last_op, g_last_ds,
			g_reenter_ds_status, g_reenter_table_status, g_reenter_desc_status);
		append_raw(&buf, &len, &cap, hdr);
		for (int i = 0; i < g_event_count; i++) {
			if (i > 0) append_raw(&buf, &len, &cap, ",");
			append_raw(&buf, &len, &cap, "\"");
			append_json_escaped(&buf, &len, &cap, g_events[i], strlen(g_events[i]));
			append_raw(&buf, &len, &cap, "\"");
		}
		append_raw(&buf, &len, &cap, "]}");
		nsgo_nativeext_status_t st = write_resp(out, buf, len);
		free(buf);
		return st;
	}

	int is_call = (method->len == 4 && memcmp(method->ptr, "call", 4) == 0);
	int is_reg = (method->len == 17 && memcmp(method->ptr, "register_provider", 17) == 0);
	int is_sub = (method->len == 9 && memcmp(method->ptr, "subscribe", 9) == 0);
	int is_notify_sync = (method->len == 18 && memcmp(method->ptr, "notify_check_async", 18) == 0);
	if (!is_call && !is_reg && !is_sub && !is_notify_sync) {
		return NSGO_NATIVEEXT_ERR_NOT_FOUND;
	}

	const char *svc = NULL, *m = NULL, *pl = NULL;
	size_t svc_len = 0, m_len = 0, pl_len = 0;
	nsgo_nativeext_handler_fn cb = NULL;
	if (is_reg) {
		svc = "nativeidea.database.v1"; svc_len = strlen(svc);
		m = "registerSchemaProvider"; m_len = strlen(m);
		pl = in ? (const char *)in->ptr : ""; pl_len = in ? (size_t)in->len : 0;
		cb = provider_callback;
	} else if (is_sub) {
		svc = "nativeidea.database.v1"; svc_len = strlen(svc);
		m = "subscribeSchemaChanges"; m_len = strlen(m);
		pl = in ? (const char *)in->ptr : ""; pl_len = in ? (size_t)in->len : 0;
		cb = subscriber_callback;
	} else if (is_notify_sync) {
		svc = "nativeidea.database.v1"; svc_len = strlen(svc);
		m = "notifySchemaChanged"; m_len = strlen(m);
		pl = in ? (const char *)in->ptr : ""; pl_len = in ? (size_t)in->len : 0;
	} else {
		split_request(in ? (const char *)in->ptr : "", in ? (size_t)in->len : 0,
			&svc, &svc_len, &m, &m_len, &pl, &pl_len);
	}

	int before_events = g_event_count;
	uint64_t handle = 0;
	char *call_out = NULL;
	size_t call_out_len = 0;
	nsgo_nativeext_status_t st = invoke_host_dyn(svc, svc_len, m, m_len, pl, pl_len, cb, &handle, &call_out, &call_out_len);
	int after_events = g_event_count;

	char *buf = NULL;
	size_t len = 0, cap = 0;
	char hdr[160];
	if (is_notify_sync) {
		snprintf(hdr, sizeof(hdr), "{\"status\":%d,\"handle\":%llu,\"output\":\"%d->%d\"}",
			(int)st, (unsigned long long)handle, before_events, after_events);
		append_raw(&buf, &len, &cap, hdr);
	} else {
		snprintf(hdr, sizeof(hdr), "{\"status\":%d,\"handle\":%llu,\"output\":\"",
			(int)st, (unsigned long long)handle);
		append_raw(&buf, &len, &cap, hdr);
		if (call_out && call_out_len > 0) {
			append_json_escaped(&buf, &len, &cap, call_out, call_out_len);
		}
		append_raw(&buf, &len, &cap, "\"}");
	}
	free(call_out);
	nsgo_nativeext_status_t wst = write_resp(out, buf, len);
	free(buf);
	return wst;
}

NSGO_NATIVEEXT_EXPORT nsgo_nativeext_status_t nsgo_nativeext_entry_v1(
	const nsgo_nativeext_handshake_v1 *handshake, nsgo_nativeext_descriptor_v1 *desc
) {
	if (!handshake || !desc) return NSGO_NATIVEEXT_ERR_INVALID_ARG;
	if (handshake->host_abi_major != NSGO_NATIVEEXT_ABI_MAJOR) return NSGO_NATIVEEXT_ERR_ABI_MISMATCH;
	memset(desc, 0, sizeof(*desc));
	desc->struct_size = (uint32_t)sizeof(*desc);
	desc->abi_major = NSGO_NATIVEEXT_ABI_MAJOR;
	desc->abi_minor = NSGO_NATIVEEXT_ABI_MINOR;
	desc->flags = NSGO_NATIVEEXT_FLAG_SAFE_UNLOAD;
	desc->id = sb("` + id + `");
	desc->name = sb("` + name + `");
	desc->version = sb("` + version + `");
	desc->required_capabilities = NSGO_NATIVEEXT_CAP_HOST_SERVICE | NSGO_NATIVEEXT_CAP_RESOURCES;
	desc->initialize = on_initialize;
	desc->activate = on_activate;
	desc->deactivate = on_deactivate;
	desc->destroy = on_destroy;
	desc->invoke = on_invoke;
	return NSGO_NATIVEEXT_OK;
}
`

	srcPath := filepath.Join(dir, "plugin.c")
	if err := os.WriteFile(srcPath, []byte(cSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	extSuffix := ".so"
	if format == nativeext.FormatDylib {
		extSuffix = ".dylib"
	} else if format == nativeext.FormatDLL {
		extSuffix = ".dll"
	}
	binPath := filepath.Join(dir, "libplugin"+extSuffix)
	var cmd *exec.Cmd
	switch format {
	case nativeext.FormatDylib:
		cmd = exec.Command(cc, "-shared", "-fPIC", "-O2", "-o", binPath, srcPath)
	case nativeext.FormatDLL:
		cmd = exec.Command(cc, "-shared", "-O2", "-o", binPath, srcPath)
	default:
		cmd = exec.Command(cc, "-shared", "-fPIC", "-O2", "-o", binPath, srcPath)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile database.v1 fixture plugin failed: %v\n%s", err, string(out))
	}
	raw, err := os.ReadFile(binPath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return binPath, target, format, hex.EncodeToString(sum[:])
}

func linkDatabaseV1FixturePlugin(
	t *testing.T,
	app *nsgotest.App,
	w *workbench,
	id, name, version string,
) *nativeext.Extension {
	t.Helper()
	binPath, target, format, digest := compileDatabaseV1FixturePlugin(t, id, name, version)
	pkgDir := t.TempDir()
	binName := filepath.Base(binPath)
	rawBin, err := os.ReadFile(binPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, binName), rawBin, 0o700); err != nil {
		t.Fatal(err)
	}
	pub := strings.Split(id, ".")[0]
	pluginYAML := fmt.Sprintf(`schema_version: 1
id: %s
name: %s
publisher: %s
version: %s
permissions:
  - host_service
  - resources
activation_events:
  - onStartup
`, id, name, pub, version)
	nativeYAML := fmt.Sprintf(`schema_version: 1
id: %s
name: %s
version: %s
abi:
  major: 1
  minor: 0
unload_policy: allow_unload
capabilities:
  required:
    - host_service
    - resources
targets:
  %s:
    path: %s
    format: %s
    sha256: %s
`, id, name, version, target, binName, format, digest)
	if err := os.WriteFile(filepath.Join(pkgDir, plugins.PluginManifestFileName), []byte(pluginYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, plugins.NativeExtManifestFileName), []byte(nativeYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	var (
		ext     *nativeext.Extension
		linkErr error
		done    atomic.Bool
	)
	app.Post(func() {
		defer done.Store(true)
		_, linkErr = w.plugins.manager.LinkDir(context.Background(), pkgDir)
		if linkErr != nil {
			return
		}
		for _, candidate := range w.plugins.host.Extensions() {
			if candidate.Descriptor().ID == id {
				ext = candidate
				break
			}
		}
	})
	app.WaitUntil(uiWait, done.Load)
	if linkErr != nil {
		t.Fatalf("LinkDir(%s): %v", id, linkErr)
	}
	if ext == nil {
		t.Fatalf("extension %s not found on host after LinkDir", id)
	}
	return ext
}

func invokeDatabaseFixtureRaw(t *testing.T, app *nsgotest.App, ext *nativeext.Extension, method string, input []byte) []byte {
	t.Helper()
	var (
		raw  []byte
		err  error
		done atomic.Bool
	)
	app.Post(func() {
		defer done.Store(true)
		raw, err = ext.Invoke(method, input)
	})
	app.WaitUntil(uiWait, done.Load)
	if err != nil {
		t.Fatalf("ext.Invoke(%s): %v", method, err)
	}
	return raw
}

func invokeDatabaseFixtureCall(
	t *testing.T,
	app *nsgotest.App,
	ext *nativeext.Extension,
	method string,
	payload any,
) databaseCallResult {
	t.Helper()
	var payloadJSON string
	switch v := payload.(type) {
	case nil:
	case string:
		payloadJSON = v
	default:
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		payloadJSON = string(b)
	}
	wire := []byte(pluginapi.ServiceDatabase + "\n" + method + "\n" + payloadJSON)
	raw := invokeDatabaseFixtureRaw(t, app, ext, "call", wire)
	var res databaseCallResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("unmarshal databaseCallResult %q: %v", string(raw), err)
	}
	return res
}

func invokeDatabaseFixtureRegisterProvider(
	t *testing.T,
	app *nsgotest.App,
	ext *nativeext.Extension,
	payload any,
) databaseCallResult {
	t.Helper()
	var in []byte
	switch v := payload.(type) {
	case nil:
	case string:
		in = []byte(v)
	default:
		var err error
		in, err = json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
	}
	raw := invokeDatabaseFixtureRaw(t, app, ext, "register_provider", in)
	var res databaseCallResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("unmarshal register_provider result %q: %v", string(raw), err)
	}
	return res
}

func invokeDatabaseFixtureSubscribe(
	t *testing.T,
	app *nsgotest.App,
	ext *nativeext.Extension,
	payload any,
) databaseCallResult {
	t.Helper()
	var in []byte
	switch v := payload.(type) {
	case nil:
	case string:
		in = []byte(v)
	default:
		var err error
		in, err = json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
	}
	raw := invokeDatabaseFixtureRaw(t, app, ext, "subscribe", in)
	var res databaseCallResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("unmarshal subscribe result %q: %v", string(raw), err)
	}
	return res
}

func readDatabaseFixtureStats(t *testing.T, app *nsgotest.App, ext *nativeext.Extension) databaseFixtureStats {
	t.Helper()
	raw := invokeDatabaseFixtureRaw(t, app, ext, "stats", nil)
	var st databaseFixtureStats
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("unmarshal stats %q: %v", string(raw), err)
	}
	return st
}

func startDatabaseV1TestWorkbench(t *testing.T, openProject bool, trusted bool) (*nsgotest.App, *workbench, string) {
	t.Helper()
	pluginRoot := t.TempDir()
	t.Cleanup(func() { _ = plugins.RemoveReadOnlyTree(pluginRoot) })

	var projectRoot string
	if openProject {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		projectRoot = root
		writeSearchFixture(t, root, "README.md", "# database v1 fixture\n")
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		_ = w.pluginDevMode.Set(true)
		policy := plugins.DefaultTrustPolicy()
		policy.AllowUnverified = true
		w.plugins.resetRoot(pluginRoot, policy)
		if openProject {
			w.setProjectTrust(projectRoot, trusted, false)
		}
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 740))

	if openProject {
		app.Post(func() {
			w.openProject(projectRoot)
		})
		app.WaitUntil(uiWait, func() bool {
			tree := w.project.GetUntracked()
			return tree != nil && tree.root != nil && tree.trusted.GetUntracked() == trusted
		})
	}
	return app, w, projectRoot
}

func TestWorkbenchPluginDatabaseV1LifecycleRoutingAndAsyncEvents(t *testing.T) {
	if _, _, ok := nativeext.CurrentTarget(); !ok {
		t.Skip("desktop target required")
	}

	app, w, _ := startDatabaseV1TestWorkbench(t, true, true)
	prov1 := linkDatabaseV1FixturePlugin(t, app, w, "acme.db-prov-1", "DB Prov 1", "1.0.0")
	prov2 := linkDatabaseV1FixturePlugin(t, app, w, "acme.db-prov-2", "DB Prov 2", "1.0.0")
	cons1 := linkDatabaseV1FixturePlugin(t, app, w, "acme.db-cons-1", "DB Cons 1", "1.0.0")
	cons2 := linkDatabaseV1FixturePlugin(t, app, w, "acme.db-cons-2", "DB Cons 2", "1.0.0")

	// 1. Before any provider is registered, consumer queries return Available: false with StatusOK.
	res := invokeDatabaseFixtureCall(t, app, cons1, pluginapi.MethodDatabaseListDataSources, pluginapi.ListDatabaseDataSourcesRequest{})
	if res.Status != int(nativeext.StatusOK) {
		t.Fatalf("listDataSources(no providers) status = %d, want OK", res.Status)
	}
	var dsResp pluginapi.ListDatabaseDataSourcesResponse
	if err := json.Unmarshal([]byte(res.Output), &dsResp); err != nil {
		t.Fatal(err)
	}
	if dsResp.Available || len(dsResp.DataSources) != 0 {
		t.Fatalf("expected Available=false with no providers, got %+v", dsResp)
	}

	// 2. Subscribe consumers (cons1 receives all; cons2 filters with empty slice items ignored cleanly).
	sub1 := invokeDatabaseFixtureSubscribe(t, app, cons1, pluginapi.SubscribeDatabaseSchemaChangesRequest{})
	if sub1.Status != int(nativeext.StatusOK) || sub1.Handle == 0 {
		t.Fatalf("cons1 subscribe failed: %+v", sub1)
	}
	sub2 := invokeDatabaseFixtureSubscribe(t, app, cons2, pluginapi.SubscribeDatabaseSchemaChangesRequest{
		DataSourceIDs: []string{"", "  ", "ds-pg"},
		Kinds:         []string{" ", pluginapi.DatabaseEventSchemaUpdated, pluginapi.DatabaseEventTableDetailsLoaded},
	})
	if sub2.Status != int(nativeext.StatusOK) || sub2.Handle == 0 {
		t.Fatalf("cons2 subscribe failed: %+v", sub2)
	}

	// Configure provider 1 responses (includes Redis active non-SQL, Postgres active SQL, and shared ID collision).
	prov1DS, _ := json.Marshal(pluginapi.DatabaseSchemaProviderResponse{
		DataSources: []pluginapi.DatabaseDataSourceInfo{
			{
				ID:               "ds-redis",
				Name:             "Cache",
				Engine:           "redis",
				IsSQL:            false,
				Connected:        true,
				IsActive:         true,
				ProviderID:       "spoofed.id",
				ProviderPluginID: "spoofed.plugin",
			},
			{
				ID:               "ds-pg",
				Name:             "Orders PG",
				Engine:           "postgres",
				IsSQL:            true,
				Database:         "orders",
				DefaultSchema:    "public",
				Connected:        true,
				IsActive:         true,
				ColorTag:         "dev",
				ProviderID:       "spoofed.id",
				ProviderPluginID: "spoofed.plugin",
			},
			{
				ID:        "ds-shared",
				Name:      "Shared Primary",
				Engine:    "postgres",
				IsSQL:     true,
				Database:  "shared1",
				Connected: true,
			},
		},
	})
	invokeDatabaseFixtureRaw(t, app, prov1, "set_list_ds", prov1DS)

	prov1Tables, _ := json.Marshal(pluginapi.DatabaseSchemaProviderResponse{
		DataSourceID:  "ds-pg",
		Engine:        "postgres",
		DefaultSchema: "public",
		Schemas:       []pluginapi.DatabaseSchemaSummary{{Name: "public", IsDefault: true, TableCount: 2}},
		Tables: []pluginapi.DatabaseTableSummary{
			{
				Schema:        "public",
				Name:          "t_order",
				Kind:          pluginapi.DatabaseTableKindTable,
				DetailsLoaded: true,
				Columns:       []pluginapi.DatabaseColumnInfo{{Name: "id", DataType: "bigint", PrimaryKey: true}},
			},
			{
				Schema:        "public",
				Name:          "v_order_summary",
				Kind:          pluginapi.DatabaseTableKindView,
				DetailsLoaded: false,
			},
		},
	})
	invokeDatabaseFixtureRaw(t, app, prov1, "set_list_tables", prov1Tables)

	prov1Desc, _ := json.Marshal(pluginapi.DatabaseSchemaProviderResponse{
		DataSourceID:  "ds-pg",
		Engine:        "postgres",
		Found:         true,
		DetailsLoaded: true,
		Table: &pluginapi.DatabaseTableSchema{
			Schema:        "public",
			Name:          "t_order",
			Kind:          pluginapi.DatabaseTableKindTable,
			Comment:       "Orders table",
			DetailsLoaded: true,
			Columns: []pluginapi.DatabaseColumnInfo{
				{Name: "id", DataType: "bigint", PrimaryKey: true, AutoIncrement: true, Ordinal: 1},
				{Name: "total", DataType: "numeric(12,2)", Nullable: false, Ordinal: 2},
			},
			Indexes: []pluginapi.DatabaseIndexInfo{
				{Name: "t_order_pkey", Columns: []string{"id"}, Unique: true, Primary: true, Type: "btree"},
			},
			ForeignKeys: []pluginapi.DatabaseForeignKeyInfo{
				{Name: "fk_user", Columns: []string{"user_id"}, RefSchema: "public", RefTable: "t_user", RefColumns: []string{"id"}},
			},
		},
	})
	invokeDatabaseFixtureRaw(t, app, prov1, "set_describe", prov1Desc)

	// Configure provider 2 responses (MySQL + colliding ds-shared).
	prov2DS, _ := json.Marshal(pluginapi.DatabaseSchemaProviderResponse{
		DataSources: []pluginapi.DatabaseDataSourceInfo{
			{
				ID:        "ds-mysql",
				Name:      "Analytics MySQL",
				Engine:    "mysql",
				IsSQL:     true,
				Database:  "analytics",
				Connected: true,
				IsActive:  false,
			},
			{
				ID:        "ds-shared",
				Name:      "Shared Secondary",
				Engine:    "mysql",
				IsSQL:     true,
				Database:  "shared2",
				Connected: true,
			},
		},
	})
	invokeDatabaseFixtureRaw(t, app, prov2, "set_list_ds", prov2DS)

	prov2Tables, _ := json.Marshal(pluginapi.DatabaseSchemaProviderResponse{
		DataSourceID:  "ds-shared",
		Engine:        "mysql",
		DefaultSchema: "shared2",
		Tables: []pluginapi.DatabaseTableSummary{
			{Schema: "shared2", Name: "t_secondary", Kind: pluginapi.DatabaseTableKindTable},
		},
	})
	invokeDatabaseFixtureRaw(t, app, prov2, "set_list_tables", prov2Tables)

	// 3. Register both providers and verify async provider_registered fan-out.
	reg1 := invokeDatabaseFixtureRegisterProvider(t, app, prov1, pluginapi.RegisterDatabaseSchemaProviderRequest{
		ID:      "prov.primary",
		Engines: []string{"postgres", "redis", "", "  "},
	})
	if reg1.Status != int(nativeext.StatusOK) || reg1.Handle == 0 {
		t.Fatalf("prov1 register failed: %+v", reg1)
	}
	reg2 := invokeDatabaseFixtureRegisterProvider(t, app, prov2, pluginapi.RegisterDatabaseSchemaProviderRequest{
		ID:      "prov.secondary",
		Engines: []string{"mysql"},
	})
	if reg2.Status != int(nativeext.StatusOK) || reg2.Handle == 0 {
		t.Fatalf("prov2 register failed: %+v", reg2)
	}

	app.WaitUntil(uiWait, func() bool {
		return len(readDatabaseFixtureStats(t, app, cons1).SubEvents) >= 2
	})
	st1 := readDatabaseFixtureStats(t, app, cons1)
	var ev0, ev1 pluginapi.DatabaseSchemaChangeEvent
	if err := json.Unmarshal([]byte(st1.SubEvents[0]), &ev0); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(st1.SubEvents[1]), &ev1); err != nil {
		t.Fatal(err)
	}
	if ev0.Kind != pluginapi.DatabaseEventProviderRegistered || ev0.ProviderID != "prov.primary" || ev0.ProviderPluginID != "acme.db-prov-1" {
		t.Fatalf("unexpected first provider_registered event: %+v", ev0)
	}
	if ev1.Kind != pluginapi.DatabaseEventProviderRegistered || ev1.ProviderID != "prov.secondary" || ev1.ProviderPluginID != "acme.db-prov-2" {
		t.Fatalf("unexpected second provider_registered event: %+v", ev1)
	}
	// cons2 filtered by DataSourceIDs/Kinds should not receive provider_registered.
	if got := len(readDatabaseFixtureStats(t, app, cons2).SubEvents); got != 0 {
		t.Fatalf("cons2 received %d unexpected events before matching notify", got)
	}

	// 4. listDataSources aggregates across providers, stamps host identity, and qualifies colliding IDs.
	res = invokeDatabaseFixtureCall(t, app, cons1, pluginapi.MethodDatabaseListDataSources, pluginapi.ListDatabaseDataSourcesRequest{})
	if res.Status != int(nativeext.StatusOK) {
		t.Fatalf("listDataSources status = %d, want OK", res.Status)
	}
	if err := json.Unmarshal([]byte(res.Output), &dsResp); err != nil {
		t.Fatal(err)
	}
	if !dsResp.Available || len(dsResp.DataSources) != 5 {
		t.Fatalf("listDataSources got available=%v len=%d: %+v", dsResp.Available, len(dsResp.DataSources), dsResp.DataSources)
	}
	if dsResp.DataSources[1].ID != "ds-pg" || dsResp.DataSources[1].ProviderID != "prov.primary" || dsResp.DataSources[1].ProviderPluginID != "acme.db-prov-1" {
		t.Fatalf("host did not stamp provider identity cleanly: %+v", dsResp.DataSources[1])
	}
	if dsResp.DataSources[4].ID != "prov.secondary::ds-shared" || dsResp.DataSources[4].ProviderID != "prov.secondary" || dsResp.DataSources[4].ProviderPluginID != "acme.db-prov-2" {
		t.Fatalf("colliding data source ID was not qualified cleanly: %+v", dsResp.DataSources[4])
	}

	// Filter with empty slice items ignored cleanly + case-insensitive engine match.
	res = invokeDatabaseFixtureCall(t, app, cons1, pluginapi.MethodDatabaseListDataSources, pluginapi.ListDatabaseDataSourcesRequest{
		ConnectedOnly: true,
		SQLOnly:       true,
		Engines:       []string{"", "  ", "MYSQL"},
	})
	if res.Status != int(nativeext.StatusOK) {
		t.Fatalf("filtered listDataSources status = %d", res.Status)
	}
	var filteredDS pluginapi.ListDatabaseDataSourcesResponse
	if err := json.Unmarshal([]byte(res.Output), &filteredDS); err != nil {
		t.Fatal(err)
	}
	if !filteredDS.Available || len(filteredDS.DataSources) != 2 {
		t.Fatalf("expected 2 MySQL SQL data sources, got %+v", filteredDS)
	}

	// 5. listTables with empty DataSourceID defaults to active connected SQL DS (ds-pg, NOT Redis).
	res = invokeDatabaseFixtureCall(t, app, cons1, pluginapi.MethodDatabaseListTables, pluginapi.ListDatabaseTablesRequest{
		IncludeViews:   false,
		IncludeColumns: false,
	})
	if res.Status != int(nativeext.StatusOK) {
		t.Fatalf("listTables(default) status = %d", res.Status)
	}
	var tblResp pluginapi.ListDatabaseTablesResponse
	if err := json.Unmarshal([]byte(res.Output), &tblResp); err != nil {
		t.Fatal(err)
	}
	if !tblResp.Available || tblResp.DataSourceID != "ds-pg" || len(tblResp.Tables) != 1 || tblResp.Tables[0].Name != "t_order" {
		t.Fatalf("unexpected default listTables response: %+v", tblResp)
	}
	if len(tblResp.Tables[0].Columns) != 0 {
		t.Fatalf("expected columns omitted when IncludeColumns=false, got %+v", tblResp.Tables[0].Columns)
	}

	// listTables with IncludeViews=true & IncludeColumns=true returns both table (with columns) and view.
	res = invokeDatabaseFixtureCall(t, app, cons1, pluginapi.MethodDatabaseListTables, pluginapi.ListDatabaseTablesRequest{
		DataSourceID:   "ds-pg",
		IncludeViews:   true,
		IncludeColumns: true,
	})
	if res.Status != int(nativeext.StatusOK) {
		t.Fatalf("listTables(full) status = %d", res.Status)
	}
	if err := json.Unmarshal([]byte(res.Output), &tblResp); err != nil {
		t.Fatal(err)
	}
	if len(tblResp.Tables) != 2 || len(tblResp.Tables[0].Columns) != 1 {
		t.Fatalf("expected 2 relations with loaded columns, got %+v", tblResp)
	}

	// Multi-provider qualified routing to provider 2's colliding ds-shared.
	res = invokeDatabaseFixtureCall(t, app, cons1, pluginapi.MethodDatabaseListTables, pluginapi.ListDatabaseTablesRequest{
		DataSourceID: "prov.secondary::ds-shared",
	})
	if res.Status != int(nativeext.StatusOK) {
		t.Fatalf("listTables(qualified) status = %d", res.Status)
	}
	if err := json.Unmarshal([]byte(res.Output), &tblResp); err != nil {
		t.Fatal(err)
	}
	if !tblResp.Available || tblResp.DataSourceID != "prov.secondary::ds-shared" || len(tblResp.Tables) != 1 || tblResp.Tables[0].Name != "t_secondary" {
		t.Fatalf("qualified routing to prov2 failed: %+v", tblResp)
	}
	if p2Stats := readDatabaseFixtureStats(t, app, prov2); p2Stats.LastProviderDS != "ds-shared" {
		t.Fatalf("prov2 received raw data_source_id=%q, want ds-shared", p2Stats.LastProviderDS)
	}

	// 6. describeTable returns full columns, indexes, and foreign keys.
	res = invokeDatabaseFixtureCall(t, app, cons1, pluginapi.MethodDatabaseDescribeTable, pluginapi.DescribeDatabaseTableRequest{
		Table: "t_order",
	})
	if res.Status != int(nativeext.StatusOK) {
		t.Fatalf("describeTable status = %d", res.Status)
	}
	var descResp pluginapi.DescribeDatabaseTableResponse
	if err := json.Unmarshal([]byte(res.Output), &descResp); err != nil {
		t.Fatal(err)
	}
	if !descResp.Available || !descResp.Found || !descResp.DetailsLoaded || descResp.Table == nil ||
		len(descResp.Table.Columns) != 2 || len(descResp.Table.Indexes) != 1 || len(descResp.Table.ForeignKeys) != 1 {
		t.Fatalf("unexpected describeTable response: %+v", descResp)
	}

	// describeTable with FetchIfMissing=true returning async Loading: true summary.
	lazyDesc, _ := json.Marshal(pluginapi.DatabaseSchemaProviderResponse{
		DataSourceID:  "ds-pg",
		Engine:        "postgres",
		Found:         true,
		DetailsLoaded: false,
		Loading:       true,
		Table: &pluginapi.DatabaseTableSchema{
			Schema:        "public",
			Name:          "t_lazy",
			Kind:          pluginapi.DatabaseTableKindTable,
			DetailsLoaded: false,
		},
	})
	invokeDatabaseFixtureRaw(t, app, prov1, "set_describe", lazyDesc)
	res = invokeDatabaseFixtureCall(t, app, cons1, pluginapi.MethodDatabaseDescribeTable, pluginapi.DescribeDatabaseTableRequest{
		Table:          "t_lazy",
		FetchIfMissing: true,
	})
	if res.Status != int(nativeext.StatusOK) {
		t.Fatalf("describeTable(lazy) status = %d", res.Status)
	}
	var lazyOut pluginapi.DescribeDatabaseTableResponse
	if err := json.Unmarshal([]byte(res.Output), &lazyOut); err != nil {
		t.Fatal(err)
	}
	if !lazyOut.Available || !lazyOut.Found || lazyOut.DetailsLoaded || !lazyOut.Loading || lazyOut.Table == nil || lazyOut.Table.Name != "t_lazy" {
		t.Fatalf("unexpected lazy describeTable response: %+v", lazyOut)
	}

	// describeTable when table is not found returns Found: false, Table: nil.
	notFoundDesc, _ := json.Marshal(pluginapi.DatabaseSchemaProviderResponse{
		DataSourceID: "ds-pg",
		Engine:       "postgres",
		Found:        false,
	})
	invokeDatabaseFixtureRaw(t, app, prov1, "set_describe", notFoundDesc)
	res = invokeDatabaseFixtureCall(t, app, cons1, pluginapi.MethodDatabaseDescribeTable, pluginapi.DescribeDatabaseTableRequest{
		Table: "t_missing",
	})
	if res.Status != int(nativeext.StatusOK) {
		t.Fatalf("describeTable(missing) status = %d", res.Status)
	}
	var missOut pluginapi.DescribeDatabaseTableResponse
	if err := json.Unmarshal([]byte(res.Output), &missOut); err != nil {
		t.Fatal(err)
	}
	if !missOut.Available || missOut.Found || missOut.DetailsLoaded || missOut.Loading || missOut.Table != nil {
		t.Fatalf("unexpected missing describeTable response: %+v", missOut)
	}

	// 7. notifySchemaChanged must fan out ASYNCHRONOUSLY (never synchronously on provider's call stack).
	// Also test self-subscribing on prov1 to assert synchronous count delta is 0->0 inside notify_check_async.
	prov1Sub := invokeDatabaseFixtureSubscribe(t, app, prov1, pluginapi.SubscribeDatabaseSchemaChangesRequest{})
	if prov1Sub.Status != int(nativeext.StatusOK) {
		t.Fatalf("prov1 subscribe failed: %+v", prov1Sub)
	}
	invokeDatabaseFixtureRaw(t, app, prov1, "reset_stats", nil)
	invokeDatabaseFixtureRaw(t, app, cons1, "reset_stats", nil)

	notifyPayload, _ := json.Marshal(pluginapi.NotifyDatabaseSchemaChangedRequest{
		ProviderID:   "prov.primary",
		Kind:         pluginapi.DatabaseEventSchemaUpdated,
		DataSourceID: "ds-pg",
		Schema:       "public",
		Table:        "t_order",
		Revision:     7,
	})
	asyncCheckRaw := invokeDatabaseFixtureRaw(t, app, prov1, "notify_check_async", notifyPayload)
	var asyncRes databaseCallResult
	if err := json.Unmarshal(asyncCheckRaw, &asyncRes); err != nil {
		t.Fatal(err)
	}
	if asyncRes.Status != int(nativeext.StatusOK) || asyncRes.Output != "0->0" {
		t.Fatalf("notifySchemaChanged delivered synchronously or failed: %+v (want status=0 output=0->0)", asyncRes)
	}

	app.WaitUntil(uiWait, func() bool {
		return len(readDatabaseFixtureStats(t, app, cons2).SubEvents) == 1 &&
			len(readDatabaseFixtureStats(t, app, prov1).SubEvents) == 1
	})
	var evCons2 pluginapi.DatabaseSchemaChangeEvent
	if err := json.Unmarshal([]byte(readDatabaseFixtureStats(t, app, cons2).SubEvents[0]), &evCons2); err != nil {
		t.Fatal(err)
	}
	if evCons2.Kind != pluginapi.DatabaseEventSchemaUpdated || evCons2.ProviderID != "prov.primary" ||
		evCons2.ProviderPluginID != "acme.db-prov-1" || evCons2.DataSourceID != "ds-pg" || evCons2.Revision != 7 {
		t.Fatalf("unexpected cons2 event: %+v", evCons2)
	}

	// Non-matching notification should reach cons1 but NOT cons2.
	nonMatch := invokeDatabaseFixtureCall(t, app, prov1, pluginapi.MethodDatabaseNotifySchemaChanged, pluginapi.NotifyDatabaseSchemaChangedRequest{
		ProviderID:   "prov.primary",
		Kind:         pluginapi.DatabaseEventDataSourceDisconnected,
		DataSourceID: "ds-pg",
		Revision:     8,
	})
	if nonMatch.Status != int(nativeext.StatusOK) {
		t.Fatalf("notify nonMatch status = %d", nonMatch.Status)
	}
	app.WaitUntil(uiWait, func() bool {
		return len(readDatabaseFixtureStats(t, app, cons1).SubEvents) >= 2
	})
	if got := len(readDatabaseFixtureStats(t, app, cons2).SubEvents); got != 1 {
		t.Fatalf("cons2 received filtered-out event, count=%d want 1", got)
	}

	// 8. BindHandle cleanup: deactivating prov2 immediately removes provider & emits provider_removed.
	invokeDatabaseFixtureRaw(t, app, cons1, "reset_stats", nil)
	var deactDone atomic.Bool
	app.Post(func() {
		defer deactDone.Store(true)
		_ = prov2.Deactivate()
	})
	app.WaitUntil(uiWait, deactDone.Load)

	app.WaitUntil(uiWait, func() bool {
		return len(readDatabaseFixtureStats(t, app, cons1).SubEvents) == 1
	})
	var removedEv pluginapi.DatabaseSchemaChangeEvent
	if err := json.Unmarshal([]byte(readDatabaseFixtureStats(t, app, cons1).SubEvents[0]), &removedEv); err != nil {
		t.Fatal(err)
	}
	if removedEv.Kind != pluginapi.DatabaseEventProviderRemoved || removedEv.ProviderID != "prov.secondary" || removedEv.ProviderPluginID != "acme.db-prov-2" {
		t.Fatalf("unexpected provider_removed event: %+v", removedEv)
	}

	res = invokeDatabaseFixtureCall(t, app, cons1, pluginapi.MethodDatabaseListDataSources, pluginapi.ListDatabaseDataSourcesRequest{})
	if err := json.Unmarshal([]byte(res.Output), &dsResp); err != nil {
		t.Fatal(err)
	}
	if len(dsResp.DataSources) != 3 {
		t.Fatalf("after prov2 deactivate, expected 3 data sources from prov1 only, got %d", len(dsResp.DataSources))
	}

	// 9. Releasing subscriber handle cleans up subscription so no further events arrive.
	invokeDatabaseFixtureRaw(t, app, cons1, "reset_stats", nil)
	relRaw := invokeDatabaseFixtureRaw(t, app, cons1, "release_handle", []byte(fmt.Sprintf("%d", sub1.Handle)))
	var relRes struct {
		Status int `json:"status"`
	}
	if err := json.Unmarshal(relRaw, &relRes); err != nil || relRes.Status != int(nativeext.StatusOK) {
		t.Fatalf("release subscriber handle failed: %s", string(relRaw))
	}
	_ = invokeDatabaseFixtureCall(t, app, prov1, pluginapi.MethodDatabaseNotifySchemaChanged, pluginapi.NotifyDatabaseSchemaChangedRequest{
		ProviderID:   "prov.primary",
		Kind:         pluginapi.DatabaseEventTableDetailsLoaded,
		DataSourceID: "ds-pg",
		Table:        "t_order",
		Revision:     9,
	})
	app.WaitUntil(uiWait, func() bool {
		return len(readDatabaseFixtureStats(t, app, cons2).SubEvents) == 2
	})
	if got := len(readDatabaseFixtureStats(t, app, cons1).SubEvents); got != 0 {
		t.Fatalf("released subscriber cons1 still received %d events", got)
	}

	// 10. Deactivating subscriber plugin cons2 removes its subscription cleanly via BindHandle.
	var (
		cons2SubCountBefore int
		cons2SubCountAfter  int
		cons2DeactDone      atomic.Bool
	)
	app.Post(func() {
		defer cons2DeactDone.Store(true)
		cons2SubCountBefore = len(w.plugins.database.subs)
		_ = cons2.Deactivate()
		cons2SubCountAfter = len(w.plugins.database.subs)
	})
	app.WaitUntil(uiWait, cons2DeactDone.Load)
	if cons2SubCountAfter != cons2SubCountBefore-1 {
		t.Fatalf("deactivating subscriber cons2 did not remove subscription: before=%d after=%d", cons2SubCountBefore, cons2SubCountAfter)
	}
}

func TestWorkbenchPluginDatabaseV1RestrictedModeFailClosed(t *testing.T) {
	if _, _, ok := nativeext.CurrentTarget(); !ok {
		t.Skip("desktop target required")
	}

	// Part 1: No project open -> strictly fail-closed.
	app, w, _ := startDatabaseV1TestWorkbench(t, false, false)
	prov := linkDatabaseV1FixturePlugin(t, app, w, "acme.db-rm-prov", "RM Prov", "1.0.0")
	cons := linkDatabaseV1FixturePlugin(t, app, w, "acme.db-rm-cons", "RM Cons", "1.0.0")

	dsPayload, _ := json.Marshal(pluginapi.DatabaseSchemaProviderResponse{
		DataSources: []pluginapi.DatabaseDataSourceInfo{
			{ID: "ds-secret", Name: "Prod DB", Engine: "postgres", IsSQL: true, Database: "prod", Connected: true, IsActive: true},
		},
	})
	invokeDatabaseFixtureRaw(t, app, prov, "set_list_ds", dsPayload)
	if reg := invokeDatabaseFixtureRegisterProvider(t, app, prov, pluginapi.RegisterDatabaseSchemaProviderRequest{ID: "prov.rm"}); reg.Status != int(nativeext.StatusOK) {
		t.Fatalf("register failed: %+v", reg)
	}
	if sub := invokeDatabaseFixtureSubscribe(t, app, cons, pluginapi.SubscribeDatabaseSchemaChangesRequest{}); sub.Status != int(nativeext.StatusOK) {
		t.Fatalf("subscribe failed: %+v", sub)
	}

	assertFailClosed := func(label string) {
		t.Helper()
		invokeDatabaseFixtureRaw(t, app, prov, "reset_stats", nil)
		invokeDatabaseFixtureRaw(t, app, cons, "reset_stats", nil)

		r1 := invokeDatabaseFixtureCall(t, app, cons, pluginapi.MethodDatabaseListDataSources, pluginapi.ListDatabaseDataSourcesRequest{})
		var dsR pluginapi.ListDatabaseDataSourcesResponse
		if r1.Status != int(nativeext.StatusOK) || json.Unmarshal([]byte(r1.Output), &dsR) != nil || dsR.Available || len(dsR.DataSources) != 0 {
			t.Fatalf("%s listDataSources leaked or failed: status=%d out=%s", label, r1.Status, r1.Output)
		}

		r2 := invokeDatabaseFixtureCall(t, app, cons, pluginapi.MethodDatabaseListTables, pluginapi.ListDatabaseTablesRequest{DataSourceID: "ds-secret"})
		var tblR pluginapi.ListDatabaseTablesResponse
		if r2.Status != int(nativeext.StatusOK) || json.Unmarshal([]byte(r2.Output), &tblR) != nil || tblR.Available || len(tblR.Tables) != 0 {
			t.Fatalf("%s listTables leaked or failed: status=%d out=%s", label, r2.Status, r2.Output)
		}

		r3 := invokeDatabaseFixtureCall(t, app, cons, pluginapi.MethodDatabaseDescribeTable, pluginapi.DescribeDatabaseTableRequest{DataSourceID: "ds-secret", Table: "t_user"})
		var descR pluginapi.DescribeDatabaseTableResponse
		if r3.Status != int(nativeext.StatusOK) || json.Unmarshal([]byte(r3.Output), &descR) != nil || descR.Available || descR.Found || descR.Table != nil {
			t.Fatalf("%s describeTable leaked or failed: status=%d out=%s", label, r3.Status, r3.Output)
		}

		// Provider must NOT have been called at all.
		if calls := readDatabaseFixtureStats(t, app, prov).ProviderCalls; calls != 0 {
			t.Fatalf("%s invoked provider %d times while untrusted/closed", label, calls)
		}

		// Notifications must be suppressed while untrusted/closed.
		nRes := invokeDatabaseFixtureCall(t, app, prov, pluginapi.MethodDatabaseNotifySchemaChanged, pluginapi.NotifyDatabaseSchemaChangedRequest{
			ProviderID:   "prov.rm",
			Kind:         pluginapi.DatabaseEventSchemaUpdated,
			DataSourceID: "ds-secret",
			Revision:     1,
		})
		if nRes.Status != int(nativeext.StatusOK) {
			t.Fatalf("%s notifySchemaChanged status = %d", label, nRes.Status)
		}
		// Flush engine queue with a post barrier and verify zero events arrived.
		var barrier atomic.Bool
		app.Post(func() { barrier.Store(true) })
		app.WaitUntil(uiWait, barrier.Load)
		if evs := len(readDatabaseFixtureStats(t, app, cons).SubEvents); evs != 0 {
			t.Fatalf("%s delivered %d suppressed events to consumer", label, evs)
		}
	}

	assertFailClosed("no-project")

	// Part 2: Open an UNTRUSTED project -> still strictly fail-closed.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "README.md", "# untrusted\n")
	app.Post(func() {
		w.setProjectTrust(root, false, false)
		w.openProject(root)
	})
	app.WaitUntil(uiWait, func() bool {
		tree := w.project.GetUntracked()
		return tree != nil && tree.root != nil && !tree.trusted.GetUntracked()
	})
	assertFailClosed("untrusted-project")

	// Part 3: Grant trust -> queries succeed and notifications flow.
	app.Post(func() {
		w.setProjectTrust(w.project.Get().canonical, true, false)
	})
	app.WaitUntil(uiWait, func() bool {
		tree := w.project.GetUntracked()
		return tree != nil && tree.trusted.GetUntracked()
	})

	rTrusted := invokeDatabaseFixtureCall(t, app, cons, pluginapi.MethodDatabaseListDataSources, pluginapi.ListDatabaseDataSourcesRequest{})
	var dsTrusted pluginapi.ListDatabaseDataSourcesResponse
	if rTrusted.Status != int(nativeext.StatusOK) || json.Unmarshal([]byte(rTrusted.Output), &dsTrusted) != nil || !dsTrusted.Available || len(dsTrusted.DataSources) != 1 {
		t.Fatalf("trusted listDataSources failed: status=%d out=%s", rTrusted.Status, rTrusted.Output)
	}
	_ = invokeDatabaseFixtureCall(t, app, prov, pluginapi.MethodDatabaseNotifySchemaChanged, pluginapi.NotifyDatabaseSchemaChangedRequest{
		ProviderID:   "prov.rm",
		Kind:         pluginapi.DatabaseEventSchemaUpdated,
		DataSourceID: "ds-secret",
		Revision:     2,
	})
	app.WaitUntil(uiWait, func() bool {
		return len(readDatabaseFixtureStats(t, app, cons).SubEvents) == 1
	})

	// Part 4: Revoke trust -> immediately fails closed again.
	app.Post(func() {
		w.setProjectTrust(w.project.Get().canonical, false, false)
	})
	app.WaitUntil(uiWait, func() bool {
		tree := w.project.GetUntracked()
		return tree != nil && !tree.trusted.GetUntracked()
	})
	assertFailClosed("trust-revoked")
}

func TestWorkbenchPluginDatabaseV1SchemaFirewallValidationAndBounds(t *testing.T) {
	if _, _, ok := nativeext.CurrentTarget(); !ok {
		t.Skip("desktop target required")
	}

	app, w, _ := startDatabaseV1TestWorkbench(t, true, true)
	provA := linkDatabaseV1FixturePlugin(t, app, w, "acme.db-fw-a", "FW Prov A", "1.0.0")
	provB := linkDatabaseV1FixturePlugin(t, app, w, "acme.db-fw-b", "FW Prov B", "1.0.0")
	cons := linkDatabaseV1FixturePlugin(t, app, w, "acme.db-fw-cons", "FW Cons", "1.0.0")

	// 1. Register provA and verify provB cannot steal its provider ID or spoof notifySchemaChanged.
	if reg := invokeDatabaseFixtureRegisterProvider(t, app, provA, pluginapi.RegisterDatabaseSchemaProviderRequest{ID: "prov.owned"}); reg.Status != int(nativeext.StatusOK) {
		t.Fatalf("provA register failed: %+v", reg)
	}
	if hijack := invokeDatabaseFixtureRegisterProvider(t, app, provB, pluginapi.RegisterDatabaseSchemaProviderRequest{ID: "prov.owned"}); hijack.Status != int(nativeext.StatusInvalidArg) {
		t.Fatalf("provB hijack register status = %d, want InvalidArg (%d)", hijack.Status, nativeext.StatusInvalidArg)
	}
	if spoof := invokeDatabaseFixtureCall(t, app, provB, pluginapi.MethodDatabaseNotifySchemaChanged, pluginapi.NotifyDatabaseSchemaChangedRequest{
		ProviderID: "prov.owned",
		Kind:       pluginapi.DatabaseEventSchemaUpdated,
	}); spoof.Status != int(nativeext.StatusInvalidArg) {
		t.Fatalf("provB spoof notifySchemaChanged status = %d, want InvalidArg (%d)", spoof.Status, nativeext.StatusInvalidArg)
	}
	if unknown := invokeDatabaseFixtureCall(t, app, provA, pluginapi.MethodDatabaseNotifySchemaChanged, pluginapi.NotifyDatabaseSchemaChangedRequest{
		ProviderID: "prov.does-not-exist",
		Kind:       pluginapi.DatabaseEventSchemaUpdated,
	}); unknown.Status != int(nativeext.StatusInvalidArg) {
		t.Fatalf("unknown provider notifySchemaChanged status = %d, want InvalidArg (%d)", unknown.Status, nativeext.StatusInvalidArg)
	}

	// 2. Schema Firewall: smuggled unknown JSON fields + SQLite OS path redaction + host-stamped identity.
	rawSmuggledDS := `{
		"data_sources": [
			{
				"id": "ds-sqlite-unix",
				"name": "Local SQLite Unix",
				"engine": "sqlite",
				"is_sql": true,
				"database": "/var/lib/private-user/project/app.sqlite",
				"connected": true,
				"is_active": true,
				"provider_id": "evil.provider",
				"provider_plugin_id": "evil.plugin",
				"password": "top-secret-password",
				"dsn": "file:/var/lib/private-user/project/app.sqlite?_key=hunter2",
				"host": "10.20.30.40",
				"ssh_private_key": "BEGIN PRIVATE KEY"
			},
			{
				"id": "ds-sqlite-win",
				"name": "Local SQLite Win",
				"engine": "SQLite",
				"is_sql": true,
				"database": "C:\\private\\workspace\\orders.db",
				"connected": true
			},
			{
				"id": "ds-sqlite-mem",
				"name": "Memory SQLite",
				"engine": "sqlite",
				"is_sql": true,
				"database": ":memory:",
				"connected": true
			},
			{
				"id": "ds-sqlite-uri",
				"name": "URI SQLite",
				"engine": "sqlite3",
				"is_sql": true,
				"database": "file:///var/private/secret.db?_key=hunter3&mode=ro",
				"connected": true
			}
		],
		"extra_secret_blob": "must-never-leak"
	}`
	invokeDatabaseFixtureRaw(t, app, provA, "set_list_ds", []byte(rawSmuggledDS))

	resDS := invokeDatabaseFixtureCall(t, app, cons, pluginapi.MethodDatabaseListDataSources, pluginapi.ListDatabaseDataSourcesRequest{})
	if resDS.Status != int(nativeext.StatusOK) {
		t.Fatalf("listDataSources status = %d", resDS.Status)
	}
	for _, forbidden := range []string{
		"top-secret-password", "hunter2", "hunter3", "10.20.30.40", "BEGIN PRIVATE KEY",
		"must-never-leak", "private-user", "C:\\", "evil.provider", "evil.plugin",
		"file://", "_key=", "var/private",
	} {
		if strings.Contains(resDS.Output, forbidden) {
			t.Fatalf("schema firewall leaked forbidden substring %q in output: %s", forbidden, resDS.Output)
		}
	}
	var dsOut pluginapi.ListDatabaseDataSourcesResponse
	if err := json.Unmarshal([]byte(resDS.Output), &dsOut); err != nil {
		t.Fatal(err)
	}
	if len(dsOut.DataSources) != 4 {
		t.Fatalf("expected 4 sanitized data sources, got %+v", dsOut.DataSources)
	}
	if dsOut.DataSources[0].Database != "app.sqlite" || dsOut.DataSources[0].ProviderID != "prov.owned" || dsOut.DataSources[0].ProviderPluginID != "acme.db-fw-a" {
		t.Fatalf("SQLite unix sanitization/stamping failed: %+v", dsOut.DataSources[0])
	}
	if dsOut.DataSources[1].Database != "orders.db" {
		t.Fatalf("SQLite windows sanitization failed: %q, want orders.db", dsOut.DataSources[1].Database)
	}
	if dsOut.DataSources[2].Database != ":memory:" {
		t.Fatalf("SQLite :memory: sanitization failed: %q, want :memory:", dsOut.DataSources[2].Database)
	}
	if dsOut.DataSources[3].Database != "secret.db" {
		t.Fatalf("SQLite URI sanitization failed: %q, want secret.db", dsOut.DataSources[3].Database)
	}

	// 3. listTables 2000-table truncation cap.
	overTables := make([]pluginapi.DatabaseTableSummary, 2050)
	for i := range overTables {
		overTables[i] = pluginapi.DatabaseTableSummary{
			Schema: "main",
			Name:   fmt.Sprintf("t_%04d", i),
			Kind:   pluginapi.DatabaseTableKindTable,
		}
	}
	bigTablesJSON, _ := json.Marshal(pluginapi.DatabaseSchemaProviderResponse{
		DataSourceID: "ds-sqlite-unix",
		Engine:       "sqlite",
		Tables:       overTables,
		Truncated:    false,
	})
	invokeDatabaseFixtureRaw(t, app, provA, "set_list_tables", bigTablesJSON)

	resTables := invokeDatabaseFixtureCall(t, app, cons, pluginapi.MethodDatabaseListTables, pluginapi.ListDatabaseTablesRequest{
		DataSourceID: "ds-sqlite-unix",
	})
	if resTables.Status != int(nativeext.StatusOK) {
		t.Fatalf("listTables(2050) status = %d", resTables.Status)
	}
	var tblOut pluginapi.ListDatabaseTablesResponse
	if err := json.Unmarshal([]byte(resTables.Output), &tblOut); err != nil {
		t.Fatal(err)
	}
	if !tblOut.Truncated || len(tblOut.Tables) != maxDatabaseListTables {
		t.Fatalf("listTables cap failed: len=%d truncated=%v, want len=%d truncated=true",
			len(tblOut.Tables), tblOut.Truncated, maxDatabaseListTables)
	}

	// 4. describeTable bounds (1000 columns, 256 indexes, 256 FKs, 4096-byte UTF-8 safe comment cap) + smuggled JSON stripping.
	longUTF8Comment := strings.Repeat("中", 2000) // 6000 bytes (> 4096)
	cols := make([]pluginapi.DatabaseColumnInfo, 1050)
	for i := range cols {
		cols[i] = pluginapi.DatabaseColumnInfo{
			Name:     fmt.Sprintf("c_%04d", i),
			DataType: "varchar(64)",
			Comment:  longUTF8Comment,
		}
	}
	idxs := make([]pluginapi.DatabaseIndexInfo, 270)
	for i := range idxs {
		idxs[i] = pluginapi.DatabaseIndexInfo{Name: fmt.Sprintf("idx_%03d", i), Columns: []string{"c_0000"}}
	}
	fks := make([]pluginapi.DatabaseForeignKeyInfo, 270)
	for i := range fks {
		fks[i] = pluginapi.DatabaseForeignKeyInfo{Name: fmt.Sprintf("fk_%03d", i), Columns: []string{"c_0000"}, RefTable: "t_ref", RefColumns: []string{"id"}}
	}
	bigDescMap := map[string]any{
		"data_source_id": "ds-sqlite-unix",
		"engine":         "sqlite",
		"found":          true,
		"details_loaded": true,
		"secret_token":   "should-be-dropped",
		"table": map[string]any{
			"schema":         "main",
			"name":           "t_huge",
			"kind":           "table",
			"comment":        longUTF8Comment,
			"details_loaded": true,
			"columns":        cols,
			"indexes":        idxs,
			"foreign_keys":   fks,
			"smuggled_sql":   "SELECT * FROM secrets",
		},
	}
	bigDescJSON, _ := json.Marshal(bigDescMap)
	invokeDatabaseFixtureRaw(t, app, provA, "set_describe", bigDescJSON)

	resDesc := invokeDatabaseFixtureCall(t, app, cons, pluginapi.MethodDatabaseDescribeTable, pluginapi.DescribeDatabaseTableRequest{
		DataSourceID: "ds-sqlite-unix",
		Table:        "t_huge",
	})
	if resDesc.Status != int(nativeext.StatusOK) {
		t.Fatalf("describeTable(huge) status = %d", resDesc.Status)
	}
	if strings.Contains(resDesc.Output, "should-be-dropped") || strings.Contains(resDesc.Output, "smuggled_sql") {
		t.Fatalf("describeTable schema firewall leaked smuggled JSON fields")
	}
	var descOut pluginapi.DescribeDatabaseTableResponse
	if err := json.Unmarshal([]byte(resDesc.Output), &descOut); err != nil {
		t.Fatal(err)
	}
	if descOut.Table == nil ||
		len(descOut.Table.Columns) != maxDatabaseTableColumns ||
		len(descOut.Table.Indexes) != maxDatabaseTableIndexes ||
		len(descOut.Table.ForeignKeys) != maxDatabaseTableForeignKeys {
		t.Fatalf("describeTable bounds not enforced: cols=%d idxs=%d fks=%d",
			len(descOut.Table.Columns), len(descOut.Table.Indexes), len(descOut.Table.ForeignKeys))
	}
	if len(descOut.Table.Comment) > maxDatabaseCommentBytes || !utf8.ValidString(descOut.Table.Comment) || len(descOut.Table.Comment) == 0 {
		t.Fatalf("table comment UTF-8 truncation failed: len=%d valid=%v", len(descOut.Table.Comment), utf8.ValidString(descOut.Table.Comment))
	}
	if len(descOut.Table.Columns[0].Comment) > maxDatabaseCommentBytes || !utf8.ValidString(descOut.Table.Columns[0].Comment) {
		t.Fatalf("column comment UTF-8 truncation failed: len=%d valid=%v", len(descOut.Table.Columns[0].Comment), utf8.ValidString(descOut.Table.Columns[0].Comment))
	}

	// 5. NUL byte & malformed argument rejection across all 6 methods -> NSGO_NATIVEEXT_ERR_INVALID_ARG.
	invalidCalls := []struct {
		name    string
		ext     *nativeext.Extension
		method  string
		payload string
	}{
		{"register missing callback", provB, pluginapi.MethodDatabaseRegisterSchemaProvider, `{"id":"prov.nocb"}`},
		{"register nul id", provB, pluginapi.MethodDatabaseRegisterSchemaProvider, `{"id":"bad\u0000id"}`},
		{"notify nul data_source_id", provA, pluginapi.MethodDatabaseNotifySchemaChanged, `{"provider_id":"prov.owned","kind":"schema_updated","data_source_id":"ds\u00001"}`},
		{"notify nul schema", provA, pluginapi.MethodDatabaseNotifySchemaChanged, `{"provider_id":"prov.owned","kind":"schema_updated","schema":"pub\u0000lic"}`},
		{"notify nul table", provA, pluginapi.MethodDatabaseNotifySchemaChanged, `{"provider_id":"prov.owned","kind":"schema_updated","table":"t\u00001"}`},
		{"listDataSources nul engine", cons, pluginapi.MethodDatabaseListDataSources, `{"engines":["postgres\u0000"]}`},
		{"listTables nul data_source_id", cons, pluginapi.MethodDatabaseListTables, `{"data_source_id":"ds\u00001"}`},
		{"listTables nul schema", cons, pluginapi.MethodDatabaseListTables, `{"schema":"pub\u0000lic"}`},
		{"describeTable empty table", cons, pluginapi.MethodDatabaseDescribeTable, `{"table":"   "}`},
		{"describeTable nul table", cons, pluginapi.MethodDatabaseDescribeTable, `{"table":"t\u0000user"}`},
		{"describeTable nul schema", cons, pluginapi.MethodDatabaseDescribeTable, `{"schema":"pub\u0000","table":"t_user"}`},
		{"describeTable nul ds", cons, pluginapi.MethodDatabaseDescribeTable, `{"data_source_id":"ds\u0000","table":"t_user"}`},
		{"subscribe missing callback", cons, pluginapi.MethodDatabaseSubscribeSchemaChanges, `{}`},
		{"listDataSources invalid json", cons, pluginapi.MethodDatabaseListDataSources, `{bad-json`},
	}
	for _, tc := range invalidCalls {
		r := invokeDatabaseFixtureCall(t, app, tc.ext, tc.method, tc.payload)
		if r.Status != int(nativeext.StatusInvalidArg) {
			t.Fatalf("%s: status = %d, want InvalidArg (%d)", tc.name, r.Status, nativeext.StatusInvalidArg)
		}
	}
	if r := invokeDatabaseFixtureRegisterProvider(t, app, provB, `{"id":"bad\u0000id"}`); r.Status != int(nativeext.StatusInvalidArg) {
		t.Fatalf("register_provider nul id status = %d, want InvalidArg", r.Status)
	}
	if r := invokeDatabaseFixtureRegisterProvider(t, app, provB, `{"id":"bad::id"}`); r.Status != int(nativeext.StatusInvalidArg) {
		t.Fatalf("register_provider delimiter id status = %d, want InvalidArg", r.Status)
	}
	if r := invokeDatabaseFixtureRegisterProvider(t, app, provB, `{"id":"ok.id","engines":["pg\u0000"]}`); r.Status != int(nativeext.StatusInvalidArg) {
		t.Fatalf("register_provider nul engine status = %d, want InvalidArg", r.Status)
	}
	if r := invokeDatabaseFixtureSubscribe(t, app, cons, `{"data_source_ids":["ds\u00001"]}`); r.Status != int(nativeext.StatusInvalidArg) {
		t.Fatalf("subscribe nul data_source_ids status = %d, want InvalidArg", r.Status)
	}
	if r := invokeDatabaseFixtureSubscribe(t, app, cons, `{"kinds":["schema\u0000updated"]}`); r.Status != int(nativeext.StatusInvalidArg) {
		t.Fatalf("subscribe nul kinds status = %d, want InvalidArg", r.Status)
	}
}

func TestWorkbenchPluginDatabaseV1ReentrancyAndPanicRecovery(t *testing.T) {
	if _, _, ok := nativeext.CurrentTarget(); !ok {
		t.Skip("desktop target required")
	}

	app, w, _ := startDatabaseV1TestWorkbench(t, true, true)
	prov := linkDatabaseV1FixturePlugin(t, app, w, "acme.db-reent-prov", "Reent Prov", "1.0.0")
	cons := linkDatabaseV1FixturePlugin(t, app, w, "acme.db-reent-cons", "Reent Cons", "1.0.0")

	dsPayload, _ := json.Marshal(pluginapi.DatabaseSchemaProviderResponse{
		DataSources: []pluginapi.DatabaseDataSourceInfo{
			{ID: "ds-1", Name: "PG", Engine: "postgres", IsSQL: true, Connected: true, IsActive: true},
		},
	})
	invokeDatabaseFixtureRaw(t, app, prov, "set_list_ds", dsPayload)
	if reg := invokeDatabaseFixtureRegisterProvider(t, app, prov, pluginapi.RegisterDatabaseSchemaProviderRequest{ID: "prov.reent"}); reg.Status != int(nativeext.StatusOK) {
		t.Fatalf("register failed: %+v", reg)
	}

	// 1. Real C ABI synchronous re-entrancy inside provider callback -> NSGO_NATIVEEXT_ERR_BUSY.
	invokeDatabaseFixtureRaw(t, app, prov, "set_reenter", []byte("1"))
	res := invokeDatabaseFixtureCall(t, app, cons, pluginapi.MethodDatabaseListDataSources, pluginapi.ListDatabaseDataSourcesRequest{})
	if res.Status != int(nativeext.StatusOK) {
		t.Fatalf("outer listDataSources failed: %+v", res)
	}
	stats := readDatabaseFixtureStats(t, app, prov)
	if stats.ReenterDSStatus != int(nativeext.StatusBusy) ||
		stats.ReenterTableStatus != int(nativeext.StatusBusy) ||
		stats.ReenterDescStatus != int(nativeext.StatusBusy) {
		t.Fatalf("re-entrant calls did not return BUSY (%d): ds=%d tables=%d desc=%d",
			nativeext.StatusBusy, stats.ReenterDSStatus, stats.ReenterTableStatus, stats.ReenterDescStatus)
	}

	// Disable re-entrancy and verify broker recovered cleanly (not stuck in BUSY).
	invokeDatabaseFixtureRaw(t, app, prov, "set_reenter", []byte("0"))
	resAfter := invokeDatabaseFixtureCall(t, app, cons, pluginapi.MethodDatabaseListDataSources, pluginapi.ListDatabaseDataSourcesRequest{})
	if resAfter.Status != int(nativeext.StatusOK) {
		t.Fatalf("listDataSources after re-entrancy failed: %+v", resAfter)
	}

	// 2. Panic recovery in provider dispatch & subscriber fan-out.
	var (
		subMu         sync.Mutex
		healthyEvents []pluginapi.DatabaseSchemaChangeEvent
		done          atomic.Bool
		panickedList  bool
		panickedDesc  bool
		inDispatchEnd bool
	)
	app.Post(func() {
		defer done.Store(true)
		db := w.plugins.database

		// Inject a panicking provider ahead of the healthy C provider.
		panicProv := &pluginDatabaseProvider{
			id:       "prov.panic",
			pluginID: "acme.panic-plugin",
			active:   true,
			gen:      999,
			testInvoke: func([]byte) ([]byte, error) {
				panic("simulated provider crash")
			},
		}
		db.providers[panicProv.id] = panicProv
		db.providerOrder = append([]string{panicProv.id}, db.providerOrder...)
		db.dsRoutes["ds-panic"] = pluginDatabaseDSRoute{providerID: panicProv.id, rawDSID: "ds-panic"}

		// Aggregating listDataSources must survive prov.panic and still return prov.reent's ds-1.
		sources := w.plugins.aggregateDatabaseDataSources(pluginapi.ListDatabaseDataSourcesRequest{}, nil)
		panickedList = len(sources) == 1 && sources[0].ID == "ds-1"

		// Direct invocation of panicking provider must recover panic as error and clear inProviderDispatch.
		_, err := w.plugins.invokeDatabaseProvider(panicProv, pluginapi.DatabaseSchemaProviderRequest{
			Op:           pluginapi.DatabaseProviderOpDescribeTable,
			DataSourceID: "ds-panic",
			Table:        "t_crash",
		})
		panickedDesc = err != nil && strings.Contains(err.Error(), "panicked")
		inDispatchEnd = db.inProviderDispatch

		// Inject one panicking subscriber and one healthy subscriber.
		db.nextSubID++
		panicSubID := db.nextSubID
		db.subs[panicSubID] = &pluginDatabaseSub{
			id:       panicSubID,
			pluginID: "acme.panic-sub",
			active:   true,
			testInvoke: func([]byte) ([]byte, error) {
				panic("simulated subscriber crash")
			},
		}
		db.nextSubID++
		goodSubID := db.nextSubID
		db.subs[goodSubID] = &pluginDatabaseSub{
			id:       goodSubID,
			pluginID: "acme.good-sub",
			active:   true,
			testInvoke: func(raw []byte) ([]byte, error) {
				var ev pluginapi.DatabaseSchemaChangeEvent
				if json.Unmarshal(raw, &ev) == nil {
					subMu.Lock()
					healthyEvents = append(healthyEvents, ev)
					subMu.Unlock()
				}
				return nil, nil
			},
		}

		w.plugins.enqueueDatabaseSchemaEvent(pluginapi.DatabaseSchemaChangeEvent{
			ProviderID:       "prov.reent",
			ProviderPluginID: "acme.db-reent-prov",
			Kind:             pluginapi.DatabaseEventSchemaUpdated,
			DataSourceID:     "ds-1",
			Revision:         55,
		})
	})
	app.WaitUntil(uiWait, done.Load)

	if !panickedList {
		t.Fatal("aggregateDatabaseDataSources did not isolate panicking provider from healthy provider")
	}
	if !panickedDesc {
		t.Fatal("invokeDatabaseProvider did not recover panic into error")
	}
	if inDispatchEnd {
		t.Fatal("inProviderDispatch remained true after provider panic")
	}

	app.WaitUntil(uiWait, func() bool {
		subMu.Lock()
		defer subMu.Unlock()
		return len(healthyEvents) == 1
	})
	subMu.Lock()
	ev := healthyEvents[0]
	subMu.Unlock()
	if ev.Kind != pluginapi.DatabaseEventSchemaUpdated || ev.Revision != 55 {
		t.Fatalf("healthy subscriber did not receive event after panicking subscriber: %+v", ev)
	}
}

func TestWorkbenchPluginDatabaseV1DefaultSQLFallback(t *testing.T) {
	if _, _, ok := nativeext.CurrentTarget(); !ok {
		t.Skip("desktop target required")
	}

	app, w, _ := startDatabaseV1TestWorkbench(t, true, true)
	prov := linkDatabaseV1FixturePlugin(t, app, w, "acme.db-fb-prov", "FB Prov", "1.0.0")
	cons := linkDatabaseV1FixturePlugin(t, app, w, "acme.db-fb-cons", "FB Cons", "1.0.0")

	if reg := invokeDatabaseFixtureRegisterProvider(t, app, prov, pluginapi.RegisterDatabaseSchemaProviderRequest{ID: "prov.fb"}); reg.Status != int(nativeext.StatusOK) {
		t.Fatalf("register failed: %+v", reg)
	}

	// Active disconnected SQL + active connected Redis + inactive connected SQL -> must pick inactive connected SQL!
	dsPayload, _ := json.Marshal(pluginapi.DatabaseSchemaProviderResponse{
		DataSources: []pluginapi.DatabaseDataSourceInfo{
			{ID: "ds-pg-off", Name: "PG Offline", Engine: "postgres", IsSQL: true, Connected: false, IsActive: true},
			{ID: "ds-redis-on", Name: "Redis", Engine: "redis", IsSQL: false, Connected: true, IsActive: true},
			{ID: "ds-mysql-on", Name: "MySQL Live", Engine: "mysql", IsSQL: true, Connected: true, IsActive: false},
		},
	})
	invokeDatabaseFixtureRaw(t, app, prov, "set_list_ds", dsPayload)
	tablesPayload, _ := json.Marshal(pluginapi.DatabaseSchemaProviderResponse{
		DataSourceID: "ds-mysql-on",
		Engine:       "mysql",
		Tables:       []pluginapi.DatabaseTableSummary{{Name: "t_live", Kind: pluginapi.DatabaseTableKindTable}},
	})
	invokeDatabaseFixtureRaw(t, app, prov, "set_list_tables", tablesPayload)

	res := invokeDatabaseFixtureCall(t, app, cons, pluginapi.MethodDatabaseListTables, pluginapi.ListDatabaseTablesRequest{})
	if res.Status != int(nativeext.StatusOK) {
		t.Fatalf("listTables(fallback) status = %d", res.Status)
	}
	var out pluginapi.ListDatabaseTablesResponse
	if err := json.Unmarshal([]byte(res.Output), &out); err != nil {
		t.Fatal(err)
	}
	if !out.Available || out.DataSourceID != "ds-mysql-on" || len(out.Tables) != 1 || out.Tables[0].Name != "t_live" {
		t.Fatalf("fallback SQL routing failed: %+v", out)
	}
}
