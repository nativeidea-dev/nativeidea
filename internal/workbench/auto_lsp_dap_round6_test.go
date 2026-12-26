package workbench

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/godebug"
	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
)

// TestPythonDebugSiblingPythonFallback verifies P2-a:
// When .venv/bin/python next to .venv/bin/debugpy exits non-zero (broken or
// lacks debugpy module), resolveAndAcquireDebugpyLauncher MUST fall back
// cleanly to .venv/bin/debugpy instead of returning the broken sibling python.
func TestPythonDebugSiblingPythonFallback(t *testing.T) {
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

	projRoot := t.TempDir()
	noDebugpyTarget := writeStub(filepath.Join(t.TempDir(), "sys", "python3"), "#!/bin/sh\nexit 1\n")
	// Broken sibling python inside .venv/bin (exits 1 on module import check).
	writeStub(filepath.Join(projRoot, ".venv", "bin", "python"), "#!/bin/sh\nexit 1\n")
	venvDebugpy := writeStub(filepath.Join(projRoot, ".venv", "bin", "debugpy"), "#!/bin/sh\necho venv-debugpy\n")

	mgr := toolchain.NewManager(t.TempDir(), toolchain.WithLookPath(func(string) (string, error) {
		return "", os.ErrNotExist
	}))
	plan := pythonDebugPlan{
		mgr:             mgr,
		managedToolsDir: mgr.ToolsDir(),
		projectRoot:     projRoot,
		launch:          godebug.PythonLaunch{Python: noDebugpyTarget},
	}
	py, cmd, _, src, rel, found := resolveAndAcquireDebugpyLauncher(context.Background(), plan, noDebugpyTarget)
	rel()
	if !found || src != toolchain.SourceProjectEnv || py != "" || filepath.Clean(cmd) != filepath.Clean(venvDebugpy) {
		t.Fatalf("broken sibling python should fall back to .venv/bin/debugpy: got (py=%q, cmd=%q, src=%q, found=%v), want cmd=%q", py, cmd, src, found, venvDebugpy)
	}
}

// TestJavaDebugCancelMidReloadStopsOrphanJDTLS verifies P1-B:
// Cancelling ctx mid-JDT.LS reload NEVER leaves the detached old JDT.LS process
// running as an orphan — it always receives shutdown and exits cleanly.
func TestJavaDebugCancelMidReloadStopsOrphanJDTLS(t *testing.T) {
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
	shutdownFlag := filepath.Join(root, "orphan-shutdown.flag")

	pyScript := filepath.Join(root, "mock_jdtls_cancel.py")
	code := fmt.Sprintf(`import json, sys, time
flag = %q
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
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': {'capabilities': {}}})
    elif method == 'shutdown':
        open(flag, "w").write("shutdown-received")
        time.sleep(0.3)
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': None})
    elif method == 'exit':
        break
    elif 'id' in m:
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': None})
`, shutdownFlag)
	if err := os.WriteFile(pyScript, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}

	mgr := toolchain.NewManager(t.TempDir(), toolchain.WithLookPath(func(string) (string, error) {
		return "", os.ErrNotExist
	}))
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

	var oldSess *lsp.Session
	app.Post(func() {
		tree := w.project.Get()
		oldSess = lsp.NewSession(lsp.SessionOptions{
			Root:       root,
			Spec:       lsp.ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}, ToolID: "jdtls"},
			Executable: jdtlsBin,
			Trusted:    func() bool { return true },
		})
		tree.lsp.router.AddSession(oldSess)
		go func() { _, _ = oldSess.EnsureStarted(context.Background()) }()
	})
	app.WaitUntil(5*time.Second, func() bool {
		st, _ := oldSess.State()
		return st == lsp.StateRunning
	})

	var tree *projectTree
	app.Post(func() { tree = w.project.Get() })
	app.Settle()

	reloadCtx, cancelReload := context.WithCancel(context.Background())
	defer cancelReload()

	reloadDone := make(chan error, 1)
	go func() {
		_, err := w.ensureOrReloadJDTLSSession(reloadCtx, tree, filepath.Join(root, "fake-java-debug-0.53.0.jar"))
		reloadDone <- err
	}()

	// Wait until old JDT.LS starts shutting down, then immediately cancel reloadCtx!
	app.WaitUntil(5*time.Second, func() bool {
		_, err := os.Stat(shutdownFlag)
		return err == nil
	})
	cancelReload()

	select {
	case err := <-reloadDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled on canceled reload, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("canceled reload did not return promptly")
	}

	// Detached old JDT.LS MUST finish stopping (zero live orphan process!).
	app.WaitUntil(5*time.Second, func() bool {
		st, _ := oldSess.State()
		return st == lsp.StateStopped
	})
}

// TestJavaDebugInitAbortKeepsSharedRefUntilProcessExits verifies P1-F:
// When JDT.LS blocks inside `initialize` and Stop/RevokeTrust is called
// mid-initialize, the java-debug v1 cross-window shared ref MUST remain held
// while the child process is still alive (Manager B can ONLY stage v2), and
// release ONLY AFTER the child process has actually exited!
func TestJavaDebugInitAbortKeepsSharedRefUntilProcessExits(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock JDT.LS")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required for mock JDT.LS server")
	}

	makeVSIX := func(ver string) ([]byte, string) {
		jar := makeRound5Zip(t, map[string][]byte{"META-INF/MANIFEST.MF": []byte("Manifest-Version: 1.0\nBundle-Version: " + ver + "\n")})
		vsix := makeRound5Zip(t, map[string][]byte{
			"extension/server/com.microsoft.java.debug.plugin-" + ver + ".jar": jar,
		})
		sum := sha256.Sum256(vsix)
		return vsix, hex.EncodeToString(sum[:])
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
			Asset: &toolchain.ReleaseAsset{
				Version: v,
				URL:     srv.URL + "/java-debug-" + v + ".vsix",
				Format:  toolchain.ArchiveVSIX,
				SHA256:  s,
			},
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
		t.Fatal("expected managed java-debug v1 bundle JAR")
	}

	root, _ := filepath.EvalSymlinks(t.TempDir())

	t.Run("slow-teardown-holds-shared-ref-until-exit-completes", func(t *testing.T) {
		initEntered := make(chan struct{})
		cleanupEntered := make(chan struct{})
		allowExit := make(chan struct{})

		sess := lsp.NewSession(lsp.SessionOptions{
			Root:    root,
			Spec:    lsp.ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}, ToolID: "jdtls", InitOptions: map[string]any{"bundles": []string{bundleV1}}},
			Trusted: func() bool { return true },
			StreamOpener: func(_ context.Context) (io.ReadWriteCloser, func(), error) {
				pr, pw := io.Pipe()
				_, peerW := io.Pipe()
				// Wrap pipe so first read blocks forever until closed (hanging initialize).
				stream := struct {
					io.Reader
					io.WriteCloser
				}{Reader: pr, WriteCloser: peerW}
				close(initEntered)
				cleanup := func() {
					_ = pw.Close()
					_ = pr.Close()
					_ = peerW.Close()
					close(cleanupEntered)
					// Simulate child process still tearing down after Stop/RevokeTrust!
					<-allowExit
				}
				return stream, cleanup, nil
			},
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
		<-initEntered

		stopDone := make(chan struct{})
		go func() {
			defer close(stopDone)
			sess.RevokeTrust()
		}()
		<-cleanupEntered

		// While teardown has NOT finished (process still alive), java-debug v1
		// shared ref MUST remain held across windows -> Manager B can ONLY stage v2!
		if !mgrB.IsVersionInUse("java-debug", "0.52.0") {
			t.Fatal("java-debug v1 shared ref was released prematurely while initializing JDT.LS process is still exiting!")
		}
		mu.Lock()
		servedVer, servedVSIX, servedSHA = "0.53.0", vsixV2, shaV2
		mu.Unlock()
		if r := mgrB.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug", ForceCheck: true}); r.Action != toolchain.SyncStaged {
			t.Fatalf("Manager B SyncTool while initializing JDT.LS still alive = %+v, want SyncStaged", r)
		}
		if _, actErr := mgrB.ActivatePending("java-debug"); !errors.Is(actErr, toolchain.ErrToolInUse) {
			t.Fatalf("Manager B ActivatePending while JDT.LS child alive = %v, want ErrToolInUse", actErr)
		}

		// Now let the child process finish exiting -> ref releases -> Manager B activates v2!
		close(allowExit)
		select {
		case <-stopDone:
		case <-time.After(5 * time.Second):
			t.Fatal("RevokeTrust did not complete after child process exited")
		}
		<-startDone

		if mgrB.IsVersionInUse("java-debug", "0.52.0") {
			t.Fatal("java-debug v1 ref still held after JDT.LS process exited")
		}
		if st, err := mgrB.ActivatePending("java-debug"); err != nil || st.ActiveVersion != "0.53.0" {
			t.Fatalf("Manager B failed to activate v2 after JDT.LS exited: (%+v, %v)", st, err)
		}
	})

	t.Run("real-os-process-killed-before-stop-returns-and-ref-releases", func(t *testing.T) {
		pidFile := filepath.Join(root, "blocking-init.pid")
		pyScript := filepath.Join(root, "blocking_init_jdtls.py")
		code := fmt.Sprintf(`import os, time
open(%q, "w").write(str(os.getpid()))
time.sleep(30)
`, pidFile)
		if err := os.WriteFile(pyScript, []byte(code), 0o644); err != nil {
			t.Fatal(err)
		}
		jdtlsDir := filepath.Join(mgrA.ToolsDir(), "jdtls", "1.40.0")
		if err := os.MkdirAll(jdtlsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		jdtlsBin := filepath.Join(jdtlsDir, "jdtls")
		if err := os.WriteFile(jdtlsBin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s' \"$@\"\n", pyBin, pyScript)), 0o755); err != nil {
			t.Fatal(err)
		}

		bundleV2, ok := mgrA.ManagedBundleJAR(javaDebugSpec)
		if !ok || bundleV2 == "" {
			t.Fatal("expected managed java-debug v2 bundle JAR")
		}
		sess := lsp.NewSession(lsp.SessionOptions{
			Root:       root,
			Spec:       lsp.ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}, ToolID: "jdtls", InitOptions: map[string]any{"bundles": []string{bundleV2}}},
			Executable: jdtlsBin,
			Trusted:    func() bool { return true },
			AcquireResources: func() func() {
				_, rel := mgrA.AcquireForPath("java-debug", bundleV2)
				return rel
			},
		})
		startDone := make(chan error, 1)
		go func() {
			_, err := sess.EnsureStarted(context.Background())
			startDone <- err
		}()
		deadline := time.Now().Add(5 * time.Second)
		var pidStr string
		for time.Now().Before(deadline) {
			if b, err := os.ReadFile(pidFile); err == nil && strings.TrimSpace(string(b)) != "" {
				pidStr = strings.TrimSpace(string(b))
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if pidStr == "" {
			t.Fatal("real OS mock JDT.LS never started")
		}
		if !mgrB.IsVersionInUse("java-debug", "0.53.0") {
			t.Fatal("expected java-debug v2 ref held while real OS JDT.LS blocks in initialize")
		}
		sess.Stop(context.Background())
		<-startDone
		// Process MUST already be dead once Stop returns and ref is released!
		if err := exec.Command("kill", "-0", pidStr).Run(); err == nil {
			t.Fatalf("real OS JDT.LS process pid=%s is still alive after Stop returned!", pidStr)
		}
		if mgrB.IsVersionInUse("java-debug", "0.53.0") {
			t.Fatal("java-debug v2 ref still held after real OS JDT.LS exited")
		}
	})
}

// TestAutoSyncInactiveProjectTrustRevokePreservesActivePolicy verifies P1-C:
// With trusted inactive Project A and trusted active Cargo Project B (having
// rust-codelldb pinned to 1.0.0 and/or lldb-dap disabled, with lldb-dap v2
// staged), revoking trust on inactive Project A MUST NOT overwrite Project B's
// pin/disable policy or allow v2 promotion when Project B's debug session ends.
func TestAutoSyncInactiveProjectTrustRevokePreservesActivePolicy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock lldb-dap")
	}

	rootA, _ := filepath.EvalSymlinks(t.TempDir())
	writeSearchFixture(t, rootA, "README.md", "Project A\n")

	rootB, _ := filepath.EvalSymlinks(t.TempDir())
	writeSearchFixture(t, rootB, "Cargo.toml", "[package]\nname = \"projb\"\nversion = \"0.1.0\"\n")
	writeSearchFixture(t, rootB, "src/main.rs", "fn main() {}\n")

	mgr, provider, _ := newAutoSyncFixture(t, nil, nil, 1*time.Hour)
	setRound4MockRelease(provider, "lldb-dap", "1.0.0", makeRound4ValidExecPayload("1.0.0"))
	if r := mgr.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "lldb-dap"}); r.Action != toolchain.SyncInstalled {
		t.Fatalf("install lldb-dap v1 = %+v", r)
	}
	setRound4MockRelease(provider, "lldb-dap", "2.0.0", makeRound4ValidExecPayload("2.0.0"))
	lldbSpec, _ := toolchain.LookupSpec("lldb-dap")
	if _, err := mgr.StageLatest(context.Background(), lldbSpec, nil); err != nil {
		t.Fatalf("StageLatest lldb-dap v2: %v", err)
	}

	app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
		w.autoToolSyncForTest = false
		w.setProjectTrust(rootA, true, false)
		w.setProjectTrust(rootB, true, false)
	})

	// Open Project A first, then switch to Project B (so Project A is INACTIVE and Project B is ACTIVE).
	app.Post(func() { w.openProject(rootA) })
	app.WaitFor("id:folder-entries >> text:README.md", uiWait)
	var treeA *projectTree
	app.Post(func() { treeA = w.project.Get() })
	app.Settle()

	app.Post(func() { w.loadProject(rootB, false, nil, false) })
	app.WaitFor("id:folder-entries >> text:Cargo.toml", uiWait)

	// Pin rust-codelldb to 1.0.0 on active Project B!
	app.Post(func() {
		w.debuggerGeneral.Update(func(s debuggerGeneralSettings) debuggerGeneralSettings {
			if s.Projects == nil {
				s.Projects = make(map[string]debuggerGeneralPreferences)
			}
			p := s.Projects[rootB]
			if p.PinnedVersions == nil {
				p.PinnedVersions = make(map[string]string)
			}
			p.PinnedVersions["rust-codelldb"] = "1.0.0"
			s.Projects[rootB] = p
			return s
		})
		w.updateLiveToolPolicy(w.project.Get(), true)
	})
	app.Settle()

	// Verify v2 is blocked by Project B's pin BEFORE revoking Project A.
	if w.tryActivatePendingToolInBackground("lldb-dap") {
		t.Fatal("lldb-dap v2 should be blocked by Project B's pin 1.0.0")
	}

	// Revoke trust on INACTIVE Project A!
	app.Post(func() {
		w.updateLiveToolPolicy(treeA, false)
	})
	app.Settle()

	// Project B's pin MUST still hold and MUST still block lldb-dap v2 promotion!
	if w.tryActivatePendingToolInBackground("lldb-dap") {
		t.Fatal("revoking trust on inactive Project A wiped active Project B's pin and allowed lldb-dap v2 promotion!")
	}
	if st, _ := mgr.State("lldb-dap"); st.ActiveVersion != "1.0.0" || st.PendingVersion != "2.0.0" {
		t.Fatalf("state after inactive trust revoke = %+v, want active=1.0.0 pending=2.0.0", st)
	}

	// Also verify disabled lldb-dap on active Project B survives inactive Project A trust revoke!
	app.Post(func() {
		w.debuggerGeneral.Update(func(s debuggerGeneralSettings) debuggerGeneralSettings {
			p := s.Projects[rootB]
			p.PinnedVersions = nil
			p.Disabled = map[string]bool{"rust-codelldb": true}
			s.Projects[rootB] = p
			return s
		})
		w.updateLiveToolPolicy(w.project.Get(), true)
		w.updateLiveToolPolicy(treeA, false)
	})
	app.Settle()
	if w.tryActivatePendingToolInBackground("lldb-dap") {
		t.Fatal("revoking trust on inactive Project A wiped active Project B's disabled rust-codelldb override!")
	}
}

// TestJavaDebugColdSelectOffUIThreadAndCoalesceReloads verifies P2-c:
// Injecting a 600ms cold lookup in toolchain.WithLookPath during JDT.LS
// setup/reload MUST NOT block an independent Scope.Post UI callback, and
// concurrent reload requests coalesce cleanly.
func TestJavaDebugColdSelectOffUIThreadAndCoalesceReloads(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock JDT.LS")
	}

	root, _ := filepath.EvalSymlinks(t.TempDir())
	writeSearchFixture(t, root, "pom.xml", "<project></project>\n")
	writeSearchFixture(t, root, "Main.java", "class Main {}\n")

	jdtlsBin := filepath.Join(t.TempDir(), "jdtls")
	if err := os.WriteFile(jdtlsBin, []byte("#!/bin/sh\nsleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	var jdtlsResolveCalls atomic.Int32
	lookupEntered := make(chan struct{}, 4)
	mgr := toolchain.NewManager(t.TempDir(), toolchain.WithLookPath(func(name string) (string, error) {
		if name == "jdtls" {
			return jdtlsBin, nil
		}
		return "", os.ErrNotExist
	}))

	app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
		w.autoToolSyncForTest = false
		w.setProjectTrust(root, true, false)
		w.onJDTLSResolveForTest = func() {
			jdtlsResolveCalls.Add(1)
			select {
			case lookupEntered <- struct{}{}:
			default:
			}
			time.Sleep(600 * time.Millisecond)
		}
	})
	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:Main.java", uiWait)

	var tree *projectTree
	app.Post(func() { tree = w.project.Get() })
	app.Settle()

	// Launch two concurrent reloads for the same bundle JAR -> must coalesce!
	var wg sync.WaitGroup
	errs := make([]error, 2)
	sessions := make([]*lsp.Session, 2)
	for i := range 2 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			sessions[idx], errs[idx] = w.ensureOrReloadJDTLSSession(context.Background(), tree, "")
		}(i)
	}

	// Wait until cold lookPath starts (off UI thread!) while pumping headless app.
	app.WaitUntil(5*time.Second, func() bool {
		select {
		case <-lookupEntered:
			return true
		default:
			return false
		}
	})

	// While cold lookup is sleeping 600ms, an independent Scope.Post MUST execute promptly!
	pingStart := time.Now()
	pingDone := make(chan time.Duration, 1)
	w.cx.Post(func() {
		pingDone <- time.Since(pingStart)
	})
	app.Settle()
	select {
	case lat := <-pingDone:
		if lat >= 300*time.Millisecond {
			t.Fatalf("UI thread blocked during 600ms cold selectJDTLS lookup: latency=%v", lat)
		}
	default:
		t.Fatal("UI callback did not execute during cold selectJDTLS lookup")
	}

	// Pump until both coalesced callers finish.
	doneAll := make(chan struct{})
	go func() {
		wg.Wait()
		close(doneAll)
	}()
	app.WaitUntil(5*time.Second, func() bool {
		select {
		case <-doneAll:
			return true
		default:
			return false
		}
	})

	for i := range 2 {
		if errs[i] != nil || sessions[i] == nil {
			t.Fatalf("coalesced reload caller %d failed: sess=%v err=%v", i, sessions[i], errs[i])
		}
	}
	if sessions[0] != sessions[1] {
		t.Fatal("concurrent JDT.LS reloads did not coalesce onto the same session instance")
	}
	if calls := jdtlsResolveCalls.Load(); calls != 1 {
		t.Fatalf("expected 1 coalesced cold jdtls lookup, got %d", calls)
	}
}

// TestJavaDebugReloadResendsDidOpenWithUnsavedBufferText verifies P2-d:
// After JDT.LS is replaced due to late java-debug installation, all currently
// open Java documents (including unsaved in-memory buffer edits) are cleanly
// re-sent via textDocument/didOpen to the replacement JDT.LS session.
func TestJavaDebugReloadResendsDidOpenWithUnsavedBufferText(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock JDT.LS")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required for mock JDT.LS server")
	}

	root, _ := filepath.EvalSymlinks(t.TempDir())
	writeSearchFixture(t, root, "pom.xml", "<project></project>\n")
	writeSearchFixture(t, root, "Main.java", "class Main { int x = 1; }\n")
	openLog := filepath.Join(root, "jdtls-didopen.jsonl")

	pyScript := filepath.Join(root, "mock_jdtls_resync.py")
	code := fmt.Sprintf(`import json, socket, sys, threading
log_path = %q
bundles_seen = []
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
        init_opts = (m.get('params') or {}).get('initializationOptions') or {}
        bundles_seen = init_opts.get('bundles') or []
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': {'capabilities': {'textDocumentSync': 1}}})
    elif method == 'textDocument/didOpen':
        td = (m.get('params') or {}).get('textDocument') or {}
        with open(log_path, "a") as f:
            f.write(json.dumps({'bundles': bundles_seen, 'uri': td.get('uri', ''), 'text': td.get('text', '')}) + "\n")
    elif method == 'shutdown':
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': None})
    elif method == 'exit':
        break
    elif 'id' in m:
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': None})
`, openLog)
	if err := os.WriteFile(pyScript, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}

	jar := makeRound5Zip(t, map[string][]byte{"META-INF/MANIFEST.MF": []byte("Manifest-Version: 1.0\n")})
	vsix := makeRound5Zip(t, map[string][]byte{"extension/server/com.microsoft.java.debug.plugin-0.53.0.jar": jar})
	sum := sha256.Sum256(vsix)
	hexSum := hex.EncodeToString(sum[:])
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(vsix) }))
	defer srv.Close()
	prov := round5FuncProvider(func(_ context.Context, spec toolchain.ToolSpec) (toolchain.ReleaseInfo, error) {
		if spec.ID != "java-debug" {
			return toolchain.ReleaseInfo{}, toolchain.ErrNoReleaseProvider
		}
		return toolchain.ReleaseInfo{
			Version: "0.53.0",
			Asset:   &toolchain.ReleaseAsset{Version: "0.53.0", URL: srv.URL + "/java-debug.vsix", Format: toolchain.ArchiveVSIX, SHA256: hexSum},
		}, nil
	})

	mgr := toolchain.NewManager(t.TempDir(), toolchain.WithHTTPClient(srv.Client()), toolchain.WithAllowedDownloadHosts(srv.URL), toolchain.WithReleaseProvider(prov), toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))
	jdtlsDir := filepath.Join(mgr.ToolsDir(), "jdtls", "1.40.0")
	if err := os.MkdirAll(jdtlsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(jdtlsDir, "jdtls"), []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s' \"$@\"\n", pyBin, pyScript)), 0o755); err != nil {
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

	// Open Main.java BEFORE java-debug is installed.
	app.Post(func() { w.openFile(w.project.Get().root, "Main.java", false) })
	app.WaitUntil(5*time.Second, func() bool {
		data, _ := os.ReadFile(openLog)
		return strings.Contains(string(data), "Main.java")
	})

	// Make an unsaved in-memory edit to Main.java!
	unsavedText := "class Main { int x = 42; // UNSAVED_BUFFER_EDIT }\n"
	app.Post(func() {
		b := w.active.Get()
		b.text = unsavedText
		b.version.Update(func(v uint64) uint64 { return v + 1 })
	})
	app.Settle()

	// Late-install java-debug 0.53.0 and reload JDT.LS!
	if r := mgr.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug"}); r.Action != toolchain.SyncInstalled {
		t.Fatalf("install java-debug = %+v", r)
	}
	bundleJar := w.refreshJavaDebugBundleCacheInBackground()
	var tree *projectTree
	app.Post(func() { tree = w.project.Get() })
	app.Settle()

	reloadDone := make(chan error, 1)
	go func() {
		_, err := w.ensureOrReloadJDTLSSession(context.Background(), tree, bundleJar)
		reloadDone <- err
	}()
	app.WaitUntil(8*time.Second, func() bool {
		select {
		case err := <-reloadDone:
			if err != nil {
				t.Errorf("reload failed: %v", err)
			}
			return true
		default:
			return false
		}
	})

	// New JDT.LS instance (with java-debug bundle) MUST receive didOpen with unsavedText!
	app.WaitUntil(5*time.Second, func() bool {
		data, err := os.ReadFile(openLog)
		if err != nil {
			return false
		}
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			var ev struct {
				Bundles []string `json:"bundles"`
				URI     string   `json:"uri"`
				Text    string   `json:"text"`
			}
			if json.Unmarshal([]byte(line), &ev) == nil && len(ev.Bundles) > 0 && strings.Contains(ev.Text, "UNSAVED_BUFFER_EDIT") {
				return true
			}
		}
		return false
	})
}

// TestRuffOnlyExplicitEmptyServerSetAndBiomeMultiLanguageIsolation verifies P2-e and P2-f:
//   - P2-e: When NO primary Python server is installed (Ruff-only setup), opening
//     sub-a/app.py (with sub-a/ruff.toml) and unmarked sub-b/other.py explicitly
//     registers an empty server set []string{} for sub-b/other.py so Ruff NEVER
//     receives didOpen/didChange/didSave and PublishDiagnostics from Ruff for
//     sub-b/other.py are dropped.
//   - P2-f: Opening sub-a/app.ts (with sub-a/biome.json) and unmarked sub-b/other.js
//     keeps shared multi-language Biome running (NO shutdown!) while sub-a/app.ts
//     stays open, and Biome NEVER receives sub-b/other.js.
func TestRuffOnlyExplicitEmptyServerSetAndBiomeMultiLanguageIsolation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock LSP servers")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required for mock LSP servers")
	}

	writeRecordingLSP := func(dir, binName, logFile string) {
		pyScript := filepath.Join(dir, binName+"_rec.py")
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
		if err := os.WriteFile(filepath.Join(dir, binName), []byte(fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo '%s 1.0.0'; exit 0; fi\nexec '%s' '%s' \"$@\"\n", binName, pyBin, pyScript)), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	hasEvent := func(logPath, method, suffix string) bool {
		data, err := os.ReadFile(logPath)
		if err != nil {
			return false
		}
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			var ev struct {
				Method string `json:"method"`
				URI    string `json:"uri"`
			}
			if json.Unmarshal([]byte(line), &ev) == nil && ev.Method == method && strings.HasSuffix(ev.URI, suffix) {
				return true
			}
		}
		return false
	}

	t.Run("ruff-only-explicit-empty-server-set-blocks-unmarked-sibling", func(t *testing.T) {
		root, _ := filepath.EvalSymlinks(t.TempDir())
		writeSearchFixture(t, root, "sub-a/ruff.toml", "line-length = 100\n")
		writeSearchFixture(t, root, "sub-a/app.py", "x = 1\n")
		writeSearchFixture(t, root, "sub-b/other.py", "y = 2\n")

		ruffLog := filepath.Join(t.TempDir(), "ruff.jsonl")
		mgr := toolchain.NewManager(t.TempDir(), toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))
		// Install ONLY Ruff (NO basedpyright / pyright / pylsp!).
		ruffDir := filepath.Join(mgr.ToolsDir(), "ruff", "0.9.0")
		if err := os.MkdirAll(ruffDir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeRecordingLSP(ruffDir, "ruff", ruffLog)
		if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "ruff", "state.json"), []byte(`{"toolId":"ruff","activeVersion":"0.9.0","activeBinary":"ruff"}`), 0o600); err != nil {
			t.Fatal(err)
		}

		app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
			w.autoToolSyncForTest = false
			w.setProjectTrust(root, true, false)
		})
		app.Post(func() { w.openProject(root) })
		app.WaitFor("id:folder-entries >> text:sub-a", uiWait)

		app.Post(func() { w.openFile(w.project.Get().root, "sub-a/app.py", false) })
		app.WaitUntil(5*time.Second, func() bool {
			return hasEvent(ruffLog, "textDocument/didOpen", "/sub-a/app.py")
		})

		// Open unmarked sub-b/other.py (0 active servers!) and edit it.
		app.Post(func() { w.openFile(w.project.Get().root, "sub-b/other.py", false) })
		app.WaitUntil(5*time.Second, func() bool {
			return readOnUI(app, func() bool {
				b := w.active.Get()
				return b != nil && b.path.Get() == "sub-b/other.py"
			})
		})
		app.Settle()

		// Directly exercise DidChange + PublishDiagnostics for sub-b/other.py:
		// because []string{} was explicitly registered, BOTH must ignore Ruff!
		var uriB string
		var router *lsp.Router
		app.Post(func() {
			tree := w.project.Get()
			uriB = w.lspDocumentURI(tree, "sub-b/other.py")
			router = tree.lsp.router
		})
		app.Settle()
		time.Sleep(150 * time.Millisecond)

		_ = router.DidChange(context.Background(), uriB, "python", 2, "y = 3\n")
		router.PublishDiagnostics("ruff", lsp.PublishDiagnosticsParams{
			URI:         uriB,
			Diagnostics: []lsp.Diagnostic{{Message: "should-be-blocked"}},
		})
		time.Sleep(100 * time.Millisecond)

		if hasEvent(ruffLog, "textDocument/didOpen", "/sub-b/other.py") || hasEvent(ruffLog, "textDocument/didChange", "/sub-b/other.py") {
			data, _ := os.ReadFile(ruffLog)
			t.Fatalf("Ruff leaked events for unmarked sub-b/other.py in Ruff-only setup: %s", string(data))
		}
		if diags := router.DiagnosticsForURI(uriB); len(diags) != 0 {
			t.Fatalf("Router accepted Ruff diagnostics for unmarked sub-b/other.py: %+v", diags)
		}
	})

	t.Run("biome-shared-across-ts-and-js-stays-running-when-unmarked-js-opens", func(t *testing.T) {
		root, _ := filepath.EvalSymlinks(t.TempDir())
		writeSearchFixture(t, root, "sub-a/biome.json", "{}\n")
		writeSearchFixture(t, root, "sub-a/app.ts", "export const x: number = 1;\n")
		writeSearchFixture(t, root, "sub-b/other.js", "export const y = 2;\n")

		biomeLog := filepath.Join(t.TempDir(), "biome.jsonl")
		mgr := toolchain.NewManager(t.TempDir(), toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))
		biomeDir := filepath.Join(mgr.ToolsDir(), "biome", "1.9.4")
		if err := os.MkdirAll(biomeDir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeRecordingLSP(biomeDir, "biome", biomeLog)
		if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "biome", "state.json"), []byte(`{"toolId":"biome","activeVersion":"1.9.4","activeBinary":"biome"}`), 0o600); err != nil {
			t.Fatal(err)
		}

		app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
			w.autoToolSyncForTest = false
			w.setProjectTrust(root, true, false)
		})
		app.Post(func() { w.openProject(root) })
		app.WaitFor("id:folder-entries >> text:sub-a", uiWait)

		// Open sub-a/app.ts (activates Biome).
		app.Post(func() { w.openFile(w.project.Get().root, "sub-a/app.ts", false) })
		app.WaitUntil(5*time.Second, func() bool {
			return hasEvent(biomeLog, "textDocument/didOpen", "/sub-a/app.ts")
		})

		// Now open unmarked sub-b/other.js (different language "javascript", NO biome.json).
		app.Post(func() { w.openFile(w.project.Get().root, "sub-b/other.js", false) })
		app.WaitUntil(5*time.Second, func() bool {
			return readOnUI(app, func() bool {
				b := w.active.Get()
				return b != nil && b.path.Get() == "sub-b/other.js"
			})
		})
		app.Settle()
		time.Sleep(200 * time.Millisecond)

		// Biome MUST still be registered & running, MUST NOT have received shutdown,
		// and MUST NOT have received didOpen for sub-b/other.js!
		if !readOnUI(app, func() bool {
			s := w.project.Get().lsp.router.Session("biome")
			if s == nil {
				return false
			}
			st, _ := s.State()
			return st == lsp.StateRunning
		}) {
			data, _ := os.ReadFile(biomeLog)
			t.Fatalf("Biome session was pruned/stopped when unmarked sub-b/other.js opened! log=%s", string(data))
		}
		if hasEvent(biomeLog, "shutdown", "") {
			data, _ := os.ReadFile(biomeLog)
			t.Fatalf("Biome wrongly received shutdown while sub-a/app.ts remained open! log=%s", string(data))
		}
		if hasEvent(biomeLog, "textDocument/didOpen", "/sub-b/other.js") {
			data, _ := os.ReadFile(biomeLog)
			t.Fatalf("Biome wrongly received didOpen for unmarked sub-b/other.js! log=%s", string(data))
		}
	})
}

// TestAutoSyncRound6P1_01DisableJDTLSDuringColdLookupAndShutdown verifies P1-01:
// Disabling JDT.LS (a) during cold background lookup OR (b) during the 800ms
// shutdown of the old JDT.LS session MUST abort the reload cleanly so NO new
// JDT.LS session starts and NO DAP connection occurs.
func TestAutoSyncRound6P1_01DisableJDTLSDuringColdLookupAndShutdown(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock JDT.LS")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required for mock JDT.LS")
	}

	t.Run("disable-during-cold-background-lookup", func(t *testing.T) {
		root, _ := filepath.EvalSymlinks(t.TempDir())
		writeSearchFixture(t, root, "pom.xml", "<project></project>\n")
		writeSearchFixture(t, root, "Main.java", "class Main {}\n")

		startedFlag := filepath.Join(root, "jdtls-started.flag")
		jdtlsBin := filepath.Join(t.TempDir(), "jdtls")
		if err := os.WriteFile(jdtlsBin, []byte(fmt.Sprintf("#!/bin/sh\necho started > %q\nsleep 30\n", startedFlag)), 0o755); err != nil {
			t.Fatal(err)
		}

		lookupEntered := make(chan struct{}, 1)
		releaseLookup := make(chan struct{})
		mgr := toolchain.NewManager(t.TempDir(), toolchain.WithLookPath(func(name string) (string, error) {
			if name == "jdtls" {
				return jdtlsBin, nil
			}
			return "", os.ErrNotExist
		}))

		app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
			w.autoToolSyncForTest = false
			w.setProjectTrust(root, true, false)
			w.onJDTLSResolveForTest = func() {
				select {
				case lookupEntered <- struct{}{}:
				default:
				}
				<-releaseLookup
			}
		})
		app.Post(func() { w.openProject(root) })
		app.WaitFor("id:folder-entries >> text:Main.java", uiWait)

		var tree *projectTree
		app.Post(func() { tree = w.project.Get() })
		app.Settle()

		errCh := make(chan error, 1)
		go func() {
			_, err := w.startJavaDebugViaJDTLS(context.Background(), tree, "")
			errCh <- err
		}()

		app.WaitUntil(5*time.Second, func() bool {
			select {
			case <-lookupEntered:
				return true
			default:
				return false
			}
		})

		// Disable JDT.LS while cold background lookup is in progress!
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
		close(releaseLookup)

		var launchErr error
		app.WaitUntil(5*time.Second, func() bool {
			select {
			case launchErr = <-errCh:
				return true
			default:
				return false
			}
		})
		if launchErr == nil || !strings.Contains(strings.ToLower(launchErr.Error()), "disabled") {
			t.Fatalf("expected disabled error when JDT.LS disabled during cold lookup, got %v", launchErr)
		}
		if readOnUI(app, func() bool { return w.project.Get().lsp.router.Session("jdtls") != nil }) {
			t.Fatal("disabled JDT.LS should NOT be attached to router")
		}
		if _, err := os.Stat(startedFlag); err == nil {
			t.Fatal("disabled JDT.LS binary should NOT have been started")
		}
	})

	t.Run("disable-during-800ms-old-session-shutdown", func(t *testing.T) {
		root, _ := filepath.EvalSymlinks(t.TempDir())
		writeSearchFixture(t, root, "pom.xml", "<project></project>\n")
		writeSearchFixture(t, root, "Main.java", "class Main {}\n")

		shutdownEntered := filepath.Join(root, "shutdown-entered.flag")
		startCountFile := filepath.Join(root, "start-count.log")
		pyScript := filepath.Join(root, "mock_jdtls_slow_shutdown.py")
		code := fmt.Sprintf(`import json, sys, time
with open(%q, "a") as f: f.write("start\n")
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
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': {'capabilities': {}}})
    elif method == 'shutdown':
        open(%q, "w").write("entered")
        time.sleep(0.8)
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': None})
    elif method == 'exit':
        break
    elif 'id' in m:
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': None})
`, startCountFile, shutdownEntered)
		if err := os.WriteFile(pyScript, []byte(code), 0o644); err != nil {
			t.Fatal(err)
		}

		mgr := toolchain.NewManager(t.TempDir(), toolchain.WithLookPath(func(string) (string, error) {
			return "", os.ErrNotExist
		}))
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

		var tree *projectTree
		var oldSess *lsp.Session
		app.Post(func() {
			tree = w.project.Get()
			oldSess = lsp.NewSession(lsp.SessionOptions{
				Root:       root,
				Spec:       lsp.ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}, ToolID: "jdtls"},
				Executable: jdtlsBin,
				Trusted:    func() bool { return true },
			})
			tree.lsp.router.AddSession(oldSess)
			go func() { _, _ = oldSess.EnsureStarted(context.Background()) }()
		})
		app.WaitUntil(5*time.Second, func() bool {
			st, _ := oldSess.State()
			return st == lsp.StateRunning
		})

		errCh := make(chan error, 1)
		go func() {
			_, err := w.startJavaDebugViaJDTLS(context.Background(), tree, filepath.Join(root, "fake-java-debug-0.53.0.jar"))
			errCh <- err
		}()

		// Wait until old JDT.LS enters its 800ms shutdown, then disable JDT.LS!
		app.WaitUntil(5*time.Second, func() bool {
			_, err := os.Stat(shutdownEntered)
			return err == nil
		})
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

		var launchErr error
		app.WaitUntil(5*time.Second, func() bool {
			select {
			case launchErr = <-errCh:
				return true
			default:
				return false
			}
		})
		if launchErr == nil || !strings.Contains(strings.ToLower(launchErr.Error()), "disabled") {
			t.Fatalf("expected disabled error when JDT.LS disabled during shutdown, got %v", launchErr)
		}
		if readOnUI(app, func() bool { return w.project.Get().lsp.router.Session("jdtls") != nil }) {
			t.Fatal("disabled JDT.LS should NOT have been re-attached after old-session shutdown")
		}
		data, _ := os.ReadFile(startCountFile)
		if lines := strings.Split(strings.TrimSpace(string(data)), "\n"); len(lines) != 1 {
			t.Fatalf("expected ONLY 1 JDT.LS start (old session, no replacement started), got %d (%q)", len(lines), string(data))
		}
	})
}

// TestAutoSyncRound6P1_02GrandchildProcessTreeAndSharedRefProtection verifies P1-02:
// Dual-manager test where a JDT.LS launcher script spawns a grandchild that
// inherits stderr and blocks in initialize: revoking trust MUST kill the
// grandchild PID AND never release java-debug v1 ref while the child is alive,
// letting Manager B activate v2 only after the process tree actually exits.
func TestAutoSyncRound6P1_02GrandchildProcessTreeAndSharedRefProtection(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX launcher grandchild script")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}

	makeVSIX := func(ver string) ([]byte, string) {
		jar := makeRound5Zip(t, map[string][]byte{"META-INF/MANIFEST.MF": []byte("Manifest-Version: 1.0\nBundle-Version: " + ver + "\n")})
		vsix := makeRound5Zip(t, map[string][]byte{"extension/server/com.microsoft.java.debug.plugin-" + ver + ".jar": jar})
		sum := sha256.Sum256(vsix)
		return vsix, hex.EncodeToString(sum[:])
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
	grandchildPIDFile := filepath.Join(root, "grandchild.pid")
	launcher := filepath.Join(root, "jdtls-launcher.sh")
	script := fmt.Sprintf("#!/bin/sh\n'%s' -c 'import os, time; open(%q, \"w\").write(str(os.getpid())); time.sleep(30)' &\nwait\n", pyBin, grandchildPIDFile)
	if err := os.WriteFile(launcher, []byte(script), 0o755); err != nil {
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

	var grandchildPID string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(grandchildPIDFile); err == nil && strings.TrimSpace(string(b)) != "" {
			grandchildPID = strings.TrimSpace(string(b))
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if grandchildPID == "" {
		t.Fatal("grandchild never started")
	}

	// While grandchild is alive, Manager B can ONLY stage v2.
	mu.Lock()
	servedVer, servedVSIX, servedSHA = "0.53.0", vsixV2, shaV2
	mu.Unlock()
	if r := mgrB.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug", ForceCheck: true}); r.Action != toolchain.SyncStaged {
		t.Fatalf("Manager B SyncTool while grandchild alive = %+v, want SyncStaged", r)
	}

	// Revoke trust -> kills entire process group (including grandchild!), then releases v1 ref!
	sess.RevokeTrust()
	<-startDone

	if err := exec.Command("kill", "-0", grandchildPID).Run(); err == nil {
		t.Fatalf("grandchild pid=%s still alive after RevokeTrust!", grandchildPID)
	}
	if mgrB.IsVersionInUse("java-debug", "0.52.0") {
		t.Fatal("java-debug v1 ref still held after process tree exited")
	}
	if st, err := mgrB.ActivatePending("java-debug"); err != nil || st.ActiveVersion != "0.53.0" {
		t.Fatalf("Manager B failed to activate v2 after process tree exited: (%+v, %v)", st, err)
	}
}

// TestAutoSyncRound6P2_01RealLaunchUnifiedDAPNowReplaysJavaDidOpen verifies P2-01:
// Running the real `launchUnifiedDAPNow` path when `java-debug` installs late
// and reloads JDT.LS MUST replay `textDocument/didOpen` with live unsaved
// in-memory buffer text for open `Main.java`!
func TestAutoSyncRound6P2_01RealLaunchUnifiedDAPNowReplaysJavaDidOpen(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock JDT.LS/DAP")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}

	root, _ := filepath.EvalSymlinks(t.TempDir())
	writeSearchFixture(t, root, "pom.xml", "<project></project>\n")
	writeSearchFixture(t, root, "Main.java", "class Main { int v = 1; }\n")
	openLog := filepath.Join(root, "real-dap-didopen.jsonl")

	// Mock JDT.LS that ALSO implements vscode.java.startDebugSession -> loopback DAP server!
	pyScript := filepath.Join(root, "mock_jdtls_full_dap.py")
	code := fmt.Sprintf(`import json, socket, sys, threading
log_path = %q
bundles_seen = []
def read_framed(stream):
    h = {}
    while True:
        line = stream.readline()
        if not line: return None
        if line in (b'\r\n', b'\n'): break
        k, _, v = line.decode().partition(':')
        h[k.strip().lower()] = v.strip()
    n = int(h.get('content-length', '0'))
    return json.loads(stream.read(n).decode()) if n > 0 else None
def send_framed(stream, o):
    b = json.dumps(o).encode()
    stream.write(f"Content-Length: {len(b)}\r\n\r\n".encode() + b)
    stream.flush()
def serve_dap():
    srv = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    srv.bind(('127.0.0.1', 0))
    srv.listen(1)
    port = srv.getsockname()[1]
    def loop():
        conn, _ = srv.accept()
        r = conn.makefile('rb')
        w = conn.makefile('wb')
        while True:
            m = read_framed(r)
            if not m: break
            cmd = m.get('command')
            send_framed(w, {'seq': 1, 'type': 'response', 'request_seq': m['seq'], 'command': cmd, 'success': True, 'body': {}})
            if cmd == 'initialize':
                send_framed(w, {'seq': 2, 'type': 'event', 'event': 'initialized'})
            elif cmd == 'disconnect':
                break
        conn.close()
        srv.close()
    threading.Thread(target=loop, daemon=True).start()
    return port
while True:
    m = read_framed(sys.stdin.buffer)
    if not m: break
    method = m.get('method')
    if method == 'initialize':
        init_opts = (m.get('params') or {}).get('initializationOptions') or {}
        bundles_seen = init_opts.get('bundles') or []
        send_framed(sys.stdout.buffer, {'jsonrpc': '2.0', 'id': m['id'], 'result': {'capabilities': {'textDocumentSync': 1}}})
    elif method == 'textDocument/didOpen':
        td = (m.get('params') or {}).get('textDocument') or {}
        with open(log_path, "a") as f:
            f.write(json.dumps({'bundles': bundles_seen, 'uri': td.get('uri', ''), 'text': td.get('text', '')}) + "\n")
    elif method == 'workspace/executeCommand':
        port = serve_dap()
        send_framed(sys.stdout.buffer, {'jsonrpc': '2.0', 'id': m['id'], 'result': port})
    elif method == 'shutdown':
        send_framed(sys.stdout.buffer, {'jsonrpc': '2.0', 'id': m['id'], 'result': None})
    elif method == 'exit':
        break
    elif 'id' in m:
        send_framed(sys.stdout.buffer, {'jsonrpc': '2.0', 'id': m['id'], 'result': None})
`, openLog)
	if err := os.WriteFile(pyScript, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}

	jar := makeRound5Zip(t, map[string][]byte{"META-INF/MANIFEST.MF": []byte("Manifest-Version: 1.0\n")})
	vsix := makeRound5Zip(t, map[string][]byte{"extension/server/com.microsoft.java.debug.plugin-0.53.0.jar": jar})
	sum := sha256.Sum256(vsix)
	hexSum := hex.EncodeToString(sum[:])
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(vsix) }))
	defer srv.Close()
	prov := round5FuncProvider(func(_ context.Context, spec toolchain.ToolSpec) (toolchain.ReleaseInfo, error) {
		if spec.ID != "java-debug" {
			return toolchain.ReleaseInfo{}, toolchain.ErrNoReleaseProvider
		}
		return toolchain.ReleaseInfo{
			Version: "0.53.0",
			Asset:   &toolchain.ReleaseAsset{Version: "0.53.0", URL: srv.URL + "/java-debug.vsix", Format: toolchain.ArchiveVSIX, SHA256: hexSum},
		}, nil
	})

	mgr := toolchain.NewManager(t.TempDir(), toolchain.WithHTTPClient(srv.Client()), toolchain.WithAllowedDownloadHosts(srv.URL), toolchain.WithReleaseProvider(prov), toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))
	jdtlsDir := filepath.Join(mgr.ToolsDir(), "jdtls", "1.40.0")
	if err := os.MkdirAll(jdtlsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(jdtlsDir, "jdtls"), []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s' \"$@\"\n", pyBin, pyScript)), 0o755); err != nil {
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

	// Open Main.java BEFORE java-debug is installed so JDT.LS #1 starts without bundle!
	app.Post(func() { w.openFile(w.project.Get().root, "Main.java", false) })
	app.WaitUntil(5*time.Second, func() bool {
		data, _ := os.ReadFile(openLog)
		return strings.Contains(string(data), "Main.java")
	})

	// Make unsaved in-memory edit to Main.java!
	app.Post(func() {
		b := w.active.Get()
		b.text = "class Main { int v = 999; // REAL_LAUNCH_UNSAVED }\n"
		b.version.Update(func(v uint64) uint64 { return v + 1 })
	})
	app.Settle()

	// Late-install java-debug 0.53.0 AFTER JDT.LS #1 is already running without it!
	if r := mgr.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug"}); r.Action != toolchain.SyncInstalled {
		t.Fatalf("install java-debug = %+v", r)
	}

	// Now launch real `launchUnifiedDAPNow` (which reloads JDT.LS with java-debug)!
	app.Post(func() {
		w.launchUnifiedDAPNow(w.project.Get(), goRunConfig{
			ID:         "real-java-attach",
			Name:       "Java Attach",
			TypeID:     "remote-jvm",
			RemoteHost: "127.0.0.1",
			RemotePort: "5005",
		}, nil)
	})

	// New JDT.LS instance (with java-debug bundle) MUST receive didOpen with unsaved buffer text!
	app.WaitUntil(10*time.Second, func() bool {
		data, err := os.ReadFile(openLog)
		if err != nil {
			return false
		}
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			var ev struct {
				Bundles []string `json:"bundles"`
				URI     string   `json:"uri"`
				Text    string   `json:"text"`
			}
			if json.Unmarshal([]byte(line), &ev) == nil && len(ev.Bundles) > 0 && strings.Contains(ev.Text, "REAL_LAUNCH_UNSAVED") {
				return true
			}
		}
		return false
	})
}

// TestAutoSyncRound6P2_02BusyQueueNeverLeaksUnmarkedFileToRuff verifies P2-02:
// Even while tree.lsp's async ops queue is blocked/busy, opening an unmarked
// sub-b/other.py in a Ruff-only project NEVER allows concurrent DidChange or
// PublishDiagnostics from Ruff to leak into sub-b/other.py.
func TestAutoSyncRound6P2_02BusyQueueNeverLeaksUnmarkedFileToRuff(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock LSP")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}
	root, _ := filepath.EvalSymlinks(t.TempDir())
	writeSearchFixture(t, root, "sub-a/ruff.toml", "line-length = 100\n")
	writeSearchFixture(t, root, "sub-a/app.py", "x = 1\n")
	writeSearchFixture(t, root, "sub-b/other.py", "y = 2\n")

	ruffLog := filepath.Join(t.TempDir(), "ruff-busy.jsonl")
	pyScript := filepath.Join(t.TempDir(), "ruff_rec.py")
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

	app.Post(func() { w.openFile(w.project.Get().root, "sub-a/app.py", false) })
	app.WaitUntil(5*time.Second, func() bool {
		b, _ := os.ReadFile(ruffLog)
		return strings.Contains(string(b), "/sub-a/app.py")
	})

	// Block tree.lsp's async ops queue BEFORE opening unmarked sub-b/other.py!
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

	// Even BEFORE opening sub-b/other.py (unregistered URI) AND right as it opens
	// while the async queue is blocked, Ruff MUST NOT receive DidChange or publish diagnostics!
	app.Post(func() { w.openFile(w.project.Get().root, "sub-b/other.py", false) })
	app.Settle()

	_ = router.DidChange(context.Background(), uriB, "python", 2, "y = 42\n")
	router.PublishDiagnostics("ruff", lsp.PublishDiagnosticsParams{
		URI:         uriB,
		Diagnostics: []lsp.Diagnostic{{Message: "must-never-leak-during-busy-queue"}},
	})
	close(releaseQueue)
	time.Sleep(150 * time.Millisecond)

	if diags := router.DiagnosticsForURI(uriB); len(diags) != 0 {
		t.Fatalf("Ruff diagnostics leaked to unmarked sub-b/other.py during busy queue: %+v", diags)
	}
	if b, _ := os.ReadFile(ruffLog); strings.Contains(string(b), "/sub-b/other.py") {
		t.Fatalf("Ruff received event for unmarked sub-b/other.py during busy queue: %s", string(b))
	}
}

// TestAutoSyncRound6P2_03CancelAndRapidRetryWaitsForOldJDTLSTeardown verifies P2-03:
// When request #1 detaches a slow-shutting-down old JDT.LS (500ms) and cancels
// ctx1 early, a rapid retry request #2 MUST wait for the persisted project-level
// old-JDT.LS teardown to finish BEFORE attaching the replacement session!
func TestAutoSyncRound6P2_03CancelAndRapidRetryWaitsForOldJDTLSTeardown(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock JDT.LS")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}

	root, _ := filepath.EvalSymlinks(t.TempDir())
	writeSearchFixture(t, root, "pom.xml", "<project></project>\n")
	writeSearchFixture(t, root, "Main.java", "class Main {}\n")
	shutdownStarted := filepath.Join(root, "p203-shutdown-started.flag")
	shutdownFinished := filepath.Join(root, "p203-shutdown-finished.flag")

	pyScript := filepath.Join(root, "mock_jdtls_p203.py")
	code := fmt.Sprintf(`import json, sys, time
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
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': {'capabilities': {}}})
    elif method == 'shutdown':
        open(%q, "w").write("started")
        time.sleep(0.5)
        open(%q, "w").write("finished")
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': None})
    elif method == 'exit':
        break
    elif 'id' in m:
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': None})
`, shutdownStarted, shutdownFinished)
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

	var tree *projectTree
	var oldSess *lsp.Session
	app.Post(func() {
		tree = w.project.Get()
		oldSess = lsp.NewSession(lsp.SessionOptions{
			Root:       root,
			Spec:       lsp.ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}, ToolID: "jdtls"},
			Executable: jdtlsBin,
			Trusted:    func() bool { return true },
		})
		tree.lsp.router.AddSession(oldSess)
		go func() { _, _ = oldSess.EnsureStarted(context.Background()) }()
	})
	app.WaitUntil(5*time.Second, func() bool {
		st, _ := oldSess.State()
		return st == lsp.StateRunning
	})

	// Request #1 starts reload, detaches old JDT.LS, then cancels ctx1 early!
	ctx1, cancel1 := context.WithCancel(context.Background())
	req1Done := make(chan error, 1)
	go func() {
		_, err := w.ensureOrReloadJDTLSSession(ctx1, tree, filepath.Join(root, "fake-java-debug-0.53.0.jar"))
		req1Done <- err
	}()
	app.WaitUntil(5*time.Second, func() bool {
		_, err := os.Stat(shutdownStarted)
		return err == nil
	})
	cancel1()
	app.WaitUntil(5*time.Second, func() bool {
		select {
		case <-req1Done:
			return true
		default:
			return false
		}
	})

	// Rapid retry request #2 starts immediately while old JDT.LS is STILL shutting down!
	var req2FinishedBeforeOldStopped atomic.Bool
	req2Done := make(chan error, 1)
	go func() {
		_, err := w.ensureOrReloadJDTLSSession(context.Background(), tree, filepath.Join(root, "fake-java-debug-0.53.0.jar"))
		if _, statErr := os.Stat(shutdownFinished); statErr != nil {
			req2FinishedBeforeOldStopped.Store(true)
		}
		req2Done <- err
	}()
	app.WaitUntil(5*time.Second, func() bool {
		select {
		case err := <-req2Done:
			if err != nil {
				t.Errorf("rapid retry request #2 failed: %v", err)
			}
			return true
		default:
			return false
		}
	})
	if req2FinishedBeforeOldStopped.Load() {
		t.Fatal("rapid retry request #2 attached/returned BEFORE persisted old JDT.LS teardown completed!")
	}
}
