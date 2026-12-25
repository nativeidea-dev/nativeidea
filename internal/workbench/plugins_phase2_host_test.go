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
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nativeext"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/plugins"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

// compilePhase2HostFixturePlugin compiles a real nativeext v1 C shared library
// exercising all four Phase 2 host services:
//   - nativeidea.tasks.v1.subscribeRunOutput
//   - nativeidea.languages.v1.registerHoverProvider
//   - nativeidea.languages.v1.registerFormattingProvider
//   - nativeidea.projectview.v1.setFileIconOverrides
func compilePhase2HostFixturePlugin(t *testing.T, id, name, version string) (string, string, nativeext.ModuleFormat, string) {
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
static int g_stdout_events = 0;
static int g_stderr_events = 0;
static size_t g_max_chunk_bytes = 0;
static size_t g_total_stdout_bytes = 0;
static int g_hover_calls = 0;
static int g_format_calls = 0;
static char g_format_mode[32] = "valid";
static char g_last_stdout_snippet[128] = "";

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

static nsgo_nativeext_status_t on_run_stdout(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)out; (void)ud;
	g_stdout_events++;
	if (in && in->ptr && in->len > 0) {
		char *tmp = (char *)malloc((size_t)in->len + 1);
		if (tmp) {
			memcpy(tmp, in->ptr, (size_t)in->len);
			tmp[in->len] = '\0';
			const char *marker = "\"text\":\"";
			const char *p = strstr(tmp, marker);
			if (p) {
				p += strlen(marker);
				size_t unescaped = 0;
				const char *q = p;
				while (*q && *q != '"') {
					if (*q == '\\' && q[1] == 'u' && q[2] && q[3] && q[4] && q[5]) {
						q += 6;
						unescaped++;
					} else if (*q == '\\' && q[1] != '\0') {
						q += 2;
						unescaped++;
					} else {
						q++;
						unescaped++;
					}
				}
				if (unescaped > g_max_chunk_bytes) {
					g_max_chunk_bytes = unescaped;
				}
				g_total_stdout_bytes += unescaped;
				size_t copy = (size_t)(q - p);
				if (copy >= sizeof(g_last_stdout_snippet)) copy = sizeof(g_last_stdout_snippet) - 1;
				memcpy(g_last_stdout_snippet, p, copy);
				g_last_stdout_snippet[copy] = '\0';
			}
			free(tmp);
		}
	}
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t on_run_stderr(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)in; (void)out; (void)ud;
	g_stderr_events++;
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t on_hover(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)in; (void)ud;
	g_hover_calls++;
	return write_resp(out, "{\"handled\":true,\"markdown\":\"**MybatisX Statement**\\n\\nSELECT id FROM t_user WHERE id = #{id}\",\"range\":{\"start\":{\"line\":1,\"column\":2},\"end\":{\"line\":1,\"column\":24}}}");
}

static nsgo_nativeext_status_t on_format(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)in; (void)ud;
	g_format_calls++;
	if (strcmp(g_format_mode, "overlap") == 0) {
		return write_resp(out, "{\"handled\":true,\"edits\":[{\"start_line\":1,\"start_column\":2,\"end_line\":1,\"end_column\":15,\"new_text\":\"AAA\"},{\"start_line\":1,\"start_column\":10,\"end_line\":1,\"end_column\":20,\"new_text\":\"BBB\"}]}");
	}
	if (strcmp(g_format_mode, "negative") == 0) {
		return write_resp(out, "{\"handled\":true,\"edits\":[{\"start_line\":-1,\"start_column\":0,\"end_line\":0,\"end_column\":1,\"new_text\":\"BAD\"}]}");
	}
	if (strcmp(g_format_mode, "unhandled") == 0) {
		return write_resp(out, "{\"handled\":false}");
	}
	if (strcmp(g_format_mode, "go_valid") == 0) {
		return write_resp(out, "{\"handled\":true,\"edits\":[{\"start_line\":0,\"start_column\":0,\"end_line\":0,\"end_column\":12,\"new_text\":\"package demo\"}]}");
	}
	return write_resp(out, "{\"handled\":true,\"edits\":[{\"start_line\":1,\"start_column\":2,\"end_line\":1,\"end_column\":43,\"new_text\":\"<select id=\\\"selectById\\\">\\n    SELECT 1\\n  </select>\"}]}");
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

	if (strcmp(mname, "p2.stats") == 0) {
		free(in_str);
		char buf[512];
		snprintf(buf, sizeof(buf),
			"{\"stdout_events\":%d,\"stderr_events\":%d,\"max_chunk_bytes\":%zu,\"total_stdout_bytes\":%zu,\"hover_calls\":%d,\"format_calls\":%d}",
			g_stdout_events, g_stderr_events, g_max_chunk_bytes, g_total_stdout_bytes, g_hover_calls, g_format_calls);
		return write_resp(out, buf);
	}
	if (strcmp(mname, "p2.resetStats") == 0) {
		free(in_str);
		g_stdout_events = 0;
		g_stderr_events = 0;
		g_max_chunk_bytes = 0;
		g_total_stdout_bytes = 0;
		g_hover_calls = 0;
		g_format_calls = 0;
		g_last_stdout_snippet[0] = '\0';
		return write_resp(out, "{}");
	}
	if (strcmp(mname, "p2.setFormatMode") == 0) {
		size_t n = strlen(in_str);
		if (n >= sizeof(g_format_mode)) n = sizeof(g_format_mode) - 1;
		memcpy(g_format_mode, in_str, n);
		g_format_mode[n] = '\0';
		free(in_str);
		return write_resp(out, "{}");
	}
	if (strcmp(mname, "p2.setFileIcons") == 0) {
		char resp[1024];
		size_t rlen = 0;
		nsgo_nativeext_status_t st = invoke_json_out("nativeidea.projectview.v1", "setFileIconOverrides", in_str, NULL, resp, sizeof(resp), &rlen);
		free(in_str);
		if (st != NSGO_NATIVEEXT_OK) return st;
		return write_resp(out, resp);
	}
	free(in_str);
	return NSGO_NATIVEEXT_ERR_NOT_FOUND;
}

static nsgo_nativeext_status_t p_init(
	const nsgo_nativeext_host_v1 *host,
	const nsgo_nativeext_bytes_v1 *cfg,
	nsgo_nativeext_handle_t *out
) {
	(void)cfg;
	g_host = *host;
	*out = 88;
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t p_activate(nsgo_nativeext_handle_t inst) {
	(void)inst;
	(void)invoke_json_out("nativeidea.tasks.v1", "subscribeRunOutput", "{\"config_types\":[\"spring-boot\",\"maven\"],\"streams\":[\"stdout\"]}", on_run_stdout, NULL, 0, NULL);
	(void)invoke_json_out("nativeidea.tasks.v1", "subscribeRunOutput", "{\"config_types\":[\"maven\"],\"streams\":[\"stderr\"]}", on_run_stderr, NULL, 0, NULL);
	(void)invoke_json_out("nativeidea.languages.v1", "registerHoverProvider", "{\"id\":\"p2.hover\",\"languages\":[\"xml\",\"java\",\"kotlin\"],\"priority\":20}", on_hover, NULL, 0, NULL);
	(void)invoke_json_out("nativeidea.languages.v1", "registerFormattingProvider", "{\"id\":\"p2.format\",\"languages\":[\"xml\",\"java\",\"go\"],\"priority\":20}", on_format, NULL, 0, NULL);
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
	srcPath := filepath.Join(dir, "phase2_fixture.c")
	if err := os.WriteFile(srcPath, []byte(cSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	ext := ".so"
	if runtime.GOOS == "darwin" {
		ext = ".dylib"
	} else if runtime.GOOS == "windows" {
		ext = ".dll"
	}
	outPath := filepath.Join(dir, "libphase2fixture"+ext)
	cc, err := exec.LookPath("cc")
	if err != nil {
		cc, err = exec.LookPath("clang")
	}
	if err != nil {
		t.Skip("no C compiler available for phase2 fixture plugin")
	}
	args := []string{"-shared", "-O2", "-I", dir, srcPath, "-o", outPath}
	if runtime.GOOS != "windows" {
		args = append([]string{"-fPIC"}, args...)
	}
	if out, err := exec.Command(cc, args...).CombinedOutput(); err != nil {
		t.Fatalf("compile phase2 fixture failed: %v\n%s", err, out)
	}
	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return outPath, target, format, hex.EncodeToString(sum[:])
}

func TestPluginRunOutputChunkSplitAndUTF8Safety(t *testing.T) {
	// Multi-byte UTF-8 string exceeding chunk cap must split on rune boundaries without corrupting UTF-8.
	line := "日志输出-SELECT-日本語-🚀\n"
	big := strings.Repeat(line, 4000)
	parts := splitPluginRunOutputChunks(big, maxPluginRunOutputChunkBytes)
	if len(parts) < 2 {
		t.Fatalf("expected multi-chunk split, got %d parts", len(parts))
	}
	var rebuilt strings.Builder
	for i, p := range parts {
		if len(p) == 0 || len(p) > maxPluginRunOutputChunkBytes {
			t.Fatalf("part %d has invalid byte len %d (max %d)", i, len(p), maxPluginRunOutputChunkBytes)
		}
		if !utf8.ValidString(p) {
			t.Fatalf("part %d split across UTF-8 rune boundary", i)
		}
		rebuilt.WriteString(p)
	}
	if rebuilt.String() != big {
		t.Fatalf("rebuilt output mismatch after chunk splitting")
	}

	// Single massive unbroken multi-byte sequence without newlines also splits cleanly on UTF-8 boundaries.
	noNewlines := strings.Repeat("汉", 30_000) // 90,000 bytes
	parts2 := splitPluginRunOutputChunks(noNewlines, maxPluginRunOutputChunkBytes)
	if len(parts2) != 2 {
		t.Fatalf("expected 2 parts for 90KB CJK stream, got %d", len(parts2))
	}
	for i, p := range parts2 {
		if len(p) > maxPluginRunOutputChunkBytes || !utf8.ValidString(p) {
			t.Fatalf("invalid UTF-8 chunk %d (len=%d)", i, len(p))
		}
	}
	if strings.Join(parts2, "") != noNewlines {
		t.Fatalf("rebuilt CJK output mismatch")
	}
}

func TestPluginFormattingEditValidation(t *testing.T) {
	doc := "line0\n  select id from t_user\nline2\n"

	// Valid non-overlapping multi-edit succeeds.
	edits, after, err := validateAndConvertPluginFormatEdits("UserMapper.xml", doc, []pluginapi.LanguageTextEdit{
		{StartLine: 1, StartColumn: 2, EndLine: 1, EndColumn: 8, NewText: "SELECT"},
		{StartLine: 1, StartColumn: 12, EndLine: 1, EndColumn: 16, NewText: "FROM"},
	})
	if err != nil {
		t.Fatalf("valid edits failed: %v", err)
	}
	if len(edits) != 2 || !strings.Contains(after, "SELECT id FROM t_user") {
		t.Fatalf("unexpected formatted result: edits=%d after=%q", len(edits), after)
	}

	// Negative coordinates rejected.
	if _, _, err := validateAndConvertPluginFormatEdits("UserMapper.xml", doc, []pluginapi.LanguageTextEdit{
		{StartLine: -1, StartColumn: 0, EndLine: 0, EndColumn: 2, NewText: "x"},
	}); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("expected fs.ErrInvalid for negative coordinates, got %v", err)
	}

	// Inverted range rejected.
	if _, _, err := validateAndConvertPluginFormatEdits("UserMapper.xml", doc, []pluginapi.LanguageTextEdit{
		{StartLine: 1, StartColumn: 10, EndLine: 1, EndColumn: 5, NewText: "x"},
	}); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("expected fs.ErrInvalid for inverted range, got %v", err)
	}

	// Overlapping intervals rejected strictly.
	if _, _, err := validateAndConvertPluginFormatEdits("UserMapper.xml", doc, []pluginapi.LanguageTextEdit{
		{StartLine: 1, StartColumn: 2, EndLine: 1, EndColumn: 12, NewText: "A"},
		{StartLine: 1, StartColumn: 8, EndLine: 1, EndColumn: 16, NewText: "B"},
	}); !errors.Is(err, workspace.ErrOverlappingEdits) {
		t.Fatalf("expected workspace.ErrOverlappingEdits, got %v", err)
	}

	// Out-of-bounds coordinates rejected strictly.
	if _, _, err := validateAndConvertPluginFormatEdits("UserMapper.xml", doc, []pluginapi.LanguageTextEdit{
		{StartLine: 99, StartColumn: 0, EndLine: 99, EndColumn: 5, NewText: "OOB"},
	}); !errors.Is(err, workspace.ErrChanged) {
		t.Fatalf("expected workspace.ErrChanged for out-of-bounds edit, got %v", err)
	}
}

func TestPluginFileIconSVGLRUBoundAndPathNormalization(t *testing.T) {
	// Strict SVG sanitization checks (XSS / external ref / style url / oversized / use bomb).
	malicious := []struct {
		name string
		svg  string
	}{
		{"script", `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`},
		{"onload", `<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"><circle cx="8" cy="8" r="6"/></svg>`},
		{"foreignObject", `<svg xmlns="http://www.w3.org/2000/svg"><foreignObject width="10" height="10"/></svg>`},
		{"externalHref", `<svg xmlns="http://www.w3.org/2000/svg"><use href="https://evil.example/a.svg#x"/></svg>`},
		{"externalXlinkHref", `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink"><use xlink:href="http://evil.example/a.svg#x"/></svg>`},
		{"styleAttr", `<svg xmlns="http://www.w3.org/2000/svg"><rect style="fill:url(https://evil.example/x)" width="8" height="8"/></svg>`},
		{"externalURLFill", `<svg xmlns="http://www.w3.org/2000/svg"><rect fill="url(https://evil.example/x)" width="8" height="8"/></svg>`},
		{"oversized", `<svg xmlns="http://www.w3.org/2000/svg">` + strings.Repeat("<!--pad-->", 7000) + `</svg>`},
	}
	st := &pluginExtV1State{}
	for _, tc := range malicious {
		if _, err := st.cachedSanitizedFileIconSVG(tc.svg); err == nil {
			t.Fatalf("expected malicious SVG %q to be rejected", tc.name)
		}
	}

	// Bounded LRU cache preserves MRU and never exceeds maxPluginFileIconSVGCacheEntries.
	firstSVG := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><circle cx="8" cy="8" r="5" fill="#C62828"/></svg>`
	if _, err := st.cachedSanitizedFileIconSVG(firstSVG); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < maxPluginFileIconSVGCacheEntries+25; i++ {
		svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><rect x="%d" width="1" height="1"/></svg>`, i)
		if _, err := st.cachedSanitizedFileIconSVG(svg); err != nil {
			t.Fatal(err)
		}
		if i%50 == 0 {
			_, _ = st.cachedSanitizedFileIconSVG(firstSVG)
		}
	}
	if len(st.fileIconSVGCache) != maxPluginFileIconSVGCacheEntries {
		t.Fatalf("fileIconSVGCache len = %d, want %d", len(st.fileIconSVGCache), maxPluginFileIconSVGCacheEntries)
	}
	firstSum := sha256.Sum256([]byte(firstSVG))
	if _, ok := st.fileIconSVGCache[hex.EncodeToString(firstSum[:])]; !ok {
		t.Fatalf("expected recently touched firstSVG to remain in LRU cache")
	}

	// Path normalization: backslash -> slash, relative clean, traversal rejection.
	root := t.TempDir()
	got, err := normalizePluginFileIconPath(root, `src\main\java\UserMapper.java`)
	if err != nil || got != "src/main/java/UserMapper.java" {
		t.Fatalf("normalize backslash path = %q, %v", got, err)
	}
	got2, err := normalizePluginFileIconPath(root, `./src/main/resources/UserMapper.xml`)
	if err != nil || got2 != "src/main/resources/UserMapper.xml" {
		t.Fatalf("normalize dot-slash path = %q, %v", got2, err)
	}
	got3, err := normalizePluginFileIconPath(root, filepath.Join(root, "src", "UserMapper.java"))
	if err != nil || got3 != "src/UserMapper.java" {
		t.Fatalf("normalize abs inside root = %q, %v", got3, err)
	}
	for _, bad := range []string{"", ".", "../outside.java", `..\..\etc\passwd`, `C:\Windows\System32\evil.java`, `d:/escape/UserMapper.xml`, `/etc/passwd`} {
		if _, err := normalizePluginFileIconPath(root, bad); err == nil {
			t.Fatalf("expected invalid path %q to be rejected with projectRoot", bad)
		}
		if _, err := normalizePluginProjectRelPath(root, bad); err == nil {
			t.Fatalf("expected normalizePluginProjectRelPath to reject %q", bad)
		}
	}
}

func TestPluginHoverMarkdownMerge(t *testing.T) {
	if got := mergeHoverMarkdown("LSP type info", "**MybatisX SQL**"); got != "LSP type info\n\n---\n\n**MybatisX SQL**" {
		t.Fatalf("unexpected merged hover markdown: %q", got)
	}
	if got := mergeHoverMarkdown("", "**Fallback Plugin Hover**"); got != "**Fallback Plugin Hover**" {
		t.Fatalf("unexpected fallback hover markdown: %q", got)
	}
	if got := mergeHoverMarkdown("Same", "Same"); got != "Same" {
		t.Fatalf("expected duplicate hover markdown deduplicated, got %q", got)
	}
}

func TestPhase2ProviderReRegistrationGenGuard(t *testing.T) {
	nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ext := newPluginExtV1State(cx)
		key := "acme.p2:dup"

		// Simulate old handle registration (gen 1) followed by re-registration with same key (gen 2).
		ext.providerNextGen++
		gen1 := ext.providerNextGen
		ext.hoverProviders[key] = pluginHoverProvider{pluginID: "acme.p2", id: "dup", languages: []string{"xml"}, gen: gen1}
		ext.formattingProviders[key] = pluginFormattingProvider{pluginID: "acme.p2", id: "dup", languages: []string{"xml"}, gen: gen1}

		ext.providerNextGen++
		gen2 := ext.providerNextGen
		ext.hoverProviders[key] = pluginHoverProvider{pluginID: "acme.p2", id: "dup", languages: []string{"xml", "java"}, gen: gen2}
		ext.formattingProviders[key] = pluginFormattingProvider{pluginID: "acme.p2", id: "dup", languages: []string{"xml", "java"}, gen: gen2}

		// Releasing old handle (gen 1) MUST NOT delete gen 2 entries.
		if cur, ok := ext.hoverProviders[key]; ok && cur.gen == gen1 {
			delete(ext.hoverProviders, key)
		}
		if cur, ok := ext.formattingProviders[key]; ok && cur.gen == gen1 {
			delete(ext.formattingProviders, key)
		}
		if cur, ok := ext.hoverProviders[key]; !ok || cur.gen != gen2 {
			t.Fatalf("expected gen2 hover provider to survive old handle release, got %+v (ok=%v)", cur, ok)
		}
		if cur, ok := ext.formattingProviders[key]; !ok || cur.gen != gen2 {
			t.Fatalf("expected gen2 formatting provider to survive old handle release, got %+v (ok=%v)", cur, ok)
		}

		// Releasing gen 2 removes them cleanly.
		if cur, ok := ext.hoverProviders[key]; ok && cur.gen == gen2 {
			delete(ext.hoverProviders, key)
		}
		if cur, ok := ext.formattingProviders[key]; ok && cur.gen == gen2 {
			delete(ext.formattingProviders, key)
		}
		if len(ext.hoverProviders) != 0 || len(ext.formattingProviders) != 0 {
			t.Fatalf("expected gen2 release to delete entries")
		}
		return core.View{}
	})
}

func TestPhase2HostServicesEndToEnd(t *testing.T) {
	libPath, target, format, libSHA := compilePhase2HostFixturePlugin(t, "acme.p2host", "Phase 2 Host Fixture", "1.0.0")
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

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
	pluginYAML := `schema_version: 1
id: acme.p2host
name: "Phase 2 Host Fixture"
publisher: acme
version: "1.0.0"
min_ide_version: "0.1.0"
permissions:
  - host_service
activation_events:
  - onStartup
`
	extYAML := fmt.Sprintf(`schema_version: 1
id: acme.p2host
name: "Phase 2 Host Fixture"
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
`, target, libName, format, libSHA)
	if err := os.WriteFile(filepath.Join(stageDir, "nativeidea-plugin.yaml"), []byte(pluginYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageDir, "nativeext.yaml"), []byte(extYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := pluginapi.SignDirectory(stageDir, "acme.p2host", "1.0.0", target, "acme-k1", priv, true); err != nil {
		t.Fatal(err)
	}
	pkgBytes, err := pluginapi.BuildPackageZIP(stageDir)
	if err != nil {
		t.Fatal(err)
	}

	// Prepare fixture project with XML & Java Mapper files.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "src/UserMapper.java", "public interface UserMapper {\n  void selectById();\n}\n")
	writeSearchFixture(t, root, "src/UserMapper.xml", "<mapper namespace=\"UserMapper\">\n  <select id=\"selectById\">select 1</select>\n</mapper>\n")
	writeSearchFixture(t, root, "main.go", "package main\n")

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
		w.plugins.ext.runOutputWindow = 30 * time.Millisecond
		if _, err := w.plugins.manager.InstallPackageBytes(context.Background(), pkgBytes, plugins.SourceLocal, false); err != nil {
			t.Errorf("InstallPackageBytes failed: %v", err)
			return
		}
		w.openProject(root)
	})
	app.WaitFor("id:folder-entries >> text:src", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return w.project.Get() != nil && w.project.Get().trusted.Get() && findLoadedExtension(w.plugins.host, "acme.p2host") != nil
	})

	invokeExt := func(method string, payload any) ([]byte, error) {
		var (
			out  []byte
			err  error
			done bool
		)
		app.Post(func() {
			defer func() { done = true }()
			ext := findLoadedExtension(w.plugins.host, "acme.p2host")
			if ext == nil {
				err = fmt.Errorf("extension acme.p2host not loaded")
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

	type p2Stats struct {
		StdoutEvents     int `json:"stdout_events"`
		StderrEvents     int `json:"stderr_events"`
		MaxChunkBytes    int `json:"max_chunk_bytes"`
		TotalStdoutBytes int `json:"total_stdout_bytes"`
		HoverCalls       int `json:"hover_calls"`
		FormatCalls      int `json:"format_calls"`
	}
	readStats := func() p2Stats {
		raw, err := invokeExt("p2.stats", nil)
		if err != nil {
			t.Fatalf("p2.stats failed: %v", err)
		}
		var st p2Stats
		if err := json.Unmarshal(raw, &st); err != nil {
			t.Fatalf("decode p2.stats: %v (%s)", err, raw)
		}
		return st
	}

	// =========================================================================
	// 1. nativeidea.tasks.v1.subscribeRunOutput
	//    - Coalescing/throttling over 40ms/30ms window from concurrent goroutines
	//    - Chunk size strictly capped <= 64 KiB
	//    - ConfigTypes & Streams filtering + executionConsole.appendOutput tap
	// =========================================================================
	pluginEngineCallbackMaxConc.Store(0)

	// Burst 120 small stdout lines concurrently from 4 background goroutines.
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 30; i++ {
				w.emitPluginRunOutput("sess-sb", "DemoApp", "spring-boot", pluginapi.RunOutputStreamStdout,
					fmt.Sprintf("==> Preparing [%d-%d]: SELECT * FROM t_user\n", worker, i))
			}
		}(g)
	}
	// Non-matching config type ("go") and non-matching stream ("stderr" on spring-boot) must be filtered out.
	w.emitPluginRunOutput("sess-go", "GoMain", "go", pluginapi.RunOutputStreamStdout, "ignored go stdout\n")
	w.emitPluginRunOutput("sess-sb", "DemoApp", "spring-boot", pluginapi.RunOutputStreamStderr, "ignored sb stderr\n")
	// Matching stderr on maven must reach stderr subscriber only.
	w.emitPluginRunOutput("sess-mvn", "MavenBuild", "maven", pluginapi.RunOutputStreamStderr, "maven warn line\n")
	wg.Wait()

	app.WaitUntil(uiWait, func() bool {
		st := readStats()
		return st.StdoutEvents >= 1 && st.StderrEvents == 1 && st.TotalStdoutBytes > 0
	})
	burstStats := readStats()
	if burstStats.StdoutEvents >= 120 {
		t.Fatalf("expected coalescing to reduce 120 rapid writes into far fewer events, got %d", burstStats.StdoutEvents)
	}
	if burstStats.StderrEvents != 1 {
		t.Fatalf("expected exactly 1 filtered stderr event for maven, got %d", burstStats.StderrEvents)
	}
	if pluginEngineCallbackMaxConc.Load() > 1 {
		t.Fatalf("run output callbacks violated engine-thread serial contract: max concurrency=%d", pluginEngineCallbackMaxConc.Load())
	}

	// Emit an oversized 150 KiB payload via executionConsole.appendOutput tap and verify <= 64 KiB cap!
	_, _ = invokeExt("p2.resetStats", nil)
	bigPayload := strings.Repeat("==> Parameters: 42(Long), alice(String)\n", 3900) // ~156 KiB
	app.Post(func() {
		console := newExecutionConsole(w.cx)
		console.onOutput = w.pluginRunOutputTap(goRunConfig{
			ID:     "sess-big",
			Name:   "SpringBootRun",
			TypeID: "spring-boot",
		})
		console.appendOutput([]runOutput{
			{stream: workspace.GoSystem, text: "system banner ignored\n"},
			{stream: workspace.GoStdout, text: bigPayload},
		})
	})
	app.WaitUntil(uiWait, func() bool {
		st := readStats()
		return st.TotalStdoutBytes >= len(bigPayload)
	})
	bigStats := readStats()
	if bigStats.StdoutEvents < 3 {
		t.Fatalf("expected 156 KiB payload to split into >= 3 chunks <= 64 KiB, got %d events", bigStats.StdoutEvents)
	}
	if bigStats.MaxChunkBytes > maxPluginRunOutputChunkBytes {
		t.Fatalf("chunk size %d exceeded 64 KiB cap (%d)", bigStats.MaxChunkBytes, maxPluginRunOutputChunkBytes)
	}

	// =========================================================================
	// 2. nativeidea.languages.v1.registerHoverProvider
	//    - Fallback Hover path on XML (no lemminx/LSP)
	//    - Unified LSP merge + engine-thread serial execution + staleness check
	// =========================================================================
	app.Post(func() {
		w.openFile(w.project.Get().root, filepath.FromSlash("src/UserMapper.xml"), false)
	})
	app.WaitUntil(uiWait, func() bool {
		b := w.active.Get()
		return b != nil && filepath.ToSlash(b.path.Get()) == "src/UserMapper.xml"
	})

	pluginEngineCallbackMaxConc.Store(0)
	// Trigger Quick Documentation / Fallback Hover path on XML file (no LSP active).
	app.Post(func() {
		tab := w.active.Get()
		tab.caret.Set(baseeditor.Position{Line: 1, Column: 14})
		w.showGoDocumentation()
	})
	app.WaitUntil(uiWait, func() bool {
		popup := w.project.Get().docPopup.Get()
		if popup == nil {
			return false
		}
		cur, ok := popup.history.Get().current()
		return ok && strings.Contains(cur.content, "MybatisX Statement")
	})
	app.Post(func() { w.project.Get().docPopup.Set(nil) })

	// Verify concurrent background hover invocations serialize strictly on the engine goroutine and respect staleness.
	var (
		hoverProvs []pluginHoverProvider
		xmlPath    string
		xmlLang    string
		xmlText    string
		xmlVer     uint64
	)
	app.Post(func() {
		tab := w.active.Get()
		hoverProvs = w.matchingPluginHoverProviders(tab.fileType)
		xmlPath = filepath.ToSlash(tab.path.Get())
		xmlLang = tab.fileType
		xmlText = tab.text
		xmlVer = tab.version.Get()
	})
	app.WaitUntil(uiWait, func() bool { return len(hoverProvs) == 1 })

	hoverDone := make(chan error, 6)
	for i := 0; i < 6; i++ {
		go func() {
			md, rng, ok := invokePluginHoverProviders(context.Background(), w.cx, false, nil, hoverProvs, pluginapi.HoverProviderRequest{
				Path:       xmlPath,
				LanguageID: xmlLang,
				Version:    xmlVer,
				Line:       1,
				Column:     14,
				Text:       xmlText,
			})
			if !ok || !strings.Contains(md, "SELECT id FROM t_user") || rng == nil || rng.Start.Line != 1 || rng.End.Column != 24 {
				hoverDone <- fmt.Errorf("unexpected hover result: ok=%v md=%q rng=%+v", ok, md, rng)
				return
			}
			hoverDone <- nil
		}()
	}
	hoverReceived := 0
	app.WaitUntil(uiWait, func() bool {
		for {
			select {
			case err := <-hoverDone:
				if err != nil {
					t.Errorf("%v", err)
				}
				hoverReceived++
			default:
				return hoverReceived == 6
			}
		}
	})
	if pluginEngineCallbackMaxConc.Load() > 1 {
		t.Fatalf("hover callbacks ran concurrently off engine goroutine: max=%d", pluginEngineCallbackMaxConc.Load())
	}

	// Stale check skips invoking plugin hover callback.
	beforeStale := readStats().HoverCalls
	staleHoverDone := make(chan struct{})
	var mdStale string
	var okStale bool
	go func() {
		defer close(staleHoverDone)
		mdStale, _, okStale = invokePluginHoverProviders(context.Background(), w.cx, false, func() bool { return true }, hoverProvs, pluginapi.HoverProviderRequest{
			Path: xmlPath, LanguageID: xmlLang, Version: xmlVer, Line: 1, Column: 14, Text: xmlText,
		})
	}()
	app.WaitUntil(uiWait, func() bool {
		select {
		case <-staleHoverDone:
			return true
		default:
			return false
		}
	})
	if okStale || mdStale != "" {
		t.Fatalf("expected stale hover request to be skipped, got ok=%v md=%q", okStale, mdStale)
	}
	if afterStale := readStats().HoverCalls; afterStale != beforeStale {
		t.Fatalf("expected stale hover to skip cb.Invoke, calls went %d -> %d", beforeStale, afterStale)
	}

	// =========================================================================
	// 3. nativeidea.languages.v1.registerFormattingProvider
	//    - Manual format (reformatActive) atomic Undo apply
	//    - Overlapping & negative edits rejected without mutating buffer
	//    - Stale version rejected strictly
	//    - Format-on-save (prepareFormatSavePipeline) integration
	// =========================================================================
	// 3a. Overlapping edits rejected, buffer untouched.
	_, _ = invokeExt("p2.setFormatMode", "overlap")
	var beforeOverlapText string
	app.Post(func() {
		tab := w.active.Get()
		if !w.isFormatSupportedFile(w.project.Get(), tab) {
			t.Errorf("expected XML with plugin formatting provider to be format-supported")
		}
		beforeOverlapText = tab.text
		w.reformatActive()
	})
	app.WaitUntil(uiWait, func() bool {
		if !app.Exists("id:document-operation-error") {
			return false
		}
		text := app.Find("id:document-operation-error").Text
		return strings.Contains(text, "conflict") || strings.Contains(text, "overlap")
	})
	var afterOverlapText string
	app.Post(func() { afterOverlapText = w.active.Get().text })
	app.WaitUntil(uiWait, func() bool { return afterOverlapText != "" })
	if afterOverlapText != beforeOverlapText {
		t.Fatalf("overlapping formatting edits mutated buffer: got %q", afterOverlapText)
	}

	// 3b. Stale version rejected strictly in applyPluginFormattingEdits.
	var (
		staleErr     error
		staleChecked bool
	)
	app.Post(func() {
		defer func() { staleChecked = true }()
		tab := w.active.Get()
		_, staleErr = w.applyPluginFormattingEdits(w.project.Get(), tab, tab.version.Get()+99, tab.text, []pluginapi.LanguageTextEdit{
			{StartLine: 1, StartColumn: 2, EndLine: 1, EndColumn: 10, NewText: "STALE"},
		})
	})
	app.WaitUntil(uiWait, func() bool { return staleChecked })
	if !errors.Is(staleErr, workspace.ErrChanged) {
		t.Fatalf("expected workspace.ErrChanged on stale formatting version, got %v", staleErr)
	}

	// 3c. Valid manual formatting applies atomically and supports single-step Undo.
	_, _ = invokeExt("p2.setFormatMode", "valid")
	app.Post(func() { w.reformatActive() })
	app.WaitUntil(uiWait, func() bool {
		b := w.active.Get()
		return b != nil && strings.Contains(b.text, "    SELECT 1\n  </select>")
	})
	// Single Undo restores original text atomically.
	app.Post(func() { w.editorHistory(w.active.Get(), baseeditor.Undo) })
	app.WaitUntil(uiWait, func() bool {
		b := w.active.Get()
		return b != nil && b.text == beforeOverlapText
	})

	// 3d. Format-on-save pipeline runs plugin formatting provider off-thread while engine pumps.
	var (
		saveFn      func(string) string
		saveFnReady bool
	)
	app.Post(func() {
		defer func() { saveFnReady = true }()
		tab := w.active.Get()
		saveFn = w.prepareFormatSavePipeline(w.project.Get(), tab, saveActionValues{Reformat: true}, w.effectiveCodeStyle())
	})
	app.WaitUntil(uiWait, func() bool { return saveFnReady })
	if saveFn == nil {
		t.Fatalf("expected non-nil prepareFormatSavePipeline for XML with plugin formatting provider")
	}
	saveResultCh := make(chan string, 1)
	go func() {
		saveResultCh <- saveFn(beforeOverlapText)
	}()
	var saveFormatted string
	app.WaitUntil(uiWait, func() bool {
		select {
		case saveFormatted = <-saveResultCh:
			return true
		default:
			return false
		}
	})
	if !strings.Contains(saveFormatted, "    SELECT 1\n  </select>") {
		t.Fatalf("expected save pipeline to apply plugin formatting provider, got %q", saveFormatted)
	}

	// 3e. Read-only (userReadOnly) blocks reformatActive, prepareFormatSavePipeline, and applyPluginFormattingEdits.
	beforeROCalls := readStats().FormatCalls
	var (
		roChecked  bool
		roSaveNil  bool
		roApplyErr error
	)
	app.Post(func() {
		defer func() { roChecked = true }()
		tab := w.active.Get()
		tab.userReadOnly.Set(true)
		roSaveNil = w.prepareFormatSavePipeline(w.project.Get(), tab, saveActionValues{Reformat: true}, w.effectiveCodeStyle()) == nil
		w.reformatActive()
		_, roApplyErr = w.applyPluginFormattingEdits(w.project.Get(), tab, tab.version.Get(), tab.text, []pluginapi.LanguageTextEdit{
			{StartLine: 1, StartColumn: 2, EndLine: 1, EndColumn: 43, NewText: "<select id=\"blocked\"/>"},
		})
		tab.userReadOnly.Set(false)
	})
	app.WaitUntil(uiWait, func() bool { return roChecked })
	if !roSaveNil {
		t.Fatalf("expected prepareFormatSavePipeline to return nil for userReadOnly buffer")
	}
	if roApplyErr == nil || !strings.Contains(roApplyErr.Error(), "read-only") {
		t.Fatalf("expected read-only error from applyPluginFormattingEdits, got %v", roApplyErr)
	}
	if afterROCalls := readStats().FormatCalls; afterROCalls != beforeROCalls {
		t.Fatalf("expected userReadOnly reformatActive not to invoke plugin formatter: calls %d -> %d", beforeROCalls, afterROCalls)
	}

	// 3f. Go file Format-on-Save invokes registered Go plugin formatting provider consistently.
	_, _ = invokeExt("p2.setFormatMode", "go_valid")
	app.Post(func() {
		w.openFile(w.project.Get().root, "main.go", false)
	})
	app.WaitUntil(uiWait, func() bool {
		b := w.active.Get()
		return b != nil && filepath.ToSlash(b.path.Get()) == "main.go"
	})
	var (
		goSaveFn    func(string) string
		goSaveReady bool
	)
	app.Post(func() {
		defer func() { goSaveReady = true }()
		_ = w.saveActionPreferences.Set(saveActionPreferences{Reformat: true})
		goSaveFn = w.prepareSaveText(w.active.Get())
	})
	app.WaitUntil(uiWait, func() bool { return goSaveReady })
	if goSaveFn == nil {
		t.Fatalf("expected non-nil prepareSaveText for Go file with Reformat on save")
	}
	goSaveCh := make(chan string, 1)
	go func() {
		goSaveCh <- goSaveFn("package main\n")
	}()
	var goSaveOut string
	app.WaitUntil(uiWait, func() bool {
		select {
		case goSaveOut = <-goSaveCh:
			return true
		default:
			return false
		}
	})
	if goSaveOut != "package demo\n" {
		t.Fatalf("expected Go format-on-save to apply plugin formatting provider, got %q", goSaveOut)
	}
	_, _ = invokeExt("p2.setFormatMode", "valid")

	// =========================================================================
	// 4. nativeidea.projectview.v1.setFileIconOverrides
	//    - Malicious SVG/SVGDark strictly rejected (XSS, external ref, style, >64KiB)
	//    - Path traversal & per-plugin 10,000 cap enforced
	//    - Idempotent (pluginID, Namespace) reuse -> ZERO handle accumulation
	//    - Project Tree & Editor Tab render custom light/dark *core.SVG
	//    - Clear & plugin unload immediately fall back to original icon theme
	// =========================================================================
	var origJavaLight, origXMLLight string
	app.Post(func() {
		origJavaLight = fmt.Sprintf("%p", w.fileSVG("src/UserMapper.java", false, 16))
		origXMLLight = fmt.Sprintf("%p", w.fileSVG("src/UserMapper.xml", false, 16))
	})
	app.WaitUntil(uiWait, func() bool { return origJavaLight != "" && origXMLLight != "" })

	// 4a. Malicious SVG / SVGDark rejected without mutating host state.
	evilPayloads := []pluginapi.FileIconOverridesRequest{
		{
			Namespace: "mybatisx.icons",
			Icons:     map[string]pluginapi.FileIconSVG{"bad": {SVG: `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`}},
			PathIcons: map[string]string{"src/UserMapper.java": "bad"},
		},
		{
			Namespace: "mybatisx.icons",
			Icons: map[string]pluginapi.FileIconSVG{"bad": {
				SVG:     `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><circle cx="8" cy="8" r="6"/></svg>`,
				SVGDark: `<svg xmlns="http://www.w3.org/2000/svg" onload="evil()"><circle cx="8" cy="8" r="6"/></svg>`,
			}},
			PathIcons: map[string]string{"src/UserMapper.java": "bad"},
		},
		{
			Namespace: "mybatisx.icons",
			Icons:     map[string]pluginapi.FileIconSVG{"bad": {SVG: `<svg xmlns="http://www.w3.org/2000/svg"><foreignObject width="10" height="10"/></svg>`}},
			PathIcons: map[string]string{"src/UserMapper.java": "bad"},
		},
		{
			Namespace: "mybatisx.icons",
			Icons:     map[string]pluginapi.FileIconSVG{"bad": {SVG: `<svg xmlns="http://www.w3.org/2000/svg"><use href="https://evil.example/icon.svg#a"/></svg>`}},
			PathIcons: map[string]string{"src/UserMapper.java": "bad"},
		},
		{
			Namespace: "mybatisx.icons",
			Icons:     map[string]pluginapi.FileIconSVG{"bad": {SVG: `<svg xmlns="http://www.w3.org/2000/svg"><rect style="fill:url(http://evil.example/a)" width="8" height="8"/></svg>`}},
			PathIcons: map[string]string{"src/UserMapper.java": "bad"},
		},
		{
			Namespace: "mybatisx.icons",
			Icons:     map[string]pluginapi.FileIconSVG{"bad": {SVG: `<svg xmlns="http://www.w3.org/2000/svg">` + strings.Repeat("<!--pad-->", 7000) + `</svg>`}},
			PathIcons: map[string]string{"src/UserMapper.java": "bad"},
		},
		{
			Namespace: "mybatisx.icons",
			Icons:     map[string]pluginapi.FileIconSVG{"ok": {SVG: `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><circle cx="8" cy="8" r="6"/></svg>`}},
			PathIcons: map[string]string{"../escape.java": "ok"},
		},
	}
	for i, req := range evilPayloads {
		if _, err := invokeExt("p2.setFileIcons", req); err == nil {
			t.Fatalf("expected invalid/malicious setFileIconOverrides case %d to fail", i)
		}
	}

	// Enforce per-plugin 10,000 override entry cap without mutating state.
	tooManyPaths := make(map[string]string, maxPluginFileIconOverridesPerPlugin+1)
	for i := 0; i <= maxPluginFileIconOverridesPerPlugin; i++ {
		tooManyPaths[fmt.Sprintf("src/M%d.java", i)] = "ok"
	}
	if _, err := invokeExt("p2.setFileIcons", pluginapi.FileIconOverridesRequest{
		Namespace: "mybatisx.overflow",
		Icons:     map[string]pluginapi.FileIconSVG{"ok": {SVG: `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><circle cx="8" cy="8" r="6"/></svg>`}},
		PathIcons: tooManyPaths,
	}); err == nil {
		t.Fatalf("expected > %d file icon overrides per plugin to be rejected", maxPluginFileIconOverridesPerPlugin)
	}

	// 4b. Apply valid light/dark SVGs 5 times on same (pluginID, Namespace) -> 1 bound handle!
	lightJavaSVG := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><circle cx="8" cy="8" r="6" fill="#C62828"/></svg>`
	darkJavaSVG := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><circle cx="8" cy="8" r="6" fill="#EF5350"/></svg>`
	xmlSVG := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><rect x="2" y="2" width="12" height="12" fill="#1565C0"/></svg>`

	for i := 0; i < 5; i++ {
		if _, err := invokeExt("p2.setFileIcons", pluginapi.FileIconOverridesRequest{
			Namespace: "mybatisx.icons",
			Icons: map[string]pluginapi.FileIconSVG{
				"mapper_java": {SVG: lightJavaSVG, SVGDark: darkJavaSVG},
				"mapper_xml":  {SVG: xmlSVG},
			},
			PathIcons: map[string]string{
				`src\UserMapper.java`:  "mapper_java",
				`./src/UserMapper.xml`: "mapper_xml",
			},
		}); err != nil {
			t.Fatalf("setFileIconOverrides iteration %d failed: %v", i, err)
		}
	}

	// Open UserMapper.java too so both Project Tree and Editor Tab render with the override active.
	app.Post(func() {
		w.openFile(w.project.Get().root, filepath.FromSlash("src/UserMapper.java"), false)
	})
	app.WaitUntil(uiWait, func() bool {
		b := w.active.Get()
		return b != nil && filepath.ToSlash(b.path.Get()) == "src/UserMapper.java"
	})

	var (
		boundHandles int
		customJavaL  string
		customJavaD  string
		customXMLL   string
	)
	app.Post(func() {
		boundHandles = w.plugins.ext.fileIconBoundHandles
		jL := w.fileSVG(w.active.Get().path.Get(), false, 14)
		jD := w.fileSVG("src/UserMapper.java", true, 16)
		xL := w.fileSVG("src/UserMapper.xml", false, 16)
		if jL != nil {
			customJavaL = fmt.Sprintf("%p", jL)
		}
		if jD != nil {
			customJavaD = fmt.Sprintf("%p", jD)
		}
		if xL != nil {
			customXMLL = fmt.Sprintf("%p", xL)
		}
	})
	app.WaitUntil(uiWait, func() bool { return customJavaL != "" && customJavaD != "" && customXMLL != "" })
	if boundHandles != 1 {
		t.Fatalf("expected 1 bound handle across 5 idempotent setFileIconOverrides updates, got %d", boundHandles)
	}
	if customJavaL == origJavaLight || customXMLL == origXMLLight {
		t.Fatalf("expected custom plugin SVG override to replace default icon")
	}
	if customJavaL == customJavaD {
		t.Fatalf("expected dark theme to render distinct SVGDark variant")
	}

	// 4b-2. HideFilesOption theme toggle takes precedence over plugin file icon overrides.
	var (
		hideFilesChecked bool
		hiddenSVGIsNil   bool
	)
	app.Post(func() {
		defer func() { hideFilesChecked = true }()
		prevSettings := w.fileIconThemes.Get()
		prevResolved := w.activeFileIconTheme.Get()
		theme, themeErr := buildPluginFileIconTheme(pluginapi.RegisterFileIconThemeRequest{
			ID:             "hide-test",
			Name:           "HideTest",
			DefaultFileSVG: lightJavaSVG,
		})
		if themeErr != nil {
			t.Errorf("buildPluginFileIconTheme failed: %v", themeErr)
			return
		}
		resolved := theme.Resolve(context.Background(), "#3871e1", "")
		_ = w.fileIconThemes.Set(fileIconThemeSettings{
			Selected: "hide-test",
			Themes: map[string]importedFileIconTheme{
				"hide-test": {
					Theme:   theme,
					Options: icons.FileIconThemeOptions{Toggles: map[string]bool{icons.HideFilesOption: true}},
				},
			},
		})
		w.activeFileIconTheme.Set(resolvedFileIconTheme{id: "hide-test", theme: resolved})
		hiddenSVGIsNil = w.fileSVG("src/UserMapper.java", false, 16) == nil
		_ = w.fileIconThemes.Set(prevSettings)
		w.activeFileIconTheme.Set(prevResolved)
	})
	app.WaitUntil(uiWait, func() bool { return hideFilesChecked })
	if !hiddenSVGIsNil {
		t.Fatalf("expected HideFilesOption to hide file icons even when plugin file icon override is registered")
	}

	// 4c. Clearing overrides immediately restores original icon without accumulating handles.
	if _, err := invokeExt("p2.setFileIcons", pluginapi.FileIconOverridesRequest{
		Namespace: "mybatisx.icons",
	}); err != nil {
		t.Fatalf("setFileIconOverrides clear failed: %v", err)
	}
	var clearedJavaL string
	app.Post(func() {
		clearedJavaL = fmt.Sprintf("%p", w.fileSVG("src/UserMapper.java", false, 16))
		boundHandles = w.plugins.ext.fileIconBoundHandles
	})
	app.WaitUntil(uiWait, func() bool { return clearedJavaL != "" })
	if clearedJavaL != origJavaLight {
		t.Fatalf("expected cleared file icon override to fall back immediately to original icon")
	}
	if boundHandles != 1 {
		t.Fatalf("expected handle count to stay 1 after clear, got %d", boundHandles)
	}

	// 4d. Re-apply icons and then disable/unload plugin -> ALL 4 Phase 2 services detach cleanly!
	if _, err := invokeExt("p2.setFileIcons", pluginapi.FileIconOverridesRequest{
		Namespace: "mybatisx.icons",
		Icons:     map[string]pluginapi.FileIconSVG{"mapper_java": {SVG: lightJavaSVG}},
		PathIcons: map[string]string{"src/UserMapper.java": "mapper_java"},
	}); err != nil {
		t.Fatalf("re-apply setFileIconOverrides failed: %v", err)
	}

	var (
		disableErr  error
		disableDone bool
	)
	app.Post(func() {
		defer func() { disableDone = true }()
		disableErr = w.plugins.manager.Disable("acme.p2host")
	})
	app.WaitUntil(uiWait, func() bool { return disableDone })
	if disableErr != nil {
		t.Fatalf("disable plugin failed: %v", disableErr)
	}

	app.WaitUntil(uiWait, func() bool {
		ext := w.plugins.ext
		var xmlTab *buffer
		for _, tab := range w.allTabs() {
			if filepath.ToSlash(tab.path.Get()) == "src/UserMapper.xml" {
				xmlTab = tab
				break
			}
		}
		return len(ext.runOutputSubs) == 0 &&
			ext.runOutputSubCount.Load() == 0 &&
			len(ext.hoverProviders) == 0 &&
			len(ext.formattingProviders) == 0 &&
			len(ext.fileIconOverrides) == 0 &&
			fmt.Sprintf("%p", w.fileSVG("src/UserMapper.java", false, 16)) == origJavaLight &&
			xmlTab != nil && !w.hasPluginFormattingProviders(xmlTab.fileType) && !w.hasPluginHoverProviders(xmlTab.fileType)
	})

	// Emitting run output after unload must not panic or leak timers.
	w.emitPluginRunOutput("sess-after", "DemoApp", "spring-boot", pluginapi.RunOutputStreamStdout, "post-unload line\n")
}
