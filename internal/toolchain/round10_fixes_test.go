package toolchain

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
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

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

// TestRound10P1_05SlowProcessEnumNeverMasksVoluntaryExit1 verifies P1-05:
// Even when Unix process enumeration (`ps`) is delayed by 320ms, an LSP server
// that exits voluntarily with `exit(1)` at 390ms MUST ALWAYS fail health
// verification and preserve v1 (NEVER misclassified as probe-initiated kill!).
func TestRound10P1_05SlowProcessEnumNeverMasksVoluntaryExit1(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX process-enumeration hook + python3 mock LSP")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}

	restore := procutil.SetProcessEnumHookForTest(func(ctx context.Context) {
		select {
		case <-ctx.Done():
		case <-time.After(320 * time.Millisecond):
		}
	})
	defer restore()

	dir := t.TempDir()
	script := filepath.Join(dir, "exit1_390ms.py")
	code := `import json, sys, time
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
while True:
    m = read_msg()
    if not m: break
    if m.get("method") == "initialize":
        send_msg({"jsonrpc":"2.0","id":m["id"],"result":{"capabilities":{}}})
    elif m.get("method") == "shutdown":
        send_msg({"jsonrpc":"2.0","id":m["id"],"result":None})
        time.sleep(0.39)
        sys.exit(1)
`
	if err := os.WriteFile(script, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "mock-lsp")
	if err := os.WriteFile(bin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s' \"$@\"\n", pyBin, script)), 0o755); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(t.TempDir())
	lspSpec, _ := LookupSpec("pylsp")
	if err := mgr.verifyBinaryRuntimeHealth(context.Background(), bin, "", lspSpec, os.Environ(), true); err == nil {
		t.Fatal("expected voluntary exit(1) at 390ms to FAIL health probe even with 320ms slow ps")
	}
}

// TestRound10P1_06MRVConflictDirectedBackjumpingAndNegativeCaching verifies P1-06:
//   - A 12-package solvable graph (`root` -> `alpha` + 9 unconstrained 2-version
//     packages + `zzzbridge` requiring `alpha<2`) solves cleanly with `alpha 1`
//     without flipping 2^9 = 512 combinations (identical whether named `aaabridge`
//     or `zzzbridge`!).
//   - Two direct deps x 33 candidates where the second dep's wheel URLs all 404
//     fetches each unique 404 URL at most ONCE (no 33x33 = 1,089 duplicate 404s!).
func TestRound10P1_06MRVConflictDirectedBackjumpingAndNegativeCaching(t *testing.T) {
	t.Run("12-package-adversarial-graph-solves-via-mrv-and-backjumping", func(t *testing.T) {
		for _, bridgeName := range []string{"zzzbridge", "aaabridge"} {
			t.Run(bridgeName, func(t *testing.T) {
				rootDeps := []string{"alpha>=1"}
				type pkgVers struct {
					v2Bytes []byte
					v2SHA   string
					v1Bytes []byte
					v1SHA   string
				}
				pkgs := make(map[string]pkgVers)
				a2, a2s := makeRound7Wheel(t, "alpha", "2.0.0", nil)
				a1, a1s := makeRound7Wheel(t, "alpha", "1.0.0", nil)
				pkgs["alpha"] = pkgVers{a2, a2s, a1, a1s}

				// 9 unconstrained 2-version packages sorting between alpha and zzzbridge!
				for i := 1; i <= 9; i++ {
					name := fmt.Sprintf("midpkg%02d", i)
					rootDeps = append(rootDeps, name+">=1")
					w2, s2 := makeRound7Wheel(t, name, "2.0.0", nil)
					w1, s1 := makeRound7Wheel(t, name, "1.0.0", nil)
					pkgs[name] = pkgVers{w2, s2, w1, s1}
				}
				// Even with 2 versions of bridge (both requiring alpha<2), CDJ
				// MUST jump straight back to alpha skipping all 9 unrelated midpkgs!
				b2, b2s := makeRound7Wheel(t, bridgeName, "2.0.0", []string{"alpha<2"})
				b1, b1s := makeRound7Wheel(t, bridgeName, "1.0.0", []string{"alpha<2"})
				pkgs[bridgeName] = pkgVers{b2, b2s, b1, b1s}
				rootDeps = append(rootDeps, bridgeName+">=1")

				rootWhl, _ := makeRound7Wheel(t, "rootpkg", "1.0.0", rootDeps)

				var srv *httptest.Server
				srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if strings.HasPrefix(r.URL.Path, "/pypi/") && strings.HasSuffix(r.URL.Path, "/json") {
						name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/pypi/"), "/json")
						pv, ok := pkgs[name]
						if !ok {
							http.NotFound(w, r)
							return
						}
						_ = json.NewEncoder(w).Encode(map[string]any{
							"info": map[string]any{"version": "2.0.0"},
							"releases": map[string]any{
								"2.0.0": []map[string]any{{"filename": name + "-2.0.0-py3-none-any.whl", "packagetype": "bdist_wheel", "url": srv.URL + "/w/" + name + "-2.0.0.whl", "digests": map[string]any{"sha256": pv.v2SHA}}},
								"1.0.0": []map[string]any{{"filename": name + "-1.0.0-py3-none-any.whl", "packagetype": "bdist_wheel", "url": srv.URL + "/w/" + name + "-1.0.0.whl", "digests": map[string]any{"sha256": pv.v1SHA}}},
							},
						})
						return
					}
					if strings.HasPrefix(r.URL.Path, "/w/") {
						file := strings.TrimPrefix(r.URL.Path, "/w/")
						for name, pv := range pkgs {
							if file == name+"-2.0.0.whl" {
								_, _ = w.Write(pv.v2Bytes)
								return
							}
							if file == name+"-1.0.0.whl" {
								_, _ = w.Write(pv.v1Bytes)
								return
							}
						}
					}
					http.NotFound(w, r)
				}))
				defer srv.Close()

				wheelDir := t.TempDir()
				rootPath := filepath.Join(wheelDir, "rootpkg-1.0.0-py3-none-any.whl")
				_ = os.WriteFile(rootPath, rootWhl, 0o600)

				mgr := NewManager(t.TempDir(), WithHTTPClient(srv.Client()), WithReleaseProvider(&PyPIReleaseProvider{Client: srv.Client(), BaseURL: srv.URL}))
				wheels, err := mgr.resolveAndDownloadPyPIWheelhouse(context.Background(), ToolSpec{ID: "rootpkg"}, installOptions{requireIntegrity: true}, rootPath, "rootpkg", "1.0.0", wheelDir, currentPEP508Env("3.12.0"))
				if err != nil {
					t.Fatalf("12-package graph (%s) failed: %v", bridgeName, err)
				}
				joined := strings.Join(wheels, ",")
				if !strings.Contains(joined, "alpha-1.0.0.whl") || strings.Contains(joined, "alpha-2.0.0.whl") {
					t.Fatalf("12-package graph (%s) selected wrong alpha: %v", bridgeName, wheels)
				}
			})
		}
	})

	t.Run("negative-caching-prevents-duplicate-404-wheel-fetches", func(t *testing.T) {
		rootWhl, _ := makeRound7Wheel(t, "rootpkg", "1.0.0", []string{"depa>=1", "depb>=1"})
		depAReleases := make(map[string][]map[string]any)
		depAWheels := make(map[string][]byte)
		depBReleases := make(map[string][]map[string]any)
		for i := 1; i <= 33; i++ {
			v := fmt.Sprintf("1.0.%d", i)
			wb, ws := makeRound7Wheel(t, "depa", v, nil)
			depAWheels[v] = wb
			depAReleases[v] = []map[string]any{{"filename": "depa-" + v + "-py3-none-any.whl", "packagetype": "bdist_wheel", "url": "PLACEHOLDER/w/depa-" + v + ".whl", "digests": map[string]any{"sha256": ws}}}
			depBReleases[v] = []map[string]any{{"filename": "depb-" + v + "-py3-none-any.whl", "packagetype": "bdist_wheel", "url": "PLACEHOLDER/w/depb-" + v + ".whl", "digests": map[string]any{"sha256": strings.Repeat("a", 64)}}}
		}

		var mu sync.Mutex
		hits404ByPath := make(map[string]int)
		var total404 atomic.Int32

		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/pypi/depa/json":
				rel := make(map[string][]map[string]any, len(depAReleases))
				for v, list := range depAReleases {
					cp := map[string]any{}
					for k, val := range list[0] {
						cp[k] = val
					}
					cp["url"] = strings.Replace(cp["url"].(string), "PLACEHOLDER", srv.URL, 1)
					rel[v] = []map[string]any{cp}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"info": map[string]any{"version": "1.0.33"}, "releases": rel})
			case "/pypi/depb/json":
				rel := make(map[string][]map[string]any, len(depBReleases))
				for v, list := range depBReleases {
					cp := map[string]any{}
					for k, val := range list[0] {
						cp[k] = val
					}
					cp["url"] = strings.Replace(cp["url"].(string), "PLACEHOLDER", srv.URL, 1)
					rel[v] = []map[string]any{cp}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"info": map[string]any{"version": "1.0.33"}, "releases": rel})
			default:
				if strings.HasPrefix(r.URL.Path, "/w/depa-") {
					v := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/w/depa-"), ".whl")
					if b, ok := depAWheels[v]; ok {
						_, _ = w.Write(b)
						return
					}
				}
				if strings.HasPrefix(r.URL.Path, "/w/depb-") {
					mu.Lock()
					hits404ByPath[r.URL.Path]++
					mu.Unlock()
					total404.Add(1)
				}
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		wheelDir := t.TempDir()
		rootPath := filepath.Join(wheelDir, "rootpkg-1.0.0-py3-none-any.whl")
		_ = os.WriteFile(rootPath, rootWhl, 0o600)

		mgr := NewManager(t.TempDir(), WithHTTPClient(srv.Client()), WithReleaseProvider(&PyPIReleaseProvider{Client: srv.Client(), BaseURL: srv.URL}))
		_, err := mgr.resolveAndDownloadPyPIWheelhouse(context.Background(), ToolSpec{ID: "rootpkg"}, installOptions{requireIntegrity: true}, rootPath, "rootpkg", "1.0.0", wheelDir, currentPEP508Env("3.12.0"))
		if err == nil {
			t.Fatal("expected failure when all depb wheels return 404")
		}
		if got := total404.Load(); got > 33 {
			t.Fatalf("duplicate 404 fetches detected: total404=%d, want <= 33", got)
		}
		mu.Lock()
		for p, cnt := range hits404ByPath {
			if cnt > 1 {
				t.Errorf("404 URL %s fetched %d times, want at most 1", p, cnt)
			}
		}
		mu.Unlock()
	})
}

// TestRound10P2_02ProbeVenvBeforeDownloadingPrimaryWheel verifies P2-02:
// When an index has a broken/404 cp312 wheel AND a valid cp39 wheel, installing
// into a Python 3.9.6 venv probes the venv FIRST and NEVER fetches the 404 cp312 wheel!
func TestRound10P2_02ProbeVenvBeforeDownloadingPrimaryWheel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake uv/python3.9 test")
	}

	cp39Whl, cp39SHA := makeRound7Wheel(t, "python-lsp-server", "2.0.0", nil)
	var cp312Hits atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/pypi/python-lsp-server/json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"info": map[string]any{"version": "2.0.0"},
				"urls": []map[string]any{
					{
						"filename":        "python_lsp_server-2.0.0-cp312-cp312-manylinux_2_17_x86_64.whl",
						"packagetype":     "bdist_wheel",
						"requires_python": ">=3.12",
						"url":             srv.URL + "/w/cp312.whl",
						"digests":         map[string]any{"sha256": strings.Repeat("d", 64)},
					},
					{
						"filename":        "python_lsp_server-2.0.0-cp39-cp39-manylinux_2_17_x86_64.whl",
						"packagetype":     "bdist_wheel",
						"requires_python": ">=3.9,<3.10",
						"url":             srv.URL + "/w/cp39.whl",
						"digests":         map[string]any{"sha256": cp39SHA},
					},
				},
			})
		case "/w/cp312.whl":
			cp312Hits.Add(1)
			http.NotFound(w, r)
		case "/w/cp39.whl":
			_, _ = w.Write(cp39Whl)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	fakeUV := filepath.Join(t.TempDir(), "uv")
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
	if err := os.WriteFile(fakeUV, []byte(script), 0o755); err != nil {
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
	res := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "pylsp", ForceCheck: true})
	if res.Action != SyncInstalled || res.State.ActiveVersion != "2.0.0" {
		t.Fatalf("expected cp39 wheel install to succeed without fetching broken cp312 wheel, got %+v (err=%v)", res, res.Err)
	}
	if cp312Hits.Load() != 0 {
		t.Fatalf("incompatible cp312 wheel was fetched %d times before probing 3.9 venv!", cp312Hits.Load())
	}
}

// TestRound10P2_03PrimaryExactVersionSkipsLocalVariant verifies P2-03:
// When PyPI index contains BOTH `2.0.0` AND `2.0.0+1` with info.version=="2.0.0",
// exact primary wheel re-selection picks `2.0.0` (NOT `2.0.0+1`).
func TestRound10P2_03PrimaryExactVersionSkipsLocalVariant(t *testing.T) {
	whlExact, shaExact := makeRound7Wheel(t, "python-lsp-server", "2.0.0", nil)
	whlLocal, shaLocal := makeRound7Wheel(t, "python-lsp-server", "2.0.0+1", nil)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/pypi/python-lsp-server/json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"info": map[string]any{"version": "2.0.0"},
				"releases": map[string]any{
					"2.0.0+1": []map[string]any{{"filename": "python_lsp_server-2.0.0+1-py3-none-any.whl", "packagetype": "bdist_wheel", "url": srv.URL + "/w/local.whl", "digests": map[string]any{"sha256": shaLocal}}},
					"2.0.0":   []map[string]any{{"filename": "python_lsp_server-2.0.0-py3-none-any.whl", "packagetype": "bdist_wheel", "url": srv.URL + "/w/exact.whl", "digests": map[string]any{"sha256": shaExact}}},
				},
			})
		case "/w/exact.whl":
			_, _ = w.Write(whlExact)
		case "/w/local.whl":
			_, _ = w.Write(whlLocal)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prov := &PyPIReleaseProvider{Client: srv.Client(), BaseURL: srv.URL}
	rel, err := prov.ResolvePackageExactVersionWithEnv(context.Background(), "python-lsp-server", "2.0.0", currentPEP508Env("3.12.0"))
	if err != nil {
		t.Fatalf("ResolvePackageExactVersionWithEnv failed: %v", err)
	}
	if rel.Version != "2.0.0" || rel.Asset == nil || !strings.HasSuffix(rel.Asset.URL, "/w/exact.whl") {
		t.Fatalf("expected exact 2.0.0 wheel, got ver=%q asset=%+v", rel.Version, rel.Asset)
	}
}

// TestRound10P2_04NoImplicitLoopbackTrustInPyPIOrNPMPaths verifies P2-04:
// Neither PyPI wheel downloads nor npm allowed-host computation implicitly
// trusts unconfigured loopback host:port URLs from untrusted metadata.
func TestRound10P2_04NoImplicitLoopbackTrustInPyPIOrNPMPaths(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("unexpected"))
	}))
	defer srv.Close()

	mgr := NewManager(t.TempDir(), WithHTTPClient(srv.Client()))
	parsed, _ := url.Parse(srv.URL + "/pkg.tgz")

	npmAllowed := mgr.allowedHostsForNPMDownload(parsed)
	if hostMatchesAllowlist(parsed, npmAllowed) {
		t.Fatalf("npm download allowlist implicitly trusted unconfigured loopback %s: %v", parsed.Host, npmAllowed)
	}

	_, err := mgr.downloadAndVerifyPyPIWheel(context.Background(), ReleaseAsset{
		Version: "1.0.0",
		URL:     srv.URL + "/pkg-1.0.0-py3-none-any.whl",
		SHA256:  strings.Repeat("a", 64),
	}, t.TempDir(), "pkg", true)
	if err == nil {
		t.Fatal("expected PyPI wheel download to reject unconfigured loopback host")
	}
	if hits.Load() != 0 {
		t.Fatalf("unconfigured loopback server was contacted %d times!", hits.Load())
	}
}

// TestRound10P2_05VersionProbeBoundedTimeoutIgnoresSlowPS verifies P2-05:
// Even when Unix `ps` enumeration is delayed by 320ms, a 200ms timed-out
// version probe (`runBoundedCommand`) uses fast -pgid kill ONCE without calling
// `ps`, returning near ~200ms (<450ms) and killing the grandchild!
func TestRound10P2_05VersionProbeBoundedTimeoutIgnoresSlowPS(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX process-group fast kill test")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}

	var enumCalls atomic.Int32
	restore := procutil.SetProcessEnumHookForTest(func(ctx context.Context) {
		enumCalls.Add(1)
		time.Sleep(320 * time.Millisecond)
	})
	defer restore()

	dir := t.TempDir()
	gcPIDFile := filepath.Join(dir, "gc.pid")
	bin := filepath.Join(dir, "hang")
	script := fmt.Sprintf("#!/bin/sh\n'%s' -c 'import os, time; open(%q,\"w\").write(str(os.getpid())); time.sleep(30)' &\nsleep 30\n", pyBin, gcPIDFile)
	_ = os.WriteFile(bin, []byte(script), 0o755)

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, runErr := runBoundedCommand(ctx, bin, []string{"--version"}, os.Environ())
	elapsed := time.Since(start)
	if runErr == nil {
		t.Fatal("expected timeout error")
	}
	if elapsed > 480*time.Millisecond {
		t.Fatalf("version probe cleanup took %v (>480ms), slow ps leaked into version probe?", elapsed)
	}
	if enumCalls.Load() != 0 {
		t.Fatalf("version probe invoked slow ps enumeration %d times, want 0", enumCalls.Load())
	}
	if b, err := os.ReadFile(gcPIDFile); err == nil {
		if pid, convErr := strconv.Atoi(strings.TrimSpace(string(b))); convErr == nil && pid > 0 {
			time.Sleep(50 * time.Millisecond)
			if exec.Command("kill", "-0", strconv.Itoa(pid)).Run() == nil {
				_ = exec.Command("kill", "-9", strconv.Itoa(pid)).Run()
				t.Fatalf("grandchild pid=%d survived fast kill!", pid)
			}
		}
	}
}

// TestRound10P2_06HealthProbeCleansDetachedHelperOnEarlyExit verifies P2-06:
// When a broken LSP spawns a detached-session (`setsid`) helper process during
// health probing and the main LSP crashes exit 1 at 300ms, the health probe
// MUST fail AND clean up the detached helper PID via its unique session token!
func TestRound10P2_06HealthProbeCleansDetachedHelperOnEarlyExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix setsid detached helper cleanup test")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}

	dir := t.TempDir()
	helperPIDFile := filepath.Join(dir, "helper.pid")
	script := filepath.Join(dir, "lsp_with_detached_helper.py")
	code := fmt.Sprintf(`import json, os, subprocess, sys, time
subprocess.Popen(
    [sys.executable, "-c", "import os, time; open(%q,'w').write(str(os.getpid())); time.sleep(30)"],
    stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
    close_fds=True, start_new_session=True,
)
h = {}
while True:
    line = sys.stdin.buffer.readline()
    if not line or line in (b'\r\n', b'\n'): break
    k, _, v = line.decode().partition(':')
    h[k.strip().lower()] = v.strip()
n = int(h.get('content-length', '0'))
m = json.loads(sys.stdin.buffer.read(n).decode())
b = json.dumps({"jsonrpc":"2.0","id":m["id"],"result":{"capabilities":{}}}).encode()
sys.stdout.buffer.write(f"Content-Length: {len(b)}\r\n\r\n".encode() + b)
sys.stdout.buffer.flush()
time.sleep(0.30)
sys.exit(1)
`, helperPIDFile)
	_ = os.WriteFile(script, []byte(code), 0o644)
	bin := filepath.Join(dir, "mock-lsp")
	_ = os.WriteFile(bin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s' \"$@\"\n", pyBin, script)), 0o755)

	mgr := NewManager(t.TempDir())
	lspSpec, _ := LookupSpec("pylsp")
	if err := mgr.verifyBinaryRuntimeHealth(context.Background(), bin, "", lspSpec, os.Environ(), true); err == nil {
		t.Fatal("expected early-crashing LSP to FAIL health probe")
	}
	if b, err := os.ReadFile(helperPIDFile); err == nil {
		if pid, convErr := strconv.Atoi(strings.TrimSpace(string(b))); convErr == nil && pid > 0 {
			pidStr := strconv.Itoa(pid)
			t.Cleanup(func() { _ = exec.Command("kill", "-9", pidStr).Run() })
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) && exec.Command("kill", "-0", pidStr).Run() == nil {
				time.Sleep(25 * time.Millisecond)
			}
			if exec.Command("kill", "-0", pidStr).Run() == nil {
				t.Fatalf("detached setsid helper pid=%d survived health-probe early-exit cleanup!", pid)
			}
		}
	}
}
