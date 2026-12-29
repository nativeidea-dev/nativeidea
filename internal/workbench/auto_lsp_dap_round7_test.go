package workbench

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
)

// TestAutoSyncRound7P1_5UnifiedJDTLSValidationDuringInitExecAndPathSwitch verifies P1-5:
//   - Disabling JDT.LS while `initialize` (`EnsureStarted`) is in flight aborts cleanly with zero live DAP client.
//   - Disabling JDT.LS while `vscode.java.startDebugSession` (`ExecuteCommand`) is in flight aborts cleanly with zero live DAP client.
//   - Changing JDT.LS custom executable path between two launches switches to the new executable (does NOT fast-reuse old session).
func TestAutoSyncRound7P1_5UnifiedJDTLSValidationDuringInitExecAndPathSwitch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX python3 mock JDT.LS")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}

	writeMockJDTLS := func(t *testing.T, dir, name, tag, initEnteredFlag, releaseInitFlag, execEnteredFlag, releaseExecFlag, launchLog string) string {
		t.Helper()
		script := filepath.Join(dir, name+".py")
		code := fmt.Sprintf(`import json, os, socket, sys, threading, time
tag = %q
init_entered = %q
release_init = %q
exec_entered = %q
release_exec = %q
launch_log = %q

def serve_dap(srv):
    try:
        conn, _ = srv.accept()
        conn.close()
    except Exception:
        pass
    finally:
        srv.close()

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
        if init_entered:
            open(init_entered, "w").write(tag)
        if release_init:
            deadline = time.time() + 10.0
            while time.time() < deadline and not os.path.exists(release_init):
                time.sleep(0.02)
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': {'capabilities': {}}})
    elif method == 'workspace/executeCommand':
        if launch_log:
            with open(launch_log, "a") as f:
                f.write(tag + "\n")
        if exec_entered:
            open(exec_entered, "w").write(tag)
        if release_exec:
            deadline = time.time() + 10.0
            while time.time() < deadline and not os.path.exists(release_exec):
                time.sleep(0.02)
        srv = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        srv.bind(("127.0.0.1", 0))
        srv.listen(1)
        port = srv.getsockname()[1]
        threading.Thread(target=serve_dap, args=(srv,), daemon=True).start()
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': port})
    elif method == 'shutdown':
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': None})
    elif method == 'exit':
        break
    elif 'id' in m:
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': None})
`, tag, initEnteredFlag, releaseInitFlag, execEnteredFlag, releaseExecFlag, launchLog)
		if err := os.WriteFile(script, []byte(code), 0o644); err != nil {
			t.Fatal(err)
		}
		bin := filepath.Join(dir, name)
		if err := os.WriteFile(bin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s' \"$@\"\n", pyBin, script)), 0o755); err != nil {
			t.Fatal(err)
		}
		return bin
	}

	t.Run("disable-during-initialize-aborts-with-no-dap-client", func(t *testing.T) {
		root, _ := filepath.EvalSymlinks(t.TempDir())
		writeSearchFixture(t, root, "pom.xml", "<project></project>\n")
		writeSearchFixture(t, root, "Main.java", "class Main {}\n")

		initEntered := filepath.Join(root, "init.entered")
		releaseInit := filepath.Join(root, "init.release")
		mgr := toolchain.NewManager(t.TempDir(), toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))
		jdtlsDir := filepath.Join(mgr.ToolsDir(), "jdtls", "1.40.0")
		if err := os.MkdirAll(jdtlsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		_ = writeMockJDTLS(t, jdtlsDir, "jdtls", "A", initEntered, releaseInit, "", "", "")
		if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "jdtls", "state.json"), []byte(`{"toolId":"jdtls","activeVersion":"1.40.0","activeBinary":"jdtls"}`), 0o600); err != nil {
			t.Fatal(err)
		}

		app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
			w.autoToolSyncForTest = false
			w.setProjectTrust(root, true, false)
		})
		app.Post(func() { w.openProject(root) })
		app.WaitFor("id:folder-entries >> text:Main.java", uiWait)

		var tree *projectTree
		app.Post(func() { tree = w.project.Get() })
		app.Settle()

		type resT struct {
			hasClient bool
			err       error
		}
		resCh := make(chan resT, 1)
		go func() {
			c, err := w.startJavaDebugViaJDTLS(context.Background(), tree, "")
			if c != nil {
				c.Close()
			}
			resCh <- resT{hasClient: c != nil, err: err}
		}()

		app.WaitUntil(5*time.Second, func() bool {
			_, err := os.Stat(initEntered)
			return err == nil
		})
		// Disable JDT.LS while `initialize` is blocked, then unblock initialize!
		app.Post(func() {
			_ = w.lspPreferences.Update(func(p languageServersGlobalPreferences) languageServersGlobalPreferences {
				next := cloneLSPGlobalPreferences(p)
				if next.Overrides == nil {
					next.Overrides = make(map[string]lsp.ServerConfig)
				}
				dis := true
				next.Overrides["jdtls"] = lsp.ServerConfig{Disabled: &dis}
				return next
			})
		})
		app.Settle()
		_ = os.WriteFile(releaseInit, []byte("go"), 0o644)

		var got resT
		app.WaitUntil(5*time.Second, func() bool {
			select {
			case got = <-resCh:
				return true
			default:
				return false
			}
		})
		if got.hasClient || got.err == nil {
			t.Fatalf("expected error and nil DAP client when JDT.LS disabled during initialize, got %+v", got)
		}
	})

	t.Run("disable-during-startDebugSession-aborts-with-no-dap-client", func(t *testing.T) {
		root, _ := filepath.EvalSymlinks(t.TempDir())
		writeSearchFixture(t, root, "pom.xml", "<project></project>\n")
		writeSearchFixture(t, root, "Main.java", "class Main {}\n")

		execEntered := filepath.Join(root, "exec.entered")
		releaseExec := filepath.Join(root, "exec.release")
		mgr := toolchain.NewManager(t.TempDir(), toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))
		jdtlsDir := filepath.Join(mgr.ToolsDir(), "jdtls", "1.40.0")
		if err := os.MkdirAll(jdtlsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		_ = writeMockJDTLS(t, jdtlsDir, "jdtls", "A", "", "", execEntered, releaseExec, "")
		if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "jdtls", "state.json"), []byte(`{"toolId":"jdtls","activeVersion":"1.40.0","activeBinary":"jdtls"}`), 0o600); err != nil {
			t.Fatal(err)
		}

		app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
			w.autoToolSyncForTest = false
			w.setProjectTrust(root, true, false)
		})
		app.Post(func() { w.openProject(root) })
		app.WaitFor("id:folder-entries >> text:Main.java", uiWait)

		var tree *projectTree
		app.Post(func() { tree = w.project.Get() })
		app.Settle()

		type resT struct {
			hasClient bool
			err       error
		}
		resCh := make(chan resT, 1)
		go func() {
			c, err := w.startJavaDebugViaJDTLS(context.Background(), tree, "")
			if c != nil {
				c.Close()
			}
			resCh <- resT{hasClient: c != nil, err: err}
		}()

		app.WaitUntil(5*time.Second, func() bool {
			_, err := os.Stat(execEntered)
			return err == nil
		})
		// Disable JDT.LS while `vscode.java.startDebugSession` is in flight!
		app.Post(func() {
			_ = w.lspPreferences.Update(func(p languageServersGlobalPreferences) languageServersGlobalPreferences {
				next := cloneLSPGlobalPreferences(p)
				if next.Overrides == nil {
					next.Overrides = make(map[string]lsp.ServerConfig)
				}
				dis := true
				next.Overrides["jdtls"] = lsp.ServerConfig{Disabled: &dis}
				return next
			})
		})
		app.Settle()
		_ = os.WriteFile(releaseExec, []byte("go"), 0o644)

		var got resT
		app.WaitUntil(5*time.Second, func() bool {
			select {
			case got = <-resCh:
				return true
			default:
				return false
			}
		})
		if got.hasClient || got.err == nil {
			t.Fatalf("expected error and nil DAP client when JDT.LS disabled during startDebugSession, got %+v", got)
		}
	})

	t.Run("custom-executable-path-change-switches-jdtls-instead-of-fast-reuse", func(t *testing.T) {
		root, _ := filepath.EvalSymlinks(t.TempDir())
		writeSearchFixture(t, root, "pom.xml", "<project></project>\n")
		writeSearchFixture(t, root, "Main.java", "class Main {}\n")

		binDir := t.TempDir()
		launchLog := filepath.Join(root, "launches.log")
		binA := writeMockJDTLS(t, binDir, "jdtls-a", "EXE_A", "", "", "", "", launchLog)
		binB := writeMockJDTLS(t, binDir, "jdtls-b", "EXE_B", "", "", "", "", launchLog)

		mgr := toolchain.NewManager(t.TempDir(), toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))
		app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
			w.autoToolSyncForTest = false
			w.setProjectTrust(root, true, false)
		})
		app.Post(func() {
			_ = w.lspPreferences.Update(func(p languageServersGlobalPreferences) languageServersGlobalPreferences {
				next := cloneLSPGlobalPreferences(p)
				if next.Overrides == nil {
					next.Overrides = make(map[string]lsp.ServerConfig)
				}
				next.Overrides["jdtls"] = lsp.ServerConfig{Mode: toolchain.ModeCustom, CustomPath: binA}
				return next
			})
			w.openProject(root)
		})
		app.WaitFor("id:folder-entries >> text:Main.java", uiWait)

		var tree *projectTree
		app.Post(func() { tree = w.project.Get() })
		app.Settle()

		// Launch #1 uses custom executable A.
		done1 := make(chan error, 1)
		go func() {
			c, err := w.startJavaDebugViaJDTLS(context.Background(), tree, "")
			if c != nil {
				c.Close()
			}
			done1 <- err
		}()
		app.WaitUntil(5*time.Second, func() bool {
			select {
			case err := <-done1:
				if err != nil {
					t.Errorf("launch #1 (EXE_A) failed: %v", err)
				}
				return true
			default:
				return false
			}
		})

		// Switch custom executable path to B -> Launch #2 MUST NOT fast-reuse A!
		app.Post(func() {
			_ = w.lspPreferences.Update(func(p languageServersGlobalPreferences) languageServersGlobalPreferences {
				next := cloneLSPGlobalPreferences(p)
				if next.Overrides == nil {
					next.Overrides = make(map[string]lsp.ServerConfig)
				}
				next.Overrides["jdtls"] = lsp.ServerConfig{Mode: toolchain.ModeCustom, CustomPath: binB}
				return next
			})
		})
		app.Settle()

		done2 := make(chan error, 1)
		go func() {
			c, err := w.startJavaDebugViaJDTLS(context.Background(), tree, "")
			if c != nil {
				c.Close()
			}
			done2 <- err
		}()
		app.WaitUntil(5*time.Second, func() bool {
			select {
			case err := <-done2:
				if err != nil {
					t.Errorf("launch #2 (EXE_B) failed: %v", err)
				}
				return true
			default:
				return false
			}
		})

		b, _ := os.ReadFile(launchLog)
		lines := strings.Split(strings.TrimSpace(string(b)), "\n")
		if len(lines) < 2 || lines[0] != "EXE_A" || lines[len(lines)-1] != "EXE_B" {
			t.Fatalf("expected launch log [EXE_A, EXE_B], got %q", string(b))
		}
	})
}

// TestAutoSyncRound7P1_6DetachedSetsidChildProtectsJavaDebugSharedRef verifies P1-6 E2E:
// When a JDT.LS launcher spawns its child in a new session (`os.setsid()`)
// inheriting protocol streams, Stop/RevokeTrust MUST NOT release Window A's
// cross-window shared ref for java-debug v1 while the detached child is alive
// (Manager B can only stage v2); once the detached child exits, Manager B
// activates v2 cleanly!
func TestAutoSyncRound7P1_6DetachedSetsidChildProtectsJavaDebugSharedRef(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix setsid detached child E2E test")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}

	makeVSIX := func(ver string) ([]byte, string) {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		fw, _ := zw.Create("extension/server/com.microsoft.java.debug.plugin-" + ver + ".jar")
		_, _ = fw.Write([]byte("PK\x03\x04fake-jar-" + ver))
		_ = zw.Close()
		sum := sha256.Sum256(buf.Bytes())
		return buf.Bytes(), hex.EncodeToString(sum[:])
	}
	vsixV1, shaV1 := makeVSIX("0.52.0")
	vsixV2, shaV2 := makeVSIX("0.53.0")

	var mu sync.Mutex
	servedVer, servedVSIX, servedSHA := "0.52.0", vsixV1, shaV1
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		b := servedVSIX
		mu.Unlock()
		_, _ = w.Write(b)
	}))
	defer srv.Close()

	prov := round5FuncProvider(func(_ context.Context, spec toolchain.ToolSpec) (toolchain.ReleaseInfo, error) {
		if spec.ID != "java-debug" {
			return toolchain.ReleaseInfo{}, toolchain.ErrNoReleaseProvider
		}
		mu.Lock()
		v, s := servedVer, servedSHA
		mu.Unlock()
		return toolchain.ReleaseInfo{
			Version: v,
			Asset:   &toolchain.ReleaseAsset{Version: v, URL: srv.URL + "/java-debug-" + v + ".vsix", Format: toolchain.ArchiveVSIX, SHA256: s},
		}, nil
	})

	sharedAppData := t.TempDir()
	mgrA := toolchain.NewManager(sharedAppData, toolchain.WithHTTPClient(srv.Client()), toolchain.WithAllowedDownloadHosts(srv.URL), toolchain.WithReleaseProvider(prov), toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))
	mgrB := toolchain.NewManager(sharedAppData, toolchain.WithHTTPClient(srv.Client()), toolchain.WithAllowedDownloadHosts(srv.URL), toolchain.WithReleaseProvider(prov), toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))

	if r := mgrA.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug"}); r.Action != toolchain.SyncInstalled {
		t.Fatalf("install java-debug v1 = %+v", r)
	}
	javaDebugSpec, _ := toolchain.LookupSpec("java-debug")
	bundleV1, ok := mgrA.ManagedBundleJAR(javaDebugSpec)
	if !ok || bundleV1 == "" {
		t.Fatal("missing managed java-debug v1 bundle")
	}

	root, _ := filepath.EvalSymlinks(t.TempDir())
	childPIDFile := filepath.Join(root, "detached.pid")
	releaseFile := filepath.Join(root, "release.flag")
	childScript := filepath.Join(root, "detached_jdtls.py")
	if err := os.WriteFile(childScript, []byte(fmt.Sprintf(`import os, time
os.setsid()
for fd in (0, 1, 2):
    try:
        os.close(fd)
    except OSError:
        pass
pid = os.fork()
if pid > 0:
    os._exit(0)
os.setsid()
open(%q, "w").write(str(os.getpid()))
deadline = time.time() + 15.0
while time.time() < deadline and not os.path.exists(%q):
    time.sleep(0.05)
`, childPIDFile, releaseFile)), 0o644); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(root, "launcher.sh")
	if err := os.WriteFile(launcher, []byte(fmt.Sprintf("#!/bin/sh\nenv -u NATIVEIDEA_TOOL_SESSION_ID '%s' '%s' &\nwait\n", pyBin, childScript)), 0o755); err != nil {
		t.Fatal(err)
	}

	sess := lsp.NewSession(lsp.SessionOptions{
		Root:       root,
		Spec:       lsp.ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}, ToolID: "jdtls", InitOptions: map[string]any{"bundles": []string{bundleV1}}},
		Executable: launcher,
		Trusted:    func() bool { return true },
		AcquireResources: func() func() {
			_, rel := mgrA.AcquireForPath("java-debug", bundleV1)
			return rel
		},
	})
	startDone := make(chan error, 1)
	go func() {
		_, err := sess.EnsureStarted(context.Background())
		startDone <- err
	}()

	var childPID int
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(childPIDFile); err == nil && strings.TrimSpace(string(b)) != "" {
			if pid, convErr := strconv.Atoi(strings.TrimSpace(string(b))); convErr == nil && pid > 0 {
				childPID = pid
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	if childPID == 0 {
		t.Fatal("detached setsid child never started")
	}
	t.Cleanup(func() {
		_ = os.WriteFile(releaseFile, []byte("go"), 0o644)
		_ = exec.Command("kill", "-9", strconv.Itoa(childPID)).Run()
	})

	// Stop with short timeout -> either kqueue/token tracking proactively killed
	// the detached child (safe to upgrade v2 once dead), OR if the detached child
	// is still alive java-debug v1 ref MUST stay held so Manager B can ONLY stage v2!
	if !mgrB.IsVersionInUse("java-debug", "0.52.0") {
		t.Fatal("expected java-debug v1 ref held while detached setsid child is running")
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	sess.Stop(stopCtx)
	time.Sleep(150 * time.Millisecond)

	mu.Lock()
	servedVer, servedVSIX, servedSHA = "0.53.0", vsixV2, shaV2
	mu.Unlock()
	childStillAlive := exec.Command("kill", "-0", strconv.Itoa(childPID)).Run() == nil
	r := mgrB.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug", ForceCheck: true})
	if childStillAlive {
		if r.Action != toolchain.SyncStaged {
			t.Fatalf("Manager B SyncTool while detached setsid child alive = %+v, want SyncStaged", r)
		}
	} else if r.Action != toolchain.SyncUpgraded && r.Action != toolchain.SyncStaged {
		t.Fatalf("Manager B SyncTool after detached setsid child was killed = %+v, want SyncUpgraded or SyncStaged", r)
	}

	// Allow detached child to exit if still alive -> ref releases -> v2 is active!
	_ = os.WriteFile(releaseFile, []byte("exit"), 0o644)
	relDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(relDeadline) && mgrB.IsVersionInUse("java-debug", "0.52.0") {
		time.Sleep(20 * time.Millisecond)
	}
	if mgrB.IsVersionInUse("java-debug", "0.52.0") {
		t.Fatal("java-debug v1 ref stayed held after detached setsid child exited")
	}
	if r.Action == toolchain.SyncStaged {
		if st, err := mgrB.ActivatePending("java-debug"); err != nil || st.ActiveVersion != "0.53.0" {
			t.Fatalf("Manager B failed to activate v2 after detached child exit: (%+v, %v)", st, err)
		}
	} else if st, err := mgrB.State("java-debug"); err != nil || st.ActiveVersion != "0.53.0" {
		t.Fatalf("expected java-debug v2 active after detached child exited: (%+v, %v)", st, err)
	}
	<-startDone
}

// TestAutoSyncRound7P2_2EditJavaDuringSlowJDTLSShutdownDoesNotOverlap verifies P2-2:
// Sharing the project-level old-JDT.LS teardown wait across ALL JDT.LS start
// paths (via SessionOptions.BeforeStart) ensures editing Main.java during a
// 500ms slow JDT.LS shutdown NEVER overlaps a second JDT.LS process before the
// dying JDT.LS finishes shutting down.
func TestAutoSyncRound7P2_2EditJavaDuringSlowJDTLSShutdownDoesNotOverlap(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX python3 mock JDT.LS")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}

	root, _ := filepath.EvalSymlinks(t.TempDir())
	writeSearchFixture(t, root, "pom.xml", "<project></project>\n")
	writeSearchFixture(t, root, "Main.java", "class Main {}\n")

	eventsLog := filepath.Join(root, "jdtls-events.log")
	shutdownStarted := filepath.Join(root, "shutdown.started")
	pyScript := filepath.Join(root, "mock_jdtls_overlap.py")
	code := fmt.Sprintf(`import json, sys, time
events = %q
def log(ev):
    with open(events, "a") as f:
        f.write(ev + "\n")
log("START")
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
    elif method == 'shutdown':
        open(%q, "w").write("started")
        time.sleep(0.5)
        log("SHUTDOWN_DONE")
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': None})
    elif method == 'exit':
        break
    elif 'id' in m:
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': None})
`, eventsLog, shutdownStarted)
	if err := os.WriteFile(pyScript, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}

	mgr := toolchain.NewManager(t.TempDir(), toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))
	jdtlsDir := filepath.Join(mgr.ToolsDir(), "jdtls", "1.40.0")
	if err := os.MkdirAll(jdtlsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	jdtlsBin := filepath.Join(jdtlsDir, "jdtls")
	if err := os.WriteFile(jdtlsBin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s' \"$@\"\n", pyBin, pyScript)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "jdtls", "state.json"), []byte(`{"toolId":"jdtls","activeVersion":"1.40.0","activeBinary":"jdtls"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
		w.autoToolSyncForTest = false
		w.setProjectTrust(root, true, false)
	})
	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:Main.java", uiWait)

	var treeMu sync.Mutex
	var tree *projectTree
	var oldSess *lsp.Session
	t.Cleanup(func() {
		treeMu.Lock()
		tr := tree
		osess := oldSess
		treeMu.Unlock()
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if tr != nil && tr.lsp != nil && tr.lsp.router != nil {
			tr.lsp.router.StopAll(stopCtx)
		}
		if osess != nil {
			osess.Stop(stopCtx)
		}
	})
	app.Post(func() {
		tr := w.project.Get()
		osess := lsp.NewSession(lsp.SessionOptions{
			Root:       root,
			Spec:       lsp.ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}, ToolID: "jdtls"},
			Executable: jdtlsBin,
			Trusted:    func() bool { return true },
		})
		treeMu.Lock()
		tree = tr
		oldSess = osess
		treeMu.Unlock()
		tr.lsp.router.AddSession(osess)
		go func() { _, _ = osess.EnsureStarted(context.Background()) }()
	})
	app.WaitUntil(5*time.Second, func() bool {
		st, _ := oldSess.State()
		return st == lsp.StateRunning
	})

	// Detach old JDT.LS and register its slow 500ms shutdown via project teardown tracker!
	app.Post(func() {
		detached := tree.lsp.router.DetachSession("jdtls")
		if detached != nil {
			tree.lsp.registerJDTLSTeardown(func() {
				stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				detached.Stop(stopCtx)
			})
		}
	})
	app.WaitUntil(5*time.Second, func() bool {
		_, err := os.Stat(shutdownStarted)
		return err == nil
	})

	// Immediately open & edit Main.java (lsp_workbench.go / lsp_editor.go start path!)
	// while old JDT.LS is STILL in its 500ms shutdown!
	app.Post(func() {
		w.openFile(tree.root, "Main.java", false)
		if b := w.active.Get(); b != nil {
			b.text = "class Main { int x = 1; }\n"
			b.version.Update(func(v uint64) uint64 { return v + 1 })
		}
	})

	// Wait for replacement JDT.LS to start!
	app.WaitUntil(6*time.Second, func() bool {
		b, _ := os.ReadFile(eventsLog)
		lines := strings.Split(strings.TrimSpace(string(b)), "\n")
		return len(lines) >= 3
	})

	b, _ := os.ReadFile(eventsLog)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	// Strict ordering MUST be: START -> SHUTDOWN_DONE -> START (NO overlap!)
	if len(lines) < 3 || lines[0] != "START" || lines[1] != "SHUTDOWN_DONE" || lines[2] != "START" {
		t.Fatalf("new JDT.LS overlapped dying JDT.LS! event sequence = %v, want [START SHUTDOWN_DONE START]", lines)
	}
}

// TestAutoSyncRound7P2_3MonotonicRuffAllowedSetPreventsStaleReopen verifies P2-3:
// When tree.lsp's async queue is blocked, adding sub-b/ruff.toml (queuing gen-N
// DidOpenServer) and immediately removing sub-b/ruff.toml (committing gen-(N+1)
// empty allowed set) MUST NOT let the stale queued task re-didOpen sub-b/other.py
// or accept Ruff diagnostics for sub-b/other.py.
func TestAutoSyncRound7P2_3MonotonicRuffAllowedSetPreventsStaleReopen(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX python3 mock Ruff LSP")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}

	root, _ := filepath.EvalSymlinks(t.TempDir())
	writeSearchFixture(t, root, "sub-a/ruff.toml", "line-length = 100\n")
	writeSearchFixture(t, root, "sub-a/app.py", "x = 1\n")
	writeSearchFixture(t, root, "sub-b/other.py", "y = 2\n")

	ruffLog := filepath.Join(t.TempDir(), "ruff-p23.jsonl")
	pyScript := filepath.Join(t.TempDir(), "ruff_p23.py")
	code := fmt.Sprintf(`import json, sys
log_path = %q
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
    elif method in ('textDocument/didOpen', 'textDocument/didChange'):
        td = (m.get('params') or {}).get('textDocument') or {}
        with open(log_path, "a") as f:
            f.write(json.dumps({'method': method, 'uri': td.get('uri', '')}) + "\n")
    elif method == 'shutdown':
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': None})
    elif method == 'exit':
        break
    elif 'id' in m:
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': None})
`, ruffLog)
	if err := os.WriteFile(pyScript, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}

	mgr := toolchain.NewManager(t.TempDir(), toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))
	ruffDir := filepath.Join(mgr.ToolsDir(), "ruff", "0.9.0")
	if err := os.MkdirAll(ruffDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ruffDir, "ruff"), []byte(fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'ruff 0.9.0'; exit 0; fi\nexec '%s' '%s' \"$@\"\n", pyBin, pyScript)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "ruff", "state.json"), []byte(`{"toolId":"ruff","activeVersion":"0.9.0","activeBinary":"ruff"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
		w.autoToolSyncForTest = false
		w.setProjectTrust(root, true, false)
	})
	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:sub-a", uiWait)

	app.Post(func() {
		w.openFile(w.project.Get().root, "sub-a/app.py", false)
	})
	app.WaitUntil(5*time.Second, func() bool {
		b, _ := os.ReadFile(ruffLog)
		return strings.Contains(string(b), "/sub-a/app.py")
	})
	app.Post(func() {
		w.openFile(w.project.Get().root, "sub-b/other.py", false)
	})
	app.Settle()

	// Block tree.lsp async queue so marker-added and marker-removed race in the queue!
	queueBlocked := make(chan struct{})
	releaseQueue := make(chan struct{})
	var router *lsp.Router
	var uriB string
	app.Post(func() {
		tree := w.project.Get()
		router = tree.lsp.router
		uriB = w.lspDocumentURI(tree, "sub-b/other.py")
		tree.lsp.enqueue(func(context.Context) {
			close(queueBlocked)
			<-releaseQueue
		})
	})
	app.WaitUntil(5*time.Second, func() bool {
		select {
		case <-queueBlocked:
			return true
		default:
			return false
		}
	})

	// 1. Add sub-b/ruff.toml -> queues a gen-N DidOpenServer task for sub-b/other.py.
	markerB := filepath.Join(root, "sub-b", "ruff.toml")
	if err := os.WriteFile(markerB, []byte("line-length = 80\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	app.Post(func() {
		w.lspRevision.Update(func(v uint64) uint64 { return v + 1 })
	})
	app.Settle()

	// 2. Immediately remove sub-b/ruff.toml BEFORE queue unblocks -> commits gen-(N+1) empty allowed set!
	if err := os.Remove(markerB); err != nil {
		t.Fatal(err)
	}
	app.Post(func() {
		w.lspRevision.Update(func(v uint64) uint64 { return v + 1 })
	})
	app.Settle()

	// 3. Unblock queue, edit sub-b/other.py, and try publishing Ruff diagnostics for sub-b/other.py!
	close(releaseQueue)
	app.Post(func() {
		if b := w.active.Get(); b != nil {
			b.text = "y = 999\n"
			b.version.Update(func(v uint64) uint64 { return v + 1 })
		}
	})
	app.Settle()
	time.Sleep(200 * time.Millisecond)

	router.PublishDiagnostics("ruff", lsp.PublishDiagnosticsParams{
		URI:         uriB,
		Diagnostics: []lsp.Diagnostic{{Message: "stale-ruff-diag-must-be-rejected"}},
	})
	if diags := router.DiagnosticsForURI(uriB); len(diags) != 0 {
		t.Fatalf("Ruff diagnostics accepted for deselected sub-b/other.py: %+v", diags)
	}
	if b, _ := os.ReadFile(ruffLog); strings.Contains(string(b), "/sub-b/other.py") {
		t.Fatalf("stale queued task leaked didOpen/didChange to Ruff for sub-b/other.py: %s", string(b))
	}
}
