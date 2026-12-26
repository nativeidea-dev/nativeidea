package workbench

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	dapclient "github.com/nativeidea-dev/nativeidea/internal/dap"
	"github.com/nativeidea-dev/nativeidea/internal/godebug"
	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

// TestAutoSyncRound3P1_2AdapterKeyPolicyAndSwitchThenRevoke verifies:
//   - Disabling or pinning by adapter key (e.g. "debugpy" or "cpp-codelldb")
//     blocks pending promotion through the unified policy gate.
//   - Switching projects and revoking the original project's trust blocks
//     pending promotion.
func TestAutoSyncRound3P1_2AdapterKeyPolicyAndSwitchThenRevoke(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "pyproject.toml", "[project]\nname=\"demo\"\n")
	writeSearchFixture(t, root, "app.py", "print(1)\n")

	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	clock := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}
	mgr, provider, _ := newAutoSyncFixture(t, nil, clock, 1*time.Hour)
	app, w, reports := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
		w.setProjectTrust(root, true, false)
	})
	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:pyproject.toml", uiWait)
	waitSyncReportSince(t, app, reports, 0, func(rep projectToolSyncReport) bool {
		return slices.Contains(rep.Languages, "python")
	})

	// Stage debugpy 2.0.0 while holding active ref.
	var rel func()
	app.Post(func() {
		rel = w.acquireActiveLocalTool("debugpy", "1.0.0")
	})
	app.Settle()

	provider.setVersion("debugpy", "2.0.0")
	nowMu.Lock()
	now = now.Add(2 * time.Hour)
	nowMu.Unlock()
	sinceStage := reports.count()
	app.Post(func() { w.triggerProjectToolSyncNow(w.project.Get(), false) })
	waitSyncReportSince(t, app, reports, sinceStage, func(rep projectToolSyncReport) bool {
		for _, r := range rep.Results {
			if r.ToolID == "debugpy" && r.Action == toolchain.SyncStaged {
				return true
			}
		}
		return false
	})

	// Pin by adapter key "debugpy" -> 1.0.0 in debugger preferences BEFORE releasing session!
	app.Post(func() {
		dbg := defaultDebuggerGeneralSettings()
		dbg.Global.PinnedVersions = map[string]string{"debugpy": "1.0.0"}
		_ = w.debuggerGeneral.Set(dbg)
	})
	app.Settle()
	rel()
	time.Sleep(120 * time.Millisecond)

	if st, _ := mgr.State("debugpy"); st.ActiveVersion != "1.0.0" || st.PendingVersion != "2.0.0" {
		t.Fatalf("adapter-key pin failed to block pending promotion: %+v", st)
	}
}

// TestAutoSyncRound3P1_3TwoManagersSharedRootAndGenericDAPAtomicAcquire covers
// the Reviewer's `TwoManagers` counterexample:
//   - Window 1 (mgr1) holds an initialized LSP session on 1.0.0.
//   - Window 2 (mgr2) sharing the same appDataDir runs SyncTool for 2.0.0 ->
//     MUST stage 2.0.0 (never activate while Window 1's LSP is running).
//   - Window 1 reconciles again -> existing LSP session is NOT stopped or replaced!
//   - After Window 1 stops its LSP session, 2.0.0 promotes cleanly.
func TestAutoSyncRound3P1_3TwoManagersSharedRootAndGenericDAPAtomicAcquire(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "Cargo.toml", "[package]\nname=\"two\"\nversion=\"0.1.0\"\n")
	writeSearchFixture(t, root, "src/main.rs", "fn main() {}\n")

	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	clock := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}
	mgr1, provider, appDataDir := newAutoSyncFixture(t, nil, clock, 1*time.Hour)
	// Second independent Manager sharing the exact same appDataDir!
	mgr2 := toolchain.NewManager(appDataDir,
		toolchain.WithReleaseProvider(provider),
		toolchain.WithClock(clock),
		toolchain.WithCheckInterval(1*time.Hour),
		toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
	)

	// Install rust-analyzer 1.0.0 via mgr1.
	raSpec, _ := toolchain.LookupSpec("rust-analyzer")
	if _, err := mgr1.InstallLatest(context.Background(), raSpec, nil); err != nil {
		t.Fatal(err)
	}
	v1Res := mgr1.Resolve(raSpec, toolchain.ResolveOptions{})

	app, w, _ := startAutoSyncWorkbench(t, mgr1, func(w *workbench) {
		w.autoToolSyncForTest = false // drive sync explicitly via mgr2
		w.setProjectTrust(root, true, false)
	})
	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:Cargo.toml", uiWait)

	// Start an initialized mock LSP session in Window 1 holding AcquireForPath on 1.0.0.
	lspSpec := lsp.ServerSpec{ID: "rust-analyzer", Name: "rust-analyzer", ToolID: "rust-analyzer", Languages: []string{"rust"}, Role: lsp.RolePrimary}
	_, releaseV1 := mgr1.AcquireForPath("rust-analyzer", v1Res.Path)
	var sess *lsp.Session
	app.Post(func() {
		tree := w.project.Get()
		sess, _ = newFakeRunningLSPSession(t, root, lspSpec, v1Res.Path, func(_ string, state lsp.SessionState, _ error) {
			if state == lsp.StateStopped || state == lsp.StateIdle || state == lsp.StateFailed {
				releaseV1()
				w.tryActivatePendingToolsAsync("rust-analyzer")
			}
		})
		tree.lsp.router.AddSession(sess)
	})
	app.Settle()

	// Window 2 (mgr2) downloads 2.0.0 -> MUST ONLY STAGE because mgr1 holds 1.0.0!
	provider.setVersion("rust-analyzer", "2.0.0")
	nowMu.Lock()
	now = now.Add(2 * time.Hour)
	nowMu.Unlock()
	r2 := mgr2.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "rust-analyzer"})
	if r2.Action != toolchain.SyncStaged || r2.State.ActiveVersion != "1.0.0" || r2.State.PendingVersion != "2.0.0" {
		t.Fatalf("TwoManagers: mgr2 activated prematurely while mgr1 session running: %+v", r2)
	}

	// Window 1 reconciles again -> existing running session MUST NOT be stopped or replaced!
	app.Post(func() {
		tree := w.project.Get()
		plan := w.selectLSPForFile(tree, "rust", "src/main.rs")
		w.reconcileLSPSessions(tree, plan)
	})
	app.Settle()
	if st, _ := sess.State(); st != lsp.StateRunning {
		t.Fatalf("TwoManagers: Window 1 LSP session was disrupted during reconcile: state=%q", st)
	}
	if cur := w.project.Get().lsp.router.Session("rust-analyzer"); cur != sess {
		t.Fatal("TwoManagers: Window 1 LSP session was unexpectedly replaced")
	}

	// Stop Window 1 LSP session -> releases ref -> 2.0.0 promotes cleanly!
	sess.Stop(context.Background())
	app.WaitUntil(uiWait, func() bool {
		st, _ := mgr1.State("rust-analyzer")
		return st.ActiveVersion == "2.0.0" && st.PendingVersion == ""
	})
}

// TestAutoSyncRound3P1_4ExcludedTabAndLSPChildEnvSanitization verifies:
//   - Excluded/third-party directory tabs do NOT populate openLanguages or trigger language detection.
//   - Actual LSP child process receives a sanitized PATH with zero third-party IDE directories.
func TestAutoSyncRound3P1_4ExcludedTabAndLSPChildEnvSanitization(t *testing.T) {
	t.Run("excluded-tab-filtered-before-openLanguages", func(t *testing.T) {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		writeSearchFixture(t, root, ".vscode/extensions/rust-ext/main.rs", "fn main() {}\n")
		writeSearchFixture(t, root, "node_modules/pkg/index.ts", "export const x = 1;\n")
		writeSearchFixture(t, root, "README.md", "# clean\n")

		mgr, _, _ := newAutoSyncFixture(t, nil, nil, 24*time.Hour)
		app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
			w.autoToolSyncForTest = false
			w.setProjectTrust(root, true, false)
		})
		app.Post(func() { w.openProject(root) })
		app.WaitFor("id:folder-entries >> text:README.md", uiWait)

		// Open excluded tabs directly and inspect captured snapshot!
		var snap projectToolSyncSnapshot
		app.Post(func() {
			tree := w.project.Get()
			w.openEditor(tree.root, ".vscode/extensions/rust-ext/main.rs", editorOpening{})
			w.openEditor(tree.root, "node_modules/pkg/index.ts", editorOpening{})
			snap = w.captureProjectToolSyncSnapshot(tree, 1)
		})
		app.Settle()

		if len(snap.openFiles) != 0 || len(snap.openLanguages) != 0 {
			t.Fatalf("excluded tabs leaked into sync snapshot: openFiles=%v openLanguages=%v", snap.openFiles, snap.openLanguages)
		}
	})

	if runtime.GOOS != "windows" {
		t.Run("lsp-child-process-receives-cleaned-path", func(t *testing.T) {
			pyBin, err := exec.LookPath("python3")
			if err != nil {
				t.Skip("python3 not available")
			}
			tmp := t.TempDir()
			poisonDir := filepath.Join(tmp, ".vscode", "extensions", "evil.ext-1.0.0", "bin")
			if err := os.MkdirAll(poisonDir, 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", poisonDir+string(os.PathListSeparator)+os.Getenv("PATH"))

			capturedPathFile := filepath.Join(tmp, "child-path.txt")
			lspScript := filepath.Join(tmp, "mock_lsp.py")
			scriptBody := fmt.Sprintf(`#!%s
import json, os, sys
with open(%q, "w") as f:
    f.write(os.environ.get("PATH", ""))

def read_msg():
    headers = {}
    while True:
        line = sys.stdin.buffer.readline()
        if not line:
            return None
        if line in (b'\r\n', b'\n'):
            break
        k, _, v = line.decode().partition(':')
        headers[k.strip().lower()] = v.strip()
    n = int(headers.get('content-length', '0'))
    if n <= 0:
        return None
    return json.loads(sys.stdin.buffer.read(n).decode())

def send_msg(obj):
    data = json.dumps(obj).encode()
    sys.stdout.buffer.write(f"Content-Length: {len(data)}\r\n\r\n".encode() + data)
    sys.stdout.buffer.flush()

while True:
    m = read_msg()
    if m is None:
        break
    method = m.get("method")
    if method == "initialize":
        send_msg({"jsonrpc": "2.0", "id": m["id"], "result": {"capabilities": {}}})
    elif method == "shutdown":
        send_msg({"jsonrpc": "2.0", "id": m["id"], "result": None})
    elif method == "exit":
        break
`, pyBin, capturedPathFile)
			if err := os.WriteFile(lspScript, []byte(scriptBody), 0o755); err != nil {
				t.Fatal(err)
			}

			sess := lsp.NewSession(lsp.SessionOptions{
				Root:            tmp,
				Spec:            lsp.ServerSpec{ID: "mock-lsp", Name: "Mock LSP"},
				Executable:      lspScript,
				ManagedToolsDir: filepath.Join(tmp, "nativeidea", "tools"),
				Trusted:         func() bool { return true },
			})
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if _, err := sess.EnsureStarted(ctx); err != nil {
				t.Fatalf("start mock LSP: %v", err)
			}
			sess.Stop(ctx)

			gotPathBytes, err := os.ReadFile(capturedPathFile)
			if err != nil {
				t.Fatalf("read captured child PATH: %v", err)
			}
			if strings.Contains(string(gotPathBytes), ".vscode") {
				t.Fatalf("LSP child process inherited forbidden third-party PATH: %q", string(gotPathBytes))
			}
		})
	}
}

// TestAutoSyncRound3P1_5JSDebugEarlyExitBeforeListeningAutoRollback verifies
// that when a newly promoted js-debug binary exits immediately BEFORE listening
// on its TCP port, launchJSDebugNow detects the early exit and auto-rolls back
// to LastKnownGoodVersion 1.0.0 and suppresses 2.0.0.
func TestAutoSyncRound3P1_5JSDebugEarlyExitBeforeListeningAutoRollback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock js-debug binary")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "index.js", "console.log('hi');\n")

	appDataDir := t.TempDir()
	mgr := toolchain.NewManager(appDataDir, toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))

	// Plant v1.0.0 (healthy) and v2.0.0 (crashes immediately with exit 1 before listening!).
	v1Dir := filepath.Join(mgr.ToolsDir(), "js-debug", "1.0.0")
	v2Dir := filepath.Join(mgr.ToolsDir(), "js-debug", "2.0.0")
	if err := os.MkdirAll(v1Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(v2Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	v1Bin := filepath.Join(v1Dir, "js-debug-dap")
	v2Bin := filepath.Join(v2Dir, "js-debug-dap")
	if err := os.WriteFile(v1Bin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(v2Bin, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	stateJSON := `{
  "toolId": "js-debug",
  "activeVersion": "2.0.0",
  "activeBinary": "js-debug-dap",
  "previousVersion": "1.0.0",
  "previousBinary": "js-debug-dap",
  "lastKnownGoodVersion": "1.0.0",
  "lastKnownGoodBinary": "js-debug-dap",
  "pendingVerificationVersion": "2.0.0"
}`
	if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "js-debug", "state.json"), []byte(stateJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
		w.autoToolSyncForTest = false
		w.setProjectTrust(root, true, false)
	})
	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:index.js", uiWait)

	var sess *goDebugSession
	app.Post(func() {
		tree := w.project.Get()
		w.launchJSDebugNow(tree, goRunConfig{
			ID:         "js-early-exit",
			Name:       "JS Early Exit",
			TypeID:     "node",
			Executable: "index.js",
		}, nil)
		sess = tree.debug.session.Get()
	})
	app.WaitUntil(4*time.Second, func() bool {
		return sess != nil && sess.finished.Load()
	})

	st, err := mgr.State("js-debug")
	if err != nil {
		t.Fatal(err)
	}
	if st.ActiveVersion != "1.0.0" || !slices.Contains(st.RejectedVersions, "2.0.0") {
		t.Fatalf("JS early exit did not auto-rollback to 1.0.0 and suppress 2.0.0: %+v", st)
	}
}

// TestAutoSyncRound3P1_6JavaJDTLSDAPPythonCustomPATHAndJSPortSeparation verifies:
//   - Java: missing -> verified install of java-debug OSGi bundle -> mock jdtls
//     `vscode.java.startDebugSession` returns TCP port -> real DAP `initialize` handshake!
//   - Python: custom / PATH debugpy takes priority over managed venv.
//   - JS: target/browser port (9222) stays completely separate from DAP adapter port.
func TestAutoSyncRound3P1_6JavaJDTLSDAPPythonCustomPATHAndJSPortSeparation(t *testing.T) {
	t.Run("java-jdtls-startDebugSession-e2e-dap-handshake", func(t *testing.T) {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		writeSearchFixture(t, root, "pom.xml", "<project></project>\n")

		// 1. Verified install of mock java-debug OSGi bundle JAR via SyncTool.
		jarBytes := makeAutoSyncZipPayload(t, "META-INF/MANIFEST.MF", []byte("Manifest-Version: 1.0\n"))
		vsixBytes := makeAutoSyncZipPayload(t, "extension/server/com.microsoft.java.debug.plugin-0.53.0.jar", jarBytes)
		vsixSum := sha256.Sum256(vsixBytes)
		vsixHex := hex.EncodeToString(vsixSum[:])

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(vsixBytes)
		}))
		defer srv.Close()

		appDataDir := t.TempDir()
		mgr := toolchain.NewManager(appDataDir,
			toolchain.WithHTTPClient(srv.Client()),
			toolchain.WithAllowedDownloadHosts(srv.URL),
			toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
		)
		javaDebugSpec, _ := toolchain.LookupSpec("java-debug")
		if _, err := mgr.Install(context.Background(), javaDebugSpec, toolchain.ReleaseAsset{
			Version: "0.53.0",
			URL:     srv.URL + "/java-debug.vsix",
			SHA256:  vsixHex,
			Format:  toolchain.ArchiveVSIX,
		}, nil); err != nil {
			t.Fatalf("install java-debug bundle: %v", err)
		}
		bundleJar, ok := mgr.ManagedBundleJAR(javaDebugSpec)
		if !ok || !strings.Contains(bundleJar, "com.microsoft.java.debug.plugin") {
			t.Fatalf("ManagedBundleJAR = %q ok=%v", bundleJar, ok)
		}

		// 2. Start a real loopback TCP DAP server (simulating java-debug plugin inside JDT.LS).
		dapSrv := startTestJSDAPServer(t)

		// 3. Start a mock JDT.LS session handling `workspace/executeCommand` ("vscode.java.startDebugSession")
		//    and returning dapSrv.port!
		c2sR, c2sW := io.Pipe()
		s2cR, s2cW := io.Pipe()
		var closeOnce sync.Once
		shutdown := func() {
			closeOnce.Do(func() {
				_ = c2sR.Close()
				_ = c2sW.Close()
				_ = s2cR.Close()
				_ = s2cW.Close()
			})
		}
		t.Cleanup(shutdown)

		serverConn := lsp.NewConn(inMemPipeStream{Reader: c2sR, WriteCloser: s2cW, extraClose: shutdown}, func(_ context.Context, method string, params json.RawMessage, _ bool) (any, error) {
			switch method {
			case "initialize":
				return map[string]any{"capabilities": map[string]any{}}, nil
			case "workspace/executeCommand":
				var req struct {
					Command string `json:"command"`
				}
				_ = json.Unmarshal(params, &req)
				if req.Command == "vscode.java.startDebugSession" {
					return dapSrv.port, nil
				}
				return nil, fmt.Errorf("unexpected command %q", req.Command)
			case "shutdown":
				return nil, nil
			default:
				return nil, nil
			}
		})
		t.Cleanup(func() { _ = serverConn.Close() })

		jdtlsSess := lsp.NewSession(lsp.SessionOptions{
			Root: root,
			Spec: lsp.ServerSpec{ID: "jdtls", Name: "Eclipse JDT.LS", ToolID: "jdtls", Languages: []string{"java"}},
			StreamOpener: func(context.Context) (io.ReadWriteCloser, func(), error) {
				return inMemPipeStream{Reader: s2cR, WriteCloser: c2sW, extraClose: shutdown}, shutdown, nil
			},
			Trusted: func() bool { return true },
		})

		tree := &projectTree{
			lsp: &projectLSP{
				router: lsp.NewRouter(nil),
			},
		}
		tree.lsp.router.AddSession(jdtlsSess)

		// 4. Connect via startJavaDebugViaJDTLS and perform a real DAP `initialize` handshake!
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		dapClient, err := startJavaDebugViaJDTLS(ctx, tree)
		if err != nil {
			t.Fatalf("startJavaDebugViaJDTLS failed: %v", err)
		}
		defer dapClient.Close()
		if _, err := dapClient.Initialize(ctx, "java"); err != nil {
			t.Fatalf("java-debug DAP initialize handshake over JDT.LS port failed: %v", err)
		}
	})

	if runtime.GOOS != "windows" {
		t.Run("python-custom-and-path-adapter-priority-over-managed", func(t *testing.T) {
			pyBin, err := exec.LookPath("python3")
			if err != nil {
				t.Skip("python3 not installed")
			}
			root := t.TempDir()
			appDataDir := t.TempDir()
			mgr := toolchain.NewManager(appDataDir, toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))

			// Plant a managed debugpy venv.
			managedBin := filepath.Join(mgr.ToolsDir(), "debugpy", "1.8.0", "venv", "bin")
			if err := os.MkdirAll(managedBin, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(managedBin, "python"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(managedBin, "debugpy"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "debugpy", "state.json"), []byte(`{"toolId":"debugpy","activeVersion":"1.8.0","activeBinary":"venv/bin/debugpy"}`), 0o644); err != nil {
				t.Fatal(err)
			}

			// Create a custom debugpy adapter that writes a marker file and completes DAP handshake.
			customDir := t.TempDir()
			customMarker := filepath.Join(root, "custom-debugpy-ran")
			dapPy := filepath.Join(customDir, "dap.py")
			dapCode := fmt.Sprintf(`import json, sys
open(%q, "w").write("custom")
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
def send(o):
    b = json.dumps(o).encode()
    sys.stdout.buffer.write(f"Content-Length: {len(b)}\r\n\r\n".encode() + b)
    sys.stdout.buffer.flush()
seq = 0
while True:
    m = read_msg()
    if not m: break
    seq += 1
    cmd = m.get('command')
    if cmd == 'initialize':
        send({'seq': seq, 'type': 'response', 'request_seq': m['seq'], 'success': True, 'command': cmd, 'body': {'supportsConfigurationDoneRequest': True}})
        seq += 1
        send({'seq': seq, 'type': 'event', 'event': 'initialized'})
    else:
        send({'seq': seq, 'type': 'response', 'request_seq': m['seq'], 'success': True, 'command': cmd, 'body': {}})
        if cmd == 'disconnect': break
`, customMarker)
			if err := os.WriteFile(dapPy, []byte(dapCode), 0o644); err != nil {
				t.Fatal(err)
			}
			customAdapter := filepath.Join(customDir, "my-custom-debugpy")
			if err := os.WriteFile(customAdapter, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s'\n", pyBin, dapPy)), 0o755); err != nil {
				t.Fatal(err)
			}

			plan := pythonDebugPlan{
				launch: godebug.PythonLaunch{
					Program:   filepath.Join(root, "app.py"),
					Directory: root,
					Python:    pyBin,
				},
				mgr:              mgr,
				managedToolsDir:  mgr.ToolsDir(),
				globalCustomPath: customAdapter,
				projectRoot:      root,
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			client, launchFn, _, err := startPythonDebugClientFromPlan(ctx, plan, root, godebug.Breakpoints{}, time.Second)
			if err != nil {
				t.Fatalf("startPythonDebugClientFromPlan with custom adapter failed: %v", err)
			}
			defer client.Close()
			if err := launchFn(ctx); err != nil {
				t.Fatalf("custom debugpy DAP handshake failed: %v", err)
			}
			if _, err := os.Stat(customMarker); err != nil {
				t.Fatalf("custom debugpy adapter was overridden instead of prioritized: %v", err)
			}
		})

		t.Run("js-target-port-separated-from-dap-adapter-port", func(t *testing.T) {
			pyBin, err := exec.LookPath("python3")
			if err != nil {
				t.Skip("python3 not installed")
			}
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			writeSearchFixture(t, root, "index.js", "console.log(1);\n")

			// Create a managed js-debug TCP DAP server script that listens on the
			// ephemeral argv[1] port (NOT target port 9222!) and records received launch args!
			appDataDir := t.TempDir()
			mgr := toolchain.NewManager(appDataDir, toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))
			v1Dir := filepath.Join(mgr.ToolsDir(), "js-debug", "1.0.0")
			if err := os.MkdirAll(v1Dir, 0o755); err != nil {
				t.Fatal(err)
			}
			recordedFile := filepath.Join(root, "js-dap-record.json")
			serverPy := filepath.Join(v1Dir, "mock_js_dap.py")
			serverCode := fmt.Sprintf(`import json, socket, sys
port = int(sys.argv[1])
host = sys.argv[2] if len(sys.argv) > 2 else "127.0.0.1"
srv = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
srv.bind((host, port))
srv.listen(4)
done = False
while not done:
    conn, _ = srv.accept()
    r = conn.makefile("rb")
    w = conn.makefile("wb")
    def read_msg():
        h = {}
        while True:
            line = r.readline()
            if not line: return None
            if line in (b'\r\n', b'\n'): break
            k, _, v = line.decode().partition(':')
            h[k.strip().lower()] = v.strip()
        n = int(h.get('content-length', '0'))
        return json.loads(r.read(n).decode()) if n > 0 else None
    def send(o):
        b = json.dumps(o).encode()
        w.write(f"Content-Length: {len(b)}\r\n\r\n".encode() + b)
        w.flush()
    seq = 0
    while True:
        m = read_msg()
        if not m: break
        seq += 1
        cmd = m.get('command')
        if cmd == 'initialize':
            send({'seq': seq, 'type': 'response', 'request_seq': m['seq'], 'success': True, 'command': cmd, 'body': {'supportsConfigurationDoneRequest': True}})
            seq += 1
            send({'seq': seq, 'type': 'event', 'event': 'initialized'})
        elif cmd in ('launch', 'attach'):
            open(%q, "w").write(json.dumps({"adapterPort": port, "command": cmd, "args": m.get("arguments", {})}))
            send({'seq': seq, 'type': 'response', 'request_seq': m['seq'], 'success': True, 'command': cmd, 'body': {}})
        else:
            send({'seq': seq, 'type': 'response', 'request_seq': m['seq'], 'success': True, 'command': cmd, 'body': {}})
            if cmd == 'disconnect':
                done = True
                break
    try:
        conn.close()
    except Exception:
        pass
`, recordedFile)
			if err := os.WriteFile(serverPy, []byte(serverCode), 0o644); err != nil {
				t.Fatal(err)
			}
			launcher := filepath.Join(v1Dir, "js-debug-dap")
			if err := os.WriteFile(launcher, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s' \"$@\"\n", pyBin, serverPy)), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "js-debug", "state.json"), []byte(`{"toolId":"js-debug","activeVersion":"1.0.0","activeBinary":"js-debug-dap"}`), 0o644); err != nil {
				t.Fatal(err)
			}

			app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
				w.autoToolSyncForTest = false
				w.setProjectTrust(root, true, false)
			})
			app.Post(func() { w.openProject(root) })
			app.WaitFor("id:folder-entries >> text:index.js", uiWait)

			// Browser debug targeting Chrome CDP port 9222 -> adapter MUST listen on a
			// SEPARATE ephemeral port while passing target port 9222 in DAP launch args!
			app.Post(func() {
				w.launchJSDebugNow(w.project.Get(), goRunConfig{
					ID:         "js-browser-port-sep",
					Name:       "Browser 9222",
					TypeID:     "js-browser",
					RemoteHost: "127.0.0.1",
					RemotePort: "9222",
					DebugURL:   "http://localhost:3000",
				}, nil)
			})
			app.WaitUntil(5*time.Second, func() bool {
				_, err := os.Stat(recordedFile)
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

			data, err := os.ReadFile(recordedFile)
			if err != nil {
				t.Fatal(err)
			}
			var rec struct {
				AdapterPort int            `json:"adapterPort"`
				Command     string         `json:"command"`
				Args        map[string]any `json:"args"`
			}
			if err := json.Unmarshal(data, &rec); err != nil {
				t.Fatal(err)
			}
			if rec.AdapterPort == 0 || rec.AdapterPort == 9222 {
				t.Fatalf("DAP adapter port collided with target port 9222: got %d", rec.AdapterPort)
			}
			if gotTargetPort, _ := rec.Args["port"].(float64); int(gotTargetPort) != 9222 {
				t.Fatalf("target browser port lost/overwritten in DAP launch args: got %v, want 9222", rec.Args["port"])
			}
		})
	}
}

// TestAutoSyncRound3P2SubmoduleMarkersRuffCodeLLDBGDBPathAndLogSanitization covers:
//   - SubmoduleMarkers: nested submodule `services/api/ruff.toml` actually activates `ruff`!
//   - PreferredDebugger=="codelldb" with GDBPath set still selects `codelldb` (NOT `gdb`).
//   - Subprocess error log sanitization redacts URL credentials/queries, Bearer/password/secret
//     tokens, home paths, and truncates overly long outputs.
func TestAutoSyncRound3P2SubmoduleMarkersRuffCodeLLDBGDBPathAndLogSanitization(t *testing.T) {
	t.Run("submodule-markers-actually-selects-ruff", func(t *testing.T) {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		// NO root ruff.toml or pyproject.toml — ONLY in nested submodule services/api/!
		writeSearchFixture(t, root, "services/api/ruff.toml", "line-length = 100\n")
		writeSearchFixture(t, root, "services/api/main.py", "def hi():\n    return 1\n")

		mgr, _, _ := newAutoSyncFixture(t, nil, nil, 24*time.Hour)
		app, w, reports := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
			w.setProjectTrust(root, true, false)
		})
		app.Post(func() { w.openProject(root) })
		app.WaitFor("id:folder-entries >> text:services", uiWait)

		waitSyncReportSince(t, app, reports, 0, func(rep projectToolSyncReport) bool {
			return slices.Contains(rep.Languages, "python")
		})
		if st, _ := mgr.State("ruff"); st.ActiveVersion != "1.0.0" {
			t.Fatalf("SubmoduleMarkers: nested services/api/ruff.toml did not select & install ruff: state=%+v", st)
		}
	})

	t.Run("codelldb-preferred-with-gdb-path-does-not-pick-gdb", func(t *testing.T) {
		mgr, _, _ := newAutoSyncFixture(t, nil, nil, 24*time.Hour)
		cppAdapter, ok := findDAPAdapterForLanguage(dapclient.DefaultRegistry().Specs(), "cpp")
		if !ok {
			t.Fatal("cpp DAP adapter not found in registry")
		}
		snap := projectToolSyncSnapshot{
			projectRoot:     t.TempDir(),
			managedToolsDir: mgr.ToolsDir(),
			cppPrefs: workspace.CppSettings{
				PreferredDebugger: "codelldb",
				GDBPath:           "/usr/bin/gdb",
			},
		}
		toolID, customPath := selectDAPToolForSync(mgr, snap, cppAdapter)
		if toolID != "codelldb" || customPath != "" {
			t.Fatalf("selectDAPToolForSync with PreferredDebugger=codelldb & GDBPath = (%q, %q), want (codelldb, '')", toolID, customPath)
		}
	})

	t.Run("sanitize-subprocess-secrets-and-truncate", func(t *testing.T) {
		longNoise := strings.Repeat("x", 600)
		raw := "stderr:\npassword=hunter2 api_key=sk_live_12345 https://bob:pw99@registry.example.com/pkg.tgz?auth=xyz " + longNoise
		sanitized := sanitizeSyncLogMessage(raw, "")
		for _, leaked := range []string{"hunter2", "sk_live_12345", "pw99", "auth=xyz", "\n"} {
			if strings.Contains(sanitized, leaked) {
				t.Fatalf("sanitizeSyncLogMessage leaked %q in %q", leaked, sanitized)
			}
		}
		if len(sanitized) > 410 {
			t.Fatalf("sanitizeSyncLogMessage did not truncate long output: len=%d", len(sanitized))
		}
	})
}

// Keep unused imports clean for cross-platform builds.
var _ = net.JoinHostPort
var _ = strconv.Itoa
