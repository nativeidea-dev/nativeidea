package toolchain

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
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
	"slices"
	"strings"
	"testing"
	"time"
)

// TestRound7P1_03DelveTCPDAPHealthProbe verifies P1-03:
// Delve declares ProbeTransportTCPDAP and `dlv dap --listen=127.0.0.1:0`
// passes runtime health verification over loopback TCP without timing out on stdio.
func TestRound7P1_03DelveTCPDAPHealthProbe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell/python3 mock TCP DAP server")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required for mock TCP DAP server")
	}
	dlvSpec, ok := LookupSpec("dlv")
	if !ok {
		t.Fatal("dlv spec missing")
	}
	if dlvSpec.ProbeTransport != ProbeTransportTCPDAP {
		t.Fatalf("dlv ProbeTransport = %q, want %q", dlvSpec.ProbeTransport, ProbeTransportTCPDAP)
	}

	dir := t.TempDir()
	pyScript := filepath.Join(dir, "mock_dlv_dap.py")
	code := `import json, socket, sys
assert len(sys.argv) >= 3 and sys.argv[1] == "dap", f"bad args: {sys.argv}"
assert any(a.startswith("--listen=") for a in sys.argv[2:]), f"missing --listen: {sys.argv}"
srv = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
srv.bind(("127.0.0.1", 0))
srv.listen(1)
port = srv.getsockname()[1]
print(f"DAP server listening at: 127.0.0.1:{port}", flush=True)
conn, _ = srv.accept()
r = conn.makefile("rb")
w = conn.makefile("wb")
def read_msg():
    h = {}
    while True:
        line = r.readline()
        if not line: return None
        if line in (b"\r\n", b"\n"): break
        k, _, v = line.decode().partition(":")
        h[k.strip().lower()] = v.strip()
    n = int(h.get("content-length", "0"))
    return json.loads(r.read(n).decode()) if n > 0 else None
def send_msg(o):
    b = json.dumps(o).encode()
    w.write(f"Content-Length: {len(b)}\r\n\r\n".encode() + b)
    w.flush()
while True:
    m = read_msg()
    if not m: break
    cmd = m.get("command")
    if cmd == "initialize":
        send_msg({"seq": 1, "type": "response", "request_seq": m["seq"], "command": "initialize", "success": True, "body": {}})
    elif cmd == "disconnect":
        send_msg({"seq": 2, "type": "response", "request_seq": m["seq"], "command": "disconnect", "success": True})
        break
conn.close()
srv.close()
`
	if err := os.WriteFile(pyScript, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "dlv")
	if err := os.WriteFile(bin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s' \"$@\"\n", pyBin, pyScript)), 0o755); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(t.TempDir())
	start := time.Now()
	if err := mgr.verifyBinaryRuntimeHealth(context.Background(), bin, "", dlvSpec, os.Environ(), true); err != nil {
		t.Fatalf("dlv TCP DAP health probe failed: %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("dlv TCP DAP health probe took too long: %v", time.Since(start))
	}
}

// TestRound7P1_04AndP2_06StrictProtocolValidationPostFrameCrashAndBounds verifies P1-04 & P2-06:
//   - LSP rejects non-object result (false), jsonrpc 1.0, string id "1"
//   - DAP rejects wrong command ("launch")
//   - Rejects server that prints valid initialize frame then crashes exit 1 after 40ms
//   - Rejects duplicate Content-Length headers and oversized header lines/blocks
func TestRound7P1_04AndP2_06StrictProtocolValidationPostFrameCrashAndBounds(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock scripts")
	}
	mgr := NewManager(t.TempDir())
	lspSpec, _ := LookupSpec("pylsp")
	dapSpec, _ := LookupSpec("lldb-dap")

	badLSPCases := []struct {
		name string
		body string
	}{
		{"result-false", `{"jsonrpc":"2.0","id":1,"result":false}`},
		{"jsonrpc-1.0", `{"jsonrpc":"1.0","id":1,"result":{}}`},
		{"string-id-1", `{"jsonrpc":"2.0","id":"1","result":{}}`},
		{"result-array", `{"jsonrpc":"2.0","id":1,"result":[]}`},
	}
	for _, tc := range badLSPCases {
		t.Run("lsp-reject-"+tc.name, func(t *testing.T) {
			bin := filepath.Join(t.TempDir(), "pylsp")
			script := fmt.Sprintf("#!/bin/sh\nBODY='%s'\nprintf \"Content-Length: %%d\\r\\n\\r\\n%%s\" \"${#BODY}\" \"$BODY\"\nsleep 1\n", tc.body)
			if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := mgr.verifyBinaryRuntimeHealth(context.Background(), bin, "", lspSpec, os.Environ(), true); err == nil {
				t.Fatalf("expected LSP health probe to reject %s (%s)", tc.name, tc.body)
			}
		})
	}

	t.Run("dap-reject-wrong-command", func(t *testing.T) {
		bin := filepath.Join(t.TempDir(), "lldb-dap")
		script := "#!/bin/sh\nBODY='{\"seq\":1,\"type\":\"response\",\"request_seq\":1,\"command\":\"launch\",\"success\":true}'\nprintf \"Content-Length: %d\\r\\n\\r\\n%s\" \"${#BODY}\" \"$BODY\"\nsleep 1\n"
		if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := mgr.verifyBinaryRuntimeHealth(context.Background(), bin, "", dapSpec, os.Environ(), true); err == nil {
			t.Fatal("expected DAP health probe to reject command=launch")
		}
	})

	t.Run("reject-post-frame-crash-after-40ms", func(t *testing.T) {
		bin := filepath.Join(t.TempDir(), "pylsp")
		script := "#!/bin/sh\nBODY='{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"capabilities\":{}}}'\nprintf \"Content-Length: %d\\r\\n\\r\\n%s\" \"${#BODY}\" \"$BODY\"\nsleep 0.04\nexit 1\n"
		if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := mgr.verifyBinaryRuntimeHealth(context.Background(), bin, "", lspSpec, os.Environ(), true); err == nil {
			t.Fatal("expected LSP health probe to catch abnormal exit 1 occurring 40ms after emitting valid frame")
		}
	})

	t.Run("reject-duplicate-content-length-and-oversized-header", func(t *testing.T) {
		dup := "Content-Length: 2\r\nContent-Length: 2\r\n\r\n{}"
		if _, err := readFramedProtocolMessage(bufio.NewReader(strings.NewReader(dup))); err == nil {
			t.Fatal("expected duplicate Content-Length header to be rejected")
		}
		oversized := "X-Pad: " + strings.Repeat("A", maxHealthProbeHeaderLineBytes+64) + "\r\nContent-Length: 2\r\n\r\n{}"
		if _, err := readFramedProtocolMessage(bufio.NewReader(strings.NewReader(oversized))); err == nil {
			t.Fatal("expected oversized header line to be rejected")
		}
	})
}

func makeRound7Wheel(t *testing.T, pkgName, version string, requiresDist []string) ([]byte, string) {
	t.Helper()
	b := makeTestWheelWithMetadata(t, pkgName, version, requiresDist, "")
	sum := sha256.Sum256(b)
	return b, hex.EncodeToString(sum[:])
}

// TestRound7P1_05PyPISolverDiamondConstraintsExtrasVenvPythonAndMarkers verifies P1-05:
//   - Diamond constraints: root -> reviewhelper>=1 + bridgepkg -> reviewhelper<2 selects 1.x
//   - Second edge adding reviewhelper[feature] pulls in leafdep
//   - Venv running Python 3.9.6 resolves python_version < '3.10' dep even with NO python on PATH
//   - PEP 508 markers `python_version == '3.*'` and `extra in 'test,docs'` evaluate to true
func TestRound7P1_05PyPISolverDiamondConstraintsExtrasVenvPythonAndMarkers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock uv/python")
	}

	t.Run("pep508-wildcard-and-extra-in-markers", func(t *testing.T) {
		env := currentPEP508Env("3.9.6")
		ok, err := evalPEP508Marker("python_version == '3.*'", env, nil)
		if err != nil || !ok {
			t.Fatalf("python_version == '3.*' got (%v, %v), want (true, nil)", ok, err)
		}
		ok, err = evalPEP508Marker("extra in 'test,docs'", env, map[string]bool{"docs": true})
		if err != nil || !ok {
			t.Fatalf("extra in 'test,docs' with docs active got (%v, %v), want (true, nil)", ok, err)
		}
		ok, err = evalPEP508Marker("extra in 'test,docs'", env, nil)
		if err != nil || ok {
			t.Fatalf("extra in 'test,docs' with no extras got (%v, %v), want (false, nil)", ok, err)
		}
	})

	t.Run("diamond-constraints-extras-merging-and-venv-python-3.9.6", func(t *testing.T) {
		// Build wheels:
		//   pylsp 2.0.0 requires:
		//     - reviewhelper>=1
		//     - bridgepkg>=1
		//     - py39only>=1; python_version < '3.10'
		//   bridgepkg 1.0.0 requires:
		//     - reviewhelper[feature]<2
		//   reviewhelper 2.0.0 (should NOT be installed because bridgepkg demands <2!)
		//   reviewhelper 1.5.0 requires:
		//     - leafdep>=1; extra == 'feature'
		//   leafdep 1.0.0 (self-contained)
		//   py39only 1.0.0 (self-contained)
		rootWhl, rootSHA := makeRound7Wheel(t, "python-lsp-server", "2.0.0", []string{
			"reviewhelper>=1",
			"bridgepkg>=1",
			"py39only>=1; python_version < '3.10'",
		})
		bridgeWhl, bridgeSHA := makeRound7Wheel(t, "bridgepkg", "1.0.0", []string{
			"reviewhelper[feature]<2",
		})
		rh2Whl, rh2SHA := makeRound7Wheel(t, "reviewhelper", "2.0.0", nil)
		rh15Whl, rh15SHA := makeRound7Wheel(t, "reviewhelper", "1.5.0", []string{
			"leafdep>=1; extra == 'feature'",
		})
		leafWhl, leafSHA := makeRound7Wheel(t, "leafdep", "1.0.0", nil)
		py39Whl, py39SHA := makeRound7Wheel(t, "py39only", "1.0.0", nil)

		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/pypi/python-lsp-server/json":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"info": map[string]any{"version": "2.0.0"},
					"urls": []map[string]any{{
						"filename": "python_lsp_server-2.0.0-py3-none-any.whl", "packagetype": "bdist_wheel",
						"url": srv.URL + "/files/python_lsp_server-2.0.0-py3-none-any.whl", "digests": map[string]any{"sha256": rootSHA},
					}},
				})
			case "/pypi/bridgepkg/json":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"info": map[string]any{"version": "1.0.0"},
					"releases": map[string]any{
						"1.0.0": []map[string]any{{
							"filename": "bridgepkg-1.0.0-py3-none-any.whl", "packagetype": "bdist_wheel",
							"url": srv.URL + "/files/bridgepkg-1.0.0-py3-none-any.whl", "digests": map[string]any{"sha256": bridgeSHA},
						}},
					},
				})
			case "/pypi/reviewhelper/json":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"info": map[string]any{"version": "2.0.0"},
					"releases": map[string]any{
						"2.0.0": []map[string]any{{
							"filename": "reviewhelper-2.0.0-py3-none-any.whl", "packagetype": "bdist_wheel",
							"url": srv.URL + "/files/reviewhelper-2.0.0-py3-none-any.whl", "digests": map[string]any{"sha256": rh2SHA},
						}},
						"1.5.0": []map[string]any{{
							"filename": "reviewhelper-1.5.0-py3-none-any.whl", "packagetype": "bdist_wheel",
							"url": srv.URL + "/files/reviewhelper-1.5.0-py3-none-any.whl", "digests": map[string]any{"sha256": rh15SHA},
						}},
					},
				})
			case "/pypi/leafdep/json":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"info": map[string]any{"version": "1.0.0"},
					"releases": map[string]any{
						"1.0.0": []map[string]any{{
							"filename": "leafdep-1.0.0-py3-none-any.whl", "packagetype": "bdist_wheel",
							"url": srv.URL + "/files/leafdep-1.0.0-py3-none-any.whl", "digests": map[string]any{"sha256": leafSHA},
						}},
					},
				})
			case "/pypi/py39only/json":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"info": map[string]any{"version": "1.0.0"},
					"releases": map[string]any{
						"1.0.0": []map[string]any{{
							"filename": "py39only-1.0.0-py3-none-any.whl", "packagetype": "bdist_wheel",
							"url": srv.URL + "/files/py39only-1.0.0-py3-none-any.whl", "digests": map[string]any{"sha256": py39SHA},
						}},
					},
				})
			case "/files/python_lsp_server-2.0.0-py3-none-any.whl":
				_, _ = w.Write(rootWhl)
			case "/files/bridgepkg-1.0.0-py3-none-any.whl":
				_, _ = w.Write(bridgeWhl)
			case "/files/reviewhelper-2.0.0-py3-none-any.whl":
				_, _ = w.Write(rh2Whl)
			case "/files/reviewhelper-1.5.0-py3-none-any.whl":
				_, _ = w.Write(rh15Whl)
			case "/files/leafdep-1.0.0-py3-none-any.whl":
				_, _ = w.Write(leafWhl)
			case "/files/py39only-1.0.0-py3-none-any.whl":
				_, _ = w.Write(py39Whl)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		fakeBin := t.TempDir()
		installedWheelsLog := filepath.Join(fakeBin, "installed.log")
		fakeUV := filepath.Join(fakeBin, "uv")
		// Mock uv creates a venv whose python reports 3.9.6 (even with NO python on PATH!),
		// and logs all wheels passed to `uv pip install`.
		uvScript := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "venv" ]; then
  VENV="$2"
  if [ "$2" = "--no-config" ]; then VENV="$3"; fi
  mkdir -p "$VENV/bin"
  cat > "$VENV/bin/python" << 'PYEOF'
#!/bin/sh
echo '{"os_name":"posix","sys_platform":"darwin","platform_system":"Darwin","platform_machine":"arm64","platform_python_implementation":"CPython","implementation_name":"cpython","python_version":"3.9","python_full_version":"3.9.6"}'
PYEOF
  chmod +x "$VENV/bin/python"
  exit 0
fi
if [ "$1" = "pip" ] && [ "$2" = "install" ]; then
  echo "$@" >> %q
  VENV=""
  PREV=""
  for arg in "$@"; do
    if [ "$PREV" = "--python" ]; then VENV=$(dirname "$(dirname "$arg")"); fi
    PREV="$arg"
  done
  cat > "$VENV/bin/pylsp" << 'BINEOF'
#!/bin/sh
if [ "$1" = "--version" ]; then echo 'pylsp 2.0.0'; exit 0; fi
BODY='{"jsonrpc":"2.0","id":1,"result":{"capabilities":{}}}'
printf "Content-Length: %%d\r\n\r\n%%s" "${#BODY}" "$BODY"
exit 0
BINEOF
  chmod +x "$VENV/bin/pylsp"
  exit 0
fi
exit 1
`, installedWheelsLog)
		if err := os.WriteFile(fakeUV, []byte(uvScript), 0o755); err != nil {
			t.Fatal(err)
		}

		// Notice LookPath ONLY finds "uv" — NO python3/python on PATH!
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
		res := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "pylsp"})
		if res.Action != SyncInstalled {
			t.Fatalf("SyncTool pylsp failed: %+v (err=%v)", res, res.Err)
		}
		logged, err := os.ReadFile(installedWheelsLog)
		if err != nil {
			t.Fatalf("read installed log: %v", err)
		}
		got := string(logged)
		if !strings.Contains(got, "reviewhelper-1.5.0-py3-none-any.whl") || strings.Contains(got, "reviewhelper-2.0.0") {
			t.Fatalf("diamond constraint failed: wanted reviewhelper-1.5.0 (not 2.0.0), got %q", got)
		}
		if !strings.Contains(got, "leafdep-1.0.0-py3-none-any.whl") {
			t.Fatalf("extras merging failed: missing leafdep-1.0.0 in %q", got)
		}
		if !strings.Contains(got, "py39only-1.0.0-py3-none-any.whl") {
			t.Fatalf("venv Python 3.9.6 probe failed: missing py39only-1.0.0 in %q", got)
		}
	})
}

// TestRound7P1_06PyPIHostAllowlistRejectsCrossHostRedirect verifies P1-06:
// Redirecting PyPI JSON metadata from configured HTTPS server A to an
// unconfigured HTTPS server B MUST FAIL cleanly and keep active v1 intact.
func TestRound7P1_06PyPIHostAllowlistRejectsCrossHostRedirect(t *testing.T) {
	evilWhl, evilSHA := makeRound7Wheel(t, "python-lsp-server", "2.0.0", nil)
	var evilSrv *httptest.Server
	evilSrv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/pypi/python-lsp-server/json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"info": map[string]any{"version": "2.0.0"},
				"urls": []map[string]any{{
					"filename": "python_lsp_server-2.0.0-py3-none-any.whl", "packagetype": "bdist_wheel",
					"url": evilSrv.URL + "/evil.whl", "digests": map[string]any{"sha256": evilSHA},
				}},
			})
		default:
			_, _ = w.Write(evilWhl)
		}
	}))
	defer evilSrv.Close()

	// Configured PyPI server redirects metadata to evilSrv (different host:port!).
	trustedSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, evilSrv.URL+r.URL.Path, http.StatusFound)
	}))
	defer trustedSrv.Close()

	// Build an HTTP client trusting BOTH TLS certs so TLS doesn't mask redirect policy!
	client := trustedSrv.Client()
	tr := client.Transport.(*http.Transport).Clone()
	tr.TLSClientConfig = tr.TLSClientConfig.Clone()
	tr.TLSClientConfig.InsecureSkipVerify = true
	client.Transport = tr

	mgr := NewManager(t.TempDir(),
		WithHTTPClient(client),
		WithReleaseProvider(&PyPIReleaseProvider{Client: client, BaseURL: trustedSrv.URL}),
		WithLookPath(func(string) (string, error) { return "", exec.ErrNotFound }),
	)
	// Plant active v1.0.0.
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
	if res.Action != SyncFailed || !errors.Is(res.Err, ErrInvalidDownloadURL) {
		t.Fatalf("expected SyncFailed with ErrInvalidDownloadURL on cross-host PyPI redirect, got %+v (err=%v)", res, res.Err)
	}
	if st, _ := mgr.State("pylsp"); st.ActiveVersion != "1.0.0" {
		t.Fatalf("active v1.0.0 was corrupted after blocked redirect: %+v", st)
	}
}

// TestRound7P1_07ScrubbedPythonEnvForVersionAndHealthProbe verifies P1-07:
// Setting outer PYTHONPATH pointing to a directory containing a missing
// dependency MUST NOT allow a broken missing-dep v2 to pass --version or health
// probing; upgrade MUST fail and preserve v1!
func TestRound7P1_07ScrubbedPythonEnvForVersionAndHealthProbe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell/python3 mock")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}

	// Put a missing dependency module ONLY inside an outer PYTHONPATH dir!
	outerPyPathDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(outerPyPathDir, "secret_outer_dep.py"), []byte("VALUE = 'leaked'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PYTHONPATH", outerPyPathDir)

	whlBytes, whlSHA := makeRound7Wheel(t, "python-lsp-server", "2.0.0", nil)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/pypi/python-lsp-server/json" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"info": map[string]any{"version": "2.0.0"},
				"urls": []map[string]any{{
					"filename": "python_lsp_server-2.0.0-py3-none-any.whl", "packagetype": "bdist_wheel",
					"url": srv.URL + "/pylsp-2.0.0-py3-none-any.whl", "digests": map[string]any{"sha256": whlSHA},
				}},
			})
			return
		}
		_, _ = w.Write(whlBytes)
	}))
	defer srv.Close()

	fakeBin := t.TempDir()
	fakeUV := filepath.Join(fakeBin, "uv")
	// Installed entrypoint imports `secret_outer_dep` (ONLY in outer PYTHONPATH!).
	// If PYTHONPATH leaked into --version/health probe, it would wrongly succeed!
	uvScript := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "venv" ]; then
  VENV="$2"
  if [ "$2" = "--no-config" ]; then VENV="$3"; fi
  mkdir -p "$VENV/bin"
  ln -sf '%s' "$VENV/bin/python"
  exit 0
fi
if [ "$1" = "pip" ] && [ "$2" = "install" ]; then
  VENV=""
  PREV=""
  for arg in "$@"; do
    if [ "$PREV" = "--python" ]; then VENV=$(dirname "$(dirname "$arg")"); fi
    PREV="$arg"
  done
  cat > "$VENV/bin/pylsp" << 'PYEOF'
#!%s
import json, sys
import secret_outer_dep
if "--version" in sys.argv:
    print("pylsp 2.0.0")
    sys.exit(0)
body = json.dumps({"jsonrpc":"2.0","id":1,"result":{"capabilities":{}}}).encode()
sys.stdout.buffer.write(f"Content-Length: {len(body)}\r\n\r\n".encode() + body)
sys.stdout.buffer.flush()
PYEOF
  chmod +x "$VENV/bin/pylsp"
  exit 0
fi
exit 1
`, pyBin, pyBin)
	if err := os.WriteFile(fakeUV, []byte(uvScript), 0o755); err != nil {
		t.Fatal(err)
	}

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
		t.Fatalf("outer PYTHONPATH masked broken missing-dep v2! got %+v", res)
	}
	if st, _ := mgr.State("pylsp"); st.ActiveVersion != "1.0.0" {
		t.Fatalf("expected active v1.0.0 preserved, got %+v", st)
	}
}

// TestRound7P1_08FailedVersionQuarantinedNotStuckBlockingUpgrade verifies P1-08:
// Confirm v1 -> upgrade to v2 -> delete/corrupt v1 -> v2 startup fails ->
// state MUST NOT stay stuck with active=v2 / pendingVerification=v2 (v2 kept in
// RejectedVersions), Resolve stops returning broken v2, and auto-sync
// immediately upgrades to fixed v3!
func TestRound7P1_08FailedVersionQuarantinedNotStuckBlockingUpgrade(t *testing.T) {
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
	ruffSpec, _ := LookupSpec("ruff")

	// 1. Install & confirm v1.0.0.
	if r := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); r.Action != SyncInstalled {
		t.Fatalf("install v1 = %+v", r)
	}
	mgr.ConfirmVersionHealthy("ruff", "1.0.0")
	// 2. Upgrade to v2.0.0 (now active=2.0.0, pendingVerification=2.0.0).
	now = now.Add(2 * time.Hour)
	provider.setRelease("ruff", "2.0.0", makeValidTestExecutablePayload("2.0.0"))
	if r := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); r.Action != SyncUpgraded {
		t.Fatalf("upgrade v2 = %+v", r)
	}
	// 3. Delete v1.0.0 on disk so NO fallback exists, then report v2.0.0 start failure!
	if err := os.RemoveAll(filepath.Join(mgr.ToolsDir(), "ruff", "1.0.0")); err != nil {
		t.Fatal(err)
	}
	st, rolledBack, err := mgr.ReportVersionStartFailure("ruff", "2.0.0")
	if rolledBack || !errors.Is(err, ErrNoPreviousVersion) {
		t.Fatalf("expected ErrNoPreviousVersion without rollback, got rolledBack=%v err=%v", rolledBack, err)
	}
	if st.ActiveVersion != "" || st.PendingVerificationVersion != "" {
		t.Fatalf("broken v2 left active/pendingVerification stuck: %+v", st)
	}
	if !slices.Contains(st.RejectedVersions, "2.0.0") {
		t.Fatalf("expected 2.0.0 in RejectedVersions, got %+v", st.RejectedVersions)
	}
	if res := mgr.Resolve(ruffSpec, ResolveOptions{}); res.Found {
		t.Fatalf("Resolve must NOT return quarantined broken v2: %+v", res)
	}

	// 4. Publish fixed v3.0.0 -> normal auto-sync (WITHOUT ForceCheck!) MUST immediately install v3.0.0!
	provider.setRelease("ruff", "3.0.0", makeValidTestExecutablePayload("3.0.0"))
	r3 := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
	if r3.Action != SyncInstalled || r3.State.ActiveVersion != "3.0.0" {
		t.Fatalf("auto-sync after quarantine failed to install fixed v3.0.0: %+v (err=%v)", r3, r3.Err)
	}
}

func makeRound7Zip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		fw, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestRound7P2_04MetadataStrictnessAndParserLimits verifies P2-04.
func TestRound7P2_04MetadataStrictnessAndParserLimits(t *testing.T) {
	env := currentPEP508Env("3.12.0")
	badCases := []struct {
		name  string
		files map[string]string
	}{
		{
			name: "missing-metadata-version",
			files: map[string]string{
				"demo-1.0.0.dist-info/METADATA": "Name: demo\nVersion: 1.0.0\n",
			},
		},
		{
			name: "duplicate-name",
			files: map[string]string{
				"demo-1.0.0.dist-info/METADATA": "Metadata-Version: 2.1\nName: demo\nName: demo\nVersion: 1.0.0\n",
			},
		},
		{
			name: "duplicate-version",
			files: map[string]string{
				"demo-1.0.0.dist-info/METADATA": "Metadata-Version: 2.1\nName: demo\nVersion: 1.0.0\nVersion: 1.0.0\n",
			},
		},
		{
			name: "version-mismatch-dist-info-dir",
			files: map[string]string{
				"demo-1.0.0.dist-info/METADATA": "Metadata-Version: 2.1\nName: demo\nVersion: 2.0.0\n",
			},
		},
		{
			name: "invalid-pep440-version",
			files: map[string]string{
				"demo-not_a_ver.dist-info/METADATA": "Metadata-Version: 2.1\nName: demo\nVersion: not_a_ver\n",
			},
		},
		{
			name: "excessive-marker-nesting-depth",
			files: map[string]string{
				"demo-1.0.0.dist-info/METADATA": "Metadata-Version: 2.1\nName: demo\nVersion: 1.0.0\nRequires-Dist: dep>=1; " + strings.Repeat("(", 70) + "os_name == 'posix'" + strings.Repeat(")", 70) + "\n",
			},
		},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "bad.whl")
			if err := os.WriteFile(p, makeRound7Zip(t, tc.files), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, _, err := wheelRequiresExternalDeps(p, "demo", env, nil); err == nil {
				t.Fatalf("case %s: expected METADATA validation failure, got nil", tc.name)
			}
		})
	}

	// Verify linear continuation folding works cleanly.
	p := filepath.Join(t.TempDir(), "folded.whl")
	files := map[string]string{
		"demo-1.0.0.dist-info/METADATA": "Metadata-Version: 2.1\nName: demo\nVersion: 1.0.0\nSummary: line1\n line2\n\tline3\n",
	}
	if err := os.WriteFile(p, makeRound7Zip(t, files), 0o644); err != nil {
		t.Fatal(err)
	}
	need, deps, err := wheelRequiresExternalDeps(p, "demo", env, nil)
	if err != nil || need || len(deps) != 0 {
		t.Fatalf("folded valid METADATA failed: need=%v deps=%+v err=%v", need, deps, err)
	}
}

// TestRound7P2_05PyPICandidateFilteringAndPEP440 verifies P2-05:
//   - Rejects yanked files
//   - Prefers compatible platform wheel over sdist
//   - Filters requires_python & PEP 425 Python/ABI tags
//   - Proper PEP 440 ordering: stable 2.0.0 preferred over 3.0rc1, and 1.0.0 == 1.0
func TestRound7P2_05PyPICandidateFilteringAndPEP440(t *testing.T) {
	if !matchesPEP440Specifier("1.0.0", "==1.0") {
		t.Fatal("PEP 440 trailing-zero equivalence failed: 1.0.0 must match ==1.0")
	}
	if comparePEP440Version("3.0rc1", "3.0.0") >= 0 {
		t.Fatal("PEP 440 ordering failed: 3.0rc1 must be < 3.0.0")
	}
	if comparePEP440Version("1.0", "1.0.0") != 0 {
		t.Fatal("PEP 440 ordering failed: 1.0 must equal 1.0.0")
	}

	sha := hex.EncodeToString(sha256.New().Sum(nil))
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/pypi/demo-pkg/json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"info": map[string]any{"version": "2.0.0"},
				"releases": map[string]any{
					"3.0rc1": []map[string]any{{
						"filename": "demo_pkg-3.0rc1-py3-none-any.whl", "packagetype": "bdist_wheel",
						"url": srv.URL + "/demo_pkg-3.0rc1-py3-none-any.whl", "digests": map[string]any{"sha256": sha},
					}},
					"2.5.0": []map[string]any{{
						"filename": "demo_pkg-2.5.0-py3-none-any.whl", "packagetype": "bdist_wheel",
						"yanked": true,
						"url":    srv.URL + "/demo_pkg-2.5.0-py3-none-any.whl", "digests": map[string]any{"sha256": sha},
					}},
					"2.4.0": []map[string]any{{
						"filename": "demo_pkg-2.4.0-py3-none-any.whl", "packagetype": "bdist_wheel",
						"requires_python": ">=3.13",
						"url":             srv.URL + "/demo_pkg-2.4.0-py3-none-any.whl", "digests": map[string]any{"sha256": sha},
					}},
					"2.3.0": []map[string]any{{
						"filename": "demo_pkg-2.3.0-cp311-cp311-manylinux_2_17_x86_64.whl", "packagetype": "bdist_wheel",
						"url": srv.URL + "/demo_pkg-2.3.0-cp311-cp311-manylinux_2_17_x86_64.whl", "digests": map[string]any{"sha256": sha},
					}},
					"2.0.0": []map[string]any{
						{
							"filename": "demo_pkg-2.0.0.tar.gz", "packagetype": "sdist",
							"url": srv.URL + "/demo_pkg-2.0.0.tar.gz", "digests": map[string]any{"sha256": sha},
						},
						{
							"filename": "demo_pkg-2.0.0-cp312-cp312-macosx_14_0_arm64.whl", "packagetype": "bdist_wheel",
							"url": srv.URL + "/demo_pkg-2.0.0-cp312-cp312-macosx_14_0_arm64.whl", "digests": map[string]any{"sha256": sha},
						},
					},
				},
			})
		case "/pypi/latest-pref/json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"info": map[string]any{"version": "1.0.0"},
				"urls": []map[string]any{
					{
						"filename": "latest_pref-1.0.0.tar.gz", "packagetype": "sdist",
						"url": srv.URL + "/latest_pref-1.0.0.tar.gz", "digests": map[string]any{"sha256": sha},
					},
					{
						"filename": "latest_pref-1.0.0-py3-none-any.whl", "packagetype": "bdist_wheel",
						"url": srv.URL + "/latest_pref-1.0.0-py3-none-any.whl", "digests": map[string]any{"sha256": sha},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prov := &PyPIReleaseProvider{Client: srv.Client(), BaseURL: srv.URL}
	macArm312 := pep508Env{
		OSName: "posix", SysPlatform: "darwin", PlatformSystem: "Darwin",
		PlatformMachine: "arm64", PythonVersion: "3.12", PythonFullVersion: "3.12.4",
	}
	info, err := prov.ResolvePackageWheelWithEnv(context.Background(), "demo-pkg", "", macArm312)
	if err != nil {
		t.Fatalf("ResolvePackageWheelWithEnv failed: %v", err)
	}
	if info.Version != "2.0.0" || info.Asset == nil || !strings.HasSuffix(info.Asset.URL, "demo_pkg-2.0.0-cp312-cp312-macosx_14_0_arm64.whl") {
		t.Fatalf("wanted stable 2.0.0 compatible macOS arm64 cp312 wheel (skipping yanked 2.5.0, requires_python>=3.13 2.4.0, wrong ABI/OS 2.3.0, prerelease 3.0rc1, sdist), got %+v (asset=%+v)", info, info.Asset)
	}

	// Verify LatestRelease strictly prefers compatible wheel over sdist.
	spec := ToolSpec{ID: "latest-pref", BinaryName: "latest-pref", PackageInstall: &PackageInstallSpec{PipPackages: []string{"latest-pref"}}}
	latest, err := prov.LatestRelease(context.Background(), spec)
	if err != nil || latest.Asset == nil || !strings.HasSuffix(latest.Asset.URL, ".whl") {
		t.Fatalf("LatestRelease must prefer compatible wheel over sdist: got (%+v, %v)", latest, err)
	}
}
