package toolchain

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
)

// TestRound9P1_CBacktrackingPyPISolverAlphabeticalAndOrderIndependent verifies P1-C:
// The bounded backtracking PyPI solver resolves diamond conflicts regardless of
// BOTH requirement declaration order AND package alphabetical ordering (e.g.
// `zzzbridgepkg` sorting AFTER `reviewhelper` when `reviewhelper 2.0.0` depends
// on an unavailable `leafdep>=2` while `reviewhelper 1.0.0` works with `leafdep 1.0.0`
// or drops `leafdep` altogether).
func TestRound9P1_CBacktrackingPyPISolverAlphabeticalAndOrderIndependent(t *testing.T) {
	runScenario := func(t *testing.T, bridgeName string, rootReqs []string, helper1Deps []string, wantLeaf bool) {
		t.Helper()
		rootWhl, _ := makeRound7Wheel(t, "rootpkg", "1.0.0", rootReqs)
		bridgeWhl, bridgeSHA := makeRound7Wheel(t, bridgeName, "1.0.0", []string{"reviewhelper<2"})
		helper2Whl, helper2SHA := makeRound7Wheel(t, "reviewhelper", "2.0.0", []string{"leafdep>=2"})
		helper1Whl, helper1SHA := makeRound7Wheel(t, "reviewhelper", "1.0.0", helper1Deps)
		// Index ONLY has leafdep 1.0.0 (NO leafdep>=2!).
		leaf1Whl, leaf1SHA := makeRound7Wheel(t, "leafdep", "1.0.0", nil)

		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/pypi/" + bridgeName + "/json":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"info": map[string]any{"version": "1.0.0"},
					"releases": map[string]any{
						"1.0.0": []map[string]any{{
							"filename": bridgeName + "-1.0.0-py3-none-any.whl", "packagetype": "bdist_wheel",
							"url": srv.URL + "/w/bridge-1.0.0.whl", "digests": map[string]any{"sha256": bridgeSHA},
						}},
					},
				})
			case "/pypi/reviewhelper/json":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"info": map[string]any{"version": "2.0.0"},
					"releases": map[string]any{
						"2.0.0": []map[string]any{{
							"filename": "reviewhelper-2.0.0-py3-none-any.whl", "packagetype": "bdist_wheel",
							"url": srv.URL + "/w/helper-2.0.0.whl", "digests": map[string]any{"sha256": helper2SHA},
						}},
						"1.0.0": []map[string]any{{
							"filename": "reviewhelper-1.0.0-py3-none-any.whl", "packagetype": "bdist_wheel",
							"url": srv.URL + "/w/helper-1.0.0.whl", "digests": map[string]any{"sha256": helper1SHA},
						}},
					},
				})
			case "/pypi/leafdep/json":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"info": map[string]any{"version": "1.0.0"},
					"releases": map[string]any{
						"1.0.0": []map[string]any{{
							"filename": "leafdep-1.0.0-py3-none-any.whl", "packagetype": "bdist_wheel",
							"url": srv.URL + "/w/leaf-1.0.0.whl", "digests": map[string]any{"sha256": leaf1SHA},
						}},
					},
				})
			case "/w/bridge-1.0.0.whl":
				_, _ = w.Write(bridgeWhl)
			case "/w/helper-2.0.0.whl":
				_, _ = w.Write(helper2Whl)
			case "/w/helper-1.0.0.whl":
				_, _ = w.Write(helper1Whl)
			case "/w/leaf-1.0.0.whl":
				_, _ = w.Write(leaf1Whl)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		wheelDir := t.TempDir()
		rootPath := filepath.Join(wheelDir, "rootpkg-1.0.0-py3-none-any.whl")
		if err := os.WriteFile(rootPath, rootWhl, 0o600); err != nil {
			t.Fatal(err)
		}
		mgr := NewManager(t.TempDir(), WithHTTPClient(srv.Client()), WithReleaseProvider(&PyPIReleaseProvider{Client: srv.Client(), BaseURL: srv.URL}))
		wheels, err := mgr.resolveAndDownloadPyPIWheelhouse(context.Background(), ToolSpec{ID: "rootpkg"}, installOptions{requireIntegrity: true}, rootPath, "rootpkg", "1.0.0", wheelDir, currentPEP508Env("3.12.0"))
		if err != nil {
			t.Fatalf("bridge=%s order=%v failed: %v", bridgeName, rootReqs, err)
		}
		joined := strings.Join(wheels, ",")
		if !strings.Contains(joined, "helper-1.0.0.whl") || strings.Contains(joined, "helper-2.0.0.whl") {
			t.Fatalf("bridge=%s order=%v selected wrong reviewhelper: %v", bridgeName, rootReqs, wheels)
		}
		if wantLeaf {
			if !strings.Contains(joined, "leaf-1.0.0.whl") {
				t.Fatalf("bridge=%s order=%v missing leaf-1.0.0.whl: %v", bridgeName, rootReqs, wheels)
			}
		} else {
			if strings.Contains(joined, "leaf") {
				t.Fatalf("bridge=%s order=%v unexpectedly installed leafdep: %v", bridgeName, rootReqs, wheels)
			}
		}
	}

	for _, bridge := range []string{"zzzbridgepkg", "aaabridgepkg"} {
		for _, order := range [][]string{
			{"reviewhelper>=1", bridge + ">=1"},
			{bridge + ">=1", "reviewhelper>=1"},
		} {
			t.Run(bridge+"-with-leaf-"+order[0], func(t *testing.T) {
				runScenario(t, bridge, order, []string{"leafdep<2"}, true)
			})
			t.Run(bridge+"-no-leaf-"+order[0], func(t *testing.T) {
				runScenario(t, bridge, order, nil, false)
			})
		}
	}
}

// TestRound9P1_EGoDAPRuntimeDecoderInHealthProbe verifies P1-E:
// The DAP health probe uses the real runtime `go-dap` decoder, rejecting
// schema-invalid bodies like `supportsConfigurationDoneRequest: "yes"` while
// accepting valid `InitializeResponse` payloads.
func TestRound9P1_EGoDAPRuntimeDecoderInHealthProbe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX python3 mock DAP server")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}

	writeDAPMock := func(bodyJSON string) string {
		t.Helper()
		dir := t.TempDir()
		script := filepath.Join(dir, "dap.py")
		code := fmt.Sprintf(`import json, sys
def read_msg():
    h = {}
    while True:
        line = sys.stdin.buffer.readline()
        if not line: return None
        if line in (b'\r\n', b'\n'): break
        k, _, v = line.decode().partition(':')
        h[k.strip().lower()] = v.strip()
    n = int(h.get('content-length', '0'))
    return json.loads(sys.stdin.buffer.read(n).decode()) if n > 0 else None
def send_raw(b):
    sys.stdout.buffer.write(f"Content-Length: {len(b)}\r\n\r\n".encode() + b)
    sys.stdout.buffer.flush()
while True:
    m = read_msg()
    if not m: break
    if m.get("command") == "initialize":
        send_raw(%q.encode())
    elif m.get("command") == "disconnect":
        send_raw(json.dumps({"seq":2,"type":"response","request_seq":m["seq"],"command":"disconnect","success":True}).encode())
        break
`, bodyJSON)
		if err := os.WriteFile(script, []byte(code), 0o644); err != nil {
			t.Fatal(err)
		}
		bin := filepath.Join(dir, "dap")
		if err := os.WriteFile(bin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s' \"$@\"\n", pyBin, script)), 0o755); err != nil {
			t.Fatal(err)
		}
		return bin
	}

	mgr := NewManager(t.TempDir())
	dapSpec, _ := LookupSpec("lldb-dap")

	t.Run("non-boolean-capability-rejected-by-godap", func(t *testing.T) {
		badBin := writeDAPMock(`{"seq":1,"type":"response","request_seq":1,"command":"initialize","success":true,"body":{"supportsConfigurationDoneRequest":"yes"}}`)
		if err := mgr.verifyBinaryRuntimeHealth(context.Background(), badBin, "", dapSpec, os.Environ(), true); err == nil {
			t.Fatal("expected DAP probe to reject string supportsConfigurationDoneRequest via go-dap decoder")
		}
	})

	t.Run("valid-godap-initialize-response-passes", func(t *testing.T) {
		goodBin := writeDAPMock(`{"seq":1,"type":"response","request_seq":1,"command":"initialize","success":true,"body":{"supportsConfigurationDoneRequest":true}}`)
		if err := mgr.verifyBinaryRuntimeHealth(context.Background(), goodBin, "", dapSpec, os.Environ(), true); err != nil {
			t.Fatalf("valid go-dap InitializeResponse failed probe: %v", err)
		}
	})
}

// TestRound9P1_FSpontaneousNonZeroExitDuringTeardownAndHelperStderr verifies P1-F:
// ALL 4 spontaneous non-zero exit cases MUST FAIL the health probe:
//  1. Helper grandchild inherits stderr + main LSP exits 1 at 300ms
//  2. No helper + LSP ignores shutdown and exits 1 at 750ms
//  3. DAP ignores disconnect and exits 1 at 760ms
//  4. LSP acks shutdown then exits 1 at 430ms
func TestRound9P1_FSpontaneousNonZeroExitDuringTeardownAndHelperStderr(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX python3 mock servers")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}

	mgr := NewManager(t.TempDir())
	lspSpec, _ := LookupSpec("pylsp")
	dapSpec, _ := LookupSpec("lldb-dap")

	writePyTool := func(name, pyCode string) string {
		t.Helper()
		dir := t.TempDir()
		script := filepath.Join(dir, name+".py")
		if err := os.WriteFile(script, []byte(pyCode), 0o644); err != nil {
			t.Fatal(err)
		}
		bin := filepath.Join(dir, name)
		if err := os.WriteFile(bin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s' \"$@\"\n", pyBin, script)), 0o755); err != nil {
			t.Fatal(err)
		}
		return bin
	}

	readHelper := `import json, subprocess, sys, time
def read_msg():
    h = {}
    while True:
        line = sys.stdin.buffer.readline()
        if not line: return None
        if line in (b'\r\n', b'\n'): break
        k, _, v = line.decode().partition(':')
        h[k.strip().lower()] = v.strip()
    n = int(h.get('content-length', '0'))
    return json.loads(sys.stdin.buffer.read(n).decode()) if n > 0 else None
def send_msg(o):
    b = json.dumps(o).encode()
    sys.stdout.buffer.write(f"Content-Length: {len(b)}\r\n\r\n".encode() + b)
    sys.stdout.buffer.flush()
`

	t.Run("helper-inherits-stderr-and-lsp-exits-1-at-300ms", func(t *testing.T) {
		bin := writePyTool("case1", readHelper+`
subprocess.Popen([sys.executable, "-c", "import time; time.sleep(10)"], stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL)
m = read_msg()
send_msg({"jsonrpc":"2.0","id":m["id"],"result":{"capabilities":{}}})
time.sleep(0.30)
sys.exit(1)
`)
		if err := mgr.verifyBinaryRuntimeHealth(context.Background(), bin, "", lspSpec, os.Environ(), true); err == nil {
			t.Fatal("expected failure when helper holds stderr and main LSP crashes exit 1 at 300ms")
		}
	})

	t.Run("lsp-exits-1-at-750ms", func(t *testing.T) {
		bin := writePyTool("case2", readHelper+`
m = read_msg()
send_msg({"jsonrpc":"2.0","id":m["id"],"result":{"capabilities":{}}})
time.sleep(0.75)
sys.exit(1)
`)
		if err := mgr.verifyBinaryRuntimeHealth(context.Background(), bin, "", lspSpec, os.Environ(), true); err == nil {
			t.Fatal("expected failure when LSP crashes exit 1 at 750ms")
		}
	})

	t.Run("dap-exits-1-at-760ms", func(t *testing.T) {
		bin := writePyTool("case3", readHelper+`
m = read_msg()
send_msg({"seq":1,"type":"response","request_seq":m["seq"],"command":"initialize","success":True,"body":{}})
time.sleep(0.76)
sys.exit(1)
`)
		if err := mgr.verifyBinaryRuntimeHealth(context.Background(), bin, "", dapSpec, os.Environ(), true); err == nil {
			t.Fatal("expected failure when DAP crashes exit 1 at 760ms")
		}
	})

	t.Run("lsp-acks-shutdown-then-exits-1-at-430ms", func(t *testing.T) {
		bin := writePyTool("case4", readHelper+`
while True:
    m = read_msg()
    if not m: break
    if m.get("method") == "initialize":
        send_msg({"jsonrpc":"2.0","id":m["id"],"result":{"capabilities":{}}})
    elif m.get("method") == "shutdown":
        send_msg({"jsonrpc":"2.0","id":m["id"],"result":None})
        time.sleep(0.43)
        sys.exit(1)
`)
		if err := mgr.verifyBinaryRuntimeHealth(context.Background(), bin, "", lspSpec, os.Environ(), true); err == nil {
			t.Fatal("expected failure when LSP acks shutdown then exits 1 at 430ms")
		}
	})
}

// TestRound9P1_GNeverAutoTrustUnconfiguredLoopbackMetadataURL verifies P1-G:
// Release metadata returning an unconfigured http://127.0.0.1:<otherPort>/...
// artifact URL (even with a matching valid SHA-256 digest) MUST be rejected
// WITHOUT ever issuing an HTTP request to that loopback port!
func TestRound9P1_GNeverAutoTrustUnconfiguredLoopbackMetadataURL(t *testing.T) {
	payload := makeValidTestExecutablePayload("2.0.0")
	var tgzBuf bytes.Buffer
	gw := gzip.NewWriter(&tgzBuf)
	tw := tar.NewWriter(gw)
	_ = tw.WriteHeader(&tar.Header{Name: "ruff", Mode: 0o755, Size: int64(len(payload))})
	_, _ = tw.Write(payload)
	_ = tw.Close()
	_ = gw.Close()
	sum := sha256.Sum256(tgzBuf.Bytes())
	sumHex := hex.EncodeToString(sum[:])

	var rogueLoopbackHits atomic.Int32
	rogueLoopback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rogueLoopbackHits.Add(1)
		_, _ = w.Write(tgzBuf.Bytes())
	}))
	defer rogueLoopback.Close()

	assetName := fmt.Sprintf("ruff-%s-%s.tar.gz", runtime.GOARCH, runtime.GOOS)
	if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
		assetName = "ruff-aarch64-apple-darwin.tar.gz"
	} else if runtime.GOOS == "darwin" && runtime.GOARCH == "amd64" {
		assetName = "ruff-x86_64-apple-darwin.tar.gz"
	} else if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" {
		assetName = "ruff-x86_64-unknown-linux-gnu.tar.gz"
	} else if runtime.GOOS == "linux" && runtime.GOARCH == "arm64" {
		assetName = "ruff-aarch64-unknown-linux-gnu.tar.gz"
	}

	// Custom Transport routes api.github.com (default provider with NO custom BaseURL!)
	// to our mock API response returning rogueLoopback.URL as browser_download_url!
	apiSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name": "2.0.0",
			"assets": []map[string]any{{
				"name":                 assetName,
				"browser_download_url": rogueLoopback.URL + "/" + assetName,
				"digest":               "sha256:" + sumHex,
			}},
		})
	}))
	defer apiSrv.Close()

	// Use default GitHubReleaseProvider (APIBaseURL == "" -> production host allowlist)
	// with a transport redirecting api.github.com to apiSrv in memory!
	baseRT := apiSrv.Client().Transport
	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "api.github.com" {
			cloned := req.Clone(req.Context())
			cloned.URL.Host = strings.TrimPrefix(apiSrv.URL, "https://")
			return baseRT.RoundTrip(cloned)
		}
		return http.DefaultTransport.RoundTrip(req)
	})
	client := &http.Client{Transport: rt, CheckRedirect: SafeRedirectPolicy}
	mgr := NewManager(t.TempDir(), WithHTTPClient(client), WithReleaseProvider(&GitHubReleaseProvider{Client: client}))

	// Seed active v1.0.0.
	v1Dir := filepath.Join(mgr.ToolsDir(), "ruff", "1.0.0")
	if err := os.MkdirAll(v1Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(v1Dir, "ruff"), makeValidTestExecutablePayload("1.0.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "ruff", "state.json"), []byte(`{"toolId":"ruff","activeVersion":"1.0.0","activeBinary":"ruff","lastKnownGoodVersion":"1.0.0","ownedVersions":{"1.0.0":{"binary":"ruff"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	res := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff", ForceCheck: true})
	if res.Action != SyncFailed {
		t.Fatalf("expected SyncFailed on unconfigured loopback metadata URL, got %+v", res)
	}
	if rogueLoopbackHits.Load() != 0 {
		t.Fatalf("downloader contacted unconfigured loopback server %d times!", rogueLoopbackHits.Load())
	}
	if st, _ := mgr.State("ruff"); st.ActiveVersion != "1.0.0" {
		t.Fatalf("expected v1.0.0 preserved, got %+v", st)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// TestRound9P2_APyPIUnfilteredCandidatesAndStrictTargetEnvRejection verifies P2-A:
//   - LatestRelease preserves a non-yanked digested cp39/<3.10 wheel even when host
//     assumes Python 3.12, allowing a Python 3.9.6 venv to select and install it.
//   - If a release's ONLY wheel requires_python >=3.10, a Python 3.9.6 venv MUST
//     reject it (never ignoring ResolvePackageWheelWithEnv errors) and preserve v1!
func TestRound9P2_APyPIUnfilteredCandidatesAndStrictTargetEnvRejection(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake uv/python3.9 test")
	}

	makeFake39UV := func(t *testing.T) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), "uv")
		script := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "venv" ]; then
  VENV="$2"
  if [ "$2" = "--no-config" ]; then VENV="$3"; fi
  mkdir -p "$VENV/bin"
  cat > "$VENV/bin/python" << 'PYEOF'
#!/bin/sh
echo '{"os_name":"posix","sys_platform":"linux","platform_system":"Linux","platform_machine":"x86_64","platform_python_implementation":"CPython","implementation_name":"cpython","python_version":"3.9","python_full_version":"3.9.6","free_threaded":false,"macos_major":0,"macos_minor":0}'
PYEOF
  chmod +x "$VENV/bin/python"
  exit 0
fi
if [ "$1" = "pip" ] && [ "$2" = "install" ]; then
  VENV=""
  PREV=""
  for arg in "$@"; do
    if [ "$PREV" = "--python" ]; then VENV=$(dirname "$(dirname "$arg")"); fi
    PREV="$arg"
  done
  cat > "$VENV/bin/pylsp" << 'LSPEOF'
#!/bin/sh
if [ "$1" = "--version" ]; then echo "pylsp 2.0.0"; exit 0; fi
%s
LSPEOF
  chmod +x "$VENV/bin/pylsp"
  exit 0
fi
exit 1
`, posixLSPHandshakeSnippet)
		if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}

	t.Run("cp39-only-release-preserved-and-installed-in-39-venv", func(t *testing.T) {
		whl, sha := makeRound7Wheel(t, "python-lsp-server", "2.0.0", nil)
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/pypi/python-lsp-server/json" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"info": map[string]any{"version": "2.0.0"},
					"urls": []map[string]any{{
						"filename":        "python_lsp_server-2.0.0-cp39-cp39-manylinux_2_17_x86_64.whl",
						"packagetype":     "bdist_wheel",
						"requires_python": ">=3.9,<3.10",
						"url":             srv.URL + "/w/python_lsp_server-2.0.0-cp39-cp39-manylinux_2_17_x86_64.whl",
						"digests":         map[string]any{"sha256": sha},
					}},
				})
				return
			}
			_, _ = w.Write(whl)
		}))
		defer srv.Close()

		fakeUV := makeFake39UV(t)
		mgr := NewManager(t.TempDir(),
			WithHTTPClient(srv.Client()),
			WithReleaseProvider(&PyPIReleaseProvider{Client: srv.Client(), BaseURL: srv.URL}),
			WithLookPath(func(name string) (string, error) {
				if name == "uv" {
					return fakeUV, nil
				}
				return "", exec.ErrNotFound
			}),
		)
		res := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "pylsp", ForceCheck: true})
		if res.Action != SyncInstalled || res.State.ActiveVersion != "2.0.0" {
			t.Fatalf("expected cp39-only wheel to install cleanly into Python 3.9.6 venv, got %+v (err=%v)", res, res.Err)
		}
	})

	t.Run("requires-python-3.10-wheel-rejected-for-3.9-venv", func(t *testing.T) {
		whl, sha := makeRound7Wheel(t, "python-lsp-server", "2.0.0", nil)
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/pypi/python-lsp-server/json" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"info": map[string]any{"version": "2.0.0"},
					"urls": []map[string]any{{
						"filename":        "python_lsp_server-2.0.0-py3-none-any.whl",
						"packagetype":     "bdist_wheel",
						"requires_python": ">=3.10",
						"url":             srv.URL + "/w/python_lsp_server-2.0.0-py3-none-any.whl",
						"digests":         map[string]any{"sha256": sha},
					}},
				})
				return
			}
			_, _ = w.Write(whl)
		}))
		defer srv.Close()

		fakeUV := makeFake39UV(t)
		mgr := NewManager(t.TempDir(),
			WithHTTPClient(srv.Client()),
			WithReleaseProvider(&PyPIReleaseProvider{Client: srv.Client(), BaseURL: srv.URL}),
			WithLookPath(func(name string) (string, error) {
				if name == "uv" {
					return fakeUV, nil
				}
				return "", exec.ErrNotFound
			}),
		)
		v1Dir := filepath.Join(mgr.ToolsDir(), "pylsp", "1.0.0")
		_ = os.MkdirAll(v1Dir, 0o755)
		_ = os.WriteFile(filepath.Join(v1Dir, "pylsp"), []byte("#!/bin/sh\necho 'pylsp 1.0.0'\n"), 0o755)
		_ = os.WriteFile(filepath.Join(mgr.ToolsDir(), "pylsp", "state.json"), []byte(`{"toolId":"pylsp","activeVersion":"1.0.0","activeBinary":"pylsp","lastKnownGoodVersion":"1.0.0","ownedVersions":{"1.0.0":{"binary":"pylsp"}}}`), 0o600)

		res := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "pylsp", ForceCheck: true})
		if res.Action != SyncFailed {
			t.Fatalf("expected requires_python>=3.10 wheel to FAIL for Python 3.9.6 venv, got %+v", res)
		}
		if st, _ := mgr.State("pylsp"); st.ActiveVersion != "1.0.0" {
			t.Fatalf("expected v1.0.0 preserved after incompatible requires_python rejection, got %+v", st)
		}
	})
}
