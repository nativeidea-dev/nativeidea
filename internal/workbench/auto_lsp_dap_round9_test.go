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
	"sync/atomic"
	"testing"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
)

// TestAutoSyncRound9P1_01CloseReopenEditWhileQueueBusyDeliversLatest verifies P1-01:
// Open other.py -> edit to rev 5 -> block tree.lsp queue -> close other.py and
// immediately reopen other.py (new buffer starting at rev 1 -> edit to rev 2 `y = 555`) ->
// unblock queue -> BOTH Ruff and basedpyright MUST receive didClose + didOpen
// and reflect `y = 555` (zero ErrStaleResult, zero dropped updates!).
func TestAutoSyncRound9P1_01CloseReopenEditWhileQueueBusyDeliversLatest(t *testing.T) {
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
	writeSearchFixture(t, root, "other.py", "y = 1\n")

	ruffLog := filepath.Join(t.TempDir(), "ruff-p101.jsonl")
	bpLog := filepath.Join(t.TempDir(), "bp-p101.jsonl")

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
    elif method in ('textDocument/didOpen', 'textDocument/didChange', 'textDocument/didClose'):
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
		_ = os.WriteFile(script, []byte(code), 0o644)
		_ = os.MkdirAll(binDir, 0o755)
		_ = os.WriteFile(filepath.Join(binDir, binName), []byte(fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo '%s 1.0.0'; exit 0; fi\nexec '%s' '%s' \"$@\"\n", binName, pyBin, script)), 0o755)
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
	app.WaitFor("id:folder-entries >> text:other.py", uiWait)

	// 1. Open other.py, wait for async load, then bump to rev 5.
	app.Post(func() {
		w.openFile(w.project.Get().root, "other.py", false)
	})
	app.WaitUntil(5*time.Second, func() bool {
		b := w.active.Get()
		return b != nil && b.path.Get() == "other.py" && b.disk != nil
	})
	app.Post(func() {
		if b := w.active.Get(); b != nil {
			b.text = "y = 5  # REV5\n"
			b.version.Set(5)
		}
	})
	hasText := func(path, needle string) bool {
		b, err := os.ReadFile(path)
		return err == nil && strings.Contains(string(b), needle)
	}
	app.WaitUntil(8*time.Second, func() bool {
		return hasText(ruffLog, "REV5") && hasText(bpLog, "REV5")
	})

	// 2. Block tree.lsp queue, close other.py, immediately reopen other.py (new
	// buffer at rev 1 -> edit to rev 2 `y = 555`!), then drain queue!
	qBlocked := make(chan struct{})
	qRelease := make(chan struct{})
	app.Post(func() {
		w.project.Get().lsp.enqueue(func(context.Context) {
			close(qBlocked)
			<-qRelease
		})
	})
	app.WaitUntil(5*time.Second, func() bool {
		select {
		case <-qBlocked:
			return true
		default:
			return false
		}
	})

	app.Post(func() {
		if b := w.active.Get(); b != nil {
			w.removeTabs([]*buffer{b})
		}
	})
	app.Settle()
	app.Post(func() {
		w.openFile(w.project.Get().root, "other.py", false)
	})
	app.WaitUntil(5*time.Second, func() bool {
		b := w.active.Get()
		return b != nil && b.path.Get() == "other.py" && b.disk != nil
	})
	app.Post(func() {
		if b := w.active.Get(); b != nil {
			b.text = "y = 555  # REOPENED_REV2\n"
			b.version.Set(2)
		}
	})
	app.Settle()
	close(qRelease)

	// BOTH servers MUST receive didClose + didOpen and reflect `y = 555`!
	hasReopen := func(path string) bool {
		b, err := os.ReadFile(path)
		if err != nil {
			return false
		}
		var sawClose, saw555 bool
		for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			var ev struct {
				Method string `json:"method"`
				Text   string `json:"text"`
			}
			if json.Unmarshal([]byte(line), &ev) == nil {
				if ev.Method == "textDocument/didClose" {
					sawClose = true
				}
				if sawClose && strings.Contains(ev.Text, "y = 555") {
					saw555 = true
				}
			}
		}
		return sawClose && saw555
	}
	app.WaitUntil(8*time.Second, func() bool {
		return hasReopen(ruffLog) && hasReopen(bpLog)
	})
}

// TestAutoSyncRound9P1_02RetrustReusedSessionResumesDidOpenAndDiagnostics verifies P1-02:
// Revoking project trust and then re-trusting the same project (reusing the
// exact same Session instances without calling AddSession!) restores router
// diagnostics delivery AND re-sends didOpen for both (a) Ruff-only and
// (b) Ruff + basedpyright setups.
func TestAutoSyncRound9P1_02RetrustReusedSessionResumesDidOpenAndDiagnostics(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX python3 mock LSP servers")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}

	runCase := func(t *testing.T, withPrimary bool) {
		t.Helper()
		root, _ := filepath.EvalSymlinks(t.TempDir())
		writeSearchFixture(t, root, "ruff.toml", "line-length = 100\n")
		writeSearchFixture(t, root, "pyproject.toml", "[project]\nname = 'demo'\n")
		writeSearchFixture(t, root, "app.py", "x = 1\n")

		ruffLog := filepath.Join(t.TempDir(), "ruff-retrust.jsonl")
		bpLog := filepath.Join(t.TempDir(), "bp-retrust.jsonl")

		writeDiagLSP := func(logPath, binDir, binName, diagTag string) {
			t.Helper()
			script := filepath.Join(t.TempDir(), binName+".py")
			code := fmt.Sprintf(`import json, sys
log_path = %q
diag_tag = %q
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
    elif method == 'textDocument/didOpen':
        td = (m.get('params') or {}).get('textDocument') or {}
        uri = td.get('uri', '')
        with open(log_path, "a") as f:
            f.write(uri + "\n")
        send_lsp({
            'jsonrpc': '2.0',
            'method': 'textDocument/publishDiagnostics',
            'params': {
                'uri': uri,
                'diagnostics': [{'range': {'start': {'line': 0, 'character': 0}, 'end': {'line': 0, 'character': 1}}, 'severity': 2, 'message': diag_tag}],
            },
        })
    elif method == 'shutdown':
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': None})
    elif method == 'exit':
        break
    elif 'id' in m:
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': None})
`, logPath, diagTag)
			_ = os.WriteFile(script, []byte(code), 0o644)
			_ = os.MkdirAll(binDir, 0o755)
			_ = os.WriteFile(filepath.Join(binDir, binName), []byte(fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo '%s 1.0.0'; exit 0; fi\nexec '%s' '%s' \"$@\"\n", binName, pyBin, script)), 0o755)
		}

		mgr := toolchain.NewManager(t.TempDir(), toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))
		writeDiagLSP(ruffLog, filepath.Join(mgr.ToolsDir(), "ruff", "0.9.0"), "ruff", "RUFF_DIAG")
		_ = os.WriteFile(filepath.Join(mgr.ToolsDir(), "ruff", "state.json"), []byte(`{"toolId":"ruff","activeVersion":"0.9.0","activeBinary":"ruff"}`), 0o600)
		if withPrimary {
			writeDiagLSP(bpLog, filepath.Join(mgr.ToolsDir(), "basedpyright", "1.20.0"), "basedpyright-langserver", "BP_DIAG")
			_ = os.WriteFile(filepath.Join(mgr.ToolsDir(), "basedpyright", "state.json"), []byte(`{"toolId":"basedpyright","activeVersion":"1.20.0","activeBinary":"basedpyright-langserver"}`), 0o600)
		}

		app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
			w.autoToolSyncForTest = false
			w.setProjectTrust(root, true, false)
		})
		app.Post(func() { w.openProject(root) })
		app.WaitFor("id:folder-entries >> text:app.py", uiWait)

		app.Post(func() { w.openFile(w.project.Get().root, "app.py", false) })
		var uriApp string
		var ruffSessBefore, bpSessBefore *lsp.Session
		app.WaitUntil(8*time.Second, func() bool {
			return readOnUI(app, func() bool {
				tree := w.project.Get()
				uriApp = w.lspDocumentURI(tree, "app.py")
				ruffSessBefore = tree.lsp.router.Session("ruff")
				bpSessBefore = tree.lsp.router.Session("basedpyright")
				diags := tree.lsp.router.DiagnosticsForURI(uriApp)
				hasRuff := false
				hasBP := !withPrimary
				for _, d := range diags {
					if d.Message == "RUFF_DIAG" {
						hasRuff = true
					}
					if d.Message == "BP_DIAG" {
						hasBP = true
					}
				}
				return hasRuff && hasBP && ruffSessBefore != nil && (!withPrimary || bpSessBefore != nil)
			})
		})

		// Revoke trust -> diagnostics cleared!
		app.Post(func() { w.setProjectTrust(root, false, false) })
		app.WaitUntil(5*time.Second, func() bool {
			return readOnUI(app, func() bool {
				tree := w.project.Get()
				return !tree.trusted.GetUntracked() && len(tree.lsp.router.DiagnosticsForURI(uriApp)) == 0
			})
		})

		// Clear logs so we prove fresh didOpen occurs after re-trust!
		_ = os.WriteFile(ruffLog, nil, 0o644)
		if withPrimary {
			_ = os.WriteFile(bpLog, nil, 0o644)
		}

		// Re-trust same project (same Session instances reused!) -> MUST receive new didOpen & diagnostics!
		app.Post(func() { w.setProjectTrust(root, true, false) })
		app.WaitUntil(8*time.Second, func() bool {
			return readOnUI(app, func() bool {
				tree := w.project.Get()
				diags := tree.lsp.router.DiagnosticsForURI(uriApp)
				hasRuff := false
				hasBP := !withPrimary
				for _, d := range diags {
					if d.Message == "RUFF_DIAG" {
						hasRuff = true
					}
					if d.Message == "BP_DIAG" {
						hasBP = true
					}
				}
				return hasRuff && hasBP
			})
		})

		// Confirm same Session instance was reused AND received fresh didOpen!
		reused := readOnUI(app, func() bool {
			tree := w.project.Get()
			return tree.lsp.router.Session("ruff") == ruffSessBefore && (!withPrimary || tree.lsp.router.Session("basedpyright") == bpSessBefore)
		})
		if !reused {
			t.Fatal("expected existing Session instance(s) to be reused on re-trust")
		}
		if b, _ := os.ReadFile(ruffLog); !strings.Contains(string(b), "/app.py") {
			t.Fatalf("Ruff did not receive fresh didOpen after re-trust: %q", string(b))
		}
		if withPrimary {
			if b, _ := os.ReadFile(bpLog); !strings.Contains(string(b), "/app.py") {
				t.Fatalf("basedpyright did not receive fresh didOpen after re-trust: %q", string(b))
			}
		}
	}

	t.Run("ruff-only", func(t *testing.T) { runCase(t, false) })
	t.Run("ruff-and-primary", func(t *testing.T) { runCase(t, true) })
}

// TestAutoSyncRound9P2_01TabCloseSynchronouslyWithdrawsRoutingAndTrackedDocs verifies P2-01:
// Closing a tab (other.py) immediately and synchronously withdraws its allowed
// server set & tracked docs on the router so late diagnostics are rejected and
// an in-flight Ruff initialize never delivers didOpen for the closed tab!
func TestAutoSyncRound9P2_01TabCloseSynchronouslyWithdrawsRoutingAndTrackedDocs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX python3 mock Ruff LSP")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}

	root, _ := filepath.EvalSymlinks(t.TempDir())
	writeSearchFixture(t, root, "ruff.toml", "line-length = 100\n")
	writeSearchFixture(t, root, "app.py", "a = 1\n")
	writeSearchFixture(t, root, "other.py", "b = 2\n")

	initEntered := filepath.Join(root, "ruff-init.entered")
	releaseInit := filepath.Join(root, "ruff-init.release")
	ruffLog := filepath.Join(t.TempDir(), "ruff-p201.jsonl")
	script := filepath.Join(t.TempDir(), "ruff_p201.py")
	code := fmt.Sprintf(`import json, os, sys, time
init_entered = %q
release_init = %q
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
        open(init_entered, "w").write("1")
        deadline = time.time() + 10.0
        while time.time() < deadline and not os.path.exists(release_init):
            time.sleep(0.02)
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': {'capabilities': {'textDocumentSync': 1}}})
    elif method in ('textDocument/didOpen', 'textDocument/didClose'):
        td = (m.get('params') or {}).get('textDocument') or {}
        with open(log_path, "a") as f:
            f.write(method + ":" + td.get('uri', '') + "\n")
    elif method == 'shutdown':
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': None})
    elif method == 'exit':
        break
    elif 'id' in m:
        send_lsp({'jsonrpc': '2.0', 'id': m['id'], 'result': None})
`, initEntered, releaseInit, ruffLog)
	_ = os.WriteFile(script, []byte(code), 0o644)

	mgr := toolchain.NewManager(t.TempDir(), toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))
	ruffDir := filepath.Join(mgr.ToolsDir(), "ruff", "0.9.0")
	_ = os.MkdirAll(ruffDir, 0o755)
	_ = os.WriteFile(filepath.Join(ruffDir, "ruff"), []byte(fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'ruff 0.9.0'; exit 0; fi\nexec '%s' '%s' \"$@\"\n", pyBin, script)), 0o755)
	_ = os.WriteFile(filepath.Join(mgr.ToolsDir(), "ruff", "state.json"), []byte(`{"toolId":"ruff","activeVersion":"0.9.0","activeBinary":"ruff"}`), 0o600)

	app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
		w.autoToolSyncForTest = false
		w.setProjectTrust(root, true, false)
	})
	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:other.py", uiWait)

	// Open app.py first (wait for tab load so w.request doesn't cancel it!),
	// then open other.py while Ruff blocks mid-initialize!
	app.Post(func() {
		w.openFile(w.project.Get().root, "app.py", false)
	})
	app.WaitUntil(5*time.Second, func() bool {
		b := w.active.Get()
		return b != nil && b.path.Get() == "app.py" && b.disk != nil
	})
	app.Post(func() {
		w.openFile(w.project.Get().root, "other.py", false)
	})
	app.WaitUntil(5*time.Second, func() bool {
		b := w.active.Get()
		return b != nil && b.path.Get() == "other.py" && b.disk != nil
	})
	app.WaitUntil(5*time.Second, func() bool {
		_, err := os.Stat(initEntered)
		return err == nil
	})

	// Close other.py while Ruff initialize is STILL in flight!
	var uriOther string
	var router *lsp.Router
	app.Post(func() {
		tree := w.project.Get()
		router = tree.lsp.router
		uriOther = w.lspDocumentURI(tree, "other.py")
		if b := w.active.Get(); b != nil && b.path.Get() == "other.py" {
			w.removeTabs([]*buffer{b})
		}
	})
	app.Settle()

	// Synchronously withdrawn: allowed == false and late diagnostics rejected!
	if router.IsServerAllowedForDocument(uriOther, "ruff") {
		t.Fatal("other.py was still allowed on Ruff immediately after tab close!")
	}
	router.PublishDiagnostics("ruff", lsp.PublishDiagnosticsParams{
		URI:         uriOther,
		Diagnostics: []lsp.Diagnostic{{Message: "closed-tab-diag-must-be-rejected"}},
	})
	if diags := router.DiagnosticsForURI(uriOther); len(diags) != 0 {
		t.Fatalf("closed tab accepted late Ruff diagnostics: %+v", diags)
	}

	// Unblock Ruff initialize -> Ruff receives app.py ONLY, NEVER didOpen/didClose for closed other.py!
	_ = os.WriteFile(releaseInit, []byte("go"), 0o644)
	app.WaitUntil(5*time.Second, func() bool {
		b, _ := os.ReadFile(ruffLog)
		return strings.Contains(string(b), "/app.py")
	})
	time.Sleep(150 * time.Millisecond)
	if b, _ := os.ReadFile(ruffLog); strings.Contains(string(b), "/other.py") {
		t.Fatalf("closed tab other.py leaked to Ruff after initialize completed: %s", string(b))
	}
}

// TestAutoSyncTreeRevisionBumpMidDownloadDoesNotDuplicateDownload reproduces
// the Linux CI Shard-4 race: while `codelldb` is mid-download during initial
// project open, non-policy reactive signals (`tree.revision` bumps) MUST NOT
// cancel the healthy in-flight download and cause a duplicate download!
func TestAutoSyncTreeRevisionBumpMidDownloadDoesNotDuplicateDownload(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "Cargo.toml", "[package]\nname = \"nodup\"\nversion = \"0.1.0\"\n")
	writeSearchFixture(t, root, "src/main.rs", "fn main() {}\n")

	body := []byte("#!/bin/sh\necho 1.0.0\n")
	sum := sha256.Sum256(body)
	shaHex := hex.EncodeToString(sum[:])

	var codelldbDownloads atomic.Int32
	downloadEntered := make(chan struct{})
	downloadRelease := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/codelldb/") {
			if codelldbDownloads.Add(1) == 1 {
				close(downloadEntered)
				select {
				case <-downloadRelease:
				case <-r.Context().Done():
					return
				}
			}
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)

	prov := round5FuncProvider(func(_ context.Context, spec toolchain.ToolSpec) (toolchain.ReleaseInfo, error) {
		return toolchain.ReleaseInfo{
			Version: "1.0.0",
			Asset: &toolchain.ReleaseAsset{
				Version: "1.0.0",
				URL:     srv.URL + "/" + spec.ID + "/1.0.0",
				Format:  toolchain.ArchiveRaw,
				SHA256:  shaHex,
			},
		}, nil
	})
	mgr := toolchain.NewManager(
		t.TempDir(),
		toolchain.WithHTTPClient(srv.Client()),
		toolchain.WithAllowedDownloadHosts(srv.URL),
		toolchain.WithReleaseProvider(prov),
		toolchain.WithCheckInterval(24*time.Hour),
		toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
	)

	// Pre-install rust-analyzer so only codelldb downloads.
	raSpec, _ := toolchain.LookupSpec("rust-analyzer")
	if _, err := mgr.InstallLatest(context.Background(), raSpec, nil); err != nil {
		t.Fatalf("pre-install rust-analyzer: %v", err)
	}

	app, w, reports := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
		w.setProjectTrust(root, true, false)
	})
	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:Cargo.toml", uiWait)

	// Wait until codelldb download #1 is actively mid-flight.
	select {
	case <-downloadEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("codelldb download never started")
	}

	// Simulate repeated tree.revision bumps (e.g. filesystem watch / directory scan)
	// while download #1 is still in flight — policy did NOT change!
	for i := 0; i < 3; i++ {
		app.Post(func() {
			if tr := w.project.Get(); tr != nil {
				tr.revision.Set(tr.revision.GetUntracked() + 1)
			}
		})
		time.Sleep(35 * time.Millisecond)
	}
	close(downloadRelease)

	waitSyncReportSince(t, app, reports, 0, func(rep projectToolSyncReport) bool {
		return slices.Contains(rep.Languages, "rust")
	})
	// Allow any coalesced follow-up pass to settle too.
	time.Sleep(150 * time.Millisecond)

	if got := codelldbDownloads.Load(); got != 1 {
		t.Fatalf("codelldb downloads after mid-download tree.revision bumps = %d, want 1", got)
	}
	if st, err := mgr.State("codelldb"); err != nil || st.ActiveVersion != "1.0.0" {
		t.Fatalf("expected codelldb installed at 1.0.0, got state=%+v err=%v", st, err)
	}
}

// TestAutoSyncRound10P1_1DeletingLastRustFilesMidDownloadAbortsCommit verifies P1-1:
// When the last Cargo.toml and src/main.rs are deleted while codelldb's HTTP
// download is blocked in flight and tree.revision advances, checkLiveSyncPolicy
// MUST verify latest project tool demands before commit and abort activation
// so codelldb is NOT activated after no Rust files remain!
func TestAutoSyncRound10P1_1DeletingLastRustFilesMidDownloadAbortsCommit(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "Cargo.toml", "[package]\nname = \"deleted\"\nversion = \"0.1.0\"\n")
	writeSearchFixture(t, root, "src/main.rs", "fn main() {}\n")

	body := []byte("#!/bin/sh\necho 1.0.0\n")
	sum := sha256.Sum256(body)
	shaHex := hex.EncodeToString(sum[:])

	downloadEntered := make(chan struct{})
	downloadRelease := make(chan struct{})
	var downloads atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/codelldb/") {
			if downloads.Add(1) == 1 {
				close(downloadEntered)
				select {
				case <-downloadRelease:
				case <-r.Context().Done():
					return
				}
			}
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)

	prov := round5FuncProvider(func(_ context.Context, spec toolchain.ToolSpec) (toolchain.ReleaseInfo, error) {
		return toolchain.ReleaseInfo{
			Version: "1.0.0",
			Asset: &toolchain.ReleaseAsset{
				Version: "1.0.0",
				URL:     srv.URL + "/" + spec.ID + "/1.0.0",
				Format:  toolchain.ArchiveRaw,
				SHA256:  shaHex,
			},
		}, nil
	})
	mgr := toolchain.NewManager(
		t.TempDir(),
		toolchain.WithHTTPClient(srv.Client()),
		toolchain.WithAllowedDownloadHosts(srv.URL),
		toolchain.WithReleaseProvider(prov),
		toolchain.WithCheckInterval(24*time.Hour),
		toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
	)

	// Pre-install rust-analyzer so only codelldb downloads.
	raSpec, _ := toolchain.LookupSpec("rust-analyzer")
	if _, err := mgr.InstallLatest(context.Background(), raSpec, nil); err != nil {
		t.Fatalf("pre-install rust-analyzer: %v", err)
	}

	app, w, reports := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
		w.setProjectTrust(root, true, false)
	})
	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:Cargo.toml", uiWait)

	select {
	case <-downloadEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("codelldb download never started")
	}

	// Delete ALL Rust files while codelldb HTTP download is blocked in flight,
	// then advance tree.revision so the project's live demand set becomes empty!
	if err := os.Remove(filepath.Join(root, "Cargo.toml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "src", "main.rs")); err != nil {
		t.Fatal(err)
	}
	app.Post(func() {
		if tr := w.project.Get(); tr != nil {
			tr.revision.Set(tr.revision.GetUntracked() + 1)
		}
	})
	app.Settle()
	// Give async demand recomputation a beat, then release download!
	time.Sleep(80 * time.Millisecond)
	close(downloadRelease)

	// Wait for the sync + coalesced empty-language pass to complete.
	waitSyncReportSince(t, app, reports, 0, func(rep projectToolSyncReport) bool {
		return len(rep.Languages) == 0
	})
	time.Sleep(100 * time.Millisecond)

	if st, err := mgr.State("codelldb"); err != nil {
		t.Fatalf("mgr.State(codelldb): %v", err)
	} else if st.ActiveVersion != "" {
		t.Fatalf("codelldb was wrongly activated (%q) after all Rust files were deleted mid-download!", st.ActiveVersion)
	}
}
