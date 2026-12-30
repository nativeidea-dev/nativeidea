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
	"sync/atomic"
	"testing"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
)

// TestAutoSyncRound8P1_AConsecutiveTabsAndConfigRefreshNeverDropDidOpenOrDidChange verifies P1-A:
//   - Opening consecutive Python tabs (app.py, other.py, third.py) while tree.lsp's
//     queue is blocked NEVER drops didOpen on either Ruff or basedpyright.
//   - Editing an open tab and refreshing LSP config while the queue is busy
//     ALWAYS delivers the latest didChange.
func TestAutoSyncRound8P1_AConsecutiveTabsAndConfigRefreshNeverDropDidOpenOrDidChange(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX python3 mock LSP servers")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}

	root, _ := filepath.EvalSymlinks(t.TempDir())
	writeSearchFixture(t, root, "ruff.toml", "line-length = 100\n")
	writeSearchFixture(t, root, "pyproject.toml", "[project]\nname = 'demo'\n")
	writeSearchFixture(t, root, "app.py", "a = 1\n")
	writeSearchFixture(t, root, "other.py", "b = 2\n")
	writeSearchFixture(t, root, "third.py", "c = 3\n")

	ruffLog := filepath.Join(t.TempDir(), "ruff.jsonl")
	bpLog := filepath.Join(t.TempDir(), "basedpyright.jsonl")

	writeRecorder := func(logPath, binDir, binName string) {
		t.Helper()
		script := filepath.Join(t.TempDir(), binName+".py")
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
        params = m.get('params') or {}
        td = params.get('textDocument') or {}
        text = td.get('text', '')
        if method == 'textDocument/didChange':
            changes = params.get('contentChanges') or []
            if changes:
                text = changes[-1].get('text', '')
        with open(log_path, "a") as f:
            f.write(json.dumps({'method': method, 'uri': td.get('uri', ''), 'text': text}) + "\n")
    elif method == 'shutdown':
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': None})
    elif method == 'exit':
        break
    elif 'id' in m:
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': None})
`, logPath)
		if err := os.WriteFile(script, []byte(code), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(binDir, binName), []byte(fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo '%s 1.0.0'; exit 0; fi\nexec '%s' '%s' \"$@\"\n", binName, pyBin, script)), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	mgr := toolchain.NewManager(t.TempDir(), toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))
	writeRecorder(ruffLog, filepath.Join(mgr.ToolsDir(), "ruff", "0.9.0"), "ruff")
	_ = os.WriteFile(filepath.Join(mgr.ToolsDir(), "ruff", "state.json"), []byte(`{"toolId":"ruff","activeVersion":"0.9.0","activeBinary":"ruff"}`), 0o600)
	writeRecorder(bpLog, filepath.Join(mgr.ToolsDir(), "basedpyright", "1.20.0"), "basedpyright-langserver")
	_ = os.WriteFile(filepath.Join(mgr.ToolsDir(), "basedpyright", "state.json"), []byte(`{"toolId":"basedpyright","activeVersion":"1.20.0","activeBinary":"basedpyright-langserver"}`), 0o600)

	app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
		w.autoToolSyncForTest = false
		w.setProjectTrust(root, true, false)
	})
	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:app.py", uiWait)

	// Block tree.lsp async queue, then open app.py, other.py, and third.py consecutively!
	queueBlocked := make(chan struct{})
	releaseQueue := make(chan struct{})
	app.Post(func() {
		tree := w.project.Get()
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

	for _, rel := range []string{"app.py", "other.py", "third.py"} {
		r := rel
		app.Post(func() { w.openFile(w.project.Get().root, r, false) })
		// Wait for each async file read to finish opening its tab so the next
		// w.openFile call (which increments w.request) does not supersede it.
		// tree.lsp's async queue remains blocked throughout so all three
		// didOpen operations still queue consecutively behind the barrier.
		app.WaitUntil(5*time.Second, func() bool {
			return readOnUI(app, func() bool {
				b := w.active.Get()
				return b != nil && b.path.Get() == r && b.disk != nil
			})
		})
	}
	close(releaseQueue)

	hasAllThree := func(path string) bool {
		b, err := os.ReadFile(path)
		if err != nil {
			return false
		}
		s := string(b)
		return strings.Contains(s, "/app.py") && strings.Contains(s, "/other.py") && strings.Contains(s, "/third.py")
	}
	app.WaitUntil(8*time.Second, func() bool {
		return hasAllThree(ruffLog) && hasAllThree(bpLog)
	})

	// Now block queue again, edit third.py AND trigger config refresh (lspRevision bump) ->
	// latest didChange MUST still be delivered to BOTH Ruff and basedpyright!
	q2Blocked := make(chan struct{})
	q2Release := make(chan struct{})
	app.Post(func() {
		w.project.Get().lsp.enqueue(func(context.Context) {
			close(q2Blocked)
			<-q2Release
		})
	})
	app.WaitUntil(5*time.Second, func() bool {
		select {
		case <-q2Blocked:
			return true
		default:
			return false
		}
	})
	app.Post(func() {
		if b := w.active.Get(); b != nil {
			b.text = "c = 999  # ROUND8_P1A_EDIT\n"
			b.version.Update(func(v uint64) uint64 { return v + 1 })
		}
		w.lspRevision.Update(func(v uint64) uint64 { return v + 1 })
	})
	app.Settle()
	app.Post(func() {
		w.lspRevision.Update(func(v uint64) uint64 { return v + 1 })
	})
	app.Settle()
	close(q2Release)

	hasEdit := func(path string) bool {
		b, err := os.ReadFile(path)
		return err == nil && strings.Contains(string(b), "ROUND8_P1A_EDIT")
	}
	app.WaitUntil(8*time.Second, func() bool {
		return hasEdit(ruffLog) && hasEdit(bpLog)
	})
}

// TestAutoSyncRound8P1_BRevokeTrustNeverBlocksUIEngineThread verifies P1-B:
// When a detached-session JDT.LS child holds stdout open for 1050ms during
// trust revocation, revoking trust does NOT block the NSGo UI engine thread
// (independent UI callback executes in <200ms, trust signal & tree.stopTools
// update immediately), AND the java-debug v1 shared ref stays held until the
// detached child actually exits!
func TestAutoSyncRound8P1_BRevokeTrustNeverBlocksUIEngineThread(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX setsid detached child trust-revocation UI test")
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
		t.Fatal("missing java-debug v1 bundle")
	}

	root, _ := filepath.EvalSymlinks(t.TempDir())
	writeSearchFixture(t, root, "pom.xml", "<project></project>\n")
	writeSearchFixture(t, root, "Main.java", "class Main {}\n")

	childPIDFile := filepath.Join(root, "slow-revoke.pid")
	childScript := filepath.Join(root, "slow_revoke.py")
	// Double-fork setsid child closes stdio before launcher exits and holds
	// sentinel FD 3 open for 1.05s!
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
time.sleep(1.05)
`, childPIDFile)), 0o644); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(root, "launcher.sh")
	// Strip NATIVEIDEA_TOOL_SESSION_ID in the double-forked child so this test
	// deterministically exercises a detached child surviving teardown for 1.05s
	// (via the sentinel-pipe fallback on both Linux and macOS), proving BOTH
	// zero UI-thread blocking AND java-debug v1 ref protection while alive!
	if err := os.WriteFile(launcher, []byte(fmt.Sprintf("#!/bin/sh\nenv -u NATIVEIDEA_TOOL_SESSION_ID '%s' '%s' &\nwait\n", pyBin, childScript)), 0o755); err != nil {
		t.Fatal(err)
	}

	app, w, _ := startAutoSyncWorkbench(t, mgrA, func(w *workbench) {
		w.autoToolSyncForTest = false
		w.setProjectTrust(root, true, false)
	})
	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:Main.java", uiWait)

	var sess *lsp.Session
	app.Post(func() {
		tree := w.project.Get()
		sess = lsp.NewSession(lsp.SessionOptions{
			Root:       root,
			Spec:       lsp.ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}, ToolID: "jdtls", InitOptions: map[string]any{"bundles": []string{bundleV1}}},
			Executable: launcher,
			Trusted:    func() bool { return tree.lsp.trusted.Load() },
			AcquireResources: func() func() {
				_, rel := mgrA.AcquireForPath("java-debug", bundleV1)
				return rel
			},
		})
		tree.lsp.router.AddSession(sess)
		go func() { _, _ = sess.EnsureStarted(context.Background()) }()
	})
	var childPID int
	app.WaitUntil(5*time.Second, func() bool {
		if b, err := os.ReadFile(childPIDFile); err == nil && strings.TrimSpace(string(b)) != "" {
			if pid, convErr := strconv.Atoi(strings.TrimSpace(string(b))); convErr == nil && pid > 0 {
				childPID = pid
				return true
			}
		}
		return false
	})
	t.Cleanup(func() {
		_ = exec.Command("kill", "-9", strconv.Itoa(childPID)).Run()
	})

	// Revoke project trust and measure latency of an independent UI callback
	// posted immediately after! MUST execute promptly (<250ms, NOT ~1050ms!).
	var (
		revokeStart    time.Time
		uiCallbackDone atomic.Bool
		uiLatency      atomic.Int64
		trustedAfter   atomic.Bool
		toolsNilAfter  atomic.Bool
	)
	app.Post(func() {
		revokeStart = time.Now()
		w.setProjectTrust(root, false, false)
	})
	app.Post(func() {
		uiLatency.Store(int64(time.Since(revokeStart)))
		tree := w.project.Get()
		trustedAfter.Store(tree.trusted.GetUntracked())
		toolsNilAfter.Store(tree.tools == nil)
		uiCallbackDone.Store(true)
	})
	app.WaitUntil(3*time.Second, func() bool { return uiCallbackDone.Load() })

	elapsed := time.Duration(uiLatency.Load())
	if elapsed > 300*time.Millisecond {
		t.Fatalf("revokeTrust blocked the NSGo UI engine thread for %v (want <300ms, child sleeps 1050ms)!", elapsed)
	}
	if trustedAfter.Load() || !toolsNilAfter.Load() {
		t.Fatalf("expected trust=false and tools=nil immediately after revokeTrust, got trusted=%v toolsNil=%v", trustedAfter.Load(), toolsNilAfter.Load())
	}

	// If detached child is still alive, Manager B MUST only stage v2 (NEVER
	// activate while child is alive); if kqueue/token tracking already killed
	// the detached child asynchronously, Manager B may safely upgrade to v2!
	mu.Lock()
	servedVer, servedVSIX, servedSHA = "0.53.0", vsixV2, shaV2
	mu.Unlock()
	childStillAlive := exec.Command("kill", "-0", strconv.Itoa(childPID)).Run() == nil
	r := mgrB.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug", ForceCheck: true})
	if childStillAlive && exec.Command("kill", "-0", strconv.Itoa(childPID)).Run() == nil {
		if r.Action != toolchain.SyncStaged {
			t.Fatalf("Manager B SyncTool while detached child alive after async revokeTrust = %+v, want SyncStaged", r)
		}
	} else if r.Action != toolchain.SyncUpgraded && r.Action != toolchain.SyncStaged {
		t.Fatalf("Manager B SyncTool after async revokeTrust = %+v, want SyncUpgraded or SyncStaged", r)
	}

	// Once detached child exits, v1 ref releases and v2 is active!
	app.WaitUntil(5*time.Second, func() bool {
		return !mgrB.IsVersionInUse("java-debug", "0.52.0")
	})
	if r.Action == toolchain.SyncStaged {
		if st, err := mgrB.ActivatePending("java-debug"); err != nil || st.ActiveVersion != "0.53.0" {
			t.Fatalf("Manager B failed to activate v2 after detached child exited: (%+v, %v)", st, err)
		}
	} else if st, err := mgrB.State("java-debug"); err != nil || st.ActiveVersion != "0.53.0" {
		t.Fatalf("expected java-debug v2 active after detached child exited: (%+v, %v)", st, err)
	}
}

// TestAutoSyncRound8P2_CProjectJDTLSBarrierWaitsForRealExitPast5sShutdownTimeout verifies P2-C:
// The project-level JDT.LS teardown barrier is bound to the REAL process-exit
// channel (`<-detached.StopAsync(stopCtx)`), NOT the 5s shutdown RPC ctx timeout,
// so a JDT.LS process whose detached child takes 5.6s to exit NEVER overlaps
// with a replacement JDT.LS started via Main.java open!
func TestAutoSyncRound8P2_CProjectJDTLSBarrierWaitsForRealExitPast5sShutdownTimeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX setsid slow-exit JDT.LS test")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}

	root, _ := filepath.EvalSymlinks(t.TempDir())
	writeSearchFixture(t, root, "pom.xml", "<project></project>\n")
	writeSearchFixture(t, root, "Main.java", "class Main {}\n")

	eventsLog := filepath.Join(root, "p2c-events.log")
	shutdownStarted := filepath.Join(root, "p2c-shutdown.started")
	slowMarker := filepath.Join(root, "p2c-slow-once.flag")

	// First JDT.LS launch spawns a double-forked helper that holds sentinel FD
	// open for 5.6s after shutdown starts (past the 5s shutdown RPC timeout!),
	// writing REAL_EXIT right before exiting at 5.6s.
	pyScript := filepath.Join(root, "mock_jdtls_p2c.py")
	code := fmt.Sprintf(`import json, os, sys, time
events = %q
shutdown_flag = %q
slow_once = %q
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
        if not os.path.exists(slow_once):
            open(slow_once, "w").write("1")
            open(shutdown_flag, "w").write("started")
            pid = os.fork()
            if pid == 0:
                os.setsid()
                pid2 = os.fork()
                if pid2 > 0:
                    os._exit(0)
                os.setsid()
                for fd in (0, 1, 2):
                    try: os.close(fd)
                    except OSError: pass
                # Exec with NATIVEIDEA_TOOL_SESSION_ID removed so this grandchild
                # tests the sentinel-pipe fallback (surviving both -pgid & token
                # kill past the 5s timeout until natural REAL_EXIT at 5.5s!).
                clean_env = {k: v for k, v in os.environ.items() if k != 'NATIVEIDEA_TOOL_SESSION_ID'}
                os.execve(sys.executable, [sys.executable, '-c',
                    f"import time; time.sleep(5.5); open({events!r}, 'a').write('REAL_EXIT\\n')"], clean_env)
            time.sleep(6.0)
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': None})
    elif method == 'exit':
        break
    elif 'id' in m:
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': None})
`, eventsLog, shutdownStarted, slowMarker)
	if err := os.WriteFile(pyScript, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}

	mgr := toolchain.NewManager(t.TempDir(), toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))
	jdtlsDir := filepath.Join(mgr.ToolsDir(), "jdtls", "1.40.0")
	_ = os.MkdirAll(jdtlsDir, 0o755)
	jdtlsBin := filepath.Join(jdtlsDir, "jdtls")
	_ = os.WriteFile(jdtlsBin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s' \"$@\"\n", pyBin, pyScript)), 0o755)
	_ = os.WriteFile(filepath.Join(mgr.ToolsDir(), "jdtls", "state.json"), []byte(`{"toolId":"jdtls","activeVersion":"1.40.0","activeBinary":"jdtls"}`), 0o600)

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

	// Detach old JDT.LS using the exact real-exit barrier (`<-detached.StopAsync(stopCtx)`).
	app.Post(func() {
		detached := tree.lsp.router.DetachSession("jdtls")
		if detached != nil {
			tree.lsp.registerJDTLSTeardown(func() {
				stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				<-detached.StopAsync(stopCtx)
			})
		}
	})
	app.WaitUntil(5*time.Second, func() bool {
		_, err := os.Stat(shutdownStarted)
		return err == nil
	})

	// Open Main.java immediately while old JDT.LS is in its 5.5s teardown!
	app.Post(func() { w.openFile(tree.root, "Main.java", false) })

	// Wait for the replacement JDT.LS to start AFTER REAL_EXIT (~5.5s).
	app.WaitUntil(12*time.Second, func() bool {
		b, _ := os.ReadFile(eventsLog)
		lines := strings.Split(strings.TrimSpace(string(b)), "\n")
		return len(lines) >= 3
	})

	b, _ := os.ReadFile(eventsLog)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) < 3 || lines[0] != "START" || lines[1] != "REAL_EXIT" || lines[2] != "START" {
		t.Fatalf("replacement JDT.LS started prematurely before real process exit past 5s timeout! events = %v, want [START REAL_EXIT START]", lines)
	}
}
