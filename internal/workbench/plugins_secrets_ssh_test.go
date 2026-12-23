package workbench

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nativeext"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"golang.org/x/crypto/ssh"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	"github.com/nativeidea-dev/nativeidea/internal/plugins"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type secretsSSHCallEnvelope struct {
	Service string `json:"service"`
	Method  string `json:"method"`
	Payload string `json:"payload"`
}

type secretsSSHCallResult struct {
	Status int    `json:"status"`
	Handle uint64 `json:"handle"`
	Output string `json:"output"`
}

// compileSecretsSSHFixturePlugin compiles a real nativeext v1 C shared library
// that forwards arbitrary host service invocations (returning raw ABI status,
// out_handle, and output payload) and also supports invoking a host service
// from a background OS thread on Unix to verify ThreadSafe: true behavior.
func compileSecretsSSHFixturePlugin(t *testing.T, id, name, version string) (string, string, nativeext.ModuleFormat, string) {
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
		t.Skip("no C compiler available for secrets/ssh fixture plugin")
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
#ifndef _WIN32
#include <pthread.h>
#endif

static nsgo_nativeext_host_v1 g_host;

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

/* Minimal JSON string extractor for {"service":"...","method":"...","payload":"..."}
   where input is passed directly as NUL-delimited fields: service\nmethod\npayload. */
static void split_request(const char *in, size_t len, const char **svc, size_t *svc_len,
	const char **method, size_t *method_len, const char **payload, size_t *payload_len) {
	*svc = in;
	*svc_len = 0;
	*method = "";
	*method_len = 0;
	*payload = "";
	*payload_len = 0;
	const char *p1 = (const char *)memchr(in, '\n', len);
	if (!p1) {
		*svc_len = len;
		return;
	}
	*svc_len = (size_t)(p1 - in);
	size_t rem1 = len - (*svc_len) - 1;
	const char *start2 = p1 + 1;
	const char *p2 = (const char *)memchr(start2, '\n', rem1);
	if (!p2) {
		*method = start2;
		*method_len = rem1;
		return;
	}
	*method = start2;
	*method_len = (size_t)(p2 - start2);
	*payload = p2 + 1;
	*payload_len = rem1 - (*method_len) - 1;
}

typedef struct {
	const char *svc;
	size_t svc_len;
	const char *method;
	size_t method_len;
	const char *payload;
	size_t payload_len;
	nsgo_nativeext_status_t status;
	uint64_t handle;
	char out_buf[16384];
	size_t out_len;
} bg_call_args_t;

static void execute_call(bg_call_args_t *a) {
	nsgo_nativeext_buffer_v1 obuf;
	memset(&obuf, 0, sizeof(obuf));
	obuf.ptr = (uint8_t *)a->out_buf;
	obuf.cap = (uint64_t)(sizeof(a->out_buf) - 1);

	nsgo_nativeext_invoke_v1 req;
	memset(&req, 0, sizeof(req));
	req.struct_size = (uint32_t)sizeof(req);
	req.service.ptr = (const uint8_t *)a->svc;
	req.service.len = (uint64_t)a->svc_len;
	req.method.ptr = (const uint8_t *)a->method;
	req.method.len = (uint64_t)a->method_len;
	req.payload.ptr = (const uint8_t *)a->payload;
	req.payload.len = (uint64_t)a->payload_len;
	req.output = &obuf;

	a->status = g_host.invoke_host(g_host.host_handle, &req);
	a->handle = (uint64_t)req.out_handle;
	a->out_len = (size_t)obuf.len;
	if (a->out_len >= sizeof(a->out_buf)) a->out_len = sizeof(a->out_buf) - 1;
	a->out_buf[a->out_len] = '\0';
}

#ifndef _WIN32
static void *bg_thread_main(void *arg) {
	execute_call((bg_call_args_t *)arg);
	return NULL;
}

typedef struct {
	pthread_t tid;
	char *buf;
	bg_call_args_t args;
	int active;
} async_bg_slot_t;

static async_bg_slot_t g_async_slot;
#endif

static size_t json_escape(char *dst, size_t cap, const char *src, size_t n) {
	size_t pos = 0;
	for (size_t i = 0; i < n && pos + 6 < cap; i++) {
		unsigned char c = (unsigned char)src[i];
		if (c == '"' || c == '\\') {
			dst[pos++] = '\\';
			dst[pos++] = (char)c;
		} else if (c == '\n') {
			dst[pos++] = '\\';
			dst[pos++] = 'n';
		} else if (c == '\r') {
			dst[pos++] = '\\';
			dst[pos++] = 'r';
		} else if (c == '\t') {
			dst[pos++] = '\\';
			dst[pos++] = 't';
		} else if (c < 0x20) {
			pos += (size_t)snprintf(dst + pos, cap - pos, "\\u%04x", c);
		} else {
			dst[pos++] = (char)c;
		}
	}
	dst[pos] = '\0';
	return pos;
}

static nsgo_nativeext_status_t p_init(
	const nsgo_nativeext_host_v1 *host,
	const nsgo_nativeext_bytes_v1 *cfg,
	nsgo_nativeext_handle_t *out
) {
	(void)cfg;
	g_host = *host;
	*out = 1;
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t p_invoke(
	nsgo_nativeext_handle_t inst,
	const nsgo_nativeext_bytes_v1 *method,
	const nsgo_nativeext_bytes_v1 *in,
	nsgo_nativeext_buffer_v1 *out
) {
	(void)inst;
	if (!method || !method->ptr) return NSGO_NATIVEEXT_ERR_INVALID_ARG;
#ifndef _WIN32
	if (method->len == 13 && memcmp(method->ptr, "call_bg_start", 13) == 0) {
		if (g_async_slot.active) return NSGO_NATIVEEXT_ERR_BUSY;
		memset(&g_async_slot, 0, sizeof(g_async_slot));
		size_t in_len = in ? (size_t)in->len : 0;
		g_async_slot.buf = (char *)malloc(in_len + 1);
		if (!g_async_slot.buf) return NSGO_NATIVEEXT_ERR_INTERNAL;
		if (in_len > 0 && in && in->ptr) memcpy(g_async_slot.buf, in->ptr, in_len);
		g_async_slot.buf[in_len] = '\0';
		split_request(g_async_slot.buf, in_len,
			&g_async_slot.args.svc, &g_async_slot.args.svc_len,
			&g_async_slot.args.method, &g_async_slot.args.method_len,
			&g_async_slot.args.payload, &g_async_slot.args.payload_len);
		if (pthread_create(&g_async_slot.tid, NULL, bg_thread_main, &g_async_slot.args) != 0) {
			free(g_async_slot.buf);
			g_async_slot.buf = NULL;
			return NSGO_NATIVEEXT_ERR_INTERNAL;
		}
		g_async_slot.active = 1;
		return write_resp(out, "{}", 2);
	}
	if (method->len == 12 && memcmp(method->ptr, "call_bg_wait", 12) == 0) {
		if (!g_async_slot.active) return NSGO_NATIVEEXT_ERR_INVALID_STATE;
		pthread_join(g_async_slot.tid, NULL);
		g_async_slot.active = 0;
		char escaped[32768];
		json_escape(escaped, sizeof(escaped), g_async_slot.args.out_buf, g_async_slot.args.out_len);
		char resp[34000];
		int n = snprintf(resp, sizeof(resp), "{\"status\":%d,\"handle\":%llu,\"output\":\"%s\"}",
			(int)g_async_slot.args.status, (unsigned long long)g_async_slot.args.handle, escaped);
		free(g_async_slot.buf);
		g_async_slot.buf = NULL;
		if (n < 0) return NSGO_NATIVEEXT_ERR_INTERNAL;
		return write_resp(out, resp, (size_t)n);
	}
#endif
	int run_bg = (method->len == 7 && memcmp(method->ptr, "call_bg", 7) == 0);
	int run_fg = (method->len == 4 && memcmp(method->ptr, "call", 4) == 0);
	if (!run_fg && !run_bg) return NSGO_NATIVEEXT_ERR_NOT_FOUND;

	const char *in_ptr = (in && in->ptr) ? (const char *)in->ptr : "";
	size_t in_len = in ? (size_t)in->len : 0;

	bg_call_args_t *args = (bg_call_args_t *)calloc(1, sizeof(bg_call_args_t));
	if (!args) return NSGO_NATIVEEXT_ERR_INTERNAL;
	split_request(in_ptr, in_len, &args->svc, &args->svc_len,
		&args->method, &args->method_len, &args->payload, &args->payload_len);

#ifndef _WIN32
	if (run_bg) {
		pthread_t tid;
		if (pthread_create(&tid, NULL, bg_thread_main, args) != 0) {
			free(args);
			return NSGO_NATIVEEXT_ERR_INTERNAL;
		}
		pthread_join(tid, NULL);
	} else {
		execute_call(args);
	}
#else
	execute_call(args);
#endif

	char escaped[32768];
	json_escape(escaped, sizeof(escaped), args->out_buf, args->out_len);
	char resp[34000];
	int n = snprintf(resp, sizeof(resp), "{\"status\":%d,\"handle\":%llu,\"output\":\"%s\"}",
		(int)args->status, (unsigned long long)args->handle, escaped);
	free(args);
	if (n < 0) return NSGO_NATIVEEXT_ERR_INTERNAL;
	return write_resp(out, resp, (size_t)n);
}

static nsgo_nativeext_status_t p_destroy(nsgo_nativeext_handle_t inst) {
	(void)inst;
#ifndef _WIN32
	if (g_async_slot.active) {
		pthread_join(g_async_slot.tid, NULL);
		g_async_slot.active = 0;
		free(g_async_slot.buf);
		g_async_slot.buf = NULL;
	}
#endif
	return NSGO_NATIVEEXT_OK;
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
	out->required_capabilities = NSGO_NATIVEEXT_CAP_HOST_SERVICE;
	out->id = sb("` + id + `");
	out->name = sb("` + name + `");
	out->version = sb("` + version + `");
	out->initialize = p_init;
	out->destroy = p_destroy;
	out->invoke = p_invoke;
	return NSGO_NATIVEEXT_OK;
}
`
	srcPath := filepath.Join(dir, "secrets_ssh_fixture.c")
	if err := os.WriteFile(srcPath, []byte(cSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	ext := ".so"
	if runtime.GOOS == "darwin" {
		ext = ".dylib"
	} else if runtime.GOOS == "windows" {
		ext = ".dll"
	}
	outPath := filepath.Join(dir, "libsecretsssh"+ext)
	args := []string{"-shared", "-O2", "-I", dir, srcPath, "-o", outPath}
	if runtime.GOOS != "windows" {
		args = append([]string{"-fPIC", "-pthread"}, args...)
	}
	if out, err := exec.Command(cc, args...).CombinedOutput(); err != nil {
		t.Fatalf("compile secrets/ssh fixture failed: %v\n%s", err, out)
	}
	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return outPath, target, format, hex.EncodeToString(sum[:])
}

func linkSecretsSSHFixturePlugin(
	t *testing.T,
	app *nsgotest.App,
	w *workbench,
	id, name, version string,
	perms []string,
) *nativeext.Extension {
	t.Helper()
	binSrc, target, format, sha := compileSecretsSSHFixturePlugin(t, id, name, version)
	pluginDir := filepath.Join(t.TempDir(), id)
	if err := os.MkdirAll(pluginDir, 0o755); err != nil {
		t.Fatal(err)
	}
	binName := filepath.Base(binSrc)
	raw, err := os.ReadFile(binSrc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, binName), raw, 0o755); err != nil {
		t.Fatal(err)
	}
	pub, _, _ := strings.Cut(id, ".")
	var permLines strings.Builder
	if len(perms) > 0 {
		permLines.WriteString("permissions:\n")
		for _, p := range perms {
			permLines.WriteString("  - ")
			permLines.WriteString(p)
			permLines.WriteByte('\n')
		}
	}
	pluginYAML := fmt.Sprintf(`schema_version: 1
id: %s
name: %s
publisher: %s
version: %s
activation_events:
  - onStartup
%s`, id, name, pub, version, permLines.String())
	extYAML := fmt.Sprintf(`schema_version: 1
id: %s
name: %s
version: %s
abi:
  major: 1
  minor: 0
capabilities:
  required:
    - host_service
targets:
  %s:
    path: %s
    format: %s
    sha256: %s
`, id, name, version, target, binName, format, sha)
	if err := os.WriteFile(filepath.Join(pluginDir, plugins.PluginManifestFileName), []byte(pluginYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, plugins.NativeExtManifestFileName), []byte(extYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	var (
		ext     *nativeext.Extension
		linkErr error
		done    atomic.Bool
	)
	app.Post(func() {
		defer done.Store(true)
		_, linkErr = w.plugins.manager.LinkDir(context.Background(), pluginDir)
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

func invokePluginHostService(
	t *testing.T,
	app *nsgotest.App,
	ext *nativeext.Extension,
	service, method string,
	payload any,
	bgThread bool,
) secretsSSHCallResult {
	t.Helper()
	var payloadJSON string
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		payloadJSON = string(b)
	}
	wire := []byte(service + "\n" + method + "\n" + payloadJSON)
	invokeMethod := "call"
	if bgThread {
		invokeMethod = "call_bg"
	}
	var (
		raw  []byte
		err  error
		done atomic.Bool
	)
	app.Post(func() {
		defer done.Store(true)
		raw, err = ext.Invoke(invokeMethod, wire)
	})
	app.WaitUntil(uiWait, done.Load)
	if err != nil {
		t.Fatalf("ext.Invoke(%s -> %s.%s): %v", invokeMethod, service, method, err)
	}
	var res secretsSSHCallResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("unmarshal call result %q: %v", string(raw), err)
	}
	return res
}

func TestWorkbenchPluginSecretsServicePermissionsAndIsolation(t *testing.T) {
	if _, _, ok := nativeext.CurrentTarget(); !ok {
		t.Skip("desktop target required")
	}
	pluginRoot := t.TempDir()
	t.Cleanup(func() { _ = plugins.RemoveReadOnlyTree(pluginRoot) })

	const ideSecretAccount = "ssh-configuration:ssh-1:password"
	const ideSecretValue = "ide-master-secret"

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
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 760),
		nsgotest.Secrets(map[string]string{ideSecretAccount: ideSecretValue}))

	extA := linkSecretsSSHFixturePlugin(t, app, w, "acme.secrets-a", "Secrets A", "1.0.0", []string{"host_service", plugins.PermissionSecrets})
	extB := linkSecretsSSHFixturePlugin(t, app, w, "acme.secrets-b", "Secrets B", "1.0.0", []string{"host_service", plugins.PermissionSecrets})
	extDenied := linkSecretsSSHFixturePlugin(t, app, w, "acme.secrets-denied", "Secrets Denied", "1.0.0", []string{"host_service"})

	// 1. Plugin without "secrets" permission gets Available: false (not an error)
	// and is denied on get/set/delete.
	res := invokePluginHostService(t, app, extDenied, pluginapi.ServiceSecrets, pluginapi.MethodSecretsAvailable, nil, true)
	if res.Status != int(nativeext.StatusOK) {
		t.Fatalf("denied plugin secrets.available status = %d, want OK", res.Status)
	}
	var avail pluginapi.SecretsAvailableResponse
	if err := json.Unmarshal([]byte(res.Output), &avail); err != nil {
		t.Fatalf("unmarshal available: %v", err)
	}
	if avail.Available {
		t.Fatal("denied plugin saw secrets available = true, want false")
	}

	for _, call := range []struct {
		method  string
		payload any
	}{
		{pluginapi.MethodSecretsGet, pluginapi.SecretsGetRequest{Key: "token"}},
		{pluginapi.MethodSecretsSet, pluginapi.SecretsSetRequest{Key: "token", Value: "v"}},
		{pluginapi.MethodSecretsDelete, pluginapi.SecretsDeleteRequest{Key: "token"}},
	} {
		r := invokePluginHostService(t, app, extDenied, pluginapi.ServiceSecrets, call.method, call.payload, true)
		if r.Status != int(nativeext.StatusCapability) {
			t.Fatalf("denied plugin secrets.%s status = %d, want StatusCapability (%d)",
				call.method, r.Status, nativeext.StatusCapability)
		}
	}

	// 2. Authorized plugin sees Available: true (verified from background thread!).
	res = invokePluginHostService(t, app, extA, pluginapi.ServiceSecrets, pluginapi.MethodSecretsAvailable, nil, true)
	if res.Status != int(nativeext.StatusOK) {
		t.Fatalf("plugin A secrets.available status = %d, want OK", res.Status)
	}
	if err := json.Unmarshal([]byte(res.Output), &avail); err != nil || !avail.Available {
		t.Fatalf("plugin A secrets.available = %+v (err=%v), want Available=true", avail, err)
	}

	// 3. Found: false vs empty string value.
	res = invokePluginHostService(t, app, extA, pluginapi.ServiceSecrets, pluginapi.MethodSecretsGet, pluginapi.SecretsGetRequest{Key: "missing"}, true)
	if res.Status != int(nativeext.StatusOK) {
		t.Fatalf("plugin A get missing status = %d, want OK", res.Status)
	}
	var got pluginapi.SecretsGetResponse
	if err := json.Unmarshal([]byte(res.Output), &got); err != nil {
		t.Fatalf("unmarshal get missing: %v", err)
	}
	if got.Found || got.Value != "" {
		t.Fatalf("get missing = %+v, want Found=false Value=''", got)
	}

	res = invokePluginHostService(t, app, extA, pluginapi.ServiceSecrets, pluginapi.MethodSecretsSet, pluginapi.SecretsSetRequest{Key: "empty", Value: ""}, true)
	if res.Status != int(nativeext.StatusOK) {
		t.Fatalf("plugin A set empty status = %d, want OK", res.Status)
	}
	res = invokePluginHostService(t, app, extA, pluginapi.ServiceSecrets, pluginapi.MethodSecretsGet, pluginapi.SecretsGetRequest{Key: "empty"}, true)
	if res.Status != int(nativeext.StatusOK) {
		t.Fatalf("plugin A get empty status = %d, want OK", res.Status)
	}
	got = pluginapi.SecretsGetResponse{}
	if err := json.Unmarshal([]byte(res.Output), &got); err != nil {
		t.Fatalf("unmarshal get empty: %v", err)
	}
	if !got.Found || got.Value != "" {
		t.Fatalf("get empty = %+v, want Found=true Value=''", got)
	}

	// 4. Cross-plugin namespace isolation + IDE secret isolation.
	if r := invokePluginHostService(t, app, extA, pluginapi.ServiceSecrets, pluginapi.MethodSecretsSet, pluginapi.SecretsSetRequest{Key: "db-pass", Value: "alpha-secret"}, true); r.Status != int(nativeext.StatusOK) {
		t.Fatalf("plugin A set db-pass status = %d", r.Status)
	}
	if r := invokePluginHostService(t, app, extB, pluginapi.ServiceSecrets, pluginapi.MethodSecretsSet, pluginapi.SecretsSetRequest{Key: "db-pass", Value: "beta-secret"}, true); r.Status != int(nativeext.StatusOK) {
		t.Fatalf("plugin B set db-pass status = %d", r.Status)
	}

	readVal := func(ext *nativeext.Extension, key string) pluginapi.SecretsGetResponse {
		t.Helper()
		r := invokePluginHostService(t, app, ext, pluginapi.ServiceSecrets, pluginapi.MethodSecretsGet, pluginapi.SecretsGetRequest{Key: key}, true)
		if r.Status != int(nativeext.StatusOK) {
			t.Fatalf("secrets.get(%q) status = %d, want OK", key, r.Status)
		}
		var out pluginapi.SecretsGetResponse
		if err := json.Unmarshal([]byte(r.Output), &out); err != nil {
			t.Fatalf("unmarshal get(%q): %v", key, err)
		}
		return out
	}

	if gotA := readVal(extA, "db-pass"); !gotA.Found || gotA.Value != "alpha-secret" {
		t.Fatalf("plugin A db-pass = %+v, want alpha-secret", gotA)
	}
	if gotB := readVal(extB, "db-pass"); !gotB.Found || gotB.Value != "beta-secret" {
		t.Fatalf("plugin B db-pass = %+v, want beta-secret", gotB)
	}
	// Verify raw store uses strict "plugin:<extensionID>:<key>" prefix.
	store := w.plugins.secretsSSH.secretsStore()
	if v, ok, err := store.Get("plugin:acme.secrets-a:db-pass"); err != nil || !ok || v != "alpha-secret" {
		t.Fatalf("raw store plugin:acme.secrets-a:db-pass = (%q, %v, %v)", v, ok, err)
	}
	if v, ok, err := store.Get("plugin:acme.secrets-b:db-pass"); err != nil || !ok || v != "beta-secret" {
		t.Fatalf("raw store plugin:acme.secrets-b:db-pass = (%q, %v, %v)", v, ok, err)
	}
	// Plugin A cannot read or delete IDE's own secret.
	if gotIDE := readVal(extA, ideSecretAccount); gotIDE.Found {
		t.Fatalf("plugin A read IDE secret: %+v", gotIDE)
	}
	if r := invokePluginHostService(t, app, extA, pluginapi.ServiceSecrets, pluginapi.MethodSecretsDelete, pluginapi.SecretsDeleteRequest{Key: ideSecretAccount}, true); r.Status != int(nativeext.StatusOK) {
		t.Fatalf("plugin A delete unrelated account status = %d", r.Status)
	}
	if v, ok, err := store.Get(ideSecretAccount); err != nil || !ok || v != ideSecretValue {
		t.Fatalf("IDE secret was affected by plugin A: (%q, %v, %v)", v, ok, err)
	}

	// Plugin A deleting "db-pass" does not affect Plugin B's "db-pass".
	if r := invokePluginHostService(t, app, extA, pluginapi.ServiceSecrets, pluginapi.MethodSecretsDelete, pluginapi.SecretsDeleteRequest{Key: "db-pass"}, true); r.Status != int(nativeext.StatusOK) {
		t.Fatalf("plugin A delete db-pass status = %d", r.Status)
	}
	if gotA := readVal(extA, "db-pass"); gotA.Found {
		t.Fatalf("plugin A db-pass still found after delete: %+v", gotA)
	}
	if gotB := readVal(extB, "db-pass"); !gotB.Found || gotB.Value != "beta-secret" {
		t.Fatalf("plugin B db-pass affected by plugin A delete: %+v", gotB)
	}

	// 5. Key validation rejects empty, oversized, and control characters;
	// value validation enforces maxPluginSecretValueLen (2048 bytes).
	for _, badKey := range []string{"", "bad\x00key", "bad\nkey", "bad\tkey", strings.Repeat("k", maxPluginSecretKeyLen+1)} {
		r := invokePluginHostService(t, app, extA, pluginapi.ServiceSecrets, pluginapi.MethodSecretsSet, pluginapi.SecretsSetRequest{Key: badKey, Value: "v"}, true)
		if r.Status != int(nativeext.StatusInvalidArg) {
			t.Fatalf("set bad key %q status = %d, want StatusInvalidArg (%d)", badKey, r.Status, nativeext.StatusInvalidArg)
		}
	}
	maxVal := strings.Repeat("x", maxPluginSecretValueLen)
	if r := invokePluginHostService(t, app, extA, pluginapi.ServiceSecrets, pluginapi.MethodSecretsSet, pluginapi.SecretsSetRequest{Key: "bounded", Value: maxVal}, true); r.Status != int(nativeext.StatusOK) {
		t.Fatalf("set max-length (%dB) secret status = %d, want OK", maxPluginSecretValueLen, r.Status)
	}
	if gotMax := readVal(extA, "bounded"); !gotMax.Found || gotMax.Value != maxVal {
		t.Fatalf("read max-length secret len=%d found=%v, want len=%d", len(gotMax.Value), gotMax.Found, len(maxVal))
	}
	tooLongVal := strings.Repeat("y", maxPluginSecretValueLen+1)
	if r := invokePluginHostService(t, app, extA, pluginapi.ServiceSecrets, pluginapi.MethodSecretsSet, pluginapi.SecretsSetRequest{Key: "bounded", Value: tooLongVal}, true); r.Status != int(nativeext.StatusInvalidArg) {
		t.Fatalf("set oversized (%dB) secret status = %d, want StatusInvalidArg (%d)", len(tooLongVal), r.Status, nativeext.StatusInvalidArg)
	}
	// Existing value must remain untouched after rejected oversized write.
	if gotMax := readVal(extA, "bounded"); !gotMax.Found || gotMax.Value != maxVal {
		t.Fatalf("existing secret altered after oversized write: found=%v len=%d", gotMax.Found, len(gotMax.Value))
	}
	// Canonical lowercased extension ID isolation check.
	if acct, err := pluginSecretAccount("Acme.Secrets-A", "k"); err != nil || acct != "plugin:acme.secrets-a:k" {
		t.Fatalf("pluginSecretAccount canonical = (%q, %v), want plugin:acme.secrets-a:k", acct, err)
	}

	// 6. Unavailable secret store reports Available: false and errors on get/set/delete.
	w.plugins.secretsSSH.setSecretsStore(core.Secrets{})
	res = invokePluginHostService(t, app, extA, pluginapi.ServiceSecrets, pluginapi.MethodSecretsAvailable, nil, true)
	if res.Status != int(nativeext.StatusOK) {
		t.Fatalf("unavailable store secrets.available status = %d, want OK", res.Status)
	}
	if err := json.Unmarshal([]byte(res.Output), &avail); err != nil || avail.Available {
		t.Fatalf("unavailable store secrets.available = %+v (err=%v), want Available=false", avail, err)
	}
	if r := invokePluginHostService(t, app, extA, pluginapi.ServiceSecrets, pluginapi.MethodSecretsGet, pluginapi.SecretsGetRequest{Key: "k"}, true); r.Status != int(nativeext.StatusUnsupported) {
		t.Fatalf("unavailable store secrets.get status = %d, want StatusUnsupported (%d)", r.Status, nativeext.StatusUnsupported)
	}
}

func startPluginSSHForwardTestServer(t *testing.T, expectedUser, expectedPass string) (host string, port int) {
	t.Helper()
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(privateKey)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var (
		mu    sync.Mutex
		conns = make(map[net.Conn]struct{})
		wg    sync.WaitGroup
	)
	t.Cleanup(func() {
		_ = listener.Close()
		mu.Lock()
		for c := range conns {
			_ = c.Close()
		}
		mu.Unlock()
		wg.Wait()
	})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			network, err := listener.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns[network] = struct{}{}
			mu.Unlock()
			wg.Add(1)
			go func(netConn net.Conn) {
				defer wg.Done()
				defer func() {
					mu.Lock()
					delete(conns, netConn)
					mu.Unlock()
					_ = netConn.Close()
				}()
				cfg := &ssh.ServerConfig{
					PasswordCallback: func(meta ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
						if meta.User() != expectedUser || string(password) != expectedPass {
							return nil, errors.New("authentication failed")
						}
						return nil, nil
					},
				}
				cfg.AddHostKey(signer)
				srvConn, channels, requests, err := ssh.NewServerConn(netConn, cfg)
				if err != nil {
					return
				}
				defer srvConn.Close()
				go ssh.DiscardRequests(requests)
				for incoming := range channels {
					if incoming.ChannelType() != "direct-tcpip" {
						_ = incoming.Reject(ssh.UnknownChannelType, "direct-tcpip only")
						continue
					}
					var req struct {
						Host       string
						Port       uint32
						OriginHost string
						OriginPort uint32
					}
					if err := ssh.Unmarshal(incoming.ExtraData(), &req); err != nil {
						_ = incoming.Reject(ssh.Prohibited, "invalid direct-tcpip payload")
						continue
					}
					ch, chReqs, err := incoming.Accept()
					if err != nil {
						continue
					}
					go ssh.DiscardRequests(chReqs)
					target, err := net.DialTimeout("tcp", net.JoinHostPort(req.Host, strconv.Itoa(int(req.Port))), 3*time.Second)
					if err != nil {
						_ = ch.Close()
						continue
					}
					wg.Add(1)
					go func(c ssh.Channel, dst net.Conn) {
						defer wg.Done()
						done := make(chan struct{})
						go func() {
							defer close(done)
							_, _ = io.Copy(dst, c)
							if hc, ok := dst.(interface{ CloseWrite() error }); ok {
								_ = hc.CloseWrite()
							}
						}()
						_, _ = io.Copy(c, dst)
						_ = c.CloseWrite()
						<-done
						_ = c.Close()
						_ = dst.Close()
					}(ch, target)
				}
			}(network)
		}
	}()
	addr := listener.Addr().(*net.TCPAddr)
	return addr.IP.String(), addr.Port
}

func startLocalTCPEchoServer(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var (
		mu    sync.Mutex
		conns = make(map[net.Conn]struct{})
		wg    sync.WaitGroup
	)
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		for c := range conns {
			_ = c.Close()
		}
		mu.Unlock()
		wg.Wait()
	})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns[c] = struct{}{}
			mu.Unlock()
			wg.Add(1)
			go func(conn net.Conn) {
				defer wg.Done()
				defer func() {
					mu.Lock()
					delete(conns, conn)
					mu.Unlock()
					_ = conn.Close()
				}()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func verifyEchoThroughAddr(t *testing.T, addr, message string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		t.Fatalf("dial %s: %v", addr, err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(conn, message); err != nil {
		t.Fatalf("write to %s: %v", addr, err)
	}
	buf := make([]byte, len(message))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("read from %s: %v", addr, err)
	}
	if string(buf) != message {
		t.Fatalf("echo from %s = %q, want %q", addr, string(buf), message)
	}
}

func TestWorkbenchPluginSSHServicePermissionsProfilesTunnelAndCleanup(t *testing.T) {
	if _, _, ok := nativeext.CurrentTarget(); !ok {
		t.Skip("desktop target required")
	}
	t.Setenv("HOME", t.TempDir())

	const sshUser = "tunneldev"
	const sshPassword = "top-secret-ssh-password"
	const secretKeyPath = "/private/keys/never-leak-id_ed25519"

	echoPort := startLocalTCPEchoServer(t)
	sshHost, sshPort := startPluginSSHForwardTestServer(t, sshUser, sshPassword)

	pwProfile := workspace.SSHConfiguration{
		ID:         "ssh-bastion-pw",
		Name:       "Prod Bastion",
		Host:       sshHost,
		Port:       sshPort,
		User:       sshUser,
		Auth:       workspace.SSHAuthenticationPassword,
		SaveSecret: true,
	}
	keyProfile := workspace.SSHConfiguration{
		ID:         "ssh-bastion-key",
		Name:       "Key Bastion",
		Host:       "keys.example.internal",
		Port:       2222,
		User:       "ops",
		Auth:       workspace.SSHAuthenticationKeyPair,
		KeyFile:    secretKeyPath,
		SaveSecret: true,
	}
	agentProfile := workspace.SSHConfiguration{
		ID:   "ssh-bastion-agent",
		Name: "OpenSSH Alias",
		Host: "dev-alias",
		User: "alice",
		Auth: workspace.SSHAuthenticationOpenSSH,
	}

	// Pre-trust the local test SSH server host key into isolated HOME/.ssh/known_hosts.
	{
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, err := workspace.SSHTestConnection(ctx, pwProfile, sshPassword)
		var hostErr *workspace.SSHConnectionError
		if !errors.As(err, &hostErr) || !hostErr.Trustable {
			cancel()
			t.Fatalf("expected trustable unknown host key error, got: %v", err)
		}
		if _, err := workspace.SSHTrustHostAndRetry(ctx, pwProfile, sshPassword, hostErr.Fingerprint); err != nil {
			cancel()
			t.Fatalf("SSHTrustHostAndRetry: %v", err)
		}
		cancel()
	}

	pluginRoot := t.TempDir()
	t.Cleanup(func() { _ = plugins.RemoveReadOnlyTree(pluginRoot) })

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
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 760),
		nsgotest.Secrets(map[string]string{
			sshSecretAccount(pwProfile.ID, pwProfile.Auth):   sshPassword,
			sshSecretAccount(keyProfile.ID, keyProfile.Auth): "super-secret-passphrase",
		}))

	// Configure IDE SSH profiles on engine goroutine and wait for effect snapshot sync.
	app.Post(func() {
		if err := w.sshConfigurations.Set([]workspace.SSHConfiguration{pwProfile, keyProfile, agentProfile}); err != nil {
			t.Error(err)
		}
	})
	app.WaitUntil(uiWait, func() bool {
		return len(w.plugins.secretsSSH.snapshotProfiles()) == 3
	})

	extA := linkSecretsSSHFixturePlugin(t, app, w, "acme.ssh-a", "SSH A", "1.0.0", []string{"host_service", plugins.PermissionSSHTunnel})
	extB := linkSecretsSSHFixturePlugin(t, app, w, "acme.ssh-b", "SSH B", "1.0.0", []string{"host_service", plugins.PermissionSSHTunnel})
	extDenied := linkSecretsSSHFixturePlugin(t, app, w, "acme.ssh-denied", "SSH Denied", "1.0.0", []string{"host_service"})

	// 1. Permission enforcement: plugin without ssh_tunnel is denied on listProfiles and openTunnel.
	if r := invokePluginHostService(t, app, extDenied, pluginapi.ServiceSSH, pluginapi.MethodSSHListProfiles, nil, true); r.Status != int(nativeext.StatusCapability) {
		t.Fatalf("denied plugin ssh.listProfiles status = %d, want StatusCapability (%d)", r.Status, nativeext.StatusCapability)
	}
	if r := invokePluginHostService(t, app, extDenied, pluginapi.ServiceSSH, pluginapi.MethodSSHOpenTunnel,
		pluginapi.SSHOpenTunnelRequest{ProfileID: pwProfile.ID, RemoteHost: "127.0.0.1", RemotePort: echoPort}, true); r.Status != int(nativeext.StatusCapability) {
		t.Fatalf("denied plugin ssh.openTunnel status = %d, want StatusCapability (%d)", r.Status, nativeext.StatusCapability)
	}

	// 2. listProfiles returns non-secret metadata only (zero secrets, zero key paths).
	listRes := invokePluginHostService(t, app, extA, pluginapi.ServiceSSH, pluginapi.MethodSSHListProfiles, nil, true)
	if listRes.Status != int(nativeext.StatusOK) {
		t.Fatalf("ssh.listProfiles status = %d, want OK", listRes.Status)
	}
	for _, forbidden := range []string{sshPassword, "super-secret-passphrase", secretKeyPath, "keyFile", "saveSecret"} {
		if strings.Contains(listRes.Output, forbidden) {
			t.Fatalf("ssh.listProfiles output leaked forbidden content %q: %s", forbidden, listRes.Output)
		}
	}
	var listResp pluginapi.SSHListProfilesResponse
	if err := json.Unmarshal([]byte(listRes.Output), &listResp); err != nil {
		t.Fatalf("unmarshal listProfiles: %v", err)
	}
	if len(listResp.Profiles) != 3 {
		t.Fatalf("profiles count = %d, want 3", len(listResp.Profiles))
	}
	if listResp.Profiles[0].ID != pwProfile.ID || listResp.Profiles[0].AuthType != pluginapi.SSHAuthTypePassword || listResp.Profiles[0].Port != sshPort {
		t.Fatalf("unexpected password profile info: %+v", listResp.Profiles[0])
	}
	if listResp.Profiles[1].ID != keyProfile.ID || listResp.Profiles[1].AuthType != pluginapi.SSHAuthTypeKey || listResp.Profiles[1].Port != 2222 {
		t.Fatalf("unexpected key profile info: %+v", listResp.Profiles[1])
	}
	if listResp.Profiles[2].ID != agentProfile.ID || listResp.Profiles[2].AuthType != pluginapi.SSHAuthTypeAgent || listResp.Profiles[2].Port != 22 {
		t.Fatalf("unexpected agent profile info: %+v", listResp.Profiles[2])
	}

	// 3. Input validation on openTunnel.
	for _, badReq := range []pluginapi.SSHOpenTunnelRequest{
		{ProfileID: "", RemoteHost: "127.0.0.1", RemotePort: echoPort},
		{ProfileID: pwProfile.ID, RemoteHost: "", RemotePort: echoPort},
		{ProfileID: pwProfile.ID, RemoteHost: "127.0.0.1\n", RemotePort: echoPort},
		{ProfileID: pwProfile.ID, RemoteHost: "bad host", RemotePort: echoPort},
		{ProfileID: pwProfile.ID, RemoteHost: "127.0.0.1", RemotePort: 0},
		{ProfileID: pwProfile.ID, RemoteHost: "127.0.0.1", RemotePort: 65536},
	} {
		r := invokePluginHostService(t, app, extA, pluginapi.ServiceSSH, pluginapi.MethodSSHOpenTunnel, badReq, true)
		if r.Status != int(nativeext.StatusInvalidArg) {
			t.Fatalf("openTunnel(%+v) status = %d, want StatusInvalidArg (%d)", badReq, r.Status, nativeext.StatusInvalidArg)
		}
	}
	if r := invokePluginHostService(t, app, extA, pluginapi.ServiceSSH, pluginapi.MethodSSHOpenTunnel,
		pluginapi.SSHOpenTunnelRequest{ProfileID: "no-such-profile", RemoteHost: "127.0.0.1", RemotePort: echoPort}, true); r.Status != int(nativeext.StatusNotFound) {
		t.Fatalf("openTunnel(unknown profile) status = %d, want StatusNotFound (%d)", r.Status, nativeext.StatusNotFound)
	}

	// 4. End-to-end TCP forwarding through openTunnel + ABI out_handle check + cross-plugin closeTunnel isolation + closeTunnel by TunnelID.
	openRes := invokePluginHostService(t, app, extA, pluginapi.ServiceSSH, pluginapi.MethodSSHOpenTunnel,
		pluginapi.SSHOpenTunnelRequest{ProfileID: pwProfile.ID, RemoteHost: "127.0.0.1", RemotePort: echoPort}, true)
	if openRes.Status != int(nativeext.StatusOK) {
		t.Fatalf("openTunnel status = %d, output = %s", openRes.Status, openRes.Output)
	}
	var tunnel1 pluginapi.SSHOpenTunnelResponse
	if err := json.Unmarshal([]byte(openRes.Output), &tunnel1); err != nil {
		t.Fatalf("unmarshal openTunnel: %v", err)
	}
	if tunnel1.TunnelID == "" || tunnel1.LocalHost != "127.0.0.1" || tunnel1.LocalPort <= 0 || tunnel1.LocalAddr == "" {
		t.Fatalf("invalid openTunnel response: %+v", tunnel1)
	}
	if tunnel1.Handle == 0 || uint64(tunnel1.Handle) != openRes.Handle {
		t.Fatalf("handle mismatch: resp.Handle=%d, abi out_handle=%d", tunnel1.Handle, openRes.Handle)
	}

	verifyEchoThroughAddr(t, tunnel1.LocalAddr, "hello-through-nativeidea-ssh-tunnel")

	// Plugin B cannot close Plugin A's tunnel by TunnelID or by Handle.
	if r := invokePluginHostService(t, app, extB, pluginapi.ServiceSSH, pluginapi.MethodSSHCloseTunnel,
		pluginapi.SSHCloseTunnelRequest{TunnelID: tunnel1.TunnelID}, true); r.Status != int(nativeext.StatusNotFound) {
		t.Fatalf("cross-plugin closeTunnel by ID status = %d, want StatusNotFound", r.Status)
	}
	if r := invokePluginHostService(t, app, extB, pluginapi.ServiceSSH, pluginapi.MethodSSHCloseTunnel,
		pluginapi.SSHCloseTunnelRequest{Handle: tunnel1.Handle}, true); r.Status != int(nativeext.StatusNotFound) {
		t.Fatalf("cross-plugin closeTunnel by Handle status = %d, want StatusNotFound", r.Status)
	}
	// Empty closeTunnel request rejected.
	if r := invokePluginHostService(t, app, extA, pluginapi.ServiceSSH, pluginapi.MethodSSHCloseTunnel,
		pluginapi.SSHCloseTunnelRequest{}, true); r.Status != int(nativeext.StatusInvalidArg) {
		t.Fatalf("empty closeTunnel status = %d, want StatusInvalidArg", r.Status)
	}
	// Tunnel is still live after Plugin B's rejected attempts.
	verifyEchoThroughAddr(t, tunnel1.LocalAddr, "still-alive-after-cross-plugin-close")

	// Plugin A closes tunnel by TunnelID.
	if r := invokePluginHostService(t, app, extA, pluginapi.ServiceSSH, pluginapi.MethodSSHCloseTunnel,
		pluginapi.SSHCloseTunnelRequest{TunnelID: tunnel1.TunnelID}, true); r.Status != int(nativeext.StatusOK) {
		t.Fatalf("closeTunnel by TunnelID status = %d, want OK", r.Status)
	}
	if got := w.plugins.secretsSSH.activeTunnelCount(); got != 0 {
		t.Fatalf("activeTunnelCount after close by ID = %d, want 0", got)
	}
	if probe, err := net.DialTimeout("tcp", tunnel1.LocalAddr, 200*time.Millisecond); err == nil {
		_ = probe.Close()
		t.Fatal("tunnel local listener remained open after closeTunnel by TunnelID")
	}

	// 5. closeTunnel by Handle + conflicting TunnelID/Handle rejection.
	openRes2 := invokePluginHostService(t, app, extA, pluginapi.ServiceSSH, pluginapi.MethodSSHOpenTunnel,
		pluginapi.SSHOpenTunnelRequest{ProfileID: pwProfile.ID, RemoteHost: "127.0.0.1", RemotePort: echoPort}, true)
	if openRes2.Status != int(nativeext.StatusOK) {
		t.Fatalf("openTunnel #2 status = %d", openRes2.Status)
	}
	var tunnel2 pluginapi.SSHOpenTunnelResponse
	if err := json.Unmarshal([]byte(openRes2.Output), &tunnel2); err != nil {
		t.Fatalf("unmarshal openTunnel #2: %v", err)
	}
	openRes2b := invokePluginHostService(t, app, extA, pluginapi.ServiceSSH, pluginapi.MethodSSHOpenTunnel,
		pluginapi.SSHOpenTunnelRequest{ProfileID: pwProfile.ID, RemoteHost: "127.0.0.1", RemotePort: echoPort}, true)
	if openRes2b.Status != int(nativeext.StatusOK) {
		t.Fatalf("openTunnel #2b status = %d", openRes2b.Status)
	}
	var tunnel2b pluginapi.SSHOpenTunnelResponse
	if err := json.Unmarshal([]byte(openRes2b.Output), &tunnel2b); err != nil {
		t.Fatalf("unmarshal openTunnel #2b: %v", err)
	}
	// Conflicting TunnelID (from tunnel2) + Handle (from tunnel2b) must fail with StatusNotFound
	// and leave BOTH tunnels open.
	if r := invokePluginHostService(t, app, extA, pluginapi.ServiceSSH, pluginapi.MethodSSHCloseTunnel,
		pluginapi.SSHCloseTunnelRequest{TunnelID: tunnel2.TunnelID, Handle: tunnel2b.Handle}, true); r.Status != int(nativeext.StatusNotFound) {
		t.Fatalf("conflicting closeTunnel(id2, handle2b) status = %d, want StatusNotFound (%d)", r.Status, nativeext.StatusNotFound)
	}
	verifyEchoThroughAddr(t, tunnel2.LocalAddr, "tunnel-two-still-alive")
	verifyEchoThroughAddr(t, tunnel2b.LocalAddr, "tunnel-twob-still-alive")
	if r := invokePluginHostService(t, app, extA, pluginapi.ServiceSSH, pluginapi.MethodSSHCloseTunnel,
		pluginapi.SSHCloseTunnelRequest{Handle: tunnel2.Handle}, true); r.Status != int(nativeext.StatusOK) {
		t.Fatalf("closeTunnel by Handle status = %d, want OK", r.Status)
	}
	if r := invokePluginHostService(t, app, extA, pluginapi.ServiceSSH, pluginapi.MethodSSHCloseTunnel,
		pluginapi.SSHCloseTunnelRequest{TunnelID: tunnel2b.TunnelID, Handle: tunnel2b.Handle}, true); r.Status != int(nativeext.StatusOK) {
		t.Fatalf("closeTunnel by matching TunnelID+Handle status = %d, want OK", r.Status)
	}
	if got := w.plugins.secretsSSH.activeTunnelCount(); got != 0 {
		t.Fatalf("activeTunnelCount after close by Handle = %d, want 0", got)
	}
	if pSlots, gSlots := w.plugins.secretsSSH.reservedSlotCounts("acme.ssh-a"); pSlots != 0 || gSlots != 0 {
		t.Fatalf("reserved slots after close = (%d, %d), want (0, 0)", pSlots, gSlots)
	}
	if probe, err := net.DialTimeout("tcp", tunnel2.LocalAddr, 200*time.Millisecond); err == nil {
		_ = probe.Close()
		t.Fatal("tunnel local listener remained open after closeTunnel by Handle")
	}

	// 5b. Per-plugin (16) and global quota enforcement + slot recovery on close.
	t.Run("Quotas", func(t *testing.T) {
		opened := make([]pluginapi.SSHOpenTunnelResponse, 0, maxPluginSSHTunnelsPerPlugin)
		for i := range maxPluginSSHTunnelsPerPlugin {
			r := invokePluginHostService(t, app, extA, pluginapi.ServiceSSH, pluginapi.MethodSSHOpenTunnel,
				pluginapi.SSHOpenTunnelRequest{ProfileID: pwProfile.ID, RemoteHost: "127.0.0.1", RemotePort: echoPort}, true)
			if r.Status != int(nativeext.StatusOK) {
				t.Fatalf("openTunnel quota #%d status = %d, want OK", i+1, r.Status)
			}
			var tr pluginapi.SSHOpenTunnelResponse
			if err := json.Unmarshal([]byte(r.Output), &tr); err != nil {
				t.Fatal(err)
			}
			opened = append(opened, tr)
		}
		// 17th tunnel for plugin A must fail with StatusBusy.
		if r := invokePluginHostService(t, app, extA, pluginapi.ServiceSSH, pluginapi.MethodSSHOpenTunnel,
			pluginapi.SSHOpenTunnelRequest{ProfileID: pwProfile.ID, RemoteHost: "127.0.0.1", RemotePort: echoPort}, true); r.Status != int(nativeext.StatusBusy) {
			t.Fatalf("17th openTunnel status = %d, want StatusBusy (%d)", r.Status, nativeext.StatusBusy)
		}
		// Closing one tunnel frees a slot immediately.
		if r := invokePluginHostService(t, app, extA, pluginapi.ServiceSSH, pluginapi.MethodSSHCloseTunnel,
			pluginapi.SSHCloseTunnelRequest{TunnelID: opened[0].TunnelID}, true); r.Status != int(nativeext.StatusOK) {
			t.Fatalf("closeTunnel to free quota status = %d", r.Status)
		}
		rRepl := invokePluginHostService(t, app, extA, pluginapi.ServiceSSH, pluginapi.MethodSSHOpenTunnel,
			pluginapi.SSHOpenTunnelRequest{ProfileID: pwProfile.ID, RemoteHost: "127.0.0.1", RemotePort: echoPort}, true)
		if rRepl.Status != int(nativeext.StatusOK) {
			t.Fatalf("replacement openTunnel after close status = %d, want OK", rRepl.Status)
		}
		var repl pluginapi.SSHOpenTunnelResponse
		if err := json.Unmarshal([]byte(rRepl.Output), &repl); err != nil {
			t.Fatal(err)
		}
		opened[0] = repl
		for _, tr := range opened {
			if r := invokePluginHostService(t, app, extA, pluginapi.ServiceSSH, pluginapi.MethodSSHCloseTunnel,
				pluginapi.SSHCloseTunnelRequest{TunnelID: tr.TunnelID}, true); r.Status != int(nativeext.StatusOK) {
				t.Fatalf("cleanup closeTunnel(%s) status = %d", tr.TunnelID, r.Status)
			}
		}
		if pSlots, gSlots := w.plugins.secretsSSH.reservedSlotCounts("acme.ssh-a"); pSlots != 0 || gSlots != 0 {
			t.Fatalf("slots after per-plugin quota test = (%d, %d), want (0, 0)", pSlots, gSlots)
		}

		// Verify global quota across two plugins.
		w.plugins.secretsSSH.mu.Lock()
		prevMaxGlobal := w.plugins.secretsSSH.maxGlobal
		w.plugins.secretsSSH.maxGlobal = 2
		w.plugins.secretsSSH.mu.Unlock()
		defer func() {
			w.plugins.secretsSSH.mu.Lock()
			w.plugins.secretsSSH.maxGlobal = prevMaxGlobal
			w.plugins.secretsSSH.mu.Unlock()
		}()

		rA := invokePluginHostService(t, app, extA, pluginapi.ServiceSSH, pluginapi.MethodSSHOpenTunnel,
			pluginapi.SSHOpenTunnelRequest{ProfileID: pwProfile.ID, RemoteHost: "127.0.0.1", RemotePort: echoPort}, true)
		rB := invokePluginHostService(t, app, extB, pluginapi.ServiceSSH, pluginapi.MethodSSHOpenTunnel,
			pluginapi.SSHOpenTunnelRequest{ProfileID: pwProfile.ID, RemoteHost: "127.0.0.1", RemotePort: echoPort}, true)
		if rA.Status != int(nativeext.StatusOK) || rB.Status != int(nativeext.StatusOK) {
			t.Fatalf("global quota initial opens = (%d, %d), want (OK, OK)", rA.Status, rB.Status)
		}
		if rOver := invokePluginHostService(t, app, extB, pluginapi.ServiceSSH, pluginapi.MethodSSHOpenTunnel,
			pluginapi.SSHOpenTunnelRequest{ProfileID: pwProfile.ID, RemoteHost: "127.0.0.1", RemotePort: echoPort}, true); rOver.Status != int(nativeext.StatusBusy) {
			t.Fatalf("over global quota status = %d, want StatusBusy (%d)", rOver.Status, nativeext.StatusBusy)
		}
		var tA, tB pluginapi.SSHOpenTunnelResponse
		_ = json.Unmarshal([]byte(rA.Output), &tA)
		_ = json.Unmarshal([]byte(rB.Output), &tB)
		_ = invokePluginHostService(t, app, extA, pluginapi.ServiceSSH, pluginapi.MethodSSHCloseTunnel, pluginapi.SSHCloseTunnelRequest{TunnelID: tA.TunnelID}, true)
		_ = invokePluginHostService(t, app, extB, pluginapi.ServiceSSH, pluginapi.MethodSSHCloseTunnel, pluginapi.SSHCloseTunnelRequest{TunnelID: tB.TunnelID}, true)
		if _, gSlots := w.plugins.secretsSSH.reservedSlotCounts("acme.ssh-a"); gSlots != 0 {
			t.Fatalf("global slots after global quota test = %d, want 0", gSlots)
		}
	})

	// 5c. P0-1 regression: early release between BindHandle and registerTunnel,
	// WaitGroup start/Close race, and cross-dialSSH Disable/Revoke bypass.
	t.Run("EarlyReleaseAndCrossDialDisableRevoke", func(t *testing.T) {
		// (a) Early release before registerTunnel must never leak tunnel/listener/slot
		// or panic on WaitGroup under -race.
		st := newPluginSecretsSSHState(context.Background(), core.Secrets{})
		if err := st.reserveTunnelSlot("acme.early"); err != nil {
			t.Fatal(err)
		}
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		earlyAddr := ln.Addr().String()
		tun := newPluginSSHTunnel(context.Background(), "ssh-tunnel-early", "acme.early", "127.0.0.1:1", ln, nil, func() {
			st.releaseTunnelSlot("acme.early")
		})
		if !tun.start() {
			t.Fatal("expected tunnel.start() = true")
		}
		// Simulate BindHandle onRelease firing BEFORE registerTunnel runs.
		st.unregisterAndCloseTunnel(tun)
		if err := st.registerTunnel(tun, nativeext.Handle(99), func() bool { return true }); !errors.Is(err, nativeext.ErrCancelled) {
			t.Fatalf("registerTunnel after early release = %v, want ErrCancelled", err)
		}
		if st.activeTunnelCount() != 0 {
			t.Fatalf("activeTunnelCount after early release = %d, want 0", st.activeTunnelCount())
		}
		if pSlots, gSlots := st.reservedSlotCounts("acme.early"); pSlots != 0 || gSlots != 0 {
			t.Fatalf("slots after early release = (%d, %d), want (0, 0)", pSlots, gSlots)
		}
		if probe, dialErr := net.DialTimeout("tcp", earlyAddr, 200*time.Millisecond); dialErr == nil {
			_ = probe.Close()
			t.Fatal("early-released tunnel listener remained open")
		}

		// (b) Cross-dialSSH Disable and ApplyRevocations bypass checks on Unix pthread.
		if runtime.GOOS != "windows" {
			runCrossDialGate := func(actionName string, trigger func()) {
				dialEntered := make(chan struct{})
				dialRelease := make(chan struct{})
				w.plugins.secretsSSH.mu.Lock()
				origDial := w.plugins.secretsSSH.dialFunc
				w.plugins.secretsSSH.dialFunc = func(ctx context.Context, cfg workspace.SSHConfiguration, secret string) (*workspace.SSHConnection, error) {
					close(dialEntered)
					<-dialRelease
					return origDial(ctx, cfg, secret)
				}
				w.plugins.secretsSSH.mu.Unlock()
				defer func() {
					w.plugins.secretsSSH.mu.Lock()
					w.plugins.secretsSSH.dialFunc = origDial
					w.plugins.secretsSSH.mu.Unlock()
				}()

				payloadBytes, _ := json.Marshal(pluginapi.SSHOpenTunnelRequest{
					ProfileID:  pwProfile.ID,
					RemoteHost: "127.0.0.1",
					RemotePort: echoPort,
				})
				wire := []byte(pluginapi.ServiceSSH + "\n" + pluginapi.MethodSSHOpenTunnel + "\n" + string(payloadBytes))

				var startErr error
				var started atomic.Bool
				app.Post(func() {
					defer started.Store(true)
					_, startErr = extB.Invoke("call_bg_start", wire)
				})
				app.WaitUntil(uiWait, started.Load)
				if startErr != nil {
					t.Fatalf("%s call_bg_start: %v", actionName, startErr)
				}

				select {
				case <-dialEntered:
				case <-time.After(5 * time.Second):
					t.Fatalf("%s timed out waiting for dialSSH entry", actionName)
				}

				// Disable or revoke plugin B while openTunnel is mid-dialSSH.
				var actDone atomic.Bool
				app.Post(func() {
					defer actDone.Store(true)
					trigger()
				})
				app.WaitUntil(uiWait, actDone.Load)

				// Let dialSSH finish with a live SSH connection; host must reject & clean up.
				close(dialRelease)

				// Re-activate only AFTER waiting? Wait: extB is deactivated so extB.Invoke
				// would reject StateDeactivated! Instead, poll reserved slots and active
				// tunnel count until the in-flight openTunnel finishes and releases its slot,
				// then re-enable (if Disable) to read call_bg_wait result.
				app.WaitUntil(5*time.Second, func() bool {
					pSlots, gSlots := w.plugins.secretsSSH.reservedSlotCounts("acme.ssh-b")
					return pSlots == 0 && gSlots == 0 && w.plugins.secretsSSH.activeTunnelCount() == 0
				})
				if actionName == "Disable" {
					var reenableErr error
					var reenabled atomic.Bool
					app.Post(func() {
						defer reenabled.Store(true)
						reenableErr = w.plugins.manager.Enable(context.Background(), "acme.ssh-b")
					})
					app.WaitUntil(uiWait, reenabled.Load)
					if reenableErr != nil {
						t.Fatalf("re-enable acme.ssh-b: %v", reenableErr)
					}
					var raw []byte
					var waitErr error
					var waited atomic.Bool
					app.Post(func() {
						defer waited.Store(true)
						raw, waitErr = extB.Invoke("call_bg_wait", nil)
					})
					app.WaitUntil(uiWait, waited.Load)
					if waitErr != nil {
						t.Fatalf("call_bg_wait after Disable: %v", waitErr)
					}
					var res secretsSSHCallResult
					if err := json.Unmarshal(raw, &res); err != nil {
						t.Fatalf("unmarshal call_bg_wait: %v", err)
					}
					if res.Status != int(nativeext.StatusCapability) {
						t.Fatalf("cross-dial Disable openTunnel status = %d, want StatusCapability (%d)",
							res.Status, nativeext.StatusCapability)
					}
				}
			}

			runCrossDialGate("Disable", func() {
				if err := w.plugins.manager.Disable("acme.ssh-b"); err != nil {
					t.Errorf("Disable(acme.ssh-b): %v", err)
				}
			})

			// (c) Concurrent openTunnel + closeTunnel + Disable/Enable -race stress.
			for iter := range 6 {
				payloadBytes, _ := json.Marshal(pluginapi.SSHOpenTunnelRequest{
					ProfileID:  pwProfile.ID,
					RemoteHost: "127.0.0.1",
					RemotePort: echoPort,
				})
				wire := []byte(pluginapi.ServiceSSH + "\n" + pluginapi.MethodSSHOpenTunnel + "\n" + string(payloadBytes))
				var startErr error
				var started atomic.Bool
				app.Post(func() {
					defer started.Store(true)
					_, startErr = extB.Invoke("call_bg_start", wire)
				})
				app.WaitUntil(uiWait, started.Load)
				if startErr != nil {
					t.Fatalf("stress iter %d call_bg_start: %v", iter, startErr)
				}
				if iter%2 == 0 {
					// Race Disable while openTunnel is in flight.
					var disDone atomic.Bool
					app.Post(func() {
						defer disDone.Store(true)
						_ = w.plugins.manager.Disable("acme.ssh-b")
					})
					app.WaitUntil(uiWait, disDone.Load)
					app.WaitUntil(5*time.Second, func() bool {
						pSlots, _ := w.plugins.secretsSSH.reservedSlotCounts("acme.ssh-b")
						return pSlots == 0 && w.plugins.secretsSSH.activeTunnelCount() == 0
					})
					var enDone atomic.Bool
					app.Post(func() {
						defer enDone.Store(true)
						_ = w.plugins.manager.Enable(context.Background(), "acme.ssh-b")
					})
					app.WaitUntil(uiWait, enDone.Load)
					var waitDone atomic.Bool
					app.Post(func() {
						defer waitDone.Store(true)
						_, _ = extB.Invoke("call_bg_wait", nil)
					})
					app.WaitUntil(uiWait, waitDone.Load)
				} else {
					// Wait for openTunnel, then closeTunnel immediately.
					var raw []byte
					var waitDone atomic.Bool
					app.Post(func() {
						defer waitDone.Store(true)
						raw, _ = extB.Invoke("call_bg_wait", nil)
					})
					app.WaitUntil(uiWait, waitDone.Load)
					var callRes secretsSSHCallResult
					if err := json.Unmarshal(raw, &callRes); err == nil && callRes.Status == int(nativeext.StatusOK) {
						var opened pluginapi.SSHOpenTunnelResponse
						if err := json.Unmarshal([]byte(callRes.Output), &opened); err == nil && opened.TunnelID != "" {
							_ = invokePluginHostService(t, app, extB, pluginapi.ServiceSSH, pluginapi.MethodSSHCloseTunnel,
								pluginapi.SSHCloseTunnelRequest{TunnelID: opened.TunnelID}, true)
						}
					}
				}
			}
			if pSlots, gSlots := w.plugins.secretsSSH.reservedSlotCounts("acme.ssh-b"); pSlots != 0 || gSlots != 0 || w.plugins.secretsSSH.activeTunnelCount() != 0 {
				t.Fatalf("leaked tunnels/slots after stress: pSlots=%d gSlots=%d active=%d",
					pSlots, gSlots, w.plugins.secretsSSH.activeTunnelCount())
			}

			runCrossDialGate("ApplyRevocations", func() {
				w.plugins.manager.ApplyRevocations(plugins.RegistryRevocations{
					PluginIDs: []string{"acme.ssh-b"},
				})
			})
		}
	})

	// 6. Automatic cleanup on plugin deactivation with zero goroutine leaks.
	// Allow any prior server-side goroutines to settle before recording baseline.
	time.Sleep(50 * time.Millisecond)
	runtime.GC()
	baselineGoroutines := runtime.NumGoroutine()

	openRes3 := invokePluginHostService(t, app, extA, pluginapi.ServiceSSH, pluginapi.MethodSSHOpenTunnel,
		pluginapi.SSHOpenTunnelRequest{ProfileID: pwProfile.ID, RemoteHost: "127.0.0.1", RemotePort: echoPort}, true)
	if openRes3.Status != int(nativeext.StatusOK) {
		t.Fatalf("openTunnel #3 status = %d", openRes3.Status)
	}
	var tunnel3 pluginapi.SSHOpenTunnelResponse
	if err := json.Unmarshal([]byte(openRes3.Output), &tunnel3); err != nil {
		t.Fatalf("unmarshal openTunnel #3: %v", err)
	}
	// Hold an active TCP connection open across deactivation to test clean teardown.
	activeConn, err := net.DialTimeout("tcp", tunnel3.LocalAddr, 3*time.Second)
	if err != nil {
		t.Fatalf("dial tunnel #3: %v", err)
	}
	defer activeConn.Close()
	if _, err := io.WriteString(activeConn, "ping"); err != nil {
		t.Fatal(err)
	}
	pingBuf := make([]byte, 4)
	if _, err := io.ReadFull(activeConn, pingBuf); err != nil || string(pingBuf) != "ping" {
		t.Fatalf("tunnel #3 ping = %q, %v", pingBuf, err)
	}

	// Deactivate Plugin A on engine goroutine; bound handle must auto-close tunnel3.
	var (
		deactErr  error
		deactDone atomic.Bool
	)
	app.Post(func() {
		defer deactDone.Store(true)
		deactErr = w.plugins.manager.Disable("acme.ssh-a")
	})
	app.WaitUntil(uiWait, deactDone.Load)
	if deactErr != nil {
		t.Fatalf("Disable(acme.ssh-a): %v", deactErr)
	}
	if got := w.plugins.secretsSSH.activeTunnelCount(); got != 0 {
		t.Fatalf("activeTunnelCount after deactivation = %d, want 0", got)
	}
	// Active TCP connection must observe EOF/close promptly.
	_ = activeConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var drain [16]byte
	if n, err := activeConn.Read(drain[:]); err == nil {
		t.Fatalf("expected active connection to close after plugin deactivation, read %d bytes", n)
	}
	_ = activeConn.Close()
	if probe, err := net.DialTimeout("tcp", tunnel3.LocalAddr, 200*time.Millisecond); err == nil {
		_ = probe.Close()
		t.Fatal("tunnel local listener remained open after plugin deactivation")
	}

	// Verify goroutine count returns to baseline (zero tunnel/forward/SSH goroutine leaks).
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		runtime.GC()
		if runtime.NumGoroutine() <= baselineGoroutines+1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if after := runtime.NumGoroutine(); after > baselineGoroutines+1 {
		t.Fatalf("goroutine leak after plugin deactivation: before=%d after=%d", baselineGoroutines, after)
	}
}

func TestWorkbenchPluginPermissionLabelsLocalized(t *testing.T) {
	en := locales.In("en")
	enPerms := formatPluginPermissions(en, []string{plugins.PermissionSecrets, plugins.PermissionSSHTunnel, "host_service"})
	if len(enPerms) != 3 {
		t.Fatalf("len(enPerms) = %d, want 3", len(enPerms))
	}
	if !strings.Contains(enPerms[0], "secrets") || !strings.Contains(strings.ToLower(enPerms[0]), "keychain") {
		t.Fatalf("unexpected en secrets label: %q", enPerms[0])
	}
	if !strings.Contains(enPerms[1], "ssh_tunnel") || !strings.Contains(strings.ToLower(enPerms[1]), "ssh") {
		t.Fatalf("unexpected en ssh_tunnel label: %q", enPerms[1])
	}
	if enPerms[2] != "host_service" {
		t.Fatalf("unexpected passthrough permission label: %q", enPerms[2])
	}

	zh := locales.In("zh-Hans")
	zhPerms := formatPluginPermissions(zh, []string{plugins.PermissionSecrets, plugins.PermissionSSHTunnel})
	if len(zhPerms) != 2 || !strings.Contains(zhPerms[0], "secrets") || !strings.Contains(zhPerms[1], "ssh_tunnel") {
		t.Fatalf("unexpected zh-Hans permission labels: %#v", zhPerms)
	}
	if zhPerms[0] == enPerms[0] || zhPerms[1] == enPerms[1] {
		t.Fatalf("expected distinct zh-Hans translations, got %#v vs %#v", zhPerms, enPerms)
	}
}
