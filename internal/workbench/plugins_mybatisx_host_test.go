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
	"io/fs"
	"math"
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
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/plugins"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

// compilePhase1HostFixturePlugin builds a small native C plugin exercising all
// Phase 1 host services (workspace.v1, editor.v1 navigation/gutter markers,
// languages.v1 definition/completion/codeAction/rename-augment).
func compilePhase1HostFixturePlugin(t *testing.T, id, name, version string) (string, string, nativeext.ModuleFormat, string) {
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
static int g_ws_events = 0;
static int g_gutter_clicks = 0;
static int g_exec_calls = 0;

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

static nsgo_nativeext_status_t invoke_json_out(
	const char *svc, const char *method, const char *json_in,
	nsgo_nativeext_handler_fn cb, char *out_buf, size_t out_cap, size_t *out_len
) {
	uint8_t local[8192];
	nsgo_nativeext_buffer_v1 out;
	memset(&out, 0, sizeof(out));
	out.ptr = out_buf ? (uint8_t *)out_buf : local;
	out.cap = out_buf ? (uint64_t)out_cap : (uint64_t)sizeof(local);

	nsgo_nativeext_invoke_v1 req;
	memset(&req, 0, sizeof(req));
	req.struct_size = (uint32_t)sizeof(req);
	req.service = sb(svc);
	req.method = sb(method);
	req.payload = sb(json_in);
	req.output = &out;
	req.callback = cb;
	nsgo_nativeext_status_t st = g_host.invoke_host(g_host.host_handle, &req);
	if (out_len) *out_len = (size_t)out.len;
	if (out_buf && out_cap > 0) {
		size_t term = (size_t)out.len < out_cap ? (size_t)out.len : out_cap - 1;
		out_buf[term] = '\0';
	}
	return st;
}

static nsgo_nativeext_status_t on_ws_event(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)in; (void)out; (void)ud;
	g_ws_events++;
	char buf[128];
	snprintf(buf, sizeof(buf), "{\"id\":\"p1.ws.events\",\"text\":\"WS:%d\"}", g_ws_events);
	(void)invoke_json_out("nativeidea.views.v1", "setStatusBarItem", buf, NULL, NULL, 0, NULL);
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t on_gutter_click_v1(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)in; (void)out; (void)ud;
	(void)invoke_json_out("nativeidea.views.v1", "setStatusBarItem", "{\"id\":\"p1.gutter.click\",\"text\":\"CLICK-OLD\"}", NULL, NULL, 0, NULL);
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t on_gutter_click_v2(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)in; (void)out; (void)ud;
	g_gutter_clicks++;
	char buf[128];
	snprintf(buf, sizeof(buf), "{\"id\":\"p1.gutter.click\",\"text\":\"CLICK-NEW:%d\"}", g_gutter_clicks);
	(void)invoke_json_out("nativeidea.views.v1", "setStatusBarItem", buf, NULL, NULL, 0, NULL);
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t on_definition(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)ud;
	if (in && in->ptr && in->len > 0) {
		char *tmp = (char *)malloc((size_t)in->len + 1);
		if (tmp) {
			memcpy(tmp, in->ptr, (size_t)in->len);
			tmp[in->len] = '\0';
			int is_xml = strstr(tmp, "UserMapper.xml") != NULL;
			free(tmp);
			if (is_xml) {
				return write_resp(out, "{\"handled\":true,\"source_range\":{\"start\":{\"line\":1,\"column\":13},\"end\":{\"line\":1,\"column\":23}},\"locations\":[{\"path\":\"src/UserMapper.java\",\"line\":0,\"column\":2,\"end_line\":0,\"end_column\":12}]}");
			}
		}
	}
	return write_resp(out, "{\"handled\":true,\"locations\":[{\"path\":\"src/UserMapper.xml\",\"line\":1,\"column\":2,\"end_line\":1,\"end_column\":23}]}");
}

static nsgo_nativeext_status_t on_completion(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)in; (void)ud;
	return write_resp(out, "{\"items\":[{\"label\":\"selectByUserId\",\"detail\":\"MybatisX Mapper\",\"kind\":\"method\",\"insert_text\":\"selectByUserId\",\"documentation\":\"Generated mapper query\"}]}");
}

static nsgo_nativeext_status_t on_code_action(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)ud;
	if (in && in->ptr && in->len > 0) {
		char *tmp = (char *)malloc((size_t)in->len + 1);
		if (tmp) {
			memcpy(tmp, in->ptr, (size_t)in->len);
			tmp[in->len] = '\0';
			int is_exec = strstr(tmp, "\"phase\":\"execute\"") != NULL;
			free(tmp);
			if (is_exec) {
				g_exec_calls++;
				return write_resp(out, "{\"execute_edit\":{\"create_files\":[{\"path\":\"src/GeneratedMapper.xml\",\"text\":\"<mapper namespace=\\\"demo\\\"/>\\n\"}]},\"message\":\"Generated XML\"}");
			}
		}
	}
	return write_resp(out, "{\"actions\":[{\"id\":\"mx.direct\",\"title\":\"MybatisX Direct Edit\",\"kind\":\"quickfix\",\"preferred\":true,\"edit\":{\"edits\":{\"src/UserMapper.xml\":[{\"start_line\":1,\"start_column\":0,\"end_line\":1,\"end_column\":0,\"new_text\":\"  <!-- quickfix -->\\n\"}]}}},{\"id\":\"mx.exec\",\"title\":\"MybatisX Generate XML\",\"kind\":\"quickfix\",\"command_payload\":\"gen_xml\"}]}");
}

static nsgo_nativeext_status_t on_rename(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)in; (void)ud;
	return write_resp(out, "{\"handled\":true,\"mode\":\"augment\",\"edits\":{\"src/UserMapper.xml\":[{\"start_line\":1,\"start_column\":13,\"end_line\":1,\"end_column\":23,\"new_text\":\"findById\"}]}}");
}

static nsgo_nativeext_status_t p_invoke(
	nsgo_nativeext_handle_t inst,
	const nsgo_nativeext_bytes_v1 *method,
	const nsgo_nativeext_bytes_v1 *in,
	nsgo_nativeext_buffer_v1 *out
) {
	(void)inst;
	char mname[128];
	size_t mn = method && (size_t)method->len < sizeof(mname) - 1 ? (size_t)method->len : sizeof(mname) - 1;
	if (method && method->ptr) memcpy(mname, method->ptr, mn);
	mname[mn] = '\0';

	char *in_str = (char *)malloc((in ? (size_t)in->len : 0) + 1);
	if (!in_str) return NSGO_NATIVEEXT_ERR_INTERNAL;
	if (in && in->len > 0 && in->ptr) memcpy(in_str, in->ptr, (size_t)in->len);
	in_str[in ? (size_t)in->len : 0] = '\0';

	char resp[8192];
	size_t rlen = 0;
	nsgo_nativeext_status_t st = NSGO_NATIVEEXT_ERR_NOT_FOUND;

	if (strcmp(mname, "ws.info") == 0) {
		st = invoke_json_out("nativeidea.workspace.v1", "info", in_str, NULL, resp, sizeof(resp), &rlen);
	} else if (strcmp(mname, "ws.findFiles") == 0) {
		st = invoke_json_out("nativeidea.workspace.v1", "findFiles", in_str, NULL, resp, sizeof(resp), &rlen);
	} else if (strcmp(mname, "ws.readFile") == 0) {
		st = invoke_json_out("nativeidea.workspace.v1", "readFile", in_str, NULL, resp, sizeof(resp), &rlen);
	} else if (strcmp(mname, "ws.applyEdit") == 0) {
		st = invoke_json_out("nativeidea.workspace.v1", "applyWorkspaceEdit", in_str, NULL, resp, sizeof(resp), &rlen);
	} else if (strcmp(mname, "ed.openLocation") == 0) {
		st = invoke_json_out("nativeidea.editor.v1", "openLocation", in_str, NULL, resp, sizeof(resp), &rlen);
	} else if (strcmp(mname, "ed.showLocations") == 0) {
		st = invoke_json_out("nativeidea.editor.v1", "showLocations", in_str, NULL, resp, sizeof(resp), &rlen);
	} else if (strcmp(mname, "ed.setGutter") == 0) {
		st = invoke_json_out("nativeidea.editor.v1", "setGutterMarkers", in_str, NULL, resp, sizeof(resp), &rlen);
	} else if (strcmp(mname, "ed.setGutterClickV1") == 0) {
		st = invoke_json_out("nativeidea.editor.v1", "setGutterMarkers", in_str, on_gutter_click_v1, resp, sizeof(resp), &rlen);
	} else if (strcmp(mname, "ed.setGutterClickV2") == 0) {
		st = invoke_json_out("nativeidea.editor.v1", "setGutterMarkers", in_str, on_gutter_click_v2, resp, sizeof(resp), &rlen);
	} else {
		free(in_str);
		return NSGO_NATIVEEXT_ERR_NOT_FOUND;
	}
	free(in_str);
	if (st != NSGO_NATIVEEXT_OK) {
		return st;
	}
	return write_resp(out, resp);
}

static nsgo_nativeext_status_t p_init(
	const nsgo_nativeext_host_v1 *host,
	const nsgo_nativeext_bytes_v1 *cfg,
	nsgo_nativeext_handle_t *out
) {
	(void)cfg;
	g_host = *host;
	*out = 77;
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t p_activate(nsgo_nativeext_handle_t inst) {
	(void)inst;
	(void)invoke_json_out("nativeidea.views.v1", "setStatusBarItem", "{\"id\":\"p1.activated\",\"text\":\"MX-ACTIVE\"}", NULL, NULL, 0, NULL);
	(void)invoke_json_out("nativeidea.workspace.v1", "subscribeEvents", "{\"change_debounce_ms\":25}", on_ws_event, NULL, 0, NULL);
	(void)invoke_json_out("nativeidea.languages.v1", "registerDefinitionProvider", "{\"id\":\"mx.def\",\"languages\":[\"java\",\"xml\"],\"priority\":10}", on_definition, NULL, 0, NULL);
	(void)invoke_json_out("nativeidea.languages.v1", "registerCompletionProvider", "{\"id\":\"mx.comp\",\"languages\":[\"java\",\"xml\"],\"trigger_characters\":[\"#\",\"{\"]}", on_completion, NULL, 0, NULL);
	(void)invoke_json_out("nativeidea.languages.v1", "registerCodeActionProvider", "{\"id\":\"mx.ca\",\"languages\":[\"java\",\"xml\"],\"kinds\":[\"quickfix\",\"refactor\"]}", on_code_action, NULL, 0, NULL);
	(void)invoke_json_out("nativeidea.languages.v1", "registerRenameProvider", "{\"id\":\"mx.ren\",\"languages\":[\"java\"]}", on_rename, NULL, 0, NULL);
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
	srcPath := filepath.Join(dir, "ext_phase1.c")
	if err := os.WriteFile(srcPath, []byte(cSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	ext := ".so"
	if runtime.GOOS == "darwin" {
		ext = ".dylib"
	} else if runtime.GOOS == "windows" {
		ext = ".dll"
	}
	outPath := filepath.Join(dir, "ext_phase1"+ext)
	cc, err := exec.LookPath("cc")
	if err != nil {
		cc, err = exec.LookPath("clang")
	}
	if err != nil {
		t.Skip("no C compiler available for phase1 fixture plugin")
	}
	args := []string{"-shared", "-O2", "-I", dir, srcPath, "-o", outPath}
	if runtime.GOOS != "windows" {
		args = append([]string{"-fPIC"}, args...)
	}
	if out, err := exec.Command(cc, args...).CombinedOutput(); err != nil {
		t.Fatalf("compile phase1 fixture failed: %v\n%s", err, out)
	}
	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return outPath, target, format, hex.EncodeToString(sum[:])
}

func buildPhase1SignedPluginPackage(t *testing.T, id, publisher, name, version, activationEvent string, priv ed25519.PrivateKey) []byte {
	t.Helper()
	libPath, target, format, libSHA := compilePhase1HostFixturePlugin(t, id, name, version)
	stage := t.TempDir()
	libRel := "lib/libphase1." + string(format)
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
description: "Phase 1 host service integration fixture."
category: "Languages"
permissions:
  - host_service
  - log
activation_events:
  - %q
`, id, name, publisher, version, activationEvent)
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
	if _, err := pluginapi.SignDirectory(stage, id, version, target, publisher+"-key", priv, true); err != nil {
		t.Fatal(err)
	}
	zipBytes, err := plugins.BuildPackageZIP(stage)
	if err != nil {
		t.Fatal(err)
	}
	return zipBytes
}

func findLoadedExtension(host *nativeext.Host, id string) *nativeext.Extension {
	for _, ext := range host.Extensions() {
		if ext.Descriptor().ID == id {
			return ext
		}
	}
	return nil
}

func TestPluginEditorLocationToSourceEndLineZero(t *testing.T) {
	cases := []struct {
		name      string
		loc       pluginapi.EditorLocation
		wantStart workspace.Position
		wantEnd   workspace.Position
	}{
		{
			name:      "line 0 non-empty range",
			loc:       pluginapi.EditorLocation{Path: "src/UserMapper.java", Line: 0, Column: 2, EndLine: 0, EndColumn: 12},
			wantStart: workspace.Position{Line: 0, Column: 2},
			wantEnd:   workspace.Position{Line: 0, Column: 12},
		},
		{
			name:      "line 0 column 0 to end_column",
			loc:       pluginapi.EditorLocation{Path: "src/UserMapper.java", Line: 0, Column: 0, EndLine: 0, EndColumn: 5},
			wantStart: workspace.Position{Line: 0, Column: 0},
			wantEnd:   workspace.Position{Line: 0, Column: 5},
		},
		{
			name:      "omitted end collapses to point range on non-zero line",
			loc:       pluginapi.EditorLocation{Path: "src/UserMapper.java", Line: 5, Column: 4},
			wantStart: workspace.Position{Line: 5, Column: 4},
			wantEnd:   workspace.Position{Line: 5, Column: 4},
		},
		{
			name:      "same non-zero line range",
			loc:       pluginapi.EditorLocation{Path: "src/UserMapper.java", Line: 5, Column: 4, EndLine: 5, EndColumn: 12},
			wantStart: workspace.Position{Line: 5, Column: 4},
			wantEnd:   workspace.Position{Line: 5, Column: 12},
		},
		{
			name:      "multi-line range ending at column 0",
			loc:       pluginapi.EditorLocation{Path: "src/UserMapper.java", Line: 5, Column: 4, EndLine: 7, EndColumn: 0},
			wantStart: workspace.Position{Line: 5, Column: 4},
			wantEnd:   workspace.Position{Line: 7, Column: 0},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := pluginEditorLocationToSource("/project", tc.loc)
			if err != nil {
				t.Fatalf("pluginEditorLocationToSource error: %v", err)
			}
			if got.Start != tc.wantStart || got.End != tc.wantEnd {
				t.Fatalf("got %+v..%+v, want %+v..%+v", got.Start, got.End, tc.wantStart, tc.wantEnd)
			}
		})
	}
	if _, err := pluginEditorLocationToSource("/project", pluginapi.EditorLocation{Path: "../escape.java"}); err == nil {
		t.Fatalf("expected path traversal rejection")
	}
}

func TestPluginSanitizeSVGSecurity(t *testing.T) {
	validSVG := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><path d="M2 2 L14 8 L2 14 Z" fill="#e05252"/></svg>`
	if svg, err := icons.ParseSanitizedSVG([]byte(validSVG)); err != nil || svg == nil {
		t.Fatalf("valid SVG failed: %v", err)
	}

	malicious := []struct {
		name string
		svg  string
	}{
		{"script element", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><script>alert(1)</script></svg>`},
		{"foreignObject", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><foreignObject><div/></foreignObject></svg>`},
		{"onclick event", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><rect width="10" height="10" onclick="alert(1)"/></svg>`},
		{"onload event", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" onload="evil()"><path d="M0 0"/></svg>`},
		{"external href", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><use href="https://evil.example/a.svg#x"/></svg>`},
		{"external url", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><rect width="10" height="10" fill="url(https://evil.example/g)"/></svg>`},
		{"doctype directive", `<!DOCTYPE svg [<!ENTITY xxe "boom">]><svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><path d="M0 0"/></svg>`},
		{"oversized >64KiB", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><desc>` + strings.Repeat("a", 65*1024) + `</desc></svg>`},
	}
	for _, tc := range malicious {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := icons.ParseSanitizedSVG([]byte(tc.svg)); err == nil {
				t.Fatalf("expected malicious SVG %q to be rejected", tc.name)
			}
		})
	}
}

func TestWorkspaceFolderFindAndReadSecurity(t *testing.T) {
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("top-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, ".gitignore", "target/\nignored.xml\n")
	writeSearchFixture(t, root, "src/UserMapper.java", "interface UserMapper {}\n")
	writeSearchFixture(t, root, "src/UserMapper.xml", "<mapper namespace=\"UserMapper\"/>\n")
	writeSearchFixture(t, root, "target/Generated.xml", "<ignored/>\n")
	writeSearchFixture(t, root, "ignored.xml", "<ignored/>\n")
	writeSearchFixture(t, root, "big.txt", strings.Repeat("x", 256))

	if err := os.Symlink(outsideFile, filepath.Join(root, "escape.txt")); err != nil && runtime.GOOS != "windows" {
		t.Fatalf("symlink setup failed: %v", err)
	}
	fifoPath := filepath.Join(root, "pipe.fifo")
	hasFIFO := createTestFIFO(t, fifoPath)

	folder, err := workspace.OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}

	// FindFiles honors .gitignore, include/exclude globs, and max_results truncation.
	xmlFiles, truncated, err := folder.FindFiles(context.Background(), []string{"**/*.xml"}, nil, 10)
	if err != nil {
		t.Fatalf("FindFiles xml error: %v", err)
	}
	if truncated || !slices.Equal(xmlFiles, []string{"src/UserMapper.xml"}) {
		t.Fatalf("FindFiles xml = %v (truncated=%v), want [src/UserMapper.xml]", xmlFiles, truncated)
	}
	limited, truncated, err := folder.FindFiles(context.Background(), nil, nil, 1)
	if err != nil || len(limited) != 1 || !truncated {
		t.Fatalf("FindFiles max_results=1 got %v truncated=%v err=%v", limited, truncated, err)
	}

	// Path traversal rejected.
	if _, _, err := folder.ReadProjectFile("../secret.txt", 4096); err == nil {
		t.Fatalf("expected traversal error")
	}
	// Symlink escape rejected.
	if runtime.GOOS != "windows" {
		if _, _, err := folder.ReadProjectFile("escape.txt", 4096); !errors.Is(err, workspace.ErrRegular) {
			t.Fatalf("expected ErrRegular for symlink escape, got %v", err)
		}
	}
	// FIFO rejected immediately without blocking.
	if hasFIFO {
		if _, _, err := folder.ReadProjectFile("pipe.fifo", 4096); !errors.Is(err, workspace.ErrRegular) {
			t.Fatalf("expected ErrRegular for FIFO, got %v", err)
		}
	}
	// Contract Point 3: MaxBytes exceeded returns explicit ErrFileTooLarge instead of truncating.
	if _, _, err := folder.ReadProjectFile("big.txt", 100); !errors.Is(err, workspace.ErrFileTooLarge) {
		t.Fatalf("expected ErrFileTooLarge for big.txt with maxBytes=100, got %v", err)
	}
	// P0 #2: math.MaxInt, negative, and > MaxWorkspaceReadMaxBytes rejected with fs.ErrInvalid (zero OOM / int64 overflow).
	for _, bad := range []int{-1, workspace.MaxWorkspaceReadMaxBytes + 1, math.MaxInt} {
		if _, _, err := folder.ReadProjectFile("big.txt", bad); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("expected fs.ErrInvalid for maxBytes=%d, got %v", bad, err)
		}
	}
	// P2 #8: backslash glob normalization works on all platforms.
	winGlobs, _, err := folder.FindFiles(context.Background(), []string{`src\**\*.xml`}, nil, 10)
	if err != nil || !slices.Equal(winGlobs, []string{"src/UserMapper.xml"}) {
		t.Fatalf("backslash glob FindFiles = %v err=%v, want [src/UserMapper.xml]", winGlobs, err)
	}
	// Exact boundary succeeds.
	got, _, err := folder.ReadProjectFile("big.txt", 256)
	if err != nil || len(got) != 256 {
		t.Fatalf("expected exact 256-byte read to succeed, got len=%d err=%v", len(got), err)
	}
}

func TestPluginSVGUseBombAndLRUBound(t *testing.T) {
	// P2 #12: SVG with >32 <use> elements rejected.
	var b strings.Builder
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><defs><path id="p" d="M0 0 L1 1"/></defs>`)
	for i := 0; i < 40; i++ {
		b.WriteString(`<use href="#p"/>`)
	}
	b.WriteString(`</svg>`)
	if _, err := icons.ParseSanitizedSVG([]byte(b.String())); err == nil {
		t.Fatalf("expected SVG with 40 <use> elements to be rejected")
	}

	// P2 #12: bounded LRU keeps at most maxPluginGutterSVGCacheEntries entries and preserves MRU.
	st := &pluginEditorState{}
	firstSVG := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><rect width="1" height="1"/></svg>`
	if _, err := st.cachedSanitizedSVG(firstSVG); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < maxPluginGutterSVGCacheEntries+20; i++ {
		svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><rect x="%d" width="1" height="1"/></svg>`, i)
		if _, err := st.cachedSanitizedSVG(svg); err != nil {
			t.Fatal(err)
		}
		// Keep touching firstSVG so LRU retains it while evicting older untouched entries.
		if i%50 == 0 {
			_, _ = st.cachedSanitizedSVG(firstSVG)
		}
	}
	if len(st.gutterSVGCache) != maxPluginGutterSVGCacheEntries {
		t.Fatalf("gutterSVGCache len = %d, want %d", len(st.gutterSVGCache), maxPluginGutterSVGCacheEntries)
	}
	firstSum := sha256.Sum256([]byte(firstSVG))
	if _, ok := st.gutterSVGCache[hex.EncodeToString(firstSum[:])]; !ok {
		t.Fatalf("expected recently touched firstSVG to remain in LRU cache")
	}
}

func TestPluginEditAggregationOverlapAndNegativeCoords(t *testing.T) {
	root := t.TempDir()
	absXML := filepath.Join(root, "src", "UserMapper.xml")

	// P1 #6: Relative and absolute paths referring to the same file are aggregated cleanly.
	edits, err := convertPluginLanguageEdits(root, map[string][]pluginapi.LanguageTextEdit{
		"src/UserMapper.xml": {{StartLine: 0, StartColumn: 0, EndLine: 0, EndColumn: 3, NewText: "foo"}},
		absXML:               {{StartLine: 2, StartColumn: 0, EndLine: 2, EndColumn: 3, NewText: "bar"}},
	})
	if err != nil {
		t.Fatalf("convertPluginLanguageEdits aggregation failed: %v", err)
	}
	if len(edits) != 1 || len(edits[0].Edits) != 2 {
		t.Fatalf("expected 1 aggregated file with 2 edits, got %+v", edits)
	}

	// P1 #6: Multi-line overlapping edits return ErrOverlappingEdits explicitly.
	base := []workspace.FileEdits{{
		Path: "src/UserMapper.xml",
		Edits: []workspace.TextEdit{{
			Start: workspace.Position{Line: 1, Column: 2},
			End:   workspace.Position{Line: 4, Column: 5},
			Text:  "A",
		}},
	}}
	extra := []workspace.FileEdits{{
		Path: "src/UserMapper.xml",
		Edits: []workspace.TextEdit{{
			Start: workspace.Position{Line: 3, Column: 0},
			End:   workspace.Position{Line: 6, Column: 1},
			Text:  "B",
		}},
	}}
	if _, err := workspace.MergeFileEditsStrict(base, extra); !errors.Is(err, workspace.ErrOverlappingEdits) {
		t.Fatalf("expected ErrOverlappingEdits for multi-line overlap, got %v", err)
	}

	// P2 #13: Negative edit coordinates rejected with fs.ErrInvalid instead of clamping.
	if _, err := convertPluginLanguageEdits(root, map[string][]pluginapi.LanguageTextEdit{
		"src/UserMapper.xml": {{StartLine: -1, StartColumn: 0, EndLine: 0, EndColumn: 1, NewText: "x"}},
	}); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("expected fs.ErrInvalid for negative StartLine, got %v", err)
	}

	// P2 #11: Navigation path restricts absolute paths to projectRoot and externalLibraryRoots.
	extLib := t.TempDir()
	allowedExt := filepath.Join(extLib, "pkg", "Dep.java")
	if got, err := resolvePluginNavigationPathWithRoots(root, []string{extLib}, allowedExt); err != nil || got != allowedExt {
		t.Fatalf("expected externalLibraryRoots path to be allowed, got %q err=%v", got, err)
	}
	disallowedAbs := filepath.Join(t.TempDir(), "outside.txt")
	if _, err := resolvePluginNavigationPathWithRoots(root, []string{extLib}, disallowedAbs); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("expected fs.ErrPermission for arbitrary external absolute path, got %v", err)
	}
}

func TestDefinitionHoverCachePreservesPluginSourceRange(t *testing.T) {
	nsgotest.Start(t, func(cx *core.Scope) core.Node {
		tab := &buffer{document: &document{version: core.NewSignal[uint64](cx, 1)}}
		w := &workbench{}
		word := baseeditor.Range{Start: baseeditor.Position{Line: 1, Column: 14}, End: baseeditor.Position{Line: 1, Column: 20}}
		pluginRange := baseeditor.Range{Start: baseeditor.Position{Line: 1, Column: 13}, End: baseeditor.Position{Line: 1, Column: 23}}
		w.cacheDefinitionHoverRange(tab, 1, word, pluginRange, true)
		_, cached, navigable, gotRange := w.beginDefinitionHover(tab, 1, word)
		if !cached || !navigable || gotRange != pluginRange {
			t.Errorf("cached hover = (cached=%v navigable=%v range=%+v), want (true, true, %+v)", cached, navigable, gotRange, pluginRange)
		}
		return core.View{}
	})
}

func TestMybatisXPhase1HostServicesEndToEndHeadless(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	// Plugin activates strictly via onWorkspaceContains:**/*Mapper.xml (NOT onStartup!).
	pkgBytes := buildPhase1SignedPluginPackage(
		t, "acme.mxhost", "acme", "Acme MybatisX Fixture", "1.0.0",
		"onWorkspaceContains:**/*Mapper.xml", priv,
	)

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, ".gitignore", "target/\n")
	writeSearchFixture(t, root, "src/UserMapper.java", "interface UserMapper {\n  void selectById();\n}\n")
	writeSearchFixture(t, root, "src/UserMapper.xml", "<mapper namespace=\"UserMapper\">\n  <select id=\"selectById\">SELECT 1</select>\n</mapper>\n")
	writeSearchFixture(t, root, "target/SkipMapper.xml", "<mapper/>\n")
	writeSearchFixture(t, root, "empty.txt", "")

	var w *workbench
	pluginRoot := filepath.Join(t.TempDir(), "plugins")
	t.Cleanup(func() { _ = plugins.RemoveReadOnlyTree(pluginRoot) })
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		// Start UNTRUSTED (Restricted Mode) first to verify applyWorkspaceEdit refusal.
		w.setProjectTrust(root, false, false)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 740))

	// Install plugin BEFORE opening project (so onWorkspaceContains triggers on project open).
	app.Post(func() {
		w.plugins.resetRoot(pluginRoot, plugins.TrustPolicy{
			PublisherKeys: map[string][]ed25519.PublicKey{"acme": {pub}},
		})
		if _, err := w.plugins.manager.InstallPackageBytes(context.Background(), pkgBytes, plugins.SourceLocal, false); err != nil {
			t.Errorf("InstallPackageBytes failed: %v", err)
			return
		}
		w.openProject(root)
	})
	app.WaitFor("id:folder-entries >> text:src", uiWait)

	// 1. TriggerWorkspace activated the plugin automatically on project open!
	app.WaitFor("id:plugin-status.p1.activated", uiWait)

	invokeExt := func(method string, payload any) ([]byte, error) {
		var (
			out  []byte
			err  error
			done bool
		)
		app.Post(func() {
			defer func() { done = true }()
			ext := findLoadedExtension(w.plugins.host, "acme.mxhost")
			if ext == nil {
				err = fmt.Errorf("extension acme.mxhost not loaded")
				return
			}
			var in []byte
			if payload != nil {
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

	// 2. Open UserMapper.xml and edit in memory to verify workspace.info, readFile(prefer_buffer), max_bytes error.
	app.Post(func() {
		w.openFile(w.project.Get().root, filepath.FromSlash("src/UserMapper.xml"), false)
	})
	app.WaitUntil(uiWait, func() bool {
		b := w.active.Get()
		return b != nil && filepath.ToSlash(b.path.Get()) == "src/UserMapper.xml"
	})
	// Mutate in-memory buffer without saving to disk.
	app.Post(func() {
		b := w.active.Get()
		w.editorChanged(b, "<mapper namespace=\"UserMapper\">\n  <select id=\"selectById\">SELECT 42</select>\n</mapper>\n")
	})

	// workspace.info
	rawInfo, err := invokeExt("ws.info", nil)
	if err != nil {
		t.Fatalf("ws.info failed: %v", err)
	}
	var wsInfo pluginapi.WorkspaceInfoResponse
	if err := json.Unmarshal(rawInfo, &wsInfo); err != nil {
		t.Fatalf("unmarshal ws.info: %v", err)
	}
	if !wsInfo.HasProject || wsInfo.Trusted || len(wsInfo.OpenDocuments) != 1 || wsInfo.OpenDocuments[0].Path != "src/UserMapper.xml" || !wsInfo.OpenDocuments[0].Dirty {
		t.Fatalf("unexpected ws.info: %+v", wsInfo)
	}

	// workspace.findFiles respects .gitignore and globs.
	rawFind, err := invokeExt("ws.findFiles", pluginapi.WorkspaceFindFilesRequest{
		IncludeGlobs: []string{"**/*.xml"},
		MaxResults:   10,
	})
	if err != nil {
		t.Fatalf("ws.findFiles failed: %v", err)
	}
	var findResp pluginapi.WorkspaceFindFilesResponse
	if err := json.Unmarshal(rawFind, &findResp); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(findResp.Files, []string{"src/UserMapper.xml"}) {
		t.Fatalf("ws.findFiles = %v, want [src/UserMapper.xml]", findResp.Files)
	}

	// workspace.readFile prefer_buffer returns dirty in-memory text; prefer_buffer=false reads disk.
	rawBufRead, err := invokeExt("ws.readFile", pluginapi.WorkspaceReadFileRequest{
		Path:         "src/UserMapper.xml",
		PreferBuffer: true,
	})
	if err != nil {
		t.Fatalf("ws.readFile prefer_buffer failed: %v", err)
	}
	var bufRead pluginapi.WorkspaceReadFileResponse
	_ = json.Unmarshal(rawBufRead, &bufRead)
	if !bufRead.FromBuffer || !strings.Contains(bufRead.Text, "SELECT 42") {
		t.Fatalf("expected buffer text SELECT 42, got %+v", bufRead)
	}
	// Contract Point 3 on buffer read: MaxBytes exceeded must error, not truncate.
	if _, err := invokeExt("ws.readFile", pluginapi.WorkspaceReadFileRequest{
		Path:         "src/UserMapper.xml",
		PreferBuffer: true,
		MaxBytes:     10,
	}); err == nil {
		t.Fatalf("expected error when prefer_buffer text exceeds max_bytes")
	}
	// P0 #2: math.MaxInt max_bytes rejected on ws.readFile (prevents overflow/OOM).
	if _, err := invokeExt("ws.readFile", pluginapi.WorkspaceReadFileRequest{
		Path:         "src/UserMapper.xml",
		PreferBuffer: false,
		MaxBytes:     math.MaxInt,
	}); err == nil {
		t.Fatalf("expected error for math.MaxInt max_bytes in ws.readFile")
	}
	rawDiskRead, err := invokeExt("ws.readFile", pluginapi.WorkspaceReadFileRequest{
		Path:         "src/UserMapper.xml",
		PreferBuffer: false,
	})
	if err != nil {
		t.Fatalf("ws.readFile disk failed: %v", err)
	}
	var diskRead pluginapi.WorkspaceReadFileResponse
	_ = json.Unmarshal(rawDiskRead, &diskRead)
	if diskRead.FromBuffer || !strings.Contains(diskRead.Text, "SELECT 1") {
		t.Fatalf("expected disk text SELECT 1, got %+v", diskRead)
	}
	// Path traversal via workspace.readFile must fail.
	if _, err := invokeExt("ws.readFile", pluginapi.WorkspaceReadFileRequest{Path: "../outside.txt"}); err == nil {
		t.Fatalf("expected traversal rejection in ws.readFile")
	}

	// 3. Restricted Mode strictly refuses applyWorkspaceEdit!
	if _, err := invokeExt("ws.applyEdit", pluginapi.ApplyWorkspaceEditRequest{
		Title: "Create in Restricted Mode",
		CreateFiles: []pluginapi.WorkspaceCreateFile{
			{Path: "src/Blocked.xml", Text: "<blocked/>"},
		},
	}); err == nil {
		t.Fatalf("expected applyWorkspaceEdit to be refused in Restricted Mode")
	}
	if _, statErr := os.Stat(filepath.Join(root, "src/Blocked.xml")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("Restricted Mode created file on disk unexpectedly")
	}

	// Now trust the project and verify applyWorkspaceEdit (create + overwriteIfEmpty + edit + undo).
	app.Post(func() {
		w.setProjectTrust(root, true, false)
		w.project.Get().trusted.Set(true)
	})
	rawEdit, err := invokeExt("ws.applyEdit", pluginapi.ApplyWorkspaceEditRequest{
		Title: "MybatisX Sync",
		CreateFiles: []pluginapi.WorkspaceCreateFile{
			{Path: "src/NewMapper.xml", Text: "<mapper/>\n"},
			{Path: "empty.txt", Text: "filled\n", OverwriteIfEmpty: true},
		},
		Edits: map[string][]pluginapi.LanguageTextEdit{
			"src/UserMapper.java": {{StartLine: 1, StartColumn: 7, EndLine: 1, EndColumn: 17, NewText: "findById"}},
		},
	})
	if err != nil {
		t.Fatalf("trusted ws.applyEdit failed: %v", err)
	}
	var editResp pluginapi.ApplyWorkspaceEditResponse
	_ = json.Unmarshal(rawEdit, &editResp)
	if !editResp.Applied || !slices.Equal(editResp.CreatedFiles, []string{"src/NewMapper.xml"}) {
		t.Fatalf("unexpected editResp: %+v", editResp)
	}
	javaBytes, _ := os.ReadFile(filepath.Join(root, "src/UserMapper.java"))
	if !strings.Contains(string(javaBytes), "void findById();") {
		t.Fatalf("expected UserMapper.java to be edited, got %q", string(javaBytes))
	}
	emptyBytes, _ := os.ReadFile(filepath.Join(root, "empty.txt"))
	if string(emptyBytes) != "filled\n" {
		t.Fatalf("expected empty.txt to be overwritten, got %q", string(emptyBytes))
	}
	// Restore UserMapper.java and empty.txt via Refactor Undo to verify undo wiring (including OverwriteIfEmpty)!
	app.Post(func() {
		if w.project.Get().refactorUndo.Get() == nil {
			t.Errorf("expected tree.refactorUndo to be recorded")
			return
		}
		w.runAction(undoRefactoringID)
	})
	app.WaitUntil(uiWait, func() bool {
		b, _ := os.ReadFile(filepath.Join(root, "src/UserMapper.java"))
		e, _ := os.ReadFile(filepath.Join(root, "empty.txt"))
		return strings.Contains(string(b), "void selectById();") && len(e) == 0
	})

	// P1 #5: OverwriteIfEmpty rollback truncates overwritten empty file back to empty when a later create fails.
	if _, err := invokeExt("ws.applyEdit", pluginapi.ApplyWorkspaceEditRequest{
		Title: "Rollback OverwriteIfEmpty",
		CreateFiles: []pluginapi.WorkspaceCreateFile{
			{Path: "empty.txt", Text: "should-rollback\n", OverwriteIfEmpty: true},
			{Path: "src/UserMapper.java", Text: "already-exists-conflict", OverwriteIfEmpty: false},
		},
	}); err == nil {
		t.Fatalf("expected second CreateFiles entry to fail on existing UserMapper.java")
	}
	if rolledBack, _ := os.ReadFile(filepath.Join(root, "empty.txt")); len(rolledBack) != 0 {
		t.Fatalf("expected empty.txt to be truncated back to 0 bytes on rollback, got %q", string(rolledBack))
	}

	// workspace.subscribeEvents received debounced document_changed / project_opened / active_changed!
	app.WaitFor("id:plugin-status.p1.ws.events", uiWait)

	// 4. editor.v1 setGutterMarkers: malicious SVG rejected, valid SVG cached, Contract Point 2 no handle accumulation!
	if _, err := invokeExt("ed.setGutter", pluginapi.SetGutterMarkersRequest{
		Namespace: "mybatisx",
		Path:      "src/UserMapper.java",
		Markers: []pluginapi.GutterMarker{{
			ID:      "evil",
			Line:    1,
			IconSVG: `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`,
		}},
	}); err == nil {
		t.Fatalf("expected malicious SVG in setGutterMarkers to be rejected")
	}

	validSVG := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><circle cx="8" cy="8" r="6" fill="#d9534f"/></svg>`
	for i := 0; i < 5; i++ {
		if _, err := invokeExt("ed.setGutter", pluginapi.SetGutterMarkersRequest{
			Namespace: "mybatisx",
			Path:      "src/UserMapper.java",
			Markers: []pluginapi.GutterMarker{{
				ID:      fmt.Sprintf("nav-%d", i),
				Line:    1,
				IconSVG: validSVG,
				Tooltip: "Go to XML statement",
				Targets: []pluginapi.EditorLocation{{Path: "src/UserMapper.xml", Line: 1, Column: 2}},
			}},
		}); err != nil {
			t.Fatalf("setGutterMarkers iteration %d failed: %v", i, err)
		}
	}
	app.Post(func() {
		if len(w.plugins.editor.gutterMarkers) != 1 {
			t.Errorf("expected 1 idempotent gutterMarkers slot, got %d", len(w.plugins.editor.gutterMarkers))
		}
		if w.plugins.editor.gutterBoundHandles != 1 {
			t.Errorf("expected 1 bound handle across 5 repeated callback-free updates, got %d", w.plugins.editor.gutterBoundHandles)
		}
		if len(w.plugins.editor.gutterSVGCache) != 1 {
			t.Errorf("expected 1 cached SVG, got %d", len(w.plugins.editor.gutterSVGCache))
		}
	})

	// Overwrite with callback v1 then callback v2, then update markers 3 times WITHOUT passing a new callback
	// -> handle count must NOT grow on subsequent updates, and clicking must still invoke v2!
	if _, err := invokeExt("ed.setGutterClickV1", pluginapi.SetGutterMarkersRequest{
		Namespace: "mybatisx",
		Path:      "src/UserMapper.xml",
		Markers:   []pluginapi.GutterMarker{{ID: "cb-m", Line: 1, IconSVG: validSVG, Tooltip: "XML->Java"}},
	}); err != nil {
		t.Fatalf("setGutterClickV1 failed: %v", err)
	}
	if _, err := invokeExt("ed.setGutterClickV2", pluginapi.SetGutterMarkersRequest{
		Namespace: "mybatisx",
		Path:      "src/UserMapper.xml",
		Markers:   []pluginapi.GutterMarker{{ID: "cb-m", Line: 1, IconSVG: validSVG, Tooltip: "XML->Java"}},
	}); err != nil {
		t.Fatalf("setGutterClickV2 failed: %v", err)
	}
	var handlesAfterV2 int
	app.Post(func() { handlesAfterV2 = w.plugins.editor.gutterBoundHandles })
	app.WaitUntil(uiWait, func() bool { return handlesAfterV2 > 0 })
	for i := 0; i < 3; i++ {
		if _, err := invokeExt("ed.setGutter", pluginapi.SetGutterMarkersRequest{
			Namespace: "mybatisx",
			Path:      "src/UserMapper.xml",
			Markers:   []pluginapi.GutterMarker{{ID: fmt.Sprintf("cb-m-%d", i), Line: 1, IconSVG: validSVG, Tooltip: "XML->Java updated"}},
		}); err != nil {
			t.Fatalf("callback-reusing setGutterMarkers %d failed: %v", i, err)
		}
	}
	app.Post(func() {
		if w.plugins.editor.gutterBoundHandles != handlesAfterV2 {
			t.Errorf("expected zero new handles when updating callback-bearing slot without new callback: got %d, want %d", w.plugins.editor.gutterBoundHandles, handlesAfterV2)
		}
		key := "acme.mxhost\x00mybatisx\x00src/UserMapper.xml"
		set := w.plugins.editor.gutterMarkers[key]
		if set == nil || len(set.markers) != 1 || set.cb == nil {
			t.Errorf("expected single marker set preserving v2 callback")
			return
		}
		ev, _ := json.Marshal(pluginapi.GutterMarkerClickEvent{
			Namespace: set.namespace,
			Path:      set.path,
			MarkerID:  set.markers[0].id,
			Line:      set.markers[0].line,
		})
		_, _ = set.cb.Invoke(ev)
	})
	app.WaitFor("id:plugin-status.p1.gutter.click", uiWait)
	if got := app.Find("id:plugin-status.p1.gutter.click").Text; got != "CLICK-NEW:1" {
		t.Fatalf("expected gutter click status CLICK-NEW:1, got %q", got)
	}

	// 5. editor.v1 openLocation and showLocations (title + dialog-already-open returns Shown:false).
	if _, err := invokeExt("ed.openLocation", pluginapi.OpenLocationRequest{
		Path:   "src/UserMapper.java",
		Line:   1,
		Column: 7,
		Focus:  true,
	}); err != nil {
		t.Fatalf("ed.openLocation failed: %v", err)
	}
	app.WaitUntil(uiWait, func() bool {
		b := w.active.Get()
		return b != nil && filepath.ToSlash(b.path.Get()) == "src/UserMapper.java"
	})

	rawShow1, err := invokeExt("ed.showLocations", pluginapi.ShowLocationsRequest{
		Title: "Mapper targets",
		Locations: []pluginapi.EditorLocation{
			{Path: "src/UserMapper.java", Line: 0, Column: 2, EndLine: 0, EndColumn: 12},
			{Path: "src/UserMapper.xml", Line: 1, Column: 2, EndLine: 1, EndColumn: 20},
		},
	})
	if err != nil {
		t.Fatalf("ed.showLocations failed: %v", err)
	}
	var showResp1 pluginapi.ShowLocationsResponse
	_ = json.Unmarshal(rawShow1, &showResp1)
	if !showResp1.Shown {
		t.Fatalf("expected first showLocations to return Shown=true")
	}
	app.WaitUntil(uiWait, func() bool {
		return w.openDialog.Get() == findActionID && w.actionSearch != nil &&
			len(w.actionSearch.locations) == 2 && w.actionSearch.title == "Mapper targets"
	})
	// P2 #11: While dialog is already open, a second showLocations must report Shown=false.
	rawShow2, err := invokeExt("ed.showLocations", pluginapi.ShowLocationsRequest{
		Title: "Blocked while open",
		Locations: []pluginapi.EditorLocation{
			{Path: "src/UserMapper.java", Line: 0, Column: 2},
			{Path: "src/UserMapper.xml", Line: 1, Column: 2},
		},
	})
	if err != nil {
		t.Fatalf("second showLocations failed: %v", err)
	}
	var showResp2 pluginapi.ShowLocationsResponse
	_ = json.Unmarshal(rawShow2, &showResp2)
	if showResp2.Shown {
		t.Fatalf("expected second showLocations while dialog open to return Shown=false")
	}
	app.Post(func() {
		w.actionSearch = nil
		w.openDialog.Set("")
	})

	// 6. Dual-path languages.v1 verification (Fallback XML path + Unified LSP Java path without external LSP installed!):
	// 6a. Fallback Definition (XML -> Java, EndLine == 0 range!).
	app.Post(func() {
		w.openFile(w.project.Get().root, filepath.FromSlash("src/UserMapper.xml"), false)
	})
	app.WaitUntil(uiWait, func() bool {
		b := w.active.Get()
		return b != nil && filepath.ToSlash(b.path.Get()) == "src/UserMapper.xml"
	})
	app.Post(func() {
		b := w.active.Get()
		w.fallbackGoToDeclarationAt(w.project.Get(), b, baseeditor.Position{Line: 1, Column: 15}, true)
	})
	app.WaitUntil(uiWait, func() bool {
		b := w.active.Get()
		return b != nil && filepath.ToSlash(b.path.Get()) == "src/UserMapper.java"
	})

	// 6b. Unified LSP Definition (Java -> XML, even without jdtls installed!).
	app.Post(func() {
		b := w.active.Get()
		w.lspGoToDeclarationAt(w.project.Get(), b, baseeditor.Position{Line: 1, Column: 8}, true)
	})
	app.WaitUntil(uiWait, func() bool {
		b := w.active.Get()
		return b != nil && filepath.ToSlash(b.path.Get()) == "src/UserMapper.xml"
	})

	// 6c. Fallback Completion (XML) & Unified LSP Completion (Java) in background goroutine.
	app.Post(func() {
		b := w.active.Get()
		b.editorFocus.Set(true)
		pos := baseeditor.Position{Line: 1, Column: 2}
		b.caret.Set(pos)
		w.liveTemplateCompletion(b, baseeditor.CompletionRequest{
			Position: pos,
			Query:    "select",
			Trigger:  baseeditor.CompletionInvoked,
		})
	})
	app.WaitUntil(uiWait, func() bool {
		b := w.active.Get()
		if b == nil {
			return false
		}
		// Either popup populated or single-item auto-applied into buffer text.
		if comp := b.completion.Get(); comp != nil {
			return slices.ContainsFunc(comp.items, func(it baseeditor.CompletionItem) bool { return it.Label == "selectByUserId" })
		}
		return strings.Contains(b.text, "selectByUserId")
	})

	// Trigger characters merged for xml.
	app.Post(func() {
		triggers := w.mergedCompletionTriggerChars("xml", []string{"."})
		if !slices.Contains(triggers, "#") || !slices.Contains(triggers, "{") {
			t.Errorf("expected merged trigger chars to include # and {, got %v", triggers)
		}
	})

	// Unified LSP Completion on Java without jdtls.
	app.Post(func() {
		w.openFile(w.project.Get().root, filepath.FromSlash("src/UserMapper.java"), false)
	})
	app.WaitUntil(uiWait, func() bool {
		b := w.active.Get()
		return b != nil && filepath.ToSlash(b.path.Get()) == "src/UserMapper.java"
	})
	app.Post(func() {
		b := w.active.Get()
		b.editorFocus.Set(true)
		w.pane.Set("editor")
		// Enable KeepSingle so completion popup stays observable cleanly.
		w.completionPreferences.Update(func(p completionPreferences) completionPreferences {
			p.KeepSingle = true
			return p
		})
		pos := baseeditor.Position{Line: 1, Column: 2}
		b.caret.Set(pos)
		w.lspCompletion(b, baseeditor.CompletionRequest{
			Position: pos,
			Query:    "select",
			Trigger:  baseeditor.CompletionInvoked,
		})
	})
	app.WaitUntil(uiWait, func() bool {
		b := w.active.Get()
		if b == nil {
			return false
		}
		comp := b.completion.Get()
		return comp != nil && slices.ContainsFunc(comp.items, func(it baseeditor.CompletionItem) bool { return it.Label == "selectByUserId" })
	})

	// 6d. Code Action Providers: stale-version rejection (P1 #7) + valid execute creating src/GeneratedMapper.xml.
	var providedActions []resolvedPluginCodeAction
	app.Post(func() {
		b := w.active.Get()
		providers := w.matchingPluginCodeActionProviders(b.fileType, nil)
		providedActions = invokePluginCodeActionProviders(context.Background(), w.cx, true, nil, providers, pluginapi.CodeActionProviderRequest{
			Path:       "src/UserMapper.java",
			LanguageID: b.fileType,
			Text:       b.text,
		}, nil)
		if len(providedActions) != 2 {
			t.Errorf("expected 2 plugin code actions, got %d", len(providedActions))
			return
		}
		// P1 #7: Trigger execute then immediately mutate document version -> stale edit must be skipped!
		w.applyPluginCodeAction(w.project.Get(), b, providedActions[1])
		b.version.Update(func(v uint64) uint64 { return v + 1 })
	})
	app.Settle()
	if _, statErr := os.Stat(filepath.Join(root, "src/GeneratedMapper.xml")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected stale CodeAction execute to be skipped after document version changed")
	}
	// Now execute without changing version -> src/GeneratedMapper.xml is created!
	app.Post(func() {
		b := w.active.Get()
		w.applyPluginCodeAction(w.project.Get(), b, providedActions[1])
	})
	app.WaitUntil(uiWait, func() bool {
		_, err := os.Stat(filepath.Join(root, "src/GeneratedMapper.xml"))
		return err == nil
	})

	// P0 #1: Verify concurrent background provider calls serialize strictly on the NSGo engine goroutine (max concurrency == 1)!
	pluginEngineCallbackMaxConc.Store(0)
	var defProviders []pluginDefinitionProvider
	app.Post(func() { defProviders = w.matchingPluginDefinitionProviders("java") })
	app.WaitUntil(uiWait, func() bool { return len(defProviders) == 1 })
	bgDone := make(chan int, 4)
	for i := 0; i < 4; i++ {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			locs, _, _ := invokePluginDefinitionProviders(ctx, w.cx, false, nil, root, nil, defProviders, pluginapi.DefinitionProviderRequest{
				Path:       "src/UserMapper.java",
				LanguageID: "java",
				Line:       1,
				Column:     8,
			})
			bgDone <- len(locs)
		}()
	}
	received := 0
	app.WaitUntil(uiWait, func() bool {
		for {
			select {
			case n := <-bgDone:
				if n != 1 {
					t.Errorf("expected 1 location from concurrent engine-dispatched definition call, got %d", n)
				}
				received++
			default:
				return received == 4
			}
		}
	})
	if maxConc := pluginEngineCallbackMaxConc.Load(); maxConc != 1 {
		t.Fatalf("expected strictly serial engine-thread callback invocation (maxConc=1), got %d", maxConc)
	}

	// 6e. Rename Provider Mode=="augment" merges plugin XML edits with host Java edits into one refactorPlan!
	app.Post(func() {
		tree := w.project.Get()
		providers := w.matchingPluginRenameProviders("java")
		replaceEdits, augmentEdits, hasReplace, renErr := invokePluginRenameProvidersBackground(
			context.Background(), w.cx, true, nil, tree.root.Path, providers,
			pluginapi.RenameProviderRequest{
				Path:       "src/UserMapper.java",
				LanguageID: "java",
				Line:       1,
				Column:     7,
				NewName:    "findById",
			},
		)
		if renErr != nil || hasReplace || len(replaceEdits) != 0 || len(augmentEdits) != 1 {
			t.Errorf("unexpected augment rename result: replace=%v augment=%v hasReplace=%v err=%v", replaceEdits, augmentEdits, hasReplace, renErr)
			return
		}
		// Simulate LSP returning Java edit and merging with plugin augment XML edit via MergeFileEditsStrict.
		lspJavaEdits := []workspace.FileEdits{{
			Path: filepath.FromSlash("src/UserMapper.java"),
			Edits: []workspace.TextEdit{{
				Start: workspace.Position{Line: 1, Column: 7},
				End:   workspace.Position{Line: 1, Column: 17},
				Text:  "findById",
			}},
		}}
		merged, err := workspace.MergeFileEditsStrict(lspJavaEdits, augmentEdits)
		if err != nil || len(merged) != 2 {
			t.Errorf("expected merged refactor edits across 2 files (Java + XML), got %d err=%v", len(merged), err)
			return
		}
		plan, err := readRefactorPlan(context.Background(), tree.root, w.refactorSources(), merged, "")
		if err != nil {
			t.Errorf("readRefactorPlan failed: %v", err)
			return
		}
		if len(plan.files) != 2 {
			t.Errorf("expected 2 files in unified refactorPlan, got %d", len(plan.files))
		}
	})

	// P2 #12: Once the onWorkspaceContains plugin is active, HasPendingWorkspaceTrigger returns false.
	app.Post(func() {
		if w.plugins.manager.HasPendingWorkspaceTrigger() {
			t.Errorf("expected HasPendingWorkspaceTrigger() == false after plugin is already active")
		}
	})

	// 7. Plugin deactivation cleans up ALL Phase 1 resources!
	app.Post(func() {
		if err := w.plugins.manager.Disable("acme.mxhost"); err != nil {
			t.Errorf("Disable failed: %v", err)
		}
	})
	app.WaitUntil(uiWait, func() bool {
		return len(w.plugins.workspace.subs) == 0 &&
			len(w.plugins.editor.gutterMarkers) == 0 &&
			len(w.plugins.ext.definitionProviders) == 0 &&
			len(w.plugins.ext.completionProviders) == 0 &&
			len(w.plugins.ext.codeActionProviders) == 0 &&
			len(w.plugins.ext.renameProviders) == 0
	})
}

func TestWorkspaceEventDebounceCleanupOnDeactivateAndDocClose(t *testing.T) {
	ws := newPluginWorkspaceState()
	ws.debounceMu.Lock()
	subFired := false
	docFired := false
	ws.debounceTimers["1:doc1"] = time.AfterFunc(50*time.Millisecond, func() { subFired = true })
	ws.debounceTimers["2:doc2"] = time.AfterFunc(50*time.Millisecond, func() { docFired = true })
	ws.debounceMu.Unlock()
	ws.stopTimersForSub(1)
	ws.stopTimersForDoc("doc2")
	time.Sleep(80 * time.Millisecond)
	if subFired {
		t.Fatalf("expected debounced timer to be cancelled by stopTimersForSub")
	}
	if docFired {
		t.Fatalf("expected debounced timer to be cancelled by stopTimersForDoc on document close")
	}
}
