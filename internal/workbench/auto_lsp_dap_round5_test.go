package workbench

import (
	"archive/zip"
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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/godebug"
	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
)

type round5FuncProvider func(context.Context, toolchain.ToolSpec) (toolchain.ReleaseInfo, error)

func (f round5FuncProvider) LatestRelease(ctx context.Context, spec toolchain.ToolSpec) (toolchain.ReleaseInfo, error) {
	return f(ctx, spec)
}

func makeRound5Zip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestPythonDebugProjectVenvAndPriority verifies P1-1:
//   - (a) Target interpreter without debugpy + project .venv with debugpy
//     resolves the project .venv adapter cleanly for BOTH launch and remote
//     Listen configurations.
//   - (b) Strict priority ordering when explicit custom config, target
//     interpreter, project .venv, isolated PATH, and IDE-managed tool coexist:
//     explicit config -> target Python with debugpy -> project .venv -> isolated PATH -> managed tool.
func TestPythonDebugProjectVenvAndPriority(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock Python/debugpy stubs")
	}

	writeStub := func(path, body string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}

	// Stub python that exits 1 on `import importlib.util...` (does NOT have debugpy).
	noDebugpyPy := writeStub(filepath.Join(t.TempDir(), "sys", "python3"), "#!/bin/sh\nexit 1\n")
	// Stub python that exits 0 on module check (HAS debugpy).
	hasDebugpyPy := writeStub(filepath.Join(t.TempDir(), "target-with-debugpy", "python3"), "#!/bin/sh\nexit 0\n")

	t.Run("target-without-debugpy-resolves-project-venv-for-launch-and-remote-listen", func(t *testing.T) {
		projRoot := t.TempDir()
		venvPy := writeStub(filepath.Join(projRoot, ".venv", "bin", "python"), "#!/bin/sh\nexit 0\n")
		writeStub(filepath.Join(projRoot, ".venv", "bin", "debugpy"), "#!/bin/sh\necho venv-debugpy\n")

		pathDebugpy := writeStub(filepath.Join(t.TempDir(), "pathbin", "debugpy"), "#!/bin/sh\necho path-debugpy\n")
		mgr := toolchain.NewManager(t.TempDir(), toolchain.WithLookPath(func(name string) (string, error) {
			if name == "debugpy" {
				return pathDebugpy, nil
			}
			return "", os.ErrNotExist
		}))
		// Also plant managed debugpy so PATH + managed both exist as lower fallbacks.
		managedVenv := filepath.Join(mgr.ToolsDir(), "debugpy", "1.8.14", "venv", "bin")
		writeStub(filepath.Join(managedVenv, "python"), "#!/bin/sh\nexit 0\n")
		writeStub(filepath.Join(managedVenv, "debugpy"), "#!/bin/sh\necho managed\n")
		if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "debugpy", "state.json"), []byte(`{"toolId":"debugpy","activeVersion":"1.8.14","activeBinary":"venv/bin/debugpy"}`), 0o600); err != nil {
			t.Fatal(err)
		}

		// Launch mode
		launchPlan := pythonDebugPlan{
			mgr:             mgr,
			managedToolsDir: mgr.ToolsDir(),
			projectRoot:     projRoot,
			launch:          godebug.PythonLaunch{Python: noDebugpyPy},
		}
		py, cmd, _, src, rel, found := resolveAndAcquireDebugpyLauncher(context.Background(), launchPlan, launchPlan.launch.Python)
		rel()
		if !found || src != toolchain.SourceProjectEnv || filepath.Clean(py) != filepath.Clean(venvPy) || cmd != "" {
			t.Fatalf("launch resolution = (py=%q, cmd=%q, src=%q, found=%v), want SourceProjectEnv py=%q", py, cmd, src, found, venvPy)
		}

		// Remote Listen mode
		listenPlan := pythonDebugPlan{
			remote:          true,
			mgr:             mgr,
			managedToolsDir: mgr.ToolsDir(),
			projectRoot:     projRoot,
			attach:          godebug.PythonAttach{Listen: true, Python: noDebugpyPy, Host: "127.0.0.1", Port: 5678},
		}
		py, cmd, _, src, rel, found = resolveAndAcquireDebugpyLauncher(context.Background(), listenPlan, listenPlan.attach.Python)
		rel()
		if !found || src != toolchain.SourceProjectEnv || filepath.Clean(py) != filepath.Clean(venvPy) || cmd != "" {
			t.Fatalf("remote Listen resolution = (py=%q, cmd=%q, src=%q, found=%v), want SourceProjectEnv py=%q", py, cmd, src, found, venvPy)
		}

		// Also verify project .venv with ONLY python+debugpy module (no bin/debugpy script).
		projModuleOnly := t.TempDir()
		venvModPy := writeStub(filepath.Join(projModuleOnly, ".venv", "bin", "python"), "#!/bin/sh\nexit 0\n")
		modPlan := pythonDebugPlan{
			mgr:             mgr,
			managedToolsDir: mgr.ToolsDir(),
			projectRoot:     projModuleOnly,
			launch:          godebug.PythonLaunch{Python: noDebugpyPy},
		}
		py, cmd, _, src, rel, found = resolveAndAcquireDebugpyLauncher(context.Background(), modPlan, modPlan.launch.Python)
		rel()
		if !found || src != toolchain.SourceProjectEnv || filepath.Clean(py) != filepath.Clean(venvModPy) || cmd != "" {
			t.Fatalf("module-only venv resolution = (py=%q, cmd=%q, src=%q, found=%v), want SourceProjectEnv py=%q", py, cmd, src, found, venvModPy)
		}
	})

	t.Run("strict-5-tier-priority-ordering", func(t *testing.T) {
		projRoot := t.TempDir()
		customDebugpy := writeStub(filepath.Join(t.TempDir(), "custom", "debugpy"), "#!/bin/sh\necho custom\n")
		venvPy := writeStub(filepath.Join(projRoot, ".venv", "bin", "python"), "#!/bin/sh\nexit 0\n")
		writeStub(filepath.Join(projRoot, ".venv", "bin", "debugpy"), "#!/bin/sh\necho venv\n")
		pathDebugpy := writeStub(filepath.Join(t.TempDir(), "path", "debugpy"), "#!/bin/sh\necho path\n")

		var allowPath bool = true
		mgr := toolchain.NewManager(t.TempDir(), toolchain.WithLookPath(func(name string) (string, error) {
			if name == "debugpy" && allowPath {
				return pathDebugpy, nil
			}
			return "", os.ErrNotExist
		}))
		managedVenv := filepath.Join(mgr.ToolsDir(), "debugpy", "1.8.14", "venv", "bin")
		managedPy := writeStub(filepath.Join(managedVenv, "python"), "#!/bin/sh\nexit 0\n")
		writeStub(filepath.Join(managedVenv, "debugpy"), "#!/bin/sh\necho managed\n")
		if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "debugpy", "state.json"), []byte(`{"toolId":"debugpy","activeVersion":"1.8.14","activeBinary":"venv/bin/debugpy"}`), 0o600); err != nil {
			t.Fatal(err)
		}

		// Tier 1: explicit custom config beats targetPy-with-debugpy, .venv, PATH, managed.
		p1 := pythonDebugPlan{
			mgr:             mgr,
			managedToolsDir: mgr.ToolsDir(),
			projectRoot:     projRoot,
			projCustomPath:  customDebugpy,
		}
		_, cmd, _, src, rel, found := resolveAndAcquireDebugpyLauncher(context.Background(), p1, hasDebugpyPy)
		rel()
		if !found || src != toolchain.SourceCustom || filepath.Clean(cmd) != filepath.Clean(customDebugpy) {
			t.Fatalf("tier 1 (custom) = (cmd=%q, src=%q, found=%v), want SourceCustom %q", cmd, src, found, customDebugpy)
		}

		// Tier 2: target Python with debugpy beats .venv, PATH, managed.
		p2 := pythonDebugPlan{
			mgr:             mgr,
			managedToolsDir: mgr.ToolsDir(),
			projectRoot:     projRoot,
		}
		py, cmd, _, src, rel, found := resolveAndAcquireDebugpyLauncher(context.Background(), p2, hasDebugpyPy)
		rel()
		if !found || filepath.Clean(py) != filepath.Clean(hasDebugpyPy) || cmd != "" {
			t.Fatalf("tier 2 (target Python with debugpy) = (py=%q, cmd=%q, src=%q, found=%v), want target %q", py, cmd, src, found, hasDebugpyPy)
		}

		// Tier 3: project .venv beats isolated PATH and managed when target Python lacks debugpy.
		py, cmd, _, src, rel, found = resolveAndAcquireDebugpyLauncher(context.Background(), p2, noDebugpyPy)
		rel()
		if !found || src != toolchain.SourceProjectEnv || filepath.Clean(py) != filepath.Clean(venvPy) {
			t.Fatalf("tier 3 (project .venv) = (py=%q, cmd=%q, src=%q, found=%v), want SourceProjectEnv %q", py, cmd, src, found, venvPy)
		}

		// Tier 4: isolated PATH beats managed when no project .venv has debugpy.
		p4 := pythonDebugPlan{
			mgr:             mgr,
			managedToolsDir: mgr.ToolsDir(),
			projectRoot:     t.TempDir(),
		}
		_, cmd, _, src, rel, found = resolveAndAcquireDebugpyLauncher(context.Background(), p4, noDebugpyPy)
		rel()
		if !found || src != toolchain.SourceSystemPATH || filepath.Clean(cmd) != filepath.Clean(pathDebugpy) {
			t.Fatalf("tier 4 (isolated PATH) = (cmd=%q, src=%q, found=%v), want SourceSystemPATH %q", cmd, src, found, pathDebugpy)
		}

		// Tier 5: managed tool fallback when PATH also lacks debugpy (and holds shared version ref!).
		allowPath = false
		py, _, ver, src, rel, found := resolveAndAcquireDebugpyLauncher(context.Background(), p4, noDebugpyPy)
		if !found || src != toolchain.SourceIDEManaged || filepath.Clean(py) != filepath.Clean(managedPy) || ver != "1.8.14" {
			rel()
			t.Fatalf("tier 5 (managed) = (py=%q, ver=%q, src=%q, found=%v), want SourceIDEManaged %q 1.8.14", py, ver, src, found, managedPy)
		}
		if !mgr.IsVersionInUse("debugpy", "1.8.14") {
			rel()
			t.Fatal("tier 5 managed debugpy did not acquire shared version ref")
		}
		rel()
		if mgr.IsVersionInUse("debugpy", "1.8.14") {
			t.Fatal("tier 5 managed debugpy did not release shared version ref")
		}
	})
}

// TestJavaDebugCrossWindowJDTLSSharedRef verifies P1-3:
// Window A auto-installs java-debug v1, runs remote-jvm attach (loading JDT.LS
// + java-debug v1), cancels DAP while JDT.LS stays running -> Manager B sharing
// the same toolsDir can ONLY stage java-debug v2 (cannot activate while JDT.LS
// holds v1 ref), and once JDT.LS exits, java-debug v2 activates cleanly!
func TestJavaDebugCrossWindowJDTLSSharedRef(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock JDT.LS")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required for mock JDT.LS server")
	}

	makeJavaDebugVSIX := func(ver string) ([]byte, string) {
		jar := makeRound5Zip(t, map[string][]byte{"META-INF/MANIFEST.MF": []byte("Manifest-Version: 1.0\nBundle-Version: " + ver + "\n")})
		vsix := makeRound5Zip(t, map[string][]byte{
			"extension/server/com.microsoft.java.debug.plugin-" + ver + ".jar": jar,
		})
		sum := sha256.Sum256(vsix)
		return vsix, hex.EncodeToString(sum[:])
	}
	vsixV1, shaV1 := makeJavaDebugVSIX("0.52.0")
	vsixV2, shaV2 := makeJavaDebugVSIX("0.53.0")

	var mu sync.Mutex
	servedVer := "0.52.0"
	servedVSIX := vsixV1
	servedSHA := shaV1

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		body := servedVSIX
		mu.Unlock()
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	provider := round5FuncProvider(func(_ context.Context, spec toolchain.ToolSpec) (toolchain.ReleaseInfo, error) {
		if spec.ID != "java-debug" {
			return toolchain.ReleaseInfo{}, toolchain.ErrNoReleaseProvider
		}
		mu.Lock()
		v, s := servedVer, servedSHA
		mu.Unlock()
		return toolchain.ReleaseInfo{
			Version: v,
			Asset: &toolchain.ReleaseAsset{
				Version: v,
				URL:     srv.URL + "/java-debug-" + v + ".vsix",
				Format:  toolchain.ArchiveVSIX,
				SHA256:  s,
			},
		}, nil
	})

	sharedAppData := t.TempDir()
	mgrA := toolchain.NewManager(sharedAppData,
		toolchain.WithHTTPClient(srv.Client()),
		toolchain.WithAllowedDownloadHosts(srv.URL),
		toolchain.WithReleaseProvider(provider),
		toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
	)
	mgrB := toolchain.NewManager(sharedAppData,
		toolchain.WithHTTPClient(srv.Client()),
		toolchain.WithAllowedDownloadHosts(srv.URL),
		toolchain.WithReleaseProvider(provider),
		toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
	)

	root, _ := filepath.EvalSymlinks(t.TempDir())
	writeSearchFixture(t, root, "pom.xml", "<project></project>\n")
	writeSearchFixture(t, root, "Main.java", "class Main {}\n")
	recordFile := filepath.Join(root, "dap-shared-ref.json")

	// Install mock jdtls in shared managed dir.
	jdtlsDir := filepath.Join(mgrA.ToolsDir(), "jdtls", "1.40.0")
	if err := os.MkdirAll(jdtlsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeMockJDTLSWithDAPServer(t, jdtlsDir, pyBin, recordFile)
	if err := os.WriteFile(filepath.Join(mgrA.ToolsDir(), "jdtls", "state.json"), []byte(`{"toolId":"jdtls","activeVersion":"1.40.0","activeBinary":"jdtls"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// Window A installs java-debug v1 (0.52.0).
	if r := mgrA.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug"}); r.Action != toolchain.SyncInstalled || r.State.ActiveVersion != "0.52.0" {
		t.Fatalf("Window A install java-debug v1 = %+v", r)
	}

	appA, wA, _ := startAutoSyncWorkbench(t, mgrA, func(w *workbench) {
		w.autoToolSyncForTest = false
		w.setProjectTrust(root, true, false)
	})
	appA.Post(func() { wA.openProject(root) })
	appA.WaitFor("id:folder-entries >> text:Main.java", uiWait)

	// Window A runs remote-jvm attach (starts JDT.LS with java-debug v1 bundle).
	appA.Post(func() {
		wA.launchUnifiedDAPNow(wA.project.Get(), goRunConfig{
			ID:         "java-remote-shared-ref",
			Name:       "Remote JVM",
			TypeID:     "remote-jvm",
			RemoteHost: "127.0.0.1",
			RemotePort: "5005",
		}, nil)
	})
	appA.WaitUntil(8*time.Second, func() bool {
		_, err := os.Stat(recordFile)
		return err == nil
	})

	// Cancel DAP session while JDT.LS stays running!
	appA.Post(func() {
		if s := wA.goDebugSession(); s != nil {
			s.cancel()
		}
	})
	appA.WaitUntil(uiWait, func() bool {
		s := wA.goDebugSession()
		return s == nil || !s.active.Get()
	})

	// Confirm JDT.LS is still running AND still holds the cross-window shared ref for java-debug 0.52.0!
	if !mgrB.IsVersionInUse("java-debug", "0.52.0") {
		t.Fatal("Manager B does not see java-debug 0.52.0 in use while Window A's JDT.LS is still running!")
	}

	// Publish java-debug v2 (0.53.0): Manager B MUST ONLY stage v2, NEVER activate while JDT.LS runs!
	mu.Lock()
	servedVer = "0.53.0"
	servedVSIX = vsixV2
	servedSHA = shaV2
	mu.Unlock()

	rStage := mgrB.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug", ForceCheck: true})
	if rStage.Action != toolchain.SyncStaged || rStage.State.ActiveVersion != "0.52.0" || rStage.State.PendingVersion != "0.53.0" {
		t.Fatalf("Manager B SyncTool while Window A JDT.LS holds v1 = %+v, want SyncStaged active=0.52.0 pending=0.53.0", rStage)
	}
	if _, actErr := mgrB.ActivatePending("java-debug"); !errors.Is(actErr, toolchain.ErrToolInUse) {
		t.Fatalf("Manager B ActivatePending while JDT.LS runs = %v, want ErrToolInUse", actErr)
	}

	// Stop the last JDT.LS session in Window A -> refcount drops to 0 and v2 activates cleanly!
	var jdtlsSess *lsp.Session
	appA.Post(func() {
		jdtlsSess = wA.project.Get().lsp.router.Session("jdtls")
	})
	appA.Settle()
	if jdtlsSess == nil {
		t.Fatal("expected running jdtls session in Window A")
	}
	jdtlsSess.Stop(context.Background())

	appA.WaitUntil(5*time.Second, func() bool {
		return !mgrB.IsVersionInUse("java-debug", "0.52.0")
	})

	// Either Window A's idle activation or Manager B's ActivatePending promotes v2 cleanly.
	appA.WaitUntil(5*time.Second, func() bool {
		st, err := mgrB.State("java-debug")
		if err == nil && st.ActiveVersion == "0.53.0" && st.PendingVersion == "" {
			return true
		}
		if promoted, actErr := mgrB.ActivatePending("java-debug"); actErr == nil && promoted.ActiveVersion == "0.53.0" {
			return true
		}
		return false
	})
	finalSt, err := mgrB.State("java-debug")
	if err != nil || finalSt.ActiveVersion != "0.53.0" || finalSt.PendingVersion != "" {
		t.Fatalf("java-debug v2 failed to activate after JDT.LS stopped: %+v (err=%v)", finalSt, err)
	}
}

// TestJavaDebugLateReloadDoesNotBlockUIThread verifies P1-4:
// With a mock JDT.LS delaying its `shutdown` RPC by 800ms, triggering a late
// java-debug reload detaches the old JDT.LS without blocking the NSGo engine
// thread — an independent Scope.Post UI callback posted during reload executes
// promptly (well below 800ms).
func TestJavaDebugLateReloadDoesNotBlockUIThread(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock JDT.LS")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required for mock JDT.LS server")
	}

	root, _ := filepath.EvalSymlinks(t.TempDir())
	writeSearchFixture(t, root, "pom.xml", "<project></project>\n")
	writeSearchFixture(t, root, "Main.java", "class Main {}\n")
	recordFile := filepath.Join(root, "dap-async-reload.json")
	shutdownStartedFile := filepath.Join(root, "shutdown-started.flag")

	// Write a mock JDT.LS whose shutdown RPC sleeps 800ms before replying.
	writeSlowShutdownJDTLS := func(dir string) string {
		pyScript := filepath.Join(dir, "mock_slow_jdtls.py")
		code := fmt.Sprintf(`import json, socket, sys, threading, time

record_path = %q
shutdown_flag = %q
bundles_seen = []

def dap_worker(srv):
    while True:
        try:
            conn, _ = srv.accept()
        except Exception:
            break
        r = conn.makefile("rb")
        w = conn.makefile("wb")
        def read_dap():
            h = {}
            while True:
                line = r.readline()
                if not line: return None
                if line in (b'\r\n', b'\n'): break
                k, _, v = line.decode().partition(':')
                h[k.strip().lower()] = v.strip()
            n = int(h.get('content-length', '0'))
            return json.loads(r.read(n).decode()) if n > 0 else None
        def send_dap(o):
            b = json.dumps(o).encode()
            w.write(f"Content-Length: {len(b)}\r\n\r\n".encode() + b)
            w.flush()
        seq = 0
        while True:
            m = read_dap()
            if not m: break
            seq += 1
            cmd = m.get('command')
            if cmd == 'initialize':
                send_dap({'seq': seq, 'type': 'response', 'request_seq': m['seq'], 'success': True, 'command': cmd, 'body': {'supportsConfigurationDoneRequest': True}})
                seq += 1
                send_dap({'seq': seq, 'type': 'event', 'event': 'initialized'})
            elif cmd in ('launch', 'attach'):
                open(record_path, "w").write(json.dumps({"bundles": bundles_seen, "command": cmd}))
                send_dap({'seq': seq, 'type': 'response', 'request_seq': m['seq'], 'success': True, 'command': cmd, 'body': {}})
            else:
                send_dap({'seq': seq, 'type': 'response', 'request_seq': m['seq'], 'success': True, 'command': cmd, 'body': {}})
                if cmd == 'disconnect':
                    break
        try:
            conn.close()
        except Exception:
            pass

def read_lsp():
    h = {}
    while True:
        line = sys.stdin.buffer.readline()
        if not line: return None
        if line in (b'\r\n', b'\n'): break
        k, _, v = line.decode().partition(':')
        h[k.strip().lower()] = v.strip()
    n = int(h.get('content-length', '0'))
    return json.loads(sys.stdin.buffer.read(n).decode()) if n > 0 else None

def send_lsp(o):
    b = json.dumps(o).encode()
    sys.stdout.buffer.write(f"Content-Length: {len(b)}\r\n\r\n".encode() + b)
    sys.stdout.buffer.flush()

dap_srv = None
while True:
    m = read_lsp()
    if not m: break
    method = m.get('method')
    if method == 'initialize':
        init_opts = (m.get('params') or {}).get('initializationOptions') or {}
        bundles_seen = init_opts.get('bundles') or []
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': {'capabilities': {'executeCommandProvider': {'commands': ['vscode.java.startDebugSession']}}}})
    elif method == 'workspace/executeCommand':
        if not bundles_seen:
            send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'error': {'code': -32603, 'message': 'java-debug bundle not loaded'}})
            continue
        if dap_srv is None:
            dap_srv = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
            dap_srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
            dap_srv.bind(('127.0.0.1', 0))
            dap_srv.listen(4)
            threading.Thread(target=dap_worker, args=(dap_srv,), daemon=True).start()
        port = dap_srv.getsockname()[1]
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': port})
    elif method == 'shutdown':
        if not bundles_seen:
            open(shutdown_flag, "w").write("started")
            time.sleep(0.8)
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': None})
    elif method == 'exit':
        break
    elif 'id' in m:
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': None})
`, recordFile, shutdownStartedFile)
		if err := os.WriteFile(pyScript, []byte(code), 0o644); err != nil {
			t.Fatal(err)
		}
		launcher := filepath.Join(dir, "jdtls")
		if err := os.WriteFile(launcher, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s' \"$@\"\n", pyBin, pyScript)), 0o755); err != nil {
			t.Fatal(err)
		}
		return launcher
	}

	jar := makeRound5Zip(t, map[string][]byte{"META-INF/MANIFEST.MF": []byte("Manifest-Version: 1.0\n")})
	vsix := makeRound5Zip(t, map[string][]byte{
		"extension/server/com.microsoft.java.debug.plugin-0.53.0.jar": jar,
	})
	sum := sha256.Sum256(vsix)
	hexSum := hex.EncodeToString(sum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(vsix)
	}))
	defer srv.Close()

	javaDebugProv := round5FuncProvider(func(_ context.Context, spec toolchain.ToolSpec) (toolchain.ReleaseInfo, error) {
		if spec.ID != "java-debug" {
			return toolchain.ReleaseInfo{}, toolchain.ErrNoReleaseProvider
		}
		return toolchain.ReleaseInfo{
			Version: "0.53.0",
			Asset: &toolchain.ReleaseAsset{
				Version: "0.53.0",
				URL:     srv.URL + "/java-debug.vsix",
				Format:  toolchain.ArchiveVSIX,
				SHA256:  hexSum,
			},
		}, nil
	})

	mgr := toolchain.NewManager(t.TempDir(),
		toolchain.WithHTTPClient(srv.Client()),
		toolchain.WithAllowedDownloadHosts(srv.URL),
		toolchain.WithReleaseProvider(javaDebugProv),
		toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
	)
	jdtlsDir := filepath.Join(mgr.ToolsDir(), "jdtls", "1.40.0")
	if err := os.MkdirAll(jdtlsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	jdtlsBin := writeSlowShutdownJDTLS(jdtlsDir)
	if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "jdtls", "state.json"), []byte(`{"toolId":"jdtls","activeVersion":"1.40.0","activeBinary":"jdtls"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
		w.autoToolSyncForTest = false
		w.setProjectTrust(root, true, false)
	})
	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:Main.java", uiWait)

	// Pre-start slow-shutdown jdtls WITHOUT java-debug bundle.
	app.Post(func() {
		tree := w.project.Get()
		sess := lsp.NewSession(lsp.SessionOptions{
			Root:       root,
			Spec:       lsp.ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}, ToolID: "jdtls"},
			Executable: jdtlsBin,
			Trusted:    func() bool { return true },
		})
		tree.lsp.router.AddSession(sess)
		go func() { _, _ = sess.EnsureStarted(context.Background()) }()
	})
	app.WaitUntil(5*time.Second, func() bool {
		return readOnUI(app, func() bool {
			st, _ := w.project.Get().lsp.router.Session("jdtls").State()
			return st == lsp.StateRunning
		})
	})

	// Late-install java-debug 0.53.0.
	if r := mgr.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug"}); r.Action != toolchain.SyncInstalled {
		t.Fatalf("late install java-debug = %+v", r)
	}

	// Trigger Java debug reload which must detach old JDT.LS and run its 800ms shutdown off the engine thread!
	app.Post(func() {
		w.launchUnifiedDAPNow(w.project.Get(), goRunConfig{
			ID:         "java-remote-nonblocking",
			Name:       "Remote JVM Non-Blocking",
			TypeID:     "remote-jvm",
			RemoteHost: "127.0.0.1",
			RemotePort: "5005",
		}, nil)
	})

	// Wait until the old JDT.LS actually enters its 800ms shutdown sleep while
	// pumping the headless app loop so Phase 1 Scope.Post executes normally.
	app.WaitUntil(5*time.Second, func() bool {
		_, err := os.Stat(shutdownStartedFile)
		return err == nil
	})

	// Post an independent UI callback while old JDT.LS is sleeping inside shutdown RPC.
	// It MUST execute promptly (far below the 800ms shutdown delay!).
	uiPingStart := time.Now()
	uiPingDone := make(chan time.Duration, 1)
	w.cx.Post(func() {
		uiPingDone <- time.Since(uiPingStart)
	})
	app.Settle()
	select {
	case latency := <-uiPingDone:
		if latency >= 400*time.Millisecond {
			t.Fatalf("Scope.Post UI callback blocked during JDT.LS reload: latency=%v (want < 400ms vs 800ms shutdown)", latency)
		}
	default:
		t.Fatal("Scope.Post UI callback did not execute promptly during 800ms JDT.LS shutdown!")
	}

	// Reload should still finish cleanly with the java-debug bundle!
	app.WaitUntil(8*time.Second, func() bool {
		_, err := os.Stat(recordFile)
		return err == nil
	})
	app.Post(func() {
		if s := w.goDebugSession(); s != nil {
			s.cancel()
		}
	})
	app.WaitUntil(uiWait, func() bool {
		s := w.goDebugSession()
		return s == nil || !s.active.Get()
	})
	data, err := os.ReadFile(recordFile)
	if err != nil || !strings.Contains(string(data), "com.microsoft.java.debug.plugin") {
		t.Fatalf("reloaded jdtls did not receive java-debug bundle: %q (err=%v)", string(data), err)
	}
}

// TestAutoSyncRustFallbackLLDBDAPActivatesOnIdleAndLaunch verifies P2-1:
// In a Rust project where preferred codelldb is absent and fallback IDE-managed
// lldb-dap is selected, staged lldb-dap updates activate IMMEDIATELY on debug
// session idle AND immediately before the next debug launch.
func TestAutoSyncRustFallbackLLDBDAPActivatesOnIdleAndLaunch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock lldb-dap")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required for mock DAP server")
	}

	root, _ := filepath.EvalSymlinks(t.TempDir())
	writeSearchFixture(t, root, "Cargo.toml", "[package]\nname = \"demo\"\nversion = \"0.1.0\"\n")
	writeSearchFixture(t, root, "src/main.rs", "fn main() {}\n")

	makeMockLLDBDAP := func(version, markerPath string) []byte {
		return []byte(fmt.Sprintf(`#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "lldb-dap %s"
  exit 0
fi
exec '%s' -c '
import json, sys, time
marker = %q
def read_msg():
    h = {}
    while True:
        line = sys.stdin.buffer.readline()
        if not line: return None
        if line in (b"\r\n", b"\n"): break
        k, _, v = line.decode().partition(":")
        h[k.strip().lower()] = v.strip()
    n = int(h.get("content-length", "0"))
    return json.loads(sys.stdin.buffer.read(n).decode()) if n > 0 else None
def send_msg(o):
    b = json.dumps(o).encode()
    sys.stdout.buffer.write(f"Content-Length: {len(b)}\r\n\r\n".encode() + b)
    sys.stdout.buffer.flush()
seq = 0
while True:
    m = read_msg()
    if not m: break
    seq += 1
    cmd = m.get("command")
    if cmd == "initialize":
        open(marker, "w").write(%q)
        send_msg({"seq": seq, "type": "response", "request_seq": m["seq"], "success": True, "command": cmd, "body": {"supportsConfigurationDoneRequest": True}})
        seq += 1
        send_msg({"seq": seq, "type": "event", "event": "initialized"})
    else:
        send_msg({"seq": seq, "type": "response", "request_seq": m["seq"], "success": True, "command": cmd, "body": {}})
        if cmd == "disconnect":
            break
'
`, version, pyBin, markerPath, version))
	}

	var nowMu sync.Mutex
	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	mgr, provider, _ := newAutoSyncFixture(t, nil, func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}, 1*time.Hour)

	v1Marker := filepath.Join(root, "lldb-v1.txt")
	v2Marker := filepath.Join(root, "lldb-v2.txt")
	v3Marker := filepath.Join(root, "lldb-v3.txt")

	// Install fallback lldb-dap 1.0.0 (NOT codelldb!).
	setRound4MockRelease(provider, "rust-analyzer", "1.0.0", makeRound4ValidExecPayload("1.0.0"))
	setRound4MockRelease(provider, "lldb-dap", "1.0.0", makeMockLLDBDAP("1.0.0", v1Marker))
	if r := mgr.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "lldb-dap"}); r.Action != toolchain.SyncInstalled {
		t.Fatalf("install lldb-dap v1 = %+v", r)
	}

	app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
		w.autoToolSyncForTest = true
		w.autoToolSyncDebounce = 10 * time.Millisecond
		w.setProjectTrust(root, true, false)
	})
	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:Cargo.toml", uiWait)
	app.WaitUntil(5*time.Second, func() bool {
		st, err := mgr.State("rust-analyzer")
		return err == nil && st.ActiveVersion == "1.0.0"
	})

	// 1. Launch Rust debug session -> uses fallback lldb-dap 1.0.0.
	app.Post(func() {
		w.launchUnifiedDAPNow(w.project.Get(), goRunConfig{
			ID:         "rust-fallback-1",
			Name:       "Rust Fallback v1",
			TypeID:     "cargo-run",
			Executable: filepath.Join(root, "demo"),
		}, nil)
	})
	app.WaitUntil(5*time.Second, func() bool {
		_, err := os.Stat(v1Marker)
		return err == nil
	})
	app.WaitUntil(5*time.Second, func() bool {
		st, err := mgr.State("lldb-dap")
		return err == nil && st.LastKnownGoodVersion == "1.0.0"
	})

	// 2. Stage lldb-dap 2.0.0 while v1 debug session is active.
	setRound4MockRelease(provider, "lldb-dap", "2.0.0", makeMockLLDBDAP("2.0.0", v2Marker))
	nowMu.Lock()
	now = now.Add(2 * time.Hour)
	nowMu.Unlock()
	if r := mgr.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "lldb-dap"}); r.Action != toolchain.SyncStaged {
		t.Fatalf("expected active fallback lldb-dap v1 to stage v2, got %+v", r)
	}

	// 3. Stop v1 debug session -> lldb-dap 2.0.0 MUST activate immediately on idle!
	app.Post(func() {
		if s := w.goDebugSession(); s != nil {
			s.cancel()
		}
	})
	app.WaitUntil(5*time.Second, func() bool {
		st, err := mgr.State("lldb-dap")
		return err == nil && st.ActiveVersion == "2.0.0" && st.PendingVersion == ""
	})

	// 4. Confirm v2 healthy, then stage lldb-dap 3.0.0 directly (simulating another
	//    window staging v3 before next launch) -> next Rust launch MUST promote v3
	//    immediately before starting the adapter!
	mgr.ConfirmVersionHealthy("lldb-dap", "2.0.0")
	setRound4MockRelease(provider, "lldb-dap", "3.0.0", makeMockLLDBDAP("3.0.0", v3Marker))
	lldbSpec, _ := toolchain.LookupSpec("lldb-dap")
	if _, err := mgr.StageLatest(context.Background(), lldbSpec, nil); err != nil {
		t.Fatalf("StageLatest lldb-dap v3: %v", err)
	}
	// Invalidate live policy demands to also test lazy/async demand recomputation!
	app.Post(func() {
		w.updateLiveToolPolicy(w.project.Get(), true)
	})
	app.Settle()

	app.Post(func() {
		w.launchUnifiedDAPNow(w.project.Get(), goRunConfig{
			ID:         "rust-fallback-3",
			Name:       "Rust Fallback v3",
			TypeID:     "cargo-run",
			Executable: filepath.Join(root, "demo"),
		}, nil)
	})
	app.WaitUntil(5*time.Second, func() bool {
		_, err := os.Stat(v3Marker)
		return err == nil
	})
	st, err := mgr.State("lldb-dap")
	if err != nil || st.ActiveVersion != "3.0.0" || st.PendingVersion != "" {
		t.Fatalf("expected lldb-dap v3 promoted before next Rust launch, got %+v (err=%v)", st, err)
	}
	app.Post(func() {
		if s := w.goDebugSession(); s != nil {
			s.cancel()
		}
	})
	app.WaitUntil(uiWait, func() bool {
		s := w.goDebugSession()
		return s == nil || !s.active.Get()
	})
}

// TestRuffPerDocumentSubmoduleRouting verifies P2-2:
//   - (a) Opening sub-a/app.py (with sub-a/ruff.toml) then sub-b/other.py (no
//     ruff marker) -> Ruff ONLY receives didOpen for sub-a/app.py, NEVER for
//     sub-b/other.py.
//   - (b) Reverse order (sub-b/other.py then sub-a/app.py) -> Ruff STILL ONLY
//     receives didOpen for sub-a/app.py.
//   - (c) Closing marked tab sub-a/app.py -> Ruff receives didClose and stops,
//     while sub-b/other.py remains open on basedpyright.
//   - (d) Adding/removing marker file sub-b/ruff.toml while tabs are open ->
//     Ruff receives didOpen when marker is added and didClose when marker is
//     removed without leaking across submodules.
func TestRuffPerDocumentSubmoduleRouting(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock LSP servers")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required for mock LSP servers")
	}

	writeRecordingLSP := func(dir, binName, logFile string) string {
		pyScript := filepath.Join(dir, binName+"_mock.py")
		code := fmt.Sprintf(`import json, sys

log_path = %q

def log_event(ev):
    with open(log_path, "a") as f:
        f.write(json.dumps(ev) + "\n")

def read_lsp():
    h = {}
    while True:
        line = sys.stdin.buffer.readline()
        if not line: return None
        if line in (b'\r\n', b'\n'): break
        k, _, v = line.decode().partition(':')
        h[k.strip().lower()] = v.strip()
    n = int(h.get('content-length', '0'))
    return json.loads(sys.stdin.buffer.read(n).decode()) if n > 0 else None

def send_lsp(o):
    b = json.dumps(o).encode()
    sys.stdout.buffer.write(f"Content-Length: {len(b)}\r\n\r\n".encode() + b)
    sys.stdout.buffer.flush()

while True:
    m = read_lsp()
    if not m: break
    method = m.get('method')
    if method == 'initialize':
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': {'capabilities': {'textDocumentSync': 1}}})
    elif method in ('textDocument/didOpen', 'textDocument/didChange', 'textDocument/didClose'):
        td = (m.get('params') or {}).get('textDocument') or {}
        log_event({'method': method, 'uri': td.get('uri', '')})
    elif method == 'shutdown':
        log_event({'method': method, 'uri': ''})
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': None})
    elif method == 'exit':
        break
    elif 'id' in m:
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': None})
`, logFile)
		if err := os.WriteFile(pyScript, []byte(code), 0o644); err != nil {
			t.Fatal(err)
		}
		launcher := filepath.Join(dir, binName)
		if err := os.WriteFile(launcher, []byte(fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo '%s 1.0.0'; exit 0; fi\nexec '%s' '%s' \"$@\"\n", binName, pyBin, pyScript)), 0o755); err != nil {
			t.Fatal(err)
		}
		return launcher
	}

	type lspEvent struct {
		Method string `json:"method"`
		URI    string `json:"uri"`
	}
	readEvents := func(logPath string) []lspEvent {
		data, err := os.ReadFile(logPath)
		if err != nil {
			return nil
		}
		var out []lspEvent
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			var ev lspEvent
			if json.Unmarshal([]byte(line), &ev) == nil {
				out = append(out, ev)
			}
		}
		return out
	}
	hasEvent := func(logPath, method, suffix string) bool {
		for _, ev := range readEvents(logPath) {
			if ev.Method == method && strings.HasSuffix(ev.URI, suffix) {
				return true
			}
		}
		return false
	}

	setupWorkbench := func(t *testing.T) (string, string, string, *workbench, *nsgotest.App) {
		t.Helper()
		root, _ := filepath.EvalSymlinks(t.TempDir())
		writeSearchFixture(t, root, "sub-a/ruff.toml", "line-length = 100\n")
		writeSearchFixture(t, root, "sub-a/app.py", "x = 1\n")
		writeSearchFixture(t, root, "sub-b/other.py", "y = 2\n")

		logDir := t.TempDir()
		ruffLog := filepath.Join(logDir, "ruff.jsonl")
		bpLog := filepath.Join(logDir, "basedpyright.jsonl")

		mgr := toolchain.NewManager(t.TempDir(), toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))

		ruffDir := filepath.Join(mgr.ToolsDir(), "ruff", "0.9.0")
		if err := os.MkdirAll(ruffDir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeRecordingLSP(ruffDir, "ruff", ruffLog)
		if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "ruff", "state.json"), []byte(`{"toolId":"ruff","activeVersion":"0.9.0","activeBinary":"ruff"}`), 0o600); err != nil {
			t.Fatal(err)
		}

		bpDir := filepath.Join(mgr.ToolsDir(), "basedpyright", "1.20.0")
		if err := os.MkdirAll(bpDir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeRecordingLSP(bpDir, "basedpyright-langserver", bpLog)
		if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "basedpyright", "state.json"), []byte(`{"toolId":"basedpyright","activeVersion":"1.20.0","activeBinary":"basedpyright-langserver"}`), 0o600); err != nil {
			t.Fatal(err)
		}

		app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
			w.autoToolSyncForTest = false
			w.setProjectTrust(root, true, false)
		})
		app.Post(func() { w.openProject(root) })
		app.WaitFor("id:folder-entries >> text:sub-a", uiWait)
		return root, ruffLog, bpLog, w, app
	}

	t.Run("open-marked-then-unmarked-close-marked-and-toggle-marker", func(t *testing.T) {
		root, ruffLog, bpLog, w, app := setupWorkbench(t)

		// (a) Open sub-a/app.py then sub-b/other.py concurrently.
		app.Post(func() { w.openFile(w.project.Get().root, "sub-a/app.py", false) })
		app.WaitUntil(5*time.Second, func() bool {
			return hasEvent(ruffLog, "textDocument/didOpen", "/sub-a/app.py") &&
				hasEvent(bpLog, "textDocument/didOpen", "/sub-a/app.py")
		})

		app.Post(func() { w.openFile(w.project.Get().root, "sub-b/other.py", false) })
		app.WaitUntil(5*time.Second, func() bool {
			return hasEvent(bpLog, "textDocument/didOpen", "/sub-b/other.py")
		})
		// Wait briefly to confirm Ruff never receives sub-b/other.py.
		time.Sleep(150 * time.Millisecond)
		if hasEvent(ruffLog, "textDocument/didOpen", "/sub-b/other.py") {
			t.Fatalf("Ruff wrongly received didOpen for unmarked sibling sub-b/other.py: %+v", readEvents(ruffLog))
		}

		// (d-1) Add sub-b/ruff.toml marker while both tabs are open -> Ruff MUST receive didOpen for sub-b/other.py!
		writeSearchFixture(t, root, "sub-b/ruff.toml", "line-length = 88\n")
		app.Post(func() {
			w.project.Get().revision.Update(func(n int) int { return n + 1 })
		})
		app.WaitUntil(5*time.Second, func() bool {
			return hasEvent(ruffLog, "textDocument/didOpen", "/sub-b/other.py")
		})

		// (d-2) Remove sub-b/ruff.toml marker while sub-a/app.py still keeps Ruff alive -> Ruff MUST receive didClose for sub-b/other.py!
		if err := os.Remove(filepath.Join(root, "sub-b", "ruff.toml")); err != nil {
			t.Fatal(err)
		}
		app.Post(func() {
			w.project.Get().revision.Update(func(n int) int { return n + 1 })
		})
		app.WaitUntil(5*time.Second, func() bool {
			return hasEvent(ruffLog, "textDocument/didClose", "/sub-b/other.py")
		})

		// (c) Close marked tab sub-a/app.py while sub-b/other.py stays open -> Ruff receives didClose and stops!
		app.Post(func() {
			w.openFile(w.project.Get().root, "sub-a/app.py", false)
		})
		app.WaitUntil(5*time.Second, func() bool {
			return readOnUI(app, func() bool {
				b := w.active.Get()
				return b != nil && b.path.Get() == "sub-a/app.py"
			})
		})
		app.Post(func() {
			w.closeFile()
		})
		closeDeadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(closeDeadline) {
			app.Settle()
			if hasEvent(ruffLog, "textDocument/didClose", "/sub-a/app.py") {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if !hasEvent(ruffLog, "textDocument/didClose", "/sub-a/app.py") {
			var tabPaths []string
			var ruffPresent bool
			var ruffLogs []string
			readOnUI(app, func() bool {
				tree := w.project.Get()
				for _, b := range w.projectTreeBuffers(tree) {
					tabPaths = append(tabPaths, b.path.Get())
				}
				ruffPresent = tree.lsp.router.Session("ruff") != nil
				tree.lsp.mu.Lock()
				ruffLogs = append([]string(nil), tree.lsp.logsByServer["ruff"]...)
				tree.lsp.mu.Unlock()
				return true
			})
			t.Fatalf("Ruff never received didClose for sub-a/app.py; tabs=%v ruffPresent=%v ruffLogs=%v ruffEvents=%+v bpEvents=%+v", tabPaths, ruffPresent, ruffLogs, readEvents(ruffLog), readEvents(bpLog))
		}
		app.WaitUntil(5*time.Second, func() bool {
			return readOnUI(app, func() bool {
				return w.project.Get().lsp.router.Session("ruff") == nil
			})
		})
	})

	t.Run("reverse-order-unmarked-then-marked", func(t *testing.T) {
		_, ruffLog, bpLog, w, app := setupWorkbench(t)

		// (b) Open sub-b/other.py FIRST, then sub-a/app.py.
		app.Post(func() { w.openFile(w.project.Get().root, "sub-b/other.py", false) })
		app.WaitUntil(5*time.Second, func() bool {
			return hasEvent(bpLog, "textDocument/didOpen", "/sub-b/other.py")
		})
		time.Sleep(100 * time.Millisecond)
		if hasEvent(ruffLog, "textDocument/didOpen", "/sub-b/other.py") {
			t.Fatalf("Ruff unexpectedly opened unmarked sub-b/other.py: %+v", readEvents(ruffLog))
		}

		app.Post(func() { w.openFile(w.project.Get().root, "sub-a/app.py", false) })
		app.WaitUntil(5*time.Second, func() bool {
			return hasEvent(ruffLog, "textDocument/didOpen", "/sub-a/app.py")
		})
		time.Sleep(150 * time.Millisecond)
		if hasEvent(ruffLog, "textDocument/didOpen", "/sub-b/other.py") {
			t.Fatalf("opening sub-a/app.py leaked didOpen for already-open sibling sub-b/other.py to Ruff: %+v", readEvents(ruffLog))
		}
	})
}
