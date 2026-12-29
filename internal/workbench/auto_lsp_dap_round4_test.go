package workbench

import (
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
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/godebug"
	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

type round4StaticProvider struct {
	info toolchain.ReleaseInfo
}

func (p *round4StaticProvider) LatestRelease(_ context.Context, _ toolchain.ToolSpec) (toolchain.ReleaseInfo, error) {
	return p.info, nil
}

func makeRound4ValidExecPayload(ver string) []byte {
	if runtime.GOOS == "windows" {
		return []byte("@echo off\r\necho " + ver + "\r\n")
	}
	return []byte("#!/bin/sh\necho " + ver + "\n")
}

func setRound4MockRelease(p *autoSyncMockProvider, toolID, version string, body []byte) {
	sum := sha256.Sum256(body)
	p.setFailure(toolID, autoSyncMockRelease{
		version: version,
		body:    body,
		sha256:  hex.EncodeToString(sum[:]),
		format:  toolchain.ArchiveRaw,
	})
}

// TestAutoSyncRound4P1_1PendingPolicyActiveProjectDemands verifies the two
// Reviewer PendingPolicy counterexamples plus the positive control:
//  1. Rust-only project disables rust-codelldb (leaving cpp-codelldb enabled) ->
//     releasing session MUST NOT promote codelldb v1 -> v2.
//  2. Switching to an unrelated trusted project B (Go-only) and revoking project A's
//     trust before releasing session MUST NOT promote codelldb v1 -> v2.
//  3. Positive control: switching to a trusted C++ project C with codelldb enabled
//     and releasing session DOES promote codelldb v1 -> v2.
func TestAutoSyncRound4P1_1PendingPolicyActiveProjectDemands(t *testing.T) {
	now := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	mgr, provider, _ := newAutoSyncFixture(t, nil, func() time.Time { return now }, 1*time.Hour)

	// Install codelldb v1.0.0 and confirm healthy, then stage v2.0.0 while active.
	setRound4MockRelease(provider, "codelldb", "1.0.0", makeRound4ValidExecPayload("1.0.0"))
	if r := mgr.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "codelldb"}); r.Action != toolchain.SyncInstalled {
		t.Fatalf("install codelldb v1 = %+v", r)
	}
	mgr.ConfirmVersionHealthy("codelldb", "1.0.0")

	setRound4MockRelease(provider, "codelldb", "2.0.0", makeRound4ValidExecPayload("2.0.0"))
	now = now.Add(2 * time.Hour)
	relHold := mgr.AcquireVersion("codelldb", "1.0.0")
	if r := mgr.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "codelldb"}); r.Action != toolchain.SyncStaged || r.State.PendingVersion != "2.0.0" {
		relHold()
		t.Fatalf("stage codelldb v2 = %+v", r)
	}

	rootRust, _ := filepath.EvalSymlinks(t.TempDir())
	writeSearchFixture(t, rootRust, "Cargo.toml", "[package]\nname = \"demo\"\nversion = \"0.1.0\"\n")
	writeSearchFixture(t, rootRust, "src/main.rs", "fn main() {}\n")

	rootGo, _ := filepath.EvalSymlinks(t.TempDir())
	writeSearchFixture(t, rootGo, "go.mod", "module example.com/unrelated\n\ngo 1.24\n")
	writeSearchFixture(t, rootGo, "main.go", "package main\nfunc main() {}\n")

	rootCpp, _ := filepath.EvalSymlinks(t.TempDir())
	writeSearchFixture(t, rootCpp, "CMakeLists.txt", "cmake_minimum_required(VERSION 3.20)\nproject(cppdemo)\n")
	writeSearchFixture(t, rootCpp, "main.cpp", "int main() { return 0; }\n")

	app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
		w.autoToolSyncForTest = false
		w.setProjectTrust(rootRust, true, false)
		w.setProjectTrust(rootGo, true, false)
		w.setProjectTrust(rootCpp, true, false)
	})

	// 1. Rust-only project disables rust-codelldb -> releasing session MUST NOT promote v2!
	app.Post(func() { w.openProject(rootRust) })
	app.WaitFor("id:folder-entries >> text:Cargo.toml", uiWait)
	app.Post(func() {
		_ = w.debuggerGeneral.Update(func(s debuggerGeneralSettings) debuggerGeneralSettings {
			next := cloneDebuggerGeneralSettings(s)
			if next.Global.Disabled == nil {
				next.Global.Disabled = make(map[string]bool)
			}
			next.Global.Disabled["rust-codelldb"] = true
			return next
		})
		w.updateLiveToolPolicy(w.project.Get(), true)
	})
	app.Settle()

	relHold()
	if promoted := w.tryActivatePendingToolInBackground("codelldb"); promoted {
		t.Fatal("codelldb promoted to v2 despite rust-codelldb being disabled on a Rust-only project")
	}
	if st, _ := mgr.State("codelldb"); st.ActiveVersion != "1.0.0" || st.PendingVersion != "2.0.0" {
		t.Fatalf("case 1 state = %+v, want active=1.0.0 pending=2.0.0", st)
	}

	// Re-enable rust-codelldb, hold session, then switch to unrelated trusted Go project B
	// and revoke Rust project A's trust -> releasing session MUST NOT promote v2!
	relHold2 := mgr.AcquireVersion("codelldb", "1.0.0")
	app.Post(func() {
		_ = w.debuggerGeneral.Update(func(s debuggerGeneralSettings) debuggerGeneralSettings {
			next := cloneDebuggerGeneralSettings(s)
			delete(next.Global.Disabled, "rust-codelldb")
			return next
		})
		w.loadProject(rootGo, false, nil, false)
	})
	app.WaitUntil(5*time.Second, func() bool {
		return w.project.Get() != nil && w.project.Get().root != nil && w.project.Get().root.Path == rootGo
	})
	app.Post(func() {
		w.setProjectTrust(rootRust, false, false)
		w.updateLiveToolPolicy(w.project.Get(), true)
	})
	app.Settle()

	relHold2()
	if promoted := w.tryActivatePendingToolInBackground("codelldb"); promoted {
		t.Fatal("codelldb promoted to v2 on unrelated Go-only project after revoking Rust project trust")
	}
	if st, _ := mgr.State("codelldb"); st.ActiveVersion != "1.0.0" || st.PendingVersion != "2.0.0" {
		t.Fatalf("case 2 state = %+v, want active=1.0.0 pending=2.0.0", st)
	}

	// 3. Positive control: switch to trusted C++ project C with codelldb enabled -> promotes v2!
	app.Post(func() {
		w.loadProject(rootCpp, false, nil, false)
	})
	app.WaitUntil(5*time.Second, func() bool {
		return w.project.Get() != nil && w.project.Get().root != nil && w.project.Get().root.Path == rootCpp
	})
	app.Post(func() {
		w.updateLiveToolPolicy(w.project.Get(), true)
	})
	app.Settle()

	if promoted := w.tryActivatePendingToolInBackground("codelldb"); !promoted {
		t.Fatal("expected codelldb v2 promotion on trusted C++ project demanding cpp-codelldb")
	}
	if st, _ := mgr.State("codelldb"); st.ActiveVersion != "2.0.0" || st.PendingVersion != "" {
		t.Fatalf("case 3 state = %+v, want active=2.0.0 pending=\"\"", st)
	}
}

// writeMockJDTLSWithDAPServer writes a Python mock JDT.LS LSP server that
// checks initializationOptions.bundles for java-debug, responds to
// `workspace/executeCommand` (`vscode.java.startDebugSession`) with an ephemeral
// TCP DAP port, and handles a real DAP `initialize` + `attach`/`launch` handshake.
func writeMockJDTLSWithDAPServer(t *testing.T, dir, pyBin, recordFile string) string {
	t.Helper()
	pyScript := filepath.Join(dir, "mock_jdtls_dap.py")
	code := fmt.Sprintf(`import json, socket, sys, threading

record_path = %q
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
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': None})
    elif method == 'exit':
        break
    elif 'id' in m:
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': None})
`, recordFile)
	if err := os.WriteFile(pyScript, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(dir, "jdtls")
	if err := os.WriteFile(launcher, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s' \"$@\"\n", pyBin, pyScript)), 0o755); err != nil {
		t.Fatal(err)
	}
	return launcher
}

// TestAutoSyncRound4P1_4JavaLaunchWithoutOpenFileAndLateBundleInstall verifies:
//  1. Launching `remote-jvm` Java debug in a trusted Maven project WITHOUT
//     opening any .java file first starts JDT.LS on-demand with the verified
//     java-debug bundle JAR and completes a real DAP initialize+attach handshake.
//  2. When JDT.LS was ALREADY started BEFORE java-debug was installed (so its
//     initial bundles list was empty), installing java-debug and launching Java
//     debug reloads JDT.LS with the new bundle JAR and completes the DAP handshake.
func TestAutoSyncRound4P1_4JavaLaunchWithoutOpenFileAndLateBundleInstall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock JDT.LS launcher")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}

	jarBytes := makeAutoSyncZipPayload(t, "META-INF/MANIFEST.MF", []byte("Manifest-Version: 1.0\n"))
	vsixBytes := makeAutoSyncZipPayload(t, "extension/server/com.microsoft.java.debug.plugin-0.53.0.jar", jarBytes)
	vsixSum := sha256.Sum256(vsixBytes)
	vsixHex := hex.EncodeToString(vsixSum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(vsixBytes)
	}))
	defer srv.Close()

	javaDebugProv := &round4StaticProvider{
		info: toolchain.ReleaseInfo{
			Version: "0.53.0",
			Asset: &toolchain.ReleaseAsset{
				Version: "0.53.0",
				URL:     srv.URL + "/java-debug.vsix",
				SHA256:  vsixHex,
				Format:  toolchain.ArchiveVSIX,
			},
		},
	}

	t.Run("no-java-file-opened-starts-jdtls-on-demand", func(t *testing.T) {
		root, _ := filepath.EvalSymlinks(t.TempDir())
		writeSearchFixture(t, root, "pom.xml", "<project></project>\n")
		recordFile := filepath.Join(root, "dap-handshake.json")

		appDataDir := t.TempDir()
		mgr := toolchain.NewManager(appDataDir,
			toolchain.WithHTTPClient(srv.Client()),
			toolchain.WithAllowedDownloadHosts(srv.URL),
			toolchain.WithReleaseProvider(javaDebugProv),
			toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
		)

		// Install mock jdtls into managed dir + verified java-debug via SyncTool.
		jdtlsDir := filepath.Join(mgr.ToolsDir(), "jdtls", "1.40.0")
		if err := os.MkdirAll(jdtlsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeMockJDTLSWithDAPServer(t, jdtlsDir, pyBin, recordFile)
		if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "jdtls", "state.json"), []byte(`{"toolId":"jdtls","activeVersion":"1.40.0","activeBinary":"jdtls"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if r := mgr.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug"}); r.Action != toolchain.SyncInstalled {
			t.Fatalf("install java-debug = %+v", r)
		}

		app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
			w.autoToolSyncForTest = false
			w.setProjectTrust(root, true, false)
		})
		app.Post(func() { w.openProject(root) })
		app.WaitFor("id:folder-entries >> text:pom.xml", uiWait)

		// Notice: NO .java file opened at all! Confirm jdtls session is initially nil.
		if hasSess := readOnUI(app, func() bool {
			return w.project.Get().lsp.router.Session("jdtls") != nil
		}); hasSess {
			t.Fatal("expected jdtls session to be nil before opening any .java file")
		}

		// Launch remote-jvm Java debug directly -> must start jdtls on-demand with bundle & handshake!
		app.Post(func() {
			w.launchUnifiedDAPNow(w.project.Get(), goRunConfig{
				ID:         "java-remote-no-file",
				Name:       "Remote JVM",
				TypeID:     "remote-jvm",
				RemoteHost: "127.0.0.1",
				RemotePort: "5005",
			}, nil)
		})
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
		if err != nil {
			t.Fatal(err)
		}
		var rec struct {
			Bundles []string `json:"bundles"`
			Command string   `json:"command"`
		}
		if err := json.Unmarshal(data, &rec); err != nil {
			t.Fatal(err)
		}
		if len(rec.Bundles) != 1 || !strings.Contains(rec.Bundles[0], "com.microsoft.java.debug.plugin") {
			t.Fatalf("jdtls started without java-debug bundle: %+v", rec)
		}
		if rec.Command != "attach" {
			t.Fatalf("unexpected DAP command = %q, want attach", rec.Command)
		}
	})

	t.Run("late-java-debug-install-reloads-existing-jdtls", func(t *testing.T) {
		root, _ := filepath.EvalSymlinks(t.TempDir())
		writeSearchFixture(t, root, "pom.xml", "<project></project>\n")
		writeSearchFixture(t, root, "Main.java", "class Main {}\n")
		recordFile := filepath.Join(root, "dap-late-bundle.json")

		appDataDir := t.TempDir()
		mgr := toolchain.NewManager(appDataDir,
			toolchain.WithHTTPClient(srv.Client()),
			toolchain.WithAllowedDownloadHosts(srv.URL),
			toolchain.WithReleaseProvider(javaDebugProv),
			toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
		)

		jdtlsDir := filepath.Join(mgr.ToolsDir(), "jdtls", "1.40.0")
		if err := os.MkdirAll(jdtlsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		jdtlsBin := writeMockJDTLSWithDAPServer(t, jdtlsDir, pyBin, recordFile)
		if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "jdtls", "state.json"), []byte(`{"toolId":"jdtls","activeVersion":"1.40.0","activeBinary":"jdtls"}`), 0o600); err != nil {
			t.Fatal(err)
		}

		app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
			w.autoToolSyncForTest = false
			w.setProjectTrust(root, true, false)
		})
		app.Post(func() { w.openProject(root) })
		app.WaitFor("id:folder-entries >> text:Main.java", uiWait)

		// Pre-start jdtls BEFORE java-debug is installed (InitOptions has NO bundles).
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

		// NOW install java-debug AFTER jdtls was already running!
		if r := mgr.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug"}); r.Action != toolchain.SyncInstalled {
			t.Fatalf("late install java-debug = %+v", r)
		}

		// Launch Java debug -> must reload jdtls with the new java-debug bundle and handshake!
		app.Post(func() {
			w.launchUnifiedDAPNow(w.project.Get(), goRunConfig{
				ID:         "java-remote-late-bundle",
				Name:       "Remote JVM Late",
				TypeID:     "remote-jvm",
				RemoteHost: "127.0.0.1",
				RemotePort: "5005",
			}, nil)
		})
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
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), "com.microsoft.java.debug.plugin") {
			t.Fatalf("reloaded jdtls did not receive java-debug bundle: %s", string(data))
		}
	})
}

// TestAutoSyncRound4P1_5UserCancelDoesNotRollbackOrReject verifies that:
//   - JS: broken v2 exiting before listening auto-rolls back to v1 and rejects v2;
//     then user canceling v3 mid-startup leaves v3 active and NOT in RejectedVersions.
//   - Generic DAP (codelldb) & Python (debugpy): user canceling an unverified v2
//     mid-startup NEVER rolls back v2 or appends it to RejectedVersions.
func TestAutoSyncRound4P1_5UserCancelDoesNotRollbackOrReject(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock debuggers")
	}

	t.Run("js-broken-v2-rollbacks-then-user-cancel-v3-preserved", func(t *testing.T) {
		root, _ := filepath.EvalSymlinks(t.TempDir())
		writeSearchFixture(t, root, "index.js", "console.log(1);\n")

		mgr := toolchain.NewManager(t.TempDir(), toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))
		for ver, script := range map[string]string{
			"1.0.0": "#!/bin/sh\nexit 0\n",
			"2.0.0": "#!/bin/sh\nexit 1\n",   // crashes immediately before listening
			"3.0.0": "#!/bin/sh\nsleep 30\n", // slow startup canceled by user before listening
		} {
			dir := filepath.Join(mgr.ToolsDir(), "js-debug", ver)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "js-debug-dap"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
		}

		// Step A: v2.0.0 pending verification crashes -> rolls back to 1.0.0 and rejects 2.0.0.
		stateV2 := `{"toolId":"js-debug","activeVersion":"2.0.0","activeBinary":"js-debug-dap","previousVersion":"1.0.0","previousBinary":"js-debug-dap","lastKnownGoodVersion":"1.0.0","lastKnownGoodBinary":"js-debug-dap","pendingVerificationVersion":"2.0.0"}`
		if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "js-debug", "state.json"), []byte(stateV2), 0o600); err != nil {
			t.Fatal(err)
		}
		app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
			w.autoToolSyncForTest = false
			w.setProjectTrust(root, true, false)
		})
		app.Post(func() { w.openProject(root) })
		app.WaitFor("id:folder-entries >> text:index.js", uiWait)

		var sessV2 *goDebugSession
		app.Post(func() {
			tree := w.project.Get()
			w.launchJSDebugNow(tree, goRunConfig{ID: "js-v2", Name: "JS v2", TypeID: "node", Executable: "index.js"}, nil)
			sessV2 = tree.debug.session.Get()
		})
		app.WaitUntil(4*time.Second, func() bool { return sessV2 != nil && sessV2.finished.Load() })
		st, err := mgr.State("js-debug")
		if err != nil || st.ActiveVersion != "1.0.0" || !slices.Contains(st.RejectedVersions, "2.0.0") {
			t.Fatalf("v2 early exit should rollback to 1.0.0 & reject 2.0.0: %+v (err=%v)", st, err)
		}

		// Step B: promote v3.0.0 (PendingVerificationVersion = 3.0.0), launch and cancel by user!
		stateV3 := `{"toolId":"js-debug","activeVersion":"3.0.0","activeBinary":"js-debug-dap","previousVersion":"1.0.0","previousBinary":"js-debug-dap","lastKnownGoodVersion":"1.0.0","lastKnownGoodBinary":"js-debug-dap","pendingVerificationVersion":"3.0.0","rejectedVersions":["2.0.0"]}`
		if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "js-debug", "state.json"), []byte(stateV3), 0o600); err != nil {
			t.Fatal(err)
		}
		var sessV3 *goDebugSession
		app.Post(func() {
			tree := w.project.Get()
			w.launchJSDebugNow(tree, goRunConfig{ID: "js-v3", Name: "JS v3", TypeID: "node", Executable: "index.js"}, nil)
			sessV3 = tree.debug.session.Get()
		})
		time.Sleep(150 * time.Millisecond)
		app.Post(func() {
			if sessV3 != nil {
				sessV3.cancel()
			}
		})
		app.WaitUntil(4*time.Second, func() bool { return sessV3 != nil && sessV3.finished.Load() })

		st3, err := mgr.State("js-debug")
		if err != nil {
			t.Fatal(err)
		}
		if st3.ActiveVersion != "3.0.0" || slices.Contains(st3.RejectedVersions, "3.0.0") {
			t.Fatalf("user cancel falsely rolled back or rejected v3.0.0: %+v", st3)
		}
	})

	t.Run("generic-dap-user-cancel-does-not-rollback", func(t *testing.T) {
		root, _ := filepath.EvalSymlinks(t.TempDir())
		writeSearchFixture(t, root, "Cargo.toml", "[package]\nname = \"demo\"\nversion = \"0.1.0\"\n")

		mgr := toolchain.NewManager(t.TempDir(), toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))
		for ver, script := range map[string]string{
			"1.0.0": "#!/bin/sh\nexit 0\n",
			"2.0.0": "#!/bin/sh\nsleep 30\n",
		} {
			dir := filepath.Join(mgr.ToolsDir(), "codelldb", ver)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "codelldb"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		stJSON := `{"toolId":"codelldb","activeVersion":"2.0.0","activeBinary":"codelldb","previousVersion":"1.0.0","previousBinary":"codelldb","lastKnownGoodVersion":"1.0.0","lastKnownGoodBinary":"codelldb","pendingVerificationVersion":"2.0.0"}`
		if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "codelldb", "state.json"), []byte(stJSON), 0o600); err != nil {
			t.Fatal(err)
		}
		app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
			w.autoToolSyncForTest = false
			w.setProjectTrust(root, true, false)
		})
		app.Post(func() { w.openProject(root) })
		app.WaitFor("id:folder-entries >> text:Cargo.toml", uiWait)

		var sess *goDebugSession
		app.Post(func() {
			tree := w.project.Get()
			w.launchUnifiedDAPNow(tree, goRunConfig{
				ID:         "rust-cancel",
				Name:       "Rust Cancel",
				TypeID:     "cargo-run",
				Executable: filepath.Join(root, "target", "debug", "demo"),
			}, nil)
			sess = tree.debug.session.Get()
		})
		time.Sleep(150 * time.Millisecond)
		app.Post(func() {
			if sess != nil {
				sess.cancel()
			}
		})
		app.WaitUntil(4*time.Second, func() bool { return sess != nil && sess.finished.Load() })

		st, _ := mgr.State("codelldb")
		if st.ActiveVersion != "2.0.0" || slices.Contains(st.RejectedVersions, "2.0.0") {
			t.Fatalf("generic DAP user cancel falsely rolled back/rejected v2.0.0: %+v", st)
		}
	})
}

// TestAutoSyncRound4P1_7GenericDAPAtomicPromoteFallbackRefAndPythonPriority verifies:
//  1. Generic DAP promotes pending v2 BEFORE resolving and launches the v2 binary
//     (never stale v1), holding a shared ref on v2 and confirming v2 healthy.
//  2. Fallback gdb adapter acquires a shared-directory reference on "gdb".
//  3. When BOTH managed debugpy AND isolated PATH debugpy exist, Python debug
//     strictly prefers isolated PATH debugpy over the managed venv fallback.
func TestAutoSyncRound4P1_7GenericDAPAtomicPromoteFallbackRefAndPythonPriority(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock DAP servers")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}

	t.Run("generic-dap-promotes-and-launches-v2-not-stale-v1", func(t *testing.T) {
		root, _ := filepath.EvalSymlinks(t.TempDir())
		writeSearchFixture(t, root, "Cargo.toml", "[package]\nname = \"demo\"\nversion = \"0.1.0\"\n")
		launchedTagFile := filepath.Join(root, "launched-version.txt")

		makeMockStdioDAP := func(verTag string) []byte {
			script := fmt.Sprintf(`#!/bin/sh
exec '%s' -u -c '
import json, sys
open(%q, "w").write(%q)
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
def send(o):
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
        send({"seq": seq, "type": "response", "request_seq": m["seq"], "success": True, "command": cmd, "body": {"supportsConfigurationDoneRequest": True}})
        seq += 1
        send({"seq": seq, "type": "event", "event": "initialized"})
    else:
        send({"seq": seq, "type": "response", "request_seq": m["seq"], "success": True, "command": cmd, "body": {}})
        if cmd == "disconnect": break
'
`, pyBin, launchedTagFile, verTag)
			return []byte(script)
		}

		now := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
		mgr, provider, _ := newAutoSyncFixture(t, nil, func() time.Time { return now }, 1*time.Hour)

		setRound4MockRelease(provider, "codelldb", "1.0.0", makeMockStdioDAP("1.0.0"))
		if r := mgr.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "codelldb"}); r.Action != toolchain.SyncInstalled {
			t.Fatalf("install codelldb 1.0.0 = %+v", r)
		}
		mgr.ConfirmVersionHealthy("codelldb", "1.0.0")

		// Stage 2.0.0 while briefly holding 1.0.0, then release 1.0.0 so 2.0.0 is pending!
		rel1 := mgr.AcquireVersion("codelldb", "1.0.0")
		setRound4MockRelease(provider, "codelldb", "2.0.0", makeMockStdioDAP("2.0.0"))
		now = now.Add(2 * time.Hour)
		if r := mgr.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "codelldb"}); r.Action != toolchain.SyncStaged {
			rel1()
			t.Fatalf("stage codelldb 2.0.0 = %+v", r)
		}
		rel1()

		app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
			w.autoToolSyncForTest = false
			w.setProjectTrust(root, true, false)
		})
		app.Post(func() { w.openProject(root) })
		app.WaitFor("id:folder-entries >> text:Cargo.toml", uiWait)

		app.Post(func() {
			w.launchUnifiedDAPNow(w.project.Get(), goRunConfig{
				ID:         "rust-atomic-v2",
				Name:       "Rust Atomic v2",
				TypeID:     "cargo-run",
				Executable: filepath.Join(root, "demo"),
			}, nil)
		})
		app.WaitUntil(5*time.Second, func() bool {
			_, err := os.Stat(launchedTagFile)
			return err == nil
		})
		// While running, v2.0.0 MUST be marked in-use in shared directory coordination!
		app.WaitUntil(3*time.Second, func() bool {
			return mgr.IsVersionInUse("codelldb", "2.0.0")
		})
		// Wait for ConfirmVersionHealthy("codelldb", "2.0.0") to complete!
		app.WaitUntil(3*time.Second, func() bool {
			st, err := mgr.State("codelldb")
			return err == nil && st.ActiveVersion == "2.0.0" && st.LastKnownGoodVersion == "2.0.0" && st.PendingVerificationVersion == ""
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

		gotTag, err := os.ReadFile(launchedTagFile)
		if err != nil {
			t.Fatal(err)
		}
		if string(gotTag) != "2.0.0" {
			t.Fatalf("generic DAP launched stale version %q instead of promoted 2.0.0", string(gotTag))
		}
	})

	t.Run("fallback-gdb-holds-shared-ref", func(t *testing.T) {
		mgr := toolchain.NewManager(t.TempDir(), toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))
		gdbDir := filepath.Join(mgr.ToolsDir(), "gdb", "15.1.0")
		if err := os.MkdirAll(gdbDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(gdbDir, "gdb"), makeRound4ValidExecPayload("15.1.0"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "gdb", "state.json"), []byte(`{"toolId":"gdb","activeVersion":"15.1.0","activeBinary":"gdb"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		spec, ok := (&workbench{}).debugAdapterRegistry().ByID("cpp-codelldb")
		if !ok {
			t.Fatal("cpp-codelldb spec missing")
		}
		acq := resolveAndAcquireDAPAdapter(mgr, spec, dapAdapterResolutionSnapshot{
			cppPrefs: workspace.CppSettings{PreferredDebugger: "gdb"},
		})
		defer acq.release()
		if acq.toolID != "gdb" || acq.managedVersion != "15.1.0" {
			t.Fatalf("fallback gdb acq = %+v, want toolID=gdb version=15.1.0", acq)
		}
		if !mgr.IsVersionInUse("gdb", "15.1.0") {
			t.Fatal("fallback gdb adapter did not acquire shared-directory reference")
		}
	})

	t.Run("python-path-debugpy-beats-managed-venv-when-both-exist", func(t *testing.T) {
		pathDir := t.TempDir()
		pathDebugpy := filepath.Join(pathDir, "debugpy")
		if err := os.WriteFile(pathDebugpy, []byte("#!/bin/sh\necho path-debugpy\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		mgr := toolchain.NewManager(t.TempDir(), toolchain.WithLookPath(func(name string) (string, error) {
			if name == "debugpy" {
				return pathDebugpy, nil
			}
			return "", os.ErrNotExist
		}))
		// ALSO plant an IDE-managed debugpy venv so BOTH exist simultaneously!
		managedVenv := filepath.Join(mgr.ToolsDir(), "debugpy", "1.8.14", "venv", "bin")
		if err := os.MkdirAll(managedVenv, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(managedVenv, "python"), []byte("#!/bin/sh\necho managed\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(managedVenv, "debugpy"), []byte("#!/bin/sh\necho managed\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "debugpy", "state.json"), []byte(`{"toolId":"debugpy","activeVersion":"1.8.14","activeBinary":"venv/bin/debugpy"}`), 0o600); err != nil {
			t.Fatal(err)
		}

		plan := pythonDebugPlan{
			mgr:             mgr,
			managedToolsDir: mgr.ToolsDir(),
			projectRoot:     t.TempDir(),
			launch:          godebug.PythonLaunch{Python: "/nonexistent/python"},
		}
		_, cmd, _, src, found := resolveDebugpyAdapter(plan)
		if !found || src != toolchain.SourceSystemPATH || cmd != pathDebugpy {
			t.Fatalf("resolveDebugpyAdapter when both PATH and managed exist = (cmd=%q, src=%q, found=%v), want SourceSystemPATH %q", cmd, src, found, pathDebugpy)
		}
	})
}

// TestAutoSyncRound4P2_1RuffFileSubmoduleIsolationAndP2_2NonBlockingColdCache verifies:
//   - P2-1 (`RuffFile`): nested submodule `sub-a/ruff.toml` activates Ruff when
//     opening `sub-a/app.py`, while sibling `sub-b/other.py` (no ruff.toml) does NOT
//     activate Ruff (`No matching project marker`) and per-root marker cache does not bleed.
//   - P2-2: first cold call to cachedJavaDebugBundleJAR returns non-blocking and
//     refreshes asynchronously in the background.
func TestAutoSyncRound4P2_1RuffFileSubmoduleIsolationAndP2_2NonBlockingColdCache(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	writeSearchFixture(t, root, "sub-a/ruff.toml", "line-length = 100\n")
	writeSearchFixture(t, root, "sub-a/app.py", "x = 1\n")
	writeSearchFixture(t, root, "sub-b/other.py", "y = 2\n")

	mgr := toolchain.NewManager(t.TempDir(), toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))
	// Install dummy managed ruff binary so Ruff resolves as installed.
	ruffDir := filepath.Join(mgr.ToolsDir(), "ruff", "0.9.0")
	if err := os.MkdirAll(ruffDir, 0o755); err != nil {
		t.Fatal(err)
	}
	binName := "ruff"
	if runtime.GOOS == "windows" {
		binName = "ruff.exe"
	}
	if err := os.WriteFile(filepath.Join(ruffDir, binName), makeRound4ValidExecPayload("0.9.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "ruff", "state.json"), []byte(fmt.Sprintf(`{"toolId":"ruff","activeVersion":"0.9.0","activeBinary":%q}`, binName)), 0o600); err != nil {
		t.Fatal(err)
	}

	app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
		w.autoToolSyncForTest = false
		w.setProjectTrust(root, true, false)
	})
	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:sub-a", uiWait)

	// 1. Query sibling sub-b/other.py FIRST (populates negative cache for root & sub-b).
	planB := readOnUI(app, func() lsp.SelectionPlan {
		return w.selectLSPForFile(w.project.Get(), "python", "sub-b/other.py")
	})
	for _, aux := range planB.Auxiliaries {
		if aux.Spec.ID == "ruff" && aux.Active {
			t.Fatalf("ruff should NOT activate for sub-b/other.py (no ruff.toml): %+v", aux)
		}
	}

	// 2. Query sub-a/app.py AFTER sub-b -> per-root marker cache MUST NOT reuse sub-b's negative result;
	//    Ruff MUST activate for sub-a/app.py!
	planA := readOnUI(app, func() lsp.SelectionPlan {
		return w.selectLSPForFile(w.project.Get(), "python", "sub-a/app.py")
	})
	ruffActiveInA := false
	for _, aux := range planA.Auxiliaries {
		if aux.Spec.ID == "ruff" && aux.Active {
			ruffActiveInA = true
		}
	}
	if !ruffActiveInA {
		t.Fatalf("ruff did NOT activate for sub-a/app.py despite sub-a/ruff.toml: auxiliaries=%+v", planA.Auxiliaries)
	}

	// 3. Re-query sub-b/other.py AFTER sub-a -> sub-a's positive cache MUST NOT bleed into sub-b!
	planBAgain := readOnUI(app, func() lsp.SelectionPlan {
		return w.selectLSPForFile(w.project.Get(), "python", "sub-b/other.py")
	})
	for _, aux := range planBAgain.Auxiliaries {
		if aux.Spec.ID == "ruff" && aux.Active {
			t.Fatalf("sub-a positive ruff marker leaked into sibling sub-b/other.py: %+v", aux)
		}
	}

	// 4. P2-2: First cold call to cachedJavaDebugBundleJAR returns immediately without
	//    synchronously reading disk, then refreshes asynchronously in the background.
	jDir := filepath.Join(mgr.ToolsDir(), "java-debug", "0.53.0")
	if err := os.MkdirAll(jDir, 0o755); err != nil {
		t.Fatal(err)
	}
	jarFile := filepath.Join(jDir, "com.microsoft.java.debug.plugin-0.53.0.jar")
	if err := os.WriteFile(jarFile, makeAutoSyncZipPayload(t, "META-INF/MANIFEST.MF", []byte("Manifest-Version: 1.0\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "java-debug", "state.json"), []byte(`{"toolId":"java-debug","activeVersion":"0.53.0","activeBinary":"java-debug-adapter"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	firstCold := readOnUI(app, func() string {
		w.javaDebugBundleCacheMu.Lock()
		w.javaDebugBundleCacheLoaded = false
		w.javaDebugBundleCachePath = ""
		w.javaDebugBundleCachePending = false
		w.javaDebugBundleCacheMu.Unlock()
		return w.cachedJavaDebugBundleJAR()
	})
	if firstCold != "" {
		t.Fatalf("cold cachedJavaDebugBundleJAR returned synchronously (%q), want non-blocking empty string", firstCold)
	}
	app.WaitUntil(3*time.Second, func() bool {
		return readOnUI(app, func() string { return w.cachedJavaDebugBundleJAR() }) == jarFile
	})
}

// TestAutoSyncRound4E2ELifecycleMissingInstallStartCancelUpgradeRollback runs
// a continuous end-to-end workbench+toolchain lifecycle:
// missing -> verified auto-install (v1) -> real DAP start & healthy baseline ->
// user-canceled start of v2 (NOT rolled back or rejected!) -> active upgrade to
// broken v3 stages while running -> idle promote -> broken v3 start auto-rolls
// back to confirmed healthy baseline v1 and suppresses v3.
func TestAutoSyncRound4E2ELifecycleMissingInstallStartCancelUpgradeRollback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock DAP adapter")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}

	root, _ := filepath.EvalSymlinks(t.TempDir())
	writeSearchFixture(t, root, "Cargo.toml", "[package]\nname = \"e2e\"\nversion = \"0.1.0\"\n")
	writeSearchFixture(t, root, "src/main.rs", "fn main() {}\n")

	makeHealthyDAP := func(markerPath string) []byte {
		return []byte(fmt.Sprintf(`#!/bin/sh
exec '%s' -u -c '
import json, sys
open(%q, "w").write("started")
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
def send(o):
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
        send({"seq": seq, "type": "response", "request_seq": m["seq"], "success": True, "command": cmd, "body": {"supportsConfigurationDoneRequest": True}})
        seq += 1
        send({"seq": seq, "type": "event", "event": "initialized"})
    else:
        send({"seq": seq, "type": "response", "request_seq": m["seq"], "success": True, "command": cmd, "body": {}})
        if cmd == "disconnect": break
'
`, pyBin, markerPath))
	}

	var nowMu sync.Mutex
	now := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	mgr, provider, _ := newAutoSyncFixture(t, nil, func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}, 1*time.Hour)

	v1Marker := filepath.Join(root, "v1-started.txt")
	setRound4MockRelease(provider, "rust-analyzer", "1.0.0", makeRound4ValidExecPayload("1.0.0"))
	setRound4MockRelease(provider, "codelldb", "1.0.0", makeHealthyDAP(v1Marker))

	var reportsMu sync.Mutex
	var reports []projectToolSyncReport
	app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
		w.autoToolSyncForTest = true
		w.autoToolSyncDebounce = 10 * time.Millisecond
		w.setProjectTrust(root, true, false)
		w.autoToolSyncOnDone = func(r projectToolSyncReport) {
			reportsMu.Lock()
			reports = append(reports, r)
			reportsMu.Unlock()
		}
	})

	// 1. Missing -> automatic verified install of codelldb 1.0.0!
	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:Cargo.toml", uiWait)
	app.WaitUntil(5*time.Second, func() bool {
		st, err := mgr.State("codelldb")
		return err == nil && st.ActiveVersion == "1.0.0"
	})

	// 2. Real DAP start of v1.0.0 -> confirms LastKnownGoodVersion = 1.0.0!
	app.Post(func() {
		w.launchUnifiedDAPNow(w.project.Get(), goRunConfig{ID: "e2e-1", Name: "E2E v1", TypeID: "cargo-run", Executable: filepath.Join(root, "demo")}, nil)
	})
	app.WaitUntil(5*time.Second, func() bool {
		st, err := mgr.State("codelldb")
		return err == nil && st.LastKnownGoodVersion == "1.0.0"
	})

	// 3. Upgrade to slow v2.0.0 while v1.0.0 is running -> stages v2.0.0; stop v1 -> promotes v2.0.0!
	setRound4MockRelease(provider, "codelldb", "2.0.0", []byte("#!/bin/sh\nsleep 30\n"))
	nowMu.Lock()
	now = now.Add(2 * time.Hour)
	nowMu.Unlock()
	if r := mgr.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "codelldb"}); r.Action != toolchain.SyncStaged {
		t.Fatalf("expected active v1 to stage v2, got %+v", r)
	}
	app.Post(func() {
		if s := w.goDebugSession(); s != nil {
			s.cancel()
		}
	})
	app.WaitUntil(5*time.Second, func() bool {
		st, err := mgr.State("codelldb")
		return err == nil && st.ActiveVersion == "2.0.0" && st.PendingVerificationVersion == "2.0.0"
	})

	// 4. User cancels startup of unverified v2.0.0 -> MUST NOT rollback or reject v2.0.0!
	var sessV2 *goDebugSession
	app.Post(func() {
		tree := w.project.Get()
		w.launchUnifiedDAPNow(tree, goRunConfig{ID: "e2e-2", Name: "E2E v2", TypeID: "cargo-run", Executable: filepath.Join(root, "demo")}, nil)
		sessV2 = tree.debug.session.Get()
	})
	time.Sleep(150 * time.Millisecond)
	app.Post(func() {
		if sessV2 != nil {
			sessV2.cancel()
		}
	})
	app.WaitUntil(4*time.Second, func() bool { return sessV2 != nil && sessV2.finished.Load() })
	if st, _ := mgr.State("codelldb"); st.ActiveVersion != "2.0.0" || slices.Contains(st.RejectedVersions, "2.0.0") {
		t.Fatalf("user cancel wrongly rolled back/rejected v2.0.0: %+v", st)
	}

	// 5. Explicit upgrade to broken v3.0.0 (crashes immediately with exit 1), keeping LastKnownGood=1.0.0!
	setRound4MockRelease(provider, "codelldb", "3.0.0", []byte("#!/bin/sh\nexit 1\n"))
	codelldbSpec, _ := toolchain.LookupSpec("codelldb")
	if _, err := mgr.StageLatest(context.Background(), codelldbSpec, nil); err != nil {
		t.Fatalf("StageLatest v3: %v", err)
	}
	if _, err := mgr.ActivatePending("codelldb"); err != nil {
		t.Fatalf("ActivatePending v3: %v", err)
	}

	// 6. Launch broken v3.0.0 -> auto-rolls back directly to LastKnownGoodVersion 1.0.0 & rejects 3.0.0!
	var sessV3 *goDebugSession
	app.Post(func() {
		tree := w.project.Get()
		w.launchUnifiedDAPNow(tree, goRunConfig{ID: "e2e-3", Name: "E2E v3", TypeID: "cargo-run", Executable: filepath.Join(root, "demo")}, nil)
		sessV3 = tree.debug.session.Get()
	})
	app.WaitUntil(5*time.Second, func() bool { return sessV3 != nil && sessV3.finished.Load() })

	finalSt, err := mgr.State("codelldb")
	if err != nil {
		t.Fatal(err)
	}
	if finalSt.ActiveVersion != "1.0.0" || finalSt.LastKnownGoodVersion != "1.0.0" || !slices.Contains(finalSt.RejectedVersions, "3.0.0") {
		t.Fatalf("E2E broken v3 failed to rollback to confirmed healthy baseline 1.0.0: %+v", finalSt)
	}
}
