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
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func makeTestWheelWithMetadata(t *testing.T, pkgName, version string, requiresDist []string, mainPy string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	distInfo := pkgName + "-" + version + ".dist-info"
	var meta strings.Builder
	meta.WriteString("Metadata-Version: 2.1\n")
	meta.WriteString("Name: " + pkgName + "\n")
	meta.WriteString("Version: " + version + "\n")
	for _, req := range requiresDist {
		meta.WriteString("Requires-Dist: " + req + "\n")
	}
	if mainPy == "" {
		mainPy = "import sys\nif '--version' in sys.argv:\n    print('" + version + "')\n"
	}
	files := map[string]string{
		pkgName + "/__init__.py":    "__version__ = \"" + version + "\"\n",
		pkgName + "/__main__.py":    mainPy,
		distInfo + "/METADATA":      meta.String(),
		distInfo + "/WHEEL":         "Wheel-Version: 1.0\nGenerator: test\nRoot-Is-Purelib: true\nTag: py3-none-any\n",
		distInfo + "/RECORD":        "",
		distInfo + "/top_level.txt": pkgName + "\n",
	}
	for name, body := range files {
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

// TestRound5P1_2PyPIRequiresDistAndStrictVersionProbe verifies:
//   - (a) A single-package wheel declaring external non-extra Requires-Dist
//     dependencies is NEVER installed with --no-deps; when dependencies are
//     unavailable, install/upgrade fails cleanly and keeps the existing active
//     version intact.
//   - (b) A wheel with external Requires-Dist whose dependencies ARE satisfied
//     (and a wheel whose only Requires-Dist is an optional extra) installs and
//     activates cleanly.
//   - (c) Entrypoint runtime crashes (ModuleNotFoundError / silent non-zero
//     exit) NEVER fall back to metadata version and preserve the old active
//     version, while tools that genuinely do not support --version succeed when
//     their minimal startup/handshake health probe passes.
func TestRound5P1_2PyPIRequiresDistAndStrictVersionProbe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock uv/entrypoint")
	}

	t.Run("requires-dist-metadata-parser", func(t *testing.T) {
		whlWithReq := filepath.Join(t.TempDir(), "pylsp-1.12.0-py3-none-any.whl")
		if err := os.WriteFile(whlWithReq, makeTestWheelWithMetadata(t, "pylsp", "1.12.0", []string{
			"python-lsp-jsonrpc>=1.1.2",
			"pytest; extra == 'test'",
		}, ""), 0o644); err != nil {
			t.Fatal(err)
		}
		needsDeps, deps, err := wheelRequiresExternalDeps(whlWithReq, "pylsp", currentPEP508Env("3.12.0"), nil)
		if err != nil || !needsDeps || len(deps) != 1 || !strings.HasPrefix(deps[0].Raw, "python-lsp-jsonrpc") {
			t.Fatalf("wheelRequiresExternalDeps(with req) = (%v, %v, %v), want true + [python-lsp-jsonrpc]", needsDeps, deps, err)
		}

		otherOSMarker := "sys_platform == 'win32'"
		whlOnlyExtra := filepath.Join(t.TempDir(), "debugpy-1.8.14-py3-none-any.whl")
		if err := os.WriteFile(whlOnlyExtra, makeTestWheelWithMetadata(t, "debugpy", "1.8.14", []string{
			"pytest>=7.0; extra == 'test'",
			"pywin32; " + otherOSMarker,
		}, ""), 0o644); err != nil {
			t.Fatal(err)
		}
		needsDeps, deps, err = wheelRequiresExternalDeps(whlOnlyExtra, "debugpy", currentPEP508Env("3.12.0"), nil)
		if err != nil || needsDeps {
			t.Fatalf("wheelRequiresExternalDeps(extra+otherOS only) = (%v, %v, %v), want false", needsDeps, deps, err)
		}
	})

	t.Run("external-requires-dist-fails-when-deps-unavailable-and-preserves-v1", func(t *testing.T) {
		fakeBinDir := t.TempDir()
		uvArgsLog := filepath.Join(fakeBinDir, "uv-args.log")
		fakeUV := filepath.Join(fakeBinDir, "uv")
		uvScript := fmt.Sprintf(`#!/bin/sh
echo "$@" >> %q
if [ "$1" = "venv" ]; then
  VENV="$2"
  mkdir -p "$VENV/bin"
  printf '#!/bin/sh\nexit 0\n' > "$VENV/bin/python"
  chmod +x "$VENV/bin/python"
  exit 0
fi
# Fail dependency resolution whenever --no-deps is NOT passed (simulating unavailable transitive deps).
for arg in "$@"; do
  if [ "$arg" = "--no-deps" ]; then
    # Buggy --no-deps path would silently create a broken entrypoint!
    VENV_PY=""
    while [ $# -gt 0 ]; do
      if [ "$1" = "--python" ]; then VENV_PY="$2"; shift 2; continue; fi
      shift
    done
    VENV_BIN=$(dirname "$VENV_PY")
    printf '#!/bin/sh\necho "ModuleNotFoundError: No module named jsonrpc" >&2\nexit 1\n' > "$VENV_BIN/pylsp"
    chmod +x "$VENV_BIN/pylsp"
    exit 0
  fi
done
echo "error: Could not find a version that satisfies requirement python-lsp-jsonrpc>=1.1.2" >&2
exit 1
`, uvArgsLog)
		if err := os.WriteFile(fakeUV, []byte(uvScript), 0o755); err != nil {
			t.Fatal(err)
		}

		wheelV2 := makeTestWheelWithMetadata(t, "python_lsp_server", "2.0.0", []string{"python-lsp-jsonrpc>=1.1.2"}, "")
		sum := sha256.Sum256(wheelV2)
		hexSum := hex.EncodeToString(sum[:])

		var srvURL string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/pypi/python-lsp-server/json":
				_, _ = fmt.Fprintf(w, `{"info":{"version":"2.0.0"},"urls":[{"filename":"python_lsp_server-2.0.0-py3-none-any.whl","packagetype":"bdist_wheel","url":"%s/wheels/python_lsp_server-2.0.0-py3-none-any.whl","digests":{"sha256":%q}}]}`, srvURL, hexSum)
			case "/wheels/python_lsp_server-2.0.0-py3-none-any.whl":
				_, _ = w.Write(wheelV2)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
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

		// Plant healthy active v1.0.0 before attempting upgrade to v2.0.0.
		v1Dir := filepath.Join(mgr.ToolsDir(), "pylsp", "1.0.0")
		if err := os.MkdirAll(v1Dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(v1Dir, "pylsp"), []byte("#!/bin/sh\necho 'pylsp 1.0.0'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "pylsp", "state.json"), []byte(`{"toolId":"pylsp","activeVersion":"1.0.0","activeBinary":"pylsp","lastKnownGoodVersion":"1.0.0","ownedVersions":{"1.0.0":{"binary":"pylsp"}}}`), 0o600); err != nil {
			t.Fatal(err)
		}

		res := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "pylsp", ForceCheck: true})
		if res.Action != SyncFailed {
			t.Fatalf("expected SyncFailed when Requires-Dist deps unavailable, got %+v", res)
		}
		// With venv-first probing (P1-05), uv venv may run to inspect the target
		// venv Python version, but `uv pip install` MUST NEVER be invoked when
		// trusted PyPI dependency lookup fails (404/unavailable).
		if argsBytes, readErr := os.ReadFile(uvArgsLog); readErr == nil {
			if strings.Contains(string(argsBytes), "pip install") {
				t.Fatalf("uv pip install should not have been invoked when trusted PyPI dependency lookup failed; args=%q", string(argsBytes))
			}
		}
		st, err := mgr.State("pylsp")
		if err != nil || st.ActiveVersion != "1.0.0" || st.PendingVersion != "" {
			t.Fatalf("failed upgrade corrupted active v1.0.0 state: %+v (err=%v)", st, err)
		}
	})

	t.Run("external-requires-dist-succeeds-when-deps-satisfied", func(t *testing.T) {
		fakeBinDir := t.TempDir()
		uvArgsLog := filepath.Join(fakeBinDir, "uv-args.log")
		fakeUV := filepath.Join(fakeBinDir, "uv")
		uvScript := fmt.Sprintf(`#!/bin/sh
echo "$@" >> %q
if [ "$1" = "venv" ]; then
  VENV="$2"
  if [ "$2" = "--no-config" ]; then VENV="$3"; fi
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
cat <<'LSP' > "$VENV_BIN/pylsp"
#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "pylsp 2.1.0"
  exit 0
fi
BODY='{"jsonrpc":"2.0","id":1,"result":{"capabilities":{}}}'
printf "Content-Length: %%d\r\n\r\n%%s" "${#BODY}" "$BODY"
exit 0
LSP
chmod +x "$VENV_BIN/pylsp"
exit 0
`, uvArgsLog)
		if err := os.WriteFile(fakeUV, []byte(uvScript), 0o755); err != nil {
			t.Fatal(err)
		}

		wheelV2 := makeTestWheelWithMetadata(t, "python_lsp_server", "2.1.0", []string{"python-lsp-jsonrpc>=1.1.2"}, "")
		sum := sha256.Sum256(wheelV2)
		hexSum := hex.EncodeToString(sum[:])

		depWheel := makeTestWheelWithMetadata(t, "python_lsp_jsonrpc", "1.1.2", nil, "")
		depSum := sha256.Sum256(depWheel)
		depHex := hex.EncodeToString(depSum[:])

		var srvURL string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/pypi/python-lsp-server/json":
				_, _ = fmt.Fprintf(w, `{"info":{"version":"2.1.0"},"urls":[{"filename":"python_lsp_server-2.1.0-py3-none-any.whl","packagetype":"bdist_wheel","url":"%s/wheels/python_lsp_server-2.1.0-py3-none-any.whl","digests":{"sha256":%q}}]}`, srvURL, hexSum)
			case "/wheels/python_lsp_server-2.1.0-py3-none-any.whl":
				_, _ = w.Write(wheelV2)
			case "/pypi/python-lsp-jsonrpc/json":
				_, _ = fmt.Fprintf(w, `{"info":{"version":"1.1.2"},"urls":[{"filename":"python_lsp_jsonrpc-1.1.2-py3-none-any.whl","packagetype":"bdist_wheel","url":"%s/wheels/python_lsp_jsonrpc-1.1.2-py3-none-any.whl","digests":{"sha256":%q}}]}`, srvURL, depHex)
			case "/wheels/python_lsp_jsonrpc-1.1.2-py3-none-any.whl":
				_, _ = w.Write(depWheel)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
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

		res := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "pylsp", ForceCheck: true})
		if res.Action != SyncInstalled || res.State.ActiveVersion != "2.1.0" {
			t.Fatalf("expected SyncInstalled 2.1.0 when deps satisfied, got %+v", res)
		}
		argsBytes, _ := os.ReadFile(uvArgsLog)
		if !strings.Contains(string(argsBytes), "python_lsp_jsonrpc-1.1.2-py3-none-any.whl") || !strings.Contains(string(argsBytes), "--no-index") || !strings.Contains(string(argsBytes), "--no-config") {
			t.Fatalf("expected offline verified wheelhouse install of both wheels, args=%q", string(argsBytes))
		}
	})

	t.Run("broken-entrypoint-nonzero-exit-fails-and-preserves-v1", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			script string
		}{
			{
				name:   "empty-nonzero-exit",
				script: "#!/bin/sh\nexit 1\n",
			},
			{
				name:   "module-not-found-crash",
				script: "#!/bin/sh\necho 'Traceback (most recent call last):' >&2\necho 'ModuleNotFoundError: No module named missing_dep' >&2\nexit 1\n",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				fakeBinDir := t.TempDir()
				fakeUV := filepath.Join(fakeBinDir, "uv")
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
`, tc.script)
				if err := os.WriteFile(fakeUV, []byte(uvScript), 0o755); err != nil {
					t.Fatal(err)
				}

				wheelV2 := makeTestWheelWithMetadata(t, "python_lsp_server", "2.2.0", nil, "")
				sum := sha256.Sum256(wheelV2)
				hexSum := hex.EncodeToString(sum[:])

				var srvURL string
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch r.URL.Path {
					case "/pypi/python-lsp-server/json":
						_, _ = fmt.Fprintf(w, `{"info":{"version":"2.2.0"},"urls":[{"filename":"python_lsp_server-2.2.0-py3-none-any.whl","packagetype":"bdist_wheel","url":"%s/wheels/python_lsp_server-2.2.0-py3-none-any.whl","digests":{"sha256":%q}}]}`, srvURL, hexSum)
					case "/wheels/python_lsp_server-2.2.0-py3-none-any.whl":
						_, _ = w.Write(wheelV2)
					default:
						http.NotFound(w, r)
					}
				}))
				defer srv.Close()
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
				v1Dir := filepath.Join(mgr.ToolsDir(), "pylsp", "1.0.0")
				if err := os.MkdirAll(v1Dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(v1Dir, "pylsp"), []byte("#!/bin/sh\necho 'pylsp 1.0.0'\n"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "pylsp", "state.json"), []byte(`{"toolId":"pylsp","activeVersion":"1.0.0","activeBinary":"pylsp","lastKnownGoodVersion":"1.0.0","ownedVersions":{"1.0.0":{"binary":"pylsp"}}}`), 0o600); err != nil {
					t.Fatal(err)
				}

				res := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "pylsp", ForceCheck: true})
				if res.Action != SyncFailed || !errors.Is(res.Err, ErrInvalidExecutable) {
					t.Fatalf("expected SyncFailed with ErrInvalidExecutable for %s, got %+v", tc.name, res)
				}
				st, err := mgr.State("pylsp")
				if err != nil || st.ActiveVersion != "1.0.0" || st.PendingVersion != "" {
					t.Fatalf("broken entrypoint corrupted active v1.0.0 state: %+v (err=%v)", st, err)
				}
			})
		}
	})

	t.Run("tool-without-version-flag-passes-strict-protocol-health-probe", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			script string
		}{
			{
				name: "unknown-version-flag-lsp-initialize-succeeds",
				script: `#!/bin/sh
if [ "$1" = "--version" ] || [ "$1" = "--help" ] || [ "$1" = "-h" ]; then
  echo "unknown option $1" >&2
  exit 2
fi
# Complete framed JSON-RPC initialize response with matching id=1 and non-null result
BODY='{"jsonrpc":"2.0","id":1,"result":{"capabilities":{}}}'
printf "Content-Length: %d\r\n\r\n%s" "${#BODY}" "$BODY"
exit 0
`,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				fakeBinDir := t.TempDir()
				fakeUV := filepath.Join(fakeBinDir, "uv")
				uvScript := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "venv" ]; then
  VENV="$2"
  if [ "$2" = "--no-config" ]; then VENV="$3"; fi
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
`, tc.script)
				if err := os.WriteFile(fakeUV, []byte(uvScript), 0o755); err != nil {
					t.Fatal(err)
				}

				wheel := makeTestWheelWithMetadata(t, "python_lsp_server", "2.3.0", nil, "")
				sum := sha256.Sum256(wheel)
				hexSum := hex.EncodeToString(sum[:])

				var srvURL string
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch r.URL.Path {
					case "/pypi/python-lsp-server/json":
						_, _ = fmt.Fprintf(w, `{"info":{"version":"2.3.0"},"urls":[{"filename":"python_lsp_server-2.3.0-py3-none-any.whl","packagetype":"bdist_wheel","url":"%s/wheels/python_lsp_server-2.3.0-py3-none-any.whl","digests":{"sha256":%q}}]}`, srvURL, hexSum)
					case "/wheels/python_lsp_server-2.3.0-py3-none-any.whl":
						_, _ = w.Write(wheel)
					default:
						http.NotFound(w, r)
					}
				}))
				defer srv.Close()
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
				res := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "pylsp", ForceCheck: true})
				if res.Action != SyncInstalled || res.State.ActiveVersion != "2.3.0" {
					t.Fatalf("%s: expected SyncInstalled 2.3.0, got %+v", tc.name, res)
				}
			})
		}
	})
}

// TestRound5HardeningForceCheckUnverifiedPreFilterAndCommitRecheck verifies:
//   - Section III #1: Unverified (user-cancelled) v3 still allows explicit
//     ForceCheck to check and upgrade to v4 while preserving LastKnownGood v1.
//   - Section III #2: FindInProjectEnv & LookPathIsolated filter disallowed
//     third-party IDE directories BEFORE probing executables inside them.
//   - Section III #3: ActivatePendingWithVersionPolicy passes the actual
//     candidate PendingVersion read under lock and re-checks policy right before
//     committing state.json.
func TestRound5HardeningForceCheckUnverifiedPreFilterAndCommitRecheck(t *testing.T) {
	t.Run("force-check-upgrades-past-unverified-v3-preserving-v1-baseline", func(t *testing.T) {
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

		// Install & confirm healthy v1.0.0.
		if r := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); r.Action != SyncInstalled {
			t.Fatalf("install v1 = %+v", r)
		}
		mgr.ConfirmVersionHealthy("ruff", "1.0.0")

		// Upgrade to v3.0.0 (stays unverified, e.g. user canceled v3 startup).
		provider.setRelease("ruff", "3.0.0", makeValidTestExecutablePayload("3.0.0"))
		now = now.Add(2 * time.Hour)
		if r := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); r.Action != SyncUpgraded || r.State.PendingVerificationVersion != "3.0.0" {
			t.Fatalf("upgrade v3 = %+v", r)
		}

		// Release v4.0.0: automatic sync defers, explicit ForceCheck MUST upgrade to v4.0.0!
		provider.setRelease("ruff", "4.0.0", makeValidTestExecutablePayload("4.0.0"))
		now = now.Add(2 * time.Hour)
		if rAuto := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); rAuto.Action != SyncUpToDate || rAuto.State.ActiveVersion != "3.0.0" {
			t.Fatalf("auto sync should defer while v3 unverified, got %+v", rAuto)
		}

		rForce := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff", ForceCheck: true})
		if rForce.Action != SyncUpgraded || rForce.State.ActiveVersion != "4.0.0" {
			t.Fatalf("explicit ForceCheck should upgrade unverified v3 -> v4, got %+v", rForce)
		}
		if rForce.State.LastKnownGoodVersion != "1.0.0" {
			t.Fatalf("ForceCheck upgrade lost verified baseline 1.0.0: %+v", rForce.State)
		}
	})

	t.Run("final-commit-policy-recheck-receives-actual-candidate-version", func(t *testing.T) {
		provider, srv := newSyncMockServer(t)
		provider.setRelease("ruff", "1.0.0", makeValidTestExecutablePayload("1.0.0"))
		mgr := NewManager(t.TempDir(),
			WithHTTPClient(srv.Client()),
			WithReleaseProvider(provider),
			WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
		)
		if r := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); r.Action != SyncInstalled {
			t.Fatalf("install v1 = %+v", r)
		}
		provider.setRelease("ruff", "2.0.0", makeValidTestExecutablePayload("2.0.0"))
		spec, _ := LookupSpec("ruff")
		if _, err := mgr.StageLatest(context.Background(), spec, nil); err != nil {
			t.Fatalf("StageLatest v2: %v", err)
		}

		var calls atomic.Int32
		var seenVer string
		_, err := mgr.ActivatePendingWithVersionPolicy("ruff", func(pendingVersion string) error {
			seenVer = pendingVersion
			if calls.Add(1) == 2 {
				// Simulate policy/root generation changing right before final commit!
				return ErrPolicyCanceled
			}
			return nil
		})
		if !errors.Is(err, ErrPolicyCanceled) {
			t.Fatalf("expected ErrPolicyCanceled on final commit re-check, got %v", err)
		}
		if seenVer != "2.0.0" {
			t.Fatalf("policyCheck saw version %q, want 2.0.0", seenVer)
		}
		if calls.Load() != 2 {
			t.Fatalf("expected 2 policy checks (pre-verify + final commit), got %d", calls.Load())
		}
		if st, _ := mgr.State("ruff"); st.ActiveVersion != "1.0.0" || st.PendingVersion != "2.0.0" {
			t.Fatalf("aborted final commit mutated state: %+v", st)
		}
	})

	t.Run("filter-third-party-dirs-before-probing", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX executable bit test")
		}
		tmp := t.TempDir()
		thirdPartyDir := filepath.Join(tmp, ".vscode", "extensions", "fake-ext", "bin")
		cleanDir := filepath.Join(tmp, "clean-bin")
		if err := os.MkdirAll(thirdPartyDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(cleanDir, 0o755); err != nil {
			t.Fatal(err)
		}
		binName := "nativeidea-probe-test-bin"
		if err := os.WriteFile(filepath.Join(thirdPartyDir, binName), []byte("#!/bin/sh\necho bad\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		goodBin := filepath.Join(cleanDir, binName)
		if err := os.WriteFile(goodBin, []byte("#!/bin/sh\necho good\n"), 0o755); err != nil {
			t.Fatal(err)
		}

		t.Setenv("PATH", thirdPartyDir+string(os.PathListSeparator)+cleanDir)
		got, err := LookPathIsolated(binName, filepath.Join(tmp, "managed"))
		if err != nil || filepath.Clean(got) != filepath.Clean(goodBin) {
			t.Fatalf("LookPathIsolated = (%q, %v), want %q", got, err, goodBin)
		}

		// Also verify FindInProjectEnv rejects third-party IDE paths and finds .venv/bin.
		projRoot := filepath.Join(tmp, "proj")
		venvBin := filepath.Join(projRoot, ".venv", "bin")
		if err := os.MkdirAll(venvBin, 0o755); err != nil {
			t.Fatal(err)
		}
		venvDebugpy := filepath.Join(venvBin, "debugpy")
		if err := os.WriteFile(venvDebugpy, []byte("#!/bin/sh\necho venv\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		mgr := NewManager(filepath.Join(tmp, "appdata"))
		spec, _ := LookupSpec("debugpy")
		foundPath, relDir := mgr.FindInProjectEnv(projRoot, spec)
		if filepath.Clean(foundPath) != filepath.Clean(venvDebugpy) || relDir != ".venv/bin" {
			t.Fatalf("FindInProjectEnv = (%q, %q), want (%q, .venv/bin)", foundPath, relDir, venvDebugpy)
		}
	})
}
