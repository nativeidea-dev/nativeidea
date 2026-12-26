package toolchain

import (
	"archive/zip"
	"bytes"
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
	"slices"
	"strings"
	"testing"
	"time"
)

func makeRawZipWheel(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestRound6P1_APythonTransitiveIsolationAndVerifiedWheelhouse verifies P1-A:
//   - Process env vars (UV_FIND_LINKS, PIP_FIND_LINKS, UV_INDEX_URL, PIP_INDEX_URL,
//     UV_CONFIG_FILE, PIP_CONFIG_FILE, etc.) and user config dirs are scrubbed
//     before every uv/pip invocation, while explicit proxy vars are preserved.
//   - When a wheel's Requires-Dist dependency is unavailable on the trusted PyPI
//     source, install fails cleanly (preserving active v1) even if UV_FIND_LINKS
//     or PIP_FIND_LINKS points at a local directory containing that wheel.
//   - When the dependency IS served on the trusted PyPI source with valid SHA-256,
//     both wheels are verified into the controlled local wheelhouse and installed
//     strictly with --no-config --no-index --no-deps; tampered transitive wheels
//     fail with ErrChecksumMismatch and preserve v1.
func TestRound6P1_APythonTransitiveIsolationAndVerifiedWheelhouse(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock uv/entrypoint")
	}

	t.Run("env-scrub-strips-uv-pip-overrides-preserves-proxy", func(t *testing.T) {
		base := []string{
			"PATH=/usr/bin:/bin",
			"HTTP_PROXY=http://127.0.0.1:8080",
			"HTTPS_PROXY=http://127.0.0.1:8080",
			"UV_FIND_LINKS=/tmp/evil-wheels",
			"UV_INDEX_URL=https://evil.example/simple",
			"UV_EXTRA_INDEX_URL=https://evil2.example/simple",
			"UV_DEFAULT_INDEX=https://evil3.example/simple",
			"UV_INDEX=https://evil4.example/simple",
			"UV_CONFIG_FILE=/tmp/evil-uv.toml",
			"PIP_FIND_LINKS=/tmp/evil-wheels",
			"PIP_INDEX_URL=https://evil.example/simple",
			"PIP_EXTRA_INDEX_URL=https://evil2.example/simple",
			"PIP_CONFIG_FILE=/tmp/evil-pip.conf",
			"PIP_TRUSTED_HOST=evil.example",
			"PIP_NO_VERIFY_CERTS=1",
			"PIP_CONSTRAINT=/tmp/evil-constraints.txt",
			"PYTHONPATH=/tmp/evil-py",
		}
		scrubbed := scrubPythonInstallerEnv(base, t.TempDir())
		envMap := make(map[string]string, len(scrubbed))
		for _, kv := range scrubbed {
			if k, v, ok := strings.Cut(kv, "="); ok {
				envMap[k] = v
			}
		}
		for _, forbidden := range []string{
			"UV_FIND_LINKS", "UV_INDEX_URL", "UV_EXTRA_INDEX_URL", "UV_DEFAULT_INDEX",
			"UV_INDEX", "UV_CONFIG_FILE", "PIP_FIND_LINKS", "PIP_INDEX_URL",
			"PIP_EXTRA_INDEX_URL", "PIP_TRUSTED_HOST", "PIP_NO_VERIFY_CERTS",
			"PIP_CONSTRAINT", "PYTHONPATH",
		} {
			if _, exists := envMap[forbidden]; exists {
				t.Fatalf("scrubPythonInstallerEnv leaked %s=%q", forbidden, envMap[forbidden])
			}
		}
		if envMap["UV_NO_CONFIG"] != "1" || envMap["PIP_CONFIG_FILE"] != os.DevNull {
			t.Fatalf("expected UV_NO_CONFIG=1 and PIP_CONFIG_FILE=%s, got %q / %q", os.DevNull, envMap["UV_NO_CONFIG"], envMap["PIP_CONFIG_FILE"])
		}
		if envMap["HTTPS_PROXY"] != "http://127.0.0.1:8080" || envMap["HTTP_PROXY"] != "http://127.0.0.1:8080" {
			t.Fatalf("scrubPythonInstallerEnv dropped explicit proxy env: %+v", envMap)
		}
	})

	// Poisoned find-links directory containing an unverified reviewhelper wheel.
	evilDir := t.TempDir()
	evilDepWheel := makeTestWheelWithMetadata(t, "reviewhelper", "1.0.0", nil, "")
	if err := os.WriteFile(filepath.Join(evilDir, "reviewhelper-1.0.0-py3-none-any.whl"), evilDepWheel, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("UV_FIND_LINKS", evilDir)
	t.Setenv("PIP_FIND_LINKS", evilDir)
	t.Setenv("UV_INDEX_URL", "https://attacker.invalid/simple")
	t.Setenv("PIP_INDEX_URL", "https://attacker.invalid/simple")

	uvEnvLog := filepath.Join(t.TempDir(), "uv-env.log")
	fakeUV := filepath.Join(t.TempDir(), "uv")
	uvScript := fmt.Sprintf(`#!/bin/sh
env > %q
if [ "$1" = "venv" ]; then
  VENV="$2"
  mkdir -p "$VENV/bin"
  printf '#!/bin/sh\nexit 0\n' > "$VENV/bin/python"
  chmod +x "$VENV/bin/python"
  exit 0
fi
# Record args and create a valid LSP entrypoint.
VENV_PY=""
while [ $# -gt 0 ]; do
  if [ "$1" = "--python" ]; then VENV_PY="$2"; shift 2; continue; fi
  shift
done
VENV_BIN=$(dirname "$VENV_PY")
cat <<'LSP' > "$VENV_BIN/pylsp"
#!/bin/sh
if [ "$1" = "--version" ]; then echo "pylsp 2.0.0"; exit 0; fi
BODY='{"jsonrpc":"2.0","id":1,"result":{"capabilities":{}}}'
printf "Content-Length: %%d\r\n\r\n%%s" "${#BODY}" "$BODY"
LSP
chmod +x "$VENV_BIN/pylsp"
exit 0
`, uvEnvLog)
	if err := os.WriteFile(fakeUV, []byte(uvScript), 0o755); err != nil {
		t.Fatal(err)
	}

	mainWheel := makeTestWheelWithMetadata(t, "python_lsp_server", "2.0.0", []string{"reviewhelper>=1.0.0"}, "")
	mainSum := sha256.Sum256(mainWheel)
	mainHex := hex.EncodeToString(mainSum[:])

	depWheel := makeTestWheelWithMetadata(t, "reviewhelper", "1.2.0", nil, "")
	depSum := sha256.Sum256(depWheel)
	depHex := hex.EncodeToString(depSum[:])

	var serveDepMode string // "404", "tampered", "valid"
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/pypi/python-lsp-server/json":
			_, _ = fmt.Fprintf(w, `{"info":{"version":"2.0.0"},"urls":[{"filename":"python_lsp_server-2.0.0-py3-none-any.whl","packagetype":"bdist_wheel","url":"%s/wheels/python_lsp_server-2.0.0-py3-none-any.whl","digests":{"sha256":%q}}]}`, srvURL, mainHex)
		case "/wheels/python_lsp_server-2.0.0-py3-none-any.whl":
			_, _ = w.Write(mainWheel)
		case "/pypi/reviewhelper/json":
			if serveDepMode == "404" {
				http.NotFound(w, r)
				return
			}
			_, _ = fmt.Fprintf(w, `{"info":{"version":"1.2.0"},"urls":[{"filename":"reviewhelper-1.2.0-py3-none-any.whl","packagetype":"bdist_wheel","url":"%s/wheels/reviewhelper-1.2.0-py3-none-any.whl","digests":{"sha256":%q}}]}`, srvURL, depHex)
		case "/wheels/reviewhelper-1.2.0-py3-none-any.whl":
			if serveDepMode == "tampered" {
				_, _ = w.Write([]byte("tampered-wheel-bytes"))
				return
			}
			_, _ = w.Write(depWheel)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	plantV1 := func(t *testing.T, mgr *Manager) {
		t.Helper()
		v1Dir := filepath.Join(mgr.ToolsDir(), "pylsp", "1.0.0")
		if err := os.MkdirAll(v1Dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(v1Dir, "pylsp"), []byte("#!/bin/sh\necho 1.0.0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "pylsp", "state.json"), []byte(`{"toolId":"pylsp","activeVersion":"1.0.0","activeBinary":"pylsp","lastKnownGoodVersion":"1.0.0","ownedVersions":{"1.0.0":{"binary":"pylsp"}}}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("env-find-links-cannot-bypass-missing-trusted-pypi-dep", func(t *testing.T) {
		serveDepMode = "404"
		mgr := NewManager(t.TempDir(),
			WithHTTPClient(srv.Client()),
			WithReleaseProvider(&PyPIReleaseProvider{Client: srv.Client(), BaseURL: srv.URL}),
			WithLookPath(func(name string) (string, error) {
				if name == "uv" {
					return fakeUV, nil
				}
				return "", os.ErrNotExist
			}),
		)
		plantV1(t, mgr)
		res := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "pylsp", ForceCheck: true})
		if res.Action != SyncFailed {
			t.Fatalf("expected SyncFailed when dep missing on trusted PyPI despite UV_FIND_LINKS, got %+v", res)
		}
		if st, _ := mgr.State("pylsp"); st.ActiveVersion != "1.0.0" {
			t.Fatalf("v1 corrupted: %+v", st)
		}
	})

	t.Run("tampered-transitive-dep-rejected-by-sha256-and-preserves-v1", func(t *testing.T) {
		serveDepMode = "tampered"
		mgr := NewManager(t.TempDir(),
			WithHTTPClient(srv.Client()),
			WithReleaseProvider(&PyPIReleaseProvider{Client: srv.Client(), BaseURL: srv.URL}),
			WithLookPath(func(name string) (string, error) {
				if name == "uv" {
					return fakeUV, nil
				}
				return "", os.ErrNotExist
			}),
		)
		plantV1(t, mgr)
		res := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "pylsp", ForceCheck: true})
		if res.Action != SyncFailed || !errors.Is(res.Err, ErrChecksumMismatch) {
			t.Fatalf("expected SyncFailed with ErrChecksumMismatch for tampered dep, got %+v", res)
		}
		if st, _ := mgr.State("pylsp"); st.ActiveVersion != "1.0.0" {
			t.Fatalf("v1 corrupted after tampered dep: %+v", st)
		}
	})

	t.Run("verified-transitive-dep-succeeds-with-scrubbed-uv-env", func(t *testing.T) {
		serveDepMode = "valid"
		_ = os.Remove(uvEnvLog)
		mgr := NewManager(t.TempDir(),
			WithHTTPClient(srv.Client()),
			WithReleaseProvider(&PyPIReleaseProvider{Client: srv.Client(), BaseURL: srv.URL}),
			WithLookPath(func(name string) (string, error) {
				if name == "uv" {
					return fakeUV, nil
				}
				return "", os.ErrNotExist
			}),
		)
		res := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "pylsp", ForceCheck: true})
		if res.Action != SyncInstalled || res.State.ActiveVersion != "2.0.0" {
			t.Fatalf("expected SyncInstalled 2.0.0, got %+v", res)
		}
		envData, err := os.ReadFile(uvEnvLog)
		if err != nil {
			t.Fatal(err)
		}
		envStr := string(envData)
		for _, forbidden := range []string{"UV_FIND_LINKS=", "PIP_FIND_LINKS=", "UV_INDEX_URL=", "PIP_INDEX_URL="} {
			if strings.Contains(envStr, forbidden) {
				t.Fatalf("uv subprocess inherited forbidden env %q:\n%s", forbidden, envStr)
			}
		}
		if !strings.Contains(envStr, "UV_NO_CONFIG=1") {
			t.Fatalf("uv subprocess missing UV_NO_CONFIG=1:\n%s", envStr)
		}
	})
}

// TestRound6P1_DFailClosedPEP508AndMetadataValidation verifies P1-D:
//   - Nested parenthesized markers like `(extra == 'test' or os_name == 'posix') and python_version >= '3'`
//     evaluate accurately to true on POSIX Python >= 3 (detecting `reviewhelper`).
//   - Pure extra markers `(extra == 'dev')` evaluate to false (skipped).
//   - Unknown marker variables, malformed markers, missing/empty/duplicate/wrong-dist
//     METADATA files, missing Name/Version, non-RFC822 lines, and empty Requires-Dist
//     all fail closed with an error (never fast-pathed as self-contained).
func TestRound6P1_DFailClosedPEP508AndMetadataValidation(t *testing.T) {
	posixEnv := pep508Env{
		OSName:                       "posix",
		SysPlatform:                  "darwin",
		PlatformSystem:               "Darwin",
		PlatformMachine:              "arm64",
		PlatformPythonImplementation: "CPython",
		ImplementationName:           "cpython",
		PythonVersion:                "3.12",
		PythonFullVersion:            "3.12.4",
	}

	t.Run("nested-parenthesized-or-and-marker-evaluates-true", func(t *testing.T) {
		whl := filepath.Join(t.TempDir(), "demo-1.0.0-py3-none-any.whl")
		if err := os.WriteFile(whl, makeTestWheelWithMetadata(t, "demo", "1.0.0", []string{
			"reviewhelper>=1; (extra == 'test' or os_name == 'posix') and python_version >= '3'",
			"pytest>=8; (extra == 'dev')",
		}, ""), 0o644); err != nil {
			t.Fatal(err)
		}
		needsDeps, deps, err := wheelRequiresExternalDeps(whl, "demo", posixEnv, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !needsDeps || len(deps) != 1 || deps[0].NormName != "reviewhelper" {
			t.Fatalf("got (needsDeps=%v, deps=%+v), want true + [reviewhelper]", needsDeps, deps)
		}
	})

	t.Run("malformed-empty-duplicate-mismatched-metadata-fail-closed", func(t *testing.T) {
		cases := []struct {
			name    string
			entries map[string]string
			expDist string
		}{
			{
				name:    "missing-metadata",
				entries: map[string]string{"demo/__init__.py": ""},
				expDist: "demo",
			},
			{
				name: "empty-metadata",
				entries: map[string]string{
					"demo-1.0.0.dist-info/METADATA": "   \n",
				},
				expDist: "demo",
			},
			{
				name: "duplicate-metadata",
				entries: map[string]string{
					"demo-1.0.0.dist-info/METADATA":  "Metadata-Version: 2.1\nName: demo\nVersion: 1.0.0\n",
					"other-1.0.0.dist-info/METADATA": "Metadata-Version: 2.1\nName: other\nVersion: 1.0.0\n",
				},
				expDist: "demo",
			},
			{
				name: "wrong-dist-name",
				entries: map[string]string{
					"other-1.0.0.dist-info/METADATA": "Metadata-Version: 2.1\nName: other\nVersion: 1.0.0\n",
				},
				expDist: "demo",
			},
			{
				name: "missing-version-header",
				entries: map[string]string{
					"demo-1.0.0.dist-info/METADATA": "Metadata-Version: 2.1\nName: demo\n",
				},
				expDist: "demo",
			},
			{
				name: "malformed-line-missing-colon",
				entries: map[string]string{
					"demo-1.0.0.dist-info/METADATA": "Metadata-Version: 2.1\nName: demo\nVersion: 1.0.0\nNOT_A_HEADER_LINE\n",
				},
				expDist: "demo",
			},
			{
				name: "empty-requires-dist",
				entries: map[string]string{
					"demo-1.0.0.dist-info/METADATA": "Metadata-Version: 2.1\nName: demo\nVersion: 1.0.0\nRequires-Dist:   \n",
				},
				expDist: "demo",
			},
			{
				name: "unknown-marker-var",
				entries: map[string]string{
					"demo-1.0.0.dist-info/METADATA": "Metadata-Version: 2.1\nName: demo\nVersion: 1.0.0\nRequires-Dist: helper>=1; unknown_marker_var == '1'\n",
				},
				expDist: "demo",
			},
			{
				name: "unclosed-paren-marker",
				entries: map[string]string{
					"demo-1.0.0.dist-info/METADATA": "Metadata-Version: 2.1\nName: demo\nVersion: 1.0.0\nRequires-Dist: helper>=1; (os_name == 'posix'\n",
				},
				expDist: "demo",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				whl := filepath.Join(t.TempDir(), "test.whl")
				if err := os.WriteFile(whl, makeRawZipWheel(t, tc.entries), 0o644); err != nil {
					t.Fatal(err)
				}
				needsDeps, _, err := wheelRequiresExternalDeps(whl, tc.expDist, posixEnv, nil)
				if err == nil || !needsDeps {
					t.Fatalf("%s: expected fail-closed error and needsDeps=true, got (needsDeps=%v, err=%v)", tc.name, needsDeps, err)
				}
			})
		}
	})
}

// TestRound6P1_EAndP2_bStrictProtocolHealthProbe verifies P1-E and P2-b:
//   - (a) --help exits 0 but server startup crashes -> FAILS and preserves v1.
//   - (b) Server prints `Content-Length: 2\r\n\r\n{}` and exits 1 -> FAILS and preserves v1.
//   - (c) basedpyright requiring `--stdio` catalog launch args -> PASSES health check.
//   - (d) Valid DAP adapter (`dlv dap`) -> PASSES framed DAP initialize handshake.
func TestRound6P1_EAndP2_bStrictProtocolHealthProbe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock servers")
	}

	runPylspInstall := func(t *testing.T, script string, plantOld bool) (SyncToolResult, *Manager) {
		t.Helper()
		fakeUV := filepath.Join(t.TempDir(), "uv")
		uvScript := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "venv" ]; then
  VENV="$2"
  mkdir -p "$VENV/bin"
  printf '#!/bin/sh\nexit 0\n' > "$VENV/bin/python"
  chmod +x "$VENV/bin/python"
  exit 0
fi
VENV_PY=""
while [ $# -gt 0 ]; do
  if [ "$1" = "--python" ]; then VENV_PY="$2"; shift 2; continue; fi
  shift
done
VENV_BIN=$(dirname "$VENV_PY")
cat <<'EOF' > "$VENV_BIN/pylsp"
%sEOF
chmod +x "$VENV_BIN/pylsp"
exit 0
`, script)
		if err := os.WriteFile(fakeUV, []byte(uvScript), 0o755); err != nil {
			t.Fatal(err)
		}
		wheel := makeTestWheelWithMetadata(t, "python_lsp_server", "2.0.0", nil, "")
		sum := sha256.Sum256(wheel)
		hexSum := hex.EncodeToString(sum[:])

		var srvURL string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/pypi/python-lsp-server/json":
				_, _ = fmt.Fprintf(w, `{"info":{"version":"2.0.0"},"urls":[{"filename":"python_lsp_server-2.0.0-py3-none-any.whl","packagetype":"bdist_wheel","url":"%s/wheels/python_lsp_server-2.0.0-py3-none-any.whl","digests":{"sha256":%q}}]}`, srvURL, hexSum)
			case "/wheels/python_lsp_server-2.0.0-py3-none-any.whl":
				_, _ = w.Write(wheel)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)
		srvURL = srv.URL

		mgr := NewManager(t.TempDir(),
			WithHTTPClient(srv.Client()),
			WithReleaseProvider(&PyPIReleaseProvider{Client: srv.Client(), BaseURL: srv.URL}),
			WithLookPath(func(name string) (string, error) {
				if name == "uv" {
					return fakeUV, nil
				}
				return "", os.ErrNotExist
			}),
		)
		if plantOld {
			v1Dir := filepath.Join(mgr.ToolsDir(), "pylsp", "1.0.0")
			if err := os.MkdirAll(v1Dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(v1Dir, "pylsp"), []byte("#!/bin/sh\necho 1.0.0\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "pylsp", "state.json"), []byte(`{"toolId":"pylsp","activeVersion":"1.0.0","activeBinary":"pylsp","lastKnownGoodVersion":"1.0.0","ownedVersions":{"1.0.0":{"binary":"pylsp"}}}`), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "pylsp", ForceCheck: true}), mgr
	}

	t.Run("help-exits-0-but-server-crashes-fails-and-preserves-v1", func(t *testing.T) {
		script := `#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "usage: pylsp [--help]" >&2
  exit 2
fi
if [ "$1" = "--help" ]; then
  echo "usage: pylsp [options]"
  exit 0
fi
echo "ModuleNotFoundError: No module named broken_lsp" >&2
exit 1
`
		res, mgr := runPylspInstall(t, script, true)
		if res.Action != SyncFailed || !errors.Is(res.Err, ErrInvalidExecutable) {
			t.Fatalf("expected SyncFailed with ErrInvalidExecutable when --help succeeds but server crashes, got %+v", res)
		}
		if st, _ := mgr.State("pylsp"); st.ActiveVersion != "1.0.0" {
			t.Fatalf("v1 corrupted: %+v", st)
		}
	})

	t.Run("bogus-content-length-empty-json-and-exit-1-fails-and-preserves-v1", func(t *testing.T) {
		script := `#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "usage: pylsp" >&2
  exit 2
fi
printf 'Content-Length: 2\r\n\r\n{}'
exit 1
`
		res, mgr := runPylspInstall(t, script, true)
		if res.Action != SyncFailed || !errors.Is(res.Err, ErrInvalidExecutable) {
			t.Fatalf("expected SyncFailed with ErrInvalidExecutable for bogus Content-Length frame, got %+v", res)
		}
		if st, _ := mgr.State("pylsp"); st.ActiveVersion != "1.0.0" {
			t.Fatalf("v1 corrupted: %+v", st)
		}
	})

	t.Run("basedpyright-requiring-stdio-catalog-arg-passes-health-probe", func(t *testing.T) {
		bpSpec, ok := LookupSpec("basedpyright")
		if !ok {
			t.Fatal("basedpyright spec missing")
		}
		if !slices.Contains(bpSpec.LaunchArgs, "--stdio") {
			t.Fatalf("basedpyright LaunchArgs = %v, want [--stdio]", bpSpec.LaunchArgs)
		}
		bin := filepath.Join(t.TempDir(), "basedpyright-langserver")
		// Strictly rejects missing --stdio (just like real basedpyright-langserver!).
		script := `#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "basedpyright 1.40.2"
  exit 0
fi
if [ "$1" != "--stdio" ]; then
  echo "Connection input stream is not set. Use --stdio" >&2
  exit 1
fi
BODY='{"jsonrpc":"2.0","id":1,"result":{"capabilities":{}}}'
printf "Content-Length: %d\r\n\r\n%s" "${#BODY}" "$BODY"
exit 0
`
		if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		mgr := NewManager(t.TempDir())
		if err := mgr.verifyBinaryRuntimeHealth(context.Background(), bin, "", bpSpec, os.Environ(), true); err != nil {
			t.Fatalf("basedpyright health probe with --stdio failed: %v", err)
		}
	})

	t.Run("dap-initialize-handshake-passes-with-catalog-args", func(t *testing.T) {
		ncSpec, ok := LookupSpec("netcoredbg")
		if !ok {
			t.Fatal("netcoredbg spec missing")
		}
		bin := filepath.Join(t.TempDir(), "netcoredbg")
		script := `#!/bin/sh
if [ "$1" != "--interpreter=vscode" ]; then
  echo "expected --interpreter=vscode arg" >&2
  exit 1
fi
BODY='{"seq":1,"type":"response","request_seq":1,"command":"initialize","success":true,"body":{}}'
printf "Content-Length: %d\r\n\r\n%s" "${#BODY}" "$BODY"
exit 0
`
		if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		mgr := NewManager(t.TempDir())
		if err := mgr.verifyBinaryRuntimeHealth(context.Background(), bin, "", ncSpec, os.Environ(), true); err != nil {
			t.Fatalf("netcoredbg stdio dap health probe failed: %v", err)
		}
	})
}

// TestRound6P1_GManualRollbackInvalidatesGoodAndNeverRevivesRejected verifies P1-G:
//   - Install & confirm v1 -> install & confirm v2 (LastKnownGood = v2) ->
//     manual Rollback to v1 (no restart confirmation; RejectedVersions = [v2]) ->
//     LastKnownGoodVersion MUST NOT remain v2!
//   - Subsequent failed upgrade v3 / ForceCheck v4 MUST NEVER revive rejected v2!
func TestRound6P1_GManualRollbackInvalidatesGoodAndNeverRevivesRejected(t *testing.T) {
	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	provider, srv := newSyncMockServer(t)
	provider.setRelease("ruff", "1.0.0", makeValidTestExecutablePayload("1.0.0"))
	mgr := NewManager(t.TempDir(),
		WithHTTPClient(srv.Client()),
		WithReleaseProvider(provider),
		WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
		WithClock(func() time.Time { return now }),
		WithCheckInterval(1*time.Hour),
	)

	// 1. Install & confirm v1.0.0.
	if r := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); r.Action != SyncInstalled {
		t.Fatalf("install v1 = %+v", r)
	}
	mgr.ConfirmVersionHealthy("ruff", "1.0.0")

	// 2. Upgrade & confirm v2.0.0 -> LastKnownGoodVersion = 2.0.0.
	provider.setRelease("ruff", "2.0.0", makeValidTestExecutablePayload("2.0.0"))
	now = now.Add(2 * time.Hour)
	if r := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); r.Action != SyncUpgraded {
		t.Fatalf("upgrade v2 = %+v", r)
	}
	mgr.ConfirmVersionHealthy("ruff", "2.0.0")
	if st, _ := mgr.State("ruff"); st.LastKnownGoodVersion != "2.0.0" {
		t.Fatalf("expected LastKnownGood=2.0.0, got %+v", st)
	}

	// 3. Manual rollback to v1.0.0 (WITHOUT calling ConfirmVersionHealthy on v1).
	rolled, err := mgr.Rollback("ruff")
	if err != nil {
		t.Fatalf("Rollback to v1 failed: %v", err)
	}
	if rolled.ActiveVersion != "1.0.0" || !slices.Contains(rolled.RejectedVersions, "2.0.0") {
		t.Fatalf("unexpected rollback state: %+v", rolled)
	}
	if rolled.LastKnownGoodVersion == "2.0.0" {
		t.Fatalf("manual rollback left rejected 2.0.0 in LastKnownGoodVersion: %+v", rolled)
	}

	// 4. Upgrade to broken v3.0.0 and trigger ReportVersionStartFailure -> MUST recover to 1.0.0, NEVER rejected 2.0.0!
	provider.setRelease("ruff", "3.0.0", makeValidTestExecutablePayload("3.0.0"))
	now = now.Add(2 * time.Hour)
	if r := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff", ForceCheck: true}); r.Action != SyncUpgraded || r.State.ActiveVersion != "3.0.0" {
		t.Fatalf("upgrade v3 = %+v", r)
	}
	rec, didRollback, err := mgr.ReportVersionStartFailure("ruff", "3.0.0")
	if err != nil || !didRollback || rec.ActiveVersion != "1.0.0" {
		t.Fatalf("recovery from broken v3 = (active=%q, didRollback=%v, err=%v), want 1.0.0", rec.ActiveVersion, didRollback, err)
	}
	if rec.ActiveVersion == "2.0.0" {
		t.Fatal("auto-recovery illegally revived rejected version 2.0.0!")
	}

	// 5. Even if v1 directory is deleted on disk and ForceCheck v4 fails, auto-recovery
	//    MUST return an error rather than reviving rejected v2.0.0!
	provider.setRelease("ruff", "4.0.0", makeValidTestExecutablePayload("4.0.0"))
	now = now.Add(2 * time.Hour)
	if r := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff", ForceCheck: true}); r.Action != SyncUpgraded || r.State.ActiveVersion != "4.0.0" {
		t.Fatalf("upgrade v4 = %+v", r)
	}
	if err := os.RemoveAll(filepath.Join(mgr.ToolsDir(), "ruff", "1.0.0")); err != nil {
		t.Fatal(err)
	}
	rec4, didRollback4, err4 := mgr.ReportVersionStartFailure("ruff", "4.0.0")
	if didRollback4 || rec4.ActiveVersion == "2.0.0" || err4 == nil {
		t.Fatalf("expected error (and NEVER revive rejected 2.0.0) when v1 unavailable, got (active=%q, didRollback=%v, err=%v)", rec4.ActiveVersion, didRollback4, err4)
	}
}
